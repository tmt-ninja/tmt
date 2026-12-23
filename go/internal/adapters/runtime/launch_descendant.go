//go:build darwin || linux

package runtime

import (
	"context"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// ProbeLaunchCommand observes only the pinned launcher. The matcher consumes
// bounded process arguments immediately without sending them to output.
func (o Observer) ProbeLaunchCommand(ctx context.Context, launch Incarnation, match func(command, args string) bool) (bool, error) {
	return o.probeLaunchCommand(ctx, launch, match, nil)
}

func (o Observer) probeLaunchCommand(ctx context.Context, launch Incarnation, match func(command, args string) bool,
	checkInitial func(Observation, error) error,
) (bool, error) {
	if !launch.Valid() {
		return false, nil
	}
	live, err := o.Observe(ctx, launch.PID)
	if checkInitial != nil {
		if refusal := checkInitial(live, err); refusal != nil {
			return false, refusal
		}
	}
	if err != nil || live.Match(launch) != Alive {
		return false, err
	}
	// Darwin ps truncates comm to its column width when args follows it.
	// A separate final column preserves the path without trusting argv[0]
	// as the process name. Native launch_process (#7368): both are read
	// natively through processText when the runner can; a refused native read
	// is no match, never a ps read.
	readField := func(field psField, limit int) (string, error) {
		value, err := o.processTextWith(ctx, launch.PID, field, limit,
			[]string{"-p", strconv.Itoa(launch.PID), "-o", string(field)})
		if errors.Is(err, errCallerAncestry) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		// One process was asked for, so a line break in args is part of an
		// argument, such as a handoff prompt. A name has none.
		value = strings.TrimSpace(value)
		if field == psComm && strings.ContainsRune(value, '\n') {
			return "", nil
		}
		return value, nil
	}
	command, err := readField(psComm, 16*1024)
	if err != nil || command == "" {
		return false, err
	}
	args, err := readField(psArgs, 32*1024)
	if err != nil || args == "" {
		return false, err
	}
	if !match(command, args) {
		return false, nil
	}
	live, err = o.Observe(ctx, launch.PID)
	return err == nil && live.Match(launch) == Alive, err
}

// ProveCodexLauncherChild accepts only a unique immediate provider under the
// pinned launcher and owner. Drivers authenticate their own launcher before
// using this proof. Process control remains attached to the original child.
func (o Observer) ProveCodexLauncherChild(ctx context.Context, identity core.Identity, binding core.Binding,
	probe core.EndpointProbe, launcher, owner Incarnation,
) (BoundProvider, error) {
	if !launcher.Valid() || !owner.Valid() || binding.PanePID == 0 || binding.PanePID > math.MaxInt32 ||
		(binding.Session.RuntimeState != "unknown" && binding.Session.RuntimeState != "ended") {
		return BoundProvider{}, nil
	}
	owned, pane := core.EvaluateBinding(identity, &binding, probe)
	if owned != core.BindingActive || binding.PaneIncarnation == nil || pane.Incarnation == nil ||
		*pane.Incarnation != *binding.PaneIncarnation {
		return BoundProvider{}, nil
	}
	selectChain := func() ([]int, error) {
		ps, err := o.queryPS(ctx, ancestryLimit, "-A", "-o", "pid=,ppid=,pgid=,tpgid=,comm=")
		if err != nil || ps.ExitCode != 0 {
			return nil, err
		}
		rows := parseProcessRows(ps.Stdout, true)
		panePID := int(binding.PanePID)
		child := uniqueForegroundChild(rows, launcher.PID, owner.PID, panePID, "codex")
		// uniqueForegroundChild has already verified the bounded complete
		// path from this child to the exact pane.
		var path []int
		for pid := child; pid != 0; pid = rows[pid].parent {
			path = append(path, pid)
			if pid == panePID {
				break
			}
		}
		return path, nil
	}
	path, err := selectChain()
	if err != nil || !slices.Contains(path, launcher.PID) || !slices.Contains(path, owner.PID) {
		return BoundProvider{}, err
	}
	paneProcess := Incarnation{PID: int(binding.PanePID), Start: *binding.PaneIncarnation}
	expected := []Incarnation{launcher, owner, paneProcess}
	pinned := make([]Incarnation, 0, len(path))
	for _, pid := range path {
		live, err := o.Observe(ctx, pid)
		if err != nil || live.State != Alive || !live.Incarnation.Valid() {
			return BoundProvider{}, err
		}
		for _, prior := range expected {
			if prior.PID == pid && live.Match(prior) != Alive {
				return BoundProvider{}, nil
			}
		}
		pinned = append(pinned, live.Incarnation)
	}
	if verified, err := selectChain(); err != nil || !slices.Equal(verified, path) {
		return BoundProvider{}, err
	}
	for _, before := range pinned {
		current, err := o.Observe(ctx, before.PID)
		if err != nil || current.Match(before) != Alive {
			return BoundProvider{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return BoundProvider{}, err
	}
	return BoundProvider{Name: "codex", Incarnation: pinned[0]}, nil
}

func uniqueForegroundChild(rows map[int]processRow, launcher, owner, pane int, driver string) int {
	if rows[launcher].parent != owner || rows[owner].command == "" {
		return 0
	}
	var candidate int
	for pid, row := range rows {
		// An ambiguous or incomplete table could hide a second child.
		if row.command == "" {
			return 0
		}
		if row.parent != launcher || row.command != driver {
			continue
		}
		if candidate != 0 {
			return 0
		}
		candidate = pid
	}
	if candidate == 0 || foregroundProvider(rows, candidate, pane) != driver {
		return 0
	}
	return candidate
}

// LaunchField reads one ps field of the exact launch process: comm= (16 KiB)
// or args= (32 KiB). A failed, non-UTF-8 or empty read, or a name with a line
// break, is no value. Arguments keep theirs: a prompt may span lines.
func (o Observer) LaunchField(ctx context.Context, pid int, field string) (string, bool) {
	limit := 16 * 1024
	if field == "args=" {
		limit = 32 * 1024
	}
	got, err := o.queryPS(ctx, limit, "-p", strconv.Itoa(pid), "-o", field)
	if err != nil || got.ExitCode != 0 || !utf8.Valid(got.Stdout) {
		return "", false
	}
	value := strings.TrimSpace(string(got.Stdout))
	if value == "" || field != "args=" && strings.ContainsRune(value, '\n') {
		return "", false
	}
	return value, true
}
