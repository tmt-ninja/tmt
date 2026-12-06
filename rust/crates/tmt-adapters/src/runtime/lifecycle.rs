//! Runtime-owned lifecycle policy. CLI callers only coordinate evidence and CAS.

use crate::skill_installation::ProviderEnvironment;
use std::{
    path::PathBuf,
    time::{Duration, Instant},
};
use tmt_core::binding::session::{
    BindingSessionState, DriverState, ObservedSessionKey, ProviderSessionId, RuntimeLiveness,
    RuntimeMode, SessionPreferences,
};
use tmt_core::endpoint::ProcessIncarnation;

#[derive(Debug, Clone, Copy)]
pub enum HostEvidence {
    Independent { runtime_pid: Option<u32> },
    Ambiguous { runtime_pid: u32 },
    Unsupported,
}

impl HostEvidence {
    pub fn shared(self) -> bool {
        matches!(self, Self::Ambiguous { .. })
    }

    pub fn runtime_pid(self) -> Option<u32> {
        match self {
            Self::Independent { runtime_pid } => runtime_pid,
            Self::Ambiguous { runtime_pid } => Some(runtime_pid),
            Self::Unsupported => None,
        }
    }
}

#[derive(Debug)]
pub struct LifecycleUnavailable;

/// Immutable launch coordinates; process control stays with the owned child.
pub struct ForegroundLaunch<'a> {
    pub command: &'a super::RuntimeCommand,
    pub owner: &'a ProcessIncarnation,
    pub pane_pid: u64,
    /// Opt-in, refusal-only diagnostics. Never contains raw process arguments.
    pub report_refusal: Option<fn(&str)>,
}

/// A runtime-owned explanation and recovery action. This is presentation, never
/// caller admission or permission to retry an operation under another identity.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct RuntimeRefusal {
    pub reason: &'static str,
    pub why: &'static str,
    pub consequence: &'static str,
    pub fix: String,
    pub instruction: String,
}

pub trait LifecycleObservation {
    fn session(&self) -> &ProviderSessionId;
    fn starting(&self) -> bool;
    /// The callback's own normalized transition, not the previously stored one.
    fn transition(&self) -> Option<tmt_core::binding::session::SessionTransition> {
        None
    }
    /// A binding locator held by a driver's private enrollment record for this
    /// exact session. Only such drivers may supply it. This selects stored
    /// evidence; fresh host/process proof and `propose` still authorize context.
    fn verified_binding(&self) -> Option<&str> {
        None
    }
    /// Optional persistence: the driver state to keep after this starting
    /// event, given the same driver's previous state and the wall time. Only
    /// fields the provider reported count; without them the driver returns
    /// the previous state.
    fn driver_state(&self, _previous: Option<&DriverState>, _now_ms: u64) -> Option<DriverState> {
        None
    }
    /// A provider-defined start that can accept input before the first turn.
    fn startup_ready(&self) -> bool {
        false
    }
    /// Applied only after native managed-launch verification. Preserve any later
    /// activity in this exact session/incarnation, including duplicate starts.
    fn launch_state(
        &self,
        previous: Option<&DriverState>,
        process: &ProcessIncarnation,
        ready: bool,
        now_ms: u64,
    ) -> Option<DriverState> {
        let next = self.driver_state(previous, now_ms);
        super::driver_state::after_launch_start(
            next,
            previous,
            self.session(),
            process,
            ready && self.startup_ready(),
            now_ms,
        )
    }
    fn propose(
        &self,
        current: &BindingSessionState,
        process: &ProcessIncarnation,
        previous: RuntimeLiveness,
        host: HostEvidence,
        owned_resume: bool,
    ) -> Option<BindingSessionState>;

    /// A separately proven live non-main key may be superseded on a start.
    /// Drivers that do not implement this path refuse it.
    fn propose_superseding(
        &self,
        _current: &BindingSessionState,
        _process: &ProcessIncarnation,
    ) -> Option<BindingSessionState> {
        None
    }
}

/// A provider turn ended in a remembered session (#519). It is not a session
/// transition: it only lets the driver refresh its own state, and its hook
/// prints nothing. The transcript path is untrusted hook input.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct TurnEnd {
    pub session: ProviderSessionId,
    pub transcript: Option<PathBuf>,
    pub final_text: Option<tmt_core::responses::FinalText>,
    /// The turn was interrupted: it ends activity only. It carries no final
    /// answer and no transcript, so nothing is read or captured for it.
    pub interrupted: bool,
}

/// One bounded turn observation; final text never enters opaque driver state.
#[derive(Default)]
pub struct TurnObservation {
    pub state: Option<DriverState>,
    pub final_text: Option<tmt_core::responses::FinalText>,
}

/// Invocation-owned correlation locators. Native admission remains mandatory.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct CallerSession {
    pub session: ProviderSessionId,
    pub runtime_pid: Option<u32>,
}

/// A driver distinguishes missing coordinates from present but invalid input.
#[derive(Debug, PartialEq, Eq)]
pub enum CallerSessionMarker {
    Absent,
    Invalid,
    Valid(CallerSession),
}

impl CallerSessionMarker {
    pub(crate) fn classify(present: bool, coordinates: Option<CallerSession>) -> Self {
        match coordinates {
            Some(session) => Self::Valid(session),
            None if present => Self::Invalid,
            None => Self::Absent,
        }
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum CallerSessionRefusal {
    Configuration,
    IndexUnavailable,
    IndexShape,
    HeaderUnavailable,
    HeaderShape,
    NotRoot,
}

impl CallerSessionRefusal {
    pub fn layer(self) -> &'static str {
        match self {
            Self::Configuration => "provider-configuration",
            Self::IndexUnavailable => "provider-index-unavailable",
            Self::IndexShape => "provider-index-shape",
            Self::HeaderUnavailable => "provider-header-unavailable",
            Self::HeaderShape => "provider-header-shape",
            Self::NotRoot => "provider-not-root",
        }
    }
}

/// Fixed provider input, sent only to a freshly verified foreground pane.
pub struct GracefulQuit {
    pub command: &'static str,
    pub escape: bool,
}

pub trait RuntimeLifecycle {
    /// The provider's bounded interactive quit, when it has one.
    fn graceful_quit(&self) -> Option<GracefulQuit> {
        None
    }

    /// Conservative launch grammar: unknown arguments never prove an empty prompt.
    fn startup_input(&self, _command: &super::RuntimeCommand) -> bool {
        false
    }

    /// Select the driver-owned runtime inside the original observation budget.
    /// The default is the directly owned process; no process control transfers.
    fn observe_foreground(
        &self,
        _runner: &dyn crate::process::CommandRunner,
        _launch: ForegroundLaunch<'_>,
        child: &crate::process::runtime::ProcessObservation,
        _deadline: Instant,
    ) -> crate::process::runtime::ProcessObservation {
        child.clone()
    }

    /// Whether the provider still keeps this session's transcript (#4062). A
    /// driver that cannot tell answers `Unknown`, which never refuses a resume.
    fn session_presence(
        &self,
        _session: &ProviderSessionId,
        _environment: &ProviderEnvironment,
        _deadline: std::time::Instant,
    ) -> super::session_presence::SessionPresence {
        super::session_presence::SessionPresence::Unknown
    }

    /// Apply provider policy to the selected foreground command after optional
    /// hook/channel composition, including their original-command fallback.
    /// Environment entries are the child-only provider overrides selected for
    /// this launch, so configuration evidence follows a replayed provider home.
    fn prepare_launch(
        &self,
        _command: &mut super::RuntimeCommand,
        _state_directory: &std::path::Path,
        _exact_resume: bool,
        _environment: &[(std::ffi::OsString, std::ffi::OsString)],
    ) {
    }

    fn caller_refusal(&self, _name: Option<&str>) -> Option<RuntimeRefusal> {
        None
    }

    /// Explanatory only after caller-pane proof failed; never attribution.
    fn missing_caller_pane_hint(&self) -> Option<&'static str> {
        None
    }

    fn storage_refusal(&self) -> Option<RuntimeRefusal> {
        None
    }

    fn launch_settings(
        &self,
        _args: &[std::ffi::OsString],
    ) -> super::launch_preset::LaunchSettings {
        super::launch_preset::LaunchSettings::default()
    }

    /// Compose settings using this provider's own resume grammar.
    fn resume_settings(
        &self,
        _command: &mut super::RuntimeCommand,
        settings: &super::launch_preset::LaunchSettings,
    ) -> bool {
        settings.model.is_none() && settings.effort.is_none()
    }

    /// Compose an explicit switch handoff as the first input. Unsupported
    /// drivers refuse before the old agent is asked or stopped.
    fn initial_message(&self, _command: &mut super::RuntimeCommand, _message: &str) -> bool {
        false
    }

    fn caller_session(&self) -> CallerSessionMarker {
        CallerSessionMarker::Absent
    }

    /// An exact-ID provider header/index can corroborate a main conversation;
    /// it never establishes ownership and never reads transcript records.
    fn caller_session_observation(
        &self,
        _coordinates: &CallerSession,
        _environment: &ProviderEnvironment,
        _deadline: Instant,
    ) -> Result<Box<dyn LifecycleObservation>, CallerSessionRefusal> {
        Err(CallerSessionRefusal::HeaderShape)
    }

    fn observe_main_caller(
        &self,
        _runner: &dyn crate::process::CommandRunner,
        _caller: u64,
        _pane: u64,
        _deadline: Instant,
    ) -> Option<ProcessIncarnation> {
        None
    }

    /// Optional provider-owned, session-only hook installation. Global provider
    /// settings are read for composition/ownership, never written by a launch.
    fn prepare_launch_hooks(
        &self,
        _plan: &super::hook_protocol::LaunchHooks<'_>,
    ) -> std::io::Result<Option<super::RuntimeCommand>> {
        Ok(None)
    }

    /// Only a provider's main-agent continuation boundary may claim Digest.
    fn decode_digest_turn(&self, _payload: &[u8]) -> Option<ProviderSessionId> {
        None
    }

    /// How much checklist this provider's prompt hook hands the model whole with that prompt,
    /// if it does: an idle wake then types one line and the hook hands the checklist over
    /// (#6985). `None` keeps the paste.
    fn prompt_budget(&self) -> Option<crate::digest::PromptBudget> {
        None
    }

    fn encode_digest_turn(&self, _digest: &str) -> Option<String> {
        None
    }

    /// Provider-owned user-visible advisory output, merged into one decision.
    fn encode_hook_notice(&self, _message: &str, _decision: Option<&str>) -> Option<String> {
        None
    }

    /// Map a native hook caller to the exact launch incarnation. Shared callers
    /// need a driver-owned enrollment proof; the default admits only independent
    /// callers and never grants a shared server the foreground's authority.
    fn digest_process(
        &self,
        _current: &BindingSessionState,
        observed: &ProcessIncarnation,
        _session: &ProviderSessionId,
        host: HostEvidence,
        _deadline: Instant,
    ) -> Option<ProcessIncarnation> {
        matches!(host, HostEvidence::Independent { .. }).then(|| observed.clone())
    }

    /// Optional shared work budget for input, admission and the hook worker.
    /// The driver reserves process cleanup and provider timeout margin.
    fn hook_work_duration(&self) -> Option<Duration> {
        None
    }

    /// Driver-owned startup gate within the parent hook deadline.
    /// Drivers without deferred admission return immediately.
    fn wait_for_hook_admission(
        &self,
        _payload: &[u8],
        _deadline: Instant,
    ) -> Result<(), LifecycleUnavailable> {
        Ok(())
    }

    fn decode(&self, _payload: &[u8]) -> Option<Box<dyn LifecycleObservation>> {
        None
    }

    /// Attribute activity to an already admitted process without changing the
    /// binding. The default preserves the observed incarnation without effects.
    fn activity_process(
        &self,
        _current: &BindingSessionState,
        observed: &ProcessIncarnation,
        _session: &ProviderSessionId,
        _host: HostEvidence,
        _deadline: Instant,
    ) -> Option<ProcessIncarnation> {
        Some(observed.clone())
    }

    /// The wire hook event name for diagnostics and role routing.
    /// Defaults to `hook_event_name`; drivers with another wire spelling override it.
    fn hook_event_name(&self, payload: &[u8]) -> Option<String> {
        if payload.len() > super::hook_protocol::HOOK_INPUT_LIMIT {
            return None;
        }
        serde_json::from_slice::<serde_json::Value>(payload)
            .ok()
            .and_then(|value| value["hook_event_name"].as_str().map(str::to_owned))
    }

    /// Decode the exact session from a prompt. The verified hook owner may
    /// initially admit it, but never replaces an observed session.
    fn decode_prompt(&self, _payload: &[u8]) -> Option<ProviderSessionId> {
        None
    }

    /// The prompt text a prompt hook payload carries, for passthrough matching.
    fn decode_prompt_text(&self, payload: &[u8]) -> Option<String> {
        super::hook_protocol::decode_prompt_text(payload)
    }

    /// What a synchronous hook prints on stdout when it injects no context or
    /// decision. Providers that unmarshal stdout as JSON require `"{}"`.
    fn empty_hook_output(&self) -> &'static str {
        ""
    }

    fn decode_activity(
        &self,
        _payload: &[u8],
    ) -> Option<super::hook_protocol::ActivityObservation> {
        None
    }

    /// Driver-owned persistence for a normalized admitted activity event.
    fn activity_state(
        &self,
        _observation: &super::hook_protocol::ActivityObservation,
        _session: &ProviderSessionId,
        _process: &ProcessIncarnation,
        _previous: Option<&DriverState>,
        _now_ms: u64,
    ) -> Option<DriverState> {
        None
    }

    fn state_activity(
        &self,
        _state: &DriverState,
    ) -> Option<tmt_core::binding::session::activity::Activity> {
        None
    }

    fn encode_prompt_context(&self, text: &str) -> Option<String> {
        super::hook_protocol::encode_event_context("UserPromptSubmit", text)
    }

    /// A turn-end event, recognized even when it carries nothing to read.
    fn decode_turn(&self, _payload: &[u8]) -> Option<TurnEnd> {
        None
    }

    /// Route a non-prompt, non-turn-end observation to the existing main-session CAS.
    fn decode_activity_session(&self, _payload: &[u8]) -> Option<ProviderSessionId> {
        None
    }

    /// Provider events beyond the shared lifecycle set that only feed activity.
    /// Setup and launch composition observe them independently of Stop usage consent.
    fn activity_events(&self) -> &'static [&'static str] {
        &[]
    }

    /// The tool matcher an activity event is installed with, so the provider runs the
    /// hook only for those tools; `None` runs it for every occurrence.
    fn activity_matcher(&self, _event: &str) -> Option<&'static str> {
        None
    }

    /// The form an approval-prompt event shows, when the driver's hook reports its content
    /// (#6424). `None` reports waiting without a form.
    fn decode_form(&self, _bytes: &[u8]) -> Option<super::provider_form::ProviderForm> {
        None
    }

    /// The provider version a form's answer keys depend on, from the verified provider
    /// process's own executable, without running anything. `None` when the driver answers
    /// no form from a client or the version cannot be read.
    fn form_provider_version(
        &self,
        _process: &tmt_core::endpoint::ProcessIncarnation,
    ) -> Option<String> {
        None
    }

    /// The keys that give a checked `answer` to `form` on provider `version`, exactly as
    /// captured for that version; `None` answers it in the terminal only.
    fn form_keys(
        &self,
        _form: &super::provider_form::ProviderForm,
        _version: &str,
        _answer: &super::provider_form::FormAnswer,
    ) -> Option<Vec<super::provider_form::FormKey>> {
        None
    }

    /// The driver state after `turn`, given the remembered session's previous
    /// state; `None` leaves it unchanged. Reads stay under the driver's own
    /// tree in `environment`. Context and Codex consumption use bounded tails;
    /// Claude consumption streams bounded records within the hook deadline.
    fn turn_state(
        &self,
        _turn: &TurnEnd,
        _environment: &ProviderEnvironment,
        _previous: Option<&DriverState>,
        _now_ms: u64,
        _deadline: Instant,
    ) -> Option<DriverState> {
        None
    }

    /// [`Self::turn_state`] that also counts what the sessions the bound one
    /// started contributed (`family`, from [`Self::family_tick`]). A driver
    /// without such sessions ignores it.
    fn turn_state_with_family(
        &self,
        turn: &TurnEnd,
        environment: &ProviderEnvironment,
        previous: Option<&DriverState>,
        _family: Option<&super::consumption::family::Contribution>,
        now_ms: u64,
        deadline: Instant,
    ) -> Option<DriverState> {
        self.turn_state(turn, environment, previous, now_ms, deadline)
    }

    /// One tick of the sessions the bound session started, when the driver
    /// has such sessions and a source for them. `None` leaves them as they were.
    fn family_tick(
        &self,
        _turn: &TurnEnd,
        _session: &ProviderSessionId,
        _environment: &ProviderEnvironment,
        _input: super::consumption::family::Input,
        _now_ms: u64,
        _deadline: Instant,
    ) -> Option<super::consumption::family::Outcome> {
        None
    }

    /// Usage and optional final text from the same bounded turn-end read.
    fn turn_observation(
        &self,
        turn: &TurnEnd,
        environment: &ProviderEnvironment,
        previous: Option<&DriverState>,
        now_ms: u64,
        deadline: Instant,
    ) -> TurnObservation {
        TurnObservation {
            state: self.turn_state(turn, environment, previous, now_ms, deadline),
            final_text: turn.final_text.clone(),
        }
    }

    /// Driver-private provider-relative locator from an already admitted hook.
    fn consumption_locator(
        &self,
        _payload: &[u8],
        _environment: &ProviderEnvironment,
    ) -> Option<String> {
        None
    }

    /// The managed files setup keeps beside this provider's settings once the user consented
    /// (#5187). Most drivers keep none.
    fn provider_mod(&self) -> Option<&'static crate::setup::provider_mod::ProviderMod> {
        None
    }

    /// Keep allowance windows the provider's own first-party mod pushed (#5187). Most drivers
    /// have no such mod and keep nothing; `Ok(false)` means nothing was stored.
    fn accept_allowance(
        &self,
        _environment: &ProviderEnvironment,
        _data_root: &std::path::Path,
        _input: &[u8],
        _now_ms: u64,
    ) -> std::io::Result<bool> {
        Ok(false)
    }

    /// Whether the provider's own mod has pushed nothing for the environment's account yet
    /// (#5394), so that `setup --status` can say it waits for a first session. Drivers with no
    /// such mod are never waiting.
    fn allowance_waiting(
        &self,
        _environment: &ProviderEnvironment,
        _data_root: &std::path::Path,
    ) -> bool {
        false
    }

    /// Every account of this provider whose limits Core can read without an agent: its pushed
    /// store and the ambient root's own config (#5418). Most drivers keep no account-level
    /// source and report none; an unreadable source yields what could be read.
    fn account_limits(
        &self,
        _environment: &ProviderEnvironment,
        _now_ms: u64,
    ) -> Vec<crate::runtime::consumption::AccountLimits> {
        Vec::new()
    }

    /// The directories this harness reads invokable skills from, and how its
    /// composer inserts one (#5531). Roots come from the ambient environment;
    /// `cwd` adds project skills when the host knows the pane's directory.
    fn skill_roots(
        &self,
        _environment: &ProviderEnvironment,
        _cwd: Option<&std::path::Path>,
    ) -> crate::runtime::skills::SkillRoots {
        crate::runtime::skills::SkillRoots::unsupported()
    }

    /// Best-effort model and effort choices for a launch (#5539): read from the
    /// provider where it keeps a list, else a maintained fallback, possibly empty.
    fn launch_choices(
        &self,
        _environment: &ProviderEnvironment,
    ) -> crate::runtime::launch_choices::LaunchChoices {
        crate::runtime::launch_choices::LaunchChoices::fallback(&[], &[])
    }

    /// Resolve an exact remembered source for foreground-owned collection.
    fn sampling_turn(
        &self,
        _session: &ProviderSessionId,
        _locator: Option<&str>,
        _environment: &ProviderEnvironment,
        _deadline: Instant,
    ) -> Option<TurnEnd> {
        None
    }

    fn encode_context(&self, text: &str) -> Option<String> {
        super::hook_protocol::encode_context(text)
    }

    /// The hook's host evidence, read within the hook's own `deadline`.
    fn host_evidence(&self, _deadline: Instant) -> Result<HostEvidence, LifecycleUnavailable> {
        Ok(HostEvidence::Unsupported)
    }

    /// The pane's main provider process for an independent hook: the nearest
    /// caller ancestor with no built-in provider above it up to the pane.
    fn observe_in_pane(
        &self,
        _runner: &dyn crate::process::CommandRunner,
        _caller_pid: u64,
        _pane_pid: u64,
        _deadline: Instant,
    ) -> Option<ProcessIncarnation> {
        None
    }

    /// Verify a live-key replacement on the same ancestry snapshot. A driver
    /// without an independent main-provider proof never permits it.
    fn proves_live_supersession(
        &self,
        _runner: &dyn crate::process::CommandRunner,
        _caller_pid: u64,
        _pane_pid: u64,
        _incoming: &ProcessIncarnation,
        _recorded: &ProcessIncarnation,
        _deadline: Instant,
    ) -> bool {
        false
    }

    fn observe_replacement(
        &self,
        _pane_pid: u64,
        _deadline: Instant,
    ) -> Option<ProcessIncarnation> {
        None
    }

    /// An exact independently verified foreground that this binding may stop
    /// to move its session. Shared servers and unsupported modes refuse.
    fn movable_process(
        &self,
        _runner: &dyn crate::process::CommandRunner,
        _binding: &tmt_core::binding::Binding,
        _preferences: &SessionPreferences,
        _deadline: Instant,
    ) -> Option<ProcessIncarnation> {
        None
    }

    fn mode(&self, _host: HostEvidence) -> Option<RuntimeMode> {
        None
    }

    /// A driver may recognize exact resume coordinates; the coordinator must
    /// independently prove the launch owner is still alive before admitting it.
    fn permits_owned_resume(
        &self,
        _preferences: &SessionPreferences,
        _session: &ProviderSessionId,
        _host: HostEvidence,
    ) -> bool {
        false
    }

    fn client_exit(
        &self,
        current: &BindingSessionState,
        key: ObservedSessionKey,
        owner: ProcessIncarnation,
        _preferences: &SessionPreferences,
    ) -> Option<BindingSessionState> {
        current.record_launched_exit(key, owner)
    }

    /// Whether this driver reads a state document of this version. A driver
    /// without the persistence interface reads none, so any stored state is
    /// discarded.
    fn reads_state(&self, _version: u16) -> bool {
        false
    }

    /// The model recorded in this driver's own state, for display only.
    fn state_model(&self, _state: &DriverState) -> Option<String> {
        None
    }

    /// The context usage recorded in this driver's own state, for display only.
    fn state_usage(&self, _state: &DriverState) -> Option<super::driver_state::Usage> {
        None
    }

    /// The last observed model recorded in this driver's own state.
    fn state_observed_model(
        &self,
        _state: &DriverState,
    ) -> Option<super::driver_state::ObservedModel> {
        None
    }

    /// Cumulative completed-request counters, never context-window size.
    fn state_consumption(&self, _state: &DriverState) -> Option<super::consumption::Consumption> {
        None
    }

    /// The counters as a sample carries them into history and `ls` (#5274): `state_consumption`
    /// plus what the 1024-byte remembered state cannot hold, today the account of the allowance
    /// windows. The remembered state itself never carries it.
    fn sampled_consumption(
        &self,
        state: &DriverState,
        _environment: &ProviderEnvironment,
    ) -> Option<super::consumption::Consumption> {
        self.state_consumption(state)
    }

    /// An admitted runtime may outlive its owned foreground client. None keeps
    /// the generic exact-child exit path; a value is the driver's disconnect state.
    fn disconnected(
        &self,
        _current: &BindingSessionState,
        _preferences: &SessionPreferences,
    ) -> Option<BindingSessionState> {
        None
    }
}

pub struct NoLifecycle;
impl RuntimeLifecycle for NoLifecycle {}

#[cfg(test)]
mod admission_tests {
    use super::*;
    #[test]
    fn plain_and_claude_activity_preserve_observed_bytes_without_evidence() {
        let current = BindingSessionState::default();
        let observed = ProcessIncarnation::new(991, "byte-exact-incarnation").unwrap();
        let session = ProviderSessionId::new("session").unwrap();
        let registry = crate::runtime::RuntimeRegistry::first_party();
        let claude = registry
            .lifecycle(&tmt_core::binding::session::HarnessId::new("claude").unwrap())
            .unwrap();
        for lifecycle in [&NoLifecycle as &dyn RuntimeLifecycle, claude] {
            let mapped = lifecycle
                .activity_process(
                    &current,
                    &observed,
                    &session,
                    HostEvidence::Unsupported,
                    Instant::now(),
                )
                .unwrap();
            assert_eq!(mapped.pid().to_le_bytes(), observed.pid().to_le_bytes());
            assert_eq!(
                mapped.start_identity().as_bytes(),
                observed.start_identity().as_bytes()
            );
            assert_eq!(current, BindingSessionState::default());
        }
    }

    #[test]
    fn plain_and_claude_lifecycle_admission_is_a_noop() {
        // No locator, payload decoding, process probe or deadline is required
        // by the default gate. Codex is the only driver overriding this method.
        assert!(
            NoLifecycle
                .wait_for_hook_admission(b"not a payload", Instant::now())
                .is_ok()
        );
        assert_eq!(NoLifecycle.hook_work_duration(), None);
        let registry = crate::runtime::RuntimeRegistry::first_party();
        let claude = registry
            .lifecycle(&tmt_core::binding::session::HarnessId::new("claude").unwrap())
            .unwrap();
        assert_eq!(claude.hook_work_duration(), None);
        assert!(
            claude
                .wait_for_hook_admission(b"not a payload", Instant::now())
                .is_ok()
        );
    }
}
