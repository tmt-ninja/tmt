package storage

import (
	"context"
	"encoding/json/v2"
	"errors"
	"slices"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const talkHeldShownLimit = 20

const orchTalkHeldSQL = ` FROM orchestration_talk_holds h JOIN request_attempts a ON a.request_id=h.request_id
 WHERE (h.from_id=?1 AND h.to_id=?2) OR (h.from_id=?2 AND h.to_id=?1)`

var _ ports.OrchTalkResumer = (*Storage)(nil)

func (s *Storage) ReadTalkFacts(ctx context.Context, q core.OrchTalkFactsQuery) (core.OrchTalkFactsPage, error) {
	if !q.Mode.Valid() || !safeTime(q.ObservedAtMs) {
		return core.OrchTalkFactsPage{}, requestFailure("ORCH_INPUT_INVALID", "Not done: one of the values is not valid, such as a time, a date or a page. Add --help to the same command to see what each value takes.", 1)
	}
	var page core.OrchTalkFactsPage
	err := s.transact(ctx, true, func(r records) error {
		members, err := scanOrchMembers(r, nil)
		if err != nil {
			return err
		}
		selected := members
		if q.MemberQuery != nil {
			normalized := core.NormalizeName(*q.MemberQuery)
			selected, err = scanOrchMembers(r, &normalized)
			if err != nil {
				return err
			}
		}
		page.Policy, err = readOrchPolicy(r, orchMemberNames(members))
		if err != nil {
			return err
		}
		page.SelectedIDs = orchMemberIDs(selected)
		page.Pairs = []core.OrchTalkPair{}
		if q.Mode == core.OrchTalkFactsRoutesAt || len(selected) == 0 {
			return nil
		}
		overflow := len(members) > orchSnapshotMemberLimit || len(selected) > orchSnapshotMemberLimit
		if overflow && q.Mode == core.OrchTalkFactsRoutesNow {
			return nil
		}
		page.Pairs, err = selectTalkPairs(r, orchMemberIDs(members), page.SelectedIDs, q, overflow)
		if err != nil || overflow {
			return err
		}
		for i := range page.Pairs {
			if err := readTalkPair(r, &page.Pairs[i], q); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return core.OrchTalkFactsPage{}, err
	}
	return page, nil
}

func orchMemberIDs(members []orchMember) []core.IdentityID {
	ids := make([]core.IdentityID, 0, len(members))
	for _, member := range members {
		ids = append(ids, member.id)
	}
	return ids
}

func selectTalkPairs(r records, members, selected []core.IdentityID, q core.OrchTalkFactsQuery, overflow bool) ([]core.OrchTalkPair, error) {
	allJSON, err := json.Marshal(members)
	if err != nil {
		return nil, err
	}
	selectedJSON, err := json.Marshal(selected)
	if err != nil {
		return nil, err
	}
	const pairs = `WITH active(id) AS (SELECT value FROM json_each(?1)), selected(id) AS (SELECT value FROM json_each(?2)),
		pairs(first_id, second_id) AS (
			SELECT MIN(originator_identity_id,recipient_identity_id), MAX(originator_identity_id,recipient_identity_id)
			FROM request_attempts WHERE request_kind='request' AND prepared_at_ms>=?3
			AND originator_identity_id IN (SELECT id FROM active) AND recipient_identity_id IN (SELECT id FROM active)
			AND originator_identity_id<>recipient_identity_id
			UNION
			SELECT MIN(from_id,to_id), MAX(from_id,to_id) FROM orchestration_talk_holds
			WHERE from_id IN (SELECT id FROM active) AND to_id IN (SELECT id FROM active)
		)
		SELECT first_id, second_id FROM pairs WHERE `
	scope := "(first_id IN (SELECT id FROM selected) OR second_id IN (SELECT id FROM selected))"
	if q.Mode == core.OrchTalkFactsRoutesNow {
		scope = "first_id IN (SELECT id FROM selected) AND second_id IN (SELECT id FROM selected) AND first_id <> second_id"
	}
	// The native member cap is checked when a pair needs evaluation. Keep
	// enough evidence to distinguish an empty view from a capped one.
	limit := len(members) * (len(members) + 1) / 2
	if overflow {
		limit = 1
	}
	return scanRows(r, pairs+scope+" ORDER BY first_id,second_id LIMIT ?4", func(row scanner) (core.OrchTalkPair, error) {
		var pair core.OrchTalkPair
		err := row.Scan(&pair.FirstID, &pair.SecondID)
		return pair, err
	}, string(allJSON), string(selectedJSON), q.ObservedAtMs-min(q.ObservedAtMs, orchTalkWindowMs), limit)
}

func readTalkPair(r records, pair *core.OrchTalkPair, q core.OrchTalkFactsQuery) error {
	a, b := pair.FirstID, pair.SecondID
	start, err := readTalkPairWindow(r, a, b, q.ObservedAtMs)
	if err != nil {
		return err
	}
	pair.Count, err = countTalkPair(r, a, b, start)
	if err != nil || q.Mode == core.OrchTalkFactsRoutesNow {
		return err
	}
	pair.WindowStartMs = start
	if err := r.one(`SELECT MAX(prepared_at_ms) FROM request_attempts WHERE request_kind='request'
		AND ((originator_identity_id=?1 AND recipient_identity_id=?2)
		     OR (originator_identity_id=?2 AND recipient_identity_id=?1))`, a, b).Scan(&pair.LastAtMs); err != nil {
		return err
	}
	if err := r.one("SELECT COUNT(*),COALESCE(MAX(a.expires_at_ms>?3),0)"+orchTalkHeldSQL, a, b, q.ObservedAtMs).
		Scan(&pair.HeldCount, &pair.HasLiveHold); err != nil {
		return err
	}
	pair.Held, err = readOrchHeldTalks(r, a, b, talkHeldShownLimit)
	return err
}

func readOrchHeldTalks(r records, a, b core.IdentityID, limit int) ([]core.OrchHeldTalk, error) {
	return scanRows(r, `SELECT h.request_id,h.from_id,h.to_id,h.held_ms,a.expires_at_ms`+orchTalkHeldSQL+
		" ORDER BY h.held_ms,h.request_id LIMIT ?3", func(row scanner) (core.OrchHeldTalk, error) {
		var item core.OrchHeldTalk
		err := row.Scan(&item.RequestID, &item.FromID, &item.ToID, &item.HeldAtMs, &item.ExpiresAtMs)
		return item, err
	}, a, b, limit)
}

// validTalkResumeIDs leaves a pair of one member to the caller: native
// resume_preview and resume accept it, and only the API decode refuses it.
func validTalkResumeIDs(a, b core.IdentityID, actor *core.IdentityID) bool {
	return validJournalIdentity(&a) && validJournalIdentity(&b) && validJournalIdentity(actor)
}

func invalidTalkResume() *core.RequestFailure {
	return requestFailure("ORCH_INPUT_INVALID", "Not done: one of the values is not valid, such as a time, a date or a page. Add --help to the same command to see what each value takes.", 1)
}

func (s *Storage) ReadTalkResumeFence(ctx context.Context, a, b core.IdentityID, actor *core.IdentityID) (core.OrchTalkResumeFence, error) {
	if !validTalkResumeIDs(a, b, actor) {
		return core.OrchTalkResumeFence{}, invalidTalkResume()
	}
	var fence core.OrchTalkResumeFence
	err := s.transact(ctx, true, func(r records) error {
		members, err := scanOrchMembers(r, nil)
		if err != nil {
			return err
		}
		names := orchMemberNames(members)
		policy, err := readOrchPolicy(r, names)
		if err != nil {
			return err
		}
		if actor != nil && (!slices.Contains(policy.Leads, *actor) || names[*actor] == "") {
			return core.OrchNotPermitted()
		}
		if names[a] == "" || names[b] == "" {
			return requestFailure("ORCH_MEMBER_NOT_FOUND", "No agent has this name, or it was removed. List them: tmt ls", 3)
		}
		fence.ConfigurationRevision = policy.Revision
		// A display cap would hide changes outside the preview from the CAS.
		fence.Held, err = readOrchHeldTalks(r, a, b, -1)
		return err
	})
	if err != nil {
		return core.OrchTalkResumeFence{}, err
	}
	return fence, nil
}

func (s *Storage) ResumeTalks(ctx context.Context, a, b core.IdentityID, actor *core.IdentityID, expected []core.RequestID) ([]core.RequestID, error) {
	return s.resumeTalks(ctx, a, b, actor, expected, func() uint64 { return uint64(time.Now().UnixMilli()) })
}

func (s *Storage) resumeTalks(ctx context.Context, a, b core.IdentityID, actor *core.IdentityID, expected []core.RequestID, clock func() uint64) ([]core.RequestID, error) {
	if !validTalkResumeIDs(a, b, actor) {
		return nil, invalidTalkResume()
	}
	cal, err := s.loadDigestCalendar(ctx)
	if err != nil {
		return nil, err
	}
	wanted := slices.Clone(expected)
	slices.Sort(wanted)
	released := []core.RequestID{}
	err = s.transact(ctx, false, func(r records) error {
		now := clock()
		if !safeTime(now) {
			return invalidTalkResume()
		}
		held, err := readOrchHeldTalks(r, a, b, -1)
		if err != nil {
			return err
		}
		current := make([]core.RequestID, 0, len(held))
		for _, item := range held {
			current = append(current, item.RequestID)
		}
		slices.Sort(current)
		if !slices.Equal(current, wanted) {
			return requestFailure("ORCH_CONFLICT", "Not saved: the settings changed at the same moment, or another plan has this name or priority. Run the command again.", 5)
		}
		// Native release_person_holds updates the window outside the release loop.
		if _, err := r.exec(`INSERT INTO orchestration_talk_resumes(first_id,second_id,resumed_ms) VALUES(?,?,?)
   ON CONFLICT(first_id,second_id) DO UPDATE SET resumed_ms=excluded.resumed_ms`, min(a, b), max(a, b), now); err != nil {
			return err
		}
		var revision uint64
		var zone *string
		if err := r.one(`SELECT COALESCE((SELECT revision FROM orchestration_settings WHERE id=1),0),
   (SELECT time_zone FROM orchestration_settings WHERE id=1)`).Scan(&revision, &zone); err != nil {
			return err
		}
		if !equalOptionalText(zone, cal.configured) {
			return errors.New("orchestration calendar selection changed; retry the operation")
		}
		if cal.loadErr != nil {
			return cal.loadErr
		}
		for _, item := range held {
			if now >= item.ExpiresAtMs {
				continue
			}
			if err := releaseTalkHold(r, item, actor, now, revision, cal.calendar.Name()); err != nil {
				return err
			}
			released = append(released, item.RequestID)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return released, nil
}

func releaseTalkHold(r records, held core.OrchHeldTalk, actor *core.IdentityID, now, revision uint64, zone string) error {
	if _, err := r.exec("DELETE FROM orchestration_talk_holds WHERE request_id=?", held.RequestID); err != nil {
		return err
	}
	if _, err := r.exec(`UPDATE request_attempts SET expires_at_ms=MIN(?2,COALESCE(message_expires_at_ms,?2))
  WHERE request_id=?1`, held.RequestID, now+core.RequestMinExpiryMs); err != nil {
		return err
	}
	if err := appendOrchJournal(r, core.OrchJournalEntry{
		RecordedAtMs: now, Subject: core.OrchJournalSubject{Kind: core.OrchSubjectRequest, ID: string(held.RequestID)},
		ActorID: actor, RecipientID: &held.ToID, Action: core.OrchActionSend, Outcome: core.OrchOutcomeAllowed,
		Reason: "talk_resumed", ConfigurationRevision: revision, TimeZone: zone,
	}); err != nil {
		return err
	}
	attempt, err := (requestRows{r}).FindByID(held.RequestID)
	if err != nil {
		return err
	}
	if attempt == nil || attempt.Route.Kind != core.RequestRouteInbox || attempt.Route.Recipient == nil ||
		attempt.Status != core.AttemptPrepared || now >= attempt.ExpiresAtMs {
		return invalidTalkResume()
	}
	var publish bool
	if err := r.one(`SELECT COALESCE((SELECT mode FROM request_delivery_policies WHERE request_id=?),'request') <> 'passthrough'`,
		held.RequestID).Scan(&publish); err != nil {
		return err
	}
	_, err = queueAttempt(r, *attempt, now, publish)
	return err
}
