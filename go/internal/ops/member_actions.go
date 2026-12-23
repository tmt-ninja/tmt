package ops

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// jump, back, open and copy (member_actions.rs, back.rs).

func actionRefused(message string) *SquadError { return newError("SQUAD_ACTION_REFUSED", message) }
func actionFailed(message string) *SquadError  { return newError("SQUAD_ACTION_FAILED", message) }

// memberRow is the member's row in the squad's status document.
func memberRow(core *Core, squad *Squad, config *Config, name string) (any, *SquadError) {
	layout, err := config.Layout(squad.Name)
	if err != nil {
		return nil, err
	}
	states, err := config.States(squad.Name)
	if err != nil {
		return nil, err
	}
	rows, err := config.Rows(squad.Name)
	if err != nil {
		return nil, err
	}
	providers, err := config.Providers(squad.Name)
	if err != nil {
		return nil, err
	}
	members, err := squad.Members(core, rows.ReadsMetadata())
	if err != nil {
		return nil, err
	}
	ApplyProviders(providers, members, LoadProviderCache(squad.Name))
	document := StatusDocument(squad, layout, states, nil, &rows, members)
	var candidates []any
	if sections, ok := Arr(Path(document, "sections")); ok && len(sections) > 0 {
		candidates, _ = Arr(Path(sections[0], "rows"))
	}
	candidates = append(candidates, Path(document, "squad", "lead"))
	for _, row := range candidates {
		if rowName, ok := Str(Path(row, "name")); ok && rowName == name {
			return row, nil
		}
	}
	return nil, newError("SQUAD_NOT_MEMBER", "'"+name+"' is not in squad "+squad.Name+". See who is: tmt ops squad ls --squad "+squad.Name)
}

const backStackLimit = 32

func fnv64(data []byte) uint64 {
	hash := uint64(0xcbf29ce484222325)
	for _, c := range data {
		hash = (hash ^ uint64(c)) * 0x100000001b3
	}
	return hash
}

type backStack struct{ socket, client, path string }

func backStackFor(client string) (*backStack, error) {
	directory := cacheDirectory("back")
	if directory == "" {
		return nil, errors.New("No cache directory: set XDG_CACHE_HOME or HOME to an absolute path.")
	}
	socket := tmuxSocket()
	key := fnv64([]byte(socket + "\x00" + client))
	return &backStack{socket, client, filepath.Join(directory, fmt16(key)+".json")}, nil
}

func fmt16(n uint64) string {
	text := strconv.FormatUint(n, 16)
	return strings.Repeat("0", 16-len(text)) + text
}

func (s *backStack) read() []string {
	data, err := os.ReadFile(s.path)
	if err != nil {
		return nil
	}
	document, err := Decode(data)
	if err != nil {
		return nil
	}
	socket, _ := Str(Path(document, "socket"))
	client, _ := Str(Path(document, "client"))
	if socket != s.socket || client != s.client {
		return nil
	}
	var from []string
	items, _ := Arr(Path(document, "from"))
	for _, item := range items {
		if pane, ok := item.(string); ok {
			from = append(from, pane)
		}
	}
	return from
}

func (s *backStack) write(from []string) error {
	list := make([]any, len(from))
	for i, pane := range from {
		list[i] = pane
	}
	if err := cacheReplace(s.path, []byte(Encode(Obj("socket", s.socket, "client", s.client, "from", list)))); err != nil {
		return errors.New("Could not save the back stack: " + rustIOError(err))
	}
	return nil
}

func (s *backStack) push(pane string) error {
	from := append(s.read(), pane)
	return s.write(from[max(0, len(from)-backStackLimit):])
}

func (s *backStack) pop() (string, bool, error) {
	from := s.read()
	if len(from) == 0 {
		return "", false, nil
	}
	pane := from[len(from)-1]
	return pane, true, s.write(from[:len(from)-1])
}

// Jump focuses the member's pane and records the pane it left.
func Jump(core *Core, squad *Squad, config *Config, name string) (Outcome, *SquadError) {
	if _, err := memberRow(core, squad, config, name); err != nil {
		return Outcome{}, err
	}
	focus, err := focusPane(core, name)
	if err != nil {
		return Outcome{}, err
	}
	warning := ""
	if focus.from != nil && focus.client != "" {
		stack, serr := backStackFor(focus.client)
		if serr == nil {
			serr = stack.push(*focus.from)
		}
		if serr != nil {
			warning = serr.Error()
		}
	} else {
		warning = "tmt did not report the client or the pane it left."
	}
	var from any
	if focus.from != nil {
		from = Obj("pane", *focus.from)
	}
	document := Obj("member", name, "focused", Obj("pane", focus.pane), "from", from, "client", focus.client)
	if warning != "" {
		document.Set("warning", "back will not return here: "+warning)
	}
	return done(document), nil
}

// JumpLead jumps to the squad's lead.
func JumpLead(core *Core, squad *Squad, config *Config) (Outcome, *SquadError) {
	members, _, err := squad.RosterSnapshot(core, false)
	if err != nil {
		return Outcome{}, err
	}
	for _, member := range members {
		if member.IsLead() {
			return Jump(core, squad, config, member.Name)
		}
	}
	return Outcome{}, actionRefused("Squad " + squad.Name + " has no lead; set one with tmt ops squad lead <name>.")
}

// CallerSquad is --squad, else the one squad the calling pane's identity is in.
func CallerSquad(core *Core, explicit *string) (*Squad, *SquadError) {
	if explicit != nil {
		return ResolveSquad(core, explicit)
	}
	// Outside a pane Core cannot say who calls; that is only no caller.
	caller, err := CallerIdentity(core)
	if err != nil || caller == nil {
		return ResolveSquad(core, nil)
	}
	squads, err := ListSquads(core)
	if err != nil {
		return nil, err
	}
	mine, err := joinedSquads(core, squads, caller.Me.ID)
	if err != nil {
		return nil, err
	}
	switch len(mine) {
	case 0:
		return ResolveSquad(core, nil)
	case 1:
		return &mine[0], nil
	}
	return nil, severalSquads(caller.Me.Name, mine)
}

// MemberSquad is --squad, else the one squad that has the named member. A
// member of several, or of none, leaves the choice to CallerSquad.
func MemberSquad(core *Core, explicit *string, name string) (*Squad, *SquadError) {
	if explicit != nil {
		return ResolveSquad(core, explicit)
	}
	squads, err := ListSquads(core)
	if err != nil {
		return nil, err
	}
	if len(squads) < 2 {
		return ResolveSquad(core, nil)
	}
	member, _, err := coreIdentity(core, name)
	if err != nil {
		return nil, err
	}
	mine, err := joinedSquads(core, squads, member.id)
	if err != nil {
		return nil, err
	}
	switch len(mine) {
	case 0:
		return nil, newError("SQUAD_NOT_MEMBER", member.name+" is in no squad. Add it to one first: tmt ops squad add "+ShellWord(member.name)+" --squad <name>")
	case 1:
		return &mine[0], nil
	}
	// The caller's own squad settles it only when the member is in it.
	if own, err := CallerSquad(core, nil); err == nil && slices.ContainsFunc(mine, func(s Squad) bool { return s.RoomID == own.RoomID }) {
		return own, nil
	}
	return nil, severalSquads(member.name, mine)
}

func joinedSquads(core *Core, squads []Squad, id string) ([]Squad, *SquadError) {
	var mine []Squad
	for _, squad := range squads {
		members, _, err := squad.RosterSnapshot(core, false)
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(members, func(m *Member) bool { return m.ID == id }) {
			mine = append(mine, squad)
		}
	}
	return mine, nil
}

func severalSquads(name string, squads []Squad) *SquadError {
	names := make([]string, len(squads))
	for i, squad := range squads {
		names[i] = squad.Name
	}
	return newError("SQUAD_AMBIGUOUS", name+" is in several squads: "+strings.Join(names, ", ")+". Say which one, for example --squad "+names[0])
}

// Back returns to the pane the last jump left.
func Back(core *Core) (Outcome, *SquadError) {
	focus, err := backFocus(core)
	if err != nil {
		return Outcome{}, err
	}
	if focus == nil {
		return done(Obj("back", nil, "message", "Nothing to go back to.")), nil
	}
	return done(Obj("back", Obj("focused", Obj("pane", focus.pane), "client", focus.client))), nil
}

// backFocus is back::back: focus the client's last pane, nil when none.
func backFocus(core *Core) (*focusResult, *SquadError) {
	view, err := core.JSON("focus", "--client")
	if err != nil {
		return nil, err
	}
	client, _ := Str(Path(view, "client"))
	stack, serr := backStackFor(client)
	if serr != nil {
		return nil, actionFailed(serr.Error())
	}
	pane, ok, serr := stack.pop()
	if serr != nil {
		return nil, actionFailed(serr.Error())
	}
	if !ok {
		return nil, nil
	}
	focus, err := focusPane(core, pane)
	if err != nil {
		return nil, err
	}
	return &focus, nil
}

// configProgram is an argv setting such as opener or clipboard.
func (c *Config) configProgram(key string) ([]string, *SquadError) {
	item := c.document.Get(key)
	if item == nil {
		return nil, nil
	}
	return programItem(item, key)
}

// programItem is config.rs program: a runnable argv without controls.
func programItem(item any, place string) ([]string, *SquadError) {
	malformed := invalidConfig("`" + place + "` must be a program argv, for example [\"pbcopy\"].")
	items, ok := item.([]any)
	if !ok {
		return nil, malformed
	}
	argv := make([]string, 0, len(items))
	for _, value := range items {
		text, ok := value.(string)
		if !ok || strings.IndexFunc(text, isControl) >= 0 {
			return nil, malformed
		}
		argv = append(argv, text)
	}
	if len(argv) == 0 || argv[0] == "" || !strings.HasPrefix(argv[0], "/") && strings.Contains(argv[0], "/") {
		return nil, malformed
	}
	return argv, nil
}

// OpenMember opens the member's link field in the browser.
func OpenMember(core *Core, squad *Squad, config *Config, name string, field *string) (Outcome, *SquadError) {
	row, err := memberRow(core, squad, config, name)
	if err != nil {
		return Outcome{}, err
	}
	var link string
	if field != nil {
		value, ok := fieldValue(row, *field)
		if !ok || value == "" {
			return Outcome{}, actionRefused(name + " has no " + *field + ".")
		}
		link = value
	} else {
		value, ok := defaultLink(row)
		if !ok {
			return Outcome{}, actionRefused(name + " has no link. Set one: tmt ops squad set " + ShellWord(name) + " link=<url>")
		}
		link = value
	}
	if _, lerr := webLink(link); lerr != nil {
		return Outcome{}, actionRefused(lerr.Error())
	}
	opener, err := config.configProgram("opener")
	if err != nil {
		return Outcome{}, err
	}
	if oerr := openLink(link, opener); oerr != nil {
		return Outcome{}, actionFailed(oerr.Error())
	}
	return done(Obj("member", name, "opened", link)), nil
}

// CopyMember copies the member's row through a template.
func CopyMember(core *Core, squad *Squad, config *Config, name string, format *string) (Outcome, *SquadError) {
	row, err := memberRow(core, squad, config, name)
	if err != nil {
		return Outcome{}, err
	}
	source := defaultCopy
	if format != nil {
		source = *format
	}
	template, problem := ParseTemplate(source)
	if problem != "" {
		return Outcome{}, actionRefused("--format: " + problem + ".")
	}
	text, problem := template.Fill(TemplateParameters{Row: row})
	if problem != "" {
		return Outcome{}, actionRefused(problem + ".")
	}
	program, err := config.configProgram("clipboard")
	if err != nil {
		return Outcome{}, err
	}
	copied, cerr := copyText(text, program, tmuxSocket())
	if cerr != nil {
		return Outcome{}, actionFailed(cerr.Error())
	}
	return done(Obj("member", name, "copied", text, "to", copied.name(), "message", copied.describe())), nil
}

// actionText is main.rs human for jump, back, open and copy.
func actionText(command string, document any, term clistyle.Terminal) string {
	text := func(path ...string) string { s, _ := Str(Path(document, path...)); return s }
	switch command {
	case "jump":
		output := doneLine(term, "Jumped to "+text("member")+" ("+text("focused", "pane")+")")
		if warning, ok := Str(Path(document, "warning")); ok {
			var b strings.Builder
			clistyle.WriteWarning(&b, term, warning, "")
			output += b.String()
		}
		return output
	case "back":
		if pane, ok := Str(Path(document, "back", "focused", "pane")); ok {
			return doneLine(term, "Went back to "+pane)
		}
		return "Nothing to go back to.\n"
	case "open":
		return doneLine(term, "Opened "+text("opened"))
	case "copy":
		return doneLine(term, text("message"))
	}
	return ""
}
