package sshmcp

import (
	"encoding/json"
	"reflect"
	"unicode/utf8"
)

// Bound native data before encoding, allowing metadata around file or shell
// payloads. A JSON string may expand sixfold (e.g. HTML or control bytes).
const maxPayload = 2*maxFileBytes + (32 << 10)

// Marshal only bounded plain data (including ordinary FileEntry slices and
// FileSnapshot structs). Checking len AFTER Marshal alone would let a huge
// listing allocate unbounded memory. Custom marshalers don't get to run.
func boundedText(value any) (string, bool) {
	if s, ok := value.(string); ok {
		return s, len(s) <= maxPayload && utf8.ValidString(s)
	}
	budget := maxPayload
	if !plain(reflect.ValueOf(value), 0, &budget) {
		return "", false
	}
	b, err := json.Marshal(value)
	if err != nil || len(b) > 6*maxPayload {
		return "", false
	}
	return string(b), true
}
func plain(v reflect.Value, depth int, left *int) bool {
	*left -= 8
	if depth > 12 || *left < 0 {
		return false
	}
	if !v.IsValid() {
		return true
	}
	t := v.Type()
	if t.NumMethod() != 0 || reflect.PointerTo(t).NumMethod() != 0 {
		return false
	}
	switch v.Kind() {
	case reflect.Interface, reflect.Pointer:
		return v.IsNil() || plain(v.Elem(), depth+1, left)
	case reflect.String:
		*left -= v.Len()
		return *left >= 0 && utf8.ValidString(v.String())
	case reflect.Slice, reflect.Array:
		if v.Len() > *left/8 {
			return false
		}
		for i := 0; i < v.Len(); i++ {
			if !plain(v.Index(i), depth+1, left) {
				return false
			}
		}
	case reflect.Map:
		if t.Key().Kind() != reflect.String || v.Len() > *left/16 {
			return false
		}
		it := v.MapRange()
		for it.Next() {
			if !plain(it.Key(), depth+1, left) || !plain(it.Value(), depth+1, left) {
				return false
			}
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			f := t.Field(i)
			if f.Anonymous {
				return false
			}
			if f.IsExported() {
				*left -= len(f.Name) + len(f.Tag)
				if !plain(v.Field(i), depth+1, left) {
					return false
				}
			}
		}
	case reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Float32, reflect.Float64:
	default:
		return false
	}
	return true
}
