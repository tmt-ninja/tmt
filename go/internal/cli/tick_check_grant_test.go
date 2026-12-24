package cli

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// The real clock runs the check that the user's record names, and not the one
// that only the data folder calls approved.
func TestClockRunsACheckOnlyWithTheUsersOwnRecord(t *testing.T) {
	w := newServiceWorld(t)
	world := filepath.Dir(w.root.Dir)
	t.Setenv("HOME", world)
	t.Setenv("XDG_STATE_HOME", "")
	w.env = append(w.env, "XDG_STATE_HOME=") // the clock belongs to the same user
	w.addJob()
	store, err := storage.Open(w.ctx, w.root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const path = "/usr/bin:/bin"
	owner := core.IdentityID("22222222-2222-4222-8222-222222222222")
	add := func(name string) (core.OrchJob, string, string) {
		t.Helper()
		ran := filepath.Join(world, "ran-"+name)
		fence, err := store.ReadJobWriteFence(w.ctx, core.OrchJobWriteQuery{})
		if err != nil {
			t.Fatal(err)
		}
		added, err := store.ApplyJobWrite(w.ctx, core.OrchJobWrite{Actor: &core.JobActor{RecordedUser: true}, Expected: fence, Definition: &core.OrchJobDefinition{
			OwnerID: &owner, Message: name, Schedule: core.OrchJobSchedule{Kind: core.OrchJobEvery, Zone: "UTC", Seconds: 60},
			Check: &core.JobCheck{Probe: &core.JobCheckProbe{Lang: "sh", Code: "echo x > '" + ran + "'; echo ok", TimeoutMs: 2000}},
		}})
		if err != nil || added.Job == nil {
			t.Fatalf("check fixture %+v, %v", added, err)
		}
		state, err := store.ReadJobCheck(w.ctx, added.Job.ID, hookNowMs())
		if err != nil {
			t.Fatal(err)
		}
		return *added.Job, state.Digest(path), ran
	}
	approved, digest, ran := add("approved")
	if err := store.ApproveJobCheck(w.ctx, approved.ID, core.JobCheckApproval{Digest: digest, ProbePath: path, AtMs: 1}); err != nil {
		t.Fatal(err)
	}
	other, digest, never := add("other")
	db, err := sql.Open("sqlite", w.root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for query, args := range map[string][]any{
		"INSERT INTO orchestration_job_approvals(job_id,definition_sha256,probe_path,approved_ms) VALUES(?,?,?,1)": {other.ID, digest, path},
		"INSERT INTO orchestration_check_approval_off(id,probe_path,off_ms) VALUES(1,?,1)":                         {path},
		"INSERT INTO orchestration_check_budget(id,daily_runs,daily_micro_usd) VALUES(1,'unlimited','unlimited')":  nil,
	} {
		if _, err := db.ExecContext(w.ctx, query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	// The user's record, changed to name the other check, in the data folder.
	records, err := filepath.Glob(filepath.Join(world, ".local", "state", "tmt", "clock", "*", "checks.json"))
	if err != nil || len(records) != 1 {
		t.Fatalf("records = %v, %v", records, err)
	}
	body, err := os.ReadFile(records[0])
	if err != nil {
		t.Fatal(err)
	}
	forged := strings.ReplaceAll(string(body), approved.ID, other.ID)
	relative, err := filepath.Rel(world, filepath.Dir(records[0]))
	if err != nil {
		t.Fatal(err)
	}
	for _, folder := range []string{w.root.Dir, filepath.Join(w.root.Dir, "tick"), filepath.Join(w.root.Dir, relative)} {
		if err := errors.Join(os.MkdirAll(folder, 0700), os.WriteFile(filepath.Join(folder, "checks.json"), []byte(forged), 0600)); err != nil {
			t.Fatal(err)
		}
	}

	outcome := func(job core.OrchJob) (code string) {
		t.Helper()
		err := db.QueryRowContext(w.ctx, `SELECT COALESCE((SELECT COALESCE(error_code,outcome) FROM orchestration_job_runs
			WHERE job_id=? AND outcome<>'running' ORDER BY id DESC LIMIT 1),'')`, job.ID).Scan(&code)
		if err != nil {
			t.Fatal(err)
		}
		return code
	}
	ctx, cancel := context.WithCancel(w.ctx)
	ended := make(chan error, 1)
	go func() {
		_, err := clitest.RunSpec(ctx, ports.ProcessSpec{Path: w.launcher, Args: []string{"tick", "run"}, Env: w.env, Timeout: 90 * time.Second, MaxOut: 256 << 10})
		ended <- err
	}()
	defer func() { cancel(); <-ended }()
	for outcome(approved) == "" || outcome(other) == "" {
		select {
		case err := <-ended:
			ended <- err
			t.Fatalf("the clock ended before it saw both checks: %v", err)
		case <-w.ctx.Done():
			t.Fatalf("outcomes: approved %q, other %q", outcome(approved), outcome(other))
		case <-time.After(100 * time.Millisecond):
		}
	}
	if got, other := outcome(approved), outcome(other); got != "ok" || other != string(core.CheckUnapproved) {
		t.Fatalf("outcomes: approved %q, other %q", got, other)
	}
	if _, err := os.Stat(ran); err != nil {
		t.Fatal("the approved check did not run", err)
	}
	if _, err := os.Stat(never); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a check ran without the user's approval", err)
	}
}
