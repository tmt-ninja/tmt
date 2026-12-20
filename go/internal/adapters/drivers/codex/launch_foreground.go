package codex

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// envInterpreter is the shebang interpreter of the npm shim (native
// launch_process.rs INTERPRETER).
const envInterpreter = "/usr/bin/env"

// NpmForegroundRefusal is native launch_process.rs ProbeEvidence::refuse: the
// npm foreground cannot be proven, so the launch observation stops. Its text
// never contains raw process arguments.
type NpmForegroundRefusal struct {
	Step, Comm, Exe, Argv string
	Remaining             time.Duration
}

func (r *NpmForegroundRefusal) Error() string {
	return fmt.Sprintf("Codex npm foreground refused: step=%s, comm=%s, exe=%s, argv=%s, remaining_ms=%d",
		r.Step, r.Comm, r.Exe, r.Argv, max(r.Remaining, 0).Milliseconds())
}

type npmEvidence struct{ comm, exe, argv string }

func emptyNpmEvidence() npmEvidence { return npmEvidence{"unread", "unread", "unread"} }

func (e npmEvidence) refuse(ctx context.Context, step string) *NpmForegroundRefusal {
	refusal := &NpmForegroundRefusal{Step: step, Comm: e.comm, Exe: e.exe, Argv: e.argv}
	if deadline, ok := ctx.Deadline(); ok {
		refusal.Remaining = time.Until(deadline)
	}
	return refusal
}

func isNode(comm string) bool {
	switch filepath.Base(strings.TrimSpace(comm)) {
	case "node", "nodejs", "node-MainThread":
		return true
	}
	return false
}

// ProveForeground is native launch_process.rs observe_selected for one
// observation: the exact npm launcher must be Node running the selected
// script before its one named provider child is proven, and both must
// survive independent rechecks. While the shim's interpreter (env, or on
// Linux a process named after the shim) is still handing off to Node it
// returns no provider, so the caller observes again within its deadline.
// Evidence that can never become the selected launcher refuses with an
// *NpmForegroundRefusal (#7359).
func (shim *NpmLauncher) ProveForeground(ctx context.Context, observer runtime.Observer,
	identity core.Identity, binding core.Binding, probe core.EndpointProbe, owner, launcher core.ProcessIncarnation,
) (runtime.BoundProvider, error) {
	return shim.proveForeground(ctx, observer, identity, binding, probe, owner, launcher, sys.ProcessExecutable)
}

func (shim *NpmLauncher) proveForeground(ctx context.Context, observer runtime.Observer,
	identity core.Identity, binding core.Binding, probe core.EndpointProbe, owner, launcher core.ProcessIncarnation,
	executable func(int) string,
) (runtime.BoundProvider, error) {
	if shim == nil || ctx.Err() != nil || owner.PID > math.MaxInt32 || launcher.PID > math.MaxInt32 {
		return runtime.BoundProvider{}, ctx.Err()
	}
	expected := runtime.Incarnation{PID: int(launcher.PID), Start: launcher.StartIdentity}
	pinnedOwner := runtime.Incarnation{PID: int(owner.PID), Start: owner.StartIdentity}
	evidence := emptyNpmEvidence()
	if !shim.unchanged() {
		return runtime.BoundProvider{}, evidence.refuse(ctx, "package_changed")
	}
	sameLauncher := func() bool {
		live, err := observer.Observe(ctx, expected.PID)
		return err == nil && live.Match(expected) == runtime.Alive
	}
	comm, ok := observer.LaunchField(ctx, expected.PID, "comm=")
	if !ok {
		evidence.comm = "unavailable"
		return runtime.BoundProvider{}, evidence.refuse(ctx, "comm_read")
	}
	node := isNode(comm)
	if node {
		evidence.comm = "node"
	} else {
		switch {
		case filepath.Base(comm) == "env":
			evidence.comm = "env"
		case comm == filepath.Base(shim.selected):
			evidence.comm = "shim_basename"
		default:
			evidence.comm = "other"
			return runtime.BoundProvider{}, evidence.refuse(ctx, "comm_mismatch")
		}
		pending, step := shim.observeInterpreter(ctx, observer, expected, sameLauncher, executable, &evidence)
		switch {
		case step != "":
			return runtime.BoundProvider{}, evidence.refuse(ctx, step)
		case pending:
			return runtime.BoundProvider{}, nil
		}
		// comm saw the interpreter but the image or argv already saw Node.
		// Only fresh Node evidence may continue.
		if comm, ok := observer.LaunchField(ctx, expected.PID, "comm="); !ok || !isNode(comm) {
			return runtime.BoundProvider{}, evidence.refuse(ctx, "node_comm_recheck")
		}
		evidence.comm = "node_after_interpreter"
	}
	args, ok := observer.LaunchField(ctx, expected.PID, "args=")
	if !ok {
		evidence.argv = "unavailable"
		return runtime.BoundProvider{}, evidence.refuse(ctx, "node_argv_read")
	}
	if !shim.matchesArguments(args) {
		evidence.argv = "other"
		return runtime.BoundProvider{}, evidence.refuse(ctx, "node_argv_mismatch")
	}
	evidence.argv = "node_shim"
	if !sameLauncher() {
		return runtime.BoundProvider{}, ctx.Err()
	}
	result, err := observer.ProveCodexLauncherChild(ctx, identity, binding, probe, expected, pinnedOwner)
	if err != nil {
		return runtime.BoundProvider{}, evidence.refuse(ctx, "native_child_proof")
	}
	if result.Incarnation.PID == 0 {
		return runtime.BoundProvider{}, nil
	}
	if args, ok := observer.LaunchField(ctx, expected.PID, "args="); !ok || !shim.matchesArguments(args) || !sameLauncher() {
		evidence.argv = "unconfirmed"
		return runtime.BoundProvider{}, evidence.refuse(ctx, "node_argv_recheck")
	}
	if !shim.unchanged() {
		return runtime.BoundProvider{}, evidence.refuse(ctx, "package_changed")
	}
	if ctx.Err() != nil {
		return runtime.BoundProvider{}, evidence.refuse(ctx, "deadline")
	}
	return result, nil
}

// observeInterpreter is native launch_process.rs observe_interpreter: the
// owned launcher, still the same incarnation, runs /usr/bin/env with argv
// "/usr/bin/env node <selected script>" (pending) or already Node's own argv
// (recheck Node). Anything else is a refusal step.
func (shim *NpmLauncher) observeInterpreter(ctx context.Context, observer runtime.Observer, launcher runtime.Incarnation,
	sameLauncher func() bool, executable func(int) string, evidence *npmEvidence,
) (pending bool, step string) {
	if !sameLauncher() {
		return false, "interpreter_incarnation"
	}
	path := executable(launcher.PID)
	if path == "" {
		evidence.exe = "unavailable"
		return false, "interpreter_executable"
	}
	actual, actualErr := filepath.EvalSymlinks(path)
	interpreter, interpreterErr := filepath.EvalSymlinks(envInterpreter)
	if actualErr != nil || interpreterErr != nil {
		evidence.exe = "other"
		return false, "interpreter_executable"
	}
	// exec preserves the PID and start time. It can replace env between
	// the comm and executable reads, just as it can before the argv read.
	switch {
	case actual == interpreter:
		evidence.exe = "env"
	case filepath.Base(actual) == "node" || filepath.Base(actual) == "nodejs":
		evidence.exe = "node"
	default:
		evidence.exe = "other"
		return false, "interpreter_executable"
	}
	args, ok := observer.LaunchField(ctx, launcher.PID, "args=")
	if !ok {
		evidence.argv = "unavailable"
		return false, "interpreter_argv_read"
	}
	words := strings.Fields(args)
	switch {
	case actual == interpreter && len(words) >= 3 && words[0] == envInterpreter && words[1] == "node" && shim.isScript(words[2]):
		evidence.argv = "env_shim"
		pending = true
	case shim.matchesArguments(args):
		evidence.argv = "node_shim"
	default:
		evidence.argv = "other"
		return false, "interpreter_argv_mismatch"
	}
	if !shim.unchanged() {
		return false, "interpreter_package_changed"
	}
	if !sameLauncher() {
		return false, "interpreter_incarnation"
	}
	if ctx.Err() != nil {
		return false, "deadline"
	}
	return pending, ""
}
