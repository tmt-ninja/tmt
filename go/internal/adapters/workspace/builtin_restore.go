package workspace

import (
	"context"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// BuiltinRestoreChoice pins the selected content and protected generation
// before a restore asks for consent or observes any live members.
type BuiltinRestoreChoice struct {
	document        BuiltinDocument
	RequiresConsent bool
}

func PrepareBuiltinRestore(root home.Root, selector, expect string) (BuiltinRestoreChoice, error) {
	document, err := acquireBuiltin(root, selector, expect)
	if err != nil {
		return BuiltinRestoreChoice{}, err
	}
	smaller := document.baseline != nil && (document.entry.Panes < int(document.baseline.Panes) ||
		document.entry.Agents < int(document.baseline.Agents))
	explicitDigest := expect != "" && (selector != "" || document.entry.Generation == nil)
	return BuiltinRestoreChoice{document: document, RequiresConsent: smaller && !explicitDigest}, nil
}

func (choice BuiltinRestoreChoice) Selection() (SnapshotEntry, *Generation) {
	return choice.document.entry, choice.document.baseline
}

// Restore checks the admitted selection using exact current binding evidence.
// Each eligible member is started through the ordinary built-in resume caller.
func (choice BuiltinRestoreChoice) Restore(ctx context.Context, root home.Root, fresh bool,
	observeOtherHost func(context.Context, core.Identity, core.Binding) (bool, error), start BuiltinRestoreStarter,
) []BuiltinRestoreRow {
	return choice.restoreBuiltin(ctx, fresh, func(ctx context.Context, member BuiltinMember) (BuiltinMemberPreview, error) {
		return checkBuiltinRestoreMember(ctx, root, member, observeOtherHost)
	}, start, nil)
}

// AcceptBuiltinRestoreChoice advances only an explicit, successful generation
// after checking the same protected baseline under the publication lock.
func (choice BuiltinRestoreChoice) AcceptBuiltinRestoreChoice(root home.Root, rows []BuiltinRestoreRow) (bool, error) {
	doc := choice.document
	if doc.entry.Name == nil || doc.entry.Generation == nil || len(rows) != len(doc.snapshot.Members) {
		return false, nil
	}
	for index, row := range rows {
		if string(row.IdentityID) != doc.snapshot.Members[index].Identity.ID ||
			row.Status == "failed" || row.Reason == "budget" {
			return false, nil
		}
	}
	var baseline *string
	if doc.baseline != nil {
		baseline = &doc.baseline.ID
	}
	store, err := openPublicationKey(root, builtinStoreKey)
	if err != nil {
		return false, err
	}
	defer store.close()
	return store.acceptRestoredGeneration(*doc.entry.Generation, baseline)
}

func WriteBuiltinRestoreReport(root home.Root, value any) (string, error) {
	return writeRestoreReport(root, "restore-last-pty.json", value)
}

// checkBuiltinRestoreMember reads only the current record for the saved UUID.
// Non-PTY observations come from the caller's exact host boundary.
func checkBuiltinRestoreMember(ctx context.Context, root home.Root, member BuiltinMember,
	observeOtherHost func(context.Context, core.Identity, core.Binding) (bool, error),
) (BuiltinMemberPreview, error) {
	id := core.IdentityID(member.Identity.ID)
	row := BuiltinMemberPreview{IdentityID: id, Name: member.Identity.Name, Cwd: member.Cwd,
		Harness: member.Identity.Harness, Action: "identity_missing"}
	records, err := storage.ReadWorkspacePreview(ctx, root, []core.IdentityID{id})
	if err != nil || len(records) == 0 {
		return row, err
	}
	record := records[0]
	row.Name = string(record.Identity.Name)
	live := pty.MemberUnobserved
	if binding := record.Binding; binding != nil {
		if binding.Server.Host == builtinStoreKey {
			current, err := pty.ObserveMemberState(ctx, root, record.Identity, *binding)
			if err != nil {
				return row, err
			}
			live = current.State
		} else if observeOtherHost != nil {
			running, err := observeOtherHost(ctx, record.Identity, *binding)
			if err != nil {
				return row, err
			}
			if running {
				live = pty.MemberRunning
			}
		}
	}
	row.Action = builtinMemberAction(member, record.Remembered, live, true)
	return row, ctx.Err()
}

// BuiltinRestoreRow records what happened at one member's turn.
type BuiltinRestoreRow struct {
	IdentityID core.IdentityID `json:"identityId"`
	Name       string          `json:"name"`
	Cwd        *string         `json:"cwd"`
	Status     string          `json:"status"`
	Reason     string          `json:"reason"`
	Message    string          `json:"message"`
	Retry      *string         `json:"retry"`
	Tail       *string         `json:"tail"`
}

type BuiltinRestoreStarter func(context.Context, core.IdentityID, string, bool) BuiltinRestoreStart

type BuiltinRestoreStart struct {
	Unconfirmed bool
	FailureTail *string
}

// restoreBuiltin visits the recorded members in order. Each gets its own
// short recheck and, if admitted, one start limited by the shared deadline.
func (choice BuiltinRestoreChoice) restoreBuiltin(
	ctx context.Context,
	fresh bool,
	check func(context.Context, BuiltinMember) (BuiltinMemberPreview, error),
	start BuiltinRestoreStarter,
	progress func(int, int, BuiltinRestoreRow),
) []BuiltinRestoreRow {
	members := choice.document.snapshot.Members
	rows := make([]BuiltinRestoreRow, 0, len(members))
	for i, member := range members {
		row := restoreBuiltinMember(ctx, member, fresh, check, start)
		rows = append(rows, row)
		if progress != nil {
			progress(i+1, len(members), row)
		}
	}
	return rows
}

func restoreBuiltinMember(
	ctx context.Context,
	member BuiltinMember,
	fresh bool,
	check func(context.Context, BuiltinMember) (BuiltinMemberPreview, error),
	start BuiltinRestoreStarter,
) BuiltinRestoreRow {
	row := BuiltinRestoreRow{IdentityID: core.IdentityID(member.Identity.ID), Name: member.Identity.Name,
		Cwd: member.Cwd, Status: "needs_you"}
	flag := ""
	if fresh {
		flag = "--new"
	}
	deadline, bounded := ctx.Deadline()
	if ctx.Err() != nil || bounded && time.Until(deadline) < time.Second {
		command := row.retryCommand(flag)
		row.Reason = "budget"
		row.Message = "needs you (the restore ran out of time; " + command + ")"
		row.Retry = &command
		return row
	}

	checkCtx, cancel := context.WithTimeout(ctx, time.Second)
	checked, err := check(checkCtx, member)
	cancel()
	if err != nil {
		command := row.retryCommand("")
		row.Reason, row.Message = "unchecked", "needs you (its current state could not be read)"
		row.Retry = &command
		return row
	}
	row.Name = checked.Name
	row.Reason = checked.Action
	switch checked.Action {
	case "identity_missing":
		row.Message = "needs you (original identity is missing)"
		return row
	case "live":
		row.Status, row.Message = "skipped", "skipped (already running)"
		return row
	case "ended":
		row.Status = "skipped"
		row.Message = "skipped (ended, not restored; " + row.retryCommand(flag) + ")"
		return row
	case "folder_missing":
		command := row.retryCommand(flag)
		folder := ""
		if row.Cwd != nil {
			folder = *row.Cwd
		}
		row.Message = "needs you (folder " + core.CommandWord(folder) + " is missing; recreate it, then " + command + ")"
		row.Retry = &command
		return row
	case "no_remembered_session":
		if !fresh {
			command := row.retryCommand("--new")
			row.Message = "needs you (no remembered conversation; " + command + ")"
			row.Retry = &command
			return row
		}
	case "stale_requires_retry":
		if !fresh {
			command := row.retryCommand("--retry")
			row.Reason = "stale"
			row.Message = "needs you (stale conversation; " + command + ")"
			row.Retry = &command
			return row
		}
	case "resumable":
	default:
		row.Reason, row.Message = "unchecked", "needs you (its current state could not be read)"
		return row
	}

	if start == nil {
		row.Status, row.Reason, row.Message = "failed", "revival_unavailable", "failed (built-in member revival is not available)"
		return row
	}

	directory := "."
	if row.Cwd != nil {
		directory = *row.Cwd
	}
	startCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	outcome := start(startCtx, row.IdentityID, directory, fresh)
	switch {
	case outcome.Unconfirmed:
		row.Status, row.Reason = "failed", "unconfirmed"
		row.Message = "failed (start not confirmed in time; check " + flavor.Binary + " workspace show --host pty before retrying)"
	case outcome.FailureTail != nil:
		command := row.retryCommand(flag)
		row.Status, row.Reason, row.Message = "failed", "start_failed", "failed (start refused)"
		row.Tail, row.Retry = outcome.FailureTail, &command
	case fresh:
		row.Status, row.Reason, row.Message = "started", "fresh", "started (new conversation)"
	default:
		row.Status, row.Reason, row.Message = "started", "resume_requested", "started (resume requested)"
	}
	return row
}

func (row BuiltinRestoreRow) retryCommand(flag string) string {
	command := flavor.Binary + " resume --host pty"
	if flag != "" {
		command += " " + flag
	}
	command += " -- " + core.CommandWord(row.Name)
	if row.Cwd != nil {
		return "cd " + core.CommandWord(*row.Cwd) + " && " + command
	}
	return command
}
