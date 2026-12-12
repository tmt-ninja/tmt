package colabdecoder

import (
	"slices"

	"github.com/reearth/ygo/encoding"
)

type structGroup struct {
	client, clock uint64
	structs       [][]byte
}

type deleteRanges struct {
	client uint64
	ranges [][2]uint64
}

// canonicalUpdate writes a V1 update as the native child does: client
// groups and delete-set clients from the highest client down, and an item
// linked by an origin without the parent-key bit, which only an item that
// names its parent may carry. Struct and range contents are unchanged.
func canonicalUpdate(update []byte) ([]byte, error) {
	d := encoding.NewDecoder(update)
	count, err := d.ReadVarUint()
	if err != nil || count > uint64(d.Remaining()) {
		return nil, ErrRejected
	}
	groups := make([]structGroup, 0, count)
	for range count {
		structs, errStructs := d.ReadVarUint()
		client, errClient := d.ReadVarUint()
		clock, errClock := d.ReadVarUint()
		if errStructs != nil || errClient != nil || errClock != nil || structs > uint64(d.Remaining()) {
			return nil, ErrRejected
		}
		group := structGroup{client: client, clock: clock, structs: make([][]byte, 0, structs)}
		for range structs {
			start := d.RemainingBytes()
			if _, _, err := scanStruct(d); err != nil {
				return nil, err
			}
			raw := slices.Clone(start[:len(start)-d.Remaining()])
			if raw[0]&(v1Origin|v1RightOrigin) != 0 {
				raw[0] &^= v1ParentSub
			}
			group.structs = append(group.structs, raw)
		}
		groups = append(groups, group)
	}
	clients, err := d.ReadVarUint()
	if err != nil || clients > uint64(d.Remaining()) {
		return nil, ErrRejected
	}
	deletes := make([]deleteRanges, 0, clients)
	for range clients {
		client, errClient := d.ReadVarUint()
		ranges, errRanges := d.ReadVarUint()
		if errClient != nil || errRanges != nil || ranges > uint64(d.Remaining()) {
			return nil, ErrRejected
		}
		entry := deleteRanges{client: client, ranges: make([][2]uint64, 0, ranges)}
		for range ranges {
			clock, errClock := d.ReadVarUint()
			length, errLength := d.ReadVarUint()
			if errClock != nil || errLength != nil {
				return nil, ErrRejected
			}
			entry.ranges = append(entry.ranges, [2]uint64{clock, length})
		}
		deletes = append(deletes, entry)
	}
	if d.HasContent() {
		return nil, ErrRejected
	}
	slices.SortStableFunc(groups, func(a, b structGroup) int { return compareDescending(a.client, b.client) })
	slices.SortStableFunc(deletes, func(a, b deleteRanges) int { return compareDescending(a.client, b.client) })
	e := encoding.NewEncoder()
	e.WriteVarUint(uint64(len(groups)))
	for _, group := range groups {
		e.WriteVarUint(uint64(len(group.structs)))
		e.WriteVarUint(group.client)
		e.WriteVarUint(group.clock)
		for _, raw := range group.structs {
			e.WriteRaw(raw)
		}
	}
	e.WriteVarUint(uint64(len(deletes)))
	for _, entry := range deletes {
		e.WriteVarUint(entry.client)
		e.WriteVarUint(uint64(len(entry.ranges)))
		for _, r := range entry.ranges {
			e.WriteVarUint(r[0])
			e.WriteVarUint(r[1])
		}
	}
	return e.Bytes(), nil
}

func compareDescending(a, b uint64) int {
	switch {
	case a > b:
		return -1
	case a < b:
		return 1
	}
	return 0
}
