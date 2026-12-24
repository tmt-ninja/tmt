package ops

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// squad rename (membership/rename.rs): a journaled room rename, metadata
// exchange and ops.toml move, resumable with --repair.

const renameJournalLimit = 16 * 1024 * 1024

// RenameRequest is one rename or its repair.
type RenameRequest struct {
	RoomID, Old, New string
	Repair           bool
	// ExpectedRevision is the room revision the operator reviewed, if any.
	ExpectedRevision *uint64
}

func renameIO(text string) *SquadError {
	return newError("SQUAD_RENAME_STORE_IO", "Rename journal: "+text)
}

func renameInvalid(message string) *SquadError { return newError("SQUAD_RENAME_INVALID", message) }

func readJournal(path string) (*Object, *SquadError) {
	file, err := sys.OpenReadOnlyNoFollow(path)
	if err != nil {
		return nil, renameIO(rustIOError(err))
	}
	defer file.Close()
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, renameIO("Not a regular journal.")
	}
	data, err := io.ReadAll(io.LimitReader(file, renameJournalLimit+1))
	if err != nil {
		return nil, renameIO(rustIOError(err))
	}
	if len(data) > renameJournalLimit {
		return nil, renameIO("Journal exceeds 16 MiB.")
	}
	value, err := Decode(data)
	if err != nil {
		return nil, renameIO(err.Error())
	}
	journal, ok := value.(*Object)
	if !ok {
		return nil, renameIO("invalid type: expected a journal object")
	}
	return journal, nil
}

func publishJournal(path string, journal *Object) *SquadError {
	data := []byte(Encode(journal))
	if len(data) > renameJournalLimit {
		return renameIO("Journal exceeds 16 MiB.")
	}
	temporary := path[:len(path)-len(filepath.Ext(path))] + ".tmp"
	// The per-room lock makes a retained temporary an interrupted writer's.
	if err := os.Remove(temporary); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return renameIO(rustIOError(err))
	}
	err := func() error {
		file, err := os.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		defer file.Close()
		if _, err := file.Write(data); err != nil {
			return err
		}
		if err := file.Sync(); err != nil {
			return err
		}
		if err := os.Rename(temporary, path); err != nil {
			return err
		}
		dir, err := os.Open(filepath.Dir(path))
		if err != nil {
			return err
		}
		defer dir.Close()
		return dir.Sync()
	}()
	if err != nil {
		os.Remove(temporary)
		return renameIO(rustIOError(err))
	}
	return nil
}

// journalPath takes the room's rename lock and names its journal.
func journalPath(core *Core, id string) (string, *os.File, *SquadError) {
	if !uuidLike(id) {
		return "", nil, renameInvalid("Rename requires a canonical room UUID.")
	}
	shown, err := core.API("storage.root", Obj())
	if err != nil {
		return "", nil, err
	}
	root, ok := Str(Path(shown, "dataRoot"))
	if !ok || !filepath.IsAbs(root) {
		return "", nil, newError("SQUAD_CORE_INVALID", "storage.root returned no absolute dataRoot.")
	}
	directory := filepath.Join(root, "ops", "renames")
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return "", nil, renameIO(rustIOError(err))
	}
	parent, oerr := os.Open(directory)
	if oerr != nil {
		return "", nil, renameIO(rustIOError(oerr))
	}
	defer parent.Close()
	lock, oerr := sys.OpenEntryNoFollow(parent, id+".lock", os.O_RDWR|os.O_CREATE, 0o600)
	if oerr != nil {
		return "", nil, renameIO(rustIOError(oerr))
	}
	if info, err := lock.Stat(); err != nil || !info.Mode().IsRegular() {
		lock.Close()
		return "", nil, renameIO("Not a regular rename lock.")
	}
	acquired, lerr := sys.TryLockExclusive(lock)
	if lerr != nil || !acquired {
		lock.Close()
		message := "EAGAIN: Resource temporarily unavailable"
		if lerr != nil {
			message = rustIOError(lerr)
		}
		return "", nil, newError("SQUAD_RENAME_BUSY", message)
	}
	return filepath.Join(directory, id+".json"), lock, nil
}

func memberIDsValid(value any) bool {
	ids, ok := Arr(value)
	if !ok {
		return false
	}
	for _, id := range ids {
		if text, ok := id.(string); !ok || !uuidLike(text) {
			return false
		}
	}
	return true
}

func activeRoom(core *Core, id string) (*Object, *SquadError) {
	shown, err := core.JSON("room", "show", id)
	if err != nil {
		return nil, err
	}
	room, _ := Path(shown, "room").(*Object)
	roomID, _ := Str(Path(room, "id"))
	retired, isBool := Path(room, "retired").(bool)
	_, named := Str(Path(room, "name"))
	revision, revisionOK := U64(Path(room, "revision"))
	if room == nil || roomID != id || !isBool || retired || !named || !revisionOK || revision == 0 || !memberIDsValid(room.Get("memberIds")) {
		return nil, renameInvalid("Core returned an incomplete active room snapshot.")
	}
	return room, nil
}

func repairCommand(request RenameRequest) string {
	return "tmt ops squad rename " + request.Old + " " + request.New + " --room-id " + request.RoomID + " --repair"
}

func renamePartial(request RenameRequest, roomStatus, stage string, err *SquadError) Outcome {
	metadata := "Not applied"
	switch stage {
	case "configuration", "completion record":
		metadata = "Applied"
	case "metadata":
		metadata = "Partial or unknown"
	}
	config := "Not applied"
	if stage == "completion record" {
		config = "Applied"
	}
	return Outcome{Obj("roomId", request.RoomID, "old", request.Old, "new", request.New, "roomStatus", roomStatus,
		"ownedStatus", "Incomplete", "metadataStatus", metadata, "configStatus", config,
		"failed", Obj("stage", stage, "error", errorObject(err)), "repair", repairCommand(request)), false}
}

func prepareRename(core *Core, config *Config, request RenameRequest, snapshot *Object) (*Object, *SquadError) {
	if name, _ := Str(snapshot.Get("name")); name != roomName(request.Old) {
		return nil, newError("ROOM_REVISION_CONFLICT", "Not renamed: the squad changed in the meantime. Look again and repeat it.")
	}
	if revision, _ := U64(snapshot.Get("revision")); request.ExpectedRevision != nil && *request.ExpectedRevision != revision {
		return nil, newError("ROOM_REVISION_CONFLICT", "Not renamed: the squad changed in the meantime. Look again and repeat it.")
	}
	if _, err := core.JSON("room", "show", roomName(request.New)); err == nil {
		return nil, renameInvalid("Not renamed: a squad named " + request.New + " already exists. Choose another name.")
	} else if err.Code == "ROOM_AMBIGUOUS" {
		return nil, squadTwice(core, request.New)
	} else if err.Code != "ROOM_NOT_FOUND" {
		return nil, err
	}
	scope, err := config.squadConfigText(request.Old)
	if err != nil {
		return nil, err
	}
	if _, err := config.checkSquadRename(request.Old, request.New, scope); err != nil {
		return nil, err
	}
	oldPrefix, newPrefix := "squad."+request.Old+".", "squad."+request.New+"."
	metadata := Obj()
	ids, _ := Arr(snapshot.Get("memberIds"))
	for _, raw := range ids {
		id := raw.(string)
		shown, err := core.JSON("identity", "meta", "list", "--identity", id)
		if err != nil {
			return nil, err
		}
		current, ok := Path(shown, "metadata").(*Object)
		if !ok {
			return nil, renameInvalid("Core returned no metadata map.")
		}
		fields := Obj()
		for _, key := range current.Keys() {
			if len(key) < len(oldPrefix) || key[:len(oldPrefix)] != oldPrefix {
				continue
			}
			renamed := newPrefix + key[len(oldPrefix):]
			value := current.Get(key)
			if _, isText := value.(string); len(renamed) > 64 || current.Has(renamed) || !isText {
				return nil, renameInvalid("Renamed metadata would exceed its key limit or overwrite a destination field.")
			}
			fields.Set(key, value)
		}
		metadata.Set(id, fields)
	}
	var configScope any
	if scope != nil {
		configScope = *scope
	}
	return Obj("version", Num(1), "roomId", request.RoomID, "old", request.Old, "new", request.New,
		"revision", snapshot.Get("revision"), "memberIds", snapshot.Get("memberIds"), "metadata", metadata,
		"configScope", configScope, "complete", false), nil
}

func applyRenameMetadata(core *Core, request RenameRequest, journal *Object) *SquadError {
	oldPrefix, newPrefix := "squad."+request.Old+".", "squad."+request.New+"."
	metadata, ok := journal.Get("metadata").(*Object)
	if !ok {
		return renameInvalid("Missing journal metadata.")
	}
	for _, id := range metadata.Keys() {
		expected, ok := metadata.Get(id).(*Object)
		if !ok {
			return renameInvalid("Malformed journal metadata.")
		}
		if expected.Len() == 0 {
			continue
		}
		shown, err := core.JSON("identity", "meta", "list", "--identity", id)
		if err != nil {
			return err
		}
		current, ok := Path(shown, "metadata").(*Object)
		if !ok {
			return renameInvalid("Core returned no metadata map.")
		}
		var changes []any
		for _, old := range expected.Keys() {
			value := expected.Get(old)
			if len(old) < len(oldPrefix) || old[:len(oldPrefix)] != oldPrefix {
				return renameInvalid("Journal metadata escaped its squad namespace.")
			}
			renamed := newPrefix + old[len(oldPrefix):]
			before, after := current.Get(old), current.Get(renamed)
			switch {
			case !current.Has(old) && current.Has(renamed) && Equal(after, value):
				continue
			case current.Has(old) && !current.Has(renamed) && Equal(before, value):
			default:
				return newError("METADATA_CONFLICT", "A rename field changed; reconcile it before repairing.")
			}
			changes = append(changes, Obj("key", old, "expect", Obj("value", value), "then", "remove"),
				Obj("key", renamed, "expect", "absent", "then", Obj("set", value)))
		}
		// Each exchange is two of the 64 changes one atomic apply admits.
		for start := 0; start < len(changes); start += 64 {
			batch := changes[start:min(start+64, len(changes))]
			applied, err := core.API("identity.meta.apply", Obj("identityId", id, "changes", batch))
			if err != nil {
				return err
			}
			if appliedID, _ := Str(Path(applied, "identityId")); appliedID != id {
				return renameInvalid("Core did not confirm the metadata exchange; repair explicitly.")
			}
			if _, isBool := Path(applied, "changed").(bool); !isBool {
				return renameInvalid("Core did not confirm the metadata exchange; repair explicitly.")
			}
		}
	}
	return nil
}

func journalMatches(journal *Object, request RenameRequest) bool {
	text := func(key string) string { s, _ := Str(journal.Get(key)); return s }
	revision, revisionOK := U64(journal.Get("revision"))
	cancelled, _ := journal.Get("cancelled").(bool)
	scope := journal.Get("configScope")
	_, scopeText := scope.(string)
	metadata, metadataOK := journal.Get("metadata").(*Object)
	if Encode(journal.Get("version")) != "1" || text("roomId") != request.RoomID || text("old") != request.Old ||
		text("new") != request.New || cancelled || !revisionOK || revision == 0 || !memberIDsValid(journal.Get("memberIds")) ||
		!(scope == nil || scopeText) || !metadataOK {
		return false
	}
	ids, _ := Arr(journal.Get("memberIds"))
	for _, key := range metadata.Keys() {
		found := false
		for _, id := range ids {
			found = found || id == key
		}
		if !found {
			return false
		}
	}
	return true
}

// RenameSquad renames a squad's room, members' fields and settings table.
func RenameSquad(core *Core, config *Config, request RenameRequest) (Outcome, *SquadError) {
	if !validSquadName(request.Old) || !validSquadName(request.New) || request.Old == request.New {
		return Outcome{}, renameInvalid("Use a new name with small letters, digits and -, at most 24, starting with a letter.")
	}
	path, lock, err := journalPath(core, request.RoomID)
	if err != nil {
		return Outcome{}, err
	}
	defer lock.Close()
	snapshot, err := activeRoom(core, request.RoomID)
	if err != nil {
		return Outcome{}, err
	}
	var journal *Object
	if request.Repair {
		if journal, err = readJournal(path); err != nil {
			return Outcome{}, err
		}
	} else {
		if _, statErr := os.Lstat(path); statErr == nil {
			retained, err := readJournal(path)
			if err != nil {
				return Outcome{}, err
			}
			if complete, _ := retained.Get("complete").(bool); !complete {
				old, _ := Str(retained.Get("old"))
				new, _ := Str(retained.Get("new"))
				if !validSquadName(old) || !validSquadName(new) {
					return Outcome{}, renameInvalid("Malformed retained rename name.")
				}
				return Outcome{}, hintedError("SQUAD_RENAME_PENDING", "This room has an incomplete rename", "; repair explicitly: ",
					repairCommand(RenameRequest{RoomID: request.RoomID, Old: old, New: new, Repair: true}))
			}
		} else if !errors.Is(statErr, fs.ErrNotExist) {
			return Outcome{}, renameIO(rustIOError(statErr))
		}
		if journal, err = prepareRename(core, config, request, snapshot); err != nil {
			return Outcome{}, err
		}
		if err := publishJournal(path, journal); err != nil {
			return Outcome{}, err
		}
	}
	if !journalMatches(journal, request) {
		return Outcome{}, renameInvalid("Repair arguments do not match the retained rename.")
	}
	switch name, _ := Str(snapshot.Get("name")); name {
	case roomName(request.Old):
		writer := ""
		caller, err := CallerIdentity(core)
		if err != nil {
			return Outcome{}, err
		}
		if caller != nil {
			writer = caller.Me.ID
		} else if person, err := CurrentUser(core); err != nil {
			return Outcome{}, err
		} else if person != nil {
			writer = person.ID
		}
		written, err := core.APIWrite("rooms.write", Obj("roomId", request.RoomID, "room", Obj("expectedRevision", journal.Get("revision"),
			"name", roomName(request.New), "memberIds", journal.Get("memberIds"))), writer)
		if err != nil {
			switch err.Code {
			case "ROOM_REVISION_CONFLICT", "ROOM_NAME_TAKEN", "ROOM_INVALID", "ROOM_RETIRED", "API_INPUT_INVALID", "NAME_NOT_FOUND":
				journal.Set("complete", true)
				journal.Set("cancelled", true)
				if perr := publishJournal(path, journal); perr != nil {
					return Outcome{}, perr
				}
				return Outcome{}, err
			}
			return renamePartial(request, "Unknown", "room CAS", err), nil
		}
		if !renamedRoomConfirmed(written, request, journal) {
			return renamePartial(request, "Unknown", "room CAS", renameInvalid("Core did not confirm the renamed room; repair explicitly.")), nil
		}
	case roomName(request.New):
	default:
		return Outcome{}, newError("ROOM_REVISION_CONFLICT", "Not repaired: the squad has another name now, so there is nothing left to repair.")
	}
	if err := applyRenameMetadata(core, request, journal); err != nil {
		return renamePartial(request, "Applied", "metadata", err), nil
	}
	var scope *string
	if text, ok := Str(journal.Get("configScope")); ok {
		scope = &text
	}
	if _, err := config.renameSquad(request.Old, request.New, scope); err != nil {
		return renamePartial(request, "Applied", "configuration", err), nil
	}
	journal.Set("complete", true)
	if err := publishJournal(path, journal); err != nil {
		return renamePartial(request, "Applied", "completion record", err), nil
	}
	return done(Obj("roomId", request.RoomID, "old", request.Old, "new", request.New,
		"roomStatus", "Applied", "ownedStatus", "Applied", "repair", nil)), nil
}

func renamedRoomConfirmed(written any, request RenameRequest, journal *Object) bool {
	id, _ := Str(Path(written, "id"))
	name, _ := Str(Path(written, "name"))
	retired, isBool := Path(written, "retired").(bool)
	revision, revisionOK := U64(Path(written, "revision"))
	before, _ := U64(journal.Get("revision"))
	ids, idsOK := Arr(Path(written, "memberIds"))
	expected, _ := Arr(journal.Get("memberIds"))
	if id != request.RoomID || name != roomName(request.New) || !isBool || retired || !revisionOK || revision <= before || !idsOK || len(ids) != len(expected) {
		return false
	}
	for _, member := range ids {
		found := false
		for _, want := range expected {
			found = found || Equal(member, want)
		}
		if !found {
			return false
		}
	}
	return true
}
