package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// put writes one of the fixture's answers.
func (f *memberFixture) put(t *testing.T, file, value string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.root, file), []byte(value), 0o600); err != nil {
		t.Fatal(err)
	}
}

// One member's link does not depend on who else joined or left meanwhile.
func TestAddingAMemberReadsTheSquadAgain(t *testing.T) {
	for _, kind := range []string{"add", "assign"} {
		f := newMemberFixture(t, rosterMember("other", Obj()))
		f.put(t, "room", `{"room":{"id":"room","name":"squad-p","revision":9,"retired":false}}`)
		f.put(t, "sol-metadata", `{"metadata":{}}`)
		// An agent started without --save joins as it is, as in the CLI.
		f.put(t, "sol-temporary", "")
		config, err := LoadConfig(f.core)
		if err != nil {
			t.Fatal(err)
		}
		op := &workspaceOperation{kind: kind, room: &roomTarget{"room", "p", 3}, member: ptr("sol")}
		outcome, err := applyWorkspace(f.core, config, op, nil)
		if err != nil || !outcome.Complete || !strings.Contains(f.calls(), "room join room --identity sol") {
			t.Fatalf("%s: %v %s\n%s", kind, err, Encode(outcome.Document), f.calls())
		}
		if strings.Contains(f.calls(), "identity create") {
			t.Fatalf("%s saved a member nobody asked to save", kind)
		}
	}
}

func TestWorkspaceRefusesAnAbsentMemberOrDeletedSquad(t *testing.T) {
	for _, c := range []struct{ room, member, kind, code string }{
		{`{"room":{"id":"room","name":"squad-p","revision":3,"retired":false}}`, "sol", "remove", "SQUAD_NOT_MEMBER"},
		{`{"room":{"id":"room","name":"squad-p","revision":3,"retired":true}}`, "sol", "add", "ROOM_REVISION_CONFLICT"},
	} {
		f := newMemberFixture(t, rosterMember("other", Obj()))
		f.put(t, "room", c.room)
		config, _ := LoadConfig(f.core)
		_, err := applyWorkspace(f.core, config, &workspaceOperation{kind: c.kind, room: &roomTarget{"room", "p", 3}, member: &c.member}, nil)
		if err == nil || err.Code != c.code || !strings.HasSuffix(err.Message, "Nothing was changed.") || strings.Contains(f.calls(), "room join") || strings.Contains(f.calls(), "room leave") {
			t.Fatalf("%s: %v\n%s", c.code, err, f.calls())
		}
	}
}

func TestAReviewedSquadThatWasRenamedIsNotWritten(t *testing.T) {
	core := fakeTMT(t, `printf '%s\n' '{"room":{"id":"r1","name":"squad-other","revision":4,"retired":false}}'`)
	_, err := applyWorkspace(core, nil, &workspaceOperation{kind: "rename-squad", room: &roomTarget{"r1", "core", 3}, name: "next"}, nil)
	if err == nil || err.Code != "ROOM_REVISION_CONFLICT" || err.Message != "Squad core was renamed or deleted in the meantime. Nothing was changed." {
		t.Fatalf("err = %v", err)
	}
}

// Somebody joined or left after the review, so the room is at a later
// revision. Neither the lead, the name nor a deletion depends on that.
func TestAReviewedChangeGoesOnWhenOthersJoinedOrLeft(t *testing.T) {
	t.Run("lead", func(t *testing.T) {
		f := newMemberFixture(t, rosterMember("sol", Obj()), rosterMember("joined", Obj()))
		f.put(t, "room", `{"room":{"id":"room","name":"squad-p","revision":9,"retired":false}}`)
		f.put(t, "leads", `"sol"`)
		config, _ := LoadConfig(f.core)
		outcome, err := applyWorkspace(f.core, config, &workspaceOperation{kind: "lead", room: &roomTarget{"room", "p", 3}, member: ptr("sol")}, nil)
		if err != nil || !outcome.Complete || !strings.Contains(f.calls(), "identity meta set") {
			t.Fatalf("%v %s\n%s", err, Encode(outcome.Document), f.calls())
		}
	})
	t.Run("rename", func(t *testing.T) {
		_, core, config := newRenameFixture(t, "")
		outcome, err := applyWorkspace(core, config, &workspaceOperation{kind: "rename-squad", room: &roomTarget{departRoom, "old", 1}, name: "new-name"}, nil)
		if err != nil || !outcome.Complete {
			t.Fatal(err, Encode(outcome.Document))
		}
	})
	t.Run("delete", func(t *testing.T) {
		_, core := newDeleteFixture(t)
		outcome, err := applyWorkspace(core, nil, &workspaceOperation{kind: "delete-squad", room: &roomTarget{departRoom, "product", 1}, members: []string{departWorker}}, nil)
		if err != nil || !outcome.Complete {
			t.Fatal(err, Encode(outcome.Document))
		}
	})
	t.Run("edit", func(t *testing.T) {
		app := sceneBoard(t, boardLooks()[0].look)
		app.workspace.Selected = ptr(squadTarget(sceneRoom))
		edit := &memberEdit{actor: app.view.meID, target: editTarget{squad: &roomTarget{sceneRoom, "product", 1}, selection: squadTarget(sceneRoom)}}
		if problem := edit.currentError(app); problem != "" {
			t.Fatal(problem)
		}
	})
}

func TestADeletionNamesWhoJoinedOrLeftSinceItsReview(t *testing.T) {
	const gone = "99999999-9999-4999-8999-999999999999"
	for _, c := range []struct {
		reviewed []string
		want     string
	}{
		{nil, "worker joined in the meantime. Review the squad again, then delete it."},
		{[]string{departWorker, gone}, "worker left in the meantime. Review the squad again, then delete it."},
	} {
		root, core := newDeleteFixture(t)
		_, err := applyWorkspace(core, nil, &workspaceOperation{kind: "delete-squad", room: &roomTarget{departRoom, "product", 4}, members: c.reviewed}, nil)
		if err == nil || err.Message != c.want {
			t.Fatalf("err = %v", err)
		}
		if calls, _ := os.ReadFile(filepath.Join(root, "calls")); strings.Contains(string(calls), "room leave") || strings.Contains(string(calls), "rooms.retire") {
			t.Fatalf("a refused deletion wrote:\n%s", calls)
		}
	}
}

func TestCreatingASquadThatExistsChangesNothing(t *testing.T) {
	core := fakeTMT(t, `case "$1 $2" in
"room show") printf '%s\n' '{"room":{"id":"r1","name":"squad-core","revision":1,"retired":false}}' ;;
*) exit 9 ;;
esac`)
	config, cerr := ReadConfig(t.TempDir() + "/missing")
	if cerr != nil {
		t.Fatal(cerr)
	}
	_, err := applyWorkspace(core, config, &workspaceOperation{kind: "create", name: "core"}, nil)
	if err == nil || err.Code != "SQUAD_ALREADY_EXISTS" {
		t.Fatalf("err = %v", err)
	}
}

func TestBoardChecksInterruptedMembershipWithoutReplay(t *testing.T) {
	const oldRoom = `{"id":"source","name":"squad-product","revision":4,"retired":false,"memberIds":[]}`
	const newRoom = `{"id":"room","name":"squad-renamed","revision":5,"retired":false,"memberIds":["` + departWorker + `"]}`
	for _, which := range []string{"add", "move", "incomplete", "duplicate", "replacement", "unavailable"} {
		t.Run(which, func(t *testing.T) {
			f := newMemberFixture(t)
			rooms := oldRoom + "," + newRoom
			want := "Now outside product · in renamed."
			switch which {
			case "add":
				f.put(t, "room", `{"room":{"id":"room","name":"squad-p","revision":4,"retired":false}}`)
				f.put(t, departWorker+"-metadata", `{"metadata":{}}`)
				f.put(t, "lost-reply", "")
				want = "Now in renamed."
			case "incomplete":
				rooms = strings.Replace(rooms, "memberIds", "unavailable", 1)
				want = "product (not confirmed) · in renamed"
			case "duplicate":
				rooms += "," + newRoom
				want = "outside product · p (not confirmed)"
			case "replacement":
				rooms = strings.Replace(rooms, `"id":"room"`, `"id":"other"`, 1)
				want = "outside product · p (not confirmed)"
			case "unavailable":
				rooms = "invalid"
				want = "Could not check squad membership."
			}
			f.put(t, "rooms", `{"rooms":[`+rooms+`]}`)
			app := sceneBoard(t, boardLooks()[0].look)
			op := &workspaceOperation{kind: "add", room: &roomTarget{"room", "p", 4}, member: ptr(departWorker)}
			if which == "add" {
				app.form = &workspaceDraft{kind: kindAdd, stage: stageReview, operation: &workspaceChange{membership: op}}
				app.form.controls[buttonApply] = &tui.Rect{Width: 1, Height: 1}
				app.workspaceConfirm()
			} else {
				op.kind, op.source, op.moveMember = "assign", &roomTarget{"source", "product", 3}, true
				app.moving = &boardMoving{member: departWorker, name: "worker"}
				app.commitMembership(app.moving, op)
			}
			runJobs(t, app, f.core)
			calls := f.calls()
			if app.notice == nil || !strings.Contains(app.notice.text, want) || !app.refreshWanted || strings.Count(calls, "room list") != 1 || strings.Contains(calls, "room leave") {
				t.Fatalf("want %q, got %+v\n%s", want, app.notice, calls)
			}
			if which == "add" {
				if app.form.stage != stageResult || !strings.Contains(app.form.result, want) || !strings.Contains(app.form.result, "Unknown or not applied") || strings.Count(calls, "room join") != 1 {
					t.Fatal(app.form.result, calls)
				}
			} else if app.moving != nil || strings.Contains(calls, "room join") {
				t.Fatal("move replayed", calls)
			}
		})
	}
}

func TestWorkspaceAlreadyInSquad(t *testing.T) {
	t.Run("left before same-room move", func(t *testing.T) {
		f := newMemberFixture(t, rosterMember("other", Obj()))
		f.put(t, "room", `{"room":{"id":"room","name":"squad-p","revision":9,"retired":false}}`)
		config, _ := LoadConfig(f.core)
		room := &roomTarget{"room", "p", 3}
		out, err := applyWorkspace(f.core, config, &workspaceOperation{kind: "assign", room: room, source: room, moveMember: true, member: ptr("sol")}, nil)
		if err == nil || err.Code != "SQUAD_NOT_MEMBER" || out.Complete || strings.Contains(f.calls(), "room join") || strings.Contains(f.calls(), "room leave") {
			t.Fatal(err, f.calls())
		}
	})
	for _, kind := range []string{"add", "assign", "move"} {
		t.Run(kind, func(t *testing.T) {
			f := newMemberFixture(t, rosterMember("sol", Obj()))
			f.put(t, "room", `{"room":{"id":"room","name":"squad-p","revision":9,"retired":false}}`)
			config, _ := LoadConfig(f.core)
			room := &roomTarget{"room", "p", 3}
			op := &workspaceOperation{kind: kind, room: room, member: ptr("sol")}
			if kind == "move" {
				op.kind, op.source, op.moveMember = "assign", room, true
			}
			out, err := applyWorkspace(f.core, config, op, nil)
			if err != nil || !out.Complete || Path(out.Document, "alreadyMember") != "sol" || Path(out.Document, "squad") != "p" {
				t.Fatalf("outcome %s, error %v", Encode(out.Document), err)
			}
			if got := (&boardApp{}).appliedText(out.Document); got != "sol is already in p." {
				t.Fatal(got)
			}
			for _, write := range []string{"room join", "room leave", "identity meta set", "identity meta rm"} {
				if strings.Contains(f.calls(), write) {
					t.Fatal(f.calls())
				}
			}
		})
	}
}

func TestChangedLeadReviewReturnsToCancel(t *testing.T) {
	f := newLeadFixture(t)
	squad := &Squad{Name: "a", RoomID: "a"}
	member := leadTwo
	first, err := setReviewedLead(f.core, squad, &member, nil)
	if err != nil || !first.Complete {
		t.Fatal(err, Encode(first.Document))
	}
	old, err := leadsPreviewFrom(first.Document.Get("coreLeads"))
	if err != nil {
		t.Fatal(err)
	}
	f.leads(`{"identityId":"` + leadOne + `","name":"one","retired":false}`)
	next, err := setReviewedLead(f.core, squad, &member, old)
	op := &workspaceOperation{kind: "lead", member: &member, room: &roomTarget{"a", "a", 1}}
	draft := &workspaceDraft{kind: kindLead, stage: stagePending, operation: &workspaceChange{membership: op, leads: old}}
	app := &boardApp{form: draft}
	app.finishedWorkspace(next.Document, next.Complete, err)
	if draft.stage != stageReview || draft.review.Focus != reviewCancel(false) || draft.operation.membership != op || draft.operation.leads == old || strings.Contains(draft.reviewText(), "external") || !strings.Contains(draft.reviewText(), "two") {
		t.Fatalf("review %q, stage %v, result %s", draft.reviewText(), draft.stage, draft.result)
	}
	f.untouched(t)
}

func TestIncompleteSquadRereadsBeforeDeleteReview(t *testing.T) {
	for _, which := range []string{"partial", "missing member", "moved", "unavailable", "missing row", "missing name", "known name", "inventory name", "bad metadata", "cancel", "changed target"} {
		t.Run(which, func(t *testing.T) {
			root, core := newDeleteFixture(t)
			good := core
			roster := func(members []any) {
				t.Helper()
				doc := Obj("room", Obj("id", departRoom, "name", "squad-product", "revision", Num(4), "retired", false, "memberIds", []any{departWorker}), "members", members)
				if err := os.WriteFile(filepath.Join(root, "full"), []byte(Encode(doc)), 0600); err != nil {
					t.Fatal(err)
				}
			}
			restore := func() {
				roster([]any{Obj("id", departWorker, "name", "worker", "lifetime", "saved", "metadata", Obj())})
			}
			restore()
			a := sceneBoard(t, boardLooks()[0].look)
			s := a.snapshot()
			s.Roster.Squads = []OpsSquad{{RoomID: departRoom, Name: "product", Observation: ObservationPartial}}
			if which == "missing member" {
				s.Roster.Squads[0].Observation = ObservationComplete
				s.Roster.Squads[0].Members = []string{"absent"}
				s.Rows[squadTarget(departRoom)] = Obj("name", "product", "revision", Num(3))
			}
			a.workspace.Selected = ptr(squadTarget(departRoom))
			a.deleteSquadBegin()
			if a.form != nil || len(a.jobs) != 1 {
				t.Fatal("expected one read before review")
			}
			if which == "moved" {
				a.workspace.Selected = ptr(poolTarget())
			}
			problem := ""
			switch which {
			case "unavailable", "cancel", "changed target":
				problem = "tmux did not answer"
				core = fakeTMT(t, `echo '{"error":{"code":"UNAVAILABLE","message":"tmux did not answer."}}'; exit 1`)
			case "missing row":
				roster([]any{})
				problem = departWorker
			case "known name":
				roster([]any{})
				s.Roster.Members[departWorker] = &OpsMember{ID: departWorker, Name: "known-worker"}
				problem = "could not read member known-worker"
			case "inventory name":
				roster([]any{Obj("id", departWorker, "lifetime", "saved", "metadata", Obj())})
				a.references.agents = map[string]inventoryAgent{departWorker: {name: "listed-worker"}}
				problem = "could not read member listed-worker"
			case "missing name":
				roster([]any{Obj("id", departWorker, "lifetime", "saved", "metadata", Obj())})
				problem = departWorker
			case "bad metadata":
				roster([]any{Obj("id", departWorker, "name", "worker", "lifetime", "saved", "metadata", Obj("squad.product.role", Num(7)))})
				problem = "could not read member worker"
			}
			runJobs(t, a, core)
			if problem != "" {
				text := screenOf(a, 150, 43)
				if a.form != nil || a.confirm == nil || !strings.Contains(text, problem) || !strings.Contains(text, "Retry") || strings.Contains(text, "⏎ tries again") || strings.Contains(text, "UNAVAILABLE") {
					t.Fatal(text)
				}
				restore()
				if which == "changed target" {
					a.workspace.Selected = ptr(poolTarget())
				}
				if which == "cancel" {
					pressKey(a, tui.KeyEsc, 0)
				} else {
					pressKey(a, tui.KeyEnter, 0)
				}
				if which == "cancel" || which == "changed target" {
					if a.form != nil || a.confirm != nil || len(a.jobs) != 0 {
						t.Fatal("stale or canceled retry")
					}
				} else {
					if len(a.jobs) != 1 || a.form != nil {
						t.Fatal("retry should read once")
					}
					runJobs(t, a, good)
				}
			}
			if which == "moved" || which == "cancel" || which == "changed target" {
				if a.form != nil || a.confirm != nil {
					t.Fatal("opened stale review")
				}
			} else if a.form == nil || a.form.stage != stageReview || a.form.review.Focus != reviewCancel(false) || len(a.form.close.squad.members) != 1 || a.form.close.squad.members[0] != [2]string{departWorker, "worker"} {
				t.Fatal("wrong roster or focus", a.form)
			}
			calls, _ := os.ReadFile(filepath.Join(root, "calls"))
			if strings.Contains(string(calls), "room leave") || strings.Contains(string(calls), "rooms.retire") {
				t.Fatal(string(calls))
			}
		})
	}
}
