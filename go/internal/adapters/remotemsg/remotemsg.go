package remotemsg

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/extcmd"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Protocol is the message protocol this package speaks; an installed Remote
// must declare it.
const Protocol = 1

const maxOutputBytes = 64 * 1024

// Message is one prepared request. ReplyReceipt is the request's normal
// receipt: Remote keeps it locally to submit the peer's final with reply, and
// never sends it to the peer or logs it.
type Message struct {
	Remote string
	// RequestUUID is the bare UUID of the request, without its req_ prefix.
	RequestUUID    string
	CreatedAtMs    uint64
	FromID         string
	FromName       string
	TargetID       *string // set when the target was named by UUID; TargetName is then the expected name
	TargetName     string
	Text           string
	ReplyRequestID string
	ReplyReceipt   string
}

// OutcomeKind is what is known about delivery once the command has ended.
type OutcomeKind uint8

const (
	// Sent is stored in the peer's inbox; not yet delivered to its agent.
	Sent OutcomeKind = iota + 1
	// Held is held for the peer owner's approval.
	Held
	// Refused was refused before any effect.
	Refused
	// Unconfirmed may have been processed by the peer. Never resend.
	Unconfirmed
	// Unavailable has no route; nothing was delivered.
	Unavailable
	// NotSent is an error Remote reported before any effect, or a refused start.
	NotSent
	// Unknown may have been sent: Remote timed out, died, or gave no valid answer.
	Unknown
)

// Outcome carries Reason for Refused, Unconfirmed and Unavailable, Code for
// NotSent, and Detail for Unknown.
type Outcome struct {
	Kind   OutcomeKind
	Reason *string
	Code   string
	Detail string
}

type wire struct {
	Version     uint8  `json:"version"`
	Remote      string `json:"remote"`
	RequestID   string `json:"requestId"`
	CreatedAtMs uint64 `json:"createdAtMs"`
	From        party  `json:"from"`
	Target      target `json:"target"`
	Message     string `json:"message"`
	Reply       reply  `json:"reply"`
}

type party struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type target struct {
	ID   *string `json:"id,omitzero"`
	Name string  `json:"name"`
}

type reply struct {
	RequestID string `json:"requestId"`
	Receipt   string `json:"receipt"`
}

// Send runs program message --json with the request on stdin and classifies
// how it ended. A nonzero exit with Remote's error envelope is the only proof
// nothing was sent besides a refused start.
func Send(ctx context.Context, runner ports.Process, program string, root home.Root, m Message, budget time.Duration) Outcome {
	input, err := json.Marshal(wire{
		Version: Protocol, Remote: m.Remote, RequestID: m.RequestUUID, CreatedAtMs: m.CreatedAtMs,
		From:    party{ID: m.FromID, Name: m.FromName},
		Target:  target{ID: m.TargetID, Name: m.TargetName},
		Message: m.Text,
		Reply:   reply{RequestID: m.ReplyRequestID, Receipt: m.ReplyReceipt},
	})
	if err != nil {
		return Outcome{Kind: NotSent, Code: "REMOTE_MESSAGE_INVALID"}
	}
	env, err := extcmd.Environment(root)
	if err != nil {
		return Outcome{Kind: NotSent, Code: "REMOTE_UNAVAILABLE"}
	}
	result, err := runner.Run(ctx, ports.ProcessSpec{
		Path: program, Args: []string{"message", "--json"}, Env: env, Stdin: input,
		Timeout: budget, MaxOut: maxOutputBytes,
	})
	switch {
	case errors.Is(err, process.ErrChildNotStarted):
		return Outcome{Kind: NotSent, Code: "REMOTE_UNAVAILABLE"}
	case errors.Is(err, context.DeadlineExceeded):
		return Outcome{Kind: Unknown, Detail: "Remote did not answer in time"}
	case err != nil:
		return Outcome{Kind: Unknown, Detail: "Remote's answer could not be read"}
	case result.ExitCode != 0:
		var envelope struct {
			Error *struct {
				Code *string `json:"code"`
			} `json:"error"`
		}
		if json.Unmarshal(result.Stdout, &envelope) == nil && envelope.Error != nil &&
			envelope.Error.Code != nil && fixed(*envelope.Error.Code) {
			return Outcome{Kind: NotSent, Code: *envelope.Error.Code}
		}
		return Outcome{Kind: Unknown, Detail: "Remote exited without a valid answer"}
	}
	return classify(m, result.Stdout)
}

func classify(m Message, stdout []byte) Outcome {
	unknown := Outcome{Kind: Unknown, Detail: "Remote gave no valid answer"}
	var answer struct {
		Version *uint64 `json:"version"`
		State   *string `json:"state"`
		Remote  *string `json:"remote"`
		Reason  *string `json:"reason"`
	}
	if json.Unmarshal(stdout, &answer) != nil || answer.Version == nil || answer.State == nil || answer.Remote == nil {
		return unknown
	}
	if *answer.Version != Protocol || *answer.Remote != m.Remote {
		return unknown
	}
	reason := answer.Reason
	if reason != nil && !fixed(*reason) {
		reason = nil
	}
	switch *answer.State {
	case "sent":
		return Outcome{Kind: Sent}
	case "held":
		return Outcome{Kind: Held}
	case "refused":
		return Outcome{Kind: Refused, Reason: reason}
	case "unconfirmed":
		return Outcome{Kind: Unconfirmed, Reason: reason}
	case "unavailable":
		return Outcome{Kind: Unavailable, Reason: reason}
	}
	return unknown
}

// fixed accepts a fixed Remote code, not text: only these are ever shown or
// recorded.
func fixed(value string) bool {
	if len(value) < 1 || len(value) > 64 {
		return false
	}
	for i := range len(value) {
		c := value[i]
		if !(c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}
