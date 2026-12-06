//! The turn output a passthrough earned (#4336). The canonical request transaction creates and
//! reads a capture; the hook's runtime-observation transaction binds it to the turn that the
//! typed text started and settles it when that turn ends. The text carries no request id, so a
//! pending capture is matched to a turn by the prompt the provider reported.
use super::*;
use tmt_core::{
    request::passthrough::{
        ANSWER_BYTES, BIND_WINDOW_MS, BOUND_WINDOW_MS, CaptureState, PassthroughAnswer,
        PassthroughCapture, RunningTurn, same_prompt,
    },
    responses::FinalText,
};

/// Starts the `pending` capture of a passthrough whose paste was just claimed (#6921). It
/// exists before the text is typed, so the prompt the text starts binds to it even when the
/// hook reports it before the delivery settles. Its bind window runs from the claim.
pub(in crate::storage) fn start_capture(
    db: &Connection,
    request_id: &str,
    claimed_at_ms: u64,
) -> Result<(), StorageError> {
    db.execute(
        "INSERT INTO request_passthrough(request_id,delivered_at_ms,state) VALUES(?1,?2,'pending')
         ON CONFLICT(request_id) DO NOTHING",
        params![
            request_id,
            checked_i64(claimed_at_ms, "Passthrough delivery time")?
        ],
    )
    .map_err(|error| classify(error, "Start passthrough capture"))?;
    Ok(())
}

/// Starts the `pending` capture of a request typed to a driver that captures replies (#7126).
/// Like a passthrough's, it exists before the text is typed; it binds only a turn whose prompt
/// is `prompt`, the exact text typed, and its answer is recorded as the request's reply.
pub(in crate::storage) fn start_reply_capture(
    db: &Connection,
    request_id: &str,
    prompt: &str,
    claimed_at_ms: u64,
) -> Result<(), StorageError> {
    db.execute(
        "INSERT INTO request_passthrough(request_id,delivered_at_ms,state,prompt_text,records_reply)
         VALUES(?1,?2,'pending',?3,1) ON CONFLICT(request_id) DO NOTHING",
        params![
            request_id,
            checked_i64(claimed_at_ms, "Reply capture delivery time")?,
            prompt
        ],
    )
    .map_err(|error| classify(error, "Start reply capture"))?;
    Ok(())
}

/// The text was typed into a running turn: no prompt will announce it, so a capture still
/// `pending` binds to that turn at once, and the turn's end settles it. A capture the prompt
/// has already bound keeps its own turn.
pub(in crate::storage) fn fold(
    db: &Connection,
    request_id: &str,
    turn: &RunningTurn,
    now: u64,
) -> Result<(), StorageError> {
    let folded = db
        .execute(
            "UPDATE request_passthrough SET state='bound',bound_session=?2,bound_turn=?3,bound_at_ms=?4,folded=1
             WHERE request_id=?1 AND state='pending'",
            params![
                request_id,
                turn.session,
                turn.turn,
                checked_i64(now, "Passthrough binding time")?
            ],
        )
        .map_err(|error| classify(error, "Fold passthrough capture"))?;
    if folded == 1 {
        super::super::capture_batches::delivered(db, request_id, "delivered", now)?;
    }
    Ok(())
}

/// Nothing was typed: a capture no prompt has bound is removed.
pub(in crate::storage) fn withdraw(db: &Connection, request_id: &str) -> Result<(), StorageError> {
    db.execute(
        "DELETE FROM request_passthrough WHERE request_id=?1 AND state='pending'",
        [request_id],
    )
    .map_err(|error| classify(error, "Withdraw passthrough capture"))?;
    Ok(())
}

pub(in crate::storage) fn capture(
    db: &Connection,
    request_id: &str,
) -> Result<Option<PassthroughCapture>, StorageError> {
    db.query_row(
        "SELECT delivered_at_ms,state,bound_session,bound_turn,bound_at_ms,answer_text,
                answer_truncated,answer_provider,answer_ended_ms,settled_at_ms,folded,answer_response,
                (SELECT batch_id FROM capture_entries e WHERE e.kind='input' AND e.source='incoming' AND e.request_id=request_passthrough.request_id LIMIT 1)
         FROM request_passthrough WHERE request_id=?",
        [request_id],
        |row| {
            let state = CaptureState::parse(&row.get::<_, String>(1)?)
                .ok_or(rusqlite::Error::InvalidQuery)?;
            let answer = match row.get::<_, Option<String>>(5)? {
                Some(text) => Some(PassthroughAnswer {
                    text,
                    truncated: row.get::<_, i64>(6)? == 1,
                    provider: row.get(7)?,
                    ended_ms: rows::u64_at(row, 8)?,
                    response_id: rows::optional_u64_at(row, 11)?
                        .map(tmt_core::responses::response_id),
                }),
                None => None,
            };
            Ok(PassthroughCapture {
                delivered_at_ms: rows::u64_at(row, 0)?,
                state,
                bound_session: row.get(2)?,
                bound_turn: row.get(3)?,
                bound_at_ms: rows::optional_u64_at(row, 4)?,
                folded: row.get::<_, i64>(10)? == 1,
                answer,
                input_batch_id: row.get(12)?,
                settled_at_ms: rows::optional_u64_at(row, 9)?,
            })
        },
    )
    .optional()
    .map_err(|error| classify(error, "Read passthrough capture"))
}

/// A bound capture whose end can no longer be seen settles without an answer: its session is
/// no longer the agent's, a later turn of its own session began without this one ending, or the
/// turn has run past [`BOUND_WINDOW_MS`]. `turn` is the turn an event now reports, when it
/// starts one; the turn a capture is bound to is never overtaken by itself.
fn release_unseen_ends(
    db: &Connection,
    identity: &str,
    session: &str,
    started_turn: Option<Option<&str>>,
    now: u64,
) -> Result<(), StorageError> {
    let settled_at = checked_i64(now, "Passthrough settlement time")?;
    let expired = checked_i64(
        now.saturating_sub(BOUND_WINDOW_MS),
        "Passthrough bound window",
    )?;
    let of_agent =
        "request_id IN (SELECT request_id FROM request_attempts WHERE recipient_identity_id=?1)";
    db.execute(
        &format!(
            "UPDATE request_passthrough SET state='no_answer',settled_at_ms=?3
             WHERE state='bound' AND {of_agent} AND (bound_session<>?2 OR bound_at_ms<?4)"
        ),
        params![identity, session, settled_at, expired],
    )
    .map_err(|error| classify(error, "Release passthrough captures that can no longer end"))?;
    if let Some(turn) = started_turn {
        // A turn began in the session: any capture still bound to an earlier turn of it has
        // been overtaken. Claude names no turn, so every earlier bound capture is.
        db.execute(
            &format!(
                "UPDATE request_passthrough SET state='no_answer',settled_at_ms=?3
                 WHERE state='bound' AND {of_agent} AND bound_session=?2
                   AND (?4 IS NULL OR bound_turn IS NULL OR bound_turn<>?4)"
            ),
            params![identity, session, settled_at, turn],
        )
        .map_err(|error| classify(error, "Release passthrough captures of an earlier turn"))?;
    }
    Ok(())
}

/// A main turn started with `prompt`: the oldest pending passthrough that `identity` was typed,
/// still inside its binding window, whose text is that prompt, is bound to this turn.
/// Identical pending texts bind first in, first out. Returns whether one was bound.
pub(in crate::storage) fn bind(
    db: &Connection,
    identity: &str,
    session: &str,
    turn: Option<&str>,
    prompt: &str,
    now: u64,
) -> Result<bool, StorageError> {
    release_unseen_ends(db, identity, session, Some(turn), now)?;
    let now_i64 = checked_i64(now, "Passthrough binding time")?;
    if let Some(turn) = turn {
        // The same provider turn is never bound twice.
        let bound: i64 = db
            .query_row(
                "SELECT count(*) FROM request_passthrough
                 WHERE state IN ('bound','answered','no_answer') AND bound_session=?1 AND bound_turn=?2",
                params![session, turn],
                |row| row.get(0),
            )
            .map_err(|error| classify(error, "Check the bound passthrough turn"))?;
        if bound > 0 {
            return Ok(false);
        }
    }
    let floor = checked_i64(
        now.saturating_sub(BIND_WINDOW_MS),
        "Passthrough binding window",
    )?;
    let mut pending = db
        .prepare(
            "SELECT p.request_id,COALESCE(p.prompt_text,a.message_text) FROM request_passthrough p
             JOIN request_attempts a ON a.request_id=p.request_id
             WHERE a.recipient_identity_id=?1 AND p.state='pending' AND p.delivered_at_ms>=?2
             ORDER BY p.delivered_at_ms,p.request_id",
        )
        .map_err(|error| classify(error, "Prepare pending passthrough captures"))?;
    let mut candidates = pending
        .query(params![identity, floor])
        .map_err(|error| classify(error, "Read pending passthrough captures"))?;
    while let Some(row) = candidates
        .next()
        .map_err(|error| classify(error, "Read pending passthrough captures"))?
    {
        let (request, text): (String, Option<String>) = (
            row.get(0)
                .map_err(|error| classify(error, "Read pending passthrough captures"))?,
            row.get(1)
                .map_err(|error| classify(error, "Read pending passthrough captures"))?,
        );
        if text.is_some_and(|text| same_prompt(&text, prompt)) {
            db.execute(
                "UPDATE request_passthrough SET state='bound',bound_session=?2,bound_turn=?3,bound_at_ms=?4
                 WHERE request_id=?1 AND state='pending'",
                params![request, session, turn, now_i64],
            )
            .map_err(|error| classify(error, "Bind passthrough capture"))?;
            return Ok(true);
        }
    }
    Ok(false)
}

/// The final message a turn ended with, as the runtime observation retained it: the text, the
/// driver that read it and the `recent_responses` row it was just kept as (#4993).
pub(in crate::storage) struct SettledFinal<'a> {
    pub text: &'a FinalText,
    pub provider: &'a str,
    pub response: u64,
}

/// A main turn ended. Every capture bound to it settles: with the turn's final message when
/// one was read, otherwise without an answer. A final is never guessed from elsewhere.
pub(in crate::storage) fn settle_turn(
    db: &Connection,
    identity: &str,
    session: &str,
    turn: Option<&str>,
    settled: Option<SettledFinal<'_>>,
    now: u64,
) -> Result<bool, StorageError> {
    release_unseen_ends(db, identity, session, None, now)?;
    let now_i64 = checked_i64(now, "Passthrough settlement time")?;
    let in_turn = "state='bound' AND bound_session=?2 AND (?3 IS NULL OR bound_turn IS NULL OR bound_turn=?3)
         AND request_id IN (SELECT request_id FROM request_attempts WHERE recipient_identity_id=?1)";
    // The provider is whichever driver read the final. The capture keeps its own copy, cut to
    // `ANSWER_BYTES`; `recent_responses` keeps the agent's answers at their own, larger cap.
    let (changed, answered) = match settled {
        Some(SettledFinal {
            text,
            provider,
            response,
        }) => {
            let kept = tmt_core::responses::cut_scalars(text.text(), ANSWER_BYTES);
            let truncated = text.truncated() || kept.len() < text.text().len();
            // Read before the update takes them out of `bound`.
            let answered = bound_requests(db, in_turn, identity, session, turn)?;
            record_replies(db, &answered, text.text(), now)?;
            // Only the exact batch bound by the observed prompt may pin its own final.
            // Ordinary settlement still handles folded or ambiguous turns as before.
            if let [Bound { request, .. }] = answered.as_slice() {
                let writer_now = checked_i64(
                    crate::request_runtime::wall_time_ms(),
                    "Keep settlement time",
                )?;
                let floor = writer_now - tmt_core::retention::RESPONSE_ACCEPTANCE_WINDOW_MS as i64;
                db.execute(
                    "UPDATE request_attempts SET kept_capture_sequence=?2
                     WHERE request_id=?1 AND keep_reply=1 AND keep_removed=0
                       AND kept_capture_sequence IS NULL AND withdrawn_at_ms IS NULL
                       AND (expires_at_ms>?3 OR prepared_at_ms>?4)
                       AND EXISTS (
                         SELECT 1 FROM capture_entries e
                         JOIN capture_entries input ON input.batch_id=e.batch_id
                         JOIN request_passthrough p ON p.request_id=input.request_id
                         WHERE e.response_sequence=?2 AND e.kind='final'
                           AND input.kind='input' AND input.source='incoming'
                           AND input.request_id=request_attempts.request_id AND p.folded=0
                       )",
                    params![
                        request,
                        checked_i64(response, "Kept response key")?,
                        writer_now,
                        floor
                    ],
                )
                .map_err(|error| classify(error, "Keep the bound passthrough final"))?;
            }
            let changed = db
                .execute(
                    &format!(
                        "UPDATE request_passthrough SET state='answered',answer_text=?4,answer_truncated=?5,
                         answer_provider=?6,answer_ended_ms=?7,settled_at_ms=?7,answer_response=?8 WHERE {in_turn}"
                    ),
                    params![
                        identity,
                        session,
                        turn,
                        kept,
                        i64::from(truncated),
                        provider,
                        now_i64,
                        checked_i64(response, "Retained response key")?
                    ],
                )
                .map_err(|error| classify(error, "Settle passthrough capture"))?;
            (changed, answered)
        }
        None => {
            let changed = db
                .execute(
                    &format!(
                        "UPDATE request_passthrough SET state='no_answer',settled_at_ms=?4 WHERE {in_turn}"
                    ),
                    params![identity, session, turn, now_i64],
                )
                .map_err(|error| classify(error, "Settle passthrough capture"))?;
            (changed, Vec::new())
        }
    };
    // An answer is unread for the person who typed the text until they acknowledge it, exactly
    // like a submitted final; a capture without an answer has nothing to read (#4915).
    raise_originator_attention(db, &answered)?;
    Ok(changed > 0)
}

/// A capture-only reply's answer is the request's own final (#7126), stored in this
/// transaction with its retention, flow and attention. The full text is the reply; the capture
/// keeps its bounded copy as for any capture. The first final wins. A final that cannot be kept
/// never undoes the capture's settlement: its writes roll back to a savepoint and the capture
/// records why, which the request's delivery state shows.
fn record_replies(
    db: &Connection,
    answered: &[Bound],
    text: &str,
    now: u64,
) -> Result<(), StorageError> {
    use tmt_core::request::CapturedReply;
    for bound in answered.iter().filter(|bound| bound.records_reply) {
        db.execute_batch("SAVEPOINT captured_reply")
            .map_err(|error| classify(error, "Open the captured reply savepoint"))?;
        let mut records = super::RequestRows(db, None, None, None);
        let outcome =
            tmt_core::request::record_captured_final(&mut records, &bound.request, text, now);
        let refusal = match outcome {
            Ok(CapturedReply::Recorded | CapturedReply::AlreadyAnswered) => None,
            Ok(CapturedReply::NotRecorded(reason)) => Some(reason),
            Err(_) => Some("error"),
        };
        let close = if refusal.is_some() {
            "ROLLBACK TO captured_reply; RELEASE captured_reply"
        } else {
            "RELEASE captured_reply"
        };
        db.execute_batch(close)
            .map_err(|error| classify(error, "Close the captured reply savepoint"))?;
        if let Some(reason) = refusal {
            db.execute(
                "UPDATE request_passthrough SET reply_refusal=?2 WHERE request_id=?1 AND records_reply=1",
                params![bound.request, reason],
            )
            .map_err(|error| classify(error, "Record why the captured reply was not kept"))?;
        }
    }
    Ok(())
}

/// Why an answered capture-only reply's final was not kept as the request's reply (#7126).
pub(in crate::storage) fn reply_refusal(
    db: &Connection,
    request_id: &str,
) -> Result<Option<String>, StorageError> {
    db.query_row(
        "SELECT reply_refusal FROM request_passthrough WHERE request_id=?1",
        [request_id],
        |row| row.get(0),
    )
    .optional()
    .map(Option::flatten)
    .map_err(|error| classify(error, "Read the captured reply refusal"))
}

/// A capture a turn end is about to settle.
struct Bound {
    request: String,
    originator: Option<String>,
    records_reply: bool,
}

/// The captures a turn end is about to settle, with their senders.
fn bound_requests(
    db: &Connection,
    in_turn: &str,
    identity: &str,
    session: &str,
    turn: Option<&str>,
) -> Result<Vec<Bound>, StorageError> {
    let mut statement = db
        .prepare(&format!(
            "SELECT request_id,(SELECT originator_identity_id FROM request_attempts AS a
             WHERE a.request_id=request_passthrough.request_id),records_reply
             FROM request_passthrough WHERE {in_turn}"
        ))
        .map_err(|error| classify(error, "Prepare bound captures"))?;
    statement
        .query_map(params![identity, session, turn], |row| {
            Ok(Bound {
                request: row.get(0)?,
                originator: row.get(1)?,
                records_reply: row.get::<_, i64>(2)? == 1,
            })
        })
        .map_err(|error| classify(error, "Read bound captures"))?
        .collect::<rusqlite::Result<Vec<_>>>()
        .map_err(|error| classify(error, "Decode bound captures"))
}

fn raise_originator_attention(db: &Connection, answered: &[Bound]) -> Result<(), StorageError> {
    let mut records = super::RequestRows(db, None, None, None);
    // A recorded reply raised its own attention; a reply that came first already had.
    for Bound {
        request,
        originator,
        ..
    } in answered.iter().filter(|b| !b.records_reply)
    {
        let Some(originator) = originator else {
            continue;
        };
        tmt_core::request::raise_attention(&mut records, request, originator).map_err(|error| {
            match error {
                tmt_core::request::RequestError::Repository(error) => error,
                _ => StorageError::new(StorageErrorCode::Unknown, "Attention revision not raised"),
            }
        })?;
    }
    Ok(())
}
