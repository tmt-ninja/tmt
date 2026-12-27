package colabdecoder

import (
	"crypto/sha256"
	"encoding/binary"
	"slices"
	"sync"
)

// A projection costs memory in step with the input it came from. These bounds
// keep the pages being worked on, not the whole space.
const (
	rememberedBatches = 64
	rememberedBytes   = 32 << 20
)

// memo remembers projections by the digest of the exact bytes they were decoded
// from, the last used at the end. Decoding depends on nothing else, so an equal input
// needs no child: the answer is the one a child gave. It says nothing about
// who may read a page or whether the input is still the stored one.
type memo struct {
	mu    sync.Mutex
	held  []remembered
	bytes int
}

type remembered struct {
	input   [32]byte
	size    int
	decoded Decoded
}

// digest names a batch's input. Every part carries its length, so no other
// split, order or namespace has the same name.
func (b Batch) digest() [32]byte {
	h := sha256.New()
	part := func(raw []byte) {
		h.Write(binary.BigEndian.AppendUint64(nil, uint64(len(raw))))
		h.Write(raw)
	}
	part([]byte(b.Namespace))
	part(b.Baseline)
	for _, update := range b.Updates {
		part(update)
	}
	return [32]byte(h.Sum(nil))
}

func (m *memo) has(input [32]byte) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.index(input) >= 0
}

func (m *memo) get(input [32]byte) (Decoded, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.index(input)
	if i < 0 {
		return Decoded{}, false
	}
	entry := m.held[i]
	m.held = append(slices.Delete(m.held, i, i+1), entry)
	out := entry.decoded
	out.Projection = copied(out.Projection)
	return out, true
}

// put keeps a copy of the projection, because its caller may change theirs.
func (m *memo) put(input [32]byte, size int, decoded Decoded) {
	if size > rememberedBytes {
		return
	}
	decoded.Projection = copied(decoded.Projection)
	m.mu.Lock()
	defer m.mu.Unlock()
	if i := m.index(input); i >= 0 {
		m.bytes -= m.held[i].size
		m.held = slices.Delete(m.held, i, i+1)
	}
	m.held = append(m.held, remembered{input, size, decoded})
	m.bytes += size
	for len(m.held) > rememberedBatches || m.bytes > rememberedBytes {
		m.bytes -= m.held[0].size
		m.held = slices.Delete(m.held, 0, 1)
	}
}

func (m *memo) index(input [32]byte) int {
	return slices.IndexFunc(m.held, func(r remembered) bool { return r.input == input })
}

func copied(value any) any {
	switch value := value.(type) {
	case object:
		out := make(object, len(value))
		for k, e := range value {
			out[k] = copied(e)
		}
		return out
	case []any:
		out := make([]any, len(value))
		for i, e := range value {
			out[i] = copied(e)
		}
		return out
	}
	return value
}
