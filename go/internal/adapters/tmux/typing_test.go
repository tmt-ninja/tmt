package tmux

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// typedArgs is the command that types into the pane, out of the check that
// typeInto puts around it. Any other command is answered as it is.
func typedArgs(t *testing.T, args []string) []string {
	t.Helper()
	if args[3] != "if-shell" {
		return slices.Clone(args)
	}
	if len(args) != 10 || args[4] != "-F" || args[5] != "-t" || args[7] != "#{pane_in_mode}" ||
		args[8] != "display-message -p -t "+args[6]+" "+paneInMode {
		t.Fatalf("the pane is not checked before input: %q", args)
	}
	command := slices.Clone(args[:3])
	for word := range strings.SplitSeq(strings.TrimSuffix(strings.TrimPrefix(args[9], "'"), "'"), "' '") {
		command = append(command, strings.NewReplacer(`'"\n"'`, "\n", `'\''`, "'").Replace(word))
	}
	return command
}

func TestNothingIsTypedIntoAPaneInAMode(t *testing.T) {
	server := tmuxtest.Start(t)
	path, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	screen := filepath.Join(t.TempDir(), "typed")
	id := strings.TrimSpace(server.Run("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "=t:", "cat > '"+screen+"'"))
	pane := ports.PaneRef{Server: server.Socket, PaneID: id}
	typed := func() string {
		raw, err := os.ReadFile(screen)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return string(raw)
	}
	var fail string
	var before func(op string)
	client := Client{Path: path, Process: runFunc(func(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		op := typedArgs(t, spec.Args)[3]
		if op == fail {
			return ports.Bounded{}, errors.New("unavailable")
		}
		if before != nil {
			before(op)
		}
		return process.Runner{}.Run(ctx, spec)
	})}
	mode := func(on bool) {
		if on {
			server.Run("copy-mode", "-t", id)
		} else {
			server.Run("send-keys", "-t", id, "-X", "cancel")
		}
	}
	inMode := func() bool {
		return strings.TrimSpace(server.Run("display-message", "-p", "-t", id, "#{pane_in_mode}")) == "1"
	}

	mode(true)
	for _, fail = range []string{"", "set-buffer"} {
		outcome, err := client.Deliver(t.Context(), pane, ports.DeliveryInput{Text: "never"})
		if outcome != ports.DeliveryNotStarted || !errors.Is(err, ErrPaneInMode) || !inMode() || server.Run("list-buffers") != "" {
			t.Fatalf("scrolled, without %q: %v, %v, in mode %v", fail, outcome, err, inMode())
		}
	}
	fail = ""
	keys := []ports.KeyStep{{Literal: "never"}, {Key: "Enter"}}
	if err := client.SendFormKeys(t.Context(), pane, keys); !errors.Is(err, ErrPaneInMode) || !inMode() {
		t.Fatalf("form keys: %v, in mode %v", err, inMode())
	}
	mode(false)

	// The mode begins between the text and Enter: the text is there, so the
	// outcome is open and no key goes to the mode.
	entered := false
	before = func(op string) {
		if op == "send-keys" && !entered {
			entered = true
			mode(true)
		}
	}
	outcome, err := client.Deliver(t.Context(), pane, ports.DeliveryInput{Text: "half"})
	if outcome != ports.DeliveryUncertain || !errors.Is(err, ErrPaneInMode) || !inMode() {
		t.Fatalf("mode before Enter: %v, %v, in mode %v", outcome, err, inMode())
	}
	before = nil
	mode(false)
	entered = false
	sent := 0
	before = func(op string) {
		if op == "send-keys" {
			if sent++; sent == 2 {
				mode(true)
			}
		}
	}
	keys[0].Literal = "part"
	if err := client.SendFormKeys(t.Context(), pane, keys); err == nil || errors.Is(err, ErrPaneInMode) {
		t.Fatalf("a part of the keys was typed: %v", err)
	}
	before = nil
	mode(false)

	// Every byte arrives as it is, by both ways to type.
	text := "it's; #{pane_id} $HOME\n    ~ \"q\" \\n;"
	for _, fail = range []string{"", "set-buffer"} {
		if outcome, err := client.Deliver(t.Context(), pane, ports.DeliveryInput{Text: text}); outcome != ports.DeliveryDelivered || err != nil {
			t.Fatalf("not scrolled, without %q: %v, %v", fail, outcome, err)
		}
	}
	await(t, func(context.Context) bool { return strings.Count(typed(), text) == 2 })
	if got := typed(); strings.Contains(got, "never") || !strings.HasPrefix(got, "half\npart") {
		t.Fatalf("typed %q", got)
	}
}
