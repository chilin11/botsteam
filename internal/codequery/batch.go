package codequery

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

const maxGoBatch = 4

type toolCall struct {
	op   string
	args args
}

// Decode exact names, rejecting duplicate fields rather than silently merging them.
// A RawMessage envelope leaves each nested tool's ordinary validator in charge.
func decodeFields[T any](raw json.RawMessage, exact ...string) (map[string]T, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	token, err := d.Token()
	if err != nil || token != json.Delim('{') {
		return nil, errors.New("expected query object")
	}
	values := map[string]T{}
	for d.More() {
		k, err := d.Token()
		if err != nil {
			return nil, err
		}
		name, ok := k.(string)
		if !ok {
			return nil, errors.New("invalid query field")
		}
		if _, duplicate := values[name]; duplicate {
			return nil, errors.New("duplicate query field")
		}
		var value T
		if err := d.Decode(&value); err != nil {
			return nil, err
		}
		values[name] = value
	}
	if _, err = d.Token(); err != nil {
		return nil, err
	}
	if _, err = d.Token(); err != io.EOF {
		return nil, errors.New("trailing query data")
	}
	if exact != nil {
		if len(values) != len(exact) {
			return nil, errors.New("unexpected query fields")
		}
		for _, name := range exact {
			if _, ok := values[name]; !ok {
				return nil, errors.New("missing query field: " + name)
			}
		}
	}
	return values, nil
}

// Validate every operation before launch. The index is never shared across requests.
func prepareGoBatch(root string, raw json.RawMessage) (plan, error) {
	outer, err := decodeFields[json.RawMessage](raw, "queries")
	if err != nil {
		return plan{}, err
	}
	var queries []json.RawMessage
	if json.Unmarshal(outer["queries"], &queries) != nil || len(queries) < 2 || len(queries) > maxGoBatch {
		return plan{}, errors.New("expected 2–4 Go queries")
	}
	var p plan
	for i, entry := range queries {
		f, err := decodeFields[json.RawMessage](entry, "operation", "args")
		if err != nil {
			return plan{}, err
		}
		var op string
		if json.Unmarshal(f["operation"], &op) != nil {
			return plan{}, errors.New("invalid Go query operation")
		}
		switch op {
		case "go_search", "go_symbol_references", "go_package_api":
		default:
			return plan{}, errors.New("go_batch only accepts individual Go queries")
		}
		one, err := prepare(root, Request{op, f["args"]})
		if err != nil {
			return plan{}, fmt.Errorf("query %d: %w", i+1, err)
		}
		p.name, p.argv = one.name, one.argv
		p.calls = append(p.calls, toolCall{op, one.args})
	}
	return p, nil
}
