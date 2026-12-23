package storage

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/userstate"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

func (f *checkFixture) exec(query string, args ...any) {
	f.Helper()
	if _, err := f.store.db.ExecContext(f.Context(), query, args...); err != nil {
		f.Fatalf("%s: %v", query, err)
	}
}

// refused claims the next slot and a run by hand, and wants both refused.
func (f *checkFixture) refused(step string, code core.CheckErrorCode, text string) {
	f.Helper()
	for _, manual := range []bool{false, true} {
		f.clock.ms += 60_000
		claim, err := f.service.ClaimCheck(f.Context(), core.CheckClaimInput{JobID: f.job.ID, Revision: f.job.Revision, SlotMs: f.clock.ms, Manual: manual, RetentionDays: 1})
		if err != nil || claim.Outcome != core.CheckRefused || claim.ProbePath != "" || claim.Settled.Result.Error == nil {
			f.Fatalf("%s: claim = %+v, %v", step, claim, err)
		}
		if got := claim.Settled.Result.Error; got.Code != code || !strings.Contains(got.Message, text) {
			f.Fatalf("%s: %s %q, want %s %q", step, got.Code, got.Message, code, text)
		}
	}
}

func (f *checkFixture) recordFile() string {
	f.Helper()
	state := home.StateDir(invoke.Getenv, os.Getenv("HOME"))
	real, err := home.RealPath(f.store.dataFolder().Dir)
	if err != nil {
		f.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(state, "clock", "*", checkGrantsName+".json"))
	if err != nil {
		f.Fatal(err)
	}
	for _, file := range files {
		if body, err := os.ReadFile(file); err == nil && strings.Contains(string(body), real) {
			return file
		}
	}
	f.Fatal("no record of this data folder")
	return ""
}

func TestNothingInTheDataFolderLetsACheckRun(t *testing.T) {
	f := newCheckFixture(t, true)
	unlimited := &core.DailyLimit{Unlimited: true}
	if err := f.store.SetCheckLimits(t.Context(), unlimited, unlimited); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.SetCheckApproval(t.Context(), &core.CheckApprovalOff{ProbePath: checkFixturePath, AtMs: 1}); err != nil {
		t.Fatal(err)
	}
	f.slot(checkOK) // it runs with the user's record
	state, err := f.store.ReadJobCheck(t.Context(), f.job.ID, uint64(f.clock.ms))
	if err != nil {
		t.Fatal(err)
	}
	file := f.recordFile()
	record, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	f.refused("without the record", core.CheckUnapproved, "has not approved")

	// Every row that let a check run in an earlier version.
	f.exec("INSERT INTO orchestration_job_approvals(job_id,definition_sha256,probe_path,approved_ms) VALUES(?,?,?,1)", f.job.ID, state.Approval.Digest, checkFixturePath)
	f.refused("a former approval", core.CheckUnapproved, "needs approval again. TMT now keeps approvals outside its data folder and does not copy the old ones. In your own terminal, run: tmt orch job approve j")
	f.exec("DELETE FROM orchestration_job_approvals")
	f.exec("INSERT INTO orchestration_check_approval_off(id,probe_path,off_ms) VALUES(1,?,1)", checkFixturePath)
	f.refused("a former approval switch", core.CheckUnapproved, "needs approval again")
	f.exec("INSERT INTO orchestration_job_approvals(job_id,definition_sha256,probe_path,approved_ms) VALUES(?,?,?,1)", f.job.ID, state.Approval.Digest, checkFixturePath)
	f.exec("INSERT INTO orchestration_check_budget(id,daily_runs,daily_micro_usd) VALUES(1,'unlimited','unlimited')")
	f.refused("all rows", core.CheckUnapproved, "needs approval again")

	// The user's record itself, at each place in the data folder where a
	// reader could look for it.
	data := f.store.dataFolder().Dir
	folder := filepath.Base(filepath.Dir(file))
	for _, place := range []string{".", "tick", "clock", filepath.Join("clock", folder), folder, filepath.Join("tmt", "clock", folder),
		filepath.Join("state", "tmt", "clock", folder), filepath.Join(".local", "state", "tmt", "clock", folder)} {
		dir := filepath.Join(data, place)
		if err := errors.Join(os.MkdirAll(dir, 0700), os.WriteFile(filepath.Join(dir, filepath.Base(file)), record, 0600)); err != nil {
			t.Fatal(err)
		}
	}
	f.refused("copies of the record", core.CheckUnapproved, "needs approval again")
	page, err := f.store.ReadJobs(t.Context(), core.OrchJobQuery{JobID: &f.job.ID, Limit: 1, NowMs: uint64(f.clock.ms)})
	if err != nil || page.ApprovalOff || page.Approved[f.job.ID] {
		t.Fatalf("page = %+v, %v", page, err)
	}

	// An approval alone brings back neither the limits nor the switch.
	f.approve()
	f.refused("the former limits", core.CheckDailyCap, "tmt orch job budget")
	if err := f.store.SetCheckLimits(t.Context(), unlimited, unlimited); err != nil {
		t.Fatal(err)
	}
	f.slot(checkOK)
}

func TestARowThatChangesAnApprovedCheckStopsIt(t *testing.T) {
	f := newCheckFixture(t, false)
	var definition, message string
	if err := f.store.db.QueryRowContext(t.Context(), "SELECT check_definition,message FROM orchestration_jobs WHERE id=?", f.job.ID).Scan(&definition, &message); err != nil {
		t.Fatal(err)
	}
	f.slot(checkOK)
	f.exec("UPDATE orchestration_jobs SET check_definition=? WHERE id=?", strings.Replace(definition, "echo ok", "echo no", 1), f.job.ID)
	f.refused("another script", core.CheckUnapproved, "changed after the user approved it")
	f.exec("UPDATE orchestration_jobs SET check_definition=?,message='Another text' WHERE id=?", definition, f.job.ID)
	f.refused("another message", core.CheckUnapproved, "changed after the user approved it")
	f.exec("UPDATE orchestration_jobs SET message=? WHERE id=?", message, f.job.ID)
	f.slot(checkOK)

	// The same definition under another job has no approval.
	approved := f.job
	d := jobDefinitionFixture("Report idle seats.")
	d.Check = approved.Check
	f.job = jobRunFixture(t, f.store, d)
	f.refused("another job", core.CheckUnapproved, "has not approved")
}

func TestADamagedRecordGrantsNothingAndIsReplaced(t *testing.T) {
	f := newCheckFixture(t, false)
	if _, err := f.store.SetCheckApproval(t.Context(), &core.CheckApprovalOff{ProbePath: checkFixturePath, AtMs: 1}); err != nil {
		t.Fatal(err)
	}
	file := f.recordFile()
	if err := os.WriteFile(file, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	f.refused("a damaged record", core.CheckUnapproved, userstate.ErrRecord.Error()+". In your own terminal, run: tmt orch job approve j")
	f.approve()
	f.slot(checkOK)
	if state, err := f.store.ReadCheckApproval(t.Context()); err != nil || state.Off != nil {
		t.Fatalf("the damaged switch came back: %+v, %v", state, err)
	}

	// A folder that others can write is not used, also not for a new approval.
	dir := filepath.Dir(file)
	if err := os.Chmod(dir, 0777); err != nil {
		t.Fatal(err)
	}
	f.refused("an open folder", core.CheckUnapproved, "TMT cannot read the user's approvals")
	before := f.count("SELECT value FROM change_cursor WHERE id=1")
	err := f.store.SetCheckLimits(t.Context(), &core.DailyLimit{Max: 1}, nil)
	if failure, ok := errors.AsType[*core.RequestFailure](err); !ok || failure.Code != "ORCH_APPROVAL_NOT_SAVED" || !strings.Contains(failure.Message, dir) {
		t.Fatalf("an open folder took the limits: %v", err)
	}
	if got := f.count("SELECT value FROM change_cursor WHERE id=1"); got != before {
		t.Fatal("a refused change was announced")
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := f.store.SetCheckLimits(t.Context(), &core.DailyLimit{Max: 1}, nil); err != nil {
		t.Fatal(err)
	}
	if got := f.count("SELECT value FROM change_cursor WHERE id=1"); got != before+1 {
		t.Fatalf("cursor = %d, want %d", got, before+1)
	}
	f.slot(checkOK)
}
