//! Oracle scenes of a terminal send in the agent's Talk thread (#7184): waiting, folded behind
//! `z`, answering, refused, and every settled outcome.
use super::{Send, State};
use crate::board::{
    app::{
        App,
        workspace::tests::{MEMBER, ROOM},
    },
    workspace::OpsTarget,
};
use serde_json::json;

pub(in crate::board) const SCENES: &[&str] = &[
    "terminal-send-pending",
    "terminal-send-folded",
    "terminal-send-answering",
    "terminal-send-refused",
    "terminal-send-settled",
];

/// Pending and settled at every width; the rest at 100 columns.
pub(in crate::board) fn widths(scene: &str) -> &'static [u16] {
    match scene {
        "terminal-send-pending" | "terminal-send-settled" => &[160, 100, 60],
        _ => &[100],
    }
}

const REQUEST: &str = "req_00000000-0000-4000-8000-000000007184";

fn send(request: &str, line: &str, state: State, ago_ms: u64) -> Send {
    let now = crate::status::now_ms();
    let at_ms = now.saturating_sub(ago_ms);
    let settled = state != State::Pending;
    Send {
        request: request.into(),
        at_ms,
        member_id: "00000000-0000-4000-8000-000000000071".into(),
        member: Some("gui-4".into()),
        terminal: Some("Terminal 1".into()),
        line: line.into(),
        state,
        // A waiting line shows nine whole minutes left.
        expires_at_ms: if settled {
            at_ms + 600_000
        } else {
            now + 9 * 60_000 - 1_000
        },
        settled_at_ms: settled.then_some(at_ms + 30_000),
        failure: (state == State::Failed).then(|| "TERMINAL_STALE".into()),
        via: match state {
            State::Typed => Some("Phone".into()),
            State::Denied => Some("tmt ops".into()),
            _ => None,
        },
    }
}

pub(in crate::board) fn capture(scene: &str, look: crate::look::Look, width: u16) -> App {
    let mut app = crate::board::app::workspace::tests::board();
    let view = app.view.as_mut().expect("fixture view");
    view.look = look;
    let home = view.home.as_mut().expect("fixture workspace");
    home.workspace.squad_looks.clear();
    let row = home
        .workspace
        .rows
        .get_mut(&OpsTarget::Member {
            room_id: Some(ROOM.into()),
            identity_id: MEMBER.into(),
        })
        .expect("fixture member row");
    let sends = if scene == "terminal-send-settled" {
        row["waitingOnYou"] = json!([]);
        vec![
            send(
                "req_00000000-0000-4000-8000-000000000001",
                "cargo test -p tmt-ops header::spinner ",
                State::Typed,
                900_000,
            ),
            send(
                "req_00000000-0000-4000-8000-000000000002",
                "rm -rf target",
                State::Denied,
                700_000,
            ),
            send(
                "req_00000000-0000-4000-8000-000000000003",
                "git status",
                State::Expired,
                500_000,
            ),
            send(
                "req_00000000-0000-4000-8000-000000000004",
                "make lint",
                State::Failed,
                300_000,
            ),
        ]
    } else {
        let line = if scene == "terminal-send-folded" {
            format!("printf '%s\\n' {} ", "0123456789abcdef".repeat(40))
        } else {
            "cargo test -p tmt-ops header::spinner".into()
        };
        row["waitingOnYou"] =
            json!([{"requestId": REQUEST, "preview": "terminal send", "preparedAtMs": 1}]);
        vec![send(REQUEST, &line, State::Pending, 60_000)]
    };
    app.workspace_reconcile();
    app.terminal_sends.supported = Some(true);
    app.terminal_sends
        .publish(MEMBER, sends, crate::status::now_ms());
    match scene {
        "terminal-send-answering" => app.terminal_sends.answering = Some(REQUEST.into()),
        "terminal-send-refused" => {
            app.terminal_sends.refusals.insert(
                REQUEST.into(),
                "No running terminal has this id; nothing was typed.".into(),
            );
        }
        _ => {}
    }
    // A narrow board shows Agents alone; Enter opens the selected agent's Talk.
    if width < 80 {
        crate::board::standalone::scenes::press(
            &mut app,
            ratatui::crossterm::event::KeyCode::Enter,
        );
    }
    // The first frame admits the thread's sends into the conversation the oracle paints.
    let mut screen = ratatui::Terminal::new(ratatui::backend::TestBackend::new(width, 36)).unwrap();
    screen
        .draw(|frame| {
            crate::board::view::prepare(&mut app, frame.area());
            crate::board::view::render(frame, &app);
        })
        .unwrap();
    app
}

#[cfg(test)]
mod tests {
    use super::*;
    use ratatui::{Terminal, backend::TestBackend};

    fn text(app: &App, width: u16) -> String {
        let mut terminal = Terminal::new(TestBackend::new(width, 36)).unwrap();
        terminal
            .draw(|frame| crate::board::view::render(frame, app))
            .unwrap();
        let buffer = terminal.backend().buffer();
        (0..buffer.area.height)
            .map(|y| {
                (0..buffer.area.width)
                    .map(|x| buffer[(x, y)].symbol())
                    .collect::<String>()
                    .trim_end()
                    .to_owned()
            })
            .collect::<Vec<_>>()
            .join("\n")
    }

    use super::super::Action;
    use crate::board::app::{Effect, Request};
    use ratatui::crossterm::event::KeyCode;

    fn press(app: &mut App, code: KeyCode) -> Effect {
        crate::board::standalone::scenes::press(app, code)
    }

    fn focused(scene: &str, action: Action) -> (App, String) {
        let mut app = capture(scene, crate::look::Look::default(), 100);
        app.focus_terminal_send_control(REQUEST, action);
        let frame = text(&app, 100);
        assert!(app.link_focused(), "the card control takes focus\n{frame}");
        (app, frame)
    }

    #[test]
    fn a_allows_once_and_a_refusal_keeps_the_buttons() {
        let (mut app, _) = focused("terminal-send-pending", Action::Allow);
        assert_eq!(
            press(&mut app, KeyCode::Char('a')),
            Effect::Act(Request::TerminalSendAnswer {
                request: REQUEST.into(),
                allow: true
            })
        );
        assert_eq!(
            press(&mut app, KeyCode::Char('d')),
            Effect::None,
            "one answer in flight"
        );
        assert!(text(&app, 100).contains("Sending your answer"));
        app.finished_terminal_send(
            REQUEST,
            Err(crate::core::SquadError::new(
                "TERMINAL_STALE",
                "The terminal moved; nothing was typed.",
            )),
        );
        let frame = text(&app, 100);
        assert!(
            frame.contains("The terminal moved; nothing was typed."),
            "{frame}"
        );
        assert!(frame.contains(" a  Allow   d  Decline"), "{frame}");
        assert!(app.terminal_sends.stale, "the next frame rereads the send");
    }

    #[test]
    fn a_settled_line_shows_exactly_what_was_typed() {
        let mut app = capture("terminal-send-settled", crate::look::Look::default(), 160);
        // The fixture's typed line ends in one space on purpose: it shows as one ␠.
        let frame = text(&app, 160);
        assert_eq!(frame.matches('␠').count(), 1, "{frame}");
        assert!(frame.contains("header::spinner␠"), "{frame}");
        // The same line without the space shows no stand-in at all.
        for send in &mut app.terminal_sends.sends {
            send.line = send.line.trim_end().to_owned();
        }
        let frame = text(&app, 160);
        assert!(!frame.contains('␠'), "{frame}");
        assert!(
            frame.contains("· cargo test -p tmt-ops header::spinner\n"),
            "{frame}"
        );
    }

    #[test]
    fn esc_only_leaves_the_card_and_the_line_still_waits() {
        let (mut app, _) = focused("terminal-send-pending", Action::Decline);
        assert_eq!(press(&mut app, KeyCode::Esc), Effect::None);
        assert!(!app.link_focused());
        assert!(app.terminal_sends.answering.is_none());
        assert!(text(&app, 100).contains(" a  Allow   d  Decline"));
    }

    #[test]
    fn a_folded_line_answers_only_after_z_shows_all_of_it() {
        let (mut app, frame) = focused("terminal-send-folded", Action::Zoom);
        assert!(!frame.contains(" a  Allow"), "{frame}");
        assert_eq!(press(&mut app, KeyCode::Char('a')), Effect::None);
        assert!(
            app.terminal_sends.answering.is_none(),
            "nothing is answered unseen"
        );
        assert_eq!(press(&mut app, KeyCode::Char('z')), Effect::None);
        let frame = text(&app, 100);
        assert!(
            frame.contains(" a  Allow   d  Decline   z  fold line"),
            "{frame}"
        );
        assert!(frame.contains("0123456789abcdef"));
        assert!(!frame.contains("more row"), "{frame}");
        assert!(matches!(
            app.terminal_send_action(REQUEST, Action::Decline),
            Effect::Act(Request::TerminalSendAnswer { allow: false, .. })
        ));
    }
}
