//! Shared composition for requests and advisory hints. Drivers own IO policy.

mod notices;
pub(crate) use notices::full_reply;

pub(crate) use notices::{INLINE_REQUEST_BYTES, inline_wake, queued_wake};

use crate::{
    host::{ActionError, Host},
    process::{SupervisedProbeRunner, runtime::observe_runtime_process},
    runtime::{
        RuntimeError, RuntimeRegistry,
        channel::{ChannelFault, EvidenceError, PaneAddress},
    },
    storage::{Storage, StorageError},
};
use std::{
    path::{Path, PathBuf},
    time::{Duration, Instant},
};
use tmt_core::{
    binding::{
        BindingEntry, BindingRepository,
        session::{
            HarnessId, ObservedSessionKey, RuntimeLiveness, RuntimeState, SessionTransition,
        },
    },
    driver::{
        ActionResult, DeliveryAcceptance, Driver, InterfacePresence, InterfaceStatus, SendFailure,
        routing::send_preferred,
    },
    request::{
        RequestError, RequestService, WakeState,
        notification::{HintKind, OriginatorHint},
    },
};

pub enum Delivery {
    Sent,
    /// Written to a one-way channel with no provider receipt. The request is
    /// recorded as uncertain and its durable reply is still awaited, but it is
    /// never resent or pasted (see `contracts/claude-channel-v1.md`).
    Unacknowledged,
    /// The session opted into a channel that could not carry this request
    /// (not ready, unreachable, its enrollment ended, or evidence about it that
    /// cannot be told). Nothing was sent and nothing was pasted: paste is only for
    /// sessions that never opted in. The evidence keeps the record at fault and the
    /// driver's recovery text for the output boundary to show.
    ChannelUnavailable(EvidenceError),
    Offline,
    Uncertain,
    Unavailable,
    /// The recipient's agent waits on its user (an approval or a question):
    /// nothing was sent, the request is kept, and nothing types around it.
    AwaitingApproval,
    /// The binding runs a plain program (named), not an agent: a paste would run as a
    /// command, so nothing is sent and the item stays held until an agent binds.
    NotAgent(String),
    /// The built-in member is stopped by job control (Ctrl-Z): nothing is sent, and the
    /// item stays held until `terminal.resume` (or the terminal) continues it.
    MemberPaused,
    /// The built-in member's agent ended and its terminal is kept (or runs a relaunched
    /// shell): nothing is sent, and the item stays held until `terminal.relaunch` starts
    /// the agent again.
    MemberEnded,
    Transport(crate::host::DeliveryError),
}

/// One delivery attempt: its outcome and what the attempt noticed on the way.
pub struct Attempt {
    pub delivery: Delivery,
    pub message_started: bool,
    /// Channel records no driver could attribute to any pane, found while checking
    /// the pane before a baseline paste. They blocked nothing; the caller names them.
    pub unattributed: Vec<PathBuf>,
}

impl From<Delivery> for Attempt {
    fn from(delivery: Delivery) -> Self {
        Self {
            delivery,
            message_started: false,
            unattributed: Vec::new(),
        }
    }
}

impl Delivery {
    pub fn wake_state(&self) -> WakeState {
        match self {
            Self::Sent => WakeState::Sent,
            Self::Uncertain | Self::Unacknowledged => WakeState::Uncertain,
            Self::Transport(error) if error.uncertain() => WakeState::Uncertain,
            _ => WakeState::Unavailable,
        }
    }
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Availability {
    Ready,
    /// An active identity with no recorded host endpoint receives by inbox pull.
    Unbound,
    Offline,
    Unavailable,
    /// The live binding runs the named plain program, not an agent (`RECIPIENT_NOT_AGENT`).
    NotAgent(String),
    /// The live built-in member is stopped by job control (`MEMBER_PAUSED`).
    Paused,
    /// The built-in member's agent ended on its kept terminal (`MEMBER_ENDED`).
    Ended,
}

/// An advisory consumer wake: it never satisfies the recipient's attention.
/// Claim once before attempting input. A lost settlement remains claimed and
/// must never cause a second paste; the durable request remains recoverable.
pub fn wake_request(
    storage: &mut Storage,
    request_id: &str,
    recipient_id: &str,
    notification: &str,
    delay: Duration,
) -> WakeState {
    deliver_text(
        storage,
        request_id,
        recipient_id,
        notification,
        delay,
        false,
    )
}

/// The request itself typed into the pane (a person's passthrough): unlike a wake, the
/// paste is the delivery, so settling it as sent also starts the passthrough capture.
pub fn deliver_request(
    storage: &mut Storage,
    request_id: &str,
    recipient_id: &str,
    text: &str,
    delay: Duration,
) -> WakeState {
    deliver_text(storage, request_id, recipient_id, text, delay, true)
}

fn deliver_text(
    storage: &mut Storage,
    request_id: &str,
    recipient_id: &str,
    text: &str,
    delay: Duration,
    is_request: bool,
) -> WakeState {
    use crate::request_runtime::wall_time_ms;
    let claim = match RequestService::new(storage, wall_time_ms).claim_wake(request_id) {
        Ok(claim) => claim,
        Err(_) => return WakeState::Claimed,
    };
    if !claim.claimed {
        return claim.state;
    }
    let eligible = RequestService::new(storage, wall_time_ms)
        .wake_recipient_is_eligible(request_id, recipient_id)
        .unwrap_or(false);
    let state = if eligible {
        let content = if is_request {
            Messages::Passthrough(text)
        } else {
            Messages::Single {
                registered: text,
                host: text,
            }
        };
        send_messages(storage, recipient_id, None, content, delay)
            .map(|attempt| attempt.delivery.wake_state())
            .unwrap_or(WakeState::Unavailable)
    } else {
        WakeState::Unavailable
    };
    let mut service = RequestService::new(storage, wall_time_ms);
    let settled = if is_request {
        service.settle_request_delivery(request_id, state)
    } else {
        service.settle_wake(request_id, state)
    };
    if settled.is_err() {
        WakeState::Claimed
    } else {
        state
    }
}

/// How typing a request that a send-now released ended.
pub enum Released {
    /// The paste was attempted; the wake is settled from this outcome.
    Typed(Delivery),
    /// Another caller owns the wake, or it was already settled: nothing was typed here.
    NotClaimed(WakeState),
    /// The request can no longer be answered, so nothing was typed.
    Closed,
}

/// Type a request whose Digest hold a send-now released, as the ordinary wake would: claim
/// once, recheck the recipient, type the request exactly as a live delivery reads, then settle
/// the delivery from what happened. A lost settlement stays claimed and is never pasted twice.
pub fn deliver_released(
    storage: &mut Storage,
    request_id: &str,
    recipient_id: &str,
    delay: Duration,
) -> Result<Released, RequestError<StorageError>> {
    use crate::request_runtime::wall_time_ms;
    let window = receipt_window(storage, recipient_id).map_err(RequestError::Repository)?;
    let claim = RequestService::new(&mut *storage, wall_time_ms)
        .claim_wake_until(request_id, window.as_ref().map(|w| w.deadline_ms))?;
    if !claim.claimed {
        return Ok(Released::NotClaimed(claim.state));
    }
    let mut service = RequestService::new(&mut *storage, wall_time_ms);
    let eligible = service.wake_recipient_is_eligible(request_id, recipient_id)?;
    let text = if eligible {
        crate::digest::live_request_text(storage, request_id)?
    } else {
        None
    };
    // A driver that captures replies gets the request without a reply command; its capture
    // starts before that exact text is typed (#7126).
    let captured = storage
        .reply_capturing_driver(recipient_id)
        .map_err(RequestError::Repository)?
        .is_some();
    let text = match text {
        Some((_, text))
            if captured
                && !RequestService::new(&mut *storage, wall_time_ms)
                    .start_reply_capture(request_id, &text)? =>
        {
            None
        }
        text => text,
    };
    let Some((attempt, text)) = text else {
        RequestService::new(&mut *storage, wall_time_ms)
            .settle_request_delivery(request_id, WakeState::Unavailable)?;
        return Ok(Released::Closed);
    };
    let delivery = send_request(
        storage,
        recipient_id,
        &text,
        &attempt,
        true,
        window.as_ref(),
        delay,
    )
    .map_err(RequestError::Repository)?
    .delivery;
    RequestService::new(&mut *storage, wall_time_ms)
        .settle_request_delivery(request_id, delivery.wake_state())?;
    Ok(Released::Typed(delivery))
}

pub fn current(
    storage: &mut Storage,
    identity: &str,
) -> Result<Option<BindingEntry>, StorageError> {
    storage.with_binding_transaction(|records| records.entry_by_id(identity))
}

/// Ended is not a permanent ban on this pane. A new independently verified
/// runtime can replace it; the old incarnation or a live shell cannot. Without a
/// replacement, a conclusively gone recorded runtime is settled as Ended: its
/// launch owner may have died before any exit path ran (#6761).
fn recover(
    storage: &mut Storage,
    registry: &RuntimeRegistry,
    entry: &mut BindingEntry,
) -> Result<(), StorageError> {
    let Some(binding) = &entry.binding else {
        return Ok(());
    };
    let deadline = Instant::now() + Duration::from_secs(1);
    let lost = match &binding.session.key {
        Some(key) => {
            let gone =
                observe_runtime_process(&SupervisedProbeRunner, key.incarnation.pid(), deadline)
                    .is_ok_and(|value| value.matches(&key.incarnation) == RuntimeLiveness::Gone);
            if !gone {
                return Ok(());
            }
            Some(key)
        }
        None => None,
    };
    let preferences = storage
        .with_binding_transaction(|records| records.session_preferences(&entry.identity.id))?;
    let replacement = preferences
        .preferred_harness
        .as_ref()
        .and_then(|id| registry.lifecycle(id))
        .and_then(|driver| driver.observe_replacement(binding.pane_pid, deadline))
        .and_then(|process| {
            binding.session.admit(
                ObservedSessionKey {
                    incarnation: process,
                    provider_session: None,
                },
                SessionTransition::Started,
                RuntimeLiveness::Alive,
            )
        });
    let Some(next) =
        replacement.or_else(|| lost.and_then(|key| binding.session.record_runtime_lost(key)))
    else {
        return Ok(());
    };
    let changed = storage.with_binding_transaction(|records| {
        if records.entry_by_id(&entry.identity.id)?.as_ref() != Some(entry) {
            return Ok(false);
        }
        records.set_session_state(&binding.id, &binding.session, &next)
    })?;
    if changed {
        entry.binding.as_mut().expect("verified binding").session = next;
        if let Ok(paths) = crate::config::ConfigPaths::discover() {
            let binding = entry.binding.as_ref().expect("verified binding");
            crate::pane_badge::refresh(
                &paths,
                &Host::for_server(&binding.server),
                binding,
                Instant::now() + Duration::from_secs(1),
            );
        }
    }
    Ok(())
}

/// Probes the identity's binding through the host that runs its server.
pub fn status(storage: &mut Storage, identity: &str) -> Result<Availability, StorageError> {
    let Some(mut entry) = current(storage, identity)? else {
        return Ok(Availability::Offline);
    };
    let Some(host) = entry
        .binding
        .as_ref()
        .map(|binding| Host::for_server(&binding.server))
    else {
        return Ok(Availability::Unbound);
    };
    let mut session = host.session();
    match session.status(&entry) {
        ActionResult::Completed(InterfaceStatus {
            presence: InterfacePresence::Present,
            runtime,
        }) => {
            if runtime == RuntimeState::Ended {
                recover(storage, &RuntimeRegistry::first_party(), &mut entry)?;
            }
            let Some(binding) = entry.binding.as_ref() else {
                return Ok(Availability::Unbound);
            };
            // One fresh supervisor read for a built-in member; other hosts read nothing.
            // Presence stays active on a kept terminal, but delivery must see the end.
            let terminal = crate::host::member_terminal(binding);
            Ok(match session.status(&entry) {
                ActionResult::Completed(InterfaceStatus {
                    presence: InterfacePresence::Present,
                    ..
                }) if terminal
                    .as_ref()
                    .is_some_and(|state| state.ended.is_some() || state.shell) =>
                {
                    Availability::Ended
                }
                ActionResult::Completed(InterfaceStatus {
                    presence: InterfacePresence::Present,
                    runtime: RuntimeState::Ended,
                }) => Availability::Offline,
                ActionResult::Completed(InterfaceStatus {
                    presence: InterfacePresence::Present,
                    ..
                }) => match binding.session.plain_program.clone() {
                    Some(program) => Availability::NotAgent(program),
                    None if terminal.is_some_and(|state| state.paused) => Availability::Paused,
                    None => Availability::Ready,
                },
                _ => Availability::Unavailable,
            })
        }
        ActionResult::Completed(InterfaceStatus {
            presence: InterfacePresence::Gone,
            ..
        }) => Ok(Availability::Offline),
        _ => Ok(Availability::Unavailable),
    }
}

pub fn send(
    storage: &mut Storage,
    identity: &str,
    message: &str,
    delay: Duration,
) -> Result<Attempt, StorageError> {
    send_messages(
        storage,
        identity,
        None,
        Messages::Passthrough(message),
        delay,
    )
}

/// Reserve a receipt window only for an enrolled Pi binding. The driver
/// requires this same deadline before it can submit a correlated request.
pub struct ReceiptWindow {
    harness: HarnessId,
    binding: BindingEntry,
    pub deadline_ms: u64,
}

pub fn receipt_window(
    storage: &mut Storage,
    identity: &str,
) -> Result<Option<ReceiptWindow>, StorageError> {
    let Some(entry) = current(storage, identity)? else {
        return Ok(None);
    };
    if entry.binding.is_none() {
        return Ok(None);
    }
    let Ok(paths) = crate::config::ConfigPaths::discover() else {
        return Ok(None);
    };
    let directory = paths.channel_directory();
    let registry = RuntimeRegistry::first_party();
    Ok(registry.channels().find_map(|(harness, channel)| {
        channel
            .receipt_window(&directory, &entry)
            .map(|duration| ReceiptWindow {
                harness: harness.clone(),
                binding: entry.clone(),
                deadline_ms: crate::request_runtime::wall_time_ms()
                    .saturating_add(duration.as_millis() as u64),
            })
    }))
}

pub fn send_request(
    storage: &mut Storage,
    identity: &str,
    text: &str,
    attempt: &str,
    urgent: bool,
    window: Option<&ReceiptWindow>,
    delay: Duration,
) -> Result<Attempt, StorageError> {
    send_messages(
        storage,
        identity,
        None,
        Messages::Request {
            text,
            attempt,
            urgent,
            window,
        },
        delay,
    )
}

fn send_messages(
    storage: &mut Storage,
    identity: &str,
    expected_binding: Option<&str>,
    messages: Messages<'_>,
    delay: Duration,
) -> Result<Attempt, StorageError> {
    match status(storage, identity)? {
        Availability::Ready => {}
        Availability::Unbound | Availability::Offline => return Ok(Delivery::Offline.into()),
        Availability::Unavailable => return Ok(Delivery::Unavailable.into()),
        Availability::NotAgent(program) => return Ok(Delivery::NotAgent(program).into()),
        Availability::Paused => return Ok(Delivery::MemberPaused.into()),
        Availability::Ended => return Ok(Delivery::MemberEnded.into()),
    }
    let Some(entry) = current(storage, identity)? else {
        return Ok(Delivery::Offline.into());
    };
    let Some(binding) = entry.binding.as_ref() else {
        return Ok(Delivery::Offline.into());
    };
    if expected_binding.is_some_and(|id| id != binding.id) {
        return Ok(Delivery::Unavailable.into());
    }
    let host = Host::for_server(&binding.server);
    let binding_id = binding.id.clone();
    let preferences =
        storage.with_binding_transaction(|records| records.session_preferences(identity))?;
    let mut registry = RuntimeRegistry::first_party();
    let directory = crate::config::ConfigPaths::discover()
        .ok()
        .map(|paths| paths.channel_directory());
    let harness = match route_harness(
        &registry,
        directory.as_deref(),
        &binding_id,
        preferences.preferred_harness,
    ) {
        Ok(harness) => harness,
        Err(fault) => return Ok(Delivery::ChannelUnavailable(fault.into()).into()),
    };
    let requires_channel = if let Messages::Request {
        window: Some(window),
        ..
    } = &messages
    {
        if window.binding != entry || harness.as_ref() != Some(&window.harness) {
            return Ok(Delivery::ChannelUnavailable(ChannelFault::Mismatch.into()).into());
        }
        true
    } else {
        false
    };
    let mut unattributed = Vec::new();
    let mut session = host.session().with_enter_delay(delay);
    let text = messages.rendered();
    let storage = std::cell::RefCell::new(storage);
    // Both closures retain distinct driver outcome classes. The host performs
    // fresh endpoint and runtime verification, including after a NotSent result.
    let result = send_preferred(
        || match harness.as_ref() {
            None => ActionResult::Unsupported,
            Some(id) => messages.registered(&mut registry, id, &entry, &storage),
        },
        || {
            if requires_channel {
                return ActionResult::Failed(SendFailure::Denied(Delivery::ChannelUnavailable(
                    ChannelFault::Inactive.into(),
                )));
            }
            // The baseline paste is the last resort for a session that never opted
            // in. A binding made after the pane's marker was lost has no record
            // under its own ID, so the drivers are asked whether an enrolled launch
            // still lives in this pane before anything is typed into it.
            let pane = PaneAddress {
                server: &binding.server,
                pane_id: &binding.pane_id,
                pane_pid: binding.pane_pid,
            };
            guarded_paste(
                &RuntimeRegistry::first_party(),
                &pane,
                &binding_id,
                directory.as_deref(),
                Instant::now() + PANE_EVIDENCE_BUDGET,
                &mut unattributed,
                || {
                    if !messages.claim_fallback(&storage) {
                        return ActionResult::Failed(SendFailure::Denied(Delivery::Unavailable));
                    }
                    match session.send(&entry, &text) {
                        ActionResult::Unsupported => ActionResult::Unsupported,
                        ActionResult::Completed(value) => ActionResult::Completed(value),
                        ActionResult::Failed(error) => ActionResult::Failed(match error {
                            SendFailure::NotSent(ActionError::Offline) => {
                                SendFailure::NotSent(Delivery::Offline)
                            }
                            SendFailure::NotSent(ActionError::Delivery(error)) => {
                                SendFailure::NotSent(Delivery::Transport(error))
                            }
                            SendFailure::Uncertain(ActionError::Delivery(error)) => {
                                SendFailure::Uncertain(Delivery::Transport(error))
                            }
                            SendFailure::NotSent(_) => SendFailure::NotSent(Delivery::Unavailable),
                            SendFailure::Uncertain(_) => {
                                SendFailure::Uncertain(Delivery::Uncertain)
                            }
                            SendFailure::Denied(_) => SendFailure::Denied(Delivery::Unavailable),
                            SendFailure::AwaitingApproval(_) => {
                                SendFailure::AwaitingApproval(Delivery::AwaitingApproval)
                            }
                        }),
                    }
                },
            )
        },
    );
    let message_started = matches!(
        result,
        ActionResult::Completed(DeliveryAcceptance::MessageStarted)
    );
    let delivery = match result {
        ActionResult::Completed(DeliveryAcceptance::Unacknowledged) => Delivery::Unacknowledged,
        ActionResult::Completed(_) => Delivery::Sent,
        ActionResult::Unsupported => Delivery::Unavailable,
        ActionResult::Failed(
            SendFailure::NotSent(value)
            | SendFailure::Uncertain(value)
            | SendFailure::Denied(value)
            | SendFailure::AwaitingApproval(value),
        ) => value,
    };
    Ok(Attempt {
        delivery,
        message_started,
        unattributed,
    })
}

/// A checklist belongs to the exact admitted binding and runtime incarnation.
/// Reuse ordinary channel/host routing without redirecting a sealed handoff.
pub fn send_digest(
    storage: &mut Storage,
    expected: &BindingEntry,
    message: &str,
    delay: Duration,
) -> Result<Attempt, StorageError> {
    if current(storage, &expected.identity.id)?.as_ref() != Some(expected) {
        return Ok(Delivery::Unavailable.into());
    }
    send_messages(
        storage,
        &expected.identity.id,
        expected.binding.as_ref().map(|b| b.id.as_str()),
        Messages::Digest {
            text: message,
            expected,
        },
        delay,
    )
}

/// Reply batches preserve driver frames while sharing the ordinary fallback.
/// The two send_preferred callbacks run sequentially; RefCell lends storage only
/// for short claims/settlements, and never across a driver or host call.
#[derive(Clone, Copy)]
enum NoticeProgress {
    Unstarted,
    Driver { settled: usize },
    Fallback,
}

struct NoticeAttempt<'a> {
    batch: &'a tmt_core::request::notification::batch::Batch,
    worker: &'a tmt_core::endpoint::ProcessIncarnation,
    notices: &'a [tmt_core::request::notification::batch::Notice],
    host_text: String,
    progress: std::cell::Cell<NoticeProgress>,
    storage_error: std::cell::Cell<Option<StorageError>>,
}

enum Messages<'a> {
    Passthrough(&'a str),
    Request {
        text: &'a str,
        attempt: &'a str,
        urgent: bool,
        window: Option<&'a ReceiptWindow>,
    },
    Digest {
        text: &'a str,
        expected: &'a BindingEntry,
    },
    /// One request or hint. A hint may render differently per transport; an
    /// ordinary send uses the same text for both.
    Single {
        registered: &'a str,
        host: &'a str,
    },
    Notices(&'a NoticeAttempt<'a>),
}

impl Messages<'_> {
    fn rendered(&self) -> std::borrow::Cow<'_, str> {
        match self {
            Self::Passthrough(text) | Self::Request { text, .. } | Self::Digest { text, .. } => {
                std::borrow::Cow::Borrowed(text)
            }
            Self::Single { host, .. } => std::borrow::Cow::Borrowed(host),
            Self::Notices(attempt) => std::borrow::Cow::Borrowed(&attempt.host_text),
        }
    }

    fn registered(
        &self,
        registry: &mut RuntimeRegistry,
        harness: &HarnessId,
        entry: &BindingEntry,
        storage: &std::cell::RefCell<&mut Storage>,
    ) -> Outcome {
        let outcome = |result| match result {
            ActionResult::Unsupported => ActionResult::Unsupported,
            ActionResult::Completed(value) => ActionResult::Completed(value),
            ActionResult::Failed(error) => ActionResult::Failed(runtime_failure(error)),
        };
        let send = |registry: &mut RuntimeRegistry, text: &str| {
            outcome(registry.send_advisory(harness, entry, text))
        };
        let attempt = match self {
            Self::Passthrough(text) => return outcome(registry.send(harness, entry, text)),
            Self::Request {
                text,
                attempt,
                urgent,
                window,
            } => {
                return match registry.send_request(
                    harness,
                    entry,
                    text,
                    attempt,
                    *urgent,
                    window.map(|w| w.deadline_ms),
                ) {
                    ActionResult::Completed(value) => ActionResult::Completed(value),
                    ActionResult::Unsupported => ActionResult::Unsupported,
                    ActionResult::Failed(error) => ActionResult::Failed(runtime_failure(error)),
                };
            }
            Self::Digest { text, expected } => {
                if entry != *expected
                    || current(&mut storage.borrow_mut(), &entry.identity.id)
                        .ok()
                        .flatten()
                        .as_ref()
                        != Some(*expected)
                {
                    return ActionResult::Failed(SendFailure::Denied(Delivery::Unavailable));
                }
                return send(registry, text);
            }
            Self::Single { registered, .. } => return send(registry, registered),
            Self::Notices(attempt) => attempt,
        };
        let mut unacknowledged = false;
        let mut awaiting_approval = false;
        for (index, notice) in attempt.notices.iter().enumerate() {
            let claimed = match storage.borrow_mut().mark_reply_notice_attempted(
                &attempt.batch.id,
                &notice.request_id,
                attempt.worker,
            ) {
                Ok(claimed) => claimed,
                Err(error) => {
                    attempt.storage_error.set(Some(error));
                    false
                }
            };
            if !claimed {
                return ActionResult::Failed(SendFailure::Denied(Delivery::Unavailable));
            }
            attempt
                .progress
                .set(NoticeProgress::Driver { settled: index });
            let outcome = send(registry, &notice.text);
            let state = match outcome {
                ActionResult::Completed(acceptance) => {
                    unacknowledged |= acceptance == DeliveryAcceptance::Unacknowledged;
                    if acceptance == DeliveryAcceptance::Unacknowledged {
                        WakeState::Uncertain
                    } else {
                        WakeState::Sent
                    }
                }
                // A blocked frame is definitely unsent and final for routing, but
                // does not prevent independent later notices from being attempted.
                ActionResult::Failed(SendFailure::AwaitingApproval(_)) => {
                    awaiting_approval = true;
                    WakeState::Unavailable
                }
                // The first frame retains ordinary routing, including NotSent
                // fallback. A later failure must never replay an accepted prefix.
                other if index == 0 => return other,
                ActionResult::Unsupported => WakeState::Unavailable,
                ActionResult::Failed(ref failure) => match failure {
                    SendFailure::NotSent(value)
                    | SendFailure::Uncertain(value)
                    | SendFailure::Denied(value)
                    | SendFailure::AwaitingApproval(value) => value.wake_state(),
                },
            };
            let accepted = matches!(outcome, ActionResult::Completed(_));
            // Claim before IO, settle before advancing: process loss cannot make
            // a known prefix eligible for another send.
            if let Err(error) = storage.borrow_mut().settle_reply_notice_member(
                &attempt.batch.id,
                &notice.request_id,
                state,
            ) {
                attempt.storage_error.set(Some(error));
                return ActionResult::Failed(SendFailure::Denied(Delivery::Uncertain));
            }
            attempt
                .progress
                .set(NoticeProgress::Driver { settled: index + 1 });
            if !accepted
                && !matches!(
                    outcome,
                    ActionResult::Failed(SendFailure::AwaitingApproval(_))
                )
            {
                return match outcome {
                    ActionResult::Unsupported => {
                        ActionResult::Failed(SendFailure::Denied(Delivery::Unavailable))
                    }
                    ActionResult::Failed(SendFailure::NotSent(value)) => {
                        ActionResult::Failed(SendFailure::Denied(value))
                    }
                    ActionResult::Failed(failure) => ActionResult::Failed(failure),
                    ActionResult::Completed(_) => unreachable!("accepted outcomes continue"),
                };
            }
        }
        if awaiting_approval {
            return ActionResult::Failed(SendFailure::AwaitingApproval(Delivery::AwaitingApproval));
        }
        ActionResult::Completed(if unacknowledged {
            DeliveryAcceptance::Unacknowledged
        } else {
            DeliveryAcceptance::Submitted
        })
    }

    fn claim_fallback(&self, storage: &std::cell::RefCell<&mut Storage>) -> bool {
        match self {
            Self::Digest { expected, .. } => {
                current(&mut storage.borrow_mut(), &expected.identity.id)
                    .ok()
                    .flatten()
                    .as_ref()
                    == Some(*expected)
            }
            Self::Single { .. } | Self::Passthrough(_) | Self::Request { .. } => true,
            Self::Notices(attempt) => {
                let claimed = match storage
                    .borrow_mut()
                    .mark_reply_notice_fallback_attempted(&attempt.batch.id, attempt.worker)
                {
                    Ok(claimed) => claimed,
                    Err(error) => {
                        attempt.storage_error.set(Some(error));
                        false
                    }
                };
                if claimed {
                    attempt.progress.set(NoticeProgress::Fallback);
                }
                claimed
            }
        }
    }
}

/// Same fresh route and paste gate as send: drivers receive individual frames,
/// and only the host fallback receives the aligned block. Binding replacement
/// cannot redirect already queued notices to another pane.
pub fn send_reply_notices(
    storage: &mut Storage,
    batch: &tmt_core::request::notification::batch::Batch,
    worker: &tmt_core::endpoint::ProcessIncarnation,
    notices: &[tmt_core::request::notification::batch::Notice],
    delay: Duration,
) -> Result<(), StorageError> {
    // Presentation is derived from retained originator-owned request metadata,
    // not parsed from persisted lines. Old queued notices retain their claims.
    let mut eligible = Vec::with_capacity(notices.len());
    for notice in notices {
        if !crate::digest::hold_notice(
            storage,
            &notice.request_id,
            tmt_core::request::notification::HintKind::Reply,
        )? {
            eligible.push(notice.clone());
        }
    }
    if eligible.is_empty() {
        return storage.finish_reply_notice_batch(&batch.id);
    }
    let (frames, host_text) = notices::reply_batch(storage, &eligible);
    let notices = frames.as_slice();
    let progress = NoticeAttempt {
        batch,
        worker,
        notices,
        host_text,
        progress: std::cell::Cell::new(NoticeProgress::Unstarted),
        storage_error: std::cell::Cell::new(None),
    };
    let attempt = send_messages(
        storage,
        &batch.originator_id,
        Some(&batch.binding_id),
        Messages::Notices(&progress),
        delay,
    )?;
    if let Some(error) = progress.storage_error.take() {
        // Failed-closed routing does not erase a storage fault. The worker keeps
        // its diagnostic, and attempted frames retain their no-replay claim.
        return Err(error);
    }
    let state = attempt.delivery.wake_state();
    match progress.progress.get() {
        NoticeProgress::Fallback => storage.settle_reply_notice_batch(&batch.id, state),
        NoticeProgress::Unstarted => {
            // A route refusal before IO can truthfully settle the whole batch.
            if storage.mark_reply_notice_fallback_attempted(&batch.id, worker)? {
                storage.settle_reply_notice_batch(&batch.id, state)
            } else {
                Ok(())
            }
        }
        NoticeProgress::Driver { settled } => {
            if settled == 0
                && let Some(first) = notices.first()
            {
                storage.settle_reply_notice_member(&batch.id, &first.request_id, state)?;
            }
            // Untouched channel frames remain pending; a later eligible enqueue
            // may resume only after proving this exact worker incarnation Gone.
            storage.finish_reply_notice_batch(&batch.id)
        }
    }
}

type Outcome = ActionResult<DeliveryAcceptance, SendFailure<Delivery>>;

/// The one gate in front of a baseline paste (`send`); the raw-pane `talk` path
/// asks `pane_channel_evidence` directly. Runs `paste` only when no driver has
/// enrollment evidence for the pane; otherwise nothing is typed and the evidence,
/// with the record at fault and the driver's recovery text, becomes the outcome.
/// Records no driver could attribute are added to `unattributed` for the caller to
/// name. A channel directory that cannot be discovered is unknown, never "no
/// enrollment".
fn guarded_paste(
    registry: &RuntimeRegistry,
    pane: &PaneAddress<'_>,
    binding_id: &str,
    directory: Option<&Path>,
    deadline: Instant,
    unattributed: &mut Vec<PathBuf>,
    paste: impl FnOnce() -> Outcome,
) -> Outcome {
    let Some(directory) = directory else {
        return refused(ChannelFault::Unverifiable.into());
    };
    match pane_evidence(registry, pane, Some(binding_id), directory, deadline) {
        Ok(skipped) => {
            unattributed.extend(skipped);
            paste()
        }
        Err(evidence) => refused(evidence),
    }
}

fn refused(evidence: EvidenceError) -> Outcome {
    ActionResult::Failed(SendFailure::Denied(Delivery::ChannelUnavailable(evidence)))
}

/// A runtime driver's failure as a delivery outcome. Its class is kept, so
/// `send_preferred` never falls back after anything but `NotSent`, and a channel
/// that could not carry the request is reported as such rather than as a
/// generic unavailability.
fn runtime_failure(error: SendFailure<RuntimeError>) -> SendFailure<Delivery> {
    let unavailable = |error: RuntimeError| match error {
        RuntimeError::Channel(
            fault @ (ChannelFault::NotReady | ChannelFault::Unreachable | ChannelFault::Stale),
        ) => Delivery::ChannelUnavailable(fault.into()),
        _ => Delivery::Unavailable,
    };
    match error {
        SendFailure::NotSent(error) => SendFailure::NotSent(unavailable(error)),
        SendFailure::Uncertain(_) => SendFailure::Uncertain(Delivery::Uncertain),
        SendFailure::Denied(error) => SendFailure::Denied(unavailable(error)),
        SendFailure::AwaitingApproval(_) => {
            SendFailure::AwaitingApproval(Delivery::AwaitingApproval)
        }
    }
}

/// Time one baseline delivery spends asking the drivers about the pane: directory
/// reads, record reads and a few exact process observations.
const PANE_EVIDENCE_BUDGET: Duration = Duration::from_secs(3);

/// Channel evidence for a pane about to be pasted to, read from the drivers' own
/// enrollment records through the pane address each persisted before its
/// foreground started. It never consults the stored binding: observation deletes
/// the binding of a pane that lost its marker and naming the pane again makes a new
/// one, so "no identity" or "no record under this binding" proves nothing about
/// whether a session in the pane opted in. `Ok` lets the baseline paste through and
/// returns the records no driver could attribute to any pane, for the caller to
/// name; `Err` is terminal: nothing may be pasted.
pub fn pane_channel_evidence(
    pane: &PaneAddress<'_>,
    binding_id: Option<&str>,
    directory: &Path,
) -> Result<Vec<PathBuf>, EvidenceError> {
    pane_evidence(
        &RuntimeRegistry::first_party(),
        pane,
        binding_id,
        directory,
        Instant::now() + PANE_EVIDENCE_BUDGET,
    )
}

fn pane_evidence(
    registry: &RuntimeRegistry,
    pane: &PaneAddress<'_>,
    binding_id: Option<&str>,
    directory: &Path,
    deadline: Instant,
) -> Result<Vec<PathBuf>, EvidenceError> {
    let evidence = registry.enrolled_in_pane(directory, pane, binding_id, deadline)?;
    if evidence.enrolled {
        return Err(ChannelFault::Inactive.into());
    }
    Ok(evidence.skipped)
}

/// The driver that carries a bound identity's delivery. An enrollment on record
/// names its driver before the identity prefers any harness (the preference is
/// written only after the launch is admitted), so it decides the route; the
/// preference only chooses among sessions that never opted in. Evidence that is
/// ambiguous or cannot be read is terminal, and so is a channel directory that
/// cannot be discovered: that is unknown, not proof that nothing is enrolled.
/// Whether `identity`'s current binding has no enrolled channel, so a Digest reaches it as a
/// typed paste that its provider submits as a prompt. Unverifiable reads as enrolled (#6985).
pub(crate) fn pastes_as_prompt(
    storage: &mut Storage,
    identity: &str,
) -> Result<bool, StorageError> {
    let Some(binding) = current(storage, identity)?.and_then(|entry| entry.binding) else {
        return Ok(false);
    };
    let Some(directory) = crate::config::ConfigPaths::discover()
        .ok()
        .map(|paths| paths.channel_directory())
    else {
        return Ok(false);
    };
    Ok(matches!(
        RuntimeRegistry::first_party().enrolled_harness(&directory, &binding.id),
        Ok(None)
    ))
}

fn route_harness(
    registry: &RuntimeRegistry,
    directory: Option<&Path>,
    binding_id: &str,
    preferred: Option<HarnessId>,
) -> Result<Option<HarnessId>, ChannelFault> {
    let directory = directory.ok_or(ChannelFault::Unverifiable)?;
    Ok(registry
        .enrolled_harness(directory, binding_id)?
        .or(preferred))
}

pub fn hint_text(storage: &mut Storage, hint: &OriginatorHint) -> String {
    notices::hint(storage, hint)
}

pub fn notify(storage: &mut Storage, hint: &OriginatorHint) -> Result<WakeState, StorageError> {
    if crate::digest::hold_notice(storage, &hint.request_id, hint.kind)? {
        return Ok(WakeState::Unavailable);
    }
    let (registered, host) = notices::immediate(storage, hint);
    let outcome = match send_messages(
        storage,
        &hint.originator_id,
        None,
        Messages::Single {
            registered: &registered,
            host: &host,
        },
        Duration::from_millis(500),
    ) {
        Ok(attempt) => attempt.delivery.wake_state(),
        Err(_) => WakeState::Unavailable,
    };
    // Failure to settle is an unknown outcome, never a reason to paste again.
    if RequestService::new(storage, crate::request_runtime::wall_time_ms)
        .settle_hint(hint, outcome)
        .is_err()
    {
        return Ok(WakeState::Uncertain);
    }
    Ok(outcome)
}

/// Unavailable process evidence is not proof that a blocking observer died.
/// This preparation is best-effort and cannot reject durable reply acceptance.
pub fn gone_waiter(
    storage: &mut Storage,
    request_id: &str,
) -> Option<tmt_core::request::notification::NotificationPolicy> {
    let Ok(Some(value)) = RequestService::new(&mut *storage, crate::request_runtime::wall_time_ms)
        .notification(request_id)
    else {
        return None;
    };
    let Some(waiter) = &value.policy.waiter else {
        return None;
    };
    if observe_runtime_process(
        &crate::process::UnixCommandRunner,
        waiter.pid(),
        Instant::now() + Duration::from_secs(1),
    )
    .is_ok_and(|observed| observed.matches(waiter) == RuntimeLiveness::Gone)
    {
        return Some(value.policy);
    }
    None
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn an_active_unbound_identity_receives_by_inbox_without_a_host_endpoint() {
        let directory = crate::test_support::TestDirectory::new();
        let mut storage = Storage::open(directory.path.join("state/tmt.db")).unwrap();
        for (name, lifetime) in [
            ("saved", tmt_core::identity::Lifetime::Saved),
            ("temporary", tmt_core::identity::Lifetime::Temporary),
        ] {
            let identity = tmt_core::identity::create_or_resolve(&mut storage, name, lifetime)
                .unwrap()
                .identity;
            assert_eq!(
                status(&mut storage, &identity.id).unwrap(),
                Availability::Unbound
            );
            assert!(matches!(
                send(&mut storage, &identity.id, "queued only", Duration::ZERO)
                    .unwrap()
                    .delivery,
                Delivery::Offline
            ));
        }
        // A missing row is not evidence of an active inbox recipient.
        assert_eq!(
            status(&mut storage, "missing").unwrap(),
            Availability::Offline
        );
        storage.close().unwrap();
    }

    struct Evidence(Result<bool, ChannelFault>);

    impl crate::runtime::channel::RuntimeChannel for Evidence {
        fn preflight(
            &self,
            _: &crate::runtime::RuntimeCommand,
            _: Option<&Path>,
            _: &Path,
            _: Instant,
        ) -> Result<Option<String>, crate::runtime::channel::ChannelError> {
            Ok(None)
        }

        fn enroll(
            &self,
            _: &crate::runtime::channel::ChannelPlan<'_>,
        ) -> Result<
            Box<dyn crate::runtime::channel::ChannelEnrollment>,
            crate::runtime::channel::ChannelError,
        > {
            Err(crate::runtime::channel::ChannelError::Unsupported(
                "This command has no channel support.",
            ))
        }

        fn enrolled(&self, _: &Path, _: &str) -> Result<bool, ChannelFault> {
            self.0
        }

        fn enrolled_in_pane(
            &self,
            _: &Path,
            _: &PaneAddress<'_>,
            _: Option<&str>,
            _: Instant,
        ) -> Result<crate::runtime::channel::PaneEvidence, EvidenceError> {
            Ok(crate::runtime::channel::PaneEvidence::default())
        }
    }

    /// A runtime that claims nothing: the slot a fake channel is attached to on an
    /// otherwise empty registry, so these tests hold whichever first-party drivers
    /// register a channel.
    struct Slot;

    impl Driver for Slot {
        type Target = BindingEntry;
        type Error = RuntimeError;
        type Launch = crate::runtime::RuntimeCommand;
        fn claims(&self, _: &str) -> Option<HarnessId> {
            None
        }
    }

    fn fake_harness() -> HarnessId {
        HarnessId::new("fake-channel").unwrap()
    }

    fn registry_with(channel: Box<dyn crate::runtime::channel::RuntimeChannel>) -> RuntimeRegistry {
        let mut registry = RuntimeRegistry::default();
        registry
            .register(fake_harness(), "fake-channel", 0, Slot)
            .unwrap();
        registry.register_channel(&fake_harness(), channel).unwrap();
        registry
    }

    /// Answers every pane lookup the same way and records the binding it was asked
    /// about.
    struct InPane(
        Result<crate::runtime::channel::PaneEvidence, EvidenceError>,
        std::rc::Rc<std::cell::RefCell<Vec<Option<String>>>>,
    );

    impl crate::runtime::channel::RuntimeChannel for InPane {
        fn preflight(
            &self,
            _: &crate::runtime::RuntimeCommand,
            _: Option<&Path>,
            _: &Path,
            _: Instant,
        ) -> Result<Option<String>, crate::runtime::channel::ChannelError> {
            Ok(None)
        }

        fn enroll(
            &self,
            _: &crate::runtime::channel::ChannelPlan<'_>,
        ) -> Result<
            Box<dyn crate::runtime::channel::ChannelEnrollment>,
            crate::runtime::channel::ChannelError,
        > {
            Err(crate::runtime::channel::ChannelError::Unsupported(
                "This command has no channel support.",
            ))
        }

        fn enrolled(&self, _: &Path, _: &str) -> Result<bool, ChannelFault> {
            Ok(false)
        }

        fn enrolled_in_pane(
            &self,
            _: &Path,
            _: &PaneAddress<'_>,
            binding_id: Option<&str>,
            _: Instant,
        ) -> Result<crate::runtime::channel::PaneEvidence, EvidenceError> {
            self.1.borrow_mut().push(binding_id.map(str::to_owned));
            self.0.clone()
        }
    }

    #[test]
    fn a_pane_is_pasted_to_only_when_no_driver_has_enrollment_evidence_for_it() {
        use crate::runtime::channel::PaneEvidence;
        let server = tmt_core::endpoint::ServerEvidence {
            host: tmt_core::host::HostKind::Tmux,
            server_id: "server".into(),
            socket_path: "/tmp/tmux-test".into(),
            server_pid: 1,
            server_start_time: "start".into(),
        };
        let pane = PaneAddress {
            server: &server,
            pane_id: "%1",
            pane_pid: 4242,
        };
        let evidence = |registry: &RuntimeRegistry| {
            pane_evidence(
                registry,
                &pane,
                None,
                Path::new("/channels"),
                Instant::now() + Duration::from_secs(1),
            )
        };
        // The built-in drivers have no record in a directory that does not exist.
        assert_eq!(evidence(&RuntimeRegistry::first_party()), Ok(vec![]));
        // The answer comes from the drivers' own records, never from a stored
        // binding or the preferred harness: any driver's live or unconfirmed
        // enrollment blocks the paste, unattributable records are only reported,
        // and only "no enrollment" lets it through.
        let unreadable =
            EvidenceError::at(ChannelFault::InvalidRecord, Path::new("/channels/x.json"));
        let skipped = PathBuf::from("/channels/old.json");
        for (answer, expected) in [
            (Ok(PaneEvidence::default()), Ok(vec![])),
            (
                Ok(PaneEvidence {
                    enrolled: false,
                    skipped: vec![skipped.clone()],
                }),
                Ok(vec![skipped.clone()]),
            ),
            (
                Ok(PaneEvidence {
                    enrolled: true,
                    skipped: vec![],
                }),
                Err(EvidenceError::from(ChannelFault::Inactive)),
            ),
            (Err(unreadable.clone()), Err(unreadable.clone())),
        ] {
            let registry = registry_with(Box::new(InPane(answer.clone(), Default::default())));
            assert_eq!(evidence(&registry), expected, "{answer:?}");
        }
    }

    /// The identity path (a name, or a rebound pane) pastes only through
    /// `guarded_paste`: it must keep what the raw-pane path shows the user, the record
    /// and recovery of unknown evidence and the records it skipped.
    #[test]
    fn a_named_identity_is_refused_with_the_drivers_diagnostic_and_a_paste_reports_skipped_records()
    {
        use crate::runtime::channel::PaneEvidence;
        let server = tmt_core::endpoint::ServerEvidence {
            host: tmt_core::host::HostKind::Tmux,
            server_id: "server".into(),
            socket_path: "/tmp/tmux-test".into(),
            server_pid: 1,
            server_start_time: "start".into(),
        };
        let pane = PaneAddress {
            server: &server,
            pane_id: "%1",
            pane_pid: 4242,
        };
        let asked = std::rc::Rc::new(std::cell::RefCell::new(Vec::new()));
        let registry = |answer| registry_with(Box::new(InPane(answer, asked.clone())));
        let deadline = Instant::now() + Duration::from_secs(1);
        let directory = Some(Path::new("/channels"));
        let pasted = std::cell::Cell::new(false);
        let paste = || {
            pasted.set(true);
            ActionResult::Completed(DeliveryAcceptance::Submitted)
        };

        // Unknown evidence: nothing is pasted, and the outcome keeps the record at
        // fault and the driver's recovery text exactly as the driver gave them.
        let unknown = EvidenceError::at(
            ChannelFault::Unverifiable,
            Path::new("/channels/launch.json"),
        )
        .with_detail(
            "Remove it with: rm -- '/channels/launch.json' '/channels/launch.sock'.".into(),
        );
        let mut unattributed = Vec::new();
        let result = send_preferred(
            || ActionResult::Unsupported,
            || {
                guarded_paste(
                    &registry(Err(unknown.clone())),
                    &pane,
                    "binding",
                    directory,
                    deadline,
                    &mut unattributed,
                    || panic!("unknown evidence must not paste"),
                )
            },
        );
        match result {
            ActionResult::Failed(SendFailure::Denied(Delivery::ChannelUnavailable(evidence))) => {
                assert_eq!(evidence, unknown);
                assert!(evidence.message().contains("rm -- '/channels/launch.json'"));
            }
            _ => panic!("unknown evidence must end in a denied channel outcome"),
        }
        assert!(unattributed.is_empty());
        // The lookup was made for this binding's own record as well as its pane.
        assert_eq!(asked.borrow().as_slice(), [Some("binding".to_owned())]);

        // Records no driver could attribute block nothing: the paste happens and
        // they are handed back for the output boundary to name.
        let skipped = vec![PathBuf::from("/channels/old.json")];
        let result = guarded_paste(
            &registry(Ok(PaneEvidence {
                enrolled: false,
                skipped: skipped.clone(),
            })),
            &pane,
            "binding",
            directory,
            deadline,
            &mut unattributed,
            paste,
        );
        assert!(pasted.get() && matches!(result, ActionResult::Completed(_)));
        assert_eq!(unattributed, skipped);

        // An enrollment in the pane, and a channel directory that cannot be found,
        // are terminal too; neither pastes.
        pasted.set(false);
        for (answer, directory) in [
            (
                Ok(PaneEvidence {
                    enrolled: true,
                    skipped: vec![],
                }),
                directory,
            ),
            (Ok(PaneEvidence::default()), None),
        ] {
            let result = guarded_paste(
                &registry(answer),
                &pane,
                "binding",
                directory,
                deadline,
                &mut unattributed,
                paste,
            );
            assert!(matches!(
                result,
                ActionResult::Failed(SendFailure::Denied(Delivery::ChannelUnavailable(_)))
            ));
        }
        assert!(!pasted.get());
    }

    #[test]
    fn an_enrollment_decides_the_route_before_any_harness_preference_exists() {
        let claude = HarnessId::new("claude").unwrap();
        let fake = fake_harness();
        let route = |registry: &RuntimeRegistry,
                     directory: Option<&Path>,
                     preferred: Option<&HarnessId>| {
            route_harness(registry, directory, "binding", preferred.cloned())
        };
        let directory = Some(Path::new("/channels"));
        let enrolled = |answer| registry_with(Box::new(Evidence(answer)));
        // Paused after enroll and before admission: a record exists, no harness is
        // preferred yet (or an older one is), and the record's driver still owns it.
        let registry = enrolled(Ok(true));
        assert_eq!(route(&registry, directory, None), Ok(Some(fake.clone())));
        assert_eq!(
            route(&registry, directory, Some(&claude)),
            Ok(Some(fake.clone()))
        );
        // No enrollment: the preference alone chooses, and none means no driver.
        let registry = enrolled(Ok(false));
        assert_eq!(route(&registry, directory, None), Ok(None));
        assert_eq!(
            route(&registry, directory, Some(&claude)),
            Ok(Some(claude.clone()))
        );
        // Unreadable evidence is terminal whatever is preferred.
        let registry = enrolled(Err(ChannelFault::InvalidRecord));
        for preferred in [None, Some(&claude), Some(&fake)] {
            assert_eq!(
                route(&registry, directory, preferred),
                Err(ChannelFault::InvalidRecord)
            );
        }
        // An undiscoverable channel directory is unknown, not "never enrolled",
        // so it never recreates the baseline route, with or without a preference.
        for preferred in [None, Some(&claude), Some(&fake)] {
            assert_eq!(
                route(&enrolled(Ok(false)), None, preferred),
                Err(ChannelFault::Unverifiable)
            );
        }
    }

    #[test]
    fn an_unacknowledged_channel_write_is_an_uncertain_wake_that_is_never_offline_or_unavailable() {
        assert_eq!(Delivery::Unacknowledged.wake_state(), WakeState::Uncertain);
        assert_eq!(Delivery::Sent.wake_state(), WakeState::Sent);
        assert_eq!(Delivery::Unavailable.wake_state(), WakeState::Unavailable);
        assert_eq!(
            Delivery::ChannelUnavailable(ChannelFault::NotReady.into()).wake_state(),
            WakeState::Unavailable
        );
    }

    /// An opted-in session's channel outcomes must never reach the paste
    /// fallback, whichever way the routing policy is composed.
    #[test]
    fn an_opted_in_channel_that_cannot_carry_the_request_never_falls_back_to_paste() {
        for fault in [
            ChannelFault::NotReady,
            ChannelFault::Unreachable,
            ChannelFault::Stale,
            ChannelFault::Mismatch,
            ChannelFault::InvalidRecord,
            ChannelFault::Unverifiable,
            ChannelFault::Refused,
            ChannelFault::TooLarge,
            ChannelFault::Uncertain,
        ] {
            let result = send_preferred(
                || {
                    ActionResult::Failed(runtime_failure(SendFailure::Denied(
                        RuntimeError::Channel(fault),
                    )))
                },
                || panic!("{fault:?} must not paste"),
            );
            assert!(matches!(
                result,
                ActionResult::Failed(SendFailure::Denied(_))
            ));
        }
        assert!(matches!(
            runtime_failure(SendFailure::Denied(RuntimeError::Channel(
                ChannelFault::NotReady
            ))),
            SendFailure::Denied(Delivery::ChannelUnavailable(evidence)) if evidence.fault == ChannelFault::NotReady
        ));
        assert!(matches!(
            runtime_failure(SendFailure::Denied(RuntimeError::Channel(
                ChannelFault::Refused
            ))),
            SendFailure::Denied(Delivery::Unavailable)
        ));
        assert!(matches!(
            runtime_failure(SendFailure::Uncertain(RuntimeError::Channel(
                ChannelFault::Uncertain
            ))),
            SendFailure::Uncertain(Delivery::Uncertain)
        ));
    }
}

#[cfg(test)]
mod notice_tests;
