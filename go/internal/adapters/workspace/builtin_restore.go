package workspace

import (
	"context"
	"strings"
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
	// Destination is empty when the person chose to keep each saved place.
	Destination     string
	document        BuiltinDocument
	RequiresConsent bool
	// Progress, when set, hears each member's result as soon as it is known.
	Progress func(name, message string)
	// Held are members that do not start before a person agreed to it.
	Held map[core.IdentityID]bool
}

func PrepareBuiltinRestore(root home.Root, selector, expect string) (BuiltinRestoreChoice, error) {
	document, err := acquireBuiltin(root, selector, expect)
	if err != nil {
		return BuiltinRestoreChoice{}, err
	}
	smaller := document.baseline != nil && (document.entry.Panes < int(document.baseline.Panes) ||
		document.entry.Agents < int(document.baseline.Agents))
	// Without a selector the list of owed members adds whoever this one lacks.
	covered := expect != "" || selector == "" && document.entry.Generation != nil
	return BuiltinRestoreChoice{document: document, RequiresConsent: smaller && !covered}, nil
}

func (choice BuiltinRestoreChoice) Selection() (SnapshotEntry, *Generation) {
	return choice.document.entry, choice.document.baseline
}

// Members lists the members once each, in the saved order.
func (choice BuiltinRestoreChoice) Members() []SourceMember {
	var members []SourceMember
	for _, member := range choice.document.snapshot.Members {
		members = append(members, SourceMember{ID: member.Identity.ID, Name: member.Identity.Name, Folder: member.Cwd})
	}
	return members
}

// Restore checks the admitted selection using exact current binding evidence.
// Each eligible member is started through the ordinary built-in resume caller.
func (choice BuiltinRestoreChoice) Restore(ctx context.Context, root home.Root, fresh bool,
	observeOtherHost func(context.Context, core.Identity, core.Binding) (bool, error), start BuiltinRestoreStarter,
) []BuiltinRestoreRow {
	return choice.restoreBuiltin(ctx, fresh, func(ctx context.Context, member BuiltinMember) (BuiltinMemberPreview, error) {
		checked, err := checkBuiltinRestoreMember(ctx, root, member, observeOtherHost)
		startable := checked.Action == "resumable" || fresh && startsAnew(checked.Action)
		if err == nil && startable && choice.Held[checked.IdentityID] {
			checked.Action = "start_options"
		}
		return checked, err
	}, start, func(_, _ int, row BuiltinRestoreRow) {
		if choice.Progress != nil && row.Status != "started" {
			choice.Progress(row.Name, row.Message)
		}
	})
}

// Confirm settles the members whose terminal answered. The terminal is
// confirmed before its agent has shown that it can go on.
func (choice BuiltinRestoreChoice) Confirm(ctx context.Context, root home.Root, rows []BuiltinRestoreRow) {
	var started []startedMember
	for i, row := range rows {
		if row.Status == "started" {
			started = append(started, startedMember{row: i, id: row.IdentityID, answered: true, retry: row.retryCommand,
				here: func(binding core.Binding) bool { return binding.Server.Host == builtinStoreKey },
				closing: func(ctx context.Context, binding core.Binding) bool {
					current, err := pty.ObserveMemberState(ctx, root, core.Identity{ID: row.IdentityID}, binding)
					return err == nil && current.State == pty.MemberRunning
				},
				look: flavor.Binary + " attach " + core.CommandWord(row.Name) + " shows why"})
		}
	}
	for index, result := range confirmStarts(ctx, root, started, func(row int, message string) {
		if choice.Progress != nil {
			choice.Progress(rows[row].Name, message)
		}
	}) {
		row := &rows[index]
		row.Steps = result.Steps
		switch result.Status {
		case "started":
			if row.Reason != "fresh" {
				row.Message = result.Message
			}
		case "failed":
			row.Status, row.Reason, row.Message, row.Retry = "failed", "ended", result.Message, result.Retry
		default:
			row.Status, row.Reason, row.Message = "failed", "unconfirmed", result.Message
		}
	}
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
			row.Status == "failed" || row.Reason == "stopped" {
			return false, nil
		}
	}
	var baseline *string
	if doc.baseline != nil {
		baseline = &doc.baseline.ID
	}
	return acceptRestored(root, builtinStoreKey, *doc.entry.Generation, baseline)
}

func WriteBuiltinRestoreReport(root home.Root, value any) (string, error) {
	return writeRestoreReport(root, "restore-last-pty.json", value)
}

func startsAnew(action string) bool {
	return action == "resumable" || action == "no_remembered_session" || action == "stale_requires_retry"
}

// StartsAnew reports whether a restore with new conversations would start the
// member now, by the check that the restore itself makes at its turn.
func (m SourceMember) StartsAnew(ctx context.Context, root home.Root,
	observeOtherHost func(context.Context, core.Identity, core.Binding) (bool, error),
) bool {
	checked, err := checkBuiltinRestoreMember(ctx, root, BuiltinMember{Cwd: m.Folder, Identity: SnapshotIdentity{ID: m.ID, Name: m.Name}}, observeOtherHost)
	return err == nil && startsAnew(checked.Action)
}

// checkBuiltinRestoreMember reads only the current record for the saved UUID.
// Non-PTY observations come from the caller's exact host boundary.
func checkBuiltinRestoreMember(ctx context.Context, root home.Root, member BuiltinMember,
	observeOtherHost func(context.Context, core.Identity, core.Binding) (bool, error),
) (BuiltinMemberPreview, error) {
	id := core.IdentityID(member.Identity.ID)
	row := BuiltinMemberPreview{IdentityID: id, Name: member.Identity.Name, Cwd: member.Cwd,
		Harness: member.Identity.Harness, Action: "identity_missing"}
	records, err := readSettled(ctx, func(ctx context.Context) ([]storage.WorkspaceIdentity, error) {
		return storage.ReadWorkspacePreview(ctx, root, []core.IdentityID{id})
	})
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
	row.again = failedStartEnded(ctx, record.Remembered, record.Binding)
	row.Action = builtinMemberAction(member, record.Remembered, live, true, row.again)
	return row, ctx.Err()
}

// BuiltinRestoreRow records what happened at one member's turn.
type BuiltinRestoreRow struct {
	Headless   bool            `json:"headless,omitempty"`
	IdentityID core.IdentityID `json:"identityId"`
	Name       string          `json:"name"`
	Cwd        *string         `json:"cwd"`
	Status     string          `json:"status"`
	Reason     string          `json:"reason"`
	Message    string          `json:"message"`
	Retry      *string         `json:"retry"`
	Tail       *string         `json:"tail"`
	Steps      *StartSteps     `json:"steps,omitempty"`
}

type BuiltinRestoreStarter func(ctx context.Context, id core.IdentityID, folder string, fresh, headless bool) BuiltinRestoreStart

type BuiltinRestoreStart struct {
	Unconfirmed bool
	FailureTail *string
}

// builtinCheckWithin bounds reading one member and asking its host.
const builtinCheckWithin = 10 * time.Second

// restoreBuiltin visits the recorded members in order. Each gets its own
// recheck and, if admitted, one start, each with its own limit and none for all
// of them together (#8948).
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
		row := choice.restoreBuiltinMember(ctx, member, fresh, check, start)
		rows = append(rows, row)
		if progress != nil {
			progress(i+1, len(members), row)
		}
	}
	return rows
}

func (choice BuiltinRestoreChoice) restoreBuiltinMember(
	ctx context.Context,
	member BuiltinMember,
	fresh bool,
	check func(context.Context, BuiltinMember) (BuiltinMemberPreview, error),
	start BuiltinRestoreStarter,
) BuiltinRestoreRow {
	row := BuiltinRestoreRow{IdentityID: core.IdentityID(member.Identity.ID), Name: member.Identity.Name,
		Cwd: member.Cwd, Status: "needs_you", Headless: member.Identity.Headless && choice.Destination == ""}
	flag := ""
	if fresh {
		flag = "--new"
	}
	if ctx.Err() != nil {
		command := row.retryCommand(flag)
		row.Reason = "stopped"
		row.Message = "needs you (the restore was stopped before it started; run the restore again, or " + command + ")"
		row.Retry = &command
		return row
	}

	// The member under way is finished; the next one sees that ctx has ended.
	ctx = context.WithoutCancel(ctx)
	checkCtx, cancel := context.WithTimeout(ctx, builtinCheckWithin)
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
	case "start_options":
		command := row.retryCommand(strings.TrimSpace(flag + " " + acceptMissingOptions))
		row.Message = "needs you (" + optionsMissing + command + ")"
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
		if !fresh && !checked.again {
			command := row.retryCommand("")
			row.Reason = "stale"
			row.Message = "needs you (its last start failed; " + command + ")"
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
	outcome := start(startCtx, row.IdentityID, directory, fresh, row.Headless)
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
	command := flavor.Binary + " resume --host " + core.BuiltinHostWord(row.Headless)
	if flag != "" {
		command += " " + flag
	}
	command += " -- " + core.CommandWord(row.Name)
	if row.Cwd != nil {
		return "cd " + core.CommandWord(*row.Cwd) + " && " + command
	}
	return command
}
