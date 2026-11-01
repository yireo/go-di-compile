// Package ojson is a minimal JSON value model that preserves object key order
// (the equivalent of serde_json with the `preserve_order` feature).
package ojson

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
)

type Kind int

const (
	Null Kind = iota
	Bool
	Number
	String
	Array
	Object
)

// Value is an ordered JSON value. Numbers keep their literal text.
type Value struct {
	Kind   Kind
	Bool   bool
	Num    string // literal number text (e.g. "1", "1.5", "-3e2")
	Str    string
	Arr    []*Value
	Keys   []string          // object keys in document order
	Fields map[string]*Value // object members
}

func NewNull() *Value             { return &Value{Kind: Null} }
func NewBool(b bool) *Value       { return &Value{Kind: Bool, Bool: b} }
func NewString(s string) *Value   { return &Value{Kind: String, Str: s} }
func NewNumber(lit string) *Value { return &Value{Kind: Number, Num: lit} }
func NewArray(items ...*Value) *Value {
	return &Value{Kind: Array, Arr: append([]*Value{}, items...)}
}
func NewObject() *Value { return &Value{Kind: Object, Fields: map[string]*Value{}} }

// Set inserts or replaces a key on an object, keeping first insertion position.
func (v *Value) Set(key string, val *Value) {
	if v.Fields == nil {
		v.Fields = map[string]*Value{}
	}
	if _, ok := v.Fields[key]; !ok {
		v.Keys = append(v.Keys, key)
	}
	v.Fields[key] = val
}

// Get returns an object member or nil.
func (v *Value) Get(key string) *Value {
	if v == nil || v.Kind != Object {
		return nil
	}
	return v.Fields[key]
}

func (v *Value) IsNull() bool { return v == nil || v.Kind == Null }

// AsString returns the string value and whether v is a string.
func (v *Value) AsString() (string, bool) {
	if v == nil || v.Kind != String {
		return "", false
	}
	return v.Str, true
}

// AsBool returns the bool value and whether v is a bool.
func (v *Value) AsBool() (bool, bool) {
	if v == nil || v.Kind != Bool {
		return false, false
	}
	return v.Bool, true
}

// AsInt64 returns the number as int64 when it is an integer literal.
func (v *Value) AsInt64() (int64, bool) {
	if v == nil || v.Kind != Number {
		return 0, false
	}
	n, err := strconv.ParseInt(v.Num, 10, 64)
	return n, err == nil
}

// AsFloat64 returns the number as float64.
func (v *Value) AsFloat64() (float64, bool) {
	if v == nil || v.Kind != Number {
		return 0, false
	}
	f, err := strconv.ParseFloat(v.Num, 64)
	return f, err == nil
}

// IsI64 reports whether the number is representable as an int64.
func (v *Value) IsI64() bool { _, ok := v.AsInt64(); return ok }

// Parse decodes a single JSON document.
func Parse(data []byte) (*Value, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	v, err := parseValue(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("ojson: trailing data")
	}
	return v, nil
}

// ParseString decodes a single JSON document from a string.
func ParseString(s string) (*Value, error) { return Parse([]byte(s)) }

func parseValue(dec *json.Decoder) (*Value, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	return fromToken(dec, tok)
}

func fromToken(dec *json.Decoder, tok json.Token) (*Value, error) {
	switch t := tok.(type) {
	case nil:
		return NewNull(), nil
	case bool:
		return NewBool(t), nil
	case json.Number:
		return NewNumber(t.String()), nil
	case string:
		return NewString(t), nil
	case json.Delim:
		switch t {
		case '[':
			arr := &Value{Kind: Array, Arr: []*Value{}}
			for dec.More() {
				item, err := parseValue(dec)
				if err != nil {
					return nil, err
				}
				arr.Arr = append(arr.Arr, item)
			}
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			return arr, nil
		case '{':
			obj := NewObject()
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return nil, err
				}
				key, ok := kt.(string)
				if !ok {
					return nil, fmt.Errorf("ojson: non-string key")
				}
				val, err := parseValue(dec)
				if err != nil {
					return nil, err
				}
				obj.Set(key, val)
			}
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			return obj, nil
		}
	}
	return nil, fmt.Errorf("ojson: unexpected token %v", tok)
}

// Marshal encodes compactly (like serde_json::to_string).
func Marshal(v *Value) []byte {
	var b bytes.Buffer
	write(&b, v, "", "", 0)
	return b.Bytes()
}

// MarshalIndent encodes with two-space indentation (like serde_json::to_string_pretty).
func MarshalIndent(v *Value) []byte {
	var b bytes.Buffer
	write(&b, v, "\n", "  ", 0)
	return b.Bytes()
}

// String returns the compact encoding.
func (v *Value) String() string { return string(Marshal(v)) }

func writeString(b *bytes.Buffer, s string) {
	enc, _ := json.Marshal(s)
	// encoding/json escapes <, >, & — serde_json does not.
	out := string(enc)
	out = strings.ReplaceAll(out, `\u003c`, "<")
	out = strings.ReplaceAll(out, `\u003e`, ">")
	out = strings.ReplaceAll(out, `\u0026`, "&")
	b.WriteString(out)
}

func write(b *bytes.Buffer, v *Value, nl, ind string, depth int) {
	if v == nil {
		b.WriteString("null")
		return
	}
	pad := func(d int) {
		if nl != "" {
			b.WriteString(nl)
			b.WriteString(strings.Repeat(ind, d))
		}
	}
	switch v.Kind {
	case Null:
		b.WriteString("null")
	case Bool:
		if v.Bool {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case Number:
		b.WriteString(v.Num)
	case String:
		writeString(b, v.Str)
	case Array:
		if len(v.Arr) == 0 {
			b.WriteString("[]")
			return
		}
		b.WriteByte('[')
		for i, item := range v.Arr {
			if i > 0 {
				b.WriteByte(',')
			}
			pad(depth + 1)
			write(b, item, nl, ind, depth+1)
		}
		pad(depth)
		b.WriteByte(']')
	case Object:
		if len(v.Keys) == 0 {
			b.WriteString("{}")
			return
		}
		b.WriteByte('{')
		for i, k := range v.Keys {
			if i > 0 {
				b.WriteByte(',')
			}
			pad(depth + 1)
			writeString(b, k)
			b.WriteByte(':')
			if nl != "" {
				b.WriteByte(' ')
			}
			write(b, v.Fields[k], nl, ind, depth+1)
		}
		pad(depth)
		b.WriteByte('}')
	}
}
