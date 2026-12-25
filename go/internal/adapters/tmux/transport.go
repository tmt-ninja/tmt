package tmux

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/adapters/delivery"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const sendMaxBytes = 64 * 1024

// Deliver sends a bracketed paste and then the submit plan. Once paste starts,
// every failure is uncertain, including a canceled pause before a submit key.
// ErrPaneInMode or runtime.ErrShellInFront with DeliveryNotStarted: nothing was
// typed, and it can be tried again once the person has left the mode, or an agent
// runs there.
func (c Client) Deliver(ctx context.Context, pane ports.PaneRef, in ports.DeliveryInput) (ports.DeliveryOutcome, error) {
	if err := ctx.Err(); err != nil {
		return ports.DeliveryNotStarted, err
	}
	if !validSocket(pane.Server) || !validPane(pane.PaneID) || strings.ContainsRune(in.Text, 0) {
		return ports.DeliveryNotStarted, errors.New("invalid tmux pane or delivery text")
	}
	if in.BeforeSubmit < 0 {
		return ports.DeliveryNotStarted, errors.New("invalid tmux submit delay")
	}
	if in.Submit == nil {
		in.Submit = []ports.KeyStep{{Key: "Enter"}}
	}
	for _, step := range in.Submit {
		if (step.Key == "") == (step.Literal == "") || step.Pause < 0 ||
			strings.ContainsAny(step.Key, ";\t\r\n\x00") ||
			strings.IndexFunc(step.Literal, unicode.IsControl) >= 0 {
			return ports.DeliveryNotStarted, errors.New("invalid tmux submit step")
		}
	}

	typist, err := c.typist(ctx, pane, in.AsWritten)
	if err != nil {
		return ports.DeliveryNotStarted, delivery.AtStage(delivery.StagePrepare, err)
	}
	text := delivery.PaneInputText(in.Text)
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	var nonce [16]byte
	rand.Read(nonce[:])
	buffer := flavor.Binary + "-" + hex.EncodeToString(nonce[:])
	cleanup := func() {
		// The buffer is ours, and removing it cannot deliver any pane input.
		_, _ = c.run(context.WithoutCancel(ctx), pane.Server, sendMaxBytes, nil, "delete-buffer", "-b", buffer)
	}
	// Native tmux/transport.rs send_with_wait: set-buffer stages the payload;
	// only its failure falls back, to one literal send-keys, since no pane
	// input was attempted yet.
	if _, err := c.run(ctx, pane.Server, sendMaxBytes, nil, "set-buffer", "-b", buffer, "--", text); err != nil {
		_, cleanupErr := c.run(context.WithoutCancel(ctx), pane.Server, sendMaxBytes, nil, "delete-buffer", "-b", buffer)
		if errors.Is(err, process.ErrChildCleanupUnconfirmed) || errors.Is(cleanupErr, process.ErrChildCleanupUnconfirmed) {
			return ports.DeliveryNotStarted, &delivery.StageError{Stage: delivery.StagePrepare, Err: err, Cleanup: cleanupErr}
		}
		// Go stops on caller cancellation before attempting literal input
		// here, or paste below. Neither stop is a transport-stage failure.
		if err := ctx.Err(); err != nil {
			return ports.DeliveryNotStarted, err
		}
		if err := typist.typeInto(ctx, "send-keys", "-l", "-t", pane.PaneID, "--", text); NotTyped(err) {
			return ports.DeliveryNotStarted, err
		} else if err != nil {
			return ports.DeliveryUncertain, delivery.AtStage(delivery.StageLiteral, err)
		}
	} else {
		if err := ctx.Err(); err != nil {
			cleanup()
			return ports.DeliveryNotStarted, err
		}
		if err := typist.typeInto(ctx, "paste-buffer", "-b", buffer, "-d", "-t", pane.PaneID, "-p"); err != nil {
			cleanup()
			if NotTyped(err) {
				return ports.DeliveryNotStarted, err
			}
			return ports.DeliveryUncertain, delivery.AtStage(delivery.StagePaste, err)
		}
	}
	// Native tmux/transport.rs: a literal step fails in Literal, a key or a
	// pause before it in Submit.
	if len(in.Submit) > 0 && in.BeforeSubmit > 0 {
		if err := waitForSubmit(ctx, in.BeforeSubmit); err != nil {
			return ports.DeliveryUncertain, delivery.AtStage(delivery.StageSubmit, err)
		}
	}
	for _, step := range in.Submit {
		args := []string{"send-keys", "-t", pane.PaneID}
		if step.Key == "Enter" {
			args = append(args, "Enter")
		} else if step.Key != "" {
			args = append(args, "--", step.Key)
		} else {
			args = append(args, "-l", "--", delivery.PaneInputText(step.Literal))
		}
		if err := typist.typeInto(ctx, args...); err != nil {
			stage := delivery.StageSubmit
			if step.Literal != "" {
				stage = delivery.StageLiteral
			}
			return ports.DeliveryUncertain, delivery.AtStage(stage, err)
		}
		if step.Pause > 0 {
			if err := waitForSubmit(ctx, step.Pause); err != nil {
				return ports.DeliveryUncertain, delivery.AtStage(delivery.StageSubmit, err)
			}
		}
	}
	return ports.DeliveryDelivered, nil
}

func waitForSubmit(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return ctx.Err()
	}
}

// LaunchTemplateScript is the native tmux template executed by callers of
// host templates. The opened option is intent evidence; guarded close still
// requires the separate process-bound launch record.
const LaunchTemplateScript = launchPrefix + `$1` + launchWindow + `$1` + launchSuffix

const launchPrefix = `[ -n "$1" ] && [ -n "$2" ] || { echo 'tmt-launch: a session and a command are required' >&2; exit 2; }; ` +
	`w='trap : INT TERM; sh -c "$1"; trap - INT TERM; s="${SHELL:-/bin/sh}"; [ -x "$s" ] || s=/bin/sh; exec "$s" -l'; ` +
	`if tmux has-session -t "=`
const launchWindow = `" 2>/dev/null; then p=$(tmux new-window -d -P -F '#{pane_id}' -t "=$1:" -- sh -c "$w" tmt-pane "$2"); ` +
	`else p=$(tmux new-session -d -P -F '#{pane_id}' -s "`
const launchSuffix = `" -- sh -c "$w" tmt-pane "$2"); fi ` +
	`&& tmux set-option -p -t "$p" ` + openedOption + ` 1 && printf '%s\n' "$p"`

// SessionLaunch uses the published launch template on an existing server
// only. Pin every command, including new-session, even if the server exits
// between discovery and opening. The window name remains a separate word.
func SessionLaunch(socket, name string) []string {
	const pinned = `socket=$3; tmux() { command tmux -N -S "$socket" "$@"; }; `
	// Only the arguments that end with the session need tmux escaping.
	const escaped = `s=$1; case "$s" in *';') s="${s%;}\\;";; esac; `
	const script = pinned + escaped + launchPrefix + `$s` + launchWindow + `$s` + launchSuffix
	return []string{"sh", "-c", script + ` && tmux rename-window -t "$p" -- "${4#name=}"`,
		"tmt-launch", "{session}", "{command}", socket, "name=" + tmuxArg(name)}
}

// Launch opens a detached window in the exact session on the selected
// socket, or creates that session with the command as its first window.
func (c Client) Launch(ctx context.Context, spec ports.LaunchSpec) (ports.PaneRef, error) {
	id, err := c.launchWindow(ctx, spec, "#{pane_id}")
	if err != nil {
		return ports.PaneRef{}, err
	}
	if !validPane(id) {
		return ports.PaneRef{}, errors.New("tmux launch returned an invalid pane ID")
	}
	return ports.PaneRef{Server: spec.Server, PaneID: id}, nil
}

func (c Client) launchWindow(ctx context.Context, spec ports.LaunchSpec, format string) (string, error) {
	if spec.Session == "" || strings.ContainsAny(spec.Session, ":.\x00") ||
		strings.IndexFunc(spec.Session, unicode.IsControl) >= 0 {
		return "", errors.New("invalid tmux session name")
	}
	if !filepath.IsAbs(spec.Command.Path) || len(spec.Command.Stdin) != 0 {
		return "", errors.New("launch requires an absolute executable and no redirected input")
	}
	dir := spec.Dir
	if dir == "" {
		dir = spec.Command.Dir
	}
	if dir != "" && (!filepath.IsAbs(dir) || strings.ContainsAny(dir, "#\x00") || strings.HasSuffix(dir, ";")) {
		return "", errors.New("invalid tmux launch directory")
	}
	if strings.ContainsAny(spec.Window, "#\x00") || strings.HasSuffix(spec.Window, ";") ||
		strings.IndexFunc(spec.Window, unicode.IsControl) >= 0 {
		return "", errors.New("invalid tmux launch window")
	}

	// Give tmux the environment overlay separately so it keeps the pane's
	// TMUX/TMUX_PANE values and never records the overlay in pane_start_command.
	var args []string
	for _, entry := range spec.Command.Env {
		name, _, ok := strings.Cut(entry, "=")
		if !ok || name == "" || strings.HasPrefix(name, "-") || strings.ContainsRune(entry, 0) {
			return "", errors.New("invalid child environment entry")
		}
		if name != "TMUX" && name != "TMUX_PANE" {
			args = append(args, "-e", tmuxArg(entry))
		}
	}

	// A single command is passed to the session shell. Quote each word so
	// whitespace and metacharacters are preserved in the original argv.
	argv := append([]string{spec.Command.Path}, spec.Command.Args...)
	for i, arg := range argv {
		if strings.ContainsRune(arg, 0) {
			return "", errors.New("launch arguments cannot contain NUL")
		}
		argv[i] = "'" + strings.ReplaceAll(arg, "'", "'\\''") + "'"
	}
	if spec.Window != "" {
		args = append(args, "-n", spec.Window)
	}
	if dir != "" {
		args = append(args, "-c", dir)
	}
	args = append(args, "--", "exec "+strings.Join(argv, " "))
	_, err := c.run(ctx, spec.Server, 1024, nil, "has-session", "-t", tmuxArg("="+spec.Session))
	launch := []string{"new-window", "-d", "-P", "-F", format, "-t", "=" + spec.Session + ":"}
	if err != nil {
		var exited *commandExit
		if !errors.As(err, &exited) || exited.status <= 0 {
			return "", fmt.Errorf("check session %q: %w", spec.Session, err)
		}
		launch = []string{"new-session", "-d", "-P", "-F", format, "-s", tmuxArg(spec.Session)}
	}
	output, err := c.run(ctx, spec.Server, 1024, nil, append(launch, args...)...)
	if err != nil {
		return "", fmt.Errorf("launch in %q: %w", spec.Session, err)
	}
	return strings.TrimSuffix(output, "\n"), nil
}

// A trailing semicolon otherwise starts a new tmux command, even after --.
func tmuxArg(s string) string {
	if text, found := strings.CutSuffix(s, ";"); found {
		return text + `\;`
	}
	return s
}

var _ ports.Host = Client{}
