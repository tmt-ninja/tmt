package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Ports of staleness/tests.rs.
const (
	staleLead   = "11111111-1111-4111-8111-111111111111"
	staleMember = "22222222-2222-4222-8222-222222222222"
)

type staleFixture struct {
	root, config string
	squad        Squad
	settings     Reminders
}

func newStaleFixture(t *testing.T) *staleFixture {
	root := t.TempDir()
	return &staleFixture{root: root, config: filepath.Join(root, "ops.toml"),
		squad: Squad{Name: "p", RoomID: "33333333-3333-4333-8333-333333333333"}, settings: Reminders{Enabled: true, StaleAfter: time.Minute}}
}

func (f *staleFixture) observer() *StalenessObserver {
	return beginStalenessIn(f.config, &f.squad, f.settings, filepath.Join(f.root, "cache"))
}

func (f *staleFixture) record(members []*Member, notes any, room *Window, now uint64) *StalenessSnapshot {
	return f.observer().Record(members, nil, &ProviderCache{document: Obj()}, notes, room, now)
}

func staleMembers() []*Member {
	return []*Member{testMember(staleLead, map[string]string{"role": "lead"}), testMember(staleMember, map[string]string{"task": "review", "state": "working"})}
}

func staleNotes(text string) any { return Obj("identityId", staleLead, "content", text) }

func at(value *Object, key string) string { return Encode(value.Get(key)) }

func TestStalenessOffAndThresholdAcrossReopens(t *testing.T) {
	off := newStaleFixture(t)
	off.settings.Enabled = false
	observer := off.observer()
	if observer.Active() {
		t.Fatal("off is active")
	}
	snapshot := observer.Record(staleMembers(), nil, &ProviderCache{document: Obj()}, nil, nil, 90_000)
	if Encode(snapshot.notes) != Encode(unavailableStaleness("disabled")) {
		t.Fatal(Encode(snapshot.notes))
	}
	if _, err := os.Stat(filepath.Join(off.root, "cache")); err == nil {
		t.Fatal("off created the cache")
	}
	f := newStaleFixture(t)
	members, notes := staleMembers(), staleNotes("Now")
	if first := f.record(members, notes, nil, 1000); at(first.members[staleMember], "ageMs") != "0" {
		t.Fatal("first")
	}
	if before := f.record(members, notes, nil, 60_999); at(before.members[staleMember], "state") != `"fresh"` {
		t.Fatal("before")
	}
	stale := f.record(members, notes, nil, 61_000)
	if at(stale.members[staleMember], "state") != `"stale"` || at(stale.members[staleMember], "unchangedSinceMs") != "1000" || at(stale.notes, "state") != `"stale"` {
		t.Fatal(Encode(stale.members[staleMember]))
	}
	if label, _ := stalenessLabel(stale.notes); label != "stale 1m" {
		t.Fatal(label)
	}
	observer = f.observer()
	cached, _ := os.ReadFile(observer.path)
	info, _ := os.Stat(observer.path)
	dir, _ := os.Stat(filepath.Dir(observer.path))
	observer.Close()
	if strings.Contains(string(cached), "Now") || info.Mode().Perm() != 0o600 || dir.Mode().Perm() != 0o700 {
		t.Fatal(string(cached))
	}
}

func TestStalenessResetsOnlyOnRawChanges(t *testing.T) {
	f := newStaleFixture(t)
	rows := staleMembers()
	f.record(rows, staleNotes("one"), nil, 1000)
	rows[1].Fields["note"] = "new row note"
	rows[1].Fields["pr_link"] = "https://example.com/pull/1"
	old := f.record(rows, staleNotes("one"), nil, 61_000)
	if at(old.members[staleMember], "state") != `"stale"` || at(old.members[staleMember], "reasons") != `["pr_link_changed"]` {
		t.Fatal(Encode(old.members[staleMember]))
	}
	rows[1].Fields["state"] = "review"
	changed := f.record(rows, staleNotes("one"), nil, 62_000)
	if at(changed.members[staleMember], "ageMs") != "0" || at(changed.members[staleMember], "reasons") != "[]" || at(changed.notes, "state") != `"stale"` {
		t.Fatal(Encode(changed.members[staleMember]))
	}
	notesChanged := f.record(rows, staleNotes("two"), nil, 63_000)
	if at(notesChanged.members[staleMember], "ageMs") != "1000" || at(notesChanged.notes, "ageMs") != "0" {
		t.Fatal("notes changed")
	}
}

func TestStalenessUnknownNotesReplacementsFinalsAndRollback(t *testing.T) {
	f := newStaleFixture(t)
	rows := staleMembers()
	unknown := Encode(unavailableStaleness("unknown"))
	if initial := f.record(rows, nil, nil, 1000); Encode(initial.notes) != unknown {
		t.Fatal("initial")
	}
	if first := f.record(rows, staleNotes("late"), nil, 200_000); at(first.notes, "ageMs") != "0" {
		t.Fatal("late notes")
	}
	if unreadable := f.record(rows, nil, nil, 300_000); Encode(unreadable.notes) != unknown {
		t.Fatal("unreadable")
	}
	rows[0].ID, rows[1].ID = "44444444-4444-4444-8444-444444444444", "55555555-5555-4555-8555-555555555555"
	replacement := f.record(rows, staleNotes("late"), nil, 400_000)
	if Encode(replacement.notes) != unknown || at(replacement.members[rows[1].ID], "ageMs") != "0" {
		t.Fatal("replacement")
	}
	observer := f.observer()
	if Path(observer.document, "members").(*Object).Has(staleMember) || Path(observer.document, "notes") != nil {
		t.Fatal(Encode(observer.document))
	}
	observer.Close()

	g := newStaleFixture(t)
	rows = staleMembers()
	g.record(rows, nil, nil, 1000)
	room := func(to, status string, at int64) *Window {
		return &Window{Complete: true, Items: []any{Obj("kind", "request", "recipientId", to, "final", Obj("status", status, "submittedAtMs", Num(at)))}}
	}
	for _, wrong := range []*Window{room(staleLead, "retained", 2000), room(staleMember, "not_submitted", 2000), room(staleMember, "retained", 999), room(staleMember, "retained", 90_000)} {
		if snapshot := g.record(rows, nil, wrong, 61_000); at(snapshot.members[staleMember], "activityAfterUpdate") != "false" {
			t.Fatal(Encode(wrong.Items))
		}
	}
	if snapshot := g.record(rows, nil, room(staleMember, "retained", 2000), 61_000); at(snapshot.members[staleMember], "reasons") != `["member_final"]` {
		t.Fatal("final")
	}
	if later := g.record(rows, nil, nil, 62_000); at(later.members[staleMember], "reasons") != `["member_final"]` {
		t.Fatal("retained reason")
	}

	h := newStaleFixture(t)
	rows = staleMembers()
	h.record(rows, staleNotes("one"), nil, 61_000)
	rollback := h.record(rows, staleNotes("one"), nil, 1000)
	if Encode(rollback.members[staleMember]) != unknown || Encode(rollback.notes) != unknown {
		t.Fatal("rollback")
	}
	if next := h.record(rows, staleNotes("one"), nil, 2000); at(next.members[staleMember], "ageMs") != "1000" {
		t.Fatal("after rollback")
	}
}

func TestStalenessLockContentionAndBrokenCaches(t *testing.T) {
	f := newStaleFixture(t)
	owner := f.observer()
	contender := f.observer()
	if !owner.Active() || contender.Active() {
		t.Fatal("lock")
	}
	if unknown := contender.Record(staleMembers(), nil, &ProviderCache{document: Obj()}, nil, nil, 50); Encode(unknown.notes) != Encode(unavailableStaleness("unknown")) {
		t.Fatal("contender")
	}
	owner.Record(staleMembers(), nil, &ProviderCache{document: Obj()}, nil, nil, 1000)
	if next := f.record(staleMembers(), nil, nil, 61_000); at(next.members[staleMember], "unchangedSinceMs") != "1000" {
		t.Fatal("owner observation")
	}
	observer := f.observer()
	path := observer.path
	observer.Close()
	for _, contents := range [][]byte{[]byte("not json"), []byte(strings.Repeat("x", stalenessFileLimit+1))} {
		os.WriteFile(path, contents, 0o600)
		if next := f.record(staleMembers(), nil, nil, 300_000); at(next.members[staleMember], "ageMs") != "0" {
			t.Fatal("corrupt")
		}
	}
	os.Remove(path)
	if lost := f.record(staleMembers(), nil, nil, 400_000); at(lost.members[staleMember], "ageMs") != "0" {
		t.Fatal("lost")
	}
	os.Remove(path)
	other := filepath.Join(f.root, "other")
	os.WriteFile(other, []byte("untouched"), 0o600)
	os.Symlink(other, path)
	f.record(staleMembers(), nil, nil, 500_000)
	if data, _ := os.ReadFile(other); string(data) != "untouched" {
		t.Fatal("followed link")
	}
}

func TestUnchangedStalenessKeepsCacheUntilTheWatermark(t *testing.T) {
	f := newStaleFixture(t)
	rows, content := staleMembers(), staleNotes("one")
	f.record(rows, content, nil, 1000)
	observer := f.observer()
	path := observer.path
	observer.Close()
	bytes, _ := os.ReadFile(path)
	info, _ := os.Stat(path)
	before := f.record(rows, content, nil, 1000+watermarkIntervalMS-1)
	after, _ := os.Stat(path)
	if again, _ := os.ReadFile(path); at(before.members[staleMember], "ageMs") != "59999" || string(again) != string(bytes) || !os.SameFile(info, after) || !after.ModTime().Equal(info.ModTime()) {
		t.Fatal("rewrote an unchanged cache")
	}
	due := f.record(rows, content, nil, 1000+watermarkIntervalMS)
	if at(due.members[staleMember], "unchangedSinceMs") != "1000" || at(due.members[staleMember], "state") != `"stale"` {
		t.Fatal(Encode(due.members[staleMember]))
	}
	watermark, _ := os.ReadFile(path)
	if string(watermark) == string(bytes) || !strings.Contains(string(watermark), `"observedAtMs":61000`) {
		t.Fatal(string(watermark))
	}
	rows[1].Fields["task"] = "new task"
	if update := f.record(rows, content, nil, 1000+watermarkIntervalMS+1); at(update.members[staleMember], "ageMs") != "0" {
		t.Fatal("update")
	}
	if changed, _ := os.ReadFile(path); string(changed) == string(watermark) {
		t.Fatal("content change not published")
	}
}
