package tmuxtest

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

// PaneReport is a shell command that writes what a pane hands to its programs
// to path. It starts no program of its own, so it is safe in an unguarded pane.
func PaneReport(path string) string {
	quoted := "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
	return `printf '%s\n%s\n%s\n%s\n' "$` + invoke.TmuxGuardEnv + `" "$TMUX_TMPDIR" "$TMUX" "$TMUX_PANE" > ` +
		quoted + ".new && mv " + quoted + ".new " + quoted
}

// CheckPane reads a PaneReport from the first pane of a terminal host that a
// test started, before any member opens in one. Without the guard in there, TMT
// looks for its caller on the person's default tmux server, by process
// ancestry, and binds the pane that the test was started from (#8844).
// socket is the private tmux server of the pane, or empty for another host.
func CheckPane(path, socket string) error {
	report, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	lines := strings.Split(string(report), "\n")
	marker := os.Getenv(invoke.TmuxGuardEnv)
	switch {
	case marker == "":
		return errors.New("the test process has no tmux guard")
	case len(lines) != 5:
		return fmt.Errorf("unexpected pane report %q", report)
	case lines[0] != marker:
		return errors.New("the pane lost the tmux guard of the test process")
	}
	if host, err := invoke.IsTmuxTestHostSocket(marker, filepath.Join(lines[1], "tmux-"+strconv.Itoa(os.Getuid()), "default")); lines[1] == "" || host || err != nil {
		return fmt.Errorf("the pane selects the host's tmux directory (TMUX_TMPDIR %q, %v)", lines[1], err)
	}
	if socket == "" {
		if lines[2] != "" || lines[3] != "" {
			return fmt.Errorf("the pane inherited TMUX %q and TMUX_PANE %q", lines[2], lines[3])
		}
		return nil
	}
	if named, _, _ := strings.Cut(lines[2], ","); !sameFile(named, socket) || lines[3] == "" {
		return fmt.Errorf("the pane names tmux server %q, not the private %q", named, socket)
	}
	return nil
}
