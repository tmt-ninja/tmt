package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

const hostReportFixture = `{"version":1,"hosts":[
{"host":"tmux","title":"tmux","state":"builtin","status":{"installed":true,"running":true,"version":"3.8","sessions":[]}},
{"host":"rex","title":"Rex","state":"ok","status":{"installed":true,"running":true,"version":"1.0.1","sessions":[{"id":"1","name":"dev.2"},{"id":"2","name":"my team"}],"truncated":true}},
{"host":"pty","title":"Built-in terminal","state":"builtin","status":{"installed":true,"running":true,"sessions":[]}},
{"host":"other","title":"Other","state":"ok","status":null,"error":"timeout"},
{"host":"herdr","title":"Herdr","state":"ok","status":{"installed":false,"running":false,"sessions":[]}}]}`

func TestHostsSettings(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	a.driver = "rex"
	a.openHelp(true)
	screenOf(a, 80, 24)
	a.help.choices.list.Select("hosts")
	pressKey(a, tui.KeyEnter, 0)
	p := a.help.hosts
	if p == nil || !strings.Contains(screenOf(a, 80, 24), "Checking hosts") {
		t.Fatal("missing read")
	}
	runJobs(t, a, fakeTMT(t, `[ "$*" = "host ls --json" ] || exit 9
printf '%s\n' '`+hostReportFixture+`'`))
	for _, width := range []uint16{160, 100, 80, 60, 80} {
		text := screenOf(a, width, 24)
		for _, s := range []string{"› Rex", "Built-in terminal", "✓ Running", "1.0.1", "driver approved", "Not known", "▸ Not installed", "Herdr"} {
			if !strings.Contains(text, s) {
				t.Fatalf("missing %q at %d\n%s", s, width, text)
			}
		}
	}
	pressKey(a, tui.KeyEnd, 0)
	screenOf(a, 80, 24)
	pressKey(a, tui.KeyEnter, 0)
	if !strings.Contains(screenOf(a, 80, 24), "○ Not installed") {
		t.Fatal("could not expand")
	}
	pressKey(a, tui.KeyDown, 0)
	pressKey(a, tui.KeyDown, 0)
	if !strings.Contains(screenOf(a, 80, 24), "› Herdr") {
		t.Fatal("lost selection")
	}
	pressKey(a, tui.KeyHome, 0)
	pressKey(a, tui.KeyUp, 0)
	if !strings.Contains(screenOf(a, 80, 24), "› tmux") {
		t.Fatal("moved past first")
	}
	typeText(a, "r")
	runJobs(t, a, fakeTMT(t, "exit 1"))
	if text := screenOf(a, 80, 24); !strings.Contains(text, "not known") || strings.Contains(text, "Running") {
		t.Fatal(text)
	}
	typeText(a, "r")
	pressKey(a, tui.KeyEsc, 0)
	if a.help == nil || a.help.hosts != nil {
		t.Fatal("Esc should return to Settings")
	}
	a.chooseSetting("hosts")
	screenOf(a, 80, 24)
	clickAt(a, tui.NewRect(0, 0, 1, 1))
	runJobs(t, a, fakeTMT(t, "exit 1"))
	if a.help == nil || a.help.hosts != nil {
		t.Fatal("outside click or late read reopened Hosts")
	}
}

func TestHostsSettingsNextSteps(t *testing.T) {
	for _, tc := range []struct{ state, report, status, approval, next string }{
		{"ok", `"status":{"installed":true,"running":false}`, "○ Not running", "driver approved", "Open Rex to use it, then press r."},
		{"unapproved", `"status":null,"error":"driver not approved"`, "Not known", "not approved", "Run tmt driver install rex in your own terminal."},
		{"changed", `"status":null,"error":"could not verify driver approval"`, "◆ Driver changed", "not approved", "Review the Rex driver with tmt approve in your own terminal."},
		{"ok", `"status":null,"error":"timeout"`, "Not known", "driver approved", "Status not known. Press r to check again or run tmt host ls."},
	} {
		t.Run(tc.state+"-"+tc.status, func(t *testing.T) {
			a := sceneCaseAt(t, "hosts", boardLooks()[0].look, [2]uint16{100, 36})
			p := a.help.hosts
			p.rows = decodeHostStatuses(decodeText(t, `{"version":1,"hosts":[{"host":"rex","title":"Rex","state":"`+tc.state+`",`+tc.report+`}]}`))
			p.reconcile()
			text := screenOf(a, 100, 36)
			for _, want := range []string{"› Rex", tc.status, tc.approval, tc.next} {
				if !strings.Contains(text, want) {
					t.Fatalf("missing %q\n%s", want, text)
				}
			}
		})
	}
}

func TestHostsSettingsRefresh(t *testing.T) {
	a := sceneCaseAt(t, "hosts", boardLooks()[0].look, [2]uint16{80, 24})
	screenOf(a, 80, 24)
	typeText(a, "r")
	runJobs(t, a, fakeTMT(t, `echo '{"version":1,"hosts":[{"host":"tmux","state":"builtin","status":{"installed":true}},{"host":"rex","title":"Rex","state":"changed","status":null,"error":"approval required"}]}'`))
	text := screenOf(a, 80, 24)
	for _, want := range []string{"› Rex", "Driver changed", "not approved", "tmt approve", "Not known"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q after refresh\n%s", want, text)
		}
	}
	if strings.Contains(text, "Not running") || strings.Contains(text, "1.0.1") {
		t.Fatal(text)
	}
}

func TestRexMixedHosts(t *testing.T) {
	for _, host := range []string{tmuxHost, "herdr", builtInHost, "rex"} {
		t.Run(host, func(t *testing.T) {
			a := sceneBoard(t, boardLooks()[0].look)
			a.driver = "rex"
			row := a.selectedRow()
			row.Set("pane", Obj("location", Obj("host", host)))
			if a.memberOpenHint(*a.workspace.Selected) == nil {
				t.Fatal("missing open key")
			}
			h := hostAction{selection: a.hostActionSelection()}
			preview, problem := h.preview("jump")
			if problem != "" {
				t.Fatal(problem)
			}
			id, reason := hostFocusID(row, a.driver)
			typeText(a, "z")
			if host == "rex" {
				if preview != "tmt focus "+sceneMember+" --json" || id != sceneMember || reason != "" || len(a.jobs) != 1 || a.jobs[0].Progress() != "Jumping…" {
					t.Fatalf("preview %q, target %q, reason %q", preview, id, reason)
				}
				return
			}
			if host == tmuxHost || host == builtInHost {
				framedID, framed := a.terminal.framedIdentity()
				if !framed || framedID != sceneMember || !strings.Contains(preview, "open member terminal") || id != "" || !strings.Contains(reason, "terminal") || a.notice != nil || len(a.jobs) != 0 {
					t.Fatalf("preview %q, target %q, reason %q, frame %q %v, notice %+v", preview, id, reason, framedID, framed, a.notice)
				}
				return
			}
			if !strings.Contains(preview, "open conversation") || id != "" || !strings.Contains(reason, "conversation") || a.isFramed() || a.focus != 1 || a.rightTab != RightTalk || a.notice != nil || len(a.jobs) != 0 {
				t.Fatalf("preview %q, target %q, reason %q, focus %d, frame %v, notice %+v", preview, id, reason, a.focus, a.isFramed(), a.notice)
			}
		})
	}
}

func TestNewMemberStableHostLabels(t *testing.T) {
	l := &launchLoaded{}
	for name, want := range map[string]string{tmuxHost: "tmux", builtInHost: "Built-in terminal (no tmux)", "herdr": "Herdr"} {
		before := l.label(name)
		l.status = append(l.status, hostStatus{name: name, title: "Different title"})
		if got := l.label(name); before != want || got != want {
			t.Fatalf("%s changed from %q to %q, want %q", name, before, got, want)
		}
	}
}

func TestNewMemberPublishedHost(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	d := a.newMemberDraft("")
	l := &launchLoaded{hosts: []LaunchHost{{Name: "future", State: "ok", Argv: []string{"start", "{session}", "{command}"}}},
		status: decodeHostStatuses(decodeText(t, `{"version":1,"hosts":[{"host":"future","title":"Future Terminal","state":"ok","status":{"installed":true,"running":true,"sessions":[{"name":"dev.2"}]}}]}`))}
	d.set(slotHost, "future")
	choices := d.choices(slotHost, l)
	if len(choices) != 1 || choices[0].label != "Future Terminal" || !containsSlot(d.visible(l), slotSession) || d.text(slotSession) != "product" || d.choices(slotSession, l)[0].label != "dev.2" {
		t.Fatal(choices)
	}
	l.status[0].running = false
	if defaultHost(l) != nil || !strings.Contains(l.status.refusal("future"), "Open Future Terminal") {
		t.Fatal("stopped external host admitted")
	}
	l.hosts[0].Name = "herdr"
	d.set(slotHost, "herdr")
	if containsSlot(d.visible(l), slotSession) {
		t.Fatal("Herdr must keep its existing form")
	}
	l.hosts[0].Name = "future"
	l.hosts[0].Argv = nil
	d.set(slotHost, "future")
	if containsSlot(d.visible(l), slotSession) {
		t.Fatal("no session placeholder")
	}
}

func TestRexFocus(t *testing.T) {
	for _, name := range []string{"TMUX", "TMUX_PANE", "HERDR_PANE_ID", "HERDR_SOCKET_PATH", "TMT_PTY_PANE"} {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
	t.Setenv("REX_BLOCK", "block:fixture")
	t.Setenv("REX_SERVER", "unix://"+filepath.Join(t.TempDir(), "fixture.sock"))
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	a := sceneBoard(t, boardLooks()[0].look)
	a.driver = boardDriver()
	os.Unsetenv("REX_SERVER")
	os.Unsetenv("REX_BLOCK")
	a.selectedRow().Set("pane", Obj("location", Obj("host", "rex")))
	if a.driver != "rex" {
		t.Fatal(a.driver)
	}
	for _, answer := range []string{`echo '{"focused":{"pane":"rex_target"},"from":{"pane":"rex_board"},"client":"rex_test"}'`, `echo '{"error":{"code":"RECONCILIATION_FAILED","message":"Host driver rex: the pane is in another Rex session; switch to it in the Rex app"}}';exit 1`} {
		typeText(a, "z")
		runJobs(t, a, fakeTMT(t, `[ "$*" = "focus `+sceneMember+` --json" ] || exit 9
`+answer))
		want := "Showing worker (rex_target)."
		if strings.Contains(answer, "error") {
			want = "another Rex session"
			if text := screenOf(a, 80, 36); !strings.Contains(text, "Switch sessions in Rex.") {
				t.Fatal(text)
			}
		}
		if a.notice == nil || !strings.Contains(a.notice.text, want) || a.isFramed() {
			t.Fatalf("want %q, got %+v", want, a.notice)
		}
	}
}

func TestRexLaunch(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	a.references = boardInventory{agents: map[string]inventoryAgent{}}
	root := t.TempDir()
	marker := filepath.Join(root, "started")
	core := fakeTMT(t, `case "$*" in
"host templates --json") printf '%s\n' '{"version":1,"callerHost":"rex","hosts":[{"host":"rex","state":"ok","launch":{"argv":["sh","-c","printf %s \"$1\" >> `+marker+`","fixture","{session}","{command}"],"placeholders":["session","command"]}}]}' ;;
"host ls --json") if [ -f '`+root+`/status' ]; then cat '`+root+`/status';else printf '%s\n' '`+hostReportFixture+`';fi ;;
config*) echo '{"paths":{"global":"`+root+`/config.toml"}}' ;;
api*) cat >/dev/null; echo '{"drivers":[]}' ;;
identity*) echo '{"error":{"code":"NAME_NOT_FOUND","message":"missing"}}';exit 1 ;;
ls*) if [ -f `+marker+` ];then echo '{"identities":[{"id":"99999999-9999-4999-8999-999999999999","name":"night-2","location":{"host":"rex","session":"dev.2"}}]}';else echo '{"identities":[]}';fi ;;
*) exit 9 ;;
esac`)
	a.workspaceAction("NewMember")
	runJobs(t, a, core)
	c := a.newMember
	if c.loaded == nil || c.loaded.status != nil || len(a.jobs) != 1 || !a.jobs[0].Aside() {
		t.Fatal("templates must open before the independent status read")
	}
	c.openList(slotSession)
	c.list.filter = tui.NewEditor("dev")
	runJobs(t, a, core)
	if rows := c.rows(); len(rows) != 2 || c.list.row != 1 || rows[c.list.row].value != nil {
		t.Fatal("session update displaced typed choice", rows)
	}
	c.list = nil
	if c.loaded == nil || c.draft.text(slotHost) != "rex" || c.draft.text(slotSession) != "product" || !containsSlot(c.draft.visible(c.loaded), slotSession) {
		t.Fatalf("Rex draft %s", screenOf(a, 100, 36))
	}
	c.draft.set(slotName, "night-2")
	c.draft.set(slotTool, "codex")
	c.draft.saved = false
	c.openList(slotSession)
	if rows := c.rows(); len(rows) != 3 || rows[0].label != "dev.2" || rows[1].label != "my team" || rows[2].value != nil {
		t.Fatal(rows)
	}
	c.more = true
	c.at = focusSlot(slotSession)
	if text := screenOf(a, 80, 36); !strings.Contains(text, "dev.2") || !strings.Contains(text, "my team") {
		t.Fatal(text)
	}
	pressKey(a, tui.KeyDown, 0)
	pressKey(a, tui.KeyUp, 0)
	pressKey(a, tui.KeyEnter, 0)
	review, problem := c.draft.review(c.loaded)
	if problem != "" || review.session != "dev.2" {
		t.Fatal(problem)
	}
	// The server can stop between choosing the session and Create.
	stopped := strings.Replace(hostReportFixture, `"running":true,"version":"1.0.1","sessions":[{"id":"1","name":"dev.2"},{"id":"2","name":"my team"}],"truncated":true`, `"running":false,"sessions":[]`, 1)
	if err := os.WriteFile(filepath.Join(root, "status"), []byte(stopped), 0600); err != nil {
		t.Fatal(err)
	}
	if result, err := launchMember(core, review); err == nil || result.changed == nil || !strings.Contains(err.Message, "Open Rex") {
		t.Fatalf("stopped before launch: %+v %v", result, err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("host launched after stopping")
	}
	if err := os.WriteFile(filepath.Join(root, "status"), []byte(hostReportFixture), 0600); err != nil {
		t.Fatal(err)
	}
	result, err := launchMember(core, review)
	raw, _ := os.ReadFile(marker)
	if err != nil || result.id != "99999999-9999-4999-8999-999999999999" || string(raw) != "dev.2" {
		t.Fatalf("launch %+v %v %q", result, err, raw)
	}
	for _, change := range []string{"stopped", "changed"} {
		h := c.loaded.status.find("rex")
		if change == "stopped" {
			h.running = false
		} else {
			h.state = "changed"
			h.known = false
		}
		if len(c.draft.choices(slotHost, c.loaded)) != 0 || defaultHost(c.loaded) != nil {
			t.Fatal(change)
		}
		if _, reason := c.draft.review(c.loaded); reason == "" {
			t.Fatal("stale choice admitted", change)
		}
	}
}
