package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// Paired ports of typescript/test/native/workspace-show.test.ts and
// workspace-refresh.test.ts. Each subtest runs the unchanged assertions on
// tmt-go and, with TMT_GO_PARITY_NATIVE, on main-derived native tmt.

// workspaceWorld is one private sandbox like cli-process.ts withSandbox plus
// tmux-tripwire.ts installTmuxTripwire: a task-owned tmux ahead of the
// provider blocker records every call into the test's temp dir and exits 97.
type workspaceWorld struct {
	t          *testing.T
	ctx        context.Context
	executable string
	binary     string // the command name printed in hints
	root       string // sandbox.globalDir
	database   string
	config     string
	tripwire   string // tmux-invocations.log
	sandbox    string
	env        map[string]string
}

func forEachWorkspaceRuntime(t *testing.T, test func(t *testing.T, w *workspaceWorld)) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	t.Cleanup(cancel)
	binary := filepath.Join(t.TempDir(), flavor.Binary)
	buildPrivateFixture(t, ctx, binary, "../../cmd/tmt-go")
	for _, tc := range []struct{ name, executable, homeKey, database, binary string }{
		{"go", binary, flavor.EnvHome, home.DatabaseName, flavor.Binary},
		{"native", os.Getenv("TMT_GO_PARITY_NATIVE"), "TMT_HOME", "tmt.db", "tmt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.executable == "" {
				t.Skip("set TMT_GO_PARITY_NATIVE to a rebuilt native tmt")
			}
			sandbox := t.TempDir()
			// clitest refuses the default XDG_CONFIG_HOME/tmt root that
			// cli-process.ts uses as globalDir, so the root is explicit.
			root := filepath.Join(sandbox, "state")
			tripwireDir := filepath.Join(sandbox, "task-owned-tripwire")
			if err := os.Mkdir(tripwireDir, 0700); err != nil {
				t.Fatal(err)
			}
			script := "#!/bin/sh\nprintf \"%s\\n\" \"$*\" >> \"$TMT_TEST_TMUX_LOG\"\nexit 97\n"
			if err := os.WriteFile(filepath.Join(tripwireDir, "tmux"), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			home := filepath.Join(sandbox, "home")
			if err := os.Mkdir(home, 0700); err != nil {
				t.Fatal(err)
			}
			w := &workspaceWorld{t: t, ctx: ctx, executable: tc.executable, binary: tc.binary, root: root,
				database: filepath.Join(root, tc.database), config: filepath.Join(root, "config.json"),
				tripwire: filepath.Join(sandbox, "tmux-invocations.log"), sandbox: sandbox,
				env: map[string]string{
					"HOME": home, "XDG_CONFIG_HOME": filepath.Join(sandbox, "config"), tc.homeKey: root,
					"CODEX_HOME": filepath.Join(home, ".codex"), "TMT_AGENT": "1", "SHELL": "/bin/sh",
					"PATH":              tripwireDir + ":" + clitest.ToolPath,
					"TMT_TEST_TMUX_LOG": filepath.Join(sandbox, "tmux-invocations.log"),
				}}
			for _, entry := range tmuxtest.GuardEnv() {
				key, value, _ := strings.Cut(entry, "=")
				w.env[key] = value
			}
			test(t, w)
			w.requireNoTmux()
		})
	}
}

func (w *workspaceWorld) run(args ...string) ports.Bounded {
	w.t.Helper()
	env := make([]string, 0, len(w.env))
	for key, value := range w.env {
		env = append(env, key+"="+value)
	}
	slices.Sort(env)
	res, err := clitest.RunSpec(w.ctx, ports.ProcessSpec{Path: w.executable, Args: args, Dir: w.sandbox, Env: env,
		Timeout: 10 * time.Second, MaxOut: 1 << 20})
	if err != nil {
		w.t.Fatalf("%v: %v", args, err)
	}
	return res
}

func (w *workspaceWorld) store(socket string) string {
	sum := sha256.Sum256([]byte(socket))
	return filepath.Join(w.root, "workspace", hex.EncodeToString(sum[:]))
}

func (w *workspaceWorld) requireNoTmux() {
	w.t.Helper()
	if data, err := os.ReadFile(w.tripwire); !errors.Is(err, fs.ErrNotExist) {
		w.t.Fatalf("tmux was invoked: %q (%v)", data, err)
	}
}

func (w *workspaceWorld) requireNoDatabase() {
	w.t.Helper()
	if _, err := os.Lstat(w.database); !errors.Is(err, fs.ErrNotExist) {
		w.t.Fatalf("database was created: %v", err)
	}
}

func workspaceErrorCode(t *testing.T, res ports.Bounded) string {
	t.Helper()
	var body struct{ Error struct{ Code string } }
	if err := json.Unmarshal(res.Stdout, &body); err != nil {
		t.Fatalf("error JSON: %q (%v)", res.Stdout, err)
	}
	return body.Error.Code
}

func jsonValue(t *testing.T, data []byte) any {
	t.Helper()
	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatalf("JSON %q: %v", data, err)
	}
	return value
}

func jsonOf(t *testing.T, value any) any {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return jsonValue(t, data)
}

func requireJSONEqual(t *testing.T, label string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		gotText, _ := json.Marshal(got)
		wantText, _ := json.Marshal(want)
		t.Fatalf("%s:\n got %s\nwant %s", label, gotText, wantText)
	}
}

func shaHex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func directoryNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func directoryBytes(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	files := make(map[string][]byte)
	for _, name := range directoryNames(t, dir) {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		files[name] = data
	}
	return files
}

// workspace-show.test.ts snapshot(socket), with key order kept.
func tsWorkspaceSnapshot(socket string) map[string]any {
	return map[string]any{
		"version": 1, "capturedAtMs": 1,
		"server": map[string]any{"socket": socket, "process": map[string]any{"pid": 10, "start": "native-start"}, "id": nil},
		"sessions": []any{
			map[string]any{"id": "$1", "name": "work", "windows": []any{map[string]any{"index": 0, "window": "@1", "active": true}}},
			map[string]any{"id": "$2", "name": "linked", "windows": []any{map[string]any{"index": 2, "window": "@1", "active": true}}},
		},
		"windows": []any{map[string]any{"id": "@1", "name": "tools", "layout": "abcd,80x24,0,0,1",
			"visibleLayout": "abcd,80x24,0,0,1", "width": 80, "height": 24, "activePane": "%1"}},
		"panes": []any{tsWorkspacePane()},
	}
}

func tsWorkspacePane() map[string]any {
	return map[string]any{"id": "%1", "window": "@1", "index": 0, "left": 0, "top": 0, "width": 80, "height": 24,
		"cwd": "/work", "identity": nil, "command": nil}
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestWorkspaceShowRetainsTopologyAndLiteralExtensionArgvWithoutCreatingStoragePublishingOrInvokingTmuxProviders(t *testing.T) {
	forEachWorkspaceRuntime(t, func(t *testing.T, w *workspaceWorld) {
		socket := filepath.Join(w.sandbox, "gone-socket")
		directory := w.store(socket)
		if err := os.MkdirAll(directory, 0700); err != nil {
			t.Fatal(err)
		}
		latest := filepath.Join(directory, "latest.json")
		saved := tsWorkspaceSnapshot(socket)
		command := map[string]any{"argv": []any{"tmt", "example", "ui", "--tabs=a,b", "$(never executed)"},
			"owner": map[string]any{"pid": 20, "start": "owner-start"}}
		if err := os.WriteFile(latest, mustJSON(t, saved), 0600); err != nil {
			t.Fatal(err)
		}
		before, _ := os.ReadFile(latest)
		// Provider coordinates cannot cause caller-session learning in this inspection.
		w.env["CODEX_THREAD_ID"] = "unknown-thread"
		w.env["CLAUDE_CODE_SESSION_ID"] = "unknown-session"
		w.env["CLAUDE_PID"] = "20"
		result := w.run("workspace", "show", "--socket", socket, "--json")
		if result.ExitCode != 0 || len(result.Stderr) != 0 {
			t.Fatalf("show = %d stdout=%q stderr=%q", result.ExitCode, result.Stdout, result.Stderr)
		}
		plan := jsonValue(t, result.Stdout).(map[string]any)
		requireJSONEqual(t, "snapshot", plan["snapshot"], jsonOf(t, saved))
		requireJSONEqual(t, "sessions", plan["sessions"], jsonOf(t, []any{
			map[string]any{"session": "$1", "action": "create"}, map[string]any{"session": "$2", "action": "create"}}))
		requireJSONEqual(t, "panes", plan["panes"], jsonOf(t, []any{
			map[string]any{"pane": "%1", "action": "shell", "identity": nil, "resume": nil}}))
		if after, _ := os.ReadFile(latest); !bytes.Equal(after, before) {
			t.Fatalf("latest changed: %q", after)
		}
		if names := directoryNames(t, directory); !slices.Equal(names, []string{"latest.json"}) {
			t.Fatalf("store entries = %q", names)
		}
		w.requireNoDatabase()
		w.requireNoTmux()
		withCommand := jsonOf(t, saved).(map[string]any)
		pane := jsonOf(t, tsWorkspacePane()).(map[string]any)
		pane["command"] = jsonOf(t, command)
		withCommand["panes"] = []any{pane}
		if err := os.WriteFile(latest, mustJSON(t, withCommand), 0600); err != nil {
			t.Fatal(err)
		}
		human := w.run("workspace", "show", "--socket", socket)
		text := string(human.Stdout)
		if human.ExitCode != 0 || !regexp.MustCompile(`\(captured \d+d ago\)`).MatchString(text) ||
			strings.Contains(text, "(captured 1 ms)") || !strings.Contains(text, "relaunch recorded command") ||
			!strings.Contains(text, "--tabs=a,b") {
			t.Fatalf("human show = %d %q", human.ExitCode, text)
		}
		asJSON := jsonValue(t, w.run("workspace", "show", "--socket", socket, "--json").Stdout).(map[string]any)
		shown := asJSON["snapshot"].(map[string]any)
		requireJSONEqual(t, "command", shown["panes"].([]any)[0].(map[string]any)["command"], jsonOf(t, command))
		requireJSONEqual(t, "capturedAtMs", shown["capturedAtMs"], float64(1))
		// A wall-clock rollback cannot turn recovery age into an underflow.
		future := jsonOf(t, saved).(map[string]any)
		future["capturedAtMs"] = time.Now().UnixMilli() + 86_400_000
		if err := os.WriteFile(latest, mustJSON(t, future), 0600); err != nil {
			t.Fatal(err)
		}
		futureHuman := w.run("workspace", "show", "--socket", socket)
		if futureHuman.ExitCode != 0 || !strings.Contains(string(futureHuman.Stdout), "(captured just now)") {
			t.Fatalf("future show = %d %q", futureHuman.ExitCode, futureHuman.Stdout)
		}
	})
}

func TestWorkspaceShowRefusesAbsentMalformedOrSymlinkedSnapshotsWithoutInitializingOrRepairingThem(t *testing.T) {
	forEachWorkspaceRuntime(t, func(t *testing.T, w *workspaceWorld) {
		// Outside tmux the built-in store is selected; with no snapshot there it is not found.
		selection := w.run("workspace", "show", "--json")
		if selection.ExitCode != 3 || workspaceErrorCode(t, selection) != "WORKSPACE_SNAPSHOT_NOT_FOUND" {
			t.Fatalf("built-in selection = %d %q", selection.ExitCode, selection.Stdout)
		}
		if _, err := os.Lstat(filepath.Join(w.root, "workspace")); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("workspace store created: %v", err)
		}
		socket := filepath.Join(w.sandbox, "gone-socket")
		directory := w.store(socket)
		args := []string{"workspace", "show", "--socket", socket, "--json"}
		if res := w.run(args...); res.ExitCode != 1 {
			t.Fatalf("absent = %d %q", res.ExitCode, res.Stdout)
		}
		if _, err := os.Lstat(directory); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("socket store created: %v", err)
		}
		if err := os.MkdirAll(directory, 0700); err != nil {
			t.Fatal(err)
		}
		latest := filepath.Join(directory, "latest.json")
		if err := os.WriteFile(latest, []byte(`{"version":999}`), 0644); err != nil {
			t.Fatal(err)
		}
		if res := w.run(args...); res.ExitCode != 1 {
			t.Fatalf("malformed = %d %q", res.ExitCode, res.Stdout)
		}
		if data, _ := os.ReadFile(latest); string(data) != `{"version":999}` {
			t.Fatalf("malformed snapshot repaired: %q", data)
		}
		if err := os.Remove(latest); err != nil {
			t.Fatal(err)
		}
		foreign := filepath.Join(w.sandbox, "foreign.json")
		if err := os.WriteFile(foreign, mustJSON(t, tsWorkspaceSnapshot(socket)), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(foreign, latest); err != nil {
			t.Fatal(err)
		}
		if res := w.run(args...); res.ExitCode != 1 {
			t.Fatalf("symlinked = %d %q", res.ExitCode, res.Stdout)
		}
		if info, err := os.Lstat(latest); err != nil || info.Mode()&fs.ModeSymlink == 0 {
			t.Fatalf("symlink replaced: %v", err)
		}
		w.requireNoDatabase()
	})
}

func TestWorkspaceNamedCopiesExactBytesListsSelectsPerSocketEnforcesTheCapAndPermitsExplicitRemoval(t *testing.T) {
	forEachWorkspaceRuntime(t, func(t *testing.T, w *workspaceWorld) {
		socket := filepath.Join(w.sandbox, "gone-socket")
		directory := w.store(socket)
		if err := os.MkdirAll(directory, 0700); err != nil {
			t.Fatal(err)
		}
		latest := filepath.Join(directory, "latest.json")
		content := append(mustJSON(t, tsWorkspaceSnapshot(socket)), '\n')
		if err := os.WriteFile(latest, content, 0600); err != nil {
			t.Fatal(err)
		}
		digest := shaHex(content)
		cli := func(args ...string) ports.Bounded {
			t.Helper()
			return w.run(append(append([]string{"workspace"}, args...), "--socket", socket, "--json")...)
		}
		entry := func(name any, digest string, captured int) map[string]any {
			return map[string]any{"name": name, "digest": digest, "capturedAtMs": captured, "generation": nil,
				"panes": 1, "agents": 0, "protected": false, "shrink": false}
		}
		saved := cli("save", "work")
		if saved.ExitCode != 0 {
			t.Fatalf("save = %d %q", saved.ExitCode, saved.Stdout)
		}
		want := entry("work", digest, 1)
		want["version"], want["host"], want["socket"] = 1, "tmux", socket
		requireJSONEqual(t, "save", jsonValue(t, saved.Stdout), jsonOf(t, want))
		named := filepath.Join(directory, "saved-work.json")
		if data, err := os.ReadFile(named); err != nil || !bytes.Equal(data, content) {
			t.Fatalf("named bytes = %q (%v)", data, err)
		}
		if info, err := os.Stat(named); err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("named mode: %v %v", info, err)
		}
		duplicate := cli("save", "work")
		if duplicate.ExitCode != 5 || workspaceErrorCode(t, duplicate) != "WORKSPACE_SNAPSHOT_EXISTS" {
			t.Fatalf("duplicate = %d %q", duplicate.ExitCode, duplicate.Stdout)
		}
		preview := cli("show", "work")
		shown := jsonValue(t, preview.Stdout).(map[string]any)
		if preview.ExitCode != 0 || shown["name"] != "work" || shown["digest"] != digest {
			t.Fatalf("named preview = %d %q", preview.ExitCode, preview.Stdout)
		}
		requireJSONEqual(t, "named snapshot", shown["snapshot"], jsonOf(t, tsWorkspaceSnapshot(socket)))
		updated := tsWorkspaceSnapshot(socket)
		updated["capturedAtMs"] = 2
		updatedBytes := mustJSON(t, updated)
		if err := os.WriteFile(latest, updatedBytes, 0600); err != nil {
			t.Fatal(err)
		}
		listed := cli("ls")
		alias := cli("list")
		if alias.ExitCode != 0 || listed.ExitCode != 0 {
			t.Fatalf("ls = %d, list = %d", listed.ExitCode, alias.ExitCode)
		}
		requireJSONEqual(t, "list alias", jsonValue(t, alias.Stdout), jsonValue(t, listed.Stdout))
		requireJSONEqual(t, "ls", jsonValue(t, listed.Stdout), jsonOf(t, map[string]any{
			"version": 1, "host": "tmux", "socket": socket,
			"snapshots": []any{entry(nil, shaHex(updatedBytes), 2), entry("work", digest, 1)},
		}))
		if data, _ := os.ReadFile(named); !bytes.Equal(data, content) {
			t.Fatalf("named bytes changed: %q", data)
		}
		other := w.run("workspace", "ls", "--socket", socket+"-other", "--json")
		if other.ExitCode != 0 {
			t.Fatalf("other ls = %d %q", other.ExitCode, other.Stdout)
		}
		requireJSONEqual(t, "other snapshots", jsonValue(t, other.Stdout).(map[string]any)["snapshots"], []any{})
		for index := range 15 {
			if res := cli("save", fmt.Sprintf("name-%d", index)); res.ExitCode != 0 {
				t.Fatalf("save name-%d = %d %q", index, res.ExitCode, res.Stdout)
			}
		}
		limit := cli("save", "overflow")
		if limit.ExitCode != 1 || workspaceErrorCode(t, limit) != "WORKSPACE_SNAPSHOT_LIMIT" {
			t.Fatalf("cap = %d %q", limit.ExitCode, limit.Stdout)
		}
		if _, err := os.Lstat(filepath.Join(directory, "saved-overflow.json")); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("overflow written: %v", err)
		}
		if res := cli("rm", "work"); res.ExitCode != 0 {
			t.Fatalf("rm = %d %q", res.ExitCode, res.Stdout)
		}
		if _, err := os.Lstat(named); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("named kept: %v", err)
		}
		missing := cli("show", "work")
		if missing.ExitCode != 3 || workspaceErrorCode(t, missing) != "WORKSPACE_SNAPSHOT_NOT_FOUND" {
			t.Fatalf("missing = %d %q", missing.ExitCode, missing.Stdout)
		}
		if res := cli("save", "work"); res.ExitCode != 0 {
			t.Fatalf("resave = %d %q", res.ExitCode, res.Stdout)
		}
		if data, _ := os.ReadFile(named); !bytes.Equal(data, updatedBytes) {
			t.Fatalf("resaved bytes = %q", data)
		}
		for _, name := range directoryNames(t, directory) {
			if strings.HasSuffix(name, ".tmp") {
				t.Fatalf("temporary file left: %s", name)
			}
		}
		w.requireNoDatabase()
	})
}

func TestWorkspaceNamedRejectsChangedRawBytesBeforeAnyRestoreEffectAndReportsInvalidSyntaxAsUsageErrors(t *testing.T) {
	forEachWorkspaceRuntime(t, func(t *testing.T, w *workspaceWorld) {
		socket := filepath.Join(w.sandbox, "gone-socket")
		directory := w.store(socket)
		if err := os.MkdirAll(directory, 0700); err != nil {
			t.Fatal(err)
		}
		latest := filepath.Join(directory, "latest.json")
		if err := os.WriteFile(latest, mustJSON(t, tsWorkspaceSnapshot(socket)), 0600); err != nil {
			t.Fatal(err)
		}
		preview := w.run("workspace", "show", "--socket", socket, "--json")
		if preview.ExitCode != 0 {
			t.Fatalf("preview = %d %q", preview.ExitCode, preview.Stdout)
		}
		digest, _ := jsonValue(t, preview.Stdout).(map[string]any)["digest"].(string)
		// Change only bytes, retaining the same valid topology and selected socket.
		file, err := os.OpenFile(latest, os.O_APPEND|os.O_WRONLY, 0)
		if err == nil {
			_, err = file.WriteString("\n")
			err = errors.Join(err, file.Close())
		}
		if err != nil {
			t.Fatal(err)
		}
		changed, _ := os.ReadFile(latest)
		for _, flags := range [][]string{nil, {"--layout-only"}} {
			args := append(append([]string{"workspace", "restore"}, flags...), "--socket", socket, "--expect", digest, "--json")
			result := w.run(args...)
			if result.ExitCode != 5 || workspaceErrorCode(t, result) != "WORKSPACE_SNAPSHOT_CHANGED" || len(result.Stderr) != 0 {
				t.Fatalf("%v = %d %q %q", flags, result.ExitCode, result.Stdout, result.Stderr)
			}
			if data, _ := os.ReadFile(latest); !bytes.Equal(data, changed) {
				t.Fatalf("latest changed: %q", data)
			}
			w.requireNoDatabase()
			w.requireNoTmux()
			if names := directoryNames(t, directory); !slices.Equal(names, []string{"latest.json"}) {
				t.Fatalf("store entries = %q", names)
			}
		}
		for _, args := range [][]string{{"save", "../escape"}, {"rm", "latest"}, {"restore", "--expect", "invalid"}} {
			result := w.run(append(append([]string{"workspace"}, args...), "--json")...)
			if result.ExitCode != 1 || workspaceErrorCode(t, result) != "USAGE_ERROR" {
				t.Fatalf("%v = %d %q", args, result.ExitCode, result.Stdout)
			}
		}
	})
}

func TestWorkspaceGenerationGivesALayoutOnlyCommandWhenNoSavedGenerationRecordsAgentsWithoutEffects(t *testing.T) {
	forEachWorkspaceRuntime(t, func(t *testing.T, w *workspaceWorld) {
		socket := filepath.Join(w.sandbox, "gone-socket")
		directory := w.store(socket)
		if err := os.MkdirAll(directory, 0700); err != nil {
			t.Fatal(err)
		}
		content := mustJSON(t, tsWorkspaceSnapshot(socket))
		digest := shaHex(content)
		if err := os.WriteFile(filepath.Join(directory, "auto-"+digest+".json"), content, 0600); err != nil {
			t.Fatal(err)
		}
		generations := mustJSON(t, map[string]any{"version": 1, "protected": "g:" + digest,
			"entries": []any{map[string]any{"id": "g:" + digest, "capturedAtMs": 1, "panes": 1, "agents": 0, "shrink": false}}})
		if err := os.WriteFile(filepath.Join(directory, "generations.json"), generations, 0600); err != nil {
			t.Fatal(err)
		}
		before := directoryBytes(t, directory)
		result := w.run("workspace", "restore", "--socket", socket, "--json")
		var body struct {
			Error struct{ Code, Message string }
		}
		_ = json.Unmarshal(result.Stdout, &body)
		message := "No saved workspace records any agents. Nothing was restored. To restore only the layout, pick one from " +
			w.binary + " workspace ls and run " + w.binary + " workspace restore g:<generation> --layout-only."
		if result.ExitCode != 1 || body.Error.Code != "WORKSPACE_NO_AGENT_GENERATION" || body.Error.Message != message ||
			len(result.Stderr) != 0 {
			t.Fatalf("restore = %d %q %q", result.ExitCode, result.Stdout, result.Stderr)
		}
		requireJSONEqual(t, "store", jsonOf(t, directoryBytes(t, directory)), jsonOf(t, before))
		w.requireNoDatabase()
	})
}

func TestWorkspaceGenerationSelectsTheProtectedPreCrashInputAndRefusesASmallerJSONChoiceBeforeHostOrStorageEffects(t *testing.T) {
	forEachWorkspaceRuntime(t, func(t *testing.T, w *workspaceWorld) {
		socket := filepath.Join(w.sandbox, "gone-socket")
		directory := w.store(socket)
		if err := os.MkdirAll(directory, 0700); err != nil {
			t.Fatal(err)
		}
		rich := tsWorkspaceSnapshot(socket)
		panes := make([]any, 4)
		for index := range panes {
			pane := tsWorkspacePane()
			pane["id"], pane["index"] = fmt.Sprintf("%%%d", index+1), index
			pane["identity"] = map[string]any{"id": fmt.Sprintf("f8c8b6c0-3adc-452c-9a69-%012d", index+1),
				"name": fmt.Sprintf("worker-%d", index), "lifetime": "saved", "binding": fmt.Sprintf("binding-%d", index),
				"harness": nil, "session": nil, "mode": nil, "channel": nil}
			panes[index] = pane
		}
		rich["panes"] = panes
		small := jsonOf(t, rich).(map[string]any)
		small["capturedAtMs"] = 2
		small["server"].(map[string]any)["process"] = map[string]any{"pid": 11, "start": "restarted"}
		small["panes"] = small["panes"].([]any)[:1]
		var ids []string
		var entries []any
		for index, snapshot := range []any{rich, small} {
			content := mustJSON(t, snapshot)
			digest := shaHex(content)
			if err := os.WriteFile(filepath.Join(directory, "auto-"+digest+".json"), content, 0600); err != nil {
				t.Fatal(err)
			}
			count := len(jsonOf(t, snapshot).(map[string]any)["panes"].([]any))
			ids = append(ids, "g:"+digest)
			entries = append(entries, map[string]any{"id": "g:" + digest, "capturedAtMs": index + 1, "panes": count,
				"agents": count, "shrink": index == 1})
		}
		if err := os.WriteFile(filepath.Join(directory, "latest.json"), mustJSON(t, small), 0600); err != nil {
			t.Fatal(err)
		}
		generations := mustJSON(t, map[string]any{"version": 1, "protected": ids[0], "entries": entries})
		if err := os.WriteFile(filepath.Join(directory, "generations.json"), generations, 0600); err != nil {
			t.Fatal(err)
		}
		before := directoryBytes(t, directory)
		cli := func(args ...string) ports.Bounded {
			t.Helper()
			return w.run(append(append([]string{"workspace"}, args...), "--socket", socket, "--json")...)
		}
		preview := cli("show")
		shown := jsonValue(t, preview.Stdout).(map[string]any)
		if preview.ExitCode != 0 || shown["generation"] != ids[0] || shown["protected"] != true ||
			shown["requiresConfirmation"] != false {
			t.Fatalf("preview = %d %q", preview.ExitCode, preview.Stdout)
		}
		requireJSONEqual(t, "protected snapshot", shown["snapshot"], jsonOf(t, rich))
		listed := cli("ls")
		if listed.ExitCode != 0 {
			t.Fatalf("ls = %d %q", listed.ExitCode, listed.Stdout)
		}
		var summary []any
		for _, raw := range jsonValue(t, listed.Stdout).(map[string]any)["snapshots"].([]any) {
			entry := raw.(map[string]any)
			summary = append(summary, map[string]any{"generation": entry["generation"], "panes": entry["panes"],
				"agents": entry["agents"], "protected": entry["protected"], "shrink": entry["shrink"]})
		}
		requireJSONEqual(t, "ls generations", jsonOf(t, summary), jsonOf(t, []any{
			map[string]any{"generation": ids[1], "panes": 1, "agents": 1, "protected": false, "shrink": true},
			map[string]any{"generation": ids[0], "panes": 4, "agents": 4, "protected": true, "shrink": false},
		}))
		for _, flags := range [][]string{nil, {"--layout-only"}} {
			refusal := cli(append([]string{"restore", ids[1]}, flags...)...)
			var body struct {
				Error struct{ Code, Message string }
			}
			_ = json.Unmarshal(refusal.Stdout, &body)
			if refusal.ExitCode != 1 || body.Error.Code != "WORKSPACE_SMALLER_CONSENT_REQUIRED" ||
				!strings.Contains(body.Error.Message, "restore "+ids[1]+" --expect "+ids[1][2:]) || len(refusal.Stderr) != 0 {
				t.Fatalf("%v refusal = %d %q %q", flags, refusal.ExitCode, refusal.Stdout, refusal.Stderr)
			}
		}
		changed := cli("restore", ids[1], "--expect", ids[0][2:])
		if changed.ExitCode != 5 || workspaceErrorCode(t, changed) != "WORKSPACE_SNAPSHOT_CHANGED" {
			t.Fatalf("changed = %d %q", changed.ExitCode, changed.Stdout)
		}
		if missing := cli("show", "g:"+strings.Repeat("0", 64)); missing.ExitCode != 3 {
			t.Fatalf("missing generation = %d %q", missing.ExitCode, missing.Stdout)
		}
		requireJSONEqual(t, "store", jsonOf(t, directoryBytes(t, directory)), jsonOf(t, before))
		w.requireNoDatabase()
	})
}

func TestWorkspaceRefreshSilentlyPreservesCompleteTextJSONAndFailureCodesWhenPriorDataRefusesRefresh(t *testing.T) {
	forEachWorkspaceRuntime(t, func(t *testing.T, w *workspaceWorld) {
		socket := filepath.Join(w.sandbox, "absent-socket")
		w.env["TMUX"] = socket + ",10,0"
		w.env["TMUX_PANE"] = "%1"
		directory := w.store(socket)
		if err := os.MkdirAll(directory, 0700); err != nil {
			t.Fatal(err)
		}
		latest := filepath.Join(directory, "latest.json")
		const unknown = `{"version":999}`
		if err := os.WriteFile(latest, []byte(unknown), 0600); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{
			{"identity", "list"},
			{"identity", "list", "--json"},
			{"identity", "meta", "get", "missing", "--identity=missing"},
			{"identity", "meta", "get", "missing", "--identity=missing", "--json"},
		} {
			if err := os.WriteFile(w.config, []byte(`{"workspace":{"snapshotEnabled":false}}`), 0600); err != nil {
				t.Fatal(err)
			}
			original := w.run(args...)
			if err := os.WriteFile(w.config, []byte(`{"workspace":{"snapshotEnabled":true}}`), 0600); err != nil {
				t.Fatal(err)
			}
			refreshed := w.run(args...)
			want := 0
			if slices.Contains(args, "get") {
				want = 3
			}
			if refreshed.ExitCode != original.ExitCode || !bytes.Equal(refreshed.Stdout, original.Stdout) ||
				!bytes.Equal(refreshed.Stderr, original.Stderr) || refreshed.ExitCode != want {
				t.Fatalf("%v: refreshed %d %q %q, original %d %q %q", args, refreshed.ExitCode, refreshed.Stdout,
					refreshed.Stderr, original.ExitCode, original.Stdout, original.Stderr)
			}
			if data, _ := os.ReadFile(latest); string(data) != unknown {
				t.Fatalf("latest changed: %q", data)
			}
		}
	})
}

func TestWorkspaceRefreshSkipsSnapshotFilesystemEffectsOutsideASelectedPane(t *testing.T) {
	forEachWorkspaceRuntime(t, func(t *testing.T, w *workspaceWorld) {
		for _, coordinate := range []string{"", "malformed"} {
			if coordinate == "" {
				delete(w.env, "TMUX")
			} else {
				w.env["TMUX"] = coordinate
			}
			w.env["TMUX_PANE"] = "%1"
			result := w.run("identity", "list", "--json")
			if result.ExitCode != 0 || len(result.Stderr) != 0 {
				t.Fatalf("TMUX=%q: %d %q %q", coordinate, result.ExitCode, result.Stdout, result.Stderr)
			}
			if _, err := os.Lstat(filepath.Join(w.root, "workspace")); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("TMUX=%q created the workspace store: %v", coordinate, err)
			}
		}
	})
}

// Native grammar/workspace.rs value parsers fail while clap parses, with exit
// 1 and clap's invalid-value text, before any selection or store access.
func TestWorkspaceValueParsersMatchNative(t *testing.T) {
	cases := [][]string{
		{"save", "../escape"}, {"save", "latest"}, {"rm", "Bad"}, {"rm", "-x"},
		{"show", "bad!"}, {"show", "g:zz"}, {"restore", "g:zz"}, {"restore", ""},
		{"restore", "--expect", "invalid"}, {"show", "--host", "tmux"}, {"ls", "--host", "tmux"},
		{"restore", "--fresh"}, {"restore", "--layout-only", "--host", "pty"}, {"restore", "--host", "pty", "--socket", "/tmp/x"},
	}
	results := make(map[string][]string)
	forEachWorkspaceRuntime(t, func(t *testing.T, w *workspaceWorld) {
		for _, args := range cases {
			for _, json := range []bool{true, false} {
				argv := append([]string{"workspace"}, args...)
				if json {
					argv = append(argv, "--json")
				}
				res := w.run(argv...)
				results[w.binary] = append(results[w.binary], fmt.Sprintf("%q: %d %q %q", argv, res.ExitCode, res.Stdout, res.Stderr))
			}
		}
		w.requireNoDatabase()
		if _, err := os.Lstat(filepath.Join(w.root, "workspace")); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("workspace store created: %v", err)
		}
	})
	native, ok := results["tmt"]
	if !ok {
		return
	}
	goResults := results[flavor.Binary]
	if flavor.Binary == "tmt" {
		goResults, native = native[:len(cases)*2], native[len(cases)*2:]
	}
	for index := range native {
		// The isolated flavor prints its own binary name in usage lines.
		if strings.ReplaceAll(goResults[index], flavor.Binary+" ", "tmt ") != native[index] {
			t.Errorf("go     %s\nnative %s", goResults[index], native[index])
		}
	}
}

// Native json_document::parse in front of the workspace decoders
// (adapters/src/json_document.rs; workspace/wire.rs:137, generations.rs:62):
// a number in a saved workspace document means what JavaScript makes of it. A
// whole value written 1.0 or 1e3 reads as that integer; a fraction, or a value
// outside binary64 (read as null), is refused like any malformed document.
// Every expectation holds on both runtimes.
func TestWorkspaceDocumentsReadNumbersAsJavaScriptDoesLikeNative(t *testing.T) {
	forEachWorkspaceRuntime(t, func(t *testing.T, w *workspaceWorld) {
		socket := filepath.Join(w.sandbox, "gone-socket")
		directory := w.store(socket)
		if err := os.MkdirAll(directory, 0700); err != nil {
			t.Fatal(err)
		}
		latest := filepath.Join(directory, "latest.json")
		plain := string(mustJSON(t, tsWorkspaceSnapshot(socket)))
		write := func(path, text string) {
			t.Helper()
			if err := os.WriteFile(path, []byte(text), 0600); err != nil {
				t.Fatal(err)
			}
		}
		rewrite := func(text, pattern, replacement string) string {
			t.Helper()
			expression := regexp.MustCompile(pattern)
			if !expression.MatchString(text) {
				t.Fatalf("fixture has no %s: %s", pattern, text)
			}
			first := true
			return expression.ReplaceAllStringFunc(text, func(match string) string {
				if !first {
					return match
				}
				first = false
				return expression.ReplaceAllString(match, replacement)
			})
		}
		// The shown plan without what names the file's own bytes.
		shown := func(what string) any {
			t.Helper()
			result := w.run("workspace", "show", "--socket", socket, "--json")
			if result.ExitCode != 0 {
				t.Fatalf("%s: show = %d %q %q", what, result.ExitCode, result.Stdout, result.Stderr)
			}
			var value any
			if err := json.Unmarshal(result.Stdout, &value); err != nil {
				t.Fatalf("%s: %v in %q", what, err, result.Stdout)
			}
			var strip func(any)
			strip = func(node any) {
				switch node := node.(type) {
				case map[string]any:
					delete(node, "digest")
					for _, child := range node {
						strip(child)
					}
				case []any:
					for _, child := range node {
						strip(child)
					}
				}
			}
			strip(value)
			return value
		}
		refused := func(what string) string {
			t.Helper()
			result := w.run("workspace", "show", "--socket", socket, "--json")
			if result.ExitCode == 0 {
				t.Fatalf("%s: show accepted %q", what, result.Stdout)
			}
			return fmt.Sprintf("%d %s", result.ExitCode, workspaceErrorCode(t, result))
		}

		write(latest, plain)
		baseline := shown("plain integers")
		whole := rewrite(plain, `"version":1`, `"version":1.0`)
		whole = rewrite(whole, `"capturedAtMs":(\d+)`, `"capturedAtMs":${1}.0e0`)
		whole = rewrite(whole, `"pid":(\d+)`, `"pid":${1}e0`)
		write(latest, whole)
		if got := shown("float-form integers"); !reflect.DeepEqual(got, baseline) {
			t.Fatalf("float-form integers show %v, plain integers show %v", got, baseline)
		}
		write(latest, `{"version":999}`)
		malformed := refused("unsupported version")
		for what, text := range map[string]string{
			"fractional version":         rewrite(plain, `"version":1`, `"version":1.5`),
			"capturedAtMs past binary64": rewrite(plain, `"capturedAtMs":(\d+)`, `"capturedAtMs":1e400`),
			"fractional pid":             rewrite(plain, `"pid":(\d+)`, `"pid":${1}.5`),
		} {
			write(latest, text)
			if got := refused(what); got != malformed {
				t.Errorf("%s refused as %s, a malformed document as %s", what, got, malformed)
			}
			if data, _ := os.ReadFile(latest); string(data) != text {
				t.Errorf("%s: snapshot rewritten to %q", what, data)
			}
		}

		// The generations index is read the same way (generations.rs:62).
		if err := os.Remove(latest); err != nil {
			t.Fatal(err)
		}
		digest := shaHex([]byte(plain))
		write(filepath.Join(directory, "auto-"+digest+".json"), plain)
		index := func(captured, panes string) string {
			return `{"version":1,"protected":"g:` + digest + `","entries":[{"id":"g:` + digest +
				`","capturedAtMs":` + captured + `,"panes":` + panes + `,"agents":0,"shrink":false}]}`
		}
		listed := func(what, text string) (int, string) {
			t.Helper()
			write(filepath.Join(directory, "generations.json"), text)
			result := w.run("workspace", "ls", "--socket", socket, "--json")
			return result.ExitCode, string(result.Stdout)
		}
		status, integers := listed("plain index", index("1", "1"))
		if status != 0 {
			t.Fatalf("plain index: ls = %d %q", status, integers)
		}
		if status, floats := listed("float-form index", index("1e0", "1.0")); status != 0 || floats != integers {
			t.Fatalf("float-form index: ls = %d %q, plain index %q", status, floats, integers)
		}
		badStatus, bad := listed("unsupported index", `{"version":999,"entries":[]}`)
		if badStatus == 0 {
			t.Fatalf("unsupported index accepted: %q", bad)
		}
		for what, text := range map[string]string{
			"fractional panes":           index("1", "1.5"),
			"capturedAtMs past binary64": index("1e400", "1"),
		} {
			if status, out := listed(what, text); status != badStatus || out != bad {
				t.Errorf("%s: ls = %d %q, an unsupported index gives %d %q", what, status, out, badStatus, bad)
			}
		}
		w.requireNoTmux()
		w.requireNoDatabase()
	})
}
