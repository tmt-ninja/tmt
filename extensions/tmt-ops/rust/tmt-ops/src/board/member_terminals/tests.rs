use super::*;

const MEMBER: &str = "11111111-1111-4111-8111-111111111111";

fn terminal(n: u8, created_ms: u64, busy: bool) -> Listed {
    Listed {
        id: format!("term_{}", format!("{n:02x}").repeat(16)),
        socket: PathBuf::from(format!("/tmp/pty/term_{n}.sock")),
        busy,
        created_ms,
        shell: None,
        program: None,
        name: None,
    }
}

/// Terminals as production builds them: Core is asked on its own (#6301).
fn automatic() -> Terminals {
    Terminals {
        automatic: true,
        ..Terminals::default()
    }
}

fn listed(terminals: Vec<Listed>) -> Completed {
    Completed::Listed(vec![(MEMBER.into(), List::Terminals(terminals))])
}

#[test]
fn rows_are_numbered_in_order_seen_and_an_ended_one_stays_greyed_for_the_session() {
    let mut terminals = automatic();
    terminals.finished(
        listed(vec![terminal(2, 20, true), terminal(1, 10, false)]),
        0,
    );
    let rows = terminals.rows(MEMBER);
    assert_eq!(
        rows.iter().map(Row::title).collect::<Vec<_>>(),
        ["Terminal 1", "Terminal 2"]
    );
    assert!(!rows[0].busy && rows[1].busy);

    // Terminal 1's shell ended: Core no longer lists it, the row stays as ended.
    terminals.finished(
        listed(vec![terminal(2, 20, false), terminal(3, 30, false)]),
        1,
    );
    let rows = terminals.rows(MEMBER);
    assert_eq!(
        rows.iter()
            .map(|row| (row.title(), row.ended))
            .collect::<Vec<_>>(),
        [
            ("Terminal 1".into(), true),
            ("Terminal 2".into(), false),
            ("Terminal 3".into(), false)
        ]
    );

    // `x` on the ended row drops it without asking Core; a live row is never dropped this way.
    let ended = rows[0].id.clone();
    let live = rows[1].id.clone();
    assert!(!terminals.forget(MEMBER, &live));
    assert!(terminals.forget(MEMBER, &ended));
    assert_eq!(terminals.rows(MEMBER).len(), 2);
    assert_eq!(
        terminals.offer(&[], None, 2),
        None,
        "forgetting asks nothing"
    );

    // A number is not reused while a row shows.
    terminals.finished(
        listed(vec![
            terminal(2, 20, false),
            terminal(3, 30, false),
            terminal(4, 40, false),
        ]),
        3,
    );
    assert_eq!(terminals.rows(MEMBER)[2].title(), "Terminal 4");
}

/// A row's state word comes from Core's list: busy runs a program, otherwise the shell is idle
/// (#7189).
#[test]
fn a_terminal_reads_idle_running_or_ended_from_the_list() {
    let mut terminals = automatic();
    let states = |terminals: &Terminals| {
        terminals
            .rows(MEMBER)
            .iter()
            .map(Row::state)
            .collect::<Vec<_>>()
    };
    terminals.finished(
        listed(vec![terminal(1, 10, false), terminal(2, 20, true)]),
        0,
    );
    assert_eq!(states(&terminals), ["idle", "running"]);
    terminals.finished(listed(vec![terminal(2, 20, false)]), 1);
    assert_eq!(states(&terminals), ["ended", "idle"]);
}

#[test]
fn a_closed_or_unavailable_member_shows_no_terminals_and_is_not_asked_again_soon() {
    let mut terminals = automatic();
    terminals.finished(listed(vec![terminal(1, 10, false)]), 0);
    terminals.finished(
        Completed::Listed(vec![(MEMBER.into(), List::Unavailable)]),
        5_000,
    );
    assert!(terminals.rows(MEMBER).is_empty());
    terminals.swept = true;
    assert_eq!(terminals.offer(&[], Some(MEMBER), 10_000), None);
    assert_eq!(
        terminals.offer(&[], Some(MEMBER), 5_000 + UNAVAILABLE_FOR_MS),
        Some(Task::List(vec![MEMBER.into()]))
    );
}

/// A list of every member that fails says nothing about a named terminal: it stays unknown and
/// the next list asks again (#7189).
#[test]
fn a_failed_list_leaves_a_named_terminal_unknown_and_asks_again() {
    let mut terminals = automatic();
    let members = [MEMBER.to_owned()];
    let named = terminal(1, 10, false).id;
    terminals.ask(&named);
    let sweep = Some(Task::List(members.to_vec()));
    assert_eq!(terminals.offer(&members, None, 0), sweep);
    terminals.finished(
        Completed::Listed(vec![(MEMBER.into(), List::Failed("Core is busy.".into()))]),
        0,
    );
    assert_eq!(terminals.ended().count(), 0, "unknown, not ended");
    assert_eq!(terminals.asked.get(&named), Some(&Asked::Failed));
    // Painting the message again asks nothing new while it waits.
    terminals.ask(&named);
    assert_eq!(terminals.offer(&members, None, SELECTED_FOR_MS - 1), None);
    assert_eq!(terminals.offer(&members, None, SELECTED_FOR_MS), sweep);
    assert_eq!(
        terminals.offer(&members, None, 5 * SELECTED_FOR_MS),
        None,
        "never a second list while one is out"
    );
    terminals.finished(listed(Vec::new()), SELECTED_FOR_MS);
    assert_eq!(terminals.ended().collect::<Vec<_>>(), [named.as_str()]);
    assert!(terminals.asked.is_empty());
    assert_eq!(terminals.offer(&members, None, 10 * SELECTED_FOR_MS), None);
}

#[test]
fn the_lane_gets_one_task_at_a_time_asked_for_work_first_then_one_sweep_then_the_selected() {
    let mut terminals = automatic();
    let members = [MEMBER.to_owned(), "other".to_owned()];
    terminals.open(MEMBER);
    assert_eq!(
        terminals.offer(&members, Some(MEMBER), 0),
        Some(Task::Open(MEMBER.into()))
    );
    assert_eq!(terminals.offer(&members, Some(MEMBER), 0), None, "one out");
    let applied = terminals.finished(
        Completed::Opened {
            identity: MEMBER.into(),
            outcome: Ok(terminal(1, 10, false)),
        },
        0,
    );
    assert_eq!(
        applied.select,
        Some((MEMBER.into(), terminal(1, 10, false).id))
    );
    assert_eq!(
        terminals.offer(&members, Some(MEMBER), 0),
        Some(Task::List(members.to_vec())),
        "every member once after start"
    );
    terminals.finished(listed(vec![terminal(1, 10, false)]), 0);
    assert_eq!(terminals.offer(&members, Some(MEMBER), 1_000), None);
    assert_eq!(
        terminals.offer(&members, Some(MEMBER), SELECTED_FOR_MS),
        Some(Task::List(vec![MEMBER.into()]))
    );
}

#[test]
fn a_failed_open_says_why_and_a_close_removes_the_row_or_keeps_it_with_the_reason() {
    let mut terminals = automatic();
    let applied = terminals.finished(
        Completed::Opened {
            identity: MEMBER.into(),
            outcome: Err("This member already has 8 terminals.".into()),
        },
        0,
    );
    assert_eq!(
        applied,
        Applied {
            select: None,
            notice: Some("This member already has 8 terminals.".into())
        }
    );
    terminals.finished(
        listed(vec![terminal(1, 10, true), terminal(2, 20, false)]),
        0,
    );
    let [one, two] = [0, 1].map(|index| terminals.rows(MEMBER)[index].id.clone());
    let kept = terminals.finished(
        Completed::Closed {
            identity: MEMBER.into(),
            terminal: one.clone(),
            outcome: Err("Not confirmed.".into()),
        },
        1,
    );
    assert_eq!(kept.notice.as_deref(), Some("Not confirmed."));
    assert!(terminals.row(MEMBER, &one).is_some());
    terminals.finished(
        Completed::Closed {
            identity: MEMBER.into(),
            terminal: two.clone(),
            outcome: Ok(()),
        },
        2,
    );
    assert!(terminals.row(MEMBER, &two).is_none());
}

#[test]
fn only_core_shaped_terminals_are_read() {
    let good = serde_json::json!({"terminalId": format!("term_{}", "ab".repeat(16)),
        "socket": "/tmp/pty/x.sock", "busy": true, "createdMs": 5});
    assert!(super::listed(&good).is_some_and(|terminal| terminal.busy));
    for bad in [
        serde_json::json!({"terminalId": "term_../x", "socket": "/tmp/x.sock"}),
        serde_json::json!({"terminalId": format!("term_{}", "AB".repeat(16)), "socket": "/tmp/x.sock"}),
        serde_json::json!({"terminalId": format!("term_{}", "ab".repeat(16)), "socket": "relative.sock"}),
    ] {
        assert_eq!(super::listed(&bad), None, "{bad}");
    }
}

/// Core cleans the names; the board still keeps control characters off the screen and
/// takes a program only while busy (#6112).
#[test]
fn shell_and_program_names_are_display_text_and_a_program_needs_busy() {
    let id = format!("term_{}", "ab".repeat(16));
    let read = |busy: bool, shell: &str, program: &str| {
        let value = serde_json::json!({"terminalId": id, "socket": "/tmp/pty/x.sock",
            "busy": busy, "createdMs": 5, "shell": shell, "program": program});
        let terminal = super::listed(&value).unwrap();
        (terminal.shell, terminal.program)
    };
    assert_eq!(
        read(true, "zsh", "cargo"),
        (Some("zsh".into()), Some("cargo".into()))
    );
    assert_eq!(
        read(true, "\u{1b}]0;x\u{7}zsh", "編譯\u{1b}[2J"),
        (Some("]0;xzsh".into()), Some("編譯[2J".into()))
    );
    assert_eq!(read(false, " ", "sleep"), (None, None));
    let bare = serde_json::json!({"terminalId": id, "socket": "/tmp/pty/x.sock"});
    let terminal = super::listed(&bare).unwrap();
    assert_eq!((terminal.shell, terminal.program), (None, None));
}

mod board {
    use super::super::{Completed, List, Task};
    use super::terminal;
    use crate::board::{
        app::{
            App,
            workspace::tests::{MEMBER, board},
        },
        terminal_tab::tab::tests::{built_in, tab},
        workspace::OpsTarget,
    };
    use ratatui::crossterm::event::{KeyCode, KeyEvent, KeyModifiers};

    fn press(app: &mut App, code: KeyCode) {
        app.key(KeyEvent::new(code, KeyModifiers::NONE));
    }

    /// The fixture's member on the built-in host with an idle and a busy terminal listed.
    fn listed_board() -> (App, OpsTarget) {
        let mut app = built_in(board());
        app.terminal = tab().0;
        let member = app.workspace.selected.clone().unwrap();
        app.terminals.finished(
            Completed::Listed(vec![(
                MEMBER.into(),
                List::Terminals(vec![terminal(1, 10, false), terminal(2, 20, true)]),
            )]),
            0,
        );
        (app, member)
    }

    fn select(app: &mut App, member: &OpsTarget, n: u8) {
        app.workspace.selected = super::super::target(member, &terminal(n, 0, false).id);
    }

    #[test]
    fn terminal_rename_follows_the_close_rule() {
        let renamed = || {
            let (mut app, member) = listed_board();
            select(&mut app, &member, 1);
            press(&mut app, KeyCode::Char('e'));
            app
        };
        crate::board::home::tests::dialog_dismiss::assert_close_rule(
            &mut renamed(),
            &mut renamed(),
            crate::board::app::Overlay::TerminalRename,
        );
    }

    #[test]
    fn rename_uses_the_terminal_id_and_clearing_restores_its_default_title() {
        let (mut app, member) = listed_board();
        select(&mut app, &member, 2);
        let id = terminal(2, 0, true).id;
        press(&mut app, KeyCode::Char('e'));
        app.paste("Build shell");
        press(&mut app, KeyCode::Enter);
        assert_eq!(
            app.terminals.offer(&[], None, 0),
            Some(Task::Rename {
                identity: MEMBER.into(),
                terminal: id.clone(),
                name: Some("Build shell".into()),
            })
        );
        app.terminals_done(Completed::Renamed {
            identity: MEMBER.into(),
            terminal: id.clone(),
            outcome: Ok(Some("Build shell".into())),
        });
        assert_eq!(app.selected_terminal().unwrap().1.title(), "Build shell");
        press(&mut app, KeyCode::Char('e'));
        for _ in "Build shell".chars() {
            press(&mut app, KeyCode::Backspace);
        }
        press(&mut app, KeyCode::Enter);
        assert_eq!(
            app.terminals.offer(&[], None, 1),
            Some(Task::Rename {
                identity: MEMBER.into(),
                terminal: id.clone(),
                name: None
            })
        );
        app.terminals_done(Completed::Renamed {
            identity: MEMBER.into(),
            terminal: id,
            outcome: Ok(None),
        });
        assert_eq!(app.selected_terminal().unwrap().1.title(), "Terminal 2");
    }

    #[test]
    fn tab_rename_uses_the_drawn_header_at_each_layout_width() {
        use crate::board::app::Overlay;
        use ratatui::{Terminal, backend::TestBackend};

        for width in [160, 100, 80, 60] {
            let (mut app, member) = listed_board();
            select(&mut app, &member, 1);
            press(&mut app, KeyCode::Char('z'));
            let mut display = Terminal::new(TestBackend::new(width, 36)).unwrap();
            let mut paint = |app: &mut App| {
                display
                    .draw(|frame| {
                        crate::board::view::prepare(app, frame.area());
                        crate::board::view::render(frame, app);
                    })
                    .unwrap();
                display
                    .backend()
                    .buffer()
                    .content
                    .iter()
                    .map(|cell| cell.symbol())
                    .collect::<String>()
            };
            assert!(paint(&mut app).contains("e Rename"));
            press(&mut app, KeyCode::Char('e'));
            assert_eq!(app.overlay(), Some(Overlay::TerminalRename));
            assert!(app.terminal_rename.as_ref().unwrap().editing());
            press(&mut app, KeyCode::Up);
            press(&mut app, KeyCode::Tab);
            assert!(app.terminal_rename.as_ref().unwrap().editing());
            press(&mut app, KeyCode::Down);
            press(&mut app, KeyCode::Down);
            assert!(!app.terminal_rename.as_ref().unwrap().editing());
            assert!(paint(&mut app).contains("Rename terminal"));
            press(&mut app, KeyCode::Up);
            assert!(app.terminal_rename.as_ref().unwrap().editing());
            press(&mut app, KeyCode::Esc);
            assert!(app.framed());
            assert_eq!(app.overlay(), None);
            app.key(KeyEvent::new(KeyCode::Char('g'), KeyModifiers::CONTROL));
            assert!(!app.framed());
            assert_eq!(app.selected_terminal().unwrap().1.title(), "Terminal 1");
        }
    }

    #[test]
    fn terminal_row_refuses_the_member_label_action() {
        let (mut app, member) = listed_board();
        select(&mut app, &member, 1);
        press(&mut app, KeyCode::Char('l'));
        assert_eq!(app.notice.as_deref(), Some("Select an agent to label."));
        assert!(app.menu.is_none());
    }

    #[test]
    fn terminal_rows_sit_under_their_member_and_fold_with_it() {
        let (mut app, member) = listed_board();
        let rows = app.workspace_rows();
        let at = rows.iter().position(|row| row.target == member).unwrap();
        assert_eq!(
            rows[at + 1..at + 3]
                .iter()
                .map(|row| (row.title.as_str(), row.depth))
                .collect::<Vec<_>>(),
            [
                ("Terminal 1", rows[at].depth + 1),
                ("Terminal 2", rows[at].depth + 1)
            ]
        );
        app.terminals.finished(
            Completed::Listed(vec![(
                MEMBER.into(),
                List::Terminals(vec![terminal(2, 20, true)]),
            )]),
            0,
        );
        select(&mut app, &member, 2);
        let look = crate::look::Look {
            theme: tmt_cli_style::Theme::new(tmt_cli_style::Base::Tmt),
            depth: tmt_cli_style::Depth::TrueColor,
        };
        let view = app.view.as_mut().unwrap();
        view.look = look;
        view.home.as_mut().unwrap().workspace.squad_looks.clear();
        let mut screen =
            ratatui::Terminal::new(ratatui::backend::TestBackend::new(160, 36)).unwrap();
        screen
            .draw(|frame| crate::board::view::render(frame, &app))
            .unwrap();
        let buffer = screen.backend().buffer();
        let markers: Vec<_> = buffer
            .content
            .iter()
            .filter(|cell| cell.symbol() == "›")
            .collect();
        assert_eq!(markers.len(), 2);
        assert!(
            markers
                .iter()
                .all(|cell| Some(cell.fg) == look.role(tmt_cli_style::Role::Muted).fg)
        );
        assert_eq!(Some(markers[1].bg), look.selection().bg);
        for (name, state) in [("›_ Terminal 1", "ended"), ("›_ Terminal 2", "running")] {
            let row = buffer
                .content
                .chunks(160)
                .map(|cells| cells.iter().map(|cell| cell.symbol()).collect::<String>())
                .find(|line| line.contains(name))
                .unwrap_or_else(|| panic!("missing {name}"));
            assert!(
                row.split('│').next().unwrap().trim_end().ends_with(state),
                "{row}"
            );
            assert!(
                !row.contains(&format!("● {state}")) && !row.contains(&format!("○ {state}")),
                "{row}"
            );
        }
        app.workspace.selected = Some(member.clone());
        press(&mut app, KeyCode::Left);
        assert!(app.workspace.member_folded(&member));
        assert!(
            !app.workspace_rows()
                .iter()
                .any(|row| matches!(row.target, OpsTarget::Terminal { .. }))
        );
        press(&mut app, KeyCode::Right);
        assert!(!app.workspace.member_folded(&member));
        press(&mut app, KeyCode::Left);
        app.terminals_done(Completed::Opened {
            identity: MEMBER.into(),
            outcome: Ok(terminal(3, 30, false)),
        });
        assert!(!app.workspace.member_folded(&member));
        assert_eq!(app.selected_terminal().unwrap().1.title(), "Terminal 3");
    }

    #[test]
    fn t_opens_a_terminal_under_a_member_on_any_host_and_asks_core_on_the_lane() {
        let (mut app, member) = listed_board();
        app.terminals.swept = true;
        app.terminals.automatic = true;
        press(&mut app, KeyCode::Char('t'));
        assert_eq!(
            app.terminals.offer(&[], None, 0),
            Some(Task::Open(MEMBER.into()))
        );
        app.terminals.out = false;

        // A tmux member has terminals too (#6301).
        let mut tmux = board();
        tmux.terminals.swept = true;
        tmux.terminals.automatic = true;
        press(&mut tmux, KeyCode::Char('t'));
        assert_eq!(
            tmux.terminals.offer(&[], None, 0),
            Some(Task::Open(MEMBER.into()))
        );
        assert!(app.workspace_selected_member().is_some());
        select(&mut app, &member, 1);
        assert!(
            app.workspace_selected_member().is_none(),
            "a terminal row is never a recipient"
        );
        assert_eq!(
            app.workspace_row_scope(),
            crate::config::OpsKeyScope::Terminal
        );
    }

    #[test]
    fn x_closes_an_idle_terminal_and_asks_first_for_a_busy_one() {
        let (mut app, member) = listed_board();
        app.terminals.swept = true;
        app.terminals.automatic = true;
        select(&mut app, &member, 1);
        press(&mut app, KeyCode::Char('x'));
        assert_eq!(
            app.terminals.offer(&[], None, 0),
            Some(Task::Close {
                identity: MEMBER.into(),
                terminal: terminal(1, 0, false).id,
                force: false
            })
        );
        app.terminals.out = false;

        select(&mut app, &member, 2);
        press(&mut app, KeyCode::Char('x'));
        assert!(app.modal_open(), "a busy terminal asks first");
        // Core did not name the program: the body says only that one runs.
        assert_eq!(
            app.confirm.as_ref().unwrap().lines(),
            ["A program is still running. Closing ends it."]
        );
        assert_eq!(app.terminals.offer(&[], None, 0), None);
        // Cancel is first and the default: Enter changes nothing.
        press(&mut app, KeyCode::Enter);
        assert!(!app.modal_open());
        assert_eq!(app.terminals.offer(&[], None, 0), None);
        assert_eq!(
            app.choose(crate::board::app::Choice::CloseTerminal {
                identity: MEMBER.into(),
                terminal: terminal(2, 0, false).id,
            }),
            crate::board::app::Effect::None
        );
        assert!(matches!(
            app.terminals.offer(&[], None, 0),
            Some(Task::Close { force: true, .. })
        ));
    }

    #[test]
    fn the_close_confirm_names_the_program_core_reports() {
        let (mut app, member) = listed_board();
        let mut named = terminal(2, 20, true);
        named.shell = Some("zsh".into());
        named.program = Some("cargo".into());
        app.terminals.finished(
            Completed::Listed(vec![(
                MEMBER.into(),
                List::Terminals(vec![terminal(1, 10, false), named]),
            )]),
            0,
        );
        select(&mut app, &member, 2);
        press(&mut app, KeyCode::Char('x'));
        assert_eq!(
            app.confirm.as_ref().unwrap().lines(),
            ["A program is still running (cargo). Closing ends it."]
        );
    }

    /// A long program name ends in an ellipsis at 24 cells, and on a narrow board the
    /// confirm stays inside the board, wrapping its body rather than cutting it.
    #[test]
    fn a_long_program_name_is_ellipsized_and_the_confirm_fits_a_narrow_board() {
        let long = "cargo-nextest-run-with-a-very-long-name";
        let label = super::super::keys::program_label(long);
        assert_eq!(unicode_width::UnicodeWidthStr::width(label.as_str()), 24);
        assert!(label.ends_with('…') && long.starts_with(label.trim_end_matches('…')));
        assert_eq!(super::super::keys::program_label("編譯器"), "編譯器");

        let (mut app, member) = listed_board();
        let mut named = terminal(2, 20, true);
        named.program = Some(long.into());
        app.terminals.finished(
            Completed::Listed(vec![(
                MEMBER.into(),
                List::Terminals(vec![terminal(1, 10, false), named]),
            )]),
            0,
        );
        select(&mut app, &member, 2);
        press(&mut app, KeyCode::Char('x'));
        assert_eq!(
            app.confirm.as_ref().unwrap().lines(),
            [format!(
                "A program is still running ({label}). Closing ends it."
            )]
        );
        let mut terminal =
            ratatui::Terminal::new(ratatui::backend::TestBackend::new(44, 24)).unwrap();
        terminal
            .draw(|frame| crate::board::view::render(frame, &app))
            .unwrap();
        let screen: Vec<String> = (0..24)
            .map(|y| {
                (0..44)
                    .map(|x| terminal.backend().buffer()[(x, y)].symbol().to_owned())
                    .collect()
            })
            .collect();
        let top = screen
            .iter()
            .find(|row| row.contains("Close Terminal 2?"))
            .unwrap_or_else(|| panic!("no confirm in {screen:#?}"));
        assert!(
            top.contains('┌') && top.contains('┐'),
            "the box is whole: {top}"
        );
        let body = screen.join("\n");
        assert!(body.contains("(cargo-nextest"), "{body}");
    }

    #[test]
    fn x_on_an_ended_terminal_removes_the_row_without_asking_core() {
        let (mut app, member) = listed_board();
        app.terminals.swept = true;
        app.terminals.automatic = true;
        app.terminals.finished(
            Completed::Listed(vec![(
                MEMBER.into(),
                List::Terminals(vec![terminal(2, 20, false)]),
            )]),
            0,
        );
        select(&mut app, &member, 1);
        assert!(app.selected_terminal().unwrap().1.ended);
        press(&mut app, KeyCode::Char('x'));
        assert_eq!(app.terminals.rows(MEMBER).len(), 1);
        assert_eq!(app.workspace.selected.as_ref(), Some(&member));
        assert_eq!(app.terminals.offer(&[], None, 0), None);
    }

    #[test]
    fn enter_types_into_the_panel_until_the_back_key_and_z_shows_it_full_screen() {
        use crate::board::terminal_tab::stream::StreamEvent;
        use std::sync::Arc;
        use tmt_tui::components::terminal::Screen;

        let (mut app, member) = listed_board();
        select(&mut app, &member, 1);
        let selected = app.workspace.selected.clone();
        for _ in 0..2 {
            press(&mut app, KeyCode::Enter);
            assert_eq!(app.focus, 0);
            assert_eq!(app.terminals.typing(), None);
            assert_eq!(app.workspace.selected, selected);
            assert_eq!(
                app.notice.as_deref(),
                Some("You can type when the terminal is ready.")
            );
            app.terminal_sync();
        }

        use ratatui::crossterm::event::{MouseButton, MouseEvent, MouseEventKind};
        let id = terminal(1, 0, false).id;
        app.terminals
            .drew_panel(&id, ratatui::layout::Rect::new(5, 5, 20, 5));
        app.set_notice(None, false);
        assert!(
            app.terminal_panel_focus(MouseEvent {
                kind: MouseEventKind::Down(MouseButton::Left),
                column: 6,
                row: 6,
                modifiers: KeyModifiers::NONE,
            })
            .is_some()
        );
        assert_eq!(app.focus, 0);
        assert_eq!(app.terminals.typing(), None);
        assert_eq!(
            app.notice.as_deref(),
            Some("You can type when the terminal is ready.")
        );

        let screen = Screen::new(40, 6, 0);
        assert!(app.apply_terminal(1, StreamEvent::Screen(Arc::new(screen.frame()))));
        assert_eq!(app.focus, 0, "a screen must not enter typing");
        assert_eq!(app.terminals.typing(), None);
        press(&mut app, KeyCode::Enter);
        assert_eq!(
            app.terminals.typing(),
            Some(terminal(1, 0, false).id.as_str())
        );
        // While typing, a board key is the terminal's.
        press(&mut app, KeyCode::Char('x'));
        assert!(!app.modal_open());
        app.key(KeyEvent::new(KeyCode::Char('g'), KeyModifiers::CONTROL));
        assert_eq!(app.terminals.typing(), None);
        press(&mut app, KeyCode::Char('z'));
        assert!(app.framed());
        assert_eq!(app.terminal_member_name(), "Terminal 1");
        assert_eq!(
            app.terminal_locate(),
            None,
            "Core is never asked to locate a terminal"
        );
        app.key(KeyEvent::new(KeyCode::Char('g'), KeyModifiers::CONTROL));
        assert!(!app.framed());
    }

    #[test]
    fn pending_member_input_has_visible_feedback() {
        use crate::board::terminal_tab::stream::StreamEvent;
        use ratatui::{Terminal, backend::TestBackend};
        use std::sync::Arc;
        use tmt_tui::components::terminal::Screen;

        for (framed, paste, reconnect, width) in [
            (true, false, false, 160),
            (true, true, true, 18),
            (false, false, true, 160),
            (false, true, true, 160),
        ] {
            let (mut app, member) = listed_board();
            select(&mut app, &member, 1);
            assert!(app.terminal_sync());
            if reconnect {
                let screen = Screen::new(40, 6, 0);
                assert!(app.apply_terminal(1, StreamEvent::Screen(Arc::new(screen.frame()))));
            }
            if framed {
                press(&mut app, KeyCode::Char('z'));
                assert!(app.framed());
            } else {
                press(&mut app, KeyCode::Enter);
                assert!(app.terminals.typing().is_some());
            }
            if reconnect {
                assert!(app.apply_terminal(1, StreamEvent::Connecting { attempt: 2 }));
            }
            if paste {
                app.paste("pending paste");
            } else {
                press(&mut app, KeyCode::Char('q'));
            }

            let mut terminal = Terminal::new(TestBackend::new(width, 36)).unwrap();
            terminal
                .draw(|frame| crate::board::view::render(frame, &app))
                .unwrap();
            let visible: String = terminal
                .backend()
                .buffer()
                .content
                .iter()
                .map(|cell| cell.symbol())
                .collect();
            assert!(
                visible.contains("Input not sent"),
                "framed={framed}, paste={paste}, reconnect={reconnect}, width={width}: {visible}"
            );
        }
    }

    #[test]
    fn a_switching_terminal_panel_waits_for_the_new_targets_first_screen() {
        use crate::board::terminal_tab::stream::StreamEvent;
        use ratatui::{Terminal, backend::TestBackend};
        use std::sync::Arc;
        use tmt_tui::components::terminal::Screen;

        let (mut app, member) = listed_board();
        let screen = |text: &[u8]| {
            let mut program = Screen::new(40, 6, 0);
            program.feed(text);
            StreamEvent::Screen(Arc::new(program.frame()))
        };
        let draw = |app: &App| {
            let mut terminal = Terminal::new(TestBackend::new(160, 36)).unwrap();
            terminal
                .draw(|frame| crate::board::view::render(frame, app))
                .unwrap();
            terminal
                .backend()
                .buffer()
                .content
                .chunks(160)
                .map(|row| row.iter().map(|cell| cell.symbol()).collect::<String>())
                .collect::<Vec<_>>()
                .join("\n")
        };

        select(&mut app, &member, 1);
        assert!(app.terminal_sync());
        assert!(app.apply_terminal(1, screen(b"Terminal one output")));
        assert!(draw(&app).contains("Terminal one output"));

        select(&mut app, &member, 2);
        assert!(app.terminal_sync());
        assert!(!app.apply_terminal(1, screen(b"Late Terminal one output")));
        let pending = draw(&app);
        assert!(pending.contains("Connecting to Terminal 2"), "{pending}");
        assert!(!pending.contains("Terminal one output"), "{pending}");
        assert!(!pending.contains("Terminal 2 live"), "{pending}");
        assert!(!pending.contains("· running ·"), "{pending}");

        assert!(app.apply_terminal(2, screen(b"Terminal two output")));
        let live = draw(&app);
        assert!(live.contains("Terminal two output"), "{live}");
        assert!(live.contains("Terminal 2 live"), "{live}");

        assert!(app.apply_terminal(2, StreamEvent::Connecting { attempt: 2 }));
        let retry = draw(&app);
        assert!(retry.contains("Reconnecting"), "{retry}");
        assert!(retry.contains("Terminal two output"), "{retry}");
        assert!(!retry.contains("Terminal 2 live"), "{retry}");
    }

    #[test]
    fn clicking_the_terminal_panel_focuses_it_without_changing_the_view() {
        use ratatui::crossterm::event::{MouseButton, MouseEvent, MouseEventKind};
        let mut app =
            super::super::scenes::capture_case("terminals-panel", crate::look::Look::default());
        let mut terminal =
            ratatui::Terminal::new(ratatui::backend::TestBackend::new(160, 36)).unwrap();
        terminal
            .draw(|frame| {
                crate::board::view::prepare(&mut app, frame.area());
                crate::board::view::render(frame, &app);
            })
            .unwrap();
        let buffer = terminal.backend().buffer();
        let (x, y) = (0..buffer.area.height)
            .find_map(|y| {
                (0..buffer.area.width)
                    .find(|x| {
                        let row: String = (*x..buffer.area.width)
                            .map(|x| buffer[(x, y)].symbol())
                            .collect();
                        row.starts_with("On branch fix/spinner")
                    })
                    .map(|x| (x, y))
            })
            .expect("terminal output is visible");
        let selected = app.selected_terminal().unwrap().1.id.clone();
        let offset = app.scrolls.offset(crate::config::Pane::Replies);
        assert!(app.terminals.typing().is_none());
        app.mouse(
            MouseEvent {
                kind: MouseEventKind::Down(MouseButton::Left),
                column: x,
                row: y,
                modifiers: KeyModifiers::NONE,
            },
            std::time::Instant::now(),
        );
        assert_eq!(
            app.terminals.typing(),
            Some(selected.as_str()),
            "click focuses the selected terminal"
        );
        assert_eq!(app.scrolls.offset(crate::config::Pane::Replies), offset);
    }

    #[test]
    fn dragging_terminal_text_copies_the_visible_selection_on_release() {
        use ratatui::crossterm::event::{MouseButton, MouseEvent, MouseEventKind};
        let mut app =
            super::super::scenes::capture_case("terminals-panel", crate::look::Look::default());
        let mut terminal =
            ratatui::Terminal::new(ratatui::backend::TestBackend::new(160, 36)).unwrap();
        terminal
            .draw(|frame| {
                crate::board::view::prepare(&mut app, frame.area());
                crate::board::view::render(frame, &app);
            })
            .unwrap();
        let buffer = terminal.backend().buffer();
        let (x, y) = (0..buffer.area.height)
            .find_map(|y| {
                (0..buffer.area.width)
                    .find(|x| {
                        let row: String = (*x..buffer.area.width)
                            .map(|x| buffer[(x, y)].symbol())
                            .collect();
                        row.starts_with("On branch fix/spinner")
                    })
                    .map(|x| (x, y))
            })
            .expect("terminal output is visible");
        let mouse = |app: &mut App, kind, column| {
            app.mouse(
                MouseEvent {
                    kind,
                    column,
                    row: y,
                    modifiers: KeyModifiers::NONE,
                },
                std::time::Instant::now(),
            )
        };
        mouse(&mut app, MouseEventKind::Down(MouseButton::Left), x);
        mouse(&mut app, MouseEventKind::Drag(MouseButton::Left), x + 9);
        let result = mouse(&mut app, MouseEventKind::Up(MouseButton::Left), x + 9);
        assert!(
            matches!(result, crate::board::app::Effect::Act(crate::board::app::Request::Copy { text, .. }) if text == "On branch")
        );
        let now = std::time::Instant::now();
        let click = |app: &mut App, kind, millis| {
            app.mouse(
                MouseEvent {
                    kind,
                    column: x + 1,
                    row: y,
                    modifiers: KeyModifiers::NONE,
                },
                now + std::time::Duration::from_millis(millis),
            )
        };
        click(&mut app, MouseEventKind::Down(MouseButton::Left), 0);
        click(&mut app, MouseEventKind::Up(MouseButton::Left), 1);
        click(&mut app, MouseEventKind::Down(MouseButton::Left), 100);
        let word = click(&mut app, MouseEventKind::Up(MouseButton::Left), 101);
        assert!(
            matches!(word, crate::board::app::Effect::Act(crate::board::app::Request::Copy { text, .. }) if text == "On")
        );
        click(&mut app, MouseEventKind::Down(MouseButton::Left), 200);
        let line = click(&mut app, MouseEventKind::Up(MouseButton::Left), 201);
        assert!(
            matches!(line, crate::board::app::Effect::Act(crate::board::app::Request::Copy { text, .. }) if text == "On branch fix/spinner")
        );
    }

    #[test]
    fn focused_terminal_uses_the_pane_rule_and_terminal_footer_in_every_look() {
        use tmt_cli_style::{Base, Depth, Theme};
        for (base, depth) in [
            (Base::Tmt, Depth::TrueColor),
            (Base::TmtLight, Depth::TrueColor),
            (Base::Terminal, Depth::Ansi16),
            (Base::Mono, Depth::None),
        ] {
            for scene in [
                "terminals-panel",
                "terminals-panel-focused",
                "terminals-panel-selected",
            ] {
                let mut app = super::super::scenes::capture_at(
                    scene,
                    crate::look::Look {
                        theme: Theme::new(base),
                        depth,
                    },
                    100,
                    36,
                );
                let mut terminal =
                    ratatui::Terminal::new(ratatui::backend::TestBackend::new(100, 36)).unwrap();
                terminal
                    .draw(|frame| {
                        crate::board::view::prepare(&mut app, frame.area());
                        crate::board::view::render(frame, &app);
                    })
                    .unwrap();
                let buffer = terminal.backend().buffer();
                let rows: Vec<String> = (0..36)
                    .map(|y| (0..100).map(|x| buffer[(x, y)].symbol()).collect())
                    .collect();
                let title = rows
                    .iter()
                    .find(|row| row.contains("worker · Terminal 1"))
                    .expect("panel title");
                let footer = &rows[35];
                if scene == "terminals-panel" {
                    assert!(title.starts_with("── "), "{base:?}: {title}");
                    assert!(rows.iter().any(|row| row.contains("click to type")));
                } else {
                    assert!(
                        title.starts_with("━━ ") && title.contains("typing"),
                        "{base:?}: {title}"
                    );
                    assert!(
                        footer.contains("^G") && footer.contains("drag to copy"),
                        "{base:?}: {footer}"
                    );
                    assert!(
                        !footer.contains("q quote") && !footer.contains("y copy"),
                        "{base:?}: {footer}"
                    );
                    assert!(
                        rows.iter()
                            .any(|row| row.trim() == "Typing into Terminal 1")
                    );
                    assert_eq!(
                        rows.iter()
                            .filter(|row| row.contains("^G back to list"))
                            .count(),
                        1
                    );
                }
                assert!(!rows.iter().any(|row| row.contains("┌──")), "no inner box");
            }
        }
    }

    #[test]
    fn ctrl_l_reaches_the_selected_terminal_as_input() {
        use crate::board::terminal_tab::stream::{
            Stream, StreamEvent,
            tests::{Fake, quick, size},
        };
        use tmt_pty_protocol::ClientMessage;

        let peer = Fake::new();
        let (events, input) = std::sync::mpsc::channel();
        let (mut app, member) = listed_board();
        app.terminal.set_connect(Box::new(move |epoch, address| {
            let events = events.clone();
            Stream::open_with(address, quick(), 0, move |event| {
                let _ = events.send((epoch, event));
            })
        }));
        let mut listed = terminal(3, 30, false);
        listed.socket = peer.address.socket.clone();
        app.terminals.finished(
            Completed::Listed(vec![(MEMBER.into(), List::Terminals(vec![listed]))]),
            0,
        );
        select(&mut app, &member, 3);
        assert!(app.terminal_sync());
        let mut socket = peer.accept();
        // The child asks for bracketed paste, so a paste reaches it unchanged inside the markers.
        socket.attach(size(80, 24), b"\x1b[?2004h");
        let deadline = std::time::Instant::now() + std::time::Duration::from_secs(5);
        loop {
            let (epoch, event) = input
                .recv_timeout(deadline.saturating_duration_since(std::time::Instant::now()))
                .expect("terminal snapshot");
            let ready = matches!(event, StreamEvent::Screen(_));
            app.apply_terminal(epoch, event);
            if ready {
                break;
            }
        }
        press(&mut app, KeyCode::Enter);
        assert!(app.terminals.typing().is_some());
        let (_, repaint) =
            app.key_with_repaint(KeyEvent::new(KeyCode::Char('l'), KeyModifiers::CONTROL));
        assert!(!repaint, "the child owns Ctrl-L");
        assert_eq!(socket.expect(), ClientMessage::Input(vec![0x0c]));
        app.key(KeyEvent::new(KeyCode::Char('c'), KeyModifiers::CONTROL));
        assert_eq!(socket.expect(), ClientMessage::Input(vec![0x03]));
        // A terminal gets the paste's own line breaks; only board fields turn CR into LF (#7446).
        assert_eq!(
            app.paste("one\rtwo\r\nthree"),
            crate::board::app::Effect::None
        );
        assert_eq!(
            socket.expect(),
            ClientMessage::Input(b"\x1b[200~one\rtwo\r\nthree\x1b[201~".to_vec())
        );
        assert!(app.notes_overlay.is_none());
        assert!(app.terminals.typing().is_some());
        app.key(KeyEvent::new(KeyCode::Char('g'), KeyModifiers::CONTROL));
        let mut screen =
            ratatui::Terminal::new(ratatui::backend::TestBackend::new(160, 36)).unwrap();
        screen
            .draw(|frame| {
                crate::board::view::prepare(&mut app, frame.area());
                crate::board::view::render(frame, &app);
            })
            .unwrap();
        let area = app.terminal.area().expect("painted terminal");
        app.mouse(
            ratatui::crossterm::event::MouseEvent {
                kind: ratatui::crossterm::event::MouseEventKind::Down(
                    ratatui::crossterm::event::MouseButton::Left,
                ),
                column: area.x,
                row: area.y,
                modifiers: KeyModifiers::NONE,
            },
            std::time::Instant::now(),
        );
        let (_, repaint) =
            app.key_with_repaint(KeyEvent::new(KeyCode::Char('l'), KeyModifiers::CONTROL));
        assert!(!repaint, "the child owns Ctrl-L");
        assert_eq!(socket.expect(), ClientMessage::Input(vec![0x0c]));
    }

    #[test]
    fn a_terminal_row_has_no_recipient_and_its_stream_drops_when_the_selection_moves() {
        let (mut app, member) = listed_board();
        select(&mut app, &member, 1);
        assert_eq!(app.workspace_message_target(), None);
        assert_eq!(app.skill_recipient(), None);
        assert!(
            app.composer_projection()
                .is_none_or(|projection| projection.key.is_none())
        );
        let id = terminal(1, 0, false).id;
        assert!(app.terminal_sync());
        assert!(
            app.terminal.view(&id).is_some(),
            "the selected terminal streams"
        );
        app.workspace.selected = Some(member.clone());
        assert!(app.terminal_sync(), "moving off the row drops the stream");
        assert!(app.terminal.view(&id).is_none());
    }

    #[test]
    fn a_terminal_row_offers_typing_only_after_the_screen_arrives() {
        use crate::board::terminal_tab::stream::StreamEvent;
        use std::sync::Arc;
        use tmt_tui::components::terminal::Screen;

        let (mut app, member) = listed_board();
        select(&mut app, &member, 1);
        let hints = crate::board::view::footer::agents_hints;
        let connecting =
            Some("t New terminal  z Full screen  e Rename  x Close  ^G Back to list  ? Help");
        assert_eq!(hints(&app, 200).as_deref(), connecting);

        assert!(app.terminal_sync());
        assert_eq!(hints(&app, 200).as_deref(), connecting);
        let screen = Screen::new(40, 6, 0);
        assert!(app.apply_terminal(1, StreamEvent::Screen(Arc::new(screen.frame()))));
        assert_eq!(
            hints(&app, 200).as_deref(),
            Some(
                "t New terminal  ⏎ Type  z Full screen  e Rename  x Close  ^G Back to list  ? Help"
            )
        );

        assert!(app.apply_terminal(1, StreamEvent::Connecting { attempt: 2 }));
        assert_eq!(hints(&app, 200).as_deref(), connecting);
    }

    /// A message can name a terminal before any list shows it: unknown is not ended (#7189).
    #[test]
    fn a_named_unlisted_terminal_waits_for_one_list_then_reads_live_or_ended() {
        use ratatui::{Terminal, backend::TestBackend};
        let live = "term_0123456789abcdef0123456789abcdef";
        let absent = "term_fedcba9876543210fedcba9876543210";
        let mut app = built_in(board());
        app.terminals = super::automatic();
        app.references = crate::board::inventory::Inventory::from_listed(&Ok(serde_json::json!({
            "identities": [{"id": MEMBER, "name": "worker", "canonicalName": "worker"}]
        })));
        // The start sweep returns before the agent opens its terminal.
        let Some(Task::List(everyone)) = app.terminals_offer() else {
            panic!("the start sweep lists every member");
        };
        app.terminals_done(Completed::Listed(
            everyone
                .iter()
                .map(|identity| (identity.clone(), List::Terminals(Vec::new())))
                .collect(),
        ));
        app.view.as_mut().unwrap().replies = vec![serde_json::json!({
            "recipientId": MEMBER, "requestId": "unlisted",
            "response": format!("Logs are in tmt/terminal/{live}; tmt/terminal/{absent} too."),
        })];
        app.focus = 1;
        let draw = |app: &App| {
            let mut terminal = Terminal::new(TestBackend::new(160, 40)).unwrap();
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
            screen.contains("Logs are in terminal not listed yet; terminal not listed yet too."),
            "{screen}"
        );
        // Neither has an owner yet, so the transcript paints no link for them.
        let reply = format!("tmt/terminal/{live} tmt/terminal/{absent}");
        assert!(
            crate::board::member_links::resolve(&reply, &app.references)
                .iter()
                .all(|mention| mention.identity.is_empty()),
            "a terminal not listed yet is no link"
        );
        // Both names ask for one list of every member, on the existing lane.
        assert!(matches!(app.terminals_offer(), Some(Task::List(asked)) if asked == everyone));
        assert!(app.terminals_offer().is_none(), "one list is out at a time");
        app.terminals_done(Completed::Listed(vec![(
            MEMBER.into(),
            List::Terminals(vec![super::super::Listed {
                id: live.into(),
                socket: "/nonexistent/live.sock".into(),
                busy: false,
                created_ms: 0,
                shell: Some("zsh".into()),
                program: None,
                name: Some("Build".into()),
            }]),
        )]));
        let screen = draw(&app);
        assert!(
            screen.contains("Logs are in worker > Build; terminal ended too."),
            "{screen}"
        );
        // Painting the same message again asks nothing more.
        draw(&app);
        app.terminals_offer();
        assert!(app.terminals.asked.is_empty());
        assert!(app.terminals.swept);
    }
}
