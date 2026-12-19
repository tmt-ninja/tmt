-- Effective priority is frozen at request admission, including a downgraded urgent request.
CREATE TABLE digest_priorities (
 request_id TEXT PRIMARY KEY REFERENCES request_attempts(request_id) ON DELETE CASCADE,
 requested TEXT NOT NULL CHECK(requested IN ('urgent','normal','low')),
 effective TEXT NOT NULL CHECK(effective IN ('urgent','normal','low')),
 eligible_ms INTEGER NOT NULL CHECK(eligible_ms >= 0)
) STRICT;

-- A revision stores the complete effective team definition and its sparse seat patches.
CREATE TABLE digest_rule_revisions (
 team_id TEXT NOT NULL,
 rule_id TEXT NOT NULL,
 revision INTEGER NOT NULL CHECK(revision > 0),
 actor_id TEXT NOT NULL,
 changed_ms INTEGER NOT NULL,
 reason TEXT NOT NULL,
 operation TEXT NOT NULL,
 seat_id TEXT NOT NULL,
 document TEXT NOT NULL,
 PRIMARY KEY(team_id,rule_id,revision)
) STRICT;

CREATE TABLE digest_rule_events (
 team_id TEXT NOT NULL,
 rule_id TEXT NOT NULL,
 revision INTEGER NOT NULL,
 seat_id TEXT NOT NULL,
 event_id TEXT NOT NULL,
 observed_ms INTEGER NOT NULL,
 outcome TEXT NOT NULL,
 evidence TEXT NOT NULL,
 PRIMARY KEY(team_id,rule_id,seat_id,event_id),
 FOREIGN KEY(team_id,rule_id,revision) REFERENCES digest_rule_revisions(team_id,rule_id,revision)
) STRICT;
CREATE INDEX digest_rule_events_window ON digest_rule_events(seat_id,observed_ms);
CREATE TRIGGER digest_priorities_advances_change_cursor_on_insert AFTER INSERT ON digest_priorities
BEGIN UPDATE change_cursor SET value = value + 1 WHERE id = 1; END;
CREATE TRIGGER digest_priorities_advances_change_cursor_on_update AFTER UPDATE ON digest_priorities
WHEN OLD.request_id IS NOT NEW.request_id
 OR OLD.requested IS NOT NEW.requested
 OR OLD.effective IS NOT NEW.effective
 OR OLD.eligible_ms IS NOT NEW.eligible_ms
BEGIN UPDATE change_cursor SET value = value + 1 WHERE id = 1; END;
CREATE TRIGGER digest_priorities_advances_change_cursor_on_delete AFTER DELETE ON digest_priorities
BEGIN UPDATE change_cursor SET value = value + 1 WHERE id = 1; END;
CREATE TRIGGER digest_rule_revisions_advances_change_cursor_on_insert AFTER INSERT ON digest_rule_revisions
BEGIN UPDATE change_cursor SET value = value + 1 WHERE id = 1; END;
CREATE TRIGGER digest_rule_revisions_advances_change_cursor_on_update AFTER UPDATE ON digest_rule_revisions
WHEN OLD.team_id IS NOT NEW.team_id
 OR OLD.rule_id IS NOT NEW.rule_id
 OR OLD.revision IS NOT NEW.revision
 OR OLD.actor_id IS NOT NEW.actor_id
 OR OLD.changed_ms IS NOT NEW.changed_ms
 OR OLD.reason IS NOT NEW.reason
 OR OLD.operation IS NOT NEW.operation
 OR OLD.seat_id IS NOT NEW.seat_id
 OR OLD.document IS NOT NEW.document
BEGIN UPDATE change_cursor SET value = value + 1 WHERE id = 1; END;
CREATE TRIGGER digest_rule_revisions_advances_change_cursor_on_delete AFTER DELETE ON digest_rule_revisions
BEGIN UPDATE change_cursor SET value = value + 1 WHERE id = 1; END;
CREATE TRIGGER digest_rule_events_advances_change_cursor_on_insert AFTER INSERT ON digest_rule_events
BEGIN UPDATE change_cursor SET value = value + 1 WHERE id = 1; END;
CREATE TRIGGER digest_rule_events_advances_change_cursor_on_update AFTER UPDATE ON digest_rule_events
WHEN OLD.team_id IS NOT NEW.team_id
 OR OLD.rule_id IS NOT NEW.rule_id
 OR OLD.revision IS NOT NEW.revision
 OR OLD.seat_id IS NOT NEW.seat_id
 OR OLD.event_id IS NOT NEW.event_id
 OR OLD.observed_ms IS NOT NEW.observed_ms
 OR OLD.outcome IS NOT NEW.outcome
 OR OLD.evidence IS NOT NEW.evidence
BEGIN UPDATE change_cursor SET value = value + 1 WHERE id = 1; END;
CREATE TRIGGER digest_rule_events_advances_change_cursor_on_delete AFTER DELETE ON digest_rule_events
BEGIN UPDATE change_cursor SET value = value + 1 WHERE id = 1; END;
