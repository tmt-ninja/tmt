//! Durable request policy and transaction-scoped ports. No live endpoint lookup,
//! configuration loading or external effects belong inside this boundary.

pub mod attention;
pub mod correlation;
pub mod delivery;
pub mod digest;
pub mod flow;
pub mod history;
pub mod inbox;
pub mod notification;
pub mod passthrough;
mod service;
pub mod terminal_send;
pub use service::{
    CapturedReply, RequestService, raise_attention, record_captured_final,
    record_terminal_send_final,
};

use crate::endpoint::ServerEvidence;
use std::{error::Error, fmt};

pub const CLEANUP_BATCH_SIZE: u64 = 100;
pub const MAX_WITHDRAWAL_REASON_BYTES: usize = 1024;

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Withdrawal {
    pub reason: String,
    pub withdrawn_at_ms: u64,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct WithdrawnRequest {
    pub request_id: String,
    pub withdrawal: Withdrawal,
    pub changed: bool,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum WithdrawalRejection {
    InputInvalid,
    NotFound,
    NotOriginator,
    NotRequired,
    AlreadyFinal,
    Conflict,
}

impl WithdrawalRejection {
    pub fn code(self) -> &'static str {
        match self {
            Self::InputInvalid => "REQUEST_WITHDRAWAL_INPUT_INVALID",
            Self::NotFound => "REQUEST_NOT_FOUND",
            Self::NotOriginator => "REQUEST_ORIGINATOR_MISMATCH",
            Self::NotRequired => "REQUEST_WITHDRAWAL_NOT_REQUIRED",
            Self::AlreadyFinal => "REQUEST_ALREADY_FINAL",
            Self::Conflict => "REQUEST_WITHDRAWAL_CONFLICT",
        }
    }
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct RequestEndpoint {
    pub server: ServerEvidence,
    pub pane_id: String,
    pub pane_pid: u64,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub enum RequestRoute {
    Pane(RequestEndpoint),
    Inbox {
        recipient_identity_id: String,
    },
    /// Carried to a peer through Remote (#4536). The peer resolves `target_name`, or checks it
    /// against `target_id` when the sender gave a UUID, so there is no local recipient.
    /// `sender_name` is the sender's name at preparation, kept so a repeat is byte-identical.
    Remote {
        remote: String,
        target_id: Option<String>,
        target_name: String,
        sender_name: String,
    },
}

/// Delivery and attention are shared; only requests admit a final response.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum RequestKind {
    Request,
    Announcement,
}

impl RequestKind {
    pub fn as_str(self) -> &'static str {
        match self {
            Self::Request => "request",
            Self::Announcement => "announcement",
        }
    }
}

/// Who made a request, recorded once at creation and never derived from names or content.
/// Callers create `Person` or `Automation`; only a row from before origins were recorded
/// is `Unknown`, which consumers treat as `Person`.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum RequestOrigin {
    Person,
    Automation,
    Unknown,
}

impl RequestOrigin {
    pub fn as_str(self) -> &'static str {
        match self {
            Self::Person => "person",
            Self::Automation => "automation",
            Self::Unknown => "unknown",
        }
    }

    /// The stored value; a row from before origins were recorded has none.
    pub fn stored(self) -> Option<&'static str> {
        match self {
            Self::Unknown => None,
            known => Some(known.as_str()),
        }
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum AttemptStatus {
    Prepared,
    Sending,
    Sent,
    Queued,
    Uncertain,
    DefinitelyFailed,
}

impl AttemptStatus {
    pub fn as_str(self) -> &'static str {
        match self {
            Self::Prepared => "prepared",
            Self::Sending => "sending",
            Self::Sent => "sent",
            Self::Queued => "queued",
            Self::Uncertain => "uncertain",
            Self::DefinitelyFailed => "definitely_failed",
        }
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Settlement {
    Sent,
    /// A remote peer accepted the request and will deliver it later: queued, not yet sent. No
    /// other route holds a request this way.
    Held,
    Uncertain,
    DefinitelyFailed,
}

/// Advisory pane notification is independent of the inbox delivery state.
/// Claimed means input may have happened if the caller disappeared before settlement.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum WakeState {
    NotAttempted,
    Claimed,
    Sent,
    Unavailable,
    Uncertain,
}

impl WakeState {
    pub fn as_str(self) -> &'static str {
        match self {
            Self::NotAttempted => "not_attempted",
            Self::Claimed => "claimed",
            Self::Sent => "sent",
            Self::Unavailable => "unavailable",
            Self::Uncertain => "uncertain",
        }
    }
}

pub struct WakeClaim {
    pub state: WakeState,
    pub claimed: bool,
    /// Captured with the held decision; Some(0) denotes a cleared policy whose
    /// request remains owned by its checklist instead of an individual wake.
    pub digest_until_ms: Option<u64>,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Originator {
    Unknown,
    Explicit(String),
    Verified(String),
}

impl Originator {
    pub fn identity_id(&self) -> Option<&str> {
        match self {
            Self::Unknown => None,
            Self::Explicit(id) | Self::Verified(id) => Some(id),
        }
    }
    pub fn as_str(&self) -> &'static str {
        match self {
            Self::Unknown => "unknown",
            Self::Explicit(_) => "explicit",
            Self::Verified(_) => "verified",
        }
    }
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct RequestAttempt {
    /// The thread this request replies in: its root request (#6407). Set by dispatch.
    pub thread_root_request_id: Option<String>,
    pub kind: RequestKind,
    pub origin: RequestOrigin,
    /// Original communication scope, independent of current room membership.
    pub room_id: Option<String>,
    pub attempt_id: String,
    pub request_id: String,
    pub originator: Originator,
    pub recipient_identity_id: Option<String>,
    pub nonce: Option<String>,
    pub identity_id: Option<String>,
    pub route: RequestRoute,
    pub wait_active: bool,
    pub status: AttemptStatus,
    pub preamble_every: Option<u64>,
    pub inject_preamble: bool,
    pub cadence_reserved: bool,
    pub prepared_at_ms: u64,
    pub sending_at_ms: Option<u64>,
    pub settled_at_ms: Option<u64>,
    pub wait_released_at_ms: Option<u64>,
    pub response_submitted_at_ms: Option<u64>,
    pub withdrawal: Option<Withdrawal>,
    pub expires_at_ms: u64,
    pub retention_days: u64,
    pub retention_expires_at_ms: u64,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct FinalResponse {
    pub request_id: String,
    pub attempt_id: String,
    pub route: RequestRoute,
    pub body: String,
    pub body_bytes: u64,
    pub submitted_at_ms: u64,
    pub response_expires_at_ms: u64,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub enum ResponseLookup {
    Available(Box<FinalResponse>),
    Withdrawn(Withdrawal),
    Unavailable,
    NotRequired,
}

/// A bounded, ordered sample of retained IDs and the total range cardinality.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct RequestIdMatches {
    pub ids: Vec<String>,
    pub total: u64,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub enum ResultSelectionRejection {
    PrefixTooShort,
    Ambiguous(RequestIdMatches),
}

pub struct PreambleReservation {
    pub identity_id: String,
    pub every: u64,
}

pub struct PrepareRequest {
    pub kind: RequestKind,
    pub origin: RequestOrigin,
    pub room_id: Option<String>,
    pub request_id: String,
    pub message: String,
    pub route: RequestRoute,
    pub wait: bool,
    pub expires_at_ms: u64,
    pub originator: Originator,
    pub recipient_identity_id: Option<String>,
    pub preamble: Option<PreambleReservation>,
}

#[derive(Debug)]
pub struct PreparedRequest {
    pub attempt_id: String,
    pub request_id: String,
    pub inject_preamble: bool,
    pub previous_request_id: Option<String>,
    pub digest_until_ms: Option<u64>,
    /// Held at its pair's talk limit until a person resumes it: no wake, no Digest item.
    pub held_for_person: bool,
}

pub struct SubmitResponse {
    pub request_id: String,
    pub proof: ResponseProof,
    pub body: String,
}

/// Local correlation only, never caller identity or remote authorization.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum ResponseProof {
    Recorded {
        attempt_id: String,
        endpoint: RequestEndpoint,
    },
    Compact([u8; 16]),
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct StoredPrompt {
    pub message: String,
    pub message_bytes: u64,
    pub expires_at_ms: u64,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct RawRequestContext {
    pub attempt: RequestAttempt,
    pub message: Option<String>,
    pub message_bytes: Option<u64>,
    pub expires_at_ms: Option<u64>,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub enum RequestPrompt {
    Retained(StoredPrompt),
    Expired { expires_at_ms: u64 },
    Unavailable,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct RequestContext {
    pub attempt: RequestAttempt,
    pub prompt: RequestPrompt,
}

/// Records are exposed only inside the invocation's transaction: immediate for
/// writes, a consistent snapshot for read-only observation. Domain decisions
/// remain in RequestService, not in SQL adapters.
pub trait RequestRecords {
    type Error;
    /// One resolver result from this request transaction's configuration snapshot.
    /// Legacy repositories without orchestration retain their existing Digest port.
    fn orchestration_receiving_policy(
        &self,
        _identity_id: &str,
        _now_ms: u64,
    ) -> Result<Option<crate::orchestration::receiving::OrchReceivingPolicy>, Self::Error> {
        Ok(None)
    }
    /// Published policy for release, even after the finite hold lease expires.
    fn resolved_receiving_policy(
        &self,
        identity: &str,
        now_ms: u64,
    ) -> Result<Option<crate::orchestration::receiving::OrchReceivingPolicy>, Self::Error>;
    fn digest_pending_wake(
        &self,
        identity: &str,
    ) -> Result<Option<digest::DigestPendingWake>, Self::Error>;
    fn write_digest_pending_wake(
        &mut self,
        identity: &str,
        marker: Option<&digest::DigestPendingWake>,
    ) -> Result<(), Self::Error>;
    fn digest_wake_clock(&self) -> Result<digest::DigestWakeClock, Self::Error>;
    fn write_digest_wake_clock(
        &mut self,
        clock: &digest::DigestWakeClock,
    ) -> Result<(), Self::Error>;
    fn digest_wake_candidates(
        &self,
        after: Option<&str>,
        limit: u64,
    ) -> Result<Vec<String>, Self::Error>;
    fn increment_flow(&mut self, row: &flow::FlowRow) -> Result<(), Self::Error>;
    fn flow_rows(&self, since_ms: u64, now_ms: u64) -> Result<Vec<flow::FlowRow>, Self::Error>;
    fn prune_flow(&mut self, through_bucket_ms: u64, limit: u64) -> Result<(), Self::Error>;
    /// Group newly covered retained exchanges before advancing the selected watermark.
    fn record_ackall_flow(
        &mut self,
        identity: &str,
        incoming: bool,
        latest: u64,
        now_ms: u64,
    ) -> Result<(), Self::Error>;
    fn digest_policy(&self, identity_id: &str)
    -> Result<Option<digest::DigestPolicy>, Self::Error>;
    /// Whether a bound recipient's driver and pane can report `Idle` via hooks (or the identity
    /// is unbound without a live pane).
    fn digest_recipient_can_report_idle(&self, identity_id: &str) -> Result<bool, Self::Error> {
        let _ = identity_id;
        Ok(true)
    }
    fn write_digest_policy(&mut self, policy: &digest::DigestPolicy) -> Result<(), Self::Error>;
    fn delivery_policy(&self, request_id: &str) -> Result<digest::DeliveryPolicy, Self::Error>;
    /// Whether the request asks to type a line into a terminal (#7184). Only Allow or Deny,
    /// through Core, answers such a request; an ordinary reply is refused.
    fn is_terminal_send(&self, request_id: &str) -> Result<bool, Self::Error> {
        let _ = request_id;
        Ok(false)
    }
    /// The terminal send a request carries, as stored (#7184).
    fn terminal_send(
        &self,
        request_id: &str,
    ) -> Result<Option<terminal_send::TerminalSend>, Self::Error> {
        let _ = request_id;
        Ok(None)
    }
    /// The turn-output capture of a passthrough, once its text is in the pane.
    fn passthrough_capture(
        &self,
        request_id: &str,
    ) -> Result<Option<passthrough::PassthroughCapture>, Self::Error>;
    /// The turn the recipient's verified binding shows running, if one is.
    fn running_turn(
        &self,
        identity_id: &str,
    ) -> Result<Option<passthrough::RunningTurn>, Self::Error>;
    /// Starts the `pending` capture of a passthrough whose paste was just claimed, before any
    /// text is typed, so a turn the text starts binds to it however soon its prompt arrives.
    fn start_passthrough_capture(
        &mut self,
        request_id: &str,
        claimed_at_ms: u64,
    ) -> Result<(), Self::Error>;
    /// Starts the `pending` capture of a request typed to a driver that captures replies
    /// (#7126): it binds only a turn whose prompt is exactly `prompt`, and its answer is
    /// recorded as the request's reply.
    fn start_reply_capture(
        &mut self,
        request_id: &str,
        prompt: &str,
        claimed_at_ms: u64,
    ) -> Result<(), Self::Error>;
    /// The typed text joined `turn`, already running when the send began: a capture still
    /// `pending` binds to it at once (`folded`). One a prompt has bound is left as it is.
    fn fold_passthrough_capture(
        &mut self,
        request_id: &str,
        turn: &passthrough::RunningTurn,
        now_ms: u64,
    ) -> Result<(), Self::Error>;
    /// Nothing was typed: a capture still `pending` is removed.
    fn withdraw_passthrough_capture(&mut self, request_id: &str) -> Result<(), Self::Error>;
    fn write_delivery_policy(
        &mut self,
        request_id: &str,
        policy: &digest::DeliveryPolicy,
    ) -> Result<(), Self::Error>;
    fn hold_digest_item(
        &mut self,
        identity_id: &str,
        request_id: &str,
        kind: digest::DigestKind,
        source: digest::DigestSource,
        now_ms: u64,
    ) -> Result<(), Self::Error>;
    fn has_digest_item(
        &self,
        identity_id: &str,
        request_id: &str,
        source: digest::DigestSource,
    ) -> Result<bool, Self::Error>;
    fn digest_inventory(
        &self,
        identity_id: &str,
        checklist_id: Option<&str>,
        after: u64,
        now_ms: u64,
    ) -> Result<(u64, u64), Self::Error>;
    fn digest_counters(&self, identity_id: &str) -> Result<digest::DigestCounters, Self::Error>;
    fn mark_digest_due(
        &mut self,
        identity_id: &str,
        through_sequence: u64,
    ) -> Result<(), Self::Error>;
    /// Unsealed retained items at or below the eligibility watermark.
    fn digest_due_inventory(
        &self,
        identity_id: &str,
        through_sequence: u64,
        now_ms: u64,
    ) -> Result<(u64, u64), Self::Error>;
    /// Unsealed retained items admitted by the current receiving policy.
    fn digest_selected_inventory(
        &self,
        identity_id: &str,
        through_sequence: u64,
        selection: digest::DigestSelection,
        now_ms: u64,
    ) -> Result<(u64, u64), Self::Error>;
    fn digest_selected_items(
        &self,
        identity_id: &str,
        limit: u64,
        selection: digest::DigestSelection,
        now_ms: u64,
    ) -> Result<Vec<digest::DigestItem>, Self::Error>;
    /// Oldest retained item still pending or in the active claim.
    fn digest_oldest_held(
        &self,
        identity_id: &str,
        now_ms: u64,
    ) -> Result<Option<u64>, Self::Error>;
    /// Drop a message's unsealed Digest reference so the ordinary wake can type it.
    fn release_digest_item(
        &mut self,
        identity_id: &str,
        request_id: &str,
        source: digest::DigestSource,
    ) -> Result<bool, Self::Error>;
    /// Allow one more wake for a request whose last wake typed nothing (`unavailable`).
    fn reopen_wake(&mut self, request_id: &str) -> Result<bool, Self::Error>;
    /// The stored facts that decide one message's delivery state; reads rows only.
    fn delivery_facts(
        &self,
        attempt: &RequestAttempt,
        now_ms: u64,
    ) -> Result<delivery::DeliveryFacts, Self::Error>;
    fn digest_items(
        &self,
        identity_id: &str,
        checklist_id: Option<&str>,
        after: u64,
        limit: u64,
        now_ms: u64,
    ) -> Result<Vec<digest::DigestItem>, Self::Error>;
    /// Items sealed in a checklist typed at an idle opportunity that no prompt has carried
    /// yet (#4858), oldest first. Only a turn-boundary claim may offer them again.
    fn digest_unconfirmed_items(
        &self,
        identity_id: &str,
        limit: u64,
        now_ms: u64,
    ) -> Result<Vec<digest::DigestItem>, Self::Error>;
    /// Returns the unconfirmed items with these sequences to the held pool, so the claim that
    /// follows seals them again. Their checklist keeps its settlement.
    fn release_unconfirmed_digest(
        &mut self,
        identity_id: &str,
        sequences: &[u64],
    ) -> Result<u64, Self::Error>;
    /// Confirms the idle checklists whose unconfirmed members are all closed, so a claim does not
    /// scan them again. A checklist that holds one of the `open` sequences, or a member past
    /// `scanned_through` (the scan stopped before it), is kept.
    fn retire_unconfirmed_digest(
        &mut self,
        identity_id: &str,
        open: &[u64],
        scanned_through: u64,
        now_ms: u64,
    ) -> Result<u64, Self::Error>;
    /// The identity's turn-boundary claim that was made at or before `claimed_before_ms` and is
    /// still claimed: a Stop hook that never settled it.
    fn stale_turn_boundary_claim(
        &self,
        identity_id: &str,
        claimed_before_ms: u64,
    ) -> Result<Option<digest::DigestChecklist>, Self::Error>;
    /// Settles a stranded claim `uncertain` (it is never typed again) and confirmed (it opens no
    /// continuation), and returns the `release` sequences to the held pool.
    fn reap_digest_claim(
        &mut self,
        checklist: &digest::DigestChecklist,
        release: &[u64],
        now_ms: u64,
    ) -> Result<(), Self::Error>;
    fn digest_checklist(&self, id: &str) -> Result<Option<digest::DigestChecklist>, Self::Error>;
    fn active_digest_checklist(
        &self,
        identity_id: &str,
    ) -> Result<Option<digest::DigestChecklist>, Self::Error>;
    fn create_digest_checklist(
        &mut self,
        checklist: &digest::DigestChecklist,
        now_ms: u64,
        opportunity: digest::DigestOpportunity,
        sealed_count: u64,
        selection: digest::DigestSelection,
        members: Option<&[u64]>,
    ) -> Result<(), Self::Error>;
    fn settle_digest_checklist(
        &mut self,
        checklist: &digest::DigestChecklist,
        state: digest::DigestState,
        now_ms: u64,
        carry: digest::DigestCarry,
    ) -> Result<(), Self::Error>;
    fn digest_history(
        &self,
        identity: &str,
        checklist: Option<&str>,
        after: u64,
        limit: u64,
    ) -> Result<digest::DigestHistoryPage, Self::Error>;
    fn notification(
        &self,
        request_id: &str,
    ) -> Result<Option<notification::NotificationRecord>, Self::Error>;
    fn create_notification(
        &mut self,
        request_id: &str,
        policy: &notification::NotificationPolicy,
    ) -> Result<(), Self::Error>;
    fn set_notification(
        &mut self,
        request_id: &str,
        value: &notification::NotificationRecord,
    ) -> Result<(), Self::Error>;
    fn list_request_history(
        &self,
        query: &history::HistoryQuery,
        limit: u64,
        now_ms: u64,
    ) -> Result<Vec<history::HistoryRecord>, Self::Error>;
    /// The viewer/member conversation, newest first, at most `limit` (#5807). Room
    /// messages are out of scope; the filter runs before the limit.
    fn list_conversation(
        &self,
        query: &history::ConversationQuery,
        limit: u64,
        now_ms: u64,
    ) -> Result<Vec<history::ConversationRecord>, Self::Error>;
    /// The room's change position and the retained room requests changed after `since`.
    fn room_change_counts(
        &self,
        room_id: &str,
        since: Option<u64>,
        now_ms: u64,
    ) -> Result<history::RoomChangeCounts, Self::Error>;
    /// Counts over the same scope; `since` `None` counts nothing as changed.
    fn conversation_counts(
        &self,
        viewer_id: &str,
        member_id: &str,
        since: Option<&history::ConversationPosition>,
        now_ms: u64,
    ) -> Result<history::ConversationCounts, Self::Error>;
    /// The originator's answered requests, newest answer first, at most `limit`.
    fn list_answers(
        &self,
        query: &history::AnswersQuery,
        limit: u64,
        now_ms: u64,
    ) -> Result<Vec<history::AnsweredRequest>, Self::Error>;
    fn find_request_history(
        &self,
        request_id: &str,
    ) -> Result<Option<attention::AttentionRecord>, Self::Error>;
    fn list_open_requests(
        &self,
        query: &inbox::OpenQuery,
        now_ms: u64,
    ) -> Result<Vec<history::HistoryRecord>, Self::Error>;
    /// Read effective membership while holding the request preparation transaction.
    fn room_has_recipient(&self, room_id: &str, identity_id: &str) -> Result<bool, Self::Error>;
    fn find_attention(
        &self,
        identity_id: &str,
        request_id: &str,
    ) -> Result<Option<attention::AttentionRecord>, Self::Error>;
    fn list_attention(
        &self,
        identity_id: &str,
        after: u64,
        limit: u64,
        now_ms: u64,
    ) -> Result<Vec<attention::AttentionRecord>, Self::Error>;
    fn list_response_attention(
        &self,
        identity_id: &str,
        room_id: Option<&str>,
        after: u64,
        limit: u64,
        now_ms: u64,
    ) -> Result<Vec<attention::AttentionRecord>, Self::Error>;
    fn identity_is_active(&self, identity_id: &str) -> Result<bool, Self::Error>;
    /// An active identity marked as a person by the reserved `user` metadata entry.
    fn identity_is_user(&self, identity_id: &str) -> Result<bool, Self::Error>;
    /// Sending rules and talk limits for one agent-to-agent request, decided at the
    /// preparation transaction's captured instant (#4892).
    fn talk_admission(
        &self,
        from: &str,
        to: &str,
        now_ms: u64,
    ) -> Result<crate::orchestration::sending::OrchTalkAdmission, Self::Error>;
    /// Requests held at the talk limit between `a` and `b`, both directions.
    fn held_for_person(
        &self,
        a: &str,
        b: &str,
    ) -> Result<Vec<crate::orchestration::sending::OrchHeld>, Self::Error>;
    /// Release the pair: drop the `released` holds (an expired hold stays), restart its
    /// window at `now_ms`, give each released attempt a fresh normal expiry capped by its
    /// retained text, and journal the release.
    fn release_person_holds(
        &mut self,
        a: &str,
        b: &str,
        released: &[crate::orchestration::sending::OrchHeld],
        actor: Option<&str>,
        now_ms: u64,
    ) -> Result<(), Self::Error>;
    /// Journal once that a request held for a person expires unsent; a no-op for any
    /// request the talk limit did not hold.
    fn expire_person_hold(&mut self, request_id: &str, now_ms: u64) -> Result<(), Self::Error>;
    /// Journal that a prepared request passed its sending rule only through a route grant.
    fn journal_route_grant(
        &mut self,
        request_id: &str,
        from: &str,
        to: &str,
        now_ms: u64,
    ) -> Result<(), Self::Error>;
    /// Keep a prepared request waiting for a person: no wake and no Digest item.
    fn hold_for_person(
        &mut self,
        request_id: &str,
        from: &str,
        to: &str,
        now_ms: u64,
    ) -> Result<(), Self::Error>;
    fn find_recipient_attention(
        &self,
        identity_id: &str,
        request_id: &str,
    ) -> Result<Option<attention::AttentionRecord>, Self::Error>;
    fn list_recipient_attention(
        &self,
        identity_id: &str,
        room_id: Option<&str>,
        after: u64,
        limit: u64,
        now_ms: u64,
    ) -> Result<Vec<attention::AttentionRecord>, Self::Error>;
    /// Guard the observed revision; a missing update must not count as an ack.
    fn acknowledge_revision(
        &mut self,
        identity_id: &str,
        request_id: &str,
        revision: u64,
    ) -> Result<bool, Self::Error>;
    /// Advance the watermark only for the transaction's observed latest revision.
    fn acknowledge_through(&mut self, identity_id: &str, latest: u64) -> Result<bool, Self::Error>;
    fn acknowledge_recipient_revision(
        &mut self,
        identity_id: &str,
        request_id: &str,
        revision: u64,
    ) -> Result<bool, Self::Error>;
    fn acknowledge_recipient_through(
        &mut self,
        identity_id: &str,
        latest: u64,
    ) -> Result<bool, Self::Error>;
    fn incoming_watermark(
        &self,
        identity_id: &str,
        room_id: Option<&str>,
        now_ms: u64,
    ) -> Result<u64, Self::Error>;
    fn find_attempt(&self, attempt_id: &str) -> Result<Option<RequestAttempt>, Self::Error>;
    fn find_request(&self, request_id: &str) -> Result<Option<RequestAttempt>, Self::Error>;
    /// Indexed half-open request-ID range, narrowed by the stored metadata horizon.
    /// Return at most `limit` IDs and the total, counting overflow only when needed.
    fn retained_request_ids(
        &self,
        lower: &str,
        upper: &str,
        now_ms: u64,
        limit: u64,
    ) -> Result<RequestIdMatches, Self::Error>;
    fn wake_state(&self, request_id: &str, now_ms: u64) -> Result<Option<WakeState>, Self::Error>;
    fn claim_wake(
        &mut self,
        request_id: &str,
        receipt_deadline_ms: Option<u64>,
    ) -> Result<bool, Self::Error>;
    fn settle_wake(
        &mut self,
        request_id: &str,
        state: WakeState,
        now_ms: u64,
    ) -> Result<bool, Self::Error>;
    fn find_context(&self, request_id: &str) -> Result<Option<RawRequestContext>, Self::Error>;
    fn find_response(&self, request_id: &str) -> Result<Option<FinalResponse>, Self::Error>;
    /// Marks an accepted final as quiet: a confirmation whose originator notice is
    /// never a wake reason (#6985).
    fn mark_response_quiet(&mut self, request_id: &str) -> Result<(), Self::Error>;
    fn response_quiet(&self, request_id: &str) -> Result<bool, Self::Error>;
    fn find_active_request(&self, route: &RequestRoute) -> Result<Option<String>, Self::Error>;
    fn create_attempt(
        &mut self,
        attempt: &RequestAttempt,
        prompt: &StoredPrompt,
        originator_revision: u64,
    ) -> Result<(), Self::Error>;
    /// Inserts final and completion marker atomically; fails if exactly one
    /// matching previously-uncompleted attempt cannot be marked.
    fn create_response(&mut self, response: &FinalResponse) -> Result<(), Self::Error>;
    /// Set withdrawal only on an unanswered, not-yet-withdrawn attempt.
    fn withdraw_request(
        &mut self,
        attempt_id: &str,
        withdrawal: &Withdrawal,
    ) -> Result<bool, Self::Error>;
    fn update_state(
        &mut self,
        attempt: &RequestAttempt,
        status: AttemptStatus,
        reserved: bool,
        now_ms: u64,
        horizon: Option<u64>,
    ) -> Result<bool, Self::Error>;
    fn release_wait(&mut self, attempt_id: &str, now_ms: u64) -> Result<bool, Self::Error>;
    fn preamble_count(&self, identity_id: &str) -> Result<u64, Self::Error>;
    fn set_preamble_count(
        &mut self,
        identity_id: &str,
        count: u64,
        now_ms: u64,
    ) -> Result<(), Self::Error>;
    fn attention_counter(&self, identity_id: &str) -> Result<Option<u64>, Self::Error>;
    /// Preserves the acknowledged-through watermark; must reject a changed
    /// expected counter rather than overwriting concurrent ownership.
    fn set_attention_counter(
        &mut self,
        identity_id: &str,
        expected: Option<u64>,
        next: u64,
    ) -> Result<(), Self::Error>;
    fn set_attention_revision(
        &mut self,
        request_id: &str,
        revision: u64,
    ) -> Result<(), Self::Error>;
    fn recipient_attention_counter(&self, identity_id: &str) -> Result<Option<u64>, Self::Error>;
    fn set_recipient_attention_counter(
        &mut self,
        identity_id: &str,
        expected: Option<u64>,
        next: u64,
    ) -> Result<(), Self::Error>;
    fn set_recipient_attention_revision(
        &mut self,
        request_id: &str,
        revision: u64,
    ) -> Result<(), Self::Error>;
    fn expired_attempts(&self, now_ms: u64, limit: u64)
    -> Result<Vec<RequestAttempt>, Self::Error>;
    fn clear_expired_prompts(&mut self, now_ms: u64, limit: u64) -> Result<(), Self::Error>;
    fn delete_expired_responses(&mut self, now_ms: u64, limit: u64) -> Result<(), Self::Error>;
    fn delete_retained(
        &mut self,
        now_ms: u64,
        settled_cutoff_ms: u64,
        limit: u64,
    ) -> Result<(), Self::Error>;
}

pub trait RequestRepository {
    type Error;
    fn with_request_transaction<T, E: From<Self::Error>>(
        &mut self,
        operation: impl FnOnce(&mut dyn RequestRecords<Error = Self::Error>) -> Result<T, E>,
    ) -> Result<T, E>;
    fn with_request_observation<T, E: From<Self::Error>>(
        &mut self,
        operation: impl FnOnce(&mut dyn RequestRecords<Error = Self::Error>) -> Result<T, E>,
    ) -> Result<T, E> {
        self.with_request_transaction(operation)
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum ResponseRejection {
    Withdrawn,
    NotRequired,
    InputInvalid,
    InputTooLarge,
    RequestNotFound,
    AttemptMismatch,
    RecipientMismatch,
    ReceiptMismatch,
    StateInvalid,
    Conflict,
    Expired,
    /// A terminal send is answered only with Allow or Deny (#7184).
    AllowOrDenyRequired,
}

impl ResponseRejection {
    pub fn code(self) -> &'static str {
        match self {
            Self::Withdrawn => "REQUEST_WITHDRAWN",
            Self::NotRequired => "RESPONSE_NOT_REQUIRED",
            Self::InputInvalid => "RESPONSE_INPUT_INVALID",
            Self::InputTooLarge => "RESPONSE_INPUT_TOO_LARGE",
            Self::RequestNotFound => "RESPONSE_REQUEST_NOT_FOUND",
            Self::AttemptMismatch => "RESPONSE_ATTEMPT_MISMATCH",
            Self::RecipientMismatch => "RESPONSE_RECIPIENT_MISMATCH",
            Self::ReceiptMismatch => "RESPONSE_RECEIPT_MISMATCH",
            Self::StateInvalid => "RESPONSE_STATE_INVALID",
            Self::Conflict => "RESPONSE_CONFLICT",
            Self::Expired => "RESPONSE_EXPIRED",
            Self::AllowOrDenyRequired => "TERMINAL_SEND_ANSWER_REQUIRED",
        }
    }
}

#[derive(Debug)]
pub enum RequestError<E> {
    Invalid(&'static str),
    InputTooLarge,
    Expired,
    NotFound,
    RoomRecipientNotMember,
    StateInvalid,
    AlreadyExists,
    CounterExhausted,
    RevisionExhausted,
    Response(ResponseRejection),
    Withdrawal(WithdrawalRejection),
    Attention(attention::AttentionRejection),
    Answer(inbox::AnswerRejection),
    ResultSelection(ResultSelectionRejection),
    Digest(digest::DigestRejection),
    SendNow(delivery::SendNowRejection),
    /// The sender's sending rule refuses this recipient; nothing was stored.
    RouteRestricted(Box<crate::orchestration::sending::OrchRouteRefusal>),
    /// The pair's held requests changed since the preview; preview again.
    HeldChanged,
    Repository(E),
}

impl<E> From<E> for RequestError<E> {
    fn from(error: E) -> Self {
        Self::Repository(error)
    }
}
impl<E> fmt::Display for RequestError<E> {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            Self::Invalid(message) => f.write_str(message),
            Self::InputTooLarge => f.write_str("Original request exceeds the UTF-8 byte limit."),
            Self::Expired => f.write_str("Request attempt has expired."),
            Self::NotFound => f.write_str("Request attempt was not found."),
            Self::RoomRecipientNotMember => {
                f.write_str("Recipient is not an active member of the selected room.")
            }
            Self::StateInvalid => f.write_str("Request attempt cannot make this transition."),
            Self::AlreadyExists => f.write_str("Request ID already has a retained final."),
            Self::CounterExhausted => f.write_str("Preamble cadence counter is exhausted."),
            Self::RevisionExhausted => {
                f.write_str("Exchange attention revision counter is exhausted.")
            }
            Self::Response(reason) => f.write_str(reason.code()),
            Self::Withdrawal(reason) => f.write_str(match reason {
                WithdrawalRejection::InputInvalid => "Withdrawal requires an originator, request ID and reason of 1–1024 UTF-8 bytes.",
                WithdrawalRejection::NotFound => "Request was not found or is no longer retained.",
                WithdrawalRejection::NotOriginator => "Only the recorded originator identity may withdraw; anonymous requests cannot be withdrawn.",
                WithdrawalRejection::NotRequired => "Announcements cannot be withdrawn as requests.",
                WithdrawalRejection::AlreadyFinal => "Request already has a submitted final response.",
                WithdrawalRejection::Conflict => "Request was already withdrawn with a different reason.",
            }),
            Self::Attention(reason) => reason.fmt(f),
            Self::Answer(inbox::AnswerRejection::NotWaiting) => {
                f.write_str("No open request from this originator is waiting on you.")
            }
            Self::Answer(inbox::AnswerRejection::Ambiguous(_)) => {
                f.write_str("Several open requests from this originator are waiting on you.")
            }
            Self::ResultSelection(ResultSelectionRejection::PrefixTooShort) => {
                f.write_str("Request-ID prefixes require at least 8 hex characters.")
            }
            Self::ResultSelection(ResultSelectionRejection::Ambiguous(_)) => {
                f.write_str("Request-ID prefix matches several retained requests.")
            }
            Self::Digest(reason) => f.write_str(reason.code()),
            Self::SendNow(reason) => f.write_str(reason.code()),
            Self::RouteRestricted(_) => f.write_str("ORCH_ROUTE_RESTRICTED"),
            Self::HeldChanged => f.write_str("Held requests changed since the preview; preview again."),
            Self::Repository(_) => f.write_str("Could not access request state."),
        }
    }
}
impl<E: Error + 'static> Error for RequestError<E> {
    fn source(&self) -> Option<&(dyn Error + 'static)> {
        match self {
            Self::Repository(e) => Some(e),
            _ => None,
        }
    }
}
