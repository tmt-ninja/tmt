//! Count and read keeps on the canonical request and captured-final records.
use rusqlite::{Connection, OptionalExtension, params};
use serde::{Deserialize, Serialize};
use serde_json::{Value, json};

use super::super::{
    Storage, StorageError, StorageErrorCode, errors::classify,
    identities::commit_immediate_transaction,
};

const LIMIT: i64 = 64;

/// Whether a recent_responses row has a live pin from either capture source.
pub(in crate::storage) const CAPTURE_PINNED: &str =
    "(recent_responses.kept_owner_identity_id IS NOT NULL OR EXISTS (
        SELECT 1 FROM request_attempts a
        WHERE a.kept_capture_sequence=recent_responses.sequence
          AND a.keep_reply=1 AND a.keep_removed=0
    ))";

/// Check the person's single budget under the same writer as the marked
/// dispatch or prompt. Keep references retain a result even after its ordinary
/// deadline. Pending exchanges count only while they can still take a final.
pub(in crate::storage) fn room_for_reply(
    db: &Connection,
    person: &str,
    now_ms: u64,
) -> Result<bool, StorageError> {
    let now = super::checked_now(now_ms, "Keep-reply admission time")?;
    // A negative floor preserves valid clocks inside the first acceptance window.
    let acceptance_floor = now - tmt_core::retention::RESPONSE_ACCEPTANCE_WINDOW_MS as i64;
    let pending = request_pending("?2", "?3");
    let count: i64 = db
        .query_row(
            &format!(
                "SELECT
                (SELECT COUNT(*) FROM request_attempts a
                 WHERE a.originator_identity_id=?1 AND a.keep_reply=1 AND a.keep_removed=0
                   AND (
                       EXISTS(SELECT 1 FROM request_responses f WHERE f.request_id=a.request_id)
                       OR EXISTS(SELECT 1 FROM recent_responses r
                                 WHERE r.sequence=a.kept_capture_sequence)
                       OR ({pending})
                   ))
                + (SELECT COUNT(*) FROM recent_responses WHERE kept_owner_identity_id=?1)
                + (SELECT COUNT(*) FROM capture_batches
                   WHERE kept_owner_identity_id=?1 AND closed_ms IS NULL)"
            ),
            params![person, now, acceptance_floor],
            |row| row.get(0),
        )
        .map_err(|error| classify(error, "Count kept and pending replies"))?;
    Ok(count < LIMIT)
}

pub(super) fn request_pending(now: &str, floor: &str) -> String {
    format!(
        "a.withdrawn_at_ms IS NULL AND a.response_submitted_at_ms IS NULL
        AND a.status IN ('sending','sent','queued','uncertain')
        AND (a.expires_at_ms>{now} OR a.prepared_at_ms>{floor})
        AND NOT EXISTS(SELECT 1 FROM request_passthrough p
                       WHERE p.request_id=a.request_id AND p.state IN ('answered','no_answer'))"
    )
}

/// Kept projection joins canonical finals without extending ordinary history.
const PROJECTION: &str = "WITH kept AS (
    SELECT a.request_id AS key,a.recipient_identity_id AS member_id,
           'request' AS source,f.submitted_at_ms AS at_ms,f.body AS body,0 AS truncated
    FROM request_attempts a
    JOIN request_responses f ON f.request_id=a.request_id
    WHERE a.originator_identity_id=?1 AND a.keep_reply=1 AND a.keep_removed=0
    UNION ALL
    SELECT a.request_id,a.recipient_identity_id,'passthrough',r.ended_ms,r.text,r.truncated
    FROM request_attempts a JOIN recent_responses r ON r.sequence=a.kept_capture_sequence
    WHERE a.originator_identity_id=?1 AND a.keep_reply=1 AND a.keep_removed=0
      AND NOT EXISTS(SELECT 1 FROM request_responses f WHERE f.request_id=a.request_id)
    UNION ALL
    SELECT 'rsp_'||sequence,identity_id,'terminal',ended_ms,text,truncated
    FROM recent_responses WHERE kept_owner_identity_id=?1
)";

#[derive(Debug, Deserialize, Serialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub(crate) struct Cursor {
    pub at_ms: u64,
    pub key: String,
}

impl Storage {
    pub(crate) fn request_has_keep_mark(&self, request: &str) -> Result<bool, StorageError> {
        self.connection()?
            .query_row(
                "SELECT EXISTS(SELECT 1 FROM request_attempts WHERE request_id=?1 AND keep_reply=1)",
                [request],
                |row| row.get(0),
            )
            .map_err(|error| classify(error, "Read the request keep mark"))
    }

    pub(crate) fn list_kept_replies(
        &self,
        person: &str,
        member: Option<&str>,
        before: Option<&Cursor>,
        limit: u32,
    ) -> Result<Value, StorageError> {
        let db = self.connection()?;
        let mut statement = db
            .prepare(&format!(
                "{PROJECTION}
                 SELECT key,member_id,source,at_ms,substr(body,1,160)
                 FROM kept WHERE (?2 IS NULL OR member_id=?2)
                   AND (?3 IS NULL OR (at_ms,key)<(?3,?4))
                 ORDER BY at_ms DESC,key DESC LIMIT ?5"
            ))
            .map_err(|error| classify(error, "Prepare kept-reply list"))?;
        let mut items = statement
            .query_map(
                params![
                    person,
                    member,
                    before
                        .map(|cursor| super::checked_now(cursor.at_ms, "Kept reply cursor"))
                        .transpose()?,
                    before.map(|cursor| cursor.key.as_str()),
                    limit + 1,
                ],
                |row| {
                    Ok(json!({
                        "key": row.get::<_, String>(0)?,
                        "memberId": row.get::<_, String>(1)?,
                        "source": row.get::<_, String>(2)?,
                        "atMs": super::rows::u64_at(row, 3)?,
                        "excerpt": row.get::<_, String>(4)?,
                    }))
                },
            )
            .and_then(Iterator::collect::<Result<Vec<_>, _>>)
            .map_err(|error| classify(error, "Read kept replies"))?;
        let next = if items.len() > limit as usize {
            items.pop();
            items
                .last()
                .map(|row| json!({"atMs": row["atMs"], "key": row["key"]}))
        } else {
            None
        };
        Ok(json!({"items": items, "nextBefore": next}))
    }

    pub(crate) fn show_kept_reply(
        &self,
        person: &str,
        key: &str,
    ) -> Result<Option<Value>, StorageError> {
        self.connection()?
            .query_row(
                &format!("{PROJECTION} SELECT member_id,source,at_ms,body,truncated FROM kept WHERE key=?2"),
                params![person, key],
                |row| {
                    Ok(json!({
                        "key": key,
                        "memberId": row.get::<_, String>(0)?,
                        "source": row.get::<_, String>(1)?,
                        "atMs": super::rows::u64_at(row, 2)?,
                        "text": row.get::<_, String>(3)?,
                        "truncated": row.get::<_, bool>(4)?,
                    }))
                },
            )
            .optional()
            .map_err(|error| classify(error, "Read the kept reply"))
    }

    pub(crate) fn remove_kept_reply(
        &mut self,
        person: &str,
        key: &str,
    ) -> Result<bool, StorageError> {
        commit_immediate_transaction(self, "remove kept reply", |db| {
            let selected = if let Some(sequence) = capture_sequence(key) {
                db.query_row(
                    "UPDATE recent_responses SET kept_owner_identity_id=NULL
                     WHERE sequence=?1 AND kept_owner_identity_id=?2 RETURNING sequence",
                    params![super::checked_now(sequence, "Kept response key")?, person],
                    |row| row.get::<_, Option<i64>>(0),
                )
                .optional()
            } else {
                db.query_row(
                    "UPDATE request_attempts SET keep_removed=1
                     WHERE request_id=?1 AND originator_identity_id=?2
                       AND keep_reply=1 AND keep_removed=0
                       AND (kept_capture_sequence IS NOT NULL
                         OR EXISTS(SELECT 1 FROM request_responses f
                                   WHERE f.request_id=request_attempts.request_id))
                     RETURNING kept_capture_sequence",
                    params![key, person],
                    |row| row.get::<_, Option<i64>>(0),
                )
                .optional()
            }
            .map_err(|error| classify(error, "Remove the kept reply"))?;
            if let Some(Some(sequence)) = selected {
                db.execute(
                    &format!(
                        "DELETE FROM recent_responses
                        WHERE sequence=?1 AND ordinary_dropped=1 AND NOT {CAPTURE_PINNED}"
                    ),
                    [sequence],
                )
                .map_err(|error| classify(error, "Clean up the dropped capture"))?;
            }
            Ok(selected.is_some())
        })
    }
    /// Keep an answer the person already received, by its kept key (#7058). It pins
    /// what a keep marked at send time would have pinned, under the same budget.
    pub(crate) fn add_kept_reply(
        &mut self,
        person: &str,
        key: &str,
        now_ms: u64,
    ) -> Result<KeptAdd, StorageError> {
        commit_immediate_transaction(self, "add kept reply", |db| {
            let now = super::checked_now(now_ms, "Kept reply time")?;
            let request = match capture_sequence(key) {
                Some(sequence) => {
                    let sequence = super::checked_now(sequence, "Kept response key")?;
                    match terminal_owner(db, person, sequence, now)? {
                        Terminal::Request(request) => request,
                        Terminal::Direct => {
                            return keep(db, person, key, now_ms, |db| {
                                db.execute(
                                    "UPDATE recent_responses SET kept_owner_identity_id=?2
                                     WHERE sequence=?1 AND kept_owner_identity_id IS NULL",
                                    params![sequence, person],
                                )
                            });
                        }
                        Terminal::Missing => return Ok(KeptAdd::NotFound),
                        Terminal::Other => return Ok(KeptAdd::NotYours),
                    }
                }
                None => key.to_owned(),
            };
            let row = db
                .query_row(
                    "SELECT a.originator_identity_id,
                        EXISTS(SELECT 1 FROM request_responses f
                               WHERE f.request_id=a.request_id AND f.response_expires_at_ms>?2),
                        (SELECT r.sequence FROM request_passthrough p
                         JOIN recent_responses r ON r.sequence=p.answer_response
                         WHERE p.request_id=a.request_id AND p.state='answered' AND p.folded=0
                           AND r.ordinary_dropped=0 AND r.expires_ms>?2
                           AND a.retention_expires_at_ms>?2
                           AND NOT EXISTS(SELECT 1 FROM request_responses f
                                          WHERE f.request_id=a.request_id))
                     FROM request_attempts a WHERE a.request_id=?1",
                    params![request, now],
                    |row| {
                        Ok((
                            row.get::<_, Option<String>>(0)?,
                            row.get::<_, bool>(1)?,
                            row.get::<_, Option<i64>>(2)?,
                        ))
                    },
                )
                .optional()
                .map_err(|error| classify(error, "Read the request to keep"))?;
            let Some((originator, canonical, capture)) = row else {
                return Ok(KeptAdd::NotFound);
            };
            if originator.as_deref() != Some(person) {
                return Ok(KeptAdd::NotYours);
            }
            if !canonical && capture.is_none() {
                return Ok(if has_answer(db, &request)? {
                    KeptAdd::NotFound
                } else {
                    KeptAdd::NoAnswer
                });
            }
            keep(db, person, &request, now_ms, |db| {
                db.execute(
                    "UPDATE request_attempts SET keep_reply=1,keep_removed=0,
                        kept_capture_sequence=COALESCE(?2,kept_capture_sequence)
                     WHERE request_id=?1",
                    params![request, capture],
                )
            })
        })
    }
}

/// The result of an explicit keep; `Kept` carries the kept-reply list item.
#[derive(Debug, PartialEq)]
pub(crate) enum KeptAdd {
    Kept(Value),
    NotFound,
    NotYours,
    NoAnswer,
    Full,
}

enum Terminal {
    /// The final answers this request through its own unfolded passthrough.
    Request(String),
    /// Direct typing, or a turn whose every input came from the person.
    Direct,
    /// It answers a message someone else sent.
    Other,
    Missing,
}

/// Who a terminal final belongs to. A final that answers a linked request is kept
/// through that request, so one exchange never holds two pins.
fn terminal_owner(
    db: &Connection,
    person: &str,
    sequence: i64,
    now: i64,
) -> Result<Terminal, StorageError> {
    let live: bool = db
        .query_row(
            "SELECT EXISTS(SELECT 1 FROM recent_responses r JOIN identities i ON i.id=r.identity_id
             WHERE r.sequence=?1 AND r.ordinary_dropped=0 AND r.expires_ms>?2
               AND i.retired_at_ms IS NULL)",
            params![sequence, now],
            |row| row.get(0),
        )
        .map_err(|error| classify(error, "Read the response to keep"))?;
    if !live {
        return Ok(Terminal::Missing);
    }
    let linked = db
        .query_row(
            "SELECT request_id FROM request_passthrough
             WHERE answer_response=?1 AND state='answered' AND folded=0
             ORDER BY delivered_at_ms,request_id LIMIT 1",
            [sequence],
            |row| row.get::<_, String>(0),
        )
        .optional()
        .map_err(|error| classify(error, "Read the request a response answers"))?;
    if let Some(request) = linked {
        return Ok(Terminal::Request(request));
    }
    let foreign: bool = db
        .query_row(
            "SELECT EXISTS(SELECT 1 FROM capture_entries e
             JOIN capture_entries input ON input.batch_id=e.batch_id AND input.kind='input'
             LEFT JOIN request_attempts a ON a.request_id=input.request_id
             WHERE e.kind='final' AND e.response_sequence=?1
               AND a.originator_identity_id IS NOT ?2)",
            params![sequence, person],
            |row| row.get(0),
        )
        .map_err(|error| classify(error, "Read who a response answers"))?;
    Ok(if foreign {
        Terminal::Other
    } else {
        Terminal::Direct
    })
}

/// Whether the request was answered at all, so an expired answer is not
/// reported as one still to come.
fn has_answer(db: &Connection, request: &str) -> Result<bool, StorageError> {
    db.query_row(
        "SELECT EXISTS(SELECT 1 FROM request_attempts a WHERE a.request_id=?1
           AND (a.response_submitted_at_ms IS NOT NULL
             OR EXISTS(SELECT 1 FROM request_responses f WHERE f.request_id=a.request_id)
             OR EXISTS(SELECT 1 FROM request_passthrough p
                       WHERE p.request_id=a.request_id AND p.state='answered')))",
        [request],
        |row| row.get(0),
    )
    .map_err(|error| classify(error, "Read whether the request was answered"))
}

/// Return the existing item unchanged, or pin under the person's budget and
/// return the new item.
fn keep(
    db: &Connection,
    person: &str,
    key: &str,
    now_ms: u64,
    pin: impl FnOnce(&Connection) -> rusqlite::Result<usize>,
) -> Result<KeptAdd, StorageError> {
    if let Some(item) = kept_item(db, person, key)? {
        return Ok(KeptAdd::Kept(item));
    }
    if !room_for_reply(db, person, now_ms)? {
        return Ok(KeptAdd::Full);
    }
    if pin(db).map_err(|error| classify(error, "Keep the reply"))? == 0 {
        return Ok(KeptAdd::NotYours);
    }
    // The pin and the projection read the same rows, so this rolls back only on a bug.
    kept_item(db, person, key)?
        .map(KeptAdd::Kept)
        .ok_or_else(|| {
            StorageError::new(StorageErrorCode::Unknown, "The kept reply did not appear")
        })
}

fn kept_item(db: &Connection, person: &str, key: &str) -> Result<Option<Value>, StorageError> {
    db.query_row(
        &format!(
            "{PROJECTION} SELECT member_id,source,at_ms,substr(body,1,160) FROM kept WHERE key=?2"
        ),
        params![person, key],
        |row| {
            Ok(json!({
                "key": key,
                "memberId": row.get::<_, String>(0)?,
                "source": row.get::<_, String>(1)?,
                "atMs": super::rows::u64_at(row, 2)?,
                "excerpt": row.get::<_, String>(3)?,
            }))
        },
    )
    .optional()
    .map_err(|error| classify(error, "Read the kept reply item"))
}

pub(crate) fn capture_sequence(key: &str) -> Option<u64> {
    let raw = key.strip_prefix("rsp_")?;
    let sequence: u64 = raw.parse().ok()?;
    (sequence > 0
        && sequence <= tmt_core::limits::MAX_JS_SAFE_INTEGER
        && raw == sequence.to_string())
    .then_some(sequence)
}

pub(in crate::storage) fn mark_terminal(
    db: &Connection,
    person: &str,
    batch: &str,
    now: u64,
) -> Result<(), StorageError> {
    if room_for_reply(db, person, now)? {
        db.execute(
            "UPDATE capture_batches SET kept_owner_identity_id=?1
             WHERE id=?2 AND closed_ms IS NULL
               AND EXISTS (SELECT 1 FROM identities i JOIN identity_metadata m ON m.identity_id=i.id
                           WHERE i.id=?1 AND i.retired_at_ms IS NULL AND m.key=?3 AND m.value=?4)
               AND NOT EXISTS (SELECT 1 FROM capture_entries e WHERE e.batch_id=?2 AND e.kind='input')",
            params![
                person,
                batch,
                tmt_core::identity_metadata::USER_KEY,
                tmt_core::identity_metadata::USER_VALUE,
            ],
        )
        .map_err(|error| classify(error, "Mark the admitted terminal prompt"))?;
    }
    Ok(())
}

pub(in crate::storage) fn pin_terminal(
    db: &Connection,
    batch: &str,
    sequence: u64,
) -> Result<(), StorageError> {
    let owner = db
        .query_row(
            "SELECT kept_owner_identity_id FROM capture_batches
             WHERE id=?1 AND closed_ms IS NULL AND kept_owner_identity_id IS NOT NULL",
            [batch],
            |row| row.get::<_, String>(0),
        )
        .optional()
        .map_err(|error| classify(error, "Read the terminal keep reservation"))?;
    if let Some(owner) = owner {
        db.execute(
            "UPDATE recent_responses SET kept_owner_identity_id=?1 WHERE sequence=?2",
            params![owner, super::checked_now(sequence, "Kept response key")?],
        )
        .map_err(|error| classify(error, "Keep the admitted terminal final"))?;
        finish_terminal(db, batch)?;
    }
    Ok(())
}

pub(in crate::storage) fn finish_terminal(
    db: &Connection,
    batch: &str,
) -> Result<(), StorageError> {
    db.execute(
        "UPDATE capture_batches SET kept_owner_identity_id=NULL
         WHERE id=?1 AND kept_owner_identity_id IS NOT NULL",
        [batch],
    )
    .map_err(|error| classify(error, "Release the terminal keep reservation"))?;
    Ok(())
}

/// A leading keep token followed by a nonempty question; leave the actual
/// provider prompt unchanged.
pub fn has_keep_prefix(prompt: &str) -> bool {
    prompt
        .strip_prefix('⚑')
        .or_else(|| prompt.strip_prefix("/keep"))
        .is_some_and(|question| {
            question.starts_with(char::is_whitespace) && !question.trim().is_empty()
        })
}
