use super::*;
use crate::board::{
    app::workspace::tests::{MEMBER, board},
    app::{Effect, Request as Action},
};
use ratatui::crossterm::event::{KeyCode, KeyEvent, KeyModifiers};
const NAME: &str = "worker";
fn request(mode: Mode) -> Request {
    Request {
        identity_id: MEMBER.into(),
        expected_name: NAME.into(),
        mode,
        pane_reason: None,
    }
}
fn removed() -> Value {
    json!({"outcome":"removed","identityId":MEMBER,"name":NAME})
}
fn fault(code: &str, signalled: Option<bool>) -> SquadError {
    let mut error = SquadError::new(code, "Core refused the operation");
    error.signalled = signalled;
    error
}
#[test]
fn only_verified_stop_successes_automatically_remove_with_the_same_uuid_name() {
    for (outcome, pane) in [
        ("stopped", Some("closed")),
        ("stopped", Some("gone")),
        ("stopped", Some("kept")),
        ("already-ended", Some("kept")),
        ("not-running", None),
    ] {
        let mut stop = json!({"outcome":outcome,"identityId":MEMBER,"name":NAME});
        if let Some(pane) = pane {
            stop["pane"] = json!(pane);
        }
        if pane == Some("kept") {
            stop["paneReason"] = json!("The pane was opened by you.");
        }
        let mut calls = Vec::new();
        let result = request(Mode::CloseAndDelete).run(|operation, input| {
            calls.push((operation.to_owned(), input));
            Ok(if operation == "identity.stop" {
                stop.clone()
            } else {
                removed()
            })
        });
        assert_eq!(
            calls,
            vec![
                (
                    "identity.stop".into(),
                    json!({"identityId":MEMBER,"expectedName":NAME,"close":true})
                ),
                (
                    "identity.remove".into(),
                    json!({"identityId":MEMBER,"expectedName":NAME})
                ),
            ]
        );
        assert_eq!(
            result,
            Outcome::Removed {
                pane_reason: (pane == Some("kept")).then(|| "The pane was opened by you.".into())
            }
        );
    }
}
#[test]
fn every_stop_fault_keeps_its_evidence_and_never_dispatches_remove() {
    for code in [
        "RUNTIME_CONFLICT",
        "IDENTITY_CONFLICT",
        "RESUME_UNAVAILABLE",
        "RESUME_UNSUPPORTED",
        "PROCESS_ERROR",
        "TMUX_PERMISSION_DENIED",
        "API_UNAVAILABLE",
        "UNFAMILIAR_ERROR",
    ] {
        for signalled in [Some(true), Some(false), None] {
            let error = fault(code, signalled);
            let mut calls = Vec::new();
            let result = request(Mode::CloseAndDelete).run(|operation, _| {
                calls.push(operation.to_owned());
                Err(error.clone())
            });
            assert_eq!(calls, ["identity.stop"]);
            assert_eq!(
                result,
                Outcome::Refused {
                    step: Step::Stop,
                    error,
                    pane_reason: None
                }
            );
        }
    }
}
#[test]
fn changed_missing_or_malformed_stop_never_authorizes_delete() {
    for value in [
        json!({"outcome":"conflict","identityId":MEMBER,"name":"new-name"}),
        json!({"outcome":"not-found","identityId":MEMBER}),
        json!({"outcome":"stopped","identityId":"another-uuid","name":NAME,"pane":"closed"}),
        json!({"outcome":"stopped","identityId":MEMBER,"name":"new-name","pane":"closed"}),
        json!({"outcome":"stopped","identityId":MEMBER,"name":NAME}),
        json!({"outcome":"stopped","identityId":MEMBER,"name":NAME,"pane":"kept"}),
        json!({"outcome":"future","identityId":MEMBER,"name":NAME}),
    ] {
        let mut calls = 0;
        let result = request(Mode::CloseAndDelete).run(|operation, _| {
            assert_eq!(operation, "identity.stop");
            calls += 1;
            Ok(value.clone())
        });
        assert_eq!(calls, 1);
        assert!(!matches!(result, Outcome::Removed { .. }));
    }
}
#[test]
fn explicit_delete_only_uses_remove_and_preserves_its_final_guard() {
    for response in [
        Ok(removed()),
        Ok(json!({"outcome":"conflict","identityId":MEMBER,"name":"replacement"})),
        Ok(json!({"outcome":"not-found","identityId":MEMBER})),
        Err(fault("AGENT_RUNNING", None)),
        Err(fault("IDENTITY_CONFLICT", None)),
    ] {
        let mut calls = Vec::new();
        let result = request(Mode::DeleteOnly).run(|operation, input| {
            calls.push((operation.to_owned(), input));
            response.clone()
        });
        assert_eq!(
            calls,
            vec![(
                "identity.remove".into(),
                json!({"identityId":MEMBER,"expectedName":NAME})
            )]
        );
        match response {
            Ok(v) if v["outcome"] == "removed" => {
                assert!(matches!(result, Outcome::Removed { .. }))
            }
            Ok(_) => assert_eq!(result, Outcome::Changed { pane_reason: None }),
            Err(error) => assert_eq!(
                result,
                Outcome::Refused {
                    step: Step::Delete,
                    error,
                    pane_reason: None
                }
            ),
        }
    }
}
#[test]
fn confirmed_stop_and_kept_pane_reason_survive_a_failed_remove() {
    let result=request(Mode::CloseAndDelete).run(|operation,_| {
        if operation=="identity.stop" {Ok(json!({"outcome":"stopped","identityId":MEMBER,"name":NAME,"pane":"kept","paneReason":"Host could not close the pane."}))}
        else {Err(fault("AGENT_RUNNING",None))}
    });
    assert!(
        matches!(result,Outcome::Refused{step:Step::Delete,pane_reason:Some(reason),..} if reason=="Host could not close the pane.")
    );
}
fn draw(app: &App, width: u16, height: u16) -> ratatui::buffer::Buffer {
    let mut terminal =
        ratatui::Terminal::new(ratatui::backend::TestBackend::new(width, height)).unwrap();
    terminal
        .draw(|frame| crate::board::view::render(frame, app))
        .unwrap();
    terminal.backend().buffer().clone()
}
fn paint(app: &App, width: u16, height: u16) -> String {
    draw(app, width, height)
        .content
        .chunks(usize::from(width))
        .map(|row| row.iter().map(|cell| cell.symbol()).collect::<String>())
        .collect::<Vec<_>>()
        .join("\n")
}
fn key(app: &mut App, code: KeyCode) -> Effect {
    app.key(KeyEvent::new(code, KeyModifiers::NONE))
}
fn begin(app: &mut App) -> Request {
    assert_eq!(key(app, KeyCode::Char('x')), Effect::None);
    paint(app, 100, 36);
    key(app, KeyCode::Left);
    let Effect::Act(Action::WorkspaceOperation(Change::CloseMember(request))) =
        key(app, KeyCode::Enter)
    else {
        panic!("confirmed close dispatches typed lifecycle work")
    };
    assert_eq!(
        key(app, KeyCode::Enter),
        Effect::None,
        "pending cannot resubmit"
    );
    request
}
#[test]
fn any_refused_stop_allows_an_explicit_delete_but_never_replays_stop() {
    for (code, signalled) in [
        ("RESUME_UNAVAILABLE", Some(false)),
        ("RUNTIME_CONFLICT", Some(false)),
        ("PROCESS_ERROR", Some(true)),
        ("API_UNAVAILABLE", None),
    ] {
        let mut app = board();
        let _commands = crate::runner::forbid_commands();
        let request = begin(&mut app);
        app.finished_close_member(Completed {
            request,
            outcome: Outcome::Refused {
                step: Step::Stop,
                error: fault(code, signalled),
                pane_reason: None,
            },
        });
        let screen = paint(&app, 100, 36);
        assert!(screen.contains("Delete identity"));
        if code == "RESUME_UNAVAILABLE" {
            assert!(screen.contains("No recorded agent session"));
        }
        for _ in 0..3 {
            if app.workspace_form.as_ref().unwrap().review.focus
                == tmt_tui::components::Focus::Buttons(0)
            {
                break;
            }
            key(&mut app, KeyCode::Left);
            paint(&app, 100, 36);
        }
        let Effect::Act(Action::WorkspaceOperation(Change::CloseMember(request))) =
            key(&mut app, KeyCode::Enter)
        else {
            panic!("explicit Delete must dispatch guarded removal")
        };
        assert_eq!(request.mode, Mode::DeleteOnly);
        assert_eq!(request.identity_id, MEMBER);
        app.finished_close_member(Completed {
            request,
            outcome: Outcome::Refused {
                step: Step::Delete,
                error: fault("AGENT_RUNNING", None),
                pane_reason: None,
            },
        });
        let screen = paint(&app, 100, 36);
        assert!(screen.contains("Core could not confirm it stopped."));
        assert!(
            app.workspace_form.is_some(),
            "refused deletion keeps the identity's review"
        );
    }
}
#[test]
fn refusal_hint_tracks_the_drawn_button_and_skips_a_missing_pane() {
    for width in [160, 100, 80, 60] {
        for jump in [true, false] {
            let mut app = board();
            let _commands = crate::runner::forbid_commands();
            if jump {
                app.references.agents.insert(
                    MEMBER.into(),
                    crate::board::inventory::Agent {
                        parameters: json!({"pane":"%1"}),
                        ..Default::default()
                    },
                );
            } else {
                app.references.agents.remove(MEMBER);
            }
            let request = begin(&mut app);
            app.finished_close_member(Completed {
                request,
                outcome: Outcome::Refused {
                    step: Step::Delete,
                    error: fault("AGENT_RUNNING", None),
                    pane_reason: None,
                },
            });
            let screen = paint(&app, width, 40);
            assert!(screen.contains("⏎ cancel"), "{width}: {screen}");
            assert_eq!(screen.contains("Jump to pane"), jump, "{width}: {screen}");
            assert_eq!(
                screen.contains("Wait for it to stop"),
                !jump,
                "{width}: {screen}"
            );
            key(&mut app, KeyCode::Right);
            key(&mut app, KeyCode::Tab);
            assert!(paint(&app, width, 40).contains("⏎ cancel"));
            key(&mut app, KeyCode::Left);
            if jump {
                assert!(paint(&app, width, 40).contains("⏎ jump to pane"));
                key(&mut app, KeyCode::Left);
            }
            key(&mut app, KeyCode::Left);
            assert!(paint(&app, width, 40).contains("⏎ delete identity"));
            assert!(matches!(
                key(&mut app, KeyCode::Enter),
                Effect::Act(Action::WorkspaceOperation(Change::CloseMember(Request {
                    mode: Mode::DeleteOnly,
                    ..
                })))
            ));
        }
    }
}

#[test]
fn failed_delete_does_not_ask_to_quit_an_already_stopped_agent() {
    let mut app = board();
    let _commands = crate::runner::forbid_commands();
    let request = begin(&mut app);
    app.finished_close_member(Completed {
        request,
        outcome: Outcome::Refused {
            step: Step::Delete,
            error: fault("API_UNAVAILABLE", None),
            pane_reason: Some("User-opened pane.".into()),
        },
    });
    for width in [60, 100, 160] {
        let screen = paint(&app, width, 36);
        assert!(
            screen.contains("Delete asks Core to check again"),
            "{screen}"
        );
        assert!(!screen.contains("Quit it yourself"), "{screen}");
        assert!(
            screen.contains("Agent stopped. Deletion was not confirmed:"),
            "{screen}"
        );
        assert!(
            screen.contains("Pane left open · User-opened pane."),
            "{screen}"
        );
        assert!(screen.contains("Delete identity"), "{screen}");
    }
}
#[test]
fn explicit_delete_failure_does_not_claim_an_unproven_stop_succeeded() {
    let mut app = board();
    let _commands = crate::runner::forbid_commands();
    let request = begin(&mut app);
    app.finished_close_member(Completed {
        request,
        outcome: Outcome::Refused {
            step: Step::Stop,
            error: fault("API_UNAVAILABLE", None),
            pane_reason: None,
        },
    });
    paint(&app, 100, 36);
    for _ in 0..2 {
        key(&mut app, KeyCode::Left);
        paint(&app, 100, 36);
    }
    let Effect::Act(Action::WorkspaceOperation(Change::CloseMember(request))) =
        key(&mut app, KeyCode::Enter)
    else {
        panic!("explicit Delete dispatches its own guarded remove")
    };
    assert_eq!(request.mode, Mode::DeleteOnly);
    app.finished_close_member(Completed {
        request,
        outcome: Outcome::Refused {
            step: Step::Delete,
            error: fault("API_UNAVAILABLE", None),
            pane_reason: None,
        },
    });
    let screen = paint(&app, 100, 36);
    assert!(screen.contains("Deletion was not confirmed:"), "{screen}");
    assert!(!screen.contains("Agent stopped"), "{screen}");
    assert!(!screen.contains("Quit it yourself"), "{screen}");
    assert!(
        screen.contains("Delete asks Core to check again"),
        "{screen}"
    );
}
#[test]
fn refusal_captions_present_each_fact_and_next_step_once() {
    for (step, code, signalled, message, expected, absent) in [
        (
            Step::Delete,
            "AGENT_RUNNING",
            None,
            "The recorded agent is still running or unproven.",
            "Core could not confirm it stopped.",
            "The recorded agent is still running",
        ),
        (
            Step::Stop,
            "RESUME_UNAVAILABLE",
            Some(false),
            "No recorded agent session.",
            "No recorded agent session · nothing was signalled.",
            "Nothing was signalled.",
        ),
        (
            Step::Stop,
            "PROCESS_ERROR",
            Some(true),
            "The agent did not exit within three seconds.",
            "A stop was requested.",
            "the agent may still be running",
        ),
        (
            Step::Stop,
            "RUNTIME_CONFLICT",
            Some(false),
            "The agent shares a runtime; quit it yourself in its pane.",
            "Delete may follow; Core checks it.",
            "Quit it yourself in its pane, then come back",
        ),
    ] {
        let mut app = board();
        let _commands = crate::runner::forbid_commands();
        let request = begin(&mut app);
        let mut error = fault(code, signalled);
        error.message = message.into();
        app.finished_close_member(Completed {
            request,
            outcome: Outcome::Refused {
                step,
                error,
                pane_reason: None,
            },
        });
        let screen = paint(&app, 160, 50);
        assert_eq!(screen.matches(expected).count(), 1, "{code}: {screen}");
        assert!(!screen.contains(absent), "{code}: {screen}");
        if code == "RESUME_UNAVAILABLE" {
            assert_eq!(screen.matches("No recorded agent session").count(), 1);
            assert!(screen.contains("Delete may follow; Core checks it."));
        }
    }
}
#[test]
fn close_pending_survives_hide_reopen_and_late_unrelated_completion_is_ignored() {
    let mut app = board();
    let _commands = crate::runner::forbid_commands();
    let request = begin(&mut app);
    assert_eq!(key(&mut app, KeyCode::Esc), Effect::None);
    assert!(!app.modal_open());
    assert_eq!(key(&mut app, KeyCode::Char('x')), Effect::None);
    assert_eq!(app.workspace_form.as_ref().unwrap().stage, Stage::Pending);
    let mut other = request.clone();
    other.identity_id = "33333333-3333-4333-8333-333333333333".into();
    app.finished_close_member(Completed {
        request: other,
        outcome: Outcome::Removed { pane_reason: None },
    });
    assert!(app.workspace_form.is_some());
    app.finished_close_member(Completed {
        request,
        outcome: Outcome::Removed {
            pane_reason: Some("User-opened pane.".into()),
        },
    });
    assert!(app.workspace_form.is_none());
    assert!(
        app.notice
            .as_ref()
            .is_some_and(|text| text.contains("Pane left open: User-opened pane."))
    );
}

#[test]
fn close_controls_require_current_geometry_and_open_on_cancel() {
    let mut app = board();
    let _commands = crate::runner::forbid_commands();
    key(&mut app, KeyCode::Char('x'));
    paint(&app, 150, 45);
    assert_eq!(key(&mut app, KeyCode::Enter), Effect::None);
    assert!(!app.modal_open(), "Enter chooses the initial Cancel button");
    key(&mut app, KeyCode::Char('x'));
    for (width, height) in [(60, 36), (100, 36), (160, 50)] {
        paint(&app, width, height);
        let draft = app.workspace_form.as_ref().unwrap();
        assert!(draft.close.as_ref().unwrap().hits.borrow().buttons[1].is_some());
        assert_eq!(draft.review.focus, tmt_tui::components::Focus::Buttons(1));
        app.invalidate_frame_geometry();
        assert_eq!(
            app.workspace_confirm(),
            Effect::None,
            "invalidated controls cannot submit"
        );
    }
    let compact = paint(&app, 60, 8);
    assert!(compact.contains("Enlarge to review"));
    assert_eq!(app.workspace_confirm(), Effect::None);
    paint(&app, 12, 8);
    assert!(
        app.workspace_form
            .as_ref()
            .unwrap()
            .close
            .as_ref()
            .unwrap()
            .hits
            .borrow()
            .buttons
            .get(1)
            .is_none_or(Option::is_none)
    );
    assert_eq!(app.workspace_confirm(), Effect::None);
    key(&mut app, KeyCode::Esc);
    assert!(!app.modal_open());
    // Use the exact SPEC-36 capture, whose complete outcome fits two rows.
    let mut app = crate::board::app::workspace::tests::review_modal::crud_capture_case(
        "close-member-confirm",
        crate::look::Look::default(),
    );
    let buffer = draw(&app, 150, 43);
    let draft = app.workspace_form.as_ref().unwrap();
    let hits = draft.close.as_ref().unwrap().hits.borrow();
    assert_eq!(hits.content.height, 2);
    let outcome: Vec<String> = (hits.content.y..hits.content.bottom())
        .map(|y| {
            (hits.content.x..hits.content.right())
                .map(|x| buffer[(x, y)].symbol())
                .collect::<String>()
                .trim_end()
                .to_owned()
        })
        .collect();
    assert_eq!(
        outcome,
        [
            "worker stops and leaves the board.",
            "Its conversation and notes are kept."
        ]
    );
    let delete = hits.buttons[0].expect("Delete is available when both outcome rows fit");
    assert_eq!(
        Some(buffer[(delete.x + 1, delete.y)].fg),
        app.look().role(tmt_cli_style::Role::Blocked).fg,
        "the available Delete button uses the destructive role"
    );
    let unfocused_bg = buffer[(delete.x + 1, delete.y)].bg;
    drop(hits);
    assert_eq!(key(&mut app, KeyCode::Left), Effect::None);
    let buffer = draw(&app, 150, 43);
    let focused = &buffer[(delete.x + 1, delete.y)];
    assert_eq!(focused.symbol(), "D");
    let look = app.look();
    let error_fill = tmt_cli_style::theme::screen::fill(
        &look.theme,
        tmt_cli_style::Role::Blocked,
        look.depth,
        tmt_cli_style::theme::screen::Fill::Solid,
    );
    assert_eq!(
        (Some(focused.fg), Some(focused.bg)),
        (error_fill.fg, error_fill.bg),
        "focused Delete uses the error fill and its contrasting ink"
    );
    assert_ne!(focused.bg, unfocused_bg, "focus still changes the fill");
    let Effect::Act(Action::WorkspaceOperation(Change::CloseMember(request))) =
        key(&mut app, KeyCode::Enter)
    else {
        panic!("Left then Enter dispatches the reviewed close");
    };
    assert_eq!(request.identity_id, MEMBER);
    assert_eq!(request.expected_name, NAME);
    assert_eq!(request.mode, Mode::CloseAndDelete);
}
#[test]
fn close_keeps_the_reviewed_identity_and_refuses_a_different_viewer() {
    let mut app = board();
    let _commands = crate::runner::forbid_commands();
    key(&mut app, KeyCode::Char('x'));
    paint(&app, 100, 36);
    app.workspace.selected = Some(crate::board::workspace::OpsTarget::Pool);
    paint(&app, 100, 36);
    key(&mut app, KeyCode::Left);
    let Effect::Act(Action::WorkspaceOperation(Change::CloseMember(request))) =
        key(&mut app, KeyCode::Enter)
    else {
        panic!("frozen review must retain its own target")
    };
    assert_eq!(request.identity_id, MEMBER);
    assert_eq!(request.expected_name, NAME);
    let mut app = board();
    key(&mut app, KeyCode::Char('x'));
    paint(&app, 100, 36);
    key(&mut app, KeyCode::Left);
    app.view.as_mut().unwrap().me = Some("different-viewer".into());
    assert_eq!(key(&mut app, KeyCode::Enter), Effect::None);
    assert_eq!(app.workspace_form.as_ref().unwrap().stage, Stage::Review);
    assert!(
        app.notice
            .as_deref()
            .is_some_and(|text| text.contains("viewer changed"))
    );
}

#[test]
fn scripted_core_port_preserves_fault_evidence_and_never_adds_originator_or_retries() {
    use std::fs;
    struct Fixture(std::path::PathBuf);
    impl Drop for Fixture {
        fn drop(&mut self) {
            fs::remove_dir_all(&self.0).unwrap();
        }
    }
    let fixture = Fixture(
        std::env::temp_dir().join(format!("ops-close-api-{}", crate::id::new_v4().unwrap())),
    );
    fs::create_dir(&fixture.0).unwrap();
    let executable = fixture.0.join("core");
    fs::write(
        fixture.0.join("peer.py"),
        r#"import json,pathlib,sys
root=pathlib.Path(__file__).parent
assert sys.argv[1:]==['api']
request=json.load(sys.stdin)
with (root/'calls').open('a') as log: log.write(json.dumps(request)+'\n')
responses=json.loads((root/'responses').read_text())
response=responses[request['operation']]
print(json.dumps(response))
sys.exit(1 if 'error' in response else 0)
"#,
    )
    .unwrap();
    crate::test_support::write_ready_executable(
        &executable,
        r#"#!/bin/sh
exec python3 "$(dirname "$0")/peer.py" "$@"
"#,
    );
    fs::write(fixture.0.join("responses"),json!({
        "identity.stop":{"error":{"code":"PROCESS_ERROR","message":"TERM did not prove exit","signalled":true}},
        "identity.remove":{"error":{"code":"AGENT_RUNNING","message":"Still running or unproven"}},
    }).to_string()).unwrap();
    let core = Core::at(executable);
    let done = request(Mode::CloseAndDelete).apply(&core);
    assert!(
        matches!(done.outcome,Outcome::Refused{step:Step::Stop,ref error,..} if error.signalled==Some(true))
    );
    let done = request(Mode::DeleteOnly).apply(&core);
    assert!(
        matches!(done.outcome,Outcome::Refused{step:Step::Delete,ref error,..} if error.code=="AGENT_RUNNING")
    );
    let calls: Vec<Value> = fs::read_to_string(fixture.0.join("calls"))
        .unwrap()
        .lines()
        .map(|line| serde_json::from_str(line).unwrap())
        .collect();
    assert_eq!(
        calls,
        vec![
            json!({"version":1,"operation":"identity.stop","input":{"identityId":MEMBER,"expectedName":NAME,"close":true}}),
            json!({"version":1,"operation":"identity.remove","input":{"identityId":MEMBER,"expectedName":NAME}}),
        ]
    );
    fs::write(fixture.0.join("responses"),json!({
        "identity.stop":{"outcome":"stopped","identityId":MEMBER,"name":NAME,"pane":"kept","paneReason":"User-opened pane"},
        "identity.remove":removed(),
    }).to_string()).unwrap();
    assert_eq!(
        request(Mode::CloseAndDelete).apply(&core).outcome,
        Outcome::Removed {
            pane_reason: Some("User-opened pane".into())
        }
    );
    let calls: Vec<Value> = fs::read_to_string(fixture.0.join("calls"))
        .unwrap()
        .lines()
        .map(|line| serde_json::from_str(line).unwrap())
        .collect();
    assert_eq!(
        calls.len(),
        4,
        "one stop and one guarded remove, no capability or retry call"
    );
    assert_eq!(calls[2], calls[0]);
    assert_eq!(calls[3], calls[1]);
}

#[test]
fn a_remove_conflict_keeps_the_confirmed_stop_and_kept_pane_reason_visible() {
    let result=request(Mode::CloseAndDelete).run(|operation,_| {
        Ok(if operation=="identity.stop" {json!({"outcome":"stopped","identityId":MEMBER,"name":NAME,"pane":"kept","paneReason":"User-opened pane."})}
        else {json!({"outcome":"conflict","identityId":MEMBER,"name":"renamed"})})
    });
    assert_eq!(
        result,
        Outcome::Changed {
            pane_reason: Some("User-opened pane.".into())
        }
    );
    let mut app = board();
    let _commands = crate::runner::forbid_commands();
    let request = begin(&mut app);
    app.finished_close_member(Completed {
        request,
        outcome: result,
    });
    let screen = paint(&app, 100, 36);
    assert!(screen.contains("Pane left open · User-opened pane."));
    app.shell.tab = crate::board::shell::OpsTab::Activity;
    assert_eq!(app.workspace_begin(Kind::RemoveMember), Effect::None);
    assert!(
        matches!(
            app.workspace_form
                .as_ref()
                .unwrap()
                .close
                .as_ref()
                .unwrap()
                .result,
            Some(Outcome::Changed { .. })
        ),
        "a terminal result is not permission to begin a fresh destructive review outside Agents"
    );
}

#[test]
fn refused_jump_uses_the_frozen_uuid_and_keeps_the_explicit_delete_review() {
    let mut app = board();
    let _commands = crate::runner::forbid_commands();
    app.references = crate::board::inventory::Inventory::from_listed(&Ok(json!({
        "identities":[{"id":MEMBER,"name":NAME,"pane":"fixture-pane"}]
    })));
    let request = begin(&mut app);
    app.finished_close_member(Completed {
        request,
        outcome: Outcome::Refused {
            step: Step::Stop,
            error: fault("RUNTIME_CONFLICT", Some(false)),
            pane_reason: None,
        },
    });
    let screen = paint(&app, 100, 36);
    assert!(screen.contains("Jump to pane") && screen.contains("⏎ cancel"));
    assert_eq!(key(&mut app, KeyCode::Left), Effect::None);
    assert!(paint(&app, 100, 36).contains("⏎ jump to pane"));
    assert_eq!(
        app.key(KeyEvent::new(KeyCode::Char('z'), KeyModifiers::ALT)),
        Effect::None
    );
    assert_eq!(
        key(&mut app, KeyCode::Char('z')),
        Effect::Act(Action::Jump(MEMBER.into()))
    );
    assert!(app.workspace_form.as_ref().unwrap().shown);
    assert_eq!(
        app.workspace_form
            .as_ref()
            .unwrap()
            .close
            .as_ref()
            .unwrap()
            .hits
            .borrow()
            .buttons
            .len(),
        3
    );
}
