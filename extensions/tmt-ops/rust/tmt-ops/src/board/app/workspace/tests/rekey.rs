//! A key changed through the settings write reaches every surface that reads the effective
//! bindings: the Checklist chip's keycap, the footer, Help and the dispatch table.
use super::*;
use ratatui::{Terminal, backend::TestBackend};

fn text(app: &App) -> String {
    let mut terminal = Terminal::new(TestBackend::new(160, 40)).unwrap();
    terminal
        .draw(|frame| crate::board::view::render(frame, app))
        .unwrap();
    let buffer = terminal.backend().buffer();
    (0..40)
        .map(|y| {
            (0..160)
                .map(|x| buffer[(x, y)].symbol().to_owned())
                .collect::<String>()
        })
        .collect::<Vec<_>>()
        .join("\n")
}

#[test]
fn a_rebound_checklist_key_shows_on_the_chip_and_help_without_a_redundant_footer() {
    let mut app = board();
    app.focus = 0;
    let before = text(&app);
    assert!(
        before.contains("^L  Checklist")
            && !before.lines().last().unwrap().contains("^L checklist"),
        "{before}"
    );
    let scratch = crate::test_support::Scratch::new("rekey");
    let path = scratch.join("ops.toml");
    std::fs::write(&path, "# mine\n").unwrap();
    let mut config = crate::config::Config::read(path.clone()).unwrap();
    config
        .set_setting(None, "keys.member-checklist", "Y")
        .unwrap();
    let saved = crate::config::Config::read(path).unwrap();
    app.view
        .as_mut()
        .unwrap()
        .home
        .as_mut()
        .unwrap()
        .workspace
        .configure(&saved)
        .unwrap();
    let shown = text(&app);
    assert!(
        shown.contains("Y  Checklist"),
        "the chip leads with Y\n{shown}"
    );
    assert!(
        !shown.contains("Y checklist"),
        "the chip owns the key hint, so the footer stays short\n{shown}"
    );
    assert!(
        !shown.contains("^L  Checklist") && !shown.contains("^L checklist"),
        "{shown}"
    );
    assert!(app.bindings().contains_key("Y") && !app.bindings().contains_key("ctrl-l"));
    let help = crate::board::help::model(&app);
    let keys: Vec<_> = help
        .sections
        .iter()
        .flat_map(|section| &section.entries)
        .map(|entry| entry.keys.as_str())
        .collect();
    assert!(
        keys.contains(&"Y") && !keys.contains(&"^L") && !keys.contains(&"ctrl-l"),
        "{keys:?}"
    );
    assert_eq!(app.bindings()["Y"].text, "member-checklist");
}
