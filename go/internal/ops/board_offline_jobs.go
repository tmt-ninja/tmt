package ops

import (
	"slices"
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
	invalid := func() *SquadError {
		return newError("SQUAD_WORKSPACE_INVALID", "Workspace returned an unsupported or inconsistent document.")
	}
	value, err := core.JSON("workspace", "show", "--host", "pty")
	if err != nil {
		return nil, err
	}
	if failure, ok := Path(value, "error").(*Object); ok {
		code, okCode := Str(failure.Get("code"))
		message, okMessage := Str(failure.Get("message"))
		if !okCode || !okMessage {
			return nil, invalid()
		}
		return nil, newError(code, message)
	}
	version, _ := U64(Path(value, "version"))
	host, _ := Str(Path(value, "host"))
	digest, _ := Str(Path(value, "digest"))
	_, hasCaptured := U64(Path(value, "capturedAtMs"))
	entries, okMembers := Arr(Path(value, "members"))
	if version != 1 || host != "pty" || Path(value, "name") != nil || !validDigest(digest) || !hasCaptured || !okMembers {
		return nil, invalid()
	}
	var members []capturedMember
	seen := map[string]bool{}
	for _, entry := range entries {
		identity, okIdentity := Str(Path(entry, "identityId"))
		name, okName := Str(Path(entry, "name"))
		action, okAction := Str(Path(entry, "action"))
		if !okIdentity || !okName || !okAction || identity == "" || seen[identity] || !slices.Contains(recoveryMemberActions, action) {
			return nil, invalid()
		}
		seen[identity] = true
		members = append(members, capturedMember{identity: identity, name: name, action: action})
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
	a.readDriverKeys()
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
