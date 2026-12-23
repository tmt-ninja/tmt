package ops

// The person using Ops (me.rs): Core's user identity, else a saved pane identity.

// Me is an identity id and name.
type Me struct{ ID, Name string }

// YouSource says how "you" was found.
type YouSource string

const (
	SourceRecorded YouSource = "recorded"
	SourcePane     YouSource = "pane"
)

func lookupIdentity(core *Core, selector string) (*Me, *SquadError) {
	shown, err := core.JSON("identity", "show", selector)
	if err != nil {
		if err.Code == "NAME_NOT_FOUND" {
			return nil, nil
		}
		return nil, err
	}
	id, idOK := Str(Path(shown, "identity", "id"))
	name, nameOK := Str(Path(shown, "identity", "name"))
	if !idOK || !nameOK {
		return nil, unavailable("tmt identity show returned no identity.")
	}
	return &Me{id, name}, nil
}

// CurrentUser is Core's user.identity, nil while the user name is unresolved.
func CurrentUser(core *Core) (*Me, *SquadError) {
	shown, err := core.API("user.identity", Obj())
	if err != nil {
		switch err.Code {
		case "USER_NAME_UNAVAILABLE", "USER_NAME_INVALID", "USER_NAME_TAKEN":
			return nil, nil
		}
		return nil, err
	}
	id, idOK := Str(Path(shown, "identityId"))
	name, nameOK := Str(Path(shown, "name"))
	if !idOK || !nameOK {
		return nil, unavailable("user.identity returned no identity.")
	}
	return &Me{id, name}, nil
}

// Caller is the identity bound to the calling pane.
type Caller struct {
	Me    Me
	Saved bool
}

// CallerIdentity is `tmt whoami`, nil outside a bound pane.
func CallerIdentity(core *Core) (*Caller, *SquadError) {
	caller, _, err := callerVerdict(core)
	return caller, err
}

// Only Core can authorize a recorded-user fallback. Even a missing pane
// carries a callerKind alongside its error in the whoami document.
func callerVerdict(core *Core) (*Caller, bool, *SquadError) {
	shown, success, err := core.JSONFinished([]string{"whoami"}, coreTimeout)
	if err != nil {
		return nil, false, err
	}
	human := Path(shown, "callerKind") == "human"
	if !success {
		if err := resourceError(shown); err.Code != "PANE_NOT_FOUND" {
			return nil, false, err
		}
		return nil, human, nil
	}
	if Path(shown, "bound") != true {
		return nil, human && Path(shown, "bound") == false, nil
	}
	id, idOK := Str(Path(shown, "id"))
	name, nameOK := Str(Path(shown, "name"))
	if !idOK || !nameOK {
		return nil, false, unavailable("tmt whoami returned no identity.")
	}
	lifetime, _ := Str(Path(shown, "lifetime"))
	return &Caller{Me{id, name}, lifetime == "saved"}, human, nil
}

// ResolveYou is the recorded user, else a saved caller identity.
func ResolveYou(core *Core) (*Me, YouSource, *SquadError) {
	recorded, err := CurrentUser(core)
	if err != nil {
		return nil, "", err
	}
	if recorded != nil {
		return recorded, SourceRecorded, nil
	}
	// A failed pane lookup only means no pane identity.
	if caller, err := CallerIdentity(core); err == nil && caller != nil && caller.Saved {
		me := caller.Me
		return &me, SourcePane, nil
	}
	return nil, "", nil
}

func youDocument(me *Me, source YouSource) any {
	if me == nil {
		return nil
	}
	return Obj("id", me.ID, "name", me.Name, "source", string(source))
}

// MigrateMe moves a legacy `me`/`me_id` into Core's user name. Clearing
// them from ops.toml needs the format-preserving writer (S2), so a file
// that still names them is refused until then.
func MigrateMe(core *Core, config *Config) *SquadError {
	name, err := config.Me()
	if err != nil {
		return err
	}
	id, err := config.MeID()
	if err != nil {
		return err
	}
	if name == "" && id == "" {
		return nil
	}
	shown, err := core.JSON("config", "show")
	if err != nil {
		return err
	}
	if source, _ := Str(Path(shown, "sources", "user", "name")); source == "default" {
		var recorded *Me
		if id != "" {
			if recorded, err = lookupIdentity(core, id); err != nil {
				return err
			}
		}
		if recorded == nil && name != "" {
			if recorded, err = lookupIdentity(core, name); err != nil {
				return err
			}
		}
		if recorded != nil {
			if err := markAsPerson(core, recorded.ID); err != nil {
				return leaveToUser(err)
			}
			if err := setName(core, recorded.Name); err != nil {
				return leaveToUser(err)
			}
		}
	}
	return config.ClearMe()
}

// leaveToUser keeps the legacy name in the file when an agent runs the command:
// only the user may record it, and their next command does.
func leaveToUser(err *SquadError) *SquadError {
	if err.Code == "HUMAN_REQUIRED" {
		return nil
	}
	return err
}

func setName(core *Core, name string) *SquadError {
	_, err := core.JSON("config", "set", "user.name", name, "--global")
	return err
}

// Follow only the marked person. A name that still resolves belongs to
// the configured user, even if the renamed identity also carries the mark.
func followUserRename(core *Core, id string) *SquadError {
	renamed, err := lookupIdentity(core, id)
	if err != nil || renamed == nil {
		return err
	}
	listed, err := core.JSON("identity", "meta", "list", "--identity", renamed.ID)
	if err != nil || Path(listed, "metadata", "user") != "true" {
		return err
	}
	shown, err := core.JSON("config", "show")
	if err != nil {
		return err
	}
	if name, ok := Str(Path(shown, "resolved", "user", "name")); ok {
		if name == renamed.Name {
			return nil
		}
		current, err := lookupIdentity(core, name)
		if err != nil || current != nil {
			return err
		}
	}
	return setName(core, renamed.Name)
}

// markAsPerson writes Core's reserved `user` entry for the migrated identity
// only when it is absent and the metadata table has room.
func markAsPerson(core *Core, id string) *SquadError {
	listed, err := core.JSON("identity", "meta", "list", "--identity", id)
	if err != nil {
		return err
	}
	if metadata, ok := Path(listed, "metadata").(*Object); ok && (metadata.Has("user") || metadata.Len() >= metadataEntryLimit) {
		return nil
	}
	_, err = core.JSON("identity", "meta", "set", "user", "true", "--identity", id)
	return err
}
