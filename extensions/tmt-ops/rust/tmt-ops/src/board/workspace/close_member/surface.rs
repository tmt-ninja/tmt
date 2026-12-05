//! The existing workspace overlay owns one shared Confirm dialog and its painted hits.
use super::*;
use crate::board::app::Overlay;
use ratatui::{Frame, layout::Rect, text::Line};
use tmt_cli_style::Role;
use tmt_tui::components::{Button, Dialog, DialogKind, DialogState, Focus, Placement, strip};
use unicode_width::UnicodeWidthStr;

/// One button of the close dialog; its position in [`actions`] is its slot.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(super) enum Act {
    Delete,
    DeleteAndPublish,
    DeleteIdentity,
    Jump,
    Cancel,
    Close,
}

impl Act {
    fn label(self) -> &'static str {
        match self {
            Self::Delete => "Delete",
            Self::DeleteAndPublish => "Delete and publish",
            Self::DeleteIdentity => "Delete identity",
            Self::Jump => "Jump to pane",
            Self::Cancel => "Cancel",
            Self::Close => "Close",
        }
    }
}

pub(super) fn actions(draft: &Draft, jump: bool, publish: bool) -> Vec<Act> {
    if draft.stage == Stage::Pending {
        return vec![Act::Close];
    }
    match draft.close.as_ref().and_then(|close| close.result.as_ref()) {
        Some(Outcome::Refused { .. }) if jump => vec![Act::DeleteIdentity, Act::Jump, Act::Cancel],
        Some(Outcome::Refused { .. }) => vec![Act::DeleteIdentity, Act::Cancel],
        Some(_) => vec![Act::Close],
        None if publish => vec![Act::DeleteAndPublish, Act::Delete, Act::Cancel],
        None => vec![Act::Delete, Act::Cancel],
    }
}

pub(super) fn drawn_focus(focus: DialogState, acts: &[Act], buttons: &[Button<'_>]) -> DialogState {
    if focus
        .button(buttons)
        .is_some_and(|index| buttons[index].is_enabled())
    {
        return focus;
    }
    let cancel = acts
        .iter()
        .zip(buttons)
        .position(|(act, button)| matches!(act, Act::Cancel | Act::Close) && button.is_enabled());
    DialogState {
        focus: Focus::Buttons(cancel.unwrap_or(0)),
    }
}

fn hint(act: Act, choices: usize) -> String {
    let label = match act {
        Act::Delete => "delete",
        Act::DeleteAndPublish => "delete and publish",
        Act::DeleteIdentity => "delete identity",
        Act::Jump => "jump to pane",
        Act::Cancel => "cancel",
        Act::Close => "close",
    };
    if choices > 1 {
        format!("⏎ {label} · ←→ choose")
    } else {
        format!("⏎ {label}")
    }
}
fn title(draft: &Draft) -> String {
    match draft.close.as_ref().and_then(|close| close.squad.as_ref()) {
        Some(squad) => format!("Delete squad {}", squad.room.name),
        None => format!(
            "Delete {}",
            draft.member.as_ref().expect("frozen member").name
        ),
    }
}
fn text(draft: &Draft, jump: bool) -> Vec<(String, Role)> {
    let mut rows = Vec::new();
    let mut push = |text: String, role| rows.push((text, role));
    let squad = draft.close.as_ref().and_then(|close| close.squad.as_ref());
    if let Some(squad) = squad.filter(|_| draft.stage != Stage::Pending) {
        for line in squad.review(draft.timer_outcome()) {
            push(line, Role::Text);
        }
        return rows;
    }
    if draft.stage == Stage::Pending {
        push(
            "◌ Checking and applying the reviewed operation…".into(),
            Role::Waiting,
        );
        push(
            "Closing this dialog keeps the operation running. Nothing is retried.".into(),
            Role::Muted,
        );
    } else if let Some(result) = draft.close.as_ref().and_then(|c| c.result.as_ref()) {
        let member = draft.member.as_ref().expect("frozen member");
        match result {
            Outcome::Changed { pane_reason } => {
                push(
                    format!("✗ {} changed or was removed; reopen to retry.", member.name),
                    Role::Blocked,
                );
                push(
                    "No same-name successor is selected and nothing is retried.".into(),
                    Role::Muted,
                );
                if let Some(reason) = pane_reason {
                    push(format!("Pane left open · {reason}"), Role::Muted);
                }
            }
            Outcome::Refused {
                step,
                error,
                pane_reason,
            } => {
                push(
                    format!(
                        "✗ Could not {} {}",
                        if *step == Step::Stop {
                            "stop"
                        } else {
                            "delete"
                        },
                        member.name
                    ),
                    Role::Blocked,
                );
                let unavailable = *step == Step::Stop
                    && error.code == "RESUME_UNAVAILABLE"
                    && error.signalled == Some(false);
                if unavailable {
                    push(
                        "No recorded agent session · nothing was signalled.".into(),
                        Role::Text,
                    );
                    push("Delete may follow; Core checks it.".into(), Role::Text);
                } else if error.code == "AGENT_RUNNING" {
                    push("Core could not confirm it stopped.".into(), Role::Text);
                    push(
                        if jump {
                            "Quit it in its pane, then choose Delete identity."
                        } else {
                            "Wait for it to stop, then choose Delete identity."
                        }
                        .into(),
                        Role::Text,
                    );
                } else if *step == Step::Delete {
                    let stopped = pane_reason.is_some()
                        || matches!(
                            draft.operation.as_ref(),
                            Some(Change::CloseMember(Request {
                                mode: Mode::CloseAndDelete,
                                ..
                            }))
                        );
                    push(
                        format!(
                            "{}Deletion was not confirmed: {}",
                            if stopped { "Agent stopped. " } else { "" },
                            error.message
                        ),
                        Role::Blocked,
                    );
                    push(
                        "Delete asks Core to check again; nothing is retried automatically.".into(),
                        Role::Text,
                    );
                } else {
                    push(error.message.clone(), Role::Blocked);
                    push(
                        match error.signalled {
                            Some(true) if jump => {
                                "A stop was requested. Quit it in its pane, or wait for the stop to finish."
                            }
                            Some(true) => "A stop was requested. Wait for it to finish before deleting.",
                            Some(false) => "Nothing was signalled.",
                            None => "Whether a stop was requested is unknown.",
                        }
                        .into(),
                        Role::Muted,
                    );
                    if error.signalled != Some(true) {
                        push("Delete may follow; Core checks it.".into(), Role::Text);
                    }
                }
                if let Some(reason) = pane_reason {
                    push(format!("Pane left open · {reason}"), Role::Muted);
                }
            }
            Outcome::Removed { .. } => unreachable!("removed closes the dialog"),
        }
    } else {
        let member = draft.member.as_ref().expect("frozen member");
        push(
            format!("{} stops and leaves the board.", member.name),
            Role::Text,
        );
        push("Its conversation and notes are kept.".into(), Role::Text);
    }
    rows
}
pub(in crate::board::workspace) fn render(frame: &mut Frame, app: &App, draft: &Draft, body: Rect) {
    let close = draft.close.as_ref().expect("close dialog");
    let look = app.look();
    let compact = body.height < 8 || body.width < 34;
    let body = if compact { frame.area() } else { body };
    let pane = draft.member.as_ref().is_some_and(|member| {
        app.references
            .agents
            .get(&member.id)
            .is_some_and(|agent| agent.parameters["pane"].as_str().is_some())
    });
    let title = title(draft);
    let mut content = if compact {
        vec![("Enlarge to review · Esc close".into(), Role::Muted)]
    } else {
        text(draft, pane)
    };
    let mut publish = false;
    if !compact
        && draft.stage == Stage::Review
        && let Some(squad) = close.squad.as_ref().filter(|squad| squad.lead)
    {
        let lines = match &squad.publication {
            None => vec!["Checking the leads update. Delete alone keeps Core's leads.".into()],
            Some(Err(_)) => {
                vec!["The leads update is unavailable. Delete keeps Core's leads.".into()]
            }
            Some(Ok(preview)) => {
                let lines = preview.deletion_lines();
                let measurement = Dialog {
                    title: title.clone(),
                    kind: DialogKind::Confirm,
                    placement: Placement::Center,
                    hints: String::new(),
                    buttons: vec![Button::secondary("Cancel")],
                }
                .areas(body, [90, 30], false);
                let row_count = content
                    .iter()
                    .map(|(line, _)| line)
                    .chain(&lines)
                    .map(|line| {
                        crate::board::notes::wrap(line, usize::from(measurement.content.width))
                            .len()
                    })
                    .sum::<usize>();
                publish = row_count <= usize::from(measurement.content.height);
                if publish {
                    lines
                } else {
                    vec!["The leads update does not fit here. Delete keeps Core's leads.".into()]
                }
            }
        };
        content.extend(lines.into_iter().map(|line| (line, Role::Muted)));
    }
    let acts = if compact {
        vec![Act::Cancel]
    } else {
        actions(draft, pane, publish)
    };
    let make_dialog = |enabled: bool| Dialog {
        title: title.clone(),
        kind: DialogKind::Confirm,
        placement: Placement::Center,
        hints: String::new(),
        buttons: acts
            .iter()
            .map(|act| match act {
                Act::Cancel | Act::Close => Button::secondary(act.label()),
                Act::Jump => Button::secondary(act.label()).enabled(enabled && pane),
                Act::Delete | Act::DeleteIdentity | Act::DeleteAndPublish => {
                    Button::primary(act.label())
                        .destructive(true)
                        .enabled(enabled)
                }
            })
            .collect(),
    };
    let mut dialog = make_dialog(false);
    let probe = dialog.areas(body, [90, 30], false);
    let widest_hint = if compact {
        String::new()
    } else {
        acts.iter()
            .map(|act| hint(*act, acts.len()))
            .max_by_key(|hint| hint.chars().count())
            .unwrap_or_default()
    };
    dialog.hints = widest_hint.clone();
    let hint_in_content = !compact && dialog.footer_width() > probe.footer.width;
    if hint_in_content {
        dialog.hints.clear();
    }
    let width = content
        .iter()
        .map(|(text, _)| text.width())
        .chain([
            title.width() + 2,
            usize::from(dialog.footer_width()),
            widest_hint.width(),
        ])
        .max()
        .unwrap_or(0)
        .saturating_add(4)
        .min(90) as u16;
    let mut lines: Vec<_> = content
        .into_iter()
        .flat_map(|(text, role)| {
            crate::board::notes::wrap(
                &super::super::render::safe(&text),
                usize::from(probe.content.width.min(width.saturating_sub(4))),
            )
            .into_iter()
            .map(move |line| (line, role))
        })
        .collect();
    let rows = lines.len() + usize::from(hint_in_content);
    let areas = dialog.areas(
        body,
        [width, rows.saturating_add(4).min(u16::MAX as usize) as u16],
        false,
    );
    let readable =
        !compact && areas.content.width >= 20 && rows <= usize::from(areas.content.height);
    let mut dialog = make_dialog(readable);
    let review = drawn_focus(draft.review, &acts, &dialog.buttons);
    if !compact
        && let Some(index) = review.button(&dialog.buttons)
        && dialog.buttons[index].is_enabled()
    {
        let hint = hint(acts[index], if readable { acts.len() } else { 1 });
        if hint_in_content {
            lines.push((hint, Role::Muted));
        } else {
            dialog.hints = hint;
        }
    }
    let mut scroll = draft.scroll.borrow_mut();
    scroll.update(areas.content, lines.len(), None);
    let mut hits = crate::board::buttons::paint_dialog(
        app,
        frame.buffer_mut(),
        &dialog,
        areas,
        &review,
        Overlay::Workspace,
    );
    for (i, (line, role)) in lines
        .iter()
        .skip(scroll.offset())
        .take(usize::from(areas.content.height))
        .enumerate()
    {
        strip::paint_left(
            frame.buffer_mut(),
            Rect::new(
                areas.content.x,
                areas.content.y + i as u16,
                areas.content.width,
                1,
            ),
            Line::styled(line, look.role(*role)),
        );
    }
    if areas.position.height > 0 && scroll.limit() > 0 {
        strip::paint_left(
            frame.buffer_mut(),
            areas.position,
            Line::styled(
                format!("Read · {}", scroll.position()),
                look.role(Role::Muted),
            ),
        );
    }
    // The shared painter reports geometry for disabled chips too. Keep only
    // enabled rectangles in the map used by keyboard and mouse activation.
    for (button, rect) in dialog.buttons.iter().zip(&mut hits.buttons) {
        if !button.is_enabled() {
            *rect = None;
        }
    }
    let mut controls = [None; 3];
    for (i, rect) in hits.buttons.iter().enumerate().take(3) {
        controls[i] = *rect;
    }
    draft.controls.set(controls);
    *close.hits.borrow_mut() = hits;
    *close.painted.borrow_mut() = acts;
    app.input_band.set(Some(areas.outer));
    app.peek_areas.set(Overlay::Workspace, Some(areas.outer));
}
