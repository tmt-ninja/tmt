package colabdecoder

import "github.com/reearth/ygo/encoding"

// interleavedText is a fixed-size content update of n one-character runs
// typed alternately by two clients, each run linked to the one before it.
// Two clients keep neighbouring runs from merging. n stays within ygo's
// 100,000 pending structs: the second client's runs wait for the first's.
func interleavedText(n int) []byte {
	const first, second = 2, 1 // Written from the higher client down.
	e := encoding.NewEncoder()
	e.WriteVarUint(2)
	for _, client := range []uint64{first, second} {
		parity := 0
		if client == second {
			parity = 1
		}
		e.WriteVarUint(uint64((n - parity + 1) / 2))
		e.WriteVarUint(client)
		e.WriteVarUint(0)
		for k := parity; k < n; k += 2 {
			if k == 0 {
				e.WriteUint8(v1String)
				e.WriteUint8(1)
				e.WriteVarString("html")
			} else {
				previous := first
				if (k-1)%2 == 1 {
					previous = second
				}
				e.WriteUint8(v1Origin | v1String)
				e.WriteVarUint(uint64(previous))
				e.WriteVarUint(uint64((k - 1) / 2))
			}
			e.WriteVarString("x")
		}
	}
	e.WriteVarUint(0)
	return e.Bytes()
}

// nestedMaps is a fixed-size content update of n empty nested maps in the
// page source, written by one client, each linked to the one before it. A
// nested type never merges with its neighbour and no struct waits for
// another, so the integrated document holds n types; its size is a function
// of n alone.
func nestedMaps(n int) []byte {
	const client = 1
	e := encoding.NewEncoder()
	e.WriteVarUint(1)
	e.WriteVarUint(uint64(n))
	e.WriteVarUint(client)
	e.WriteVarUint(0)
	for k := range n {
		if k == 0 {
			e.WriteUint8(v1Type)
			e.WriteUint8(1)
			e.WriteVarString("html")
		} else {
			e.WriteUint8(v1Origin | v1Type)
			e.WriteVarUint(client)
			e.WriteVarUint(uint64(k - 1))
		}
		e.WriteUint8(1) // An empty nested map.
	}
	e.WriteVarUint(0)
	return e.Bytes()
}
