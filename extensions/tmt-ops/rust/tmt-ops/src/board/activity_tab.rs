//! Activity composition. Digest and Orchestration supply already-held data.

use super::{app::App, digest_dashboard, orchestration};
use ratatui::{Frame, layout::Rect};

/// Every area the Activity tab draws at one size. Paint, hit testing and the focusable set all
/// read this one value; nothing is recorded during paint.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub(super) struct Layout {
    /// The summary band with the usage chart; focusable only when it draws the chart.
    pub band: Rect,
    /// The budgets strip under the band.
    pub budgets: Rect,
    pub agents: Rect,
    /// The column divider between the agents and the right column, when two columns are drawn.
    pub divider: Rect,
    pub matrix: Rect,
    /// The behaviour card, not focusable: how the selected agent behaves, or what the selected
    /// rule does.
    pub context: Rect,
    /// One page at a time: Rules, Jobs or the Digest owner.
    pub deck: Rect,
}

/// The two-column layout starts here; narrower screens stack the areas.
const TWO_COLUMNS: u16 = 120;
/// From here the summary band and budgets move into a left column of `BANDS_COLUMN`; narrower
/// two-column screens keep them across the top (#7253).
const BANDS_IN_COLUMN: u16 = 180;
/// The left column that holds the bands: they draw exactly as on a 100-column screen.
const BANDS_COLUMN: u16 = 100;
/// The fewest behaviour-card rows (heading included) the matrix leaves.
fn context_rows(width: u16) -> u16 {
    if width >= BANDS_IN_COLUMN { 5 } else { 4 }
}

fn take_top(area: &mut Rect, height: u16) -> Rect {
    let height = height.min(area.height);
    let top = Rect { height, ..*area };
    area.y += height;
    area.height -= height;
    top
}

/// The Activity areas of `area` with `focus` focused. The right column runs top to bottom: the
/// matrix with its heading, column heads, one row per agent in view and the legend; the deck;
/// and the behaviour card in the rest (#7253).
pub(super) fn layout_for(
    app: &App,
    area: Rect,
    focus: orchestration::Section,
    matrix_rows: u16,
) -> Layout {
    use orchestration::Section;
    let matrix_height = matrix_rows.saturating_add(3);
    let left = |width: u16| (width * 2 / 5).max(48).min(width / 2);
    let (mut layout, columns) = if area.width >= BANDS_IN_COLUMN {
        // The left column holds the summary band, the budgets and Agents under them, drawn as a
        // 100-column screen draws them; the right column and the divider take the whole height.
        let [band, budgets, agents] = digest_dashboard::activity_bands(
            app,
            Rect {
                width: BANDS_COLUMN,
                ..area
            },
        );
        let layout = Layout {
            band,
            budgets,
            agents,
            ..Layout::default()
        };
        (layout, area)
    } else {
        // Narrower, the summary needs the whole width: the bands top the body.
        let [band, budgets, body] = digest_dashboard::activity_bands(app, area);
        let layout = Layout {
            band,
            budgets,
            ..Layout::default()
        };
        if body.width < TWO_COLUMNS {
            return stacked(layout, body, focus);
        }
        let agents = Rect {
            width: left(body.width),
            ..body
        };
        (Layout { agents, ..layout }, body)
    };
    let left = layout.agents.width;
    layout.divider = Rect::new(columns.x + left + 1, columns.y, 1, columns.height);
    let x = layout.divider.x + 2;
    let mut right = Rect::new(
        x,
        columns.y,
        columns.right().saturating_sub(x),
        columns.height,
    );
    let context = context_rows(columns.width);
    // The deck keeps its heading and three rows, five while it is focused; the matrix scrolls
    // and shrinks before it or the card do.
    let deck = if focus == Section::Deck { 6 } else { 4 };
    let room = right.height.saturating_sub(context + 2 + deck);
    layout.matrix = take_top(&mut right, matrix_height.min(room.max(2)));
    take_top(&mut right, 1);
    layout.deck = take_top(&mut right, deck);
    take_top(&mut right, 1);
    layout.context = right;
    layout
}

/// The stacked areas under the bands, in the approved order Agents, matrix, Rules·Jobs·Owner and
/// the card last (#7256): the focused area opens in its place; closed neighbours share one
/// heading row, side by side, so two rules never stack.
fn stacked(mut layout: Layout, mut body: Rect, focus: orchestration::Section) -> Layout {
    use orchestration::Section;
    let focused = match focus {
        Section::Chart | Section::Agents => Section::Agents,
        other => other,
    };
    let context = match body.height {
        12.. => 4,
        8..12 => 3,
        _ => 0,
    };
    // Runs of closed areas around the open one, in order.
    let order = [Section::Agents, Section::Matrix, Section::Deck];
    let at = order
        .iter()
        .position(|section| *section == focused)
        .unwrap_or(0);
    let (before, after) = (&order[..at], &order[at + 1..]);
    // A closed heading row is followed by a blank before the next rule, so rules never stack.
    let gap_before = u16::from(!before.is_empty());
    let gap_after = u16::from(!after.is_empty() && context > 0);
    let headings = u16::from(!before.is_empty()) + u16::from(!after.is_empty());
    let open = body
        .height
        .saturating_sub(headings + gap_before + gap_after + context);
    let mut placed = Vec::new();
    closed_row(before, &mut body, &mut placed);
    take_top(&mut body, gap_before);
    placed.push((focused, take_top(&mut body, open)));
    closed_row(after, &mut body, &mut placed);
    take_top(&mut body, gap_after);
    layout.context = take_top(&mut body, context);
    for (section, rect) in placed {
        match section {
            Section::Agents => layout.agents = rect,
            Section::Matrix => layout.matrix = rect,
            _ => layout.deck = rect,
        }
    }
    layout
}

/// Closed stacked areas share one heading row, split evenly with a one-cell gap.
fn closed_row(
    sections: &[orchestration::Section],
    body: &mut Rect,
    placed: &mut Vec<(orchestration::Section, Rect)>,
) {
    if sections.is_empty() {
        return;
    }
    let row = take_top(body, 1);
    let width = row.width / sections.len() as u16;
    for (index, section) in sections.iter().enumerate() {
        let x = row.x + index as u16 * width;
        let width = if index + 1 == sections.len() {
            row.right() - x
        } else {
            width.saturating_sub(1)
        };
        placed.push((*section, Rect::new(x, row.y, width, 1)));
    }
}

/// Whether Activity draws Agents in the left column of a `screen`-sized frame; a wider terminal
/// does not widen that column.
pub(super) fn two_columns(app: &App, screen: Rect) -> bool {
    app.shell.tab == super::shell::OpsTab::Activity
        && super::view::workspace_body(screen).width >= TWO_COLUMNS
}

/// The layout the coming frame draws: the focused area at the last painted screen size.
pub(super) fn layout(app: &App, area: Rect) -> Layout {
    layout_for(
        app,
        area,
        app.orchestration.focus(),
        orchestration::route_matrix::rows(app),
    )
}

/// Whether `section` is drawn with room to move in when it is focused at `area`.
fn drawn(app: &App, area: Rect, section: orchestration::Section) -> bool {
    use orchestration::Section;
    let layout = layout_for(app, area, section, orchestration::route_matrix::rows(app));
    match section {
        Section::Chart => digest_dashboard::activity_charted(layout.band),
        Section::Agents => layout.agents.height >= 2,
        Section::Matrix => layout.matrix.height >= 2,
        Section::Deck => layout.deck.height >= 2,
    }
}

/// The areas drawn at the coming frame's size, in Tab order: Chart, Agents, Matrix, Deck. An area
/// that would not be drawn while focused is never focusable; before the first frame, every one is.
pub(super) fn focusable(app: &App) -> Vec<orchestration::Section> {
    let sections = orchestration::Section::ORDER.to_vec();
    if app.screen.is_empty()
        || app.orchestration.matrix.expanded
        || app.orchestration.zoom.is_some()
    {
        return sections;
    }
    let area = super::view::workspace_body(app.screen);
    sections
        .into_iter()
        .filter(|section| drawn(app, area, *section))
        .collect()
}

/// After a resize, focus moves off an area that is no longer drawn to the nearest drawn one,
/// looking forward in Tab order first.
pub(super) fn keep_focus_drawn(app: &mut App) {
    if app.shell.tab != super::shell::OpsTab::Activity {
        return;
    }
    let focusable = focusable(app);
    let focus = app.orchestration.focus();
    if focusable.contains(&focus) {
        return;
    }
    let order = orchestration::Section::ORDER;
    let at = order
        .iter()
        .position(|section| *section == focus)
        .unwrap_or(0);
    if let Some(section) = order[at..]
        .iter()
        .chain(order[..at].iter().rev())
        .find(|section| focusable.contains(section))
    {
        app.orchestration.section = *section;
    }
}

/// The x of the column divider `area` draws, when Activity shows two columns.
pub(super) fn divider(app: &App, area: Rect) -> Option<u16> {
    // Only a divider from the body top meets the rule above it.
    let divider = layout(app, area).divider;
    let full = app.orchestration.matrix.expanded || app.orchestration.zoom.is_some();
    (!full && !divider.is_empty() && divider.y == area.y).then_some(divider.x)
}

pub(super) fn usage_area(app: &App, body: Rect) -> Option<Rect> {
    let agents = layout(app, body).agents;
    let full = app.orchestration.matrix.expanded || app.orchestration.zoom.is_some();
    (!full && !agents.is_empty()).then_some(agents)
}

pub(super) fn render(frame: &mut Frame, app: &App, area: Rect) {
    use orchestration::Section;
    if app.orchestration.matrix.expanded {
        app.orchestration.invalidate();
        orchestration::route_matrix::paint(frame, app, area, area.width < 100);
        return;
    }
    if let Some(section) = app.orchestration.zoom {
        app.orchestration.invalidate();
        paint_zoomed(frame, app, area, section);
        return;
    }
    let layout = layout(app, area);
    app.orchestration.invalidate();
    digest_dashboard::paint_activity_summary(frame, app, &layout);
    digest_dashboard::paint_activity_agents(frame, app, layout.agents);
    paint_divider(frame, app, layout.divider);
    orchestration::route_matrix::paint(frame, app, layout.matrix, area.width < 100);
    orchestration::context::paint(frame, app, layout.context);
    orchestration::surface::paint_deck(frame, app, layout.deck);
    let heading = |area: Rect| Rect {
        height: area.height.min(1),
        ..area
    };
    let mut hits = app.orchestration.hits.borrow_mut();
    for (area, section) in [
        (
            Rect {
                height: layout.band.height.saturating_sub(1),
                y: layout.band.y + 1,
                ..layout.band
            },
            Section::Chart,
        ),
        (heading(layout.agents), Section::Agents),
        (heading(layout.matrix), Section::Matrix),
        (heading(layout.deck), Section::Deck),
    ] {
        if !area.is_empty() {
            hits.push((area, orchestration::Control::SelectSection(section)));
        }
    }
}

/// z: one Activity area over the whole body (#7256); the matrix has its own expanded view.
fn paint_zoomed(frame: &mut Frame, app: &App, area: Rect, section: orchestration::Section) {
    use orchestration::Section;
    match section {
        // The summary band and budgets across the full width: more bars, the whole allowance.
        Section::Chart => {
            let [band, budgets, _] = digest_dashboard::activity_bands(app, area);
            let layout = Layout {
                band,
                budgets,
                ..Layout::default()
            };
            digest_dashboard::paint_activity_summary(frame, app, &layout);
        }
        Section::Agents => digest_dashboard::paint_activity_agents(frame, app, area),
        Section::Matrix => orchestration::route_matrix::paint(frame, app, area, area.width < 100),
        Section::Deck => orchestration::surface::paint_deck(frame, app, area),
    }
}

fn paint_divider(frame: &mut Frame, app: &App, area: Rect) {
    let style = app.look().role(tmt_cli_style::Role::Dim);
    for y in area.top()..area.bottom() {
        frame.buffer_mut()[(area.x, y)]
            .set_symbol("│")
            .set_style(style);
    }
}

/// Announce only a newly observed settlement, using the preceding admitted document as evidence.
pub(super) fn delivery_notice(app: &App, next: &crate::labels::Supplied) -> Option<String> {
    if app.shell.tab != super::shell::OpsTab::Activity {
        return None;
    }
    let (prior, _) = app.labels.digest()?;
    let (next, stale) = next.digest()?;
    if stale {
        return None;
    }
    let delivery = next
        .members
        .iter()
        .filter_map(|(id, row)| {
            let delivered = row.last_delivery.as_ref()?;
            let observed = prior.members.get(id)?.last_delivery.as_ref();
            observed
                .is_none_or(|old| old.settled_at_ms < delivered.settled_at_ms)
                .then_some(delivered)
        })
        .max_by_key(|turn| turn.settled_at_ms)?;
    let zone = app.local_zone.clone().unwrap_or(jiff::tz::TimeZone::UTC);
    let time =
        jiff::Timestamp::from_millisecond(i64::try_from(delivery.settled_at_ms).ok()?).ok()?;
    Some(format!(
        "Digest delivered {} messages in {} batches at {}",
        delivery.messages,
        delivery.batches,
        time.to_zoned(zone).strftime("%H:%M")
    ))
}

pub(super) struct JobText {
    title: String,
    text: String,
    scroll: std::cell::RefCell<tmt_tui::components::ScrollState>,
}

impl JobText {
    pub(super) fn new(title: String, text: String) -> Self {
        Self {
            title,
            text,
            scroll: Default::default(),
        }
    }

    pub(super) fn input(&self, event: &ratatui::crossterm::event::Event) {
        use ratatui::crossterm::event::{Event, KeyCode, MouseEventKind};
        use tmt_tui::components::Step as ScrollStep;
        let step = match event {
            Event::Key(key) => match key.code {
                KeyCode::Up => ScrollStep::Lines(-1),
                KeyCode::Down => ScrollStep::Lines(1),
                KeyCode::PageUp => ScrollStep::Pages(-1),
                KeyCode::PageDown => ScrollStep::Pages(1),
                KeyCode::Home => ScrollStep::Top,
                KeyCode::End => ScrollStep::Bottom,
                _ => return,
            },
            Event::Mouse(mouse) => match mouse.kind {
                MouseEventKind::ScrollUp => ScrollStep::Lines(-1),
                MouseEventKind::ScrollDown => ScrollStep::Lines(1),
                _ => return,
            },
            _ => return,
        };
        self.scroll.borrow_mut().step(step);
    }

    pub(super) fn paint(&self, frame: &mut Frame, app: &App, body: Rect) -> Rect {
        use tmt_tui::components::{Dialog, DialogKind, DialogLook, DialogState, Placement, strip};
        let look = app.look();
        let dialog = Dialog {
            title: self.title.clone(),
            kind: DialogKind::ReadOnly,
            placement: Placement::Center,
            buttons: Vec::new(),
            hints: String::new(),
        };
        let areas = dialog.areas(
            body,
            [
                92,
                self.text.lines().count().saturating_add(2).clamp(4, 30) as u16,
            ],
            false,
        );
        let hits = dialog.paint(
            areas,
            &DialogState::new(&[], &[]),
            frame.buffer_mut(),
            DialogLook {
                theme: &look.theme,
                depth: look.depth,
                active: true,
                hovered: None,
            },
        );
        let text = super::notes::sanitize(&self.text);
        let rows = super::markdown::render(&text, usize::from(hits.content.width), look);
        let mut scroll = self.scroll.borrow_mut();
        scroll.update(hits.content, rows.len(), None);
        for (offset, line) in rows
            .into_iter()
            .skip(scroll.offset())
            .take(usize::from(hits.content.height))
            .enumerate()
        {
            strip::paint_left(
                frame.buffer_mut(),
                Rect::new(
                    hits.content.x,
                    hits.content.y + offset as u16,
                    hits.content.width,
                    1,
                ),
                line,
            );
        }
        hits.outer
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    use crate::board::orchestration::{DeckPage, Section};
    use ratatui::{
        Terminal,
        backend::TestBackend,
        crossterm::event::{KeyCode, KeyEvent, KeyModifiers},
    };

    fn key(code: KeyCode) -> KeyEvent {
        KeyEvent::new(code, KeyModifiers::NONE)
    }

    fn screen(app: &App, width: u16, height: u16) -> Vec<String> {
        let mut terminal = Terminal::new(TestBackend::new(width, height)).unwrap();
        terminal
            .draw(|frame| crate::board::view::render(frame, app))
            .unwrap();
        terminal
            .backend()
            .buffer()
            .content
            .chunks(usize::from(width))
            .map(|row| row.iter().map(|cell| cell.symbol()).collect())
            .collect()
    }

    #[test]
    fn activity_layout_has_two_columns_from_120_and_stacks_below_without_overlap() {
        let app = orchestration::tests::captures::case(
            "orchestration-roster",
            crate::look::Look::default(),
        );
        for width in [80, 119, 120, 160, 179, 180, 188, 200, 250] {
            for focus in Section::ORDER {
                let area = Rect::new(0, 2, width, 40);
                let layout = layout_for(&app, area, focus, 3);
                let areas = [
                    layout.band,
                    layout.budgets,
                    layout.agents,
                    layout.matrix,
                    layout.context,
                    layout.deck,
                ];
                for (i, first) in areas.iter().enumerate() {
                    assert_eq!(first.intersection(area), *first, "{width} {focus:?}");
                    for second in &areas[i + 1..] {
                        assert!(
                            first.is_empty() || second.is_empty() || !first.intersects(*second),
                            "{width} {focus:?}: {first:?} vs {second:?}"
                        );
                    }
                }
                if width >= 120 {
                    assert!(layout.matrix.x > layout.agents.right(), "{width}");
                    assert_eq!(layout.divider.y, layout.matrix.y, "{width}");
                    assert_eq!(layout.divider.bottom(), area.bottom(), "{width}");
                    assert!(layout.band.height > 0, "{width}");
                    assert_eq!(layout.band.y, area.y, "{width}");
                    assert_eq!(layout.agents.y, layout.budgets.bottom(), "{width}");
                    assert_eq!(layout.agents.bottom(), area.bottom(), "{width}");
                    if width >= BANDS_IN_COLUMN {
                        // The band and budgets top the left column; the right column and the
                        // divider take the whole height.
                        assert_eq!(layout.matrix.y, area.y, "{width}: matrix sits top right");
                        for left in [layout.band, layout.budgets, layout.agents] {
                            assert_eq!(left.x, area.x, "{width}");
                            assert_eq!(left.width, BANDS_COLUMN, "{width}");
                            assert!(left.right() < layout.divider.x, "{width}");
                        }
                    } else {
                        // The summary keeps the whole width over both columns.
                        assert_eq!(layout.band.width, width, "{width}");
                        assert_eq!(layout.matrix.y, layout.agents.y, "{width}");
                    }
                    assert!(layout.matrix.bottom() < layout.deck.y);
                    assert!(layout.deck.bottom() < layout.context.y);
                    assert!(layout.context.height >= context_rows(width), "{width}");
                } else {
                    let open = match focus {
                        Section::Chart | Section::Agents => layout.agents,
                        Section::Matrix => layout.matrix,
                        Section::Deck => layout.deck,
                    };
                    assert_eq!(open.width, width, "{width} {focus:?}: stacked full width");
                    let closed: Vec<_> = [layout.agents, layout.matrix, layout.deck]
                        .into_iter()
                        .filter(|other| *other != open)
                        .collect();
                    assert_eq!(closed.len(), 2, "{width} {focus:?}");
                    for other in &closed {
                        assert_eq!(other.height, 1, "{width} {focus:?}: heading only");
                    }
                    // The approved order (#7256): Agents, matrix, Rules · Jobs · Owner, then the
                    // card under all of them.
                    assert!(layout.agents.y <= layout.matrix.y, "{width} {focus:?}");
                    assert!(layout.matrix.y <= layout.deck.y, "{width} {focus:?}");
                    for area in [layout.agents, layout.matrix, layout.deck] {
                        assert!(layout.context.y >= area.bottom(), "{width} {focus:?}");
                    }
                }
            }
        }
    }

    #[test]
    fn keyboard_walk_tab_visits_chart_agents_matrix_deck_and_every_area_stops_at_its_ends() {
        for (width, height) in [(250, 50), (160, 40), (100, 40), (100, 16)] {
            let mut app = orchestration::tests::captures::case(
                "orchestration-jobs",
                crate::look::Look::default(),
            );
            app.key(key(KeyCode::Char('2')));
            let area = Rect::new(0, 0, width, height);
            crate::board::view::prepare(&mut app, area);
            let drawn = focusable(&app);
            if height >= 40 {
                assert_eq!(drawn, Section::ORDER, "{width}x{height}");
            } else {
                assert!(!drawn.contains(&Section::Chart), "{drawn:?}");
            }
            app.orchestration.section = drawn[0];
            let mut seen = Vec::new();
            for _ in 0..drawn.len() {
                crate::board::view::prepare(&mut app, area);
                let text = screen(&app, width, height).concat();
                let focus = app.orchestration.focus();
                let deck = app.orchestration.deck.title().to_owned();
                let heading = match focus {
                    Section::Chart => " Used ",
                    Section::Agents => "Agents by TOK",
                    Section::Matrix => "Who can talk to whom",
                    Section::Deck => deck.as_str(),
                };
                if width >= 120 {
                    // The left column cannot be widened, so it names no hidden columns.
                    assert!(!text.contains("Widen to"), "{width}x{height} {focus:?}");
                }
                assert!(
                    text.contains(heading),
                    "{width}x{height} {focus:?} not drawn"
                );
                if focus == Section::Agents {
                    app.key(key(KeyCode::End));
                    let last = app.selected;
                    app.key(key(KeyCode::Down));
                    assert_eq!(app.selected, last, "agents stop at the last row");
                    app.key(key(KeyCode::Home));
                    let first = app.selected;
                    app.key(key(KeyCode::Up));
                    assert_eq!(app.selected, first, "agents stop at the first row");
                    assert_ne!(first, last, "agents move");
                }
                if focus == Section::Deck {
                    for later in [true, false] {
                        let code = if later {
                            KeyCode::Char(']')
                        } else {
                            KeyCode::Char('[')
                        };
                        for _ in 0..4 {
                            app.key(key(code));
                        }
                        let end = if later {
                            *app.orchestration.deck_pages().last().unwrap()
                        } else {
                            DeckPage::Rules
                        };
                        assert_eq!(app.orchestration.deck, end, "deck stops at its ends");
                    }
                    app.key(key(KeyCode::Char(']')));
                    assert_eq!(app.orchestration.deck, DeckPage::Jobs);
                    app.key(key(KeyCode::End));
                    let last = app.orchestration.job.clone();
                    app.key(key(KeyCode::Down));
                    assert_eq!(app.orchestration.job, last, "jobs stop at the last row");
                    app.key(key(KeyCode::Home));
                    let first = app.orchestration.job.clone();
                    app.key(key(KeyCode::Up));
                    assert_eq!(app.orchestration.job, first, "jobs stop at the first row");
                    app.key(key(KeyCode::Char('[')));
                }
                seen.push(focus);
                app.key(key(KeyCode::Tab));
            }
            assert_eq!(seen, drawn, "{width}x{height}: Tab follows the drawn order");
            assert_eq!(app.orchestration.focus(), drawn[0], "Tab wraps around");
        }
    }

    #[test]
    fn keyboard_walk_matrix_arrows_stop_at_every_edge_and_esc_returns_to_agents() {
        use orchestration::route_matrix::{self, Header};
        for (width, height) in [(250, 50), (160, 40), (100, 40)] {
            let mut app = orchestration::tests::captures::route_case(
                "activity-matrix",
                crate::look::Look::default(),
                width,
            );
            app.orchestration.matrix.expanded = false;
            crate::board::view::prepare(&mut app, Rect::new(0, 0, width, height));
            assert_eq!(app.orchestration.focus(), Section::Matrix);
            let at = |app: &App| {
                let (from, to) = route_matrix::selected(app).expect("a selected cell");
                (
                    from.identity_id.clone(),
                    to.identity_id.clone(),
                    app.orchestration.matrix.header,
                )
            };
            for (code, header) in [
                (KeyCode::Right, None),
                (KeyCode::Down, None),
                (KeyCode::Left, Some(Header::Sender)),
            ] {
                for _ in 0..30 {
                    app.key(key(code));
                    screen(&app, width, height);
                }
                let end = at(&app);
                assert_eq!(end.2, header, "{width}x{height} {code:?}");
                app.key(key(code));
                assert_eq!(
                    at(&app),
                    end,
                    "{width}x{height}: {code:?} stops at the edge"
                );
                assert_eq!(app.orchestration.focus(), Section::Matrix);
            }
            app.key(key(KeyCode::Esc));
            assert_eq!(
                app.orchestration.focus(),
                Section::Agents,
                "{width}x{height}"
            );
        }
    }

    #[test]
    fn keyboard_walk_chart_bars_stop_at_the_first_and_latest_hour() {
        // The Digest fixture has hourly usage; the Activity state comes from the roster case.
        let look = crate::look::Look::default();
        let mut app =
            crate::board::digest_dashboard::tests::impact::capture_case("digest-spec", look);
        app.orchestration =
            orchestration::tests::captures::case("orchestration-roster", look).orchestration;
        crate::board::view::prepare(&mut app, Rect::new(0, 0, 250, 50));
        app.orchestration.section = Section::Chart;
        screen(&app, 250, 50);
        let count = app.orchestration.chart_bars.get();
        assert!(count > 1, "the chart draws bars");
        for (code, end) in [(KeyCode::Right, count - 1), (KeyCode::Left, 0)] {
            for _ in 0..=count {
                app.key(key(code));
                screen(&app, 250, 50);
                assert_eq!(app.orchestration.focus(), Section::Chart);
            }
            assert_eq!(
                app.orchestration.selected_bar(count),
                Some(end),
                "{code:?} stops at the end"
            );
        }
    }

    #[test]
    fn a_resize_that_hides_the_focused_area_moves_focus_to_a_drawn_one() {
        let mut app = orchestration::tests::captures::case(
            "orchestration-jobs",
            crate::look::Look::default(),
        );
        app.key(key(KeyCode::Char('2')));
        crate::board::view::prepare(&mut app, Rect::new(0, 0, 250, 50));
        app.orchestration.section = Section::Chart;
        crate::board::view::prepare(&mut app, Rect::new(0, 0, 100, 16));
        keep_focus_drawn(&mut app);
        assert!(focusable(&app).contains(&app.orchestration.focus()));
        assert_ne!(app.orchestration.focus(), Section::Chart);
    }

    #[test]
    fn the_activity_job_follows_the_close_rule() {
        let build = || {
            let mut app = orchestration::tests::captures::case(
                "orchestration-jobs",
                crate::look::Look::default(),
            );
            app.orchestration.job_text = Some(JobText::new(
                "Job message".into(),
                "The full message.".into(),
            ));
            app
        };
        crate::board::home::tests::dialog_dismiss::assert_close_rule(
            &mut build(),
            &mut build(),
            crate::board::app::Overlay::ActivityJob,
        );
    }
}
