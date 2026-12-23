package ops

import (
	"fmt"
	"sort"
)

// The board's workspace model (board/workspace/mod.rs, observe.rs): targets,
// the acquired roster and the view's selection. No Core read happens here.

type targetKind int

const (
	TargetDigestAll targetKind = iota
	TargetPool
	TargetLocalTerminals
	TargetSavedTerminal
	TargetHidden
	TargetSquad
	TargetMember
	TargetTerminal
)

// OpsTarget is one workspace row's identity; comparable as a map key.
type OpsTarget struct {
	Kind     targetKind
	Room     string // squad room, or the member's room when HasRoom
	HasRoom  bool
	Identity string
	Terminal string // terminal id, or the saved terminal's name
}

func poolTarget() OpsTarget             { return OpsTarget{Kind: TargetPool} }
func squadTarget(room string) OpsTarget { return OpsTarget{Kind: TargetSquad, Room: room} }
func memberTarget(room *string, identity string) OpsTarget {
	target := OpsTarget{Kind: TargetMember, Identity: identity}
	if room != nil {
		target.Room, target.HasRoom = *room, true
	}
	return target
}

// less is Rust's derived Ord: variant order, then fields, None first.
func (t OpsTarget) less(o OpsTarget) bool {
	if t.Kind != o.Kind {
		return t.Kind < o.Kind
	}
	switch t.Kind {
	case TargetSavedTerminal:
		return t.Terminal < o.Terminal
	case TargetSquad:
		return t.Room < o.Room
	case TargetMember, TargetTerminal:
		if t.HasRoom != o.HasRoom {
			return !t.HasRoom
		}
		if t.Room != o.Room {
			return t.Room < o.Room
		}
		if t.Identity != o.Identity {
			return t.Identity < o.Identity
		}
		return t.Terminal < o.Terminal
	}
	return false
}

// debug is the target's Rust Debug text, as the oracle records selection.
func (t OpsTarget) debug() string {
	room := "None"
	if t.HasRoom {
		room = fmt.Sprintf("Some(%q)", t.Room)
	}
	switch t.Kind {
	case TargetDigestAll:
		return "DigestAll"
	case TargetPool:
		return "Pool"
	case TargetLocalTerminals:
		return "LocalTerminals"
	case TargetSavedTerminal:
		return fmt.Sprintf("SavedTerminal(%q)", t.Terminal)
	case TargetHidden:
		return "Hidden"
	case TargetSquad:
		return fmt.Sprintf("Squad(%q)", t.Room)
	case TargetMember:
		return fmt.Sprintf("Member { room_id: %s, identity_id: %q }", room, t.Identity)
	}
	return fmt.Sprintf("Terminal { room_id: %s, identity_id: %q, terminal_id: %q }", room, t.Identity, t.Terminal)
}

type OpsObservation int

const (
	ObservationComplete OpsObservation = iota
	ObservationStale
	ObservationPartial
	ObservationUnavailable
)

type OpsMember struct {
	ID, Name string
	State    *string
	Waiting  bool
	Presence *bool
	Usage    *uint64
	Activity ObservedActivity
}

type OpsMembershipState struct {
	State    *string
	Waiting  bool
	Rank     *Rank
	IdleOver bool
}

type IdleAlertSetting struct {
	Enabled bool
	AfterMS uint64
}

type OpsSquad struct {
	RoomID, Name string
	Members      []string
	Lead         *string
	// LeadRepair is the command that settles a lead in doubt, and LeadDoubt the
	// word beside it: without rights, or one of two leads.
	LeadRepair, LeadDoubt string
	MemberStates          map[string]OpsMembershipState
	Observation           OpsObservation
	IdleAlert             *IdleAlertSetting
}

type OpsRoster struct {
	Members            map[string]*OpsMember
	Observation        OpsObservation
	Squads             []OpsSquad
	MembershipComplete bool
}

type ShellCounts struct {
	Online, Waiting, Blocked int
	Complete                 bool
}

func (r *OpsRoster) memberIDs() []string {
	ids := make([]string, 0, len(r.Members))
	for id := range r.Members {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func (r *OpsRoster) complete() bool {
	if !r.MembershipComplete || r.Observation != ObservationComplete {
		return false
	}
	for _, squad := range r.Squads {
		if squad.Observation != ObservationComplete {
			return false
		}
	}
	return true
}

// shellCounts are independent identity sets; rooms, when set, limit them.
func (r *OpsRoster) counts(rooms map[string]bool) ShellCounts {
	var admitted map[string]bool
	if rooms != nil {
		admitted = map[string]bool{}
		for _, squad := range r.Squads {
			if rooms[squad.RoomID] {
				for _, id := range squad.Members {
					admitted[id] = true
				}
			}
		}
	}
	admit := func(id string) bool { return admitted == nil || admitted[id] }
	waiting, blocked := map[string]bool{}, map[string]bool{}
	counts := ShellCounts{Complete: r.complete()}
	for _, id := range r.memberIDs() {
		member := r.Members[id]
		if !admit(id) {
			continue
		}
		if member.Waiting {
			waiting[id] = true
		}
		if member.State != nil && *member.State == "blocked" {
			blocked[id] = true
		}
		if member.Presence != nil && *member.Presence {
			counts.Online++
		}
		counts.Complete = counts.Complete && member.Presence != nil
	}
	for _, squad := range r.Squads {
		if rooms != nil && !rooms[squad.RoomID] {
			continue
		}
		listed := map[string]bool{}
		for _, id := range squad.Members {
			listed[id] = true
		}
		for id, state := range squad.MemberStates {
			if !listed[id] || r.Members[id] == nil {
				continue
			}
			if state.Waiting {
				waiting[id] = true
			}
			if state.State != nil && *state.State == "blocked" {
				blocked[id] = true
			}
		}
	}
	counts.Waiting, counts.Blocked = len(waiting), len(blocked)
	return counts
}

// pool is the identities in no squad, known only from a complete read.
func (r *OpsRoster) pool() []*OpsMember {
	settled := func(o OpsObservation) bool { return o == ObservationComplete || o == ObservationStale }
	complete := r.MembershipComplete && settled(r.Observation)
	assigned := map[string]bool{}
	for _, squad := range r.Squads {
		complete = complete && settled(squad.Observation)
		for _, id := range squad.Members {
			assigned[id] = true
		}
	}
	var pool []*OpsMember
	if !complete {
		return pool
	}
	for _, id := range r.memberIDs() {
		if !assigned[id] {
			pool = append(pool, r.Members[id])
		}
	}
	return pool
}

func (r *OpsRoster) contains(target OpsTarget) bool {
	switch target.Kind {
	case TargetPool, TargetDigestAll, TargetHidden:
		return true
	case TargetSquad:
		for _, squad := range r.Squads {
			if squad.RoomID == target.Room {
				return true
			}
		}
	case TargetMember:
		if !target.HasRoom {
			for _, member := range r.pool() {
				if member.ID == target.Identity {
					return true
				}
			}
			return false
		}
		if r.Members[target.Identity] == nil {
			return false
		}
		for _, squad := range r.Squads {
			if squad.RoomID == target.Room && containsString(squad.Members, target.Identity) {
				return true
			}
		}
	}
	return false
}

// OpsWorkspaceSnapshot is the acquired workspace the board paints.
type OpsWorkspaceSnapshot struct {
	notices         []string
	Budgets         []AllowanceBudget
	Roster          OpsRoster
	ShellCounts     ShellCounts
	HiddenCount     int
	HiddenAttention ShellCounts
	Rows            map[OpsTarget]*Object
	Preferences     OpsPreferences
	LabelsPresent   bool
	ReadMarkers     ReadMarkers
	SquadLooks      map[string]Look
	Keys            map[OpsKeyScope]WorkspaceKeys
	Hosts           map[string]map[OpsKeyScope]WorkspaceKeys
	Sections        map[OpsTarget]map[OpsKeyScope]WorkspaceKeys
	ConfigPath      string
	labelSources    []string
	labelProblem    *SquadError
	// Forms are the provider forms open on members; FormsRead is false when
	// the read failed or Core lacks it, FormsStale when they are the last ones
	// read before that.
	Forms      []providerForm
	FormsRead  bool
	FormsStale bool
}

// configure derives counts and the configured keys per scope and host.
func (s *OpsWorkspaceSnapshot) configure(config *Config) *SquadError {
	budgets, problem := config.AllowanceBudgets()
	if problem != nil {
		return problem
	}
	s.notices = config.workspaceNotices()
	s.Budgets = budgets
	s.ShellCounts = s.Roster.counts(nil)
	s.Keys, s.Hosts = map[OpsKeyScope]WorkspaceKeys{}, map[string]map[OpsKeyScope]WorkspaceKeys{}
	s.ConfigPath = config.Path()
	s.labelSources, s.labelProblem = config.labelSources()
	for _, scope := range allKeyScopes {
		keys, err := config.WorkspaceKeys(scope, "", nil)
		if err != nil {
			return err
		}
		s.Keys[scope] = keys
	}
	hosts, err := config.HostBindings()
	if err != nil {
		return err
	}
	for host := range hosts {
		s.Hosts[host] = map[OpsKeyScope]WorkspaceKeys{}
		for _, scope := range allKeyScopes {
			keys, err := config.WorkspaceKeys(scope, host, nil)
			if err != nil {
				return err
			}
			s.Hosts[host][scope] = keys
		}
	}
	preferences, err := config.WorkspacePreferences()
	if err != nil {
		return err
	}
	s.setPreferences(preferences)
	if s.ReadMarkers, err = config.ReadMarkers(); err != nil {
		return err
	}
	return nil
}

func (s *OpsWorkspaceSnapshot) setPreferences(preferences OpsPreferences) {
	s.LabelsPresent = false
	for id := range preferences.Labels.Members {
		s.LabelsPresent = s.LabelsPresent || s.Roster.Members[id] != nil
	}
	s.HiddenCount = 0
	for _, squad := range s.Roster.Squads {
		if preferences.Hidden[squad.RoomID] {
			s.HiddenCount++
		}
	}
	s.HiddenAttention = s.Roster.counts(preferences.Hidden)
	s.Preferences = preferences
}

// OpsVisibility is the session's display scope and hidden-room reveal.
type OpsVisibility struct {
	Scope        []string
	RevealHidden bool
}

// OpsWorkspace is the UI's selection and folding over the snapshot.
type OpsWorkspace struct {
	Selected     *OpsTarget
	Expanded     map[string]bool
	PoolExpanded bool
	Query        string
	Visibility   OpsVisibility
	order        *boardOrder
	// Placements are the saved display orders; FoldedMembers the placed
	// members whose children are folded away.
	Placements    Placements
	FoldedMembers map[OpsTarget]bool
}
