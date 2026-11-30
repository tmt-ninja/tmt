//! Held Orchestration facts through the shared rule, key/value, empty-state and row styles.
use super::{
    super::app::App,
    input::Control,
    model::{Member, Snapshot, Source},
};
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
pub(in crate::board) fn paint_activity(frame: &mut Frame, app: &App, rules: Rect, feed: Rect) {
    use super::super::section_rule;
    use super::Section;

    let state = &app.orchestration;
    state.invalidate();
    state.enlarge.set(rules.width < 20 || rules.height < 2);
    if rules.is_empty() {
        return;
    }
    let heading = |frame: &mut Frame, area: Rect, title: &str, focused| {
        section_rule::paint(
            frame.buffer_mut(),
            area,
            title,
            Line::default(),
            focused,
            app.look(),
        );
    };
    heading(
        frame,
        Rect { height: 1, ..rules },
        "Rules",
        state.focus() == Section::Routes,
    );
    let rules = Rect::new(rules.x, rules.y + 1, rules.width, rules.height - 1);
    if !feed.is_empty() && state.owner_view {
        super::super::digest_owner::paint(frame, app, feed);
    } else if !feed.is_empty() {
        let height = if state.focus() == Section::Talks {
            feed.height.saturating_sub(3).max(feed.height / 2)
        } else {
            feed.height * 2 / 3
        };
        let narrow = frame.area().width < 100;
        super::route_matrix::paint(frame, app, Rect { height, ..feed }, narrow);
        if let Some(snapshot) = state.snapshot() {
            job_rows(
                frame,
                app,
                snapshot,
                Rect::new(feed.x, feed.y + height, feed.width, feed.height - height),
            );
        }
    }
    let Some(snapshot) = state.snapshot() else {
        let message = state.failure.as_deref().unwrap_or(if state.unavailable {
            "Rules unavailable"
        } else {
            "Loading rules…"
        });
        text(frame, app, line(rules, rules.y), message, Role::Muted);
        return;
    };
    let digest = app
        .labels
        .digest()
        .filter(|(_, stale)| !*stale)
        .map(|(status, _)| status);
    let mut layers = Vec::new();
    if digest
        .and_then(|status| status.global.as_ref())
        .is_some_and(|global| !global.enabled)
    {
        layers.push(("● Digest off".into(), Role::Waiting));
    }
    for member in &snapshot.document.members {
        let source = &member.effective.state.source;
        if source.kind == "focus" {
            let until = source.slot.as_ref().map_or_else(String::new, |slot| {
                format!(" · until {}", snapshot.clock(slot.end_ms))
            });
            layers.push((
                format!("● Personal focus · {}{until}", member.name),
                Role::Working,
            ));
        }
    }
    let at = snapshot.document.at_ms;
    // The inspector gets its full six settings plus next-change row when focused.
    let plans = usize::from(if state.focus() == Section::Effective {
        rules.height.saturating_sub(8)
    } else if rules.width >= 52 && rules.height >= 13 {
        rules.height - 8
    } else {
        rules.height / 2
    });
    let mut plan_lines = Vec::new();
    for (index, plan) in snapshot.plans_in_priority_order() {
        let active = snapshot.document.timeline.iter().any(|slot| {
            slot.start_ms <= at && at < slot.end_ms && slot.plan_ids.contains(&plan.id)
        }) || snapshot
            .document
            .members
            .iter()
            .any(|member| member.active_plans.contains(&plan.id));
        let schedule = if plan.enabled && !active {
            snapshot
                .document
                .timeline
                .iter()
                .find(|slot| slot.start_ms > at && slot.plan_ids.contains(&plan.id))
                .map_or_else(
                    || plan.when.clone(),
                    |slot| format!("starts {}", snapshot.clock(slot.start_ms)),
                )
        } else {
            plan.when.clone()
        };
        let mark = if !plan.enabled {
            "off"
        } else if active {
            "●"
        } else {
            "○"
        };
        let description = safe(&format!("{mark} {} · {} · {schedule}", plan.name, plan.who));
        let fields = safe(&plan.sets);
        let width = usize::from(rules.width);
        let full = format!("{description} · {fields}");
        let lines = if full.width() <= width {
            vec![full]
        } else {
            let mut lines = super::super::notes::wrap(&description, width);
            lines.extend(
                super::super::notes::wrap(&fields, width.saturating_sub(2))
                    .into_iter()
                    .map(|line| format!("  {line}")),
            );
            lines
        };
        plan_lines.push((index, plan, lines));
    }
    let focus_rows = layers.len().min(plans.saturating_sub(1));
    let mut y = rules.y;
    for (label, role) in layers.into_iter().take(focus_rows) {
        text(frame, app, line(rules, y), &label, role);
        y += 1;
    }
    let mut room = plans.saturating_sub(focus_rows + 1);
    let selected = plan_lines
        .iter()
        .position(|(_, plan, _)| Some(&plan.id) == state.plan_selection.as_ref());
    let mut start = 0;
    if let Some(selected) = selected.filter(|_| state.focus() == Section::Routes) {
        let mut through_selection: usize = plan_lines[..=selected]
            .iter()
            .map(|(_, _, lines)| lines.len())
            .sum();
        while start < selected && through_selection > room {
            through_selection -= plan_lines[start].2.len();
            start += 1;
        }
    }
    for (index, plan, lines) in plan_lines.into_iter().skip(start) {
        if room == 0 {
            break;
        }
        let chosen =
            state.focus() == Section::Routes && Some(&plan.id) == state.plan_selection.as_ref();
        for (offset, label) in lines.into_iter().take(room).enumerate() {
            let row = line(rules, y);
            let role = if offset == 0 { Role::Text } else { Role::Muted };
            strip::paint_left(
                frame.buffer_mut(),
                row,
                Line::styled(
                    cell(&label, usize::from(row.width)),
                    app.look().selected(chosen, app.look().role(role)),
                ),
            );
            state.hits.borrow_mut().push((row, Control::Plan(index)));
            y += 1;
            room -= 1;
        }
    }
    if plans > 0 {
        text(frame, app, line(rules, y), "Base", Role::Dim);
        y += 1;
    }
    let details = Rect::new(rules.x, y, rules.width, rules.bottom().saturating_sub(y));
    if !details.is_empty() {
        let selection = app
            .workspace_selected_member()
            .and_then(|target| match target {
                super::super::workspace::OpsTarget::Member { identity_id, .. } => Some(identity_id),
                _ => None,
            });
        let member = selection
            .as_ref()
            .and_then(|id| {
                snapshot
                    .document
                    .members
                    .iter()
                    .find(|member| &member.identity_id == *id)
            })
            .or_else(|| {
                snapshot
                    .document
                    .members
                    .iter()
                    .find(|member| Some(&member.identity_id) == state.selected.as_ref())
            });
        paint_effective_fields(frame, app, snapshot, member, details);
    }
}

fn paint_effective_fields(
    frame: &mut Frame,
    app: &App,
    snapshot: &Snapshot,
    member: Option<&Member>,
    area: Rect,
) {
    use super::Section;
    super::super::section_rule::paint(
        frame.buffer_mut(),
        line(area, area.y),
        &member.map_or_else(
            || "Effective settings".into(),
            |member| format!("Effective · {}", member.name),
        ),
        Line::default(),
        app.orchestration.focus() == Section::Effective,
        app.look(),
    );
    app.orchestration.hits.borrow_mut().push((
        line(area, area.y),
        Control::SelectSection(Section::Effective),
    ));
    let Some(member) = member else {
        return;
    };
    let effective = &member.effective;
    let value = |source: &Source| snapshot.document.source_label(source);
    let digest = app
        .labels
        .digest()
        .filter(|(_, stale)| !*stale)
        .and_then(|(status, _)| status.members.get(&member.identity_id));
    let rows = [
        (
            "State",
            effective.state.value.clone(),
            value(&effective.state.source),
        ),
        (
            "Receiving",
            receiving_label(member),
            value(&effective.receiving.source),
        ),
        (
            "Sending",
            sending_word(&effective.sending.value).into(),
            value(&effective.sending.source),
        ),
        (
            "Routine",
            effective.routine.value.clone(),
            value(&effective.routine.source),
        ),
        (
            "Talk limit",
            effective
                .talk_limit
                .value
                .map_or_else(|| "unlimited".into(), |n| format!("{n}/h")),
            value(&effective.talk_limit.source),
        ),
        (
            "Digest mode",
            digest.map_or_else(
                || "Unavailable".into(),
                |setting| setting.setting_value.clone(),
            ),
            digest.map_or_else(String::new, |setting| match setting.setting_source {
                crate::labels::digest::SettingSource::Default => "Workspace".into(),
                crate::labels::digest::SettingSource::Member => "Member setting".into(),
            }),
        ),
    ];
    for (index, (name, setting, source)) in rows.into_iter().enumerate() {
        let source = if source.is_empty() {
            source
        } else {
            format!("  ← {source}")
        };
        text(
            frame,
            app,
            line(area, area.y + 1 + index as u16),
            &format!("{name:<11} {setting}{source}"),
            Role::Text,
        );
    }
    if let Some(at) = member.next_change_at_ms {
        text(
            frame,
            app,
            line(area, area.y + 7),
            &format!("Next change · {}", snapshot.clock(at)),
            Role::Muted,
        );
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
fn receiving_label(member: &Member) -> String {
    member
        .effective
        .receiving
        .value
        .as_ref()
        .map(|r| r.label())
        .unwrap_or_else(|| "unavailable".into())
}
pub(super) fn sending_word(value: &str) -> &str {
    match value {
        "leads" => "leads only",
        other => other,
    }
}
fn job_count(jobs: &crate::cron_service::rows::JobRows) -> String {
    format!("{}{}", jobs.rows.len(), if jobs.more { "+" } else { "" })
}
/// Why a held job waits, by name: the plan, the owner's focus, a member setting or Base.
fn hold_reason(snapshot: &Snapshot, job: &JobRow) -> Option<String> {
    let hold = job.hold.as_ref()?;
    Some(match hold.kind.as_str() {
        "plan" => hold.plan_id.as_deref().map_or_else(
            || "a plan".to_owned(),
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
        JobState::Ready => ("● ready".into(), "● ready", Role::Working),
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
fn job_rows(frame: &mut Frame, app: &App, snapshot: &Snapshot, area: Rect) {
    let look = app.look();
    let state = &app.orchestration;
    let jobs = match &snapshot.jobs {
        super::model::Jobs::Listed(jobs) => jobs,
        super::model::Jobs::Unavailable => return,
        super::model::Jobs::Failed(reason) => {
            super::super::section_rule::paint(
                frame.buffer_mut(),
                line(area, area.y),
                "Jobs",
                Line::default(),
                state.focus() == super::Section::Jobs,
                look,
            );
            let body = Rect::new(
                area.x,
                area.y + 1,
                area.width,
                area.height.saturating_sub(1),
            );
            failed(
                frame,
                app,
                body,
                &format!("✕ Could not read jobs · {reason}"),
            );
            return;
        }
    };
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
    super::super::section_rule::paint(
        frame.buffer_mut(),
        line(area, area.y),
        &format!("Jobs · {}", job_count(jobs)),
        Line::styled(note.join(" · "), look.role(Role::Muted)),
        state.focus() == super::Section::Jobs,
        look,
    );
    let body = Rect::new(
        area.x,
        area.y + 1,
        area.width,
        area.height.saturating_sub(1),
    );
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
    let focused = state.focus() == super::Section::Jobs;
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
