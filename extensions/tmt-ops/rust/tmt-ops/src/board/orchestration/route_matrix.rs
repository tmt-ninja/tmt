//! Activity's matrix is a projection of Core's ordered routes and unordered talk pairs.

use super::{
    Control, Section,
    model::{Member, Receiving, RouteSource, Snapshot, Verdict},
};
use crate::board::app::App;
use ratatui::{
    Frame,
    layout::Rect,
    style::Modifier,
    text::{Line, Span},
};
use tmt_cli_style::{
    Role,
    grid::{self, Align, Truncate},
};
use tmt_tui::components::strip;
use unicode_width::UnicodeWidthStr;

#[derive(Clone, Default)]
pub(in crate::board) struct Selection {
    pub expanded: bool,
    pub header: Option<Header>,
    narrow: std::cell::Cell<bool>,
    scope: Option<MatrixScope>,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(in crate::board) enum Header {
    Sender,
    Recipient,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum MatrixScope {
    Squad(String),
    Leads,
}

fn scopes(app: &App) -> Vec<(MatrixScope, String)> {
    let mut result = Vec::new();
    if let Some(workspace) = app.workspace_snapshot() {
        result.extend(workspace.roster.squads.iter().map(|squad| {
            (
                MatrixScope::Squad(squad.room_id.clone()),
                squad.name.clone(),
            )
        }));
    }
    result.push((MatrixScope::Leads, "Leads".into()));
    result
}

fn scope(app: &App) -> Option<(MatrixScope, String)> {
    let choices = scopes(app);
    let picked = app.orchestration.matrix.scope.as_ref();
    let roster = app.workspace_snapshot().map(|workspace| &workspace.roster);
    let overview = app
        .orchestration
        .snapshot()
        .map(|snapshot| &snapshot.document);
    // Without a pick, the matrix shows the squad of the agent selected in the list.
    let agent = app
        .workspace_selected_member()
        .and_then(|target| match target {
            crate::board::workspace::OpsTarget::Member { identity_id, .. } => Some(identity_id),
            _ => None,
        });
    choices
        .iter()
        .find(|(scope, _)| Some(scope) == picked)
        .or_else(|| {
            let agent = agent.as_ref()?;
            choices.iter().find(|(scope, _)| {
                let MatrixScope::Squad(room) = scope else {
                    return false;
                };
                roster
                    .and_then(|roster| roster.squads.iter().find(|squad| &squad.room_id == room))
                    .is_some_and(|squad| squad.members.contains(agent))
            })
        })
        .or_else(|| {
            choices.iter().find(|(scope, _)| {
                let MatrixScope::Squad(room) = scope else {
                    return false;
                };
                roster
                    .and_then(|roster| roster.squads.iter().find(|squad| &squad.room_id == room))
                    .is_some_and(|squad| {
                        overview.is_none_or(|overview| {
                            overview
                                .members
                                .iter()
                                .any(|member| squad.members.contains(&member.identity_id))
                        })
                    })
            })
        })
        .cloned()
}

pub(super) fn members<'a>(app: &App, snapshot: &'a Snapshot) -> Vec<&'a Member> {
    let Some((scope, _)) = scope(app) else {
        return snapshot.document.members.iter().collect();
    };
    let ids = match scope {
        MatrixScope::Squad(room) => app
            .workspace_snapshot()
            .and_then(|workspace| {
                workspace
                    .roster
                    .squads
                    .iter()
                    .find(|squad| squad.room_id == room)
            })
            .map(|squad| &squad.members),
        MatrixScope::Leads => snapshot.sending.leads.as_ref(),
    };
    snapshot
        .document
        .members
        .iter()
        .filter(|member| ids.is_some_and(|ids| ids.contains(&member.identity_id)))
        .collect()
}

/// The agent rows the matrix draws: the agents in view, or one row for its loading or empty line.
pub(in crate::board) fn rows(app: &App) -> u16 {
    app.orchestration
        .snapshot()
        .map_or(1, |snapshot| members(app, snapshot).len().max(1))
        .try_into()
        .unwrap_or(u16::MAX)
}

/// Both directions resolve to the same pair. The arrows select ordered routes.
pub(in crate::board) fn selected(app: &App) -> Option<(&Member, &Member)> {
    let state = &app.orchestration;
    let members = members(app, state.snapshot()?);
    let from = members
        .iter()
        .copied()
        .find(|m| Some(&m.identity_id) == state.selected.as_ref())
        .or_else(|| members.first().copied())?;
    let to = members
        .iter()
        .copied()
        .find(|m| Some(&m.identity_id) == state.target.as_ref())
        .or_else(|| {
            members
                .iter()
                .copied()
                .find(|m| m.identity_id != from.identity_id)
        })
        .unwrap_or(from);
    Some((from, to))
}

fn receiving(member: &Member, digest_off: bool) -> (String, &'static str, Role) {
    let field = &member.effective.receiving;
    if digest_off {
        return ("direct".into(), "✓", Role::Working);
    }
    match field.value.as_ref().filter(|_| field.available) {
        Some(value) => {
            let (mark, role) = match value {
                // ● is for working only (#7256): direct receiving reads as on.
                Receiving::Direct => ("✓", Role::Working),
                Receiving::Auto => ("◌", Role::Muted),
                Receiving::Batch { .. } => ("◷", Role::MatrixBatch),
                Receiving::Urgent => ("▲", Role::MatrixUrgent),
                Receiving::Hold => ("‖", Role::Waiting),
            };
            (value.label(), mark, role)
        }
        None => ("unavailable".into(), "—", Role::Muted),
    }
}

/// One cell: `✓ N` can send (N this hour), `◷ N` waits for a batch or a person, `✕` blocked.
fn tile(
    snapshot: &Snapshot,
    from: &Member,
    to: &Member,
    digest_off: bool,
    live: bool,
) -> (String, Role) {
    if from.identity_id == to.identity_id {
        return ("·".into(), Role::Dim);
    }
    let route = snapshot.sending.route(&from.identity_id, &to.identity_id);
    let pair = live
        .then(|| snapshot.sending.pair(&from.identity_id, &to.identity_id))
        .flatten();
    let count = match pair {
        Some(pair) => format!(" {}", pair.count),
        None if live && snapshot.sending.talks.is_some() && !snapshot.sending.talks_truncated => {
            " 0".into()
        }
        None => String::new(),
    };
    if route.is_some_and(|r| r.verdict == Verdict::Blocked) {
        return ("✕".into(), Role::Blocked);
    }
    let Some(route) = route else {
        return ("—".into(), Role::Muted);
    };
    let waits = pair.is_some_and(|pair| pair.held)
        || route.verdict == Verdict::NeedsPerson
        || (!digest_off
            && matches!(
                to.effective.receiving.value,
                Some(Receiving::Batch { .. } | Receiving::Hold)
            ));
    if waits {
        return (format!("◷{count}"), Role::MatrixBatch);
    }
    let role = if matches!(route.source, RouteSource::Grant { .. }) {
        Role::Accent
    } else {
        Role::Working
    };
    (format!("✓{count}"), role)
}

fn digest_off(app: &App) -> bool {
    app.labels
        .digest()
        .filter(|(_, stale)| !*stale)
        .and_then(|(digest, _)| digest.global.as_ref())
        .is_some_and(|global| !global.enabled)
}

pub(in crate::board) fn actions(app: &App) -> (bool, bool) {
    let state = &app.orchestration;
    let Some(snapshot) = state.snapshot().filter(|s| {
        s.writes
            && state.follow_now
            && state.failure.is_none()
            && !state.unavailable
            && s.sending.routes.is_some()
            && state.matrix.header.is_none()
    }) else {
        return (false, false);
    };
    let Some((from, to)) = selected(app) else {
        return (false, false);
    };
    let held = snapshot
        .sending
        .pair(&from.identity_id, &to.identity_id)
        .is_some_and(|pair| pair.held);
    let restricted = !held
        && snapshot
            .sending
            .route(&from.identity_id, &to.identity_id)
            .is_some_and(|route| route.verdict == Verdict::Blocked);
    (restricted, held)
}

fn title(app: &App) -> String {
    let name = scope(app).map_or_else(|| "all agents".into(), |(_, title)| title);
    format!("Who can talk to whom · {name}")
}

fn write_row(frame: &mut Frame, row: Rect, spans: Vec<Span<'static>>) {
    strip::paint_left(frame.buffer_mut(), row, Line::from(spans));
}

fn row(area: Rect, index: u16) -> Rect {
    Rect::new(
        area.x,
        area.y.saturating_add(index),
        area.width,
        u16::from(index < area.height),
    )
}

pub(in crate::board) fn paint(frame: &mut Frame, app: &App, area: Rect, narrow: bool) {
    if area.is_empty() {
        return;
    }
    let state = &app.orchestration;
    state.matrix.narrow.set(narrow);
    let focused = state.focus() == Section::Matrix;
    let look = app.look();
    let styled =
        |value: String, role| Span::styled(crate::board::notes::sanitize(&value), look.role(role));
    let single = |frame: &mut Frame, y, value, role| {
        write_row(frame, row(area, y), vec![styled(value, role)])
    };
    super::super::section_rule::paint(
        frame.buffer_mut(),
        row(area, 0),
        &title(app),
        Line::default(),
        focused,
        look,
    );
    state
        .hits
        .borrow_mut()
        .push((row(area, 0), Control::SelectSection(Section::Matrix)));
    let stale = state.failure.is_some() || state.unavailable;
    let Some(snapshot) = state.snapshot() else {
        let message = if stale {
            "✕ Core unavailable · r retry"
        } else {
            "░ ░ ░ Loading routes…"
        };
        single(
            frame,
            1,
            message.into(),
            if stale { Role::Blocked } else { Role::Muted },
        );
        return;
    };
    if snapshot.sending.routes.is_none() || stale {
        single(
            frame,
            1,
            format!(
                "✕ Routes unavailable · as of {} · r retry",
                snapshot.clock(snapshot.document.observed_at_ms)
            ),
            Role::Blocked,
        );
        if snapshot.sending.routes.is_none() {
            return;
        }
    }
    let members = members(app, snapshot);
    let Some((from, to)) = selected(app) else {
        single(
            frame,
            2,
            "No agents in this view · / switch squad".into(),
            Role::Muted,
        );
        return;
    };
    if members.len() == 1 {
        single(
            frame,
            2,
            format!("Only {} · no routes · / switch squad", from.name),
            Role::Muted,
        );
        return;
    }
    let digest_off = digest_off(app);
    let mut top = 1 + u16::from(stale);
    if digest_off {
        single(
            frame,
            top,
            "○ Digest off · receiving is direct".into(),
            Role::Waiting,
        );
        top += 1;
    }
    let matrix = &state.matrix;
    let legend = "✓ can send (N = this hour)  ◷ waits for a batch  ✕ blocked";
    let show_legend = legend.width() <= usize::from(area.width)
        && usize::from(area.height.saturating_sub(top)) >= members.len() + 2;
    let marked = super::context::rule_members(app);
    let r = members
        .iter()
        .position(|m| m.identity_id == from.identity_id)
        .unwrap_or_default();
    let c = members
        .iter()
        .position(|m| m.identity_id == to.identity_id)
        .unwrap_or_default();
    // On Activity the context panel explains the selected cell; only the expanded matrix
    // keeps its own detail rows.
    let details = match (matrix.expanded, area.height >= 13) {
        (false, _) => 0,
        (true, true) => 5,
        (true, false) => 2,
    };
    let rows = usize::from(
        area.height
            .saturating_sub(top + details + u16::from(!narrow) + u16::from(show_legend)),
    );
    let fit = |value: &str, width, align| {
        grid::fit(
            &crate::board::notes::sanitize(value),
            width,
            align,
            Truncate::End,
        )
    };
    if narrow {
        single(
            frame,
            top,
            format!(
                "{} · {}",
                from.name,
                super::surface::sending_word(&from.effective.sending.value),
            ),
            Role::Muted,
        );
        top += 1;
        let start = c.saturating_sub(rows.saturating_sub(2));
        for (column, member) in members
            .iter()
            .enumerate()
            .skip(start)
            .take(rows.saturating_sub(1))
        {
            let (mark, role) = tile(snapshot, from, member, digest_off, state.follow_now);
            let picked = focused && c == column;
            let suffix = {
                let value = match role {
                    Role::Blocked => {
                        super::surface::sending_word(&from.effective.sending.value).into()
                    }
                    Role::Dim => "self".into(),
                    Role::Muted => "route unavailable".into(),
                    Role::Working | Role::Accent => {
                        let (value, _, _) = receiving(member, digest_off);
                        let source = snapshot
                            .sending
                            .route(&from.identity_id, &member.identity_id)
                            .map(|route| &route.source);
                        if let Some(RouteSource::Grant { until_ms }) = source {
                            format!("until {} · {value}", snapshot.clock(*until_ms))
                        } else {
                            value
                        }
                    }
                    _ => receiving(member, digest_off).0,
                };
                format!(" · {value}")
            };
            let rect = row(area, top);
            let pointer = if picked { "▸ " } else { "  " };
            strip::paint_left(
                frame.buffer_mut(),
                rect,
                Line::styled(
                    fit(
                        &format!("{pointer}{mark} {}{suffix}", member.name),
                        usize::from(rect.width),
                        Align::Left,
                    ),
                    look.selected(picked, look.role(if stale { Role::Dim } else { role })),
                ),
            );
            state
                .hits
                .borrow_mut()
                .push((rect, Control::MatrixCell(r, column, None)));
            top += 1;
        }
    } else {
        let widest = members
            .iter()
            .map(|member| member.name.width())
            .max()
            .unwrap_or(4) as u16;
        // The gutter fits the `from ↓   to →` header as well as the longest name.
        let gutter = (widest + 4).clamp(15, 24).min(area.width / 2);
        // Columns are headed by agent names, cut to fit at most nine cells.
        let stride = (widest + 2).clamp(5, 10);
        let count = usize::from((area.width - gutter) / stride);
        let start = c.saturating_sub(count.saturating_sub(1));
        let left = |y| Rect {
            width: gutter,
            ..row(area, y)
        };
        write_row(
            frame,
            left(top),
            vec![styled("from ↓   to →".into(), Role::Muted)],
        );
        let columns: Vec<_> = members.iter().enumerate().skip(start).take(count).collect();
        for (offset, &(column, member)) in columns.iter().enumerate() {
            let rect = Rect::new(
                area.x + gutter + offset as u16 * stride,
                area.y + top,
                stride,
                row(area, top).height,
            );
            let label = member.name.clone();
            let picked = focused && c == column;
            let header = |frame: &mut Frame, rect: Rect, value: &str, role| {
                // The last cell is an unpainted gutter. Center before taking it out so
                // the header still uses the same anchor as the route glyph.
                let centered = fit(value, usize::from(stride), Align::Center);
                let content = usize::from(stride - 1);
                strip::paint_left(
                    frame.buffer_mut(),
                    Rect {
                        width: stride - 1,
                        ..rect
                    },
                    Line::styled(
                        fit(centered.trim_end(), content, Align::Left),
                        look.selected(picked, look.role(role)),
                    ),
                );
            };
            header(frame, rect, &label, Role::Text);
            state.hits.borrow_mut().push((
                rect,
                Control::MatrixCell(r, column, Some(Header::Recipient)),
            ));
        }
        top += 1;
        let start = r.saturating_sub(rows.saturating_sub(1));
        for (ri, member) in members.iter().enumerate().skip(start).take(rows) {
            let rect = left(top);
            // ▌ marks the agents the selected rule applies to.
            let mark = if marked.contains(&member.identity_id) {
                "▌"
            } else {
                " "
            };
            let label = format!("{mark} {}", member.name);
            strip::paint_left(
                frame.buffer_mut(),
                rect,
                Line::styled(
                    fit(&label, usize::from(gutter), Align::Left),
                    look.selected(focused && ri == r, look.role(Role::Text)),
                ),
            );
            state
                .hits
                .borrow_mut()
                .push((rect, Control::MatrixCell(ri, c, Some(Header::Sender))));
            for (offset, &(ci, target)) in columns.iter().enumerate() {
                let rect = Rect::new(
                    area.x + gutter + offset as u16 * stride,
                    area.y + top,
                    stride,
                    1,
                );
                let (mark, role) = tile(snapshot, member, target, digest_off, state.follow_now);
                let highlighted = state.plan_selection.as_deref().is_some_and(|plan| {
                    deciding_plan(snapshot, member, target, digest_off) == Some(plan)
                        || receives_from_plan(snapshot, member, target, digest_off, plan)
                });
                let selected = focused && ri == r && c == ci && matrix.header.is_none();
                let role = if stale { Role::Dim } else { role };
                let base = if selected {
                    app.selection_ink_regions.borrow_mut().push(rect);
                    look.selected(true, look.role(role))
                } else {
                    tmt_cli_style::theme::screen::matrix_tile(&look.theme, role, look.depth)
                };
                let style = if highlighted {
                    base.add_modifier(Modifier::UNDERLINED)
                } else {
                    base
                };
                strip::paint_left(
                    frame.buffer_mut(),
                    rect,
                    Line::styled(fit(&mark, usize::from(stride), Align::Center), style),
                );
                state
                    .hits
                    .borrow_mut()
                    .push((rect, Control::MatrixCell(ri, ci, None)));
            }
            top += 1;
        }
    }
    if show_legend {
        single(frame, top, legend.into(), Role::Muted);
        top += 1;
    }
    if details == 0 {
        return;
    }
    let hidden = members.len().saturating_sub(rows);
    let arrow = if hidden > 0 && !narrow {
        format!(" · {hidden} offscreen")
    } else {
        String::new()
    };
    let label = match matrix.header {
        Some(Header::Sender) => format!("{} · sends", from.name),
        Some(Header::Recipient) => format!("{} · receives", to.name),
        None => format!("{} → {}", from.name, to.name),
    };
    single(frame, top, format!("{label}{arrow}"), Role::Text);
    for (offset, value) in detail(
        snapshot,
        from,
        to,
        digest_off,
        state.follow_now,
        matrix.header,
    )
    .into_iter()
    .take(usize::from(details - 1))
    .enumerate()
    {
        single(frame, top + 1 + offset as u16, value, Role::Muted);
    }
}

fn receives_from_plan(
    snapshot: &Snapshot,
    from: &Member,
    to: &Member,
    digest_off: bool,
    plan: &str,
) -> bool {
    !digest_off
        && snapshot
            .sending
            .route(&from.identity_id, &to.identity_id)
            .is_some_and(|route| {
                route.verdict == Verdict::Allowed && matches!(route.source, RouteSource::Policy(_))
            })
        && to.effective.receiving.source.plan_id.as_deref() == Some(plan)
}

fn deciding_plan<'a>(
    snapshot: &'a Snapshot,
    from: &'a Member,
    to: &'a Member,
    digest_off: bool,
) -> Option<&'a str> {
    let route = snapshot.sending.route(&from.identity_id, &to.identity_id)?;
    match &route.source {
        RouteSource::Policy(source) if route.verdict == Verdict::Allowed && !digest_off => to
            .effective
            .receiving
            .source
            .plan_id
            .as_deref()
            .or(source.plan_id.as_deref()),
        RouteSource::Policy(source) => source.plan_id.as_deref(),
        RouteSource::Grant { .. } => None,
    }
}

fn detail(
    snapshot: &Snapshot,
    from: &Member,
    to: &Member,
    digest_off: bool,
    live: bool,
    header: Option<Header>,
) -> Vec<String> {
    let sender = &from.effective.sending;
    let receive = |m: &Member| {
        let (value, mark, _) = receiving(m, digest_off);
        let source = if digest_off {
            "Digest off".into()
        } else {
            snapshot
                .document
                .source_label(&m.effective.receiving.source)
        };
        format!("Receiving {mark} {value} ← {source}")
    };
    let next = |ms: Option<u64>| ms.map_or_else(|| "—".into(), |ms| snapshot.clock(ms));
    match header {
        Some(Header::Sender) => vec![
            format!(
                "Sending {} ← {}",
                sender.value,
                snapshot.document.source_label(&sender.source)
            ),
            receive(from),
            format!("Next change {}", next(from.next_change_at_ms)),
        ],
        Some(Header::Recipient) => vec![
            receive(to),
            format!("Next change {}", next(to.next_change_at_ms)),
        ],
        None => {
            let route = snapshot.sending.route(&from.identity_id, &to.identity_id);
            let allowed = route.map_or_else(
                || "Send —".into(),
                |route| match &route.source {
                    RouteSource::Grant { until_ms } => {
                        format!("Send ✓ until {} ← route grant", snapshot.clock(*until_ms))
                    }
                    RouteSource::Policy(source) => format!(
                        "Send {} ← {}",
                        match route.verdict {
                            Verdict::Allowed => "allowed",
                            Verdict::Blocked => "✕ restricted",
                            Verdict::NeedsPerson => "◆ needs a person",
                        },
                        snapshot.document.source_label(source)
                    ),
                },
            );
            let pair = live
                .then(|| snapshot.sending.pair(&from.identity_id, &to.identity_id))
                .flatten();
            let held = pair.is_some_and(|pair| pair.held)
                || route.is_some_and(|route| route.verdict == Verdict::NeedsPerson);
            let allowed = if held {
                let verdict_source = route.and_then(|route| match &route.source {
                    RouteSource::Policy(source) if route.verdict == Verdict::NeedsPerson => {
                        Some(source)
                    }
                    _ => None,
                });
                let source = verdict_source
                    .or_else(|| pair.and_then(|pair| pair.limit_source(&to.identity_id)))
                    .map_or_else(
                        || "—".into(),
                        |source| snapshot.document.source_label(source),
                    );
                format!("Send ◆ held · needs a person ← {source}")
            } else {
                allowed
            };
            let traffic = pair.map_or_else(
                || {
                    if live
                        && snapshot.sending.talks.is_some()
                        && !snapshot.sending.talks_truncated
                        && from.identity_id != to.identity_id
                    {
                        "This hour · Total 0 / —".into()
                    } else {
                        "This hour · Total —".into()
                    }
                },
                |pair| {
                    let limit = pair
                        .limit
                        .map_or_else(|| "unlimited".into(), |n| n.to_string());
                    let window = pair
                        .window_start_ms
                        .map_or_else(String::new, |ms| format!(" · since {}", snapshot.clock(ms)));
                    let held = if pair.held {
                        format!(" · ◆ {} held", pair.held_count)
                    } else {
                        String::new()
                    };
                    format!("This hour · Total {} / {limit}{window}{held}", pair.count)
                },
            );
            let grant = route.and_then(|route| match &route.source {
                RouteSource::Grant { until_ms } => Some(*until_ms),
                _ => None,
            });
            let change = [from.next_change_at_ms, to.next_change_at_ms, grant]
                .into_iter()
                .flatten()
                .min();
            vec![
                allowed,
                receive(to),
                traffic,
                format!("Next change {}", next(change)),
            ]
        }
    }
}

/// Route impact annotated from the exact Core preview held by the confirm dialog.
pub(in crate::board) struct Preview<'a> {
    members: Vec<&'a Member>,
    sending: std::collections::BTreeMap<&'a str, String>,
    receiving: std::collections::BTreeMap<&'a str, String>,
}

impl<'a> Preview<'a> {
    pub(in crate::board) fn new(app: &'a App, document: &'a serde_json::Value) -> Option<Self> {
        if app.shell.tab != super::super::shell::OpsTab::Activity
            || !matches!(
                document["mutation"]["kind"].as_str(),
                Some("plan.add" | "plan.set" | "plan.rm")
            )
        {
            return None;
        }
        let snapshot = app.orchestration.snapshot()?;
        let value = |phase: &str, id: &str, field: &str| {
            document[phase]["members"]
                .as_array()?
                .iter()
                .find(|entry| entry["identityId"].as_str() == Some(id))?["effective"][field]
                .get("value")
        };
        let mut sending = std::collections::BTreeMap::new();
        let mut receiving = std::collections::BTreeMap::new();
        let members = members(app, snapshot);
        for entry in document["changes"].as_array()? {
            let Some(id) = entry["identityId"]
                .as_str()
                .filter(|id| members.iter().any(|member| member.identity_id == *id))
            else {
                continue;
            };
            for (field, changes) in [("sending", &mut sending), ("receiving", &mut receiving)] {
                if !entry["fields"]
                    .as_array()
                    .is_some_and(|fields| fields.iter().any(|v| v.as_str() == Some(field)))
                {
                    continue;
                }
                if let Some((before, after)) =
                    value("before", id, field).zip(value("after", id, field))
                {
                    let before = super::model::field_value(field, before);
                    let after = super::model::field_value(field, after);
                    if before != after && before != "?" && after != "?" {
                        changes.insert(id, format!("{before} → {after}"));
                    }
                }
            }
        }
        (!sending.is_empty() || !receiving.is_empty()).then_some(Self {
            members,
            sending,
            receiving,
        })
    }

    pub(in crate::board) fn height(&self) -> usize {
        3 + 2 * self.members.len().min(4)
    }

    pub(in crate::board) fn paint(&self, frame: &mut Frame, app: &App, area: Rect) {
        let look = app.look();
        let gutter = area.width.min(25);
        let stride = 24;
        let columns = usize::from(area.width.saturating_sub(gutter) / stride);
        let mut senders = self.members.clone();
        let mut recipients = self.members.clone();
        senders.sort_by_key(|member| !self.sending.contains_key(member.identity_id.as_str()));
        recipients.sort_by_key(|member| !self.receiving.contains_key(member.identity_id.as_str()));
        let style = |changed| look.role(if changed { Role::Review } else { Role::Muted });
        let paint = |frame: &mut Frame, rect: Rect, value: &str, changed| {
            strip::paint_left(
                frame.buffer_mut(),
                rect,
                Line::styled(
                    grid::fit(
                        &crate::board::notes::sanitize(value),
                        usize::from(rect.width),
                        Align::Left,
                        Truncate::End,
                    ),
                    style(changed),
                ),
            );
        };
        let x = |i| area.x + gutter + (i as u16) * stride;
        let header = |i, y| Rect::new(x(i), area.y + y, stride, 1);
        paint(
            frame,
            row(area, 0),
            "Preview · changed headers and affected routes",
            false,
        );
        paint(
            frame,
            Rect {
                width: gutter,
                ..row(area, 1)
            },
            "Sending ↓ / Receiving →",
            false,
        );
        for (i, to) in recipients.iter().take(columns).enumerate() {
            let change = self.receiving.get(to.identity_id.as_str());
            paint(frame, header(i, 1), &to.name, change.is_some());
            if let Some(change) = change {
                paint(frame, header(i, 2), change, true);
            }
        }
        for (r, from) in senders.iter().take(4).enumerate() {
            let y = 3 + 2 * r as u16;
            let change = self.sending.get(from.identity_id.as_str());
            let left = |index| Rect {
                width: gutter,
                ..row(area, index)
            };
            paint(frame, left(y), &from.name, change.is_some());
            if let Some(change) = change {
                paint(frame, left(y + 1), change, true);
            }
            for (i, to) in recipients.iter().take(columns).enumerate() {
                let same = from.identity_id == to.identity_id;
                let touched = !same
                    && (change.is_some() || self.receiving.contains_key(to.identity_id.as_str()));
                let mark = if touched { "[ ]" } else { "·" };
                paint(frame, header(i, y), mark, touched);
            }
        }
    }
}

use crate::{
    action::OpsUiAction as Ui,
    board::app::{Choice, Effect, Menu, MenuEntry},
};
use ratatui::crossterm::event::{KeyCode, KeyEvent, KeyModifiers};

fn entry(key: String, label: String, choice: Choice) -> MenuEntry {
    MenuEntry {
        chip: None,
        separator: false,
        key,
        label,
        choice,
    }
}

impl App {
    pub(in crate::board) fn matrix_key(&mut self, key: KeyEvent) -> Option<Effect> {
        if key.code == KeyCode::Esc
            && key.modifiers == KeyModifiers::NONE
            && self.orchestration.zoom.is_some()
        {
            self.orchestration.zoom = None;
            self.invalidate_frame_geometry();
            return Some(Effect::None);
        }
        // Esc on a selected rule hands the behaviour card back to the selected agent (#7253).
        if key.code == KeyCode::Esc
            && key.modifiers == KeyModifiers::NONE
            && self.orchestration.focus() == Section::Deck
            && self.orchestration.on_page(super::DeckPage::Rules)
            && self.orchestration.selected_plan().is_some()
        {
            return Some(self.orchestration_control(Control::SelectSection(Section::Agents)));
        }
        if self.orchestration.focus() != Section::Matrix || key.modifiers != KeyModifiers::NONE {
            return None;
        }
        let control = match key.code {
            // / picks the squad, as it filters everywhere else (#7256).
            KeyCode::Char('/') => Control::MatrixScope,
            KeyCode::Esc if self.orchestration.matrix.expanded => Control::MatrixExpand,
            // Esc hands the behaviour card back to the selected agent.
            KeyCode::Esc => Control::SelectSection(Section::Agents),
            _ => return None,
        };
        Some(self.orchestration_control(control))
    }

    pub(super) fn matrix_bound(&mut self, action: Ui) -> Option<Effect> {
        let control = match action {
            Ui::Fold | Ui::Expand | Ui::Previous | Ui::Next | Ui::First | Ui::Last => {
                return Some(self.matrix_move(action));
            }
            Ui::PlanOnly | Ui::OrchestrationEdit => Control::MatrixEdit,
            _ => return None,
        };
        Some(self.orchestration_control(control))
    }

    /// z: the focused Activity area full screen, or back; the matrix keeps its own expanded
    /// view (#7256).
    pub(super) fn activity_zoom(&mut self) -> Effect {
        let focus = self.orchestration.focus();
        if focus == Section::Matrix {
            return self.matrix_expand();
        }
        let state = &mut self.orchestration;
        state.zoom = if state.zoom == Some(focus) {
            None
        } else {
            Some(focus)
        };
        self.invalidate_frame_geometry();
        Effect::None
    }

    pub(super) fn matrix_expand(&mut self) -> Effect {
        self.orchestration.matrix.expanded = !self.orchestration.matrix.expanded;
        self.orchestration.section = Section::Matrix;
        self.invalidate_frame_geometry();
        Effect::None
    }

    fn matrix_move(&mut self, action: Ui) -> Effect {
        let Some(snapshot) = self.orchestration.snapshot() else {
            return Effect::None;
        };
        let Some((from, to)) = selected(self) else {
            return Effect::None;
        };
        let visible = members(self, snapshot);
        let last = visible.len().saturating_sub(1);
        let index = |id| {
            visible
                .iter()
                .position(|m| &m.identity_id == id)
                .unwrap_or(0)
        };
        let (r, c) = (index(&from.identity_id), index(&to.identity_id));
        let header = self.orchestration.matrix.header;
        let (r, c, header) = if self.orchestration.matrix.narrow.get() {
            match action {
                Ui::Fold => (r.saturating_sub(1), c, None),
                Ui::Expand => ((r + 1).min(last), c, None),
                Ui::Previous => (r, c.saturating_sub(1), None),
                Ui::Next => (r, (c + 1).min(last), None),
                Ui::First => (r, 0, None),
                Ui::Last => (r, last, None),
                _ => return Effect::None,
            }
        } else {
            match action {
                Ui::Fold if c == 0 => (r, c, Some(Header::Sender)),
                Ui::Fold => (r, c - 1, header),
                Ui::Expand if header == Some(Header::Sender) => (r, 0, None),
                Ui::Expand => (r, (c + 1).min(last), header),
                Ui::Previous if r == 0 => (r, c, Some(Header::Recipient)),
                Ui::Previous => (r - 1, c, header),
                Ui::Next if header == Some(Header::Recipient) => (0, c, None),
                Ui::Next => ((r + 1).min(last), c, header),
                Ui::First => (0, c, header),
                Ui::Last => (last, c, header),
                _ => return Effect::None,
            }
        };
        self.matrix_select(r, c, header)
    }

    pub(super) fn matrix_select(
        &mut self,
        row: usize,
        column: usize,
        header: Option<Header>,
    ) -> Effect {
        let Some(snapshot) = self.orchestration.snapshot() else {
            return Effect::None;
        };
        let visible = members(self, snapshot);
        let Some((from, to)) = visible.get(row).zip(visible.get(column)) else {
            return Effect::None;
        };
        let (from, to) = (from.identity_id.clone(), to.identity_id.clone());
        let state = &mut self.orchestration;
        state.section = Section::Matrix;
        state.selected = Some(from);
        state.target = Some(to);
        state.matrix.header = header;
        self.invalidate_frame_geometry();
        Effect::None
    }

    pub(super) fn matrix_scopes(&mut self) -> Effect {
        let selected = scope(self).map(|(scope, _)| scope);
        let options = scopes(self);
        let index = options
            .iter()
            .position(|(scope, _)| Some(scope) == selected.as_ref())
            .unwrap_or(0);
        let entries = options
            .into_iter()
            .enumerate()
            .map(|(i, (scope, name))| {
                let key = if i < 9 {
                    (i + 1).to_string()
                } else {
                    String::new()
                };
                entry(key, name, Choice::MatrixScope(scope))
            })
            .collect();
        self.matrix_menu("Show routes for".into(), entries, index)
    }

    pub(in crate::board) fn matrix_pick(&mut self, scope: MatrixScope) -> Effect {
        if !scopes(self).iter().any(|(option, _)| *option == scope) {
            return self.say("That route view is unavailable.");
        }
        self.orchestration.matrix.scope = Some(scope);
        self.orchestration.matrix.header = None;
        self.invalidate_frame_geometry();
        Effect::None
    }

    fn matrix_menu(&mut self, title: String, entries: Vec<MenuEntry>, selected: usize) -> Effect {
        self.menu = Some(Menu {
            title,
            entries,
            selected,
            link: None,
            prefill: String::new(),
            anchor: None,
            surface: Default::default(),
        });
        self.invalidate_frame_geometry();
        Effect::None
    }

    pub(super) fn matrix_edit(&mut self) -> Effect {
        let state = &self.orchestration;
        let Some(snapshot) = state.snapshot().filter(|s| {
            s.writes && state.failure.is_none() && !state.unavailable && s.sending.routes.is_some()
        }) else {
            return self.say("Route rules are unavailable.");
        };
        let Some((from, to)) = selected(self) else {
            return Effect::None;
        };
        let plan = match state.matrix.header {
            Some(Header::Sender) => from.effective.sending.source.plan_id.as_deref(),
            Some(Header::Recipient) => to
                .effective
                .receiving
                .source
                .plan_id
                .as_deref()
                .filter(|_| !digest_off(self)),
            None => deciding_plan(snapshot, from, to, digest_off(self)),
        };
        let Some(plan) = plan.map(str::to_owned) else {
            return self.say("No editable rule decides this field.");
        };
        self.orchestration.plan_selection = Some(plan);
        self.activity_plan_open(false)
    }

    pub(super) fn matrix_allow(&mut self) -> Effect {
        let state = &self.orchestration;
        let Some(snapshot) = state.snapshot().filter(|s| {
            s.writes && state.failure.is_none() && !state.unavailable && state.follow_now
        }) else {
            return self.say("Current route rules are unavailable.");
        };
        let Some((from, to)) = selected(self).filter(|_| state.matrix.header.is_none()) else {
            return self.say("Select a restricted route.");
        };
        let Some(route) = snapshot
            .sending
            .route(&from.identity_id, &to.identity_id)
            .filter(|_| actions(self).0)
        else {
            return self.say("Select a restricted route.");
        };
        let now = crate::status::now_ms();
        let cap = now.saturating_add(86_400_000);
        let title = format!("Allow {} → {}", from.name, to.name);
        let mut entries = Vec::new();
        let mut add = |key: &str, label: String, until| {
            let task = super::write::Task {
                step: super::write::Step::Preview {
                    title: title.clone(),
                    mutation: serde_json::json!({
                        "kind":"route.allow", "fromId":from.identity_id,
                        "toId":to.identity_id, "untilMs":until,
                    }),
                },
            };
            entries.push(entry(
                key.into(),
                label,
                Choice::OrchestrationTask(Box::new(task)),
            ));
        };
        add("1", "1 hour".into(), now.saturating_add(3_600_000));
        add("4", "4 hours".into(), now.saturating_add(14_400_000));
        if let RouteSource::Policy(source) = &route.source
            && let Some(end) = source
                .slot
                .as_ref()
                .map(|slot| slot.end_ms)
                .filter(|end| *end > now)
        {
            add(
                "u",
                format!(
                    "Until {} · {}",
                    snapshot.clock(end.min(cap)),
                    snapshot.document.source_label(source)
                ),
                end.min(cap),
            );
        }
        self.matrix_menu(
            format!("{title} · expires automatically (no revoke)"),
            entries,
            0,
        )
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn focused_route_and_headers_share_the_selection_background() {
        use ratatui::{Terminal, backend::TestBackend};

        let app = super::super::tests::captures::route_case(
            "activity-matrix-restricted",
            crate::look::Look::default(),
            100,
        );
        let (from, to) = selected(&app).unwrap();
        let visible = members(&app, app.orchestration.snapshot().unwrap());
        let index = |member: &Member| {
            visible
                .iter()
                .position(|m| m.identity_id == member.identity_id)
                .unwrap()
        };
        let (sender, recipient) = (index(from), index(to));
        let mut terminal = Terminal::new(TestBackend::new(100, 36)).unwrap();
        terminal
            .draw(|frame| crate::board::view::render(frame, &app))
            .unwrap();
        let hits = app.orchestration.hits.borrow();
        let buffer = terminal.backend().buffer();
        let selection = app.look().selection();
        for header in [None, Some(Header::Sender), Some(Header::Recipient)] {
            let rect = hits
                .iter()
                .find_map(|(rect, control)| match *control {
                    Control::MatrixCell(r, c, kind)
                        if (r, c, kind) == (sender, recipient, header) =>
                    {
                        Some(rect)
                    }
                    _ => None,
                })
                .expect("the focused route and both headers are visible");
            let cell = buffer[(rect.x, rect.y)].style();
            if let Some(bg) = selection.bg {
                assert_eq!(cell.bg, Some(bg), "{header:?}");
            } else {
                assert!(cell.add_modifier.contains(Modifier::REVERSED), "{header:?}");
            }
        }
    }

    #[test]
    fn column_names_sit_over_their_route_glyphs() {
        use ratatui::{Terminal, backend::TestBackend};

        for width in [240, 100] {
            let app = super::super::tests::captures::route_case(
                "activity-matrix-held",
                crate::look::Look::default(),
                width,
            );
            let mut terminal = Terminal::new(TestBackend::new(width, 36)).unwrap();
            terminal
                .draw(|frame| crate::board::view::render(frame, &app))
                .unwrap();
            let buffer = terminal.backend().buffer();
            let hits = app.orchestration.hits.borrow();
            let mut columns = 0;
            for (rect, control) in hits.iter() {
                let Control::MatrixCell(_, _, Some(Header::Recipient)) = *control else {
                    continue;
                };
                columns += 1;
                let glyph_x = (rect.x..rect.right())
                    .find(|&x| buffer[(x, rect.y + 1)].symbol() != " ")
                    .expect("every column has a route glyph under its name");
                assert_ne!(buffer[(glyph_x, rect.y)].symbol(), " ", "{width}");
            }
            assert!(columns > 1, "{width}: no matrix columns were checked");
        }
    }

    #[test]
    fn a_held_pair_counts_the_same_total_both_ways() {
        let app = super::super::tests::captures::route_case(
            "activity-matrix-held",
            crate::look::Look::default(),
            160,
        );
        let snapshot = app.orchestration.snapshot().unwrap();
        let (from, to) = selected(&app).unwrap();
        for (sender, recipient) in [(from, to), (to, from)] {
            assert_eq!(tile(snapshot, sender, recipient, false, true).0, "◷ 20");
            assert_eq!(
                detail(snapshot, sender, recipient, false, true, None)[0],
                "Send ◆ held · needs a person ← Base"
            );
        }
    }
}
