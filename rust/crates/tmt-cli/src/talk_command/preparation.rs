use super::*;
use crate::{identity_context, target};
use tmt_adapters::{reply_receipt::encode_route_receipt, request_runtime::request_ids};
use tmt_core::{
    profile::{ProfileKind, ProfileReader},
    request::{Originator, PreambleReservation, PrepareRequest, RequestRoute},
    retention::{REQUEST_MIN_EXPIRY_MS, checked_deadline},
    settings::PreambleMode,
};

pub(super) fn prepare(
    storage: &mut Storage,
    host: impl FnOnce() -> Result<Host, Failure>,
    input: &Input,
    settings: &Settings,
    interrupt: Option<&Interrupt>,
    data_dir: &std::path::Path,
) -> Result<Prepared, Failure> {
    // Selection must precede recipient reconciliation: Policy A's refusal
    // promises no effects. Explicit senders need no caller evidence.
    let caller = if input.originator.is_none() {
        Some(host()?)
    } else {
        None
    };
    let room = input
        .options
        .room
        .as_deref()
        .map(|selector| crate::room_command::resolve(storage, selector))
        .transpose()?;
    let mut offline = false;
    let mut unbound = false;
    let names_pane =
        tmt_core::identity::addresses_pane(storage, &input.target).map_err(|error| {
            Failure::new("IDENTITY_ERROR", "Could not read recipient identity.", 1).caused_by(error)
        })?;
    let recipient = if !names_pane {
        let identity = match tmt_core::identity::find_by_name(storage, &input.target) {
            Ok(value) => value,
            // Preserve target resolution's existing missing-name boundary.
            Err(tmt_core::identity::IdentityError::InvalidName(_)) => None,
            Err(error) => {
                return Err(Failure::new(
                    "IDENTITY_ERROR",
                    "Could not read recipient identity.",
                    1,
                )
                .caused_by(error));
            }
        };
        if let Some(identity) = identity {
            let availability = crate::delivery::status(storage, &identity.id).map_err(|error| {
                Failure::new(
                    "DELIVERY_PREPARATION_FAILED",
                    "Could not read recipient state.",
                    1,
                )
                .caused_by(error)
            })?;
            // A person's own passthrough text is typed as they wrote it; a request is not.
            if let crate::delivery::Availability::NotAgent(program) = &availability
                && !input.options.passthrough
            {
                return Err(not_agent(&identity.name, program));
            }
            unbound = availability == crate::delivery::Availability::Unbound;
            offline = matches!(
                availability,
                crate::delivery::Availability::Unbound | crate::delivery::Availability::Offline
            );
            Some(identity)
        } else {
            None
        }
    } else {
        None
    };
    let observed = if offline {
        None
    } else {
        Some(target::resolve(storage, &input.target).map_err(|error| {
            if error.code == "NAME_NOT_FOUND"
                && tmt_core::identity::find_by_name(storage, &input.target)
                    .ok()
                    .flatten()
                    .is_some_and(|identity| {
                        identity.lifetime == tmt_core::identity::Lifetime::Saved
                    })
            {
                error.suggestion(
                    "A saved identity without an active pane receives plain `tmt talk <identity> <message>` through its inbox; run the command again.".into(),
                )
            } else {
                error
            }
        })?)
    };
    if let Some(expected) = &input.expected_binding {
        use tmt_core::binding::BindingRepository;
        let matches = storage
            .with_binding_transaction::<_, StorageError>(|records| {
                Ok(records
                    .entry_by_id(&expected.identity_id)?
                    .and_then(|entry| entry.binding)
                    .is_some_and(|current| {
                        current.id == expected.id
                            && current.server == expected.server
                            && current.pane_id == expected.pane_id
                            && current.pane_pid == expected.pane_pid
                            && current.session.key == expected.session.key
                            && current.session.launch_owner == expected.session.launch_owner
                    }))
            })
            .map_err(|error| {
                Failure::new(
                    "IDENTITY_ERROR",
                    "Could not recheck the handoff attachment.",
                    1,
                )
                .caused_by(error)
            })?;
        // The name may have been renamed/reused while resolving it. Pin the
        // resolved recipient as well as the stored attachment before sending.
        let recipient_matches = recipient
            .as_ref()
            .is_some_and(|identity| identity.id == expected.identity_id)
            && observed
                .as_ref()
                .and_then(|value| value.binding.as_ref())
                .is_some_and(|binding| binding.id == expected.id);
        if !matches
            || !recipient_matches
            || input
                .deadline
                .is_some_and(|deadline| Instant::now() >= deadline)
        {
            return Err(Failure::new(
                "IDENTITY_CONFLICT",
                "The handoff attachment changed or its time budget ended; nothing was sent.",
                5,
            ));
        }
    }
    let (originator, sender) = identity_context::optional(
        storage,
        || Ok(caller.expect("implicit sender host acquired before recipient work")),
        input.originator.as_deref(),
    )?
    .map_or((Originator::Unknown, "unknown".to_owned()), |identity| {
        let originator = if input.originator.is_some() {
            Originator::Explicit(identity.id)
        } else {
            Originator::Verified(identity.id)
        };
        (originator, identity.name)
    });
    let (request_id, attempt_id) = request_ids();
    let mut correlation = Correlation {
        data_dir: data_dir.to_path_buf(),
        request_id,
        target: input.target.clone(),
        pane: observed
            .as_ref()
            .map(|value| value.pane.id.clone())
            .unwrap_or_default(),
        identity: recipient
            .clone()
            .or_else(|| observed.as_ref().and_then(|value| value.identity.clone())),
        inbox: offline,
        offline,
        unbound,
        delivery_uncertain: false,
        digest_until_ms: None,
        held_for_person: false,
        passthrough: input.options.passthrough,
    };
    if let Some(room) = &room
        && !correlation
            .identity
            .as_ref()
            .is_some_and(|identity| room.member_ids.contains(&identity.id))
    {
        return Err(correlation.error(
            "ROOM_RECIPIENT_NOT_MEMBER",
            "The direct target must be an identified member of the selected room. No message was sent.",
            1,
        ));
    }
    if let Some(delay) = input.options.delay_seconds {
        let delay = Duration::from_secs_f64(delay);
        if let Some(interrupt) = interrupt {
            interrupt
                .wait_until(Instant::now() + delay)
                .map_err(|error| {
                    Failure::new("ERROR", "Could not wait before delivery.", 1).caused_by(error)
                })?;
        } else {
            std::thread::sleep(delay);
        }
    }
    if interrupt.is_some_and(Interrupt::is_interrupted) {
        return Err(Failure::new(
            "INTERRUPTED",
            "Interrupted before sending; no message was sent.",
            1,
        )
        .suggestion("It is safe to run the command again when ready.".into()));
    }
    if input.options.passthrough {
        passthrough_gate(storage, &correlation, &originator, offline || unbound)?;
    }
    let captured = if input.options.passthrough || offline || unbound {
        None
    } else {
        reply_capture(storage, &correlation)?
    };
    let preamble = if input.options.no_preamble
        || input.options.passthrough
        || settings.preamble_mode == PreambleMode::Disabled
        || settings.preamble_every == 0
    {
        None
    } else if !offline && let Some(identity) = correlation.identity.as_ref() {
        storage
            .find_profile(&identity.id, ProfileKind::Preamble)
            .map_err(|error| {
                Failure::new("PREAMBLE_ERROR", "Could not read recipient preamble.", 1)
                    .caused_by(error)
            })?
            .filter(|profile| !profile.content.is_empty())
            .map(|profile| (identity.id.clone(), profile.content))
    } else {
        None
    };
    if let Some(identity) = &correlation.identity
        && let Err(error) = tmt_adapters::digest::flush_idle(
            storage,
            &identity.id,
            Duration::from_secs_f64(settings.paste_enter_delay_ms / 1000.0),
        )
    {
        // This opportunity belongs to the target's existing backlog. Its own
        // claim/settlement fences must not reject the sender's new request.
        let detail = match error {
            RequestError::Repository(error) => error.to_string(),
            error => error.to_string(),
        };
        let mut output = tmt_cli_style::stream::stderr();
        let terminal = output.terminal();
        let _ = tmt_cli_style::message::warning(
            &mut output,
            terminal,
            &format!(
                "Could not flush Digest checklist for {}: {detail}.",
                identity.id
            ),
            None,
        );
    }
    let route = match (&correlation.identity, &observed) {
        (Some(identity), _) => RequestRoute::Inbox {
            recipient_identity_id: identity.id.clone(),
        },
        (_, Some(observed)) => RequestRoute::Pane(target::refresh(observed)?),
        _ => unreachable!("one route is selected"),
    };
    let timeout_ms = if input.options.detach {
        0
    } else {
        (input.options.timeout_seconds.unwrap_or(settings.timeout) * 1000.0).ceil() as u64
    };
    let budget = timeout_ms + settings.paste_enter_delay_ms.ceil() as u64 + 1000;
    let expires_at_ms = checked_deadline(wall_time_ms(), budget.max(REQUEST_MIN_EXPIRY_MS))
        .ok_or_else(|| {
            correlation.error(
                "CONFIG_ERROR",
                "Request expiry is outside the supported range.",
                1,
            )
        })?;
    let notify_originator = originator.identity_id().is_some() && !input.options.passthrough;
    let wait = !input.options.detach && !input.options.passthrough && (!offline || unbound);
    let request = PrepareRequest {
        room_id: room.map(|room| room.id),
        kind: tmt_core::request::RequestKind::Request,
        origin: tmt_core::request::RequestOrigin::Person,
        request_id: correlation.request_id.clone(),
        message: input.message.clone(),
        route: route.clone(),
        wait,
        expires_at_ms,
        originator,
        recipient_identity_id: correlation
            .identity
            .as_ref()
            .map(|identity| identity.id.clone()),
        preamble: preamble
            .as_ref()
            .map(|(identity_id, _)| PreambleReservation {
                identity_id: identity_id.clone(),
                every: settings.preamble_every,
            }),
    };
    let mut service = RequestService::new(storage, wall_time_ms);
    let delivery = tmt_core::request::digest::DeliveryPolicy {
        urgent: input.options.urgent,
        kind: input.options.digest_kind,
        automatic: true,
        mode: if input.options.passthrough {
            tmt_core::request::digest::DeliveryMode::Passthrough
        } else {
            tmt_core::request::digest::DeliveryMode::Request
        },
    };
    let timeout = input.options.timeout_seconds.unwrap_or(settings.timeout);
    let notification =
        notify_originator.then(|| tmt_core::request::notification::NotificationPolicy {
            deadline_ms: wall_time_ms() + (timeout * 1000.0).ceil() as u64,
            timeout_ms: (timeout * 1000.0).ceil() as u64,
            waiter: None,
        });
    let prepared = service.prepare_delivery(
        request,
        attempt_id.clone(),
        settings.retention_days,
        delivery,
        notification,
    );
    let prepared = prepared.map_err(|error| match error {
        RequestError::RouteRestricted(refusal) => route_restricted(storage, &correlation, &refusal),
        error => correlation.state_error(error, false),
    })?;
    correlation.digest_until_ms = prepared.digest_until_ms;
    correlation.held_for_person = prepared.held_for_person;
    if prepared.digest_until_ms.is_some() || prepared.held_for_person {
        correlation.inbox = true;
        correlation.offline = false;
        correlation.unbound = false;
    }
    let receipt = encode_route_receipt(&correlation.request_id, &attempt_id, &route);
    let message = if prepared.inject_preamble {
        preamble.map_or_else(
            || input.message.clone(),
            |(_, content)| format!("[SYSTEM: {content}]\n\n{}", input.message),
        )
    } else {
        input.message.clone()
    };
    // A passthrough is typed exactly as the person wrote it: no preamble, reply command or
    // receipt, so the agent has no request to answer and nothing to reply to.
    let payload = if input.options.passthrough {
        input.message.clone()
    } else if captured.is_some() {
        // The recipient's driver records its turn's final as the reply (#7126): no reply
        // command or receipt, and the capture binds by exactly this text.
        tmt_adapters::request_frame::captured_request(&message, &sender)
    } else {
        tmt_adapters::request_frame::framed_request(
            &message,
            &sender,
            &correlation.request_id,
            &receipt,
        )
    };
    let wake = !unbound && correlation.identity.is_some();
    Ok(Prepared {
        correlation,
        attempt_id,
        endpoint: match route {
            RequestRoute::Pane(endpoint) => Some(endpoint),
            // This command selects a pane or an inbox above; a remote route has its own path.
            RequestRoute::Inbox { .. } | RequestRoute::Remote { .. } => None,
        },
        payload,
        captured: captured.is_some(),
        previous_request_id: prepared.previous_request_id,
        notify_originator,
        wake,
        wait,
    })
}

// Source-checked command samples for the printed-command guard.
/// Core enforces the person rule again at preparation; this names both rules before
/// anything is stored. The rules and their wording live in `tmt_adapters::passthrough`.
/// The recipient's driver when it captures replies (#7126). Its turn-end hook reports the
/// final the reply is taken from, so without it nothing is stored or typed: the person
/// installs it, TMT never does from here.
fn reply_capture(
    storage: &mut Storage,
    correlation: &Correlation,
) -> Result<Option<String>, Failure> {
    let Some(identity) = &correlation.identity else {
        return Ok(None);
    };
    let driver = storage
        .reply_capturing_driver(&identity.id)
        .map_err(|error| correlation.state_error(RequestError::Repository(error), false))?;
    let Some(driver) = driver else {
        return Ok(None);
    };
    let installed = tmt_adapters::drivers::Registry::builtin()
        .find(&driver)
        .is_some_and(tmt_adapters::setup::stop_hook_installed);
    if installed {
        return Ok(Some(driver));
    }
    Err(correlation
        .error(
            "REPLY_CAPTURE_UNAVAILABLE",
            &format!(
                "{} runs {driver}, whose reply TMT records from its turn-end hook, and that hook is not installed. Nothing was sent.",
                correlation.target
            ),
            1,
        )
        .suggestion(format!("Install it with `tmt setup {driver}`, then send again.")))
}

fn passthrough_gate(
    storage: &mut Storage,
    correlation: &Correlation,
    originator: &Originator,
    no_live_pane: bool,
) -> Result<(), Failure> {
    use tmt_adapters::passthrough::{Can, Reason, gate};
    let person = match originator.identity_id() {
        Some(id) => RequestService::new(storage, wall_time_ms)
            .identity_is_user(id)
            .map_err(|error| correlation.state_error(error, false))?,
        None => false,
    };
    let recipient = if correlation.identity.is_none() || no_live_pane {
        Can::no(Reason::NoPane)
    } else {
        Can::YES
    };
    gate(person, recipient).map_err(|refusal| {
        let failure = correlation.error(refusal.code(), refusal.message(&correlation.target), 1);
        match refusal.suggestion() {
            Some(suggestion) => failure.suggestion(suggestion.into()),
            None => failure,
        }
    })
}

#[cfg(test)]
pub(crate) const PRINTED_HINTS: &[crate::cli_style_tests::HintSpec] = &[
    crate::cli_style_tests::HintSpec::core(
        "A saved identity without an active pane receives plain `tmt talk <identity> <message>` through its inbox; run the command again.",
        &["`"],
        &[],
    ),
    crate::cli_style_tests::HintSpec::core(
        "Ask a lead instead, or a person or lead allows this route once: tmt orch route allow <sender> {}",
        &[""],
        &[],
    ),
    crate::cli_style_tests::HintSpec::core(
        "Install it with `tmt setup {driver}`, then send again.",
        &["`"],
        &[("{driver}", "agy")],
    ),
];

/// `RECIPIENT_NOT_AGENT`: the binding runs a plain program, so nothing is stored or pasted.
pub(super) fn not_agent(name: &str, program: &str) -> Failure {
    Failure::new(
        "RECIPIENT_NOT_AGENT",
        format!(
            "{name} is running a plain program ({program}), not an AI agent; a message pasted there would run as a command. Nothing was sent."
        ),
        1,
    )
    .suggestion(format!(
        "{name} receives messages once an AI agent starts in that terminal; until then use its terminal directly."
    ))
}

/// The sender's sending rule refuses this recipient: nothing was stored. The decision is
/// journaled in its own transaction, after the preparation transaction rolled back.
fn route_restricted(
    storage: &mut Storage,
    correlation: &Correlation,
    refusal: &tmt_core::orchestration::sending::OrchRouteRefusal,
) -> Failure {
    use tmt_core::orchestration::*;
    let journaled = storage.journal_route_refusal(refusal, wall_time_ms());
    let rule = match refusal.sending {
        OrchSending::Leads => "may message only leads",
        OrchSending::Paused => "may not message other agents",
        OrchSending::Anyone => "may message anyone",
    };
    let set_by = match (&refusal.source.kind, &refusal.source.plan_id) {
        (OrchSourceKind::Plan | OrchSourceKind::Member, Some(plan)) => format!(" (plan {plan})"),
        _ => String::new(),
    };
    let mut failure = correlation
        .error(
            "ORCH_ROUTE_RESTRICTED",
            format!(
                "Not sent: the sender {rule} right now{set_by}. Nothing reached {} and nothing was stored.",
                correlation.target
            ),
            5,
        )
        .suggestion(format!(
            "Ask a lead instead, or a person or lead allows this route once: tmt orch route allow <sender> {}",
            correlation.target
        ));
    if journaled.is_err() {
        failure = failure.suggestion(
            "The refusal could not be recorded in the decision log; nothing was sent.".into(),
        );
    }
    failure
}
