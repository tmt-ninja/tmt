//! A line an agent asks to type into another member's extra terminal (#7184). The owning
//! member types directly; anyone else's line waits for the configured person to Allow or
//! Deny it. The ask is an ordinary request from the agent to that person, and its final,
//! which Core records, is how the agent learns the outcome. Nothing else answers it.

/// One sender sends at most one line a second to one terminal.
pub const SEND_INTERVAL_MS: u64 = 1_000;
/// At most this many lines wait for an answer on one terminal.
pub const PENDING_LIMIT: u64 = 3;
/// A line nobody answered within this long is not typed.
pub const EXPIRY_MS: u64 = 10 * 60_000;
/// A settled line stays listed this long, so every open card shows how it ended.
pub const SETTLED_LISTED_MS: u64 = 10 * 60_000;

/// Where a waiting line is. `allowed` is the short step between Allow and the typing result.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum TerminalSendState {
    Pending,
    Allowed,
    Typed,
    Denied,
    Expired,
    Failed,
}

impl TerminalSendState {
    pub fn parse(value: &str) -> Option<Self> {
        Some(match value {
            "pending" => Self::Pending,
            "allowed" => Self::Allowed,
            "typed" => Self::Typed,
            "denied" => Self::Denied,
            "expired" => Self::Expired,
            "failed" => Self::Failed,
            _ => return None,
        })
    }

    pub fn as_str(self) -> &'static str {
        match self {
            Self::Pending => "pending",
            Self::Allowed => "allowed",
            Self::Typed => "typed",
            Self::Denied => "denied",
            Self::Expired => "expired",
            Self::Failed => "failed",
        }
    }

    /// Still waiting on the person (or on the typing that Allow started).
    pub fn open(self) -> bool {
        matches!(self, Self::Pending | Self::Allowed)
    }
}

/// One waiting line, as Core stores it.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct TerminalSend {
    pub request_id: String,
    pub terminal_id: String,
    pub member_identity_id: String,
    pub sender_identity_id: String,
    pub line: String,
    pub created_at_ms: u64,
    pub expires_at_ms: u64,
    pub state: TerminalSendState,
    pub settled_at_ms: Option<u64>,
    /// The refusal code when typing failed after Allow.
    pub failure: Option<String>,
    /// Where the person answered, as the answering client labelled it.
    pub answered_via: Option<String>,
}

/// The request text the person reads, and the agent's own record of what it asked.
pub fn request_text(member: &str, terminal: &str, line: &str) -> String {
    format!("Type one line into {member} › {terminal}, then Enter:\n{line}")
}

/// The final Core records as the person's answer.
pub fn final_text(
    state: TerminalSendState,
    member: &str,
    terminal: &str,
    failure: Option<&str>,
) -> String {
    match state {
        TerminalSendState::Typed => {
            format!("Allowed: the line was typed into {member} › {terminal}.")
        }
        TerminalSendState::Denied => "Denied: nothing was typed.".to_owned(),
        TerminalSendState::Expired => {
            "Expired: nobody answered within 10 minutes; nothing was typed.".to_owned()
        }
        TerminalSendState::Failed => format!(
            "Allowed, but nothing was typed into {member} › {terminal}: {}.",
            failure.unwrap_or("TERMINAL_UNAVAILABLE")
        ),
        TerminalSendState::Pending | TerminalSendState::Allowed => {
            unreachable!("an open send has no final")
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn every_settled_state_has_a_final_that_says_whether_anything_was_typed() {
        assert_eq!(
            final_text(TerminalSendState::Typed, "gui-4", "Terminal 1", None),
            "Allowed: the line was typed into gui-4 › Terminal 1."
        );
        assert_eq!(
            final_text(TerminalSendState::Denied, "m", "t", None),
            "Denied: nothing was typed."
        );
        assert!(
            final_text(TerminalSendState::Expired, "m", "t", None).contains("nothing was typed")
        );
        assert_eq!(
            final_text(
                TerminalSendState::Failed,
                "gui-4",
                "Terminal 1",
                Some("TERMINAL_BUSY")
            ),
            "Allowed, but nothing was typed into gui-4 › Terminal 1: TERMINAL_BUSY."
        );
        for state in ["pending", "allowed", "typed", "denied", "expired", "failed"] {
            assert_eq!(TerminalSendState::parse(state).unwrap().as_str(), state);
        }
        assert!(
            TerminalSendState::Pending.open()
                && TerminalSendState::Allowed.open()
                && !TerminalSendState::Typed.open()
        );
    }
}
