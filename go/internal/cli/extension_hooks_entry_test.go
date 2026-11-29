package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestExtensionHooksConsentMatchesNativeWithPrivateExecutable(t *testing.T) {
	fixture := t.TempDir()
	bin := filepath.Join(fixture, "bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(bin, "tmt-fixture")
	script := `#!/bin/sh
set -eu
[ "$#" = 3 ] && [ "$1" = __tmt-hooks ] && [ "$2" = 1 ] && [ "$3" = capabilities ] || exit 91
[ "$TMT_HOOK_DELIVERY" = 1 ] && [ "$TMT_HOME" = "$EXPECTED_HOOK_HOME" ] && [ -x "$TMT_EXECUTABLE" ] || exit 92
printf '%1024s' '' >&2
printf 'TMT-HOOKS/1\nlifecycle_observations_v1\ncontext_v1\n'
`
	if err := os.WriteFile(executable, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(fixture, "go-state")
	nativeRoot := filepath.Join(fixture, "native-state")
	userHome := filepath.Join(fixture, "user")
	privateTmux := filepath.Join(fixture, "tmux")
	for _, dir := range []string{userHome, privateTmux} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	searchPath := bin + ":/usr/bin:/bin"
	t.Setenv("HOME", userHome)
	t.Setenv("PATH", searchPath)
	t.Setenv("EXPECTED_HOOK_HOME", root)
	t.Setenv("TMT_HOME", filepath.Join(fixture, "foreign"))
	t.Setenv(flavor.EnvHome, root)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(fixture, "config"))
	native := os.Getenv("TMT_GO_PARITY_NATIVE")

	// Consent time is the only nondeterministic field for this shared fixture.
	timeField := regexp.MustCompile(`("consentedAtMs":\s*)[0-9]+`)
	normalizeTime := func(data []byte) []byte { return timeField.ReplaceAll(data, []byte("${1}0")) }
	run := func(status int, args ...string) {
		t.Helper()
		args = append([]string{"extension", "hooks"}, args...)
		var out, diag bytes.Buffer
		got := (application{}).run(t.Context(), args, &out, &diag)
		if got != status {
			t.Fatalf("Go %v exit %d, want %d: %s%s", args, got, status, out.Bytes(), diag.Bytes())
		}
		if native == "" {
			return
		}
		result, err := (process.Runner{}).Run(t.Context(), ports.ProcessSpec{
			Path: native, Args: args, Timeout: 8 * time.Second, MaxOut: 8 << 10,
			Env: []string{"HOME=" + userHome, "PATH=" + searchPath, "TMUX_TMPDIR=" + privateTmux,
				"TMT_HOME=" + nativeRoot, "EXPECTED_HOOK_HOME=" + nativeRoot},
		})
		if err != nil || result.ExitCode != status {
			t.Fatalf("native %v exit %d, want %d: %v %s%s", args, result.ExitCode, status, err, result.Stdout, result.Stderr)
		}
		var expectedJSON, actualJSON any
		actual, expected := normalizeTime(out.Bytes()), normalizeTime(result.Stdout)
		if len(args) == 3 && args[2] == "--json" {
			expected = bytes.ReplaceAll(expected, []byte("tmt extension hooks"), []byte(flavor.Binary+" extension hooks"))
		}
		decoded := json.Unmarshal(actual, &actualJSON) == nil && json.Unmarshal(expected, &expectedJSON) == nil
		if (decoded && !reflect.DeepEqual(actualJSON, expectedJSON)) ||
			(!decoded && !bytes.Equal(actual, expected)) || !bytes.Equal(diag.Bytes(), result.Stderr) {
			t.Fatalf("command %v\nGo: %s%s\nRust: %s%s", args, out.Bytes(), diag.Bytes(), result.Stdout, result.Stderr)
		}
	}
	run(1, "--json")
	run(0, "list", "--json")
	run(0, "disable", "fixture", "--json")
	if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("read and no-op created the root: %v", err)
	}
	run(1, "enable", "missing", "--json")
	run(0, "enable", "fixture", "--json")
	run(0, "ls")
	if native != "" {
		readConsent := func(dir string) []byte {
			t.Helper()
			body, err := os.ReadFile(filepath.Join(dir, "extension-hooks.json"))
			if err != nil {
				t.Fatal(err)
			}
			return normalizeTime(body)
		}
		if want, got := readConsent(nativeRoot), readConsent(root); !bytes.Equal(got, want) {
			t.Fatalf("published consent bytes\nGo: %s\nRust: %s", got, want)
		}
	}
	run(0, "disable", "fixture")
	run(0, "ls", "--json")
	if _, err := os.Stat(filepath.Join(root, flavor.DatabaseName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("hook consent command opened SQLite: %v", err)
	}
}
