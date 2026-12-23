package ops

import (
	"sort"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/squadrole"
)

// Squads are Core rooms named squad-<name> (squad.rs).

const squadKeyLimit = 64
const leadMarker = squadrole.LeadMarker

// Squad is one squad and its room.
type Squad struct {
	Name, RoomID string
}

// Member is one roster member with its squad fields and observations.
type Member struct {
	LeadMarker *bool
	ID         string
	Name       string
	Lifetime   string
	Presence   string
	Pane       any
	Activity   any
	Fields     map[string]string
	Meta       map[string]string
	Seen       any
	Numbers    map[string]float64
	Colors     map[string]string
	Failed     map[string]bool
}

// Value implements Row for filters.
func (m *Member) Value(field string) (string, bool) {
	switch field {
	case "name":
		return m.Name, true
	case "presence":
		return m.Presence, true
	case "lifetime":
		return m.Lifetime, true
	case "activity":
		return Str(Path(m.Activity, "activity"))
	}
	value, ok := m.Fields[field]
	return value, ok
}

func leadFromFields(fields map[string]string, marker *bool) bool {
	return squadrole.IsLead(marker, fields["role"])
}

// IsLead reports the lead marker, or the older role = lead field.
func (m *Member) IsLead() bool { return leadFromFields(m.Fields, m.LeadMarker) }

func sortedKeys[V any](items map[string]V) []string {
	keys := make([]string, 0, len(items))
	for key := range items {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func roomName(name string) string { return "squad-" + name }

func squadNameInvalid(name string) *SquadError {
	return newError("SQUAD_NAME_INVALID", "Squad name '"+name+"' must match [a-z][a-z0-9-]{0,23}.")
}

func squadNotFound(name *string) *SquadError {
	if name != nil {
		return hintedError("SQUAD_NOT_FOUND", "Squad '"+*name+"' does not exist", "; run: ", "tmt ops squad init "+*name)
	}
	return hintedError("SQUAD_NOT_FOUND", "No squad exists yet", "; run: ", "tmt ops squad init <name>")
}

func coreText(value any, key string) (string, *SquadError) {
	if text, ok := Str(Path(value, key)); ok {
		return text, nil
	}
	return "", unavailable("tmt returned no " + key + ".")
}

func validField(field string) bool {
	return field != "" && field[0] >= 'a' && field[0] <= 'z' && validSortField(field)
}

// Prefix is the squad's metadata key prefix.
func (s *Squad) Prefix() string { return "squad." + s.Name + "." }

// Key is a field's metadata key.
func (s *Squad) Key(field string) (string, *SquadError) {
	key := s.Prefix() + field
	if !validField(field) || len(key) > squadKeyLimit {
		return "", newError("SQUAD_FIELD_INVALID", "Field '"+field+"' must match [a-z][a-z0-9_-]* and fit a "+strconv.Itoa(squadKeyLimit)+"-byte key.")
	}
	return key, nil
}

// ResolveSquad names one squad, or the only one.
func ResolveSquad(core *Core, explicit *string) (*Squad, *SquadError) {
	if explicit != nil {
		if !validSquadName(*explicit) {
			return nil, squadNameInvalid(*explicit)
		}
		shown, err := core.JSON("room", "show", roomName(*explicit))
		return namedRoom(*explicit, shown, err)
	}
	squads, err := ListSquads(core)
	if err != nil {
		return nil, err
	}
	switch len(squads) {
	case 1:
		return &squads[0], nil
	case 0:
		return nil, squadNotFound(nil)
	}
	names := make([]string, len(squads))
	for i, squad := range squads {
		names[i] = squad.Name
	}
	return nil, newError("SQUAD_AMBIGUOUS", "Several squads exist ("+strings.Join(names, ", ")+"); choose one with --squad.")
}

func namedRoom(name string, shown any, err *SquadError) (*Squad, *SquadError) {
	switch {
	case err == nil:
		id, err := coreText(Path(shown, "room"), "id")
		if err != nil {
			return nil, err
		}
		return &Squad{Name: name, RoomID: id}, nil
	case err.Code == "ROOM_NOT_FOUND":
		return nil, squadNotFound(&name)
	case err.Code == "ROOM_AMBIGUOUS":
		return nil, newError("SQUAD_AMBIGUOUS", "More than one room is named "+roomName(name)+"; rename one with tmt room.")
	}
	return nil, err
}

// ListSquads lists squad rooms in Core's order (board.rooms: the
// `room list` document, read on the API session without a process).
func ListSquads(core *Core) ([]Squad, *SquadError) {
	listed, err := core.API("board.rooms", Obj())
	if err != nil {
		return nil, err
	}
	rooms, _ := Arr(Path(listed, "rooms"))
	var squads []Squad
	for _, room := range rooms {
		full, ok := Str(Path(room, "name"))
		name, prefixed := strings.CutPrefix(full, "squad-")
		if !ok || !prefixed || !validSquadName(name) {
			continue
		}
		id, err := coreText(room, "id")
		if err != nil {
			return nil, err
		}
		squads = append(squads, Squad{Name: name, RoomID: id})
	}
	return squads, nil
}

// Members reads the roster and joins Core's presence.
func (s *Squad) Members(core *Core, metadata bool) ([]*Member, *SquadError) {
	listed, err := core.JSON("ls", "--room", s.RoomID)
	if err != nil {
		return nil, err
	}
	return s.membersFrom(core, listed, metadata)
}

// membersFrom reads the roster and joins the presence in a Core listing.
func (s *Squad) membersFrom(core *Core, listed any, metadata bool) ([]*Member, *SquadError) {
	members, _, err := s.RosterSnapshot(core, metadata)
	if err != nil {
		if err.Code == "API_UNAVAILABLE" {
			err.Message = "rooms.roster for squad " + s.Name + ": " + err.Message
		}
		return nil, err
	}
	joinPresence(members, listed)
	return members, nil
}

// RosterSnapshot reads rooms.roster: the room and its members.
func (s *Squad) RosterSnapshot(core *Core, metadata bool) ([]*Member, any, *SquadError) {
	return s.rosterSnapshot(core, s.RoomID, metadata)
}

// A name lookup resolves the room and its roster in one Core read.
func (s *Squad) rosterSnapshot(core *Core, room string, metadata bool) ([]*Member, any, *SquadError) {
	prefix := s.Prefix()
	input := Obj("room", room, "metadataPrefix", prefix)
	if metadata {
		input = Obj("room", room)
	}
	roster, err := core.API("rooms.roster", input)
	if err != nil {
		return nil, nil, err
	}
	listed, ok := Arr(Path(roster, "members"))
	if !ok {
		return nil, nil, unavailable("rooms.roster returned no members.")
	}
	members := make([]*Member, 0, len(listed))
	for _, entry := range listed {
		fields, meta := map[string]string{}, map[string]string{}
		if metadata, ok := Path(entry, "metadata").(*Object); ok {
			for _, key := range metadata.Keys() {
				value, ok := Str(metadata.Get(key))
				if !ok {
					continue
				}
				if field, ok := strings.CutPrefix(key, prefix); ok {
					fields[field] = value
				} else {
					meta[key] = value
				}
			}
		}
		member := &Member{Presence: "unknown", Activity: Path(entry, "status"), Fields: fields, Meta: meta,
			Numbers: map[string]float64{}, Colors: map[string]string{}, Failed: map[string]bool{}}
		if marker, ok := fields[leadMarker]; ok {
			lead := marker == "true"
			member.LeadMarker = &lead
			delete(fields, leadMarker)
		}
		// Retired row notes stay in Core metadata until cleared; rows never see them.
		delete(fields, "note")
		var err *SquadError
		if member.ID, err = coreText(entry, "id"); err != nil {
			return nil, nil, err
		}
		if member.Name, err = coreText(entry, "name"); err != nil {
			return nil, nil, err
		}
		if member.Lifetime, err = coreText(entry, "lifetime"); err != nil {
			return nil, nil, err
		}
		members = append(members, member)
	}
	return members, Path(roster, "room"), nil
}

func joinPresence(members []*Member, listed any) {
	presence := map[string]any{}
	identities, _ := Arr(Path(listed, "identities"))
	for _, row := range identities {
		if id, ok := Str(Path(row, "id")); ok {
			presence[id] = row // a later duplicate wins, as a HashMap collect does
		}
	}
	for _, member := range members {
		seen, ok := presence[member.ID]
		if !ok {
			continue
		}
		member.Seen = seen
		if state, ok := Str(Path(seen, "presence")); ok {
			member.Presence = state
		}
		if pane, ok := observedPane(seen); ok {
			member.Pane = pane
		}
	}
}

func optionalGet(value any, key string) any {
	if object, ok := value.(*Object); ok && object.Has(key) {
		return object.Get(key)
	}
	return nil
}

func observedPane(seen any) (*Object, bool) {
	if _, ok := Str(Path(seen, "pane")); !ok {
		return nil, false
	}
	pane := Obj("id", Path(seen, "pane"), "target", optionalGet(seen, "target"), "cwd", optionalGet(seen, "cwd"))
	if object, ok := seen.(*Object); ok && object.Has("location") {
		pane.Set("location", object.Get("location"))
	}
	return pane, true
}
