//go:build darwin || linux

package headless

import (
	"cmp"
	"slices"
	"strings"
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

func (r *runner) observe(e Event) {
	switch e.Kind {
	case EventTurnStarted:
		r.last = reason{}
		r.running = nil
	case EventWork, EventTextPart, EventText:
		if r.last.kind == "network" || r.last.kind == "retrying" {
			r.last = reason{}
		}
		if e.Work != nil && e.Work.Kind == "command" {
			at := slices.IndexFunc(r.running, func(v reason) bool { return v.id == e.ID })
			if e.State == "running" && at < 0 && len(r.running) < streamPage {
				r.running = append(r.running, reason{"command", cmp.Or(plain(e.Work.Command), "Running a command"), e.ID, e.AtMs})
			} else if e.State != "running" && at >= 0 {
				r.running = slices.Delete(r.running, at, at+1)
			}
		}
		if e.Work != nil && e.Work.Kind == "plan" && (r.last.kind == "" || r.last.kind == "message") {
			r.last = reason{"plan", "Review the plan and reply.", e.ID, e.AtMs}
		}
		if e.Kind == EventText && (r.last.kind == "" || r.last.kind == "message") {
			r.last = reason{"message", cmp.Or(plain(e.Text), "Read the latest reply."), e.ID, e.AtMs}
		}
	case EventTurnEnded:
		r.running = nil
		if at := r.problemIndex("thread"); at >= 0 && r.problems[at].kind == "input" {
			r.problems = slices.Delete(r.problems, at, at+1)
		}
		if e.State == "failed" && (e.cause != "" || r.last.kind == "" || r.last.kind == "message" || r.last.kind == "retrying") {
			r.last = reason{cmp.Or(e.cause, "failed"), cmp.Or(plain(e.Text), "The turn failed. Try again."), "", e.AtMs}
		} else if e.State == "interrupted" || e.State == "done" && (r.last.kind == "network" || r.last.kind == "retrying") {
			r.last = reason{}
		}
	case EventNotice:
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
		case q.Form.Kind == core.FormPlanApproval:
			kind, line = "plan", "Review the plan."
		case len(q.Form.Questions) > 0:
			line = cmp.Or(plain(q.Form.Questions[0].Text), line)
		case q.Form.Message != nil:
			line = cmp.Or(plain(*q.Form.Message), line)
		}
		return &Wait{kind, line, q.OpenedMs, []string{"answer", "interrupt", "moveNow"}}
	}
	v := r.last
	if len(r.running) > 0 {
		v = r.running[0]
	} else if len(r.problems) > 0 && (v.kind == "" || v.kind == "message" || v.kind == "plan") {
		v = r.problems[len(r.problems)-1]
	}
	if v.kind == "" || v.kind == "message" && r.working {
		return nil
	}
	action := "reply"
	if r.working {
		action = "interrupt"
	}
	return &Wait{v.kind, v.line, v.since, []string{action, "moveNow"}}
}
