package storage

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/adapters/userstate"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

const checkGrantsName = "checks"

// checkGrants is everything that lets a check run: the user's approvals, the
// approval switch and the daily limits. It lies in the user's state folder.
// No row or file of the data folder grants a run; the tables of an earlier
// version stay unused.
type checkGrants struct {
	Approvals     map[string]storedApproval `json:"approvals,omitempty"` // by job ID
	Off           *storedApprovalOff        `json:"approvalOff,omitempty"`
	DailyRuns     storedLimit               `json:"dailyRuns,omitzero"`
	DailyMicroUSD storedLimit               `json:"dailyMicroUsd,omitzero"`

	problem error // why the record grants nothing
}

type storedApproval struct {
	Digest    string `json:"definitionSha256"`
	ProbePath string `json:"path"`
	AtMs      uint64 `json:"approvedAtMs"`
}

type storedApprovalOff struct {
	ProbePath string `json:"path"`
	AtMs      uint64 `json:"offAtMs"`
}

type storedLimit struct {
	Max       uint64 `json:"max,omitzero"`
	Unlimited bool   `json:"unlimited,omitzero"`
}

func (g checkGrants) approvalOff() *core.CheckApprovalOff { return (*core.CheckApprovalOff)(g.Off) }

func (s *Storage) dataFolder() home.Root { return home.Root{Dir: filepath.Dir(s.path)} }

// checkGrants reads the record. One that cannot be read grants nothing.
func (s *Storage) checkGrants() checkGrants {
	var grants checkGrants
	if _, err := userstate.Read(s.dataFolder(), checkGrantsName, &grants); err != nil {
		return checkGrants{problem: err}
	}
	return grants
}

// changeCheckGrants changes the record. The store's writer lets one change in
// at a time, and its change cursor tells readers to look again. A record that
// cannot be read is replaced.
func (s *Storage) changeCheckGrants(ctx context.Context, change func(records, *checkGrants) error) error {
	return s.transact(ctx, false, func(r records) error {
		grants := s.checkGrants()
		if grants.problem != nil && !errors.Is(grants.problem, userstate.ErrRecord) {
			return checkGrantsUnsaved(grants.problem)
		}
		if err := change(r, &grants); err != nil {
			return err
		}
		if _, err := r.exec("UPDATE change_cursor SET value=value+1 WHERE id=1"); err != nil {
			return err
		}
		if err := userstate.Write(s.dataFolder(), checkGrantsName, grants); err != nil {
			return checkGrantsUnsaved(err)
		}
		return nil
	})
}

func checkGrantsUnsaved(err error) error {
	return requestFailure("ORCH_APPROVAL_NOT_SAVED", "Nothing was changed. TMT keeps your approvals and limits in your private state folder and cannot use it: "+
		err.Error()+". Correct that, then run the command again.", 1)
}

// formerCheckGrant says that an earlier version let this check run. It only
// chooses the text of a refusal.
func formerCheckGrant(r records, jobID string) (former bool, err error) {
	err = r.one(`SELECT EXISTS(SELECT 1 FROM orchestration_job_approvals WHERE job_id=?)
		OR EXISTS(SELECT 1 FROM orchestration_check_approval_off)`, jobID).Scan(&former)
	return former, err
}
