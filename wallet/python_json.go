package wallet

import (
	"bytes"
	"encoding/json"
	"math"
	"sort"
	"strconv"
	"unicode/utf16"
)

// orderedObject is a JSON object whose keys are written in the order given: lbry-sdk builds an account's
// dict in a fixed order, and the wallet's hash is taken over the text.
type orderedObject []orderedField

type orderedField struct {
	key   string
	value any
}

// pythonJSON writes a value as Python's json.dumps does with its defaults, which is the text lbry-sdk hashes:
// ", " and ": " between things, and everything outside printable ASCII escaped. The keys of a map are sorted,
// which is the order they have in lbry-sdk after it has read the wallet file (it writes the file sorted).
func pythonJSON(value any) []byte {
	var buffer bytes.Buffer
	writePythonJSON(&buffer, value)
	return buffer.Bytes()
}

func writePythonJSON(buffer *bytes.Buffer, value any) {
	switch typed := value.(type) {
	case nil:
		buffer.WriteString("null")
	case bool:
		if typed {
			buffer.WriteString("true")
		} else {
			buffer.WriteString("false")
		}
	case string:
		writePythonString(buffer, typed)
	case int:
		buffer.WriteString(strconv.FormatInt(int64(typed), 10))
	case int64:
		buffer.WriteString(strconv.FormatInt(typed, 10))
	case uint64:
		buffer.WriteString(strconv.FormatUint(typed, 10))
	case float64:
		// A whole number is written as Python writes an int: the wallet file does not keep the difference.
		if typed == math.Trunc(typed) && math.Abs(typed) < 1e15 {
			buffer.WriteString(strconv.FormatInt(int64(typed), 10))
		} else {
			buffer.WriteString(strconv.FormatFloat(typed, 'g', -1, 64))
		}
	case json.Number:
		buffer.WriteString(typed.String())
	case json.RawMessage:
		var decoded any
		if json.Unmarshal(typed, &decoded) != nil {
			buffer.WriteString("null")
			return
		}
		writePythonJSON(buffer, decoded)
	case []any:
		buffer.WriteByte('[')
		for i, item := range typed {
			if i > 0 {
				buffer.WriteString(", ")
			}
			writePythonJSON(buffer, item)
		}
		buffer.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		buffer.WriteByte('{')
		for i, key := range keys {
			if i > 0 {
				buffer.WriteString(", ")
			}
			writePythonString(buffer, key)
			buffer.WriteString(": ")
			writePythonJSON(buffer, typed[key])
		}
		buffer.WriteByte('}')
	case orderedObject:
		buffer.WriteByte('{')
		for i, field := range typed {
			if i > 0 {
				buffer.WriteString(", ")
			}
			writePythonString(buffer, field.key)
			buffer.WriteString(": ")
			writePythonJSON(buffer, field.value)
		}
		buffer.WriteByte('}')
	default:
		// Anything else goes through encoding/json first, which leaves only the kinds above.
		encoded, err := json.Marshal(typed)
		if err != nil {
			buffer.WriteString("null")
			return
		}
		writePythonJSON(buffer, json.RawMessage(encoded))
	}
}

func writePythonString(buffer *bytes.Buffer, text string) {
	const hex = "0123456789abcdef"
	escape := func(unit uint16) {
		buffer.WriteString(`\u`)
		buffer.WriteByte(hex[unit>>12])
		buffer.WriteByte(hex[unit>>8&0xf])
		buffer.WriteByte(hex[unit>>4&0xf])
		buffer.WriteByte(hex[unit&0xf])
	}
	buffer.WriteByte('"')
	for _, r := range text {
		switch {
		case r == '"':
			buffer.WriteString(`\"`)
		case r == '\\':
			buffer.WriteString(`\\`)
		case r == '\n':
			buffer.WriteString(`\n`)
		case r == '\r':
			buffer.WriteString(`\r`)
		case r == '\t':
			buffer.WriteString(`\t`)
		case r == '\b':
			buffer.WriteString(`\b`)
		case r == '\f':
			buffer.WriteString(`\f`)
		case r >= ' ' && r <= '~':
			buffer.WriteRune(r)
		case r > 0xffff:
			high, low := utf16.EncodeRune(r)
			escape(uint16(high))
			escape(uint16(low))
		default:
			escape(uint16(r))
		}
	}
	buffer.WriteByte('"')
}
