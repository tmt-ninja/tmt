package storage

import "context"

// ClockNeeded reports whether the store holds work that only a clock starts:
// a job that is not paused, Digest delivery, or a timer rule.
func (s *Storage) ClockNeeded(ctx context.Context) (bool, error) {
	var needed bool
	err := s.transact(ctx, true, func(r records) error {
		if err := r.one("SELECT EXISTS(SELECT 1 FROM orchestration_jobs WHERE removed=0 AND pause_by IS NULL)").Scan(&needed); err != nil || needed {
			return err
		}
		_, receiving, err := readDigestReceiving(r)
		if needed = err == nil && receiving.Enabled; err != nil || needed {
			return err
		}
		present, err := digestTables(r, false)
		if err != nil || !present {
			return err
		}
		return r.one(`SELECT EXISTS(SELECT 1 FROM digest_rule_revisions h WHERE ` + currentRuleHead + `
 AND (json_extract(document,'$.rule.trigger.kind')='timer'
 OR (json_extract(document,'$.rule.trigger.kind')='discipline' AND json_extract(document,'$.rule.trigger.mode')='active')))`).Scan(&needed)
	})
	return needed, err
}
