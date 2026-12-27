package colabdecoder

import (
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"
)

func remember(m *memo, n, size int) Batch {
	b := Batch{Namespace: "content", Baseline: []byte{byte(n)}, Updates: [][]byte{make([]byte, size)}}
	m.put(b.digest(), b.size(), Decoded{Projection: object{"n": n}})
	return b
}

func TestOnlyTheExactInputIsRemembered(t *testing.T) {
	var m memo
	held := Batch{Namespace: "own", Baseline: []byte{1}, Updates: [][]byte{{2, 3}, {4}}}
	m.put(held.digest(), held.size(), Decoded{Projection: object{"a": []any{object{"b": "c"}}}})
	for name, other := range map[string]Batch{
		"namespace": {Namespace: "content", Baseline: []byte{1}, Updates: [][]byte{{2, 3}, {4}}},
		"baseline":  {Namespace: "own", Updates: [][]byte{{1}, {2, 3}, {4}}},
		"byte":      {Namespace: "own", Baseline: []byte{1}, Updates: [][]byte{{2, 3}, {5}}},
		"joined":    {Namespace: "own", Baseline: []byte{1}, Updates: [][]byte{{2, 3, 4}}},
		"trailing":  {Namespace: "own", Baseline: []byte{1}, Updates: [][]byte{{2, 3}, {4}, {}}},
		"split":     {Namespace: "own", Baseline: []byte{1}, Updates: [][]byte{{2}, {3, 4}}},
		"order":     {Namespace: "own", Baseline: []byte{1}, Updates: [][]byte{{4}, {2, 3}}},
		"prefix":    {Namespace: "own", Baseline: []byte{1}, Updates: [][]byte{{2, 3}}},
	} {
		if _, ok := m.get(other.digest()); ok {
			t.Errorf("another %s was answered", name)
		}
	}
	same := Batch{Namespace: "own", Baseline: []byte{1}, Updates: [][]byte{{2, 3}, {4}}}
	got, ok := m.get(same.digest())
	if !ok {
		t.Fatal("the same bytes were not remembered")
	}
	got.Projection.(object)["a"].([]any)[0].(object)["b"] = "changed"
	if again, _ := m.get(same.digest()); !reflect.DeepEqual(again.Projection, object{"a": []any{object{"b": "c"}}}) {
		t.Fatal("a caller changed the remembered projection")
	}
}

func TestRememberedInputsStayWithinTheirBounds(t *testing.T) {
	var m memo
	first := remember(&m, 0, 0)
	second := remember(&m, 1, 0)
	for n := 2; n < rememberedBatches; n++ {
		remember(&m, n, 0)
	}
	if _, ok := m.get(first.digest()); !ok {
		t.Fatal("an input within the bound was forgotten")
	}
	remember(&m, rememberedBatches, 0)
	if _, ok := m.get(second.digest()); ok || len(m.held) != rememberedBatches {
		t.Fatal("the least recently used input was kept")
	}
	half := remember(&m, 100, rememberedBytes/2-1)
	last := remember(&m, 101, rememberedBytes/2-1)
	if _, ok := m.get(half.digest()); !ok || m.bytes > rememberedBytes {
		t.Fatal("wrong byte bound", m.bytes)
	}
	remember(&m, 101, rememberedBytes/2-1)
	if len(m.held) != 2 || m.bytes != half.size()+last.size() {
		t.Fatal("an input was counted twice", len(m.held), m.bytes)
	}
	remember(&m, 102, rememberedBytes)
	if _, ok := m.get(last.digest()); !ok {
		t.Fatal("an input past the bound displaced another")
	}
}

// Callers hold no lock of their own: one child runs at a time, and the
// callers that waited for the same page share its answer.
func TestConcurrentReadsOfOnePageStartOneChild(t *testing.T) {
	fixture := newChildFixture(t, "")
	owner, err := NewOwner(fixture.program)
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.SetDeadline(time.Minute); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	children := map[int]bool{}
	var readers sync.WaitGroup
	for range 6 {
		readers.Go(func() {
			got, err := owner.Decode(Batch{Namespace: "content"}, nil)
			if err != nil {
				t.Error(err)
			}
			mu.Lock()
			defer mu.Unlock()
			children[got.ChildPID] = true
		})
	}
	readers.Wait()
	if len(children) != 1 {
		t.Fatalf("%d children for one page", len(children))
	}
	// A refusal is never remembered.
	for range 2 {
		if _, err := owner.Decode(Batch{Namespace: "content", Updates: [][]byte{{0xff}}}, nil); !errors.Is(err, ErrRejected) {
			t.Fatal(err)
		}
	}
	if len(owner.memo.held) != 1 {
		t.Fatal("a refusal was remembered")
	}
}
