//! Owner-visible retained conversation projections, independent of unread attention.

use super::{
    AttemptStatus, Originator, RequestKind, RequestPrompt,
    attention::{AttentionRecord, FinalState},
};

pub const HISTORY_LIMIT: u64 = 20;
pub const RESULTS_LIMIT: u64 = 8;
pub const HISTORY_MAX_LIMIT: u64 = 50;
pub const HISTORY_PREVIEW_CHARS: usize = 160;

#[derive(Debug, Clone, PartialEq, Eq)]
pub enum HistoryScope {
    Recipient {
        identity_id: String,
        room_id: Option<String>,
    },
    Room(String),
    /// Submitted finals authored by one identity across recipients and rooms,
    /// or only those answered by one recipient.
    OriginatorResults {
        originator_id: String,
        recipient_id: Option<String>,
    },
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub enum HistoryCursor {
    Prepared {
        prepared_at_ms: u64,
        request_id: String,
    },
    Submitted {
        submitted_at_ms: u64,
        request_id: String,
    },
}

impl HistoryCursor {
    pub fn timestamp(&self) -> u64 {
        match self {
            Self::Prepared { prepared_at_ms, .. } => *prepared_at_ms,
            Self::Submitted {
                submitted_at_ms, ..
            } => *submitted_at_ms,
        }
    }

    pub fn request_id(&self) -> &str {
        match self {
            Self::Prepared { request_id, .. } | Self::Submitted { request_id, .. } => request_id,
        }
    }
}

pub struct HistoryQuery {
    pub scope: HistoryScope,
    pub before: Option<HistoryCursor>,
    pub limit: u64,
}

/// Only the results view loads a bounded response prefix; full text stays in detail.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct ResponsePreview {
    pub text: String,
    pub truncated: bool,
}

/// The thread a reply belongs to (#6407): its root request and, while retained, the
/// root's exact text. Presentation owns the bounded, display-normalized line.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct ThreadRoot {
    pub request_id: String,
    pub text: Option<String>,
}

pub struct HistoryRecord {
    pub attention: AttentionRecord,
    pub preview: Option<String>,
    pub response_preview: Option<ResponsePreview>,
    /// Retained replies naming this request as their thread root (#6407).
    pub reply_count: u64,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct HistoryItem<T = ()> {
    pub delivery_policy: super::digest::DeliveryPolicy,
    /// What a passthrough's turn earned, with its state as of the read.
    pub capture: Option<super::passthrough::PassthroughCapture>,
    /// The line a terminal send asks to type, with its state as of the read (#7184).
    pub terminal_send: Option<super::terminal_send::TerminalSend>,
    pub request_id: String,
    /// The thread root this request replies in, if any (#6407).
    pub thread_root_request_id: Option<String>,
    pub room_id: Option<String>,
    pub recipient_identity_id: Option<String>,
    pub originator: Originator,
    pub kind: RequestKind,
    pub origin: super::RequestOrigin,
    pub prepared_at_ms: u64,
    pub delivery: AttemptStatus,
    /// The one state a person sees for this message; clients paint it as given.
    pub delivery_view: super::delivery::DeliveryView,
    /// Inbox acknowledgment only. Pane transport cannot prove agent read state.
    pub recipient_acknowledged: Option<bool>,
    pub final_state: FinalState<T>,
}

pub struct HistorySummary {
    pub item: HistoryItem,
    pub preview: Option<String>,
    pub response_preview: Option<ResponsePreview>,
    pub reply_count: u64,
}

pub struct HistoryPage {
    pub items: Vec<HistorySummary>,
    pub next_before: Option<HistoryCursor>,
}

/// A two-party conversation between the configured person and one member (#5807).
pub const CONVERSATION_LIMIT: u64 = 20;
/// `changedSince.count` is exact up to this cap, then `more`.
pub const CHANGED_SINCE_CAP: u64 = 50;

/// Where a conversation stood: each side's attention counter (the source behind the X
/// `--after` cursor) and how many in-scope requests were retained then.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct ConversationPosition {
    pub viewer: u64,
    pub member: u64,
    pub retained: u64,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub enum ConversationSince {
    Position(ConversationPosition),
    /// Well-formed, but from another scope.
    Foreign,
}

pub struct ConversationQuery {
    pub viewer_id: String,
    pub member_id: String,
    pub limit: u64,
    pub before: Option<HistoryCursor>,
    pub since: Option<ConversationSince>,
}

/// Keep projection for a marked outgoing exchange. Ordinary rows have none.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum KeepReplyState {
    Pending,
    Kept,
    NotKept,
    Removed,
}

/// A conversation row with the two counter values that last moved it.
pub struct ConversationRecord {
    pub keep_reply: Option<KeepReplyState>,
    pub history: HistoryRecord,
    /// The viewer-side and member-side revisions of this request.
    pub position: (u64, u64),
}

/// What the conversation counts at a read: the retained in-scope requests, those
/// created at or before `since`, and those moved past it (at most the cap plus one).
pub struct ConversationCounts {
    pub retained: u64,
    pub retained_at_since: u64,
    pub changed: u64,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum ConversationDirection {
    ToMember,
    FromMember,
}

pub struct ConversationSummary {
    pub keep_reply: Option<KeepReplyState>,
    pub summary: HistorySummary,
    pub direction: ConversationDirection,
    pub position: (u64, u64),
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum ChangedSince {
    Count { count: u64, more: bool },
    Unknown,
}

/// Where a room stood (#6375): the change cursor value its stamps are compared with. A
/// position names one store; it is never carried across data roots.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum RoomSince {
    Position(u64),
    /// Well-formed, but from another room.
    Foreign,
}

/// What the room counts at a read: the current change position, the floor below which
/// nothing is stamped, and the retained room requests stamped after `since` (at most the
/// cap plus one).
pub struct RoomChangeCounts {
    pub position: u64,
    pub floor: u64,
    pub changed: u64,
}

pub struct RoomChanges {
    pub position: u64,
    pub changed_since: Option<ChangedSince>,
}

pub struct ConversationPage {
    pub items: Vec<ConversationSummary>,
    pub next_before: Option<HistoryCursor>,
    pub position: ConversationPosition,
    pub changed_since: Option<ChangedSince>,
}

pub struct HistoryDetail {
    pub item: HistoryItem<String>,
    pub prompt: RequestPrompt,
}

/// What answered one of an originator's requests.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum AnswerKind {
    /// The reply submitted with the request's receipt.
    Final,
    /// The turn output a passthrough message earned (#4336).
    Turn,
}

impl AnswerKind {
    pub fn as_str(self) -> &'static str {
        match self {
            Self::Final => "final",
            Self::Turn => "turn",
        }
    }
}

/// Where an answers page stops: answers are ordered by when they arrived, newest first.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct AnswerCursor {
    pub answered_at_ms: u64,
    pub request_id: String,
}

/// An originator's answered requests, finals and passthrough turns in one order.
pub struct AnswersQuery {
    pub originator_id: String,
    pub before: Option<AnswerCursor>,
    pub limit: u64,
}

/// An answered request without its text: enough to count what is new.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct AnsweredRequest {
    pub request_id: String,
    pub kind: RequestKind,
    pub originator: Originator,
    pub recipient_identity_id: Option<String>,
    pub answered_at_ms: u64,
    pub answer: AnswerKind,
    /// The originator's attention revision for this request and whether they have acknowledged
    /// it; a final and an answered turn raise it alike (#4915).
    pub revision: u64,
    pub acknowledged: bool,
    /// The retained final a captured turn was taken from; a submitted final has none (#4993).
    pub response_id: Option<String>,
}

pub struct AnswersPage {
    pub items: Vec<AnsweredRequest>,
    pub next_before: Option<AnswerCursor>,
}
