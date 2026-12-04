//! "Keep a message": the conversation's recent replies, for keeping one by keyboard.
use super::super::app::{App, Effect, Request};
use ratatui::{
    Frame,
    crossterm::event::{KeyCode, KeyEvent, KeyModifiers},
    layout::Rect,
    text::{Line, Span},
};
use tmt_cli_style::{Glyphs, Role, mark::Mark};

/// At most this many recent replies are offered.
pub(in crate::board) const ROWS: usize = 8;

#[derive(Clone, Debug, PartialEq, Eq)]
pub(in crate::board) struct Row {
    pub key: String,
    pub time: String,
    pub excerpt: String,
    pub kept: bool,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub(in crate::board) struct Picker {
    pub member_id: String,
    pub agent: String,
    pub rows: Vec<Row>,
    /// Always a row that is not kept yet.
    pub selected: usize,
}

impl Picker {
    /// The next row that can be kept in `step`'s direction; it stays at the ends.
    fn step(&mut self, step: isize) {
        let mut at = self.selected;
        loop {
            let Some(next) = at
                .checked_add_signed(step)
                .filter(|next| *next < self.rows.len())
            else {
                return;
            };
            at = next;
            if !self.rows[at].kept {
                self.selected = at;
                return;
            }
        }
    }
}

impl App {
    /// `K`: open the picker over the conversation, or say why there is nothing to keep.
    pub(in crate::board) fn open_keep_picker(&mut self) -> Effect {
        if !self.keep_message_capable() {
            return Effect::None;
        }
        let Some(member_id) = self.conversation_member_id() else {
            return self.say("Open a one-to-one conversation to keep one of its replies.");
        };
        let zone = self.local_zone.clone().unwrap_or(jiff::tz::TimeZone::UTC);
        let now = i64::try_from(crate::status::now_ms()).unwrap_or(i64::MAX);
        let rows: Vec<Row> = self
            .conversation
            .borrow()
            .recent_keepable()
            .into_iter()
            .take(ROWS)
            .map(|reply| Row {
                time: reply
                    .at_ms
                    .and_then(|at| i64::try_from(at).ok())
                    .and_then(|at| super::super::local_time::time_in(at, now, &zone))
                    .unwrap_or_default(),
                key: reply.key,
                excerpt: reply.excerpt,
                kept: reply.kept,
            })
            .collect();
        let Some(selected) = rows.iter().position(|row| !row.kept) else {
            return self.say(if rows.is_empty() {
                "No reply here to keep yet."
            } else {
                "The recent replies here are already kept."
            });
        };
        self.kept_replies.picker = Some(Picker {
            member_id,
            agent: self.conversation_agent_name(),
            rows,
            selected,
        });
        Effect::None
    }

    /// While the picker is open it owns every key: ↑↓ choose, Enter keeps, Esc closes.
    pub(in crate::board) fn keep_picker_key(&mut self, key: KeyEvent) -> Option<Effect> {
        let picker = self.kept_replies.picker.as_mut()?;
        match (key.code, key.modifiers) {
            (KeyCode::Up, KeyModifiers::NONE) => picker.step(-1),
            (KeyCode::Down, KeyModifiers::NONE) => picker.step(1),
            (KeyCode::Esc, _) => self.kept_replies.picker = None,
            (KeyCode::Enter, KeyModifiers::NONE) => {
                let request = Request::KeptAdd {
                    member_id: picker.member_id.clone(),
                    key: picker.rows[picker.selected].key.clone(),
                };
                return Some(Effect::Act(request));
            }
            _ => {}
        }
        Some(Effect::None)
    }
}

/// The boxed picker at the top of the conversation body, as wide as it allows.
pub(in crate::board) fn paint(
    frame: &mut Frame,
    picker: &Picker,
    body: Rect,
    look: crate::look::Look,
    glyphs: Glyphs,
) {
    use unicode_width::UnicodeWidthStr;
    let height = u16::try_from(picker.rows.len() + 4).unwrap_or(u16::MAX);
    if body.width < 24 || body.height < 5 {
        return;
    }
    let area = Rect {
        height: height.min(body.height),
        ..body
    };
    let inner = usize::from(area.width) - 4;
    let border = look.role(Role::Accent);
    let title = format!(
        " Keep a message · {} ",
        super::super::notes::single_line(&picker.agent)
    );
    // `fit` pads to the width; the title only truncates so the rule follows it.
    let title = if title.width() > inner {
        super::super::view::fit(&title, inner)
    } else {
        title
    };
    let mut lines = vec![Line::from(vec![
        Span::styled("┌", border),
        Span::styled(title.clone(), border),
        Span::styled(
            "─".repeat(usize::from(area.width) - 2 - title.width()),
            border,
        ),
        Span::styled("┐", border),
    ])];
    let boxed = |content: Vec<Span<'static>>, style| {
        let used: usize = content.iter().map(Span::width).sum();
        let mut spans = vec![Span::styled("│ ", border)];
        spans.extend(content);
        spans.push(Span::styled(" ".repeat(inner.saturating_sub(used)), style));
        spans.push(Span::styled(" │", border));
        Line::from(spans)
    };
    let kept_mark = format!("{} ", Mark::KeepReply.glyph(glyphs));
    for (index, row) in picker.rows.iter().enumerate() {
        let selected = index == picker.selected;
        let style = if row.kept {
            look.role(Role::Muted)
        } else if selected {
            look.role(Role::Selection)
        } else {
            look.role(Role::Text)
        };
        let mark = match (row.kept, selected) {
            (true, _) => kept_mark.as_str(),
            (false, true) => "› ",
            (false, false) => "  ",
        };
        let suffix = if row.kept { "  (kept)" } else { "" };
        let head = format!("{mark}{}  {}  ", row.time, picker.agent);
        let room = inner.saturating_sub(head.width() + suffix.width());
        let text = format!(
            "{head}{}{suffix}",
            super::super::view::fit(&row.excerpt, room)
        );
        lines.push(boxed(
            vec![Span::styled(super::super::view::fit(&text, inner), style)],
            style,
        ));
    }
    lines.push(boxed(Vec::new(), look.role(Role::Text)));
    lines.push(boxed(
        vec![Span::styled(
            "↑↓ choose  ⏎ keep  Esc close",
            look.role(Role::Dim),
        )],
        look.role(Role::Text),
    ));
    lines.push(Line::from(vec![
        Span::styled("└", border),
        Span::styled("─".repeat(usize::from(area.width) - 2), border),
        Span::styled("┘", border),
    ]));
    let shown = usize::from(area.height);
    let skip = lines.len().saturating_sub(shown);
    // A short body keeps the top border, the selected row and the bottom border.
    let lines: Vec<Line> = if skip == 0 {
        lines
    } else {
        let mut kept = vec![lines[0].clone()];
        let rows = shown.saturating_sub(2);
        let first = (picker.selected + 1)
            .saturating_sub(rows.saturating_sub(1))
            .max(1);
        kept.extend(lines.iter().skip(first).take(rows).cloned());
        kept.push(lines[lines.len() - 1].clone());
        kept
    };
    for (row, line) in (area.y..area.bottom()).zip(lines) {
        tmt_tui::components::strip::paint_left(
            frame.buffer_mut(),
            Rect {
                y: row,
                height: 1,
                ..area
            },
            line,
        );
    }
}
