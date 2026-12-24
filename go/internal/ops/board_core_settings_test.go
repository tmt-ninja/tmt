package ops

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// coreSettingsDocument is `tmt config ls --json` in short: one setting of
// each kind, one that is off because of another, an invalid one, and two
// that stay outside the board.
const coreSettingsDocument = `{"version":1,"paths":{"global":"/home/ann/.config/tmt/config.json","local":"/work/tmt.json"},"groups":[
{"id":"names","title":"Names and colors","advanced":false,"settings":[
{"key":"user.name","title":"Your name","summary":"Agents see your messages under this name.","applies":"From your next message.","caution":"A new name starts a new identity. Your old one keeps its history.","kind":"text","default":"ann","defaultLabel":"ann","value":"ann","valueLabel":"ann","set":false,"changed":false,"editable":true,"command":"tmt config set user.name ann --global"},
{"key":"ui.paneBadge","title":"Agent names on panes","summary":"Show each agent's name and state on its pane border.","applies":"On each pane when its agent next starts, ends or reports.","kind":"switch","choices":[{"value":"on","label":"On"},{"value":"off","label":"Off"}],"default":"on","defaultLabel":"On","value":"on","valueLabel":"On","set":false,"changed":false,"editable":true,"command":"tmt config set ui.paneBadge on --global"}]},
{"id":"messages","title":"Messages","advanced":false,"settings":[
{"key":"notifications.replyBatchWindowMs","title":"Collect replies","summary":"Wait this long after a reply, then tell the agent about all new replies at once.","applies":"For the next reply.","kind":"number","choices":[{"value":0,"label":"Off"},{"value":5000,"label":"5 seconds"},{"value":60000,"label":"1 minute"}],"unit":{"singular":"second","plural":"seconds","per":1000},"minimum":0,"maximum":60000,"default":5000,"defaultLabel":"5 seconds","value":12000,"valueLabel":"12 seconds","set":true,"changed":true,"editable":true,"command":"tmt config set notifications.replyBatchWindowMs 12000 --global"}]},
{"id":"agents","title":"Agents","advanced":false,"settings":[
{"key":"preambleMode","title":"Send agent instructions","summary":"Put the instructions you saved for an agent (its preamble) in front of messages to it.","applies":"From the next message.","kind":"switch","choices":[{"value":"always","label":"On"},{"value":"disabled","label":"Off"}],"default":"always","defaultLabel":"On","value":"disabled","valueLabel":"Off","set":true,"changed":true,"editable":true,"command":"tmt config set preambleMode disabled --global"},
{"key":"preambleEvery","title":"Repeat the instructions","summary":"How often the same agent gets its instructions again.","applies":"From the next message.","kind":"number","choices":[{"value":1,"label":"With every message"},{"value":3,"label":"Every 3 messages"},{"value":0,"label":"Never"}],"unit":{"singular":"message","plural":"messages","per":1},"minimum":0,"maximum":9007199254740991,"default":3,"defaultLabel":"Every 3 messages","value":3,"valueLabel":"Every 3 messages","set":false,"changed":false,"folder":{"value":7,"valueLabel":"Every 7 messages"},"inactive":"Has no effect while “Send agent instructions” is off.","editable":true,"command":"tmt config set preambleEvery 3 --global"}]},
{"id":"workspace","title":"Workspace and background","advanced":false,"settings":[
{"key":"service.mode","title":"Background clock","summary":"The clock runs timers and delivers collected messages while no board is open.","applies":"The next time work needs the clock. A running clock goes on.","kind":"choice","choices":[{"value":"auto","label":"Starts by itself"},{"value":"manual","label":"Only when you start it"}],"default":"auto","defaultLabel":"Starts by itself","value":"auto","valueLabel":"Starts by itself","set":true,"changed":true,"problem":"Invalid configuration in /home/ann/.config/tmt/config.json (service.mode): must be 'auto' or 'manual'.","editable":true,"command":"tmt config set service.mode auto --global"}]},
{"id":"advanced","title":"Advanced","advanced":true,"settings":[
{"key":"experimental.channel","title":"Message channel for Claude","summary":"Experimental. Lets you start Claude with --channel, which takes messages without typing.","applies":"The next time an agent starts.","kind":"switch","choices":[{"value":true,"label":"On"},{"value":false,"label":"Off"}],"default":false,"defaultLabel":"Off","value":false,"valueLabel":"Off","set":false,"changed":false,"editable":false,"reason":"It changes how agents start, so it is set in the terminal.","command":"tmt config set experimental.channel false --global"},
{"key":"timeout","title":"Wait for a reply","summary":"How long tmt talk waits before it returns. The reply still arrives later.","applies":"From the next command.","kind":"number","unit":{"singular":"second","plural":"seconds","per":1},"minimum":1,"maximum":86400,"default":180,"defaultLabel":"180 seconds","value":180,"valueLabel":"180 seconds","set":false,"changed":false,"editable":false,"reason":"It can only be changed in the settings file.","filePath":"defaults.timeout"}]}]}`

// coreSettingsWorld is a board and a fake tmt that lists document, keeps
// each write in calls and answers it with reply.
func coreSettingsWorld(t *testing.T, document, reply string) (a *boardApp, core *Core, calls func() string) {
	t.Helper()
	a = sceneBoard(t, boardLooks()[0].look)
	core, read := recordingConfigTMT(t, document, reply)
	typeText(a, ",")
	screenOf(a, 100, 36)
	pressKey(a, tui.KeyEnter, 0)
	if a.coreSettings == nil {
		t.Fatal("the first settings row opens the TMT settings")
	}
	runJobs(t, a, core)
	return a, core, read
}

func coreFocus(t *testing.T, a *boardApp, key string) {
	t.Helper()
	pressKey(a, tui.KeyHome, 0)
	for range 40 {
		if a.coreSettings.selected == key {
			return
		}
		pressKey(a, tui.KeyDown, 0)
	}
	t.Fatalf("↓ never reaches %s", key)
}

func screenHas(t *testing.T, a *boardApp, width, height uint16, wants ...string) string {
	t.Helper()
	screen := screenOf(a, width, height)
	for _, want := range wants {
		if !strings.Contains(screen, want) {
			t.Fatalf("no %q in:\n%s", want, screen)
		}
	}
	return screen
}

func recordingConfigTMT(t *testing.T, document, reply string) (*Core, func() string) {
	t.Helper()
	directory := t.TempDir()
	list, calls := filepath.Join(directory, "list.json"), filepath.Join(directory, "calls")
	if err := os.WriteFile(list, []byte(document), 0o600); err != nil {
		t.Fatal(err)
	}
	core := fakeTMT(t, `case "$2" in
ls) cat '`+list+`' ;;
*) echo "$*" >> '`+calls+`'
[ ! -f "${0%/*}/next.json" ] || mv "${0%/*}/next.json" '`+list+`'
`+reply+` ;;
esac`)
	return core, func() string {
		data, _ := os.ReadFile(calls)
		return strings.TrimSpace(string(data))
	}
}

func rewriteCoreDocument(t *testing.T, core *Core, document string) {
	t.Helper()
	script, err := os.ReadFile(core.executable + ".sh")
	if err != nil {
		t.Fatal(err)
	}
	path := strings.Split(strings.Split(string(script), "ls) cat '")[1], "'")[0]
	if err := os.WriteFile(path, []byte(document), 0o600); err != nil {
		t.Fatal(err)
	}
}

const configWritten = `echo '{"written":true}'`

func TestCoreSettingsListEveryGroupWithValueAndDefault(t *testing.T) {
	a, _, _ := coreSettingsWorld(t, coreSettingsDocument, configWritten)
	screenHas(t, a, 100, 40, "TMT settings", "Find a setting", "Names and colors", "Your name", "✓ On",
		"Collect replies", "12 seconds  default 5 seconds", "○ Off  default On", "✕ Invalid value", "▸ Advanced · 2 settings",
		"Agents see your messages under this name.", "Default ann · Takes effect: from your next message.")
	for key, wants := range map[string][]string{
		"preambleEvery": {"This folder has its own value: Every 7 messages. To drop it, run tmt config rm preambleEvery here."},
		"service.mode":  {"must be 'auto' or 'manual'. Choose a value to repair it."},
	} {
		coreFocus(t, a, key)
		screen := strings.Join(strings.Fields(strings.ReplaceAll(screenOf(a, 100, 40), "│", " ")), " ")
		for _, want := range wants {
			if !strings.Contains(screen, want) {
				t.Errorf("%s: no %q in\n%s", key, want, screen)
			}
		}
	}
}

func TestCoreSettingsSaveThroughTmtConfig(t *testing.T) {
	for name, test := range map[string]struct {
		key  string
		keys func(a *boardApp)
		want string
	}{
		"a switch leaves its default":    {"ui.paneBadge", func(a *boardApp) { typeText(a, " ") }, "config set ui.paneBadge off --global --json"},
		"a switch returns to default":    {"preambleMode", func(a *boardApp) { typeText(a, " ") }, "config rm preambleMode --global --json"},
		"an offered value":               {"notifications.replyBatchWindowMs", func(a *boardApp) { pressKey(a, tui.KeyEnter, 0); pressKey(a, tui.KeyHome, 0); offerTo(a, "1 minute") }, "config set notifications.replyBatchWindowMs 60000 --global --json"},
		"the default is a value to pick": {"notifications.replyBatchWindowMs", func(a *boardApp) { pressKey(a, tui.KeyEnter, 0); offerTo(a, "5 seconds") }, "config rm notifications.replyBatchWindowMs --global --json"},
		"an own number in its unit":      {"notifications.replyBatchWindowMs", func(a *boardApp) { pressKey(a, tui.KeyEnter, 0); offerTo(a, "Other…"); retype(a, "7.5") }, "config set notifications.replyBatchWindowMs 7500 --global --json"},
		"typing replaces the old number": {"notifications.replyBatchWindowMs", func(a *boardApp) {
			pressKey(a, tui.KeyEnter, 0)
			offerTo(a, "Other…")
			typeText(a, "7.5")
			pressKey(a, tui.KeyEnter, 0)
		}, "config set notifications.replyBatchWindowMs 7500 --global --json"},
		"Delete returns to the default": {"notifications.replyBatchWindowMs", func(a *boardApp) { pressKey(a, tui.KeyDelete, 0) }, "config rm notifications.replyBatchWindowMs --global --json"},
		"an invalid value is repaired":  {"service.mode", func(a *boardApp) { pressKey(a, tui.KeyEnter, 0); offerTo(a, "Only when you start it") }, "config set service.mode manual --global --json"},
		"a name":                        {"user.name", func(a *boardApp) { pressKey(a, tui.KeyEnter, 0); retype(a, "Ann Lee") }, "config set user.name Ann Lee --global --json"},
	} {
		t.Run(name, func(t *testing.T) {
			a, core, calls := coreSettingsWorld(t, coreSettingsDocument, configWritten)
			coreFocus(t, a, test.key)
			test.keys(a)
			screenHas(t, a, 100, 40, "Saving…")
			if test.key == "service.mode" {
				// The write repairs the file that Core reads next.
				repaired := strings.Replace(coreSettingsDocument, `"problem":"Invalid`, `"was":"Invalid`, 1)
				if err := os.WriteFile(filepath.Join(filepath.Dir(core.executable), "next.json"), []byte(repaired), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			runJobs(t, a, core)
			if got := calls(); got != test.want {
				t.Fatalf("ran %q, want %q", got, test.want)
			}
			screenHas(t, a, 100, 40, "✓ Saved")
			if a.coreSettings.open != "" || a.unsavedCoreSetting() {
				t.Fatal("a saved value stays open or counts as unsaved")
			}
		})
	}
}

// offerTo moves to a listed choice and takes it.
func offerTo(a *boardApp, label string) {
	setting := a.coreSettings.catalog.setting(a.coreSettings.open)
	at := len(setting.offers())
	for i, offer := range setting.offers() {
		if offer.label == label {
			at = i
		}
	}
	for a.coreSettings.offer < at {
		pressKey(a, tui.KeyDown, 0)
	}
	for a.coreSettings.offer > at {
		pressKey(a, tui.KeyUp, 0)
	}
	pressKey(a, tui.KeyEnter, 0)
}

func retype(a *boardApp, text string) {
	for range 40 {
		pressKey(a, tui.KeyBackspace, 0)
	}
	typeText(a, text)
	pressKey(a, tui.KeyEnter, 0)
}

func TestCoreSettingsKeepTheRowsStillWhileSaving(t *testing.T) {
	a, core, _ := coreSettingsWorld(t, coreSettingsDocument, configWritten)
	coreFocus(t, a, "ui.paneBadge")
	rows := func() (at []string) {
		for y, line := range strings.Split(screenOf(a, 100, 40), "\n") {
			for _, title := range []string{"Your name ", "Agent names on panes", "Collect replies", "Repeat the instructions", "Background clock", "Advanced"} {
				if strings.Contains(line, title) {
					at = append(at, title+itoa(y))
				}
			}
		}
		return at
	}
	before := rows()
	typeText(a, " ")
	saving := rows()
	runJobs(t, a, core)
	saved := rows()
	if !slices.Equal(before, saving) || !slices.Equal(before, saved) || len(before) < 6 {
		t.Fatalf("rows moved: %v, %v, %v", before, saving, saved)
	}
}

func TestCoreSettingsRefusals(t *testing.T) {
	refused := `echo '{"error":{"code":"CONFIG_INVALID","message":"The file is not writable."}}'; exit 1`
	a, core, calls := coreSettingsWorld(t, coreSettingsDocument, refused)
	coreFocus(t, a, "ui.paneBadge")
	typeText(a, " ")
	runJobs(t, a, core)
	screenHas(t, a, 100, 40, "✕ Not saved. The file is not writable.", "✓ On")

	coreFocus(t, a, "notifications.replyBatchWindowMs")
	pressKey(a, tui.KeyEnter, 0)
	offerTo(a, "Other…")
	before := calls()
	retype(a, "90")
	screenHas(t, a, 100, 40, "✕ This is outside the limits. Type 0 to 60 seconds.")
	retype(a, "soon")
	screenHas(t, a, 100, 40, "✕ Type a number, 0 to 60 seconds.")
	if calls() != before || a.coreSettings.saving != "" {
		t.Fatal("a value outside the limits was sent")
	}

	// The value shown is the value that is replaced.
	a, core, calls = coreSettingsWorld(t, coreSettingsDocument, configWritten)
	coreFocus(t, a, "preambleMode")
	rewriteCoreDocument(t, core, strings.Replace(coreSettingsDocument, `"value":"disabled","valueLabel":"Off"`, `"value":"always","valueLabel":"On"`, 1))
	typeText(a, " ")
	runJobs(t, a, core)
	screenHas(t, a, 100, 40, "✕ Not saved. It was changed elsewhere; this is the value now.")
	if calls() != "" {
		t.Fatalf("a stale value was written: %s", calls())
	}
}

func TestCoreSettingsShowWhatOnlyTheTerminalChanges(t *testing.T) {
	a, _, calls := coreSettingsWorld(t, coreSettingsDocument, configWritten)
	pressKey(a, tui.KeyEnd, 0)
	pressKey(a, tui.KeyEnter, 0)
	coreFocus(t, a, "experimental.channel")
	screenHas(t, a, 100, 44, "It changes how agents start, so it is set in the terminal. Run tmt config set", "Enter copy the command")
	coreFocus(t, a, "timeout")
	screenHas(t, a, 100, 44, "It can only be changed in the settings file. Its name there is defaults.timeout.", "Enter copy the file path")
	if calls() != "" {
		t.Fatalf("a terminal setting was written: %s", calls())
	}
}

func TestCoreSettingsSearchFindsFoldedSettings(t *testing.T) {
	a, _, _ := coreSettingsWorld(t, coreSettingsDocument, configWritten)
	typeText(a, "/channel")
	screen := screenHas(t, a, 100, 40, "Message channel for Claude")
	if strings.Contains(screen, "Your name") || a.coreSettings.selected != "experimental.channel" {
		t.Fatalf("the search keeps other settings or another focus:\n%s", screen)
	}
	typeText(a, "zz")
	screenHas(t, a, 100, 40, "No setting matches. Esc clears the search.")
	pressKey(a, tui.KeyEsc, 0)
	screenHas(t, a, 100, 40, "Your name", "Find a setting")
	pressKey(a, tui.KeyEsc, 0)
	if a.coreSettings != nil || a.help == nil {
		t.Fatal("Esc returns to the settings menu")
	}
}

func TestCoreSettingsKeepATypedValue(t *testing.T) {
	a, core, _ := coreSettingsWorld(t, coreSettingsDocument, configWritten)
	coreFocus(t, a, "user.name")
	pressKey(a, tui.KeyEnter, 0)
	if a.unsavedCoreSetting() {
		t.Fatal("an untouched field counts as unsaved")
	}
	typeText(a, " Lee")
	if !a.unsavedCoreSetting() {
		t.Fatal("the typed value does not count as unsaved")
	}
	pressKey(a, tui.KeyEsc, 0)
	screenHas(t, a, 100, 40, "ann  “ann Lee” is not saved", "Enter goes on with it, Delete drops it.")
	pressKey(a, tui.KeyEsc, 0)
	if !a.unsavedCoreSetting() {
		t.Fatal("closing the panel drops the typed value")
	}
	if !slices.Contains(a.unsent(), "a tmt setting") || !strings.Contains(a.notice.text, "It waits in TMT settings") {
		t.Fatalf("closing the panel does not say that a value waits: %q", a.notice.text)
	}
	a.openCoreSettings()
	runJobs(t, a, core)
	pressKey(a, tui.KeyEnter, 0)
	if got := a.coreSettings.field.String(); got != "ann Lee" {
		t.Fatalf("the field opens with %q", got)
	}
	pressKey(a, tui.KeyEsc, 0)
	pressKey(a, tui.KeyDelete, 0)
	if a.unsavedCoreSetting() {
		t.Fatal("Delete keeps the typed value")
	}
}

func TestCoreSettingsWithAnOlderTmt(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	core := fakeTMT(t, `echo '{"error":{"code":"USAGE_ERROR","message":"Unknown command: config ls"}}'; exit 1`)
	a.openCoreSettings()
	screenHas(t, a, 100, 40, "Loading settings…")
	runJobs(t, a, core)
	screenHas(t, a, 100, 40, "This tmt cannot list its settings yet. Run tmt upgrade", "r try again")
	pressKey(a, tui.KeyEsc, 0)
	if a.coreSettings != nil {
		t.Fatal("Esc closes the panel")
	}
}

func TestCoreSettingsMouse(t *testing.T) {
	a, core, calls := coreSettingsWorld(t, coreSettingsDocument, configWritten)
	press := func(text string) {
		t.Helper()
		for y, line := range strings.Split(screenOf(a, 100, 40), "\n") {
			if at := strings.Index(line, text); at >= 0 {
				column := uint16(len([]rune(line[:at])))
				a.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: column, Row: uint16(y)})
				return
			}
		}
		t.Fatalf("no %q to press", text)
	}
	// A press on a name selects the setting and shows its explanation.
	press("Agent names on panes")
	screenHas(t, a, 100, 40, "Show each agent's name and state on its pane border.")
	press("Collect replies")
	screenHas(t, a, 100, 40, "Wait this long after a reply")
	runJobs(t, a, core)
	if got := calls(); got != "" || a.coreSettings.open != "" {
		t.Fatalf("a press on a name ran %q and opened %q", got, a.coreSettings.open)
	}
	// A press on the selected row, or on a value, changes the setting.
	press("Collect replies")
	press("1 minute")
	runJobs(t, a, core)
	if got := calls(); got != "config set notifications.replyBatchWindowMs 60000 --global --json" {
		t.Fatalf("ran %q", got)
	}
	press("Every 3 messages")
	if got := a.coreSettings.open; got != "preambleEvery" {
		t.Fatalf("a press on a value opened %q", got)
	}
	press("Agent names on panes")
	if got := a.coreSettings; got.open != "" || got.selected != "ui.paneBadge" {
		t.Fatalf("open %q, selected %q", got.open, got.selected)
	}
	a.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: 0, Row: 20})
	if a.coreSettings != nil {
		t.Fatal("a press outside closes the panel")
	}
}

func TestCoreSettingsFitEverySize(t *testing.T) {
	a, _, _ := coreSettingsWorld(t, coreSettingsDocument, configWritten)
	for _, size := range [][2]uint16{{200, 60}, {120, 36}, {80, 24}, {60, 20}, {40, 14}, {30, 10}, {10, 4}} {
		for _, key := range []tui.KeyCode{tui.KeyCode{Kind: tui.KeyHome}, tui.KeyCode{Kind: tui.KeyEnd}, tui.KeyCode{Kind: tui.KeyEnter}, tui.KeyCode{Kind: tui.KeyEnd}} {
			pressKey(a, key.Kind, 0)
			screenOf(a, size[0], size[1])
		}
	}
}
