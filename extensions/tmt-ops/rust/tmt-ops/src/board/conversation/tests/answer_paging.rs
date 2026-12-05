use super::*;
use crate::board::recent_responses::{Coverage, Item, Observation, Page};
use std::sync::Arc;

pub(in crate::board) const SCENES: [&str; 6] = [
    "answer-older-page",
    "answer-truncated",
    "answer-dropped",
    "answer-capture-disabled",
    "answer-capture-disabled-empty",
    "answer-page-failed",
];

pub(in crate::board) fn capture_case(scene: &str, look: Look) -> App {
    assert!(SCENES.contains(&scene));
    let mut app = workspace_fixture();
    app.focus = 1;
    let view = app.view.as_mut().unwrap();
    view.look = look;
    view.home.as_mut().unwrap().workspace.squad_looks.clear();
    view.replies[0]["response"] = json!("The stored reply stays distinct from pane answers.");
    view.replies[0]["submittedAtMs"] = json!(crate::status::now_ms() - 120_000);
    draw(&app, 160, 36);
    let read = app.pane_output_plan().unwrap();
    let mut value = (*page(0, 2, Some(50))).clone();
    for (index, item) in value.items.iter_mut().enumerate() {
        item.ended_ms = crate::status::now_ms() - 60_000 + index as u64 * 10_000;
        item.text = format!("Retained answer {index}\nThe exact answer remains readable.");
        item.original_bytes = item.text.len() as u64;
    }
    match scene {
        "answer-truncated" => {
            value.items[1].truncated = true;
            value.items[1].original_bytes = 20_000;
        }
        "answer-dropped" => {
            value.next_before = None;
            value.coverage = Coverage {
                older_dropped: true,
                dropped_through_ms: Some(crate::status::now_ms() - 180_000),
            };
        }
        "answer-capture-disabled" | "answer-capture-disabled-empty" => {
            value.capture = Some(false);
            value.next_before = None;
            if scene.ends_with("-empty") {
                value.items.clear();
            }
        }
        _ => {}
    }
    app.apply_answer_read(&read, Observation::Observed(Arc::new(value)));
    draw(&app, 160, 36);
    app.scroll_pane(Pane::Replies, Step::Top);
    if scene == "answer-page-failed" {
        let older = app.pane_output_plan().unwrap();
        app.apply_answer_read(&older, Observation::Unavailable);
        draw(&app, 160, 36);
        app.scroll_pane(Pane::Replies, Step::Top);
    }
    if scene == "answer-truncated" {
        app.scroll_pane(Pane::Replies, Step::Bottom);
    }
    app
}

#[test]
fn every_oracle_scene_shows_its_answer_state_at_all_capture_widths() {
    let _no_commands = crate::runner::forbid_commands();
    for (scene, width) in SCENES
        .into_iter()
        .flat_map(|scene| [160, 100, 80, 60].map(|width| (scene, width)))
    {
        let mut app = capture_case(scene, Look::default());
        let mut terminal = Terminal::new(TestBackend::new(width, 36)).unwrap();
        terminal
            .draw(|frame| {
                crate::board::view::prepare(&mut app, frame.area());
                crate::board::view::render(frame, &app);
            })
            .unwrap();
        let text = terminal
            .backend()
            .buffer()
            .content
            .iter()
            .map(|cell| cell.symbol())
            .collect::<String>();
        let expected = match scene {
            "answer-truncated" => "answer truncated",
            "answer-dropped" => "older answers not kept",
            "answer-capture-disabled" | "answer-capture-disabled-empty" => {
                "answers are not captured"
            }
            "answer-page-failed" => "✕ older answers unavailable",
            _ => "Retained answer 0",
        };
        assert!(text.contains(expected), "{scene} at {width}: {text}");
    }
}

fn page(start: u64, end: u64, next: Option<u64>) -> Arc<Page> {
    Arc::new(Page {
        timeline: None,
        items: (start..end)
            .map(|index| {
                let text = format!("Answer {index}\nExact second line {index}");
                Item {
                    response_id: None,
                    original_bytes: text.len() as u64,
                    text,
                    provider: "codex".into(),
                    ended_ms: 3_600_000,
                    truncated: false,
                    session: Some("session".into()),
                }
            })
            .collect(),
        coverage: Coverage::default(),
        next_before: next,
        capture: Some(true),
    })
}

#[test]
fn kept_reply_jump_pages_older_and_aligns_the_original_at_the_top() {
    use crate::board::kept_replies::{KeptReplySummary, Source};
    use ratatui::crossterm::event::{
        KeyCode, KeyEvent, KeyModifiers, MouseButton, MouseEvent, MouseEventKind,
    };
    let mut app = workspace_fixture();
    app.focus = 1;
    let member_id = app.conversation_member_id().unwrap();
    app.kept_replies.clear_for_switch(Some(member_id.clone()));
    app.kept_replies.publish(
        &member_id,
        vec![KeptReplySummary {
            member_id: member_id.clone(),
            key: "rsp_17".into(),
            source: Source::Terminal,
            at_ms: 3_600_000,
            excerpt: "Answer 17".into(),
        }],
    );
    app.kept_replies.focus();
    draw(&app, 160, 36);
    let initial = app.pane_output_plan().unwrap();
    app.apply_answer_read(&initial, Observation::Observed(page(18, 20, Some(18))));
    draw(&app, 160, 36);
    assert_eq!(
        app.kept_replies_key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE)),
        Some(app::Effect::None)
    );
    let older = app.pane_output_plan().unwrap();
    assert_eq!(
        older.before,
        Some(crate::board::recent_responses::Cursor::Recent(18))
    );
    let mut held = (*page(17, 20, None)).clone();
    held.items[0].response_id = Some("rsp_17".into());
    app.apply_answer_read(&older, Observation::Observed(Arc::new(held)));
    draw(&app, 160, 36);
    assert_eq!(app.advance_kept_jump(), Some(app::Effect::None));
    assert!(!app.kept_replies.focused);
    let mut terminal = Terminal::new(TestBackend::new(160, 36)).unwrap();
    terminal
        .draw(|frame| crate::board::view::render(frame, &app))
        .unwrap();
    assert!(app.kept_replies.collapsed);
    let state = app.conversation.borrow();
    let session = &state.sessions[state.active.as_ref().unwrap()];
    let original = &session.rendered.as_ref().unwrap().originals["rsp_17"];
    assert_eq!(app.scrolls.offset(Pane::Replies), original.start);
    let area = state.response_area.unwrap();
    let selection = app.look().role(Role::Selection);
    assert!((area.y..area.y + original.len() as u16).all(|y| {
        (area.x..area.right()).all(|x| {
            let cell = &terminal.backend().buffer()[(x, y)];
            let reversed = cell.modifier.contains(ratatui::style::Modifier::REVERSED);
            selection
                .bg
                .map_or(reversed, |background| cell.bg == background && !reversed)
        })
    }));
    drop(state);
    assert!(app.pane_output_plan().is_none());

    let enter = KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE);
    assert_eq!(app.key(enter), app::Effect::None);
    assert!(!app.kept_replies.collapsed);
    assert!(app.kept_replies.focused);
    assert_eq!(app.key(enter), app::Effect::None);
    terminal
        .draw(|frame| crate::board::view::render(frame, &app))
        .unwrap();
    let hit = app.kept_replies.collapsed_hit.get().unwrap();
    let mouse = MouseEvent {
        kind: MouseEventKind::Down(MouseButton::Left),
        column: hit.x,
        row: hit.y,
        modifiers: KeyModifiers::NONE,
    };
    assert_eq!(
        app.mouse(mouse, std::time::Instant::now()),
        app::Effect::None
    );
    assert!(!app.kept_replies.collapsed);
    assert!(app.kept_replies.focused);
}

#[test]
fn arriving_talk_form_releases_the_kept_reply_jump_anchor() {
    use crate::board::{
        app::workspace::tests::provider_form_fixture,
        kept_replies::{KeptReplySummary, Source},
    };
    use ratatui::crossterm::event::{KeyCode, KeyEvent, KeyModifiers};

    let _no_commands = crate::runner::forbid_commands();
    let mut app = workspace_fixture();
    app.focus = 1;
    let member_id = app.conversation_member_id().unwrap();
    let key = "rsp_19";
    app.kept_replies.clear_for_switch(Some(member_id.clone()));
    app.kept_replies.publish(
        &member_id,
        vec![KeptReplySummary {
            member_id: member_id.clone(),
            key: key.into(),
            source: Source::Terminal,
            at_ms: 3_600_000,
            excerpt: "Answer 19".into(),
        }],
    );
    app.kept_replies.focus();
    draw(&app, 160, 36);
    let read = app.pane_output_plan().unwrap();
    let mut held = (*page(17, 20, None)).clone();
    held.items[2].response_id = Some(key.into());
    app.apply_answer_read(&read, Observation::Observed(Arc::new(held)));
    draw(&app, 160, 36);
    assert_eq!(
        app.kept_replies_key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE)),
        Some(app::Effect::None)
    );
    draw(&app, 160, 36);
    assert!(
        app.conversation.borrow().sessions[&read.key]
            .kept_anchor
            .is_some()
    );
    assert!(app.scrolls.offset(Pane::Replies) > 0);

    let mut incoming = workspace_fixture().view.take().unwrap();
    incoming.home.as_mut().unwrap().workspace.forms = Some(provider_form_fixture());
    let mut snapshot = app::tests::snapshot(crate::board::ALL, json!([]));
    snapshot.tabs.push(crate::board::ALL.into());
    snapshot.view = Ok(incoming);
    app.apply(snapshot);

    assert_eq!(app.scrolls.offset(Pane::Replies), 0);
    assert!(
        app.conversation.borrow().sessions[&read.key]
            .kept_anchor
            .is_none()
    );

    let mut terminal = Terminal::new(TestBackend::new(160, 36)).unwrap();
    terminal
        .draw(|frame| crate::board::view::render(frame, &app))
        .unwrap();
    let text = terminal
        .backend()
        .buffer()
        .content
        .iter()
        .map(|cell| cell.symbol())
        .collect::<String>();
    assert!(text.contains("◆ Question form"), "{text}");
}

#[test]
fn missing_kept_reply_original_falls_back_to_inline() {
    use crate::board::kept_replies::{KeptReplyDetail, KeptReplySummary, Source};
    use ratatui::crossterm::event::{KeyCode, KeyEvent, KeyModifiers};
    let mut app = workspace_fixture();
    app.focus = 1;
    let member_id = app.conversation_member_id().unwrap();
    let item = KeptReplySummary {
        member_id: member_id.clone(),
        key: "req_missing".into(),
        source: Source::Passthrough,
        at_ms: 3_600_000,
        excerpt: "Saved output".into(),
    };
    app.kept_replies.clear_for_switch(Some(member_id.clone()));
    app.kept_replies.publish(&member_id, vec![item.clone()]);
    app.kept_replies.focus();
    draw(&app, 160, 36);
    let read = app.pane_output_plan().unwrap();
    app.apply_answer_read(&read, Observation::Observed(page(18, 20, None)));
    draw(&app, 160, 36);
    assert_eq!(
        app.kept_replies_key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE)),
        Some(app::Effect::Act(app::Request::KeptShow {
            member_id: member_id.clone(),
            key: item.key.clone(),
        }))
    );
    app.finished_kept_show(
        &member_id,
        Ok(KeptReplyDetail {
            key: item.key,
            member_id: member_id.clone(),
            source: item.source,
            at_ms: item.at_ms,
            text: "Saved output with its full body.".into(),
            truncated: false,
        }),
    );
    let text = draw(&app, 160, 36);
    assert!(text.contains("Saved output with its full body."), "{text}");
    assert_eq!(
        app.shown_notice(),
        Some("Original message not found in loaded history. Showing kept reply.")
    );
    assert!(app.pane_output_plan().is_none());
}

#[test]
fn upward_page_demand_uses_the_same_lane_and_prepend_preserves_the_reading_anchor() {
    crate::status::with_now_ms(12_000_000, || {
        let app = workspace_fixture();
        draw(&app, 100, 24);
        let initial = app.pane_output_plan().unwrap();
        assert!(initial.before.is_none());
        app.apply_answer_read(&initial, Observation::Observed(page(50, 100, Some(50))));
        draw(&app, 100, 24);
        assert!(app.pane_output_plan().is_none(), "no eager older read");
        let start = {
            let state = app.conversation.borrow();
            state.sessions[state.active.as_ref().unwrap()]
                .rendered
                .as_ref()
                .unwrap()
                .pane_start
                .unwrap()
        };
        app.scrolls.restore([(Pane::Replies, start + 1)]);
        app.scroll_pane(Pane::Replies, Step::Lines(-1));
        let older = app
            .pane_output_plan()
            .expect("deliberate upward boundary crossing");
        assert_eq!(
            older.before,
            Some(crate::board::recent_responses::Cursor::Recent(50))
        );
        let before = {
            let state = app.conversation.borrow();
            state.sessions[state.active.as_ref().unwrap()]
                .rendered
                .as_ref()
                .unwrap()
                .mapped
                .lines[start]
                .to_string()
        };
        app.apply_answer_read(&older, Observation::Observed(page(0, 100, None)));
        draw(&app, 100, 24);
        let state = app.conversation.borrow();
        let session = &state.sessions[state.active.as_ref().unwrap()];
        assert!(!session.follow);
        let rendered = session.rendered.as_ref().unwrap();
        assert_eq!(
            rendered.mapped.lines[app.scrolls.offset(Pane::Replies)].to_string(),
            before
        );
        assert!(
            rendered.mapped.lines[app.scrolls.offset(Pane::Replies) + 1]
                .to_string()
                .contains("Answer 50"),
            "identical name/age headers must keep the original answer beneath the reader"
        );
        assert!(
            rendered
                .mapped
                .lines
                .iter()
                .any(|line| line.to_string().contains("Answer 0"))
        );
        for (index, line) in rendered.mapped.lines.iter().enumerate() {
            if line.to_string().contains("Answer 0") {
                assert!(session.response_key_at(index).is_none());
            }
        }
        drop(state);
        assert!(app.pane_output_plan().is_none());
        // Re-delivering a consumed cursor cannot append the page a second time.
        app.apply_answer_read(&older, Observation::Observed(page(0, 100, None)));
        let state = app.conversation.borrow();
        let Observation::Observed(held) =
            &state.sessions[state.active.as_ref().unwrap()].pane_output
        else {
            panic!()
        };
        assert_eq!(held.len(), 100);
    });
}

#[test]
fn failed_older_page_keeps_answers_and_cursor_without_an_automatic_retry() {
    let app = workspace_fixture();
    draw(&app, 100, 24);
    let initial = app.pane_output_plan().unwrap();
    let held = page(50, 100, Some(50));
    app.apply_answer_read(&initial, Observation::Observed(Arc::clone(&held)));
    draw(&app, 100, 24);
    app.scroll_pane(Pane::Replies, Step::Top);
    let read = app.pane_output_plan().unwrap();
    app.apply_answer_read(&read, Observation::Unavailable);
    draw(&app, 100, 24);
    assert!(app.pane_output_plan().is_none());
    app.conversation.borrow_mut().refresh_pane_output();
    let latest = app.pane_output_plan().unwrap();
    app.apply_answer_read(&latest, Observation::Observed(Arc::clone(&held)));
    assert!(app.pane_output_plan().is_none());
    {
        let state = app.conversation.borrow();
        let session = &state.sessions[state.active.as_ref().unwrap()];
        let Observation::Observed(after) = &session.pane_output else {
            panic!()
        };
        assert!(Arc::ptr_eq(after, &held));
        assert!(
            session.pane_failure == Some(AnswerFailure::Older),
            "a successful latest read did not retry the failed older cursor"
        );
        assert!(
            session
                .rendered
                .as_ref()
                .unwrap()
                .mapped
                .lines
                .iter()
                .any(|line| line.to_string().contains("✕ older answers unavailable"))
        );
        assert_eq!(
            session.rendered.as_ref().unwrap().mapped.lines[0].to_string(),
            " ✕ older answers unavailable · scroll up to retry"
        );
    }
    app.scroll_pane(Pane::Replies, Step::Top);
    assert_eq!(
        app.pane_output_plan().unwrap().before,
        Some(crate::board::recent_responses::Cursor::Recent(50))
    );
}

#[test]
fn a_latest_refresh_that_exhausts_history_consumes_an_older_page_demand() {
    let app = workspace_fixture();
    draw(&app, 100, 24);
    let read = app.pane_output_plan().unwrap();
    app.apply_answer_read(&read, Observation::Observed(page(50, 100, Some(50))));
    draw(&app, 100, 24);
    app.scroll_pane(Pane::Replies, Step::Top);
    app.conversation.borrow_mut().refresh_pane_output();
    let latest = app.pane_output_plan().unwrap();
    assert_eq!(latest.before, None);
    app.apply_answer_read(&latest, Observation::Observed(page(70, 100, None)));
    assert!(
        app.pane_output_plan().is_none(),
        "a spent cursor must not start an automatic read loop"
    );
}

#[test]
fn replaced_cursor_chain_and_sender_reject_late_older_completions() {
    let mut app = workspace_fixture();
    draw(&app, 100, 24);
    let initial = app.pane_output_plan().unwrap();
    app.apply_answer_read(&initial, Observation::Observed(page(50, 100, Some(50))));
    draw(&app, 100, 24);
    app.scroll_pane(Pane::Replies, Step::Top);
    let older = app.pane_output_plan().unwrap();
    app.conversation.borrow_mut().refresh_pane_output();
    let latest = app.pane_output_plan().unwrap();
    let replacement = page(40, 100, Some(40));
    app.apply_answer_read(&latest, Observation::Observed(Arc::clone(&replacement)));
    app.apply_answer_read(&older, Observation::Observed(page(0, 100, None)));
    {
        let state = app.conversation.borrow();
        let Observation::Observed(held) = &state.sessions[&older.key].pane_output else {
            panic!()
        };
        assert!(Arc::ptr_eq(held, &replacement));
    }
    let current = app.pane_output_plan().unwrap();
    app.view.as_mut().unwrap().me_id = Some("different-person-uuid".into());
    app.apply_answer_read(&current, Observation::Observed(page(0, 100, None)));
    let state = app.conversation.borrow();
    let Observation::Observed(held) = &state.sessions[&older.key].pane_output else {
        panic!()
    };
    assert!(Arc::ptr_eq(held, &replacement));
}

#[test]
fn scrolling_a_live_screen_does_not_request_an_older_chat_page() {
    let mut app = workspace_fixture();
    draw(&app, 100, 24);
    let read = app.pane_output_plan().unwrap();
    app.apply_answer_read(&read, Observation::Observed(page(50, 100, Some(50))));
    draw(&app, 100, 24);
    app.toggle_screen();
    app.scroll_pane(Pane::Replies, Step::Top);
    {
        let state = app.conversation.borrow();
        assert!(!state.sessions[&read.key].older_demand);
    }
    app.toggle_screen();
    assert!(app.pane_output_plan().is_none());
}

#[test]
fn capture_and_coverage_captions_keep_data_and_never_create_request_authority() {
    let mut session = Session {
        transcript_context: transcript::Context {
            enabled: true,
            name: "worker".into(),
            exchanges: transcript::Exchanges::Observed,
            dropped_age: Some("2m ago".into()),
            ..Default::default()
        },
        ..Default::default()
    };
    let mut value = (*page(0, 1, None)).clone();
    value.capture = Some(false);
    value.coverage = Coverage {
        older_dropped: true,
        dropped_through_ms: Some(42),
    };
    value.items[0].truncated = true;
    session.pane_output = Observation::Observed(Arc::new(value.clone()));
    for width in [60, 100, 160] {
        session.prepare(width, Look::default(), &Default::default());
        let rendered = session.rendered.as_ref().unwrap();
        let lines = rendered
            .mapped
            .lines
            .iter()
            .map(Line::to_string)
            .collect::<Vec<_>>();
        assert_eq!(lines[0], " ○ older answers not kept · at or before 2m ago");
        let text = lines
            .join(" ")
            .split_whitespace()
            .collect::<Vec<_>>()
            .join(" ");
        assert!(text.contains("answers are not captured for this agent: run tmt setup"));
        assert!(text.contains("answer truncated · full text in the agent's pane"));
        assert!(
            lines
                .iter()
                .any(|line| line == " ◆ answers are not captured for this agent: run tmt setup")
        );
        assert!(
            lines
                .iter()
                .any(|line| line == "  ! answer truncated · full text in the agent's pane"),
            "truncation belongs inside the answer gutter: {lines:#?}"
        );
        assert!(text.contains("Answer 0"));
        assert!(
            rendered
                .timeline_spans
                .iter()
                .all(|span| span.source.is_none() && span.legacy.is_none())
        );
    }
    value.capture = None;
    value.next_before = Some(1);
    session.pane_output = Observation::Observed(Arc::new(value));
    session.stale = true;
    session.prepare(100, Look::default(), &Default::default());
    let text = session
        .rendered
        .as_ref()
        .unwrap()
        .mapped
        .lines
        .iter()
        .map(Line::to_string)
        .collect::<Vec<_>>()
        .join("\n");
    assert!(!text.contains("older answers not kept"));
    assert!(!text.contains("answers are not captured"));
}

#[test]
fn a_non_explicit_refresh_keeps_the_anchored_answer_read() {
    let mut app = workspace_fixture();
    draw(&app, 100, 24);
    let initial = app.pane_output_plan().unwrap();
    let held = page(0, 1000, None);
    app.apply_answer_read(&initial, Observation::Observed(Arc::clone(&held)));
    draw(&app, 100, 24);
    assert!(app.pane_output_plan().is_none());

    // The Effect::Refresh handler uses this boundary for theme/member/settings
    // updates too. No explicit user refresh action has run.
    app.prepare_snapshot_refresh();
    let latest = app.pane_output_plan().unwrap();
    assert!(
        !latest.rebuild,
        "an ordinary refresh must align at the held newest answer"
    );
    assert_eq!(latest.before, None);
    assert!(Arc::ptr_eq(latest.held.as_ref().unwrap(), &held));
}

#[test]
fn the_explicit_refresh_action_requests_a_bounded_answer_rebuild() {
    let mut app = workspace_fixture();
    draw(&app, 100, 24);
    let initial = app.pane_output_plan().unwrap();
    app.apply_answer_read(&initial, Observation::Observed(page(50, 100, Some(50))));
    draw(&app, 100, 24);
    let effect = app.perform(&crate::action::Action::parse("refresh").unwrap());
    assert_eq!(effect, crate::board::app::Effect::Refresh);
    app.prepare_snapshot_refresh();
    let latest = app.pane_output_plan().unwrap();
    assert!(latest.rebuild);
    assert_eq!(latest.before, None);
}
