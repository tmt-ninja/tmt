//! Typing one line into another member's extra terminal (#7184). The sender is never read
//! from the envelope: `tmt terminal send` names it from its own caller evidence and builds
//! [`Request::TerminalSend`], which no JSON operation decodes. The owning member and the
//! configured person type directly; anyone else's line becomes a request to the person,
//! answered only through `terminalSends.answer`.
use super::{Fault, Request, invalid};
use crate::{
    config::ConfigPaths,
    pty::terminal as pty_terminal,
    request_runtime::wall_time_ms,
    storage::{NewTerminalSend, Storage, TerminalSendError},
};
use serde::Deserialize;
use serde_json::json;
use tmt_core::{
    dispatch::DispatchInput,
    request::{
        Originator, RequestKind, RequestOrigin,
        digest::DeliveryMode,
        terminal_send::{TerminalSend, TerminalSendState, request_text},
    },
    settings::Settings,
};

/// The line rule: one nonblank line of terminal script text, so no LF, CR or TAB.
pub fn line(text: &str) -> Option<String> {
    if text.contains(['\n', '\r', '\t']) {
        return None;
    }
    tmt_pty_protocol::script(text).filter(|line| !line.contains(['\n', '\t']))
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
struct AnswerInput {
    send_id: String,
    allow: bool,
    #[serde(default)]
    via: Option<String>,
}

/// At most this many bytes of the answering client's label.
pub const VIA_BYTES: usize = 64;

pub(super) fn decode_list(input: &[u8]) -> Result<Request, Fault> {
    #[derive(Deserialize)]
    #[serde(deny_unknown_fields)]
    struct Empty {}
    serde_json::from_slice::<Empty>(input).map_err(|_| invalid())?;
    Ok(Request::TerminalSendsList)
}

pub(super) fn decode_answer(input: &[u8]) -> Result<Request, Fault> {
    let input: AnswerInput = serde_json::from_slice(input).map_err(|_| invalid())?;
    if !crate::request_runtime::valid_request_id(&input.send_id) {
        return Err(invalid());
    }
    let via = match input.via {
        None => None,
        Some(via) => Some(
            tmt_pty_protocol::display_name(&via)
                .filter(|via| via.len() <= VIA_BYTES)
                .ok_or_else(invalid)?,
        ),
    };
    Ok(Request::TerminalSendsAnswer {
        send_id: input.send_id,
        allow: input.allow,
        via,
    })
}

fn gone() -> Fault {
    Fault::new(
        "TERMINAL_NOT_FOUND",
        "No running terminal has this id; nothing was typed.",
    )
}

fn name(storage: &Storage, id: &str) -> Result<String, Fault> {
    Ok(storage
        .find_identity_by_id(id)
        .map_err(|_| Fault::unavailable())?
        .map_or_else(|| id.to_owned(), |identity| identity.name))
}

fn refusal(error: TerminalSendError) -> Fault {
    let message = match &error {
        TerminalSendError::Rate => {
            "Send at most one line a second to a terminal; nothing was stored."
        }
        TerminalSendError::QueueFull => {
            "Three lines already wait for an answer on this terminal; nothing was stored."
        }
        TerminalSendError::NotQueued(tmt_core::dispatch::Acceptance::RouteRestricted) => {
            "Your sending rule does not allow messages to the person; nothing was stored."
        }
        TerminalSendError::NotQueued(_) => {
            "No person is configured to allow the line; nothing was stored."
        }
        TerminalSendError::NotOpen => {
            "This send is no longer waiting: it was answered or has expired."
        }
        TerminalSendError::Dispatch(_) | TerminalSendError::Storage(_) => {
            return Fault::unavailable();
        }
    };
    Fault::new(error.code(), message)
}

/// `{state:"typed", terminalId}` when the sender may type directly, else
/// `{state:"pending", sendId, terminalId, expiresAtMs}`.
pub(super) fn send(
    paths: &ConfigPaths,
    storage: &mut Storage,
    settings: &Settings,
    sender: &str,
    terminal_id: &str,
    line: &str,
) -> Result<Vec<u8>, Fault> {
    let (member, label) = pty_terminal::owner(paths, terminal_id).ok_or_else(gone)?;
    let person =
        super::user::configured_person(storage, settings, crate::user::login_name().as_deref())?;
    if sender == member || person.as_deref() == Some(sender) {
        super::terminal::run(paths, storage, &member, terminal_id, line)?;
        return serde_json::to_vec(&json!({"state": "typed", "terminalId": terminal_id}))
            .map_err(|_| Fault::unavailable());
    }
    let Some(person) = person else {
        return Err(refusal(TerminalSendError::NotQueued(
            tmt_core::dispatch::Acceptance::RecipientUnavailable,
        )));
    };
    let input = DispatchInput {
        originator: Originator::Verified(sender.to_owned()),
        kind: RequestKind::Request,
        origin: RequestOrigin::Automation,
        operation_id: uuid::Uuid::new_v4().hyphenated().to_string(),
        recipient_ids: vec![person],
        message: request_text(&name(storage, &member)?, &label, line),
        room: None,
        mode: DeliveryMode::Request,
        keep_reply: false,
        parent_request_id: None,
    };
    let send = NewTerminalSend {
        terminal_id: terminal_id.to_owned(),
        member_identity_id: member,
        sender_identity_id: sender.to_owned(),
        line: line.to_owned(),
    };
    let (_, stored) = storage
        .create_terminal_send(input, send, settings.retention_days, wall_time_ms())
        .map_err(refusal)?;
    serde_json::to_vec(&json!({
        "state": "pending",
        "sendId": stored.request_id,
        "terminalId": terminal_id,
        "expiresAtMs": stored.expires_at_ms,
    }))
    .map_err(|_| Fault::unavailable())
}

fn document(
    storage: &Storage,
    send: &TerminalSend,
    terminal: Option<&str>,
) -> Result<serde_json::Value, Fault> {
    let mut value = json!({
        "sendId": send.request_id,
        "terminalId": send.terminal_id,
        "memberId": send.member_identity_id,
        "member": name(storage, &send.member_identity_id)?,
        "senderId": send.sender_identity_id,
        "sender": name(storage, &send.sender_identity_id)?,
        "line": send.line,
        "createdAtMs": send.created_at_ms,
        "expiresAtMs": send.expires_at_ms,
        "state": send.state.as_str(),
    });
    if let Some(terminal) = terminal {
        value["terminal"] = json!(terminal);
    }
    if let Some(failure) = &send.failure {
        value["failure"] = json!(failure);
    }
    if let Some(via) = &send.answered_via {
        value["answeredVia"] = json!(via);
    }
    if let Some(settled) = send.settled_at_ms {
        value["settledAtMs"] = json!(settled);
    }
    Ok(value)
}

/// `{sends}`: every line still waiting, oldest first. Expired lines settle first.
pub(super) fn list(paths: &ConfigPaths, storage: &mut Storage) -> Result<Vec<u8>, Fault> {
    let sends = storage
        .listed_terminal_sends(wall_time_ms())
        .map_err(|_| Fault::unavailable())?;
    let documents = sends
        .iter()
        .map(|send| {
            let label = pty_terminal::owner(paths, &send.terminal_id)
                .filter(|(owner, _)| *owner == send.member_identity_id)
                .map(|(_, label)| label);
            document(storage, send, label.as_deref())
        })
        .collect::<Result<Vec<_>, _>>()?;
    serde_json::to_vec(&json!({"sends": documents})).map_err(|_| Fault::unavailable())
}

/// The person's Allow or Deny. Only a pending, unexpired send is answered, once. Allow
/// rechecks that the terminal still runs under the member that owned it at the send, then
/// types the line through the member's own run admission; a refusal there settles the send
/// as failed with its code, and nothing was typed.
pub(super) fn answer(
    paths: &ConfigPaths,
    storage: &mut Storage,
    send_id: &str,
    allow: bool,
    via: Option<&str>,
) -> Result<Vec<u8>, Fault> {
    let send = storage
        .answer_terminal_send(send_id, allow, via, wall_time_ms())
        .map_err(refusal)?;
    if send.state != TerminalSendState::Allowed {
        let document = document(storage, &send, None)?;
        return serde_json::to_vec(&document).map_err(|_| Fault::unavailable());
    }
    let member = name(storage, &send.member_identity_id)?;
    let (typed, label) = match pty_terminal::owner(paths, &send.terminal_id) {
        Some((owner, label)) if owner == send.member_identity_id => (
            super::terminal::run(
                paths,
                storage,
                &send.member_identity_id,
                &send.terminal_id,
                &send.line,
            )
            .map(|_| ())
            .map_err(|fault| fault.code().to_owned()),
            label,
        ),
        Some(_) => (Err("TERMINAL_STALE".to_owned()), send.terminal_id.clone()),
        None => (
            Err("TERMINAL_NOT_FOUND".to_owned()),
            send.terminal_id.clone(),
        ),
    };
    storage
        .finish_terminal_send(
            send_id,
            typed.as_ref().map(|_| ()).map_err(String::as_str),
            (&member, &label),
            wall_time_ms(),
        )
        .map_err(|_| Fault::unavailable())?;
    let settled = storage
        .terminal_send(send_id)
        .map_err(|_| Fault::unavailable())?
        .ok_or_else(Fault::unavailable)?;
    serde_json::to_vec(&document(storage, &settled, Some(&label))?)
        .map_err(|_| Fault::unavailable())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_line_is_one_nonblank_line_of_script_text() {
        assert_eq!(
            line("cargo test -p tmt-ops").as_deref(),
            Some("cargo test -p tmt-ops")
        );
        for refused in [
            "",
            "   ",
            "a\nb",
            "a\r\nb",
            "a\rb",
            "a\tb",
            "a\u{1b}[2J",
            "a\u{202e}b",
        ] {
            assert_eq!(line(refused), None, "{refused:?}");
        }
        assert!(line(&"x".repeat(4096)).is_some());
        assert!(line(&"x".repeat(4097)).is_none());
    }
}
