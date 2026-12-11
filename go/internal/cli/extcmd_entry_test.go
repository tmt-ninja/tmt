package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestAdapterCommandEntry(t *testing.T) {
	if os.Getenv("TMT_GO_CLI_TEST_ADAPTER") == "1" {
		for i, arg := range os.Args {
			if arg == "--" {
				os.Exit(Main(os.Args[i+1:], os.Stdout, os.Stderr))
			}
		}
		os.Exit(1)
	}
	root := t.TempDir()
	goHome := filepath.Join(root, "go state")
	native := filepath.Join(root, "native state")
	bin := filepath.Join(root, "bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"fixture", "identity", "list", "api", "queryone", "querytwo"} {
		body := "#!/bin/sh\nprintf '%s\\n' \"$TMT_HOME\" \"$TMT_GO_COMPANION_ROOT\" \"$TMT_EXECUTABLE\" \"$@\"\nexit 23\n"
		if err := os.WriteFile(filepath.Join(bin, "tmt-"+name), []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("tmt-fixture", filepath.Join(bin, "tmt-alias")); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	call := func(input string, args ...string) ([]byte, string, int) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), self, append([]string{"-test.run=^TestAdapterCommandEntry$", "--"}, args...)...)
		cmd.Env = append(tmuxtest.GuardEnv(), "TMPDIR="+os.TempDir(), "TMT_GO_CLI_TEST_ADAPTER=1", "PATH="+bin, "HOME="+root,
			home.EnvHome+"="+goHome, "TMT_EXECUTABLE="+filepath.Join(bin, "wrong"))
		if !flavor.NativeCompatible {
			cmd.Env = append(cmd.Env, "TMT_HOME="+native)
		}
		cmd.Stdin = strings.NewReader(input)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := clitest.Output(cmd)
		code := 0
		if status, ok := err.(*exec.ExitError); ok {
			code = status.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		return out, stderr.String(), code
	}
	out, stderr, code := call("", "fixture", "--json", "space ; literal")
	marker := goHome
	if flavor.NativeCompatible {
		marker = ""
	}
	want := strings.Join([]string{goHome, marker, self, "--json", "space ; literal", ""}, "\n")
	if code != 23 || string(out) != want || stderr != "" {
		t.Fatalf("external dispatch = %d, %q, %q; want 23, %q", code, out, stderr, want)
	}
	tail := []string{"child", "--json", "--", string([]byte{0xff}), ""}
	out, stderr, code = call("", append([]string{"help", "fixture"}, tail...)...)
	helpWant := strings.Join(append([]string{goHome, marker, self}, tail...), "\n") + "\n--help\n"
	if code != 23 || string(out) != helpWant || stderr != "" {
		t.Fatalf("external help = %d, %q, %q; want 23, %q", code, out, stderr, helpWant)
	}
	prefixWant := `{"error":{"code":"USAGE_ERROR","message":"Put options after the extension name: ` +
		flavor.Binary + ` <name> [options]."}}` + "\n"
	// The fake exits 23, so status 1 proves no dispatch occurred.
	for _, args := range [][]string{{"--json", "fixture", "--"}, {"--config", "ignored-value", "--json", "fixture"}} {
		out, stderr, code := call("", args...)
		if code != 1 || string(out) != prefixWant || stderr != "" {
			t.Fatalf("prefixed extension %q = %d, %q, %q", args, code, out, stderr)
		}
	}
	out, _, code = call("", "--config", "fixture", "--json", "missing-command")
	if code != 1 || string(out) == prefixWant {
		t.Fatalf("option value incorrectly selected an extension: %d, %q", code, out)
	}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		cmd := exec.CommandContext(t.Context(), native, "--json", "fixture", "--")
		cmd.Dir = root
		cmd.Env = append(tmuxtest.GuardEnv(), "HOME="+root, "TMT_HOME="+goHome,
			"XDG_CONFIG_HOME="+filepath.Join(root, "config"), "PATH="+bin)
		var diagnostic bytes.Buffer
		cmd.Stderr = &diagnostic
		data, err := clitest.Output(cmd)
		status, ok := err.(*exec.ExitError)
		if !ok || status.ExitCode() != 1 || diagnostic.Len() != 0 || string(data) != prefixWant {
			t.Fatalf("native prefix refusal = %s %s (%v)", data, &diagnostic, err)
		}
	}
	missing := func(name, tip, tail string) string {
		message := "error: unrecognized subcommand '" + name + "'\n"
		if tip != "" {
			message += "\n  tip: " + tip + "\n"
		}
		return message + "\nUsage: " + flavor.Binary + " [OPTIONS] [COMMAND]\n" + tail
	}
	usageJSON := func(message string) string {
		return `{"error":{"code":"USAGE_ERROR","message":` + strconv.Quote(message) + "}}\n"
	}
	fixtureMissing := missing("fixtur", "a similar subcommand exists: 'x'", "\nSimilar command: fixture\n")
	officialMessage := flavor.Binary + ` ops needs the official extension "ops", which is not installed.`
	officialHint := flavor.Binary + " extension install ops --yes"
	officialJSON := `{"error":{"code":"EXTENSION_NOT_INSTALLED","message":` + strconv.Quote(officialMessage) +
		`,"suggestion":` + strconv.Quote(officialHint) + "}}\n"
	for _, tc := range []struct {
		args           []string
		status         int
		stdout, stderr string
	}{
		{[]string{"--json", "fixtur"}, 1, usageJSON(fixtureMissing), ""},
		{[]string{"fixtur", "--json"}, 1, usageJSON(fixtureMissing), ""},
		{[]string{"fixtur", "--config", "--json"}, 1, "", fixtureMissing},
		{[]string{"fixtur", "--", "--json"}, 1, "", fixtureMissing},
		{[]string{"fixtur", "--help"}, 1, "", fixtureMissing},
		{[]string{"--json", "no-installed-extension", "--dry-run"}, 1,
			usageJSON(missing("no-installed-extension", "some similar subcommands exist: 'install', 'uninstall'", "")), ""},
		{[]string{"--config", "fixture", "--json", "missing-command"}, 1, usageJSON(missing("missing-command", "", "")), ""},
		{[]string{"--json", "query"}, 1, usageJSON(missing("query", "", "\nSimilar command: queryone, querytwo\n")), ""},
		{[]string{"--json", "identityx"}, 1, usageJSON(missing("identityx", "some similar subcommands exist: 'init', 'identity'", "")), ""},
		{[]string{"--json", "squad"}, 1, usageJSON(missing("squad", "", "\nrenamed to "+flavor.Binary+" ops squad\n")), ""},
		{[]string{"--json", "sq"}, 1, usageJSON(missing("sq", "", "\nrenamed to "+flavor.Binary+" ops sq\n")), ""},
		{[]string{"help", "fixtur", "child", "--json"}, 1,
			usageJSON("Unknown command 'fixtur' after " + flavor.Binary + ".\nRun " + flavor.Binary + " help to see its commands."), ""},
		{[]string{"ops", "--json"}, 3, officialJSON, ""},
		{[]string{"--json", "ops"}, 3, officialJSON, ""},
		{[]string{"help", "ops", "--json"}, 3, officialJSON, ""},
		{[]string{"ops", "--help", "--json"}, 3, officialJSON, ""},
		{[]string{"ops", "-xh", "--json"}, 3, officialJSON, ""},
		{[]string{"ops"}, 3, "", "error: " + strings.TrimSuffix(officialMessage, ".") + "\nhint: " + officialHint + "\n"},
	} {
		out, stderr, code := call("", tc.args...)
		if code != tc.status || string(out) != tc.stdout || stderr != tc.stderr {
			t.Errorf("missing extension %q = %d %q %q; want %d %q %q", tc.args, code, out, stderr, tc.status, tc.stdout, tc.stderr)
		}
		if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
			cmd := exec.CommandContext(t.Context(), native, tc.args...)
			cmd.Dir = root
			cmd.Env = append(tmuxtest.GuardEnv(), "HOME="+root, "TMT_HOME="+goHome,
				"XDG_CONFIG_HOME="+filepath.Join(root, "config"), "PATH="+bin)
			var diagnostic bytes.Buffer
			cmd.Stderr = &diagnostic
			data, err := clitest.Output(cmd)
			if status, ok := err.(*exec.ExitError); !ok || status.ExitCode() != tc.status ||
				string(data) != tc.stdout || diagnostic.String() != tc.stderr {
				t.Errorf("native missing extension %q = %q %q (%v)", tc.args, data, diagnostic.String(), err)
			}
		}
	}

	for _, tc := range []struct{ name, usage string }{{"identity", "identity"}, {"list", "ls"}} {
		out, stderr, code := call("", tc.name, "--help")
		if code != 0 || !bytes.Contains(out, []byte(flavor.Binary+" "+tc.usage)) || stderr != "" {
			t.Fatalf("core route %q: %d %q %q", tc.name, code, out, stderr)
		}
	}
	section := func(data []byte) string {
		t.Helper()
		_, tail, found := strings.Cut(string(data), "\nExtensions:\n")
		rows, _, ended := strings.Cut(tail, "\n\nExamples:\n")
		if !found || !ended {
			t.Fatalf("extensions section missing: %s", data)
		}
		return rows
	}
	out, stderr, code = call("", "help")
	if code != 0 || stderr != "" {
		t.Fatalf("root help = %d, %q, %q", code, out, stderr)
	}
	rows := section(out)
	for _, present := range []string{"fixture (also: alias)", "~/bin/tmt-alias", "tmt-identity", "tmt-list",
		"ignored: reserved core command", "not installed"} {
		if !strings.Contains(rows, present) {
			t.Fatalf("missing %q in extension help: %s", present, rows)
		}
	}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		cmd := exec.CommandContext(t.Context(), native, "help")
		cmd.Dir = root
		cmd.Env = append(tmuxtest.GuardEnv(), "HOME="+root, "TMT_HOME="+goHome,
			"XDG_CONFIG_HOME="+filepath.Join(root, "config"), "PATH="+bin)
		var diagnostic bytes.Buffer
		cmd.Stderr = &diagnostic
		data, err := clitest.Output(cmd)
		if err != nil || diagnostic.Len() != 0 || section(data) != rows {
			t.Fatalf("native extension help differs: %s %s (%v), Go rows %s", data, &diagnostic, err, rows)
		}
	}
	const storageRoot = `{"version":1,"operation":"storage.root","input":{}}`
	for _, session := range []bool{false, true} {
		input, args := storageRoot, []string{"api"}
		if session {
			input += "\n" + storageRoot + "\n"
			args = append(args, "--session")
		}
		out, stderr, code := call(input, args...)
		want := 1
		if session {
			want = 2
		}
		if code != 0 || stderr != "" || bytes.Count(out, []byte(`"dataRoot":`)) != want || !bytes.Contains(out, []byte(goHome)) {
			t.Fatalf("API %v: %d %q %q", args, code, out, stderr)
		}
	}
	if _, err := os.Stat(goHome); !os.IsNotExist(err) {
		t.Fatalf("discovery should leave Go home unopened: %v", err)
	}
}
