package ops

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func installLauncher(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

// flipCurrent points root/current at name, atomically, as an upgrade does.
func flipCurrent(t *testing.T, root, name string) {
	t.Helper()
	staged := filepath.Join(root, "current.new")
	_ = os.Remove(staged)
	if err := os.Symlink(name, staged); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(staged, filepath.Join(root, "current")); err != nil {
		t.Fatal(err)
	}
}

// launcherInstall is two releases behind a current link, like an install.
func launcherInstall(t *testing.T) (root, program string) {
	root = t.TempDir()
	for _, name := range []string{"one", "two"} {
		if err := os.MkdirAll(filepath.Join(root, name), 0o755); err != nil {
			t.Fatal(err)
		}
		installLauncher(t, filepath.Join(root, name, "tmt-ops"), name+" "+carriedField)
	}
	flipCurrent(t, root, "one")
	program = filepath.Join(root, "tmt-ops")
	if err := os.Symlink("current/tmt-ops", program); err != nil {
		t.Fatal(err)
	}
	return root, program
}

func watchOver(program, directory string, startedMS uint64) reloadWatch {
	launcher := &reloadLauncher{program: program, args: []string{"ui"}}
	return reloadWatch{launcher: launcher, baseline: launcher.fingerprint(), startedMS: startedMS, idle: reloadIdle, directory: directory}
}

func TestAFlippedCurrentLinkOrARewrittenBinaryIsAReplacement(t *testing.T) {
	root, program := launcherInstall(t)
	start := time.Now()
	watch := watchOver(program, t.TempDir(), 1_000)
	if watch.poll(start) {
		t.Fatal("an unchanged install is not a reload")
	}
	flipCurrent(t, root, "two")
	if watch.poll(start) {
		t.Fatal("a check runs at most once a second")
	}
	if !watch.poll(start.Add(time.Second)) || watch.reason != reloadReplaced {
		t.Fatal("the flipped link is noticed")
	}
	if watch.poll(start.Add(2*time.Second)) || !watch.pending() {
		t.Fatal("a pending reload is reported once")
	}

	watch = watchOver(program, t.TempDir(), 1_000)
	_ = os.Remove(filepath.Join(root, "two", "tmt-ops"))
	installLauncher(t, filepath.Join(root, "two", "tmt-ops"), "two, rebuilt")
	if !watch.poll(start) || watch.reason != reloadReplaced {
		t.Fatal("a rewritten binary is noticed")
	}
}

func TestAWordIsFoundAcrossTheReadsOfAFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "program")
	for before, want := range map[int]bool{0: true, 1<<20 - 3: true, 1 << 20: true, 3<<20 - 1: true, -1: false} {
		body := strings.Repeat("x", max(before, 0))
		if want {
			body += carriedField + "x"
		}
		installLauncher(t, path, body)
		if got := fileContains(path, carriedField); got != want {
			t.Errorf("after %d bytes: %v", before, got)
		}
	}
	if fileContains(filepath.Join(t.TempDir(), "none"), carriedField) {
		t.Error("a missing program counts as older")
	}
}

func TestARestartWaitsForAnUpgradeThatIsUnderWay(t *testing.T) {
	root, program := launcherInstall(t)
	watch := watchOver(program, t.TempDir(), 1_000)
	watch.restartFor = time.Minute
	if !watch.carry(&boardResume{}, nowMS()) {
		t.Fatal("not carried")
	}
	if err := os.Remove(program); err != nil {
		t.Fatal(err)
	}
	tries, left := 0, errors.New("the board ended")
	defer func() {
		if recover() != left || tries != 3 {
			t.Fatalf("%d tries", tries)
		}
	}()
	_ = watch.restart(func(launcher *reloadLauncher) error {
		if tries++; tries == 2 {
			if err := os.Symlink(filepath.Join(root, "two", "tmt-ops"), program); err != nil {
				t.Fatal(err)
			}
		}
		if !reloadRunnable(launcher.program) {
			return os.ErrNotExist
		}
		if tries == 3 {
			panic(left) // An exec does not return.
		}
		return os.ErrNotExist
	})
}

func TestAFailedRestartKeepsUnsentMessagesInAFile(t *testing.T) {
	_, program := launcherInstall(t)
	text := tui.NewEditor("unsent words")
	for name, drafts := range map[string]map[draftKey]composerDraft{"none": nil, "one": {{sceneMember, sceneMember}: {text: text}}} {
		watch := watchOver(program, t.TempDir(), 1_000)
		if !watch.carry(&boardResume{drafts: drafts}, nowMS()) {
			t.Fatal("not carried")
		}
		err := watch.restart(func(*reloadLauncher) error { return os.ErrPermission })
		path := resumePath(watch.directory, os.Getpid())
		raw, _ := os.ReadFile(path)
		if kept := drafts != nil; strings.Contains(string(raw), "unsent words") != kept || strings.Contains(err.Message, "Your unsent messages are in "+path) != kept {
			t.Errorf("%s: %q, file %q", name, err.Message, raw)
		}
	}
}

func TestOnlyARequestNewerThanTheBoardAndARunnableLauncherReload(t *testing.T) {
	root, program := launcherInstall(t)
	state := t.TempDir()
	start := time.Now()
	watch := watchOver(program, state, 2_000)
	if err := os.WriteFile(filepath.Join(state, reloadRequest), []byte("2000"), 0o600); err != nil {
		t.Fatal(err)
	}
	if watch.poll(start) {
		t.Fatal("a request from before the board started is not for it")
	}
	if err := os.WriteFile(filepath.Join(state, reloadRequest), []byte("2001\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(root, "one", "tmt-ops"))
	if watch.poll(start.Add(time.Second)) || watch.pending() {
		t.Fatal("a missing launcher never reloads")
	}
	installLauncher(t, filepath.Join(root, "one", "tmt-ops"), "one")
	// Reinstalled, the launcher is also a new file: either reason reloads.
	if !watch.poll(start.Add(2*time.Second)) || !watch.pending() {
		t.Fatal("a reload is noticed once the launcher can start")
	}
	watch = watchOver(program, state, 2_000)
	if !watch.poll(start) || watch.reason != reloadRequested {
		t.Fatalf("a newer request asks for a reload (reason %d)", watch.reason)
	}
}

func TestALauncherIsArgvZeroOrFoundOnPath(t *testing.T) {
	directory := t.TempDir()
	installLauncher(t, filepath.Join(directory, "tmt-ops"), "")
	if got := resolveLauncher([]string{"tmt-ops", "ui", "--view", "x"}, "/nowhere:"+directory); got == nil ||
		got.program != filepath.Join(directory, "tmt-ops") || !reflect.DeepEqual(got.args, []string{"ui", "--view", "x"}) {
		t.Fatalf("launcher = %+v", got)
	}
	if got := resolveLauncher([]string{"./bin/tmt-ops"}, ""); got == nil || got.program != "./bin/tmt-ops" {
		t.Fatalf("a path is kept as given: %+v", got)
	}
	if resolveLauncher([]string{"tmt-ops"}, "/nowhere") != nil {
		t.Fatal("a name not on PATH has no launcher")
	}
}

func TestReloadedFilterClearsBeforeLaunchScope(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	app.workspace.Visibility.Scope = []string{sceneRoom}
	typeText(app, "/work")
	pressKey(app, tui.KeyEnter, 0)
	resumed := sceneBoard(t, boardLooks()[0].look)
	resumed.pendingResume = app.resume(nil, nil, "default")
	resumed.workspace.Visibility = resumed.pendingResume.visibility
	resumed.restorePending()
	drawScene(resumed)
	if resumed.workspace.Query != "work" || !resumed.selectionVisible() {
		t.Fatal("reload lost the filtered member")
	}
	pressKey(resumed, tui.KeyEsc, 0)
	if resumed.workspace.Query != "" || len(resumed.workspace.Visibility.Scope) != 1 {
		t.Fatal("first Escape must clear only the query")
	}
	pressKey(resumed, tui.KeyEsc, 0)
	if len(resumed.workspace.Visibility.Scope) != 0 || resumed.rows()[0].Target != poolTarget() {
		t.Fatal("second Escape must restore the Common pool")
	}
}

func TestADueReloadWaitsForOpenHelpThenCarriesTheViewIntoTheNextProcess(t *testing.T) {
	core := homeTMT(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	_, program := launcherInstall(t)
	open := func() *BoardSession {
		board, err := OpenBoard(core, BoardOptions{Launcher: []string{program, "ui"}})
		if err != nil {
			t.Fatal(err)
		}
		job, _ := board.Reload()
		board.Apply(job.Run(core))
		board.ViewJob(time.Now())
		return board
	}
	board := open()
	for _, code := range []tui.KeyCode{{Kind: tui.KeyDown}, {Kind: tui.KeyRight}, {Kind: tui.KeyDown}} {
		board.Input(tui.KeyInputEvent(code, tui.KeyModNone))
		board.Draw(120, 30)
	}
	selected, expanded := *board.app.workspace.Selected, board.app.workspace.Expanded
	if selected.Identity != sceneMember || !expanded[sceneRoom] {
		t.Fatalf("selected %+v expanded %v", selected, expanded)
	}
	board.Input(tui.KeyInputEvent(tui.KeyCode{Kind: tui.KeyChar, Char: '?'}, tui.KeyModNone))
	if err := recordReloadRequest(nowMS() + 1); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(time.Minute)
	if board.ReloadDue(now, time.Time{}) {
		t.Fatal("open Help holds the reload back")
	}
	if frame := board.Draw(120, 30); !bufferContains(frame, "reload waiting") {
		t.Fatal("the footer says a reload is waiting")
	}
	board.Input(tui.KeyInputEvent(tui.KeyCode{Kind: tui.KeyEsc}, tui.KeyModNone))
	if board.ReloadDue(now, now.Add(-time.Second/2)) {
		t.Fatal("a reload waits for a second without input")
	}
	if !board.ReloadDue(now, now.Add(-time.Second)) {
		t.Fatal("an idle board with nothing open reloads")
	}
	// The exec is a fake: it keeps what the next process would read and
	// fails, so the resume is removed again and the reason is reported.
	var carried []byte
	var ran *reloadLauncher
	board.exec = func(launcher *reloadLauncher) error {
		ran = launcher
		carried, _ = os.ReadFile(resumePath(reloadDirectory(), os.Getpid()))
		return os.ErrPermission
	}
	err := board.Restart()
	if err == nil || err.Code != "SQUAD_RELOAD_FAILED" || !strings.HasPrefix(err.Message, "The board could not restart ("+program+"): ") {
		t.Fatalf("restart = %+v", err)
	}
	if ran == nil || ran.program != program || !reflect.DeepEqual(ran.args, []string{"ui"}) || len(carried) == 0 {
		t.Fatalf("ran %+v carried %q", ran, carried)
	}
	if _, statErr := os.Stat(resumePath(reloadDirectory(), os.Getpid())); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal("a failed exec removes the resume")
	}
	// The process the exec would have become reads it once.
	if err := cacheReplace(resumePath(reloadDirectory(), os.Getpid()), carried); err != nil {
		t.Fatal(err)
	}
	next := open()
	// The fake has no storage root, so its placement notice comes first;
	// the reload's own notice shows only when nothing else is held.
	if next.app.notice == nil || !strings.HasPrefix(next.app.notice.text, "Member placement unavailable") || next.app.pendingResume != nil {
		t.Fatalf("notice %+v pending %+v", next.app.notice, next.app.pendingResume)
	}
	if next.app.workspace.Selected == nil || *next.app.workspace.Selected != selected || !next.app.workspace.Expanded[sceneRoom] {
		t.Fatalf("selected %+v expanded %v", next.app.workspace.Selected, next.app.workspace.Expanded)
	}
	if _, statErr := os.Stat(resumePath(reloadDirectory(), os.Getpid())); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal("the resume is consumed")
	}
}

func TestAResumeIsOnlyForItsPidWhileFresh(t *testing.T) {
	directory := t.TempDir()
	resume := &boardResume{tab: boardAllTab, layer: "default", squadsExpanded: []string{sceneRoom}, follow: true}
	for _, each := range []struct {
		name     string
		pid      int
		readAtMS uint64
		want     bool
	}{
		{"fresh, own pid", 41, 1_000 + resumeFreshMS, true},
		{"another pid", 42, 1_000, false},
		{"stale", 41, 1_001 + resumeFreshMS, false},
	} {
		if err := resume.write(directory, 41, 1_000); err != nil {
			t.Fatal(err)
		}
		got := takeResume(directory, each.pid, each.readAtMS)
		if (got != nil) != each.want || got != nil && !reflect.DeepEqual(got.squadsExpanded, resume.squadsExpanded) {
			t.Fatalf("%s: %+v", each.name, got)
		}
		_ = os.Remove(resumePath(directory, 41))
	}
	// A native board's document (resume.rs) reads the same way.
	native := `{"version":3,"pid":41,"writtenAtMs":1000,"tab":"@all","view":"default","controls":null,"shell":"activity",` +
		`"squadsExpanded":["` + sceneRoom + `"],"poolExpanded":true,"scope":[],"revealHidden":false,` +
		`"selected":{"kind":"workspace-squad","id":"` + sceneRoom + `"},"focus":1,"follow":false,` +
		`"scrolls":[["replies",4]],"expanded":[],"search":""}`
	if err := os.WriteFile(resumePath(directory, 41), []byte(native), 0o600); err != nil {
		t.Fatal(err)
	}
	got := takeResume(directory, 41, 2_000)
	if got == nil || got.shell != TabActivity || !got.poolExpanded || got.selected == nil || *got.selected != squadTarget(sceneRoom) ||
		got.focus != 1 || len(got.scrolls) != 1 || got.scrolls[0] != (paneOffset{PaneReplies, 4}) {
		t.Fatalf("native resume = %+v", got)
	}
}
