//! One selected-agent conversation for every shell placement. Identity owns
//! reading state; Scrolls owns the viewport and acquisition stays on the worker.
use std::{collections::BTreeMap, sync::Arc};

use super::{
    app::{App, RowTarget},
    markdown::{self, Mapped},
    notes::{NotesCursor, sanitize},
    row_detail::{Reply, Target},
    scroll::Step,
};
use crate::{config::Pane, look::Look};
use ratatui::{
    Frame,
    layout::Rect,
    text::{Line, Span},
};
use tmt_cli_style::{Role, mark::Mark};
use tmt_tui::components::strip;
use unicode_width::UnicodeWidthStr;

mod activity;
mod committed;
mod copy;
pub(in crate::board) mod exchange;
mod history;
pub(in crate::board) mod jump;
pub(super) mod layout;
pub(in crate::board) mod note_source;
pub(super) mod outgoing;
pub(in crate::board) mod screen;
pub(in crate::board) use outgoing::FeedbackClock;
pub(in crate::board) mod source;
pub(in crate::board) mod timeline;
mod transcript;

#[derive(Clone)]
pub(super) struct HeaderHit {
    pub area: Rect,
    pub target: RowTarget,
}

/// The painted Send now chip: what a click or its key acts on, valid for the frame that painted it.
#[derive(Clone, Debug, PartialEq, Eq)]
pub(super) struct SendNowHit {
    pub area: Rect,
    pub request: String,
    /// The agent's name, for the notice.
    pub to: String,
}

/// A finished send-now: the notice is Core's own words, success or refusal.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct SendNowDone {
    pub request: String,
    pub outcome: Result<String, String>,
}

pub(super) type ConversationKey = (Option<String>, String);

/// One of the agent's replies in the transcript that `keptReplies.add` can keep.
#[derive(Clone, Debug, PartialEq, Eq)]
pub(super) struct Keepable {
    /// `req_` for a reply to a request, `rsp_` for a terminal final.
    pub key: String,
    /// Transcript lines of its header and body; the header is the first.
    pub rows: std::ops::Range<usize>,
    /// The header cell where the time begins; the keep button ends one cell before it.
    pub button_end: usize,
    /// Blank header cells between the names and the time.
    pub free: usize,
    pub at_ms: Option<u64>,
    pub excerpt: String,
    pub kept: bool,
}

impl State {
    /// The active conversation's keepable replies as last painted, newest first.
    pub(super) fn recent_keepable(&self) -> Vec<Keepable> {
        self.active
            .as_ref()
            .and_then(|identity| self.sessions.get(identity))
            .and_then(|session| session.rendered.as_ref())
            .map_or_else(Vec::new, |rendered| {
                rendered.keepable.iter().rev().cloned().collect()
            })
    }
}

impl Keepable {
    pub(super) fn excerpt(text: &str) -> String {
        text.split_whitespace()
            .collect::<Vec<_>>()
            .join(" ")
            .chars()
            .take(160)
            .collect()
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(super) enum Refresh {
    Current,
    Loading,
    Retained,
}

impl App {
    pub(super) fn conversation_refresh(&self, target: &RowTarget) -> Refresh {
        if matches!(
            self.selected_request,
            super::refresh::SelectedRequest::Unmanaged
        ) || self.screen_mode()
            || self.conversation_target().as_ref() != Some(target)
        {
            return Refresh::Current;
        }
        let Some(id) = self.target_row(target).and_then(|row| row["id"].as_str()) else {
            return Refresh::Current;
        };
        let identity = (
            self.view.as_ref().and_then(|view| view.me_id.clone()),
            id.to_owned(),
        );
        let state = self.conversation.borrow();
        let session = state.sessions.get(&identity);
        let pane_pending = self.pane_output_enabled()
            && super::recent_responses::canonical_identity(id)
            && session.is_none_or(|session| !session.pane_output_fresh);
        let awaiting_snapshot = matches!(
            self.selected_request,
            super::refresh::SelectedRequest::AwaitingSnapshot
        );
        let sources =
            self.loading() || awaiting_snapshot || self.conversation_sources_pending(target);
        if !sources && !pane_pending {
            return Refresh::Current;
        }
        if session.is_some_and(|session| {
            session.rendered.is_some()
                || !session.outgoing.is_empty()
                || !session.talk_runs.is_empty()
        }) {
            // The per-refresh pane read is silent: only a source read marks held content.
            if sources {
                Refresh::Retained
            } else {
                Refresh::Current
            }
        } else {
            Refresh::Loading
        }
    }

    /// The glyph for held content that a source read is refreshing, once the read
    /// has outlasted the spinner delay; nothing before, so a fast read paints nothing.
    pub(super) fn conversation_spinner(&self, target: &RowTarget) -> Option<&'static str> {
        let retained = self.conversation_refresh(target) == Refresh::Retained;
        let id = self.target_row(target)?["id"].as_str()?.to_owned();
        let identity = (self.view.as_ref().and_then(|view| view.me_id.clone()), id);
        let mut state = self.conversation.borrow_mut();
        state.sessions.get_mut(&identity)?.refresh_spinner(
            self,
            retained,
            outgoing::motion_allowed(self, target),
        )
    }
}

pub(super) fn loading(frame: &mut Frame, app: &App, area: Rect) {
    let look = app.look();
    // Register the viewport even before content exists, so the selected worker
    // can admit its read after this first non-blocking paint.
    app.scrolls
        .show(frame, Pane::Replies, area, [Line::default()], look);
    let text = "Loading conversation…";
    let width = text.width().min(usize::from(area.width)) as u16;
    strip::paint_left(
        frame.buffer_mut(),
        Rect::new(
            area.x + area.width.saturating_sub(width) / 2,
            area.y + area.height.saturating_sub(1) / 2,
            width,
            area.height.min(1),
        ),
        Line::styled(
            super::view::fit(text, usize::from(width)),
            look.role(Role::Muted),
        ),
    );
}

#[derive(Default)]
pub(super) struct State {
    sessions: BTreeMap<ConversationKey, Session>,
    pub(in crate::board) active: Option<ConversationKey>,
    sequence: u64,
    pending_send: Option<outgoing::Ticket>,
    active_talk_run: Option<(ConversationKey, u64)>,
    pub header_hits: Vec<HeaderHit>,
    pub send_now_hit: Option<SendNowHit>,
    /// The Jump to latest button painted this frame (#5920); a click does what End does.
    pub jump_hit: Option<Rect>,
    /// The request a send-now is running for; its chip is disabled until Core answers.
    pub send_now_pending: Option<String>,
    source_surfaces: Vec<source::Surface>,
    source_areas: Vec<(RowTarget, Rect)>,
    selection: Option<source::Selection>,
    selection_click: Option<source::Click>,
    response_area: Option<Rect>,
    /// The selected pane's live screen in place of the chat (`v`), until toggled back.
    pub(in crate::board) screen_mode: bool,
    pub(in crate::board) painted_answers: Vec<super::unread::walk::Body>,
    pub area: Rect,
    pub pane: Option<Rect>,
}

impl App {
    pub(super) fn talk_run_reader(&self) -> bool {
        if self.focused() != Pane::Replies || self.right_tab != super::shell::RightTab::Talk {
            return false;
        }
        let Some(member) = self.conversation_target().and_then(|target| {
            self.target_row(&target)?
                .get("id")?
                .as_str()
                .map(str::to_owned)
        }) else {
            return false;
        };
        let sender = self.view.as_ref().and_then(|view| view.me_id.clone());
        self.conversation
            .borrow()
            .sessions
            .get(&(sender, member))
            .is_some_and(|session| !session.talk_runs.is_empty())
    }

    pub(super) fn retire_talk_run_actions(&mut self) {
        use super::standalone::TalkRunAction::{Copy, Output};
        let mut state = self.conversation.borrow_mut();
        if let Some((key, id)) = state.active_talk_run.take()
            && let Some(session) = state.sessions.get_mut(&key)
            && let Some(card) = session.talk_runs.iter_mut().find(|card| card.id == id)
        {
            card.actions
                .retain(|action| matches!(action, Copy | Output));
            session.stale = true;
        }
    }

    pub(super) fn retain_talk_run(
        &mut self,
        (sender, member): (String, String),
        mut card: super::standalone::TalkRunCard,
    ) {
        let key = (Some(sender), member);
        let active = (key.clone(), card.id);
        if self.conversation.borrow().active_talk_run.as_ref() != Some(&active) {
            self.retire_talk_run_actions();
        }
        let mut state = self.conversation.borrow_mut();
        state.active_talk_run = Some(active);
        let session = state.sessions.entry(key).or_default();
        if let Some(held) = session.talk_runs.iter_mut().find(|held| held.id == card.id) {
            card.expanded = held.expanded;
            if *held == card {
                return;
            }
            *held = card;
        } else {
            const RETAINED_RUNS: usize = 16;
            if session.talk_runs.len() == RETAINED_RUNS {
                session.talk_runs.pop_front();
            }
            session.talk_runs.push_back(card);
        }
        session.stale = true;
    }

    pub(super) fn follow_talk_run_review(&mut self) {
        let state = self.conversation.get_mut();
        if let Some((key, _)) = &state.active_talk_run
            && let Some(session) = state.sessions.get_mut(key)
        {
            session.set_follow(true);
        }
    }

    pub(super) fn remove_talk_run_review(&mut self, id: u64) {
        let mut state = self.conversation.borrow_mut();
        if let Some((key, _)) = state
            .active_talk_run
            .take()
            .filter(|(_, active)| *active == id)
            && let Some(session) = state.sessions.get_mut(&key)
        {
            session.talk_runs.retain(|card| card.id != id);
            session.stale = true;
        }
    }

    pub(super) fn talk_run_for_action(
        &mut self,
        id: u64,
        action: super::standalone::TalkRunAction,
    ) -> Option<super::standalone::TalkRunCard> {
        let mut state = self.conversation.borrow_mut();
        let key = state.active.clone()?;
        let session = state.sessions.get_mut(&key)?;
        let card = session.talk_runs.iter_mut().find(|card| card.id == id)?;
        if !card.actions.contains(&action) {
            return None;
        }
        if action == super::standalone::TalkRunAction::Output {
            card.expanded = !card.expanded;
            session.stale = true;
        }
        Some(card.clone())
    }

    pub(in crate::board) fn has_outgoing_keep_request(&self, request: &str) -> bool {
        self.conversation.borrow().sessions.values().any(|session| {
            session
                .outgoing
                .iter()
                .any(|entry| entry.request() == Some(request) && entry.keep_reply())
        })
    }
}

#[cfg(test)]
impl State {
    pub(in crate::board) fn set_outgoing_request(&mut self, request: &str) {
        for session in self.sessions.values_mut() {
            for entry in &mut session.outgoing {
                entry.set_request(request);
            }
        }
    }
}

struct Rendered {
    pane_start: Option<usize>,
    width: usize,
    look: Look,
    glyphs: tmt_cli_style::Glyphs,
    identities: Option<Arc<()>>,
    work: Option<Arc<super::work_references::References>>,
    mapped: Mapped,
    anchor_text: super::notes::IndexedText,
    anchor_sources: Vec<usize>,
    timeline_spans: Vec<timeline::BodySpan>,
    /// Requests whose input bodies were painted; retained provenance, not delivery evidence.
    timeline_inputs: Vec<String>,
    /// Ids of the committed timeline entries painted, whatever their kind. Inputs keep both
    /// lists: a legacy local send is an input body with a request but no entry.
    timeline_entries: Vec<String>,
    originals: std::collections::HashMap<String, std::ops::Range<usize>>,
    feedback: Vec<(std::ops::Range<usize>, u64)>,
    /// The agent's replies the viewer can keep, in transcript order.
    keepable: Vec<Keepable>,
    /// What each displayed line was written as, for copying a selection as source.
    copy: copy::Map,
    note_sources: note_source::Map,
}

#[derive(Clone, Copy, PartialEq, Eq)]
enum Change {
    Current,
    NewOutput,
    Unavailable,
}

#[derive(Clone, Copy, PartialEq, Eq)]
enum AnswerFailure {
    Latest,
    Older,
}

struct Session {
    reply: Option<Reply>,
    finals: Vec<Reply>,
    rendered: Option<Rendered>,
    /// The content changed after `rendered` was built. Pointer events keep using the last
    /// painted frame until the next `prepare` rebuilds it; clearing it would drop a press,
    /// a drag or a release that lands in between (#4344).
    stale: bool,
    anchor: NotesCursor,
    follow: bool,
    /// Timeline entries painted when the reader left the bottom, for Jump to latest's count.
    seen: Option<std::collections::BTreeSet<String>>,
    change: Change,
    outgoing: std::collections::VecDeque<outgoing::Entry>,
    talk_runs: std::collections::VecDeque<super::standalone::TalkRunCard>,
    before_send: Option<Reply>,
    /// A question that arrived after the sends above it; it is shown below them
    /// and becomes the next send's lead-in.
    tail: Option<Reply>,
    /// Requests of this session's sends whose reply exists but whose body is still being read.
    pending_replies: std::collections::BTreeSet<String>,
    pane_output: super::recent_responses::Observation,
    pane_output_fresh: bool,
    older_demand: bool,
    kept_anchor: Option<(String, u64)>,
    /// Keys of this agent's kept replies when the transcript was built; a reply among
    /// them is painted with `⚑` and offers no keep.
    kept_keys: Vec<String>,
    pane_rebuild: bool,
    pane_failure: Option<AnswerFailure>,
    transcript_context: transcript::Context,
    /// When the exchanges first went unanswered, for the delayed loading line.
    pending_since_ms: Option<u64>,
    /// When a source read first held this content as retained, for the delayed spinner.
    refreshing_since_ms: Option<u64>,
    /// The user's durable sends to this agent, restored from storage.
    sent: Vec<crate::board::row_detail::Sent>,
    /// What the live screen read last said, when the next read is due, and whether the
    /// next paint starts at the bottom of the screen.
    screen: crate::board::screen_view::Observation,
    screen_due_ms: u64,
    screen_round: u64,
    screen_pin: bool,
    /// Why the last read failed, while the screen from an earlier read is still shown.
    screen_failed: Option<String>,
    screen_failures: u32,
    /// The lines this agent asked the person to allow, as last shown (#7184).
    terminal: super::terminal_send::Shown,
}

impl Default for Session {
    fn default() -> Self {
        Self {
            reply: None,
            finals: Vec::new(),
            rendered: None,
            stale: false,
            anchor: Default::default(),
            follow: true,
            seen: None,
            change: Change::Current,
            outgoing: Default::default(),
            talk_runs: Default::default(),
            before_send: None,
            tail: None,
            pending_replies: Default::default(),
            pane_output: Default::default(),
            pane_output_fresh: false,
            older_demand: false,
            kept_anchor: None,
            kept_keys: Vec::new(),
            pane_rebuild: false,
            pane_failure: None,
            transcript_context: Default::default(),
            pending_since_ms: None,
            refreshing_since_ms: None,
            sent: Vec::new(),
            screen: Default::default(),
            screen_due_ms: 0,
            screen_round: 0,
            screen_pin: true,
            screen_failed: None,
            screen_failures: 0,
            terminal: Default::default(),
        }
    }
}

impl Session {
    fn kept_highlight(&self, app: &App) -> Option<std::ops::Range<usize>> {
        let (key, until_ms) = self.kept_anchor.as_ref()?;
        let range = self.rendered.as_ref()?.originals.get(key)?;
        app.scrolls.align_top(Pane::Replies, range.start);
        let now = crate::status::now_ms();
        if now >= *until_ms {
            return None;
        }
        super::view::ClockSurface::admit_delay_gate(app, *until_ms);
        Some(range.clone())
    }

    fn kept_line<'a>(
        &self,
        index: usize,
        line: &Line<'a>,
        highlight: Option<&std::ops::Range<usize>>,
        width: u16,
        look: Look,
    ) -> Line<'a> {
        let mut line = self.feedback_line(index, line, crate::status::now_ms());
        if highlight.is_some_and(|range| range.contains(&index)) {
            use ratatui::style::{Modifier, Style};

            let style = look.role(Role::Selection).bg.map_or_else(
                || Style::new().add_modifier(Modifier::REVERSED),
                |background| Style::new().bg(background),
            );
            let padding = usize::from(width).saturating_sub(line.width());
            if padding > 0 {
                line.spans.push(Span::raw(" ".repeat(padding)));
            }
            for span in &mut line.spans {
                span.style = span.style.patch(style);
            }
        }
        line
    }

    /// Every follow change goes through here, so Jump to latest's count (#5920) starts from
    /// what was painted when the reader last left the bottom, and is dropped on return.
    pub(in crate::board) fn set_follow(&mut self, follow: bool) {
        self.follow = follow;
        if follow {
            self.seen = None;
            self.kept_anchor = None;
        } else if self.seen.is_none() {
            self.seen = self
                .rendered
                .as_ref()
                .map(|rendered| rendered.timeline_entries.iter().cloned().collect());
        }
    }

    /// A replaced request must not steal the text somebody is reading. It is
    /// admitted when follow resumes; appending to the same source keeps its anchor.
    fn update(&mut self, incoming: Option<Reply>) {
        if incoming.as_ref().is_some_and(|reply| {
            reply
                .key
                .as_ref()
                .is_some_and(|key| key.kind == super::home_leads::Kind::Question)
        }) && self
            .reply
            .as_ref()
            .zip(incoming.as_ref())
            .is_none_or(|(old, new)| !same_source(old, new))
        {
            if self.outgoing.iter().any(outgoing::Entry::pending)
                || !self.follow && self.reply.is_some()
            {
                self.change = Change::NewOutput;
                return;
            }
            if !self.outgoing.is_empty() {
                // Settled sends are the user's side of the exchange: the new
                // question is a later block below them, never a replacement.
                self.reply = incoming.clone();
                self.tail = incoming;
                self.refresh_outgoing();
                return;
            }
            self.before_send = None;
        }
        if !self.outgoing.is_empty() {
            self.correlate(incoming.as_ref());
            return;
        }
        // Acquisition may restart after a hidden pane or fresh snapshot. A
        // loading placeholder for the same request must not erase known source.
        if self
            .reply
            .as_ref()
            .zip(incoming.as_ref())
            .is_some_and(|(old, new)| old.source && !new.acquired && same_source(old, new))
        {
            return;
        }
        let changed = match (&self.reply, &incoming) {
            (Some(old), Some(new)) => !same_source(old, new) || old.body != new.body,
            (None, None) => false,
            _ => true,
        };
        if !changed {
            if self.change == Change::Unavailable && incoming.is_some() {
                self.change = Change::Current;
            }
            self.reply = incoming;
            return;
        }
        if !self.follow && self.reply.is_some() {
            self.change = if incoming.is_some() {
                Change::NewOutput
            } else {
                Change::Unavailable
            };
            if !self
                .reply
                .as_ref()
                .zip(incoming.as_ref())
                .is_some_and(|(old, new)| same_source(old, new))
            {
                return;
            }
        }
        self.reply = incoming;
        self.stale = true;
    }

    /// The one acquired-context update used by legacy and grouped placements.
    fn observe_context(
        &mut self,
        app: &App,
        target: &RowTarget,
        row: &serde_json::Value,
    ) -> String {
        let detail = app.detail(&Target::Row(target.clone())).unwrap_or_default();
        let detail_agent = detail.agent.clone();
        self.observe_finals(detail.finals);
        let mut sent = detail.sent;
        for held in &self.sent {
            if self
                .outgoing
                .iter()
                .any(|entry| entry.request() == Some(held.request.as_str()))
                && !sent.iter().any(|send| send.request == held.request)
            {
                sent.push(held.clone());
            }
        }
        if self.sent != sent {
            self.sent = sent;
            self.observe_captures();
            self.stale = true;
        }
        self.update(detail.reply);
        let terminal = row["id"]
            .as_str()
            .map(|agent| app.terminal_sends_shown(agent))
            .unwrap_or_default();
        if self.terminal != terminal {
            self.terminal = terminal;
            self.stale = true;
        }
        let projected = match target {
            RowTarget::Workspace(target) => app
                .workspace_snapshot()
                .and_then(|snapshot| super::workspace::member_target_row(&snapshot.roster, target)),
            _ => None,
        };
        let label = projected.as_ref().and_then(|row| app.activity_label(row));
        let state = label.as_ref().map_or_else(
            || row["state"].as_str().unwrap_or("unknown"),
            |label| label.state,
        );
        let words = label.as_ref().map_or_else(
            || sanitize(state),
            |label| {
                let (head, task) = label.fit(usize::MAX);
                head + task.as_deref().unwrap_or("")
            },
        );
        let stale = app.loading() || app.error.is_some() || app.workspace_snapshot().is_some_and(|snapshot| {
                use super::workspace::{OpsObservation, OpsTarget};
                snapshot.roster.observation != OpsObservation::Complete || !snapshot.roster.membership_complete
                    || matches!(target, RowTarget::Workspace(OpsTarget::Member { room_id: Some(room), .. })
                        if snapshot.roster.squads.iter().find(|squad| &squad.room_id == room)
                            .is_none_or(|squad| squad.observation != OpsObservation::Complete))
            }) || app.view.as_ref().is_none_or(|view| view.document["partial"] == true);
        let name = row["name"].as_str().unwrap_or("unknown agent");
        let observation = projected
            .as_ref()
            .and_then(|row| row.activity.as_ref())
            .filter(|_| !stale && !app.activity_stale(crate::status::now_instant()))
            .map(|member| member.activity);
        self.observe_progress(
            name,
            observation,
            crate::status::now_ms(),
            outgoing::motion_allowed(app, target),
        );
        self.correlate_loaded(
            app,
            &sanitize(row["name"].as_str().unwrap_or("unknown agent")),
        );
        self.transcript_context(app, row, detail_agent.as_ref());
        words
    }

    #[cfg(test)]
    fn prepare(
        &mut self,
        width: usize,
        look: Look,
        inventory: &super::inventory::Inventory,
    ) -> bool {
        self.prepare_with_work(width, look, tmt_cli_style::Glyphs::Unicode, inventory, None)
    }

    fn prepare_app(&mut self, width: usize, look: Look, app: &App) -> bool {
        let kept = app.kept_reply_keys(&self.transcript_context.member);
        if kept != self.kept_keys {
            self.kept_keys = kept;
            self.stale = true;
        }
        self.prepare_with_work(
            width,
            look,
            app.glyphs,
            &app.references,
            app.work.references(),
        )
    }

    fn prepare_with_work(
        &mut self,
        width: usize,
        look: Look,
        glyphs: tmt_cli_style::Glyphs,
        inventory: &super::inventory::Inventory,
        work: Option<&Arc<super::work_references::References>>,
    ) -> bool {
        let identities = Some(std::sync::Arc::clone(&inventory.generation));
        let changed = self.stale
            || self.rendered.as_ref().is_none_or(|rendered| {
                rendered.width != width
                    || rendered.look != look
                    || rendered.glyphs != glyphs
                    || match (rendered.work.as_ref(), work) {
                        (None, None) => false,
                        (Some(old), Some(new)) => !Arc::ptr_eq(old, new),
                        _ => true,
                    }
                    || match (&rendered.identities, &identities) {
                        (None, None) => false,
                        (Some(old), Some(new)) => !std::sync::Arc::ptr_eq(old, new),
                        _ => true,
                    }
            });
        if changed {
            let transcript =
                self.timeline_transcript(width, look, glyphs, inventory, work.map(Arc::as_ref));
            let anchor_text = super::notes::IndexedText::new(transcript.anchor_text);
            // Visual rows keep the transcript's source rows for anchors and, through
            // the transcript's own map, for the retained response lines.
            let anchor_sources = transcript.mapped.sources.clone();
            self.anchor.reconcile(&anchor_text);
            self.rendered = Some(Rendered {
                pane_start: transcript.pane_start,
                width,
                look,
                glyphs,
                identities,
                work: work.cloned(),
                mapped: Mapped {
                    sources: (0..transcript.mapped.lines.len()).collect(),
                    ..transcript.mapped
                },
                anchor_text,
                anchor_sources,
                timeline_spans: transcript.timeline_spans,
                timeline_inputs: transcript.timeline_inputs,
                timeline_entries: transcript.timeline_entries,
                originals: transcript.originals,
                feedback: transcript.feedback,
                keepable: transcript.keepable,
                copy: transcript.copy,
                note_sources: transcript.note_sources,
            });
            self.stale = false;
        }
        changed
    }
}

/// Membership is a read/dispatch context, not the identity of a response.
fn same_source(old: &Reply, new: &Reply) -> bool {
    match (&old.key, &new.key) {
        (Some(old), Some(new)) => old.same_source(new),
        (None, None) => true,
        _ => false,
    }
}

impl App {
    pub(super) fn advance_kept_jump(&mut self) -> Option<super::app::Effect> {
        use super::app::{Effect, Request};
        use super::recent_responses::Observation;
        const MAX_OLDER_PAGES: u8 = 8;
        const HIGHLIGHT_MS: u64 = 1_500;
        let pane_output_enabled = self.pane_output_enabled();
        let pending = self.kept_replies.jump.as_mut()?;
        let mut state = self.conversation.borrow_mut();
        let identity = state.active.clone()?;
        if identity != pending.identity || identity.1 != pending.item.member_id || state.screen_mode
        {
            self.kept_replies.jump = None;
            return None;
        }
        let session = state.sessions.get_mut(&identity)?;
        if session.stale {
            return None;
        }
        let prefix = match pending.item.source {
            super::kept_replies::Source::Request | super::kept_replies::Source::Passthrough => {
                "req_"
            }
            super::kept_replies::Source::Terminal => "rsp_",
        };
        if pending.item.key.starts_with(prefix)
            && session
                .rendered
                .as_ref()
                .is_some_and(|rendered| rendered.originals.contains_key(&pending.item.key))
        {
            session.kept_anchor = Some((
                pending.item.key.clone(),
                crate::status::now_ms().saturating_add(HIGHLIGHT_MS),
            ));
            session.set_follow(false);
            self.kept_replies.jump = None;
            self.kept_replies.collapsed = true;
            self.kept_replies.expanded_key = None;
            self.kept_replies.reader = None;
            self.kept_replies.unfocus();
            self.kept_replies.invalidate_hits();
            return Some(Effect::None);
        }
        let can_read =
            pane_output_enabled && super::recent_responses::canonical_identity(&identity.1);
        if session.older_demand || (!session.pane_output_fresh && can_read) {
            return None;
        }
        if can_read
            && session.pane_failure.is_none()
            && let Observation::Observed(page) = &session.pane_output
            && let Some(cursor) = page.cursor()
            && pending.cursor.as_ref() != Some(&cursor)
            && pending.pages < MAX_OLDER_PAGES
        {
            pending.cursor = Some(cursor);
            pending.pages += 1;
            session.older_demand = true;
            return None;
        }
        drop(state);
        let pending = self.kept_replies.jump.take().unwrap();
        let member_id = pending.item.member_id;
        let key = pending.item.key;
        self.kept_replies.selected_key = Some(key.clone());
        self.set_notice(
            Some("Original message not found in loaded history. Showing kept reply.".into()),
            false,
        );
        if self.kept_replies.expanded_key.as_deref() == Some(key.as_str()) {
            Some(Effect::None)
        } else {
            Some(Effect::Act(Request::KeptShow { member_id, key }))
        }
    }

    pub(super) fn conversation_reply(&self) -> Option<Reply> {
        if !self.scrolls.visible(Pane::Replies) {
            return None;
        }
        let target = self.conversation_target()?;
        let id = self.target_row(&target)?["id"].as_str()?;
        let state = self.conversation.borrow();
        let identity = (self.view.as_ref()?.me_id.clone(), id.to_owned());
        state.sessions.get(&identity)?.reply.clone()
    }

    pub(super) fn conversation_input_area(&self) -> Option<Rect> {
        let pane = self
            .conversation
            .borrow()
            .pane
            .filter(|pane| pane.height > 0)?;
        if self.composer_projection().is_some() {
            return Some(pane);
        }
        let input = self.input.as_ref()?;
        let target = self.conversation_target()?;
        // Placement follows the selected membership being discussed. A note
        // can be delivered to its lead, and Status has no message draft key.
        // Neither changes the conversation that owns this input band.
        (input.target() == Some(&target)).then_some(pane)
    }

    pub(super) fn conversation_target(&self) -> Option<RowTarget> {
        let target = self.row_target(self.selected)?;
        self.target_row(&target)?["id"].as_str()?;
        Some(target)
    }

    /// All response scrolling passes through this method. Other panes keep
    /// their existing owner, and a wheel never changes the keyboard recipient.
    pub(super) fn scroll_pane(&self, pane: Pane, step: Step) {
        self.scrolls.scroll(pane, step);
        if pane != Pane::Replies {
            return;
        }
        let mut state = self.conversation.borrow_mut();
        let Some(identity) = state.active.clone() else {
            return;
        };
        let screen_mode = state.screen_mode;
        state.source_surfaces.clear();
        let response_area = state
            .response_area
            .filter(|_| self.scrolls.visible(Pane::Replies));
        let Some(session) = state.sessions.get_mut(&identity) else {
            return;
        };
        if matches!(step, Step::Lines(0) | Step::Pages(0)) {
            return;
        }
        session.kept_anchor = None;
        let forward = matches!(step, Step::Lines(lines) | Step::Pages(lines) if lines > 0);
        let upward = matches!(step, Step::Top)
            || matches!(step, Step::Lines(lines) | Step::Pages(lines) if lines < 0);
        if upward
            && self.pane_output_enabled()
            && !screen_mode
            && matches!(&session.pane_output, super::recent_responses::Observation::Observed(page)
                if page.cursor().is_some())
            && session.rendered.as_ref().is_some_and(|rendered| {
                self.scrolls.offset(pane) <= rendered.pane_start.unwrap_or(0)
            })
        {
            session.older_demand = true;
        }
        let at_bottom =
            response_area
                .zip(session.rendered.as_ref())
                .is_some_and(|(area, rendered)| {
                    let content = rendered.mapped.lines.len();
                    self.scrolls
                        .offset(pane)
                        .saturating_add(super::scroll::Scrolls::viewport(area, content))
                        >= content
                });
        session.set_follow(matches!(step, Step::Bottom) || forward && at_bottom);
        if session.follow {
            session.change = Change::Current;
        } else if let Some(rendered) = &session.rendered {
            session.anchor.select_visual(
                &rendered.anchor_text,
                &rendered.anchor_sources,
                self.scrolls.offset(pane),
            );
        }
    }
}

pub(in crate::board) struct LinkPreview {
    pub(in crate::board) value: String,
}
pub(in crate::board) fn link_preview(
    app: &App,
    row: &serde_json::Value,
    bindings: &crate::action::Bindings,
) -> Option<LinkPreview> {
    let action = bindings.get("o").or_else(|| {
        bindings
            .values()
            .find(|action| action.verb == crate::action::Verb::Open)
    })?;
    if action.verb == crate::action::Verb::Open
        && action.args.is_empty()
        && crate::effects::default_link(row).is_none()
    {
        return None;
    }
    let value = if action.verb == crate::action::Verb::Open {
        crate::effects::resolve_open(action, row)
    } else {
        super::overview::actions::link_preview(
            action,
            row,
            app.view.as_ref().and_then(|view| view.opener.as_deref()),
        )
    }
    .unwrap_or_else(|error| format!("Unavailable: {error}"));
    Some(LinkPreview {
        value: sanitize(&value),
    })
}

/// Agents and compact explicit conversations retain this metadata header.
/// Session, response and editor owners are shared with the shared exchange adapter.
pub(super) fn render(frame: &mut Frame, app: &App, area: Rect) {
    render_target(frame, app, area, app.conversation_target(), true);
}

pub(super) fn render_retained(
    frame: &mut Frame,
    app: &App,
    area: Rect,
    target: &super::workspace::OpsTarget,
) {
    render_target(
        frame,
        app,
        area,
        Some(RowTarget::Workspace(target.clone())),
        false,
    );
}

fn paint_kept_rule(frame: &mut Frame, area: Rect, title: &str, note: &str, look: Look) {
    use ratatui::style::Modifier;

    let title_width = title.width();
    let width = usize::from(area.width);
    let mut spans = vec![Span::styled(
        title,
        look.role(Role::Waiting).add_modifier(Modifier::BOLD),
    )];
    if title_width + note.width() + 4 <= width {
        let fill = width - title_width - note.width() - 2;
        spans.push(Span::styled(
            format!(" {} ", "─".repeat(fill)),
            look.role(Role::Dim),
        ));
        spans.push(Span::styled(note, look.role(Role::Muted)));
    } else if title_width + 2 <= width {
        let fill = width - title_width - 1;
        spans.push(Span::styled(
            format!(" {}", "─".repeat(fill)),
            look.role(Role::Dim),
        ));
    }
    strip::paint_left(frame.buffer_mut(), area, Line::from(spans));
}

pub(in crate::board) fn paint_kept_replies(
    frame: &mut Frame,
    app: &App,
    body: Rect,
    member_id: &str,
    look: Look,
    interactive: bool,
) -> Rect {
    use ratatui::style::Modifier;

    if app.kept_replies.member_id.as_deref() != Some(member_id)
        || app.kept_replies.items.is_empty()
        || body.height <= 4
    {
        return body;
    }
    if app.kept_replies.collapsed {
        let area = Rect { height: 1, ..body };
        let title = format!("▸ Kept replies · {}", app.kept_replies.items.len());
        paint_kept_rule(frame, area, &title, "⏎ show", look);
        if interactive {
            app.kept_replies.collapsed_hit.set(Some(area));
        }
        return Rect {
            y: body.y + 1,
            height: body.height - 1,
            ..body
        };
    }
    let max_kept = body.height.saturating_sub(3);
    let visible_items = app
        .kept_replies
        .items
        .len()
        .min(4)
        .min(usize::from(max_kept.saturating_sub(2)));
    if visible_items == 0 {
        return body;
    }
    let now = crate::status::now_ms();
    let member_name = app
        .conversation_target()
        .and_then(|target| app.target_row(&target))
        .and_then(|row| row["name"].as_str().map(str::to_owned))
        .unwrap_or_else(|| "agent".into());
    let expanded_detail = app
        .kept_replies
        .expanded_key
        .as_deref()
        .zip(app.kept_replies.reader.as_ref())
        .and_then(|(key, detail)| (detail.key == key).then_some(detail));
    let mut expanded_block = expanded_detail.map(|detail| {
        let projection = app.kept_expanded_projection(
            detail,
            &member_name,
            body.width.saturating_sub(1),
            look,
            now,
        );
        (projection.lines, projection.links)
    });
    let max_extra = usize::from(max_kept.saturating_sub(2 + visible_items as u16));
    if let Some((lines, links)) = expanded_block.as_mut() {
        lines.truncate(max_extra);
        links.truncate(max_extra);
    }
    let extra_rows = expanded_block
        .as_ref()
        .map_or(0, |(lines, _)| lines.len() as u16);
    let total_height = 2 + visible_items as u16 + extra_rows;
    let kept_area = Rect::new(
        body.x.saturating_add(1),
        body.y,
        body.width.saturating_sub(1),
        total_height,
    );
    if kept_area.is_empty() {
        return body;
    }
    let rule_area = Rect::new(kept_area.x, kept_area.y, kept_area.width, 1);
    let note = if !app.kept_replies.focused {
        "↑ select"
    } else if app.kept_replies.unpin_focused {
        "x unpin · ⏎ unpin · ← back"
    } else if app.kept_replies.expanded_key.is_some()
        && app.kept_replies.expanded_key == app.kept_replies.selected_key
    {
        "⏎ jump · Space collapse · x unpin"
    } else {
        "⏎ jump · Space expand · x unpin"
    };
    let keep_mark = Mark::KeepReply.glyph(app.glyphs);
    paint_kept_rule(
        frame,
        rule_area,
        &format!("{keep_mark} Kept replies"),
        note,
        look,
    );
    let unpin_label = format!(" {keep_mark} unpin ");
    let unpin_width = unpin_label.width();

    let mut y = kept_area.y + 1;
    let mut painted_lines = Vec::new();
    let mut painted_links = Vec::new();
    for item in app.kept_replies.items.iter().take(visible_items) {
        let row_rect = Rect::new(kept_area.x, y, kept_area.width, 1);
        let selected = app
            .kept_replies
            .selected_key
            .as_deref()
            .is_some_and(|key| key == item.key);
        let expanded = app.kept_replies.expanded_key.as_deref() == Some(item.key.as_str());
        let marker = if expanded { "▾ " } else { "▸ " };
        let age = crate::requests::age(now, item.at_ms);
        let show_unpin = usize::from(row_rect.width) >= unpin_width + 12;
        let text_budget = if show_unpin {
            usize::from(row_rect.width).saturating_sub(unpin_width + 2)
        } else {
            usize::from(row_rect.width)
        };
        let text = super::view::fit(
            &format!("{marker}{age}  {}", sanitize(&item.excerpt)),
            text_budget,
        );
        let row_focused = selected && app.kept_replies.focused && !app.kept_replies.unpin_focused;
        let style = if row_focused {
            look.role(Role::Selection)
        } else if selected {
            look.role(Role::Accent)
        } else {
            look.role(Role::Text)
        };
        let mut row_spans = vec![Span::styled(text.clone(), style)];
        let mut unpin_rect = None;
        if show_unpin {
            let pad = text_budget.saturating_sub(text.width()) + 1;
            row_spans.push(Span::styled(" ".repeat(pad), style));
            let keycap_role =
                if selected && app.kept_replies.focused && app.kept_replies.unpin_focused {
                    Role::KeycapSelected
                } else {
                    Role::Keycap
                };
            let button_style = look
                .role(Role::Code)
                .patch(look.role(Role::Track))
                .patch(look.role(keycap_role));
            row_spans.push(Span::styled(unpin_label.as_str(), button_style));
            let trailing =
                usize::from(row_rect.width).saturating_sub(text_budget + 1 + unpin_width);
            if trailing > 0 {
                row_spans.push(Span::styled(" ".repeat(trailing), style));
            }
            unpin_rect = Some(Rect::new(
                row_rect.x + (text_budget + 1) as u16,
                row_rect.y,
                unpin_width as u16,
                1,
            ));
        }
        strip::paint_left(frame.buffer_mut(), row_rect, Line::from(row_spans));
        painted_lines.push(Line::default());
        painted_links.push(Vec::new());
        if interactive {
            app.kept_replies
                .hits
                .borrow_mut()
                .push(super::kept_replies::RowHit {
                    area: row_rect.intersection(kept_area),
                    toggle: Rect {
                        width: row_rect.width.min(2),
                        ..row_rect
                    },
                    unpin: unpin_rect.map(|rect| rect.intersection(kept_area)),
                    member_id: member_id.to_owned(),
                    key: item.key.clone(),
                });
        }
        y += 1;
        if expanded && let Some((lines, links)) = expanded_block.take() {
            for (line, links) in lines.into_iter().zip(links) {
                let line_rect = Rect::new(kept_area.x, y, kept_area.width, 1);
                strip::paint_left(frame.buffer_mut(), line_rect, line);
                painted_lines.push(Line::default());
                painted_links.push(links);
                y += 1;
            }
        }
    }
    if interactive && painted_links.iter().any(|links| !links.is_empty()) {
        let links_area = Rect::new(
            kept_area.x,
            kept_area.y + 1,
            kept_area.width,
            painted_lines.len() as u16,
        );
        super::member_links::paint_hits(
            frame,
            app,
            links_area,
            0,
            painted_lines.len(),
            &painted_links,
            super::member_links::Paint {
                reader: false,
                role: Role::Text,
                transcript: None,
            },
        );
    }
    let conv_rule_rect = Rect::new(kept_area.x, y, kept_area.width, 1);
    let conv_title = "Conversation";
    let mut conv_spans = vec![Span::styled(
        conv_title,
        look.role(Role::Text).add_modifier(Modifier::BOLD),
    )];
    if conv_title.width() + 2 <= usize::from(conv_rule_rect.width) {
        let fill = usize::from(conv_rule_rect.width) - conv_title.width() - 1;
        conv_spans.push(Span::styled(
            format!(" {}", "─".repeat(fill)),
            look.role(Role::Dim),
        ));
    }
    strip::paint_left(frame.buffer_mut(), conv_rule_rect, Line::from(conv_spans));
    Rect::new(
        body.x,
        body.y + total_height,
        body.width,
        body.height - total_height,
    )
}

fn render_target(
    frame: &mut Frame,
    app: &App,
    area: Rect,
    target: Option<RowTarget>,
    interactive: bool,
) {
    let look = app.look();
    app.conversation.borrow_mut().header_hits.clear();
    app.conversation.borrow_mut().send_now_hit = None;
    app.conversation.borrow_mut().jump_hit = None;
    app.conversation.borrow_mut().response_area = None;
    app.conversation.borrow_mut().painted_answers.clear();
    app.kept_replies.invalidate_hits();
    let row = target
        .as_ref()
        .and_then(|target| app.target_row(target))
        .filter(|row| row["id"].as_str().is_some());
    let (Some(target), Some(row)) = (target, row) else {
        app.conversation.borrow_mut().active = None;
        strip::paint_left(
            frame.buffer_mut(),
            area,
            Line::styled(
                "Select an agent to read its response.",
                look.role(Role::Dim),
            ),
        );
        return;
    };
    let identity = (
        app.view.as_ref().and_then(|view| view.me_id.clone()),
        row["id"].as_str().unwrap().to_owned(),
    );
    let input_height = interactive
        .then(|| app.conversation_input_area())
        .flatten()
        .map_or(0, |pane| {
            super::view::waiting::input_lines(
                app,
                pane,
                crate::board::input_field::padded(frame.area().height),
            )
            .min(usize::from(area.height)) as u16
        });
    let area = if input_height > 0 {
        app.input_band.set(Some(Rect::new(
            area.x,
            area.bottom() - input_height,
            area.width,
            input_height,
        )));
        Rect {
            height: area.height - input_height,
            ..area
        }
    } else {
        area
    };
    // Chrome replaces the former first header row; keep the existing metadata
    // admission and compact total header budget over the held response area.
    let full = area.height >= 20 && area.width >= 60;
    let header_limit = if area.height < 12 { 4u16 } else { u16::MAX };
    let inside = super::pane_chrome::paint(
        frame,
        app,
        area,
        Pane::Replies,
        &format!(
            "Conversation · {}",
            row["name"].as_str().unwrap_or("unknown agent")
        ),
    );
    let header_limit = header_limit.saturating_sub(inside.y.saturating_sub(area.y));
    let area = inside;
    // Effective bindings depend on logical conversation placement. Acquire them
    // before mutably borrowing the response sessions that own that placement.
    let bindings = if interactive {
        app.bindings()
    } else {
        Default::default()
    };
    let link = link_preview(app, row, &bindings).map(|preview| {
        Line::styled(
            super::view::fit(&preview.value, usize::from(area.width)),
            look.role(Role::Muted),
        )
    });
    // One activity-first label feeds both the header and the conversation
    // status; a target without a member row keeps its task state.
    let tree = app.workspace_rows();
    let tree_row = tree
        .get(app.selected)
        .filter(|row| RowTarget::Workspace(row.target.clone()) == target);
    let refresh = app.conversation_refresh(&target);
    let mut state = app.conversation.borrow_mut();
    let switched = state.active.as_ref() != Some(&identity);
    let screen_mode = state.screen_mode;
    state.active = Some(identity.clone());
    let send_now_pending = state.send_now_pending.clone();
    let mut send_now_hit = None;
    let session = state.sessions.entry(identity.clone()).or_default();
    let spinner = session.refresh_spinner(
        app,
        refresh == Refresh::Retained,
        outgoing::motion_allowed(app, &target),
    );
    let state_words = if refresh == Refresh::Current {
        session.observe_context(app, &target, row)
    } else {
        sanitize(row["state"].as_str().unwrap_or("unknown"))
    };
    let values = tree_row
        .zip(app.workspace_snapshot())
        .map(|(row, snapshot)| super::overview::monitor::values(app, snapshot, row));
    let squad = app
        .target_squad(&target)
        .filter(|name| !name.is_empty())
        .unwrap_or_else(|| "Common pool".into());
    let role = match &target {
        RowTarget::Lead { .. } => "lead",
        _ if tree_row.is_some_and(|row| row.lead) => "lead",
        _ => "member",
    };
    let observed = app.references.agents.get(row["id"].as_str().unwrap());
    let runtime = observed
        .and_then(|agent| agent.runtime.as_deref())
        .or_else(|| observed.filter(|agent| agent.basic).map(|_| "basic"))
        .unwrap_or("–");
    let model = observed
        .and_then(|agent| agent.model.as_deref())
        .or_else(|| row["fields"]["model"].as_str())
        .unwrap_or("–");
    let room = match &target {
        RowTarget::Workspace(super::workspace::OpsTarget::Member { room_id, .. }) => {
            room_id.as_deref()
        }
        _ => None,
    };
    use super::overview::cron_counts::{self, CronCountScope};
    let count = app.cron.counts.count(CronCountScope::Owner {
        id: row["id"].as_str().unwrap(),
        room,
    });
    let timers = cron_counts::label(count, app.glyphs);
    let timer_text = format!(" · {timers}");
    let runtime_width =
        usize::from(area.width).saturating_sub(if full { 0 } else { timer_text.width() });
    let runtime_text = super::view::fit(
        &format!("{} · {}", sanitize(runtime), sanitize(model)),
        runtime_width,
    );
    let usage = values
        .as_ref()
        .filter(|values| values.tokens.is_some())
        .zip(tree_row)
        .map_or_else(
            || "unknown".into(),
            |(values, row)| {
                values.text(
                    super::overview::columns::Column::TokensPerHour,
                    row,
                    app.glyphs,
                )
            },
        );
    let prefix = if full {
        format!("{usage} tok/h · ")
    } else {
        String::new()
    };
    let chip_budget = usize::from(area.width)
        .saturating_sub(prefix.width() + if full { timer_text.width() } else { 0 });
    let mut chips = super::row_chips::of(&app.labels, row, crate::status::now_ms());
    chips.truncate(super::row_chips::prefix(&chips, chip_budget));
    let rule = |title: String, role| {
        let text = if title.width() + 2 <= usize::from(area.width) {
            format!(
                "{title} {}",
                "─".repeat(usize::from(area.width) - title.width() - 1)
            )
        } else {
            title
        };
        Line::styled(text, look.role(role))
    };
    let runtime_known = runtime != "–" || model != "–";
    let kept_count = if app.kept_replies.member_id.as_deref() == Some(identity.1.as_str()) {
        app.kept_replies.items.len()
    } else {
        0
    };
    let base_text = format!("{state_words} · {} · {role}", sanitize(&squad));
    let kept_suffix = (kept_count > 0)
        .then(|| format!("{} {kept_count} kept", Mark::KeepReply.glyph(app.glyphs)));
    let full_text = match kept_suffix.as_deref() {
        Some(kept) => format!("{base_text} · {kept}"),
        None => base_text.clone(),
    };
    let fitted = if !full && !runtime_known {
        super::view::fit(
            &full_text,
            usize::from(area.width).saturating_sub(timer_text.width()),
        )
    } else {
        full_text.clone()
    };
    let mut state_spans = if let Some(kept) = kept_suffix.as_deref()
        && fitted == full_text
    {
        vec![
            Span::styled(base_text, look.role(Role::Muted)),
            Span::styled(" · ", look.role(Role::Dim)),
            Span::styled(kept.to_owned(), look.role(Role::Waiting)),
        ]
    } else {
        vec![Span::styled(fitted, look.role(Role::Muted))]
    };
    let state_width: usize = state_spans.iter().map(Span::width).sum();
    if !full && !runtime_known {
        let used = state_spans.iter().map(Span::width).sum::<usize>();
        state_spans.push(Span::raw(" ".repeat(
            usize::from(area.width).saturating_sub(used + timer_text.width()),
        )));
        state_spans.push(Span::styled(timer_text.clone(), look.role(Role::Muted)));
    }
    let mut header = Vec::new();
    let state_row = header.len();
    header.push(Line::from(state_spans));
    let runtime_row = runtime_known.then_some(header.len());
    if runtime_known {
        header.push(Line::from(vec![
            Span::styled(runtime_text.clone(), look.role(Role::Accent)),
            Span::styled(
                if full {
                    String::new()
                } else {
                    timer_text.clone()
                },
                look.role(Role::Muted),
            ),
        ]));
    }
    let savings = app.digest_savings(row["id"].as_str());
    let mut savings_inline = false;
    // (header row, x, width) of each painted caption line, for clicks.
    let mut savings_rows: Vec<(usize, usize, usize)> = Vec::new();
    let chip_row = (full || !chips.is_empty()).then_some(header.len());
    if full || !chips.is_empty() {
        let mut spans = vec![Span::styled(prefix.clone(), look.role(Role::Muted))];
        spans.extend(
            chips
                .iter()
                .map(|chip| Span::styled(chip.text.clone(), look.role(chip.role))),
        );
        if full {
            if chips.is_empty() && "Digest unknown".width() <= chip_budget {
                spans.push(Span::styled("Digest unknown", look.role(Role::Dim)));
            }
            let used: usize = spans.iter().map(Span::width).sum();
            let room = usize::from(area.width).saturating_sub(used + timer_text.width() + 3);
            let caption = app.savings_caption(&savings, room);
            if caption.width() <= room {
                savings_rows.push((header.len(), used + " · ".width(), caption.width()));
                spans.push(Span::styled(format!(" · {caption}"), look.role(Role::Dim)));
                savings_inline = true;
            }
            let used: usize = spans.iter().map(Span::width).sum();
            spans.push(Span::raw(" ".repeat(
                usize::from(area.width).saturating_sub(used + timer_text.width()),
            )));
            spans.push(Span::styled(timer_text.clone(), look.role(Role::Muted)));
        }
        header.push(Line::from(spans));
    }
    let controls_row = (interactive && full && tree_row.is_some()).then_some(header.len());
    if controls_row.is_some() {
        header.push(Line::default());
    }
    let host_action = bindings
        .get(crate::config::HOST_ACTION_KEY)
        .filter(|action| {
            matches!(
                action.verb,
                crate::action::Verb::Jump | crate::action::Verb::Run
            )
        })
        .map(|action| (crate::config::HOST_ACTION_KEY, action))
        .or_else(|| {
            bindings
                .iter()
                .find(|(_, action)| action.verb == crate::action::Verb::Jump)
                .map(|(key, action)| (key.as_str(), action))
        });
    let host = match host_action {
        Some((key, action)) if action.verb == crate::action::Verb::Jump => {
            let host_name = row["pane"]["location"]["host"]
                .as_str()
                .unwrap_or("unknown");
            let action = if app.driver == crate::config::KeyDriver::Hosted {
                format!("{key} conversation")
            } else {
                super::overview::actions::host(row, app.driver).map_or_else(
                    |reason| format!("{key} unavailable: {reason}"),
                    |_| format!("{key} host"),
                )
            };
            format!("Host: {host_name} · {action}")
        }
        action => {
            let host_name = row["pane"]["location"]["host"]
                .as_str()
                .unwrap_or("unknown");
            action.map_or_else(
                || format!("Host: {host_name}"),
                |(key, action)| format!("Host: {host_name} · {key} {}", action.description()),
            )
        }
    };
    header.push(Line::styled(
        super::view::fit(&sanitize(&host), usize::from(area.width)),
        look.role(Role::Muted),
    ));
    if let Some(link) = link {
        header.push(link);
    }
    if !savings_inline {
        let caption = app.savings_caption(&savings, usize::from(area.width));
        for line in super::notes::wrap(&caption, usize::from(area.width)) {
            savings_rows.push((header.len(), 0, line.width()));
            header.push(Line::styled(line, look.role(Role::Dim)));
        }
    }
    let flow = if session.change == Change::NewOutput {
        "new output · End resumes follow"
    } else if session.change == Change::Unavailable {
        "source unavailable · retained for reading"
    } else if session.follow {
        "following"
    } else {
        "reading · End resumes follow"
    };
    header.push(if screen_mode {
        rule(
            session.screen_title(usize::from(area.width), crate::status::now_ms()),
            Role::Dim,
        )
    } else {
        rule(
            format!(
                "Response · {flow}{}",
                spinner.map_or(String::new(), |glyph| format!(" · {glyph}"))
            ),
            if session.change != Change::Current {
                Role::Waiting
            } else {
                Role::Dim
            },
        )
    });
    // Keep a response viewport even when an input band or low terminal leaves
    // little vertical room. No decorative blank rows consume that budget.
    let header_height = area
        .height
        .saturating_sub(3)
        .max(1)
        .min(area.height)
        .min(header.len() as u16)
        .min(header_limit);
    let retained_prefix = usize::from(header_height)
        .saturating_sub(usize::from(usize::from(header_height) < header.len()));
    let controls_row = controls_row.filter(|index| *index < retained_prefix);
    let timer_row = if full {
        chip_row
    } else {
        Some(runtime_row.unwrap_or(state_row))
    };
    let retained_timer = timer_row.is_some_and(|row| row < retained_prefix);
    let retained_chip = !chips.is_empty() && chip_row.is_some_and(|row| row < retained_prefix);
    if header_height >= 2 && usize::from(header_height) < header.len() {
        let response = header.pop().unwrap();
        header.truncate(usize::from(header_height) - 1);
        header.push(response);
    }
    let mut painted_controls = Vec::new();
    for (index, line) in header
        .into_iter()
        .take(usize::from(header_height))
        .enumerate()
    {
        if interactive && index < retained_prefix {
            for &(_, x, width) in savings_rows.iter().filter(|(row, ..)| *row == index) {
                if x < usize::from(area.width) {
                    app.savings_hit(
                        area.x + x as u16,
                        area.y + index as u16,
                        width,
                        area.width - x as u16,
                    );
                }
            }
        }
        if retained_chip && Some(index) == chip_row {
            if super::row_chips::clock(&app.labels, row, crate::status::now_ms()).is_some() {
                app.frame_clocks
                    .borrow_mut()
                    .push(super::view::ClockSurface::Labels {
                        target: target.clone(),
                        width: chip_budget,
                    });
            }
            let mut x = 0;
            for span in &line.spans {
                let width = span.width();
                if interactive
                    && super::row_chips::offers_choice(&span.content)
                    && x + width <= usize::from(area.width)
                {
                    app.chip_hits.borrow_mut().push((
                        Rect::new(area.x + x as u16, area.y + index as u16, width as u16, 1),
                        app.selected,
                    ));
                }
                x += width;
            }
        }
        if Some(index) == controls_row
            && let RowTarget::Workspace(_) = &target
        {
            let controls = super::buttons::paint(
                app,
                frame.buffer_mut(),
                Rect::new(area.x, area.y + index as u16, area.width, 1),
                &[
                    super::buttons::Button::secondary("Details"),
                    super::buttons::Button::secondary("Links"),
                ],
                tmt_cli_style::grid::Align::Left,
                None,
            );
            for area in controls.into_iter().flatten() {
                painted_controls.push(HeaderHit {
                    area,
                    target: target.clone(),
                });
            }
        }
        if interactive
            && retained_timer
            && Some(index) == timer_row
            && (if full {
                prefix.width()
            } else {
                if runtime_known {
                    runtime_text.width()
                } else {
                    state_width
                }
            }) + timer_text.width()
                <= usize::from(area.width)
            && let RowTarget::Workspace(target) = &target
            && let super::workspace::OpsTarget::Member { identity_id, .. } = target
        {
            app.cron_scope_hits.borrow_mut().push(super::app::TimerHit {
                area: Rect::new(
                    area.right() - timers.width() as u16,
                    area.y + index as u16,
                    timers.width() as u16,
                    1,
                ),
                target: target.clone(),
                room: room.map(str::to_owned),
                owner: Some(identity_id.clone()),
            });
        }
        strip::paint_left(
            frame.buffer_mut(),
            Rect::new(area.x, area.y + index as u16, area.width, 1),
            line,
        );
    }
    let body = Rect::new(
        area.x,
        area.y + header_height,
        area.width,
        area.height - header_height,
    );
    if body.is_empty() {
        return;
    }
    let position = (input_height > 0 && body.height > 1)
        .then(|| Rect::new(body.x, body.bottom() - 1, body.width, 1));
    let body = Rect {
        height: body.height - u16::from(position.is_some()),
        ..body
    };
    if screen_mode {
        if switched {
            session.screen_pin = true;
        }
        screen::paint(frame, app, session, body, look);
        state.response_area = None;
        state.header_hits = painted_controls;
        return;
    }
    if refresh == Refresh::Loading {
        loading(frame, app, body);
        state.header_hits = painted_controls;
        return;
    }
    let body = paint_kept_replies(frame, app, body, &identity.1, look, interactive);
    // Acquisition stays held, but a local send/outcome must update that held session.
    // `prepare` clears stale, so repeat Retained paints reuse the same mapped text.
    let rebuilt = (refresh == Refresh::Current
        || session.needs_outgoing_prepare()
        || session.stale && !session.talk_runs.is_empty())
        && session.prepare_app(usize::from(body.width), look, app);
    let mapped = &session.rendered.as_ref().unwrap().mapped;
    let previous = app.scrolls.offset(Pane::Replies);
    if session.follow {
        app.scrolls.restore([(Pane::Replies, mapped.lines.len())]);
    } else if switched || rebuilt {
        app.scrolls.restore([(
            Pane::Replies,
            session
                .anchor
                .visual(&session.rendered.as_ref().unwrap().anchor_sources)
                .unwrap_or_default(),
        )]);
    }
    let keepable = &session.rendered.as_ref().unwrap().keepable;
    // A kept-reply jump owns the highlight; otherwise the hovered reply lights up.
    let hovered = hovered_keepable(app, keepable);
    let highlight = session
        .kept_highlight(app)
        .or_else(|| hovered.map(|reply| reply.rows.clone()));
    let (offset, shown) = app.scrolls.show_with(
        frame,
        Pane::Replies,
        body,
        &mapped.lines,
        look,
        |index, line| {
            session.kept_line(
                mapped.sources[index],
                line,
                highlight.as_ref(),
                body.width,
                look,
            )
        },
    );
    if interactive {
        let hits = keep_hits(
            frame,
            app,
            keepable,
            hovered.map(|reply| reply.key.as_str()),
            body,
            offset..offset.saturating_add(shown).min(mapped.lines.len()),
            look,
        );
        *app.kept_replies.keep_hits.borrow_mut() = hits;
        super::member_links::paint_hits(
            frame,
            app,
            body,
            offset,
            shown,
            &mapped.mentions,
            super::member_links::Paint {
                reader: true,
                role: Role::Text,
                transcript: Some(&identity),
            },
        );
    }
    if let Some(position) = position {
        let visible = shown.min(mapped.lines.len().saturating_sub(offset));
        let chip = session.send_now_request().map(|request| {
            send_now_chip(
                frame,
                app,
                position,
                request,
                send_now_pending.as_deref(),
                row["name"].as_str().unwrap_or("agent"),
                SEND_NOW_KEEPS_PAGE_RANGE,
            )
        });
        let position = Rect {
            width: position
                .width
                .saturating_sub(chip.as_ref().map_or(0, |chip| chip.0)),
            ..position
        };
        send_now_hit = chip.and_then(|chip| chip.1);
        strip::paint_left(
            frame.buffer_mut(),
            position,
            Line::styled(
                format!(
                    "{}–{} / {}  ·  select text to copy",
                    if visible == 0 { 0 } else { offset + 1 },
                    offset + visible,
                    mapped.lines.len()
                ),
                look.role(Role::Dim),
            ),
        );
    }
    for index in offset..offset.saturating_add(shown).min(mapped.lines.len()) {
        session.admit_feedback_clock(app, mapped.sources[index]);
    }
    let painted_answers = session.painted_answers(
        app,
        row["id"].as_str().unwrap(),
        offset..offset.saturating_add(shown).min(mapped.lines.len()),
    );
    if switched || rebuilt || previous != offset {
        session.anchor.select_visual(
            &session.rendered.as_ref().unwrap().anchor_text,
            &session.rendered.as_ref().unwrap().anchor_sources,
            offset,
        );
    }
    if let Some(picker) = app.kept_replies.picker.as_ref()
        && Some(picker.member_id.as_str()) == row["id"].as_str()
    {
        super::kept_replies::keep_picker::paint(frame, picker, body, look, app.glyphs);
    }
    state.painted_answers = painted_answers;
    state.response_area = Some(body);
    state.header_hits = painted_controls;
    state.send_now_hit = send_now_hit;
}

/// The reply under the pointer, while it can still be kept.
fn hovered_keepable<'a>(app: &App, keepable: &'a [Keepable]) -> Option<&'a Keepable> {
    let key = app.kept_replies.hover.as_deref()?;
    keepable
        .iter()
        .find(|reply| reply.key == key && !reply.kept)
}

/// Where the pointer can keep a painted reply, and the hovered reply's `⚑ keep` button on its
/// header, just left of the time. A narrow header shows `⚑`; one with no room shows none.
fn keep_hits(
    frame: &mut Frame,
    app: &App,
    keepable: &[Keepable],
    hovered: Option<&str>,
    body: Rect,
    visible: std::ops::Range<usize>,
    look: Look,
) -> Vec<super::kept_replies::KeepHit> {
    if !app.keep_message_capable() {
        return Vec::new();
    }
    let mark = Mark::KeepReply.glyph(app.glyphs);
    let keep_label = format!("{mark} keep");
    let mut hits = Vec::new();
    for reply in keepable.iter().filter(|reply| !reply.kept) {
        let start = reply.rows.start.max(visible.start);
        let end = reply.rows.end.min(visible.end);
        if start >= end {
            continue;
        }
        let y = body.y + u16::try_from(start - visible.start).unwrap_or(u16::MAX);
        let rows = Rect::new(
            body.x,
            y,
            body.width,
            u16::try_from(end - start).unwrap_or(u16::MAX),
        );
        // The label, a cell before the time, and a cell after the names.
        let label = if reply.free >= 6 + 2 {
            Some(keep_label.as_str())
        } else if reply.free >= 3 {
            Some(mark)
        } else {
            None
        };
        let button = label
            .filter(|_| visible.contains(&reply.rows.start))
            .and_then(|label| {
                let width = u16::try_from(unicode_width::UnicodeWidthStr::width(label)).ok()?;
                let end = u16::try_from(reply.button_end).ok()?.checked_sub(1)?;
                let x = body.x + end.checked_sub(width)?;
                let area = Rect::new(x, y, width, 1).intersection(body);
                (area.width == width).then_some((area, label))
            });
        if hovered == Some(reply.key.as_str())
            && let Some((area, label)) = button
        {
            let style = look.role(Role::Selection).patch(look.role(Role::Keycap));
            frame.buffer_mut().set_string(area.x, area.y, label, style);
        }
        hits.push(super::kept_replies::KeepHit {
            rows,
            button: button.map(|(area, _)| area),
            key: reply.key.clone(),
        });
    }
    hits
}

/// The Send now chip, right-aligned on a conversation's footer row. It names the agent it acts
/// on and falls back to the bare words on a narrow row; with no room for either it is not
/// painted; `keep` cells at the left stay for the footer's own text. Returns the cells it takes (one spare beside it) and, unless a send-now is already
/// running for this request, where it can be pressed.
fn send_now_chip(
    frame: &mut Frame,
    app: &App,
    footer: Rect,
    request: &str,
    pending: Option<&str>,
    name: &str,
    keep: u16,
) -> (u16, Option<SendNowHit>) {
    let busy = pending == Some(request);
    let name = sanitize(name);
    let labels = if busy {
        vec!["Sending now…".to_owned()]
    } else {
        vec![format!("Send now · {name}"), "Send now".to_owned()]
    };
    // A chip is its label and a cell of padding either side; keep the page range readable.
    let room = footer.width.saturating_sub(keep);
    let Some(label) = labels.iter().find(|label| label.width() as u16 + 2 <= room) else {
        return (0, None);
    };
    let painted = super::buttons::paint(
        app,
        frame.buffer_mut(),
        footer,
        &[super::buttons::Button::secondary(label).enabled(!busy)],
        tmt_cli_style::grid::Align::Right,
        None,
    )[0];
    let Some(area) = painted else {
        return (0, None);
    };
    let hit = (!busy && app.button_owner_is_active(None)).then(|| SendNowHit {
        area,
        request: request.to_owned(),
        to: name,
    });
    (area.width + 1, hit)
}

/// Cells of the transcript footer's page range kept when the chip shares its row.
const SEND_NOW_KEEPS_PAGE_RANGE: u16 = 14;

#[cfg(test)]
pub(in crate::board) mod tests;
