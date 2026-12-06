//! Rendering over Core's committed stream. Legacy observations keep their own order and identity.
use super::*;
use crate::board::{
    exchange_view, home_leads, recent_responses::timeline as model, unread::BodyKind,
};
use std::{collections::HashSet, ops::Range};

mod legacy;
mod terminal_send;

/// A known source clock is presentation only; it never orders committed entries.
pub(super) fn entry_stamp(label: &str, at_ms: Option<u64>) -> String {
    let Some(at_ms) = at_ms else {
        return label.to_owned();
    };
    let age = exchange::age_stamp(&crate::requests::age(crate::status::now_ms(), at_ms));
    if label.is_empty() {
        age
    } else {
        format!("{label} · {age}")
    }
}

pub(super) struct BodySpan {
    pub range: Range<usize>,
    /// None is a legacy source, resolved by the existing source-bound reader.
    /// Some(empty) is a Core body with no published acknowledgment keys.
    pub acknowledgements: Option<Vec<model::Acknowledgement>>,
    pub kind: BodyKind,
    pub source: Option<home_leads::MessageKey>,
    pub legacy: Option<(String, u64)>,
}

struct Paint<'a> {
    width: usize,
    look: Look,
    glyphs: tmt_cli_style::Glyphs,
    read_only: bool,
    inventory: &'a crate::board::inventory::Inventory,
    work: Option<&'a crate::board::work_references::References>,
    lines: Vec<Line<'static>>,
    mentions: Vec<Vec<crate::board::member_links::Link>>,
    anchors: Vec<String>,
    copy: copy::Map,
    notes: note_source::Map,
    bodies: Vec<BodySpan>,
    inputs: Vec<String>,
    /// Ids of the committed entries painted, whatever their kind.
    entries: Vec<String>,
    originals: std::collections::HashMap<String, Range<usize>>,
    feedback: Vec<(Range<usize>, u64)>,
    keepable: Vec<super::Keepable>,
    pane_start: Option<usize>,
    next_mention: usize,
}
impl<'a> Paint<'a> {
    fn new(
        width: usize,
        look: Look,
        glyphs: tmt_cli_style::Glyphs,
        inventory: &'a crate::board::inventory::Inventory,
        work: Option<&'a crate::board::work_references::References>,
    ) -> Self {
        Self {
            width,
            look,
            glyphs,
            read_only: false,
            inventory,
            work,
            lines: Vec::new(),
            mentions: Vec::new(),
            anchors: Vec::new(),
            copy: Default::default(),
            notes: Default::default(),
            bodies: Vec::new(),
            inputs: Vec::new(),
            entries: Vec::new(),
            originals: Default::default(),
            feedback: Vec::new(),
            keepable: Vec::new(),
            pane_start: None,
            next_mention: 0,
        }
    }
    fn line(
        &mut self,
        line: Line<'static>,
        links: Vec<crate::board::member_links::Link>,
        at: Option<copy::At>,
        note: &note_source::Source,
        anchor: Option<String>,
    ) {
        let row = self.lines.len();
        let source = self.notes.add(note.clone());
        self.notes.row(row, source);
        self.copy
            .rows
            .push(copy::Row::new(at, line.to_string(), &links));
        self.anchors
            .push(anchor.unwrap_or_else(|| line.to_string()));
        self.lines.push(line);
        self.mentions.push(links);
    }
    fn caption(&mut self, text: &str) {
        for line in markdown::wrap_styled(
            Line::styled(text.to_owned(), self.look.role(Role::Muted)),
            self.width.saturating_sub(exchange_view::BODY_INDENT).max(1),
        ) {
            self.line(
                exchange_view::body(line, self.look),
                Vec::new(),
                None,
                &note_source::Source::Unavailable,
                None,
            );
        }
    }
    fn notice(&mut self, text: &str) {
        for mut line in markdown::wrap_styled(
            Line::styled(text.to_owned(), self.look.role(Role::Muted)),
            self.width.saturating_sub(1).max(1),
        ) {
            line.spans.insert(0, Span::raw(" "));
            self.line(
                line,
                Vec::new(),
                None,
                &note_source::Source::Unavailable,
                None,
            );
        }
    }
    fn separate(&mut self) {
        if !self.lines.is_empty() {
            self.line(
                Line::default(),
                Vec::new(),
                None,
                &note_source::Source::Unavailable,
                None,
            );
        }
    }
    fn header(
        &mut self,
        sender: exchange_view::Sender<'_>,
        recipient: &str,
        stamp: &str,
        muted: bool,
        anchor: String,
    ) {
        self.header_with_mark(sender, recipient, stamp, muted, None, anchor);
    }

    fn header_with_mark(
        &mut self,
        sender: exchange_view::Sender<'_>,
        recipient: &str,
        stamp: &str,
        muted: bool,
        mark: Option<crate::board::kept_replies::KeepReplyMark>,
        anchor: String,
    ) {
        use crate::board::kept_replies::KeepReplyMark;
        let show_mark = matches!(
            mark,
            Some(KeepReplyMark::Pending | KeepReplyMark::Kept | KeepReplyMark::NotKept)
        );
        let mut line = exchange_view::header(
            sender,
            recipient,
            stamp,
            self.read_only,
            if show_mark {
                self.width.saturating_sub(2)
            } else {
                self.width
            },
            self.look,
        );
        if show_mark {
            let at = usize::from(
                line.spans
                    .first()
                    .is_some_and(|span| span.content.as_ref() == " "),
            );
            let role = if matches!(mark, Some(KeepReplyMark::NotKept)) {
                Role::Dim
            } else {
                Role::Accent
            };
            let mark = tmt_cli_style::mark::Mark::KeepReply.glyph(self.glyphs);
            line.spans
                .insert(at, Span::styled(format!("{mark} "), self.look.role(role)));
        }
        if muted {
            mute(&mut line, self.look);
        }
        self.line(
            line,
            Vec::new(),
            None,
            &note_source::Source::Unavailable,
            Some(anchor),
        );
    }
    fn fence_strip(&mut self, fence: markdown::Fence) {
        let width = self.width.saturating_sub(exchange_view::BODY_INDENT).max(1);
        let Some((spans, links)) = build_fence_strip(
            fence,
            width,
            exchange_view::BODY_INDENT,
            self.look,
            !self.read_only,
        ) else {
            return;
        };
        self.line(
            exchange_view::body(Line::from(spans), self.look),
            links,
            None,
            &note_source::Source::Unavailable,
            Some("code block controls".into()),
        );
        let row = self.copy.rows.last_mut().unwrap();
        row.chrome = true;
        row.shown.clear();
    }

    fn body(&mut self, text: &str, muted: bool, note: note_source::Source) -> Range<usize> {
        let mapped = markdown::render_conversation(
            text,
            self.width.saturating_sub(exchange_view::BODY_INDENT).max(1),
            self.look,
            Some(self.inventory),
            self.work,
        );
        let text = sanitize(text);
        let message = self.copy.messages.len();
        self.copy.messages.push(text);
        let start = self.lines.len();
        let base = self.next_mention;
        self.next_mention += mapped
            .mentions
            .iter()
            .flatten()
            .map(|link| link.occurrence + 1)
            .max()
            .unwrap_or(0);
        let mut code_origins = mapped.code_origins.into_iter().peekable();
        let mut fences = mapped.fences.into_iter().peekable();
        for (index, ((line, mut links), source)) in mapped
            .lines
            .into_iter()
            .zip(mapped.mentions)
            .zip(mapped.sources)
            .enumerate()
        {
            if let Some((_, fence)) = fences.next_if(|(row, _)| *row == index) {
                self.fence_strip(fence);
            }
            let shown = line.to_string();
            let mut line = exchange_view::body(line, self.look);
            if muted {
                mute(&mut line, self.look);
            }
            for link in &mut links {
                link.column += exchange_view::BODY_INDENT;
                link.occurrence += base;
            }
            self.line(
                line,
                links,
                Some(copy::At {
                    message,
                    line: source,
                }),
                &note,
                None,
            );
            let copy_row = self.copy.rows.last_mut().unwrap();
            copy_row.shown = shown;
            copy_row.code_origin = code_origins
                .next_if(|(row, _)| *row == index)
                .map(|(_, origin)| origin);
        }
        start..self.lines.len()
    }
    fn truncated(&mut self, truncated: bool) {
        if truncated {
            self.caption(&format!(
                "{} answer truncated · full text in the agent's pane",
                tmt_cli_style::mark::Mark::Warning.glyph(self.glyphs)
            ));
        }
    }
    fn original(&mut self, key: &str, start: usize) {
        self.originals
            .entry(key.to_owned())
            .or_insert(start..self.lines.len());
    }
    fn finish(self) -> transcript::RenderedTranscript {
        let count = self.lines.len();
        transcript::RenderedTranscript {
            pane_start: self.pane_start,
            mapped: Mapped {
                lines: self.lines,
                sources: (0..count).collect(),
                mentions: self.mentions,
                code_origins: Vec::new(),
                fences: Vec::new(),
            },
            anchor_text: self.anchors.join("\n"),
            timeline_spans: self.bodies,
            timeline_inputs: self.inputs,
            timeline_entries: self.entries,
            originals: self.originals,
            feedback: self.feedback,
            keepable: self.keepable,
            copy: self.copy,
            note_sources: self.notes,
        }
    }
}
/// For each position, the first known clock at or after it. One pass from the end;
/// an unknown clock stays unknown when nothing after it has one.
fn next_known(times: &[Option<u64>]) -> Vec<Option<u64>> {
    let mut next = None;
    let mut known: Vec<_> = times
        .iter()
        .rev()
        .map(|time| {
            next = time.or(next);
            next
        })
        .collect();
    known.reverse();
    known
}
fn mute(line: &mut Line<'_>, look: Look) {
    line.style = line.style.patch(look.role(Role::Muted));
    for span in &mut line.spans {
        span.style = span.style.patch(look.role(Role::Muted));
    }
}

fn sender_name(sender: &model::Sender) -> &str {
    sender.name.as_deref().unwrap_or("unknown sender")
}

/// A partial key list cannot prove that the viewer is absent. Empty/partial
/// evidence falls back only to the explicit preceding input group in this batch.
fn attribution(
    entry: &model::Entry,
    inputs: &[model::Entry],
    viewer: Option<&str>,
    inventory: &crate::board::inventory::Inventory,
) -> Option<String> {
    let viewer = viewer?;
    if entry
        .acknowledgements
        .iter()
        .any(|key| key.identity == viewer)
    {
        return None;
    }
    if !entry.acknowledgements.is_empty() && !entry.acknowledgements_truncated {
        let mut ids = HashSet::new();
        let names = entry
            .acknowledgements
            .iter()
            .filter(|key| ids.insert(key.identity.as_str()))
            .map(|key| {
                inventory
                    .agents
                    .get(&key.identity)
                    .map(|agent| agent.name.as_str())
                    .or_else(|| {
                        inputs.iter().find_map(|entry| match &entry.kind {
                            model::Kind::Input(input)
                                if input.sender.identity.as_deref()
                                    == Some(key.identity.as_str()) =>
                            {
                                input.sender.name.as_deref()
                            }
                            _ => None,
                        })
                    })
                    .unwrap_or("unknown sender")
            })
            .collect::<Vec<_>>();
        return Some(format!("from {}", names.join(", ")));
    }
    if entry.batch.is_none() || inputs.is_empty() || inputs[0].batch != entry.batch {
        return None;
    }
    let senders = inputs
        .iter()
        .filter_map(|entry| match &entry.kind {
            model::Kind::Input(input) => Some(&input.sender),
            _ => None,
        })
        .collect::<Vec<_>>();
    if senders
        .iter()
        .any(|sender| sender.identity.as_deref() == Some(viewer))
    {
        return None;
    }
    let mut names = Vec::new();
    for sender in senders {
        let name = sender_name(sender);
        if !names.contains(&name) {
            names.push(name);
        }
    }
    (!names.is_empty()).then(|| format!("from {}", names.join(", ")))
}

/// Lift the shared outline into the transcript's scrollable row stream.
struct RunOutline {
    top: Line<'static>,
    bottom: Line<'static>,
    edge: Span<'static>,
    inner: usize,
}

impl RunOutline {
    const LEFT: usize = 1;
    const CONTENT_START: usize = Self::LEFT + 2;

    fn new(
        paint: &Paint<'_>,
        title: &str,
        status: &str,
        mark: Option<tmt_cli_style::mark::Mark>,
    ) -> Option<Self> {
        use ratatui::{buffer::Buffer, layout::Rect};
        use tmt_cli_style::{Glyphs, mark::Mark};
        use tmt_tui::components::{Outline, OutlineFrame};
        use unicode_width::UnicodeWidthStr;

        let width = paint.width.saturating_sub(Self::LEFT + 1);
        let inner = width.checked_sub(4)?;
        if inner == 0 {
            return None;
        }
        let fit = crate::board::view::fit;
        let ascii = paint.glyphs == Glyphs::Ascii;
        let dash = if ascii { "-" } else { "─" };
        let status = super::super::notes::single_line(status);
        let status = format!(" {} ", fit(&status, inner / 2).trim_end());
        let mut spans = vec![Span::raw(" ")];
        if let Some(mark) = mark {
            let glyph = if mark == Mark::Running && !ascii {
                crate::board::view::feedback_glyph(0, true)
            } else {
                mark.glyph(paint.glyphs)
            };
            let role = match mark {
                Mark::Done => Role::Working,
                Mark::Failed => Role::Blocked,
                _ => Role::Accent,
            };
            spans.push(Span::styled(format!("{glyph} "), paint.look.role(role)));
        }
        let text_space = (width - 2)
            .saturating_sub(spans.iter().map(Span::width).sum::<usize>() + status.width() + 1);
        spans.push(Span::raw(fit(title, text_space).trim_end().to_owned()));
        spans.push(Span::raw(" "));
        let fill = (width - 2)
            .saturating_sub(spans.iter().map(Span::width).sum::<usize>() + status.width());
        let border = paint.look.role(Role::Dim);
        spans.push(Span::styled(dash.repeat(fill), border));
        spans.push(Span::styled(status, paint.look.role(Role::Muted)));
        let area = Rect::new(0, 0, width as u16, 3);
        let mut buffer = Buffer::empty(area);
        Outline {
            title: Line::from(spans),
            title_style: paint.look.role(Role::Text),
            border,
        }
        .paint_noted(area, &mut buffer, OutlineFrame::Square, None, ascii);
        let edge = Span::styled(buffer[(0, 1)].symbol().to_owned(), border);
        let mut lines = crate::board::view::scene::lift(&buffer).into_iter();
        let top = lines.next().expect("outline top");
        let bottom = lines.nth(1).expect("outline bottom");
        Some(Self {
            top,
            bottom,
            edge,
            inner,
        })
    }

    fn line(
        &self,
        paint: &mut Paint<'_>,
        line: Line<'static>,
        links: Vec<crate::board::member_links::Link>,
        chrome: bool,
    ) {
        let mut spans = vec![Span::raw(" ".repeat(Self::LEFT))];
        spans.extend(line.spans);
        paint.line(
            Line::from(spans),
            links,
            None,
            &note_source::Source::Unavailable,
            None,
        );
        if chrome {
            let row = paint.copy.rows.last_mut().expect("outline row");
            row.chrome = true;
            row.shown.clear();
        }
    }

    fn body(
        &self,
        paint: &mut Paint<'_>,
        line: Line<'static>,
        links: Vec<crate::board::member_links::Link>,
        fill: ratatui::style::Style,
    ) {
        let padding = self.inner.saturating_sub(line.width());
        let mut spans = vec![self.edge.clone(), Span::raw(" ")];
        spans.extend(line.spans);
        spans.push(Span::styled(" ".repeat(padding), fill));
        spans.push(Span::raw(" "));
        spans.push(self.edge.clone());
        self.line(paint, Line::from(spans), links, false);
    }

    fn actions(
        &self,
        paint: &mut Paint<'_>,
        spans: &mut Vec<Span<'static>>,
        links: &mut Vec<crate::board::member_links::Link>,
    ) {
        if !spans.is_empty() {
            spans.pop();
            self.body(
                paint,
                Line::from(std::mem::take(spans)),
                std::mem::take(links),
                Default::default(),
            );
        }
    }
}

impl Session {
    pub(super) fn timeline_transcript(
        &self,
        width: usize,
        look: Look,
        glyphs: tmt_cli_style::Glyphs,
        inventory: &crate::board::inventory::Inventory,
        work: Option<&crate::board::work_references::References>,
    ) -> transcript::RenderedTranscript {
        let empty = match &self.pane_output {
            crate::board::recent_responses::Observation::Observed(page) => model::Page {
                coverage: page.coverage.clone(),
                capture: page.capture,
                ..Default::default()
            },
            _ => model::Page::default(),
        };
        let page = match &self.pane_output {
            crate::board::recent_responses::Observation::Observed(page) => {
                page.timeline.as_ref().unwrap_or(&empty)
            }
            _ => &empty,
        };
        let context = &self.transcript_context;
        let mut paint = Paint::new(width, look, glyphs, inventory, work);
        paint.read_only = context.read_only;
        if page.coverage.older_dropped
            && matches!(&self.pane_output, crate::board::recent_responses::Observation::Observed(held) if held.cursor().is_none())
        {
            paint.notice(&context.dropped_age.as_ref().map_or_else(
                || "○ older answers not kept".into(),
                |age| format!("○ older answers not kept · at or before {age}"),
            ));
        }
        if page.capture == Some(false) {
            paint.notice("◆ answers are not captured for this agent: run tmt setup");
        }
        if self.pane_failure == Some(AnswerFailure::Older) {
            paint.notice("✕ older answers unavailable · scroll up to retry");
        } else if context.enabled
            && (self.pane_failure.is_some()
                || matches!(
                    self.pane_output,
                    crate::board::recent_responses::Observation::Unavailable
                ))
        {
            paint.notice("Recent pane output unavailable");
        }
        // The send worker owns this bounded receipt window. Core may have
        // committed the input before its receipt returns; until then no identity
        // can safely link it to an optimistic local body.
        let pending = self.outgoing.iter().any(outgoing::Entry::pending);
        let mut local_pending_painted = false;
        let mut history = legacy::History::new(self, page);
        if let Some(activity) = &context.activity {
            for caption in &activity.captions {
                paint.notice(caption);
            }
        }
        // Only an own input after everything the frame already painted can be the
        // optimistic body's twin; an older page brings historical inputs before it.
        let last_painted = self.rendered.as_ref().and_then(|frame| {
            let painted: HashSet<&str> =
                frame.timeline_entries.iter().map(String::as_str).collect();
            page.entries
                .iter()
                .rposition(|entry| painted.contains(entry.id.as_str()))
        });
        let mut inputs: &[model::Entry] = &[];
        let mut painted_inputs = HashSet::new();
        let blocks = committed::blocks(&page.entries);
        let clocks = next_known(
            &blocks
                .iter()
                .map(|block| self.committed_time(block, page))
                .collect::<Vec<_>>(),
        );
        let mut runs = self.talk_runs.iter().peekable();
        for (index, block) in blocks.iter().enumerate() {
            let at = clocks[index].unwrap_or(u64::MAX);
            history.through(self, &mut paint, at, &painted_inputs);
            while clocks[index].is_some() && runs.peek().is_some_and(|card| card.started_ms < at) {
                self.timeline_run(&mut paint, runs.next().unwrap());
            }
            history.boundary();
            paint.separate();
            paint.pane_start.get_or_insert(paint.lines.len());
            match block {
                committed::Block::Inputs(range) => {
                    inputs = &page.entries[range.clone()];
                    let mut previous_sender: Option<&model::Sender> = None;
                    let mut previous_body: Option<&str> = None;
                    for (input_index, entry) in inputs.iter().enumerate() {
                        let model::Kind::Input(input) = &entry.kind else {
                            unreachable!()
                        };
                        let own = input
                            .sender
                            .identity
                            .as_deref()
                            .is_some_and(|sender| Some(sender) == context.viewer.as_deref());
                        let known = self.sent.iter().any(|send| send.request == input.request)
                            || self
                                .outgoing
                                .iter()
                                .any(|send| send.request() == Some(input.request.as_str()))
                            || self.rendered.as_ref().is_some_and(|frame| {
                                frame.timeline_inputs.contains(&input.request)
                            });
                        let trailing =
                            last_painted.is_none_or(|last| range.start + input_index > last);
                        if own && pending && !known && trailing {
                            if !local_pending_painted {
                                for send in self.outgoing.iter().filter(|send| send.pending()) {
                                    self.timeline_local(&mut paint, send);
                                }
                                local_pending_painted = true;
                            }
                            continue;
                        }
                        painted_inputs.insert(input.request.as_str());
                        paint.inputs.push(input.request.clone());
                        paint.entries.push(entry.id.clone());
                        if own
                            && self.outgoing.iter().any(|send| {
                                send.request() == Some(&input.request)
                                    && self.talk_run_represents(send)
                            })
                        {
                            previous_sender = None;
                            previous_body = None;
                            continue;
                        }
                        let sender = if own {
                            context.reader.clone()
                        } else {
                            format!("from {}", sender_name(&input.sender))
                        };
                        let same_sender = previous_sender.is_some_and(|previous| {
                            previous.identity.is_some()
                                && previous.identity == input.sender.identity
                        });
                        let mut start = paint.lines.len();
                        if !same_sender {
                            let who = if own {
                                exchange_view::Sender::You(&sender)
                            } else {
                                exchange_view::Sender::Agent(&sender)
                            };
                            let mark = own
                                .then(|| self.request_keep_reply_mark(&input.request))
                                .flatten();
                            paint.header_with_mark(
                                who,
                                &context.name,
                                &entry_stamp("", inputs[input_index..].iter().take_while(|entry| {
                                    matches!(&entry.kind, model::Kind::Input(next) if
                                        entry.id == inputs[input_index].id || input.sender.identity.is_some() && next.sender.identity == input.sender.identity)
                                }).find_map(|entry| match &entry.kind {
                                    model::Kind::Input(input) => self.input_time(&input.request), _ => None,
                                })),
                                !own,
                                mark,
                                format!("input {}", entry.id),
                            );
                        }
                        previous_sender = Some(&input.sender);
                        if let Some(body) = &input.body {
                            if same_sender
                                && previous_body.is_some_and(|previous| {
                                    previous.trim().contains("\n\n")
                                        || body.text.trim().contains("\n\n")
                                })
                            {
                                paint.separate();
                                start = paint.lines.len();
                            }
                            previous_body = Some(&body.text);
                            paint.body(
                                &body.text,
                                !own,
                                note_source::Source::Message {
                                    author: sender_name(&input.sender).into(),
                                    kind: "message",
                                    at_ms: None,
                                    reference: format!("request {}", input.request),
                                },
                            );
                            if body.truncated {
                                paint.caption(&format!(
                                    "{} input truncated · source not fully retained",
                                    tmt_cli_style::mark::Mark::Warning.glyph(paint.glyphs)
                                ));
                            }
                            paint.original(&input.request, start);
                        } else {
                            paint.caption("○ input text unavailable");
                        }
                        if input.uncertain {
                            paint.caption(&format!(
                                "{} delivery uncertain",
                                tmt_cli_style::mark::Mark::Warning.glyph(paint.glyphs)
                            ));
                        }
                    }
                    if let Some(last) = inputs.iter().rev().find_map(|entry| match &entry.kind {
                        model::Kind::Input(input) => Some(input),
                        _ => None,
                    }) {
                        if let Some(entry) = self
                            .outgoing
                            .iter()
                            .find(|entry| entry.request() == Some(last.request.as_str()))
                        {
                            self.timeline_status(&mut paint, entry);
                        } else if let Some(send) =
                            self.sent.iter().find(|send| send.request == last.request)
                        {
                            if let Some(label) = &send.message_state {
                                paint.caption(&exchange_view::feedback_label(label, paint.glyphs));
                            }
                            if matches!(
                                send.capture,
                                Some(crate::board::row_detail::Capture::NoAnswer)
                            ) {
                                paint.caption("No turn output was captured for this message.");
                            }
                        }
                    }
                }
                committed::Block::Final(index) | committed::Block::Reply(index) => {
                    let entry = &page.entries[*index];
                    paint.entries.push(entry.id.clone());
                    let attributed =
                        attribution(entry, inputs, context.viewer.as_deref(), inventory);
                    let muted = attributed.is_some();
                    let stamp = attributed.as_ref().map_or_else(
                        || "in turn".to_owned(),
                        |sender| format!("in turn · {sender}"),
                    );
                    let (text, truncated, at_ms, kind, request) = match &entry.kind {
                        model::Kind::Final {
                            response_id,
                            available,
                        } => {
                            if let Some(item) =
                                page.responses.get(response_id).filter(|_| *available)
                            {
                                (
                                    Some(item.text.as_str()),
                                    item.truncated,
                                    Some(item.ended_ms),
                                    BodyKind::Turn,
                                    None,
                                )
                            } else if let Some(capture) = self.timeline_capture(response_id) {
                                let crate::board::row_detail::Capture::Answered {
                                    text,
                                    truncated,
                                    ended_ms,
                                    ..
                                } = capture
                                else {
                                    unreachable!()
                                };
                                (
                                    Some(text.as_str()),
                                    *truncated,
                                    Some(*ended_ms),
                                    BodyKind::Turn,
                                    None,
                                )
                            } else {
                                (None, false, None, BodyKind::Turn, None)
                            }
                        }
                        model::Kind::Reply { request, body } => (
                            body.as_ref().map(|body| body.text.as_str()),
                            body.as_ref().is_some_and(|body| body.truncated),
                            self.finals
                                .iter()
                                .find(|reply| {
                                    reply
                                        .key
                                        .as_ref()
                                        .is_some_and(|key| key.request == *request)
                                })
                                .and_then(|reply| reply.at_ms),
                            BodyKind::Final,
                            Some(request),
                        ),
                        _ => unreachable!(),
                    };
                    let start = paint.lines.len();
                    // The key Core keeps this reply by: its request, or a terminal final.
                    let keep_key = match &entry.kind {
                        model::Kind::Final { response_id, .. } => response_id.as_str(),
                        _ => request.map_or("", String::as_str),
                    };
                    // Core keeps a final that answered the viewer's request by that request.
                    let kept = self.kept_keys.iter().any(|kept| {
                        kept == keep_key
                            || entry.acknowledgements.iter().any(|ack| {
                                &ack.request == kept
                                    && Some(ack.identity.as_str()) == context.viewer.as_deref()
                            })
                    });
                    paint.header_with_mark(
                        exchange_view::Sender::Agent(&context.name),
                        &context.reader,
                        &entry_stamp(&stamp, at_ms),
                        muted,
                        kept.then_some(crate::board::kept_replies::KeepReplyMark::Kept),
                        format!("reply {}", entry.id),
                    );
                    // Blank cells between the end of the names and the time span.
                    let free = {
                        let spans = &paint.lines[start].spans;
                        let mut cells = 0;
                        let mut names_end = 0;
                        for span in spans.iter().take(spans.len().saturating_sub(1)) {
                            let text = span.content.trim_end();
                            if !text.is_empty() {
                                names_end = cells + unicode_width::UnicodeWidthStr::width(text);
                            }
                            cells += span.width();
                        }
                        cells - names_end
                    };
                    let header_width = paint.lines[start].width();
                    if let Some(text) = text {
                        let source = request.filter(|_| !truncated).and_then(|request| {
                            self.finals
                                .iter()
                                .chain(self.local_finals())
                                .find(|reply| {
                                    reply.acquired
                                        && reply.source
                                        && reply.key.as_ref().is_some_and(|key| {
                                            key.request == *request
                                                && Some(key.sender.as_str())
                                                    == context.viewer.as_deref()
                                                && key.kind == home_leads::Kind::Reply
                                        })
                                })
                                .and_then(|reply| reply.key.clone())
                        });
                        let range = paint.body(
                            text,
                            muted,
                            note_source::Source::Message {
                                author: context.name.clone(),
                                kind: "reply",
                                at_ms,
                                reference: match &entry.kind {
                                    model::Kind::Final { response_id, .. } => {
                                        format!("response {response_id}")
                                    }
                                    _ => format!("request {}", request.unwrap()),
                                },
                            },
                        );
                        paint.bodies.push(BodySpan {
                            range,
                            acknowledgements: Some(entry.acknowledgements.clone()),
                            kind,
                            source,
                            legacy: None,
                        });
                        paint.truncated(truncated);
                        if let model::Kind::Final { response_id, .. } = &entry.kind {
                            paint.original(response_id, start);
                        }
                        // Only the viewer's own replies can be kept; one that answered
                        // someone else is muted and Core would refuse it.
                        if !muted && !keep_key.is_empty() {
                            let stamp_cells =
                                paint.lines[start].spans.last().map_or(0, Span::width);
                            paint.keepable.push(super::Keepable {
                                key: keep_key.to_owned(),
                                rows: start..paint.lines.len(),
                                button_end: header_width.saturating_sub(stamp_cells),
                                free,
                                at_ms,
                                excerpt: super::Keepable::excerpt(text),
                                kept,
                            });
                        }
                    } else {
                        paint.caption("○ reply text unavailable");
                    }
                }
                committed::Block::Failure(index) => {
                    paint.entries.push(page.entries[*index].id.clone());
                    paint.caption("✕ reply not captured · see the agent's pane")
                }
            }
        }
        history.finish(self, &mut paint);
        for card in runs {
            self.timeline_run(&mut paint, card);
        }
        // Sends not yet observed in the committed stream keep immediate local
        // feedback. A timeline input with the same request ID owns that body.
        let requests = page
            .entries
            .iter()
            .filter_map(|entry| match &entry.kind {
                model::Kind::Input(input) => Some(input.request.as_str()),
                _ => None,
            })
            .collect::<HashSet<_>>();
        for entry in self.outgoing.iter().filter(|entry| entry.pending()) {
            if local_pending_painted {
                continue;
            }
            if entry
                .request()
                .is_some_and(|request| requests.contains(request))
            {
                continue;
            }
            paint.separate();
            self.timeline_local(&mut paint, entry);
        }
        if paint.lines.is_empty() {
            match context.exchanges {
                transcript::Exchanges::Observed => paint.notice("(no response in loaded history)"),
                transcript::Exchanges::Failed => paint.notice("Exchange history unavailable"),
                transcript::Exchanges::Pending { loading: true } => {
                    paint.notice("Loading exchanges…")
                }
                transcript::Exchanges::Pending { loading: false } => paint.notice(""),
            }
        }
        paint.finish()
    }
    fn timeline_run(&self, paint: &mut Paint<'_>, card: &crate::board::standalone::TalkRunCard) {
        use crate::board::composer::RunVisibility;
        let visibility = match card.visibility {
            RunVisibility::Public => "! run",
            RunVisibility::Private => "!! run · only you",
        };
        let context = &self.transcript_context;
        paint.separate();
        paint.header(
            exchange_view::Sender::You(&context.reader),
            &context.name,
            &entry_stamp(visibility, Some(card.started_ms)),
            false,
            format!("run {}", card.id),
        );
        let first =
            super::super::notes::single_line(card.command.lines().next().unwrap_or_default());
        let more = card.command.lines().count().saturating_sub(1);
        let title = if more > 0 {
            format!("{first}  +{more} lines")
        } else {
            first
        };
        let Some(outline) = RunOutline::new(paint, &title, &card.status, card.mark) else {
            paint.caption(&format!("{title} · {}", card.status));
            return;
        };
        outline.line(paint, outline.top.clone(), Vec::new(), true);
        let start = if card.expanded {
            0
        } else {
            card.output.len().saturating_sub(3)
        };
        let output_style = paint
            .look
            .role(Role::Code)
            .patch(paint.look.role(Role::Track));
        for line in &card.output[start..] {
            let line = super::super::notes::sanitize(line);
            for line in markdown::wrap_styled(Line::styled(line, output_style), outline.inner) {
                outline.body(paint, line, Vec::new(), output_style);
            }
        }
        if !card.delivery.is_empty() {
            let role = if card.delivery.starts_with("✓ ") {
                Role::Working
            } else {
                Role::Muted
            };
            let delivery = Line::styled(card.delivery.clone(), paint.look.role(role));
            for line in markdown::wrap_styled(delivery, outline.inner) {
                outline.body(paint, line, Vec::new(), Default::default());
            }
        }
        if !paint.read_only {
            let mut spans = Vec::new();
            let mut links = Vec::new();
            let mut column = 0;
            for action in &card.actions {
                let hint = action.hint(card.expanded);
                let width = unicode_width::UnicodeWidthStr::width(hint);
                if column + width > outline.inner && !spans.is_empty() {
                    outline.actions(paint, &mut spans, &mut links);
                    column = 0;
                }
                if width > outline.inner {
                    continue;
                }
                spans.push(Span::styled(hint, paint.look.role(Role::Keycap)));
                links.push(crate::board::member_links::Link {
                    column: column + RunOutline::CONTENT_START,
                    width,
                    target: crate::board::member_links::Target::TalkRun {
                        run: card.id,
                        action: *action,
                    },
                    occurrence: 0,
                    source: None,
                });
                spans.push(Span::raw("  "));
                column += width + 2;
            }
            outline.actions(paint, &mut spans, &mut links);
        }
        outline.line(paint, outline.bottom.clone(), Vec::new(), true);
    }

    fn input_time(&self, request: &str) -> Option<u64> {
        self.sent
            .iter()
            .find(|send| send.request == request)
            .map(|send| send.at_ms)
            .or_else(|| {
                self.outgoing
                    .iter()
                    .find(|send| send.request() == Some(request))
                    .map(|send| send.started_ms)
            })
    }
    fn committed_time(&self, block: &committed::Block, page: &model::Page) -> Option<u64> {
        match block {
            committed::Block::Inputs(range) => {
                page.entries[range.clone()].iter().find_map(|entry| {
                    let model::Kind::Input(input) = &entry.kind else {
                        return None;
                    };
                    self.input_time(&input.request)
                })
            }
            committed::Block::Final(index) => match &page.entries[*index].kind {
                model::Kind::Final { response_id, .. } => {
                    page.responses.get(response_id).map(|item| item.ended_ms)
                }
                _ => None,
            },
            committed::Block::Reply(index) => match &page.entries[*index].kind {
                model::Kind::Reply { request, .. } => self
                    .finals
                    .iter()
                    .find(|reply| {
                        reply
                            .key
                            .as_ref()
                            .is_some_and(|key| key.request == *request)
                    })
                    .and_then(|reply| reply.at_ms),
                _ => None,
            },
            committed::Block::Failure(_) => None,
        }
    }
    fn request_keep_reply_mark(
        &self,
        request: &str,
    ) -> Option<crate::board::kept_replies::KeepReplyMark> {
        if let Some(send) = self.sent.iter().find(|send| send.request == request) {
            return send.keep_reply;
        }
        self.outgoing
            .iter()
            .any(|entry| entry.request() == Some(request) && entry.keep_reply())
            .then_some(crate::board::kept_replies::KeepReplyMark::Pending)
    }

    fn talk_run_represents(&self, entry: &outgoing::Entry) -> bool {
        entry
            .run()
            .is_some_and(|id| self.talk_runs.iter().any(|card| card.id == id))
    }

    fn timeline_local(&self, paint: &mut Paint<'_>, entry: &outgoing::Entry) {
        if self.talk_run_represents(entry) {
            return;
        }
        let context = &self.transcript_context;
        let mark = entry
            .request()
            .and_then(|request| self.request_keep_reply_mark(request))
            .or_else(|| {
                entry
                    .keep_reply()
                    .then_some(crate::board::kept_replies::KeepReplyMark::Pending)
            });
        paint.header_with_mark(
            exchange_view::Sender::You(&context.reader),
            &context.name,
            &entry_stamp("", Some(entry.started_ms)),
            false,
            mark,
            format!("local send {}", entry.sequence()),
        );
        paint.body(
            entry.text(),
            false,
            note_source::Source::Message {
                author: context.reader.clone(),
                kind: "message",
                at_ms: Some(entry.started_ms),
                reference: entry.request().map_or_else(
                    || "local send".into(),
                    |request| format!("request {request}"),
                ),
            },
        );
        self.timeline_status(paint, entry);
        if self.sent.iter().any(|send| {
            entry.request() == Some(send.request.as_str())
                && matches!(
                    send.capture,
                    Some(crate::board::row_detail::Capture::NoAnswer)
                )
        }) {
            paint.caption("No turn output was captured for this message.");
        }
    }
    fn timeline_status(&self, paint: &mut Paint<'_>, entry: &outgoing::Entry) {
        if self.talk_run_represents(entry) {
            return;
        }
        if !entry.has_core_state()
            && entry.request().is_some_and(|request| {
                self.finals.iter().any(|reply| {
                    reply.acquired
                        && reply.source
                        && reply.key.as_ref().is_some_and(|key| {
                            key.kind == home_leads::Kind::Reply && key.request == request
                        })
                })
            })
        {
            return;
        }
        let status = entry.status();
        let start = paint.lines.len();
        let lines = markdown::wrap_styled(
            exchange_view::feedback_content(&status, paint.look, paint.glyphs),
            paint
                .width
                .saturating_sub(exchange_view::BODY_INDENT)
                .max(1),
        );
        for line in lines {
            paint.line(
                exchange_view::feedback(line),
                Vec::new(),
                None,
                &note_source::Source::Unavailable,
                None,
            );
        }
        if paint.lines.len() == start {
            paint.line(
                Line::default(),
                Vec::new(),
                None,
                &note_source::Source::Unavailable,
                None,
            );
        }
        paint
            .feedback
            .push((start..paint.lines.len(), entry.sequence()));
    }
    fn timeline_capture(&self, response: &str) -> Option<&crate::board::row_detail::Capture> {
        self.sent
            .iter()
            .filter_map(|send| send.capture.as_ref())
            .find(|capture| capture.response_id() == Some(response))
    }
}

pub(in crate::board) fn build_fence_strip(
    fence: markdown::Fence,
    body_width: usize,
    column_offset: usize,
    look: Look,
    talk: bool,
) -> Option<(Vec<Span<'static>>, Vec<crate::board::member_links::Link>)> {
    use crate::board::member_links::{FenceKey, Link, Target};
    use unicode_width::UnicodeWidthStr;

    let text = fence.body?;
    let body_width = body_width.max(1);
    let key = FenceKey::next();
    let code = look.role(Role::Code).patch(look.role(Role::Track));
    let keycap = code.patch(look.role(Role::Keycap));
    let copy = if body_width >= 8 { "  ⎘ copy" } else { "⎘" };
    let copy_width = copy.width();
    let run_label = if talk { "▶ Run" } else { "▶ Run…" };
    let run = fence.command.filter(|command| {
        body_width >= copy_width + run_label.width() + 2
            && (talk || tmt_pty_protocol::valid_command(command))
    });
    let run_width = run.as_ref().map_or(0, |_| run_label.width() + 2);
    let left = body_width - copy_width - run_width;
    let language = if !fence.language.is_empty() && fence.language.width() + 1 < left {
        format!(" {}", fence.language)
    } else {
        String::new()
    };
    let mut spans = vec![
        Span::styled(language.clone(), code.patch(look.role(Role::Dim))),
        Span::styled(" ".repeat(left - language.width()), code),
    ];
    let mut links = Vec::new();
    if let Some(command) = run {
        spans.push(Span::styled(run_label, keycap));
        spans.push(Span::styled("  ", code));
        links.push(Link {
            column: column_offset + left,
            width: run_label.width(),
            target: Target::FenceRun { key, command, talk },
            occurrence: 0,
            source: None,
        });
    }
    spans.push(Span::styled(copy, keycap));
    links.push(Link {
        column: column_offset + left + run_width,
        width: copy_width,
        target: Target::FenceCopy {
            key,
            text: Arc::from(text),
        },
        occurrence: 0,
        source: None,
    });
    Some((spans, links))
}

#[cfg(test)]
pub(in crate::board) mod tests;
