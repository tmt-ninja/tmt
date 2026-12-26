//go:build darwin || linux

package api

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

func TestWorkingReadIsSessionOnly(t *testing.T) {
	const id = `"11111111-1111-4111-8111-111111111111"`
	oneShot := requestSession{root: home.Root{Dir: filepath.Join(t.TempDir(), "absent")}}
	if _, fault := oneShot.workingRead(t.Context(), []byte(`{"identityIds":[`+id+`]}`)); fault == nil || fault.Code != "WORKING_SESSION_ONLY" || oneShot.store != nil {
		t.Fatalf("one-shot answered %v", fault)
	}
	session := oneShot
	for _, input := range []string{
		`{}`, `{"identityIds":[]}`, `{"identityIds":["x"]}`,
		`{"identityIds":[` + id + `],"since":{"not-a-uuid":"0.0"}}`,
		`{"identityIds":[` + strings.Repeat(id+",", 16) + id + `]}`,
		`{"identityIds":[` + id + `],"extra":1}`,
	} {
		if _, fault := session.workingRead(t.Context(), []byte(input)); fault == nil || fault.Code != "API_INPUT_INVALID" || session.store != nil {
			t.Fatalf("input %s = %v", input, fault)
		}
	}
}

// Each driver's recorded turn, read in two steps: mid-turn the tool runs and
// the preamble is held; after the final the tool is gone and the preamble stays.
func TestWorkingReadsRecordedTurns(t *testing.T) {
	for _, tc := range []struct {
		driver   string
		midLines int
		tool     string
		items    int
	}{
		{"claude", 3, "Bash", 1},
		{"codex", 2, "exec", 2},
		{"agy", 2, "run_command", 1},
	} {
		t.Run(tc.driver, func(t *testing.T) {
			recorded, err := os.ReadFile(filepath.Join("..", "..", "cli", "testdata", "runtime", tc.driver+"-working.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			lines := bytes.SplitAfter(recorded, []byte("\n"))
			dir := t.TempDir()
			path := filepath.Join(dir, "t.jsonl")
			if err := os.WriteFile(path, bytes.Join(lines[:tc.midLines], nil), 0o600); err != nil {
				t.Fatal(err)
			}
			entry := &workingEntry{dir: dir, locator: "t.jsonl", batches: map[uint64]itemTurn{}}
			parse := workingDrivers[driverKey(tc.driver)].parse
			if _, gone := entry.refresh(t.Context(), parse, workingReadBytes); gone {
				t.Fatal("transcript gone")
			}
			since, wanted := entry.unnamed()
			if !wanted {
				t.Fatal("a new item asks for no turn")
			}
			entry.nameBatches([]storage.CaptureBatchSpan{{ID: "before", CreatedMs: since - 9, ClosedMs: ptrTo(since - 5)},
				{ID: "batch-1", CreatedMs: since - 5}, {ID: "after", CreatedMs: 1 << 50}})
			if _, again := entry.unnamed(); again {
				t.Fatal("an item is looked up twice")
			}
			mid := entry.row(workingRow{IdentityID: "id"}, "")
			if !mid.Available || mid.Tool == nil || mid.Tool.Name != tc.tool || mid.Tool.StartedAtMs == 0 || len(mid.Items) != 1 {
				t.Fatalf("mid-turn %+v tool %+v", mid, mid.Tool)
			}
			if mid.Items[0].Text != "<redacted>" || mid.Items[0].InputBatchID == nil || *mid.Items[0].InputBatchID != "batch-1" || mid.Items[0].AtMs < since {
				t.Fatalf("mid-turn item %+v", mid.Items[0])
			}
			file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := file.Write(bytes.Join(lines[tc.midLines:], nil)); err != nil {
				t.Fatal(err)
			}
			_ = file.Close()
			entry.refresh(t.Context(), parse, workingReadBytes)
			done := entry.row(workingRow{IdentityID: "id"}, mid.Token)
			if done.Tool != nil || *done.Reset || len(done.Items) != tc.items-1 {
				t.Fatalf("after the final %+v tool %+v", done, done.Tool)
			}
			again := entry.row(workingRow{IdentityID: "id"}, "")
			if !*again.Reset || len(again.Items) != tc.items {
				t.Fatalf("a fresh reader gets %d items", len(again.Items))
			}
			encoded, err := json.Marshal(again)
			if err != nil || !bytes.Contains(encoded, []byte(`"items":[`)) || !bytes.Contains(encoded, []byte(`"tool":null`)) {
				t.Fatalf("wire %s %v", encoded, err)
			}
		})
	}
}

func TestWorkingReadMissingTranscriptIsUnavailable(t *testing.T) {
	entry := &workingEntry{dir: t.TempDir(), locator: "missing.jsonl", batches: map[uint64]itemTurn{}}
	if _, gone := entry.refresh(t.Context(), workingDrivers["agy"].parse, workingReadBytes); !gone || entry.dir != "" {
		t.Fatal("a missing transcript is not gone")
	}
}

func ptrTo[T any](value T) *T { return &value }

// BenchmarkWorkingRefresh measures one identity's read: with nothing new
// (the steady state while a member works) and with 256 KiB appended.
func BenchmarkWorkingRefresh(b *testing.B) {
	recorded, err := os.ReadFile(filepath.Join("..", "..", "cli", "testdata", "runtime", "claude-working.jsonl"))
	if err != nil {
		b.Fatal(err)
	}
	parse := workingDrivers["claude"].parse
	b.Run("unchanged", func(b *testing.B) {
		dir := b.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "t.jsonl"), bytes.Repeat(recorded, 400), 0o600); err != nil {
			b.Fatal(err)
		}
		entry := &workingEntry{dir: dir, locator: "t.jsonl", batches: map[uint64]itemTurn{}}
		entry.refresh(b.Context(), parse, workingReadBytes)
		b.ResetTimer()
		for b.Loop() {
			entry.refresh(b.Context(), parse, workingReadBytes)
			_ = entry.row(workingRow{}, "1.0")
		}
	})
	b.Run("appended-256KiB", func(b *testing.B) {
		dir := b.TempDir()
		chunk := bytes.Repeat(recorded, working256KiB/len(recorded))
		for b.Loop() {
			b.StopTimer()
			if err := os.WriteFile(filepath.Join(dir, "t.jsonl"), recorded, 0o600); err != nil {
				b.Fatal(err)
			}
			entry := &workingEntry{dir: dir, locator: "t.jsonl", batches: map[uint64]itemTurn{}}
			entry.refresh(b.Context(), parse, workingReadBytes)
			file, err := os.OpenFile(filepath.Join(dir, "t.jsonl"), os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				b.Fatal(err)
			}
			_, _ = file.Write(chunk)
			_ = file.Close()
			b.StartTimer()
			entry.refresh(b.Context(), parse, workingReadBytes)
			_ = entry.row(workingRow{}, "")
		}
	})
}

const working256KiB = 256 * 1024
