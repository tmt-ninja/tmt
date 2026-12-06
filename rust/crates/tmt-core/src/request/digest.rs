//! Digest is a delivery window over canonical requests, never a second inbox.

#[derive(Debug, Clone, Copy, PartialEq, Eq, Default)]
pub enum DigestKind {
    Decision,
    Review,
    #[default]
    Fyi,
    Result,
}
impl DigestKind {
    pub fn parse(value: &str) -> Option<Self> {
        match value {
            "decision" => Some(Self::Decision),
            "review" => Some(Self::Review),
            "fyi" => Some(Self::Fyi),
            "result" => Some(Self::Result),
            _ => None,
        }
    }
    pub fn as_str(self) -> &'static str {
        match self {
            Self::Decision => "decision",
            Self::Review => "review",
            Self::Fyi => "fyi",
            Self::Result => "result",
        }
    }
}

/// What the recipient is handed. A request carries its reply command; a passthrough is a
/// person's own text typed into the agent's pane as is, and is not a request to the agent.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Default)]
pub enum DeliveryMode {
    #[default]
    Request,
    Passthrough,
}
impl DeliveryMode {
    pub fn parse(value: &str) -> Option<Self> {
        match value {
            "request" => Some(Self::Request),
            "passthrough" => Some(Self::Passthrough),
            _ => None,
        }
    }
    pub fn as_str(self) -> &'static str {
        match self {
            Self::Request => "request",
            Self::Passthrough => "passthrough",
        }
    }
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct DeliveryPolicy {
    pub urgent: bool,
    pub kind: DigestKind,
    /// A request stored as queue-only (made before the sender option was removed)
    /// remains pull-only, even at a later opportunity.
    pub automatic: bool,
    pub mode: DeliveryMode,
}
impl Default for DeliveryPolicy {
    fn default() -> Self {
        Self {
            urgent: false,
            kind: DigestKind::Fyi,
            automatic: true,
            mode: DeliveryMode::Request,
        }
    }
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct DigestPolicy {
    pub identity_id: String,
    pub revision: u64,
    pub until_ms: u64,
    pub owner_identity_id: String,
    pub setter_identity_id: String,
    /// How long the rule's owner keeps the oldest held message at most, recorded
    /// with the hold so a message's latest send time is a Core fact.
    pub max_hold_ms: Option<u64>,
}
impl DigestPolicy {
    pub fn active(&self, now: u64) -> bool {
        now < self.until_ms
    }
    pub fn remaining_ms(&self, now: u64) -> u64 {
        self.until_ms.saturating_sub(now)
    }
    pub fn holds(&self, sender: Option<&str>, urgent: bool, now: u64) -> bool {
        self.active(now) && !urgent && sender != Some(self.owner_identity_id.as_str())
    }
}

pub struct DigestPolicyWrite {
    pub identity_id: String,
    pub expected_revision: u64,
    /// Zero is an explicit clear; a set must be in the future.
    pub until_ms: u64,
    pub owner_identity_id: String,
    pub setter_identity_id: String,
    /// Only with a set; a clear never records one.
    pub max_hold_ms: Option<u64>,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct DigestPolicyView {
    pub policy: Option<DigestPolicy>,
    pub active_checklist: Option<DigestChecklist>,
    pub held_count: u64,
    pub observed_at_ms: u64,
}

/// Durable eligibility watermark and successful-checklist counter.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Default)]
pub struct DigestCounters {
    pub due_through_sequence: u64,
    pub delivered_digests: u64,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct DigestStats {
    pub identity_id: String,
    pub held_count: u64,
    pub oldest_held_age_ms: Option<u64>,
    pub delivered_digests: u64,
    pub due_count: u64,
    /// Core eligibility only; an extension owns the configured delivery deadline.
    pub next_eligible_at_ms: Option<u64>,
    pub observed_at_ms: u64,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct DigestDue {
    pub held_count: u64,
    pub through_sequence: u64,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct DigestItem {
    pub sequence: u64,
    pub identity_id: String,
    pub request_id: String,
    pub kind: DigestKind,
    pub source: DigestSource,
    pub created_at_ms: u64,
    pub checklist_id: Option<String>,
    /// Latest verified driver observation available when this reference first held.
    pub context_tokens_at_arrival: Option<u64>,
    pub context_observed_at_ms: Option<u64>,
    /// The recipient's driver activity phase when this reference first held; none is unknown.
    pub phase_at_arrival: Option<crate::binding::session::activity::ActivityPhase>,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum DigestSource {
    Incoming,
    Result,
    Timeout,
}
impl DigestSource {
    pub fn as_str(self) -> &'static str {
        match self {
            Self::Incoming => "incoming",
            Self::Result => "result",
            Self::Timeout => "timeout",
        }
    }
    pub fn parse(value: &str) -> Option<Self> {
        match value {
            "incoming" => Some(Self::Incoming),
            "result" => Some(Self::Result),
            "timeout" => Some(Self::Timeout),
            _ => None,
        }
    }
}

/// Membership admitted by the resolved receiving policy. Filtering does not
/// change the canonical request or its acknowledgment state.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum DigestSelection {
    All,
    /// Source narrowing only; request eligibility remains with the request service.
    Incoming,
    UrgentIncoming,
    Notices,
    None,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum DigestState {
    Claimed,
    Delivered,
    Unsent,
    Uncertain,
}
impl DigestState {
    pub fn as_str(self) -> &'static str {
        match self {
            Self::Claimed => "claimed",
            Self::Delivered => "delivered",
            Self::Unsent => "definitely_unsent",
            Self::Uncertain => "uncertain",
        }
    }
    pub fn parse(value: &str) -> Option<Self> {
        match value {
            "claimed" => Some(Self::Claimed),
            "delivered" => Some(Self::Delivered),
            "definitely_unsent" => Some(Self::Unsent),
            "uncertain" => Some(Self::Uncertain),
            _ => None,
        }
    }
}

/// A turn-boundary claim still claimed this long after it was made was stranded. The provider
/// stops a Stop hook after a few seconds, so the hook that made the claim can no longer print or
/// settle it (#4871).
pub const STALE_HOOK_CLAIM_MS: u64 = 10_000;

/// A summary is terminal notification evidence, never a request-ID reoffer.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Default)]
pub enum DigestProjection {
    #[default]
    Full,
    IncomingSummary {
        incoming_count: u64,
        urgent_count: u64,
    },
}

/// Class bits: ordinary = 1, urgent = 2. Membership is never copied here.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct DigestPendingWake {
    pub classes: u8,
    pub held_at_ms: u64,
    pub checklist_id: Option<String>,
}

#[derive(Debug, Clone, PartialEq, Eq, Default)]
pub struct DigestWakeClock {
    pub next_admission_ms: u64,
    pub scan_after_identity_id: Option<String>,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct DigestChecklist {
    pub id: String,
    pub identity_id: String,
    pub attempt_token: String,
    pub through_sequence: u64,
    pub state: DigestState,
    pub created_at_ms: u64,
    pub projection: DigestProjection,
}

/// Content-free evidence over existing retained checklist records, not an archive.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct DigestHistoryChecklist {
    pub checklist: DigestChecklist,
    pub settlement_sequence: u64,
    pub settled_at_ms: Option<u64>,
    pub opportunity: Option<DigestOpportunity>,
    pub sealed_count: Option<u64>,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct DigestHistoryPage {
    pub checklists: Vec<DigestHistoryChecklist>,
    pub through_sequence: u64,
    pub retained_from_sequence: Option<u64>,
    pub legacy_settled_count: u64,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct DigestHistoryRecord {
    pub evidence: DigestHistoryChecklist,
    pub retained_count: u64,
    pub items: Vec<DigestItem>,
    pub next_item_after: Option<u64>,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct DigestHistoryRead {
    pub observed_at_ms: u64,
    pub through_sequence: u64,
    pub retained_from_sequence: Option<u64>,
    pub legacy_settled_count: u64,
    pub delivered_digests: u64,
    pub checklists: Vec<DigestHistoryRecord>,
    pub next_after: Option<u64>,
}

/// What reached the recipient for a settled checklist (#6985).
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum DigestCarry {
    /// The checklist text itself; `message_started` is exact provider evidence that it
    /// started a message in a running turn.
    Text { message_started: bool },
    /// Only a wake line, which the recipient's own prompt hook expands. Settlement never
    /// confirms it: the hook does, and a hook that never ran leaves it to be offered again.
    WakeLine,
}

impl DigestCarry {
    pub fn message_started(self) -> bool {
        matches!(
            self,
            Self::Text {
                message_started: true
            }
        )
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum DigestOpportunity {
    /// The provider adapter has admitted this exact launch's turn boundary.
    TurnBoundary,
    /// Normal transport independently verified the current seat is idle.
    Idle,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum DigestRejection {
    Invalid,
    IdentityUnavailable,
    Conflict,
    AttemptMismatch,
    StateInvalid,
}
impl DigestRejection {
    pub fn code(self) -> &'static str {
        match self {
            Self::Invalid => "DIGEST_INPUT_INVALID",
            Self::IdentityUnavailable => "DIGEST_IDENTITY_UNAVAILABLE",
            Self::Conflict => "DIGEST_REVISION_CONFLICT",
            Self::AttemptMismatch => "DIGEST_ATTEMPT_MISMATCH",
            Self::StateInvalid => "DIGEST_STATE_INVALID",
        }
    }
}

/// Admission shared with the adapter's existing per-frame and joined-send writer
/// claims. No caller may mark external notice input before this decision.
pub fn hold_originator_notice<E>(
    records: &mut dyn super::RequestRecords<Error = E>,
    attempt: &super::RequestAttempt,
    kind: super::notification::HintKind,
    now: u64,
) -> Result<bool, super::RequestError<E>> {
    let Some(identity) = attempt.originator.identity_id() else {
        return Ok(false);
    };
    let (source, label) = match kind {
        super::notification::HintKind::Reply => (DigestSource::Result, DigestKind::Result),
        super::notification::HintKind::Timeout => (DigestSource::Timeout, DigestKind::Fyi),
    };
    let held = records.has_digest_item(identity, &attempt.request_id, source)?;
    // A quiet reply is always held, Digest or not: it never wakes the sender, never
    // goes unseen, and joins the next batch something else opens or the sender's next
    // turn boundary (#6985).
    let quiet = kind == super::notification::HintKind::Reply
        && records.response_quiet(&attempt.request_id)?;
    if !held {
        // The replier is the sender of a result notice. A person's reply is never held,
        // unless it is quiet: then holding is what keeps it from waking anyone.
        let from_user = match (kind, attempt.recipient_identity_id.as_deref()) {
            (super::notification::HintKind::Reply, Some(replier)) => {
                records.identity_is_user(replier)?
            }
            _ => false,
        };
        if (from_user && !quiet)
            || !records.identity_is_active(identity)?
            || !(quiet
                || records
                    .digest_policy(identity)?
                    .is_some_and(|p| p.holds(attempt.recipient_identity_id.as_deref(), false, now)))
        {
            return Ok(false);
        }
    }
    records.hold_digest_item(identity, &attempt.request_id, label, source, now)?;
    if let Some(mut value) = records.notification(&attempt.request_id)? {
        let state = match kind {
            super::notification::HintKind::Reply => &mut value.reply,
            super::notification::HintKind::Timeout => &mut value.timeout,
        };
        if *state == super::WakeState::Claimed {
            *state = super::WakeState::Unavailable;
            records.set_notification(&attempt.request_id, &value)?;
        }
    }
    Ok(true)
}
