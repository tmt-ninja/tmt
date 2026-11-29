//go:build darwin || linux

package api

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

func TestOpsCommandKeepOwnsExactRunAndRawOutput(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SHELL", "/bin/sh")
	dir := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(dir, "state"))
	newSession := func() *requestSession {
		t.Helper()
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = r.Close(); _ = w.Close() })
		s := &requestSession{root: root, commandRun: opsCommandSession{input: r}}
		t.Cleanup(func() {
			if err := s.close(); err != nil {
				t.Error(err)
			}
		})
		return s
	}
	call := func(s *requestSession, op string, input map[string]any, destination any) {
		t.Helper()
		body, err := json.Marshal(map[string]any{"version": 1, "operation": op, "input": input})
		if err != nil {
			t.Fatal(err)
		}
		response, err := s.respond(body)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(response.Body, destination); err != nil {
			t.Fatalf("response %s: %v", response.Body, err)
		}
	}
	var result opsCommandResult
	s := newSession()
	call(s, opsTerminalCommandRun, map[string]any{"command": "printf '\\377'; printf err >&2; exit 7",
		"target": opsLocalCommand{Kind: "local", Cwd: dir}}, &result)
	if !validOpsReferenceID(result.RunID) || result.Stdout != "\uFFFD" || result.Stderr != "err" || result.ExitCode == nil || *result.ExitCode != 7 {
		t.Fatalf("run = %+v", result)
	}
	type keepDocument struct {
		KeepReply struct {
			Tag      uint64          `json:"replyTag"`
			Resource json.RawMessage `json:"resource"`
		} `json:"keepReply"`
	}
	keep := func(s *requestSession, run string, tag uint64) keepDocument {
		t.Helper()
		var result keepDocument
		call(s, opsTerminalCommandKeep, map[string]any{"runId": run, "replyTag": tag}, &result)
		if result.KeepReply.Tag != tag || len(result.KeepReply.Resource) == 0 {
			t.Fatalf("keep response = %+v", result)
		}
		return result
	}
	other := newSession()
	missing := keep(other, result.RunID, 4)
	var failure struct{ Error Fault }
	if err := json.Unmarshal(missing.KeepReply.Resource, &failure); err != nil || failure.Error.Code != "TERMINAL_COMMAND_RESULT_UNAVAILABLE" {
		t.Fatalf("other session keep = %+v, %v", failure, err)
	}
	first := keep(s, result.RunID, 0)
	replay := keep(s, result.RunID, 8)
	if string(first.KeepReply.Resource) != string(replay.KeepReply.Resource) {
		t.Fatal("exact keep replay changed metadata")
	}
	var saved opsSavedTerminalDocument
	if err := json.Unmarshal(first.KeepReply.Resource, &saved); err != nil || !validOpsReferenceID(saved.TerminalID) || saved.Revision != 1 {
		t.Fatalf("kept terminal = %+v, %v", saved, err)
	}
	raw, err := s.store.ReadSavedTerminalOutput(t.Context(), saved.TerminalID)
	if err != nil || raw == nil || string(raw.Stdout) != "\xff" || string(raw.Stderr) != "err" {
		t.Fatalf("retained output = %+v, %v", raw, err)
	}

	stale := newSession()
	target := opsSavedCommand{Kind: "saved", TerminalID: saved.TerminalID, ExpectedRevision: 2}
	call(stale, opsTerminalCommandRun, map[string]any{"target": target}, &failure)
	if failure.Error.Code != "TERMINAL_SAVED_REVISION_CONFLICT" || stale.commandRun.used {
		t.Fatalf("stale preflight = %+v; used = %t", failure, stale.commandRun.used)
	}
	target.ExpectedRevision = 1
	var rerun opsCommandResult
	call(stale, opsTerminalCommandRun, map[string]any{"target": target}, &rerun)
	if rerun.RunID == result.RunID || rerun.Command != result.Command || rerun.Stdout != result.Stdout || rerun.Cwd != dir {
		t.Fatalf("saved rerun = %+v", rerun)
	}
	competing := newSession()
	var competingRun opsCommandResult
	call(competing, opsTerminalCommandRun, map[string]any{"target": target}, &competingRun)
	kept := keep(stale, rerun.RunID, 9)
	if err := json.Unmarshal(kept.KeepReply.Resource, &saved); err != nil || saved.Revision != 2 {
		t.Fatalf("saved rerun keep = %+v, %v", saved, err)
	}
	refused := keep(competing, competingRun.RunID, 10)
	failure.Error = Fault{}
	if err := json.Unmarshal(refused.KeepReply.Resource, &failure); err != nil ||
		failure.Error.Code != "TERMINAL_SAVED_REVISION_CONFLICT" || competing.commandRun.pending == nil {
		t.Fatalf("competing keep = %+v, %v", failure, err)
	}
	if got := keep(s, result.RunID, 11); string(got.KeepReply.Resource) != string(first.KeepReply.Resource) {
		t.Fatal("session replay read the later revision")
	}
}

func TestOpsCommandKeepPreservesReplyTagOnStaleSchema(t *testing.T) {
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	s := requestSession{root: root, commandRun: opsCommandSession{input: r}}
	if fault := s.open(t.Context()); fault != nil {
		t.Fatal(fault)
	}
	defer func() {
		if err := s.close(); err != nil {
			t.Error(err)
		}
	}()
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(t.Context(), "INSERT INTO _migrations VALUES (?, 'future-schema', 'future')", storage.SchemaVersion+1); err != nil {
		t.Fatal(err)
	}
	response, err := s.respond([]byte(`{"version":1,"operation":"terminal.command.keep","input":{"runId":"11111111-1111-4111-8111-111111111111","replyTag":0}}`))
	if err != nil || !response.Stale || response.Status != 1 {
		t.Fatalf("stale response = %+v, %v", response, err)
	}
	var doc struct {
		KeepReply struct {
			Tag      *uint64               `json:"replyTag"`
			Resource struct{ Error Fault } `json:"resource"`
		} `json:"keepReply"`
	}
	if err := json.Unmarshal(response.Body, &doc); err != nil || doc.KeepReply.Tag == nil ||
		*doc.KeepReply.Tag != 0 || doc.KeepReply.Resource.Error.Code != "API_SESSION_STALE" {
		t.Fatalf("stale keep response = %s, %v", response.Body, err)
	}
}
