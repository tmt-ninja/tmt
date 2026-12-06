//! KeyValue: neutral labels and right-aligned observed values; with a source, the value sits in a
//! fixed column and the source follows it after an arrow.
use crate::look::Look;
use ratatui::{
    Frame,
    buffer::Buffer,
    layout::Rect,
    text::{Line, Span},
};
use tmt_cli_style::Role;
use tmt_tui::{components::strip, style::TextFlow};
use unicode_width::UnicodeWidthStr;

pub(in crate::board) enum Value<'a> {
    Observed(&'a str),
    Unreported(&'a str),
    /// An observed value in its own role, such as a member state in its state colour.
    #[cfg(test)]
    InRole(&'a str, Role),
}
impl Value<'_> {
    fn text(&self) -> &str {
        match self {
            Self::Observed(value) | Self::Unreported(value) => value,
            #[cfg(test)]
            Self::InRole(value, _) => value,
        }
    }
    fn role(&self) -> Role {
        match self {
            Self::Observed(_) => Role::Text,
            Self::Unreported(_) => Role::Dim,
            #[cfg(test)]
            Self::InRole(_, role) => *role,
        }
    }
    fn observed(&self) -> bool {
        !matches!(self, Self::Unreported(_))
    }
}
pub(in crate::board) struct Row<'a> {
    pub key: &'a str,
    pub value: Value<'a>,
    /// Where the value comes from (`← Base`); it yields its room first. An empty source keeps the
    /// sourced columns without an arrow.
    pub source: Option<&'a str>,
}
/// Columns of a sourced row: the key, then the value, then `← source`.
const SOURCED_KEY: usize = 11;
const SOURCED_VALUE: usize = 23;

pub(in crate::board) fn line(row: &Row<'_>, width: usize, look: Look) -> Line<'static> {
    if width < 3 {
        return Line::raw(" ".repeat(width));
    }
    let key = crate::board::notes::sanitize(row.key);
    let value = crate::board::notes::sanitize(row.value.text());
    let inner = width - 2;
    let value_role = row.value.role();
    if let Some(source) = row.source {
        // An empty source keeps the columns of its neighbours without an arrow.
        let source = if source.is_empty() {
            String::new()
        } else {
            format!("← {}", crate::board::notes::sanitize(source))
        };
        let key_width = SOURCED_KEY.min(inner);
        let rest = inner - key_width;
        let mut value_width = rest.saturating_sub(1).min(value.width().max(SOURCED_VALUE));
        let mut source_width = rest.saturating_sub(value_width + 2);
        if source_width < 3 || source.is_empty() {
            source_width = 0;
            value_width = rest.saturating_sub(1);
        }
        let fit = |text: &str, width: usize| {
            tmt_tui::text::fit_line(
                text,
                width as u16,
                TextFlow::Truncate,
                tmt_cli_style::grid::Align::Left,
            )
        };
        let gap = inner - key_width - value_width - source_width;
        return Line::from(vec![
            Span::raw(" "),
            Span::styled(fit(&key, key_width), look.role(Role::Muted)),
            Span::raw(" ".repeat(gap.min(1))),
            Span::styled(fit(&value, value_width), look.role(value_role)),
            Span::raw(" ".repeat(gap.saturating_sub(1))),
            Span::styled(fit(&source, source_width), look.role(Role::Muted)),
            Span::raw(" "),
        ]);
    }
    // The label carries units and time windows; the value yields first.
    let value_width = value.width().min(inner.saturating_sub(2));
    let key_width = inner
        .saturating_sub(value_width + 1)
        .max(key.width().min(inner.saturating_sub(1)));
    let value_width = inner.saturating_sub(key_width + 1);
    Line::from(vec![
        Span::raw(" "),
        Span::styled(
            tmt_tui::text::fit_line(
                &key,
                key_width as u16,
                TextFlow::Truncate,
                tmt_cli_style::grid::Align::Left,
            ),
            look.role(Role::Muted),
        ),
        Span::raw(" "),
        Span::styled(
            tmt_tui::text::fit_line(
                &value,
                value_width as u16,
                TextFlow::Truncate,
                tmt_cli_style::grid::Align::Right,
            ),
            look.role(value_role),
        ),
        Span::raw(" "),
    ])
}

pub(in crate::board) fn paint(frame: &mut Frame, app: &super::app::App, area: Rect, row: &Row<'_>) {
    let look = app.look();
    let shown = line(row, usize::from(area.width), look);
    let mut fields = Vec::with_capacity(2);
    let mut column = 0;
    for (index, span) in shown.spans.iter().enumerate() {
        let source = match index {
            1 => Some(row.key),
            3 => Some(row.value.text()),
            _ => None,
        };
        if let Some(source) = source {
            let start = column.min(usize::from(area.width)) as u16;
            fields.push((
                Rect::new(
                    area.x + start,
                    area.y,
                    (span.width().min(usize::from(area.width - start))) as u16,
                    area.height.min(1),
                ),
                super::notes::sanitize(source),
                span.content.to_string(),
            ));
        }
        column += span.width();
    }
    strip::paint_left(
        frame.buffer_mut(),
        Rect {
            height: area.height.min(1),
            ..area
        },
        shown,
    );
    for (field, source, displayed) in fields {
        super::member_links::paint_plain_hits(frame, app, field, &source, &displayed, false);
    }
}

/// The same formatted line supplies the observed value's selectable geometry.
pub(in crate::board) fn paint_value(
    buffer: &mut Buffer,
    area: Rect,
    row: &Row<'_>,
    look: Look,
) -> Option<Rect> {
    let painted = line(row, usize::from(area.width), look);
    let value = if area.height > 0 && row.value.observed() {
        painted.spans.get(3).map(|span| {
            Rect::new(
                area.x + painted.spans.iter().take(3).map(Span::width).sum::<usize>() as u16,
                area.y,
                span.width() as u16,
                1,
            )
        })
    } else {
        None
    };
    strip::paint_left(
        buffer,
        Rect {
            height: area.height.min(1),
            ..area
        },
        painted,
    );
    value.filter(|area| !area.is_empty())
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn keys_and_values_keep_their_edges_and_missing_is_not_zero() {
        let look = Look::default();
        for width in [0, 1, 2, 12, 32, 40, 62] {
            let known = line(
                &Row {
                    key: "held",
                    value: Value::Observed("0"),
                    source: None,
                },
                width,
                look,
            );
            let missing = line(
                &Row {
                    key: "held",
                    value: Value::Unreported("—"),
                    source: None,
                },
                width,
                look,
            );
            assert_eq!(known.width(), width);
            assert_eq!(missing.width(), width);
            if width >= 12 {
                assert!(known.to_string().starts_with(" held"));
                assert!(known.to_string().ends_with("0 "));
                assert!(missing.to_string().ends_with("— "));
                assert_eq!(known.spans[3].style, look.role(Role::Text));
                assert_eq!(missing.spans[3].style, look.role(Role::Dim));
            }
        }
        let escaped = line(
            &Row {
                key: "price\nunsafe",
                value: Value::Observed("界\t42"),
                source: None,
            },
            32,
            look,
        )
        .to_string();
        assert!(!escaped.chars().any(char::is_control));
    }
    #[test]
    fn a_source_follows_the_value_and_yields_first() {
        let look = Look::default();
        let row = Row {
            key: "State",
            value: Value::Observed("● Awake"),
            source: Some("Shift B · Night"),
        };
        let wide = line(&row, 60, look);
        assert_eq!(wide.width(), 60);
        assert!(
            wide.to_string()
                .starts_with(" State       ● Awake                 ← Shift B · Night"),
            "{wide}"
        );
        let style_of = |line: &Line<'_>, text: &str| {
            line.spans
                .iter()
                .find(|span| span.content.contains(text))
                .map(|span| span.style)
        };
        assert_eq!(style_of(&wide, "● Awake"), Some(look.role(Role::Text)));
        assert_eq!(style_of(&wide, "← Shift B"), Some(look.role(Role::Muted)));
        let in_role = line(
            &Row {
                key: "State",
                value: Value::InRole("● Awake", Role::Working),
                source: Some("Base"),
            },
            60,
            look,
        );
        assert_eq!(
            style_of(&in_role, "● Awake"),
            Some(look.role(Role::Working))
        );
        for width in [0, 3, 12, 20, 24, 36, 40] {
            let narrow = line(&row, width, look);
            assert_eq!(narrow.width(), width, "{width}");
            if width >= 24 {
                assert!(narrow.to_string().contains("● Awake"), "{width}: {narrow}");
            }
        }
    }
}
