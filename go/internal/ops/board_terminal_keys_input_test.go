package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// keysTMT answers the scene's config paths; no tmux server is reached:
// TMUX is empty, so the observation reads ops.toml only.
func keysTMT(t *testing.T, app *boardApp) *Core {
	t.Helper()
	t.Setenv("TMUX", "")
	t.Setenv("HOME", t.TempDir())
	config := app.snapshot().ConfigPath
	return fakeTMT(t, `case "$1" in
config) printf '%s\n' '{"paths":{"global":"`+strings.TrimSuffix(config, "ops.toml")+`config.toml"}}' ;;
*) exit 9 ;;
esac`)
}

func TestTheTmuxGuideSavesTheReturnKeyAndShowsTheFinishSteps(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	app.driver = "tmux"
	core := keysTMT(t, app)
	app.readDriverKeys()
	runJobs(t, app, core)
	f := app.terminalKeys
	if f == nil || !f.guide || f.page != keysReturn {
		t.Fatalf("guide %+v keys %+v", f, app.driverKeys)
	}
	paint := func() { app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 120, 40))) }
	paint()
	// Prefix + G is chosen; Next goes to the z page; Save writes both.
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyDown}))
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyUp}))
	// Moving focus through the radios would choose them; go to the primary button.
	f.state.Focus = tui.Focus{Kind: tui.FocusButtons}
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEnter}))
	if f.page != keysJump {
		t.Fatalf("page %d focus %+v", f.page, f.state.Focus)
	}
	paint()
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyDown})) // Swap it next to this board
	// Moving focus through the radios would choose them; go to the primary button.
	f.state.Focus = tui.Focus{Kind: tui.FocusButtons}
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEnter}))
	if progress := runJobs(t, app, core); len(progress) != 1 || progress[0] != "Saving the key…" {
		t.Fatalf("jobs %q notice %+v", progress, app.notice)
	}
	runJobs(t, app, core) // the reread
	raw, _ := os.ReadFile(app.snapshot().ConfigPath)
	if !strings.Contains(string(raw), "back = \"G\"\nback_prefix = true") || !strings.Contains(string(raw), "z = \"swap right\"") {
		t.Fatalf("ops.toml = %s; notice %+v", raw, app.notice)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(app.snapshot().ConfigPath), "ops.tmux.conf")); err != nil {
		t.Fatalf("bindings file: %v", err)
	}
	if f.page != keysInstructions || !strings.HasPrefix(f.instructions, "Add this line to ~/.tmux.conf if it is missing:\n") {
		t.Fatalf("page %d instructions %q", f.page, f.instructions)
	}
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
	if app.terminalKeys != nil || app.terminalKeysDraft != nil {
		t.Fatal("Esc closes the finished form without a draft")
	}
}

func TestAClosedKeyFormIsKeptAsADraftUntilItsKeysChange(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	app.driverKeys = &KeyObservation{Driver: KeyTmux, Settings: DriverKeys{Back: &DriverKey{Key: "G", Prefix: true}}}
	app.editTerminalKey("back", false)
	app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 120, 40)))
	app.key(plainKey(tui.CharKey('x')))
	if got := app.terminalKeys.chord.String(); got != "Gx" {
		t.Fatalf("chord %q", got)
	}
	form := app.terminalKeys
	app.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: 0, Row: 0})
	if app.terminalKeys != nil || app.terminalKeysDraft != form {
		t.Fatal("an outside press keeps the form as a draft")
	}
	app.editTerminalKey("back", false)
	if app.terminalKeys != form {
		t.Fatal("reopening returns the draft")
	}
	app.hideTerminalKeys()
	app.driverKeys = &KeyObservation{Driver: KeyTmux, Settings: DriverKeys{Back: &DriverKey{Key: "H", Prefix: true}}}
	app.editTerminalKey("back", false)
	if app.terminalKeys == form || app.terminalKeys.chord.String() != "H" {
		t.Fatal("changed keys open a fresh form")
	}
}
