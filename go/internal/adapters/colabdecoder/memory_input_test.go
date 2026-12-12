package colabdecoder

import "github.com/reearth/ygo/encoding"

// interleavedText is a fixed-size content update of n one-character runs
// typed alternately by two clients, each run linked to the one before it.
// Two clients keep neighbouring runs from merging, so the integrated
// document holds n items; its size is a function of n alone.
func interleavedText(n int) []byte { return interleaved(n, false) }

func interleavedMaps(n int) []byte { return interleaved(n, true) }

func interleaved(n int, maps bool) []byte {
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
			tag := byte(v1String)
			if maps {
				tag = v1Type
			}
			if k == 0 {
				e.WriteUint8(tag)
				e.WriteUint8(1)
				e.WriteVarString("html")
			} else {
				previous := first
				if (k-1)%2 == 1 {
					previous = second
				}
				e.WriteUint8(v1Origin | tag)
				e.WriteVarUint(uint64(previous))
				e.WriteVarUint(uint64((k - 1) / 2))
			}
			if maps {
				e.WriteUint8(1) // An empty nested map.
			} else {
				e.WriteVarString("x")
			}
		}
	}
	e.WriteVarUint(0)
	return e.Bytes()
}
