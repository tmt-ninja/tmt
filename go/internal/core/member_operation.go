package core

import (
	"encoding/json"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MemberOperationKey is the identity metadata key of a member's one durable
// operation: something Core does to the member that takes a while and that
// every board shows alike.
const MemberOperationKey = "member.operation"

// MemberOperationKind names what is done to the member.
type MemberOperationKind string

const MemberRestart MemberOperationKind = "restart"

// MemberOperationState is where an operation is. Every kind uses the same
// states, so a surface draws them once.
type MemberOperationState string

const (
	// OperationWaiting starts once the member's turn ends.
	OperationWaiting MemberOperationState = "waiting"
	// OperationQueued waits for another member's operation.
	OperationQueued MemberOperationState = "queued"
	// OperationHandoff waits for the old agent to write its notes.
	OperationHandoff MemberOperationState = "handoff"
	// OperationStarting stops the old agent and starts the new one.
	OperationStarting MemberOperationState = "starting"
	// OperationNeedsYou runs a new agent that has not reported itself ready.
	OperationNeedsYou MemberOperationState = "needs_you"
	OperationDone     MemberOperationState = "done"
	OperationFailed   MemberOperationState = "failed"
)

// MemberOperation is the record under MemberOperationKey.
type MemberOperation struct {
	ID    string               `json:"id"`
	Kind  MemberOperationKind  `json:"kind"`
	State MemberOperationState `json:"state"`
	// Driver is the agent the member runs afterwards; From is the one it ran.
	Driver DriverName `json:"driver,omitempty"`
	From   DriverName `json:"from,omitempty"`
	Model  string     `json:"model,omitempty"`
	Effort string     `json:"effort,omitempty"`
	// Fresh starts a new conversation from the member's notes.
	Fresh bool `json:"fresh,omitempty"`
	// FreshAsked: the request itself said so. Else Fresh follows from an agent
	// without a conversation, and can end before that agent is stopped.
	FreshAsked bool `json:"freshAsked,omitempty"`
	// Unstarted: the old agent had no conversation yet, so it is asked for no
	// handoff.
	Unstarted bool `json:"unstarted,omitempty"`
	// Blank: nor is there anything else to go on from, so the new agent starts
	// without a first message.
	Blank bool `json:"blank,omitempty"`
	// WhenIdle never stops the member inside a turn, however long it queued.
	WhenIdle bool `json:"whenIdle,omitempty"`
	// Host is HeadlessHost or BuiltinHost when the member runs there
	// afterwards. FromHost is where it ran, when that is another place, and
	// Back says that Host failed and the member returns there.
	Host     string `json:"host,omitempty"`
	FromHost string `json:"fromHost,omitempty"`
	Back     bool   `json:"back,omitempty"`
	// Launched: a start in the new place, or with Back in the old one, may have
	// been asked for.
	Launched bool `json:"launched,omitempty"`
	// Accepted stands for the start options that a person agreed to miss.
	Accepted      string `json:"accepted,omitempty"`
	Reason        string `json:"reason,omitempty"`
	RequestedAtMs uint64 `json:"requestedAtMs"`
	SinceMs       uint64 `json:"sinceMs"`
	// Worker is the process that carries the operation out. Owner is the
	// launcher in the member's own pane, which starts the new agent there; of
	// a move, the launcher that has taken it, wherever that runs.
	// Runtime is the agent that is replaced, then the one that replaced it.
	Worker  *ProcessIncarnation `json:"worker,omitempty"`
	Owner   *ProcessIncarnation `json:"owner,omitempty"`
	Runtime *ProcessIncarnation `json:"runtime,omitempty"`
	// Left is the place where the old agent ended, when the new one could not
	// start there.
	Left string `json:"left,omitempty"`
	// Stopped: the old agent's stop is recorded, so its launcher may go on.
	Stopped bool `json:"stopped,omitempty"`
}

// MemberPlaceKey keeps the place that a moving member had, from before its
// agent is stopped, so that another worker can go on.
const MemberPlaceKey = "member.place"

// MemberPlace is what a start needs to know of that place. It belongs to one
// operation.
type MemberPlace struct {
	Operation string `json:"operation"`
	Host      string `json:"host,omitempty"`
	Socket    string `json:"socket,omitempty"`
	PID       uint64 `json:"pid,omitempty"`
	PaneID    string `json:"pane,omitempty"`
	Folder    string `json:"folder,omitempty"`
}

// Document is the metadata value, false when it cannot be stored.
func (p MemberPlace) Document() (string, bool) {
	encoded, err := json.Marshal(p)
	return string(encoded), err == nil && ValidateMetadataValue(string(encoded)) == nil
}

// ReadMemberPlace is the place kept for one operation, or nil.
func ReadMemberPlace(document, operation string) *MemberPlace {
	var place MemberPlace
	if json.Unmarshal([]byte(document), &place) != nil || place.Operation != operation {
		return nil
	}
	return &place
}

// Working reports a state a worker process carries out.
func (o MemberOperation) Working() bool {
	switch o.State {
	case OperationQueued, OperationHandoff, OperationStarting:
		return true
	}
	return false
}

// Moves reports an operation that takes the member to another place: no
// launcher of the old place may start the new agent there.
func (o MemberOperation) Moves() bool { return o.FromHost != "" }

// Finished reports a state nothing changes any more.
func (o MemberOperation) Finished() bool {
	return o.State == OperationDone || o.State == OperationFailed
}

// Document is the metadata value, false when the record cannot be stored.
func (o MemberOperation) Document() (string, bool) {
	o.Reason = operationReason(o.Reason)
	encoded, err := json.Marshal(o)
	if err != nil || ValidateMetadataValue(string(encoded)) != nil {
		return "", false
	}
	return string(encoded), true
}

// ReadMemberOperation decodes a stored record; nil when there is none or it
// is not one this version understands.
func ReadMemberOperation(document string) *MemberOperation {
	var operation MemberOperation
	if document == "" || json.Unmarshal([]byte(document), &operation) != nil ||
		operation.ID == "" || operation.Kind == "" || operation.State == "" {
		return nil
	}
	return &operation
}

const operationReasonLimit = 320

// operationReason is one plain line that fits its record.
func operationReason(reason string) string {
	reason = strings.Join(strings.FieldsFunc(reason, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}), " ")
	if len(reason) <= operationReasonLimit {
		return reason
	}
	end := operationReasonLimit
	for !utf8.RuneStart(reason[end]) {
		end--
	}
	return reason[:end] + "…"
}
