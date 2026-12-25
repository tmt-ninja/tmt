package ops

import (
	"strings"
	"testing"
)

const (
	besideMember = "11111111-1111-4111-8111-111111111111"
	besideOwner  = "22222222-2222-4222-8222-222222222222"
)

func besideRoom(id, name string, members ...string) *Object {
	list := make([]any, len(members))
	for i, member := range members {
		list[i] = member
	}
	return Obj("id", id, "name", "squad-"+name, "revision", Num(1), "retired", false, "memberIds", list)
}

// besideFixture has a marked member; the mark goes with the first claim.
func besideFixture(t *testing.T, rooms ...*Object) *memberFixture {
	t.Helper()
	f := newMemberFixture(t)
	list := make([]any, len(rooms))
	for i, room := range rooms {
		list[i] = room
	}
	f.put(t, "rooms", Encode(Obj("rooms", list)))
	f.put(t, "room", Encode(Obj("room", rooms[0])))
	f.put(t, besideMember+"-metadata", Encode(Obj("metadata", Obj(startedBesideKey, `{"ownerId":"`+besideOwner+`","atMs":5}`))))
	f.core = fakeTMT(t, `if [ "$1" = api ]; then
  request=$(cat)
  case "$request" in
  *'"identity.meta.apply"'*)
    case "$request" in *'"value":"{\"ownerId\":\"`+besideOwner+`\",\"atMs\":5}"'*) ;; *) exit 3 ;; esac
    if [ -e "`+f.root+`/claimed" ]; then
      printf '%s\n' '{"error":{"code":"METADATA_CONFLICT","message":"no"}}'; exit 5
    fi
    : > "`+f.root+`/claimed"; printf '%s\n' '{"changed":true}'; exit 0 ;;
  esac
  printf '%s\n' "$request" | "`+f.core.executable+`" "$@"
  exit $?
fi
exec "`+f.core.executable+`" "$@"`)
	return f
}

func TestAMemberStartedBesideAnotherJoinsItsSquadOnce(t *testing.T) {
	f := besideFixture(t, besideRoom("room", "qa", besideOwner))
	if said := settleStartedBeside(f.core, besideMember); said != besideMember+" is now in qa" {
		t.Fatalf("%q\n%s", said, f.calls())
	}
	// The second board reads the same mark and is too late.
	if said := settleStartedBeside(f.core, besideMember); said != "" || strings.Count(f.calls(), "room join") != 1 {
		t.Fatalf("%q\n%s", said, f.calls())
	}
}

func TestAStartedMemberStaysWhereItIsUnlessOneSquadIsMeant(t *testing.T) {
	for name, c := range map[string]struct {
		rooms []*Object
		said  string
	}{
		"in a squad":      {[]*Object{besideRoom("room", "qa", besideOwner), besideRoom("other", "ops", besideMember)}, ""},
		"owner in none":   {[]*Object{besideRoom("room", "qa")}, ""},
		"owner in two":    {[]*Object{besideRoom("room", "qa", besideOwner), besideRoom("other", "ops", besideOwner)}, " is in no squad: " + besideOwner + " is in 2. Choose one: tmt ops squad add " + besideMember + " --squad <name>"},
		"already in both": {[]*Object{besideRoom("room", "qa", besideOwner, besideMember)}, ""},
	} {
		f := besideFixture(t, c.rooms...)
		said := settleStartedBeside(f.core, besideMember)
		if (said == "") != (c.said == "") || !strings.Contains(said, c.said) || strings.Contains(f.calls(), "room join") {
			t.Fatalf("%s: %q\n%s", name, said, f.calls())
		}
	}
}

// Each view is looked at once, and a member without a mark is never asked about.
func TestTheBoardOffersAStartedMemberOncePerView(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	app.offerStartedBeside()
	before := len(app.jobs)
	for id := range app.snapshot().Roster.Members {
		app.snapshot().Rows[memberTarget(nil, id)] = Obj("id", id, "startedBeside", Obj("ownerId", besideOwner, "atMs", Num(5)))
		break
	}
	app.offerStartedBeside()
	if len(app.jobs) != before {
		t.Fatal("the same view was looked at twice")
	}
	next := *app.view
	app.view = &next
	app.offerStartedBeside()
	app.offerStartedBeside()
	if len(app.jobs) != before+1 {
		t.Fatalf("%d jobs, want one more than %d", len(app.jobs), before)
	}
}
