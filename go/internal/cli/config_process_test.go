package cli

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/user"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// configWorld drives `config` through the built executable of each arm, like
// typescript/test/native/config.test.ts withSandbox: the global file sits in
// the explicit root, the workspace file in the process directory.
type configWorld struct {
	*cliProcessWorld
	local  string
	stores bool // a command other than config ran and may open storage
}

func forEachConfigRuntime(t *testing.T, test func(t *testing.T, w *configWorld)) {
	t.Helper()
	if flavor.Trial {
		t.Skip("the trial build reads the native root only")
	}
	forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		world := &configWorld{cliProcessWorld: w, local: w.workspaceFile(w.sandbox)}
		test(t, world)
		if !world.stores {
			w.requireNoDatabase()
		}
	})
}

func (w *configWorld) exec(dir string, env map[string]string, args ...string) (ports.Bounded, error) {
	return w.start(dir, env, nil, args...)
}

// start runs one command without failing the test, so callers may run it
// from another goroutine. env entries override the world's environment.
func (w *cliProcessWorld) start(dir string, env map[string]string, stdin []byte, args ...string) (ports.Bounded, error) {
	merged := maps.Clone(w.env)
	maps.Copy(merged, env)
	list := make([]string, 0, len(merged))
	for key, value := range merged {
		list = append(list, key+"="+value)
	}
	slices.Sort(list)
	return clitest.RunSpec(w.ctx, ports.ProcessSpec{Path: w.executable, Args: args, Dir: dir, Env: list, Stdin: stdin,
		Timeout: 10 * time.Second, MaxOut: 4 << 20})
}

// workspaceFile is the arm's settings file name in a directory.
func (w *cliProcessWorld) workspaceFile(dir string) string {
	if w.binary == "tmt" {
		return filepath.Join(dir, "tmt.json")
	}
	return filepath.Join(dir, flavor.WorkspaceFile)
}

// rootKey is the environment key that selects the arm's root.
func (w *cliProcessWorld) rootKey() string {
	if w.binary == "tmt" {
		return "TMT_HOME"
	}
	return flavor.EnvHome
}

func (w *configWorld) runIn(dir string, args ...string) ports.Bounded {
	w.t.Helper()
	result, err := w.exec(dir, nil, args...)
	if err != nil || result.Truncated || result.Signal != 0 {
		w.t.Fatalf("%q: %+v (%v)", args, result, err)
	}
	return result
}

func (w *configWorld) write(path, body string) {
	w.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		w.t.Fatal(err)
	}
}

func (w *configWorld) read(path string) string {
	w.t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		w.t.Fatal(err)
	}
	return string(body)
}

// requireJSON compares a file's parsed value with want, ignoring layout.
func (w *configWorld) requireJSON(path, want string) {
	w.t.Helper()
	var got, expected any
	body := w.read(path)
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		w.t.Fatalf("%s: %v: %q", path, err, body)
	}
	if err := json.Unmarshal([]byte(want), &expected); err != nil {
		w.t.Fatal(err)
	}
	if !reflect.DeepEqual(got, expected) {
		w.t.Fatalf("%s is %s, want %s", path, body, want)
	}
}

func (w *configWorld) requireAbsent(path string) {
	w.t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		w.t.Fatalf("%s exists (%v)", path, err)
	}
}

// files is cli-process.ts fileSnapshot: every regular file's bytes.
func (w *configWorld) files() map[string]string {
	w.t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(w.sandbox, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		body, err := os.ReadFile(path)
		files[path] = string(body)
		return err
	})
	if err != nil {
		w.t.Fatal(err)
	}
	return files
}

func (w *configWorld) unchanged(before map[string]string, what string) {
	w.t.Helper()
	if after := w.files(); !maps.Equal(before, after) {
		w.t.Fatalf("%s changed files:\nbefore %q\nafter  %q", what, before, after)
	}
}

func (w *configWorld) ok(args ...string) {
	w.t.Helper()
	if doc := w.jsonCommand(args...); !reflect.DeepEqual(doc, map[string]any{"ok": true}) {
		w.t.Fatalf("%q: %v", args, doc)
	}
}

// refused runs args with --json and requires exit 1 with error code.
func (w *configWorld) refused(code string, args ...string) map[string]any {
	w.t.Helper()
	result := w.run(append(args, "--json")...)
	var doc struct {
		Error map[string]any `json:"error"`
	}
	if result.ExitCode != 1 || json.Unmarshal(result.Stdout, &doc) != nil || doc.Error["code"] != code || doc.Error["message"] == "" {
		w.t.Fatalf("%q: want exit 1 and %s, got exit %d stdout %q stderr %q", args, code, result.ExitCode, result.Stdout, result.Stderr)
	}
	return doc.Error
}

// refusedUnchanged is refused plus an unchanged sandbox.
func (w *configWorld) refusedUnchanged(code string, args ...string) {
	w.t.Helper()
	before := w.files()
	w.refused(code, args...)
	w.unchanged(before, strings.Join(args, " "))
}

func (w *configWorld) show(args ...string) map[string]any {
	w.t.Helper()
	if len(args) == 0 {
		args = []string{"config", "show"}
	}
	return w.jsonCommand(args...)
}

// field reads a dotted path such as "resolved.theme.base".
func field(doc map[string]any, path string) any {
	var value any = doc
	for _, key := range strings.Split(path, ".") {
		object, _ := value.(map[string]any)
		value = object[key]
	}
	return value
}

func (w *configWorld) requireFields(doc map[string]any, want map[string]any) {
	w.t.Helper()
	for path, value := range want {
		if got := field(doc, path); !reflect.DeepEqual(got, value) {
			w.t.Fatalf("%s = %#v, want %#v in %v", path, got, value, doc)
		}
	}
}

var humanColumns = regexp.MustCompile(`\s{2,}`)

// humanRow finds the `config show` row for key and splits its columns.
func humanRow(stdout []byte, key string) []string {
	for _, line := range strings.Split(string(stdout), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, key+" ") {
			return humanColumns.Split(line, -1)
		}
	}
	return nil
}

func loginForConfig(t *testing.T) string {
	account, err := user.LookupId(strconv.Itoa(os.Getuid()))
	if err != nil {
		t.Fatal(err)
	}
	return account.Username
}

func defaultResolved(login string) string {
	return `{"preambleMode":"always","preambleEvery":3,"pasteEnterDelayMs":500,
		"defaults":{"timeout":180,"pollInterval":1,"captureLines":100,"preambleEvery":3,"pasteEnterDelayMs":500},
		"exchange":{"retentionDays":90},"ui":{"paneBadge":"on"},"user":{"name":` + strconv.Quote(login) + `},
		"notifications":{"replyBatchWindowMs":5000,"typingQuietMs":2000},"experimental":{"channel":false},
		"notes":{"compactionReminder":true},"workspace":{"snapshotEnabled":true,"snapshotIntervalMs":60000},"service":{"mode":"auto"},"theme":{}}`
}

const defaultSources = `{"exchange":{"retentionDays":"default"},"ui":{"paneBadge":"default"},"user":{"name":"default"},
	"notifications":{"replyBatchWindowMs":"default","typingQuietMs":"default"},"experimental":{"channel":"default"},
	"notes":{"compactionReminder":"default"},"workspace":{"snapshotEnabled":"default","snapshotIntervalMs":"default"},"service":{"mode":"default"},"theme":"default"}`

func requireDocument(t *testing.T, doc map[string]any, key string, want any) {
	t.Helper()
	if !reflect.DeepEqual(doc[key], want) {
		got, _ := json.Marshal(doc[key])
		expected, _ := json.Marshal(want)
		t.Fatalf("%s = %s, want %s", key, got, expected)
	}
}

// Ported from native config.test.ts: concurrent writes, opaque project data
// and no sibling lock or staging file.
func TestConfigProcessConcurrentLocalWritesKeepOpaqueData(t *testing.T) {
	forEachConfigRuntime(t, func(t *testing.T, w *configWorld) {
		w.write(w.local, `{"future":{"keep":true}}`)
		var wait sync.WaitGroup
		results := make([]ports.Bounded, 2)
		errs := make([]error, 2)
		for i, edit := range [][2]string{{"preambleEvery", "7"}, {"pasteEnterDelayMs", "17"}} {
			wait.Add(1)
			go func() {
				defer wait.Done()
				results[i], errs[i] = w.exec(w.sandbox, nil, "config", "set", edit[0], edit[1], "--json")
			}()
		}
		wait.Wait()
		for i, result := range results {
			if errs[i] != nil || result.ExitCode != 0 || strings.TrimSpace(string(result.Stdout)) != `{"ok":true}` {
				t.Fatalf("edit %d: %+v (%v)", i, result, errs[i])
			}
		}
		w.requireJSON(w.local, `{"future":{"keep":true},"$config":{"preambleEvery":7,"pasteEnterDelayMs":17}}`)
		entries, err := os.ReadDir(filepath.Dir(w.local))
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if strings.HasSuffix(entry.Name(), ".tmt-staging") || strings.HasSuffix(entry.Name(), ".lock") {
				t.Fatalf("left %s beside the workspace file", entry.Name())
			}
		}
	})
}

func TestConfigProcessThemeBases(t *testing.T) {
	const valid = "tmt, tmt-light, terminal, mono"
	// Ported: sets every CLI theme base globally while preserving token
	// overrides and opaque keys.
	t.Run("sets every base", func(t *testing.T) {
		forEachConfigRuntime(t, func(t *testing.T, w *configWorld) {
			original := `{"theme":{"base":"terminal","waiting":"#e0a458","muted":"bright black"},"defaults":{"timeout":30,"future":[1,"keep"]},"preambleMode":"disabled","future":{"arbitrary":[true,null,{"nested":"keep"}]}}`
			w.write(w.config, original)
			local := `{"$config":{"preambleEvery":7},"future":"untouched"}`
			w.write(w.local, local)
			for _, base := range []string{"tmt", "tmt-light", "terminal", "mono"} {
				w.ok("config", "set", "--global", "theme.base", base)
				w.requireJSON(w.config, strings.Replace(original, `"base":"terminal"`, `"base":"`+base+`"`, 1))
				w.requireFields(w.show(), map[string]any{"resolved.theme.base": base, "resolved.theme.waiting": "#e0a458", "sources.theme": "global"})
				human := w.run("config", "show")
				if row := humanRow(human.Stdout, "theme.base"); human.ExitCode != 0 || !slices.Equal(row, []string{"theme.base", base, "global", "global CLI", valid}) {
					t.Fatalf("theme.base row %q in %q", row, human.Stdout)
				}
				if w.read(w.local) != local {
					t.Fatal("the workspace file changed")
				}
			}
		})
	})
	// Ported: lists valid bases on invalid writes and leaves both files unchanged.
	t.Run("invalid bases", func(t *testing.T) {
		forEachConfigRuntime(t, func(t *testing.T, w *configWorld) {
			for _, base := range []string{"unknown", "auto", "TMT", "tmt ", ""} {
				before := w.files()
				args := []string{"config", "set", "--global", "theme.base", base}
				human := w.run(args...)
				if want := "error: Invalid value for theme.base: " + base + "\nhint: Valid bases: " + valid + "\n"; human.ExitCode != 1 || len(human.Stdout) != 0 || string(human.Stderr) != want {
					t.Fatalf("%q: exit %d stdout %q stderr %q", base, human.ExitCode, human.Stdout, human.Stderr)
				}
				refusal := w.refused("ERROR", args...)
				if !reflect.DeepEqual(refusal, map[string]any{"code": "ERROR", "message": "Invalid value for theme.base: " + base + ".", "suggestion": "Valid bases: " + valid}) {
					t.Fatalf("%q: %v", base, refusal)
				}
				w.unchanged(before, base)
			}
			global := `{"theme":{"base":"mono","waiting":"blue"},"future":1}`
			w.write(w.config, global)
			w.write(w.local, `{"$config":{"preambleEvery":7},"theme":{"base":"tmt"}}`)
			for _, args := range [][]string{
				{"config", "set", "theme.base", "tmt"},
				{"config", "set", "--global", "theme.base", "auto"},
				{"config", "set", "--global", "theme.waiting", "red"},
				{"config", "rm", "theme.base"},
			} {
				w.refusedUnchanged("ERROR", args...)
			}
			w.ok("config", "rm")
			if w.read(w.config) != global {
				t.Fatal("config rm changed the global file")
			}
			w.requireJSON(w.local, `{"theme":{"base":"tmt"}}`)
		})
	})
	// Ported: creates an absent theme and refuses malformed containers
	// without overwriting them.
	t.Run("malformed containers", func(t *testing.T) {
		forEachConfigRuntime(t, func(t *testing.T, w *configWorld) {
			args := []string{"config", "set", "--global", "theme.base", "tmt-light"}
			w.ok(args...)
			w.requireJSON(w.config, `{"theme":{"base":"tmt-light"}}`)
			w.requireFields(w.show(), map[string]any{"resolved.theme.base": "tmt-light", "sources.theme": "global", "themeError": nil})
			for _, theme := range []string{"null", `"mono"`, "3", `["tmt"]`} {
				w.write(w.config, `{"theme":`+theme+`,"future":"keep"}`)
				w.refusedUnchanged("CONFIG_ERROR", args...)
				w.show()
			}
		})
	})
	// Ported: reports the theme as written, names a bad key without failing,
	// and never lets it break a command.
	t.Run("bad theme keys", func(t *testing.T) {
		forEachConfigRuntime(t, func(t *testing.T, w *configWorld) {
			w.write(w.config, `{"theme":{"base":"tmt-light","waiting":"#e0a458"}}`)
			w.requireFields(w.show(), map[string]any{"resolved.theme.base": "tmt-light", "resolved.theme.waiting": "#e0a458", "sources.theme": "global", "themeError": nil})
			human := w.run("config", "show")
			if human.ExitCode != 0 || !regexp.MustCompile(`theme\.base\s+tmt-light`).Match(human.Stdout) || !regexp.MustCompile(`theme\.waiting\s+#e0a458`).Match(human.Stdout) {
				t.Fatalf("human show %q", human.Stdout)
			}
			for _, tc := range []struct{ theme, key string }{
				{`{"waiting":"orange"}`, "theme.waiting"}, {`{"base":"dark"}`, "theme.base"},
				{`{"error":"red"}`, "theme.error"}, {`{"waiting":3}`, "theme.waiting"}, {`["tmt"]`, "theme"},
			} {
				w.write(w.config, `{"theme":`+tc.theme+`}`)
				doc := w.show()
				if message, _ := field(doc, "themeError.message").(string); field(doc, "themeError.key") != tc.key || message == "" || field(doc, "paths.global") != w.config {
					t.Fatalf("%s: %v", tc.theme, doc)
				}
				if human := w.run("config", "show"); human.ExitCode != 0 || !strings.Contains(string(human.Stderr), tc.key) {
					t.Fatalf("%s: human exit %d stderr %q", tc.theme, human.ExitCode, human.Stderr)
				}
				w.stores = true
				w.jsonCommand("ls")
			}
		})
	})
}

func TestConfigProcessGlobalOnlySettings(t *testing.T) {
	// Ported: shows the pane badge on by default and keeps an explicit off.
	t.Run("pane badge", func(t *testing.T) {
		forEachConfigRuntime(t, func(t *testing.T, w *configWorld) {
			w.requireFields(w.show("config"), map[string]any{"resolved.ui.paneBadge": "on", "sources.ui.paneBadge": "default"})
			w.ok("config", "set", "ui.paneBadge", "off", "--global")
			w.requireFields(w.show("config"), map[string]any{"resolved.ui.paneBadge": "off", "sources.ui.paneBadge": "global"})
		})
	})
	// Ported: sets and shows the person name the Core identity takes, global only.
	t.Run("user name", func(t *testing.T) {
		forEachConfigRuntime(t, func(t *testing.T, w *configWorld) {
			w.requireFields(w.show("config"), map[string]any{"resolved.user.name": loginForConfig(t), "sources.user.name": "default"})
			w.ok("config", "set", "user.name", "Ben", "--global")
			w.requireFields(w.show("config"), map[string]any{"resolved.user.name": "Ben", "sources.user.name": "global"})
			w.requireJSON(w.config, `{"user":{"name":"Ben"}}`)
			human := w.run("config", "show")
			if row := humanRow(human.Stdout, "user.name"); !slices.Equal(row, []string{"user.name", "Ben", "global", "global CLI", "a name of 1 to 64 characters that is not a pane target"}) {
				t.Fatalf("user.name row %q", row)
			}
			before := w.files()
			for _, value := range []string{"", "%1", strings.Repeat("a", 65)} {
				if result := w.run("config", "set", "user.name", value, "--global"); result.ExitCode != 1 {
					t.Fatalf("%q accepted: %+v", value, result)
				}
			}
			if result := w.run("config", "set", "user.name", "Ben"); result.ExitCode != 1 {
				t.Fatalf("local user.name accepted: %+v", result)
			}
			w.refused("ERROR", "config", "rm", "user.name")
			w.unchanged(before, "refused user.name edits")
			w.requireFields(w.show("config"), map[string]any{"resolved.user.name": "Ben", "sources.user.name": "global"})
		})
	})
	// Ported: edits default-on workspace snapshot policy globally and
	// preserves opaque siblings.
	t.Run("workspace snapshots", func(t *testing.T) {
		forEachConfigRuntime(t, func(t *testing.T, w *configWorld) {
			w.requireFields(w.show(), map[string]any{
				"resolved.workspace.snapshotEnabled": true, "resolved.workspace.snapshotIntervalMs": 60000.0,
				"sources.workspace.snapshotEnabled": "default", "sources.workspace.snapshotIntervalMs": "default"})
			w.write(w.config, `{"workspace":{"future":["keep"]},"other":7}`)
			w.ok("config", "set", "--global", "workspace.snapshotEnabled", "false")
			w.ok("config", "set", "--global", "workspace.snapshotIntervalMs", "0")
			w.requireJSON(w.config, `{"workspace":{"future":["keep"],"snapshotEnabled":false,"snapshotIntervalMs":0},"other":7}`)
			for _, args := range [][]string{
				{"config", "set", "workspace.snapshotEnabled", "true"},
				{"config", "rm", "workspace.snapshotEnabled"},
				{"config", "set", "--global", "workspace.snapshotEnabled", "1"},
				{"config", "set", "--global", "workspace.snapshotIntervalMs", "2147483648"},
			} {
				w.refusedUnchanged("ERROR", args...)
			}
			w.requireAbsent(filepath.Join(w.root, "workspace"))
		})
	})
	t.Run("background clock mode", func(t *testing.T) {
		forEachConfigRuntime(t, func(t *testing.T, w *configWorld) {
			w.write(w.config, `{"service":{"future":1}}`)
			w.ok("config", "set", "--global", "service.mode", "manual")
			w.requireFields(w.show(), map[string]any{"resolved.service.mode": "manual", "sources.service.mode": "global"})
			w.requireJSON(w.config, `{"service":{"future":1,"mode":"manual"}}`)
			w.refusedUnchanged("ERROR", "config", "set", "service.mode", "auto")
			w.refusedUnchanged("ERROR", "config", "set", "--global", "service.mode", "off")
		})
	})
	// Ported: keeps experimental channels off by default and validates
	// global-only opt-in without launch effects.
	t.Run("experimental channel", func(t *testing.T) {
		forEachConfigRuntime(t, func(t *testing.T, w *configWorld) {
			w.requireFields(w.show(), map[string]any{"resolved.experimental.channel": false, "sources.experimental.channel": "default"})
			for _, driver := range []string{"claude", "codex"} {
				for _, args := range [][]string{
					{"run", "--channel", "Agent", driver}, {"run", "--resume", "--channel", "Agent"}, {"resume", "--channel", "Agent"},
				} {
					before := w.files()
					result := w.run(args...)
					if result.ExitCode != 1 || strings.TrimSpace(string(result.Stderr)) != "error: Message channels require experimental.channel=true" {
						t.Fatalf("%q: exit %d stderr %q", args, result.ExitCode, result.Stderr)
					}
					w.unchanged(before, strings.Join(args, " "))
				}
			}
			w.write(w.config, `{"experimental":{"future":"keep"}}`)
			for _, value := range []string{"true", "false"} {
				if result := w.run("config", "set", "--global", "experimental.channel", value); result.ExitCode != 0 {
					t.Fatalf("set %s: %+v", value, result)
				}
				w.requireJSON(w.config, `{"experimental":{"future":"keep","channel":`+value+`}}`)
			}
			for _, args := range [][]string{
				{"config", "set", "experimental.channel", "true"},
				{"config", "rm", "experimental.channel"},
				{"config", "set", "--global", "experimental.channel", "1"},
			} {
				w.refusedUnchanged("ERROR", args...)
			}
			for _, value := range []string{`"true"`, "1", "null", "{}"} {
				w.write(w.config, `{"experimental":{"channel":`+value+`}}`)
				w.refused("CONFIG_ERROR", "config", "show")
			}
		})
	})
	// Ported: edits the global notes reminder boolean without creating notes
	// or storage.
	t.Run("notes reminder", func(t *testing.T) {
		forEachConfigRuntime(t, func(t *testing.T, w *configWorld) {
			w.write(w.config, `{"notes":{"future":"keep"}}`)
			w.ok("config", "set", "notes.compactionReminder", "false", "--global")
			w.requireJSON(w.config, `{"notes":{"future":"keep","compactionReminder":false}}`)
			w.requireFields(w.show(), map[string]any{"resolved.notes.compactionReminder": false, "sources.notes.compactionReminder": "global"})
			for _, args := range [][]string{
				{"config", "set", "notes.compactionReminder", "true"},
				{"config", "rm", "notes.compactionReminder"},
				{"config", "set", "notes.compactionReminder", "1", "--global"},
				{"config", "set", "notes.compactionReminder", "TRUE", "--global"},
			} {
				w.refusedUnchanged("ERROR", args...)
			}
			for _, value := range []string{`"false"`, "0", "null", "{}"} {
				w.write(w.config, `{"notes":{"compactionReminder":`+value+`}}`)
				w.refused("CONFIG_ERROR", "config", "show")
			}
			w.requireAbsent(filepath.Join(w.root, "notes"))
		})
	})
	// Ported: edits global notification windows, preserves siblings and
	// rejects local writes.
	t.Run("notification windows", func(t *testing.T) {
		forEachConfigRuntime(t, func(t *testing.T, w *configWorld) {
			w.write(w.config, `{"notifications":{"future":"keep"}}`)
			w.ok("config", "set", "notifications.replyBatchWindowMs", "0", "--global")
			w.ok("config", "set", "notifications.typingQuietMs", "1200", "--global")
			w.requireJSON(w.config, `{"notifications":{"future":"keep","replyBatchWindowMs":0,"typingQuietMs":1200}}`)
			for _, args := range [][]string{
				{"config", "set", "notifications.replyBatchWindowMs", "1"},
				{"config", "clear", "notifications.typingQuietMs"},
				{"config", "set", "notifications.replyBatchWindowMs", "60001", "--global"},
				{"config", "set", "notifications.typingQuietMs", "2s", "--global"},
			} {
				w.refusedUnchanged("ERROR", args...)
			}
			w.requireFields(w.show(), map[string]any{
				"resolved.notifications.replyBatchWindowMs": 0.0, "resolved.notifications.typingQuietMs": 1200.0,
				"sources.notifications.replyBatchWindowMs": "global", "sources.notifications.typingQuietMs": "global"})
		})
	})
	// Ported: keeps global-only settings out of local edits and ignores
	// opaque local copies.
	t.Run("local copies ignored", func(t *testing.T) {
		forEachConfigRuntime(t, func(t *testing.T, w *configWorld) {
			w.write(w.local, `{"$config":{"exchange":{"retentionDays":1},"ui":{"paneBadge":"on"},"future":true}}`)
			for _, args := range [][]string{
				{"config", "set", "exchange.retentionDays", "1"}, {"config", "set", "ui.paneBadge", "on"},
				{"config", "clear", "exchange.retentionDays"}, {"config", "clear", "ui.paneBadge"},
			} {
				w.refusedUnchanged("ERROR", args...)
			}
			before := w.files()
			w.requireFields(w.show("config"), map[string]any{"resolved.exchange.retentionDays": 90.0, "resolved.ui.paneBadge": "on"})
			w.unchanged(before, "config")
		})
	})
}

func TestConfigProcessShow(t *testing.T) {
	// Ported: renders resolved configuration values with their sources in
	// human mode.
	t.Run("human rows", func(t *testing.T) {
		forEachConfigRuntime(t, func(t *testing.T, w *configWorld) {
			w.write(w.config, `{"preambleMode":"disabled","defaults":{"preambleEvery":7,"timeout":30},"exchange":{"retentionDays":365},"ui":{"paneBadge":"on"}}`)
			w.write(w.local, `{"$config":{"preambleEvery":0}}`)
			before := w.files()
			result := w.run("config", "show")
			if result.ExitCode != 0 || len(result.Stderr) != 0 || !strings.HasPrefix(string(result.Stdout), "SETTINGS\n") {
				t.Fatalf("exit %d stdout %q stderr %q", result.ExitCode, result.Stdout, result.Stderr)
			}
			var rows [][]string
			for _, line := range strings.Split(string(result.Stdout), "\n") {
				line = strings.TrimSpace(line)
				for _, prefix := range []string{"preamble", "pasteEnter", "defaults.", "exchange.", "ui.", "notifications.", "experimental.", "notes."} {
					if strings.HasPrefix(line, prefix) {
						rows = append(rows, humanColumns.Split(line, -1))
						break
					}
				}
			}
			want := [][]string{
				{"experimental.channel", "false", "default", "global CLI", "true or false"},
				{"notes.compactionReminder", "true", "default", "global CLI", "true or false"},
				{"notifications.replyBatchWindowMs", "5000", "default", "global CLI", "an integer from 0 through 60000 milliseconds"},
				{"notifications.typingQuietMs", "2000", "default", "global CLI", "an integer from 0 through 30000 milliseconds"},
				{"preambleMode", "disabled", "global", "local/global CLI", "'always' or 'disabled'"},
				{"preambleEvery", "0", "local", "local/global CLI", "a safe non-negative integer"},
				{"pasteEnterDelayMs", "500", "default", "local/global CLI", "a finite number from 0 through 2147483647"},
				{"defaults.timeout", "30", "global", "global file only", "a finite positive number no greater than 86400"},
				{"defaults.pollInterval", "1", "default", "global file only", "a finite positive number"},
				{"defaults.captureLines", "100", "default", "global file only", "an integer from 0 through 2147483647"},
				{"exchange.retentionDays", "365", "global", "global CLI", "an integer from 1 through 3650"},
				{"ui.paneBadge", "on", "global", "global CLI", "'on' or 'off'"},
			}
			if !reflect.DeepEqual(rows, want) {
				t.Fatalf("rows\n%q\nwant\n%q", rows, want)
			}
			local, err := filepath.EvalSymlinks(w.local)
			if err != nil {
				t.Fatal(err)
			}
			for _, part := range []string{
				"hint: CLI numeric writes use unsigned decimal integers; config rm removes local overrides only\n",
				"\nPATHS\n", "  global  " + w.config + "\n", "  local   " + local + "\n",
			} {
				if !strings.Contains(string(result.Stdout), part) {
					t.Fatalf("no %q in %q", part, result.Stdout)
				}
			}
			w.unchanged(before, "config show")
		})
	})
	// Ported: projects exact built-in defaults when config sections are omitted.
	t.Run("built-in defaults", func(t *testing.T) {
		forEachConfigRuntime(t, func(t *testing.T, w *configWorld) {
			w.write(w.config, `{"futureGlobal":{"keep":true}}`)
			w.write(w.local, `{"keep":true}`)
			before := w.files()
			doc := w.show()
			requireDocument(t, doc, "resolved", jsonValue(t, []byte(defaultResolved(loginForConfig(t)))))
			sources := jsonValue(t, []byte(defaultSources)).(map[string]any)
			maps.Copy(sources, map[string]any{"preambleMode": "default", "preambleEvery": "default", "pasteEnterDelayMs": "default"})
			requireDocument(t, doc, "sources", sources)
			w.unchanged(before, "config show")
		})
	})
	// Ported: projects zero values with local precedence while omitting
	// opaque keys.
	t.Run("zero values and local precedence", func(t *testing.T) {
		forEachConfigRuntime(t, func(t *testing.T, w *configWorld) {
			w.write(w.config, `{"preambleMode":"disabled","mode":"retired-global-mode","futureGlobal":{"keep":true},"defaults":{"timeout":86400,"pollInterval":0.25,"captureLines":0,"preambleEvery":7,"pasteEnterDelayMs":1.5,"maxCaptureLines":999,"futureDefault":"opaque"}}`)
			w.write(w.local, `{"keep":{"value":true},"$config":{"mode":"retired-local-mode","preambleMode":"always","preambleEvery":0,"futureLocal":["opaque"]}}`)
			before := w.files()
			doc := w.show()
			resolved := jsonValue(t, []byte(defaultResolved(loginForConfig(t)))).(map[string]any)
			maps.Copy(resolved, map[string]any{"preambleEvery": 0.0, "pasteEnterDelayMs": 1.5,
				"defaults": jsonValue(t, []byte(`{"timeout":86400,"pollInterval":0.25,"captureLines":0,"preambleEvery":0,"pasteEnterDelayMs":1.5}`))})
			requireDocument(t, doc, "resolved", resolved)
			sources := jsonValue(t, []byte(defaultSources)).(map[string]any)
			maps.Copy(sources, map[string]any{"preambleMode": "local", "preambleEvery": "local", "pasteEnterDelayMs": "global"})
			requireDocument(t, doc, "sources", sources)
			w.unchanged(before, "config show")
		})
	})
	// Ported: accepts a safe preamble frequency above the timer delay bound.
	t.Run("preamble frequency above the timer bound", func(t *testing.T) {
		forEachConfigRuntime(t, func(t *testing.T, w *configWorld) {
			global := `{"defaults":{"preambleEvery":2147483648}}`
			w.write(w.config, global)
			w.requireFields(w.show(), map[string]any{"resolved.preambleEvery": 2147483648.0,
				"resolved.defaults.preambleEvery": 2147483648.0, "sources.preambleEvery": "global"})
			if w.read(w.config) != global {
				t.Fatal("config show rewrote the global file")
			}
		})
	})
	// Ported: retains JavaScript numeric semantics and insertion order in
	// opaque fields.
	t.Run("JavaScript numbers", func(t *testing.T) {
		forEachConfigRuntime(t, func(t *testing.T, w *configWorld) {
			bytes := `{"zFuture":9007199254740993,"aFuture":{"values":[1e400,-1e400,-0,3]},"preambleMode":"always"}`
			w.write(w.config, bytes)
			w.requireFields(w.show("config"), map[string]any{"resolved.preambleMode": "always"})
			if w.read(w.config) != bytes {
				t.Fatal("config rewrote the global file")
			}
			w.ok("config", "set", "preambleMode", "disabled", "--global")
			// JSON.stringify(JSON.parse(bytes), null, 2) with the edit applied.
			want := "{\n  \"zFuture\": 9007199254740992,\n  \"aFuture\": {\n    \"values\": [\n      null,\n      null,\n      0,\n      3\n    ]\n  },\n  \"preambleMode\": \"disabled\"\n}\n"
			if got := w.read(w.config); got != want {
				t.Fatalf("global file %q, want %q", got, want)
			}
			w.write(w.config, `{"defaults":{"timeout":1e400}}`)
			if message, _ := w.refused("CONFIG_ERROR", "config")["message"].(string); !strings.Contains(message, "(defaults.timeout)") {
				t.Fatalf("message %q", message)
			}
		})
	})
	// Ported: validates known settings and containers before projecting
	// overrides.
	t.Run("invalid known settings", func(t *testing.T) {
		forEachConfigRuntime(t, func(t *testing.T, w *configWorld) {
			for _, tc := range [][2]string{
				{`null`, `{}`}, {`[]`, `{}`}, {`{"defaults":null}`, `{}`}, {`{"exchange":[]}`, `{}`},
				{`{"ui":{"paneBadge":true}}`, `{}`}, {`{"defaults":{"timeout":"180"}}`, `{}`},
				{`{"defaults":{"pollInterval":0}}`, `{}`}, {`{"defaults":{"captureLines":0.5}}`, `{}`},
				{`{"exchange":{"retentionDays":3651}}`, `{}`},
				{`{"defaults":{"preambleEvery":null}}`, `{"$config":{"preambleEvery":3}}`},
				{`{}`, `{"$config":[]}`}, {`{}`, `{"$config":{"pasteEnterDelayMs":null}}`},
			} {
				w.write(w.config, tc[0])
				w.write(w.local, tc[1])
				w.refusedUnchanged("CONFIG_ERROR", "config", "show")
			}
		})
	})
	// Ported: finds the nearest ancestor settings file and edits that file only.
	t.Run("nearest ancestor", func(t *testing.T) {
		forEachConfigRuntime(t, func(t *testing.T, w *configWorld) {
			nested := filepath.Join(w.sandbox, "child", "nested")
			if err := os.MkdirAll(nested, 0700); err != nil {
				t.Fatal(err)
			}
			w.write(w.local, `{"$config":{"preambleEvery":8}}`)
			local, err := filepath.EvalSymlinks(w.local)
			if err != nil {
				t.Fatal(err)
			}
			shown := w.runIn(nested, "config", "--json")
			var doc map[string]any
			if shown.ExitCode != 0 || json.Unmarshal(shown.Stdout, &doc) != nil {
				t.Fatalf("%+v", shown)
			}
			w.requireFields(doc, map[string]any{"resolved.preambleEvery": 8.0, "sources.preambleEvery": "local", "paths.local": local})
			if set := w.runIn(nested, "config", "set", "preambleEvery", "9", "--json"); set.ExitCode != 0 {
				t.Fatalf("%+v", set)
			}
			w.requireJSON(w.local, `{"$config":{"preambleEvery":9}}`)
			if entries, err := os.ReadDir(nested); err != nil || len(entries) != 0 {
				t.Fatalf("nested directory %v (%v)", entries, err)
			}
		})
	})
}

func TestConfigProcessWrites(t *testing.T) {
	// Ported: reports malformed JSON without replacing or repairing it.
	t.Run("malformed JSON", func(t *testing.T) {
		forEachConfigRuntime(t, func(t *testing.T, w *configWorld) {
			w.write(w.local, `{ not json`)
			before := w.files()
			if message, _ := w.refused("CONFIG_ERROR", "config", "set", "preambleEvery", "4")["message"].(string); !strings.Contains(message, w.local) {
				t.Fatalf("message %q does not name %s", message, w.local)
			}
			w.unchanged(before, "config set")
		})
	})
	// Ported: rejects invalid global and local setter values without
	// rewriting files.
	t.Run("invalid setter values", func(t *testing.T) {
		forEachConfigRuntime(t, func(t *testing.T, w *configWorld) {
			w.write(w.config, `{"defaults":{"preambleEvery":3,"pasteEnterDelayMs":500}}`)
			w.write(w.local, `{"$config":{"preambleEvery":3,"pasteEnterDelayMs":500}}`)
			for _, tc := range []struct {
				key, value string
				global     bool
			}{
				{"preambleEvery", "1.5", false}, {"preambleEvery", "12junk", false}, {"preambleEvery", " 12", false},
				{"preambleEvery", "+12", false}, {"preambleEvery", "9007199254740992", false}, {"preambleEvery", "-1", false},
				{"pasteEnterDelayMs", "1.5", false}, {"pasteEnterDelayMs", "12junk", false}, {"pasteEnterDelayMs", "12\n", false},
				{"pasteEnterDelayMs", " 12", false}, {"pasteEnterDelayMs", "+12", false}, {"pasteEnterDelayMs", "2147483648", false},
				{"pasteEnterDelayMs", "-1", false},
				{"preambleEvery", "1.5", true}, {"preambleEvery", "9007199254740992", true}, {"pasteEnterDelayMs", "2147483648", true},
				{"exchange.retentionDays", "0", true}, {"exchange.retentionDays", "3651", true},
				{"defaults.timeout", "60", true}, {"defaults.pollInterval", "2", true}, {"defaults.captureLines", "20", true},
				{"futureKey", "1", false}, {"futureKey", "1", true},
			} {
				args := []string{"config", "set", tc.key, tc.value}
				if tc.global {
					args = append(args, "--global")
				}
				w.refusedUnchanged("ERROR", args...)
			}
			for _, key := range []string{"defaults.timeout", "defaults.pollInterval", "defaults.captureLines"} {
				w.refusedUnchanged("ERROR", "config", "clear", key)
			}
		})
	})
	// Ported: repairs only targeted settings while preserving opaque siblings
	// and zero values.
	t.Run("targeted repair", func(t *testing.T) {
		forEachConfigRuntime(t, func(t *testing.T, w *configWorld) {
			w.write(w.config, `{"defaults":{"timeout":240,"futureDefault":{"keep":true}}}`)
			w.write(w.local, `{"keep":"opaque","$config":{"preambleEvery":"invalid","pasteEnterDelayMs":500}}`)
			w.ok("config", "set", "preambleEvery", "4")
			w.requireJSON(w.local, `{"keep":"opaque","$config":{"preambleEvery":4,"pasteEnterDelayMs":500}}`)
			w.ok("config", "set", "preambleEvery", "0", "--global")
			w.requireJSON(w.config, `{"defaults":{"timeout":240,"preambleEvery":0,"futureDefault":{"keep":true}}}`)
			w.ok("config", "set", "pasteEnterDelayMs", "0")
			w.requireJSON(w.local, `{"keep":"opaque","$config":{"preambleEvery":4,"pasteEnterDelayMs":0}}`)
			w.write(w.local, `{"keep":"opaque","$config":{"preambleEvery":"invalid","pasteEnterDelayMs":0}}`)
			w.ok("config", "clear", "preambleEvery")
			w.requireJSON(w.local, `{"keep":"opaque","$config":{"pasteEnterDelayMs":0}}`)
			w.requireFields(w.show(), map[string]any{
				"resolved.preambleEvery": 0.0, "resolved.pasteEnterDelayMs": 0.0, "resolved.defaults.timeout": 240.0,
				"resolved.defaults.preambleEvery": 0.0, "resolved.defaults.pasteEnterDelayMs": 0.0,
				"sources.preambleEvery": "global", "sources.pasteEnterDelayMs": "local"})
			remainder := `{"keep":"opaque","$config":{"preambleEvery":"invalid","pasteEnterDelayMs":"invalid"}}`
			w.write(w.local, remainder)
			w.refused("CONFIG_ERROR", "config", "clear", "preambleEvery")
			if w.read(w.local) != remainder {
				t.Fatal("a refused clear rewrote the workspace file")
			}
		})
	})
	// Ported: distinguishes absent-container clear, clear-all and
	// obsolete-key repair.
	t.Run("clear forms", func(t *testing.T) {
		forEachConfigRuntime(t, func(t *testing.T, w *configWorld) {
			before := w.files()
			w.ok("config", "clear", "preambleEvery")
			w.unchanged(before, "clearing an absent key")
			w.ok("config", "clear")
			w.requireJSON(w.local, `{}`)
			w.write(w.local, `{"keep":"data","$config":{"mode":"legacy"}}`)
			w.ok("config", "clear", "mode")
			w.requireJSON(w.local, `{"keep":"data"}`)
		})
	})
	// Ported: honors the explicit directory override.
	t.Run("explicit root", func(t *testing.T) {
		forEachConfigRuntime(t, func(t *testing.T, w *configWorld) {
			override := filepath.Join(w.sandbox, "custom root's files")
			result, err := w.exec(w.sandbox, map[string]string{w.rootKey(): override}, "config", "set", "ui.paneBadge", "on", "--global", "--json")
			if err != nil || result.ExitCode != 0 || strings.TrimSpace(string(result.Stdout)) != `{"ok":true}` {
				t.Fatalf("%+v (%v)", result, err)
			}
			w.requireJSON(filepath.Join(override, "config.json"), `{"ui":{"paneBadge":"on"}}`)
			w.requireAbsent(w.root)
			w.requireAbsent(filepath.Join(override, filepath.Base(w.database)))
		})
	})
}
