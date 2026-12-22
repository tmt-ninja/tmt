package cli

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
	// compactReminderAllowance bounds the whole reminder step of one hook,
	// the wait for another storage writer included.
	compactReminderAllowance = 50 * time.Millisecond
	// compactReminderLog keeps why a compact start got no reminder, under the
	// data directory. It starts over once it has grown past its limit.
	compactReminderLog      = "compaction-reminders.log"
	compactReminderLogLimit = 64 << 10
)

// compactStart is a compact start whose reminders are not recorded yet. text
// stays empty until its context renders.
type compactStart struct {
	binding core.Binding
	text    string
}

type compactReminderStore interface {
	DigestCompaction(context.Context, core.Binding, core.DriverName, string, int, uint64) (string, error)
	Close() error
}

// compactReminderSteps are the effects the reminder step can run out of time
// in, apart from the commit window. A zero field is the real effect.
type compactReminderSteps struct {
	boundary func(context.Context, home.Root, string, string) uint64
	open     func(context.Context, home.Root) (compactReminderStore, error)
}

// openCompactReminderStore returns no store and no error without a database.
func openCompactReminderStore(ctx context.Context, root home.Root) (compactReminderStore, error) {
	store, err := storage.OpenExistingCapture(ctx, root, compactReminderAllowance)
	if err != nil || store == nil {
		return nil, err
	}
	return store, nil
}

// finishCompactReminders records and appends the after-compaction reminders.
// It is the last step before publication: nothing can discard the context once
// a reminder is recorded as given. A reminder that is not recorded stays owed
// to the next compact start of the session.
func (app application) finishCompactReminders(ctx context.Context, root home.Root, report output.Report) output.Report {
	state, ok := ctx.Value(hookBudgetKey{}).(*hookBudgetState)
	if !ok || state.compaction == nil || state.compaction.binding.Session.ProviderSessionID == nil ||
		state.provider != core.DriverClaude && state.provider != core.DriverCodex {
		return report
	}
	start := *state.compaction
	published, ok := report.(hookReport)
	if !ok || start.text == "" || published.context != encodeHookContext(start.text) {
		noteCompactReminderOmitted(root, state.provider, start.binding, "context", nil)
		return report
	}
	extra, step, err := app.claimCompactReminders(ctx, root, state, start)
	if step != "" {
		noteCompactReminderOmitted(root, state.provider, start.binding, step, err)
		return report
	}
	published.context = encodeHookContext(start.text + extra)
	return published
}

// claimCompactReminders returns the reminders it recorded, or the step that
// stopped it before anything was recorded.
func (app application) claimCompactReminders(ctx context.Context, root home.Root, state *hookBudgetState,
	start compactStart,
) (string, string, error) {
	if !commitWindowOpen(ctx, time.Now()) {
		return "", "budget", nil
	}
	steps := app.reminders
	if steps.boundary == nil {
		steps.boundary = claude.CompactBoundary
		if state.provider == core.DriverCodex {
			steps.boundary = codex.CompactBoundary
		}
	}
	if steps.open == nil {
		steps.open = openCompactReminderStore
	}
	work, cancel := context.WithTimeout(ctx, compactReminderAllowance)
	defer cancel()
	var payload struct {
		Path string `json:"transcript_path"`
	}
	var event string
	if json.Unmarshal(state.payload, &payload) == nil && payload.Path != "" {
		if end := steps.boundary(work, root, *start.binding.Session.ProviderSessionID, payload.Path); end != 0 {
			event = "boundary:" + strconv.FormatUint(end, 10)
		}
	}
	if err := work.Err(); err != nil {
		return "", "boundary", err
	}
	store, err := steps.open(work, root)
	if err == nil && store == nil {
		err = errors.New("no database")
	}
	if err != nil {
		return "", "open", err
	}
	defer store.Close()
	remaining := min(callerContextLimit, hookContextLimit) - len(start.text)
	extra, err := store.DigestCompaction(work, start.binding, state.provider, event, remaining, hookNowMs())
	if err != nil {
		return "", "record", err
	}
	return extra, "", nil
}

// noteCompactReminderOmitted is local evidence only: nothing is printed into
// the session, and a failed write changes nothing for the hook.
func noteCompactReminderOmitted(root home.Root, driver core.DriverName, binding core.Binding, step string, cause error) {
	if !filepath.IsAbs(root.Dir) {
		return
	}
	path := filepath.Join(root.Dir, compactReminderLog)
	flags := os.O_WRONLY | os.O_APPEND | os.O_CREATE
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() {
			return
		}
		if info.Size() > compactReminderLogLimit {
			flags |= os.O_TRUNC
		}
	}
	file, err := os.OpenFile(path, flags, 0600)
	if err != nil {
		return
	}
	defer file.Close()
	reason := "-"
	if cause != nil {
		reason = cause.Error()
	}
	_, _ = fmt.Fprintf(file, "%s driver=%s session=%q step=%s error=%q\n",
		time.Now().UTC().Format(time.RFC3339Nano), driver, *binding.Session.ProviderSessionID, step, reason)
}
