use super::*;
use crate::board::orchestration::tests::captures::owner_case;
use ratatui::crossterm::event::{KeyCode, KeyEvent, KeyModifiers};

fn key(app: &mut App, code: KeyCode) -> Effect {
    app.key(KeyEvent::new(code, KeyModifiers::NONE))
}
fn screen(app: &App, width: u16) -> String {
    let mut terminal =
        ratatui::Terminal::new(ratatui::backend::TestBackend::new(width, 36)).unwrap();
    terminal
        .draw(|frame| crate::board::view::render(frame, app))
        .unwrap();
    terminal
        .backend()
        .buffer()
        .content
        .chunks(usize::from(width))
        .map(|row| row.iter().map(|cell| cell.symbol()).collect::<String>())
        .collect::<Vec<_>>()
        .join("\n")
}

#[test]
fn apply_previews_the_card_then_records_it_applied_with_who_suggested() {
    let mut app = owner_case("owner-card", crate::look::Look::default());
    let painted = screen(&app, 240);
    assert!(
        painted.contains("Suggested change · Codex saver"),
        "{painted}"
    );
    assert!(painted.contains("talk limit 20/h → 12/h"), "{painted}");
    let Effect::Orchestration(Task {
        step: Step::Preview { mutation, .. },
    }) = key(&mut app, KeyCode::Char('a'))
    else {
        panic!("a on a card asks Core for the usual preview");
    };
    let owner = document(&app).unwrap().unwrap().owner.clone().unwrap();
    let effect = app.finished_orchestration(Completed {
        task: Task {
            step: Step::Apply(Box::new(serde_json::json!({ "mutation": mutation }))),
        },
        result: Ok(serde_json::json!({"configurationRevision": 9})),
    });
    assert_eq!(
        effect,
        Effect::Orchestration(Task {
            step: Step::Settle {
                id: "card".into(),
                applied_revision: Some(9),
            },
        })
    );
    assert_eq!(
        app.notice.as_deref(),
        Some(
            format!(
                "✓ Applied Codex saver: receiving batch 10m, talk limit 12/h (suggested by {}).",
                owner.name
            )
            .as_str()
        )
    );
}

#[test]
fn a_stale_plan_keeps_the_card_and_asks_the_owner_again() {
    let app = owner_case("owner-conflict", crate::look::Look::default());
    let owner = document(&app).unwrap().unwrap().owner.clone().unwrap();
    assert_eq!(
        app.notice.as_deref(),
        Some(
            format!(
                "Plan changed since this suggestion; ask {} again.",
                owner.name
            )
            .as_str()
        )
    );
    assert_eq!(open_cards(&app).len(), 1);
    assert!(app.orchestration.owner_pending.is_none());
}

#[test]
fn delete_dismisses_and_o_lists_agents_to_choose() {
    let mut app = owner_case("owner-card", crate::look::Look::default());
    assert_eq!(
        key(&mut app, KeyCode::Delete),
        Effect::Orchestration(Task {
            step: Step::Settle {
                id: "card".into(),
                applied_revision: None,
            },
        })
    );
    let mut app = owner_case("owner-none", crate::look::Look::default());
    assert!(screen(&app, 160).contains("No agent is tuning Digest yet."));
    key(&mut app, KeyCode::Char('o'));
    let menu = app.menu.as_ref().expect("o opens the agent list");
    assert_eq!(menu.title, "Digest owner · choose agent");
    assert!(menu.entries.iter().all(|entry| matches!(
        &entry.choice,
        Choice::OrchestrationTask(task)
            if matches!(task.step, Step::Owner { expected_revision: 3, owner: Some(_) })
    )));
}
