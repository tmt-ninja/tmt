//go:build darwin || linux

package headless

import (
	"cmp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// Wait is the runner's current explanation, independent of event pagination.
type Wait struct {
	Kind    string   `json:"kind"`
	Line    string   `json:"line"`
	SinceMs uint64   `json:"sinceMs"`
	Actions []string `json:"actions"`
}

func plain(text string) string {
	var b strings.Builder
	space := false
	for _, r := range text {
		if !unicode.IsPrint(r) || unicode.IsSpace(r) {
			space = b.Len() > 0
			continue
		}
		if b.Len() >= 240 {
			b.WriteRune('…')
			break
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		b.WriteRune(r)
	}
	return b.String()
}

// A turn may have several commands in flight and a question above them.
// Keep the starts until their matching ends, even after event eviction.
type reason struct {
	kind, line, id string
	since          uint64
}

// Status notifications resolve independently, for example a successful MCP
// start must not hide another server that still needs authentication.
func (r *runner) problemIndex(id string) int {
	return slices.IndexFunc(r.problems, func(v reason) bool { return v.id == id })
}

func (r *runner) notice(e Event) {
	next := reason{cmp.Or(e.cause, "notice"), cmp.Or(plain(e.Text), "Read the latest notice."), e.ID, e.AtMs}
	if e.ID == "" {
		if r.last.kind != next.kind || r.last.line != next.line {
			r.last = next
		}
		return
	}
	at := r.problemIndex(e.ID)
	if at >= 0 {
		if r.problems[at].kind == next.kind && r.problems[at].line == next.line {
			return
		}
		r.problems = slices.Delete(r.problems, at, at+1)
	}
	if e.cause != "resolved" {
		if len(r.problems) >= streamPage {
			r.problems = slices.Delete(r.problems, 0, 1)
		}
		r.problems = append(r.problems, next)
	}
}

// Keep the server ID for deduplication and recovery, but once work
// proceeds the startup failure belongs only in the conversation.
func (r *runner) observe(e Event) {
	switch e.Kind {
	case EventTurnStarted, EventWork, EventTextPart, EventText:
		for i, p := range r.problems {
			if p.kind == "mcpFailed" {
				r.problems[i].kind = "mcpNotice"
			}
		}
	}
	switch e.Kind {
	case EventTurnStarted:
		r.last = reason{}
		r.running = nil
	case EventWork, EventTextPart, EventText:
		// A tool finishing after a refusal is not new work.
		if r.last.kind == "review" || r.last.kind == "reviewStopped" && (e.Kind != EventWork || e.State == "running") {
			r.last = reason{}
		}
		if r.last.kind == "network" || r.last.kind == "retrying" {
			r.last = reason{}
		}
		if e.Work != nil && e.Work.Kind == "command" {
			at := slices.IndexFunc(r.running, func(v reason) bool { return v.id == e.ID })
			if e.State == "running" && at < 0 && len(r.running) < streamPage {
				r.running = append(r.running, reason{"command", "Runs " + cmp.Or(plain(e.Work.Command), "a command"), e.ID, e.AtMs})
			} else if e.State != "running" && at >= 0 {
				r.running = slices.Delete(r.running, at, at+1)
			}
		}
		if e.Work != nil && e.Work.Kind == "plan" && (r.last.kind == "" || r.last.kind == "message") {
			r.last = reason{"plan", "Review the plan and reply.", e.ID, e.AtMs}
		}
		if e.Kind == EventText && (r.last.kind == "" || r.last.kind == "message") {
			r.last = reason{"message", "Ended its turn: “" + cmp.Or(plain(e.Text), "Read the latest reply.") + "”", e.ID, e.AtMs}
		}
	case EventTurnEnded:
		r.problems = slices.DeleteFunc(r.problems, func(v reason) bool { return v.kind == "review" })
		if r.last.kind == "review" {
			r.last = reason{}
		}
		r.running = nil
		if at := r.problemIndex("thread"); at >= 0 && r.problems[at].kind == "input" {
			r.problems = slices.Delete(r.problems, at, at+1)
		}
		// A generic final error can follow a specific retry notification.
		if e.State == "failed" && (e.cause != "" && e.cause != "failed" || r.last.kind == "" || r.last.kind == "message" || r.last.kind == "plan" || r.last.kind == "retrying" || r.last.kind == "notice") {
			r.last = reason{cmp.Or(e.cause, "failed"), cmp.Or(plain(e.Text), "The turn failed. Try again."), "", e.AtMs}
		} else if e.State == "interrupted" && r.last.kind != "reviewStopped" || e.State == "done" && (r.last.kind == "network" || r.last.kind == "retrying") {
			r.last = reason{}
		}
		if r.last.kind == "network" {
			r.last.line = "No connection, the turn ended"
		}
		if r.last.kind == "failed" && e.Text != "" {
			r.last.line = "The turn failed: " + plain(e.Text)
		}
	case EventNotice:
		if r.last.kind == "reviewStopped" && e.ID == "" && e.cause == "notice" {
			return
		}
		if e.cause == "reviewStopped" || e.cause == "resolved" && strings.HasPrefix(e.ID, "review/") {
			r.notice(Event{ID: e.ID, cause: "resolved"})
			if r.last.kind == "review" {
				r.last = reason{}
			}
			if e.cause == "reviewStopped" {
				e.ID = ""
				r.notice(e)
			}
			return
		}
		r.notice(e)
	}
}

// wait is read under mu. An action never confers authority to answer.
func (r *runner) wait() *Wait {
	if len(r.questions) > 0 {
		q := r.questions[0]
		kind, line := "question", "Answer the open question."
		switch {
		case q.Form.Kind == core.FormPermission:
			kind, line = "approval", "Review the approval request."
			if tool := q.Form.Tool; tool != nil && tool.Name == "command" && tool.Command != nil {
				line = "Asks: Run " + plain(*tool.Command) + "?"
			}
		case q.Form.Kind == core.FormPlanApproval:
			kind, line = "plan", "Asks: Go on with this plan?"
		case len(q.Form.Questions) > 0:
			line = "Asks: " + cmp.Or(plain(q.Form.Questions[0].Text), line)
		case q.Form.Message != nil:
			line = cmp.Or(plain(*q.Form.Message), line)
		}
		return &Wait{kind, line, q.OpenedMs, []string{"answer", "interrupt", "moveNow"}}
	}
	v := r.last
	if at := slices.IndexFunc(r.problems, func(p reason) bool { return p.kind == "review" }); at >= 0 {
		v = r.problems[at]
	} else if len(r.running) > 0 && v.kind != "reviewStopped" && v.kind != "review" {
		v = r.running[0]
		if time.Since(time.UnixMilli(int64(v.since))) >= 5*time.Minute {
			v.line += " · If it waits for a key, continue in a terminal"
		}
	} else if len(r.problems) > 0 && (v.kind == "" || v.kind == "message" || v.kind == "plan") {
		// A background MCP outage can last the whole session. It must not
		// hide a reply or plan from a turn that completed without that tool.
		for i := len(r.problems) - 1; i >= 0; i-- {
			p := r.problems[i]
			if p.kind == "mcpNotice" {
				continue
			}
			if (p.kind == "mcpFailed" || p.kind == "mcpSignIn") && v.kind != "" && p.since <= v.since && (v.kind == "plan" || !r.working) {
				continue
			}
			v = p
			break
		}
	}
	if v.kind == "" || v.kind == "message" && r.working {
		return nil
	}
	// A turn error has no window ID. Only one outstanding limit can
	// unambiguously supply the time that the generic error omitted.
	if v.kind == "usageLimit" && v.line == usageLine {
		var limit *reason
		for i, p := range r.problems {
			if p.kind != "usageLimit" {
				continue
			}
			if limit != nil {
				limit = nil
				break
			}
			limit = &r.problems[i]
		}
		if limit != nil {
			v.line = limit.line
		}
	}
	action := "reply"
	if r.working {
		action = "interrupt"
	}
	return &Wait{v.kind, v.line, v.since, []string{action, "moveNow"}}
}
