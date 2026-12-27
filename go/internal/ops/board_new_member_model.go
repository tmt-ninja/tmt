package ops

import (
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The New member form's frozen defaults, field choices and launch plan over
// held public observations (board/new_member/model.rs).

type memberSlot int

const (
	slotName memberSlot = iota
	slotTool
	slotModel
	slotEffort
	slotHost
	slotSession
	slotSquad
	// slotCommand is the plain program's command line, shown only for the
	// plain-shell tool choice.
	slotCommand
	slotKeep
)

// memberSlots is the screen order.
var memberSlots = []memberSlot{slotName, slotTool, slotCommand, slotModel, slotEffort, slotHost, slotSession, slotSquad, slotKeep}

func (s memberSlot) label() string {
	return [...]string{"Name", "AI tool", "Model", "Effort", "Host", "Session", "Squad", "Command", "Keep"}[s]
}

// folded: a rarely changed field, folded into the form's More line.
func (s memberSlot) folded() bool {
	return s == slotEffort || s == slotHost || s == slotSession || s == slotKeep
}

// listed: a field chosen from a list (▾).
func (s memberSlot) listed() bool { return s != slotName && s != slotCommand && s != slotKeep }

// typed: a field the keyboard also types into.
func (s memberSlot) typed() bool { return s != slotHost && s != slotEffort && s != slotKeep }

// memberChoice is one row of a field's list; a nil value is the free-form
// row, which uses the filter text.
type memberChoice struct {
	label string
	value *string
}

func choiceOf(value string) memberChoice           { return memberChoice{value, &value} }
func choiceNamed(label, value string) memberChoice { return memberChoice{label, &value} }
func choiceFree(label string) memberChoice         { return memberChoice{label: label} }

const (
	sessionHost     = "tmux"
	providerDefault = "(provider default)"
	// plainTool starts a plain program instead of an agent.
	plainTool = "None · plain shell (no AI)"
)

// hostLabel is a host's name for people; `pty` appears only in the command.
func hostLabel(host string) string {
	switch host {
	case builtInHost:
		return "Built-in terminal (no tmux)"
	case "rex":
		return "Rex"
	case "herdr":
		return "Herdr"
	}
	return host
}

func loginShell(value string) string {
	if value == "" {
		return "/bin/sh"
	}
	return value
}

const memberFieldCount = 8

type memberDraft struct {
	fields   [memberFieldCount]tui.Editor
	shell    string
	saved    bool
	tools    []string
	models   map[string][]string
	sessions []string
	rooms    []roomTarget
}

// memberReview is the frozen launch a confirmed Create runs.
type memberReview struct {
	name, host, session string
	command, outer      []string
	room                *roomTarget
	newSquad            *string
	save                bool
	displayCommand      []string
	displayOuter        []string
}

func (r *memberReview) tmt(words ...string) string {
	return ShellLine(append([]string{r.displayCommand[0]}, words...))
}

func (r *memberReview) saveLine() (string, bool) {
	if !r.save {
		return "", false
	}
	return r.tmt("identity", "create", r.name), true
}

func (r *memberReview) squadLines() []string {
	squad := ""
	switch {
	case r.room != nil:
		squad = r.room.name
	case r.newSquad != nil:
		squad = *r.newSquad
	default:
		return nil
	}
	var lines []string
	if r.newSquad != nil {
		lines = append(lines, r.tmt("ops", "sq", "init", squad))
	}
	return append(lines, r.tmt("ops", "sq", "add", "--squad", squad, "--", r.name))
}

// defaultHost: the host Ops runs in when it can launch there (a plain
// terminal means the built-in host), else the first eligible one.
func defaultHost(loaded *launchLoaded) *LaunchHost {
	eligible := func(name string) *LaunchHost {
		for index := range loaded.hosts {
			if h := &loaded.hosts[index]; h.Name == name && h.Eligible() && loaded.status.refusal(name) == "" {
				return h
			}
		}
		return nil
	}
	var found *LaunchHost
	switch {
	case loaded.caller.known && loaded.caller.name != nil:
		found = eligible(*loaded.caller.name)
	case loaded.caller.known:
		found = eligible(builtInHost)
	}
	if found == nil {
		for index := range loaded.hosts {
			if loaded.hosts[index].Eligible() && loaded.status.refusal(loaded.hosts[index].Name) == "" {
				return &loaded.hosts[index]
			}
		}
	}
	return found
}

// modeOf is the most frequent value, the preferred one on a tie, else the
// smallest.
func modeOf(values []string, preferred *string) string {
	counts := map[string]int{}
	best := 0
	for _, value := range values {
		counts[value]++
		best = max(best, counts[value])
	}
	if best == 0 {
		return ""
	}
	if preferred != nil && counts[*preferred] == best {
		return *preferred
	}
	keys := make([]string, 0, len(counts))
	for key := range counts {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if counts[key] == best {
			return key
		}
	}
	return ""
}

// plainWord: nothing a shell or the option parser would read differently.
func plainWord(word string) bool {
	return !strings.HasPrefix(word, "-") && strings.TrimSpace(word) == word && strings.IndexFunc(word, isControl) < 0
}

func agentRuntime(agent inventoryAgent) *string { return agent.runtime }

func observedModel(agent inventoryAgent) *string {
	if text, ok := Str(Path(agent.parameters, "resume", "observedModel", "model")); ok && text != "" {
		return &text
	}
	return nil
}

// observedToolChoices are the tools and models members reported.
func observedToolChoices(inventory boardInventory) ([]string, map[string][]string) {
	models := map[string][]string{}
	tools := map[string]bool{}
	for _, agent := range inventory.agents {
		tool := agentRuntime(agent)
		if tool == nil {
			continue
		}
		tools[*tool] = true
		if model := observedModel(agent); model != nil && !contains(models[*tool], *model) {
			models[*tool] = append(models[*tool], *model)
		}
	}
	for tool := range models {
		sort.Strings(models[tool])
	}
	names := make([]string, 0, len(tools))
	for tool := range tools {
		names = append(names, tool)
	}
	sort.Strings(names)
	return names, models
}

// snapshotRooms are the squads that the board read whole.
func snapshotRooms(snapshot *OpsWorkspaceSnapshot) []roomTarget {
	var rooms []roomTarget
	if snapshot == nil {
		return nil
	}
	for _, squad := range snapshot.Roster.Squads {
		if squad.Observation != ObservationComplete {
			continue
		}
		if row, ok := snapshot.Rows[squadTarget(squad.RoomID)]; ok {
			if revision, ok := U64(row.Get("revision")); ok {
				rooms = append(rooms, roomTarget{id: squad.RoomID, name: squad.Name, revision: revision})
			}
		}
	}
	return rooms
}

// newMemberDraft freezes the form's defaults from the selection.
func (a *boardApp) newMemberDraft(shell string) memberDraft {
	var roomID *string
	var selected *inventoryAgent
	if target := a.workspace.Selected; target != nil {
		switch {
		case target.Kind == TargetSquad:
			roomID = &target.Room
		case target.Kind == TargetMember && target.HasRoom:
			roomID = &target.Room
		}
		if target.Kind == TargetMember {
			if agent, ok := a.references.agents[target.Identity]; ok {
				selected = &agent
			}
		}
	}
	snapshot := a.snapshot()
	rooms := snapshotRooms(snapshot)
	var squad *OpsSquad
	if snapshot != nil {
		for index := range snapshot.Roster.Squads {
			s := &snapshot.Roster.Squads[index]
			if roomID != nil && s.RoomID == *roomID {
				squad = s
			}
		}
	}
	var agents []inventoryAgent
	if squad != nil {
		ids := append([]string(nil), squad.Members...)
		sort.Strings(ids)
		for i, id := range ids {
			if i > 0 && ids[i-1] == id {
				continue
			}
			if agent, ok := a.references.agents[id]; ok {
				agents = append(agents, agent)
			}
		}
	}
	var runtimes []string
	for _, agent := range agents {
		if tool := agentRuntime(agent); tool != nil {
			runtimes = append(runtimes, *tool)
		}
	}
	var preferredTool *string
	if selected != nil {
		preferredTool = agentRuntime(*selected)
	}
	tool := modeOf(runtimes, preferredTool)
	var observed []string
	for _, agent := range agents {
		if runtime := agentRuntime(agent); runtime != nil && *runtime == tool {
			if model := observedModel(agent); model != nil {
				observed = append(observed, *model)
			}
		}
	}
	var preferredModel *string
	if selected != nil {
		if runtime := agentRuntime(*selected); runtime != nil && *runtime == tool {
			preferredModel = observedModel(*selected)
		}
	}
	model := modeOf(observed, preferredModel)
	tools, models := observedToolChoices(a.references)
	var location any
	if selected != nil {
		if _, ok := Str(Path(selected.parameters, "location", "host")); ok {
			location = Path(selected.parameters, "location")
		}
	}
	if location == nil {
		for _, agent := range agents {
			if _, ok := Str(Path(agent.parameters, "location", "host")); ok {
				location = Path(agent.parameters, "location")
				break
			}
		}
	}
	host, _ := Str(Path(location, "host"))
	session, ok := Str(Path(location, "session"))
	if !ok || host == "rex" {
		session = "common"
		if squad != nil {
			session = squad.Name
		}
	}
	seen := map[string]bool{}
	var sessions []string
	for _, agent := range a.references.agents {
		if Path(agent.parameters, "location", "host") != sessionHost {
			continue
		}
		if name, ok := Str(Path(agent.parameters, "location", "session")); ok && name != "" && !seen[name] {
			seen[name] = true
			sessions = append(sessions, name)
		}
	}
	sort.Strings(sessions)
	squadName := ""
	if squad != nil {
		squadName = squad.Name
	}
	draft := memberDraft{shell: loginShell(shell), saved: true, tools: tools, models: models, sessions: sessions, rooms: rooms}
	for index, text := range []string{"", tool, model, "", host, session, squadName, ""} {
		draft.fields[index] = tui.NewEditor(text)
	}
	return draft
}

func (d *memberDraft) text(slot memberSlot) string { return d.fields[slot].String() }

func (d *memberDraft) plain() bool { return d.text(slotTool) == plainTool }

// plainArgv splits the Command like a shell would, never running one; a
// blank Command runs the shell.
func (d *memberDraft) plainArgv() ([]string, string) {
	typed := d.text(slotCommand)
	if strings.TrimSpace(typed) == "" {
		// As a login shell, with the start files every other terminal reads.
		return []string{d.shell, "-l"}, ""
	}
	argv, ok := shellWords(typed)
	if !ok || len(argv) == 0 {
		return nil, "The command has an unclosed quote or a stray backslash."
	}
	for _, word := range argv {
		if strings.IndexFunc(word, isControl) >= 0 {
			return nil, "A command starts with a program, not '-', and has no controls."
		}
	}
	if strings.HasPrefix(argv[0], "-") {
		return nil, "A command starts with a program, not '-', and has no controls."
	}
	return argv, ""
}

// set changes a field; another AI tool has other models and efforts.
func (d *memberDraft) set(slot memberSlot, value string) {
	if slot == slotHost && value != d.text(slotHost) && (value == "rex" || d.text(slotHost) == "rex") {
		session := d.text(slotSquad)
		if session == "" {
			session = "common"
		}
		d.fields[slotSession] = tui.NewEditor(session)
	}
	if slot == slotTool && d.text(slotTool) != value {
		d.fields[slotModel].Clear()
		d.fields[slotEffort].Clear()
	}
	d.fields[slot] = tui.NewEditor(value)
}

func (d *memberDraft) efforts(loaded *launchLoaded) []string {
	if loaded == nil {
		return nil
	}
	return loaded.choices[d.text(slotTool)].efforts
}

// visible are the fields shown, in order.
func (d *memberDraft) visible(loaded *launchLoaded) []memberSlot {
	plain := d.plain()
	var slots []memberSlot
	for _, slot := range memberSlots {
		switch {
		case slot == slotCommand && !plain:
		case (slot == slotModel || slot == slotEffort) && plain:
		case slot == slotEffort && (loaded == nil || len(d.efforts(loaded)) == 0):
		case slot == slotSession && d.text(slotHost) != sessionHost && d.text(slotHost) != "rex":
		default:
			slots = append(slots, slot)
		}
	}
	return slots
}

func (d *memberDraft) choices(slot memberSlot, loaded *launchLoaded) []memberChoice {
	tool := d.text(slotTool)
	switch slot {
	case slotTool:
		set := map[string]bool{}
		for name := range loaded.choices {
			set[name] = true
		}
		for _, name := range d.tools {
			set[name] = true
		}
		names := make([]string, 0, len(set))
		for name := range set {
			names = append(names, name)
		}
		sort.Strings(names)
		choices := []memberChoice{choiceOf(plainTool)}
		for _, name := range names {
			choices = append(choices, choiceOf(name))
		}
		return append(choices, choiceFree("Type a tool…"))
	case slotModel:
		models := loaded.choices[tool].models
		if len(models) == 0 {
			models = d.models[tool]
		}
		choices := []memberChoice{choiceNamed(providerDefault, "")}
		for _, model := range models {
			choices = append(choices, choiceOf(model))
		}
		return append(choices, choiceFree("Type a model id…"))
	case slotEffort:
		choices := []memberChoice{choiceNamed(providerDefault, "")}
		for _, effort := range d.efforts(loaded) {
			choices = append(choices, choiceOf(effort))
		}
		return choices
	case slotHost:
		var choices []memberChoice
		for _, host := range loaded.hosts {
			if (host.State == "builtin" || host.State == "ok") && loaded.status.refusal(host.Name) == "" {
				choices = append(choices, choiceNamed(hostLabel(host.Name), host.Name))
			}
		}
		return choices
	case slotSession:
		var choices []memberChoice
		sessions := d.sessions
		if h := loaded.status.find(d.text(slotHost)); h != nil && h.known {
			sessions = h.sessions
		} else if d.text(slotHost) != sessionHost {
			sessions = nil
		}
		for _, session := range sessions {
			choices = append(choices, choiceOf(session))
		}
		if h := loaded.status.find(d.text(slotHost)); h != nil && h.truncated {
			return append(choices, choiceFree("More sessions available · type a name…"))
		}
		return append(choices, choiceFree("New session…"))
	case slotSquad:
		choices := []memberChoice{choiceNamed("Common pool", "")}
		for _, room := range d.rooms {
			choices = append(choices, choiceOf(room.name))
		}
		return append(choices, choiceFree("New squad…"))
	}
	return nil
}

// shown is what a field shows: the human host name, or the empty value's meaning.
func (d *memberDraft) shown(slot memberSlot) (string, bool) {
	text := d.text(slot)
	switch {
	case slot == slotHost && text != "":
		return hostLabel(text), true
	case slot == slotSquad && (!d.saved || text == ""):
		return "Common pool", true
	case text != "":
		return text, true
	}
	return "", false
}

func (d *memberDraft) review(loaded *launchLoaded) (*memberReview, string) {
	name, tool, model, effort := d.text(slotName), d.text(slotTool), d.text(slotModel), d.text(slotEffort)
	host, session, squad := d.text(slotHost), d.text(slotSession), d.text(slotSquad)
	if name == "" || utf8.RuneCountInString(name) > 64 || strings.HasPrefix(name, "-") || strings.TrimSpace(name) != name || strings.IndexFunc(name, isControl) >= 0 {
		return nil, "Choose an agent name of 1–64 characters without outer spaces, controls or a leading '-'."
	}
	var program []string
	if d.plain() {
		argv, problem := d.plainArgv()
		if problem != "" {
			return nil, problem
		}
		program, model, effort = argv, "", ""
	} else {
		if tool == "" || strings.HasPrefix(tool, "-") || strings.IndexFunc(tool, isControl) >= 0 {
			return nil, "Choose an AI tool executable."
		}
		if !plainWord(model) {
			return nil, "A model id has no outer spaces, controls or leading '-'."
		}
		if len(d.efforts(loaded)) == 0 {
			effort = ""
		}
		program = []string{tool}
	}
	if host != builtInHost && !plainWord(session) {
		return nil, "A session name has no outer spaces, controls or leading '-'."
	}
	if !d.saved {
		squad = ""
	}
	var room *roomTarget
	for index := range d.rooms {
		if d.rooms[index].name == squad {
			room = &d.rooms[index]
			break
		}
	}
	var newSquad *string
	switch {
	case squad == "" || room != nil:
	case plainWord(squad) && utf8.RuneCountInString(squad) <= 64:
		newSquad = &squad
	default:
		return nil, "A new squad name has 1–64 characters, no outer spaces, controls or leading '-'."
	}
	command := []string{loaded.executable, "run"}
	if host == builtInHost {
		command = append(command, "--host", builtInHost)
		session = name
	}
	for _, option := range [][2]string{{"--model", model}, {"--effort", effort}} {
		if option[1] != "" {
			command = append(command, option[0], option[1])
		}
	}
	command = append(append(command, name), program...)
	outer, err := loaded.prepare(host, session, command)
	if err != nil {
		return nil, err.Message
	}
	display := append([]string(nil), command...)
	display[0] = loaded.displayExecutable
	displayOuter, err := loaded.prepare(host, session, display)
	if err != nil {
		return nil, err.Message
	}
	return &memberReview{name: name, host: host, session: session, command: command, outer: outer, room: room, newSquad: newSquad,
		save: d.saved, displayCommand: display, displayOuter: displayOuter}, ""
}

// shellWords splits a command line as the shlex crate does: quotes,
// backslash escapes and `#` comments, never running a shell.
func shellWords(line string) ([]string, bool) {
	var words []string
	var word strings.Builder
	in, started := false, false
	runes := []rune(line)
	for i := 0; i < len(runes); i++ {
		c := runes[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n':
			if in {
				words = append(words, word.String())
				word.Reset()
				in = false
			}
			continue
		case c == '#' && !in:
			for i < len(runes) && runes[i] != '\n' {
				i++
			}
			continue
		}
		in, started = true, true
		switch c {
		case '\\':
			i++
			if i >= len(runes) {
				return nil, false
			}
			if runes[i] != '\n' {
				word.WriteRune(runes[i])
			}
		case '\'':
			i++
			for ; i < len(runes) && runes[i] != '\''; i++ {
				word.WriteRune(runes[i])
			}
			if i >= len(runes) {
				return nil, false
			}
		case '"':
			i++
			for ; i < len(runes) && runes[i] != '"'; i++ {
				if runes[i] == '\\' && i+1 < len(runes) {
					switch next := runes[i+1]; next {
					case '$', '`', '"', '\\':
						word.WriteRune(next)
						i++
						continue
					case '\n':
						i++
						continue
					}
				}
				word.WriteRune(runes[i])
			}
			if i >= len(runes) {
				return nil, false
			}
		default:
			word.WriteRune(c)
		}
	}
	if in {
		words = append(words, word.String())
	}
	_ = started
	return words, true
}
