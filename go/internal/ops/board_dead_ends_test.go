package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Places of #9100 where a person had no next step.

func TestCloseAsksWhenCoreFindsAProgram(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	target := memberTarget(ptr(string(sceneRoom)), sceneMember)
	app.workspace.Selected = &target
	app.terminals.members = map[string]*terminalMember{sceneMember: {rows: []terminalRow{{id: "term_1", name: ptr("logs")}}}}
	calls := filepath.Join(t.TempDir(), "calls")
	core := fakeTMT(t, `request=$(cat); printf '%s\n' "$request" >> '`+calls+`'
case "$request" in
*'"force":true'*) printf '%s\n' '{"closed":true}' ;;
*) printf '%s\n' '{"error":{"code":"TERMINAL_BUSY","message":"A program runs there."}}'; exit 1 ;;
esac`)
	app.terminals.close(sceneMember, "term_1", false)
	app.offerTerminals()
	runJobs(t, app, core)
	if app.confirm == nil || !strings.Contains(app.confirm.title, "logs") || !strings.Contains(strings.Join(app.confirm.lines, " "), "Closing ends it") {
		t.Fatalf("no question: %+v, notice %+v", app.confirm, app.notice)
	}
	app.confirm.choose(app)
	app.confirm = nil
	app.offerTerminals()
	runJobs(t, app, core)
	if raw, _ := os.ReadFile(calls); !strings.Contains(string(raw), `"force":true`) || len(app.terminals.members[sceneMember].rows) != 0 {
		t.Fatalf("the yes did not close it: %s", raw)
	}
}

func TestAMemberWithoutATerminalSaysHowItGetsOne(t *testing.T) {
	app := editCase(t, "edit-member-form", boardLooks()[0].look)
	if got := app.noTerminals(sceneMember); !strings.HasPrefix(got, "worker has no terminal now. ") || !strings.HasSuffix(got, ", choose Resume, then press t.") {
		t.Fatalf("%q", got)
	}
}

func TestSquadNamesProposeTheNameThatWasMeant(t *testing.T) {
	for name, want := range map[string]string{
		"My Team": "'My Team' cannot be a squad name. Use: my-team", "Ops_2": "'Ops_2' cannot be a squad name. Use: ops-2",
		"團隊": "", "2nd": "", "a!b": "", "Team Ünit": "", "": "", strings.Repeat("A", 30): "",
	} {
		got := squadNameInvalid(name).Message
		if want == "" {
			want = "Squad name '" + name + "' cannot be used. Use up to 24 lowercase letters, digits and dashes, and start with a letter."
		}
		if got != want {
			t.Errorf("%q: %s", name, got)
		}
	}
}

// Edit needs the board's read of the member. It waits for the next one.
func TestEditReadsAgainAndOpens(t *testing.T) {
	for _, comes := range []bool{true, false} {
		app := editCase(t, "edit-member-form", boardLooks()[0].look)
		app.newMember, app.modal = nil, false
		read := app.references
		app.references = boardInventory{agents: map[string]inventoryAgent{}}
		app.openMemberEdit()
		if app.newMember != nil || !app.refreshWanted {
			t.Fatalf("it did not ask for a read: %+v", app.notice)
		}
		if comes {
			app.references = read
		}
		app.reopenEdit()
		if opened := app.newMember != nil && app.newMember.edit != nil; opened != comes {
			t.Fatalf("the read came %t, Edit opened %t: %+v", comes, opened, app.notice)
		}
		if !comes && !strings.Contains(app.notice.text, "could not be read") {
			t.Fatalf("notice %+v", app.notice)
		}
		app.refreshWanted = false
		app.reopenEdit()
		if app.refreshWanted {
			t.Fatal("it asks for ever")
		}
	}
}

func TestIdleAlertReadsASecondTimeByItself(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	selected := squadTarget(sceneRoom)
	app.workspace.Selected = &selected
	good := idleTMT(t, app)
	once := filepath.Join(t.TempDir(), "once")
	core := fakeTMT(t, `if [ ! -e '`+once+`' ]; then : > '`+once+`'; exit 1; fi
exec '`+good.executable+`' "$@"`)
	app.workspaceAction("IdleAlert")
	runJobs(t, app, core)
	if e := app.idleEditor; e == nil || e.config == nil || e.notice != nil {
		t.Fatalf("editor %+v", e)
	}
}
