package storage

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

type digestEligibility struct {
	priorities   bool
	idlePriority bool
	through      uint64
	selection    string
	pending      string
	receiving    digestReceiving
}

const digestAll = "1"
const digestIncoming = "i.source='incoming'"
const digestUrgent = digestIncoming + " AND EXISTS(SELECT 1 FROM request_delivery_policies p WHERE p.request_id=i.request_id AND p.urgent=1)"
const digestNotices = "i.source!='incoming'"
const digestNone = "0"
const digestPending = "i.identity_id=?1 AND i.checklist_id IS NULL AND i.sequence<=?2 AND a.retention_expires_at_ms>?3"
const digestUnconfirmed = "c.identity_id=?1 AND c.projection='full' AND c.state='delivered' AND c.opportunity='idle' AND c.confirmed_at_ms IS NULL"

func digestPendingRange() digestEligibility {
	return digestEligibility{through: core.MaxJSSafeInteger, selection: digestAll, pending: digestPending + " AND " + digestStillWaiting}
}

func digestEligibilityFor(r records, identity *core.Identity, policy *core.DigestPolicy, cal digestCalendar, op core.DigestOpportunity, now uint64) (digestEligibility, error) {
	var read digestEligibilityReader
	return read.eligibility(r, identity, policy, cal, op, now, nil)
}

// A reader belongs to one SQLite snapshot. Validate the optional priority
// schema only when eligibility is first needed (claimed rows skip it).
// A single claim or preview gets its own reader.
type digestEligibilityReader struct {
	priorities *bool
	members    []core.IdentityID
	policy     *core.OrchPolicySnapshot
}

func (read *digestEligibilityReader) eligibility(r records, identity *core.Identity, policy *core.DigestPolicy, cal digestCalendar, op core.DigestOpportunity, now uint64, dueThrough *uint64) (digestEligibility, error) {
	e := digestPendingRange()
	if read.priorities == nil {
		present, err := digestTables(r, false)
		if err != nil {
			return e, err
		}
		read.priorities = &present
	}
	e.priorities = *read.priorities
	user, err := digestIsUser(r, identity.ID)
	if err != nil || user {
		e.through = 0
		return e, err
	}
	active := policy != nil && policy.UntilMs > now
	// Notices batch only while a policy holds them. Without one, or from the
	// policy's owner, they were never held, only handed over through the hook.
	batched := digestNone
	if active {
		batched = "i.source!='incoming' AND a.recipient_identity_id IS NOT (SELECT owner_identity_id FROM focus_policies WHERE identity_id=?1)"
	}
	if e.priorities && op == core.DigestOpportunityTurnBoundary {
		e.pending += " AND NOT EXISTS(SELECT 1 FROM digest_priorities dp WHERE dp.request_id=i.request_id AND (" + batched + "))"
	} else if e.priorities && op == core.DigestOpportunityIdle {
		e.pending += " AND NOT EXISTS(SELECT 1 FROM digest_priorities dp WHERE dp.request_id=i.request_id AND (" + batched + " AND i.created_at_ms-i.created_at_ms%600000+600000>?3))"
	}
	if active {
		e.receiving, err = read.receiving(r, identity, cal, now)
		if err != nil {
			return e, err
		}
	}
	var marker bool
	if err := r.one("SELECT EXISTS(SELECT 1 FROM orchestration_pending_wakes WHERE identity_id=?)", identity.ID).Scan(&marker); err != nil {
		return e, err
	}
	switch {
	case marker && (e.receiving.mode == core.OrchReceivingHold || e.receiving.mode == core.OrchReceivingUrgent):
		e.selection = digestNone
	case marker:
		e.selection = digestNotices
		if e.priorities {
			e.selection = digestNoticesOrLow
		}
	case e.receiving.mode == core.OrchReceivingUrgent:
		e.selection = digestUrgent
	}
	switch {
	case e.receiving.mode == core.OrchReceivingHold:
		e.through = 0
	case op == core.DigestOpportunityIdle && active && e.receiving.mode != core.OrchReceivingDirect:
		if dueThrough != nil {
			e.through = *dueThrough
		} else {
			e.through, _, err = digestCounters(r, identity.ID)
		}
	}
	// The ordinary due watermark is independent of a low message's deadline.
	// Through remains a hard bound on the page the transport actually fitted.
	// Without a live policy, direct prompt-hook announcements are due now.
	if active && e.priorities && op == core.DigestOpportunityIdle && (e.selection == digestAll || e.selection == digestNoticesOrLow) && e.receiving.mode != core.OrchReceivingHold {
		e.idlePriority = true
		if e.through < core.MaxJSSafeInteger {
			e.pending += fmt.Sprintf(" AND (i.sequence<=%d OR (%s))", e.through, digestLow)
			e.through = core.MaxJSSafeInteger
		}
	}
	return e, err
}

const digestLow = digestIncoming + " AND EXISTS(SELECT 1 FROM digest_priorities dp WHERE dp.request_id=i.request_id AND dp.effective='low')"

const digestNoticesOrLow = digestNotices + " OR (" + digestLow + ")"

func (e digestEligibility) opener() string {
	if e.idlePriority {
		return digestOpens + " AND NOT (" + digestIncoming + " AND EXISTS(SELECT 1 FROM digest_priorities dp WHERE dp.request_id=i.request_id AND dp.effective='low' AND dp.eligible_ms>?3))"
	}
	return digestOpens
}

func (e digestEligibility) selectedFrom() string {
	return " FROM focus_items i JOIN request_attempts a USING(request_id) WHERE " + e.pending + " AND (" + e.selection + ")"
}

// Quiet results may join a delivery but cannot open one. Apply this to
// the selected prefix, after the opportunity, watermark and priority gates.
const digestOpens = `NOT (i.source='result' AND EXISTS(SELECT 1 FROM quiet_responses q WHERE q.request_id=i.request_id))`

func digestSelectedCount(r records, id core.IdentityID, e digestEligibility, now uint64) (core.DigestDue, error) {
	var count core.DigestDue
	total := "CASE WHEN MAX(" + e.opener() + ") THEN COUNT(*) ELSE 0 END"
	err := r.one("SELECT "+total+",COALESCE(MAX(i.sequence),0)"+e.selectedFrom(),
		id, e.through, now).Scan(&count.HeldCount, &count.ThroughSequence)
	return count, err
}

func digestWakeableCount(r records, id core.IdentityID, e digestEligibility, now uint64) (uint64, error) {
	count, err := digestSelectedCount(r, id, e, now)
	return count.HeldCount, err
}

// Preview includes unconfirmed and stale items still attached to earlier
// checklists. Check the exact fitted page without releasing them on a read.
func digestPreviewOpens(r records, items []digestItemRow) (bool, error) {
	if len(items) == 0 {
		return false, nil
	}
	sequences := make([]uint64, 0, len(items))
	for _, item := range items {
		if item.Source != core.DigestSourceResult {
			return true, nil
		}
		sequences = append(sequences, item.Sequence)
	}
	encoded, err := json.Marshal(sequences)
	if err != nil {
		return false, err
	}
	var opens bool
	err = r.one("SELECT EXISTS(SELECT 1 FROM focus_items i WHERE i.sequence IN (SELECT value FROM json_each(?)) AND "+digestOpens+")", string(encoded)).Scan(&opens)
	return opens, err
}

func (s *Storage) ReadStats(ctx context.Context, q core.DigestIdentityQuery) ([]core.DigestStats, error) {
	if !safeTime(q.NowMs) || len(q.IdentityIDs) == 0 || len(q.IdentityIDs) > 256 {
		return nil, digestInvalid()
	}
	cal, err := s.loadDigestCalendar(ctx)
	if err != nil {
		return nil, err
	}
	read := digestEligibilityReader{members: q.IdentityIDs}
	return digestBatch(s, ctx, q, func(r records, i *core.Identity) (core.DigestStats, error) {
		return read.stats(r, i, cal, q.NowMs)
	})
}

func (read *digestEligibilityReader) stats(r records, identity *core.Identity, cal digestCalendar, now uint64) (core.DigestStats, error) {
	id := identity.ID
	stats := core.DigestStats{IdentityID: id, ObservedAtMs: now}
	view, err := digestPolicyView(r, id, now)
	if err != nil {
		return stats, err
	}
	stats.HeldCount = view.HeldCount
	var oldest *uint64
	err = r.one(`SELECT MIN(i.created_at_ms) FROM focus_items i JOIN request_attempts a USING(request_id)
		WHERE i.identity_id=?1 AND a.retention_expires_at_ms>?2 AND
		(i.checklist_id IS NULL OR i.checklist_id=(SELECT id FROM focus_checklists WHERE identity_id=?1 AND state='claimed'))`,
		id, now).Scan(&oldest)
	if err != nil {
		return stats, err
	}
	if oldest != nil {
		age := subtractUsageMs(now, *oldest)
		stats.OldestHeldAgeMs = &age
	}
	var through uint64
	through, stats.DeliveredDigests, err = digestCounters(r, id)
	if err != nil || view.ActiveChecklist != nil {
		return stats, err
	}
	eligible, err := read.eligibility(r, identity, view.Policy, cal, core.DigestOpportunityIdle, now, &through)
	if err != nil {
		return stats, err
	}
	if eligible.priorities && stats.HeldCount > 0 {
		// Keep the public inventory intact. Tick needs a separate ordinary
		// backlog so low arrivals cannot advance an interval or a count cap.
		err = r.one(`SELECT COUNT(dp.request_id), MIN(dp.eligible_ms),
			MIN(CASE WHEN dp.request_id IS NULL THEN i.created_at_ms END)
			FROM focus_items i JOIN request_attempts a USING(request_id)
			LEFT JOIN digest_priorities dp ON dp.request_id=i.request_id AND i.source='incoming' AND dp.effective='low'
			WHERE `+digestPendingRange().pending, id, core.MaxJSSafeInteger, now).
			Scan(&stats.LowCount, &stats.LowDeadlineMs, &stats.OldestNonLowAtMs)
		if err != nil {
			return stats, err
		}
		if stats.LowCount == 0 {
			stats.OldestNonLowAtMs = nil
		}
	}
	stats.DueCount, err = digestWakeableCount(r, id, eligible, now)
	if err != nil {
		return stats, err
	}
	switch {
	case stats.DueCount > 0:
		stats.NextEligibleAtMs = &now
	case view.HeldCount > 0:
		if eligible.priorities {
			var boundary *uint64
			if err := r.one(`SELECT MIN(CASE WHEN i.source='incoming' THEN dp.eligible_ms ELSE i.created_at_ms-i.created_at_ms%600000+600000 END)
 FROM focus_items i JOIN digest_priorities dp USING(request_id) JOIN request_attempts a USING(request_id)
 WHERE `+digestPendingRange().pending+` AND (dp.effective='low' OR i.source!='incoming') AND `+digestOpens, id, core.MaxJSSafeInteger, now).Scan(&boundary); err != nil {
				return stats, err
			}
			if boundary != nil {
				eligible.receiving.consider(now, *boundary)
			}
		}
		if view.Policy != nil {
			eligible.receiving.consider(now, view.Policy.UntilMs)
		}
		if eligible.receiving.nextChange != nil {
			// A policy transition cannot release quiet results alone. Look
			// beyond the current watermark for a still-pending companion.
			future := digestPendingRange()
			count, err := digestWakeableCount(r, id, future, now)
			if err != nil {
				return stats, err
			}
			if count > 0 {
				stats.NextEligibleAtMs = eligible.receiving.nextChange
			}
		}
	}
	return stats, nil
}

func (s *Storage) ClaimableItems(ctx context.Context, q core.DigestClaimableQuery) (core.DigestChecklistPage, error) {
	if !validDigestPage(q.NowMs, 0, q.Limit) || !q.Opportunity.Valid() {
		return core.DigestChecklistPage{}, digestInvalid()
	}
	cal, err := s.loadDigestCalendar(ctx)
	if err != nil {
		return core.DigestChecklistPage{}, err
	}
	var page core.DigestChecklistPage
	err = s.transact(ctx, true, func(r records) error {
		identity, err := digestIdentity(r, q.IdentityID)
		if err != nil {
			return err
		}
		policy, err := digestPolicy(r, identity.ID)
		if err != nil {
			return err
		}
		e, err := digestEligibilityFor(r, identity, policy, cal, q.Opportunity, q.NowMs)
		if err != nil {
			return err
		}
		active, err := activeDigest(r, identity.ID)
		if err != nil {
			return err
		}
		if active != nil {
			page.ActiveChecklist = &active.DigestChecklist
		}
		if q.Opportunity == core.DigestOpportunityIdle {
			// Do not hydrate a passenger-only page. If the prefix is too long,
			// start at the first opener so a full queue of low items cannot stall it.
			if err := r.one("SELECT COALESCE(MIN(i.sequence),0)"+e.selectedFrom()+" AND "+e.opener(), identity.ID, e.through, q.NowMs).Scan(&page.FirstIdleOpener); err != nil || page.FirstIdleOpener == 0 {
				return err
			}
		}
		selected, err := digestItems(r, e.pending+" AND ("+e.selection+") ORDER BY i.sequence LIMIT ?4", identity.ID, e.through, q.NowMs, q.Limit)
		if err != nil {
			return err
		}
		if len(selected) != 0 && selected[len(selected)-1].Sequence < page.FirstIdleOpener {
			selected, err = digestItems(r, e.pending+" AND ("+e.selection+") AND i.sequence>=?5 ORDER BY i.sequence LIMIT ?4", identity.ID, e.through, q.NowMs, q.Limit, page.FirstIdleOpener)
			if err != nil {
				return err
			}
		}
		if q.Opportunity == core.DigestOpportunityTurnBoundary && e.through > 0 {
			reoffers, _, err := digestUnconfirmedItems(r, identity.ID, q.NowMs)
			if err != nil {
				return err
			}
			stale, err := digestStale(r, identity.ID, q.NowMs)
			if err != nil {
				return err
			}
			if stale != nil && stale.Projection == core.DigestProjectionFull {
				items, err := digestWorthOffering(r, identity.ID, &stale.ID, q.NowMs)
				if err != nil {
					return err
				}
				reoffers = append(reoffers, items...)
			}
			for _, item := range reoffers {
				eligible, err := digestItemSelected(r, item, e)
				if err != nil {
					return err
				}
				if eligible {
					selected = append(selected, item)
				}
			}
			slices.SortFunc(selected, func(a, b digestItemRow) int {
				if a.Sequence < b.Sequence {
					return -1
				}
				if a.Sequence > b.Sequence {
					return 1
				}
				return 0
			})
		}
		page.Total = uint64(len(selected))
		selected = selected[:min(uint64(len(selected)), q.Limit)]
		if q.Opportunity == core.DigestOpportunityTurnBoundary {
			opens, err := digestPreviewOpens(r, selected)
			if err != nil {
				return err
			}
			if !opens {
				page.Total = 0
				selected = nil
			}
		}
		page.Items, err = hydrateDigestItems(r, selected, q.NowMs)
		return err
	})
	if err != nil {
		return core.DigestChecklistPage{}, err
	}
	return page, nil
}

func digestItemSelected(r records, item digestItemRow, e digestEligibility) (bool, error) {
	if item.Sequence > e.through {
		return false, nil
	}
	// Reoffer low incoming items on Stop. Replies keep their own batching rule.
	if e.priorities && item.Source != core.DigestSourceIncoming {
		var batched bool
		if err := r.one("SELECT EXISTS(SELECT 1 FROM digest_priorities WHERE request_id=?)", item.RequestID).Scan(&batched); err != nil || batched {
			return false, err
		}
	}
	switch e.selection {
	case digestAll:
		return true, nil
	case digestNotices:
		return item.Source != core.DigestSourceIncoming, nil
	case digestNoticesOrLow:
		if item.Source != core.DigestSourceIncoming {
			return true, nil
		}
		var low bool
		err := r.one("SELECT EXISTS(SELECT 1 FROM digest_priorities WHERE request_id=? AND effective='low')", item.RequestID).Scan(&low)
		return low, err
	case digestUrgent:
		if item.Source != core.DigestSourceIncoming {
			return false, nil
		}
		p, err := deliveryPolicy(r, item.RequestID)
		return p.urgent, err
	default:
		return false, nil
	}
}

// Every claim opportunity filters held items before the preview limit and
// again when sealing, so work answered through the inbox or acknowledged
// outside Digest is never offered again. First delivery of an announcement
// does not require a reply receipt. Incoming attention acknowledgments alone
// do not discharge a request's reply obligation.
var digestStillWaiting = fmt.Sprintf(`((i.source='incoming' AND a.response_submitted_at_ms IS NULL AND a.withdrawn_at_ms IS NULL
	AND a.status IN ('sending','sent','queued','uncertain')
	AND (a.expires_at_ms>?3 OR a.prepared_at_ms>?3-%d))
	OR (i.source!='incoming' AND NOT (%s)))`, core.ResponseAcceptanceWindowMs, digestNoticeAcknowledged)

const digestNoticeAcknowledged = `a.originator_identity_id IS ?1 AND a.attention_revision>0 AND
	MAX(a.attention_acknowledged_revision,COALESCE((SELECT acknowledged_through FROM request_attention_identities
		WHERE identity_id=?1),0))>=a.attention_revision`

func digestOfferable(r records, id core.IdentityID, item digestItemRow, now uint64) (bool, error) {
	if item.Source == core.DigestSourceIncoming {
		a, err := r.Requests().FindByID(item.RequestID)
		if err != nil || a == nil {
			return false, err
		}
		p, err := deliveryPolicy(r, item.RequestID)
		return err == nil && firstFinalRefusal(*a, p.mode, now) == nil, err
	}
	var read bool
	err := r.one("SELECT EXISTS(SELECT 1 FROM request_attempts a WHERE a.request_id=?2 AND "+digestNoticeAcknowledged+")", id, item.RequestID).Scan(&read)
	return !read, err
}

func digestUnconfirmedItems(r records, id core.IdentityID, now uint64) ([]digestItemRow, uint64, error) {
	items, err := digestItems(r, `i.identity_id=?1 AND i.checklist_id IN(SELECT c.id FROM focus_checklists c WHERE `+digestUnconfirmed+`)
		AND a.retention_expires_at_ms>?2 ORDER BY i.sequence LIMIT 512`, id, now)
	if err != nil {
		return nil, 0, err
	}
	through := uint64(core.MaxJSSafeInteger)
	if len(items) == 512 {
		through = items[len(items)-1].Sequence
	}
	open := items[:0]
	for _, item := range items {
		ok, err := digestOfferable(r, id, item, now)
		if err != nil {
			return nil, 0, err
		}
		if ok {
			open = append(open, item)
		}
	}
	return open, through, nil
}

func digestWorthOffering(r records, id core.IdentityID, batch *core.DigestChecklistID, now uint64) ([]digestItemRow, error) {
	var out []digestItemRow
	var after uint64
	for {
		items, err := digestItems(r, digestScope+" ORDER BY i.sequence LIMIT 128", id, batch, now, after)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			ok, err := digestOfferable(r, id, item, now)
			if err != nil {
				return nil, err
			}
			if ok {
				out = append(out, item)
			}
		}
		if len(items) < 128 {
			return out, nil
		}
		after = items[len(items)-1].Sequence
	}
}

// ReleaseMissedDigest serves a turn end that must leave its items for an idle
// prompt, as a Codex continuation cannot bind a captured reply. Text typed with
// its capture can still be queued behind this turn, so it stays sent.
func (s *Storage) ReleaseMissedDigest(ctx context.Context, id core.IdentityID, now uint64) error {
	if !safeTime(now) {
		return digestInvalid()
	}
	cal, err := s.loadDigestCalendar(ctx)
	if err != nil {
		return err
	}
	return s.transact(ctx, false, func(r records) error {
		identity, err := digestIdentity(r, id)
		if err != nil {
			return err
		}
		active, err := activeDigest(r, id)
		if err != nil || active != nil {
			return err
		}
		policy, err := digestPolicy(r, id)
		if err != nil {
			return err
		}
		e, err := digestEligibilityFor(r, identity, policy, cal, core.DigestOpportunityTurnBoundary, now)
		if err != nil {
			return err
		}
		return releaseDigestItems(r, id, e, now, func(item digestItemRow) (bool, error) {
			var queued bool
			err := r.one("SELECT EXISTS(SELECT 1 FROM request_passthrough WHERE request_id=?)", item.RequestID).Scan(&queued)
			return !queued, err
		})
	})
}

func releaseDigestReoffers(r records, id core.IdentityID, e digestEligibility, now uint64) error {
	return releaseDigestItems(r, id, e, now, func(digestItemRow) (bool, error) { return true, nil })
}

func releaseDigestItems(r records, id core.IdentityID, e digestEligibility, now uint64, missed func(digestItemRow) (bool, error)) error {
	open, through, err := digestUnconfirmedItems(r, id, now)
	if err != nil {
		return err
	}
	later := make([]uint64, 0)
	for _, item := range open {
		eligible, err := digestItemSelected(r, item, e)
		if err == nil && eligible {
			eligible, err = missed(item)
		}
		if err != nil {
			return err
		}
		if !eligible {
			later = append(later, item.Sequence)
			continue
		}
		if _, err := r.exec("UPDATE focus_items SET checklist_id=NULL WHERE identity_id=? AND sequence=?", id, item.Sequence); err != nil {
			return err
		}
	}
	if e.selection != digestAll {
		return nil
	}
	encoded, err := json.Marshal(later)
	if err != nil {
		return err
	}
	_, err = r.exec(`UPDATE focus_checklists AS c SET confirmed_at_ms=?2 WHERE `+digestUnconfirmed+`
		AND NOT EXISTS(SELECT 1 FROM focus_items i WHERE i.checklist_id=c.id AND
			(i.sequence>?3 OR i.sequence IN(SELECT value FROM json_each(?4))))`, id, now, through, string(encoded))
	return err
}
