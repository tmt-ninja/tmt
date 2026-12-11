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
	shown, err := core.JSON("whoami")
	if err != nil {
		if err.Code == "PANE_NOT_FOUND" {
			return nil, nil
		}
		return nil, err
	}
	if bound, _ := Path(shown, "bound").(bool); !bound {
		return nil, nil
	}
	id, idOK := Str(Path(shown, "id"))
	name, nameOK := Str(Path(shown, "name"))
	if !idOK || !nameOK {
		return nil, unavailable("tmt whoami returned no identity.")
	}
	lifetime, _ := Str(Path(shown, "lifetime"))
	return &Caller{Me{id, name}, lifetime == "saved"}, nil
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
	return newError("SQUAD_NOT_PORTED", "`me` and `me_id` in "+config.Path()+" move into tmt's user name; the Go tmt ops does not migrate them yet. Run the native tmt ops once.")
}
