package carrier

import (
	"errors"
	"unicode/utf8"
)

// The HTTP/1 head grammar the native carrier reads, as httparse 1.10.1 with
// its default configuration parses it: optional leading empty lines, CRLF or
// LF line ends, single-space delimiters, header names of token bytes followed
// directly by a colon, values with leading and trailing blanks removed, and
// at most headFields headers.

var errHead = errors.New("malformed HTTP head")

type header struct {
	name  string
	value []byte
}

type httpHead struct {
	method, path, reason string
	version              int // 0 for HTTP/1.0, 1 for HTTP/1.1
	code                 int
	headers              []header
}

func tokenByte(b byte) bool {
	switch {
	case b >= 'A' && b <= 'Z', b >= 'a' && b <= 'z', b >= '0' && b <= '9':
		return true
	}
	switch b {
	case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
		return true
	}
	return false
}

func uriByte(b byte) bool   { return b >= '!' && b <= 0x7e || b >= 0x80 }
func valueByte(b byte) bool { return b == '\t' || b >= ' ' && b <= 0x7e || b >= 0x80 }

type cursor struct {
	b []byte
	i int
}

func (c *cursor) next() (byte, bool) {
	if c.i >= len(c.b) {
		return 0, false
	}
	c.i++
	return c.b[c.i-1], true
}

func (c *cursor) peek() (byte, bool) {
	if c.i >= len(c.b) {
		return 0, false
	}
	return c.b[c.i], true
}

func (c *cursor) skipEmptyLines() bool {
	for {
		b, ok := c.peek()
		switch {
		case !ok:
			return false
		case b == '\r':
			c.i++
			if n, ok := c.next(); !ok || n != '\n' {
				return false
			}
		case b == '\n':
			c.i++
		default:
			return true
		}
	}
}

func (c *cursor) newline() bool {
	b, ok := c.next()
	switch {
	case ok && b == '\r':
		n, ok := c.next()
		return ok && n == '\n'
	case ok && b == '\n':
		return true
	}
	return false
}

func (c *cursor) version() (int, bool) {
	if len(c.b)-c.i < 8 {
		return 0, false
	}
	v := string(c.b[c.i : c.i+8])
	c.i += 8
	switch v {
	case "HTTP/1.0":
		return 0, true
	case "HTTP/1.1":
		return 1, true
	}
	return 0, false
}

func (c *cursor) headers() ([]header, bool) {
	var out []header
	for {
		b, ok := c.next()
		if !ok {
			return nil, false
		}
		if b == '\r' {
			n, ok := c.next()
			return out, ok && n == '\n'
		}
		if b == '\n' {
			return out, true
		}
		if !tokenByte(b) {
			return nil, false
		}
		start := c.i - 1
		for {
			b, ok = c.next()
			if !ok {
				return nil, false
			}
			if b == ':' {
				break
			}
			if !tokenByte(b) {
				return nil, false
			}
		}
		name := string(c.b[start : c.i-1])
		for {
			b, ok = c.peek()
			if !ok {
				return nil, false
			}
			if b != ' ' && b != '\t' {
				break
			}
			c.i++
		}
		valueStart := c.i
		for {
			b, ok = c.next()
			if !ok {
				return nil, false
			}
			if b == '\r' {
				if n, ok := c.next(); !ok || n != '\n' {
					return nil, false
				}
				break
			}
			if b == '\n' {
				break
			}
			if !valueByte(b) {
				return nil, false
			}
		}
		value := c.b[valueStart:c.i]
		for len(value) > 0 {
			last := value[len(value)-1]
			if last != ' ' && last != '\t' && last != '\r' && last != '\n' {
				break
			}
			value = value[:len(value)-1]
		}
		if len(out) == headFields {
			return nil, false
		}
		out = append(out, header{name: name, value: value})
	}
}

// parseRequest parses one complete request head; the whole of head must be
// consumed.
func parseRequest(head []byte) (*httpHead, error) {
	c := &cursor{b: head}
	if !c.skipEmptyLines() {
		return nil, errHead
	}
	h := &httpHead{}
	start := c.i
	for {
		b, ok := c.next()
		if !ok || b != ' ' && !tokenByte(b) {
			return nil, errHead
		}
		if b == ' ' {
			if c.i-1 == start {
				return nil, errHead
			}
			break
		}
	}
	h.method = string(head[start : c.i-1])
	start = c.i
	for {
		b, ok := c.peek()
		if !ok || !uriByte(b) {
			break
		}
		c.i++
	}
	if b, ok := c.next(); !ok || b != ' ' || c.i-1 == start || !utf8.Valid(head[start:c.i-1]) {
		return nil, errHead
	}
	h.path = string(head[start : c.i-1])
	var ok bool
	if h.version, ok = c.version(); !ok || !c.newline() {
		return nil, errHead
	}
	if h.headers, ok = c.headers(); !ok || c.i != len(head) {
		return nil, errHead
	}
	return h, nil
}

// parseResponse parses one complete response head; the whole of head must be
// consumed.
func parseResponse(head []byte) (*httpHead, error) {
	c := &cursor{b: head}
	if !c.skipEmptyLines() {
		return nil, errHead
	}
	h := &httpHead{}
	var ok bool
	if h.version, ok = c.version(); !ok {
		return nil, errHead
	}
	if b, ok := c.next(); !ok || b != ' ' {
		return nil, errHead
	}
	for range 3 {
		b, ok := c.next()
		if !ok || b < '0' || b > '9' {
			return nil, errHead
		}
		h.code = h.code*10 + int(b-'0')
	}
	b, ok := c.next()
	switch {
	case ok && b == ' ':
		start, obs := c.i, false
		for {
			b, ok := c.next()
			if !ok {
				return nil, errHead
			}
			if b == '\r' || b == '\n' {
				end := c.i - 1
				if b == '\r' {
					if n, ok := c.next(); !ok || n != '\n' {
						return nil, errHead
					}
				}
				if !obs {
					h.reason = string(head[start:end])
				}
				break
			}
			if !(b == '\t' || b == ' ' || b >= 0x21 && b <= 0x7e || b >= 0x80) {
				return nil, errHead
			}
			obs = obs || b >= 0x80
		}
	case ok && b == '\r':
		if n, ok := c.next(); !ok || n != '\n' {
			return nil, errHead
		}
	case ok && b == '\n':
	default:
		return nil, errHead
	}
	if h.headers, ok = c.headers(); !ok || c.i != len(head) {
		return nil, errHead
	}
	return h, nil
}
