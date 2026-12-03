use crate::board::app::App;
use crate::config::Pane;
use ratatui::{Frame, layout::Rect};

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
                // On Activity the Agents list is lit only while it holds focus.
                focused: if app.shell.tab == crate::board::shell::OpsTab::Activity
                    && pane == Pane::Rows
                {
                    app.orchestration.focus() == crate::board::orchestration::Section::Agents
                } else {
                    app.focused() == pane
                },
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

/// The status-row and Impact `Estimate basis…` buttons open the Evidence modal over the board.
pub(in crate::board) fn open_basis(app: &mut App) -> crate::board::app::Effect {
    app.open_estimate_basis()
}
