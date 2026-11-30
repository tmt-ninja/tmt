use super::*;
use crate::board::settings::host_action::Selection;
use crate::config::OpsKeyScope;
use ratatui::crossterm::event::MouseEventKind;

fn open(f: &mut Fixture, board_pane: Option<&str>) {
    f.app.open_host_action(Config::read(f.path.clone()).unwrap(), Selection {
        row: Some(json!({"id":"11111111-1111-4111-8111-111111111111", "name":"alpha", "presence":"active", "fields":{"pr_link":"https://example.com/pull/42"}, "pane":{"id":"%3","location":{"host":"tmux"}}})),
        recipient: Some(json!({"id":"11111111-1111-4111-8111-111111111111", "name":"alpha", "presence":"active", "fields":{"pr_link":"https://example.com/pull/42"}, "pane":{"id":"%3","location":{"host":"tmux"}}})),
        factory_bindings: crate::config::workspace_defaults(OpsKeyScope::Member),
        squad: Some("product".into()), scope: OpsKeyScope::Member, driver: crate::config::KeyDriver::Tmux, ops: json!({}),
    }, board_pane.map(str::to_owned)).unwrap();
}

#[test]
fn bindings_inventory_shows_the_measure_default_the_terminal_t_and_preserves_authored_t() {
    // On a member row `t` opens an extra terminal (#5991); an authored binding replaces it.
    for (bindings, expected_t) in [
        ("", Some(json!("terminal-new"))),
        ("[bind]\nt='pane-measure'\n", Some(json!("pane-measure"))),
    ] {
        let mut f = fixture("measure-bindings", bindings);
        open(&mut f, Some("%9"));
        let entries = &f.app.settings.as_ref().unwrap().settings.entries;
        let measure = entries.iter().find(|entry| entry.key == "bind.M").unwrap();
        assert_eq!(measure.value, json!("pane-measure"));
        assert_eq!(measure.source, "workspace default");
        assert_eq!(
            entries
                .iter()
                .find(|entry| entry.key == "bind.t")
                .map(|entry| entry.value.clone()),
            expected_t
        );
    }
}

#[test]
fn preset_preview_cancel_save_and_reopen_use_one_config_owner() {
    let mut f = fixture("host-preset", "[bind]\nz='jump'\no='open {pr_link}'\n");
    open(&mut f, Some("%9"));
    let overlay = f.app.settings.as_mut().unwrap();
    assert_eq!(overlay.picks[0].value, "(current)");
    overlay.surface.borrow_mut().select("pick:host-left");
    assert!(matches!(
        overlay.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE)),
        Input::Preview
    ));
    assert_eq!(std::fs::read_to_string(&f.path).unwrap(), f.original);
    assert!(overlay.draft.is_some());
    let preview = overlay.editing.clone();
    assert!(matches!(
        overlay.key(KeyEvent::new(KeyCode::Char('x'), KeyModifiers::NONE)),
        Input::None
    ));
    assert_eq!(overlay.editing, preview, "preset preview is read-only");
    assert!(
        overlay
            .notice
            .as_ref()
            .unwrap()
            .message
            .contains("--into left")
    );
    assert!(matches!(
        overlay.key(KeyEvent::new(KeyCode::Esc, KeyModifiers::NONE)),
        Input::Preview
    ));
    assert!(!overlay.editing());
    assert!(overlay.notice.is_none());
    assert_eq!(std::fs::read_to_string(&f.path).unwrap(), f.original);
    overlay.surface.borrow_mut().select("pick:host-right");
    overlay.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE));
    assert!(matches!(
        overlay.key(KeyEvent::new(KeyCode::Char('s'), KeyModifiers::NONE)),
        Input::Save
    ));
    assert!(overlay.save());
    assert_eq!(overlay.picks[2].value, "(current)");
    assert!(overlay.picks[0].value.is_empty());
    assert_eq!(
        Config::read(f.path.clone())
            .unwrap()
            .configured_bindings()
            .unwrap()["z"]
            .text,
        "swap right"
    );
    assert_eq!(
        Config::read(f.path.clone())
            .unwrap()
            .configured_bindings()
            .unwrap()["o"]
            .text,
        "open {pr_link}"
    );
    open(&mut f, Some("%9"));
    assert_eq!(
        f.app.settings.as_ref().unwrap().settings.entries[0].value,
        "swap right"
    );
}

#[test]
fn custom_command_keeps_s_as_text_and_enter_as_save() {
    let mut f = fixture("host-custom-letter", "[bind]\nz='run echo value'\n");
    open(&mut f, Some("%9"));
    let overlay = f.app.settings.as_mut().unwrap();
    overlay.surface.borrow_mut().select("pick:host-custom");
    overlay.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE));
    assert!(matches!(
        overlay.key(KeyEvent::new(KeyCode::Char('s'), KeyModifiers::NONE)),
        Input::Preview
    ));
    assert_eq!(overlay.editing.as_ref().unwrap().1, "run echo values");
    assert!(matches!(
        overlay.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE)),
        Input::Save
    ));
    assert_eq!(std::fs::read_to_string(&f.path).unwrap(), f.original);
}

#[test]
fn focus_preview_uses_the_existing_host_guard_and_names_local_conversation() {
    let mut f = fixture("host-focus-preview", "[bind]\nz='jump'\n");
    open(&mut f, Some("%9"));
    let host = f
        .app
        .settings
        .as_mut()
        .unwrap()
        .host_action
        .as_mut()
        .unwrap();
    assert_eq!(
        host.preview("jump").unwrap(),
        "tmt focus 11111111-1111-4111-8111-111111111111 --json"
    );
    host.selection.recipient.as_mut().unwrap()["presence"] = json!("offline");
    assert!(host.preview("jump").unwrap_err().contains("offline"));
    host.selection.driver = crate::config::KeyDriver::Hosted;
    assert_eq!(
        host.preview("jump").unwrap(),
        "UI: open conversation (no shell command)"
    );
}

#[test]
fn custom_preview_keeps_unknown_context_unknown_and_conflict_keeps_the_draft() {
    let mut f = fixture("host-custom", "[bind]\nz='run echo {board_pane} {name}'\n");
    open(&mut f, None);
    let overlay = f.app.settings.as_mut().unwrap();
    overlay.surface.borrow_mut().select("pick:host-custom");
    overlay.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE));
    assert!(
        overlay
            .notice
            .as_ref()
            .unwrap()
            .message
            .contains("board_pane is empty")
    );
    assert!(overlay.draft.is_some());
    std::fs::write(&f.path, format!("{}# another editor\n", f.original)).unwrap();
    assert!(!overlay.save());
    assert!(overlay.editing());
    assert!(overlay.draft.is_some());
    assert!(overlay.notice.as_ref().unwrap().message.contains("changed"));
    assert!(
        std::fs::read_to_string(&f.path)
            .unwrap()
            .ends_with("# another editor\n")
    );
}

#[test]
fn host_action_presets_and_preview_render_in_terminal_rows_at_each_width() {
    let mut f = fixture("host-render", "[bind]\nz='run echo {board_pane} {name}'\n");
    for (width, height) in [(103, 51), (148, 51), (160, 36), (100, 24), (80, 24)] {
        for look in picker_surface::evidence::looks() {
            open(&mut f, Some("%9"));
            let overlay = f.app.settings.as_mut().unwrap();
            let mut screen = Terminal::new(TestBackend::new(width, height)).unwrap();
            screen
                .draw(|frame| render(frame, overlay, look, frame.area()))
                .unwrap();
            let text = screen
                .backend()
                .buffer()
                .content
                .iter()
                .map(|cell| cell.symbol())
                .collect::<String>();
            assert!(text.contains("Bindings"), "{text}");
            assert!(text.contains("Focus agent"), "{text}");
            assert!(text.contains("Custom command"), "{text}");
            overlay.surface.borrow_mut().select("pick:host-custom");
            overlay.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE));
            screen
                .draw(|frame| render(frame, overlay, look, frame.area()))
                .unwrap();
            let text = screen
                .backend()
                .buffer()
                .content
                .iter()
                .map(|cell| cell.symbol())
                .collect::<String>();
            assert!(text.contains("Custom command · alpha"), "{text}");
            assert!(text.contains("argv"), "{text}");
            assert!(text.contains("%9"), "{text}");
            assert!(!f.root.join("unexpected").exists());
        }
    }
}

#[test]
fn custom_command_is_not_started_by_preview_save_or_cancel() {
    let mut f = fixture("host-no-program", "[bind]\nz='run touch {marker}'\n");
    open(&mut f, Some("%9"));
    let overlay = f.app.settings.as_mut().unwrap();
    overlay.surface.borrow_mut().select("pick:host-custom");
    overlay.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE));
    assert!(overlay.notice.as_ref().unwrap().message.contains("argv"));
    assert!(!f.root.join("unexpected").exists());
    assert!(overlay.save());
    assert!(!f.root.join("unexpected").exists());
    assert!(matches!(
        overlay.key(KeyEvent::new(KeyCode::Esc, KeyModifiers::NONE)),
        Input::Close
    ));
    assert!(!f.root.join("unexpected").exists());
}

#[test]
fn host_action_survives_same_tab_acquisition_before_and_after_save() {
    let mut f = fixture("host-refresh", "[bind]\nz='jump'\n");
    open(&mut f, Some("%9"));
    let refresh = |f: &mut Fixture| {
        f.app.apply(crate::board::app::tests::snapshot(
            "product",
            json!([{"rows":[{"name":"newer", "fields":{}}]}]),
        ));
        let overlay = f.app.settings.as_ref().expect("same tab keeps editor open");
        assert_eq!(overlay.settings.context.as_deref(), Some("product"));
        assert_eq!(
            overlay
                .host_action
                .as_ref()
                .unwrap()
                .selection
                .row
                .as_ref()
                .unwrap()["name"],
            "alpha",
            "refresh keeps the opening binding context"
        );
        assert_eq!(
            overlay
                .host_action
                .as_ref()
                .unwrap()
                .selection
                .recipient
                .as_ref()
                .unwrap()["name"],
            "alpha",
            "refresh keeps the opening recipient preview sample"
        );
    };
    refresh(&mut f);
    let overlay = f.app.settings.as_mut().unwrap();
    overlay.surface.borrow_mut().select("pick:host-left");
    overlay.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE));
    assert!(overlay.save());
    refresh(&mut f);
    assert_eq!(
        f.app.settings.as_ref().unwrap().settings.entries[0].value,
        "swap left"
    );
}

#[test]
fn squad_editor_previews_the_lead_and_saves_its_host_binding_without_a_member_section() {
    let text = "[bind]\nz='jump'\n[bind.tmux]\nz='swap left'\n[[squad.product.section]]\ntitle='All'\n[squad.product.section.bind]\nz='swap down'\n";
    let mut f = fixture("squad-host-owner", text);
    let context = json!({"kind":"squad","name":"product","roomId":"room"});
    let recipient = json!({"id":"11111111-1111-4111-8111-111111111111","name":"alpha","presence":"active","pane":{"id":"%3","location":{"host":"tmux"}}});
    f.app
        .open_host_action(
            Config::read(f.path.clone()).unwrap(),
            Selection {
                row: Some(context),
                recipient: Some(recipient),
                factory_bindings: crate::config::workspace_defaults(OpsKeyScope::Member),
                squad: None,
                scope: OpsKeyScope::Squad,
                driver: crate::config::KeyDriver::Tmux,
                ops: json!({}),
            },
            Some("%9".into()),
        )
        .unwrap();
    let overlay = f.app.settings.as_mut().unwrap();
    assert_eq!(overlay.settings.entries[0].source, "bind.tmux.z");
    assert_eq!(overlay.settings.entries[0].value, "swap left");
    assert_eq!(
        overlay
            .host_action
            .as_ref()
            .unwrap()
            .preview("swap left")
            .unwrap(),
        "tmt focus 11111111-1111-4111-8111-111111111111 --into left --json"
    );
    overlay.surface.borrow_mut().select("pick:host-right");
    overlay.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE));
    assert!(overlay.save());
    let saved = std::fs::read_to_string(&f.path)
        .unwrap()
        .parse::<toml_edit::DocumentMut>()
        .unwrap();
    assert_eq!(saved["bind"]["tmux"]["z"].as_str(), Some("swap right"));
    assert_eq!(saved["bind"]["z"].as_str(), Some("jump"));
    assert_eq!(
        saved["squad"]["product"]["section"][0]["bind"]["z"].as_str(),
        Some("swap down")
    );
}

#[test]
fn a_retired_lead_binding_uses_the_effective_default_without_rewriting_the_file() {
    let mut f = fixture("host-lead-binding", "[bind]\nz='jump lead'\n");
    open(&mut f, Some("%9"));
    let overlay = f.app.settings.as_mut().unwrap();
    assert_eq!(overlay.settings.entries[0].value, "jump");
    assert_eq!(overlay.picks[0].value, "(current)");
    let host = overlay.host_action.as_ref().unwrap();
    assert_eq!(host.meaning("jump lead"), "go to the squad lead's pane");
    assert!(
        host.preview("jump lead")
            .unwrap_err()
            .contains("targets the squad lead")
    );
    assert_eq!(
        crate::action::Action::parse("jump lead")
            .unwrap()
            .workspace_description(),
        "go to the squad lead's pane"
    );
    assert!(
        Config::read(f.path.clone())
            .unwrap()
            .preview_binding(
                &crate::config::BindingLocation::Global,
                "z",
                Some("jump lead")
            )
            .is_err(),
        "the editor must preserve the existing retired-action admission guard"
    );
    assert!(matches!(
        overlay.key(KeyEvent::new(KeyCode::Esc, KeyModifiers::NONE)),
        Input::Close
    ));
    assert_eq!(std::fs::read_to_string(&f.path).unwrap(), f.original);
}

#[test]
fn a_retired_host_binding_keeps_its_effective_value_and_repairs_that_exact_owner() {
    for (index, retired, effective) in
        [(0, "overview-filter", None), (1, "jump lead", Some("jump"))]
    {
        let mut f = fixture(
            &format!("host-retired-{index}"),
            &format!("[bind]\no='open {{pr_link}}'\n[bind.tmux]\nz='{retired}'\n"),
        );
        open(&mut f, Some("%9"));
        let overlay = f.app.settings.as_mut().unwrap();
        assert_eq!(overlay.settings.entries[0].value, json!(effective));
        assert_eq!(overlay.settings.entries[0].source, "bind.tmux.z");
        assert_eq!(
            overlay.picks[0].value,
            if effective.is_some() { "(current)" } else { "" }
        );
        if effective.is_none() {
            assert!(overlay.picks.iter().all(|pick| pick.value.is_empty()));
        }
        assert_eq!(std::fs::read_to_string(&f.path).unwrap(), f.original);
        overlay.surface.borrow_mut().select("pick:host-left");
        overlay.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE));
        assert!(overlay.save());
        let saved = std::fs::read_to_string(&f.path)
            .unwrap()
            .parse::<toml_edit::DocumentMut>()
            .unwrap();
        assert_eq!(saved["bind"]["tmux"]["z"].as_str(), Some("swap left"));
        assert!(saved["bind"].get("z").is_none());
        assert_eq!(saved["bind"]["o"].as_str(), Some("open {pr_link}"));
        assert_eq!(overlay.settings.entries[0].value, "swap left");
        assert_eq!(overlay.picks[1].value, "(current)");
        assert_eq!(
            Config::read(f.path.clone())
                .unwrap()
                .workspace_keys(OpsKeyScope::Reader, Some("tmux"), None)
                .unwrap()
                .bindings["z"]
                .text,
            "swap left"
        );
    }
}

#[test]
fn the_shared_binding_editor_lists_authored_default_and_unassigned_events() {
    let mut f = fixture("all-bindings", "[bind]\nz='jump'\no='open {pr_link}'\n");
    open(&mut f, Some("%9"));
    let entries = &f.app.settings.as_ref().unwrap().settings.entries;
    for key in ["bind.z", "bind.o", "bind.f12", "bind./", "bind.."] {
        assert!(
            entries
                .iter()
                .any(|entry| entry.key == key && entry.editable),
            "missing {key}"
        );
    }
    assert!(
        !entries
            .iter()
            .any(|entry| entry.key == "bind.esc" || entry.key == "bind.ctrl-c")
    );
    assert_eq!(std::fs::read_to_string(&f.path).unwrap(), f.original);
}

#[test]
fn punctuation_edits_reset_only_the_override_and_unavailable_preview_can_save() {
    let mut f = fixture(
        "binding-punctuation",
        "# keep\n[bind]\n\".\"='copy {name}' # note\no='open {pr_link}'\n",
    );
    open(&mut f, None);
    let overlay = f.app.settings.as_mut().unwrap();
    overlay.surface.borrow_mut().select("bind..");
    overlay.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE));
    overlay.editing.as_mut().unwrap().1 = "copy {row:/absent}".into();
    overlay.preview();
    assert!(overlay.draft.is_some());
    assert_eq!(overlay.notice.as_ref().unwrap().mark, Mark::Warning);
    assert!(
        overlay
            .notice
            .as_ref()
            .unwrap()
            .message
            .contains("row:/absent")
    );
    assert!(overlay.save());
    let text = std::fs::read_to_string(&f.path).unwrap();
    assert!(text.contains("# keep") && text.contains("# note"));
    assert_eq!(
        Config::read(f.path.clone())
            .unwrap()
            .configured_bindings()
            .unwrap()["."]
            .text,
        "copy {row:/absent}"
    );
    assert!(overlay.reset());
    let keys = Config::read(f.path.clone())
        .unwrap()
        .configured_bindings()
        .unwrap();
    assert!(!keys.contains_key("."));
    assert_eq!(keys["o"].text, "open {pr_link}");
    overlay.surface.borrow_mut().select("bind./");
    overlay.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE));
    overlay.editing.as_mut().unwrap().1 = "copy {name}".into();
    overlay.preview();
    overlay.key(KeyEvent::new(KeyCode::Esc, KeyModifiers::NONE));
    assert!(
        !Config::read(f.path.clone())
            .unwrap()
            .configured_bindings()
            .unwrap()
            .contains_key("/")
    );
}

#[test]
fn typed_destination_keeps_host_masking_visible_and_conflict_keeps_the_draft() {
    let mut f = fixture(
        "binding-mask",
        "[bind]\n\"/\"='copy {name}'\n[bind.tmux]\n\"/\"='copy {id}'\n",
    );
    open(&mut f, Some("%9"));
    let overlay = f.app.settings.as_mut().unwrap();
    overlay.surface.borrow_mut().select("bind./");
    overlay.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE));
    assert_eq!(
        overlay.host_action.as_ref().unwrap().destination,
        Some(crate::config::BindingLocation::Host("tmux".into()))
    );
    overlay.key(KeyEvent::new(KeyCode::Tab, KeyModifiers::NONE));
    assert_eq!(
        overlay.host_action.as_ref().unwrap().destination,
        Some(crate::config::BindingLocation::Host("tmux".into())),
        "Tab does nothing in the dialog"
    );
    // ↓ reaches Scope; ← and → step through the write scopes both ways.
    overlay.key(KeyEvent::new(KeyCode::Down, KeyModifiers::NONE));
    overlay.key(KeyEvent::new(KeyCode::Right, KeyModifiers::NONE));
    let next = overlay.host_action.as_ref().unwrap().destination.clone();
    overlay.key(KeyEvent::new(KeyCode::Left, KeyModifiers::NONE));
    assert_eq!(
        overlay.host_action.as_ref().unwrap().destination,
        Some(crate::config::BindingLocation::Host("tmux".into()))
    );
    overlay.key(KeyEvent::new(KeyCode::Right, KeyModifiers::NONE));
    assert_eq!(overlay.host_action.as_ref().unwrap().destination, next);
    assert_eq!(next, Some(crate::config::BindingLocation::Global));
    assert!(
        overlay
            .notice
            .as_ref()
            .unwrap()
            .message
            .contains("still masked by bind.tmux.\"/\"")
    );
    overlay.editing.as_mut().unwrap().1 = "copy {row:/pane/id}".into();
    overlay.preview();
    assert!(overlay.save());
    let config = Config::read(f.path.clone()).unwrap();
    assert_eq!(
        config.configured_bindings().unwrap()["/"].text,
        "copy {row:/pane/id}"
    );
    assert_eq!(
        config.host_bindings().unwrap()["tmux"]["/"].text,
        "copy {id}"
    );
    overlay.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE));
    let draft = overlay.editing.clone();
    std::fs::write(&f.path, "# external\n[bind]\n").unwrap();
    assert!(!overlay.save());
    assert_eq!(overlay.editing, draft);
    assert_eq!(
        std::fs::read_to_string(&f.path).unwrap(),
        "# external\n[bind]\n"
    );
}

#[test]
fn preview_inventory_pages_and_wheels_without_changing_command_text() {
    let mut f = fixture(
        "binding-scroll",
        "[bind]\nz='run echo {board_pane} {name}'\n",
    );
    open(&mut f, Some("%9"));
    let overlay = f.app.settings.as_mut().unwrap();
    overlay.surface.borrow_mut().select("pick:host-custom");
    overlay.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE));
    let mut screen = Terminal::new(TestBackend::new(60, 12)).unwrap();
    screen
        .draw(|frame| render(frame, overlay, crate::look::Look::default(), frame.area()))
        .unwrap();
    let draft = overlay.editing.clone();
    assert!(overlay.prompt.borrow().picker.list.scroll.limit() > 0);
    assert!(matches!(
        overlay.key(KeyEvent::new(KeyCode::PageDown, KeyModifiers::NONE)),
        Input::Preview
    ));
    let offset = overlay.prompt.borrow().picker.list.scroll.offset();
    assert!(offset > 0);
    assert_eq!(overlay.editing, draft);
    let area = overlay.prompt.borrow().picker.list.scroll.viewport();
    overlay.mouse(MouseEvent {
        kind: MouseEventKind::ScrollUp,
        column: area.x,
        row: area.y,
        modifiers: KeyModifiers::NONE,
    });
    assert!(overlay.prompt.borrow().picker.list.scroll.offset() < offset);
    overlay.key(KeyEvent::new(KeyCode::Char('j'), KeyModifiers::NONE));
    assert_eq!(
        overlay.editing.as_ref().unwrap().1.as_str(),
        format!("{}j", draft.as_ref().unwrap().1)
    );
    overlay.key(KeyEvent::new(KeyCode::End, KeyModifiers::NONE));
    overlay.key(KeyEvent::new(KeyCode::Esc, KeyModifiers::NONE));
    overlay.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE));
    assert_eq!(
        overlay.prompt.borrow().picker.list.scroll.offset(),
        0,
        "a newly opened command starts with its preview visible"
    );
    assert_eq!(std::fs::read_to_string(&f.path).unwrap(), f.original);
}

/// Actual board/editor captures share the production owner; no command is executed or saved.
pub(in crate::board) fn capture_case(
    state: &str,
    look: crate::look::Look,
    width: u16,
    height: u16,
) -> crate::board::app::App {
    use crate::board::{
        app::workspace::tests::{MEMBER, ROOM},
        workspace::OpsTarget,
    };
    // This capture needs the fixture config, but not fixture()'s settings app:
    // that app would be constructed and opened only to be discarded.
    let (root, path, _) = fixture_file(
        &format!("binding-capture-{}", crate::id::new_v4().unwrap()),
        "[bind]\nz='jump'\n\".\"='copy {row:/fields/task}'\n[bind.tmux]\n\".\"='copy {name}'\n",
    );
    let mut app = crate::board::app::workspace::tests::board();
    app.workspace.selected = Some(OpsTarget::Member {
        room_id: Some(ROOM.into()),
        identity_id: MEMBER.into(),
    });
    let target = app.workspace.selected.clone().unwrap();
    let view = app.view.as_mut().unwrap();
    view.look = look;
    let workspace = &mut view.home.as_mut().unwrap().workspace;
    for saved in workspace.squad_looks.values_mut() {
        *saved = look;
    }
    let row = workspace.rows.get_mut(&target).unwrap();
    row["fields"]["task"] = json!("Review literal $(id); two words");
    row["pane"] =
        json!({"id":"%3", "location":{"host":"tmux", "session":"work", "window":"board"}});
    app.references.agents.insert(MEMBER.into(), crate::board::inventory::Agent {parameters: json!({"runningDriver":"codex", "driverSupport":"full", "resume":{"observedModel":{"model":"gpt-6.1-sol", "observedAtMs":1791600000000u64}}}), ..Default::default()});
    let selection = app.host_action_selection();
    app.open_host_action(
        Config::read(path.clone()).unwrap(),
        selection,
        Some("%9".into()),
    )
    .unwrap();
    let overlay = app.settings.as_mut().unwrap();
    overlay.display_path = "/fixture/ops.toml".into();
    match state {
        "bindings-list" => {}
        "bindings-punctuation" => {
            overlay.surface.borrow_mut().select("bind..");
        }
        "bindings-preview"
        | "bindings-unavailable"
        | "bindings-masked"
        | "bindings-inventory-scrolled" => {
            overlay.surface.borrow_mut().select("bind..");
            overlay.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE));
            overlay.editing.as_mut().unwrap().1 = if state == "bindings-unavailable" {
                "run echo {row:/fields/missing}"
            } else {
                "run echo {row:/fields/task} {ops:/runningDriver} {board_pane}"
            }
            .into();
            if state == "bindings-masked" {
                overlay.key(KeyEvent::new(KeyCode::Down, KeyModifiers::NONE));
                overlay.key(KeyEvent::new(KeyCode::Right, KeyModifiers::NONE));
            }
            overlay.preview();
        }
        "bindings-j-preset" => {
            overlay.surface.borrow_mut().select("pick:host-left");
            overlay.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE));
        }
        _ => unreachable!("known binding fixture"),
    }
    if state == "bindings-inventory-scrolled" {
        app.settings
            .as_mut()
            .unwrap()
            .key(KeyEvent::new(KeyCode::Down, KeyModifiers::NONE));
        let mut terminal = Terminal::new(TestBackend::new(width, height)).unwrap();
        terminal
            .draw(|frame| crate::board::view::render(frame, &app))
            .unwrap();
        assert!(matches!(
            app.settings
                .as_mut()
                .unwrap()
                .key(KeyEvent::new(KeyCode::End, KeyModifiers::NONE)),
            Input::Preview
        ));
    }
    std::fs::remove_dir_all(root).unwrap();
    app
}

#[test]
fn binding_command_arrows_move_the_caret_without_changing_scope() {
    let mut f = fixture("binding-caret", "[bind]\nz='run echo abc'\n");
    open(&mut f, Some("%9"));
    let overlay = f.app.settings.as_mut().unwrap();
    overlay.surface.borrow_mut().select("pick:host-custom");
    overlay.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE));
    let destination = overlay.host_action.as_ref().unwrap().destination.clone();
    overlay.key(KeyEvent::new(KeyCode::Left, KeyModifiers::NONE));
    overlay.key(KeyEvent::new(KeyCode::Left, KeyModifiers::NONE));
    overlay.key(KeyEvent::new(KeyCode::Right, KeyModifiers::NONE));
    overlay.key(KeyEvent::new(KeyCode::Char('X'), KeyModifiers::NONE));
    assert_eq!(
        overlay.editing.as_ref().unwrap().1.as_str(),
        "run echo abXc"
    );
    assert_eq!(
        overlay.host_action.as_ref().unwrap().destination,
        destination
    );
    assert_eq!(std::fs::read_to_string(&f.path).unwrap(), f.original);
}

#[test]
fn binding_scope_row_owns_scope_arrows_and_returns_to_the_command() {
    let mut f = fixture("binding-scope-row", "[bind]\nz='run echo abc'\n");
    open(&mut f, Some("%9"));
    let overlay = f.app.settings.as_mut().unwrap();
    overlay.surface.borrow_mut().select("pick:host-custom");
    overlay.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE));
    let destination = overlay.host_action.as_ref().unwrap().destination.clone();
    overlay.key(KeyEvent::new(KeyCode::Down, KeyModifiers::NONE));
    overlay.key(KeyEvent::new(KeyCode::Char('Z'), KeyModifiers::NONE));
    assert_eq!(
        overlay.editing.as_ref().unwrap().1.as_str(),
        "run echo abc",
        "Scope is not a text field"
    );
    let mut screen = Terminal::new(TestBackend::new(60, 36)).unwrap();
    screen
        .draw(|frame| render(frame, overlay, crate::look::Look::default(), frame.area()))
        .unwrap();
    let text = screen
        .backend()
        .buffer()
        .content
        .iter()
        .map(|cell| cell.symbol())
        .collect::<String>();
    assert!(text.contains("› Scope"), "{text}");
    assert!(
        text.contains("←→ scope · Enter save · ↑ command · Esc keep"),
        "{text}"
    );
    assert!(
        !text.contains("abc▏"),
        "Scope does not paint an active command caret"
    );

    overlay.key(KeyEvent::new(KeyCode::Right, KeyModifiers::NONE));
    assert_ne!(
        overlay.host_action.as_ref().unwrap().destination,
        destination
    );
    overlay.key(KeyEvent::new(KeyCode::Left, KeyModifiers::NONE));
    assert_eq!(
        overlay.host_action.as_ref().unwrap().destination,
        destination
    );
    overlay.key(KeyEvent::new(KeyCode::Up, KeyModifiers::NONE));
    overlay.key(KeyEvent::new(KeyCode::Left, KeyModifiers::NONE));
    overlay.key(KeyEvent::new(KeyCode::Char('X'), KeyModifiers::NONE));
    assert_eq!(
        overlay.editing.as_ref().unwrap().1.as_str(),
        "run echo abXc"
    );
    assert_eq!(
        overlay.host_action.as_ref().unwrap().destination,
        destination
    );
    screen
        .draw(|frame| render(frame, overlay, crate::look::Look::default(), frame.area()))
        .unwrap();
    let text = screen
        .backend()
        .buffer()
        .content
        .iter()
        .map(|cell| cell.symbol())
        .collect::<String>();
    assert!(text.contains("abX▏c"), "{text}");
    assert!(
        text.contains("Enter save · ↓ scope · Esc keep · Ctrl-U clear"),
        "{text}"
    );
    assert!(matches!(
        overlay.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE)),
        Input::Save
    ));
    assert_eq!(std::fs::read_to_string(&f.path).unwrap(), f.original);
}
