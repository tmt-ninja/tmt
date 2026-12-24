package ops

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// In-place reload (board/reload.rs). A board notices that the installed
// tmt-ops was replaced, or that `tmt ops ui --reload-all` asked, and
// re-executes the command that started it in the same pane. Core is not
// involved: the signal is the launcher's own file and a timestamp in the
// user's cache.

const (
	reloadRequest = "request"
	// The file checks run on the board's own wakes, at most this often.
	reloadCheckEvery = time.Second
	// A reload waits this long without input, so no keystroke is lost to the exec.
	reloadIdle = time.Second
	// reloadWaiting starts the note a held reload shows (boardApp.reloadWaiting).
	reloadWaiting = "reload waiting"
	// A second upgrade can be under way when the board ends: the restart waits
	// this long for a launcher that runs.
	reloadRestart = 10 * time.Second
	// carriedField names the newest field of the resume. A program without
	// this word is older and would lose what the newer fields carry.
	carriedField = "terminalSettings"
)

// reloadedNotice is shown by the board a reload started.
func reloadedNotice() string { return "Board reloaded · tmt-ops " + Version }

// reloadDirectory holds the reload request and the resume documents.
func reloadDirectory() string { return cacheDirectory("reload") }

// requestReloadAll asks every board that started before nowMS to reload.
func recordReloadRequest(nowMS uint64) *SquadError {
	directory := reloadDirectory()
	if directory == "" {
		return newError("SQUAD_RELOAD_FAILED", "There is no cache directory to record the request in.")
	}
	if err := cacheReplace(filepath.Join(directory, reloadRequest), []byte(strconv.FormatUint(nowMS, 10))); err != nil {
		return newError("SQUAD_RELOAD_FAILED", "The reload request could not be recorded: "+rustIOError(err))
	}
	return nil
}

// reloadLauncher is the command that started this board.
type reloadLauncher struct {
	program string
	args    []string
}

// resolveLauncher takes argv[0] as a path when it names a directory, else
// finds it on path as the shell did.
func resolveLauncher(argv []string, path string) *reloadLauncher {
	if len(argv) == 0 || argv[0] == "" {
		return nil
	}
	program := argv[0]
	if !strings.Contains(program, "/") {
		if path == "" {
			return nil
		}
		program = ""
		for _, directory := range filepath.SplitList(path) {
			if candidate := filepath.Join(directory, argv[0]); reloadRunnable(candidate) {
				program = candidate
				break
			}
		}
		if program == "" {
			return nil
		}
	}
	return &reloadLauncher{program: program, args: append([]string(nil), argv[1:]...)}
}

// reloadFingerprint is the release the launcher links to and that file's
// identity, so a flipped `current` link and a rewritten binary both count.
type reloadFingerprint struct {
	target        string
	device, inode uint64
	modifiedNS    int64
}

func (l *reloadLauncher) fingerprint() *reloadFingerprint {
	absolute, err := filepath.Abs(l.program)
	if err != nil {
		return nil
	}
	target, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return nil
	}
	observed, err := sys.FingerprintPath(target)
	if err != nil {
		return nil
	}
	return &reloadFingerprint{target: target, device: observed.Device, inode: observed.Inode, modifiedNS: observed.ModifiedNS}
}

func reloadRunnable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}

type reloadReason int

const (
	reloadNone reloadReason = iota
	reloadReplaced
	reloadRequested
)

// reloadWatch notices a replaced binary or a reload request. The zero value
// is inert: boards in tests, and processes whose launcher cannot be found,
// never reload.
type reloadWatch struct {
	launcher  *reloadLauncher
	baseline  *reloadFingerprint
	startedMS uint64
	idle      time.Duration
	directory string
	checked   time.Time
	reason    reloadReason
	// now: the person asked for the due reload, unsent text or not.
	now bool
	// uncarried: the Talk drafts could not be written for the next process.
	uncarried bool
	// older: the program that a due reload starts does not know the drafts and
	// the terminal's modes; judged is the file that this was read from.
	older  bool
	judged *reloadFingerprint
	// restartFor bounds the wait for a launcher that runs; drafts: the resume
	// has some.
	restartFor time.Duration
	drafts     bool
	// noted: the reload became due since the last frame.
	noted bool
}

func startReloadWatch(argv []string, nowMS uint64) reloadWatch {
	launcher := resolveLauncher(argv, invoke.Getenv("PATH"))
	watch := reloadWatch{launcher: launcher, startedMS: nowMS, idle: reloadIdle, directory: reloadDirectory(), restartFor: reloadRestart}
	if launcher != nil {
		watch.baseline = launcher.fingerprint()
	}
	return watch
}

func (w *reloadWatch) pending() bool { return w.reason != reloadNone }

// poll looks again at most once a second; true when a reload just became pending.
func (w *reloadWatch) poll(now time.Time) bool {
	if w.launcher == nil || w.reason != reloadNone || !w.checked.IsZero() && now.Sub(w.checked) < reloadCheckEvery {
		return false
	}
	w.checked = now
	// A launcher that cannot be started right now (mid-upgrade) is not a reload yet.
	if !reloadRunnable(w.launcher.program) {
		return false
	}
	switch current := w.launcher.fingerprint(); {
	case w.baseline != nil && current != nil && *w.baseline != *current:
		w.reason = reloadReplaced
	case w.requested():
		w.reason = reloadRequested
	}
	w.noted = w.reason != reloadNone
	return w.noted
}

// judge reads, again after each change, whether the program that a due
// reload starts is an older one.
func (w *reloadWatch) judge(now time.Time) {
	if !w.pending() || w.judged != nil && now.Sub(w.checked) < reloadCheckEvery {
		return
	}
	w.checked = now
	if current := w.launcher.fingerprint(); current != nil && (w.judged == nil || *w.judged != *current) {
		w.judged, w.older = current, !fileContains(current.target, carriedField)
	}
}

// fileContains reads path in parts; false when it cannot be read.
func fileContains(path, word string) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	buffer, kept := make([]byte, 1<<20), 0
	for {
		n, err := file.Read(buffer[kept:])
		if bytes.Contains(buffer[:kept+n], []byte(word)) {
			return true
		}
		if err != nil {
			return false
		}
		end := kept + n
		kept = min(end, len(word)-1)
		copy(buffer, buffer[end-kept:end])
	}
}

// takeNoted is true once after a reload became due.
func (w *reloadWatch) takeNoted() bool {
	noted := w.noted
	w.noted = false
	return noted
}

func (w *reloadWatch) requested() bool {
	if w.directory == "" {
		return false
	}
	file, err := os.Open(filepath.Join(w.directory, reloadRequest))
	if err != nil {
		return false
	}
	defer file.Close()
	text, err := io.ReadAll(io.LimitReader(file, 32))
	if err != nil {
		return false
	}
	asked, err := strconv.ParseUint(strings.TrimSpace(string(text)), 10, 64)
	return err == nil && asked > w.startedMS
}

// carry writes the resume for the process this pid becomes; false when
// drafts would be lost with it.
func (w *reloadWatch) carry(resume *boardResume, nowMS uint64) bool {
	err := errors.New("There is no cache directory.")
	w.drafts = len(resume.drafts) != 0
	if w.directory != "" {
		err = resume.write(w.directory, os.Getpid(), nowMS)
	}
	return err == nil || !w.drafts
}

// restart replaces the process, which reads what carry wrote; it returns
// only why it could not.
func (w *reloadWatch) restart(exec func(*reloadLauncher) error) *SquadError {
	if w.launcher == nil {
		return newError("SQUAD_RELOAD_FAILED", "The board has no command to restart.")
	}
	started := time.Now()
	err := exec(w.launcher)
	for err != nil && time.Since(started) < w.restartFor {
		time.Sleep(100 * time.Millisecond)
		err = exec(w.launcher)
	}
	kept := ""
	if w.directory != "" {
		path := resumePath(w.directory, os.Getpid())
		if _, missing := os.Stat(path); w.drafts && missing == nil {
			kept = ". Your unsent messages are in " + path
		} else {
			_ = os.Remove(path)
		}
	}
	return newError("SQUAD_RELOAD_FAILED", "The board could not restart ("+w.launcher.program+"): "+rustIOError(err)+kept)
}

// execLauncher replaces this process with the launcher, as Command::exec:
// argv[0] is the program path and the environment is inherited.
func execLauncher(launcher *reloadLauncher) error {
	return sys.Exec(launcher.program, append([]string{launcher.program}, launcher.args...), os.Environ())
}
