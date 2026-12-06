use super::*;
use ratatui::crossterm::event::{KeyCode, KeyEvent, KeyModifiers};
fn key(code: KeyCode) -> Event {
    Event::Key(KeyEvent::new(code, KeyModifiers::NONE))
}
fn board() -> App {
    let mut app = crate::board::app::workspace::tests::board();
    crate::board::app::workspace::tests::observe_waiting_member(&mut app);
    app.shell.tab = OpsTab::Agents;

    app
}
#[test]
fn preview_reads_override_but_cancel_uses_the_latest_acquisition_without_a_write() {
    let mut app = board();
    let expected = app.workspace_snapshot().unwrap().preferences.clone();
    assert_eq!(app.open_panels(), Effect::None);
    assert_eq!(app.panels_event(&key(KeyCode::Enter)), Some(Effect::None));
    assert!(
        !app.overview_panels()
            .shown(crate::config::OverviewPanel::Digest)
    );
    assert_eq!(app.workspace_snapshot().unwrap().preferences, expected);
    let mut fresh = OverviewPanels::default();
    fresh
        .set_shown(crate::config::OverviewPanel::Digest, false)
        .unwrap();
    app.view
        .as_mut()
        .unwrap()
        .home
        .as_mut()
        .unwrap()
        .workspace
        .preferences
        .overview_panels = Some(PanelSetting::configured(fresh.clone()));
    assert_eq!(app.panels_picker.as_ref().unwrap().expected, expected);
    assert_eq!(app.panels_event(&key(KeyCode::Esc)), Some(Effect::None));
    assert_eq!(app.overview_panels(), fresh);
    assert!(!app.panels_save_pending);
}
#[test]
fn pending_lane_is_exclusive_and_a_closed_picker_ignores_its_late_result() {
    let mut app = board();
    app.open_panels();
    // Select Save (the last action) using the public plain-key path, not a fabricated painted hit.
    app.panels_event(&key(KeyCode::End));
    assert!(matches!(
        app.panels_event(&key(KeyCode::Enter)),
        Some(Effect::Act(Request::WorkspacePreferences { .. }))
    ));
    assert!(app.panels_save_pending);
    assert_eq!(app.panels_event(&key(KeyCode::Enter)), Some(Effect::None));
    app.panels_event(&key(KeyCode::Esc));
    assert!(app.panels_picker.is_none());
    let old = app.notice.clone();
    assert_eq!(app.open_panels(), Effect::None);
    assert!(app.panels_picker.is_none());
    app.notice = old.clone();
    assert!(app.panels_finished(Ok("Panels saved.".into())));
    assert!(app.panels_picker.is_none());
    assert_eq!(app.notice, old);
    assert!(!app.panels_save_pending);
}
#[test]
fn failed_save_keeps_draft_and_opening_expected_and_success_closes() {
    let mut app = board();
    app.open_panels();
    app.panels_event(&key(KeyCode::Enter));
    let expected = app.panels_picker.as_ref().unwrap().expected.clone();
    let draft = app.overview_panels();
    app.panels_save_pending = true;
    app.panels_picker.as_mut().unwrap().start_save();
    assert!(app.panels_finished(Err(
        "Workspace preferences changed; reload before saving.".into()
    )));
    assert_eq!(app.overview_panels(), draft);
    assert_eq!(app.panels_picker.as_ref().unwrap().expected, expected);
    assert!(
        app.panels_picker
            .as_ref()
            .unwrap()
            .notice
            .as_deref()
            .unwrap()
            .contains("changed")
    );
    app.panels_save_pending = true;
    assert!(app.panels_finished(Ok("Panels saved.".into())));
    assert!(app.panels_picker.is_none());
    assert_eq!(app.notice.as_deref(), Some("Panels saved."));
}
#[test]
fn real_overlay_paints_and_owns_keys_while_closed_frames_are_unchanged() {
    use ratatui::{Terminal, backend::TestBackend};
    for tab in [OpsTab::Agents, OpsTab::Activity] {
        for width in [60, 100, 160] {
            let mut app = board();
            app.shell.tab = tab;
            app.view
                .as_mut()
                .unwrap()
                .home
                .as_mut()
                .unwrap()
                .workspace
                .preferences
                .motion_off = true;
            let mut terminal = Terminal::new(TestBackend::new(width, 36)).unwrap();
            terminal
                .draw(|frame| crate::board::view::render(frame, &app))
                .unwrap();
            let original = terminal.backend().buffer().clone();
            app.open_panels();
            assert!(app.modal_open() && app.reload_blocked());
            terminal
                .draw(|frame| crate::board::view::render(frame, &app))
                .unwrap();
            let text: String = terminal
                .backend()
                .buffer()
                .content
                .iter()
                .map(|cell| cell.symbol())
                .collect();
            assert!(text.contains("Panels"), "{tab:?}/{width}");
            assert!(text.contains("Reset to default"));
            let before = app.panels_picker.as_ref().unwrap().next();
            app.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE));
            assert_ne!(app.panels_picker.as_ref().unwrap().next(), before);
            app.key(KeyEvent::new(KeyCode::Esc, KeyModifiers::NONE));
            assert!(app.panels_picker.is_none() && !app.modal_open());
            terminal
                .draw(|frame| crate::board::view::render(frame, &app))
                .unwrap();
            assert_eq!(terminal.backend().buffer(), &original);
        }
    }
}
#[test]
fn theme_and_panels_cannot_open_together() {
    let mut app = board();
    app.open_panels();
    assert_eq!(
        app.perform(&crate::action::Action::parse("theme").unwrap()),
        Effect::None
    );
    assert!(app.theme_picker.is_none() && app.panels_picker.is_some());
    app.panels_event(&key(KeyCode::Esc));
    let path = std::env::temp_dir().join(format!(
        "ops-panels-theme-exclusive-{}.toml",
        std::process::id()
    ));
    std::fs::write(&path, "# fixture\n").unwrap();
    app.theme_picker = Some(
        crate::board::theme_picker::Picker::open(
            crate::config::Config::read(path.clone()).unwrap(),
            None,
        )
        .unwrap(),
    );
    assert_eq!(app.open_panels(), Effect::None);
    assert!(app.panels_picker.is_none() && app.theme_picker.is_some());
    std::fs::remove_file(path).unwrap();
}

#[test]
fn mouse_toggle_uses_fresh_painted_rows_and_matches_plain_key() {
    use ratatui::{
        Terminal,
        backend::TestBackend,
        crossterm::event::{MouseButton, MouseEvent, MouseEventKind},
    };
    let mut mouse = board();
    mouse.shell.tab = OpsTab::Activity;
    mouse.open_panels();
    let mut keys = board();
    keys.shell.tab = OpsTab::Activity;
    keys.open_panels();
    let mut terminal = Terminal::new(TestBackend::new(100, 36)).unwrap();
    {
        let (label, code) = ("Subscription quota", KeyCode::Enter);
        terminal
            .draw(|frame| crate::board::view::render(frame, &mouse))
            .unwrap();
        let (row, column) = terminal
            .backend()
            .buffer()
            .content
            .chunks(100)
            .enumerate()
            .find_map(|(row, cells)| {
                let text: String = cells.iter().map(|cell| cell.symbol()).collect();
                text.find(label).map(|column| (row as u16, column as u16))
            })
            .expect("visible typed control");
        mouse.mouse(
            MouseEvent {
                kind: MouseEventKind::Down(MouseButton::Left),
                column,
                row,
                modifiers: KeyModifiers::NONE,
            },
            std::time::Instant::now(),
        );
        keys.key(KeyEvent::new(code, KeyModifiers::NONE));
        assert_eq!(
            mouse.panels_picker.as_ref().unwrap().next(),
            keys.panels_picker.as_ref().unwrap().next()
        );
    }
}
#[test]
fn hidden_chart_refusal_is_the_usage_controls_actions() {
    for tab in [OpsTab::Agents, OpsTab::Activity] {
        let mut app = board();
        app.shell.tab = tab;
        let prefs = &mut app
            .view
            .as_mut()
            .unwrap()
            .home
            .as_mut()
            .unwrap()
            .workspace
            .preferences;
        if tab == OpsTab::Agents {
            let mut policy = OverviewPanels::default();
            policy
                .set_shown(crate::config::OverviewPanel::Usage, false)
                .unwrap();
            prefs.overview_panels = Some(PanelSetting::configured(policy));
        } else {
            let mut policy = DigestPanels::default();
            policy
                .set_shown(crate::config::DigestPanel::Chart, false)
                .unwrap();
            prefs.digest_panels = Some(PanelSetting::configured(policy));
        }
        let action = crate::action::Action::parse("usage-controls").unwrap();
        assert_eq!(app.perform(&action), Effect::None);
        assert_eq!(
            app.notice.as_deref(),
            Some("Usage chart is hidden by the panel policy.")
        );
        assert!(!app.usage_controls);
    }
}

#[test]
fn pending_save_keeps_mouse_cancel_reachable_and_other_controls_disabled() {
    use ratatui::{
        Terminal,
        backend::TestBackend,
        crossterm::event::{MouseButton, MouseEvent, MouseEventKind},
    };
    let mut app = board();
    app.open_panels();
    app.panels_event(&key(KeyCode::End));
    assert!(matches!(
        app.panels_event(&key(KeyCode::Enter)),
        Some(Effect::Act(_))
    ));
    let next = app.panels_picker.as_ref().unwrap().next();
    let mut terminal = Terminal::new(TestBackend::new(100, 36)).unwrap();
    terminal
        .draw(|frame| crate::board::view::render(frame, &app))
        .unwrap();
    let (row, column) = terminal
        .backend()
        .buffer()
        .content
        .chunks(100)
        .enumerate()
        .find_map(|(row, cells)| {
            let text: String = cells.iter().map(|cell| cell.symbol()).collect();
            text.find("Cancel")
                .map(|column| (row as u16, column as u16))
        })
        .unwrap();
    assert_eq!(app.panels_event(&key(KeyCode::Enter)), Some(Effect::None));
    assert_eq!(app.panels_picker.as_ref().unwrap().next(), next);
    app.mouse(
        MouseEvent {
            kind: MouseEventKind::Down(MouseButton::Left),
            column,
            row,
            modifiers: KeyModifiers::NONE,
        },
        std::time::Instant::now(),
    );
    assert!(app.panels_picker.is_none());
    assert!(app.panels_save_pending);
    let notice = app.notice.clone();
    assert!(app.panels_finished(Err("stale".into())));
    assert_eq!(app.notice, notice);
    assert!(app.panels_picker.is_none());
}

mod capture;

#[test]
fn the_panels_picker_follows_the_close_rule() {
    let open = || {
        let mut app = board();
        app.open_panels();
        app
    };
    crate::board::home::tests::dialog_dismiss::assert_close_rule(
        &mut open(),
        &mut open(),
        crate::board::app::Overlay::Panels,
    );
}
