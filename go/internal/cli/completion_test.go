package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

func TestCompletionInspectsStartupWithoutChangingIt(t *testing.T) {
	world := t.TempDir()
	t.Setenv("HOME", world)
	t.Setenv(flavor.EnvHome, filepath.Join(world, "go"))
	t.Setenv("ZDOTDIR", world)
	t.Setenv("SHELL", "/bin/zsh")
	path := filepath.Join(world, ".zshrc")
	setup := "source <(" + flavor.Binary + " __completion-script zsh)\ncommand compinit\n" + flavor.Binary + " __completion-script bash\n"
	if err := os.WriteFile(path, []byte(setup), 0600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if status := (application{}).run(context.Background(), []string{"completion", "--json"}, &stdout, &stderr); status != 0 || stderr.Len() != 0 {
		t.Fatalf("completion status %d: %q, %q", status, &stdout, &stderr)
	}
	var report completionReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if !report.Installed || report.File != path || report.Line != completionSetupLine("zsh") ||
		report.Detected == nil || *report.Detected != "zsh" || !slices.Equal(report.Warnings, []string{
		"Line 1 precedes any recognized compinit call; place completion after compinit.",
		"Line 3 mentions completion but is not a recognized setup line for this shell; inspect it manually.",
		"Multiple completion lines found; remove duplicates manually.",
	}) {
		t.Fatalf("completion report: %+v", report)
	}
	if actual, err := os.ReadFile(path); err != nil || string(actual) != setup {
		t.Fatalf("startup changed: %q, %v", actual, err)
	}
	if _, err := os.Stat(filepath.Join(world, "go")); !os.IsNotExist(err) {
		t.Fatalf("completion created data: %v", err)
	}
}

func TestCompletionEmitsLiteralCandidatesAndRunnableSetup(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"__complete", "--literal", "--", "iden"}, "identity\n"},
		{[]string{"__complete", "--", "identity", "sta"}, "status\n"},
		{[]string{"__complete", "--", "talk", "--de"}, "--delay\n--detach\n"},
		{[]string{"__complete", "--", "run", "worker", "--j"}, ""},
	} {
		var stdout, stderr bytes.Buffer
		if status := (application{}).run(t.Context(), tt.args, &stdout, &stderr); status != 0 ||
			stderr.Len() != 0 || stdout.String() != tt.want {
			t.Fatalf("%q exit %d: %q, %q", tt.args, status, &stdout, &stderr)
		}
	}
	for _, shell := range completionShells {
		var stdout, stderr bytes.Buffer
		if status := (application{}).run(t.Context(), []string{"__completion-script", shell}, &stdout, &stderr); status != 0 ||
			stderr.Len() != 0 || !strings.Contains(stdout.String(), flavor.Binary+" __complete --literal --") {
			t.Fatalf("%s script exit %d: %q, %q", shell, status, &stdout, &stderr)
		}
	}
}

func TestExtensionCompletionUsesPrivatePathAndNativeBounds(t *testing.T) {
	world := t.TempDir()
	env := installProviderFixture(t, world)
	env["TMT_GO_HOME"] = filepath.Join(world, "go-state")
	for key, value := range env {
		t.Setenv(key, value)
	}
	for name, body := range map[string]string{
		"fixture": "test \"$#\" = 4 && test \"$1\" = __complete && test \"$2\" = -- && test \"$3\" = 'two words' && test -z \"$4\" || exit 3\n" +
			"printf '%s\\n' 'two words' \"quote's\" --option files",
		"fail":     "printf 'discard\\n'; exit 4",
		"empty":    "printf '\\n'",
		"timeout":  "exec /bin/sleep 10",
		"limit":    "while :; do printf '%01024d\\n' 0; done",
		"nul":      "printf 'discard\\000me\\n'",
		"api":      "exit 4",
		"identity": "exit 4",
		"Identity": "exit 4",
	} {
		script := "#!/bin/sh\nprintf '%s\\n' \"$0\" >> \"$HOME/extension-runs\"\n" + body + "\n"
		if err := os.WriteFile(filepath.Join(env["PATH"], "tmt-"+name), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("tmt-fixture", filepath.Join(env["PATH"], "tmt-fixture-alias")); err != nil {
		t.Fatal(err)
	}

	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	check := func(want string, words ...string) {
		t.Helper()
		args := append([]string{"__complete", "--"}, words...)
		if got := string(runSetupFixtureCommand(t, world, env, "", 0, args...)); got != want {
			t.Fatalf("Go %q = %q, want %q", args, got, want)
		}
		if native != "" {
			if got := string(runSetupFixtureCommand(t, world, env, native, 0, args...)); got != want {
				t.Fatalf("native %q = %q, want %q", args, got, want)
			}
		}
	}

	check("root\nempty\nfail\nfixture\nfixture-alias\nlimit\nnul\ntimeout\n", "")
	check("root\nfixture\nfixture-alias\n", "help", "fi")
	if _, err := os.Stat(filepath.Join(env["HOME"], "extension-runs")); !os.IsNotExist(err) {
		t.Fatalf("root completion executed a candidate: %v", err)
	}
	const candidates = "two words\nquote's\n--option\nfiles\n"
	check("candidates\n"+candidates, "fixture", "two words", "")
	for _, name := range []string{"missing", "fail", "empty", "timeout", "limit", "nul"} {
		check("files\n", name, "")
	}
	for _, tt := range []struct {
		words []string
		want  string
	}{
		{[]string{"fixture", "two words", ""}, candidates},
		{[]string{"missing", ""}, ""},
		{[]string{"help", "fi"}, "fixture\nfixture-alias\n"},
	} {
		args := append([]string{"__complete", "--literal", "--"}, tt.words...)
		if got := string(runSetupFixtureCommand(t, world, env, "", 0, args...)); got != tt.want {
			t.Fatalf("literal %q = %q, want %q", tt.words, got, tt.want)
		}
	}
	for _, key := range []string{"TMT_HOME", "TMT_GO_HOME"} {
		if _, err := os.Stat(env[key]); !os.IsNotExist(err) {
			t.Fatalf("completion provisioned %s: %v", key, err)
		}
	}
}
