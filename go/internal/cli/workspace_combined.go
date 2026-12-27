package cli

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var restorePlanOption = optionSpec{name: "plan", help: "Preview the combined restore without opening anything (requires --json)"}

// A snapshot digest keeps its original meaning even without a selector.
const combinedPrefix = "plan:"

func (inv invocation) combinedRestore() bool {
	return len(inv.path) == 2 && inv.path[0] == "workspace" && inv.path[1] == "restore" && (inv.has("plan") || strings.HasPrefix(inv.options["expect"], combinedPrefix))
}

type restorePlace struct {
	Host    string `json:"host"`
	Session string `json:"session"`
}
type restoreDestination struct {
	Host      string `json:"host"`
	Title     string `json:"title"`
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
}
type restoreMember struct {
	ID       core.IdentityID `json:"identityId"`
	Name     string          `json:"name"`
	From     restorePlace    `json:"from"`
	To       restorePlace    `json:"to"`
	Outcome  string          `json:"outcome"`
	Reason   string          `json:"reason,omitempty"`
	NextStep *string         `json:"nextStep,omitempty"`
}
type combinedPlan struct {
	Digest       string               `json:"digest"`
	Hosts        []restoreDestination `json:"hosts"`
	Members      []restoreMember      `json:"members"`
	PlainWindows int                  `json:"plainWindows"`
	Total        int                  `json:"total"`
	Truncated    bool                 `json:"truncated"`
	status       int
}

func (p combinedPlan) JSON() any                  { return p }
func (p combinedPlan) HumanStream() output.Stream { return output.Stdout }
func (p combinedPlan) ExitStatus() int            { return p.status }
func (p combinedPlan) Human(w io.Writer) error {
	for _, m := range p.Members {
		step := ""
		if m.NextStep != nil {
			step = *m.NextStep
		}
		if _, err := fmt.Fprintln(w, m.Name, m.Outcome, m.Reason, step); err != nil {
			return err
		}
	}
	return nil
}

func (app application) combinedWorkspace(ctx context.Context, root home.Root, inv invocation, stderr io.Writer) output.Report {
	preview := inv.has("plan")
	if inv.selector() != "" || inv.has("socket") || inv.has("layout-only") || inv.has("fresh") || preview && (!inv.json || inv.has("expect")) {
		return bindingFailure("USAGE_ERROR", "Use workspace restore --plan --json [--host HOST], then workspace restore --expect DIGEST with the same host.", 1)
	}
	if !preview {
		var end func()
		var failure *output.Failure
		ctx, end, failure = beginRestore(ctx, root)
		if failure != nil {
			return failure
		}
		defer end()
	}
	reader := app
	if reader.store == nil {
		if _, err := os.Stat(root.Database); !os.IsNotExist(err) {
			reader.store = storage.WorkspaceReader(root)
		}
	}
	found := reader.findEverybody(root, false)
	if len(found.parts) == 0 {
		if !preview {
			return changedRestorePlan()
		}
		return reader.nothingToRestore(ctx, root, found)
	}
	hosts, _, unusable, failure := reader.restoreHosts(ctx, root)
	if failure != nil {
		return failure
	}
	name := inv.options["host"]
	var target *templateHost
	if name != "" {
		idx := slices.IndexFunc(hosts, func(h templateHost) bool { return h.name == name })
		if idx < 0 {
			if !preview {
				return changedRestorePlan()
			}
			return hostUnusable(name, unusable[name], hosts, inv)
		}
		for i := range found.later {
			found.later[i].where = name
		}
		if slices.ContainsFunc(found.parts, func(p restorePart) bool { return p.failure == nil && p.source.Host != name }) {
			target = &hosts[idx]
		}
	}
	if target != nil && target.name != "pty" {
		reader.lookClosed(ctx, root, &found)
	}
	found = found.arranged(ctx, target)
	inv.json = true // The form never grants consent for missing options.
	plan, failure := reader.restorePreview(ctx, root, inv, found, hosts, unusable, target)
	if failure != nil {
		return failure
	}
	if preview {
		return plan
	}
	if plan.Digest != inv.options["expect"] {
		return changedRestorePlan()
	}
	delete(inv.options, "expect")
	report := app.openEverybody(ctx, root, inv, found, target, nil, stderr)
	result, ok := report.(everybodyReport)
	if !ok {
		return report
	}
	plan.finish(result)
	return plan
}

func changedRestorePlan() *output.Failure {
	return bindingFailure("WORKSPACE_PLAN_CHANGED", "The restore plan changed. Nothing was opened. Preview it again.", 1)
}

// Bind the conversation and the options that will be replayed. Consumption
// samples and other display-only data must not invalidate a confirmation.
func (app application) pinMemberStarts(ctx context.Context, members []workspace.SourceMember, enc *json.Encoder) error {
	if app.store == nil {
		return nil
	}
	return app.store.Read(ctx, func(tx ports.StoreTx) error {
		for _, m := range members {
			id := core.IdentityID(m.ID)
			snap, err := tx.Bindings().ReadResume(id)
			if err != nil {
				return err
			}
			if snap == nil || snap.Selected == nil {
				continue
			}
			opts, err := tx.Bindings().ReadStartOptions(id, snap.Selected.Driver)
			if err != nil {
				return err
			}
			if err = enc.Encode([]any{id, snap.Selected, opts}); err != nil {
				return err
			}
		}
		return nil
	})
}

func (app application) restorePreview(ctx context.Context, root home.Root, inv invocation, found everybody, hosts []templateHost, unusable map[string]string, target *templateHost) (combinedPlan, *output.Failure) {
	plan := combinedPlan{Members: []restoreMember{}}
	for _, h := range hosts {
		plan.Hosts = append(plan.Hosts, restoreDestination{Host: h.name, Title: hostLabel(h.name), Available: true})
	}
	for name, why := range unusable {
		plan.Hosts = append(plan.Hosts, restoreDestination{Host: name, Title: hostLabel(name), Reason: why})
	}
	slices.SortFunc(plan.Hosts, func(a, b restoreDestination) int { return cmp.Compare(a.Host, b.Host) })
	rows, err := app.presentMembers(ctx, root)
	if err != nil {
		return plan, workspaceMembersUnknown()
	}
	current := make(map[core.IdentityID]bindingPresence)
	for _, row := range rows {
		current[row.identity.ID] = row
	}
	var members []workspace.SourceMember
	for _, part := range found.parts {
		members = append(members, part.members...)
	}
	held := app.heldStarts(ctx, root, inv, members, io.Discard)
	running := app.memberRunning(root)
	hash := sha256.New()
	enc := json.NewEncoder(hash)
	if app.pinMemberStarts(ctx, members, enc) != nil {
		return plan, workspaceMembersUnknown()
	}
	_ = enc.Encode(inv.options["host"])
	if target != nil {
		_ = enc.Encode(target.socket)
	}
	for _, part := range found.parts {
		s := part.source
		dest := cmp.Or(inv.options["host"], s.Host)
		_ = enc.Encode([]string{s.Host, s.Socket, s.Document.Digest})
		if part.failure != nil {
			return plan, part.failure
		}
		s.Held = held
		decisions, err := s.PlanMembers(ctx, root, dest, running)
		if err != nil {
			return plan, workspaceMembersUnknown()
		}
		why := unusable[dest]
		idx := slices.IndexFunc(hosts, func(h templateHost) bool { return h.name == dest })
		if idx < 0 && why == "" {
			why = "The saved host is unavailable."
		}
		if s.Document.RequiresConfirmation {
			why = "This smaller workspace needs confirmation."
		}
		var names map[string]string
		var windows map[string]bool
		if why == "" && dest == "tmux" && s.Host == "tmux" {
			if _, failure := prepareSavedLayout(s.Document); failure != nil {
				why = failure.Message
			} else if client, err := newTmuxClient(); err == nil {
				names, windows, err = s.LayoutDestinations(ctx, client)
				if err != nil {
					return plan, workspaceMembersUnknown()
				}
			} else {
				return plan, workspaceMembersUnknown()
			}
		}
		if why == "" && dest != "pty" && windows == nil {
			windows, err = s.PendingTabs(ctx, root, dest, hosts[idx], decisions)
			if err != nil {
				return plan, workspaceMembersUnknown()
			}
		}
		if why == "" && dest != "pty" {
			plan.PlainWindows += plainWindowCount(s, windows)
		}
		for _, member := range part.members {
			d := decisions[member.ID]
			id := core.IdentityID(member.ID)
			row, exists := current[id]
			m := restoreMember{ID: id, Name: cmp.Or(d.Name, member.Name), From: restorePlace{s.Host, d.Session}, To: restorePlace{dest, d.Session}, Outcome: "starts"}
			if m.From.Host == "pty" {
				m.From.Session = ""
				if member.Headless {
					m.From.Host = "headless"
				}
			}
			if dest == "pty" {
				m.To.Session = ""
				if inv.options["host"] == "" && member.Headless {
					m.To.Host = "headless"
				}
			}
			if names != nil {
				m.To.Session = cmp.Or(names[d.Session], d.Session)
			}
			if dest == "tmux" && s.Host != "tmux" {
				m.To.Session = strings.NewReplacer(".", "_", ":", "_").Replace(m.To.Session)
			}
			if exists {
				m.Name = string(row.identity.Name)
			}
			switch {
			case exists && memberRuns(row):
				m.Outcome = "stays"
				m.To = presentPlace(row)
			case !exists:
				m.Outcome, m.Reason = "missing", "original identity is missing"
				m.NextStep = new("The saved member was removed. Start a new member if needed.")
			case row.conflict != nil || why != "" || d.Status != "started":
				missing := newMissingMember(row)
				m.Outcome, m.Reason, m.NextStep = "missing", cmp.Or(why, d.Message, missing.Message), cmp.Or(d.Retry, missing.NextStep)
				if row.conflict != nil {
					m.Reason, m.NextStep = missing.Message, missing.NextStep
				}
			}
			plan.Members = append(plan.Members, m)
		}
	}
	_, others := found.missingMembers(rows, nil)
	for _, other := range others {
		plan.Members = append(plan.Members, restoreMember{ID: other.IdentityID, Name: other.Name, From: presentPlace(current[other.IdentityID]), Outcome: "missing", Reason: other.Message, NextStep: other.NextStep})
	}
	plan.Total = len(plan.Members)
	if err := enc.Encode(plan); err != nil {
		return plan, workspaceMembersUnknown()
	}
	plan.Digest = fmt.Sprintf("%s%x", combinedPrefix, hash.Sum(nil))
	return plan, nil
}

func presentPlace(row bindingPresence) restorePlace {
	var p restorePlace
	if row.binding != nil {
		p.Host = row.binding.Server.Host
	}
	if row.headless {
		p.Host = "headless"
	}
	if row.pane != nil && row.pane.Location != nil {
		p.Session = row.pane.Location.Session
	}
	return p
}

func plainWindowCount(s workspace.Source, windows map[string]bool) int {
	plain := make(map[string]bool)
	for _, pane := range s.Document.Snapshot.Panes {
		if pane.LeftBy != "" || windows != nil && !windows[pane.Window] {
			continue
		}
		if _, seen := plain[pane.Window]; !seen {
			plain[pane.Window] = true
		}
		if pane.Identity != nil && pane.Command == nil {
			plain[pane.Window] = false
		}
	}
	n := 0
	for _, v := range plain {
		if v {
			n++
		}
	}
	return n
}

func (p *combinedPlan) finish(r everybodyReport) {
	p.status = r.ExitStatus()
	missing := make(map[core.IdentityID]missingMember)
	for _, m := range slices.Concat(r.saved, r.others) {
		missing[m.IdentityID] = m
	}
	for i := range p.Members {
		m := &p.Members[i]
		if v, ok := missing[m.ID]; ok {
			m.Outcome, m.Reason, m.NextStep = "failed", v.Message, cmp.Or(v.NextStep, m.NextStep)
		} else if r.unchecked != "" {
			m.Outcome, m.Reason = "failed", r.unchecked
			p.status = 1
		} else {
			m.Reason, m.NextStep = "", nil
			if m.Outcome == "starts" {
				m.Outcome = "started"
			} else {
				m.Outcome = "stayed"
			}
		}
	}
}
