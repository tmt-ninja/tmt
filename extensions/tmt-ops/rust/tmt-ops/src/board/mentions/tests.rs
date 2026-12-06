use super::*;
use crate::board::app::{Request, tests::crew};
use ratatui::crossterm::event::KeyModifiers;
fn key(app: &mut App, code: KeyCode) -> Effect {
    app.key(KeyEvent::new(code, KeyModifiers::NONE))
}
fn draw_completion(app: &App) -> ratatui::buffer::Buffer {
    use ratatui::{Terminal, backend::TestBackend};
    app.input_viewport.set(Some((Rect::new(0, 12, 100, 1), 0)));
    let mut terminal = Terminal::new(TestBackend::new(100, 18)).unwrap();
    terminal.draw(|frame| render(frame, app)).unwrap();
    terminal.backend().buffer().clone()
}
fn app() -> App {
    let mut app = crew(Default::default());
    app.view.as_mut().unwrap().me = Some("Ben".into());
    app.view.as_mut().unwrap().me_id = Some("ben-id".into());
    app.references = crate::board::inventory::Inventory::from_listed(&Ok(
        serde_json::json!({"identities":[{"id":"docs-id","name":"docs"}]}),
    ));
    app.ask(
        String::new(),
        Compose::Talk {
            to: "auth-fix".into(),
        },
        "product".into(),
    );
    app
}
#[test]
fn both_mention_triggers_insert_the_canonical_identity_fold() {
    for trigger in ["@", "tmt/"] {
        for accept in [KeyCode::Enter, KeyCode::Tab] {
            let mut app = app();
            app.paste(&format!("ask {trigger}do"));
            assert!(app.mentions.completion.open(), "{trigger}");
            assert_eq!(app.mentions.completion.matches[0].id, "agent:docs-id");
            assert_eq!(key(&mut app, accept), Effect::None);
            let input = app.input.as_ref().unwrap();
            assert_eq!(input.text.as_str(), "ask tmt/docs ");
            assert_eq!(mentioned(&input.text.folds()[0]), Some("docs-id"));
            assert!(input.text.folds()[0].expanded);
            assert_eq!(
                input.compose,
                Compose::Talk {
                    to: "auth-fix".into()
                }
            );
            app.references = crate::board::inventory::Inventory::from_listed(&Ok(
                serde_json::json!({"identities":[{"id":"docs-id","name":"Docs","canonicalName":"docs-2"},{"id":"other","name":"docs"}]}),
            ));
            assert!(matches!(key(&mut app, KeyCode::Enter),
                Effect::Act(Request::Talk { to, text, .. })
                if to == "auth-fix" && text == "ask tmt/docs-2 "));
        }
    }
}

#[test]
fn both_mention_triggers_obey_word_starts_and_escape_dismissal() {
    for prefix in ["", "ask ", "line\n", "\u{2003}"] {
        for trigger in ["@", "tmt/"] {
            let mut app = app();
            app.paste(&format!("{prefix}{trigger}do"));
            assert!(app.mentions.completion.open(), "{prefix:?}{trigger}");
            assert_eq!(app.mentions.completion.matches[0].id, "agent:docs-id");
            key(&mut app, KeyCode::Esc);
            app.update_mentions();
            assert!(
                !app.mentions.completion.open(),
                "dismissed token stays closed"
            );
        }
    }
    for literal in ["foo@bar", "footmt/docs", "@@docs", "tmt/tmt/docs"] {
        let mut app = app();
        app.paste(literal);
        assert!(!app.mentions.completion.open(), "{literal}");
        assert!(matches!(key(&mut app, KeyCode::Enter),
            Effect::Act(Request::Talk { to, text, .. })
            if to == "auth-fix" && text == literal));
    }
}

#[test]
fn an_uncompleted_at_query_stays_literal_on_send() {
    let mut app = app();
    app.paste("@x");
    assert!(app.mentions.completion.open());
    assert!(app.mentions.completion.matches.is_empty());
    key(&mut app, KeyCode::Esc);
    assert!(matches!(key(&mut app, KeyCode::Enter),
        Effect::Act(Request::Talk { to, text, .. })
        if to == "auth-fix" && text == "@x"));
}

#[test]
fn clicking_either_trigger_replaces_its_whole_token_without_sending() {
    for trigger in ["@", "tmt/"] {
        let mut app = app();
        app.paste(&format!("ask {trigger}do"));
        assert!(app.mentions.completion.open(), "{trigger}");
        draw_completion(&app);
        let (area, _) = app.mentions.hits.borrow()[0];
        assert_eq!(
            app.mouse(
                MouseEvent {
                    kind: MouseEventKind::Down(MouseButton::Left),
                    column: area.x,
                    row: area.y,
                    modifiers: KeyModifiers::NONE,
                },
                std::time::Instant::now()
            ),
            Effect::None
        );
        let input = app.input.as_ref().unwrap();
        assert_eq!(input.text.as_str(), "ask tmt/docs ");
        assert_eq!(mentioned(&input.text.folds()[0]), Some("docs-id"));
        assert_eq!(
            input.compose,
            Compose::Talk {
                to: "auth-fix".into()
            }
        );
    }
}

#[test]
fn every_conversation_mode_names_the_actual_recipient_and_inserts_only_text() {
    for compose in [
        Compose::Talk {
            to: "worker".into(),
        },
        Compose::Annotate {
            to: "lead".into(),
            row: "worker".into(),
        },
        Compose::AskLead {
            to: "lead".into(),
            sender: "Ben".into(),
        },
    ] {
        let recipient = match &compose {
            Compose::Talk { to } | Compose::Annotate { to, .. } | Compose::AskLead { to, .. } => to,
            _ => unreachable!(),
        };
        let mut app = app();
        app.ask(String::new(), compose.clone(), "product".into());
        for ch in "tmt/docs".chars() {
            assert_eq!(key(&mut app, KeyCode::Char(ch)), Effect::None);
        }
        let buffer = draw_completion(&app);
        let painted: String = buffer.content.iter().map(|cell| cell.symbol()).collect();
        assert!(painted.contains("Agents · @ / tmt/"));
        assert!(painted.contains(&format!("text only, sent to {recipient}")));
        assert_eq!(key(&mut app, KeyCode::Enter), Effect::None);
        let input = app.input.as_ref().unwrap();
        assert_eq!(input.compose, compose);
        assert_eq!(input.text.as_str(), "tmt/docs ");
        assert!(!app.mentions.completion.open());
    }
}

#[test]
fn clicking_a_painted_candidate_inserts_without_sending_or_retargeting() {
    let mut app = app();
    for ch in "tmt/docs".chars() {
        key(&mut app, KeyCode::Char(ch));
    }
    draw_completion(&app);
    let (area, _) = app.mentions.hits.borrow()[0];
    let compose = app.input.as_ref().unwrap().compose.clone();
    assert_eq!(
        app.mouse(
            MouseEvent {
                kind: MouseEventKind::Down(MouseButton::Left),
                column: area.x,
                row: area.y,
                modifiers: KeyModifiers::NONE,
            },
            std::time::Instant::now()
        ),
        Effect::None
    );
    let input = app.input.as_ref().unwrap();
    assert_eq!(input.text.as_str(), "tmt/docs ");
    assert_eq!(input.compose, compose);
    assert!(!app.mentions.completion.open());
}

#[test]
fn fuzzy_picker_bolds_only_matched_label_characters_and_fills_the_selected_row_neutrally() {
    let mut app = app();
    for ch in "tmt/dcs".chars() {
        key(&mut app, KeyCode::Char(ch));
    }
    let buffer = draw_completion(&app);
    assert_eq!(app.mentions.completion.matches[0].label, "docs");
    let (area, _) = app.mentions.hits.borrow()[0];
    let label = (area.x..area.right())
        .find(|x| buffer[(*x, area.y)].symbol() == "d")
        .unwrap();
    for (offset, bold) in [(0, true), (1, false), (2, true), (3, true)] {
        assert_eq!(
            buffer[(label + offset, area.y)]
                .modifier
                .contains(ratatui::style::Modifier::BOLD),
            bold
        );
    }
    assert_eq!(
        buffer[(area.right() - 1, area.y)].bg,
        app.look().role(Role::Track).bg.unwrap()
    );
    assert!(
        !buffer[(label, area.y)]
            .modifier
            .contains(ratatui::style::Modifier::REVERSED)
    );
    let before = app.input.as_ref().unwrap().compose.clone();
    key(&mut app, KeyCode::Tab);
    assert_eq!(app.input.as_ref().unwrap().text.as_str(), "tmt/docs ");
    assert_eq!(app.input.as_ref().unwrap().compose, before);
}

#[test]
fn picker_stays_outside_the_whole_composer_band_including_its_header() {
    let mut app = app();
    for ch in "tmt/docs".chars() {
        key(&mut app, KeyCode::Char(ch));
    }
    let band = Rect::new(0, 10, 100, 5);
    app.input_band.set(Some(band));
    draw_completion(&app);
    assert!(!app.mentions.hits.borrow().is_empty());
    for (area, _) in app.mentions.hits.borrow().iter() {
        let picker = Rect {
            height: area.height + 1,
            ..*area
        };
        assert!(
            picker.intersection(band).is_empty(),
            "candidate and picker footer must both stay outside {band:?}: {picker:?}"
        );
    }
}

#[test]
fn the_picker_offers_agents_only_and_a_chosen_mention_keeps_its_identity_through_a_rename() {
    let mut app = app();
    for ch in "tmt/".chars() {
        assert_eq!(key(&mut app, KeyCode::Char(ch)), Effect::None);
    }
    assert!(app.mentions.completion.open());
    assert!(
        app.mentions
            .completion
            .matches
            .iter()
            .all(|candidate| candidate.kind == "agent"),
        "no squads"
    );
    for ch in "do".chars() {
        key(&mut app, KeyCode::Char(ch));
    }
    assert_eq!(key(&mut app, KeyCode::Tab), Effect::None);
    let input = app.input.as_ref().unwrap();
    assert_eq!(input.text, "tmt/docs ");
    let fold = &input.text.folds()[0];
    assert_eq!(mentioned(fold), Some("docs-id"));
    assert!(fold.expanded, "a mention stays text in the composer");
    // The agent is renamed before the send: the body names the same agent.
    app.references = crate::board::inventory::Inventory::from_listed(&Ok(
        serde_json::json!({"identities":[{"id":"docs-id","name":"Docs","canonicalName":"docs-2"},{"id":"other","name":"docs"}]}),
    ));
    assert!(
        matches!(key(&mut app,KeyCode::Enter),Effect::Act(Request::Talk { to,text,.. }) if to=="auth-fix" && text=="tmt/docs-2 ")
    );
}

#[test]
fn an_edited_mention_is_sent_as_typed() {
    let mut app = app();
    for ch in "tmt/do".chars() {
        key(&mut app, KeyCode::Char(ch));
    }
    key(&mut app, KeyCode::Tab);
    // Backspace over the trailing space and into the name edits the mention's text.
    key(&mut app, KeyCode::Backspace);
    key(&mut app, KeyCode::Backspace);
    let input = app.input.as_ref().unwrap();
    assert_eq!(input.text, "tmt/doc");
    assert!(
        input
            .text
            .folds()
            .iter()
            .all(|fold| mentioned(fold).is_none())
    );
    app.references = crate::board::inventory::Inventory::from_listed(&Ok(
        serde_json::json!({"identities":[{"id":"docs-id","name":"renamed"}]}),
    ));
    key(&mut app, KeyCode::Esc);
    assert!(
        matches!(key(&mut app,KeyCode::Enter),Effect::Act(Request::Talk { text,.. }) if text=="tmt/doc")
    );
}
#[test]
fn no_matches_and_escape_capture_keys_without_closing_the_composer() {
    let mut app = app();
    for ch in "tmt/pxoj1".chars() {
        key(&mut app, KeyCode::Char(ch));
    }
    assert!(app.mentions.completion.open());
    assert!(app.mentions.completion.matches.is_empty());
    assert_eq!(key(&mut app, KeyCode::Enter), Effect::None);
    assert!(app.input.is_some());
    key(&mut app, KeyCode::Esc);
    assert!(!app.mentions.completion.open());
    assert!(app.input.is_some());
    assert_eq!(app.input.as_ref().unwrap().text, "tmt/pxoj1");
    key(&mut app, KeyCode::Esc);
    assert!(app.input.is_none());
}

#[test]
fn missing_inventory_offers_no_agents_or_squads_from_tab_names() {
    let mut app = app();
    app.references = Default::default();
    for ch in "tmt/docs".chars() {
        key(&mut app, KeyCode::Char(ch));
    }
    assert!(app.mentions.completion.open());
    assert!(app.mentions.completion.matches.is_empty());
}
#[test]
fn insertion_carries_plain_text_across_renames() {
    let mut app = app();
    for ch in "tmt/docs".chars() {
        key(&mut app, KeyCode::Char(ch));
    }
    key(&mut app, KeyCode::Tab);
    app.view.as_mut().unwrap().document["sections"][1]["rows"][0]["name"] =
        serde_json::json!("renamed");
    assert_eq!(app.input.as_ref().unwrap().text, "tmt/docs ");
    assert!(
        matches!(key(&mut app,KeyCode::Enter),Effect::Act(Request::Talk { to,text,.. }) if to=="auth-fix" && text=="tmt/docs ")
    );
}

#[test]
fn global_inventory_includes_common_pool_agents_by_identity_id() {
    let inventory = crate::board::inventory::Inventory::from_listed(&Ok(
        serde_json::json!({"identities":[{"id":"agent-1","name":"pool-member"}]}),
    ));
    assert!(
        inventory
            .candidates
            .iter()
            .all(|candidate| !candidate.id.starts_with("squad:"))
    );
    assert!(
        inventory
            .candidates
            .iter()
            .any(|candidate| candidate.id == "agent:agent-1")
    );
    let mut app = app();
    app.references = inventory;
    for ch in "tmt/pool".chars() {
        key(&mut app, KeyCode::Char(ch));
    }
    assert_eq!(app.mentions.completion.matches[0].label, "pool-member");
    key(&mut app, KeyCode::Enter);
    assert_eq!(app.input.as_ref().unwrap().text, "tmt/pool-member ");
    assert!(
        matches!(app.input.as_ref().unwrap().compose, Compose::Talk { ref to } if to=="auth-fix")
    );
}

#[test]
fn status_reason_uses_completion_without_applying_status_or_changing_actor() {
    let mut app = app();
    let target = app.row_target(0).unwrap();
    let send = app.send_target(target, true).unwrap();
    app.attach_row(send, "product".into());
    app.input.as_mut().unwrap().compose = Compose::Status;
    app.start_status();
    app.status_draft.as_mut().unwrap().focus = 2;
    for ch in "tmt/docs".chars() {
        assert_eq!(key(&mut app, KeyCode::Char(ch)), Effect::None);
    }
    assert_eq!(key(&mut app, KeyCode::Enter), Effect::None);
    let draft = app.status_draft.as_ref().unwrap();
    assert_eq!(draft.reason.as_str(), "tmt/docs ");
    assert!(draft.outcome.is_none());
    assert_eq!(draft.target.as_ref().unwrap().actor, "ben-id");
}

#[test]
fn cron_message_completes_plain_text_but_schedule_is_not_a_message_field() {
    use crate::board::cronboard::{detail_id, test_cron, test_view};
    let mut app = app();
    let job = test_view("auth-fix", "old message", None);
    let id = detail_id(&job);
    app.cron.replace(Ok(test_cron(
        vec![job],
        tmt_ops::cron::ClockStatus::NoClock,
    )));
    assert_eq!(app.cron_key('E', Some(&id)), Effect::None);
    assert!(app.message_field());
    app.key(KeyEvent::new(KeyCode::Home, KeyModifiers::CONTROL));
    app.key(KeyEvent::new(
        KeyCode::End,
        KeyModifiers::CONTROL | KeyModifiers::SHIFT,
    ));
    key(&mut app, KeyCode::Backspace);
    for ch in "tmt/docs".chars() {
        key(&mut app, KeyCode::Char(ch));
    }
    assert_eq!(key(&mut app, KeyCode::Enter), Effect::None);
    assert_eq!(app.input.as_ref().unwrap().text.as_str(), "tmt/docs ");
    assert!(app.message_field(), "completion must not advance the form");
    assert_eq!(key(&mut app, KeyCode::Enter), Effect::None);
    assert!(!app.message_field(), "schedule has its own syntax");
    for ch in "tmt/".chars() {
        key(&mut app, KeyCode::Char(ch));
    }
    assert!(!app.mentions.completion.open());
}

fn message_surface(name: &str) -> App {
    let mut app = app();
    match name {
        "talk" => {}
        "reply" => {
            app.perform(&crate::action::Action::parse("reply").unwrap());
        }
        "annotation" => {
            app.ask(
                String::new(),
                Compose::Annotate {
                    to: "lead".into(),
                    row: "worker".into(),
                },
                "product".into(),
            );
        }
        "ask-lead" => {
            app.ask(
                String::new(),
                Compose::AskLead {
                    to: "lead".into(),
                    sender: "Ben".into(),
                },
                "product".into(),
            );
        }
        "status" => {
            let target = app.row_target(0).unwrap();
            let send = app.send_target(target, true).unwrap();
            app.attach_row(send, "product".into());
            app.input.as_mut().unwrap().compose = Compose::Status;
            app.start_status();
            app.status_draft.as_mut().unwrap().focus = 2;
        }
        "cron" => {
            use crate::board::cronboard::{detail_id, test_cron, test_view};
            let job = test_view("auth-fix", "old message", None);
            let id = detail_id(&job);
            app.cron.replace(Ok(test_cron(
                vec![job],
                tmt_ops::cron::ClockStatus::NoClock,
            )));
            assert_eq!(app.cron_key('E', Some(&id)), Effect::None);
        }
        _ => unreachable!(),
    }
    app.key(KeyEvent::new(KeyCode::Home, KeyModifiers::CONTROL));
    app.key(KeyEvent::new(
        KeyCode::End,
        KeyModifiers::CONTROL | KeyModifiers::SHIFT,
    ));
    key(&mut app, KeyCode::Backspace);
    app
}

#[test]
fn every_message_surface_owns_literal_keys_completion_escape_and_painted_mouse_choice() {
    for name in ["talk", "reply", "annotation", "ask-lead", "status", "cron"] {
        let mut app = message_surface(name);
        let compose = app.input.as_ref().unwrap().compose.clone();
        let current = app.current.clone();
        for ch in "tmt/pxoj1".chars() {
            assert_eq!(
                key(&mut app, KeyCode::Char(ch)),
                Effect::None,
                "{name}: {ch}"
            );
        }
        assert_eq!(app.reference_editor().unwrap().as_str(), "tmt/pxoj1");
        assert!(app.mentions.completion.open() && app.mentions.completion.matches.is_empty());
        assert_eq!(key(&mut app, KeyCode::Enter), Effect::None);
        assert_eq!(app.input.as_ref().unwrap().compose, compose);
        assert_eq!(app.current, current);
        assert_eq!(key(&mut app, KeyCode::Esc), Effect::None);
        assert!(!app.mentions.completion.open() && app.input.is_some());
        assert_eq!(app.reference_editor().unwrap().as_str(), "tmt/pxoj1");
        app.key(KeyEvent::new(KeyCode::Home, KeyModifiers::CONTROL));
        app.key(KeyEvent::new(
            KeyCode::End,
            KeyModifiers::CONTROL | KeyModifiers::SHIFT,
        ));
        key(&mut app, KeyCode::Backspace);
        for ch in "tmt/docs".chars() {
            key(&mut app, KeyCode::Char(ch));
        }
        assert_eq!(app.mentions.completion.matches[0].kind, "agent");
        draw_completion(&app);
        let (area, _) = app.mentions.hits.borrow()[0];
        assert_eq!(
            app.mouse(
                MouseEvent {
                    kind: MouseEventKind::Down(MouseButton::Left),
                    column: area.x,
                    row: area.y,
                    modifiers: KeyModifiers::NONE
                },
                std::time::Instant::now()
            ),
            Effect::None
        );
        assert_eq!(
            app.reference_editor().unwrap().as_str(),
            "tmt/docs ",
            "{name}"
        );
        assert_eq!(app.input.as_ref().unwrap().compose, compose);
        assert_eq!(app.current, current);
        assert!(!app.mentions.completion.open());
        assert!(
            app.message_field(),
            "{name}: choosing a reference never advances the form"
        );
    }
}

#[test]
fn status_reference_completion_cannot_bypass_the_reason_byte_limit() {
    let mut app = message_surface("status");
    let original = format!("{} tmt/d", "x".repeat(crate::board::app::INPUT_LIMIT - 6));
    assert_eq!(app.paste(&original), Effect::None);
    assert_eq!(app.reference_editor().unwrap().as_str(), original);
    assert_eq!(
        app.reference_editor().unwrap().as_str().len(),
        crate::board::app::INPUT_LIMIT
    );
    assert!(app.mentions.completion.open() && !app.mentions.completion.matches.is_empty());
    assert_eq!(key(&mut app, KeyCode::Enter), Effect::None);
    assert_eq!(
        app.reference_editor().unwrap().as_str(),
        original,
        "completion uses the same 4,000-byte bound as typing and paste"
    );
    assert!(app.status_draft.as_ref().unwrap().outcome.is_none());
}

#[test]
fn name_and_search_input_do_not_gain_message_completion() {
    let mut app = app();
    app.ask(String::new(), Compose::Workspace, "product".into());
    for ch in "tmt/".chars() {
        key(&mut app, KeyCode::Char(ch));
    }
    assert!(!app.message_field() && !app.mentions.completion.open());
    app.input = None;
    app.searching = true;
    for ch in "tmt/".chars() {
        key(&mut app, KeyCode::Char(ch));
    }
    assert_eq!(app.search, "tmt/");
    assert!(!app.mentions.completion.open());
}

#[test]
fn message_completion_scrolls_candidates_and_refuses_stale_painted_geometry() {
    for name in ["talk", "reply", "annotation", "ask-lead", "status", "cron"] {
        let mut app = message_surface(name);
        app.references = crate::board::inventory::Inventory::from_listed(&Ok(
            serde_json::json!({"identities": (0..12).map(|index| serde_json::json!({
                "id": format!("acquired-id-{index}"), "name": format!("docs-{index:02}")
            })).collect::<Vec<_>>()}),
        ));
        let _no_acquisition = crate::runner::forbid_commands();
        let compose = app.input.as_ref().unwrap().compose.clone();
        app.paste("tmt/docs-");
        assert_eq!(app.mentions.completion.matches.len(), 12, "{name}");
        assert_eq!(key(&mut app, KeyCode::PageDown), Effect::None);
        assert_eq!(app.mentions.completion.selected, 6);
        draw_completion(&app);
        let area = app.mentions.hits.borrow()[0].0;
        let mouse = |kind| MouseEvent {
            kind,
            column: area.x,
            row: area.y,
            modifiers: KeyModifiers::NONE,
        };
        assert_eq!(
            app.mouse(mouse(MouseEventKind::ScrollDown), std::time::Instant::now()),
            Effect::None
        );
        assert_eq!(app.mentions.completion.selected, 7);
        draw_completion(&app);
        app.invalidate_frame_geometry();
        // The completion owner relinquishes invalidated hits; outside-editor
        // focus and draft retention are handled by the input owner.
        assert!(!app.mention_mouse(mouse(MouseEventKind::Down(MouseButton::Left))));
        assert_eq!(
            app.reference_editor().unwrap().as_str(),
            "tmt/docs-",
            "{name}: stale choice must not insert"
        );
        assert_eq!(app.input.as_ref().unwrap().compose, compose);
        draw_completion(&app);
        let (last, index) = *app.mentions.hits.borrow().last().unwrap();
        let chosen = app.mentions.completion.matches[index].insertion.clone();
        assert_eq!(
            app.mouse(
                MouseEvent {
                    kind: MouseEventKind::Down(MouseButton::Left),
                    column: last.x,
                    row: last.y,
                    modifiers: KeyModifiers::NONE
                },
                std::time::Instant::now()
            ),
            Effect::None
        );
        assert_eq!(
            app.reference_editor().unwrap().as_str(),
            format!("{chosen} "),
            "{name}"
        );
        assert_eq!(app.input.as_ref().unwrap().compose, compose);
        assert!(app.message_field());
    }
}

#[test]
fn a_narrow_picker_drops_key_hints_before_it_cuts_the_recipient() {
    use ratatui::{Terminal, backend::TestBackend};
    let mut app = app();
    for ch in "tmt/docs".chars() {
        key(&mut app, KeyCode::Char(ch));
    }
    app.input_viewport.set(Some((Rect::new(0, 12, 50, 1), 0)));
    let mut terminal = Terminal::new(TestBackend::new(50, 18)).unwrap();
    terminal.draw(|frame| render(frame, &app)).unwrap();
    let painted: String = terminal
        .backend()
        .buffer()
        .content
        .iter()
        .map(|cell| cell.symbol())
        .collect();
    assert!(
        painted.contains("@ / tmt/  Tab insert  text only, sent to auth-fix"),
        "{painted}"
    );
    assert!(!painted.contains("↑↓ choose"));
}

/// The HOME oracle's picker scene: the composer holds `tmt/ni`, three agents match and the
/// second is chosen, with each row's squad and STATE cell.
pub(in crate::board) const SCENES: &[&str] = &["mention-picker"];

pub(in crate::board) fn capture_case(_scene: &str, look: crate::look::Look) -> App {
    use crate::board::activity::{ObservedActivity, Phase};
    use crate::board::app::workspace::tests::capture_case;
    use crate::board::workspace::{OpsMember, OpsMembershipState};
    let agents = [
        (
            "66666666-6666-4666-8666-000000000001",
            "night-lead",
            Phase::Working,
            false,
        ),
        (
            "66666666-6666-4666-8666-000000000002",
            "night-1",
            Phase::Idle,
            false,
        ),
        (
            "66666666-6666-4666-8666-000000000003",
            "night-2",
            Phase::Working,
            true,
        ),
    ];
    let mut app = capture_case("conversation", look);
    let roster = &mut app
        .view
        .as_mut()
        .unwrap()
        .home
        .as_mut()
        .unwrap()
        .workspace
        .roster;
    for (id, name, phase, waiting) in agents {
        roster.members.insert(
            id.into(),
            OpsMember {
                id: id.into(),
                name: name.into(),
                state: None,
                waiting,
                presence: Some(true),
                usage: None,
                activity: ObservedActivity {
                    phase,
                    ..Default::default()
                },
            },
        );
        let squad = &mut roster.squads[0];
        squad.members.push(id.into());
        squad.member_states.insert(
            id.into(),
            OpsMembershipState {
                state: None,
                waiting,
                rank: None,
                idle_over: false,
            },
        );
    }
    roster.squads[0].lead = Some(agents[0].0.into());
    app.references = crate::board::inventory::Inventory::from_listed(&Ok(serde_json::json!({
        "identities": agents
            .iter()
            .map(|(id, name, ..)| serde_json::json!({"id": id, "name": name, "canonicalName": name}))
            .collect::<Vec<_>>(),
    })));
    app.input.as_mut().unwrap().text = "".into();
    for ch in "tmt/ni".chars() {
        key(&mut app, KeyCode::Char(ch));
    }
    key(&mut app, KeyCode::Down);
    assert!(app.mentions.completion.open(), "the scene shows the picker");
    app
}

const BUILD: &str = "term_01010101010101010101010101010101";
const SECOND: &str = "term_02020202020202020202020202020202";

/// `docs` has two terminals: one named `Build`, one unnamed (Terminal 2), busy with cargo.
fn with_terminals(app: &mut App, ids: &[&str]) {
    use crate::board::member_terminals::{Completed, List, Listed};
    let listed = |id: &str| Listed {
        id: id.into(),
        socket: format!("/nonexistent/{id}.sock").into(),
        busy: id == SECOND,
        created_ms: 0,
        shell: Some("zsh".into()),
        program: (id == SECOND).then(|| "cargo".into()),
        name: (id == BUILD).then(|| "Build".into()),
    };
    app.terminals.finished(
        Completed::Listed(vec![(
            "docs-id".into(),
            List::Terminals(ids.iter().map(|id| listed(id)).collect()),
        )]),
        0,
    );
    app.sync_terminal_links();
}

#[test]
fn a_member_terminal_is_offered_as_member_and_name_and_sent_as_its_reference() {
    for trigger in ["@", "tmt/"] {
        let mut app = app();
        with_terminals(&mut app, &[BUILD, SECOND]);
        app.paste(&format!("read {trigger}docs"));
        let labels: Vec<_> = app
            .mentions
            .completion
            .matches
            .iter()
            .map(|candidate| (candidate.id.as_str(), candidate.label.as_str()))
            .collect();
        let build = format!("terminal:{BUILD}");
        let second = format!("terminal:{SECOND}");
        assert!(
            labels.contains(&(build.as_str(), "docs > Build")),
            "{labels:?}"
        );
        assert!(
            labels.contains(&(second.as_str(), "docs > Terminal 2")),
            "{labels:?}"
        );
        let index = app
            .mentions
            .completion
            .matches
            .iter()
            .position(|candidate| candidate.id == build)
            .unwrap();
        app.mentions.completion.selected = index;
        assert_eq!(key(&mut app, KeyCode::Tab), Effect::None);
        let input = app.input.as_ref().unwrap();
        let reference = format!("read tmt/terminal/{BUILD} ");
        assert_eq!(input.text.as_str(), reference);
        // The draft reads `docs > Build`; the recipient does not change.
        let fold = &input.text.folds()[0];
        assert_eq!(
            (fold.label.as_str(), fold.expanded),
            ("docs > Build", false)
        );
        assert_eq!(
            input.compose,
            Compose::Talk {
                to: "auth-fix".into()
            }
        );
        assert!(matches!(key(&mut app, KeyCode::Enter),
            Effect::Act(Request::Talk { to, text, .. })
            if to == "auth-fix" && text == reference));
    }
}

#[test]
fn only_message_fields_offer_terminals_and_an_ended_terminal_is_not_offered() {
    let mut app = app();
    with_terminals(&mut app, &[BUILD, SECOND]);
    assert_eq!(app.terminal_candidates().len(), 2);
    app.input.as_mut().unwrap().compose = Compose::Cron;
    assert!(app.terminal_candidates().is_empty());
    app.input.as_mut().unwrap().compose = Compose::Talk {
        to: "auth-fix".into(),
    };
    // A re-list without SECOND ends it: it leaves the menu and the transcript names.
    with_terminals(&mut app, &[BUILD]);
    let offered: Vec<_> = app
        .terminal_candidates()
        .into_iter()
        .map(|candidate| candidate.label)
        .collect();
    assert_eq!(offered, ["docs > Build"]);
    assert!(app.references.terminals.contains_key(BUILD));
    assert!(!app.references.terminals.contains_key(SECOND));
}

#[test]
fn a_sent_terminal_reference_reads_as_member_and_name_or_terminal_ended() {
    let mut app = app();
    // SECOND was listed, then a re-list no longer had it: the board saw it end.
    with_terminals(&mut app, &[BUILD, SECOND]);
    with_terminals(&mut app, &[BUILD]);
    let text = format!("see tmt/terminal/{BUILD} and tmt/terminal/{SECOND}.");
    let mapped = crate::board::markdown::render_conversation_with_members(
        &text,
        80,
        crate::look::Look::default(),
        Some(&app.references),
    );
    let shown: String = mapped.lines[0]
        .spans
        .iter()
        .map(|span| span.content.as_ref())
        .collect();
    assert_eq!(shown.trim_end(), "see docs > Build and terminal ended.");
    // Only the live terminal is a link; the ended one is plain text.
    let targets: Vec<_> = mapped.mentions[0]
        .iter()
        .map(|link| link.target.clone())
        .collect();
    assert_eq!(
        targets,
        [crate::board::member_links::Target::Terminal(BUILD.into())]
    );
}

#[test]
fn keyboard_walk_the_terminal_picker_stops_at_both_ends_and_esc_keeps_the_query() {
    for width in [160u16, 100, 80] {
        let mut app = app();
        with_terminals(&mut app, &[BUILD, SECOND]);
        app.paste("@docs");
        let count = app.mentions.completion.matches.len();
        assert!(count >= 3, "the agent and both terminals: {count}");
        for _ in 0..count + 2 {
            key(&mut app, KeyCode::Down);
        }
        assert_eq!(
            app.mentions.completion.selected,
            count - 1,
            "{width}: Down stops"
        );
        for _ in 0..count + 2 {
            key(&mut app, KeyCode::Up);
        }
        assert_eq!(app.mentions.completion.selected, 0, "{width}: Up stops");
        // The picker names each terminal and what runs in it at this width.
        use ratatui::{Terminal, backend::TestBackend};
        app.input_viewport
            .set(Some((Rect::new(0, 12, width, 1), 0)));
        let mut terminal = Terminal::new(TestBackend::new(width, 18)).unwrap();
        terminal.draw(|frame| render(frame, &app)).unwrap();
        let screen: String = terminal
            .backend()
            .buffer()
            .content()
            .iter()
            .map(|cell| cell.symbol())
            .collect();
        for shown in [
            "docs > Build",
            "docs > Terminal 2",
            "◌ idle",
            "● running",
            "cargo",
        ] {
            assert!(screen.contains(shown), "{width}: {shown} in {screen}");
        }
        assert!(
            !screen.contains("tmt/docs >"),
            "{width}: a terminal is no tmt/ name"
        );
        key(&mut app, KeyCode::Esc);
        assert!(!app.mentions.completion.open());
        assert_eq!(app.input.as_ref().unwrap().text.as_str(), "@docs");
    }
}

/// HOME oracle scenes (#7189): the open picker with two member terminals, and a sent message
/// naming a live and an ended terminal.
pub(in crate::board) const TERMINAL_SCENES: &[&str] =
    &["talk-terminal-mention-menu", "talk-terminal-mention-sent"];

pub(in crate::board) fn terminal_scene(
    scene: &str,
    look: crate::look::Look,
    width: u16,
    height: u16,
) -> App {
    use crate::board::app::workspace::tests::{MEMBER, board};
    use crate::board::member_terminals::{Completed, List, Listed};
    let mut app = board();
    app.view.as_mut().unwrap().look = look;
    app.references = crate::board::inventory::Inventory::from_listed(&Ok(serde_json::json!({
        "identities": [{"id": MEMBER, "name": "worker", "canonicalName": "worker"}]
    })));
    let listed = |id: &str, name: Option<&str>, busy: bool| Listed {
        id: id.into(),
        socket: format!("/nonexistent/{id}.sock").into(),
        busy,
        created_ms: 0,
        shell: Some("zsh".into()),
        program: busy.then(|| "cargo".into()),
        name: name.map(Into::into),
    };
    app.terminals.finished(
        Completed::Listed(vec![(
            MEMBER.into(),
            List::Terminals(vec![
                listed(BUILD, Some("Build"), false),
                listed(SECOND, None, true),
            ]),
        )]),
        0,
    );
    // The old shell belonged to a member that has left the roster: listed once, then gone.
    let old = format!("term_{}", "ab".repeat(16));
    for terminals in [vec![listed(&old, None, false)], Vec::new()] {
        app.terminals.finished(
            Completed::Listed(vec![("former-member".into(), List::Terminals(terminals))]),
            0,
        );
    }
    app.sync_terminal_links();
    if scene == "talk-terminal-mention-menu" {
        app.ask(
            String::new(),
            Compose::Talk {
                to: "worker".into(),
            },
            "product".into(),
        );
        app.paste("read @wor");
    } else {
        app.view.as_mut().unwrap().replies = vec![serde_json::json!({
            "recipientId": MEMBER, "requestId": "terminal-mention",
            "response": format!(
                "Build output is in tmt/terminal/{BUILD}; tmt/terminal/{old} was the old shell."
            ),
        })];
        app.focus = 1;
    }
    let mut terminal =
        ratatui::Terminal::new(ratatui::backend::TestBackend::new(width, height)).unwrap();
    terminal
        .draw(|frame| {
            crate::board::view::prepare(&mut app, frame.area());
            crate::board::view::render(frame, &app);
        })
        .unwrap();
    app
}
