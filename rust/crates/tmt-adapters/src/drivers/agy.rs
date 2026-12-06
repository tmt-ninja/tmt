//! Antigravity (`agy`): its descriptor, file locations, runtime and hook wire
//! mapping. Payloads describe observations, never bindings.

pub use crate::runtime::hook_protocol::{CONTEXT_LIMIT, HOOK_INPUT_LIMIT, HOOK_TIMEOUT_SECONDS};
use serde::Deserialize;
use serde_json::json;
use std::path::{Path, PathBuf};
use tmt_core::binding::session::{
    BindingSessionState, ObservedSessionKey, ProviderSessionId, RuntimeLiveness, RuntimeState,
    SessionTransition,
};
use tmt_core::endpoint::ProcessIncarnation;

const NAME: &str = tmt_core::driver::descriptor::AGY.name;

/// Antigravity has one runtime mode.
pub const MODE_DEFAULT: &str = "default";

/// `PreToolUse` and `PostToolUse` (matched to `ask_question` only) report the question form
/// Antigravity waits on and when it closes (#6424); they never decide a permission.
const ACTIVITY_EVENTS: &[&str] = &["PreToolUse", "PostToolUse"];

// Value-taking flags verified against `agy --help` (Antigravity CLI 1.5.9), retaining
// legacy `-r` / `-m` spellings alongside current options.
const VALUE_FLAGS: &[&str] = &[
    "--add-dir",
    "--agent",
    "--conversation",
    "-r",
    "--effort",
    "--input-format",
    "--json-schema",
    "--log-file",
    "--mode",
    "--model",
    "-m",
    "--output-format",
    "--print-timeout",
    "--project",
    "--settings",
];

pub static DRIVER: super::DriverDefinition = super::DriverDefinition {
    descriptor: &tmt_core::driver::descriptor::AGY,
    identify_caller: None,
    env: &["ANTIGRAVITY_APP_DATA_DIR"],
    locate,
    runtime: Some(super::Runtime {
        session_env: &["ANTIGRAVITY_AGENT", "ANTIGRAVITY_CONVERSATION_ID"],
        driver: || Box::new(AgyRuntime),
        lifecycle: || Box::new(AgyLifecycle),
        channel: None,
    }),
};

fn config_root(environment: &crate::skill_installation::ProviderEnvironment) -> PathBuf {
    environment.home().join(".gemini/config")
}

fn app_data_dir(environment: &crate::skill_installation::ProviderEnvironment) -> PathBuf {
    environment.var("ANTIGRAVITY_APP_DATA_DIR").map_or_else(
        || environment.home().join(".gemini/antigravity-cli"),
        |path| environment.resolve(path),
    )
}

fn brain_root(environment: &crate::skill_installation::ProviderEnvironment) -> PathBuf {
    app_data_dir(environment).join("brain")
}

fn transcript_relative_path(session: &str) -> PathBuf {
    Path::new(session).join(".system_generated/logs/transcript.jsonl")
}

fn locate(environment: &crate::skill_installation::ProviderEnvironment) -> super::Locations {
    let config = config_root(environment);
    let mut config_dirs = vec![config.clone()];
    if environment.var("ANTIGRAVITY_APP_DATA_DIR").is_some() {
        let app_data = app_data_dir(environment);
        if !config_dirs.contains(&app_data) {
            config_dirs.push(app_data);
        }
    }
    super::Locations {
        skills: config.join("skills"),
        config_dirs,
        legacy_skills: Vec::new(),
        hook_settings: Some(config.join("hooks.json")),
    }
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct AgyObservation {
    pub session: ProviderSessionId,
    /// The model the provider reported for this event, when concrete.
    pub model: Option<String>,
    pub transition: SessionTransition,
    pub starting: bool,
}

impl AgyObservation {
    /// Called only with a fresh driver-verified `agy` process in the verified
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
    #[serde(rename = "conversationId")]
    conversation_id: String,
    #[serde(default, rename = "modelName")]
    model_name: Option<serde_json::Value>,
    #[serde(default, rename = "transcriptPath")]
    transcript_path: Option<String>,
    #[serde(default, rename = "transcript_path")]
    legacy_transcript_path: Option<String>,
    #[serde(default, rename = "lastUserInput")]
    last_user_input: Option<String>,
    #[serde(default, rename = "parentConversationId")]
    parent_conversation_id: Option<String>,
    #[serde(default, rename = "isBattleMode")]
    is_battle_mode: bool,
    #[serde(default, rename = "invocationNum")]
    invocation_num: Option<u64>,
    #[serde(default, rename = "terminationReason")]
    termination_reason: Option<String>,
    #[serde(default, rename = "finalModelOutput")]
    final_model_output: Option<serde_json::Value>,
    #[serde(default, rename = "toolCall", deserialize_with = "present")]
    tool_call: bool,
    #[serde(default, rename = "modelOutput", deserialize_with = "present")]
    model_output: bool,
    #[serde(default, rename = "modelThinking", deserialize_with = "present")]
    model_thinking: bool,
    #[serde(default, rename = "executionNum", deserialize_with = "present")]
    execution_num: bool,
    #[serde(default, rename = "hookEventName")]
    hook_event_name: Option<String>,
    #[serde(default, rename = "fullyIdle")]
    fully_idle: Option<bool>,
    #[serde(default, rename = "continuationActive")]
    continuation_active: Option<serde_json::Value>,
}

fn present<'de, D: serde::Deserializer<'de>>(deserializer: D) -> Result<bool, D::Error> {
    serde::de::Deserialize::deserialize(deserializer).map(|_: serde::de::IgnoredAny| true)
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum HookInputError {
    TooLarge,
    Invalid,
    Unsupported,
}

fn parse_main_payload(bytes: &[u8]) -> Result<(Payload, ProviderSessionId), HookInputError> {
    if bytes.len() > HOOK_INPUT_LIMIT {
        return Err(HookInputError::TooLarge);
    }
    let payload: Payload = serde_json::from_slice(bytes).map_err(|_| HookInputError::Invalid)?;
    let session =
        ProviderSessionId::new(&payload.conversation_id).map_err(|_| HookInputError::Invalid)?;
    if payload.is_battle_mode
        || payload
            .parent_conversation_id
            .as_deref()
            .is_some_and(|parent| !parent.is_empty())
    {
        return Err(HookInputError::Unsupported);
    }
    Ok((payload, session))
}

fn concrete_model(value: Option<&serde_json::Value>) -> Option<String> {
    let raw = value.and_then(serde_json::Value::as_str)?.trim();
    if raw.is_empty() || raw.eq_ignore_ascii_case("auto") {
        return None;
    }
    if crate::runtime::driver_state::valid_model(raw) {
        return Some(raw.to_owned());
    }
    // Provider display labels are not arbitrary text: normalize only their
    // known family labels and punctuation, preserving already concrete slugs.
    let family = raw.split_once(' ')?.0;
    if !(family.eq_ignore_ascii_case("Gemini") || family.eq_ignore_ascii_case("Claude"))
        || !raw
            .bytes()
            .all(|byte| byte.is_ascii_alphanumeric() || b" ._()-".contains(&byte))
    {
        return None;
    }
    let model = raw
        .split([' ', '(', ')'])
        .filter(|word| !word.is_empty())
        .map(str::to_ascii_lowercase)
        .collect::<Vec<_>>()
        .join("-");
    crate::runtime::driver_state::valid_model(&model).then_some(model)
}

impl Payload {
    fn is_session_start(&self) -> bool {
        self.hook_event_name
            .as_deref()
            .is_none_or(|name| name == "SessionStart")
            && self.invocation_num.is_none()
            && !self.tool_call
            && !self.model_output
            && !self.model_thinking
            && self.termination_reason.is_none()
            && !self.execution_num
            && self.fully_idle.is_none()
    }

    fn pre_invocation_num(&self) -> Option<u64> {
        if self
            .hook_event_name
            .as_deref()
            .is_some_and(|name| name != "PreInvocation")
        {
            return None;
        }
        let num = self.invocation_num?;
        (num >= 1
            && !self.tool_call
            && !self.model_output
            && !self.model_thinking
            && self.termination_reason.is_none()
            && !self.execution_num
            && self.fully_idle.is_none())
        .then_some(num)
    }

    fn is_stop(&self) -> bool {
        if self
            .hook_event_name
            .as_deref()
            .is_some_and(|name| name != "Stop")
        {
            return false;
        }
        (self.termination_reason.is_some() || self.execution_num || self.fully_idle.is_some())
            && self.invocation_num.is_none()
            && !self.tool_call
            && !self.model_output
            && !self.model_thinking
    }

    fn is_continuation_active(&self) -> bool {
        self.continuation_active
            .as_ref()
            .and_then(serde_json::Value::as_bool)
            == Some(true)
    }
}

/// Decode `SessionStart` (or first-invocation `PreInvocation` for resumed sessions).
pub fn decode_hook(bytes: &[u8]) -> Result<AgyObservation, HookInputError> {
    let (payload, session) = parse_main_payload(bytes)?;
    let transition = if payload.is_session_start() {
        SessionTransition::Started
    } else if payload.pre_invocation_num() == Some(1) {
        SessionTransition::Resumed
    } else {
        return Err(HookInputError::Unsupported);
    };
    Ok(AgyObservation {
        session,
        model: concrete_model(payload.model_name.as_ref()),
        transition,
        starting: true,
    })
}

/// `Stop`: the main agent's turn ended. Subagent stops are rejected.
pub fn decode_turn(bytes: &[u8]) -> Option<crate::runtime::lifecycle::TurnEnd> {
    let (payload, session) = parse_main_payload(bytes).ok()?;
    payload.is_stop().then_some(())?;
    let interrupted = payload.termination_reason.as_deref() == Some("USER_CANCELED");
    let transcript = if interrupted {
        None
    } else {
        payload
            .transcript_path
            .or(payload.legacy_transcript_path)
            .map(Into::into)
    };
    let final_text = if interrupted {
        None
    } else {
        payload
            .final_model_output
            .as_ref()
            .and_then(serde_json::Value::as_str)
            .and_then(tmt_core::responses::FinalText::new)
    };
    Some(crate::runtime::lifecycle::TurnEnd {
        session,
        transcript,
        final_text,
        interrupted,
    })
}

/// The context usage of one `agy` transcript line: a `PLANNER_RESPONSE` step's
/// `input_tokens` plus `cache_read_tokens`.
pub fn transcript_usage(line: &str) -> Option<u64> {
    let entry: serde_json::Value = serde_json::from_str(line).ok()?;
    if entry.get("type")?.as_str()? != "PLANNER_RESPONSE"
        || entry.get("source")?.as_str()? != "MODEL"
    {
        return None;
    }
    let cache = match entry.get("cache_read_tokens") {
        None => 0,
        Some(value) => value.as_u64()?,
    };
    entry.get("input_tokens")?.as_u64()?.checked_add(cache)
}

/// Outer `Some` marks the newest `PLANNER_RESPONSE` model record even when it
/// carries only tool calls: tool-only turns must not resurrect an older answer.
pub fn transcript_final_text(line: &str) -> Option<Option<tmt_core::responses::FinalText>> {
    let entry: serde_json::Value = serde_json::from_str(line).ok()?;
    if entry.get("type")?.as_str()? != "PLANNER_RESPONSE"
        || entry.get("source")?.as_str()? != "MODEL"
    {
        return None;
    }
    let text = entry
        .get("content")
        .and_then(serde_json::Value::as_str)
        .and_then(tmt_core::responses::FinalText::new);
    Some(text)
}

pub fn encode_context(context: &str) -> Option<String> {
    if context.is_empty() || context.len() > CONTEXT_LIMIT {
        return None;
    }
    Some(json!({"injectSteps": [{"systemMessage": {"systemMessage": context}}]}).to_string())
}

pub fn encode_prompt_context(context: &str) -> Option<String> {
    if context.is_empty() || context.len() > CONTEXT_LIMIT {
        return None;
    }
    Some(json!({"injectSteps": [{"ephemeralMessage": context}]}).to_string())
}

mod caller_session {
    use crate::runtime::lifecycle::{CallerSession, CallerSessionRefusal};
    use std::ffi::OsStr;

    pub(super) fn coordinates(session: Option<&OsStr>) -> Option<CallerSession> {
        let session = session?.to_str()?;
        let id = uuid::Uuid::parse_str(session).ok()?;
        if id.to_string() != session {
            return None;
        }
        Some(CallerSession {
            session: tmt_core::binding::session::ProviderSessionId::new(session).ok()?,
            runtime_pid: None,
        })
    }

    pub(super) fn verify_root(
        coordinates: &CallerSession,
        environment: &crate::skill_installation::ProviderEnvironment,
    ) -> Result<(), CallerSessionRefusal> {
        let db_path = super::app_data_dir(environment).join("conversation_summaries.db");
        if let Ok(metadata) = std::fs::symlink_metadata(&db_path) {
            if !metadata.file_type().is_file() {
                return Err(CallerSessionRefusal::IndexUnavailable);
            }
            if let Ok(connection) = rusqlite::Connection::open_with_flags(
                &db_path,
                rusqlite::OpenFlags::SQLITE_OPEN_READ_ONLY
                    | rusqlite::OpenFlags::SQLITE_OPEN_NO_MUTEX,
            ) {
                let _ = connection.busy_timeout(std::time::Duration::from_millis(100));
                let row: Result<Option<(String, i64)>, _> = connection
                    .query_row(
                        "SELECT COALESCE(parent_conversation_id, ''), COALESCE(nesting_depth, 0) FROM conversation_summaries WHERE conversation_id = ?1 LIMIT 1",
                        [coordinates.session.as_str()],
                        |row| Ok((row.get(0)?, row.get(1)?)),
                    )
                    .map(Some)
                    .or_else(|error| match error {
                        rusqlite::Error::QueryReturnedNoRows => Ok(None),
                        other => Err(other),
                    });
                if let Ok(Some((parent_id, depth))) = row
                    && (!parent_id.is_empty() || depth > 0)
                {
                    return Err(CallerSessionRefusal::NotRoot);
                }
            }
        }
        Ok(())
    }
}

struct AgyRuntime;

impl tmt_core::driver::Driver for AgyRuntime {
    type Target = tmt_core::binding::BindingEntry;
    type Error = crate::runtime::RuntimeError;
    type Launch = crate::runtime::RuntimeCommand;

    fn claims(&self, command: &str) -> Option<tmt_core::binding::session::HarnessId> {
        crate::runtime::claim_named(command, NAME)
    }

    fn send(
        &mut self,
        _target: &Self::Target,
        _message: &str,
    ) -> tmt_core::driver::ActionResult<
        tmt_core::driver::DeliveryAcceptance,
        tmt_core::driver::SendFailure<Self::Error>,
    > {
        tmt_core::driver::ActionResult::Unsupported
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
        let mut args = vec!["--conversation".into(), resume.session.as_str().into()];
        if let Some(model) = model {
            args.extend(["--model".into(), model.into()]);
        }
        ActionResult::Completed(crate::runtime::RuntimeCommand {
            executable: NAME.into(),
            args,
        })
    }
}

pub struct AgyLifecycle;

impl crate::runtime::lifecycle::RuntimeLifecycle for AgyLifecycle {
    fn prepare_launch(
        &self,
        command: &mut crate::runtime::RuntimeCommand,
        state_directory: &Path,
        _exact_resume: bool,
        _environment: &[(std::ffi::OsString, std::ffi::OsString)],
    ) {
        let mut writable = false;
        let mut words = command.args.iter();
        while let Some(arg) = words.next() {
            let Some(word) = arg.to_str() else {
                continue;
            };
            if word == "--" {
                break;
            }
            let (flag, inline) = word
                .split_once('=')
                .map_or((word, None), |(name, value)| (name, Some(value)));
            if flag == "--add-dir" {
                let dir = inline
                    .map(std::ffi::OsStr::new)
                    .or_else(|| words.next().map(std::ffi::OsString::as_os_str));
                if dir.is_some_and(|path| Path::new(path) == state_directory) {
                    writable = true;
                }
            } else if VALUE_FLAGS.contains(&flag) {
                if inline.is_none() {
                    words.next();
                }
            } else if !word.starts_with('-') {
                // Subcommands verified against `agy --help` (Antigravity CLI 1.5.9).
                if matches!(
                    word,
                    "acp"
                        | "agent"
                        | "agents"
                        | "changelog"
                        | "help"
                        | "install"
                        | "mcp"
                        | "mic-serve"
                        | "models"
                        | "plugin"
                        | "plugins"
                        | "remote-control"
                        | "update"
                ) {
                    return;
                }
                break;
            }
        }
        if !writable {
            let boundary = command
                .args
                .iter()
                .position(|arg| arg == "--")
                .unwrap_or(command.args.len());
            command.args.splice(
                boundary..boundary,
                ["--add-dir".into(), state_directory.as_os_str().to_owned()],
            );
        }
    }

    fn launch_settings(
        &self,
        args: &[std::ffi::OsString],
    ) -> crate::runtime::launch_preset::LaunchSettings {
        crate::runtime::launch_preset::flags(args, &["--model", "-m"], &[], VALUE_FLAGS, false)
    }

    fn resume_settings(
        &self,
        command: &mut crate::runtime::RuntimeCommand,
        settings: &crate::runtime::launch_preset::LaunchSettings,
    ) -> bool {
        if !settings.valid() || settings.effort.is_some() {
            return false;
        }
        if let Some(model) = &settings.model {
            let mut index = 0;
            while index < command.args.len() {
                let Some(word) = command.args[index].to_str() else {
                    index += 1;
                    continue;
                };
                if word == "--" {
                    break;
                }
                if word == "--model" || word == "-m" {
                    let end = if index + 1 < command.args.len() && command.args[index + 1] != "--" {
                        index + 2
                    } else {
                        index + 1
                    };
                    command.args.drain(index..end);
                    continue;
                }
                if word.starts_with("--model=") || word.starts_with("-m=") {
                    command.args.remove(index);
                    continue;
                }
                index += 1;
            }
            let boundary = command
                .args
                .iter()
                .position(|arg| arg == "--")
                .unwrap_or(command.args.len());
            command
                .args
                .splice(boundary..boundary, ["--model".into(), model.into()]);
        }
        true
    }

    fn initial_message(&self, command: &mut crate::runtime::RuntimeCommand, message: &str) -> bool {
        command.args.extend(["--".into(), message.into()]);
        true
    }

    fn caller_session(&self) -> crate::runtime::lifecycle::CallerSessionMarker {
        let session = std::env::var_os("ANTIGRAVITY_CONVERSATION_ID");
        crate::runtime::lifecycle::CallerSessionMarker::classify(
            session.is_some(),
            caller_session::coordinates(session.as_deref()),
        )
    }

    fn caller_session_observation(
        &self,
        coordinates: &crate::runtime::lifecycle::CallerSession,
        environment: &crate::skill_installation::ProviderEnvironment,
        _deadline: std::time::Instant,
    ) -> Result<
        Box<dyn crate::runtime::lifecycle::LifecycleObservation>,
        crate::runtime::lifecycle::CallerSessionRefusal,
    > {
        caller_session::verify_root(coordinates, environment)?;
        Ok(Box::new(AgyObservation {
            session: coordinates.session.clone(),
            model: None,
            transition: SessionTransition::Started,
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

    fn decode_digest_turn(&self, payload: &[u8]) -> Option<ProviderSessionId> {
        let (parsed, session) = parse_main_payload(payload).ok()?;
        (parsed.is_stop()
            && !parsed.is_continuation_active()
            && parsed.termination_reason.as_deref() != Some("USER_CANCELED")
            && parsed.fully_idle != Some(false))
        .then_some(session)
    }

    fn encode_digest_turn(&self, digest: &str) -> Option<String> {
        (!digest.is_empty() && digest.len() <= crate::digest::DIGEST_BYTES)
            .then(|| json!({"decision": "continue", "reason": digest}).to_string())
    }

    fn encode_hook_notice(&self, message: &str, decision: Option<&str>) -> Option<String> {
        crate::runtime::hook_notices::system_message(message, decision)
    }

    fn empty_hook_output(&self) -> &'static str {
        "{}"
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
        use tmt_core::binding::session::activity::{Event, EventKind};
        let (payload, _) = parse_main_payload(bytes).ok()?;
        let kind = if let Some(num) = payload.pre_invocation_num() {
            if num == 1 {
                EventKind::TurnStarted
            } else {
                EventKind::ToolFinished
            }
        } else if payload.is_stop() {
            if payload.is_continuation_active() {
                EventKind::ContinuationEnded
            } else {
                EventKind::TurnEnded
            }
        } else if payload.hook_event_name.as_deref() == Some("PreToolUse")
            && crate::runtime::provider_form::decode_agy(bytes).is_some()
        {
            EventKind::ApprovalPrompt
        } else if payload.hook_event_name.as_deref() == Some("PostToolUse") && payload.tool_call {
            EventKind::ToolFinished
        } else {
            return None;
        };
        Some(crate::runtime::hook_protocol::ActivityObservation {
            event: Event { kind, turn: None },
            model: concrete_model(payload.model_name.as_ref()),
        })
    }

    fn activity_events(&self) -> &'static [&'static str] {
        ACTIVITY_EVENTS
    }

    fn activity_matcher(&self, event: &str) -> Option<&'static str> {
        matches!(event, "PreToolUse" | "PostToolUse")
            .then_some(crate::runtime::provider_form::AGY_FORM_TOOLS)
    }

    fn decode_form(&self, bytes: &[u8]) -> Option<crate::runtime::provider_form::ProviderForm> {
        crate::runtime::provider_form::decode_agy(bytes)
    }

    fn decode_activity_session(&self, payload: &[u8]) -> Option<ProviderSessionId> {
        let (parsed, session) = parse_main_payload(payload).ok()?;
        matches!(
            parsed.hook_event_name.as_deref(),
            Some("PreToolUse" | "PostToolUse")
        )
        .then_some(session)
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

    fn hook_event_name(&self, payload: &[u8]) -> Option<String> {
        if payload.len() > HOOK_INPUT_LIMIT {
            return None;
        }
        serde_json::from_slice::<serde_json::Value>(payload)
            .ok()
            .and_then(|value| value["hookEventName"].as_str().map(str::to_owned))
    }

    fn decode_prompt(&self, bytes: &[u8]) -> Option<ProviderSessionId> {
        let (payload, session) = parse_main_payload(bytes).ok()?;
        payload.pre_invocation_num().is_some().then_some(session)
    }

    fn decode_prompt_text(&self, bytes: &[u8]) -> Option<String> {
        let (payload, _) = parse_main_payload(bytes).ok()?;
        (payload.pre_invocation_num() == Some(1))
            .then_some(payload.last_user_input)
            .flatten()
            .filter(|prompt| !prompt.is_empty())
    }

    fn encode_prompt_context(&self, text: &str) -> Option<String> {
        encode_prompt_context(text)
    }

    fn encode_context(&self, text: &str) -> Option<String> {
        encode_context(text)
    }

    fn decode_turn(&self, payload: &[u8]) -> Option<crate::runtime::lifecycle::TurnEnd> {
        decode_turn(payload)
    }

    fn consumption_locator(
        &self,
        payload: &[u8],
        environment: &crate::skill_installation::ProviderEnvironment,
    ) -> Option<String> {
        let value: serde_json::Value = serde_json::from_slice(payload).ok()?;
        let path = value
            .get("transcriptPath")
            .or_else(|| value.get("transcript_path"))
            .and_then(serde_json::Value::as_str)?;
        crate::runtime::sampling::locator(&brain_root(environment), Path::new(path))
    }

    fn sampling_turn(
        &self,
        session: &ProviderSessionId,
        locator: Option<&str>,
        environment: &crate::skill_installation::ProviderEnvironment,
        _deadline: std::time::Instant,
    ) -> Option<crate::runtime::lifecycle::TurnEnd> {
        let root = brain_root(environment);
        if let Some(locator) = locator
            && let Some(turn) = crate::runtime::sampling::located(&root, locator, session)
        {
            return Some(turn);
        }
        let default_locator = transcript_relative_path(session.as_str());
        crate::runtime::sampling::located(&root, default_locator.to_str()?, session)
    }

    fn session_presence(
        &self,
        session: &ProviderSessionId,
        environment: &crate::skill_installation::ProviderEnvironment,
        deadline: std::time::Instant,
    ) -> crate::runtime::session_presence::SessionPresence {
        crate::runtime::session_presence::probe_exact(
            &brain_root(environment),
            &transcript_relative_path(session.as_str()),
            session,
            deadline,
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

    fn turn_observation(
        &self,
        turn: &crate::runtime::lifecycle::TurnEnd,
        environment: &crate::skill_installation::ProviderEnvironment,
        previous: Option<&tmt_core::binding::session::DriverState>,
        now_ms: u64,
        deadline: std::time::Instant,
    ) -> crate::runtime::lifecycle::TurnObservation {
        let root = brain_root(environment);
        let fallback = root.join(transcript_relative_path(turn.session.as_str()));
        let path = turn.transcript.as_deref().unwrap_or(&fallback);
        let (usage, final_text) =
            crate::runtime::transcript::latest_pair(&root, path, transcript_usage, |line| {
                transcript_final_text(line)
            });
        let usage =
            usage.and_then(|tokens| crate::runtime::driver_state::Usage::new(tokens, None, now_ms));
        let previous_consumption =
            previous.and_then(crate::runtime::driver_state::state_consumption);
        // Use only a model an admitted hook actually reported. Starts without a
        // report clear this observation even when they keep a remembered resume
        // model. Stop may already have made activity idle before this follow-up;
        // its phase timestamp is not the model observation's lifetime.
        let observed_model = previous
            .and_then(crate::runtime::driver_state::state_observed_model)
            .filter(|observed| observed.observed_at_ms <= now_ms)
            .map(|observed| observed.model);
        let consumption = crate::runtime::consumption::agy_with_model(
            &root,
            path,
            previous_consumption.as_ref(),
            observed_model.as_deref(),
            now_ms,
            deadline,
        );
        crate::runtime::lifecycle::TurnObservation {
            state: crate::runtime::driver_state::after_observation(usage, consumption, previous),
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
        Ok(crate::runtime::lifecycle::HostEvidence::Independent { runtime_pid: None })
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

impl crate::runtime::lifecycle::LifecycleObservation for AgyObservation {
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
        crate::runtime::driver_state::after_start(self.model.as_deref(), None, previous, now_ms)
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
        AgyObservation::propose(self, current, process, previous)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::runtime::lifecycle::RuntimeLifecycle;
    use tmt_core::binding::session::activity::EventKind;
    use tmt_core::driver::{ActionResult, Driver, HarnessResume};

    const SESSION: &str = "50fec1a2-581c-4adc-924d-15c31cef4da4";

    #[test]
    fn session_start_and_pre_invocation_and_stop_decode_cleanly() {
        let start = json!({
            "conversationId": SESSION,
            "modelName": "claude-opus-4-6",
            "transcriptPath": "/tmp/brain/50fec1a2-581c-4adc-924d-15c31cef4da4/.system_generated/logs/transcript.jsonl"
        })
        .to_string();
        let obs = decode_hook(start.as_bytes()).unwrap();
        assert_eq!(obs.session.as_str(), SESSION);
        assert_eq!(obs.model.as_deref(), Some("claude-opus-4-6"));
        assert_eq!(obs.transition, SessionTransition::Started);
        assert!(obs.starting);

        let pre1 = json!({
            "conversationId": SESSION,
            "invocationNum": 1,
            "modelName": "auto",
            "lastUserInput": "hello world"
        })
        .to_string();
        assert_eq!(
            AgyLifecycle
                .decode_prompt(pre1.as_bytes())
                .unwrap()
                .as_str(),
            SESSION
        );
        assert_eq!(
            AgyLifecycle.decode_prompt_text(pre1.as_bytes()).as_deref(),
            Some("hello world")
        );
        let act1 = AgyLifecycle.decode_activity(pre1.as_bytes()).unwrap();
        assert_eq!(act1.event.kind, EventKind::TurnStarted);
        assert_eq!(act1.model, None);
        let resume_obs = decode_hook(pre1.as_bytes()).unwrap();
        assert_eq!(resume_obs.transition, SessionTransition::Resumed);

        let pre2 = json!({
            "conversationId": SESSION,
            "invocationNum": 2,
            "modelName": "gemini-2.5-pro",
            "lastUserInput": "hello world"
        })
        .to_string();
        assert_eq!(AgyLifecycle.decode_prompt_text(pre2.as_bytes()), None);
        let act2 = AgyLifecycle.decode_activity(pre2.as_bytes()).unwrap();
        assert_eq!(act2.event.kind, EventKind::ToolFinished);
        assert_eq!(act2.model.as_deref(), Some("gemini-2.5-pro"));
        assert_eq!(
            decode_hook(pre2.as_bytes()),
            Err(HookInputError::Unsupported)
        );

        let stop = json!({
            "conversationId": SESSION,
            "terminationReason": "NO_TOOL_CALL",
            "executionNum": 1,
            "fullyIdle": true,
            "finalModelOutput": "Done!"
        })
        .to_string();
        let turn = decode_turn(stop.as_bytes()).unwrap();
        assert_eq!(turn.session.as_str(), SESSION);
        assert!(!turn.interrupted);
        assert_eq!(
            turn.final_text,
            tmt_core::responses::FinalText::new("Done!")
        );
        assert_eq!(
            AgyLifecycle
                .decode_digest_turn(stop.as_bytes())
                .unwrap()
                .as_str(),
            SESSION
        );
        assert_eq!(
            AgyLifecycle
                .decode_activity(stop.as_bytes())
                .unwrap()
                .event
                .kind,
            EventKind::TurnEnded
        );

        for (value, expected_kind, expected_digest) in [
            (json!(true), EventKind::ContinuationEnded, false),
            (json!(false), EventKind::TurnEnded, true),
            (json!("true"), EventKind::TurnEnded, true),
            (json!(1), EventKind::TurnEnded, true),
        ] {
            let payload = json!({
                "conversationId": SESSION,
                "terminationReason": "NO_TOOL_CALL",
                "executionNum": 1,
                "fullyIdle": true,
                "continuationActive": value,
                "finalModelOutput": "Done!"
            })
            .to_string();
            assert_eq!(
                AgyLifecycle
                    .decode_activity(payload.as_bytes())
                    .unwrap()
                    .event
                    .kind,
                expected_kind
            );
            assert_eq!(
                AgyLifecycle
                    .decode_digest_turn(payload.as_bytes())
                    .is_some(),
                expected_digest
            );
        }

        let canceled = json!({
            "conversationId": SESSION,
            "terminationReason": "USER_CANCELED",
            "executionNum": 1,
            "fullyIdle": true
        })
        .to_string();
        let canceled_turn = decode_turn(canceled.as_bytes()).unwrap();
        assert!(canceled_turn.interrupted);
        assert_eq!(AgyLifecycle.decode_digest_turn(canceled.as_bytes()), None);

        let pre_tool = json!({
            "hookEventName": "PreToolUse",
            "conversationId": SESSION,
            "toolCall": {
                "id": "call_1",
                "name": "ask_question",
                "args": {"questions": [{"question": "Which?", "options": ["A", "B"]}]}
            }
        })
        .to_string();
        assert_eq!(
            AgyLifecycle
                .decode_activity_session(pre_tool.as_bytes())
                .unwrap()
                .as_str(),
            SESSION
        );
        assert_eq!(
            AgyLifecycle
                .decode_activity(pre_tool.as_bytes())
                .unwrap()
                .event
                .kind,
            tmt_core::binding::session::activity::EventKind::ApprovalPrompt
        );
        assert!(AgyLifecycle.decode_form(pre_tool.as_bytes()).is_some());

        let post_tool = json!({
            "hookEventName": "PostToolUse",
            "conversationId": SESSION,
            "toolCall": {"id": "call_1", "name": "ask_question", "args": {}}
        })
        .to_string();
        assert_eq!(
            AgyLifecycle
                .decode_activity_session(post_tool.as_bytes())
                .unwrap()
                .as_str(),
            SESSION
        );
        assert_eq!(
            AgyLifecycle
                .decode_activity(post_tool.as_bytes())
                .unwrap()
                .event
                .kind,
            tmt_core::binding::session::activity::EventKind::ToolFinished
        );
        assert!(AgyLifecycle.decode_form(post_tool.as_bytes()).is_none());
    }

    #[test]
    fn subagent_and_battle_mode_payloads_are_rejected() {
        let subagent = json!({
            "conversationId": SESSION,
            "parentConversationId": "11111111-1111-4111-8111-111111111111",
            "invocationNum": 1
        })
        .to_string();
        assert!(decode_hook(subagent.as_bytes()).is_err());
        assert!(AgyLifecycle.decode_prompt(subagent.as_bytes()).is_none());
        assert!(AgyLifecycle.decode_activity(subagent.as_bytes()).is_none());

        let battle = json!({
            "conversationId": SESSION,
            "isBattleMode": true
        })
        .to_string();
        assert!(decode_hook(battle.as_bytes()).is_err());
    }

    #[test]
    fn transcript_usage_and_final_text_parse_planner_responses() {
        let line = json!({
            "step_index": 5,
            "type": "PLANNER_RESPONSE",
            "source": "MODEL",
            "status": "DONE",
            "content": "Final answer",
            "input_tokens": 1200,
            "cache_read_tokens": 800,
            "output_tokens": 50
        })
        .to_string();
        assert_eq!(transcript_usage(&line), Some(2000));
        assert_eq!(
            transcript_final_text(&line).flatten(),
            tmt_core::responses::FinalText::new("Final answer")
        );
    }

    #[test]
    fn resume_builds_conversation_flag_and_model() {
        let session = ProviderSessionId::new(SESSION).unwrap();
        let harness = tmt_core::binding::session::HarnessId::new(NAME).unwrap();
        let mode = tmt_core::binding::session::RuntimeMode::new(MODE_DEFAULT).unwrap();
        let ActionResult::Completed(cmd) = AgyRuntime.resume(HarnessResume {
            start: tmt_core::driver::HarnessStart {
                harness: &harness,
                context: None,
            },
            mode: &mode,
            session: &session,
            state: None,
        }) else {
            panic!("expected resume command");
        };
        assert_eq!(cmd.executable, "agy");
        assert_eq!(cmd.args, ["--conversation", SESSION]);
    }

    #[test]
    fn display_models_are_normalized_without_treating_auto_or_arbitrary_text_as_a_model() {
        for (label, expected) in [
            ("Gemini 4 Argon (High)", "gemini-4-argon-high"),
            ("Gemini 3.8 Flash (Medium)", "gemini-3.8-flash-medium"),
            ("gemini-3.8-flash-low", "gemini-3.8-flash-low"),
            ("Claude Opus 5.5", "claude-opus-5.5"),
        ] {
            assert_eq!(
                concrete_model(Some(&json!(label))).as_deref(),
                Some(expected)
            );
        }
        for label in [
            "",
            "Auto",
            "auto",
            "a made up model",
            "Gemini 4; command",
            "Gemini 🦊",
        ] {
            assert_eq!(concrete_model(Some(&json!(label))), None);
        }
    }

    #[test]
    fn first_resumed_turn_counts_tokens_and_uses_only_admitted_hook_model_evidence() {
        use crate::runtime::{driver_state, lifecycle::LifecycleObservation};
        use crate::{skill_installation::ProviderEnvironment, test_support::TestDirectory};
        use std::{
            fs,
            io::Write,
            time::{Duration, Instant},
        };
        let home = TestDirectory::new();
        let environment = ProviderEnvironment::from_parts(&home.path, &home.path, Vec::new(), []);
        let path = brain_root(&environment).join(transcript_relative_path(SESSION));
        fs::create_dir_all(path.parent().unwrap()).unwrap();
        fs::write(&path, "{\"step_index\":0,\"type\":\"USER_INPUT\"}\n").unwrap();
        let deadline = || Instant::now() + Duration::from_secs(2);
        let now = 1_790_000_000_000;
        let hook =
            json!({"conversationId":SESSION,"invocationNum":1,"modelName":"Gemini 4 Argon (High)"})
                .to_string();
        let event = decode_hook(hook.as_bytes()).unwrap();
        assert_eq!(event.transition, SessionTransition::Resumed);
        let started = event.driver_state(None, now).unwrap();
        assert_eq!(
            driver_state::state_model(&started).as_deref(),
            Some("gemini-4-argon-high")
        );
        let activity = AgyLifecycle.decode_activity(hook.as_bytes()).unwrap();
        let session = ProviderSessionId::new(SESSION).unwrap();
        let process = ProcessIncarnation::new(42, "first-turn").unwrap();
        let active = AgyLifecycle
            .activity_state(&activity, &session, &process, Some(&started), now)
            .unwrap();
        let turn = crate::runtime::lifecycle::TurnEnd {
            session: session.clone(),
            transcript: Some(path.clone()),
            final_text: None,
            interrupted: false,
        };
        let baseline = AgyLifecycle
            .turn_state(&turn, &environment, Some(&active), now, deadline())
            .unwrap();
        let counts = driver_state::state_consumption(&baseline).unwrap();
        assert_eq!(counts.value.input_tokens, 0);
        let response = json!({"step_index":1,"type":"PLANNER_RESPONSE","source":"MODEL","status":"DONE","input_tokens":1200,"cache_read_tokens":300,"output_tokens":45});
        writeln!(
            fs::OpenOptions::new().append(true).open(&path).unwrap(),
            "{response}"
        )
        .unwrap();
        // The finite Stop worker applies idle before its usage follow-up reads.
        let stop = AgyLifecycle.decode_activity(json!({"conversationId":SESSION,"terminationReason":"NO_TOOL_CALL","fullyIdle":true}).to_string().as_bytes()).unwrap();
        let idle = AgyLifecycle
            .activity_state(&stop, &session, &process, Some(&baseline), now + 1)
            .unwrap();
        let read = |previous, at| {
            AgyLifecycle
                .turn_state(&turn, &environment, Some(previous), at, deadline())
                .unwrap()
        };
        let completed = read(&idle, now + 2);
        let value = driver_state::state_consumption(&completed).unwrap().value;
        assert_eq!(
            (
                value.input_tokens,
                value.cached_input_tokens,
                value.output_tokens
            ),
            (1500, 300, 45)
        );
        assert_eq!(value.model_id.as_deref(), Some("gemini-4-argon-high"));
        let attributed = value.delta_by_model.as_ref().unwrap();
        assert_eq!(attributed.len(), 1);
        assert_eq!(attributed[0].model_id, "gemini-4-argon-high");
        assert_eq!(
            (
                attributed[0].input_tokens,
                attributed[0].cached_input_tokens,
                attributed[0].output_tokens
            ),
            (1500, 300, 45)
        );
        assert_eq!(
            read(&completed, now + 3),
            completed,
            "replay must not count or rewrite the same reading"
        );
        // A new start with no concrete report keeps only the resume setting,
        // which cannot attribute the response. Future observations cannot either.
        let unknown = driver_state::after_start(None, None, Some(&idle), now + 1).unwrap();
        let unknown =
            driver_state::after_observation(None, Some(counts.clone()), Some(&unknown)).unwrap();
        assert!(
            driver_state::state_consumption(&read(&unknown, now + 2))
                .unwrap()
                .value
                .model_id
                .is_none()
        );
        let future =
            driver_state::after_start(Some("gemini-3.8-flash"), None, None, now + 10).unwrap();
        let future = driver_state::after_observation(None, Some(counts), Some(&future)).unwrap();
        assert!(
            driver_state::state_consumption(&read(&future, now + 2))
                .unwrap()
                .value
                .model_id
                .is_none()
        );
    }

    #[test]
    fn resume_settings_strips_equals_and_space_models_and_reinserts_before_separator() {
        let mut command = crate::runtime::RuntimeCommand {
            executable: "agy".into(),
            args: [
                "--conversation",
                SESSION,
                "--model=old-a",
                "-m=old-b",
                "--model",
                "old-c",
                "--",
                "--model=literal-after-separator",
            ]
            .into_iter()
            .map(Into::into)
            .collect(),
        };
        assert!(AgyLifecycle.resume_settings(
            &mut command,
            &crate::runtime::launch_preset::LaunchSettings {
                model: Some("gemini-4-hydrogen-medium".into()),
                effort: None,
            },
        ));
        assert_eq!(
            command.args,
            [
                "--conversation",
                SESSION,
                "--model",
                "gemini-4-hydrogen-medium",
                "--",
                "--model=literal-after-separator",
            ]
        );

        let mut dangling = crate::runtime::RuntimeCommand {
            executable: "agy".into(),
            args: ["--model", "--", "literal"]
                .into_iter()
                .map(Into::into)
                .collect(),
        };
        assert!(AgyLifecycle.resume_settings(
            &mut dangling,
            &crate::runtime::launch_preset::LaunchSettings {
                model: Some("chosen".into()),
                effort: None,
            },
        ));
        assert_eq!(dangling.args, ["--model", "chosen", "--", "literal"]);
    }

    #[test]
    fn launch_settings_and_prepare_launch_handle_agy_1_5_9_value_flags() {
        let args =
            |items: &[&str]| -> Vec<std::ffi::OsString> { items.iter().map(Into::into).collect() };
        assert_eq!(
            AgyLifecycle
                .launch_settings(&args(&[
                    "--conversation",
                    SESSION,
                    "--settings",
                    "s.json",
                    "--model",
                    "gemini-4-hydrogen-medium",
                ]))
                .model
                .as_deref(),
            Some("gemini-4-hydrogen-medium")
        );
        assert_eq!(
            AgyLifecycle
                .launch_settings(&args(&["--conversation=s-1", "--model=gemini-4-argon-low"]))
                .model
                .as_deref(),
            Some("gemini-4-argon-low")
        );
        assert_eq!(
            AgyLifecycle
                .launch_settings(&args(&["--unknown", "positional", "--model", "ignored"]))
                .model,
            None
        );

        let state = Path::new("/tmp/agy-state");
        let mut command = crate::runtime::RuntimeCommand {
            executable: "agy".into(),
            args: args(&["--project", "update", "--settings", "help", "--", "prompt"]),
        };
        AgyLifecycle.prepare_launch(&mut command, state, false, &[]);
        assert_eq!(
            command.args,
            args(&[
                "--project",
                "update",
                "--settings",
                "help",
                "--add-dir",
                "/tmp/agy-state",
                "--",
                "prompt",
            ])
        );

        let mut acp = crate::runtime::RuntimeCommand {
            executable: "agy".into(),
            args: args(&["acp"]),
        };
        AgyLifecycle.prepare_launch(&mut acp, state, false, &[]);
        assert_eq!(acp.args, args(&["acp"]));
    }

    #[test]
    fn payload_predicates_reject_conflicting_hook_event_names_and_read_camel_case() {
        let post_invocation = json!({
            "hookEventName": "PostInvocation",
            "conversationId": SESSION,
            "modelName": "gemini-4-argon-low"
        })
        .to_string();
        assert_eq!(
            decode_hook(post_invocation.as_bytes()),
            Err(HookInputError::Unsupported)
        );
        assert_eq!(
            AgyLifecycle
                .hook_event_name(post_invocation.as_bytes())
                .as_deref(),
            Some("PostInvocation")
        );

        let wrong_pre = json!({
            "hookEventName": "PostInvocation",
            "conversationId": SESSION,
            "invocationNum": 1,
            "lastUserInput": "hello"
        })
        .to_string();
        assert_eq!(
            decode_hook(wrong_pre.as_bytes()),
            Err(HookInputError::Unsupported)
        );
        assert!(AgyLifecycle.decode_prompt(wrong_pre.as_bytes()).is_none());

        let stop_named = json!({
            "hookEventName": "Stop",
            "conversationId": SESSION,
            "terminationReason": "NO_TOOL_CALL",
            "fullyIdle": true
        })
        .to_string();
        assert!(decode_turn(stop_named.as_bytes()).is_some());
        assert_eq!(
            AgyLifecycle
                .hook_event_name(stop_named.as_bytes())
                .as_deref(),
            Some("Stop")
        );
        assert_eq!(
            decode_hook(stop_named.as_bytes()),
            Err(HookInputError::Unsupported)
        );
    }

    #[test]
    fn turn_without_tokens_reports_uncovered_no_token_source_and_surfaces_observed_model() {
        let dir = crate::test_support::TestDirectory::new();
        let brain = dir.path.join(".gemini/antigravity-cli/brain");
        let transcript = brain
            .join(SESSION)
            .join(".system_generated/logs/transcript.jsonl");
        std::fs::create_dir_all(transcript.parent().expect("transcript parent"))
            .expect("create transcript dir");
        std::fs::write(
            &transcript,
            concat!(
                "{\"type\":\"USER_INPUT\",\"content\":\"hi\"}\n",
                "{\"type\":\"PLANNER_RESPONSE\",\"source\":\"MODEL\",\"content\":\"hello\"}\n"
            ),
        )
        .expect("write transcript");

        let env = crate::skill_installation::ProviderEnvironment::from_parts(
            &dir.path,
            &dir.path,
            Vec::new(),
            [],
        );
        let previous = crate::runtime::driver_state::after_compaction(
            Some("gemini-4-hydrogen-medium"),
            None,
            1_000,
        )
        .expect("previous state");

        let turn = crate::runtime::lifecycle::TurnEnd {
            session: tmt_core::binding::session::ProviderSessionId::new(SESSION)
                .expect("session id"),
            transcript: Some(transcript),
            final_text: None,
            interrupted: false,
        };
        let obs = AgyLifecycle.turn_observation(
            &turn,
            &env,
            Some(&previous),
            2_000,
            std::time::Instant::now() + std::time::Duration::from_secs(5),
        );
        let state = obs.state.expect("driver state");
        let consumption =
            crate::runtime::driver_state::state_consumption(&state).expect("consumption state");
        assert!(!consumption.value.complete);
        assert_eq!(
            consumption.value.incomplete_reason.as_deref(),
            Some("no-token-source")
        );
        assert_eq!(consumption.value.input_tokens, 0);
        assert_eq!(consumption.value.output_tokens, 0);
        assert_eq!(
            consumption
                .value
                .delta_by_model
                .as_ref()
                .map(|rows| rows.iter().map(|r| r.model_id.as_str()).collect::<Vec<_>>()),
            Some(vec!["gemini-4-hydrogen-medium"])
        );
        assert!(crate::runtime::driver_state::state_usage(&state).is_none());
    }
}
