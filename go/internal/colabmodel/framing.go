package colabmodel

import (
	"encoding/binary"
	"math"
)

func frame(fields ...[]byte) ([]byte, error) {
	size := 0
	for _, field := range fields {
		if uint64(len(field)) > math.MaxUint32 || len(field) > math.MaxInt-size-4 {
			return nil, ErrInvalid
		}
		size += 4 + len(field)
	}
	out := make([]byte, 0, size)
	for _, field := range fields {
		out = binary.BigEndian.AppendUint32(out, uint32(len(field)))
		out = append(out, field...)
	}
	return out, nil
}

func splitFields(input []byte, count, max int) ([][]byte, error) {
	if len(input) > max || count < 0 || count > 256 {
		return nil, ErrInvalid
	}
	out := make([][]byte, 0, count)
	for range count {
		if len(input) < 4 {
			return nil, ErrInvalid
		}
		length := binary.BigEndian.Uint32(input)
		input = input[4:]
		if uint64(length) > uint64(len(input)) {
			return nil, ErrInvalid
		}
		out = append(out, input[:length:length])
		input = input[length:]
	}
	if len(input) != 0 {
		return nil, ErrInvalid
	}
	return out, nil
}

func encodeIDList(ids []string, core bool) ([]byte, error) {
	if len(ids) > 256 {
		return nil, ErrInvalid
	}
	out := make([]byte, 0, 4+40*len(ids))
	out = binary.BigEndian.AppendUint32(out, uint32(len(ids)))
	for i, id := range ids {
		valid := ValidGeneratedID
		if core {
			valid = ValidCoreID
		}
		if !valid(id) || i > 0 && ids[i-1] >= id {
			return nil, ErrInvalid
		}
		out = binary.BigEndian.AppendUint32(out, uint32(len(id)))
		out = append(out, id...)
	}
	return out, nil
}

// Fields splits exactly count length-prefixed fields filling input.
func Fields(input []byte, count, max int) ([][]byte, bool) {
	fields, err := splitFields(input, count, max)
	return fields, err == nil
}

// IDList frames an ascending list of generated (or, when core, Core) IDs.
func IDList(ids []string, core bool) ([]byte, bool) {
	list, err := encodeIDList(ids, core)
	return list, err == nil
}
