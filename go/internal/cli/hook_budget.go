package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/agy"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/pi"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const (
	// hookParentReserve is the parent's diagnostic reserve
	// (provider_hook_command.rs:84) and the render reserve (1943, 2613).
	hookParentReserve = 200 * time.Millisecond
	// hookCommitReserve is commit_observation's refusal margin
	// (provider_hook_command.rs:2964) and the form record's (2854).
	hookCommitReserve = 100 * time.Millisecond
	// codexChannelHookWork is drivers/codex.rs MAXIMUM_HOOK_WORK_DURATION:
	// HOOK_TIMEOUT_SECONDS 3 s - HOOK_TIMEOUT_MARGIN 500 ms - CLEANUP_TIMEOUT 1 s.
	codexChannelHookWork = 1500 * time.Millisecond
	// The channel locator native codex.rs hook_work_duration requires.
	codexChannelBindingEnv    = "TMT_CODEX_CHANNEL_BINDING"
	codexChannelGenerationEnv = "TMT_CODEX_CHANNEL_GENERATION"
)

// hookWorkDeadline is native execute's non-worker work deadline: the budget
// (BUDGET, or the Codex channel's work duration) from the callback start, less
// the parent reserve, never before the start itself.
func hookWorkDeadline(started time.Time, codexChannel bool) time.Time {
	duration := hookBudget
	if codexChannel {
		duration = codexChannelHookWork
	}
	work := started.Add(duration - hookParentReserve)
	if work.Before(started) {
		return started
	}
	return work
}

// codexChannelHook is native codex.rs hook_work_duration's condition: both
// channel variables are present.
func codexChannelHook(lookup func(string) (string, bool)) bool {
	_, binding := lookup(codexChannelBindingEnv)
	_, generation := lookup(codexChannelGenerationEnv)
	return binding && generation
}

// commitWindowOpen is native commit_observation's guard: a commit needs more
// than 100 ms before the work deadline.
func commitWindowOpen(ctx context.Context, now time.Time) bool {
	deadline, bounded := ctx.Deadline()
	return bounded && now.Add(hookCommitReserve).Before(deadline)
}

// renderContext gives context rendering the work deadline less the render
// reserve, as native render(.., deadline - 200 ms).
func renderContext(ctx context.Context) (context.Context, context.CancelFunc) {
	deadline, bounded := ctx.Deadline()
	if !bounded {
		return context.WithCancel(ctx)
	}
	return context.WithDeadline(ctx, deadline.Add(-hookParentReserve))
}

var errHookCommitBudget = errors.New("hook budget too short to commit")

// hookBudgetState records a commit the callback refused inside its reserve,
// the server of an admitted observation (native Observation.workspace) and a
// failure the provider-facing report keeps silent (a turn end's Err).
type hookBudgetState struct {
	provider           core.DriverName
	payload            []byte
	refused            bool
	failed             bool
	workspace          *core.ServerEvidence
	writeFailure       string
	reminderDiagnostic string
}

func noteHookWriteFailure(ctx context.Context, err error) {
	state, ok := ctx.Value(hookBudgetKey{}).(*hookBudgetState)
	if !ok || state.writeFailure != "" {
		return
	}
	const prefix = "tmt: hook storage failure session-start-transaction "
	if errors.Is(err, claude.ErrLifecycleRefused) {
		class := "refused"
		if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
			class = "deadline"
		}
		state.writeFailure = prefix + "- " + class + " - -\n"
		return
	}
	var failure *storage.HookWriteFailure
	if !errors.As(err, &failure) {
		return
	}
	phase, class, code, spent := failure.Diagnostic()
	result, allowance := "-", "unspent"
	if code != 0 {
		result = strconv.Itoa(code)
	}
	if spent {
		allowance = "spent"
	}
	// Native forwards only the first printable packet, built from fixed
	// words and an optional SQLite number, without the underlying error.
	state.writeFailure = fmt.Sprintf("%s%s %s %s %s\n", prefix, phase, class, result, allowance)
}

func writeHookStorageDiagnostic(w io.Writer, packet string) {
	if packet != "" {
		_, _ = io.WriteString(w, packet)
	}
}

func noteCompactReminderOmission(ctx context.Context, step, reason string) {
	state, ok := ctx.Value(hookBudgetKey{}).(*hookBudgetState)
	if !ok || state.reminderDiagnostic != "" {
		return
	}
	state.reminderDiagnostic = fmt.Sprintf("%s: compact reminder omitted %s %s\n", flavor.Binary, step, reason)
}

func writeHookReminderDiagnostic(w io.Writer, packet string) {
	if packet != "" {
		_, _ = io.WriteString(w, packet)
	}
}

// noteHookWorkspace records the bound server of a committed, verified
// observation; the parent's advisory capture and the worker's output use it.
func noteHookWorkspace(ctx context.Context, server core.ServerEvidence) {
	if state, ok := ctx.Value(hookBudgetKey{}).(*hookBudgetState); ok {
		state.workspace = &server
	}
}

// noteHookFailure records a native Err whose provider-facing output is silent.
func noteHookFailure(ctx context.Context) {
	if state, ok := ctx.Value(hookBudgetKey{}).(*hookBudgetState); ok {
		state.failed = true
	}
}

type hookBudgetKey struct{}

func withHookBudget(ctx context.Context) (context.Context, *hookBudgetState) {
	state := &hookBudgetState{}
	return context.WithValue(ctx, hookBudgetKey{}, state), state
}

// hookCommitAllowed is native commit_observation's guard before a lifecycle
// commit. A refusal fails the whole callback, as native's Err does. Work
// without a deadline is outside a callback budget.
func hookCommitAllowed(ctx context.Context) bool {
	if _, bounded := ctx.Deadline(); !bounded || commitWindowOpen(ctx, time.Now()) {
		return true
	}
	if state, ok := ctx.Value(hookBudgetKey{}).(*hookBudgetState); ok {
		state.refused = true
	}
	return false
}

// hookCommit is one guarded lifecycle commit.
func hookCommit(ctx context.Context, store ports.Store, fn func(ports.StoreTx) error) error {
	if !hookCommitAllowed(ctx) {
		return errHookCommitBudget
	}
	return store.Write(ctx, fn)
}

// hookTurnEnd is native lifecycle decode_turn: a turn end's failures stay
// silent (Claude Stop, Codex Stop or Interrupt, Pi agent_settled).
func hookTurnEnd(provider string, body []byte) bool {
	switch provider {
	case "agy":
		_, ok := agy.DecodeStopCapture(body)
		return ok
	case "claude":
		_, ok := claude.DecodeStop(body)
		return ok
	case "codex":
		var wire struct {
			Event   string `json:"hook_event_name"`
			Session string `json:"session_id"`
		}
		return json.Unmarshal(body, &wire) == nil && wire.Session != "" &&
			(wire.Event == "Stop" || wire.Event == "Interrupt")
	case "pi":
		hook, ok := pi.DecodeHook(body)
		return ok && hook.Kind == pi.HookAgentSettled
	}
	return false
}

// hookBudgetReport is native execute's failure output once the work deadline
// passed: the provider's empty hook output on stdout ("{}" for Pi), then,
// unless a turn ended, the budget-spent line under TMT_HOOK_DEBUG=1 and the
// lifecycle error line on stderr.
type hookBudgetReport struct {
	hookReport
	empty   string
	turnEnd bool
	debug   bool
}

func (r hookBudgetReport) Human(w io.Writer) error {
	_, err := io.WriteString(w, r.empty)
	return err
}

func (r hookBudgetReport) HumanDiagnostic(w io.Writer) error {
	if r.turnEnd {
		return nil
	}
	if r.debug {
		if _, err := io.WriteString(w, flavor.Binary+": hook budget spent.\n"); err != nil {
			return err
		}
	}
	_, err := io.WriteString(w, flavor.Binary+": lifecycle context unavailable; continuing without context.\n")
	return err
}

func (hookBudgetReport) HumanStream() output.Stream { return output.Stdout }

// hookFailed is native execute's Err output; spent selects the budget-spent
// debug line (Reason::BudgetTimeout, the work deadline passed).
func (app application) hookFailed(provider string, body []byte, spent bool) output.Report {
	report := hookBudgetReport{turnEnd: hookTurnEnd(provider, body)}
	if provider == "pi" || provider == "agy" {
		report.empty = "{}"
	}
	if value, ok := app.caller.lookup("TMT_HOOK_DEBUG"); ok && value == "1" && spent {
		report.debug = true
	}
	return report
}
