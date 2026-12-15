package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
)

// underCodexRuntime returns w whose CLI runs as a child of the e2e
// runtime-caller fixture installed as `codex` in mode (app-server,
// --no-daemon or orphan), as the e2e runtimeSelection does: a provider in
// the caller's real process ancestry.
func underCodexRuntime(t *testing.T, w *cliProcessWorld, mode string) *cliProcessWorld {
	t.Helper()
	dir := filepath.Join(w.sandbox, "runtime-caller")
	codex := filepath.Join(dir, "codex")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(codex); os.IsNotExist(err) {
		buildPrivateFixture(t, w.ctx, codex, "../../test/fixtures/runtime-caller-fixture")
	}
	wrapper := filepath.Join(dir, "tmt-under-codex"+strings.TrimLeft(mode, "-"))
	writeFixture(t, wrapper, "#!/bin/sh\nexec "+shellWord(codex)+" "+shellWord(mode)+" "+shellWord(w.executable)+" \"$@\"\n")
	if err := os.Chmod(wrapper, 0700); err != nil {
		t.Fatal(err)
	}
	under := *w
	under.executable = wrapper
	return &under
}

// Ported: explains capture and approval when the Codex command sandbox
// refuses writes.
func TestRuntimeCallerProcessCodexSandboxRefusal(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		root := filepath.Join(w.sandbox, "refusing-sandbox")
		if err := os.Mkdir(root, 0500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(root, 0700) })
		program := filepath.Base(w.executable)
		// #7527 rewrote the refusal's message and fix; the e2e case asserted the
		// Go text. The frozen native binary keeps its older wording, so its arm
		// checks the code and reason only.
		native := w.executable == os.Getenv("TMT_GO_PARITY_NATIVE")
		expect := func(got map[string]any, message, fix string) {
			t.Helper()
			want := map[string]any{"code": "STORAGE_NOT_WRITABLE", "reason": "codex-sandbox"}
			if !native {
				want["message"], want["fix"] = message, fix
			}
			requireSubset(t, got, want)
		}
		denied := func(args ...string) map[string]any {
			t.Helper()
			result, err := w.start(w.sandbox, map[string]string{w.rootKey(): root, "CODEX_SANDBOX": "fixture"}, nil, append([]string{"--json"}, args...)...)
			if err != nil || result.ExitCode != 1 || len(result.Stderr) != 0 {
				t.Fatalf("%q: %v %+v", args, err, result)
			}
			return jsonObject(t, string(result.Stdout))["error"].(map[string]any)
		}
		expect(denied("reply", "req_12345678-0000-4000-8000-000000000000", "--receipt", "v2_AAAAAAAAAAAAAAAAAAAAAA", "--message", "private"),
			"This Codex sandbox does not let commands write TMT data, so "+program+" reply cannot save.",
			"You do not need it: TMT records your final message in this turn as your reply.")
		expect(denied("talk", "Member", "private", "--detach"),
			"This Codex sandbox blocks writes to TMT data at "+root+", so "+program+" talk did not run.",
			"Approve running it outside the sandbox when Codex asks; if your policy does not allow that, this command is not available in this Codex.")
	})
}

// Ported: launches and resumes the managed provider embedded without
// changing provider configuration.
func TestRuntimeCallerProcessManagedCodexEmbedded(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		scenario := w.providerScenario()
		pane := scenario.shell()
		bin := filepath.Join(w.sandbox, "managed-bin")
		calls := filepath.Join(w.sandbox, "managed-calls")
		fake := filepath.Join(bin, "codex")
		writeFixture(t, fake, "#!/bin/sh\n{ for a; do printf '%s\\0' \"$a\"; done; printf '\\036'; } >> "+shellWord(calls)+"\n")
		if err := os.Chmod(fake, 0700); err != nil {
			t.Fatal(err)
		}
		home := filepath.Join(w.sandbox, "managed home")
		if err := os.Mkdir(home, 0700); err != nil {
			t.Fatal(err)
		}
		env := scenario.paneEnv(home)
		// The resume finds codex on PATH, as the e2e wrapper directory provides.
		env["PATH"] = bin + string(os.PathListSeparator) + env["PATH"]
		launch := func(label string, args ...string) {
			t.Helper()
			log := filepath.Join(w.sandbox, label+".log")
			scenario.typeCommand(pane, env, log, append([]string{w.executable}, args...)...)
			if status := scenario.exitStatus(log); status != "0" {
				t.Fatalf("%s exit %s:\n%s", label, status, mustRead(t, log))
			}
		}
		launch("fresh", "run", "--no-channel", "-s", "Managed", fake, "--model", "fixture-model")
		const session = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
		w.mutate("UPDATE identity_session_preferences SET preferred_harness = 'codex', remembered_harness = 'codex', runtime_mode = 'shared', provider_session_id = " +
			sqlText(session) + ", stale_at_ms = NULL, resume_pending_at_ms = NULL WHERE identity_id = (SELECT id FROM identities WHERE canonical_name = 'managed')")
		if got := w.rows("SELECT provider_session_id FROM identity_session_preferences p JOIN identities i ON i.id = p.identity_id WHERE i.canonical_name = 'managed'"); !reflect.DeepEqual(got,
			[]map[string]any{{"provider_session_id": session}}) {
			t.Fatalf("seeded preference %v", got)
		}
		launch("resume", "resume", "--no-channel", "Managed")
		var launches [][]string
		for _, record := range strings.Split(strings.TrimSuffix(string(mustRead(t, calls)), "\x1e"), "\x1e") {
			launches = append(launches, strings.Split(strings.TrimSuffix(record, "\x00"), "\x00"))
		}
		if len(launches) != 2 {
			t.Fatalf("launches %q", launches)
		}
		native := w.executable == os.Getenv("TMT_GO_PARITY_NATIVE")
		for _, args := range launches {
			// Native still grants its state root to the Codex sandbox; Go stopped
			// requesting filesystem access in #7527.
			if index := slices.Index(args, "--add-dir"); native && index >= 0 && index+1 < len(args) && args[index+1] == w.root {
				args = slices.Delete(slices.Clone(args), index, index+2)
			}
			count := 0
			for _, word := range args {
				if word == "--no-daemon" {
					count++
				}
			}
			if count != 1 || slices.Contains(args, "--add-dir") {
				t.Fatalf("launch argv %q", args)
			}
		}
		if !slices.Contains(launches[0], "fixture-model") || launches[1][0] != "resume" || !slices.Contains(launches[1], session) {
			t.Fatalf("launches %q", launches)
		}
		for _, name := range []string{"config.toml", "hooks.json"} {
			if _, err := os.Stat(filepath.Join(home, ".codex", name)); !os.IsNotExist(err) {
				t.Fatalf("provider configuration %s changed: %v", name, err)
			}
		}
	})
}

// durableIdentityState is identity-state-oracle.ts durableState.
func (w *cliProcessWorld) durableIdentityState() map[string]any {
	w.t.Helper()
	return map[string]any{
		"identities": w.rows("SELECT * FROM identities ORDER BY canonical_name"),
		"bindings":   w.rows("SELECT * FROM bindings ORDER BY identity_id"),
		"profiles":   w.rows("SELECT * FROM role_profiles ORDER BY identity_id"),
		"metadata":   w.rows("SELECT * FROM identity_metadata ORDER BY identity_id, key"),
	}
}

// Ported: explains the shared runtime refusal without anonymous delivery
// and honors explicit identity.
func TestRuntimeCallerProcessSharedServerRefusal(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		program := filepath.Base(w.executable)
		paneCaller, server := w.paneCaller()
		host := paneCaller.env["TMUX_PANE"]
		client := strings.TrimSpace(server.Run("new-window", "-d", "-P", "-F", "#{pane_id}", "/bin/sh"))
		// Every command runs under the fake codex app-server, as the e2e
		// fixture's executableEnv selects for all of its CLI calls.
		caller := underCodexRuntime(t, paneCaller, "app-server")
		detached := underCodexRuntime(t, w, "app-server")
		hostIdentity := caller.jsonCommand("add", host, "Host", "-s")["id"].(string)
		alice := caller.jsonCommand("add", client, "Alice", "-s")["id"].(string)
		if hostIdentity == alice {
			t.Fatal("host and client share an identity")
		}
		receiver := detached.jsonCommand("identity", "create", "Receiver")["identity"].(map[string]any)["id"].(string)
		metadata := func() string {
			return strings.TrimSpace(server.Run("show-options", "-p", "-q", "-t", host, "-v", tmux.AgentOption))
		}
		before, beforeMetadata := w.durableIdentityState(), metadata()
		unchanged := func(step string) {
			t.Helper()
			if got := w.durableIdentityState(); !reflect.DeepEqual(got, before) {
				t.Fatalf("%s changed identity state", step)
			}
			if got := metadata(); got != beforeMetadata {
				t.Fatalf("%s changed pane metadata %q", step, got)
			}
		}
		clientScreen := server.Run("capture-pane", "-p", "-t", client)
		context := caller.run("whoami", "--context", "--json")
		requireSubset(t, jsonObject(t, string(context.Stdout)), map[string]any{"bound": false, "status": "unavailable"})
		if context.ExitCode != 0 || strings.Contains(string(context.Stdout), hostIdentity) {
			t.Fatalf("context %+v", context)
		}
		if human := caller.run("whoami", "--context"); human.ExitCode != 0 || len(human.Stdout) != 0 || len(human.Stderr) != 0 {
			t.Fatalf("human context %+v", human)
		}
		unchanged("whoami --context")
		// The real fixture process is named codex and retains the host pane's
		// environment, while the calling conversation cannot be inferred from it.
		for _, args := range [][]string{{"whoami"}, {"name", "Wrong"}, {"unbind"}, {"role", "set", "wrong owner"}} {
			rejected := caller.run(append(args, "--json")...)
			fix := program + " run <name> codex"
			if args[0] == "name" {
				fix = program + " run Wrong codex"
			}
			requireSubset(t, jsonObject(t, string(rejected.Stdout)), map[string]any{
				"error.code": "CALLER_IDENTITY_AMBIGUOUS", "error.reason": "codex-shared-server", "error.fix": fix})
			if rejected.ExitCode != 1 || strings.Contains(string(rejected.Stdout), "--identity") {
				t.Fatalf("%q: %+v", args, rejected)
			}
			unchanged(strings.Join(args, " "))
		}
		// run is deliberately not a JSON command. Its implicit caller must be
		// fenced before it can bind or execute the supplied child.
		launch := caller.run("run", "Wrong", "/bin/sh", "-c", "exit 77")
		if stderr := string(launch.Stderr); launch.ExitCode != 1 || !strings.Contains(stderr, "Codex's shared background server") ||
			!strings.Contains(stderr, "fix: Exit this Codex, then start it with:  "+program+" run Wrong codex") || strings.Contains(stderr, "--identity") {
			t.Fatalf("run %+v", launch)
		}
		unchanged("run")
		anonymous := caller.run("talk", "Alice", "Anonymous from shared host", "--detach", "--json")
		requireSubset(t, jsonObject(t, string(anonymous.Stdout)), map[string]any{
			"error.code": "CALLER_IDENTITY_AMBIGUOUS", "error.reason": "codex-shared-server", "error.fix": program + " run <name> codex"})
		if anonymous.ExitCode != 1 || len(anonymous.Stderr) != 0 {
			t.Fatalf("anonymous talk %+v", anonymous)
		}
		if attempts := w.rows("SELECT * FROM request_attempts"); len(attempts) != 0 {
			t.Fatalf("anonymous talk stored %v", attempts)
		}
		human := caller.run("whoami")
		if stderr := string(human.Stderr); human.ExitCode != 1 || !strings.Contains(stderr, "cannot name itself, send as itself, or reply") ||
			!strings.Contains(stderr, "fix: Exit this Codex, then start it with:  "+program+" run <name> codex") {
			t.Fatalf("human whoami %+v", human)
		}
		explicit := caller.jsonCommand("talk", "Receiver", "Explicit Alice from shared host", "--detach", "--identity", alice)
		if explicit["status"] != "queued" {
			t.Fatalf("explicit talk %v", explicit)
		}
		attempts := w.rows("SELECT * FROM request_attempts")
		if len(attempts) != 1 {
			t.Fatalf("attempts %v", attempts)
		}
		requireSubset(t, attempts[0], map[string]any{"request_id": explicit["requestId"], "originator_kind": "explicit",
			"originator_identity_id": alice, "recipient_identity_id": receiver, "message_text": "Explicit Alice from shared host"})
		// Sending as Alice re-verifies her binding to route the reply notice; nothing else changes.
		unverified := func(state map[string]any) map[string]any {
			var bindings []map[string]any
			for _, row := range state["bindings"].([]map[string]any) {
				copied := map[string]any{}
				for key, value := range row {
					copied[key] = value
				}
				copied["last_verified_at"] = nil
				bindings = append(bindings, copied)
			}
			out := map[string]any{}
			for key, value := range state {
				out[key] = value
			}
			out["bindings"] = bindings
			return out
		}
		if got := w.durableIdentityState(); !reflect.DeepEqual(unverified(got), unverified(before)) {
			t.Fatalf("explicit talk changed identity state")
		}
		// Nothing was delivered to Alice's pane.
		if screen := server.Run("capture-pane", "-p", "-t", client); screen != clientScreen {
			t.Fatalf("client pane received input:\n%s", screen)
		}
	})
}

// Ported: keeps <mode> caller verification and its exact durable originator
// without notices.
func TestRuntimeCallerProcessIndependentCaller(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"--no-daemon", "orphan"} {
		t.Run(strings.TrimPrefix(mode, "--"), func(t *testing.T) {
			t.Parallel()
			forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				paneCaller, _ := w.paneCaller()
				caller := underCodexRuntime(t, paneCaller, mode)
				alice := caller.jsonCommand("name", "Alice", "-s")
				// tmt runs under the fake codex runtime: a provider in its ancestry.
				who := caller.jsonCommand("whoami")
				// callerKind is Go's (#7421); the e2e case asserted the Go output and
				// the frozen native binary reports no caller kind.
				if kind, has := who["callerKind"]; w.executable == os.Getenv("TMT_GO_PARITY_NATIVE") && has || w.executable != os.Getenv("TMT_GO_PARITY_NATIVE") && kind != "agent" {
					t.Fatalf("callerKind %v", who)
				}
				delete(who, "callerKind")
				want := map[string]any{}
				for key, value := range alice {
					want[key] = value
				}
				want["interfaceKind"], want["sessionState"] = "container", "unknown"
				if !reflect.DeepEqual(who, want) {
					t.Fatalf("whoami %v, want %v", who, want)
				}
				requireSubset(t, caller.jsonCommand("whoami", "--context"), map[string]any{"bound": true, "id": alice["id"], "name": "Alice"})
				receiver := caller.jsonCommand("identity", "create", "Receiver")["identity"].(map[string]any)["id"].(string)
				queued := caller.jsonCommand("talk", "Receiver", "Independent caller", "--detach")
				if queued["status"] != "queued" {
					t.Fatalf("talk %v", queued)
				}
				attempts := w.rows("SELECT * FROM request_attempts")
				if len(attempts) != 1 {
					t.Fatalf("attempts %v", attempts)
				}
				requireSubset(t, attempts[0], map[string]any{"request_id": queued["requestId"], "originator_kind": "verified",
					"originator_identity_id": alice["id"], "recipient_identity_id": receiver, "message_text": "Independent caller"})
				if launch := caller.run("run", "Alice", "/bin/sh", "-c", "exit 17"); launch.ExitCode != 17 {
					t.Fatalf("run %+v", launch)
				}
				rows := w.rows("SELECT name, lifetime, retired_at_ms FROM identities WHERE id = " + sqlText(alice["id"].(string)))
				if !reflect.DeepEqual(rows, []map[string]any{{"name": "Alice", "lifetime": "saved", "retired_at_ms": nil}}) {
					t.Fatalf("Alice %v", rows)
				}
			})
		})
	}
}
