use crate::board::app::App;
use crate::config::Pane;
use ratatui::{Frame, layout::Rect, text::Line};

pub(super) fn pane_frame_with_note(
    frame: &mut Frame,
    app: &App,
    area: Rect,
    pane: Pane,
    title: &str,
    note: Option<&str>,
) -> Rect {
    use ds::Component;
    use tmt_tui::components::design_system as ds;
    if area.is_empty() {
        return area;
    }
    super::paint_grid(frame, app, Rect { height: 1, ..area }, |grid| {
        ds::PaneRule::render(
            &ds::PaneRuleProps {
                title: title.into(),
                note: note.map(str::to_owned),
                note_role: None,
                focused: app.focused() == pane,
                ascii: matches!(
                    app.cron_glyphs,
                    crate::board::overview::cron_counts::GlyphSet::Ascii
                ),
            },
            ds::Rect {
                x: 0,
                y: 0,
                width: area.width,
                height: 1,
            },
            grid,
        );
    });
    content_area(area)
}

/// Retain the original pane content rectangle and its pointer/scroll geometry.
pub(super) fn content_area(area: Rect) -> Rect {
    crate::board::pane_chrome::content_area(area)
}

pub(super) fn detail_lines(
    app: &App,
    width: u16,
    height: u16,
    now_ms: u64,
    row: Option<&serde_json::Value>,
) -> Vec<super::details::PanelRow> {
    use super::details::PanelRow;
    let mut lines = super::details::panel(app, now_ms, row);
    if height < 20 {
        lines.retain(
            |line| !matches!(line, PanelRow::Text(text) if text.starts_with("Status observed:")),
        );
    }
    let lines = if height <= 10 && width >= 60 && app.digest_inline.is_none() {
        compact_detail_lines(lines, usize::from(width))
    } else {
        lines
    };
    lines
        .into_iter()
        .flat_map(|line| match line {
            PanelRow::Text(text) => {
                use unicode_width::UnicodeWidthStr;
                let wrapped = if text.starts_with("held ") && text.width() > usize::from(width) {
                    if let Some((first, last)) = text.split_once(" · last ") {
                        let mut lines =
                            crate::board::notes::wrap(&format!("{first} · …"), usize::from(width));
                        lines.extend(crate::board::notes::wrap(
                            &format!("last {last}"),
                            usize::from(width),
                        ));
                        lines
                    } else {
                        crate::board::notes::wrap(
                            &crate::board::notes::sanitize(&text),
                            usize::from(width),
                        )
                    }
                } else {
                    crate::board::notes::wrap(
                        &crate::board::notes::sanitize(&text),
                        usize::from(width),
                    )
                };
                wrapped.into_iter().map(PanelRow::Text).collect::<Vec<_>>()
            }
            PanelRow::Saved { price, counts } => wrap_saved(price, counts, usize::from(width))
                .into_iter()
                .map(PanelRow::Text)
                .collect(),
            other => vec![other],
        })
        .collect()
}

/// Prefer keeping the count and its status together. A separator belongs only
/// between segments that share a line.
fn wrap_saved(price: String, counts: String, width: usize) -> Vec<String> {
    use crate::board::notes::wrap;
    use unicode_width::UnicodeWidthStr;

    let separator = " · ";
    if price.width() + separator.width() + counts.width() <= width {
        return vec![format!("{price}{separator}{counts}")];
    }
    let mut lines = wrap(&price, width);
    let mut segments = counts.split(separator);
    let mut line = segments.next().unwrap_or_default().to_owned();
    for segment in segments {
        if line.width() + separator.width() + segment.width() > width {
            lines.extend(wrap(&line, width));
            line = segment.to_owned();
        } else {
            line.push_str(separator);
            line.push_str(segment);
        }
    }
    lines.extend(wrap(&line, width));
    lines
}

/// Put each section's first value in view, keeping the remainder scrollable.
fn compact_detail_lines(
    lines: Vec<super::details::PanelRow>,
    width: usize,
) -> Vec<super::details::PanelRow> {
    use super::details::PanelRow;
    use unicode_width::UnicodeWidthStr;
    let mut groups: Vec<(String, Option<String>, Vec<PanelRow>)> = Vec::new();
    for line in lines {
        match line {
            PanelRow::Rule { title, note } => groups.push((title, note, Vec::new())),
            other => {
                if let Some((_, _, items)) = groups.last_mut() {
                    items.push(other);
                } else {
                    groups.push((String::new(), None, vec![other]));
                }
            }
        }
    }
    let mut front = Vec::new();
    let mut remainder = Vec::new();
    for (title, note, mut items) in groups {
        if title == "Delivery"
            && let Some(note) = &note
        {
            let mode = note.split(" · ").next().unwrap_or("unavailable");
            if let Some(index) = items
                .iter()
                .position(|item| matches!(item, PanelRow::Text(text) if text.starts_with("held ")))
            {
                let PanelRow::Text(held) = items.remove(index) else {
                    unreachable!()
                };
                let (summary, last) = held
                    .split_once(" · last ")
                    .map_or((held.as_str(), None), |(summary, last)| {
                        (summary, Some(last))
                    });
                front.push(PanelRow::Text(format!("Delivery · {mode} · {summary}")));
                items.retain(|item| !matches!(item, PanelRow::ModeChips { text, .. } if text.starts_with("mode Auto Interval Off Use default")));
                if let Some(last) = last {
                    items.insert(0, PanelRow::Text(format!("last {last}")));
                }
                remainder.extend(items);
                continue;
            }
        }
        let heading = match &note {
            Some(note) => format!("{title} · {note}"),
            None => title.clone(),
        };
        let priority =
            title == "Delivery" || title.starts_with("Saved ·") || title.starts_with("Models ·");
        if priority {
            let first = if title.starts_with("Saved ·") && items.len() >= 2 {
                match (&items[0], &items[1]) {
                    (
                        PanelRow::Trend {
                            saved: false,
                            total: used,
                        },
                        PanelRow::Trend {
                            saved: true,
                            total: saved,
                        },
                    ) => Some(format!("used {used} · saved {saved}")),
                    _ => {
                        if items.is_empty() {
                            None
                        } else {
                            Some(items.remove(0).to_string())
                        }
                    }
                }
            } else if items.is_empty() {
                None
            } else {
                Some(items.remove(0).to_string())
            };
            match first {
                Some(value) if heading.width() + 3 + value.width() <= width => {
                    front.push(PanelRow::Text(format!("{heading} · {value}")))
                }
                Some(value) => {
                    front.push(PanelRow::Text(heading.clone()));
                    front.push(PanelRow::Text(value));
                }
                None => front.push(PanelRow::Text(heading.clone())),
            }
        }
        if !items.is_empty() {
            if !heading.is_empty() && !priority {
                items[0] = PanelRow::Text(format!("{heading} · {}", items[0]));
            }
            remainder.extend(items);
        } else if !priority && !heading.is_empty() {
            remainder.push(PanelRow::Text(heading));
        }
    }
    front.extend(remainder);
    front
}

/// Clock evidence uses the same visible wrapped projection as paint.
pub(in crate::board) fn details_clock_mark(
    app: &App,
    target: &crate::board::app::RowTarget,
    width: u16,
    height: u16,
    now_ms: u64,
) -> String {
    let lines = detail_lines(app, width, height, now_ms, app.target_row(target));
    let viewport =
        crate::board::scroll::Scrolls::viewport(Rect::new(0, 0, width, height), lines.len());
    let offset = app
        .scrolls
        .offset(Pane::Replies)
        .min(lines.len().saturating_sub(viewport));
    lines
        .into_iter()
        .skip(offset)
        .take(viewport)
        .map(|line| line.to_string())
        .collect::<Vec<_>>()
        .join("\n")
}

/// The status-row and Impact `Estimate basis…` buttons open the Evidence modal over the board.
pub(in crate::board) fn open_basis(app: &mut App) -> crate::board::app::Effect {
    app.open_estimate_basis()
}

#[cfg(test)]
mod typed_row_tests {
    use super::*;
    use crate::board::digest_dashboard::details::PanelRow;

    #[test]
    fn messages_that_resemble_markup_stay_text() {
        for text in [
            "── timer ──",
            "mode Auto Interval Off Use default",
            "used trend 100",
            "model · 50% · 100",
        ] {
            let rows = compact_detail_lines(vec![PanelRow::Text(text.into())], 80);
            assert!(matches!(&rows[0], PanelRow::Text(value) if value == text));
        }
    }
}
