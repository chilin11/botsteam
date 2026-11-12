package plugins

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"unicode/utf8"
)

// Tool input schemas use a small JSON Schema subset that the host enforces
// completely before a plugin process is started. An unsupported keyword makes
// the manifest invalid, so an author never believes an unenforced constraint
// is active. The schema is validation and model guidance, not a sandbox.
const (
	maxSchemaBytes      = 8 << 10
	maxSchemaDepth      = 4
	maxSchemaProperties = 64
)

type schema struct {
	Type        string             `json:"type"`
	Description string             `json:"description,omitempty"`
	Properties  map[string]*schema `json:"properties,omitempty"`
	Required    []string           `json:"required,omitempty"`
	Additional  *bool              `json:"additionalProperties,omitempty"`
	Enum        []json.RawMessage  `json:"enum,omitempty"`
	Minimum     *float64           `json:"minimum,omitempty"`
	Maximum     *float64           `json:"maximum,omitempty"`
	MinLength   *int               `json:"minLength,omitempty"`
	MaxLength   *int               `json:"maxLength,omitempty"`
	Items       *schema            `json:"items,omitempty"`
	MinItems    *int               `json:"minItems,omitempty"`
	MaxItems    *int               `json:"maxItems,omitempty"`
	Default     json.RawMessage    `json:"default,omitempty"`

	enumStrings map[string]bool
	enumNumbers []float64
}

func parseSchema(raw json.RawMessage) (*schema, error) {
	if len(raw) > maxSchemaBytes {
		return nil, errors.New("input_schema exceeds 8 KiB")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var s schema
	if err := decoder.Decode(&s); err != nil {
		return nil, fmt.Errorf("input_schema: unsupported keyword or shape (%v)", err)
	}
	if decoder.Decode(new(any)) != io.EOF {
		return nil, errors.New("input_schema: trailing data")
	}
	if s.Type != "object" {
		return nil, errors.New("input_schema: root type must be object")
	}
	if err := s.check("input", 1); err != nil {
		return nil, err
	}
	return &s, nil
}

func (s *schema) check(path string, depth int) error {
	fail := func(format string, a ...any) error {
		return fmt.Errorf("input_schema %s: "+format, append([]any{path}, a...)...)
	}
	if depth > maxSchemaDepth {
		return fail("nesting exceeds %d levels", maxSchemaDepth)
	}
	object, array := s.Type == "object", s.Type == "array"
	text := s.Type == "string"
	numeric := s.Type == "integer" || s.Type == "number"
	if !object && !array && !text && !numeric && s.Type != "boolean" {
		return fail("type must be object, string, integer, number, boolean or array")
	}
	if !object && (s.Properties != nil || s.Required != nil || s.Additional != nil) {
		return fail("properties/required/additionalProperties need type object")
	}
	if !array && (s.Items != nil || s.MinItems != nil || s.MaxItems != nil) {
		return fail("items/minItems/maxItems need type array")
	}
	if !text && (s.MinLength != nil || s.MaxLength != nil) {
		return fail("minLength/maxLength need type string")
	}
	if !numeric && (s.Minimum != nil || s.Maximum != nil) {
		return fail("minimum/maximum need type integer or number")
	}
	if !text && !numeric && s.Enum != nil {
		return fail("enum needs type string, integer or number")
	}
	for _, bound := range []*int{s.MinLength, s.MaxLength, s.MinItems, s.MaxItems} {
		if bound != nil && *bound < 0 {
			return fail("length bounds must not be negative")
		}
	}
	if s.MinLength != nil && s.MaxLength != nil && *s.MinLength > *s.MaxLength || s.MinItems != nil && s.MaxItems != nil && *s.MinItems > *s.MaxItems || s.Minimum != nil && s.Maximum != nil && *s.Minimum > *s.Maximum {
		return fail("minimum bound exceeds maximum bound")
	}
	switch {
	case object:
		// Explicit, so a typo in an argument name is rejected rather than ignored.
		if s.Additional == nil || *s.Additional {
			return fail("additionalProperties must be false")
		}
		if len(s.Properties) > maxSchemaProperties {
			return fail("more than %d properties", maxSchemaProperties)
		}
		seen := map[string]bool{}
		for _, name := range s.Required {
			if s.Properties[name] == nil || seen[name] {
				return fail("required %q is undeclared or repeated", name)
			}
			seen[name] = true
		}
		for name, property := range s.Properties {
			if name == "" || len(name) > 64 || property == nil {
				return fail("invalid property name or definition")
			}
			if err := property.check(path+"."+name, depth+1); err != nil {
				return err
			}
		}
	case array:
		if s.Items == nil {
			return fail("items is required")
		}
		if err := s.Items.check(path+"[]", depth+1); err != nil {
			return err
		}
	}
	if s.Enum != nil {
		if len(s.Enum) == 0 || len(s.Enum) > 64 {
			return fail("enum needs 1 to 64 values")
		}
		if text {
			s.enumStrings = map[string]bool{}
		}
		for _, raw := range s.Enum {
			decoded, decodeErr := decodeValue(raw)
			if text {
				value, ok := decoded.(string)
				if decodeErr != nil || !ok {
					return fail("enum values must be strings")
				}
				s.enumStrings[value] = true
				continue
			}
			number, ok := decoded.(json.Number)
			if decodeErr != nil || !ok {
				return fail("enum values must be numbers")
			}
			if s.Type == "integer" {
				if _, err := strconv.ParseInt(number.String(), 10, 64); err != nil {
					return fail("enum values must be integers")
				}
			}
			value, err := number.Float64()
			if err != nil {
				return fail("enum value is out of range")
			}
			s.enumNumbers = append(s.enumNumbers, value)
		}
	}
	if s.Default != nil {
		value, err := decodeValue(s.Default)
		if err != nil || s.validate(path, value) != nil {
			return fail("default does not satisfy the schema")
		}
	}
	return nil
}

func decodeValue(raw json.RawMessage) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	if decoder.Decode(new(any)) != io.EOF {
		return nil, errors.New("trailing data")
	}
	return value, nil
}

// validateArgs checks model-supplied arguments. Errors name the argument and
// the violated rule, never the supplied value.
func (s *schema) validateArgs(raw json.RawMessage) error {
	value, err := decodeValue(raw)
	if err != nil {
		return errors.New("arguments must be one JSON object")
	}
	return s.validate("input", value)
}

func (s *schema) validate(path string, value any) error {
	fail := func(format string, a ...any) error {
		return fmt.Errorf("%s "+format, append([]any{path}, a...)...)
	}
	switch s.Type {
	case "object":
		object, ok := value.(map[string]any)
		if !ok {
			return fail("must be an object")
		}
		for _, name := range s.Required {
			if _, present := object[name]; !present {
				return fail("is missing required argument %q", name)
			}
		}
		for name, item := range object {
			property := s.Properties[name]
			if property == nil {
				return fail("has unknown argument %q", clipName(name))
			}
			if err := property.validate(path+"."+name, item); err != nil {
				return err
			}
		}
	case "array":
		items, ok := value.([]any)
		if !ok {
			return fail("must be an array")
		}
		if s.MinItems != nil && len(items) < *s.MinItems || s.MaxItems != nil && len(items) > *s.MaxItems {
			return fail("has %d items, outside the allowed count", len(items))
		}
		for index, item := range items {
			if err := s.Items.validate(path+"["+strconv.Itoa(index)+"]", item); err != nil {
				return err
			}
		}
	case "string":
		text, ok := value.(string)
		if !ok {
			return fail("must be a string")
		}
		length := utf8.RuneCountInString(text)
		if s.MinLength != nil && length < *s.MinLength || s.MaxLength != nil && length > *s.MaxLength {
			return fail("has %d characters, outside the allowed length", length)
		}
		if s.enumStrings != nil && !s.enumStrings[text] {
			return fail("is not one of the allowed values")
		}
	case "boolean":
		if _, ok := value.(bool); !ok {
			return fail("must be true or false")
		}
	case "integer", "number":
		number, ok := value.(json.Number)
		if !ok {
			return fail("must be a number")
		}
		if s.Type == "integer" {
			if _, err := strconv.ParseInt(number.String(), 10, 64); err != nil {
				return fail("must be an integer")
			}
		}
		parsed, err := number.Float64()
		if err != nil {
			return fail("is out of range")
		}
		if s.Minimum != nil && parsed < *s.Minimum || s.Maximum != nil && parsed > *s.Maximum {
			return fail("is outside the allowed range")
		}
		if s.enumNumbers != nil {
			allowed := false
			for _, candidate := range s.enumNumbers {
				allowed = allowed || candidate == parsed
			}
			if !allowed {
				return fail("is not one of the allowed values")
			}
		}
	}
	return nil
}

func clipName(name string) string {
	runes := []rune(name)
	if len(runes) > 64 {
		return string(runes[:64]) + "…"
	}
	return name
}
