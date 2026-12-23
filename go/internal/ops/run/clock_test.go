package run

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ops"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const frame = `{"schemaVersion":1,"complete":true,"jobs":{"accepted":2,"failures":[]}}`

// fakeTMT is a tmt that answers config show and runs body for tick.
func fakeTMT(t *testing.T, body string) string {
	t.Helper()
	root := t.TempDir()
	script := "#!/bin/sh\ncase \"$1\" in\nconfig) printf '%s\\n' '{\"paths\":{\"global\":\"" + filepath.Join(root, "config.toml") + "\"}}' ;;\ntick) " + body + " ;;\n*) exit 9 ;;\nesac\n"
	executable := filepath.Join(root, "tmt")
	if err := os.WriteFile(executable, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMT_EXECUTABLE", executable)
	return root
}

func entry(t *testing.T, argv ...string) (int, map[string]any) {
	t.Helper()
	out, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	status := Main(append([]string{"tmt-ops"}, argv...), ops.Streams{Stdin: os.Stdin, Stdout: out, Stderr: out})
	out.Close()
	raw, _ := os.ReadFile(out.Name())
	var document map[string]any
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatalf("%d %s", status, raw)
	}
	return status, document
}

func TestTickReportsOneCoreClockPass(t *testing.T) {
	fakeTMT(t, `[ "$2" = --json ] && printf '%s\n' '`+frame+`'`)
	status, document := entry(t, "squad", "cron", "tick", "--json")
	if status != 0 || document["action"] != "tick" || document["accepted"] != 2.0 || document["complete"] != true {
		t.Fatalf("%d %v", status, document)
	}
}

func TestRunStopsWhenCoreReportsItsClockStopped(t *testing.T) {
	fakeTMT(t, `[ "$2" = run ] && printf '%s\n' '`+strings.Replace(frame, `"complete"`, `"stopped":true,"complete"`, 1)+`'`)
	status, document := entry(t, "squad", "cron", "run", "--json")
	if status != 0 || document["action"] != "run" || document["accepted"] != 2.0 {
		t.Fatalf("%d %v", status, document)
	}
}

// A clock that reports its own stop is still running while it exits: the
// run reaps it as it is rather than signalling it, so the stop never reads as
// an unexpected exit (#7796). The fixture stays until its stdin closes, which
// puts any signal deterministically before its own exit.
func TestRunReapsAClockThatReportedItsStopWithoutSignallingIt(t *testing.T) {
	fakeTMT(t, `[ "$2" = run ] && printf '%s\n' '`+strings.Replace(frame, `"complete"`, `"stopped":true,"complete"`, 1)+`' && cat >/dev/null`)
	status, document := entry(t, "squad", "cron", "run", "--json")
	if status != 0 || document["action"] != "run" || document["accepted"] != 2.0 {
		t.Fatalf("%d %v", status, document)
	}
}

func TestACoreClockRefusalFailsTheForegroundTick(t *testing.T) {
	fakeTMT(t, `printf '%s\n' '{"error":{"code":"TICK_CLOCK_RUNNING","message":"Another clock runs."}}'; exit 1`)
	status, document := entry(t, "squad", "cron", "tick", "--json")
	if status == 0 || !strings.Contains(string(mustJSON(document)), "TICK_CLOCK_RUNNING") {
		t.Fatalf("%d %v", status, document)
	}
}

func mustJSON(value any) []byte { raw, _ := json.Marshal(value); return raw }

// A stopped continuous clock terminates and reaps its Core child.
func TestHaltingAContinuousClockReapsItsCoreChild(t *testing.T) {
	root := fakeTMT(t, `echo $$ > "`+"$(dirname \"$0\")"+`/pid"; printf '%s\n' '`+frame+`'; while :; do sleep 1; done`)
	core, err := ops.DiscoverCore()
	if err != nil {
		t.Fatal(err)
	}
	config, err := ops.LoadConfig(core)
	if err != nil {
		t.Fatal(err)
	}
	w := startWorker(core, config, true, true, wallClock, spawnFeed, nil, nil)
	pidFile := filepath.Join(root, "pid")
	deadline := time.Now().Add(10 * time.Second)
	var pid int
	for pid == 0 && time.Now().Before(deadline) {
		raw, _ := os.ReadFile(pidFile)
		pid, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
		if pid == 0 {
			time.Sleep(20 * time.Millisecond)
		}
	}
	if pid == 0 {
		t.Fatal("the Core clock child never started")
	}
	document, haltErr := w.halt()
	if haltErr != nil || document.Get("action") != "run" {
		t.Fatalf("%v %v", document, haltErr)
	}
	if !sys.ProcessGone(pid) {
		t.Fatalf("Core clock child %d survived the stop", pid)
	}
}

// The board clock gate opens only after a fresh frame and stays shut for
// inputQuiet after each key.
func TestTheBoardClockGateWaitsForAFreshBoardAndQuietKeys(t *testing.T) {
	gate := &clockGate{}
	if gate.ready() {
		t.Fatal("open before any frame")
	}
	gate.drawn(false, true)
	if gate.ready() {
		t.Fatal("open after a loading frame")
	}
	gate.drawn(true, true)
	if !gate.ready() {
		t.Fatal("shut after a fresh frame with no keys")
	}
	gate.typed(time.Now())
	if gate.ready() {
		t.Fatal("open right after a key")
	}
	gate.typed(time.Now().Add(-inputQuiet))
	if !gate.ready() {
		t.Fatal("shut after inputQuiet without keys")
	}
	gate.drawn(false, true)
	if !gate.ready() {
		t.Fatal("a later loading frame shut it again")
	}
}
