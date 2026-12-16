package ops

import (
	"fmt"
	"strings"
	"unicode"
)

// A row action keeps the reviewed UUIDs and names, including the note
// destination. Re-resolving the squad must never silently redirect a write.
type rowRecipient struct {
	target                     OpsTarget
	squad, name, actor, sender string
	to, recipient              string
	lead                       bool
}

type statusPreview struct {
	keys [2]string
	raw  [2]*string
}

func (r rowRecipient) read(core *Core) (*statusPreview, *SquadError) {
	actor, _, err := ResolveYou(core)
	if err != nil {
		return nil, err
	}
	if actor == nil || actor.ID != r.actor || actor.Name != r.sender {
		return nil, refusedAction("Sender changed. Reopen the action.")
	}
	squad, err := ResolveSquad(core, &r.squad)
	if err != nil {
		return nil, err
	}
	if squad.RoomID != r.target.Room {
		return nil, refusedAction("Squad room changed. Reopen the action.")
	}
	members, _, err := squad.RosterSnapshot(core, false)
	if err != nil {
		return nil, err
	}
	var found *Member
	recipient := r.recipient == ""
	for _, m := range members {
		if m.ID == r.target.Identity && m.Name == r.name {
			found = m
		}
		if m.ID == r.recipient && m.Name == r.to && (!r.lead || m.IsLead()) {
			recipient = true
		}
	}
	if found == nil || !recipient {
		return nil, refusedAction("Member or note recipient changed. Reopen the action.")
	}
	p := &statusPreview{}
	for i, field := range []string{"pending", "state"} {
		key, err := squad.Key(field)
		if err != nil {
			return nil, err
		}
		p.keys[i] = key
		if value, ok := found.Fields[field]; ok {
			p.raw[i] = &value
		}
	}
	return p, nil
}

type statusEdit struct {
	rowRecipient
	preview        statusPreview
	clear, replace bool
	state, reason  string
}

func validStatusValue(v string) bool {
	return v != "" && len(v) <= 1024 && strings.IndexFunc(v, unicode.IsControl) < 0
}

func (s statusEdit) changes() ([]any, string, *SquadError) {
	var changes []any
	var lines []string
	for i, selected := range []bool{s.clear, s.replace} {
		if !selected {
			continue
		}
		var expect any = "absent"
		old := "(absent)"
		current := s.preview.raw[i]
		if current != nil {
			if !validStatusValue(*current) {
				return nil, "", refusedAction("Unsupported raw metadata value. Nothing applied.")
			}
			old = *current
			expect = Obj("value", old)
		}
		var then any = "remove"
		if i == 0 {
			if current != nil {
				lines = append(lines, "pending: "+old+" → (empty)")
			}
		} else {
			if !validStatusValue(s.state) {
				return nil, "", refusedAction("Replacement state needs 1–1024 UTF-8 bytes without control characters.")
			}
			then = Obj("set", s.state)
			if current == nil || old != s.state {
				lines = append(lines, "state: "+old+" → "+s.state)
			}
		}
		changes = append(changes, Obj("key", s.preview.keys[i], "expect", expect, "then", then))
	}
	if len(lines) == 0 {
		return nil, "", refusedAction("Choose Clear pending or a different state. Nothing applied.")
	}
	return changes, fmt.Sprintf("%s updated board status for %s/%s\n%s\nReason: %s", s.sender, s.squad, s.name, strings.Join(lines, "\n"), strings.TrimSpace(s.reason)), nil
}

type statusOutcome struct {
	conflict, unknown bool
	refreshed         *statusPreview
	// Only a confirmed metadata write creates a retained notification.
	intent  *dispatchIntent
	message string
}

func (s statusEdit) context(core *Core) (*Config, *SquadError) {
	config, err := LoadConfig(core)
	if err != nil {
		return nil, err
	}
	current, err := s.read(core)
	if err != nil {
		return nil, err
	}
	if current.keys != s.preview.keys {
		return nil, refusedAction("Metadata namespace changed. Reopen the action.")
	}
	return config, nil
}

func (s statusEdit) apply(core *Core) statusOutcome {
	changes, text, err := s.changes()
	if err != nil {
		return statusOutcome{message: err.Message}
	}
	config, err := s.context(core)
	if err != nil {
		return statusOutcome{message: err.Message}
	}
	intent, err := newDispatchIntent(s.actor, []leadRecipient{{s.squad, s.target.Identity, s.name}}, "announcement", s.target.Room, text)
	if err != nil {
		return statusOutcome{message: err.Message}
	}
	result, err := core.API("identity.meta.apply", Obj("identityId", s.target.Identity, "changes", changes))
	unknown := statusOutcome{unknown: true, message: "Apply outcome unknown. No notification sent. Inspect metadata before reopening."}
	if err != nil {
		switch err.Code {
		case "METADATA_CONFLICT":
			current, ok := err.Current.(*Object)
			if !ok || current.Len() == 0 {
				return unknown
			}
			for _, key := range current.Keys() {
				_, isText := Str(current.Get(key))
				if !(s.clear && key == s.preview.keys[0] || s.replace && key == s.preview.keys[1]) || current.Get(key) != nil && !isText {
					return unknown
				}
			}
			latest, err := s.read(core)
			if err != nil {
				return statusOutcome{conflict: true, message: "Conflict. Preview refresh failed. Reopen before applying. " + err.Message}
			}
			return statusOutcome{conflict: true, refreshed: latest, message: "Selected values changed. Review the refreshed preview and select fields again."}
		case "SQUAD_CORE_UNAVAILABLE", "API_UNAVAILABLE", "STORAGE_UNAVAILABLE":
			return unknown
		default:
			return statusOutcome{message: err.Message}
		}
	}
	if Path(result, "identityId") != s.target.Identity || Path(result, "changed") != true {
		return unknown
	}
	return notifyStatus(core, config, intent)
}

func notifyStatus(core *Core, config *Config, intent *dispatchIntent) statusOutcome {
	text, _, _, err := intent.submit(core, config)
	if err != nil {
		text = "Status updated. Notification failed. " + err.Message
	} else if !intent.queued {
		text = "Status updated. Recipient unavailable. Notification acceptance is settled."
	} else {
		text = "Status updated. " + text
	}
	return statusOutcome{intent: intent, message: text}
}

func (s statusEdit) retry(core *Core, intent dispatchIntent) statusOutcome {
	config, err := s.context(core)
	if err != nil {
		return statusOutcome{intent: &intent, message: "Status remains applied. " + err.Message}
	}
	return notifyStatus(core, config, &intent)
}
