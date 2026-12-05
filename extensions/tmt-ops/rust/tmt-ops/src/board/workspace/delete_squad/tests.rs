use super::*;
use crate::board::app::workspace::tests::{MEMBER, ROOM, board};
use ratatui::crossterm::event::{KeyCode, KeyEvent, KeyModifiers};
use serde_json::json;

fn key(app: &mut App, code: KeyCode) -> Effect {
    app.key(KeyEvent::new(code, KeyModifiers::NONE))
}
fn paint(app: &App, width: u16, height: u16) -> String {
    let mut terminal =
        ratatui::Terminal::new(ratatui::backend::TestBackend::new(width, height)).unwrap();
    terminal
        .draw(|frame| crate::board::view::render(frame, app))
        .unwrap();
    let buffer = terminal.backend().buffer().clone();
    buffer
        .content
        .chunks(usize::from(width))
        .map(|row| row.iter().map(|cell| cell.symbol()).collect::<String>())
        .collect::<Vec<_>>()
        .join("\n")
}
fn frozen(members: &[(&str, &str)]) -> Frozen {
    Frozen {
        room: RoomTarget {
            id: ROOM.into(),
            name: "product".into(),
            revision: 2,
        },
        members: members
            .iter()
            .map(|(id, name)| ((*id).into(), (*name).into()))
            .collect(),
        lead: false,
        publication: None,
    }
}

#[test]
fn x_on_a_squad_reviews_who_moves_and_delete_sends_the_frozen_squad() {
    let mut app = board();
    let _commands = crate::runner::forbid_commands();
    app.workspace.selected = Some(OpsTarget::Squad(ROOM.into()));
    assert_eq!(key(&mut app, KeyCode::Char('x')), Effect::None);
    let screen = paint(&app, 100, 36);
    assert!(screen.contains("Delete squad product"), "{screen}");
    assert!(screen.contains("1 agent moves to Common pool and keeps running: worker."));
    assert!(screen.contains("Room history is kept."));
    assert!(!screen.contains("lead setting"), "no lead, no lead line");
    assert!(screen.contains("⏎ cancel · ←→ choose"));
    assert_eq!(
        key(&mut app, KeyCode::Enter),
        Effect::None,
        "opens on Cancel"
    );
    assert!(app.workspace_form.is_none());

    key(&mut app, KeyCode::Char('x'));
    paint(&app, 100, 36);
    key(&mut app, KeyCode::Left);
    let Effect::Act(Request::WorkspaceOperation(Change::Membership(operation))) =
        key(&mut app, KeyCode::Enter)
    else {
        panic!("Delete dispatches the reviewed deletion");
    };
    assert_eq!(
        operation,
        Operation::DeleteSquad {
            room: RoomTarget {
                id: ROOM.into(),
                name: "product".into(),
                revision: 2
            },
            members: vec![MEMBER.into()],
            publication: None,
        }
    );
    assert_eq!(
        key(&mut app, KeyCode::Enter),
        Effect::None,
        "pending cannot resubmit"
    );
    app.finished_workspace(Ok(Outcome::from(json!({
        "squad": "product", "moved": [{"id": MEMBER, "name": "worker"}], "failed": null, "closed": true
    }))));
    assert!(app.workspace_form.is_none());
    assert_eq!(
        app.notice.as_deref(),
        Some("✓ Deleted squad product. worker is in Common pool.")
    );
}

pub(in crate::board) fn lead_preview() -> Preview {
    Preview::from_document(&json!({
        "status":"preview",
        "preview":{
            "schemaVersion":1, "configurationRevision":7, "previewAtMs":1,
            "mutation":{"kind":"leads.set","identityIds":[]},
            "previewDigest":"reviewed", "requiresConsent":true
        },
        "before":[{"identityId":MEMBER,"name":"worker","retired":false}],
        "after":[]
    }))
    .unwrap()
}

#[test]
fn lead_publication_stays_in_the_same_review_and_requires_its_own_choice() {
    for width in [160, 100, 80, 60] {
        let mut app = board();
        let _commands = crate::runner::forbid_commands();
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
        for (choice, cancel) in [
            (None, KeyCode::Enter),
            (None, KeyCode::Esc),
            (Some(false), KeyCode::Enter),
            (Some(true), KeyCode::Enter),
        ] {
            let Effect::Act(Request::DeleteSquadLeadPreview(room)) =
                key(&mut app, KeyCode::Char('x'))
            else {
                panic!("a lead requires a read-only preview");
            };
            let preview = lead_preview();
            app.finished_delete_squad_lead_preview(LeadPreview {
                room: room.clone(),
                result: Ok(preview.clone()),
            });
            let screen = paint(&app, width, 40);
            assert!(screen.contains("Delete and publish"), "{width}: {screen}");
            assert!(screen.contains("⏎ cancel"), "{width}: {screen}");
            assert!(
                screen.contains("Room history is kept."),
                "{width}: {screen}"
            );
            assert!(!screen.contains("Core revision"), "{width}: {screen}");
            assert!(!screen.contains(MEMBER), "{width}: {screen}");
            if width >= 80 {
                assert!(
                    screen.contains("worker leaves Core's leads"),
                    "{width}: {screen}"
                );
            }
            key(&mut app, KeyCode::Tab);
            let screen = paint(&app, width, 40);
            assert!(
                screen.contains("⏎ cancel"),
                "Tab keeps the button row at {width}"
            );
            if let Some(publish) = choice {
                key(&mut app, KeyCode::Left);
                if publish {
                    key(&mut app, KeyCode::Left);
                }
                paint(&app, width, 40);
                assert_eq!(
                    key(&mut app, KeyCode::Enter),
                    Effect::Act(Request::WorkspaceOperation(Change::Membership(
                        Operation::DeleteSquad {
                            room,
                            members: vec![MEMBER.into()],
                            publication: publish.then_some(preview),
                        }
                    )))
                );
                app.finished_delete_squad(Ok(json!({
                    "closed":true,
                    "coreLeads": if publish { json!({"status":"applied"}) } else { serde_json::Value::Null },
                }).into()));
                assert!(app.workspace_form.is_none(), "no second dialog at {width}");
                let notice = app.notice.as_deref().unwrap();
                assert_eq!(
                    notice,
                    if publish {
                        "✓ Deleted squad product · leads published"
                    } else {
                        "✓ Deleted squad product · leads unchanged"
                    }
                );
                assert!(paint(&app, width.max(80), 40).contains(notice));
                app.workspace.selected = Some(OpsTarget::Squad(ROOM.into()));
            } else {
                assert_eq!(key(&mut app, cancel), Effect::None);
                assert!(
                    app.workspace_form.is_none(),
                    "{cancel:?} on Cancel closes at {width}"
                );
            }
        }
    }
}

#[test]
fn an_empty_squad_says_so_and_common_pool_offers_no_delete() {
    assert_eq!(
        frozen(&[]).review(),
        ["product has no agents. Its room history is kept."]
    );
    let mut app = board();
    app.workspace.selected = Some(OpsTarget::Pool);
    key(&mut app, KeyCode::Char('x'));
    assert!(app.workspace_form.is_none());
}

#[test]
fn notices_say_who_moved_and_that_a_partial_squad_still_exists() {
    let squad = frozen(&[("a", "lead"), ("b", "worker")]);
    let failed = |document| {
        squad.notice(&Ok(Outcome {
            document,
            complete: false,
        }))
    };
    assert_eq!(
        squad.notice(&Ok(Outcome::from(
            json!({"moved":[{"id":"a"},{"id":"b"}],"failed":null,"closed":true})
        ))),
        (
            "✓ Deleted squad product. lead and worker are in Common pool.".into(),
            false
        )
    );
    assert_eq!(
        failed(
            json!({"moved":[{"id":"a"}],"failed":{"id":"b","stage":"membership","status":"Not applied","error":{"message":"room busy"}}})
        ),
        (
            "Moved lead to Common pool; worker failed. product still exists.".into(),
            true
        )
    );
    assert_eq!(
        squad.notice(&Err(SquadError::new("ROOM_REVISION_CONFLICT", "The squad's agents changed; close and refresh before deleting."))),
        ("Could not delete product: The squad's agents changed; close and refresh before deleting. Nothing moved.".into(), true)
    );
}
