package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUIWithoutATerminalPrintsWhatLsPrints(t *testing.T) {
	root := t.TempDir()
	room := `{"id":"` + sceneRoom + `","name":"squad-product","revision":2,"retired":false,"memberIds":[]}`
	script := "#!/bin/sh\n" +
		"if [ \"$*\" = 'api --session' ]; then while IFS= read -r line; do printf '%s\\n' \"$line\" | \"$0\" api; done; exit 0; fi\n" +
		"case \"$1\" in\n" +
		"config) printf '%s\\n' '{\"paths\":{\"global\":\"" + filepath.Join(root, "config.toml") + "\"}}' ;;\n" +
		"room) printf '%s\\n' '{\"rooms\":[" + room + "]}' ;;\n" +
		"ls) printf '%s\\n' '{\"identities\":[]}' ;;\n" +
		"api) input=$(cat); case \"$input\" in *rooms.roster*) printf '%s\\n' '{\"room\":" + room + ",\"members\":[]}' ;; *user.identity*) printf '%s\\n' '{\"error\":{\"code\":\"USER_NAME_UNAVAILABLE\",\"message\":\"none\"}}'; exit 1 ;; *) printf '%s\\n' '{}' ;; esac ;;\n" +
		"*) exit 9 ;;\nesac\n"
	executable := filepath.Join(root, "tmt")
	writeExecutable(t, executable, script)
	t.Setenv("TMT_EXECUTABLE", executable)
	for _, json := range []bool{false, true} {
		suffix := []string{}
		if json {
			suffix = []string{"--json"}
		}
		lsStatus, lsOut, _ := run(t, append([]string{"squad", "ls"}, suffix...)...)
		uiStatus, uiOut, uiErr := run(t, append([]string{"ui", "--tab", "activity"}, suffix...)...)
		if uiStatus != lsStatus || uiOut != lsOut || !strings.Contains(uiOut, "product") {
			t.Fatalf("json=%v: ui %d %q %q, ls %d %q", json, uiStatus, uiOut, uiErr, lsStatus, lsOut)
		}
		// A --squad scope (named twice, listed once) prints that squad's own listing.
		uiStatus, uiOut, uiErr = run(t, append([]string{"ui", "--squad", "product", "--squad", "product"}, suffix...)...)
		want := "squad product · no lead"
		if json {
			want = `"squad":{`
		}
		if uiStatus != 0 || !strings.Contains(uiOut, want) || strings.Contains(uiOut, `"squads"`) {
			t.Fatalf("json=%v --squad: ui %d %q %q", json, uiStatus, uiOut, uiErr)
		}
	}
}

func TestUIRefusesRetiredTabsAndAResetWithoutATerminal(t *testing.T) {
	for argv, code := range map[string]string{"ui --tabs x --json": "SQUAD_UI_TABS_RETIRED", "ui --reset-view --json": "USAGE_ERROR"} {
		status, out, _ := run(t, strings.Fields(argv)...)
		if status != 1 || !strings.Contains(out, `"code":"`+code+`"`) {
			t.Fatalf("%s: %d %q", argv, status, out)
		}
	}
}

func TestReloadAllRecordsTheRequestTimeInTheReloadCache(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	status, out, _ := run(t, "ui", "--reload-all", "--json")
	raw, err := os.ReadFile(filepath.Join(cache, "tmt-ops", "reload", "request"))
	if status != 0 || err != nil || !strings.Contains(out, `"requested":true`) || !strings.Contains(out, `"atMs":`+string(raw)) {
		t.Fatalf("%d %q, request %q %v", status, out, raw, err)
	}
	status, out, _ = run(t, "ui", "--reload-all")
	if status != 0 || !strings.Contains(out, "Every open board reloads when it is idle") {
		t.Fatalf("%d %q", status, out)
	}
}
