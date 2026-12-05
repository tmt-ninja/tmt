//! Held Orchestration facts through the shared rule, key/value, empty-state and row styles.
use super::{super::app::App, input::Control, model::Snapshot};
use crate::cron_service::rows::{JobRow, JobState};
use ratatui::{
    Frame,
    layout::Rect,
    text::{Line, Span},
};
use tmt_cli_style::{
    Role,
    grid::{self, Align, Truncate},
};
use tmt_tui::components::{
    design_system::{MoreDirection, MoreHint},
    strip,
};
use unicode_width::UnicodeWidthStr;
fn safe(text: &str) -> String {
    super::super::workspace::render::safe(text)
}
fn cell(text: &str, width: usize) -> String {
    grid::fit(&safe(text), width, Align::Left, Truncate::End)
}
fn text(frame: &mut Frame, app: &App, area: Rect, value: &str, role: Role) {
    if !area.is_empty() {
        strip::paint_left(
            frame.buffer_mut(),
            area,
            // A cut line ends with an ellipsis, never mid-word without one.
            Line::styled(cell(value, usize::from(area.width)), app.look().role(role)),
        );
    }
}
fn line(area: Rect, y: u16) -> Rect {
    Rect::new(area.x, y, area.width, u16::from(y < area.bottom()))
}
/// A member state as its mark, word and role: the one place these colours are chosen.
/// The deck under the context panel: its page names, the page's status, and one page.
pub(in crate::board) fn paint_deck(frame: &mut Frame, app: &App, area: Rect) {
    use super::{DeckPage, Section};
    let state = &app.orchestration;
    state.enlarge.set(area.width < 20 || area.height < 2);
    if area.is_empty() {
        return;
    }
    let look = app.look();
    let snapshot = state.snapshot();
    // Every page is named in the heading; a highlight alone marks the one shown (#7256).
    let titles = state
        .deck_pages()
        .into_iter()
        .map(|page| (page == state.deck, page.title()))
        .collect::<Vec<_>>();
    let pages = titles
        .iter()
        .map(|(_, title)| *title)
        .collect::<Vec<_>>()
        .join(" · ");
    let note = match (state.deck, snapshot) {
        (DeckPage::Jobs, Some(snapshot)) => snapshot
            .jobs
            .listed()
            .map(|jobs| job_note(state, jobs))
            .unwrap_or_default(),
        (DeckPage::Owner, _) => super::super::digest_owner::status(app),
        _ => "[ ] switch".into(),
    };
    super::super::section_rule::paint(
        frame.buffer_mut(),
        line(area, area.y),
        &pages,
        Line::styled(note, look.role(Role::Muted)),
        state.focus() == Section::Deck,
        look,
    );
    // The shown page's name, after "── " and the names before it, where the rule kept it.
    let mut x = area.x + 3;
    for (shown, title) in &titles {
        let width = title.width() as u16;
        if *shown {
            let end = (x + width).min(area.right());
            let style = look
                .role(Role::Accent)
                .add_modifier(ratatui::style::Modifier::BOLD);
            for column in x..end {
                if let Some(cell) = frame.buffer_mut().cell_mut((column, area.y)) {
                    cell.set_style(style);
                }
            }
            break;
        }
        x += width + 3;
    }
    let body = Rect::new(
        area.x,
        area.y + 1,
        area.width,
        area.height.saturating_sub(1),
    );
    if body.is_empty() {
        return;
    }
    if state.deck == DeckPage::Owner {
        super::super::digest_owner::paint(frame, app, body);
        return;
    }
    let Some(snapshot) = snapshot else {
        let message = state.failure.as_deref().unwrap_or(if state.unavailable {
            "Rules unavailable"
        } else {
            "Loading rules…"
        });
        text(frame, app, line(body, body.y), message, Role::Muted);
        return;
    };
    match state.deck {
        DeckPage::Jobs => job_rows(frame, app, snapshot, body),
        _ => paint_rules(frame, app, snapshot, body),
    }
}

/// One line per rule: mark, name, who, when and what it sets. Ended one-off rules fold into a
/// last "N ended ▸" row; ↑↓ stop at the first and last row.
fn paint_rules(frame: &mut Frame, app: &App, snapshot: &Snapshot, area: Rect) {
    use super::Section;
    let state = &app.orchestration;
    let at = snapshot.document.at_ms;
    let focused = state.focus() == Section::Deck;
    let width = usize::from(area.width.saturating_sub(2));
    let chosen_row = state.selected_rule_row().filter(|_| focused);
    let rows: Vec<(String, Option<usize>, bool, Role)> = state
        .rule_rows()
        .into_iter()
        .filter_map(|row| {
            let chosen = Some(row) == chosen_row;
            let super::RuleRow::Plan(index) = row else {
                let super::RuleRow::Ended(count) = row else {
                    return None;
                };
                let fold = if state.ended_open { "▾" } else { "▸" };
                return Some((format!("{count} ended {fold}"), None, chosen, Role::Muted));
            };
            let plan = snapshot.plan_rows.get(index)?;
            let active = snapshot.document.timeline.iter().any(|slot| {
                slot.start_ms <= at && at < slot.end_ms && slot.plan_ids.contains(&plan.id)
            });
            let mark = match (plan.enabled, active, plan.ended(at)) {
                (_, _, true) => "✓",
                (false, _, _) => "off",
                // ● is only working (#7256): a rule applying now reads ✓.
                (true, true, _) => "✓",
                (true, false, _) => "○",
            };
            let label = safe(&format!(
                "{mark} {}   {}   {}   {}",
                plan.name, plan.who, plan.when, plan.sets
            ));
            let role = if plan.ended(at) {
                Role::Muted
            } else {
                Role::Text
            };
            Some((cell(&label, width), Some(index), chosen, role))
        })
        .collect();
    if rows.is_empty() {
        empty(frame, app, area, "No rules · n new rule", None);
        return;
    }
    let selected = rows.iter().position(|(_, _, chosen, _)| *chosen);
    let room = usize::from(area.height);
    let (start, _, _, _) = window(rows.len(), room, selected);
    for (offset, (label, index, chosen, role)) in
        rows.into_iter().skip(start).take(room).enumerate()
    {
        let row = line(area, area.y + offset as u16);
        strip::paint_left(
            frame.buffer_mut(),
            Rect {
                x: row.x + 1,
                width: row.width.saturating_sub(1),
                ..row
            },
            Line::styled(label, app.look().selected(chosen, app.look().role(role))),
        );
        let control = index.map_or(Control::EndedRow, Control::Plan);
        state.hits.borrow_mut().push((row, control));
    }
}

fn empty(frame: &mut Frame, app: &App, area: Rect, message: &str, action: Option<(&str, &str)>) {
    if area.height > 0 {
        super::super::empty_state::paint(
            frame.buffer_mut(),
            Rect::new(area.x + 1, area.y, area.width.saturating_sub(2), 1),
            message,
            action,
            app.look(),
        );
    }
}
/// A read that failed: the reason, its `✕` in the Blocked role, and the retry key under it.
fn failed(frame: &mut Frame, app: &App, area: Rect, message: &str) {
    let look = app.look();
    empty(frame, app, area, message, None);
    if area.height == 0 {
        return;
    }
    frame.buffer_mut()[(area.x + 1, area.y)].set_style(look.role(Role::Blocked));
    let retry = super::super::view::footer::effective_key(
        app,
        &app.workspace_bindings(),
        crate::action::Verb::Refresh,
        "ctrl-r",
    )
    .map(|key| super::super::view::footer::key_label(&key).to_owned());
    if let Some(key) = retry
        && area.height > 2
    {
        strip::paint_left(
            frame.buffer_mut(),
            Rect::new(area.x + 1, area.y + 2, area.width.saturating_sub(2), 1),
            super::super::keycap::label(Some(&key), "Retry", false, look),
        );
    }
}
pub(super) fn sending_word(value: &str) -> &str {
    match value {
        "leads" => "leads only",
        other => other,
    }
}
/// Why a held job waits, by name: the plan, the owner's focus, a member setting or Base.
fn hold_reason(snapshot: &Snapshot, job: &JobRow) -> Option<String> {
    let hold = job.hold.as_ref()?;
    Some(match hold.kind.as_str() {
        "plan" => hold.plan_id.as_deref().map_or_else(
            || "a rule".to_owned(),
            |id| snapshot.document.plan_name(id).to_owned(),
        ),
        "focus" => format!("{} focus", job.owner_name.as_deref().unwrap_or("owner")),
        "member" => "member setting".to_owned(),
        _ => "Base".to_owned(),
    })
}
/// A job's state as its words and role: the one place these are chosen.
fn job_state(snapshot: &Snapshot, job: &JobRow) -> (String, &'static str, Role) {
    match job.state {
        JobState::Ready => ("✓ ready".into(), "✓ ready", Role::Working),
        JobState::Held => (
            hold_reason(snapshot, job)
                .map_or_else(|| "◆ held".to_owned(), |why| format!("◆ held · {why}")),
            "◆ held",
            Role::Waiting,
        ),
        JobState::Paused => {
            let by = job.paused_by.as_deref().and_then(|id| {
                snapshot
                    .document
                    .members
                    .iter()
                    .find(|m| m.identity_id == id)
                    .map(|m| m.name.clone())
            });
            (
                by.map_or_else(|| "⏸ paused".to_owned(), |by| format!("⏸ paused by {by}")),
                "⏸ paused",
                Role::Muted,
            )
        }
        JobState::NoOwner => ("○ no owner".into(), "○ no owner", Role::Muted),
    }
}
fn job_next(snapshot: &Snapshot, job: &JobRow) -> String {
    job.next_ms()
        .map_or_else(|| "—".to_owned(), |at| snapshot.clock(at))
}
/// The Jobs section: one row per job Core lists, in the snapshot's order.
/// The Jobs page status in the deck heading: `5 ready · 11 paused`.
fn job_note(state: &super::State, jobs: &crate::cron_service::rows::JobRows) -> String {
    let count = |s: JobState| jobs.rows.iter().filter(|j| j.state == s).count();
    let mut note: Vec<String> = [
        (count(JobState::Ready), "ready"),
        (count(JobState::Held), "held"),
        (count(JobState::Paused), "paused"),
        (count(JobState::NoOwner), "no owner"),
    ]
    .into_iter()
    .filter(|(n, _)| *n > 0)
    .map(|(n, word)| format!("{n} {word}"))
    .collect();
    if !state.follow_now {
        note.push("now".into());
    }
    note.join(" · ")
}

/// The Jobs page body under the deck heading.
fn job_rows(frame: &mut Frame, app: &App, snapshot: &Snapshot, area: Rect) {
    let look = app.look();
    let state = &app.orchestration;
    let jobs = match &snapshot.jobs {
        super::model::Jobs::Listed(jobs) => jobs,
        super::model::Jobs::Unavailable => return,
        super::model::Jobs::Failed(reason) => {
            failed(
                frame,
                app,
                area,
                &format!("✕ Could not read jobs · {reason}"),
            );
            return;
        }
    };
    let body = area;
    if jobs.rows.is_empty() {
        empty(frame, app, body, "No jobs · tmt ops sq cron add …", None);
        return;
    }
    // Columns sized to their widest value; the title yields first, and any cut ends in `…`.
    let states: Vec<(String, Role)> = jobs
        .rows
        .iter()
        .map(|job| {
            let (words, _, role) = job_state(snapshot, job);
            (words, role)
        })
        .collect();
    let nexts: Vec<String> = jobs
        .rows
        .iter()
        .map(|job| job_next(snapshot, job))
        .collect();
    let widest = |header: &str, values: &mut dyn Iterator<Item = &str>| {
        values
            .map(UnicodeWidthStr::width)
            .fold(header.width(), usize::max)
    };
    let id_w = widest("ID", &mut jobs.rows.iter().map(|j| j.display_id.as_str()));
    let owner_w = widest(
        "OWNER",
        &mut jobs
            .rows
            .iter()
            .map(|j| j.owner_name.as_deref().unwrap_or("—")),
    );
    let schedule_w = widest(
        "SCHEDULE",
        &mut jobs.rows.iter().map(|j| j.schedule.as_str()),
    );
    let next_w = widest("NEXT", &mut nexts.iter().map(String::as_str));
    let title_full = widest("TITLE", &mut jobs.rows.iter().map(JobRow::name));
    let state_full = widest("STATE", &mut states.iter().map(|(w, _)| w.as_str()));
    // A leading space, one between columns and one gutter before the divider.
    let fixed = 1 + id_w + 1 + owner_w + 1 + schedule_w + 1 + next_w + 1;
    let room_w = usize::from(area.width).saturating_sub(fixed + 2);
    let title_w = room_w
        .saturating_sub(state_full)
        .clamp(5.min(title_full), title_full);
    let state_w = room_w.saturating_sub(title_w);
    let columns = |id: &str, owner: &str, title: &str, schedule: &str, next: &str| {
        format!(
            " {} {} {} {} {} ",
            cell(id, id_w),
            cell(owner, owner_w),
            cell(title, title_w),
            cell(schedule, schedule_w),
            cell(next, next_w),
        )
    };
    let state_x = (fixed + title_w + 1) as u16;
    text(
        frame,
        app,
        line(body, body.y),
        &format!(
            "{}STATE",
            columns("ID", "OWNER", "TITLE", "SCHEDULE", "NEXT")
        ),
        Role::Muted,
    );
    let room = usize::from(body.height.saturating_sub(1));
    let selected = jobs
        .rows
        .iter()
        .position(|job| Some(&job.job_id) == state.job.as_ref())
        .unwrap_or(0);
    let focused = state.focus() == super::Section::Deck;
    let (start, shown, above, below) = window(jobs.rows.len(), room, focused.then_some(selected));
    let mut y = body.y + 1;
    let hint = |frame: &mut Frame, y: u16, hidden: usize, direction| {
        text(
            frame,
            app,
            Rect::new(area.x + 1, y, area.width.saturating_sub(2), 1),
            &MoreHint::label(hidden as u64, direction, false),
            Role::Muted,
        );
    };
    if above > 0 {
        hint(frame, y, above, MoreDirection::Up);
        y += 1;
    }
    for (index, job) in jobs.rows.iter().enumerate().skip(start).take(shown) {
        let chosen = focused && index == selected;
        let row = Rect::new(area.x, y, area.width, 1);
        let (words, role) = &states[index];
        let base = look.selected(chosen, look.role(Role::Text));
        strip::paint_left(
            frame.buffer_mut(),
            row,
            Line::from(vec![
                Span::styled(
                    columns(
                        &job.display_id,
                        job.owner_name.as_deref().unwrap_or("—"),
                        job.name(),
                        &job.schedule,
                        &nexts[index],
                    ),
                    base,
                ),
                Span::styled(
                    cell(words, state_w),
                    look.selected(chosen, look.role(*role)),
                ),
            ]),
        );
        if chosen {
            app.selection_ink_regions.borrow_mut().push(Rect::new(
                row.x + state_x,
                row.y,
                state_w as u16,
                1,
            ));
        }
        state.hits.borrow_mut().push((row, Control::Job(index)));
        y += 1;
    }
    if below > 0 {
        hint(frame, y, below, MoreDirection::Down);
    }
}
/// Which rows of `len` fit in `room` with `selected` shown: (first, shown, hidden above, hidden
/// below). A count of hidden rows takes a row of its own at the top or bottom.
fn window(len: usize, room: usize, selected: Option<usize>) -> (usize, usize, usize, usize) {
    if len <= room {
        return (0, len, 0, 0);
    }
    if room < 2 {
        // No room for a count: the selected row alone.
        let at = selected.unwrap_or(0).min(len - 1);
        return (at, room, 0, 0);
    }
    let selected = selected.unwrap_or(0);
    // Room for rows with a count below only.
    let rows = room.saturating_sub(1);
    if selected < rows {
        return (0, rows, 0, len - rows);
    }
    // Room with a count above; and below, unless the window reaches the end.
    let rows = room.saturating_sub(2).max(1);
    let start = selected + 1 - rows.min(selected + 1);
    if start + rows >= len {
        let rows = room.saturating_sub(1).max(1);
        let start = len - rows;
        return (start, rows, start, 0);
    }
    (start, rows, start, len - start - rows)
}
