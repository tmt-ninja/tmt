package cli

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOutsideFocusPreflight(t *testing.T) {
	t.Parallel()
	forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		for _, target := range []string{"auth-fix", "%2", "--client"} {
			w.preflightError(1, "HOST_UNSUPPORTED", "focus", target)
		}
		w.requireNoDatabase()
		w.preflightError(1, "USAGE_ERROR", "focus")
		w.preflightError(1, "USAGE_ERROR", "focus", "auth-fix", "--client")
	})
}

func TestOutsideRequiredIdentityPreflight(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"role", "show"}, {"role", "set", "must not write"}, {"role", "clear"}, {"identity", "show"},
		{"x", "list"}, {"x", "show", "missing-request"}, {"x", "ack", "missing-request", "--revision", "1"}, {"x", "ackall"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				w.requireNoDatabase()
				message := w.preflightError(1, "IDENTITY_REQUIRED", args...)
				if args[0] == "identity" {
					human := w.run(args...)
					if !strings.Contains(message, "identity show <name>") ||
						human.ExitCode != 1 || len(human.Stdout) != 0 || string(human.Stderr) != "error: An identity is required; use identity show <name> or run from a verified bound pane\n" {
						t.Fatalf("identity guidance %q, human %+v", message, human)
					}
				}
				w.requireNoDatabase()
				for _, suffix := range []string{"-wal", "-shm"} {
					if _, err := os.Lstat(w.database + suffix); !errors.Is(err, fs.ErrNotExist) {
						t.Fatalf("%s: %v", suffix, err)
					}
				}
			})
		})
	}
}

func TestOutsideContextReadOnly(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		w.calibrateTripwire()
		// Context may probe for an implicit caller. Only the probe log is
		// outside the read-only snapshot, as in the original process test.
		w.env["TMT_TEST_TMUX_LOG"] = filepath.Join(t.TempDir(), "probe.log")
		before := snapshotInstallFixture(t, w.sandbox)
		result := w.run("whoami", "--context", "--json")
		if result.ExitCode != 0 || len(result.Stderr) != 0 || len(result.Stdout) > 4096 || !maps.Equal(before, snapshotInstallFixture(t, w.sandbox)) {
			t.Fatalf("context failed or changed sandbox: %+v", result)
		}
		requireJSONEqual(t, "context", jsonValue(t, result.Stdout), map[string]any{"bound": false, "status": "unavailable"})
		human := w.run("whoami", "--context")
		if human.ExitCode != 0 || len(human.Stdout)+len(human.Stderr) != 0 || !maps.Equal(before, snapshotInstallFixture(t, w.sandbox)) {
			t.Fatalf("human context failed or changed sandbox: %+v", human)
		}
		if err := os.Mkdir(w.root, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(w.config, []byte("{invalid configuration"), 0600); err != nil {
			t.Fatal(err)
		}
		before = snapshotInstallFixture(t, w.sandbox)
		result = w.run("whoami", "--context", "--json")
		var body struct{ Bound *bool }
		if result.ExitCode != 0 || len(result.Stderr) != 0 || json.Unmarshal(result.Stdout, &body) != nil || body.Bound == nil || *body.Bound || !maps.Equal(before, snapshotInstallFixture(t, w.sandbox)) {
			t.Fatalf("malformed config context failed or changed sandbox: %+v", result)
		}
	})
}

func TestTalkAndCheckInvalidInputPreflight(t *testing.T) {
	t.Parallel()
	for _, local := range []bool{false, true} {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			w.calibrateTripwire()
			unchanged := func(code string, args ...string) {
				t.Helper()
				before := snapshotInstallFixture(t, w.sandbox)
				w.preflightError(1, code, args...)
				w.requireNoDatabase()
				if !maps.Equal(before, snapshotInstallFixture(t, w.sandbox)) {
					t.Fatalf("%q changed sandbox", args)
				}
			}
			config := w.config
			if local {
				config = filepath.Join(w.sandbox, w.binary+".json")
			} else {
				unchanged("USAGE_ERROR", "talk", "%14", "hello", "--timeout", "0")
				unchanged("USAGE_ERROR", "talk", "%14", "hello", "--delay", "-1")
			}
			if err := os.Mkdir(w.root, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(config, []byte("{ invalid config"), 0600); err != nil {
				t.Fatal(err)
			}
			unchanged("CONFIG_ERROR", "check", "%14")
			if !local {
				unchanged("CONFIG_ERROR", "talk", "%14", "hello")
			}
		})
	}
}

func TestLookupMissPreflight(t *testing.T) {
	t.Parallel()
	for _, command := range []string{"talk", "read"} {
		t.Run(command, func(t *testing.T) {
			forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				w.calibrateTripwire()
				for _, name := range []string{"NeverCreated", "invalid\nname", "bad\nname"} {
					args := []string{command, name}
					if command == "talk" {
						args = append(args, "hello")
					}
					w.preflightError(3, "NAME_NOT_FOUND", args...)
				}
				w.requireEmptyTables("identities", "request_responses", "request_attempts")
			})
		})
	}
}

func TestCheckRenamedInactivePreflight(t *testing.T) {
	t.Parallel()
	forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		for _, args := range [][]string{{"identity", "create", "Before", "--json"}, {"mv", "Before", "After", "--json"}} {
			if result := w.run(args...); result.ExitCode != 0 {
				t.Fatalf("%q: %+v", args, result)
			}
		}
		for name, want := range map[string]string{"Before": "Identity 'Before' was not found.", "After": "Identity 'After' is not active."} {
			message := w.preflightError(3, "NAME_NOT_FOUND", "check", name)
			human := w.run("check", name)
			if message != want || human.ExitCode != 3 || !strings.Contains(string(human.Stderr), strings.TrimSuffix(want, ".")) {
				t.Fatalf("%s: JSON %q, human %+v", name, message, human)
			}
		}
	})
}
