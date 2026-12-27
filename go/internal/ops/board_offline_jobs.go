package ops

import (
	"strings"
	"time"
)

// The offline-resume calls through the lane (offline_resume/mod.rs
// complete): one capture read when the board starts, then each chosen
// row's relaunch, one at a time.

// relaunchWithin is terminal_tab/discovery.rs RELAUNCH_WITHIN.
const relaunchWithin = 70 * time.Second

var recoveryMemberActions = []string{"resumable", "ended", "no_remembered_session", "stale_requires_retry",
	"identity_missing", "live", "folder_missing"}

// builtinMembers is recovery/load.rs builtin_members: the built-in
// capture's members (`workspace show --host pty`).
func builtinMembers(core *Core) ([]capturedMember, *SquadError) {
	out, err := runRecoveryJob(core, recoveryJob{kind: recoveryJobShow, store: &recoveryStore{builtin: true}})
	if err != nil {
		return nil, err
	}
	var members []capturedMember
	for _, m := range out.preview.members {
		members = append(members, m.capturedMember)
	}
	return members, nil
}

// validDigest is recovery/model.rs valid_digest: 64 lowercase hex digits.
func validDigest(digest string) bool {
	return len(digest) == 64 && strings.Trim(digest, "0123456789abcdef") == ""
}

// StartJobs are the reads a board makes once when it starts.
func (a *boardApp) StartJobs() []LaneJob {
	a.unread.local.started = true
	if a.driver != "rex" {
		a.readDriverKeys()
	}
	if socket := tmuxSocket(); socket != "" {
		a.probeWheel(socket, readCommand)
	}
	if a.offlineResumeStart() {
		a.submit("", func(core *Core) func(a *boardApp) {
			members, err := builtinMembers(core)
			return func(a *boardApp) { a.offlineResumeCaptured(members, err) }
		})
	}
	return a.TakeJobs()
}

// offerOfflineResume hands the next chosen relaunch to the lane.
func (a *boardApp) offerOfflineResume() {
	identity, kind, ok := a.offlineResumeOffer()
	if !ok {
		return
	}
	word := map[relaunchKind]string{relaunchResume: "resume", relaunchNew: "new"}[kind]
	a.submit("Resuming offline members…", func(core *Core) func(a *boardApp) {
		answer, err := core.APIWithin("terminal.relaunch", Obj("identityId", identity, "kind", word), relaunchWithin)
		if err == nil && Path(answer, "identityId") != identity {
			err = newError("SQUAD_CORE_INVALID", "Core's relaunch answer named another member.")
		}
		return func(a *boardApp) { a.offlineResumeRelaunched(identity, kind, err) }
	})
}
