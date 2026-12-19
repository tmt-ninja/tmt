package digestcmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest"
	"github.com/tmt-ninja/tmt/go/internal/adapters/digest/settings"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

func (o options) validateRules() error {
	if len(o.operands) == 0 {
		return missing("<COMMAND>")
	}
	op := o.operands[0]
	extra, ok := map[string]string{
		"list": "all", "show": "all", "delete": "reason if-revision", "try": "", "history": "", "set": "reason if-revision dry-run file mode enabled", "revert": "reason if-revision", "effect": "revision window", "dry-run": "file since",
	}[op]
	if !ok {
		return unexpected(op)
	}
	if o.has("seat") && strings.TrimSpace(o.values["seat"]) == "" {
		return missing("--seat SEAT")
	}
	if !o.has("team") || strings.TrimSpace(o.values["team"]) == "" {
		return missing("--team TEAM")
	}
	if op != "list" && len(o.operands) != 2 {
		return missing("<ID>")
	}
	if op == "list" && len(o.operands) > 1 {
		return unexpected(o.operands[1])
	}
	allowed := strings.Fields("team seat json " + extra)
	for k := range o.values {
		if !slices.Contains(allowed, k) {
			return unexpected("--" + k)
		}
	}
	if op == "set" || op == "revert" || op == "delete" {
		if strings.TrimSpace(o.values["reason"]) == "" || !o.has("if-revision") {
			return missing("--reason TEXT", "--if-revision N")
		}
		if op == "set" && !o.has("file") && !o.has("mode") && !o.has("enabled") {
			return missing("--file PATH, --mode MODE or --enabled BOOL")
		}
		if o.has("file") && o.has("enabled") {
			return fmt.Errorf("--file and --enabled conflict")
		}
	}
	if op == "try" && !o.has("seat") {
		return missing("--seat SEAT")
	}
	if op == "dry-run" && !o.has("file") {
		return missing("--file PATH")
	}
	if (op == "effect" || op == "delete") && o.has("seat") {
		return unexpected("--seat")
	}
	if op == "effect" && !o.has("revision") {
		return missing("--revision N")
	}
	return nil
}

func (c coreClient) rules(ctx context.Context, o options) ([]byte, *operationError) {
	op := o.operands[0]
	v := o.values
	q := core.DigestRuleInput{All: o.has("all"), Team: v["team"], Seat: v["seat"], Mode: v["mode"], Reason: v["reason"], DryRun: o.has("dry-run")}
	if len(o.operands) == 2 {
		q.Id = o.operands[1]
	}
	if o.has("if-revision") {
		rev, _ := strconv.ParseUint(v["if-revision"], 10, 64)
		q.IfRevision = &rev
	}
	if o.has("enabled") {
		enabled := v["enabled"] == "true"
		q.Enabled = &enabled
	}
	q.Revision, _ = strconv.ParseUint(v["revision"], 10, 64)
	if op == "dry-run" || op == "effect" {
		key, dst, limit := "since", &q.SinceMs, 720*time.Hour
		if op == "effect" {
			key, dst, limit = "window", &q.WindowMs, 360*time.Hour
		}
		duration := time.Hour
		if o.has(key) {
			var err error
			duration, err = time.ParseDuration(v[key])
			if err != nil || duration < time.Minute || duration > limit {
				return nil, &operationError{"DIGEST_RULE_INVALID", fmt.Sprintf("Expected --%s from 1m to %dh.", key, int(limit.Hours()))}
			}
		}
		*dst = uint64(duration.Milliseconds())
	}
	if o.has("file") {
		seat := q.Seat
		if op == "dry-run" {
			seat = ""
		}
		if seat != "" && !core.ValidUUID(seat) {
			id, _, fail := c.member(ctx, seat)
			if fail != nil {
				return nil, fail
			}
			seat = id
		}
		team, rule, err := settings.ReadRuleFile(v["file"], q.Id, seat)
		if err != nil {
			return nil, &operationError{"DIGEST_RULE_INVALID", err.Error()}
		}
		q.TeamId, q.Rule = team, rule
	}
	if op == "try" {
		q.DryRun = true
		data, fail := c.api(ctx, "digest.rules.show", q)
		if fail != nil {
			return nil, fail
		}
		var view struct {
			core.DigestRule
			ID         string `json:"id"`
			Applicable *bool  `json:"applicable"`
		}
		if json.Unmarshal(data, &view) != nil || view.ID != q.Id || view.Enabled == nil || view.Applicable == nil {
			return nil, invalidCoreDocument()
		}
		if !view.Trigger.Scheduled() {
			return nil, &operationError{"DIGEST_RULE_INVALID", "Choose a timer or active discipline rule."}
		}
		result := core.TimerResult{RuleID: q.Id, TriggerID: "simulation", Check: view.Check.Kind, Reason: "inactive"}
		if *view.Enabled && *view.Applicable {
			result.Reason = digest.CheckTimer(ctx, view.DigestRule, nil, nil)
			if result.Reason == "" {
				result.Reason = "would_send"
			}
		}
		line, err := json.Marshal(result)
		if err != nil {
			return nil, invalidCoreDocument()
		}
		return line, nil
	}
	data, fail := c.api(ctx, "digest.rules."+op, q)
	if fail != nil || o.has("json") {
		return data, fail
	}
	var out bytes.Buffer
	if json.Indent(&out, data, "", "  ") != nil {
		return nil, invalidCoreDocument()
	}
	return out.Bytes(), nil
}
