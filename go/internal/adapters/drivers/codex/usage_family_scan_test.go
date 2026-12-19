//go:build darwin || linux

package codex

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

func TestCodexFamilyDiscoveryOpenAllowlist(t *testing.T) {
	codexHome := t.TempDir()
	t.Setenv("CODEX_HOME", codexHome)
	sessions := filepath.Join(codexHome, "sessions")
	const (
		mainID  = "00000000-0000-0000-0000-000000000001"
		childID = "00000000-0000-0000-0000-000000000002"
		otherID = "00000000-0000-0000-0000-000000000003"
		linkID  = "00000000-0000-0000-0000-000000000004"
	)
	rollout := func(second, id string) string {
		return "2026/11/30/rollout-2026-11-30T01-02-" + second + "-" + id + ".jsonl"
	}
	main, child, other, linked := rollout("01", mainID), rollout("02", childID), rollout("03", otherID), rollout("04", linkID)
	for name, body := range map[string]string{
		filepath.Join(sessions, main):                                               "main body belongs to the primary collector",
		filepath.Join(sessions, child):                                              familyTestHeader(childID, mainID) + "child body\n",
		filepath.Join(sessions, other):                                              familyTestHeader(otherID, "") + "unrelated body\n",
		filepath.Join(sessions, "2026/11/30/sidecar.jsonl"):                         "decoy",
		filepath.Join(sessions, "2026/11/29", filepath.Base(rollout("00", linkID))): "old directory",
		filepath.Join(codexHome, "auth.json"):                                       "outside decoy",
	} {
		writeFamilyFixture(t, name, body)
	}
	if err := os.Symlink(filepath.Join(codexHome, "auth.json"), filepath.Join(sessions, linked)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(codexHome, filepath.Join(sessions, "2027")); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(sessions)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	files := familyFiles(root)
	var reads []string
	record := func(op string, open func(string) (*os.File, error)) func(string) (*os.File, error) {
		return func(path string) (*os.File, error) {
			reads = append(reads, op+" "+path)
			return open(path)
		}
	}
	files.list = record("list", files.list)
	files.header = record("header", files.header)
	stat := files.stat
	files.stat = func(path string) (os.FileInfo, error) {
		reads = append(reads, "stat "+path)
		return stat(path)
	}
	if _, ok := scanFamily(t.Context(), files, main, childID, "", nil, 0, false, familyDayEntries); ok || len(reads) != 0 {
		t.Fatal("inexact main admitted provider IO")
	}
	wrongDate := strings.Replace(main, "2026/11/30/", "2026/11/29/", 1)
	if _, ok := scanFamily(t.Context(), files, wrongDate, mainID, "", nil, 0, false, familyDayEntries); ok || len(reads) != 0 {
		t.Fatal("mismatched rollout date admitted provider IO")
	}
	result, ok := scanFamily(t.Context(), files, main, mainID, "", nil, 0, false, familyDayEntries)
	want := []string{"list .", "list 2026", "list 2026/11", "list 2026/11/30"}
	wantStats := map[string]bool{"stat " + child: true, "stat " + other: true, "stat " + linked: true}
	if len(reads) != 10 || !reflect.DeepEqual(reads[:4], want) {
		t.Fatalf("directory allowlist: %q", reads)
	}
	for _, read := range reads[4:7] {
		if !wantStats[read] {
			t.Fatalf("unexpected or repeated metadata access %q", read)
		}
		delete(wantStats, read)
	}
	if want := []string{"header " + child, "header " + other, "header " + linked}; !reflect.DeepEqual(reads[7:], want) {
		t.Fatalf("header allowlist: %q, want %q", reads[7:], want)
	}
	if !ok || result.listingCeiling != "" || result.unhandled != "" || len(result.classified) != 3 {
		t.Fatalf("unexpected discovery: %+v", result)
	}
	if a, b, c := result.classified[0], result.classified[1], result.classified[2]; a.session != childID || a.parent != mainID ||
		b.session != otherID || b.parent != "" || c.session != "" {
		t.Fatal("wrong lineage or linked leaf admitted")
	}
}

func TestCodexFamilyDiscoveryNativeLimits(t *testing.T) {
	dir := t.TempDir()
	now := uint64(time.Now().UnixMilli())
	const mainID = "00000000-0000-0000-0000-000000000000"
	const day = "2026/11/30/"
	main := day + "rollout-2026-11-30T01-02-01-" + mainID + ".jsonl"
	for i := 1; i <= 66; i++ {
		id := fmt.Sprintf("00000000-0000-0000-0000-%012d", i)
		body := familyTestHeader(id, mainID)
		if i == 1 {
			body = strings.Repeat("x", familyHeaderBytes+1) + "\n"
		}
		writeFamilyFixture(t, filepath.Join(dir, day+"rollout-2026-11-30T01-02-02-"+id+".jsonl"), body)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	files := familyFiles(root)
	open := files.header
	opens := 0
	files.header = func(path string) (*os.File, error) {
		opens++
		return open(path)
	}
	result, ok := scanFamily(t.Context(), files, main, mainID, "", nil, now, false, familyDayEntries)
	if !ok || opens != 65 || len(result.classified) != 65 || result.classified[0].session != "" ||
		result.unhandled != "2026-11-30T01-02-02" || result.listingCeiling != "" {
		t.Fatalf("classification cap: opens=%d, classified=%d, remainder=%q, ceiling=%q",
			opens, len(result.classified), result.unhandled, result.listingCeiling)
	}
	opens = 0
	result, _ = scanFamily(t.Context(), files, main, mainID, "", nil, now, false, 2)
	if opens != 2 || result.listingCeiling != "2026-11-30T00-00-00" {
		t.Fatalf("day entry cap: opens=%d, ceiling=%q", opens, result.listingCeiling)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	opens = 0
	result, _ = scanFamily(ctx, files, main, mainID, "", nil, now, false, familyDayEntries)
	if opens != 0 || result.listingCeiling == "" {
		t.Fatal("canceled listing advanced its fence or read a header")
	}
	pending := day + "rollout-2026-11-30T01-02-01-00000000-0000-0000-0000-000000000001.jsonl"
	writeUsageFixture(t, filepath.Join(dir, pending), "unfinished header")
	result, _ = scanFamily(t.Context(), files, main, mainID, "", nil, now, false, familyDayEntries)
	if len(result.classified) != 0 || result.unhandled != "2026-11-30T01-02-01" {
		t.Fatal("fresh pending header did not stop classification")
	}
}

func familyTestHeader(id, parent string) string {
	return fmt.Sprintf("{\"type\":\"session_meta\",\"payload\":{\"id\":%q,\"parent_thread_id\":%q,\"prompt\":\"ignored\",\"path\":\"ignored\"}}\n", id, parent)
}

func writeFamilyFixture(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	writeUsageFixture(t, path, body)
}

func TestCodexFamilyReadsOnlyAdmittedDescendants(t *testing.T) {
	codexHome := t.TempDir()
	t.Setenv("CODEX_HOME", codexHome)
	sessions := filepath.Join(codexHome, "sessions")
	const day = "2026/11/30/"
	id := func(n int) string { return fmt.Sprintf("00000000-0000-0000-0000-%012d", n) }
	path := func(n int) string {
		second := "00"
		if n != 0 {
			second = "01"
		}
		return day + "rollout-2026-11-30T01-02-" + second + "-" + id(n) + ".jsonl"
	}
	write := func(n, parent int, tokens uint64) {
		writeFamilyFixture(t, filepath.Join(sessions, path(n)), familyTestHeader(id(n), id(parent))+usageFixtureLine(tokens, tokens/10, 0))
	}
	write(0, 0, 1_000)
	write(2, 0, 400)
	root, err := os.OpenRoot(sessions)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	files := familyFiles(root)
	var calls []string
	header, baseline, tail := files.header, files.baseline, files.tail
	files.header = func(name string) (*os.File, error) {
		calls = append(calls, "header "+name)
		return header(name)
	}
	files.baseline = func(name string) (core.UsageSourceCursor, bool) {
		calls = append(calls, "baseline "+name)
		return baseline(name)
	}
	files.tail = func(ctx context.Context, name string) (*usage.Source, error) {
		calls = append(calls, "tail "+name)
		return tail(ctx, name)
	}
	now := uint64(time.Now().UnixMilli())
	head, first := advanceCodexFamily(t.Context(), files, path(0), id(0), now, core.UsageFamilySnapshot{})
	if head == nil || head.counts != (core.UsageCounts{}) || head.reason != "" || first.Header.Warm ||
		len(first.Upserts) != 1 || first.Upserts[0].Child != id(2) || first.Upserts[0].Base.Input != 400 {
		t.Fatal("the warm family did not baseline its existing child")
	}
	if expected := []string{"header " + path(2), "baseline " + path(2), "tail " + path(2)}; !reflect.DeepEqual(calls, expected) {
		t.Fatalf("warm access = %q", calls)
	}
	calls = nil
	child, err := os.OpenFile(filepath.Join(sessions, path(2)), os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := child.WriteString(usageFixtureLine(450, 45, 0)); err != nil {
		_ = child.Close()
		t.Fatal(err)
	}
	if err := child.Close(); err != nil {
		t.Fatal(err)
	}
	write(1, 3, 20) // The grandchild sorts before its new parent.
	write(3, 0, 100)
	write(4, 0, 9_000) // An independently bound seat, despite its header.
	write(5, 4, 700)
	writeFamilyFixture(t, filepath.Join(sessions, path(6)), familyTestHeader(id(6), "")+usageFixtureLine(5_000, 500, 0))
	snapshot := core.UsageFamilySnapshot{
		OtherSessions: []string{id(4)},
		Stored:        &core.UsageFamily{Header: *first.Header, Members: first.Upserts},
	}
	summed, second := advanceCodexFamily(t.Context(), files, path(0), id(0), now+5000, snapshot)
	if summed == nil || summed.reason != "" || summed.counts != (core.UsageCounts{Input: 170, Output: 17}) || len(second.Upserts) != 3 {
		t.Fatalf("family contribution = %+v", summed)
	}
	want := []string{"tail " + path(2), "header " + path(1), "header " + path(3), "header " + path(4),
		"header " + path(5), "header " + path(6), "baseline " + path(1), "tail " + path(1), "baseline " + path(3), "tail " + path(3)}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("family open allowlist = %q, want %q", calls, want)
	}

	calls = nil
	snapshot.OtherSessions = []string{id(3), id(4)}
	snapshot.Stored = &core.UsageFamily{Header: *second.Header, Members: second.Upserts}
	folded, final := advanceCodexFamily(t.Context(), files, path(0), id(0), now+10_000, snapshot)
	if folded == nil || folded.counts != summed.counts || final.Header.Closed.Input != 120 ||
		!reflect.DeepEqual(final.Deletes, []string{path(1), path(3)}) || len(calls) != 0 {
		t.Fatalf("other-seat branch changed total or was reopened: contribution=%+v, deletes=%q, opens=%q", folded, final.Deletes, calls)
	}
}

func TestCodexFamilyRetainsChildTurnModel(t *testing.T) {
	dir := t.TempDir()
	const parent = "00000000-0000-0000-0000-000000000000"
	const child = "00000000-0000-0000-0000-000000000001"
	main := "2026/11/30/rollout-2026-11-30T01-02-00-" + parent + ".jsonl"
	path := filepath.Join(dir, "2026/11/30/rollout-2026-11-30T01-02-01-"+child+".jsonl")
	body := familyTestHeader(child, parent) + stampedTurn("2026-11-30T01:02:01Z", "child-model") + usageFixtureLine(100, 10, 20)
	writeFamilyFixture(t, path, body)
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	files := familyFiles(root)
	now := uint64(time.Now().UnixMilli())
	base, first := advanceCodexFamily(t.Context(), files, main, parent, now, core.UsageFamilySnapshot{})
	if base == nil || base.counts != (core.UsageCounts{}) || len(first.Upserts) != 1 {
		t.Fatalf("warm baseline = %+v", base)
	}
	stored := &core.UsageFamily{Header: *first.Header, Members: first.Upserts}
	mainLine := usageFixtureLine(500, 50, 100)
	source := &usage.Source{Tail: []byte(mainLine), Cursor: core.UsageSourceCursor{Offset: uint64(len(mainLine))}}
	previous := readUsageCounter(source, nil, counterOptions{}, now)
	// Each append fits the tail, but after two samples the context is gone.
	padding := "{\"type\":\"response_item\",\"payload\":{\"text\":\"" + strings.Repeat("x", usage.TailLimit/2) + "\"}}\n"
	for i := uint64(1); i <= 3; i++ {
		body += padding + usageFixtureLine(100+10*i, 10+i, 20+2*i)
		writeFamilyFixture(t, path, body)
		family, write := advanceCodexFamily(t.Context(), files, main, parent, now+i, core.UsageFamilySnapshot{Stored: stored})
		if family == nil || family.reason != "" || len(write.Upserts) != 1 {
			t.Fatalf("sample %d family = %+v", i, family)
		}
		stored.Members = write.Upserts
		previous = readUsageCounter(source, previous, counterOptions{family: family}, now+i)
		want := core.UsageTokens{InputTokens: 500 + 10*i, OutputTokens: 50 + i, CachedInputTokens: 100 + 2*i}
		if previous == nil || !previous.Value.Complete || previous.Value.UsageTokens != want {
			t.Fatalf("sample %d parent = %+v", i, previous)
		}
		rows := previous.Value.DeltaByModel
		if len(rows) != 1 || rows[0].ModelID != "child-model" || rows[0].UsageTokens != (core.UsageTokens{InputTokens: 10, OutputTokens: 1, CachedInputTokens: 2}) {
			t.Fatalf("sample %d parent delta = %+v", i, rows)
		}
	}
	snapshot := core.UsageFamilySnapshot{Stored: stored}
	idle, unchanged := advanceCodexFamily(t.Context(), files, main, parent, now+4, snapshot)
	if idle == nil || len(idle.rows) != 0 || len(unchanged.Upserts) != 0 ||
		readUsageCounter(source, previous, counterOptions{family: idle}, now+4) != previous {
		t.Fatal("idle child replayed a delta")
	}
	writeFamilyFixture(t, path, body+padding+padding+usageFixtureLine(140, 14, 28))
	over, _ := advanceCodexFamily(t.Context(), files, main, parent, now+5, snapshot)
	got := readUsageCounter(source, previous, counterOptions{family: over}, now+5)
	if got == nil || got.Value.Complete || got.Value.IncompleteReason == nil || *got.Value.IncompleteReason != reasonAttributionBudget ||
		len(got.Value.DeltaByModel) != 0 || got.Value.UsageTokens != (core.UsageTokens{InputTokens: 540, OutputTokens: 54, CachedInputTokens: 108}) {
		t.Fatalf("parent after over-budget child append = %+v", got)
	}
}

func TestCodexFamilyIsolatesChildModelEvidence(t *testing.T) {
	const boundary = "{\"type\":\"event_msg\",\"payload\":{\"type\":\"task_started\",\"turn_id\":\"new\"}}\n"
	for _, tc := range []struct {
		name          string
		model         *string
		before, after string
		reset         bool
	}{
		{name: "missing"},
		{name: "invalid", model: new("invalid model")},
		{name: "new turn", model: new("old"), before: boundary},
		{name: "reset", model: new("old"), reset: true},
		{name: "boundary after tokens", model: new("old"), after: boundary},
	} {
		t.Run(tc.name, func(t *testing.T) {
			member := func(name string, model *string) core.UsageFamilyMember {
				return core.UsageFamilyMember{Child: name, File: name, State: core.UsageCounterState{
					Cursor: &core.UsageSourceCursor{Offset: 100},
					Value:  core.ConsumptionReading{Epoch: usage.Epoch(), Sequence: 1, ModelID: model, Complete: true},
				}}
			}
			run := familyRun{changed: make(map[string]bool), members: []core.UsageFamilyMember{
				member("sibling", new("sibling-model")), member("child", tc.model),
			}}
			files := familyScanFiles{
				grew: func(string, core.UsageSourceCursor) bool { return true },
				tail: func(_ context.Context, name string) (*usage.Source, error) {
					line := usageFixtureLine(20, 2, 4)
					cursor := core.UsageSourceCursor{Offset: 100}
					if name == "child" {
						line = tc.before + usageFixtureLine(10, 1, 2) + tc.after
						if tc.reset {
							cursor.Inode++
						}
					}
					cursor.Offset += uint64(len(line))
					return &usage.Source{Cursor: cursor, Tail: []byte(line)}, nil
				},
			}
			if !run.follow(t.Context(), files, 10, nil) {
				t.Fatal("follow failed")
			}
			rows := run.contribution.rows
			if len(rows) == 0 || rows[0].ModelID != "sibling-model" || rows[0].InputTokens != 20 {
				t.Fatalf("sibling delta = %+v", rows)
			}
			if tc.after != "" {
				if len(rows) != 2 || rows[1].ModelID != "old" || rows[1].InputTokens != 10 {
					t.Fatalf("pre-boundary delta = %+v", rows)
				}
			} else if len(rows) != 1 {
				t.Fatalf("unproven child delta = %+v", rows)
			}
			if tc.reset {
				if len(run.members) != 1 || !reflect.DeepEqual(run.write.Deletes, []string{"child"}) {
					t.Fatal("reset child was retained")
				}
			} else if len(run.members) != 2 || run.members[1].State.Value.ModelID != nil {
				t.Fatal("unproven child model retained")
			}
		})
	}
}

func TestCodexFamilyGrowthAndReadBudget(t *testing.T) {
	file, err := os.CreateTemp(t.TempDir(), "*.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	info, err := sys.FingerprintFile(file)
	if err != nil {
		t.Fatal(err)
	}
	const idle = "{\"type\":\"response_item\",\"payload\":{\"text\":\"ignored\"}}\n"
	if _, err := file.WriteString(idle + "{"); err != nil {
		t.Fatal(err)
	}
	cursor := core.UsageSourceCursor{Device: info.Device, Inode: info.Inode}
	if offset, reason := familyMemberGrowth(file, cursor); offset != uint64(len(idle)) || reason != "" {
		t.Fatalf("incomplete idle record advanced cursor: %d %q", offset, reason)
	}
	if err := file.Truncate(usage.TailLimit + 1); err != nil {
		t.Fatal(err)
	}
	if _, reason := familyMemberGrowth(file, cursor); reason != "child-backlog" {
		t.Fatalf("over-limit append interval: %q", reason)
	}

	now := uint64(time.Now().UnixMilli())
	rootPath := t.TempDir()
	mainID := "00000000-0000-0000-0000-000000000000"
	childID := "00000000-0000-0000-0000-000000000999"
	main := "2026/11/30/rollout-2026-11-30T01-02-00-" + mainID + ".jsonl"
	child := "2026/11/30/rollout-2026-11-30T01-02-01-" + childID + ".jsonl"
	writeFamilyFixture(t, filepath.Join(rootPath, child), familyTestHeader(childID, mainID))
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	files := familyFiles(root)
	var headerReads, tailReads int
	header := files.header
	files.header = func(path string) (*os.File, error) {
		headerReads++
		if path != child {
			t.Fatalf("unexpected header access %q", path)
		}
		return header(path)
	}
	files.grew = func(string, core.UsageSourceCursor) bool { return true }
	files.tail = func(context.Context, string) (*usage.Source, error) {
		tailReads++
		return nil, nil
	}
	files.growth = func(string, core.UsageSourceCursor) (uint64, string) { return 0, "" }
	files.baseline = func(path string) (core.UsageSourceCursor, bool) {
		t.Fatalf("classification obtained a fresh read slot after follow: %q", path)
		return core.UsageSourceCursor{}, false
	}
	stored := &core.UsageFamily{Header: core.UsageFamilyHeader{Session: mainID}}
	for i := 0; i < familyReadLimit; i++ {
		stored.Members = append(stored.Members, core.UsageFamilyMember{
			File:  fmt.Sprintf("2026/11/30/known-%d.jsonl", i),
			State: core.UsageCounterState{Cursor: &cursor}, TouchedMs: now,
		})
	}
	sampled, write := advanceCodexFamily(t.Context(), files, main, mainID, now, core.UsageFamilySnapshot{Stored: stored})
	if sampled == nil || sampled.reason != "family-scan" || len(write.Upserts) != 0 || headerReads != 1 || tailReads != familyReadLimit {
		t.Fatalf("shared budget: result=%+v, headers=%d, tails=%d", sampled, headerReads, tailReads)
	}
}
