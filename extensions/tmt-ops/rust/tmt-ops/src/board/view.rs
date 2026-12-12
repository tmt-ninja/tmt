//! Frame orchestration; surface painters retain their existing owners.

pub(in crate::board) mod footer;
mod header;
mod overlays;
mod panes;
pub(in crate::board) mod scene;
mod tabs;
pub(in crate::board) mod waiting;

use super::{app::App, shell::OpsTab};
use ratatui::{
    Frame,
    layout::{Constraint, Layout, Rect},
};
use tmt_cli_style::{Role, grid::Align};
use tmt_tui::components::strip;

pub(in crate::board) use header::ClockSurface;
pub(in crate::board) use header::{SPINNER_DELAY, feedback_glyph, feedback_wait};
pub(super) use header::{spinner_frame, spinner_wait, time_marks};

/// Exactly `width` display cells: truncated with an ellipsis, or padded.
pub fn fit(text: &str, width: usize) -> String {
    tmt_tui::text::fit_line(
        text,
        width.min(usize::from(u16::MAX)) as u16,
        tmt_tui::style::TextFlow::Truncate,
        Align::Left,
    )
}

/// The first admitted paint, before settings and snapshot acquisition.
pub(super) fn opening(frame: &mut Frame<'_>, look: crate::look::Look, tab: Option<OpsTab>) {
    let area = frame.area();
    if area.is_empty() {
        return;
    }
    let row = |y| Rect::new(area.x, y, area.width, 1);
    let [header, _, tabs, _, _, body, footer] = workspace_bands(area, false);
    if area.height > 1 {
        super::top_bar::paint_attention(
            frame.buffer_mut(),
            header,
            super::top_bar::Caption::default(),
            None,
            None,
            look,
            &[],
        );
    }
    if area.height > 2 {
        let labels = OpsTab::ALL.map(OpsTab::label);
        let selected = OpsTab::ALL
            .iter()
            .position(|candidate| Some(*candidate) == tab)
            .unwrap_or(labels.len());
        // This display-only strip has no key caps or registered hits.
        let (line, _) = super::tab_strip::line(&labels, &[], selected, tabs, look, false);
        strip::paint_left(frame.buffer_mut(), tabs, line);
    }
    let status_y = if area.height < 4 {
        area.bottom() - 1
    } else {
        body.y
    };
    strip::paint_left(
        frame.buffer_mut(),
        row(status_y),
        ratatui::text::Line::styled(" ⠋ Loading squads…", look.role(Role::Muted)),
    );
    if area.height >= 4 {
        strip::paint_left(
            frame.buffer_mut(),
            footer,
            ratatui::text::Line::styled(
                scene::rule("", usize::from(footer.width)),
                look.role(Role::Dim),
            ),
        );
    }
}

pub fn render(frame: &mut Frame, app: &App) {
    let _rows = app.workspace_frame_rows();
    app.terminal.place_caret(None);
    app.home_counters.borrow_mut().begin();
    // Overview owns its Subscriptions panel; do not build or register the former strip too.
    let global = app.workspace_snapshot().is_none();
    let home_usage = (!app.loading() && global)
        .then(|| app.home_header_usage(std::time::Instant::now()))
        .flatten()
        .zip(app.view.as_ref())
        .and_then(|(usage, _view)| {
            super::home::usage_of(app, &usage, frame.area().width, app.look())
        });
    let home_limits = if app.loading() || !global {
        Vec::new()
    } else {
        super::home::limits_of(app, frame.area().width, app.look())
    };
    app.flow.meters.borrow_mut().clear();
    app.flow.burn.area.set(Rect::default());
    app.flow.chart.borrow_mut().clear();
    app.flow.counters.borrow_mut().clear();
    render_frame(frame, app, home_usage, home_limits);
    // In a member's frame its program has the caret; a hidden one is moved after the draw by
    // the board loop.
    if let Some(caret) = app.terminal.caret().filter(|caret| caret.shown) {
        frame.set_cursor_position(caret.at);
    }
    app.home_counters.borrow_mut().finish(
        app.input_band.get(),
        app.help
            || app.settings.is_some()
            || app.menu.is_some()
            || app.cron_list.is_some()
            || app.theme_picker.is_some()
            || app.workspace_form.as_ref().is_some_and(|draft| draft.shown),
    );
}

/// Record the frame width before reconciling responsive workspace focus.
pub(super) fn prepare(app: &mut App, area: Rect) {
    app.screen = area;
    app.set_body_width(area.width);
    super::activity_tab::keep_focus_drawn(app);
}

/// The workspace body band of a frame of this size.
pub(super) fn instruments(app: &App, area: Rect) -> bool {
    area.width >= 88
        && area.height >= 35
        && super::pulse::dashboard(app)
        && !app.flow.open
        && app.workspace_snapshot().is_some()
}
pub(super) fn workspace_body(app: &App, area: Rect) -> Rect {
    workspace_bands(area, instruments(app, area))[5]
}

fn bands(app: &App, area: Rect, has_usage: bool, limit_rows: u16) -> [Rect; 7] {
    let home_history_pending = !app.loading()
        && (app.workspace_snapshot().is_none() || app.shell.tab == super::shell::OpsTab::Agents)
        && app
            .view
            .as_ref()
            .is_some_and(|view| view.home.is_some() && view.history_pending);
    Layout::vertical([
        Constraint::Length(1),
        Constraint::Length(u16::from(
            app.view.as_ref().is_some_and(|view| view.home.is_some()),
        )),
        Constraint::Length(1),
        Constraint::Length(limit_rows),
        Constraint::Length(u16::from(
            header::meter_enabled(app) || has_usage || home_history_pending,
        )),
        Constraint::Min(1),
        Constraint::Length(1),
    ])
    .areas(area)
}

fn workspace_bands(area: Rect, instruments: bool) -> [Rect; 7] {
    let shell_gap = u16::from(area.height >= 24);
    // Hidden squads live in the Agents list and the scope on the tab strip,
    // so the workspace has no boundary band.
    let mut bands: [Rect; 7] = Layout::vertical([
        Constraint::Length(1),
        Constraint::Length(0),
        Constraint::Length(1),
        Constraint::Length(shell_gap),
        Constraint::Length(if instruments { 5 } else { 0 }),
        Constraint::Min(1),
        Constraint::Length(1),
    ])
    .areas(area);
    if instruments {
        bands[4].y = bands[3].y;
        bands[3].y = bands[4].bottom();
    }
    bands
}

/// The x of the divider between the body's two columns, when the tab draws two.
fn column_divider(app: &App, body: Rect) -> Option<u16> {
    app.workspace_snapshot()?;
    match app.shell.tab {
        OpsTab::Activity => super::activity_tab::divider(app, body),
        OpsTab::Agents => app
            .agents_body(body)?
            .placement
            .columns()
            .map(|(list, _)| list.right()),
    }
}

/// A launch scope shows as a chip at the right end of the tab strip on both tabs,
/// `Scope: product ×`, in the first wording that fits after the tabs; its × is the
/// one control that clears the scope (as Esc does).
fn scope_chip(frame: &mut Frame, app: &App, area: Rect, used: u16) {
    use unicode_width::UnicodeWidthStr;
    let look = app.look();
    for scope in super::workspace::render::scope_labels(app) {
        let label = format!(" {scope} ");
        let width = (label.width() + 2) as u16;
        if area.width < used.saturating_add(width) {
            continue;
        }
        let x = area.right() - width;
        strip::paint_left(
            frame.buffer_mut(),
            Rect::new(x, area.y, width, 1),
            ratatui::text::Line::from(vec![
                ratatui::text::Span::styled(label.clone(), look.role(tmt_cli_style::Role::Muted)),
                ratatui::text::Span::styled("× ", look.role(tmt_cli_style::Role::Text)),
            ]),
        );
        app.workspace_strip_hits.borrow_mut().push((
            Rect::new(x + label.width() as u16, area.y, 1, 1),
            super::app::Choice::Action(
                crate::action::Action::parse(crate::action::OpsUiAction::ClearScope.spec().name)
                    .expect("registered clear-scope action"),
            ),
        ));
        return;
    }
}

/// Frame geometry consumes an already formatted header, independent of acquisition.
pub(in crate::board) fn render_frame(
    frame: &mut Frame,
    app: &App,
    home_usage: Option<ratatui::text::Line<'static>>,
    home_limits: Vec<ratatui::text::Line<'static>>,
) {
    let _rows = app.workspace_frame_rows();
    let look = app.look();
    app.input_band.set(None);
    app.input_viewport.set(None);
    app.terminals.clear_panel();
    app.conversation.borrow_mut().pane = None;
    super::conversation::source::begin_frame(app);
    app.pane_resize.begin_frame();
    app.buttons.begin_frame();
    app.hits.borrow_mut().clear();
    app.frame_clocks.borrow_mut().clear();
    app.conversation_tinted.set(false);
    app.chip_hits.borrow_mut().clear();
    app.workspace_action_hits.borrow_mut().clear();
    app.cron_scope_hits.borrow_mut().clear();
    app.held.clear_hits();
    app.workspace_strip_hits.borrow_mut().clear();
    app.selection_ink_regions.borrow_mut().clear();
    app.unread_hits.borrow_mut().clear();
    app.unread_counted.set(app.unread_pending());
    app.member_links.borrow_mut().begin_frame(frame.area());
    app.row_starts.borrow_mut().clear();
    app.tab_hits.borrow_mut().clear();
    app.scrolls.begin_frame();
    if app.framed() {
        super::terminal_tab::paint::frame(frame, app);
        let area = frame.area();
        app.render_terminal_rename(frame, area);
        app.member_links.borrow_mut().finish_frame();
        return;
    }
    let home_history_pending = !app.loading()
        && (app.workspace_snapshot().is_none() || app.shell.tab == super::shell::OpsTab::Agents)
        && app
            .view
            .as_ref()
            .is_some_and(|view| view.home.is_some() && view.history_pending);
    let workspace = app.workspace_snapshot().is_some() || app.view.is_none();
    let [tabs, boundary, summary, limits, meter_status, body, footer] = if workspace {
        workspace_bands(frame.area(), instruments(app, frame.area()))
    } else {
        bands(
            app,
            frame.area(),
            home_usage.is_some(),
            home_limits.len().min(usize::from(u16::MAX)) as u16,
        )
    };
    app.conversation.borrow_mut().area = body;
    if workspace {
        if app.flow.open {
            strip::paint_left(
                frame.buffer_mut(),
                tabs,
                ratatui::text::Line::styled(
                    " ▚ TMT   OPS / FLOW     Workspace  ·  directed traffic",
                    app.look().role(tmt_cli_style::Role::Text),
                ),
            );
        } else {
            header::render_shell(frame, app, tabs);
        }
        let line = tabs::paint(app, summary);
        let used = line.width() as u16;
        strip::paint_left(frame.buffer_mut(), summary, line);
        if app.flow.open {
            super::flow::paint(frame, app, body, footer);
            app.member_links.borrow_mut().finish_frame();
            return;
        }
        // Compact workspaces omit the instruments that normally refresh the palette.
        if super::pulse::dashboard(app) && !instruments(app, frame.area()) {
            super::pulse::update_palette(app, std::iter::empty());
        }
        if matches!(
            app.shell.tab,
            super::shell::OpsTab::Agents | super::shell::OpsTab::Activity
        ) {
            scope_chip(frame, app, summary, used);
        }
    } else {
        strip::paint_left(frame.buffer_mut(), tabs, tabs::paint(app, tabs));
    }
    if !workspace && boundary.height > 0 {
        strip::paint_left(
            frame.buffer_mut(),
            boundary,
            ratatui::text::Line::styled(
                scene::rule("", usize::from(boundary.width)),
                look.role(tmt_cli_style::Role::Dim),
            ),
        );
    }
    let summary_text = if app.workspace_snapshot().is_some() {
        super::workspace::render::summary(app, summary.width)
    } else {
        app.view
            .as_ref()
            .filter(|view| !app.loading() && view.home.is_some())
            .map_or_else(
                || header::summary_line(app),
                |view| super::home::summary_of(app, view, summary.width, look),
            )
    };
    let summary_area =
        header::meter_region(app, summary).map_or(summary, |(meter, _)| ratatui::layout::Rect {
            width: meter.x.saturating_sub(summary.x).saturating_sub(2),
            ..summary
        });
    if !workspace {
        strip::paint_left(frame.buffer_mut(), summary_area, summary_text);
    } else if app.view.is_none() {
        strip::paint_left(frame.buffer_mut(), Rect { height: 1, ..body }, summary_text);
    }
    header::render_meter(frame, app, summary);
    if workspace && meter_status.height == 5 {
        super::flow::instruments(frame, app, meter_status);
    } else {
        header::render_meter_status(frame, app, meter_status);
    }
    let usage = if home_history_pending {
        Some(ratatui::text::Line::styled(
            "  Updating usage…",
            look.role(tmt_cli_style::Role::Muted),
        ))
    } else {
        home_usage
    };
    if let Some(line) = usage {
        app.home_counters.borrow_mut().place_header(meter_status);
        strip::paint_left(frame.buffer_mut(), meter_status, line);
    }
    if !home_limits.is_empty() && limits.height > 0 {
        app.frame_clocks.borrow_mut().push(ClockSurface::Limits {
            width: limits.width,
            rows: usize::from(limits.height),
        });
    }
    for (offset, line) in home_limits
        .into_iter()
        .enumerate()
        .take(usize::from(limits.height))
    {
        app.hits.borrow_mut().push(super::app::Hit {
            x: limits.x,
            y: limits.y + offset as u16,
            width: limits.width,
            target: super::app::HitTarget::Quota,
        });
        strip::paint_left(
            frame.buffer_mut(),
            ratatui::layout::Rect::new(limits.x, limits.y + offset as u16, limits.width, 1),
            line,
        );
    }
    app.provider_answer.action_hit.set(None);
    // Read before the body paints: the Agents layout resolves the usage chart at its width.
    let divider = (workspace && limits.height > 0)
        .then(|| column_divider(app, body))
        .flatten();
    panes::render_body(frame, app, body);
    if let Some(x) = divider {
        super::divider::top_rule(frame.buffer_mut(), limits, x, look);
    }
    app.member_links.borrow_mut().finish_frame();
    waiting::inline_prompt(frame, app, body);
    if !app.modal_open()
        && app.input.is_none()
        && !app.searching
        && (!app.loading() || app.pane_resize.dragging())
    {
        app.pane_resize.finish_frame(frame.buffer_mut());
        app.pane_resize.highlight(frame.buffer_mut(), look);
    } else {
        app.pane_resize.invalidate();
        app.pane_resize.finish_frame(frame.buffer_mut());
    }
    app.paint_unread_hover(frame.buffer_mut());
    footer::render(frame, app, footer, look);
    overlays::render(frame, app, body, look);
    super::workspace::render::dialog(frame, app, body);
    waiting::prompt(frame, app, body);
    super::mentions::render(frame, app);
    super::skills::render(frame, app);
    if app.modal_open() {
        look.selected_words(frame.buffer_mut(), &[], app.conversation_tinted.get());
    } else {
        look.selected_words(
            frame.buffer_mut(),
            &app.selection_ink_regions.borrow(),
            app.conversation_tinted.get(),
        );
    }
    super::workspace::render::finish_idle_alert_hover(frame, app);
    header::finish_meter_styles(frame, app, summary);
    super::conversation::source::paint(frame, app);
    super::conversation::jump::paint_over(frame, app);
}

/// Lines painted over a finished frame in `area`, each cell reset first so nothing beneath
/// shows through: Jump to latest. A double-width character cut by either
/// edge is blanked too, so its other half cannot draw over the overlay's border (#6051).
pub(in crate::board) fn overlay_lines(
    frame: &mut Frame,
    area: Rect,
    lines: Vec<ratatui::text::Line<'_>>,
) {
    use unicode_width::UnicodeWidthStr;
    let area = area.intersection(frame.area());
    let buffer = frame.buffer_mut();
    for y in area.top()..area.bottom() {
        if area.left() > buffer.area.left() && buffer[(area.left() - 1, y)].symbol().width() > 1 {
            buffer[(area.left() - 1, y)].set_symbol(" ");
        }
        if area.right() < buffer.area.right() && buffer[(area.right() - 1, y)].symbol().width() > 1
        {
            buffer[(area.right(), y)].set_symbol(" ");
        }
        for x in area.left()..area.right() {
            buffer[(x, y)].reset();
        }
    }
    for (row, line) in lines.into_iter().enumerate().take(usize::from(area.height)) {
        strip::paint_left(
            buffer,
            Rect::new(area.x, area.y + row as u16, area.width, 1),
            line,
        );
    }
}

#[cfg(test)]
mod tests;
