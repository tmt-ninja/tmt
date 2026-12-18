package page

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

const rotatedAt = 2000000000000

// largeBlocks turns the page into a page of blocks whose content is over the
// 256 KiB one update may hold: a card with children, a table with a row,
// marked text, a fresh tombstone and one past the seven-day retention.
func (f *fixture) largeBlocks(t *testing.T) {
	t.Helper()
	edit := func(n int, kind, action string, at int, body Object) {
		t.Helper()
		e := colabdecoder.ContentEdit{Structured: Object{"kind": kind, "action": action, "body": body, "attribution": Object{"writerId": f.local.ID, "timeMs": json.Number(fmt.Sprint(at))}}}
		p, err := f.PrepareContent(t.Context(), f.read(t), f.local, id(n), e)
		check(t, err)
		f.commit(t, p, colabstore.New)
	}
	edit(100, "conversion", "page.convert", 100, Object{"convertedAt": json.Number("99")})
	edit(101, "blocks", "block.batch", 100, Object{"ops": []any{
		Object{"op": "insert", "id": id(1000), "type": "card", "props": Object{"title": "Card"}},
		Object{"op": "insert", "id": id(1001), "type": "table", "props": Object{"columns": []any{Object{"id": "a", "name": "A"}}}},
		Object{"op": "table", "id": id(1001), "action": "add-row", "row": id(1002), "cells": Object{"a": "cell"}},
	}})
	for batch := range 4 {
		var ops []any
		for i := range 10 {
			n := 1100 + batch*10 + i
			op := Object{"op": "insert", "id": id(n), "type": "paragraph", "text": strings.Repeat(fmt.Sprintf("🎈%d ", n*7919), 1000)}
			if i%2 == 0 {
				op["parent"] = id(1000)
			}
			ops = append(ops, op, Object{"op": "text", "id": id(n), "format": Object{"from": json.Number("1"), "to": json.Number("6"), "mark": "bold", "value": true}})
		}
		edit(102+batch, "blocks", "block.batch", 100, Object{"ops": ops})
	}
	edit(110, "blocks", "block.batch", 100, Object{"ops": []any{Object{"op": "delete", "id": id(1100)}}})
	edit(111, "blocks", "block.batch", rotatedAt, Object{"ops": []any{Object{"op": "delete", "id": id(1101)}}})
}

// Every operation that gives a page a new epoch builds its baseline from the
// whole page, which can be far over what one update may hold (#8105).
func TestEveryRotationCarriesABlockPageOverOneUpdate(t *testing.T) {
	revision := func(t *testing.T, f *fixture) uint64 {
		t.Helper()
		c, err := f.Store.Catalog(t.Context(), f.Key)
		check(t, err)
		n, ok := colabmodel.Decimal(c.Revision, false)
		if !ok {
			t.Fatal(c.Revision)
		}
		return n
	}
	member := func(t *testing.T, f *fixture) {
		t.Helper()
		enc, err := ecdh.X25519().GenerateKey(rand.Reader)
		check(t, err)
		_, err = f.ChangeMember(t.Context(), id(200), revision(t, f), colabstore.MemberChange{Operation: "member.add", ID: id(70), Role: "viewer", Sign: colabmodel.SigningPublicKey([32]byte{70}), Enc: [32]byte(enc.PublicKey().Bytes()), Pages: []string{id(1)}}, rotatedAt)
		check(t, err)
	}
	link := func(t *testing.T, f *fixture) {
		t.Helper()
		_, err := f.Transition(t.Context(), f.read(t), id(201), "page.share", Object{"mode": "link"}, nil)
		check(t, err)
		_, err = f.ChangeLink(t.Context(), id(202), revision(t, f), "", &colabstore.LinkSpec{ID: id(71), Role: "viewer", Pages: []string{id(1)}, Seed: [32]byte{71}}, rotatedAt)
		check(t, err)
	}
	for _, c := range []struct {
		name    string
		prepare func(*testing.T, *fixture)
		rotate  func(*testing.T, *fixture, *View) error
		// The caller folded the page itself, so only the baseline can fail.
		prebuilt bool
	}{
		{"advance", nil, func(t *testing.T, f *fixture, v *View) error {
			_, err := f.AdvanceEpoch(t.Context(), v, id(210), rotatedAt)
			return err
		}, true},
		{"share narrowed", link, func(t *testing.T, f *fixture, v *View) error {
			_, err := f.Transition(t.Context(), v, id(210), "page.share", Object{"mode": "private"}, nil)
			return err
		}, false},
		{"share made public", nil, func(t *testing.T, f *fixture, v *View) error {
			_, err := f.Transition(t.Context(), v, id(210), "page.share", Object{"mode": "public"}, nil)
			return err
		}, false},
		{"link removed", link, func(t *testing.T, f *fixture, _ *View) error {
			_, err := f.ChangeLink(t.Context(), id(210), revision(t, f), id(71), nil, rotatedAt)
			return err
		}, false},
		{"member removed", member, func(t *testing.T, f *fixture, _ *View) error {
			_, err := f.ChangeMember(t.Context(), id(210), revision(t, f), colabstore.MemberChange{Operation: "member.remove", ID: id(70), Pages: []string{id(1)}}, rotatedAt)
			return err
		}, false},
		{"device revoked", nil, func(t *testing.T, f *fixture, _ *View) error {
			_, err := f.RevokeRemote(t.Context(), f.other.ID, 2, rotatedAt)
			return err
		}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := setup(t)
			f.largeBlocks(t)
			if c.prepare != nil {
				c.prepare(t, f)
			}
			before := f.read(t)
			epoch := before.snapshot.Authority.Policy.Epoch
			same := func(v *View) bool {
				return v.snapshot.Authority.Policy.Epoch == epoch && v.Revision == before.Revision && reflect.DeepEqual(v.Content, before.Content)
			}

			// A rotation that cannot build its baseline changes nothing.
			check(t, f.Decoder.SetDeadline(time.Millisecond))
			if err := c.rotate(t, f, before); err == nil || c.prebuilt && !errors.Is(err, ErrBaseline) {
				t.Fatal("rotation without a baseline", err)
			}
			check(t, f.Decoder.SetDeadline(colabdecoder.Deadline))
			if !same(f.read(t)) {
				t.Fatal("a failed rotation changed the page")
			}

			check(t, c.rotate(t, f, before))
			after := f.read(t)
			if after.snapshot.Authority.Policy.Epoch != epoch+1 {
				t.Fatal("epoch", epoch, after.snapshot.Authority.Policy.Epoch)
			}
			want, got := object(before.Content["blocks"]), object(after.Content["blocks"])
			if got[id(1100)] != nil || got[id(1101)] == nil {
				t.Fatal("the new epoch purges only tombstones past retention")
			}
			delete(want, id(1100))
			if !reflect.DeepEqual(want, got) || !reflect.DeepEqual(before.Content["meta"], after.Content["meta"]) || before.Content["html"] != after.Content["html"] {
				t.Fatal("the new epoch changed the page")
			}
			p, err := f.PrepareContent(t.Context(), after, f.local, id(211), colabdecoder.ContentEdit{Structured: Object{"kind": "blocks", "action": "block.batch", "attribution": Object{"writerId": f.local.ID, "timeMs": json.Number("5")}, "body": Object{"ops": []any{Object{"op": "restore", "id": id(1101)}}}}})
			check(t, err)
			f.commit(t, p, colabstore.New)
		})
	}
}
