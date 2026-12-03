//! Exchange headers, semantic sender/status colours and a shared grouped body gutter.
use crate::{
    look::Look,
    requests::{DeliveryFeedback, DeliveryState},
};
use ratatui::{
    style::Modifier,
    text::{Line, Span},
};
use tmt_cli_style::{Glyphs, Role};
use unicode_width::UnicodeWidthStr;

pub(in crate::board) enum Sender<'a> {
    You(&'a str),
    Agent(&'a str),
}
impl Sender<'_> {
    fn name(&self) -> &str {
        match self {
            Self::You(name) | Self::Agent(name) => name,
        }
    }
    fn style(&self, look: Look) -> ratatui::style::Style {
        look.role(match self {
            Self::You(_) => Role::Accent,
            Self::Agent(_) => Role::Text,
        })
        .add_modifier(Modifier::BOLD)
    }
}

pub(in crate::board) fn header(
    sender: Sender<'_>,
    recipient: &str,
    stamp: &str,
    read_only: bool,
    width: usize,
    look: Look,
) -> Line<'static> {
    if width == 0 {
        return Line::default();
    }
    let stamp = format!(
        "{}{}",
        super::notes::single_line(stamp),
        if read_only { " · read-only" } else { "" }
    );
    let stamp = if stamp.width() + 7 > width && read_only {
        "read-only".into()
    } else {
        stamp
    };
    let right = stamp.width().saturating_add(2).min(width);
    if right < 2 {
        return Line::styled(super::view::fit(&stamp, width), look.role(Role::Dim));
    }
    let left = width.saturating_sub(right);
    let names = left.saturating_sub(4);
    let sender_style = sender.style(look);
    let sender = super::notes::single_line(sender.name());
    let recipient = super::notes::single_line(recipient);
    let sender_cells = sender.width().min(
        names
            .div_ceil(2)
            .max(names.saturating_sub(recipient.width())),
    );
    let recipient_cells = names.saturating_sub(sender_cells);
    let mut spans = vec![
        Span::raw(" "),
        Span::styled(super::view::fit(&sender, sender_cells), sender_style),
        Span::styled(" → ", look.role(Role::Dim)),
        Span::styled(
            super::view::fit(&recipient, recipient_cells),
            look.role(Role::Text),
        ),
    ];
    if left < 4 {
        spans.clear();
        spans.push(Span::raw(" ".repeat(left)));
    }
    let used = spans.iter().map(Span::width).sum::<usize>();
    spans.push(Span::raw(" ".repeat(left.saturating_sub(used))));
    spans.push(Span::styled(
        format!(" {} ", super::view::fit(&stamp, right.saturating_sub(2))),
        look.role(Role::Dim),
    ));
    Line::from(spans)
}

/// Cells before a message body: one deeper than its header, with no rule (#5920).
pub(in crate::board) const BODY_INDENT: usize = 2;

pub(in crate::board) fn feedback(text: Line<'static>) -> Line<'static> {
    let mut spans = vec![Span::raw(" ".repeat(BODY_INDENT))];
    spans.extend(text.spans);
    Line::from(spans)
}

fn feedback_mark(state: DeliveryState, glyphs: Glyphs) -> Option<&'static str> {
    if state == DeliveryState::Working && glyphs == Glyphs::Unicode {
        return Some(super::view::feedback_glyph(0, false));
    }
    state.glyph(glyphs)
}

/// Retained history uses the same glyphs in its existing neutral caption.
pub(super) fn feedback_label(feedback: &DeliveryFeedback, glyphs: Glyphs) -> String {
    feedback_mark(feedback.state, glyphs).map_or_else(
        || feedback.text.clone(),
        |mark| format!("{mark} {}", feedback.text),
    )
}

/// Style the authored status before wrapping, using its state and text.
pub(super) fn feedback_content(
    feedback: &DeliveryFeedback,
    look: Look,
    glyphs: Glyphs,
) -> Line<'static> {
    let mut spans = Vec::new();
    if let Some(mark) = feedback_mark(feedback.state, glyphs) {
        let role = match feedback.state {
            DeliveryState::NotSent => Role::Blocked,
            DeliveryState::Delivered => Role::Working,
            DeliveryState::Working if feedback.emphasis.is_some() => Role::Working,
            _ => Role::Dim,
        };
        spans.push(Span::styled(mark, look.role(role)));
    }
    let prefix = if spans.is_empty() { "" } else { " " };
    if let Some(range) = &feedback.emphasis {
        spans.extend([
            Span::styled(
                format!("{prefix}{}", &feedback.text[..range.start]),
                look.role(Role::Dim),
            ),
            Span::styled(
                feedback.text[range.clone()].to_owned(),
                look.role(Role::Working),
            ),
            Span::styled(feedback.text[range.end..].to_owned(), look.role(Role::Dim)),
        ]);
    } else {
        spans.push(Span::styled(
            format!("{prefix}{}", feedback.text),
            look.role(Role::Dim),
        ));
    }
    Line::from(spans)
}

pub(in crate::board) fn body(line: Line<'static>, look: Look) -> Line<'static> {
    let mut spans = vec![Span::raw(" ".repeat(BODY_INDENT))];
    // The Markdown owner supplies neutral links, filled code and muted quotes.
    // Add the shared gutter without flattening those authored block styles.
    let line_style = line.style;
    spans.extend(line.spans.into_iter().map(|mut span| {
        span.style = look.role(Role::Text).patch(line_style).patch(span.style);
        span
    }));
    Line::from(spans)
}
pub(in crate::board) fn waiting(look: Look) -> Line<'static> {
    Line::from(vec![
        Span::raw(" ".repeat(BODY_INDENT)),
        Span::styled("Open request", look.role(Role::Dim)),
    ])
}

#[cfg(test)]
mod tests {
    use super::*;
    use tmt_cli_style::{Base, Depth, Theme};

    #[test]
    fn exchange_colours_follow_identity_and_leave_metadata_neutral() {
        for base in [Base::Tmt, Base::TmtLight, Base::Terminal] {
            for depth in [Depth::TrueColor, Depth::Ansi16, Depth::None] {
                let look = Look {
                    theme: Theme::new(base),
                    depth,
                };
                let you = header(Sender::You("Ben"), "worker", "2m ago", false, 60, look);
                let agent = header(Sender::Agent("you"), "Ben", "2m ago", false, 60, look);
                assert_eq!(
                    you.spans[1].style,
                    look.role(Role::Accent).add_modifier(Modifier::BOLD)
                );
                assert_eq!(
                    agent.spans[1].style,
                    look.role(Role::Text).add_modifier(Modifier::BOLD)
                );
                for line in [&you, &agent] {
                    assert_eq!(line.spans[2].style, look.role(Role::Dim));
                    assert_eq!(line.spans[3].style, look.role(Role::Text));
                    assert_eq!(line.spans.last().unwrap().style, look.role(Role::Dim));
                }
                let working = feedback_content(&working("worker"), look, Glyphs::Unicode);
                assert_eq!(working.to_string(), "⠹ worker is working · 0:42");
                assert_eq!(working.spans[0].style, look.role(Role::Working));
                assert_eq!(working.spans[1].style, look.role(Role::Dim));
                assert_eq!(working.spans[2].style, look.role(Role::Working));
                assert_eq!(working.spans[3].style, look.role(Role::Dim));
                for (glyphs, done, failed) in
                    [(Glyphs::Unicode, "✓", "✗"), (Glyphs::Ascii, "+", "x")]
                {
                    for (state, glyph, words, role) in [
                        (
                            "delivered",
                            done,
                            "sent · worker's activity is not reported",
                            Role::Working,
                        ),
                        (
                            "delivered",
                            done,
                            "worker finished without replying · 2m ago",
                            Role::Working,
                        ),
                        (
                            "not_sent",
                            failed,
                            "not sent, the agent could not be reached",
                            Role::Blocked,
                        ),
                    ] {
                        let feedback = crate::requests::message_state(&serde_json::json!({
                            "messageState": { "state": state, "reason": { "text": words } },
                        }))
                        .unwrap();
                        let line = feedback_content(&feedback, look, glyphs);
                        assert_eq!(line.to_string(), format!("{glyph} {words}"));
                        assert_eq!(line.spans[0].style, look.role(role));
                        assert_eq!(line.spans[1].style, look.role(Role::Dim));
                    }
                }
                let earlier = feedback_content(
                    &DeliveryFeedback::new(
                        DeliveryState::Batched,
                        "worker is finishing an earlier turn · 3m",
                    ),
                    look,
                    Glyphs::Unicode,
                );
                assert_eq!(earlier.spans[0].style, look.role(Role::Dim));
                if depth == Depth::Ansi16 {
                    assert_eq!(you.spans[1].style.fg, Some(ratatui::style::Color::Blue));
                    assert_eq!(
                        working.spans[0].style.fg,
                        Some(ratatui::style::Color::Green)
                    );
                }
                if depth == Depth::None {
                    assert!(you.spans[1].style.fg.is_none());
                    assert_eq!(you.spans[1].style.add_modifier, Modifier::BOLD);
                    assert_eq!(working.spans[0].style, ratatui::style::Style::new());
                }
            }
        }
    }

    fn working(name: &str) -> DeliveryFeedback {
        let words = "is working";
        DeliveryFeedback {
            state: DeliveryState::Working,
            text: format!("{name} {words} · 0:42"),
            emphasis: Some(name.len() + 1..name.len() + 1 + words.len()),
        }
    }

    #[test]
    fn feedback_colours_survive_wrapping_without_changing_text_or_geometry() {
        let look = Look::default();
        for (glyphs, working_mark, done_mark, earlier_mark) in [
            (Glyphs::Unicode, "⠹", "✓", "◌"),
            (Glyphs::Ascii, "*", "+", "."),
        ] {
            for (status, mark, colored) in [
                (
                    working("very-long-worker-name"),
                    working_mark,
                    format!("{working_mark}isworking"),
                ),
                (
                    DeliveryFeedback::new(
                        DeliveryState::Delivered,
                        "worker finished without replying · 2m ago",
                    ),
                    done_mark,
                    done_mark.into(),
                ),
                (
                    DeliveryFeedback::new(
                        DeliveryState::Batched,
                        "worker is finishing an earlier turn · 3m",
                    ),
                    earlier_mark,
                    String::new(),
                ),
            ] {
                let text = format!("{mark} {}", status.text);
                for width in 1..=80 {
                    let plain = super::super::markdown::wrap_styled(Line::raw(text.clone()), width);
                    let styled = super::super::markdown::wrap_styled(
                        feedback_content(&status, look, glyphs),
                        width,
                    );
                    assert_eq!(
                        plain.iter().map(ToString::to_string).collect::<Vec<_>>(),
                        styled.iter().map(ToString::to_string).collect::<Vec<_>>(),
                        "{width}: {text}"
                    );
                    let emphasized: String = styled
                        .iter()
                        .flat_map(|line| &line.spans)
                        .filter(|span| span.style == look.role(Role::Working))
                        .map(|span| span.content.as_ref())
                        .collect();
                    assert_eq!(
                        emphasized.split_whitespace().collect::<Vec<_>>().join(""),
                        colored
                    );
                }
            }
        }
    }

    #[test]
    fn reply_headers_keep_age_and_read_only_at_narrow_widths() {
        let look = Look::default();
        let title = header(Sender::Agent("member"), "you", "6h ago", false, 59, look);
        assert!(title.to_string().ends_with("6h ago "));
        let narrow = header(
            Sender::Agent("an unreasonably long sender"),
            "another recipient",
            "now",
            true,
            32,
            look,
        );
        assert!(narrow.to_string().contains("read-only"));
        assert!(narrow.width() <= 32);
    }
}

#[cfg(test)]
mod fitting_tests {
    use super::*;
    #[test]
    fn metadata_fits_without_changing_effect_targets() {
        for width in [0, 1, 2, 8, 20, 59] {
            assert!(
                header(
                    Sender::Agent("very long sender"),
                    "very long recipient",
                    "6h ago",
                    true,
                    width,
                    Look::default()
                )
                .width()
                    <= width
            );
        }
    }
}

#[cfg(test)]
mod markdown_tests {
    use super::*;
    #[test]
    fn grouped_body_preserves_markdown_fill_and_muted_quote_styles() {
        let look = Look::default();
        let track = look.role(Role::Text).patch(look.role(Role::Track));
        let code = body(Line::styled("code", track), look);
        assert_eq!(code.spans[0].content, "  ", "an indent, no rule (#5920)");
        assert_eq!(code.spans[1].style, track);
        let quote = body(
            Line::from(vec![
                Span::styled("▎ ", look.role(Role::Dim)),
                Span::styled("quote", look.role(Role::Muted)),
            ]),
            look,
        );
        assert_eq!(quote.spans[1].style, look.role(Role::Dim));
        assert_eq!(quote.spans[2].style, look.role(Role::Muted));
    }
}
