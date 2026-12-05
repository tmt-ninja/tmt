//! A line an agent asked to type into another member's terminal (#7184), in that agent's
//! thread at the time it asked. Waiting, it is a card the person answers with a or d; the
//! whole line always shows before either is offered. Settled, it is one line saying how it
//! ended, kept for as long as Core retains the request.
use super::*;
use crate::board::terminal_send::{self, Action, FOLDED_ROWS, Send, State};
use tmt_cli_style::mark::Mark;

impl Session {
    pub(super) fn timeline_terminal_send(&self, paint: &mut Paint<'_>, send: &Send) {
        let context = &self.transcript_context;
        let shown = &self.terminal;
        let place = format!(
            "{} › {}",
            send.member.as_deref().unwrap_or(send.member_id.as_str()),
            send.terminal.as_deref().unwrap_or("terminal"),
        );
        let minutes = shown.waiting.get(&send.request);
        let stamp = match minutes {
            Some(_) => entry_stamp("", Some(send.at_ms)),
            None => entry_stamp("", Some(send.settled_at_ms.unwrap_or(send.expires_at_ms))),
        };
        paint.header(
            exchange_view::Sender::Agent(&context.name),
            &context.reader,
            &stamp,
            false,
            format!("request {}", send.request),
        );
        match minutes {
            Some(minutes) => self.terminal_send_card(paint, send, &place, *minutes),
            None => terminal_send_outcome(paint, send, &place),
        }
    }

    fn terminal_send_card(&self, paint: &mut Paint<'_>, send: &Send, place: &str, minutes: u64) {
        let shown = &self.terminal;
        let answering = shown.answering.as_deref() == Some(send.request.as_str());
        let refusal = shown.refusals.get(&send.request);
        let (mark, heading) = if answering {
            (Mark::Running, "Sending your answer")
        } else if refusal.is_some() {
            (Mark::Failed, "Answer not delivered")
        } else {
            (Mark::Decision, "Waiting for you")
        };
        let status = format!("expires in {minutes} min");
        let title = format!(
            "{} wants to type one line into {place}",
            self.transcript_context.name
        );
        let Some(outline) = RunOutline::new(paint, heading, &status, Some(mark)) else {
            paint.caption(&format!("{title} · {status}"));
            return;
        };
        outline.line(paint, outline.top.clone(), Vec::new(), true);
        let muted = paint.look.role(Role::Muted);
        let strong = paint
            .look
            .role(Role::Text)
            .add_modifier(ratatui::style::Modifier::BOLD);
        for line in markdown::wrap_styled(Line::styled(title, strong), outline.inner) {
            outline.body(paint, line, Vec::new(), Default::default());
        }
        let code = paint
            .look
            .role(Role::Code)
            .patch(paint.look.role(Role::Track));
        // The approved line breaks by character, never at a space it would drop.
        let substituted = code.patch(paint.look.role(Role::Waiting));
        let rows: Vec<Line<'static>> =
            terminal_send::hard_wrap(&terminal_send::visible(&send.line), outline.inner)
                .iter()
                .map(|row| units_line(row, code, substituted))
                .collect();
        let zoomed = shown.zoomed.contains(&send.request);
        let folded = rows.len() > FOLDED_ROWS && !zoomed;
        let hidden = rows.len().saturating_sub(FOLDED_ROWS);
        for line in rows
            .into_iter()
            .take(if folded { FOLDED_ROWS } else { usize::MAX })
        {
            outline.body(paint, line, Vec::new(), code);
        }
        let note = if folded {
            Line::styled(
                format!(
                    "{} {hidden} more {} of this line · show all of it to answer",
                    Mark::Warning.glyph(paint.glyphs),
                    if hidden == 1 { "row" } else { "rows" },
                ),
                paint.look.role(Role::Waiting),
            )
        } else {
            Line::styled("Only this line is typed, then Enter.", muted)
        };
        for line in markdown::wrap_styled(note, outline.inner) {
            outline.body(paint, line, Vec::new(), Default::default());
        }
        if let Some(refusal) = refusal {
            let refusal = Line::styled(refusal.clone(), paint.look.role(Role::Blocked));
            for line in markdown::wrap_styled(refusal, outline.inner) {
                outline.body(paint, line, Vec::new(), Default::default());
            }
        }
        if !paint.read_only && !answering {
            let actions: &[Action] = if folded {
                &[Action::Zoom]
            } else if hidden > 0 {
                &[Action::Allow, Action::Decline, Action::Zoom]
            } else {
                &[Action::Allow, Action::Decline]
            };
            let mut spans = Vec::new();
            let mut links = Vec::new();
            let mut column = 0;
            for action in actions {
                let (key, word) = action.hint(zoomed);
                let cap = crate::board::keycap::span(key, false, paint.look);
                let width = cap.width() + 1 + unicode_width::UnicodeWidthStr::width(word);
                if column + width > outline.inner && !spans.is_empty() {
                    outline.actions(paint, &mut spans, &mut links);
                    column = 0;
                }
                if width > outline.inner {
                    continue;
                }
                spans.push(cap);
                spans.push(Span::raw(" "));
                spans.push(Span::styled(word, paint.look.role(Role::Muted)));
                links.push(crate::board::member_links::Link {
                    column: column + RunOutline::CONTENT_START,
                    width,
                    target: crate::board::member_links::Target::TerminalSend {
                        request: send.request.clone(),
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
}

/// A run of units: typed text in `code`, every stand-in in `substituted`, so a shown `⏎` or
/// `\x1b` can never be mistaken for the same characters typed literally.
fn units_line(
    units: &[terminal_send::Unit],
    code: ratatui::style::Style,
    substituted: ratatui::style::Style,
) -> Line<'static> {
    let mut spans: Vec<Span<'static>> = Vec::new();
    let mut run = String::new();
    let mut marked = None;
    for unit in units {
        if marked.is_some_and(|marked| marked != unit.substituted) {
            let style = if marked == Some(true) {
                substituted
            } else {
                code
            };
            spans.push(Span::styled(std::mem::take(&mut run), style));
        }
        marked = Some(unit.substituted);
        run.push_str(&unit.text);
    }
    if let Some(marked) = marked {
        spans.push(Span::styled(run, if marked { substituted } else { code }));
    }
    Line::from(spans)
}

/// How a settled line ended, where, and who answered; an allowed one keeps what was typed.
fn terminal_send_outcome(paint: &mut Paint<'_>, send: &Send, place: &str) {
    let glyph = |mark: Mark| mark.glyph(paint.glyphs);
    let (outcome, role) = match send.state {
        State::Typed | State::Allowed => (format!("{} Allowed", glyph(Mark::Done)), Role::Working),
        State::Denied => (format!("{} Declined", glyph(Mark::Failed)), Role::Blocked),
        State::Failed => (
            format!(
                "{} Not typed: {}",
                glyph(Mark::Failed),
                send.failure.as_deref().unwrap_or("UNKNOWN")
            ),
            Role::Blocked,
        ),
        State::Expired | State::Pending => {
            (format!("{} Expired", glyph(Mark::Offline)), Role::Muted)
        }
    };
    let muted = paint.look.role(Role::Muted);
    let mut spans = vec![
        Span::styled(outcome, paint.look.role(role)),
        Span::styled(format!(" · {place}"), muted),
    ];
    if let Some(via) = &send.via {
        spans.push(Span::styled(format!(" · {via}"), muted));
    }
    if matches!(send.state, State::Typed | State::Allowed) {
        spans.push(Span::styled(" · ", muted));
        let code = paint.look.role(Role::Code);
        spans.extend(
            units_line(
                &terminal_send::visible(&send.line),
                code,
                code.patch(paint.look.role(Role::Waiting)),
            )
            .spans,
        );
    }
    for line in markdown::wrap_styled(
        Line::from(spans),
        paint
            .width
            .saturating_sub(exchange_view::BODY_INDENT)
            .max(1),
    ) {
        paint.line(
            exchange_view::body(line, paint.look),
            Vec::new(),
            None,
            &note_source::Source::Unavailable,
            None,
        );
    }
}
