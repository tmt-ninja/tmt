//go:build darwin || linux

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// installPrivatePiChannelFake copies native's fake Pi (test/fixtures/fakepichannel)
// behind a private copy of node named pi, as native pi_paste_delivery.rs does,
// so the foreground and channel socket peer is a real process named pi.
func installPrivatePiChannelFake(t *testing.T, ctx context.Context, world string) string {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("the Pi channel fake needs node")
	}
	query := exec.CommandContext(ctx, node, "-p", "process.execPath")
	query.Env = []string{"HOME=" + filepath.Join(world, "home"), flavor.EnvHome + "=" + filepath.Join(world, "state"),
		"XDG_CONFIG_HOME=" + filepath.Join(world, "xdg"), "PATH=/usr/bin:/bin"}
	resolved, err := clitest.Output(query)
	if err != nil {
		t.Fatal(err)
	}
	node = strings.TrimSpace(string(resolved))
	runtime := filepath.Join(world, "runtime")
	if err := os.Mkdir(runtime, 0700); err != nil {
		t.Fatal(err)
	}
	// Shared-library Node distributions resolve libnode relative to the executable.
	if lib := filepath.Join(filepath.Dir(node), "..", "lib"); isDirectory(lib) {
		if err := os.Symlink(lib, filepath.Join(world, "lib")); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(node)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runtime, "pi"), data, 0700); err != nil {
		t.Fatal(err)
	}
	script, err := os.ReadFile("../../test/fixtures/fakepichannel/pi.js")
	if err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(world, "bin", "pi")
	if err := os.MkdirAll(filepath.Dir(fake), 0700); err != nil {
		t.Fatal(err)
	}
	body := append([]byte("#!"+filepath.Join(runtime, "pi")+"\n"+piHookCallRecorder), script...)
	if err := os.WriteFile(fake, body, 0700); err != nil {
		t.Fatal(err)
	}
	return fake
}

func isDirectory(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// piHookCallRecorder goes before native's fake Pi, which stays verbatim. The
// TMT extension runs '__hook pi' through spawnSync with stdout and stderr
// ignored, so a session that is never admitted does not say whether the
// hook ran, ran out of its time or refused (#7400). This records each call's
// status, signal, error, duration and stderr in hook-calls.jsonl, which the
// timeout dump prints; only the hook's stderr changes, from ignored to piped.
const piHookCallRecorder = `// Test-only #7400 diagnostic, not part of native's fake below: the TMT
// extension runs '__hook pi' through spawnSync with its output ignored, so
// record each such call's status, signal, error, time and stderr.
{
  const cp = require('node:child_process'), fs = require('node:fs'), path = require('node:path');
  const spawn = cp.spawnSync;
  cp.spawnSync = function (file, args, options) {
    if (!Array.isArray(args) || args[0] !== '__hook' || args[1] !== 'pi') return spawn.apply(this, arguments);
    const started = Date.now();
    const stdio = Array.isArray(options?.stdio) ? options.stdio : [];
    const result = spawn.call(this, file, args, { ...options, stdio: [stdio[0] ?? 'pipe', stdio[1] ?? 'ignore', 'pipe'] });
    try {
      fs.appendFileSync(path.join(process.env.TMT_TEST_ROOT, 'hook-calls.jsonl'), JSON.stringify({
        input: String(options?.input ?? '').slice(0, 240), ms: Date.now() - started, status: result.status,
        signal: result.signal, error: result.error ? String(result.error) : null,
        stderr: String(result.stderr ?? '').slice(0, 2000),
      }) + '\n');
    } catch {}
    return result;
  };
  require('node:module').syncBuiltinESMExports();
}
`

// awaitPrivatePiSession waits for the Pi hook to admit the provider session.
// Its one-shot session_start hook drops failures, so a timeout logs what
// separates a hook that never ran from one that ran and admitted nothing.
func awaitPrivatePiSession(t *testing.T, ctx context.Context, store *storage.Storage, root home.Root, world string,
	supervisor *exec.Cmd, diagnostic *bytes.Buffer,
) bindingEntry {
	t.Helper()
	var entry bindingEntry
	admitted := false
	defer func() {
		if !admitted {
			logPiSessionTimeout(t, ctx, store, root, world, supervisor, diagnostic)
		}
	}()
	waitForPrivateFake(t, ctx, func() (bool, error) {
		entry = readPrivatePTYEntry(t, ctx, store)
		return entry.binding != nil && entry.binding.Session.ProviderSessionID != nil &&
			entry.binding.Session.RuntimeState == "running", nil
	})
	admitted = true
	return entry
}

// logPiSessionTimeout runs only after the wait failed. It never fails the test
// itself and logs no environment values.
func logPiSessionTimeout(t *testing.T, ctx context.Context, store *storage.Storage, root home.Root, world string,
	supervisor *exec.Cmd, diagnostic *bytes.Buffer,
) {
	t.Helper()
	var entry bindingEntry
	err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		entry, err = readBindingEntry(tx, "Member", core.HostTargets{})
		return err
	})
	switch {
	case err != nil:
		t.Logf("Pi session timeout: binding read: %v", err)
	case entry.binding == nil:
		t.Log("Pi session timeout: no binding")
	default:
		session := entry.binding.Session
		t.Logf("Pi session timeout: binding %s runtime_state=%q runtime=%+v launch_owner=%+v provider_session_set=%t",
			entry.binding.ID, session.RuntimeState, session.Runtime, session.LaunchOwner, session.ProviderSessionID != nil)
		_, socketErr := os.Stat(filepath.Join(root.Dir, "channels", "pi", string(entry.binding.ID)+".sock"))
		t.Logf("Pi session timeout: channel socket present=%t (%v)", socketErr == nil, socketErr)
	}
	_, readyErr := os.Stat(filepath.Join(world, "ready"))
	t.Logf("Pi session timeout: fake emitted session_start (ready marker)=%t", readyErr == nil)
	calls, callsErr := os.ReadFile(filepath.Join(world, "hook-calls.jsonl"))
	t.Logf("Pi session timeout: hook calls (%v):\n%s", callsErr, calls)
	// Stop the supervisor before reading the stderr its copier writes.
	_ = supervisor.Process.Kill()
	_ = supervisor.Wait()
	t.Logf("Pi session timeout: supervisor stderr:\n%s", diagnostic)
}

// CLI-02: native deliver_released reserves the enrolled Pi binding's receipt
// window, then pi::send hands the original request to the channel extension.
// Go and native send-now each deliver one request into the same Go-launched
// Pi enrollment, through Pi's sendUserMessage and never the pane.
func verifyPTYPiChannelSendNow(t *testing.T, ctx context.Context, store *storage.Storage, supervisor *exec.Cmd, bin string,
	root home.Root, world string, identity core.Identity, binding core.Binding,
) {
	t.Helper()
	record, err := os.ReadFile(filepath.Join(root.Dir, "channels", "pi", string(binding.ID)+".json"))
	if err != nil || !strings.Contains(string(record), `"foreground":{"pid":`) {
		t.Fatalf("Pi enrollment record %s: %v", record, err)
	}
	// The hook admits the session before its parent's advisory workspace
	// capture returns, and Pi runs that hook synchronously, so the channel
	// extension may not listen yet. Its socket is the readiness signal.
	socketPath := filepath.Join(root.Dir, "channels", "pi", string(binding.ID)+".sock")
	waitForPrivateFake(t, ctx, func() (bool, error) {
		info, err := os.Stat(socketPath)
		return err == nil && info.Mode()&os.ModeSocket != 0, nil
	})
	sender := core.IdentityID("60000000-0000-4000-8000-000000000011")
	if err := store.Write(ctx, func(tx ports.StoreTx) error {
		return tx.Identities().Insert(core.Identity{ID: sender, Name: "Sender", CanonicalName: "sender", Lifetime: core.LifetimeSaved}, hookNowMs())
	}); err != nil {
		t.Fatal(err)
	}
	service := storage.NewRequestService(store, wallClock{})
	executables := []string{bin}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		executables = append(executables, native)
	}
	for i, executable := range executables {
		recipient := identity.ID
		now := hookNowMs()
		request := core.RequestID(fmt.Sprintf("req_60000000-0000-4000-8000-0000000001%02d", i))
		message := fmt.Sprintf("one exact request %d", i)
		if _, err := service.Enqueue(ctx, core.PrepareRequest{
			RequestID: request, AttemptID: core.AttemptID(fmt.Sprintf("60000000-0000-4000-8000-0000000002%02d", i)),
			Kind: core.RequestKindRequest, Origin: core.RequestOriginPerson,
			Originator: core.Originator{Kind: core.OriginatorExplicit, IdentityID: &sender},
			Route:      core.RequestRoute{Kind: core.RequestRouteInbox, Recipient: &recipient}, Recipient: &recipient,
			Message: message, ExpiresAtMs: now + 60000, RetentionDays: 1,
		}); err != nil {
			t.Fatal(err)
		}
		wake := exec.CommandContext(ctx, executable, "send-now", string(request), "--identity", "Sender", "--json")
		wake.Dir, wake.Env = supervisor.Dir, supervisor.Env
		got, err := clitest.CombinedOutput(wake)
		var report sendNowReport
		if decode := json.Unmarshal(got, &report); err != nil || decode != nil ||
			report != (sendNowReport{Status: "sent", RequestID: request, State: "delivered"}) {
			t.Fatalf("%s send-now = %q, %v", executable, got, err)
		}
		var lines []string
		waitForPrivateFake(t, ctx, func() (bool, error) {
			data, err := os.ReadFile(filepath.Join(world, "submissions"))
			lines = strings.Split(strings.TrimSpace(string(data)), "\n")
			return err == nil && len(lines) == i+1, nil
		})
		var payload struct {
			Text    string         `json:"text"`
			Options map[string]any `json:"options"`
		}
		if err := json.Unmarshal([]byte(lines[i]), &payload); err != nil ||
			!strings.Contains(payload.Text, string(request)) || !strings.Contains(payload.Text, message) ||
			!strings.Contains(payload.Text, "--receipt v2_") ||
			len(payload.Options) != 1 || payload.Options["expandPromptTemplates"] != false {
			t.Fatalf("%s Pi submission %q: %v", executable, lines[i], err)
		}
		// The wake settled sent inside its receipt window, and the pane received no paste.
		var attempt *core.RequestAttempt
		if err := store.Read(ctx, func(tx ports.StoreTx) error {
			attempt, err = tx.Requests().FindByID(request)
			return err
		}); err != nil || attempt == nil || attempt.Status != core.AttemptQueued {
			t.Fatalf("%s attempt %+v: %v", executable, attempt, err)
		}
		if input, _ := os.ReadFile(filepath.Join(world, "input")); strings.Contains(string(input), message) {
			t.Fatalf("%s pasted the request into the pane", executable)
		}
	}
	// Native talk_command.rs reserves the same window before its claim, so
	// talk reaches Pi through the channel too.
	for i, executable := range executables {
		message := fmt.Sprintf("talked request %d", i)
		talk := exec.CommandContext(ctx, executable, "talk", "Member", message, "--detach", "--identity", "Sender", "--json")
		talk.Dir, talk.Env = supervisor.Dir, supervisor.Env
		got, err := clitest.CombinedOutput(talk)
		var report map[string]any
		if decode := json.Unmarshal(got, &report); err != nil || decode != nil || report["status"] != "sent" {
			t.Fatalf("%s talk = %q, %v", executable, got, err)
		}
		waitForPrivateFake(t, ctx, func() (bool, error) {
			data, err := os.ReadFile(filepath.Join(world, "submissions"))
			return err == nil && strings.Contains(string(data), message) &&
				strings.Contains(string(data), report["requestId"].(string)), nil
		})
		if input, _ := os.ReadFile(filepath.Join(world, "input")); strings.Contains(string(input), message) {
			t.Fatalf("%s talk pasted into the pane", executable)
		}
	}
	// Native send_messages: once a window is reserved, a channel that cannot
	// carry the request is refused and never falls back to a pane paste.
	socket := filepath.Join(root.Dir, "channels", "pi", string(binding.ID)+".sock")
	if err := os.Rename(socket, socket+".away"); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Rename(socket+".away", socket) }()
	codes := map[string]string{}
	for i, executable := range executables {
		recipient := identity.ID
		request := core.RequestID(fmt.Sprintf("req_60000000-0000-4000-8000-0000000003%02d", i))
		message := fmt.Sprintf("refused request %d", i)
		if _, err := service.Enqueue(ctx, core.PrepareRequest{
			RequestID: request, AttemptID: core.AttemptID(fmt.Sprintf("60000000-0000-4000-8000-0000000004%02d", i)),
			Kind: core.RequestKindRequest, Origin: core.RequestOriginPerson,
			Originator: core.Originator{Kind: core.OriginatorExplicit, IdentityID: &sender},
			Route:      core.RequestRoute{Kind: core.RequestRouteInbox, Recipient: &recipient}, Recipient: &recipient,
			Message: message, ExpiresAtMs: hookNowMs() + 60000, RetentionDays: 1,
		}); err != nil {
			t.Fatal(err)
		}
		wake := exec.CommandContext(ctx, executable, "send-now", string(request), "--identity", "Sender", "--json")
		wake.Dir, wake.Env = supervisor.Dir, supervisor.Env
		got, _ := clitest.CombinedOutput(wake)
		var refusal struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal(got, &refusal); err != nil || refusal.Error.Code == "" {
			t.Fatalf("%s send-now without a reachable channel = %q", executable, got)
		}
		codes[executable] = refusal.Error.Code
		input, _ := os.ReadFile(filepath.Join(world, "input"))
		data, _ := os.ReadFile(filepath.Join(world, "submissions"))
		if strings.Contains(string(input), message) || strings.Contains(string(data), message) {
			t.Fatalf("%s delivered a refused request: input %q", executable, input)
		}
	}
	if codes[bin] != "DELIVERY_CHANNEL_UNAVAILABLE" {
		t.Fatalf("Go refusal %v", codes)
	}
	for executable, code := range codes {
		if code != codes[bin] {
			t.Fatalf("%s refusal %s differs from Go %s", executable, code, codes[bin])
		}
	}
}
