package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

func TestWorkspaceHeadlessDestination(t *testing.T) {
	folder := t.TempDir()
	saved := BuiltinSnapshot{CapturedAtMs: 1}
	for _, name := range []string{"worker", "other"} {
		saved.Members = append(saved.Members, BuiltinMember{Cwd: &folder, Identity: SnapshotIdentity{
			ID: name, Name: name, Binding: name, Lifetime: "saved", Headless: name == "worker", Session: new("same"),
		}})
	}
	wire, err := EncodeBuiltin(saved)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := DecodeBuiltin(wire)
	if err != nil || !snapshot.Members[0].Identity.Headless || snapshot.Members[1].Identity.Headless || *snapshot.Members[0].Identity.Session != "same" {
		t.Fatalf("snapshot: %+v, %v", snapshot, err)
	}
	if _, err := DecodeBuiltin(bytes.Replace(wire, []byte(`"headless":true`), []byte(`"headless":"true"`), 1)); err == nil {
		t.Fatal("accepted a non-boolean mode")
	}
	source := builtinSource(BuiltinRestoreChoice{document: BuiltinDocument{snapshot: snapshot}})
	if members := source.Members(); len(members) != 2 || !members[0].Headless || members[1].Headless {
		t.Fatalf("listed %+v", members)
	}
	for _, destination := range []string{"", "pty"} {
		choice, _ := source.BuiltinMembers()
		choice.Destination = destination
		live := map[core.IdentityID]bool{}
		check := func(_ context.Context, member BuiltinMember) (BuiltinMemberPreview, error) {
			action := "resumable"
			if live[core.IdentityID(member.Identity.ID)] {
				action = "live"
			}
			return BuiltinMemberPreview{Name: member.Identity.Name, Action: action}, nil
		}
		start := func(_ context.Context, id core.IdentityID, cwd string, fresh, headless bool) BuiltinRestoreStart {
			if live[id] || fresh || cwd != folder || headless != (id == "worker" && destination == "") {
				t.Fatalf("destination %q: %s, %s, fresh=%t headless=%t", destination, id, cwd, fresh, headless)
			}
			live[id] = true
			return BuiltinRestoreStart{}
		}
		rows := choice.restoreBuiltin(t.Context(), false, check, start, nil)
		want := "pty"
		if destination == "" {
			want = "headless"
		}
		if len(live) != 2 || rows[0].retryCommand("") != "cd "+core.CommandWord(folder)+" && "+flavor.Binary+" resume --host "+want+" -- worker" {
			t.Fatalf("destination %q: %+v", destination, rows)
		}
		for _, row := range choice.restoreBuiltin(t.Context(), false, check, start, nil) {
			if row.Reason != "live" {
				t.Fatalf("second restore: %+v", row)
			}
		}
	}
}

func TestWorkspaceBuiltinCodecAndGenerationInventory(t *testing.T) {
	wire := []byte(`{"version":1,"host":"pty","capturedAtMs":7,"members":[{"cwd":null,"identity":{"id":"same","name":"Worker","lifetime":"saved","binding":"first","harness":null,"session":null,"mode":null,"channel":false}},{"cwd":"/tmp/private","identity":{"id":"same","name":"Worker","lifetime":"saved","binding":"second","harness":"codex","session":null,"mode":null,"channel":null}}]}`)
	snapshot, err := DecodeBuiltin(wire)
	if err != nil || snapshot.agents() != 1 || len(snapshot.Members) != 2 {
		t.Fatalf("built-in fixture = %+v, %v", snapshot, err)
	}
	encoded, err := EncodeBuiltin(snapshot)
	if err != nil || !bytes.Equal(wire, encoded) {
		t.Fatalf("native wire round trip = %s, %v", encoded, err)
	}
	snapshot.Members[1].Identity.Binding = "first"
	if _, err := EncodeBuiltin(snapshot); err == nil {
		t.Fatal("accepted second member with the same binding")
	}

	root := home.Root{Dir: t.TempDir()}
	store := filepath.Join(root.Dir, "workspace", "pty")
	if err := os.MkdirAll(store, 0700); err != nil {
		t.Fatal(err)
	}
	digest := digestHex(wire)
	id := "g:" + digest
	if err := os.WriteFile(filepath.Join(store, "auto-"+digest+".json"), wire, 0600); err != nil {
		t.Fatal(err)
	}
	index := func(agents int) []byte {
		return fmt.Appendf(nil, `{"version":1,"protected":%q,"entries":[{"id":%q,"capturedAtMs":7,"panes":2,"agents":%d,"shrink":false}]}`, id, id, agents)
	}
	path := filepath.Join(store, "generations.json")
	if err := os.WriteFile(path, index(1), 0600); err != nil {
		t.Fatal(err)
	}
	rows, err := InventoryBuiltin(root)
	if err != nil || len(rows) != 1 || rows[0].Generation == nil || *rows[0].Generation != id ||
		!rows[0].Protected || rows[0].Panes != 2 || rows[0].Agents != 1 {
		t.Fatalf("built-in inventory = %+v, %v", rows, err)
	}
	for _, selector := range []string{"", id} {
		doc, err := AcquireBuiltin(root, selector)
		if err != nil || !bytes.Equal(doc.bytes, wire) || doc.entry.Generation == nil ||
			*doc.entry.Generation != id || !doc.entry.Protected {
			t.Fatalf("acquire %q = %+v, %v", selector, doc.entry, err)
		}
		if selector != "" && (doc.entry.Name == nil || *doc.entry.Name != selector) {
			t.Fatalf("explicit generation selector = %+v", doc.entry)
		}
	}
	if err := os.WriteFile(path, index(2), 0600); err != nil {
		t.Fatal(err)
	}
	if rows, err := InventoryBuiltin(root); err != nil || len(rows) != 0 || len(DamagedFiles(root, "pty", "")) != 1 {
		t.Fatalf("a generation with mismatched distinct-member count is listed as %+v, %v", rows, err)
	}
}

// The action order follows native builtin.rs::the_preview_uses_current_durable_state_never_the_recorded_annotation.
func TestWorkspaceBuiltinPreviewUsesCurrentDurableState(t *testing.T) {
	base := t.TempDir()
	gone := filepath.Join(base, "gone")
	stale := uint64(2)
	remembered := &core.ResumeSession{Driver: "codex", Mode: "independent", ProviderSession: "session"}
	staleSession := *remembered
	staleSession.StaleAtMs = &stale
	for _, test := range []struct {
		action string
		active bool
		live   pty.MemberState
		cwd    *string
		saved  *core.ResumeSession
	}{
		{action: "identity_missing", cwd: &base},
		{action: "live", active: true, live: pty.MemberRunning, cwd: &base, saved: remembered},
		{action: "folder_missing", active: true, cwd: &gone, saved: remembered},
		{action: "stale_requires_retry", active: true, cwd: &base, saved: &staleSession},
		{action: "resumable", active: true, cwd: &base, saved: remembered},
		{action: "ended", active: true, live: pty.MemberEnded, cwd: &base, saved: remembered},
		{action: "no_remembered_session", active: true, cwd: &base},
	} {
		member := BuiltinMember{Cwd: test.cwd, Identity: SnapshotIdentity{ID: "old-id", Name: "Recorded"}}
		if got := builtinMemberAction(member, test.saved, test.live, test.active, false); got != test.action {
			t.Errorf("want %q, got %q", test.action, got)
		}
	}
}

func TestWorkspaceModeChangeWithAMissingPeer(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	root.Config = filepath.Join(root.Dir, "config.json")
	worker := BuiltinMember{Identity: SnapshotIdentity{ID: "worker", Name: "Worker", Binding: "old", Lifetime: "saved"}}
	peer := BuiltinMember{Identity: SnapshotIdentity{ID: "peer", Name: "Peer", Binding: "peer", Lifetime: "saved"}}
	save := func(at uint64, members ...BuiltinMember) {
		t.Helper()
		ok, err := publishBuiltinEvent(t.Context(), root, func(context.Context) (BuiltinSnapshot, error) {
			return BuiltinSnapshot{CapturedAtMs: at, Members: members}, nil
		})
		if err != nil || !ok {
			t.Fatalf("save at %d: %t, %v", at, ok, err)
		}
	}
	save(1, peer, worker)
	for i, mode := range []bool{true, false} {
		worker.Identity.Headless = mode
		worker.Identity.Binding = fmt.Sprintf("next-%d", i)
		worker.Cwd = new("/" + worker.Identity.Binding)
		save(uint64(i+2), worker)
		doc, err := AcquireBuiltin(root, "")
		if err != nil || len(doc.snapshot.Members) != 2 || doc.snapshot.Members[0].Identity.ID != "peer" {
			t.Fatalf("lost the peer: %+v, %v", doc.snapshot, err)
		}
		got := doc.snapshot.Members[1]
		if got.Identity.Headless != mode || got.Identity.Binding != worker.Identity.Binding || got.Cwd == nil || *got.Cwd != *worker.Cwd {
			t.Fatalf("wrong recovery choice: %+v", got)
		}
	}
}

func TestWorkspaceBuiltinPublicationProtectsMissingMembersAndAddsNewOnes(t *testing.T) {
	dir := t.TempDir()
	root := home.Root{Dir: dir, Config: filepath.Join(dir, "config.json")}
	storePath := filepath.Join(root.Dir, "workspace", "pty")
	if err := os.MkdirAll(storePath, 0700); err != nil {
		t.Fatal(err)
	}
	build := func(at uint64, ids ...string) BuiltinSnapshot {
		var snapshot BuiltinSnapshot
		snapshot.CapturedAtMs = at
		for _, id := range ids {
			snapshot.Members = append(snapshot.Members, BuiltinMember{Identity: SnapshotIdentity{
				ID: id, Name: id, Lifetime: "saved", Binding: "binding-" + id,
			}})
		}
		return snapshot
	}
	legacy, err := EncodeBuiltin(build(1, "a", "b", "c"))
	if err != nil {
		t.Fatal(err)
	}
	legacy = append(legacy, '\n')
	if err := os.WriteFile(filepath.Join(storePath, "latest.json"), legacy, 0600); err != nil {
		t.Fatal(err)
	}
	publish := func(snapshot BuiltinSnapshot, want bool) {
		t.Helper()
		got, err := publishBuiltinEvent(t.Context(), root, func(context.Context) (BuiltinSnapshot, error) {
			return snapshot, nil
		})
		if got != want || err != nil {
			t.Fatalf("published = %v, want %v, error = %v", got, want, err)
		}
	}
	// Main Rust builtin.rs::a_member_started_after_an_unexplained_end_joins_the_baseline.
	publish(build(2, "a", "b"), true)
	id := "g:" + digestHex(legacy)
	first, err := AcquireBuiltin(root, "")
	if err != nil || first.entry.Generation == nil || *first.entry.Generation != id ||
		!first.entry.Protected || !bytes.Equal(first.bytes, legacy) {
		t.Fatalf("one unexplained exit changed baseline: %+v, %v", first.entry, err)
	}
	inventory, err := InventoryBuiltin(root)
	if err != nil || len(inventory) != 2 || inventory[0].Generation == nil || !inventory[0].Shrink {
		t.Fatalf("selectable shrink = %+v, %v", inventory, err)
	}
	smaller := inventory[0]
	for _, selection := range []struct {
		selector, digest string
		consent          bool
	}{
		{selector: *smaller.Generation, consent: true},
		{selector: *smaller.Generation, digest: smaller.Digest},
		{selector: "", digest: first.entry.Digest},
	} {
		prepared, err := PrepareBuiltinRestore(root, selection.selector, selection.digest)
		if err != nil || prepared.RequiresConsent != selection.consent {
			t.Fatalf("restore selection %+v = %+v, %v", selection, prepared, err)
		}
	}
	if _, err := PrepareBuiltinRestore(root, *smaller.Generation, first.entry.Digest); !errors.Is(err, ErrSnapshotChanged) {
		t.Fatalf("restore accepted another generation's digest: %v", err)
	}
	publish(build(3, "a", "b"), false)
	publish(build(4, "a", "b", "d"), true)
	next, err := AcquireBuiltin(root, "")
	listed := func(snapshot BuiltinSnapshot) BuiltinSnapshot {
		snapshot.Listed = true
		return snapshot
	}
	want, encodeErr := EncodeBuiltin(listed(build(4, "a", "b", "c", "d")))
	if err != nil || encodeErr != nil || !next.entry.Protected || next.entry.Shrink || !bytes.Equal(next.bytes, want) {
		t.Fatalf("new member did not join protected baseline: %s, %v, %v", next.bytes, err, encodeErr)
	}
	if forgot, err := ForgetBuiltinMember(t.Context(), root, "c", 5); err != nil || !forgot {
		t.Fatalf("forget stopped member: %v, %v", forgot, err)
	}
	reduced, err := AcquireBuiltin(root, "")
	want, encodeErr = EncodeBuiltin(listed(build(5, "a", "b", "d")))
	if err != nil || encodeErr != nil || !reduced.entry.Protected || reduced.entry.Shrink || !bytes.Equal(reduced.bytes, want) {
		t.Fatalf("intentional stop did not advance protected baseline: %s, %v, %v", reduced.bytes, err, encodeErr)
	}
	if forgot, err := ForgetBuiltinMember(t.Context(), root, "c", 6); err != nil || forgot {
		t.Fatalf("repeated forget = %v, %v", forgot, err)
	}

}

func TestWorkspaceBuiltinEventChecksPolicyAndPrivateStoreBeforeCapture(t *testing.T) {
	dir := t.TempDir()
	root := home.Root{Dir: dir, Config: filepath.Join(dir, "config.json")}
	captureCalls := 0
	capture := func(ctx context.Context) (BuiltinSnapshot, error) {
		captureCalls++
		return BuiltinSnapshot{CapturedAtMs: 1}, ctx.Err()
	}
	if err := os.WriteFile(root.Config, []byte(`{"workspace":{"snapshotEnabled":false}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if published, err := publishBuiltinEvent(t.Context(), root, capture); published || err != nil || captureCalls != 0 {
		t.Fatalf("disabled built-in event = %v, %v; calls %d", published, err, captureCalls)
	}
	workspace := filepath.Join(dir, "workspace")
	if _, err := os.Lstat(workspace); !os.IsNotExist(err) {
		t.Fatalf("disabled capture created store: %v", err)
	}
	if err := os.Remove(root.Config); err != nil {
		t.Fatal(err)
	}
	foreign := t.TempDir()
	if err := os.Symlink(foreign, workspace); err != nil {
		t.Fatal(err)
	}
	if published, err := publishBuiltinEvent(t.Context(), root, capture); published || err == nil || captureCalls != 0 {
		t.Fatalf("symlinked store admitted event = %v, %v; calls %d", published, err, captureCalls)
	}
	if _, err := os.Lstat(filepath.Join(foreign, "pty")); !os.IsNotExist(err) {
		t.Fatalf("creation followed the symlink: %v", err)
	}
	if err := os.Remove(workspace); err != nil {
		t.Fatal(err)
	}
	if published, err := publishBuiltinEvent(t.Context(), root, capture); !published || err != nil || captureCalls != 1 {
		t.Fatalf("built-in event bootstrap = %v, %v; calls %d", published, err, captureCalls)
	}
	locked, err := openPublicationKey(root, builtinStoreKey)
	if err != nil {
		t.Fatal(err)
	}
	defer locked.close()
	if published, err := publishBuiltinEvent(t.Context(), root, capture); published || err != nil || captureCalls != 1 {
		t.Fatalf("contended event = %v, %v; calls %d", published, err, captureCalls)
	}
}

func TestWorkspaceBuiltinEventDiscardsAnObservationThatSpentItsBudget(t *testing.T) {
	dir := t.TempDir()
	root := home.Root{Dir: dir, Config: filepath.Join(dir, "config.json")}
	initial := BuiltinSnapshot{CapturedAtMs: 5}
	if got, err := publishBuiltinEvent(t.Context(), root, func(context.Context) (BuiltinSnapshot, error) {
		return initial, nil
	}); !got || err != nil {
		t.Fatalf("initial capture = %v, %v", got, err)
	}
	indexPath := filepath.Join(dir, "workspace", "pty", "generations.json")
	index, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	got, err := publishBuiltinEvent(ctx, root, func(context.Context) (BuiltinSnapshot, error) {
		cancel()
		return BuiltinSnapshot{CapturedAtMs: 6, Members: []BuiltinMember{
			{Identity: SnapshotIdentity{ID: "new", Name: "New", Lifetime: "saved", Binding: "new-binding"}},
		}}, nil
	})
	if got || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled capture = %v, %v", got, err)
	}
	if after, err := os.ReadFile(indexPath); err != nil || !bytes.Equal(after, index) {
		t.Fatalf("cancelled capture changed generations: %s, %v", after, err)
	}
	latest, err := AcquireBuiltin(root, "")
	if err != nil || latest.snapshot.CapturedAtMs != initial.CapturedAtMs || len(latest.snapshot.Members) != 0 {
		t.Fatalf("cancelled capture changed the preferred snapshot: %+v, %v", latest.snapshot, err)
	}
}

func TestWorkspaceBuiltinCaptureEventLeavesAnAbsentDatabaseAbsent(t *testing.T) {
	dir := t.TempDir()
	root := home.Root{Dir: dir, Config: filepath.Join(dir, "config.json"),
		Database: filepath.Join(dir, flavor.DatabaseName)}
	if published, err := CaptureBuiltinEvent(t.Context(), root); !published || err != nil {
		t.Fatalf("first event = %v, %v", published, err)
	}
	document, err := AcquireBuiltin(root, "")
	if err != nil || !document.entry.Protected || document.entry.Generation == nil ||
		len(document.snapshot.Members) != 0 {
		t.Fatalf("empty built-in capture = %+v, %v", document.entry, err)
	}
	if published, err := CaptureBuiltinEvent(t.Context(), root); published || err != nil {
		t.Fatalf("repeated empty event = %v, %v", published, err)
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if _, err := os.Lstat(root.Database + suffix); !os.IsNotExist(err) {
			t.Fatalf("optional capture created storage %q: %v", suffix, err)
		}
	}
}

func TestWorkspaceBuiltinRestoreRechecksMembersInOrder(t *testing.T) {
	var snapshot BuiltinSnapshot
	for _, id := range []string{"a", "b", "c"} {
		cwd := "/work/" + id
		snapshot.Members = append(snapshot.Members, BuiltinMember{Cwd: &cwd,
			Identity: SnapshotIdentity{ID: id, Name: id}})
	}
	choice := BuiltinRestoreChoice{document: BuiltinDocument{snapshot: snapshot}}
	live := map[string]bool{"b": true}
	var checked, started, progress []string
	check := func(ctx context.Context, member BuiltinMember) (BuiltinMemberPreview, error) {
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > builtinCheckWithin {
			t.Fatalf("per-member recheck is unbounded: %v", deadline)
		}
		id := member.Identity.ID
		checked = append(checked, id)
		action := "resumable"
		if live[id] {
			action = "live"
		} else if id == "c" {
			action = "no_remembered_session"
		}
		return BuiltinMemberPreview{Name: id, Action: action}, nil
	}
	start := func(ctx context.Context, id core.IdentityID, dir string, fresh, headless bool) BuiltinRestoreStart {
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 20*time.Second {
			t.Fatalf("member start is unbounded: %v", deadline)
		}
		if id != "a" || dir != "/work/a" || fresh || headless {
			t.Fatalf("resume(%q, %q, %v)", id, dir, fresh)
		}
		started = append(started, string(id))
		live[string(id)] = true
		return BuiltinRestoreStart{}
	}
	first := choice.restoreBuiltin(t.Context(), false, check, start, func(done, total int, row BuiltinRestoreRow) {
		if total != 3 || done != len(progress)+1 {
			t.Fatalf("progress = %d/%d", done, total)
		}
		progress = append(progress, row.Status)
	})
	if !slices.Equal(checked, []string{"a", "b", "c"}) ||
		!slices.Equal(started, []string{"a"}) ||
		!slices.Equal(progress, []string{"started", "skipped", "needs_you"}) ||
		first[0].Reason != "resume_requested" || first[1].Reason != "live" ||
		first[2].Reason != "no_remembered_session" || first[2].Retry == nil ||
		*first[2].Retry != "cd '/work/c' && "+flavor.Binary+" resume --host pty --new -- c" {
		t.Fatalf("first restore = %+v, checked=%v, started=%v, progress=%v", first, checked, started, progress)
	}
	again := choice.restoreBuiltin(t.Context(), false, check, start, nil)
	if len(started) != 1 || again[0].Status != "skipped" || again[1].Status != "skipped" || again[2].Status != "needs_you" {
		t.Fatalf("repeat restore = %+v, started=%v", again, started)
	}
}

// #8948: the starts have no limit together. Only the person ends them: the
// member under way is finished, and the others are named with their command.
func TestWorkspaceBuiltinRestoreEndsOnlyWhenItIsStopped(t *testing.T) {
	var snapshot BuiltinSnapshot
	for _, id := range []string{"a", "b", "c"} {
		cwd := "/work/" + id
		snapshot.Members = append(snapshot.Members, BuiltinMember{Cwd: &cwd,
			Identity: SnapshotIdentity{ID: id, Name: id}})
	}
	choice := BuiltinRestoreChoice{document: BuiltinDocument{snapshot: snapshot}}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	var started []string
	check := func(_ context.Context, member BuiltinMember) (BuiltinMemberPreview, error) {
		return BuiltinMemberPreview{Name: member.Identity.ID, Action: "resumable"}, nil
	}
	start := func(startCtx context.Context, id core.IdentityID, _ string, _, _ bool) BuiltinRestoreStart {
		started = append(started, string(id))
		stop()
		if startCtx.Err() != nil {
			t.Fatalf("the start of %q was cut off: %v", id, startCtx.Err())
		}
		return BuiltinRestoreStart{}
	}
	rows := choice.restoreBuiltin(ctx, true, check, start, nil)
	if !slices.Equal(started, []string{"a"}) || len(rows) != 3 ||
		rows[0].Status != "started" || rows[0].Reason != "fresh" {
		t.Fatalf("started=%v rows=%+v", started, rows)
	}
	for _, row := range rows[1:] {
		want := "cd '/work/" + row.Name + "' && " + flavor.Binary + " resume --host pty --new -- " + row.Name
		if row.Status != "needs_you" || row.Reason != "stopped" || row.Retry == nil || *row.Retry != want {
			t.Fatalf("row = %+v, want needs_you/stopped with retry %q", row, want)
		}
	}
}

func TestWorkspaceBuiltinRestorePinsAcceptanceAndReport(t *testing.T) {
	dir := t.TempDir()
	root := home.Root{Dir: dir, Config: filepath.Join(dir, "config.json")}
	member := func(id string) BuiltinMember {
		return BuiltinMember{Identity: SnapshotIdentity{
			ID: id, Name: id, Lifetime: "saved", Binding: "binding-" + id,
		}}
	}
	for _, input := range []BuiltinSnapshot{
		{CapturedAtMs: 1, Members: []BuiltinMember{member("a"), member("b")}},
		{CapturedAtMs: 2, Members: []BuiltinMember{member("a")}},
	} {
		if published, err := publishBuiltinEvent(t.Context(), root, func(context.Context) (BuiltinSnapshot, error) {
			return input, nil
		}); err != nil || !published {
			t.Fatalf("capture = %v, %v", published, err)
		}
	}
	entries, err := InventoryBuiltin(root)
	if err != nil || len(entries) != 2 {
		t.Fatalf("inventory = %+v, %v", entries, err)
	}
	smaller := entries[0]
	choice, err := PrepareBuiltinRestore(root, *smaller.Generation, smaller.Digest)
	if err != nil || choice.RequiresConsent {
		t.Fatalf("explicit exact selection = %+v, %v", choice, err)
	}
	for _, row := range []BuiltinRestoreRow{
		{IdentityID: "a", Status: "needs_you", Reason: "stopped"},
		{IdentityID: "a", Status: "failed", Reason: "unconfirmed"},
		{IdentityID: "other", Status: "skipped", Reason: "live"},
	} {
		if accepted, err := choice.AcceptBuiltinRestoreChoice(root, []BuiltinRestoreRow{row}); err != nil || accepted {
			t.Fatalf("accepted %+v: %v, %v", row, accepted, err)
		}
	}
	row := BuiltinRestoreRow{IdentityID: "a", Status: "skipped", Reason: "live"}
	if accepted, err := choice.AcceptBuiltinRestoreChoice(root, []BuiltinRestoreRow{row}); err != nil || !accepted {
		t.Fatalf("explicit acceptance = %v, %v", accepted, err)
	}
	if accepted, err := choice.AcceptBuiltinRestoreChoice(root, []BuiltinRestoreRow{row}); err != nil || accepted {
		t.Fatalf("stale baseline advanced again = %v, %v", accepted, err)
	}
	tmuxReport, err := WriteRestoreReport(root, map[string]string{"host": "tmux"})
	if err != nil {
		t.Fatal(err)
	}
	builtinReport, err := WriteBuiltinRestoreReport(root, map[string]string{"host": "pty"})
	if err != nil || builtinReport != filepath.Join(dir, "restore-last-pty.json") {
		t.Fatalf("built-in report = %q, %v", builtinReport, err)
	}
	tmuxBytes, err := os.ReadFile(tmuxReport)
	if err != nil || string(tmuxBytes) != `{"host":"tmux"}` {
		t.Fatalf("built-in report changed tmux report = %s, %v", tmuxBytes, err)
	}
}

func TestWorkspaceBuiltinRestoreRefusesMissingStarter(t *testing.T) {
	member := BuiltinMember{Identity: SnapshotIdentity{ID: "worker", Name: "Worker"}}
	row := (BuiltinRestoreChoice{}).restoreBuiltinMember(t.Context(), member, false,
		func(context.Context, BuiltinMember) (BuiltinMemberPreview, error) {
			return BuiltinMemberPreview{Name: "Worker", Action: "resumable"}, nil
		}, nil)
	if row.Status != "failed" || row.Reason != "revival_unavailable" || row.Retry != nil {
		t.Fatalf("gated revival = %+v", row)
	}
}

func TestWorkspaceBuiltinMemberFolderUsesProtectedThenNewestCommittedCapture(t *testing.T) {
	dir := t.TempDir()
	root := home.Root{Dir: dir, Config: filepath.Join(dir, "config.json")}
	if cwd, err := BuiltinMemberFolder(root, "worker"); cwd != nil || err != nil {
		t.Fatalf("absent capture = %v (%v)", cwd, err)
	}
	if _, err := os.Stat(filepath.Join(root.Dir, "workspace")); !os.IsNotExist(err) {
		t.Fatalf("read provisioned a workspace: %v", err)
	}
	if err := ensureWorkspaceStore(root, builtinStoreKey); err != nil {
		t.Fatal(err)
	}
	store, err := openPublicationKey(root, builtinStoreKey)
	if err != nil {
		t.Fatal(err)
	}
	defer store.close()
	member := func(id string, cwd *string) BuiltinMember {
		return BuiltinMember{Cwd: cwd, Identity: SnapshotIdentity{
			ID: id, Name: id, Lifetime: "saved", Binding: "binding-" + id,
		}}
	}
	protectedFolder := filepath.Join(dir, "protected-no-longer-exists")
	olderFallback := filepath.Join(dir, "older")
	newerFallback := filepath.Join(dir, "newer")
	retain := func(at uint64, members ...BuiltinMember) Generation {
		t.Helper()
		body, err := EncodeBuiltin(BuiltinSnapshot{CapturedAtMs: at, Members: members})
		if err != nil {
			t.Fatal(err)
		}
		entry, err := store.retain(body, at, len(members), len(members))
		if err != nil {
			t.Fatal(err)
		}
		return entry
	}
	older := retain(7, member("new", &olderFallback))
	protected := retain(4, member("worker", &protectedFolder), member("new", nil))
	newest := retain(2, member("worker", &newerFallback), member("new", &newerFallback))
	catalogue := &Catalogue{Entries: []Generation{older, protected, newest}, Protected: &protected.ID}
	if err := store.commitCatalogue(catalogue); err != nil {
		t.Fatal(err)
	}
	check := func(id core.IdentityID, want string) {
		t.Helper()
		got, err := BuiltinMemberFolder(root, id)
		if err != nil || (want == "" && got != nil) || (want != "" && (got == nil || *got != want)) {
			t.Fatalf("folder %s = %v (%v), want %q", id, got, err, want)
		}
	}
	check("worker", protectedFolder)
	check("new", newerFallback)
	check("absent", "")

	// The protected generation must be verified before a fallback is trusted.
	if err := store.root.WriteFile("auto-"+protected.ID[2:]+".json", []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if cwd, err := BuiltinMemberFolder(root, "worker"); cwd != nil || err == nil {
		t.Fatalf("corrupt protected capture = %v (%v)", cwd, err)
	}
	if err := os.WriteFile(root.Config, []byte(`{"workspace":{"snapshotEnabled":false}}`), 0600); err != nil {
		t.Fatal(err)
	}
	check("worker", "")
}

// builtinStoreSteps drives the built-in store as native's tests do: publish a
// capture of these members, forget one, and read the protected default.
type builtinStoreSteps struct {
	t    *testing.T
	root home.Root
}

func (s builtinStoreSteps) publish(at uint64, want bool, ids ...string) {
	s.t.Helper()
	snapshot := BuiltinSnapshot{CapturedAtMs: at}
	for _, id := range ids {
		snapshot.Members = append(snapshot.Members, BuiltinMember{Identity: SnapshotIdentity{
			ID: id, Name: id, Lifetime: "saved", Binding: "binding-" + id,
		}})
	}
	got, err := publishBuiltinEvent(s.t.Context(), s.root, func(context.Context) (BuiltinSnapshot, error) { return snapshot, nil })
	if got != want || err != nil {
		s.t.Fatalf("capture %d of %q published = %v, want %v, error = %v", at, ids, got, want, err)
	}
}

func (s builtinStoreSteps) forget(at uint64, want bool, id string) {
	s.t.Helper()
	if got, err := ForgetBuiltinMember(s.t.Context(), s.root, core.IdentityID(id), at); got != want || err != nil {
		s.t.Fatalf("forget %s = %v, want %v, error = %v", id, got, want, err)
	}
}

func (s builtinStoreSteps) protected(want ...string) {
	s.t.Helper()
	document, err := AcquireBuiltin(s.root, "")
	if err != nil || !document.entry.Protected {
		s.t.Fatalf("the default selection is not the protected baseline: %+v, %v", document.entry, err)
	}
	var got []string
	for _, member := range document.snapshot.Members {
		got = append(got, member.Identity.ID)
	}
	if !slices.Equal(got, want) {
		s.t.Fatalf("protected members = %q, want %q", got, want)
	}
}

// Native adapters/src/workspace/tests.rs:638
// an_explicit_stop_leaves_the_baseline_and_a_new_member_then_advances_it.
func TestWorkspaceBuiltinExplicitStopLeavesTheBaselineAndANewMemberAdvancesIt(t *testing.T) {
	dir := t.TempDir()
	store := builtinStoreSteps{t: t, root: home.Root{Dir: dir, Config: filepath.Join(dir, "config.json")}}
	store.forget(1, false, "a")
	if _, err := os.Lstat(filepath.Join(dir, "workspace")); !os.IsNotExist(err) {
		t.Fatalf("a forget with no store created one: %v", err)
	}
	store.publish(1, true, "a", "b", "c", "d")
	// d is stopped on purpose; its supervisor's end is then captured.
	store.forget(2, true, "d")
	store.forget(2, false, "d")
	store.protected("a", "b", "c")
	store.publish(2, false, "a", "b", "c")
	// c is stopped and e started: the capture advances the remaining baseline.
	store.forget(3, true, "c")
	store.publish(3, true, "a", "b", "e")
	store.protected("a", "b", "e")
	// A capture that also lost an unexplained member is a shrink.
	store.publish(4, true, "a", "e")
	store.protected("a", "b", "e")
}

// Native adapters/src/workspace/tests.rs:665
// a_member_started_after_an_unexplained_end_is_protected_at_once, whole: the
// steps TestWorkspaceBuiltinPublicationProtectsMissingMembersAndAddsNewOnes
// proves from a legacy file, here from an empty store and through the
// settling capture, the forget and the logout that follows.
func TestWorkspaceBuiltinMemberStartedAfterAnUnexplainedEndIsProtectedAtOnce(t *testing.T) {
	dir := t.TempDir()
	store := builtinStoreSteps{t: t, root: home.Root{Dir: dir, Config: filepath.Join(dir, "config.json")}}
	store.publish(1, true, "a", "b", "c")
	// c exits on its own: a shrink that keeps c.
	store.publish(2, true, "a", "b")
	store.protected("a", "b", "c")
	// d starts: the capture merges into the baseline at once.
	store.publish(3, true, "a", "b", "d")
	store.protected("a", "b", "c", "d")
	// The same live set settles: one more shrink record, then nothing to write.
	store.publish(4, true, "a", "b", "d")
	store.publish(5, false, "a", "b", "d")
	store.protected("a", "b", "c", "d")
	store.forget(6, true, "c")
	store.protected("a", "b", "d")
	// Logout afterwards still keeps everyone.
	store.publish(6, true, "a", "b")
	store.publish(7, true, "a")
	store.publish(8, true)
	store.protected("a", "b", "d")
}
