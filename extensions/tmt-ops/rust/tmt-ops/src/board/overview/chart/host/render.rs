//! Inline and modal placement share one chart painter and semantic scene cache.
use super::*;
use ratatui::{Frame, buffer::Buffer};

fn display(app: &App, data: &Series, selection: Selection) -> super::super::model::Series {
    let mut view = project::display(data, selection).expect("validated interval projection");
    if app.shell.tab == OpsTab::Agents && quotas_visible(app) {
        for standing in app.limits.iter().flatten() {
            let name = standing.provider.board_name();
            // A row an account (or the unnamed sessions beside several) owns is named by it.
            if standing.provider.names_account() {
                view.names.insert(name.clone(), standing.provider.label());
            }
            view.drivers.insert(name);
        }
    }
    for name in &view.drivers {
        let driver = name.split('.').next().unwrap_or(name);
        view.roles
            .insert(name.clone(), app.references.driver_role(driver));
    }
    view
}
fn fits_chart(app: &App, data: &Series, selection: Selection, width: u16) -> bool {
    crate::board::spark_row::plot_layout(
        width,
        &project::spark_rows(&display(app, data, selection)),
        app.shell.tab == OpsTab::Agents && quotas_visible(app),
    )
    .0 > 0
}
fn resolve(app: &App, state: &mut State, width: u16, now: u64) {
    refresh(app, state, now);
    let rows = project::spark_rows(&display(
        app,
        state.observed.as_ref().unwrap(),
        state.selection,
    ));
    let (plot, _) = crate::board::spark_row::plot_layout(
        width,
        &rows,
        app.shell.tab == OpsTab::Agents && quotas_visible(app),
    );
    state.resolve_width(plot);
    refresh(app, state, now);
}
fn chart_rows(app: &App, data: &Series, selection: Selection) -> u16 {
    1 + Scene::rows_for(&project::spark_rows(&display(app, data, selection)))
}
pub(super) fn quotas_visible(app: &App) -> bool {
    crate::board::home::limits_enabled(app)
        && app
            .overview_panels()
            .shown(crate::config::OverviewPanel::Subscriptions)
        && app.limits.as_ref().is_none_or(|limits| !limits.is_empty())
}
fn title(app: &App, data: &Series, selection: Selection) -> String {
    let title = project::summary(data, selection.range_minutes);
    if history_pending(app) {
        format!("{title} · Updating usage…")
    } else {
        title
    }
}

fn history_pending(app: &App) -> bool {
    app.shell.tab == OpsTab::Agents && app.view.as_ref().is_some_and(|view| view.history_pending)
}

fn known_tools(app: &App) -> std::collections::BTreeSet<&str> {
    app.workspace_snapshot()
        .into_iter()
        .flat_map(|snapshot| snapshot.roster.members.keys())
        .filter_map(|id| app.references.agents.get(id)?.runtime.as_deref())
        .collect()
}

/// Quota accounts occupy rows in the same series as providers. Count the
/// displayed union once, and hold room for the time axis during an empty read.
fn reserve_overview_rows(app: &App, state: &mut State, data: &Series) -> u16 {
    let rows = project::spark_rows(&display(app, data, state.selection));
    let displayed = rows.rows.len().max(1).min(usize::from(MAX_REMEMBERED_ROWS)) as u16;
    let observed = !rows.no_data && app.view.as_ref().is_some_and(|view| !view.history_pending);
    let known_tools = known_tools(app).len().min(usize::from(MAX_REMEMBERED_ROWS)) as u16;
    let first = if state.remembered_rows.is_empty() {
        2
    } else {
        state.remembered_rows.len() as u16
    };
    state.reserved_rows = state
        .reserved_rows
        .max(displayed)
        .max(known_tools)
        .max(first);
    if observed
        && (!quotas_visible(app) || app.limits.is_some())
        && app.workspace_snapshot().is_some_and(|snapshot| {
            snapshot.roster.observation == crate::board::workspace::OpsObservation::Complete
        })
    {
        state.remembered_rows = rows
            .rows
            .iter()
            .take(usize::from(displayed))
            .map(|row| crate::board::view_state::usage_row_name(&row.name))
            .collect();
    }
    // Usage header, column headings, axis and a gap before the roster.
    state.reserved_rows + 4
}

/// Overview's full-width Usage band precedes the existing body panes. This
/// admission uses a fixed target minimum, so pane placement never recurses.
pub(in crate::board) fn overview_demand(app: &App, width: u16, height: u16, now: u64) -> u16 {
    if width == 0 || height <= 7 {
        return 0;
    }
    let mut state = app.usage_chart.borrow_mut();
    resolve(app, &mut state, width, now);
    let source = Rc::clone(state.observed.as_ref().expect("refreshed source"));
    let rows = reserve_overview_rows(app, &mut state, &source);
    if width >= 40 && height >= rows + 7 {
        rows
    } else {
        1
    }
}

pub(in crate::board) fn render_panel(frame: &mut Frame, app: &App, area: Rect, now: u64) {
    let look = app.look();
    let mut state = app.usage_chart.borrow_mut();
    state.hits.clear();
    state.visible = false;
    if area.is_empty() || app.workspace_snapshot().is_none() {
        state.hover = None;
        return;
    }
    state.visible = true;
    refresh(app, &mut state, now);
    let data = Rc::clone(state.observed.as_ref().unwrap());
    let positive = data
        .buckets
        .iter()
        .any(|bucket| bucket.tokens.is_some_and(|tokens| tokens > 0));
    let pending = history_pending(app);
    let painted = if !pending
        && (positive || app.shell.tab == OpsTab::Agents)
        && area.width >= 40
        && fits_chart(app, &data, state.selection, area.width)
        && area.height >= chart_rows(app, &data, state.selection)
    {
        if !data.buckets.iter().any(|bucket| bucket.tokens.is_some())
            && state.focus == Some(Focus::Bars)
        {
            state.release_focus();
        }
        paint_chart(frame, app, &mut state, area, look, now)
    } else {
        // Digest opens this chart explicitly. Its empty summary must retain
        // Range/Each focus between u and Enter, just like a populated chart.
        let release_focus = if pending {
            matches!(state.focus, Some(Focus::Bars | Focus::Quota))
        } else {
            !app.usage_controls
                && (app.shell.tab != OpsTab::Activity
                    || !matches!(state.focus, Some(Focus::Range | Focus::Each)))
        };
        if release_focus {
            state.release_focus();
        }
        let title = title(app, &data, state.selection);
        state.hits = controls::header(
            frame.buffer_mut(),
            area,
            state.selection,
            &title,
            app,
            None,
            state.each,
        );
        if pending {
            paint_pending(frame, app, &mut state, area, look)
        } else {
            1
        }
    };
    if app.shell.tab == OpsTab::Agents && area.height > painted + 1 {
        let placeholders = Rect::new(
            area.x,
            area.y + painted,
            area.width,
            area.height - painted - 1,
        );
        frame
            .buffer_mut()
            .set_style(placeholders, look.role(tmt_cli_style::Role::Dim));
    }
    if state.focus == Some(Focus::Quota)
        && !state
            .hits
            .iter()
            .any(|hit| matches!(hit.target, Target::Quota(_)))
    {
        state.release_focus();
    }
    if !app.modal_open() {
        app.frame_clocks
            .borrow_mut()
            .push(crate::board::view::ClockSurface::UsageChart);
    }
}
fn paint_pending(
    frame: &mut Frame,
    app: &App,
    state: &mut State,
    area: Rect,
    look: crate::look::Look,
) -> u16 {
    use crate::board::spark_row::{Data, Row, plot_layout};

    let slots = usize::from(area.height.saturating_sub(4).min(state.reserved_rows));
    if slots == 0 {
        return 1;
    }
    let names = if state.remembered_rows.is_empty() {
        known_tools(app).into_iter().map(project::label).collect()
    } else {
        state.remembered_rows.clone()
    };
    let name_width = names
        .iter()
        .take(slots)
        .map(|name| unicode_width::UnicodeWidthStr::width(name.as_str()).min(24) as u16)
        .fold(8, u16::max);
    let rows = names
        .into_iter()
        .chain(std::iter::repeat("—".into()))
        .take(slots)
        .map(|name| Row {
            name,
            values: vec![None],
            total: "—".into(),
            share: "—".into(),
            muted: true,
            quota: false,
            role: None,
        })
        .collect();
    let data = Data {
        rows,
        name_width,
        share_caption: "% of all".into(),
        show_axis: true,
        axis: crate::board::overview::chart::format::axis(state.selection.range_minutes),
        buckets: 1,
        no_data: true,
    };
    let (track, quota_width) = plot_layout(area.width, &data, quotas_visible(app));
    if track == 0 {
        return 1;
    }
    if state.scene.as_ref().is_none_or(|(key, width, _, scene)| {
        key != &data
            || *width != area.width
            || !scene.is_pending()
            || scene.quota_width() != quota_width
    }) {
        let scene =
            Scene::pending(&data, area.width, quota_width).expect("bounded pending spark rows");
        state.scene = Some((data, area.width, 0, scene));
    }
    let scene = &state.scene.as_ref().unwrap().3;
    let plot = Rect::new(area.x, area.y + 1, area.width, scene.rows());
    let mut buffer = Buffer::empty(plot);
    scene
        .paint(&mut buffer, &look.theme, look.depth, &[], None)
        .expect("bounded pending spark rows");
    frame.buffer_mut().merge(&buffer);
    1 + plot.height
}

pub(in crate::board) fn render_controls(frame: &mut Frame, app: &App, _body: Rect) {
    let look = app.look();
    let mut state = app.usage_chart.borrow_mut();
    let State { dropdown, hits, .. } = &mut *state;
    if let Some(dropdown) = dropdown {
        dropdown.reanchor(hits);
        let area = dropdown.render(frame, look, frame.area());
        app.peek_areas
            .set(crate::board::app::Overlay::UsageControls, Some(area));
    }
}
fn paint_chart(
    frame: &mut Frame,
    app: &App,
    state: &mut State,
    area: Rect,
    look: crate::look::Look,
    now: u64,
) -> u16 {
    resolve(app, state, area.width, now);
    let data = Rc::clone(state.observed.as_ref().unwrap());
    let active = state.focus.filter(|_| app.focused() == Pane::Rows);
    let selected = state
        .pinned
        .and_then(|from| data.buckets.iter().position(|b| b.from_ms == from))
        .or_else(|| {
            state
                .pinned
                .is_none()
                .then_some(
                    state.hover.or(active
                        .filter(|focus| *focus == Focus::Bars)
                        .map(|_| state.bar)),
                )
                .flatten()
        });
    let title = selected.map_or_else(
        || title(app, &data, state.selection),
        |index| project::readout(&data.buckets[index], &zone(app)),
    );
    state.hits.extend(controls::header(
        frame.buffer_mut(),
        area,
        state.selection,
        &title,
        app,
        active,
        state.each,
    ));
    let view = display(app, &data, state.selection);
    let drivers: Vec<_> = view.drivers.iter().cloned().collect();
    let mut rows = selected.map_or_else(
        || project::spark_rows(&view),
        |index| project::inspected_rows(&view, &data.buckets[index]),
    );
    let (_, quota_width) = crate::board::spark_row::plot_layout(
        area.width,
        &rows,
        app.shell.tab == OpsTab::Agents && quotas_visible(app),
    );
    let scale =
        crate::board::spark_row::scale(rows.rows.iter().flat_map(|row| row.values.iter().copied()))
            .unwrap_or(0);
    let window = state.viewport.window(rows.buckets);
    for row in &mut rows.rows {
        row.values = row.values[window.clone()].to_vec();
    }
    rows.buckets = window.len();
    let starts: Vec<i64> = data.buckets.iter().map(|bucket| bucket.from_ms).collect();
    rows.axis = axis_labels(
        state.selection.range_minutes,
        state.selection.each_minutes,
        &starts,
        window.clone(),
        &zone(app),
    );
    if window.start > 0 {
        rows.axis[0].insert_str(0, "  ");
    }
    if window.end < data.buckets.len() {
        rows.axis[2].push_str("  ");
    }
    if let Some(index) = selected.filter(|index| window.contains(index)) {
        let drawn = state.viewport.width;
        let marker = crate::board::spark_row::bar_center(drawn, window.len(), index - window.start);
        let lengths = rows.axis.each_ref().map(|s| s.chars().count());
        let starts = [
            0,
            drawn.saturating_sub(lengths[1]) / 2,
            drawn.saturating_sub(lengths[2]),
        ];
        for (label, (start, length)) in rows.axis.iter_mut().zip(starts.into_iter().zip(lengths)) {
            if (start..start + length).contains(&marker) {
                label.clear();
            }
        }
    }
    if state
        .scene
        .as_ref()
        .is_none_or(|(old, width, old_scale, scene)| {
            old != &rows
                || *width != area.width
                || *old_scale != scale
                || scene.quota_width() != quota_width
                || scene.is_pending()
        })
    {
        let scene = Scene::with_scale(&rows, area.width, quota_width, scale)
            .expect("bounded shared spark rows");
        state.scene = Some((rows, area.width, scale, scene));
    }
    let scene = &state.scene.as_ref().unwrap().3;
    let plot = Rect::new(area.x, area.y + 1, area.width, scene.rows());
    let quotas: Vec<_> = drivers
        .iter()
        .map(|driver| {
            (quota_width > 0).then(|| {
                crate::board::overview::quota::usage_row(
                    crate::board::overview::quota::projection(app, driver, state.quota_window, now),
                    now,
                    quota_width,
                    look,
                )
            })
        })
        .collect();
    if quota_width > 0 {
        app.frame_clocks
            .borrow_mut()
            .push(crate::board::view::ClockSurface::OverviewUsageQuota { width: quota_width });
    }
    let mut buffer = Buffer::empty(plot);
    let hits = scene
        .paint(&mut buffer, &look.theme, look.depth, &quotas, None)
        .expect("admitted provider rows");
    if quota_width > 0
        && let Some(heading) = hits.iter().find(|hit| {
            hit.id
                .and_then(|path| path.last())
                .is_some_and(|id| id == "heading-quota")
        })
    {
        let rect = Rect::new(
            heading.rect.x as u16 + 3,
            heading.rect.y as u16,
            quota_width,
            1,
        )
        .intersection(plot);
        state.hits.extend(controls::quota(
            &mut buffer,
            rect,
            state.quota_window,
            active,
            state.draft,
            app,
        ));
    }
    for hit in &hits {
        if hit
            .id
            .and_then(|path| path.last())
            .is_some_and(|id| id.starts_with("quota-"))
        {
            app.hits.borrow_mut().push(crate::board::app::Hit {
                x: hit.rect.x as u16,
                y: hit.rect.y as u16,
                width: hit.rect.width as u16,
                target: crate::board::app::HitTarget::Quota,
            });
        }
    }
    state.hits.extend(hits.iter().filter_map(|hit| {
        if !data.buckets.iter().any(|bucket| bucket.tokens.is_some()) {
            return None;
        }
        let (_, suffix) = hit.id?.last()?.rsplit_once("bar-")?;
        Some(Hit {
            area: Rect::new(
                hit.rect.x.try_into().ok()?,
                hit.rect.y.try_into().ok()?,
                hit.rect.width.try_into().ok()?,
                hit.rect.height.try_into().ok()?,
            ),
            target: Target::Bar(window.start + suffix.parse::<usize>().ok()?),
        })
    }));
    let bars: Vec<(Rect, usize)> = state
        .hits
        .iter()
        .filter_map(|hit| match hit.target {
            Target::Bar(index) => Some((hit.area, index)),
            _ => None,
        })
        .collect();
    let column = mark_selected(&mut buffer, look, &hits, &bars, selected);
    if let Some(axis) = hits.iter().find(|hit| {
        hit.id
            .and_then(|p| p.last())
            .is_some_and(|id| id == "time-ticks")
    }) {
        let y = axis.rect.y as u16;
        let x = axis.rect.x as u16;
        let right = x + axis.rect.width as u16 - 1;
        // Keep an inspected edge bucket's marker. Its history arrow moves into
        // the existing blank axis gutter, without moving the selected column.
        if window.start > 0 {
            let edge = if column == Some(x) { x - 1 } else { x };
            buffer[(edge, y)].set_symbol("◂");
        }
        if window.end < data.buckets.len() {
            let edge = if column == Some(right) {
                right + 1
            } else {
                right
            };
            buffer[(edge, y)].set_symbol("▸");
        }
    }
    for y in plot.y..plot.bottom() {
        for x in plot.x..plot.right() {
            frame.buffer_mut()[(x, y)] = buffer[(x, y)].clone();
        }
    }
    plot.bottom() - area.y
}

/// Time labels under a chart's bars: the range's relative ticks for a whole short
/// range, otherwise the window's own start, middle and end. Shared by every usage chart.
pub(in crate::board) fn axis_labels(
    range_minutes: u32,
    each_minutes: u32,
    starts: &[i64],
    window: std::ops::Range<usize>,
    zone: &jiff::tz::TimeZone,
) -> [String; 3] {
    if range_minutes <= 1_440 && window.start == 0 && window.end == starts.len() {
        return super::super::format::axis(range_minutes);
    }
    let at = |index: usize| {
        if index == starts.len() {
            return "now".into();
        }
        let pattern = if (window.len() as u32 * each_minutes) >= 1_440 {
            "%b %-d"
        } else {
            "%H:%M"
        };
        jiff::Timestamp::from_millisecond(starts[index])
            .map(|time| time.to_zoned(zone.clone()).strftime(pattern).to_string())
            .unwrap_or_else(|_| "—".into())
    };
    [
        at(window.start),
        at((window.start + window.end) / 2),
        at(window.end),
    ]
}

/// Selection is one neutral column across all rows; its axis marker uses the same
/// scene geometry. Returns the marked column. Shared by every usage chart.
pub(in crate::board) fn mark_selected(
    buffer: &mut Buffer,
    look: crate::look::Look,
    scene: &[tmt_tui::paint::Hit<'_>],
    bars: &[(Rect, usize)],
    selected: Option<usize>,
) -> Option<u16> {
    let mut column = None;
    for (area, index) in bars {
        if Some(*index) == selected {
            let fill = look.selection().bg.map_or_else(
                || {
                    ratatui::style::Style::default()
                        .add_modifier(ratatui::style::Modifier::REVERSED)
                },
                |bg| ratatui::style::Style::default().bg(bg),
            );
            buffer.set_style(*area, fill);
            column = Some(area.x + area.width / 2);
        }
    }
    if let (Some(x), Some(axis)) = (
        column,
        scene.iter().find(|hit| {
            hit.id
                .and_then(|p| p.last())
                .is_some_and(|id| id == "time-ticks")
        }),
    ) {
        buffer[(x, axis.rect.y as u16)].set_symbol("▲");
    }
    column
}

/// Chart times read in the person's zone; UTC when it is unknown.
pub(in crate::board) fn zone(app: &App) -> jiff::tz::TimeZone {
    app.local_zone.clone().unwrap_or(jiff::tz::TimeZone::UTC)
}
