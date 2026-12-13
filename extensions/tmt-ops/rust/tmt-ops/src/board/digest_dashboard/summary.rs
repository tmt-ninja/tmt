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
use tmt_cli_style::{Role, grid::Align, mark::Mark};
use tmt_tui::components::strip;
use unicode_width::UnicodeWidthStr;

/// The band height that draws the chart.
pub(super) const CHART_BAND: u16 = 8;

pub(super) fn height(_app: &App, _width: u16, available: u16) -> u16 {
    if available >= 18 {
        CHART_BAND
    } else {
        3.min(available)
    }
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

/// One bar of the window: observed usage and estimated avoided input over `[from_ms, to_ms)`.
#[derive(Clone)]
pub(in crate::board) struct Bar {
    pub from_ms: u64,
    pub to_ms: u64,
    pub used: Option<u64>,
    pub saved: Option<u64>,
}
pub(super) fn capture_bars(app: &App, ids: &[&str]) -> Vec<Bar> {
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
            Bar {
                from_ms: 0,
                to_ms: 0,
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
            Bar {
                from_ms: 0,
                to_ms: 0,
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
            Bar {
                from_ms: from,
                to_ms: from + first.bucket_ms,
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
    if area.height < CHART_BAND {
        super::allowance::paint_inline(frame, app, row(2));
        return;
    }
    let chart = Rect {
        y: area.y + 2,
        height: 4,
        ..area
    };
    let bars = grouped(app, chart.width);
    app.orchestration.chart_bars.set(bars.len());
    let selected = app.orchestration.selected_bar(bars.len());
    let focused = app.orchestration.focus() == crate::board::orchestration::Section::Chart;
    paint_chart(frame, app, chart, &bars, selected.filter(|_| focused));
    // Placeholder bars before any aligned series carry no time span to name.
    if let Some(bar) = selected
        .and_then(|index| bars.get(index))
        .filter(|grouped| grouped.bar.to_ms > 0)
    {
        paint_text(frame, app, row(6), readout(app, bar), Role::Text);
    }
    super::allowance::paint_inline(frame, app, row(7));
}

/// A drawn bar: the window's bars from `start` for `count`, summed.
struct Grouped {
    bar: Bar,
    start: usize,
    count: usize,
}

const NAME_WIDTH: u16 = 8;

/// Bars per the chosen "per bar", coarsened to the next whole grouping when the
/// plot is narrower than one cell per bar (as the Agents chart resolves Auto).
fn grouped(app: &App, width: u16) -> Vec<Grouped> {
    let bars = super::chart_bars(app);
    let track = usize::from(width)
        .saturating_sub(crate::board::spark_row::minimum_width(&rows_data(&[], NAME_WIDTH, 1)) - 1);
    let count = bars.len();
    let each = (app.digest_each.max(1)..=count.max(1))
        .find(|each| count.is_multiple_of(*each) && count / each <= track.max(1))
        .unwrap_or(count.max(1));
    bars.chunks(each)
        .enumerate()
        .map(|(index, chunk)| Grouped {
            bar: Bar {
                from_ms: chunk[0].from_ms,
                to_ms: chunk[chunk.len() - 1].to_ms,
                used: chunk
                    .iter()
                    .try_fold(0u64, |sum, bar| sum.checked_add(bar.used?)),
                saved: chunk
                    .iter()
                    .try_fold(0u64, |sum, bar| sum.checked_add(bar.saved?)),
            },
            start: index * each,
            count: chunk.len(),
        })
        .collect()
}

fn rows_data(
    rows: &[crate::board::spark_row::Row],
    name_width: u16,
    buckets: usize,
) -> crate::board::spark_row::Data {
    crate::board::spark_row::Data {
        rows: rows.to_vec(),
        name_width,
        share_caption: String::new(),
        show_axis: true,
        axis: Default::default(),
        buckets,
        no_data: false,
    }
}

/// Used and Saved as two rows of the shared usage chart, with its date axis and marker.
fn paint_chart(
    frame: &mut Frame,
    app: &App,
    area: Rect,
    bars: &[Grouped],
    selected: Option<usize>,
) {
    use crate::board::spark_row::{Row, Scene, scale};
    if bars.is_empty() {
        // Before the first usage read: the two named rows with no bars yet.
        let empty = |name: &str| Row {
            name: name.into(),
            values: vec![None],
            total: "—".into(),
            share: String::new(),
            muted: true,
            quota: false,
            role: None,
        };
        let mut data = rows_data(&[empty("Used"), empty("Saved")], NAME_WIDTH, 1);
        data.no_data = true;
        if let Ok(scene) = Scene::new(&data, area.width, 0) {
            let look = app.look();
            let plot = Rect::new(area.x, area.y, area.width, scene.rows().min(area.height));
            let mut buffer = ratatui::buffer::Buffer::empty(plot);
            if scene
                .paint(&mut buffer, &look.theme, look.depth, &[], None)
                .is_ok()
            {
                frame.buffer_mut().merge(&buffer);
            }
        }
        return;
    }
    let total = |pick: fn(&Bar) -> Option<u64>| {
        let known: Vec<u64> = bars
            .iter()
            .filter_map(|grouped| pick(&grouped.bar))
            .collect();
        if known.is_empty() {
            return "—".to_owned();
        }
        let sum = known.iter().map(|n| u128::from(*n)).sum::<u128>();
        let partial = known.len() < bars.len();
        format!(
            "{}{}",
            if partial { "~" } else { "" },
            crate::source::tokens(sum)
        )
    };
    let row = |name: &str, pick: fn(&Bar) -> Option<u64>| Row {
        name: name.into(),
        values: bars.iter().map(|grouped| pick(&grouped.bar)).collect(),
        total: total(pick),
        share: String::new(),
        muted: false,
        quota: false,
        role: None,
    };
    let mut data = rows_data(
        &[row("Used", |bar| bar.used), row("Saved", |bar| bar.saved)],
        NAME_WIDTH,
        bars.len(),
    );
    data.no_data = data
        .rows
        .iter()
        .all(|row| row.values.iter().all(Option::is_none));
    let starts: Vec<i64> = bars
        .iter()
        .map(|grouped| i64::try_from(grouped.bar.from_ms).unwrap_or(i64::MAX))
        .collect();
    let (range, each) = window_minutes(app, bars);
    data.axis = crate::board::overview::chart::host::axis_labels(
        range,
        each,
        &starts,
        0..bars.len(),
        &crate::board::overview::chart::host::zone(app),
    );
    let scale = scale(data.rows.iter().flat_map(|row| row.values.iter().copied())).unwrap_or(0);
    let Ok(scene) = Scene::with_scale(&data, area.width, 0, scale) else {
        return;
    };
    let look = app.look();
    let plot = Rect::new(area.x, area.y, area.width, scene.rows().min(area.height));
    let mut buffer = ratatui::buffer::Buffer::empty(plot);
    let Ok(hits) = scene.paint(&mut buffer, &look.theme, look.depth, &[], None) else {
        return;
    };
    let columns: Vec<(Rect, usize)> = hits
        .iter()
        .filter_map(|hit| {
            let (_, index) = hit.id?.last()?.rsplit_once("bar-")?;
            Some((
                Rect::new(
                    hit.rect.x.try_into().ok()?,
                    hit.rect.y.try_into().ok()?,
                    hit.rect.width.try_into().ok()?,
                    hit.rect.height.try_into().ok()?,
                ),
                index.parse().ok()?,
            ))
        })
        .collect();
    if crate::board::pulse::dashboard(app) {
        let mut chart = app.flow.chart.borrow_mut();
        for &(rect, index) in &columns {
            let Some(group) = bars.get(index) else {
                continue;
            };
            let area = rect.intersection(plot);
            if area.is_empty() {
                continue;
            }
            let saved = area.y == plot.y + 2;
            let bar = &group.bar;
            let ink = look.role(if saved { Role::Working } else { Role::Link });
            buffer.set_style(
                Rect::new(plot.x, area.y, NAME_WIDTH.min(plot.width), 1),
                ink,
            );
            let Some(value) = (if saved { bar.saved } else { bar.used }) else {
                continue;
            };
            if value > 0 {
                buffer.set_style(area, ink);
                if area.width >= 6 && index + 1 < bars.len() {
                    buffer[(area.right() - 1, area.y)].set_char(' ');
                }
            }
            chart.push(crate::board::pulse::ChartBar {
                area,
                saved,
                from: bar.from_ms,
                to: bar.to_ms,
                value,
                selected: selected == Some(index),
            });
        }
    }
    crate::board::overview::chart::host::mark_selected(
        &mut buffer,
        look,
        &hits,
        &columns,
        selected,
    );
    frame.buffer_mut().merge(&buffer);
}

/// The window and one drawn bar in minutes.
fn window_minutes(app: &App, bars: &[Grouped]) -> (u32, u32) {
    let range = match app.digest_window() {
        crate::config::DigestWindow::Day => 1_440,
        crate::config::DigestWindow::Week => 10_080,
        crate::config::DigestWindow::Month => 43_200,
    };
    (range, range / u32::try_from(bars.len().max(1)).unwrap_or(1))
}

/// The line under the chart names the selected bar: its time span, used, saved and
/// the agents that used most of it.
fn readout(app: &App, grouped: &Grouped) -> String {
    let zone = crate::board::overview::chart::host::zone(app);
    let stamp = |ms: u64, pattern: &str| {
        i64::try_from(ms)
            .ok()
            .and_then(|ms| jiff::Timestamp::from_millisecond(ms).ok())
            .map(|time| time.to_zoned(zone.clone()).strftime(pattern).to_string())
            .unwrap_or_else(|| "—".into())
    };
    let bar = &grouped.bar;
    let same_day = stamp(bar.from_ms, "%F") == stamp(bar.to_ms, "%F");
    let span = format!(
        "{}–{}",
        stamp(bar.from_ms, "%b %-d %H:%M"),
        stamp(bar.to_ms, if same_day { "%H:%M" } else { "%b %-d %H:%M" })
    );
    let number = |value: Option<u64>| {
        value
            .map(u128::from)
            .map_or_else(|| "—".into(), crate::source::tokens)
    };
    let most = top_agents(app, grouped.start, grouped.count);
    let most = if most.is_empty() {
        String::new()
    } else {
        format!(" · most: {}", most.join(", "))
    };
    format!(
        "▸ {span} · used {} · saved {}{most}",
        number(bar.used),
        number(bar.saved)
    )
}

fn top_agents(app: &App, start: usize, count: usize) -> Vec<String> {
    let Some(report) = metrics::report(app) else {
        return Vec::new();
    };
    let rows = app.workspace_rows();
    let mut totals = Vec::new();
    let mut bounds = None;
    for row in rows.iter() {
        let Some(id) = metrics::id(row) else {
            continue;
        };
        let Some(series) = report.seat(id).and_then(|seat| seat.window_series.as_ref()) else {
            return Vec::new();
        };
        let range = (series.from_ms, series.bucket_ms, series.points.len());
        if *bounds.get_or_insert(range) != range {
            return Vec::new();
        }
        let Some(total) = series.points.get(start..start + count).and_then(|points| {
            points.iter().try_fold(0u64, |sum, point| {
                point
                    .complete
                    .then(|| sum.checked_add(point.tokens))
                    .flatten()
            })
        }) else {
            return Vec::new();
        };
        totals.push((total, &row.title));
    }
    let all = totals.iter().map(|(n, _)| u128::from(*n)).sum::<u128>();
    totals.retain(|(total, _)| *total > 0);
    totals.sort_by(|(a, name_a), (b, name_b)| b.cmp(a).then_with(|| name_a.cmp(name_b)));
    totals
        .into_iter()
        .take(2)
        .map(|(total, name)| format!("{name} {}%", u128::from(total) * 100 / all.max(1)))
        .collect()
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
            // ● is only working (#7256): Digest on reads ✓ on.
            let mark = if global.enabled {
                Mark::Done
            } else {
                Mark::Offline
            };
            parts.push((
                format!("{} {text}", mark.glyph(app.glyphs)),
                Role::Text,
                None,
            ));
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
