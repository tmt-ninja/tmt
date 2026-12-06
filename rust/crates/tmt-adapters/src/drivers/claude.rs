//! Claude Code: its descriptor, file locations, runtime and hook wire
//! mapping. Payloads describe observations, never bindings.

pub use crate::runtime::hook_protocol::{
    CONTEXT_LIMIT, HOOK_INPUT_LIMIT, HOOK_TIMEOUT_SECONDS, encode_context,
};
use serde::Deserialize;
mod allowance;
mod caller_session;
pub mod channel;
mod digest;
pub mod forms;
pub mod picker;
mod skills;
use tmt_core::binding::session::{
    BindingSessionState, ObservedSessionKey, ProviderSessionId, RuntimeLiveness, RuntimeState,
    SessionTransition,
};
use tmt_core::endpoint::ProcessIncarnation;

/// `PreToolUse` (for the form tools only) and `PermissionRequest` report the forms Claude
/// waits on (#6424); they never decide a permission.
const ACTIVITY_EVENTS: &[&str] = &[
    "Notification",
    "PostToolUse",
    "PostToolUseFailure",
    "PreToolUse",
    "PermissionRequest",
];

/// An absent `CLAUDE_PID` comes from an older Claude and proves nothing. A
/// present one must parse, so that a malformed value cannot skip the check
/// that it names the observed main provider.
fn hook_runtime_pid(
    value: Option<&std::ffi::OsStr>,
) -> Result<Option<u32>, crate::runtime::lifecycle::LifecycleUnavailable> {
    value
        .map(|value| {
            caller_session::runtime_pid(value)
                .ok_or(crate::runtime::lifecycle::LifecycleUnavailable)
        })
        .transpose()
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct ClaudeObservation {
    pub session: ProviderSessionId,
    /// The model the provider reported for this event, unvalidated.
    pub model: Option<String>,
    /// Documented for a resumed or forked start: the tokens its first request
    /// re-sends, which is the conversation's context usage.
    pub context_tokens: Option<u64>,
    pub transition: SessionTransition,
    pub starting: bool,
    pub startup_ready: bool,
}

impl ClaudeObservation {
    /// Called only with a fresh driver-verified Claude process in the verified
    /// bound pane. The caller commits this proposal using the existing full CAS.
    pub fn propose(
        &self,
        current: &BindingSessionState,
        incarnation: &ProcessIncarnation,
        previous_liveness: RuntimeLiveness,
    ) -> Option<BindingSessionState> {
        let key = ObservedSessionKey {
            incarnation: incarnation.clone(),
            provider_session: Some(self.session.clone()),
        };
        if !self.starting {
            let mut next = current.transition(&key, self.transition, None)?;
            if matches!(
                self.transition,
                SessionTransition::Cleared | SessionTransition::Resumed
            ) {
                // A conversation switch is not a terminal end, but input is
                // not deliverable until its matching start has been observed.
                next.state = RuntimeState::Unknown;
            }
            return Some(next);
        }
        if let Some(previous) = &current.key {
            if previous.incarnation != *incarnation {
                if previous_liveness != RuntimeLiveness::Gone
                    && !(previous_liveness == RuntimeLiveness::Alive
                        && current.last_transition == Some(SessionTransition::Ended))
                {
                    return None;
                }
            } else {
                if current.state == RuntimeState::Ended {
                    return None;
                }
                if current.state == RuntimeState::Unknown
                    && current.last_transition == Some(SessionTransition::Ended)
                {
                    return current.admit(key, self.transition, RuntimeLiveness::Alive);
                }
                // A launch admits its process before the provider identifies
                // the conversation; its first resumed or compacted start names it.
                if previous.provider_session.is_none()
                    && let Some(next) = current.name_launch(key.clone(), self.transition)
                {
                    return Some(next);
                }
                match self.transition {
                    SessionTransition::Compacted => {
                        return current.transition(&key, self.transition, None);
                    }
                    SessionTransition::Cleared | SessionTransition::Resumed
                        if previous.provider_session != key.provider_session =>
                    {
                        // The matching preliminary end records continuation. A
                        // delayed start from an older conversation cannot jump
                        // over a completed newer start with no matching end.
                        // A start that beats its end is held instead (#5703).
                        if current.state == RuntimeState::Running {
                            return current.hold_switch(&key, self.transition);
                        }
                        if current.state != RuntimeState::Unknown
                            || current.last_transition != Some(self.transition)
                        {
                            return None;
                        }
                        return current.transition(
                            previous,
                            self.transition,
                            Some(self.session.clone()),
                        );
                    }
                    SessionTransition::Cleared | SessionTransition::Resumed => {
                        return current.transition(&key, self.transition, None);
                    }
                    _ => {}
                }
            }
        }
        current.admit(key, self.transition, RuntimeLiveness::Alive)
    }
}

#[derive(Deserialize)]
struct Payload {
    hook_event_name: String,
    #[serde(default, deserialize_with = "crate::runtime::hook_protocol::present")]
    prompt_id: bool,
    #[serde(default, deserialize_with = "crate::runtime::hook_protocol::present")]
    agent_id: bool,
    session_id: String,
    /// Documented provider field: the active model slug.
    model: Option<String>,
    source: Option<String>,
    reason: Option<String>,
    /// Read only for a turn end (#519), under the driver's own tree.
    transcript_path: Option<String>,
    /// Documented for a resumed start; any other shape is ignored.
    context_tokens: Option<serde_json::Value>,
    /// A Stop's own copy of the turn's final text: the transcript receives that
    /// record slightly after the hook fires. Any non-string shape is ignored.
    last_assistant_message: Option<serde_json::Value>,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum HookInputError {
    TooLarge,
    Invalid,
    Unsupported,
}

/// Unknown future events fail without a state guess. Additional provider fields
/// are ignored; cwd is never read, and a transcript path only by a turn end.
pub fn decode_hook(bytes: &[u8]) -> Result<ClaudeObservation, HookInputError> {
    if bytes.len() > HOOK_INPUT_LIMIT {
        return Err(HookInputError::TooLarge);
    }
    let payload: Payload = serde_json::from_slice(bytes).map_err(|_| HookInputError::Invalid)?;
    let session =
        ProviderSessionId::new(&payload.session_id).map_err(|_| HookInputError::Invalid)?;
    let (starting, transition) = match payload.hook_event_name.as_str() {
        "SessionStart" => (
            true,
            match payload.source.as_deref() {
                Some("startup") => SessionTransition::Started,
                Some("resume") => SessionTransition::Resumed,
                Some("clear") => SessionTransition::Cleared,
                Some("compact") => SessionTransition::Compacted,
                Some("fork") => SessionTransition::Forked,
                _ => return Err(HookInputError::Unsupported),
            },
        ),
        "SessionEnd" => (
            false,
            match payload.reason.as_deref() {
                Some("clear") => SessionTransition::Cleared,
                Some("resume") => SessionTransition::Resumed,
                Some("logout" | "prompt_input_exit" | "other") => SessionTransition::Ended,
                _ => return Err(HookInputError::Unsupported),
            },
        ),
        _ => return Err(HookInputError::Unsupported),
    };
    let startup_ready = payload.hook_event_name == "SessionStart"
        && matches!(payload.source.as_deref(), Some("startup" | "resume"))
        && !payload.prompt_id
        && !payload.agent_id;
    Ok(ClaudeObservation {
        startup_ready,
        session,
        model: payload.model,
        context_tokens: payload
            .context_tokens
            .as_ref()
            .and_then(serde_json::Value::as_u64),
        transition,
        starting,
    })
}

/// `Stop`: the main agent's turn ended. Subagent stops are not decoded.
pub fn decode_turn(bytes: &[u8]) -> Option<crate::runtime::lifecycle::TurnEnd> {
    if bytes.len() > HOOK_INPUT_LIMIT {
        return None;
    }
    let payload: Payload = serde_json::from_slice(bytes).ok()?;
    (payload.hook_event_name == "Stop").then_some(())?;
    Some(crate::runtime::lifecycle::TurnEnd {
        session: ProviderSessionId::new(&payload.session_id).ok()?,
        transcript: payload.transcript_path.map(Into::into),
        final_text: payload
            .last_assistant_message
            .as_ref()
            .and_then(serde_json::Value::as_str)
            .and_then(tmt_core::responses::FinalText::new),
        interrupted: false,
    })
}

/// The context usage of one transcript line: the last main-conversation
/// assistant message's input, cache-read and cache-creation tokens. The
/// top-level usage is read; per-request `iterations` are not summed again.
/// Sidechain and synthetic messages carry no conversation usage.
pub fn transcript_usage(line: &str) -> Option<u64> {
    let entry: serde_json::Value = serde_json::from_str(line).ok()?;
    if entry.get("type")?.as_str()? != "assistant"
        || entry
            .get("isSidechain")
            .and_then(serde_json::Value::as_bool)
            == Some(true)
    {
        return None;
    }
    let message = entry.get("message")?;
    if message.get("model").and_then(serde_json::Value::as_str) == Some("<synthetic>") {
        return None;
    }
    let usage = message.get("usage")?.as_object()?;
    let cache = |name: &str| match usage.get(name) {
        None => Some(0),
        Some(value) => value.as_u64(),
    };
    usage
        .get("input_tokens")?
        .as_u64()?
        .checked_add(cache("cache_read_input_tokens")?)?
        .checked_add(cache("cache_creation_input_tokens")?)
}

/// Outer Some marks the newest main assistant record even when it has no text:
/// tool-only/thinking turns must not resurrect an older final response.
fn transcript_final_text(
    line: &str,
    session: &str,
) -> Option<Option<tmt_core::responses::FinalText>> {
    let entry: serde_json::Value = serde_json::from_str(line).ok()?;
    if entry.get("type")?.as_str()? != "assistant"
        || entry
            .get("isSidechain")
            .and_then(serde_json::Value::as_bool)
            == Some(true)
    {
        return None;
    }
    let message = entry.get("message")?;
    if message.get("model").and_then(serde_json::Value::as_str) == Some("<synthetic>") {
        return None;
    }
    if entry
        .get("sessionId")
        .and_then(serde_json::Value::as_str)
        .is_some_and(|id| id != session)
    {
        return Some(None);
    }
    let text = || {
        let blocks = message.get("content")?.as_array()?;
        let parts = blocks
            .iter()
            .filter(|block| block.get("type").and_then(serde_json::Value::as_str) == Some("text"))
            .map(|block| block.get("text")?.as_str())
            .collect::<Option<Vec<_>>>()?;
        tmt_core::responses::FinalText::new(&parts.join("\n"))
    };
    Some(text())
}

/// The launcher is selected and validated by setup, retaining its stable symlink
/// rather than canonicalizing it into an immutable release directory.
const NAME: &str = tmt_core::driver::descriptor::CLAUDE.name;

/// Claude has one runtime mode.
pub const MODE_DEFAULT: &str = "default";

pub static DRIVER: super::DriverDefinition = super::DriverDefinition {
    descriptor: &tmt_core::driver::descriptor::CLAUDE,
    identify_caller: None,
    env: &["CLAUDE_CONFIG_DIR"],
    locate,
    runtime: Some(super::Runtime {
        session_env: &["CLAUDECODE", "CLAUDE_CODE_SESSION_ID", "CLAUDE_PID"],
        driver: || Box::new(ClaudeRuntime),
        lifecycle: || Box::new(ClaudeLifecycle),
        channel: Some(|| Box::new(channel::ClaudeChannel)),
    }),
};

fn locate(environment: &crate::skill_installation::ProviderEnvironment) -> super::Locations {
    let root = config_root(environment);
    super::Locations {
        config_dirs: vec![root.clone()],
        skills: root.join("skills"),
        legacy_skills: vec![root.join("commands/team.md")],
        hook_settings: Some(root.join("settings.json")),
    }
}

fn config_root(environment: &crate::skill_installation::ProviderEnvironment) -> std::path::PathBuf {
    environment.var("CLAUDE_CONFIG_DIR").map_or_else(
        || environment.home().join(".claude"),
        |path| environment.resolve(path),
    )
}

struct ClaudeRuntime;

impl tmt_core::driver::Driver for ClaudeRuntime {
    type Target = tmt_core::binding::BindingEntry;
    type Error = crate::runtime::RuntimeError;
    type Launch = crate::runtime::RuntimeCommand;

    fn claims(&self, command: &str) -> Option<tmt_core::binding::session::HarnessId> {
        crate::runtime::claim_named(command, NAME)
    }

    fn maximum_send_duration(&self) -> std::time::Duration {
        channel::MAXIMUM_SEND_DURATION
    }

    /// Only a session with an enrollment for its own launch leaves the tmux path;
    /// see `contracts/claude-channel-v1.md`.
    fn send(
        &mut self,
        target: &Self::Target,
        message: &str,
    ) -> tmt_core::driver::ActionResult<
        tmt_core::driver::DeliveryAcceptance,
        tmt_core::driver::SendFailure<Self::Error>,
    > {
        let directory = crate::config::ConfigPaths::discover()
            .ok()
            .map(|paths| paths.channel_directory());
        channel::send(directory.as_deref(), target, message)
    }

    fn resume(
        &mut self,
        resume: tmt_core::driver::HarnessResume<'_>,
    ) -> tmt_core::driver::ActionResult<Self::Launch, Self::Error> {
        use tmt_core::driver::ActionResult;
        let model = match crate::runtime::first_party_resume(&resume, NAME, &[MODE_DEFAULT]) {
            ActionResult::Completed(model) => model,
            ActionResult::Unsupported => return ActionResult::Unsupported,
            ActionResult::Failed(error) => return ActionResult::Failed(error),
        };
        let mut args = vec!["--resume".into(), resume.session.as_str().into()];
        if let Some(model) = model {
            args.extend(["--model".into(), model.into()]);
        }
        ActionResult::Completed(crate::runtime::RuntimeCommand {
            executable: NAME.into(),
            args,
        })
    }
}

pub struct ClaudeLifecycle;

impl crate::runtime::lifecycle::RuntimeLifecycle for ClaudeLifecycle {
    fn missing_caller_pane_hint(&self) -> Option<&'static str> {
        std::env::var_os("CLAUDE_JOB_DIR").map(|_| {
            "This command may run inside a Claude background session that cannot be tied to a pane. Stop it (`claude agents --json` lists its id and sessionId; then `claude stop <id>`) and resume it in that pane: `tmt run <name> claude --resume <sessionId>`."
        })
    }

    fn startup_input(&self, command: &crate::runtime::RuntimeCommand) -> bool {
        crate::runtime::launch_preset::empty_prompt(
            &command.args,
            &[
                "--session-id",
                "--resume",
                "-r",
                "--model",
                "--effort",
                "--permission-mode",
                "--add-dir",
                "--agent",
            ],
            &[
                "--continue",
                "-c",
                "--dangerously-skip-permissions",
                "--allow-dangerously-skip-permissions",
                "--verbose",
            ],
        )
    }

    fn launch_settings(
        &self,
        args: &[std::ffi::OsString],
    ) -> crate::runtime::launch_preset::LaunchSettings {
        crate::runtime::launch_preset::flags(args, &["--model"], &["--effort"], &[], false)
    }
    fn resume_settings(
        &self,
        command: &mut crate::runtime::RuntimeCommand,
        settings: &crate::runtime::launch_preset::LaunchSettings,
    ) -> bool {
        if !settings.valid() {
            return false;
        }
        // Driver resume already supplies the observed model. Replace it only
        // when the caller or preset has selected a model explicitly.
        if let Some(model) = &settings.model {
            if let Some(index) = command
                .args
                .iter()
                .position(|arg| arg == "--model" || arg == "-m")
            {
                command.args.drain(index..index + 2);
            }
            command.args.extend(["--model".into(), model.into()]);
        }
        if let Some(effort) = &settings.effort {
            command.args.extend(["--effort".into(), effort.into()]);
        }
        true
    }

    fn initial_message(&self, command: &mut crate::runtime::RuntimeCommand, message: &str) -> bool {
        command.args.extend(["--".into(), message.into()]);
        true
    }

    fn caller_session(&self) -> crate::runtime::lifecycle::CallerSessionMarker {
        let session = std::env::var_os("CLAUDE_CODE_SESSION_ID");
        let pid = std::env::var_os("CLAUDE_PID");
        crate::runtime::lifecycle::CallerSessionMarker::classify(
            session.is_some() || pid.is_some(),
            caller_session::coordinates(session.as_deref(), pid.as_deref()),
        )
    }
    fn caller_session_observation(
        &self,
        coordinates: &crate::runtime::lifecycle::CallerSession,
        _environment: &crate::skill_installation::ProviderEnvironment,
        _deadline: std::time::Instant,
    ) -> Result<
        Box<dyn crate::runtime::lifecycle::LifecycleObservation>,
        crate::runtime::lifecycle::CallerSessionRefusal,
    > {
        Ok(Box::new(ClaudeObservation {
            session: coordinates.session.clone(),
            model: None,
            context_tokens: None,

            transition: SessionTransition::Started,
            startup_ready: false,
            starting: true,
        }))
    }
    fn observe_main_caller(
        &self,
        runner: &dyn crate::process::CommandRunner,
        caller: u64,
        pane: u64,
        deadline: std::time::Instant,
    ) -> Option<ProcessIncarnation> {
        crate::runtime::evidence::observe_main_in_pane(&runner, caller, pane, deadline, NAME)
    }

    fn prepare_launch_hooks(
        &self,
        plan: &crate::runtime::hook_protocol::LaunchHooks<'_>,
    ) -> std::io::Result<Option<crate::runtime::RuntimeCommand>> {
        digest::prepare(plan).map(Some)
    }
    fn decode_digest_turn(&self, payload: &[u8]) -> Option<ProviderSessionId> {
        digest::decode(payload)
    }
    fn encode_digest_turn(&self, digest: &str) -> Option<String> {
        digest::encode(digest)
    }
    // Claude Code keeps a hook's `additionalContext` whole up to 10,000 characters, then shows
    // a file path and a 2,000-character preview (read from Claude Code 2.1.332, #6985).
    fn prompt_budget(&self) -> Option<crate::digest::PromptBudget> {
        Some(crate::digest::PromptBudget::Chars(9_000))
    }
    fn encode_hook_notice(&self, message: &str, decision: Option<&str>) -> Option<String> {
        crate::runtime::hook_notices::system_message(message, decision)
    }
    fn reads_state(&self, version: u16) -> bool {
        crate::runtime::driver_state::reads(version)
    }

    fn state_model(&self, state: &tmt_core::binding::session::DriverState) -> Option<String> {
        crate::runtime::driver_state::state_model(state)
    }

    fn state_observed_model(
        &self,
        state: &tmt_core::binding::session::DriverState,
    ) -> Option<crate::runtime::driver_state::ObservedModel> {
        crate::runtime::driver_state::state_observed_model(state)
    }

    fn state_usage(
        &self,
        state: &tmt_core::binding::session::DriverState,
    ) -> Option<crate::runtime::driver_state::Usage> {
        crate::runtime::driver_state::state_usage(state)
    }

    fn decode_activity(
        &self,
        bytes: &[u8],
    ) -> Option<crate::runtime::hook_protocol::ActivityObservation> {
        crate::runtime::hook_protocol::decode_activity(bytes, false)
    }

    fn activity_events(&self) -> &'static [&'static str] {
        ACTIVITY_EVENTS
    }

    fn activity_matcher(&self, event: &str) -> Option<&'static str> {
        (event == "PreToolUse").then_some(crate::runtime::provider_form::CLAUDE_FORM_TOOLS)
    }

    fn decode_form(&self, bytes: &[u8]) -> Option<crate::runtime::provider_form::ProviderForm> {
        crate::runtime::provider_form::decode_claude(bytes)
    }

    fn form_provider_version(&self, process: &ProcessIncarnation) -> Option<String> {
        forms::provider_version(process)
    }

    fn form_keys(
        &self,
        form: &crate::runtime::provider_form::ProviderForm,
        version: &str,
        answer: &crate::runtime::provider_form::FormAnswer,
    ) -> Option<Vec<crate::runtime::provider_form::FormKey>> {
        forms::keys(form, version, answer)
    }

    fn decode_activity_session(&self, payload: &[u8]) -> Option<ProviderSessionId> {
        crate::runtime::hook_protocol::decode_activity_session(payload, false)
    }

    fn activity_state(
        &self,
        observation: &crate::runtime::hook_protocol::ActivityObservation,
        session: &ProviderSessionId,
        process: &ProcessIncarnation,
        previous: Option<&tmt_core::binding::session::DriverState>,
        now_ms: u64,
    ) -> Option<tmt_core::binding::session::DriverState> {
        crate::runtime::driver_state::after_activity(
            previous,
            session,
            process,
            &observation.event,
            observation.model.as_deref(),
            now_ms,
        )
    }

    fn state_activity(
        &self,
        state: &tmt_core::binding::session::DriverState,
    ) -> Option<tmt_core::binding::session::activity::Activity> {
        crate::runtime::driver_state::state_activity(state)
    }

    fn state_consumption(
        &self,
        state: &tmt_core::binding::session::DriverState,
    ) -> Option<crate::runtime::consumption::Consumption> {
        crate::runtime::driver_state::state_consumption(state).map(|state| state.value)
    }

    fn sampled_consumption(
        &self,
        state: &tmt_core::binding::session::DriverState,
        environment: &crate::skill_installation::ProviderEnvironment,
    ) -> Option<crate::runtime::consumption::Consumption> {
        let mut consumption = self.state_consumption(state)?;
        if let Some(limits) = consumption.rate_limits.as_mut() {
            limits.account = allowance::rate_account(environment);
        }
        Some(consumption)
    }

    fn decode_prompt(&self, bytes: &[u8]) -> Option<ProviderSessionId> {
        crate::runtime::hook_protocol::decode_prompt(bytes)
    }

    fn decode_turn(&self, payload: &[u8]) -> Option<crate::runtime::lifecycle::TurnEnd> {
        decode_turn(payload)
    }

    fn consumption_locator(
        &self,
        payload: &[u8],
        environment: &crate::skill_installation::ProviderEnvironment,
    ) -> Option<String> {
        crate::runtime::sampling::locator(
            &config_root(environment).join("projects"),
            &crate::runtime::sampling::payload_path(payload)?,
        )
    }

    fn sampling_turn(
        &self,
        session: &ProviderSessionId,
        locator: Option<&str>,
        environment: &crate::skill_installation::ProviderEnvironment,
        _deadline: std::time::Instant,
    ) -> Option<crate::runtime::lifecycle::TurnEnd> {
        let root = config_root(environment).join("projects");
        if let Some(locator) = locator {
            return crate::runtime::sampling::located(&root, locator, session);
        }
        None
    }

    /// Claude keeps one `<session>.jsonl` per project directory.
    fn session_presence(
        &self,
        session: &ProviderSessionId,
        environment: &crate::skill_installation::ProviderEnvironment,
        deadline: std::time::Instant,
    ) -> crate::runtime::session_presence::SessionPresence {
        let root = config_root(environment).join("projects");
        crate::runtime::session_presence::probe(
            &crate::runtime::session_presence::Layout {
                root: &root,
                depth: 1,
                names: |name, session| name.strip_suffix(".jsonl") == Some(session),
            },
            session,
            deadline,
            crate::runtime::session_presence::PRESENCE_ENTRIES,
        )
    }

    fn turn_state(
        &self,
        turn: &crate::runtime::lifecycle::TurnEnd,
        environment: &crate::skill_installation::ProviderEnvironment,
        previous: Option<&tmt_core::binding::session::DriverState>,
        now_ms: u64,
        deadline: std::time::Instant,
    ) -> Option<tmt_core::binding::session::DriverState> {
        self.turn_observation(turn, environment, previous, now_ms, deadline)
            .state
    }

    fn provider_mod(&self) -> Option<&'static crate::setup::provider_mod::ProviderMod> {
        Some(&allowance::MOD)
    }

    /// Keep the rate-limit windows the first-party Claude mod pushed, for the account of the
    /// environment's Claude root; the reader keeps the newest observation per account.
    fn accept_allowance(
        &self,
        environment: &crate::skill_installation::ProviderEnvironment,
        data_root: &std::path::Path,
        input: &[u8],
        now_ms: u64,
    ) -> std::io::Result<bool> {
        allowance::push(environment, data_root, input, now_ms)
    }

    fn allowance_waiting(
        &self,
        environment: &crate::skill_installation::ProviderEnvironment,
        data_root: &std::path::Path,
    ) -> bool {
        allowance::waiting(environment, data_root)
    }

    fn account_limits(
        &self,
        environment: &crate::skill_installation::ProviderEnvironment,
        now_ms: u64,
    ) -> Vec<crate::runtime::consumption::AccountLimits> {
        allowance::accounts(environment, now_ms)
    }

    fn skill_roots(
        &self,
        environment: &crate::skill_installation::ProviderEnvironment,
        cwd: Option<&std::path::Path>,
    ) -> crate::runtime::skills::SkillRoots {
        skills::roots(&config_root(environment), cwd)
    }

    /// Claude Code keeps no readable model list. These are the aliases and full
    /// names its `--model` accepts, and its `--effort` levels (Claude Code `--help`).
    fn launch_choices(
        &self,
        _environment: &crate::skill_installation::ProviderEnvironment,
    ) -> crate::runtime::launch_choices::LaunchChoices {
        crate::runtime::launch_choices::LaunchChoices::fallback(
            &[
                "fable",
                "opus",
                "sonnet",
                "haiku",
                "claude-fable-5-1",
                "claude-opus-5-5",
                "claude-sonnet-5-5",
                "claude-haiku-5-5",
            ],
            &["low", "medium", "high", "xhigh", "max"],
        )
    }

    fn turn_observation(
        &self,
        turn: &crate::runtime::lifecycle::TurnEnd,
        environment: &crate::skill_installation::ProviderEnvironment,
        previous: Option<&tmt_core::binding::session::DriverState>,
        now_ms: u64,
        deadline: std::time::Instant,
    ) -> crate::runtime::lifecycle::TurnObservation {
        let root = config_root(environment).join("projects");
        let Some(path) = turn.transcript.as_deref() else {
            return crate::runtime::lifecycle::TurnObservation {
                state: None,
                final_text: turn.final_text.clone(),
            };
        };
        let (usage, final_text) =
            crate::runtime::transcript::latest_pair(&root, path, transcript_usage, |line| {
                transcript_final_text(line, turn.session.as_str())
            });
        let usage =
            usage.and_then(|tokens| crate::runtime::driver_state::Usage::new(tokens, None, now_ms));
        let previous_consumption =
            previous.and_then(crate::runtime::driver_state::state_consumption);
        let start = std::time::Instant::now();
        let scan_deadline = start + deadline.saturating_duration_since(start) / 2;
        let consumption = crate::runtime::consumption::claude(
            &root,
            path,
            previous_consumption.as_ref(),
            now_ms,
            scan_deadline,
        )
        .and_then(|mut state| {
            // A read that had no time left, or could not look, observed nothing: the limits
            // already stored stay, also across a baseline that started the counter anew
            // (#5418). Only a read that looked may change them, to none included.
            let limits = if std::time::Instant::now() < deadline {
                allowance::read(environment, now_ms)
            } else {
                None
            }
            .unwrap_or_else(|| {
                previous_consumption
                    .as_ref()
                    .and_then(|previous| previous.value.rate_limits.clone())
            });
            // Driver-state windows use the legacy shape; compare that shape too so reading the
            // same account-store observation does not advance the consumption sequence.
            let mut limits = limits;
            if let Some(limits) = limits.as_mut() {
                for window in &mut limits.windows {
                    window.observed_at_ms = None;
                }
            }
            if state.value.rate_limits != limits {
                state.value.rate_limits = limits;
                // A cache update is new source evidence even without new token
                // records. Keep history continuity without counting tokens twice.
                if previous_consumption
                    .as_ref()
                    .is_some_and(|previous| previous.value.sequence == state.value.sequence)
                {
                    state.value.delta_by_model = Some(Vec::new());
                    state.value.advance(now_ms)?;
                }
            }
            Some(state)
        });
        crate::runtime::lifecycle::TurnObservation {
            state: crate::runtime::driver_state::after_observation(usage, consumption, previous),
            // The hook's own text wins; the transcript may not hold the record yet.
            final_text: turn.final_text.clone().or(final_text.flatten()),
        }
    }

    fn observe_replacement(
        &self,
        pane_pid: u64,
        deadline: std::time::Instant,
    ) -> Option<ProcessIncarnation> {
        crate::runtime::evidence::observe_replacement(
            &crate::process::SupervisedProbeRunner,
            pane_pid,
            deadline,
            NAME,
        )
    }
    fn decode(
        &self,
        payload: &[u8],
    ) -> Option<Box<dyn crate::runtime::lifecycle::LifecycleObservation>> {
        decode_hook(payload).ok().map(|value| Box::new(value) as _)
    }

    fn host_evidence(
        &self,
        _deadline: std::time::Instant,
    ) -> Result<
        crate::runtime::lifecycle::HostEvidence,
        crate::runtime::lifecycle::LifecycleUnavailable,
    > {
        Ok(crate::runtime::lifecycle::HostEvidence::Independent {
            runtime_pid: hook_runtime_pid(std::env::var_os("CLAUDE_PID").as_deref())?,
        })
    }

    fn observe_in_pane(
        &self,
        runner: &dyn crate::process::CommandRunner,
        caller: u64,
        pane: u64,
        deadline: std::time::Instant,
    ) -> Option<ProcessIncarnation> {
        crate::runtime::evidence::observe_main_in_pane(&runner, caller, pane, deadline, NAME)
    }

    fn proves_live_supersession(
        &self,
        runner: &dyn crate::process::CommandRunner,
        caller: u64,
        pane: u64,
        incoming: &ProcessIncarnation,
        recorded: &ProcessIncarnation,
        deadline: std::time::Instant,
    ) -> bool {
        crate::runtime::evidence::live_supersession(
            &runner, caller, pane, incoming, recorded, deadline, NAME,
        )
    }

    fn graceful_quit(&self) -> Option<crate::runtime::lifecycle::GracefulQuit> {
        Some(crate::runtime::lifecycle::GracefulQuit {
            command: "/exit",
            escape: true,
        })
    }

    fn movable_process(
        &self,
        runner: &dyn crate::process::CommandRunner,
        binding: &tmt_core::binding::Binding,
        _preferences: &tmt_core::binding::session::SessionPreferences,
        deadline: std::time::Instant,
    ) -> Option<tmt_core::endpoint::ProcessIncarnation> {
        crate::runtime::evidence::movable_process(
            &runner,
            &binding.session.key.as_ref()?.incarnation,
            binding.pane_pid,
            deadline,
            NAME,
        )
    }

    fn mode(
        &self,
        _: crate::runtime::lifecycle::HostEvidence,
    ) -> Option<tmt_core::binding::session::RuntimeMode> {
        tmt_core::binding::session::RuntimeMode::new(MODE_DEFAULT).ok()
    }
}

impl crate::runtime::lifecycle::LifecycleObservation for ClaudeObservation {
    fn startup_ready(&self) -> bool {
        self.startup_ready
    }
    fn session(&self) -> &ProviderSessionId {
        &self.session
    }
    fn driver_state(
        &self,
        previous: Option<&tmt_core::binding::session::DriverState>,
        now_ms: u64,
    ) -> Option<tmt_core::binding::session::DriverState> {
        if self.transition == SessionTransition::Compacted {
            return crate::runtime::driver_state::after_compaction(
                self.model.as_deref(),
                previous,
                now_ms,
            );
        }
        // Only a continued conversation keeps usage, and only as reported.
        let usage = matches!(
            self.transition,
            SessionTransition::Resumed | SessionTransition::Forked
        )
        .then_some(self.context_tokens)
        .flatten()
        .and_then(|tokens| crate::runtime::driver_state::Usage::new(tokens, None, now_ms));
        crate::runtime::driver_state::after_start(self.model.as_deref(), usage, previous, now_ms)
    }
    fn starting(&self) -> bool {
        self.starting
    }
    fn transition(&self) -> Option<SessionTransition> {
        Some(self.transition)
    }
    fn propose(
        &self,
        current: &BindingSessionState,
        process: &ProcessIncarnation,
        previous: RuntimeLiveness,
        _: crate::runtime::lifecycle::HostEvidence,
        _: bool,
    ) -> Option<BindingSessionState> {
        ClaudeObservation::propose(self, current, process, previous)
    }

    fn propose_superseding(
        &self,
        current: &BindingSessionState,
        process: &ProcessIncarnation,
    ) -> Option<BindingSessionState> {
        if !self.starting || current.key.as_ref()?.incarnation == *process {
            return None;
        }
        current.admit(
            ObservedSessionKey {
                incarnation: process.clone(),
                provider_session: Some(self.session.clone()),
            },
            self.transition,
            RuntimeLiveness::Alive,
        )
    }
}

#[cfg(test)]
mod tests;
