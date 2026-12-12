//! Fixed Digest metric tracks with whole-window activity and explicit missing evidence.
use super::metrics;
use crate::board::{
    app::{App, Hit, HitTarget},
    view::fit,
    workspace::OpsTreeRow,
};
use crate::config::{Pane, SavingsUnit};
use crate::labels::digest::SavingsSummary;
use ratatui::{Frame, layout::Rect};
use std::rc::Rc;
use tmt_cli_style::Role;

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(super) enum Field {
    Agent,
    State,
    Activity,
    Tokens,
    /// The supplier's saved token estimate for the selected window.
    Saved,
    Held,
    Mode,
}

/// Columns a pane may leave out for width, in the order the hint names them.
const OPTIONAL: [(Field, &str); 2] = [
    (Field::Activity, "activity"),
    (Field::Mode, "delivery overrides"),
];

pub(super) fn tracks(width: u16, unit: SavingsUnit) -> Vec<(Field, u16)> {
    use Field::*;
    let _ = unit; // The unit affects window totals, never the list's fixed columns.
    let mut fields = vec![(Agent, 19u16), (State, 11u16), (Tokens, 7)];
    if width >= 64 {
        fields.push((Activity, if width >= 84 { 16 } else { 8 }));
    }
    fields.extend([(Saved, 7), (Held, 5)]);
    if width >= 54 {
        fields.push((Mode, 8));
    }

    // Agent names yield first. Metrics are either whole or omitted.
    fields[0].1 = fields[0]
        .1
        .saturating_sub(span(&fields).saturating_sub(width));
    let mut used = 0;
    fields.retain(|(_, w)| {
        let fits = *w > 0 && used + *w <= width;
        if fits {
            used += *w + 1;
        }
        fits
    });
    fields
}

/// Cells the tracks take with one-cell gaps.
fn span(fields: &[(Field, u16)]) -> u16 {
    fields
        .iter()
        .map(|(_, w)| w + 1)
        .sum::<u16>()
        .saturating_sub(1)
}

/// Names the columns `width` leaves out and the width that shows them all, or counts them when
/// the names do not fit `room`; `None` when none is missing. A unit choice is not a missing
/// column: the totals unit never changes the list.
pub(super) fn narrow_hint(width: u16, unit: SavingsUnit, room: usize) -> Option<String> {
    let shown = tracks(width, unit);
    let all = tracks(u16::MAX, unit);
    let missing: Vec<_> = OPTIONAL
        .iter()
        .filter(|(field, _)| {
            all.iter().any(|(other, _)| other == field)
                && !shown.iter().any(|(other, _)| other == field)
        })
        .map(|(_, name)| *name)
        .collect();
    let (last, rest) = missing.split_last()?;
    let names = if rest.is_empty() {
        (*last).to_owned()
    } else {
        format!("{} and {last}", rest.join(", "))
    };
    let named = format!("Widen to {} columns for {names}.", span(&all));
    if unicode_width::UnicodeWidthStr::width(named.as_str()) <= room || rest.is_empty() {
        Some(named)
    } else {
        Some(format!(
            "Widen to {} columns for {} more columns.",
            span(&all),
            missing.len()
        ))
    }
}
/// The width the table's tracks fit in this frame; `None` while the list is not painted.
#[cfg(test)]
pub(super) fn painted_width(app: &App) -> Option<u16> {
    crate::board::activity_tab::usage_area(app, app.conversation.borrow().area)
        .map(super::render::content_area)
        .filter(|inside| !inside.is_empty())
        .map(|inside| inside.width)
}
fn selection_underlay(grid: &mut tmt_tui::components::design_system::CellGrid, width: u16) {
    for x in 0..width {
        if let Some(mut cell) = grid.get(x, 0).cloned() {
            cell.underlay = Some(Role::Selection);
            grid.set(x, 0, cell);
        }
    }
}
pub(super) fn paint(frame: &mut Frame, app: &App, area: Rect) {
    let mut inside = super::render::pane_frame_with_note(
        frame,
        app,
        area,
        Pane::Rows,
        "Agents by TOK",
        Some("/ Search"),
    );
    // A closed Activity area is its heading alone.
    if inside.is_empty() || area.height < 2 {
        return;
    }
    let unit = app.savings_unit();
    let fields = tracks(inside.width, unit);
    let columns = fields
        .iter()
        .map(|(field, width)| {
            let caption = match field {
                Field::Agent => "AGENT".to_owned(),
                Field::State => "STATE".to_owned(),
                Field::Activity => String::new(),
                Field::Tokens => "TOK".to_owned(),
                Field::Saved => "SAVED".to_owned(),
                Field::Held => "HELD".to_owned(),
                Field::Mode => String::new(),
            };
            tmt_tui::components::design_system::TotalsColumn {
                header: fit(&caption, usize::from(*width)),
                width: *width,
                role: tmt_tui::components::design_system::Token(Role::Text),
                right_aligned: false,
            }
        })
        .collect();
    {
        use ds::Component;
        use tmt_tui::components::design_system as ds;
        super::paint_grid(
            frame,
            app,
            Rect::new(inside.x, inside.y, inside.width, 1),
            |grid| {
                ds::TotalsTable::render(
                    &ds::TotalsTableProps {
                        columns,
                        rows: vec![],
                    },
                    ds::Rect {
                        x: 0,
                        y: 0,
                        width: inside.width,
                        height: 1,
                    },
                    grid,
                );
            },
        );
    }
    inside.y += 1;
    inside.height -= 1;
    let rows = app.workspace_rows();
    let report = metrics::report(app);
    let peak = rows.iter().filter_map(|row| row.usage).max().unwrap_or(0);
    let active = active_rows(app, &rows);
    let (shown, collapsed) = (active.len(), rows.len().saturating_sub(active.len()));
    let display = if collapsed > 0 {
        format!("{collapsed} without recent usage or a usage source · {shown} shown")
    } else {
        format!("{shown} rows")
    };
    // In Activity's left column a wider terminal does not bring the hidden columns back.
    let footer = (!crate::board::activity_tab::two_columns(app, frame.area()))
        .then(|| narrow_hint(inside.width, unit, usize::from(inside.width)))
        .flatten()
        .map_or(display.clone(), |hint| format!("{display} · {hint}"));
    if inside.height > 1 && !footer.is_empty() {
        use ds::Component;
        use tmt_tui::components::design_system as ds;
        super::paint_grid(
            frame,
            app,
            Rect::new(inside.x, inside.bottom() - 1, inside.width, 1),
            |grid| {
                ds::Text::render(
                    &ds::TextProps {
                        spans: vec![ds::TextSpan {
                            text: fit(&footer, usize::from(inside.width)),
                            role: ds::Token(Role::Muted),
                            bold: false,
                        }],
                    },
                    ds::Rect {
                        x: 0,
                        y: 0,
                        width: inside.width,
                        height: 1,
                    },
                    grid,
                );
            },
        );
        inside.height -= 1;
    }
    if app.follow
        && let Some(index) = active
            .iter()
            .position(|&index| Some(&rows[index].target) == app.workspace.selected.as_ref())
    {
        app.scrolls
            .reveal_range(Pane::Rows, index..index + 1, inside, shown);
    }
    {
        let mut starts = app.row_starts.borrow_mut();
        starts.clear();
        starts.extend(0..shown);
    }
    let marked = crate::board::orchestration::context::rule_members(app);
    app.scrolls.show_paint(
        frame,
        Pane::Rows,
        inside,
        shown.max(1),
        app.look(),
        |frame, viewport, offset| {
            for (slot_index, &index) in active
                .iter()
                .enumerate()
                .skip(offset)
                .take(usize::from(viewport.height))
            {
                let row = &rows[index];
                let cell = Rect::new(
                    viewport.x,
                    viewport.y + (slot_index - offset) as u16,
                    viewport.width,
                    1,
                );
                let selected = Some(&row.target) == app.workspace.selected.as_ref();
                use ds::Component;
                use tmt_tui::components::design_system as ds;
                let mut state = None;
                let mut meter = None;
                super::paint_grid(frame, app, cell, |grid| {
                    let row_ids = metrics::identities(row, &rows);
                    let reading = metrics::tokens(report, &row_ids);
                    // Tokens and percent read one supplied summary per row.
                    let row_saved = fields
                        .iter()
                        .any(|(field, _)| matches!(field, Field::Saved))
                        .then(|| row_savings(app, row, &row_ids));
                    let mut x = cell.x;
                    for (field, width) in &fields {
                        let slot = Rect::new(x, cell.y, *width, 1).intersection(cell);
                        x += width + 1;
                        if slot.width != *width {
                            continue;
                        }
                        if matches!(field, Field::Activity) {
                            meter = Some(slot);
                        }
                        if selected && matches!(field, Field::Activity) {
                            app.selection_ink_regions.borrow_mut().push(slot);
                        }
                        if matches!(field, Field::State)
                            && let Some(label) = app.activity_label(row)
                        {
                            use unicode_width::UnicodeWidthStr;
                            let projection = crate::board::workspace::columns::activity_projection(
                                app,
                                row,
                                &label,
                                usize::from(slot.width),
                            );
                            let primary = projection
                                .primary
                                .iter()
                                .map(|span| span.text.width())
                                .sum::<usize>() as u16;
                            let task = projection.task.as_ref().map_or(0, |span| {
                                (span.text.width() as u16).min(slot.width.saturating_sub(primary))
                            });
                            let todo = projection
                                .todo
                                .as_ref()
                                .map_or(0, |span| span.text.width() as u16);
                            let mut spans: Vec<_> = projection
                                .primary
                                .into_iter()
                                .chain(projection.task)
                                .chain(projection.todo)
                                .collect();
                            crate::board::workspace::columns::activity_selection(
                                &mut spans, app, selected,
                            );
                            ds::Text::render(
                                &ds::TextProps { spans },
                                ds::Rect {
                                    x: slot.x - cell.x,
                                    y: 0,
                                    width: slot
                                        .width
                                        .min(primary.saturating_add(task).saturating_add(todo)),
                                    height: 1,
                                },
                                grid,
                            );
                            state = Some((slot, primary, task));
                            continue;
                        }
                        if matches!(field, Field::Activity | Field::Tokens | Field::Saved)
                            && report.is_some_and(|report| {
                                row_ids.iter().all(|id| {
                                    report.seat(id).is_none()
                                        && report
                                            .unavailable
                                            .iter()
                                            .any(|missing| missing.who.id.as_deref() == Some(*id))
                                })
                            })
                        {
                            if matches!(field, Field::Activity) {
                                ds::ActivityCells::render(
                                    &ds::ActivityCellsProps {
                                        values: vec![None; usize::from(slot.width)],
                                        selected,
                                    },
                                    ds::Rect {
                                        x: slot.x - cell.x,
                                        y: 0,
                                        width: slot.width,
                                        height: 1,
                                    },
                                    grid,
                                );
                            }
                            if matches!(field, Field::Tokens) {
                                let end = fields
                                    .iter()
                                    .scan(cell.x, |x, (f, w)| {
                                        let start = *x;
                                        *x += *w + 1;
                                        Some((f, start + w))
                                    })
                                    .filter(|(f, _)| {
                                        matches!(f, Field::Activity | Field::Tokens | Field::Saved)
                                    })
                                    .map(|(_, end)| end)
                                    .max()
                                    .unwrap_or(slot.right());
                                ds::Text::render(
                                    &ds::TextProps {
                                        spans: vec![ds::TextSpan {
                                            text: "no usage source".into(),
                                            role: ds::Token(Role::Dim),
                                            bold: false,
                                        }],
                                    },
                                    ds::Rect {
                                        x: slot.x - cell.x,
                                        y: 0,
                                        width: end.min(cell.right()).saturating_sub(slot.x),
                                        height: 1,
                                    },
                                    grid,
                                );
                            }
                            continue;
                        }
                        if matches!(field, Field::Activity) {
                            let ratio = row.usage.filter(|_| peak > 0).map(|value| {
                                (u128::from(value) * u128::from(slot.width) / u128::from(peak))
                                    as usize
                            });
                            let values = (0..usize::from(slot.width))
                                .map(|column| ratio.map(|filled| u64::from(column < filled)))
                                .collect::<Vec<_>>();
                            ds::ActivityCells::render(
                                &ds::ActivityCellsProps { values, selected },
                                ds::Rect {
                                    x: slot.x - cell.x,
                                    y: 0,
                                    width: slot.width,
                                    height: 1,
                                },
                                grid,
                            );
                        } else {
                            let text = match (field, &row_saved) {
                                (Field::Saved, Some(summary)) => {
                                    saved(summary, SavingsUnit::Tokens)
                                }
                                _ => value(app, row, *field, reading, &row_ids),
                            };
                            // Numeric tracks never show a clipped amount.
                            let text = if matches!(field, Field::Tokens | Field::Saved)
                                && unicode_width::UnicodeWidthStr::width(text.as_str())
                                    > usize::from(*width)
                            {
                                "—".into()
                            } else {
                                fit(
                                    &crate::board::notes::single_line(&text),
                                    usize::from(*width),
                                )
                            };
                            ds::Text::render(
                                &ds::TextProps {
                                    spans: vec![ds::TextSpan {
                                        text,
                                        role: ds::Token(match field {
                                            Field::Agent | Field::Tokens if !selected => match &row
                                                .target
                                            {
                                                crate::board::workspace::OpsTarget::Member {
                                                    identity_id,
                                                    ..
                                                } => crate::board::pulse::harness(app, identity_id),
                                                _ => Role::Text,
                                            },
                                            Field::Saved => Role::Working,
                                            Field::Held => Role::Waiting,
                                            _ => Role::Text,
                                        }),
                                        bold: false,
                                    }],
                                },
                                ds::Rect {
                                    x: slot.x - cell.x,
                                    y: 0,
                                    width: slot.width,
                                    height: 1,
                                },
                                grid,
                            );
                        }
                    }
                    if selected {
                        selection_underlay(grid, cell.width);
                    }
                });
                if let Some(slot) = meter
                    && let crate::board::workspace::OpsTarget::Member { identity_id, .. } =
                        &row.target
                {
                    crate::board::pulse::member_bar(
                        app,
                        frame.buffer_mut(),
                        slot,
                        identity_id,
                        selected,
                    );
                }
                if let Some((slot, primary, task)) = state {
                    crate::board::workspace::columns::record_activity_geometry(
                        app, row, slot, primary, task,
                    );
                }
                // ▌ marks the agents the selected rule applies to.
                if let crate::board::workspace::OpsTarget::Member { identity_id, .. } = &row.target
                    && marked.contains(identity_id)
                    && !cell.is_empty()
                {
                    // In the row's left padding, so the name stays whole.
                    frame.buffer_mut()[(cell.x.saturating_sub(2).max(area.x), cell.y)]
                        .set_symbol("▌")
                        .set_style(app.look().role(Role::Accent));
                }
                app.hits.borrow_mut().push(Hit {
                    x: cell.x,
                    y: cell.y,
                    width: cell.width,
                    target: HitTarget::Row(index),
                });
            }
        },
    );
}
pub(super) fn active_rows(app: &App, rows: &[OpsTreeRow]) -> Vec<usize> {
    use crate::config::DigestWindow;
    let report = metrics::report(app);
    rows.iter()
        .enumerate()
        .filter_map(|(index, row)| {
            if Some(&row.target) == app.workspace.selected.as_ref() {
                return Some(index);
            }
            let Some((id, report)) = metrics::id(row).zip(report) else {
                return Some(index);
            };
            let collapse = match report.seat(id) {
                None => report
                    .unavailable
                    .iter()
                    .any(|missing| missing.who.id.as_deref() == Some(id)),
                Some(seat) => seat.window_series.as_ref().is_some_and(|series| {
                    let count = if app.digest_window() == DigestWindow::Day {
                        24
                    } else {
                        1
                    };
                    series.points.len() >= count
                        && series
                            .points
                            .iter()
                            .rev()
                            .take(count)
                            .all(|point| point.complete && point.tokens == 0)
                }),
            };
            (!collapse).then_some(index)
        })
        .collect()
}

fn value(
    app: &App,
    row: &OpsTreeRow,
    field: Field,
    reading: Option<(u128, bool)>,
    ids: &[&str],
) -> String {
    match field {
        Field::Agent => row.title.clone(),
        Field::State => "—".into(),
        Field::Activity => unreachable!(),
        Field::Tokens => metrics::token_text(reading),
        Field::Saved => unreachable!(),
        Field::Mode => metrics::id(row)
            .and_then(|id| app.orchestration.delivery_tag(id))
            .unwrap_or_default(),
        Field::Held => metrics::held(app, ids)
            .filter(|count| *count > 0)
            .map_or_else(String::new, |count| count.to_string()),
    }
}

/// A member's own estimate is one status lookup; `all` reads the sum the summary tiles show.
fn row_savings(app: &App, row: &OpsTreeRow, ids: &[&str]) -> Rc<SavingsSummary> {
    if metrics::id(row).is_some() {
        Rc::new(metrics::savings(app, ids))
    } else {
        super::savings(app)
    }
}

/// One unit's amount: missing or uncombinable values read `—`, a known zero reads `0`, and a
/// sum that leaves members out reads as a lower bound, like TOK. A percent is a ratio, not a
/// sum, so it is never marked as a bound.
pub(super) fn saved(summary: &SavingsSummary, unit: SavingsUnit) -> String {
    let (amount, included) = match unit {
        SavingsUnit::Tokens => (
            summary
                .tokens
                .map(|tokens| crate::source::tokens(u128::from(tokens))),
            summary.included,
        ),
        SavingsUnit::Percent => {
            return summary
                .percent
                .value
                .map_or("—".into(), crate::board::savings::percent_text);
        }
        SavingsUnit::Cost => (
            summary.cost.value.map(crate::board::savings::usd_compact),
            summary.cost.included,
        ),
    };
    amount.map_or("—".into(), |amount| {
        let bound = if included < summary.total { "≥" } else { "" };
        format!("{bound}{amount}")
    })
}
