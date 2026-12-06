//go:build (darwin || linux) && nativecompat && !trial

package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

func TestActivatedWorkersRefuseUnmanagedRootCutoverBeforeEffects(t *testing.T) {
	world := t.TempDir()
	env := installProviderFixture(t, world)
	for key, value := range env {
		t.Setenv(key, value)
	}
	t.Setenv("TMT_HOME", "")
	former := filepath.Join(env["XDG_CONFIG_HOME"], "tmux-team")
	if err := os.MkdirAll(former, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(former, "marker"), []byte("kept"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		args []string
		code string
		exit int
	}{
		{[]string{"__native-refresh-skills", "--managed", "--json"}, "INTERNAL_ERROR", 1},
		{[]string{"__native-rename-database", "--json"}, "DATABASE_RENAME_FAILED", 1},
		{[]string{"__native-compact-database", "--json"}, "DATABASE_COMPACTION_FAILED", 1},
		{[]string{"__native-refresh-integrations", "--json"}, "refresh_unavailable", 0},
	} {
		t.Run(test.args[0], func(t *testing.T) {
			before := snapshotInstallFixture(t, world)
			var stdout, stderr bytes.Buffer
			app := application{hookFlusherExecutable: filepath.Join(world, "unmanaged")}
			if status := app.run(t.Context(), test.args, &stdout, &stderr); status != test.exit ||
				!json.Valid(stdout.Bytes()) || !strings.Contains(stdout.String(), test.code) ||
				!strings.Contains(stdout.String(), "from an unmanaged executable") || stderr.Len() != 0 {
				t.Fatalf("%q exit=%d stdout=%q stderr=%q", test.args, status, &stdout, &stderr)
			}
			after := snapshotInstallFixture(t, world)
			if !reflect.DeepEqual(before, after) {
				t.Fatal("refused worker changed the private namespace")
			}
		})
	}
}

func TestNativeRootCutoverHooksFailOpen(t *testing.T) {
	world := t.TempDir()
	env := installProviderFixture(t, world)
	for key, value := range env {
		t.Setenv(key, value)
	}
	for _, key := range []string{"TMT_HOME", hookLaunchEnv, "TMT_HOOK_DEBUG"} {
		t.Setenv(key, "")
	}
	former := filepath.Join(env["XDG_CONFIG_HOME"], "tmux-team")
	if err := os.MkdirAll(former, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(former, "marker"), []byte("kept"), 0600); err != nil {
		t.Fatal(err)
	}
	app := application{hookFlusherExecutable: filepath.Join(world, "unmanaged")}
	app.caller.lookup = invoke.LookupEnv
	before := snapshotInstallFixture(t, world)
	var regularOut, regularErr bytes.Buffer
	if status := app.run(t.Context(), []string{"config", "--json"}, &regularOut, &regularErr); status != 1 ||
		!strings.Contains(regularOut.String(), "from an unmanaged executable") {
		t.Fatalf("regular command did not refuse cutover: exit=%d stdout=%q stderr=%q", status, &regularOut, &regularErr)
	}

	const start = `{"hook_event_name":"SessionStart","session_id":"11111111-1111-4111-8111-111111111111"}`
	const stop = `{"conversationId":"private-session","terminationReason":"NO_TOOL_CALL","executionNum":1,"fullyIdle":true}`
	for _, test := range []struct {
		name                  string
		args                  []string
		input, stdout, stderr string
		status                int
	}{
		{"provider", []string{"__hook", "codex"}, start, "", "tmt: lifecycle context unavailable; continuing without context.\n", 0},
		{"digest", []string{"__digest-hook", "agy", "--discover-launch"}, stop, "{}", "", 0},
		{"digest worker", []string{"__digest-hook", "agy", "--discover-launch", "--worker"}, stop, "", "worker:config", 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			ioDir := t.TempDir()
			inputPath := filepath.Join(ioDir, "input")
			if err := os.WriteFile(inputPath, []byte(test.input), 0600); err != nil {
				t.Fatal(err)
			}
			in, err := os.Open(inputPath)
			if err != nil {
				t.Fatal(err)
			}
			defer in.Close()
			out, err := os.Create(filepath.Join(ioDir, "output"))
			if err != nil {
				t.Fatal(err)
			}
			defer out.Close()
			app := app
			app.stdin = in
			var stderr bytes.Buffer
			status := app.run(t.Context(), test.args, out, &stderr)
			stdout, err := os.ReadFile(out.Name())
			if err != nil {
				t.Fatal(err)
			}
			if status != test.status || string(stdout) != test.stdout || stderr.String() != test.stderr {
				t.Fatalf("exit=%d stdout=%q stderr=%q", status, stdout, &stderr)
			}
		})
	}
	if !reflect.DeepEqual(before, snapshotInstallFixture(t, world)) {
		t.Fatal("refused cutover changed the private namespace")
	}
}

func TestActivatedSkillWorkerMovesRootBeforeReadingIntent(t *testing.T) {
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	env := installProviderFixture(t, world)
	launcher := writeExtensionPlanRelease(t, filepath.Join(world, "prefix"), "cli", "tmt", "", buildExtensionPlanCore(t))
	for key, value := range env {
		t.Setenv(key, value)
	}
	t.Setenv("TMT_HOME", "")
	former := filepath.Join(env["XDG_CONFIG_HOME"], "tmux-team")
	current := filepath.Join(env["XDG_CONFIG_HOME"], "tmt")
	skills := filepath.Join(world, "skills")
	old := filepath.Join(skills, "tmux-team")
	body := []byte("private former guidance")
	relative := filepath.Join("skill-assets", fmt.Sprintf("%x", sha256.Sum256(body)), "tmux-team", "SKILL.md")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(former, filepath.Dir(relative)), 0700))
	must(os.WriteFile(filepath.Join(former, relative), body, 0600))
	must(os.Mkdir(skills, 0700))
	must(os.Symlink(filepath.Dir(filepath.Join(former, relative)), old))
	must(os.WriteFile(filepath.Join(former, "skill-installations.json"),
		fmt.Appendf(nil, `{"version":1,"targets":[%q]}`, old), 0600))
	var stdout, stderr bytes.Buffer
	app := application{hookFlusherExecutable: launcher}
	status := app.run(t.Context(), []string{"__native-refresh-skills", "--managed", "--json"}, &stdout, &stderr)
	if status != 0 || stderr.Len() != 0 || !json.Valid(stdout.Bytes()) ||
		!strings.Contains(stdout.String(), fmt.Sprintf(`"target":%q,"changed":true`, filepath.Join(skills, "tmt"))) {
		t.Fatalf("managed skills exit=%d stdout=%q stderr=%q", status, &stdout, &stderr)
	}
	if _, err := os.Lstat(former); !os.IsNotExist(err) {
		t.Fatalf("former root survived: %v", err)
	}
	if bytes, err := os.ReadFile(filepath.Join(current, relative)); err != nil || string(bytes) != string(body) {
		t.Fatalf("retired source changed: %q (%v)", bytes, err)
	}
	if _, err := os.Lstat(old); !os.IsNotExist(err) {
		t.Fatalf("worker did not consume moved skill intent: %v", err)
	}
}
