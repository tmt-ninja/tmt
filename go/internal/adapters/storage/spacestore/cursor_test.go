package colabstore

import "testing"

func TestUnknownPrunedAndWrongNamespaceCursorsResyncAndZeroBootstrapsCheckpoint(t *testing.T) {
	s, _ := fixtureStore(t)
	ctx := t.Context()
	first, last := fixtureEnvelope(1, Content), fixtureEnvelope(2, Own)
	mustAppend(t, s, first, New)
	mustAppend(t, s, last, New)
	cp := last
	cp.Previous, cp.Bytes, cp.Hash, cp.Namespace = last.Hash, []byte("checkpoint"), [32]byte{8}, Content
	mustCheckpoint(t, s, cp, New)
	next, err := s.NamespaceNext(ctx, cp.Stream, Content, Cursor{})
	if err != nil || next == nil || next.Checkpoint || next.Hash != first.Hash {
		t.Fatalf("unpaired: %v %v", next, err)
	}
	own := cp
	own.Namespace, own.Hash, own.Bytes = Own, [32]byte{9}, []byte("own checkpoint")
	mustCheckpoint(t, s, own, New)
	for _, tc := range []struct {
		ns Namespace
		c  Cursor
	}{
		{Content, Cursor{1, first.Hash}}, {Content, Cursor{2, last.Hash}}, {Own, Cursor{9, [32]byte{8}}}, {Own, Cursor{2, cp.Hash}},
	} {
		if _, err = s.NamespaceNext(ctx, cp.Stream, tc.ns, tc.c); err != ErrResync {
			t.Fatalf("%v: %v", tc, err)
		}
	}
	if err = s.ResolveCursor(ctx, cp.Stream, Content, Cursor{1, first.Hash}, true); err != nil {
		t.Fatal(err)
	}
	next, err = s.NamespaceNext(ctx, cp.Stream, Content, Cursor{})
	if err != nil || next == nil || !next.Checkpoint || next.Hash != cp.Hash || string(next.Bytes) != "checkpoint" {
		t.Fatalf("bootstrap: %v %v", next, err)
	}
	next, err = s.NamespaceNext(ctx, own.Stream, Own, Cursor{2, own.Hash})
	if err != nil || next != nil {
		t.Fatalf("caught up: %v %v", next, err)
	}
}
