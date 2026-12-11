use super::*;
use crate::{
    board::{
        app::{App, Effect, Request, workspace::tests::board},
        workspace::OpsTarget,
    },
    checklist::{Applied, Code, Error, model::Stamp},
};
use ratatui::{
    Terminal,
    backend::TestBackend,
    crossterm::event::{KeyCode, KeyEvent, KeyModifiers, MouseButton, MouseEvent, MouseEventKind},
};

fn press(app: &mut App, code: KeyCode) -> Effect {
    app.key(KeyEvent::new(code, KeyModifiers::NONE))
}

fn press_with(app: &mut App, code: KeyCode, modifiers: KeyModifiers) -> Effect {
    app.key(KeyEvent::new(code, modifiers))
}

fn type_text(app: &mut App, text: &str) {
    for ch in text.chars() {
        press(app, KeyCode::Char(ch));
    }
}

/// A board with a member selected whose list Core has answered with these items.
fn read_with(items: Vec<ItemView>) -> (App, Key) {
    let mut app = board();
    let index = app
        .workspace_rows()
        .iter()
        .position(|row| matches!(row.target, OpsTarget::Member { .. }))
        .expect("the fixture has a member");
    app.select(index);
    let key = app.conversation_checklist_key().expect("a squad member");
    app.notes = State::reading();
    let now = Instant::now();
    let task = app.notes.offer(Some(&key), now).unwrap();
    let answer = Completed {
        key: task.key.clone(),
        epoch: task.epoch,
        outcome: Outcome::Read {
            preview: Ok(preview(items)),
            activity: activity::Read::default(),
        },
    };
    app.finished_notes(answer, now);
    (app, key)
}

pub(in crate::board) const REFERENCE_SCENES: &[&str] = &[
    "notes-reference-completion",
    "notes-reference-menu",
    "work-reference-menu",
    "notes-reference-draft",
];

pub(in crate::board) fn reference_case(
    scene: &str,
    look: crate::look::Look,
    width: u16,
    height: u16,
) -> App {
    let mut release = todo(1);
    release.item.id = Id::parse("a72c3333-3333-4333-8333-333333333301").unwrap();
    release.item.content.title = "Check release notes".into();
    let mut package = todo(2);
    package.item.id = Id::parse("d0413333-3333-4333-8333-333333333302").unwrap();
    package.item.content.title = "Verify package".into();
    let (mut app, key) = read_with(vec![release, package]);
    let view = app.view.as_mut().unwrap();
    view.look = look;
    view.home.as_mut().unwrap().workspace.squad_looks.clear();
    match scene {
        "notes-reference-completion" | "colab-page-picker" | "colab-todo-picker" => {
            work_references(&mut app);
            press(&mut app, KeyCode::Enter);
            type_text(
                &mut app,
                if scene == "colab-todo-picker" {
                    "##"
                } else {
                    "#"
                },
            );
        }
        "notes-reference-menu" | "work-reference-menu" => {
            let current = &app.notes.preview(&key).unwrap().current;
            let reference = super::super::reference_text(current, &current.items[0]);
            let response = if scene == "work-reference-menu" {
                work_references(&mut app);
                "Please review #TUI-13.".into()
            } else {
                format!("Please review {reference}.")
            };
            app.view.as_mut().unwrap().replies = vec![serde_json::json!({
                "recipientId": key.member().unwrap(),
                "requestId": "checklist-reference",
                "response": response,
            })];
            app.focus = 1;
            let mut terminal = Terminal::new(TestBackend::new(width, height)).unwrap();
            terminal
                .draw(|frame| crate::board::view::render(frame, &app))
                .unwrap();
            press(&mut app, KeyCode::Right);
            press(&mut app, KeyCode::Enter);
        }
        "notes-reference-draft" => {
            press(&mut app, KeyCode::Enter);
            type_text(&mut app, "Please take a look.");
            press_with(&mut app, KeyCode::Char('l'), KeyModifiers::CONTROL);
            press(&mut app, KeyCode::Char('#'));
        }
        _ => panic!("unexpected checklist reference scene {scene}"),
    }
    app
}

#[test]
fn ctrl_l_checklist_returns_to_the_same_draft_and_caret() {
    let now = 1_791_600_000_000;
    let (mut app, key) = read_with(vec![todo(1), done(2)]);
    press(&mut app, KeyCode::Enter);
    assert!(app.input.is_some(), "Talk opens the editor");
    type_text(&mut app, "draft words");
    press(&mut app, KeyCode::Left);
    let before = app.input.as_ref().unwrap().text.to_string();
    let caret = app.input.as_ref().unwrap().text.cursor();
    assert!(paint(&app).contains("^L"));
    press_with(&mut app, KeyCode::Char('l'), KeyModifiers::CONTROL);
    assert!(app.notes_overlay.is_some(), "Ctrl+L opens member Checklist");
    let narrow = paint_at(&app, 60);
    assert!(
        narrow.contains("Checklist"),
        "the active tab remains visible with the retained draft: {narrow}"
    );
    let checklist_page = paint(&app);
    assert!(
        checklist_page.contains("Todo · 1"),
        "Checklist is a right-pane page: {checklist_page}"
    );
    assert!(
        checklist_page.contains("Done · 1"),
        "done items remain visible: {checklist_page}"
    );
    assert!(
        checklist_page.contains("✓ item 2"),
        "done rows have a mark: {checklist_page}"
    );
    assert!(
        checklist_page.contains("SQUAD / AGENT"),
        "the tree stays visible"
    );
    assert!(checklist_page.contains("U  Ask worker to update"));
    let mut terminal = Terminal::new(TestBackend::new(120, 40)).unwrap();
    terminal
        .draw(|frame| crate::board::view::render(frame, &app))
        .unwrap();
    let area = app
        .notes_overlay
        .as_ref()
        .unwrap()
        .ask_hit
        .borrow()
        .unwrap();
    let actual = &terminal.backend().buffer()[(area.x + 1, area.y)];
    let expected = crate::board::keycap::control_span(&app, "U", None).style;
    assert_eq!(actual.symbol(), "U");
    assert_eq!(actual.fg, expected.fg.unwrap_or_default());
    assert_eq!(actual.bg, expected.bg.unwrap_or_default());
    let ask = press(&mut app, KeyCode::Char('U'));
    let Effect::Act(Request::ChecklistAsk {
        sender,
        recipient,
        squad,
        name,
    }) = ask
    else {
        panic!("U must request a checklist update: {ask:?}");
    };
    assert_eq!(name, "worker");
    assert_eq!(squad, "product");
    assert_eq!(recipient, key.member().unwrap());
    assert_eq!(
        super::super::ASK_TEXT,
        "Please review and update your checklist. You may complete any item, including those added by others, and add new items. In your reply, list what you changed."
    );
    app.finished_send(crate::board::conversation::outgoing::Completed {
        ticket: None,
        outcome: Ok(crate::send::Accepted {
            request: "req_checklist".into(),
            disposition: crate::send::Disposition::Sent,
            message_state: None,
            can_send_now: false,
            working: false,
            passthrough: false,
            fallback: None,
            warning: None,
        }),
        what: format!("Checklist update/{recipient}"),
        to: name,
    });
    assert!(paint(&app).contains("asked · waiting"));
    let finals = crate::board::home_leads::FinalsKey {
        sender: sender.clone(),
        agent: recipient.clone(),
    };
    app.apply_finals(
        finals.clone(),
        Ok(vec![serde_json::json!({
            "requestId": "some-other-request", "recipientId": recipient,
            "response": "done", "submittedAtMs": now - 120_000,
        })]),
    );
    assert!(paint(&app).contains("asked · waiting"));
    assert!(
        app.conversation_finals().is_some(),
        "Checklist keeps the existing selected-member final reader active"
    );
    assert!(app.finals_read().is_none(), "the unrelated result was held");
    app.observe_cursor(Some(42));
    assert!(
        app.finals_read().is_some(),
        "a changed source cursor refreshes the awaiting request's finals"
    );
    app.apply_finals(
        finals,
        Ok(vec![serde_json::json!({
            "requestId": "req_checklist", "recipientId": recipient,
            "response": "completed one item", "submittedAtMs": now - 120_000,
        })]),
    );
    assert!(crate::status::with_now_ms(now, || paint(&app)).contains("updated 2m ago"));
    let ask_hit = app
        .notes_overlay
        .as_ref()
        .unwrap()
        .ask_hit
        .borrow()
        .expect("painted ask control");
    let click = MouseEvent {
        kind: MouseEventKind::Down(MouseButton::Left),
        column: ask_hit.x,
        row: ask_hit.y,
        modifiers: KeyModifiers::NONE,
    };
    assert!(matches!(
        app.mouse(click, Instant::now()),
        Effect::Act(Request::ChecklistAsk { .. })
    ));
    app.finished_send(crate::board::conversation::outgoing::Completed {
        ticket: None,
        outcome: Ok(crate::send::Accepted {
            request: "req_uncertain".into(),
            disposition: crate::send::Disposition::Uncertain,
            message_state: None,
            can_send_now: false,
            working: false,
            passthrough: false,
            fallback: None,
            warning: None,
        }),
        what: format!("Checklist update/{recipient}"),
        to: "worker".into(),
    });
    assert!(paint(&app).contains("U  Ask worker to update"));
    press(&mut app, KeyCode::Esc);
    let input = app.input.as_ref().expect("Esc returns to the editor");
    assert_eq!(input.text.to_string(), before);
    assert_eq!(input.text.cursor(), caret);
}

#[test]
fn authored_ctrl_l_wins_over_checklist_while_composing() {
    let (mut app, _) = read_with(vec![todo(1)]);
    for keys in app
        .view
        .as_mut()
        .unwrap()
        .home
        .as_mut()
        .unwrap()
        .workspace
        .keys
        .values_mut()
    {
        keys.insert(
            "ctrl-l".into(),
            crate::action::Action::parse("pane-measure").unwrap(),
        );
    }
    press(&mut app, KeyCode::Enter);
    type_text(&mut app, "draft");
    assert!(!paint(&app).contains("^L checklist"));
    press_with(&mut app, KeyCode::Char('l'), KeyModifiers::CONTROL);
    assert!(
        app.notes_overlay.is_none(),
        "authored key must not open Checklist"
    );
    assert_eq!(app.right_tab, crate::board::shell::RightTab::Measure);
    app.open_notes_from_input();
    for keys in app
        .view
        .as_mut()
        .unwrap()
        .home
        .as_mut()
        .unwrap()
        .workspace
        .keys
        .values_mut()
    {
        keys.insert(
            "U".into(),
            crate::action::Action::parse("pane-measure").unwrap(),
        );
    }
    assert!(
        !paint(&app).contains("U  Ask worker to update"),
        "the authored key is not advertised for the button"
    );
    press(&mut app, KeyCode::Char('U'));
    assert_eq!(
        app.right_tab,
        crate::board::shell::RightTab::Measure,
        "authored U wins over the update request"
    );
    assert!(app.notes.asks.is_empty());
    app.open_notes_from_input();
    for keys in app
        .view
        .as_mut()
        .unwrap()
        .home
        .as_mut()
        .unwrap()
        .workspace
        .keys
        .values_mut()
    {
        keys.insert(
            "u".into(),
            crate::action::Action::parse("pane-measure").unwrap(),
        );
    }
    press(&mut app, KeyCode::Char('u'));
    assert_eq!(
        app.right_tab,
        crate::board::shell::RightTab::Measure,
        "lowercase u keeps its authored action"
    );
    assert!(app.notes.asks.is_empty());
}

#[test]
fn ctrl_l_is_not_advertised_or_consumed_without_a_checklist_target() {
    let (mut app, _) = read_with(vec![todo(1)]);
    press(&mut app, KeyCode::Enter);
    type_text(&mut app, "draft");
    app.workspace.selected = Some(OpsTarget::Pool);
    assert!(!paint(&app).contains("^L"));
    let before = app.input.as_ref().unwrap().text.to_string();
    press_with(&mut app, KeyCode::Char('l'), KeyModifiers::CONTROL);
    assert!(app.notes_overlay.is_none());
    assert_eq!(app.input.as_ref().unwrap().text.to_string(), before);
}

fn opened(items: Vec<ItemView>) -> (App, Key) {
    let (mut app, key) = read_with(items);
    press_with(&mut app, KeyCode::Char('l'), KeyModifiers::CONTROL);
    assert!(app.notes_overlay.is_some(), "N opens the list");
    (app, key)
}

fn link(n: u8) -> ItemView {
    view(n, Some("https://example.com/a"), Completion::Open, false)
}
fn todo(n: u8) -> ItemView {
    view(n, None, Completion::Open, false)
}
fn done(n: u8) -> ItemView {
    view(n, None, Completion::Complete, false)
}

fn write_of(effect: Effect) -> (Task, Write) {
    let Effect::Notes(task) = effect else {
        panic!("expected a Notes write, got {effect:?}");
    };
    let Work::Write(write) = task.work.clone() else {
        panic!("expected a write, got a read");
    };
    (task, write)
}

fn id(n: u8) -> Id {
    Id::parse(&format!("33333333-3333-4333-8333-3333333333{n:02}")).unwrap()
}

/// Core accepting a write: the list as the test says it now is.
fn accepted(app: &mut App, task: &Task, items: Vec<ItemView>, item: Option<Id>) {
    let applied = Applied {
        current: preview(items).current,
        item_id: item,
        item_revision: None,
        changed: true,
    };
    let answer = Completed {
        key: task.key.clone(),
        epoch: task.epoch,
        outcome: Outcome::Write(Ok(applied)),
    };
    app.finished_notes(answer, Instant::now());
}

fn refused(app: &mut App, task: &Task, error: Error) {
    let answer = Completed {
        key: task.key.clone(),
        epoch: task.epoch,
        outcome: Outcome::Write(Err(error)),
    };
    app.finished_notes(answer, Instant::now());
}

fn paint(app: &App) -> String {
    paint_at(app, 120)
}

/// 160 columns leave room for the Checklist chip beside the member state (#5992).
fn paint_wide(app: &App) -> String {
    paint_at(app, 160)
}

fn paint_at(app: &App, width: u16) -> String {
    let mut terminal = Terminal::new(TestBackend::new(width, 40)).unwrap();
    terminal
        .draw(|frame| crate::board::view::render(frame, app))
        .unwrap();
    let buffer = terminal.backend().buffer();
    (0..40)
        .map(|y| {
            (0..width)
                .map(|x| buffer[(x, y)].symbol())
                .collect::<String>()
        })
        .collect::<Vec<_>>()
        .join("\n")
}

#[test]
fn add_and_edit_forms_stay_inline_and_keep_drafts_on_escape() {
    for (key, word) in [
        (KeyCode::Char('n'), "new words"),
        (KeyCode::Char('e'), " edited"),
    ] {
        let (mut app, scope) = opened(vec![todo(1), todo(2)]);
        press(&mut app, key);
        type_text(&mut app, word);
        let screen = paint_wide(&app);
        assert_eq!(app.overlay(), None, "the form remains on the page");
        assert!(screen.contains("Todo · 2"), "{screen}");
        assert!(screen.contains("Title ›"), "{screen}");
        assert!(screen.contains("□ item 2"), "{screen}");
        assert!(!screen.contains("┌ Checklist ·"), "{screen}");
        assert!(
            screen.contains("⏎ save") && screen.contains("Esc close"),
            "{screen}"
        );
        press(&mut app, KeyCode::Esc);
        assert!(
            app.notes
                .draft(&scope)
                .unwrap()
                .text(0)
                .contains(word.trim())
        );
    }
}

#[test]
fn moving_open_rows_keeps_completed_and_archived_ids_in_the_full_order() {
    let mut archived = todo(3);
    archived.item.archived = true;
    let (mut app, _) = opened(vec![todo(1), done(2), archived, todo(4)]);
    paint(&app);
    let (_, write) = write_of(press_with(&mut app, KeyCode::Down, KeyModifiers::SHIFT));
    let Write::Reorder { order, .. } = write else {
        panic!("reorder")
    };
    assert_eq!(order, [id(4), id(2), id(3), id(1)]);
}

#[test]
fn shift_down_swaps_a_link_with_the_todo_below_it_in_the_one_list() {
    let (mut app, _) = opened(vec![link(1), todo(2)]);
    paint(&app);
    let (_, write) = write_of(press_with(&mut app, KeyCode::Down, KeyModifiers::SHIFT));
    let Write::Reorder { order, .. } = write else {
        panic!("reorder")
    };
    assert_eq!(order, [id(2), id(1)]);
}

#[test]
fn every_row_shows_who_added_it_when_on_its_second_line() {
    let stamped = |mut item: ItemView| {
        item.item.added = Some(Stamp {
            by: Id::parse(super::ACTOR).unwrap(),
            at_ms: crate::status::now_ms(),
        });
        item
    };
    let (mut app, _) = opened(vec![stamped(todo(1)), stamped(todo(2))]);
    let count = |screen: &str| screen.matches("you · ").count();
    let first = paint(&app);
    assert_eq!(count(&first), 2, "{first}");
    press(&mut app, KeyCode::Down);
    assert_eq!(count(&paint(&app)), 2);
}

#[test]
fn an_empty_list_shows_zero_todo_and_done_counts() {
    let (app, _) = opened(vec![]);
    let screen = paint(&app);
    assert!(!screen.contains("STATUS"), "{screen}");
    assert!(screen.contains("Todo · 0"), "{screen}");
    assert!(screen.contains("Done · 0"), "{screen}");
    assert!(screen.contains("   Nothing to do · n add"), "{screen}");
    let lines: Vec<_> = screen.lines().collect();
    let todo = lines
        .iter()
        .position(|line| line.contains("Todo · 0"))
        .unwrap();
    let done = lines
        .iter()
        .position(|line| line.contains("Done · 0"))
        .unwrap();
    assert!(
        done > todo + 1,
        "empty sections do not stack rules: {screen}"
    );
}

#[test]
fn ctrl_l_is_checklist_on_a_member_and_n_still_creates_a_squad_on_a_squad_row() {
    let (mut app, _) = read_with(vec![todo(1)]);
    assert_eq!(app.bindings()["ctrl-l"].text, "member-checklist");
    assert!(
        !app.bindings().contains_key("N"),
        "N no longer opens the list"
    );
    let screen = paint_wide(&app);
    assert!(
        !screen.lines().last().unwrap().contains("^L checklist"),
        "the visible tab owns this key hint in the footer"
    );
    assert!(
        screen.contains(" ^L  Checklist"),
        "the chip shows its key as a keycap, as the tab labels do: {screen}"
    );
    app.select(0);
    assert_eq!(app.bindings()["N"].text, "create-squad");
    assert!(!app.bindings().contains_key("ctrl-l"));
    assert!(!paint(&app).contains("^L checklist"));
}

#[test]
fn checklist_page_follows_selection_and_preserves_a_seeded_draft() {
    let (mut app, key) = read_with(vec![]);
    app.add_to_notes(note_seed(&app, NoteKind::Todo));
    app.select(0);
    assert_ne!(app.conversation_checklist_key().as_ref(), Some(&key));
    assert!(
        app.notes_overlay.is_none(),
        "the page closes on a squad row"
    );
    assert!(
        app.notes.draft(&key).is_some(),
        "the original member's draft is retained"
    );

    let mut app = crate::board::app::workspace::tests::populated_board(1, 2);
    let members: Vec<_> = app
        .workspace_rows()
        .iter()
        .enumerate()
        .filter_map(|(index, row)| matches!(row.target, OpsTarget::Member { .. }).then_some(index))
        .collect();
    assert_eq!(members.len(), 2);
    app.notes = State::reading();
    app.select(members[0]);
    let first = app.conversation_checklist_key().unwrap();
    let now = Instant::now();
    let task = app.notes.offer(Some(&first), now).unwrap();
    app.finished_notes(
        Completed {
            key: task.key.clone(),
            epoch: task.epoch,
            outcome: Outcome::Read {
                preview: Ok(preview(vec![todo(1)])),
                activity: activity::Read::default(),
            },
        },
        now,
    );
    app.open_notes();
    assert!(paint(&app).contains("item 1"));
    app.select(members[1]);
    let second = app.conversation_checklist_key().unwrap();
    assert_ne!(first, second);
    assert_eq!(app.notes_overlay.as_ref().unwrap().key, second);
    let task = app.notes.offer(Some(&second), now).unwrap();
    app.finished_notes(
        Completed {
            key: task.key.clone(),
            epoch: task.epoch,
            outcome: Outcome::Read {
                preview: Ok(preview(vec![todo(2)])),
                activity: activity::Read::default(),
            },
        },
        now,
    );
    let screen = paint(&app);
    assert!(
        screen.contains("item 2"),
        "selected member's checklist: {screen}"
    );
    assert!(
        !screen.contains("item 1"),
        "previous member must not leak: {screen}"
    );
}

#[test]
fn an_unread_page_does_not_follow_a_former_member_after_selection_changes() {
    let (mut app, _) = read_with(vec![]);
    app.notes = State::reading();
    press_with(&mut app, KeyCode::Char('l'), KeyModifiers::CONTROL);
    assert!(paint(&app).contains("Reading the checklist…"));
    app.select(0);
    let screen = paint(&app);
    assert!(!screen.contains("Reading the checklist…"), "{screen}");
    assert!(app.notes_overlay.is_none());
}

#[test]
fn checklist_page_does_not_use_untrusted_preview_names_for_the_target() {
    for name in [
        "worker <&\" 界",
        "worker\nnext\u{1b}[31m",
        &"界".repeat(140),
    ] {
        let (mut app, key) = opened(vec![]);
        app.notes
            .lists
            .get_mut(&key)
            .unwrap()
            .preview
            .as_mut()
            .unwrap()
            .current
            .member
            .as_mut()
            .unwrap()
            .name = Some(name.into());
        let screen = paint(&app);
        assert!(screen.contains("Ask worker to update"), "{screen}");
        assert!(!screen.contains('\u{1b}'), "{screen}");
        assert_eq!(app.notes_overlay.as_ref().unwrap().key, key);
    }
}

#[test]
fn clicking_the_chip_opens_the_list_for_the_selected_member() {
    let (mut app, _) = read_with(vec![link(1)]);
    paint_wide(&app);
    let chip = app
        .workspace_action_hits
        .borrow()
        .iter()
        .find(|(_, _, choice)| matches!(choice, crate::board::app::Choice::MemberNotes))
        .map(|(area, _, _)| *area)
        .expect("the chip is a painted hit");
    app.mouse(
        MouseEvent {
            kind: MouseEventKind::Down(MouseButton::Left),
            column: chip.x,
            row: chip.y,
            modifiers: KeyModifiers::NONE,
        },
        Instant::now(),
    );
    assert!(app.notes_overlay.is_some());
}

#[test]
fn checklist_groups_todo_and_done_and_esc_returns_to_talk() {
    let (mut app, _) = opened(vec![todo(1), link(2), done(3)]);
    let screen = paint(&app);
    assert!(screen.contains("Todo · 2"), "{screen}");
    assert!(screen.contains("Done · 1"), "{screen}");
    assert!(
        screen.contains("□ item 1") && screen.contains("□ item 2") && screen.contains("✓ item 3"),
        "{screen}"
    );
    assert!(screen.contains("↗ example.com/a"), "{screen}");
    press(&mut app, KeyCode::Esc);
    assert!(app.notes_overlay.is_none());
}

#[test]
fn a_adds_a_todo_or_a_link_and_the_cursor_follows_the_new_item() {
    let (mut app, key) = opened(vec![todo(1)]);
    press(&mut app, KeyCode::Char('n'));
    type_text(&mut app, "write the plan");
    let (task, write) = write_of(press(&mut app, KeyCode::Enter));
    assert_eq!(
        write,
        Write::Add {
            body: None,
            title: "write the plan".into(),
            reference: None,
            inventory: Some(1)
        }
    );
    accepted(&mut app, &task, vec![todo(1), todo(2)], Some(id(2)));
    assert!(app.notes.draft(&key).is_none(), "a sent draft is gone");
    paint(&app);
    let selected = app
        .notes_overlay
        .as_ref()
        .unwrap()
        .ui
        .borrow()
        .picker
        .list
        .selected()
        .map(str::to_owned);
    assert_eq!(selected.as_deref(), Some(id(2).as_str()));

    press(&mut app, KeyCode::Char('n'));
    type_text(&mut app, "https://example.com/pr");
    let (_, write) = write_of(press(&mut app, KeyCode::Enter));
    assert_eq!(
        write,
        Write::Add {
            body: None,
            title: "https://example.com/pr".into(),
            reference: Some("https://example.com/pr".into()),
            inventory: Some(1)
        },
        "a web address becomes a link"
    );
}

#[test]
fn a_link_in_the_second_field_titles_by_the_note() {
    let (mut app, _) = opened(vec![]);
    press(&mut app, KeyCode::Char('n'));
    type_text(&mut app, "design review");
    press(&mut app, KeyCode::Down);
    type_text(&mut app, "https://example.com/d");
    let (_, write) = write_of(press(&mut app, KeyCode::Enter));
    assert_eq!(
        write,
        Write::Add {
            body: None,
            title: "design review".into(),
            reference: Some("https://example.com/d".into()),
            inventory: Some(1)
        }
    );
}

#[test]
fn esc_keeps_a_typed_draft_and_the_list_reopens_on_it_while_an_empty_one_is_dropped() {
    let (mut app, key) = opened(vec![todo(1)]);
    press(&mut app, KeyCode::Char('n'));
    type_text(&mut app, "half a thought");
    press(&mut app, KeyCode::Esc);
    assert!(app.notes_overlay.is_none());
    assert!(
        app.notes.draft(&key).is_some(),
        "the draft outlives the overlay"
    );

    press_with(&mut app, KeyCode::Char('l'), KeyModifiers::CONTROL);
    assert!(paint(&app).contains("half a thought"));
    press(&mut app, KeyCode::Char('!'));
    assert_eq!(app.notes.draft(&key).unwrap().text(0), "half a thought!");
    for _ in 0.."half a thought!".len() {
        press(&mut app, KeyCode::Backspace);
    }
    press(&mut app, KeyCode::Esc);
    assert!(
        app.notes.draft(&key).is_none(),
        "nothing typed, nothing kept"
    );
}

#[test]
fn an_empty_form_is_refused_in_one_line_and_nothing_is_written() {
    let (mut app, key) = opened(vec![]);
    press(&mut app, KeyCode::Char('n'));
    assert_eq!(press(&mut app, KeyCode::Enter), Effect::None);
    assert!(paint(&app).contains("Type a note or a link first."));
    assert!(!app.notes.writing(&key));
}

#[test]
fn e_edits_the_chosen_item_and_a_conflict_keeps_the_draft_on_the_new_version() {
    let (mut app, key) = opened(vec![todo(1)]);
    press(&mut app, KeyCode::Char('e'));
    assert_eq!(app.notes.draft(&key).unwrap().text(0), "item 1");
    type_text(&mut app, " (v2)");
    let (task, write) = write_of(press(&mut app, KeyCode::Enter));
    assert_eq!(
        write,
        Write::Edit {
            item: id(1),
            revision: 1,
            title: "item 1 (v2)".into(),
            reference: None
        }
    );
    // Someone else changed the item first: Core refuses with the list as it now stands.
    let mut changed = todo(1);
    changed.item.revision = 4;
    let mut current = preview(vec![changed]).current;
    current.items[0].item.content.title = "item 1 elsewhere".into();
    refused(
        &mut app,
        &task,
        Error {
            code: Code::Conflict,
            message: "stale".into(),
            current: Some(Box::new(current)),
        },
    );
    let screen = paint(&app);
    assert!(
        screen.contains("Changed elsewhere. Your draft is kept"),
        "{screen}"
    );
    let area = app.notes_overlay.as_ref().unwrap().modal_outer().unwrap();
    let notice = screen
        .lines()
        .find(|line| line.contains("Changed elsewhere."))
        .unwrap();
    let prefix = notice.split_once("Changed elsewhere.").unwrap().0;
    assert_eq!(
        unicode_width::UnicodeWidthStr::width(prefix),
        usize::from(area.x) + 2
    );
    assert!(screen.contains("item 1 (v2)"), "the words stay: {screen}");
    assert!(
        screen.contains("item 1 elsewhere"),
        "the list shows the new version"
    );
    // Enter applies the same words to the version it now sees.
    let (_, write) = write_of(press(&mut app, KeyCode::Enter));
    assert!(
        matches!(write, Write::Edit { revision: 4, .. }),
        "re-aimed at the re-read revision: {write:?}"
    );
}

#[test]
fn d_asks_before_deleting_and_esc_keeps_the_item() {
    let (mut app, _) = opened(vec![todo(1)]);
    press(&mut app, KeyCode::Char('x'));
    assert!(paint(&app).contains("Delete “item 1”?"));
    assert_eq!(press(&mut app, KeyCode::Esc), Effect::None);
    assert!(app.notes_overlay.is_some(), "Esc only declined the delete");
    press(&mut app, KeyCode::Char('x'));
    let (_, write) = write_of(press(&mut app, KeyCode::Enter));
    assert_eq!(
        write,
        Write::Delete {
            item: id(1),
            revision: 1,
            inventory: 1
        }
    );
}

#[test]
fn shift_arrows_swap_an_item_with_its_neighbour_in_the_one_list() {
    let (mut app, _) = opened(vec![todo(1), link(2), todo(3), link(4)]);
    // The cursor is on the first row (item 1); moving it down passes the link below it.
    let (_, write) = write_of(press_with(&mut app, KeyCode::Down, KeyModifiers::SHIFT));
    assert_eq!(
        write,
        Write::Reorder {
            inventory: 1,
            order: vec![id(2), id(1), id(3), id(4)]
        }
    );
}

#[test]
fn the_first_row_does_not_move_up_and_a_second_write_waits_for_the_first() {
    let (mut app, key) = opened(vec![todo(1), todo(2)]);
    assert_eq!(
        press_with(&mut app, KeyCode::Up, KeyModifiers::SHIFT),
        Effect::None
    );
    assert!(!app.notes.writing(&key));
    write_of(press_with(&mut app, KeyCode::Down, KeyModifiers::SHIFT));
    assert_eq!(
        press_with(&mut app, KeyCode::Down, KeyModifiers::SHIFT),
        Effect::None
    );
    assert!(paint(&app).contains("Saving the last change…"));
}

#[test]
fn a_retired_members_write_is_shown_in_cores_words() {
    let (mut app, _) = opened(vec![todo(1)]);
    press(&mut app, KeyCode::Char('e'));
    type_text(&mut app, " change");
    let (task, _) = write_of(press(&mut app, KeyCode::Enter));
    refused(
        &mut app,
        &task,
        Error {
            code: Code::MemberUnavailable,
            message: "The member worker is retired: its conversation list stays readable and takes no writes.".into(),
            current: None,
        },
    );
    assert!(paint(&app).contains("The member worker is retired"));
}

#[test]
fn a_read_that_began_before_a_write_cannot_undo_it() {
    let (mut app, key) = opened(vec![todo(1)]);
    let t1 = Instant::now() + FRESH * 2;
    let read = app.notes.offer(Some(&key), t1).expect("a refresh is due");
    press(&mut app, KeyCode::Char('e'));
    type_text(&mut app, " change");
    let (task, _) = write_of(press(&mut app, KeyCode::Enter));
    accepted(&mut app, &task, vec![done(1)], Some(id(1)));
    let stale = Completed {
        key: read.key.clone(),
        epoch: read.epoch,
        outcome: Outcome::Read {
            preview: Ok(preview(vec![todo(1)])),
            activity: activity::Read::default(),
        },
    };
    app.finished_notes(stale, t1);
    assert_eq!(
        app.notes.summary(&key),
        Some(&Summary::Counts(Counts { links: 0, todo: 0 }))
    );
}

#[test]
fn a_form_takes_digits_and_the_tab_keys_instead_of_switching_tabs() {
    let (mut app, key) = opened(vec![]);
    press(&mut app, KeyCode::Char('n'));
    type_text(&mut app, "2 1 q ? , / n");
    assert!(app.notes_overlay.is_some(), "no key left the form");
    assert_eq!(app.notes.draft(&key).unwrap().text(0), "2 1 q ? , / n");
}

/// Oracle scenes of the list overlay at a cursor on the second item: a list with links, todos
/// and a done one; an empty list; a refused write on a retired member; and an edit that lost to
/// a change made elsewhere, its words kept.
pub(in crate::board) const LIST_SCENES: &[&str] = &[
    "notes-list",
    "notes-list-empty",
    "notes-list-completed",
    "notes-list-retired",
    "notes-list-conflict",
    "notes-form-reopened",
    "notes-ask-waiting",
    "notes-ask-updated",
];

fn stamped(mut view: ItemView, title: &str, by: &str, ago_ms: u64) -> ItemView {
    view.item.content.title = title.into();
    view.item.added = Some(Stamp {
        by: Id::parse(by).unwrap(),
        at_ms: crate::status::now_ms() - ago_ms,
    });
    view.item.last_changed = view.item.added.clone();
    view
}

pub(in crate::board) fn list_case(scene: &str, look: crate::look::Look) -> App {
    // Ages sit mid-interval, so a slow run still reads the same word.
    const MINUTES: u64 = 150_000;
    const HOURS: u64 = 9_000_000;
    const DAYS: u64 = 129_600_000;
    let items = match scene {
        "notes-list-empty" => vec![],
        "notes-list-completed" => vec![stamped(
            done(3),
            "Review the open checklist",
            ACTOR,
            MINUTES,
        )],
        _ => vec![
            stamped(link(1), "Notes list design, frame 3", ALICE, HOURS),
            stamped(
                view(
                    2,
                    Some("https://github.com/pj-tmt/tmt/issues/4554"),
                    Completion::Open,
                    false,
                ),
                "Notes list overlay",
                ACTOR,
                MINUTES,
            ),
            stamped(
                view(
                    6,
                    Some("https://documentation.internal.example.org/notes/overlay"),
                    Completion::Open,
                    false,
                ),
                "A title long enough to need truncating at the narrow widths of the board",
                STRANGER,
                DAYS,
            ),
            stamped(todo(3), "Answer the lead about the N key", ACTOR, MINUTES),
            stamped(todo(4), "Check a retired member's list", STRANGER, DAYS),
            stamped(done(5), "Read the conversation list contract", ALICE, HOURS),
        ],
    };
    let (mut app, _) = opened(items);
    app.view.as_mut().unwrap().look = look;
    app.view
        .as_mut()
        .unwrap()
        .home
        .as_mut()
        .unwrap()
        .workspace
        .squad_looks
        .clear();
    if scene == "notes-ask-waiting" || scene == "notes-ask-updated" {
        let member = app
            .conversation_checklist_key()
            .unwrap()
            .member()
            .unwrap()
            .to_owned();
        let state = if scene == "notes-ask-waiting" {
            super::super::AskState::Waiting {
                sender: ACTOR.into(),
                request: "checklist-fixture-request".into(),
            }
        } else {
            super::super::AskState::Updated {
                at_ms: crate::status::now_ms() - MINUTES,
            }
        };
        app.notes.asks.insert(member, state);
        return app;
    }
    if scene == "notes-list-empty" {
        return app;
    }
    // A kept draft with text opened again: Title, Link, then Discard.
    if scene == "notes-form-reopened" {
        press(&mut app, KeyCode::Char('n'));
        type_text(&mut app, "half a thought");
        press(&mut app, KeyCode::Esc);
        app.open_notes();
        return app;
    }
    if scene == "notes-list-completed" {
        return app;
    }
    press(&mut app, KeyCode::Down);
    match scene {
        "notes-list-retired" => {
            press(&mut app, KeyCode::Down);
            press(&mut app, KeyCode::Down);
            press(&mut app, KeyCode::Char('e'));
            type_text(&mut app, " change");
            let (task, _) = write_of(press(&mut app, KeyCode::Enter));
            refused(
                &mut app,
                &task,
                Error {
                    code: Code::MemberUnavailable,
                    message: "The member worker is retired: its conversation list stays readable and takes no writes.".into(),
                    current: None,
                },
            );
        }
        "notes-list-conflict" => {
            press(&mut app, KeyCode::Down);
            press(&mut app, KeyCode::Down);
            press(&mut app, KeyCode::Char('e'));
            type_text(&mut app, " today");
            let (task, _) = write_of(press(&mut app, KeyCode::Enter));
            let mut current = preview(vec![
                stamped(link(1), "Notes list design, frame 3", ALICE, HOURS),
                stamped(
                    todo(3),
                    "Answer the lead about the N key, by noon",
                    ALICE,
                    MINUTES,
                ),
            ])
            .current;
            current.items[1].item.revision = 2;
            refused(
                &mut app,
                &task,
                Error {
                    code: Code::Conflict,
                    message: "stale".into(),
                    current: Some(Box::new(current)),
                },
            );
        }
        _ => {}
    }
    app
}

#[test]
fn section_counts_include_all_non_archived_items() {
    let (app, _) = opened(vec![link(1), todo(2), todo(3), done(4), done(5)]);
    let screen = paint(&app);
    assert!(
        screen.contains("Todo · 3") && screen.contains("Done · 2"),
        "{screen}"
    );
    let (app, _) = opened(vec![]);
    let screen = paint(&app);
    assert!(
        screen.contains("Todo · 0") && screen.contains("Done · 0"),
        "{screen}"
    );
}

fn note_seed(app: &App, kind: NoteKind) -> Seed {
    Seed {
        key: app.conversation_checklist_key().unwrap(),
        actor: app.view.as_ref().and_then(|view| view.me_id.clone()),
        kind,
        title: "review_the_build".into(),
        reference: "https://example.com/review_the_build?ref=chat#jobs".into(),
        source: crate::board::conversation::note_source::Source::Message {
            author: "worker".into(),
            kind: "final",
            at_ms: Some(1_000),
            reference: "request aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa".into(),
        },
    }
}

#[test]
fn add_to_notes_prefills_an_editable_link_and_freezes_the_source_in_the_write() {
    let (mut app, key) = read_with(vec![]);
    let seed = note_seed(&app, NoteKind::Link);
    let body = seed.source.body();
    app.add_to_notes(seed);
    let screen = paint(&app);
    assert_eq!(app.right_tab, crate::board::shell::RightTab::Checklist);
    assert_eq!(app.overlay(), None, "the seeded form remains on the page");
    assert!(screen.contains("Todo · 0"), "{screen}");
    assert!(screen.contains("Kind    Todo   Link "), "{screen}");
    assert!(screen.contains("Title › review_the_build▏"), "{screen}");
    assert!(screen.contains("From    worker · final"), "{screen}");
    let value_column = |label: &str, value: &str| {
        let line = screen.lines().find(|line| line.contains(label)).unwrap();
        unicode_width::UnicodeWidthStr::width(line.split_once(value).unwrap().0)
    };
    let kind_column = value_column("Kind", "Todo");
    assert_eq!(kind_column, value_column("Title ›", "review_the_build"));
    assert_eq!(kind_column, value_column("Link  ›", "https://"));
    assert_eq!(kind_column, value_column("From", "worker · final"));
    assert!(
        !screen.contains("No items yet"),
        "the add form contains no list"
    );
    type_text(&mut app, " today T");
    let (_, write) = write_of(press(&mut app, KeyCode::Enter));
    assert_eq!(
        write,
        Write::Add {
            title: "review_the_build today T".into(),
            reference: Some("https://example.com/review_the_build?ref=chat#jobs".into()),
            body: Some(body),
            inventory: Some(1),
        }
    );
    assert!(app.notes.draft(&key).unwrap().sent());
    assert_eq!(
        press(&mut app, KeyCode::Enter),
        Effect::None,
        "saving cannot duplicate the write"
    );
}

#[test]
fn kind_chips_change_the_draft_only_with_current_enabled_hits() {
    let (mut app, key) = read_with(vec![]);
    app.add_to_notes(note_seed(&app, NoteKind::Link));
    let screen = paint(&app);
    assert!(
        !screen.contains("‹ Todo") && !screen.contains("‹ Link"),
        "{screen}"
    );
    let todo = app.notes_overlay.as_ref().unwrap().kind_hits.borrow()[0].0;
    let click = |app: &mut App| {
        app.mouse(
            MouseEvent {
                kind: MouseEventKind::Down(MouseButton::Left),
                column: todo.x,
                row: todo.y,
                modifiers: KeyModifiers::NONE,
            },
            Instant::now(),
        );
    };
    app.notes_overlay.as_ref().unwrap().invalidate();
    click(&mut app);
    assert_eq!(
        app.notes.draft(&key).unwrap().seed.as_ref().unwrap().kind,
        NoteKind::Link
    );
    paint(&app);
    click(&mut app);
    assert_eq!(
        app.notes.draft(&key).unwrap().seed.as_ref().unwrap().kind,
        NoteKind::Todo
    );
    assert_eq!(app.notes.draft(&key).unwrap().focus, 0);
    press(&mut app, KeyCode::Right);
    assert_eq!(
        app.notes.draft(&key).unwrap().seed.as_ref().unwrap().kind,
        NoteKind::Link
    );
    write_of(press(&mut app, KeyCode::Enter));
    paint(&app);
    assert!(
        app.notes_overlay
            .as_ref()
            .unwrap()
            .kind_hits
            .borrow()
            .is_empty()
    );
    click(&mut app);
    assert_eq!(
        app.notes.draft(&key).unwrap().seed.as_ref().unwrap().kind,
        NoteKind::Link
    );
}

#[test]
fn the_explicit_todo_kind_does_not_infer_a_link_from_its_title() {
    let (mut app, key) = read_with(vec![]);
    let mut seed = note_seed(&app, NoteKind::Todo);
    seed.title = "https://example.com/todo".into();
    seed.reference.clear();
    app.add_to_notes(seed);
    assert!(
        app.notes
            .draft(&key)
            .unwrap()
            .content()
            .unwrap()
            .reference
            .is_none()
    );
    press(&mut app, KeyCode::Up);
    press(&mut app, KeyCode::Right);
    assert_eq!(
        app.notes.draft(&key).unwrap().seed.as_ref().unwrap().kind,
        NoteKind::Link
    );
    assert_eq!(
        press(&mut app, KeyCode::Enter),
        Effect::None,
        "a Link requires its Link field"
    );
    assert!(paint(&app).contains("Type a link first"));
    press(&mut app, KeyCode::Down);
    press(&mut app, KeyCode::Down);
    type_text(&mut app, "https://example.com/full?q=1");
    let (_, write) = write_of(press(&mut app, KeyCode::Enter));
    assert!(
        matches!(write, Write::Add { reference: Some(url), .. } if url == "https://example.com/full?q=1")
    );
}

#[test]
fn existing_drafts_are_preserved_and_esc_keeps_a_prefilled_source() {
    let (mut app, key) = read_with(vec![]);
    let first = note_seed(&app, NoteKind::Todo);
    let mut next = first.clone();
    next.title = "another message".into();
    app.add_to_notes(first.clone());
    press(&mut app, KeyCode::Esc);
    assert!(app.notes_overlay.is_none());
    app.add_to_notes(next);
    assert_eq!(app.notes.draft(&key).unwrap().text(0), first.title);
    assert_eq!(app.notes.draft(&key).unwrap().seed.as_ref(), Some(&first));
    assert!(paint(&app).contains("Your existing checklist draft is kept"));
}

#[test]
fn loading_and_a_replaced_conversation_never_submit_a_seed_to_another_member() {
    let (mut app, key) = read_with(vec![]);
    let seed = note_seed(&app, NoteKind::Todo);
    app.add_to_notes(seed.clone());
    app.select(0);
    assert_eq!(press(&mut app, KeyCode::Enter), Effect::None);
    assert!(!app.notes.draft(&key).unwrap().sent());
    assert!(app.notes_overlay.is_none(), "the stale page is closed");

    let (mut app, _) = read_with(vec![]);
    let seed = note_seed(&app, NoteKind::Todo);
    app.notes = State::reading();
    app.add_to_notes(seed.clone());
    assert_eq!(press(&mut app, KeyCode::Enter), Effect::None);
    assert!(paint(&app).contains("The checklist has not been read yet"));
    assert!(!app.notes.draft(&seed.key).unwrap().sent());
}

#[test]
fn notes_writes_persist_the_exact_source_body_and_url_across_a_fresh_service_read() {
    use crate::checklist::test_support::{Fixture, ROOM, WORKER};
    let fixture = Fixture::new();
    let key = Key {
        room: ROOM.into(),
        subject: Subject::Conversation(WORKER.into()),
    };
    let source = crate::board::conversation::note_source::Source::Message {
        author: "Worker".into(),
        kind: "final",
        at_ms: Some(1_000),
        reference: "request aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa".into(),
    };
    let body = source.body();
    assert_eq!(
        body,
        "Source: Worker · final · request aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa · 1970-01-01T00:00:01Z"
    );
    let url = "https://example.com/a_b?q=one%20two#frag";
    let result = super::super::work::complete(
        &fixture.core,
        Task {
            key,
            epoch: 0,
            work: Work::Write(Write::Add {
                title: "Review a_b".into(),
                body: Some(body.clone()),
                reference: Some(url.into()),
                inventory: None,
            }),
        },
    );
    assert!(
        matches!(result.outcome, Outcome::Write(Ok(_))),
        "{result:?}"
    );
    let literal = fixture.conversation_literal(WORKER);
    assert_eq!(literal["items"][0]["body"], body);
    assert_eq!(literal["items"][0]["reference"], url);
    let current = fixture.conversation(WORKER).preview().unwrap().current;
    assert_eq!(current.items.len(), 1);
    assert_eq!(
        current.items[0].item.content.body.as_deref(),
        Some(body.as_str())
    );
    assert_eq!(
        current.items[0].item.content.reference.as_deref(),
        Some(url)
    );
}

pub(in crate::board) const ADD_SCENES: &[&str] = &[
    "notes-add-link",
    "notes-add-todo",
    "notes-add-mixed",
    "notes-add-unavailable",
    "notes-add-conflict",
];

pub(in crate::board) fn add_case(scene: &str, look: crate::look::Look) -> App {
    use crate::board::conversation::note_source::Source;
    let (mut app, _) = read_with(vec![]);
    app.view.as_mut().unwrap().look = look;
    app.view
        .as_mut()
        .unwrap()
        .home
        .as_mut()
        .unwrap()
        .workspace
        .squad_looks
        .clear();
    let mut seed = note_seed(
        &app,
        if scene == "notes-add-link" {
            NoteKind::Link
        } else {
            NoteKind::Todo
        },
    );
    if let Source::Message { at_ms, .. } = &mut seed.source {
        *at_ms = Some(crate::status::now_ms() - 150_000);
    }
    if scene != "notes-add-link" {
        seed.title = "Rerun P02 on the final head in a quiet window".into();
        seed.reference.clear();
    }
    match scene {
        "notes-add-mixed" => seed.source = Source::Mixed,
        "notes-add-unavailable" => seed.source = Source::Unavailable,
        _ => {}
    }
    // The form comes from the reader; its background holds the same synthetic message
    // the Source line names, rather than an unrelated empty conversation.
    app.focus = 1;
    app.view.as_mut().unwrap().replies = vec![serde_json::json!({
        "recipientId": crate::board::app::workspace::tests::MEMBER,
        "requestId": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
        "submittedAtMs": crate::status::now_ms() - 150_000,
        "response": "Read [review_the_build](https://example.com/review_the_build?ref=chat#jobs) before shipping.\nRerun P02 on the final head in a quiet window.",
    })];
    app.add_to_notes(seed);
    if scene == "notes-add-conflict" {
        let (task, _) = write_of(press(&mut app, KeyCode::Enter));
        refused(
            &mut app,
            &task,
            Error {
                code: Code::Conflict,
                message: "Changed elsewhere".into(),
                current: Some(Box::new(preview(vec![]).current)),
            },
        );
    }
    app
}

#[test]
fn add_forms_show_their_kind_and_source_at_every_width_and_keep_low_height_maps_inert() {
    for look in crate::board::picker_surface::evidence::looks() {
        for width in [160, 100, 80, 60] {
            for height in [36, 8] {
                for scene in ADD_SCENES {
                    let app = add_case(scene, look);
                    let mut terminal = Terminal::new(TestBackend::new(width, height)).unwrap();
                    terminal
                        .draw(|frame| crate::board::view::render(frame, &app))
                        .unwrap();
                    let buffer = terminal.backend().buffer();
                    let text = buffer
                        .content
                        .iter()
                        .map(|cell| cell.symbol())
                        .collect::<String>();
                    if height == 36 {
                        assert!(
                            text.contains("Todo · 0"),
                            "{scene} {look:?} {width}: {text}"
                        );
                        assert!(text.contains("Kind "), "{scene} {look:?} {width}: {text}");
                        assert!(text.contains("From "), "{scene} {look:?} {width}: {text}");
                        assert!(!text.contains("No items yet"), "the add form has no list");
                    }
                    assert_eq!(app.overlay(), None, "the form is on the page");
                    let frame = app.notes_overlay.as_ref().unwrap().ui.borrow();
                    if let Some(map) = &frame.frame {
                        assert!(
                            map.list
                                .as_ref()
                                .is_none_or(|list| list.geometry.is_empty()),
                            "no hidden list row can act: {scene} {width}x{height}"
                        );
                    }
                }
            }
        }
    }
}

#[test]
fn an_oversize_prefill_is_refused_without_truncating_a_selection_into_a_different_note() {
    let (mut app, key) = read_with(vec![]);
    let mut seed = note_seed(&app, NoteKind::Todo);
    // Three-byte characters exercise the byte bound without splitting UTF-8.
    seed.title = "界".repeat(1_400);
    app.add_to_notes(seed);
    assert!(app.notes.draft(&key).is_none());
    assert!(app.notes_overlay.is_none());
}

fn click_at(app: &mut App, column: u16, row: u16) -> Effect {
    app.mouse(
        MouseEvent {
            kind: MouseEventKind::Down(MouseButton::Left),
            column,
            row,
            modifiers: KeyModifiers::NONE,
        },
        Instant::now(),
    )
}

/// A cell on the board that the painted sheet does not cover.
fn outside(app: &App) -> (u16, u16) {
    let outer = app.notes_overlay.as_ref().unwrap().modal_outer().unwrap();
    assert!(outer.x > 0, "the sheet leaves a margin to click in");
    (0, 0)
}

#[test]
fn an_outside_press_keeps_the_page_and_does_not_change_selection() {
    let (mut app, _) = opened(vec![link(1), todo(2)]);
    paint(&app);
    let (x, y) = outside(&app);
    let selected = app.selected;
    assert_eq!(click_at(&mut app, x, y), Effect::None);
    assert!(app.notes_overlay.is_some());
    assert_eq!(
        app.selected, selected,
        "the press does not change the selection"
    );
}

#[test]
fn a_press_inside_the_sheet_keeps_the_list_open() {
    let (mut app, _) = opened(vec![link(1), todo(2)]);
    paint(&app);
    let outer = app.notes_overlay.as_ref().unwrap().modal_outer().unwrap();
    click_at(&mut app, outer.x + 2, outer.y + 1);
    assert!(app.notes_overlay.is_some());
}

#[test]
fn an_outside_press_keeps_the_unsent_form() {
    let (mut app, key) = opened(vec![todo(1)]);
    press(&mut app, KeyCode::Char('n'));
    type_text(&mut app, "half typed");
    assert!(app.notes.draft(&key).is_some());
    paint(&app);
    let (x, y) = outside(&app);
    click_at(&mut app, x, y);
    assert!(app.notes_overlay.is_some());
    assert!(
        app.notes.draft(&key).is_some(),
        "the draft is kept, as Esc keeps it"
    );
}

#[test]
fn an_outside_press_during_delete_leaves_the_item_in_place() {
    let (mut app, key) = opened(vec![todo(1)]);
    press(&mut app, KeyCode::Char('x'));
    paint(&app);
    let (x, y) = outside(&app);
    let effect = click_at(&mut app, x, y);
    assert_eq!(effect, Effect::None, "no delete write was sent");
    assert!(app.notes_overlay.is_some());
    assert!(app.notes.preview(&key).is_some());
}

#[test]
fn a_sheet_that_was_not_painted_never_dismisses() {
    let (mut app, _) = opened(vec![todo(1)]);
    paint(&app);
    app.peek_areas.clear();
    click_at(&mut app, 0, 0);
    assert!(app.notes_overlay.is_some());
}

#[test]
fn an_outside_press_on_a_dialog_above_the_list_keeps_the_lists_unsent_form() {
    let (mut app, key) = opened(vec![todo(1)]);
    press(&mut app, KeyCode::Char('n'));
    type_text(&mut app, "half typed");
    app.checklist = Some(crate::board::checklist::Controller::new(1, None));
    assert_eq!(app.overlay(), Some(crate::board::app::Overlay::Checklist));
    paint(&app);
    click_at(&mut app, 0, 0);
    assert!(
        app.checklist.is_none() || !app.checklist_shown(),
        "the upper dialog closed"
    );
    assert!(
        app.notes_overlay.is_some(),
        "the list is still open under it"
    );
    assert!(app.notes.draft(&key).is_some(), "its unsent form survives");
}

fn opened_link(effect: &Effect) -> bool {
    matches!(effect, Effect::Act(Request::Open { link, .. }) if link == "https://example.com/a")
}

#[test]
fn enter_opens_a_link_on_the_page_and_the_member_overlay() {
    let (mut app, _) = opened(vec![link(1)]);
    assert!(opened_link(&press(&mut app, KeyCode::Enter)));
    assert_eq!(press(&mut app, KeyCode::Char(' ')), Effect::None);
    assert!(paint_wide(&app).contains("⏎ open"));

    let (mut app, key) = read_with(vec![link(1)]);
    app.open_notes_adding(key);
    type_text(&mut app, "new item");
    let (task, _) = write_of(press(&mut app, KeyCode::Enter));
    accepted(&mut app, &task, vec![link(1), todo(2)], Some(id(2)));
    paint(&app);
    press(&mut app, KeyCode::Up);
    assert!(opened_link(&press(&mut app, KeyCode::Enter)));
    assert_eq!(press(&mut app, KeyCode::Char(' ')), Effect::None);
}

#[test]
fn enter_on_a_row_without_a_link_does_nothing_and_hides_the_hint() {
    let (mut app, _) = opened(vec![todo(1)]);
    assert_eq!(press(&mut app, KeyCode::Enter), Effect::None);
    assert_eq!(press(&mut app, KeyCode::Char(' ')), Effect::None);
    let screen = paint_wide(&app);
    assert!(!screen.contains("⏎ open"), "{screen}");
}

/// The text inside the painted sheet at `width` columns, one string per line.
fn sheet_at(app: &App, width: u16) -> (ratatui::layout::Rect, Vec<String>) {
    let mut terminal = Terminal::new(TestBackend::new(width, 40)).unwrap();
    terminal
        .draw(|frame| crate::board::view::render(frame, app))
        .unwrap();
    let buffer = terminal.backend().buffer();
    let outer = app.notes_overlay.as_ref().unwrap().modal_outer().unwrap();
    let lines = (outer.top()..outer.bottom())
        .map(|y| {
            (outer.left()..outer.right())
                .map(|x| buffer[(x, y)].symbol())
                .collect()
        })
        .collect();
    (outer, lines)
}

fn long(n: u8, title: &str, reference: &str) -> ItemView {
    let mut item = view(n, Some(reference), Completion::Open, false);
    item.item.content.title = title.into();
    item
}

const LONG_TITLE: &str = "Report links: PM status page, usage analysis, daily report #1053, night plan and the follow-up review of every open request";
const LONG_URL: &str = "https://127.0.0.1:50711/colab/p/161644f1-5d0f-4c11-9a54-7a2f0c3be8d1/section/report?view=wide&tab=usage";

#[test]
fn the_pane_wraps_whole_titles_and_links() {
    for width in [60, 100, 160] {
        let (mut app, _) = opened(vec![long(1, LONG_TITLE, LONG_URL)]);
        let (outer, lines) = sheet_at(&app, width);
        assert!(outer.width <= width, "{outer:?}");
        // The last line is the footer, which may be cut at a narrow width.
        let words = lines[..lines.len() - 1].join(" ");
        let words: Vec<&str> = words.split_whitespace().collect();
        assert!(
            words.join(" ").contains(LONG_TITLE),
            "{width}: the whole title: {lines:#?}"
        );
        assert!(
            words
                .concat()
                .contains(LONG_URL.trim_start_matches("https://")),
            "{width}: the whole link: {lines:#?}"
        );
        assert!(
            !words.concat().contains('…'),
            "{width}: nothing cut: {lines:#?}"
        );
        let link_cells = app.notes_overlay.as_ref().unwrap().link_hits.borrow();
        let first = link_cells.iter().find(|hit| hit.link == 0).unwrap().area;
        let last = link_cells
            .iter()
            .rev()
            .find(|hit| hit.link == 0)
            .unwrap()
            .area;
        if width == 60 {
            assert!(last.y > first.y, "the link wraps onto another row");
        }
        drop(link_cells);
        assert!(
            matches!(click_at(&mut app, last.x, last.y), Effect::Act(Request::Open { link, .. }) if link == LONG_URL)
        );
    }
}

#[test]
fn the_cursor_row_is_highlighted_on_both_lines() {
    let (app, _) = opened(vec![link(1), todo(2)]);
    paint(&app);
    let ui = app.notes_overlay.as_ref().unwrap().ui.borrow();
    let row = crate::board::picker_surface::evidence::row(&ui, id(1).as_str());
    assert_eq!(row.height, 2, "two lines for one item");
}

fn pointer_at(app: &mut App, column: u16, row: u16) {
    app.mouse(
        MouseEvent {
            kind: MouseEventKind::Moved,
            column,
            row,
            modifiers: KeyModifiers::NONE,
        },
        Instant::now(),
    );
}

fn link_area(app: &App, item: u8) -> ratatui::layout::Rect {
    app.notes_overlay
        .as_ref()
        .unwrap()
        .link_hits
        .borrow()
        .iter()
        .find(|hit| hit.row == id(item).as_str() && hit.link == 0)
        .map(|hit| hit.area)
        .expect("a painted link")
}

#[test]
fn a_click_on_a_link_opens_it_and_a_click_on_the_title_chooses_the_row() {
    let (mut app, _) = opened(vec![
        link(1),
        view(2, Some("https://example.org/b"), Completion::Open, false),
    ]);
    paint(&app);
    let area = link_area(&app, 2);
    let effect = click_at(&mut app, area.x, area.y);
    assert!(
        matches!(&effect, Effect::Act(Request::Open { link, .. }) if link == "https://example.org/b"),
        "{effect:?}"
    );
    assert_eq!(
        app.notes_overlay
            .as_ref()
            .unwrap()
            .ui
            .borrow()
            .picker
            .list
            .selected(),
        Some(id(2).as_str()),
        "the opened row is the chosen one"
    );
    paint(&app);
    let title = link_area(&app, 1);
    let effect = click_at(&mut app, title.x + 2, title.y - 1);
    assert_eq!(effect, Effect::None, "clicking a row only selects it");
    assert_eq!(
        app.notes_overlay
            .as_ref()
            .unwrap()
            .ui
            .borrow()
            .picker
            .list
            .selected(),
        Some(id(1).as_str()),
        "a press on the title chooses the row"
    );
}

#[test]
fn the_pointer_highlights_only_the_link_under_it() {
    let (mut app, _) = opened(vec![
        link(1),
        view(2, Some("https://example.org/b"), Completion::Open, false),
    ]);
    paint(&app);
    let area = link_area(&app, 2);
    let style_at = |app: &App, area: ratatui::layout::Rect| {
        let mut terminal = Terminal::new(TestBackend::new(120, 40)).unwrap();
        terminal
            .draw(|frame| crate::board::view::render(frame, app))
            .unwrap();
        terminal.backend().buffer()[(area.x + 2, area.y)].modifier
    };
    use ratatui::style::Modifier;
    assert!(
        !style_at(&app, area).contains(Modifier::UNDERLINED),
        "at rest"
    );
    pointer_at(&mut app, area.x + 2, area.y);
    assert!(
        style_at(&app, area).contains(Modifier::UNDERLINED),
        "under the pointer"
    );
    let other = link_area(&app, 1);
    assert!(
        style_at(&app, other).contains(Modifier::UNDERLINED),
        "the cursor row's link is highlighted too"
    );
    pointer_at(&mut app, 0, 0);
    assert!(
        !style_at(&app, area).contains(Modifier::UNDERLINED),
        "left again"
    );
}

#[test]
fn a_web_link_inside_a_title_highlights_under_the_pointer_and_opens_on_a_press() {
    let mut titled = todo(2);
    titled.item.content.title = "Read https://example.org/spec and reply".into();
    let (mut app, _) = opened(vec![link(1), titled]);
    paint(&app);
    let cells: Vec<_> = app
        .notes_overlay
        .as_ref()
        .unwrap()
        .link_hits
        .borrow()
        .iter()
        .filter(|hit| hit.row == id(2).as_str())
        .cloned()
        .collect();
    assert_eq!(cells.len(), "https://example.org/spec".len(), "{cells:?}");
    assert!(
        cells
            .iter()
            .all(|hit| hit.link == 1 && hit.url == "https://example.org/spec")
    );
    let first = cells[0].area;
    let underlined = |app: &App, x: u16, y: u16| {
        let mut terminal = Terminal::new(TestBackend::new(120, 40)).unwrap();
        terminal
            .draw(|frame| crate::board::view::render(frame, app))
            .unwrap();
        terminal.backend().buffer()[(x, y)]
            .modifier
            .contains(ratatui::style::Modifier::UNDERLINED)
    };
    assert!(!underlined(&app, first.x, first.y), "at rest");
    pointer_at(&mut app, first.x + 3, first.y);
    assert!(underlined(&app, first.x, first.y), "under the pointer");
    assert!(
        !underlined(&app, first.x - 2, first.y),
        "the words around the link are not"
    );
    let effect = click_at(&mut app, first.x + 3, first.y);
    assert!(
        matches!(&effect, Effect::Act(Request::Open { link, .. }) if link == "https://example.org/spec"),
        "{effect:?}"
    );
    assert_eq!(
        app.notes_overlay
            .as_ref()
            .unwrap()
            .ui
            .borrow()
            .picker
            .list
            .selected(),
        Some(id(2).as_str())
    );
}

#[test]
fn esc_closes_the_checklist_page_and_keeps_an_unsent_form() {
    let (mut app, key) = opened(vec![todo(1)]);
    press(&mut app, KeyCode::Char('n'));
    type_text(&mut app, "half typed");
    press(&mut app, KeyCode::Esc);
    assert!(app.notes_overlay.is_none());
    assert!(app.notes.draft(&key).is_some());
}

#[test]
fn a_kept_draft_reopens_with_discard_reached_by_arrows() {
    let (mut app, key) = opened(vec![]);
    press(&mut app, KeyCode::Char('n'));
    assert!(
        !paint(&app).contains("Discard"),
        "a fresh form has no Discard"
    );
    press(&mut app, KeyCode::Tab);
    assert_eq!(app.notes.draft(&key).unwrap().focus, 0, "Tab does nothing");
    type_text(&mut app, "half a thought");
    press(&mut app, KeyCode::Esc);
    assert!(app.notes_overlay.is_none() && app.notes.draft(&key).is_some());

    assert_eq!(app.open_notes(), Effect::None);
    assert!(app.notes.draft(&key).unwrap().reopened);
    assert!(paint(&app).contains("Discard"));
    // Title → Link → Discard.
    press(&mut app, KeyCode::Down);
    press(&mut app, KeyCode::Down);
    assert!(paint(&app).contains("› Discard"));
    assert_eq!(press(&mut app, KeyCode::Enter), Effect::None);
    assert!(
        app.notes.draft(&key).is_none(),
        "Discard drops the kept draft"
    );
}

#[test]
fn reopen_keeps_the_focused_field_when_the_discard_line_appears() {
    let (mut app, key) = opened(vec![]);
    press(&mut app, KeyCode::Char('n'));
    type_text(&mut app, "half");
    press(&mut app, KeyCode::Down);
    assert_eq!(app.notes.draft(&key).unwrap().field(), Some(1), "on Link");
    press(&mut app, KeyCode::Esc);
    app.open_notes();
    let draft = app.notes.draft(&key).unwrap();
    assert!(draft.reopened);
    assert_eq!(
        draft.field(),
        Some(1),
        "still on Link: Discard follows the fields"
    );
    assert!(!draft.on_discard());
    assert_ne!(
        press(&mut app, KeyCode::Enter),
        Effect::None,
        "Enter saves; it never discards"
    );
}

#[test]
fn checklist_hash_still_quotes_an_item_into_talk() {
    let item = todo(1);
    let reference = format!("#item 1 ({})", item.item.id.short_in([&item.item.id]));
    let (mut app, _) = read_with(vec![item]);
    press(&mut app, KeyCode::Enter);
    type_text(&mut app, "draft");
    press_with(&mut app, KeyCode::Char('l'), KeyModifiers::CONTROL);
    press(&mut app, KeyCode::Char('#'));
    assert!(app.notes_overlay.is_none());
    let text = app.input.as_ref().unwrap().text.as_str();
    assert!(
        text.contains("draft") && text.contains(&reference),
        "{text:?}"
    );
}

fn work_references(app: &mut App) {
    app.work.apply(
        std::time::Instant::now(),
        Ok(
            crate::board::work_references::Snapshot::decode(&serde_json::json!({
                "spaceId": "work-space",
                "pages": [{
                    "pageId": "12345678-aaaa-4aaa-8aaa-123456789abc",
                    "workNumber": "TUI-12",
                    "title": "Terminal resize",
                    "summary": {
                        "status": "working",
                        "sections": [{
                            "id": "12345678-cccc-4ccc-8ccc-123456789abc",
                            "title": "Resize details",
                            "state": "working"
                        }],
                        "todos": [{
                            "id": "12345678-bbbb-4bbb-8bbb-123456789abc",
                            "number": "TUI-13",
                            "text": "Check narrow pane",
                            "checked": false
                        }]
                    }
                }]
            }))
            .unwrap(),
        ),
    );
}

#[test]
fn talk_splits_colab_references_and_sends_their_source_and_titles() {
    let (mut app, _) = read_with(vec![todo(1)]);
    work_references(&mut app);
    press(&mut app, KeyCode::Enter);
    type_text(&mut app, "#");
    let screen = paint(&app);
    assert!(screen.contains("TUI-12 Terminal resize"), "{screen}");
    assert!(screen.contains("Resize details"), "{screen}");
    assert!(!screen.contains("TUI-13 Check narrow pane"), "{screen}");
    assert!(screen.contains("● In progress"), "{screen}");
    assert!(!screen.contains("item 1"), "{screen}");
    type_text(&mut app, "#narrow");
    let screen = paint(&app);
    assert!(screen.contains("TUI-13 Check narrow pane"), "{screen}");
    assert!(!screen.contains("Resize details"), "{screen}");
    assert!(!screen.contains("Terminal resize"), "{screen}");
    press(&mut app, KeyCode::Enter);
    assert_eq!(
        app.input.as_ref().unwrap().text.as_str(),
        "tmt/colab/TUI-13 "
    );
    type_text(&mut app, "and #tui-12");
    press(&mut app, KeyCode::Enter);
    assert_eq!(
        app.input.as_ref().unwrap().text.as_str(),
        "tmt/colab/TUI-13 and tmt/colab/TUI-12 "
    );
    type_text(&mut app, "plus `#TUI-12` plus #7420");
    let sent = press(&mut app, KeyCode::Enter);
    let Effect::Act(Request::Chat { text, .. } | Request::Talk { text, .. }) = sent else {
        panic!("expected the Talk body, got {sent:?}");
    };
    assert_eq!(
        text,
        "tmt/colab/TUI-13 (Check narrow pane) and tmt/colab/TUI-12 (Terminal resize) plus `#TUI-12` plus #7420"
    );
    let painted = paint(&app);
    assert_eq!(
        painted
            .matches("tmt/colab/TUI-13 Check narrow pane")
            .count(),
        1,
        "{painted}"
    );
}

#[test]
fn colab_picker_keeps_keyboard_selection_visible_at_each_width() {
    for width in [160, 100, 80, 60] {
        let mut app = reference_case("colab-page-picker", crate::look::Look::default(), width, 36);
        let shown = paint_at(&app, width);
        assert!(
            shown.contains("Terminal resize") && shown.contains("Resize details"),
            "{shown}"
        );
        assert_eq!(app.mentions.completion.matches.len(), 2);
        press(&mut app, KeyCode::Up);
        assert_eq!(app.mentions.completion.selected, 0);
        press(&mut app, KeyCode::Down);
        press(&mut app, KeyCode::Down);
        assert_eq!(app.mentions.completion.selected, 1);
        let shown = paint_at(&app, width);
        assert!(
            shown
                .lines()
                .any(|line| line.contains("› ") && line.contains("Resize details")),
            "{shown}"
        );
        press(&mut app, KeyCode::Tab);
        assert_eq!(
            app.input.as_ref().unwrap().text.as_str(),
            "colab://block/12345678-aaaa-4aaa-8aaa-123456789abc/12345678-cccc-4ccc-8ccc-123456789abc "
        );
        assert!(!app.mentions.completion.open());

        let mut app = reference_case("colab-todo-picker", crate::look::Look::default(), width, 36);
        let shown = paint_at(&app, width);
        assert!(
            shown
                .lines()
                .any(|line| line.contains("› ") && line.contains("TUI-13")),
            "{shown}"
        );
        press(&mut app, KeyCode::Up);
        press(&mut app, KeyCode::Down);
        assert_eq!(app.mentions.completion.selected, 0);
        press(&mut app, KeyCode::Esc);
        assert_eq!(app.input.as_ref().unwrap().text.as_str(), "##");
        assert!(!app.mentions.completion.open());
    }
}

#[test]
fn received_work_reference_opens_its_block_or_copies_only_the_number() {
    let mut app = reference_case("work-reference-menu", crate::look::Look::default(), 160, 36);
    let menu = app
        .menu
        .as_ref()
        .expect("Enter opens the Work reference menu");
    assert_eq!(menu.title, "#TUI-13");
    assert_eq!(
        menu.entries
            .iter()
            .map(|entry| entry.label.as_str())
            .collect::<Vec<_>>(),
        ["Open in Colab", "Copy number"]
    );
    assert_eq!(
        press(&mut app, KeyCode::Enter),
        Effect::OpenWorkPage(crate::board::work_references::OpenTarget {
            page: "12345678-aaaa-4aaa-8aaa-123456789abc".into(),
            block: Some("12345678-bbbb-4bbb-8bbb-123456789abc".into()),
        })
    );
    let mut app = reference_case("work-reference-menu", crate::look::Look::default(), 160, 36);
    press(&mut app, KeyCode::Down);
    assert!(matches!(press(&mut app, KeyCode::Enter),
        Effect::Act(Request::Copy { text, .. }) if text == "TUI-13"));
}

#[test]
fn transcript_reference_only_offers_to_open_its_item() {
    let second = todo(2);
    let reference = format!(
        "#item 2 ({})",
        second.item.id.short_in([&todo(1).item.id, &second.item.id])
    );
    let (mut app, _) = read_with(vec![todo(1), second]);
    app.focus = 1;
    let leading = "#tracking then ";
    let source = format!("{leading}{reference}, #missing (deadbeef), and `{reference}`");
    let mapped =
        crate::board::markdown::render_conversation_with_members(&source, 100, app.look(), None);
    let mut terminal = Terminal::new(TestBackend::new(100, 30)).unwrap();
    terminal
        .draw(|frame| {
            app.member_links.borrow_mut().begin_frame(frame.area());
            crate::board::member_links::paint_hits(
                frame,
                &app,
                frame.area(),
                0,
                mapped.lines.len(),
                &mapped.mentions,
                crate::board::member_links::Paint {
                    reader: true,
                    role: tmt_cli_style::Role::Text,
                    transcript: None,
                },
            );
        })
        .unwrap();

    let buffer = terminal.backend().buffer();
    let underlined = |column| {
        buffer[(column, 0)]
            .modifier
            .contains(ratatui::style::Modifier::UNDERLINED)
    };
    assert!(!underlined(0), "the earlier hashtag is ordinary text");
    assert!(
        underlined(leading.len() as u16),
        "the item caption is a link"
    );

    assert!(
        app.member_link_key(KeyEvent::new(KeyCode::Right, KeyModifiers::NONE))
            .is_some()
    );
    assert!(
        app.member_link_key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE))
            .is_some()
    );
    let entries = &app.menu.as_ref().expect("reference menu").entries;
    assert_eq!(entries.len(), 1);
    assert_eq!(entries[0].label, "Open in checklist");
    press(&mut app, KeyCode::Enter);
    let controller = app.notes_overlay.as_ref().expect("Checklist page");
    assert_eq!(controller.reveal.borrow().as_ref(), Some(&todo(2).item.id));
}
