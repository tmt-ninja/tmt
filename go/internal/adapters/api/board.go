package api

import (
	"context"
	"crypto/rand"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const (
	boardFlow    = "board.flow"
	boardMembers = "board.members"
	boardConfig  = "board.config"
	boardRooms   = "board.rooms"
	boardInbox   = "board.inbox"
)

// BoardReads binds the CLI's read-only projections without invoking another tmt.
type BoardReads struct {
	Members func(context.Context, *storage.Storage) (any, error)
	Config  func(context.Context) (any, error)
	Rooms   func(context.Context, *storage.Storage) (any, error)
	// Inbox takes an optional originator: only its items.
	Inbox func(context.Context, *storage.Storage, *core.Identity, *core.IdentityID, uint64) (any, error)
	// HeadlessCheck says why a member cannot go headless now, or nil.
	HeadlessCheck func(context.Context, *storage.Storage, core.IdentityID) (string, *HeadlessRefusal, error)
}

type boardFlowSnapshot struct {
	cursor   string
	revision storage.FlowRevision
}

// FlowRow is shared with x flow --json.
type FlowRow struct {
	SenderIdentityID    *core.IdentityID      `json:"senderIdentityId"`
	RecipientIdentityID *core.IdentityID      `json:"recipientIdentityId"`
	Kind                core.ExchangeFlowKind `json:"kind"`
	BucketStartMs       uint64                `json:"bucketStartMs"`
	Count               uint64                `json:"count"`
	Bytes               uint64                `json:"bytes"`
}

// FlowRows preserves null participants and returns an array for empty results.
func FlowRows(items []core.ExchangeFlowRow) []FlowRow {
	rows := make([]FlowRow, len(items))
	for i, row := range items {
		rows[i] = FlowRow(row)
	}
	return rows
}

// Omitting window preserves x flow --since 1h --bucket 30m. An explicit
// hour requests the board's rolling minute series instead.
func boardWindow(raw jsontext.Value) (storage.BoardFlowWindow, bool) {
	const minute = 60_000
	const hour = 60 * minute
	const coarse = core.ExchangeFlowBucketMs
	if raw == nil {
		return storage.BoardFlowWindow{WindowMs: hour, BucketMs: coarse}, true
	}
	var name string
	if json.Unmarshal(raw, &name) != nil {
		return storage.BoardFlowWindow{}, false
	}
	window, ok := map[string]storage.BoardFlowWindow{
		"60s": {WindowMs: minute, BucketMs: 1000},
		"5m":  {WindowMs: 5 * minute, BucketMs: 5000},
		"10m": {WindowMs: 10 * minute, BucketMs: 10000},
		"30m": {WindowMs: 30 * minute, BucketMs: 30000},
		"1h":  {WindowMs: hour, BucketMs: minute},
		"3h":  {WindowMs: 3 * hour, BucketMs: coarse},
		"6h":  {WindowMs: 6 * hour, BucketMs: coarse},
		"1d":  {WindowMs: core.RetentionDayMs, BucketMs: coarse},
		"7d":  {WindowMs: 7 * core.RetentionDayMs, BucketMs: coarse},
		"30d": {WindowMs: 30 * core.RetentionDayMs, BucketMs: coarse},
	}[name]
	return window, ok
}

type boardFlowDocument struct {
	Kinds        []core.ExchangeFlowKind `json:"kinds"`
	Cursor       string                  `json:"cursor"`
	Unchanged    bool                    `json:"unchanged"`
	ObservedAtMs uint64                  `json:"observedAtMs"`
	SinceMs      uint64                  `json:"sinceMs"`
	BucketMs     uint64                  `json:"bucketMs"`
	Rows         []FlowRow               `json:"rows,omitzero"`
}

func (s *requestSession) respondBoard(ctx context.Context, req Request, now uint64) (any, *Fault) {
	if req.Operation == boardFlow {
		return s.readBoardFlow(ctx, req.Input, now)
	}
	if req.Operation == boardInbox {
		return s.readBoardInbox(ctx, req.Input)
	}
	if !emptyObject(req.Input) {
		return nil, invalid()
	}
	var doc any
	var err error
	switch req.Operation {
	case boardMembers, boardRooms:
		read := s.board.Members
		if req.Operation == boardRooms {
			read = s.board.Rooms
		}
		if read == nil {
			return nil, unavailable()
		}
		if fault := s.open(ctx); fault != nil {
			return nil, fault
		}
		doc, err = read(ctx, s.store)
	case boardConfig:
		if s.board.Config == nil {
			return nil, unavailable()
		}
		doc, err = s.board.Config(ctx)
	default:
		return nil, invalid()
	}
	if err != nil || ctx.Err() != nil {
		return nil, unavailable()
	}
	return doc, nil
}

func (s *requestSession) readBoardInbox(ctx context.Context, raw jsontext.Value) (any, *Fault) {
	var input struct {
		ID         core.IdentityID `json:"identityId"`
		Originator jsontext.Value  `json:"originatorId"`
		Limit      jsontext.Value  `json:"limit"`
	}
	if !decodeObject(raw, &input) || !core.IsCanonicalIdentityID(string(input.ID)) {
		return nil, invalid()
	}
	var originator *core.IdentityID
	if input.Originator != nil {
		if json.Unmarshal(input.Originator, &originator) != nil || originator == nil || !core.IsCanonicalIdentityID(string(*originator)) {
			return nil, invalid()
		}
	}
	var limit uint64 // zero selects the CLI default only when omitted
	if input.Limit != nil && (json.Unmarshal(input.Limit, &limit) != nil || limit < 1 || limit > 200) {
		return nil, invalid()
	}
	if s.board.Inbox == nil {
		return nil, unavailable()
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	var recipient *core.Identity
	if err := s.store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		recipient, err = tx.Identities().FindByID(input.ID)
		return err
	}); err != nil {
		return nil, unavailable()
	}
	if recipient == nil {
		return nil, &Fault{Code: "IDENTITY_NOT_FOUND", Message: "The inbox identity was not found."}
	}
	doc, err := s.board.Inbox(ctx, s.store, recipient, originator, limit)
	if err != nil || ctx.Err() != nil {
		return nil, unavailable()
	}
	return doc, nil
}

func (s *requestSession) readBoardFlow(ctx context.Context, raw jsontext.Value, now uint64) (any, *Fault) {
	var input struct {
		Cursor jsontext.Value `json:"cursor"`
		Window jsontext.Value `json:"window"`
	}
	if !decodeObject(raw, &input) {
		return nil, invalid()
	}
	window, ok := boardWindow(input.Window)
	if !ok {
		return nil, invalid()
	}
	var previous *storage.FlowRevision
	if input.Cursor != nil {
		var token string
		if json.Unmarshal(input.Cursor, &token) != nil || strings.TrimSpace(token) == "" || len(token) > 256 {
			return nil, invalid()
		}
		if token == s.flow.cursor {
			previous = &s.flow.revision
		}
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	report, next, err := s.store.ReadBoardFlow(ctx, now, window, previous)
	if err != nil {
		return nil, unavailable()
	}
	doc := boardFlowDocument{ObservedAtMs: now, SinceMs: report.SinceMs, BucketMs: window.BucketMs,
		Kinds:     []core.ExchangeFlowKind{core.ExchangeFlowTalk, core.ExchangeFlowReply},
		Unchanged: previous != nil && *previous == next}
	if window.BucketMs == core.ExchangeFlowBucketMs {
		doc.Kinds = append(doc.Kinds, core.ExchangeFlowResult, core.ExchangeFlowAck)
	}
	if !doc.Unchanged {
		s.flow = boardFlowSnapshot{cursor: rand.Text(), revision: next}
		doc.Rows = FlowRows(report.Rows)
	}
	doc.Cursor = s.flow.cursor
	return doc, nil
}
