package api

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const orchestrationRead = "orchestration.read"
const orchestrationWrite = "orchestration.write"
const orchestrationQueryLimit = orchestration.PlanDocumentLimit + 4_096

func decodeWhy(input jsontext.Value, now uint64) (core.OrchJournalQuery, bool) {
	var wire struct {
		View    string                       `json:"view"`
		Subject orchestration.JournalSubject `json:"subject"`
		Before  *uint64                      `json:"before"`
		Limit   *uint16                      `json:"limit"`
	}
	if json.Unmarshal(input, &wire, json.RejectUnknownMembers(true)) != nil || wire.View != "why" {
		return core.OrchJournalQuery{}, false
	}
	query := core.OrchJournalQuery{
		Subject: core.OrchJournalSubject(wire.Subject),
		Before:  wire.Before,
		Limit:   orchestration.JournalDefaultLimit,
		NowMs:   now,
	}
	if wire.Limit != nil {
		query.Limit = *wire.Limit
	}
	return query, orchestration.ValidWhy(query)
}

type orchestrationAction func(context.Context, ports.OrchReader) (any, *core.RequestFailure)

func decodeOrchestration(input jsontext.Value, now uint64) orchestrationAction {
	if len(input) > orchestrationQueryLimit {
		return nil
	}
	var tag struct {
		View string `json:"view"`
	}
	if json.Unmarshal(input, &tag) != nil {
		return nil
	}
	switch tag.View {
	case "why":
		query, ok := decodeWhy(input, now)
		if !ok {
			return nil
		}
		return func(ctx context.Context, reader ports.OrchReader) (any, *core.RequestFailure) {
			return orchestration.ReadWhy(ctx, reader, query)
		}
	case "overview", "preview":
		var wire struct {
			View        string         `json:"view"`
			RangeDays   *uint8         `json:"rangeDays"`
			AtMs        *uint64        `json:"atMs"`
			Plan        *string        `json:"plan"`
			MemberQuery *string        `json:"memberQuery"`
			Candidate   jsontext.Value `json:"candidate"`
		}
		if json.Unmarshal(input, &wire, json.RejectUnknownMembers(true)) != nil {
			return nil
		}
		query := orchestration.OverviewQuery{RangeDays: 1, AtMs: wire.AtMs, Plan: wire.Plan, MemberQuery: wire.MemberQuery}
		if wire.RangeDays != nil {
			query.RangeDays = *wire.RangeDays
		}
		if !orchestration.ValidOverview(query) {
			return nil
		}
		if tag.View == "preview" {
			candidate, err := orchestration.DecodeCandidate(wire.Candidate)
			if err != nil {
				return nil
			}
			return func(ctx context.Context, reader ports.OrchReader) (any, *core.RequestFailure) {
				return orchestration.ReadPreview(ctx, reader, query, candidate, now)
			}
		}
		if len(wire.Candidate) != 0 {
			return nil
		}
		return func(ctx context.Context, reader ports.OrchReader) (any, *core.RequestFailure) {
			return orchestration.ReadOverview(ctx, reader, query, now)
		}
	case "talks":
		var wire struct {
			View string `json:"view"`
			orchTalkPageFields
		}
		if !decodeObject(input, &wire) {
			return nil
		}
		query := wire.orchTalkPageFields.query()
		if !query.Valid() {
			return nil
		}
		return func(ctx context.Context, reader ports.OrchReader) (any, *core.RequestFailure) {
			return orchestration.ReadTalks(ctx, reader, query, now)
		}
	case "routes":
		var wire struct {
			View string  `json:"view"`
			AtMs *uint64 `json:"atMs"`
			orchTalkPageFields
		}
		if !decodeObject(input, &wire) {
			return nil
		}
		query := orchestration.RoutesQuery{TalkPageQuery: wire.orchTalkPageFields.query(), AtMs: wire.AtMs}
		if !query.Valid() {
			return nil
		}
		return func(ctx context.Context, reader ports.OrchReader) (any, *core.RequestFailure) {
			return orchestration.ReadRoutes(ctx, reader, query, now)
		}
	case "jobs":
		var wire struct {
			View   string           `json:"view"`
			Room   *string          `json:"squadRoomId"`
			Owner  *core.IdentityID `json:"ownerIdentityId"`
			Job    *string          `json:"jobId"`
			Limit  *uint16          `json:"limit"`
			Cursor *string          `json:"cursor"`
		}
		if !decodeObject(input, &wire) || wire.Cursor != nil && len(*wire.Cursor) > 512 {
			return nil
		}
		query := core.OrchJobQuery{RoomID: wire.Room, OwnerID: wire.Owner, JobID: wire.Job, Limit: orchestration.JobDefaultLimit, NowMs: now}
		if wire.Limit != nil {
			query.Limit = *wire.Limit
		}
		if _, ok := orchestration.AdmitJobs(query, nil); !ok {
			return nil
		}
		return func(ctx context.Context, reader ports.OrchReader) (any, *core.RequestFailure) {
			query, ok := orchestration.AdmitJobs(query, wire.Cursor)
			if !ok {
				return nil, &core.RequestFailure{Code: "ORCH_INPUT_INVALID", Message: "Not done: one of the values is not valid, such as a time, a date or a page. Add --help to the same command to see what each value takes.", Status: 1}
			}
			return orchestration.ReadJobs(ctx, reader, query)
		}
	case "job":
		var wire struct {
			View string  `json:"view"`
			Job  *string `json:"jobId"`
		}
		if !decodeObject(input, &wire) || wire.Job == nil {
			return nil
		}
		query := core.OrchJobQuery{JobID: wire.Job, Limit: 1, NowMs: now, FullMessage: true}
		if _, ok := orchestration.AdmitJobs(query, nil); !ok {
			return nil
		}
		return func(ctx context.Context, reader ports.OrchReader) (any, *core.RequestFailure) {
			return orchestration.ReadJob(ctx, reader, query)
		}
	case "plans":
		var wire struct {
			View string  `json:"view"`
			Plan *string `json:"plan"`
		}
		if json.Unmarshal(input, &wire, json.RejectUnknownMembers(true)) != nil || !orchestration.ValidPlanSelector(wire.Plan) {
			return nil
		}
		return func(ctx context.Context, reader ports.OrchReader) (any, *core.RequestFailure) {
			return orchestration.ReadPlans(ctx, reader, wire.Plan, now)
		}
	default:
		return nil
	}
}

type orchTalkPageFields struct {
	MemberQuery *string `json:"memberQuery"`
	Limit       *uint16 `json:"limit"`
	After       *string `json:"after"`
}

func (wire orchTalkPageFields) query() orchestration.TalkPageQuery {
	query := orchestration.TalkPageQuery{
		MemberQuery: wire.MemberQuery, After: wire.After, Limit: orchestration.TalkPageLimit,
	}
	if wire.Limit != nil {
		query.Limit = *wire.Limit
	}
	return query
}

func (s *requestSession) writeOrchestration(ctx context.Context, input jsontext.Value, identity *string, now uint64) (any, *Fault) {
	if mutation, approval, ok := orchestration.DecodeTalkResume(input); ok {
		if fault := s.open(ctx); fault != nil {
			return nil, fault
		}
		if approval == nil {
			result, failure := orchestration.PreviewTalkResume(ctx, s.store, mutation, now)
			if failure != nil {
				return nil, orchConfigWriteFault(failure)
			}
			return result, nil
		}
		result, failure := orchestration.ApplyTalkResume(ctx, s.store, mutation, *approval, now)
		if failure != nil {
			return nil, orchConfigWriteFault(failure)
		}
		return result, nil
	}
	if mutation, approval, ok := orchestration.DecodeRouteAllow(input); ok {
		if fault := s.open(ctx); fault != nil {
			return nil, fault
		}
		if approval == nil {
			result, failure := orchestration.PreviewRouteAllow(ctx, s.store, mutation, now)
			if failure != nil {
				return nil, orchConfigWriteFault(failure)
			}
			return result, nil
		}
		result, failure := orchestration.ApplyRouteAllow(ctx, s.store, mutation, *approval, func() uint64 { return uint64(time.Now().UnixMilli()) })
		if failure != nil {
			return nil, orchConfigWriteFault(failure)
		}
		return result, nil
	}
	// Native write.rs: leads, focus and plan configuration (#4892), the lead list Ops publishes.
	if mutation, approval, ok := orchestration.DecodeConfigWrite(input); ok {
		if fault := s.open(ctx); fault != nil {
			return nil, fault
		}
		if approval == nil {
			result, failure := orchestration.PreviewConfig(ctx, s.store, mutation, now)
			if failure != nil {
				return nil, orchConfigWriteFault(failure)
			}
			return result, nil
		}
		result, failure := orchestration.ApplyConfig(ctx, s.store, mutation, *approval, func() uint64 { return uint64(time.Now().UnixMilli()) })
		if failure != nil {
			return nil, orchConfigWriteFault(failure)
		}
		return result, nil
	}
	query, ok := orchestration.DecodeJobWrite(input)
	if !ok {
		return nil, invalid()
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	actor, fault := s.resolveJobActor(ctx, identity)
	if fault != nil {
		return nil, fault
	}
	if query.Apply == nil {
		result, failure := orchestration.PreviewJobWrite(ctx, s.store, s.jobEvaluators(), query.Mutation, actor, now)
		if failure != nil {
			return nil, orchestrationWriteFault(failure)
		}
		return result, nil
	}
	result, failure := orchestration.ApplyJobWrite(ctx, s.store, s.jobEvaluators(), query.Mutation, *query.Apply, actor, now)
	if failure != nil {
		return nil, orchestrationWriteFault(failure)
	}
	if s.service.Ensure != nil {
		_, _ = s.service.Ensure(ctx, s.store) // a new job may need the clock
	}
	return result, nil
}

// jobEvaluators is nil without a resolver: a job that needs an evaluator is
// then refused.
func (s *requestSession) jobEvaluators() orchestration.EvaluatorResolver {
	if s.resolveEvaluators == nil {
		return nil
	}
	return s.resolveEvaluators(s.store)
}

func orchConfigWriteFault(failure *core.RequestFailure) *Fault {
	if failure.Code == "ORCH_STORAGE_UNAVAILABLE" {
		return &Fault{Code: failure.Code, Message: "Orchestration write could not be confirmed; inspect its configuration revision before retrying."}
	}
	return operationFault(failure)
}

func orchestrationWriteFault(failure *core.RequestFailure) *Fault {
	if failure.Code == "ORCH_STORAGE_UNAVAILABLE" {
		return &Fault{Code: failure.Code, Message: "Job write could not be confirmed; inspect its definition and canonical receipt before retrying."}
	}
	return operationFault(failure)
}
