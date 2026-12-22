package cli

import (
	"cmp"
	"context"
	json "encoding/json/v2"
	"errors"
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
	// compactReminderBudget covers every reminder step of one callback.
	compactReminderBudget = 50 * time.Millisecond
	// compactOmissionLog explains omitted reminders. It starts over once it
	// passes compactOmissionLimit.
	compactOmissionLog   = "compact-reminder-omissions.jsonl"
	compactOmissionLimit = 64 * 1024
)

// compactStart is a verified, rendered compact start that may still take
// reminders. Recording one is the callback's last step before publication, so
// a callback that fails earlier leaves the reminder for the next compact start.
type compactStart struct {
	root    home.Root
	binding core.Binding
	text    string
}

type compactStore interface {
	DigestCompaction(context.Context, core.Binding, core.DriverName, string, int, uint64) (string, error)
	Close() error
}

// compactSteps are the effects that can outlast compactReminderBudget.
type compactSteps struct {
	boundary func(context.Context, home.Root, string, string) uint64
	open     func(context.Context, home.Root, time.Duration) (compactStore, error)
}

// compactOmission is one line of compactOmissionLog. Step is context, window,
// transcript, open, record or boundary. Reason is deadline or the step's own
// error.
type compactOmission struct {
	At       string          `json:"at"`
	Identity core.IdentityID `json:"identityId"`
	Driver   core.DriverName `json:"driver"`
	Session  string          `json:"session"`
	Step     string          `json:"step"`
	Reason   string          `json:"reason"`
}

func noteCompactStart(ctx context.Context, root home.Root, binding core.Binding, text string) {
	if state, ok := ctx.Value(hookBudgetKey{}).(*hookBudgetState); ok {
		state.compact = &compactStart{root: root, binding: binding, text: text}
	}
}

func openCompactStore(ctx context.Context, root home.Root, wait time.Duration) (compactStore, error) {
	store, err := storage.OpenExistingCapture(ctx, root, wait)
	if err != nil {
		return nil, err
	}
	if store == nil {
		return nil, errors.New("no store")
	}
	return store, nil
}

// finishCompactStart adds the reminders owed to a compact start once the
// callback's result is settled. An omission changes nothing in the report.
func (s *hookBudgetState) finishCompactStart(ctx context.Context, report output.Report, failed bool) output.Report {
	steps := compactSteps{open: openCompactStore}
	switch s.provider {
	case core.DriverClaude:
		steps.boundary = claude.CompactBoundary
	case core.DriverCodex:
		steps.boundary = codex.CompactBoundary
	default:
		return report
	}
	return s.addCompactReminders(ctx, report, failed, steps)
}

func (s *hookBudgetState) addCompactReminders(ctx context.Context, report output.Report, failed bool, steps compactSteps) output.Report {
	if s.compact == nil {
		return report
	}
	if published, ok := report.(hookReport); failed || !ok || published.context == "" {
		s.noteCompactOmission("context", cmp.Or(ctx.Err(), errors.New("callback published no context")))
		return report
	}
	extra, step, err := s.compactReminders(ctx, steps)
	if err != nil {
		s.noteCompactOmission(step, err)
		return report
	}
	if extra == "" {
		return report
	}
	return hookReport{context: encodeHookContext(s.compact.text + extra)}
}

// compactReminders names the step that failed. Every step before the record
// commits leaves no trace in storage, so the next compact start tries again.
func (s *hookBudgetState) compactReminders(ctx context.Context, steps compactSteps) (text, step string, err error) {
	if !commitWindowOpen(ctx, time.Now()) {
		return "", "window", context.DeadlineExceeded
	}
	work, cancel := context.WithTimeout(ctx, compactReminderBudget)
	defer cancel()
	deadline, _ := work.Deadline()
	// SQLite can report an expired wait as busy. The deadline is the cause.
	defer func() {
		if err != nil && !errors.Is(err, storage.ErrCompactStartUsed) && !time.Now().Before(deadline) {
			err = context.DeadlineExceeded
		}
	}()
	var start struct {
		Path string `json:"transcript_path"`
	}
	b, event := s.compact.binding, ""
	if json.Unmarshal(s.payload, &start) == nil && start.Path != "" {
		if end := steps.boundary(work, s.compact.root, *b.Session.ProviderSessionID, start.Path); end != 0 {
			event = "boundary:" + strconv.FormatUint(end, 10)
		}
	}
	if err := work.Err(); err != nil {
		return "", "transcript", err
	}
	// Wait out another writer, but only within the same deadline.
	store, err := steps.open(work, s.compact.root, max(0, time.Until(deadline)))
	if err != nil {
		return "", "open", err
	}
	defer store.Close()
	remaining := min(callerContextLimit, hookContextLimit) - len(s.compact.text)
	text, err = store.DigestCompaction(work, b, s.provider, event, remaining, hookNowMs())
	if errors.Is(err, storage.ErrCompactStartUsed) {
		return "", "boundary", err
	}
	return text, "record", err
}

// noteCompactOmission is best effort: a reminder never fails its callback.
func (s *hookBudgetState) noteCompactOmission(step string, cause error) {
	b := s.compact.binding
	reason := cause.Error()
	if errors.Is(cause, context.DeadlineExceeded) {
		reason = "deadline"
	}
	line, err := json.Marshal(compactOmission{At: time.Now().UTC().Format(time.RFC3339Nano), Identity: b.IdentityID,
		Driver: s.provider, Session: *b.Session.ProviderSessionID, Step: step, Reason: reason})
	if err != nil {
		return
	}
	dir, err := os.OpenRoot(s.compact.root.Dir)
	if err != nil {
		return
	}
	defer dir.Close()
	log, err := dir.OpenFile(compactOmissionLog, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
	if err != nil {
		return
	}
	defer log.Close()
	if info, err := log.Stat(); err != nil || info.Size() > compactOmissionLimit && log.Truncate(0) != nil {
		return
	}
	_, _ = log.Write(append(line, '\n'))
}
