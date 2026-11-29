//! Digest window controls, aligned TOK bars and totals over admitted, held evidence.
use super::{metrics, model};
use crate::{
    board::{
        app::{App, Choice},
        buttons::Button,
        usage_report::View,
    },
    config::SavingsUnit,
    labels::digest::SavingsSummary,
};
use ratatui::{
    Frame,
    layout::Rect,
    style::{Modifier, Style},
    text::{Line, Span},
};
use tmt_cli_style::{Role, grid::Align};
use tmt_tui::components::strip;
use unicode_width::UnicodeWidthStr;

pub(super) fn height(_app: &App, _width: u16, available: u16) -> u16 {
    if available >= 18 { 7 } else { 3.min(available) }
}

/// One unit's amount without its coverage: a conflict names itself, missing is `—`.
fn amount(summary: &SavingsSummary, unit: SavingsUnit) -> String {
    let (value, _, conflict) = crate::board::savings::savings_value(summary, unit);
    let value = conflict
        .map(str::to_owned)
        .or(value)
        .unwrap_or_else(|| "—".into());
    value.trim_end_matches(" at list price").to_owned()
}

/// One bucket is observed usage plus estimated avoided input, with saved at its base.
#[derive(Clone)]
pub(in crate::board) struct Bucket {
    pub used: Option<u64>,
    pub saved: Option<u64>,
}
pub(super) fn capture_buckets(app: &App, ids: &[&str]) -> Vec<Bucket> {
    let Some(report) = metrics::report(app) else {
        return Vec::new();
    };
    let Some(first) = ids
        .iter()
        .find_map(|id| report.seat(id)?.window_series.as_ref())
    else {
        let count = match app.digest_window() {
            crate::config::DigestWindow::Day => 24,
            crate::config::DigestWindow::Week => 7,
            crate::config::DigestWindow::Month => 30,
        };
        return vec![
            Bucket {
                used: None,
                saved: None
            };
            count
        ];
    };
    if ids
        .iter()
        .filter_map(|id| report.seat(id)?.window_series.as_ref())
        .any(|series| !super::metrics::series_aligned(series, first))
    {
        return vec![
            Bucket {
                used: None,
                saved: None
            };
            first.points.len()
        ];
    }
    let status = app
        .labels
        .digest()
        .filter(|(_, stale)| !*stale)
        .map(|(status, _)| status);
    (0..first.points.len())
        .map(|i| {
            let from = first.from_ms + i as u64 * first.bucket_ms;
            let mut used = None;
            let mut saved = None;
            let (mut used_overflow, mut saved_overflow) = (false, false);
            for id in ids {
                // No usage source contributes nothing; the aggregate's coverage
                // marker still makes that missing evidence visible.
                if report.seat(id).is_none() {
                    continue;
                }
                let point = report
                    .seat(id)
                    .and_then(|seat| seat.window_series.as_ref())
                    .filter(|series| super::metrics::series_aligned(series, first))
                    .and_then(|series| series.points.get(i));
                if let Some(point) = point.filter(|point| point.complete) {
                    match used.unwrap_or(0u64).checked_add(point.tokens) {
                        Some(sum) => used = Some(sum),
                        None => used_overflow = true,
                    }
                }
                let value = status
                    .and_then(|status| status.members.get(*id))
                    .and_then(|member| member.savings.as_ref());
                let value = value
                    .filter(|s| s.window == app.digest_window())
                    .and_then(|s| s.series.as_ref())
                    .and_then(|points| {
                        points.iter().find(|point| {
                            point.from_ms == from && point.to_ms == from + first.bucket_ms
                        })
                    });
                if let Some(value) = value
                    .filter(|_| point.is_some_and(|point| point.complete))
                    .filter(|point| point.complete)
                    .and_then(|point| point.tokens)
                {
                    match saved.unwrap_or(0u64).checked_add(value) {
                        Some(sum) => saved = Some(sum),
                        None => saved_overflow = true,
                    }
                }
            }
            Bucket {
                used: if used_overflow { None } else { used },
                saved: if saved_overflow { None } else { saved },
            }
        })
        .collect()
}

pub(super) fn paint(frame: &mut Frame, app: &App, area: Rect) {
    if area.is_empty() {
        return;
    }
    super::allowance::forget(app);
    status_row(frame, app, Rect { height: 1, ..area });
    let row = |offset| {
        Rect::new(
            area.x,
            area.y + offset,
            area.width,
            u16::from(offset < area.height),
        )
    };
    let sum = super::savings(app);
    let saved = amount(&sum, SavingsUnit::Tokens);
    let cost = sum
        .cost
        .value
        .map(|_| format!("  ·  {} at list price", amount(&sum, SavingsUnit::Cost)))
        .unwrap_or_default();
    let evidence = if let Some(percent) = &sum.percent.value {
        let percent = crate::board::savings::percent_text(*percent);
        if sum.percent.included < sum.total {
            format!(
                "  ·  {percent} · data incomplete ({}/{} agents)",
                sum.percent.included, sum.total
            )
        } else {
            format!("  ·  {percent}")
        }
    } else {
        let detail = crate::board::savings::savings_value(&sum, SavingsUnit::Percent);
        format!(
            "  ·  data incomplete ({})",
            detail.2.unwrap_or("no comparable input coverage")
        )
    };
    let green = app.look().role(Role::Working).add_modifier(Modifier::BOLD);
    let label = if app.digest_cost && !cost.is_empty() {
        format!("{} saved", amount(&sum, SavingsUnit::Cost))
    } else {
        format!("{saved} TOK saved")
    };
    let tail = if app.digest_cost && !cost.is_empty() {
        format!("  ·  {saved} TOK · list price{evidence}")
    } else {
        format!("{cost}{evidence}")
    };
    if area.height > 1 {
        strip::paint_left(
            frame.buffer_mut(),
            row(1),
            Line::from(vec![
                Span::styled(label, green),
                Span::styled(tail, app.look().role(Role::Muted)),
            ]),
        );
    }
    let buckets = super::chart_buckets(app);
    if area.height < 7 {
        super::allowance::paint_inline(frame, app, row(2));
        return;
    }
    let each = app.digest_each.max(1);
    let each = if buckets.len().is_multiple_of(each) {
        each
    } else {
        1
    };
    let grouped = buckets
        .chunks(each)
        .map(|chunk| {
            (
                chunk
                    .iter()
                    .try_fold(0u64, |sum, point| sum.checked_add(point.used?)),
                chunk
                    .iter()
                    .try_fold(0u64, |sum, point| sum.checked_add(point.saved?)),
            )
        })
        .collect::<Vec<_>>();
    let muted = app.look().role(Role::Muted);
    let mut legend = vec![
        Span::styled("█", app.look().role(Role::Text)),
        Span::styled(" used  ", muted),
        Span::styled("█", app.look().role(Role::Working)),
        Span::styled(" saved", muted),
    ];
    if app.orchestration.focus() == crate::board::orchestration::Section::Chart {
        legend.push(Span::styled(" · ←→ select bucket", muted));
    }
    strip::paint_left(frame.buffer_mut(), row(2), Line::from(legend));
    crate::board::spark_row::stacked(
        frame.buffer_mut(),
        Rect {
            height: 2,
            ..row(3)
        },
        &grouped,
        app.look(),
    );
    if let Some((used, saved)) =
        grouped.get((app.orchestration.bucket / each).min(grouped.len().saturating_sub(1)))
    {
        let index = (app.orchestration.bucket / each).min(grouped.len() - 1);
        let number = |value: &Option<u64>| {
            value
                .map(u128::from)
                .map_or_else(|| "—".into(), crate::source::tokens)
        };
        let top = top_agent(app, index * each, each).unwrap_or_else(|| "—".into());
        paint_text(
            frame,
            app,
            row(5),
            format!(
                "Bucket {}/{} · {} TOK used · {} TOK saved · top {top}",
                index + 1,
                grouped.len(),
                number(used),
                number(saved)
            ),
            Role::Text,
        );
    }
    super::allowance::paint_inline(frame, app, row(6));
}

fn top_agent(app: &App, start: usize, count: usize) -> Option<String> {
    let report = metrics::report(app)?;
    let rows = app.workspace_rows();
    let mut totals = Vec::new();
    let mut bounds = None;
    for row in rows.iter() {
        let Some(id) = metrics::id(row) else {
            continue;
        };
        let series = report.seat(id)?.window_series.as_ref()?;
        let range = (series.from_ms, series.bucket_ms, series.points.len());
        if *bounds.get_or_insert(range) != range {
            return None;
        }
        let total =
            series
                .points
                .get(start..start + count)?
                .iter()
                .try_fold(0u64, |sum, point| {
                    point
                        .complete
                        .then(|| sum.checked_add(point.tokens))
                        .flatten()
                })?;
        totals.push((total, &row.title));
    }
    totals
        .into_iter()
        .filter(|(total, _)| *total > 0)
        .max_by(|(a, name_a), (b, name_b)| a.cmp(b).then_with(|| name_b.cmp(name_a)))
        .map(|(_, name)| name.clone())
}

fn paint_text(frame: &mut Frame, app: &App, area: Rect, text: String, role: Role) {
    use ds::Component;
    use tmt_tui::components::design_system as ds;
    super::paint_grid(frame, app, area, |grid| {
        ds::Text::render(
            &ds::TextProps {
                spans: vec![ds::TextSpan {
                    text: crate::board::view::fit(&text, usize::from(area.width)),
                    role: ds::Token(role),
                    bold: false,
                }],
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
}
fn status_row(frame: &mut Frame, app: &App, area: Rect) {
    let look = app.look();
    let window = format!("{} ▾", app.digest_window().label());
    let chip = |label: &str| label.width() as u16 + 2;
    let native = if app.digest_window() == crate::config::DigestWindow::Day {
        "h"
    } else {
        "d"
    };
    let each = format!("{}{} per bar ▾", app.digest_each.max(1), native);
    let unit = "TOK    $";
    let right = "Range ".width() as u16 + chip(&window) + chip(&each) + chip(unit) + 4;
    let start = area.right().saturating_sub(right).max(area.x);
    let mut x = start;
    let text = |frame: &mut Frame, x: &mut u16, text: &str| {
        strip::paint_left(
            frame.buffer_mut(),
            Rect::new(*x, area.y, area.right().saturating_sub(*x), 1),
            Line::styled(text.to_owned(), look.role(Role::Muted)),
        );
        *x = x.saturating_add(text.width() as u16);
    };
    let button = |frame: &mut Frame, x: &mut u16, label: &str, choice: Choice| {
        let rect = crate::board::buttons::paint(
            app,
            frame.buffer_mut(),
            Rect::new(*x, area.y, area.right().saturating_sub(*x), 1),
            &[Button::secondary(label)],
            Align::Left,
            None,
        )[0];
        if let Some(rect) = rect {
            app.workspace_strip_hits.borrow_mut().push((rect, choice));
            *x = rect.right();
        }
    };
    text(frame, &mut x, "Range ");
    button(frame, &mut x, &window, Choice::DigestWindowMenu);
    x = x.saturating_add(3);
    button(frame, &mut x, &each, Choice::DigestBarsMenu);
    {
        use ds::Component;
        use tmt_tui::components::design_system as ds;
        let unit_area = Rect::new(x, area.y, area.right().saturating_sub(x), 1);
        let mut hits = Vec::new();
        super::paint_grid(frame, app, unit_area, |grid| {
            hits = ds::ChipRow::render(
                &ds::ChipRowProps {
                    label: String::new(),
                    chips: vec![
                        ds::Chip {
                            id: 0,
                            label: "TOK".into(),
                            gap: "  ".into(),
                            enabled: true,
                        },
                        ds::Chip {
                            id: 1,
                            label: "$".into(),
                            gap: String::new(),
                            enabled: true,
                        },
                    ],
                    selected: Some(usize::from(app.digest_cost)),
                    cursor: None,
                    active: false,
                },
                ds::Rect {
                    x: 0,
                    y: 0,
                    width: unit_area.width,
                    height: 1,
                },
                grid,
            );
        });
        for (rect, id) in hits {
            if (id == 1) != app.digest_cost {
                app.workspace_strip_hits.borrow_mut().push((
                    Rect::new(
                        unit_area.x + rect.x,
                        unit_area.y + rect.y,
                        rect.width,
                        rect.height,
                    ),
                    Choice::SavingsUnit,
                ));
            }
        }
    }

    let left = Rect::new(area.x, area.y, start.saturating_sub(area.x + 2), 1);
    let mut parts: Vec<(String, Role, Option<Choice>)> = Vec::new();
    // Health comes before the optional fields so a short row keeps it.
    if let Some(notice) = model::tick_notice(&app.labels) {
        parts.push((notice, Role::Waiting, None));
    }
    if app.labels.digest().is_none() {
        parts.push(("unavailable".into(), Role::Muted, None));
    }
    if app.loading() {
        parts.push(("Loading workspace…".into(), Role::Muted, None));
    }
    let usage = match app.usage_report.view_for(app.digest_range()) {
        View::Loading => "Usage loading…",
        View::Failed(reason) if !reason.is_empty() => {
            parts.push((format!("Usage unavailable · {reason}"), Role::Muted, None));
            ""
        }
        View::Failed(_) => "Usage unavailable",
        View::Report(_) if app.usage_report.refresh_error(app.digest_range()).is_some() => {
            "Usage stale · refresh failed"
        }
        _ => "",
    };
    if !usage.is_empty() {
        parts.push((usage.into(), Role::Text, None));
    }
    if let Some((status, stale)) = app.labels.digest() {
        if stale {
            parts.push(("stale".into(), Role::Waiting, None));
        }
        if let Some(global) = status.global.as_ref() {
            let text = global
                .text
                .trim_start_matches("Digest:")
                .trim_start_matches("Digest ")
                .trim_start()
                .trim_start_matches(['●', '○'])
                .trim();
            let ascii = matches!(
                app.cron_glyphs,
                crate::board::overview::cron_counts::GlyphSet::Ascii
            );
            let mark = match (global.enabled, ascii) {
                (true, false) => "●",
                (false, false) => "○",
                (true, true) => "*",
                (false, true) => "o",
            };
            parts.push((format!("{mark} {text}"), Role::Text, None));
        }
        parts.push((format!("{} held", super::held_text(app)), Role::Text, None));
        if let Some(tick) = status.tick {
            let zone = app.local_zone.clone().unwrap_or(jiff::tz::TimeZone::UTC);
            let at = model::observation_clock(tick.last_at_ms, crate::status::now_ms(), &zone);
            parts.push((format!("last tick {at}"), Role::Muted, None));
        }
    }
    // The supplier's own switch text usually names Digest already; the row names it once.
    let named = parts
        .iter()
        .any(|(text, _, choice)| choice.is_some() && text.starts_with("Digest"));
    let lead = if named { "" } else { "Digest " };
    let mut spans = vec![Span::styled(lead, strong(app))];
    let mut used = lead.width();
    let mut first = true;
    for (text, role, choice) in parts {
        let gap = if first { 0 } else { 3 };
        if used + gap + text.width() > usize::from(left.width) {
            continue;
        }
        if gap > 0 {
            spans.push(Span::styled(" · ", look.role(Role::Muted)));
        }
        if let Some(choice) = choice {
            app.workspace_strip_hits.borrow_mut().push((
                Rect::new(left.x + (used + gap) as u16, left.y, text.width() as u16, 1),
                choice,
            ));
        }
        used += gap + text.width();
        first = false;
        spans.push(Span::styled(text, look.role(role)));
    }
    strip::paint_left(frame.buffer_mut(), left, Line::from(spans));
}

/// Values read as bright bold text; states keep their mark and word, never a colour.
fn strong(app: &App) -> Style {
    app.look().role(Role::Text).add_modifier(Modifier::BOLD)
}
