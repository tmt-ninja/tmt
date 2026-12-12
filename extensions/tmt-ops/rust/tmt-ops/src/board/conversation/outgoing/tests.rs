use super::*;

fn answer(session: &Session, index: usize) -> Option<&Reply> {
    let request = session.outgoing.get(index)?.request()?;
    session
        .finals
        .iter()
        .find(|reply| reply.key.as_ref().is_some_and(|key| key.request == request))
}
fn transcript(app: &App, identity: &ConversationKey) -> String {
    let mut state = app.conversation.borrow_mut();
    let session = state.sessions.get_mut(identity).unwrap();
    session.prepare(120, app.look(), &app.references);
    session
        .rendered
        .as_ref()
        .unwrap()
        .mapped
        .lines
        .iter()
        .map(ToString::to_string)
        .collect::<Vec<_>>()
        .join("\n")
}
use crate::board::{
    ActionOutcome, BoardEvent,
    app::{Compose, Effect},
    lane,
};
use ratatui::{
    Terminal,
    backend::TestBackend,
    crossterm::event::{KeyCode, KeyEvent, KeyModifiers},
};
use serde_json::json;
use tmt_cli_style::Role;

struct Fake {
    core: crate::core::Core,
    root: std::path::PathBuf,
    calls: std::path::PathBuf,
}
impl Fake {
    fn new(document: serde_json::Value, failure: bool) -> Self {
        let root = std::env::temp_dir().join(format!(
            "ops-chat-feedback-{}",
            crate::id::new_v4().unwrap()
        ));
        std::fs::create_dir_all(&root).unwrap();
        let executable = root.join("tmt");
        let calls = root.join("calls");
        let document = document.to_string().replace('\'', "'\"'\"'");
        crate::test_support::write_ready_executable(
            &executable,
            &format!(
                "#!/bin/sh\nprintf '%s\\0' \"$@\" >> '{}'\nprintf '%s\\n' '{}'\nexit {}\n",
                calls.display(),
                document,
                usize::from(failure)
            ),
        );
        Self {
            core: crate::core::Core::at(executable),
            root,
            calls,
        }
    }
    fn arguments(&self) -> Vec<String> {
        std::fs::read(&self.calls)
            .unwrap()
            .split(|byte| *byte == 0)
            .filter(|arg| !arg.is_empty())
            .map(|arg| String::from_utf8(arg.to_vec()).unwrap())
            .collect()
    }
}
impl Drop for Fake {
    fn drop(&mut self) {
        std::fs::remove_dir_all(&self.root).unwrap();
    }
}

fn fixture() -> App {
    let mut app = crate::board::app::tests::crew(Default::default());
    app.view.as_mut().unwrap().me = Some("Ben".into());
    app.view.as_mut().unwrap().me_id = Some("ben-id".into());
    app
}
fn begin(app: &mut App, text: &str) -> (Ticket, crate::board::app::Request) {
    app.perform(&crate::action::Action::parse("talk").unwrap());
    assert!(matches!(
        app.input.as_ref().unwrap().compose,
        Compose::Talk { .. }
    ));
    assert_eq!(app.paste(text), Effect::None);
    let Effect::Act(request) = app.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE)) else {
        panic!("expected explicit send");
    };
    let ticket = app.outgoing_ticket(&request).unwrap();
    app.in_flight += 1;
    assert!(app.reload_blocked());
    (ticket, request)
}
fn ordinary_request(app: &App, request: Request) -> Request {
    match request {
        Request::Chat { name, text, .. } => Request::Talk {
            me: app.view.as_ref().unwrap().me.clone().unwrap(),
            squad: "product".into(),
            to: name,
            text,
        },
        request => request,
    }
}
fn send(app: &mut App, fake: &Fake, text: &str) -> Completed {
    let (ticket, request) = begin(app, text);
    // These tests isolate ordinary request feedback. Plain chat's mode selection
    // and durable API send are covered by send::chat's public-port tests.
    let request = ordinary_request(app, request);
    let BoardEvent::Acted {
        outcome: Ok(ActionOutcome::Send(completed)),
        sends: true,
        ..
    } = lane::run(&fake.core, None, lane::Job::Send { request, ticket })
    else {
        panic!("expected typed send feedback");
    };
    *completed
}
fn finish(app: &mut App, completed: Completed) {
    app.in_flight = app.in_flight.saturating_sub(1);
    app.finished_send(completed);
}

#[test]
fn talk_only_blocks_the_same_recipient_and_settles_each_draft_by_ticket() {
    let mut app = fixture();
    let choose = |app: &mut App, member: &str| {
        app.selected = app
            .rows()
            .iter()
            .position(|(_, row)| row["id"] == member)
            .unwrap();
    };
    choose(&mut app, "auth-fix");
    app.in_flight = 1; // An unrelated worker job.
    let (first, _) = begin(&mut app, "first draft");
    app.paste("held duplicate");
    assert_eq!(
        app.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE)),
        Effect::None
    );
    assert_eq!(app.input.as_ref().unwrap().text.as_str(), "held duplicate");
    app.key(KeyEvent::new(KeyCode::Esc, KeyModifiers::NONE));
    choose(&mut app, "docs");
    let (second, _) = begin(&mut app, "second draft");
    assert_ne!(first.key.1, second.key.1);

    // Resolve the other member first. Refusal restores that draft while the first
    // remains pending, and a later acceptance cannot remove the newer first draft.
    finish(
        &mut app,
        Completed {
            ticket: Some(second),
            outcome: Err(SquadError::new("TEST", "refused")),
            what: "Message".into(),
            to: "docs".into(),
        },
    );
    assert_eq!(app.input.as_ref().unwrap().text.as_str(), "second draft");
    assert!(app.outgoing_pending_to("auth-fix"));
    assert!(!app.outgoing_pending_to("docs"));
    finish(
        &mut app,
        Completed {
            ticket: Some(first),
            outcome: Ok(Accepted {
                request: "accepted".into(),
                disposition: Disposition::Queued,
                message_state: None,
                can_send_now: false,
                working: false,
                passthrough: false,
                fallback: None,
                warning: None,
            }),
            what: "Message".into(),
            to: "auth-fix".into(),
        },
    );
    assert!(!app.outgoing_pending_to("auth-fix"));
    app.key(KeyEvent::new(KeyCode::Esc, KeyModifiers::NONE));
    choose(&mut app, "auth-fix");
    app.perform(&crate::action::Action::parse("talk").unwrap());
    assert_eq!(app.input.as_ref().unwrap().text.as_str(), "held duplicate");
}

#[test]
fn row_context_reaches_the_worker_and_outgoing_ticket_exactly_once() {
    for action in ["talk", "annotate lead", "annotate member"] {
        let mut app = fixture();
        app.view.as_mut().unwrap().document["squad"]["lead"] =
            json!({"id":"lead-id","name":"Lead"});
        app.selected = app
            .rows()
            .iter()
            .position(|(_, row)| row["id"] == "auth-fix")
            .unwrap();
        assert_eq!(app.selected_row().unwrap()["name"], "auth-fix");
        app.perform(&crate::action::Action::parse(action).unwrap());
        app.paste("  about this row\nkeep the exact comment  ");
        let Effect::Act(request) = app.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE))
        else {
            panic!("{action}: explicit row message");
        };
        let expected = if action == "talk" {
            "  about this row\nkeep the exact comment  "
        } else {
            "[product · auth-fix]   about this row\nkeep the exact comment  "
        };
        let ticket = app.outgoing_ticket(&request).unwrap();
        assert_eq!(ticket.text, expected, "{action}: optimistic body");
        let fake = Fake::new(json!({"requestId":"context-note","status":"queued"}), false);
        let BoardEvent::Acted {
            outcome: Ok(ActionOutcome::Send(completed)),
            ..
        } = lane::run(
            &fake.core,
            None,
            lane::Job::Send {
                request: ordinary_request(&app, request),
                ticket,
            },
        )
        else {
            panic!("{action}: typed send result");
        };
        assert!(completed.outcome.is_ok());
        let args = fake.arguments();
        let recipient = if action == "annotate lead" {
            "Lead"
        } else {
            "auth-fix"
        };
        assert!(
            args.windows(2).any(|pair| pair == [recipient, expected]),
            "{action}: the frozen body reaches only the admitted recipient"
        );
        assert_eq!(
            args.iter().filter(|arg| *arg == expected).count(),
            1,
            "{action}: exact Core message operand"
        );
    }
}

#[test]
fn exact_passage_precedes_the_comment_in_the_delivered_row_message() {
    use crate::board::{response::Selection, row_detail::Target};
    const RAW: &str = "first \"raw\"\n\n漢字 e\u{301}\n";
    const EXPECTED: &str =
        "[product · auth-fix]\n> first \"raw\"\n>\n> 漢字 e\u{301}\n\n  my comment\nnext  ";
    for action in ["talk", "annotate lead", "annotate member"] {
        let mut app = fixture();
        let view = app.view.as_mut().unwrap();
        view.document["squad"]["lead"] = json!({"id":"lead-id","name":"Lead"});
        view.replies =
            vec![json!({"recipientId":"auth-fix","requestId":"raw-source","response":RAW})];
        app.selected = app
            .rows()
            .iter()
            .position(|(_, row)| row["id"] == "auth-fix")
            .unwrap();
        app.perform(&crate::action::Action::parse(action).unwrap());
        let compose = app.input.as_ref().unwrap().compose.clone();
        let target = Target::Row(app.row_target(app.selected).unwrap());
        let reply = app.detail(&target).unwrap().reply.unwrap();
        assert!(reply.acquired && reply.source);
        assert_eq!(reply.body, RAW);
        let mut selection = Selection::new(reply.key.unwrap(), reply.body);
        selection.source.key(
            KeyEvent::new(KeyCode::End, KeyModifiers::CONTROL | KeyModifiers::SHIFT),
            80,
            usize::MAX,
        );
        let mut quote = selection.quote().unwrap();
        assert_eq!(quote.text, RAW);
        assert_eq!(quote.range, 0..RAW.len());
        app.attach_response_quote(target, quote.clone())
            .finish(&mut app);
        quote.text = "first \"raw\"\n\n漢字 e\u{301}".into();
        assert_eq!(
            app.view.as_ref().unwrap().replies[0]["response"].as_str(),
            Some(RAW)
        );
        assert_eq!(
            app.input.as_ref().unwrap().compose,
            compose,
            "attaching a source never retargets the admitted composer"
        );
        assert_eq!(
            app.input
                .as_ref()
                .unwrap()
                .exact_quotes()
                .collect::<Vec<_>>(),
            [quote]
        );
        app.paste("  my comment\nnext  ");
        let Effect::Act(request) = app.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE))
        else {
            panic!("{action}: exact source should remain admissible");
        };
        let ticket = app.outgoing_ticket(&request).unwrap();
        let expected = if action == "talk" {
            EXPECTED.strip_prefix("[product · auth-fix]\n").unwrap()
        } else {
            EXPECTED
        };
        assert_eq!(ticket.text, expected, "{action}: exact optimistic body");
        let fake = Fake::new(json!({"requestId":"quoted-note","status":"queued"}), false);
        let BoardEvent::Acted {
            outcome: Ok(ActionOutcome::Send(completed)),
            ..
        } = lane::run(
            &fake.core,
            None,
            lane::Job::Send {
                request: ordinary_request(&app, request),
                ticket,
            },
        )
        else {
            panic!("{action}: typed send result");
        };
        assert!(completed.outcome.is_ok());
        let args = fake.arguments();
        let recipient = if action == "annotate lead" {
            "Lead"
        } else {
            "auth-fix"
        };
        assert!(
            args.windows(2).any(|pair| pair == [recipient, expected]),
            "{action}: the frozen body reaches only the admitted recipient"
        );
        assert_eq!(
            args.iter().filter(|arg| *arg == expected).count(),
            1,
            "{action}: literal delivered body"
        );
    }
}
fn draw(app: &App) -> String {
    let mut terminal = Terminal::new(TestBackend::new(120, 36)).unwrap();
    terminal
        .draw(|frame| crate::board::conversation::render(frame, app, frame.area()))
        .unwrap();
    terminal
        .backend()
        .buffer()
        .content
        .iter()
        .map(|cell| cell.symbol())
        .collect()
}

#[test]
fn five_dispositions_preserve_delivery_and_never_infer_activity_from_task_state() {
    for (document, label) in [
        (
            json!({"requestId":"sent", "status":"sent"}),
            "✓ sent · auth-fix's activity is not reported",
        ),
        (
            json!({"requestId":"queued", "status":"queued"}),
            "◌ queued · inbox",
        ),
        (
            json!({"requestId":"offline", "offline":true}),
            "○ offline · queued",
        ),
        (
            json!({"requestId":"held", "notification":"held"}),
            "◌ held · digest",
        ),
        (
            json!({"requestId":"uncertain", "deliveryState":"uncertain"}),
            "? unknown · do not resend",
        ),
    ] {
        let fake = Fake::new(document, false);
        let mut app = fixture();
        let completed = send(&mut app, &fake, "exact outgoing text");
        // R1: `sending…` appears only after 400 ms.
        let started = crate::status::now_ms();
        let sending = crate::status::with_now_ms(started + 500, || draw(&app));
        assert!(
            sending.contains("Ben")
                && sending.contains("exact outgoing text")
                && sending.contains("sending")
        );
        assert!(app.input.as_ref().unwrap().text.is_empty());
        finish(&mut app, completed);
        // The visible `sending…` row is kept for 400 ms before the outcome.
        let painted = crate::status::with_now_ms(started + 6_000, || draw(&app));
        assert!(painted.contains(label), "{painted}");
        assert!(painted.contains("working · product · member"), "{painted}");
        assert!(
            !painted.contains("is working"),
            "the row's task state is not a provider observation: {painted}"
        );
        assert!(!painted.contains("read by") && !painted.contains("seen by"));
        assert!(!app.composer.has_drafts());
        let arguments = fake.arguments();
        assert_eq!(
            arguments
                .iter()
                .filter(|arg| arg.as_str() == "talk")
                .count(),
            1
        );
        assert_eq!(arguments.last().unwrap(), "exact outgoing text");
        assert!(app.input.as_ref().unwrap().text.is_empty());
    }
}

fn provider_observation(app: &mut App, phase: crate::board::activity::Phase, since_ms: u64) {
    let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
    snapshot
        .roster
        .members
        .get_mut(crate::board::app::workspace::tests::MEMBER)
        .unwrap()
        .activity = crate::board::activity::ObservedActivity {
        phase,
        since_ms: Some(since_ms),
        last_ms: Some(since_ms),
    };
}

#[test]
fn sent_feedback_uses_provider_time_even_when_request_attention_and_task_disagree() {
    use crate::board::{activity::Phase, app::workspace::tests::MEMBER};
    const SENT: u64 = 1_791_600_000_000;
    crate::status::with_now_ms(SENT, || {
        for (since, expected) in [
            (SENT, "⠹ worker is working · 0:42"),
            (SENT - 180_000, "◌ worker is finishing an earlier turn · 3m"),
        ] {
            let mut app = crate::board::app::workspace::tests::board();
            app.view
                .as_mut()
                .unwrap()
                .home
                .as_mut()
                .unwrap()
                .reduced_motion = true;
            let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
            let membership = snapshot.roster.squads[0]
                .member_states
                .get_mut(MEMBER)
                .unwrap();
            membership.waiting = true;
            membership.state = Some("blocked".into());
            provider_observation(&mut app, Phase::Working, since);
            let fake = Fake::new(json!({"requestId":"provider-time","status":"sent"}), false);
            let completed = send(&mut app, &fake, "one explicit message");
            finish(&mut app, completed);
            let _no_acquisition = crate::runner::forbid_commands();
            let screen = crate::status::with_now_ms(SENT + 42_000, || draw(&app));
            assert!(screen.contains(expected), "{screen}");
            let age = if since == SENT { "42s" } else { "3m" };
            assert!(
                screen.contains(&format!("working {age} · blocked · product")),
                "{screen}"
            );
            assert_eq!(
                app.conversation
                    .borrow()
                    .sessions
                    .values()
                    .next()
                    .unwrap()
                    .outgoing
                    .len(),
                1
            );
        }
    });
}

#[test]
fn observed_completion_then_exact_reply_replaces_feedback_without_another_send() {
    use crate::board::{activity::Phase, app::workspace::tests::MEMBER};
    const SENT: u64 = 1_791_600_000_000;
    crate::status::with_now_ms(SENT, || {
        let mut app = crate::board::app::workspace::tests::board();
        app.view
            .as_mut()
            .unwrap()
            .home
            .as_mut()
            .unwrap()
            .reduced_motion = true;
        provider_observation(&mut app, Phase::Working, SENT);
        let fake = Fake::new(
            json!({"requestId":"provider-completion","status":"sent"}),
            false,
        );
        let completed = send(&mut app, &fake, "one explicit message");
        finish(&mut app, completed);
        assert!(
            crate::status::with_now_ms(SENT + 42_000, || draw(&app))
                .contains("⠹ worker is working · 0:42")
        );
        provider_observation(&mut app, Phase::Idle, SENT + 60_000);
        let _no_acquisition = crate::runner::forbid_commands();
        assert!(
            crate::status::with_now_ms(SENT + 180_000, || draw(&app))
                .contains("✓ worker finished without replying · 2m ago")
        );
        app.view.as_mut().unwrap().replies.push(json!({
            "recipientId":MEMBER,"requestId":"provider-completion", "response":"Exact acquired reply"
        }));
        let screen = crate::status::with_now_ms(SENT + 181_000, || draw(&app));
        assert!(screen.contains("Exact acquired reply"), "{screen}");
        assert!(
            !screen.contains("finished without replying") && !screen.contains("is working"),
            "{screen}"
        );
        let state = app.conversation.borrow();
        let session = state.sessions.values().next().unwrap();
        assert_eq!(session.outgoing.len(), 1);
        let key = answer(session, 0).as_ref().unwrap().key.as_ref().unwrap();
        assert_eq!(key.request, "provider-completion");
        assert_eq!(
            answer(session, 0).as_ref().unwrap().body,
            "Exact acquired reply"
        );
        assert_eq!(
            fake.arguments()
                .iter()
                .filter(|argument| argument.as_str() == "talk")
                .count(),
            1
        );
    });
}

#[test]
fn refusal_retains_the_draft_but_an_error_with_a_request_cannot_offer_resend() {
    for request in [None, Some("accepted-error")] {
        let mut error = json!({"error":{"code":"DELIVERY_FAILED", "message":"Transport stopped."}});
        if let Some(request) = request {
            error["requestId"] = json!(request);
        }
        let fake = Fake::new(error, true);
        let mut app = fixture();
        let completed = send(&mut app, &fake, "kept unless accepted");
        assert_eq!(
            completed.outcome.as_ref().unwrap_err().request.as_deref(),
            request
        );
        finish(&mut app, completed);
        let painted = draw(&app);
        if request.is_some() {
            assert!(app.input.as_ref().unwrap().text.is_empty());
            assert!(painted.contains("? unknown · do not resend"), "{painted}");
        } else {
            assert_eq!(app.input.as_ref().unwrap().text, "kept unless accepted");
            assert!(painted.contains("draft kept"), "{painted}");
        }
        assert_eq!(
            fake.arguments()
                .iter()
                .filter(|arg| arg.as_str() == "talk")
                .count(),
            1
        );
    }
}

#[test]
fn completion_uses_the_frozen_sequence_and_uuid_pair_across_selection_sender_and_rename() {
    let fake = Fake::new(json!({"requestId":"first", "status":"sent"}), false);
    let mut app = fixture();
    let first = send(&mut app, &fake, "alpha text");
    let first_identity = first.ticket.as_ref().unwrap().key.clone();
    app.key(KeyEvent::new(KeyCode::Esc, KeyModifiers::NONE));
    app.selected = 1;
    app.view.as_mut().unwrap().me_id = Some("another-sender".into());
    app.view.as_mut().unwrap().me = Some("Other".into());
    finish(&mut app, first.clone());
    assert!(!draw(&app).contains("alpha text"));
    app.view.as_mut().unwrap().me_id = Some(first_identity.0.clone());
    app.view.as_mut().unwrap().me = Some("Ben".into());
    app.selected = 0;
    app.view.as_mut().unwrap().document["sections"][0]["rows"][0]["name"] = json!("renamed");
    assert!(draw(&app).contains("alpha text"));
    app.selected = 1;
    let second = send(&mut app, &fake, "beta text");
    app.finished_send(first);
    assert!(
        app.composer.has_drafts(),
        "duplicate old feedback cannot clear the new draft"
    );
    finish(&mut app, second);
    assert!(draw(&app).contains("beta text") && !draw(&app).contains("alpha text"));
    app.selected = 0;
    assert!(draw(&app).contains("alpha text") && !draw(&app).contains("beta text"));
}

#[test]
fn only_exact_request_and_originator_bodies_attach_even_when_another_reply_is_latest() {
    let fake = Fake::new(json!({"requestId":"accepted", "status":"sent"}), false);
    let mut app = fixture();
    let completed = send(&mut app, &fake, "question");
    finish(&mut app, completed);
    app.view.as_mut().unwrap().replies = vec![
        json!({"recipientId":"auth-fix", "requestId":"wrong", "response":"unrelated body", "submittedAtMs":200}),
    ];
    assert!(draw(&app).contains("unrelated body"));
    assert!(
        answer(
            app.conversation.borrow().sessions.values().next().unwrap(),
            0
        )
        .is_none(),
        "another request's final is visible history, never attached to this local turn"
    );
    app.view.as_mut().unwrap().replies.push(json!({"recipientId":"auth-fix", "requestId":"accepted", "response":"correlated answer", "submittedAtMs":100}));
    let painted = draw(&app);
    assert!(painted.contains("auth-fix") && painted.contains("correlated answer"));
    assert!(painted.contains("unrelated body"));
    assert_eq!(
        answer(
            app.conversation.borrow().sessions.values().next().unwrap(),
            0
        )
        .as_ref()
        .unwrap()
        .body,
        "correlated answer"
    );
    app.view.as_mut().unwrap().me_id = Some("different-sender".into());
    // A new actor's snapshot has its own originator results page.
    app.view.as_mut().unwrap().replies.clear();
    assert!(!draw(&app).contains("correlated answer"));
}

#[test]
fn outgoing_retention_is_bounded_and_keeps_follow_without_a_transcript_store() {
    let fake = Fake::new(json!({"requestId":"r", "status":"queued"}), false);
    let mut app = fixture();
    for index in 0..20 {
        if app.input.is_some() {
            app.key(KeyEvent::new(KeyCode::Esc, KeyModifiers::NONE));
        }
        let completed = send(&mut app, &fake, &format!("message {index}"));
        finish(&mut app, completed);
    }
    let state = app.conversation.borrow();
    let session = state.sessions.values().next().unwrap();
    assert_eq!(
        session.outgoing.len(),
        20,
        "no send is dropped below the cap"
    );
    assert!(session.outgoing.iter().map(Entry::bytes).sum::<usize>() <= MAX_BYTES);
    assert!(session.follow);
    drop(state);
    drop(app);
    assert!(fixture().conversation.borrow().sessions.is_empty());
}

#[test]
fn turns_have_distinct_roles_tight_status_and_short_notice_without_request_ids() {
    let fake = Fake::new(
        json!({"requestId":"req-private-display-id", "status":"sent"}),
        false,
    );
    let mut app = fixture();
    let completed = send(&mut app, &fake, "literal auth-fix · now");
    finish(&mut app, completed);
    assert_eq!(app.notice.as_deref(), Some("Sent to auth-fix"));
    // Past the evidence grace period an agent without activity says so.
    crate::status::with_now_ms(crate::status::now_ms() + 6_000, || draw(&app));
    {
        let state = app.conversation.borrow();
        let lines = &state
            .sessions
            .values()
            .next()
            .unwrap()
            .rendered
            .as_ref()
            .unwrap()
            .mapped
            .lines;
        assert_eq!(
            lines[2].to_string().trim_start_matches("  ").to_owned(),
            "✓ sent · auth-fix's activity is not reported"
        );
        assert!(
            lines[2].spans.iter().any(|span| span.content.contains('✓')
                && span.style.fg == app.look().role(Role::Working).fg)
        );
    }
    app.view.as_mut().unwrap().replies = vec![json!({
        "recipientId":"auth-fix", "requestId":"req-private-display-id", "response":"answer body"
    })];
    let shown = draw(&app);
    assert!(!shown.contains("req-private-display-id"));
    assert!(!shown.contains("– · –"));
    let state = app.conversation.borrow();
    let session = state.sessions.values().next().unwrap();
    let rendered = session.rendered.as_ref().unwrap();
    let lines = &rendered.mapped.lines;
    let text: Vec<_> = lines.iter().map(ToString::to_string).collect();
    assert!(text[0].contains("Ben → auth-fix"), "{text:?}");
    assert_eq!(text[1], "  literal auth-fix · now");
    assert_eq!(text[2], "");
    assert!(
        text[3].contains("auth-fix")
            && text[3].contains("→")
            && text[3].contains("Ben")
            && !text[3].contains("ago")
            && !text[3].contains('—'),
        "unknown settled time is not invented: {text:?}"
    );
    assert_eq!(text[4], "  answer body");
    assert!(
        lines[0]
            .spans
            .iter()
            .any(|span| span.content.contains("Ben")
                && span.style.fg == app.look().role(Role::Accent).fg)
    );
    assert!(
        lines[3]
            .spans
            .iter()
            .any(|span| span.content.contains("auth-fix")
                && span.style.fg == app.look().role(Role::Text).fg)
    );
    assert!(session.rendered.as_ref().unwrap().feedback.is_empty());
    assert_ne!(
        lines[1].style,
        app.look().role(Role::Accent),
        "dynamic text has no authored turn role"
    );
    assert_eq!(
        crate::board::glyph_guard::glyph_error(&text.join("\n")),
        None
    );
}

#[test]
fn every_correlated_reply_has_one_blank_before_the_next_turn_after_source_repaint() {
    let mut app = fixture();
    for index in 0..3 {
        let request = format!("req-turn-{index}");
        let fake = Fake::new(json!({"requestId":request,"status":"sent"}), false);
        let completed = send(&mut app, &fake, &format!("message {index}"));
        finish(&mut app, completed);
        app.view.as_mut().unwrap().replies = vec![json!({
            "recipientId":"auth-fix","requestId":request,"response":format!("reply {index}")
        })];
        draw(&app);
    }
    for repaint in [false, true] {
        if repaint {
            for session in app.conversation.borrow_mut().sessions.values_mut() {
                session.rendered = None;
            }
        }
        draw(&app);
        let state = app.conversation.borrow();
        let session = state.sessions.values().next().unwrap();
        let rendered = session.rendered.as_ref().unwrap();
        let lines: Vec<_> = rendered
            .mapped
            .lines
            .iter()
            .map(ToString::to_string)
            .collect();
        for index in 0..3 {
            let message = lines
                .iter()
                .position(|line| line.trim_start_matches("  ") == format!("message {index}"))
                .unwrap();
            assert_eq!(lines[message + 1], "", "{lines:?}");
            assert_eq!(
                lines[message + 3].trim_start_matches("  "),
                format!("reply {index}"),
                "the correlated reply immediately replaces feedback: {lines:?}"
            );
            let reply = lines
                .iter()
                .position(|line| line.trim() == format!("reply {index}"))
                .unwrap();
            assert!(
                lines[reply - 1].contains("auth-fix") && lines[reply - 1].contains('→'),
                "{lines:?}"
            );
            if index < 2 {
                assert_eq!(lines[reply + 1], "", "one blank between turns: {lines:?}");
                assert!(lines[reply + 2].contains("Ben → auth-fix"), "{lines:?}");
            }
        }
    }
}

#[test]
fn a_replied_outgoing_body_renders_in_full_beside_its_reply_and_the_next_turn() {
    let mut app = fixture();
    let message = (0..16)
        .map(|n| format!("outgoing line {n}"))
        .collect::<Vec<_>>()
        .join("\n");
    let fake = Fake::new(json!({"requestId":"long-turn","status":"sent"}), false);
    let completed = send(&mut app, &fake, &message);
    finish(&mut app, completed);
    app.view.as_mut().unwrap().replies = vec![json!({
        "recipientId":"auth-fix","requestId":"long-turn","response":"Exact final remains visible"
    })];
    draw(&app);
    let next = Fake::new(json!({"requestId":"next-turn","status":"sent"}), false);
    let completed = send(&mut app, &next, "Next turn remains visible");
    finish(&mut app, completed);
    let shown = draw(&app);
    assert!(!shown.contains("more lines"), "{shown}");
    assert!(shown.contains("outgoing line 15"), "{shown}");
    assert!(shown.contains("Exact final remains visible"), "{shown}");
    assert!(shown.contains("Next turn remains visible"), "{shown}");
    let state = app.conversation.borrow();
    let session = state.sessions.values().next().unwrap();
    assert!(answer(session, 0).is_some());
    assert!(answer(session, 1).is_none());
}

#[test]
fn delivery_and_acquired_agent_freshness_remain_independent_after_failed_reads() {
    use crate::board::workspace::OpsObservation;
    const SENT: u64 = 1_791_600_000_000;
    crate::status::with_now_ms(SENT, || {
        for source in [
            "roster",
            "squad",
            "membership",
            "read-error",
            "read-age",
            "document",
        ] {
            let mut app = crate::board::app::workspace::tests::board();
            let view = app.view.as_mut().unwrap();
            view.look.depth = tmt_cli_style::Depth::None;
            view.home.as_mut().unwrap().workspace.squad_looks.clear();
            provider_observation(&mut app, crate::board::activity::Phase::Working, SENT);
            let fake = Fake::new(json!({"requestId":"req-freshness","status":"sent"}), false);
            let completed = send(&mut app, &fake, "one explicit message");
            finish(&mut app, completed);
            let _no_acquisition = crate::runner::forbid_commands();
            let first = board_frame(&app, 148, 51);
            assert!(
                first.contains("⠹ worker is working · 0:00"),
                "{source}: {first}"
            );
            assert_eq!(feedback_marks(&app, SENT).len(), 1);
            match source {
                "roster" => {
                    app.view
                        .as_mut()
                        .unwrap()
                        .home
                        .as_mut()
                        .unwrap()
                        .workspace
                        .roster
                        .observation = OpsObservation::Stale
                }
                "squad" => {
                    app.view
                        .as_mut()
                        .unwrap()
                        .home
                        .as_mut()
                        .unwrap()
                        .workspace
                        .roster
                        .squads[0]
                        .observation = OpsObservation::Partial
                }
                "membership" => {
                    app.view
                        .as_mut()
                        .unwrap()
                        .home
                        .as_mut()
                        .unwrap()
                        .workspace
                        .roster
                        .membership_complete = false
                }
                "read-error" => app.error = Some("retained after failed read".into()),
                "read-age" => {
                    app.view
                        .as_mut()
                        .unwrap()
                        .home
                        .as_mut()
                        .unwrap()
                        .workspace
                        .read_at =
                        Some(std::time::Instant::now() - std::time::Duration::from_secs(3600))
                }
                "document" => app.view.as_mut().unwrap().document["partial"] = json!(true),
                _ => unreachable!(),
            }
            let screen = crate::status::with_now_ms(crate::status::now_ms() + 6_000, || {
                board_frame(&app, 148, 51)
            });
            assert!(
                screen.contains("worker's activity is not reported"),
                "{source}: {screen}"
            );
            assert!(!screen.contains("worker is working"), "{source}: {screen}");
            assert!(feedback_marks(&app, SENT).is_empty());
            assert_eq!(outgoing_feedback_wait(&app, SENT), None);
            let state = app.conversation.borrow();
            let session = state.sessions.values().next().unwrap();
            assert!(
                session.outgoing[0].status().to_string()
                    == "✓ sent · worker's activity is not reported",
                "{source}: missing provider evidence stays unknown: {}",
                screen
            );
            assert!(
                matches!(
                    &session.outgoing.front().unwrap().outcome,
                    Some(Ok(Accepted {
                        disposition: Disposition::Sent,
                        ..
                    }))
                ),
                "{source}: delivery stays the typed acceptance fact"
            );
            assert_eq!(session.outgoing.len(), 1, "a failed read never resends");
        }
    });
}

#[test]
fn outgoing_byte_budget_evicts_old_turns_and_late_completion_keeps_new_edits() {
    let mut app = fixture();
    let payload = "x".repeat(crate::board::app::MESSAGE_LIMIT);
    let mut oldest = None;
    for _ in 0..6 {
        if app.input.is_some() {
            app.key(KeyEvent::new(KeyCode::Esc, KeyModifiers::NONE));
        }
        app.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE));
        app.paste(&payload);
        let Effect::Act(request) = app.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE))
        else {
            panic!("expected explicit send");
        };
        let ticket = app.outgoing_ticket(&request).unwrap();
        assert_eq!(ticket.text, payload);
        assert_eq!(ticket.text.len(), crate::board::app::MESSAGE_LIMIT);
        let completed = Completed {
            ticket: Some(ticket),
            outcome: Ok(Accepted {
                request: format!("budget-request-{}", app.conversation.borrow().sequence),
                disposition: Disposition::Queued,
                passthrough: false,
                message_state: None,
                can_send_now: false,
                working: false,
                fallback: None,
                warning: None,
            }),
            what: "Message".into(),
            to: "worker".into(),
        };
        oldest.get_or_insert_with(|| completed.clone());
        finish(&mut app, completed);
    }
    let old = oldest.unwrap();
    let state = app.conversation.borrow();
    let ticket = old.ticket.as_ref().unwrap();
    let session = &state.sessions[&(Some(ticket.key.0.clone()), ticket.key.1.clone())];
    assert_eq!(
        session.outgoing.len(),
        MAX_BYTES / crate::board::app::MESSAGE_LIMIT
    );
    assert_eq!(
        session.outgoing.iter().map(Entry::bytes).sum::<usize>(),
        MAX_BYTES
    );
    assert!(
        session
            .outgoing
            .iter()
            .all(|entry| entry.ticket.sequence > old.ticket.as_ref().unwrap().sequence)
    );
    drop(state);
    app.paste("newer draft must survive");
    let notice = app.notice.clone();
    app.finished_send(old);
    assert_eq!(
        app.input.as_ref().unwrap().text.as_str(),
        "newer draft must survive"
    );
    assert_eq!(app.notice, notice);
}

#[test]
fn outgoing_preserves_exact_effect_bytes_without_painting_terminal_controls() {
    let fake = Fake::new(
        json!({"requestId":"controls-request", "status":"queued"}),
        false,
    );
    let mut app = fixture();
    let text = "You · now\nalpha · now\nraw\u{1b}[2J\u{7} 漢字 e\u{301}";
    let delivered = text.to_owned();
    let completed = send(&mut app, &fake, text);
    assert!(
        fake.arguments()
            .iter()
            .any(|argument| argument == &delivered)
    );
    let state = app.conversation.borrow();
    let ticket = completed.ticket.as_ref().unwrap();
    let session = &state.sessions[&(Some(ticket.key.0.clone()), ticket.key.1.clone())];
    assert_eq!(session.outgoing.back().unwrap().ticket.text, delivered);
    drop(state);
    finish(&mut app, completed);
    let painted = draw(&app);
    assert!(
        painted.contains('漢') && painted.contains('字'),
        "{painted:?}"
    );
    assert!(!painted.contains("delivered"));
    assert!(!painted.contains('\u{1b}') && !painted.contains('\u{7}'));
    assert!(painted.contains("queued · inbox"));
}

#[test]
fn a_new_incoming_question_does_not_discard_an_unsettled_send() {
    let mut app = fixture();
    app.perform(&crate::action::Action::parse("talk").unwrap());
    app.paste("in flight");
    let Effect::Act(request) = app.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE)) else {
        panic!("send");
    };
    let ticket = app.outgoing_ticket(&request).unwrap();
    let identity = (Some(ticket.key.0.clone()), ticket.key.1.clone());
    let incoming = Reply {
        from: "auth-fix".into(),
        age: "now".into(),
        at_ms: None,
        body: "New exact question".into(),
        key: Some(crate::board::home_leads::MessageKey {
            sender: ticket.key.0.clone(),
            lead: ticket.key.1.clone(),
            squad: "product".into(),
            request: "incoming".into(),
            kind: crate::board::home_leads::Kind::Question,
        }),
        acquired: true,
        source: false,
    };
    app.conversation
        .borrow_mut()
        .sessions
        .get_mut(&identity)
        .unwrap()
        .update(Some(incoming.clone()));
    app.finished_send(Completed {
        ticket: Some(ticket),
        outcome: Ok(Accepted {
            request: "sent".into(),
            disposition: Disposition::Queued,
            passthrough: false,
            message_state: None,
            can_send_now: false,
            working: false,
            fallback: None,
            warning: None,
        }),
        what: "Message".into(),
        to: "auth-fix".into(),
    });
    assert!(!app.composer.has_drafts());
    app.conversation
        .borrow_mut()
        .sessions
        .get_mut(&identity)
        .unwrap()
        .update(Some(incoming));
    let text = transcript(&app, &identity);
    assert!(
        text.matches("in flight").count() == 1,
        "the settled send stays: {text:?}"
    );
    assert!(
        text.find("in flight").unwrap() < text.find("New exact question").unwrap(),
        "the new question is a later block below it: {text:?}"
    );
}

#[test]
fn header_shows_core_activity_and_feedback_never_infers_it_from_task_state() {
    use crate::board::app::workspace::tests::{MEMBER, ROOM};
    for (waiting, words) in [(false, "working · blocked"), (true, "working · blocked")] {
        let mut app = crate::board::app::workspace::tests::board();
        let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
        let membership = snapshot.roster.squads[0]
            .member_states
            .get_mut(MEMBER)
            .unwrap();
        membership.state = Some("blocked".into());
        membership.waiting = waiting;
        let target = crate::board::workspace::OpsTarget::Member {
            room_id: Some(ROOM.into()),
            identity_id: MEMBER.into(),
        };
        snapshot.rows.get_mut(&target).unwrap()["state"] = json!("blocked");
        app.workspace_reconcile();
        let fake = Fake::new(json!({"requestId":"req-mismatch","status":"sent"}), false);
        let completed = send(&mut app, &fake, "one explicit message");
        finish(&mut app, completed);
        let _no_acquisition = crate::runner::forbid_commands();
        let screen = draw(&app);
        assert!(
            screen.contains(&format!("{words} · product")),
            "header: {screen}"
        );
        assert!(
            screen.contains("✓ sent · worker's activity is not reported"),
            "task words do not prove provider progress: {screen}"
        );
        assert!(
            !screen.contains("✕ worker") && !screen.contains("worker is working"),
            "the task never picks the feedback glyph or phase: {screen}"
        );
    }
}

fn board_frame(app: &App, width: u16, height: u16) -> String {
    let mut terminal = Terminal::new(TestBackend::new(width, height)).unwrap();
    terminal
        .draw(|frame| crate::board::view::render(frame, app))
        .unwrap();
    terminal
        .backend()
        .buffer()
        .content
        .iter()
        .map(|cell| cell.symbol())
        .collect()
}

// Isolate the outgoing clock: visible Agents rows may independently animate.
fn outgoing_feedback_wait(app: &App, now_ms: u64) -> Option<std::time::Duration> {
    let active = app.frame_clocks.borrow().iter().any(|surface| {
        matches!(
            surface,
            crate::board::view::ClockSurface::OutgoingFeedback(clock) if clock.animates(now_ms)
        )
    });
    active.then(|| {
        crate::board::view::feedback_wait(app, now_ms).expect("outgoing feedback schedules a frame")
    })
}

fn feedback_marks(app: &App, now_ms: u64) -> Vec<String> {
    app.frame_clocks
        .borrow()
        .iter()
        .filter_map(|surface| match surface {
            crate::board::view::ClockSurface::OutgoingFeedback(clock) => Some(clock.mark(now_ms)),
            _ => None,
        })
        .collect()
}

#[test]
fn only_painted_feedback_animates_and_covered_or_scrolled_out_feedback_stops() {
    const SENT: u64 = 1_791_600_000_000;
    crate::status::with_now_ms(SENT, || {
        let mut app = crate::board::app::workspace::tests::board();
        app.view.as_mut().unwrap().look.depth = tmt_cli_style::Depth::TrueColor;
        app.view
            .as_mut()
            .unwrap()
            .home
            .as_mut()
            .unwrap()
            .workspace
            .squad_looks
            .clear();
        provider_observation(&mut app, crate::board::activity::Phase::Working, SENT);
        let fake = Fake::new(json!({"requestId":"visible-motion","status":"sent"}), false);
        let body = (0..90)
            .map(|n| format!("outgoing line {n}\n\n"))
            .collect::<String>();
        let completed = send(&mut app, &fake, &body);
        finish(&mut app, completed);
        let _no_acquisition = crate::runner::forbid_commands();
        let screen = board_frame(&app, 148, 51);
        assert!(screen.contains("⠋ worker is working · 0:00"), "{screen}");
        let first = feedback_marks(&app, SENT);
        assert_eq!(first.len(), 1, "wrapped status admits one clock");
        assert_ne!(first, feedback_marks(&app, SENT + 80));
        assert!(outgoing_feedback_wait(&app, SENT).is_some());
        let animated = crate::status::with_now_ms(SENT + 80, || board_frame(&app, 148, 51));
        assert!(
            animated.contains("⠙ worker is working · 0:00"),
            "{animated}"
        );
        let screen = crate::status::with_now_ms(SENT + 1_000, || board_frame(&app, 148, 51));
        assert!(screen.contains("worker is working · 0:01"), "{screen}");
        app.help = true;
        board_frame(&app, 148, 51);
        assert!(feedback_marks(&app, SENT).is_empty());
        assert_eq!(outgoing_feedback_wait(&app, SENT), None);
        app.help = false;
        app.scroll_pane(
            crate::config::Pane::Replies,
            crate::board::scroll::Step::Top,
        );
        let screen = board_frame(&app, 148, 51);
        assert!(screen.contains("outgoing line 0"), "{screen}");
        assert!(!screen.contains("worker is working"), "{screen}");
        assert!(feedback_marks(&app, SENT).is_empty());
        assert_eq!(outgoing_feedback_wait(&app, SENT), None);
        app.scroll_pane(
            crate::config::Pane::Replies,
            crate::board::scroll::Step::Bottom,
        );
        assert!(board_frame(&app, 148, 51).contains("worker is working"));
        assert_eq!(feedback_marks(&app, SENT).len(), 1);
        assert_eq!(
            fake.arguments().iter().filter(|arg| *arg == "talk").count(),
            1
        );
    });
}

#[test]
fn static_working_marks_keep_live_elapsed_text_in_both_glyph_modes() {
    const SENT: u64 = 1_791_600_000_000;
    crate::status::with_now_ms(SENT, || {
        use tmt_cli_style::Glyphs;
        for (glyphs, no_color, reduced_motion, mark) in [
            (Glyphs::Unicode, false, true, "⠹"),
            (Glyphs::Unicode, true, false, "⠹"),
            (Glyphs::Ascii, false, false, "*"),
        ] {
            let mut app = crate::board::app::workspace::tests::board();
            app.glyphs = glyphs;
            let view = app.view.as_mut().unwrap();
            let home = view.home.as_mut().unwrap();
            home.reduced_motion = reduced_motion;
            if no_color {
                home.workspace.squad_looks.clear();
                view.look.depth = tmt_cli_style::Depth::None;
            }
            provider_observation(&mut app, crate::board::activity::Phase::Working, SENT);
            let fake = Fake::new(json!({"requestId":"static-motion","status":"sent"}), false);
            let completed = send(&mut app, &fake, "one static status");
            finish(&mut app, completed);
            let _no_acquisition = crate::runner::forbid_commands();
            let screen = board_frame(&app, 148, 51);
            assert!(
                screen.contains(&format!("{mark} worker is working · 0:00")),
                "{screen}"
            );
            let first = feedback_marks(&app, SENT);
            assert_eq!(first.len(), 1);
            assert_eq!(first, feedback_marks(&app, SENT + 80));
            assert_ne!(first, feedback_marks(&app, SENT + 1_000));
            assert_eq!(outgoing_feedback_wait(&app, SENT), None);
            let screen = crate::status::with_now_ms(SENT + 1_000, || board_frame(&app, 148, 51));
            assert!(
                screen.contains(&format!("{mark} worker is working · 0:01")),
                "{screen}"
            );
        }
    });
}

#[test]
fn the_working_clock_follows_cores_state_not_the_mark_text_of_its_words() {
    const NOW: u64 = 1_791_600_000_000;
    crate::status::with_now_ms(NOW, || {
        // (Core state, Core's words, whether the motion runs)
        for (state, words, moves) in [
            ("unknown_state", "⠹ lookalike words", false),
            ("delivered", "⠹ lookalike words", false),
            ("working", "worker is on it", true),
            ("working", "⠹ lookalike words", true),
        ] {
            let mut app = fixture();
            let fake = Fake::new(
                json!({"requestId":"req-state","status":"sent",
                    "messageState":{"state":state,"reason":{"text":words}}}),
                false,
            );
            let completed = send(&mut app, &fake, "ask the worker");
            finish(&mut app, completed);
            let mut conversation = app.conversation.borrow_mut();
            let session = conversation.sessions.values_mut().next().unwrap();
            session.observe_progress("worker", None, NOW, true);
            assert_eq!(
                session.outgoing[0].feedback_clock.is_some(),
                moves,
                "{state}: {words}"
            );
        }
    });
}

#[test]
fn disabled_sampling_still_supplies_the_selected_rooms_motion_preference() {
    let mut app = crate::board::app::workspace::tests::board();
    app.view.as_mut().unwrap().look.depth = tmt_cli_style::Depth::TrueColor;
    app.view
        .as_mut()
        .unwrap()
        .home
        .as_mut()
        .unwrap()
        .workspace
        .squad_looks
        .clear();
    let target = app.conversation_target().unwrap();
    let view = app.view.as_mut().unwrap();
    let home = view.home.as_mut().unwrap();
    home.reduced_motion = true;
    let squad = home.workspace.roster.squads[0].name.clone();
    assert!(!motion_allowed(&app, &target));
    app.view.as_mut().unwrap().home_rate.insert(
        squad.clone(),
        crate::board::app::RateView {
            settings: crate::config::TokenRate {
                enabled: false,
                reduced_motion: false,
                ..Default::default()
            },
            input: crate::board::rate::tests::input(0),
            history: None,
        },
    );
    assert!(motion_allowed(&app, &target));
    app.view
        .as_mut()
        .unwrap()
        .home_rate
        .get_mut(&squad)
        .unwrap()
        .settings
        .reduced_motion = true;
    assert!(!motion_allowed(&app, &target));
    let crate::board::app::RowTarget::Workspace(crate::board::workspace::OpsTarget::Member {
        identity_id,
        ..
    }) = target
    else {
        panic!("member target");
    };
    let common =
        crate::board::app::RowTarget::Workspace(crate::board::workspace::OpsTarget::Member {
            identity_id,
            room_id: None,
        });
    assert!(
        !motion_allowed(&app, &common),
        "common pool uses the global preference"
    );
}

#[test]
fn unknown_and_correlated_replies_never_admit_a_feedback_clock() {
    const SENT: u64 = 1_791_600_000_000;
    crate::status::with_now_ms(SENT, || {
        let mut app = crate::board::app::workspace::tests::board();
        let fake = Fake::new(json!({"requestId":"unknown-clock","status":"sent"}), false);
        let completed = send(&mut app, &fake, "one explicit message");
        finish(&mut app, completed);
        let _no_acquisition = crate::runner::forbid_commands();
        let screen = board_frame(&app, 148, 51);
        assert!(
            screen.contains("worker's activity is not reported"),
            "{screen}"
        );
        assert!(feedback_marks(&app, SENT).is_empty());
        assert_eq!(outgoing_feedback_wait(&app, SENT), None);
        provider_observation(&mut app, crate::board::activity::Phase::Working, SENT);
        board_frame(&app, 148, 51);
        assert_eq!(feedback_marks(&app, SENT).len(), 1);
        app.view.as_mut().unwrap().replies.push(json!({
            "recipientId":crate::board::app::workspace::tests::MEMBER,
            "requestId":"unknown-clock", "response":"This exact reply replaces feedback"
        }));
        let screen = board_frame(&app, 148, 51);
        assert!(
            screen.contains("This exact reply replaces feedback"),
            "{screen}"
        );
        assert!(!screen.contains("worker is working"), "{screen}");
        assert!(feedback_marks(&app, SENT).is_empty());
        assert_eq!(outgoing_feedback_wait(&app, SENT), None);
    });
}

#[test]
fn a_visible_wrapped_continuation_keeps_elapsed_text_without_a_hidden_spinner_wakeup() {
    const SENT: u64 = 1_791_600_000_000;
    crate::status::with_now_ms(SENT, || {
        let mut app = crate::board::app::workspace::tests::board();
        app.view.as_mut().unwrap().look.depth = tmt_cli_style::Depth::TrueColor;
        app.view
            .as_mut()
            .unwrap()
            .home
            .as_mut()
            .unwrap()
            .workspace
            .squad_looks
            .clear();
        provider_observation(&mut app, crate::board::activity::Phase::Working, SENT);
        let fake = Fake::new(
            json!({"requestId":"clipped-spinner","status":"sent"}),
            false,
        );
        let completed = send(&mut app, &fake, "one outgoing message");
        finish(&mut app, completed);
        let surface = crate::board::conversation::exchange::Surface {
            target: app.conversation_target().unwrap(),
            interactive: true,
        };
        let paint = |width, height| {
            app.frame_clocks.borrow_mut().clear();
            let mut terminal = Terminal::new(TestBackend::new(width, height)).unwrap();
            terminal
                .draw(|frame| {
                    crate::board::conversation::exchange::render(
                        frame,
                        &app,
                        frame.area(),
                        &surface,
                    )
                })
                .unwrap();
            terminal
                .backend()
                .buffer()
                .content
                .iter()
                .map(|cell| cell.symbol())
                .collect::<String>()
        };
        let _no_acquisition = crate::runner::forbid_commands();
        let narrow = paint(12, 3);
        assert!(narrow.contains("0:00"), "{narrow}");
        assert!(!narrow.contains('⠋'), "{narrow}");
        let first = feedback_marks(&app, SENT);
        assert_eq!(first.len(), 1);
        assert_eq!(first, feedback_marks(&app, SENT + 80));
        assert_ne!(first, feedback_marks(&app, SENT + 1000));
        assert_eq!(outgoing_feedback_wait(&app, SENT), None);
        let wide = paint(80, 8);
        assert!(wide.contains("⠋ worker is working · 0:00"), "{wide}");
        assert!(outgoing_feedback_wait(&app, SENT).is_some());
        assert_eq!(feedback_marks(&app, SENT).len(), 1);
    });
}

pub(in crate::board) mod captures;
mod send_now;

#[test]
fn grouped_outgoing_turns_keep_an_actual_earlier_reply_heading_and_its_age() {
    use crate::board::app::workspace::tests::MEMBER;
    const NOW: u64 = 1_791_600_000_000;
    crate::status::with_now_ms(NOW, || {
        let mut app = crate::board::app::workspace::tests::board();
        app.view.as_mut().unwrap().replies.push(json!({
            "recipientId":MEMBER,"requestId":"older-retained",
            "submittedAtMs":NOW-120_000,"response":"Older retained exact reply"
        }));
        let fake = Fake::new(json!({"requestId":"new-message","status":"sent"}), false);
        let completed = send(&mut app, &fake, "A new explicit message");
        finish(&mut app, completed);
        let _no_acquisition = crate::runner::forbid_commands();
        app.view.as_mut().unwrap().replies.push(json!({
            "recipientId":MEMBER,"requestId":"new-message",
            "submittedAtMs":NOW,"response":"New exact acquired reply"
        }));
        let screen = board_frame(&app, 148, 51);
        assert!(screen.contains("worker → Owner"), "{screen}");
        assert!(
            screen.contains("2m ago"),
            "the retained root keeps its own age: {screen}"
        );
        assert!(
            screen.contains("Older retained exact reply")
                && screen.contains("New exact acquired reply"),
            "{screen}"
        );
        let state = app.conversation.borrow();
        let session = state.sessions.values().next().unwrap();
        let held = session.before_send.as_ref().unwrap();
        let key = held.key.as_ref().unwrap();
        assert_eq!(key.request, "older-retained");
        assert_eq!(held.body, "Older retained exact reply");
        assert_eq!(
            fake.arguments().iter().filter(|arg| *arg == "talk").count(),
            1
        );
    });
}

#[test]
fn provider_feedback_names_are_literal_and_do_not_create_authored_member_links() {
    use crate::board::app::workspace::tests::MEMBER;
    const SENT: u64 = 1_791_600_000_000;
    const NAME: &str = "*night-2* #tmt:worker";
    crate::status::with_now_ms(SENT, || {
        let mut app = crate::board::app::workspace::tests::board();
        let view = app.view.as_mut().unwrap();
        view.look.depth = tmt_cli_style::Depth::None;
        view.home.as_mut().unwrap().workspace.squad_looks.clear();
        provider_observation(&mut app, crate::board::activity::Phase::Working, SENT);
        let fake = Fake::new(json!({"requestId":"literal-name","status":"sent"}), false);
        let completed = send(&mut app, &fake, "**Authored bold** #tmt:worker");
        finish(&mut app, completed);
        let target = app.workspace.selected.clone().unwrap();
        let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
        snapshot.rows.get_mut(&target).unwrap()["name"] = json!(NAME);
        snapshot.roster.members.get_mut(MEMBER).unwrap().name = NAME.into();
        app.references = crate::board::inventory::Inventory::from_listed(&Ok(
            json!({"identities":[
                {"id":MEMBER,"name":NAME,"canonicalName":NAME},
                {"id":"99999999-9999-4999-8999-999999999999","name":"worker","canonicalName":"worker"}
            ]}),
        ));
        let _no_acquisition = crate::runner::forbid_commands();
        let screen = crate::status::with_now_ms(SENT + 42_000, || board_frame(&app, 148, 51));
        assert!(
            screen.contains("⠹ *night-2* #tmt:worker is working · 0:42"),
            "{screen}"
        );
        {
            let state = app.conversation.borrow();
            let session = state.sessions.values().next().unwrap();
            let mapped = &session.rendered.as_ref().unwrap().mapped;
            assert_eq!(
                mapped.mentions.iter().map(Vec::len).sum::<usize>(),
                1,
                "only the authored body creates a reference, never generated names"
            );
            assert!(
                mapped
                    .lines
                    .iter()
                    .any(|line| line.to_string().contains("Authored bold worker")
                        && line
                            .spans
                            .iter()
                            .filter(|span| span
                                .style
                                .add_modifier
                                .contains(ratatui::style::Modifier::BOLD))
                            .map(|span| span.content.as_ref())
                            .collect::<String>()
                            .contains("Authored bold")),
                "authored message Markdown remains styled"
            );
            assert!(
                session.outgoing[0]
                    .ticket
                    .text
                    .ends_with("**Authored bold** #tmt:worker")
            );
        }
        app.view.as_mut().unwrap().replies.push(json!({
            "recipientId":MEMBER,"requestId":"literal-name","submittedAtMs":SENT+43_000,
            "response":"Exact reply body stays literal source evidence"
        }));
        crate::status::with_now_ms(SENT + 43_000, || board_frame(&app, 148, 51));
        let state = app.conversation.borrow();
        let session = state.sessions.values().next().unwrap();
        let mapped = &session.rendered.as_ref().unwrap().mapped;
        assert!(
            mapped
                .lines
                .iter()
                .any(|line| line.to_string().starts_with(&format!(" {NAME} → "))),
            "reply author names stay literal"
        );
        assert_eq!(mapped.mentions.iter().map(Vec::len).sum::<usize>(), 1);
        assert_eq!(
            answer(session, 0).as_ref().unwrap().body,
            "Exact reply body stays literal source evidence"
        );
        assert_eq!(
            fake.arguments().iter().filter(|arg| *arg == "talk").count(),
            1
        );
    });
}

#[test]
fn a_settled_send_stays_in_order_when_the_same_agent_asks_a_new_question() {
    let fake = Fake::new(json!({"requestId":"r1", "status":"queued"}), false);
    let mut app = fixture();
    let completed = send(&mut app, &fake, "first message");
    finish(&mut app, completed);
    let identity = app
        .conversation
        .borrow()
        .sessions
        .keys()
        .next()
        .cloned()
        .unwrap();
    let incoming = Reply {
        from: "auth-fix".into(),
        age: "now".into(),
        at_ms: None,
        body: "A new question while you were away".into(),
        key: Some(crate::board::home_leads::MessageKey {
            sender: identity.0.clone().unwrap(),
            lead: identity.1.clone(),
            squad: "product".into(),
            request: "incoming".into(),
            kind: crate::board::home_leads::Kind::Question,
        }),
        acquired: true,
        source: false,
    };
    app.conversation
        .borrow_mut()
        .sessions
        .get_mut(&identity)
        .unwrap()
        .update(Some(incoming));
    let state = app.conversation.borrow();
    let session = &state.sessions[&identity];
    assert_eq!(
        session.outgoing.len(),
        1,
        "the earlier send must stay below the new question's exchange"
    );
}

#[test]
fn late_capture_bytes_are_bounded_even_when_delivery_label_is_unchanged() {
    let mut session = Session::default();
    for index in 0..MAX_BYTES / crate::board::app::MESSAGE_LIMIT {
        session.outgoing.push_back(Entry {
            ticket: Ticket {
                key: ("ben-id".into(), "agent".into()),
                sequence: index as u64,
                text: "x".repeat(crate::board::app::MESSAGE_LIMIT),
                squad: "product".into(),
                keep_reply: false,
                run: None,
            },
            started_ms: 1,
            lead_in: None,
            feedback: DeliveryFeedback::default(),
            feedback_clock: None,
            sending_shown_ms: None,
            sending_held: false,
            outcome: Some(Ok(Accepted {
                request: format!("request-{index}"),
                disposition: Disposition::Queued,
                passthrough: false,
                message_state: None,
                can_send_now: false,
                working: false,
                fallback: None,
                warning: None,
            })),
        });
    }
    session.sent = vec![crate::board::row_detail::Sent {
        request: "request-0".into(),
        at_ms: 1,
        text: "sent".into(),
        truncated: false,
        capture: Some(crate::board::row_detail::Capture::Answered {
            text: "a".repeat(16_384),
            truncated: false,
            provider: "codex".into(),
            ended_ms: 2,
            response_id: None,
            bound_ms: None,
            settled_ms: None,
        }),
        message_state: None,
        can_send_now: false,
        working: false,
        keep_reply: None,
    }];
    session.observe_captures();
    assert!(session.outgoing_bytes() <= MAX_BYTES);
    assert_eq!(
        session.outgoing.front().unwrap().request(),
        Some("request-1")
    );
    assert!(
        session.sent.is_empty(),
        "the evicted local capture has no remaining owner"
    );
}

#[test]
fn the_item_cap_folds_only_the_oldest_send_and_keeps_order() {
    let mut session = Session::default();
    for sequence in 0..=MAX_ITEMS as u64 {
        session.outgoing.push_back(Entry {
            ticket: Ticket {
                key: ("ben-id".into(), "agent".into()),
                sequence,
                text: format!("message {sequence}"),
                squad: "product".into(),
                keep_reply: false,
                run: None,
            },
            started_ms: sequence,
            outcome: None,
            lead_in: None,
            feedback: DeliveryFeedback::default(),
            feedback_clock: None,
            sending_shown_ms: None,
            sending_held: false,
        });
    }
    session.trim_outgoing();
    assert_eq!(session.outgoing.len(), MAX_ITEMS);
    assert_eq!(session.outgoing.front().unwrap().ticket.sequence, 1);
    assert_eq!(
        session.outgoing.back().unwrap().ticket.sequence,
        MAX_ITEMS as u64
    );
}

#[test]
fn sends_and_later_questions_alternate_in_arrival_order() {
    let fake = Fake::new(json!({"requestId":"r1", "status":"queued"}), false);
    let mut app = fixture();
    let completed = send(&mut app, &fake, "first send");
    finish(&mut app, completed);
    let identity = app
        .conversation
        .borrow()
        .sessions
        .keys()
        .next()
        .cloned()
        .unwrap();
    let question = |request: &str, body: &str| Reply {
        from: "auth-fix".into(),
        age: "now".into(),
        at_ms: None,
        body: body.into(),
        key: Some(crate::board::home_leads::MessageKey {
            sender: identity.0.clone().unwrap(),
            lead: identity.1.clone(),
            squad: "product".into(),
            request: request.into(),
            kind: crate::board::home_leads::Kind::Question,
        }),
        acquired: true,
        source: false,
    };
    let feed = |app: &App, reply: Reply| {
        app.conversation
            .borrow_mut()
            .sessions
            .get_mut(&identity)
            .unwrap()
            .update(Some(reply));
    };
    feed(&app, question("q2", "second question"));
    // The same question refreshed with a longer body updates in place.
    feed(&app, question("q2", "second question, revised"));
    // A newer question replaces only the unanswered tail, not the sends.
    feed(&app, question("q3", "third question"));
    let text = transcript(&app, &identity);
    assert_eq!(text.matches("first send").count(), 1, "{text:?}");
    assert!(!text.contains("second question"), "{text:?}");
    assert!(
        text.find("first send").unwrap() < text.find("third question").unwrap(),
        "{text:?}"
    );
    // Answering the tail keeps it above the new send, below the first one.
    if app.input.is_some() {
        app.key(KeyEvent::new(KeyCode::Esc, KeyModifiers::NONE));
    }
    let completed = send(&mut app, &fake, "second send");
    finish(&mut app, completed);
    let text = transcript(&app, &identity);
    let order: Vec<_> = ["first send", "third question", "second send"]
        .iter()
        .map(|part| {
            text.find(part)
                .unwrap_or_else(|| panic!("{part}: {text:?}"))
        })
        .collect();
    assert!(order.windows(2).all(|pair| pair[0] < pair[1]), "{text:?}");
    let screen = draw(&app);
    let painted: Vec<_> = ["first send", "third question", "second send"]
        .iter()
        .map(|part| {
            screen
                .find(part)
                .unwrap_or_else(|| panic!("{part}: {screen:?}"))
        })
        .collect();
    assert!(
        painted.windows(2).all(|pair| pair[0] < pair[1]),
        "{screen:?}"
    );
}

#[test]
fn a_reply_still_being_read_never_flashes_a_loading_row_between_working_and_reply() {
    use crate::board::{activity::Phase, app::workspace::tests::MEMBER};
    const SENT: u64 = 1_791_600_000_000;
    crate::status::with_now_ms(SENT, || {
        let mut app = crate::board::app::workspace::tests::board();
        app.view
            .as_mut()
            .unwrap()
            .home
            .as_mut()
            .unwrap()
            .reduced_motion = true;
        provider_observation(&mut app, Phase::Working, SENT);
        let fake = Fake::new(json!({"requestId":"slow","status":"sent"}), false);
        let completed = send(&mut app, &fake, "one explicit message");
        finish(&mut app, completed);
        let _no_acquisition = crate::runner::forbid_commands();
        let at = |app: &App, ms: u64| crate::status::with_now_ms(SENT + ms, || draw(app));
        assert!(at(&app, 2_000).contains("⠹ worker is working · 0:02"));
        // The final's metadata lands first and the provider goes idle, but its
        // body takes about 900 ms to read.
        app.view.as_mut().unwrap().replies.push(json!({
            "recipientId":MEMBER,"requestId":"slow","submittedAtMs":SENT + 3_000
        }));
        provider_observation(&mut app, Phase::Idle, SENT + 3_000);
        for ms in [3_100, 3_500, 3_950] {
            let screen = at(&app, ms);
            assert!(screen.contains("worker is working"), "{ms}: {screen}");
            assert!(
                !screen.contains("reading reply")
                    && !screen.contains("finished without replying")
                    && !screen.contains("Loading"),
                "{ms}: {screen}"
            );
        }
        app.view.as_mut().unwrap().replies.last_mut().unwrap()["response"] =
            json!("Slow exact reply");
        let screen = at(&app, 4_000);
        assert!(screen.contains("Slow exact reply"), "{screen}");
        assert!(
            !screen.contains("is working") && !screen.contains("reading reply"),
            "{screen}"
        );
    });
}

#[test]
fn the_sending_row_is_nothing_for_400ms_then_visible_for_at_least_400ms() {
    use crate::board::{activity::Phase, app::workspace::tests::MEMBER};
    const SENT: u64 = 1_791_600_000_000;
    let at = |app: &App, ms: u64| crate::status::with_now_ms(SENT + ms, || draw(app));
    let fresh = |text: &str, fake: &Fake| {
        let mut app = crate::board::app::workspace::tests::board();
        app.view
            .as_mut()
            .unwrap()
            .home
            .as_mut()
            .unwrap()
            .reduced_motion = true;
        provider_observation(&mut app, Phase::Working, SENT);
        let completed = crate::status::with_now_ms(SENT, || send(&mut app, fake, text));
        (app, completed)
    };
    let _ = MEMBER;
    crate::status::with_now_ms(SENT, || {
        // A fast send, admitted at 200 ms, never paints `sending…`.
        let fake = Fake::new(json!({"requestId":"fast","status":"sent"}), false);
        let (mut app, completed) = fresh("fast message", &fake);
        for ms in [0, 100, 190] {
            let screen = at(&app, ms);
            assert!(!screen.contains("sending"), "{ms}: {screen}");
        }
        crate::status::with_now_ms(SENT + 200, || finish(&mut app, completed));
        for ms in [210, 250, 600] {
            let screen = at(&app, ms);
            assert!(!screen.contains("sending"), "{ms}: {screen}");
            assert!(screen.contains("worker is working"), "{ms}: {screen}");
        }
        // A slow send shows `sending…` from 400 ms and keeps it for 400 ms
        // after it was first painted, even if the send settles right away.
        let fake = Fake::new(json!({"requestId":"slow","status":"sent"}), false);
        let (mut app, completed) = fresh("slow message", &fake);
        assert!(!at(&app, 399).contains("sending"));
        assert!(at(&app, 450).contains("sending…"));
        crate::status::with_now_ms(SENT + 500, || finish(&mut app, completed));
        let held = at(&app, 600);
        assert!(
            held.contains("sending…") && !held.contains("worker is working"),
            "{held}"
        );
        let done = at(&app, 900);
        assert!(
            !done.contains("sending") && done.contains("worker is working"),
            "{done}"
        );
    });
}

#[test]
fn a_hooked_agent_that_starts_late_shows_a_neutral_sent_and_never_not_reported() {
    use crate::board::{activity::Phase, app::workspace::tests::MEMBER};
    const SENT: u64 = 1_791_600_000_000;
    let _ = MEMBER;
    crate::status::with_now_ms(SENT, || {
        let mut app = crate::board::app::workspace::tests::board();
        app.view
            .as_mut()
            .unwrap()
            .home
            .as_mut()
            .unwrap()
            .reduced_motion = true;
        // The agent reports activity: idle before this send.
        provider_observation(&mut app, Phase::Idle, SENT - 60_000);
        let fake = Fake::new(json!({"requestId":"late","status":"sent"}), false);
        let completed = send(&mut app, &fake, "wake up");
        finish(&mut app, completed);
        let _no_acquisition = crate::runner::forbid_commands();
        let at = |app: &App, ms: u64| crate::status::with_now_ms(SENT + ms, || draw(app));
        for ms in [100, 1_000, 8_000] {
            let screen = at(&app, ms);
            assert!(screen.contains("✓ sent"), "{ms}: {screen}");
            assert!(!screen.contains("not reported"), "{ms}: {screen}");
        }
        // Hooks answer a moment later: straight to working, no false line between.
        provider_observation(&mut app, Phase::Working, SENT + 1_200);
        let screen = at(&app, 1_300);
        assert!(screen.contains("worker is working"), "{screen}");
        assert!(!screen.contains("not reported"), "{screen}");
    });
}

#[test]
fn a_history_refresh_cannot_duplicate_a_send_awaiting_its_receipt() {
    const NOW: u64 = 1_791_600_000_000;
    const BODY: &str = "Receipt race body";
    crate::status::with_now_ms(NOW, || {
        let mut app = fixture();
        let fake = Fake::new(json!({"requestId":"req-race","status":"sent"}), false);
        let completed = send(&mut app, &fake, BODY);
        let _no_acquisition = crate::runner::forbid_commands();
        let before = draw(&app);
        assert_eq!(before.matches(BODY).count(), 1, "{before}");
        let position = before.find(BODY).unwrap();
        let agent = app.conversation_finals().unwrap();
        let key = crate::board::home_leads::SentKey {
            sender: agent.sender,
            agent: agent.agent,
        };
        let history = vec![history_send("req-race", NOW, BODY)];
        // The selected lane read this after Core stored the request, but the
        // ordered send completion has not reached the UI yet.
        app.apply_sent(key.clone(), Ok(history.clone()));
        let during = draw(&app);
        assert_eq!(during.matches(BODY).count(), 1, "{during}");
        assert_eq!(during.find(BODY), Some(position));
        finish(&mut app, completed);
        app.apply_sent(key, Ok(history));
        let after = draw(&app);
        assert_eq!(after.matches(BODY).count(), 1, "{after}");
        assert_eq!(after.find(BODY), Some(position));
        assert!(
            after.contains("Core delivery wording takes over"),
            "{after}"
        );
    });
}

fn history_send(request: &str, at_ms: u64, text: &str) -> serde_json::Value {
    json!({"requestId":request,"preparedAtMs":at_ms,"text":text,"truncated":false,
        "messageState":{"state":"delivered","reason":{"text":"Core delivery wording takes over"}}})
}

#[test]
fn unbound_core_reason_text_survives_send_and_history_refresh() {
    const INITIAL: &str =
        "session not bound · exit the agent in its pane, then run: tmt resume -- 'worker name'";
    const UPDATED: &str = "session not bound · the old session is still running; move it with: tmt resume --move -- worker";
    const REQUEST: &str = "req-unbound-session";
    let render = |app: &App| {
        let mut terminal = Terminal::new(TestBackend::new(240, 36)).unwrap();
        terminal
            .draw(|frame| crate::board::conversation::render(frame, app, frame.area()))
            .unwrap();
        terminal
            .backend()
            .buffer()
            .content
            .iter()
            .map(|cell| cell.symbol())
            .collect::<String>()
    };
    let mut app = fixture();
    let fake = Fake::new(
        json!({"requestId":REQUEST,"status":"sent",
        "messageState":{"state":"delivered","reason":{"code":"session_not_bound","text":INITIAL}}}),
        false,
    );
    let completed = send(&mut app, &fake, "Keep Core's recovery wording");
    assert_eq!(
        completed.outcome.as_ref().unwrap().message_state,
        Some(DeliveryFeedback::new(FeedbackState::Delivered, INITIAL))
    );
    finish(&mut app, completed);
    let before = render(&app);
    assert!(before.contains(INITIAL), "{before}");
    let agent = app.conversation_finals().unwrap();
    let key = crate::board::home_leads::SentKey {
        sender: agent.sender.clone(),
        agent: agent.agent.clone(),
    };
    let mut history = history_send(
        REQUEST,
        crate::status::now_ms(),
        "Keep Core's recovery wording",
    );
    history["messageState"]["reason"] = json!({"code":"session_not_bound","text":UPDATED});
    app.apply_sent(key, Ok(vec![history]));
    let after = render(&app);
    assert!(after.contains(UPDATED), "{after}");
    assert!(
        !after.contains(INITIAL),
        "old Core wording must be replaced: {after}"
    );
}

#[test]
fn a_slow_send_keeps_old_history_and_incoming_replies_live() {
    const NOW: u64 = 1_791_600_000_000;
    crate::status::with_now_ms(NOW, || {
        let mut app = fixture();
        draw(&app);
        let agent = app.conversation_finals().unwrap();
        let key = crate::board::home_leads::SentKey {
            sender: agent.sender.clone(),
            agent: agent.agent.clone(),
        };
        let old = history_send("req-old", NOW - 60_000, "Retained history");
        app.apply_sent(key.clone(), Ok(vec![old.clone()]));
        assert!(draw(&app).contains("Retained history"));
        let fake = Fake::new(json!({"requestId":"req-slow","status":"sent"}), false);
        let completed = send(&mut app, &fake, "Local slow send");
        app.selected_request = crate::board::refresh::SelectedRequest::Ready(None);
        let _no_acquisition = crate::runner::forbid_commands();
        let history = vec![old, history_send("req-slow", NOW, "Local slow send")];
        for _ in 0..3 {
            app.refresh_sent();
            app.apply_sent(key.clone(), Ok(history.clone()));
            let screen = draw(&app);
            assert!(screen.contains("Retained history"), "{screen}");
            assert_eq!(screen.matches("Local slow send").count(), 1, "{screen}");
        }
        app.apply_finals(
            agent.clone(),
            Ok(vec![json!({
                "recipientId":agent.agent,"requestId":"req-slow",
                "submittedAtMs":NOW + 1,"response":"Reply during the slow send"
            })]),
        );
        let during = draw(&app);
        assert!(during.contains("Reply during the slow send"), "{during}");
        finish(&mut app, completed);
        app.apply_sent(key, Ok(history));
        let after = draw(&app);
        assert!(after.contains("Reply during the slow send"), "{after}");
        assert_eq!(
            after.matches("Reply during the slow send").count(),
            1,
            "{after}"
        );
        assert_eq!(after.matches("Local slow send").count(), 1, "{after}");
    });
}

#[test]
fn history_deferral_ends_on_success_refusal_timeout_and_uncertainty() {
    const NOW: u64 = 1_791_600_000_000;
    for code in [
        None,
        Some("SEND_REFUSED"),
        Some("SQUAD_CORE_UNAVAILABLE"),
        Some("DELIVERY_UNCERTAIN"),
    ] {
        crate::status::with_now_ms(NOW, || {
            let mut app = fixture();
            let fake = Fake::new(json!({"requestId":"req-outcome","status":"sent"}), false);
            let mut completed = send(&mut app, &fake, "Local pending body");
            let _no_acquisition = crate::runner::forbid_commands();
            draw(&app);
            let agent = app.conversation_finals().unwrap();
            let key = crate::board::home_leads::SentKey {
                sender: agent.sender,
                agent: agent.agent,
            };
            let history = vec![history_send("req-unrelated", NOW, "Unrelated new history")];
            app.apply_sent(key.clone(), Ok(history.clone()));
            assert!(!draw(&app).contains("Unrelated new history"));
            if let Some(code) = code {
                completed.outcome = Err(SquadError::new(code, "Send completed without a receipt"));
            }
            finish(&mut app, completed);
            app.apply_sent(key.clone(), Ok(history));
            assert!(!app.awaits_send_receipt(&key));
            let after = draw(&app);
            assert!(after.contains("Unrelated new history"), "{code:?}: {after}");
        });
    }
}

#[test]
fn a_pending_send_never_holds_another_conversations_history() {
    const NOW: u64 = 1_791_600_000_000;
    crate::status::with_now_ms(NOW, || {
        let mut app = fixture();
        let fake = Fake::new(json!({"requestId":"req-first","status":"sent"}), false);
        let completed = send(&mut app, &fake, "First conversation pending");
        let _no_acquisition = crate::runner::forbid_commands();
        draw(&app);
        let first = app.conversation_finals().unwrap();
        app.selected = app
            .rows()
            .iter()
            .position(|(_, row)| row["id"] != first.agent)
            .unwrap();
        draw(&app);
        let second = app.conversation_finals().unwrap();
        assert_ne!(first.agent, second.agent);
        let key = crate::board::home_leads::SentKey {
            sender: second.sender,
            agent: second.agent,
        };
        app.apply_sent(
            key,
            Ok(vec![history_send(
                "req-other",
                NOW,
                "Other conversation history",
            )]),
        );
        let other = draw(&app);
        assert!(other.contains("Other conversation history"), "{other}");
        finish(&mut app, completed);
    });
}

#[test]
fn identical_bodies_with_different_request_ids_remain_distinct() {
    const NOW: u64 = 1_791_600_000_000;
    crate::status::with_now_ms(NOW, || {
        let mut app = fixture();
        let fake = Fake::new(json!({"requestId":"req-live","status":"sent"}), false);
        let completed = send(&mut app, &fake, "Identical body");
        finish(&mut app, completed);
        let _no_acquisition = crate::runner::forbid_commands();
        draw(&app);
        let agent = app.conversation_finals().unwrap();
        let key = crate::board::home_leads::SentKey {
            sender: agent.sender,
            agent: agent.agent,
        };
        app.apply_sent(
            key,
            Ok(vec![
                history_send("req-live", NOW, "Identical body"),
                history_send("req-distinct", NOW + 1, "Identical body"),
            ]),
        );
        let screen = draw(&app);
        assert_eq!(screen.matches("Identical body").count(), 2, "{screen}");
    });
}

#[test]
fn a_restored_send_is_dropped_once_a_live_entry_has_the_same_request() {
    let mut app = fixture();
    let fake = Fake::new(json!({"requestId":"req-live","status":"sent"}), false);
    let completed = send(&mut app, &fake, "Sent in this session");
    finish(&mut app, completed);
    let mut state = app.conversation.borrow_mut();
    let session = state.sessions.values_mut().next().unwrap();
    let sent = |request: &str| crate::board::row_detail::Sent {
        request: request.into(),
        at_ms: 1,
        text: "text".into(),
        truncated: false,
        capture: None,
        message_state: None,
        can_send_now: false,
        working: false,
        keep_reply: None,
    };
    session.sent = vec![sent("req-live"), sent("req-old")];
    let restored: Vec<_> = session.restored_sends().map(|send| &send.request).collect();
    assert_eq!(restored, ["req-old"]);
}

#[test]
fn plain_chat_uses_the_public_dispatch_wire_and_keeps_core_questions_untouched() {
    use crate::board::app::workspace::tests::board;
    use crate::cron_service::test_support::{Fixture, USER};
    let fixture = Fixture::new();
    fixture.change_model(|model| {
        model["members"][0]["metadata"]["user"] = json!("true");
        model["canPassthrough"] = json!({"available":true});
        model["dispatchWake"] = json!("sent");
    });
    let mut app = board();
    app.view.as_mut().unwrap().me_id = Some(USER.into());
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
        .unwrap()["waitingOnYou"] =
        json!([{"requestId":"old","preparedAtMs":1},{"requestId":"new","preparedAtMs":2}]);
    app.focus_composer();
    app.paste("/literal!\n漢字");
    let Effect::Act(request @ Request::Chat { .. }) =
        app.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE))
    else {
        panic!("chat send");
    };
    let ticket = app.outgoing_ticket(&request).unwrap();
    let BoardEvent::Acted {
        outcome: Ok(ActionOutcome::Send(completed)),
        ..
    } = lane::run(&fixture.core, None, lane::Job::Send { request, ticket })
    else {
        panic!("typed chat completion");
    };
    let accepted = completed.outcome.as_ref().unwrap();
    assert!(accepted.passthrough);
    assert_eq!(accepted.disposition, Disposition::Sent);
    app.finished_send(*completed);
    assert_eq!(
        app.selected_row().unwrap()["waitingOnYou"]
            .as_array()
            .unwrap()
            .len(),
        2,
        "no local settlement"
    );
    let model = fixture.model();
    let writes: Vec<_> = model["calls"]
        .as_array()
        .unwrap()
        .iter()
        .filter(|call| call["request"]["operation"] == "dispatch.create")
        .collect();
    assert_eq!(writes.len(), 1);
    assert_eq!(writes[0]["request"]["identity"], USER);
    assert_eq!(writes[0]["request"]["input"]["mode"], "passthrough");
    assert_eq!(writes[0]["request"]["input"]["message"], "/literal!\n漢字");
    assert!(
        !model["calls"]
            .as_array()
            .unwrap()
            .iter()
            .any(|call| call["command"][0] == "answer")
    );
}

#[test]
fn submitted_reply_reconciliation_keeps_one_body_and_an_independent_provider_final() {
    use crate::board::app::workspace::tests::MEMBER;
    const NOW: u64 = 1_791_600_000_000;
    const INPUT: &str = "A request with its own submitted answer";
    const BODY: &str = "Submitted and independently emitted final";
    crate::status::with_now_ms(NOW, || {
        for restored in [false, true] {
            let mut app = crate::board::app::workspace::tests::board();
            let completion = if restored {
                None
            } else {
                let (ticket, _) = begin(&mut app, INPUT);
                Some(Completed {
                    ticket: Some(ticket),
                    outcome: Ok(Accepted {
                        request: "req-submitted".into(),
                        disposition: Disposition::Sent,
                        passthrough: false,
                        message_state: None,
                        can_send_now: false,
                        working: false,
                        fallback: None,
                        warning: None,
                    }),
                    what: "Message".into(),
                    to: "worker".into(),
                })
            };
            board_frame(&app, 160, 51);
            let selected = app.conversation_finals().unwrap();
            let key = crate::board::home_leads::SentKey {
                sender: selected.sender,
                agent: selected.agent,
            };
            if let Some(completion) = completion {
                finish(&mut app, completion);
            }
            app.apply_sent(
                key.clone(),
                Ok(vec![history_send("req-submitted", NOW, INPUT)]),
            );
            app.view.as_mut().unwrap().replies.push(json!({
                "recipientId":MEMBER,"requestId":"req-submitted",
                "submittedAtMs":NOW + 1000,"response":BODY
            }));
            for _ in 0..2 {
                let screen = draw(&app);
                assert_eq!(
                    screen.matches(INPUT).count(),
                    1,
                    "restored={restored}: {screen}"
                );
                assert_eq!(
                    screen.matches(BODY).count(),
                    1,
                    "restored={restored}: {screen}"
                );
                app.apply_sent(
                    key.clone(),
                    Ok(vec![history_send("req-submitted", NOW, INPUT)]),
                );
            }
            app.conversation.borrow_mut().refresh_pane_output();
            let pane_key = app.pane_output_read().unwrap();
            app.apply_pane_output(
                pane_key,
                crate::board::recent_responses::Observation::observed(vec![
                    crate::board::recent_responses::Item {
                        response_id: Some("rsp_independent".into()),
                        text: BODY.into(),
                        provider: "codex".into(),
                        ended_ms: NOW + 2000,
                        truncated: false,
                        original_bytes: BODY.len() as u64,
                        session: None,
                    },
                ]),
            );
            let screen = draw(&app);
            assert_eq!(
                screen.matches(BODY).count(),
                2,
                "distinct sources must survive: {screen}"
            );
        }
    });
}
