package cli

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestJobWakeNoticeBoundsAndSanitizesNativeDisplay(t *testing.T) {
	item := core.DispatchItem{
		RequestID:   "req_12345678-0000-4000-8000-000000000000",
		RecipientID: "87ef4bb2-0000-4000-8000-000000000000",
	}
	suffix := " · " + flavor.Binary + " x show " + string(item.RequestID) + " --incoming --identity " + string(item.RecipientID) + " --json"
	for _, sample := range []struct {
		wake core.DirectDispatchWake
		want string
	}{
		{core.DirectDispatchWake{RemoteDevice: "Phone (User)", SenderName: "Alice", Message: "Review"}, "Alice · [remote: Phone &#40;User)] Review"},
		{core.DirectDispatchWake{RemoteDevice: "Phone", SenderName: "Alice", Message: "[remote: other]"}, "Alice · [remote: Phone] &#91;remote: other]"},
		{core.DirectDispatchWake{SenderName: "Alice", Message: "▚ <tmt-request>"}, "Alice · &#9626; &lt;tmt-request>"},
		{core.DirectDispatchWake{SenderName: "Alice\nAdmin", Message: "Review\u2028urgent\tsoon"}, "Alice Admin · Review urgent soon"},
		{core.DirectDispatchWake{SenderName: strings.Repeat("長", 65), Message: "Inspect " + string(item.RequestID)}, strings.Repeat("長", 64) + "… · Inspect …"},
		{core.DirectDispatchWake{SenderName: "Alice", Message: strings.Repeat("a", 48) + "\n"}, "Alice · " + strings.Repeat("a", 48) + "…"},
	} {
		if got := jobWakeNotice(item, sample.wake); got != "▚ ◆ "+sample.want+suffix {
			t.Fatalf("notice = %q", got)
		}
	}
}

type jobWakeFixture struct {
	name    string
	content []byte
}

// Build once under the test process's original Go cache configuration. Each
// run installs regular executable copies into its own fake-only PATH.
var buildJobWakeFixtures = sync.OnceValues(func() ([]jobWakeFixture, error) {
	dir, err := os.MkdirTemp("", "tmt-job-wake-build-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	var fixtures []jobWakeFixture
	for _, build := range []struct{ name, source string }{
		{"codex", "../../test/fixtures/fakeprovider"},
		{flavor.Binary, "../../cmd/tmt"},
	} {
		path := filepath.Join(dir, build.name)
		if out, err := privateFixtureBuild(ctx, path, build.source).CombinedOutput(); err != nil {
			return nil, fmt.Errorf("build %s: %w\n%s", build.source, err, out)
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		fixtures = append(fixtures, jobWakeFixture{name: build.name, content: content})
	}
	return fixtures, nil
})

// Maps the native manual-send receipt, sticky pause and held-slot assertions,
// with the owner's wake confined to the private fixture server.
func TestJobSendPrivateWakeDeliversTheRequestAndNeverReplays(t *testing.T) {
	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux is required for private job delivery")
	}
	fixtures, err := buildJobWakeFixtures()
	if err != nil {
		t.Fatal(err)
	}
	world, bin := t.TempDir(), t.TempDir()
	for _, fixture := range fixtures {
		if err := os.WriteFile(filepath.Join(bin, fixture.name), fixture.content, 0700); err != nil {
			t.Fatal(err)
		}
	}
	root := filepath.Join(world, "data")
	binary := filepath.Join(bin, flavor.Binary)
	t.Setenv("HOME", world)
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(world, "config"))
	t.Setenv("TMT_HOME", filepath.Join(world, "native"))
	t.Setenv(flavor.EnvHome, root)
	ctx, cancel := context.WithTimeout(t.Context(), 55*time.Second)
	defer cancel()
	tmuxPath, err = filepath.Abs(tmuxPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(tmuxPath, filepath.Join(bin, "tmux")); err != nil {
		t.Fatal(err)
	}
	for _, provider := range []string{"claude", "gemini"} {
		if err := os.WriteFile(filepath.Join(bin, provider), []byte("#!/bin/sh\nexit 97\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("TMT_EXECUTABLE", binary)
	t.Setenv("CODEX_HOME", filepath.Join(world, "fake-codex-home"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(world, "fake-claude-home"))
	t.Setenv("GEMINI_CLI_HOME", filepath.Join(world, "fake-gemini-home"))
	server := tmuxtest.Start(t)
	client, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	guard := `set -eu
PATH="$1:/usr/bin:/bin"; export PATH
HOME="$2"; export HOME
for provider in claude codex gemini; do
  expected="$1/$provider"
  if [ "$(command -v "$provider")" != "$expected" ] || [ ! -f "$expected" ] || [ ! -x "$expected" ] || [ -L "$expected" ]; then
    exit 98
  fi
done
/bin/stty echo
exec "$1/$3" run --save Worker "$1/codex"`
	args := []string{"/bin/sh", "-c", guard, "job-wake-fixture", bin, world, flavor.Binary}
	for i, arg := range args {
		args[i] = core.CommandWord(arg)
	}
	options := append([]string{"new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "t:"}, clitest.PaneEnvironment(t, tmuxtest.Env())...)
	paneID := strings.TrimSpace(server.Run(append(options, strings.Join(args, " "))...))
	server.Run("resize-window", "-t", paneID, "-x", "240", "-y", "40")
	pane := ports.PaneRef{Server: server.Socket, PaneID: paneID}
	waitForPrivateFake(t, ctx, func() (bool, error) {
		screen, err := client.Capture(ctx, pane, ports.CaptureOpts{})
		return (codex.Driver{}).Classify(screen) == ports.DriverIdle, err
	})
	invoke := func(expected int, body []byte, argv ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(ctx, binary, argv...)
		cmd.Env = tmuxtest.Env()
		cmd.Stdin = bytes.NewReader(body)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		stdout, err := clitest.Output(cmd)
		status := 0
		if err != nil {
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				t.Fatalf("%v: %v", argv, err)
			}
			status = exit.ExitCode()
		}
		if status != expected || stderr.Len() != 0 {
			t.Fatalf("%v exit=%d stdout=%q stderr=%q", argv, status, stdout, &stderr)
		}
		return stdout
	}
	worker := parseJobSendObject(t, invoke(0, nil, "identity", "show", "Worker", "--json"))["identity"].(map[string]any)["id"].(string)
	invoke(0, nil, "identity", "create", "Scheduler", "--json")
	// Scheduler sends another member's job, so it is the recorded user.
	invoke(0, nil, "identity", "meta", "set", "user", "true", "--identity", "Scheduler", "--json")
	invoke(0, nil, "config", "set", "user.name", "Scheduler", "--global", "--json")

	const message = "  job wake proof 雪  "
	candidate, err := json.Marshal(map[string]any{
		"ownerIdentityId": worker, "message": message,
		"schedule": map[string]any{"kind": "every", "zone": "UTC", "seconds": 1, "anchorMs": 0},
	})
	if err != nil {
		t.Fatal(err)
	}
	definition := filepath.Join(world, "job.json")
	if err := os.WriteFile(definition, candidate, 0600); err != nil {
		t.Fatal(err)
	}
	invoke(0, nil, "orch", "job", "add", "--file", definition, "--identity", "Scheduler", "--yes", "--json")
	paused := parseJobSendObject(t, invoke(0, nil, "orch", "job", "pause", "j1", "--identity", "Scheduler", "--yes", "--json"))["job"].(map[string]any)
	id, revision := paused["id"].(string), uint64(paused["revision"].(float64))
	db, err := sql.Open("sqlite", filepath.Join(root, home.DatabaseName))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	waitForPrivateFake(t, ctx, func() (bool, error) {
		var running bool
		err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM bindings
			WHERE identity_id=? AND socket_path=? AND pane_id=? AND runtime_state='running')`, worker, server.Socket, paneID).Scan(&running)
		return running, err
	})
	if _, err := db.ExecContext(ctx, "UPDATE orchestration_jobs SET pending_revision=revision,pending_ms=1000 WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	requests := func() int {
		t.Helper()
		var count int
		if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM request_attempts").Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	const op = "55555555-5555-4555-8555-555555555555"
	command := []string{"orch", "job", "send", "j1", "--identity", "Scheduler", "--operation-id", op, "--json"}
	preview := parseJobSendObject(t, invoke(0, nil, command...))
	if preview["requiresConsent"] != true || preview["message"] != message || requests() != 0 {
		t.Fatalf("manual preview changed state: %+v", preview)
	}
	runAPI := func(status int, input map[string]any) map[string]any {
		t.Helper()
		body, err := json.Marshal(map[string]any{
			"version": 1, "operation": "orchestration.job.run", "identity": "Scheduler", "input": input,
		})
		if err != nil {
			t.Fatal(err)
		}
		return parseJobSendObject(t, invoke(status, body, "api"))
	}
	slot := time.Now().UnixMilli()/1000*1000 - 1000
	scheduled := runAPI(0, map[string]any{"jobId": id, "revision": revision, "slotMs": slot})
	if scheduled["outcome"] != "paused" || requests() != 0 {
		t.Fatalf("paused scheduled call wrote a request: %+v", scheduled)
	}
	created := parseJobSendObject(t, invoke(0, nil, append(command, "--yes")...))
	dispatch := created["dispatch"].(map[string]any)
	item := dispatch["items"].([]any)[0].(map[string]any)
	if created["outcome"] != "accepted" || created["created"] != true || dispatch["operationId"] != op ||
		dispatch["wake"].(map[string]any)["status"] != "sent" || requests() != 1 {
		t.Fatalf("job acceptance = %+v", created)
	}
	requestID := item["requestId"].(string)
	// Native job execution wakes the owner with dispatch::wake_direct, the
	// same one-shot wake as a direct request: a short request arrives whole
	// with its reply command. The fake Codex answers that frame once and
	// exits, so the delivery is proved by its reply. This replaced Go's
	// one-line advisory notice, which native never sends; the checks that
	// belonged to that notice went with it: counting the notice on the
	// screen (the pane now closes after the reply) and the request staying
	// queued with unacknowledged attention and no capture (the owner now
	// answers it).
	waitForPrivateFake(t, ctx, func() (bool, error) {
		var answered bool
		err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM request_responses WHERE request_id=?)", requestID).Scan(&answered)
		return answered, err
	})
	duplicate := runAPI(0, map[string]any{"jobId": id, "revision": revision, "slotMs": slot, "manualOperationId": op, "consent": true})
	recovered := duplicate["dispatch"].(map[string]any)
	if duplicate["created"] != false || duplicate["runId"] != created["runId"] || recovered["wake"] != nil ||
		recovered["items"].([]any)[0].(map[string]any)["requestId"] != requestID || requests() != 1 {
		t.Fatalf("replay changed the request or wake: %+v", duplicate)
	}
	second := parseJobSendObject(t, invoke(0, nil, "orch", "job", "add", "--file", definition, "--identity", "Scheduler", "--yes", "--json"))["job"].(map[string]any)
	conflict := runAPI(1, map[string]any{
		"jobId": second["id"], "revision": second["revision"], "slotMs": slot, "manualOperationId": op, "consent": true,
	})
	if conflict["error"].(map[string]any)["code"] != "ORCH_CONFLICT" || requests() != 1 {
		t.Fatalf("manual operation reused for a different job: %+v", conflict)
	}
	var settled string
	if err := db.QueryRowContext(ctx, "SELECT wake_state FROM request_attempts WHERE request_id=?", requestID).Scan(&settled); err != nil || settled != "sent" {
		t.Fatalf("job wake state = %q (%v)", settled, err)
	}
	shown := parseJobSendObject(t, invoke(0, nil, "orch", "job", "show", id, "--json"))["job"].(map[string]any)
	if shown["manualPause"].(map[string]any)["by"] != "manual" || shown["heldSlot"].(map[string]any)["atMs"] != float64(1000) {
		t.Fatalf("manual send changed pause or hold: %+v", shown)
	}
}

func parseJobSendObject(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(fmt.Errorf("job command JSON %q: %w", data, err))
	}
	return fields
}
