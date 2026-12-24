package run

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/internal/tui"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// boardProcess makes the test binary a board: a reload and a jump replace the
// process.
const boardProcess = "TMT_OPS_TEST_BOARD_PROCESS"

const (
	marksRoom   = "11111111-1111-4111-8111-111111111111"
	marksWorker = "44444444-4444-4444-8444-444444444444"
	marksOwner  = "33333333-3333-4333-8333-333333333333"
)

// marksWorld is a board process on its own terminal and a fake Core with one
// unread answer. The file `ack` says how Core takes a read mark.
type marksWorld struct {
	t      *testing.T
	root   string
	master *os.File
	screen *tui.TerminalScreen
	seen   []byte
	output chan []byte
	ended  chan error
	board  *exec.Cmd
	// pressed is the last key or upgrade, gone the end that it asked for.
	pressed, gone time.Time
}

func newMarksWorld(t *testing.T) *marksWorld {
	t.Helper()
	w := &marksWorld{t: t, root: t.TempDir()}
	at := func(name string) string { return `"` + filepath.Join(w.root, name) + `"` }
	paths := `{"paths":{"global":"` + filepath.Join(w.root, "config.toml") + `"}}`
	room := `{"id":"` + marksRoom + `","name":"squad-product","revision":2,"retired":false,"memberIds":["` + marksWorker + `"]}`
	listed := `{"identities":[{"id":"` + marksWorker + `","name":"worker","lifetime":"saved","presence":"offline","driverSupport":"full",` +
		`"resume":{"driver":"codex","session":"kept","staleAtMs":null}}]}`
	roster := `{"room":` + room + `,"members":[{"id":"` + marksWorker + `","name":"worker","lifetime":"saved","status":null,"metadata":{}}]}`
	answers := `{"items":[{"requestId":"request-1","kind":"request","sender":{"identityId":"` + marksOwner + `"},"recipientId":"` + marksWorker +
		`","answeredAtMs":1000,"answer":"final","revision":3,"acknowledged":%s}],"nextBefore":null}`
	say := func(document string) string { return `printf '%s\n' '` + document + `' ;;` + "\n" }
	script := "#!/bin/sh\ncase \"$1\" in\n" +
		"config) " + say(paths) +
		"ls) " + say(listed) +
		"tick) cat >/dev/null ;;\n" +
		"resume) if [ \"$2\" = --show ]; then printf '%s\\n' '{\"identity\":\"worker\",\"launch\":null}'; else echo \"$*\" > " + at("jumped") + "; fi ;;\n" +
		"api) while read -r request || [ -n \"$request\" ]; do case \"$request\" in\n" +
		"  *requests.ack*) printf '%s\\n' \"$request\" >> " + at("asked") + "\n" +
		"    case \"$(cat " + at("ack") + ")\" in\n" +
		"    fail) printf '%s\\n' '{\"error\":{\"code\":\"API_UNAVAILABLE\",\"message\":\"Operation could not be confirmed.\"}}'; exit 1 ;;\n" +
		"    hang) exec sleep 60 ;;\n" +
		"    *) echo read > " + at("read") + "; printf '%s\\n' '{\"items\":[{\"requestId\":\"request-1\",\"revision\":3,\"status\":\"acknowledged\"}]}' ;;\n" +
		"    esac ;;\n" +
		"  *'\"view\":\"answers\"'*) if [ -e " + at("read") + " ]; then " + strings.TrimSuffix(say(strings.Replace(answers, "%s", "true", 1)), " ;;\n") +
		"; else " + strings.TrimSuffix(say(strings.Replace(answers, "%s", "false", 1)), " ;;\n") + "; fi ;;\n" +
		"  *requests.list*) " + say(`{"items":[],"nextBefore":null}`) +
		"  *user.person*) " + say(`{"person":null}`) +
		"  *capabilities*) " + say(`{"operations":["board.config","board.rooms","board.inbox","board.members"]}`) +
		"  *board.members*) " + say(listed) +
		"  *board.config*) " + say(paths) +
		"  *board.rooms*) " + say(`{"rooms":[`+room+`]}`) +
		"  *rooms.roster*) " + say(roster) +
		"  *) " + say(`{"identityId":"`+marksOwner+`","name":"Owner"}`) +
		"  esac; done ;;\n" +
		"*) " + say("{}") + "esac\n"
	for name, body := range map[string]string{"tmt": script, "ops.toml": "[hosted]\n", "ack": "ok"} {
		if err := os.WriteFile(filepath.Join(w.root, name), []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(program, w.launcher()); err != nil {
		t.Fatal(err)
	}
	return w
}

func (w *marksWorld) launcher() string { return filepath.Join(w.root, "board") }

func (w *marksWorld) cache(parts ...string) string {
	return filepath.Join(append([]string{w.root, "cache", "tmt-ops"}, parts...)...)
}

func (w *marksWorld) core(mode string) {
	w.t.Helper()
	if err := os.WriteFile(filepath.Join(w.root, "ack"), []byte(mode), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func (w *marksWorld) has(name string) bool {
	_, err := os.Stat(filepath.Join(w.root, name))
	return err == nil
}

// open starts a board and waits until it shows the squad.
func (w *marksWorld) open() {
	w.t.Helper()
	master, slave, err := sys.OpenPTY(140, 40)
	if err != nil {
		w.t.Fatal(err)
	}
	board := exec.Command(w.launcher(), "ui")
	board.Env = []string{boardProcess + "=1", "TERM=xterm-256color", "PATH=" + clitest.ToolPath,
		"HOME=" + filepath.Join(w.root, "home"), "TMT_HOME=" + filepath.Join(w.root, "store"),
		"XDG_CACHE_HOME=" + filepath.Join(w.root, "cache"), "TMT_EXECUTABLE=" + filepath.Join(w.root, "tmt")}
	sys.CommandOnPTY(board, slave)
	if err := clitest.Start(board); err != nil {
		w.t.Fatal(err)
	}
	w.board, w.master, w.seen, w.screen = board, master, nil, tui.NewTerminalScreen(140, 40)
	w.output, w.ended = make(chan []byte, 256), make(chan error, 1)
	output, ended := w.output, w.ended
	go func() {
		buffer := make([]byte, 65536)
		for {
			n, err := master.Read(buffer)
			if n > 0 {
				output <- append([]byte(nil), buffer[:n]...)
			}
			if err != nil {
				return
			}
		}
	}()
	go func() { ended <- board.Wait() }()
	w.t.Cleanup(func() {
		_ = board.Process.Kill()
		slave.Close()
		master.Close()
	})
	w.until("the squad", func() bool { return w.shows("▸ product") || w.shows("▾ product") })
}

func (w *marksWorld) text() string {
	var rows []string
	frame := w.screen.Frame()
	for row := range frame.Rows {
		rows = append(rows, strings.TrimRight(frame.RowText(row), " "))
	}
	return strings.Join(rows, "\n")
}

func (w *marksWorld) shows(text string) bool { return strings.Contains(w.text(), text) }

func (w *marksWorld) until(what string, ready func() bool) {
	w.t.Helper()
	deadline := time.After(20 * time.Second)
	poll := time.NewTicker(20 * time.Millisecond)
	defer poll.Stop()
	for !ready() {
		select {
		case chunk := <-w.output:
			w.seen = append(w.seen, chunk...)
			w.screen.Feed(chunk)
		case <-poll.C:
		case <-deadline:
			w.t.Fatalf("no %s in 20 s:\n%s\n%q", what, w.text(), w.seen[max(0, len(w.seen)-600):])
		}
	}
}

// press sends keys as a person does: the pause before them ends a run of
// typing, in which the board takes no letter as a shortcut (#8932).
func (w *marksWorld) press(keys string) {
	w.t.Helper()
	pause := time.Now().Add(1100 * time.Millisecond)
	w.until("a pause", func() bool { return time.Now().After(pause) })
	w.write(keys)
}

func (w *marksWorld) write(keys string) {
	w.t.Helper()
	w.pressed = time.Now()
	if _, err := w.master.Write([]byte(keys)); err != nil {
		w.t.Fatal(err)
	}
}

// read marks every answer read, as a person does, and waits until Core was asked.
func (w *marksWorld) read() {
	w.t.Helper()
	w.until("the unread answer", func() bool { return w.shows("1 unread") })
	w.press("\x1b[B\x1b[C")
	w.until("the member", func() bool { return w.shows("└ worker") || w.shows("worker  ") })
	w.press("\x1b[B")
	w.press("u")
	w.until("the unread answers", func() bool { return w.shows("a all read") })
	w.press("a")
	w.until("the question", func() bool { return w.shows("Mark all unread answers read?") })
	w.press("\r")
	w.until("the read mark", func() bool { return w.has("asked") })
	w.press("\x1b")
	w.until("the board again", func() bool { return w.shows("Common pool") })
}

// jump ends the board for the member's own command, through its Session dialog.
func (w *marksWorld) jump() {
	w.t.Helper()
	column, row := -1, -1
	w.until("the member's row", func() bool {
		for index, line := range strings.Split(w.text(), "\n") {
			if before, _, ok := strings.Cut(line, "worker"); ok && !strings.Contains(before, "│") {
				column, row = len([]rune(before)), index
			}
		}
		return row >= 0
	})
	at := strconv.Itoa(column+1) + ";" + strconv.Itoa(row+1)
	w.press("\x1b[<2;" + at + "M\x1b[<2;" + at + "m")
	const menu = "Enter runs · Esc closes"
	w.until("the actions", func() bool { return w.shows(menu) })
	selected := func() string {
		for _, line := range strings.Split(w.text(), "\n") {
			if _, label, ok := strings.Cut(line, "›"); ok {
				return strings.TrimSpace(label)
			}
		}
		return ""
	}
	for range 60 {
		held := selected()
		if strings.Contains(held, "Member session") {
			break
		}
		w.write("\x1b[B")
		w.until("the next action after "+held, func() bool { return selected() != held })
	}
	w.press("\r")
	w.until("the session", func() bool { return w.shows("Launch preset:") })
	w.press("\x1b[H\x1b[B")
	w.until("Resume here", func() bool { return w.shows("› Resume here") })
	w.press("\r")
	w.until("the review", func() bool { return w.shows("The board closes here") })
	w.press("\x1b[F")
	w.until("Continue", func() bool { return w.shows("› Close board and continue") })
	w.inFlight()
	w.press("\r")
}

// inFlight waits, when Core hangs, for a write that began just now. It has
// nearly all of its 5 s left, so an end that waited for it would show.
func (w *marksWorld) inFlight() {
	w.t.Helper()
	if mode, _ := os.ReadFile(filepath.Join(w.root, "ack")); string(mode) != "hang" {
		return
	}
	w.until("a write in flight", func() bool {
		asked, err := os.Stat(filepath.Join(w.root, "asked"))
		return err == nil && time.Since(asked.ModTime()) < time.Second
	})
}

// exit is the status of the process and what it wrote after the board.
func (w *marksWorld) exit() (int, string) {
	w.t.Helper()
	var err error
	done := false
	w.until("end of the board", func() bool {
		select {
		case err = <-w.ended:
			done, w.gone = true, time.Now()
		default:
		}
		return done
	})
	quiet := time.Now().Add(200 * time.Millisecond)
	w.until("the last output", func() bool { return time.Now().After(quiet) })
	_, after, _ := bytes.Cut(w.seen[bytes.LastIndex(w.seen, []byte("\x1b[?1049h")):], []byte("\x1b[?1049l"))
	if err != nil && w.board.ProcessState == nil {
		w.t.Fatal(err)
	}
	return w.board.ProcessState.ExitCode(), string(after)
}

func (w *marksWorld) reload() {
	w.t.Helper()
	if err := os.MkdirAll(w.cache("reload"), 0o700); err != nil {
		w.t.Fatal(err)
	}
	w.pressed = time.Now()
	if err := os.WriteFile(w.cache("reload", "request"), []byte(strconv.FormatInt(time.Now().UnixMilli(), 10)), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

// A read mark that Core refuses or never answers closed the board with an
// error in place of a reload or a jump to a member, and was lost (#9117).
func TestAFailedReadMarkStopsNoEndOfABoardAndTheNextBoardWritesIt(t *testing.T) {
	for _, mode := range []string{"fail", "hang"} {
		for _, end := range []string{"quit", "reload", "jump"} {
			t.Run(end+"/"+mode, func(t *testing.T) {
				t.Parallel()
				w := newMarksWorld(t)
				w.core(mode)
				w.open()
				w.read()
				if w.shows("Unread update failed") || w.shows("API_UNAVAILABLE") {
					t.Errorf("the board reports it:\n%s", w.text())
				}
				limit := 2500 * time.Millisecond
				switch end {
				case "reload":
					limit += time.Second // The board looks for an upgrade once a second.
					w.inFlight()
					w.reload()
					w.until("reload", func() bool { return bytes.Count(w.seen, []byte("\x1b[?1049h")) == 2 && w.shows("▾ product") })
					w.gone = time.Now()
				case "jump":
					w.jump()
				default:
					w.inFlight()
					w.press("q")
				}
				if end != "reload" {
					if code, after := w.exit(); code != 0 || strings.TrimSpace(after) != "" {
						t.Fatalf("exit %d, and the shell shows %q", code, after)
					}
					if w.has("jumped") != (end == "jump") {
						t.Fatalf("the member's command ran: %v", w.has("jumped"))
					}
					w.core("ok")
					w.open()
				} else {
					w.core("ok")
				}
				t.Logf("%s, Core %ss: %s from the key or the upgrade to the end", end, mode, w.gone.Sub(w.pressed))
				if took := w.gone.Sub(w.pressed); took > limit {
					t.Errorf("the end took %s: it waited for the write in flight", took)
				}
				w.until("the next board's read mark", func() bool { return w.has("read") })
				w.press("q")
				if code, after := w.exit(); code != 0 || strings.TrimSpace(after) != "" {
					t.Fatalf("the next board ended with %d, %q", code, after)
				}
				if kept, _ := os.ReadFile(w.cache("unread", marksOwner+"-reads.json")); bytes.Contains(kept, []byte("request-1")) {
					t.Fatalf("still kept: %s", kept)
				}
			})
		}
	}
}

func TestAReadMarkThatCouldNotBeKeptIsOneSentenceAtQuit(t *testing.T) {
	w := newMarksWorld(t)
	w.core("fail")
	w.open()
	w.read()
	// A file where the folder of the kept reads belongs.
	if err := os.RemoveAll(w.cache("unread")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(w.cache("unread"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	w.press("q")
	if code, after := w.exit(); code != 0 || strings.TrimSpace(after) != "Some messages were not marked as read. They stay unread." {
		t.Fatalf("exit %d, and the shell shows %q", code, after)
	}
}
