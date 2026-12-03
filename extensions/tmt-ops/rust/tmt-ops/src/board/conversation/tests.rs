use super::*;
use crate::board::{
    app,
    home_leads::{Kind, MessageKey},
};
use ratatui::{Terminal, backend::TestBackend};
use serde_json::json;
use unicode_width::UnicodeWidthStr;

pub(in crate::board) mod answer_paging;
mod finals;
pub(in crate::board) mod markdown_packet;
pub(in crate::board) mod performance;
mod question;
mod recent_output_packet;
pub(in crate::board) mod refresh;
mod tables;

fn fixture() -> App {
    let mut app = App::new(Some("product".into()));
    app.apply(app::tests::snapshot(
        "product",
        json!([{"rows":[
            {"id":"a","name":"alpha","state":"working","fields":{}},
            {"id":"b","name":"beta","state":"waiting","fields":{}}
        ]}]),
    ));
    app.view.as_mut().unwrap().me_id = Some("owner".into());
    app.view.as_mut().unwrap().me = Some("Owner".into());
    app.view.as_mut().unwrap().replies = vec![
        json!({"recipientId":"a","requestId":"ra","response":body("alpha", 90)}),
        json!({"recipientId":"b","requestId":"rb","response":body("beta", 60)}),
    ];
    app
}

fn body(prefix: &str, count: usize) -> String {
    (0..count)
        .map(|n| format!("{prefix} line {n:03}  \n"))
        .collect()
}

fn draw(app: &App, width: u16, height: u16) -> String {
    let mut terminal = Terminal::new(TestBackend::new(width, height)).unwrap();
    terminal
        .draw(|frame| render(frame, app, frame.area()))
        .unwrap();
    terminal
        .backend()
        .buffer()
        .content
        .iter()
        .map(|cell| cell.symbol())
        .collect()
}

fn reply(request: &str, body: &str) -> Reply {
    Reply {
        from: "alpha".into(),
        age: "now".into(),
        at_ms: None,
        body: body.into(),
        key: Some(MessageKey {
            sender: "owner".into(),
            lead: "a".into(),
            squad: "product".into(),
            request: request.into(),
            kind: Kind::Reply,
        }),
        acquired: true,
        source: true,
    }
}

fn long_outgoing_app() -> App {
    use ratatui::crossterm::event::{KeyCode, KeyEvent, KeyModifiers};
    let mut app = fixture();
    app.perform(&crate::action::Action::parse("talk").unwrap());
    app.paste(&body("outgoing", 24));
    assert!(matches!(
        app.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE)),
        app::Effect::Act(_)
    ));
    app
}

#[test]
fn a_long_outgoing_body_renders_every_line_beside_its_delivery_status() {
    let app = long_outgoing_app();
    // R1: the sending row appears 400 ms after Enter.
    let screen = crate::status::with_now_ms(crate::status::now_ms() + 500, || draw(&app, 103, 48));
    assert!(!screen.contains("more lines"), "{screen}");
    assert!(screen.contains("outgoing line 000"), "{screen}");
    assert!(screen.contains("outgoing line 023"), "{screen}");
    assert!(screen.contains("sending"), "{screen}");
}

#[test]
fn a_two_hundred_line_reply_renders_in_full_and_scrolling_reaches_both_ends() {
    let mut app = fixture();
    app.view.as_mut().unwrap().replies[0]["response"] = json!(
        (0..200)
            .map(|line| format!("reply line {line:03}"))
            .collect::<Vec<_>>()
            .join("\n")
    );
    let bottom = draw(&app, 103, 36);
    assert!(!bottom.contains("more lines") && !bottom.contains("expand"));
    assert!(bottom.contains("reply line 199"), "{bottom}");
    app.scroll_pane(Pane::Replies, Step::Top);
    let top = draw(&app, 103, 36);
    assert!(top.contains("reply line 000") && !top.contains("reply line 199"));
    let rendered: usize = {
        let state = app.conversation.borrow();
        let session = state.sessions.get(state.active.as_ref().unwrap()).unwrap();
        session
            .rendered
            .as_ref()
            .unwrap()
            .mapped
            .lines
            .iter()
            .filter(|line| line.to_string().contains("reply line"))
            .count()
    };
    assert_eq!(rendered, 200);
    app.scroll_pane(Pane::Replies, Step::Bottom);
    assert!(draw(&app, 103, 36).contains("reply line 199"));
}

#[test]
fn scrolling_is_independent_and_follow_only_resumes_explicitly() {
    let app = fixture();
    assert!(draw(&app, 80, 18).contains("alpha line 089"));
    app.scrolls.restore([(Pane::Rows, 7)]);
    app.scroll_pane(Pane::Replies, Step::Top);
    assert!(draw(&app, 80, 18).contains("alpha line 000"));
    app.scroll_pane(Pane::Replies, Step::Pages(1));
    let older = app.scrolls.offset(Pane::Replies);
    assert!(older > 0);
    assert_eq!(app.scrolls.offset(Pane::Rows), 7);
    assert!(draw(&app, 80, 18).contains("reading"));
    app.scroll_pane(Pane::Rows, Step::Top);
    assert_eq!(app.scrolls.offset(Pane::Replies), older);
    app.scroll_pane(Pane::Replies, Step::Bottom);
    assert!(draw(&app, 80, 18).contains("alpha line 089"));
    assert!(draw(&app, 80, 18).contains("following"));
}

#[test]
fn intentional_wheel_or_page_reaching_the_painted_bottom_resumes_follow() {
    for height in [5, 18, 36] {
        for down in [Step::Lines(isize::MAX), Step::Pages(isize::MAX / 100)] {
            let mut app = fixture();
            draw(&app, 80, height);
            app.scroll_pane(Pane::Replies, Step::Top);
            assert!(draw(&app, 80, height).contains("alpha line 000"));
            app.scroll_pane(Pane::Replies, Step::Lines(1));
            assert!(
                !app.conversation
                    .borrow()
                    .sessions
                    .values()
                    .next()
                    .unwrap()
                    .follow
            );
            draw(&app, 80, height);
            app.view.as_mut().unwrap().replies[0] =
                json!({"recipientId":"a","requestId":"new","response":"new correlated source"});
            draw(&app, 80, height);
            assert!(
                !app.conversation
                    .borrow()
                    .sessions
                    .values()
                    .next()
                    .unwrap()
                    .follow
            );
            app.scroll_pane(Pane::Replies, down);
            assert!(
                app.conversation
                    .borrow()
                    .sessions
                    .values()
                    .next()
                    .unwrap()
                    .follow
            );
            assert!(draw(&app, 80, height).contains("new correlated source"));
        }
    }
}

#[test]
fn resize_update_and_missing_frame_never_resume_a_paused_conversation() {
    let mut app = fixture();
    draw(&app, 80, 18);
    app.scroll_pane(Pane::Replies, Step::Top);
    app.scroll_pane(Pane::Replies, Step::Lines(70));
    draw(&app, 80, 18);
    for (width, height) in [(60, 36), (100, 18), (160, 44)] {
        app.view.as_mut().unwrap().replies[0]["response"] = json!(body("alpha", 100));
        draw(&app, width, height);
        assert!(
            !app.conversation
                .borrow()
                .sessions
                .values()
                .next()
                .unwrap()
                .follow
        );
        app.scroll_pane(Pane::Replies, Step::Lines(0));
        assert!(
            !app.conversation
                .borrow()
                .sessions
                .values()
                .next()
                .unwrap()
                .follow
        );
    }
    app.invalidate_frame_geometry();
    app.scroll_pane(Pane::Replies, Step::Lines(isize::MAX));
    assert!(
        !app.conversation
            .borrow()
            .sessions
            .values()
            .next()
            .unwrap()
            .follow
    );
    draw(&app, 100, 18);
    app.scroll_pane(Pane::Replies, Step::Lines(1));
    assert!(
        !app.conversation
            .borrow()
            .sessions
            .values()
            .next()
            .unwrap()
            .follow
    );
    // A missing frame did not move the source anchor to the bottom. A new
    // deliberate move must reach the newly painted viewport's actual limit.
    app.scroll_pane(Pane::Replies, Step::Lines(isize::MAX));
    assert!(
        app.conversation
            .borrow()
            .sessions
            .values()
            .next()
            .unwrap()
            .follow
    );
}

#[test]
fn switching_identity_and_renaming_preserves_each_reading_anchor() {
    let mut app = fixture();
    draw(&app, 80, 18);
    app.scroll_pane(Pane::Replies, Step::Top);
    app.scroll_pane(Pane::Replies, Step::Lines(20));
    let alpha = draw(&app, 80, 18);
    assert_eq!(app.scrolls.offset(Pane::Replies), 20);
    assert!(alpha.contains("alpha line 020"));
    app.selected = 1;
    assert!(draw(&app, 80, 18).contains("beta line 059"));
    app.scroll_pane(Pane::Replies, Step::Top);
    app.selected = 0;
    app.view.as_mut().unwrap().document["sections"][0]["rows"][0]["name"] = json!("renamed");
    let restored = draw(&app, 80, 18);
    assert!(restored.contains("Conversation · renamed"));
    assert!(restored.contains("alpha line 020"));
    app.selected = 1;
    assert!(draw(&app, 80, 18).contains("beta line 000"));
    assert_eq!(app.conversation.borrow().sessions.len(), 2);
}

#[test]
fn reopening_a_member_paints_its_held_messages_in_the_first_frame_without_a_placeholder() {
    const START: u64 = 1_791_600_000_000;
    let at = |app: &App, now| crate::status::with_now_ms(now, || draw(app, 80, 18));
    let mut app = fixture();
    assert!(at(&app, START).contains("alpha line"));
    app.selected = 1;
    assert!(at(&app, START + 10).contains("beta line"));
    // Long after the first visit, back on the first member: its messages are
    // there in the very first frame, with neither placeholder.
    app.selected = 0;
    let reopened = at(&app, START + 60_000);
    assert!(reopened.contains("alpha line"), "{reopened}");
    assert!(!reopened.contains("Loading exchanges"));
    assert!(!reopened.contains("Exchange history unavailable"));
}

#[test]
fn new_output_does_not_replace_a_paused_request_and_end_reads_latest() {
    let mut app = fixture();
    draw(&app, 80, 18);
    app.scroll_pane(Pane::Replies, Step::Top);
    app.view.as_mut().unwrap().replies[0] =
        json!({"recipientId":"a","requestId":"next","response":"new final"});
    let paused = draw(&app, 80, 18);
    assert!(paused.contains("new output"));
    assert!(paused.contains("alpha line 000"), "{paused}");
    assert!(!paused.contains("new final"));
    app.scroll_pane(Pane::Replies, Step::Bottom);
    let followed = draw(&app, 80, 18);
    assert!(followed.contains("new final"));
    assert!(!followed.contains("new output"));
    app.scroll_pane(Pane::Replies, Step::Top);
    app.view.as_mut().unwrap().replies.clear();
    let unavailable = draw(&app, 80, 18);
    assert!(unavailable.contains("source unavailable"));
    assert!(unavailable.contains("new final"));
    assert!(!unavailable.contains("new output"));
    app.scroll_pane(Pane::Replies, Step::Bottom);
    let empty = draw(&app, 80, 18);
    assert!(
        !empty.contains("alpha line") && !empty.contains("new final"),
        "{empty}"
    );
    assert!(!empty.contains("Exchange history unavailable"), "{empty}");
}

#[test]
fn append_and_resize_keep_source_anchor_without_reparsing_unchanged_text() {
    let inventory = crate::board::inventory::Inventory::default();
    let mut session = Session::default();
    let source = format!(
        "# Header\n\n{}",
        "界 e\u{301} 👩‍💻 long wrapped source ".repeat(20)
    );
    session.update(Some(reply("r", &source)));
    let look = Look::default();
    assert!(session.prepare(60, look, &inventory));
    let cached = session.rendered.as_ref().unwrap().mapped.lines.as_ptr();
    session.update(Some(reply("r", &source)));
    assert!(!session.prepare(60, look, &inventory));
    assert_eq!(
        cached,
        session.rendered.as_ref().unwrap().mapped.lines.as_ptr()
    );
    session.follow = false;
    session.anchor.select_visual(
        &session.rendered.as_ref().unwrap().anchor_text,
        &session.rendered.as_ref().unwrap().mapped.sources,
        4,
    );
    let source_line = session.anchor.source;
    session.update(Some(reply("r", &(source + "\n\nappended"))));
    assert!(session.change == Change::NewOutput);
    assert_eq!(session.anchor.source, source_line);
    for width in [60, 80, 100, 140, 160] {
        session.prepare(width, look, &inventory);
        let mapped = &session.rendered.as_ref().unwrap().mapped;
        let visual = session.anchor.visual(&mapped.sources).unwrap();
        assert_eq!(mapped.sources[visual], source_line);
        assert!(mapped.lines.iter().all(|line| {
            line.spans
                .iter()
                .map(|span| span.content.width())
                .sum::<usize>()
                <= width
        }));
    }
}

#[test]
fn reacquiring_same_request_keeps_readable_source_but_explicit_failure_does_not() {
    let mut session = Session::default();
    session.update(Some(reply("r", "known body")));
    session.prepare(80, Look::default(), &Default::default());
    let cache = session.rendered.as_ref().unwrap().mapped.lines.as_ptr();
    let mut loading = reply("r", "(reading reply…)");
    loading.acquired = false;
    loading.source = false;
    session.update(Some(loading.clone()));
    assert_eq!(session.reply.as_ref().unwrap().body, "known body");
    assert_eq!(
        session.rendered.as_ref().unwrap().mapped.lines.as_ptr(),
        cache
    );
    loading.acquired = true;
    loading.body = "(reply expired)".into();
    session.update(Some(loading));
    assert_eq!(session.reply.as_ref().unwrap().body, "(reply expired)");
    assert!(!session.reply.as_ref().unwrap().source);
}

#[test]
fn malicious_response_remains_inert_and_full_source_is_available() {
    let mut session = Session::default();
    let raw = "# \u{1b}]0;bad\u{7}Heading\u{202e}\n\n- **bold** and `code`\n\n```text\n\u{1b}[31mred\u{1b}[0m\n```\n[Colab](https://example.test/page)\nFINAL";
    session.update(Some(reply("r", raw)));
    for width in [40, 80, 120] {
        session.prepare(width, Look::default(), &Default::default());
        let mapped = &session.rendered.as_ref().unwrap().mapped;
        let text = mapped
            .lines
            .iter()
            .map(|line| {
                line.spans
                    .iter()
                    .map(|span| span.content.as_ref())
                    .collect::<String>()
            })
            .collect::<Vec<_>>()
            .join("\n");
        for expected in ["Heading", "bold", "code", "red", "Colab", "FINAL"] {
            assert!(text.contains(expected));
        }
        assert!(
            !text
                .chars()
                .any(|ch| ch.is_control() && ch != '\n' || ch == '\u{202e}')
        );
        let link = mapped
            .lines
            .iter()
            .flat_map(|line| &line.spans)
            .find(|span| span.content.contains("Colab"))
            .unwrap();
        assert!(
            link.style
                .add_modifier
                .contains(ratatui::style::Modifier::UNDERLINED)
        );
        assert_eq!(mapped.lines.len(), mapped.sources.len());
        assert_eq!(
            session.reply.as_ref().unwrap().body,
            raw,
            "escaping does not rewrite quote source"
        );
    }
}

#[test]
fn clicking_response_links_does_not_open_or_execute_destinations() {
    use ratatui::crossterm::event::{KeyModifiers, MouseButton, MouseEvent, MouseEventKind};
    for target in [
        "https://example.test/page",
        "tmt:jump/other",
        "javascript:alert(1)",
    ] {
        let mut app = workspace_fixture();
        app.view.as_mut().unwrap().replies[0]["response"] = json!(format!("[InertLink]({target})"));
        let selected = app.workspace.selected.clone();
        let mut terminal = Terminal::new(TestBackend::new(160, 36)).unwrap();
        terminal
            .draw(|frame| {
                crate::board::view::prepare(&mut app, frame.area());
                crate::board::view::render(frame, &app);
            })
            .unwrap();
        let buffer = terminal.backend().buffer();
        let (x, y) = (0..buffer.area.height)
            .find_map(|y| {
                let line: String = (0..buffer.area.width)
                    .map(|x| buffer[(x, y)].symbol())
                    .collect();
                line.find("InertLink")
                    .map(|x| (u16::try_from(line[..x].width()).unwrap(), y))
            })
            .expect("the response label is visibly painted");
        let pane = app.conversation.borrow().pane.expect("response pane");
        assert!(pane.contains((x, y).into()));
        assert_eq!(
            app.mouse(
                MouseEvent {
                    kind: MouseEventKind::Down(MouseButton::Left),
                    column: x,
                    row: y,
                    modifiers: KeyModifiers::NONE,
                },
                std::time::Instant::now()
            ),
            app::Effect::None,
            "{target}"
        );
        assert_eq!(app.workspace.selected, selected);
        assert!(app.input.is_none());
        assert!(app.menu.is_none());
    }
}

#[test]
fn narrow_response_header_keeps_source_and_choice_label_together() {
    use crate::labels::{Choose, Label, Supplied};
    let choose = Choose::parse(
        "digest",
        &json!({
            "kind":"choose", "options":[{"label":"Auto","value":"auto"}],
            "current":"auto", "argv":["digest", "member", "{value}"]
        }),
    )
    .unwrap();
    for (width, visible) in [(14, false), (15, true), (40, true)] {
        let mut app = workspace_fixture();
        app.labels = Supplied::from_rows(vec![(
            "digest".into(),
            [(
                crate::board::app::workspace::tests::MEMBER.into(),
                vec![Label {
                    text: "Auto".into(),
                    role: Role::Text,
                    action: Some(choose.clone()),
                }],
            )]
            .into(),
        )]);
        let screen = draw(&app, width, 24);
        assert_eq!(
            screen.contains("digest Auto ▾"),
            visible,
            "{width}: {screen}"
        );
        if !visible {
            assert!(
                !screen.contains("digest"),
                "a source cannot appear without its label"
            );
        }
        assert_eq!(app.chip_hits.borrow().len(), usize::from(visible));
        for (area, row) in app.chip_hits.borrow().iter() {
            assert_eq!(*row, app.selected);
            assert!(area.right() <= width);
        }
    }
}

#[test]
fn sender_identity_and_empty_selection_do_not_reuse_another_conversation() {
    let mut app = fixture();
    draw(&app, 80, 18);
    app.scroll_pane(Pane::Replies, Step::Top);
    app.view.as_mut().unwrap().me_id = Some("other owner".into());
    assert!(draw(&app, 80, 18).contains("alpha line 089"));
    assert_eq!(app.conversation.borrow().sessions.len(), 2);
    app.selected = 100;
    assert!(draw(&app, 80, 18).contains("Select an agent"));
    assert!(app.conversation.borrow().active.is_none());
}

#[test]
fn source_reader_opens_the_paused_response_and_rejects_stale_annotation() {
    use ratatui::crossterm::event::{Event, KeyCode, KeyEvent, KeyModifiers};
    let mut app = fixture();
    draw(&app, 80, 18);
    app.scroll_pane(Pane::Replies, Step::Top);
    app.view.as_mut().unwrap().replies[0] =
        json!({"recipientId":"a","requestId":"next","response":"replacement source"});
    draw(&app, 80, 18);
    app.view_row_reply();
    let event = |code, modifiers| Event::Key(KeyEvent::new(code, modifiers));
    app.reader_event(&event(KeyCode::Char('s'), KeyModifiers::NONE));
    let selected = app
        .row_details
        .reader
        .as_ref()
        .unwrap()
        .selection
        .as_ref()
        .unwrap();
    assert_eq!(selected.key.request, "ra");
    assert!(selected.source.as_str().starts_with("alpha line"));
    app.reader_event(&event(KeyCode::Char('a'), KeyModifiers::CONTROL));
    assert_eq!(
        app.reader_event(&event(KeyCode::Char('a'), KeyModifiers::NONE)),
        app::Effect::None
    );
    assert!(app.input.is_none());
    assert!(app.notice.as_deref().unwrap().contains("source changed"));
}

#[test]
fn membership_context_changes_do_not_invent_unread_output_or_reparse_source() {
    let inventory = crate::board::inventory::Inventory::default();
    let mut session = Session::default();
    session.update(Some(reply("r", "same immutable final")));
    session.prepare(80, Look::default(), &inventory);
    let cached = session.rendered.as_ref().unwrap().mapped.lines.as_ptr();
    session.follow = false;
    let mut moved = reply("r", "same immutable final");
    moved.key.as_mut().unwrap().squad = "another membership".into();
    session.update(Some(moved));
    assert!(session.change == Change::Current);
    assert!(!session.prepare(80, Look::default(), &inventory));
    assert_eq!(
        cached,
        session.rendered.as_ref().unwrap().mapped.lines.as_ptr()
    );
}

#[test]
fn shared_header_uses_runtime_not_vendor_and_preserves_colab_reference() {
    let mut app = fixture();
    app.references = crate::board::inventory::Inventory::from_listed(&Ok(json!({"identities":[
        {"id":"a","name":"alpha","runningDriver":"pi","resume":{"driver":"codex","model":"model-x","provider":"vendor-y"}}
    ]})));
    app.view.as_mut().unwrap().document["sections"][0]["rows"][0]["fields"]["link"] =
        json!("https://colab.example/page");
    let shown = draw(&app, 80, 24);
    assert!(shown.contains("pi · model-x"));
    assert!(shown.contains("https://colab.example/page"));
    assert!(!shown.contains("vendor-y") && !shown.contains("codex"));
    assert_eq!(app.references.agents["a"].runtime.as_deref(), Some("pi"));
    // The shared header uses the same precedence as the existing open action.
    app.view.as_mut().unwrap().document["sections"][0]["rows"][0]["fields"]["pr_link"] =
        json!("https://colab.example/review");
    let shown = draw(&app, 80, 24);
    assert!(shown.contains("https://colab.example/review"));
    assert!(!shown.contains("https://colab.example/page"));
}

#[test]
fn shared_header_marks_a_basic_driver_instead_of_hiding_the_runtime_line() {
    let mut app = fixture();
    let listed = |extra: serde_json::Value| {
        let mut row = json!({"id":"a","name":"alpha"});
        row.as_object_mut()
            .unwrap()
            .extend(extra.as_object().unwrap().clone());
        Ok(json!({"identities":[row]}))
    };
    app.references =
        crate::board::inventory::Inventory::from_listed(&listed(json!({"driverSupport":"basic"})));
    let shown = draw(&app, 80, 24);
    assert!(shown.contains("basic · –"), "{shown}");
    // Nothing observed and no basic marker: the line stays hidden, as before.
    app.references = crate::board::inventory::Inventory::from_listed(&listed(json!({})));
    assert!(!draw(&app, 80, 24).contains("basic"));
    // An observed runtime and model always win over the marker.
    app.references = crate::board::inventory::Inventory::from_listed(&listed(
        json!({"driverSupport":"basic","runningDriver":"pi","resume":{"model":"model-x"}}),
    ));
    let shown = draw(&app, 80, 24);
    assert!(
        shown.contains("pi · model-x") && !shown.contains("basic ·"),
        "{shown}"
    );
}

#[test]
fn conversation_prefers_latest_identity_result_across_room_contexts() {
    let mut app = fixture();
    app.view.as_mut().unwrap().replies[0]["submittedAtMs"] = json!(10);
    app.home_leads.replies = vec![json!({
        "requestId":"global-latest", "recipientId":"a", "submittedAtMs":20,
        "response":"latest across rooms"
    })];
    assert!(draw(&app, 80, 24).contains("latest across rooms"));
    let first = app.conversation_reply().unwrap();
    app.view.as_mut().unwrap().document["sections"][0]["rows"][0]["squad"] = json!("new-room");
    assert!(draw(&app, 80, 24).contains("latest across rooms"));
    let second = app.conversation_reply().unwrap();
    assert!(first.key.unwrap().same_source(&second.key.unwrap()));
    app.view.as_mut().unwrap().replies[0]["submittedAtMs"] = json!(30);
    app.view.as_mut().unwrap().replies[0]["response"] = json!("newer room receipt");
    assert!(draw(&app, 80, 24).contains("newer room receipt"));
}

#[test]
fn timer_counts_use_owner_uuid_and_distinguish_unknown_zero_and_stale() {
    use crate::board::cronboard::{test_cron, test_view};
    use tmt_ops::cron::{ClockStatus, Pause};
    let mut app = fixture();
    assert!(draw(&app, 80, 24).contains("◷ unknown"));
    let mut own = test_view("alpha", "first", None);
    own.job.owner_id = Some("a".into());
    let mut paused = crate::board::cronboard::test_views(2, "alpha", "first")[1].clone();
    paused.job.owner_id = Some("a".into());
    paused.job.pause = Some(Pause {
        by: "owner".into(),
        at_ms: 1,
    });
    let mut other = crate::board::cronboard::test_views(3, "alpha", "first")[2].clone();
    other.job.owner_id = Some("b".into());
    app.cron.replace(Ok(test_cron(
        vec![own, paused, other],
        ClockStatus::NoClock,
    )));
    assert!(draw(&app, 80, 24).contains("◷ 1/2"));
    app.cron.replace(Err("fixture acquisition failure".into()));
    assert!(draw(&app, 80, 24).contains("◷ unknown"));
    app.cron
        .replace(Ok(test_cron(vec![], ClockStatus::NoClock)));
    assert!(draw(&app, 40, 24).contains("◷ 0/0"));
}

fn workspace_fixture() -> App {
    let mut app = crate::board::app::workspace::tests::board();
    app.view.as_mut().unwrap().replies = vec![json!({
        "recipientId":crate::board::app::workspace::tests::MEMBER,
        "requestId":"req_44444444-4444-4444-8444-444444444444",
        "response":body("worker", 90)
    })];
    app
}

#[test]
fn link_preview_uses_effective_action_without_printing_inline_key_hints() {
    let mut app = workspace_fixture();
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
        .unwrap()["fields"]["link"] =
        json!(format!("https://example.test/{}", "long-path/".repeat(20)));
    let first = draw(&app, 60, 24);
    assert!(first.contains("https://example.test/"));
    assert!(!first.contains("(press ") && !first.contains("$link"));
    let path = std::env::temp_dir()
        .join(format!("ops-conversation-link-{}", std::process::id()))
        .join("ops.toml");
    std::fs::create_dir_all(path.parent().unwrap()).unwrap();
    for (text, expected) in [
        ("[bind]\no = 'copy custom'\n", "copy from the selected row"),
        ("", "https://example.test/"),
    ] {
        std::fs::write(&path, text).unwrap();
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
        let shown = draw(&app, 60, 24);
        assert!(shown.contains(expected), "{shown}");
        assert!(!shown.contains("(press ") && !shown.contains("$link"));
        let open = app.workspace_bindings()["o"].clone();
        match app.perform(&open) {
            crate::board::app::Effect::Act(crate::board::app::Request::Open { link, .. }) => {
                assert_eq!(
                    link,
                    format!("https://example.test/{}", "long-path/".repeat(20))
                )
            }
            crate::board::app::Effect::Act(crate::board::app::Request::Copy { text, .. }) => {
                assert_eq!(text, "custom")
            }
            other => panic!("effective authored action: {other:?}"),
        }
    }
    std::fs::remove_dir_all(path.parent().unwrap()).unwrap();
}

fn workspace(app: &mut App, width: u16, height: u16) {
    let mut terminal = Terminal::new(TestBackend::new(width, height)).unwrap();
    terminal
        .draw(|frame| {
            crate::board::view::prepare(app, frame.area());
            crate::board::view::render(frame, app);
        })
        .unwrap();
}

#[test]
fn returning_to_agents_keeps_uuid_and_link_while_only_observed_questions_are_discussed() {
    use crate::board::shell::OpsTab;
    use ratatui::crossterm::event::{KeyCode, KeyEvent, KeyModifiers};
    let mut app = workspace_fixture();
    crate::board::app::workspace::tests::observe_waiting_member(&mut app);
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
        .unwrap()["fields"]["link"] = json!("https://example.test/pr");
    let mut terminal = Terminal::new(TestBackend::new(160, 36)).unwrap();
    for (key, tab) in [
        ('1', OpsTab::Agents),
        ('2', OpsTab::Activity),
        ('1', OpsTab::Agents),
    ] {
        app.focus = 0;
        app.key(KeyEvent::new(KeyCode::Char(key), KeyModifiers::NONE));
        assert_eq!(app.shell.tab, tab);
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
            .chunks(160)
            .map(|row| row.iter().map(|cell| cell.symbol()).collect::<String>())
            .collect::<Vec<_>>()
            .join("\n");
        if tab == OpsTab::Activity {
            assert!(text.contains("Who can talk to whom"), "{text}");
            assert!(
                !text.contains("worker line 089"),
                "Activity shows rules without admitting Talk output"
            );
        } else if tab == OpsTab::Agents {
            assert!(
                text.contains("⏎ to message worker"),
                "the selected conversation remains open: {text}"
            );
            assert!(!text.contains("Loading recent pane output"), "{text}");
            assert!(
                text.contains("worker line 089"),
                "Talk retains the observed conversation"
            );
            assert_eq!(
                app.workspace_bindings()["o"].verb,
                crate::action::Verb::Open
            );
        } else {
            unreachable!()
        }
        if tab == OpsTab::Activity {
            assert_eq!(
                app.workspace.selected,
                Some(crate::board::workspace::OpsTarget::DigestAll)
            );
        } else {
            assert_eq!(app.workspace.selected.as_ref(), Some(&selected));
        }
        assert_eq!(
            app.conversation.borrow().pane.is_some(),
            tab == OpsTab::Agents,
            "only the Agents frame owns the Talk pane"
        );
    }
}

#[test]
fn response_wheel_uses_painted_viewport_independently_of_keyboard_focus() {
    use ratatui::crossterm::event::{KeyModifiers, MouseEvent, MouseEventKind};
    for layout in [
        crate::config::OpsLayout::Side,
        crate::config::OpsLayout::Stack,
    ] {
        for focus in [0, 1] {
            let mut app = workspace_fixture();
            app.view
                .as_mut()
                .unwrap()
                .home
                .as_mut()
                .unwrap()
                .workspace
                .preferences
                .layout = layout;
            app.focus = focus;
            workspace(&mut app, 160, 36);
            let selected = app.workspace.selected.clone();
            let keyboard = app.focused_pane();
            let rows = app.scrolls.offset(Pane::Rows);
            let pane = app.conversation.borrow().pane.unwrap();
            let latest = app.scrolls.offset(Pane::Replies);
            assert!(latest > 0);
            let wheel = |app: &mut App, kind| {
                app.mouse(
                    MouseEvent {
                        kind,
                        column: pane.x + 1,
                        row: pane.y + 1,
                        modifiers: KeyModifiers::NONE,
                    },
                    std::time::Instant::now(),
                )
            };
            assert_eq!(wheel(&mut app, MouseEventKind::ScrollUp), app::Effect::None);
            workspace(&mut app, 160, 36);
            let older = app.scrolls.offset(Pane::Replies);
            assert!(older < latest);
            assert_eq!(app.scrolls.offset(Pane::Rows), rows);
            assert_eq!(app.workspace.selected, selected);
            assert_eq!(app.focused_pane(), keyboard);
            assert_eq!(
                wheel(&mut app, MouseEventKind::ScrollDown),
                app::Effect::None
            );
            workspace(&mut app, 160, 36);
            assert!(app.scrolls.offset(Pane::Replies) > older);
            assert_eq!(app.workspace.selected, selected);
            assert_eq!(app.focused_pane(), keyboard);
        }
    }
}

#[test]
fn resize_keeps_one_editor_and_wheel_scrolls_response_without_changing_recipient() {
    use ratatui::crossterm::event::{KeyCode, KeyEvent, KeyModifiers, MouseEvent, MouseEventKind};
    let mut app = workspace_fixture();
    let selected = app.workspace.selected.clone();
    workspace(&mut app, 160, 36);
    app.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE));
    assert!(app.input.is_some());
    app.paste("draft 界 e\u{301}\nsecond line");
    let key = app.input.as_ref().unwrap().draft_key.clone();
    for (width, height) in [(160, 36), (100, 36), (80, 24), (60, 18), (140, 44)] {
        app.invalidate_frame_geometry();
        workspace(&mut app, width, height);
        let (editor, _) = app
            .input_viewport
            .get()
            .expect("visible editor after resize");
        assert!(!editor.is_empty());
        assert_eq!(editor.intersection(Rect::new(0, 0, width, height)), editor);
        assert_eq!(app.input.as_ref().unwrap().draft_key, key);
        assert_eq!(
            app.input.as_ref().unwrap().text,
            "draft 界 e\u{301}\nsecond line"
        );
    }
    let pane = app.conversation.borrow().pane.unwrap();
    let before = app.scrolls.offset(Pane::Replies);
    assert!(before > 0);
    app.mouse(
        MouseEvent {
            kind: MouseEventKind::ScrollUp,
            column: pane.x + 1,
            row: pane.y + 1,
            modifiers: KeyModifiers::NONE,
        },
        std::time::Instant::now(),
    );
    assert!(app.scrolls.offset(Pane::Replies) < before);
    assert_eq!(app.input.as_ref().unwrap().draft_key, key);
    assert_eq!(app.workspace.selected, selected);
    assert_eq!(app.focused(), Pane::Replies);
}

#[test]
fn focus_uses_held_identity_stat_tiles_and_uuid_fenced_details_action() {
    use ratatui::crossterm::event::{
        KeyCode, KeyEvent, KeyModifiers, MouseButton, MouseEvent, MouseEventKind,
    };
    let mut app = workspace_fixture();
    app.references = crate::board::inventory::Inventory::from_listed(&Ok(json!({"identities":[{
        "id":crate::board::app::workspace::tests::MEMBER,"name":"worker","runningDriver":"runtime-long-界","resume":{"model":"model-long-value"}
    }]})));
    let mut terminal = Terminal::new(TestBackend::new(160, 44)).unwrap();
    terminal
        .draw(|frame| {
            crate::board::view::prepare(&mut app, frame.area());
            crate::board::view::render(frame, &app);
        })
        .unwrap();
    let buffer = terminal.backend().buffer();
    let screen: String = buffer.content.iter().map(|cell| cell.symbol()).collect();
    assert!(screen.contains("worker  PRODUCT"));
    assert!(screen.contains("runtime-long-界") && screen.contains("model-long-value"));
    // The cells are the Measure view of the same agent.
    assert!(!screen.contains("TIMERS"));
    app.right_tab = crate::board::shell::RightTab::Measure;
    terminal
        .draw(|frame| {
            crate::board::view::prepare(&mut app, frame.area());
            crate::board::view::render(frame, &app);
        })
        .unwrap();
    let measure: String = terminal
        .backend()
        .buffer()
        .content
        .iter()
        .map(|cell| cell.symbol())
        .collect();
    for caption in ["TOK 1h", "STATE", "DIGEST", "TIMERS"] {
        assert!(measure.contains(caption));
    }
    app.right_tab = crate::board::shell::RightTab::Talk;
    terminal
        .draw(|frame| {
            crate::board::view::prepare(&mut app, frame.area());
            crate::board::view::render(frame, &app);
        })
        .unwrap();
    assert!(!screen.contains(" Details   Links "));
    assert!(
        app.conversation.borrow().header_hits.is_empty(),
        "retired inline controls grant no hits"
    );
    let selected = app.workspace.selected.clone().unwrap();
    // Observed values live under Measure/Actions rather than a default key.
    let action = crate::action::Action::parse("monitor-details").unwrap();
    app.perform(&action);
    assert_eq!(app.monitor_details.as_ref().unwrap().target, selected);
    assert!(app.input.is_none());
    assert_eq!(
        app.key(KeyEvent::new(KeyCode::Esc, KeyModifiers::NONE)),
        crate::board::app::Effect::None
    );
    assert!(app.monitor_details.is_none());
    assert_eq!(app.selected, 2);
    app.invalidate_frame_geometry();
    assert!(app.conversation.borrow().header_hits.is_empty());
    let click = MouseEvent {
        kind: MouseEventKind::Down(MouseButton::Left),
        column: 78,
        row: 9,
        modifiers: KeyModifiers::NONE,
    };
    app.mouse(click, std::time::Instant::now());
    assert!(
        app.monitor_details.is_none(),
        "an unpainted metadata cell grants no details authority"
    );
}

#[test]
fn shortened_or_missing_header_rows_never_publish_timer_or_details_hits() {
    for width in [1, 10, 13, 20, 40, 60, 100] {
        for height in [0, 1, 3, 6, 8, 18, 24, 44] {
            let app = workspace_fixture();
            let mut terminal = Terminal::new(TestBackend::new(width, height)).unwrap();
            terminal
                .draw(|frame| {
                    app.cron_scope_hits.borrow_mut().clear();
                    render(frame, &app, frame.area());
                })
                .unwrap();
            let buffer = terminal.backend().buffer();
            for hit in &app.conversation.borrow().header_hits {
                let painted: String = (hit.area.x..hit.area.right())
                    .map(|x| buffer[(x, hit.area.y)].symbol())
                    .collect();
                assert!(
                    painted == " Details " || painted == " Links ",
                    "{width}x{height}: {painted}"
                );
            }
            for hit in app.cron_scope_hits.borrow().iter() {
                let painted: String = (hit.area.x..hit.area.right())
                    .map(|x| buffer[(x, hit.area.y)].symbol())
                    .collect();
                assert!(
                    painted.contains('◷'),
                    "{width}x{height}: a replaced Response row cannot inherit timer authority: {painted}"
                );
            }
        }
    }
}

#[test]
fn compact_identity_hides_uuid_and_selected_host_action_survives_pane_focus() {
    use ratatui::crossterm::event::{KeyCode, KeyEvent, KeyModifiers};
    let mut app = workspace_fixture();
    for focused in [false, true] {
        if focused {
            app.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE));
        }
        workspace(&mut app, 100, 18);
        let mut terminal = Terminal::new(TestBackend::new(100, 18)).unwrap();
        terminal
            .draw(|frame| crate::board::view::render(frame, &app))
            .unwrap();
        let shown: String = terminal
            .backend()
            .buffer()
            .content
            .iter()
            .map(|cell| cell.symbol())
            .collect();
        assert!(shown.contains("tmux"));
        assert!(!shown.contains(crate::board::app::workspace::tests::MEMBER));
        assert_eq!(
            app.workspace_bindings()["z"].verb,
            crate::action::Verb::Jump
        );
        assert_eq!(
            app.workspace_bindings()["pageup"].verb,
            if focused {
                crate::action::Verb::Ui(crate::action::OpsUiAction::ScrollPageUp)
            } else {
                crate::action::Verb::Ui(crate::action::OpsUiAction::PageUp)
            }
        );
        if !focused {
            assert!(crate::board::app::workspace::tests::help_lists(&app, "z"));
        }
    }
}

#[test]
fn response_position_counts_retained_lines_rather_than_empty_viewport_cells() {
    const START: u64 = 1_791_600_000_000;
    for width in [160, 100] {
        let mut app = workspace_fixture();
        app.view.as_mut().unwrap().replies.clear();
        app.home_leads.replies.clear();
        let mut terminal = Terminal::new(TestBackend::new(width, 18)).unwrap();
        let mut frame = |app: &mut App, now: u64| {
            crate::status::with_now_ms(now, || {
                terminal
                    .draw(|frame| {
                        crate::board::view::prepare(app, frame.area());
                        crate::board::view::render(frame, app);
                    })
                    .unwrap();
            });
            terminal
                .backend()
                .buffer()
                .content
                .iter()
                .map(|cell| cell.symbol())
                .collect::<String>()
        };
        // Pending history is silent for the first 400 ms (R1), then it is loading.
        let first = frame(&mut app, START);
        assert!(!first.contains("Loading exchanges"), "{width}");
        assert!(!first.contains("Exchange history unavailable"));
        let screen = frame(&mut app, START + 400);
        let state = app.conversation.borrow();
        let identity = state.active.as_ref().expect("selected UUID session");
        let mapped = &state.sessions[identity].rendered.as_ref().unwrap().mapped;
        assert_eq!(
            mapped.lines.len(),
            1,
            "only the retained loading line is content"
        );
        assert_eq!(app.scrolls.offset(Pane::Replies), 0);
        assert!(
            !screen.contains("earlier"),
            "empty viewport cells are not retained lines"
        );
        assert!(screen.contains("Loading exchanges"));
        assert!(!screen.contains("Exchange history unavailable"));
        assert!(!screen.contains("Loading recent pane output"));
    }
}

#[test]
fn member_projection_keeps_exact_response_and_refresh_invalidates_only_the_display_cache() {
    let text = |lines: &[Line<'_>]| {
        lines
            .iter()
            .flat_map(|line| &line.spans)
            .map(|span| span.content.as_ref())
            .collect::<String>()
    };
    let raw = "Ask #tmt:alpha; keep #tmt:missing literal.";
    let mut inventory = crate::board::inventory::Inventory::from_listed(&Ok(
        json!({"identities":[{"id":"a","name":"Alpha","canonicalName":"alpha"}]}),
    ));
    let mut session = Session::default();
    session.update(Some(reply("raw-mention-request", raw)));
    assert!(session.prepare(80, Look::default(), &inventory));
    let display = text(&session.rendered.as_ref().unwrap().mapped.lines);
    assert!(display.contains("Ask Alpha; keep #tmt:missing literal."));
    assert_eq!(
        session.reply.as_ref().unwrap().body,
        raw,
        "exact reply/copy source remains original markup"
    );
    assert_eq!(
        session.reply.as_ref().unwrap().body,
        raw,
        "source line anchors are based on the original sanitized source"
    );
    assert_eq!(
        session
            .reply
            .as_ref()
            .unwrap()
            .key
            .as_ref()
            .unwrap()
            .request,
        "raw-mention-request"
    );
    assert!(
        !session.prepare(80, Look::default(), &inventory),
        "ordinary frames reuse the resolved render cache"
    );
    inventory = crate::board::inventory::Inventory::from_listed(&Ok(
        json!({"identities":[{"id":"a","name":"Renamed","canonicalName":"renamed"}]}),
    ));
    assert!(session.prepare(80, Look::default(), &inventory));
    assert!(
        text(&session.rendered.as_ref().unwrap().mapped.lines).contains("#tmt:alpha"),
        "a refreshed canonical name withdraws the old display link"
    );
    assert!(
        session
            .rendered
            .as_ref()
            .unwrap()
            .mapped
            .mentions
            .iter()
            .flatten()
            .next()
            .is_none()
    );
    assert_eq!(session.reply.as_ref().unwrap().body, raw);
}

#[test]
fn pane_output_is_neutral_bounded_and_never_a_request_source() {
    use crate::board::recent_responses::{Item, Observation};
    let mut session = Session::default();
    session.update(Some(reply(
        "real-request",
        "real exchange\nlast source line",
    )));
    session.transcript_context = transcript::Context {
        enabled: true,
        name: "alpha".into(),

        exchanges: transcript::Exchanges::Observed,
        output_ages: vec!["now".into()],
        ..Default::default()
    };
    session.pane_output = Observation::observed(vec![Item {
        response_id: None,
        provider: "codex".into(),
        text: "untrusted **pane**\r\nlast line\n".into(),
        ended_ms: 1000,
        truncated: true,
        original_bytes: 0,
        session: None,
    }]);
    let original = match &session.pane_output {
        Observation::Observed(items) => items[0].text.clone(),
        _ => unreachable!(),
    };
    for width in [20, 60, 140] {
        session.prepare(width, Look::default(), &Default::default());
        let rendered = session.rendered.as_ref().unwrap();
        let labels: Vec<_> = rendered
            .mapped
            .lines
            .iter()
            .map(ToString::to_string)
            .collect();
        let header = labels
            .iter()
            .position(|line| line.contains("untrusted"))
            .unwrap()
            - 1;
        assert!(!labels[header].contains("pane output"));
        for index in 0..labels.len() {
            if index >= header {
                assert!(session.response_key_at(index).is_none());
            } else if let Some((key, _)) = session.response_key_at(index) {
                assert_eq!(key.request, "real-request");
            }
        }
        if width >= 60 {
            assert!(labels[header].contains("alpha →") && labels[header].contains("in turn"));
        }
        assert!(
            labels
                .iter()
                .any(|line| line.starts_with("  ") && line.contains("untrusted"))
        );
        assert!(
            labels
                .iter()
                .map(|line| line.strip_prefix("  ").unwrap_or(line))
                .collect::<Vec<_>>()
                .join(" ")
                .split_whitespace()
                .collect::<Vec<_>>()
                .join(" ")
                .contains("answer truncated · full text in the agent's pane")
        );
        assert!(
            rendered
                .mapped
                .mentions
                .iter()
                .skip(header)
                .all(Vec::is_empty)
        );
    }
    assert_eq!(
        match &session.pane_output {
            Observation::Observed(items) => &items[0].text,
            _ => unreachable!(),
        },
        &original,
        "display never rewrites captured bytes"
    );
}

#[test]
fn pane_output_pending_unavailable_and_observed_empty_are_distinct() {
    use crate::board::recent_responses::Observation;
    let mut session = Session {
        transcript_context: transcript::Context {
            enabled: true,
            name: "alpha".into(),

            exchanges: transcript::Exchanges::Observed,
            output_ages: vec![],
            ..Default::default()
        },
        ..Default::default()
    };
    session.update(Some(reply("known", "known exchange")));
    session.prepare(60, Look::default(), &Default::default());
    let pending_lines: Vec<_> = session
        .rendered
        .as_ref()
        .unwrap()
        .mapped
        .lines
        .iter()
        .map(ToString::to_string)
        .collect();
    assert!(
        pending_lines
            .iter()
            .any(|line| line.contains("known exchange"))
    );
    assert!(
        !pending_lines
            .iter()
            .any(|line| line.contains("recent pane output"))
    );
    session.pane_output = Observation::observed(vec![]);
    session.rendered = None;
    session.prepare(60, Look::default(), &Default::default());
    assert_eq!(
        pending_lines,
        session
            .rendered
            .as_ref()
            .unwrap()
            .mapped
            .lines
            .iter()
            .map(ToString::to_string)
            .collect::<Vec<_>>(),
        "pending and observed-empty add nothing to known exchanges"
    );
    session.update(None);
    session.prepare(60, Look::default(), &Default::default());
    let empty_lines: Vec<_> = session
        .rendered
        .as_ref()
        .unwrap()
        .mapped
        .lines
        .iter()
        .map(ToString::to_string)
        .collect();
    assert!(
        empty_lines
            .iter()
            .any(|line| line.contains("(no response in loaded history)")),
        "{empty_lines:?}"
    );
    assert!(
        !empty_lines
            .iter()
            .any(|line| line.contains("Exchange history unavailable"))
    );
    session = Session {
        transcript_context: transcript::Context {
            enabled: true,
            name: "alpha".into(),
            exchanges: transcript::Exchanges::Observed,
            ..Default::default()
        },
        ..Default::default()
    };
    session.pane_output = Observation::Unavailable;
    session.prepare(60, Look::default(), &Default::default());
    assert_eq!(
        session
            .rendered
            .as_ref()
            .unwrap()
            .mapped
            .lines
            .iter()
            .map(ToString::to_string)
            .collect::<Vec<_>>(),
        [" Recent pane output unavailable"]
    );
    assert!(session.response_key_at(0).is_none());
    session.pane_output = Observation::observed(vec![]);
    // Pending history says nothing for the first 400 ms (one blank row keeps the
    // pane open), then it is loading; only a failed read is "unavailable".
    for (exchanges, shown) in [
        (transcript::Exchanges::Pending { loading: false }, Some("")),
        (
            transcript::Exchanges::Pending { loading: true },
            Some("Loading exchanges…"),
        ),
        (
            transcript::Exchanges::Failed,
            Some("Exchange history unavailable"),
        ),
    ] {
        session.transcript_context.exchanges = exchanges;
        session.rendered = None;
        session.prepare(60, Look::default(), &Default::default());
        let lines: Vec<_> = session
            .rendered
            .as_ref()
            .unwrap()
            .mapped
            .lines
            .iter()
            .map(ToString::to_string)
            .collect();
        assert_eq!(
            lines.first().map(|line| line.trim_start()),
            shown,
            "{lines:?}"
        );
    }
}

#[test]
fn ten_long_pane_outputs_share_scroll_follow_and_leave_real_exchange_reachable() {
    use crate::board::recent_responses::{Item, Observation};
    let mut app = fixture();
    app.view.as_mut().unwrap().document["sections"][0]["rows"][0]["id"] =
        json!("11111111-1111-4111-8111-111111111111");
    app.view.as_mut().unwrap().replies[0]["recipientId"] =
        json!("11111111-1111-4111-8111-111111111111");
    draw(&app, 80, 18);
    let key = app.pane_output_read().expect("visible exact UUID");
    app.apply_pane_output(
        key.clone(),
        Observation::observed(
            (0..10)
                .map(|index| Item {
                    response_id: None,
                    provider: "codex".into(),
                    text: format!("pane {index}\n{}\nend {index}", "long line\n".repeat(600)),
                    ended_ms: 1000 + index,
                    truncated: false,
                    original_bytes: 0,
                    session: None,
                })
                .collect(),
        ),
    );
    assert!(
        app.pane_output_read().is_none(),
        "one read per held observation"
    );
    let bottom = draw(&app, 80, 18);
    assert!(!bottom.contains("more lines"));
    assert!(bottom.contains("end 9"));
    app.scroll_pane(Pane::Replies, Step::Bottom);
    assert!(draw(&app, 80, 18).contains("end 9"));
    app.scroll_pane(Pane::Replies, Step::Top);
    assert!(draw(&app, 80, 18).contains("alpha line 000"));
    let offset = app.scrolls.offset(Pane::Replies);
    draw(&app, 60, 18);
    assert_eq!(
        app.scrolls.offset(Pane::Replies),
        offset,
        "resize does not resume follow"
    );
    app.scroll_pane(Pane::Replies, Step::Bottom);
    assert!(draw(&app, 60, 18).contains("end 9"));
    app.conversation.borrow_mut().refresh_pane_output();
    assert_eq!(app.pane_output_read(), Some(key));
}

#[test]
fn activity_does_not_admit_recent_talk_output() {
    let mut app = workspace_fixture();
    workspace(&mut app, 160, 36);
    let key = app
        .pane_output_read()
        .expect("Agents admits the selected UUID");
    app.apply_pane_output(
        key,
        crate::board::recent_responses::Observation::observed(vec![
            crate::board::recent_responses::Item {
                response_id: None,
                provider: "codex".into(),
                text: "Agents-only pane capture".into(),
                ended_ms: 1000,
                truncated: false,
                original_bytes: 0,
                session: None,
            },
        ]),
    );
    let agents = frame_words(&workspace_frame(&app));
    assert!(agents.contains("Agents-only pane capture"), "{agents}");
    assert_eq!(
        app.perform(&crate::action::Action::parse("activity").unwrap()),
        app::Effect::None
    );
    let activity = frame_words(&workspace_frame(&app));
    assert!(activity.contains("Agents by TOK"), "{activity}");
    assert!(activity.contains("Rules"), "{activity}");
    assert!(!activity.contains("Agents-only pane capture"));
    assert!(
        app.pane_output_read().is_none(),
        "Activity is not a conversation read owner"
    );
    assert!(matches!(
        app.selected_read(),
        Some(crate::board::refresh::SelectedRead::Orchestration(_))
    ));
}

#[test]
fn pane_output_uses_the_exchange_header_time_format() {
    use crate::board::recent_responses::{Item, Observation};
    for (age, expected) in [
        ("now", "now"),
        ("–", "—"),
        ("—", "—"),
        ("1m", "1m ago"),
        ("6h", "6h ago"),
    ] {
        assert_eq!(exchange::age_stamp(age), expected);
    }
    crate::status::with_now_ms(30_000_000, || {
        let app = workspace_fixture();
        let row = json!({"id":"11111111-1111-4111-8111-111111111111","name":"alpha"});
        let mut session = Session {
            pane_output: Observation::observed(vec![Item {
                response_id: None,
                provider: "codex".into(),
                text: "pane body".into(),
                ended_ms: 8_400_000,
                truncated: false,
                original_bytes: 0,
                session: None,
            }]),
            ..Default::default()
        };
        session.transcript_context(&app, &row, None);
        session.prepare(60, Look::default(), &Default::default());
        assert!(
            session
                .rendered
                .as_ref()
                .unwrap()
                .mapped
                .lines
                .iter()
                .any(|line| line.width() == 60 && line.to_string().contains("in turn · 6h ago"))
        );
    });
}

#[test]
fn grouped_wrap_keeps_the_full_body_and_invalidates_only_layout_not_source() {
    let mut session = Session::default();
    let inventory = Default::default();
    let raw = "abcdefghijklmnopqrstuvwxyz0123456789";
    session.update(Some(reply("grouped-width", raw)));
    for width in [8, 16, 40] {
        assert!(session.prepare(width, Look::default(), &inventory));
        let rendered = session.rendered.as_ref().unwrap();
        let body = rendered
            .copy
            .rows
            .iter()
            .filter(|row| row.at.is_some())
            .map(|row| row.shown.as_str())
            .collect::<String>();
        assert_eq!(body, raw);
        assert!(
            rendered
                .mapped
                .lines
                .iter()
                .all(|line| line.width() <= width)
        );
        assert_eq!(session.reply.as_ref().unwrap().body, raw);
        assert_eq!(
            session
                .response_key_at(rendered.mapped.sources[1])
                .unwrap()
                .0
                .request,
            "grouped-width"
        );
        assert!(!session.prepare(width, Look::default(), &inventory));
        assert!(
            !session.prepare(width, Look::default(), &inventory),
            "all placements share the same cache"
        );
    }
}

/// Whether every session follows new output, for tests that drive an App.
pub(in crate::board) fn set_follow(app: &App, follow: bool) {
    for session in app.conversation.borrow_mut().sessions.values_mut() {
        session.follow = follow;
    }
}

/// Overwrites the age string every held reply was built with.
pub(in crate::board) fn set_built_age(app: &App, age: &str) {
    for session in app.conversation.borrow_mut().sessions.values_mut() {
        if let Some(reply) = session.reply.as_mut() {
            reply.age = age.into();
        }
    }
}

#[test]
fn bare_and_at_only_sources_invalidate_on_inventory_change_without_acquiring_authority() {
    use crate::board::{
        inventory::Inventory,
        recent_responses::{Item, Observation},
    };
    let inventory = Inventory::from_listed(&Ok(json!({"identities":[
        {"id":"a", "name":"Night", "canonicalName":"night-2"}
    ]})));
    let mut session = Session::default();
    session.update(Some(reply("r", "ask @night-2 or night-2")));
    session.transcript_context = transcript::Context {
        enabled: true,
        name: "reader".into(),
        exchanges: transcript::Exchanges::Observed,
        ..Default::default()
    };
    session.pane_output = Observation::observed(vec![Item {
        response_id: None,
        provider: "codex".into(),
        text: "output asks night-2".into(),
        ended_ms: 1,
        truncated: false,
        original_bytes: 0,
        session: None,
    }]);
    assert!(session.prepare(80, Look::default(), &inventory));
    assert!(!session.prepare(80, Look::default(), &inventory));
    let rendered = session.rendered.as_ref().unwrap();
    assert_eq!(rendered.mapped.mentions.iter().flatten().count(), 3);
    let pane = rendered
        .mapped
        .lines
        .iter()
        .position(|line| line.to_string().contains("output asks"))
        .unwrap();
    assert_eq!(rendered.mapped.mentions[pane].len(), 1);
    assert!(
        session
            .response_key_at(rendered.mapped.sources[pane])
            .is_none()
    );
    assert_eq!(
        session.reply.as_ref().unwrap().body,
        "ask @night-2 or night-2"
    );
    let unavailable = Inventory {
        error: Some("unavailable".into()),
        ..Default::default()
    };
    assert!(session.prepare(80, Look::default(), &unavailable));
    assert!(
        session
            .rendered
            .as_ref()
            .unwrap()
            .mapped
            .mentions
            .iter()
            .all(Vec::is_empty)
    );
}

/// A conversation with nothing held, drawn at `now`, as one string.
fn empty_conversation_at(app: &mut App, now: u64) -> String {
    let mut terminal = Terminal::new(TestBackend::new(120, 24)).unwrap();
    crate::status::with_now_ms(now, || {
        terminal
            .draw(|frame| {
                crate::board::view::prepare(app, frame.area());
                crate::board::view::render(frame, app);
            })
            .unwrap();
    });
    terminal
        .backend()
        .buffer()
        .content
        .iter()
        .map(|cell| cell.symbol())
        .collect()
}

fn empty_workspace_fixture() -> App {
    let mut app = workspace_fixture();
    app.view.as_mut().unwrap().replies.clear();
    app.home_leads.replies.clear();
    app
}

#[test]
fn a_members_own_finals_answer_settles_the_placeholder_without_the_shared_page() {
    const START: u64 = 1_791_600_000_000;
    for (answer, expected, absent) in [
        (
            Ok(vec![]),
            "(no response in loaded history)",
            "Exchange history unavailable",
        ),
        (
            Err("unreachable".to_owned()),
            "Exchange history unavailable",
            "(no response in loaded history)",
        ),
    ] {
        let mut app = empty_workspace_fixture();
        assert!(!empty_conversation_at(&mut app, START).contains("Loading exchanges"));
        let pending = empty_conversation_at(&mut app, START + 400);
        assert!(
            pending.contains("Loading exchanges"),
            "pending, then loading"
        );
        let key = app
            .conversation_finals()
            .expect("the selected member has an agent finals key");
        app.apply_finals(key, answer);
        assert!(
            matches!(
                app.exchanges_read(app.conversation_finals().as_ref()),
                crate::board::row_detail::ExchangesRead::Observed
                    | crate::board::row_detail::ExchangesRead::Failed
            ),
            "read state after the answer"
        );
        let screen = empty_conversation_at(&mut app, START + 401);
        {
            let state = app.conversation.borrow();
            let session = &state.sessions[state.active.as_ref().unwrap()];
            assert!(
                matches!(
                    session.transcript_context.exchanges,
                    transcript::Exchanges::Observed | transcript::Exchanges::Failed
                ),
                "context after the answer"
            );
        }
        assert!(
            screen.contains(expected),
            "{expected}\n{}",
            screen
                .as_bytes()
                .chunks(120)
                .map(|c| String::from_utf8_lossy(c).into_owned())
                .collect::<Vec<_>>()
                .join("\n")
        );
        assert!(!screen.contains(absent), "{absent}");
        assert!(!screen.contains("Loading exchanges"));
    }
}

#[test]
fn pending_history_never_hides_or_sits_beside_held_messages() {
    const START: u64 = 1_791_600_000_000;
    let mut app = workspace_fixture();
    let first = empty_conversation_at(&mut app, START);
    let later = empty_conversation_at(&mut app, START + 5_000);
    for screen in [first, later] {
        assert!(screen.contains("worker line 000") || screen.contains("worker line 089"));
        assert!(!screen.contains("Loading exchanges"));
        assert!(!screen.contains("Exchange history unavailable"));
    }
}

#[test]
fn the_loading_line_is_scheduled_for_its_instant_and_not_before() {
    const START: u64 = 1_791_600_000_000;
    let mut app = empty_workspace_fixture();
    app.view
        .as_mut()
        .unwrap()
        .home
        .as_mut()
        .unwrap()
        .workspace
        .preferences
        .motion_off = true;
    empty_conversation_at(&mut app, START);
    let marks = |app: &App, now| crate::board::view::time_marks(app, now);
    assert_ne!(
        marks(&app, START),
        marks(&app, START + 400),
        "a repaint is due when the delay ends"
    );
    assert_eq!(marks(&app, START), marks(&app, START + 399));
}

fn loading_workspace() -> App {
    let mut app = crate::board::app::workspace::tests::board();
    let member = crate::board::app::workspace::tests::MEMBER;
    app.view.as_mut().unwrap().replies = vec![json!({
        "recipientId":member,"requestId":"loaded-thread","submittedAtMs":crate::status::now_ms() - 60_000,
        "status":"retained"
    })];
    app.selected_request = crate::board::refresh::SelectedRequest::Ready(None);
    app
}

fn workspace_frame(app: &App) -> ratatui::buffer::Buffer {
    let _no_commands = crate::runner::forbid_commands();
    let mut terminal = Terminal::new(TestBackend::new(160, 36)).unwrap();
    terminal
        .draw(|frame| crate::board::view::render(frame, app))
        .unwrap();
    terminal.backend().buffer().clone()
}

fn frame_words(buffer: &ratatui::buffer::Buffer) -> String {
    buffer.content.iter().map(|cell| cell.symbol()).collect()
}

#[test]
fn first_open_paints_one_centred_loading_mark_then_one_complete_projection() {
    let mut app = loading_workspace();
    let first = workspace_frame(&app);
    let words = frame_words(&first);
    assert_eq!(words.matches("Loading conversation…").count(), 1, "{words}");
    assert!(!words.contains("reading reply"));
    assert!(!words.contains("no response in loaded history"));
    assert!(!words.contains("refreshing"));
    assert!(
        app.scrolls.visible(crate::config::Pane::Replies),
        "loading paint admits its read"
    );
    let area = app.scrolls.area(crate::config::Pane::Replies).unwrap();
    let label: Vec<_> = "Loading conversation…"
        .chars()
        .map(|c| c.to_string())
        .collect();
    let first_cell = first
        .content
        .windows(label.len())
        .position(|cells| {
            cells
                .iter()
                .zip(&label)
                .all(|(cell, wanted)| cell.symbol() == wanted)
        })
        .unwrap();
    let x = (first_cell % 160) as u16;
    let y = (first_cell / 160) as u16;
    assert_eq!(
        x,
        area.x + (area.width - "Loading conversation…".width() as u16) / 2
    );
    assert_eq!(y, area.y + area.height.saturating_sub(1) / 2);
    let plan = app
        .conversation_read()
        .expect("the first paint starts the selected read");
    let completed = plan.test_projection(
        "Full exact response\nwith its last line",
        Some("provider output"),
    );
    app.apply_conversation(plan, completed);
    let after = frame_words(&workspace_frame(&app));
    assert!(after.contains("Full exact response"), "{after}");
    assert!(after.contains("with its last line"));
    assert!(!after.contains("Loading conversation"));
    assert!(!after.contains("reading reply"));
    assert!(!after.contains("refreshing"));
    assert!(
        app.conversation_read().is_none(),
        "one publication completes the refresh"
    );
}

#[test]
fn a_local_send_paints_during_managed_history_acquisition_before_and_after_escape() {
    use crate::board::app::Effect;
    use ratatui::crossterm::event::{KeyCode, KeyEvent, KeyModifiers};
    for retained in [false, true] {
        let mut app = if retained {
            settled_workspace()
        } else {
            loading_workspace()
        };
        workspace_frame(&app);
        if retained {
            app.observe_cursor(Some(5));
        }
        app.conversation_read().expect("history remains in flight");
        assert_eq!(
            app.perform(&crate::action::Action::parse("talk").unwrap()),
            Effect::None
        );
        assert_eq!(
            app.paste("Local send during history acquisition"),
            Effect::None
        );
        let Effect::Act(request) = app.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE))
        else {
            panic!("the message must dispatch");
        };
        assert!(
            app.outgoing_ticket(&request).is_some(),
            "dispatch owns a local entry"
        );
        app.in_flight += 1;
        for close in [false, true] {
            if close {
                app.key(KeyEvent::new(KeyCode::Esc, KeyModifiers::NONE));
            }
            let selected_state = std::mem::discriminant(&app.selected_request);
            let selected_plan = app.selected_request.conversation().cloned();
            let words = frame_words(&workspace_frame(&app));
            assert_eq!(
                words
                    .matches("Local send during history acquisition")
                    .count(),
                1,
                "retained={retained}, closed={close}: {words}"
            );
            assert!(!words.contains("Loading conversation…"), "{words}");
            assert!(!words.contains("Nothing sent."), "{words}");
            let identity = app.conversation.borrow().active.clone().unwrap();
            let lines = app.conversation.borrow().sessions[&identity]
                .rendered
                .as_ref()
                .unwrap()
                .mapped
                .lines
                .as_ptr();
            workspace_frame(&app);
            assert_eq!(
                lines,
                app.conversation.borrow().sessions[&identity]
                    .rendered
                    .as_ref()
                    .unwrap()
                    .mapped
                    .lines
                    .as_ptr(),
                "an unchanged Retained paint reuses its mapped allocation"
            );
            assert_eq!(
                selected_state,
                std::mem::discriminant(&app.selected_request)
            );
            assert_eq!(
                selected_plan.as_ref(),
                app.selected_request.conversation(),
                "painting does not publish or restart a selected read"
            );
            if retained {
                assert!(words.contains("Held response"), "{words}");
            }
        }
    }
}

const SPINNER_GLYPHS: [char; 10] = ['⠋', '⠙', '⠹', '⠸', '⠼', '⠴', '⠦', '⠧', '⠇', '⠏'];

/// A workspace whose conversation is shown, read once, and not due for any read.
fn settled_workspace() -> App {
    let mut app = loading_workspace();
    app.view
        .as_mut()
        .unwrap()
        .home
        .as_mut()
        .unwrap()
        .workspace
        .preferences
        .motion_off = true;
    workspace_frame(&app);
    let plan = app.conversation_read().unwrap();
    app.apply_conversation(
        plan.clone(),
        plan.test_projection("Held response\nsecond source line", Some("held provider")),
    );
    workspace_frame(&app);
    app.observe_cursor(Some(4));
    for _ in 0..3 {
        workspace_frame(&app);
        let Some(plan) = app.conversation_read() else {
            break;
        };
        app.apply_conversation(
            plan.clone(),
            plan.test_projection("Held response", Some("held")),
        );
    }
    assert!(app.conversation_read().is_none(), "settled: nothing is due");
    app
}

fn frame_at(app: &App, now_ms: u64) -> String {
    frame_words(&crate::status::with_now_ms(now_ms, || workspace_frame(app)))
}

fn has_spinner(words: &str) -> bool {
    words.chars().any(|c| SPINNER_GLYPHS.contains(&c))
}

#[test]
fn an_unchanged_cursor_with_a_slow_pane_read_reads_no_sources_and_never_paints_a_spinner() {
    let mut app = settled_workspace();
    let target = app.conversation_target().unwrap();
    // A board refresh arrives: pane output goes stale on every snapshot, the cursor does not move.
    app.conversation.borrow_mut().refresh_pane_output();
    app.observe_cursor(Some(4));
    let now = 1_791_600_000_000;
    assert!(!has_spinner(&frame_at(&app, now)));
    let plan = app
        .conversation_read()
        .expect("pane output is read each refresh");
    assert!(
        !plan.test_reads_sent(),
        "no requests.show round for an unchanged source"
    );
    assert_eq!(app.conversation_refresh(&target), Refresh::Current);
    // The pane read never completes in this test: however long it takes, nothing paints.
    for later in [100, 1_000, 60_000] {
        let words = frame_at(&app, now + later);
        assert!(!has_spinner(&words), "{later} ms: {words}");
        assert!(!words.contains("refreshing"), "{later} ms");
        assert!(words.contains("Held response"), "held content stays");
    }
}

#[test]
fn a_moved_cursor_reads_once_and_shows_the_spinner_only_after_the_delay() {
    let mut app = settled_workspace();
    app.conversation.borrow_mut().refresh_pane_output();
    app.observe_cursor(Some(5));
    let target = app.conversation_target().unwrap();
    assert_eq!(app.conversation_refresh(&target), Refresh::Retained);
    let now = 1_791_600_000_000;
    let delay = crate::board::view::SPINNER_DELAY.as_millis() as u64;
    assert!(!has_spinner(&frame_at(&app, now)), "first paint is silent");
    assert!(
        !has_spinner(&frame_at(&app, now + delay - 1)),
        "still inside the delay"
    );
    let shown = frame_at(&app, now + delay);
    assert!(has_spinner(&shown), "{shown}");
    assert!(!shown.contains("refreshing"));
    assert!(shown.contains("Held response"), "held content never moves");

    assert!(app.conversation_read().unwrap().test_reads_sent());
}

#[test]
fn the_response_rule_carries_the_same_delayed_spinner() {
    let mut app = settled_workspace();
    let view = app.view.as_mut().unwrap();
    view.look = crate::look::Look::default();
    view.home.as_mut().unwrap().workspace.squad_looks.clear();
    app.observe_cursor(Some(5));
    let now = 1_791_600_000_000;
    let delay = crate::board::view::SPINNER_DELAY.as_millis() as u64;
    let rule_at = |at: u64| {
        let mut terminal = Terminal::new(TestBackend::new(100, 30)).unwrap();
        crate::status::with_now_ms(at, || {
            terminal
                .draw(|frame| render(frame, &app, frame.area()))
                .unwrap();
        });
        frame_words(terminal.backend().buffer())
    };
    let early = rule_at(now);
    assert!(early.contains("Response · "), "{early}");
    assert!(
        !early.contains("refreshing") && !has_spinner(&early),
        "{early}"
    );
    let late = rule_at(now + delay);
    assert!(late.contains("Response · "), "{late}");
    let glyph = crate::board::view::feedback_glyph(now + delay, true);
    assert!(late.contains(&format!(" · {glyph}")), "{late}");
    assert!(!late.contains("refreshing"));
}

#[test]
fn the_refresh_glyph_turns_on_the_shared_tick_and_holds_still_without_motion() {
    let mut app = settled_workspace();
    let view = app.view.as_mut().unwrap();
    view.look = crate::look::Look::default();
    view.home.as_mut().unwrap().workspace.squad_looks.clear();
    app.observe_cursor(Some(5));
    let start = 1_791_600_000_000;
    let after = start + crate::board::view::SPINNER_DELAY.as_millis() as u64;
    let tick = 80;
    let glyph_at = |app: &App, at: u64| {
        frame_at(app, at)
            .chars()
            .find(|c| SPINNER_GLYPHS.contains(c))
    };
    frame_at(&app, start);
    let first = glyph_at(&app, after).expect("spinner after the delay");
    let next = glyph_at(&app, after + tick).expect("spinner on the next tick");
    assert_ne!(first, next, "the glyph advances on the shared tick");
    let wait = crate::board::view::feedback_wait(&app, after + tick);
    assert!(wait.is_some_and(|wait| wait <= std::time::Duration::from_millis(tick)));

    app.view
        .as_mut()
        .unwrap()
        .home
        .as_mut()
        .unwrap()
        .reduced_motion = true;
    app.frame_clocks.borrow_mut().clear();
    assert_eq!(glyph_at(&app, after), Some('⠹'));
    assert_eq!(
        glyph_at(&app, after + tick),
        Some('⠹'),
        "no motion: held glyph"
    );
    assert_eq!(crate::board::view::feedback_wait(&app, after + tick), None);
}

#[test]
fn a_fast_read_paints_no_spinner_at_all() {
    let mut app = settled_workspace();
    app.observe_cursor(Some(6));
    let now = 1_791_600_000_000;
    assert!(!has_spinner(&frame_at(&app, now)));
    let plan = app.conversation_read().unwrap();
    app.apply_conversation(
        plan.clone(),
        plan.test_projection("Held response", Some("held")),
    );
    for later in [0, 50, 5_000] {
        assert!(!has_spinner(&frame_at(&app, now + later)), "{later} ms");
    }
}

#[test]
fn retained_open_keeps_content_and_source_mapping_until_the_single_refresh_publication() {
    let mut app = loading_workspace();
    workspace_frame(&app);
    let plan = app.conversation_read().unwrap();
    app.apply_conversation(
        plan.clone(),
        plan.test_projection("Held response\nsecond source line", Some("held provider")),
    );
    workspace_frame(&app);
    let target = app.conversation_target().unwrap();
    let identity = (
        app.view.as_ref().unwrap().me_id.clone(),
        crate::board::app::workspace::tests::MEMBER.to_owned(),
    );
    app.scrolls.scroll(
        crate::config::Pane::Replies,
        crate::board::scroll::Step::Top,
    );
    app.conversation
        .borrow_mut()
        .sessions
        .get_mut(&identity)
        .unwrap()
        .follow = false;
    let before_sources = app.conversation.borrow().sessions[&identity]
        .rendered
        .as_ref()
        .unwrap()
        .anchor_sources
        .clone();
    app.refresh_sent();
    app.conversation.borrow_mut().refresh_pane_output();
    assert!(matches!(
        app.conversation_refresh(&target),
        Refresh::Retained
    ));
    let held = frame_words(&workspace_frame(&app));
    assert!(held.contains("Held response"), "{held}");
    assert!(
        !held.contains("refreshing"),
        "a word no longer marks a refresh"
    );
    let late = frame_at(&app, crate::status::now_ms() + 1_000);
    assert!(
        has_spinner(&late),
        "the spinner follows once the delay has passed"
    );
    assert!(!held.contains("Loading conversation"));
    assert!(!held.contains("reading reply"));
    assert_eq!(
        app.conversation.borrow().sessions[&identity]
            .rendered
            .as_ref()
            .unwrap()
            .anchor_sources,
        before_sources
    );
    let plan = app.conversation_read().unwrap();
    app.apply_conversation(
        plan.clone(),
        plan.test_projection(
            "not a replacement for an acquired source",
            Some("fresh provider output"),
        ),
    );
    let fresh = frame_words(&workspace_frame(&app));
    assert!(fresh.contains("Held response"));
    assert!(fresh.contains("fresh provider output"), "{fresh}");
    assert!(!fresh.contains("refreshing"));
    assert!(!fresh.contains("Loading conversation"));
    assert!(!fresh.contains("reading reply"));
    assert!(
        !app.conversation.borrow().sessions[&identity].follow,
        "refresh preserves reading position"
    );
}

#[test]
fn notes_sources_follow_message_ids_not_equal_text_and_keep_pane_observations_distinct() {
    use crate::board::{
        recent_responses::{Item, Observation},
        row_detail::{Capture, Sent},
    };
    let mut first = reply("first-request", "same https://example.com/a_b");
    first.at_ms = Some(1_000);
    let mut second = reply("second-request", "same https://example.com/a_b");
    second.at_ms = Some(2_000);
    let mut session = Session {
        finals: vec![first, second],
        sent: vec![Sent {
            request: "sent-request".into(),
            at_ms: 1_500,
            text: "sent https://example.com/a_b".into(),
            truncated: false,
            capture: Some(Capture::Answered {
                response_id: None,
                text: "captured https://example.com/a_b".into(),
                truncated: false,
                provider: "codex".into(),
                ended_ms: 2_500,
                bound_ms: Some(1_500),
                settled_ms: Some(2_500),
            }),
            message_state_label: None,
            can_send_now: false,
            working: false,
            keep_reply: None,
        }],
        pane_output: Observation::observed(vec![Item {
            response_id: None,
            provider: "codex".into(),
            text: "pane https://example.com/a_b".into(),
            ended_ms: 3_000,
            truncated: false,
            original_bytes: 0,
            session: None,
        }]),
        transcript_context: transcript::Context {
            enabled: true,
            name: "alpha".into(),
            member: "member-id".into(),
            reader: "Owner".into(),
            exchanges: transcript::Exchanges::Observed,
            ..Default::default()
        },
        ..Default::default()
    };
    session.prepare(100, Look::default(), &Default::default());
    let rendered = session.rendered.as_ref().unwrap();
    let rows: Vec<_> = rendered
        .mapped
        .lines
        .iter()
        .enumerate()
        .filter(|(_, line)| line.to_string().contains("https://example.com/a_b"))
        .map(|(line, text)| {
            (
                text.to_string(),
                rendered.note_sources.at(rendered.anchor_sources[line]),
            )
        })
        .collect();
    assert_eq!(rows.len(), 5, "{rows:?}");
    let same: Vec<_> = rows
        .iter()
        .filter(|(text, _)| text.contains("same "))
        .collect();
    assert!(same[0].1.body().contains("request first-request"));
    assert!(same[1].1.body().contains("request second-request"));
    let source = |marker: &str| {
        rows.iter()
            .find(|(text, _)| text.contains(marker))
            .unwrap()
            .1
            .body()
    };
    assert!(source("sent ").contains("Owner · message · request sent-request"));
    assert!(
        source("captured ")
            .contains("alpha · turn output · request sent-request · 1970-01-01T00:00:02.5Z")
    );
    assert!(source("pane ").contains("alpha · reply · member member-id · provider codex"));
    session.pane_output = Observation::Unavailable;
    session.rendered = None;
    session.prepare(100, Look::default(), &Default::default());
    let rendered = session.rendered.as_ref().unwrap();
    let status = rendered
        .mapped
        .lines
        .iter()
        .position(|line| line.to_string().contains("Recent pane output unavailable"))
        .unwrap();
    assert_eq!(
        rendered.note_sources.at(status).body(),
        "Source: unavailable"
    );
}

#[test]
fn the_reply_reader_follows_the_close_rule() {
    let open = || {
        let mut app = fixture();
        draw(&app, 80, 18);
        app.scroll_pane(Pane::Replies, Step::Top);
        app.view_row_reply();
        app
    };
    crate::board::home::tests::dialog_dismiss::assert_close_rule(
        &mut open(),
        &mut open(),
        crate::board::app::Overlay::ReplyReader,
    );
}
