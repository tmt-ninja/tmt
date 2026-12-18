package colabdecoder

import (
	"bytes"
	"slices"
	"sync"
)

// A remembered projection keeps its whole input beside it, and on an old page
// that is many times the text it shows. These bounds keep the pages being
// worked on, not the whole space.
const (
	rememberedBatches = 64
	rememberedBytes   = 32 << 20
)

// memo remembers projections by the exact bytes they were decoded from, the
// last used at the end. Decoding depends on nothing else, so an equal input
// needs no child: the answer is the one a child gave. It says nothing about
// who may read a page or whether the input is still the stored one.
type memo struct {
	mu    sync.Mutex
	held  []remembered
	bytes int
}

type remembered struct {
	batch   Batch
	size    int
	decoded Decoded
}

func (m *memo) get(batch Batch) (Decoded, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.index(batch)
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
// The input is shared: no caller writes to bytes it has decoded.
func (m *memo) put(batch Batch, decoded Decoded) {
	size := batch.size()
	if size > rememberedBytes {
		return
	}
	decoded.Projection = copied(decoded.Projection)
	m.mu.Lock()
	defer m.mu.Unlock()
	if i := m.index(batch); i >= 0 {
		m.bytes -= m.held[i].size
		m.held = slices.Delete(m.held, i, i+1)
	}
	m.held = append(m.held, remembered{batch, size, decoded})
	m.bytes += size
	for len(m.held) > rememberedBatches || m.bytes > rememberedBytes {
		m.bytes -= m.held[0].size
		m.held = slices.Delete(m.held, 0, 1)
	}
}

func (m *memo) index(batch Batch) int {
	return slices.IndexFunc(m.held, func(r remembered) bool {
		return r.batch.Namespace == batch.Namespace && bytes.Equal(r.batch.Baseline, batch.Baseline) &&
			slices.EqualFunc(r.batch.Updates, batch.Updates, bytes.Equal)
	})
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
