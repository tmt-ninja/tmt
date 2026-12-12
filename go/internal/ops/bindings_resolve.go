package ops

import "sort"

// Binding resolution for one selected occurrence (config/workspace.rs):
// the locations in precedence order, every bindable event and the
// effective action with its authored owner.

// ResolvedBinding is the effective action and its authored write owner,
// kept apart for retired entries.
type ResolvedBinding struct {
	Action   *Action
	Owner    *BindingLocation
	Authored *Action
}

// BindingLocations are the locations for this occurrence, lowest first.
func (c *Config) BindingLocations(row, recipient *Object, squad string) ([]BindingLocation, *SquadError) {
	locations := []BindingLocation{{}}
	if recipient != nil {
		if host, ok := Path(recipient, "pane", "location", "host").(string); ok && validHost(host) {
			locations = append(locations, BindingLocation{Host: host})
		}
	}
	if squad != "" {
		sections, err := c.Sections(squad)
		if err != nil {
			return nil, err
		}
		for index, section := range sections {
			if row != nil && section.Includes(JSONRow{Document: row}) {
				locations = append(locations, BindingLocation{Section: &SectionLocation{Squad: squad, Index: index}})
				break
			}
		}
	}
	return locations, nil
}

// allBindingEvents is action::binding_events: every valid event name.
func allBindingEvents() []string {
	set := map[string]bool{"！": true}
	for _, name := range namedEvents {
		set[name] = true
		set["alt-"+name] = true
	}
	for b := byte('!'); b <= '~'; b++ {
		set[string(b)] = true
		set["alt-"+string(b)] = true
	}
	for n := 1; n <= 12; n++ {
		set["f"+itoa(n)] = true
	}
	for b := byte('a'); b <= 'z'; b++ {
		set["ctrl-"+string(b)] = true
	}
	var events []string
	for event := range set {
		if validEvent(event) {
			events = append(events, event)
		}
	}
	sort.Strings(events)
	return events
}

func (c *Config) bindingsAt(location BindingLocation) (Bindings, *SquadError) {
	switch {
	case location.Section != nil:
		sections, err := c.Sections(location.Section.Squad)
		if err != nil || location.Section.Index >= len(sections) {
			return nil, err
		}
		return sections[location.Section.Index].Bind, nil
	case location.Host == "":
		return c.ConfiguredBindings()
	}
	hosts, err := c.HostBindings()
	if err != nil {
		return nil, err
	}
	return hosts[location.Host], nil
}

// BindingEvents are the catalog events plus every authored one, sorted.
func (c *Config) BindingEvents(locations []BindingLocation) ([]string, *SquadError) {
	set := map[string]bool{}
	for _, event := range allBindingEvents() {
		set[event] = true
	}
	for _, location := range locations {
		bindings, err := c.bindingsAt(location)
		if err != nil {
			return nil, err
		}
		for event := range bindings {
			set[event] = true
		}
	}
	events := make([]string, 0, len(set))
	for event := range set {
		events = append(events, event)
	}
	sort.Strings(events)
	return events, nil
}

// LocationKeys are the effective keys at locations, the same for every event.
func (c *Config) LocationKeys(scope OpsKeyScope, locations []BindingLocation) (WorkspaceKeys, *SquadError) {
	host := ""
	var section Bindings
	for _, location := range locations {
		if location.Host != "" && host == "" {
			host = location.Host
		}
		if location.Section != nil && section == nil {
			bindings, err := c.bindingsAt(location)
			if err != nil {
				return WorkspaceKeys{}, err
			}
			section = bindings
			if section == nil {
				section = Bindings{}
			}
		}
	}
	return c.WorkspaceKeys(scope, host, section)
}

// BindingIn resolves one event over keys from LocationKeys.
func (c *Config) BindingIn(keys WorkspaceKeys, locations []BindingLocation, event string, factory Bindings) (ResolvedBinding, *SquadError) {
	var resolved ResolvedBinding
	for index := range locations {
		action, err := c.bindingAt(locations[index], event)
		if err != nil {
			return ResolvedBinding{}, err
		}
		if action != nil {
			resolved.Owner, resolved.Authored = &locations[index], action
		}
	}
	if resolved.Owner == nil || keys.Sources[event] == "workspace default" {
		resolved.Action = factory[event]
		if resolved.Action == nil {
			resolved.Action = keys.Bindings[event]
		}
	} else {
		resolved.Action = keys.Bindings[event]
	}
	return resolved, nil
}

// Binding resolves one event at locations.
func (c *Config) Binding(scope OpsKeyScope, locations []BindingLocation, event string, factory Bindings) (ResolvedBinding, *SquadError) {
	keys, err := c.LocationKeys(scope, locations)
	if err != nil {
		return ResolvedBinding{}, err
	}
	return c.BindingIn(keys, locations, event, factory)
}
