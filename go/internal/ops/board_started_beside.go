package ops

import (
	"slices"
	"strconv"
	"strings"
)

// A member that somebody started in another member's extra terminal joins the
// squad of that member (#9082). Core marks the start; the board that takes the
// mark away decides, so a start counts once: two boards never join it twice,
// and a member that a person takes out later is not put back.

// startedBesideKey is Core's metadata key of the mark.
const startedBesideKey = "member.started-beside"

// offerStartedBeside looks at each view once. A mark that could not be read
// comes again with the next view.
func (a *boardApp) offerStartedBeside() {
	snapshot := a.snapshot()
	if snapshot == nil || a.besideSeen == a.view {
		return
	}
	a.besideSeen = a.view
	for id := range snapshot.Roster.Members {
		row := snapshot.Rows[memberTarget(nil, id)]
		if row == nil || Path(row, "startedBeside") == nil {
			continue
		}
		a.submit("", func(core *Core) func(*boardApp) {
			text := settleStartedBeside(core, id)
			return func(a *boardApp) {
				if text != "" {
					a.say(text)
				}
			}
		})
	}
}

// settleStartedBeside decides once about the member's last start, and says what
// it did. It is quiet when nothing changed that a person expects to change.
func settleStartedBeside(core *Core, id string) string {
	listed, err := core.JSON("identity", "meta", "list", "--identity", id)
	if err != nil {
		return ""
	}
	mark, ok := Str(Path(listed, "metadata", startedBesideKey))
	if !ok {
		return "" // Another board was first.
	}
	owner := ""
	if document, err := Decode([]byte(mark)); err == nil {
		owner, _ = Str(Path(document, "ownerId"))
	}
	rooms, err := core.API("board.rooms", Obj())
	if err != nil {
		return ""
	}
	joined, beside, whole := squadsBeside(rooms, id, owner)
	if !whole {
		return ""
	}
	_, err = core.API("identity.meta.apply", Obj("identityId", id, "changes", []any{
		Obj("key", startedBesideKey, "expect", Obj("value", mark), "then", "remove")}))
	if err != nil || joined || len(beside) == 0 {
		return ""
	}
	member, _, err := coreIdentity(core, id)
	if err != nil {
		return ""
	}
	name := singleLine(member.name)
	if len(beside) > 1 {
		besideName := "the member beside it"
		if known, _, err := coreIdentity(core, owner); err == nil {
			besideName = singleLine(known.name)
		}
		return name + " is in no squad: " + besideName + " is in " + strconv.Itoa(len(beside)) +
			". Choose one: tmt ops squad add " + ShellWord(name) + " --squad <name>"
	}
	squad := beside[0]
	outcome, err := joinStartedBeside(core, &squad, id)
	if err == nil && !outcome.Complete {
		err = newError("SQUAD_CORE_INVALID", "")
		err.Message, _ = Str(Path(outcome.Document, "error", "message"))
	}
	if err != nil {
		return name + " did not join " + squad.Name + ": " + strings.TrimSuffix(err.Message, ".") +
			". Add it: tmt ops squad add " + ShellWord(name) + " --squad " + squad.Name
	}
	return name + " is now in " + squad.Name
}

func joinStartedBeside(core *Core, squad *Squad, id string) (Outcome, *SquadError) {
	config, err := LoadConfig(core)
	if err != nil {
		return Outcome{}, err
	}
	layout, err := config.Layout(squad.Name)
	if err != nil {
		return Outcome{}, err
	}
	return joinWorkspace(core, squad, id, layout, false)
}

// squadsBeside: whether the member is in a squad, and the squads of the owner.
// whole is false when a squad's members could not be read.
func squadsBeside(listed any, member, owner string) (joined bool, beside []Squad, whole bool) {
	rooms, ok := Arr(Path(listed, "rooms"))
	if !ok {
		return false, nil, false
	}
	for _, room := range rooms {
		full, _ := Str(Path(room, "name"))
		name, squad := strings.CutPrefix(full, roomName(""))
		if !squad || !validSquadName(name) {
			continue
		}
		id, _ := Str(Path(room, "id"))
		found := Squad{Name: name, RoomID: id}
		if !roomAdmitted(found, room) {
			return false, nil, false
		}
		ids, _ := Arr(Path(room, "memberIds"))
		joined = joined || slices.Contains(ids, any(member))
		if slices.Contains(ids, any(owner)) {
			beside = append(beside, found)
		}
	}
	return joined, beside, true
}
