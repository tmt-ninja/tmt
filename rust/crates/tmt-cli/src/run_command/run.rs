//! Bound foreground launch and completion retain one owned child and storage lifetime.

use super::{
    LaunchEffect, RunRequest, agent_name,
    channel::{
        HeldLease, enrollment_failure, paste_notice, preflight, verify_claim, verify_plain_fallback,
    },
    diagnostic, observe, observe_admission,
    resume::{ResumeExit, mark_resume_pending, select_command, settle_resume},
    storage_failure,
};
use crate::{
    binding_error::{binding_failure, endpoint_failure},
    output::Failure,
};
use std::time::{Duration, Instant};
use tmt_adapters::{
    config::ConfigPaths,
    drivers::Registry,
    host::{Host, PaneCosmetics},
    process::{
        UnixCommandRunner,
        interactive::InteractiveChild,
        runtime::{ProcessObservation, observe_runtime_process},
    },
    runtime::{
        RuntimeRegistry, StateReconciliation,
        channel::{ChannelPlan, PaneAddress},
        launch_preset::LaunchSettings,
        lifecycle::{NoLifecycle, RuntimeLifecycle},
        provider_config::ProviderConfig,
    },
    setup::start_hook_installed,
    storage::{Storage, StorageError},
};
use tmt_core::{
    binding::{
        self, Binding, BindingRepository,
        session::{ObservedSessionKey, RuntimeLiveness, SessionPreferences},
    },
    driver::HookEvent,
    endpoint::ProcessIncarnation,
    identity::{Identity, IdentityReader},
    names::normalize_name,
    settings::{PaneBadge, Settings},
};

/// The identity a launch selects before anything changes. A resume names its member by display
/// name or identity UUID (Ops hands members off by UUID); both resolve through the one shared
/// selector, and an unknown or retired UUID is `NAME_NOT_FOUND` naming it. Everything after
/// works on the found identity, so a rename in between cannot retarget the launch.
fn selected_identity(
    storage: &mut Storage,
    request: &RunRequest<'_>,
) -> Result<Option<Identity>, Failure> {
    if request.resume.is_some() && tmt_core::dispatch::canonical_id(request.name) {
        return storage
            .resolve_identity(request.name)
            .map_err(storage_failure)?
            .map(Some)
            .ok_or_else(|| crate::output::identity_missing(request.name));
    }
    storage
        .find_identity(&normalize_name(request.name))
        .map_err(storage_failure)
}

fn settings_refused() -> Failure {
    Failure::new(
        "RESUME_SETTINGS_INVALID",
        "--model and --effort need a known agent whose driver can apply them; pass other flags after the command instead. No agent was launched.",
        1,
    )
}

/// Refuses --model/--effort for a command no driver claims, or one whose driver
/// cannot apply them, before any host or member is started (#5564).
pub(super) fn new_launch_settings_admitted(request: &RunRequest<'_>) -> Result<(), Failure> {
    if request.resume.is_some() || *request.options == LaunchSettings::default() {
        return Ok(());
    }
    let registry = RuntimeRegistry::first_party();
    let Some(executable) = request.command.first() else {
        // A bare agent name is the command itself.
        return settings_check(&registry, request.name.as_ref(), request.options);
    };
    settings_check(&registry, executable, request.options)
}

fn settings_check(
    registry: &RuntimeRegistry,
    executable: &std::ffi::OsStr,
    options: &LaunchSettings,
) -> Result<(), Failure> {
    let mut command = tmt_adapters::runtime::RuntimeCommand {
        executable: executable.to_owned(),
        args: Vec::new(),
    };
    let admitted = registry
        .claim(&command.executable)
        .and_then(|harness| registry.lifecycle(&harness))
        .is_some_and(|lifecycle| lifecycle.resume_settings(&mut command, options));
    if admitted {
        Ok(())
    } else {
        Err(settings_refused())
    }
}

#[allow(clippy::too_many_arguments)] // Native owner observation is invocation-local and injectable.
pub(super) fn run_bound(
    storage: &mut Storage,
    paths: &ConfigPaths,
    host: &Host,
    pane: &str,
    request: RunRequest<'_>,
    settings: &Settings,
    provider_config: &ProviderConfig,
    effect: &mut LaunchEffect,
    observe_owner: impl FnOnce() -> Option<ProcessIncarnation>,
) -> Result<u8, Failure> {
    let observer = &mut super::EmptyObserver;
    let RunRequest {
        name,
        options,
        command,
        resume,
        save,
        channel,
    } = request;
    let switching = resume.and_then(|resume| resume.driver);
    let moving = resume.is_some_and(|resume| resume.move_running || resume.driver.is_some());
    let fresh = resume.is_some_and(|resume| resume.fresh);
    // A switch and a fresh start both open their new session with a handoff.
    let handing_off = switching.is_some() || fresh;
    let mut registry = RuntimeRegistry::first_party();
    let existing = selected_identity(storage, &request)?;
    // A UUID operand is shown by the identity's display name from here on.
    let name = match &existing {
        Some(identity) if resume.is_some() && tmt_core::dispatch::canonical_id(name) => {
            identity.name.as_str()
        }
        _ => name,
    };
    if switching.is_some() && existing.is_none() {
        return Err(Failure::new(
            "NAME_NOT_FOUND",
            "The identity to switch does not exist; no agent was stopped or launched.",
            3,
        ));
    }
    if fresh && existing.is_none() {
        return Err(Failure::new(
            "NAME_NOT_FOUND",
            "The identity to start fresh does not exist; no agent was launched.",
            3,
        ));
    }
    if resume.is_some()
        && !moving
        && let Some(identity) = &existing
    {
        super::resume::preflight_attached(storage, &identity.id)?;
    }
    // Only the resume path purges or reconciles, and it reports each change once.
    if resume.is_some() && !moving {
        let registered = registry.harnesses().collect::<Vec<_>>();
        for purged in storage
            .purge_unregistered_sessions(&registered)
            .map_err(storage_failure)?
        {
            diagnostic(&format!(
                "forgot {}'s remembered {} session; that driver is no longer registered.",
                purged.name, purged.harness
            ));
        }
    }
    // A bare registered executable is a convenient fresh launch only when no
    // identity holds that token. Explicit name + command keeps its old meaning.
    let auto_harness = if resume.is_none()
        && tmt_core::driver::ALL
            .iter()
            .any(|driver| driver.executables.contains(&name))
    {
        registry.claim(std::ffi::OsStr::new(name))
    } else {
        None
    };
    if auto_harness.is_some()
        && existing.is_some()
        && (command.is_empty() || command[0].as_encoded_bytes().starts_with(b"-"))
    {
        return Err(Failure::new(
            "RUN_NAME_COLLISION",
            format!(
                "'{name}' is both an identity and a registered command. Use `tmt run {name} {name}` to launch that identity, or `tmt run <new-name> {name}` for a new one."
            ),
            5,
        ));
    }
    let auto_named = auto_harness.is_some() && existing.is_none();
    let generated;
    let unnamed_command;
    let (name, command) = if auto_named {
        generated = tmt_core::identity::automatic_name(auto_harness.as_ref().unwrap().as_str());
        unnamed_command = std::iter::once(std::ffi::OsString::from(name))
            .chain(command.iter().cloned())
            .collect::<Vec<_>>();
        (generated.as_str(), unnamed_command.as_slice())
    } else {
        (name, command)
    };
    if command
        .first()
        .is_some_and(|word| word.as_encoded_bytes().starts_with(b"-"))
    {
        return Err(Failure::new(
            "USAGE_ERROR",
            "The command must not start with '-'. Put TMT options before the name.",
            1,
        ));
    }
    let preferences = storage
        .with_binding_transaction::<_, StorageError>(|records| {
            let Some(identity) = &existing else {
                return Ok(SessionPreferences::default());
            };
            let mut preferences = records.session_preferences(&identity.id)?;
            if resume.is_some() && !moving
                && let Some(StateReconciliation::DiscardedState { harness, version }) =
                    registry.reconcile(&mut preferences)
            {
                records.set_session_preferences(&identity.id, &preferences)?;
                diagnostic(&format!(
                    "discarded {name}'s unreadable {} resume details (version {version}); resuming with the provider's defaults.",
                    harness.as_str()
                ));
            }
            Ok(preferences)
        })
        .map_err(storage_failure)?;
    let selected_preferences = super::switch_driver::selection(&preferences, switching)?;
    // The preset a resume replays decides whose provider tree the session
    // probe may read, so it is read before the selection.
    let preset = match (&existing, &selected_preferences.remembered) {
        (Some(identity), Some(session)) if resume.is_some() => {
            tmt_adapters::runtime::launch_preset::read_for_session(storage, &identity.id, session)
                .map_err(storage_failure)?
        }
        _ => None,
    };
    let mut launch = select_command(
        &mut registry,
        RunRequest {
            name,
            command,
            ..request
        },
        &selected_preferences,
        preset.as_ref(),
        provider_config,
    )?;
    // A fresh start keeps the old session's launcher: a wrapper may own the account.
    let replay = launch
        .resumed
        .as_ref()
        .or(selected_preferences.remembered.as_ref().filter(|_| fresh))
        .and_then(|session| preset.as_ref().filter(|preset| preset.matches(session)));
    let mut environment = replay
        .map(|preset| preset.environment(|key| std::env::var_os(key).is_some()))
        .unwrap_or_default();
    if let Some(session) = &launch.resumed {
        let lifecycle = registry.lifecycle(&session.harness).ok_or_else(|| {
            Failure::new(
                "RESUME_UNSUPPORTED",
                "The session driver is unavailable.",
                1,
            )
        })?;
        let mut settings = replay.map(|p| p.settings()).unwrap_or_default();
        // The resume model a starting hook reported wins over the launch
        // model; the last observed model (`resume.observedModel`) is not replayed.
        if let Some(model) = session
            .state
            .as_ref()
            .and_then(|state| lifecycle.state_model(state))
        {
            settings.model = Some(model);
        }
        // No hook reported a model and no preset is tied to this session: the identity's
        // own launch of the same executable that was never admitted still names the model
        // it was asked for (#6444).
        if settings.model.is_none()
            && replay.is_none()
            && let Some(identity) = &existing
        {
            settings.model = tmt_adapters::runtime::launch_preset::unassociated_model(
                storage,
                &identity.id,
                &launch.command.executable,
            )
            .map_err(storage_failure)?;
        }
        if options.model.is_some() {
            settings.model = options.model.clone();
        }
        if options.effort.is_some() {
            settings.effort = options.effort.clone();
        }
        if !lifecycle.resume_settings(&mut launch.command, &settings) {
            return Err(Failure::new(
                "RESUME_SETTINGS_INVALID",
                "The driver cannot replay the selected launch settings.",
                1,
            ));
        }
        if let Some(preset) = replay {
            launch.command.executable = preset.executable.clone().into();
        } else {
            diagnostic(
                "no launch preset is associated with this session; using its registered driver command.",
            );
        }
    }
    // A resumed wrapper is associated through the admitted session, never its name.
    let claim = launch
        .resumed
        .as_ref()
        .map(|session| session.harness.clone())
        .or_else(|| registry.claim(&launch.command.executable));
    let provider = launch
        .command
        .executable
        .to_str()
        .and_then(tmt_core::driver::descriptor::for_executable);
    let file_command = resume.is_none()
        && provider
            .is_some_and(|provider| provider_config.apply_command(provider, &mut launch.command));
    // A resumed wrapper retains the remembered provider even when its executable
    // is unknown. A fresh switch uses the selected driver's command above.
    let file_environment = claim
        .as_ref()
        .map(|harness| harness.as_str())
        .or_else(|| provider.map(|driver| driver.name))
        .map(|name| provider_config.child_environment(name))
        .unwrap_or_default();
    let file_settings = file_command || !file_environment.is_empty();
    let file_env_changes_child = file_environment
        .iter()
        .any(|(key, value)| std::env::var_os(key).as_ref() != Some(value));
    for (key, value) in file_environment {
        environment.retain(|(existing, _)| existing != &key);
        environment.push((key, value));
    }
    let owner = observe_owner();
    if claim.is_some() && owner.is_none() {
        return Err(Failure::new(
            "RUNTIME_CONFLICT",
            "TMT could not confirm this launch's owner process. No new agent was launched.",
            5,
        )
        .suggestion(
            "Check that this process can be inspected, then rerun the same command.".into(),
        ));
    }
    let lifecycle = claim
        .as_ref()
        .and_then(|harness| registry.lifecycle(harness))
        .unwrap_or(&NoLifecycle);
    if switching.is_some()
        && launch.resumed.is_none()
        && !lifecycle.resume_settings(&mut launch.command, options)
    {
        return Err(Failure::new(
            "RESUME_SETTINGS_INVALID",
            "The driver cannot use the selected launch settings; no new agent was launched.",
            1,
        ));
    }
    if fresh {
        let mut settings = replay.map(|preset| preset.settings()).unwrap_or_default();
        if options.model.is_some() {
            settings.model = options.model.clone();
        }
        if options.effort.is_some() {
            settings.effort = options.effort.clone();
        }
        if !lifecycle.resume_settings(&mut launch.command, &settings) {
            return Err(Failure::new(
                "RESUME_SETTINGS_INVALID",
                "The driver cannot use the selected launch settings; no new agent was launched.",
                1,
            ));
        }
        if let Some(preset) = replay {
            launch.command.executable = preset.executable.clone().into();
        }
    }
    // A new launch of a known agent applies its chosen model and effort through the
    // driver; provider arguments after the agent stay verbatim (#5564).
    if resume.is_none()
        && *options != LaunchSettings::default()
        && (claim.is_none() || !lifecycle.resume_settings(&mut launch.command, options))
    {
        return Err(settings_refused());
    }
    let before_handoff = launch.command.clone();
    if handing_off && !lifecycle.initial_message(&mut launch.command, "TMT driver-switch handoff") {
        return Err(Failure::new(
            "RESUME_UNSUPPORTED",
            "The selected driver cannot accept a handoff as first input; no new agent was launched.",
            1,
        ));
    }
    // Policy is selected once; the driver only advertises its Default choice.
    let remembered_channel = launch
        .resumed
        .as_ref()
        .filter(|session| selected_preferences.preferred_harness.as_ref() == Some(&session.harness))
        .and(selected_preferences.channel);
    let mode = if settings.experimental_channel {
        super::channel::resume_mode(channel, launch.resumed.is_some(), remembered_channel)
    } else {
        crate::invocation::ChannelMode::Disabled
    };
    let remember_channel =
        launch.resumed.is_none() || channel != crate::invocation::ChannelMode::Default;
    let mut channel = preflight(
        &registry,
        mode,
        claim.as_ref(),
        &launch.command,
        paths,
        file_env_changes_child,
    )
    .map_err(|error| {
        if handing_off
            && channel == crate::invocation::ChannelMode::Default
            && mode == crate::invocation::ChannelMode::Required
        {
            error.suggestion(super::switch_driver::channel_retry(request, switching))
        } else {
            channel_preflight_failure(error, channel, mode, name)
        }
    })?;
    if handing_off && channel.channel.is_some() {
        return Err(super::switch_driver::channel_refusal(request, switching));
    }
    host.resolve_servers(storage).map_err(endpoint_failure)?;
    let mut handoff_request = |binding: &Binding| {
        super::switch_driver::request(
            existing.as_ref().expect("existing switch identity"),
            binding,
            paths,
            settings,
        )
    };
    let moved = if moving {
        super::move_session::move_binding(
            storage,
            host,
            paths,
            pane,
            super::move_session::MoveRequest {
                identity: existing
                    .as_ref()
                    .expect("a selected resume has an existing identity"),
                preferences: &preferences,
                lifecycle: preferences
                    .remembered
                    .as_ref()
                    .and_then(|session| registry.lifecycle(&session.harness))
                    .unwrap_or(&NoLifecycle),
                switching: switching.is_some(),
                handoff: if switching.is_some() {
                    Some(&mut handoff_request)
                } else {
                    None
                },
            },
            effect,
        )?
    } else {
        None
    };
    if handing_off {
        if switching.is_some() {
            *effect = if moved.is_some() {
                LaunchEffect::BoundHere
            } else {
                LaunchEffect::OldEnded
            };
        }
        let identity = existing
            .as_ref()
            .expect("a switch or fresh start has an identity");
        let handoff = super::switch_driver::context(storage, paths, identity)?;
        launch.command = before_handoff;
        if !lifecycle.initial_message(&mut launch.command, &handoff) {
            return Err(Failure::new(
                "RESUME_UNSUPPORTED",
                "The driver refused the handoff; no new agent was launched.",
                1,
            ));
        }
        if let Some(session) = preferences.remembered.as_ref()
            && let Some(preset) = tmt_adapters::runtime::launch_preset::read_for_session(
                storage,
                &identity.id,
                session,
            )
            .map_err(storage_failure)?
        {
            tmt_adapters::runtime::launch_preset::retain(storage, &identity.id, &preset)
                .map_err(storage_failure)?;
        }
    }
    let bound = if let Some(bound) = moved {
        Ok(bound)
    } else if resume.is_some()
        && let Some(identity) = &existing
    {
        binding::bind_existing_identity(storage, &mut host.session(), pane, &identity.id, save)
    } else if auto_named {
        binding::bind_auto_identity(storage, &mut host.session(), pane, name, save)
    } else {
        binding::bind_runtime_identity_with_creation(storage, &mut host.session(), pane, name, save)
    }
    .map_err(binding_failure)?;
    if moving {
        *effect = LaunchEffect::BoundHere;
    }
    let binding = bound
        .presence
        .binding
        .as_ref()
        .expect("successful binding has endpoint");
    if command.is_empty()
        && existing
            .as_ref()
            .is_none_or(|identity| identity.id != binding.identity_id)
    {
        return Err(Failure::new(
            "IDENTITY_CONFLICT",
            "The identity changed while selecting its remembered command; no command was launched.",
            5,
        ));
    }
    let can_admit = if let Some(key) = &binding.session.key {
        let observation = observe_runtime_process(
            &UnixCommandRunner,
            key.incarnation.pid(),
            Instant::now() + Duration::from_secs(3),
        );
        let observation = observation.unwrap_or(ProcessObservation::Unknown);
        if matches!(&observation, ProcessObservation::Live(actual) | ProcessObservation::Stopped(actual) if actual == &key.incarnation)
        {
            return Err(Failure::new(
                "RUNTIME_CONFLICT",
                "An agent is still attached to this pane (possibly suspended). Resume it with fg or exit it first.",
                5,
            ));
        }
        if launch.resumed.is_some() {
            super::resume::check_process(name, &binding.pane_id, &key.incarnation, &observation)?;
        }
        if observation.matches(&key.incarnation) == RuntimeLiveness::Unknown {
            let fenced = storage
                .with_binding_transaction::<_, StorageError>(|records| {
                    let Some(current) = records
                        .entry_by_id(&binding.identity_id)?
                        .and_then(|entry| entry.binding)
                        .filter(|current| {
                            current.id == binding.id
                                && current.session.key.as_ref().map(|key| &key.incarnation)
                                    == Some(&key.incarnation)
                                && current.session.launch_owner == binding.session.launch_owner
                        })
                    else {
                        return Ok(false);
                    };
                    if current.session.state == tmt_core::binding::session::RuntimeState::Running {
                        let mut next = current.session.clone();
                        next.state = tmt_core::binding::session::RuntimeState::Unknown;
                        records.set_session_state(&binding.id, &current.session, &next)
                    } else {
                        Ok(true)
                    }
                })
                .map_err(storage_failure)?;
            if !fenced {
                return Err(Failure::new(
                    "RUNTIME_CONFLICT",
                    "The runtime attachment changed before launch; no command was launched.",
                    5,
                ));
            }
            super::warn(
                "automatic delivery is off for this run: TMT can't confirm who owns this pane; retry after this command exits",
                Some(&format!("tmt run {}", crate::output::shell_word(name))),
            );
            false
        } else {
            true
        }
    } else {
        true
    };
    if host
        .update_binding_cosmetics(
            binding,
            PaneCosmetics::Bound {
                identity: &bound.presence.identity,
                badge: settings.pane_badge == PaneBadge::On,
                border_hint: true,
            },
        )
        .is_err()
    {
        diagnostic("identity bound, but its cosmetic badge could not be updated.");
    }
    if let Some(driver) = switching {
        super::switch_driver::activate(storage, binding, &selected_preferences, driver)?;
    }
    let mut hooks_installed = match &launch.resumed {
        Some(session) => Registry::builtin()
            .find(session.harness.as_str())
            .is_some_and(start_hook_installed),
        None => false,
    };
    // Channel enrollment has its own transport readiness; this contract is
    // only for an empty interactive terminal launch.
    let startup_input = channel.channel.is_none() && lifecycle.startup_input(&launch.command);
    let hook_command = match prepare_launch_hooks(
        lifecycle,
        &launch.command,
        binding,
        owner.as_ref(),
        &paths.global_dir,
        startup_input,
        if file_settings { &environment } else { &[] },
    ) {
        Ok(command) => command,
        Err(error) => {
            let reason = if file_settings {
                "provider launch preparation failed".to_owned()
            } else {
                error.to_string().replace(['\r', '\n'], " ")
            };
            diagnostic(&format!(
                "session-only Digest hooks unavailable for this launch: {reason}; continuing with the original command."
            ));
            None
        }
    };
    // Both composed and original commands are real launch attempts. Mark the
    // exact resume pending before either can start.
    if let Some(session) = &launch.resumed {
        mark_resume_pending(storage, &binding.identity_id, session)?;
    }
    hooks_installed |= hook_command.is_some();
    let launch_command = hook_command.as_ref().unwrap_or(&launch.command);
    // Held for the child's whole lifetime. It is retired only for a failed spawn
    // (`never_spawned`) or a wait that returned (`settle_wait`); on every other path
    // out of here it is dropped and the driver's record stays. Declared before the
    // child, so an abandoned child is cleaned up first.
    let mut lease = HeldLease::default();
    if let Some(port) = channel.channel {
        // Loss of binding authority is terminal in every mode.
        verify_claim(storage, binding)?;
        let enrolled = (|| {
            let owner = owner.as_ref().ok_or_else(|| {
                Failure::new(
                    "CHANNEL_UNAVAILABLE",
                    "Could not observe this launch's own process.",
                    1,
                )
            })?;
            let tmt = tmt_adapters::core_executable::selected().map_err(|error| {
                Failure::new(
                    "CHANNEL_UNAVAILABLE",
                    "Could not resolve this executable for the channel server.",
                    1,
                )
                .caused_by(error)
            })?;
            let working_directory = std::env::current_dir().map_err(|error| {
                Failure::new(
                    "CHANNEL_UNAVAILABLE",
                    "Could not read the launch directory.",
                    1,
                )
                .caused_by(error)
            })?;
            port.enroll(&ChannelPlan {
                binding_id: &binding.id,
                identity_id: &binding.identity_id,
                pane: PaneAddress {
                    server: &binding.server,
                    pane_id: &binding.pane_id,
                    pane_pid: binding.pane_pid,
                },
                owner,
                command: launch_command,
                resume_session: launch
                    .resumed
                    .as_ref()
                    .map(|session| &session.provider_session),
                working_directory: &working_directory,
                tmt: &tmt,
                directory: &channel.directory,
            })
            .map_err(enrollment_failure)
        })();
        match enrolled {
            Ok(enrolled) => lease.hold(enrolled),
            Err(error) if mode == crate::invocation::ChannelMode::Default => {
                channel.notice = Some(error.message.to_string());
            }
            Err(error) => return Err(error),
        }
    }
    if let Some(reason) = &channel.notice {
        verify_plain_fallback(&registry, storage, binding, &channel.directory)?;
        diagnostic(&paste_notice(name, reason));
    }
    if auto_named {
        let mut stderr = tmt_cli_style::stream::stderr();
        use std::io::Write;
        let _ = writeln!(
            stderr,
            "tmt: {} name: {name}; name this agent with tmt this <name>",
            if save { "Saved" } else { "Temporary" }
        );
    }
    let mut planned = lease.command(launch_command).clone();
    lifecycle.prepare_launch(
        &mut planned,
        &paths.global_dir,
        launch.resumed.is_some(),
        &environment,
    );
    tmt_adapters::workspace::refresh_server(paths, host, &binding.server);
    let learning = if let (Some(owner), Some(driver)) = (&owner, &claim) {
        let recorded = storage
            .with_binding_transaction(|records| {
                records.begin_launch_observation(
                    binding,
                    owner,
                    driver,
                    tmt_adapters::request_runtime::wall_time_ms(),
                )
            })
            .map_err(storage_failure)?;
        if !recorded {
            return Err(Failure::new(
                "RUNTIME_CONFLICT",
                "The binding changed before launch. No new agent was launched; inspect the member and rerun this command.",
                1,
            ));
        }
        Some(tmt_adapters::runtime::hook_protocol::HookLaunch {
            identity_id: binding.identity_id.clone(),
            binding_id: binding.id.clone(),
            owner_pid: owner.pid(),
            startup_input,
            owner_start: owner.start_identity().into(),
        })
    } else {
        None
    };
    let child_environment = environment
        .iter()
        .cloned()
        .chain(lease.environment().iter().cloned())
        .chain(std::iter::once(("TMT_AGENT".into(), "1".into())))
        .chain(learning.as_ref().map(|launch| {
            (
                crate::session_learning::ENVIRONMENT.into(),
                serde_json::to_string(launch)
                    .expect("bounded launch coordinates serialize")
                    .into(),
            )
        }))
        .collect::<Vec<_>>();
    let rebound = if switching.is_some() {
        launch.resumed.as_ref()
    } else {
        // A fresh start rebinds the old launcher only when it replays one.
        selected_preferences
            .remembered
            .as_ref()
            .filter(|_| fresh && replay.is_some())
    };
    let captured_preset = if let Some(session) = rebound {
        replay.zip(owner.as_ref()).map(|(preset, owner)| {
            // A fresh start ran the preset's own model, not the old session's.
            super::switch_driver::rebound_preset(
                preset,
                binding,
                owner,
                switching.is_some().then_some(session),
                lifecycle,
                options,
            )
        })
    } else {
        (launch.resumed.is_none() && !file_settings)
            .then(|| {
                owner.as_ref().and_then(|owner| {
                    tmt_adapters::runtime::launch_preset::LaunchPreset::capture(
                        &launch.command,
                        &registry,
                        &binding.id,
                        owner,
                        |key| std::env::var(key).ok(),
                    )
                })
            })
            .flatten()
    };
    let mut child =
        InteractiveChild::start_with(&planned.executable, &planned.args, &child_environment)
            .map_err(|error| {
                if let Some(owner)=&owner
                    && let Err(error)=crate::session_learning::finish_launch(storage,&binding.id,owner,
                        Some(tmt_core::binding::session::launch::SessionLearningDiagnostic::new(tmt_core::binding::session::launch::SessionLearningStep::Input, tmt_core::binding::session::launch::SessionLearningReason::SpawnFailed))) {
                        diagnostic(&format!("could not settle this failed launch's session diagnostic: {error}"));
                }
                // No child exists, so nothing ran and the enrollment ends.
                lease.never_spawned();
                if auto_named && bound.created
                    && binding::retire_failed_auto_launch(storage, &mut host.session(), binding).is_err() {
                    diagnostic("could not retire the failed launch's temporary identity; inspect it before retrying.");
                }
                Failure::new("LAUNCH_FAILED", "Could not start the requested command.", 1)
                    .caused_by(error)
            })?;
    *effect = LaunchEffect::Launched;
    if let Some(preset) = &captured_preset {
        if !tmt_adapters::runtime::launch_preset::remember(storage, &binding.identity_id, preset)
            .unwrap_or(false)
        {
            diagnostic("could not record the bounded launch preset; this command keeps running.");
        }
    } else if launch.resumed.is_none() || switching.is_some() {
        // A fresh or explicit switch launch without a record must not reuse an older launcher.
        if tmt_adapters::runtime::launch_preset::clear(storage, &binding.identity_id).is_err() {
            diagnostic("could not clear the previous launch preset; this command keeps running.");
        }
    }
    // The built-in launch receipt has a one-second initial-exit boundary,
    // independent of provider hooks (first-run sign-in has no admitted session).
    // Wait on the owned child, never sleep or redirect its terminal stderr.
    let startup_live = if host.kind() == tmt_core::host::HostKind::pty() {
        match child.startup_exit(Duration::from_secs(1)) {
            Ok(None) => true,
            Ok(Some(_)) => false,
            Err(error) => {
                diagnostic(&format!(
                    "could not confirm initial command liveness: {error}"
                ));
                false
            }
        }
    } else {
        true
    };
    let observation_deadline = Instant::now() + Duration::from_secs(3);
    let owned_evidence = child
        .observe_runtime(observation_deadline)
        .unwrap_or(ProcessObservation::Unknown);
    // The driver may prove a native foreground behind this exact owned launcher.
    // Both observations share one deadline; process control stays with `child`.
    let child_evidence = owner.as_ref().map_or_else(
        || owned_evidence.clone(),
        |owner| {
            lifecycle.observe_foreground(
                &UnixCommandRunner,
                tmt_adapters::runtime::lifecycle::ForegroundLaunch {
                    command: lease.command(launch_command),
                    owner,
                    pane_pid: binding.pane_pid,
                    report_refusal: (std::env::var_os("TMT_NPM_LAUNCH_DEBUG").as_deref()
                        == Some("1".as_ref()))
                    .then_some(diagnostic as fn(&str)),
                },
                &owned_evidence,
                observation_deadline,
            )
        },
    );
    let foreground_is_owned =
        !matches!(owned_evidence, ProcessObservation::Unknown) && child_evidence == owned_evidence;
    let child_incarnation = match &child_evidence {
        ProcessObservation::Live(value)
        | ProcessObservation::Stopped(value)
        | ProcessObservation::UnreapedZombie(value) => Some(value.clone()),
        _ => None,
    };
    let already_exited = matches!(child_evidence, ProcessObservation::UnreapedZombie(_));
    // The driver records the exact foreground before admission; if it cannot, the
    // enrollment stays unconfirmed (never "ended") and the child keeps running.
    if let Some(note) = lease.foreground_started(child_incarnation.as_ref()) {
        diagnostic(&note);
    }
    let admitted = super::admission::admit_foreground(
        storage,
        super::admission::ForegroundAdmission {
            binding,
            owner: owner.as_ref(),
            child: &child_evidence,
            driver: claim.as_ref(),
            resumed: launch.resumed.as_ref(),
            lifecycle,
            preferences: &preferences,
            lease_session: lease.provider_session(),
            channel: remember_channel.then(|| lease.enrolled()),
            can_admit,
            // Plain only when no driver, full or basic, knows the program: a basic agent
            // runs without a driver session but still reads its messages.
            plain: (claim.is_none() && provider.is_none())
                .then(|| {
                    tmt_core::binding::session::plain_program_name(
                        &launch.command.executable.to_string_lossy(),
                    )
                })
                .flatten()
                .filter(|name| tmt_core::driver::descriptor::for_executable(name).is_none()),
        },
    )
    .unwrap_or_else(|error| {
        diagnostic(&format!("could not commit foreground admission: {error}"));
        None
    });
    if admitted.is_none() && startup_live {
        diagnostic(
            "command started, but runtime ownership could not be recorded; automatic delivery is not established.",
        );
    }
    // A start hook can race the foreground admission. Associate its already
    // admitted session only when this exact child/owner still holds the binding.
    if associate_remembered_preset(
        storage,
        binding,
        owner.as_ref(),
        admitted.as_ref(),
        &registry,
    )
    .is_err()
    {
        diagnostic("could not associate this launch preset with its admitted session.");
    }
    let (closed, signal_result) = child.with_deferred_suspend(|| storage.close());
    let storage_closed = closed.is_ok();
    if signal_result.is_err() {
        diagnostic(
            "could not preserve terminal suspension during launch-state close; the command will not be restarted.",
        );
    }
    if !storage_closed {
        diagnostic(
            "could not close launch state before waiting; the command will not be restarted.",
        );
    }
    if let Some((key, tmt_core::binding::session::RuntimeState::Running)) = &admitted
        && storage_closed
        && !already_exited
        && child_incarnation.as_ref() == Some(&key.incarnation)
        && key.provider_session.as_ref() == lease.provider_session()
        && let Some(note) = lease.foreground_admitted(&key.incarnation)
    {
        diagnostic(&note);
    }
    crate::pane_badge::refresh(
        paths,
        host,
        binding,
        Instant::now() + Duration::from_secs(1),
    );
    if startup_live {
        match host.notify_launch_ready(binding) {
            Err(error) => diagnostic(&format!(
                "the agent was launched, but its background readiness receipt failed: {error}"
            )),
            // A built-in member first becomes recoverable here, with its marker committed
            // and ready. This event, not the backstop, creates the built-in store.
            Ok(()) if host.kind() == tmt_core::host::HostKind::pty() => {
                let _ = tmt_adapters::workspace::capture_builtin_event(
                    paths,
                    Instant::now() + tmt_adapters::workspace::CAPTURE_BUDGET,
                );
            }
            Ok(()) => (),
        }
    }
    // Only committed observations reach hooks, with SQLite closed before any
    // subscriber runs. A fast exit emits both events without persisting Running.
    observe_admission(
        observer,
        &binding.id,
        admitted.as_ref().map(|(key, _)| key),
        launch.resumed.is_some(),
        admitted
            .as_ref()
            .is_some_and(|(_, state)| *state == tmt_core::binding::session::RuntimeState::Ended),
    );
    // Only after this exact child was admitted, and outside the wait tick.
    let naming = match (&admitted, &owner, &child_incarnation) {
        (
            Some((key, tmt_core::binding::session::RuntimeState::Running)),
            Some(owner),
            Some(child),
        ) if storage_closed && !already_exited && key.incarnation == *child => {
            agent_name::Naming::start(
                agent_name::Launch {
                    database: paths.database.clone(),
                    identity_id: binding.identity_id.clone(),
                    binding_id: binding.id.clone(),
                    owner: owner.clone(),
                    child: child.clone(),
                },
                binding,
            )
        }
        _ => None,
    };
    let on_degraded = |_: &std::io::Error| {
        diagnostic(
            "signal observation degraded; waiting for the original command without restarting it.",
        )
    };
    let mut sample_debug_ticks = crate::consumption_sample_command::debug_ticks();
    let waited = if storage_closed
        && admitted.is_some()
        && !already_exited
        && let Some(owner) = owner.as_ref()
        && claim.is_some()
    {
        if sample_debug_ticks > 0 {
            diagnostic("sampler wait admitted");
        }
        child.wait_with_ticks(
            Duration::from_millis(tmt_adapters::runtime::sampling::CADENCE_MS),
            || {
                let debug = sample_debug_ticks > 0;
                sample_debug_ticks = sample_debug_ticks.saturating_sub(1);
                crate::consumption_sample_command::tick(
                    &binding.identity_id,
                    &binding.id,
                    owner,
                    debug,
                );
            },
            on_degraded,
        )
    } else {
        if sample_debug_ticks > 0 {
            diagnostic("sampler wait not admitted");
        }
        child.wait(on_degraded)
    };
    // The child has ended and given the terminal back, so a cleanup failure
    // can be said; any other naming outcome is silent.
    if let Some(naming) = naming
        && naming
            .finish(agent_name::FINISH_WITHIN)
            .is_some_and(|outcome| outcome.cleanup_failed)
    {
        diagnostic(
            "could not clean up the process that named this agent; it may still be running.",
        );
    }
    // The enrollment ends with the foreground, and only when its end is confirmed:
    // a wait that failed proves nothing, so that path leaves the enrollment as it is.
    let foreground_ended = waited.is_ok()
        && (foreground_is_owned
            || child_incarnation.as_ref().is_some_and(|runtime| {
                // A reaped launcher is not proof about its native child. Observe the
                // exact native incarnation outside every storage transaction.
                observe_runtime_process(
                    &UnixCommandRunner,
                    runtime.pid(),
                    Instant::now() + Duration::from_secs(1),
                )
                .is_ok_and(|observed| observed.matches(runtime) == RuntimeLiveness::Gone)
            }));
    let waited = if foreground_ended {
        lease.settle_wait(waited)
    } else {
        waited
    };
    let status = waited.map_err(|error| {
        Failure::new(
            "PROCESS_ERROR",
            "Could not finish observing the requested command.",
            1,
        )
        .caused_by(error)
    })?;
    if admitted.is_none()
        && let Some(owner) = &owner
    {
        match Storage::open(&paths.database) {
            Ok(mut state) => {
                if let Err(error) =
                    crate::session_learning::finish_launch(&mut state, &binding.id, owner, None)
                {
                    diagnostic(&format!(
                        "could not settle session-learning state after exit: {error}"
                    ));
                }
                if let Err(error) = state.close() {
                    diagnostic(&format!(
                        "could not close session-learning storage after exit: {error}"
                    ));
                }
            }
            Err(error) => diagnostic(&format!(
                "could not open session-learning storage after exit: {error}"
            )),
        }
    }
    if foreground_ended && let Some(session) = &launch.resumed {
        settle_resume(
            paths,
            name,
            ResumeExit {
                binding,
                owner: owner.as_ref(),
                child: child_incarnation.as_ref(),
            },
            session,
            status,
            hooks_installed,
        );
    }
    if foreground_ended
        && admitted.is_some()
        && !already_exited
        && let (Some(owner), Some(child)) = (&owner, &child_incarnation)
    {
        let recorded = Storage::open(&paths.database).and_then(|mut storage| {
            let recorded = finish(&mut storage, binding, owner, child, lifecycle);
            if storage.close().is_err() {
                diagnostic("could not close final state cleanly; the recorded exit is unchanged.");
            }
            recorded
        });
        match recorded {
            Ok(Finished::Written(key)) => observe(
                observer,
                &HookEvent::SessionEnded {
                    binding_id: &binding.id,
                    key: &key,
                },
            ),
            Ok(Finished::AlreadyEnded) => {}
            Ok(Finished::Disconnected) => {}
            Ok(Finished::Replaced) => diagnostic(
                "command exited, but its final state was not stored because this launch no longer owns the identity's binding; no command was retried.",
            ),
            // A newer tmt migrated the database while this older binary ran,
            // so this binary must not write it; the binding is unchanged.
            Err(error) if error.is_newer_schema() => super::warn(
                "command exited, but a newer tmt upgraded identity storage while it ran, so this exit was not recorded; no command was retried.",
                Some("to continue this pane's remembered session, use the current tmt: tmt resume"),
            ),
            Err(error) => diagnostic(&format!(
                "command exited, but its final state could not be stored: {error}; no command was retried."
            )),
        }
        crate::pane_badge::refresh(
            paths,
            host,
            binding,
            Instant::now() + Duration::from_secs(1),
        );
    }
    Ok(u8::try_from(status).unwrap_or(1))
}

enum Finished {
    Written(ObservedSessionKey),
    AlreadyEnded,
    Disconnected,
    Replaced,
}

fn finish(
    storage: &mut Storage,
    binding: &Binding,
    owner: &ProcessIncarnation,
    child: &ProcessIncarnation,
    lifecycle: &dyn RuntimeLifecycle,
) -> Result<Finished, StorageError> {
    storage.with_binding_transaction(|records| {
        crate::session_learning::finish_records(records, &binding.id, owner, None)?;
        let Some(current) = records
            .entry_by_id(&binding.identity_id)?
            .and_then(|entry| entry.binding)
            .filter(|current| {
                current.id == binding.id && current.session.launch_owner.as_ref() == Some(owner)
            })
        else {
            return Ok(Finished::Replaced);
        };
        if let Some(next) = lifecycle.disconnected(
            &current.session,
            &records.session_preferences(&binding.identity_id)?,
        ) {
            return records
                .set_session_state(&binding.id, &current.session, &next)
                .map(|written| {
                    if written {
                        Finished::Disconnected
                    } else {
                        Finished::Replaced
                    }
                });
        }
        let Some(key) = current
            .session
            .key
            .as_ref()
            .filter(|key| &key.incarnation == child)
        else {
            return Ok(Finished::Replaced);
        };
        if current.session.state == tmt_core::binding::session::RuntimeState::Ended {
            return Ok(Finished::AlreadyEnded);
        }
        if let Some(next) = current
            .session
            .record_launched_exit(key.clone(), owner.clone())
        {
            return records
                .set_session_state(&binding.id, &current.session, &next)
                .map(|written| {
                    if written {
                        Finished::Written(key.clone())
                    } else {
                        Finished::Replaced
                    }
                });
        }
        Ok(Finished::Replaced)
    })
}

/// Inherited channel policy stays required, but the user can explicitly override it.
pub(super) fn channel_preflight_failure(
    error: Failure,
    requested: crate::invocation::ChannelMode,
    effective: crate::invocation::ChannelMode,
    name: &str,
) -> Failure {
    use crate::invocation::ChannelMode;
    if requested == ChannelMode::Default && effective == ChannelMode::Required {
        let name = crate::output::shell_word(name);
        error.suggestion(format!(
            "This session was launched with a message channel; resume without it: tmt resume --no-channel -- {name}"
        ))
    } else {
        error
    }
}

// Source-checked command samples for the printed-command guard.
#[cfg(test)]
pub(crate) const PRINTED_HINTS: &[crate::cli_style_tests::HintSpec] = &[
    crate::cli_style_tests::HintSpec::core(
        "This session was launched with a message channel; resume without it: tmt resume --no-channel -- {name}",
        &[""],
        &[],
    ),
    crate::cli_style_tests::HintSpec::core(
        "'{name}' is both an identity and a registered command. Use `tmt run {name} {name}` to launch that identity, or `tmt run <new-name> {name}` for a new one.",
        &["`", "`"],
        &[],
    ),
    crate::cli_style_tests::HintSpec::core("tmt run {}", &[""], &[]),
    crate::cli_style_tests::HintSpec::core(
        "to continue this pane's remembered session, use the current tmt: tmt resume",
        &[""],
        &[],
    ),
    crate::cli_style_tests::HintSpec::skipped(
        "command exited, but a newer tmt upgraded identity storage while it ran, so this exit was not recorded; no command was retried.",
        "Executable reference in prose, not a command suggestion.",
    ),
    crate::cli_style_tests::HintSpec::core(
        "tmt: {} name: {name}; name this agent with tmt this <name>",
        &[""],
        &[],
    ),
];

/// Provider-owned session settings are composed before enrollment or spawn.
fn prepare_launch_hooks(
    lifecycle: &dyn RuntimeLifecycle,
    command: &tmt_adapters::runtime::RuntimeCommand,
    binding: &Binding,
    owner: Option<&ProcessIncarnation>,
    state_directory: &std::path::Path,
    startup_input: bool,
    environment: &[(std::ffi::OsString, std::ffi::OsString)],
) -> std::io::Result<Option<tmt_adapters::runtime::RuntimeCommand>> {
    let Some(owner) = owner else {
        return Ok(None);
    };
    let environment = tmt_adapters::skill_installation::ProviderEnvironment::capture()?
        .with_child_overrides(environment);
    let tmt = tmt_adapters::core_executable::selected()?;
    let launch = tmt_adapters::runtime::hook_protocol::HookLaunch {
        identity_id: binding.identity_id.clone(),
        binding_id: binding.id.clone(),
        owner_pid: owner.pid(),
        startup_input,
        owner_start: owner.start_identity().to_owned(),
    };
    lifecycle.prepare_launch_hooks(&tmt_adapters::runtime::hook_protocol::LaunchHooks {
        command,
        launch: &launch,
        tmt: &tmt,
        environment: &environment,
        state_directory: Some(state_directory),
    })
}

fn associate_remembered_preset(
    storage: &mut Storage,
    binding: &Binding,
    owner: Option<&ProcessIncarnation>,
    admitted: Option<&(
        tmt_core::binding::session::ObservedSessionKey,
        tmt_core::binding::session::RuntimeState,
    )>,
    registry: &RuntimeRegistry,
) -> Result<(), tmt_adapters::storage::StorageError> {
    let Some(owner) = owner else {
        return Ok(());
    };
    let current = storage
        .with_binding_transaction(|records| records.entry_by_id(&binding.identity_id))?
        .and_then(|entry| entry.binding)
        .filter(|current| current.id == binding.id);
    let Some(current) =
        current.filter(|current| current.session.launch_owner.as_ref() == Some(owner))
    else {
        return Ok(());
    };
    let committed_session = match admitted {
        Some((key, _)) => key.provider_session.as_ref(),
        None => current
            .session
            .key
            .as_ref()
            .and_then(|key| key.provider_session.as_ref()),
    };
    let Some(committed_session) = committed_session else {
        return Ok(());
    };
    let preferences = storage.session_preferences(&binding.identity_id)?;
    if let Some(session) = preferences
        .remembered
        .as_ref()
        .filter(|session| session.provider_session == *committed_session)
    {
        tmt_adapters::runtime::launch_preset::associate(
            storage,
            &binding.identity_id,
            &binding.id,
            owner,
            session,
            registry,
        )?;
    }
    Ok(())
}

#[cfg(test)]
mod tests;
