package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestListDetectedUsesExactPrivateSocket(t *testing.T) {
	server := tmuxtest.Start(t)
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	args := []string{"ls", "--detected", "--host", "tmux", "--socket", server.Socket, "--json"}
	inv, failure := parse(args)
	if failure != nil {
		t.Fatal(failure)
	}
	app := application{}
	got, ok := app.runBinding(t.Context(), root, inv).(bindingListReport)
	if !ok || got.detected == nil || len(got.detected.Sources) != 1 || len(got.detected.Candidates) != 0 {
		t.Fatalf("detected shell listing = %+v", got)
	}
	source := got.detected.Sources[0]
	if source.Host != "tmux" || source.Socket == nil || *source.Socket != server.Socket || source.Status != "ok" {
		t.Fatalf("detected selected source = %+v", source)
	}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); native != "" {
		result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
			Path: native, Args: args, Dir: world, Timeout: 8 * time.Second, MaxOut: 16 << 10,
			Env: append(tmuxtest.GuardEnv(), "HOME="+world, "TMT_HOME="+filepath.Join(world, "native-state"),
				"XDG_CONFIG_HOME="+filepath.Join(world, "config"), "PATH="+clitest.ToolPath),
		})
		var want map[string]any
		if err != nil || result.ExitCode != 0 || result.Truncated || len(result.Stderr) != 0 {
			t.Fatalf("native detected list = %+v (%v)", result, err)
		}
		if err := json.Unmarshal(result.Stdout, &want); err != nil {
			t.Fatalf("native detected JSON = %s (%v)", result.Stdout, err)
		}
		have := bindingTestJSON(t, got)
		for _, doc := range []map[string]any{have, want} {
			detected, ok := doc["detected"].(map[string]any)
			if !ok {
				t.Fatalf("expected detected document: %+v", doc)
			}
			delete(detected, "observedAtMs")
		}
		if !reflect.DeepEqual(have, want) {
			t.Fatalf("Go detected list = %+v, native = %+v", have, want)
		}
	}
}

func TestListDetectedMatchesNativeOnApprovedExternalHost(t *testing.T) {
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if native == "" {
		t.Skip("set TMT_GO_PARITY_NATIVE to a rebuilt native tmt")
	}
	world := t.TempDir()
	socket := filepath.Join(world, "external.sock")
	executable := filepath.Join(world, "tmt-driver-fake")
	pid := os.Getpid()
	script := fmt.Sprintf(`#!/bin/sh
set -eu
test -n "${TMT_DRIVER_CALL-}"
for op do :; done
cat >/dev/null
case "$op" in
capabilities) printf '%%s\n' '{"ok":{"protocols":[1],"kind":"host","name":"fake","version":"0.0.0-test","ops":["caller","server","resolve-target","snapshot","publish","clear","focus"],"paneId":{"prefix":"fake-"},"target":"f{n}","callerEnv":["FAKE_PANE_ID"],"conditionalPublish":true}}' ;;
caller) printf '%%s\n' '{"ok":{"pane":{"id":"fake-1","socket":%q,"shellPid":%d}}}' ;;
server) printf '%%s\n' '{"ok":{"server":{"socket":%q,"pid":%d,"startTime":"opaque"}}}' ;;
snapshot) printf '%%s\n' '{"ok":{"panes":[{"id":"fake-1","target":"f1","cwd":%q,"command":"fixture","agentName":"Ada","panePid":%d,"suggestedName":null,"marker":null}]}}' ;;
*) exit 4 ;;
esac
`, socket, pid, socket, pid, world, pid)
	if err := os.WriteFile(executable, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	nativeState := filepath.Join(world, "native-state")
	nativeEnv := append(tmuxtest.GuardEnv(), "HOME="+world, "TMT_HOME="+nativeState,
		"XDG_CONFIG_HOME="+filepath.Join(world, "config"), "PATH="+clitest.ToolPath, "FAKE_PANE_ID=f1")
	runNative := func(args ...string) map[string]any {
		t.Helper()
		result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
			Path: native, Args: append(args, "--json"), Dir: world, Env: nativeEnv,
			Timeout: 8 * time.Second, MaxOut: 16 << 10,
		})
		var doc map[string]any
		if err != nil || result.ExitCode != 0 || result.Truncated || len(result.Stderr) != 0 ||
			json.Unmarshal(result.Stdout, &doc) != nil {
			t.Fatalf("native %v = %+v (%v)", args, result, err)
		}
		return doc
	}
	runNative("driver", "install", executable, "--yes")
	approval, err := os.ReadFile(filepath.Join(nativeState, "drivers.json"))
	if err != nil {
		t.Fatal(err)
	}
	root := storagetest.Seed(t, filepath.Join(world, "go-state"))
	if err := os.WriteFile(filepath.Join(root.Dir, "drivers.json"), approval, 0600); err != nil {
		t.Fatal(err)
	}
	app := application{caller: callerSelector{lookup: func(key string) (string, bool) {
		if key == "FAKE_PANE_ID" {
			return "f1", true
		}
		return "", false
	}}}
	for _, scope := range [][]string{{"--host", "fake", "--socket", socket}, {"--host", "fake"}, nil} {
		args := append([]string{"ls", "--detected"}, scope...)
		inv, failure := parse(args)
		if failure != nil {
			t.Fatal(failure)
		}
		have := bindingTestJSON(t, app.runBinding(t.Context(), root, inv))
		want := runNative(args...)
		for _, doc := range []map[string]any{have, want} {
			scan, ok := doc["detected"].(map[string]any)
			if !ok {
				t.Fatalf("external %v has no detected document: %+v", scope, doc)
			}
			candidates, ok := scan["candidates"].([]any)
			if !ok || len(candidates) != 1 || candidates[0].(map[string]any)["pane"] != "fake-1" {
				t.Fatalf("external %v did not detect its agent: %+v", scope, scan)
			}
			delete(scan, "observedAtMs")
		}
		if !reflect.DeepEqual(have, want) {
			t.Fatalf("external %v Go = %+v, native = %+v", scope, have, want)
		}
	}
}

// Native binding_command/detected.rs keeps agent-like rows and suppresses
// only a known identity or an exact held host/socket/pane tuple.
func TestListDetectedFiltersAndRendersNativeRows(t *testing.T) {
	agent := "Ada"
	socket := "/tmp/agent host's.sock"
	makeRow := func(host, socket, pane, driver string) discoveryRow {
		return discoveryRow{Host: host, Socket: &socket, Pane: pane,
			location: discoveryLocation{host, socket, pane}, Runtime: map[string]any{"driver": discoveryOptional(driver)}}
	}
	held := makeRow("tmux", socket, "%1", "codex")
	other := makeRow("tmux", "/other.sock", "%1", "codex")
	other.Reason = discoveryOptional("stale_binding")
	adoptable := makeRow("tmux", socket, "%3", "")
	adoptable.Display.AgentName, adoptable.Adoptable, adoptable.Expect = &agent, true, discoveryOptional("expected")
	known := makeRow("tmux", socket, "%4", "claude")
	known.Identity = map[string]string{"name": "Worker"}
	shell := makeRow("tmux", socket, "%5", "")
	unknownDriver := makeRow("tmux", socket, "%6", "unknown")
	report := bindingListReport{bound: map[discoveryLocation]struct{}{held.location: {}}}
	scan := discoveryReport{Version: 1, Sources: []discoverySource{{Host: "tmux", Status: "ok"}},
		Candidates: []discoveryRow{held, other, adoptable, known, shell, unknownDriver}}
	got := report.withDetected(scan, invocation{}).(bindingListReport)
	if want := []discoveryRow{other, adoptable}; !reflect.DeepEqual(got.detected.Candidates, want) {
		t.Fatalf("detected rows = %+v, want %+v", got.detected.Candidates, want)
	}
	var human bytes.Buffer
	if err := got.Human(&human); err != nil {
		t.Fatal(err)
	}
	listed := human.String()
	for _, want := range []string{"No identities found.\n", "\nDETECTED 2\n", "stale_binding", "Ada",
		" add " + core.CommandWord("%3") + " <name> --expect expected --socket " + core.CommandWord(socket),
		"a changed pane refuses with PANE_CHANGED; run:"} {
		if !strings.Contains(listed, want) {
			t.Errorf("missing %q in %q", want, listed)
		}
	}
	if strings.Count(listed, " --expect ") != 1 {
		t.Fatalf("detected output should have one guarded add: %s", listed)
	}
}

func TestListDetectedCleanupPreservesMembersInPartialResult(t *testing.T) {
	_, member, _ := requestIdentitiesFixture()
	listing := bindingListReport{rows: []bindingPresence{{identity: member, presence: "offline"}}}
	failure := bindingFailure("CLEANUP_ERROR", "scan cleanup failed", 1)
	scan := failedDiscoveryScan(discoveryReport{Version: 1}, discoverySource{Host: "tmux"}, failure)
	got := listing.withDetected(scan, invocation{})
	var stdout, stderr bytes.Buffer
	app := application{}
	if status := app.presentBinding(t.Context(), home.Root{}, &stdout, &stderr, got, false); status != 1 ||
		!strings.Contains(stdout.String(), "Worker") ||
		!strings.Contains(stdout.String(), "DETECTED 0\n    tmux: unknown (cleanup_failed)\n") ||
		!strings.Contains(stderr.String(), "scan cleanup failed") {
		t.Fatalf("partial listing exit %d, stdout %q, stderr %q", status, &stdout, &stderr)
	}

	stdout.Reset()
	stderr.Reset()
	if status := app.presentBinding(t.Context(), home.Root{}, &stdout, &stderr, got, true); status != 1 || stderr.Len() != 0 {
		t.Fatalf("partial JSON exit %d, stdout %q, stderr %q", status, &stdout, &stderr)
	}
	var doc struct {
		Status     string
		Identities []bindingListDocument
		Detected   discoveryReport
		Error      map[string]string
	}
	if err := json.Unmarshal(stdout.Bytes(), &doc); err != nil || doc.Status != "partial" ||
		len(doc.Identities) != 1 || doc.Error["code"] != "CLEANUP_ERROR" ||
		!doc.Detected.Truncated || len(doc.Detected.Candidates) != 0 {
		t.Fatalf("partial JSON = %s (%v)", &stdout, err)
	}
}

func TestDiscoverAndMarkedOnPrivateTmux(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	server := tmuxtest.Start(t)
	caller := strings.TrimSpace(server.Run("display-message", "-p", "#{pane_id}"))
	peer := strings.TrimSpace(server.Run("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "t:", "cat"))
	pid := strings.TrimSpace(server.Run("display-message", "-p", "#{pid}"))
	world := t.TempDir()
	root := home.Root{Dir: world, Database: filepath.Join(world, home.DatabaseName)}
	claim := server.Socket + "," + pid + ",0"
	app := application{caller: callerSelector{lookup: func(k string) (string, bool) {
		return claim, k == "TMUX"
	}}}
	run := func(args ...string) output.Report {
		t.Helper()
		inv, failure := parse(append(args, "--json"))
		if failure != nil {
			t.Fatalf("parse %v: %+v", args, failure)
		}
		if args[0] == "marked" {
			return app.runMarked(t.Context(), root, inv)
		}
		return app.runDiscover(t.Context(), root, inv)
	}
	fails := func(result output.Report, status int, code string) *output.Failure {
		t.Helper()
		failure, ok := result.(*output.Failure)
		if !ok || failure.Status != status || failure.Code != code {
			t.Fatalf("want %s/%d, got %#v", code, status, result.JSON())
		}
		return failure
	}
	failure := fails(run("marked", "Missing"), 3, "MARKED_PANE_NOT_FOUND")
	if failure.Message != "No marked pane was found on the selected tmux server." ||
		failure.Suggestion != "Mark the intended pane in tmux, then retry." {
		t.Fatalf("unexpected missing-mark diagnostic: %+v", failure)
	}
	find := func(report discoveryReport, pane string) discoveryRow {
		t.Helper()
		for _, row := range report.Candidates {
			if row.Pane == pane {
				return row
			}
		}
		t.Fatalf("missing pane %s in %+v", pane, report)
		return discoveryRow{}
	}
	initial := run("discover", "--socket", server.Socket).(discoveryReport)
	if initial.Version != 1 || initial.Truncated || initial.Sources[0].Status != "ok" || len(initial.Candidates) != 2 {
		t.Fatalf("initial inventory: %+v", initial)
	}
	for _, candidate := range initial.Candidates {
		if candidate.State != "unknown" || candidate.Identity != nil || !candidate.Adoptable ||
			candidate.Expect == nil || len(*candidate.Expect) != 64 {
			t.Fatalf("unmarked row: %+v", candidate)
		}
	}
	if _, err := os.Stat(root.Database); !os.IsNotExist(err) {
		t.Fatalf("read-only commands created state: %v", err)
	}
	if got := strings.TrimSpace(server.Run("show-options", "-svq", tmux.ServerIDOption)); got != "" {
		t.Fatalf("discovery initialized the private server ID")
	}

	foreign := tmuxtest.Start(t)
	foreignPane := strings.TrimSpace(foreign.Run("display-message", "-p", "#{pane_id}"))
	foreign.Run("select-pane", "-t", foreignPane, "-m")
	server.Run("select-pane", "-t", peer, "-m")
	fails(run("marked", "bad\x7f"), 1, "INVALID_NAME")
	first := bindingTestJSON(t, run("marked", "Reviewer"))
	if first["bound"] != true || first["pane"] != peer || first["lifetime"] != "temporary" {
		t.Fatalf("marked selection: %+v", first)
	}
	if metadata := strings.TrimSpace(foreign.Run("show-options", "-pqv", "-t", foreignPane, tmux.AgentOption)); metadata != "" {
		t.Fatalf("marked wrote metadata to the unselected server")
	}
	saved := bindingTestJSON(t, run("marked", "Reviewer", "--save"))
	if saved["id"] != first["id"] || saved["pane"] != peer || saved["lifetime"] != "saved" {
		t.Fatalf("marked promotion: %+v", saved)
	}
	fails(run("marked", "Other"), 5, "PANE_ALREADY_BOUND")
	if mark := strings.TrimSpace(server.Run("list-panes", "-a", "-f", "#{pane_marked}", "-F", "#{pane_id}")); mark != peer {
		t.Fatalf("marked cleared or moved the mark: %q", mark)
	}
	server.Run("select-pane", "-t", caller, "-m")
	fails(run("marked", "Reviewer"), 5, "NAME_ALREADY_ACTIVE")

	after := run("discover", "--host", "tmux", "--socket", server.Socket).(discoveryReport)
	known := find(after, peer)
	oldUnbound, newUnbound := find(initial, caller), find(after, caller)
	if known.State != "known" || known.Identity == nil || !known.Adoptable || newUnbound.Expect == nil ||
		*newUnbound.Expect != *oldUnbound.Expect {
		t.Fatalf("ownership annotation or server initialization fence: %+v, %+v", known, newUnbound)
	}
	claim = server.Socket + ".missing," + pid + ",0"
	fails(run("marked", "Elsewhere"), 1, "RECONCILIATION_FAILED")
	offline := run("discover", "--socket", server.Socket+".missing").(discoveryReport)
	if len(offline.Candidates) != 0 || !offline.Truncated || offline.Sources[0].Status != "offline" ||
		offline.Sources[0].Reason == nil || *offline.Sources[0].Reason != "Could not execute tmux operation (tmux exit 1)." {
		t.Fatalf("unavailable source: %+v", offline)
	}
}

func writeAdmittedGrammarFixture(t *testing.T, world string) string {
	t.Helper()
	driver := filepath.Join(world, "fixture-driver")
	if err := os.WriteFile(driver, []byte(`#!/bin/sh
[ "$1/$2/$3" = "__tmt-driver/1/capabilities" ] && [ "$TMT_DRIVER_CALL" = 1 ] || exit 93
printf '%s\n' '{"ok":{"protocols":[1],"kind":"host","name":"fixture","version":"0.1","ops":["server","resolve-target","snapshot"],"paneId":{"prefix":"fixture_"},"target":"fx{n}"}}'
`), 0700); err != nil {
		t.Fatal(err)
	}
	return driver
}

func TestCLIAdmittedGrammarMatchesNative(t *testing.T) {
	world := t.TempDir()
	goBinary := filepath.Join(world, flavor.Binary)
	buildPrivateFixture(t, t.Context(), goBinary, "../../cmd/tmt-go")
	driver := writeAdmittedGrammarFixture(t, world)
	for _, arm := range []struct{ name, binary, rootKey string }{
		{"go", goBinary, flavor.EnvHome},
		{"native", os.Getenv("TMT_GO_PARITY_NATIVE"), "TMT_HOME"},
	} {
		if arm.name == "native" && (!flavor.NativeCompatible || arm.binary == "") {
			continue
		}
		t.Run(arm.name, func(t *testing.T) {
			private := t.TempDir()
			root := storagetest.Seed(t, filepath.Join(private, "state"))
			server := tmuxtest.Start(t)
			pane := strings.TrimSpace(server.Run("display-message", "-p", "#{pane_id}"))
			pid := strings.TrimSpace(server.Run("display-message", "-p", "#{pid}"))
			server.Run("select-pane", "-t", pane, "-m")
			run := func(status int, args ...string) map[string]any {
				t.Helper()
				cmd := exec.CommandContext(t.Context(), arm.binary, append(args, "--json")...)
				cmd.Dir = private
				cmd.Env = append(tmuxtest.GuardEnv(), "HOME="+private, "XDG_CONFIG_HOME="+filepath.Join(private, "config"),
					arm.rootKey+"="+root.Dir, "PATH="+clitest.ToolPath, "TMUX="+server.Socket+","+pid+",0", "TMUX_PANE="+pane)
				var stdout, stderr bytes.Buffer
				cmd.Stdout, cmd.Stderr = &stdout, &stderr
				err := clitest.Run(cmd)
				var exit *exec.ExitError
				if status == 0 && err != nil || status != 0 && (!errors.As(err, &exit) || exit.ExitCode() != status) {
					t.Fatalf("%v: %v, stdout %s, stderr %s", args, err, &stdout, &stderr)
				}
				var doc map[string]any
				if err := json.Unmarshal(stdout.Bytes(), &doc); err != nil {
					t.Fatalf("%v: %v, stdout %s, stderr %s", args, err, &stdout, &stderr)
				}
				return doc
			}
			run(0, "identity", "create", "fx1")
			before := run(0, "identity", "show", "fx1")
			run(0, "driver", "install", driver, "--yes")
			for _, name := range []string{"fx2", "fx1"} {
				refused := run(1, "marked", name)
				failure, _ := refused["error"].(map[string]any)
				if failure["code"] != "INVALID_NAME" {
					t.Fatalf("marked %s: %+v", name, refused)
				}
			}
			for _, target := range []string{pane, "fixture_1"} {
				// The unusable digest and capabilities-only driver cannot prove a
				// candidate. The name must be refused before either is used.
				refused := run(1, "add", target, "fx2", "--expect", strings.Repeat("0", 64), "--socket", server.Socket)
				failure, _ := refused["error"].(map[string]any)
				if refused["status"] != "refused" || refused["pane"] != target || failure["code"] != "USAGE_ERROR" ||
					failure["message"] != core.ErrNamePaneTarget.Error() {
					t.Fatalf("guarded add %s: %+v", target, refused)
				}
			}
			run(0, "identity", "create", "Sender")
			report := run(0, "talk", "fx1", "legacy name is an inbox target", "--identity", "Sender", "--detach")
			legacy, _ := before["identity"].(map[string]any)
			if report["status"] != "queued" || report["recipientIdentityId"] != legacy["id"] ||
				report["pane"] != nil || legacy["id"] == nil {
				t.Fatalf("talk selected the wrong target: report %+v, identity %+v", report, legacy)
			}
			if after := run(0, "identity", "show", "fx1"); !reflect.DeepEqual(before, after) {
				t.Fatalf("legacy identity changed: before %+v, after %+v", before, after)
			}
			if marker := strings.TrimSpace(server.Run("show-options", "-pqv", "-t", pane, tmux.AgentOption)); marker != "" {
				t.Fatalf("refused marked command published %q", marker)
			}
		})
	}
}

type publishMarkedHost struct {
	tmux.Client
	beforePublish func()
}

func (h publishMarkedHost) PublishBinding(ctx context.Context, target core.Binding, identity core.Identity) (bool, error) {
	h.beforePublish()
	return h.Client.PublishBinding(ctx, target, identity)
}

func TestMarkedKeepsFrozenPaneAcrossMarkMoveAndRefusesVanishedPane(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	server := tmuxtest.Start(t)
	first := strings.TrimSpace(server.Run("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "t:", "/bin/cat", "-"))
	second := strings.TrimSpace(server.Run("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "t:", "/bin/cat", "-"))
	b := newBindingCLI(bindingCommandStore(t), nil)
	host := b.host.(tmux.Client)
	// Killing the private server closes its clients before its pane children
	// have finished exiting. In particular, a login shell may still save
	// history in the private HOME that TempDir is about to remove.
	observer := runtime.Observer{Process: host.Process}
	var children []runtime.Incarnation
	for _, field := range strings.Fields(server.Run("list-panes", "-a", "-F", "#{pane_pid}")) {
		pid, err := strconv.Atoi(field)
		if err != nil {
			t.Fatalf("bad private pane PID %q: %v", field, err)
		}
		got, err := observer.Observe(t.Context(), pid)
		if err != nil || got.State != runtime.Alive || !got.Incarnation.Valid() {
			t.Fatalf("could not pin private pane PID %d: %+v, %v", pid, got, err)
		}
		children = append(children, got.Incarnation)
	}
	if len(children) != 3 {
		t.Fatalf("expected three private pane processes, got %d", len(children))
	}
	t.Cleanup(func() {
		server.Run("kill-server")
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 5*time.Second)
		defer cancel()
		waitForPrivateFake(t, ctx, func() (bool, error) {
			for _, child := range children {
				got, err := observer.Observe(ctx, child.PID)
				if err != nil || got.Match(child) != runtime.Gone {
					return false, err
				}
			}
			return true, nil
		})
	})

	bind := func(pane, name string, mutate func()) (bindingEntry, *output.Failure) {
		t.Helper()
		mark := strings.TrimSpace(server.Run("list-panes", "-a", "-f", "#{pane_marked}", "-F", "#{pane_id}"))
		if mark != pane {
			server.Run("select-pane", "-t", pane, "-m")
		}
		frozen, err := host.MarkedPane(t.Context(), server.Socket)
		if err != nil || frozen == nil {
			t.Fatalf("mark %s: %+v, %v", pane, frozen, err)
		}
		validated, err := core.ValidateName(name)
		if err != nil {
			t.Fatal(err)
		}
		b.host = publishMarkedHost{host, mutate}
		return b.bind(t.Context(), frozen.Pane, callerClaim{serverPID: frozen.Server.PID}, bindingSelection{name: validated, frozen: frozen})
	}
	entry, failure := bind(first, "Frozen", func() { server.Run("select-pane", "-t", second, "-m") })
	if failure != nil || entry.binding == nil || entry.binding.PaneID != first {
		t.Fatalf("moved mark changed target: %+v, %+v", entry, failure)
	}
	_, failure = bind(second, "Vanished", func() { server.Run("kill-pane", "-t", second) })
	if failure == nil || failure.Code != "RECONCILIATION_FAILED" {
		t.Fatalf("vanishing pane was bound: %+v", failure)
	}
	err := b.store.Read(t.Context(), func(tx ports.StoreTx) error {
		entries, err := tx.Bindings().List()
		if err == nil && (len(entries) != 1 || entries[0].PaneID != first) {
			t.Errorf("unexpected durable bindings: %+v", entries)
		}
		if err != nil {
			return err
		}
		vanished, err := tx.Identities().FindByCanonicalName("vanished")
		if err == nil && vanished == nil {
			t.Error("a failed publication discarded the active identity")
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestDiscoveryDigestMatchesSharedNativeVectors(t *testing.T) {
	type fields struct {
		Name, Host, Socket, ServerStartTime, ServerStartIdentity, ServerID string
		Pane, PaneStartIdentity, Runtime, Expect                           string
		ServerPID, PanePID                                                 uint64
		Marker                                                             *core.BindingMarker
	}
	type vectorBlock struct {
		Base            json.RawMessage
		Vectors         []json.RawMessage
		ExternalVectors *vectorBlock
	}
	var fixture struct{ DigestFence vectorBlock }
	raw, err := os.ReadFile("../../../contracts/discovery-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	if fixture.DigestFence.ExternalVectors == nil || len(fixture.DigestFence.Vectors) == 0 ||
		len(fixture.DigestFence.ExternalVectors.Vectors) == 0 {
		t.Fatal("missing native discovery digest vectors")
	}
	for _, block := range []vectorBlock{fixture.DigestFence, *fixture.DigestFence.ExternalVectors} {
		for _, raw := range block.Vectors {
			var v fields
			if err := json.Unmarshal(block.Base, &v); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(raw, &v); err != nil {
				t.Fatal(err)
			}
			fence := discoveryFence{
				server:        core.ServerEvidence{Host: v.Host, Socket: v.Socket, StartTime: v.ServerStartTime, ID: v.ServerID},
				serverProcess: core.ProcessIncarnation{PID: v.ServerPID, StartIdentity: v.ServerStartIdentity},
				process:       core.ProcessIncarnation{PID: v.PanePID, StartIdentity: v.PaneStartIdentity}, marker: v.Marker}
			if got := discoveryDigest(fence, v.Pane, v.Runtime); got != v.Expect {
				t.Errorf("%s: digest = %s, want %s", v.Name, got, v.Expect)
			}
		}
	}
}

func TestDiscoveryDriverMatchesNativeHints(t *testing.T) {
	for _, tc := range []struct{ command, want string }{
		{"/fixture/bin/cursor-agent", "cursor-agent"}, {"cursor-agent --print", "cursor-agent"},
		{"/fixture/bin/cursor-agent-server", ""}, {"agent", ""},
		{"/fixture/bin/codex", "codex"}, {"claude --resume", "claude"},
		{"pi --model example", "pi"}, {"muse CLAUDE", "claude"},
	} {
		if got := discoveryDriver(tc.command); got != tc.want {
			t.Errorf("%q: hint %q, want %q", tc.command, got, tc.want)
		}
	}
}

// Native discovery::guarded_candidate admits only the exact observed fence
// and never initializes SQLite or tmux metadata during admission.
func TestGuardedTmuxAddPreflightUsesExactReadOnlyFence(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	server := tmuxtest.Start(t)
	pane := strings.TrimSpace(server.Run("display-message", "-p", "#{pane_id}"))
	world := t.TempDir()
	state := filepath.Join(world, "go-state")
	root := home.Root{Dir: state, Database: filepath.Join(state, home.DatabaseName)}
	app := application{}
	inv, problem := parse([]string{"discover", "--socket", server.Socket, "--json"})
	if problem != nil {
		t.Fatal(problem)
	}
	report := app.runDiscover(t.Context(), root, inv).(discoveryReport)
	if len(report.Candidates) != 1 || report.Candidates[0].Pane != pane || report.Candidates[0].Expect == nil {
		t.Fatalf("inventory = %+v", report)
	}
	expect := *report.Candidates[0].Expect
	b := newBindingCLI(nil, nil)
	frozen, failure := b.guardedTmuxCandidate(t.Context(), root, pane, server.Socket, expect)
	if failure != nil || frozen == nil || frozen.Pane.PaneID != pane ||
		frozen.Pane.Server != server.Socket || frozen.Server.ID != "" {
		t.Fatalf("current fence = %+v, %+v", frozen, failure)
	}
	if wrong, failure := b.guardedTmuxCandidate(t.Context(), root, "%999999", server.Socket, expect); wrong != nil || failure == nil || failure.Code != "PANE_CHANGED" {
		t.Fatalf("different pane = %+v, %+v", wrong, failure)
	}
	stale := []string{"add", pane, "new identity", "--socket", server.Socket, "--expect", strings.Repeat("0", 64), "--save", "--json"}
	refused, problem := parse(stale)
	if problem != nil {
		t.Fatal(problem)
	}
	result := app.runBinding(t.Context(), root, refused)
	goDoc := bindingTestJSON(t, result)
	if result.ExitStatus() != 3 || goDoc["status"] != "refused" || goDoc["pane"] != pane ||
		goDoc["error"].(map[string]any)["code"] != "PANE_CHANGED" {
		t.Fatalf("stale add = %d, %+v", result.ExitStatus(), goDoc)
	}
	if _, err := os.Stat(root.Dir); !os.IsNotExist(err) {
		t.Fatalf("preflight provisioned the Go root: %v", err)
	}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); native != "" {
		if !filepath.IsAbs(native) {
			t.Fatal("native parity binary must be absolute")
		}
		nativeState := filepath.Join(world, "native-state")
		bin := filepath.Join(world, "bin")
		if err := os.Mkdir(bin, 0700); err != nil {
			t.Fatal(err)
		}
		tmuxPath, err := exec.LookPath("tmux")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(tmuxPath, filepath.Join(bin, "tmux")); err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(t.Context(), native, stale...)
		cmd.Dir = world
		cmd.Env = append(tmuxtest.GuardEnv(), "HOME="+world, "TMT_HOME="+nativeState,
			"XDG_CONFIG_HOME="+filepath.Join(world, "config"), "PATH="+bin+":/usr/bin:/bin")
		out, err := clitest.Output(cmd)
		if status, ok := err.(*exec.ExitError); !ok || status.ExitCode() != 3 {
			t.Fatalf("native stale add = %v, %s", err, out)
		}
		var nativeDoc map[string]any
		if err := json.Unmarshal(out, &nativeDoc); err != nil || !reflect.DeepEqual(nativeDoc, goDoc) {
			t.Fatalf("native stale add = %+v, Go = %+v, %v", nativeDoc, goDoc, err)
		}
		scan := exec.CommandContext(t.Context(), native, "discover", "--socket", server.Socket, "--json")
		scan.Dir, scan.Env = cmd.Dir, cmd.Env
		body, err := clitest.Output(scan)
		var nativeInventory discoveryReport
		if err != nil || json.Unmarshal(body, &nativeInventory) != nil || len(nativeInventory.Candidates) != 1 ||
			nativeInventory.Candidates[0].Expect == nil || *nativeInventory.Candidates[0].Expect != expect {
			t.Fatalf("native expectation differs from %q: %v, %s", expect, err, body)
		}
		if _, err := os.Stat(nativeState); !os.IsNotExist(err) {
			t.Fatalf("native provisioned the root on read-only admission: %v", err)
		}
	}
	for _, option := range []string{tmux.ServerIDOption, "@tmt.server-id"} {
		if value := strings.TrimSpace(server.Run("show-options", "-svq", option)); value != "" {
			t.Fatalf("preflight initialized server option %s = %q", option, value)
		}
	}
	for _, option := range []string{tmux.AgentOption, "@tmt.agent"} {
		if value := strings.TrimSpace(server.Run("show-options", "-pqv", "-t", pane, option)); value != "" {
			t.Fatalf("preflight initialized pane option %s = %q", option, value)
		}
	}
}

func TestGuardedAddValidatesSelectorsBeforeAdmission(t *testing.T) {
	digest := strings.Repeat("a", 64)
	for _, args := range [][]string{
		{"add", "%3", "worker", "--expect", "bad"},
		{"add", "%3", "worker", "--expect", strings.ToUpper(digest)},
		{"add", "window:1", "worker", "--expect", digest},
		{"add", "%3", "--identity", "worker", "--expect", digest},
		{"add", "%3", "bad\x7f", "--expect", digest},
	} {
		if _, failure := parse(args); failure == nil || failure.Code != "USAGE_ERROR" {
			t.Fatalf("parse %q = %+v", args, failure)
		}
	}
	if _, failure := parse([]string{"add", "term_7", "worker", "--expect", digest}); failure != nil {
		t.Fatalf("external pane shape rejected before host selection: %v", failure)
	}
}

func TestGuardedTmuxAdoptionMatchesNativeOnPrivateServers(t *testing.T) {
	world := t.TempDir()
	t.Setenv("HOME", world)
	type command func(...string) (map[string]any, int)
	run := func(server *tmuxtest.Server, call command, idOption string) []map[string]any {
		t.Helper()
		first := strings.TrimSpace(server.Run("display-message", "-p", "#{pane_id}"))
		second := strings.TrimSpace(server.Run("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "t:", "/bin/cat", "-"))
		scan := func(pane string) string {
			t.Helper()
			doc, status := call("discover", "--socket", server.Socket)
			if status != 0 {
				t.Fatalf("discover = %d, %+v", status, doc)
			}
			for _, raw := range doc["candidates"].([]any) {
				row := raw.(map[string]any)
				if row["pane"] == pane && row["adoptable"] == true {
					return row["expect"].(string)
				}
			}
			t.Fatalf("not adoptable: %s in %+v", pane, doc)
			return ""
		}
		created, status := call("identity", "create", "existing worker")
		if status != 0 {
			t.Fatalf("create = %d, %+v", status, created)
		}
		id := created["identity"].(map[string]any)["id"].(string)
		firstExpect, secondExpect := scan(first), scan(second)
		add := func(pane, expect string, selector ...string) (map[string]any, int) {
			t.Helper()
			return call(append([]string{"add", pane, "--socket", server.Socket, "--expect", expect}, selector...)...)
		}
		refused, status := add(first, firstExpect, "EXISTING WORKER")
		if status != 5 || refused["status"] != "refused" || refused["error"].(map[string]any)["code"] != "NAME_ALREADY_ACTIVE" {
			t.Fatalf("name reuse = %d, %+v", status, refused)
		}
		if got := strings.TrimSpace(server.Run("show-options", "-svq", idOption)); got != "" {
			t.Fatalf("name refusal initialized server identity: %q", got)
		}
		bound, status := add(first, firstExpect, "--identity", id)
		if status != 0 || bound["status"] != "bound" || bound["id"] != id {
			t.Fatalf("bound existing = %d, %+v", status, bound)
		}
		other, status := add(second, secondExpect, "second worker", "--save")
		if status != 0 || other["status"] != "bound" || other["lifetime"] != "saved" || other["id"] == id {
			t.Fatalf("bound other = %d, %+v", status, other)
		}
		secondRepeat, status := add(second, scan(second), "--identity", other["id"].(string))
		if status != 0 || secondRepeat["status"] != "already_bound" || secondRepeat["id"] != other["id"] {
			t.Fatalf("second durable binding = %d, %+v", status, secondRepeat)
		}
		repeat, status := add(first, scan(first), "--identity", id)
		if status != 0 || repeat["status"] != "already_bound" || repeat["id"] != id {
			t.Fatalf("repeat = %d, %+v", status, repeat)
		}
		stale, status := add(first, firstExpect, "--identity", id)
		if status != 3 || stale["status"] != "refused" || stale["error"].(map[string]any)["code"] != "PANE_CHANGED" {
			t.Fatalf("stale = %d, %+v", status, stale)
		}
		for _, report := range []map[string]any{bound, other, repeat} {
			delete(report, "id")
		}
		return []map[string]any{refused, bound, other, repeat, stale}
	}

	local := tmuxtest.Start(t)
	root := storagetest.Seed(t, filepath.Join(world, "go-state"))
	app := application{}
	got := run(local, func(args ...string) (map[string]any, int) {
		inv, failure := parse(append(args, "--json"))
		if failure != nil {
			t.Fatal(failure)
		}
		var report output.Report
		switch args[0] {
		case "discover":
			report = app.runDiscover(t.Context(), root, inv)
		case "identity":
			report = app.runIdentity(t.Context(), root, inv)
		default:
			report = app.runBinding(t.Context(), root, inv)
		}
		return bindingTestJSON(t, report), report.ExitStatus()
	}, tmux.ServerIDOption)
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); native != "" {
		if !filepath.IsAbs(native) {
			t.Fatal("native parity binary must be absolute")
		}
		peer := tmuxtest.Start(t)
		bin := filepath.Join(world, "bin")
		if err := os.Mkdir(bin, 0700); err != nil {
			t.Fatal(err)
		}
		tmuxPath, err := exec.LookPath("tmux")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(tmuxPath, filepath.Join(bin, "tmux")); err != nil {
			t.Fatal(err)
		}
		want := run(peer, func(args ...string) (map[string]any, int) {
			cmd := exec.CommandContext(t.Context(), native, append(args, "--json")...)
			cmd.Dir = world
			cmd.Env = append(tmuxtest.GuardEnv(), "HOME="+world, "TMT_HOME="+filepath.Join(world, "native-state"),
				"XDG_CONFIG_HOME="+filepath.Join(world, "config"), "PATH="+bin+":/usr/bin:/bin")
			out, err := clitest.Output(cmd)
			exit := 0
			if status, ok := err.(*exec.ExitError); ok {
				exit = status.ExitCode()
			} else if err != nil {
				t.Fatal(err)
			}
			var doc map[string]any
			if err := json.Unmarshal(out, &doc); err != nil {
				t.Fatalf("native %v = %d, %s, %v", args, exit, out, err)
			}
			return doc, exit
		}, "@tmt.server-id")
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("adoption reports differ:\nGo:     %+v\nNative: %+v", got, want)
		}
	}
}

func TestGuardedTmuxServerIDWriteRefusesChangedCoordinates(t *testing.T) {
	server := tmuxtest.Start(t)
	pane := strings.TrimSpace(server.Run("display-message", "-p", "#{pane_id}"))
	client, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	scan, err := client.Discover(t.Context(), server.Socket, pane)
	if err != nil || len(scan.Candidates) != 1 {
		t.Fatalf("discover = %+v, %v", scan, err)
	}
	changed := scan.Candidates[0]
	changed.Server.PID++
	if id, err := client.EnsureServerIDForPane(t.Context(), changed); id != "" || err == nil {
		t.Fatalf("guarded initialization accepted another server: %q, %v", id, err)
	}
	if got := strings.TrimSpace(server.Run("show-options", "-svq", tmux.ServerIDOption)); got != "" {
		t.Fatalf("refusal initialized an incorrect server: %q", got)
	}
}

type guardedDriftHost struct {
	tmux.Client
	reads int
}

func (h *guardedDriftHost) Discover(ctx context.Context, socket, pane string) (tmux.DiscoveryObservation, error) {
	observed, err := h.Client.Discover(ctx, socket, pane)
	h.reads++
	if h.reads == 4 && len(observed.Candidates) == 1 {
		observed.Candidates[0].Command = "codex"
	}
	return observed, err
}

func TestGuardedTmuxAdoptionCompensatesDriftBeforePublication(t *testing.T) {
	server := tmuxtest.Start(t)
	pane := strings.TrimSpace(server.Run("display-message", "-p", "#{pane_id}"))
	b := newBindingCLI(bindingCommandStore(t), nil)
	client := b.host.(tmux.Client)
	observed, err := client.Discover(t.Context(), server.Socket, pane)
	if err != nil || len(observed.Candidates) != 1 {
		t.Fatalf("discover = %+v, %v", observed, err)
	}
	frozen := observed.Candidates[0]
	fence := tmuxDiscoveryCandidate(frozen).fence
	expected := discoveryDigest(fence, pane, discoveryDriver(frozen.Command))
	name, err := core.ValidateName("partial worker")
	if err != nil {
		t.Fatal(err)
	}
	b.host = &guardedDriftHost{Client: client}
	_, already, partial, failure := b.bindGuardedTmux(t.Context(), frozen, bindingSelection{name: name, guardedName: true, save: true}, expected)
	if already || !partial || failure == nil || failure.Code != "PANE_CHANGED" {
		t.Fatalf("late drift = already=%t partial=%t, failure=%+v", already, partial, failure)
	}
	if got := strings.TrimSpace(server.Run("show-options", "-pqv", "-t", pane, tmux.AgentOption)); got != "" {
		t.Fatalf("late drift published a marker: %q", got)
	}
	err = b.store.Read(t.Context(), func(tx ports.StoreTx) error {
		identity, err := tx.Identities().FindByCanonicalName(name.CanonicalName())
		if err != nil || identity == nil {
			t.Fatalf("created identity = %+v, %v", identity, err)
		}
		binding, err := tx.Bindings().FindByIdentity(identity.ID)
		if err != nil || binding != nil {
			t.Fatalf("binding = %+v, %v", binding, err)
		}
		reservation, err := tx.Bindings().FindReservationByIdentity(identity.ID)
		if err != nil || reservation != nil {
			t.Fatalf("reservation = %+v, %v", reservation, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
