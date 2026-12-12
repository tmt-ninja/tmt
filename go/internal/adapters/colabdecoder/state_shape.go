package colabdecoder

import (
	"slices"
	"unicode/utf16"

	"github.com/reearth/ygo/encoding"
)

// Update V1 struct tags and info bits.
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
	v1TextType    = 2
)

type structID struct {
	client, clock uint64
}

// parentRef is a root type by name, or a nested type by the ID of the item
// that holds it.
type parentRef struct {
	root   string
	nested structID
	isRoot bool
}

type scannedItem struct {
	id, origin, rightOrigin     structID
	length                      uint64
	hasOrigin, hasRightOrigin   bool
	parent                      parentRef
	hasParent                   bool
	key                         string
	keyed, countable, isString  bool
	nestedText, explicitParent  bool
	deleted                     bool
	resolving, resolved, orphan bool
}

// typeShape is one Yjs type's live content, seen as a map and as a sequence:
// a root name declares no type, so both aspects are read.
type typeShape struct {
	MapEntries     int
	SequenceLength uint64
	NonString      bool
}

// stateShape reads the struct section and delete set of a complete V1 state
// update without integrating it: which roots exist, and each type's shape.
type stateShape struct {
	roots  map[string]typeShape
	nested map[structID]typeShape
	texts  []structID
}

// scanState reads a state ygo encoded from an integrated document with
// garbage collection off, so every item keeps its parent information.
func scanState(state []byte) (stateShape, error) {
	d := encoding.NewDecoder(state)
	groups, err := d.ReadVarUint()
	if err != nil || groups > uint64(d.Remaining()) {
		return stateShape{}, ErrRejected
	}
	var items []*scannedItem
	for range groups {
		count, err := d.ReadVarUint()
		if err != nil || count > uint64(d.Remaining()) {
			return stateShape{}, ErrRejected
		}
		client, errClient := d.ReadVarUint()
		clock, errClock := d.ReadVarUint()
		if errClient != nil || errClock != nil {
			return stateShape{}, ErrRejected
		}
		for range count {
			item, length, err := scanStruct(d)
			if err != nil {
				return stateShape{}, err
			}
			if item != nil {
				item.id = structID{client, clock}
				item.length = length
				items = append(items, item)
			}
			clock += length
		}
	}
	if err := applyDeleteSet(d, items); err != nil {
		return stateShape{}, err
	}
	return shapeOf(items), nil
}

func scanStruct(d *encoding.Decoder) (*scannedItem, uint64, error) {
	info, err := d.ReadUint8()
	if err != nil {
		return nil, 0, ErrRejected
	}
	tag := info & v1TagMask
	if tag == v1GC || tag == v1Skip {
		length, err := d.ReadVarUint()
		if err != nil || info != tag {
			return nil, 0, ErrRejected
		}
		return nil, length, nil
	}
	item := &scannedItem{}
	if info&v1Origin != 0 {
		if item.origin, err = readID(d); err != nil {
			return nil, 0, err
		}
		item.hasOrigin = true
	}
	if info&v1RightOrigin != 0 {
		if item.rightOrigin, err = readID(d); err != nil {
			return nil, 0, err
		}
		item.hasRightOrigin = true
	}
	if info&(v1Origin|v1RightOrigin) == 0 {
		kind, err := d.ReadUint8()
		if err != nil {
			return nil, 0, ErrRejected
		}
		switch kind {
		case 1:
			name, err := d.ReadVarString()
			if err != nil {
				return nil, 0, ErrRejected
			}
			item.parent = parentRef{root: name, isRoot: true}
		case 0:
			id, err := readID(d)
			if err != nil {
				return nil, 0, err
			}
			item.parent = parentRef{nested: id}
		default:
			return nil, 0, ErrRejected
		}
		item.hasParent, item.explicitParent = true, true
		if info&v1ParentSub != 0 {
			if item.key, err = d.ReadVarString(); err != nil {
				return nil, 0, ErrRejected
			}
			item.keyed = true
		}
	}
	length, err := scanContent(d, tag, item)
	return item, length, err
}

func readID(d *encoding.Decoder) (structID, error) {
	client, errClient := d.ReadVarUint()
	clock, errClock := d.ReadVarUint()
	if errClient != nil || errClock != nil {
		return structID{}, ErrRejected
	}
	return structID{client, clock}, nil
}

// scanContent skips one item's content and returns its clock length.
func scanContent(d *encoding.Decoder, tag byte, item *scannedItem) (uint64, error) {
	item.countable = true
	switch tag {
	case v1Deleted:
		item.countable = false
		length, err := d.ReadVarUint()
		if err != nil || length == 0 {
			return 0, ErrRejected
		}
		return length, nil
	case v1String:
		text, err := d.ReadVarString()
		if err != nil {
			return 0, ErrRejected
		}
		item.isString = true
		length := uint64(len(utf16.Encode([]rune(text))))
		if length == 0 {
			return 0, ErrRejected
		}
		return length, nil
	case v1Binary, v1Embed:
		if _, err := d.ReadVarBytes(); err != nil {
			return 0, ErrRejected
		}
		return 1, nil
	case v1Format:
		item.countable = false
		if _, err := d.ReadVarBytes(); err != nil {
			return 0, ErrRejected
		}
		if _, err := d.ReadVarBytes(); err != nil {
			return 0, ErrRejected
		}
		return 1, nil
	case v1Type:
		kind, err := d.ReadUint8()
		if err != nil {
			return 0, ErrRejected
		}
		switch kind {
		case 0, 1, 2, 4, 6:
		case 3, 5: // An XML element or hook carries its name.
			if _, err := d.ReadVarBytes(); err != nil {
				return 0, ErrRejected
			}
		default:
			return 0, ErrRejected
		}
		item.nestedText = kind == v1TextType
		return 1, nil
	case v1JSON, v1Any:
		count, err := d.ReadVarUint()
		if err != nil || count == 0 || count > uint64(d.Remaining()) {
			return 0, ErrRejected
		}
		for range count {
			if tag == v1JSON {
				_, err = d.ReadVarBytes()
			} else {
				_, err = d.ReadAny()
			}
			if err != nil {
				return 0, ErrRejected
			}
		}
		return count, nil
	case v1Doc:
		if _, err := d.ReadVarBytes(); err != nil {
			return 0, ErrRejected
		}
		if _, err := d.ReadAny(); err != nil {
			return 0, ErrRejected
		}
		return 1, nil
	default:
		return 0, ErrRejected
	}
}

func applyDeleteSet(d *encoding.Decoder, items []*scannedItem) error {
	clients, err := d.ReadVarUint()
	if err != nil || clients > uint64(d.Remaining()) {
		return ErrRejected
	}
	byClient := make(map[uint64][]*scannedItem)
	for _, item := range items {
		byClient[item.id.client] = append(byClient[item.id.client], item)
	}
	for range clients {
		client, errClient := d.ReadVarUint()
		ranges, errRanges := d.ReadVarUint()
		if errClient != nil || errRanges != nil || ranges > uint64(d.Remaining()) {
			return ErrRejected
		}
		for range ranges {
			clock, errClock := d.ReadVarUint()
			length, errLength := d.ReadVarUint()
			if errClock != nil || errLength != nil {
				return ErrRejected
			}
			list := byClient[client]
			at, _ := slices.BinarySearchFunc(list, clock, func(item *scannedItem, clock uint64) int {
				if item.id.clock+item.length <= clock {
					return -1
				}
				return 1
			})
			for ; at < len(list) && list[at].id.clock < clock+length; at++ {
				list[at].deleted = true
			}
		}
	}
	if d.HasContent() {
		return ErrRejected
	}
	return nil
}

func shapeOf(items []*scannedItem) stateShape {
	byClient := make(map[uint64][]*scannedItem)
	for _, item := range items {
		byClient[item.id.client] = append(byClient[item.id.client], item)
	}
	find := func(id structID) *scannedItem {
		list := byClient[id.client]
		at, _ := slices.BinarySearchFunc(list, id.clock, func(item *scannedItem, clock uint64) int {
			switch {
			case item.id.clock+item.length <= clock:
				return -1
			case item.id.clock > clock:
				return 1
			}
			return 0
		})
		if at < len(list) && list[at].id.clock <= id.clock && id.clock < list[at].id.clock+list[at].length {
			return list[at]
		}
		return nil
	}
	// An item linked by its origins takes its parent and key from them. The
	// chain is walked iteratively: a long typed run links every character.
	resolve := func(item *scannedItem) {
		var chain []*scannedItem
		var base *scannedItem
		for at := item; ; {
			if at.resolved {
				base = at
				break
			}
			if at.resolving {
				break // A cycle has no parent.
			}
			at.resolving = true
			chain = append(chain, at)
			if at.explicitParent {
				break
			}
			var from *scannedItem
			if at.hasOrigin {
				from = find(at.origin)
			}
			if from == nil && at.hasRightOrigin {
				from = find(at.rightOrigin)
			}
			if from == nil {
				break
			}
			at = from
		}
		for i := len(chain) - 1; i >= 0; i-- {
			at := chain[i]
			if !at.explicitParent {
				from := base
				if i+1 < len(chain) {
					from = chain[i+1]
				}
				if from == nil || from.orphan || !from.hasParent {
					at.orphan = true
				} else {
					at.parent, at.hasParent = from.parent, true
					at.key, at.keyed = from.key, from.keyed
				}
			}
			at.resolving, at.resolved = false, true
		}
	}
	shape := stateShape{roots: make(map[string]typeShape), nested: make(map[structID]typeShape)}
	for _, item := range items {
		resolve(item)
		if item.nestedText && !item.deleted {
			shape.texts = append(shape.texts, item.id)
		}
		if item.orphan || !item.hasParent {
			continue
		}
		var current typeShape
		if item.parent.isRoot {
			current = shape.roots[item.parent.root]
		} else {
			current = shape.nested[item.parent.nested]
		}
		if !item.deleted {
			switch {
			case item.keyed:
				current.MapEntries++
			case item.countable:
				current.SequenceLength += item.length
				current.NonString = current.NonString || !item.isString
			}
		}
		if item.parent.isRoot {
			shape.roots[item.parent.root] = current
		} else {
			shape.nested[item.parent.nested] = current
		}
	}
	return shape
}

// textsHoldOnlyStrings reports whether every live nested Y.Text holds only
// string runs: a Y.Text read as page text admits no embedded value or type.
func (s stateShape) textsHoldOnlyStrings() bool {
	for _, id := range s.texts {
		if s.nested[id].NonString {
			return false
		}
	}
	return true
}
