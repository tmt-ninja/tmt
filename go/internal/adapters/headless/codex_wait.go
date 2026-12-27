//go:build darwin || linux

package headless

import (
	"encoding/json"
	"os"
	"slices"
	"time"
)

// Codex 0.180.0 uses both unit and externally tagged error variants.
// A retry alone says nothing about the network.
func (e *wireError) explain(retry bool) (string, string) {
	var code string
	if json.Unmarshal(e.Info, &code) != nil {
		var tagged map[string]json.RawMessage
		if json.Unmarshal(e.Info, &tagged) == nil && len(tagged) == 1 {
			for key := range tagged {
				code = key
			}
		}
	}
	switch code {
	case "contextWindowExceeded":
		return "contextFull", "The conversation is full"
	case "unauthorized":
		return "signedOut", "Codex needs authentication. Sign in from a terminal."
	case "sessionBudgetExceeded", "usageLimitExceeded", "apiKeySpendLimitExceeded", "projectSpendLimitExceeded", "organizationSpendLimitExceeded", "gatewaySpendLimitExceeded", "rateLimitExceeded":
		return "usageLimit", usageLine
	case "httpConnectionFailed", "responseStreamConnectionFailed", "responseStreamDisconnected", "responseTooManyFailedAttempts":
		if retry {
			return "network", "No connection to Codex, it tries again"
		}
		return "network", "No connection to Codex"
	}
	if retry {
		return "retrying", "Codex is retrying. " + plain(e.Message)
	}
	return "failed", e.Message
}

const usageLine = "Codex reached its usage limit"

type limitWindow struct {
	Used     float64 `json:"usedPercent"`
	ResetsAt int64   `json:"resetsAt"`
}

// A reset for a different window says nothing about the exhausted one.
func usageWait(primary, secondary limitWindow) string {
	var reset int64
	for _, w := range []limitWindow{primary, secondary} {
		if w.Used >= 100 {
			if w.ResetsAt <= 0 {
				return usageLine
			}
			reset = max(reset, w.ResetsAt)
		}
	}
	if reset == 0 {
		return usageLine
	}
	return usageLine + " · resets " + time.Unix(reset, 0).Local().Format("Jan 2 15:04")
}

type codexStatus struct {
	Thread                                        string `json:"threadId"`
	Name, Status, FailureReason, Message, Summary string
	AuthMode                                      json.RawMessage
	Success                                       *bool
	RateLimits                                    struct {
		Primary, Secondary   limitWindow
		SpendControlReached  bool
		RateLimitReachedType *string
		LimitID              string
	}
}

// status handles notifications whose error field may be text, unlike a turn error.
func (c *Codex) status(m wireMessage) {
	var n codexStatus
	if json.Unmarshal(m.Params, &n) != nil || c.ofHelper(n.Thread) {
		return
	}
	id, kind, line := "", "", ""
	switch m.Method {
	case "mcpServer/startupStatus/updated", "mcpServer/oauthLogin/completed":
		id = "mcp/" + plain(n.Name)
		switch {
		case n.Status == "ready" || n.Success != nil && *n.Success:
			kind = "resolved"
		case n.FailureReason == "reauthenticationRequired" || n.Success != nil:
			kind, line = "mcpSignIn", "MCP server "+n.Name+" needs your sign-in"
		case n.Status == "failed" || n.Status == "cancelled":
			kind, line = "mcpFailed", "MCP server "+n.Name+" did not start, its tools are missing"
		}
	case "account/updated", "account/login/completed":
		id = "account"
		if string(n.AuthMode) == "null" {
			kind, line = "signedOut", "Codex is signed out"
		} else if n.Success != nil && !*n.Success {
			kind, line = "signedOut", "Codex sign-in failed"
		} else if n.AuthMode != nil || n.Success != nil {
			kind = "resolved"
		}
	case "account/rateLimits/updated":
		limits := n.RateLimits
		id = "limit/" + plain(limits.LimitID)
		if limits.Primary.Used >= 100 || limits.Secondary.Used >= 100 || limits.SpendControlReached || limits.RateLimitReachedType != nil {
			kind, line = "usageLimit", usageWait(limits.Primary, limits.Secondary)
		} else {
			kind = "resolved"
		}
	case "modelProvider/authRecoveryStarted":
		id, kind, line = "auth", "retrying", "Codex is renewing its credentials."
	case "modelProvider/authRecoveryCompleted":
		id, kind = "auth", "resolved"
	case "warning", "guardianWarning", "configWarning", "deprecationNotice":
		kind, line = "notice", n.Message
		if line == "" {
			line = n.Summary
		}
	}
	if kind != "" {
		c.emit(Event{Kind: EventNotice, ID: id, cause: kind, Text: plain(line)})
	}
}

// Only Codex decides an automatic review. A request passed on to a person
// still comes through ask, with its own answer and lifetime.
func (c *Codex) reviewStatus(m wireMessage) {
	var n struct {
		ThreadID, TurnID, ReviewID string
		Review                     struct{ Status, Rationale string }
	}
	if json.Unmarshal(m.Params, &n) != nil || n.ThreadID == "" || n.TurnID == "" {
		return
	}
	c.mu.Lock()
	current := n.ThreadID == c.thread && n.TurnID == c.turn
	c.mu.Unlock()
	if !current {
		return
	}
	e := Event{Kind: EventNotice, ID: "review/" + n.ReviewID, cause: "review", Text: "Codex is reviewing this action."}
	switch m.Method {
	case "autoApprovalReview/strictReviewRequired":
		e.ID = ""
		e.Text = "Codex requires a stricter review."
	case "item/autoApprovalReview/started":
		if n.ReviewID == "" {
			return
		}
	case "item/autoApprovalReview/completed":
		if n.ReviewID == "" {
			return
		}
		e.State = n.Review.Status
		switch n.Review.Status {
		case "approved":
			e.cause = "resolved"
			e.Text = "Codex approved the action."
		case "denied", "timedOut", "aborted":
			e.cause = "reviewStopped"
			e.Text = map[string]string{"denied": "Codex refused the action.", "timedOut": "The automatic review timed out.", "aborted": "The automatic review stopped."}[n.Review.Status]
			if why := plain(n.Review.Rationale); why != "" {
				e.Text += " " + why
			}
		default:
			return
		}
	}
	c.emit(e)
}

// There is no upgrade notification. Compare the installed executable with
// the one launched, without invoking a replacement.
func (c *Codex) changedExecutable() bool {
	if c.installed == nil || time.Now().Before(c.nextCheck) {
		return false
	}
	c.nextCheck = time.Now().Add(5 * time.Second)
	now, err := os.Stat(c.child.Path)
	if err != nil || os.SameFile(c.installed, now) && c.installed.ModTime() == now.ModTime() {
		return false
	}
	c.installed = now
	return true
}

// A resumed thread can report a wait before any form reaches this runner.
// Only actual open forms can offer an answer action.
func (c *Codex) threadStatus(m wireMessage) {
	var n struct {
		Thread string `json:"threadId"`
		Status struct {
			Type        string
			ActiveFlags []string
		}
	}
	if json.Unmarshal(m.Params, &n) != nil || c.ofHelper(n.Thread) {
		return
	}
	event := Event{Kind: EventNotice, ID: "thread"}
	switch {
	case n.Status.Type == "systemError":
		event.cause, event.Text = "failed", "Codex reported a system error. Continue in a terminal."
	case slices.Contains(n.Status.ActiveFlags, "waitingOnApproval"):
		event.cause, event.Text = "input", "Codex is waiting for approval. Continue in a terminal."
	case slices.Contains(n.Status.ActiveFlags, "waitingOnUserInput"):
		event.cause, event.Text = "input", "Codex is waiting for input. Continue in a terminal."
	default:
		event.cause = "resolved"
	}
	c.emit(event)
}
