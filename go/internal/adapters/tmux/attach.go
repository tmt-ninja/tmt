package tmux

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

var (
	// ErrViewOtherPane: another pane of the window is its active one. tmux keeps
	// one active pane for everybody, so showing this one would change theirs.
	ErrViewOtherPane = errors.New("the pane is not the active one of its window")
	// ErrViewOldTmux: 3.6 is the oldest tmux whose view is tested. Before 3.2 a
	// client cannot leave the size to the others.
	ErrViewOldTmux = errors.New("tmux is older than 3.6")
)

// Attach goes to a pane in this terminal as an ordinary client of its session,
// until the person detaches or the session ends. The caller has verified the
// pane. Ending the client never ends what runs in the pane.
func (c Client) Attach(ctx context.Context, pane ports.PaneRef, in, out, diagnostics *os.File) error {
	return c.interactive(ctx, pane, in, out, diagnostics, "attach-session", "-t", pane.PaneID)
}

// View shows a pane in this terminal and changes nothing that another client
// sees: the view has a session of its own with its own current window, does not
// take part in the window's size, and ends with its client, however that ends.
// Only with activate, which a person agreed to, does the pane become the active
// one of its window; without it such a pane is ErrViewOtherPane.
func (c Client) View(ctx context.Context, pane ports.PaneRef, activate bool, in, out, diagnostics *os.File) (err error) {
	if !validPane(pane.PaneID) {
		return errAttachTarget
	}
	c.endLeftViews(ctx, pane.Server)
	text, err := c.run(ctx, pane.Server, 64<<10, nil, "list-panes", "-a", "-f", "#{==:#{pane_id},"+pane.PaneID+"}",
		"-F", fields("session_id", "window_id", "pane_active", "version", "session_name", viewOfOption, workspaceRestoredOption))
	if err != nil {
		return err
	}
	// Another view of the pane may end at any moment, so its own session leads.
	var row []string
	for line := range strings.Lines(text) {
		if found, ok := decodeRow(strings.TrimSuffix(line, "\n"), 7); ok && (row == nil || isView(row[4])) {
			row = found
		}
	}
	if len(row) != 7 || !workspaceTopologyID(row[0], '$') || !workspaceTopologyID(row[1], '@') || !workspaceTopologyFlag(row[2]) {
		return errAttachTarget
	}
	if olderThan(row[3], 3, 6) {
		return ErrViewOldTmux
	}
	if row[2] != "1" && !activate {
		return ErrViewOtherPane
	}
	// A closed terminal ends this process too, but not before its session.
	ctx, release := signal.NotifyContext(ctx, sys.HangupSignal, sys.TerminationSignal)
	defer release()
	name := viewPrefix + strings.ToLower(rand.Text())
	defer func() {
		if kept := c.endView(ctx, pane.Server, name); kept != "" {
			err = &ViewKept{Session: kept}
		}
	}()
	target := "=" + name + ":"
	words := []string{
		"new-session", "-t", row[0], "-s", name, "-f", "ignore-size", ";",
		"set-option", "-t", target, "detach-on-destroy", "on", ";",
		"set-option", "-t", target, "status", "off", ";",
		"select-window", "-t", target + row[1],
	}
	// What the view has to know when it is the last session of these windows.
	of := row[4]
	if isView(of) {
		of = row[5]
	}
	for _, option := range [][2]string{{viewOfOption, of}, {workspaceRestoredOption, row[6]}} {
		if option[1] != "" {
			words = append(words, ";", "set-option", "-t", target, option[0], tmuxArg(option[1]))
		}
	}
	// Before 3.8 this option can end the whole tmux server: any other client that
	// leaves while this one does destroys the session under it (tmux #5497).
	if endsUnattachedSafely(row[3]) {
		words = append(words, ";", "set-option", "-t", target, "destroy-unattached", "keep-last")
	}
	if row[2] != "1" {
		words = append(words, ";", "select-pane", "-Z", "-t", pane.PaneID)
	}
	return c.interactive(ctx, pane, in, out, diagnostics, words...)
}

var tmuxVersion = regexp.MustCompile(`^(?:next-)?(\d+)\.(\d+)`)

// olderThan is false for a version that names no number, as a development build
// does: tmux itself then refuses what it does not know.
func olderThan(version string, wantMajor, wantMinor int) bool {
	number := tmuxVersion.FindStringSubmatch(version)
	if number == nil {
		return false
	}
	major, _ := strconv.Atoi(number[1])
	minor, _ := strconv.Atoi(number[2])
	return major < wantMajor || major == wantMajor && minor < wantMinor
}

// endsUnattachedSafely is true only for a release that is known to have the
// repair; TMT ends the session itself in any case.
func endsUnattachedSafely(version string) bool {
	return version != "" && version[0] >= '0' && version[0] <= '9' && !olderThan(version, 3, 8)
}

var errAttachTarget = errors.New("invalid tmux attach target")

func (c Client) interactive(ctx context.Context, pane ports.PaneRef, in, out, diagnostics *os.File, words ...string) error {
	if !validSocket(pane.Server) || !validPane(pane.PaneID) || !filepath.IsAbs(c.Path) {
		return errAttachTarget
	}
	args := append([]string{"-u", "-S", pane.Server}, words...)
	env := clientEnvironment()
	if err := invoke.CheckTmuxTestSocket(args, env); err != nil {
		return err
	}
	command := exec.CommandContext(ctx, c.Path, args...)
	command.Env, command.Stdin, command.Stdout, command.Stderr = env, in, out, diagnostics
	if err := command.Run(); err != nil {
		return fmt.Errorf("tmux %s: %w", words[0], err)
	}
	return nil
}
