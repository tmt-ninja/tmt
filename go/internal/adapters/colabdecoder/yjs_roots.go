package colabdecoder

import "github.com/reearth/ygo/encoding"

const (
	v1TagMask     = 0x1f
	v1ParentSub   = 0x20
	v1RightOrigin = 0x40
	v1Origin      = 0x80
	v1GC          = 0
	v1Deleted     = 1
	v1JSON        = 2
	v1Binary      = 3
	v1String      = 4
	v1Embed       = 5
	v1Format      = 6
	v1Type        = 7
	v1Any         = 8
	v1Doc         = 9
	v1Skip        = 10
)

// scanV1Roots reads only the struct section of the canonical V1 state update
// emitted by ygo. It does not resolve item IDs, decode a document, or read
// the delete set. Each root-linked chain starts with an explicit parent name.
func scanV1Roots(state []byte, admit func(string) bool) error {
	if len(state) > MaxStateBytes {
		return ErrRejected
	}
	d := encoding.NewDecoder(state)
	groups, err := d.ReadVarUint()
	if err != nil || groups > uint64(d.Remaining()/3) {
		return ErrRejected
	}
	for range groups {
		count, err := d.ReadVarUint()
		if err != nil || !skipV1Integers(d, 2) || count > uint64(d.Remaining()) {
			return ErrRejected
		}
		for range count {
			if !scanV1Item(d, admit) {
				return ErrRejected
			}
		}
	}
	// Even an empty delete set has its count byte.
	if !d.HasContent() {
		return ErrRejected
	}
	return nil
}

func scanV1Item(d *encoding.Decoder, admit func(string) bool) bool {
	info, err := d.ReadUint8()
	if err != nil {
		return false
	}
	tag := info & v1TagMask
	if tag == v1GC || tag == v1Skip {
		return info == tag && skipV1Integers(d, 1)
	}
	if info&v1Origin != 0 && !skipV1Integers(d, 2) {
		return false
	}
	if info&v1RightOrigin != 0 && !skipV1Integers(d, 2) {
		return false
	}
	if info&(v1Origin|v1RightOrigin) == 0 {
		parentKind, err := d.ReadUint8()
		if err != nil {
			return false
		}
		switch parentKind {
		case 0:
			if !skipV1Integers(d, 2) {
				return false
			}
		case 1:
			name, err := d.ReadVarString()
			if err != nil || !admit(name) {
				return false
			}
		default:
			return false
		}
		// Keyed items with an origin inherit their key. Only a named or
		// nested parent written explicitly is followed by a key string.
		if info&v1ParentSub != 0 && !skipV1Bytes(d, 1) {
			return false
		}
	}
	return skipV1Content(d, tag)
}

func skipV1Content(d *encoding.Decoder, tag byte) bool {
	switch tag {
	case v1Deleted:
		return skipV1Integers(d, 1)
	case v1Binary, v1String, v1Embed:
		return skipV1Bytes(d, 1)
	case v1Format:
		return skipV1Bytes(d, 2)
	case v1Type:
		kind, err := d.ReadUint8()
		if err != nil {
			return false
		}
		switch kind {
		case 0, 1, 2, 4, 6: // Array, map, text, XML fragment and XML text.
			return true
		case 3, 5: // XML element and XML hook include their name.
			return skipV1Bytes(d, 1)
		default:
			return false
		}
	case v1JSON, v1Any:
		count, err := d.ReadVarUint()
		if err != nil || count > uint64(d.Remaining()) {
			return false
		}
		if tag == v1JSON {
			return skipV1Bytes(d, count)
		}
		for range count {
			if _, err := d.ReadAny(); err != nil {
				return false
			}
		}
		return true
	case v1Doc:
		if !skipV1Bytes(d, 1) {
			return false
		}
		_, err := d.ReadAny()
		return err == nil
	default:
		return false
	}
}

func skipV1Integers(d *encoding.Decoder, count int) bool {
	for range count {
		if _, err := d.ReadVarUint(); err != nil {
			return false
		}
	}
	return true
}

func skipV1Bytes(d *encoding.Decoder, count uint64) bool {
	for range count {
		if _, err := d.ReadVarBytes(); err != nil {
			return false
		}
	}
	return true
}
