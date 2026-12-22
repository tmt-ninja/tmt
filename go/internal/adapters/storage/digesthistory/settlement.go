package digesthistory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

const EstimateMethod = "context-input-avoided-v1"

type SettlementInput struct {
	Sequence               uint64  `json:"sequence"`
	CreatedAtMs            uint64  `json:"createdAtMs"`
	ContextTokensAtArrival *uint64 `json:"contextTokensAtArrival"`
	ContextObservedAtMs    *uint64 `json:"contextObservedAtMs"`
	PhaseAtArrival         *string `json:"phaseAtArrival,omitempty"`
}

type Projection struct {
	Kind          string `json:"kind"`
	IncomingCount uint64 `json:"incomingCount"`
	UrgentCount   uint64 `json:"urgentCount"`
}

type Settlement struct {
	Projection         *Projection       `json:"projection,omitempty"`
	ChecklistID        string            `json:"checklistId"`
	SettlementSequence uint64            `json:"settlementSequence"`
	ClaimedAtMs        uint64            `json:"claimedAtMs"`
	SettledAtMs        *uint64           `json:"settledAtMs"`
	Outcome            string            `json:"outcome"`
	Opportunity        *string           `json:"opportunity"`
	SealedCount        *uint64           `json:"sealedCount"`
	RetainedCount      uint64            `json:"retainedCount"`
	MembershipComplete bool              `json:"membershipComplete"`
	Items              []SettlementInput `json:"items"`
	NextItemAfter      *uint64           `json:"nextItemAfter"`
}

type Estimate struct {
	Tokens  *uint64
	Avoided *uint64
	Gap     string
}

func validNumbers(values ...*uint64) bool {
	for _, n := range values {
		if n != nil && !core.ValidJSSafeInteger(*n) {
			return false
		}
	}
	return true
}

func (event Settlement) validate() error {
	if value := event.Projection; value != nil &&
		(value.Kind != "incoming_summary" || value.IncomingCount == 0 || value.UrgentCount > value.IncomingCount ||
			event.SealedCount == nil || *event.SealedCount != value.IncomingCount) {
		return invalid("Invalid summary projection")
	}
	if !core.ValidUUID(event.ChecklistID) || event.SettlementSequence == 0 ||
		!validNumbers(&event.SettlementSequence, &event.ClaimedAtMs, event.SettledAtMs, event.SealedCount, &event.RetainedCount, event.NextItemAfter) ||
		(event.Outcome != "delivered" && event.Outcome != "definitely_unsent" && event.Outcome != "uncertain") ||
		(event.Opportunity != nil && *event.Opportunity != "turn_boundary" && *event.Opportunity != "idle") ||
		(event.Outcome == "delivered" && event.SealedCount != nil && *event.SealedCount == 0) ||
		uint64(len(event.Items)) > event.RetainedCount || event.Items == nil ||
		(event.MembershipComplete && (event.SealedCount == nil || *event.SealedCount != event.RetainedCount)) {
		return invalid("Invalid checklist history event")
	}
	var previous uint64
	for _, item := range event.Items {
		if item.Sequence <= previous || !validNumbers(&item.Sequence, &item.CreatedAtMs, item.ContextTokensAtArrival, item.ContextObservedAtMs) {
			return invalid("Invalid checklist history event")
		}
		previous = item.Sequence
	}
	return nil
}

func (event Settlement) Estimate() Estimate {
	zero := uint64(0)
	if event.Projection != nil {
		return Estimate{Gap: "incoming_summary"}
	}
	if event.Outcome != "delivered" {
		return Estimate{Tokens: &zero, Avoided: &zero}
	}
	var avoided *uint64
	if event.SealedCount != nil {
		value := *event.SealedCount - min(1, *event.SealedCount)
		avoided = &value
		if *event.SealedCount == 1 {
			return Estimate{Tokens: &zero, Avoided: avoided}
		}
	}
	if !event.MembershipComplete || event.NextItemAfter != nil || event.SealedCount == nil || *event.SealedCount != uint64(len(event.Items)) {
		return Estimate{Avoided: avoided, Gap: "incomplete_membership"}
	}
	total := uint64(0)
	for i, item := range event.Items {
		if i == 0 {
			continue
		}
		if item.ContextTokensAtArrival == nil {
			return Estimate{Avoided: avoided, Gap: "missing_context"}
		}
		total += *item.ContextTokensAtArrival
		if !core.ValidJSSafeInteger(total) {
			return Estimate{Avoided: avoided, Gap: "unsafe_arithmetic"}
		}
	}
	return Estimate{Tokens: &total, Avoided: avoided}
}

type Page struct {
	Identity     string
	ObservedAtMs uint64
	Through      uint64
	Delivered    uint64
	Checklists   []Settlement
	NextAfter    *uint64
}

func ParsePage(data []byte, identity string) (Page, error) {
	var doc struct {
		Identity   string            `json:"identityId"`
		Observed   *uint64           `json:"observedAtMs"`
		Through    *uint64           `json:"throughSequence"`
		Delivered  *uint64           `json:"deliveredDigests"`
		Checklists []json.RawMessage `json:"checklists"`
		Next       *uint64           `json:"nextAfter"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return Page{}, invalid(err.Error())
	}
	if doc.Identity != identity || doc.Observed == nil || doc.Through == nil || doc.Delivered == nil ||
		!validNumbers(doc.Observed, doc.Through, doc.Delivered, doc.Next) || doc.Checklists == nil || len(doc.Checklists) > 128 {
		return Page{}, invalid("Invalid checklist history page")
	}
	page := Page{doc.Identity, *doc.Observed, *doc.Through, *doc.Delivered, make([]Settlement, 0, len(doc.Checklists)), doc.Next}
	count, previous := 0, uint64(0)
	for _, entry := range doc.Checklists {
		event, err := parseSettlement(entry)
		if err != nil {
			return Page{}, err
		}
		count += len(event.Items)
		if count > 128 || event.SettlementSequence <= previous || event.SettlementSequence > page.Through {
			return Page{}, invalid("Invalid checklist history page")
		}
		previous = event.SettlementSequence
		page.Checklists = append(page.Checklists, event)
	}
	return page, nil
}

func parseSettlement(data []byte) (Settlement, error) {
	var required struct {
		Claimed  *uint64 `json:"claimedAtMs"`
		Retained *uint64 `json:"retainedCount"`
		Complete *bool   `json:"membershipComplete"`
		Items    []struct {
			Created *uint64 `json:"createdAtMs"`
		} `json:"items"`
		Projection *struct {
			Urgent *uint64 `json:"urgentCount"`
		} `json:"projection"`
	}
	var event Settlement
	if err := json.Unmarshal(data, &required); err != nil {
		return event, invalid(err.Error())
	}
	if err := json.Unmarshal(data, &event); err != nil {
		return event, invalid(err.Error())
	}
	if required.Claimed == nil || required.Retained == nil || required.Complete == nil ||
		(required.Projection != nil && required.Projection.Urgent == nil) {
		return event, invalid("Invalid checklist history event")
	}
	for _, item := range required.Items {
		if item.Created == nil {
			return event, invalid("Invalid checklist history event")
		}
	}
	return event, event.validate()
}

func (s *Store) Cursor(ctx context.Context, id string) (*uint64, error) {
	var value uint64
	err := s.db.QueryRowContext(ctx, "SELECT cursor FROM members WHERE id=?", id).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !validNumbers(&value) {
		return nil, invalid("Unsafe history watermark")
	}
	return &value, nil
}

func (s *Store) Baseline(ctx context.Context, id string, now, sequence, counter uint64) error {
	if !validNumbers(&now, &sequence, &counter) {
		return invalid("Unsafe history watermark")
	}
	return s.write(ctx, func(conn *sql.Conn) error {
		_, err := conn.ExecContext(ctx, "INSERT OR IGNORE INTO members(id,started,through,cursor,counter,tokens,avoided,raw_from) VALUES(?1,?2,?2,?3,?4,0,0,?2)", id, now, sequence, counter)
		return err
	})
}

func optionalSum(a, b *uint64) *uint64 {
	if a == nil || b == nil || !validNumbers(a, b) {
		return nil
	}
	value := *a + *b
	if !validNumbers(&value) {
		return nil
	}
	return &value
}

func (s *Store) Record(ctx context.Context, id string, event Settlement, now uint64) error {
	if err := event.validate(); err != nil {
		return err
	}
	if !validNumbers(&now) {
		return invalid("Unsafe collection timestamp")
	}
	inputs, err := output.Marshal(event)
	if err != nil {
		return err
	}
	if len(inputs) > 1<<20 {
		return invalid("History event exceeds 1 MiB")
	}
	return s.write(ctx, func(conn *sql.Conn) error {
		var cursor, through uint64
		var oldTokens, oldAvoided *uint64
		if err := conn.QueryRowContext(ctx, "SELECT cursor,through,tokens,avoided FROM members WHERE id=?", id).Scan(&cursor, &through, &oldTokens, &oldAvoided); err != nil {
			return err
		}
		if !validNumbers(&cursor, &through, oldTokens, oldAvoided) {
			return invalid("Unsafe history watermark")
		}
		if event.SettlementSequence <= cursor {
			return nil
		}
		estimate := event.Estimate()
		clockGap := event.SettledAtMs == nil || *event.SettledAtMs < through || *event.SettledAtMs > now || *event.SettledAtMs < event.ClaimedAtMs
		gap := estimate.Gap
		if clockGap {
			gap = "clock_discontinuity"
		}
		delivered := event.Outcome == "delivered"
		if _, err := conn.ExecContext(ctx, `INSERT INTO events(identity_id,checklist_id,sequence,settled,collected,delivered,tokens,avoided,gap,method,decision,inputs)
			VALUES(?,?,?,?,?,?,?,?,NULLIF(?,''),?,NULL,?)`, id, event.ChecklistID, event.SettlementSequence, event.SettledAtMs,
			now, delivered, estimate.Tokens, estimate.Avoided, gap, EstimateMethod, string(inputs)); err != nil {
			return err
		}
		tokens, avoided := optionalSum(oldTokens, estimate.Tokens), optionalSum(oldAvoided, estimate.Avoided)
		if gap == "" && (tokens == nil || avoided == nil) {
			gap = "unsafe_arithmetic"
		}
		if _, err := conn.ExecContext(ctx, "UPDATE members SET cursor=?,pending=pending+?,tokens=?,avoided=?,gap=COALESCE(gap,NULLIF(?,'')) WHERE id=?",
			event.SettlementSequence, delivered, tokens, avoided, gap, id); err != nil {
			return err
		}
		if clockGap {
			if err := addGap(ctx, conn, id, through, max(now, through), "clock_discontinuity"); err != nil {
				return err
			}
		}
		return prune(ctx, conn, now, rawLimit, pageBudget)
	})
}

func addGap(ctx context.Context, conn *sql.Conn, id string, from, through uint64, reason string) error {
	_, err := conn.ExecContext(ctx, `INSERT INTO gaps VALUES(?,?,?,?) ON CONFLICT(identity_id,reason)
		DO UPDATE SET from_ms=MIN(from_ms,excluded.from_ms),through_ms=MAX(through_ms,excluded.through_ms)`, id, from, through, reason)
	return err
}

func (s *Store) Checkpoint(ctx context.Context, id string, now, sequence, counter uint64) error {
	if !validNumbers(&now, &sequence, &counter) {
		return invalid("Unsafe history watermark")
	}
	return s.write(ctx, func(conn *sql.Conn) error {
		var through, cursor, previous, pending uint64
		if err := conn.QueryRowContext(ctx, "SELECT through,cursor,counter,pending FROM members WHERE id=?", id).Scan(&through, &cursor, &previous, &pending); err != nil {
			return err
		}
		if !validNumbers(&through, &cursor, &previous, &pending) {
			return invalid("Unsafe history watermark")
		}
		reason := ""
		switch {
		case now < through || sequence < cursor || counter < previous:
			reason = "clock_or_store_discontinuity"
		case counter-previous != pending:
			reason = "missing_deliveries"
		}
		if reason != "" {
			if err := addGap(ctx, conn, id, min(through, now), max(through, now), reason); err != nil {
				return err
			}
			if _, err := conn.ExecContext(ctx, "UPDATE members SET tokens=NULL,avoided=NULL,gap=COALESCE(gap,?) WHERE id=?", reason, id); err != nil {
				return err
			}
		}
		if _, err := conn.ExecContext(ctx, "UPDATE members SET through=MAX(through,?),cursor=MAX(cursor,?),counter=?,pending=0 WHERE id=?",
			now, sequence, counter, id); err != nil {
			return err
		}
		return prune(ctx, conn, max(now, through), rawLimit, pageBudget)
	})
}
