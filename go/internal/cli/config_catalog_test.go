package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

type catalogDocument struct {
	Version int
	Groups  []struct {
		ID, Title string
		Advanced  bool
		Settings  []catalogEntry
	}
}

type catalogEntry struct {
	Key, Title, Summary, Applies, Kind, ValueLabel, DefaultLabel string
	Problem, Inactive, Reason, Command, FilePath                 string
	Value, Default, Minimum, Maximum                             any
	Set, Changed, Editable                                       bool
	Choices                                                      []struct {
		Value any
		Label string
	}
	Folder *struct {
		Value      any
		ValueLabel string
	}
}

func (d catalogDocument) entry(t *testing.T, key string) catalogEntry {
	t.Helper()
	for _, group := range d.Groups {
		for _, setting := range group.Settings {
			if setting.Key == key {
				return setting
			}
		}
	}
	t.Fatalf("the catalog has no %s", key)
	return catalogEntry{}
}

// catalogWorld is a private home and folder with the CLI in this process.
func catalogWorld(t *testing.T, global, local string) (run func(status int, args ...string) string, list func() catalogDocument, path string) {
	t.Helper()
	user := t.TempDir()
	root, workspace := filepath.Join(user, "root"), filepath.Join(user, "workspace")
	t.Setenv("HOME", user)
	t.Setenv(flavor.EnvHome, root)
	path = filepath.Join(root, "config.json")
	for file, body := range map[string]string{path: global, filepath.Join(workspace, flavor.WorkspaceFile): local} {
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if body != "" {
			if err := os.WriteFile(file, []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Chdir(workspace)
	run = func(status int, args ...string) string {
		t.Helper()
		var stdout, stderr bytes.Buffer
		if got := (application{}).run(context.Background(), append(args, "--json"), &stdout, &stderr); got != status || stderr.Len() != 0 {
			t.Fatalf("%v: exit %d, stdout %q, stderr %q", args, got, &stdout, &stderr)
		}
		return stdout.String()
	}
	list = func() (document catalogDocument) {
		t.Helper()
		if err := json.Unmarshal([]byte(run(0, "config", "ls")), &document); err != nil {
			t.Fatal(err)
		}
		return document
	}
	return run, list, path
}

// Every setting is in the catalog once, with words, and every value it
// offers passes the setting's own check.
func TestCatalogDescribesEverySetting(t *testing.T) {
	fields := map[string]settingField{}
	for _, field := range settingFields {
		fields[field.key] = field
	}
	seen := map[string]bool{}
	for _, group := range settingGroups {
		for _, text := range group.settings {
			if seen[text.key] {
				t.Errorf("%s is listed twice", text.key)
			}
			if text.title == "" || text.summary == "" || text.applies == "" {
				t.Errorf("%s has no title, summary or time of effect", text.key)
			}
			if text.needs != "" && !seen[text.needs] {
				t.Errorf("%s needs %s, which is not listed before it", text.key, text.needs)
			}
			seen[text.key] = true
			field, ok := fields[text.key]
			if !ok {
				if text.key != themeBaseKey {
					t.Errorf("%s is not a setting", text.key)
				}
				continue
			}
			if !field.editable && text.closed == "" {
				t.Errorf("%s cannot be set, but the catalog does not say so", text.key)
			}
			for _, choice := range text.choices {
				value := choice.value
				if number, ok := settingNumber(value); ok {
					value = number
				}
				if _, ok := field.check(value); !ok {
					t.Errorf("%s offers %v, which the setting refuses", text.key, choice.value)
				}
			}
		}
	}
	for key := range fields {
		if !seen[key] {
			t.Errorf("%s is missing from the catalog", key)
		}
	}
}

func TestCatalogLimitsComeFromTheSetting(t *testing.T) {
	_, list, _ := catalogWorld(t, "", "")
	document := list()
	for key, want := range map[string][2]float64{
		"exchange.retentionDays": {1, 3650}, "notifications.typingQuietMs": {0, 30000}, "notifications.replyBatchWindowMs": {0, 60000},
	} {
		if entry := document.entry(t, key); entry.Minimum != want[0] || entry.Maximum != want[1] {
			t.Errorf("%s: limits %v to %v, want %v", key, entry.Minimum, entry.Maximum, want)
		}
	}
	if entry := document.entry(t, "timeout"); entry.Editable || entry.Command != "" || entry.FilePath != "defaults.timeout" {
		t.Errorf("a setting of the file only: %+v", entry)
	}
}

func TestCatalogShowsValuesOfAllFoldersAndOfThisOne(t *testing.T) {
	_, list, _ := catalogWorld(t, `{"defaults":{"preambleEvery":4},"preambleMode":"disabled","workspace":{"snapshotIntervalMs":1500}}`, `{"$config":{"preambleEvery":9}}`)
	document := list()
	every := document.entry(t, "preambleEvery")
	if every.Value != 4.0 || every.ValueLabel != "Every 4 messages" || every.DefaultLabel != "Every 3 messages" || !every.Changed ||
		every.Folder == nil || every.Folder.Value != 9.0 || !strings.Contains(every.Inactive, "Send agent instructions") {
		t.Errorf("preambleEvery: %+v", every)
	}
	if entry := document.entry(t, "workspace.snapshotIntervalMs"); entry.ValueLabel != "1.5 seconds" || entry.Inactive != "" {
		t.Errorf("snapshotIntervalMs: %+v", entry)
	}
}

// Invalid values are reported where they are, and each can be repaired while
// the others are still invalid.
func TestCatalogRepairsInvalidValuesOneByOne(t *testing.T) {
	run, list, path := catalogWorld(t, `{"service":{"mode":"no"},"ui":{"paneBadge":3},"exchange":{"retentionDays":30},"mine":1}`, "")
	document := list()
	if document.entry(t, "service.mode").Problem == "" || document.entry(t, "ui.paneBadge").Problem == "" {
		t.Fatal("an invalid value has no problem on its setting")
	}
	if entry := document.entry(t, "exchange.retentionDays"); entry.Value != 30.0 || entry.Problem != "" {
		t.Fatalf("a valid value beside invalid ones: %+v", entry)
	}
	run(0, "config", "rm", "service.mode", "--global")
	document = list()
	if entry := document.entry(t, "service.mode"); entry.Problem != "" || entry.Set || entry.Value != "auto" {
		t.Fatalf("service.mode after the reset: %+v", entry)
	}
	if document.entry(t, "ui.paneBadge").Problem == "" {
		t.Fatal("resetting one setting changed another")
	}
	run(0, "config", "rm", "ui.paneBadge", "--global")
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var kept map[string]any
	if err := json.Unmarshal(body, &kept); err != nil || len(kept) != 2 || kept["mine"] != 1.0 {
		t.Fatalf("kept %s (%v)", body, err)
	}
}

// The file check leaves service and theme to the settings themselves, so the
// reset can remove a damaged one. Any other needs the file, and the error
// names the place.
func TestGlobalResetRemovesADamagedContainer(t *testing.T) {
	run, list, path := catalogWorld(t, `{"service":5,"theme":"dark","mine":1}`, "")
	document := list()
	for _, key := range []string{"service.mode", "theme.base"} {
		if document.entry(t, key).Problem == "" {
			t.Fatalf("%s has no problem", key)
		}
	}
	if reply := run(0, "config", "rm", "service.mode", "--global"); reply != `{"ok":true,"removed":{"service":5}}`+"\n" {
		t.Fatalf("the reset hides what it removed: %s", reply)
	}
	var stdout, stderr bytes.Buffer
	if got := (application{}).run(context.Background(), []string{"config", "rm", "theme.base", "--global"}, &stdout, &stderr); got != 0 || !strings.Contains(stdout.String(), `Removed the whole wrong value of theme: "dark"`) {
		t.Fatalf("exit %d, stdout %q, stderr %q", got, &stdout, &stderr)
	}
	if reply := run(0, "config", "rm", "theme.base", "--global"); reply != `{"ok":true}`+"\n" {
		t.Fatalf("a reset without a wrong value: %s", reply)
	}
	document = list()
	for _, key := range []string{"service.mode", "theme.base"} {
		if entry := document.entry(t, key); entry.Problem != "" || entry.Set {
			t.Fatalf("%s after the reset: %+v", key, entry)
		}
	}
	if body, err := os.ReadFile(path); err != nil || strings.Contains(string(body), "service") || !strings.Contains(string(body), `"mine"`) {
		t.Fatalf("kept %s (%v)", body, err)
	}

	run, _, _ = catalogWorld(t, `{"notifications":5}`, "")
	for _, args := range [][]string{{"config", "ls"}, {"config", "rm", "notifications.typingQuietMs", "--global"}} {
		if reply := run(1, args...); !strings.Contains(reply, "(notifications): must be a non-null object") {
			t.Fatalf("%v does not name the place: %s", args, reply)
		}
	}
}

func TestCatalogCommandTurnsASwitchOver(t *testing.T) {
	_, list, _ := catalogWorld(t, `{"ui":{"paneBadge":"off"}}`, "")
	document := list()
	for key, want := range map[string]string{
		"experimental.channel":   flavor.Binary + " config set experimental.channel true --global",
		"ui.paneBadge":           flavor.Binary + " config set ui.paneBadge on --global",
		"preambleMode":           flavor.Binary + " config set preambleMode disabled --global",
		"exchange.retentionDays": flavor.Binary + " config set exchange.retentionDays 90 --global",
	} {
		if got := document.entry(t, key).Command; got != want {
			t.Errorf("%s: %q, want %q", key, got, want)
		}
	}
}

func TestGlobalResetWritesOnlyWhatIsSet(t *testing.T) {
	run, list, path := catalogWorld(t, "", `{"$config":{"preambleEvery":9}}`)
	run(0, "config", "rm", "exchange.retentionDays", "--global")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("resetting an unset setting wrote a file: %v", err)
	}
	run(0, "config", "set", "theme.base", "mono", "--global")
	run(0, "config", "rm", "theme.base", "--global")
	if entry := list().entry(t, "theme.base"); entry.Set || entry.Value != "terminal" {
		t.Fatalf("theme.base after the reset: %+v", entry)
	}
	if entry := list().entry(t, "preambleEvery"); entry.Folder == nil {
		t.Fatal("a global reset removed this folder's value")
	}
	for _, args := range [][]string{{"config", "rm", "--global"}, {"config", "rm", "timeout", "--global"}, {"config", "rm", "nothing", "--global"}} {
		run(1, args...)
	}
	if reply := run(5, "config", "rm", "user.name", "--global"); !strings.Contains(reply, "config rm user.name --global") {
		t.Fatalf("an unproven caller reset the user's name: %s", reply)
	}
}
