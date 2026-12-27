//go:build darwin || linux

// Package headless runs a member's agent without a screen: TMT's runner has
// the agent as its child, talks to it over pipes, and lets the board read
// what it does, send it messages and answer what it asks.
package headless

import (
	"context"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

// Agent is the one port between the runner and a provider. An adapter turns
// the provider's own protocol into these calls and events, and keeps nothing
// of its own beside them.
type Agent interface {
	// Open starts a conversation or continues one, and returns its ID.
	Open(ctx context.Context, start Start) (string, error)
	// Send gives the agent a message. The outcome is uncertain when the
	// provider got it and did not say what became of it.
	Send(ctx context.Context, message Message) (Outcome, error)
	// Interrupt ends the running turn. Without one it does nothing.
	Interrupt(ctx context.Context) error
	// Answer resolves one open question, once, and lets the agent know the
	// reason of a refusal in the turn that asked. The event that the question
	// is gone has the answer that went out.
	Answer(ctx context.Context, question string, answer core.FormAnswer) error
	// Events ends with the agent.
	Events() <-chan Event
	// Process is the provider's process, seen when nobody else could have its
	// number. It is not valid when it could not be seen.
	Process() runtime.Incarnation
	// Stop ends the provider and waits for it.
	Stop()
}

// Start says how an agent runs. Each field is named to the provider: what is
// left out would come from its own defaults, or be recorded there.
type Start struct {
	Conversation string `json:"conversation,omitempty"`
	Folder       string `json:"folder,omitempty"`
	Model        string `json:"model,omitempty"`
	Effort       string `json:"effort,omitempty"`
	Sandbox      string `json:"sandbox,omitempty"`
	Reviewer     string `json:"approvalsReviewer,omitempty"`
	Approval     string `json:"approval,omitempty"`
}

// Message is what is said to an agent.
type Message struct {
	ID   string `json:"id"`
	Text string `json:"text"`
	// After waits for the end of the running turn. Without it the message
	// joins that turn. Either way an idle agent starts a turn.
	After bool `json:"after,omitempty"`
}

type Outcome string

const (
	OutcomeAccepted  Outcome = "accepted"
	OutcomeRefused   Outcome = "refused"
	OutcomeUncertain Outcome = "uncertain"
)

type EventKind string

const (
	EventTurnStarted    EventKind = "turnStarted"
	EventTurnEnded      EventKind = "turnEnded"
	EventMessage        EventKind = "message"  // said to the agent
	EventTextPart       EventKind = "textPart" // a piece of a text still being written
	EventText           EventKind = "text"     // the whole text, which replaces its pieces
	EventWork           EventKind = "work"
	EventQuestionOpened EventKind = "questionOpened"
	EventQuestionGone   EventKind = "questionGone"
	EventNotice         EventKind = "notice"
)

// Event is one thing that happened. Cursor rises by one with each.
type Event struct {
	cause  string    // adapter classification, only the current wait is exposed
	Cursor uint64    `json:"cursor"`
	AtMs   uint64    `json:"atMs"`
	Kind   EventKind `json:"kind"`
	// ID ties the events of one text, work, question or turn together.
	ID   string `json:"id,omitempty"`
	Text string `json:"text,omitempty"`
	// State is "running", "done", "failed" or "refused" for work, "done",
	// "failed" or "interrupted" for a turn that ended, and "answered" or "over"
	// for a question that is gone.
	State    string             `json:"state,omitempty"`
	Work     *Work              `json:"work,omitempty"`
	Question *core.ProviderForm `json:"question,omitempty"`
	// Answer is what was said to a question that was answered.
	Answer *Given `json:"answer,omitempty"`

	// The provider identifies the turn and phase of an item. Kept private
	// so a reader cannot supply evidence for a stored reply.
	turn, phase string
}

// Given is an answer in the words of forms.answer.
type Given struct {
	Decision string         `json:"decision,omitempty"` // allow or deny
	Reason   *string        `json:"reason,omitempty"`
	Choices  [][]uint64     `json:"choices,omitempty"`
	Other    []*string      `json:"other,omitempty"`
	Values   map[string]any `json:"values,omitempty"`
}

func given(answer core.FormAnswer) *Given {
	said := &Given{Reason: answer.Reason, Values: answer.Values}
	if answer.Decision != nil {
		said.Decision = map[bool]string{true: "allow", false: "deny"}[*answer.Decision]
	}
	for _, question := range answer.Questions {
		said.Choices, said.Other = append(said.Choices, append([]uint64{}, question.Picks...)), append(said.Other, question.Other)
	}
	return said
}

type Work struct {
	Kind    string                `json:"kind"` // command, files, tool, plan
	Title   string                `json:"title"`
	Command string                `json:"command,omitempty"`
	Output  string                `json:"output,omitempty"`
	Exit    *int                  `json:"exit,omitempty"`
	Files   []core.FormFileChange `json:"files,omitempty"`
	// Cut: too large to show whole.
	Cut bool `json:"cut,omitempty"`
}

var (
	// ErrQuestionGone: answered already, or its turn ended.
	ErrQuestionGone = errors.New("the question is no longer open")
	// ErrAnswerUnfit: the answer has another shape than the question.
	ErrAnswerUnfit = errors.New("the answer does not fit the question")
)
