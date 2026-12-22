package canon

// Ordered JSON decoding for the parity harness and (later) khub's JSON entity
// formats: key order is contract, so encoding/json's map is unusable. Values
// decode to *omap.Map / []any / string / bool / nil / int64 / BigInt /
// float64, with {"__date__": "…"} unwrapping to Date (the tagged form the
// corpus generator writes).

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/endgame-build/khub/internal/omap"
)

// DecodeOrderedJSON decodes the parity corpora, where dates travel as
// {"__date__": "…"} / {"__datetime__": "…"} tags because JSON has no date
// type. It reads JSON-RPC messages too. Of a repeated key it keeps the last, and a
// number no float holds stays as written. Never use it on entity documents — a
// real entity may legitimately carry a field of that name.
func DecodeOrderedJSON(data []byte) (any, error) {
	v, err := decode(data, false)
	if err != nil {
		return nil, err
	}
	return untagDates(v), nil
}

// untagDates rewrites the corpus date tags into canon scalars.
func untagDates(v any) any {
	switch x := v.(type) {
	case *omap.Map:
		if x.Len() == 1 {
			if d, ok := x.Get("__date__"); ok {
				if iso, isStr := d.(string); isStr {
					return Date{ISO: iso}
				}
			}
			if d, ok := x.Get("__datetime__"); ok {
				if iso, isStr := d.(string); isStr {
					return DateTime{ISO: iso}
				}
			}
		}
		for _, k := range x.Keys() {
			val, _ := x.Get(k)
			x.Set(k, untagDates(val))
		}
		return x
	case []any:
		for i, it := range x {
			x[i] = untagDates(it)
		}
		return x
	}
	return v
}

func decode(data []byte, strict bool) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	v, err := decodeValue(dec, strict, 0)
	if err != nil {
		return nil, err
	}
	// Python's json.loads rejects trailing content ("Extra data"); Go's stream
	// decoder would silently stop at the first value.
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("Extra data")
	}
	return v, nil
}

// CheckJSON says what is wrong when data is not exactly one JSON value.
func CheckJSON(data []byte) error {
	var value json.RawMessage
	return json.Unmarshal(data, &value)
}

// JSONItems returns the items of a JSON array as they are written.
func JSONItems(data []byte) ([][]byte, error) {
	var raws []json.RawMessage
	err := json.Unmarshal(data, &raws)
	items := make([][]byte, len(raws))
	for i, raw := range raws {
		items[i] = raw
	}
	return items, err
}

// RepeatsJSONKey reports whether a JSON object gives a key twice. It looks at the
// object's own keys, not at those of the values in it.
func RepeatsJSONKey(data []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(data))
	if open, err := dec.Token(); err != nil || open != json.Delim('{') {
		return false
	}
	seen := map[string]bool{}
	for dec.More() {
		tok, err := dec.Token()
		key, ok := tok.(string)
		if err != nil || !ok {
			return false
		}
		if seen[key] {
			return true
		}
		seen[key] = true
		var value json.RawMessage
		if dec.Decode(&value) != nil {
			return false
		}
	}
	return false
}

// DecodeOrderedJSONStrict rejects duplicate mapping keys ("duplicate key 'k'"),
// the formats.py object_pairs_hook contract.
func DecodeOrderedJSONStrict(data []byte) (any, error) { return decode(data, true) }

func decodeValue(dec *json.Decoder, strict bool, depth int) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	return decodeFrom(dec, tok, strict, depth)
}

func decodeFrom(dec *json.Decoder, tok json.Token, strict bool, depth int) (any, error) {
	switch t := tok.(type) {
	case json.Delim:
		if depth >= MaxJSONDepth {
			return nil, fmt.Errorf("nested more than %d levels deep", MaxJSONDepth)
		}
		switch t {
		case '{':
			m := omap.New()
			for dec.More() {
				keyTok, err := dec.Token()
				if err != nil {
					return nil, err
				}
				key, ok := keyTok.(string)
				if !ok {
					return nil, fmt.Errorf("non-string key %v", keyTok)
				}
				if strict {
					if _, dup := m.Get(key); dup {
						return nil, fmt.Errorf("duplicate key '%s'", key)
					}
				}
				val, err := decodeValue(dec, strict, depth+1)
				if err != nil {
					return nil, err
				}
				m.Set(key, val)
			}
			if _, err := dec.Token(); err != nil { // consume '}'
				return nil, err
			}
			return m, nil
		case '[':
			items := []any{}
			for dec.More() {
				v, err := decodeValue(dec, strict, depth+1)
				if err != nil {
					return nil, err
				}
				items = append(items, v)
			}
			if _, err := dec.Token(); err != nil { // consume ']'
				return nil, err
			}
			return items, nil
		}
		return nil, fmt.Errorf("unexpected delim %v", t)
	case json.Number:
		lit := t.String()
		if !strings.ContainsAny(lit, ".eE") {
			if n, err := strconv.ParseInt(lit, 10, 64); err == nil {
				return n, nil
			}
			return BigInt{Literal: lit}, nil
		}
		f, err := t.Float64()
		if err != nil && !strict {
			return BigInt{Literal: lit}, nil // valid JSON, and past what a float holds
		}
		if err != nil {
			return nil, err
		}
		return f, nil
	default:
		return tok, nil
	}
}

// JSONSyntaxOffset reports where a JSON document stopped parsing: the byte
// offset encoding/json's syntax error carries, for a caller that prints its
// own message rather than the decoder's (error text is product; the decoder's
// moves with the toolchain). ok is false for any other error.
func JSONSyntaxOffset(err error) (offset int64, ok bool) {
	var syntax *json.SyntaxError
	if errors.As(err, &syntax) {
		return syntax.Offset, true
	}
	return 0, false
}
