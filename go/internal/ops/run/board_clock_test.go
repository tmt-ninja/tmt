package run

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ops"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// In manual mode an open board runs the clock itself, as the Rust board did,
// so a squad's idle member is announced to its lead with no `cron run`
// open. With the Go board this duty had no owner: no idle alert went out
// for 26 hours (#7850). Leaving the board stops the clock's tick child.
func TestAnOpenBoardRunsTheClockAndAlertsTheLeadOfAnIdleMember(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	root := t.TempDir()
	const room, lead, worker = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222", "44444444-4444-4444-8444-444444444444"
	// The clock beats once a real second; each beat reads a minute later,
	// so the idle scan (once a minute, never at the first look) runs fast.
	start := time.Now().UnixMilli()
	var beats atomic.Int64
	boardClockNow = func() int64 { return start + beats.Add(1)*61_000 }
	t.Cleanup(func() { boardClockNow = wallClock })
	idleSince := strconv.FormatInt(start-2*3_600_000, 10)
	roomDoc := `{"id":"` + room + `","name":"squad-product","revision":2,"retired":false,"memberIds":["` + lead + `","` + worker + `"]}`
	listed := `{"identities":[{"id":"` + lead + `","name":"lead","lifetime":"saved","presence":"active","pane":"%1"},` +
		`{"id":"` + worker + `","name":"worker","lifetime":"saved","presence":"active","pane":"%2",` +
		`"session":{"activity":{"state":"idle","sinceMs":` + idleSince + `,"lastActivityMs":` + idleSince + `,"providers":{}}},` +
		`"resume":{"driver":"codex","mode":"embedded"}}]}`
	roster := `{"room":` + roomDoc + `,"members":[` +
		`{"id":"` + lead + `","name":"lead","lifetime":"saved","status":null,"metadata":{"squad.product.lead.marker":"true"}},` +
		`{"id":"` + worker + `","name":"worker","lifetime":"saved","status":null,"metadata":{"squad.product.state":"working"}}]}`
	dispatched := filepath.Join(root, "dispatched")
	ticks := filepath.Join(root, "ticks")
	calls := filepath.Join(root, "calls")
	timing := filepath.Join(root, "timing")
	t.Setenv("TMT_OPS_TIMING_TRACE", timing)
	// Every call is logged, so a failure shows what the board asked Core.
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"" + calls + "\"\ncase \"$1\" in\n" +
		"config) printf '%s\\n' '{\"paths\":{\"global\":\"" + filepath.Join(root, "config.toml") + "\"}}' ;;\n" +
		// The idle scan still reads the individual room through Squad.Members.
		"ls) [ \"$2\" = --room ] || exit 9; printf '%s\\n' '" + listed + "' ;;\n" +
		// The clock's tick child runs until the board closes its stdin.
		"tick) echo started >> \"" + ticks + "\"; trap 'echo ended >> \"" + ticks + "\"; exit 0' TERM; " +
		// A background job's stdin is /dev/null before its own redirections
		// (POSIX; dash applies it), so the job reads the saved stdin on fd 3.
		"exec 3<&0; cat <&3 >/dev/null & wait $!; echo ended >> \"" + ticks + "\" ;;\n" +
		"api) while read -r request || [ -n \"$request\" ]; do printf '  %.120s\\n' \"$request\" >> \"" + calls + "\"; case \"$request\" in\n" +
		"  *dispatch.create*) printf '%s\\n' \"$request\" >> \"" + dispatched + "\"; printf '%s\\n' '{}' ;;\n" +
		"  *user.person*) printf '%s\\n' '{\"person\":null}' ;;\n" +
		"  *capabilities*) printf '%s\\n' '{\"operations\":[\"board.config\",\"board.rooms\",\"board.inbox\",\"board.members\"]}' ;;\n" +
		"  *board.members*) printf '%s\\n' '" + listed + "' ;;\n" +
		"  *board.config*) printf '%s\\n' '{\"paths\":{\"global\":\"" + filepath.Join(root, "config.toml") + "\"}}' ;;\n" +
		"  *service.duty*|*board.service*) printf '%s\\n' '{\"schemaVersion\":1,\"mode\":\"manual\",\"state\":\"stopped\",\"scheduled\":true,\"holder\":null,\"stoppedAtMs\":null,\"lastError\":null}' ;;\n" +
		"  *board.rooms*) printf '%s\\n' '{\"rooms\":[" + roomDoc + "]}' ;;\n" +
		"  *rooms.roster*) printf '%s\\n' '" + roster + "' ;;\n" +
		"  *) printf '%s\\n' '{\"identityId\":\"33333333-3333-4333-8333-333333333333\",\"name\":\"Owner\"}' ;;\n" +
		"  esac; done ;;\n" +
		"*) printf '%s\\n' '{}' ;;\nesac\n"
	config := "[hosted]\n[squad.product.idle_alert]\nenabled = true\nafter = \"30m\"\n"
	if err := os.WriteFile(filepath.Join(root, "ops.toml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(root, "tmt")
	if err := os.WriteFile(executable, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMT_EXECUTABLE", executable)
	master, slave, err := sys.OpenPTY(120, 36)
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	defer slave.Close()
	var screen bytes.Buffer
	var screenMu sync.Mutex
	go func() {
		buffer := make([]byte, 65536)
		for {
			n, err := master.Read(buffer)
			screenMu.Lock()
			screen.Write(buffer[:n])
			screenMu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	status := make(chan int, 1)
	go func() {
		status <- Main([]string{"tmt-ops", "ui"}, ops.Streams{Stdin: slave, Stdout: slave, Stderr: slave})
	}()
	var sent []byte
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if sent, _ = os.ReadFile(dispatched); len(sent) != 0 {
			break
		}
	}
	if !bytes.Contains(sent, []byte("Idle alert · squad product")) || !bytes.Contains(sent, []byte(`"recipientIds":["`+lead+`"]`)) ||
		!bytes.Contains(sent, []byte("worker has been idle since")) {
		_, _ = master.Write([]byte("q"))
		code := -1
		select {
		case code = <-status:
		case <-time.After(10 * time.Second):
		}
		logged, _ := os.ReadFile(calls)
		traced, _ := os.ReadFile(timing)
		screenMu.Lock()
		tail := screen.String()
		screenMu.Unlock()
		tail = tail[max(0, len(tail)-1500):]
		t.Fatalf("no idle alert for the lead while the board was open; dispatched %q\nstatus %d\ncalls:\n%s\ntrace:\n%s\nscreen tail: %q",
			sent, code, logged, traced, tail)
	}
	if _, err := master.Write([]byte("q")); err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-status:
		if code != 0 {
			t.Fatalf("status %d", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("q did not leave the board")
	}
	// The board told Core that an idle alert is on.
	if logged, _ := os.ReadFile(calls); !bytes.Contains(logged, []byte(`"operation":"service.duty","input":{"name":"idle-scan","active":true}`)) {
		t.Fatalf("no idle duty call:\n%s", logged)
	}
	// Leaving the board ends every tick child the clock started: each
	// records its end, whether its stdin closed or it was terminated.
	lines, _ := os.ReadFile(ticks)
	if started, ended := strings.Count(string(lines), "started"), strings.Count(string(lines), "ended"); started == 0 || started != ended {
		t.Fatalf("tick children started %d, ended %d", started, ended)
	}
}
