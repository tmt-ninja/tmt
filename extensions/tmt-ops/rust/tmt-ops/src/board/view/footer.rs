//! Base key hints, notices, link previews and input strip.

use crate::board::app::App;
use ratatui::{
    Frame,
    layout::Rect,
    text::{Line, Span},
};
use tmt_cli_style::Role;
use tmt_tui::components::strip;
use unicode_width::UnicodeWidthStr;

/// The word a hint shows for an action: its verb name, except where the name
/// is an internal spelling (`next-pane`) or the target matters.
pub(in crate::board) fn hint_word(app: &App, action: &crate::action::Action) -> String {
    use crate::action::Verb;
    if action.verb == Verb::Swap {
        return format!(
            "swap {}",
            action
                .args
                .first()
                .and_then(|arg| arg.literal())
                .unwrap_or("?")
        );
    }
    if app.shell.tab == crate::board::shell::OpsTab::Activity {
        match action.verb {
            Verb::Talk | Verb::Ui(crate::action::OpsUiAction::Inspect) => {
                return "chat in Agents".into();
            }
            Verb::NextPane => return "Exchanges".into(),
            Verb::Ui(crate::action::OpsUiAction::MonitorDetails) => return "details".into(),
            _ => {}
        }
    }
    if app.workspace_snapshot().is_some() && action.verb == Verb::Run {
        return format!(
            "run {}",
            action
                .args
                .first()
                .and_then(|arg| arg.literal())
                .unwrap_or("?")
        );
    }
    let lead = action.args.first().and_then(|arg| arg.literal()) == Some("lead");
    match action.verb {
        Verb::NextPane => "pane",
        Verb::PickTab => "tabs",
        Verb::TokenWindow => "window",
        Verb::AskLead => "ask lead",
        Verb::Jump if lead => "jump lead",
        Verb::Jump if app.selected_built_in() => "full screen",
        Verb::Jump => "host",
        Verb::Menu => "menu",
        Verb::Talk | Verb::Reply if app.shell.tab == crate::board::shell::OpsTab::Agents => "talk",
        Verb::Talk | Verb::Reply => "chat",
        Verb::Annotate if action.args.first().and_then(|arg| arg.literal()) == Some("member") => {
            "note member"
        }
        Verb::Annotate if app.workspace_snapshot().is_some() => "note",
        Verb::Annotate => "write",
        Verb::HomeMessage => "expand",
        Verb::ViewReply => "reader",
        Verb::Ui(crate::action::OpsUiAction::RevealHidden) => "hidden",
        Verb::Ui(crate::action::OpsUiAction::Search) if !app.search.is_empty() => "edit filter",
        Verb::Ui(action) => action.spec().label,
        verb => verb.name(),
    }
    .to_owned()
}

/// The key a hint shows for an event.
pub(in crate::board) fn key_label(event: &str) -> &str {
    match event {
        "enter" => "⏎",
        "esc" => "Esc",
        "backspace" => "⌫",
        "left" => "←",
        "right" => "→",
        "tab" => "Tab",
        "pageup" => "PgUp",
        "pagedown" => "PgDn",
        other => ctrl_label(other).unwrap_or(other),
    }
}

/// The short spelling of a control chord, the same in footers, Help and Settings (#7256).
fn ctrl_label(event: &str) -> Option<&'static str> {
    Some(match event {
        "ctrl-l" => "^L",
        "ctrl-k" => "^K",
        "ctrl-g" => "^G",
        "ctrl-r" => "^R",
        _ => return None,
    })
}

/// A list of keys as Help and Settings print it: control chords short, the rest as written.
pub(in crate::board) fn short_keys(keys: &str) -> String {
    keys.split(", ")
        .map(|key| ctrl_label(key).unwrap_or(key))
        .collect::<Vec<_>>()
        .join(", ")
}

/// Whether the selected row allows the action. Board-level actions always do;
/// a row action needs a row, and `reply` and `open` need something to act on.
pub(in crate::board) fn row_allows(app: &App, action: &crate::action::Action) -> bool {
    use crate::action::Verb;
    if app.workspace_snapshot().is_some()
        && action.verb.acts_on_member()
        && app.workspace_message_target().is_none()
    {
        return false;
    }
    if action.verb == Verb::Ui(crate::action::OpsUiAction::MemberBack) {
        return app.framed();
    }
    let lead = action.args.first().and_then(|arg| arg.literal()) == Some("lead");
    if action.verb == Verb::ViewReply {
        return app.reply_hint();
    }
    let acts_on_row = !(action.verb == Verb::Jump && lead)
        && matches!(
            action.verb,
            Verb::Jump
                | Verb::Swap
                | Verb::HomeMessage
                | Verb::Talk
                | Verb::Annotate
                | Verb::UpdateStatus
                | Verb::Reply
                | Verb::Open
                | Verb::Copy
                | Verb::Run
        );
    if !acts_on_row {
        return true;
    }
    let target = action
        .verb
        .acts_on_member()
        .then(|| app.workspace_message_target())
        .flatten()
        .map(crate::board::app::RowTarget::Workspace);
    let Some(row) = target
        .as_ref()
        .and_then(|target| app.target_row(target))
        .or_else(|| app.selected_row())
    else {
        return false;
    };
    let ops = app.parameter_observations(row);
    let parameters = crate::template::Parameters {
        row,
        ops: Some(&ops),
        board_pane: None,
    };
    match action.verb {
        Verb::Reply => true,
        Verb::UpdateStatus => target.as_ref().is_none_or(|target| {
            app.target_squad(target)
                .is_some_and(|squad| !squad.is_empty())
        }),
        Verb::Open => match action.args.first() {
            Some(template) => template.fill_parameters(parameters).is_ok(),
            None => crate::effects::default_link(row).is_some(),
        },
        Verb::Copy => action
            .args
            .first()
            .is_none_or(|t| t.fill_parameters(parameters).is_ok()),
        _ => true,
    }
}

/// The footer names what the most used keys do for the selected row, highest
/// priority first. Core hints drop from the end; the optional note is dropped first.
/// `q quit` and effective Help stay (Help alone when only it fits).
pub(super) fn hints(app: &App, width: usize) -> String {
    hint_text(&workspace_pairs(app, width))
}

type Hint = (String, String);
fn hint_text(hints: &[Hint]) -> String {
    hints
        .iter()
        .map(|(key, label)| format!("{key} {label}"))
        .collect::<Vec<_>>()
        .join("  ")
}
/// "worker is in 2 squads: infra, product" for a selected agent in more than one squad.
pub(in crate::board) fn multi_squad_note(app: &App) -> Option<String> {
    let crate::board::workspace::OpsTarget::Member { identity_id, .. } =
        app.workspace.selected.as_ref()?
    else {
        return None;
    };
    let snapshot = app.workspace_snapshot()?;
    let mut squads: Vec<&str> = snapshot
        .roster
        .squads
        .iter()
        .filter(|squad| squad.members.contains(identity_id))
        .map(|squad| squad.name.as_str())
        .collect();
    if squads.len() < 2 {
        return None;
    }
    squads.sort_unstable();
    let name = snapshot.roster.members.get(identity_id)?.name.as_str();
    Some(format!(
        "{} is in {} squads: {}",
        crate::board::notes::single_line(name),
        squads.len(),
        squads
            .iter()
            .map(|squad| crate::board::notes::single_line(squad))
            .collect::<Vec<_>>()
            .join(", ")
    ))
}

/// Text projection of the Agents key line for tests that do not paint key roles.
#[cfg(test)]
pub(in crate::board) fn agents_hints(app: &App, width: usize) -> Option<String> {
    agents_line(app, width).map(|hints| hint_text(&hints))
}
/// The Agents tab's one footer line: the keys the selected row needs, then help and quit.
fn agents_line(app: &App, width: usize) -> Option<Vec<Hint>> {
    let hints = agents_legend(app)?;
    let complete = fit_hints(hints.keys.clone(), hints.tail.clone(), usize::MAX);
    let mut fitted = fit_hints(hints.keys, hints.tail, width);
    if fitted == complete
        && app.moving.is_none()
        && matches!(
            app.workspace_input_owner(),
            crate::board::shell::OpsInputOwner::List
        )
        && app.workspace_selected_member().is_some()
        && let Some(at) = fitted
            .iter()
            .position(|(key, word)| key == "⏎" && word == "talk")
            .map(|at| at + 1)
        && let Some(key) = effective_key(
            app,
            &app.bindings(),
            crate::action::Verb::Ui(crate::action::OpsUiAction::MemberLabel),
            "l",
        )
    {
        let mut candidate = fitted.clone();
        candidate.insert(at, (key_label(&key).into(), "label".into()));
        if hint_text(&candidate).width() <= width {
            fitted = candidate;
        }
    }
    Some(fitted)
}
fn paint_hints(hints: &[Hint], look: crate::look::Look, role: Role) -> Line<'static> {
    let pairs: Vec<_> = hints
        .iter()
        .map(|(key, label)| (key.as_str(), label.as_str()))
        .collect();
    crate::board::key_hints::line(&pairs, look, look.role(role), "  ")
}
struct Hints {
    keys: Vec<Hint>,
    tail: Vec<Hint>,
}
fn fit_hints(mut hints: Vec<Hint>, tail: Vec<Hint>, width: usize) -> Vec<Hint> {
    // The note stays beside Chat when it fits, but never evicts a core hint.
    let note = hints
        .iter()
        .position(|(_, word)| word == "note")
        .map(|at| (at, hints.remove(at)));
    while hint_text(&hints.iter().chain(&tail).cloned().collect::<Vec<_>>()).width() > width {
        if hints.pop().is_none() {
            return tail
                .first()
                .filter(|hint| hint_text(std::slice::from_ref(hint)).width() <= width)
                .cloned()
                .into_iter()
                .collect();
        }
    }
    if let Some((at, note)) = note.filter(|(at, _)| *at <= hints.len()) {
        hints.insert(at, note);
        if hint_text(&hints.iter().chain(&tail).cloned().collect::<Vec<_>>()).width() > width {
            hints.remove(at);
        }
    }
    hints.extend(tail);
    hints
}

pub(in crate::board) fn effective_key(
    app: &App,
    bindings: &crate::action::Bindings,
    verb: crate::action::Verb,
    preferred: &str,
) -> Option<String> {
    configured_key(
        app,
        bindings,
        app.workspace_binding_sources(),
        verb,
        preferred,
    )
}

pub(in crate::board) fn configured_key(
    app: &App,
    bindings: &crate::action::Bindings,
    sources: Option<&std::collections::BTreeMap<String, String>>,
    verb: crate::action::Verb,
    preferred: &str,
) -> Option<String> {
    bindings
        .iter()
        .find(|(key, action)| {
            action.verb == verb
                && row_allows(app, action)
                && sources
                    .and_then(|sources| sources.get(*key))
                    .is_some_and(|source| source != "workspace default")
        })
        .map(|(key, _)| key.clone())
        .or_else(|| {
            bindings
                .get(preferred)
                .filter(|action| action.verb == verb && row_allows(app, action))
                .map(|_| preferred.to_owned())
                .or_else(|| {
                    bindings
                        .iter()
                        .find(|(_, action)| action.verb == verb && row_allows(app, action))
                        .map(|(key, _)| key.clone())
                })
        })
}

fn resize_hints(app: &App, axis: &str, width: usize) -> Vec<Hint> {
    use crate::action::{OpsUiAction as Ui, Verb};
    let bindings = app.bindings();
    let mut tail = Vec::new();
    for (action, preferred, word) in [(Ui::Help, "?", "help"), (Ui::Quit, "q", "quit")] {
        if let Some(key) = effective_key(app, &bindings, Verb::Ui(action), preferred) {
            tail.push((key_label(&key).into(), word.into()));
        } else if action == Ui::Quit {
            tail.push(("Ctrl-C".into(), "quit".into()));
        }
    }
    fit_hints(
        vec![
            (axis.into(), "drag to resize".into()),
            ("double-click".into(), "reset".into()),
        ],
        tail,
        width,
    )
}

/// One ordered list per row kind (agent, squad, Common pool, Hidden group). Every other key
/// keeps working and is listed in `?`.
fn agents_legend(app: &App) -> Option<Hints> {
    use crate::action::{OpsUiAction as Ui, Verb};
    use crate::board::workspace::OpsTarget;
    if app.shell.tab != crate::board::shell::OpsTab::Agents
        || app.framed()
        || app.focused_pane() == Some(crate::config::Pane::Replies)
        || app.usage_chart.borrow().focused()
        || app.modal_open()
        || app.input.is_some()
        || app.searching
    {
        return None;
    }
    if app.standalone.moving() {
        return Some(Hints {
            keys: vec![
                ("↑↓".into(), "choose".into()),
                ("←→".into(), "outdent/nest".into()),
                ("⏎".into(), "drop".into()),
            ],
            tail: vec![("Esc".into(), "cancel".into())],
        });
    }
    if matches!(app.workspace.selected, Some(OpsTarget::SavedTerminal(_))) {
        return Some(Hints {
            keys: [
                ("⏎", "Output"),
                ("r", "Run again"),
                ("t", "Open a shell here"),
                ("m", "Move"),
                ("x", "Remove"),
            ]
            .into_iter()
            .map(|(key, label)| (key.into(), label.into()))
            .collect(),
            tail: Vec::new(),
        });
    }
    if let Some(moving) = app.moving.as_ref().filter(|moving| moving.lifted()) {
        if moving.order().is_some() {
            return Some(Hints {
                keys: vec![
                    ("↑↓".into(), "move".into()),
                    ("→".into(), "nest".into()),
                    ("←".into(), "out".into()),
                    ("⏎".into(), "drop".into()),
                ],
                tail: vec![("Esc".into(), "cancel".into())],
            });
        }
        let target = moving.target_name(&app.workspace_rows());
        return Some(Hints {
            keys: vec![
                ("↑↓".into(), "choose squad".into()),
                ("⏎".into(), format!("move to {target}")),
            ],
            tail: vec![("Esc".into(), "cancel".into())],
        });
    }
    let bindings = app.bindings();
    let find = |verb, preferred: &str| effective_key(app, &bindings, verb, preferred);
    if matches!(app.workspace.selected, Some(OpsTarget::Terminal { .. })) {
        // A terminal row: mock 8's keys, in its order.
        let selected = app.selected_terminal().map(|(_, row)| row);
        let can_type = selected.is_some_and(|row| app.can_type_in_terminal(row));
        let can_rename = selected.is_some_and(|row| !row.ended);
        let keys = [
            (Ui::TerminalNew, "t", "New terminal"),
            (Ui::TerminalType, "enter", "Type"),
            (Ui::TerminalFullScreen, "z", "Full screen"),
            (Ui::TerminalRename, "e", "Rename"),
            (Ui::TerminalClose, "x", "Close"),
        ]
        .into_iter()
        .filter(|(action, _, _)| match action {
            Ui::TerminalType => can_type,
            Ui::TerminalRename => can_rename,
            _ => true,
        })
        .filter_map(|(action, preferred, word)| {
            Some((
                key_label(&find(Verb::Ui(action), preferred)?).to_owned(),
                word.to_owned(),
            ))
        })
        .chain(std::iter::once((
            app.member_back_label(),
            "Back to list".to_owned(),
        )))
        .collect();
        let tail = find(Verb::Ui(Ui::Help), "?")
            .map(|key| (key_label(&key).to_owned(), "Help".to_owned()))
            .into_iter()
            .collect();
        return Some(Hints { keys, tail });
    }
    let bound = |key: &str, action: Ui| {
        bindings
            .get(key)
            .is_some_and(|found| found.verb == Verb::Ui(action))
    };
    let mut keys: Vec<Hint> = Vec::new();
    if bound("up", Ui::Previous)
        && bound("down", Ui::Next)
        && bound("left", Ui::Fold)
        && bound("right", Ui::Expand)
    {
        keys.push(("↑↓←→".into(), "move".into()));
    } else {
        for (verb, preferred, word) in [
            (Ui::Previous, "up", "previous"),
            (Ui::Next, "down", "next"),
            (Ui::Fold, "left", "fold"),
            (Ui::Expand, "right", "expand"),
        ] {
            if let Some(key) = find(Verb::Ui(verb), preferred) {
                keys.push((key_label(&key).into(), word.into()));
            }
        }
    }
    if !bindings.contains_key("h") && crate::board::digest::held::selected(app) {
        keys.push(("h".into(), "held".into()));
    }
    if let Some(action) = bindings.get("enter").filter(|action| {
        row_allows(app, action)
            && !matches!(action.verb, Verb::Ui(ui) if !ui.footer_hint() || matches!(ui, Ui::Quit | Ui::Help | Ui::KeepReply))
    }) {
        keys.push(("⏎".into(), hint_word(app, action)));
    }
    let row: &[(Ui, &str, &str)] = if app.workspace_selected_member().is_some() {
        &[
            (Ui::NewMember, "n", "new"),
            (Ui::Rename, "e", "rename"),
            (Ui::OrderMember, "m", "move"),
            (Ui::RemoveMember, "x", "remove"),
            (Ui::MemberSession, "R", "resume"),
        ]
    } else {
        match app.workspace.selected {
            // A hidden squad, listed inside the unfolded Hidden group, offers Show instead.
            Some(OpsTarget::Squad(ref room))
                if app
                    .workspace_snapshot()
                    .is_some_and(|snapshot| snapshot.preferences.hidden.contains(room)) =>
            {
                &[
                    (Ui::NewMember, "n", "new"),
                    (Ui::Rename, "e", "rename"),
                    (Ui::Manage, "e", "manage"),
                    (Ui::CreateSquad, "N", "create squad"),
                    (Ui::ShowSquad, "S", ""),
                ]
            }
            Some(OpsTarget::Squad(_)) => &[
                (Ui::NewMember, "n", "new"),
                (Ui::Rename, "e", "rename"),
                (Ui::Manage, "e", "manage"),
                (Ui::DeleteSquad, "x", "delete"),
                (Ui::CreateSquad, "N", "create squad"),
                (Ui::HideSquad, "H", ""),
            ],
            Some(OpsTarget::Pool) => &[
                (Ui::NewMember, "n", "new"),
                (Ui::Manage, "e", "manage"),
                (Ui::CreateSquad, "N", "create squad"),
            ],
            _ => &[(Ui::NewMember, "n", "new")],
        }
    };
    for (action, preferred, word) in row {
        if let Some(key) = find(Verb::Ui(*action), preferred) {
            // An empty word takes the action's own state word, such as hide or show.
            let word = if word.is_empty() {
                hint_word(app, &bindings[&key])
            } else {
                (*word).to_owned()
            };
            keys.push((key_label(&key).into(), word));
        }
    }
    let search_word = if app.search.is_empty() {
        "search"
    } else {
        "edit filter"
    };
    let mut tail = Vec::new();
    for (verb, preferred, word) in [
        (Verb::Ui(Ui::Search), "/", search_word),
        (Verb::Ui(Ui::Help), "?", "help"),
        (Verb::Ui(Ui::Quit), "q", "quit"),
    ] {
        // Search, help and quit always stay; row keys yield from the right first.
        if let Some(key) = find(verb, preferred) {
            tail.push((key_label(&key).into(), word.into()));
        }
    }
    if !bindings
        .values()
        .any(|action| action.verb == Verb::Ui(Ui::Quit))
    {
        tail.push(("Ctrl-C".into(), "quit".into()));
    }
    if !app.search.is_empty() {
        tail.push(("Esc".into(), "clear filter".into()));
    }
    Some(Hints { keys, tail })
}

/// Activity footer reflects the focused section and the effective map.
fn activity_pairs(app: &App, width: usize) -> Vec<Hint> {
    use crate::action::{OpsUiAction as Ui, Verb};
    use crate::board::orchestration::{DeckPage, Section};
    let bindings = app.bindings();
    let state = &app.orchestration;
    let writable = state.snapshot().is_some_and(|snapshot| snapshot.writes);
    let mut actions = vec![(Ui::OrchestrationSection, "tab", "section")];
    let mut moves = Vec::new();
    let mut actions_owner_key = None;
    match state.focus() {
        Section::Chart => {
            let bar = match (app.digest_window(), app.digest_each.max(1)) {
                (crate::config::DigestWindow::Day, 1) => "hour",
                (crate::config::DigestWindow::Day, _) => "bar",
                (_, 1) => "day",
                _ => "bar",
            };
            moves.push(("←→".into(), bar.into()));
            if app.digest_allowance.partial() {
                moves.push(("↑↓".into(), "allowance".into()));
            }
            actions.extend([
                (Ui::UsageControls, "b", "range"),
                (Ui::SavingsUnit, "$", "TOK/$"),
            ]);
        }
        Section::Agents => {
            moves.push(("↑↓".into(), "agent".into()));
            actions.extend([
                (Ui::Search, "/", "filter"),
                (Ui::Why, "w", "why"),
                (Ui::DigestDetails, "i", "estimate basis"),
            ]);
        }
        Section::Deck if state.deck == DeckPage::Rules => {
            moves.push(("↑↓".into(), "rule".into()));
            if writable {
                actions.extend([
                    (Ui::JobNew, "n", "new rule"),
                    (Ui::FocusHour, "f", "focus agent"),
                ]);
                if state.selected_plan().is_some() {
                    actions.extend([
                        (Ui::PlanOnly, "enter", "edit"),
                        (Ui::PlanToggle, "space", "toggle"),
                    ]);
                }
            }
            actions.push((Ui::Why, "w", "why"));
        }
        Section::Matrix => {
            moves.extend([
                ("↑↓←→".into(), "cell".into()),
                ("/".into(), "squad".into()),
                ("Esc".into(), "agent".into()),
            ]);
            actions.push((Ui::Why, "w", "why"));
            let (restricted, held) = crate::board::orchestration::route_matrix::actions(app);
            if restricted {
                actions.push((Ui::AllowOnce, "a", "allow once"));
            }
            if held {
                actions.push((Ui::ReleaseHeld, "r", "release"));
            }
            if state.failure.is_some()
                || state.unavailable
                || state.snapshot().is_some_and(|s| s.sending.routes.is_none())
            {
                actions.push((Ui::ReleaseHeld, "r", "retry"));
            }
            actions.push((Ui::OwnerView, "c", "owner"));
        }
        Section::Deck if state.deck == DeckPage::Owner => {
            let owned = matches!(
                crate::board::digest_owner::document(app),
                Some(Ok(document)) if document.owner.is_some()
            );
            if owned {
                actions.push((Ui::PlanOnly, "enter", "send"));
            }
            if !crate::board::digest_owner::open_cards(app).is_empty() {
                moves.push(("↑↓".into(), "suggestion".into()));
                actions.extend([
                    (Ui::AllowOnce, "a", "apply"),
                    (Ui::DismissSuggestion, "delete", "dismiss"),
                ]);
            }
            if let Some(key) = effective_key(app, &bindings, Verb::Digest, "o") {
                actions_owner_key = Some(key_label(&key).to_owned());
            }
        }
        Section::Deck => {
            moves.push(("↑↓".into(), "job".into()));
            if let Some(job) = state.selected_job() {
                actions.push((Ui::PlanOnly, "enter", "show text"));
                if job.key.is_some() {
                    actions.extend([
                        (Ui::PlanToggle, "space", "pause/resume"),
                        (Ui::ReleaseHeld, "r", "run"),
                        (Ui::OrchestrationEdit, "e", "edit"),
                    ]);
                }
            }
            actions.push((Ui::JobNew, "n", "new job"));
        }
    }
    if state.focus() == Section::Deck {
        actions.push((Ui::DeckNext, "]", "page"));
    }
    if state.focus() == Section::Agents
        && !bindings.contains_key("h")
        && crate::board::digest::held::selected(app)
    {
        moves.push(("h".into(), "held".into()));
    }
    if state.focus() == Section::Agents
        && app.workspace_selected_member().is_some()
        && let Some(key) = effective_key(app, &bindings, Verb::Digest, "o")
    {
        moves.push((key_label(&key).to_owned(), "delivery mode".into()));
    }
    if let Some(key) = actions_owner_key {
        moves.push((key, "owner".into()));
    }
    moves.extend(
        actions
            .into_iter()
            .filter_map(|(action, preferred, label)| {
                let binding = effective_key(app, &bindings, Verb::Ui(action), preferred)?;
                let key = if binding == "space" {
                    "Space"
                } else {
                    key_label(&binding)
                };
                Some((key.to_owned(), label.to_owned()))
            }),
    );
    fit_hints(moves, vec![("?".into(), "help".into())], width)
}

/// These actions remain bound and discoverable in Help, but do not occupy the base footer.
fn help_only(verb: crate::action::Verb) -> bool {
    use crate::action::{OpsUiAction as Ui, Verb};
    matches!(
        verb,
        Verb::NextPane
            | Verb::Copy
            | Verb::Jump
            | Verb::Open
            | Verb::Ui(
                Ui::WorkspaceSnapshots | Ui::Unread | Ui::RevealHidden | Ui::Timers | Ui::AllTimers
            )
    )
}

fn workspace_pairs(app: &App, width: usize) -> Vec<Hint> {
    if app.shell.tab == crate::board::shell::OpsTab::Activity && !app.searching {
        return activity_pairs(app, width);
    }
    if app.usage_chart_available() && app.usage_chart.borrow().focused() {
        let scrollable = app.usage_chart.borrow().scrollable();
        return fit_hints(
            [
                ("←→", if scrollable { "scroll" } else { "select" }),
                ("Enter", "pin/menu"),
            ]
            .into_iter()
            .chain(scrollable.then_some(("Home/End", "ends")))
            .chain([("Tab", "fields"), ("Esc", "unpin/list"), ("?", "help")])
            .map(|(key, label)| (key.into(), label.into()))
            .collect(),
            vec![],
            width,
        );
    }
    use crate::action::{OpsUiAction, Verb};
    let bindings = app.bindings();
    let mut entries: Vec<_> = bindings
        .iter()
        .filter(|(event, action)| {
            if app.shell.tab == crate::board::shell::OpsTab::Activity {
                let useful = matches!(
                    action.verb,
                    Verb::NextPane
                        | Verb::Talk
                        | Verb::Digest
                        | Verb::Refresh
                        | Verb::Settings
                        | Verb::Theme
                        | Verb::Ui(
                            OpsUiAction::Inspect
                                | OpsUiAction::MonitorDetails
                                | OpsUiAction::UsageControls
                                | OpsUiAction::WorkspaceSnapshots
                                | OpsUiAction::Search
                                | OpsUiAction::Help
                                | OpsUiAction::Quit
                                | OpsUiAction::CycleTokRange
                        )
                );
                if !useful
                    || (action.verb == Verb::Ui(OpsUiAction::Inspect)
                        && app.workspace_message_target().is_none())
                {
                    return false;
                }
            }

            !matches!(event.as_str(), "click" | "double-click")
                && !help_only(action.verb)
                && !(matches!(
                    action.verb,
                    Verb::Ui(OpsUiAction::ScrollUp | OpsUiAction::ScrollDown)
                ) && (app.focused_pane() == Some(crate::config::Pane::Replies)
                    || app.framed()))
                && !matches!(action.verb, Verb::Ui(ui) if !ui.footer_hint() || ui == crate::action::OpsUiAction::KeepReply)
                && !matches!(
                    action.verb,
                    Verb::Ui(
                        OpsUiAction::Agents
                            | OpsUiAction::Activity
                            | OpsUiAction::First
                            | OpsUiAction::Last
                            | OpsUiAction::PageUp
                            | OpsUiAction::PageDown
                            | OpsUiAction::ScrollTop
                            | OpsUiAction::ScrollBottom
                            | OpsUiAction::ScrollPageUp
                            | OpsUiAction::ScrollPageDown
                            // The top bar's `g  Web` button carries its key.
                            | OpsUiAction::OpenWeb
                    )
                )
                && (action.verb != Verb::Ui(OpsUiAction::SavingsUnit) || app.savings_visible())
                && (action.verb != Verb::Ui(OpsUiAction::KeepMessage)
                    || app.keep_message_capable())
                && row_allows(app, action)
        })
        .collect();
    entries.sort_by_key(|(event, action)| {
        (
            if width < 80 && action.verb == Verb::Ui(OpsUiAction::RunCommand) {
                u8::MAX
            } else {
                action.order()
            },
            app.shell.tab == crate::board::shell::OpsTab::Activity && event.as_str() == "backtab",
        )
    });
    let mut seen = std::collections::BTreeSet::new();
    let mut hints: Vec<Hint> = Vec::new();
    let mut tail: Vec<Hint> = Vec::new();
    if app.focused_pane() == Some(crate::config::Pane::Replies) {
        tail.push(("Esc".into(), "back".into()));
    }
    if !app.search.is_empty() {
        tail.push(("Esc".into(), "clear filter".into()));
    }
    let mut help_hint = None;
    for (key, action) in entries {
        if !seen.insert(action.text.as_str()) {
            continue;
        }
        let word = hint_word(app, action);
        let hint = (key_label(key).to_owned(), word);
        if matches!(action.verb, Verb::Ui(OpsUiAction::Help | OpsUiAction::Quit)) {
            if action.verb == Verb::Ui(OpsUiAction::Help) {
                help_hint = Some(hint.clone());
            }
            tail.push(hint);
        } else {
            hints.push(hint);
        }
    }
    if !bindings
        .values()
        .any(|action| action.verb == Verb::Ui(OpsUiAction::Quit))
    {
        tail.push(("Ctrl-C".into(), "quit".into()));
    }
    if hint_text(&tail).width() > width {
        return help_hint
            .filter(|hint| hint_text(std::slice::from_ref(hint)).width() <= width)
            .into_iter()
            .collect();
    }
    fit_hints(hints, tail, width)
}

/// Style the fitted hint list shared by board, HOME, read and jobs footers.
/// Informational attention summaries remain muted rather than becoming keys.
pub(in crate::board) fn hint_line(text: &str, look: crate::look::Look) -> Line<'static> {
    crate::board::key_hints::legacy_line(text, look, look.role(Role::Accent), "  ")
}

pub(super) fn render(frame: &mut Frame, app: &App, footer: Rect, look: crate::look::Look) {
    if !app.modal_open()
        && app.input.is_none()
        && !app.searching
        && app.shown_notice().is_none()
        && app.error.is_none()
        && let Some(hint) = app.pane_resize.hint()
    {
        let area = Rect::new(
            footer.x + u16::from(footer.width > 0),
            footer.y,
            footer.width.saturating_sub(1),
            footer.height.min(1),
        );
        let hints = resize_hints(app, hint, usize::from(area.width));
        strip::paint_left(
            frame.buffer_mut(),
            area,
            paint_hints(&hints, look, Role::Muted),
        );
        return;
    }
    let last_row = Rect::new(
        footer.x,
        footer.bottom().saturating_sub(1),
        footer.width,
        u16::from(footer.height > 0),
    );
    // Persistent acquisition failures retain their existing priority.
    // Fit whole key hints into the remaining width before any text is painted.
    let hint_area = app
        .shown_notice()
        .filter(|_| app.error.is_none())
        .map_or(last_row, |text| {
            crate::board::notice::paint_links(frame, app, last_row, text)
        });
    // An agent in several squads says where it is, before the row's keys (#7534).
    let hint_area = match multi_squad_note(app).filter(|_| {
        app.shell.tab == crate::board::shell::OpsTab::Agents
            && app.shown_notice().is_none()
            && app.error.is_none()
            && app.input.is_none()
            && !app.searching
            && !app.modal_open()
            && app.moving.is_none()
    }) {
        Some(note) => {
            let note = format!(" {note}  ");
            let width = (note.width() as u16).min(hint_area.width);
            strip::paint_left(
                frame.buffer_mut(),
                Rect { width, ..hint_area },
                Line::styled(note, look.role(Role::Muted)),
            );
            Rect {
                x: hint_area.x + width,
                width: hint_area.width - width,
                ..hint_area
            }
        }
        None => hint_area,
    };
    if app.right_tab == crate::board::shell::RightTab::Checklist
        && app.focused() == crate::config::Pane::Replies
        && app.notes_overlay.is_some()
        && app.error.is_none()
    {
        let form = app
            .notes_overlay
            .as_ref()
            .is_some_and(|controller| controller.owns_typing(&app.notes));
        let hints: Vec<Hint> = if form {
            let mut hints = vec![("↑↓".into(), "title/link".into())];
            if app
                .notes_overlay
                .as_ref()
                .is_some_and(|controller| controller.seeded_form(&app.notes))
            {
                hints.push(("←→".into(), "kind".into()));
            }
            hints.push(("⏎".into(), "save".into()));
            hints
        } else {
            let mut hints: Vec<Hint> = vec![("↑↓".into(), "choose".into())];
            if app
                .notes_overlay
                .as_ref()
                .is_some_and(|controller| controller.selected_has_link(&app.notes))
            {
                hints.push(("⏎".into(), "open".into()));
            }
            hints.extend(
                [
                    // The overlay's own keys (#7256), as its surface lists them.
                    ("n", "add"),
                    ("e", "edit"),
                    ("x", "delete"),
                    ("Shift+↑↓", "move"),
                ]
                .into_iter()
                .map(|(key, label)| (key.into(), label.into())),
            );
            if app
                .notes_overlay
                .as_ref()
                .is_some_and(|controller| controller.selected_can_reference(app))
            {
                hints.push(("#".into(), "reference".into()));
            }
            hints
        };
        let hints = fit_hints(
            hints,
            if form {
                vec![("Esc".into(), "close keeping the draft".into())]
            } else {
                vec![("Esc".into(), "back".into())]
            },
            usize::from(hint_area.width),
        );
        strip::paint_left(
            frame.buffer_mut(),
            hint_area,
            paint_hints(&hints, look, Role::Muted),
        );
        return;
    }
    let legend = if footer.height > 0 && app.error.is_none() {
        agents_line(
            app,
            usize::from(hint_area.width.saturating_sub(u16::from(
                app.shell.tab == crate::board::shell::OpsTab::Agents,
            ))),
        )
    } else {
        None
    };
    if let Some(input) = app.input.as_ref().filter(|input| {
        !matches!(
            input.compose,
            crate::board::app::Compose::AskLead { .. }
                | crate::board::app::Compose::Status
                | crate::board::app::Compose::Workspace
        ) && app.input_band.get().is_none()
    }) {
        let footer = hint_area;
        let hint = input
            .hint
            .as_ref()
            .filter(|hint| hint.error || input.text.is_empty())
            .map(|hint| {
                (
                    hint.text.as_str(),
                    if hint.error { Role::Waiting } else { Role::Dim },
                )
            });
        let hint_width = hint.map_or(0, |(text, _)| {
            (text.width() + 2).min(usize::from(footer.width / 3)) as u16
        });
        let prompt = format!("{} › ", input.prompt);
        let width = prompt.width().min(usize::from(footer.width / 3)) as u16;
        strip::paint_left(
            frame.buffer_mut(),
            Rect { width, ..footer },
            Line::styled(prompt, look.role(Role::Accent)),
        );
        super::waiting::editor(
            frame,
            app,
            Rect {
                x: footer.x + width,
                width: footer.width.saturating_sub(width + hint_width),
                ..footer
            },
        );
        if let Some((text, role)) = hint {
            strip::paint_left(
                frame.buffer_mut(),
                Rect {
                    x: footer.right() - hint_width,
                    width: hint_width,
                    ..footer
                },
                Line::styled(format!("  {text}"), look.role(role)),
            );
        }
        return;
    }
    let mut footer_line = if let Some(input) = app.input.as_ref().filter(|input| {
        !matches!(input.compose, crate::board::app::Compose::AskLead { .. })
            && app.input_band.get().is_none()
    }) {
        let mut spans = vec![Span::raw(format!("{} › {}▏", input.prompt, input.text))];
        if let Some(hint) = input
            .hint
            .as_ref()
            .filter(|hint| hint.error || input.text.is_empty())
        {
            spans.push(Span::styled(
                format!("  {}", hint.text),
                look.role(if hint.error { Role::Waiting } else { Role::Dim }),
            ));
        }
        Line::from(spans)
    } else if app.searching {
        Line::styled("↑↓ move · ⏎ done · Esc clear", look.role(Role::Text))
    } else if let Some(error) = &app.error {
        Line::from(Span::styled(error.as_str(), look.role(Role::Blocked)))
    } else if app.modal_open() {
        Line::default()
    } else if app
        .composer_projection()
        .is_some_and(|projection| projection.focused)
    {
        // Conversation editing keys live in its stable information line.
        Line::default()
    } else if app.input.is_some() && app.input_band.get().is_some() {
        // The filled input owns Send/Cancel; capability-derived editing keys
        // remain in the footer rather than reviving the old composer frame.
        let (key, label) = app
            .newline_hint()
            .split_once(' ')
            .expect("newline key and label");
        let hints = fit_hints(
            vec![
                (key.into(), label.into()),
                ("Ctrl-P".into(), "paste".into()),
            ],
            vec![],
            usize::from(hint_area.width.saturating_sub(1)),
        );
        let mut line = paint_hints(&hints, look, Role::Text);
        line.spans.insert(0, Span::raw(" "));
        line
    } else if app
        .selected_terminal()
        .is_some_and(|(_, row)| app.terminals.typing() == Some(row.id.as_str()))
    {
        Line::styled(
            crate::board::view::fit(
                &format!(" {} back to list · drag to copy", app.member_back_label()),
                usize::from(hint_area.width),
            ),
            look.role(Role::Muted),
        )
    } else if let Some(hint) = crate::board::digest::held::hover_hint(app) {
        Line::styled(
            crate::board::view::fit(&format!(" {hint}"), usize::from(hint_area.width)),
            look.role(Role::Muted),
        )
    } else if let Some(hint) = app.member_link_hint() {
        if matches!(app.shell.tab, crate::board::shell::OpsTab::Agents) {
            crate::board::key_hints::legacy_line(hint, look, look.role(Role::Text), "  ")
        } else {
            hint_line(hint, look)
        }
    } else if let Some(hint) = (app.shell.tab == crate::board::shell::OpsTab::Agents
        && legend.is_none())
    .then(|| app.rendered_selection_hint(usize::from(hint_area.width.saturating_sub(1))))
    .flatten()
    {
        // The focused Replies pane's guidance takes the one key line; it names Esc back.
        Line::from(vec![
            Span::raw(" "),
            Span::styled(hint, look.role(Role::Muted)),
        ])
    } else {
        let text = legend.as_ref().map_or_else(
            || {
                hints(
                    app,
                    usize::from(hint_area.width.saturating_sub(u16::from(matches!(
                        app.shell.tab,
                        crate::board::shell::OpsTab::Agents | crate::board::shell::OpsTab::Activity
                    )))),
                )
            },
            |hints| hint_text(hints),
        );
        let mut line = if let Some(hints) = &legend {
            paint_hints(hints, look, Role::Text)
        } else if app.shell.tab == crate::board::shell::OpsTab::Agents {
            paint_hints(
                &workspace_pairs(app, usize::from(hint_area.width.saturating_sub(1))),
                look,
                Role::Text,
            )
        } else {
            hint_line(&text, look)
        };
        if matches!(app.shell.tab, crate::board::shell::OpsTab::Agents) {
            line.spans.insert(0, Span::raw(" "));
        }
        line
    };
    if app.settings.is_some() {
        for span in &mut footer_line.spans {
            span.style = look.role(Role::Dim);
        }
    }
    // A prompt or overlay is holding a due reload back; say so beside it.
    if app.reload_waiting() {
        footer_line.spans.push(Span::styled(
            crate::board::reload::WAITING,
            look.role(Role::Dim),
        ));
    }
    strip::paint_left(frame.buffer_mut(), hint_area, footer_line);
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn optional_note_never_drops_an_existing_hint() {
        let core: Vec<Hint> = [
            ("↑↓", "select"),
            ("⏎", "chat"),
            ("p", "pin"),
            ("v", "squads/agents"),
            ("/", "search"),
            ("f", "filter"),
            ("e", "details"),
        ]
        .into_iter()
        .map(|(key, word)| (key.into(), word.into()))
        .collect();
        let tail = vec![("?".into(), "help".into()), ("q".into(), "quit".into())];
        let mut with_note = core.clone();
        with_note.insert(2, ("a".into(), "note".into()));
        let mut shown = 0;
        let mut omitted = 0;
        for width in 0..=160 {
            let baseline = fit_hints(core.clone(), tail.clone(), width);
            let mut actual = fit_hints(with_note.clone(), tail.clone(), width);
            if let Some(at) = actual.iter().position(|hint| hint.0 == "a") {
                assert_eq!(at, 2, "the note stays after Chat");
                actual.remove(at);
                shown += 1;
            } else {
                omitted += 1;
            }
            assert_eq!(actual, baseline, "width={width}");
        }
        assert!(shown > 0 && omitted > 0);
    }

    fn selected(target: crate::board::workspace::OpsTarget) -> App {
        let mut app = crate::board::app::workspace::tests::board();
        app.shell.tab = crate::board::shell::OpsTab::Agents;
        app.workspace.selected = Some(target);
        app
    }

    #[test]
    fn each_row_kind_shows_one_line_of_its_own_keys() {
        use crate::board::app::workspace::tests::{MEMBER, ROOM};
        use crate::board::workspace::OpsTarget;
        let member = selected(OpsTarget::Member {
            room_id: Some(ROOM.into()),
            identity_id: MEMBER.into(),
        });
        assert_eq!(
            agents_hints(&member, 1000).unwrap(),
            "↑↓←→ move  ⏎ talk  l label  n new  e rename  m move  x remove  / search  ? help  q quit"
        );
        let squad = agents_hints(&selected(OpsTarget::Squad(ROOM.into())), 1000).unwrap();
        assert!(
            squad.starts_with("↑↓←→ move  ⏎ ")
                && squad.contains("  n new  e manage  x delete  N create squad  H Hide squad  ")
                && squad.ends_with("/ search  ? help  q quit"),
            "{squad}"
        );
        let mut hidden = selected(OpsTarget::Squad(ROOM.into()));
        hidden
            .view
            .as_mut()
            .unwrap()
            .home
            .as_mut()
            .unwrap()
            .workspace
            .preferences
            .hidden
            .insert(ROOM.into());
        hidden.workspace.visibility.reveal_hidden = true;
        let hidden = agents_hints(&hidden, 1000).unwrap();
        assert!(
            hidden.contains("  S Show squad  ") && !hidden.contains("Hide squad"),
            "a hidden squad inside the Hidden group offers Show: {hidden}"
        );
        let pool = agents_hints(&selected(OpsTarget::Pool), 1000).unwrap();
        assert!(
            pool.contains("  n new  e manage  N create squad  / search  ? help  q quit"),
            "{pool}"
        );
        for line in [agents_hints(&member, 1000).unwrap(), squad, pool] {
            for gone in [
                "Tab panes",
                "w snapshots",
                "u unread",
                ", settings",
                "c timers",
                "j host",
                "z host",
                "p pin",
                "@ names",
                "←→ fold",
            ] {
                assert!(!line.contains(gone), "{gone} stays in ?: {line}");
            }
        }
    }

    #[test]
    fn member_footer_omits_redundant_tabs_while_their_keys_remain_bound() {
        use crate::board::app::workspace::tests::{MEMBER, ROOM};
        let app = selected(crate::board::workspace::OpsTarget::Member {
            room_id: Some(ROOM.into()),
            identity_id: MEMBER.into(),
        });
        let line = agents_hints(&app, 100).unwrap();
        for hint in ["T talk", "M measure", "^L checklist"] {
            assert!(!line.contains(hint), "{line}");
        }
        for (key, verb) in [
            ("T", crate::action::OpsUiAction::PaneTalk),
            ("M", crate::action::OpsUiAction::PaneMeasure),
            ("ctrl-l", crate::action::OpsUiAction::MemberNotes),
        ] {
            assert_eq!(app.bindings()[key].verb, crate::action::Verb::Ui(verb));
        }
        assert!(line.contains("⏎ talk"), "{line}");

        assert!(
            agents_hints(&app, 1000)
                .unwrap()
                .contains("⏎ talk  l label")
        );
        let mut label_visible = false;
        for width in 0..=200 {
            let hints = agents_legend(&app).unwrap();
            let existing = hint_text(&fit_hints(hints.keys, hints.tail, width));
            let actual = agents_hints(&app, width).unwrap();
            assert_eq!(actual.replace("l label  ", ""), existing, "width {width}");
            if actual.contains("l label") {
                label_visible = true;
            } else {
                assert!(
                    !label_visible,
                    "label disappears at width {width}: {actual}"
                );
            }
        }
    }

    #[test]
    fn narrow_footers_drop_row_keys_from_the_right_and_keep_search_help_and_quit() {
        use crate::board::app::workspace::tests::{MEMBER, ROOM};
        let app = selected(crate::board::workspace::OpsTarget::Member {
            room_id: Some(ROOM.into()),
            identity_id: MEMBER.into(),
        });
        let whole = agents_hints(&app, 1000).unwrap();
        for width in [160, 100, 80, 40] {
            let line = agents_hints(&app, width).unwrap();
            assert!(line.width() <= width, "{width}: {line}");
            assert!(
                line.ends_with("/ search  ? help  q quit"),
                "{width}: {line}"
            );
            let kept = line.trim_end_matches("/ search  ? help  q quit");
            let kept = kept.replace("l label  ", "");
            assert!(
                whole.replace("l label  ", "").starts_with(&kept),
                "{width}: row keys retain display order: {line}"
            );
        }
        assert_eq!(agents_hints(&app, 160).unwrap(), whole);
    }

    #[test]
    fn rebound_keys_show_their_own_labels_and_split_the_move_arrows() {
        use crate::board::app::workspace::tests::{MEMBER, ROOM};
        let mut app = selected(crate::board::workspace::OpsTarget::Member {
            room_id: Some(ROOM.into()),
            identity_id: MEMBER.into(),
        });
        let keys = &mut app
            .view
            .as_mut()
            .unwrap()
            .home
            .as_mut()
            .unwrap()
            .workspace
            .keys;
        for scope in keys.values_mut() {
            scope.remove("left");
            scope.remove("R");
        }
        keys.get_mut(&crate::config::OpsKeyScope::Member)
            .unwrap()
            .insert(
                "K".into(),
                crate::action::Action::parse("member-session").unwrap(),
            );
        let line = agents_hints(&app, 1000).unwrap();
        assert!(
            line.starts_with("up previous  down next  → expand  ⏎ talk"),
            "{line}"
        );
        assert!(line.contains("  K resume  "), "{line}");
    }

    #[test]
    fn help_lists_every_bound_key_the_footer_leaves_out() {
        use crate::board::app::workspace::tests::{MEMBER, ROOM, help_lists};
        use crate::board::workspace::OpsTarget;
        for target in [
            OpsTarget::Member {
                room_id: Some(ROOM.into()),
                identity_id: MEMBER.into(),
            },
            OpsTarget::Squad(ROOM.into()),
            OpsTarget::Pool,
        ] {
            let app = selected(target.clone());
            let missing: Vec<_> = app
                .bindings()
                .keys()
                .filter(|key| !matches!(key.as_str(), "click" | "double-click"))
                .filter(|key| !help_lists(&app, key))
                .cloned()
                .collect();
            assert!(missing.is_empty(), "{target:?}: {missing:?}");
        }
    }

    #[test]
    fn base_footer_omits_help_only_actions_without_changing_bindings() {
        use crate::action::{OpsUiAction as Ui, Verb};
        use crate::board::app::workspace::tests::{MEMBER, ROOM, help_lists};
        use crate::board::workspace::OpsTarget;
        let app = selected(OpsTarget::Member {
            room_id: Some(ROOM.into()),
            identity_id: MEMBER.into(),
        });
        let hidden = [
            Verb::NextPane,
            Verb::Copy,
            Verb::Jump,
            Verb::Open,
            Verb::Ui(Ui::WorkspaceSnapshots),
            Verb::Ui(Ui::Unread),
            Verb::Ui(Ui::RevealHidden),
            Verb::Ui(Ui::Timers),
            Verb::Ui(Ui::AllTimers),
        ];
        for verb in hidden {
            assert!(help_only(verb), "{verb:?}");
        }
        assert!(!help_only(Verb::Ui(Ui::SavingsUnit)));
        assert!(!help_only(Verb::Ui(Ui::Search)));
        let pairs = workspace_pairs(&app, 1000);
        for (key, action) in app.bindings() {
            if help_only(action.verb) {
                assert!(help_lists(&app, &key), "{key} remains in Help");
                assert!(
                    !pairs.contains(&(key_label(&key).to_owned(), hint_word(&app, &action))),
                    "{key} remains in footer"
                );
            }
        }
    }

    #[test]
    fn conversation_footer_omits_scroll_but_help_keeps_bound_keys() {
        use crate::action::{OpsUiAction as Ui, Verb};
        use crate::board::app::workspace::tests::{MEMBER, ROOM, help_lists};
        use crate::board::workspace::OpsTarget;
        let mut app = selected(OpsTarget::Member {
            room_id: Some(ROOM.into()),
            identity_id: MEMBER.into(),
        });
        app.focus = 1;
        assert_eq!(app.focused_pane(), Some(crate::config::Pane::Replies));
        let pairs = workspace_pairs(&app, 1000);
        for (key, action) in app.bindings() {
            if matches!(action.verb, Verb::Ui(Ui::ScrollUp | Ui::ScrollDown)) {
                assert!(help_lists(&app, &key), "{key} remains in Help");
                assert!(!pairs.contains(&(key_label(&key).to_owned(), hint_word(&app, &action))));
            }
        }
    }
}
