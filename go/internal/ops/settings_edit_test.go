package ops

import (
	"reflect"
	"strings"
	"testing"
)

// Ports of config/edit/tests.rs for [bind] and [bind.<host>] and the opener.
// Section locations arrive with the board workspace.

func (c *Config) setBinding(location BindingLocation, event string, text *string) (bool, *SquadError) {
	draft, err := c.PreviewBinding(location, event, text)
	if err != nil {
		return false, err
	}
	return c.publish(draft)
}

func TestBindingPreviewIsDisposableAndSavePreservesCommentsOtherKeysAndReload(t *testing.T) {
	original := "# retained\nunknown = 'opaque'\n[bind]\nj = 'jump' # host\no = 'open {pr_link}'\n"
	path, config := viewFixture(t, original)
	swap := "swap left"
	draft, err := config.PreviewBinding(BindingLocation{}, "j", &swap)
	if err != nil {
		t.Fatal(err)
	}
	if readText(t, path) != original {
		t.Fatal("preview wrote")
	}
	if keys, _ := draft.WorkspaceKeys(ScopeMember, "", nil); keys.Bindings["j"].Verb != "swap" {
		t.Fatal(keys.Bindings["j"])
	}
	if changed, err := config.setBinding(BindingLocation{}, "j", &swap); err != nil || !changed {
		t.Fatal(changed, err)
	}
	if got := readText(t, path); got != strings.Replace(original, "j = 'jump'", `j = "swap left"`, 1) {
		t.Fatal(got)
	}
	saved, _ := ReadConfig(path)
	if keys, _ := saved.WorkspaceKeys(ScopeReader, "", nil); keys.Bindings["j"].Text != "swap left" {
		t.Fatal(keys.Bindings["j"])
	}
	if bindings, _ := saved.ConfiguredBindings(); bindings["o"].Text != "open {pr_link}" {
		t.Fatal(bindings["o"])
	}
}

func TestInvalidOrConcurrentBindingEditsKeepTheFileAndInMemoryBinding(t *testing.T) {
	path, config := viewFixture(t, "[bind]\nj='jump'\n")
	for _, c := range [][2]string{{"j", "swap somewhere"}, {"j", "jump lead"}, {"esc", "open {link}"}, {"ctrl-c", "swap left"}} {
		line := c[1]
		if _, err := config.PreviewBinding(BindingLocation{}, c[0], &line); err == nil {
			t.Fatal(c)
		}
		if readText(t, path) != "[bind]\nj='jump'\n" {
			t.Fatal("wrote")
		}
	}
	writeFile(t, path, "# external edit\n[bind]\nj='jump'\n")
	swap := "swap left"
	if _, err := config.setBinding(BindingLocation{}, "j", &swap); err == nil || err.Code != "SQUAD_CONFIG_CHANGED" {
		t.Fatal(err)
	}
	if bindings, _ := config.ConfiguredBindings(); bindings["j"].Text != "jump" || !strings.HasPrefix(readText(t, path), "# external edit") {
		t.Fatal(bindings["j"])
	}
}

func TestTheOpenerIsAGlobalArgvWithURLAsOneWord(t *testing.T) {
	path, config := viewFixture(t, "# kept\n")
	if !config.CanEditSetting("opener", nil) || config.CanEditSetting("opener", strPtr("product")) {
		t.Fatal("opener scope")
	}
	if _, err := config.SetSetting(nil, "opener", `["firefox","--new-tab={url}","my profile"]`); err != nil {
		t.Fatal(err)
	}
	saved, _ := ReadConfig(path)
	want := []string{"firefox", "--new-tab={url}", "my profile"}
	if argv, _ := saved.configProgram("opener"); !reflect.DeepEqual(argv, want) || !strings.Contains(readText(t, path), "# kept") {
		t.Fatal(argv, readText(t, path))
	}
	shown, _ := saved.Settings(nil, false, nil)
	entry := settingEntry(t, shown, "opener")
	if Encode(entry.Value) != `["firefox","--new-tab={url}","my profile"]` || !entry.Editable {
		t.Fatal(entry)
	}
}

func TestBadOpenersAreRefusedBeforeAnythingIsWritten(t *testing.T) {
	path, config := viewFixture(t, "")
	for _, text := range []string{"", "[]", `["bin/open","{url}"]`, `["open", 1]`, `[""]`, "open {url}"} {
		if _, err := config.SetSetting(nil, "opener", text); err == nil {
			t.Fatal(text)
		}
	}
	if readText(t, path) != "" {
		t.Fatal("wrote")
	}
}

func TestBindingLabelsSpellKeysAsTomlEdit(t *testing.T) {
	if got := (BindingLocation{}).label("."); got != `bind."."` {
		t.Fatal(got)
	}
	if got := (BindingLocation{Host: "tmux"}).label("/"); got != `bind.tmux."/"` {
		t.Fatal(got)
	}
}

func TestConfigSetKeysMovesAnActionToANewKey(t *testing.T) {
	path, config := viewFixture(t, "")
	settings, _ := config.Settings(nil, false, nil)
	if entry := settingEntry(t, settings, "keys.search"); entry.Value != "/" || entry.Source != "workspace default" || !entry.Editable {
		t.Fatal(entry)
	}
	if _, err := config.SetSetting(nil, "keys.search", "F"); err == nil || !strings.Contains(err.Message, "already runs") {
		t.Fatal(err)
	}
	if _, err := config.SetSetting(nil, "keys.search", "ctrl-f"); err != nil {
		t.Fatal(err)
	}
	if got := readText(t, path); got != "[bind]\nctrl-f = \"search\"\n\"/\" = \"unbound\"\n" {
		t.Fatalf("%q", got)
	}
}
