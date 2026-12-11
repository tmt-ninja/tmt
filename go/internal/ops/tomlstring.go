package ops

import (
	"fmt"
	"strconv"
	"strings"
)

// tomlString is toml_writer 1.1's default string encoding, the text
// toml_edit gives a new string value: basic when no escapes are needed,
// then literal, multi-line basic, multi-line literal, else escaped.
func tomlString(decoded string) string {
	var singles, doubles, single, double int
	escapeCodes, escape, newline := false, false, false
	for _, b := range []byte(decoded) {
		if b == '\'' {
			single++
			singles = max(singles, single)
		} else {
			single = 0
		}
		if b == '"' {
			double++
			doubles = max(doubles, double)
		} else {
			double = 0
		}
		switch {
		case b == '\\':
			escape = true
		case b == '\t':
		case b == '\n':
			newline = true
		case b <= 0x1f || b == 0x7f:
			escapeCodes = true
		}
	}
	switch {
	case !escapeCodes && !escape && doubles == 0 && !newline:
		return tomlEncode(decoded, `"`, true, false)
	case !escapeCodes && singles == 0 && !newline:
		return "'" + decoded + "'"
	case !escapeCodes && !escape && doubles <= 2:
		return tomlEncode(decoded, `"""`, true, newline)
	case !escapeCodes && singles <= 2:
		prefix := ""
		if newline {
			prefix = "\n"
		}
		return "'''" + prefix + decoded + "'''"
	case newline:
		return tomlEncode(decoded, `"""`, true, true)
	}
	return tomlEncode(decoded, `"`, true, false)
}

// tomlEncode writes a basic string with toml_writer's escapes.
func tomlEncode(decoded, delimiter string, escaped, newlinePrefix bool) string {
	var b strings.Builder
	b.WriteString(delimiter)
	if newlinePrefix {
		b.WriteByte('\n')
	}
	multiline := delimiter == `"""`
	maxDoubles := 0
	if multiline {
		maxDoubles = 2
	}
	stream := decoded
	for stream != "" {
		end, doubles := 0, 0
		escape, stopped := "", false
		for i := 0; i < len(stream); i++ {
			c := stream[i]
			if c == '"' {
				doubles++
				if doubles > maxDoubles {
					escape = `\"`
					break
				}
			} else {
				doubles = 0
			}
			switch {
			case c == 0x8:
				escape = `\b`
			case c == 0x9:
				escape = `\t`
			case c == 0xa && !multiline:
				escape = `\n`
			case c == 0xc:
				escape = `\f`
			case c == 0xd:
				escape = `\r`
			case c == '\\':
				escape = `\\`
			case c != 0xa && (c <= 0x1f || c == 0x7f):
				stopped = true
			}
			if escape != "" || stopped {
				break
			}
			end = i + 1
		}
		b.WriteString(stream[:end])
		b.WriteString(escape)
		if escape != "" {
			end++
		}
		stream = stream[end:]
		if escape == "" && stream != "" {
			b.WriteString(fmt.Sprintf(`\u%04X`, stream[0]))
			stream = stream[1:]
		}
	}
	b.WriteString(delimiter)
	return b.String()
}

// tomlArray is a new toml_edit Array of strings and whole numbers.
func tomlArray(items []any) string {
	parts := make([]string, len(items))
	for i, item := range items {
		switch value := item.(type) {
		case string:
			parts[i] = tomlString(value)
		case int64:
			parts[i] = strconv.FormatInt(value, 10)
		}
	}
	return "[" + strings.Join(parts, ", ") + "]"
}
