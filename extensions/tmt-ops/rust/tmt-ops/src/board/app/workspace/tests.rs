mod host_action;
pub(in crate::board) mod idle_alert;
mod rekey;
mod unbound;
use super::*;
use crate::board::workspace::{
    OpsMember, OpsObservation, OpsRoster, OpsSquad,
    manage::{Kind, Stage},
};
use ratatui::{Terminal, backend::TestBackend, layout::Rect};
use serde_json::json;

pub(in crate::board) const ROOM: &str = "11111111-1111-4111-8111-111111111111";
pub(in crate::board) const CODEX_MEMBER: &str = "55555555-5555-4555-8555-555555555555";
pub(in crate::board) const MEMBER: &str = "22222222-2222-4222-8222-222222222222";

/// Static colour, clipping and time-age tests do not exercise animation.
pub(in crate::board) fn disable_motion(app: &mut App) {
    app.view
        .as_mut()
        .unwrap()
        .home
        .as_mut()
        .unwrap()
        .workspace
        .preferences
        .motion_off = true;
}

/// Literal attention evidence and the agent-list mode for member-action scenarios.
pub(in crate::board) fn observe_waiting_member(app: &mut App) {
    let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
    snapshot.roster.members.get_mut(MEMBER).unwrap().waiting = true;
    for squad in &mut snapshot.roster.squads {
        if let Some(member) = squad.member_states.get_mut(MEMBER) {
            member.waiting = true;
        }
    }
    snapshot.shell_counts = snapshot.roster.shell_counts();
    app.overview_rows.borrow_mut().clear();
}

/// Reaches the usage controls the way a user does without a key bound to them: the
/// `usage-controls` action (the actions menu entry runs the same one).
pub(in crate::board) fn open_usage_controls(app: &mut App) -> Effect {
    app.perform(&crate::action::Action::parse("usage-controls").unwrap())
}

/// The keys `?` lists, where every key the one-line footer leaves out stays discoverable.
pub(in crate::board) fn help_lists(app: &App, keys: &str) -> bool {
    crate::board::help::model(app)
        .sections
        .iter()
        .flat_map(|section| &section.entries)
        .any(|entry| entry.keys == crate::board::view::footer::short_keys(keys))
}

pub(in crate::board) fn board() -> App {
    // The original workspace cases exercise the classic layout.
    board_with_config("[board]\nlive_board = false\n")
}

fn board_with_config(text: &str) -> App {
    static NEXT: std::sync::atomic::AtomicU64 = std::sync::atomic::AtomicU64::new(0);
    let mut loaded = crate::board::app::tests::snapshot(crate::board::ALL, json!([]));
    loaded.tabs.push(crate::board::ALL.into());
    let mut workspace = OpsWorkspaceSnapshot {
        roster: OpsRoster {
            members: [(
                MEMBER.into(),
                OpsMember {
                    id: MEMBER.into(),
                    name: "worker".into(),
                    state: Some("working".into()),
                    waiting: false,
                    presence: Some(true),
                    usage: None,
                    activity: crate::board::activity::ObservedActivity {
                        phase: crate::board::activity::Phase::Working,
                        ..Default::default()
                    },
                },
            )]
            .into(),
            squads: vec![OpsSquad {
                room_id: ROOM.into(),
                name: "product".into(),
                members: vec![MEMBER.into()],
                lead: None,
                member_states: [(
                    MEMBER.into(),
                    crate::board::workspace::OpsMembershipState {
                        state: Some("working".into()),
                        waiting: false,
                        rank: None,
                        idle_over: false,
                    },
                )]
                .into(),
                observation: OpsObservation::Complete,
                idle_alert: None,
            }],
            membership_complete: true,
            observation: OpsObservation::Complete,
        },
        rows: [
            (OpsTarget::Pool, json!({"name":"Common pool","kind":"pool"})),
            (
                OpsTarget::Squad(ROOM.into()),
                json!({"name":"product","roomId":ROOM,"revision":2,"memberIds":[MEMBER]}),
            ),
            (
                OpsTarget::Member {
                    room_id: Some(ROOM.into()),
                    identity_id: MEMBER.into(),
                },
                json!({"id":MEMBER,"name":"worker","state":"working","presence":"active","pane":{"location":{"host":"tmux"}}}),
            ),
        ]
        .into(),
        ..Default::default()
    };
    let path = std::env::temp_dir().join(format!(
        "ops-workspace-test-{}-{}.toml",
        std::process::id(),
        NEXT.fetch_add(1, std::sync::atomic::Ordering::Relaxed)
    ));
    std::fs::write(&path, text).unwrap();
    let config = Config::read(path.clone()).unwrap();
    workspace.configure(&config).unwrap();
    std::fs::remove_file(path).unwrap();
    loaded.view.as_mut().unwrap().home = Some(crate::board::home::Home {
        workspace,
        summary: crate::board::home::Counts {
            members: 1,
            working: 1,
            ..Default::default()
        },
        window: crate::config::TokenWindow::MINUTE,
        windows: crate::config::TokenWindow::DEFAULTS,
        reduced_motion: false,
        squads: vec![],
        failures: vec![],
        incomplete: false,
    });
    loaded.view.as_mut().unwrap().me = Some("Owner".into());
    loaded.view.as_mut().unwrap().me_id = Some("33333333-3333-4333-8333-333333333333".into());
    let mut app = App::new(Some(crate::board::ALL.into()));
    app.apply(loaded);
    app.shell.tab = OpsTab::Agents;
    app.workspace.expanded.insert(ROOM.into());
    app.workspace.selected = Some(OpsTarget::Member {
        room_id: Some(ROOM.into()),
        identity_id: MEMBER.into(),
    });
    app.workspace_reconcile();
    app.driver = crate::config::KeyDriver::Tmux;
    app.overview_rows.borrow_mut().clear();
    app
}

/// Enter a named member action through the same menu a user can reach without a key.
fn member_menu_action(app: &mut App, ui: OpsUiAction) -> Effect {
    app.context_menu();
    let choice = app
        .menu
        .as_ref()
        .unwrap()
        .entries
        .iter()
        .find_map(|entry| {
            matches!(&entry.choice, Choice::Action(action) if action.verb == Verb::Ui(ui))
                .then(|| entry.choice.clone())
        })
        .expect("visible catalog member action");
    app.menu = None;
    app.choose(choice)
}

/// Acquire effective tables through Config, as the refresh worker does.
pub(in crate::board) fn configured_member(text: &str, row: serde_json::Value) -> App {
    let mut app = board();
    let target = app.workspace.selected.clone().unwrap();
    let workspace = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
    workspace.rows.insert(target, row);
    let path = std::env::temp_dir().join(format!(
        "ops-workspace-bind-{}.toml",
        crate::id::new_v4().unwrap()
    ));
    std::fs::write(&path, text).unwrap();
    let config = Config::read(path.clone()).unwrap();
    workspace.configure(&config).unwrap();
    let view = app.view.as_mut().unwrap();
    view.opener = config.program("opener").unwrap();
    view.clipboard = config.program("clipboard").unwrap();
    std::fs::remove_file(path).unwrap();
    app
}

#[test]
fn configured_back_dispatches_once_and_retains_observed_success_or_failure() {
    let mut app = configured_member(
        "[bind]\nbackspace = \"back\"\n",
        json!({"id":MEMBER,"name":"worker"}),
    );
    let selected = app.workspace.selected.clone();
    assert_eq!(
        key(&mut app, KeyCode::Backspace),
        Effect::Act(Request::Back)
    );
    let outcomes: [Result<String, String>; 2] = [
        Ok("Nothing to go back to.".into()),
        Err("Pane '%5' was not found.".into()),
    ];
    for outcome in outcomes {
        let text = outcome.as_ref().unwrap_or_else(|error| error).clone();
        app.finished(outcome);
        assert_eq!(app.notice.as_ref(), Some(&text));
        assert_eq!(app.workspace.selected, selected);
    }
}

#[test]
fn configured_link_copy_and_menu_keep_safe_urls_programs_and_current_scoped_keys() {
    let mut app = configured_member(
        r#"opener = ["browser", "--new-tab"]
clipboard = ["clipboard", "--input"]
[bind]
o = "open {link}"
f2 = "copy {name}"
f8 = "menu"
"#,
        json!({"id":MEMBER,"name":"worker","fields":{"link":"https://example.test/pr"}}),
    );
    let selected = app.workspace.selected.clone();
    assert_eq!(
        key(&mut app, KeyCode::Char('o')),
        Effect::Act(Request::Open {
            link: "https://example.test/pr".into(),
            opener: Some(vec!["browser".into(), "--new-tab".into()]),
        })
    );
    let copy = Effect::Act(Request::Copy {
        text: "worker".into(),
        program: Some(vec!["clipboard".into(), "--input".into()]),
        feedback: crate::board::app::CopyFeedback::Destination,
    });
    assert_eq!(key(&mut app, KeyCode::F(2)), copy);
    let target = selected.as_ref().unwrap();
    app.view
        .as_mut()
        .unwrap()
        .home
        .as_mut()
        .unwrap()
        .workspace
        .rows
        .get_mut(target)
        .unwrap()["fields"]["link"] = json!("file:///private/prompt");
    assert_eq!(key(&mut app, KeyCode::Char('o')), Effect::None);
    assert!(
        app.notice
            .as_ref()
            .unwrap()
            .contains("Only http(s) links open")
    );
    assert_eq!(app.workspace.selected, selected);
    assert_eq!(key(&mut app, KeyCode::F(8)), Effect::None);
    let menu = app.menu.as_ref().unwrap();
    assert_eq!(menu.title, "worker");
    assert!(
        menu.entries
            .iter()
            .any(|entry| entry.key == "f2" && entry.label == "copy {name}")
    );
    assert!(
        !menu
            .entries
            .iter()
            .any(|entry| ["click", "double-click", "f8"].contains(&entry.key.as_str()))
    );
    assert_eq!(key(&mut app, KeyCode::Char('j')), Effect::None);
    assert!(app.menu.is_some(), "an unbound j leaves the menu open");
    assert_eq!(key(&mut app, KeyCode::F(2)), copy);
    assert!(app.menu.is_none());
    key(&mut app, KeyCode::F(8));
    assert_eq!(key(&mut app, KeyCode::Esc), Effect::None);
    assert!(app.menu.is_none());
    assert_eq!(app.workspace.selected, selected);
}

#[test]
fn configured_refresh_normalizes_control_keys_and_section_wins_without_owning_search() {
    let mut app = configured_member(
        r#"
[bind]
ctrl-r = "copy {name}"
f5 = "refresh"
[[squad.product.section]]
title = "Tasks"
filter = "task"
[squad.product.section.bind]
ctrl-r = "refresh"
"#,
        json!({"id":MEMBER,"name":"worker","fields":{"task":"ship"}}),
    );
    let refresh = KeyEvent::new(
        KeyCode::Char('R'),
        KeyModifiers::CONTROL | KeyModifiers::SHIFT,
    );
    assert_eq!(app.key(refresh), Effect::Refresh);
    app.view
        .as_mut()
        .unwrap()
        .home
        .as_mut()
        .unwrap()
        .workspace
        .sections
        .clear();
    assert!(
        matches!(app.key(refresh), Effect::Act(Request::Copy { text, .. }) if text == "worker")
    );
    assert_eq!(key(&mut app, KeyCode::F(5)), Effect::Refresh);
    app.searching = true;
    app.search = "worker".into();
    assert_eq!(app.key(refresh), Effect::None);
    assert_eq!(app.search, "worker");
    assert!(app.input.is_none());
}

#[test]
fn configured_section_action_overrides_global_and_missing_fields_refuse_on_selected_uuid() {
    let text = r#"
[bind]
o = "open {link}"
f5 = "refresh"
[[squad.product.section]]
title = "Tasks"
filter = "task"
[squad.product.section.bind]
o = "run code {name} --task={task}"
"#;
    let mut app = configured_member(
        text,
        json!({"id":MEMBER,"name":"worker","fields":{"link":"https://example.com/pull/42","task":"ship"}}),
    );
    assert_eq!(key(&mut app, KeyCode::F(5)), Effect::Refresh);
    assert_eq!(
        key(&mut app, KeyCode::Char('o')),
        Effect::Act(Request::Run(vec![
            "code".into(),
            "worker".into(),
            "--task=ship".into()
        ]))
    );
    let mut app = configured_member(
        text,
        json!({"id":MEMBER,"name":"worker","fields":{"link":"https://example.com/pull/42"}}),
    );
    assert!(
        matches!(key(&mut app, KeyCode::Char('o')), Effect::Act(Request::Open { link, .. }) if link == "https://example.com/pull/42")
    );
    let mut app = configured_member(text, json!({"id":MEMBER,"name":"worker","fields":{}}));
    let selected = app.workspace.selected.clone();
    assert_eq!(key(&mut app, KeyCode::Char('o')), Effect::None);
    assert_eq!(
        app.notice.as_deref(),
        Some("open: link is empty for this row.")
    );
    assert_eq!(app.workspace.selected, selected);
}

#[test]
fn configured_host_actions_use_published_coordinates_and_refuse_missing_fields() {
    let text = r#"
[bind]
f8 = "run flat {name}"
[bind.tmux]
f8 = "run tmux switch-client -t {pane} {host} {session} {window}"
[bind.herdr]
f8 = "run herdr pane focus {pane} {session}"
"#;
    for (pane, expected) in [
        (
            json!({"id":"%1","location":{"host":"tmux","session":"work","window":"2"}}),
            Some(vec![
                "tmux",
                "switch-client",
                "-t",
                "%1",
                "tmux",
                "work",
                "2",
            ]),
        ),
        (json!({"id":"%2","location":{"host":"herdr"}}), None),
        (json!({"id":"%3"}), Some(vec!["flat", "worker"])),
        (
            json!({"id":"%4","location":{"host":"other"}}),
            Some(vec!["flat", "worker"]),
        ),
    ] {
        let mut app = configured_member(text, json!({"id":MEMBER,"name":"worker","pane":pane}));
        let selected = app.workspace.selected.clone();
        let effect = key(&mut app, KeyCode::F(8));
        if let Some(args) = expected {
            assert_eq!(
                effect,
                Effect::Act(Request::Run(args.into_iter().map(str::to_owned).collect()))
            );
        } else {
            assert_eq!(effect, Effect::None);
            assert_eq!(
                app.notice.as_deref(),
                Some("run: session is empty for this row.")
            );
        }
        assert_eq!(app.workspace.selected, selected);
    }
}

#[test]
fn enter_on_a_member_opens_talk_even_when_an_authored_binding_names_another_action() {
    let mut app = configured_member(
        "[bind]\nenter='menu'\n",
        json!({"id":MEMBER,"name":"worker"}),
    );
    app.right_tab = crate::board::shell::RightTab::Measure;
    assert_eq!(key(&mut app, KeyCode::Enter), Effect::None);
    assert_eq!(app.right_tab, crate::board::shell::RightTab::Talk);
    assert!(app.input.is_some());
    assert!(app.menu.is_none());
}

#[test]
fn enter_with_no_host_table_talks_the_same_for_every_host() {
    // Without any `[bind.<host>]` table, a member row on tmux, Herdr, an unknown
    // host or no observed location resolves Enter through the one global Member
    // table: it opens the composer. No host gets a menu, a silent refusal or a
    // different default because it has no table of its own.
    for pane in [
        json!({"id":"%1","location":{"host":"tmux","session":"work","window":"2"}}),
        json!({"id":"%2","location":{"host":"herdr"}}),
        json!({"id":"%3","location":{"host":"other"}}),
        json!({"id":"%4"}),
    ] {
        let mut app = configured_member("", json!({"id":MEMBER,"name":"worker","pane":pane}));
        assert_eq!(key(&mut app, KeyCode::Enter), Effect::None, "{pane}");
        assert!(app.menu.is_none(), "{pane}: Enter must not open a menu");
        assert!(app.notice.is_none(), "{pane}: {:?}", app.notice);
        assert!(app.input.is_some(), "{pane}: Enter must open the composer");
    }
    // A table for another host never changes the default of a host without one.
    let mut app = configured_member(
        "[bind.tmux]\nenter = \"run tmux-only {pane}\"\n",
        json!({"id":MEMBER,"name":"worker","pane":{"id":"%2","location":{"host":"herdr"}}}),
    );
    assert_eq!(key(&mut app, KeyCode::Enter), Effect::None);
    assert!(app.menu.is_none() && app.input.is_some());
}

#[test]
fn configured_section_keeps_unoverridden_host_actions_for_the_same_membership() {
    let mut app = configured_member(
        r#"
[bind]
f8 = "run flat {name}"
[bind.tmux]
f8 = "run host {pane}"
o = "run host-o {pane}"
[[squad.product.section]]
title = "Tasks"
filter = "task"
[squad.product.section.bind]
f8 = "run section {name}"
"#,
        json!({"id":MEMBER,"name":"worker","fields":{"task":"ship"},"pane":{"id":"%1","location":{"host":"tmux"}}}),
    );
    assert_eq!(
        key(&mut app, KeyCode::F(8)),
        Effect::Act(Request::Run(vec!["section".into(), "worker".into()]))
    );
    assert_eq!(
        key(&mut app, KeyCode::Char('o')),
        Effect::Act(Request::Run(vec!["host-o".into(), "%1".into()]))
    );
}
// Literal observed fixtures for captures and the real-render cost harness.
pub(in crate::board) fn populated_board(squads: usize, agents: usize) -> App {
    let mut app = board();
    let home = app.view.as_mut().unwrap().home.as_mut().unwrap();
    home.workspace.roster.members.clear();
    home.workspace.roster.squads.clear();
    home.workspace.rows.retain(|key, _| *key == OpsTarget::Pool);
    home.workspace.squad_looks.clear();
    for ordinal in 0..squads {
        let id = format!("55555555-5555-4555-8555-{ordinal:012}");
        let name = format!("squad-{ordinal:02}");
        home.workspace.rows.insert(
            OpsTarget::Squad(id.clone()),
            json!({"name":name,"roomId":id,"revision":1}),
        );
        home.workspace.roster.squads.push(OpsSquad {
            room_id: id,
            name,
            members: vec![],
            lead: None,
            member_states: Default::default(),
            observation: OpsObservation::Complete,
            idle_alert: None,
        });
    }
    for ordinal in 0..agents {
        let id = format!("66666666-6666-4666-8666-{ordinal:012}");
        let name = format!("agent-{ordinal:05}");
        let state = if ordinal == 0 { "blocked" } else { "working" };
        let member = OpsMember {
            id: id.clone(),
            name: name.clone(),
            state: Some(state.into()),
            waiting: false,
            presence: Some(true),
            usage: None,
            activity: crate::board::activity::ObservedActivity {
                phase: if ordinal == 0 {
                    crate::board::activity::Phase::Idle
                } else {
                    crate::board::activity::Phase::Working
                },
                ..Default::default()
            },
        };
        home.workspace.roster.members.insert(id.clone(), member);
        let room = if squads == 0 {
            None
        } else {
            let squad = &mut home.workspace.roster.squads[ordinal % squads];
            squad.members.push(id.clone());
            squad.member_states.insert(
                id.clone(),
                crate::board::workspace::OpsMembershipState {
                    state: Some(state.into()),
                    waiting: false,
                    rank: None,
                    idle_over: false,
                },
            );
            if ordinal < squads {
                squad.lead = Some(id.clone());
            }
            Some(squad.room_id.clone())
        };
        home.workspace.rows.insert(OpsTarget::Member {room_id:room,identity_id:id.clone()},json!({"id":id,"name":name,"state":state,"task":"Bounded observed task","presence":"active"}));
    }
    home.summary.members = agents;
    home.summary.blocked = usize::from(agents > 0);
    home.summary.working = agents.saturating_sub(1);
    home.workspace.shell_counts = home.workspace.roster.shell_counts();
    app.workspace.expanded = home
        .workspace
        .roster
        .squads
        .iter()
        .map(|squad| squad.room_id.clone())
        .collect();
    app.workspace.pool_expanded = true;
    app.workspace.selected = Some(OpsTarget::Pool);
    app.workspace_reconcile();
    app
}
fn key(app: &mut App, code: KeyCode) -> Effect {
    app.key(KeyEvent::new(code, KeyModifiers::NONE))
}

pub(in crate::board) fn paint(app: &App, width: u16, height: u16) -> Vec<String> {
    let mut terminal = Terminal::new(TestBackend::new(width, height)).unwrap();
    terminal
        .draw(|frame| crate::board::view::render(frame, app))
        .unwrap();
    terminal
        .backend()
        .buffer()
        .content
        .chunks(usize::from(width))
        .map(|row| row.iter().map(|cell| cell.symbol()).collect::<String>())
        .collect()
}

/// Paint the retained metadata header rather than inspecting a parallel status cache.
fn painted_conversation_header(app: &App) -> String {
    let mut terminal = Terminal::new(TestBackend::new(160, 36)).unwrap();
    terminal
        .draw(|frame| crate::board::conversation::render(frame, app, frame.area()))
        .unwrap();
    terminal
        .backend()
        .buffer()
        .content
        .chunks(160)
        .take(3)
        .map(|row| row.iter().map(|cell| cell.symbol()).collect::<String>())
        .collect::<Vec<_>>()
        .join("\n")
}

fn painted_member_row(app: &App, width: u16, height: u16) -> String {
    let mut terminal = Terminal::new(TestBackend::new(width, height)).unwrap();
    terminal
        .draw(|frame| crate::board::view::render(frame, app))
        .unwrap();
    let index = app
        .workspace_rows()
        .iter()
        .position(|row| Some(&row.target) == app.workspace.selected.as_ref())
        .unwrap();
    let hits = app.hits.borrow();
    let hit = hits
        .iter()
        .find(|hit| hit.row() == Some(index))
        .expect("selected member is painted");
    (hit.x..hit.x + hit.width)
        .map(|x| terminal.backend().buffer()[(x, hit.y)].symbol())
        .collect()
}

#[test]
fn workspace_presence_is_observed_separately_from_member_state_and_missing_data() {
    for state in [None, Some("idle"), Some("working")] {
        for presence in [None, Some(true), Some(false)] {
            let mut app = board();
            let selected = app.workspace.selected.clone().unwrap();
            let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
            let member = snapshot.roster.members.get_mut(MEMBER).unwrap();
            member.state = state.map(str::to_owned);
            member.presence = presence;
            member.activity.phase = match state {
                Some("idle") => crate::board::activity::Phase::Idle,
                Some("working") => crate::board::activity::Phase::Working,
                _ => crate::board::activity::Phase::Unknown,
            };
            snapshot.roster.squads[0]
                .member_states
                .get_mut(MEMBER)
                .unwrap()
                .state = state.map(str::to_owned);
            snapshot.rows.get_mut(&selected).unwrap()["state"] = json!(state);
            snapshot.shell_counts = snapshot.roster.shell_counts();
            let row = painted_member_row(&app, 100, 24);
            assert!(
                row.contains("worker") && row.contains(state.unwrap_or("! unknown")),
                "{row}"
            );
            let counts = &app.workspace_snapshot().unwrap().shell_counts;
            assert_eq!(counts.online, usize::from(presence == Some(true)));
            assert_eq!(counts.complete, presence.is_some());
            let header = &paint(&app, 100, 24)[0];
            assert!(
                header.contains(if presence == Some(true) {
                    "1 online"
                } else if presence == Some(false) {
                    "0 online"
                } else {
                    "? online"
                }),
                "{header}"
            );
            assert_eq!(app.workspace_selection_state(), SelectionState::Visible);
            assert_eq!(app.workspace.selected, Some(selected));
        }
    }
}

#[test]
fn compact_workspace_labels_keep_name_state_and_complete_source_units() {
    use crate::labels::{Label, Supplied};
    let mut app = board();
    disable_motion(&mut app);
    app.right_tab = crate::board::shell::RightTab::Measure;
    app.labels = Supplied::from_rows(vec![(
        "digest".into(),
        [(
            MEMBER.into(),
            vec![
                Label {
                    text: "Auto".into(),
                    role: tmt_cli_style::Role::Text,
                    action: None,
                },
                Label {
                    text: "17 held".into(),
                    role: tmt_cli_style::Role::Muted,
                    action: None,
                },
                Label {
                    text: "tail-extra-whole".into(),
                    role: tmt_cli_style::Role::Muted,
                    action: None,
                },
            ],
        )]
        .into(),
    )]);
    for width in [40, 60, 100] {
        let row = painted_member_row(&app, width, 36);
        let expected_name = if width == 40 {
            "work… z open"
        } else {
            "worker"
        };
        assert!(
            row.contains(expected_name) && row.contains("● working"),
            "{width}: {row}"
        );
        assert!(!row.contains("Auto"), "{width}: {row}");
        assert_eq!(
            row.contains("17"),
            row.contains("17 held"),
            "{width}: {row}"
        );
        assert_eq!(
            row.contains("tail"),
            row.contains("tail-extra-whole"),
            "{width}: {row}"
        );
        if width == 40 {
            assert!(!row.contains("digest"), "{row}");
        }
        if width == 100 {
            let conversation = paint(&app, width, 36).join("\n");
            assert!(
                conversation.contains("17 held") && !conversation.contains("tail-extra-wh…"),
                "{conversation}"
            );
        }
    }
}

#[test]
fn workspace_rows_wheel_preserves_uuid_and_keyboard_focus_until_explicit_navigation() {
    for focus in [0, 1] {
        let mut app = populated_board(1, 100);
        app.view
            .as_mut()
            .unwrap()
            .home
            .as_mut()
            .unwrap()
            .workspace
            .preferences
            .layout = crate::config::OpsLayout::Side;
        app.select(80);
        app.focus = focus;
        paint(&app, 160, 36);
        let selected = app.workspace.selected.clone();
        let keyboard = app.focused_pane();
        let rows = app.scrolls.offset(Pane::Rows);
        let replies = app.scrolls.offset(Pane::Replies);
        assert!(rows > 0);
        let hit = *app
            .hits
            .borrow()
            .iter()
            .find(|hit| hit.row() == Some(80))
            .unwrap();
        for _ in 0..3 {
            assert_eq!(
                app.mouse(
                    MouseEvent {
                        kind: MouseEventKind::ScrollUp,
                        column: hit.x + 1,
                        row: hit.y,
                        modifiers: KeyModifiers::NONE,
                    },
                    Instant::now()
                ),
                Effect::None
            );
        }
        paint(&app, 160, 36);
        assert!(app.scrolls.offset(Pane::Rows) < rows);
        assert_eq!(app.scrolls.offset(Pane::Replies), replies);
        assert_eq!(app.workspace.selected, selected);
        assert_eq!(app.focused_pane(), keyboard);
        if focus == 1 {
            key(&mut app, KeyCode::Tab);
        }
        assert_eq!(app.focused_pane(), Some(Pane::Rows));
        key(&mut app, KeyCode::Down);
        let next = app.workspace_rows()[81].target.clone();
        assert_eq!(app.workspace.selected, Some(next));
        paint(&app, 160, 36);
        assert!(
            app.hits.borrow().iter().any(|hit| hit.row() == Some(81)),
            "keyboard navigation reveals the explicit next UUID"
        );
    }
}

#[test]
fn configured_paging_key_runs_its_action_before_default_tree_navigation() {
    let mut app = configured_member(
        "[bind]\npagedown = \"copy {name}\"\n",
        json!({"id":MEMBER,"name":"worker"}),
    );
    paint(&app, 100, 24);
    let selected = app.workspace.selected.clone();
    let offset = app.scrolls.offset(Pane::Rows);
    assert_eq!(
        key(&mut app, KeyCode::PageDown),
        Effect::Act(Request::Copy {
            text: "worker".into(),
            program: None,
            feedback: crate::board::app::CopyFeedback::Destination,
        })
    );
    assert_eq!(app.workspace.selected, selected);
    assert_eq!(app.scrolls.offset(Pane::Rows), offset);
}

#[test]
fn frame_rows_share_one_projection_and_release_it_after_nested_paint_or_unwind() {
    let app = board();
    {
        let _frame = app.workspace_frame_rows();
        let rows = app.workspace_rows();
        assert!(Rc::ptr_eq(&rows, &app.workspace_rows()));
        {
            let _nested = app.workspace_frame_rows();
            assert!(Rc::ptr_eq(&rows, &app.workspace_rows()));
        }
        assert!(Rc::ptr_eq(&rows, &app.workspace_rows()));
        app.bindings();
        assert!(Rc::ptr_eq(&rows, &app.workspace_rows()));
    }
    assert!(app.frame_workspace_rows.borrow().is_none());
    app.bindings();
    assert!(app.frame_workspace_rows.borrow().is_none());
    let result = std::panic::catch_unwind(std::panic::AssertUnwindSafe(|| {
        let _frame = app.workspace_frame_rows();
        panic!("paint failed");
    }));
    assert!(result.is_err());
    assert!(app.frame_workspace_rows.borrow().is_none());
    let rows = app.workspace_rows();
    assert!(!Rc::ptr_eq(&rows, &app.workspace_rows()));
}

#[test]
fn frame_rows_never_retain_old_roster_filter_or_membership_authority() {
    let mut app = board();
    let selected = app.workspace.selected.clone();
    assert!(
        paint(&app, 160, 36)
            .iter()
            .any(|line| line.contains("worker"))
    );
    assert!(app.frame_workspace_rows.borrow().is_none());
    app.view
        .as_mut()
        .unwrap()
        .home
        .as_mut()
        .unwrap()
        .workspace
        .roster
        .members
        .get_mut(MEMBER)
        .unwrap()
        .name = "renamed-worker".into();
    let renamed = painted_member_row(&app, 160, 36);
    assert!(
        renamed.starts_with("   └ renamed-worker   z open  "),
        "{renamed}"
    );
    app.search = "no-match".into();
    app.workspace_reconcile();
    paint(&app, 80, 24);
    assert_eq!(app.workspace_selection_state(), SelectionState::Hidden);
    assert_eq!(key(&mut app, KeyCode::Enter), Effect::None);
    app.search.clear();
    app.workspace_reconcile();
    assert_eq!(app.workspace_selection_state(), SelectionState::Visible);
    app.workspace.expanded.clear();
    app.workspace_reconcile();
    paint(&app, 160, 36);
    assert_eq!(app.workspace_selection_state(), SelectionState::Hidden);
    app.workspace.expanded.insert(ROOM.into());
    app.view
        .as_mut()
        .unwrap()
        .home
        .as_mut()
        .unwrap()
        .workspace
        .roster
        .squads[0]
        .members
        .clear();
    app.workspace_reconcile();
    paint(&app, 160, 36);
    assert_eq!(app.workspace_selection_state(), SelectionState::Missing);
    assert_eq!(key(&mut app, KeyCode::Enter), Effect::None);
    assert!(app.input.is_none());
    assert_eq!(app.workspace.selected, selected);
    assert!(app.frame_workspace_rows.borrow().is_none());
}

#[test]
fn workspace_shell_is_available_before_data_at_every_theme_depth() {
    for base in tmt_cli_style::Base::ALL {
        for depth in [
            tmt_cli_style::Depth::TrueColor,
            tmt_cli_style::Depth::Ansi16,
            tmt_cli_style::Depth::None,
        ] {
            let mut app = App::new(Some(crate::board::ALL.into()));
            app.tabs = vec!["private-squad".into()];
            app.initial_look = Some(crate::look::Look {
                theme: tmt_cli_style::Theme::new(base),
                depth,
            });
            let lines = paint(&app, 80, 8);
            assert!(lines[0].contains("TMT   OPS / UI"), "{base:?} {depth:?}");
            // The tabs follow the top bar directly: there is no boundary band.
            for label in ["1  Agents", "2  Activity"] {
                assert!(lines[1].contains(label), "{base:?} {depth:?}: {label}");
            }
            assert!(!lines[0].contains("private-squad"));
            let hits = app.tab_hits.borrow();
            assert_eq!(hits.iter().map(|hit| hit.tab).collect::<Vec<_>>(), [0, 1]);
            assert!(hits.iter().all(|hit| hit.y == 1 && hit.x + hit.width <= 80));
        }
    }
}

#[test]
fn startup_navigation_uses_shell_tabs_without_recipient_authority() {
    let mut app = App::new(Some(crate::board::ALL.into()));
    app.tabs = vec!["private-squad".into()];
    for (digit, expected) in [('2', OpsTab::Activity), ('1', OpsTab::Agents)] {
        assert_eq!(key(&mut app, KeyCode::Char(digit)), Effect::None);
        assert_eq!(app.shell.tab, expected);
        paint(&app, 80, 8);
        let hit = app
            .tab_hits
            .borrow()
            .iter()
            .find(|hit| hit.tab == 0)
            .copied()
            .unwrap();
        assert_eq!(
            app.mouse(
                MouseEvent {
                    kind: MouseEventKind::Down(MouseButton::Left),
                    column: hit.x,
                    row: hit.y,
                    modifiers: KeyModifiers::NONE,
                },
                Instant::now()
            ),
            Effect::None
        );
        assert_eq!(app.shell.tab, OpsTab::Agents);
        assert_eq!(app.current.as_deref(), Some(crate::board::ALL));
        assert!(app.workspace.selected.is_none());
        assert!(app.input.is_none());
    }
    for code in ['t', 'j', 'x', 'm', 'n', 'o', 'c', 'D'] {
        let effect = key(&mut app, KeyCode::Char(code));
        assert!(!matches!(effect, Effect::Act(_)), "{code}");
        assert!(app.input.is_none(), "{code}");
        assert!(app.workspace_form.is_none(), "{code}");
    }
    assert_eq!(key(&mut app, KeyCode::Char('s')), Effect::None);
    assert!(app.menu.is_none(), "sort has no startup fallback menu");
}

#[test]
fn refreshed_or_resized_rows_have_no_pointer_authority_until_repaint() {
    let mut app = board();
    paint(&app, 160, 36);
    let selected = app.workspace.selected.clone();
    let hit = *app
        .hits
        .borrow()
        .iter()
        .find(|hit| hit.row() == Some(app.selected))
        .unwrap();
    let pointer = MouseEvent {
        kind: MouseEventKind::Down(MouseButton::Left),
        column: hit.x,
        row: hit.y,
        modifiers: KeyModifiers::NONE,
    };
    let mut replacement = board();
    let snapshot = &mut replacement
        .view
        .as_mut()
        .unwrap()
        .home
        .as_mut()
        .unwrap()
        .workspace;
    const OTHER: &str = "66666666-6666-4666-8666-666666666666";
    let mut member = snapshot.roster.members[MEMBER].clone();
    member.id = OTHER.into();
    member.name = "a-new-member".into();
    snapshot.roster.members.insert(OTHER.into(), member);
    snapshot.roster.squads[0].members.push(OTHER.into());
    let target = OpsTarget::Member {
        room_id: Some(ROOM.into()),
        identity_id: OTHER.into(),
    };
    snapshot.rows.insert(
        target.clone(),
        json!({"id":OTHER,"name":"a-new-member","state":"working"}),
    );
    let mut loaded = crate::board::app::tests::snapshot(crate::board::ALL, json!([]));
    loaded.tabs.push(crate::board::ALL.into());
    loaded.view = Ok(replacement.view.take().unwrap());
    app.apply(loaded);
    assert_eq!(app.workspace.selected, selected);
    assert!(app.hits.borrow().is_empty());
    assert_eq!(app.mouse(pointer, Instant::now()), Effect::None);
    assert_eq!(
        app.workspace.selected, selected,
        "old index must not select the newly inserted member"
    );
    paint(&app, 160, 36);
    let index = app
        .workspace_rows()
        .iter()
        .position(|row| row.target == target)
        .unwrap();
    let next = *app
        .hits
        .borrow()
        .iter()
        .find(|hit| hit.row() == Some(index))
        .unwrap();
    assert_eq!(
        app.mouse(
            MouseEvent {
                column: next.x,
                row: next.y,
                ..pointer
            },
            Instant::now()
        ),
        Effect::None
    );
    assert_eq!(app.workspace.selected, Some(target));
    app.invalidate_frame_geometry(); // The production Resize event uses this same owner.
    let selected = app.workspace.selected.clone();
    assert_eq!(app.mouse(pointer, Instant::now()), Effect::None);
    assert_eq!(app.workspace.selected, selected);
    assert!(!app.scrolls.visible(Pane::Rows));
}

#[test]
fn explicit_shell_click_and_destination_key_can_leave_reader() {
    let mut app = board();
    paint(&app, 160, 36);
    key(&mut app, KeyCode::Tab);
    assert_eq!(app.focused_pane(), Some(Pane::Replies));
    let selected = app.workspace.selected.clone();
    assert_eq!(key(&mut app, KeyCode::Char('1')), Effect::None);
    assert_eq!(app.shell.tab, OpsTab::Agents);
    assert_eq!(app.focused_pane(), Some(Pane::Rows));
    assert_eq!(app.workspace.selected, selected);
    key(&mut app, KeyCode::Char('1'));
    key(&mut app, KeyCode::Enter);
    paint(&app, 160, 36);
    assert_eq!(app.focused_pane(), Some(Pane::Replies));
    let hit = *app
        .tab_hits
        .borrow()
        .iter()
        .find(|hit| hit.tab == 0)
        .unwrap();
    assert_eq!(
        app.mouse(
            MouseEvent {
                kind: MouseEventKind::Down(MouseButton::Left),
                column: hit.x,
                row: hit.y,
                modifiers: KeyModifiers::NONE,
            },
            Instant::now()
        ),
        Effect::None
    );
    assert_eq!(app.shell.tab, OpsTab::Agents);
    assert_eq!(app.workspace.selected, selected);
}

#[test]
fn workspace_names_are_inert_display_text_and_tree_never_discloses_waiting_previews() {
    for name in [
        "2024".to_owned(),
        "tab\there\nnext\u{1b}[31m".into(),
        "padded ".into(),
        "界".repeat(300),
    ] {
        let mut app = board();
        let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
        snapshot.roster.squads[0].name = name.clone();
        snapshot.roster.members.get_mut(MEMBER).unwrap().name = name.clone();
        let member = OpsTarget::Member {
            room_id: Some(ROOM.into()),
            identity_id: MEMBER.into(),
        };
        let raw = snapshot.rows.get_mut(&member).unwrap();
        raw["name"] = json!(name);
        raw["waitingOnYou"] = json!([{"requestId":"question","preview":"PRIVATE_WAITING_PREVIEW"}]);
        let squad = OpsTarget::Squad(ROOM.into());
        snapshot.rows.get_mut(&squad).unwrap()["name"] = json!(name);
        app.workspace.selected = Some(squad.clone());
        for base in tmt_cli_style::Base::ALL {
            for depth in [
                tmt_cli_style::Depth::TrueColor,
                tmt_cli_style::Depth::Ansi16,
                tmt_cli_style::Depth::None,
            ] {
                app.view.as_mut().unwrap().look = crate::look::Look {
                    theme: tmt_cli_style::Theme::new(base),
                    depth,
                };
                // Keep the global theme selected; the selected squad has its own observation.
                app.shell.tab = OpsTab::Agents;
                for width in [160, 100, 80, 60] {
                    let lines = paint(&app, width, 36);
                    assert!(lines.iter().all(|line| !line.contains('\n')
                        && !line.contains('\t')
                        && !line.contains('\u{1b}')));
                    assert!(!lines.join(" ").contains("PRIVATE_WAITING_PREVIEW"));
                    assert_eq!(app.workspace.selected, Some(squad.clone()));
                    assert!(app.workspace_rows().iter().any(|row| row.target == member));
                }
            }
        }
    }
}

#[test]
fn workspace_authored_labels_use_registered_glyphs_at_each_width() {
    let app = board(); // All dynamic fixture text is ASCII.
    for width in [160, 100, 80, 60] {
        for line in paint(&app, width, 36) {
            assert_eq!(
                crate::board::glyph_guard::glyph_error(&line),
                None,
                "{width}: {line}"
            );
        }
    }
}

#[test]
fn shell_tabs_are_plain_labels_and_clipped_labels_have_no_pointer_authority() {
    let mut app = board();
    for look in [
        crate::look::Look::default(),
        crate::look::Look {
            theme: tmt_cli_style::Theme::new(tmt_cli_style::theme::Base::Terminal),
            depth: tmt_cli_style::Depth::Ansi16,
        },
        crate::look::Look {
            theme: tmt_cli_style::Theme::new(tmt_cli_style::theme::Base::Terminal),
            depth: tmt_cli_style::Depth::None,
        },
    ] {
        app.view.as_mut().unwrap().look = look;
        for state in ["waiting", "partial", "stale"] {
            let home = app.view.as_mut().unwrap().home.as_mut().unwrap();
            home.summary.waiting = 13;
            home.summary.blocked = 3;
            home.incomplete = state == "partial";
            app.error = (state == "stale").then(|| "Roster unavailable".into());
            app.attention.insert(
                "product".into(),
                crate::attention::Attention {
                    waiting: 13,
                    blocked: 3,
                },
            );
            app.tab_hits.borrow_mut().clear();
            let line = crate::board::workspace::render::tabs(&app, Rect::new(0, 0, 80, 1));
            assert_eq!(line.to_string(), "   1  Agents    2  Activity  ");
            let hits = app.tab_hits.borrow();
            assert_eq!(hits.len(), 2);
            for (hit, (x, width)) in hits.iter().zip([(1, 12), (14, 14)]) {
                assert_eq!((hit.x, hit.y, hit.width), (x, 0, width));
            }
            for gap_x in [13, 28, 46] {
                assert!(
                    !hits
                        .iter()
                        .any(|hit| gap_x >= hit.x && gap_x < hit.x + hit.width)
                );
            }
            drop(hits);
            for (label, selected) in [("Agents", true), ("Activity", false)] {
                let span = line
                    .spans
                    .iter()
                    .find(|span| span.content == label)
                    .unwrap();
                let expected = if selected {
                    app.look()
                        .role(tmt_cli_style::Role::Text)
                        .patch(app.look().selection())
                        .add_modifier(ratatui::style::Modifier::BOLD)
                } else {
                    app.look().role(tmt_cli_style::Role::Muted)
                };
                assert_eq!(
                    span.style, expected,
                    "attention cannot recolor shell labels"
                );
            }
            for (key, selected) in [(" 1 ", true), (" 2 ", false)] {
                let span = line.spans.iter().find(|span| span.content == key).unwrap();
                assert_eq!(
                    span.style,
                    tmt_cli_style::theme::screen::keycap(
                        &app.look().theme,
                        app.look().depth,
                        selected
                    )
                );
            }
        }
    }
    app.tab_hits.borrow_mut().clear();
    crate::board::workspace::render::tabs(&app, Rect::new(0, 0, 23, 1));
    let hits = app.tab_hits.borrow();
    assert_eq!(hits.len(), 1);
    assert_eq!(hits[0].tab, 0);
}

#[test]
fn startup_help_uses_workspace_bindings_and_keeps_complete_editor_guidance() {
    let app = App::new(Some(crate::board::ALL.into()));
    let help = crate::board::help::model(&app);
    let bindings = help
        .sections
        .iter()
        .find(|section| section.id == "bindings")
        .unwrap();
    for (key, action) in app.bindings() {
        let expected = action.description();
        assert!(bindings.entries.iter().any(|entry| {
            entry.keys == crate::board::view::footer::short_keys(&key)
                && entry.description == expected
        }));
    }
    assert!(
        !help
            .sections
            .iter()
            .any(|section| section.id == "board-picks")
    );
    let editor = help
        .sections
        .iter()
        .find(|section| section.id == "editor")
        .unwrap();
    let text = editor
        .entries
        .iter()
        .map(|entry| entry.description.as_str())
        .collect::<Vec<_>>()
        .join(" ");
    for required in [
        "Enter/Tab insert",
        "bracketed paste never sends",
        "session-only",
        "request and byte range",
        "the sent text is tmt/<name>",
    ] {
        assert!(text.contains(required), "{required}");
    }
}

#[test]
fn retired_shift_arrows_cannot_run_the_unmodified_fold_binding() {
    let mut app = board();
    app.workspace.selected = Some(OpsTarget::Squad(ROOM.into()));
    let expanded = app.workspace.expanded.clone();
    for code in [KeyCode::Left, KeyCode::Right] {
        assert_eq!(
            app.key(KeyEvent::new(code, KeyModifiers::SHIFT)),
            Effect::None
        );
        assert_eq!(app.workspace.expanded, expanded);
        assert!(
            app.notice
                .as_deref()
                .unwrap()
                .contains("tab reorder is retired")
        );
    }
    key(&mut app, KeyCode::Left);
    assert!(!app.workspace.expanded.contains(ROOM));
    key(&mut app, KeyCode::Right);
    assert!(app.workspace.expanded.contains(ROOM));
}

#[test]
fn reader_dispatch_help_and_footer_share_effective_keys_and_preserve_overrides() {
    let mut app = board();
    paint(&app, 160, 36);
    key(&mut app, KeyCode::Tab);
    let target = app.workspace.selected.clone();
    assert_eq!(app.bindings()["z"].text, "jump");
    assert_eq!(app.bindings()["j"].text, "scroll-down");
    assert_eq!(app.bindings()["1"].text, "agents");
    assert_eq!(
        key(&mut app, KeyCode::Char('z')),
        Effect::Act(Request::Jump(MEMBER.into()))
    );
    assert_eq!(app.workspace.selected, target);
    assert_eq!(app.focused_pane(), Some(Pane::Replies));
    crate::board::app::tests::configure_workspace(
        &mut app,
        "[bind]\nj = 'copy $name'\nk = 'jump'\n",
    );
    let help = crate::board::help::model(&app);
    let bindings = help
        .sections
        .iter()
        .find(|section| section.id == "bindings")
        .unwrap();
    assert!(bindings.entries.iter().any(|entry| entry.keys == "j"
        && entry.description == app.bindings()["j"].workspace_description()));
    assert!(bindings.entries.iter().any(|entry| entry.keys == "k"
        && entry.description == app.bindings()["k"].workspace_description()));
    // Authored keys are listed in `?` above; the one-line footer keeps the row's keys.
    let rendered = paint(&app, 160, 36);
    assert!(!rendered.last().unwrap().contains("j copy"), "{rendered:?}");
    assert!(matches!(
        key(&mut app, KeyCode::Char('j')),
        Effect::Act(Request::Copy { .. })
    ));
    assert_eq!(
        key(&mut app, KeyCode::Char('k')),
        Effect::Act(Request::Jump(MEMBER.into()))
    );
    assert_eq!(app.workspace.selected, target);
}

#[test]
fn clicking_member_header_chip_model_or_host_jumps_to_that_member() {
    let mut app = board();
    app.references = crate::board::inventory::Inventory::from_listed(&Ok(json!({
        "identities": [{"id": MEMBER, "name": "worker", "runningDriver": "codex",
                        "hue": "green", "resume": {"model": "gpt-6.2-astra"}}]
    })));
    let screen = paint(&app, 160, 36);
    let (y, line) = screen
        .iter()
        .enumerate()
        .find(|(_, line)| line.contains("tmux") && line.contains("worker  PRODUCT"))
        .expect("member metadata");
    let click = |label: &str| {
        let start = line.find(label).expect("painted member metadata");
        let x = unicode_width::UnicodeWidthStr::width(&line[..start]);
        ratatui::crossterm::event::MouseEvent {
            kind: ratatui::crossterm::event::MouseEventKind::Down(
                ratatui::crossterm::event::MouseButton::Left,
            ),
            column: x as u16,
            row: y as u16,
            modifiers: KeyModifiers::NONE,
        }
    };
    for label in ["Codex", "gpt-6.2-astra", "tmux"] {
        assert_eq!(
            app.mouse(click(label), std::time::Instant::now()),
            Effect::Act(Request::Jump(MEMBER.into()))
        );
    }
    app.workspace.selected = Some(OpsTarget::Squad(ROOM.into()));
    assert_eq!(
        app.mouse(click("Codex"), std::time::Instant::now()),
        Effect::None
    );
    assert!(app.notice.as_deref().unwrap().contains("target changed"));
}

#[test]
fn refresh_preserves_pane_focus_and_selected_factory_host_action() {
    let mut app = board();
    paint(&app, 160, 36);
    key(&mut app, KeyCode::Tab);
    assert_eq!(app.focused_pane(), Some(Pane::Replies));
    let selected = app.workspace.selected.clone();
    let mut fresh = board();
    fresh.view.as_mut().unwrap().board = crate::config::Board::simple(
        crate::config::BoardMode::Split,
        crate::config::Direction::LeftRight,
        vec![Pane::Rows],
        &[100],
    );
    let mut loaded = crate::board::app::tests::snapshot(crate::board::ALL, json!([]));
    loaded.tabs.push(crate::board::ALL.into());
    loaded.view = Ok(fresh.view.take().unwrap());
    app.apply(loaded);
    paint(&app, 160, 36);
    assert_eq!(app.focused_pane(), Some(Pane::Replies));
    assert_eq!(
        key(&mut app, KeyCode::Char('z')),
        Effect::Act(Request::Jump(MEMBER.into()))
    );
    assert_eq!(app.workspace.selected, selected);
}

#[test]
fn removal_review_is_scrollable_frozen_and_cancel_is_the_initial_action() {
    let mut app = board();
    assert_eq!(app.workspace_begin(Kind::Remove), Effect::None);
    assert_eq!(app.workspace_form.as_ref().unwrap().stage, Stage::Review);
    let screen = paint(&app, 80, 24).join("\n");
    assert!(screen.contains("Its timers may pause; refresh to check."));
    assert!(screen.contains("Its history and other squads stay."));
    assert!(screen.contains("Leave squad"));
    let mut terminal = Terminal::new(TestBackend::new(80, 24)).unwrap();
    terminal
        .draw(|frame| crate::board::view::render(frame, &app))
        .unwrap();
    let confirm = app.workspace_form.as_ref().unwrap().controls.get()[1].unwrap();
    let label: String = (confirm.x..confirm.right())
        .map(|x| terminal.backend().buffer()[(x, confirm.y)].symbol())
        .collect();
    assert_eq!(label, " Leave squad ");
    let frozen = app.workspace_form.as_ref().unwrap().operation.clone();
    app.workspace.selected = Some(OpsTarget::Pool);
    assert_eq!(app.workspace_form.as_ref().unwrap().operation, frozen);
    assert_eq!(key(&mut app, KeyCode::Enter), Effect::None);
    assert!(
        hidden(&app),
        "Enter initially cancels, never applies a row below"
    );
}
#[test]
fn confirmation_requires_current_geometry_and_does_not_replay_while_pending() {
    let mut app = board();
    app.workspace_begin(Kind::Remove);
    assert_eq!(app.workspace_confirm(), Effect::None);
    assert_eq!(app.workspace_form.as_ref().unwrap().stage, Stage::Review);
    paint(&app, 80, 24);
    key(&mut app, KeyCode::End); // reads to the end
    assert_eq!(
        key(&mut app, KeyCode::Tab),
        Effect::None,
        "Tab does nothing"
    );
    key(&mut app, KeyCode::Left); // Cancel -> apply
    let effect = key(&mut app, KeyCode::Enter);
    assert!(
        matches!(effect,Effect::Act(Request::WorkspaceOperation(crate::board::workspace::manage::Change::Membership(crate::membership::workspace::Operation::Remove {room,member}))) if room.id == ROOM && member == MEMBER)
    );
    assert_eq!(app.workspace_form.as_ref().unwrap().stage, Stage::Pending);
    assert_eq!(key(&mut app, KeyCode::Enter), Effect::None);
    assert_eq!(app.workspace_confirm(), Effect::None);
}
#[test]
fn resized_or_clipped_confirmation_has_no_stale_pointer_or_key_authority() {
    let mut app = board();
    app.workspace_begin(Kind::Remove);
    paint(&app, 80, 24);
    let apply = app.workspace_form.as_ref().unwrap().controls.get()[1].unwrap();
    app.invalidate_frame_geometry();
    let event = Event::Mouse(MouseEvent {
        kind: MouseEventKind::Down(MouseButton::Left),
        column: apply.x,
        row: apply.y,
        modifiers: KeyModifiers::NONE,
    });
    assert_eq!(app.overlay_event(&event), Some(Effect::None));
    assert_eq!(app.workspace_form.as_ref().unwrap().stage, Stage::Review);
    paint(&app, 20, 5);
    assert_eq!(app.workspace_confirm(), Effect::None);
    assert_eq!(app.workspace_form.as_ref().unwrap().stage, Stage::Review);
    key(&mut app, KeyCode::Esc);
    assert!(hidden(&app));
    assert_eq!(
        app.workspace.selected,
        Some(OpsTarget::Member {
            room_id: Some(ROOM.into()),
            identity_id: MEMBER.into()
        })
    );
}
#[test]
fn short_terminal_review_uses_the_screen_and_shows_the_whole_operation() {
    let mut app = board();
    app.workspace_begin(Kind::Remove);
    let screen = paint(&app, 60, 8).join("\n");
    assert!(screen.contains("Leave squad"), "{screen}");
    assert!(screen.contains("worker leaves product"), "{screen}");
    assert!(screen.contains("Its timers may pause"), "{screen}");
    assert_eq!(app.workspace_form.as_ref().unwrap().stage, Stage::Review);
    key(&mut app, KeyCode::Esc);
    assert!(hidden(&app));
}
#[test]
fn alt_enter_confirms_non_message_form_fields() {
    let mut app = board();
    app.workspace_begin(Kind::Create);
    for ch in "next".chars() {
        key(&mut app, KeyCode::Char(ch));
    }
    app.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::ALT));
    let draft = app.workspace_form.as_ref().unwrap();
    assert_eq!(draft.values, ["next"]);
    assert_eq!(app.input.as_ref().unwrap().text.as_str(), "");
}

#[test]
fn form_digits_and_search_own_input_before_shell_shortcuts() {
    let mut app = board();
    app.workspace_begin(Kind::Create);
    key(&mut app, KeyCode::Char('1'));
    key(&mut app, KeyCode::Char('2'));
    assert_eq!(app.input.as_ref().unwrap().text.as_str(), "12");
    assert_eq!(app.shell.tab, OpsTab::Agents);
    key(&mut app, KeyCode::Esc);
    key(&mut app, KeyCode::Char('/'));
    key(&mut app, KeyCode::Char('3'));
    assert_eq!(app.shell.tab, OpsTab::Agents);
}
#[test]
fn hidden_or_removed_selection_cannot_redirect_an_action_to_an_adjacent_member() {
    let mut app = board();
    app.search = "no-match".into();
    app.workspace_reconcile();
    let target = app.workspace.selected.clone();
    assert_eq!(app.workspace_selection_state(), SelectionState::Hidden);
    assert_eq!(app.workspace_begin(Kind::Remove), Effect::None);
    assert!(app.workspace_form.is_none());
    for code in ['t', 'j', 'o', 'x', 'm', 'D'] {
        assert_eq!(
            key(&mut app, KeyCode::Char(code)),
            Effect::None,
            "hidden: {code}"
        );
        assert!(app.input.is_none() && app.menu.is_none() && app.workspace_form.is_none());
        assert_eq!(app.workspace.selected, target);
    }
    app.search.clear();
    app.view
        .as_mut()
        .unwrap()
        .home
        .as_mut()
        .unwrap()
        .workspace
        .roster
        .squads[0]
        .members
        .clear();
    app.workspace_reconcile();
    assert_eq!(app.workspace_selection_state(), SelectionState::Missing);
    assert_eq!(app.workspace.selected, target);
    assert!(app.selected_row().is_none());
    for code in ['t', 'j', 'o', 'x', 'm', 'D'] {
        assert_eq!(
            key(&mut app, KeyCode::Char(code)),
            Effect::None,
            "missing: {code}"
        );
        assert!(app.input.is_none() && app.menu.is_none() && app.workspace_form.is_none());
        assert_eq!(app.workspace.selected, target);
    }
}
#[test]
fn partial_item_result_survives_as_readable_evidence_with_no_automatic_retry() {
    let mut app = board();
    app.workspace_begin(Kind::Remove);
    app.finished_workspace(Ok(crate::membership::Outcome {complete: false,document: json!({"results":[{"name":"one","added":true},{"name":"two","error":{"code":"OFFLINE","message":"not confirmed"}}],"repair":"tmt ops squad rename product next --repair"})}));
    let Stage::Result(text) = &app.workspace_form.as_ref().unwrap().stage else {
        panic!("result expected")
    };
    assert!(text.contains("Applied: one"));
    assert!(text.contains("Unknown or not applied: two"));
    assert!(text.contains("rename product next --repair"));
    // Reading never retries; Close (Enter) drops the result for good.
    assert_eq!(key(&mut app, KeyCode::Down), Effect::None);
    assert!(matches!(
        app.workspace_form.as_ref().unwrap().stage,
        Stage::Result(_)
    ));
    assert_eq!(key(&mut app, KeyCode::Enter), Effect::None);
    assert!(app.workspace_form.is_none());
}
#[test]
fn squad_actions_keep_metadata_inert_and_refuse_unobserved_targets() {
    let mut app = board();
    app.workspace.selected = Some(OpsTarget::Squad(ROOM.into()));
    app.workspace_reconcile();
    paint(&app, 160, 36);
    assert!(
        app.workspace_action_hits
            .borrow()
            .iter()
            .all(|(_, _, choice)| !matches!(choice, Choice::WorkspaceBegin(_))),
        "actions moved out of panel chrome"
    );
    assert_eq!(key(&mut app, KeyCode::Char('e')), Effect::None);
    let choice = app
        .menu
        .as_ref()
        .unwrap()
        .entries
        .iter()
        .find(|entry| matches!(entry.choice, Choice::WorkspaceBegin(Kind::Add)))
        .unwrap()
        .choice
        .clone();
    key(&mut app, KeyCode::Esc);
    app.workspace.selected = Some(OpsTarget::Pool);
    app.choose(choice.clone());
    assert!(
        app.workspace_form.is_none(),
        "no stale squad context can become a pool membership write"
    );
    app.workspace.selected = Some(OpsTarget::Squad(ROOM.into()));
    app.workspace_reconcile();
    paint(&app, 160, 36);
    app.choose(choice);
    assert_eq!(app.workspace_form.as_ref().unwrap().kind, Kind::Add);
}

#[test]
fn no_squads_is_a_known_empty_workspace_with_an_explicit_creation_action() {
    let mut app = board();
    let home = app.view.as_mut().unwrap().home.as_mut().unwrap();
    home.workspace.roster.members.clear();
    home.workspace.roster.squads.clear();
    home.workspace
        .rows
        .retain(|target, _| *target == OpsTarget::Pool);
    app.workspace.selected = Some(OpsTarget::Pool);
    app.shell.tab = OpsTab::Agents;

    app.workspace_reconcile();
    assert_eq!(
        app.workspace_rows().len(),
        1,
        "only the Common pool row is left in the tree"
    );

    assert_eq!(key(&mut app, KeyCode::Char('N')), Effect::None);
    assert_eq!(app.workspace_form.as_ref().unwrap().kind, Kind::Create);
}
#[test]
fn selected_member_host_uses_the_frozen_uuid_and_overview_has_membership_actions() {
    let mut app = board();
    crate::board::app::workspace::tests::observe_waiting_member(&mut app);
    app.shell.tab = OpsTab::Agents;

    assert_eq!(
        key(&mut app, KeyCode::Char('z')),
        Effect::Act(Request::Jump(MEMBER.into()))
    );
    assert_eq!(key(&mut app, KeyCode::Char('m')), Effect::None);
    assert!(app.moving.is_some(), "tree membership can be moved");
}
#[test]
fn supplied_label_role_and_choice_hit_survive_the_workspace_tree_and_digest_tab() {
    // This assertion exercises real selection-background contrast, not the
    // invoking terminal's fallback palette (whose Text foreground is unset).
    for base in [tmt_cli_style::Base::Tmt, tmt_cli_style::Base::TmtLight] {
        supplied_label_choice_hit_at_look(crate::look::Look {
            theme: tmt_cli_style::Theme::new(base),
            depth: tmt_cli_style::Depth::TrueColor,
        });
    }
}

fn supplied_label_fixture(look: crate::look::Look) -> App {
    use crate::labels::{Label, Supplied};
    use tmt_cli_style::Role;
    let mut app = board();
    app.right_tab = crate::board::shell::RightTab::Measure;
    let view = app.view.as_mut().unwrap();
    view.look = look;
    view.home.as_mut().unwrap().workspace.squad_looks.clear();
    let target = app.workspace.selected.clone().unwrap();
    app.view
        .as_mut()
        .unwrap()
        .home
        .as_mut()
        .unwrap()
        .workspace
        .rows
        .get_mut(&target)
        .unwrap()["digest"] =
        json!({"active":true,"digestUntilMs":crate::status::now_ms() + 60_000,"heldCount":99});
    let choose = crate::labels::Choose::parse("digest", &json!({"kind":"choose","argv":["digest","mode","{value}","--identity",MEMBER],"current":"auto","options":[{"value":"auto","label":"Auto"}]})).unwrap();
    app.labels = Supplied::from_rows(vec![(
        "digest".into(),
        [(
            MEMBER.into(),
            vec![
                Label {
                    text: "Auto".into(),
                    role: Role::Text,
                    action: Some(choose),
                },
                Label {
                    text: "1 held".into(),
                    role: Role::Muted,
                    action: None,
                },
            ],
        )]
        .into(),
    )]);
    app
}

fn supplied_label_choice_hit_at_look(look: crate::look::Look) {
    use tmt_cli_style::Role;
    let mut app = supplied_label_fixture(look);
    for tab in [OpsTab::Agents] {
        app.shell.tab = tab;
        for width in [100, 160] {
            let screen = paint(&app, width, 36).join("\n");
            let mode = "Auto ▾";
            assert!(screen.contains(mode), "{tab:?}: {screen}");
            assert!(screen.contains("1 held"));
            assert!(
                !screen.contains("99 held"),
                "supplied labels replace the policy chip: {screen}"
            );
            let mut terminal = Terminal::new(TestBackend::new(width, 36)).unwrap();
            terminal
                .draw(|frame| crate::board::view::render(frame, &app))
                .unwrap();
            let buffer = terminal.backend().buffer();
            let chips = app.chip_hits.borrow().clone();
            let mut held = Vec::new();
            // Locate supplier labels beside their admitted Auto choice, not an
            // unrelated "1 held" in the Digest summary or conversation history.
            for (area, _) in &chips {
                for x in area.right()..width.saturating_sub(5).min(area.right() + 12) {
                    let label_y = area.y + u16::from(tab == OpsTab::Agents);
                    let label_x = if tab == OpsTab::Agents {
                        area.x + (x - area.right())
                    } else {
                        x
                    };
                    let start = usize::from(label_y) * usize::from(width) + usize::from(label_x);
                    let cells = &buffer.content[start..start + 6];
                    if cells.iter().map(|cell| cell.symbol()).collect::<String>() == "1 held" {
                        held.push(cells);
                        break;
                    }
                }
            }
            assert!(!held.is_empty(), "the supplied label remains visible");
            // At 160 columns the Agents tree clips this suffix, but its
            // conversation header still shows the supplier's muted-role label.
            // Selected rows use the contrast policy; other surfaces keep the role.
            if tab == OpsTab::Activity {
                assert!(
                    held.iter()
                        .any(|cells| Some(cells[0].bg) == look.selection().bg)
                );
            }
            for cells in held {
                let selected = Some(cells[0].bg) == look.selection().bg;
                let role = if selected { Role::Text } else { Role::Muted };
                let expected = look.role(role).fg.unwrap();
                for cell in cells {
                    assert_eq!(
                        cell.fg, expected,
                        "supplied label role and selection contrast: {tab:?}/{width}/{selected}"
                    );
                }
            }
            assert!(!chips.is_empty());
            for (area, _) in chips {
                // Both the tree chip and the shared conversation chip resolve the
                // same exact membership. The whole label, including its last cell,
                // is actionable; neighbouring text never becomes a dropdown.
                for column in [area.x, area.right() - 1] {
                    // Selection invalidates the previous frame's authorities.
                    // Repaint before the next independent edge activation.
                    terminal
                        .draw(|frame| {
                            crate::board::view::prepare(&mut app, frame.area());
                            crate::board::view::render(frame, &app);
                        })
                        .unwrap();
                    let Effect::Act(Request::DigestOpen(ask)) = app.mouse(
                        MouseEvent {
                            kind: MouseEventKind::Down(MouseButton::Left),
                            column,
                            row: area.y,
                            modifiers: KeyModifiers::NONE,
                        },
                        Instant::now(),
                    ) else {
                        panic!("visible chip must open its own member");
                    };
                    assert_eq!(ask.squad, "product");
                    assert_eq!(ask.member, "worker");
                    assert_eq!(
                        app.workspace.selected,
                        Some(OpsTarget::Member {
                            room_id: Some(ROOM.into()),
                            identity_id: MEMBER.into(),
                        })
                    );
                }
                if area.x > 0 {
                    assert!(!matches!(
                        app.mouse(
                            MouseEvent {
                                kind: MouseEventKind::Down(MouseButton::Left),
                                column: area.x - 1,
                                row: area.y,
                                modifiers: KeyModifiers::NONE
                            },
                            Instant::now(),
                        ),
                        Effect::Act(Request::DigestOpen(_))
                    ));
                }
            }
        }
    }
}

#[test]
fn in_place_reload_keeps_shell_expansion_and_exact_selection_without_new_recipient_authority() {
    let mut app = board();
    app.shell.tab = OpsTab::Activity;
    app.workspace.pool_expanded = true;
    let resume = app.resume().unwrap();
    let mut replacement = board();
    replacement.shell.tab = OpsTab::Agents;

    replacement.workspace.expanded.clear();
    replacement.workspace.pool_expanded = false;
    replacement.workspace.selected = Some(OpsTarget::Pool);
    replacement.carry(resume);
    replacement.restore_pending();
    assert_eq!(replacement.shell.tab, OpsTab::Activity);
    assert!(replacement.workspace.expanded.contains(ROOM));
    assert!(replacement.workspace.pool_expanded);
    assert_eq!(replacement.workspace.selected, app.workspace.selected);
    let retained = replacement.resume().unwrap();
    let home = replacement.view.as_mut().unwrap().home.as_mut().unwrap();
    home.workspace.roster.squads[0].members.clear();
    replacement.carry(retained);
    replacement.restore_pending();
    assert_eq!(
        replacement.workspace_selection_state(),
        SelectionState::Missing
    );
    assert_eq!(replacement.workspace.selected, app.workspace.selected);
    assert!(replacement.selected_row().is_none());
}
#[test]
fn repeated_create_member_fields_keep_reference_completion_eligibility() {
    let mut app = board();
    app.workspace_begin(Kind::Create);
    app.workspace_submit_field("next".into());
    app.workspace_submit_field("".into());
    app.workspace_submit_field("worker".into());
    assert!(app.workspace_reference_field());
    app.workspace_submit_field("".into());
    let draft = app.workspace_form.as_ref().unwrap();
    assert_eq!(draft.stage, Stage::Review);
    assert!(
        matches!(&draft.operation,Some(crate::board::workspace::manage::Change::Membership(crate::membership::workspace::Operation::Create {members,..})) if members == &[MEMBER.to_owned()])
    );
}

#[test]
fn squad_theme_scope_is_observed_in_agents_and_digest_while_overview_keeps_the_shared_theme() {
    let mut app = board();
    let look = crate::look::Look {
        theme: tmt_cli_style::Theme::new(tmt_cli_style::theme::Base::parse("tmt-light").unwrap()),
        depth: tmt_cli_style::Depth::TrueColor,
    };
    app.view
        .as_mut()
        .unwrap()
        .home
        .as_mut()
        .unwrap()
        .workspace
        .squad_looks
        .insert(ROOM.into(), look);
    for tab in [OpsTab::Agents, OpsTab::Activity] {
        app.shell.tab = tab;
        assert_eq!(app.look().theme.base.name(), "tmt-light");
        assert_eq!(app.workspace_squad().unwrap().name, "product");
    }
    app.shell.tab = OpsTab::Agents;

    assert_eq!(app.look().theme.base.name(), "tmt-light");
    assert_eq!(app.workspace_squad().unwrap().name, "product");
}

#[test]
fn pool_annotation_refuses_before_opening_the_shared_composer() {
    let mut app = board();
    let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
    snapshot.roster.squads[0].members.clear();
    let target = OpsTarget::Member {
        room_id: None,
        identity_id: MEMBER.into(),
    };
    snapshot.rows.insert(
        target.clone(),
        json!({"id":MEMBER,"name":"worker","pending":"decision"}),
    );
    app.workspace.pool_expanded = true;
    app.workspace.selected = Some(target.clone());
    app.workspace_reconcile();
    let send = app.send_target(RowTarget::Workspace(target), true).unwrap();
    assert_eq!(
        app.compose_row(send, crate::action::Verb::Annotate, String::new()),
        Effect::None
    );
    assert!(app.input.is_none());
    assert!(
        app.notice
            .as_deref()
            .unwrap()
            .contains("Notes require a squad context")
    );
}

#[test]
fn workspace_annotations_recheck_sender_membership_and_lead_identity() {
    const LEAD: &str = "88888888-8888-4888-8888-888888888881";
    const REPLACEMENT: &str = "88888888-8888-4888-8888-888888888882";
    let opening = || {
        let mut app = board();
        let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
        let mut lead = snapshot.roster.members[MEMBER].clone();
        lead.id = LEAD.into();
        lead.name = "lead".into();
        snapshot.roster.members.insert(LEAD.into(), lead);
        snapshot.roster.squads[0].lead = Some(LEAD.into());
        snapshot.roster.squads[0].members.push(LEAD.into());
        snapshot.rows.insert(
            OpsTarget::Member {
                room_id: Some(ROOM.into()),
                identity_id: LEAD.into(),
            },
            json!({"id":LEAD,"name":"lead"}),
        );
        snapshot
            .rows
            .get_mut(app.workspace.selected.as_ref().unwrap())
            .unwrap()["pending"] =
            json!("Keep the acquired pending note until an explicit status change");
        app.workspace_reconcile();
        app.perform(&Action::parse("annotate").unwrap());
        assert_eq!(
            app.input.as_ref().unwrap().compose,
            Compose::Annotate {
                to: "lead".into(),
                row: "worker".into()
            }
        );
        app.paste("  observed\nmessage  ");
        app
    };
    let mut app = opening();
    assert_eq!(
        key(&mut app, KeyCode::Enter),
        Effect::Act(Request::Annotate {
            me: "Owner".into(),
            squad: "product".into(),
            to: "lead".into(),
            row: "worker".into(),
            text: "[product · worker]   observed\nmessage  ".into()
        })
    );
    app.finished(Ok("Annotated".into()));
    assert_eq!(
        app.selected_row().unwrap()["pending"],
        "Keep the acquired pending note until an explicit status change"
    );
    for change in [
        "sender",
        "sender UUID",
        "membership",
        "identity removed",
        "lead name",
        "lead UUID",
        "loading",
    ] {
        let mut app = opening();
        match change {
            "sender" => app.view.as_mut().unwrap().me = Some("Other".into()),
            "sender UUID" => app.view.as_mut().unwrap().me_id = Some(REPLACEMENT.into()),
            "loading" => app.current = Some("unloaded".into()),
            _ => {
                let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
                match change {
                    "membership" => snapshot.roster.squads[0].members.retain(|id| id != MEMBER),
                    "identity removed" => {
                        snapshot.roster.members.remove(MEMBER);
                    }
                    "lead name" => {
                        snapshot.roster.members.get_mut(LEAD).unwrap().name = "new-lead".into()
                    }
                    _ => {
                        let mut lead = snapshot.roster.members.remove(LEAD).unwrap();
                        lead.id = REPLACEMENT.into();
                        snapshot.roster.members.insert(REPLACEMENT.into(), lead);
                        snapshot.roster.squads[0].lead = Some(REPLACEMENT.into());
                        snapshot.roster.squads[0].members.retain(|id| id != LEAD);
                        snapshot.roster.squads[0].members.push(REPLACEMENT.into());
                    }
                }
            }
        }
        assert_eq!(key(&mut app, KeyCode::Enter), Effect::None, "{change}");
        assert!(
            app.notice.as_deref().unwrap().contains("nothing sent"),
            "{change}"
        );
    }
}

#[test]
fn the_pm_row_composer_never_copies_the_squad_lead() {
    const LEAD: &str = "dddddddd-dddd-4ddd-8ddd-dddddddddddd";
    let mut app = board();
    let selected = app.workspace.selected.clone().unwrap();
    let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
    snapshot.roster.members.get_mut(MEMBER).unwrap().name = "tmt-core-pm".into();
    snapshot.rows.get_mut(&selected).unwrap()["name"] = json!("tmt-core-pm");
    let mut lead = snapshot.roster.members[MEMBER].clone();
    lead.id = LEAD.into();
    lead.name = "tmt-lead".into();
    snapshot.roster.members.insert(LEAD.into(), lead);
    snapshot.roster.squads[0].lead = Some(LEAD.into());
    snapshot.roster.squads[0].members.push(LEAD.into());
    app.workspace_reconcile();
    app.focus_composer();
    assert!(
        matches!(&app.input.as_ref().unwrap().compose, Compose::Talk { to } if to == "tmt-core-pm")
    );
    app.paste("PM only");
    key(&mut app, KeyCode::Tab);
    assert!(
        matches!(&app.input.as_ref().unwrap().compose, Compose::Talk { to } if to == "tmt-core-pm")
    );
    assert_eq!(
        key(&mut app, KeyCode::Enter),
        Effect::Act(Request::Chat {
            sender: app.view.as_ref().unwrap().me_id.clone().unwrap(),
            recipient: MEMBER.into(),
            name: "tmt-core-pm".into(),
            text: "PM only".into(),
            fallback: "[product · tmt-core-pm] PM only".into(),
            keep_reply: false,
        })
    );
}

#[test]
fn a_newer_request_arriving_mid_draft_does_not_gain_local_settlement_authority() {
    let mut app = board();
    let selected = app.workspace.selected.clone().unwrap();
    app.focus_composer();
    app.paste("Answer the current request");
    app.view
        .as_mut()
        .unwrap()
        .home
        .as_mut()
        .unwrap()
        .workspace
        .rows
        .get_mut(&selected)
        .unwrap()["waitingOnYou"] = json!([
        {"requestId":"old", "preparedAtMs":20},
        {"requestId":"newest", "preparedAtMs":40},
        {"requestId":"middle", "preparedAtMs":30}
    ]);
    assert_eq!(
        key(&mut app, KeyCode::Enter),
        Effect::Act(Request::Chat {
            sender: app.view.as_ref().unwrap().me_id.clone().unwrap(),
            recipient: MEMBER.into(),
            name: "worker".into(),
            text: "Answer the current request".into(),
            fallback: "[product · worker] Answer the current request".into(),
            keep_reply: false,
        })
    );
    assert_eq!(
        app.selected_row().unwrap()["waitingOnYou"]
            .as_array()
            .unwrap()
            .len(),
        3,
        "submission does not locally acknowledge older requests"
    );
}

#[test]
fn a_request_settling_while_drafting_still_sends_to_the_member() {
    const REQUEST: &str = "req_44444444-4444-4444-8444-444444444441";
    let mut app = board();
    let selected = app.workspace.selected.clone().unwrap();
    app.view
        .as_mut()
        .unwrap()
        .home
        .as_mut()
        .unwrap()
        .workspace
        .rows
        .get_mut(&selected)
        .unwrap()["waitingOnYou"] = json!([
        {"requestId": REQUEST, "preparedAtMs": 20, "preview": "A question"}
    ]);
    app.perform(&Action::parse("reply").unwrap());
    app.paste("The exact draft stays deliverable.");

    let mut fresh = board();
    fresh
        .view
        .as_mut()
        .unwrap()
        .home
        .as_mut()
        .unwrap()
        .workspace
        .rows
        .get_mut(&selected)
        .unwrap()["waitingOnYou"] = json!([]);
    let mut snapshot = crate::board::app::tests::snapshot(crate::board::ALL, json!([]));
    snapshot.tabs = fresh.tabs;
    snapshot.view = Ok(fresh.view.take().unwrap());
    app.apply(snapshot);
    assert_eq!(app.selected_row().unwrap()["waitingOnYou"], json!([]));
    assert_eq!(
        app.input.as_ref().unwrap().text.as_str(),
        "The exact draft stays deliverable."
    );
    assert_eq!(
        key(&mut app, KeyCode::Enter),
        Effect::Act(Request::Chat {
            sender: app.view.as_ref().unwrap().me_id.clone().unwrap(),
            recipient: MEMBER.into(),
            name: "worker".into(),
            text: "The exact draft stays deliverable.".into(),
            fallback: "[product · worker] The exact draft stays deliverable.".into(),
            keep_reply: false,
        })
    );
}

#[test]
fn missing_member_or_sender_refuses_without_losing_the_draft() {
    for missing in ["member", "sender"] {
        let mut app = board();
        app.focus_composer();
        app.paste("Retain the exact draft");
        if missing == "sender" {
            app.view.as_mut().unwrap().me = None;
        } else {
            app.view
                .as_mut()
                .unwrap()
                .home
                .as_mut()
                .unwrap()
                .workspace
                .roster
                .members
                .remove(MEMBER);
        }
        assert_eq!(key(&mut app, KeyCode::Enter), Effect::None, "{missing}");
        assert_eq!(
            app.input.as_ref().unwrap().text.as_str(),
            "Retain the exact draft"
        );
        assert!(app.notice.is_some());
    }
}

#[test]
fn a_successful_reply_refresh_keeps_the_exact_member_and_feedback_until_the_next_key() {
    const REQUEST: &str = "req_44444444-4444-4444-8444-444444444443";
    for width in [160, 100, 80, 60] {
        let mut app = board();
        let selected = app.workspace.selected.clone().unwrap();
        app.view
            .as_mut()
            .unwrap()
            .home
            .as_mut()
            .unwrap()
            .workspace
            .rows
            .get_mut(&selected)
            .unwrap()["waitingOnYou"] = json!([
            {"requestId":REQUEST,"preparedAtMs":20,"preview":"An explicitly selected question"}
        ]);
        app.perform(&Action::parse("reply").unwrap());
        assert!(app.menu.is_none());
        assert!(
            matches!(&app.input.as_ref().unwrap().compose, Compose::Talk { to } if to == "worker")
        );
        paint(&app, width, 36);
        key(&mut app, KeyCode::Char('y'));
        assert_eq!(
            key(&mut app, KeyCode::Enter),
            Effect::Act(Request::Chat {
                sender: app.view.as_ref().unwrap().me_id.clone().unwrap(),
                recipient: MEMBER.into(),
                name: "worker".into(),
                text: "y".into(),
                fallback: "[product · worker] y".into(),
                keep_reply: false,
            })
        );
        assert_eq!(app.workspace.selected.as_ref(), Some(&selected));
        assert!(app.notice.is_none(), "a requested reply is not completion");
        app.finished(Ok("Replied".into()));
        let mut fresh = board();
        fresh
            .view
            .as_mut()
            .unwrap()
            .home
            .as_mut()
            .unwrap()
            .workspace
            .rows
            .get_mut(&selected)
            .unwrap()["waitingOnYou"] = json!([]);
        let mut snapshot = crate::board::app::tests::snapshot(crate::board::ALL, json!([]));
        snapshot.tabs = fresh.tabs;
        snapshot.view = Ok(fresh.view.take().unwrap());
        app.apply(snapshot);
        assert_eq!(app.workspace.selected, Some(selected.clone()));
        assert_eq!(app.selected_row().unwrap()["waitingOnYou"], json!([]));
        assert_eq!(app.notice.as_deref(), Some("Replied"));
        let screen = paint(&app, width, 36).join("\n");
        assert!(screen.contains("Replied"), "{width}: {screen}");
        key(&mut app, KeyCode::Down);
        assert!(app.notice.is_none());
    }
}

#[test]
fn a_composer_with_its_own_key_legend_does_not_advertise_list_shortcuts() {
    for width in [160, 100, 80, 60] {
        let mut app = board();
        key(&mut app, KeyCode::Enter);
        let lines = paint(&app, width, 36);
        assert!(app.input_band.get().is_some());
        assert!(
            lines.iter().any(|line| line.contains("^L")),
            "{width}: {lines:?}"
        );
        if width >= 100 {
            assert!(
                lines
                    .iter()
                    .any(|line| line.contains("@ mention") && line.contains("^L checklist")),
                "{width}: {lines:?}"
            );
        }
        assert_eq!(
            lines.last().unwrap().trim(),
            "",
            "{width}: the info line owns editing keys without a duplicate footer"
        );
        key(&mut app, KeyCode::Char('j'));
        assert_eq!(app.input.as_ref().unwrap().text.as_str(), "j");
        key(&mut app, KeyCode::Esc);
        assert!(app.input.is_none());
        let lines = paint(&app, width, 36);
        assert!(lines.last().unwrap().contains("Nothing sent."));
        // Escape restores list focus while the UUID draft stays in the visible
        // passive composer. Clearing the notice reveals effective list hints.
        app.notice = None;
        assert_eq!(app.focused_pane(), Some(Pane::Rows));
        let lines = paint(&app, width, 36);
        assert!(
            lines.last().unwrap().contains("n new"),
            "{width}: {:?}",
            lines.last()
        );
    }
}

#[test]
fn compact_overview_talk_opens_agents_but_wide_overview_keeps_the_shared_conversation() {
    for width in [160, 100, 80, 60] {
        let mut app = board();
        crate::board::app::workspace::tests::observe_waiting_member(&mut app);
        app.shell.tab = OpsTab::Agents;

        paint(&app, width, 36);
        let selected = app.workspace.selected.clone();
        app.perform(&crate::action::Action::parse("talk").unwrap());
        assert_eq!(app.focused_pane(), Some(Pane::Replies));
        assert_eq!(app.shell.tab, OpsTab::Agents);
        let lines = paint(&app, width, 36);
        assert!(app.input_band.get().is_some());
        assert!(
            lines
                .iter()
                .any(|line| line.contains("⏎ to message worker"))
        );
        assert_eq!(app.workspace.selected, selected);
        key(&mut app, KeyCode::Char('2')); // Message input owns digits.
        key(&mut app, KeyCode::Char('b')); // It also owns the activity shortcut.
        assert_eq!(app.input.as_ref().unwrap().text.as_str(), "2b");
        assert_eq!(app.shell.tab, OpsTab::Agents);
    }
}

#[test]
fn overview_reader_resize_and_refresh_keep_reader_keys_instead_of_host_scope() {
    let mut app = board();
    app.shell.tab = OpsTab::Agents;

    app.set_body_width(160);
    paint(&app, 160, 36);
    key(&mut app, KeyCode::Tab);
    assert_eq!(app.focused_pane(), Some(Pane::Replies));
    let selected = app.workspace.selected.clone();
    app.invalidate_frame_geometry();
    app.set_body_width(160);
    assert_eq!(app.shell.tab, OpsTab::Agents);
    assert_eq!(app.focused_pane(), Some(Pane::Replies));
    assert_eq!(app.bindings()["z"].text, "jump");
    app.set_body_width(80);
    assert_eq!(app.shell.tab, OpsTab::Agents);
    assert_eq!(app.focused_pane(), Some(Pane::Replies));
    paint(&app, 80, 36);
    assert_eq!(app.bindings()["z"].text, "jump");
    assert_eq!(app.workspace.selected, selected);
}

#[test]
fn selected_squad_discloses_existing_usage_facts_without_private_lead_fields() {
    crate::status::with_now_ms(1_791_600_000_000, || {
        for width in [160, 100, 80, 60] {
            let mut app = crate::board::home::tests::oracle::metered(crate::look::Look::default());
            app.shell.tab = OpsTab::Agents;
            app.view.as_mut().unwrap().home.as_mut().unwrap().squads[0]
                .lead
                .as_mut()
                .unwrap()["fields"] = json!({"task":"private lead task", "pr_link":"private PR"});
            let index = app
                .workspace_rows()
                .iter()
                .position(|row| row.target == OpsTarget::Squad(ROOM.into()))
                .unwrap();
            app.select(index);
            paint(&app, width, 51);
            key(&mut app, KeyCode::Tab);
            let text = paint(&app, width, 51).join("\n");
            assert!(text.contains("── Usage "), "{width}: {text}");
            assert!(text.contains("~21 tok"), "{width}: {text}");
            assert!(text.contains("~100%"), "{width}: {text}");
            assert!(!text.contains("private lead task") && !text.contains("private PR"));
        }
    });
}

/// The explicitly advertised jump hint keeps its keycap and muted label inside the
/// otherwise selected row. Locate it by the visible label, never renderer geometry.
pub(in crate::board) fn open_hint_cells(
    buffer: &ratatui::buffer::Buffer,
    row: Rect,
) -> Option<std::ops::Range<u16>> {
    let text: String = (row.x..row.right())
        .map(|x| buffer[(x, row.y)].symbol())
        .collect();
    let offset = text.find(" z open")?;
    let start = row.x + text[..offset].chars().count() as u16;
    Some(start..start + 7)
}

pub(in crate::board) fn assert_open_hint_cell(
    cell: &ratatui::buffer::Cell,
    look: crate::look::Look,
    offset: u16,
) {
    let mut expected = ratatui::buffer::Cell::default();
    expected.set_style(look.selection());
    if offset < 3 {
        expected.set_style(tmt_cli_style::theme::screen::keycap(
            &look.theme,
            look.depth,
            false,
        ));
    } else {
        expected.set_style(look.role(tmt_cli_style::Role::Muted));
        // On a solid selected row the frame normalizes muted words to its text ink.
        if look.selection().bg.is_some()
            && !expected
                .modifier
                .contains(ratatui::style::Modifier::REVERSED)
        {
            expected.fg = look.role(tmt_cli_style::Role::Text).fg.unwrap_or_default();
        }
    }
    assert_eq!(cell.style(), expected.style());
}

#[test]
fn selected_tree_rows_keep_uniform_reverse_fallback_and_clipped_hit_bounds() {
    use ratatui::style::Modifier;
    for base in tmt_cli_style::Base::ALL {
        for depth in [
            tmt_cli_style::Depth::TrueColor,
            tmt_cli_style::Depth::Ansi16,
            tmt_cli_style::Depth::None,
        ] {
            let mut app = board();
            let look = crate::look::Look {
                theme: tmt_cli_style::Theme::new(base),
                depth,
            };
            app.view.as_mut().unwrap().look = look;
            app.view
                .as_mut()
                .unwrap()
                .home
                .as_mut()
                .unwrap()
                .workspace
                .squad_looks
                .insert(ROOM.into(), look);
            for width in [160, 80, 31, 1] {
                let mut terminal = Terminal::new(TestBackend::new(width, 18)).unwrap();
                terminal
                    .draw(|frame| crate::board::view::render(frame, &app))
                    .unwrap();
                let hits = app.hits.borrow();
                assert!(
                    hits.iter()
                        .all(|hit| hit.x + hit.width <= width && hit.y < 18)
                );
                let Some(hit) = hits.iter().find(|hit| hit.row() == Some(app.selected)) else {
                    continue;
                };
                let buffer = terminal.backend().buffer();
                let selection = look.selection();
                let hint = open_hint_cells(buffer, Rect::new(hit.x, hit.y, hit.width, 1));
                for x in hit.x..hit.x + hit.width {
                    let cell = &buffer[(x, hit.y)];
                    if let Some(area) = hint.as_ref().filter(|area| area.contains(&x)) {
                        assert_open_hint_cell(cell, look, x - area.start);
                        continue;
                    }
                    if let Some(background) = selection.bg {
                        assert_eq!(cell.bg, background);
                    } else {
                        assert_eq!(
                            cell.fg,
                            selection.fg.unwrap_or_default(),
                            "{base:?}/{depth:?} at {x},{}",
                            hit.y
                        );
                        assert!(cell.modifier.contains(Modifier::REVERSED));
                        assert!(!cell.modifier.contains(Modifier::DIM));
                    }
                }
            }
        }
    }
}

#[test]
fn passive_composer_preserves_footer_bindings_notice_error_modal_and_reload_precedence() {
    for width in [160, 100, 60] {
        let mut app = board();
        assert!(paint(&app, width, 18).last().unwrap().contains("n new"));
        assert!(app.input_band.get().is_some() && app.input.is_none());
        key(&mut app, KeyCode::Enter);
        assert_eq!(paint(&app, width, 18).last().unwrap().trim(), "");
        app.reload = crate::board::reload::Watch::due();
        let lines = paint(&app, width, 18);
        assert!(lines.last().unwrap().contains("reload waiting"));
        assert!(!lines.last().unwrap().contains("n new"));
        key(&mut app, KeyCode::Esc);
        assert!(
            paint(&app, width, 18)
                .last()
                .unwrap()
                .contains("Nothing sent.")
        );
        app.reload = Default::default();
        app.notice = None;
        app.error = Some("Acquired source unavailable".into());
        assert!(
            paint(&app, width, 18)
                .last()
                .unwrap()
                .contains("Acquired source unavailable")
        );
        app.error = None;
        app.help = true;
        assert!(paint(&app, width, 18).last().unwrap().trim().is_empty());
        app.help = false;
        assert!(paint(&app, width, 18).last().unwrap().contains("n new"));
    }
}

#[test]
fn the_default_host_action_is_listed_in_help_and_left_out_of_the_one_line_footer() {
    let app = board();
    let lines = paint(&app, 160, 36);
    assert!(!lines.last().unwrap().contains("J host"));
    assert!(!lines.last().unwrap().contains("z open"));
    assert!(help_lists(&app, "z"));
}

#[test]
fn settings_toggle_the_live_board_without_changing_motion() {
    for width in [160, 100, 80, 60] {
        let mut app = board_with_config("");
        let selected = app.workspace.selected.clone();
        assert!(paint(&app, width, 36).join("\n").contains("Flow"));
        key(&mut app, KeyCode::Char(','));
        for _ in 0..4 {
            key(&mut app, KeyCode::Down);
        }
        assert!(paint(&app, width, 36).join("\n").contains("Live board: on"));
        for off in [true, false] {
            let Effect::Act(Request::WorkspacePreferences { expected, next, .. }) =
                key(&mut app, KeyCode::Enter)
            else {
                panic!("live board save")
            };
            assert_eq!(next.live_board_off, off);
            assert_eq!(expected.motion_off, next.motion_off);
            assert_eq!(app.workspace_snapshot().unwrap().preferences, expected);
            app.finished_workspace_preferences(next, "Saved".into());
            let lines = paint(&app, width, 36).join("\n");
            assert!(lines.contains(if off {
                "Live board: off"
            } else {
                "Live board: on"
            }));
        }
        key(&mut app, KeyCode::Esc);
        assert_eq!(app.workspace.selected, selected);
        key(&mut app, KeyCode::Char('3'));
        assert!(app.flow.open);
        let mut prefs = app.workspace_snapshot().unwrap().preferences.clone();
        prefs.live_board_off = true;
        app.finished_workspace_preferences(prefs, "Saved".into());
        assert!(!app.flow.open);
        assert!(!paint(&app, width, 36).join("\n").contains("Flow"));
    }
}

#[test]
fn workspace_settings_cancel_returns_to_the_exact_reader_without_factory_actions() {
    for width in [160, 100, 80, 60] {
        let mut app = board();
        paint(&app, width, 36);
        key(&mut app, KeyCode::Tab);
        assert_eq!(app.focused_pane(), Some(Pane::Replies));
        let selected = app.workspace.selected.clone();
        key(&mut app, KeyCode::Char(','));
        assert!(app.help && app.help_state.borrow().settings_focus());
        let entries = app.workspace_setting_entries().unwrap();
        assert!(entries.iter().all(|entry| match &entry.choice {
            Choice::Action(action) => action.verb != Verb::View,
            _ => true,
        }));
        assert!(entries.iter().any(|entry| matches!(
            entry.choice,
            Choice::WorkspaceLayout(crate::config::OpsLayout::Auto)
        )));
        paint(&app, width, 36);
        key(&mut app, KeyCode::Esc);
        assert!(!app.help && app.menu.is_none());
        assert_eq!(app.workspace.selected, selected);
        assert_eq!(app.focused_pane(), Some(Pane::Replies));
        assert_eq!(
            key(&mut app, KeyCode::Char('z')),
            Effect::Act(Request::Jump(MEMBER.into())),
            "restoring Reader preserves the selected factory host action"
        );
        assert_eq!(app.workspace.selected, selected);
    }
}

#[test]
fn retired_source_actions_cannot_open_legacy_ui_or_redirect_the_selected_target() {
    for text in [
        "pick-tab",
        "view",
        "notes",
        "home-message",
        "home-write",
        "home-pick",
        "ask-lead",
        "toggle detail",
        "tab",
        "jump lead",
    ] {
        let mut app = board();
        let selected = app.workspace.selected.clone();
        let action = crate::action::Action::parse(text).unwrap();
        assert_eq!(app.perform(&action), Effect::None, "{text}");
        assert!(
            app.notice
                .as_ref()
                .is_some_and(|notice| notice.contains("retired")
                    || notice.contains("implicit lead targeting")),
            "{text}: {:?}",
            app.notice
        );
        assert_eq!(app.workspace.selected, selected, "{text}");
        assert!(app.input.is_none() && app.menu.is_none(), "{text}");
    }
}

#[test]
fn repeated_membership_selection_keeps_its_room_context_and_exact_row_data() {
    const OTHER_ROOM: &str = "77777777-7777-4777-8777-777777777777";
    let mut app = board();
    let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
    let mut squad = snapshot.roster.squads[0].clone();
    squad.room_id = OTHER_ROOM.into();
    squad.name = "another-squad".into();
    squad.member_states.get_mut(MEMBER).unwrap().state = Some("blocked".into());
    snapshot.roster.squads.push(squad);
    let first = OpsTarget::Member {
        room_id: Some(ROOM.into()),
        identity_id: MEMBER.into(),
    };
    let second = OpsTarget::Member {
        room_id: Some(OTHER_ROOM.into()),
        identity_id: MEMBER.into(),
    };
    snapshot.rows.get_mut(&first).unwrap()["note"] = json!("first room observation");
    snapshot.rows.insert(
        second.clone(),
        json!({"id":MEMBER,"name":"worker","state":"blocked","note":"second room observation"}),
    );
    app.workspace.expanded.insert(OTHER_ROOM.into());
    for target in [first, second] {
        let index = app
            .workspace_rows()
            .iter()
            .position(|row| row.target == target)
            .unwrap();
        app.select(index);
        for width in [160, 80, 60] {
            paint(&app, width, 36);
            assert_eq!(app.workspace.selected.as_ref(), Some(&target));
            assert_eq!(
                app.selected_row().unwrap()["note"],
                if matches!(&target, OpsTarget::Member {room_id: Some(id), ..} if id == ROOM) {
                    "first room observation"
                } else {
                    "second room observation"
                }
            );
            let hit = *app
                .hits
                .borrow()
                .iter()
                .find(|hit| hit.row() == Some(index))
                .unwrap();
            app.mouse(
                MouseEvent {
                    kind: MouseEventKind::Down(MouseButton::Left),
                    column: hit.x,
                    row: hit.y,
                    modifiers: KeyModifiers::NONE,
                },
                Instant::now(),
            );
            assert_eq!(app.workspace.selected.as_ref(), Some(&target));
        }
    }
}

/// Gives `app` a usage report holding one 24-cell hourly series per seat (identity id, driver it
/// is on, input + output tokens per cell, oldest first, the last cell ending `ends_ago_ms` before
/// `now_ms`) and the token meter that names each seat's driver, as the Digest tab reads them.
pub(in crate::board) fn install_hourly_tokens(
    app: &mut App,
    now_ms: u64,
    ends_ago_ms: u64,
    complete: [bool; 24],
    seats: &[(&str, &str, [u64; 24])],
) {
    use crate::board::usage_report::{
        Delivery, Report,
        model::{HourlySeries, Seat, Who},
    };
    const HOUR: u64 = 3_600_000;
    let mut input = crate::board::rate::tests::input(1_000);
    input.resumes.clear();
    input.names.clear();
    for (id, driver, _) in seats {
        let mut resume = crate::board::rate::tests::input(1_000).resumes["a"].clone();
        resume["driver"] = json!(driver);
        input.resumes.insert((*id).into(), resume);
        input.names.insert((*id).into(), (*id).into());
    }
    crate::board::app::tests::install_rate_observation(
        app,
        "product".into(),
        crate::board::app::RateView {
            settings: crate::config::TokenRate {
                enabled: true,
                ..Default::default()
            },
            input,
            history: None,
        },
    );
    // The report the shown tab reads: the Digest tab has its own window.
    let range = if app.shell.tab == crate::board::shell::OpsTab::Activity {
        app.digest_range()
    } else {
        app.tok_range()
    };
    let from_ms = now_ms - ends_ago_ms - 24 * HOUR;
    let seat = |id: &str, cells: [u64; 24]| Seat {
        who: Who {
            id: Some(id.into()),
            name: None,
            retired: false,
        },
        model_totals: None,
        window_series: None,
        complete_hour_inputs: None,
        model_inputs: None,
        input: cells.iter().sum(),
        output: 0,
        cached: 0,
        covered_ms: 24 * HOUR,
        window_ms: 24 * HOUR,
        from_ms,
        to_ms: from_ms + 24 * HOUR,
        observed_at_ms: now_ms,
        starts_at_ms: Some(from_ms),
        complete: true,
        series: HourlySeries::new(from_ms, cells, complete),
    };
    app.usage_report.apply(Delivery {
        since: range,
        result: Ok(Report {
            since: range,
            observed_at_ms: now_ms,
            window_from_ms: Some(from_ms),
            seats: seats
                .iter()
                .map(|(id, _, cells)| seat(id, *cells))
                .collect(),
            unavailable: vec![],
            exchange: None,
            warnings: vec![],
        }),
    });
}

/// Puts the Measure column on `app` with `extra` more agents (`agent-1..`) in the first squad
/// and a one-hour usage report whose exchange traffic is `flows` (sender index, recipient
/// index, count); index 0 is `MEMBER`, the others follow in order.
pub(in crate::board) fn measure_exchanges(
    app: &mut App,
    extra: usize,
    flows: &[(usize, usize, u64)],
) {
    use crate::board::usage_report::{
        Delivery, Report,
        model::{Pair, Traffic, Who},
    };
    let id = |i: usize| format!("40000000-0000-4000-8000-{i:012}");
    let who = |id: &str| Who {
        id: Some(id.into()),
        name: None,
        retired: false,
    };
    app.shell.tab = OpsTab::Agents;
    app.right_tab = crate::board::shell::RightTab::Measure;
    let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
    let template = snapshot.roster.members[MEMBER].clone();
    let room = snapshot.roster.squads[0].room_id.clone();
    for i in 1..=extra {
        let mut member = template.clone();
        member.id = id(i);
        member.name = format!("agent-{i}");
        snapshot.roster.members.insert(id(i), member);
        snapshot.roster.squads[0].members.push(id(i));
        snapshot.rows.insert(
            OpsTarget::Member {
                room_id: Some(room.clone()),
                identity_id: id(i),
            },
            json!({"id":id(i),"name":format!("agent-{i}"),"state":"working"}),
        );
    }
    snapshot.shell_counts = snapshot.roster.shell_counts();
    let ids: Vec<String> = std::iter::once(MEMBER.to_owned())
        .chain((1..=extra).map(id))
        .collect();
    let range = app.tok_range();
    let traffic = Traffic::from_pairs(
        100_000_000,
        103_600_000,
        flows.iter().map(|(from, to, count)| Pair {
            sender: who(&ids[*from]),
            recipient: who(&ids[*to]),
            kind: "talk".into(),
            count: *count,
        }),
    )
    .unwrap();
    app.usage_report.apply(Delivery {
        since: range,
        result: Ok(Report {
            since: range,
            observed_at_ms: 103_600_000,
            window_from_ms: Some(100_000_000),
            seats: vec![],
            unavailable: vec![],
            exchange: Some(traffic),
            warnings: vec![],
        }),
    });
    app.overview_rows.borrow_mut().clear();
    app.workspace_reconcile();
}

/// One literal fixture owner for private capture packets and the frozen HOME oracle.
/// It configures only an isolated test model; rendering stays on the actual App path.
/// HOME oracle scenes for hidden squads and the scope: the Hidden group folded and
/// open (one hidden squad with a blocked agent), and the scope chip on each tab.
pub(in crate::board) const VISIBILITY_SCENES: &[&str] = &[
    "hidden-group",
    "hidden-group-open",
    "scope-agents",
    "scope-digest",
];

pub(in crate::board) fn visibility_capture_case(scene: &str, look: crate::look::Look) -> App {
    let mut app = populated_board(3, 4);
    let view = app.view.as_mut().unwrap();
    view.look = look;
    let snapshot = &mut view.home.as_mut().unwrap().workspace;
    let ids: Vec<_> = snapshot
        .roster
        .squads
        .iter()
        .map(|squad| squad.room_id.clone())
        .collect();
    for id in &ids {
        snapshot.squad_looks.insert(id.clone(), look);
    }
    let mut preferences = snapshot.preferences.clone();
    preferences.hidden.insert(ids[0].clone());
    snapshot.set_preferences(preferences);
    snapshot.shell_counts = snapshot.roster.shell_counts();
    app.shell.tab = OpsTab::Agents;
    match scene {
        "hidden-group-open" => {
            app.workspace.visibility.reveal_hidden = true;
            app.workspace.expanded.insert(ids[0].clone());
            app.workspace.selected = Some(OpsTarget::Hidden);
        }
        "scope-agents" | "scope-digest" => {
            app.workspace.visibility.scope = vec![ids[1].clone()];
            app.workspace.selected = Some(OpsTarget::Squad(ids[1].clone()));
            if scene == "scope-digest" {
                app.shell.tab = OpsTab::Activity;
            }
        }
        _ => app.workspace.selected = Some(OpsTarget::Hidden),
    }
    app.overview_rows.borrow_mut().clear();
    app.workspace_reconcile();
    app
}

pub(in crate::board) fn capture_case(scene: &str, look: crate::look::Look) -> App {
    if scene.starts_with("agents-label-") {
        return navigation::label_capture(scene, look);
    }
    if scene == "unread-core-capture" {
        let now = crate::status::now_ms();
        let mut app = crate::board::conversation::outgoing::tests::captures::fixture(
            "chat-answered",
            look,
            now,
        );
        let actor = app.view.as_ref().unwrap().me_id.clone().unwrap();
        let request = crate::board::conversation::outgoing::tests::captures::REQUEST;
        app.home_leads.test_pages(
            &actor,
            json!({"items":[],"nextBefore":null}),
            json!({"items":[{
            "requestId":request,"kind":"request","sender":{"identityId":actor},"recipientId":MEMBER,
            "answeredAtMs":now-500,"answer":"turn","revision":2,"acknowledged":false
        }],"nextBefore":null}),
        );
        app.overview_rows.borrow_mut().clear();
        app.workspace_reconcile();
        return app;
    }
    let mut app = match scene {
        "squads-eight" => populated_board(8, 150),
        "squads-thirty-six" => populated_board(36, 150),
        _ => board(),
    };
    let view = app.view.as_mut().unwrap();
    view.look = look;
    let home = view.home.as_mut().unwrap();
    for squad in &home.workspace.roster.squads {
        home.workspace
            .squad_looks
            .insert(squad.room_id.clone(), look);
    }
    match scene {
        "overview" => app.shell.tab = OpsTab::Agents,
        "agents-header-hover" => app.shell.tab = OpsTab::Agents,
        "agents-state-sorted" => app.shell.tab = OpsTab::Agents,
        "named-layer" => app.view_layer = crate::board::ViewLayer::parse("popup").unwrap(),
        "named-layer-long" => {
            app.view_layer = crate::board::ViewLayer::parse(&"x".repeat(32)).unwrap()
        }
        "named-layer-long-partial" => {
            app.view_layer = crate::board::ViewLayer::parse(&"x".repeat(32)).unwrap();
            home.workspace.roster.observation = OpsObservation::Partial;
        }
        "digest" => app.shell.tab = OpsTab::Activity,
        "digest-allowance" | "digest-allowance-tokens" => {
            let with_tokens = scene == "digest-allowance-tokens";
            use crate::board::limits::{Provider, Rates, Reading, Standing, Window};
            const NOW: u64 = 1_791_600_000_000;
            const HOUR: u64 = 3_600_000;
            let sampled = |driver: &str, left: f64, resets_in: u64, rates: Rates| Standing {
                current: None,
                provider: Provider::named(driver),
                latest: Some(Reading {
                    observed_at_ms: NOW - 600_000,
                    weekly: Window {
                        left,
                        resets_at_ms: NOW + resets_in * HOUR,
                    },
                    short: None,
                }),
                burn: None,
                trend: None,
                rates,
            };
            app.shell.tab = OpsTab::Activity;
            app.local_zone = Some(jiff::tz::TimeZone::UTC);
            app.limits = Some(vec![
                sampled(
                    "claude",
                    26.0,
                    40,
                    Rates::measured(Some(1.0), Some(0.5), Some(0.2), Some(0.0)),
                ),
                sampled(
                    "codex",
                    55.0,
                    100,
                    Rates::measured(Some(0.3), Some(0.3), with_tokens.then_some(0.3), Some(0.3)),
                ),
                sampled("muse", 81.0, 100, Rates::default()),
            ]);
            if with_tokens {
                // A second member on codex, so each provider has tokens of its own.
                let workspace = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
                let mut member = workspace.roster.members[MEMBER].clone();
                member.id = CODEX_MEMBER.into();
                member.name = "codex-worker".into();
                workspace.roster.members.insert(CODEX_MEMBER.into(), member);
                workspace.roster.squads[0].members.push(CODEX_MEMBER.into());
                workspace.rows.insert(
                    OpsTarget::Member {
                        room_id: Some(ROOM.into()),
                        identity_id: CODEX_MEMBER.into(),
                    },
                    json!({"id":CODEX_MEMBER,"name":"codex-worker","state":"working"}),
                );
            }
        }
        "empty" => {
            home.summary = Default::default();
            home.workspace.roster.members.clear();
            home.workspace.roster.squads.clear();
            home.workspace.rows.retain(|key, _| *key == OpsTarget::Pool);
            app.workspace.selected = Some(OpsTarget::Pool);
        }
        "pool" => {
            home.workspace.roster.squads[0].members.clear();
            home.workspace.rows.insert(
                OpsTarget::Member {
                    room_id: None,
                    identity_id: MEMBER.into(),
                },
                json!({"id":MEMBER,"name":"worker","state":"working"}),
            );
            app.workspace.pool_expanded = true;
            app.workspace.selected = Some(OpsTarget::Member {
                room_id: None,
                identity_id: MEMBER.into(),
            });
        }
        "dense" => {
            for ordinal in 1..=150 {
                let id = format!("44444444-4444-4444-8444-{ordinal:012}");
                let name = format!("worker-{ordinal:03}");
                home.workspace.roster.members.insert(
                    id.clone(),
                    OpsMember {
                        id: id.clone(),
                        name: name.clone(),
                        state: Some("idle".into()),
                        waiting: false,
                        presence: Some(true),
                        usage: None,
                        activity: Default::default(),
                    },
                );
                home.workspace.roster.squads[0].members.push(id.clone());
                home.workspace.roster.squads[0].member_states.insert(
                    id.clone(),
                    crate::board::workspace::OpsMembershipState {
                        state: Some("idle".into()),
                        waiting: false,
                        rank: None,
                        idle_over: false,
                    },
                );
                home.workspace.rows.insert(
                    OpsTarget::Member {
                        room_id: Some(ROOM.into()),
                        identity_id: id.clone(),
                    },
                    json!({"id":id,"name":name,"state":"idle"}),
                );
            }
            home.summary.members = 151;
            home.summary.idle = 150;
            app.workspace.selected = Some(OpsTarget::Member {
                room_id: Some(ROOM.into()),
                identity_id: "44444444-4444-4444-8444-000000000150".into(),
            });
        }
        "idle-alert" | "idle-alert-overview" => {
            idle_alert::populate(home);
            if scene == "idle-alert-overview" {
                app.shell.tab = OpsTab::Agents;
            }
        }
        "partial" => {
            home.workspace.roster.observation = OpsObservation::Partial;
            home.workspace.roster.membership_complete = false;
            home.workspace.roster.squads[0].observation = OpsObservation::Partial;
            app.shell.tab = OpsTab::Agents;
        }
        "stale" => {
            home.workspace.roster.observation = OpsObservation::Stale;
            app.error = Some("Roster read failed; retained data is stale".into());
        }
        _ => {}
    }
    let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
    snapshot.shell_counts = snapshot.roster.shell_counts();
    app.workspace_reconcile();
    match scene {
        "digest-allowance-tokens" => {
            // claude: 45 000 tokens in the day, 3 000 in the last 3 h (a slow day) and it lasts;
            // codex: 39 000 in the day, 18 000 in the last 3 h (a burst) and it runs out.
            let mut claude = [2_000u64; 24];
            claude[21..].fill(1_000);
            let mut codex = [1_000u64; 24];
            codex[21..].fill(6_000);
            install_hourly_tokens(
                &mut app,
                1_791_600_000_000,
                0,
                [true; 24],
                &[(MEMBER, "claude", claude), (CODEX_MEMBER, "codex", codex)],
            );
        }
        "agents-state-sorted" => {
            app.workspace.order = Some(crate::board::view_state::Order {
                agents: crate::config::OpsSort::Attention,
                ..Default::default()
            })
        }
        "agents-header-hover" => {
            app.header_hover = Some(crate::board::header_sort::Control::Sort(
                crate::board::header_sort::Header::Squads(crate::config::OpsSort::Name),
            ))
        }
        "member-links" | "member-links-menu" => {
            app.references = crate::board::inventory::Inventory::from_listed(&Ok(
                json!({"identities":[{"id":MEMBER,"name":"worker","canonicalName":"worker"}]}),
            ));
            app.view.as_mut().unwrap().replies = vec![
                json!({"recipientId":MEMBER,"requestId":"mention-response","response":"Review #tmt:worker, then ask #tmt:missing. CJK: 請#tmt:worker。"}),
            ];
            app.perform(&crate::action::Action::parse("talk").unwrap());
            app.input.as_mut().unwrap().text = "Draft for #tmt:worker stays raw.".into();
            assert!(
                app.input.as_ref().unwrap().draft_key.is_some(),
                "capture uses a real UUID draft"
            );
            key(&mut app, KeyCode::Esc);
            assert_eq!(
                app.composer_projection()
                    .and_then(|projection| projection.text)
                    .map(|editor| editor.as_str()),
                Some("Draft for #tmt:worker stays raw.")
            );
            app.notice = None;
            app.workspace_reconcile();
            app.focus = 1;
        }
        "help" => {
            key(&mut app, KeyCode::Char('?'));
        }
        "settings-menu" => {
            app.workspace_settings();
        }
        "settings-menu-pool" => {
            app.workspace.selected = Some(OpsTarget::Pool);
            app.workspace_settings();
        }
        "squad-settings" => {
            app.workspace_settings();
            idle_alert::open_squad_settings(&mut app);
        }
        "theme-picker" | "theme-picker-preview" | "theme-picker-masked" | "theme-picker-squad" => {
            // The picker over the squad's board: all boards on tmt; masked when the
            // squad keeps its own base, and its own scope after →.
            let mut text = "[board.theme]\nbase = \"tmt\"\n".to_owned();
            if matches!(scene, "theme-picker-masked" | "theme-picker-squad") {
                text.push_str("[squad.product.theme]\nbase = \"terminal\"\n");
            }
            let path = std::env::temp_dir().join(format!(
                "ops-theme-oracle-{}.toml",
                crate::id::new_v4().unwrap()
            ));
            std::fs::write(&path, text).unwrap();
            let config = crate::config::Config::read(path.clone()).unwrap();
            std::fs::remove_file(&path).unwrap();
            app.theme_picker = Some(
                crate::board::theme_picker::Picker::open(config, Some("product".into())).unwrap(),
            );
            match scene {
                "theme-picker-preview" => {
                    key(&mut app, KeyCode::Down);
                    key(&mut app, KeyCode::Down);
                }
                "theme-picker-squad" => {
                    key(&mut app, KeyCode::Right);
                }
                _ => {}
            }
        }
        "squad-settings-keys" | "squad-settings-key-edit" => {
            app.workspace_settings();
            idle_alert::open_squad_settings(&mut app);
            app.settings
                .as_ref()
                .unwrap()
                .surface
                .borrow_mut()
                .select("keys.member-checklist");
            if scene == "squad-settings-key-edit" {
                key(&mut app, KeyCode::Enter);
            }
        }
        "review" | "result" => {
            app.workspace_begin(Kind::Remove);
            if scene == "result" {
                app.workspace_form.as_mut().unwrap().stage = Stage::Result("Source timers paused. Membership removal was not confirmed. Refresh before another operation; no automatic retry.".into());
            }
        }
        "conversation" | "composer-empty" | "composer-2" | "composer-6" | "composer-8" => {
            let target = app.workspace.selected.clone().unwrap();
            let send = app
                .send_target(RowTarget::Workspace(target), false)
                .unwrap();
            app.compose_row(send, crate::action::Verb::Talk, "product".into());
            // The focused input shows its whole draft up to six rows, then scrolls.
            let rows = |count: usize| {
                (1..=count)
                    .map(|line| format!("draft line {line}"))
                    .collect::<Vec<_>>()
                    .join("\n")
            };
            app.input.as_mut().unwrap().text = match scene {
                "composer-empty" => "".into(),
                "composer-2" => rows(2).into(),
                "composer-6" => rows(6).into(),
                "composer-8" => rows(8).into(),
                _ => "Draft remains with the exact recipient while the workspace resizes.".into(),
            };
        }
        _ => {}
    }
    if scene.starts_with("unread-") {
        let actor = app.view.as_ref().unwrap().me_id.clone().unwrap();
        let partial = matches!(scene, "unread-working" | "unread-squads");
        let count = if partial { 50 } else { 2 };
        let items: Vec<_> = (1..=count).map(|index| json!({
            "requestId":format!("unread-{index}"), "kind":"request", "sender":{"identityId":actor},
            "recipientId":MEMBER, "recipientAcknowledged":true,
            "final":{"status":"retained","submittedAtMs":100+index}
        })).collect();
        let next = if partial {
            json!({"submittedAtMs":101,"requestId":"unread-1"})
        } else {
            Value::Null
        };
        if scene == "unread-turn" {
            // A direct send answered by a captured turn alone: no final reply exists.
            let turn = json!({
                "requestId":"unread-turn", "kind":"request", "sender":{"identityId":actor},
                "recipientId":MEMBER, "answeredAtMs":101, "answer":"turn", "revision":1, "acknowledged":false
            });
            app.home_leads.test_pages(
                &actor,
                json!({"items":[],"nextBefore":null}),
                json!({"items":[turn],"nextBefore":null}),
            );
        } else {
            app.home_leads
                .test_results(&actor, json!({"items":items,"nextBefore":next}));
        }
        if matches!(scene, "unread-core-final" | "unread-core-conflict") {
            app.view.as_mut().unwrap().replies = vec![
                json!({"recipientId":MEMBER,"requestId":"unread-1","submittedAtMs":101,"response":"An acquired final stays read across views."}),
                json!({"recipientId":MEMBER,"requestId":"unread-2","submittedAtMs":102,"response":"A newer answer remains unread until its body is seen."}),
            ];
            let answer = app
                .home_leads
                .unread(&actor)
                .unwrap()
                .answer(MEMBER, "unread-1")
                .unwrap()
                .clone();
            let outcome = if scene == "unread-core-conflict" {
                crate::board::unread::publish::Outcome::Conflict(2)
            } else {
                crate::board::unread::publish::Outcome::Acknowledged
            };
            app.finished_unread(Ok(crate::board::unread::publish::Completed {
                actor: actor.clone(),
                items: vec![(answer, outcome)],
            }));
            // A legacy watermark no longer overrides Core's current unread revision.
            app.view
                .as_mut()
                .unwrap()
                .home
                .as_mut()
                .unwrap()
                .workspace
                .read_markers
                .advance(&actor, MEMBER, 1_000_000)
                .unwrap();
            app.focus = 1;
        }
        if scene == "unread-idle" {
            let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
            snapshot.roster.members.get_mut(MEMBER).unwrap().state = Some("idle".into());
            snapshot.roster.squads[0]
                .member_states
                .get_mut(MEMBER)
                .unwrap()
                .state = Some("idle".into());
            snapshot
                .rows
                .get_mut(app.workspace.selected.as_ref().unwrap())
                .unwrap()["state"] = json!("idle");
        }
        if scene == "unread-waiting" {
            observe_waiting_member(&mut app);
            app.shell.tab = OpsTab::Agents;
        }
        if scene == "unread-squads" {
            app.shell.tab = OpsTab::Agents;

            app.view
                .as_mut()
                .unwrap()
                .home
                .as_mut()
                .unwrap()
                .workspace
                .roster
                .squads[0]
                .lead = Some(MEMBER.into());
            app.workspace.selected = Some(OpsTarget::Squad(ROOM.into()));
        }
        if scene == "unread-chip-hover" {
            app.composer.unread_hover.set(true);
        }
        if scene == "unread-cleared" {
            let items = app
                .home_leads
                .unread(&actor)
                .unwrap()
                .answers(MEMBER)
                .cloned()
                .map(|answer| (answer, crate::board::unread::publish::Outcome::Acknowledged))
                .collect();
            app.finished_unread(Ok(crate::board::unread::publish::Completed {
                actor: actor.clone(),
                items,
            }));
        }
        app.overview_rows.borrow_mut().clear();
        app.workspace_reconcile();
    }
    app
}

/// Explicit, read-only evidence capture. This never rewrites a frozen fixture
/// and never calls Core, tmux, the filesystem-backed services or the action lane.
#[test]
#[ignore = "explicit WP2 workspace capture packet"]
fn capture_workspace_packet() {
    let output = std::env::var("TMT_WORKSPACE_CAPTURE").expect("task-owned evidence path");
    let mut captures = Vec::new();
    let unread = std::env::var("TMT_WORKSPACE_CAPTURE_PROFILE").as_deref() == Ok("unread");
    let scenes: &[&str] = if unread {
        &[
            "unread-working",
            "unread-idle",
            "unread-waiting",
            "unread-squads",
            "unread-cleared",
            "unread-turn",
        ]
    } else {
        &[
            "member-links",
            "member-links-menu",
            "named-layer-long",
            "named-layer-long-partial",
            "named-layer",
            "overview",
            "agents",
            "digest",
            "empty",
            "pool",
            "dense",
            "squads-eight",
            "squads-thirty-six",
            "partial",
            "stale",
            "help",
            "review",
            "result",
            "conversation",
        ]
    };
    let widths: &[u16] = if unread {
        &[148, 103, 60]
    } else {
        &[160, 100, 80, 60]
    };
    let heights: &[u16] = if unread { &[51] } else { &[36, 8] };
    for &scene in scenes {
        for &width in widths {
            for &height in heights {
                for (base, depth) in [
                    ("tmt", tmt_cli_style::Depth::TrueColor),
                    ("tmt-light", tmt_cli_style::Depth::TrueColor),
                    ("terminal", tmt_cli_style::Depth::Ansi16),
                    ("tmt", tmt_cli_style::Depth::None),
                ] {
                    let look = crate::look::Look {
                        theme: tmt_cli_style::Theme::new(
                            tmt_cli_style::theme::Base::parse(base).unwrap(),
                        ),
                        depth,
                    };
                    let mut app = capture_case(scene, look);
                    let mut terminal = Terminal::new(TestBackend::new(width, height)).unwrap();
                    if scene == "member-links-menu" {
                        terminal
                            .draw(|frame| crate::board::view::render(frame, &app))
                            .unwrap();
                        crate::board::member_links::capture_menu(&mut app);
                    }
                    terminal
                        .draw(|frame| crate::board::view::render(frame, &app))
                        .unwrap();
                    let buffer = terminal.backend().buffer();
                    let cells = buffer.content.iter().map(|cell| json!({"symbol":cell.symbol(),"fg":format!("{:?}",cell.fg),"bg":format!("{:?}",cell.bg),"modifier":format!("{:?}",cell.modifier)})).collect::<Vec<_>>();
                    let lines = buffer
                        .content
                        .chunks(usize::from(width))
                        .map(|row| row.iter().map(|cell| cell.symbol()).collect::<String>())
                        .collect::<Vec<_>>();
                    captures.push(json!({"scene":scene,"width":width,"height":height,"base":base,"depth":format!("{depth:?}"),"cells":cells,"lines":lines,"hits":format!("{:?}",app.hits.borrow()),"actionHits":format!("{:?}",app.workspace_action_hits.borrow()),"selected":format!("{:?}",app.workspace.selected),"selectionState":format!("{:?}",app.workspace_selection_state()),"focus":format!("{:?}",app.focused_pane()),"inputBand":format!("{:?}",app.input_band.get())}));
                }
            }
        }
    }
    assert_eq!(captures.len(), if unread { 60 } else { 608 });
    std::fs::write(output, serde_json::to_vec(&captures).unwrap()).unwrap();
}

#[test]
fn overview_keeps_only_online_in_the_header_and_reports_incomplete_rosters() {
    for squads in [0, 8, 36] {
        let mut app = populated_board(squads, 150);
        app.shell.tab = OpsTab::Agents;

        let complete = paint(&app, 160, 36).join("\n");
        assert!(complete.contains("✓ 150 online"), "{complete}");
        assert!(
            !complete.lines().next().unwrap().contains("blocked"),
            "{complete}"
        );
        assert!(
            !complete.lines().next().unwrap().contains("todo"),
            "{complete}"
        );
        assert_eq!(
            crate::board::overview::monitor::scene(&app, app.workspace_snapshot().unwrap())
                .summary
                .working,
            149
        );
        let home = app.view.as_mut().unwrap().home.as_mut().unwrap();
        home.workspace.roster.membership_complete = false;
        home.workspace.roster.observation = OpsObservation::Partial;
        app.overview_rows.borrow_mut().clear(); // A real roster receipt invalidates the same cache.
        let partial = paint(&app, 100, 36).join("\n");
        assert!(
            partial.lines().next().unwrap().contains("✓ ≥150 online"),
            "{partial}"
        );
        assert!(!partial.contains("Nothing needs you"));
        app.workspace.selected = Some(OpsTarget::Pool);
        assert_eq!(app.workspace_begin(Kind::Remove), Effect::None);
        assert!(app.workspace_form.is_none());
    }
}

/// The actual App/render/diff path, with no parallel renderer. Matched baseline
/// and candidate runs remain evidence for a reviewer-agreed budget, not CI SLOs.
#[test]
#[ignore = "explicit release workspace performance evidence"]
fn workspace_frame_cost() {
    if cfg!(debug_assertions) {
        panic!("run this evidence harness with --release");
    }
    for agents in [150, 1_000, 10_000] {
        let mut app = populated_board(36, agents);
        let mut terminal = Terminal::new(TestBackend::new(160, 50)).unwrap();
        for _ in 0..20 {
            terminal
                .draw(|frame| crate::board::view::render(frame, &app))
                .unwrap();
        }
        for event in ["steady", "scroll", "resize"] {
            let mut samples = Vec::new();
            for index in 0..100 {
                let start = Instant::now();
                match event {
                    "scroll" => {
                        key(&mut app, KeyCode::Down);
                    }
                    "resize" => {
                        let width = if index % 2 == 0 { 100 } else { 160 };
                        terminal.backend_mut().resize(width, 50);
                        terminal.resize(Rect::new(0, 0, width, 50)).unwrap();
                        assert_eq!(terminal.size().unwrap().width, width);
                    }
                    _ => {}
                }
                terminal
                    .draw(|frame| crate::board::view::render(frame, &app))
                    .unwrap();
                samples.push(start.elapsed().as_micros());
            }
            samples.sort_unstable();
            println!(
                "workspace agents={agents} squads=36 event={event} p50={}us p95={}us cells={}",
                samples[50],
                samples[95],
                terminal.backend().buffer().content.len()
            );
        }
    }
}

#[test]
fn workspace_focus_ignores_retired_home_composition_and_jumps_from_the_tree() {
    let mut app = board();
    app.view.as_mut().unwrap().board = crate::config::Board::simple(
        crate::config::BoardMode::Split,
        crate::config::Direction::LeftRight,
        vec![Pane::Replies],
        &[100],
    );
    paint(&app, 160, 36);
    assert_eq!(app.focused_pane(), Some(Pane::Rows));
    assert_eq!(
        key(&mut app, KeyCode::Char('z')),
        Effect::Act(Request::Jump(MEMBER.into()))
    );
    key(&mut app, KeyCode::Tab);
    assert_eq!(app.focused_pane(), Some(Pane::Replies));
    assert_eq!(
        key(&mut app, KeyCode::Char('z')),
        Effect::Act(Request::Jump(MEMBER.into()))
    );
    let original = app.workspace.selected.clone();
    key(&mut app, KeyCode::Char('1'));
    assert_eq!(app.shell.tab, OpsTab::Agents);
    assert_eq!(app.workspace.selected, original);
    assert_eq!(app.focused_pane(), Some(Pane::Rows));
    paint(&app, 60, 8);
    // Agents shows one pane at a time here: Tab swaps to the conversation and back.
    key(&mut app, KeyCode::Tab);
    assert_eq!(app.focused_pane(), Some(Pane::Replies));
    key(&mut app, KeyCode::Tab);
    assert_eq!(app.focused_pane(), Some(Pane::Rows));
}

mod agents_chips;
mod conversation_tint;
mod header_sort;
mod member_actions;
mod member_rename;
mod membership_context;
mod navigation;
mod talk_measure;
mod tok_header;
mod tok_money;
mod tok_window_chip;

#[test]
fn agents_table_cells_and_hits_keep_state_color_scoped_across_sizes_and_focus() {
    use ratatui::style::{Color, Modifier};
    let capture_path = std::env::var("TMT_AGENTS_CAPTURE").ok();
    let mut captures = Vec::new();
    for width in [160, 100, 60] {
        for height in [44, 24, 18] {
            for (base, depth) in [
                (tmt_cli_style::Base::Tmt, tmt_cli_style::Depth::TrueColor),
                (
                    tmt_cli_style::Base::TmtLight,
                    tmt_cli_style::Depth::TrueColor,
                ),
                (tmt_cli_style::Base::Tmt, tmt_cli_style::Depth::None),
            ] {
                for selected_squad in [false, true] {
                    for focus in [0, 1] {
                        let look = crate::look::Look {
                            theme: tmt_cli_style::Theme::new(base),
                            depth,
                        };
                        let mut app = board();
                        disable_motion(&mut app);
                        crate::board::conversation_checklist::tests::admit_empty(&mut app);
                        app.view.as_mut().unwrap().look = look;
                        let snapshot =
                            &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
                        snapshot.squad_looks.clear();
                        snapshot.roster.members.get_mut(MEMBER).unwrap().state =
                            Some("blocked".into());
                        snapshot.roster.squads[0]
                            .member_states
                            .get_mut(MEMBER)
                            .unwrap()
                            .state = Some("blocked".into());
                        let member = OpsTarget::Member {
                            room_id: Some(ROOM.into()),
                            identity_id: MEMBER.into(),
                        };
                        snapshot.rows.get_mut(&member).unwrap()["state"] = json!("blocked");
                        snapshot.shell_counts = snapshot.roster.shell_counts();
                        if selected_squad {
                            app.workspace.selected = Some(OpsTarget::Squad(ROOM.into()));
                        }
                        app.focus = focus;
                        app.workspace_reconcile();
                        let mut terminal = Terminal::new(TestBackend::new(width, height)).unwrap();
                        terminal
                            .draw(|frame| crate::board::view::render(frame, &app))
                            .unwrap();
                        let buffer = terminal.backend().buffer();
                        let lines: Vec<String> = buffer
                            .content
                            .chunks(usize::from(width))
                            .map(|row| row.iter().map(|cell| cell.symbol()).collect())
                            .collect();
                        if app.scrolls.visible(Pane::Rows) {
                            assert!(
                                lines.iter().any(|line| line.contains("SQUAD / AGENT")),
                                "{width}x{height}: {lines:?}"
                            );
                            let selected_hit = app
                                .hits
                                .borrow()
                                .iter()
                                .find(|hit| {
                                    hit.row().is_some_and(|index| {
                                        Some(&app.workspace_rows()[index].target)
                                            == app.workspace.selected.as_ref()
                                    })
                                })
                                .copied()
                                .unwrap();
                            let text = (selected_hit.x..selected_hit.x + selected_hit.width)
                                .map(|x| buffer[(x, selected_hit.y)].symbol())
                                .collect::<String>();
                            assert!(
                                text.contains(if selected_squad {
                                    "▾ product"
                                } else {
                                    "└ worker"
                                }),
                                "{width}x{height}: {text}"
                            );
                        } else {
                            assert!(
                                lines.iter().any(|line| line.contains(if selected_squad {
                                    "── Board "
                                } else {
                                    "Measure"
                                })),
                                "{width}x{height}: {lines:?}"
                            );
                            assert!(app.hits.borrow().iter().all(|hit| hit.row().is_none()));
                        }
                        let selected = app.workspace.selected.clone();
                        assert_eq!(app.workspace_selection_state(), SelectionState::Visible);
                        assert!(
                            app.hits
                                .borrow()
                                .iter()
                                .filter_map(Hit::row)
                                .all(|index| index < app.workspace_rows().len())
                        );
                        for hit in app.cron_scope_hits.borrow().iter() {
                            assert_eq!(hit.area.intersection(buffer.area), hit.area);
                        }
                        if !selected_squad && focus == 0 {
                            let hit = app
                                .hits
                                .borrow()
                                .iter()
                                .find(|hit| {
                                    hit.row().is_some_and(|index| {
                                        app.workspace_rows()[index].target == member
                                    })
                                })
                                .cloned()
                                .unwrap();
                            // Core's activity words stay neutral; the blocked task
                            // text right after them carries the attention colour.
                            let row_text = (hit.x..hit.x + hit.width)
                                .map(|x| buffer[(x, hit.y)].symbol())
                                .collect::<String>();
                            // The task may be whole or clipped with an ellipsis.
                            let after = row_text
                                .split_once("● working")
                                .map_or("", |(_, after)| after);
                            let task = if after.starts_with(" · blocked") {
                                " · blocked".chars().count()
                            } else if after.starts_with(" · b") {
                                after.chars().take_while(|c| *c != '…').count() + 1
                            } else {
                                0
                            } as u16;
                            let hint =
                                open_hint_cells(buffer, Rect::new(hit.x, hit.y, hit.width, 1));
                            for x in hit.x..hit.x + hit.width {
                                let cell = &buffer[(x, hit.y)];
                                if let Some(area) = hint.as_ref().filter(|area| area.contains(&x)) {
                                    assert_open_hint_cell(cell, look, x - area.start);
                                    continue;
                                }
                                // The first state area on the row holds the activity words.
                                let in_task = app
                                    .selection_ink_regions
                                    .borrow()
                                    .iter()
                                    .find(|area| area.y == hit.y)
                                    .is_some_and(|area| {
                                        (area.right()..area.right() + task).contains(&x)
                                    });
                                if depth != tmt_cli_style::Depth::None {
                                    assert_eq!(cell.bg, look.selection().bg.unwrap());
                                    assert_eq!(
                                        cell.fg,
                                        look.role(if in_task {
                                            tmt_cli_style::Role::Blocked
                                        } else if cell.symbol() == "●" {
                                            tmt_cli_style::Role::Working
                                        } else {
                                            tmt_cli_style::Role::Text
                                        })
                                        .fg
                                        .unwrap_or(Color::Reset),
                                        "{width}x{height} x{x}"
                                    );
                                } else {
                                    assert!(cell.modifier.contains(Modifier::REVERSED));
                                }
                            }
                        }
                        if capture_path.is_some() {
                            captures.push(json!({"width":width,"height":height,"base":format!("{base:?}"),"depth":format!("{depth:?}"),"squad":selected_squad,"focus":focus,
                            "lines":lines,"cells":buffer.content.iter().map(|cell|json!({"symbol":cell.symbol(),"fg":format!("{:?}",cell.fg),"bg":format!("{:?}",cell.bg),"modifier":format!("{:?}",cell.modifier)})).collect::<Vec<_>>(),
                            "hits":format!("{:?}",app.hits.borrow()),"timerHits":app.cron_scope_hits.borrow().iter().map(|hit|json!({"area":format!("{:?}",hit.area),"target":format!("{:?}",hit.target),"room":hit.room,"owner":hit.owner})).collect::<Vec<_>>(),"selected":format!("{selected:?}")}));
                        }
                    }
                }
            }
        }
    }
    if let Some(path) = capture_path {
        assert_eq!(captures.len(), 108);
        std::fs::write(path, serde_json::to_vec(&captures).unwrap()).unwrap();
    }
}

#[test]
fn agents_list_has_no_filter_chips_or_default_cycle_key() {
    let mut app = board();
    let selected = app.workspace.selected.clone();
    paint(&app, 160, 44);
    assert!(!paint(&app, 160, 44).join("\n").contains("Pinned"));
    assert_eq!(key(&mut app, KeyCode::Char('f')), Effect::None);
    assert_eq!(app.workspace.selected, selected);
}

#[test]
fn agents_wide_table_uses_hour_readings_once_and_marks_missing_members() {
    crate::status::with_now_ms(1_791_600_000_000, || {
        let mut app = crate::board::home::tests::oracle::metered(crate::look::Look::default());
        app.shell.tab = OpsTab::Agents;
        app.workspace.selected = Some(OpsTarget::Squad(ROOM.into()));
        let reading = app.overview_member_usage(MEMBER).unwrap();
        for missing in [false, true] {
            let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
            snapshot.preferences.layout = crate::config::OpsLayout::Stack;
            snapshot.roster.squads[0].members.push(MEMBER.into());
            if missing {
                snapshot.roster.squads[0]
                    .members
                    .push("missing-observation".into());
            }
            app.workspace_reconcile();
            let mut terminal = Terminal::new(TestBackend::new(160, 44)).unwrap();
            terminal
                .draw(|frame| crate::board::view::render(frame, &app))
                .unwrap();
            let row = app
                .hits
                .borrow()
                .iter()
                .find(|hit| {
                    hit.row().is_some_and(|index| {
                        app.workspace_rows()[index].target == OpsTarget::Squad(ROOM.into())
                    })
                })
                .copied()
                .unwrap();
            let slots = app
                .agents_layout
                .borrow_mut()
                .slots(Rect::new(0, row.y, 160, 1));
            let (field, expected) = (
                crate::board::workspace::columns::AgentsField::Tokens,
                format!(
                    "{}{}",
                    if missing || reading.partial { "~" } else { "" },
                    crate::source::tokens(reading.tokens)
                ),
            );
            {
                let slot = slots
                    .iter()
                    .find(|(candidate, _)| *candidate == field)
                    .unwrap()
                    .1;
                let shown = (slot.x..slot.right())
                    .map(|x| terminal.backend().buffer()[(x, row.y)].symbol())
                    .collect::<String>();
                assert_eq!(shown.trim(), expected);
            }
        }
    });
}

#[test]
fn roster_preview_click_selects_the_exact_membership_and_invalidates_old_hits() {
    let mut app = board();
    let member = app.workspace.selected.clone().unwrap();
    app.workspace.selected = Some(OpsTarget::Squad(ROOM.into()));
    app.workspace_reconcile();
    paint(&app, 160, 44);
    let area = app
        .workspace_action_hits
        .borrow()
        .iter()
        .find(|(_, _, choice)| *choice == Choice::WorkspaceTarget(member.clone()))
        .unwrap()
        .0;
    assert_eq!(
        app.mouse(
            MouseEvent {
                kind: MouseEventKind::Down(MouseButton::Left),
                column: area.right() - 1,
                row: area.y,
                modifiers: KeyModifiers::NONE
            },
            Instant::now()
        ),
        Effect::None
    );
    assert_eq!(app.workspace.selected, Some(member));
    assert_eq!(app.focused_pane(), Some(Pane::Rows));
    assert!(app.workspace_action_hits.borrow().is_empty());
    assert!(app.selection_ink_regions.borrow().is_empty());
}

#[test]
fn only_a_blocked_task_is_red_while_activity_words_are_neutral() {
    use tmt_cli_style::{Base, Depth, Role, Theme};
    let mut shown_tasks = 0;
    for base in [Base::Tmt, Base::TmtLight] {
        let look = crate::look::Look {
            theme: Theme::new(base),
            depth: Depth::TrueColor,
        };
        // The task state follows core's activity words. Only a blocked task is
        // red; a waiting task is muted, because only the glyph carries orange.
        // A task named like the activity is omitted.
        for (state, role) in [
            ("working", None),
            ("idle", Some(Role::Muted)),
            ("offline", Some(Role::Muted)),
            ("waiting", Some(Role::Muted)),
            ("blocked", Some(Role::Blocked)),
        ] {
            for selected in [false, true] {
                let mut app = board();
                disable_motion(&mut app);
                crate::board::conversation_checklist::tests::admit_empty(&mut app);
                app.view.as_mut().unwrap().look = look;
                let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
                snapshot.squad_looks.clear();
                snapshot.roster.members.get_mut(MEMBER).unwrap().state = Some(state.into());
                snapshot.roster.squads[0]
                    .member_states
                    .get_mut(MEMBER)
                    .unwrap()
                    .state = Some(state.into());
                let target = OpsTarget::Member {
                    room_id: Some(ROOM.into()),
                    identity_id: MEMBER.into(),
                };
                snapshot.rows.get_mut(&target).unwrap()["state"] = json!(state);
                assert!(
                    snapshot.rows[&target]["colors"]["state"].is_null(),
                    "fixture has no authored state token"
                );
                if !selected {
                    app.workspace.selected = Some(OpsTarget::Squad(ROOM.into()));
                }
                app.workspace_reconcile();
                let mut terminal = Terminal::new(TestBackend::new(160, 44)).unwrap();
                terminal
                    .draw(|frame| crate::board::view::render(frame, &app))
                    .unwrap();
                let hit = app
                    .hits
                    .borrow()
                    .iter()
                    .find(|hit| {
                        hit.row()
                            .is_some_and(|index| app.workspace_rows()[index].target == target)
                    })
                    .copied()
                    .unwrap();
                let state_area = app
                    .selection_ink_regions
                    .borrow()
                    .iter()
                    .find(|area| area.y == hit.y)
                    .copied()
                    .unwrap();
                let painted_state = (state_area.x..state_area.right())
                    .map(|x| terminal.backend().buffer()[(x, hit.y)].symbol())
                    .collect::<String>();
                assert_eq!(painted_state, "● working", "core activity leads the cell");
                let painted_row = (hit.x..hit.x + hit.width)
                    .map(|x| terminal.backend().buffer()[(x, hit.y)].symbol())
                    .collect::<String>();
                assert!(painted_row.contains("worker"));
                // A cell too narrow for the whole task drops it; it is never painted for "working".
                let rows = app.workspace_rows();
                let row = rows.iter().find(|row| row.target == target).unwrap();
                let label = app.activity_label(row).unwrap();
                let wide =
                    crate::board::workspace::columns::activity_projection(&app, row, &label, 40);
                if let Some(expected) = role {
                    let task = wide
                        .task
                        .as_ref()
                        .expect("the whole task fits the wide state cell");
                    assert_eq!(task.role.0, expected);
                    shown_tasks += 1;
                } else {
                    assert!(wide.task.is_none(), "a repeated activity word is omitted");
                }
                let tail = "";
                assert!(
                    painted_row.contains(&format!("● working{tail}")),
                    "{painted_row}"
                );
                assert!(!painted_row.contains("· working"));
                let task = tail.chars().count() as u16;
                for x in state_area.x..state_area.right() + task {
                    let cell = &terminal.backend().buffer()[(x, hit.y)];
                    if cell.symbol().trim().is_empty() {
                        continue;
                    }
                    let in_task = x >= state_area.right();
                    let expected = match role {
                        Some(role) if in_task => role,
                        _ if cell.symbol() == "●" => Role::Working,
                        _ => Role::Text,
                    };
                    assert_eq!(
                        cell.fg,
                        look.role(expected).fg.unwrap(),
                        "{base:?}/{role:?}/selected={selected} x{x}"
                    );
                }
            }
        }
    }
    assert!(shown_tasks > 0, "some frame shows the task text");
}

#[test]
fn confirmed_hide_moves_only_its_visible_squad_and_keeps_global_attention() {
    let mut app = board();
    app.workspace.selected = Some(OpsTarget::Squad(ROOM.into()));
    app.workspace_reconcile();
    let old = app.workspace_snapshot().unwrap().preferences.clone();
    let global = app.workspace_snapshot().unwrap().shell_counts.clone();
    let effect = app.workspace_action(OpsUiAction::HideSquad);
    let Effect::Act(Request::WorkspacePreferences { expected, next, .. }) = effect else {
        panic!("Hide must use the existing preference effect");
    };
    assert_eq!(expected, old);
    assert_eq!(
        app.workspace_snapshot().unwrap().preferences,
        old,
        "no optimistic save"
    );
    assert_eq!(app.workspace.selected, Some(OpsTarget::Squad(ROOM.into())));
    app.finished(Err("stale file".into()));
    assert_eq!(app.workspace_snapshot().unwrap().preferences, old);
    assert_eq!(app.workspace.selected, Some(OpsTarget::Squad(ROOM.into())));
    app.finished_workspace_preferences(next, "Saved".into());
    // The hidden squad's selection follows it into the folded Hidden group.
    assert_eq!(app.workspace.selected, Some(OpsTarget::Hidden));
    assert_eq!(app.workspace_snapshot().unwrap().hidden_count, 1);
    assert_eq!(app.workspace_snapshot().unwrap().shell_counts, global);
    assert_eq!(app.workspace_rows().len(), 2);
    app.shell.tab = OpsTab::Agents;

    app.workspace_reconcile();
    assert!(
        app.workspace_rows()
            .iter()
            .all(|row| !matches!(row.target, OpsTarget::Member { .. }))
    );
    assert_eq!(
        crate::board::overview::monitor::scene(&app, app.workspace_snapshot().unwrap())
            .summary
            .total,
        0
    );
    app.workspace_action(OpsUiAction::RevealHidden);
    assert_eq!(
        crate::board::overview::monitor::scene(&app, app.workspace_snapshot().unwrap())
            .summary
            .total,
        1
    );
    assert!(
        app.workspace_snapshot()
            .unwrap()
            .preferences
            .hidden
            .contains(ROOM)
    );
}

#[test]
fn scoped_hidden_squad_is_visible_and_escape_clear_is_carried_across_reload() {
    let mut app = board();
    let mut preferences = app.workspace_snapshot().unwrap().preferences.clone();
    preferences.hidden.insert(ROOM.into());
    app.finished_workspace_preferences(preferences, "Saved".into());
    app.workspace.visibility.scope = vec![ROOM.into()];
    app.workspace_startup = Some(crate::board::app::WorkspaceStartup {
        room_id: Some(ROOM.into()),
        tab: None,
    });
    app.workspace_reconcile();
    assert_eq!(app.workspace.selected, Some(OpsTarget::Squad(ROOM.into())));
    assert!(
        !app.workspace_rows()
            .iter()
            .any(|row| row.target == OpsTarget::Pool)
    );
    let scope = app.resume().unwrap();
    assert_eq!(scope.visibility.scope, vec![ROOM.to_owned()]);
    app.key(KeyEvent::new(KeyCode::Esc, KeyModifiers::NONE));
    assert!(app.workspace.visibility.scope.is_empty());
    assert_eq!(
        app.workspace.selected,
        Some(OpsTarget::Squad(ROOM.into())),
        "clear has no neighbor recipient authority"
    );
    assert!(!app.workspace_selection_visible());
    app.search = "pool".into();
    app.workspace_reconcile();
    let expected_rows: Vec<_> = app
        .workspace_rows()
        .iter()
        .map(|row| row.target.clone())
        .collect();
    assert!(expected_rows.contains(&OpsTarget::Pool));
    let cleared = app.resume().unwrap();
    let mut reloaded = board();
    reloaded.workspace_startup = Some(crate::board::app::WorkspaceStartup {
        room_id: Some(ROOM.into()),
        tab: None,
    });
    reloaded.workspace.visibility.scope = vec![ROOM.into()];
    reloaded.carry(cleared);
    reloaded.restore_pending();
    reloaded.workspace_reconcile();
    assert!(reloaded.workspace.visibility.scope.is_empty());
    assert!(reloaded.workspace_startup.is_none());
    assert_eq!(reloaded.search, "pool");
    assert_eq!(
        reloaded
            .workspace_rows()
            .iter()
            .map(|row| row.target.clone())
            .collect::<Vec<_>>(),
        expected_rows
    );
}

#[test]
fn scope_escape_respects_search_overlay_editor_and_authored_binding() {
    let mut app = board();
    app.workspace.visibility.scope = vec![ROOM.into()];
    app.searching = true;
    app.search = "worker".into();
    app.key(KeyEvent::new(KeyCode::Esc, KeyModifiers::NONE));
    assert!(!app.searching);
    assert_eq!(app.workspace.visibility.scope, vec![ROOM.to_owned()]);
    app.help = true;
    app.key(KeyEvent::new(KeyCode::Esc, KeyModifiers::NONE));
    assert!(!app.help);
    assert_eq!(app.workspace.visibility.scope, vec![ROOM.to_owned()]);
    app.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE));
    assert!(app.input.is_some());
    app.key(KeyEvent::new(KeyCode::Esc, KeyModifiers::NONE));
    assert!(app.input.is_none());
    assert_eq!(app.workspace.visibility.scope, vec![ROOM.to_owned()]);
    let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
    snapshot
        .keys
        .get_mut(&OpsKeyScope::Member)
        .unwrap()
        .insert("esc".into(), Action::parse("help").unwrap());
    app.key(KeyEvent::new(KeyCode::Esc, KeyModifiers::NONE));
    assert!(app.help);
    assert_eq!(app.workspace.visibility.scope, vec![ROOM.to_owned()]);
}

#[test]
fn show_is_a_saved_removal_and_common_pool_has_no_hide_action() {
    let mut app = board();
    app.workspace.selected = Some(OpsTarget::Squad(ROOM.into()));
    app.workspace.visibility.reveal_hidden = true;
    let mut preferences = app.workspace_snapshot().unwrap().preferences.clone();
    preferences.hidden.insert(ROOM.into());
    app.finished_workspace_preferences(preferences, "Saved".into());
    let Effect::Act(Request::WorkspacePreferences { next, .. }) =
        app.workspace_action(OpsUiAction::ShowSquad)
    else {
        panic!("Show must save");
    };
    assert!(next.hidden.is_empty());
    app.workspace.selected = Some(OpsTarget::Pool);
    app.workspace_reconcile();
    assert!(!app.workspace_bindings().values().any(|action| matches!(
        action.verb,
        Verb::Ui(OpsUiAction::HideSquad | OpsUiAction::ShowSquad)
    )));
    assert_eq!(app.workspace_action(OpsUiAction::HideSquad), Effect::None);
    assert!(
        app.notice
            .as_deref()
            .unwrap()
            .contains("Common pool cannot be hidden")
    );
}

#[test]
fn visibility_capture_matrix_keeps_shell_global_and_views_scoped() {
    let output = std::env::var("TMT_VISIBILITY_CAPTURE").ok();
    let mut captures = Vec::new();
    for (width, height) in [(160, 44), (100, 24), (60, 24)] {
        for (base, depth) in [
            (tmt_cli_style::Base::Tmt, tmt_cli_style::Depth::TrueColor),
            (
                tmt_cli_style::Base::TmtLight,
                tmt_cli_style::Depth::TrueColor,
            ),
            (tmt_cli_style::Base::Tmt, tmt_cli_style::Depth::None),
        ] {
            {
                for mode in ["hidden", "scoped", "revealed"] {
                    let mut app = populated_board(2, 4);
                    let view = app.view.as_mut().unwrap();
                    view.look = crate::look::Look {
                        theme: tmt_cli_style::Theme::new(base),
                        depth,
                    };
                    let snapshot = &mut view.home.as_mut().unwrap().workspace;
                    snapshot.squad_looks.clear();
                    let hidden = snapshot.roster.squads[0].room_id.clone();
                    let other = snapshot.roster.squads[1].room_id.clone();
                    let mut preferences = snapshot.preferences.clone();
                    preferences.hidden.insert(hidden.clone());
                    // Deleted rooms remain in config but never inflate Hidden:N.
                    preferences
                        .hidden
                        .insert("99999999-9999-4999-8999-999999999999".into());
                    snapshot.set_preferences(preferences);
                    snapshot.shell_counts = snapshot.roster.shell_counts();
                    let global = snapshot.shell_counts.clone();
                    assert_eq!(global.blocked, 1);
                    app.workspace.visibility.scope = if mode == "scoped" {
                        vec![hidden.clone()]
                    } else {
                        vec![]
                    };
                    app.workspace.visibility.reveal_hidden = mode == "revealed";
                    app.workspace.selected = Some(OpsTarget::Squad(if mode == "scoped" {
                        hidden
                    } else {
                        other
                    }));
                    app.shell.tab = OpsTab::Agents;
                    app.workspace_reconcile();
                    let mut terminal = Terminal::new(TestBackend::new(width, height)).unwrap();
                    terminal
                        .draw(|frame| crate::board::view::render(frame, &app))
                        .unwrap();
                    let buffer = terminal.backend().buffer();
                    let lines = buffer
                        .content
                        .chunks(usize::from(width))
                        .map(|row| row.iter().map(|cell| cell.symbol()).collect::<String>())
                        .collect::<Vec<_>>();
                    let text = lines.join("\n");
                    // No band: the scope is a tab-strip chip and hidden squads are
                    // the Hidden group closing the Squads list.
                    assert!(!text.contains("Hidden:") && !text.contains("Esc clears"));
                    // The chip shows at every width; the shorter frames may scroll the
                    // group row out of view.
                    if mode == "scoped" {
                        let chip = "Scope: squad-00";
                        assert!(text.contains(chip), "{width} {mode} {text}");
                    }
                    let all = width == 160;
                    if all && mode == "hidden" {
                        let (y, line) = lines
                            .iter()
                            .enumerate()
                            .find(|(_, line)| line.contains("Hidden · 1 squad · ✕ 1 blocked"))
                            .unwrap_or_else(|| panic!("{width} {mode} {text}"));
                        let x = line.chars().position(|c| c == '✕').unwrap() as u16;
                        assert_eq!(
                            buffer[(x, y as u16)].fg,
                            app.look()
                                .role(tmt_cli_style::Role::Blocked)
                                .fg
                                .unwrap_or(ratatui::style::Color::Reset)
                        );
                    }
                    if all && mode == "revealed" {
                        let group = lines
                            .iter()
                            .find(|line| line.contains("Hidden · 1 squad"))
                            .unwrap_or_else(|| panic!("{width} {mode} {text}"));
                        assert!(
                            !group.contains("blocked"),
                            "unfolded, the squad shows its own state"
                        );
                    }
                    let rows = app.workspace_rows();
                    if mode == "hidden" {
                        assert!(rows.iter().all(|row| !matches!(&row.target,OpsTarget::Squad(id) if id.ends_with("000000000000"))));
                    }
                    {
                        assert!(text.contains(if mode == "revealed" {
                            "2 squads ·"
                        } else {
                            "1 squad ·"
                        }));
                        if mode == "scoped" {
                            assert!(!text.contains("+ Common pool"));
                        }
                    }
                    {
                        let scene = crate::board::overview::monitor::scene(
                            &app,
                            app.workspace_snapshot().unwrap(),
                        );
                        assert_eq!(scene.summary.total, if mode == "revealed" { 4 } else { 2 });
                        let snapshot = app.workspace_snapshot().unwrap();
                        assert_eq!(
                            snapshot
                                .roster
                                .squads
                                .iter()
                                .filter(|squad| app
                                    .workspace
                                    .visibility
                                    .shows_squad(&squad.room_id, &snapshot.preferences))
                                .count(),
                            if mode == "revealed" { 2 } else { 1 }
                        );
                    }
                    assert_eq!(app.workspace_snapshot().unwrap().shell_counts, global);
                    let before = app.workspace.selected.clone();
                    let control = app.workspace_strip_hits.borrow().iter().find(|(_,choice)| matches!(choice,Choice::Action(action) if matches!(action.verb,Verb::Ui(OpsUiAction::ClearScope | OpsUiAction::RevealHidden)))).cloned();
                    // Only the scope chip's × is a strip control; the group is a row.
                    assert_eq!(control.is_some(), mode == "scoped", "{width} {mode}");
                    captures.push(json!({"width":width,"height":height,"base":format!("{base:?}"),"depth":format!("{depth:?}"),"tab":format!("{:?}", OpsTab::Agents),"filter":"squads","mode":mode,"lines":lines,
                        "cells":buffer.content.iter().map(|cell|json!({"symbol":cell.symbol(),"fg":format!("{:?}",cell.fg),"bg":format!("{:?}",cell.bg),"modifier":format!("{:?}",cell.modifier)})).collect::<Vec<_>>(),
                        "selected":format!("{before:?}"),"hits":format!("{:?}",app.hits.borrow())}));
                    if let Some((area, choice)) = control {
                        let _ = choice;
                        app.mouse(
                            MouseEvent {
                                kind: MouseEventKind::Down(MouseButton::Left),
                                column: area.x,
                                row: area.y,
                                modifiers: KeyModifiers::NONE,
                            },
                            std::time::Instant::now(),
                        );
                        assert_eq!(app.workspace.selected, before);
                        assert!(
                            app.workspace_strip_hits.borrow().is_empty(),
                            "old geometry invalidated"
                        );
                        terminal
                            .draw(|frame| crate::board::view::render(frame, &app))
                            .unwrap();
                        assert!(!area.is_empty());
                    }
                }
            }
        }
    }
    assert_eq!(captures.len(), 27);
    if let Some(output) = output {
        std::fs::write(output, serde_json::to_vec(&captures).unwrap()).unwrap();
    }
}

#[test]
fn scope_chip_admits_whole_names_then_a_count_and_neutralizes_untrusted_roster_names() {
    let mut app = populated_board(3, 3);
    let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
    let names = [
        "alpha-long-squad-name-one",
        "bravo-long-squad-name-two",
        "charlie-long-squad-three",
    ];
    for (squad, name) in snapshot.roster.squads.iter_mut().zip(names) {
        squad.name = name.into();
    }
    let ids: Vec<_> = snapshot
        .roster
        .squads
        .iter()
        .map(|squad| squad.room_id.clone())
        .collect();
    let text = |app: &App, width: u16| {
        let mut terminal = Terminal::new(TestBackend::new(width, 24)).unwrap();
        terminal
            .draw(|frame| crate::board::view::render(frame, app))
            .unwrap();
        let buffer = terminal.backend().buffer();
        (0..24)
            .map(|y| {
                (0..width)
                    .map(|x| buffer[(x, y)].symbol())
                    .collect::<String>()
            })
            .collect::<Vec<_>>()
            .join("\n")
    };
    app.workspace.visibility.scope = vec![ids[2].clone()];
    assert!(text(&app, 160).contains("Scope: charlie-long-squad-three ×"));
    // More squads read as `+N`; the other names never show.
    app.workspace.visibility.scope = vec![ids[2].clone(), ids[0].clone(), ids[1].clone()];
    let wide = text(&app, 160);
    assert!(
        wide.contains("Scope: charlie-long-squad-three +2 ×"),
        "{wide}"
    );
    assert!(!wide.contains("Scope: alpha") && !wide.contains("Scope: bravo"));
    // Where the whole name does not fit after the tabs, the chip counts instead of cutting.
    let middle = text(&app, 64);
    assert!(middle.contains("Scope: 3 squads ×"), "{middle}");
    assert!(!middle.contains("Scope: charlie"));
    // The bare count remains visible when the strip cannot fit the long label.
    let narrow = text(&app, 45);
    assert!(narrow.contains("Scope 3 ×"), "{narrow}");
    assert!(!narrow.contains("Scope: "));
    app.workspace.visibility.scope = vec![ids[2].clone()];
    let single = text(&app, 45);
    assert!(single.contains("Scope 1 ×"), "{single}");
    app.workspace.visibility.scope = vec![ids[2].clone()];
    app.view
        .as_mut()
        .unwrap()
        .home
        .as_mut()
        .unwrap()
        .workspace
        .roster
        .squads[2]
        .name = "safe\u{1b}]52;c;secret\u{7}\u{202e}name".into();
    let line = text(&app, 160);
    assert!(line.contains("Scope: safename ×"));
    assert!(!line.contains("secret"));
    assert!(!line.contains('\u{1b}'));
    assert!(!line.contains('\u{202e}'));
}

#[test]
fn the_scope_chip_clears_with_its_cross_or_esc() {
    let mut app = board();
    app.workspace.visibility.scope = vec![ROOM.into()];
    let mut terminal = Terminal::new(TestBackend::new(160, 24)).unwrap();
    terminal
        .draw(|frame| crate::board::view::render(frame, &app))
        .unwrap();
    let cross = app
        .workspace_strip_hits
        .borrow()
        .iter()
        .find(|(_, choice)| matches!(choice, Choice::Action(action) if matches!(action.verb, Verb::Ui(OpsUiAction::ClearScope))))
        .map(|(area, _)| *area)
        .expect("the chip's × is a control");
    assert_eq!(
        terminal.backend().buffer()[(cross.x, cross.y)].symbol(),
        "×"
    );
    app.mouse(
        MouseEvent {
            kind: MouseEventKind::Down(MouseButton::Left),
            column: cross.x,
            row: cross.y,
            modifiers: KeyModifiers::NONE,
        },
        std::time::Instant::now(),
    );
    assert!(app.workspace.visibility.scope.is_empty());
    app.workspace.visibility.scope = vec![ROOM.into()];
    key(&mut app, KeyCode::Esc);
    assert!(app.workspace.visibility.scope.is_empty());
}

#[test]
fn cold_view_hints_cannot_set_or_clear_session_visibility() {
    let hint = crate::board::view_state::ViewState {
        controls: None,
        scrolls: Vec::new(),
        shell: OpsTab::Activity,
        expanded: Default::default(),
        pool_expanded: true,
        selected: Some(OpsTarget::Pool),
    };
    for explicit in [false, true] {
        let mut app = board();
        app.workspace.visibility.scope = vec![ROOM.into()];
        app.workspace.visibility.reveal_hidden = true;
        let visibility = app.workspace.visibility.clone();
        app.carry_view_hint(&hint, explicit);
        assert_eq!(app.workspace.visibility, visibility);
    }
}

#[test]
fn h_and_the_arrows_fold_the_hidden_group_and_a_folded_selection_moves_to_it() {
    let mut app = board();
    let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
    let mut preferences = snapshot.preferences.clone();
    preferences.hidden.insert(ROOM.into());
    snapshot.set_preferences(preferences);
    app.workspace_reconcile();
    let targets = |app: &App| {
        app.workspace_rows()
            .iter()
            .map(|row| row.target.clone())
            .collect::<Vec<_>>()
    };
    assert_eq!(targets(&app).last(), Some(&OpsTarget::Hidden));
    let squad = OpsTarget::Squad(ROOM.into());
    assert!(!targets(&app).contains(&squad));
    // h unfolds the group and selects it; the hidden squad follows one level in.
    key(&mut app, KeyCode::Char('h'));
    assert_eq!(app.workspace.selected, Some(OpsTarget::Hidden));
    assert!(app.workspace.visibility.reveal_hidden);
    assert!(targets(&app).contains(&squad));
    app.workspace.selected = Some(squad.clone());
    // h again folds it, and the selection inside moves to the group row.
    key(&mut app, KeyCode::Char('h'));
    assert!(!app.workspace.visibility.reveal_hidden);
    assert_eq!(app.workspace.selected, Some(OpsTarget::Hidden));
    // On the group row, Right unfolds and Left folds, like any group.
    key(&mut app, KeyCode::Right);
    assert!(app.workspace.visibility.reveal_hidden);
    key(&mut app, KeyCode::Right);
    assert!(app.workspace.visibility.reveal_hidden, "Right never folds");
    key(&mut app, KeyCode::Left);
    assert!(!app.workspace.visibility.reveal_hidden);
    // The group is no recipient: Enter folds, and nothing composes to it.
    key(&mut app, KeyCode::Enter);
    assert!(app.workspace.visibility.reveal_hidden);
    assert!(app.input.is_none());
}

#[test]
fn hidden_group_reports_blocked_agents_only_while_folded() {
    let mut app = board();
    app.shell.tab = OpsTab::Agents;
    let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
    snapshot.roster.members.get_mut(MEMBER).unwrap().waiting = true;
    snapshot.roster.members.get_mut(MEMBER).unwrap().state = Some("blocked".into());
    let mut preferences = snapshot.preferences.clone();
    preferences.hidden.insert(ROOM.into());
    snapshot.set_preferences(preferences.clone());
    let paint = |app: &App| {
        let mut terminal = Terminal::new(TestBackend::new(60, 24)).unwrap();
        terminal
            .draw(|frame| crate::board::view::render(frame, app))
            .unwrap();
        let buffer = terminal.backend().buffer();
        (0..24)
            .map(|y| (0..60).map(|x| buffer[(x, y)].symbol()).collect::<String>())
            .find(|line| line.contains("Hidden ·"))
            .unwrap_or_default()
    };
    assert!(paint(&app).contains("▸ Hidden · 1 squad · ✕ 1 blocked"));
    app.workspace.visibility.reveal_hidden = true;
    let line = paint(&app);
    assert!(line.contains("▾ Hidden · 1 squad"));
    assert!(!line.contains("blocked"));
    assert!(!line.contains("need you"));
    app.workspace.visibility.reveal_hidden = false;
    let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
    snapshot.roster.members.get_mut(MEMBER).unwrap().waiting = false;
    snapshot.roster.members.get_mut(MEMBER).unwrap().state = Some("working".into());
    snapshot.set_preferences(preferences);
    let line = paint(&app);
    assert!(line.contains("▸ Hidden · 1 squad"));
    assert!(!line.contains("blocked"));
    assert!(!line.contains("need you"));
}

#[test]
fn nondefault_layer_caption_changes_only_the_header_and_never_overlaps_attention() {
    for width in [160, 100, 60] {
        for base in ["tmt", "tmt-light"] {
            for depth in [tmt_cli_style::Depth::TrueColor, tmt_cli_style::Depth::None] {
                let look = crate::look::Look {
                    theme: tmt_cli_style::Theme::new(
                        tmt_cli_style::theme::Base::parse(base).unwrap(),
                    ),
                    depth,
                };
                let mut default = capture_case("agents", look);
                disable_motion(&mut default);
                crate::board::conversation_checklist::tests::admit_empty(&mut default);
                let mut named = capture_case("agents", look);
                disable_motion(&mut named);
                crate::board::conversation_checklist::tests::admit_empty(&mut named);
                named.view_layer = crate::board::ViewLayer::parse("popup").unwrap();
                let draw = |app: &App| {
                    let mut terminal = Terminal::new(TestBackend::new(width, 36)).unwrap();
                    terminal
                        .draw(|frame| crate::board::view::render(frame, app))
                        .unwrap();
                    terminal.backend().buffer().clone()
                };
                let ordinary = draw(&default);
                let popup = draw(&named);
                let line = |buffer: &ratatui::buffer::Buffer| {
                    buffer.content[..usize::from(width)]
                        .iter()
                        .map(|cell| cell.symbol())
                        .collect::<String>()
                };
                let shown = line(&popup);
                let layer = if width == 60 { "p…" } else { "popup" };
                assert!(
                    shown.contains(&format!("OPS / UI · {layer}")),
                    "{width}: {shown}"
                );
                assert!(
                    shown.contains("online")
                        && !shown.contains("todo")
                        && !shown.contains("blocked")
                );
                assert!(!line(&ordinary).contains("· popup"));
                assert_eq!(
                    &ordinary.content[usize::from(width)..],
                    &popup.content[usize::from(width)..]
                );
                named.view_layer = crate::board::ViewLayer::parse(&"x".repeat(32)).unwrap();
                let long = line(&draw(&named));
                assert!(
                    long.contains("online") && !long.contains("todo") && !long.contains("blocked")
                );
                if width >= 100 {
                    assert!(long.contains(&"x".repeat(32)));
                } else {
                    assert!(long.contains('…'));
                    assert!(!long.contains(&"x".repeat(32)));
                }
            }
        }
    }
}

#[test]
fn named_header_keeps_unknown_attention_before_the_long_layer_caption() {
    let app = capture_case("named-layer-long-partial", crate::look::Look::default());
    for width in [60, 100] {
        let line = paint(&app, width, 36)[0].clone();
        assert!(line.ends_with("✓ ≥1 online"), "{line}");
        assert!(
            !line.contains("todo") && !line.contains("blocked"),
            "{line}"
        );
        assert!(line.contains("OPS / UI · "), "{line}");
        if width == 60 {
            assert!(line.contains('…'), "{line}");
        } else {
            assert!(line.contains(&"x".repeat(32)), "{line}");
        }
    }
}

#[test]
fn overview_retains_supplier_values_without_recreating_the_removed_mode_cell() {
    let look = crate::look::Look {
        theme: tmt_cli_style::Theme::default(),
        depth: tmt_cli_style::Depth::TrueColor,
    };
    let mut app = supplied_label_fixture(look);

    app.overview_rows.borrow_mut().clear();
    app.workspace_reconcile();
    app.shell.tab = OpsTab::Agents;

    let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
    snapshot.roster.members.get_mut(MEMBER).unwrap().waiting = true;
    snapshot.roster.squads[0]
        .member_states
        .get_mut(MEMBER)
        .unwrap()
        .waiting = true;
    let target = app.workspace.selected.as_ref().unwrap().clone();
    snapshot.rows.get_mut(&target).unwrap()["pending"] = json!("Approve this change?");
    app.overview_rows.borrow_mut().clear();
    app.workspace_reconcile();
    for width in [100, 160] {
        let mut terminal = Terminal::new(TestBackend::new(width, 36)).unwrap();
        terminal
            .draw(|frame| {
                crate::board::view::prepare(&mut app, frame.area());
                crate::board::view::render(frame, &app);
            })
            .unwrap();
        let list = app
            .workspace_placement(app.conversation.borrow().area)
            .unwrap()
            .list
            .unwrap();
        assert!(
            app.chip_hits
                .borrow()
                .iter()
                .all(|(area, _)| area.intersection(list).is_empty()),
            "no retired table dropdown retains an authority"
        );
        assert!(
            crate::board::workspace::columns::member_digest_labels(&app.labels, MEMBER)
                .iter()
                .any(|label| label.text == "1 held")
        );
    }
}

#[test]
fn in_place_search_edits_retained_query_and_moves_rows_before_enter() {
    let mut app = board();
    key(&mut app, KeyCode::Char('/'));
    assert!(app.searching);
    let before = app.selected;
    assert!(before > 0, "fixture starts on a member after its ancestors");
    key(&mut app, KeyCode::Up);
    assert_eq!(app.selected, before - 1);
    key(&mut app, KeyCode::Down);
    assert_eq!(app.selected, before);
    for character in "worker".chars() {
        key(&mut app, KeyCode::Char(character));
    }
    assert_eq!(app.workspace.query, "worker");
    assert!(app.workspace_rows().iter().any(|row| row.title == "worker"));
    key(&mut app, KeyCode::Enter);
    assert!(!app.searching);
    assert_eq!(app.search, "worker");
    key(&mut app, KeyCode::Char('/'));
    assert!(app.searching);
    assert_eq!(
        app.search, "worker",
        "editing must retain the applied query"
    );
    key(&mut app, KeyCode::Esc);
    assert!(!app.searching && app.search.is_empty() && app.workspace.query.is_empty());
    key(&mut app, KeyCode::Char('/'));
    key(&mut app, KeyCode::Backspace);
    assert!(!app.searching);
    app.search = "worker".into();
    app.workspace_reconcile();
    key(&mut app, KeyCode::Esc);
    assert!(app.search.is_empty() && app.workspace.query.is_empty());
}

#[test]
fn search_follows_first_match_and_clearing_keeps_the_current_selection() {
    let tab = OpsTab::Agents;
    let mut app = populated_board(8, 28);
    app.shell.tab = tab;

    let original = OpsTarget::Squad(
        app.workspace_snapshot().unwrap().roster.squads[0]
            .room_id
            .clone(),
    );
    app.workspace.selected = Some(original.clone());
    app.workspace_reconcile();
    key(&mut app, KeyCode::Char('/'));
    app.paste("squad-07");
    let first = app.workspace_rows()[0].target.clone();
    assert_ne!(first, original);
    assert_eq!(
        app.workspace.selected,
        Some(first.clone()),
        "filter chooses the first visible match"
    );
    key(&mut app, KeyCode::Down);
    let matched = app.workspace.selected.clone();
    key(&mut app, KeyCode::Enter);
    assert!(!app.searching);
    key(&mut app, KeyCode::Char('/'));
    app.paste("-no-match");
    assert!(app.workspace_rows().is_empty());
    assert_eq!(
        app.workspace.selected, matched,
        "no match retains the previous pane target"
    );
    assert!(
        app.selected_row().is_none(),
        "no match grants no hidden-row action authority"
    );
    let lines = paint(&app, 148, 51);
    assert!(lines.iter().any(|line| line.contains("No matching")));
    assert!(
        !lines
            .iter()
            .any(|line| line.contains("Selected target is hidden"))
    );
    if let Some(OpsTarget::Member { .. }) = matched {
        let name = app.workspace_snapshot().unwrap().rows[app.workspace.selected.as_ref().unwrap()]
            ["name"]
            .as_str()
            .unwrap();
        assert!(
            lines.iter().any(|line| line.contains(&format!("{name}  "))),
            "the previous conversation remains painted"
        );
    } else {
        assert!(
            lines
                .iter()
                .any(|line| line.contains(if tab == OpsTab::Agents {
                    "── Board "
                } else {
                    "Roster preview"
                })),
            "the previous squad remains painted"
        );
    }
    assert!(
        app.workspace_action_hits.borrow().is_empty(),
        "retained pane is read-only"
    );
    assert!(app.conversation.borrow().header_hits.is_empty());
    assert!(
        app.hits.borrow().is_empty(),
        "an empty list has no invented row hit"
    );
    key(&mut app, KeyCode::Esc);
    assert!(app.search.is_empty());
    assert_eq!(app.workspace.selected, matched);
}

#[test]
fn empty_search_preview_still_respects_room_visibility_and_scope() {
    for restriction in ["hidden", "scope"] {
        let mut app = board();
        key(&mut app, KeyCode::Char('/'));
        app.paste("no-match");
        assert!(app.workspace_retained_search_target().is_some());
        match restriction {
            "hidden" => {
                app.view
                    .as_mut()
                    .unwrap()
                    .home
                    .as_mut()
                    .unwrap()
                    .workspace
                    .preferences
                    .hidden
                    .insert(ROOM.into());
            }
            "scope" => app.workspace.visibility.scope = vec!["another-room".into()],
            _ => unreachable!(),
        }
        app.workspace_reconcile();
        assert!(
            app.workspace_retained_search_target().is_none(),
            "{restriction}"
        );
        assert_eq!(app.workspace_selection_state(), SelectionState::Hidden);
        assert!(app.selected_row().is_none());
    }
}

#[test]
fn changing_a_query_restarts_at_the_first_match_but_arrows_keep_their_selection() {
    let mut app = populated_board(8, 28);
    app.shell.tab = OpsTab::Agents;
    key(&mut app, KeyCode::Char('/'));
    app.paste("squad-0");
    let first = app.workspace_rows()[0].target.clone();
    assert_eq!(app.workspace.selected, Some(first.clone()));
    key(&mut app, KeyCode::Down);
    let moved = app.workspace.selected.clone();
    assert_ne!(moved, Some(first.clone()));
    app.workspace_reconcile();
    assert_eq!(
        app.workspace.selected, moved,
        "ordinary reconciliation does not undo arrow movement"
    );
    key(&mut app, KeyCode::Char('0'));
    assert!(
        app.workspace_rows()
            .iter()
            .any(|row| Some(&row.target) == moved.as_ref())
    );
    assert_eq!(
        app.workspace.selected,
        Some(first),
        "an edited query starts at its first match even if the prior row still matches"
    );
}

#[test]
fn tree_search_selects_a_matching_member_not_its_context_squad() {
    let mut app = populated_board(8, 28);
    key(&mut app, KeyCode::Char('/'));
    app.paste("agent-00007");
    assert!(
        matches!(&app.workspace.selected, Some(OpsTarget::Member { identity_id, .. }) if app.workspace_rows().iter().any(|row| &row.target == app.workspace.selected.as_ref().unwrap() && row.title == "agent-00007" && !identity_id.is_empty()))
    );
    key(&mut app, KeyCode::Enter);
    let text = paint(&app, 160, 36).join("\n");
    assert!(text.contains("1 of 1"), "{text}");
}

#[test]
fn clearing_search_keeps_current_selection_when_the_previous_target_disappears() {
    let mut app = populated_board(8, 28);
    app.shell.tab = OpsTab::Agents;
    let original = OpsTarget::Squad(
        app.workspace_snapshot().unwrap().roster.squads[0]
            .room_id
            .clone(),
    );
    app.workspace.selected = Some(original.clone());
    app.workspace_reconcile();
    key(&mut app, KeyCode::Char('/'));
    app.paste("squad-07");
    let matched = app.workspace.selected.clone();
    let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
    snapshot
        .roster
        .squads
        .retain(|squad| OpsTarget::Squad(squad.room_id.clone()) != original);
    snapshot.rows.remove(&original);
    key(&mut app, KeyCode::Esc);
    assert_eq!(app.workspace.selected, matched);
    assert_ne!(app.workspace.selected, Some(original));
}

#[test]
fn empty_search_preview_does_not_assume_a_retained_member_payload_is_available() {
    for missing in [true, false] {
        let mut app = board();
        key(&mut app, KeyCode::Char('/'));
        app.paste("no-match");
        let target = app.workspace.selected.clone().unwrap();
        let rows = &mut app
            .view
            .as_mut()
            .unwrap()
            .home
            .as_mut()
            .unwrap()
            .workspace
            .rows;
        if missing {
            rows.remove(&target);
        } else {
            rows.get_mut(&target)
                .unwrap()
                .as_object_mut()
                .unwrap()
                .remove("id");
        }
        let lines = paint(&app, 148, 51);
        assert!(
            lines
                .iter()
                .any(|line| line.contains("Selected agent unavailable."))
        );
        assert_eq!(app.workspace.selected, Some(target));
        assert!(app.workspace_action_hits.borrow().is_empty());
        assert!(app.conversation.borrow().header_hits.is_empty());
    }
}

#[test]
fn transient_notice_expires_and_next_key_dismisses_without_changing_its_message_owner() {
    let mut app = board();
    app.finished(Err(format!("Could not show {MEMBER}")));
    assert_eq!(app.notice.as_deref(), Some("Could not show worker"));
    assert!(app.notice_clock.failed);
    key(&mut app, KeyCode::Char('?'));
    assert!(app.notice.is_none() && !app.notice_clock.failed);
    app.help = false;
    app.finished(Ok("Showing worker".into()));
    assert!(!app.notice_clock.failed);
    assert!(app.expire_notice(std::time::Instant::now() + std::time::Duration::from_secs(5)));
    assert!(app.notice.is_none());
}

#[test]
fn shared_search_field_pointer_activation_edits_without_retargeting_or_clearing() {
    let tab = OpsTab::Agents;
    let mut app = board();
    app.shell.tab = tab;
    app.search = "worker".into();
    app.workspace_reconcile();
    let selected = app.workspace.selected.clone();
    paint(&app, 160, 44);
    let area = app.workspace_strip_hits.borrow().iter().find_map(|(area, choice)| matches!(choice, Choice::Action(action) if action.verb == Verb::Ui(crate::action::OpsUiAction::Search)).then_some(*area)).expect("painted search field hit");
    assert_eq!(area.height, 1);
    app.mouse(
        MouseEvent {
            kind: MouseEventKind::Down(MouseButton::Left),
            column: area.x + 1,
            row: area.y,
            modifiers: KeyModifiers::NONE,
        },
        Instant::now(),
    );
    assert!(app.searching);
    assert_eq!(app.search, "worker");
    assert_eq!(app.workspace.selected, selected);
}

#[test]
fn clearing_search_keeps_exact_occurrence_and_reveals_it_in_the_full_list() {
    for tab in [OpsTab::Agents] {
        for clear in ["editing-esc", "committed-esc", "click"] {
            let mut app = populated_board(8, 56);
            app.shell.tab = tab;

            let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
            let id = "66666666-6666-4666-8666-000000000055";
            let duplicate_room = snapshot.roster.squads[6].room_id.clone();
            snapshot.roster.squads[6].members.push(id.into());
            snapshot.rows.insert(
                OpsTarget::Member {
                    room_id: Some(duplicate_room),
                    identity_id: id.into(),
                },
                json!({"id":id,"name":"agent-00055"}),
            );
            app.workspace.expanded.clear();
            app.workspace_reconcile();
            key(&mut app, KeyCode::Char('/'));
            app.paste("agent-000");
            let index = app.workspace_rows().iter().rposition(|row| matches!(&row.target, OpsTarget::Member { identity_id, .. } if identity_id == id)).unwrap();
            // Arrow through the filtered rows rather than assigning a target.
            for _ in 0..index {
                key(&mut app, KeyCode::Down);
            }
            let selected = app.workspace.selected.clone().unwrap();
            assert!(
                matches!(&selected, OpsTarget::Member { identity_id, .. } if identity_id == id)
            );
            if clear != "editing-esc" {
                key(&mut app, KeyCode::Enter);
            }
            if clear == "click" {
                paint(&app, 160, 24);
                let area = app
                    .workspace_strip_hits
                    .borrow()
                    .iter()
                    .find_map(|(area, choice)| {
                        matches!(choice, Choice::ClearSearch).then_some(*area)
                    })
                    .expect("visible clear control");
                app.mouse(
                    MouseEvent {
                        kind: MouseEventKind::Down(MouseButton::Left),
                        column: area.x,
                        row: area.y,
                        modifiers: KeyModifiers::NONE,
                    },
                    Instant::now(),
                );
            } else {
                key(&mut app, KeyCode::Esc);
            }
            assert!(!app.searching && app.search.is_empty() && app.workspace.query.is_empty());
            assert_eq!(
                app.workspace.selected.as_ref(),
                Some(&selected),
                "{tab:?} {clear}"
            );
            paint(&app, 160, 24);
            assert!(app.hits.borrow().iter().any(|hit| matches!(hit.target, HitTarget::Row(index) if app.workspace_rows()[index].target == selected)), "selected occurrence is scrolled into view: {tab:?} {clear}");
            assert!(
                !app.workspace_strip_hits
                    .borrow()
                    .iter()
                    .any(|(_, choice)| matches!(choice, Choice::ClearSearch))
            );
        }
    }
}

#[test]
fn committed_search_releases_list_shortcuts_and_clear_invalidates_pointer_hits() {
    let mut app = configured_member(
        "[bind]\nf7 = 'search'\n",
        json!({"id":MEMBER,"name":"worker"}),
    );
    app.focus = 1;
    assert_eq!(
        app.workspace_input_owner(),
        crate::board::shell::OpsInputOwner::Reader
    );
    key(&mut app, KeyCode::F(7));
    assert!(app.searching && app.input.is_none());
    app.paste("worker");
    key(&mut app, KeyCode::Enter);
    assert_eq!(
        app.workspace_input_owner(),
        crate::board::shell::OpsInputOwner::List
    );
    key(&mut app, KeyCode::Char('?'));
    assert!(app.help && !app.searching);
    key(&mut app, KeyCode::Esc);
    assert!(!app.help && app.search == "worker");
    paint(&app, 160, 44);
    let area = app
        .workspace_strip_hits
        .borrow()
        .iter()
        .find_map(|(area, choice)| matches!(choice, Choice::ClearSearch).then_some(*area))
        .unwrap();
    key(&mut app, KeyCode::Esc);
    assert!(app.workspace_strip_hits.borrow().is_empty());
    let selected = app.workspace.selected.clone();
    app.mouse(
        MouseEvent {
            kind: MouseEventKind::Down(MouseButton::Left),
            column: area.x,
            row: area.y,
            modifiers: KeyModifiers::NONE,
        },
        Instant::now(),
    );
    assert_eq!(app.workspace.selected, selected);
    assert!(!app.searching);
    key(&mut app, KeyCode::Esc);
    assert!(app.search.is_empty() && app.input.is_none() && app.menu.is_none());
}

#[test]
fn committed_search_count_lives_in_filter_and_highlights_matching_name() {
    const NAME: &str = "worker-longer-member-name";
    const QUERY: &str = "worker-longe";
    const VISIBLE: &str = "worker-l";
    let mut app = board();
    app.shell.tab = OpsTab::Agents;
    let workspace = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
    workspace.roster.members.get_mut(MEMBER).unwrap().name = NAME.into();
    let mut preferences = workspace.preferences.clone();
    preferences
        .labels
        .members
        .insert(MEMBER.into(), "pr".into());
    workspace.set_preferences(preferences);
    app.search = QUERY.into();
    app.workspace_reconcile();
    let mut terminal = Terminal::new(TestBackend::new(148, 51)).unwrap();
    terminal
        .draw(|frame| crate::board::view::render(frame, &app))
        .unwrap();
    let buffer = terminal.backend().buffer();
    let lines: Vec<String> = buffer
        .content
        .chunks(148)
        .map(|row| row.iter().map(|cell| cell.symbol()).collect())
        .collect();
    let filter = lines
        .iter()
        .find(|line| line.contains(&format!("/  {QUERY}")))
        .expect("shared search field");
    assert!(
        filter.starts_with("━━ "),
        "the controls sit on the section rule: {filter}"
    );
    assert!(
        filter.contains("1 of 1") && filter.contains('×'),
        "{filter}"
    );
    let name_row = app
        .hits
        .borrow()
        .iter()
        .find_map(|hit| match hit.target {
            HitTarget::Row(index) if app.workspace_rows()[index].title == NAME => {
                assert_eq!(
                    Some(&app.workspace_rows()[index].target),
                    app.workspace.selected.as_ref()
                );
                Some(hit.y)
            }
            _ => None,
        })
        .expect("matching member remains actionable");
    let row = &lines[usize::from(name_row)];
    assert!(
        row.contains(&format!(" P  {VISIBLE}… z open")),
        "label, fitted name and complete hint stay together: {row}"
    );
    assert!(app.workspace_strip_hits.borrow().iter().any(|(_, choice)| matches!(choice, Choice::LabelTarget(OpsTarget::Member { identity_id, .. }) if identity_id == MEMBER)));
    let name_x = row.find(VISIBLE).expect("painted matching name");
    // All preceding cells in this fixture are single-column ASCII/box glyphs.
    let x = row[..name_x].chars().count() as u16;
    for column in x..x + VISIBLE.len() as u16 {
        assert!(
            buffer[(column, name_row)]
                .modifier
                .contains(ratatui::style::Modifier::BOLD)
        );
    }
}

#[test]
fn pasted_search_filters_immediately_without_starting_a_composer() {
    let mut app = board();
    key(&mut app, KeyCode::Char('/'));
    assert_eq!(app.paste("worker"), Effect::None);
    assert!(app.searching && app.input.is_none());
    assert_eq!(app.search, "worker");
    assert_eq!(app.workspace.query, "worker");
    assert_eq!(app.workspace_rows().len(), 2);
    let before = app.search.clone();
    app.paste(&"x".repeat(crate::board::search_field::MAX_BYTES));
    assert_eq!(app.search, before);
    assert_eq!(app.workspace.query, before.as_str());
}

#[test]
#[ignore = "explicit in-place search and footer notice evidence export"]
fn capture_search_notice_packet() {
    let output = std::env::var("TMT_SEARCH_NOTICE_CAPTURE").expect("task-owned evidence path");
    let mut captures = Vec::new();
    crate::status::with_now_ms(1_791_600_000_000, || {
        let _no_commands = crate::runner::forbid_commands();
        for tab in [OpsTab::Agents, OpsTab::Activity] {
            for scene in ["idle", "typing", "applied", "no-match", "notice", "failure"] {
                if tab == OpsTab::Activity && !matches!(scene, "notice" | "failure") {
                    continue;
                }
                for width in [103, 148] {
                    for (base, depth) in [
                        ("tmt", tmt_cli_style::Depth::TrueColor),
                        ("tmt-light", tmt_cli_style::Depth::TrueColor),
                        ("tmt", tmt_cli_style::Depth::None),
                    ] {
                        let mut app = populated_board(8, 28);
                        let room = app.workspace_snapshot().unwrap().roster.squads[0]
                            .room_id
                            .clone();
                        let mut jobs = crate::board::cronboard::test_views(5, "squad-00", &room);
                        jobs[3].job.message = "Review agent-00001".into();
                        jobs[4].job.message = "Ship agent-00001".into();
                        app.cron.replace(Ok(crate::board::cronboard::test_cron(
                            jobs,
                            tmt_ops::cron::ClockStatus::NoClock,
                        )));
                        app.shell.tab = tab;
                        app.focus = 0;
                        app.view.as_mut().unwrap().look = crate::look::Look {
                            theme: tmt_cli_style::Theme::new(
                                tmt_cli_style::Base::parse(base).unwrap(),
                            ),
                            depth,
                        };
                        if matches!(scene, "typing" | "applied" | "no-match") {
                            key(&mut app, KeyCode::Char('/'));
                            app.paste("agent-00001");
                            if scene == "no-match" {
                                if tab == OpsTab::Agents {
                                    key(&mut app, KeyCode::Down);
                                }
                                app.paste("-no-match");
                            }
                            if scene == "applied" {
                                key(&mut app, KeyCode::Enter);
                            }
                        }
                        if matches!(scene, "notice" | "failure") {
                            app.finished(if scene == "failure" {
                                Err("Could not show agent-00001".into())
                            } else {
                                Ok("Showing agent-00001 · tmux 0:7.2".into())
                            });
                        }
                        let mut terminal = Terminal::new(TestBackend::new(width, 51)).unwrap();
                        terminal
                            .draw(|frame| {
                                crate::board::view::prepare(&mut app, frame.area());
                                crate::board::view::render(frame, &app);
                            })
                            .unwrap();
                        let buffer = terminal.backend().buffer();
                        let cells = buffer.content.iter().map(|cell| json!({
                            "symbol":cell.symbol(),"fg":format!("{:?}",cell.fg),
                            "bg":format!("{:?}",cell.bg),"modifier":format!("{:?}",cell.modifier)
                        })).collect::<Vec<_>>();
                        let lines = buffer
                            .content
                            .chunks(usize::from(width))
                            .map(|row| row.iter().map(|cell| cell.symbol()).collect::<String>())
                            .collect::<Vec<_>>();
                        captures.push(json!({"tab":format!("{tab:?}"),"scene":scene,
                            "width":width,"height":51,"theme":base,"depth":format!("{depth:?}"),
                            "cells":cells,"lines":lines,"hits":format!("{:?}",app.hits.borrow()),
                            "selected":app.workspace.selected.as_ref().map(|target| format!("{target:?}")),
                            "firstTarget":app.workspace_rows().first().map(|row| format!("{:?}",row.target)),
                            "selectionState":format!("{:?}",app.workspace_selection_state()),
                            "focus":format!("{:?}",app.focused_pane()),
                            "actions":format!("{:?}",app.workspace_action_hits.borrow()),
                            "conversationHeaderHits":app.conversation.borrow().header_hits.len(),
                            "hasComposer":app.input.is_some(),
                            "searching":app.searching,"query":app.search.as_str()}));
                    }
                }
            }
        }
    });
    assert_eq!(captures.len(), 84);
    std::fs::write(output, serde_json::to_vec(&captures).unwrap()).unwrap();
}

#[test]
fn keycaps_follow_authored_bindings_without_inventing_unbound_keys() {
    use crate::action::OpsUiAction;
    let mut app = configured_member(
        "[bind]\nf = 'help'\n'1' = 'help'\nf2 = 'agents'\nw = 'help'\nf3 = 'workspace-snapshots'\n",
        json!({"id":MEMBER,"name":"worker"}),
    );
    app.shell.tab = OpsTab::Agents;

    assert_eq!(
        crate::board::keycap::key(&app, OpsUiAction::Agents, "1").as_deref(),
        Some("f2")
    );
    assert_eq!(
        crate::board::keycap::key(&app, OpsUiAction::WorkspaceSnapshots, "w").as_deref(),
        Some("f3")
    );
    let lines = paint(&app, 160, 44);
    assert!(lines.iter().any(|line| line.contains(" f2  Agents")));
    assert!(lines.iter().any(|line| line.contains(" f3  Snapshots")));
    let mut unbound = configured_member(
        "[bind]\nf = 'help'\nw = 'help'\n",
        json!({"id":MEMBER,"name":"worker"}),
    );
    unbound.shell.tab = OpsTab::Agents;

    assert_eq!(
        crate::board::keycap::key(&unbound, OpsUiAction::WorkspaceSnapshots, "w"),
        None
    );
}

#[test]
fn snapshots_shortcut_yields_to_search_and_the_existing_composer() {
    let mut app = board();
    key(&mut app, KeyCode::Char('/'));
    assert!(app.searching);
    assert_eq!(key(&mut app, KeyCode::Char('w')), Effect::None);
    assert_eq!(key(&mut app, KeyCode::Char('b')), Effect::None);
    assert_eq!(app.search, "wb");
    assert!(!app.recovery_shown());
    key(&mut app, KeyCode::Down);
    let selected = app.workspace.selected.clone();
    key(&mut app, KeyCode::Esc);
    assert_eq!(app.workspace.selected, selected);
    paint(&app, 160, 44);
    key(&mut app, KeyCode::Enter);
    assert!(app.input.is_some());
    assert_eq!(key(&mut app, KeyCode::Char('w')), Effect::None);
    assert!(!app.recovery_shown());
    assert_eq!(app.input.as_ref().unwrap().text.as_str(), "w");
}

#[test]
#[ignore = "explicit keycap candidate evidence export; never records fixtures"]
fn capture_keycaps_packet() {
    let output = std::env::var("TMT_KEYCAP_PACKET").expect("task-owned evidence path");
    let mut captures = Vec::new();
    crate::status::with_now_ms(1_791_600_000_000, || {
        let _no_commands = crate::runner::forbid_commands();
        for tab in [OpsTab::Agents, OpsTab::Activity] {
            for scene in [
                "default", "custom", "unbound", "reader", "typing", "search", "loading", "actions",
            ] {
                for width in [160, 100, 80, 60] {
                    for (base, depth) in [
                        ("tmt", tmt_cli_style::Depth::TrueColor),
                        ("tmt-light", tmt_cli_style::Depth::TrueColor),
                        ("terminal", tmt_cli_style::Depth::Ansi16),
                        ("tmt", tmt_cli_style::Depth::None),
                    ] {
                        let mut app = match scene {
                            "custom" => configured_member(
                                "[bind]\nf = 'help'\nM = 'copy'\nt = 'pane-measure'\nf2 = 'agents'\n'1' = 'help'\nw = 'help'\nf3 = 'workspace-snapshots'\n",
                                json!({"id":MEMBER,"name":"worker"}),
                            ),
                            "unbound" => configured_member(
                                "[bind]\nf = 'help'\nM = 'copy'\nw = 'help'\n",
                                json!({"id":MEMBER,"name":"worker"}),
                            ),
                            _ => board(),
                        };
                        app.shell.tab = tab;
                        let look = crate::look::Look {
                            theme: tmt_cli_style::Theme::new(
                                tmt_cli_style::Base::parse(base).unwrap(),
                            ),
                            depth,
                        };
                        let view = app.view.as_mut().unwrap();
                        view.look = look;
                        for value in view
                            .home
                            .as_mut()
                            .unwrap()
                            .workspace
                            .squad_looks
                            .values_mut()
                        {
                            *value = look;
                        }
                        match scene {
                            "reader" => {
                                app.focus = app
                                    .focus_panes()
                                    .iter()
                                    .position(|pane| *pane == Pane::Replies)
                                    .unwrap();
                            }
                            "typing" => {
                                key(&mut app, KeyCode::Enter);
                            }
                            "search" => app.searching = true,
                            "loading" => app.current = Some("new-loading-view".into()),
                            "actions" => {
                                app.context_menu();
                            }
                            _ => {}
                        }
                        let mut terminal = Terminal::new(TestBackend::new(width, 44)).unwrap();
                        terminal
                            .draw(|frame| crate::board::view::render(frame, &app))
                            .unwrap();
                        let buffer = terminal.backend().buffer();
                        let cells = buffer.content.iter().map(|cell| json!({"symbol":cell.symbol(),"fg":format!("{:?}",cell.fg),"bg":format!("{:?}",cell.bg),"modifier":format!("{:?}",cell.modifier)})).collect::<Vec<_>>();
                        let lines = buffer
                            .content
                            .chunks(usize::from(width))
                            .map(|row| row.iter().map(|cell| cell.symbol()).collect::<String>())
                            .collect::<Vec<_>>();
                        captures.push(json!({"scene":format!("{tab:?}-{scene}"),"width":width,"height":44,"base":base,"depth":format!("{depth:?}"),"cells":cells,"lines":lines,"hits":format!("{:?}",app.hits.borrow())}));
                    }
                }
            }
        }
    });
    assert_eq!(captures.len(), 256);
    std::fs::write(output, serde_json::to_vec(&captures).unwrap()).unwrap();
}

#[test]
fn activity_goes_stale_after_the_read_age_limit_and_never_becomes_idle() {
    use crate::board::activity::Phase;
    use std::time::{Duration, Instant};
    let base = Instant::now();
    for (refresh, limit) in [
        (Some(Duration::from_secs(5)), Duration::from_secs(15)),
        (Some(Duration::from_secs(2)), Duration::from_secs(15)),
        (Some(Duration::from_secs(60)), Duration::from_secs(70)),
        // Refresh off: the 5 s floor; the board never turns refresh back on.
        (None, Duration::from_secs(15)),
    ] {
        let mut app = board();
        app.view.as_mut().unwrap().refresh = refresh;
        let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
        snapshot.read_at = Some(base);
        let rows = app.workspace_rows();
        let row = rows.iter().find(|row| row.activity.is_some()).unwrap();
        assert_eq!(
            row.activity.as_ref().unwrap().activity.phase,
            Phase::Working
        );
        let at = |offset: Duration| app.activity_label_at(row, base + offset, 0).unwrap().state;
        assert_eq!(at(limit), "working", "{refresh:?} at the limit");
        assert_eq!(at(limit + Duration::from_millis(1)), "stale", "{refresh:?}");
        assert_eq!(
            app.view.as_ref().unwrap().refresh,
            refresh,
            "refresh is unchanged"
        );
    }
    // A failed reload marks the roster stale at once, whatever the read age.
    let mut app = board();
    let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
    snapshot.read_at = Some(base);
    snapshot.roster.observation = OpsObservation::Stale;
    let rows = app.workspace_rows();
    let row = rows.iter().find(|row| row.activity.is_some()).unwrap();
    assert_eq!(app.activity_label_at(row, base, 0).unwrap().state, "stale");
    assert!(app.activity_stale(base));
}

#[test]
fn painted_activity_records_its_stale_deadline_and_ages_without_rescanning_rows() {
    use crate::board::view::ClockSurface;
    use std::time::{Duration, Instant};
    let read = Instant::now();
    let mut app = board();
    disable_motion(&mut app);
    app.view.as_mut().unwrap().refresh = Some(Duration::from_secs(5));
    let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
    snapshot.read_at = Some(read);
    snapshot
        .roster
        .members
        .get_mut(MEMBER)
        .unwrap()
        .activity
        .since_ms = Some(1_000);
    // Collapse the tree and select the squad: only its observed lead focus
    // paints the member's age, which the tree rows no longer hold.
    snapshot.roster.squads[0].lead = Some(MEMBER.into());
    app.workspace.expanded.clear();
    let room = OpsTarget::Squad(ROOM.into());
    let index = app
        .workspace_rows()
        .iter()
        .position(|row| row.target == room)
        .unwrap();
    app.select(index);
    assert!(
        app.workspace_rows()
            .iter()
            .all(|row| row.activity.is_none())
    );
    crate::status::with_now_instant(read, || {
        crate::status::with_now_ms(61_000, || paint(&app, 160, 36));
    });
    // The loading line's own delay gate is not what this test measures.
    app.frame_clocks
        .borrow_mut()
        .retain(|clock| !matches!(clock, crate::board::view::ClockSurface::DelayGate { .. }));
    let clocks = app.frame_clocks.borrow();
    let deadline = read + Duration::from_secs(15);
    assert!(
        clocks
            .iter()
            .any(|clock| matches!(clock, ClockSurface::ActivityStale(at) if *at == deadline))
    );
    assert!(
        clocks
            .iter()
            .any(|clock| matches!(clock, ClockSurface::ActivityAge(1_000)))
    );
    drop(clocks);
    let _no_commands = crate::runner::forbid_commands();
    let at = crate::board::view::time_marks(&app, 61_000);
    assert_eq!(at, crate::board::view::time_marks(&app, 61_500));
    assert_ne!(
        at,
        crate::board::view::time_marks(&app, 121_000),
        "the minute age moves"
    );
    // The stale switch follows the recorded deadline alone.
    *app.frame_clocks.borrow_mut() = vec![ClockSurface::ActivityStale(deadline)];
    assert_eq!(
        crate::status::with_now_instant(deadline + Duration::from_millis(1), || {
            crate::board::view::time_marks(&app, 0)
        }),
        ["true"]
    );
    assert_eq!(
        crate::status::with_now_instant(read, || crate::board::view::time_marks(&app, 0)),
        ["false"]
    );
}

#[test]
fn counters_state_and_status_turn_stale_together() {
    use crate::board::overview::monitor;
    use std::time::{Duration, Instant};
    let read = |app: &mut App, at: Option<Instant>, observation: OpsObservation| {
        let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
        snapshot.read_at = at;
        snapshot.roster.observation = observation;
    };
    let mut app = board();
    disable_motion(&mut app);
    app.view.as_mut().unwrap().refresh = Some(Duration::from_secs(5));
    let overview = |app: &mut App| {
        app.shell.tab = OpsTab::Agents;

        // Squads view: a frame that shows the counters but no member STATE cell.
        let screen = paint(app, 160, 36).join("\n");
        let summary = monitor::scene(app, app.workspace_snapshot().unwrap())
            .summary
            .clone();
        app.shell.tab = OpsTab::Agents;
        (screen, summary)
    };
    let now = Instant::now();
    for (case, at, observation) in [
        ("fresh", Some(now), OpsObservation::Complete),
        (
            "aged",
            now.checked_sub(Duration::from_secs(16)),
            OpsObservation::Complete,
        ),
        ("failed", Some(now), OpsObservation::Stale),
    ] {
        read(&mut app, at, observation);
        let (screen, summary, row, header) = crate::status::with_now_instant(now, || {
            let (screen, summary) = overview(&mut app);
            let row = painted_member_row(&app, 160, 36);
            let header = painted_conversation_header(&app);
            (screen, summary, row, header)
        });
        // The TEAM glyph is the counter this frame shows for the member.
        let team = screen
            .lines()
            .find(|line| line.contains("▾ product "))
            .and_then(|line| line.split("product").nth(1))
            .unwrap_or_default()
            .trim_start()
            .to_owned();
        if case == "fresh" {
            assert!(team.starts_with('●'), "{case}: {team}");
            assert_eq!((summary.working, summary.unknown_activity), (1, 0));
            assert!(
                row.contains("● working") && header.contains("working · product"),
                "{row} / {header}"
            );
        } else {
            assert!(team.starts_with('!'), "{case}: {team}");
            assert_eq!(
                (summary.working, summary.unknown_activity),
                (0, 1),
                "{case}"
            );
            assert!(
                row.contains("! stale") && !row.contains("idle"),
                "{case}: {row}"
            );
            assert!(header.contains("stale"), "{case}: {header}");
        }
    }
}

#[test]
fn a_zero_width_state_cell_paints_nothing_and_records_no_area() {
    let app = board();
    let rows = app.workspace_rows();
    let row = rows.iter().find(|row| row.activity.is_some()).unwrap();
    let label = app.activity_label(row).unwrap();
    let (primary, task, todo) =
        crate::board::workspace::columns::activity_spans(&app, row, &label, 0, false);
    assert!(primary.is_empty() && task.is_none() && todo.is_none());
    app.selection_ink_regions.borrow_mut().clear();
    let mut buffer = ratatui::buffer::Buffer::empty(Rect::new(0, 0, 10, 1));
    let used = crate::board::workspace::columns::paint_activity(
        &mut buffer,
        &app,
        row,
        &label,
        Rect::new(0, 0, 0, 1),
        false,
    );
    assert_eq!(used, 0);
    assert!(app.selection_ink_regions.borrow().is_empty());
}

/// One board where core says working but the squad task says blocked, with
/// or without a request waiting on the user.
fn disagreeing_board(waiting: bool, look: crate::look::Look) -> App {
    let mut app = board();
    disable_motion(&mut app);
    crate::board::conversation_checklist::tests::admit_empty(&mut app);
    app.view.as_mut().unwrap().look = look;
    let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
    snapshot.squad_looks.clear();
    let membership = snapshot.roster.squads[0]
        .member_states
        .get_mut(MEMBER)
        .unwrap();
    membership.state = Some("blocked".into());
    membership.waiting = waiting;
    let target = OpsTarget::Member {
        room_id: Some(ROOM.into()),
        identity_id: MEMBER.into(),
    };
    snapshot.rows.get_mut(&target).unwrap()["state"] = json!("blocked");
    app.workspace_reconcile();
    app
}

fn select_squad_lead_detail(app: &mut App) {
    app.view
        .as_mut()
        .unwrap()
        .home
        .as_mut()
        .unwrap()
        .workspace
        .roster
        .squads[0]
        .lead = Some(MEMBER.into());
    app.workspace.selected = Some(OpsTarget::Squad(ROOM.into()));
    app.workspace_reconcile();
}

#[test]
fn agents_list_keeps_observed_activity_and_detail_keeps_the_authored_state() {
    use crate::board::overview::monitor;
    use tmt_cli_style::Role;
    for waiting in [false, true] {
        let look = crate::look::Look::default();
        let mut app = disagreeing_board(waiting, look);
        let tree = painted_member_row(&app, 160, 36);
        assert!(tree.contains("● working"), "tree: {tree}");
        assert!(!tree.contains("· blocked"), "tree: {tree}");
        // Counters follow Core activity, independent of authored state and requests.
        let scene = monitor::scene(&app, app.workspace_snapshot().unwrap());
        assert_eq!(scene.summary.working, 1);
        assert_eq!(scene.summary.unknown_activity, 0);
        // Only the glyph carries request attention colour; the words stay text.
        let mut terminal = Terminal::new(TestBackend::new(160, 36)).unwrap();
        terminal
            .draw(|frame| crate::board::view::render(frame, &app))
            .unwrap();
        let index = app
            .workspace_rows()
            .iter()
            .position(|row| Some(&row.target) == app.workspace.selected.as_ref())
            .unwrap();
        let hit = *app
            .hits
            .borrow()
            .iter()
            .find(|hit| hit.row() == Some(index))
            .unwrap();
        let start = tree.find("● working").unwrap();
        let x = hit.x + tree[..start].chars().count() as u16;
        let buffer = terminal.backend().buffer();
        assert_eq!(buffer[(x, hit.y)].fg, look.role(Role::Working).fg.unwrap());
        assert_eq!(buffer[(x + 2, hit.y)].fg, look.role(Role::Text).fg.unwrap());
        select_squad_lead_detail(&mut app);
        terminal
            .draw(|frame| crate::board::view::render(frame, &app))
            .unwrap();
        let buffer = terminal.backend().buffer();
        let blocked = buffer
            .content
            .chunks(160)
            .find_map(|row| {
                let words = row.iter().map(|cell| cell.symbol()).collect::<String>();
                let needle = "● working · blocked";
                let start = words.find(needle)?;
                let index = words[..start].chars().count() + "● working · ".chars().count();
                Some(&row[index])
            })
            .expect("squad lead detail shows the full authored state");
        assert_eq!(blocked.fg, look.role(Role::Blocked).fg.unwrap());
    }
}

#[test]
fn team_glyphs_follow_core_activity_even_when_the_task_is_blocked() {
    use std::time::{Duration, Instant};
    let now = Instant::now();
    let look = crate::look::Look::default();
    for (read, glyph, state) in [
        (Some(now), "●", "working"),
        (now.checked_sub(Duration::from_secs(16)), "!", "stale"),
    ] {
        let mut app = disagreeing_board(false, look);
        app.view.as_mut().unwrap().refresh = Some(Duration::from_secs(5));
        app.view
            .as_mut()
            .unwrap()
            .home
            .as_mut()
            .unwrap()
            .workspace
            .read_at = read;
        app.shell.tab = OpsTab::Agents;

        let screen = crate::status::with_now_instant(now, || paint(&app, 160, 36)).join("\n");
        let team = screen
            .lines()
            .find(|line| line.contains("▾ product"))
            .unwrap_or_else(|| panic!("{state}: {screen}"));
        assert!(team.contains(glyph), "{state}: {team}");
        assert!(!team.contains('✕'), "{state}: {team}");
    }
}

#[test]
fn unknown_and_stale_glyphs_are_muted_and_only_waiting_is_orange() {
    use tmt_cli_style::Role;
    let app = board();
    for (state, role) in [
        ("unknown", Role::Muted),
        ("stale", Role::Muted),
        ("waiting", Role::Waiting),
        ("working", Role::Text),
        ("idle", Role::Text),
        ("ended", Role::Text),
    ] {
        assert_eq!(
            crate::board::workspace::columns::activity_style(&app, state),
            app.look().role(role),
            "{state}"
        );
    }
}

/// Gives `MEMBER` two unread replies from the viewer, as the unread scenes do.
fn with_unread_replies(app: &mut App) {
    let actor = app.view.as_ref().unwrap().me_id.clone().unwrap();
    let items: Vec<_> = (1..=2)
        .map(|index| {
            json!({
                "requestId":format!("unread-{index}"), "kind":"request", "sender":{"identityId":actor},
                "recipientId":MEMBER, "recipientAcknowledged":true,
                "final":{"status":"retained","submittedAtMs":100+index}
            })
        })
        .collect();
    app.home_leads
        .test_results(&actor, json!({"items":items,"nextBefore":null}));
    app.overview_rows.borrow_mut().clear();
    app.workspace_reconcile();
}

#[test]
fn digest_state_text_keeps_native_styles_and_unread_geometry() {
    use crate::board::workspace::columns::{
        activity_projection, paint_activity, record_activity_geometry,
    };
    use ds::Component;
    use tmt_cli_style::{Depth, Role, Theme, theme::Base};
    use tmt_tui::components::{design_system as ds, design_system_ratatui};
    use unicode_width::UnicodeWidthStr;

    for (base, depth) in [
        (Base::Tmt, Depth::TrueColor),
        (Base::TmtLight, Depth::TrueColor),
        (Base::Terminal, Depth::Ansi16),
        (Base::Tmt, Depth::None),
    ] {
        for unread in [false, true] {
            for selected in [false, true] {
                for width in [8, 24] {
                    for ascii in [false, true] {
                        let look = crate::look::Look {
                            theme: Theme::new(base),
                            depth,
                        };
                        let mut app = disagreeing_board(false, look);
                        if ascii {
                            app.glyphs = tmt_cli_style::Glyphs::Ascii;
                        }
                        if unread {
                            with_unread_replies(&mut app);
                        }
                        app.unread_counted.set(true);
                        let rows = app.workspace_rows();
                        let row = rows.iter().find(|row| matches!(&row.target, OpsTarget::Member { identity_id, .. } if identity_id == MEMBER)).unwrap();
                        let mut label = app.activity_label(row).unwrap();
                        label.idle_over = true;
                        label.state = "idle";
                        let area = Rect::new(0, 0, width, 1);
                        let mut expected = ratatui::buffer::Buffer::empty(area);
                        if selected {
                            expected.set_style(area, app.look().selection());
                        }
                        app.selection_ink_regions.borrow_mut().clear();
                        app.unread_hits.borrow_mut().clear();
                        let used = paint_activity(&mut expected, &app, row, &label, area, selected);
                        let states = app.selection_ink_regions.borrow().clone();
                        let hits = format!("{:?}", app.unread_hits.borrow());
                        if unread {
                            assert!(
                                !app.unread_hits.borrow().is_empty(),
                                "unread state must keep its hit"
                            );
                        }
                        let projection = activity_projection(&app, row, &label, usize::from(width));
                        assert_eq!(
                            projection.primary[0].role.0,
                            if unread { Role::Unread } else { Role::Waiting }
                        );
                        if !unread {
                            assert_eq!(projection.primary[0].text, if ascii { "!" } else { "◷" });
                        }
                        if let Some(task) = &projection.task {
                            assert_eq!(task.role.0, Role::Blocked);
                        }
                        let primary = projection
                            .primary
                            .iter()
                            .map(|span| span.text.width())
                            .sum::<usize>() as u16;
                        let task = projection.task.as_ref().map_or(0, |span| {
                            (span.text.width() as u16).min(width.saturating_sub(primary))
                        });
                        let todo = projection
                            .todo
                            .as_ref()
                            .map_or(0, |span| span.text.width() as u16);
                        assert_eq!(used, primary.saturating_add(task).saturating_add(todo));
                        let mut spans: Vec<_> = projection
                            .primary
                            .into_iter()
                            .chain(projection.task)
                            .chain(projection.todo)
                            .collect();
                        crate::board::workspace::columns::activity_selection(
                            &mut spans, &app, selected,
                        );
                        let mut grid = ds::CellGrid::new(ds::Size { width, height: 1 });
                        ds::Text::render(
                            &ds::TextProps { spans },
                            ds::Rect {
                                x: 0,
                                y: 0,
                                width: width.min(used),
                                height: 1,
                            },
                            &mut grid,
                        );
                        if selected {
                            for x in 0..width {
                                let mut cell = grid.get(x, 0).unwrap().clone();
                                cell.underlay = Some(Role::Selection);
                                grid.set(x, 0, cell);
                            }
                        }
                        let mut actual = ratatui::buffer::Buffer::empty(area);
                        design_system_ratatui::paint(
                            &grid,
                            area,
                            &mut actual,
                            &look.theme,
                            look.depth,
                        );
                        app.selection_ink_regions.borrow_mut().clear();
                        app.unread_hits.borrow_mut().clear();
                        record_activity_geometry(&app, row, area, primary, task);
                        assert_eq!(*app.selection_ink_regions.borrow(), states);
                        assert_eq!(format!("{:?}", app.unread_hits.borrow()), hits);
                        for x in 0..width.min(used) {
                            assert_eq!(
                                actual[(x, 0)],
                                expected[(x, 0)],
                                "{base:?} {depth:?} unread={unread} selected={selected} width={width} x={x}"
                            );
                        }
                    }
                }
            }
        }
    }
}

/// Unread replies replace the Agents activity words with `● N unread`.
/// The detail retains the authored state, and only the glyph uses unread ink.
#[test]
fn unread_replies_replace_agents_activity_words_and_keep_authored_state_in_detail() {
    use tmt_cli_style::Role;
    for depth in [tmt_cli_style::Depth::TrueColor, tmt_cli_style::Depth::None] {
        let look = crate::look::Look {
            theme: tmt_cli_style::Theme::new(tmt_cli_style::Base::Tmt),
            depth,
        };
        let mut app = disagreeing_board(false, look);
        let before = painted_member_row(&app, 160, 36);
        assert!(before.contains("● working"), "{before}");
        assert!(!before.contains("· blocked"), "{before}");
        with_unread_replies(&mut app);
        for width in [160, 82, 60] {
            let tree = painted_member_row(&app, width, 36);
            assert!(tree.contains("◆ 2 unread"), "{depth:?} {width}: {tree}");
            assert!(!tree.contains("· blocked"), "{depth:?} {width}: {tree}");
            assert!(!tree.contains("working"), "{depth:?} {width}: {tree}");
        }
        let mut terminal = Terminal::new(TestBackend::new(160, 36)).unwrap();
        terminal
            .draw(|frame| crate::board::view::render(frame, &app))
            .unwrap();
        let buffer = terminal.backend().buffer();
        let glyph = buffer
            .content
            .chunks(160)
            .enumerate()
            .find_map(|(y, row)| {
                let symbols: Vec<_> = row.iter().map(|cell| cell.symbol()).collect();
                (0..row.len())
                    .find(|x| symbols[*x..].concat().starts_with("◆ 2 unread"))
                    .map(|x| y * 160 + x)
            })
            .unwrap();
        // Only the glyph is unread blue; the words are muted like the task.
        assert_eq!(
            buffer.content[glyph].fg,
            look.role(Role::Unread).fg.unwrap_or_default()
        );
        assert_eq!(
            buffer.content[glyph + 2].fg,
            look.role(Role::Muted).fg.unwrap_or_default()
        );
        if depth != tmt_cli_style::Depth::None {
            assert_ne!(buffer.content[glyph + 2].fg, buffer.content[glyph].fg);
        }
        select_squad_lead_detail(&mut app);
        let detail = paint(&app, 160, 36).join("\n");
        assert!(detail.contains("◆ 2 unread · blocked"), "{detail}");
    }
}

/// The squad-lead detail retains authored state when unread replaces the activity word in the list.
#[test]
fn unread_replies_keep_repeated_authored_state_in_detail_only() {
    use crate::board::activity::Phase;
    for (word, phase, waiting, glyph) in [
        ("working", Phase::Working, false, "●"),
        ("idle", Phase::Idle, false, "◌"),
        ("waiting", Phase::Working, true, "●"),
    ] {
        // Use the observed activity word in the list.
        let shown = if word == "waiting" { "working" } else { word };
        let mut app = disagreeing_board(waiting, crate::look::Look::default());
        let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
        snapshot
            .roster
            .members
            .get_mut(MEMBER)
            .unwrap()
            .activity
            .phase = phase;
        snapshot.roster.squads[0]
            .member_states
            .get_mut(MEMBER)
            .unwrap()
            .state = Some(word.into());
        let target = OpsTarget::Member {
            room_id: Some(ROOM.into()),
            identity_id: MEMBER.into(),
        };
        snapshot.rows.get_mut(&target).unwrap()["state"] = json!(word);
        app.workspace_reconcile();
        // The Agents list retains the observed activity before the unread reply.
        let tree = painted_member_row(&app, 160, 36);
        assert!(
            tree.contains(&format!("{glyph} {shown}")),
            "{word} tree: {tree}"
        );
        assert!(!tree.contains(&format!("· {word}")), "{word} tree: {tree}");

        with_unread_replies(&mut app);
        let unread = format!("◆ 2 unread · {word}");
        let tree = painted_member_row(&app, 160, 36);
        assert!(tree.contains("◆ 2 unread"), "{word} tree: {tree}");
        assert!(!tree.contains(&unread), "{word} tree: {tree}");
        select_squad_lead_detail(&mut app);
        let roster = paint(&app, 160, 44).join("\n");
        assert!(roster.contains(&unread), "{word} roster: {roster}");
        app.workspace.selected = Some(target);
        app.workspace_reconcile();
        for width in [110, 80] {
            let tree = painted_member_row(&app, width, 36);
            assert!(tree.contains("◆ 2 unread"), "{word} {width}: {tree}");
            assert!(!tree.contains(&unread), "{word} {width}: {tree}");
        }
    }
}

#[test]
fn collapsed_squad_lead_focus_and_status_share_stale_activity_without_global_waiting() {
    use std::time::{Duration, Instant};
    let mut app = board();
    let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
    snapshot.roster.squads[0].lead = Some(MEMBER.into());
    snapshot.roster.members.get_mut(MEMBER).unwrap().waiting = true;
    snapshot.read_at = Some(Instant::now() - Duration::from_secs(60));
    app.workspace.expanded.clear();
    app.workspace.selected = Some(OpsTarget::Squad(ROOM.into()));
    app.workspace_reconcile();
    assert!(
        !app.workspace_rows()
            .iter()
            .any(|row| matches!(row.target, OpsTarget::Member { .. }))
    );
    let screen = paint(&app, 160, 44).join("\n");
    assert!(screen.contains("stale"), "{screen}");
    assert!(
        !screen.contains("◆ need you"),
        "global waiting cannot become room attention: {screen}"
    );
    let header = painted_conversation_header(&app);
    assert!(
        header.contains("stale") && header.contains("product"),
        "{header}"
    );
    assert!(!header.contains("need you"), "{header}");
}

#[test]
fn agents_group_glyphs_use_core_activity_and_room_attention_instead_of_task_state() {
    use crate::board::activity::Phase;
    use std::time::{Duration, Instant};
    for (phase, waiting, stale, glyph) in [
        (Phase::Working, false, false, '●'),
        (Phase::Idle, false, false, '◌'),
        (Phase::Unknown, false, false, '!'),
        (Phase::Working, true, false, '●'),
        (Phase::Working, false, true, '!'),
    ] {
        let mut app = disagreeing_board(waiting, crate::look::Look::default());
        let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
        let member = snapshot.roster.members.get_mut(MEMBER).unwrap();
        member.activity.phase = phase;
        member.waiting = true; // This global request is not room waiting evidence.
        snapshot.read_at = stale.then(|| Instant::now() - Duration::from_secs(60));
        app.workspace.expanded.clear();
        app.workspace.selected = Some(OpsTarget::Squad(ROOM.into()));
        app.workspace_reconcile();
        let screen = paint(&app, 160, 36);
        let group = screen
            .iter()
            .find(|line| line.starts_with(" ▸ product"))
            .unwrap();
        assert_eq!(
            group
                .trim_start_matches(" ▸ product")
                .trim_start()
                .chars()
                .next(),
            Some(glyph),
            "{phase:?}/{waiting}/{stale}: {group}"
        );
    }
}
pub(in crate::board) mod review_modal;

/// Esc, an outside press or Cancel hides the form and keeps its draft for the same key.
pub(super) fn hidden(app: &App) -> bool {
    app.workspace_form
        .as_ref()
        .is_some_and(|draft| !draft.shown)
}

pub(in crate::board) fn assert_list_input_owner(app: &App) {
    assert_eq!(
        app.workspace_input_owner(),
        crate::board::shell::OpsInputOwner::List
    );
}

pub(in crate::board) fn provider_form_fixture()
-> Vec<crate::board::workspace::observe::ProviderForm> {
    crate::board::workspace::observe::provider_forms(&json!({"forms":[{
        "formId":"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", "identityId":MEMBER,
        "openedMs":123, "kind":"question", "truncated":false,
        "answerable":false, "answerIn":"terminal",
        "questions":[{"text":"Which?", "choice":"single", "options":[{"label":"One"}], "freeText":false}]
    }]})).unwrap()
}

#[test]
fn forms_failed_read_retains_stale_observation_and_successful_empty_closes_it() {
    let mut app = board();
    app.view
        .as_mut()
        .unwrap()
        .home
        .as_mut()
        .unwrap()
        .workspace
        .forms = Some(provider_form_fixture());
    let mut failed = board();
    failed
        .view
        .as_mut()
        .unwrap()
        .home
        .as_mut()
        .unwrap()
        .workspace
        .forms = None;
    let mut snapshot = crate::board::app::tests::snapshot(crate::board::ALL, json!([]));
    snapshot.tabs.push(crate::board::ALL.into());
    snapshot.view = Ok(failed.view.take().unwrap());
    app.apply(snapshot);
    let held = &app.workspace_snapshot().unwrap();
    assert!(held.forms_stale);
    assert_eq!(held.forms.as_ref().unwrap().len(), 1);
    let screen = paint(&app, 160, 36).join("\n");
    assert!(screen.contains("◆ stale form"), "{screen}");
    assert!(screen.contains("◆ Question form · stale"), "{screen}");
    assert!(screen.contains("current status unavailable"), "{screen}");
    let mut fresh = board();
    fresh
        .view
        .as_mut()
        .unwrap()
        .home
        .as_mut()
        .unwrap()
        .workspace
        .forms = Some(Vec::new());
    let mut snapshot = crate::board::app::tests::snapshot(crate::board::ALL, json!([]));
    snapshot.tabs.push(crate::board::ALL.into());
    snapshot.view = Ok(fresh.view.take().unwrap());
    app.apply(snapshot);
    let closed = app.workspace_snapshot().unwrap();
    assert!(!closed.forms_stale);
    assert!(closed.forms.as_ref().unwrap().is_empty());
}

#[test]
fn provider_form_paint_is_read_only_and_jump_uses_existing_target() {
    let mut app = board();
    app.view
        .as_mut()
        .unwrap()
        .home
        .as_mut()
        .unwrap()
        .workspace
        .forms = Some(provider_form_fixture());
    let no_commands = crate::runner::forbid_commands();
    paint(&app, 160, 36);
    drop(no_commands);
    assert_eq!(
        key(&mut app, KeyCode::Char('z')),
        Effect::Act(Request::Jump(MEMBER.into()))
    );
    app.view
        .as_mut()
        .unwrap()
        .home
        .as_mut()
        .unwrap()
        .workspace
        .rows
        .get_mut(&OpsTarget::Member {
            room_id: Some(ROOM.into()),
            identity_id: MEMBER.into(),
        })
        .unwrap()["pane"] = serde_json::Value::Null;
    assert_eq!(key(&mut app, KeyCode::Char('z')), Effect::None);
    assert!(
        app.notice
            .as_deref()
            .is_some_and(|notice| notice.contains("unavailable"))
    );
}

fn answerable_plan_board() -> App {
    let mut app = board();
    let mut form = provider_form_fixture().remove(0);
    form.kind = "planApproval".into();
    form.questions.clear();
    form.plan = Some("Review the retry plan.".into());
    form.answerable = true;
    form.answer_in = "client".into();
    let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
    snapshot.forms = Some(vec![form]);
    snapshot.forms_stale = false;
    focus_talk_fixture(&mut app);
    app
}

pub(in crate::board) fn focus_talk_fixture(app: &mut App) {
    app.right_tab = crate::board::shell::RightTab::Talk;
    app.focus = app
        .focus_panes()
        .iter()
        .position(|pane| *pane == Pane::Replies)
        .unwrap();
}

#[test]
fn repeated_provider_answer_input_creates_exactly_one_write() {
    use crate::{
        core::Core,
        test_support::{Scratch, write_ready_executable},
    };
    let mut app = answerable_plan_board();
    paint(&app, 160, 36);
    assert_eq!(
        app.provider_answer_hint(),
        Some("f answer form…"),
        "loading={} tab={:?} selected={:?} focused={:?} key={:?} input={} search={} stale={:?}",
        app.loading(),
        app.shell.tab,
        app.workspace.selected,
        app.focused(),
        app.bindings().get("f"),
        app.input.is_some(),
        app.searching,
        app.workspace_snapshot().map(|view| view.forms_stale)
    );
    assert_eq!(key(&mut app, KeyCode::Char('f')), Effect::None);
    assert!(app.modal_open(), "f opens the selected member's form");
    assert_eq!(key(&mut app, KeyCode::Left), Effect::None);
    assert_eq!(key(&mut app, KeyCode::Left), Effect::None);
    let repeat_enter = KeyEvent::new_with_kind(
        KeyCode::Enter,
        KeyModifiers::NONE,
        ratatui::crossterm::event::KeyEventKind::Repeat,
    );
    assert_eq!(app.key(repeat_enter), Effect::None);
    assert!(app.modal_open(), "a held Enter cannot submit");
    let Effect::AnswerProviderForm(answer) = key(&mut app, KeyCode::Enter) else {
        panic!("explicit Approve plan submits");
    };
    assert!(!app.modal_open());
    assert!(!matches!(
        app.key(repeat_enter),
        Effect::AnswerProviderForm(_)
    ));
    assert_eq!(key(&mut app, KeyCode::Char('f')), Effect::None);
    assert!(!app.modal_open(), "pending form cannot be sent again");

    let scratch = Scratch::new("provider-answer-once");
    let executable = scratch.join("tmt");
    write_ready_executable(
        &executable,
        r#"#!/bin/sh
cd "$(dirname "$0")" || exit 2
[ "$#" -eq 1 ] && [ "$1" = api ] || exit 2
cat >> writes
printf '%s\n' '{"error":{"code":"FORM_DELIVERY_UNCERTAIN","message":"Check the terminal."}}'
exit 1
"#,
    );
    let core = Core::at(executable);
    let crate::board::BoardEvent::ProviderAnswer(result) = crate::board::lane::run(
        &core,
        None,
        crate::board::lane::Job::AnswerProviderForm(answer),
    ) else {
        panic!("the lane returns a correlated result");
    };
    app.provider_answer_completed(result);
    let screen = paint(&app, 160, 36).join("\n");
    assert!(screen.contains("Delivery unconfirmed"), "{screen}");
    assert_eq!(key(&mut app, KeyCode::Char('f')), Effect::None);
    assert!(!app.modal_open(), "uncertain form cannot be sent again");
    let calls = std::fs::read_to_string(scratch.join("writes")).unwrap();
    let documents = serde_json::Deserializer::from_str(&calls)
        .into_iter::<serde_json::Value>()
        .collect::<Result<Vec<_>, _>>()
        .unwrap();
    assert_eq!(
        documents,
        [json!({"version":1, "operation":"forms.answer", "input":{
            "formId":"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", "answer":{"decision":"allow"}
        }})]
    );
}

#[test]
fn the_provider_answer_follows_the_close_rule() {
    use crate::board::{app::Overlay, home::tests::dialog_dismiss::assert_close_rule};
    let open = || {
        let mut app = answerable_plan_board();
        assert_eq!(key(&mut app, KeyCode::Char('f')), Effect::None);
        app
    };
    assert_close_rule(&mut open(), &mut open(), Overlay::ProviderAnswer);
}

#[test]
fn provider_answer_dialog_fits_short_content_and_scrolls_a_long_plan() {
    let mut app = answerable_plan_board();
    let overlay = crate::board::app::Overlay::ProviderAnswer;
    assert_eq!(key(&mut app, KeyCode::Char('f')), Effect::None);
    let screen = paint(&app, 100, 36);
    let sheet = app.peek_areas.area(overlay).unwrap();
    let body_top = usize::from(sheet.y) + 1;
    assert!(screen[body_top].contains("Review the retry plan."));
    assert!(screen[body_top + 1].contains("Approve plan uses manual edits."));
    assert!(screen[body_top + 2].contains("Keep planning"));
    assert_eq!(sheet.height, 5);
    assert_eq!(key(&mut app, KeyCode::Esc), Effect::None);

    app.view
        .as_mut()
        .unwrap()
        .home
        .as_mut()
        .unwrap()
        .workspace
        .forms
        .as_mut()
        .unwrap()[0]
        .plan = Some("Plan detail\n".repeat(36) + "End of the plan.");
    assert_eq!(key(&mut app, KeyCode::Char('f')), Effect::None);
    let screen = paint(&app, 100, 36);
    let sheet = app.peek_areas.area(overlay).unwrap();
    assert!(!screen.join("\n").contains("End of the plan."));
    for _ in 0..6 {
        assert_eq!(key(&mut app, KeyCode::PageDown), Effect::None);
    }
    let scrolled = paint(&app, 100, 36);
    assert_eq!(app.peek_areas.area(overlay), Some(sheet));
    assert!(scrolled.join("\n").contains("End of the plan."));
    let footer = usize::from(sheet.bottom()) - 2;
    assert_eq!(scrolled[footer], screen[footer]);
    assert!(scrolled[footer].contains("Keep planning"));
}

#[test]
fn provider_answer_keeps_mixed_question_draft_and_sends_original_indices() {
    use crate::{
        core::Core,
        test_support::{Scratch, write_ready_executable},
    };
    let mut app = answerable_plan_board();
    app.view
        .as_mut()
        .unwrap()
        .home
        .as_mut()
        .unwrap()
        .workspace
        .forms = crate::board::workspace::observe::provider_forms(&json!({"forms":[{
        "formId":"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", "identityId":MEMBER,
        "openedMs":123, "kind":"question", "truncated":false,
        "answerable":true, "answerIn":"client",
        "questions":[
            {"text":"Which approach?", "choice":"single", "options":[{"label":"Cache"},{"label":"Fresh"}], "freeText":false},
            {"text":"Which checks?", "choice":"multiple", "options":[{"label":"Focused"}], "freeText":true}
        ]
    }]}));
    assert_eq!(key(&mut app, KeyCode::Char('f')), Effect::None);
    assert!(app.modal_open());
    for code in [
        KeyCode::Down,
        KeyCode::Right,
        KeyCode::Down,
        KeyCode::Right,
        KeyCode::Down,
        KeyCode::Char('q'),
    ] {
        assert_eq!(key(&mut app, code), Effect::None);
    }
    assert_eq!(app.paste("uality"), Effect::None);
    assert_eq!(key(&mut app, KeyCode::Esc), Effect::None);
    assert!(!app.modal_open());
    assert_eq!(key(&mut app, KeyCode::Char('f')), Effect::None);
    let rows = paint(&app, 100, 36);
    let other = rows
        .iter()
        .position(|line| line.contains("Other:") && line.contains("quality"))
        .unwrap();
    assert!(
        rows[other + 1].contains("Send answer"),
        "the buttons follow the last field"
    );
    let screen = rows.join("\n");
    for expected in ["● Fresh", "☑ Focused", "quality"] {
        assert!(screen.contains(expected), "{screen}");
    }
    for code in [
        KeyCode::Down,
        KeyCode::Down,
        KeyCode::Down,
        KeyCode::Down,
        KeyCode::Left,
    ] {
        assert_eq!(key(&mut app, code), Effect::None);
    }
    let Effect::AnswerProviderForm(answer) = key(&mut app, KeyCode::Enter) else {
        panic!("Send answer submits the retained draft");
    };
    let scratch = Scratch::new("provider-answer-questions");
    let executable = scratch.join("tmt");
    write_ready_executable(
        &executable,
        r#"#!/bin/sh
cd "$(dirname "$0")" || exit 2
[ "$#" -eq 1 ] && [ "$1" = api ] || exit 2
cat > write
printf '%s\n' '{"formId":"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa","delivered":true}'
"#,
    );
    let crate::board::BoardEvent::ProviderAnswer(result) = crate::board::lane::run(
        &Core::at(executable),
        None,
        crate::board::lane::Job::AnswerProviderForm(answer),
    ) else {
        panic!("the lane returns a correlated result");
    };
    app.provider_answer_completed(result);
    assert!(
        paint(&app, 100, 36)
            .join("\n")
            .contains("Form answer delivered")
    );
    let request: serde_json::Value =
        serde_json::from_slice(&std::fs::read(scratch.join("write")).unwrap()).unwrap();
    assert_eq!(
        request,
        json!({"version":1, "operation":"forms.answer", "input":{
            "formId":"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", "answer":{"choices":[[1],[0]],"other":[null,"quality"]}
        }})
    );
}
