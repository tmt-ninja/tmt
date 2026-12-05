//! A terminal send (#7184) is a request from an agent to the person whose only answers are
//! Allow and Deny through Core, each recorded as the request's final for the agent.
use super::passthrough::{identity, mark_user};
use super::support::{Fixture, NOW_MS, service};
use crate::storage::{NewTerminalSend, TerminalSendError};
use tmt_core::{
    dispatch::DispatchInput,
    request::{
        Originator, RequestError, RequestKind, RequestOrigin, ResponseRejection, SubmitResponse,
        attention::FinalState,
        digest::DeliveryMode,
        terminal_send::{EXPIRY_MS, SETTLED_LISTED_MS, TerminalSendState},
    },
};

const TERMINAL: &str = "term_0123456789abcdef0123456789abcdef";
const OTHER_TERMINAL: &str = "term_fedcba9876543210fedcba9876543210";

struct World {
    f: Fixture,
    person: String,
    member: String,
    agent: String,
}

fn world() -> World {
    let mut f = Fixture::new();
    let person = identity(&mut f, "Ben");
    mark_user(&f, &person);
    let member = identity(&mut f, "gui-4");
    let agent = identity(&mut f, "worker");
    World {
        f,
        person,
        member,
        agent,
    }
}

fn send(w: &mut World, terminal: &str, line: &str, now: u64) -> Result<String, TerminalSendError> {
    let input = DispatchInput {
        originator: Originator::Verified(w.agent.clone()),
        kind: RequestKind::Request,
        origin: RequestOrigin::Automation,
        operation_id: uuid::Uuid::new_v4().hyphenated().to_string(),
        recipient_ids: vec![w.person.clone()],
        message: format!("Type one line into gui-4 › Terminal 1, then Enter:\n{line}"),
        room: None,
        mode: DeliveryMode::Request,
        keep_reply: false,
        parent_request_id: None,
    };
    let new = NewTerminalSend {
        terminal_id: terminal.into(),
        member_identity_id: w.member.clone(),
        sender_identity_id: w.agent.clone(),
        line: line.into(),
    };
    w.f.storage
        .create_terminal_send(input, new, 7, now)
        .map(|(_, stored)| stored.request_id)
}

/// The final the agent reads for its request, as of `now`.
fn final_body(w: &mut World, id: &str, now: u64) -> Option<String> {
    w.f.set_now(now);
    match service(&mut w.f)
        .request_detail(id)
        .unwrap()
        .item
        .final_state
    {
        FinalState::Retained { content, .. } => Some(content),
        _ => None,
    }
}

#[test]
fn one_line_a_second_per_sender_and_three_waiting_per_terminal() {
    let mut w = world();
    let first = send(&mut w, TERMINAL, "make a", NOW_MS).unwrap();
    assert!(matches!(
        send(&mut w, TERMINAL, "make b", NOW_MS + 999),
        Err(TerminalSendError::Rate)
    ));
    // Another terminal has its own rate.
    send(&mut w, OTHER_TERMINAL, "make x", NOW_MS + 999).unwrap();
    send(&mut w, TERMINAL, "make b", NOW_MS + 1_000).unwrap();
    send(&mut w, TERMINAL, "make c", NOW_MS + 2_000).unwrap();
    assert!(matches!(
        send(&mut w, TERMINAL, "make d", NOW_MS + 3_000),
        Err(TerminalSendError::QueueFull)
    ));
    let open = w.f.storage.listed_terminal_sends(NOW_MS + 3_000).unwrap();
    assert_eq!(open.len(), 4, "a refused send stores nothing");
    // An answered send frees its place.
    w.f.storage
        .answer_terminal_send(&first, false, None, NOW_MS + 3_000)
        .unwrap();
    send(&mut w, TERMINAL, "make d", NOW_MS + 4_000).unwrap();
}

#[test]
fn the_ask_is_a_request_to_the_person_that_only_allow_or_deny_answers() {
    let mut w = world();
    let id = send(&mut w, TERMINAL, "cargo test", NOW_MS).unwrap();
    w.f.set_now(NOW_MS + 1);
    let detail = service(&mut w.f).request_detail(&id).unwrap();
    assert_eq!(
        detail.item.recipient_identity_id.as_deref(),
        Some(w.person.as_str())
    );
    let carried = detail
        .item
        .terminal_send
        .expect("the request carries its send");
    assert_eq!(
        (
            carried.state,
            carried.line.as_str(),
            carried.terminal_id.as_str()
        ),
        (TerminalSendState::Pending, "cargo test", TERMINAL)
    );
    // The person's ordinary answer is refused: it would leave the line neither typed nor
    // refused.
    let person = w.person.clone();
    let (request_id, proof, _) = service(&mut w.f)
        .answer_target(&person, None, Some(&id))
        .unwrap();
    assert!(matches!(
        service(&mut w.f).submit_response(SubmitResponse {
            request_id,
            proof,
            body: "sure".into(),
        }),
        Err(RequestError::Response(
            ResponseRejection::AllowOrDenyRequired
        ))
    ));
    assert_eq!(final_body(&mut w, &id, NOW_MS + 2), None);
}

#[test]
fn deny_and_expiry_settle_once_with_a_final_and_nothing_typed() {
    let mut w = world();
    let denied = send(&mut w, TERMINAL, "rm -rf build", NOW_MS).unwrap();
    let settled =
        w.f.storage
            .answer_terminal_send(&denied, false, None, NOW_MS + 10)
            .unwrap();
    assert_eq!(settled.state, TerminalSendState::Denied);
    assert_eq!(
        final_body(&mut w, &denied, NOW_MS + 11).as_deref(),
        Some("Denied: nothing was typed.")
    );
    for allow in [false, true] {
        assert!(
            matches!(
                w.f.storage
                    .answer_terminal_send(&denied, allow, None, NOW_MS + 12),
                Err(TerminalSendError::NotOpen)
            ),
            "a send is answered once"
        );
    }

    let late = send(&mut w, TERMINAL, "make", NOW_MS + 1_000).unwrap();
    let expiry = NOW_MS + 1_000 + EXPIRY_MS;
    w.f.set_now(expiry);
    assert_eq!(
        service(&mut w.f)
            .request_detail(&late)
            .unwrap()
            .item
            .terminal_send
            .unwrap()
            .state,
        TerminalSendState::Expired,
        "a read past the expiry shows it expired before anything sweeps it"
    );
    assert!(matches!(
        w.f.storage.answer_terminal_send(&late, true, None, expiry),
        Err(TerminalSendError::NotOpen)
    ));
    assert!(
        final_body(&mut w, &late, expiry + 1)
            .unwrap()
            .starts_with("Expired: nobody answered within 10 minutes")
    );
    // A settled line stays listed for a while, so every open card shows how it ended; the
    // denied one settled more than that long ago.
    let listed = w.f.storage.listed_terminal_sends(expiry + 1).unwrap();
    assert_eq!(
        listed
            .iter()
            .map(|send| (send.request_id.as_str(), send.state))
            .collect::<Vec<_>>(),
        [(late.as_str(), TerminalSendState::Expired)]
    );
    assert!(
        w.f.storage
            .listed_terminal_sends(expiry + SETTLED_LISTED_MS + 1)
            .unwrap()
            .is_empty()
    );
}

#[test]
fn allow_holds_the_send_until_the_typing_result_is_recorded() {
    let mut w = world();
    let typed = send(&mut w, TERMINAL, "make", NOW_MS).unwrap();
    let allowed =
        w.f.storage
            .answer_terminal_send(&typed, true, None, NOW_MS + 5)
            .unwrap();
    assert_eq!(allowed.state, TerminalSendState::Allowed);
    assert!(matches!(
        w.f.storage
            .answer_terminal_send(&typed, true, None, NOW_MS + 6),
        Err(TerminalSendError::NotOpen)
    ));
    // An allowed send is still open: it neither expires nor frees its place yet.
    assert_eq!(
        w.f.storage
            .listed_terminal_sends(NOW_MS + EXPIRY_MS + 1)
            .unwrap()
            .len(),
        1
    );
    w.f.storage
        .finish_terminal_send(&typed, Ok(()), ("gui-4", "Terminal 1"), NOW_MS + 7)
        .unwrap();
    assert_eq!(
        final_body(&mut w, &typed, NOW_MS + 8).as_deref(),
        Some("Allowed: the line was typed into gui-4 › Terminal 1.")
    );

    let refused = send(&mut w, TERMINAL, "make", NOW_MS + 2_000).unwrap();
    w.f.storage
        .answer_terminal_send(&refused, true, None, NOW_MS + 2_001)
        .unwrap();
    w.f.storage
        .finish_terminal_send(
            &refused,
            Err("TERMINAL_BUSY"),
            ("gui-4", "Terminal 1"),
            NOW_MS + 2_002,
        )
        .unwrap();
    let stored = w.f.storage.terminal_send(&refused).unwrap().unwrap();
    assert_eq!(
        (stored.state, stored.failure.as_deref()),
        (TerminalSendState::Failed, Some("TERMINAL_BUSY"))
    );
    assert_eq!(
        final_body(&mut w, &refused, NOW_MS + 2_003).as_deref(),
        Some("Allowed, but nothing was typed into gui-4 › Terminal 1: TERMINAL_BUSY.")
    );
}
