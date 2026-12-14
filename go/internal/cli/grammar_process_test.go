package cli

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

func (w *cliProcessWorld) brokenConfig() {
	w.t.Helper()
	if err := os.Mkdir(w.root, 0700); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(w.config, []byte("{broken configuration"), 0600); err != nil {
		w.t.Fatal(err)
	}
}

func TestMisplacedRunOptionsProcess(t *testing.T) {
	t.Parallel()
	forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		w.brokenConfig()
		unchanged := w.unchangedSandbox()
		for _, option := range []string{"-s", "--save", "--resume", "--help"} {
			got := w.run("run", "Alice", option)
			if got.ExitCode != 1 || !strings.Contains(string(got.Stderr), "TMT options go before the name") {
				t.Fatalf("%s: exit %d, %q", option, got.ExitCode, got.Stderr)
			}
			unchanged()
		}
	})
}

func TestCompletionReadOnlyProcess(t *testing.T) {
	t.Parallel()
	forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		w.brokenConfig()
		unchanged := w.unchangedSandbox()
		complete := func(want string, args ...string) {
			t.Helper()
			got := w.run(append([]string{"__complete", "--"}, args...)...)
			if got.ExitCode != 0 || len(got.Stderr) != 0 || string(got.Stdout) != want {
				t.Fatalf("%q: exit %d stdout %q stderr %q", args, got.ExitCode, got.Stdout, got.Stderr)
			}
		}
		const drivers = "claude\ncodex\nagy\npi\n"
		complete("identities\n"+drivers, "run", "")
		unchanged()
		w.createIdentity("Zulu")
		w.createIdentity("Alice Example")
		read := func() []byte {
			data, err := os.ReadFile(w.database)
			if err != nil {
				t.Fatal(err)
			}
			return data
		}
		before := read()
		const names = "identities\nAlice Example\nZulu\n"
		complete(names+drivers, "run", "")
		complete(names, "this", "")
		complete(names, "rm", "")
		complete(names, "talk", "Bob", "hello", "--identity", "")
		complete("identities\n", "run", "--resume", "")
		complete("command\n2\n", "run", "Alice Example", "claude", "--identity=literal")
		if !bytes.Equal(before, read()) {
			t.Fatal("completion rewrote database")
		}
	})
}

func TestScopedHelpProcess(t *testing.T) {
	t.Parallel()
	forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		w.brokenConfig()
		unchanged := w.unchangedSandbox()
		for _, command := range [][]string{{"talk"}, {"x", "listen"}, {"config", "set"}, {"name"}} {
			for _, args := range [][]string{append(command, "-h"), append(command, "--help"), append([]string{"help"}, command...)} {
				got := w.run(args...)
				if got.ExitCode != 0 || len(got.Stderr) != 0 || !strings.Contains(string(got.Stdout), "Usage: "+w.binary+" "+strings.Join(command, " ")) || !strings.Contains(string(got.Stdout), "--help") {
					t.Fatalf("%q: exit %d stdout %q stderr %q", args, got.ExitCode, got.Stdout, got.Stderr)
				}
				unchanged()
			}
		}
	})
}

func TestDiagnosticModeProcess(t *testing.T) {
	t.Parallel()
	forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		unchanged := w.unchangedSandbox()
		for _, args := range [][]string{
			{"--json", "help", "--timeout", "1s"}, {"--json", "--help", "--timeout", "1s"}, {"--json", "--version", "--timeout", "1s"},
			{"list", "--config", "/tmp/ignored.json", "--json"}, {"--config", "/tmp/ignored.json", "list", "--json"},
			{"list", "--timeout", "1s", "--json"}, {"--timeout", "1s", "list", "--json"},
			{"role", "show", "--timeout", "1s", "--json"}, {"--timeout", "1s", "role", "show", "--json"},
			{"list", "--identity", "caller", "--json"}, {"--identity", "caller", "talk", "peer", "hello", "--json"}, {"name", "--json"},
			{"talk", "peer", "--identity", "--json", "hello"}, {"talk", "peer", "--identity", "--json", "hello", "--nope"}, {"no-command", "talk", "peer", "--identity", "--json", "--nope"},
		} {
			w.commandError(1, "USAGE_ERROR", args...)
			unchanged()
		}
		for _, args := range [][]string{{"help", "--json"}, {"--json", "--help"}, {"--version", "--json"}, {"--json", "--version"}, {"__completion-script", "bash", "--json"}, {"learn", "--json"}} {
			w.commandError(1, "JSON_UNSUPPORTED", args...)
			unchanged()
		}
		for _, args := range [][]string{{"role", "set", "body", "--file=--json"}, {"list", "--", "--json", "extra"}, {"learn", "--config", "--json"}} {
			result := w.run(args...)
			if result.ExitCode != 1 || len(result.Stdout) != 0 || len(result.Stderr) == 0 {
				t.Fatalf("%q: exit %d stdout %q stderr %q", args, result.ExitCode, result.Stdout, result.Stderr)
			}
			unchanged()
		}
	})
}

func TestCorrectiveUsageProcess(t *testing.T) {
	t.Parallel()
	forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		unchanged := w.unchangedSandbox()
		args := []string{"role", "show", "--timeout", "1s"}
		human := w.run(args...)
		if human.ExitCode != 1 || len(human.Stdout) != 0 {
			t.Fatalf("human usage: exit %d stdout %q", human.ExitCode, human.Stdout)
		}
		machine := w.preflightError(1, "USAGE_ERROR", args...)
		for _, message := range []string{string(human.Stderr), machine} {
			if !strings.Contains(message, "Usage: "+w.binary+" role show") || !strings.Contains(message, w.binary+" help role show") {
				t.Fatalf("incorrect usage %q", message)
			}
		}
		unchanged()
	})
}

func TestFormerOutputFlagsProcess(t *testing.T) {
	t.Parallel()
	forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		unchanged := w.unchangedSandbox()
		for _, flag := range []string{"--verbose", "-v", "--debug"} {
			for _, args := range [][]string{{flag, "ls"}, {"ls", flag}, {"help", flag}, {"--version", flag}, {"identity", "create", "Agent", flag}, {"send", "peer", "message", "--detach", flag}} {
				human := w.run(args...)
				if human.ExitCode != 1 || len(human.Stdout) != 0 || !strings.Contains(string(human.Stderr), flag) {
					t.Fatalf("%q: exit %d stdout %q stderr %q", args, human.ExitCode, human.Stdout, human.Stderr)
				}
				unchanged()
				for _, argv := range [][]string{append([]string{"--json"}, args...), append(args, "--json")} {
					if got := w.commandError(1, "USAGE_ERROR", argv...); !strings.Contains(got, flag) {
						t.Fatalf("%q missing flag: %q", argv, got)
					}
					unchanged()
				}
			}
		}
		literal := w.run("identity", "create", "--json", "--", "--debug")
		if literal.ExitCode != 0 || jsonValue(t, literal.Stdout).(map[string]any)["identity"].(map[string]any)["name"] != "--debug" {
			t.Fatalf("literal: %q %q", literal.Stdout, literal.Stderr)
		}
		want := flavor.DevVersion + "\n"
		if w.executable == os.Getenv("TMT_GO_PARITY_NATIVE") {
			// The paired release reports its pinned version, not go/VERSION.
			data, err := os.ReadFile("../../test/parity/native-release.pins")
			if err != nil {
				t.Fatal(err)
			}
			want = ""
			for _, line := range strings.Split(string(data), "\n") {
				if fields := strings.Fields(line); len(fields) == 5 && fields[0] == "tmt" {
					want = strings.TrimPrefix(fields[1], "v") + "\n"
					break
				}
			}
			if want == "" {
				t.Fatal("missing tmt pin")
			}
		} else if w.binary == "tmt" {
			data, err := os.ReadFile("../../VERSION")
			if err != nil {
				t.Fatal(err)
			}
			want = string(data)
		}
		if version := w.run("--version"); version.ExitCode != 0 || string(version.Stdout) != want {
			t.Fatalf("version: %q, want %q", version.Stdout, want)
		}
	})
}

func TestDriverCallRefusalProcess(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		unchanged := w.unchangedSandbox()
		w.env[driverprotocol.CallEnv] = "1"
		for _, args := range [][]string{{"ls"}, {"room", "create", "Nested"}, {"identity", "create", "Nested"}} {
			w.preflightError(1, "DRIVER_CALL_REFUSED", args...)
			unchanged()
		}
		for _, args := range [][]string{{"--version"}, {"help", "ls"}} {
			if got := w.run(args...); got.ExitCode != 0 {
				t.Fatalf("%q: %q", args, got.Stderr)
			}
		}
		delete(w.env, driverprotocol.CallEnv)
		if got := w.run("ls", "--json"); got.ExitCode != 0 {
			t.Fatalf("after marker: %q %q", got.Stdout, got.Stderr)
		}
	})
}

func TestIrrelevantDeliveryFlagProcess(t *testing.T) {
	t.Parallel()
	forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		caller, server := w.paneCaller()
		pane := caller.env["TMUX_PANE"]
		before := caller.paneMarker(server, pane)
		w.preflightError(1, "USAGE_ERROR", "name", "NeverBound", "--timeout", "2")
		w.requireNoDatabase()
		if caller.paneMarker(server, pane) != before {
			t.Fatal("rejected option changed pane metadata")
		}
	})
}
