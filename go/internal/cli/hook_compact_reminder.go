package cli

import (
	"context"
	json "encoding/json/v2"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

const (
	compactReminderLimit = 50 * time.Millisecond
	compactReminderLogs  = "compact-reminder-"
)

// compactStart is an admitted compact start and, once verified, its context.
type compactStart struct {
	binding core.Binding
	text    string
}

func noteCompactStart(ctx context.Context, binding core.Binding, compacted bool) *compactStart {
	start := &compactStart{binding: binding}
	if state, ok := ctx.Value(hookBudgetKey{}).(*hookBudgetState); ok && compacted {
		state.compact = start
	}
	return start
}

// giveCompactReminders is a compact start's last step. The store records a
// reminder as given, so nothing after that write may discard the context.
// Any earlier failure records nothing, and the next compact start gives it.
func (app application) giveCompactReminders(ctx context.Context, root home.Root, budget *hookBudgetState,
	run hookRun, spent bool,
) output.Report {
	start := budget.compact
	omit := func(step, reason string) output.Report {
		logOmittedReminder(root, budget.provider, start.binding.IdentityID, step, reason)
		return run.report
	}
	at := func(step string) {
		if app.reminderStep != nil {
			app.reminderStep(step)
		}
	}
	at("budget")
	if spent || !run.failed && !commitWindowOpen(ctx, time.Now()) {
		return omit("budget", "deadline")
	}
	if run.failed {
		return omit("context", "unavailable")
	}
	var boundary func(context.Context, home.Root, string, string) uint64
	switch budget.provider {
	case core.DriverClaude:
		boundary = claude.CompactBoundary
	case core.DriverCodex:
		boundary = codex.CompactBoundary
	default:
		return run.report
	}
	work, cancel := context.WithTimeout(ctx, compactReminderLimit)
	defer cancel()
	at("transcript")
	var payload struct {
		Path string `json:"transcript_path"`
	}
	var event string
	if json.Unmarshal(budget.payload, &payload) == nil && payload.Path != "" {
		if end := boundary(work, root, *start.binding.Session.ProviderSessionID, payload.Path); end != 0 {
			event = "boundary:" + strconv.FormatUint(end, 10)
		}
	}
	if work.Err() != nil {
		return omit("transcript", "deadline")
	}
	at("open")
	// Another writer may hold the store. Wait only inside the same limit.
	store, err := storage.OpenExistingCapture(work, root, compactReminderLimit)
	if err != nil {
		return omit("open", storage.HookFailureClass(err))
	}
	if store == nil {
		return omit("open", "absent")
	}
	defer store.Close()
	at("claim")
	extra, coalesced, err := store.DigestCompaction(work, start.binding, budget.provider, event,
		min(callerContextLimit, hookContextLimit)-len(start.text), hookNowMs())
	if err != nil {
		return omit("claim", storage.HookFailureClass(err))
	}
	at("publish")
	if coalesced {
		_ = omit("transcript", "no_boundary")
	}
	if extra == "" {
		return run.report
	}
	return hookReport{context: encodeHookContext(start.text + extra)}
}

// logOmittedReminder keeps the reason outside the provider session. It holds
// fixed words and an identity ID, never a path, prompt or error text.
func logOmittedReminder(root home.Root, driver core.DriverName, identity core.IdentityID, step, reason string) {
	dir, err := os.OpenRoot(root.Dir)
	if err != nil {
		return
	}
	defer dir.Close()
	pruneHookLogs(dir, compactReminderLogs)
	log, err := dir.OpenFile(compactReminderLogs+talkUUID()+".log", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return
	}
	defer log.Close()
	fmt.Fprintf(log, "compact_reminder=omitted step=%s reason=%s driver=%s identity=%s\n", step, reason, driver, identity)
}
