// Package ojson is an order-preserving JSON model that encodes the way
// Python's json module does (ensure_ascii, ", "/": " separators, float repr),
// so files written by the Go and Python versions are interchangeable.
//
// Values are: nil, bool, string, Number, float64, int, int64, []any, *Object.
package ojson

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"unicode/utf16"

	"openrouting/internal/py"
)

// Number is a JSON number kept as its source text.
type Number string

// IsInt reports whether the number is an integer literal (Python int).
func (n Number) IsInt() bool { return !strings.ContainsAny(string(n), ".eE") }

// Float returns the number as a float64.
func (n Number) Float() float64 {
	f, _ := strconv.ParseFloat(string(n), 64)
	return f
}

// Object is a JSON object that keeps key order.
type Object struct {
	keys []string
	m    map[string]any
}

// NewObject returns an empty object.
func NewObject() *Object { return &Object{m: map[string]any{}} }

// Set stores value; a new key goes last, an existing key keeps its place.
func (o *Object) Set(key string, value any) {
	if _, ok := o.m[key]; !ok {
		o.keys = append(o.keys, key)
	}
	o.m[key] = value
}

// Delete removes key and reports whether it was there.
func (o *Object) Delete(key string) bool {
	if o == nil {
		return false
	}
	if _, ok := o.m[key]; !ok {
		return false
	}
	delete(o.m, key)
	for i, k := range o.keys {
		if k == key {
			o.keys = append(o.keys[:i:i], o.keys[i+1:]...)
			break
		}
	}
	return true
}

// SetDefault sets key only if it is absent.
func (o *Object) SetDefault(key string, value any) {
	if _, ok := o.m[key]; !ok {
		o.Set(key, value)
	}
}

// Get returns the value and whether the key exists.
func (o *Object) Get(key string) (any, bool) {
	if o == nil {
		return nil, false
	}
	v, ok := o.m[key]
	return v, ok
}

// Val returns the value or nil.
func (o *Object) Val(key string) any {
	v, _ := o.Get(key)
	return v
}

// Has reports whether key exists.
func (o *Object) Has(key string) bool {
	_, ok := o.Get(key)
	return ok
}

// Keys returns the keys in order.
func (o *Object) Keys() []string {
	if o == nil {
		return nil
	}
	return append([]string(nil), o.keys...)
}

// Len is the number of keys.
func (o *Object) Len() int {
	if o == nil {
		return 0
	}
	return len(o.keys)
}

// Obj returns the value at key as an object, or nil.
func (o *Object) Obj(key string) *Object {
	v, _ := o.Val(key).(*Object)
	return v
}

// Str returns the value at key if it is a string, else "".
func (o *Object) Str(key string) string {
	v, _ := o.Val(key).(string)
	return v
}

// List returns the value at key if it is a list, else nil.
func (o *Object) List(key string) []any {
	v, _ := o.Val(key).([]any)
	return v
}

// Int returns an integer value at key (JSON int or Go int) and whether it was one.
func Int(v any) (int64, bool) {
	switch x := v.(type) {
	case Number:
		if x.IsInt() {
			i, err := strconv.ParseInt(string(x), 10, 64)
			return i, err == nil
		}
	case int:
		return int64(x), true
	case int64:
		return x, true
	}
	return 0, false
}

// Float returns any numeric value as float64 (Python: isinstance(v, (int, float))).
func Float(v any) (float64, bool) {
	switch x := v.(type) {
	case Number:
		return x.Float(), true
	case float64:
		return x, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	}
	return 0, false
}

// Truthy is Python's bool(v).
func Truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case Number:
		f, _ := strconv.ParseFloat(string(x), 64)
		return f != 0
	case float64:
		return x != 0
	case int:
		return x != 0
	case int64:
		return x != 0
	case []any:
		return len(x) > 0
	case *Object:
		return x.Len() > 0
	}
	return true
}

// Str is Python's str(v).
func Str(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return Repr(v)
}

// Repr is Python's repr(v).
func Repr(v any) string {
	switch x := v.(type) {
	case nil:
		return "None"
	case bool:
		if x {
			return "True"
		}
		return "False"
	case string:
		return pyQuote(x)
	case Number:
		if x.IsInt() {
			return intText(string(x))
		}
		return py.FloatRepr(x.Float())
	case float64:
		return py.FloatRepr(x)
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			parts[i] = Repr(e)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case *Object:
		parts := make([]string, 0, x.Len())
		for _, k := range x.keys {
			parts = append(parts, pyQuote(k)+": "+Repr(x.m[k]))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	}
	return fmt.Sprint(v)
}

func pyQuote(s string) string {
	q := "'"
	if strings.Contains(s, "'") && !strings.Contains(s, `"`) {
		q = `"`
	}
	var b strings.Builder
	b.WriteString(q)
	for _, r := range s {
		switch {
		case r == '\\':
			b.WriteString(`\\`)
		case string(r) == q:
			b.WriteString(`\` + q)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\x%02x`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteString(q)
	return b.String()
}

func intText(s string) string {
	s = strings.TrimPrefix(s, "+")
	neg := strings.HasPrefix(s, "-")
	digits := strings.TrimLeft(strings.TrimPrefix(s, "-"), "0")
	if digits == "" {
		return "0"
	}
	if neg {
		return "-" + digits
	}
	return digits
}

// Decode parses one JSON value; trailing data is an error.
func Decode(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	v, err := decodeValue(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		if err == nil {
			return nil, errors.New("extra data after the JSON value")
		}
		return nil, err
	}
	return v, nil
}

func decodeValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		if err == io.EOF {
			return nil, errors.New("unexpected end of JSON input")
		}
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			obj := NewObject()
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return nil, err
				}
				key, ok := kt.(string)
				if !ok {
					return nil, errors.New("object key is not a string")
				}
				val, err := decodeValue(dec)
				if err != nil {
					return nil, err
				}
				obj.Set(key, val)
			}
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			return obj, nil
		case '[':
			list := []any{}
			for dec.More() {
				val, err := decodeValue(dec)
				if err != nil {
					return nil, err
				}
				list = append(list, val)
			}
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			return list, nil
		}
		return nil, fmt.Errorf("unexpected %v", t)
	case json.Number:
		return Number(t), nil
	default:
		return t, nil // string, bool, nil
	}
}

// Marshal is json.dumps(v) with default separators.
func Marshal(v any) string {
	var b strings.Builder
	write(&b, v, "", false)
	return b.String()
}

// MarshalIndent is json.dumps(v, indent=2).
func MarshalIndent(v any) string {
	var b strings.Builder
	write(&b, v, "", true)
	return b.String()
}

func write(b *strings.Builder, v any, pad string, indent bool) {
	switch x := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		if x {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case string:
		writeString(b, x)
	case Number:
		if x.IsInt() {
			b.WriteString(intText(string(x)))
		} else {
			b.WriteString(floatJSON(x.Float()))
		}
	case float64:
		b.WriteString(floatJSON(x))
	case int:
		b.WriteString(strconv.Itoa(x))
	case int64:
		b.WriteString(strconv.FormatInt(x, 10))
	case []any:
		if len(x) == 0 {
			b.WriteString("[]")
			return
		}
		b.WriteString("[")
		inner := pad + "  "
		for i, e := range x {
			if i > 0 {
				b.WriteString(",")
				if !indent {
					b.WriteString(" ")
				}
			}
			if indent {
				b.WriteString("\n" + inner)
			}
			write(b, e, inner, indent)
		}
		if indent {
			b.WriteString("\n" + pad)
		}
		b.WriteString("]")
	case []string:
		list := make([]any, len(x))
		for i, s := range x {
			list[i] = s
		}
		write(b, list, pad, indent)
	case *Object:
		if x.Len() == 0 {
			b.WriteString("{}")
			return
		}
		b.WriteString("{")
		inner := pad + "  "
		for i, k := range x.keys {
			if i > 0 {
				b.WriteString(",")
				if !indent {
					b.WriteString(" ")
				}
			}
			if indent {
				b.WriteString("\n" + inner)
			}
			writeString(b, k)
			b.WriteString(": ")
			write(b, x.m[k], inner, indent)
		}
		if indent {
			b.WriteString("\n" + pad)
		}
		b.WriteString("}")
	default:
		writeString(b, fmt.Sprint(v))
	}
}

func floatJSON(f float64) string {
	switch {
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	case math.IsNaN(f):
		return "NaN"
	}
	return py.FloatRepr(f)
}

func writeString(b *strings.Builder, s string) {
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		default:
			if r >= 0x20 && r <= 0x7e {
				b.WriteRune(r)
			} else if r > 0xffff {
				r1, r2 := utf16.EncodeRune(r)
				fmt.Fprintf(b, `\u%04x\u%04x`, r1, r2)
			} else {
				fmt.Fprintf(b, `\u%04x`, r)
			}
		}
	}
	b.WriteByte('"')
}

// Clone deep-copies a value.
func Clone(v any) any {
	switch x := v.(type) {
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = Clone(e)
		}
		return out
	case *Object:
		out := NewObject()
		for _, k := range x.keys {
			out.Set(k, Clone(x.m[k]))
		}
		return out
	}
	return v
}
