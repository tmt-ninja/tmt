package ops

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestJumpFocusesTheSelectedMembersPaneAndAPopupClosesAfterIt(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	app := sceneBoard(t, boardLooks()[0].look)
	app.popup = true
	core := fakeTMT(t, `case "$1" in
focus) printf '%s\n' '{"focused":{"pane":"%9"},"from":{"pane":"%1"},"client":"/dev/ttys009"}' ;;
*) exit 9 ;;
esac`)
	app.perform(mustParseAction("jump"))
	if progress := runJobs(t, app, core); len(progress) != 1 || progress[0] != "Jumping…" {
		t.Fatalf("jobs = %q (notice %+v)", progress, app.notice)
	}
	if app.notice == nil || app.notice.text != "Showing worker (%9)." || !app.quit {
		t.Fatalf("notice %+v quit %v", app.notice, app.quit)
	}
}

func TestJumpRefusesAMemberOnAnotherHost(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	app.driver = "herdr"
	app.perform(mustParseAction("jump"))
	if len(app.TakeJobs()) != 0 || app.notice == nil || app.notice.text != "binding host unavailable" {
		t.Fatalf("notice %+v", app.notice)
	}
}

func TestSwapOpenAndCopyRunOnTheLane(t *testing.T) {
	directory := t.TempDir()
	app := sceneBoard(t, boardLooks()[0].look)
	core := fakeTMT(t, `case "$1" in
focus) printf '%s\n' '{"with":{"pane":"%2"},"swapped":{"pane":"%9"}}' ;;
*) exit 9 ;;
esac`)
	app.perform(mustParseAction("swap left"))
	runJobs(t, app, core)
	if app.notice == nil || app.notice.text != "Swapped worker into the left pane beside the board." {
		t.Fatalf("swap notice %+v", app.notice)
	}
	// Never the person's browser or clipboard: both programs are fakes.
	opened, copied := filepath.Join(directory, "opened"), filepath.Join(directory, "copied")
	opener := filepath.Join(directory, "opener")
	if err := os.WriteFile(opener, []byte("#!/bin/sh\nprintf '%s' \"$1\" > '"+opened+"'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	clipboard := filepath.Join(directory, "clipboard")
	if err := os.WriteFile(clipboard, []byte("#!/bin/sh\ncat > '"+copied+"'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	app.opener, app.clipboard = []string{opener, "{url}"}, []string{clipboard}
	app.perform(mustParseAction(`open "https://example.com/{name}"`))
	runJobs(t, app, core)
	// The opener runs detached; wait for it, bounded.
	var raw []byte
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if raw, _ = os.ReadFile(opened); len(raw) > 0 {
			break
		}
	}
	if string(raw) != "https://example.com/worker" {
		t.Fatalf("opened %q, notice %+v", raw, app.notice)
	}
	app.perform(mustParseAction(`copy {name}`))
	runJobs(t, app, core)
	if raw, _ := os.ReadFile(copied); string(raw) != "worker" {
		t.Fatalf("copied %q, notice %+v", raw, app.notice)
	}
}
