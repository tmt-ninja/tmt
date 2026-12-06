//! The stored side of a terminal send (#7184): the request to the person and its row are
//! made in one transaction with the rate and queue checks, and every answer (Allow, Deny,
//! expiry, the typing result) moves the row and records the request's final together.
use super::*;
use tmt_core::{
    dispatch::{Acceptance, DispatchInput, DispatchReceipt},
    request::{
        CapturedReply, record_terminal_send_final,
        terminal_send::{
            EXPIRY_MS, PENDING_LIMIT, SEND_INTERVAL_MS, SETTLED_LISTED_MS, TerminalSend,
            TerminalSendState, final_text,
        },
    },
};

/// What a new send needs besides its request.
#[derive(Debug, Clone)]
pub struct NewTerminalSend {
    pub terminal_id: String,
    pub member_identity_id: String,
    pub sender_identity_id: String,
    pub line: String,
}

#[derive(Debug)]
pub enum TerminalSendError {
    /// The same sender sent to this terminal less than a second ago.
    Rate,
    /// Three lines already wait on this terminal.
    QueueFull,
    /// The request was not stored for the person (a sending rule, or no such person).
    NotQueued(Acceptance),
    /// No open send has this request id (answered, expired or unknown).
    NotOpen,
    Dispatch(super::super::dispatch::DispatchError),
    Storage(StorageError),
}

impl TerminalSendError {
    pub fn code(&self) -> &'static str {
        match self {
            Self::Rate => "TERMINAL_SEND_RATE",
            Self::QueueFull => "TERMINAL_SEND_QUEUE_FULL",
            Self::NotQueued(Acceptance::RouteRestricted) => "ROUTE_RESTRICTED",
            Self::NotQueued(_) => "TERMINAL_SEND_NO_PERSON",
            Self::NotOpen => "TERMINAL_SEND_NOT_OPEN",
            Self::Dispatch(error) => error.code(),
            Self::Storage(_) => "STORAGE_UNAVAILABLE",
        }
    }
}

impl std::fmt::Display for TerminalSendError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.write_str(self.code())
    }
}

impl std::error::Error for TerminalSendError {}

impl From<StorageError> for TerminalSendError {
    fn from(value: StorageError) -> Self {
        Self::Storage(value)
    }
}

impl From<super::super::dispatch::DispatchError> for TerminalSendError {
    fn from(value: super::super::dispatch::DispatchError) -> Self {
        Self::Dispatch(value)
    }
}

impl From<RequestError<StorageError>> for TerminalSendError {
    fn from(value: RequestError<StorageError>) -> Self {
        match value {
            RequestError::Repository(error) => Self::Storage(error),
            other => Self::Dispatch(other.into()),
        }
    }
}

use tmt_core::request::RequestError;

const COLUMNS: &str = "request_id,terminal_id,member_identity_id,sender_identity_id,line,
    created_at_ms,expires_at_ms,state,settled_at_ms,failure,answered_via";

fn row(row: &rusqlite::Row<'_>) -> rusqlite::Result<TerminalSend> {
    Ok(TerminalSend {
        request_id: row.get(0)?,
        terminal_id: row.get(1)?,
        member_identity_id: row.get(2)?,
        sender_identity_id: row.get(3)?,
        line: row.get(4)?,
        created_at_ms: rows::u64_at(row, 5)?,
        expires_at_ms: rows::u64_at(row, 6)?,
        state: TerminalSendState::parse(&row.get::<_, String>(7)?)
            .ok_or(rusqlite::Error::InvalidQuery)?,
        settled_at_ms: rows::optional_u64_at(row, 8)?,
        failure: row.get(9)?,
        answered_via: row.get(10)?,
    })
}

pub(in crate::storage) fn find(
    db: &Connection,
    request_id: &str,
) -> Result<Option<TerminalSend>, StorageError> {
    db.query_row(
        &format!("SELECT {COLUMNS} FROM terminal_sends WHERE request_id=?1"),
        [request_id],
        row,
    )
    .optional()
    .map_err(|error| classify(error, "Read terminal send"))
}

/// Pending sends past their expiry become `expired`, each with its final, in the caller's
/// transaction.
fn expire(db: &Connection, now: u64) -> Result<(), StorageError> {
    let now_i64 = checked_i64(now, "Terminal send time")?;
    let mut statement = db
        .prepare(
            "SELECT request_id FROM terminal_sends WHERE state='pending' AND expires_at_ms<=?1",
        )
        .map_err(|error| classify(error, "Prepare expired terminal sends"))?;
    let expired = statement
        .query_map([now_i64], |row| row.get::<_, String>(0))
        .map_err(|error| classify(error, "Read expired terminal sends"))?
        .collect::<rusqlite::Result<Vec<_>>>()
        .map_err(|error| classify(error, "Read expired terminal sends"))?;
    for request_id in expired {
        settle_in(
            db,
            &request_id,
            TerminalSendState::Expired,
            None,
            ("", ""),
            now,
        )?;
    }
    Ok(())
}

/// Moves an open send to a settled state and records the matching final. A final that cannot
/// be recorded (the request was withdrawn or has expired) leaves the row settled anyway.
fn settle_in(
    db: &Connection,
    request_id: &str,
    state: TerminalSendState,
    failure: Option<&str>,
    (member, terminal): (&str, &str),
    now: u64,
) -> Result<bool, StorageError> {
    let moved = db
        .execute(
            "UPDATE terminal_sends SET state=?2,settled_at_ms=?3,failure=?4
             WHERE request_id=?1 AND state IN ('pending','allowed')",
            params![
                request_id,
                state.as_str(),
                checked_i64(now, "Terminal send settlement time")?,
                failure
            ],
        )
        .map_err(|error| classify(error, "Settle terminal send"))?;
    if moved == 0 {
        return Ok(false);
    }
    let body = final_text(state, member, terminal, failure);
    let mut records = RequestRows(db, None, None, None);
    match record_terminal_send_final(&mut records, request_id, &body, now) {
        Ok(
            CapturedReply::Recorded
            | CapturedReply::AlreadyAnswered
            | CapturedReply::NotRecorded(_),
        ) => Ok(true),
        Err(RequestError::Repository(error)) => Err(error),
        Err(_) => Err(StorageError::new(
            StorageErrorCode::Unknown,
            "Terminal send final not recorded",
        )),
    }
}

impl Storage {
    /// Stores the request to the person and its send, after expiring old sends and checking
    /// the sender's rate and the terminal's queue, all in one transaction.
    pub fn create_terminal_send(
        &mut self,
        input: DispatchInput,
        send: NewTerminalSend,
        retention_days: u64,
        now: u64,
    ) -> Result<(DispatchReceipt, TerminalSend), TerminalSendError> {
        self.expire_terminal_sends(now)?;
        let calendar = super::super::orchestration::ReceivingCalendar::load(self.connection()?)?;
        with_immediate_transaction(self, "Terminal send", |transaction| {
            let db: &Connection = transaction;
            let now_i64 = checked_i64(now, "Terminal send time")?;
            let recent: i64 = db
                .query_row(
                    "SELECT count(*) FROM terminal_sends
                     WHERE sender_identity_id=?1 AND terminal_id=?2 AND created_at_ms>?3",
                    params![
                        send.sender_identity_id,
                        send.terminal_id,
                        now_i64 - SEND_INTERVAL_MS as i64
                    ],
                    |row| row.get(0),
                )
                .map_err(|error| classify(error, "Check the terminal send rate"))?;
            if recent > 0 {
                return Err(TerminalSendError::Rate);
            }
            let open: i64 = db
                .query_row(
                    "SELECT count(*) FROM terminal_sends WHERE terminal_id=?1 AND state IN ('pending','allowed')",
                    [&send.terminal_id],
                    |row| row.get(0),
                )
                .map_err(|error| classify(error, "Count waiting terminal sends"))?;
            if open as u64 >= PENDING_LIMIT {
                return Err(TerminalSendError::QueueFull);
            }
            let (receipt, _) = super::super::dispatch::dispatch_in_transaction(
                transaction,
                input,
                retention_days,
                || now,
                &calendar,
            )?;
            let [item] = receipt.items.as_slice() else {
                return Err(TerminalSendError::NotQueued(
                    Acceptance::RecipientUnavailable,
                ));
            };
            if item.acceptance != Acceptance::Queued {
                return Err(TerminalSendError::NotQueued(item.acceptance));
            }
            let stored = TerminalSend {
                request_id: item.request_id.clone(),
                terminal_id: send.terminal_id,
                member_identity_id: send.member_identity_id,
                sender_identity_id: send.sender_identity_id,
                line: send.line,
                created_at_ms: now,
                expires_at_ms: now + EXPIRY_MS,
                state: TerminalSendState::Pending,
                settled_at_ms: None,
                failure: None,
                answered_via: None,
            };
            db.execute(
                "INSERT INTO terminal_sends(request_id,terminal_id,member_identity_id,sender_identity_id,line,
                 created_at_ms,expires_at_ms,state) VALUES(?1,?2,?3,?4,?5,?6,?7,'pending')",
                params![
                    stored.request_id,
                    stored.terminal_id,
                    stored.member_identity_id,
                    stored.sender_identity_id,
                    stored.line,
                    now_i64,
                    checked_i64(stored.expires_at_ms, "Terminal send expiry")?
                ],
            )
            .map_err(|error| classify(error, "Store terminal send"))?;
            Ok((receipt, stored))
        })
    }

    /// Settles every pending send past its expiry, each with its final, in a transaction of
    /// its own, so a refusal that follows never rolls the settlement back.
    pub fn expire_terminal_sends(&mut self, now: u64) -> Result<(), StorageError> {
        with_immediate_transaction(self, "Expire terminal sends", |transaction| {
            expire(transaction, now)
        })
    }

    /// The sends still waiting (pending, or allowed and being typed), then those settled within
    /// [`SETTLED_LISTED_MS`], oldest first, after expiring those past their time.
    pub fn listed_terminal_sends(&mut self, now: u64) -> Result<Vec<TerminalSend>, StorageError> {
        with_immediate_transaction(self, "Terminal sends", |transaction| {
            let db: &Connection = transaction;
            expire(db, now)?;
            let mut statement = db
                .prepare(&format!(
                    "SELECT {COLUMNS} FROM terminal_sends
                     WHERE state IN ('pending','allowed') OR settled_at_ms>=?1
                     ORDER BY created_at_ms,request_id"
                ))
                .map_err(|error| classify(error, "Prepare terminal sends"))?;
            let floor = checked_i64(now.saturating_sub(SETTLED_LISTED_MS), "Terminal send floor")?;
            statement
                .query_map([floor], row)
                .map_err(|error| classify(error, "Read terminal sends"))?
                .collect::<rusqlite::Result<Vec<_>>>()
                .map_err(|error| classify(error, "Read terminal sends"))
        })
    }

    /// One send, as stored now; no expiry is applied.
    pub fn terminal_send(&self, request_id: &str) -> Result<Option<TerminalSend>, StorageError> {
        find(self.connection()?, request_id)
    }

    /// The person's answer. Deny settles the send with its final at once. Allow moves it to
    /// `allowed` and returns it, so the caller types the line and then calls
    /// [`Storage::finish_terminal_send`]. A send that is not pending (answered, expired,
    /// unknown) is `NotOpen`.
    pub fn answer_terminal_send(
        &mut self,
        request_id: &str,
        allow: bool,
        via: Option<&str>,
        now: u64,
    ) -> Result<TerminalSend, TerminalSendError> {
        self.expire_terminal_sends(now)?;
        with_immediate_transaction(self, "Answer terminal send", |transaction| {
            let db: &Connection = transaction;
            find(db, request_id)?
                .filter(|send| send.state == TerminalSendState::Pending)
                .ok_or(TerminalSendError::NotOpen)?;
            db.execute(
                "UPDATE terminal_sends SET answered_via=?2 WHERE request_id=?1",
                params![request_id, via],
            )
            .map_err(|error| classify(error, "Record where the terminal send was answered"))?;
            if allow {
                db.execute(
                    "UPDATE terminal_sends SET state='allowed' WHERE request_id=?1 AND state='pending'",
                    [request_id],
                )
                .map_err(|error| classify(error, "Allow terminal send"))?;
            } else {
                settle_in(
                    db,
                    request_id,
                    TerminalSendState::Denied,
                    None,
                    ("", ""),
                    now,
                )?;
            }
            Ok(find(db, request_id)?.expect("the send was just read"))
        })
    }

    /// The typing result after Allow: `Ok` is typed, `Err(code)` is a refusal and nothing was
    /// typed. The final names the member and terminal as the person saw them.
    pub fn finish_terminal_send(
        &mut self,
        request_id: &str,
        typed: Result<(), &str>,
        names: (&str, &str),
        now: u64,
    ) -> Result<(), StorageError> {
        with_immediate_transaction(self, "Finish terminal send", |transaction| {
            let (state, failure) = match typed {
                Ok(()) => (TerminalSendState::Typed, None),
                Err(code) => (TerminalSendState::Failed, Some(code)),
            };
            settle_in(transaction, request_id, state, failure, names, now).map(|_| ())
        })
    }
}

impl RequestRows<'_> {
    pub(super) fn is_terminal_send(&self, request_id: &str) -> Result<bool, StorageError> {
        self.0
            .query_row(
                "SELECT EXISTS(SELECT 1 FROM terminal_sends WHERE request_id=?1)",
                [request_id],
                |row| row.get(0),
            )
            .map_err(|error| classify(error, "Read terminal send"))
    }
}
