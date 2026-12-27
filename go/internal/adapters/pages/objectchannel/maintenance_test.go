package objectchannel

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pagefile"
	wire "github.com/tmt-ninja/tmt/go/internal/extobjects"
	"github.com/tmt-ninja/tmt/go/internal/extobjects/carrier"
	"github.com/tmt-ninja/tmt/go/internal/extstate"
	model "github.com/tmt-ninja/tmt/go/internal/pagemodel"
)

func TestMedia(t *testing.T) {
	raw, err := os.ReadFile("../../../../../extensions/tmt-page/contracts/vectors/attachment-media-type-v1.json")
	check(t, err)
	var v struct {
		Cases []struct{ Name, Hex, MediaType string }
	}
	check(t, json.Unmarshal(raw, &v))
	if len(v.Cases) == 0 {
		t.Fatal("missing media cases")
	}
	for _, tc := range v.Cases {
		input, err := hex.DecodeString(tc.Hex)
		check(t, err)
		if actual := pagefile.MediaType(input); actual != tc.MediaType {
			t.Fatalf("%s: got %s, want %s", tc.Name, actual, tc.MediaType)
		}
	}
}

func TestSlotBoundsAndRecovery(t *testing.T) {
	layout, err := extstate.OpenLayout(t.TempDir(), "colab", nil)
	check(t, err)
	s, err := OpenSlots(layout)
	check(t, err)
	page := vectors(t)[0].u.descriptor.Page
	var id string
	for i := range 16 {
		id, err = s.Stage(page, "asset.txt", "", []byte("hello"), uint64(i))
		check(t, err)
	}
	if _, err = s.Stage(page, "over.txt", "", nil, 20); !errors.Is(err, ErrFull) {
		t.Fatal("unbounded allocation")
	}
	if _, err = s.load("../" + id); !errors.Is(err, ErrInvalid) {
		t.Fatal("path accepted")
	}
	release, err := s.claim(t.Context(), id, true)
	check(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = s.claim(ctx, id, true); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled claimant acquired slot")
	}
	check(t, s.Sweep(t.Context(), nil, nil, shortAge+16))
	release()
	s, err = OpenSlots(layout)
	check(t, err)
	pending, err := s.Pending()
	check(t, err)
	if len(pending) != 1 || pending[0].Slot != id || pending[0].State != "unsealed" {
		t.Fatal("busy slot did not survive")
	}
	file := filepath.Join(s.dir, id, "source")
	check(t, os.Remove(file))
	outside := filepath.Join(t.TempDir(), "private")
	check(t, os.WriteFile(outside, []byte("untouched"), 0600))
	check(t, os.Symlink(outside, file))
	x, err := s.load(id)
	check(t, err)
	if _, err = x.read("source", model.AttachmentPlaintextBytes); err == nil {
		t.Fatal("followed source symlink")
	}
	check(t, s.Sweep(t.Context(), nil, nil, shortAge+17))
	raw, err := os.ReadFile(outside)
	check(t, err)
	if string(raw) != "untouched" {
		t.Fatal("outside file changed")
	}
}

func TestSweepInvalidSlotDoesNotBlockDoneSlot(t *testing.T) {
	layout, err := extstate.OpenLayout(t.TempDir(), "colab", nil)
	check(t, err)
	s, err := OpenSlots(layout)
	check(t, err)
	const now = 2000000000000
	check(t, s.makeDir())
	bad := filepath.Join(s.dir, strings.Repeat("0", 32))
	check(t, os.Mkdir(bad, 0700))
	check(t, os.WriteFile(filepath.Join(bad, "slot.json"), []byte("{"), 0600))
	created := time.UnixMilli(now - shortAge + 1)
	check(t, os.Chtimes(bad, created, created))

	u := vectors(t)[0].u
	d := u.descriptor
	done := slot{dir: filepath.Join(s.dir, strings.Repeat("f", 32)), record: record{
		Version: 1, Page: d.Page, Filename: d.Filename,
		Sealed: &frozen{u.begin.TransferID.String(), u.base, d},
	}}
	check(t, os.Mkdir(done.dir, 0700))
	check(t, done.finish(now-shortAge))
	_, err = s.load(filepath.Base(done.dir))
	check(t, err)
	check(t, s.Sweep(t.Context(), nil, nil, now))
	if _, err := os.Lstat(done.dir); !os.IsNotExist(err) {
		t.Fatal("aged done slot survived the earlier invalid record")
	}
	check(t, private(bad))
	check(t, s.Sweep(t.Context(), nil, nil, now+1))
	if _, err := os.Lstat(bad); !os.IsNotExist(err) {
		t.Fatal("expired invalid slot survived")
	}
}

// A record that cannot be read now may hold a repair that still has to be made.
func TestSweepKeepsASlotItCannotReadNow(t *testing.T) {
	layout, err := extstate.OpenLayout(t.TempDir(), "colab", nil)
	check(t, err)
	s, err := OpenSlots(layout)
	check(t, err)
	const now = 2000000000000
	const created = now - shortAge - 1
	u := vectors(t)[0].u
	d := u.descriptor
	stage := func(replaces string) *slot {
		t.Helper()
		id, err := s.Stage(d.Page, d.Filename, replaces, []byte("staged"), created)
		check(t, err)
		x, err := s.load(id)
		check(t, err)
		return x
	}
	repair := stage("83241719-d4e1-4623-81b2-20451681acee")
	repair.Sealed = &frozen{u.begin.TransferID.String(), u.base, d}
	check(t, repair.finish(created))
	other := stage("")
	check(t, os.Chtimes(repair.dir, time.UnixMilli(created), time.UnixMilli(created)))
	record := filepath.Join(repair.dir, "slot.json")
	check(t, os.Chmod(record, 0))
	if err := s.Sweep(t.Context(), nil, nil, now); !errors.Is(err, os.ErrPermission) {
		t.Fatal(err)
	}
	if _, err := os.Lstat(other.dir); !os.IsNotExist(err) {
		t.Fatal("the unread slot kept another one", err)
	}
	check(t, os.Chmod(record, 0600))
	check(t, s.Sweep(t.Context(), nil, nil, now))
	x, err := s.load(filepath.Base(repair.dir))
	check(t, err)
	if !x.repairPending() {
		t.Fatal(x.record)
	}
}

func TestSweepAbandonedStage(t *testing.T) {
	layout, err := extstate.OpenLayout(t.TempDir(), "colab", nil)
	check(t, err)
	s, err := OpenSlots(layout)
	check(t, err)
	const now = 2000000000000
	check(t, s.makeDir())
	dir, err := os.MkdirTemp(s.dir, ".stage-")
	check(t, err)
	source := filepath.Join(dir, "source")
	check(t, os.WriteFile(source, []byte("private"), 0600))
	created := time.UnixMilli(now - shortAge)
	check(t, os.Chtimes(dir, created, created))
	outside := t.TempDir()
	check(t, os.Chtimes(outside, created, created))
	link := filepath.Join(s.dir, ".stage-link")
	check(t, os.Symlink(outside, link))
	check(t, os.Symlink(outside, filepath.Join(s.dir, strings.Repeat("a", 32))))
	public := filepath.Join(s.dir, ".stage-public")
	check(t, os.Mkdir(public, 0700))
	check(t, os.Chmod(public, 0755))
	check(t, os.Chtimes(public, created, created))

	check(t, s.Sweep(t.Context(), nil, nil, now-1))
	check(t, private(dir))
	s.allocate.Lock()
	err = s.Sweep(t.Context(), nil, nil, now)
	s.allocate.Unlock()
	check(t, err)
	raw, err := os.ReadFile(source)
	check(t, err)
	if string(raw) != "private" {
		t.Fatal("active staging changed")
	}
	check(t, s.Sweep(t.Context(), nil, nil, now))
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatal("abandoned plaintext staging survived")
	}
	for _, path := range []string{outside, link, public, filepath.Join(s.dir, strings.Repeat("a", 32))} {
		_, err := os.Lstat(path)
		check(t, err)
	}
}

func TestGrace(t *testing.T) {
	a, b, c, d, e := wire.Bytes32{1}, wire.Bytes32{2}, wire.Bytes32{3}, wire.Bytes32{4}, wire.Bytes32{5}
	listed := []wire.Listed{{OpaqueKey: a}, {OpaqueKey: b}, {OpaqueKey: c}, {OpaqueKey: d}}
	refs := References{a: true}
	clocks := Clocks{a: 1, c: 10, d: graceMS + 100, e: 1}
	forget, start, due := plan(listed, refs, clocks, graceMS+9)
	if len(forget) != 2 || len(start) != 1 || start[0].OpaqueKey != b || len(due) != 0 {
		t.Fatal("premature cleanup")
	}
	for _, k := range forget {
		if k != a && k != e {
			t.Fatal("lost live clock")
		}
	}
	_, _, due = plan(listed, refs, clocks, graceMS+10)
	if len(due) != 1 || due[0].OpaqueKey != c {
		t.Fatal("incorrect grace boundary")
	}
}

func TestAlteredTargetAndSpentCall(t *testing.T) {
	p := pair(t)
	v := vectors(t)[0]
	d := v.u.descriptor
	scope := PeerScope{Binding: p.owner, Space: d.Space, Page: d.Page, Epoch: d.Epoch, Principal: d.AuthorDevice, Authorize: func(ctx context.Context, _ wire.Method, got model.AttachmentDescriptor, base string) ([32]byte, error) {
		if got != d || base != v.u.base {
			return [32]byte{}, ErrDenied
		}
		return [32]byte{}, nil
	}}
	peer, err := p.client.Peer(scope)
	check(t, err)
	changed, err := Freeze(d, "v1:"+strings.Repeat("ef", 32), transferID)
	check(t, err)
	if _, err = peer.Begin(t.Context(), changed); !errors.Is(err, ErrDenied) {
		t.Fatal("changed target admitted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = peer.Begin(ctx, v.u); !errors.Is(err, ErrUnavailable) {
		t.Fatal("late request")
	}
	if p.client.next != 0 || len(peer.retained) != 0 {
		t.Fatal("refused call allocated state")
	}
}

type retention struct {
	policy Policy
	clocks Clocks
	edit   bool
	held   bool
}

func (s *retention) Policy(context.Context, string) (Policy, error) { return s.policy, nil }
func (s *retention) References(context.Context, string, Policy) (References, error) {
	return References{}, nil
}
func (s *retention) Clocks(context.Context, string) (Clocks, error) { return s.clocks, nil }
func (s *retention) Clear(context.Context, string) error            { return ErrInvalid }
func (s *retention) Update(_ context.Context, _ string, forget []wire.Bytes32, start []wire.Listed, now uint64) error {
	for _, k := range forget {
		delete(s.clocks, k)
	}
	for _, x := range start {
		s.clocks[x.OpaqueKey] = now
	}
	return nil
}
func (s *retention) Exclusive(_ context.Context, f func() error) error {
	if s.edit {
		s.policy.Fence[0]++
	}
	s.held = true
	defer func() { s.held = false }()
	return f()
}

func TestCleanupRechecksPageUnderExclusion(t *testing.T) {
	for _, edit := range []bool{true, false} {
		p := connect(t, carrier.NegotiateSync)
		layout, err := extstate.OpenLayout(t.TempDir(), "colab", nil)
		check(t, err)
		slots, err := OpenSlots(layout)
		check(t, err)
		v := vectors(t)[0].u
		b := v.begin
		policy := Policy{Space: v.descriptor.Space, Epoch: 1, Writable: true, HistoryCurrent: true}
		store := &retention{policy: policy, clocks: Clocks{b.OpaqueKey: 1}, edit: edit}
		done := make(chan error, 1)
		go func() {
			_, err := slots.Cleanup(t.Context(), p.client, store, v.descriptor.Page, graceMS+1)
			done <- err
		}()
		var counter wire.Counter
		serve := func(call wire.Call, answer wire.Success, projection wire.Disclosure) {
			t.Helper()
			req := p.next().(*wire.Request)
			if req.Call != call || req.Origin.Mounted {
				t.Fatal("unexpected cleanup request")
			}
			admit := func(step wire.Checkpoint, d wire.Disclosure) {
				counter++
				check(t, p.Send(&wire.Admit{Generation: p.Generation(), RequestID: req.RequestID, CallbackID: counter, Boundary: step, Operation: wire.Operation{Input: call.(wire.AdmitInput), Disclosure: d}}))
				if p.next().(*wire.Admission).Decision != wire.DecisionAllow {
					t.Fatal("cleanup refused")
				}
			}
			admit(wire.CheckpointAcquire, nil)
			if call.Method().Mutates() {
				admit(wire.CheckpointEffect, nil)
			}
			admit(wire.CheckpointDisclose, projection)
			check(t, p.Send(&wire.ResultFrame{Generation: p.Generation(), RequestID: req.RequestID, Method: call.Method(), Success: answer}))
		}
		entry := wire.Listed{OpaqueKey: b.OpaqueKey, PayloadSHA256: b.PayloadSHA256, PayloadBytes: b.PayloadBytes, AdoptedAtMs: 1}
		serve(wire.ListInput{Namespace: b.Namespace, Limit: wire.ListEntries}, wire.Listing{Entries: []wire.Listed{entry}}, wire.DisclosedListed{Count: 1})
		if edit {
			if !errors.Is(<-done, ErrDenied) || store.clocks[b.OpaqueKey] != 1 || p.client.next != 1 {
				t.Fatal("edited page removed object or clock")
			}
		} else {
			serve(wire.RemoveInput{Namespace: b.Namespace, OpaqueKey: b.OpaqueKey, PayloadSHA256: b.PayloadSHA256, PayloadBytes: b.PayloadBytes}, wire.Removed{}, wire.DisclosedRemoved{})
			check(t, <-done)
			if len(store.clocks) != 0 || store.held {
				t.Fatal("cleanup did not finish")
			}
		}
	}
}

func TestSlotReopenAcceptsOnlyLegacyMediaAndCanonicalID(t *testing.T) {
	layout, err := extstate.OpenLayout(t.TempDir(), "colab", nil)
	check(t, err)
	s, err := OpenSlots(layout)
	check(t, err)
	d := vectors(t)[0].u.descriptor
	id, err := s.Stage(d.Page, "photo.png", d.AttachmentID, []byte("staged"), 42)
	check(t, err)
	if !validID(id) {
		t.Fatalf("invalid slot %q", id)
	}
	for _, bad := range []string{"", id[:31], id + "0", "../" + id, strings.Repeat("A", 32), strings.Repeat("g", 32)} {
		if _, err := s.load(bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("slot %q: %v", bad, err)
		}
	}
	dir := filepath.Join(s.dir, id)
	check(t, private(dir))
	for _, name := range []string{"source", "slot.json"} {
		info, err := os.Lstat(filepath.Join(dir, name))
		check(t, err)
		if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
			t.Fatalf("%s mode %s", name, info.Mode())
		}
	}
	path := filepath.Join(dir, "slot.json")
	raw, err := os.ReadFile(path)
	check(t, err)
	s, err = OpenSlots(layout)
	check(t, err)
	for _, tc := range []struct {
		prefix string
		valid  bool
	}{
		{`{"mediaType":"old","extra":1,`, false},
		{`{"mediaType":"old","mediaType":"new",`, false},
		{`{"mediaType":"old",`, true},
	} {
		check(t, os.WriteFile(path, append([]byte(tc.prefix), raw[1:]...), 0600))
		x, err := s.load(id)
		if !tc.valid {
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("expected malformed slot refusal, got %v", err)
			}
			continue
		}
		check(t, err)
		if x.Legacy != nil || x.Replaces != d.AttachmentID || x.Filename != "photo.png" || x.Page != d.Page || x.Created != 42 {
			t.Fatal("legacy key changed durable state")
		}
		b, err := x.read("source", model.AttachmentPlaintextBytes)
		check(t, err)
		if string(b) != "staged" {
			t.Fatal("staged bytes changed")
		}
	}
}

func TestConcurrentStageSharesCapAndRepairRetainsCapacity(t *testing.T) {
	layout, err := extstate.OpenLayout(t.TempDir(), "colab", nil)
	check(t, err)
	s, err := OpenSlots(layout)
	check(t, err)
	u := vectors(t)[0].u
	d := u.descriptor
	const replaces = "83241719-d4e1-4623-81b2-20451681acee"
	const count = 20
	type result struct {
		id  string
		err error
	}
	start := make(chan struct{})
	results := make(chan result, count)
	for i := range count {
		go func() {
			<-start
			id, err := s.Stage(d.Page, d.Filename, replaces, []byte("staged"), uint64(i))
			results <- result{id, err}
		}()
	}
	close(start)
	ids := map[string]bool{}
	full := 0
	for range count {
		r := <-results
		if errors.Is(r.err, ErrFull) {
			full++
			continue
		}
		if r.err != nil || !validID(r.id) || ids[r.id] {
			t.Errorf("unexpected allocation %q: %v", r.id, r.err)
		}
		ids[r.id] = true
	}
	if full != 4 || len(ids) != 16 {
		t.Fatalf("%d allocated, %d refused", len(ids), full)
	}
	pending, err := s.Pending()
	check(t, err)
	if len(pending) != 16 {
		t.Fatalf("pending slots %d", len(pending))
	}
	x, err := s.load(pending[0].Slot)
	check(t, err)
	x.Sealed = &frozen{u.begin.TransferID.String(), u.base, d}
	check(t, x.finish(42))
	if _, err := s.Stage(d.Page, d.Filename, "", nil, 43); !errors.Is(err, ErrFull) {
		t.Fatalf("pending repair released slot: %v", err)
	}
	s, err = OpenSlots(layout)
	check(t, err)
	pending, err = s.Pending()
	check(t, err)
	if len(pending) != 16 || pending[0].State != "pendingRepair" {
		t.Fatal("pending repair lost on reopen")
	}
	x, err = s.load(pending[0].Slot)
	check(t, err)
	x.Repaired = true
	check(t, x.save())
	_, err = s.Stage(d.Page, d.Filename, "", nil, 44)
	check(t, err)
	if _, err := s.Stage(d.Page, d.Filename, "", nil, 45); !errors.Is(err, ErrFull) {
		t.Fatalf("released more than one slot: %v", err)
	}
	check(t, s.Sweep(t.Context(), nil, nil, 42+shortAge-1))
	_, err = s.load(filepath.Base(x.dir))
	check(t, err)
	check(t, s.Sweep(t.Context(), nil, nil, 42+shortAge))
	if _, err := os.Lstat(x.dir); !os.IsNotExist(err) {
		t.Fatalf("settled slot remained: %v", err)
	}
}

func TestCleanupRequiresWritableCurrentHistoryAndNonpublicPage(t *testing.T) {
	for mask := range 16 {
		p := Policy{Deleted: mask&1 != 0, Writable: mask&2 != 0, HistoryCurrent: mask&4 != 0, Public: mask&8 != 0}
		if p.eligible() != (mask == 6) {
			t.Errorf("unexpected eligibility %+v", p)
		}
	}
}

func TestPageOfNamesAStagedSlotsPageAndNothingElse(t *testing.T) {
	layout, err := extstate.OpenLayout(t.TempDir(), "colab", nil)
	check(t, err)
	s, err := OpenSlots(layout)
	check(t, err)
	page := "20000000-0000-4000-8000-0000000000aa"
	id, err := s.Stage(page, "notes.txt", "", []byte("notes"), 2000000000000)
	check(t, err)
	if got, ok := s.PageOf(id); !ok || got != page {
		t.Fatal(got, ok)
	}
	for _, unknown := range []string{strings.Repeat("f", 32), "../x", ""} {
		if _, ok := s.PageOf(unknown); ok {
			t.Fatal(unknown)
		}
	}
}
