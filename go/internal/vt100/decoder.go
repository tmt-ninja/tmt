package vt100

import "unicode/utf8"

// decoder ports the state machine in vte 0.15.0 used by vt100 0.16.2.
// Default vt100 callbacks discard OSC, DCS and other string payloads, so the
// decoder need not retain those bytes. See LICENSE-vte for the upstream notice.
type decoder struct {
	state         decodeState
	utf8          [utf8.UTFMax]byte
	utf8Len       int
	intermediates [2]byte
	nIntermediate int
	params        [32]parameter
	nParams       int
	current       uint16
}

type parameter struct {
	value uint16
	more  bool // another value follows within this parameter
}

type decodeState uint8

const (
	ground decodeState = iota
	escape
	escapeIntermediate
	csiEntry
	csiParam
	csiIntermediate
	csiIgnore
	dcsEntry
	dcsParam
	dcsIntermediate
	dcsIgnore
	dcsData
	oscString
	ignoredString
)

type performer interface {
	print(rune)
	execute(byte)
	escape([]byte, byte)
	csi([]parameter, []byte, byte)
}

func (d *decoder) process(dst performer, input []byte) {
	if d.utf8Len != 0 {
		input = input[d.resumeUTF8(dst, input):]
	}
	for _, b := range input {
		if d.state == ground {
			d.text(dst, b)
		} else {
			d.control(dst, b)
		}
	}
}

// vte resumes a codepoint using at most four bytes. When those bytes end
// with a second incomplete codepoint, it consumes the valid prefix, even
// when that prefix includes a second printable character.
func (d *decoder) resumeUTF8(dst performer, input []byte) int {
	old := d.utf8Len
	copied := copy(d.utf8[old:], input)
	d.utf8Len += copied
	buffer := d.utf8[:d.utf8Len]
	for valid := 0; valid < len(buffer); {
		r, size := utf8.DecodeRune(buffer[valid:])
		if r == utf8.RuneError && size == 1 {
			if valid > 0 {
				d.printFirst(dst, buffer)
				d.utf8Len = 0
				return valid - old
			}
			if !utf8.FullRune(buffer) {
				return copied
			}
			d.utf8Len = 0
			return invalidUTF8Prefix(buffer) - old
		}
		valid += size
	}
	size := d.printFirst(dst, buffer)
	d.utf8Len = 0
	return size - old
}

func (d *decoder) printFirst(dst performer, buffer []byte) int {
	r, size := utf8.DecodeRune(buffer)
	if r != utf8.RuneError {
		dst.print(r)
	}
	return size
}

func invalidUTF8Prefix(buffer []byte) int {
	lead := buffer[0]
	for i, b := range buffer[1:] {
		if b < 0x80 || b > 0xbf || i == 0 && (lead == 0xe0 && b < 0xa0 || lead == 0xed && b > 0x9f ||
			lead == 0xf0 && b < 0x90 || lead == 0xf4 && b > 0x8f) {
			return i + 1
		}
	}
	return len(buffer)
}

func (d *decoder) text(dst performer, b byte) {
	if b == 0x1b {
		d.utf8Len = 0
		d.begin(escape)
		return
	}
	if b < utf8.RuneSelf && d.utf8Len == 0 {
		if b < 0x20 {
			dst.execute(b)
		} else {
			dst.print(rune(b))
		}
		return
	}
	d.utf8[d.utf8Len] = b
	d.utf8Len++
	for d.utf8Len != 0 && utf8.FullRune(d.utf8[:d.utf8Len]) {
		r, width := utf8.DecodeRune(d.utf8[:d.utf8Len])
		switch {
		case r < 0x20 || 0x80 <= r && r <= 0x9f:
			dst.execute(byte(r))
		case r != utf8.RuneError:
			dst.print(r)
		}
		d.utf8Len -= width
		copy(d.utf8[:], d.utf8[width:width+d.utf8Len])
	}
}

func (d *decoder) begin(state decodeState) {
	d.state = state
	d.nIntermediate = 0
	d.nParams = 0
	d.current = 0
}

func (d *decoder) control(dst performer, b byte) {
	switch b {
	case 0x18, 0x1a:
		dst.execute(b)
		d.state = ground
		return
	case 0x1b:
		if d.state != escape {
			d.begin(escape)
		}
		return
	}

	switch d.state {
	case oscString:
		if b == 0x07 {
			d.state = ground
		}
	case dcsData:
		if b == 0x9c {
			d.state = ground
		}
	case ignoredString, dcsIgnore:
	case escape, escapeIntermediate:
		d.escapeByte(dst, b)
	case csiIgnore:
		switch {
		case b < 0x20:
			dst.execute(b)
		case 0x40 <= b && b <= 0x7e:
			d.state = ground
		}
	default:
		d.sequence(dst, b)
	}
}

func (d *decoder) escapeByte(dst performer, b byte) {
	switch {
	case b < 0x20:
		dst.execute(b)
	case b < 0x30:
		d.collect(b)
		d.state = escapeIntermediate
	case b <= 0x7e:
		if d.state == escape {
			switch b {
			case 'P':
				d.begin(dcsEntry)
				return
			case '[':
				d.begin(csiEntry)
				return
			case ']':
				d.state = oscString
				return
			case 'X', '^', '_':
				d.state = ignoredString
				return
			}
		}
		dst.escape(d.intermediates[:d.nIntermediate], b)
		d.state = ground
	}
}

func (d *decoder) sequence(dst performer, b byte) {
	dcs := d.state >= dcsEntry
	switch {
	case b < 0x20:
		if !dcs {
			dst.execute(b)
		}
	case b < 0x30:
		d.collect(b)
		if dcs {
			d.state = dcsIntermediate
		} else {
			d.state = csiIntermediate
		}
	case b < 0x40:
		d.parameterByte(b, dcs)
	case b <= 0x7e:
		if dcs {
			d.state = dcsData
		} else {
			d.finishParam(false)
			dst.csi(d.params[:d.nParams], d.intermediates[:d.nIntermediate], b)
			d.state = ground
		}
	}
}

func (d *decoder) parameterByte(b byte, dcs bool) {
	entry := d.state == csiEntry || d.state == dcsEntry
	if d.state == csiIntermediate || d.state == dcsIntermediate || b >= 0x3c && !entry {
		if dcs {
			d.state = dcsIgnore
		} else {
			d.state = csiIgnore
		}
		return
	}
	if dcs {
		d.state = dcsParam
		return
	}
	d.state = csiParam
	switch b {
	case ':', ';':
		d.finishParam(b == ':')
	default:
		if b >= 0x3c {
			d.collect(b)
		} else if d.nParams < len(d.params) {
			const maxUint16 = 1<<16 - 1
			d.current = uint16(min(int(d.current)*10+int(b-'0'), maxUint16))
		}
	}
}

func (d *decoder) collect(b byte) {
	if d.nIntermediate < len(d.intermediates) {
		d.intermediates[d.nIntermediate] = b
		d.nIntermediate++
	}
}

func (d *decoder) finishParam(more bool) {
	if d.nParams < len(d.params) {
		d.params[d.nParams] = parameter{value: d.current, more: more}
		d.nParams++
		d.current = 0
	}
}
