package ops

import (
	"fmt"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func heldFixture(t *testing.T) (*boardApp, *cronFixture) {
	t.Helper()
	a := sceneBoard(t, boardLooks()[0].look)
	a.view.meID = ptr(cronUser)
	a.labels.digestSource = 2
	a.labels.sources = []labelSource{{name: "digest", snapshot: labelSnapshot{digest: &digestStatus{members: map[string]digestMember{sceneMember: {heldCount: ptr(uint64(2))}}}}}}
	f := newCronFixture(t)
	page := func(request string, cursor any) *Object {
		return Obj("identityId", sceneMember, "checklistId", nil, "items", []any{Obj("source", "local"), Obj("source", "incoming", "createdAtMs", Num(60000), "requestId", "req_"+request, "sender", Obj("name", "Ben"), "preview", request)}, "nextAfter", cursor)
	}
	f.change(func(m *Object) {
		m.Set("heldPages", Obj("0", page("first", Num(5)), "5", page("second", nil))).Set("due", Obj("identityId", sceneMember, "heldCount", Num(2))).Set("flush", Obj("identityId", sceneMember, "state", "delivered"))
	})
	return a, f
}

func TestBoardDigestHeldWalk(t *testing.T) {
	for _, width := range []uint16{160, 100, 80, 60} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			a, f := heldFixture(t)
			draw := func() *tui.Buffer { b := tui.EmptyBuffer(tui.NewRect(0, 0, width, 36)); a.renderFrame(b); return b }
			press := func(k tui.KeyCode) { a.key(plainKey(k)) }
			run := func() {
				t.Helper()
				if len(a.jobs) != 1 {
					t.Fatalf("want one job, got %d, h binding %+v", len(a.jobs), a.bindings()["h"])
				}
				job := a.jobs[0]
				a.jobs = nil
				a.Apply(job.Run(f.core))
			}
			b := draw()
			if len(a.digest.cells) != 1 || !bufferContains(b, "◷   2") {
				lines, _ := encodeFrame(b)
				t.Fatal(strings.Join(lines[:8], "\n"))
			}
			press(tui.CharKey('h'))
			run()
			check := func(i int, want string) {
				t.Helper()
				b := draw()
				lines, _ := encodeFrame(b)
				p := a.digest.held
				if p == nil || p.selected != i || p.page.problem != "" {
					t.Fatalf("selection: %+v", p)
				}
				line := lines[int(p.areas.Content.Y)+i]
				cell := b.At(p.areas.Content.X+1, p.areas.Content.Y+uint16(i))
				other := b.At(p.areas.Content.X+1, p.areas.Content.Y+uint16(1-i))
				if cell.Bg != a.look.selection().Bg || cell.Bg == other.Bg || !strings.Contains(line, want) {
					t.Fatal(line)
				}
			}
			check(0, "first")
			press(tui.KeyCode{Kind: tui.KeyUp})
			check(0, "first")
			press(tui.KeyCode{Kind: tui.KeyDown})
			check(1, "second")
			press(tui.CharKey('j'))
			check(1, "second")
			press(tui.CharKey('s'))
			press(tui.CharKey('s'))
			run()
			if calls := Encode(f.model().Get("calls")); strings.Count(calls, `"send-now"`) != 1 || !strings.Contains(calls, `["send-now","req_second","--identity","`+cronUser+`","--json"]`) {
				t.Fatal(calls)
			}
			draw()
			press(tui.KeyCode{Kind: tui.KeyEsc})
			draw()
			if a.modalOpen() {
				t.Fatal("held panel stayed open")
			}
			cell := a.digest.cells[0]
			a.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: cell.area.X, Row: cell.area.Y})
			run()
			check(0, "first")
			press(tui.CharKey('S'))
			run()
			calls := Encode(f.model().Get("calls"))
			if strings.Count(calls, "digest.checklist.dueNow") != 1 || strings.Count(calls, "digest.checklist.flush") != 1 || a.notice == nil || a.notice.failed {
				t.Fatal(calls, a.notice)
			}
			press(tui.KeyCode{Kind: tui.KeyEnter})
			if a.input == nil || a.modalOpen() || a.workspace.Selected.Identity != sceneMember {
				t.Fatal("Talk lost recipient", a.notice)
			}
		})
	}
}

func TestBoardDigestHeldRefusals(t *testing.T) {
	a, f := heldFixture(t)
	f.change(func(m *Object) { Path(m, "heldPages", "5").(*Object).Set("nextAfter", Num(5)) })
	if page := readHeld(f.core, sceneMember); page.problem == "" || len(page.items) != 0 {
		t.Fatal("partial page accepted", page)
	}
	f.change(func(m *Object) {
		Path(m, "heldPages", "5").(*Object).Set("identityId", cronWorker).Set("nextAfter", nil)
	})
	if page := readHeld(f.core, sceneMember); page.problem == "" {
		t.Fatal("foreign page")
	}
	if _, ok := deliverHeld(f.core, cronWorker, sceneMember, "worker", "req_first"); ok {
		t.Fatal("changed sender")
	}
	f.change(func(m *Object) { m.Set("due", Obj("identityId", cronWorker, "heldCount", Num(1))) })
	if _, ok := deliverHeld(f.core, cronUser, sceneMember, "worker", ""); ok {
		t.Fatal("foreign batch")
	}
	calls := Encode(f.model().Get("calls"))
	if strings.Contains(calls, "digest.checklist.flush") || strings.Contains(calls, "send-now") {
		t.Fatal(calls)
	}
	cell := heldCell{target: *a.workspace.Selected, name: "worker"}
	a.openHeld(cell)
	a.heldKey(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
	a.openHeld(cell)
	a.Apply(a.jobs[0].Run(f.core))
	if !a.digest.held.busy {
		t.Fatal("stale response applied")
	}
	a.jobs = nil
	a.digest.held.busy = false
	a.digest.held.page = heldPage{items: []heldItem{{request: "req_first"}}}
	a.labels.sources[0].snapshot.stale = true
	a.heldKey(plainKey(tui.CharKey('s')))
	a.labels.sources[0].snapshot.stale = false
	delete(a.snapshot().Roster.Members, sceneMember)
	a.heldKey(plainKey(tui.CharKey('S')))
	if len(a.jobs) != 0 {
		t.Fatal("sent from stale status or removed member")
	}
}

func TestBoardDigestHeldEffectivePolicy(t *testing.T) {
	a, f := heldFixture(t)
	field := Obj("value", Obj("mode", "hold"), "source", Obj("kind", "plan", "planId", "quiet"))
	member := Obj("identityId", sceneMember, "effective", Obj("receiving", field), "nextChangeAtMs", Num(3600000))
	f.change(func(m *Object) {
		m.Set("orchestrationOverview", Obj("plans", []any{Obj("id", "quiet", "name", "Quiet hours")}, "members", []any{member}))
	})
	if other := readHeldReceiving(f.core, cronWorker, "worker"); other != nil {
		t.Fatal("matched another identity")
	}
	a.openHeld(heldCell{target: *a.workspace.Selected, name: "worker"})
	a.Apply(a.jobs[0].Run(f.core))
	policy, _, _ := a.heldPolicy(a.digest.held)
	if policy != " ◷ hold all ← Quiet hours · changes 01:00" {
		t.Fatal(policy)
	}
}

func TestAgentsHeldPressTracksThePaintedRequest(t *testing.T) {
	a, f := heldFixture(t)
	draw := func() { a.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 160, 42))) }
	draw()
	a.key(plainKey(tui.CharKey('h')))
	runJobs(t, a, f.core)
	draw()
	p := a.digest.held
	find := func(c rune) tui.Rect {
		t.Helper()
		for _, v := range p.controls {
			if v.key == tui.CharKey(c) && !v.area.IsEmpty() {
				return v.area
			}
		}
		t.Fatalf("missing button %c", c)
		return tui.Rect{}
	}
	button := find('s')
	click := func(k tui.MouseEventKind) {
		a.mouse(tui.MouseEvent{Kind: k, Button: tui.MouseLeft, Row: button.Y, Column: button.X})
	}
	click(tui.MouseDown)
	if p.pressed == nil || len(a.jobs) != 0 {
		t.Fatal("send must wait for release")
	}
	p.selected = 1
	draw()
	click(tui.MouseUp)
	click(tui.MouseDown)
	click(tui.MouseDrag)
	click(tui.MouseUp)
	if len(a.jobs) != 0 {
		t.Fatal("selection changed or dragged, but queued a send")
	}
	click(tui.MouseDown)
	draw()
	click(tui.MouseUp)
	click(tui.MouseUp)
	if len(a.jobs) != 1 {
		t.Fatalf("got %d sends", len(a.jobs))
	}
	runJobs(t, a, f.core)
	if calls := Encode(f.model().Get("calls")); strings.Count(calls, "send-now") != 1 || !strings.Contains(calls, "req_second") {
		t.Fatal(calls)
	}
}

func TestAgentsHeldRefreshRetainsMessageAndPreview(t *testing.T) {
	a, f := heldFixture(t)
	draw := func() string { return screenOf(a, 80, 24) }
	draw()
	a.key(plainKey(tui.CharKey('h')))
	runJobs(t, a, f.core)
	draw()
	p := a.digest.held
	p.page.items[1], p.page.items[0] = p.page.items[0], p.page.items[1]
	draw()
	a.key(plainKey(tui.CharKey('r')))
	a.key(plainKey(tui.CharKey('r')))
	if !p.reloading || len(a.jobs) != 1 {
		t.Fatal("refresh is not single-flight")
	}
	runJobs(t, a, f.core)
	draw()
	if p.selected != 1 || p.page.items[p.selected].request != "req_second" {
		t.Fatal("refresh retargeted the selection")
	}
	footer := p.areas.Footer
	p.page.items = p.page.items[:1]
	p.selected = 0
	s := draw()
	if p.areas.Footer != footer || !strings.Contains(s, "1 / 1") || strings.Count(s, "first") < 2 {
		t.Fatal(s)
	}
}

func TestAgentsHeldDrawerAndDeliveryHandoff(t *testing.T) {
	for _, width := range []uint16{60, 80, 100, 160, 188, 210} {
		a, f := heldFixture(t)
		draw := func() string { return screenOf(a, width, 36) }
		draw()
		a.key(plainKey(tui.CharKey('h')))
		runJobs(t, a, f.core)
		s := draw()
		p := a.digest.held
		if !strings.Contains(s, "Oldest") || !strings.Contains(s, "1 / 2") {
			t.Fatal(s)
		}
		if pane := a.conversation.pane; pane != nil && pane.X > 0 && pane.Width >= 56 && p.areas.Outer.X != pane.X {
			t.Fatalf("held covered roster: %v, %v", p.areas.Outer, *pane)
		}
		a.mouse(tui.MouseEvent{Kind: tui.MouseMoved, Column: p.areas.Content.X, Row: p.areas.Content.Y + 1})
		if p.selected != 0 || a.pointerCue.Y != p.areas.Content.Y+1 {
			t.Fatal("hover changed selection or lost feedback")
		}
		if len(p.arrivals) != 2 {
			t.Fatal("missing queue bins")
		}
		clickAt(a, p.arrivals[1])
		if p.selected != 1 || len(a.jobs) != 0 {
			t.Fatal("bin click failed or changed delivery")
		}
		var next tui.Rect
		for _, c := range p.controls {
			if c.key == tui.CharKey('d') {
				next = c.area
			}
		}
		if next.IsEmpty() {
			t.Fatal("no rule target", s)
		}
		if width == 160 {
			clickAt(a, next)
		} else {
			a.key(plainKey(tui.CharKey('d')))
		}
		draw()
		if a.tab != TabActivity || a.orch.section != sectionAgents || a.workspace.Selected == nil || a.workspace.Selected.Identity != sceneMember || a.modalOpen() || len(a.jobs) > 0 {
			t.Fatalf("failed to open recipient without delivery: %d", width)
		}
	}
}

func TestHeldDeliveryEvidence(t *testing.T) {
	for _, tc := range []struct {
		state, reason string
		offline       bool
		mark, detail  string
		role          clistyle.Role
	}{
		{"", "", false, "@", "", clistyle.RoleWaiting},
		{"ok", "not_deliverable", false, "@", "", clistyle.RoleWaiting},
		{"late", "not_idle", false, "!", "! Late: failing for 3h 12m, limit 5m. Agent not idle.", clistyle.RoleBlocked},
		{"unknown", "no_data", false, "@", "@ Delivery unknown: missing data.", clistyle.RoleMuted},
		{"late", "error", true, "@", "@ Waiting: agent is offline.", clistyle.RoleMuted},
	} {
		t.Run(tc.state+tc.reason, func(t *testing.T) {
			a, f := heldFixture(t)
			a.asciiGlyphs = true
			a.nowMS = 200 * 60000
			a.snapshot().Roster.Members[sceneMember].Presence = ptr(!tc.offline)
			status, _, _ := a.labels.digest()
			m := status.members[sceneMember]
			m.oldestHeldAgeMS, m.statsObservedAtMS = ptr(a.nowMS), ptr(a.nowMS)
			m.delivery = digestDelivery{state: tc.state, reason: tc.reason, since: 8 * 60000, limit: 300000}
			status.members[sceneMember] = m
			if s := screenOf(a, 60, 36); !strings.Contains(s, tc.mark+"   2") {
				t.Fatal(s)
			}
			a.key(plainKey(tui.CharKey('h')))
			runJobs(t, a, f.core)
			_, detail, role := a.heldPolicy(a.digest.held)
			if strings.TrimSpace(detail) != tc.detail || role != tc.role {
				t.Fatalf("%q role %v", detail, role)
			}
			if s := screenOf(a, 60, 36); !strings.Contains(s, tc.detail) {
				t.Fatal(s)
			}
			if tc.detail != "" {
				s := screenOf(a, 36, 30)
				if !strings.Contains(s, tc.detail[:12]) {
					t.Fatal(s)
				}
			}
			a.digest.held.reloading = true
			if _, notice, role := a.heldPolicy(a.digest.held); !strings.Contains(notice, "Refreshing") || role != clistyle.RoleWaiting {
				t.Fatalf("notice %q %v", notice, role)
			}
		})
	}
}

// The board repeats Core's held count, so what no longer waits leaves no text.
func TestHeldCellShowsOnlyWhatWaits(t *testing.T) {
	for _, tc := range []struct {
		name  string
		count uint64
		text  string
	}{
		{"answered request", 0, ""},
		{"quiet reply", 0, ""},
		{"open request", 1, "◷   1"},
		{"overdue low request", 1, "◷   1"},
		{"overdue low reply", 1, "◷   1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _ := heldFixture(t)
			status, _, _ := a.labels.digest()
			m := status.members[sceneMember]
			m.heldCount = ptr(tc.count)
			status.members[sceneMember] = m
			screen := screenOf(a, 100, 36)
			if tc.text == "" && strings.Contains(screen, "◷   ") || tc.text != "" && !strings.Contains(screen, tc.text) {
				t.Fatal(screen)
			}
		})
	}
}
