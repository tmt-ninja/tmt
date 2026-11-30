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
