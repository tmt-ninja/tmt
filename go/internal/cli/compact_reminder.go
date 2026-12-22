package cli

import (
	"context"
	json "encoding/json/v2"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

const (
	// compactReminderDir holds one note per identity under the TMT home.
	compactReminderDir  = "compact-reminders"
	compactReminderWork = 50 * time.Millisecond
)

// compactReminderStore is the part of Core storage a compact start uses.
type compactReminderStore interface {
	DigestCompaction(ctx context.Context, b core.Binding, driver core.DriverName, event string, remaining int, owed bool, now uint64) (string, error)
	Close() error
}

// compactReminderSteps are the effects a test replaces; nil is the real one.
type compactReminderSteps struct {
	boundary func(context.Context, home.Root, string, string) uint64
	open     func(context.Context, home.Root) (compactReminderStore, error)
}

func openCompactReminderStore(ctx context.Context, root home.Root) (compactReminderStore, error) {
	store, err := storage.OpenExistingCapture(ctx, root, 0)
	if store == nil {
		return nil, err
	}
	return store, err
}

// compactReminderNote is a file, not a row: it must survive a store that
// cannot be opened or written.
type compactReminderNote struct {
	Session    string `json:"session"`
	Owed       bool   `json:"owed"`
	Event      string `json:"event"`
	Failure    string `json:"failure"`
	FailedAtMs uint64 `json:"failedAtMs"`
}

// pendingCompactReminder is one compact start's claim on the note. It is
// written as owed before any work, so a killed hook stays owed.
type pendingCompactReminder struct {
	path   string
	note   compactReminderNote
	owed   bool // an earlier compact start of this session was not answered
	failed bool
}

func beginCompactReminder(root home.Root, identity core.IdentityID, session string) *pendingCompactReminder {
	p := &pendingCompactReminder{path: filepath.Join(root.Dir, compactReminderDir, string(identity)+".json")}
	if file, err := os.Open(p.path); err == nil {
		body, err := io.ReadAll(io.LimitReader(file, 4096))
		_ = file.Close()
		if err != nil || json.Unmarshal(body, &p.note) != nil {
			p.note = compactReminderNote{}
		}
	}
	p.owed = p.note.Owed && p.note.Session == session
	p.note.Session, p.note.Owed, p.note.Event = session, true, ""
	p.write()
	return p
}

func (p *pendingCompactReminder) fail(step string, err error) {
	p.failed = true
	// One bounded line: the note must stay readable within its read limit.
	p.note.Failure = step + ": " + err.Error()
	p.note.Failure = strings.ToValidUTF8(p.note.Failure[:min(len(p.note.Failure), 512)], "")
	p.note.FailedAtMs = hookNowMs()
	p.write()
}

// settle records whether the hook result carries what this start owed.
func (p *pendingCompactReminder) settle(published bool) {
	if !published && !p.failed {
		p.fail("publish", errHookResultDiscarded)
	}
	p.note.Owed = p.failed
	p.write()
}

// settleReminder runs after the result left the process, so a hook stopped
// before that stays owed.
func (run hookRun) settleReminder(written bool) {
	if run.reminder != nil {
		run.reminder.settle(written && !run.failed && hookReportContext(run.report) != "")
	}
}

// write is best effort: the hook never fails or waits because of a reminder.
func (p *pendingCompactReminder) write() {
	body, err := json.Marshal(p.note)
	if err != nil || os.MkdirAll(filepath.Dir(p.path), 0o700) != nil {
		return
	}
	temp, err := os.CreateTemp(filepath.Dir(p.path), ".note-*")
	if err != nil {
		return
	}
	defer func() { _ = os.Remove(temp.Name()) }()
	_, err = temp.Write(body)
	if temp.Close() == nil && err == nil {
		_ = os.Rename(temp.Name(), p.path)
	}
}

// Only an admitted compact start can consult transcript evidence or open
// the reminder store. Unsupported coverage is static in rules show.
func compactReminders(ctx context.Context, root home.Root, b core.Binding, compacted bool, remaining int) string {
	state, ok := ctx.Value(hookBudgetKey{}).(*hookBudgetState)
	if !compacted || !ok || b.Session.ProviderSessionID == nil {
		return ""
	}
	steps := state.compaction
	switch state.provider {
	case core.DriverClaude:
		if steps.boundary == nil {
			steps.boundary = claude.CompactBoundary
		}
	case core.DriverCodex:
		if steps.boundary == nil {
			steps.boundary = codex.CompactBoundary
		}
	default:
		return ""
	}
	if steps.open == nil {
		steps.open = openCompactReminderStore
	}
	pending := beginCompactReminder(root, b.IdentityID, *b.Session.ProviderSessionID)
	state.reminder = pending
	if !commitWindowOpen(ctx, time.Now()) {
		pending.fail("budget", errHookCommitBudget)
		return ""
	}
	work, cancel := context.WithTimeout(ctx, compactReminderWork)
	defer cancel()
	var start struct {
		Path string `json:"transcript_path"`
	}
	var event string
	if json.Unmarshal(state.payload, &start) == nil && start.Path != "" {
		if end := steps.boundary(work, root, *b.Session.ProviderSessionID, start.Path); end != 0 {
			event = "boundary:" + strconv.FormatUint(end, 10)
		}
	}
	// A boundary cut short must not fall back to the key of an older compaction.
	if err := work.Err(); err != nil {
		pending.fail("transcript", err)
		return ""
	}
	pending.note.Event = event
	store, err := steps.open(work, root)
	if err != nil {
		pending.fail("store-open", err)
		return ""
	}
	if store == nil {
		return ""
	}
	defer store.Close()
	extra, err := store.DigestCompaction(work, b, state.provider, event, remaining, pending.owed, hookNowMs())
	if err != nil {
		pending.fail("store-write", err)
		return ""
	}
	return extra
}
