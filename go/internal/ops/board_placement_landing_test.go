package ops

import (
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func TestChangedRosterKeepsLiftWithoutWriting(t *testing.T) {
	a := linkedScene(t, boardLooks()[0].look)
	drawSized(a, 144, 36)
	if !a.beginMove() {
		t.Fatal("lift")
	}
	m := a.moving
	old := placementEntry{member: "left"}
	m.order.source = append(slices.Clone(m.order.source), old)
	m.order.initial = m.order.source
	m.order.draft = append(MemberOrder{old}, m.order.draft...)
	a.movingKey(plainKey(tui.KeyCode{Kind: tui.KeyEnter}))
	if a.moving != m || m.member != sceneMember || m.order.draft.index("left") >= 0 || m.order.draft.index(sceneMember) < 0 || len(a.jobs) != 0 {
		t.Fatalf("lost or committed lift %+v", a.moving)
	}
	m.target = ptr("deleted")
	a.applyMove()
	if a.moving != m || !sameRoom(m.target, m.source) || a.confirm != nil || len(a.jobs) != 0 {
		t.Fatal("drop redirected")
	}
}

func TestMoveReviewsChangedLinksBeforeWriting(t *testing.T) {
	for _, which := range []string{"renamed", "joined", "left", "source gone", "replaced lift"} {
		t.Run(which, func(t *testing.T) {
			a := linkedScene(t, boardLooks()[0].look)
			drawSized(a, 144, 36)
			a.beginMembershipMove()
			m := a.moving
			if m == nil {
				t.Fatal("could not lift member")
			}
			target := orchRosterID(4)
			m.target = &target
			a.applyMove()
			drawSized(a, 144, 36)
			if a.confirm == nil || a.confirm.chooseAlternative == nil {
				t.Fatal("missing move review")
			}
			want := "renamed"
			switch which {
			case "renamed":
				a.snapshot().Rows[squadTarget(target)].Set("name", want)
				a.rosterSquad(target).Name = want
			case "joined":
				a.rosterSquad(target).Members = []string{sceneMember}
				want = "Leave product"
			case "left":
				a.rosterSquad(orchRosterID(3)).Members = nil
				want = "Also join"
			case "source gone":
				a.rosterSquad(sceneRoom).Members = nil
			case "replaced lift":
				replacement := *m
				a.moving = &replacement
			}
			pressKey(a, tui.KeyEnter, 0)
			if len(a.jobs) != 0 || m.applying {
				t.Fatal("old review authorized a write")
			}
			if which == "source gone" || which == "replaced lift" {
				if a.confirm != nil || a.moving == m || (which == "replaced lift" && a.moving == nil) {
					t.Fatal("stale lift kept or replacement discarded")
				}
				return
			}
			screen := screenOf(a, 144, 36)
			if a.moving != m || a.confirm == nil || !strings.Contains(screen, "Squads changed") || !strings.Contains(screen, want) {
				t.Fatal(screen)
			}
			if which == "left" && strings.Contains(strings.Join(a.confirm.lines, " "), "research") {
				t.Fatal("old squad still listed")
			}
			if which == "joined" && a.confirm.chooseAlternative != nil {
				t.Fatal("offered to join again")
			}
			pressKey(a, tui.KeyEnter, 0)
			if a.confirm != nil || a.moving != m || len(a.jobs) != 0 {
				t.Fatal("Enter did not cancel and keep the lift")
			}
		})
	}
}

func orderOf(pairs ...string) MemberOrder {
	var order MemberOrder
	for i := 0; i < len(pairs); i += 2 {
		entry := placementEntry{member: pairs[i]}
		if pairs[i+1] != "" {
			parent := pairs[i+1]
			entry.parent = &parent
		}
		order = append(order, entry)
	}
	return order
}

func membersOf(order MemberOrder) []string {
	var out []string
	for _, entry := range order {
		parent := ""
		if entry.parent != nil {
			parent = *entry.parent
		}
		out = append(out, entry.member+"<"+parent)
	}
	return out
}

func TestRemovingAParentPromotesItsChildrenInItsPlace(t *testing.T) {
	order := orderOf("a", "", "b", "", "c", "b", "d", "")
	order.remove("b")
	got := membersOf(order)
	want := []string{"a<", "c<", "d<"}
	if len(got) != len(want) {
		t.Fatalf("%v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%v", got)
		}
	}
	if !order.sameMembers([]string{"d", "a", "c"}) || order.sameMembers([]string{"a", "c"}) {
		t.Fatal("sameMembers compares the member set")
	}
}

// #8732: a restored workspace shows its members one at a time, so a complete
// read that misses some of them must not change the saved nesting.
func TestAReadThatMissesMembersKeepsTheSavedNesting(t *testing.T) {
	app := nestingCase(t, "agents-nesting-lifted", Look{})
	app.moving = nil
	const lead, gone = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	saved := orderOf(lead, "", gone, lead, sceneMember, gone)
	app.workspace.Placements = Placements{sceneRoom: saved}
	app.TakeJobs()
	squad := app.rosterSquad(sceneRoom)
	squad.Members = []string{lead, sceneMember}
	app.saveLanding()
	if jobs := app.TakeJobs(); len(jobs) != 0 {
		t.Fatalf("a landed read queued %d saves", len(jobs))
	}
	if got := membersOf(app.workspace.Placements[sceneRoom]); !slices.Equal(got, membersOf(saved)) {
		t.Fatalf("saved nesting = %v", got)
	}
	// While the middle one is away its child shows under the lead.
	if got := saved.walk(squad.Members); len(got) != 2 || got[1] != (placedMember{sceneMember, 1}) {
		t.Fatalf("shown = %v", got)
	}
}

func TestReorderingKeepsThePlacesItCouldNotShow(t *testing.T) {
	saved := orderOf("lead", "", "away", "lead", "child", "away", "last", "")
	draft := saved.admitted([]string{"lead", "child", "last"})
	if got := membersOf(draft); !slices.Equal(got, []string{"lead<", "child<lead", "last<"}) {
		t.Fatalf("draft = %v", got)
	}
	draft.shift("last", shiftEarlier)
	if got := membersOf(saved.keeping(draft)); !slices.Equal(got, []string{"last<", "child<away", "lead<", "away<lead"}) {
		t.Fatalf("reordered = %v", got)
	}
	// A child the person moved out stays out.
	draft = saved.admitted([]string{"lead", "child", "last"})
	draft.shift("child", shiftOutdent)
	if got := saved.keeping(draft); got.parent("child") != nil || *got.parent("away") != "lead" {
		t.Fatalf("outdented = %v", membersOf(got))
	}
	// The lead nested below the unseen member's child: the unseen one follows it.
	draft = orderOf("child", "", "lead", "child", "last", "")
	if got := saved.keeping(draft); got.parent("child") != nil || *got.parent("lead") != "child" || *got.parent("away") != "lead" {
		t.Fatalf("nested = %v", membersOf(got))
	}
}

func TestLeavingDeletesOnlyThatSavedPlace(t *testing.T) {
	room := sceneRoom
	placements := Placements{room: orderOf("a", "", "b", "a", "c", "b"), "": orderOf("d", "")}
	next := placements.leaving(&room, "b")
	if got := membersOf(next[room]); !slices.Equal(got, []string{"a<", "c<a"}) || len(placements[room]) != 3 || len(next[""]) != 1 {
		t.Fatalf("%v (held %v)", next, placements)
	}
	if next := placements.leaving(nil, "d"); len(next) != 1 {
		t.Fatalf("an empty group stays: %v", next)
	}
}
