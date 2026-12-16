package ops

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// BoardTrace is optional diagnostic output owned by the terminal loop.
// No worker, painter or key handler opens a file.
type BoardTrace struct {
	start                 time.Time
	timing, keys          *os.File
	limited, first, fresh bool
	failure               error
	loadID                uint64
}

const boardTraceLimit = 8 << 20

func OpenBoardTrace() *BoardTrace {
	t := &BoardTrace{start: time.Now()}
	t.timing = t.open(invoke.Getenv("TMT_OPS_TIMING_TRACE"), true)
	t.keys = t.open(invoke.Getenv("TMT_OPS_TEST_KEY_TRACE"), false)
	return t
}

func (t *BoardTrace) open(path string, timing bool) *os.File {
	if path == "" || path == "0" {
		return nil
	}
	limited := timing && path == "1"
	file, err := openTraceFile(path, limited)
	if err != nil && t.failure == nil {
		t.failure = err
	}
	if limited {
		t.limited = true
	}
	return file
}

func openTraceFile(path string, limited bool) (*os.File, error) {
	if limited {
		dir := cacheDirectory("board")
		if dir == "" {
			return nil, errors.New("no Ops board cache directory")
		}
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, err
		}
		path = filepath.Join(dir, "timing.jsonl")
	}
	parent, err := os.Open(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	file, err := sys.OpenEntryNoFollow(parent, filepath.Base(path), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = errors.New("trace destination must be a regular file")
	}
	if err == nil && limited {
		if info.Mode().Perm()&0077 != 0 {
			err = errors.New("board timing log must be private")
		} else {
			var locked bool
			locked, err = sys.TryLockExclusive(file)
			if err == nil && !locked {
				err = errors.New("board timing log is in use")
			}
		}
	}
	if err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

func (t *BoardTrace) Close(diagnostics io.Writer) {
	for _, file := range []*os.File{t.timing, t.keys} {
		if file != nil {
			file.Close()
		}
	}
	t.timing, t.keys = nil, nil
	if t.failure != nil {
		fmt.Fprintln(diagnostics, "Ops timing trace disabled:", t.failure)
		t.failure = nil
	}
}

func (t *BoardTrace) record(sink **os.File, record map[string]any) {
	record["version"], record["pid"], record["elapsed_us"] = 1, os.Getpid(), time.Since(t.start).Microseconds()
	data, err := json.Marshal(record)
	data = append(data, '\n')
	if err == nil && sink == &t.timing && t.limited {
		var info os.FileInfo
		info, err = (*sink).Stat()
		if err == nil && info.Size()+int64(len(data)) > boardTraceLimit {
			err = errors.New("board timing log reached its 8 MiB limit")
		}
	}
	if err == nil {
		_, err = (*sink).Write(data)
	}
	if err != nil {
		if t.failure == nil {
			t.failure = err
		}
		(*sink).Close()
		*sink = nil
	}
}

func (t *BoardTrace) Stage(stage string, started time.Time, ok bool) {
	if t.timing == nil {
		return
	}
	status := "ok"
	if !ok {
		status = "error"
	}
	t.timingEvent("stage", stage, time.Since(started), status, 0)
}

func (t *BoardTrace) timingEvent(event, stage string, duration time.Duration, status string, loadID uint64) {
	var generation, tab any
	if loadID != 0 {
		generation, tab = loadID, boardAllTab
	}
	t.record(&t.timing, map[string]any{"event": event, "stage": stage, "duration_us": duration.Microseconds(), "status": status, "load_id": loadID, "generation": generation, "tab": tab, "deferred_pending": false})
}

// Loop records how many full frames and pulse frames the session painted,
// the idle-redraw measure of #7784.
func (t *BoardTrace) Loop(draws, pulses int, causes map[string]int, laneAt []time.Time) {
	if t.timing == nil {
		return
	}
	lane := make([]int64, len(laneAt))
	for i, at := range laneAt {
		lane[i] = at.Sub(t.start).Milliseconds()
	}
	t.record(&t.timing, map[string]any{"event": "loop", "draws": draws, "pulses": pulses, "causes": causes, "lane_ms": lane, "elapsed_us": time.Since(t.start).Microseconds()})
}

// Reload times acquisition on the read lane. Only the main loop writes the
// result, when it applies the snapshot.
func (t *BoardTrace) Reload(board *BoardSession) (LaneJob, bool) {
	job, ok := board.Reload()
	if !ok || t.timing == nil {
		return job, ok
	}
	work := job.work
	job.work = func(core *Core) func(*boardApp) {
		started := time.Now()
		apply := work(core)
		duration := time.Since(started)
		return func(a *boardApp) {
			previous := a.view
			apply(a)
			if t.timing == nil {
				return
			}
			t.loadID++
			status := "ok"
			if previous == a.view {
				status = "error"
			}
			t.timingEvent("stage", "load", duration, status, t.loadID)
		}
	}
	return job, true
}

// Drawn records a usable view only after its updates reached the terminal.
func (t *BoardTrace) Drawn(board *BoardSession) {
	if t.timing == nil || t.fresh {
		return
	}
	if !t.first {
		t.timingEvent("first_frame", "draw", time.Since(t.start), "ok", 0)
		t.first = true
	}
	if t.timing != nil && board.app.view != nil && !board.app.loading {
		t.timingEvent("fresh_board", "draw", time.Since(t.start), "ok", t.loadID)
		t.fresh = true
	}
}

func traceTarget(s *OpsTarget) any {
	if s == nil {
		return nil
	}
	kind := [...]string{"all", "pool", "local-terminals", "saved-terminal", "hidden", "squad", "member", "terminal"}[s.Kind]
	record := map[string]any{"kind": kind}
	if s.Kind == TargetMember || s.Kind == TargetTerminal {
		record["roomId"] = nil
	}
	if s.Room != "" {
		record["roomId"] = s.Room
	}
	if s.Identity != "" {
		record["identityId"] = s.Identity
	}
	if s.Terminal != "" {
		record["terminalId"] = s.Terminal
	}
	return record
}

func (a *boardApp) traceOwner() string {
	switch {
	case a.isFramed() || a.input != nil || a.searching || a.providerAnswer.ownsTyping() || a.typingSelectedTerminal():
		return "Input"
	case a.modalOpen() || a.standalone.shown:
		return "Overlay"
	case a.focus != 0:
		return "Reader"
	default:
		return "List"
	}
}

func traceCode(code tui.KeyCode, owner string) string {
	switch code.Kind {
	case tui.KeyChar:
		// Only command keys are useful evidence. Never record text being composed.
		if owner != "List" && owner != "Reader" {
			return "<text>"
		}
		return fmt.Sprintf("Char(%q)", code.Char)
	case tui.KeyF:
		return fmt.Sprintf("F(%d)", code.F)
	default:
		return [...]string{"", "Enter", "Esc", "Backspace", "Tab", "BackTab", "Delete", "Insert", "Left", "Right", "Up", "Down", "Home", "End", "PageUp", "PageDown"}[code.Kind]
	}
}

func traceModifiers(mods tui.KeyModifiers) string {
	var parts []string
	for bit, name := range []string{"SHIFT", "CONTROL", "ALT", "SUPER", "HYPER", "META"} {
		if mods.Contains(1 << bit) {
			parts = append(parts, name)
		}
	}
	return "KeyModifiers(" + strings.Join(parts, " | ") + ")"
}

func (t *BoardTrace) Input(board *BoardSession, event tui.Event) {
	if t.keys == nil || event.Kind != tui.EventKey {
		board.Input(event)
		return
	}
	a := board.app
	key := event.Key
	owner := a.traceOwner()
	code := traceCode(key.Code, owner)
	record := func(phase string, effect any) {
		if t.keys == nil {
			return
		}
		var verb any
		if code != "<text>" && (owner == "List" || owner == "Reader") {
			if name, ok := eventName(key); ok {
				if binding := a.bindings()[name]; binding != nil {
					verb = binding.Verb
				}
			}
		}
		t.record(&t.keys, map[string]any{
			"event": phase, "key": code, "kind": [...]string{"Press", "Repeat", "Release"}[key.Kind],
			"modifiers": traceModifiers(key.Modifiers), "owner": a.traceOwner(), "verb": verb,
			"selected": traceTarget(a.workspace.Selected), "effect": effect,
		})
	}
	record("key_before", nil)
	before := a.workspace.Selected
	board.Input(event)
	after := a.workspace.Selected
	if before != after && (before == nil || after == nil || *before != *after) {
		record("selection_write", nil)
	}
	effect := "none"
	if a.refreshWanted {
		effect = "refresh"
	} else if a.quit || len(a.jobs) > 0 {
		effect = "other"
	}
	record("key_after", effect)
}
