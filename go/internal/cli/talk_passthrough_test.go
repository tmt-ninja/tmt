//go:build darwin || linux

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestTalkPassthroughTypesOnlyThePersonsMessage(t *testing.T) {
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	t.Setenv(flavor.EnvHome, root.Dir)
	t.Setenv("SHELL", "/bin/sh")
	server := tmuxtest.Start(t)
	ctx, cancel := context.WithTimeout(t.Context(), 18*time.Second)
	defer cancel()
	run := func(status int, args ...string) []byte {
		t.Helper()
		var stdout, stderr bytes.Buffer
		app := systemApplication()
		app.caller.lookup = callerKindLookup(map[string]string{"TMUX": os.Getenv("TMUX"), "TMUX_PANE": os.Getenv("TMUX_PANE")})
		app.caller.ancestry = callerKindPS(callerShellChain, nil, nil)
		if got := app.run(ctx, args, &stdout, &stderr); got != status {
			t.Fatalf("%v: exit=%d, want %d, stdout=%q stderr=%q", args, got, status, &stdout, &stderr)
		}
		if stdout.Len() == 0 {
			return stderr.Bytes()
		}
		return stdout.Bytes()
	}
	inputPath := filepath.Join(world, "input")
	pane := strings.TrimSpace(server.Run("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "t:",
		"/bin/stty -echo && printf 'receiver ready\\n' && exec /bin/cat > "+core.CommandWord(inputPath)))
	waitForPrivateFake(t, ctx, func() (bool, error) {
		return strings.Contains(server.Run("capture-pane", "-p", "-t", pane), "receiver ready"), nil
	})
	pid := strings.TrimSpace(server.Run("display-message", "-p", "#{pid}"))
	t.Setenv("TMUX", server.Socket+","+pid+",0")
	run(0, "add", pane, "Worker", "--save", "--json")
	for _, name := range []string{"Person", "Agent", "Offline"} {
		run(0, "identity", "create", name, "--json")
	}
	storagetest.RecordUser(t, root.Dir, "Person")

	const prompt = "  café\t; $(literal) 🙂  "
	const notPerson = "Passthrough types a person's own message into a pane, and the sender is not marked as a person. Nothing was sent."
	for _, tc := range []struct{ sender, target, pane, code, message string }{
		{"Agent", "Offline", "", "PASSTHROUGH_NOT_ALLOWED", notPerson},
		{"Agent", "Worker", pane, "PASSTHROUGH_NOT_ALLOWED", notPerson},
		{"Person", "Offline", "", "PASSTHROUGH_UNAVAILABLE", "Offline has no live pane to type into. Nothing was sent."},
	} {
		data := run(1, "talk", tc.target, prompt, "--passthrough", "--identity", tc.sender, "--json")
		var failure struct {
			Error           struct{ Code, Message string }
			RequestID, Pane string
		}
		if err := json.Unmarshal(data, &failure); err != nil || failure.Error.Code != tc.code ||
			failure.Error.Message != tc.message || failure.RequestID == "" || failure.Pane != tc.pane {
			t.Fatalf("native passthrough refusal: %s", data)
		}
		run(3, "result", failure.RequestID, "--json")
	}
	if data, err := os.ReadFile(inputPath); err != nil && !errors.Is(err, fs.ErrNotExist) || len(data) != 0 {
		t.Fatalf("a refused attempt wrote %q (%v)", data, err)
	}

	data := run(0, "talk", "Worker", prompt, "--passthrough", "--identity", "Person", "--json")
	var sent struct{ RequestID, Status, Mode, Pane string }
	if err := json.Unmarshal(data, &sent); err != nil || sent.Status != "sent" || sent.Mode != "passthrough" ||
		sent.Pane != pane || sent.RequestID == "" {
		t.Fatalf("passthrough result: %s", data)
	}
	// Native tmux terminates the paste payload with a newline, then submits Enter.
	const paneInput = prompt + "\n\n"
	waitForPrivateFake(t, ctx, func() (bool, error) {
		body, err := os.ReadFile(inputPath)
		return len(body) >= len(paneInput), err
	})
	if body, err := os.ReadFile(inputPath); err != nil || string(body) != paneInput {
		t.Fatalf("pane input = %q (%v)", body, err)
	}
	check := func(data []byte, field string) string {
		t.Helper()
		var value map[string]json.RawMessage
		if err := json.Unmarshal(data, &value); err != nil {
			t.Fatal(err)
		}
		return string(value[field])
	}
	if got := check(run(0, "result", sent.RequestID, "--json"), "status"); got != `"not_required"` {
		t.Fatalf("result status = %s", got)
	}
	if got := check(run(0, "inbox", "--identity", "Worker", "--json"), "items"); got != "[]" {
		t.Fatalf("passthrough published incoming attention: %s", got)
	}
}
