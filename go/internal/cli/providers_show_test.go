package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// providersShowRows are the providers.toml inputs of the P1 pair (#7316):
// native provider_config.rs's unit table, every other refusal reason, the
// file acquisition refusals and valid documents. A row's file is written
// verbatim; the named special rows replace the file.
var providersShowRows = []struct{ name, file string }{
	{"absent", ""},
	{"valid", "[pi]\ncommand = ['/opt/pi', '--fast']\n[pi.env]\nZ = '1'\nA = ''\n[codex]\nenv = {}\n" +
		"[claude.env]\nQUOTE = \"a\\\"b\\\\c<&>é\"\n"},
	{"valid dotted", "agy.command = ['agy-beta']\nagy.env.HOME = '/tmp/agy home'\n"},
	{"unknown provider", "[unknown]\ncommand = ['secret']"},
	{"unknown field", "[agy]\nextra = 'secret'"},
	{"command string", "[agy]\ncommand = 'secret'"},
	{"command word", "[agy]\ncommand = ['secret', 1]"},
	{"reserved env", "[agy.env]\nTMT_HOME = 'secret'"},
	{"env number", "[agy.env]\nLIMIT = 42"},
	{"provider value", "agy = 'secret'"},
	{"provider array of tables", "[[agy]]\ncommand = ['secret']"},
	{"command empty", "[agy]\ncommand = []"},
	{"executable dash", "[agy]\ncommand = ['-secret']"},
	{"executable empty", "[agy]\ncommand = ['']"},
	{"executable control", "[agy]\ncommand = [\"se\\tcret\"]"},
	{"word NUL", "[agy]\ncommand = ['ok', \"a\\u0000b\"]"},
	{"word nested array", "[agy]\ncommand = [\n  'ok', # first\n  [1],\n]"},
	{"env value", "[agy]\nenv = 'secret'"},
	{"env TMUX", "[agy.env]\nTMUX = 'secret'"},
	{"env quoted name", "[agy.env]\n\"1A\" = 'secret'"},
	{"env inline number", "[agy]\nenv = { A = 'x', B = 1 }"},
	{"env table value", "[agy]\n[agy.env.A]\nB = 'secret'"},
	{"env dotted table value", "# c\nagy.env.A.B = 'secret'"},
	{"reordered table", "[agy.env]\nA = 'x'\n[claude]\nextra = 1\n[agy]\nextra = 2"},
	{"character column", "[agy]\ncommand = ['é', 1]"},
	{"malformed array", "[agy]\ncommand = ['secret'\n"},
	{"malformed key", "[agy]\ncommand ['secret']\n"},
	{"duplicate key", "[agy]\ncommand = ['a']\ncommand = ['secret']\n"},
	{"duplicate table", "[agy]\n[agy]\n"},
	{"valid inline trailing comma", "[agy]\nenv = { A = 'x', }\n"},
	{"oversize", ""},
	{"not UTF-8", "[agy]\n# é\xff\n"},
	{"symlink", ""},
	{"directory", ""},
}

// TestProvidersShowMatchesNative pairs `providers show` human and JSON
// output, stderr and status with native provider_config_command.rs (#7316),
// and checks that the read-only view creates nothing in the data root.
func TestProvidersShowMatchesNative(t *testing.T) {
	scratch := t.TempDir()
	for _, pair := range [][2]string{{"HOME", scratch}, {"XDG_CONFIG_HOME", filepath.Join(scratch, "config")},
		{"XDG_DATA_HOME", filepath.Join(scratch, "data")}, {"XDG_STATE_HOME", filepath.Join(scratch, "state")},
		{"XDG_CACHE_HOME", filepath.Join(scratch, "cache")}, {"TMT_HOME", filepath.Join(scratch, "native-unused")}} {
		t.Setenv(pair[0], pair[1])
	}
	prepare := func(root, name, file string) {
		t.Helper()
		if err := os.MkdirAll(root, 0o700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(root, "providers.toml")
		switch name {
		case "absent":
			return
		case "oversize":
			file = "[agy]\ncommand = ['a']\n#" + strings.Repeat("x", 64*1024)
		case "symlink":
			target := filepath.Join(root, "target.toml")
			if err := os.WriteFile(target, []byte("[agy]\ncommand = ['a']\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, path); err != nil {
				t.Fatal(err)
			}
			return
		case "directory":
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
			return
		}
		if err := os.WriteFile(path, []byte(file), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	entries := func(root string) string {
		t.Helper()
		names, err := os.ReadDir(root)
		if err != nil {
			t.Fatal(err)
		}
		var listed []string
		for _, entry := range names {
			listed = append(listed, entry.Name())
		}
		return strings.Join(listed, ",")
	}
	for i, row := range providersShowRows {
		for _, args := range [][]string{{"providers", "show"}, {"providers", "show", "--json"}} {
			goRoot := filepath.Join(scratch, fmt.Sprintf("go-%d-%d", i, len(args)))
			prepare(goRoot, row.name, row.file)
			before := entries(goRoot)
			t.Setenv(flavor.EnvHome, goRoot)
			var stdout, stderr bytes.Buffer
			app := application{hookFlusherExecutable: filepath.Join(scratch, "unmanaged")}
			status := app.run(t.Context(), args, &stdout, &stderr)
			if after := entries(goRoot); after != before {
				t.Fatalf("%s %v changed the data root: %q -> %q", row.name, args, before, after)
			}
			got := fmt.Sprintf("status=%d\nstdout=%s\nstderr=%s", status,
				strings.ReplaceAll(stdout.String(), goRoot, "<root>"), strings.ReplaceAll(stderr.String(), goRoot, "<root>"))
			if strings.Contains(got, "secret") {
				t.Fatalf("%s %v echoed a value: %s", row.name, args, got)
			}
			if (status == 0) != (row.name == "absent" || strings.HasPrefix(row.name, "valid")) {
				t.Fatalf("Go %s %v: %s", row.name, args, got)
			}
			if status == 0 {
				wantPath := filepath.Join(goRoot, "providers.toml")
				if len(args) == 2 {
					wantPrefix := "file: " + wantPath + "\n"
					if row.name == "absent" {
						wantPrefix = "file: " + wantPath + " (not found)\n"
					}
					if !strings.HasPrefix(stdout.String(), wantPrefix) {
						t.Fatalf("Go %s human output missing path header %q:\n%s", row.name, wantPrefix, stdout.String())
					}
				} else {
					var parsed struct {
						Path      string `json:"path"`
						Providers []any  `json:"providers"`
					}
					if err := json.Unmarshal(stdout.Bytes(), &parsed); err != nil {
						t.Fatalf("Go %s JSON unmarshal: %v\n%s", row.name, err, stdout.String())
					}
					if parsed.Path != wantPath || len(parsed.Providers) != 8 {
						t.Fatalf("Go %s JSON path=%q providers=%d; want path=%q providers=8",
							row.name, parsed.Path, len(parsed.Providers), wantPath)
					}
				}
			}
		}
	}
}

// TestInvalidProviderFileRefusesLaunchMatchesNative is the non-tmux slice of
// native tests/external_host/run_exit.rs
// provider_config_reaches_only_the_selected_child_and_invalid_input_refuses_spawn
// (#7316, P2): an invalid providers.toml refuses run and resume with
// PROVIDER_CONFIG_INVALID before anything is created or launched.
func TestInvalidProviderFileRefusesLaunchMatchesNative(t *testing.T) {
	scratch := t.TempDir()
	bin := filepath.Join(scratch, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\ntouch \"$0.ran\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	env := []string{
		"HOME=" + scratch, "PATH=" + bin + ":/usr/bin:/bin", "TMUX_TMPDIR=" + scratch,
		"XDG_CONFIG_HOME=" + filepath.Join(scratch, "config"),
		"XDG_DATA_HOME=" + filepath.Join(scratch, "data"), "XDG_STATE_HOME=" + filepath.Join(scratch, "state"),
		"XDG_CACHE_HOME=" + filepath.Join(scratch, "cache"),
	}
	for _, entry := range append(slices.Clone(env), "TMT_HOME="+filepath.Join(scratch, "native-unused")) {
		key, value, _ := strings.Cut(entry, "=")
		t.Setenv(key, value)
	}
	const file = "[claude]\ncommand = ['secret', 1]\n"
	prepare := func(root string) {
		t.Helper()
		if err := os.MkdirAll(root, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "providers.toml"), []byte(file), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// The built-in host refuses before its supervisor or storage exists
	// (native tests/pty_host.rs:1794): root keeps only providers.toml.
	for i, args := range [][]string{{"run", "Worker", "claude"}, {"run", "claude"}, {"resume", "Worker"},
		{"run", "--host", "pty", "Worker", "claude"}} {
		goRoot := filepath.Join(scratch, fmt.Sprintf("go-%d", i))
		prepare(goRoot)
		t.Setenv(flavor.EnvHome, goRoot)
		var stdout, stderr bytes.Buffer
		app := application{hookFlusherExecutable: filepath.Join(scratch, "unmanaged")}
		status := app.run(t.Context(), args, &stdout, &stderr)
		got := fmt.Sprintf("status=%d\nstdout=%s\nstderr=%s\nroot=%s", status, stdout.String(),
			strings.ReplaceAll(stderr.String(), goRoot, "<root>"), rootEntries(t, goRoot))
		want := "status=1\nstdout=\nstderr=error: <root>/providers.toml:2:22: command words must be strings without NUL\n\nroot=providers.toml"
		if got != want {
			t.Fatalf("Go %v:\n%s\nwant\n%s", args, got, want)
		}
		if _, err := os.Stat(filepath.Join(bin, "claude.ran")); err == nil {
			t.Fatalf("Go %v launched the provider", args)
		}
	}
}

func rootEntries(t *testing.T, root string) string {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return strings.Join(names, ",")
}

// TestLaunchRefusalOrderMatchesNative pins native run_command.rs
// run_observed's prelude order for run and resume: the configuration loads
// first (an invalid file refuses as its ConfigError), then a required
// channel needs experimental.channel, and only then is providers.toml read.
// Each world holds an invalid providers.toml beside the earlier refusal.
func TestLaunchRefusalOrderMatchesNative(t *testing.T) {
	scratch := t.TempDir()
	bin := filepath.Join(scratch, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\ntouch \"$0.ran\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	env := []string{
		"HOME=" + scratch, "PATH=" + bin + ":/usr/bin:/bin", "TMUX_TMPDIR=" + scratch,
		"XDG_CONFIG_HOME=" + filepath.Join(scratch, "config"),
		"XDG_DATA_HOME=" + filepath.Join(scratch, "data"), "XDG_STATE_HOME=" + filepath.Join(scratch, "state"),
		"XDG_CACHE_HOME=" + filepath.Join(scratch, "cache"),
	}
	for _, entry := range append(slices.Clone(env), "TMT_HOME="+filepath.Join(scratch, "native-unused")) {
		key, value, _ := strings.Cut(entry, "=")
		t.Setenv(key, value)
	}
	const providers = "[claude]\ncommand = ['secret', 1]\n"
	rows := []struct {
		config string
		args   []string
		want   string
	}{
		{`{"experimental":{"channel":"yes"}}`, []string{"run", "Worker", "claude"}, "config.json"},
		{`{"experimental":{"channel":"yes"}}`, []string{"resume", "Worker"}, "config.json"},
		{`{}`, []string{"run", "--channel", "Worker", "claude"}, "Message channels require experimental.channel=true"},
		{`{}`, []string{"resume", "--channel", "Worker"}, "Message channels require experimental.channel=true"},
	}
	prepare := func(root, config string) {
		t.Helper()
		if err := os.MkdirAll(root, 0o700); err != nil {
			t.Fatal(err)
		}
		for name, body := range map[string]string{"providers.toml": providers, "config.json": config} {
			if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	for i, row := range rows {
		goRoot := filepath.Join(scratch, fmt.Sprintf("go-%d", i))
		prepare(goRoot, row.config)
		t.Setenv(flavor.EnvHome, goRoot)
		var stdout, stderr bytes.Buffer
		app := application{hookFlusherExecutable: filepath.Join(scratch, "unmanaged")}
		status := app.run(t.Context(), row.args, &stdout, &stderr)
		got := fmt.Sprintf("status=%d\nstdout=%s\nstderr=%s\nroot=%s", status, stdout.String(),
			strings.ReplaceAll(stderr.String(), goRoot, "<root>"), rootEntries(t, goRoot))
		if status != 1 || !strings.Contains(stderr.String(), row.want) || strings.Contains(stderr.String(), "providers.toml") {
			t.Fatalf("Go %v refused out of native order:\n%s", row.args, got)
		}
		if _, err := os.Stat(filepath.Join(bin, "claude.ran")); err == nil {
			t.Fatalf("Go %v launched the provider", row.args)
		}
	}
}
