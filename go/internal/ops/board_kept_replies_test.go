package ops

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func keptItem(key string, at uint64) keptSummary {
	return keptSummary{key: key, member: "m1", atMS: at, excerpt: "excerpt " + key}
}

func TestKeptHeadersRetainBothEndpoints(t *testing.T) {
	for _, scene := range []string{"kept-reply-list", "kept-reply-jumped"} {
		for _, width := range []uint16{100, 160} {
			a := sceneCaseAt(t, scene, boardLooks()[0].look, [2]uint16{width, 36})
			b := tui.EmptyBuffer(tui.NewRect(0, 0, width, 36))
			a.renderFrame(b)
			lines, _ := encodeFrame(b)
			headers := 0
			for _, line := range lines {
				if strings.Contains(line, "Owner") && strings.Contains(line, "ago") {
					headers++
					if !strings.Contains(line, "Owner → worker") {
						t.Fatalf("%s %d lost route on jump: %q", scene, width, line)
					}
				}
			}
			if headers == 0 {
				t.Fatalf("%s %d: no owner header", scene, width)
			}
		}
	}
}

func TestKeepHoverLeavesMessageTextUntouched(t *testing.T) {
	for _, look := range boardLooks() {
		t.Run(look.name, func(t *testing.T) {
			app := keepCase(t, "kept-reply-keep-hover", look.look)
			app.kept.hover = nil
			draw := func() *tui.Buffer {
				buf := tui.EmptyBuffer(tui.NewRect(0, 0, 160, 36))
				app.renderFrame(buf)
				return buf
			}
			before := draw()
			for _, hit := range app.kept.keepHits {
				if hit.key != "rsp_A" || hit.button == nil {
					continue
				}
				app.mouse(tui.MouseEvent{Kind: tui.MouseMoved, Column: hit.rows.X, Row: hit.rows.Bottom() - 1})
				after := draw()
				changed := false
				for y := hit.rows.Y; y < hit.rows.Bottom(); y++ {
					for x := hit.rows.X; x < hit.rows.Right(); x++ {
						if *before.At(x, y) == *after.At(x, y) {
							continue
						}
						if x == hit.rows.X && before.At(x, y).Symbol == " " && after.At(x, y).Symbol == " " {
							continue
						}
						if !hit.button.Contains(tui.Position{X: x, Y: y}) {
							t.Fatalf("hover changed message cell %d,%d", x, y)
						}
						changed = true
					}
				}
				if !changed {
					t.Fatal("Keep did not appear")
				}
				beforeJobs := len(app.jobs)
				app.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: hit.button.X, Row: hit.button.Y})
				if len(app.jobs) != beforeJobs+1 {
					t.Fatal("Keep did not queue its action")
				}
				return
			}
			t.Fatal("missing Keep button target")
		})
	}
}

func TestKeepOnlyAtReplyEnd(t *testing.T) {
	a := keepCase(t, "kept-reply-keep-hover", boardLooks()[0].look)
	rows := tui.NewRect(0, 0, 24, 4)
	reply := keepableReply{key: "rsp_A", start: 0, end: 40}
	for _, text := range []string{"  short", "  1234567890123456789012"} {
		buffer := tui.EmptyBuffer(rows)
		for y := uint16(0); y < rows.Height; y++ {
			buffer.SetString(0, y, text, tui.Style{})
		}
		hits := a.keepHitsFor(buffer, []keepableReply{reply}, &reply.key, rows, 20, 24)
		if len(hits) != 1 || hits[0].button != nil {
			t.Fatal("Keep should scroll with the last line")
		}
		hits = a.keepHitsFor(buffer, []keepableReply{reply}, &reply.key, rows, 36, 40)
		if len(hits) != 1 || hits[0].button == nil || hits[0].button.Intersect(rows) != *hits[0].button || hits[0].button.Y != rows.Bottom()-1 {
			t.Fatal("Keep missing from bottom of reply")
		}
		for y := uint16(0); y < rows.Height; y++ {
			for x := 2; x < len(text); x++ {
				if buffer.At(uint16(x), y).Symbol != text[x:x+1] {
					t.Fatal("Keep covered the reply")
				}
			}
		}
	}
}

func TestKeptSelectionFollowsItsKeyNotItsRow(t *testing.T) {
	var state keptState
	state.clearForSwitch(ptr("m1"))
	state.publish("m1", []keptSummary{keptItem("k2", 200), keptItem("k1", 100)})
	if !state.focus() || *state.selectedKey != "k2" {
		t.Fatal("focus selects the newest")
	}
	state.moveSelection(1)
	state.publish("m1", []keptSummary{keptItem("k3", 300), keptItem("k2", 200), keptItem("k1", 100)})
	if *state.selectedKey != "k1" {
		t.Fatalf("selection %s", *state.selectedKey)
	}
	state.removeConfirmed("m1", "k2")
	if *state.selectedKey != "k1" {
		t.Fatal("removing another keeps the selection")
	}
	state.removeConfirmed("m1", "k1")
	if *state.selectedKey != "k3" {
		t.Fatal("removing the selected one selects its neighbour")
	}
	state.removeConfirmed("m1", "k3")
	if state.focused || state.selectedKey != nil {
		t.Fatal("an empty list drops focus")
	}
}

func TestKPicksARecentReplyAndEnterKeepsItThroughCore(t *testing.T) {
	app := keepCase(t, "kept-reply-keep-picker", boardLooks()[0].look)
	picker := app.kept.picker
	start := picker.selected
	app.key(tui.KeyEvent{Code: tui.KeyCode{Kind: tui.KeyDown}, Kind: tui.KeyPress})
	if picker.rows[picker.selected].kept {
		t.Fatal("kept rows are skipped")
	}
	app.key(tui.KeyEvent{Code: tui.KeyCode{Kind: tui.KeyUp}, Kind: tui.KeyPress})
	if picker.selected != start {
		t.Fatal("Up returns")
	}
	app.jobs = nil
	app.key(tui.KeyEvent{Code: tui.KeyCode{Kind: tui.KeyEnter}, Kind: tui.KeyPress})
	if len(app.jobs) != 1 || app.jobs[0].progress != "Keeping reply…" {
		t.Fatalf("Enter keeps: %+v", app.jobs)
	}
	app.key(tui.KeyEvent{Code: tui.KeyCode{Kind: tui.KeyEsc}, Kind: tui.KeyPress})
	if app.kept.picker != nil {
		t.Fatal("Esc closes the picker")
	}
}

func TestOldCoreSentRefusalPreservesAnswerPicker(t *testing.T) {
	a := keepCase(t, "kept-reply-keep-hover", boardLooks()[0].look)
	a.finishedKeptAdd(sceneMember, "msg_req_12345678-1111-4111-8111-111111111111", nil, newError("API_INPUT_INVALID", "unsupported key"))
	if a.notice == nil || !a.notice.failed || !a.keepMessageCapable() {
		t.Fatal("older Core should refuse only the sent pin")
	}
	a.key(tui.KeyEvent{Code: tui.CharKey('K'), Modifiers: tui.KeyModShift, Kind: tui.KeyPress})
	if a.kept.picker == nil {
		t.Fatal("lost existing answer picker")
	}
}

func TestKeepPickerShowsLegacyCaptureAndPreservesScrollHint(t *testing.T) {
	for _, theme := range boardLooks() {
		t.Run(theme.name, func(t *testing.T) {
			app := keepCase(t, "kept-reply-keep-picker", theme.look)
			rows := app.kept.picker.rows
			if len(rows) != 5 || rows[0].key != "person" || rows[0].excerpt != timelineA || rows[1].key != "rsp-3" {
				t.Fatalf("expected one restored capture followed by four committed answers, got %+v", rows)
			}
			draw := func() *tui.Buffer {
				buf := tui.EmptyBuffer(tui.NewRect(0, 0, 100, 36))
				app.renderFrame(buf)
				return buf
			}
			frame := draw()
			for _, text := range []string{timelineA, "Answer 0:", "Esc close", "25 more ↑ · PgUp"} {
				if !bufferContains(frame, text) {
					t.Fatalf("picker obscures %q", text)
				}
			}
			pressKey(app, tui.KeyEsc, 0)
			if app.kept.picker != nil || !bufferContains(draw(), "25 more ↑ · PgUp") {
				t.Fatal("closing picker lost scroll position")
			}
		})
	}
}

func TestAgentsKeepPickerPreviewsAndBindsClick(t *testing.T) {
	a := keepCase(t, "kept-reply-keep-picker", studioLook(boardLooks()[0].look))
	p := a.kept.picker
	a.jobs = nil
	for _, width := range []uint16{160, 100, 80, 60} {
		frame := screenOf(a, width, 24)
		if !strings.Contains(frame, "Preview") || !strings.Contains(frame, timelineA) || p.confirm.IsEmpty() {
			t.Fatalf("%d: missing preview or button\n%s", width, frame)
		}
	}
	mouse := func(k tui.MouseEventKind) {
		a.mouse(tui.MouseEvent{Kind: k, Button: tui.MouseLeft, Column: p.confirm.X, Row: p.confirm.Y})
	}
	mouse(tui.MouseDown)
	pressKey(a, tui.KeyEnd, 0)
	mouse(tui.MouseUp)
	if p.selected == 0 || p.rows[p.selected].kept || len(a.jobs) > 0 {
		t.Fatal("a changed reply was kept on release")
	}
	pressKey(a, tui.KeyHome, 0)
	if p.selected != 0 {
		t.Fatal("home did not return to newest reply")
	}
	screenOf(a, 80, 24)
	mouse(tui.MouseDown)
	mouse(tui.MouseUp)
	if len(a.jobs) != 1 || !p.busy {
		t.Fatal("confirmed keep did not submit exactly once")
	}
}
