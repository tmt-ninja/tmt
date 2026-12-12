//! The single decoded Ops workspace oracle: actual frame cells, styles, clipped
//! hits, stable targets and input geometry across the new shell. Literal fixtures
//! share the same owner as private workspace captures; no alternate painter runs.
//! Normal tests never write frozen bytes. Review decoded differences before the
//! explicitly ignored record command, then regenerate in a separate commit.
use super::interaction::board;
use super::*;
use crate::board::{
    app::App,
    app::workspace::tests::{MEMBER, ROOM, capture_case},
    cronboard::{TEST_NOW, test_cron, test_view},
    home_leads::{Kind, LeadPreview},
};
use ratatui::{Terminal, backend::TestBackend, buffer::Buffer};
use std::collections::{BTreeMap, HashMap};
use tmt_ops::cron::ClockStatus;

const DAY: u64 = 86_400_000;

/// Ages are relative to the real clock the painter reads; whole days keep the
/// labels stable for the length of a test run.
fn ago(days: f64) -> u64 {
    crate::status::now_ms() - (days * DAY as f64) as u64
}

fn waiting_member(id: &str, name: &str, days: f64) -> Value {
    let mut member = row(id, name, "blocked");
    member["waitingOnYou"] = json!([{
        "requestId": format!("q-{id}"),
        "preparedAtMs": ago(days),
        "preview": "Should this decision proceed?"
    }]);
    member
}

fn blocked_member(id: &str, name: &str, days: f64) -> Value {
    let mut member = row(id, name, "blocked");
    member["staleness"] = json!({"unchangedSinceMs": ago(days)});
    member
}

/// Five squads: attention in the first, every lead exchange kind, two leads
/// without an exchange, an unknown member state, and a cron job.
pub(in crate::board) fn rich() -> App {
    let mut question = row("LA", "lead-a", "working");
    question["waitingOnYou"] = json!([{
        "requestId": "lead-question",
        "preparedAtMs": ago(2.5),
        "preview": "Approve this change?"
    }]);
    let mut app = board(&[
        (
            "alpha",
            document(
                "alpha",
                question,
                vec![
                    waiting_member("W1", "worker-one", 2.5),
                    waiting_member("W2", "worker-two", 3.5),
                    blocked_member("B1", "stuck-one", 4.5),
                ],
            ),
        ),
        (
            "beta",
            document(
                "beta",
                row("LB", "lead-b", "working"),
                vec![
                    row("R1", "reviewer", "review"),
                    row("I1", "idle-one", "idle"),
                ],
            ),
        ),
        (
            "gamma",
            document(
                "gamma",
                row("LG", "lead-g", "idle"),
                vec![
                    row("P1", "paused-one", "paused"),
                    row("K1", "working-one", "working"),
                ],
            ),
        ),
        (
            "delta-with-a-long-squad-name",
            document(
                "delta-with-a-long-squad-name",
                row("LD", "lead-delta-with-a-long-name", "working"),
                vec![],
            ),
        ),
        (
            "epsilon",
            document("epsilon", row("LE", "lead-e", "idle"), vec![]),
        ),
    ]);
    let view = app.view.as_mut().unwrap();
    view.me_id = Some("user".into());
    app.home_leads
        .reconcile(view.home.as_ref().unwrap(), view.me_id.as_deref());
    let exchanges = [
        ("lead-a", Kind::Question, "Approve this change?", 2.5),
        (
            "lead-b",
            Kind::Reply,
            "The public replies and results reads are merged.",
            1.5,
        ),
        ("lead-g", Kind::Asked, "Please review the draft", 0.5),
    ];
    for lead in &mut app.home_leads.leads {
        if let Some((_, kind, preview, days)) =
            exchanges.iter().find(|(name, ..)| *name == lead.name())
        {
            lead.exchange = Some(LeadPreview {
                kind: *kind,
                request: Some(format!("request-{}", lead.name())),
                since_ms: Some(ago(*days)),
                preview: (*preview).into(),
                status: "retained".into(),
            });
        }
    }
    // Injected observations must pass through the same ordering as a refresh.
    app.home_leads
        .reconcile(view.home.as_ref().unwrap(), view.me_id.as_deref());
    let mut job = test_view("lead-a", "merge queue sweep", Some(TEST_NOW + 3_600_000));
    job.squad = "alpha".into();
    app.cron
        .replace(Ok(test_cron(vec![job], ClockStatus::NoClock)));
    app.select(0);
    app
}

#[test]
fn oracle_leads_follow_production_exchange_order() {
    let app = rich();
    assert_eq!(
        app.home_leads
            .leads
            .iter()
            .map(|lead| lead.name())
            .collect::<Vec<_>>(),
        [
            "lead-a",
            "lead-g",
            "lead-b",
            "lead-delta-with-a-long-name",
            "lead-e"
        ]
    );
}

/// Style identities are interned: a frame lists style ids, not repeated debug text. The table
/// maps each cell's Debug text without its symbol to `s<N>` in first-seen order.
#[derive(Default)]
struct Styles(BTreeMap<String, String>, StyleIds);

/// Every field the Debug text carries except the symbol (`style()` holds the colours and
/// modifier, with the underline colour when that feature is on), so equal keys mean equal text.
type StyleKey = (ratatui::style::Style, ratatui::buffer::CellDiffOption, bool);
type StyleIds = std::collections::HashMap<StyleKey, usize>;

impl Styles {
    #[allow(deprecated)]
    fn key(cell: &ratatui::buffer::Cell) -> StyleKey {
        (cell.style(), cell.diff_option, cell.skip)
    }

    /// The `N` of the cell's `s<N>` id, adding its Debug text to the table on first sight.
    fn id(&mut self, cell: &ratatui::buffer::Cell) -> usize {
        let key = Self::key(cell);
        if let Some(id) = self.1.get(&key) {
            return *id;
        }
        let mut metadata = cell.clone();
        metadata.set_symbol("");
        let next = self.0.len();
        let id = self
            .0
            .entry(format!("{metadata:?}"))
            .or_insert_with(|| format!("s{next}"))[1..]
            .parse()
            .expect("interned style id");
        self.1.insert(key, id);
        id
    }
}

fn buffer_json(buffer: &Buffer, styles: &mut Styles) -> Value {
    let width = usize::from(buffer.area.width);
    let mut lines = Vec::new();
    let mut runs = Vec::new();
    for cells in buffer.content.chunks(width) {
        // Blank cells carry no more than their style, which the runs record.
        lines.push(
            cells
                .iter()
                .map(|cell| cell.symbol())
                .collect::<String>()
                .trim_end()
                .to_owned(),
        );
        let mut row: Vec<String> = Vec::new();
        let mut from = 0;
        // Neighbouring cells usually share a style: compare keys before looking one up.
        let mut ids = Vec::with_capacity(cells.len());
        let mut last: Option<(StyleKey, usize)> = None;
        for cell in cells {
            let key = Styles::key(cell);
            let id = match last {
                Some((previous, id)) if previous == key => id,
                _ => styles.id(cell),
            };
            last = Some((key, id));
            ids.push(id);
        }
        for index in 1..=ids.len() {
            if index == ids.len() || ids[index] != ids[from] {
                row.push(format!("{from}:{}=s{}", index - from, ids[from]));
                from = index;
            }
        }
        runs.push(row.join(" "));
    }
    json!({"lines": lines, "styles": runs})
}

pub(in crate::board) fn looks() -> [(&'static str, crate::look::Look); 4] {
    use tmt_cli_style::{Depth, Theme, theme::Base};
    [
        ("tmt", Base::Tmt, Depth::TrueColor),
        ("tmt-light", Base::TmtLight, Depth::TrueColor),
        ("terminal", Base::Terminal, Depth::Ansi16),
        ("NO_COLOR", Base::Tmt, Depth::None),
    ]
    .map(|(name, base, depth)| {
        (
            name,
            crate::look::Look {
                theme: Theme::new(base),
                depth,
            },
        )
    })
}

/// Existing runtime history and provider-limit fixture observations. The reader
/// is not called, and no savings, forecast or missing reading is synthesized.
pub(in crate::board) fn metered(look: crate::look::Look) -> App {
    use crate::board::{
        app::RateView,
        limits::{Provider, Reading, Standing, Trend, Window},
        rate::{
            Input,
            tests::{fixture_seeds, history_fixture},
        },
    };
    use crate::config::TokenRate;
    const NOW: u64 = 1_791_600_000_000;
    const HOUR: u64 = 3_600_000;
    let mut app = capture_case("overview", look);
    crate::board::pulse::tests::published_hues(&mut app);
    let mut seed = fixture_seeds(&history_fixture())
        .remove("a")
        .unwrap()
        .unwrap();
    let offset = NOW / 5_000 * 5_000 - 25_000;
    seed.from += offset;
    seed.through += offset;
    seed.available = seed.available.map(|at| at + offset);
    seed.sampled = seed.sampled.map(|at| at + offset);
    for bucket in &mut seed.buckets {
        bucket.from_ms += offset;
        bucket.to_ms += offset;
    }
    let view = app.view.as_mut().unwrap();
    let home = view.home.as_mut().unwrap();
    let row = home.workspace.rows[&crate::board::workspace::OpsTarget::Member {
        room_id: Some(ROOM.into()),
        identity_id: MEMBER.into(),
    }]
        .clone();
    home.workspace.roster.squads[0].lead = Some(MEMBER.into());
    let mut public_row = row.clone();
    public_row["squad"] = json!("product");
    view.document["sections"] = json!([{"rows":[public_row]}]);
    home.squads = vec![SquadLine {
        squad: "product".into(),
        lead: Some(row),
    }];
    view.home_rate.insert(
        "product".into(),
        RateView {
            input: Input {
                room: ROOM.into(),
                resumes: BTreeMap::from([(MEMBER.into(), seed.latest.clone())]),
                names: BTreeMap::from([(MEMBER.into(), "worker".into())]),
            },
            settings: TokenRate {
                enabled: true,
                ..Default::default()
            },
            history: Some(BTreeMap::from([(MEMBER.into(), Some(seed))])),
        },
    );
    let mut snapshot = crate::board::app::tests::snapshot(ALL, json!([]));
    snapshot.tabs = app.tabs.clone();
    snapshot.view = Ok(app.view.take().unwrap());
    app.apply(snapshot);
    app.set_limits(vec![
        Standing {
            current: None,
            rates: Default::default(),
            provider: Provider::named("claude"),
            latest: Some(Reading {
                observed_at_ms: NOW - 60_000,
                weekly: Window {
                    left: 44.0,
                    resets_at_ms: NOW + 87 * HOUR,
                },
                short: Some(Window {
                    left: 94.0,
                    resets_at_ms: NOW + 3 * HOUR,
                }),
            }),
            burn: Some(1.1),
            trend: Some(Trend::Up),
        },
        Standing {
            current: None,
            rates: Default::default(),
            provider: Provider::named("codex"),
            latest: Some(Reading {
                observed_at_ms: NOW - 60_000,
                weekly: Window {
                    left: 5.0,
                    resets_at_ms: NOW + 83 * HOUR,
                },
                short: None,
            }),
            burn: Some(1.5),
            trend: Some(Trend::Same),
        },
    ]);
    app
}

fn capture_frame(
    app: &App,
    state: &str,
    look_name: &str,
    width: u16,
    height: u16,
    styles: &mut Styles,
) -> Value {
    capture_rendered_frame(app, state, look_name, width, height, styles, |frame| {
        crate::board::view::render(frame, app);
    })
}

fn capture_rendered_frame(
    app: &App,
    state: &str,
    look_name: &str,
    width: u16,
    height: u16,
    styles: &mut Styles,
    render: impl FnOnce(&mut ratatui::Frame),
) -> Value {
    let mut terminal = Terminal::new(TestBackend::new(width, height)).unwrap();
    terminal.draw(render).unwrap();
    let mut captured = buffer_json(terminal.backend().buffer(), styles);
    captured["state"] = json!(state);
    captured["look"] = json!(look_name);
    captured["width"] = json!(width);
    captured["height"] = json!(height);
    captured["hits"] = json!(format!("{:?}", app.hits.borrow()));
    captured["actions"] = json!(format!("{:?}", app.workspace_action_hits.borrow()));
    captured["tabs"] = json!(format!("{:?}", app.tab_hits.borrow()));
    captured["starts"] = json!(*app.row_starts.borrow());
    captured["selected"] = json!(format!("{:?}", app.workspace.selected));
    captured["selectionState"] = json!(format!("{:?}", app.workspace_selection_state()));
    captured["focus"] = json!(format!("{:?}", app.focused_pane()));
    captured["input"] = json!(format!("{:?}", app.input_band.get()));
    // Only frames that paint an unread count carry the regions that open the Unread overlay.
    if !app.unread_hits.borrow().is_empty() {
        captured["unreadHits"] = json!(format!("{:?}", app.unread_hits.borrow()));
    }
    if state.starts_with("bindings-") {
        captured["bindingGeometry"] = app.settings.as_ref().unwrap().captured_binding_geometry();
    }
    captured
}

/// The width x height pairs of a scene, widths outermost.
fn grid(widths: &[u16], heights: &[u16]) -> Vec<(u16, u16)> {
    widths
        .iter()
        .flat_map(|width| heights.iter().map(move |height| (*width, *height)))
        .collect()
}

/// Every look x state x size of one scene group, in that order. `sizes` gives the (width, height)
/// pairs of a state, `build` makes its board and `extra` adds a group-specific field to the frame.
///
/// `captures()` renders all groups on one thread, and a function's debug stack frame holds every
/// local of every loop inlined into it. Each group therefore lives in its own function (this one,
/// or a dedicated one when its boards need more than a builder), so adding a group cannot push
/// the test thread's stack past its limit.
#[inline(never)]
fn scene_group(
    styles: &mut Styles,
    states: &[&str],
    sizes: impl Fn(&str) -> Vec<(u16, u16)>,
    build: impl Fn(&str, crate::look::Look, u16, u16) -> App,
    extra: impl Fn(&mut Value, &App),
) -> Vec<Value> {
    let mut frames = Vec::new();
    for (look_name, look) in looks() {
        for &state in states {
            for (width, height) in sizes(state) {
                let app = build(state, look, width, height);
                let mut captured = capture_frame(&app, state, look_name, width, height, styles);
                extra(&mut captured, &app);
                frames.push(captured);
            }
        }
    }
    frames
}

/// The Terminal tab of a built-in-host member, with a published screen injected.
///
/// `captures()` is one very large function whose debug stack frame grows with every inlined scene
/// loop, so groups added late live in their own functions to keep the test thread's stack small.
fn terminal_tab_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        crate::board::terminal_tab::scenes::SCENES,
        |scene| {
            let mut sizes = grid(&[100, 60], &[36]);
            if scene == "frame-live" {
                sizes.extend([(19, 4), (100, 1)]);
            }
            sizes
        },
        |scene, look, _, _| crate::board::terminal_tab::scenes::capture_case(scene, look),
        |_, _| {},
    )
}

/// The same placement expanded, folded and lifted, at wide and narrow widths.
fn member_nesting_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        &[
            "agents-nesting-expanded",
            "agents-nesting-folded",
            "agents-nesting-lifted",
            "agents-moving-across-squads",
        ],
        |_| grid(&[160, 100, 60], &[36]),
        |scene, look, _, _| crate::board::workspace::moving::tests::nesting_scene(scene, look),
        |_, _| {},
    )
}

/// A built-in member's terminals (#5991): the tree with a live right panel, and the close
/// confirm of a busy terminal (mocks 8 and 9).
fn member_terminals_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        crate::board::member_terminals::scenes::SCENES,
        |_| grid(&[160, 100], &[36]),
        |scene, look, width, height| {
            crate::board::member_terminals::scenes::capture_at(scene, look, width, height)
        },
        |_, _| {},
    )
}

/// A line an agent asked to type, in its Talk thread (#7184): waiting at every width, folded
/// behind z, answering and refused at 100 columns, and every settled outcome.
fn terminal_send_frames(styles: &mut Styles) -> Vec<Value> {
    use crate::board::terminal_send::scenes;
    scene_group(
        styles,
        scenes::SCENES,
        |scene| grid(scenes::widths(scene), &[36]),
        |scene, look, width, _| scenes::capture(scene, look, width),
        |_, _| {},
    )
}

fn standalone_command_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        crate::board::standalone::scenes::SCENES,
        |_| grid(&[160, 100], &[36]),
        |scene, look, _, _| crate::board::standalone::scenes::capture(scene, look),
        |_, _| {},
    )
}

/// The offline-resume ask (#6438): as it opens, while Resume all runs, and with every result.
fn offline_resume_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        crate::board::offline_resume::scenes::SCENES,
        |_| grid(&[160, 120, 60], &[36]),
        |scene, look, _, _| crate::board::offline_resume::scenes::capture_case(scene, look),
        |_, _| {},
    )
}

/// The Settings page's keys group: scrolled to the checklist key, and its editor open.
fn settings_keys_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        &["squad-settings-keys", "squad-settings-key-edit"],
        |_| grid(&[100, 60], &[36]),
        |state, look, _, _| capture_case(state, look),
        |_, _| {},
    )
}

fn label_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        &[
            "agents-label-none",
            "agents-label-assigned",
            "agents-label-mixed",
            "agents-label-menu",
            "agents-label-editor",
            "agents-label-form",
            "agents-label-stack",
        ],
        |scene| {
            if scene == "agents-label-stack" {
                grid(&[160], &[36])
            } else {
                grid(&[160, 120], &[36])
            }
        },
        |scene, look, _, _| capture_case(scene, look),
        |_, _| {},
    )
}

#[inline(never)]
fn base_frames(styles: &mut Styles) -> Vec<Value> {
    base_frames_at(styles, &[160, 100, 80, 60], |_| true)
}

fn seed_empty_held(app: &mut App) {
    if app.shell.tab == crate::board::shell::OpsTab::Agents
        && app.labels.digest_source == crate::labels::DigestLabelRead::Absent
        && let Some(workspace) = app.workspace_snapshot()
    {
        let now = crate::status::now_ms();
        let members: Vec<_> = workspace
            .roster
            .members
            .values()
            .map(|member| {
                json!({
                    "identityId": member.id,
                    "name": member.name,
                    "mode": "auto",
                    "intervalMs": null,
                    "settingSource": "default",
                    "settingValue": "default",
                    "heldCount": 0,
                    "statsObservedAtMs": now,
                    "nextSendAtMs": null,
                    "timeToSendMs": null,
                    "labels": []
                })
            })
            .collect();
        app.labels = crate::labels::Supplied::from_document(
            "digest",
            &json!({"version": 1, "observedAtMs": now, "members": members}),
            false,
        );
    }
}

#[inline(never)]
fn base_frames_at(
    styles: &mut Styles,
    widths: &[u16],
    include: impl Fn(&str) -> bool,
) -> Vec<Value> {
    let mut frames = Vec::new();
    for (look_name, look) in looks() {
        // `overview` and the `*-overview` names below are frozen fixture names;
        // they now render the merged Agents tab.
        for state in [
            "overview",
            "agents",
            "agents-state-sorted",
            "agents-header-hover",
            "digest",
            "digest-first-open",
            "digest-busy-late",
            "digest-retained-pick",
            "digest-empty-flow",
            "digest-unavailable-flow",
            "digest-no-agents",
            "digest-allowance",
            "digest-allowance-tokens",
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
            "composer-empty",
            "composer-2",
            "composer-6",
            "composer-8",
            "header-usage",
            "unread-working",
            "unread-idle",
            "unread-waiting",
            "unread-squads",
            "unread-cleared",
            "unread-turn",
            "unread-core-final",
            "unread-core-capture",
            "unread-core-conflict",
        ]
        .into_iter()
        .chain(
            crate::board::conversation::outgoing::tests::captures::SCENES
                .iter()
                .copied(),
        ) {
            if !include(state) {
                continue;
            }
            for &width in widths {
                for height in [36, 8] {
                    let mut app = if matches!(
                        state,
                        "digest-first-open"
                            | "digest-busy-late"
                            | "digest-retained-pick"
                            | "digest-empty-flow"
                            | "digest-unavailable-flow"
                            | "digest-no-agents"
                    ) {
                        crate::board::digest_dashboard::tests::capture_case(state, look)
                    } else if state == "header-usage" {
                        metered(look)
                    } else if crate::board::conversation::outgoing::tests::captures::SCENES
                        .contains(&state)
                    {
                        crate::board::conversation::outgoing::tests::captures::fixture(
                            state, look, NOW,
                        )
                    } else {
                        capture_case(state, look)
                    };
                    seed_empty_held(&mut app);
                    let captured = capture_frame(&app, state, look_name, width, height, styles);
                    if state.starts_with("chat-") && width == 160 && height == 36 {
                        let text = captured["lines"]
                            .as_array()
                            .unwrap()
                            .iter()
                            .map(|line| line.as_str().unwrap())
                            .collect::<Vec<_>>()
                            .join("\n");
                        assert!(
                            text.contains(
                                crate::board::conversation::outgoing::tests::captures::expected(
                                    state
                                )
                            ),
                            "missing capture state {state}: {text}"
                        );
                    }
                    frames.push(captured);
                }
            }
        }
    }
    frames
}

fn chart_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        &crate::board::overview::chart::host::tests::cases::NAMES,
        |_| grid(&[60, 100, 103, 148, 200], &[51]),
        |state, look, width, _| {
            crate::board::overview::chart::host::tests::cases::board_case(state, look, width)
        },
        |_, _| {},
    )
}

/// All-key Settings and inert parameter previews use the actual board owner.
fn bindings_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        &[
            "bindings-list",
            "bindings-punctuation",
            "bindings-preview",
            "bindings-unavailable",
            "bindings-masked",
            "bindings-j-preset",
            "bindings-inventory-scrolled",
        ],
        |_| grid(&[160, 100, 80, 60], &[36, 8]),
        crate::board::settings::tests::host_action::capture_case,
        |_, _| {},
    )
}

/// Fixed NOW and UTC. History on the first sample has no packet or countdown,
/// and the oracle captures settled cells without replaying the motion cache.
fn live_board_frames(styles: &mut Styles) -> Vec<Value> {
    use crate::board::{flow, pulse, shell::OpsTab};
    scene_group(
        styles,
        &["live-providers", "live-activity", "live-flow"],
        |_| grid(&[160, 100, 60], &[36]),
        |scene, look, _, _| {
            let mut app = metered(look);
            pulse::tests::live(&mut app);
            app.local_zone = Some(jiff::tz::TimeZone::UTC);
            app.shell.tab = if scene == "live-activity" {
                OpsTab::Activity
            } else {
                OpsTab::Agents
            };
            if scene == "live-flow" {
                app.flow.open = true;
                app.flow.history = true;
                app.flow
                    .apply(Ok(flow::tests::traffic(NOW, 32)), std::time::Instant::now());
            }
            app
        },
        |_, _| {},
    )
}

/// Idle alert and the squad settings reached from the Workspace menu: additive scenes.
fn settings_menu_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        &[
            "idle-alert",
            "idle-alert-overview",
            "settings-menu",
            "settings-menu-pool",
            "squad-settings",
        ],
        |_| grid(&[160, 100, 80, 60], &[36]),
        |state, look, _, _| capture_case(state, look),
        |_, _| {},
    )
}

/// An agent in two squads (#7534): the ×2 mark with the footer line, the leave review of a
/// move into the other squad, and the notice once it left.
fn multi_squad_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        crate::board::workspace::moving::tests::MULTI_SQUAD_SCENES,
        |_| grid(&[160, 100, 60], &[36]),
        |scene, look, _, _| crate::board::workspace::moving::tests::multi_squad_scene(scene, look),
        |_, _| {},
    )
}

#[test]
#[ignore = "exports only the multi-squad scenes to HOME_ORACLE_OUT; never records fixtures"]
fn dump_multi_squad_oracle() {
    let path = std::env::var("HOME_ORACLE_OUT").expect("task-owned evidence path");
    let captured = crate::status::with_now_ms(NOW, || {
        let mut styles = Styles::default();
        let frames = multi_squad_frames(&mut styles);
        let styles = styles
            .0
            .into_iter()
            .map(|(text, id)| (id, text))
            .collect::<BTreeMap<_, _>>();
        json!({"styles": styles, "frames": frames})
    });
    fs::write(
        path,
        serde_json::to_string_pretty(&captured).unwrap() + "\n",
    )
    .unwrap();
}

/// The theme picker: all boards, a previewed base, a masked squad and its own scope.
fn theme_picker_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        &[
            "theme-picker",
            "theme-picker-preview",
            "theme-picker-masked",
            "theme-picker-squad",
        ],
        |_| grid(&[160, 80], &[36]),
        |state, look, _, _| capture_case(state, look),
        |_, _| {},
    )
}

#[test]
#[ignore = "exports only the theme picker scenes to HOME_ORACLE_OUT; never records fixtures"]
fn dump_theme_picker_oracle() {
    let path = std::env::var("HOME_ORACLE_OUT").expect("task-owned evidence path");
    let captured = crate::status::with_now_ms(NOW, || {
        let mut styles = Styles::default();
        let frames = theme_picker_frames(&mut styles);
        let styles = styles
            .0
            .into_iter()
            .map(|(text, id)| (id, text))
            .collect::<BTreeMap<_, _>>();
        json!({"styles": styles, "frames": frames})
    });
    fs::write(
        path,
        serde_json::to_string_pretty(&captured).unwrap() + "\n",
    )
    .unwrap();
}

fn settings_providers_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        &["settings-providers"],
        |_| grid(&[160, 100, 80, 60], &[36]),
        |_, look, _, _| crate::board::settings::tests::capture_providers(look),
        |_, _| {},
    )
}

/// Measure, the right column's summary view: an agent, a squad and the Agents chip.
#[inline(never)]
fn measure_frames(styles: &mut Styles) -> Vec<Value> {
    let mut frames = Vec::new();
    for (look_name, look) in looks() {
        for scene in ["measure-agent", "measure-squad"] {
            for width in [160, 100] {
                let mut app = crate::board::app::workspace::tests::populated_board(1, 24);
                app.view.as_mut().unwrap().look = look;
                crate::board::pulse::tests::published_hues(&mut app);
                let workspace = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
                for squad in &workspace.roster.squads {
                    workspace.squad_looks.insert(squad.room_id.clone(), look);
                }
                let member = workspace
                    .rows
                    .keys()
                    .find(|target| {
                        matches!(target, crate::board::workspace::OpsTarget::Member { .. })
                    })
                    .cloned()
                    .unwrap();
                let room = workspace.roster.squads[0].room_id.clone();
                app.shell.tab = crate::board::shell::OpsTab::Agents;
                app.right_tab = crate::board::shell::RightTab::Measure;
                crate::board::overview::capture::populate_lower_band(&mut app, "digest-rows");
                crate::board::overview::capture::populate_final(&mut app, "digest-rows");
                app.workspace.expanded.insert(room.clone());
                app.workspace.selected = Some(if scene == "measure-squad" {
                    crate::board::workspace::OpsTarget::Squad(room)
                } else {
                    member
                });
                app.workspace_reconcile();
                frames.push(capture_frame(&app, scene, look_name, width, 51, styles));
            }
        }
    }
    frames
}

/// Search has its own committed indicator and clear hit. These additive
/// scenes keep the existing unfiltered baseline independently frozen.
#[inline(never)]
fn search_frames(styles: &mut Styles) -> Vec<Value> {
    let mut frames = Vec::new();
    for (look_name, look) in looks() {
        for mode in ["tree"] {
            for state in ["matches", "empty"] {
                for width in [160, 100, 80] {
                    let mut app = crate::board::app::workspace::tests::populated_board(8, 28);
                    app.view.as_mut().unwrap().look = look;
                    let workspace =
                        &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
                    for squad in &workspace.roster.squads {
                        workspace.squad_looks.insert(squad.room_id.clone(), look);
                    }
                    app.shell.tab = crate::board::shell::OpsTab::Agents;
                    use ratatui::crossterm::event::{KeyCode, KeyEvent, KeyModifiers};
                    app.key(KeyEvent::new(KeyCode::Char('/'), KeyModifiers::NONE));
                    app.paste(if state == "matches" {
                        "agent-00007"
                    } else {
                        "no-such-agent"
                    });
                    app.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE));
                    let mut captured = capture_frame(
                        &app,
                        &format!("search-{mode}-{state}"),
                        look_name,
                        width,
                        36,
                        styles,
                    );
                    captured["stripHits"] =
                        json!(format!("{:?}", app.workspace_strip_hits.borrow()));
                    frames.push(captured);
                }
            }
        }
    }
    frames
}

/// Measure's `Exchanges · <range>` section with one, a few and many agents: additive scenes.
#[inline(never)]
fn measure_exchanges_frames(styles: &mut Styles) -> Vec<Value> {
    let mut frames = Vec::new();
    for (look_name, look) in looks() {
        for (scene, extra, flows) in [
            ("measure-exchanges-one", 0, &[][..]),
            (
                "measure-exchanges-three",
                2,
                &[(1, 2, 7), (2, 0, 3), (0, 1, 12)][..],
            ),
            (
                "measure-exchanges-many",
                8,
                &[(8, 7, 90), (7, 8, 80), (1, 2, 1), (0, 3, 4000), (3, 0, 2)][..],
            ),
        ] {
            for width in [200, 160, 140] {
                let mut app = capture_case("agents", look);
                crate::board::app::workspace::tests::measure_exchanges(&mut app, extra, flows);
                frames.push(capture_frame(&app, scene, look_name, width, 51, styles));
            }
        }
    }
    frames
}

/// Fixed activity-window and live-state scenes for decoded text, styles and hits.
#[inline(never)]
fn agents_activity_frames(styles: &mut Styles) -> Vec<Value> {
    use crate::board::workspace::OpsTarget;
    use crate::config::ActivityWindow;
    use std::time::{Duration, Instant};
    let states = [
        "activity-1m",
        "activity-5m",
        "activity-10m",
        "activity-1h",
        "activity-count-mid",
        "activity-count-settled",
        "activity-working",
        "tokens-5m-burning",
        "tokens-10m-quiet",
        "activity-row-flash",
        "activity-squad",
        "activity-motion-off",
        "activity-partial",
    ];
    let mut frames = Vec::new();
    for state in states {
        let window_ms = match state {
            "activity-1m" | "activity-partial" => 60_000,
            "activity-5m" => 300_000,
            "activity-10m" => 600_000,
            _ => 3_600_000,
        };
        // Keep the spinner at its original phase while placing the capture
        // about 60% through the current activity interval.
        let offset_ms: u64 = window_ms / 12 * 3 / 5;
        let scene_now = NOW + offset_ms.div_ceil(800) * 800;
        frames.extend(crate::status::with_now_ms(scene_now, || {
            scene_group(
                styles,
                &[state],
                |_| grid(&[160, 100, 80], &[36]),
                |state, look, width, height| {
                    let mut app = metered(look);
                    let window = match state {
                        "activity-1m" | "activity-partial" => ActivityWindow::Minute,
                        "activity-5m" => ActivityWindow::FiveMinutes,
                        "activity-10m" => ActivityWindow::TenMinutes,
                        _ => ActivityWindow::Hour,
                    };
                    let workspace =
                        &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
                    workspace.preferences.activity_window = window;
                    workspace.preferences.tok_range = match state {
                        "tokens-5m-burning" => crate::config::TokRange::FiveMinutes,
                        "tokens-10m-quiet" => crate::config::TokRange::TenMinutes,
                        _ => crate::config::TokRange::Hour,
                    };
                    workspace.preferences.motion_off = state == "activity-motion-off";
                    let member = workspace.roster.members.get_mut(MEMBER).unwrap();
                    member.activity.phase = crate::board::activity::Phase::Working;
                    member.activity.since_ms = Some(scene_now - 192_000);
                    if state == "activity-row-flash" {
                        app.workspace.selected = Some(OpsTarget::Squad(ROOM.into()));
                        workspace.roster.squads[0]
                            .member_states
                            .get_mut(MEMBER)
                            .unwrap()
                            .waiting = true;
                    }
                    if state == "activity-squad" {
                        app.workspace.expanded.clear();
                        app.workspace.selected = Some(OpsTarget::Squad(ROOM.into()));
                    }
                    app.overview_rows.borrow_mut().clear();
                    let now = Instant::now();
                    // A full synthetic hour exposes the glyph levels at every
                    // selected resolution. The partial scene puts a measured
                    // zero beside two low positive bars and keeps a separate gap.
                    let mut seed = crate::board::rate::tests::fixture_seeds(
                        &crate::board::rate::tests::history_fixture(),
                    )
                    .remove("a")
                    .unwrap()
                    .unwrap();
                    seed.from = NOW - 3_600_000;
                    seed.through = scene_now;
                    seed.available = Some(seed.from);
                    seed.sampled = Some(scene_now);
                    seed.buckets = (0..720)
                        .map(|i| {
                            let from = seed.from + i * 5_000;
                            let gap = match state {
                                "activity-1m" => i == 714,
                                "activity-5m" => (705..710).contains(&i),
                                "activity-10m" => (700..710).contains(&i),
                                "activity-partial" => i % 17 == 0,
                                _ => false,
                            };
                            let age = 719 - i;
                            let tokens = if state == "activity-partial" && i == 718 {
                                0
                            } else {
                                2 * (1 + age / 60 % 6) * (1 + age / 5 * 7 % 12) + age % 5
                            };
                            crate::board::rate::history::Slice {
                                from_ms: from,
                                to_ms: from + 5_000,
                                input_tokens: if gap { 0 } else { tokens },
                                output_tokens: 0,
                                cached_input_tokens: 0,
                                covered_ms: if gap { 0 } else { 5_000 },
                                complete: !gap,
                                gap,
                                discontinuous: false,
                                by_driver: if gap {
                                    Vec::new()
                                } else {
                                    vec![("codex".to_owned(), tokens)]
                                },
                            }
                        })
                        .collect();
                    for from in (NOW..seed.through).step_by(5_000) {
                        seed.buckets.push(crate::board::rate::history::Slice {
                            from_ms: from,
                            to_ms: (from + 5_000).min(scene_now),
                            input_tokens: 25,
                            output_tokens: 0,
                            cached_input_tokens: 0,
                            covered_ms: (scene_now - from).min(5_000),
                            complete: scene_now - from >= 5_000,
                            gap: false,
                            discontinuous: false,
                            by_driver: vec![("codex".to_owned(), 25)],
                        });
                    }
                    let seeds = std::collections::BTreeMap::from([(MEMBER.into(), Some(seed))]);
                    let mut view = app.view.take().unwrap();
                    view.home_rate.get_mut("product").unwrap().history = Some(seeds);
                    let mut snapshot = crate::board::app::tests::snapshot(ALL, json!([]));
                    snapshot.tabs = app.tabs.clone();
                    snapshot.view = Ok(view);
                    app.apply(snapshot);

                    if state == "tokens-5m-burning" || state == "activity-motion-off" {
                        app.agents_live.observe_burn(
                            std::collections::BTreeMap::from([(MEMBER.into(), Some(true))]),
                            now + Duration::from_secs(60),
                        );
                    }
                    if state == "activity-row-flash" {
                        let key = format!(
                            "{:?}",
                            OpsTarget::Member {
                                room_id: Some(ROOM.into()),
                                identity_id: MEMBER.into()
                            }
                        );
                        let future = now + Duration::from_secs(60);
                        app.agents_live
                            .row_flash(key.clone(), false, false, 0, true, future);
                        app.agents_live.row_flash(key, true, false, 0, true, future);
                    }
                    if state == "activity-count-mid" || state == "activity-count-settled" {
                        // Establish actual visible geometry, then place the count at a deterministic frame.
                        let mut terminal = Terminal::new(TestBackend::new(width, height)).unwrap();
                        terminal
                            .draw(|frame| crate::board::view::render(frame, &app))
                            .unwrap();
                        if let Some(target) = app.overview_member_usage(MEMBER) {
                            let key = format!("agents:member:{MEMBER}:range:1h");
                            let mut counters = app.home_counters.borrow_mut();
                            let mut start = target;
                            start.tokens /= 2;
                            counters.live_value(key.clone(), Some(start), false, now);
                            counters.live_value(key, Some(target), false, now);
                            counters.tick(
                                now + if state == "activity-count-mid" {
                                    Duration::from_millis(250)
                                } else {
                                    Duration::from_millis(800)
                                },
                            );
                        }
                    }
                    app
                },
                |captured, app| {
                    captured["stripHits"] =
                        json!(format!("{:?}", app.workspace_strip_hits.borrow()))
                },
            )
        }));
    }
    let look_order = ["tmt", "tmt-light", "terminal", "NO_COLOR"];
    frames.sort_by_key(|frame| {
        let look = frame["look"].as_str().unwrap();
        let state = frame["state"].as_str().unwrap();
        (
            look_order.iter().position(|name| *name == look).unwrap(),
            states.iter().position(|name| *name == state).unwrap(),
            std::cmp::Reverse(frame["width"].as_u64().unwrap()),
        )
    });
    frames
}

/// Provider-form read-only views and user-owned answer dialogs.
fn provider_form_frames(styles: &mut Styles) -> Vec<Value> {
    provider_form_scenes(
        styles,
        &[
            "form-question",
            "form-plan",
            "form-permission",
            "form-truncated",
            "form-two",
        ],
    )
}

fn provider_form_scenes(styles: &mut Styles, scenes: &[&str]) -> Vec<Value> {
    scene_group(
        styles,
        scenes,
        |_| grid(&[160, 100], &[36]),
        |state, look, _, _| {
            let mut app = capture_case("overview", look);
            let mut question = json!({
                "formId":"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", "identityId":MEMBER,
                "openedMs":NOW - 1000, "kind":"question", "truncated":state == "form-truncated",
                "answerable":state != "form-truncated", "answerIn":if state == "form-truncated" {"terminal"} else {"client"},
                "questions":[{"text":"Which approach?", "choice":"single", "options":[{"label":"First"},{"label":"Second"}], "freeText":false}]
            });
            if state == "form-question" {
                question["questions"] = json!([
                    {"header":"Approach","text":"Which approach?","choice":"single",
                     "options":[{"label":"Use the cached result","description":"Keeps the current view"},{"label":"Recompute"}],"freeText":false},
                    {"header":"Evidence","text":"Which checks should run?","choice":"multiple",
                     "options":[{"label":"Focused tests"},{"label":"Whole suite"}],"freeText":true}
                ]);
            }
            let plan = json!({"formId":"bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb", "identityId":MEMBER,
                "openedMs":NOW - 500, "kind":"planApproval", "plan":"Review the plan before proceeding.",
                "truncated":false, "answerable":true, "answerIn":"client"});
            let permission = json!({"formId":"cccccccc-cccc-4ccc-8ccc-cccccccccccc", "identityId":MEMBER,
                "openedMs":NOW - 500, "kind":"permission", "tool":{"name":"Shell", "summary":"Run the requested command?"},
                "truncated":false, "answerable":false, "answerIn":"terminal"});
            let forms = match state {
                "form-plan" => vec![plan.clone()],
                "form-permission" => vec![permission],
                "form-two" => vec![question, plan],
                _ => vec![question],
            };
            app.view
                .as_mut()
                .unwrap()
                .home
                .as_mut()
                .unwrap()
                .workspace
                .forms = crate::board::workspace::observe::provider_forms(&json!({"forms":forms}));
            app.view
                .as_mut()
                .unwrap()
                .home
                .as_mut()
                .unwrap()
                .workspace
                .forms_stale = state == "form-truncated";
            if matches!(state, "form-question" | "form-plan" | "form-two") {
                use ratatui::crossterm::event::{KeyCode, KeyEvent, KeyModifiers};
                let press = |app: &mut App, code| app.key(KeyEvent::new(code, KeyModifiers::NONE));
                crate::board::app::workspace::tests::focus_talk_fixture(&mut app);
                assert_eq!(
                    press(&mut app, KeyCode::Char('f')),
                    crate::board::app::Effect::None
                );
                assert!(
                    app.modal_open(),
                    "the {state} fixture opens an answer action"
                );
                if state == "form-two" {
                    // Pick the first form, choose an option, and dispatch without calling Core.
                    for key in [
                        KeyCode::Enter,
                        KeyCode::Right,
                        KeyCode::Down,
                        KeyCode::Down,
                        KeyCode::Left,
                    ] {
                        assert_eq!(press(&mut app, key), crate::board::app::Effect::None);
                    }
                    assert!(matches!(
                        press(&mut app, KeyCode::Enter),
                        crate::board::app::Effect::AnswerProviderForm(_)
                    ));
                }
            }
            app
        },
        |captured, app| {
            captured["stripHits"] = json!(format!("{:?}", app.workspace_strip_hits.borrow()));
            if let Some(hit) = app.provider_answer.action_hit.get() {
                captured["formAnswerHit"] = json!([hit.x, hit.y, hit.width, hit.height]);
            }
        },
    )
}

#[test]
#[ignore = "exports only the 16 provider answer dialogs to HOME_ORACLE_OUT; never records fixtures"]
fn dump_provider_answer_dialogs() {
    crate::status::with_now_ms(NOW, || {
        let mut styles = Styles::default();
        let frames = provider_form_scenes(&mut styles, &["form-question", "form-plan"]);
        assert_eq!(frames.len(), 16);
        let styles = styles
            .0
            .into_iter()
            .map(|(text, id)| (id, text))
            .collect::<BTreeMap<_, _>>();
        fs::write(
            std::env::var("HOME_ORACLE_OUT").expect("task-owned evidence path"),
            serde_json::to_string_pretty(&json!({"styles": styles, "frames": frames})).unwrap()
                + "\n",
        )
        .unwrap();
    });
}

/// A Talk draft and the shared Run window, with replayed worker events.
fn talk_run_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        &[
            "talk-run-marker",
            "talk-run-running",
            "talk-run-result",
            "talk-run-closed",
            "talk-run-failed-stderr",
            "talk-run-long-scrolled",
        ],
        |_| grid(&[160, 100], &[36]),
        |state, look, width, _| {
            crate::board::standalone::scenes::capture_talk_run(state, look, width)
        },
        |captured, app| {
            captured["stripHits"] = json!(format!("{:?}", app.workspace_strip_hits.borrow()));
            if matches!(
                captured["state"].as_str(),
                Some("talk-run-failed-stderr" | "talk-run-long-scrolled")
            ) {
                captured["runHits"] = crate::board::standalone::scenes::run_hits(app);
            }
        },
    )
}

/// Paste attachments and forms share their scene owner with decoded review.
fn paste_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        crate::board::composer::paste::tests::SCENES,
        |state| {
            grid(
                &[160, 100, 80],
                &[crate::board::composer::paste::tests::capture_height(state)],
            )
        },
        crate::board::composer::paste::tests::capture_case,
        |captured, app| {
            captured["paste"] = crate::board::composer::paste::tests::capture_metadata(app);
        },
    )
}

/// Member terminals in the Talk mention picker and in a sent message (#7189).
fn terminal_mention_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        crate::board::mentions::tests::TERMINAL_SCENES,
        |_| grid(&[160, 100, 80], &[36]),
        crate::board::mentions::tests::terminal_scene,
        |_, _| {},
    )
}

/// Dropped files become chips in the same composer; the scenes use fixed, synthetic paths.
fn file_chip_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        crate::board::composer::files::tests::SCENES,
        |state| {
            grid(
                &[160, 100, 80],
                &[if state == "file-tiny" { 8 } else { 36 }],
            )
        },
        crate::board::composer::files::tests::capture_case,
        |captured, app| {
            captured["files"] = crate::board::composer::files::tests::capture_metadata(app);
        },
    )
}

/// Inline quote and answer placement uses the existing paste/file fold owner.
fn quote_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        crate::board::composer::tests::QUOTE_SCENES,
        |state| {
            grid(
                &[160, 100, 80, 60],
                &[if state == "quote-tiny" { 8 } else { 36 }],
            )
        },
        crate::board::composer::tests::quote_capture_case,
        |captured, app| {
            captured["quotes"] = crate::board::composer::tests::quote_capture_metadata(app);
        },
    )
}

/// A link in the chat opens a small popover; the address is fixed and synthetic.
fn link_popover_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        crate::board::member_links::popover::SCENES,
        |_| grid(&[160, 100, 60], &[36]),
        crate::board::member_links::popover::capture_case,
        |frame, app| {
            if matches!(
                frame["state"].as_str(),
                Some("command-forms" | "command-popover" | "command-prefilled")
            ) {
                frame["commandHits"] =
                    crate::board::member_links::popover::capture_command_hits(app);
            }
        },
    )
}

fn fence_copy_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        crate::board::member_links::tests::FENCE_SCENES,
        |_| grid(&[160, 100], &[36]),
        crate::board::member_links::tests::capture_fence_case,
        |frame, app| {
            frame["references"] = json!(crate::board::member_links::tests::capture_reference_hits(
                app
            ));
        },
    )
}

fn link_file_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        crate::board::member_links::tests::FILE_SCENES,
        |_| grid(&[160, 100, 80, 60], &[36]),
        crate::board::member_links::tests::capture_file_case,
        |captured, app| {
            captured["references"] = json!(
                crate::board::member_links::tests::capture_reference_hits(app)
            );
        },
    )
}

/// The Talk pane's live screen of the selected agent, in each state it can be in.
fn talk_screen_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        crate::board::conversation::screen::tests::SCENES,
        |_| grid(&[160, 100, 60], &[40]),
        crate::board::conversation::screen::tests::capture_case,
        |_, _| {},
    )
}

/// One loading mark or a retained conversation plus its refresh status,
/// then a single complete publication through the real selected owner.
fn conversation_refresh_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        &crate::board::conversation::tests::refresh::SCENES,
        |_| grid(&[160, 100, 80, 60], &[36, 8]),
        crate::board::conversation::tests::refresh::capture_case,
        |_, _| {},
    )
}

/// Exact reported Markdown sources through the live conversation projection.
fn markdown_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        &crate::board::conversation::tests::markdown_packet::REPORTED_SCENES,
        |_| grid(&[160, 100, 80, 60], &[36]),
        |scene, look, _, _| {
            crate::board::conversation::tests::markdown_packet::reported_case(scene, look)
        },
        |_, _| {},
    )
}

/// A drag selection and the Selection menu opened below its end.
#[inline(never)]
fn selection_frames(styles: &mut Styles) -> Vec<Value> {
    let mut frames = Vec::new();
    for (look_name, look) in looks() {
        for scene in crate::board::conversation::source::scenes::SCENES {
            let app = crate::board::conversation::source::scenes::capture_case(scene, look);
            let (width, height) = crate::board::conversation::source::scenes::size(scene);
            frames.push(capture_frame(&app, scene, look_name, width, height, styles));
        }
    }
    frames
}

fn member_session_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        crate::board::member_session::tests::SCENES,
        |_| grid(&[160, 100, 80, 60], &[36, 8]),
        |scene, look, _, _| crate::board::member_session::tests::capture_case(scene, look),
        |captured, app| {
            if app.member_session.is_some() {
                captured["session"] = crate::board::member_session::tests::capture_metadata(app);
            }
        },
    )
}

/// The Checklist chip once its read has answered: additive scenes.
fn checklist_chip_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        crate::board::conversation_checklist::tests::SCENES,
        |_| grid(&[100, 80], &[36]),
        |scene, look, _, _| crate::board::conversation_checklist::tests::capture_case(scene, look),
        |_, _| {},
    )
}

/// The conversation checklist overlay: additive scenes.
#[inline(never)]
fn checklist_overlay_frames(styles: &mut Styles) -> Vec<Value> {
    let mut frames = Vec::new();
    for (look_name, look) in looks() {
        for scene in crate::board::conversation_checklist::tests::overlay::LIST_SCENES {
            // The list also paints where its title, host and author give way.
            let widths: &[u16] = if *scene == "notes-list" {
                &[100, 160, 60]
            } else if matches!(*scene, "notes-ask-waiting" | "notes-ask-updated") {
                &[100, 160]
            } else {
                &[100]
            };
            for width in widths {
                let app =
                    crate::board::conversation_checklist::tests::overlay::list_case(scene, look);
                frames.push(capture_frame(&app, scene, look_name, *width, 36, styles));
            }
        }
    }
    frames
}

/// Checklist references in the composer, transcript, and retained quote draft.
fn checklist_reference_frames(styles: &mut Styles) -> Vec<Value> {
    use crate::board::conversation_checklist::tests::overlay::{REFERENCE_SCENES, reference_case};

    scene_group(
        styles,
        REFERENCE_SCENES,
        |_| grid(&[160, 100], &[36]),
        reference_case,
        |captured, app| {
            if captured["state"] == "notes-reference-menu"
                || captured["state"] == "work-reference-menu"
            {
                captured["references"] = json!(
                    crate::board::member_links::tests::capture_reference_hits(app)
                );
            }
        },
    )
}

fn colab_picker_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        &["colab-page-picker", "colab-todo-picker"],
        |_| grid(&[160, 100, 80, 60], &[36]),
        crate::board::conversation_checklist::tests::overlay::reference_case,
        |_, _| {},
    )
}

#[test]
fn checklist_reference_scene_rows_show_the_actual_interactions() {
    let frames = checklist_reference_frames(&mut Styles::default());
    assert_eq!(frames.len(), 32);
    for frame in frames {
        let lines = frame["lines"].as_array().unwrap();
        let has_line = |text: &str| {
            lines
                .iter()
                .any(|line| line.as_str().unwrap().contains(text))
        };
        let expected: &[&str] = match frame["state"].as_str().unwrap() {
            "notes-reference-completion" => &[
                "TUI-12 Terminal resize",
                "Resize details",
                "Colab · # pages and sections",
            ],
            "work-reference-menu" => &[
                "Please review #TUI-13 Check narrow pane.",
                "Open in Colab",
                "Copy number",
            ],
            "notes-reference-menu" => &[
                "Please review #Check release notes (a72c).",
                "Open in checklist",
            ],
            "notes-reference-draft" if frame["look"] == "NO_COLOR" => &[
                "Please take a look.",
                "[Quote Checklist: #Check release notes (a72c) x]",
            ],
            "notes-reference-draft" => &[
                "Please take a look.",
                "Quote · Checklist: #Check release notes (a72c)",
            ],
            state => panic!("unexpected checklist reference scene {state}"),
        };
        for text in expected {
            assert!(
                has_line(text),
                "missing {text:?} in {} {}x{} {}: {lines:?}",
                frame["state"],
                frame["width"],
                frame["height"],
                frame["look"]
            );
        }
    }
}

/// One turn that answered three sends, painted under the last of them: additive scenes.
fn one_turn_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        &crate::board::conversation::outgoing::tests::captures::ONE_TURN_SCENES,
        |_| grid(&[100, 80], &[51]),
        |scene, look, _, _| {
            crate::board::conversation::outgoing::tests::captures::one_turn_scene(scene, look, NOW)
        },
        |_, _| {},
    )
}

/// The running versions in the header and Help: additive scenes.
fn versions_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        crate::board::versions::tests::SCENES,
        |_| grid(&[150, 80], &[36]),
        |scene, look, width, _| crate::board::versions::tests::capture_case(scene, look, width),
        |_, _| {},
    )
}

fn new_member_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        crate::board::new_member::tests::captures::SCENES,
        |scene| {
            if scene.starts_with("edit-") {
                grid(&[60, 100, 160], &[36, 8])
            } else {
                grid(&[80, 150], &[43, 8])
            }
        },
        |scene, look, _, _| crate::board::new_member::tests::captures::case(scene, look),
        |captured, app| {
            captured["newMember"] = crate::board::new_member::tests::captures::metadata(app);
        },
    )
}

/// Recipient skills menu, including clipped height and every standard width.
fn skills_picker_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        crate::board::skills::tests::SCENES,
        |_| grid(&[160, 120, 100, 80, 60], &[36, 8]),
        |scene, look, _, _| crate::board::skills::tests::capture_case(scene, look),
        |_, _| {},
    )
}

/// The unread count under the pointer: one additive scene, appended so the style table keeps its order.
fn unread_hover_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        &["unread-chip-hover"],
        |_| grid(&[160, 100, 80, 60], &[36]),
        |state, look, _, _| capture_case(state, look),
        |_, _| {},
    )
}

/// The `tmt/` mention picker with three matching agents, one chosen.
fn mention_picker_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        crate::board::mentions::tests::SCENES,
        |_| grid(&[100, 60], &[36]),
        |state, look, _, _| crate::board::mentions::tests::capture_case(state, look),
        |_, _| {},
    )
}

#[inline(never)]
fn checklist_capture_frames(styles: &mut Styles) -> Vec<Value> {
    let mut frames = Vec::new();
    for (look_name, look) in looks() {
        for scene in crate::board::conversation_checklist::tests::captures::SCENES {
            for (width, height) in [(160, 36), (120, 40), (100, 32)] {
                let app = crate::board::conversation_checklist::tests::captures::case(scene, look);
                frames.push(capture_frame(&app, scene, look_name, width, height, styles));
            }
        }
        for scene in crate::board::conversation_checklist::tests::captures::ROOM_SCENES {
            for (width, height) in [(160, 36), (100, 36), (80, 36), (60, 36)] {
                let app =
                    crate::board::conversation_checklist::tests::captures::room_case(scene, look);
                let mut captured = capture_frame(&app, scene, look_name, width, height, styles);
                captured["stripHits"] = json!(format!("{:?}", app.workspace_strip_hits.borrow()));
                frames.push(captured);
            }
        }
    }
    frames
}

fn action_needed_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        &["action-needed"],
        |_| vec![(160, 36), (120, 40), (100, 32)],
        |_, look, _, _| crate::board::recovery::tests::action_needed_case(look),
        |_, _| {},
    )
}

#[inline(never)]
fn digest_owner_frames(styles: &mut Styles) -> Vec<Value> {
    let mut frames = Vec::new();
    for (look_name, look) in looks() {
        for scene in [
            "owner-none",
            "owner-card",
            "owner-applied",
            "owner-conflict",
        ] {
            for width in [240, 160, 100] {
                let app = crate::board::orchestration::tests::captures::owner_case(scene, look);
                frames.push(capture_frame(&app, scene, look_name, width, 36, styles));
            }
        }
    }
    frames
}

fn activity_frames(styles: &mut Styles) -> Vec<Value> {
    let scenes = [
        ("activity-loading", "orchestration-loading"),
        ("activity-overview", "orchestration-roster"),
        ("activity-populated", "orchestration-roster"),
        ("activity-why-resolved", "activity-why-resolved"),
        ("activity-plan-preview", "orchestration-plans"),
        ("activity-why", "orchestration-why"),
        ("activity-preview", "orchestration-preview"),
        ("activity-jobs", "orchestration-jobs"),
        ("activity-plan-edit", "orchestration-plans"),
        ("activity-cell-selected", "orchestration-roster"),
        ("activity-rule-selected", "orchestration-plans"),
    ];
    let mut frames = Vec::new();
    for (look_name, look) in looks() {
        for (scene, fixture) in scenes {
            for width in [240, 160, 100] {
                let mut app = crate::board::orchestration::tests::captures::case(fixture, look);
                if scene == "activity-populated" {
                    let mut populated = crate::board::digest_dashboard::tests::impact::capture_case(
                        "digest-spec",
                        look,
                    );
                    populated.orchestration = app.orchestration;
                    app = populated;
                } else if scene == "activity-plan-preview" {
                    app = crate::board::orchestration::plan_form::preview_case(look);
                } else if scene == "activity-plan-edit" {
                    app.activity_plan_open(false);
                } else if scene == "activity-rule-selected" {
                    crate::board::orchestration::tests::captures::share_night_ids(&mut app);
                } else if scene == "activity-cell-selected" {
                    app.orchestration.section = crate::board::orchestration::Section::Matrix;
                }
                let mut captured = capture_frame(&app, scene, look_name, width, 36, styles);
                captured["activityFocus"] = json!(format!("{:?}", app.orchestration.focus()));
                captured["activityHits"] = json!(format!("{:?}", app.orchestration.hits.borrow()));
                let expected: &[&str] = match scene {
                    "activity-populated" => {
                        &["TOK saved", "≈ $", "lasts past reset", "out ", "· used "]
                    }
                    "activity-why-resolved" => &["Why ·", "Quiet hours"],
                    "activity-plan-preview" => &[
                        "Affects 2 agents",
                        "batch 30m → batch 5m",
                        "leads only → anyone",
                        "[ ]",
                    ],
                    "activity-cell-selected" => {
                        &["Who can talk to whom", "· this cell", "Esc back to"]
                    }
                    "activity-rule-selected" => {
                        &["Rules · Jobs", "· what this rule does", "Sets      "]
                    }
                    "activity-jobs" => &["Rules · Jobs"],
                    _ => &[],
                };
                let lines = captured["lines"].as_array().unwrap();
                if scene == "activity-rule-selected" && width >= 120 {
                    // The Agents list, at the left edge, marks the rule's agents too.
                    assert!(
                        lines
                            .iter()
                            .any(|line| line.as_str().is_some_and(|l| l.starts_with("▌ night-1"))),
                        "{scene} / {look_name} / {width}: the Agents list marks night-1\n{}",
                        lines
                            .iter()
                            .filter_map(|line| line.as_str())
                            .collect::<Vec<_>>()
                            .join("\n")
                    );
                }
                for word in expected {
                    assert!(
                        lines
                            .iter()
                            .any(|line| line.as_str().is_some_and(|line| line.contains(word))),
                        "{scene} / {look_name} / {width}: missing {word:?}\n{}",
                        lines
                            .iter()
                            .filter_map(|line| line.as_str())
                            .collect::<Vec<_>>()
                            .join("\n")
                    );
                }
                frames.push(captured);
            }
        }
    }
    frames
}

#[inline(never)]
fn activity_matrix_frames(styles: &mut Styles) -> Vec<Value> {
    use crate::board::orchestration::tests::captures::{ROUTE_SCENES, route_case};
    let (look_name, look) = looks()[0];
    let mut frames = Vec::new();
    for &scene in ROUTE_SCENES {
        for width in [240, 160, 100] {
            let app = route_case(scene, look);
            let mut frame = capture_frame(&app, scene, look_name, width, 36, styles);
            frame["activityHits"] = json!(format!("{:?}", app.orchestration.hits.borrow()));
            frames.push(frame);
        }
    }
    let narrow = route_case("activity-matrix-restricted", look);
    frames.push(capture_frame(
        &narrow,
        "activity-matrix-narrow",
        look_name,
        80,
        36,
        styles,
    ));
    frames
}

/// Preserve the short viewport with a selection beyond the first row and column.
#[inline(never)]
fn matrix_roster_frames(styles: &mut Styles) -> Vec<Value> {
    use crate::board::orchestration;
    let scene = "orchestration-roster";
    let mut frames = Vec::new();
    for (look_name, look) in looks() {
        for width in [160, 100, 80, 60] {
            for height in [36, 8] {
                let mut app = orchestration::tests::captures::case(scene, look);
                app.orchestration.section = orchestration::Section::Matrix;
                let mut captured = capture_frame(&app, scene, look_name, width, height, styles);
                captured["activityHits"] = json!(format!("{:?}", app.orchestration.hits.borrow()));
                frames.push(captured);
            }
        }
    }
    frames
}

fn opening_frames(styles: &mut Styles) -> Vec<Value> {
    use crate::board::shell::OpsTab;
    use tmt_cli_style::{Base, Depth, Theme};

    let mut frames = Vec::new();
    for (name, depth) in [("terminal", Depth::Ansi16), ("NO_COLOR", Depth::None)] {
        let look = crate::look::Look {
            theme: Theme::new(Base::Terminal),
            depth,
        };
        for (state, tab) in [
            ("opening-cold", None),
            ("opening-reload", Some(OpsTab::Activity)),
        ] {
            for (width, height) in [(160, 36), (100, 24), (60, 8)] {
                let mut terminal = Terminal::new(TestBackend::new(width, height)).unwrap();
                terminal
                    .draw(|frame| crate::board::view::opening(frame, look, tab))
                    .unwrap();
                let mut frame = buffer_json(terminal.backend().buffer(), styles);
                frame["state"] = json!(state);
                frame["look"] = json!(name);
                frame["width"] = json!(width);
                frame["height"] = json!(height);
                // Opening takes no App and cannot publish any interactive regions.
                frame["hits"] = json!("[]");
                frame["tabs"] = json!("[]");
                frame["actions"] = json!("[]");
                frame["input"] = json!("None");
                frames.push(frame);
            }
        }
    }
    frames
}

fn kept_replies_frames(styles: &mut Styles) -> Vec<Value> {
    let mut frames = Vec::new();
    for (look_name, look) in looks() {
        for &scene in crate::board::kept_replies::tests::HOME_SCENES {
            let sizes: &[(u16, u16)] = if scene == "kept-reply-yield" {
                &[(100, 20)]
            } else {
                &[(160, 36), (100, 36)]
            };
            for &(width, height) in sizes {
                let app = crate::board::kept_replies::tests::home_scene(scene, look, NOW);
                frames.push(capture_frame(&app, scene, look_name, width, height, styles));
            }
        }
    }
    frames
}

fn held_frames(styles: &mut Styles) -> Vec<Value> {
    use crate::board::digest::held::tests::{SCENES, scene};
    let mut frames = Vec::new();
    for (look_name, look) in looks() {
        for &state in SCENES {
            for width in [160, 88] {
                let app = scene(state, look, NOW, width);
                frames.push(capture_frame(&app, state, look_name, width, 36, styles));
            }
        }
    }
    frames
}

/// The Activity tab with the Digest spec's populated summary over the roster's matrix.
fn activity_populated(look: crate::look::Look) -> App {
    let mut app = crate::board::digest_dashboard::tests::impact::capture_case("digest-spec", look);
    app.orchestration =
        crate::board::orchestration::tests::captures::case("orchestration-roster", look)
            .orchestration;
    app
}

/// The narrowest two-column Agents and Activity frames, at the tallest and shortest heights
/// that keep the rule under the tab strip, and Activity on both sides of the width where its
/// summary band moves into the left column.
fn two_column_frames(styles: &mut Styles) -> Vec<Value> {
    let mut frames = Vec::new();
    for (look_name, look) in looks() {
        for height in [36, 24] {
            let app = crate::board::work_references::tests::agents_work(look);
            frames.push(capture_frame(
                &app,
                "agents-work",
                look_name,
                120,
                height,
                styles,
            ));
            frames.push(capture_frame(
                &activity_populated(look),
                "activity-populated",
                look_name,
                120,
                height,
                styles,
            ));
        }
        for width in [199, 200] {
            frames.push(capture_frame(
                &activity_populated(look),
                "activity-populated",
                look_name,
                width,
                36,
                styles,
            ));
        }
    }
    frames
}

/// Ben's width: the bands in the left column from 180 (#7253).
fn bands_in_column_188_frames(styles: &mut Styles) -> Vec<Value> {
    looks()
        .into_iter()
        .map(|(look_name, look)| {
            capture_frame(
                &activity_populated(look),
                "activity-populated",
                look_name,
                188,
                36,
                styles,
            )
        })
        .collect()
}

fn agents_work_frames(styles: &mut Styles) -> Vec<Value> {
    let mut frames = Vec::new();
    for (look_name, look) in looks() {
        for width in [160, 100, 60] {
            let app = crate::board::work_references::tests::agents_work(look);
            frames.push(capture_frame(
                &app,
                "agents-work",
                look_name,
                width,
                36,
                styles,
            ));
        }
    }
    frames
}

fn digest_impact_frames(styles: &mut Styles) -> Vec<Value> {
    let mut frames = Vec::new();
    for (look_name, look) in looks() {
        for scene in crate::board::digest_dashboard::tests::impact::SCENES {
            let sizes: &[(u16, u16)] = if *scene == "digest-spec" {
                &[(160, 36), (100, 36)]
            } else {
                &[(160, 50), (120, 40), (100, 32)]
            };
            for &(width, height) in sizes {
                frames.push(digest_impact_frame(
                    scene, look_name, look, width, height, styles,
                ));
            }
        }
    }
    frames.extend(allowance_budget_frames(styles));
    frames
}

fn allowance_budget_frames(styles: &mut Styles) -> Vec<Value> {
    let mut frames = Vec::new();
    for (look_name, look) in looks() {
        let app = crate::board::digest_dashboard::tests::allowance::budget_fixture(look);
        for width in [160, 80] {
            frames.push(capture_frame(
                &app,
                "digest-allowance-budgets",
                look_name,
                width,
                36,
                styles,
            ));
        }
    }
    frames
}

#[test]
#[ignore = "exports the budget scene to HOME_ORACLE_OUT without recording"]
fn dump_allowance_budget_oracle() {
    let path = std::env::var("HOME_ORACLE_OUT").expect("task-owned evidence path");
    let captured = crate::status::with_now_ms(1_791_600_000_000, || {
        let mut styles = Styles::default();
        let frames = allowance_budget_frames(&mut styles);
        let (name, look) = looks()[0];
        let mut app = crate::board::digest_dashboard::tests::allowance::budget_fixture(look);
        app.open_estimate_basis();
        let details = capture_frame(
            &app,
            "digest-allowance-budget-details",
            name,
            160,
            70,
            &mut styles,
        );
        let styles = styles
            .0
            .into_iter()
            .map(|(cell, id)| (id, cell))
            .collect::<BTreeMap<_, _>>();
        json!({"styles": styles, "frames": frames, "details": details})
    });
    fs::write(
        path,
        serde_json::to_string_pretty(&captured).unwrap() + "\n",
    )
    .unwrap();
}

fn digest_impact_frame(
    scene: &str,
    look_name: &str,
    look: crate::look::Look,
    width: u16,
    height: u16,
    styles: &mut Styles,
) -> Value {
    let mut app = crate::board::digest_dashboard::tests::impact::capture_case(scene, look);
    if scene == "impact-basis" {
        let _ = capture_frame(&app, scene, look_name, width, height, styles);
        app.choose(crate::board::app::Choice::DigestBasis);
    }
    let mut captured = capture_frame(&app, scene, look_name, width, height, styles);
    captured["stripHits"] = json!(format!("{:?}", app.workspace_strip_hits.borrow()));
    captured
}

#[test]
#[ignore = "exports the four wide Digest spec looks to HOME_ORACLE_OUT without recording"]
fn dump_digest_saved_wide() {
    let document = crate::status::with_now_ms(NOW, || {
        let mut styles = Styles::default();
        let frames: Vec<_> = looks()
            .into_iter()
            .map(|(name, look)| {
                digest_impact_frame("digest-spec", name, look, 160, 36, &mut styles)
            })
            .collect();
        let styles: BTreeMap<_, _> = styles.0.into_iter().map(|(text, id)| (id, text)).collect();
        json!({"styles": styles, "frames": frames})
    });
    fs::write(
        std::env::var("HOME_ORACLE_OUT").expect("task-owned evidence path"),
        serde_json::to_string_pretty(&document).unwrap() + "\n",
    )
    .unwrap();
}

fn answer_paging_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        &crate::board::conversation::tests::answer_paging::SCENES,
        |_| grid(&[160, 100, 80, 60], &[36]),
        |scene, look, _, _| {
            crate::board::conversation::tests::answer_paging::capture_case(scene, look)
        },
        |_, _| {},
    )
}

/// Jump to latest (#5920) over a committed timeline: scrolled up after new messages arrived,
/// and a pane too short for the box.
fn jump_latest_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        &crate::board::conversation::timeline::tests::JUMP_SCENES,
        |scene| {
            if scene == "jump-latest-short" {
                grid(&[160, 60], &[16])
            } else {
                grid(&[160, 100, 60], &[36])
            }
        },
        |scene, look, _, _| crate::board::conversation::timeline::tests::jump_capture(scene, look),
        |_, _| {},
    )
}

fn keep_message_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        &crate::board::conversation::timeline::tests::KEEP_SCENES,
        |_| grid(&[160, 100], &[36]),
        |scene, look, _, _| crate::board::conversation::timeline::tests::keep_capture(scene, look),
        |_, _| {},
    )
}

fn checklist_activity_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        crate::board::conversation_checklist::tests::activity_scenes::SCENES,
        |_| grid(&[160, 100, 80, 60], &[36]),
        |scene, look, _, _| {
            crate::board::conversation_checklist::tests::activity_scenes::capture_case(scene, look)
        },
        |_, _| {},
    )
}

fn timeline_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        crate::board::conversation::timeline::tests::SCENES,
        |_| grid(&[160, 80], &[50, 8]),
        |scene, look, _, _| crate::board::conversation::timeline::tests::capture_case(scene, look),
        |_, _| {},
    )
}

fn snapshot_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        &[
            "snapshots-generations",
            "snapshots-generation-preview",
            "snapshots-save-latest",
            "snapshots-save-reopened",
        ],
        |_| grid(&[150, 80], &[43]),
        |scene, look, _, _| crate::board::recovery::tests::generation_case(scene, look),
        |_, _| {},
    )
}

/// The quota Details modal with its times in a pinned local zone.
fn quota_details_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        super::limits::QUOTA_SCENES,
        |_| grid(&[100, 40], &[24]),
        |scene, look, _, _| super::limits::quota_case(scene, look),
        |_, _| {},
    )
}

/// The Unread overlay: both scopes, loading and a failed agent read.
fn unread_overlay_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        crate::board::unread_overlay::tests::SCENES,
        |_| {
            vec![
                (100, 36),
                (60, 36),
                (160, 50),
                (120, 40),
                (100, 32),
                (80, 30),
                (99, 32),
                (100, 8),
            ]
        },
        |scene, look, _, _| crate::board::unread_overlay::tests::capture_case(scene, look),
        |_, _| {},
    )
}

/// Hidden squads as the Agents list's last group, and the scope chip (#5643).
fn visibility_frames(styles: &mut Styles) -> Vec<Value> {
    scene_group(
        styles,
        crate::board::app::workspace::tests::VISIBILITY_SCENES,
        |_| grid(&[160, 100], &[36]),
        |state, look, _, _| {
            crate::board::app::workspace::tests::visibility_capture_case(state, look)
        },
        |_, _| {},
    )
}

fn account_limits_frames(styles: &mut Styles) -> Vec<Value> {
    use crate::board::limits::{
        Current, Provider, Standing,
        observation::{Account, Report},
    };
    scene_group(
        styles,
        &[
            "account-known",
            "account-waiting",
            "account-expired",
            "account-short",
            "account-multi",
            "account-details",
        ],
        |_| grid(&[160, 120, 100, 80], &[40, 8]),
        |state, look, _, _| {
            let mut app = metered(look);
            let account = Account {
                key: "0123456789ab".into(),
                label: "work".into(),
            };
            let mut windows =
                vec![json!({"windowMinutes":300,"usedPercent":8.0,"resetsAtMs":NOW+3_600_000})];
            if state != "account-short" {
                windows.push(
                    json!({"windowMinutes":10080,"usedPercent":60.0,"resetsAtMs":NOW+86_400_000}),
                );
            }
            let report=Report::read(&json!({"observedAtMs":NOW-60_000,"account":{"key":account.key,"label":account.label},"windows":windows})).unwrap();
            let current = match state {
                "account-waiting" | "account-details" => Current::Waiting,
                "account-expired" => Current::Expired,
                _ => Current::Reported(report),
            };
            let mut rows = vec![Standing {
                provider: Provider::named("claude").with_account(&account),
                current: Some(current),
                latest: None,
                burn: None,
                trend: None,
                rates: Default::default(),
            }];
            if state == "account-multi" || state == "account-details" {
                rows[0].provider = rows[0].provider.clone().showing_account(true);
                rows.push(Standing {
                    provider: Provider::named("claude")
                        .with_account(&Account {
                            key: "abcdef012345".into(),
                            label: "home".into(),
                        })
                        .showing_account(true),
                    current: Some(Current::Expired),
                    latest: None,
                    burn: None,
                    trend: None,
                    rates: Default::default(),
                });
            }
            app.set_limits(rows);
            if state == "account-short" {
                app.usage_chart
                    .borrow_mut()
                    .restore_quota_window(crate::board::limits::QuotaWindow::Short);
            }
            if state == "account-details" {
                app.open_quota_details();
            }
            app
        },
        |_, _| {},
    )
}

const NOW: u64 = 1_791_600_000_000;

// One ordered inventory owns both whole-file capture and partition coverage.
// Counts are checked against the oracle and actual output, so a new group cannot
// silently escape the partition that records it.
macro_rules! oracle_groups {
    ($group:ident, $styles:expr) => {
        $group!(0, 1856, base_frames($styles));
        $group!(0, 180, chart_frames($styles));
        $group!(1, 224, bindings_frames($styles));
        $group!(6, 80, settings_menu_frames($styles));
        $group!(7, 16, measure_frames($styles));
        $group!(7, 24, search_frames($styles));
        $group!(7, 36, measure_exchanges_frames($styles));
        $group!(7, 156, agents_activity_frames($styles));
        $group!(7, 40, provider_form_frames($styles));
        $group!(7, 48, talk_run_frames($styles));
        $group!(8, 228, paste_frames($styles));
        $group!(7, 60, file_chip_frames($styles));
        $group!(7, 144, quote_frames($styles));
        $group!(7, 72, link_popover_frames($styles));
        $group!(7, 80, link_file_frames($styles));
        $group!(7, 60, talk_screen_frames($styles));
        $group!(7, 96, conversation_refresh_frames($styles));
        $group!(7, 16, markdown_frames($styles));
        $group!(7, 12, selection_frames($styles));
        $group!(8, 448, member_session_frames($styles));
        $group!(7, 24, checklist_chip_frames($styles));
        $group!(7, 80, add_note_frames($styles));
        $group!(7, 48, checklist_overlay_frames($styles));
        $group!(7, 32, checklist_reference_frames($styles));
        $group!(7, 40, one_turn_frames($styles));
        $group!(7, 24, versions_frames($styles));
        $group!(6, 696, new_member_frames($styles));
        $group!(
            8,
            560,
            switch_frames(crate::board::switch_tool::tests::captures::SCENES, $styles,)
        );
        $group!(2, 120, idle_alert_frames_for_look($styles, Some(0)));
        $group!(3, 120, idle_alert_frames_for_look($styles, Some(1)));
        $group!(4, 120, idle_alert_frames_for_look($styles, Some(2)));
        $group!(5, 120, idle_alert_frames_for_look($styles, Some(3)));
        $group!(
            8,
            528,
            crud_frames(
                crate::board::app::workspace::tests::review_modal::CRUD_SCENES,
                $styles,
            )
        );
        $group!(7, 16, unread_hover_frames($styles));
        $group!(7, 200, checklist_capture_frames($styles));
        $group!(7, 12, action_needed_frames($styles));
        $group!(8, 232, digest_impact_frames($styles));
        $group!(7, 96, answer_paging_frames($styles));
        $group!(7, 20, jump_latest_frames($styles));
        $group!(7, 96, checklist_activity_frames($styles));
        $group!(8, 128, timeline_frames($styles));
        $group!(7, 32, snapshot_frames($styles));
        $group!(7, 88, terminal_tab_frames($styles));
        $group!(7, 48, member_terminals_frames($styles));
        $group!(7, 40, standalone_command_frames($styles));
        $group!(7, 24, fence_copy_frames($styles));
        $group!(7, 48, member_nesting_frames($styles));
        $group!(8, 36, offline_resume_frames($styles));
        $group!(8, 16, settings_keys_frames($styles));
        $group!(7, 52, label_frames($styles));
        $group!(7, 16, quota_details_frames($styles));
        $group!(8, 448, unread_overlay_frames($styles));
        $group!(7, 192, account_limits_frames($styles));
        $group!(7, 8, mention_picker_frames($styles));
        $group!(7, 360, skills_picker_frames($styles));
        $group!(7, 32, visibility_frames($styles));
        $group!(7, 132, activity_frames($styles));
        $group!(7, 52, activity_matrix_frames($styles));
        $group!(7, 32, matrix_roster_frames($styles));
        $group!(7, 12, agents_work_frames($styles));
        $group!(7, 12, opening_frames($styles));
        $group!(8, 52, kept_replies_frames($styles));
        $group!(8, 32, keep_message_frames($styles));
        $group!(8, 64, held_frames($styles));
        $group!(7, 48, digest_owner_frames($styles));
        $group!(8, 360, terminal_key_frames($styles));
        // Appended last so earlier frames keep their partition indexes (#7189).
        $group!(7, 24, terminal_mention_frames($styles));
        $group!(7, 24, two_column_frames($styles));
        $group!(7, 4, bands_in_column_188_frames($styles));
        $group!(7, 36, terminal_send_frames($styles));
        $group!(7, 16, settings_providers_frames($styles));
        $group!(7, 32, colab_picker_frames($styles));
        $group!(7, 36, multi_squad_frames($styles));
        $group!(7, 36, live_board_frames($styles));
        $group!(7, 32, theme_picker_frames($styles));
    };
}

const ORACLE_PARTS: usize = 9;

fn captures() -> Value {
    captures_part(None)
}

fn captures_part(part: Option<usize>) -> Value {
    crate::status::with_now_ms(NOW, || {
        let mut styles = Styles::default();
        let mut frames = Vec::new();
        macro_rules! group {
            ($part:expr, $count:expr, $capture:expr) => {
                if part.is_none() || part == Some($part) {
                    let captured = $capture;
                    assert_eq!(captured.len(), $count, "oracle capture group size");
                    frames.extend(captured);
                }
            };
        }
        oracle_groups!(group, &mut styles);
        let styles = styles
            .0
            .into_iter()
            .map(|(text, id)| (id, text))
            .collect::<BTreeMap<_, _>>();
        json!({"styles": styles, "frames": frames})
    })
}

fn switch_frames(scenes: &[&str], styles: &mut Styles) -> Vec<Value> {
    let mut frames = Vec::new();
    for (look_name, look) in looks() {
        for scene in scenes {
            for width in [160, 150, 100, 80, 60] {
                for height in [43, 8] {
                    let app = crate::board::switch_tool::tests::captures::case(scene, look);
                    let mut captured = capture_frame(&app, scene, look_name, width, height, styles);
                    captured["switchTool"] =
                        crate::board::switch_tool::tests::captures::metadata(&app);
                    frames.push(captured);
                }
            }
        }
    }
    frames
}

#[test]
#[ignore = "read-only switch revision inspection; never records frozen bytes"]
fn dump_switch_revision_oracle() {
    let value = crate::status::with_now_ms(1_791_600_000_000, || {
        let mut styles = Styles::default();
        let scenes = crate::board::switch_tool::tests::captures::SCENES
            .iter()
            .copied()
            .filter(|s| *s != "switch-tool-review")
            .collect::<Vec<_>>();
        let frames = switch_frames(&scenes, &mut styles);
        let styles = styles
            .0
            .into_iter()
            .map(|(text, id)| (id, text))
            .collect::<BTreeMap<_, _>>();
        json!({"styles":styles,"frames":frames})
    });
    fs::write(
        std::env::var("HOME_ORACLE_OUT").expect("task-owned correction path"),
        serde_json::to_string_pretty(&value).unwrap() + "\n",
    )
    .unwrap();
}

fn add_note_frames(styles: &mut Styles) -> Vec<Value> {
    let mut frames = Vec::new();
    for (look_name, look) in looks() {
        for scene in crate::board::conversation_checklist::tests::overlay::ADD_SCENES {
            for width in [160, 100, 80, 60] {
                let app =
                    crate::board::conversation_checklist::tests::overlay::add_case(scene, look);
                frames.push(capture_frame(&app, scene, look_name, width, 36, styles));
            }
        }
    }
    frames
}

fn crud_frames(scenes: &[&str], styles: &mut Styles) -> Vec<Value> {
    let mut frames = Vec::new();
    for (look_name, look) in looks() {
        for scene in scenes {
            for width in [80, 150] {
                for height in [43, 8] {
                    let app = crate::board::app::workspace::tests::review_modal::crud_capture_case(
                        scene, look,
                    );
                    frames.push(capture_frame(&app, scene, look_name, width, height, styles));
                }
            }
        }
    }
    frames
}

#[test]
#[ignore = "exports only the Add to checklist forms to HOME_ORACLE_OUT; never records fixtures"]
fn dump_add_to_notes_oracle() {
    let path = std::env::var("HOME_ORACLE_OUT").expect("task-owned evidence path");
    let captured = crate::status::with_now_ms(1_791_600_000_000, || {
        let mut styles = Styles::default();
        let frames = add_note_frames(&mut styles);
        let styles = styles
            .0
            .into_iter()
            .map(|(text, id)| (id, text))
            .collect::<BTreeMap<_, _>>();
        json!({"styles": styles, "frames": frames})
    });
    fs::write(
        path,
        serde_json::to_string_pretty(&captured).unwrap() + "\n",
    )
    .unwrap();
}

#[test]
#[ignore = "exports only the revised CRUD dialog scenes; never records fixtures"]
fn dump_crud_dialog_oracle() {
    let path = std::env::var("HOME_ORACLE_OUT").expect("task-owned evidence path");
    let scene = std::env::var("HOME_ORACLE_CRUD_SCENE").ok();
    let selection = [scene.as_deref().unwrap_or_default()];
    let scenes: &[&str] = if scene.is_some() {
        assert!(
            crate::board::app::workspace::tests::review_modal::CRUD_SCENES.contains(&selection[0]),
            "unknown CRUD scene: {}",
            selection[0]
        );
        &selection
    } else {
        &[
            "crud-rename-review",
            "crud-rename-pending",
            "crud-moving",
            "crud-moving-pool",
            "close-member-confirm",
            "close-member-refused",
            "close-member-signalled",
            "close-member-unavailable",
            "close-member-running",
            "close-member-pending",
            "close-member-pane-kept",
        ]
    };
    let captured = crate::status::with_now_ms(1_791_600_000_000, || {
        let mut styles = Styles::default();
        let frames = crud_frames(scenes, &mut styles);
        let styles = styles
            .0
            .into_iter()
            .map(|(text, id)| (id, text))
            .collect::<BTreeMap<_, _>>();
        json!({"styles":styles,"frames":frames})
    });
    fs::write(
        path,
        serde_json::to_string_pretty(&captured).unwrap() + "\n",
    )
    .unwrap();
}

// Intern repeated painted rows. Existing dictionary IDs remain stable across
// recordings; unused rows stay reserved, and new rows append in first-seen order.
fn encode_oracle(mut oracle: Value, previous: Option<&Value>) -> Value {
    let mut lines = prior_dictionary(previous, "line_dictionary");
    let mut styles = prior_dictionary(previous, "style_row_dictionary");
    let mut line_ids = dictionary_ids(&lines);
    let mut style_ids = dictionary_ids(&styles);
    for frame in oracle["frames"].as_array_mut().expect("oracle frames") {
        intern_rows(&mut frame["lines"], &mut line_ids, &mut lines);
        intern_rows(&mut frame["styles"], &mut style_ids, &mut styles);
    }
    oracle["line_dictionary"] = json!(lines);
    oracle["style_row_dictionary"] = json!(styles);
    oracle
}

fn prior_dictionary(previous: Option<&Value>, name: &str) -> Vec<String> {
    previous
        .and_then(|value| value.get(name))
        .map(|value| {
            value
                .as_array()
                .expect("oracle dictionary array")
                .iter()
                .map(|row| row.as_str().expect("oracle dictionary text").to_owned())
                .collect()
        })
        .unwrap_or_default()
}

fn dictionary_ids(dictionary: &[String]) -> HashMap<String, usize> {
    let mut ids = HashMap::new();
    for (id, row) in dictionary.iter().enumerate() {
        assert!(
            ids.insert(row.clone(), id).is_none(),
            "duplicate oracle row"
        );
    }
    ids
}

fn intern_rows(rows: &mut Value, ids: &mut HashMap<String, usize>, dictionary: &mut Vec<String>) {
    for row in rows.as_array_mut().expect("oracle rows") {
        let text = row.as_str().expect("oracle row text");
        let id = match ids.get(text) {
            Some(id) => *id,
            None => {
                let id = dictionary.len();
                dictionary.push(text.to_owned());
                ids.insert(text.to_owned(), id);
                id
            }
        };
        *row = json!(id);
    }
}

fn decode_oracle(mut oracle: Value) -> Value {
    let object = oracle.as_object_mut().expect("oracle object");
    let lines = object.remove("line_dictionary").expect("line dictionary");
    let styles = object
        .remove("style_row_dictionary")
        .expect("style row dictionary");
    let lines = lines.as_array().expect("line dictionary array");
    let styles = styles.as_array().expect("style dictionary array");
    for frame in oracle["frames"].as_array_mut().expect("oracle frames") {
        expand_rows(&mut frame["lines"], lines);
        expand_rows(&mut frame["styles"], styles);
    }
    oracle
}

fn expand_rows(rows: &mut Value, dictionary: &[Value]) {
    for row in rows.as_array_mut().expect("oracle row indexes") {
        let id = row.as_u64().expect("oracle row index");
        let id = usize::try_from(id).expect("oracle row index fits usize");
        *row = dictionary
            .get(id)
            .expect("oracle row index in bounds")
            .clone();
        assert!(row.is_string(), "oracle dictionary entry must be a string");
    }
}

#[test]
fn oracle_format_b_interns_in_first_seen_order_and_round_trips() {
    let expanded = json!({
        "styles": {"s0": "plain"},
        "frames": [
            {"lines": ["b", "a", "b"], "styles": ["x", "y", "x"], "width": 2},
            {"lines": ["a", "c"], "styles": ["y", "z"], "width": 1}
        ]
    });
    let encoded = encode_oracle(expanded.clone(), None);
    assert_eq!(encoded["line_dictionary"], json!(["b", "a", "c"]));
    assert_eq!(encoded["style_row_dictionary"], json!(["x", "y", "z"]));
    assert_eq!(encoded["frames"][1]["lines"], json!([1, 2]));
    assert_eq!(encoded, encode_oracle(expanded.clone(), None));
    assert_eq!(decode_oracle(encoded), expanded);
}

#[test]
fn oracle_format_b_preserves_ids_and_keeps_unused_rows() {
    let old =
        json!({"frames": [{"lines": ["old", "keep"], "styles": ["old-style", "keep-style"]}]});
    let before = encode_oracle(old, None);
    let changed =
        json!({"frames": [{"lines": ["new", "keep"], "styles": ["new-style", "keep-style"]}]});
    let after = encode_oracle(changed.clone(), Some(&before));
    assert_eq!(after["line_dictionary"], json!(["old", "keep", "new"]));
    assert_eq!(
        after["style_row_dictionary"],
        json!(["old-style", "keep-style", "new-style"])
    );
    assert_eq!(after["frames"][0]["lines"], json!([2, 1]));
    assert_eq!(after["frames"][0]["styles"], json!([2, 1]));
    assert_eq!(decode_oracle(after.clone()), changed);
    let compact = encode_oracle(decode_oracle(after), None);
    assert_eq!(compact["line_dictionary"], json!(["new", "keep"]));
    assert_eq!(
        compact["style_row_dictionary"],
        json!(["new-style", "keep-style"])
    );
    assert_eq!(decode_oracle(compact), changed);
}

#[test]
#[should_panic(expected = "oracle row index in bounds")]
fn oracle_format_b_rejects_invalid_row_index() {
    decode_oracle(json!({
        "line_dictionary": ["one"], "style_row_dictionary": [],
        "frames": [{"lines": [1], "styles": []}]
    }));
}

#[test]
#[ignore = "compares the re-encoding with the approved expanded oracle at HOME_ORACLE_PREVIOUS"]
fn oracle_format_b_matches_approved_expanded_oracle() {
    let path = std::env::var("HOME_ORACLE_PREVIOUS").expect("approved expanded oracle path");
    let previous: Value = serde_json::from_slice(&fs::read(path).unwrap()).unwrap();
    let encoded: Value = serde_json::from_str(include_str!("oracle.json")).unwrap();
    assert_eq!(decode_oracle(encoded.clone()), previous);
    assert_eq!(encoded, encode_oracle(previous, Some(&encoded)));
}

// Ranges are tied to the same ordered capture inventory as the recorder.
fn partition_ranges() -> Vec<(usize, std::ops::Range<usize>)> {
    let mut ranges = Vec::new();
    let mut start = 0;
    macro_rules! group {
        ($part:expr, $count:expr, $capture:expr) => {{
            ranges.push(($part, start..start + $count));
            start += $count;
        }};
    }
    oracle_groups!(group, &mut styles);
    let _ = start;
    ranges
}

fn validate_ownership(
    frame_count: usize,
    ranges: &[(usize, std::ops::Range<usize>)],
) -> Result<(), String> {
    let mut owners = vec![0u8; frame_count];
    for (part, range) in ranges {
        if *part >= ORACLE_PARTS || range.start > range.end || range.end > frame_count {
            return Err("invalid oracle partition range".into());
        }
        for owner in &mut owners[range.clone()] {
            *owner += 1;
        }
    }
    if owners.iter().any(|&count| count != 1) {
        return Err("each oracle frame must have exactly one owner".into());
    }
    Ok(())
}

#[test]
fn oracle_partition_ownership_covers_every_recorded_frame_once() {
    let expected =
        decode_oracle(serde_json::from_str::<Value>(include_str!("oracle.json")).unwrap());
    let frames = expected["frames"].as_array().unwrap();
    validate_ownership(frames.len(), &partition_ranges()).unwrap();
    let mut keys = std::collections::HashSet::new();
    for frame in frames {
        let key = (
            &frame["state"],
            &frame["look"],
            &frame["width"],
            &frame["height"],
        );
        assert!(keys.insert(key), "duplicate recorded frame key: {key:?}");
    }
    assert_style_table(&expected);
}

#[test]
fn oracle_partition_ownership_rejects_gaps_and_overlaps() {
    assert!(validate_ownership(3, &[(0, 0..1), (1, 2..3)]).is_err());
    assert!(validate_ownership(3, &[(0, 0..2), (1, 1..3)]).is_err());
    assert!(validate_ownership(3, &[(ORACLE_PARTS, 0..3)]).is_err());
}

fn assert_style_table(value: &Value) {
    let styles = value["styles"].as_object().unwrap();
    let mut used = std::collections::HashSet::new();
    let mut values = std::collections::HashSet::new();
    for style in styles.values() {
        assert!(
            values.insert(style.as_str().unwrap()),
            "duplicate interned style"
        );
    }
    for frame in value["frames"].as_array().unwrap() {
        for row in frame["styles"].as_array().unwrap() {
            for run in row.as_str().unwrap().split_whitespace() {
                let (_, id) = run.split_once('=').expect("style run");
                assert!(styles.contains_key(id), "missing style {id}");
                used.insert(id);
            }
        }
    }
    assert_eq!(used.len(), styles.len(), "unused interned style");
}

fn resolved_frames(value: &Value) -> Vec<Value> {
    let styles = value["styles"].as_object().unwrap();
    value["frames"]
        .as_array()
        .unwrap()
        .iter()
        .map(|frame| {
            let mut frame = frame.clone();
            for row in frame["styles"].as_array_mut().unwrap() {
                let resolved: Vec<_> = row
                    .as_str()
                    .unwrap()
                    .split_whitespace()
                    .map(|run| {
                        let (range, id) = run.split_once('=').expect("style run");
                        json!([range, styles.get(id).expect("style id")])
                    })
                    .collect();
                *row = json!(resolved);
            }
            frame
        })
        .collect()
}

#[test]
fn resolved_oracle_comparison_ignores_ids_but_keeps_cells_styles_and_hits() {
    let first = json!({"styles":{"s0":"fg=red"}, "frames":[{"lines":["x"],"styles":["0:1=s0"],"hits":"hit", "actions":"action"}]});
    let mut same = json!({"styles":{"s9":"fg=red"}, "frames":[{"lines":["x"],"styles":["0:1=s9"],"hits":"hit", "actions":"action"}]});
    assert_eq!(resolved_frames(&first), resolved_frames(&same));
    same["styles"]["s9"] = json!("fg=blue");
    assert_ne!(resolved_frames(&first), resolved_frames(&same));
    same["styles"]["s9"] = json!("fg=red");
    for field in ["lines", "hits", "actions"] {
        let mut changed = same.clone();
        changed["frames"][0][field] = json!("changed");
        assert_ne!(
            resolved_frames(&first),
            resolved_frames(&changed),
            "{field}"
        );
    }
}

fn check_oracle_part(part: usize) {
    let captured = captures_part(Some(part));
    assert_style_table(&captured);
    let expected =
        decode_oracle(serde_json::from_str::<Value>(include_str!("oracle.json")).unwrap());
    let frames = expected["frames"].as_array().unwrap();
    let selected: Vec<_> = partition_ranges()
        .into_iter()
        .filter(|(owner, _)| *owner == part)
        .flat_map(|(_, range)| frames[range].iter().cloned())
        .collect();
    let expected = json!({"styles": expected["styles"], "frames": selected});
    let actual = resolved_frames(&captured);
    let expected = resolved_frames(&expected);
    assert_eq!(
        actual.len(),
        expected.len(),
        "oracle partition {part}: frame count"
    );
    for (actual, expected) in actual.iter().zip(&expected) {
        if actual == expected {
            continue;
        }
        let key = format!(
            "{} / {} / {}x{}",
            expected["state"], expected["look"], expected["width"], expected["height"]
        );
        let fields = actual
            .as_object()
            .unwrap()
            .keys()
            .chain(expected.as_object().unwrap().keys());
        for field in fields {
            if actual.get(field) == expected.get(field) {
                continue;
            }
            if let (Some(a), Some(b)) = (actual[field].as_array(), expected[field].as_array()) {
                let index = a
                    .iter()
                    .zip(b)
                    .position(|(a, b)| a != b)
                    .unwrap_or(a.len().min(b.len()));
                let brief = |value: Option<&Value>| {
                    value.map_or_else(
                        || "<missing>".into(),
                        |v| v.to_string().chars().take(800).collect::<String>(),
                    )
                };
                panic!(
                    "oracle partition {part}, {key}, {field}[{index}]: actual {} expected {}",
                    brief(a.get(index)),
                    brief(b.get(index))
                );
            }
            let brief = |value: Option<&Value>| {
                value.map_or_else(
                    || "<missing>".into(),
                    |v| v.to_string().chars().take(800).collect::<String>(),
                )
            };
            panic!(
                "oracle partition {part}, {key}, {field}: actual {} expected {}",
                brief(actual.get(field)),
                brief(expected.get(field))
            );
        }
        unreachable!("different frames have a different field");
    }
    assert_no_home_frame_stacks_two_rules(&captured);
}

macro_rules! oracle_part_test {
    ($name:ident, $part:expr) => {
        #[test]
        fn $name() {
            check_oracle_part($part);
        }
    };
}
oracle_part_test!(home_oracle_base_and_charts, 0);
oracle_part_test!(home_oracle_bindings, 1);
oracle_part_test!(home_oracle_idle_tmt, 2);
oracle_part_test!(home_oracle_idle_tmt_light, 3);
oracle_part_test!(home_oracle_idle_terminal, 4);
oracle_part_test!(home_oracle_idle_no_color, 5);
oracle_part_test!(home_oracle_settings_and_new_member, 6);
oracle_part_test!(home_oracle_remaining_scenes, 7);
oracle_part_test!(home_oracle_workspace_and_overlays, 8);

fn assert_no_home_frame_stacks_two_rules(captured: &Value) {
    for frame in captured["frames"].as_array().unwrap() {
        let lines = frame["lines"]
            .as_array()
            .unwrap()
            .iter()
            .map(|line| {
                let mut line = line.as_str().unwrap().to_owned();
                // A floating review dialog is a separate layer. Its top edge
                // can sit below a background section rule; keep checking the
                // uncovered background columns, without counting that edge as
                // a second rule in the underlying pane.
                if matches!(frame["state"].as_str(), Some("review" | "result"))
                    && let Some(left) = line.find('┌')
                    && let Some(right) = line.rfind('┐')
                {
                    let end = right + '┐'.len_utf8();
                    let width = unicode_width::UnicodeWidthStr::width(&line[left..end]);
                    line.replace_range(left..end, &" ".repeat(width));
                }
                line
            })
            .collect::<Vec<_>>();
        assert_eq!(
            crate::test_support::stacked_rules(&lines),
            None,
            "{} / {} at {}x{}\n{}",
            frame["state"],
            frame["look"],
            frame["width"],
            frame["height"],
            lines.join("\n")
        );
    }
}

#[test]
fn overview_history_and_quota_keep_existing_observations_and_unknown_windows_distinct() {
    crate::status::with_now_ms(1_791_600_000_000, || {
        let app = metered(looks()[0].1);
        let usage = app
            .home_usage("product", std::time::Instant::now())
            .unwrap();
        assert_eq!(usage.lead[2].unwrap().tokens, 21);
        assert!(usage.lead[2].unwrap().partial);
        let limits = app.limits.as_ref().unwrap();
        assert_eq!(limits[0].latest.as_ref().unwrap().weekly.left, 44.0);
        assert_eq!(
            limits[0]
                .latest
                .as_ref()
                .unwrap()
                .short
                .as_ref()
                .unwrap()
                .left,
            94.0
        );
        assert!(limits[1].latest.as_ref().unwrap().short.is_none());
        assert_eq!(limits[0].burn, Some(1.1));
        assert_eq!(limits[1].burn, Some(1.5));
    });
}

#[test]
#[ignore = "regenerates the HOME oracle; separate commit after owning-lead decoded-diff approval"]
fn record_home_oracle() {
    fs::write(
        concat!(
            env!("CARGO_MANIFEST_DIR"),
            "/src/board/home/tests/oracle.json"
        ),
        serde_json::to_string_pretty(&encode_oracle(
            captures(),
            Some(&serde_json::from_str::<Value>(include_str!("oracle.json")).unwrap()),
        ))
        .unwrap()
            + "\n",
    )
    .unwrap();
}

#[test]
#[ignore = "compacts unused HOME oracle rows; separate commit after decoded-equality review"]
fn compact_home_oracle() {
    let encoded = serde_json::from_str::<Value>(include_str!("oracle.json")).unwrap();
    let compact = encode_oracle(decode_oracle(encoded), None);
    fs::write(
        concat!(
            env!("CARGO_MANIFEST_DIR"),
            "/src/board/home/tests/oracle.json"
        ),
        serde_json::to_string_pretty(&compact).unwrap() + "\n",
    )
    .unwrap();
}

#[test]
#[ignore = "decodes the frozen HOME oracle to $HOME_ORACLE_OUT without recording"]
fn dump_frozen_home_oracle() {
    let path = std::env::var("HOME_ORACLE_OUT").expect("task-owned evidence path");
    let encoded = serde_json::from_str::<Value>(include_str!("oracle.json")).unwrap();
    fs::write(
        path,
        serde_json::to_string_pretty(&decode_oracle(encoded)).unwrap() + "\n",
    )
    .unwrap();
}

#[test]
#[ignore = "writes current captures to $HOME_ORACLE_OUT without touching frozen bytes"]
fn dump_home_oracle() {
    let path = std::env::var("HOME_ORACLE_OUT").expect("task-owned evidence path");
    fs::write(
        path,
        serde_json::to_string_pretty(&captures()).unwrap() + "\n",
    )
    .unwrap();
}

fn terminal_key_frames(styles: &mut Styles) -> Vec<Value> {
    let mut frames = Vec::new();
    let scenes = [
        "terminal-keys-before",
        "hosted-chip",
        "tmux-chip",
        "herdr-chip",
        "hosted-keys",
        "tmux-keys",
        "tmux-taken",
        "herdr-keys",
        "hosted-edit",
        "tmux-edit",
        "herdr-edit",
        "hosted-setup-return",
        "tmux-setup-return",
        "tmux-setup-z",
        "tmux-setup-copy",
        "herdr-setup-return",
        "herdr-setup-z",
        "herdr-setup-copy",
    ];
    for (look_name, look) in looks() {
        for (width, height) in [(160, 36), (100, 36), (60, 36), (44, 36), (80, 12)] {
            for scene in scenes {
                let app =
                    crate::board::terminal_keys::tests::capture_case(scene, look, width, height);
                let mut frame = capture_frame(&app, scene, look_name, width, height, styles);
                frame["chip"] = json!(app.workspace_strip_hits.borrow().iter().find_map(
                    |(area, choice)| {
                        matches!(choice, crate::board::app::Choice::DriverKeys(_))
                            .then(|| format!("{area:?}"))
                    }
                ));
                if let Some(form) = &app.terminal_keys {
                    frame["dialog"] = form.capture_geometry();
                }
                if let Some(menu) = &app.menu {
                    let outer = menu
                        .surface
                        .borrow()
                        .as_ref()
                        .and_then(|surface| surface.outer());
                    frame["popover"] =
                        json!({"outer": format!("{outer:?}"), "selected": menu.selected});
                }
                frames.push(frame);
            }
        }
    }
    frames
}

#[test]
#[ignore = "exports resolved terminal key frames to HOME_ORACLE_OUT without recording"]
fn dump_terminal_keys_oracle() {
    let path = std::env::var("HOME_ORACLE_OUT").expect("task-owned evidence path");
    let frames = crate::status::with_now_ms(NOW, || {
        let mut styles = Styles::default();
        let frames = terminal_key_frames(&mut styles);
        let styles = styles
            .0
            .into_iter()
            .map(|(style, id)| (id, style))
            .collect::<BTreeMap<_, _>>();
        resolved_frames(&json!({"styles": styles, "frames": frames}))
    });
    fs::write(path, serde_json::to_string_pretty(&frames).unwrap() + "\n").unwrap();
}

#[test]
#[ignore = "exports only #6754 scenes and narrow Talk footers to a task-owned path"]
fn dump_standalone_command_oracle() {
    let path = std::env::var("HOME_ORACLE_OUT").expect("task-owned evidence path");
    let captured = crate::status::with_now_ms(NOW, || {
        let mut styles = Styles::default();
        let mut frames = standalone_command_frames(&mut styles);
        frames.extend(base_frames_at(&mut styles, &[60], |state| {
            state.starts_with("chat-")
                || state.starts_with("sent-")
                || state.starts_with("unread-core-")
        }));
        let styles = styles
            .0
            .into_iter()
            .map(|(style, id)| (id, style))
            .collect::<BTreeMap<_, _>>();
        json!({"styles": styles, "frames": frames})
    });
    fs::write(
        path,
        serde_json::to_string_pretty(&captured).unwrap() + "\n",
    )
    .unwrap();
}

#[test]
#[ignore = "exports only the 32 chat-fallback frames to HOME_ORACLE_OUT; never records fixtures"]
fn dump_chat_fallback_oracle() {
    let path = std::env::var("HOME_ORACLE_OUT").expect("task-owned evidence path");
    let captured = crate::status::with_now_ms(1_791_600_000_000, || {
        let mut styles = Styles::default();
        let mut frames = Vec::new();
        for (name, look) in looks() {
            for width in [160, 100, 80, 60] {
                for height in [36, 8] {
                    let app = crate::board::conversation::outgoing::tests::captures::fixture(
                        "chat-fallback",
                        look,
                        1_791_600_000_000,
                    );
                    frames.push(capture_frame(
                        &app,
                        "chat-fallback",
                        name,
                        width,
                        height,
                        &mut styles,
                    ));
                }
            }
        }
        let styles = styles
            .0
            .into_iter()
            .map(|(text, id)| (id, text))
            .collect::<BTreeMap<_, _>>();
        json!({"styles":styles, "frames":frames})
    });
    fs::write(
        path,
        serde_json::to_string_pretty(&captured).unwrap() + "\n",
    )
    .unwrap();
}

fn idle_alert_frames(styles: &mut Styles) -> Vec<Value> {
    idle_alert_frames_for_look(styles, None)
}

fn idle_alert_frames_for_look(styles: &mut Styles, only: Option<usize>) -> Vec<Value> {
    let mut frames = Vec::new();
    for (index, (look_name, look)) in looks().into_iter().enumerate() {
        if only.is_some() && only != Some(index) {
            continue;
        }
        for scene in crate::board::idle_alert_editor::tests::captures::SCENES {
            for width in [160, 100, 80, 60] {
                for height in [36, 8] {
                    let app = crate::board::idle_alert_editor::tests::captures::case(scene, look);
                    let mut frame = capture_frame(&app, scene, look_name, width, height, styles);
                    frame["idleAlertEditor"] =
                        crate::board::idle_alert_editor::tests::captures::metadata(&app);
                    frames.push(frame);
                }
            }
        }
    }
    frames
}
#[test]
#[ignore = "exports only the revised idle-alert scenes, never records fixtures"]
fn dump_idle_alert_editor_oracle() {
    crate::status::with_now_ms(1_791_600_000_000, || {
        let mut styles = Styles::default();
        let frames = idle_alert_frames(&mut styles);
        let styles = styles
            .0
            .into_iter()
            .map(|(text, id)| (id, text))
            .collect::<BTreeMap<_, _>>();
        fs::write(
            std::env::var("HOME_ORACLE_OUT").expect("task-owned evidence path"),
            serde_json::to_string_pretty(&json!({"styles":styles,"frames":frames})).unwrap() + "\n",
        )
        .unwrap();
    });
}
