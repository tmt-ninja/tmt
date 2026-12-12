//! Kept replies in one-to-one Talk: Core API projection, selection by key, and clipped hits.
use crate::core::{Core, SquadError};

pub(in crate::board) mod keep_picker;
use ratatui::layout::Rect;
use serde_json::{Value, json};
use std::cell::RefCell;

pub(in crate::board) const DEFAULT_LIST_LIMIT: usize = 32;

fn unpin_excerpt(raw: &str) -> String {
    let clean: String = raw.split_whitespace().collect::<Vec<_>>().join(" ");
    let mut chars = clean.chars();
    let head: String = chars.by_ref().take(24).collect();
    if chars.next().is_some() {
        format!("{}…", head.trim_end())
    } else {
        head
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(crate) enum Source {
    Request,
    Passthrough,
    Terminal,
}

impl Source {
    pub(in crate::board) fn parse(raw: Option<&str>) -> Self {
        match raw {
            Some("passthrough") => Self::Passthrough,
            Some("terminal") => Self::Terminal,
            _ => Self::Request,
        }
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(in crate::board) enum KeepReplyMark {
    Pending,
    Kept,
    NotKept,
    Removed,
}

impl KeepReplyMark {
    pub(in crate::board) fn from_wire(value: &Value) -> Option<Self> {
        match value.as_str()? {
            "pending" => Some(Self::Pending),
            "kept" => Some(Self::Kept),
            "notKept" => Some(Self::NotKept),
            "removed" => Some(Self::Removed),
            _ => None,
        }
    }
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub(crate) struct KeptReplySummary {
    pub key: String,
    pub member_id: String,
    pub source: Source,
    pub at_ms: u64,
    pub excerpt: String,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub(crate) struct KeptReplyDetail {
    pub key: String,
    pub member_id: String,
    pub source: Source,
    pub at_ms: u64,
    pub text: String,
    pub truncated: bool,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub(in crate::board) struct RowHit {
    pub area: Rect,
    pub toggle: Rect,
    pub unpin: Option<Rect>,
    pub member_id: String,
    pub key: String,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum RowAction {
    Jump,
    Toggle,
    Unpin,
}

#[derive(Debug)]
pub(super) struct Jump {
    pub identity: super::conversation::ConversationKey,
    pub item: KeptReplySummary,
    pub cursor: Option<super::recent_responses::Cursor>,
    pub pages: u8,
}

#[derive(Clone, Debug)]
pub(in crate::board) struct ExpandedProjection {
    pub key: String,
    pub member_id: String,
    pub at_ms: u64,
    pub truncated: bool,
    pub width: u16,
    pub look: crate::look::Look,
    pub member_name: String,
    pub lines: Vec<ratatui::text::Line<'static>>,
    pub links: Vec<Vec<super::member_links::Link>>,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub(in crate::board) struct UnpinPress {
    pub member_id: String,
    pub key: String,
    pub start: ratatui::layout::Position,
    pub dragged: bool,
}

#[derive(Default, Debug)]
pub(in crate::board) struct KeptRepliesState {
    pub member_id: Option<String>,
    pub items: Vec<KeptReplySummary>,
    pub supported: Option<bool>,
    pub focused: bool,
    pub unpin_focused: bool,
    pub selected_key: Option<String>,
    pub expanded_key: Option<String>,
    pub reader: Option<KeptReplyDetail>,
    pub(super) jump: Option<Jump>,
    pub(super) collapsed: bool,
    pub(super) collapsed_hit: std::cell::Cell<Option<Rect>>,
    pub pending_keep_requests: std::collections::HashSet<String>,
    pub notified_unkept: std::collections::HashSet<String>,
    pub pressed_unpin: Option<UnpinPress>,
    pub expanded_projection: RefCell<Option<ExpandedProjection>>,
    pub hits: RefCell<Vec<RowHit>>,
    /// Whether Core can keep an existing reply (`keptReplies.add`).
    pub add_supported: Option<bool>,
    /// The reply under the pointer, keyed as Core keeps it.
    pub hover: Option<String>,
    /// Painted replies that can be kept, with their keep button when it fits.
    pub keep_hits: RefCell<Vec<KeepHit>>,
    pub picker: Option<keep_picker::Picker>,
}

/// A painted reply the pointer can keep: its rows, and the `⚑ keep` button on its header.
#[derive(Clone, Debug, PartialEq, Eq)]
pub(in crate::board) struct KeepHit {
    pub rows: Rect,
    pub button: Option<Rect>,
    pub key: String,
}

impl KeptRepliesState {
    pub(in crate::board) fn invalidate_hits(&self) {
        self.hits.borrow_mut().clear();
        self.collapsed_hit.set(None);
    }

    pub(in crate::board) fn clear_for_switch(&mut self, member_id: Option<String>) {
        if self.member_id != member_id {
            self.member_id = member_id;
            self.items.clear();
            self.focused = false;
            self.unpin_focused = false;
            self.selected_key = None;
            self.expanded_key = None;
            self.reader = None;
            self.jump = None;
            self.collapsed = false;
            self.pressed_unpin = None;
            *self.expanded_projection.borrow_mut() = None;
            self.hover = None;
            self.picker = None;
            self.keep_hits.borrow_mut().clear();
            self.invalidate_hits();
        }
    }

    /// Merge the item Core just kept, newest first like `keptReplies.list`.
    pub(in crate::board) fn add_confirmed(&mut self, item: KeptReplySummary) -> bool {
        if self.member_id.as_deref() != Some(item.member_id.as_str()) {
            return false;
        }
        self.items.retain(|kept| kept.key != item.key);
        let at = self
            .items
            .iter()
            .position(|kept| kept.at_ms < item.at_ms)
            .unwrap_or(self.items.len());
        self.items.insert(at, item);
        self.hover = None;
        self.reconcile_selection();
        true
    }

    pub(in crate::board) fn publish(&mut self, member_id: &str, items: Vec<KeptReplySummary>) {
        if self.member_id.as_deref() != Some(member_id) {
            return;
        }
        self.items = items;
        if self
            .jump
            .as_ref()
            .is_some_and(|jump| !self.items.iter().any(|item| item.key == jump.item.key))
        {
            self.jump = None;
        }
        if let Some(expanded) = self.expanded_key.as_deref()
            && !self.items.iter().any(|item| item.key == expanded)
        {
            self.expanded_key = None;
            self.reader = None;
            *self.expanded_projection.borrow_mut() = None;
        }
        self.reconcile_selection();
    }

    pub(in crate::board) fn reconcile_selection(&mut self) {
        if self.items.is_empty() {
            self.focused = false;
            self.unpin_focused = false;
            self.collapsed = false;
            self.jump = None;
            self.selected_key = None;
            self.expanded_key = None;
            self.reader = None;
            return;
        }
        if let Some(key) = self.selected_key.as_deref()
            && self.items.iter().any(|item| item.key == key)
        {
            return;
        }
        self.unpin_focused = false;
        self.selected_key = self
            .focused
            .then(|| self.items.first().map(|item| item.key.clone()))
            .flatten();
    }

    pub(in crate::board) fn focus(&mut self) -> bool {
        if self.items.is_empty() {
            self.focused = false;
            self.unpin_focused = false;
            self.selected_key = None;
            return false;
        }
        self.focused = true;
        self.unpin_focused = false;
        self.reconcile_selection();
        if self.selected_key.is_none() {
            self.selected_key = self.items.first().map(|item| item.key.clone());
        }
        true
    }

    pub(in crate::board) fn unfocus(&mut self) {
        self.focused = false;
        self.unpin_focused = false;
    }

    fn show(&mut self) -> bool {
        if !self.focus() {
            return false;
        }
        self.collapsed = false;
        self.collapsed_hit.set(None);
        true
    }

    pub(in crate::board) fn move_selection(&mut self, delta: isize) -> bool {
        if self.items.is_empty() {
            self.selected_key = None;
            return false;
        }
        let current = self
            .selected_key
            .as_deref()
            .and_then(|key| self.items.iter().position(|item| item.key == key))
            .unwrap_or(0);
        let max_idx = self.items.len() - 1;
        let next = (current as isize + delta).clamp(0, max_idx as isize) as usize;
        let next_key = self.items[next].key.clone();
        let changed = self.selected_key.as_deref() != Some(next_key.as_str());
        self.selected_key = Some(next_key);
        changed
    }

    pub(in crate::board) fn selected_item(&self) -> Option<&KeptReplySummary> {
        let key = self.selected_key.as_deref()?;
        self.items.iter().find(|item| item.key == key)
    }

    pub(in crate::board) fn remove_confirmed(&mut self, member_id: &str, key: &str) -> bool {
        if self.member_id.as_deref() != Some(member_id) {
            return false;
        }
        let Some(pos) = self.items.iter().position(|item| item.key == key) else {
            return false;
        };
        let next_key = self
            .items
            .get(pos + 1)
            .or_else(|| pos.checked_sub(1).and_then(|prev| self.items.get(prev)))
            .map(|item| item.key.clone());
        self.items.remove(pos);
        self.unpin_focused = false;
        if self.selected_key.as_deref() == Some(key) {
            self.selected_key = next_key;
        }
        if self.expanded_key.as_deref() == Some(key) {
            self.expanded_key = None;
        }
        if self.reader.as_ref().is_some_and(|detail| detail.key == key) {
            self.reader = None;
        }
        self.reconcile_selection();
        true
    }

    fn hit_at(&self, member_id: &str, column: u16, row: u16) -> Option<(String, RowAction)> {
        self.hits
            .borrow()
            .iter()
            .find(|hit| {
                hit.member_id == member_id
                    && column >= hit.area.x
                    && column < hit.area.right()
                    && row >= hit.area.y
                    && row < hit.area.bottom()
            })
            .map(|hit| {
                let point = (column, row).into();
                let action = if hit.unpin.is_some_and(|rect| rect.contains(point)) {
                    RowAction::Unpin
                } else if hit.toggle.contains(point) {
                    RowAction::Toggle
                } else {
                    RowAction::Jump
                };
                (hit.key.clone(), action)
            })
    }
}

pub(in crate::board) fn capability_supported(operations: &[Value]) -> bool {
    let has = |name: &str| operations.iter().any(|op| op.as_str() == Some(name));
    has("keptReplies.list") && has("keptReplies.show") && has("keptReplies.remove")
}

/// Core can keep a reply that already arrived, not only the next one.
pub(in crate::board) fn add_supported(operations: &[Value]) -> bool {
    capability_supported(operations)
        && operations
            .iter()
            .any(|op| op.as_str() == Some("keptReplies.add"))
}

pub(in crate::board) fn add(core: &Core, key: &str) -> Result<KeptReplySummary, SquadError> {
    let document = core.api("keptReplies.add", json!({ "key": key }))?;
    parse_list_items(&json!({ "items": [document] }))
        .pop()
        .ok_or_else(|| SquadError::new("KEPT_REPLY_INVALID", "Core did not return the kept reply."))
}

/// What a refused keep tells the person, by Core's error code.
fn keep_refusal(error: &SquadError, agent: &str) -> String {
    match error.code.as_str() {
        "KEPT_REPLY_NOT_FOUND" => "Can't keep it: that message has expired.".into(),
        "KEPT_REPLY_NOT_YOURS" => {
            "Can't keep it: that reply answered someone else's message.".into()
        }
        "KEPT_REPLY_NO_ANSWER" => {
            format!("Nothing to keep yet: {agent} hasn't answered that message.")
        }
        "KEEP_REPLY_LIMIT" => "Kept replies is full (64). Unpin one to keep another.".into(),
        "API_INPUT_INVALID" => "This Core can't keep earlier messages. Upgrade tmt.".into(),
        _ => error.message.clone(),
    }
}

pub(in crate::board) fn parse_list_items(document: &Value) -> Vec<KeptReplySummary> {
    document["items"]
        .as_array()
        .into_iter()
        .flatten()
        .filter_map(|row| {
            let key = row["key"].as_str()?.to_owned();
            let member_id = row["memberId"].as_str()?.to_owned();
            let at_ms = row["atMs"].as_u64().unwrap_or(0);
            let excerpt = row["excerpt"].as_str().unwrap_or_default().to_owned();
            Some(KeptReplySummary {
                key,
                member_id,
                source: Source::parse(row["source"].as_str()),
                at_ms,
                excerpt,
            })
        })
        .collect()
}

pub(in crate::board) fn parse_detail(document: &Value) -> Result<KeptReplyDetail, String> {
    let key = document["key"]
        .as_str()
        .ok_or_else(|| "Kept reply response missing key.".to_owned())?
        .to_owned();
    let member_id = document["memberId"].as_str().unwrap_or_default().to_owned();
    let at_ms = document["atMs"].as_u64().unwrap_or(0);
    let text = document["text"]
        .as_str()
        .ok_or_else(|| "Kept reply response missing text.".to_owned())?
        .to_owned();
    let truncated = document["truncated"].as_bool().unwrap_or(false);
    Ok(KeptReplyDetail {
        key,
        member_id,
        source: Source::parse(document["source"].as_str()),
        at_ms,
        text,
        truncated,
    })
}

pub(in crate::board) fn list(
    core: &Core,
    member_id: &str,
    limit: usize,
) -> Result<Vec<KeptReplySummary>, String> {
    let document = core
        .api(
            "keptReplies.list",
            json!({
                "memberId": member_id,
                "limit": limit.clamp(1, 64),
            }),
        )
        .map_err(|error| error.to_string())?;
    Ok(parse_list_items(&document))
}

pub(in crate::board) fn show(core: &Core, key: &str) -> Result<KeptReplyDetail, String> {
    let document = core
        .api("keptReplies.show", json!({ "key": key }))
        .map_err(|error| error.to_string())?;
    parse_detail(&document)
}

pub(in crate::board) fn remove(core: &Core, key: &str) -> Result<String, String> {
    let document = core
        .api("keptReplies.remove", json!({ "key": key }))
        .map_err(|error| error.to_string())?;
    if document["removed"].as_bool() == Some(true) {
        Ok(key.to_owned())
    } else {
        Err("Core did not confirm removing the kept reply.".to_owned())
    }
}

impl super::app::App {
    fn jump_to_kept(&mut self, item: KeptReplySummary) -> super::app::Effect {
        let Some(identity) = self.conversation.borrow().active.clone() else {
            return super::app::Effect::None;
        };
        self.kept_replies.jump = Some(Jump {
            identity,
            item,
            cursor: None,
            pages: 0,
        });
        self.advance_kept_jump().unwrap_or(super::app::Effect::None)
    }

    fn toggle_kept_inline(&mut self, member_id: String, key: String) -> super::app::Effect {
        self.kept_replies.jump = None;
        if self.kept_replies.expanded_key.as_deref() == Some(key.as_str()) {
            self.kept_replies.expanded_key = None;
            self.kept_replies.reader = None;
            *self.kept_replies.expanded_projection.borrow_mut() = None;
            super::app::Effect::None
        } else {
            super::app::Effect::Act(super::app::Request::KeptShow { member_id, key })
        }
    }

    pub(in crate::board) fn keep_reply_capable(&self) -> bool {
        self.kept_replies.supported.unwrap_or(false)
    }

    /// Hover keep, `K` and their hints exist only when Core can keep an existing reply.
    pub(in crate::board) fn keep_message_capable(&self) -> bool {
        self.keep_reply_capable() && self.kept_replies.add_supported == Some(true)
    }

    /// Keys of `member`'s kept replies, sorted; empty for another agent.
    pub(in crate::board) fn kept_reply_keys(&self, member: &str) -> Vec<String> {
        if self.kept_replies.member_id.as_deref() != Some(member) {
            return Vec::new();
        }
        let mut keys: Vec<String> = self
            .kept_replies
            .items
            .iter()
            .map(|item| item.key.clone())
            .collect();
        keys.sort();
        keys
    }

    fn conversation_agent_name(&self) -> String {
        self.conversation_target()
            .and_then(|target| {
                self.target_row(&target)?["name"]
                    .as_str()
                    .map(str::to_owned)
            })
            .unwrap_or_else(|| "the agent".into())
    }

    /// A press on the hovered reply's `⚑ keep` button keeps that reply.
    pub(in crate::board) fn keep_click(
        &mut self,
        event: ratatui::crossterm::event::MouseEvent,
    ) -> Option<super::app::Effect> {
        use ratatui::crossterm::event::{MouseButton, MouseEventKind};
        if event.kind != MouseEventKind::Down(MouseButton::Left) || !self.keep_message_capable() {
            return None;
        }
        let point = ratatui::layout::Position::new(event.column, event.row);
        let member_id = self.conversation_member_id()?;
        let key = self
            .kept_replies
            .keep_hits
            .borrow()
            .iter()
            .find(|hit| {
                hit.button.is_some_and(|button| button.contains(point))
                    && self.kept_replies.hover.as_deref() == Some(hit.key.as_str())
            })
            .map(|hit| hit.key.clone())?;
        Some(super::app::Effect::Act(super::app::Request::KeptAdd {
            member_id,
            key,
        }))
    }

    /// The reply under a pointer move becomes the hovered one; nothing else changes.
    pub(in crate::board) fn keep_hover(&mut self, event: ratatui::crossterm::event::MouseEvent) {
        let point = ratatui::layout::Position::new(event.column, event.row);
        let hover = self
            .keep_message_capable()
            .then(|| {
                self.kept_replies
                    .keep_hits
                    .borrow()
                    .iter()
                    .find(|hit| hit.rows.contains(point))
                    .map(|hit| hit.key.clone())
            })
            .flatten();
        self.kept_replies.hover = hover;
    }

    pub(in crate::board) fn finished_kept_add(
        &mut self,
        member_id: &str,
        result: Result<KeptReplySummary, SquadError>,
    ) {
        self.kept_replies.picker = None;
        let agent = self.conversation_agent_name();
        match result {
            Ok(item) => {
                let at_ms = item.at_ms;
                if item.member_id == member_id && self.kept_replies.add_confirmed(item) {
                    let time = i64::try_from(at_ms).ok().and_then(|at| {
                        super::local_time::time_in(
                            at,
                            i64::try_from(crate::status::now_ms()).unwrap_or(i64::MAX),
                            self.local_zone.as_ref().unwrap_or(&jiff::tz::TimeZone::UTC),
                        )
                    });
                    let notice = match time {
                        Some(time) => format!(
                            "✓ Kept {agent}'s {time} reply. It stays in Kept replies until you unpin it."
                        ),
                        None => format!(
                            "✓ Kept {agent}'s reply. It stays in Kept replies until you unpin it."
                        ),
                    };
                    self.set_notice(Some(notice), false);
                }
            }
            Err(error) => {
                if error.code == "API_INPUT_INVALID" {
                    self.kept_replies.add_supported = Some(false);
                    self.kept_replies.hover = None;
                }
                self.set_notice(Some(keep_refusal(&error, &agent)), true);
            }
        }
    }

    pub(in crate::board) fn conversation_member_id(&self) -> Option<String> {
        let target = self.conversation_target()?;
        self.target_row(&target)?["id"].as_str().map(str::to_owned)
    }

    pub(in crate::board) fn composer_keep_reply_key(&self) -> Option<String> {
        let action = crate::action::Verb::Ui(crate::action::OpsUiAction::KeepReply);
        self.bindings()
            .into_iter()
            .find(|(_, bound)| bound.verb == action)
            .map(|(key, _)| {
                if let Some(ch) = key
                    .strip_prefix("ctrl-")
                    .filter(|rest| rest.chars().count() == 1)
                {
                    format!("^{}", ch.to_uppercase())
                } else {
                    super::view::footer::key_label(&key).to_owned()
                }
            })
    }

    pub(in crate::board) fn owns_keep_reply_key(&self) -> bool {
        !self.modal_open()
            && self.workspace_input_owner() == super::shell::OpsInputOwner::Composer
            && self
                .composer_projection()
                .is_some_and(|projection| projection.focused)
            && self.input.as_ref().is_some_and(|input| {
                matches!(input.compose, super::app::Compose::Talk { .. })
                    && super::composer::shell_prefix(input.text.as_str()).is_none()
            })
    }

    pub(in crate::board) fn toggle_keep_reply(&mut self) -> super::app::Effect {
        if !self.owns_keep_reply_key() {
            return self
                .say("Keep reply is only available while composing a one-to-one Talk message.");
        }
        if !self.keep_reply_capable() {
            return self.say("Kept replies require a newer Core (keptReplies API unavailable).");
        }
        if let Some(input) = self.input.as_mut() {
            input.keep_reply = !input.keep_reply;
        }
        self.remember_draft();
        super::app::Effect::None
    }

    pub(in crate::board) fn kept_replies_key(
        &mut self,
        key: ratatui::crossterm::event::KeyEvent,
    ) -> Option<super::app::Effect> {
        use ratatui::crossterm::event::{KeyCode, KeyModifiers};
        if self.modal_open() || self.input.is_some() || self.menu.is_some() || self.is_searching() {
            return None;
        }
        if self.focused_pane() != Some(crate::config::Pane::Replies) {
            return None;
        }
        let member_id = self.conversation_member_id()?;
        if self.kept_replies.member_id.as_deref() != Some(member_id.as_str())
            || self.kept_replies.items.is_empty()
        {
            return None;
        }
        if !self.kept_replies.focused {
            let show = match key.code {
                KeyCode::Up => self.scrolls.offset(crate::config::Pane::Replies) == 0,
                KeyCode::Enter => self.kept_replies.collapsed_hit.get().is_some(),
                _ => false,
            };
            if show && key.modifiers.is_empty() && self.kept_replies.show() {
                return Some(super::app::Effect::None);
            }
            return None;
        }
        match (key.code, key.modifiers) {
            (KeyCode::Up, KeyModifiers::NONE) => {
                self.kept_replies.move_selection(-1);
                self.kept_replies.jump = None;
                self.kept_replies.unpin_focused = false;
                Some(super::app::Effect::None)
            }
            (KeyCode::Down, KeyModifiers::NONE) => {
                self.kept_replies.move_selection(1);
                self.kept_replies.jump = None;
                self.kept_replies.unpin_focused = false;
                Some(super::app::Effect::None)
            }
            (KeyCode::Right, KeyModifiers::NONE) => {
                if self.kept_replies.selected_item().is_some() {
                    self.kept_replies.unpin_focused = true;
                }
                Some(super::app::Effect::None)
            }
            (KeyCode::Left, KeyModifiers::NONE) => {
                self.kept_replies.unpin_focused = false;
                Some(super::app::Effect::None)
            }
            (KeyCode::Esc, KeyModifiers::NONE) => {
                self.kept_replies.unfocus();
                self.kept_replies.jump = None;
                Some(super::app::Effect::None)
            }
            (code @ (KeyCode::Enter | KeyCode::Char('x')), KeyModifiers::NONE) => {
                let item = self.kept_replies.selected_item()?;
                if code == KeyCode::Char('x') || self.kept_replies.unpin_focused {
                    return Some(super::app::Effect::Act(super::app::Request::KeptRemove {
                        member_id,
                        key: item.key.clone(),
                    }));
                }
                Some(self.jump_to_kept(item.clone()))
            }
            (KeyCode::Char(' '), KeyModifiers::NONE) if !self.kept_replies.unpin_focused => {
                let key = self.kept_replies.selected_item()?.key.clone();
                Some(self.toggle_kept_inline(member_id, key))
            }
            // Swallow other single-letter keys while the kept strip has focus
            // so board-level member actions cannot fire.
            (KeyCode::Char(_), KeyModifiers::NONE | KeyModifiers::SHIFT) => {
                Some(super::app::Effect::None)
            }
            _ => None,
        }
    }

    pub(in crate::board) fn kept_replies_mouse(
        &mut self,
        event: ratatui::crossterm::event::MouseEvent,
    ) -> Option<super::app::Effect> {
        use ratatui::crossterm::event::{MouseButton, MouseEventKind};
        let point = ratatui::layout::Position::new(event.column, event.row);
        match event.kind {
            MouseEventKind::Down(MouseButton::Left) => {
                self.kept_replies.pressed_unpin = None;
                let member_id = self.conversation_member_id()?;
                let in_pane = self
                    .conversation
                    .borrow()
                    .pane
                    .is_some_and(|pane| pane.contains(point));
                if !in_pane {
                    return None;
                }
                if self.kept_replies.member_id.as_deref() == Some(member_id.as_str())
                    && self
                        .kept_replies
                        .collapsed_hit
                        .get()
                        .is_some_and(|rect| rect.contains(point))
                    && self.kept_replies.show()
                {
                    self.focus_at(event.column, event.row);
                    return Some(super::app::Effect::None);
                }
                let (key, action) =
                    self.kept_replies
                        .hit_at(&member_id, event.column, event.row)?;
                self.kept_replies.focused = true;
                self.kept_replies.selected_key = Some(key.clone());
                self.kept_replies.unpin_focused = action == RowAction::Unpin;
                if action == RowAction::Unpin {
                    self.kept_replies.pressed_unpin = Some(UnpinPress {
                        member_id,
                        key,
                        start: point,
                        dragged: false,
                    });
                    return Some(super::app::Effect::None);
                }
                if action == RowAction::Toggle {
                    return Some(self.toggle_kept_inline(member_id, key));
                }
                let item = self.kept_replies.selected_item()?.clone();
                Some(self.jump_to_kept(item))
            }
            MouseEventKind::Drag(MouseButton::Left) | MouseEventKind::Moved => {
                if let Some(press) = &mut self.kept_replies.pressed_unpin {
                    press.dragged |= point != press.start
                        || event.kind == MouseEventKind::Drag(MouseButton::Left);
                }
                None
            }
            MouseEventKind::Up(MouseButton::Left) => {
                let press = self.kept_replies.pressed_unpin.take()?;
                if press.dragged || point != press.start {
                    return None;
                }
                let member_id = self.conversation_member_id()?;
                if member_id != press.member_id {
                    return None;
                }
                let in_pane = self
                    .conversation
                    .borrow()
                    .pane
                    .is_some_and(|pane| pane.contains(point));
                if !in_pane {
                    return None;
                }
                let (key, action) =
                    self.kept_replies
                        .hit_at(&member_id, event.column, event.row)?;
                if action != RowAction::Unpin || key != press.key {
                    return None;
                }
                Some(super::app::Effect::Act(super::app::Request::KeptRemove {
                    member_id,
                    key,
                }))
            }
            _ => None,
        }
    }

    pub(in crate::board) fn kept_expanded_projection(
        &self,
        detail: &KeptReplyDetail,
        member_name: &str,
        width: u16,
        look: crate::look::Look,
        now: u64,
    ) -> ExpandedProjection {
        use ratatui::text::{Line, Span};
        use tmt_cli_style::Role;
        const INDENT: usize = 5;
        if let Some(cached) = self.kept_replies.expanded_projection.borrow().as_ref()
            && cached.key == detail.key
            && cached.member_id == detail.member_id
            && cached.at_ms == detail.at_ms
            && cached.truncated == detail.truncated
            && cached.width == width
            && cached.look == look
            && cached.member_name == member_name
        {
            return cached.clone();
        }
        let body_width = width.saturating_sub(INDENT as u16).max(1);
        let age = crate::requests::age(now, detail.at_ms);
        let mut lines = vec![Line::styled(
            super::view::fit(
                &format!("     {} · {age}", super::notes::sanitize(member_name)),
                usize::from(width),
            ),
            look.role(Role::Muted),
        )];
        let mut line_links = vec![Vec::new()];
        let body = if detail.truncated {
            format!("{}\n\n[Truncated by Core retention]", detail.text)
        } else {
            detail.text.clone()
        };
        let mapped = super::markdown::render_conversation(
            &body,
            body_width.into(),
            look,
            Some(&self.references),
            None,
        );
        let mut fences = mapped.fences.into_iter().peekable();
        for (index, line) in mapped.lines.into_iter().enumerate() {
            if let Some((_, fence)) = fences.next_if(|(line_idx, _)| *line_idx == index)
                && let Some((mut strip_spans, links)) =
                    super::conversation::timeline::build_fence_strip(
                        fence,
                        usize::from(body_width),
                        INDENT,
                        look,
                        false,
                    )
            {
                strip_spans.insert(0, Span::raw(" ".repeat(INDENT)));
                lines.push(Line::from(strip_spans));
                line_links.push(links);
            }
            let mut spans = vec![Span::raw(" ".repeat(INDENT))];
            spans.extend(line.spans);
            lines.push(Line::from(spans));
            line_links.push(Vec::new());
        }
        let projection = ExpandedProjection {
            key: detail.key.clone(),
            member_id: detail.member_id.clone(),
            at_ms: detail.at_ms,
            truncated: detail.truncated,
            width,
            look,
            member_name: member_name.to_owned(),
            lines,
            links: line_links,
        };
        *self.kept_replies.expanded_projection.borrow_mut() = Some(projection.clone());
        projection
    }

    pub(in crate::board) fn finished_kept_show(
        &mut self,
        member_id: &str,
        result: Result<KeptReplyDetail, String>,
    ) {
        if self.conversation_member_id().as_deref() != Some(member_id)
            || self.kept_replies.collapsed
        {
            return;
        }
        match result {
            Ok(detail) => {
                if self.kept_replies.selected_key.as_deref() != Some(detail.key.as_str()) {
                    return;
                }
                self.kept_replies.expanded_key = Some(detail.key.clone());
                self.kept_replies.reader = Some(detail);
                *self.kept_replies.expanded_projection.borrow_mut() = None;
            }
            Err(error) => {
                self.set_notice(Some(error), true);
            }
        }
    }

    pub(in crate::board) fn finished_kept_remove(
        &mut self,
        member_id: &str,
        key: &str,
        result: Result<String, String>,
    ) {
        match result {
            Ok(_) => {
                let excerpt = self
                    .kept_replies
                    .items
                    .iter()
                    .find(|item| item.key == key)
                    .map(|item| item.excerpt.clone());
                if self.kept_replies.remove_confirmed(member_id, key) {
                    let notice = excerpt.map_or_else(
                        || "Unpinned kept reply.".into(),
                        |text| format!("Unpinned \"{}\".", unpin_excerpt(&text)),
                    );
                    self.set_notice(Some(notice), false);
                }
            }
            Err(error) => {
                self.set_notice(Some(error), true);
            }
        }
    }
}

#[cfg(test)]
pub(in crate::board) mod tests {
    use super::*;

    pub(in crate::board) const HOME_SCENES: &[&str] = &[
        "kept-reply-draft",
        "kept-reply-list",
        "kept-reply-expanded",
        "kept-reply-jumped",
        "kept-reply-unpin",
        "kept-reply-not-kept",
        "kept-reply-yield",
    ];

    pub(in crate::board) fn home_scene(
        scene: &str,
        look: crate::look::Look,
        now_ms: u64,
    ) -> crate::board::app::App {
        let mut app = crate::board::app::workspace::tests::board();
        let view = app.view.as_mut().unwrap();
        view.look = look;
        if let Some(home) = view.home.as_mut() {
            for squad in &home.workspace.roster.squads {
                home.workspace
                    .squad_looks
                    .insert(squad.room_id.clone(), look);
            }
        }
        app.kept_replies.supported = Some(true);
        let member_id = app.conversation_member_id().unwrap();
        match scene {
            "kept-reply-draft" => {
                use ratatui::crossterm::event::{KeyCode, KeyEvent, KeyModifiers};
                app.focus_composer();
                if let Some(input) = app.input.as_mut() {
                    input.text = "Can you confirm the cap?".into();
                    input.keep_reply = true;
                }
                let _ = app.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE));
                app.finish_draft(true);
                if let Some(input) = app.input.as_mut() {
                    input.text = "Check the protocol decision.".into();
                    input.keep_reply = true;
                }
            }
            "kept-reply-list" | "kept-reply-expanded" | "kept-reply-unpin" | "kept-reply-yield" => {
                use ratatui::crossterm::event::{KeyCode, KeyEvent, KeyModifiers};
                app.loading_since = None;
                app.selected_request = crate::board::refresh::SelectedRequest::Unmanaged;
                app.focus_composer();
                for (index, msg) in [
                    "Can you confirm the 64-entry cap?",
                    "Also check the 100-column layout.",
                ]
                .into_iter()
                .enumerate()
                {
                    if let Some(input) = app.input.as_mut() {
                        input.text = msg.into();
                    }
                    let crate::board::app::Effect::Act(_) =
                        app.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE))
                    else {
                        panic!("expected send for the kept-replies scene");
                    };
                    app.finish_draft(true);
                    if index == 0 {
                        app.conversation
                            .borrow_mut()
                            .set_outgoing_request("req-kept-scene-first");
                    }
                }
                let _ = app.key(KeyEvent::new(KeyCode::Esc, KeyModifiers::NONE));
                app.kept_replies.clear_for_switch(Some(member_id.clone()));
                app.kept_replies.publish(
                    &member_id,
                    vec![
                        KeptReplySummary {
                            key: "k2".into(),
                            member_id: member_id.clone(),
                            source: Source::Request,
                            at_ms: now_ms.saturating_sub(120_000),
                            excerpt: "Protocol decision: use 64-entry cap per person.".into(),
                        },
                        KeptReplySummary {
                            key: "k1".into(),
                            member_id: member_id.clone(),
                            source: Source::Passthrough,
                            at_ms: now_ms.saturating_sub(360_000),
                            excerpt: "Tests pass on +1.97.0 with zero warnings.".into(),
                        },
                    ],
                );
                app.focus = 1;
                app.kept_replies.focus();
                if scene == "kept-reply-expanded" {
                    app.kept_replies.expanded_key = Some("k2".into());
                    app.kept_replies.reader = Some(KeptReplyDetail {
                        key: "k2".into(),
                        member_id: member_id.clone(),
                        source: Source::Request,
                        at_ms: now_ms.saturating_sub(120_000),
                        text: "Use the 64-entry cap per person.\n\n```sh\ntmt x list --json\n```"
                            .into(),
                        truncated: false,
                    });
                } else if scene == "kept-reply-unpin" {
                    app.kept_replies.unpin_focused = true;
                }
            }
            "kept-reply-jumped" => {
                use ratatui::crossterm::event::{KeyCode, KeyEvent, KeyModifiers};
                let request = "req_77777777-7777-4777-8777-777777777777";
                app.loading_since = None;
                app.selected_request = crate::board::refresh::SelectedRequest::Unmanaged;
                app.focus = 1;
                let mut terminal =
                    ratatui::Terminal::new(ratatui::backend::TestBackend::new(160, 36)).unwrap();
                terminal
                    .draw(|frame| crate::board::view::render(frame, &app))
                    .unwrap();
                let selected = app.conversation_finals().unwrap();
                let at_ms = now_ms.saturating_sub(120_000);
                app.apply_sent(
                    crate::board::home_leads::SentKey {
                        sender: selected.sender,
                        agent: selected.agent,
                    },
                    Ok(vec![
                        serde_json::json!({
                            "requestId": "req_66666666-6666-4666-8666-666666666666",
                            "preparedAtMs": at_ms.saturating_sub(60_000),
                            "text": "Check the protocol decision."
                        }),
                        serde_json::json!({
                            "requestId": request,
                            "preparedAtMs": at_ms,
                            "text": "Can you confirm the 64-entry cap?",
                            "keepReply": "kept"
                        }),
                    ]),
                );
                app.kept_replies.clear_for_switch(Some(member_id.clone()));
                app.kept_replies.publish(
                    &member_id,
                    vec![KeptReplySummary {
                        key: request.into(),
                        member_id: member_id.clone(),
                        source: Source::Request,
                        at_ms,
                        excerpt: "Protocol decision: use 64-entry cap per person.".into(),
                    }],
                );
                app.kept_replies.focus();
                terminal
                    .draw(|frame| crate::board::view::render(frame, &app))
                    .unwrap();
                assert_eq!(
                    app.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE)),
                    crate::board::app::Effect::None
                );
                assert!(app.kept_replies.collapsed);
            }
            "kept-reply-not-kept" => {
                use ratatui::crossterm::event::{KeyCode, KeyEvent, KeyModifiers};
                app.loading_since = None;
                app.selected_request = crate::board::refresh::SelectedRequest::Unmanaged;
                app.focus_composer();
                if let Some(input) = app.input.as_mut() {
                    input.text = "Can you confirm the cap?".into();
                    input.keep_reply = true;
                }
                let _ = app.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE));
                app.finish_draft(true);
                let _ = app.key(KeyEvent::new(KeyCode::Esc, KeyModifiers::NONE));
                app.conversation
                    .borrow_mut()
                    .set_outgoing_request("req-unkept-1");
                let mut terminal =
                    ratatui::Terminal::new(ratatui::backend::TestBackend::new(160, 36)).unwrap();
                terminal
                    .draw(|frame| crate::board::view::render(frame, &app))
                    .unwrap();
                if let Some(selected) = app.conversation_finals() {
                    app.apply_sent(
                        crate::board::home_leads::SentKey {
                            sender: selected.sender,
                            agent: selected.agent,
                        },
                        Ok(vec![serde_json::json!({
                            "requestId": "req-unkept-1",
                            "preparedAtMs": now_ms,
                            "text": "Can you confirm the cap?",
                            "keepReply": "notKept",
                            "passthrough": { "state": "no_answer", "folded": false }
                        })]),
                    );
                }
            }
            other => panic!("unknown kept reply scene: {other}"),
        }
        app
    }

    fn summary(key: &str, at_ms: u64) -> KeptReplySummary {
        KeptReplySummary {
            key: key.into(),
            member_id: "m1".into(),
            source: Source::Request,
            at_ms,
            excerpt: format!("excerpt {key}"),
        }
    }

    #[test]
    fn reconcile_selection_tracks_key_not_former_row_index() {
        let mut state = KeptRepliesState::default();
        state.clear_for_switch(Some("m1".into()));
        state.publish("m1", vec![summary("k2", 200), summary("k1", 100)]);
        assert!(state.focus());
        assert_eq!(state.selected_key.as_deref(), Some("k2"));
        assert!(state.move_selection(1));
        assert_eq!(state.selected_key.as_deref(), Some("k1"));

        // A new item k3 arrives at index 0; selection must stay on k1 by key.
        state.publish(
            "m1",
            vec![summary("k3", 300), summary("k2", 200), summary("k1", 100)],
        );
        assert_eq!(state.selected_key.as_deref(), Some("k1"));

        // Removing k2 leaves k1 selected.
        assert!(state.remove_confirmed("m1", "k2"));
        assert_eq!(state.selected_key.as_deref(), Some("k1"));

        // Removing k1 selects the remaining item k3.
        assert!(state.remove_confirmed("m1", "k1"));
        assert_eq!(state.selected_key.as_deref(), Some("k3"));

        // Removing the last item unfocuses the kept list.
        assert!(state.remove_confirmed("m1", "k3"));
        assert!(!state.focused);
        assert_eq!(state.selected_key, None);
    }

    #[test]
    fn hit_at_fences_by_member_id_and_clipped_area() {
        let state = KeptRepliesState::default();
        state.hits.borrow_mut().push(RowHit {
            area: Rect::new(10, 5, 20, 1),
            toggle: Rect::new(10, 5, 2, 1),
            unpin: None,
            member_id: "m1".into(),
            key: "k1".into(),
        });
        assert_eq!(
            state.hit_at("m1", 10, 5),
            Some(("k1".into(), RowAction::Toggle))
        );
        assert_eq!(
            state.hit_at("m1", 12, 5),
            Some(("k1".into(), RowAction::Jump))
        );
        assert_eq!(state.hit_at("m1", 30, 5), None);
        assert_eq!(state.hit_at("m2", 15, 5), None);
    }

    #[test]
    fn named_action_parses_and_capability_gates_toggle_and_send() {
        use ratatui::crossterm::event::{KeyCode, KeyEvent, KeyModifiers};

        assert_eq!(
            crate::action::OpsUiAction::parse("keep-reply"),
            Some(crate::action::OpsUiAction::KeepReply)
        );
        let mut app = crate::board::app::workspace::tests::board();
        assert_eq!(app.composer_keep_reply_key().as_deref(), Some("^K"));
        let keep_key = KeyEvent::new(KeyCode::Char('k'), KeyModifiers::CONTROL);
        assert_eq!(app.key(keep_key), crate::board::app::Effect::None);
        assert!(
            app.notice.is_none(),
            "the Agents list does not own Keep reply"
        );
        app.focus_composer();
        // Without Core capability, toggling explains the requirement and leaves keep_reply false.
        let _ = app.key(keep_key);
        assert!(!app.input.as_ref().unwrap().keep_reply);
        assert!(
            app.notice
                .as_ref()
                .is_some_and(|n| n.contains("newer Core"))
        );

        // Enable capability, toggle on, then disable capability: sending must refuse unmarked send.
        app.kept_replies.supported = Some(true);
        let _ = app.key(keep_key);
        assert!(app.input.as_ref().unwrap().keep_reply);
        app.kept_replies.supported = Some(false);
        app.input.as_mut().unwrap().text = "hello".into();
        let effect = app.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE));
        assert_eq!(effect, crate::board::app::Effect::None);
        assert!(app.input.as_ref().unwrap().keep_reply);
    }

    #[test]
    fn kept_replies_keyboard_walk_paints_the_selected_row_at_each_width() {
        use ratatui::{
            Terminal,
            backend::TestBackend,
            crossterm::event::{KeyCode, KeyEvent, KeyModifiers},
        };

        for width in [160, 100, 80, 60] {
            let look = crate::look::Look::default();
            let mut app = home_scene("kept-reply-list", look, crate::status::now_ms());
            let mut terminal = Terminal::new(TestBackend::new(width, 40)).unwrap();
            for (code, expected) in [
                (KeyCode::Up, "k2"),
                (KeyCode::Down, "k1"),
                (KeyCode::Down, "k1"),
                (KeyCode::Up, "k2"),
            ] {
                terminal
                    .draw(|frame| crate::board::view::render(frame, &app))
                    .unwrap();
                assert_eq!(
                    app.key(KeyEvent::new(code, KeyModifiers::NONE)),
                    crate::board::app::Effect::None,
                    "{code:?} at {width} columns"
                );
                terminal
                    .draw(|frame| crate::board::view::render(frame, &app))
                    .unwrap();
                assert_eq!(app.kept_replies.selected_key.as_deref(), Some(expected));
                assert!(app.kept_replies.focused);
                let hits = app.kept_replies.hits.borrow();
                let row = hits
                    .iter()
                    .find(|hit| hit.key == expected)
                    .unwrap_or_else(|| panic!("selected reply must be drawn at {width} columns"));
                let cell = &terminal.backend().buffer()[(row.area.x, row.area.y)];
                assert_eq!(
                    cell.bg,
                    look.role(tmt_cli_style::Role::Selection).bg.unwrap()
                );
            }
        }
    }

    #[test]
    fn kept_replies_key_navigation_open_remove_and_escape() {
        use ratatui::crossterm::event::{KeyCode, KeyEvent, KeyModifiers};
        let mut app = crate::board::app::workspace::tests::board();
        let member_id = app.conversation_member_id().unwrap();
        app.kept_replies.clear_for_switch(Some(member_id.clone()));
        app.kept_replies
            .publish(&member_id, vec![summary("k2", 200), summary("k1", 100)]);
        // Ensure Replies pane is focused.
        app.focus = 1;
        app.scrolls.restore([(crate::config::Pane::Replies, 0)]);

        let unpin_key = KeyEvent::new(KeyCode::Char('x'), KeyModifiers::NONE);
        assert_eq!(app.kept_replies_key(unpin_key), None);
        assert_eq!(
            app.kept_replies_key(KeyEvent::new(KeyCode::Up, KeyModifiers::NONE)),
            Some(crate::board::app::Effect::None)
        );
        assert!(app.kept_replies.focused);
        assert_eq!(app.kept_replies.selected_key.as_deref(), Some("k2"));

        assert_eq!(
            app.kept_replies_key(KeyEvent::new(KeyCode::Down, KeyModifiers::NONE)),
            Some(crate::board::app::Effect::None)
        );
        assert_eq!(app.kept_replies.selected_key.as_deref(), Some("k1"));

        assert_eq!(
            app.key(KeyEvent::new(KeyCode::Char(' '), KeyModifiers::NONE)),
            crate::board::app::Effect::Act(crate::board::app::Request::KeptShow {
                member_id: member_id.clone(),
                key: "k1".into(),
            })
        );
        app.finished_kept_show(
            &member_id,
            Ok(KeptReplyDetail {
                key: "k1".into(),
                member_id: member_id.clone(),
                source: Source::Request,
                at_ms: 100,
                text: "inline body".into(),
                truncated: false,
            }),
        );
        assert!(app.row_details.reader.is_none());
        assert_eq!(app.kept_replies.expanded_key.as_deref(), Some("k1"));

        assert_eq!(
            app.key(KeyEvent::new(KeyCode::Char(' '), KeyModifiers::NONE)),
            crate::board::app::Effect::None
        );
        assert_eq!(app.kept_replies.expanded_key, None);
        assert!(app.kept_replies.reader.is_none());

        let remove = crate::board::app::Effect::Act(crate::board::app::Request::KeptRemove {
            member_id: member_id.clone(),
            key: "k1".into(),
        });
        assert_eq!(app.key(unpin_key), remove);
        assert!(!app.modal_open());
        assert_eq!(app.kept_replies.items.len(), 2);

        // Failed remove leaves the selected reply visible.
        app.finished_kept_remove(&member_id, "k1", Err("not found".into()));
        assert_eq!(app.kept_replies.items.len(), 2);
        assert_eq!(app.kept_replies.selected_key.as_deref(), Some("k1"));

        // Right focuses the unpin button; Enter unpins.
        assert_eq!(
            app.kept_replies_key(KeyEvent::new(KeyCode::Right, KeyModifiers::NONE)),
            Some(crate::board::app::Effect::None)
        );
        assert!(app.kept_replies.unpin_focused);
        assert_eq!(
            app.kept_replies_key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE)),
            Some(remove)
        );
        assert_eq!(app.kept_replies.items.len(), 2);

        // Confirmed remove drops only k1 and emits the unpin notice.
        app.finished_kept_remove(&member_id, "k1", Ok("k1".into()));
        assert_eq!(app.kept_replies.items.len(), 1);
        assert_eq!(app.kept_replies.selected_key.as_deref(), Some("k2"));
        assert_eq!(app.notice.as_deref(), Some("Unpinned \"excerpt k1\"."));

        // Esc unfocuses kept list.
        assert_eq!(
            app.kept_replies_key(KeyEvent::new(KeyCode::Esc, KeyModifiers::NONE)),
            Some(crate::board::app::Effect::None)
        );
        assert!(!app.kept_replies.focused);
        assert!(!app.kept_replies.unpin_focused);
        assert_eq!(app.kept_replies_key(unpin_key), None);

        app.focus_composer();
        assert_eq!(app.key(unpin_key), crate::board::app::Effect::None);
        assert_eq!(app.input.as_ref().unwrap().text.as_str(), "x");
        assert_eq!(app.kept_replies.items.len(), 1);
    }

    #[test]
    fn not_kept_mark_emits_one_notice_with_reason() {
        let mut app = crate::board::app::workspace::tests::board();
        app.loading_since = None;
        let mut terminal =
            ratatui::Terminal::new(ratatui::backend::TestBackend::new(160, 36)).unwrap();
        terminal
            .draw(|frame| crate::board::view::render(frame, &app))
            .unwrap();
        let selected = app.conversation_finals().unwrap();
        let key = crate::board::home_leads::SentKey {
            sender: selected.sender,
            agent: selected.agent,
        };
        // First load with a historical notKept item stays silent.
        app.apply_sent(
            key.clone(),
            Ok(vec![serde_json::json!({
                "requestId": "req-old-unkept",
                "keepReply": "notKept",
                "passthrough": { "state": "no_answer", "folded": false }
            })]),
        );
        assert_eq!(app.notice, None);

        // Seeing pending -> notKept in this session emits one notice.
        app.apply_sent(
            key.clone(),
            Ok(vec![serde_json::json!({
                "requestId": "req-unkept-1",
                "keepReply": "pending",
                "passthrough": { "state": "bound", "folded": false }
            })]),
        );
        assert_eq!(app.notice, None);

        let sent = vec![serde_json::json!({
            "requestId": "req-unkept-1",
            "keepReply": "notKept",
            "passthrough": { "state": "no_answer", "folded": false }
        })];
        app.apply_sent(key.clone(), Ok(sent.clone()));
        assert_eq!(app.notice.as_deref(), Some("Reply not kept: no answer."));
        // Repeating the same refresh does not re-emit the notice once cleared.
        app.set_notice(None, false);
        app.apply_sent(key, Ok(sent));
        assert_eq!(app.notice, None);
    }

    #[test]
    fn expanded_fence_copy_and_unpin_release_work_across_repaint() {
        use ratatui::crossterm::event::{MouseButton, MouseEvent, MouseEventKind};
        let mut app = home_scene(
            "kept-reply-expanded",
            crate::look::Look::default(),
            1_000_000,
        );
        let mut terminal =
            ratatui::Terminal::new(ratatui::backend::TestBackend::new(160, 36)).unwrap();
        terminal
            .draw(|frame| crate::board::view::render(frame, &app))
            .unwrap();
        let (fence_key, copy_area) = app.member_links.borrow().fence_copy_hit().unwrap();
        let now = std::time::Instant::now();
        let click = |kind, column, row| MouseEvent {
            kind,
            column,
            row,
            modifiers: ratatui::crossterm::event::KeyModifiers::NONE,
        };
        // Repaint before releasing; the cached projection keeps the same FenceKey.
        app.mouse(
            click(
                MouseEventKind::Down(MouseButton::Left),
                copy_area.x,
                copy_area.y,
            ),
            now,
        );
        terminal
            .draw(|frame| crate::board::view::render(frame, &app))
            .unwrap();
        let effect = app.mouse(
            click(
                MouseEventKind::Up(MouseButton::Left),
                copy_area.x,
                copy_area.y,
            ),
            now,
        );
        assert!(
            matches!(
                effect,
                crate::board::app::Effect::Act(crate::board::app::Request::Copy {
                    ref text,
                    feedback: crate::board::app::CopyFeedback::Fence(k),
                    ..
                }) if text == "tmt x list --json\n" && k == fence_key
            ),
            "{effect:?}"
        );
        app.fence_copied(fence_key, 1, now);
        terminal
            .draw(|frame| crate::board::view::render(frame, &app))
            .unwrap();
        let row_text: String = (0..160)
            .map(|x| terminal.backend().buffer()[(x, copy_area.y)].symbol())
            .collect();
        assert!(row_text.contains("✓ copied"), "{row_text:?}");

        // Unpin button fires on release at the same cell, and cancels on movement.
        let unpin_rect = app.kept_replies.hits.borrow()[0].unpin.unwrap();
        assert_eq!(
            app.mouse(
                click(
                    MouseEventKind::Down(MouseButton::Left),
                    unpin_rect.x,
                    unpin_rect.y
                ),
                now
            ),
            crate::board::app::Effect::None
        );
        app.mouse(
            click(MouseEventKind::Moved, unpin_rect.x + 1, unpin_rect.y),
            now,
        );
        assert_eq!(
            app.mouse(
                click(
                    MouseEventKind::Up(MouseButton::Left),
                    unpin_rect.x,
                    unpin_rect.y
                ),
                now
            ),
            crate::board::app::Effect::None
        );
        app.mouse(
            click(
                MouseEventKind::Down(MouseButton::Left),
                unpin_rect.x,
                unpin_rect.y,
            ),
            now,
        );
        assert!(matches!(
            app.mouse(
                click(
                    MouseEventKind::Up(MouseButton::Left),
                    unpin_rect.x,
                    unpin_rect.y
                ),
                now
            ),
            crate::board::app::Effect::Act(crate::board::app::Request::KeptRemove { .. })
        ));
    }
}
