//! Lines an agent asked to type into another member's terminal (#7184), in that agent's Talk
//! thread. Core owns the send: each one is a request from the agent to the person, and its
//! history item carries `terminalSend` for as long as the request is retained. The board reads
//! those items only while a Talk conversation is open, refreshes a waiting line through
//! `terminalSends.list`, and answers only through `terminalSends.answer`.
use crate::core::{Core, SquadError};
use serde_json::{Value, json};
use std::collections::{BTreeMap, BTreeSet};

#[cfg(test)]
pub(super) mod scenes;

/// How many of the person's newest requests one read covers.
const HISTORY_LIMIT: u64 = 100;
/// How often an open thread rereads while one of its lines still waits.
pub(super) const WAITING_REREAD_MS: u64 = 4_000;
/// What the board names itself as when it answers.
pub(super) const VIA: &str = "tmt ops";

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(super) enum State {
    Pending,
    Allowed,
    Typed,
    Denied,
    Expired,
    Failed,
}

impl State {
    fn parse(text: &str) -> Option<Self> {
        Some(match text {
            "pending" => Self::Pending,
            "allowed" => Self::Allowed,
            "typed" => Self::Typed,
            "denied" => Self::Denied,
            "expired" => Self::Expired,
            "failed" => Self::Failed,
            _ => return None,
        })
    }
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub(super) struct Send {
    /// The request ID, which is also the send ID.
    pub request: String,
    pub at_ms: u64,
    pub member_id: String,
    /// The member's name and the terminal's label, when Core still knows them.
    pub member: Option<String>,
    pub terminal: Option<String>,
    pub line: String,
    pub state: State,
    pub expires_at_ms: u64,
    pub settled_at_ms: Option<u64>,
    pub failure: Option<String>,
    pub via: Option<String>,
}

impl Send {
    /// Still answerable: waiting, and not yet past its expiry.
    pub(super) fn waiting(&self, now_ms: u64) -> bool {
        self.state == State::Pending && now_ms < self.expires_at_ms
    }

    fn from_history(item: &Value) -> Option<Self> {
        let send = &item["terminalSend"];
        Some(Self {
            request: item["requestId"].as_str()?.to_owned(),
            at_ms: item["preparedAtMs"].as_u64()?,
            member_id: send["memberId"].as_str()?.to_owned(),
            member: None,
            terminal: None,
            line: send["line"].as_str()?.to_owned(),
            state: State::parse(send["state"].as_str()?)?,
            expires_at_ms: send["expiresAtMs"].as_u64()?,
            settled_at_ms: send["settledAtMs"].as_u64(),
            failure: send["failure"].as_str().map(str::to_owned),
            via: send["answeredVia"].as_str().map(str::to_owned),
        })
    }

    /// Core's newer view of the same send: its live state and labels.
    fn refresh(&mut self, listed: &Value) {
        if let Some(state) = listed["state"].as_str().and_then(State::parse) {
            self.state = state;
        }
        let text = |field: &str| listed[field].as_str().map(str::to_owned);
        self.member = text("member").or(self.member.take());
        self.terminal = text("terminal").or(self.terminal.take());
        self.settled_at_ms = listed["settledAtMs"].as_u64().or(self.settled_at_ms);
        self.failure = text("failure").or(self.failure.take());
        self.via = text("answeredVia").or(self.via.take());
    }
}

/// Whether this Core offers terminal sends to the board.
pub(super) fn supported(operations: &[Value]) -> bool {
    ["terminalSends.list", "terminalSends.answer"]
        .iter()
        .all(|name| operations.iter().any(|op| op.as_str() == Some(name)))
}

/// Every send `agent` asked `me` to allow that Core still retains, oldest first.
pub(super) fn read(core: &Core, me: &str, agent: &str) -> Result<Vec<Send>, String> {
    let page = core
        .api(
            "requests.list",
            json!({"recipientId": me, "limit": HISTORY_LIMIT}),
        )
        .map_err(|error| error.to_string())?;
    let mut sends: Vec<Send> = page["items"]
        .as_array()
        .into_iter()
        .flatten()
        .filter(|item| item["sender"]["identityId"].as_str() == Some(agent))
        .filter_map(Send::from_history)
        .collect();
    sends.sort_by(|a, b| (a.at_ms, &a.request).cmp(&(b.at_ms, &b.request)));
    // Labels and a waiting line's live state come from Core's listing of open sends.
    let listed = core
        .api("terminalSends.list", json!({}))
        .map_err(|error| error.to_string())?;
    let listed: BTreeMap<&str, &Value> = listed["sends"]
        .as_array()
        .into_iter()
        .flatten()
        .filter_map(|send| Some((send["sendId"].as_str()?, send)))
        .collect();
    for send in &mut sends {
        if let Some(listed) = listed.get(send.request.as_str()) {
            send.refresh(listed);
        }
    }
    Ok(sends)
}

/// The person's Allow or Decline; Core returns the settled send.
pub(super) fn answer(core: &Core, request: &str, allow: bool) -> Result<Value, SquadError> {
    core.api(
        "terminalSends.answer",
        json!({"sendId": request, "allow": allow, "via": VIA}),
    )
}

/// What the board knows about the open thread's sends.
#[derive(Default)]
pub(in crate::board) struct Sends {
    pub(super) supported: Option<bool>,
    /// The agent whose sends are held, and when they were read.
    pub(super) agent: Option<String>,
    pub(super) read_ms: Option<u64>,
    pub(super) sends: Vec<Send>,
    pub(super) stale: bool,
    /// The send whose answer is in flight.
    pub(super) answering: Option<String>,
    /// Core's refusal of the last answer, per send; the buttons stay.
    pub(super) refusals: BTreeMap<String, String>,
    /// Sends whose whole line the person has opened with `z`.
    pub(super) zoomed: BTreeSet<String>,
}

impl Sends {
    /// Whether the open thread of `agent` needs a read now. `open` lists the requests the
    /// agent is waiting on the person for.
    pub(super) fn due(&self, agent: &str, open: &[&str], now_ms: u64) -> bool {
        if self.supported == Some(false) || self.answering.is_some() {
            return false;
        }
        if self.agent.as_deref() != Some(agent) || self.stale {
            return true;
        }
        // At most one read per interval, so a failing Core is not asked on every frame.
        if self
            .read_ms
            .is_some_and(|read| now_ms.saturating_sub(read) < WAITING_REREAD_MS)
        {
            return false;
        }
        let known = |request: &&str| self.sends.iter().any(|send| send.request == *request);
        !open.iter().all(known) || self.sends.iter().any(|send| send.state == State::Pending)
    }

    /// A read that failed keeps what the same thread showed and waits out the interval.
    pub(super) fn failed(&mut self, agent: &str, now_ms: u64) {
        if self.agent.as_deref() != Some(agent) {
            self.publish(agent, Vec::new(), now_ms);
        }
        self.read_ms = Some(now_ms);
        self.stale = false;
    }

    pub(super) fn publish(&mut self, agent: &str, sends: Vec<Send>, now_ms: u64) {
        if self.agent.as_deref() != Some(agent) {
            self.refusals.clear();
            self.zoomed.clear();
        }
        self.agent = Some(agent.to_owned());
        self.read_ms = Some(now_ms);
        self.stale = false;
        self.refusals.retain(|request, _| {
            sends
                .iter()
                .any(|send| &send.request == request && send.state == State::Pending)
        });
        self.sends = sends;
    }

    pub(super) fn for_agent(&self, agent: &str) -> &[Send] {
        if self.agent.as_deref() == Some(agent) {
            &self.sends
        } else {
            &[]
        }
    }
}

impl super::app::App {
    /// Whether the open thread of `agent` reads its terminal sends now: `Some(supported)`
    /// with what is known about Core's support, or `None` when nothing is due.
    pub(super) fn terminal_sends_due(&self, agent: &str) -> Option<Option<bool>> {
        let row = self.target_row(&self.conversation_target()?)?;
        let open: Vec<&str> = row["waitingOnYou"]
            .as_array()
            .into_iter()
            .flatten()
            .filter_map(|item| item["requestId"].as_str())
            .collect();
        self.terminal_sends
            .due(agent, &open, crate::status::now_ms())
            .then_some(self.terminal_sends.supported)
    }
}

/// What one Talk thread shows of its sends; a change repaints it.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub(in crate::board) struct Shown {
    pub sends: Vec<Send>,
    pub answering: Option<String>,
    pub refusals: BTreeMap<String, String>,
    pub zoomed: BTreeSet<String>,
    /// The sends still answerable, with whole minutes left, so the countdown repaints
    /// once a minute and an expired line settles without a read.
    pub waiting: BTreeMap<String, u64>,
}

impl Shown {
    pub(super) fn send(&self, request: &str) -> Option<&Send> {
        self.sends.iter().find(|send| send.request == request)
    }
}

/// Whole minutes left before a waiting line expires, at least one.
pub(super) fn minutes_left(send: &Send, now_ms: u64) -> u64 {
    send.expires_at_ms
        .saturating_sub(now_ms)
        .div_ceil(60_000)
        .max(1)
}

impl super::app::App {
    pub(in crate::board) fn terminal_sends_shown(&self, agent: &str) -> Shown {
        let sends = self.terminal_sends.for_agent(agent).to_vec();
        let now_ms = crate::status::now_ms();
        Shown {
            waiting: sends
                .iter()
                .filter(|send| send.waiting(now_ms))
                .map(|send| (send.request.clone(), minutes_left(send, now_ms)))
                .collect(),
            answering: self.terminal_sends.answering.clone(),
            refusals: self.terminal_sends.refusals.clone(),
            zoomed: self.terminal_sends.zoomed.clone(),
            sends,
        }
    }
}

/// A control on a waiting line's card.
#[derive(Clone, Copy, Debug, PartialEq, Eq, PartialOrd, Ord)]
pub(super) enum Action {
    Allow,
    Decline,
    /// Show the whole line when it does not fit the card, or fold it again.
    Zoom,
}

impl Action {
    /// The key and its word, painted in the board's key convention.
    pub(super) fn hint(self, zoomed: bool) -> (&'static str, &'static str) {
        match self {
            Self::Allow => ("a", "Allow"),
            Self::Decline => ("d", "Decline"),
            Self::Zoom if zoomed => ("z", "fold line"),
            Self::Zoom => ("z", "show whole line"),
        }
    }
}

/// At most this many rows of a line show before the card folds it behind `z`.
pub(super) const FOLDED_ROWS: usize = 6;

impl super::app::App {
    /// a, d and z act on the focused card; Esc only leaves it, the line still waiting.
    pub(super) fn terminal_send_key(
        &mut self,
        key: ratatui::crossterm::event::KeyEvent,
    ) -> Option<super::app::Effect> {
        use ratatui::crossterm::event::KeyCode;
        if !key.modifiers.is_empty() {
            return None;
        }
        let request = self.focused_terminal_send()?;
        let action = match key.code {
            KeyCode::Esc => {
                self.leave_link_focus();
                return Some(super::app::Effect::None);
            }
            KeyCode::Char('a') => Action::Allow,
            KeyCode::Char('d') => Action::Decline,
            KeyCode::Char('z') => Action::Zoom,
            _ => return None,
        };
        Some(self.terminal_send_action(&request, action))
    }

    pub(super) fn terminal_send_action(
        &mut self,
        request: &str,
        action: Action,
    ) -> super::app::Effect {
        use super::app::{Effect, Request};
        let allow = match action {
            Action::Zoom => {
                if !self.terminal_sends.zoomed.remove(request) {
                    self.terminal_sends.zoomed.insert(request.to_owned());
                }
                return Effect::None;
            }
            Action::Allow => true,
            Action::Decline => false,
        };
        let sends = &self.terminal_sends;
        let Some(send) = sends.sends.iter().find(|send| send.request == request) else {
            return Effect::None;
        };
        if sends.answering.is_some() || !send.waiting(crate::status::now_ms()) {
            return Effect::None;
        }
        // A card offers Allow and Decline only while the whole line shows on it.
        let target = super::member_links::Target::TerminalSend {
            request: request.to_owned(),
            action,
        };
        if !self.link_painted(&target) {
            return self.say("Show the whole line with z before you answer.");
        }
        self.terminal_sends.answering = Some(request.to_owned());
        self.terminal_sends.refusals.remove(request);
        Effect::Act(Request::TerminalSendAnswer {
            request: request.to_owned(),
            allow,
        })
    }

    pub(super) fn finished_terminal_send(
        &mut self,
        request: &str,
        result: Result<Value, SquadError>,
    ) {
        let sends = &mut self.terminal_sends;
        sends.answering = None;
        sends.stale = true;
        match result {
            Ok(settled) => {
                if let Some(send) = sends.sends.iter_mut().find(|send| send.request == request) {
                    send.refresh(&settled);
                }
            }
            Err(error) => {
                sends.refusals.insert(request.to_owned(), error.message);
            }
        }
    }
}

/// The line exactly as it would be typed, with every control character visible as text.
pub(super) fn visible(line: &str) -> String {
    let mut out = String::with_capacity(line.len());
    let body = line.trim_matches(' ');
    let lead = line.len() - line.trim_start_matches(' ').len();
    let trail = if body.is_empty() {
        0
    } else {
        line.len() - line.trim_end_matches(' ').len()
    };
    out.push_str(&"␠".repeat(lead));
    for c in body.chars() {
        match c {
            '\r' | '\n' => out.push('⏎'),
            '\t' => out.push('⇥'),
            c if c.is_control() && u32::from(c) < 0x80 => {
                out.push_str(&format!("\\x{:02x}", u32::from(c)));
            }
            c if c.is_control() => out.push_str(&c.escape_unicode().to_string()),
            c => out.push(c),
        }
    }
    out.push_str(&"␠".repeat(trail));
    out
}

/// `text` cut into rows of at most `width` cells, by character: no character is dropped or
/// moved at a row break, so a wrapped line reads back exactly as it is typed.
pub(super) fn hard_wrap(text: &str, width: usize) -> Vec<String> {
    use unicode_width::UnicodeWidthChar;
    let mut rows = vec![String::new()];
    let mut used = 0;
    for c in text.chars() {
        let cells = c.width().unwrap_or(0);
        if used + cells > width.max(1) && used > 0 {
            rows.push(String::new());
            used = 0;
        }
        rows.last_mut().expect("a row").push(c);
        used += cells;
    }
    rows
}

#[cfg(test)]
mod tests {
    use super::*;

    fn history(request: &str, agent: &str, state: &str) -> Value {
        json!({
            "requestId": request, "preparedAtMs": 10, "sender": {"identityId": agent},
            "terminalSend": {"terminalId": "t", "memberId": "m", "line": "ls",
                "state": state, "expiresAtMs": 600_010, "settledAtMs": null},
        })
    }

    #[test]
    fn a_history_item_without_a_terminal_send_is_not_one() {
        assert!(Send::from_history(&json!({"requestId": "r", "preparedAtMs": 1})).is_none());
        let send = Send::from_history(&history("r", "a", "denied")).unwrap();
        assert_eq!((send.state, send.line.as_str()), (State::Denied, "ls"));
    }

    #[test]
    fn a_thread_rereads_for_a_new_request_or_a_waiting_line_only() {
        let mut sends = Sends::default();
        assert!(sends.due("a", &[], 0), "first open");
        let pending = Send::from_history(&history("r", "a", "pending")).unwrap();
        sends.publish("a", vec![pending], 0);
        assert!(!sends.due("a", &["r"], 1_000));
        assert!(sends.due("a", &["r"], WAITING_REREAD_MS));
        assert!(!sends.due("a", &["r", "new"], 1_000), "once per interval");
        assert!(sends.due("a", &["r", "new"], WAITING_REREAD_MS));
        sends.failed("a", WAITING_REREAD_MS);
        assert!(!sends.due("a", &["r", "new"], WAITING_REREAD_MS + 1));
        assert_eq!(sends.sends.len(), 1, "a failed read keeps what was shown");
        assert!(sends.due("b", &[], 1_000), "another agent");
        let denied = Send::from_history(&history("r", "a", "denied")).unwrap();
        sends.publish("a", vec![denied], 0);
        assert!(!sends.due("a", &[], 60_000), "settled lines are not reread");
        sends.answering = Some("r".into());
        sends.stale = true;
        assert!(
            !sends.due("a", &[], 0),
            "never while an answer is in flight"
        );
    }

    #[test]
    fn control_characters_show_as_text() {
        assert_eq!(visible("a\tb\u{1b}[2J\r\u{85}"), "a⇥b\\x1b[2J⏎\\u{85}");
        assert_eq!(visible("  ls -a "), "␠␠ls -a␠");
        assert_eq!(hard_wrap("printf '%s' abc", 8), ["printf '", "%s' abc"]);
        assert_eq!(hard_wrap("ab界c", 3), ["ab", "界c"]);
    }
}
