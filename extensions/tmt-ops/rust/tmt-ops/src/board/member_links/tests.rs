//! Parser, current-frame geometry, effect and source-authority regressions.
use super::*;
use crate::board::app::Request;
use ratatui::crossterm::event::KeyModifiers;

pub(in crate::board) const FILE_SCENES: &[&str] = &[
    "file-message",
    "file-popover",
    "file-full",
    "file-inert",
    "file-sent",
];

pub(in crate::board) fn capture_reference_hits(app: &App) -> String {
    // The oracle records painted hit geometry and actions, not keyboard focus identity.
    struct PaintedHit<'a>(&'a Hit);
    struct PaintedTarget<'a>(&'a Target);
    impl std::fmt::Debug for PaintedTarget<'_> {
        fn fmt(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
            match self.0 {
                Target::FenceCopy { .. } => formatter.write_str("FenceCopy"),
                Target::FenceRun { command, .. } => {
                    formatter.debug_tuple("FenceRun").field(command).finish()
                }
                target => std::fmt::Debug::fmt(target, formatter),
            }
        }
    }
    impl std::fmt::Debug for PaintedHit<'_> {
        fn fmt(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
            let hit = self.0;
            formatter
                .debug_struct("Hit")
                .field("area", &hit.area)
                .field("surface", &hit.surface)
                .field("target", &PaintedTarget(&hit.target))
                .field("checklist", &hit.checklist)
                .field("reader", &hit.reader)
                .field("occurrence", &hit.occurrence)
                .finish()
        }
    }
    let hits = app.member_links.borrow();
    format!("{:?}", hits.hits.iter().map(PaintedHit).collect::<Vec<_>>())
}

pub(in crate::board) fn capture_file_case(
    scene: &str,
    look: crate::look::Look,
    width: u16,
    height: u16,
) -> App {
    use crate::board::app::workspace::tests::{MEMBER, board};
    use ratatui::{Terminal, backend::TestBackend};
    let mut app = board();
    app.focus = 1;
    let response = if scene == "file-inert" {
        "Code: `/tmp/file_name.rs`\nRelative: src/file_name.rs\nWord: prefix/tmp/file_name.rs\nURL: https://example.com/file_name.rs"
    } else if scene == "file-sent" {
        "A previous answer."
    } else {
        crate::board::markdown::reported::PATH
    };
    {
        let view = app.view.as_mut().unwrap();
        view.look = look;
        view.replies = vec![serde_json::json!({
            "recipientId": MEMBER, "requestId": "file-scene", "response": response,
        })];
        view.home.as_mut().unwrap().workspace.squad_looks.clear();
    }
    let draw = |app: &App| {
        let mut terminal = Terminal::new(TestBackend::new(width, height)).unwrap();
        terminal
            .draw(|frame| crate::board::view::render(frame, app))
            .unwrap();
    };
    draw(&app);
    if scene == "file-sent" {
        let owner = app.conversation_finals().unwrap();
        app.apply_sent(crate::board::home_leads::SentKey { sender: owner.sender, agent: owner.agent },
            Ok(vec![serde_json::json!({
                "requestId": "file-sent", "preparedAtMs": crate::status::now_ms(),
                "text": "Before '/tmp/my screenshot_file.png' after ", "truncated": false,
                "mode": "passthrough", "messageState": {"state": "delivered", "reason": {"text": "delivered"}},
                "passthrough": {"state": "pending"}
            })]));
        draw(&app);
    }
    if matches!(scene, "file-popover" | "file-full") {
        let hit = app
            .member_links
            .borrow()
            .hits
            .iter()
            .find(|hit| matches!(hit.target, Target::File(_)))
            .unwrap()
            .clone();
        let Target::File(path) = &hit.target else {
            unreachable!()
        };
        if scene == "file-full" {
            app.file_show(path, hit.area);
        } else {
            app.file_popover(path, hit.area);
        }
    }
    draw(&app);
    app
}

fn test_target() -> OpsTarget {
    OpsTarget::Member {
        room_id: Some(crate::board::app::workspace::tests::ROOM.into()),
        identity_id: crate::board::app::workspace::tests::MEMBER.into(),
    }
}

mod parser_tests {
    use super::*;
    fn inventory() -> Inventory {
        Inventory::from_listed(&Ok(serde_json::json!({"identities":[
            {"id":"11111111-1111-4111-8111-111111111111", "name":"Ada", "canonicalName":"ada"},
            {"id":"22222222-2222-4222-8222-222222222222", "name":"林", "canonicalName":"林"}
        ]})))
    }
    fn named_inventory() -> Inventory {
        Inventory::from_listed(&Ok(serde_json::json!({"identities":[
            {"id":"11111111-1111-4111-8111-111111111111", "name":"Night", "canonicalName":"night-2"},
            {"id":"22222222-2222-4222-8222-222222222222", "name":"Night long", "canonicalName":"night-2-extra"},
            {"id":"33333333-3333-4333-8333-333333333333", "name":"Ben", "canonicalName":"ben"},
            {"id":"44444444-4444-4444-8444-444444444444", "name":"Builder", "canonicalName":"builder"}
        ]})))
    }
    #[test]
    fn a_terminal_reference_resolves_only_at_a_word_start_and_names_an_ended_one() {
        let live = "term_0123456789abcdef0123456789abcdef";
        let gone = "term_fedcba9876543210fedcba9876543210";
        let mut inventory = inventory();
        inventory.terminals.insert(
            live.into(),
            crate::board::inventory::TerminalLink {
                identity: "11111111-1111-4111-8111-111111111111".into(),
                label: "Ada > Build".into(),
            },
        );
        inventory.ended_terminals.insert(gone.into());
        let text = format!("tmt/terminal/{live}。 (tmt/terminal/{gone})");
        let links = resolve(&text, &inventory);
        // An id no list has shown is not called ended; resolving it asks the board to list.
        let unknown = "term_00000000000000000000000000000000";
        let pending = resolve(&format!("tmt/terminal/{unknown}"), &inventory);
        assert_eq!(
            (pending[0].name.as_str(), pending[0].identity.as_str()),
            (TERMINAL_UNLISTED, "")
        );
        assert!(
            inventory
                .unknown_terminals
                .lock()
                .unwrap()
                .contains(unknown)
        );
        assert!(!inventory.unknown_terminals.lock().unwrap().contains(gone));
        let shown: Vec<_> = links
            .iter()
            .map(|link| {
                (
                    link.name.as_str(),
                    link.identity.as_str(),
                    link.terminal.as_deref(),
                )
            })
            .collect();
        assert_eq!(
            shown,
            [
                (
                    "Ada > Build",
                    "11111111-1111-4111-8111-111111111111",
                    Some(live)
                ),
                ("terminal ended", "", Some(gone)),
            ]
        );
        assert_eq!(
            &text[links[0].range.clone()],
            format!("tmt/terminal/{live}")
        );
        for literal in [
            format!("x/tmt/terminal/{live}"),
            format!("a@tmt/terminal/{live}"),
            format!("~tmt/terminal/{live}"),
            format!("tmt/terminal/{live}x"),
            "tmt/terminal/term_0123".to_owned(),
            format!("tmt/terminal/{}", live.to_uppercase()),
        ] {
            assert!(
                resolve(&literal, &inventory)
                    .iter()
                    .all(|link| link.terminal.is_none()),
                "{literal}"
            );
        }
    }

    #[test]
    fn canonical_bare_and_at_names_use_longest_complete_words_without_rewriting_source() {
        let text = "night-2. (@night-2-extra), @ben; ben builder @builder night-20 xnight-2 night-2x Night-2";
        let original = text.to_owned();
        let links = resolve(text, &named_inventory());
        assert_eq!(
            links
                .iter()
                .map(|link| &text[link.range.clone()])
                .collect::<Vec<_>>(),
            ["night-2", "@night-2-extra", "@ben", "@builder"]
        );
        assert_eq!(
            links
                .iter()
                .map(|link| link.name.as_str())
                .collect::<Vec<_>>(),
            ["night-2", "@night-2-extra", "@ben", "@builder"]
        );
        assert_eq!(text, original);
    }
    #[test]
    fn tmt_slash_names_link_like_at_names_but_never_inside_a_path_or_address() {
        let text = "ask tmt/night-2, tmt/ben. and @builder; ~/.config/tmt/ben x/tmt/ben a.tmt/ben tmt/night-20 github.com/tmt-ninja/tmt/ben";
        let links = resolve(text, &named_inventory());
        assert_eq!(
            links
                .iter()
                .map(|link| &text[link.range.clone()])
                .collect::<Vec<_>>(),
            ["tmt/night-2", "tmt/ben", "@builder"]
        );
        assert_eq!(
            links[0].name, "tmt/night-2",
            "the source text is shown as written"
        );
    }
    #[test]
    fn the_idle_alert_notice_commands_link_their_member_uuid_and_nothing_else() {
        let ada = "11111111-1111-4111-8111-111111111111";
        let stranger = "99999999-9999-4999-8999-999999999999";
        let text = format!(
            "Look: tmt focus {ada} · Talk: tmt talk {ada} \"<message>\" --detach\n\
             tmt focus {stranger} x{ada} {ada}0 @{ada}"
        );
        let links = resolve(&text, &inventory());
        assert_eq!(
            links
                .iter()
                .map(|link| (
                    &text[link.range.clone()],
                    link.identity.as_str(),
                    link.name.as_str()
                ))
                .collect::<Vec<_>>(),
            [(ada, ada, "Ada"), (ada, ada, "Ada")]
        );
    }
    #[test]
    fn unicode_word_neighbors_and_failed_inventory_never_create_partial_links() {
        let text = "é night-2 林night-2 night-2林; @ben_ @ben- @bené email@ben";
        let mut inventory = named_inventory();
        let links = resolve(text, &inventory);
        assert_eq!(
            links
                .iter()
                .map(|link| &text[link.range.clone()])
                .collect::<Vec<_>>(),
            ["night-2"]
        );
        inventory.error = Some("unavailable".into());
        assert!(resolve("night-2 @ben #tmt:night-2", &inventory).is_empty());
    }
    #[test]
    fn exact_canonical_and_uuid_references_preserve_raw_unicode_ranges() {
        let raw = "請#tmt:ada，問#tmt:林。 (#tmt:11111111-1111-4111-8111-111111111111)!";
        let links = resolve(raw, &inventory());
        assert_eq!(links.len(), 3);
        assert_eq!(
            links.iter().map(|m| m.name.as_str()).collect::<Vec<_>>(),
            ["Ada", "林", "Ada"]
        );
        assert_eq!(&raw[links[1].range.clone()], "#tmt:林");
        assert_eq!(links[0].identity, links[2].identity);
    }
    #[test]
    fn unknown_prefixes_case_aliases_and_failed_inventory_stay_literal() {
        let mut inventory = inventory();
        assert!(resolve("#tmt:adab #tmt:ada-other #tmt:Ada #tmt:unknown", &inventory).is_empty());
        assert_eq!(resolve("#tmt:ada.#tmt:ada", &inventory).len(), 2);
        inventory.error = Some("unavailable".into());
        assert!(resolve("#tmt:ada", &inventory).is_empty());
    }
}

mod interaction_tests {
    use super::*;
    use ratatui::{Terminal, backend::TestBackend};
    fn app() -> App {
        let mut app = crate::board::app::workspace::tests::board();
        app.references = Inventory::from_listed(&Ok(
            serde_json::json!({"identities":[{"id": crate::board::app::workspace::tests::MEMBER,"name":"worker","canonicalName":"worker"}]}),
        ));
        app
    }
    fn paint(app: &App, width: u16, height: u16, y: u16) {
        let mut terminal = Terminal::new(TestBackend::new(width, height)).unwrap();
        terminal
            .draw(|frame| {
                app.member_links.borrow_mut().begin_frame(frame.area());
                assert!(paint_preview(
                    frame,
                    app,
                    Rect::new(2, y, width - 4, 1),
                    "Ask #tmt:worker, please.",
                    tmt_cli_style::Role::Link
                ));
            })
            .unwrap();
    }
    #[test]
    fn anchored_menu_flips_clamps_and_never_covers_the_mention() {
        for width in [60, 100, 160] {
            let screen = Rect::new(0, 0, width, 24);
            for y in [1, 10, 22] {
                let anchor = Rect::new(width - 8, y, 6, 1);
                let menu = menu_area(screen, anchor, 6).unwrap();
                assert_eq!(menu.intersection(screen), menu);
                assert!(menu.intersection(anchor).is_empty());
                assert_eq!(menu.height, 6);
                if y == 22 {
                    assert_eq!(menu.bottom(), anchor.y);
                } else {
                    assert_eq!(menu.y, anchor.bottom());
                }
            }
        }
        assert!(menu_area(Rect::new(0, 0, 60, 4), Rect::new(0, 1, 5, 1), 6).is_none());
    }
    #[test]
    fn preview_hits_open_one_menu_and_outside_click_dismisses_without_action() {
        let mut app = app();
        paint(&app, 60, 24, 3);
        let hit = app.member_links.borrow().hits[0].clone();
        assert_eq!(hit.area, Rect::new(6, 3, 6, 1));
        assert_eq!(
            app.member_link_mouse(MouseEvent {
                kind: MouseEventKind::Down(MouseButton::Left),
                column: 6,
                row: 3,
                modifiers: KeyModifiers::NONE
            }),
            Some(Effect::None)
        );
        assert!(app.menu.is_some());
        assert_eq!(
            app.menu
                .as_ref()
                .unwrap()
                .entries
                .iter()
                .map(|entry| entry.label.as_str())
                .collect::<Vec<_>>(),
            ["Message", "Jump to host", "Show in Agents"],
            "missing copy fields and an unobserved lead hide those actions"
        );
        // An outside press closes the menu where it was last painted, never an unseen one.
        Terminal::new(TestBackend::new(60, 24))
            .unwrap()
            .draw(|frame| crate::board::view::render(frame, &app))
            .unwrap();
        app.mouse(
            MouseEvent {
                kind: MouseEventKind::Down(MouseButton::Left),
                column: 0,
                row: 0,
                modifiers: KeyModifiers::NONE,
            },
            std::time::Instant::now(),
        );
        assert!(app.menu.is_none());
        app.invalidate_frame_geometry();
        assert!(
            app.member_link_mouse(MouseEvent {
                kind: MouseEventKind::Down(MouseButton::Left),
                column: 6,
                row: 3,
                modifiers: KeyModifiers::NONE
            })
            .is_none()
        );
    }
    #[test]
    fn keyboard_uses_only_painted_reader_mentions_and_enter_opens_actions() {
        let mut app = app();
        app.focus = 1;
        paint(&app, 100, 24, 3);
        assert!(
            app.member_link_key(KeyEvent::new(KeyCode::Right, KeyModifiers::NONE))
                .is_none(),
            "composer previews do not become conversation read stops"
        );
        app.member_links.borrow_mut().hits[0].reader = true;
        assert_eq!(
            app.member_link_key(KeyEvent::new(KeyCode::Right, KeyModifiers::NONE)),
            Some(Effect::None)
        );
        assert_eq!(
            app.member_link_key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE)),
            Some(Effect::None)
        );
        assert!(app.menu.is_some());

        // At 60 columns the transcript shows only with read focus. A board refresh repaints it
        // between the paint and Right (#6398): Right still selects the painted mention and Enter
        // opens its actions.
        use crate::board::app::workspace::tests::MEMBER;
        let reply = serde_json::json!({"recipientId":MEMBER,"requestId":"narrow",
            "response":"Mention #tmt:worker with #tmt:unknown."});
        let draw = |app: &App| {
            Terminal::new(TestBackend::new(60, 36))
                .unwrap()
                .draw(|frame| crate::board::view::render(frame, app))
                .unwrap();
        };
        let mut app = self::app();
        app.view.as_mut().unwrap().replies = vec![reply.clone()];
        app.focus = 1;
        draw(&app);
        assert!(app.member_links.borrow().hits.iter().any(|hit| hit.reader));
        let mut refreshed = self::app();
        refreshed.view.as_mut().unwrap().replies = vec![reply];
        let mut loaded =
            crate::board::app::tests::snapshot(crate::board::ALL, serde_json::json!([]));
        loaded.tabs.push(crate::board::ALL.into());
        loaded.view = Ok(refreshed.view.take().unwrap());
        // That refresh's identity listing read failed: the board keeps the last good listing, so
        // the mention still resolves and keeps its link.
        loaded.references = Some(crate::board::inventory::Inventory::from_listed(&Err(
            crate::core::SquadError::new("CORE_UNAVAILABLE", "listing timed out"),
        )));
        app.apply(loaded);
        assert!(
            app.references.error.is_none(),
            "the last good listing stays"
        );
        draw(&app);
        app.key(KeyEvent::new(KeyCode::Right, KeyModifiers::NONE));
        assert!(
            app.member_links.borrow().focused.is_some(),
            "Right selects the mention after the refresh repaint"
        );
        app.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE));
        let menu = app
            .menu
            .as_ref()
            .expect("Enter opens the mention's actions");
        assert!(
            menu.entries.iter().any(|entry| entry.label == "Message"),
            "{:?}",
            menu.entries.iter().map(|e| &e.label).collect::<Vec<_>>()
        );
    }
    #[test]
    fn keyboard_walk_selects_a_live_terminal_link_and_skips_an_ended_one_at_every_width() {
        use crate::board::app::workspace::tests::MEMBER;
        use crate::board::member_terminals::{Completed, List, Listed};
        use crate::board::workspace::OpsTarget;
        let live = "term_0123456789abcdef0123456789abcdef";
        let gone = "term_fedcba9876543210fedcba9876543210";
        for (width, height) in [(160, 40), (100, 40), (80, 30)] {
            let mut app = app();
            app.terminals.finished(
                Completed::Listed(vec![(
                    MEMBER.into(),
                    List::Terminals(vec![Listed {
                        id: live.into(),
                        socket: "/nonexistent/live.sock".into(),
                        busy: false,
                        created_ms: 0,
                        shell: Some("zsh".into()),
                        program: None,
                        name: Some("Build".into()),
                    }]),
                )]),
                0,
            );
            // `gone` belonged to a member no longer listed with it: the board saw it end.
            for terminals in [
                vec![Listed {
                    id: gone.into(),
                    socket: "/nonexistent/gone.sock".into(),
                    busy: false,
                    created_ms: 0,
                    shell: None,
                    program: None,
                    name: None,
                }],
                Vec::new(),
            ] {
                app.terminals.finished(
                    Completed::Listed(vec![("former".into(), List::Terminals(terminals))]),
                    0,
                );
            }
            app.sync_terminal_links();
            app.view.as_mut().unwrap().replies = vec![serde_json::json!({
                "recipientId": MEMBER, "requestId": "terminal-link",
                "response": format!("Ended tmt/terminal/{gone}, read tmt/terminal/{live}."),
            })];
            app.focus = 1;
            let draw = |app: &App| {
                let mut terminal = Terminal::new(TestBackend::new(width, height)).unwrap();
                terminal
                    .draw(|frame| crate::board::view::render(frame, app))
                    .unwrap();
                terminal
                    .backend()
                    .buffer()
                    .content()
                    .iter()
                    .map(|cell| cell.symbol())
                    .collect::<String>()
            };
            let screen = draw(&app);
            assert!(
                screen.contains("Ended terminal ended, read worker > Build."),
                "{width}x{height}: {screen}"
            );
            // The ended reference is no stop: the first Right lands on the live terminal.
            app.key(KeyEvent::new(KeyCode::Right, KeyModifiers::NONE));
            let focused = app.member_links.borrow().focused.clone();
            assert!(
                focused.is_some(),
                "{width}: Right selects the terminal link"
            );
            app.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE));
            assert!(app.menu.is_none(), "{width}: a terminal link opens no menu");
            assert_eq!(app.shell.tab, crate::board::shell::OpsTab::Agents);
            assert!(
                matches!(
                    &app.workspace.selected,
                    Some(OpsTarget::Terminal { identity_id, terminal_id, .. })
                        if identity_id == MEMBER && terminal_id == live
                ),
                "{width}: {:?}",
                app.workspace.selected
            );
            draw(&app);
        }
    }

    #[test]
    fn menu_jump_rechecks_binding_and_uuid_then_show_agents_keeps_draft() {
        use crate::board::app::workspace::tests::MEMBER;
        let mut app = app();
        assert_eq!(
            app.member_link_action(&test_target(), true),
            Effect::Act(Request::Jump(MEMBER.into()))
        );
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
            .unwrap()["presence"] = serde_json::json!("offline");
        assert_eq!(app.member_link_action(&test_target(), true), Effect::None);
        assert!(app.notice.as_ref().unwrap().contains("offline"));
        app.perform(&crate::action::Action::parse("talk").unwrap());
        app.input.as_mut().unwrap().text = "keep #tmt:worker raw".into();
        app.member_link_action(&test_target(), false);
        assert_eq!(app.shell.tab, crate::board::shell::OpsTab::Agents);
        app.perform(&crate::action::Action::parse("talk").unwrap());
        assert_eq!(
            app.input.as_ref().unwrap().text.as_str(),
            "keep #tmt:worker raw"
        );
        app.references.agents.clear();
        assert_eq!(app.member_link_action(&test_target(), true), Effect::None);
        assert!(app.notice.as_ref().unwrap().contains("unavailable"));
    }
    #[test]
    fn styled_wrapping_retains_uuid_tags_but_never_turns_ordinary_urls_into_member_actions() {
        let app = app();
        let source = "[worker](https://example.com) **#tmt:worker**, #tmt:missing";
        let mapped = crate::board::markdown::render_with_members(
            source,
            12,
            app.look(),
            Some(&app.references),
        );
        let text: String = mapped
            .lines
            .iter()
            .flat_map(|line| &line.spans)
            .map(|span| span.content.as_ref())
            .collect();
        assert!(!text.contains("#tmt:worker"));
        assert!(text.contains("#tmt:missing"));
        let links: Vec<_> = mapped.mentions.iter().flatten().collect();
        // The ordinary URL opens a link popover, never a member menu.
        assert!(
            links
                .iter()
                .any(|link| link.target == Target::Url("https://example.com".into()))
        );
        let members: Vec<_> = links
            .iter()
            .filter(|link| matches!(link.target, Target::Member(_)))
            .collect();
        assert!(members.iter().all(|link| link.target
            == Target::Member(crate::board::app::workspace::tests::MEMBER.into())));
        assert_eq!(members.iter().map(|link| link.width).sum::<usize>(), 6);
    }
    #[test]
    fn painted_web_links_become_spans_that_share_an_id_per_link_and_skip_other_schemes() {
        let mut app = app();
        app.view.as_mut().unwrap().replies = vec![serde_json::json!({
            "recipientId":crate::board::app::workspace::tests::MEMBER,
            "requestId":"web-spans",
            "response":"See [docs](https://example.com/x), [docs](https://example.com/y) and [mail](mailto:a@example.com)."
        })];
        app.focus = 1;
        let mut terminal = Terminal::new(TestBackend::new(100, 36)).unwrap();
        terminal
            .draw(|frame| crate::board::view::render(frame, &app))
            .unwrap();
        let spans = app.member_links.borrow().web_spans();
        // Two web links; the mail address stays a popover-only link.
        assert_eq!(spans.len(), 2, "{spans:?}");
        assert!(spans.iter().all(|span| span.area.width == 4));
        let open = |index: usize| String::from_utf8(spans[index].open().to_vec()).unwrap();
        assert!(
            open(0).contains(";https://example.com/x\x1b\\"),
            "{:?}",
            open(0)
        );
        assert!(
            open(1).contains(";https://example.com/y\x1b\\"),
            "{:?}",
            open(1)
        );
        assert_ne!(open(0).split(';').nth(1), open(1).split(';').nth(1));
    }
    fn painted_reader() -> App {
        let mut app = app();
        app.view.as_mut().unwrap().replies = vec![serde_json::json!({
            "recipientId":crate::board::app::workspace::tests::MEMBER,
            "requestId":"mention-navigation", "response":"Read #tmt:worker."
        })];
        app.focus = 1;
        let mut terminal = Terminal::new(TestBackend::new(100, 36)).unwrap();
        terminal
            .draw(|frame| crate::board::view::render(frame, &app))
            .unwrap();
        assert!(app.member_links.borrow().hits.iter().any(|hit| hit.reader));
        app
    }
    #[test]
    fn tab_and_backtab_keep_switching_panes_with_a_visible_focused_mention() {
        let mut app = painted_reader();
        app.key(KeyEvent::new(KeyCode::Right, KeyModifiers::NONE));
        assert!(app.member_links.borrow().focused.is_some());
        for code in [
            KeyCode::Tab,
            KeyCode::Tab,
            KeyCode::BackTab,
            KeyCode::BackTab,
        ] {
            let before = app.focus;
            assert_eq!(
                app.key(KeyEvent::new(code, KeyModifiers::NONE)),
                Effect::None
            );
            assert_ne!(app.focus, before, "{code:?} keeps its pane action");
            assert!(app.menu.is_none());
            let mut terminal = Terminal::new(TestBackend::new(100, 36)).unwrap();
            terminal
                .draw(|frame| crate::board::view::render(frame, &app))
                .unwrap();
            assert!(app.member_links.borrow().hits.iter().any(|hit| hit.reader));
        }
    }
    #[test]
    fn authored_reader_bindings_win_over_mention_navigation_and_activation() {
        use crate::board::app::workspace::tests::MEMBER;
        for (event, code) in [
            ("left", KeyCode::Left),
            ("right", KeyCode::Right),
            ("enter", KeyCode::Enter),
            ("tab", KeyCode::Tab),
            ("backtab", KeyCode::BackTab),
        ] {
            let mut app = painted_reader();
            app.key(KeyEvent::new(KeyCode::Right, KeyModifiers::NONE));
            assert!(app.member_links.borrow().focused.is_some());
            let path = std::env::temp_dir().join(format!(
                "ops-member-link-binding-{}-{event}.toml",
                std::process::id()
            ));
            std::fs::write(&path, format!("[bind]\n{event} = 'run recorder {{id}}'\n")).unwrap();
            let config = crate::config::Config::read(path.clone()).unwrap();
            app.view
                .as_mut()
                .unwrap()
                .home
                .as_mut()
                .unwrap()
                .workspace
                .configure(&config)
                .unwrap();
            std::fs::remove_file(path).unwrap();
            assert_eq!(
                app.key(KeyEvent::new(code, KeyModifiers::NONE)),
                Effect::Act(Request::Run(vec!["recorder".into(), MEMBER.into()])),
                "authored {event} must reach the ordinary binding dispatcher"
            );
            assert!(app.menu.is_none());
        }
    }
}

mod additional_tests {
    use super::*;
    use crate::board::app::workspace::tests::{MEMBER, board};
    use ratatui::{Terminal, backend::TestBackend};
    #[test]
    fn wrapped_reference_is_one_keyboard_stop_and_repeated_occurrences_are_distinct() {
        let mut app = board();
        app.focus = 1;
        app.references = Inventory::from_listed(&Ok(
            serde_json::json!({"identities":[{"id":MEMBER,"name":"Long Worker Name","canonicalName":"worker"}]}),
        ));
        let mapped = crate::board::markdown::render_with_members(
            "#tmt:worker / #tmt:worker",
            8,
            app.look(),
            Some(&app.references),
        );
        assert!(mapped.mentions.iter().flatten().count() > 2);
        let mut terminal = Terminal::new(TestBackend::new(8, 24)).unwrap();
        terminal
            .draw(|frame| {
                app.member_links.borrow_mut().begin_frame(frame.area());
                paint_hits(
                    frame,
                    &app,
                    frame.area(),
                    0,
                    24,
                    &mapped.mentions,
                    Paint {
                        reader: true,
                        role: tmt_cli_style::Role::Link,
                        transcript: None,
                    },
                );
            })
            .unwrap();
        app.member_link_key(KeyEvent::new(KeyCode::Right, KeyModifiers::NONE));
        assert_eq!(
            app.member_links
                .borrow()
                .focused
                .as_ref()
                .unwrap()
                .occurrence,
            0
        );
        app.member_link_key(KeyEvent::new(KeyCode::Right, KeyModifiers::NONE));
        assert_eq!(
            app.member_links
                .borrow()
                .focused
                .as_ref()
                .unwrap()
                .occurrence,
            1
        );
        app.member_link_key(KeyEvent::new(KeyCode::Left, KeyModifiers::NONE));
        assert_eq!(
            app.member_links
                .borrow()
                .focused
                .as_ref()
                .unwrap()
                .occurrence,
            0
        );
    }
    #[test]
    fn configured_host_argv_is_resolved_for_the_mentioned_uuid_without_changing_selection() {
        let mut app = board();
        app.references = Inventory::from_listed(&Ok(
            serde_json::json!({"identities":[{"id":MEMBER,"name":"worker","canonicalName":"worker"}]}),
        ));
        let target = app.workspace.selected.clone().unwrap();
        let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
        snapshot.rows.get_mut(&target).unwrap()["pane"]["location"]["host"] =
            serde_json::json!("herdr");
        snapshot
            .keys
            .get_mut(&crate::config::OpsKeyScope::Member)
            .unwrap()
            .insert(
                "J".into(),
                crate::action::Action::parse("run recorder {id}").unwrap(),
            );
        app.driver = crate::config::KeyDriver::Hosted;
        let opening = OpsTarget::Squad(crate::board::app::workspace::tests::ROOM.into());
        app.workspace.selected = Some(opening.clone());
        assert_eq!(
            app.member_link_action(&test_target(), true),
            Effect::Act(Request::Run(vec!["recorder".into(), MEMBER.into()]))
        );
        assert_eq!(app.workspace.selected.as_ref(), Some(&opening));
        let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
        snapshot.rows.get_mut(&target).unwrap()["pane"]["location"]["host"] =
            serde_json::json!("tmux");
        let lead = "33333333-3333-4333-8333-333333333333";
        snapshot.roster.squads[0].lead = Some(lead.into());
        snapshot
            .keys
            .get_mut(&crate::config::OpsKeyScope::Member)
            .unwrap()
            .insert(
                "J".into(),
                crate::action::Action::parse("jump lead").unwrap(),
            );
        app.driver = crate::config::KeyDriver::Tmux;
        assert_eq!(
            app.member_link_action(&test_target(), true),
            Effect::None,
            "retired implicit lead targeting is refused by the shared action admission"
        );
        assert!(
            app.notice
                .as_ref()
                .unwrap()
                .contains("implicit lead targeting is retired")
        );
        assert_eq!(app.workspace.selected.as_ref(), Some(&opening));
    }
}

mod visibility_tests {
    use super::*;
    #[test]
    fn hidden_selection_keeps_ordinary_global_keys_while_explicit_mention_uses_its_host_context() {
        use crate::board::app::workspace::tests::{MEMBER, ROOM, board};
        use crate::config::OpsKeyScope;
        let mut app = board();
        app.references = Inventory::from_listed(&Ok(
            serde_json::json!({"identities":[{"id":MEMBER,"name":"worker","canonicalName":"worker"}]}),
        ));
        let target = app.workspace.selected.clone().unwrap();
        let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
        snapshot.preferences.hidden.insert(ROOM.into());
        let action = crate::action::Action::parse("run recorder {id}").unwrap();
        snapshot.hosts.insert(
            "tmux".into(),
            [(OpsKeyScope::Member, [("J".into(), action.clone())].into())].into(),
        );
        app.workspace_reconcile();
        assert!(!app.workspace_selection_visible());
        assert_eq!(
            app.bindings()["J"].verb,
            crate::action::Verb::Jump,
            "hidden row supplies no implicit host override"
        );
        assert_eq!(
            app.member_link_jump(&target).unwrap(),
            action,
            "explicit UUID reference uses its own live host context"
        );
        assert_eq!(
            app.member_link_action(&test_target(), true),
            Effect::Act(Request::Run(vec!["recorder".into(), MEMBER.into()]))
        );
        assert!(
            !app.workspace.visibility.reveal_hidden,
            "jumping does not reveal or navigate hidden rows"
        );
    }
}

mod frozen_membership_tests {
    use super::*;
    use crate::board::app::workspace::tests::{MEMBER, board};
    fn app() -> App {
        let mut app = board();
        app.references = Inventory::from_listed(&Ok(
            serde_json::json!({"identities":[{"id":MEMBER,"name":"worker","canonicalName":"worker"}]}),
        ));
        app
    }
    #[test]
    fn menu_refuses_the_frozen_membership_even_when_the_identity_now_has_a_different_context() {
        let mut app = app();
        let target = test_target();
        app.member_links
            .borrow_mut()
            .begin_frame(Rect::new(0, 0, 100, 36));
        app.open_member_link(Hit {
            surface: Rect::default(),
            area: Rect::new(4, 10, 6, 1),
            target: Target::Member(MEMBER.into()),
            checklist: None,
            reader: true,
            occurrence: 0,
            transcript: None,
        });
        let choice = app
            .menu
            .as_ref()
            .unwrap()
            .entries
            .iter()
            .find(|entry| entry.label == "Show in Agents")
            .unwrap()
            .choice
            .clone();
        assert!(
            matches!(&choice, Choice::MemberLink { target: retained, .. } if retained == &target)
        );
        let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
        let row = snapshot.rows.remove(&target).unwrap();
        snapshot.roster.squads[0].members.clear();
        snapshot.roster.squads[0].member_states.clear();
        let pool = OpsTarget::Member {
            room_id: None,
            identity_id: MEMBER.into(),
        };
        snapshot.rows.insert(pool.clone(), row);
        assert_eq!(
            app.member_link_target(MEMBER),
            Some(pool),
            "the identity still resolves; only its frozen membership changed"
        );
        assert_eq!(app.choose(choice), Effect::None);
        assert!(app.notice.as_ref().unwrap().contains("membership changed"));
        assert_eq!(app.workspace.selected, Some(target));
    }
    #[test]
    fn flat_overview_identity_resolves_an_acquired_membership_before_showing_agents() {
        let mut app = app();
        app.shell.tab = crate::board::shell::OpsTab::Agents;

        app.workspace.selected = Some(OpsTarget::Member {
            room_id: None,
            identity_id: MEMBER.into(),
        });
        app.workspace_reconcile();
        let target = app.member_link_target(MEMBER).unwrap();
        assert_eq!(
            target,
            test_target(),
            "a flat monitor occurrence is not mistaken for Common pool membership"
        );
        app.member_link_action(&target, false);
        assert_eq!(app.shell.tab, crate::board::shell::OpsTab::Agents);
        assert_eq!(app.workspace.selected, Some(test_target()));
    }
}

mod named_surface_tests {
    use super::*;
    use crate::{
        action::{Action, Verb},
        board::app::workspace::tests::{MEMBER, ROOM, board},
        config::OpsKeyScope,
    };
    use ratatui::{Terminal, backend::TestBackend, style::Modifier};

    fn app() -> App {
        let mut app = board();
        app.references = Inventory::from_listed(&Ok(serde_json::json!({"identities":[
            {"id":MEMBER, "name":"worker", "canonicalName":"night-2"}
        ]})));
        app
    }
    fn open(app: &mut App) {
        app.member_links
            .borrow_mut()
            .begin_frame(Rect::new(0, 0, 100, 36));
        app.open_member_link(Hit {
            area: Rect::new(5, 5, 7, 1),
            surface: Rect::new(0, 5, 100, 1),
            target: Target::Member(MEMBER.into()),
            checklist: None,
            reader: false,
            occurrence: 0,
            transcript: None,
        });
    }
    #[test]
    fn member_menu_reuses_configured_five_row_actions_and_revalidates_before_activation() {
        let mut app = app();
        let target = test_target();
        let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
        snapshot.roster.squads[0].lead = Some(MEMBER.into());
        snapshot
            .keys
            .get_mut(&OpsKeyScope::Member)
            .unwrap()
            .insert("y".into(), Action::parse("copy {name}").unwrap());
        snapshot
            .keys
            .get_mut(&OpsKeyScope::Member)
            .unwrap()
            .insert("a".into(), Action::parse("annotate lead").unwrap());
        open(&mut app);
        assert_eq!(
            app.menu
                .as_ref()
                .unwrap()
                .entries
                .iter()
                .map(|entry| entry.label.as_str())
                .collect::<Vec<_>>(),
            [
                "Message",
                "Jump to host",
                "Copy",
                "Note to lead",
                "Show in Agents"
            ]
        );
        let copy = app
            .menu
            .as_ref()
            .unwrap()
            .entries
            .iter()
            .find(|entry| entry.label == "Copy")
            .unwrap()
            .choice
            .clone();
        let message = app.menu.as_ref().unwrap().entries[0].choice.clone();
        let note = app
            .menu
            .as_ref()
            .unwrap()
            .entries
            .iter()
            .find(|entry| entry.label == "Note to lead")
            .unwrap()
            .choice
            .clone();
        app.menu = None;
        let selected = app.workspace.selected.clone();
        assert!(
            matches!(app.choose(copy.clone()), Effect::Act(Request::Copy {text, ..}) if text == "worker")
        );
        assert_eq!(app.workspace.selected, selected, "copy does not navigate");
        app.choose(message);
        assert!(app.input.is_some());
        assert_eq!(app.workspace.selected.as_ref(), Some(&target));
        assert_eq!(app.focus, 1);
        assert_eq!(app.shell.tab, crate::board::shell::OpsTab::Agents);
        app.input = None;
        app.choose(note);
        assert!(matches!(
            app.input.as_ref().unwrap().compose,
            crate::board::app::Compose::Annotate { .. }
        ));
        app.input = None;
        let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
        snapshot
            .keys
            .get_mut(&OpsKeyScope::Member)
            .unwrap()
            .insert("y".into(), Action::parse("copy {id}").unwrap());
        assert_eq!(app.choose(copy), Effect::None);
        assert!(app.notice.as_ref().unwrap().contains("changed"));
        assert_eq!(app.workspace.selected.as_ref(), Some(&target));
        assert!(matches!(target, OpsTarget::Member {room_id:Some(ref room), ..} if room == ROOM));
    }
    #[test]
    fn plain_fields_cache_hits_and_never_link_a_name_created_by_clipping() {
        let app = app();
        let mut terminal = Terminal::new(TestBackend::new(60, 12)).unwrap();
        let mut builds = None;
        for _ in 0..3 {
            terminal
                .draw(|frame| {
                    app.member_links.borrow_mut().begin_frame(frame.area());
                    let area = Rect::new(3, 2, 20, 1);
                    let row = crate::board::key_value::Row {
                        key: "task",
                        value: crate::board::key_value::Value::Observed("night-2"),
                        source: None,
                    };
                    crate::board::key_value::paint(frame, &app, area, &row);
                })
                .unwrap();
            let current = app.member_links.borrow().builds;
            if let Some(previous) = builds {
                assert_eq!(
                    current, previous,
                    "unchanged fields reuse their projections"
                );
            } else {
                assert!(current > 0);
                builds = Some(current);
            }
        }
        let hit = app.member_links.borrow().hits[0].clone();
        assert_eq!(hit.area.width, 7);
        assert!(!hit.reader);
        for x in hit.area.x..hit.area.right() {
            let cell = &terminal.backend().buffer()[(x, hit.area.y)];
            assert!(cell.modifier.contains(Modifier::UNDERLINED));
            assert!(!cell.modifier.contains(Modifier::BOLD));
            assert_eq!(
                cell.fg,
                app.look()
                    .role(tmt_cli_style::Role::Text)
                    .fg
                    .unwrap_or(ratatui::style::Color::Reset)
            );
        }
        terminal
            .draw(|frame| {
                app.member_links.borrow_mut().begin_frame(frame.area());
                paint_plain_hits(
                    frame,
                    &app,
                    Rect::new(0, 0, 10, 1),
                    "night-20",
                    "night-2…",
                    false,
                );
            })
            .unwrap();
        assert!(app.member_links.borrow().hits.is_empty());
        assert!(
            app.member_link_binding(&test_target(), Verb::Copy)
                .is_none()
        );
    }
    #[test]
    fn plain_fields_use_the_resolved_occurrence_not_an_earlier_prefix() {
        let app = app();
        let mut terminal = Terminal::new(TestBackend::new(60, 12)).unwrap();
        for (source, displayed, expected) in [
            (
                "night-20 before night-2",
                "night-20 before night-2",
                Some(16),
            ),
            ("xnight-2 then night-2", "xnight-2 then night-2", Some(14)),
            ("night-20 before night-2", "night-2…", None),
        ] {
            terminal
                .draw(|frame| {
                    app.member_links.borrow_mut().begin_frame(frame.area());
                    let area = Rect::new(3, 2, 50, 1);
                    tmt_tui::components::strip::paint_left(
                        frame.buffer_mut(),
                        area,
                        ratatui::text::Line::raw(displayed),
                    );
                    paint_plain_hits(frame, &app, area, source, displayed, false);
                })
                .unwrap();
            let links = app.member_links.borrow();
            match expected {
                Some(column) => {
                    assert_eq!(links.hits.len(), 1, "{source}");
                    assert_eq!(links.hits[0].area.x, 3 + column, "{source}");
                }
                None => assert!(
                    links.hits.is_empty(),
                    "clipping must not borrow a later source occurrence"
                ),
            }
        }
    }
    fn paint_row(app: &App, source: &str) {
        let index = app
            .workspace_rows()
            .iter()
            .position(|row| Some(&row.target) == app.workspace.selected.as_ref())
            .unwrap();
        app.hits.borrow_mut().clear();
        app.hits.borrow_mut().push(crate::board::app::Hit {
            x: 2,
            y: 3,
            width: 54,
            target: crate::board::app::HitTarget::Row(index),
        });
        let mut terminal = Terminal::new(TestBackend::new(60, 12)).unwrap();
        terminal
            .draw(|frame| {
                app.member_links.borrow_mut().begin_frame(frame.area());
                let area = Rect::new(2, 3, 54, 1);
                tmt_tui::components::strip::paint_left(
                    frame.buffer_mut(),
                    area,
                    ratatui::text::Line::raw(source),
                );
                paint_plain_hits(frame, app, area, source, source, false);
            })
            .unwrap();
    }
    #[test]
    fn row_at_focus_preserves_fold_keys_and_authored_bindings_and_exits_on_movement() {
        let mut app = app();
        app.focus = 0;
        paint_row(&app, "night-2 then night-2");
        let key = |code| KeyEvent::new(code, KeyModifiers::NONE);
        assert_eq!(
            app.member_link_key(key(KeyCode::Left)),
            None,
            "fold keeps its ordinary owner"
        );
        assert_eq!(
            app.member_link_key(key(KeyCode::Char('@'))),
            Some(Effect::None)
        );
        assert!(app.menu.is_none());
        assert_eq!(
            app.member_links
                .borrow()
                .focused
                .as_ref()
                .unwrap()
                .occurrence,
            0
        );
        app.member_link_key(key(KeyCode::Right));
        assert_eq!(
            app.member_links
                .borrow()
                .focused
                .as_ref()
                .unwrap()
                .occurrence,
            1
        );
        assert_eq!(app.member_link_hint(), Some("←→ name  ⏎ menu  Esc back"));
        app.member_link_key(key(KeyCode::Enter));
        assert!(app.menu.is_some());
        app.menu = None;
        app.member_link_key(key(KeyCode::Esc));
        assert!(app.member_links.borrow().focused.is_none());
        app.member_link_key(key(KeyCode::Char('@')));
        assert_eq!(app.member_link_key(key(KeyCode::Down)), None);
        assert!(app.member_links.borrow().focused.is_none());
        assert_eq!(
            app.member_link_key(key(KeyCode::Right)),
            None,
            "expand is restored"
        );
        app.view
            .as_mut()
            .unwrap()
            .home
            .as_mut()
            .unwrap()
            .workspace
            .keys
            .get_mut(&OpsKeyScope::Member)
            .unwrap()
            .insert("@".into(), Action::parse("copy {name}").unwrap());
        assert_eq!(app.member_link_key(key(KeyCode::Char('@'))), None);
        assert!(
            matches!(app.key(key(KeyCode::Char('@'))), Effect::Act(Request::Copy {text, ..}) if text == "worker")
        );
    }
    #[test]
    fn single_row_link_opens_directly_and_the_footer_never_lists_names() {
        let mut app = app();
        app.focus = 0;
        app.shell.tab = crate::board::shell::OpsTab::Agents;

        paint_row(&app, "ask night-2");
        for width in 0..=160 {
            let baseline = {
                let held = std::mem::take(&mut app.member_links.borrow_mut().hits);
                let text = crate::board::view::footer::agents_hints(&app, width).unwrap();
                app.member_links.borrow_mut().hits = held;
                text
            };
            // `@` is listed in `?` only; the footer keeps the row's keys.
            let actual = crate::board::view::footer::agents_hints(&app, width).unwrap();
            assert!(!actual.contains("@ names"), "{actual}");
            assert_eq!(actual, baseline);
        }
        app.member_link_key(KeyEvent::new(KeyCode::Char('@'), KeyModifiers::NONE));
        assert!(app.menu.is_some());
        assert!(app.member_links.borrow().focused.is_none());
    }
    fn rendered_scene(
        scene: &str,
        width: u16,
        look: crate::look::Look,
    ) -> (App, Terminal<TestBackend>) {
        let mut app = app();
        let target = test_target();
        app.view.as_mut().unwrap().look = look;
        let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
        for held in snapshot.squad_looks.values_mut() {
            *held = look;
        }
        snapshot.rows.get_mut(&target).unwrap()["fields"] =
            serde_json::json!({"task":"Review night-2 then @night-2; ben builder stay plain"});
        app.overview_rows.borrow_mut().clear();
        if scene == "task" || scene == "notice" {
            app.shell.tab = crate::board::shell::OpsTab::Agents;

            // The selected squad detail owns the lead's task surface.
            if scene == "task" {
                snapshot.roster.squads[0].lead = Some(MEMBER.into());
                app.workspace.selected =
                    Some(crate::board::workspace::OpsTarget::Squad(ROOM.into()));
                app.workspace_reconcile();
            }
            app.focus = 0;
        } else {
            app.shell.tab = crate::board::shell::OpsTab::Agents;
            app.focus = 1;
            app.view.as_mut().unwrap().replies = vec![serde_json::json!({
                "recipientId":MEMBER, "requestId":"name-link-source", "response":"Ask **@night-2** or night-2.\n> night-2 is still an exact quote.\nben builder stay plain."
            })];
        }
        if scene == "notice" {
            app.say("Saved view for night-2");
        }
        let mut terminal = Terminal::new(TestBackend::new(width, 36)).unwrap();
        terminal
            .draw(|frame| crate::board::view::render(frame, &app))
            .unwrap();
        if scene == "pane-output" {
            let key = app
                .pane_output_read()
                .expect("visible selected member can read pane output");
            app.apply_pane_output(
                key,
                crate::board::recent_responses::Observation::observed(vec![
                    crate::board::recent_responses::Item {
                        response_id: None,
                        provider: "codex".into(),
                        text: "Pane output mentions night-2 without request authority".into(),
                        ended_ms: crate::status::now_ms(),
                        truncated: false,
                        original_bytes: 0,
                        session: None,
                    },
                ]),
            );
            terminal
                .draw(|frame| crate::board::view::render(frame, &app))
                .unwrap();
        }
        if scene == "menu" {
            let hit = app
                .member_links
                .borrow()
                .hits
                .iter()
                .find(|hit| hit.reader)
                .expect("exchange reference is visible")
                .clone();
            app.open_member_link(hit);
            terminal
                .draw(|frame| crate::board::view::render(frame, &app))
                .unwrap();
        }
        assert_eq!(app.look(), look);
        (app, terminal)
    }
    #[test]
    fn real_exchange_task_and_notice_surfaces_publish_only_visible_link_cells() {
        let _no_commands = crate::runner::forbid_commands();
        for scene in ["exchange", "task", "notice", "pane-output"] {
            let (app, terminal) = rendered_scene(scene, 160, crate::look::Look::default());
            let links = app.member_links.borrow();
            assert!(
                !links.hits.is_empty(),
                "{scene}: {:?}",
                terminal
                    .backend()
                    .buffer()
                    .content
                    .chunks(usize::from(terminal.backend().buffer().area.width))
                    .map(|row| row.iter().map(|cell| cell.symbol()).collect::<String>())
                    .find(|row| row.contains("Review"))
            );
            for hit in &links.hits {
                assert_eq!(
                    hit.area.intersection(terminal.backend().buffer().area),
                    hit.area
                );
                let text = (hit.area.x..hit.area.right())
                    .map(|x| terminal.backend().buffer()[(x, hit.area.y)].symbol())
                    .collect::<String>();
                assert!(text.contains("night-2"), "{scene}: {text}");
            }
            if scene == "notice" {
                assert!(links.hits.iter().any(|hit| hit.area.y == 35));
            }
            if scene == "exchange" {
                assert_eq!(
                    app.view.as_ref().unwrap().replies[0]["response"],
                    "Ask **@night-2** or night-2.\n> night-2 is still an exact quote.\nben builder stay plain."
                );
            }
        }
    }
    #[test]
    #[ignore = "explicit member name-link renderer evidence export"]
    fn capture_member_names_packet() {
        let _no_commands = crate::runner::forbid_commands();
        let output = std::env::var("TMT_MEMBER_NAMES_PACKET").expect("task-owned output path");
        let mut frames = Vec::new();
        crate::status::with_now_ms(1_791_600_000_000, || {
            for scene in ["exchange", "task", "notice", "pane-output", "menu"] {
                for width in [160, 100, 60] {
                    for (base, depth) in [
                        ("tmt", tmt_cli_style::Depth::TrueColor),
                        ("tmt-light", tmt_cli_style::Depth::TrueColor),
                        ("tmt", tmt_cli_style::Depth::None),
                    ] {
                        let look = crate::look::Look {
                            theme: tmt_cli_style::Theme::new(
                                tmt_cli_style::Base::parse(base).unwrap(),
                            ),
                            depth,
                        };
                        let (app, terminal) = rendered_scene(scene, width, look);
                        let buffer = terminal.backend().buffer();
                        let lines: Vec<_> = buffer
                            .content
                            .chunks(usize::from(width))
                            .map(|row| row.iter().map(|cell| cell.symbol()).collect::<String>())
                            .collect();
                        let cells:Vec<_> = buffer.content.iter().map(|cell| serde_json::json!({"symbol":cell.symbol(),"fg":format!("{:?}",cell.fg),"bg":format!("{:?}",cell.bg),"modifier":format!("{:?}",cell.modifier)})).collect();
                        let hits:Vec<_> = app.member_links.borrow().hits.iter().map(|hit|serde_json::json!({"x":hit.area.x,"y":hit.area.y,"width":hit.area.width,"height":hit.area.height,"identity":match &hit.target { Target::Member(id) | Target::Terminal(id) | Target::Work(id) | Target::Checklist(id) | Target::Url(id) | Target::File(id) => id, Target::Command(command) => &command.shown, Target::FenceCopy { .. } => "FenceCopy", Target::FenceRun { command, .. } => command, Target::TalkRun { .. } => "TalkRun", Target::TerminalSend { .. } => "TerminalSend" },"reader":hit.reader})).collect();
                        frames.push(serde_json::json!({"scene":scene,"width":width,"height":36,"base":base,"depth":format!("{depth:?}"),"lines":lines,"cells":cells,"memberHits":hits}));
                    }
                }
            }
        });
        assert_eq!(frames.len(), 45);
        std::fs::write(output, serde_json::to_vec(&frames).unwrap()).unwrap();
    }
    #[test]
    fn hover_uses_the_selected_row_background_and_leaves_links_normal_weight() {
        let mut app = app();
        let look = crate::look::Look {
            theme: tmt_cli_style::Theme::new(tmt_cli_style::Base::Tmt),
            depth: tmt_cli_style::Depth::TrueColor,
        };
        app.view.as_mut().unwrap().look = look;
        for held in app
            .view
            .as_mut()
            .unwrap()
            .home
            .as_mut()
            .unwrap()
            .workspace
            .squad_looks
            .values_mut()
        {
            *held = look;
        }
        let mut terminal = Terminal::new(TestBackend::new(60, 12)).unwrap();
        let draw = |terminal: &mut Terminal<TestBackend>| {
            terminal
                .draw(|frame| {
                    app.member_links.borrow_mut().begin_frame(frame.area());
                    crate::board::key_value::paint(
                        frame,
                        &app,
                        Rect::new(2, 2, 40, 1),
                        &crate::board::key_value::Row {
                            key: "task",
                            value: crate::board::key_value::Value::Observed("night-2"),
                            source: None,
                        },
                    );
                })
                .unwrap();
        };
        draw(&mut terminal);
        let hit = app.member_links.borrow().hits[0].clone();
        assert!(
            app.member_links
                .borrow_mut()
                .move_pointer((hit.area.x, hit.area.y).into(), true)
        );
        draw(&mut terminal);
        for x in hit.area.x..hit.area.right() {
            let cell = &terminal.backend().buffer()[(x, hit.area.y)];
            assert_eq!(cell.bg, look.selection().bg.unwrap());
            assert!(cell.modifier.contains(Modifier::UNDERLINED));
            assert!(!cell.modifier.contains(Modifier::BOLD));
        }
        assert!(
            app.member_links
                .borrow_mut()
                .move_pointer((0, 0).into(), true)
        );
        draw(&mut terminal);
        assert_ne!(
            terminal.backend().buffer()[(hit.area.x, hit.area.y)].bg,
            look.selection().bg.unwrap()
        );
    }
    #[test]
    fn anchored_member_menu_shortcut_letters_use_neutral_text_color() {
        for base in [tmt_cli_style::Base::Tmt, tmt_cli_style::Base::TmtLight] {
            let look = crate::look::Look {
                theme: tmt_cli_style::Theme::new(base),
                depth: tmt_cli_style::Depth::TrueColor,
            };
            let (_app, terminal) = rendered_scene("menu", 100, look);
            let buffer = terminal.backend().buffer();
            let row = (0..buffer.area.height)
                .find_map(|y| {
                    let text = (0..buffer.area.width)
                        .map(|x| buffer[(x, y)].symbol())
                        .collect::<String>();
                    let start = text.find("Copy")?;
                    Some((y, text[..start].chars().count() as u16 - 3))
                })
                .expect("Copy is available in this member menu");
            assert_eq!(buffer[(row.1, row.0)].symbol(), "y");
            assert_eq!(
                buffer[(row.1, row.0)].fg,
                look.role(tmt_cli_style::Role::Text).fg.unwrap()
            );
        }
    }
    #[test]
    fn rendered_exchange_names_use_text_color_even_after_reader_hit_paint() {
        for base in [tmt_cli_style::Base::Tmt, tmt_cli_style::Base::TmtLight] {
            let look = crate::look::Look {
                theme: tmt_cli_style::Theme::new(base),
                depth: tmt_cli_style::Depth::TrueColor,
            };
            let (app, terminal) = rendered_scene("exchange", 160, look);
            let links = app.member_links.borrow();
            assert!(!links.hits.is_empty());
            for hit in &links.hits {
                for x in hit.area.x..hit.area.right() {
                    let cell = &terminal.backend().buffer()[(x, hit.area.y)];
                    assert_eq!(
                        cell.fg,
                        look.role(tmt_cli_style::Role::Text)
                            .fg
                            .unwrap_or(ratatui::style::Color::Reset)
                    );
                    assert!(cell.modifier.contains(Modifier::UNDERLINED));
                    assert!(!cell.modifier.contains(Modifier::BOLD));
                }
            }
        }
    }
    #[test]
    fn squad_detail_mentions_do_not_take_a_same_named_row_title_as_their_geometry() {
        let (mut app, mut terminal) = rendered_scene("task", 160, crate::look::Look::default());
        let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
        snapshot.roster.members.get_mut(MEMBER).unwrap().name = "night-2".into();
        snapshot.rows.get_mut(&test_target()).unwrap()["name"] = serde_json::json!("night-2");
        snapshot.roster.squads[0].name = "night-2".into();
        app.overview_rows.borrow_mut().clear();
        terminal
            .draw(|frame| crate::board::view::render(frame, &app))
            .unwrap();
        let row = app
            .hits
            .borrow()
            .iter()
            .find(|hit| hit.target == crate::board::app::HitTarget::Row(1))
            .cloned()
            .unwrap();
        let links = app.member_links.borrow();
        let task_links: Vec<_> = links
            .hits
            .iter()
            .filter(|hit| !hit.reader && hit.area.y != row.y)
            .collect();
        assert_eq!(task_links.len(), 2);
        assert!(
            task_links
                .iter()
                .all(|hit| hit.surface.x >= row.x + row.width && hit.area.x >= hit.surface.x),
            "task links must stay in the squad detail, not the same named row: {task_links:?}"
        );
    }
}

mod raw_link_tests {
    use super::*;
    use ratatui::{Terminal, backend::TestBackend};

    fn app() -> App {
        let mut app = crate::board::app::workspace::tests::board();
        app.focus = 1;
        app
    }

    fn hits(app: &App) -> Vec<Hit> {
        app.member_links.borrow().hits.clone()
    }

    fn paint_plain(app: &App, terminal: &mut Terminal<TestBackend>, source: &str, displayed: &str) {
        terminal
            .draw(|frame| {
                app.member_links.borrow_mut().begin_frame(frame.area());
                let area = Rect::new(2, 1, 60, 1);
                tmt_tui::components::strip::paint_left(
                    frame.buffer_mut(),
                    area,
                    ratatui::text::Line::raw(displayed),
                );
                paint_plain_hits(frame, app, area, source, displayed, false);
            })
            .unwrap();
    }

    fn down(column: u16, row: u16) -> MouseEvent {
        MouseEvent {
            kind: MouseEventKind::Down(MouseButton::Left),
            column,
            row,
            modifiers: KeyModifiers::NONE,
        }
    }

    #[test]
    fn a_plain_row_links_bare_web_urls_by_the_transcript_rule_only() {
        let app = app();
        let mut terminal = Terminal::new(TestBackend::new(70, 4)).unwrap();
        let source = "see https://example.com/a_b?q=1). or file:///tmp/x httpfoo javascript:x";
        paint_plain(&app, &mut terminal, source, source);
        let hits = hits(&app);
        assert_eq!(hits.len(), 1, "{hits:?}");
        assert_eq!(
            hits[0].target,
            Target::Url("https://example.com/a_b?q=1".into())
        );
        assert_eq!(
            hits[0].area,
            Rect::new(2 + 4, 1, 27, 1),
            "no trailing ')' or '.'"
        );
        // The same token rule decides the transcript's bare links.
        for token in ["https://example.com/a_b?q=1", "http://x.dev"] {
            assert!(is_bare_url(token), "{token}");
        }
        for token in ["file:///tmp/x", "httpfoo", "javascript:x"] {
            assert!(!is_bare_url(token), "{token}");
        }
    }

    #[test]
    fn bare_urls_start_after_glued_cjk_prose_and_stop_before_full_width_punctuation() {
        for (text, url) in [
            ("連結：http://x.dev/a", "http://x.dev/a"),
            ("見https://x.dev/a。", "https://x.dev/a"),
            ("（https://x.dev/a）", "https://x.dev/a"),
            ("https://x.dev/a，然後", "https://x.dev/a"),
            ("看https://x.dev/a.，", "https://x.dev/a"),
            ("看https://x.dev/a)。", "https://x.dev/a"),
        ] {
            let found = bare_urls(text);
            assert_eq!(found.len(), 1, "{text}");
            assert_eq!(&text[found[0].clone()], url, "{text}");
        }
        for text in ["xhttp://x.dev", "a1https://x.dev", "連結：httpfoo"] {
            assert!(bare_urls(text).is_empty(), "{text}");
        }
        // ASCII and full-width closing marks trim together, in any order.
        for (word, token) in [("#42)。", "#42"), ("#42。)", "#42"), ("#42）. ", "#42")] {
            assert_eq!(word_token(word), token, "{word}");
        }
    }

    #[test]
    fn a_cut_row_keeps_only_the_painted_part_as_the_hit_and_opens_the_whole_address() {
        let app = app();
        let mut terminal = Terminal::new(TestBackend::new(70, 4)).unwrap();
        paint_plain(
            &app,
            &mut terminal,
            "see https://example.com/very/long/path",
            "see https://example.c…",
        );
        let hits = hits(&app);
        assert_eq!(hits.len(), 1, "{hits:?}");
        assert_eq!(hits[0].area.width, "https://example.c".len() as u16);
        assert_eq!(
            hits[0].target,
            Target::Url("https://example.com/very/long/path".into())
        );
    }

    #[test]
    fn a_raw_link_in_a_plain_row_highlights_under_the_pointer_and_a_press_opens_its_popover() {
        let mut app = app();
        let look = app.look();
        // The popover needs room beside the link.
        let mut terminal = Terminal::new(TestBackend::new(70, 20)).unwrap();
        let source = "notes: https://example.com/x then text";
        paint_plain(&app, &mut terminal, source, source);
        let hit = hits(&app)[0].clone();
        let before = terminal.backend().buffer()[(hit.area.x - 2, hit.area.y)].clone();
        assert!(
            app.member_links
                .borrow_mut()
                .move_pointer((hit.area.x + 1, hit.area.y).into(), true)
        );
        paint_plain(&app, &mut terminal, source, source);
        for x in hit.area.x..hit.area.right() {
            let cell = &terminal.backend().buffer()[(x, hit.area.y)];
            assert_eq!(
                cell.bg,
                look.selection().bg.unwrap_or(ratatui::style::Color::Reset)
            );
            assert!(cell.modifier.contains(Modifier::UNDERLINED));
        }
        assert_eq!(
            terminal.backend().buffer()[(hit.area.x - 2, hit.area.y)],
            before,
            "the text around the link is not highlighted"
        );
        assert_eq!(
            app.member_link_mouse(down(hit.area.x, hit.area.y)),
            Some(Effect::None)
        );
        let menu = app.menu.as_ref().expect("the link popover");
        assert!(
            menu.entries
                .iter()
                .any(|entry| entry.label.contains("Open")),
            "{:?}",
            menu.entries
                .iter()
                .map(|entry| &entry.label)
                .collect::<Vec<_>>()
        );
    }

    #[test]
    fn a_raw_transcript_link_and_its_markdown_twin_share_one_link_path_at_every_width() {
        for width in [60, 160] {
            let mut app = app();
            app.view.as_mut().unwrap().replies = vec![serde_json::json!({
                "recipientId": crate::board::app::workspace::tests::MEMBER,
                "requestId": "raw-and-markdown",
                "response": "Raw https://example.com/raw/address/that/is/long/enough/to/wrap/at/sixty here.\n\n- in a list https://example.com/list\n\n> quoted https://example.com/quote\n\nMarkdown [twin](https://example.com/twin).",
            })];
            let mut terminal = Terminal::new(TestBackend::new(width, 40)).unwrap();
            terminal
                .draw(|frame| crate::board::view::render(frame, &app))
                .unwrap();
            let targets: Vec<_> = hits(&app).into_iter().map(|hit| hit.target).collect();
            for url in [
                "https://example.com/raw/address/that/is/long/enough/to/wrap/at/sixty",
                "https://example.com/list",
                "https://example.com/quote",
                "https://example.com/twin",
            ] {
                assert!(
                    targets.contains(&Target::Url(url.into())),
                    "{width}: {url} in {targets:?}"
                );
            }
        }
    }
}

#[test]
fn selected_member_open_hint_uses_the_authored_jump_key_and_hides_when_unavailable() {
    use crate::board::app::workspace::tests::{MEMBER, configured_member};
    let row = serde_json::json!({"id":MEMBER,"name":"worker","presence":"active","pane":{"id":"%3","location":{"host":"tmux"}}});
    let app = configured_member("", row.clone());
    let target = app.workspace.selected.clone().unwrap();
    assert_eq!(
        app.member_open_hint(&target).unwrap().to_string(),
        " J open"
    );
    let mut covered = configured_member("", row.clone());
    covered.menu = Some(Menu {
        link: None,
        prefill: String::new(),
        title: "Actions".into(),
        entries: Vec::new(),
        selected: 0,
        anchor: None,
        surface: std::cell::RefCell::new(None),
    });
    assert!(
        covered.member_open_hint(&target).is_none(),
        "a menu owns input, so the jump hint is hidden"
    );
    let app = configured_member("[bind]\nv='jump'\nJ='refresh'\n", row.clone());
    assert_eq!(
        app.member_open_hint(&target).unwrap().to_string(),
        " v open"
    );
    let app = configured_member("[bind]\nJ='refresh'\n", row.clone());
    assert!(app.member_open_hint(&target).is_none());
    let app = configured_member("[bind]\nv='jump lead'\nJ='refresh'\n", row.clone());
    assert!(
        app.member_open_hint(&target).is_none(),
        "a lead shortcut does not open the selected member"
    );
    let mut built_in = row.clone();
    built_in["pane"]["location"]["host"] = crate::board::new_member::model::BUILT_IN_HOST.into();
    let app = configured_member("", built_in);
    assert_eq!(
        app.member_open_hint(&target).unwrap().to_string(),
        " J open"
    );
    let mut offline = row;
    offline["presence"] = "offline".into();
    let app = configured_member("", offline);
    assert!(app.member_open_hint(&target).is_none());
}

#[test]
fn an_open_hint_remains_visible_next_to_a_clipped_long_name() {
    use crate::board::app::workspace::tests::{MEMBER, ROOM, assert_open_hint_cell};
    use ratatui::{Terminal, backend::TestBackend};
    use tmt_cli_style::{Base, Depth, Theme};
    for (name, base, depth) in [
        (
            "worker-with-a-very-long-member-name",
            Base::Terminal,
            Depth::Ansi16,
        ),
        ("界界界界界界界界界界界界界界界界", Base::Tmt, Depth::None),
    ] {
        let mut app = crate::board::app::workspace::tests::configured_member(
            "",
            serde_json::json!({"id":MEMBER,"name":name,"presence":"active","pane":{"id":"%3","location":{"host":"tmux"}}}),
        );
        let look = crate::look::Look {
            theme: Theme::new(base),
            depth,
        };
        let view = app.view.as_mut().unwrap();
        view.look = look;
        let workspace = &mut view.home.as_mut().unwrap().workspace;
        workspace.squad_looks.insert(ROOM.into(), look);
        workspace.roster.members.get_mut(MEMBER).unwrap().name = name.into();
        app.overview_rows.borrow_mut().clear();
        let mut terminal = Terminal::new(TestBackend::new(160, 36)).unwrap();
        terminal
            .draw(|frame| crate::board::view::render(frame, &app))
            .unwrap();
        let lines: Vec<String> = terminal
            .backend()
            .buffer()
            .content
            .chunks(160)
            .map(|row| row.iter().map(|cell| cell.symbol()).collect())
            .collect();
        let selected = lines.iter().find(|line| line.contains('└')).unwrap();
        let (name, _) = selected.split_once(" J open ").expect(selected);
        assert!(name.trim_end().ends_with('…'), "{selected}");
        let row = lines.iter().position(|line| line == selected).unwrap();
        let cells = &terminal.backend().buffer().content[row * 160..(row + 1) * 160];
        let key = cells.iter().position(|cell| cell.symbol() == "J").unwrap();
        for (offset, cell) in cells[key - 1..key + 6].iter().enumerate() {
            assert_open_hint_cell(cell, look, offset as u16);
        }
    }
}

pub(in crate::board) const FENCE_SCENES: &[&str] = &[
    "talk-fence-copy",
    "talk-fence-copy-focus",
    "talk-fence-copied",
];

const FENCE_RESPONSE: &str = "Try this:\n\n```sh\nmake test\n```\n\nThen review the output.";

fn draw_fence_case(app: &App, width: u16, height: u16) -> ratatui::buffer::Buffer {
    let mut terminal =
        ratatui::Terminal::new(ratatui::backend::TestBackend::new(width, height)).unwrap();
    terminal
        .draw(|frame| crate::board::view::render(frame, app))
        .unwrap();
    terminal.backend().buffer().clone()
}

fn fence_hit(app: &App, is_copy: bool) -> Hit {
    app.member_links
        .borrow()
        .hits
        .iter()
        .find(|hit| {
            if is_copy {
                matches!(hit.target, Target::FenceCopy { .. })
            } else {
                matches!(hit.target, Target::FenceRun { .. })
            }
        })
        .expect("visible fence control")
        .clone()
}

pub(in crate::board) fn capture_fence_case(
    scene: &str,
    look: crate::look::Look,
    width: u16,
    height: u16,
) -> App {
    let mut app = super::command_popover::capture_case(look, width, height, FENCE_RESPONSE, false);
    draw_fence_case(&app, width, height);
    if scene == "talk-fence-copy-focus" {
        let hit = fence_hit(&app, true);
        app.member_links.borrow_mut().focused = Some(hit);
    }
    if scene == "talk-fence-copied" {
        let Target::FenceCopy { key, .. } = fence_hit(&app, true).target else {
            unreachable!()
        };
        app.fence_copied(key, 1, std::time::Instant::now());
    }
    app
}

#[test]
fn fence_copy_requires_a_same_cell_click_and_never_joins_selected_text() {
    use MouseEventKind::{Down, Drag, Up};
    let mut app = capture_fence_case("talk-fence-copy", crate::look::Look::default(), 160, 36);
    let area = fence_hit(&app, true).area;
    let body = fence_hit(&app, true).surface;
    let now = std::time::Instant::now();
    let mouse = |app: &mut App, kind, column, row| {
        app.mouse(
            MouseEvent {
                kind,
                column,
                row,
                modifiers: KeyModifiers::NONE,
            },
            now,
        )
    };
    let mouse_button = MouseButton::Left;
    let press = (area.x, area.y);
    assert!(matches!(
        mouse(&mut app, Down(mouse_button), press.0, press.1),
        Effect::None
    ));
    assert!(matches!(
        mouse(&mut app, Up(mouse_button), press.0 + 1, press.1),
        Effect::None
    ));
    mouse(&mut app, Down(mouse_button), press.0, press.1);
    mouse(&mut app, Drag(mouse_button), press.0 - 1, press.1);
    assert!(matches!(
        mouse(&mut app, Up(mouse_button), press.0, press.1),
        Effect::None
    ));

    // Select out of the code row and over the button. The chrome contributes no text.
    let buffer = draw_fence_case(&app, 160, 36);
    let col = (body.x..body.right())
        .find(|&x| buffer[(x, area.y + 1)].symbol() == "m")
        .expect("source text position");
    mouse(&mut app, Down(mouse_button), col + 1, area.y + 1);
    mouse(&mut app, Drag(mouse_button), area.x, area.y);
    let selected = mouse(&mut app, Up(mouse_button), area.x, area.y);
    assert!(
        matches!(&selected, Effect::Act(Request::Copy { text, feedback: crate::board::app::CopyFeedback::Selection, .. }) if text == "m"),
        "{selected:?}"
    );
    let menu: String = draw_fence_case(&app, 160, 36)
        .content
        .iter()
        .map(|cell| cell.symbol())
        .collect();
    assert!(menu.contains("Quote") && menu.contains("Copy") && menu.contains("Add to checklist"));
    app.conversation_source_escape();
    mouse(&mut app, Down(mouse_button), press.0, press.1);
    assert!(
        matches!(mouse(&mut app, Up(mouse_button), press.0, press.1),
        Effect::Act(Request::Copy { text, feedback: crate::board::app::CopyFeedback::Fence(_), .. }) if text == "make test\n")
    );
}

#[test]
fn fence_buttons_use_reader_focus_copy_feedback_and_inline_run() {
    use crate::board::app::CopyFeedback;
    use std::time::{Duration, Instant};
    let mut app = capture_fence_case("talk-fence-copy", crate::look::Look::default(), 160, 36);
    let key = |code| KeyEvent::new(code, KeyModifiers::NONE);
    let run = fence_hit(&app, false);
    let copy = fence_hit(&app, true);
    assert!(!app.member_link_owns_enter());
    app.key(key(KeyCode::Right));
    assert_eq!(app.member_links.borrow().focused.as_ref(), Some(&run));
    app.key(key(KeyCode::Right));
    assert_eq!(app.member_links.borrow().focused.as_ref(), Some(&copy));
    assert!(app.member_link_owns_enter());
    let Effect::Act(Request::Copy {
        text,
        feedback: CopyFeedback::Fence(copied),
        ..
    }) = app.key(key(KeyCode::Enter))
    else {
        panic!("Enter copies the fence");
    };
    assert_eq!(text, "make test\n");
    let now = Instant::now();
    app.fence_copied(copied, 1, now);
    let text: String = draw_fence_case(&app, 160, 36)
        .content
        .iter()
        .map(|cell| cell.symbol())
        .collect();
    assert!(text.contains("✓ copied"));
    assert_eq!(app.notice.as_deref(), Some("Copied 1 line."));
    assert!(app.expire_fence_copy(now + Duration::from_secs(2)));
    let text: String = draw_fence_case(&app, 160, 36)
        .content
        .iter()
        .map(|cell| cell.symbol())
        .collect();
    assert!(!text.contains("✓ copied"));
    app.key(key(KeyCode::Left));
    let effect = app.key(key(KeyCode::Enter));
    assert!(matches!(
        effect,
        Effect::Standalone(super::super::standalone::Task::Target(..))
    ));
    assert!(!app.standalone.shown());
}

#[test]
fn inline_run_keys_step_and_clamp_on_painted_controls_at_supported_widths() {
    use crate::board::standalone::{TalkRunAction, scenes::capture_talk_run};
    for width in [160, 100, 80, 60] {
        let mut app = capture_talk_run("talk-run-result", crate::look::Look::default(), 100);
        let mut terminal =
            ratatui::Terminal::new(ratatui::backend::TestBackend::new(width, 36)).unwrap();
        let mut draw = |app: &mut App| {
            terminal
                .draw(|frame| {
                    crate::board::view::prepare(app, frame.area());
                    crate::board::view::render(frame, app);
                })
                .unwrap();
        };
        draw(&mut app);
        let hits: Vec<_> = app
            .member_links
            .borrow()
            .hits
            .iter()
            .filter(|hit| hit.reader && matches!(hit.target, Target::TalkRun { .. }))
            .cloned()
            .collect();
        assert!(hits.len() >= 3, "width {width}");
        let first = hits.first().unwrap();
        let last = hits.last().unwrap();
        let Target::TalkRun {
            run,
            action: TalkRunAction::Output,
        } = first.target
        else {
            panic!("full output is the first control");
        };
        app.focus_talk_run_control(run, TalkRunAction::Output);
        draw(&mut app);
        let key = |code| KeyEvent::new(code, KeyModifiers::NONE);
        assert_eq!(app.member_link_key(key(KeyCode::Up)), Some(Effect::None));
        assert_eq!(app.member_links.borrow().focused.as_ref(), Some(first));
        for expected in hits.iter().skip(1) {
            assert_eq!(app.member_link_key(key(KeyCode::Down)), Some(Effect::None));
            assert_eq!(app.member_links.borrow().focused.as_ref(), Some(expected));
        }
        assert_eq!(app.member_link_key(key(KeyCode::Down)), Some(Effect::None));
        assert_eq!(app.member_links.borrow().focused.as_ref(), Some(last));
    }
}
