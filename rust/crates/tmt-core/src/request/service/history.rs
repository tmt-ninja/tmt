use super::*;
use crate::{
    dispatch::canonical_id,
    request::{
        attention::{AttentionRecord, FinalState},
        delivery,
        history::*,
    },
};

// History lists and job evidence read the same metadata-only state. Neither
// projection loads response bodies or creates a second outcome lifecycle.
fn summary_item<E>(
    records: &mut dyn RequestRecords<Error = E>,
    record: AttentionRecord,
    now: u64,
) -> Result<HistoryItem, RequestError<E>> {
    let request_id = &record.attempt.request_id;
    let policy = records.delivery_policy(request_id)?;
    let final_state = attention::final_state(&record, now, Some(()), policy.mode)?;
    let capture = capture(records, request_id, policy.mode, now)?;
    let send = terminal_send(records, request_id, now)?;
    let view = delivery::delivery_view(&records.delivery_facts(&record.attempt, now)?, now);
    Ok(item(record, final_state, policy, (capture, send), view))
}

fn valid_cursor(timestamp: u64, request_id: &str) -> bool {
    timestamp > 0
        && timestamp <= MAX_JS_SAFE_INTEGER
        && !request_id.is_empty()
        && request_id.len() <= 80
        && !request_id.chars().any(char::is_control)
}

fn valid_query(query: &HistoryQuery) -> bool {
    let scope = match &query.scope {
        HistoryScope::Recipient {
            identity_id,
            room_id,
        } => canonical_id(identity_id) && room_id.as_deref().is_none_or(canonical_id),
        HistoryScope::Room(room_id) => canonical_id(room_id),
        HistoryScope::OriginatorResults {
            originator_id,
            recipient_id,
        } => canonical_id(originator_id) && recipient_id.as_deref().is_none_or(canonical_id),
    };
    scope
        && (1..=HISTORY_MAX_LIMIT).contains(&query.limit)
        && query.before.as_ref().is_none_or(|cursor| {
            matches!(
                (&query.scope, cursor),
                (
                    HistoryScope::OriginatorResults { .. },
                    HistoryCursor::Submitted { .. }
                ) | (
                    HistoryScope::Recipient { .. } | HistoryScope::Room(_),
                    HistoryCursor::Prepared { .. }
                )
            ) && valid_cursor(cursor.timestamp(), cursor.request_id())
        })
}

/// The capture of a passthrough, with the state a read at `now` shows.
fn capture<E>(
    records: &mut dyn RequestRecords<Error = E>,
    request_id: &str,
    mode: super::super::digest::DeliveryMode,
    now: u64,
) -> Result<Option<super::super::passthrough::PassthroughCapture>, RequestError<E>> {
    if mode != super::super::digest::DeliveryMode::Passthrough {
        return Ok(None);
    }
    Ok(records.passthrough_capture(request_id)?.map(|capture| {
        super::super::passthrough::PassthroughCapture {
            state: capture.state_at(now),
            ..capture
        }
    }))
}

/// A terminal send's line and state; a pending send past its expiry reads `expired`.
fn terminal_send<E>(
    records: &mut dyn RequestRecords<Error = E>,
    request_id: &str,
    now: u64,
) -> Result<Option<super::super::terminal_send::TerminalSend>, RequestError<E>> {
    use super::super::terminal_send::TerminalSendState;
    Ok(records.terminal_send(request_id)?.map(|send| {
        if send.state == TerminalSendState::Pending && now >= send.expires_at_ms {
            super::super::terminal_send::TerminalSend {
                state: TerminalSendState::Expired,
                ..send
            }
        } else {
            send
        }
    }))
}

type Attachments = (
    Option<super::super::passthrough::PassthroughCapture>,
    Option<super::super::terminal_send::TerminalSend>,
);

fn item<T>(
    record: AttentionRecord,
    final_state: FinalState<T>,
    delivery_policy: super::super::digest::DeliveryPolicy,
    (capture, terminal_send): Attachments,
    delivery_view: super::super::delivery::DeliveryView,
) -> HistoryItem<T> {
    let acknowledged = matches!(record.attempt.route, RequestRoute::Inbox { .. }).then_some(
        record.revision > 0
            && (record.acknowledged_revision >= record.revision
                || record.acknowledged_through >= record.revision),
    );
    HistoryItem {
        delivery_policy,
        capture,
        terminal_send,
        request_id: record.attempt.request_id,
        thread_root_request_id: record.attempt.thread_root_request_id,
        room_id: record.attempt.room_id,
        recipient_identity_id: record.attempt.recipient_identity_id,
        originator: record.attempt.originator,
        kind: record.attempt.kind,
        origin: record.attempt.origin,
        prepared_at_ms: record.attempt.prepared_at_ms,
        delivery: record.attempt.status,
        delivery_view,
        recipient_acknowledged: acknowledged,
        final_state,
    }
}

fn summary<E>(
    records: &mut dyn RequestRecords<Error = E>,
    row: HistoryRecord,
    now: u64,
) -> Result<HistorySummary, RequestError<E>> {
    Ok(HistorySummary {
        item: summary_item(records, row.attention, now)?,
        preview: row.preview,
        response_preview: row.response_preview,
        reply_count: row.reply_count,
    })
}

/// A stale, foreign or pruned-past `since` is unknown, never a count of 0.
fn changed_since(
    since: &ConversationSince,
    now: &ConversationPosition,
    counts: &ConversationCounts,
) -> ChangedSince {
    match since {
        ConversationSince::Position(since)
            if since.viewer <= now.viewer
                && since.member <= now.member
                && counts.retained_at_since >= since.retained =>
        {
            ChangedSince::Count {
                count: counts.changed.min(CHANGED_SINCE_CAP),
                more: counts.changed > CHANGED_SINCE_CAP,
            }
        }
        _ => ChangedSince::Unknown,
    }
}

fn history_page<E>(
    records: &mut dyn RequestRecords<Error = E>,
    query: &HistoryQuery,
    now: u64,
) -> Result<HistoryPage, RequestError<E>> {
    let results = matches!(query.scope, HistoryScope::OriginatorResults { .. });
    let mut rows = records.list_request_history(query, query.limit + 1, now)?;
    let more = rows.len() as u64 > query.limit;
    rows.truncate(query.limit as usize);
    let next_before = more.then(|| {
        let row = &rows.last().expect("positive page limit").attention.attempt;
        if results {
            HistoryCursor::Submitted {
                submitted_at_ms: row
                    .response_submitted_at_ms
                    .expect("submitted results only"),
                request_id: row.request_id.clone(),
            }
        } else {
            HistoryCursor::Prepared {
                prepared_at_ms: row.prepared_at_ms,
                request_id: row.request_id.clone(),
            }
        }
    });
    let items = rows
        .into_iter()
        .map(|row| summary(records, row, now))
        .collect::<Result<_, RequestError<E>>>()?;
    Ok(HistoryPage { items, next_before })
}

/// A stale, foreign, future or pre-floor room position is unknown, never a count of 0.
fn room_changed_since(since: &RoomSince, counts: &RoomChangeCounts) -> ChangedSince {
    match since {
        RoomSince::Position(since) if *since <= counts.position && *since >= counts.floor => {
            ChangedSince::Count {
                count: counts.changed.min(CHANGED_SINCE_CAP),
                more: counts.changed > CHANGED_SINCE_CAP,
            }
        }
        _ => ChangedSince::Unknown,
    }
}

impl<R: RequestRepository, C: Fn() -> u64> RequestService<'_, R, C> {
    /// The person's conversation with one member (#5807). Storage-only: it never renews
    /// retention, acknowledges or cleans up.
    pub fn request_conversation(
        &mut self,
        query: ConversationQuery,
    ) -> Result<ConversationPage, RequestError<R::Error>> {
        if !(canonical_id(&query.viewer_id)
            && canonical_id(&query.member_id)
            && query.viewer_id != query.member_id
            && (1..=HISTORY_MAX_LIMIT).contains(&query.limit)
            && query.before.as_ref().is_none_or(|cursor| {
                matches!(cursor, HistoryCursor::Prepared { .. })
                    && valid_cursor(cursor.timestamp(), cursor.request_id())
            }))
        {
            return Err(RequestError::Invalid("Invalid conversation query."));
        }
        let clock = &self.clock;
        self.repository.with_request_observation(|records| {
            let now = positive(clock())?;
            let since = match &query.since {
                Some(ConversationSince::Position(position)) => Some(position),
                _ => None,
            };
            let counts =
                records.conversation_counts(&query.viewer_id, &query.member_id, since, now)?;
            let position = ConversationPosition {
                viewer: records.attention_counter(&query.viewer_id)?.unwrap_or(0),
                member: records.attention_counter(&query.member_id)?.unwrap_or(0),
                retained: counts.retained,
            };
            let mut rows = records.list_conversation(&query, query.limit + 1, now)?;
            let more = rows.len() as u64 > query.limit;
            rows.truncate(query.limit as usize);
            let next_before = more.then(|| {
                let row = &rows
                    .last()
                    .expect("positive page limit")
                    .history
                    .attention
                    .attempt;
                HistoryCursor::Prepared {
                    prepared_at_ms: row.prepared_at_ms,
                    request_id: row.request_id.clone(),
                }
            });
            let items = rows
                .into_iter()
                .map(|row| {
                    let direction = if row.history.attention.attempt.originator.identity_id()
                        == Some(query.viewer_id.as_str())
                    {
                        ConversationDirection::ToMember
                    } else {
                        ConversationDirection::FromMember
                    };
                    Ok(ConversationSummary {
                        keep_reply: row.keep_reply,
                        position: row.position,
                        direction,
                        summary: summary(records, row.history, now)?,
                    })
                })
                .collect::<Result<_, RequestError<R::Error>>>()?;
            Ok(ConversationPage {
                changed_since: query
                    .since
                    .as_ref()
                    .map(|since| changed_since(since, &position, &counts)),
                items,
                next_before,
                position,
            })
        })
    }

    /// Includes acknowledged work and unknown-owner sends. Reading never acknowledges.
    pub fn request_history(
        &mut self,
        query: HistoryQuery,
    ) -> Result<HistoryPage, RequestError<R::Error>> {
        if !valid_query(&query) {
            return Err(RequestError::Invalid("Invalid request history query."));
        }
        let results = matches!(query.scope, HistoryScope::OriginatorResults { .. });
        let observe = |records: &mut dyn RequestRecords<Error = R::Error>, now| {
            history_page(records, &query, now)
        };
        if results {
            let clock = &self.clock;
            self.repository
                .with_request_observation(|records| observe(records, positive(clock())?))
        } else {
            self.read(observe)
        }
    }

    /// A room's history page with its change position and, for `since`, how many of its
    /// retained requests changed after it (#6375), all from one read.
    pub fn request_room_history(
        &mut self,
        query: HistoryQuery,
        since: Option<RoomSince>,
    ) -> Result<(HistoryPage, RoomChanges), RequestError<R::Error>> {
        let HistoryScope::Room(room_id) = &query.scope else {
            return Err(RequestError::Invalid("Invalid room history query."));
        };
        if !valid_query(&query) {
            return Err(RequestError::Invalid("Invalid request history query."));
        }
        let room_id = room_id.clone();
        let clock = &self.clock;
        self.repository.with_request_observation(|records| {
            let now = positive(clock())?;
            let from = match &since {
                Some(RoomSince::Position(position)) => Some(*position),
                _ => None,
            };
            let counts = records.room_change_counts(&room_id, from, now)?;
            let page = history_page(records, &query, now)?;
            Ok((
                page,
                RoomChanges {
                    position: counts.position,
                    changed_since: since
                        .as_ref()
                        .map(|since| room_changed_since(since, &counts)),
                },
            ))
        })
    }

    /// The originator's answered requests, newest answer first. Metadata only, so a
    /// reader can count what arrived without loading any text. Reading never acknowledges.
    pub fn request_answers(
        &mut self,
        query: AnswersQuery,
    ) -> Result<AnswersPage, RequestError<R::Error>> {
        if !(canonical_id(&query.originator_id)
            && (1..=HISTORY_MAX_LIMIT).contains(&query.limit)
            && query
                .before
                .as_ref()
                .is_none_or(|cursor| valid_cursor(cursor.answered_at_ms, &cursor.request_id)))
        {
            return Err(RequestError::Invalid("Invalid request answers query."));
        }
        let clock = &self.clock;
        self.repository.with_request_observation(|records| {
            let mut items = records.list_answers(&query, query.limit + 1, positive(clock())?)?;
            let more = items.len() as u64 > query.limit;
            items.truncate(query.limit as usize);
            let next_before = more.then(|| {
                let last = items.last().expect("positive page limit");
                AnswerCursor {
                    answered_at_ms: last.answered_at_ms,
                    request_id: last.request_id.clone(),
                }
            });
            Ok(AnswersPage { items, next_before })
        })
    }

    /// Read one canonical outcome without loading prompt/final bodies or
    /// changing attention. Missing retention remains unavailable, never success.
    pub fn request_summary(
        &mut self,
        request_id: &str,
    ) -> Result<HistoryItem, RequestError<R::Error>> {
        nonempty(request_id)?;
        let clock = &self.clock;
        self.repository.with_request_observation(|records| {
            let now = positive(clock())?;
            let record = records
                .find_request_history(request_id)?
                .filter(|record| now < record.attempt.retention_expires_at_ms)
                .ok_or(RequestError::NotFound)?;
            summary_item(records, record, now)
        })
    }

    /// Owner inspection exposes exact retained text, not reply credentials or pane paths.
    pub fn request_detail(
        &mut self,
        request_id: &str,
    ) -> Result<HistoryDetail, RequestError<R::Error>> {
        nonempty(request_id)?;
        self.read(|records, now| {
            let record = records
                .find_request_history(request_id)?
                .filter(|record| now < record.attempt.retention_expires_at_ms)
                .ok_or(RequestError::NotFound)?;
            let delivery_policy = records.delivery_policy(request_id)?;
            let context = context(records, request_id, now)?.ok_or(RequestError::NotFound)?;
            let response = records
                .find_response(request_id)?
                .filter(|response| now < response.response_expires_at_ms);
            let final_state = attention::final_state(
                &record,
                now,
                response.map(|response| response.body),
                delivery_policy.mode,
            )?;
            let capture = capture(records, request_id, delivery_policy.mode, now)?;
            let send = terminal_send(records, request_id, now)?;
            let delivery_view =
                delivery::delivery_view(&records.delivery_facts(&record.attempt, now)?, now);
            Ok(HistoryDetail {
                item: item(
                    record,
                    final_state,
                    delivery_policy,
                    (capture, send),
                    delivery_view,
                ),
                prompt: context.prompt,
            })
        })
    }
}
