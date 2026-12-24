package tmux

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// viewPrefix names the sessions that View opens. A view is a second window list
// over the panes of a real session, so no scan of sessions or panes reports it.
const viewPrefix = flavor.Binary + "-view-"

func isView(session string) bool { return strings.HasPrefix(session, viewPrefix) }

var (
	// ErrViewOtherPane: another pane of the window is its active one. tmux keeps
	// one active pane for everybody, so showing this one would change theirs.
	ErrViewOtherPane = errors.New("the pane is not the active one of its window")
	// ErrViewOldTmux: before 3.2 a client cannot leave the size to the others.
	ErrViewOldTmux = errors.New("tmux is older than 3.2")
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
func (c Client) View(ctx context.Context, pane ports.PaneRef, activate bool, in, out, diagnostics *os.File) error {
	if !validPane(pane.PaneID) {
		return errAttachTarget
	}
	text, err := c.run(ctx, pane.Server, 4096, nil, "display-message", "-p", "-t", pane.PaneID,
		"#{session_id} #{window_id} #{pane_active} #{version}")
	if err != nil {
		return err
	}
	row := strings.Fields(text)
	if len(row) != 4 || !workspaceTopologyID(row[0], '$') || !workspaceTopologyID(row[1], '@') || !workspaceTopologyFlag(row[2]) {
		return errAttachTarget
	}
	if tooOldForView(row[3]) {
		return ErrViewOldTmux
	}
	if row[2] != "1" && !activate {
		return ErrViewOtherPane
	}
	name := viewPrefix + strings.ToLower(rand.Text())
	target := "=" + name + ":"
	words := []string{
		"new-session", "-t", row[0], "-s", name, "-f", "ignore-size", ";",
		"set-option", "-t", target, "destroy-unattached", "on", ";",
		"set-option", "-t", target, "detach-on-destroy", "on", ";",
		"set-option", "-t", target, "status", "off", ";",
		"select-window", "-t", target + row[1],
	}
	if row[2] != "1" {
		words = append(words, ";", "select-pane", "-Z", "-t", pane.PaneID)
	}
	return c.interactive(ctx, pane, in, out, diagnostics, words...)
}

var tmuxVersion = regexp.MustCompile(`^(?:next-)?(\d+)\.(\d+)`)

// tooOldForView is false for a version that names no number, as a development
// build does: tmux itself then refuses what it does not know.
func tooOldForView(version string) bool {
	number := tmuxVersion.FindStringSubmatch(version)
	if number == nil {
		return false
	}
	major, _ := strconv.Atoi(number[1])
	minor, _ := strconv.Atoi(number[2])
	return major < 3 || major == 3 && minor < 2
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
