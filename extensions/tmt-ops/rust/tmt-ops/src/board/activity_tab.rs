//! Activity composition. Digest and Orchestration supply already-held data.

use super::{app::App, digest_dashboard, orchestration};
use ratatui::{Frame, layout::Rect};

struct Columns {
    usage: Rect,
    rules: Rect,
    feed: Rect,
}

fn split(area: Rect, width: u16) -> (Rect, Rect) {
    let first = Rect { width, ..area };
    let second = Rect::new(
        first.right().saturating_add(1),
        area.y,
        area.width.saturating_sub(width + 1),
        area.height,
    );
    (first, second)
}

fn rows(area: Rect, height: u16) -> (Rect, Rect) {
    (
        Rect { height, ..area },
        Rect::new(area.x, area.y + height, area.width, area.height - height),
    )
}

fn columns(area: Rect, focus: orchestration::Section) -> Columns {
    if area.width >= 200 {
        let (usage, rest) = split(area, area.width * 36 / 100);
        let feed_start = area.width * 2 / 3;
        let (rules, feed) = split(rest, feed_start - (rest.x - area.x) - 1);
        return Columns { usage, rules, feed };
    }
    if area.width >= 120 {
        let (usage, rest) = split(area, area.width / 2);
        let rules_height = match focus {
            orchestration::Section::Routes | orchestration::Section::Effective => {
                rest.height * 2 / 3
            }
            _ => rest.height / 2,
        };
        let (rules, feed) = rows(rest, rules_height);
        return Columns { usage, rules, feed };
    }
    let (usage_height, rules_height) = match focus {
        orchestration::Section::Usage => (area.height / 2, area.height / 4),
        orchestration::Section::Routes | orchestration::Section::Effective => {
            (area.height / 4, area.height / 2)
        }
        orchestration::Section::Talks
        | orchestration::Section::Jobs
        | orchestration::Section::Owner => (area.height / 4, area.height / 4),
        orchestration::Section::Chart => (area.height / 3, area.height / 3),
    };
    let (usage, rest) = rows(area, usage_height);
    let (rules, feed) = rows(rest, rules_height);
    Columns { usage, rules, feed }
}

/// The sections `columns` draws at the coming frame's size, in Tab order. A section that would
/// not be drawn while focused is never focusable; before the first frame, every section is.
pub(super) fn focusable(app: &App) -> Vec<orchestration::Section> {
    use orchestration::Section;
    let sections = app.orchestration.sections();
    if app.screen.is_empty() || app.orchestration.matrix.expanded {
        return sections;
    }
    let [band, _, body] =
        digest_dashboard::activity_bands(app, super::view::workspace_body(app.screen));
    sections
        .into_iter()
        .filter(|section| {
            let Columns { usage, rules, feed } = columns(body, *section);
            match section {
                Section::Chart => digest_dashboard::activity_charted(band),
                Section::Usage => usage.height >= 2,
                Section::Routes | Section::Effective => rules.height >= 2,
                Section::Talks | Section::Owner => feed.height >= 2,
                // The matrix keeps two thirds of the feed; Jobs needs its heading and a row.
                Section::Jobs => feed.height - feed.height * 2 / 3 >= 2,
            }
        })
        .collect()
}

/// After a resize, focus moves off a section that is no longer drawn: to Rules, else the first
/// drawn section.
pub(super) fn keep_focus_drawn(app: &mut App) {
    if app.shell.tab != super::shell::OpsTab::Activity {
        return;
    }
    let focusable = focusable(app);
    if focusable.contains(&app.orchestration.focus()) {
        return;
    }
    if let Some(section) = focusable
        .iter()
        .find(|section| **section == orchestration::Section::Routes)
        .or(focusable.first())
    {
        app.orchestration.section = *section;
    }
}

pub(super) fn usage_area(app: &App, body: Rect) -> Option<Rect> {
    let usage = columns(body, app.orchestration.focus()).usage;
    (!app.orchestration.matrix.expanded && !usage.is_empty()).then_some(usage)
}

pub(super) fn render(frame: &mut Frame, app: &App, area: Rect) {
    if app.orchestration.matrix.expanded {
        app.orchestration.invalidate();
        orchestration::route_matrix::paint(frame, app, area, area.width < 100);
        return;
    }
    let body = digest_dashboard::paint_activity_summary(frame, app, area);
    let Columns { usage, rules, feed } = columns(body, app.orchestration.focus());
    app.conversation.borrow_mut().area = body;
    digest_dashboard::paint_activity_agents(frame, app, usage);
    orchestration::surface::paint_activity(frame, app, rules, feed);
    let chart_height = area.height.saturating_sub(body.height);
    let heading = |area: Rect| Rect {
        height: area.height.min(1),
        ..area
    };
    let mut hits = app.orchestration.hits.borrow_mut();
    for (area, section) in [
        (
            Rect {
                height: chart_height.saturating_sub(1),
                y: area.y + 1,
                ..area
            },
            orchestration::Section::Chart,
        ),
        (heading(usage), orchestration::Section::Usage),
        (heading(rules), orchestration::Section::Routes),
    ] {
        if !area.is_empty() {
            hits.push((area, orchestration::Control::SelectSection(section)));
        }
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

    #[test]
    fn activity_switches_at_the_spec_widths_without_overlapping_sections() {
        for (width, count) in [(80, 1), (119, 1), (120, 2), (199, 2), (200, 3), (240, 3)] {
            let area = Rect::new(0, 8, width, 32);
            let Columns { usage, rules, feed } = columns(area, orchestration::Section::Routes);
            let mut left_edges = [usage.x, rules.x, feed.x].to_vec();
            left_edges.sort_unstable();
            left_edges.dedup();
            assert_eq!(left_edges.len(), count, "{width}");
            for (first, second) in [(usage, rules), (usage, feed), (rules, feed)] {
                assert!(!first.intersects(second), "{first:?} vs {second:?}");
                assert_eq!(first.intersection(area), first);
                assert_eq!(second.intersection(area), second);
            }
        }
    }
    #[test]
    fn activity_opens_from_agents_and_keeps_wide_rules_and_jobs_reachable() {
        use crate::board::orchestration::Section;
        use ratatui::{
            Terminal,
            backend::TestBackend,
            crossterm::event::{KeyCode, KeyEvent, KeyModifiers},
        };
        let mut app = orchestration::tests::captures::case(
            "orchestration-roster",
            crate::look::Look::default(),
        );
        let key = |code| KeyEvent::new(code, KeyModifiers::NONE);
        app.key(key(KeyCode::Char('1')));
        app.key(key(KeyCode::Char('2')));
        assert_eq!(app.shell.tab, crate::board::shell::OpsTab::Activity);
        let mut terminal = Terminal::new(TestBackend::new(240, 40)).unwrap();
        terminal
            .draw(|frame| crate::board::view::render(frame, &app))
            .unwrap();
        let buffer = terminal.backend().buffer();
        let text = buffer
            .content
            .chunks(240)
            .map(|row| row.iter().map(|cell| cell.symbol()).collect::<String>())
            .collect::<Vec<_>>();
        assert!(
            text[1].contains("Agents") && text[1].contains("Activity"),
            "{:?}",
            text[1]
        );
        assert!(!text[1].contains("Orchestration"));
        let usage = text
            .iter()
            .enumerate()
            .find_map(|(y, row)| row.find("Agents by TOK").map(|x| (x, y)))
            .unwrap();
        let rules = text
            .iter()
            .enumerate()
            .find_map(|(y, row)| row.find("Rules").map(|x| (x, y)))
            .unwrap();
        let talks = text
            .iter()
            .enumerate()
            .find_map(|(y, row)| row.find("Route matrix").map(|x| (x, y)))
            .unwrap();
        assert_eq!(usage.1, rules.1);
        assert_eq!(rules.1, talks.1);
        assert!(usage.0 < rules.0 && rules.0 < talks.0);
        assert_eq!(buffer[(160, talks.1 as u16)].symbol(), "─");
        assert_eq!(buffer[(163, talks.1 as u16)].symbol(), "R");
        for (y, line) in text.iter().enumerate() {
            if line.contains("── Rules ") || line.contains("── Effective ") {
                assert_eq!(
                    buffer[(159, y as u16)].symbol(),
                    " ",
                    "panel gutter: {line}"
                );
            }
        }
        assert!(text.iter().any(|row| row.contains("Effective")));
        assert!(text.iter().any(|row| row.contains("Jobs")));
        let mut cycle = Vec::new();
        for _ in 0..6 {
            cycle.push(app.orchestration.focus());
            app.key(KeyEvent::new(KeyCode::BackTab, KeyModifiers::SHIFT));
        }
        assert_eq!(
            cycle,
            [
                Section::Routes,
                Section::Usage,
                Section::Chart,
                Section::Jobs,
                Section::Talks,
                Section::Effective
            ]
        );
    }

    #[test]
    fn keyboard_walk_tab_reaches_only_drawn_sections_and_every_one_moves_on() {
        use crate::board::orchestration::Section;
        use ratatui::{
            Terminal,
            backend::TestBackend,
            crossterm::event::{KeyCode, KeyEvent, KeyModifiers},
        };
        let key = |code| KeyEvent::new(code, KeyModifiers::NONE);
        for (width, height) in [(240, 40), (160, 40), (100, 40), (100, 16)] {
            let mut app = orchestration::tests::captures::case(
                "orchestration-jobs",
                crate::look::Look::default(),
            );
            app.key(key(KeyCode::Char('2')));
            let area = Rect::new(0, 0, width, height);
            crate::board::view::prepare(&mut app, area);
            let drawn = focusable(&app);
            if height == 40 {
                assert_eq!(drawn, app.orchestration.sections(), "{width}x{height}");
            } else {
                // Too short for the chart band.
                assert!(!drawn.contains(&Section::Chart), "{drawn:?}");
            }
            let mut terminal = Terminal::new(TestBackend::new(width, height)).unwrap();
            let mut seen = Vec::new();
            for _ in 0..drawn.len() {
                crate::board::view::prepare(&mut app, area);
                terminal
                    .draw(|frame| crate::board::view::render(frame, &app))
                    .unwrap();
                let focus = app.orchestration.focus();
                let text = terminal
                    .backend()
                    .buffer()
                    .content
                    .iter()
                    .map(|cell| cell.symbol())
                    .collect::<String>();
                let heading = match focus {
                    Section::Chart => " Used ",
                    Section::Usage => "Agents by TOK",
                    Section::Routes => "── Rules ",
                    Section::Effective => "Effective",
                    Section::Talks => "Route matrix",
                    Section::Jobs => "Jobs",
                    Section::Owner => "Digest owner",
                };
                assert!(
                    text.contains(heading),
                    "{width}x{height} {focus:?} not drawn"
                );
                if matches!(focus, Section::Usage | Section::Effective) {
                    app.key(key(KeyCode::End));
                    let last = app.selected;
                    app.key(key(KeyCode::Down));
                    assert_eq!(app.selected, last, "{focus:?} stops at the last row");
                    app.key(key(KeyCode::Home));
                    let first = app.selected;
                    app.key(key(KeyCode::Up));
                    assert_eq!(app.selected, first, "{focus:?} stops at the first row");
                    assert_ne!(first, last, "{focus:?} moves");
                }
                if focus == Section::Talks {
                    app.key(key(KeyCode::Char('t')));
                    assert!(app.orchestration.matrix.traffic);
                }
                seen.push(focus);
                app.key(key(KeyCode::Tab));
            }
            seen.sort_by_key(|section| *section as u8);
            seen.dedup();
            assert_eq!(seen.len(), drawn.len(), "{width}x{height}: Tab trapped");
        }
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
