package orchestration

import (
	"context"
	"encoding/json/v2"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const JournalDefaultLimit = 50
const JournalMaxLimit = 100

type JournalSubject struct {
	Kind core.OrchSubjectKind `json:"kind"`
	ID   string               `json:"id"`
}

type JournalEntry struct {
	ID                    uint64                    `json:"id"`
	RecordedAtMs          uint64                    `json:"recordedAtMs"`
	Subject               JournalSubject            `json:"subject"`
	ActorID               *core.IdentityID          `json:"actorId"`
	RecipientID           *core.IdentityID          `json:"recipientId"`
	Action                core.OrchDecisionAction   `json:"action"`
	Outcome               core.OrchDecisionOutcome  `json:"outcome"`
	Reason                string                    `json:"reason"`
	ConfigurationRevision uint64                    `json:"configurationRevision"`
	TimeZone              string                    `json:"timeZone"`
	Sources               []core.OrchDecisionSource `json:"sources"`
}

type JournalCoverage struct {
	RetentionMs     uint64   `json:"retentionMs"`
	RetainedAfterMs uint64   `json:"retainedAfterMs"`
	LiveProducers   bool     `json:"liveProducers"`
	Producers       []string `json:"producers"`
	HistoryComplete bool     `json:"historyComplete"`
}

type JournalView struct {
	SchemaVersion int             `json:"schemaVersion"`
	ObservedAtMs  uint64          `json:"observedAtMs"`
	Subject       JournalSubject  `json:"subject"`
	Items         []JournalEntry  `json:"items"`
	NextBefore    *uint64         `json:"nextBefore"`
	Coverage      JournalCoverage `json:"coverage"`
}

// ValidWhy checks the input limits shared by CLI and API.
func ValidWhy(query core.OrchJournalQuery) bool {
	return query.Subject.Valid() && query.Limit >= 1 && query.Limit <= JournalMaxLimit &&
		(query.Before == nil || *query.Before > 0 && core.ValidJSSafeInteger(*query.Before))
}

// ReadWhy projects one retained journal page for both public transports.
func ReadWhy(ctx context.Context, reader ports.OrchReader, query core.OrchJournalQuery) (JournalView, *core.RequestFailure) {
	page, err := reader.ReadJournal(ctx, query)
	if err != nil {
		return JournalView{}, readFailure(err)
	}
	items := make([]JournalEntry, 0, len(page.Items))
	for _, item := range page.Items {
		items = append(items, JournalEntry{
			ID: item.ID, RecordedAtMs: item.RecordedAtMs, Subject: JournalSubject(item.Subject),
			ActorID: item.ActorID, RecipientID: item.RecipientID, Action: item.Action, Outcome: item.Outcome,
			Reason: item.Reason, ConfigurationRevision: item.ConfigurationRevision, TimeZone: item.TimeZone,
			Sources: item.Sources,
		})
	}
	return JournalView{
		SchemaVersion: 1, ObservedAtMs: query.NowMs, Subject: JournalSubject(query.Subject),
		Items: items, NextBefore: page.NextBefore,
		Coverage: JournalCoverage{
			RetentionMs: 30 * core.RetentionDayMs, RetainedAfterMs: page.RetainedAfterMs,
			LiveProducers: true, Producers: journalProducers(),
		},
	}, nil
}

// journalProducers is native read.rs's fixed producer list for every why
// subject, in its order.
func journalProducers() []string {
	return []string{"receiving_hold", "digest_claim", "digest_settlement", "route_restricted",
		"route_grant", "talk_limit", "talk_resumed", "talk_hold_expired"}
}

func readFailure(err error) *core.RequestFailure {
	failure := readFailureCode(err)
	var input *core.OrchInputError
	if errors.As(err, &input) {
		located := *failure
		located.Input = input
		return &located
	}
	return failure
}

func readFailureCode(err error) *core.RequestFailure {
	var failure *core.RequestFailure
	if errors.As(err, &failure) {
		return failure
	}
	switch {
	case errors.Is(err, core.ErrOrchInput):
		return &core.RequestFailure{Code: "ORCH_INPUT_INVALID", Message: "Not done: one of the values is not valid, such as a time, a date or a page. Add --help to the same command to see what each value takes.", Status: 1}
	case errors.Is(err, core.ErrOrchLimit):
		return &core.RequestFailure{Code: "ORCH_LIMIT", Message: "This asks for too much at once. Choose a shorter time range or fewer agents.", Status: 1}
	case errors.Is(err, core.ErrOrchZone):
		return &core.RequestFailure{Code: "ORCH_TIME_ZONE", Message: "This time zone is not known. Use a name such as Asia/Taipei or UTC.", Status: 1}
	case errors.Is(err, core.ErrOrchMember):
		return &core.RequestFailure{Code: "ORCH_MEMBER_NOT_FOUND", Message: "No agent has this name, or it was removed. List them: tmt ls", Status: 3}
	}
	return &core.RequestFailure{Code: "ORCH_STORAGE_UNAVAILABLE", Message: "Could not read orchestration storage.", Status: 1}
}

// ReadOutputLimit is the native bounded orchestration document size shared
// with the local API transport, excluding the document's trailing newline.
const ReadOutputLimit = 12_648_448

func boundReadOutput(value any) *core.RequestFailure {
	encoded, err := json.Marshal(value)
	if err != nil {
		return readFailure(core.ErrOrchInput)
	}
	if len(encoded) > ReadOutputLimit {
		return readFailure(core.ErrOrchLimit)
	}
	return nil
}
