//go:build nativecompat

package digestcmd

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/tmt-ninja/tmt/go/test/clitest"
)

type executableResult struct {
	code           int
	stdout, stderr string
}

// Expected settings, CSV and testdata JSON come from tmt-digest-v0.1.0-alpha.78
// (darwin/arm64 SHA256 a0d979498a77c0b87c2e5e7671d529cf8313242eca7aca6c657dd9a4d9fbaf0c).
// status.json also includes the additive dueCount and delivery fields from digest-v1.
// The tests verify live clock fields separately before comparing the reports.
func digestExecutable(t *testing.T) string {
	t.Helper()
	binary, err := clitest.CachedBuild(t.Context(), "../../cmd/tmt-digest", "-tags", "nativecompat")
	if err != nil {
		t.Fatal(err)
	}
	return binary
}

func TestDigestExecutableOffline(t *testing.T) {
	binary := digestExecutable(t)
	wantSkill, err := os.ReadFile("../../../extensions/tmt-digest/skills/tmt-digest/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	env := []string{"HOME=" + root, "TMT_HOME=" + filepath.Join(root, "native"),
		"TMT_GO_HOME=" + filepath.Join(root, "go"), "NO_COLOR=1",
		"TMT_EXECUTABLE=relative", "LC_ALL=C"}
	run := func(args ...string) executableResult {
		return runDigestExecutable(t, root, env, binary, args...)
	}
	if got := run("skill"); got != (executableResult{stdout: string(wantSkill)}) {
		t.Fatalf("skill exit = %d, stderr = %q, canonical bytes = %t", got.code, got.stderr, got.stdout == string(wantSkill))
	}
	wantVersion := executableResult{stdout: "digest " + Version + "\n"}
	for _, flag := range []string{"--version", "-V"} {
		if got := run(flag); got != wantVersion {
			t.Fatalf("%s = %+v, want %+v", flag, got, wantVersion)
		}
	}
	help := run("--help")
	for _, phrase := range []string{"Usage: tmt digest", "default to remove it", "Run tmt digest tick once a minute", "Examples:"} {
		if help.code != 0 || help.stderr != "" || !strings.Contains(help.stdout, phrase) {
			t.Fatalf("help missing %q: %+v", phrase, help)
		}
	}
	for _, args := range [][]string{nil, {"-h"}, {"help"}} {
		if got := run(args...); got != help {
			t.Fatalf("help alias %q differs from --help", args)
		}
	}
	for route, spec := range commandHelp() {
		t.Run(spec.Program, func(t *testing.T) {
			args := append(strings.Fields(string(route)), "--help")
			got := runDigestExecutable(t, root, env, binary, args...)
			if got.code != 0 || got.stderr != "" || !strings.Contains(got.stdout, "Usage: "+spec.Program) || !strings.Contains(got.stdout, "Examples:") {
				t.Fatalf("help for %q = %+v", args, got)
			}
			if route == rulesRoute && !strings.Contains(got.stdout, "tmt digest rules try report --team core --seat worker --json") {
				t.Fatalf("missing timer simulation example in %q", got.stdout)
			}
		})
	}
	for _, args := range [][]string{
		{"worker", "0s"}, {"global", "1s", "--max-count", "101"},
		{"tick", "--component-lease", "token"}, {"worker", "5"},
	} {
		if got := run(args...); got.code != 2 || got.stdout != "" || !strings.Contains(got.stderr, "error:") {
			t.Fatalf("invalid arguments %q = %+v", args, got)
		}
	}
	for _, args := range [][]string{
		{"worker", "5", "--json"},
		{"status", "--window", "lifetime", "--max-buckets", "1", "--json"},
		{"decisions", "--recompute", "20m", "--json"},
		{"usage", "report", "--json", "--csv", "usage"},
	} {
		if got := run(args...); got.code != 2 || got.stderr != "" || strings.Count(got.stdout, "\n") != 1 ||
			!strings.HasPrefix(got.stdout, `{"version":1,"error":{"code":"DIGEST_INPUT_INVALID","message":`) {
			t.Fatalf("invalid JSON arguments %q = %+v", args, got)
		}
	}
	expected := executableResult{code: 1, stdout: "{\"version\":1,\"error\":{\"code\":\"CORE_UNAVAILABLE\",\"message\":\"TMT_EXECUTABLE must be absolute\"}}\n"}
	for _, args := range [][]string{{"status", "--json"}, {"decisions", "--json"}, {"usage", "report", "--json"}} {
		if got := run(args...); got != expected {
			t.Fatalf("Core discovery %q = %+v, want %+v", args, got, expected)
		}
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatalf("offline commands changed fixture root: %v, %v", entries, err)
	}

	core := filepath.Join(root, "core-fixture")
	script := "#!/bin/sh\nprintf '%s\n' \"$*\"\nprintf forwarded > \"$HOME/forwarded\"\nexit 17\n"
	if err := os.WriteFile(core, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	got := runDigestExecutable(t, root, append(env, "TMT_EXECUTABLE="+core), binary, "tick")
	if got != (executableResult{code: 17, stdout: "tick\n"}) {
		t.Fatalf("tick forwarding = %+v", got)
	}
	if marker, err := os.ReadFile(filepath.Join(root, "forwarded")); err != nil || string(marker) != "forwarded" {
		t.Fatalf("tick did not execute the private Core: %q, %v", marker, err)
	}
}

func runDigestExecutable(t *testing.T, root string, env []string, executable string, args ...string) executableResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Env, cmd.Dir = env, root
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := clitest.Run(cmd)
	var exit *exec.ExitError
	switch {
	case err == nil:
		return executableResult{stdout: stdout.String(), stderr: stderr.String()}
	case errors.As(err, &exit) && ctx.Err() == nil:
		return executableResult{exit.ExitCode(), stdout.String(), stderr.String()}
	default:
		t.Fatalf("run %s %q: %v (%s)", executable, args, err, stderr.String())
		return executableResult{}
	}
}

func TestDigestSettingsExecutable(t *testing.T) {
	binary := digestExecutable(t)
	type snapshot struct {
		off, on, member, inherit executableResult
		offFile, onFile          string
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(root, "digest.toml")
	initial := "# owner comment\ndefault = '30m'\nflushCount = 5\nfuture = 'keep'\n" +
		"\n[members.10000000-0000-4000-8000-000000000001]\nmode = 'off'\nsetAtMs = 1\n"
	if err := os.WriteFile(config, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	core := filepath.Join(root, "fake-core")
	script := "#!/bin/sh\ncase \"$*\" in\n" +
		"  'config show --json') printf '%s\\n' '{\"paths\":{\"global\":" + strconv.Quote(filepath.Join(root, "config.json")) + "}}' ;;\n" +
		"  'identity ls --json') printf '%s\\n' '{\"identities\":[{\"id\":\"10000000-0000-4000-8000-000000000001\",\"name\":\"worker\"}]}' ;;\n" +
		"  'identity show --json') printf '%s\\n' '{\"identity\":{\"id\":\"20000000-0000-4000-8000-000000000001\"}}' ;;\n" +
		"  api) case \"$(cat)\" in\n" +
		"    *user.identity*) printf '%s\\n' '{\"identityId\":\"20000000-0000-4000-8000-000000000001\"}' ;;\n    *) exit 9 ;;\n  esac ;;\n" +
		"  'digest tick') exit 0 ;;\n  *) exit 9 ;;\nesac\n"
	if err := os.WriteFile(core, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	env := []string{"HOME=" + root, "TMT_HOME=" + filepath.Join(root, "native"),
		"TMT_GO_HOME=" + filepath.Join(root, "go"), "TMT_EXECUTABLE=" + core, "NO_COLOR=1", "LC_ALL=C"}
	read := func() string {
		t.Helper()
		data, err := os.ReadFile(config)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	var got snapshot
	got.off = runDigestExecutable(t, root, env, binary, "global", "off")
	got.offFile = read()
	got.on = runDigestExecutable(t, root, env, binary, "global", "on")
	got.onFile = read()
	if got.off.code != 0 || got.on.code != 0 || !strings.Contains(got.offFile, "enabled = false\n") || got.onFile != initial {
		t.Fatalf("%s: global toggle did not preserve settings: %+v", binary, got)
	}
	before := time.Now().UnixMilli()
	got.member = runDigestExecutable(t, root, env, binary, "worker", "auto", "--max-wait", "90s", "--max-count", "3")
	var written struct {
		Members map[string]struct {
			Mode            string
			SetAtMs         int64
			SetByIdentityId string
			MaxWait         string
			MaxCount        int
		}
	}
	if err := toml.Unmarshal([]byte(read()), &written); err != nil {
		t.Fatal(err)
	}
	member := written.Members["10000000-0000-4000-8000-000000000001"]
	if got.member.code != 0 || member.Mode != "auto" || member.SetByIdentityId != "20000000-0000-4000-8000-000000000001" ||
		member.SetAtMs < before || member.SetAtMs > time.Now().UnixMilli() || member.MaxWait != "90s" || member.MaxCount != 3 {
		t.Fatalf("%s: member override = %+v, persisted %+v", binary, got.member, member)
	}
	got.inherit = runDigestExecutable(t, root, env, binary, "10000000-0000-4000-8000-000000000001", "default")
	after := read()
	if got.inherit.code != 0 || strings.Contains(after, "10000000-0000-4000-8000-000000000001") ||
		!strings.Contains(after, "# owner comment\ndefault = '30m'\nflushCount = 5\nfuture = 'keep'") {
		t.Fatalf("%s: inheritance = %+v, persisted %s", binary, got.inherit, after)
	}
	want := snapshot{
		off:     executableResult{stdout: "+ Digest is off for everyone: messages are sent one by one. Member settings and the default are kept; the change is applied now\n"},
		on:      executableResult{stdout: "+ Digest is on (default: every 30m). Member settings apply again; the change is applied now\n"},
		member:  executableResult{stdout: "+ Saved worker's digest: auto (member setting)\n"},
		inherit: executableResult{stdout: "+ worker now uses the default digest: every 30m. Sends early once 5 messages are held\n"},
		offFile: strings.Replace(initial, "\n\n", "\nenabled = false\n\n", 1), onFile: initial,
	}
	if got != want {
		t.Fatalf("settings = %+v, want %+v", got, want)
	}
}
