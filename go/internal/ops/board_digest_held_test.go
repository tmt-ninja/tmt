package ops

import (
	"fmt"
	"strings"
	"testing"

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
	policy, _ := a.heldPolicy(a.digest.held)
	if policy != " ◷ hold all ← Quiet hours · changes 01:00" {
		t.Fatal(policy)
	}
}
