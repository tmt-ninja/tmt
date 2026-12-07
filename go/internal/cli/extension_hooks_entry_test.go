package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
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
	// Each runtime names its own state root in a message; nothing else differs.
	normalizeTime := func(data []byte) []byte {
		data = bytes.ReplaceAll(bytes.ReplaceAll(data, []byte(nativeRoot), []byte("<root>")), []byte(root), []byte("<root>"))
		return timeField.ReplaceAll(data, []byte("${1}0"))
	}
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
		result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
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
			(!decoded && !bytes.Equal(actual, expected)) || !bytes.Equal(normalizeTime(diag.Bytes()), normalizeTime(result.Stderr)) {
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

	// Refusals at enable time, native extension_hooks.rs: verify_ownership
	// (:292), the probe's protocol and capability answer (:314-348) and its
	// deadline (:80 Unanswered, #2352: a slow first start is retryable, never
	// incompatible). The TypeScript case asserts their codes; here the whole
	// reply is compared. None may create settings or a lock
	// (tests.rs missing_disable_and_failed_probe_create_no_settings_or_lock).
	rewrite := func(body string) {
		t.Helper()
		if err := os.WriteFile(executable, []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	mode := func(path string, perm os.FileMode) {
		t.Helper()
		if err := os.Chmod(path, perm); err != nil {
			t.Fatal(err)
		}
	}
	answering := func(capabilities string) string {
		return "#!/bin/sh\nprintf '" + capabilities + "'\n"
	}
	mode(executable, 0770)
	run(1, "enable", "fixture", "--json")
	mode(executable, 0700)
	mode(bin, 0777)
	run(1, "enable", "fixture", "--json")
	mode(bin, 0700)
	rewrite(answering(`TMT-HOOKS/2\nlifecycle_observations_v1\n`))
	run(1, "enable", "fixture", "--json")
	rewrite(answering(`TMT-HOOKS/1\nsomething_else_v1\n`))
	run(1, "enable", "fixture", "--json")
	rewrite("#!/bin/sh\nexec /bin/sleep 3\n")
	run(1, "enable", "fixture", "--json")
	for _, state := range []string{root, nativeRoot} {
		if _, err := os.Stat(state); !errors.Is(err, os.ErrNotExist) && (state == root || native != "") {
			t.Fatalf("a refused enable created %s: %v", state, err)
		}
	}
	rewrite(script)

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
	// Settings the commands must not replace, native extension_hooks.rs:
	// apply_consent publishes nothing when a disable changes nothing (:200,
	// tests.rs same_name_mutations_use_current_bytes_and_noops_do_not_publish),
	// private_consent refuses to mutate a file others can read while reads
	// still work (:176, mutation_requires_private_mode_without_changing_
	// read_only_consent), and decode_consents refuses invalid settings
	// without replacing them (:142, invalid_and_unsafe_settings_are_never_
	// replaced).
	states := []string{root}
	if native != "" {
		states = append(states, nativeRoot)
	}
	consent := func(state string) string { return filepath.Join(state, "extension-hooks.json") }
	snapshot := func() []string {
		t.Helper()
		var seen []string
		for _, state := range states {
			body, err := os.ReadFile(consent(state))
			info, statErr := os.Stat(consent(state))
			if err != nil || statErr != nil {
				t.Fatal(err, statErr)
			}
			seen = append(seen, fmt.Sprintf("%s %s %d", body, info.Mode().Perm(), info.ModTime().UnixNano()))
		}
		return seen
	}
	unchanged := func(what string, before []string) {
		t.Helper()
		if after := snapshot(); !slices.Equal(after, before) {
			t.Fatalf("%s rewrote the consent file\nbefore: %q\nafter:  %q", what, before, after)
		}
	}
	// Enabling again renews the consent (a new consent time is published);
	// the no-op is a disable that names no recorded extension.
	run(0, "enable", "fixture", "--json")
	before := snapshot()
	run(0, "disable", "absent", "--json")
	unchanged("a disable that names no recorded extension", before)
	for _, state := range states {
		mode(consent(state), 0644)
	}
	before = snapshot()
	run(1, "disable", "fixture", "--json")
	run(0, "ls", "--json")
	unchanged("a refused mutation or a read", before)
	for _, state := range states {
		mode(consent(state), 0600)
	}
	run(0, "disable", "fixture")
	run(0, "ls", "--json")
	for _, state := range states {
		if err := os.WriteFile(consent(state), []byte("{"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	before = snapshot()
	run(1, "enable", "fixture", "--json")
	run(1, "ls", "--json")
	unchanged("invalid settings", before)
	if _, err := os.Stat(filepath.Join(root, flavor.DatabaseName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("hook consent command opened SQLite: %v", err)
	}
}
