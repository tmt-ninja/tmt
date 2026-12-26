package ops

import (
	"sort"
	"strconv"
	"strings"
)

// Aggregate tabs for `ls --tab` (tab_view.rs): leads, all and user tabs
// built from every squad's roster document.

type projectedRow struct {
	value   *Object
	numbers map[string]float64
	rank    Rank
}

func (r *projectedRow) Value(field string) (string, bool) { return JSONRow{r.value}.Value(field) }

func (r *projectedRow) compare(key SortKey, other *projectedRow) int {
	number := func(row *projectedRow) *float64 {
		if n, ok := row.numbers[key.Field]; ok {
			return &n
		}
		return nil
	}
	return compareValues(key, r, other, [2]*float64{number(r), number(other)}, [2]Rank{r.rank, other.rank})
}

type acquired struct {
	active    map[string]bool
	documents map[string]*Object
	// rooms are each squad's room read with its roster.
	rooms    map[string]any
	rows     map[string][]*projectedRow
	failures []any
	// inboxWhole: the inbox was read, and its window held all of it.
	inboxWhole bool
}

func tabRows(key string) Rows {
	if key == tabAll {
		return overviewRows()
	}
	rows := leadsRows()
	if _, user := userTabName(key); user {
		rows.Columns[1].Title = "MEMBER"
	}
	return rows
}

func tabLabel(key string) string {
	if name, ok := userTabName(key); ok {
		return name
	}
	return strings.TrimPrefix(key, "@")
}

// tabKey resolves leads, all, or a configured tab (tab:<name> or <name>).
func tabKey(config *Config, name string) (string, *SquadError) {
	switch name {
	case "leads":
		return tabLeads, nil
	case "all":
		return tabAll, nil
	}
	name = strings.TrimPrefix(name, "tab:")
	tabs, err := config.Tabs()
	if err != nil {
		return "", err
	}
	for _, tab := range tabs.User {
		if tab.Name == name {
			return userTabKey(name), nil
		}
	}
	return "", newError("SQUAD_TAB_NOT_FOUND", "Tab '"+name+"' does not exist.")
}

// arrangeTabs is tabs.rs arrange: pinned tabs, then order, squads, built-ins and user tabs.
func arrangeTabs(squads []string, tabs Tabs) ([]string, int) {
	var users []string
	for _, tab := range tabs.User {
		users = append(users, userTabKey(tab.Name))
	}
	exists := func(key string) bool {
		return builtinTab(key) || containsString(users, key) || containsString(squads, key)
	}
	var keys []string
	for _, key := range tabs.Pin {
		if exists(key) && !containsString(tabs.Hide, key) {
			keys = append(keys, key)
		}
	}
	pinned := len(keys)
	var rest []string
	for _, key := range tabs.Order {
		if exists(key) {
			rest = append(rest, key)
		}
	}
	rest = append(append(append(rest, squads...), tabLeads, tabAll), users...)
	for _, key := range rest {
		if !containsString(keys, key) && !containsString(tabs.Hide, key) {
			keys = append(keys, key)
		}
	}
	return keys, pinned
}

func inTabOrder(tabs []string, documents map[string]*Object) []string {
	var order []string
	for _, key := range tabs {
		if _, ok := documents[key]; ok {
			order = append(order, key)
		}
	}
	for _, key := range sortedKeys(documents) {
		if !containsString(tabs, key) {
			order = append(order, key)
		}
	}
	return order
}

func jsonRows(rows []any) []JSONRow {
	out := make([]JSONRow, len(rows))
	for i, row := range rows {
		out[i] = JSONRow{row}
	}
	return out
}

func plainSections(rows []any) []any {
	return shapeSections(jsonRows(rows), nil, func(SortKey, JSONRow, JSONRow) int { return 0 }, func(r JSONRow) any { return r.Document })
}

func leadsDocument(tabs []string, documents map[string]*Object) *Object {
	var rows []any
	for _, name := range inTabOrder(tabs, documents) {
		lead, ok := Path(documents[name], "squad", "lead").(*Object)
		if !ok {
			continue
		}
		lead = mustClone(lead)
		lead.Set("squad", name)
		setField(lead, "squad", name)
		rows = append(rows, lead)
	}
	return Obj("squad", Obj("name", "leads", "lead", nil), "sections", plainSections(rows))
}

func setField(row *Object, field string, value any) {
	fields, ok := row.Get("fields").(*Object)
	if !ok {
		fields = Obj()
		row.Set("fields", fields)
	}
	fields.Set(field, value)
}

// mustClone deep-copies a JSON value so projections never alias documents.
func mustClone(value *Object) *Object {
	copied, _ := Decode([]byte(Encode(value)))
	return copied.(*Object)
}

func allDocument(tabs []string, documents map[string]*Object, attention map[string]Attention) *Object {
	var rows []any
	for _, name := range inTabOrder(tabs, documents) {
		document := documents[name]
		var lead any
		if text, ok := Str(Path(document, "squad", "lead", "name")); ok {
			lead = text
		}
		names := map[string]bool{}
		sections, _ := Arr(document.Get("sections"))
		for _, section := range sections {
			rows, _ := Arr(Path(section, "rows"))
			for _, row := range rows {
				if name, ok := Str(Path(row, "name")); ok {
					names[name] = true
				}
			}
		}
		a := attention[name]
		rows = append(rows, Obj("name", name, "squad", name, "state", a.State(), "fields", Obj(
			"squad", name, "lead", lead, "members", strconv.Itoa(len(names)),
			"waiting", strconv.Itoa(a.Waiting), "blocked", strconv.Itoa(a.Blocked))))
	}
	return Obj("squad", Obj("name", "all", "lead", nil), "sections", plainSections(rows))
}

func tabAttention(documents map[string]*Object) map[string]Attention {
	attention := map[string]Attention{}
	var all Attention
	for name, document := range documents {
		a := attentionOf(document)
		attention[name] = a
		all.Waiting += a.Waiting
		all.Blocked += a.Blocked
	}
	attention[tabLeads] = attentionOf(leadsDocument(nil, documents))
	attention[tabAll] = all
	return attention
}

func userDocument(tab UserTab, order []string, got *acquired) *Object {
	var rows []*projectedRow
	for _, name := range inTabOrder(order, got.documents) {
		for _, row := range got.rows[name] {
			if tab.Selection.Includes(row) {
				rows = append(rows, row)
			}
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		for _, key := range tab.Selection.Sort {
			if order := rows[i].compare(key, rows[j]); order != 0 {
				return order < 0
			}
		}
		return false
	})
	sections := shapeSections(rows, tab.Sections, func(key SortKey, a, b *projectedRow) int { return a.compare(key, b) },
		func(r *projectedRow) any { return mustClone(r.value) })
	return Obj("squad", Obj("name", tab.Name, "lead", nil), "sections", sections)
}

func (got *acquired) attention(config *Config, order []string) map[string]Attention {
	attention := tabAttention(got.documents)
	if settings, err := config.Tabs(); err == nil {
		for _, tab := range settings.User {
			attention[userTabKey(tab.Name)] = attentionOf(userDocument(tab, order, got))
		}
	}
	return attention
}

func projectRows(squad string, flat *Object, members []*Member, states *States) []*projectedRow {
	seen := map[string]bool{}
	var candidates []any
	candidates = append(candidates, Path(flat, "squad", "lead"))
	sections, _ := Arr(flat.Get("sections"))
	for _, section := range sections {
		rows, _ := Arr(Path(section, "rows"))
		candidates = append(candidates, rows...)
	}
	var out []*projectedRow
	for _, candidate := range candidates {
		row, ok := candidate.(*Object)
		if !ok {
			continue
		}
		id, ok := Str(row.Get("id"))
		if !ok || seen[id] {
			continue
		}
		seen[id] = true
		value := mustClone(row)
		value.Set("squad", squad)
		setField(value, "squad", squad)
		numbers := map[string]float64{}
		for _, member := range members {
			if member.ID == id {
				numbers = cloneMap(member.Numbers)
				break
			}
		}
		var rank Rank
		if state, ok := (JSONRow{value}).Value("state"); ok {
			rank = states.Rank(&state)
		} else {
			rank = states.Rank(nil)
		}
		out = append(out, &projectedRow{value: value, numbers: numbers, rank: rank})
	}
	return out
}

// rosterDocuments is tab_view.rs roster_documents (no staleness observation).
func rosterDocuments(core *Core, config *Config, squads []Squad, me *Me, listed any) *acquired {
	return rosterDocumentsWith(core, config, squads, me, listed, false, listed)
}

// homeSources: Home observes raw member content through the staleness
// owner, without notes, room history, presence or provider commands.
func homeSources(core *Core, config *Config, squads []Squad, me *Me, idleSource any) *acquired {
	return rosterDocumentsWith(core, config, squads, me, nil, true, idleSource)
}

func rosterDocumentsWith(core *Core, config *Config, squads []Squad, me *Me, listed any, observe bool, idleSource any) *acquired {
	got := &acquired{active: map[string]bool{}, documents: map[string]*Object{}, rooms: map[string]any{}, rows: map[string][]*projectedRow{}}
	if len(squads) == 0 {
		return got
	}
	failure := func(source string, squad *string, err *SquadError) {
		item := err.document()
		item.Set("source", source)
		if squad != nil {
			item.Set("squad", *squad)
		}
		got.failures = append(got.failures, item)
	}
	var inbox *Window
	if me != nil {
		var err *SquadError
		if inbox, err = Inbox(core, me.ID); err != nil {
			failure("inbox", nil, err)
		}
		got.inboxWhole = err == nil && inbox.Complete
	}
	idleWaiting := waitingFromInbox(me != nil, inbox)
	var sleeping map[string]bool
	now := nowMS()
	for i := range squads {
		squad := &squads[i]
		var room any
		document, rows, active, err := func() (*Object, []*projectedRow, []string, *SquadError) {
			layout, err := config.Layout(squad.Name)
			if err != nil {
				return nil, nil, nil, err
			}
			states, err := config.States(squad.Name)
			if err != nil {
				return nil, nil, nil, err
			}
			sections, err := config.Sections(squad.Name)
			if err != nil {
				return nil, nil, nil, err
			}
			rowLayout, err := config.Rows(squad.Name)
			if err != nil {
				return nil, nil, nil, err
			}
			// Lock before the same roster read: a concurrent observer cannot
			// publish an older member snapshot over a newer one.
			var observer *StalenessObserver
			if observe {
				reminders, err := config.Reminders(squad.Name)
				if err != nil {
					return nil, nil, nil, err
				}
				observer = BeginStaleness(config.Path(), squad, reminders)
				defer observer.Close()
			}
			members, shown, err := squad.RosterSnapshot(core, rowLayout.ReadsMetadata())
			if err != nil {
				return nil, nil, nil, err
			}
			room = shown
			if listed != nil {
				joinPresence(members, listed)
			}
			var active []string
			for _, member := range members {
				active = append(active, member.ID)
			}
			providers, err := config.Providers(squad.Name)
			if err != nil {
				return nil, nil, nil, err
			}
			cached := LoadProviderCache(squad.Name)
			// Raw task/state are recorded before provider and column projection.
			var ages *StalenessSnapshot
			if observer != nil {
				ages = observer.Record(members, providers, cached, nil, nil, nowMS())
			}
			ApplyProviders(providers, members, cached)
			idle, err := config.IdleAlert(squad.Name)
			if err != nil {
				return nil, nil, nil, err
			}
			overs := map[string]idleOver{}
			if idleSource != nil {
				seen := cloneMembers(members)
				joinPresence(seen, idleSource)
				asleep := map[string]bool{}
				if idle.Enabled {
					if sleeping == nil {
						sleeping = sleepingMembers(core, now)
					}
					asleep = sleeping
				}
				overs = idleOvers(seen, idle, now, asleep, idleWaiting)
			}
			applySources(&rowLayout, members, nowMS())
			applyColors(&rowLayout, states, members)
			document := preparedDocument(squad, layout, states, sections, cloneMembers(members))
			annotateIdle(document, idle, overs)
			sortMembers(members, layout, states)
			sort.SliceStable(members, func(i, j int) bool { return members[i].IsLead() && !members[j].IsLead() })
			flatRows := shapeSections(members, nil, func(SortKey, *Member, *Member) int { return 0 }, func(m *Member) any { return MemberRow(m) })
			flat := Obj("squad", Obj("lead", nil), "sections", flatRows)
			annotateIdle(flat, idle, overs)
			if inbox != nil {
				empty := &Window{Complete: true}
				applyRequests(document, squad.Name, me.ID, empty, inbox)
				applyRequests(flat, squad.Name, me.ID, empty, inbox)
			}
			// Ages decorate only the board's member projection, never the source document.
			if ages != nil {
				ages.Apply(flat)
			}
			return document, projectRows(squad.Name, flat, members, states), active, nil
		}()
		if err != nil {
			name := squad.Name
			failure("squad", &name, err)
			continue
		}
		for _, id := range active {
			got.active[id] = true
		}
		got.documents[squad.Name] = document
		got.rows[squad.Name] = rows
		got.rooms[squad.Name] = room
	}
	return got
}

// TabDocument is `ls --tab`: one aggregate tab over every squad.
func TabDocument(core *Core, config *Config, name string) (*Object, *SquadError) {
	key, err := tabKey(config, name)
	if err != nil {
		return nil, err
	}
	squads, err := ListSquads(core)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, squad := range squads {
		names = append(names, squad.Name)
	}
	settings, err := config.Tabs()
	if err != nil {
		return nil, err
	}
	tabs, _ := arrangeTabs(names, settings)
	me, source, err := ResolveYou(core)
	if err != nil {
		return nil, err
	}
	var user *UserTab
	if userName, ok := userTabName(key); ok {
		for i := range settings.User {
			if settings.User[i].Name == userName {
				user = &settings.User[i]
			}
		}
	}
	if !builtinTab(key) && user == nil {
		return nil, newError("SQUAD_TAB_NOT_FOUND", "Unknown tab key.")
	}
	var listed any
	if key != tabAll {
		if listed, err = core.JSON("ls"); err != nil {
			return nil, err
		}
	}
	got := rosterDocuments(core, config, squads, me, listed)
	var values []*Object
	for _, name := range sortedKeys(got.documents) {
		values = append(values, got.documents[name])
	}
	for _, name := range sortedKeys(got.rows) {
		for _, row := range got.rows[name] {
			values = append(values, row.value)
		}
	}
	EnrichDigest(core, values, got.active)
	attention := got.attention(config, tabs)
	rows := tabRows(key)
	var document *Object
	switch key {
	case tabLeads:
		document = leadsDocument(tabs, got.documents)
	case tabAll:
		document = allDocument(tabs, got.documents, attention)
	default:
		document = userDocument(*user, tabs, got)
	}
	document.Set("tab", tabLabel(key))
	if len(got.failures) > 0 {
		document.Set("partial", true)
		document.Set("failures", got.failures)
	}
	grid := rows.Value()
	document.Set("columns", grid.Get("columns"))
	document.Set("lines", grid.Get("lines"))
	document.Get("squad").(*Object).Set("attention", attention[key].Document())
	document.Set("you", youDocument(me, source))
	return document, nil
}
