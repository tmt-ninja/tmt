//! Explicit stop actions. A wait never holds the binding writer.

use super::{
    Recheck, STOP_ALLOWANCE, Source, StopRefusal, request_failed, verify_private_process,
    with_verified_source,
};
use crate::{
    host::{Host, KEY_INPUT_GAP},
    process::{
        UnixCommandRunner,
        runtime::{
            StopRuntimeError, StopSignal, observe_runtime_process, request_runtime_signal,
            wait_for_runtime_exit,
        },
        terminal::foreground,
    },
    runtime::{lifecycle::RuntimeLifecycle, provider_form::FormKey},
    storage::Storage,
};
use std::{
    slice,
    time::{Duration, Instant},
};
use tmt_core::{binding::session::RuntimeLiveness, host::HostKind, request::RequestEndpoint};

const GRACE: Duration = Duration::from_secs(10);
const CHANGED: &str = "The member's ownership changed before the stop action.";

pub(super) fn stop(
    storage: &mut Storage,
    host: &Host,
    source: &Source<'_>,
    lifecycle: &dyn RuntimeLifecycle,
    waiting: impl FnOnce(),
) -> Result<(), StopRefusal> {
    let runner = UnixCommandRunner;
    let mut waiting = Some(waiting);
    let mut notify_waiting = || {
        if let Some(notify) = waiting.take() {
            notify();
        }
    };
    if source.old.server.host == HostKind::Tmux
        && let Some(quit) = lifecycle.graceful_quit()
    {
        let endpoint = RequestEndpoint {
            server: source.old.server.clone(),
            pane_id: source.old.pane_id.clone(),
            pane_pid: source.old.pane_pid,
        };
        let keys = quit
            .escape
            .then_some(FormKey::Escape)
            .into_iter()
            .chain([FormKey::Text(quit.command.into()), FormKey::Enter]);
        for (index, key) in keys.enumerate() {
            if index > 0 {
                std::thread::sleep(KEY_INPUT_GAP);
            }
            let sent = with_verified_source(
                storage,
                host,
                source,
                CHANGED,
                |_, _| Ok(Recheck::Holds),
                |deadline| {
                    let Some(tty) = host
                        .workspace_pane_tty(
                            &endpoint.server.socket_path,
                            &endpoint.pane_id,
                            deadline,
                        )
                        .map_err(StopRefusal::host)?
                    else {
                        return Err(foreground_changed());
                    };
                    if exited(&runner, source, deadline)? {
                        return Ok(false);
                    }
                    verify_private_process(&runner, source, lifecycle, deadline)?;
                    if !foreground(&tty, source.key.incarnation.pid()) || Instant::now() >= deadline
                    {
                        return Err(foreground_changed());
                    }
                    let delivery = host
                        .keys(&endpoint, slice::from_ref(&key))
                        .ok_or_else(foreground_changed)?;
                    delivery.map_err(|error| StopRefusal::new("PROCESS_ERROR", error))?;
                    Ok(true)
                },
            )
            .map_err(|error| at_phase(error, "graceful quit", false))?;
            if !sent {
                return Ok(());
            }
        }
        notify_waiting();
        match wait_for_runtime_exit(&runner, &source.key.incarnation, Instant::now() + GRACE) {
            Ok(()) => return Ok(()),
            Err(StopRuntimeError::TimedOut) => (),
            Err(error) => {
                return Err(at_phase(
                    StopRefusal::process(error, false),
                    "graceful quit",
                    false,
                ));
            }
        }
    }

    for (signal, phase, allowance, term_sent) in [
        (StopSignal::Term, "TERM", GRACE, false),
        (StopSignal::Kill, "KILL", STOP_ALLOWANCE, true),
    ] {
        let requested = with_verified_source(
            storage,
            host,
            source,
            CHANGED,
            |_, _| Ok(Recheck::Holds),
            |deadline| {
                if exited(&runner, source, deadline)? {
                    return Ok(None);
                }
                verify_private_process(&runner, source, lifecycle, deadline)?;
                request_runtime_signal(&runner, &source.key.incarnation, deadline, signal)
                    .map(Some)
                    .map_err(request_failed)
            },
        )
        .map_err(|error| at_phase(error, phase, term_sent))?;
        let Some(requested) = requested else {
            return Ok(());
        };
        notify_waiting();
        match requested.wait_until(Instant::now() + allowance) {
            Ok(()) => return Ok(()),
            Err(StopRuntimeError::TimedOut) if !term_sent => (),
            Err(error) => return Err(at_phase(StopRefusal::process(error, true), phase, true)),
        }
    }
    unreachable!("the final stop phase returns a result")
}

fn exited(
    runner: &UnixCommandRunner,
    source: &Source<'_>,
    deadline: Instant,
) -> Result<bool, StopRefusal> {
    match observe_runtime_process(runner, source.key.incarnation.pid(), deadline)
        .map_err(|error| StopRefusal::process(StopRuntimeError::Command(error), false))?
        .matches(&source.key.incarnation)
    {
        RuntimeLiveness::Gone => Ok(true),
        RuntimeLiveness::Alive => Ok(false),
        RuntimeLiveness::Unknown => Err(StopRefusal::process(StopRuntimeError::Unverified, false)),
    }
}

fn foreground_changed() -> StopRefusal {
    StopRefusal::new(
        "RUNTIME_CONFLICT",
        "The recorded agent could not be proven in the pane foreground.",
    )
}

pub(super) fn at_phase(mut error: StopRefusal, phase: &str, signalled: bool) -> StopRefusal {
    error.reason = format!("Stop {phase} phase: {}", error.reason);
    error.signalled |= signalled;
    error
}
