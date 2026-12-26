//go:build darwin || linux

package runtime

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// EmbeddedCodexCallerProbeError distinguishes the initial caller probe
// from later argv, launcher and placement checks.
type EmbeddedCodexCallerProbeError struct{ err error }

func (e *EmbeddedCodexCallerProbeError) Error() string { return e.err.Error() }
func (e *EmbeddedCodexCallerProbeError) Unwrap() error { return e.err }

// ErrEmbeddedCodexDigestSessionMismatch reports a proved independent
// caller whose live incarnation differs from the running binding.
var ErrEmbeddedCodexDigestSessionMismatch = errors.New("embedded Codex Digest caller differs from the recorded runtime")

// ErrEmbeddedCodexDigestAwaitingRuntimeMismatch reports an independent
// caller that cannot continue the awaiting binding's recorded runtime.
var ErrEmbeddedCodexDigestAwaitingRuntimeMismatch = errors.New("embedded Codex Digest caller cannot continue the awaiting runtime")

// ProveEmbeddedCodexHook verifies a callback inside the exact managed
// foreground. Callers supply the captured owner and a fresh pane probe.
// Shared app-server callbacks require separate channel enrollment evidence.
func (o Observer) ProveEmbeddedCodexHook(ctx context.Context, identity core.Identity, binding core.Binding,
	probe core.EndpointProbe, owner Incarnation, caller int,
) (Incarnation, error) {
	return o.proveEmbeddedCodexHook(ctx, identity, binding, probe, owner, caller, 0, nil, nil, nil)
}

// ProveEmbeddedCodexDigestHook checks the verified caller before interpreting
// its session, observing its launcher and confirming foreground placement.
func (o Observer) ProveEmbeddedCodexDigestHook(ctx context.Context, identity core.Identity, binding core.Binding,
	probe core.EndpointProbe, owner Incarnation, caller, hostPID int, checkProcess func() error,
	beforeOwner func(Incarnation) (bool, error),
	checkOwner func(Observation, error) error,
) (Incarnation, error) {
	return o.proveEmbeddedCodexHook(ctx, identity, binding, probe, owner, caller, hostPID, checkProcess, beforeOwner, checkOwner)
}

func (o Observer) proveEmbeddedCodexHook(ctx context.Context, identity core.Identity, binding core.Binding,
	probe core.EndpointProbe, owner Incarnation, caller, hostPID int, checkProcess func() error,
	beforeOwner func(Incarnation) (bool, error),
	checkOwner func(Observation, error) error,
) (Incarnation, error) {
	if !owner.Valid() || !validPID(caller) || binding.PanePID == 0 || binding.PanePID > math.MaxInt32 {
		return Incarnation{}, nil
	}
	state, pane := core.EvaluateBinding(identity, &binding, probe)
	if state != core.BindingActive || pane == nil || pane.Incarnation == nil || binding.PaneIncarnation == nil ||
		*pane.Incarnation != *binding.PaneIncarnation {
		return Incarnation{}, nil
	}
	session := binding.Session
	running := session.RuntimeState == "running"
	switch session.RuntimeState {
	case "running":
		if session.PlainProgram != nil || session.Runtime == nil || session.LaunchOwner == nil ||
			session.LaunchOwner.PID != uint64(owner.PID) || session.LaunchOwner.StartIdentity != owner.Start {
			return Incarnation{}, nil
		}
	case "unknown", "ended":
		// The writer must still prove the exact persisted launch intent.
	default:
		return Incarnation{}, nil
	}
	headless := false
	readMain := func(reportProbeFailure bool) (int, bool, error) {
		got, err := o.queryPS(ctx, ancestryLimit, "-A", "-o", "pid=,ppid=,pgid=,tpgid=,comm=")
		if reportProbeFailure {
			if err == nil && got.ExitCode != 0 {
				err = fmt.Errorf("Codex caller inventory exited with status %d", got.ExitCode)
			}
			if err != nil {
				return 0, false, &EmbeddedCodexCallerProbeError{err: err}
			}
		}
		if err != nil || got.ExitCode != 0 {
			return 0, false, err
		}
		rows := parseProcessRows(got.Stdout, true)
		main, placed := embeddedCodexHookPlacement(rows, caller, int(binding.PanePID), owner.PID)
		if runner := rows[main].parent; placed && runner != owner.PID && o.isRunner(ctx, runner, rows[runner].rawCommand) {
			main, headless = runner, true
		}
		return main, placed, nil
	}
	reportSessionMismatch := running && o.ReportCallerProbeFailure && session.Runtime.PID <= math.MaxInt32 &&
		(Incarnation{PID: int(session.Runtime.PID), Start: session.Runtime.StartIdentity}).Valid()
	main, placed, err := readMain(o.ReportCallerProbeFailure)
	if err != nil {
		return Incarnation{}, err
	}
	if main == 0 {
		if o.RequireLiveCaller {
			return Incarnation{}, &EmbeddedCodexCallerProbeError{err: errors.New("main Codex caller process not found")}
		}
		return Incarnation{}, nil
	}
	pidMismatch := running && session.Runtime.PID != uint64(main)
	if !o.RequireLiveCaller && (!placed || pidMismatch && !reportSessionMismatch) {
		return Incarnation{}, nil
	}
	live, err := o.Observe(ctx, main)
	if o.ReportCallerProbeFailure || o.RequireLiveCaller {
		if err == nil && live.State != Alive && (o.RequireLiveCaller || live.State == Suspended || live.State == Gone) {
			err = errors.New("observed Codex caller could not be confirmed live")
		}
		if err != nil {
			return Incarnation{}, &EmbeddedCodexCallerProbeError{err: err}
		}
	}
	if err == nil && live.State == Alive && hostPID != 0 && live.Incarnation.PID != hostPID {
		return Incarnation{}, &EmbeddedCodexCallerProbeError{err: errors.New("live Codex caller differs from host attribution")}
	}
	sessionMismatch := pidMismatch || running && session.Runtime.StartIdentity != live.Incarnation.Start
	if err != nil || live.State != Alive || !placed || sessionMismatch && !reportSessionMismatch {
		return Incarnation{}, err
	}
	var parsed bool
	independent, err := o.ProbeLaunchCommand(ctx, live.Incarnation, func(command, args string) bool {
		var embedded bool
		if headless {
			parsed = true
			return runnerCommand(command, args)
		}
		embedded, parsed = embeddedCodexHookCommand(command, args)
		return embedded
	})
	if err != nil {
		return Incarnation{}, err
	}
	if !parsed {
		if sessionMismatch {
			return Incarnation{}, nil
		}
		return Incarnation{}, errors.New("Codex process arguments unavailable")
	}
	if !independent {
		// A shared server is proved through its private channel record.
		return Incarnation{}, nil
	}
	if checkProcess != nil {
		if err := checkProcess(); err != nil {
			return Incarnation{}, err
		}
	}
	if sessionMismatch {
		return Incarnation{}, ErrEmbeddedCodexDigestSessionMismatch
	}
	if o.CheckAwaitingCodexRuntime && session.Runtime != nil &&
		(session.Runtime.PID != uint64(live.Incarnation.PID) || session.Runtime.StartIdentity != live.Incarnation.Start) {
		return Incarnation{}, ErrEmbeddedCodexDigestAwaitingRuntimeMismatch
	}
	if running && beforeOwner != nil {
		ok, err := beforeOwner(live.Incarnation)
		if err != nil || !ok {
			return Incarnation{}, err
		}
	}
	liveOwner, err := o.Observe(ctx, owner.PID)
	if (running || o.CheckAwaitingCodexRuntime) && checkOwner != nil {
		if checkErr := checkOwner(liveOwner, err); checkErr != nil {
			return Incarnation{}, checkErr
		}
	}
	if err != nil || liveOwner.Match(owner) != Alive {
		return Incarnation{}, err
	}
	confirmed, stillPlaced, err := readMain(false)
	if err != nil || !stillPlaced || confirmed != main {
		return Incarnation{}, err
	}
	return live.Incarnation, nil
}

func embeddedCodexHookPlacement(rows map[int]processRow, caller, pane, owner int) (int, bool) {
	main := findMain(rows, caller, pane, "codex")
	placed := main != 0 && main != caller && main != owner &&
		foregroundProvider(rows, main, pane) == "codex" && processDescends(rows, main, owner)
	return main, placed
}

// Native fences any app-server word after the independently observed argv[0]
// because ps cannot recover argument boundaries. Words after "--" are the
// initial prompt, never a subcommand.
func embeddedCodexHookCommand(command, args string) (embedded, parsed bool) {
	if filepath.Base(command) != "codex" {
		return false, false
	}
	served := func(tail string) bool {
		words := strings.Fields(tail)
		if end := slices.Index(words, "--"); end >= 0 {
			words = words[:end]
		}
		return slices.Contains(words, "app-server")
	}
	for _, prefix := range []string{command, "codex"} {
		tail, found := strings.CutPrefix(args, prefix)
		if found && (tail == "" || strings.IndexFunc(tail, unicode.IsSpace) == 0) {
			return !served(tail), true
		}
	}
	executable, tail := splitPSField(args)
	if filepath.Base(executable) != "codex" {
		return false, false
	}
	return !served(tail), true
}

type CodexDigestHostKind uint8

const (
	CodexDigestHostUnsupported CodexDigestHostKind = iota
	CodexDigestHostIndependent
	CodexDigestHostShared
)

type CodexDigestHostEvidence struct {
	Kind CodexDigestHostKind
	PID  int
}

// CodexDigestWorkerHost retains attribution within one Stop worker.
type CodexDigestWorkerHost struct {
	evidence CodexDigestHostEvidence
	link     sys.ProcessStart
	read     bool
	linked   bool
}

// Observe reuses attributed hosts only while native process evidence agrees.
func (h *CodexDigestWorkerHost) Observe(ctx context.Context, observer Observer, caller int) (CodexDigestHostEvidence, error) {
	return h.observe(ctx, observer, func() (CodexDigestHostEvidence, error) {
		return observer.ObserveCodexDigestHost(ctx, caller)
	})
}

func (h *CodexDigestWorkerHost) observe(ctx context.Context, observer Observer,
	attribute func() (CodexDigestHostEvidence, error),
) (CodexDigestHostEvidence, error) {
	if h.read && h.evidence.PID == 0 {
		return h.evidence, nil
	}
	if h.linked {
		if ctx.Err() != nil {
			return CodexDigestHostEvidence{}, errCallerAncestry
		}
		current, ok := observer.nativeLink(ctx, h.evidence.PID)
		if !ok || !sameRun(h.link, current) {
			return CodexDigestHostEvidence{}, errCallerAncestry
		}
		return h.evidence, nil
	}
	evidence, err := attribute()
	if err != nil {
		return CodexDigestHostEvidence{}, err
	}
	h.evidence, h.read = evidence, true
	if evidence.PID != 0 {
		h.link, h.linked = observer.nativeLink(ctx, evidence.PID)
	}
	return evidence, nil
}

// ObserveCodexDigestHost classifies one bounded caller chain. The result
// names a host mode and candidate PID, with identity and liveness left to
// the caller's subsequent proofs.
func (o Observer) ObserveCodexDigestHost(ctx context.Context, caller int) (CodexDigestHostEvidence, error) {
	if !validPID(caller) {
		return CodexDigestHostEvidence{}, errCallerAncestry
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	table, err := o.ReadCallerProcessTable(ctx)
	if err != nil {
		return CodexDigestHostEvidence{}, err
	}
	chain, err := table.chain(caller, true, 0)
	if err != nil {
		return CodexDigestHostEvidence{}, err
	}
	var nearest CodexDigestHostEvidence
	for i, pid := range chain {
		row := table.rows[pid]
		if row.command != "codex" {
			continue
		}
		// Native CallerSnapshot::arguments (#7366): argv natively between two
		// agreeing link reads, never ps for a runner that reads it natively.
		args, err := o.processText(ctx, pid, psArgs, 16*1024)
		if err != nil {
			return CodexDigestHostEvidence{}, err
		}
		embedded, parsed := embeddedCodexHookCommand(row.rawCommand, strings.TrimSpace(args))
		if !parsed {
			return CodexDigestHostEvidence{}, errCallerAncestry
		}
		if !embedded {
			if i+1 < len(chain) && o.isRunner(ctx, chain[i+1], table.rows[chain[i+1]].rawCommand) {
				return CodexDigestHostEvidence{Kind: CodexDigestHostIndependent, PID: chain[i+1]}, nil
			}
			return CodexDigestHostEvidence{Kind: CodexDigestHostShared, PID: pid}, nil
		}
		if nearest.PID == 0 {
			nearest = CodexDigestHostEvidence{Kind: CodexDigestHostIndependent, PID: pid}
		}
	}
	return nearest, nil
}

// ErrSharedCodexDigestCallerUnobserved is the first app-server process
// observation's refusal after ancestry admits the recorded server PID.
var ErrSharedCodexDigestCallerUnobserved = errors.New("shared Codex Digest app-server is not observed live")

// ProveSharedCodexHook pins the ready server's exact live incarnation,
// command and position on the callback's own ancestry.
func (o Observer) ProveSharedCodexHook(ctx context.Context, caller int, server Incarnation) (bool, error) {
	return o.proveSharedCodexHook(ctx, caller, server, nil)
}

// ProveSharedCodexDigestHook names an unavailable first app-server sample.
func (o Observer) ProveSharedCodexDigestHook(ctx context.Context, caller int, server Incarnation) (bool, error) {
	return o.proveSharedCodexHook(ctx, caller, server, func(observation Observation, err error) error {
		if err != nil || observation.State != Alive {
			return ErrSharedCodexDigestCallerUnobserved
		}
		return nil
	})
}

func (o Observer) proveSharedCodexHook(ctx context.Context, caller int, server Incarnation,
	checkInitial func(Observation, error) error,
) (bool, error) {
	if caller == server.PID || !server.Valid() {
		return false, nil
	}
	chain, err := o.CallerAncestry(ctx, caller)
	if err != nil || !slices.Contains(chain, server.PID) {
		return false, err
	}
	return o.probeLaunchCommand(ctx, server, func(command, args string) bool {
		embedded, parsed := embeddedCodexHookCommand(command, args)
		return parsed && !embedded
	}, checkInitial)
}
