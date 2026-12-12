//! The Activity behaviour card: how the selected agent behaves now, or what the selected rule
//! does, drawn rather than written (#7253). It is never focused and reads only the held
//! observation; Core owns every rule it explains.
use super::{
    Section,
    model::{Member, PlanRow, Receiving, Snapshot, Source, Verdict},
    route_matrix,
};
use crate::board::app::App;
use ratatui::{
    Frame,
    layout::Rect,
    style::Modifier,
    text::{Line, Span},
};
use tmt_cli_style::{Glyphs, Role, mark::Mark};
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

/// One card row: spans from the left, and the rule or setting that caused it, dim at the right.
#[derive(Default)]
struct CardRow {
    spans: Vec<(String, Role, bool)>,
    cause: Option<String>,
    /// A strip, a blank or a hint: the first to go when the card is short.
    optional: bool,
}

impl CardRow {
    fn labelled(label: &str, spans: Vec<(String, Role, bool)>) -> Self {
        let mut row = vec![(format!("{label:<10}"), Role::Muted, false)];
        row.extend(spans);
        Self {
            spans: row,
            cause: None,
            optional: false,
        }
    }

    fn plain(text: String, role: Role) -> Self {
        Self {
            spans: vec![(text, role, false)],
            cause: None,
            optional: false,
        }
    }

    fn optional(mut self) -> Self {
        self.optional = true;
        self
    }

    fn because(mut self, cause: String) -> Self {
        self.cause = Some(cause);
        self
    }
}

/// The glyphs a card draws, with the ASCII stand-ins an ASCII terminal reads.
struct Glyph {
    ascii: bool,
}

impl Glyph {
    fn pick(&self, unicode: &'static str, ascii: &'static str) -> &'static str {
        if self.ascii { ascii } else { unicode }
    }

    fn mark(&self, mark: Mark) -> &'static str {
        mark.glyph(if self.ascii {
            Glyphs::Ascii
        } else {
            Glyphs::Unicode
        })
    }
}

/// The local day around `at`, from Core's calendar zone; UTC when the zone is unknown.
fn day_start(snapshot: &Snapshot) -> Option<u64> {
    let zone =
        jiff::tz::TimeZone::get(&snapshot.document.time_zone).unwrap_or(jiff::tz::TimeZone::UTC);
    let at = jiff::Timestamp::from_millisecond(i64::try_from(snapshot.document.at_ms).ok()?)
        .ok()?
        .to_zoned(zone);
    u64::try_from(at.start_of_day().ok()?.timestamp().as_millisecond()).ok()
}

/// A 24-hour strip of the local day: two cells an hour (one when the card is narrow), lit
/// while one of `plans` applies, with `▼` at now.
fn day_strip(
    snapshot: &Snapshot,
    plans: &[&str],
    width: usize,
    glyph: &Glyph,
) -> Vec<(String, Role, bool)> {
    const HALF_HOUR: u64 = 30 * 60_000;
    let Some(start) = day_start(snapshot) else {
        return Vec::new();
    };
    let per_hour: u64 = if width >= 10 + 3 + 48 + 3 { 2 } else { 1 };
    let cell = 2 * HALF_HOUR / per_hour;
    let at = snapshot.document.at_ms;
    let mut spans = vec![("00 ".to_owned(), Role::Dim, false)];
    for index in 0..24 * per_hour {
        let from = start + index * cell;
        let middle = from + cell / 2;
        let lit = snapshot.document.timeline.iter().any(|slot| {
            slot.start_ms <= middle
                && middle < slot.end_ms
                && slot.plan_ids.iter().any(|id| plans.contains(&id.as_str()))
        });
        let (text, role) = if (from..from + cell).contains(&at) {
            (glyph.pick("▼", "v"), Role::Text)
        } else if lit {
            (glyph.pick("█", "="), Role::Accent)
        } else {
            (glyph.pick("─", "-"), Role::Dim)
        };
        match spans.last_mut() {
            Some((last, last_role, _)) if *last_role == role && last.as_str() != "00 " => {
                last.push_str(text)
            }
            _ => spans.push((text.to_owned(), role, false)),
        }
    }
    spans.push((" 24".into(), Role::Dim, false));
    spans
}

fn state_mark(state: &str) -> (Mark, Role) {
    match state {
        // ● is for working only (#7256): an awake state reads as on.
        "awake" | "focus" => (Mark::Done, Role::Working),
        "low" => (Mark::Idle, Role::Muted),
        _ => (Mark::Offline, Role::Dim),
    }
}

fn capitalised(word: &str) -> String {
    let mut chars = word.chars();
    chars
        .next()
        .map(|c| c.to_uppercase().chain(chars).collect())
        .unwrap_or_default()
}

fn agent_card(
    snapshot: &Snapshot,
    member: &Member,
    width: usize,
    glyph: &Glyph,
) -> (String, Vec<CardRow>) {
    let effective = &member.effective;
    let source = |source: &Source| format!("← {}", snapshot.document.source_label(source));
    let mut rows = Vec::new();
    let (mark, role) = state_mark(&effective.state.value);
    rows.push(
        CardRow::labelled(
            "State",
            vec![(
                format!(
                    "{} {}",
                    glyph.mark(mark),
                    capitalised(&effective.state.value)
                ),
                role,
                true,
            )],
        )
        .because(source(&effective.state.source)),
    );
    let receives = match effective.receiving.value.as_ref() {
        Some(receiving @ Receiving::Batch { .. }) => {
            let beat = format!("{}{}", glyph.pick("▮", "|"), glyph.pick("───", "---"));
            vec![
                (beat.repeat(8), Role::Waiting, false),
                (
                    format!("  every {}", receiving.label().trim_start_matches("batch ")),
                    Role::Text,
                    false,
                ),
            ]
        }
        Some(Receiving::Hold) => vec![(
            format!("{} nothing until released", glyph.mark(Mark::Failed)),
            Role::Blocked,
            false,
        )],
        other => vec![(
            receiving_words(other)
                .trim_start_matches("Receives ")
                .to_owned(),
            if other.is_some() {
                Role::Text
            } else {
                Role::Muted
            },
            false,
        )],
    };
    rows.push(CardRow::labelled("Receives", receives).because(source(&effective.receiving.source)));
    let arrow = format!("{} {} ", member.name, glyph.pick("──▶", "->"));
    let mut sends = vec![(arrow, Role::Text, false)];
    match effective.sending.value.as_str() {
        "leads" => sends.extend([
            (
                format!("{} leads only", glyph.mark(Mark::Done)),
                Role::Working,
                true,
            ),
            (
                format!("    {} members", glyph.mark(Mark::Failed)),
                Role::Blocked,
                false,
            ),
        ]),
        "paused" => sends.push((
            format!("{} no one", glyph.mark(Mark::Failed)),
            Role::Blocked,
            false,
        )),
        other => sends.push((
            format!("{} {other}", glyph.mark(Mark::Done)),
            Role::Working,
            false,
        )),
    }
    rows.push(CardRow::labelled("Sends", sends).because(source(&effective.sending.source)));
    let routine = if effective.routine.value == "run" {
        (format!("{} run", glyph.mark(Mark::Done)), Role::Working)
    } else {
        (
            format!("{} {}", glyph.mark(Mark::Offline), effective.routine.value),
            Role::Muted,
        )
    };
    rows.push(
        CardRow::labelled("Routines", vec![(routine.0, routine.1, false)])
            .because(source(&effective.routine.source)),
    );
    if !effective.talk_limit.source.defaulted {
        let limit = effective.talk_limit.value.map_or_else(
            || "no limit".into(),
            |limit| format!("{limit} talks an hour"),
        );
        rows.push(
            CardRow::labelled("Talks", vec![(limit, Role::Text, false)])
                .because(source(&effective.talk_limit.source)),
        );
    }
    // The plans active for the agent now, across the local day (#7253).
    let plans: Vec<&str> = member.active_plans.iter().map(String::as_str).collect();
    if !plans.is_empty() {
        let names: Vec<&str> = plans
            .iter()
            .map(|id| snapshot.document.plan_name(id))
            .collect();
        rows.push(
            CardRow::labelled("Active", day_strip(snapshot, &plans, width, glyph))
                .because(format!("← {}", names.join(" · ")))
                .optional(),
        );
    }
    if let Some(effect) = effect_on_others(member) {
        rows.push(CardRow::default().optional());
        let text = effect.trim_start_matches("→ ").to_owned();
        rows.push(CardRow {
            spans: vec![
                (format!("{} ", glyph.pick("→", "->")), Role::Accent, false),
                (text, Role::Text, false),
            ],
            cause: None,
            optional: false,
        });
    }
    rows.push(
        CardRow::plain(
            format!(
                "No rule selected: this is {} right now. Select a rule to see what it does.",
                member.name
            ),
            Role::Dim,
        )
        .optional(),
    );
    (format!("{} · how it behaves now", member.name), rows)
}

fn rule_card(
    app: &App,
    snapshot: &Snapshot,
    plan: &PlanRow,
    width: usize,
    glyph: &Glyph,
) -> (String, Vec<CardRow>) {
    let at = snapshot.document.at_ms;
    let active =
        snapshot.document.timeline.iter().any(|slot| {
            slot.start_ms <= at && at < slot.end_ms && slot.plan_ids.contains(&plan.id)
        });
    let (mark, now, role) = match (plan.enabled, active) {
        (false, _) => (Mark::Offline, "Off", Role::Muted),
        (true, true) => (Mark::Done, "Active now", Role::Working),
        (true, false) => (Mark::Offline, "Not active now", Role::Muted),
    };
    let mut rows = vec![CardRow {
        spans: vec![
            (format!("{} {now}", glyph.mark(mark)), role, true),
            (
                format!("   {}  ·  {}", plan.who, plan.when),
                Role::Text,
                false,
            ),
        ],
        cause: None,
        optional: false,
    }];
    rows.push(
        CardRow::labelled(
            "When",
            day_strip(snapshot, &[plan.id.as_str()], width, glyph),
        )
        .optional(),
    );
    rows.push(CardRow::labelled(
        "Sets",
        vec![(plan.sets.clone(), Role::Text, false)],
    ));
    let bar = glyph.pick("▌", "|");
    let affected: Vec<&str> = snapshot
        .document
        .members
        .iter()
        .filter(|member| member.active_plans.contains(&plan.id))
        .map(|member| member.name.as_str())
        .collect();
    let mut affects = Vec::new();
    if affected.is_empty() {
        affects.push(("not active now".to_owned(), Role::Muted, false));
    } else {
        for name in &affected {
            affects.push((format!("{bar} "), Role::Accent, false));
            affects.push((format!("{name}  "), Role::Text, false));
        }
        affects.push((
            format!("    marked {bar} in the list and the matrix"),
            Role::Dim,
            false,
        ));
    }
    rows.push(CardRow::labelled("Affects", affects));
    rows.push(CardRow::default().optional());
    let back = selected_member(app, snapshot).map_or("the agent", |m| m.name.as_str());
    let toggle = if plan.enabled { "turn off" } else { "turn on" };
    rows.push(CardRow {
        spans: vec![
            ("⏎ ".into(), Role::Text, true),
            ("edit   ".into(), Role::Muted, false),
            ("Space ".into(), Role::Text, true),
            (format!("{toggle}   "), Role::Muted, false),
            ("Esc ".into(), Role::Text, true),
            (format!("back to {back} now"), Role::Muted, false),
        ],
        cause: None,
        optional: false,
    });
    (format!("{} · what this rule does", plan.name), rows)
}

fn cell_card(app: &App, snapshot: &Snapshot, from: &Member, to: &Member) -> (String, Vec<CardRow>) {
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
        Some(Verdict::Allowed) => CardRow::plain(
            format!("Allowed to send · {count} this hour{limit}"),
            Role::Text,
        ),
        Some(Verdict::Blocked) => {
            CardRow::plain("Blocked: messages are not sent".into(), Role::Blocked)
        }
        Some(Verdict::NeedsPerson) => {
            CardRow::plain("Needs a person to allow each message".into(), Role::Waiting)
        }
        None => CardRow::plain("Route unavailable".into(), Role::Muted),
    });
    if !to.effective.receiving.source.defaulted {
        rows.push(CardRow::plain(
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
    rows.push(CardRow::plain(
        format!("w full reasoning   a allow now for 1h   Esc back to {back}"),
        Role::Muted,
    ));
    (format!("{} → {} · this cell", from.name, to.name), rows)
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
    let glyph = Glyph {
        ascii: matches!(app.glyphs, Glyphs::Ascii),
    };
    let width = usize::from(area.width.saturating_sub(2));
    let (title, mut rows) = match &subject {
        Subject::Agent(member) => agent_card(snapshot, member, width, &glyph),
        Subject::Rule(plan) => rule_card(app, snapshot, plan, width, &glyph),
        Subject::Cell(from, to) => cell_card(app, snapshot, from, to),
    };
    // A short card gives up its strips, blanks and hint first; rows that still do not fit fold
    // into one `+N more` line.
    let room = usize::from(area.height.saturating_sub(1));
    while rows.len() > room
        && let Some(at) = rows.iter().rposition(|row| row.optional)
    {
        rows.remove(at);
    }
    if rows.len() > room && room >= 2 {
        let hidden = rows.len() - (room - 1);
        rows.truncate(room - 1);
        rows.push(CardRow::plain(
            format!("+{hidden} more  w details"),
            Role::Muted,
        ));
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
    let spare = area.y.saturating_add(rows.len() as u16).saturating_add(2);
    if crate::board::pulse::dashboard(app) && spare < area.bottom() {
        route_matrix::traffic(
            frame,
            app,
            snapshot,
            Rect::new(area.x, spare, area.width, area.bottom() - spare),
        );
    }
    for (offset, row) in rows.into_iter().enumerate() {
        let line = Rect::new(
            area.x + 2,
            area.y + 1 + offset as u16,
            area.width.saturating_sub(2),
            1,
        );
        // A row wider than the card ends with … where it is cut, never a bare clip (#7256).
        let styled: Vec<Span> = row
            .spans
            .into_iter()
            .map(|(text, role, bold)| {
                let style = look.role(role);
                Span::styled(
                    crate::board::notes::sanitize(&text),
                    if bold {
                        style.add_modifier(Modifier::BOLD)
                    } else {
                        style
                    },
                )
            })
            .collect();
        let spans = ellipsized(styled, usize::from(line.width));
        let used: usize = spans.iter().map(Span::width).sum();
        strip::paint_left(frame.buffer_mut(), line, Line::from(spans));
        // The cause sits at the right edge when it fits after the row's own text.
        if let Some(cause) = row.cause {
            let cause = crate::board::notes::sanitize(&cause);
            let width = unicode_width::UnicodeWidthStr::width(cause.as_str());
            let room = usize::from(line.width.saturating_sub(1));
            if used + 3 + width <= room {
                let x = line.x + u16::try_from(room - width).unwrap_or(0);
                strip::paint_left(
                    frame.buffer_mut(),
                    Rect::new(x, line.y, line.right().saturating_sub(x), 1),
                    Line::styled(cause, look.role(Role::Dim)),
                );
            }
        }
    }
}

/// `spans` within `width` cells; a cut ends with … in the style of the span it cuts.
fn ellipsized(spans: Vec<Span<'static>>, width: usize) -> Vec<Span<'static>> {
    use unicode_width::UnicodeWidthChar;
    if spans.iter().map(Span::width).sum::<usize>() <= width {
        return spans;
    }
    let mut room = width.saturating_sub(1);
    let mut kept = Vec::new();
    for span in spans {
        if span.width() <= room {
            room -= span.width();
            kept.push(span);
            continue;
        }
        let mut cut = String::new();
        for c in span.content.chars() {
            let w = c.width().unwrap_or(0);
            if w > room {
                break;
            }
            room -= w;
            cut.push(c);
        }
        kept.push(Span::styled(cut, span.style));
        if width > 0 {
            kept.push(Span::styled("…", span.style));
        }
        break;
    }
    kept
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
