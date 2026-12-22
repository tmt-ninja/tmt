package orchestration

import (
	"encoding/json/jsontext"
	"strings"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// DecodeConfigWrite is native orchestration/write.rs decode_orch_write for the configuration
// mutations the API admits besides route.allow and talks.resume: leads.set, focus.set,
// focus.clear, plan.add, plan.set and plan.rm. The phase envelope, its apply consent and
// unknown fields are refused as for every other orchestration.write mutation; a plan
// candidate is decoded as from its file (orch_candidate_file).
func DecodeConfigWrite(data jsontext.Value) (ConfigMutation, *JobApplyConsent, bool) {
	if len(data) > orchConfigInputLimit {
		return nil, nil, false
	}
	raw, apply, ok := decodeOrchWriteEnvelope(data)
	if !ok || raw.Kind() != '{' {
		return nil, nil, false
	}
	var tag struct {
		Kind string `json:"kind"`
	}
	if !readKind(raw, &tag) {
		return nil, nil, false
	}
	var mutation ConfigMutation
	switch tag.Kind {
	case "leads.set":
		var m LeadsSet
		ok = readStrict(raw, &m) && m.valid()
		mutation = m
	case "focus.set":
		var m FocusSet
		ok = readStrict(raw, &m) && m.valid()
		mutation = m
	case "focus.clear":
		var m FocusClear
		ok = readStrict(raw, &m) && m.valid()
		mutation = m
	case "plan.rm":
		var m PlanRemove
		ok = readStrict(raw, &m) && m.valid() && validPlanSelector(m.Plan)
		mutation = m
	case "plan.add", "plan.set":
		var wire struct {
			Kind      string         `json:"kind"`
			Plan      *string        `json:"plan"`
			Candidate jsontext.Value `json:"candidate"`
		}
		if !readStrict(raw, &wire) || (wire.Plan != nil) != (tag.Kind == "plan.set") ||
			wire.Plan != nil && !validPlanSelector(*wire.Plan) {
			return nil, nil, false
		}
		var (
			plan core.OrchPlan
			err  error
		)
		if tag.Kind == "plan.add" && apply == nil {
			plan, err = DecodeCandidateForAdd(wire.Candidate)
		} else {
			plan, err = DecodeCandidate(wire.Candidate)
		}
		if err != nil {
			return nil, nil, false
		}
		if wire.Plan == nil {
			mutation, err = NewPlanAdd(plan)
		} else {
			mutation, err = NewPlanSet(*wire.Plan, plan)
		}
		ok = err == nil
	default:
		return nil, nil, false
	}
	if !ok {
		return nil, nil, false
	}
	return mutation, apply, true
}

// readKind reads only the mutation's tag; the full document is read strictly per kind.
func readKind(raw jsontext.Value, out *struct {
	Kind string `json:"kind"`
}) bool {
	var fields map[string]jsontext.Value
	if !readStrict(raw, &fields) {
		return false
	}
	kind, ok := fields["kind"]
	return ok && kind.Kind() == '"' && readStrict(kind, &out.Kind)
}

// validPlanSelector is native write.rs plan_selector: a plan UUID or exact name.
func validPlanSelector(plan string) bool {
	return strings.TrimSpace(plan) != "" && len(plan) <= 80 && !strings.ContainsFunc(plan, unicode.IsControl)
}
