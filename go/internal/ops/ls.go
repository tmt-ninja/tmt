package ops

import (
	"io"
	"sort"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// observeSquad is observe.rs in read mode: roster with presence from listed,
// cached provider values, the staleness record, then the projected document.
func observeSquad(core *Core, config *Config, squad *Squad, me *Me, listed any, refresh bool) (*Object, []*Member, *SquadError) {
	layout, err := config.Layout(squad.Name)
	if err != nil {
		return nil, nil, err
	}
	sections, err := config.Sections(squad.Name)
	if err != nil {
		return nil, nil, err
	}
	states, err := config.States(squad.Name)
	if err != nil {
		return nil, nil, err
	}
	rows, err := config.Rows(squad.Name)
	if err != nil {
		return nil, nil, err
	}
	providers, err := config.Providers(squad.Name)
	if err != nil {
		return nil, nil, err
	}
	reminders, err := config.Reminders(squad.Name)
	if err != nil {
		return nil, nil, err
	}
	idle, err := config.IdleAlert(squad.Name)
	if err != nil {
		return nil, nil, err
	}
	observer := BeginStaleness(config.Path(), squad, reminders)
	defer observer.Close()
	members, err := squad.membersFrom(core, listed, rows.ReadsMetadata())
	if err != nil {
		return nil, nil, err
	}
	cached := LoadProviderCache(squad.Name)
	var notes any
	if observer.Active() {
		for _, member := range members {
			if member.IsLead() {
				// An unreadable notebook only means unknown notes staleness.
				if read, err := core.API("notes.read", Obj("identityId", member.ID)); err == nil {
					notes = read
				}
				break
			}
		}
	}
	var room *Window
	if observer.Active() {
		room, _ = RoomWindow(core, squad)
	}
	snapshot := observer.Record(members, providers, cached, notes, room, nowMS())
	active := make([]*Member, len(members))
	copy(active, members)
	if refresh {
		RefreshProviders(squad.Name, providers, members, nowMS())
		cached = LoadProviderCache(squad.Name)
	}
	ApplyProviders(providers, members, cached)
	now := nowMS()
	sleeping := map[string]bool{}
	if idle.Enabled {
		sleeping = sleepingMembers(core, now)
	}
	document := StatusDocument(squad, layout, states, sections, &rows, cloneMembers(members))
	_, inbox, err := OverlayRequests(core, squad, me, document, room)
	if err != nil {
		return nil, nil, err
	}
	waiting := waitingFromInbox(me != nil, inbox)
	annotateIdle(document, idle, idleOvers(members, idle, now, sleeping, waiting))
	snapshot.Apply(document)
	Path(document, "squad").(*Object).Set("attention", AttentionDocument(document))
	value := rows.Value()
	document.Set("columns", value.Get("columns"))
	document.Set("lines", value.Get("lines"))
	if value.Has("hidden_columns") {
		document.Set("hidden_columns", value.Get("hidden_columns"))
	}
	return document, active, nil
}

// cloneMembers copies the maps status projection rewrites (Rust's members.clone()).
func cloneMembers(members []*Member) []*Member {
	out := make([]*Member, len(members))
	for i, m := range members {
		copied := *m
		copied.Fields = cloneMap(m.Fields)
		copied.Numbers = cloneMap(m.Numbers)
		copied.Colors = cloneMap(m.Colors)
		copied.Failed = cloneMap(m.Failed)
		out[i] = &copied
	}
	return out
}

func cloneMap[V any](items map[string]V) map[string]V {
	out := make(map[string]V, len(items))
	for key, value := range items {
		out[key] = value
	}
	return out
}

// lsDocument is `ls`: one squad's document with --squad, else
// {squads: [...]} in name order; "you" resolved once.
func lsDocument(core *Core, config *Config, explicit *string, refresh bool) (*Object, *SquadError) {
	var squads []Squad
	if explicit != nil {
		squad, err := ResolveSquad(core, explicit)
		if err != nil {
			return nil, err
		}
		squads = []Squad{*squad}
	} else {
		listed, err := ListSquads(core)
		if err != nil {
			return nil, err
		}
		sort.SliceStable(listed, func(i, j int) bool { return listed[i].Name < listed[j].Name })
		squads = listed
	}
	return squadsDocument(core, config, squads, explicit != nil, refresh)
}

// squadsDocument is the listing projection shared by ls and ui without a
// terminal: one squad's document when single, else {squads: [...]}.
func squadsDocument(core *Core, config *Config, squads []Squad, single, refresh bool) (*Object, *SquadError) {
	me, source, err := ResolveYou(core)
	if err != nil {
		return nil, err
	}
	// Core lists the presence of every squad at once: it observes each host
	// and reconciles its bindings one time, not once for each squad.
	var listed any
	switch len(squads) {
	case 0:
	case 1:
		listed, err = core.JSON("ls", "--room", squads[0].RoomID)
	default:
		listed, err = core.JSON("ls")
	}
	if err != nil {
		return nil, err
	}
	var documents []*Object
	active := map[string]bool{}
	for i := range squads {
		document, members, err := observeSquad(core, config, &squads[i], me, listed, refresh)
		if err != nil {
			return nil, err
		}
		for _, member := range members {
			active[member.ID] = true
		}
		documents = append(documents, document)
	}
	var document *Object
	switch {
	case single && len(documents) == 1:
		document = documents[0]
	default:
		list := make([]any, len(documents))
		for i, d := range documents {
			list[i] = d
		}
		document = Obj("squads", list)
	}
	EnrichDigest(core, []*Object{document}, active)
	leadRights(core, documents)
	document.Set("you", youDocument(me, source))
	return document, nil
}

// runLs dispatches `tmt ops squad ls`.
func (a *app) runLs(sub *Matches, bare bool) int {
	document, err := withReader(func(core *Core) (*Object, *SquadError) {
		config, err := LoadConfig(core)
		if err != nil {
			return nil, err
		}
		if err := MigrateMe(core, config); err != nil {
			return nil, err
		}
		if tab, ok := sub.Value("tab"); ok {
			return TabDocument(core, config, tab)
		}
		var explicit *string
		if name, ok := sub.Value("squad"); ok {
			explicit = &name
		}
		return lsDocument(core, config, explicit, sub.Flag("refresh-fields"))
	})
	return a.finish(document, err, func(term clistyle.Terminal) string {
		body := StatusText(document, term)
		if bare {
			body += "\ntmt ops ui opens the board\n"
		}
		return body
	})
}

// finish prints a paired command's document or text, or its failure.
func (a *app) finish(document any, err *SquadError, human func(clistyle.Terminal) string) int {
	if err != nil {
		if a.json {
			return a.printDocument(err.document(), 1)
		}
		what, hint := err.human()
		clistyle.WriteError(a.streams.Stderr, clistyle.DiagnosticTerminal(a.streams.Stderr, nil), what, hint)
		return 1
	}
	if a.json {
		return a.printDocument(document, 0)
	}
	_, werr := io.WriteString(a.streams.Stdout, human(clistyle.OutputTerminal(a.streams.Stdout, false, nil)))
	return exitOf(werr, 0)
}

// finishOutcome prints a paired command's outcome: its document or text,
// stderr lines for partial failures, and exit 1 when incomplete.
func (a *app) finishOutcome(outcome Outcome, err *SquadError, human func(clistyle.Terminal) string, failures [][2]string) int {
	if err != nil {
		return a.finish(nil, err, nil)
	}
	status := 0
	if !outcome.Complete {
		status = 1
	}
	if a.json {
		return a.printDocument(outcome.Document, status)
	}
	_, werr := io.WriteString(a.streams.Stdout, human(clistyle.OutputTerminal(a.streams.Stdout, false, nil)))
	diagnostic := clistyle.DiagnosticTerminal(a.streams.Stderr, nil)
	for _, failure := range failures {
		clistyle.WriteError(a.streams.Stderr, diagnostic, failure[0], failure[1])
	}
	return exitOf(werr, status)
}

// runMembership dispatches init, me, add and set after Core and config load.
func (a *app) runMembership(command string, sub *Matches) int {
	outcome, err := func() (Outcome, *SquadError) {
		core, err := discoverCore()
		if err != nil {
			return Outcome{}, err
		}
		if command == "back" {
			return Back(core)
		}
		config, err := LoadConfig(core)
		if err != nil {
			return Outcome{}, err
		}
		if err := MigrateMe(core, config); err != nil {
			return Outcome{}, err
		}
		value := func(id string) *string {
			if text, ok := sub.Value(id); ok {
				return &text
			}
			return nil
		}
		switch command {
		case "init":
			name, _ := sub.Value("name")
			return InitSquad(core, name, value("me"))
		case "me":
			return MeCommand(core, value("name"))
		case "rename":
			old, _ := sub.Value("old")
			new, _ := sub.Value("new")
			room, ok := sub.Value("room-id")
			if !ok {
				squad, err := ResolveSquad(core, &old)
				if err != nil {
					return Outcome{}, err
				}
				room = squad.RoomID
			}
			return RenameSquad(core, config, RenameRequest{RoomID: room, Old: old, New: new, Repair: sub.Flag("repair")})
		case "delete":
			name, _ := sub.Value("name")
			return DeleteSquad(core, name, value("room-id"), sub.Flag("print"), a.consent(sub), a.asker())
		}
		if command == "jump" && sub.Flag("lead") {
			squad, err := CallerSquad(core, value("squad"))
			if err != nil {
				return Outcome{}, err
			}
			return JumpLead(core, squad, config)
		}
		member, _ := sub.Value("member")
		if command == "rm" {
			member, _ = sub.Value("name")
		}
		var squad *Squad
		if command == "add" || command == "lead" {
			squad, err = CallerSquad(core, value("squad"))
			if err != nil && command == "add" {
				if given := squadGivenAsAgent(core, sub.Values("names")); given != nil {
					err = given
				}
			}
		} else {
			squad, err = MemberSquad(core, value("squad"), member)
		}
		if err != nil {
			return Outcome{}, err
		}
		switch command {
		case "jump":
			return Jump(core, squad, config, member)
		case "open":
			return OpenMember(core, squad, config, member, value("link"))
		case "copy":
			return CopyMember(core, squad, config, member, value("format"))
		}
		if command == "lead" {
			return SetLead(core, squad, value("name"), a.consent(sub), a.asker())
		}
		if command == "rm" {
			return RemoveMember(core, squad, member)
		}
		if command == "add" {
			layout, err := config.Layout(squad.Name)
			if err != nil {
				return Outcome{}, err
			}
			return AddMembers(core, squad, layout, sub.Values("names"))
		}
		return SetFields(core, squad, member, sub.Values("fields"))
	}()
	return a.finishOutcome(outcome, err, func(term clistyle.Terminal) string {
		switch command {
		case "jump", "back", "open", "copy":
			return actionText(command, outcome.Document, term)
		}
		return membershipText(command, outcome.Document, term)
	}, membershipFailures(command, outcome.Document))
}

func (a *app) interaction() clistyle.Interaction {
	return clistyle.DetectInteraction(a.json, a.streams.Stdin, a.streams.Stdout, a.streams.Stderr)
}

func (a *app) consent(sub *Matches) Consent {
	return NewConsent(sub.Flag("yes"), a.interaction().Prompt())
}

func (a *app) asker() asker { return asker{stdin: a.streams.Stdin, stderr: a.streams.Stderr} }
