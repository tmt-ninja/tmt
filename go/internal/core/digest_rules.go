package core

import (
	"regexp"
	"slices"
	"strings"
)

type TimerResult struct {
	RuleID    string `json:"ruleId"`
	TriggerID string `json:"triggerId"`
	Check     string `json:"check"`
	Sent      bool   `json:"sent"`
	Reason    string `json:"reason"`
}

type DigestRuleTrigger struct {
	Kind    string `json:"kind,omitzero" toml:"kind"`
	Cron    string `json:"cron,omitzero" toml:"cron"`
	Zone    string `json:"zone,omitzero" toml:"zone"`
	Mode    string `json:"mode,omitzero" toml:"mode"`
	N       int    `json:"n,omitzero" toml:"n"`
	Event   string `json:"event,omitzero" toml:"event"`
	Tool    string `json:"tool,omitzero" toml:"tool"`
	Matcher string `json:"matcher,omitzero" toml:"matcher"`
	Pattern string `json:"pattern,omitzero" toml:"pattern"`
}

type DigestRuleCheck struct {
	Kind      string   `json:"kind,omitzero" toml:"kind"`
	Body      string   `json:"body,omitzero" toml:"body"`
	Model     string   `json:"model,omitzero" toml:"model"`
	Fields    []string `json:"fields,omitzero" toml:"fields"`
	TimeoutMs int      `json:"timeoutMs,omitzero" toml:"timeoutMs"`
}

type DigestRuleOutput struct {
	Prompt  string `json:"prompt,omitzero" toml:"prompt"`
	Action  string `json:"action,omitzero" toml:"action"`
	Message string `json:"message,omitzero" toml:"message"`
}

type DigestRuleScope struct {
	Seats        []string `json:"seats" toml:"seats"`
	SkipAgentIds []string `json:"skipAgentIds,omitzero" toml:"skipAgentIds"`
}

type DigestRule struct {
	Name    string            `json:"name,omitzero" toml:"name"`
	Mode    string            `json:"mode,omitzero" toml:"mode"`
	Enabled *bool             `json:"enabled,omitzero" toml:"enabled"`
	Trigger DigestRuleTrigger `json:"trigger,omitzero" toml:"trigger"`
	Check   DigestRuleCheck   `json:"check,omitzero" toml:"check"`
	Output  DigestRuleOutput  `json:"output,omitzero" toml:"output"`
	Scope   DigestRuleScope   `json:"scope,omitzero" toml:"scope"`
}

type DigestRuleInput struct {
	All        bool             `json:"all,omitzero" toml:"all"`
	Team       string           `json:"team,omitzero" toml:"team"`
	TeamId     string           `json:"teamId,omitzero" toml:"teamId"`
	Id         string           `json:"id,omitzero" toml:"id"`
	Seat       string           `json:"seat,omitzero" toml:"seat"`
	Mode       string           `json:"mode,omitzero" toml:"mode"`
	Enabled    *bool            `json:"enabled,omitzero" toml:"enabled"`
	Rule       *DigestRule      `json:"rule,omitzero" toml:"rule"`
	Reason     string           `json:"reason,omitzero" toml:"reason"`
	IfRevision *uint64          `json:"ifRevision,omitzero" toml:"ifRevision"`
	DryRun     bool             `json:"dryRun,omitzero" toml:"dryRun"`
	Revision   uint64           `json:"revision,omitzero" toml:"revision"`
	WindowMs   uint64           `json:"windowMs,omitzero" toml:"windowMs"`
	SinceMs    uint64           `json:"sinceMs,omitzero" toml:"sinceMs"`
	Event      *DigestRuleEvent `json:"event,omitzero" toml:"event"`
}

type DigestRuleEvent struct {
	Id         string `json:"id,omitzero" toml:"id"`
	Kind       string `json:"kind,omitzero" toml:"kind"`
	Tool       string `json:"tool,omitzero" toml:"tool"`
	Command    string `json:"command,omitzero" toml:"command"`
	Count      uint64 `json:"count,omitzero" toml:"count"`
	Match      *bool  `json:"match,omitzero" toml:"match"`
	CheckError bool   `json:"checkError,omitzero" toml:"checkError"`
	Action     string `json:"action,omitzero" toml:"action"`
}

func (r DigestRule) Applies(id IdentityID) bool {
	return (slices.Contains(r.Scope.Seats, "*") || slices.Contains(r.Scope.Seats, string(id))) && !slices.Contains(r.Scope.SkipAgentIds, string(id))
}

// Normalize admits a rule without running the condition or granting it any capabilities.
func (r *DigestRule) Normalize() bool {
	if len(r.Name) > 128 || (r.Name != "" && (strings.TrimSpace(r.Name) == "" || strings.ContainsAny(r.Name, "\r\n"))) {
		return false
	}
	t, c, o := &r.Trigger, &r.Check, &r.Output
	if r.Mode == "" {
		r.Mode = "observe"
	}
	if r.Mode != "observe" && r.Mode != "enforce" {
		return false
	}
	if r.Scope.Seats == nil {
		r.Scope.Seats = []string{"*"}
	}
	for i, ids := range [][]string{r.Scope.Seats, r.Scope.SkipAgentIds} {
		if len(ids) > 256 {
			return false
		}
		for j, id := range ids {
			if !(i == 0 && id == "*" && len(ids) == 1) && !ValidUUID(id) || slices.Contains(ids[:j], id) {
				return false
			}
		}
	}
	if c.Kind == "" {
		c.Kind = "none"
	}
	if c.Kind == "natural-language" {
		c.Kind = "nl"
	}
	if r.Enabled == nil {
		on := c.Kind != "nl"
		r.Enabled = &on
	}
	if c.Kind != "nl" && (c.Model != "" || len(c.Fields) != 0) {
		return false
	}
	if c.Kind == "none" {
		if c.Body != "" || c.TimeoutMs != 0 {
			return false
		}
	} else {
		if c.Kind != "script" && c.Kind != "nl" || strings.TrimSpace(c.Body) == "" || len(c.Body) > 4096 || strings.ContainsRune(c.Body, 0) {
			return false
		}
		if c.TimeoutMs == 0 {
			c.TimeoutMs = 5000
		}
		if c.TimeoutMs < 1 || c.TimeoutMs > 60000 {
			return false
		}
		if c.Kind == "nl" && strings.TrimSpace(c.Model) == "" {
			return false
		}
		for _, f := range c.Fields {
			if !slices.Contains([]string{"kind", "issueRevision", "lastSeenRevision"}, f) {
				return false
			}
		}
	}
	if t.Kind == "hook" {
		if t.Event == "" {
			t.Event = "PreToolUse"
		}
		if t.Event != "PreToolUse" || t.Cron != "" || t.Zone != "" || t.Mode != "" || t.N != 0 || t.Tool == "" && t.Pattern == "" || len(t.Pattern) > 1024 {
			return false
		}
		if r.Retired() {
			return false
		}
		if _, err := regexp.Compile(t.Pattern); err != nil {
			return false
		}
		if o.Action == "" {
			o.Action = "warn"
		}
		return o.Prompt == "" && slices.Contains([]string{"allow", "warn", "block", "digest"}, o.Action) && (o.Action == "allow" || strings.TrimSpace(o.Message) != "") && len(o.Message) <= 4096
	}
	if t.Matcher != "" || t.Tool != "" || t.Event != "" || t.Pattern != "" || o.Action != "" || o.Message != "" || strings.TrimSpace(o.Prompt) == "" || len(o.Prompt) > 4096 {
		return false
	}
	if t.Kind == "discipline" && t.Mode == "compact" {
		return t.N == 0 && t.Cron == "" && t.Zone == "" && c.Kind == "none" && r.Mode == "enforce"
	}
	if t.Kind == "discipline" && t.Mode == "passive" {
		if t.N == 0 {
			t.N = 5
		}
		return t.N > 0 && t.N <= 1000000 && t.Cron == "" && t.Zone == ""
	}
	if t.Zone == "" {
		t.Zone = "UTC"
	}
	return t.Scheduled() && t.N == 0 && len(strings.Fields(t.Cron)) == 5
}

// Retired reports a stored rule of the removed shell matcher. It stays
// readable and deletable, but never matches and cannot be saved again.
func (r DigestRule) Retired() bool { return r.Trigger.Matcher != "" }

func (t DigestRuleTrigger) Scheduled() bool {
	return t.Kind == "timer" && t.Mode == "" || t.Kind == "discipline" && t.Mode == "active"
}

func (r DigestRule) Matches(e DigestRuleEvent) bool {
	t := r.Trigger
	if e.Kind != t.Kind || t.Mode == "compact" {
		return false
	}
	if t.Kind == "hook" {
		// A retired rule has no pattern, which would otherwise match every call.
		if r.Retired() {
			return false
		}
		ok, err := regexp.MatchString(t.Pattern, e.Command)
		return err == nil && ok && (t.Tool == "" || t.Tool == e.Tool) && (t.Pattern == "" || e.Command != "")
	}
	if t.Mode == "passive" {
		return e.Count > 0 && e.Count%uint64(t.N) == 0
	}
	return true
}
