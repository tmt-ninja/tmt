package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func rowToolFixture(t *testing.T, mode string) (*boardApp, *Core, string) {
	t.Helper()
	a := sceneBoard(t, boardLooks()[0].look)
	const lead = "44444444-4444-4444-8444-444444444444"
	s := a.snapshot()
	s.Roster.Squads[0].Lead = ptr(lead)
	s.Roster.Squads[0].Members = append(s.Roster.Squads[0].Members, lead)
	s.Roster.Members[lead] = &OpsMember{ID: lead, Name: "captain"}
	s.Rows[memberTarget(ptr(sceneRoom), lead)] = Obj("id", lead, "name", "captain")
	dir := filepath.Dir(sceneConfigFile(t, a))
	core := fakeTMT(t, `root='`+dir+`'
mode='`+mode+`'
case "$1" in
config) printf '{"paths":{"global":"%s/config.toml"}}\n' "$root";;
room) echo '{"room":{"id":"`+sceneRoom+`"}}';;
talk) printf '%s\n' "$@" > "$root/note"; echo '{"requestId":"req_note"}';;
api)
 input=$(cat)
 printf '%s\n' "$input" >> "$root/api"
 case "$input" in
 *'"user.identity"'*) echo '{"identityId":"`+*a.view.meID+`","name":"Owner"}';;
 *'"rooms.roster"'*)
  pending='work'
  if [ -f "$root/conflict" ]; then pending='review';fi
  printf '{"members":[{"id":"`+sceneMember+`","name":"worker","lifetime":"saved","metadata":{"squad.product.pending":"%s","squad.product.state":"raw"}},{"id":"`+lead+`","name":"captain","lifetime":"saved","metadata":{"squad.product.role":"lead"}}]}\n' "$pending";;
 *'"identity.meta.apply"'*)
  case "$mode" in
  conflict) touch "$root/conflict";echo '{"error":{"code":"METADATA_CONFLICT","current":{"squad.product.pending":"review"},"message":"stale"}}';exit 1;;
  unknown) echo '{"changed":true}';;
  *) echo '{"identityId":"`+sceneMember+`","changed":true}';;
  esac;;
 *'"dispatch.create"'*)
  if [ ! -f "$root/retry" ];then touch "$root/retry";echo '{"error":{"code":"REFUSED","message":"try later"}}';exit 1;fi
  op=$(printf '%s' "$input"|sed -E 's/.*"operationId":"([^"]+)".*/\1/')
  printf '{"operationId":"%s","items":[{"recipientId":"`+sceneMember+`","acceptance":"queued","requestId":"req_one"}]}\n' "$op";;
 *) exit 8;;
 esac;;
*) exit 9;;
esac`)
	return a, core, dir
}

func rowToolFrame(t *testing.T, a *boardApp, width uint16, want ...string) {
	t.Helper()
	b := tui.EmptyBuffer(tui.NewRect(0, 0, width, 36))
	a.renderFrame(b)
	for _, txt := range want {
		if !bufferContains(b, txt) {
			lines, _ := encodeFrame(b)
			t.Fatalf("missing %q\n%s", txt, strings.Join(lines, "\n"))
		}
	}
}

func TestRowStatusApply(t *testing.T) {
	for _, mode := range []string{"conflict", "unknown", "retry"} {
		t.Run(mode, func(t *testing.T) {
			a, core, dir := rowToolFixture(t, mode)
			a.openRowActions()
			for i, e := range a.menu.entries {
				if e.label == "Update status" {
					a.menu.selected = i
					break
				}
			}
			key := func(k tui.KeyCodeKind) { pressKey(a, k, 0) }
			key(tui.KeyEnter)
			runJobs(t, a, core)
			d := a.rowTool
			if d == nil || d.status == nil || d.clear || d.replace {
				t.Fatalf("status %+v", d)
			}
			rowToolFrame(t, a, 60, "Update status", "› [ ] Clear pending", "Old: \"work\"", "Old: \"raw\"")
			key(tui.KeyEnter)
			key(tui.KeyDown)
			key(tui.KeyEnter)
			a.paste("raw")
			key(tui.KeyDown)
			typeText(a, "finished")
			key(tui.KeyDown)
			rowToolFrame(t, a, 100, "Apply and notify", "Reason: finished")
			key(tui.KeyEnter)
			key(tui.KeyEnter)
			runJobs(t, a, core)
			switch mode {
			case "conflict":
				if d.clear || d.replace || d.focus != 0 || d.status == nil || *d.status.raw[0] != "review" {
					t.Fatalf("conflict %+v", d)
				}
				rowToolFrame(t, a, 100, "review", "Selected values changed")
			case "unknown":
				rowToolFrame(t, a, 100, "Apply outcome unknown")
				key(tui.KeyEnter)
			case "retry":
				rowToolFrame(t, a, 100, "Retry notification only")
				key(tui.KeyEnter)
				runJobs(t, a, core)
				rowToolFrame(t, a, 100, "worker: queued")
				key(tui.KeyEnter)
			}
			if len(a.TakeJobs()) != 0 {
				t.Fatal("unexpected replay")
			}
			raw, _ := os.ReadFile(filepath.Join(dir, "api"))
			var writes, dispatches []string
			for _, line := range strings.Split(string(raw), "\n") {
				if strings.Contains(line, "identity.meta.apply") {
					writes = append(writes, line)
				}
				if strings.Contains(line, "dispatch.create") {
					dispatches = append(dispatches, line)
				}
			}
			if len(writes) != 1 || !strings.Contains(writes[0], `"expect":{"value":"work"},"then":"remove"`) || !strings.Contains(writes[0], `"expect":{"value":"raw"},"then":{"set":"raw"}`) {
				t.Fatalf("atomic expectations %v", writes)
			}
			if mode == "retry" {
				if len(dispatches) != 2 || dispatches[0] != dispatches[1] || !strings.Contains(dispatches[0], "Reason: finished") || strings.Contains(dispatches[0], "state: raw") {
					t.Fatalf("notification %v", dispatches)
				}
			} else if len(dispatches) > 0 {
				t.Fatal("unconfirmed update notified")
			}
		})
	}
}

func TestRowReplyNote(t *testing.T) {
	a, core, dir := rowToolFixture(t, "note")
	a.view.replies = []*Object{Obj("requestId", "req_one", "recipientId", sceneMember, "response", "first\n漢字")}
	a.snapshot().Sections = map[OpsTarget]map[OpsKeyScope]WorkspaceKeys{*a.workspace.Selected: {ScopeMember: {Bindings: Bindings{"V": mustParseAction("view-reply"), "a": mustParseAction("annotate lead")}}}}
	a.key(plainKey(tui.CharKey('V')))
	rowToolFrame(t, a, 80, "Response", "first", "漢 字")
	a.key(plainKey(tui.CharKey('s')))
	a.key(tui.NewKeyEvent(tui.CharKey('a'), tui.KeyModControl))
	a.key(plainKey(tui.CharKey('a')))
	rowToolFrame(t, a, 80, "Note to captain", "Quote")
	a.paste("check this")
	a.view.replies[0].Set("response", "edited")
	pressKey(a, tui.KeyEnter, 0)
	if len(a.TakeJobs()) != 0 || !strings.Contains(a.rowTool.notice, "Draft retained") {
		t.Fatal("sent edited source")
	}
	a.view.replies[0].Set("response", "first\n漢字")
	pressKey(a, tui.KeyEnter, 0)
	runJobs(t, a, core)
	raw, _ := os.ReadFile(filepath.Join(dir, "note"))
	if !strings.Contains(string(raw), "captain\n[product · worker]\n> first\n> 漢字\n\ncheck this") || a.rowTool != nil {
		t.Fatalf("note %q draft %+v", raw, a.rowTool)
	}
	a.perform(mustParseAction("view-reply"))
	a.view.replies[0].Set("response", "replacement")
	a.key(plainKey(tui.CharKey('a')))
	if a.rowTool.kind != "view-reply" || !strings.Contains(a.rowTool.notice, "changed") {
		t.Fatal("attached stale response")
	}
	pressKey(a, tui.KeyEsc, 0)
	a.references.agents = map[string]inventoryAgent{sceneMember: {name: "worker", canonical: "worker"}}
	rowToolFrame(t, a, 120)
	a.openMemberMenu(sceneMember, tui.NewRect(10, 5, 8, 1))
	rowToolFrame(t, a, 120, "Note to lead")
	a.key(plainKey(tui.CharKey('a')))
	if a.rowTool == nil || !a.rowTool.lead {
		t.Fatal("mention did not open a lead note")
	}
	typeText(a, "review")
	a.snapshot().Roster.Squads[0].Lead = nil
	pressKey(a, tui.KeyEnter, 0)
	if len(a.TakeJobs()) != 0 || a.rowTool.note.text.String() != "review" {
		t.Fatal("redirected or dropped draft")
	}
}

func TestRowQuoteSendRange(t *testing.T) {
	a, _, _ := rowToolFixture(t, "note")
	a.view.replies = []*Object{Obj("requestId", "req_one", "recipientId", sceneMember, "response", "x漢字y")}
	a.skills.hold(sceneMember, nil, time.Now())
	a.composeMessage()
	key := *a.rowReply().key
	if !a.input.insertQuote("漢字", "worker", quoteSource{exact: true, key: key, start: 1, end: 7}) {
		t.Fatal("quote")
	}
	a.view.replies[0].Set("response", "xy漢字")
	pressKey(a, tui.KeyEnter, 0)
	if jobs := a.TakeJobs(); len(jobs) != 0 || a.input == nil || !strings.Contains(a.input.text.String(), "漢字") || a.notice == nil || !strings.Contains(a.notice.text, "source changed") {
		t.Fatalf("moved quote sent or lost: jobs %d, notice %+v, input %+v", len(jobs), a.notice, a.input)
	}
	a.view.replies[0].Set("response", "x漢字updated")
	pressKey(a, tui.KeyEnter, 0)
	if len(a.TakeJobs()) != 1 {
		t.Fatal("matching source range did not send")
	}
}

func TestRowStatusRawValidation(t *testing.T) {
	s := statusEdit{preview: statusPreview{keys: [2]string{"pending", "state"}}, replace: true, state: "working"}
	changes, _, err := s.changes()
	if err != nil || len(changes) != 1 || Path(changes[0], "expect") != "absent" {
		t.Fatalf("expected absent: %v %v", changes, err)
	}
	for _, bad := range []string{"", "x\n", strings.Repeat("漢", 342), "working"} {
		s.preview.raw[1] = &bad
		if _, _, err := s.changes(); err == nil {
			t.Fatalf("accepted invalid or unchanged old value %q", bad)
		}
	}
}

func TestRowNoteMemberAndStatusCancel(t *testing.T) {
	a, core, dir := rowToolFixture(t, "note")
	a.composeMessage()
	typeText(a, "kept talk draft")
	pressKey(a, tui.KeyEsc, 0)
	a.perform(mustParseAction("update-status"))
	pressKey(a, tui.KeyEsc, 0)
	runJobs(t, a, core)
	if a.rowTool != nil {
		t.Fatal("late preview reopened cancelled form")
	}
	a.perform(mustParseAction("annotate member"))
	rowToolFrame(t, a, 80, "Note to worker")
	typeText(a, "for you")
	hit := a.rowTool.hits.Buttons[0]
	if hit == nil {
		t.Fatal("missing send button")
	}
	a.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: hit.X, Row: hit.Y})
	runJobs(t, a, core)
	raw, _ := os.ReadFile(filepath.Join(dir, "note"))
	if !strings.Contains(string(raw), "worker\n[product · worker] for you") {
		t.Fatalf("member note %q", raw)
	}
	a.composeMessage()
	if a.input.text.String() != "kept talk draft" {
		t.Fatal("lost Talk draft")
	}
}
