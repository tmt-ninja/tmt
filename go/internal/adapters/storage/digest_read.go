package storage

import (
	"context"
	"encoding/json/v2"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

const digestItemColumns = "i.sequence,i.created_at_ms,i.context_tokens_at_arrival,i.context_observed_at_ms,i.phase_at_arrival,i.request_id,i.kind,i.source,i.checklist_id"

type digestItemRow struct {
	core.DigestItem
	checklist *core.DigestChecklistID
}

func scanDigestItem(row scanner) (digestItemRow, error) {
	var item digestItemRow
	err := row.Scan(&item.Sequence, &item.CreatedAtMs, &item.ContextTokensAtArrival, &item.ContextObservedAtMs,
		&item.PhaseAtArrival, &item.RequestID, &item.Kind, &item.Source, &item.checklist)
	if err == nil && (!item.Kind.Valid() || !item.Source.Valid() || item.PhaseAtArrival != nil && !item.PhaseAtArrival.Valid() ||
		!safeTime(item.Sequence) || !safeTime(item.CreatedAtMs)) {
		err = errDigestEvidence
	}
	return item, err
}

func digestItems(r records, where string, args ...any) ([]digestItemRow, error) {
	return scanRows(r, "SELECT "+digestItemColumns+" FROM focus_items i JOIN request_attempts a USING(request_id) WHERE "+where, scanDigestItem, args...)
}

func hydrateDigestItems(r records, rows []digestItemRow, now uint64) ([]core.DigestItem, error) {
	items := make([]core.DigestItem, 0, len(rows))
	for _, row := range rows {
		item := row.DigestItem
		err := hydrateDigestItem(r, &item, now)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, nil
}

func hydrateDigestItem(r records, item *core.DigestItem, now uint64) error {
	attempt, err := r.Requests().FindByID(item.RequestID)
	if err != nil {
		return err
	}
	if attempt == nil {
		return errDigestEvidence
	}
	item.Originator = attempt.Originator
	item.SenderID = attempt.Originator.IdentityID
	if item.Source != core.DigestSourceIncoming {
		item.SenderID = attempt.Recipient
	}
	if item.SenderID != nil {
		sender, err := r.Identities().FindByID(*item.SenderID)
		if err != nil {
			return err
		}
		if sender != nil {
			item.SenderName = &sender.Name
		}
		item.FromUser, err = digestIsUser(r, *item.SenderID)
		if err != nil {
			return err
		}
	} else if attempt.Origin == core.RequestOriginAutomation {
		label, err := automationSenderLabel(r, item.RequestID)
		if err != nil {
			return err
		}
		item.SenderName = new(core.Name(label))
	}
	policy, err := deliveryPolicy(r, item.RequestID)
	if err != nil {
		return err
	}
	item.Urgent = policy.urgent
	item.RemoteDevice = policy.remoteDevice
	err = r.one(`SELECT CASE WHEN message_expires_at_ms>?2 AND message_bytes IS NOT NULL THEN message_text END,
		message_expires_at_ms FROM request_attempts WHERE request_id=?1`, item.RequestID, now).Scan(&item.Prompt, &item.PromptExpiresAtMs)
	if err != nil {
		return err
	}
	item.Final, err = projectFinal(r, *attempt, policy.mode, now)
	if err != nil {
		return err
	}
	if item.Final.Status == core.FinalRetained {
		if err := r.one("SELECT body FROM request_responses WHERE request_id=?", item.RequestID).Scan(&item.Final.Response); err != nil {
			return err
		}
	}
	if item.Source == core.DigestSourceIncoming && item.Prompt != nil && firstFinalRefusal(*attempt, policy.mode, now) == nil {
		item.Reply = &core.DigestReplyProof{Route: attempt.Route, Receipt: core.EncodeReceipt(attempt.RequestID, attempt.AttemptID, attempt.Route)}
		item.ThreadRoot, err = readRequestThreadRoot(r, item.RequestID, now)
	}
	return err
}

func validDigestPage(now, after, limit uint64) bool {
	return safeTime(now) && core.ValidJSSafeInteger(after) && limit > 0 && limit <= 128
}

func (s *Storage) ReadChecklist(ctx context.Context, q core.DigestChecklistQuery) (core.DigestChecklistPage, error) {
	if !validDigestPage(q.NowMs, q.After, q.Limit) {
		return core.DigestChecklistPage{}, digestInvalid()
	}
	var page core.DigestChecklistPage
	err := s.transact(ctx, true, func(r records) error {
		return readChecklistPage(r, q, &page)
	})
	if err != nil {
		return core.DigestChecklistPage{}, err
	}
	return page, nil
}

func readChecklistPage(r records, q core.DigestChecklistQuery, page *core.DigestChecklistPage) error {
	if _, err := digestIdentity(r, q.IdentityID); err != nil {
		return err
	}
	if q.ChecklistID != nil {
		selected, err := exactDigest(r, q.IdentityID, *q.ChecklistID)
		if err != nil {
			return err
		}
		page.SelectedChecklist = &selected.DigestChecklist
		if selected.Projection == core.DigestProjectionIncomingSummary {
			page.Total = selected.Summary.IncomingCount
			page.Items = []core.DigestItem{}
			return nil
		}
	}
	active, err := activeDigest(r, q.IdentityID)
	if err != nil {
		return err
	}
	if active != nil {
		page.ActiveChecklist = &active.DigestChecklist
	}
	user, err := digestIsUser(r, q.IdentityID)
	if err != nil || user {
		return err
	}
	// The unclaimed list is what the held count counts. A checklist keeps
	// every item it was sealed with.
	rule := digestAll
	if q.ChecklistID == nil {
		priorities, err := digestTables(r, false)
		if err != nil {
			return err
		}
		rule = digestWaits(priorities)
	}
	count, err := digestInventory(r, q.IdentityID, q.ChecklistID, rule, q.After, q.NowMs)
	if err != nil {
		return err
	}
	page.Total = count.HeldCount
	items, err := digestItems(r, digestScope+" AND "+rule+" ORDER BY i.sequence LIMIT ?5", q.IdentityID, q.ChecklistID, q.NowMs, q.After, q.Limit)
	if err != nil {
		return err
	}
	page.Items, err = hydrateDigestItems(r, items, q.NowMs)
	return err
}

// A pasted wake line may run its prompt callback before paste settlement.
const digestPromptHandoffOpen = `c.identity_id=?1 AND c.id=?2 AND c.projection='full' AND
	c.state IN ('claimed','delivered') AND c.opportunity='idle' AND c.confirmed_at_ms IS NULL`

func (s *Storage) ReadDigestPromptHandoff(ctx context.Context, q core.DigestChecklistQuery) (core.DigestPromptHandoffPage, error) {
	var page core.DigestPromptHandoffPage
	if q.ChecklistID == nil || !validDigestPage(q.NowMs, q.After, q.Limit) {
		return page, digestInvalid()
	}
	err := s.transact(ctx, true, func(r records) error {
		var open bool
		if err := r.one("SELECT EXISTS(SELECT 1 FROM focus_checklists c WHERE "+digestPromptHandoffOpen+
			" AND EXISTS (SELECT 1 FROM focus_items i WHERE i.checklist_id=c.id))",
			q.IdentityID, *q.ChecklistID).Scan(&open); err != nil || !open {
			return err
		}
		if err := readChecklistPage(r, q, &page.DigestChecklistPage); err != nil {
			return err
		}
		request, err := digestCaptureRequest(r, q.IdentityID, page.Items)
		page.CaptureRequest = request
		return err
	})
	return page, err
}

// digestCaptureRequest names the one request a managed Codex turn answers with
// its final message. A request with an earlier capture that can no longer bind
// keeps its reply command instead.
func digestCaptureRequest(r records, id core.IdentityID, items []core.DigestItem) (core.RequestID, error) {
	var request core.RequestID
	for _, item := range items {
		if item.Source != core.DigestSourceIncoming || item.Reply == nil {
			continue
		}
		if request != "" {
			return "", nil
		}
		request = item.RequestID
	}
	if request == "" {
		return "", nil
	}
	recipient, err := digestRecipientEvidence(r, id)
	if err != nil || recipient.rememberedDriver == nil || *recipient.rememberedDriver != core.DriverCodex {
		return "", err
	}
	managed, err := managedCodexReplyTarget(r, recipient)
	if err != nil || !managed {
		return "", err
	}
	var spent bool
	if err := r.one("SELECT EXISTS(SELECT 1 FROM request_passthrough WHERE request_id=? AND state<>'pending')", request).Scan(&spent); err != nil || spent {
		return "", err
	}
	return request, nil
}

var errDigestCaptureUnbound = errors.New("Digest reply capture could not bind the current turn")

// ConfirmDigestPromptHandoff records the context only after the exact prompt
// commits and has an encodable response. The current batch owns its inputs.
// A reply capture binds in this same write, so a checklist the hook did not
// hand over can never take the turn's final message as its answer.
func (s *Storage) ConfirmDigestPromptHandoff(ctx context.Context, q core.DigestPromptHandoff) (bool, error) {
	if !safeTime(q.NowMs) || q.CaptureRequest != "" && q.Prompt == "" {
		return false, digestInvalid()
	}
	var changed bool
	err := s.transact(ctx, false, func(r records) error {
		var err error
		changed, err = affectedOne(r.exec("UPDATE focus_checklists AS c SET confirmed_at_ms=?3 WHERE "+digestPromptHandoffOpen,
			q.IdentityID, q.ChecklistID, q.NowMs))
		if err != nil || !changed {
			return err
		}
		if q.CaptureRequest != "" {
			if err := bindDigestReplyCapture(r, q); err != nil {
				return err
			}
		}
		_, err = r.exec(`UPDATE capture_entries SET batch_id=(SELECT id FROM capture_batches WHERE identity_id=?1 AND closed_ms IS NULL)
			WHERE identity_id=?1 AND checklist_id=?2 AND kind='input'
			AND EXISTS(SELECT 1 FROM capture_batches WHERE identity_id=?1 AND closed_ms IS NULL)`, q.IdentityID, q.ChecklistID)
		return err
	})
	return changed && err == nil, err
}

// bindDigestReplyCapture ties the request to the turn the prompt just opened.
// One turn's final answers at most one request.
func bindDigestReplyCapture(r records, q core.DigestPromptHandoff) error {
	recipient, err := digestRecipientEvidence(r, q.IdentityID)
	if err != nil {
		return err
	}
	managed, err := managedCodexReplyTarget(r, recipient)
	if err != nil {
		return err
	}
	started := false
	if managed {
		started, err = startCaptureFor(r, q.CaptureRequest, q.Prompt, q.NowMs, false)
		if err != nil {
			return err
		}
	}
	if !started {
		return errDigestCaptureUnbound
	}
	bound, err := affectedOne(r.exec(`UPDATE request_passthrough AS p SET state='bound',bound_session=b.session_id,
			bound_turn=b.provider_turn,bound_at_ms=?3,prompt_text=?4
		FROM capture_batches b WHERE p.request_id=?2 AND p.state='pending' AND p.records_reply=1
			AND EXISTS(SELECT 1 FROM focus_items i WHERE i.checklist_id=?5 AND i.request_id=p.request_id)
			AND b.identity_id=?1 AND b.closed_ms IS NULL AND b.driver='codex'
			AND NOT EXISTS(SELECT 1 FROM request_passthrough o JOIN request_attempts a ON a.request_id=o.request_id
				WHERE a.recipient_identity_id=?1 AND o.state IN ('bound','answered') AND o.bound_session=b.session_id
					AND o.bound_turn IS b.provider_turn)`,
		q.IdentityID, q.CaptureRequest, q.NowMs, q.Prompt, q.ChecklistID))
	if err == nil && !bound {
		err = errDigestCaptureUnbound
	}
	return err
}

// DigestHandoffMissed looks only at the latest idle checklist this recipient
// was sent. A prompt hook confirms it and its items stay with it. A turn end
// that offers the items again takes them away, so a checklist without items was
// missed. A confirmed typed checklist therefore restores wake lines after a miss.
func (s *Storage) DigestHandoffMissed(ctx context.Context, id core.IdentityID) (bool, error) {
	var missed bool
	err := s.transact(ctx, true, func(r records) error {
		err := r.one(`SELECT c.confirmed_at_ms IS NULL OR NOT EXISTS(SELECT 1 FROM focus_items i WHERE i.checklist_id=c.id)
			FROM focus_checklists c WHERE c.identity_id=? AND c.opportunity='idle' AND c.projection='full' AND c.state='delivered'
			ORDER BY c.created_at_ms DESC,c.rowid DESC LIMIT 1`, id).Scan(&missed)
		if isNoRows(err) {
			return nil
		}
		return err
	})
	return missed, err
}

func (s *Storage) ReadHistory(ctx context.Context, q core.DigestChecklistQuery) (core.DigestHistoryPage, error) {
	if !validDigestPage(q.NowMs, q.After, q.Limit) {
		return core.DigestHistoryPage{}, digestInvalid()
	}
	var page core.DigestHistoryPage
	err := s.transact(ctx, true, func(r records) error {
		if _, err := digestIdentity(r, q.IdentityID); err != nil {
			return err
		}
		if q.ChecklistID != nil {
			if _, err := exactDigest(r, q.IdentityID, *q.ChecklistID); err != nil {
				return err
			}
		}
		var err error
		page, err = readDigestHistory(r, q)
		return err
	})
	if err != nil {
		return core.DigestHistoryPage{}, err
	}
	return page, nil
}

func readDigestHistory(r records, q core.DigestChecklistQuery) (core.DigestHistoryPage, error) {
	page := core.DigestHistoryPage{ObservedAtMs: q.NowMs, Checklists: make([]core.DigestHistoryRecord, 0)}
	if err := r.one("SELECT value FROM change_cursor WHERE id=1").Scan(&page.ThroughSequence); err != nil {
		return page, &readFailure{operation: "Read checklist history watermark", cause: err}
	}
	err := r.one(`SELECT MIN(settlement_sequence),COUNT(CASE WHEN settlement_sequence IS NULL AND state!='claimed' THEN 1 END)
		FROM focus_checklists WHERE identity_id=?`, q.IdentityID).Scan(&page.RetainedFromSequence, &page.LegacySettledCount)
	if err != nil {
		return page, &readFailure{operation: "Read retained checklist history evidence", cause: err}
	}
	_, page.DeliveredDigests, err = digestCounters(r, q.IdentityID)
	if err != nil {
		return page, err
	}

	budget, limit, itemAfter := uint64(128), q.Limit+1, uint64(0)
	if q.ChecklistID != nil {
		budget, limit, itemAfter = q.Limit, 1, q.After
	}
	rows, err := digestHistoryRows(r, q, limit)
	if err != nil {
		return page, err
	}
	for _, entry := range rows {
		retained, err := digestInventory(r, q.IdentityID, &entry.ChecklistID, digestAll, 0, q.NowMs)
		if err != nil {
			return page, err
		}
		entry.RetainedCount = retained.HeldCount
		remaining := retained
		if itemAfter > 0 {
			remaining, err = digestInventory(r, q.IdentityID, &entry.ChecklistID, digestAll, itemAfter, q.NowMs)
			if err != nil {
				return page, err
			}
		}
		if q.ChecklistID == nil && len(page.Checklists) > 0 && (uint64(len(page.Checklists)) >= q.Limit || remaining.HeldCount > budget) {
			last := page.Checklists[len(page.Checklists)-1].SettlementSequence
			page.NextAfter = &last
			break
		}
		items, err := digestItems(r, digestScope+" ORDER BY i.sequence LIMIT ?5", q.IdentityID, &entry.ChecklistID, q.NowMs, itemAfter, budget)
		if err != nil {
			return page, err
		}
		entry.Items = make([]core.DigestItemEvidence, 0, len(items))
		for _, item := range items {
			entry.Items = append(entry.Items, item.DigestItemEvidence)
		}
		if uint64(len(items)) < remaining.HeldCount && len(items) > 0 {
			last := items[len(items)-1].Sequence
			entry.NextItemAfter = &last
		}
		budget -= uint64(len(items))
		page.Checklists = append(page.Checklists, entry)
	}
	return page, nil
}

func digestHistoryRows(r records, q core.DigestChecklistQuery, limit uint64) ([]core.DigestHistoryRecord, error) {
	statement, err := r.tx.PrepareContext(r.ctx, "SELECT "+digestChecklistColumns+`,settlement_sequence,settled_at_ms,discipline
		FROM focus_checklists WHERE identity_id=?1 AND settlement_sequence IS NOT NULL
		AND ((?2 IS NULL AND settlement_sequence>?3) OR id=?2) ORDER BY settlement_sequence LIMIT ?4`)
	if err != nil {
		return nil, &readFailure{operation: "Prepare checklist history", cause: err}
	}
	defer statement.Close()
	rows, err := statement.QueryContext(r.ctx, q.IdentityID, q.ChecklistID, q.After, limit)
	if err != nil {
		return nil, &readFailure{operation: "Read checklist history", cause: err}
	}
	history, err := collectRows(rows, scanDigestHistoryRecord)
	if err != nil {
		return nil, &readFailure{operation: "Read checklist history", cause: err}
	}
	return history, nil
}

func scanDigestHistoryRecord(row scanner) (core.DigestHistoryRecord, error) {
	var c digestChecklistRow
	var h core.DigestHistoryRecord
	fields := c.fields()
	var discipline []byte
	err := row.Scan(append(fields, &h.SettlementSequence, &h.SettledAtMs, &discipline)...)
	if err == nil && discipline != nil {
		err = json.Unmarshal(discipline, &h.Discipline)
	}
	if err == nil {
		err = c.validate()
	}
	if err == nil && c.State == core.DigestStateClaimed {
		err = errDigestEvidence
	}
	h.ChecklistID, h.ClaimedAtMs, h.SealedCount, h.Opportunity, h.Outcome, h.Summary = c.ID, c.CreatedAtMs, c.sealed, c.opportunity, c.State, c.Summary
	return h, err
}
