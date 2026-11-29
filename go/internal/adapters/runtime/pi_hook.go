//go:build darwin || linux

package runtime

import (
	"context"
	"math"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// ProvePiHook observes the callback's exact, independent Pi ancestor in its
// verified pane. It never uses an inherited provider session marker.
func (o Observer) ProvePiHook(ctx context.Context, identity core.Identity, binding core.Binding,
	probe core.EndpointProbe, caller int,
) (Incarnation, error) {
	if !validPID(caller) || binding.PanePID == 0 || binding.PanePID > math.MaxInt32 {
		return Incarnation{}, nil
	}
	evidence, pane := core.EvaluateBinding(identity, &binding, probe)
	if evidence != core.BindingActive || pane == nil || pane.Incarnation == nil ||
		binding.PaneIncarnation == nil || *pane.Incarnation != *binding.PaneIncarnation {
		return Incarnation{}, nil
	}
	readMain := func() (int, error) {
		got, err := o.queryPS(ctx, ancestryLimit, "-A", "-o", "pid=,ppid=,comm=")
		if err != nil || got.ExitCode != 0 {
			return 0, err
		}
		rows := parseProcessRows(got.Stdout, false)
		return piHookPID(rows, caller, int(binding.PanePID)), nil
	}
	main, err := readMain()
	if err != nil || main == 0 {
		return Incarnation{}, err
	}
	live, err := o.Observe(ctx, main)
	if err != nil || live.State != Alive {
		return Incarnation{}, err
	}
	ok, err := o.ProbeLaunchCommand(ctx, live.Incarnation, independentPiCommand)
	if err != nil || !ok {
		return Incarnation{}, err
	}
	confirmed, err := readMain()
	if err != nil || confirmed != main {
		return Incarnation{}, err
	}
	last, err := o.Observe(ctx, main)
	if err != nil || last.Match(live.Incarnation) != Alive {
		return Incarnation{}, err
	}
	return last.Incarnation, nil
}

func piHookPID(rows map[int]processRow, caller, pane int) int {
	main := findMain(rows, caller, pane, "pi")
	if main == 0 || main == caller {
		return 0
	}
	// findMain has already proved a bounded and complete chain to the pane.
	for pid := caller; ; pid = rows[pid].parent {
		if rows[pid].command == "pi-rpc" {
			return 0
		}
		if pid == pane {
			return main
		}
	}
}

// Native drivers/pi/caller.rs::command_tail and is_rpc_tail use a separately
// observed process name and stop classifying options at the first delimiter.
func independentPiCommand(command, args string) bool {
	if filepath.Base(command) != "pi" {
		return false
	}
	tail, ok := piCommandTail(command, args)
	if !ok {
		return false
	}
	modeNext := false
	for word := range strings.FieldsSeq(tail) {
		if word == "--" {
			break
		}
		if modeNext {
			if word == "rpc" {
				return false
			}
			modeNext = false
			continue
		}
		if word == "--mode=rpc" {
			return false
		}
		modeNext = word == "--mode"
	}
	return true
}

func piCommandTail(command, args string) (string, bool) {
	for _, prefix := range []string{command, "pi"} {
		tail, ok := strings.CutPrefix(args, prefix)
		if ok && (tail == "" || strings.IndexFunc(tail, unicode.IsSpace) == 0) {
			return tail, true
		}
	}
	executable, tail := splitPSField(args)
	return tail, filepath.Base(executable) == "pi"
}
