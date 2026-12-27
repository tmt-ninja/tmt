package page

import (
	"bytes"
	"crypto/ecdh"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	mathrand "math/rand"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// board is a private page of blocks that only the local writer wrote.
type board struct {
	*fixture
	page string
	op   int
}

func newBoard(t *testing.T) *board {
	t.Helper()
	b := &board{setup(t), id(5), 1000}
	check(t, b.Create(t.Context(), b.page, b.local, Object{"html": "", "meta": Object{"title": "Board", "pageType": "blocks"}, "blocks": Object{}}))
	return b
}
func (b *board) share(t *testing.T, mode string) {
	t.Helper()
	_, err := b.Transition(t.Context(), b.read(t), b.next(), "page.share", Object{"mode": mode}, nil)
	check(t, err)
}

func (b *board) read(t *testing.T) *View {
	t.Helper()
	v, err := b.Read(t.Context(), b.page)
	check(t, err)
	return v
}
func (b *board) next() string { b.op++; return id(b.op) }
func (b *board) prepare(t *testing.T, v *View, at uint64, ops ...any) (*Publication, error) {
	return b.PrepareContent(t.Context(), v, b.local, b.next(), colabdecoder.ContentEdit{Structured: Object{"kind": "blocks", "action": "block.batch", "body": Object{"ops": ops}, "attribution": Object{"writerId": b.local.ID, "timeMs": json.Number(number(at))}}})
}
func (b *board) edit(t *testing.T, at uint64, ops ...any) {
	t.Helper()
	p, err := b.prepare(t, b.read(t), at, ops...)
	check(t, err)
	if p != nil {
		b.commit(t, p, colabstore.New)
	}
}

// clean is what the serve does when a tail is due.
func (b *board) clean(t *testing.T, now uint64) bool {
	t.Helper()
	p, err := b.PurgeDeleted(t.Context(), b.read(t), b.local, b.next(), now)
	check(t, err)
	_, err = b.Compact(t.Context(), b.read(t), b.local, b.local.ID)
	check(t, err)
	return p != nil
}
func insert(n int, text string) Object {
	return Object{"op": "insert", "id": id(n), "type": "paragraph", "text": text}
}
func remove(n int) Object { return Object{"op": "delete", "id": id(n)} }

const week = colabschema.PurgeAfterMillis

func stored(v *View) (n int) {
	for _, parts := range v.streams {
		for _, part := range parts[colabstore.Content] {
			n += len(part)
		}
	}
	return
}

// A device that stopped at any earlier revision and then applies what it
// missed, in full or from the new checkpoint, shows the page the owner shows.
func TestPurgeGivesEveryDeviceTheSamePage(t *testing.T) {
	for seed := range int64(6) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			r := mathrand.New(mathrand.NewSource(seed))
			b := newBoard(t)
			if seed%2 == 1 {
				b.share(t, "link")
			}
			now, next := uint64(1), 10000
			live, gone := map[int]bool{}, map[int]uint64{}
			type device struct{ seen [][]byte }
			var devices []device
			var history [][]byte // every content update in order
			update := func() {
				parts := b.read(t).streams[b.local.ID][colabstore.Content]
				history = append(history, parts[len(parts)-1])
			}
			update()
			for step := range 24 {
				now += uint64(r.Int63n(int64(week) / 2))
				var ops []any
				for range 1 + r.Intn(3) {
					pick := func(m map[int]bool) int {
						for n := next; n > 10000; n-- {
							if m[n] && r.Intn(3) == 0 {
								return n
							}
						}
						return 0
					}
					n := pick(live)
					switch c := r.Intn(4); {
					case n == 0 || c == 0:
						next++
						ops = append(ops, insert(next, strings.Repeat(fmt.Sprint(r.Int()), 40)))
						live[next] = true
					case c == 1:
						ops = append(ops, remove(n))
						delete(live, n)
						gone[n] = now
					default:
						ops = append(ops, Object{"op": "text", "id": id(n), "set": strings.Repeat(fmt.Sprint(r.Int()), 40), "base": str(object(object(object(b.read(t).Content["blocks"])[id(n)])["text"])["s"])})
						if c == 3 {
							ops = ops[:len(ops)-1]
							next++
							ops = append(ops, insert(next, "more"))
							live[next] = true
						}
					}
				}
				// One batch never edits a block twice here.
				seen := map[any]bool{}
				once := ops[:0]
				for _, op := range ops {
					if k := object(op)["id"]; !seen[k] {
						seen[k] = true
						once = append(once, op)
					} else if n := object(op)["op"]; n == "delete" {
						for key := range gone {
							if id(key) == k {
								delete(gone, key)
								live[key] = true
							}
						}
					}
				}
				b.edit(t, now, once...)
				update()
				if r.Intn(3) == 0 {
					devices = append(devices, device{append([][]byte{}, history...)})
				}
				if step%6 != 5 {
					continue
				}
				before := b.read(t)
				p, err := b.PurgeDeleted(t.Context(), before, b.local, b.next(), now)
				check(t, err)
				if p != nil {
					update()
				}
				_, err = b.Compact(t.Context(), b.read(t), b.local, b.local.ID)
				check(t, err)
				after := b.read(t)
				blocks := object(after.Content["blocks"])
				for n, at := range gone {
					if due := now > at+week; due == (blocks[id(n)] != nil) {
						t.Fatal("block", n, "deleted at", at, "now", now, "kept", !due)
					}
				}
				for n := range live {
					if !reflect.DeepEqual(blocks[id(n)], object(before.Content["blocks"])[id(n)]) {
						t.Fatal("a live block changed", n)
					}
				}
				checkpoint := after.streams[b.local.ID][colabstore.Content]
				if len(checkpoint) != 1 {
					t.Fatal("not combined", len(checkpoint))
				}
				for i, d := range append(devices, device{}) {
					for name, updates := range map[string][][]byte{
						"checkpoint": append(append([][]byte{}, d.seen...), checkpoint[0]),
						"in full":    append(append(append([][]byte{}, d.seen...), history...), checkpoint[0]),
						"reversed":   append(append([][]byte{}, checkpoint[0]), d.seen...),
					} {
						got, err := b.Decoder.Decode(colabdecoder.Batch{Namespace: "content", Updates: updates}, nil)
						if err != nil || !reflect.DeepEqual(got.Projection, any(after.Content)) {
							t.Fatal("device", i, name, "shows another page", err)
						}
					}
				}
			}
		})
	}
}

// Stored content follows what the page shows, not how long it has been used.
func TestStoredSizeTracksLiveBlocks(t *testing.T) {
	b := newBoard(t)
	text := func(n int) string { return strings.Repeat(fmt.Sprintf("%09d ", n*7919), 250) }
	base := []any{}
	for n := range 20 {
		base = append(base, insert(2000+n, text(n)))
	}
	b.edit(t, 1, base...)
	b.clean(t, 1)
	small := stored(b.read(t))
	now := uint64(1)
	for round := range 6 {
		now += week / 2
		ops := []any{}
		for n := range 20 {
			set := text(1000*(round+1) + n)
			was := str(object(object(object(b.read(t).Content["blocks"])[id(2000+n)])["text"])["s"])
			ops = append(ops, Object{"op": "text", "id": id(2000 + n), "set": set, "base": was}, insert(3000+round*20+n, text(n)))
		}
		b.edit(t, now, ops...)
		ops = nil
		for n := range 20 {
			ops = append(ops, remove(3000+round*20+n))
		}
		b.edit(t, now, ops...)
		b.clean(t, now)
		// Three rounds of deletes can still be restored.
		if n := stored(b.read(t)); n > 6*small {
			t.Fatalf("round %d stores %d bytes for a page of %d", round, n, small)
		}
	}
	now += 2 * week
	b.edit(t, now, insert(9000, "last"))
	b.clean(t, now)
	if n := stored(b.read(t)); n > small+small/2 {
		t.Fatalf("%d bytes for a page of %d", n, small)
	}
	if n := len(object(b.read(t).Content["blocks"])); n != 21 {
		t.Fatal("blocks", n)
	}
}

func TestPurgeOfALargePageAndWhatPointsAtIt(t *testing.T) {
	b := newBoard(t)
	text := strings.Repeat("0123456789", 600)
	b.edit(t, 1, Object{"op": "insert", "id": id(2000), "type": "card"}, Object{"op": "insert", "id": id(2001), "type": "card"},
		Object{"op": "insert", "id": id(2002), "type": "todo", "parent": id(2000), "text": "asked", "props": Object{"thread": id(77)}},
		Object{"op": "insert", "id": id(2003), "type": "paragraph", "parent": id(2000), "text": "beside it"},
		Object{"op": "insert", "id": id(2004), "type": "paragraph", "parent": id(2001), "text": "under"})
	for batch := range 3 {
		ops := []any{}
		for n := range 30 {
			ops = append(ops, insert(2100+batch*100+n, text))
		}
		b.edit(t, 1, ops...)
	}
	b.edit(t, 5, remove(2000), remove(2001))
	if stored(b.read(t)) < 512<<10 {
		t.Fatal("the fixture must be over one update")
	}
	// Exactly at the retention a block can still be restored.
	if b.clean(t, 5+week) {
		t.Fatal("purged within the retention")
	}
	stale := b.read(t)
	if !b.clean(t, 6+week) {
		t.Fatal("nothing purged")
	}
	blocks := object(b.read(t).Content["blocks"])
	if blocks[id(2001)] != nil || blocks[id(2004)] != nil || blocks[id(2003)] != nil || len(blocks) != 92 {
		t.Fatal("the deleted card's subtree stayed", len(blocks))
	}
	// The browser adds an Ask's to-do again to a page that lacks it.
	if object(blocks[id(2002)])["parent"] != id(2000) || object(blocks[id(2000)])["deleted"] == nil {
		t.Fatal("an Ask's to-do was purged")
	}
	var refused *colabschema.BlockRefused
	for _, late := range []Object{
		{"op": "restore", "id": id(2001)},
		{"op": "insert", "id": id(2500), "type": "paragraph", "parent": id(2001), "text": "late"},
		{"op": "text", "id": id(2004), "set": "late", "base": "under"},
	} {
		if _, err := b.prepare(t, b.read(t), 9, late); !errors.As(err, &refused) || refused.Code != "COLAB_BLOCK_NOT_FOUND" {
			t.Fatal("a late edit was not refused", late, err)
		}
	}
	// One prepared before the purge loses to it.
	p, err := b.prepare(t, stale, 9, Object{"op": "restore", "id": id(2001)})
	check(t, err)
	if raw, _, err := b.Commit(t.Context(), p); err != nil || !bytes.Contains(raw, []byte("COLAB_STALE_BASE")) {
		t.Fatal(string(raw), err)
	}
	if b.clean(t, 7+week) {
		t.Fatal("purged twice")
	}
}

// A crash after the purge's update leaves a whole page; the next compaction
// frees the bytes.
func TestPurgeSurvivesACrashBeforeItsCheckpoint(t *testing.T) {
	b := newBoard(t)
	b.share(t, "link")
	b.edit(t, 1, insert(2000, "kept"), insert(2001, strings.Repeat("gone", 5000)))
	b.edit(t, 1, remove(2001))
	p, err := b.PurgeDeleted(t.Context(), b.read(t), b.local, b.next(), 2+week)
	check(t, err)
	// Reopen the durable store with a cold decoder before attempting the pair.
	check(t, b.Store.Close())
	b.Store, err = colabstore.Open(t.Context(), b.root, nil)
	check(t, err)
	b.fixture = b.restarted(t)
	between := b.read(t)
	if p == nil || len(object(between.Content["blocks"])) != 1 || stored(between) < 20_000 {
		t.Fatal("the update alone removes the block and frees nothing")
	}
	if p, err := b.PurgeDeleted(t.Context(), between, b.local, b.next(), 2+week); err != nil || p != nil {
		t.Fatal("purged again", err)
	}
	b.clean(t, 2+week)
	if after := b.read(t); !reflect.DeepEqual(after.Content, between.Content) || stored(after) > 2000 {
		t.Fatal("bytes stayed", stored(after))
	}
}

// Discussion from a different writer and the owner's replies use own streams.
// Pair the other writer's stream too, so its empty content checkpoint is present.
func (b *board) discuss(t *testing.T) {
	t.Helper()
	var d struct{ Thread, Comment Object }
	readVector(t, "discussion-v1", &d)
	for _, record := range []Object{d.Thread, d.Comment} {
		record["spaceId"], record["pageId"] = b.Key.SpaceID(), b.page
	}
	chat := maps.Clone(d.Thread)
	chat["threadId"], chat["anchor"] = b.other.ID, nil
	p, err := b.PrepareOwn(t.Context(), b.read(t), b.other, b.next(), []Record{
		{"threads", id(3) + ":1", d.Thread}, {"threads", b.other.ID + ":1", chat},
	})
	check(t, err)
	b.commit(t, p, colabstore.New)
	_, err = b.Compact(t.Context(), b.read(t), b.other, b.other.ID)
	check(t, err)
	message := maps.Clone(d.Comment)
	message["thread"], message["messageId"], message["body"] = Object{"writer": b.other.ID, "id": b.other.ID}, id(6), "Chat"
	answer := maps.Clone(d.Comment)
	answer["messageId"], answer["questionId"], answer["body"] = id(7), id(8), "Friday"
	p, err = b.PrepareOwn(t.Context(), b.read(t), b.local, b.next(), []Record{
		{"messages", id(5) + ":1", d.Comment}, {"messages", id(6) + ":1", message}, {"messages", id(7) + ":1", answer},
	})
	check(t, err)
	b.commit(t, p, colabstore.New)
}

func TestContentCollectionAndItsCommitFences(t *testing.T) {
	enc := func(t *testing.T) [32]byte {
		key, err := ecdh.X25519().GenerateKey(rand.Reader)
		check(t, err)
		return [32]byte(key.PublicKey().Bytes())
	}
	exec := func(t *testing.T, b *board, query string, args ...any) {
		db, err := sql.Open("sqlite", filepath.Join(b.root, "colab", "space.db")+"?_pragma=busy_timeout(5000)")
		check(t, err)
		defer db.Close()
		_, err = db.Exec(query, args...)
		check(t, err)
	}
	share := func(mode string) func(*testing.T, *board) {
		return func(t *testing.T, b *board) {
			b.share(t, mode)
		}
	}
	member := func(t *testing.T, b *board) {
		// A page created before member sharing was retired can still have a
		// signed grant. Load it as history without a member management API.
		head := b.read(t).snapshot.Authority.Head
		sign, encryption := colabmodel.SigningPublicKey([32]byte{70}), enc(t)
		body, err := json.Marshal(Object{"memberId": id(70), "role": "viewer", "pages": []string{b.page},
			"signKey": base64.RawURLEncoding.EncodeToString(sign[:]), "encKey": base64.RawURLEncoding.EncodeToString(encryption[:])})
		check(t, err)
		entry, err := b.Key.SignStatement(&head, "member.add", body)
		check(t, err)
		verified, err := entry.VerifyNext(b.Key.SpaceID(), b.Key.OwnerPublic(), &head)
		check(t, err)
		raw, err := entry.JSON()
		check(t, err)
		rev := fmt.Sprintf("%020d", verified.Head.Revision)
		exec(t, b, "INSERT INTO membership_log VALUES (?,?,?)", rev, verified.Head.Hash[:], raw)
		exec(t, b, "UPDATE owner_state SET revision=?,hash=?", rev, verified.Head.Hash[:])
		if grant, ok := b.read(t).snapshot.Authority.Principal("member", id(70)); !ok || grant.Role != "viewer" {
			t.Fatal("lost historical member")
		}
	}
	shared := map[string]func(*testing.T, *board){"link": share("link"), "member": member}
	blocked := map[string]func(*testing.T, *board){
		"public advances epoch": share("public"),
		"archived": func(t *testing.T, b *board) {
			_, err := b.Transition(t.Context(), b.read(t), b.next(), "page.archive", nil, nil)
			check(t, err)
		},
		"new epoch": func(t *testing.T, b *board) {
			_, err := b.AdvanceEpoch(t.Context(), b.read(t), b.next(), 2)
			check(t, err)
		},
		"pinned checkpoint": func(t *testing.T, b *board) {
			exec(t, b, "UPDATE checkpoints SET pinned=1 WHERE page=? AND namespace='content'", b.page)
		},
		"another writer": func(t *testing.T, b *board) {
			p, err := b.PrepareContent(t.Context(), b.read(t), b.other, b.next(), colabdecoder.ContentEdit{Structured: Object{"kind": "title", "action": "page.title", "body": Object{"title": "Theirs"}, "attribution": Object{"writerId": b.other.ID, "timeMs": json.Number("1")}}})
			check(t, err)
			b.commit(t, p, colabstore.New)
		},
	}
	filled := func(t *testing.T) *board {
		b := newBoard(t)
		b.edit(t, 1, insert(2000, "kept"), insert(2001, strings.Repeat("gone", 5000)))
		_, err := b.Compact(t.Context(), b.read(t), b.local, b.local.ID)
		check(t, err)
		b.edit(t, 1, remove(2001))
		return b
	}
	// What a formerly synced page still has on record holds nothing: cloud
	// publishing is gone, and no reader catches up from a cloud copy.
	t.Run("formerly synced", func(t *testing.T) {
		t.Parallel()
		b := filled(t)
		exec(t, b, "INSERT INTO cloud_page_rows VALUES (?,'1',0)", b.page)
		exec(t, b, "INSERT INTO cloud_publications VALUES (?,'1',?,zeroblob(32),'owner','1','1')", b.page, b.local.ID)
		if !b.clean(t, 2+week) || stored(b.read(t)) > 2000 {
			t.Fatal("a retired cloud record keeps deleted text")
		}
	})
	for name, grant := range shared {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := filled(t)
			grant(t, b)
			b.discuss(t)
			b.edit(t, 2, Object{"op": "text", "id": id(2000), "base": "kept", "set": strings.Repeat("old", 8000)})
			b.edit(t, 3, Object{"op": "text", "id": id(2000), "base": strings.Repeat("old", 8000), "set": "kept"})
			before := b.read(t)
			if due, again := b.CleanupDue(t.Context(), before, b.local, week+1); due || again != week+2 || b.clean(t, week+1) {
				t.Fatal("lost the last millisecond of the restore window", due, again)
			}
			if current := b.read(t); stored(current) >= stored(before)-20_000 || !reflect.DeepEqual(before.Content, current.Content) {
				t.Fatal("combining should free the replaced text and keep the restorable block")
			}
			b.edit(t, week+1, Object{"op": "restore", "id": id(2001)})
			if block := object(object(b.read(t).Content["blocks"])[id(2001)]); object(block["text"])["s"] != strings.Repeat("gone", 5000) {
				t.Fatal("restore lost the text")
			}
			b.edit(t, week+2, remove(2001))
			if due, _ := b.CleanupDue(t.Context(), b.read(t), b.local, 2*week+3); !due || !b.clean(t, 2*week+3) {
				t.Fatal("shared deletion never became due")
			}
			after := b.read(t)
			if blocks := object(after.Content["blocks"]); len(blocks) != 1 || blocks[id(2000)] == nil || stored(after) > 2000 {
				t.Fatal("purge did not free the deleted block", stored(after))
			}
			if before.snapshot.Secret != after.snapshot.Secret || after.snapshot.Authority.Policy.Epoch != 1 || before.snapshot.Authority.PublicationHead() != after.snapshot.Authority.PublicationHead() {
				t.Fatal("collection changed the key, epoch or grants")
			}
			discussion := before.Conversations()
			if len(discussion.Threads) != 2 || len(discussion.Threads[0].Comments)+len(discussion.Threads[1].Comments) != 3 ||
				!reflect.DeepEqual(before.Own, after.Own) || !reflect.DeepEqual(discussion, after.Conversations()) {
				t.Fatal("collection changed the discussion")
			}
			if err := b.DiscardHistory(t.Context(), after, b.local, 2*week+4); !errors.Is(err, ErrNoHistory) {
				t.Fatal("recovery disagrees with compaction", err)
			}
		})
	}
	for name, block := range blocked {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := filled(t)
			block(t, b)
			before := b.read(t)
			if !before.snapshot.Authority.Policy.Writable() {
				if p, err := b.PreparePurge(t.Context(), before, b.local, b.next(), 2+week); p != nil || err != nil {
					t.Fatal("prepared a purge of an archived page", err)
				}
			} else if b.clean(t, 2+week) {
				t.Fatal("purged")
			}
			if b.read(t).snapshot.Authority.Policy.Epoch == 1 && stored(b.read(t)) < 20_000 {
				t.Fatal("dropped deleted text someone may still read")
			}
			if !reflect.DeepEqual(before.Content, b.read(t).Content) {
				t.Fatal("changed the page")
			}
			v := b.read(t)
			err := b.DiscardHistory(t.Context(), v, b.local, 2)
			if !errors.Is(err, ErrHistoryBlocked) || b.read(t).Revision != v.Revision {
				t.Fatal("discard", err)
			}
		})
	}
	// Prepare both writes before every race, including the pin.
	maps.Copy(blocked, shared)
	blocked["removal"] = func(t *testing.T, b *board) { b.share(t, "private") }
	for name, race := range blocked {
		t.Run("race with "+name, func(t *testing.T) {
			t.Parallel()
			b := filled(t)
			if name == "removal" {
				b.share(t, "link")
			}
			v := b.read(t)
			p, err := b.PreparePurge(t.Context(), v, b.local, b.next(), 2+week)
			check(t, err)
			c, err := b.PrepareCompact(t.Context(), v, b.local, b.local.ID)
			check(t, err)
			if p == nil || !c.collect {
				t.Fatal("nothing prepared")
			}
			race(t, b)
			before := b.read(t)
			err = b.CommitPurge(t.Context(), p)
			if !before.snapshot.Authority.Policy.Writable() {
				// An archive denies the writer at admission, before the commit fence.
				if !errors.Is(err, colabmodel.ErrInvalid) {
					t.Fatal("archived writer", err)
				}
			} else if !errors.Is(err, colabstore.ErrConflict) && !errors.Is(err, colabstore.ErrStaleEpoch) {
				t.Fatal("stale purge", err)
			}
			if err := b.CommitCompact(t.Context(), c); !errors.Is(err, colabstore.ErrConflict) {
				t.Fatal("stale checkpoint", err)
			}
			if after := b.read(t); after.Revision != before.Revision || !reflect.DeepEqual(after.Content, before.Content) {
				t.Fatal("an aborted purge changed the page")
			}
		})
	}
}

func TestCollectedReplayMismatchCommitsTheOrdinaryMerge(t *testing.T) {
	b := newBoard(t)
	b.share(t, "link")
	b.edit(t, 1, insert(2000, "earlier"))
	ctx := t.Context()
	stale, err := b.Decoder.RebuildContent(b.read(t).streams[b.local.ID][colabstore.Content], nil)
	check(t, err)
	b.edit(t, 2, Object{"op": "text", "id": id(2000), "base": "earlier", "set": "latest"})
	v := b.read(t)
	if err := b.checkReplacement(ctx, v, b.local.ID, colabstore.Content, stale.Merged); !errors.Is(err, ErrInvalid) {
		t.Fatal("expected a valid checkpoint of a different page state", err)
	}
	want, err := b.Decoder.Merge("content", v.streams[b.local.ID][colabstore.Content], nil)
	check(t, err)
	c, err := b.preparePair(ctx, v, b.local, b.local.ID, stale.Merged)
	check(t, err)
	if c.collect || c.Merged == 0 {
		t.Fatal("did not fall back to the ordinary merge")
	}
	check(t, b.CommitCompact(ctx, c))
	got := b.read(t)
	parts := got.streams[b.local.ID][colabstore.Content]
	if len(parts) != 1 || !bytes.Equal(parts[0], want) || !reflect.DeepEqual(got.Content, v.Content) {
		t.Fatal("stored checkpoint differs from the ordinary merge")
	}
	b.edit(t, 3, Object{"op": "text", "id": id(2000), "base": "latest", "set": "after"})
}

// The serve prepares an idle page's cleanup with no lock held. A write that
// lands meanwhile wins, and nothing of the cleanup is stored.
func TestACleanupPreparedBeforeAWriteIsRefused(t *testing.T) {
	b := newBoard(t)
	b.share(t, "link")
	b.edit(t, 1, insert(2000, "kept"), insert(2001, "gone"))
	b.edit(t, 1, remove(2001))
	v := b.read(t)
	purge, err := b.PreparePurge(t.Context(), v, b.local, b.next(), 2+week)
	check(t, err)
	compaction, err := b.PrepareCompact(t.Context(), v, b.local, b.local.ID)
	check(t, err)
	if purge == nil || compaction.Merged == 0 || !compaction.collect {
		t.Fatal("nothing prepared")
	}
	b.edit(t, 2, insert(2002, "meanwhile"))
	before := b.read(t)
	if before.snapshot.Authority.PublicationHead() != v.snapshot.Authority.PublicationHead() ||
		before.snapshot.Authority.Policy.Epoch != v.snapshot.Authority.Policy.Epoch ||
		reflect.DeepEqual(before.snapshot.Cuts, v.snapshot.Cuts) || before.Revision == v.Revision {
		t.Fatal("expected only the stream cuts to move under a fixed head and epoch")
	}
	if err := b.CommitPurge(t.Context(), purge); !errors.Is(err, colabstore.ErrConflict) {
		t.Fatal("purge", err)
	}
	if err := b.CommitCompact(t.Context(), compaction); !errors.Is(err, colabstore.ErrConflict) {
		t.Fatal("compaction", err)
	}
	if after := b.read(t); after.Revision != before.Revision || !reflect.DeepEqual(after.Content, before.Content) {
		t.Fatal("a refused cleanup changed the page")
	}
	if !b.clean(t, 2+week) || len(object(b.read(t).Content["blocks"])) != 2 {
		t.Fatal("the next pass did not clean it")
	}
}
