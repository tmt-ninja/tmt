//! The Activity context panel: what the selection in the focused area means. It is never focused
//! and reads only the held observation; Core owns every rule it explains.
use super::{
    Section,
    model::{Member, PlanRow, Receiving, Snapshot, Source, Verdict},
    route_matrix,
};
use crate::board::app::App;
use ratatui::{Frame, layout::Rect, text::Line};
use tmt_cli_style::Role;
use tmt_tui::components::strip;

/// What the panel explains, decided from the focused area and its selection.
enum Subject<'a> {
    Agent(&'a Member),
    Cell(&'a Member, &'a Member),
    Rule(&'a PlanRow),
}

fn subject<'a>(app: &'a App, snapshot: &'a Snapshot) -> Option<Subject<'a>> {
    let state = &app.orchestration;
    match state.focus() {
        Section::Matrix => {
            if let Some((from, to)) = route_matrix::selected(app) {
                return Some(Subject::Cell(from, to));
            }
        }
        Section::Deck if state.deck == super::DeckPage::Rules => {
            if let Some(plan) = state.selected_plan() {
                return Some(Subject::Rule(plan));
            }
        }
        _ => {}
    }
    selected_member(app, snapshot).map(Subject::Agent)
}

/// The agent selected in the Agents list, else the matrix row agent.
pub(in crate::board) fn selected_member<'a>(
    app: &App,
    snapshot: &'a Snapshot,
) -> Option<&'a Member> {
    let members = &snapshot.document.members;
    app.workspace_selected_member()
        .and_then(|target| match target {
            crate::board::workspace::OpsTarget::Member { identity_id, .. } => members
                .iter()
                .find(|member| member.identity_id == *identity_id),
            _ => None,
        })
        .or_else(|| {
            members
                .iter()
                .find(|member| Some(&member.identity_id) == app.orchestration.selected.as_ref())
        })
}

/// One setting a rule or person changed, in plain words, with the source that decided it.
fn changed(snapshot: &Snapshot, member: &Member) -> Vec<(String, String)> {
    let effective = &member.effective;
    let source = |source: &Source| snapshot.document.source_label(source);
    let mut rows = Vec::new();
    if !effective.state.source.defaulted {
        rows.push((
            format!("State {}", effective.state.value),
            source(&effective.state.source),
        ));
    }
    if !effective.receiving.source.defaulted {
        rows.push((
            receiving_words(effective.receiving.value.as_ref()),
            source(&effective.receiving.source),
        ));
    }
    if !effective.sending.source.defaulted {
        rows.push((
            format!(
                "Sends to {}",
                super::surface::sending_word(&effective.sending.value)
            ),
            source(&effective.sending.source),
        ));
    }
    if !effective.routine.source.defaulted {
        rows.push((
            format!("Routine {}", effective.routine.value),
            source(&effective.routine.source),
        ));
    }
    if !effective.talk_limit.source.defaulted {
        rows.push((
            effective.talk_limit.value.map_or_else(
                || "No talk limit".into(),
                |limit| format!("At most {limit} talks an hour"),
            ),
            source(&effective.talk_limit.source),
        ));
    }
    rows
}

fn receiving_words(receiving: Option<&Receiving>) -> String {
    match receiving {
        Some(Receiving::Batch { .. }) => format!(
            "Receives in batches of {}",
            receiving
                .map(Receiving::label)
                .unwrap_or_default()
                .trim_start_matches("batch ")
        ),
        Some(Receiving::Direct) => "Receives every message at once".into(),
        Some(Receiving::Auto) => "Receives when idle".into(),
        Some(Receiving::Urgent) => "Receives urgent messages only".into(),
        Some(Receiving::Hold) => "Receives nothing until released".into(),
        None => "Receiving unavailable".into(),
    }
}

/// How this agent's settings reach the others: messages to it wait or are held.
fn effect_on_others(member: &Member) -> Option<String> {
    match member.effective.receiving.value.as_ref()? {
        Receiving::Batch { .. } => Some(format!(
            "→ messages to {} wait for its next batch",
            member.name
        )),
        Receiving::Hold => Some(format!("→ messages to {} are held", member.name)),
        _ => None,
    }
}

fn lines(app: &App, snapshot: &Snapshot, subject: &Subject) -> (String, Vec<(String, Role)>) {
    match subject {
        Subject::Agent(member) => {
            let mut rows: Vec<(String, Role)> = changed(snapshot, member)
                .into_iter()
                .map(|(words, source)| (format!("{words}   ← {source}"), Role::Text))
                .collect();
            rows.push((
                if rows.is_empty() {
                    "Everything is the default.  w details".into()
                } else {
                    "Everything else is the default.  w details".into()
                },
                Role::Muted,
            ));
            rows.extend(effect_on_others(member).map(|line| (line, Role::Muted)));
            (format!("{} · why it behaves this way", member.name), rows)
        }
        Subject::Cell(from, to) => {
            let mut rows = Vec::new();
            let verdict = snapshot
                .sending
                .route(&from.identity_id, &to.identity_id)
                .map(|route| &route.verdict);
            let pair = snapshot.sending.pair(&from.identity_id, &to.identity_id);
            let count = pair.map_or(0, |pair| pair.count);
            let limit = pair
                .and_then(|pair| pair.limit)
                .map_or_else(String::new, |limit| {
                    format!(" (limit {limit}/h, shared both ways)")
                });
            rows.push(match verdict {
                Some(Verdict::Allowed) => (
                    format!("Allowed to send · {count} this hour{limit}"),
                    Role::Text,
                ),
                Some(Verdict::Blocked) => ("Blocked: messages are not sent".into(), Role::Blocked),
                Some(Verdict::NeedsPerson) => {
                    ("Needs a person to allow each message".into(), Role::Waiting)
                }
                None => ("Route unavailable".into(), Role::Muted),
            });
            if !to.effective.receiving.source.defaulted {
                rows.push((
                    format!(
                        "{} {} ← {}",
                        to.name,
                        receiving_words(to.effective.receiving.value.as_ref()).to_lowercase(),
                        snapshot
                            .document
                            .source_label(&to.effective.receiving.source)
                    ),
                    Role::Text,
                ));
            }
            let back = selected_member(app, snapshot).map_or("the agent", |m| m.name.as_str());
            rows.push((
                format!("w full reasoning   a allow now for 1h   Esc back to {back}"),
                Role::Muted,
            ));
            (format!("{} → {} · this cell", from.name, to.name), rows)
        }
        Subject::Rule(plan) => {
            let at = snapshot.document.at_ms;
            let active = snapshot.document.timeline.iter().any(|slot| {
                slot.start_ms <= at && at < slot.end_ms && slot.plan_ids.contains(&plan.id)
            });
            let now = match (plan.enabled, active) {
                (false, _) => "off",
                (true, true) => "active now",
                (true, false) => "not active now",
            };
            let toggle = if plan.enabled {
                "Space off"
            } else {
                "Space on"
            };
            (
                format!("{} · what this rule does", plan.name),
                vec![
                    (format!("{} · {} · {now}", plan.who, plan.when), Role::Text),
                    (
                        format!("Sets: {}.  ⏎ edit  {toggle}", plan.sets),
                        Role::Text,
                    ),
                    (
                        "Marked ▌ in the agent list and the matrix.".into(),
                        Role::Muted,
                    ),
                ],
            )
        }
    }
}

pub(in crate::board) fn paint(frame: &mut Frame, app: &App, area: Rect) {
    if area.is_empty() {
        return;
    }
    let look = app.look();
    let Some(snapshot) = app.orchestration.snapshot() else {
        return;
    };
    let Some(subject) = subject(app, snapshot) else {
        return;
    };
    let (title, mut rows) = lines(app, snapshot, &subject);
    // Rows that do not fit fold into one `+N more` line; the last row, which names the keys,
    // stays.
    let room = usize::from(area.height.saturating_sub(1));
    if rows.len() > room && room >= 3 {
        let last = rows.pop().expect("more rows than room");
        let hidden = rows.len() - (room - 2);
        rows.truncate(room - 2);
        rows.push((format!("+{hidden} more  w details"), Role::Muted));
        rows.push(last);
    }
    rows.truncate(room);
    crate::board::section_rule::paint(
        frame.buffer_mut(),
        Rect { height: 1, ..area },
        &title,
        Line::default(),
        false,
        look,
    );
    for (offset, (text, role)) in rows.into_iter().enumerate() {
        strip::paint_left(
            frame.buffer_mut(),
            Rect::new(
                area.x + 2,
                area.y + 1 + offset as u16,
                area.width.saturating_sub(2),
                1,
            ),
            Line::styled(crate::board::notes::sanitize(&text), look.role(role)),
        );
    }
}

/// The agents the selected rule applies to, for the ▌ marks; empty unless a rule is selected.
pub(in crate::board) fn rule_members(app: &App) -> Vec<String> {
    let state = &app.orchestration;
    if state.focus() != Section::Deck || state.deck != super::DeckPage::Rules {
        return Vec::new();
    }
    let (Some(snapshot), Some(plan)) = (state.snapshot(), state.selected_plan()) else {
        return Vec::new();
    };
    snapshot
        .document
        .members
        .iter()
        .filter(|member| member.active_plans.contains(&plan.id))
        .map(|member| member.identity_id.clone())
        .collect()
}
