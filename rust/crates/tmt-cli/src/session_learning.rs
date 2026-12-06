//! Invocation-local coordination of stored startup evidence; no delivery authority.
use std::{
    cell::{Cell, RefCell},
    time::Instant,
};
use tmt_adapters::{
    config::ConfigPaths,
    process::{
        CommandFailure, CommandRunner, SupervisedProbeRunner,
        ancestry::{AncestryError, pinned_chain},
        runtime::{ProcessObservation, observe_runtime_process},
    },
    runtime::{
        hook_protocol::HookLaunch,
        lifecycle::{HostEvidence, LifecycleObservation, RuntimeLifecycle},
    },
    storage::{IdentityContextSnapshot, Storage, StorageError},
};
use tmt_core::{
    binding::{
        BindingRecords, BindingRepository,
        session::{
            HarnessId, RuntimeState, SessionTransition,
            launch::{
                LaunchObservation, LaunchStatus, PendingStart, SessionLearningDetail,
                SessionLearningDiagnostic, SessionLearningDigestEmpty, SessionLearningDigestStop,
                SessionLearningEvent, SessionLearningReason, SessionLearningStep,
                SessionLearningStop,
            },
        },
    },
    endpoint::ProcessIncarnation,
};

pub const ENVIRONMENT: &str = "TMT_LAUNCH_OBSERVATION";

const HOOK_STORAGE_PREFIX: &str = "tmt: hook storage failure ";
pub(super) const PANE_CONTEXT: &str = "pane-context-read";
const DEFER_OPEN: &str = "deferred-start-open";
const DEFER_WRITE: &str = "deferred-start-transaction";
const DEFER_CLOSE: &str = "deferred-start-close";
const DEFER_BINDING: &str = "deferred-start-binding";
const DEFER_OWNER: &str = "deferred-start-owner";
const DEFER_ANCESTRY: &str = "deferred-start-ancestry";
const DEFER_MODE: &str = "deferred-start-mode";
const DEFER_TRANSITION: &str = "deferred-start-transition";
pub(super) const SESSION_OPEN: &str = "session-start-open";
pub(super) const SESSION_WRITE: &str = "session-start-transaction";
pub(super) const SESSION_CLOSE: &str = "session-start-close";
pub(super) const SESSION_PREFERENCES: &str = "session-start-preferences";
pub(super) const SESSION_PRESET: &str = "session-start-preset";
pub(super) const SESSION_REFRESH: &str = "session-start-context-refresh";

pub(super) fn hook_debug_enabled() -> bool {
    std::env::var_os("TMT_HOOK_DEBUG").as_deref() == Some(std::ffi::OsStr::new("1"))
}

/// The worker owns the error and the parent exposes only this bounded record.
pub(super) fn worker_storage_failure(stderr: &[u8]) -> Option<&str> {
    std::str::from_utf8(stderr.get(..stderr.len().min(2048))?)
        .ok()?
        .lines()
        .find(|line| {
            let Some(fields) = line.strip_prefix(HOOK_STORAGE_PREFIX) else {
                return false;
            };
            let parts: Vec<_> = fields.split(' ').take(6).collect();
            let [operation, phase, class, code, allowance] = parts.as_slice() else {
                return false;
            };
            matches!(
                *operation,
                PANE_CONTEXT
                    | DEFER_OPEN
                    | DEFER_WRITE
                    | DEFER_CLOSE
                    | DEFER_BINDING
                    | DEFER_OWNER
                    | DEFER_ANCESTRY
                    | DEFER_MODE
                    | DEFER_TRANSITION
                    | SESSION_OPEN
                    | SESSION_WRITE
                    | SESSION_CLOSE
                    | SESSION_PREFERENCES
                    | SESSION_PRESET
                    | SESSION_REFRESH
            ) && matches!(*phase, "begin" | "commit" | "-")
                && (if *operation == DEFER_ANCESTRY {
                    matches!(
                        *class,
                        "probe-unavailable"
                            | "probe-deadline"
                            | "probe-error"
                            | "missing-membership"
                            | "order"
                            | "incarnation-mismatch"
                    )
                } else {
                    matches!(
                        *class,
                        "busy"
                            | "locked"
                            | "deadline"
                            | "refused"
                            | "io"
                            | "corrupt"
                            | "permission"
                            | "not-writable"
                            | "incompatible-schema"
                            | "migration"
                            | "unknown"
                            | "closed"
                    )
                })
                && (*code == "-" || code.parse::<u16>().is_ok())
                && matches!(*allowance, "spent" | "unspent" | "-")
        })
}

fn hook_storage_error_line(operation: &str, error: &StorageError) -> String {
    use std::error::Error;
    let sqlite = error.sqlite_extended_code();
    let mut io = false;
    let mut cause = error.source();
    while let Some(error) = cause {
        if error.is::<std::io::Error>() {
            io = true;
            break;
        }
        cause = error.source();
    }
    let class = match sqlite.map(|code| code & 0xff) {
        Some(5) => "busy",
        Some(6) => "locked",
        Some(10) => "io",
        _ if error.is_hook_allowance_spent() && sqlite.is_none() => "deadline",
        _ if io => "io",
        _ => error.code.as_str(),
    };
    let phase = match error.message.as_str() {
        "Begin binding transaction failed" => "begin",
        "Commit binding transaction failed" => "commit",
        _ => "-",
    };
    let code = sqlite.map_or_else(|| "-".into(), |code| code.to_string());
    let allowance = if error.is_hook_allowance_spent() {
        "spent"
    } else {
        "unspent"
    };
    format!("{HOOK_STORAGE_PREFIX}{operation} {phase} {class} {code} {allowance}")
}

pub(super) fn note_hook_storage_error(
    learning: Option<&Learning>,
    operation: &'static str,
    error: &StorageError,
) {
    if let Some(learning) =
        learning.filter(|learning| learning.is_binding() && hook_debug_enabled())
    {
        learning.note_hook_storage_failure(hook_storage_error_line(operation, error));
    }
}

pub(super) fn note_hook_storage_refusal(
    learning: Option<&Learning>,
    operation: &'static str,
    deadline: Instant,
) {
    let class = if Instant::now() >= deadline {
        "deadline"
    } else {
        "refused"
    };
    note_hook_refusal_class(learning, operation, class);
}

fn note_hook_refusal_class(
    learning: Option<&Learning>,
    operation: &'static str,
    class: &'static str,
) {
    if let Some(learning) =
        learning.filter(|learning| learning.is_binding() && hook_debug_enabled())
    {
        learning
            .note_hook_storage_failure(format!("{HOOK_STORAGE_PREFIX}{operation} - {class} - -"));
    }
}

fn deferred_ancestry_probe_class(error: &AncestryError, deadline_reached: bool) -> &'static str {
    match error {
        AncestryError::Unavailable if deadline_reached => "probe-deadline",
        AncestryError::Unavailable => "probe-unavailable",
        AncestryError::Command(error) if error.kind == CommandFailure::Timeout => "probe-deadline",
        AncestryError::Command(_) => "probe-error",
    }
}

/// One change to the stored diagnostic of a launch.
enum Update {
    /// Enter a step, dropping what the previous one stopped on.
    Stage(SessionLearningStep, Option<SessionLearningDetail>),
    /// Name what the current step stopped on.
    Note(SessionLearningDetail),
    /// End the current step with this reason, unless it already has a final one.
    Fail(SessionLearningReason),
}
/// What a hook run can do to the launch it reports to. A run learns this from its payload,
/// so it starts as `Unknown`.
#[derive(Clone, Copy, PartialEq, Eq)]
pub enum Role {
    /// The payload has not been read yet.
    Unknown,
    /// A lifecycle event: it can bind or end the session, so its progress is the launch's.
    Binding,
    /// A turn, prompt or activity event, or one nothing decodes: it cannot bind, and it keeps
    /// what an earlier run stored for a launch that is not admitted yet.
    Observer,
}
#[derive(Default, Clone)]
struct TerminalDiagnostic {
    step: Option<String>,
    detail: Option<String>,
    failure: Option<String>,
}
pub struct Learning {
    pub launch: HookLaunch,
    pub driver: HarnessId,
    paths: ConfigPaths,
    role: Cell<Role>,
    deferred: Cell<bool>,
    queued_capture: Cell<bool>,
    terminal: RefCell<TerminalDiagnostic>,
    // Process-local caches only, never persisted; every write retains its SQLite CAS/fence.
    verified_owner: RefCell<Option<ProcessIncarnation>>,
    settled: Cell<Option<bool>>,
    admitted_clean: Cell<bool>,
    hook_storage_failure: RefCell<Option<String>>,
}
impl Learning {
    fn with_role(launch: HookLaunch, driver: HarnessId, paths: ConfigPaths, role: Role) -> Self {
        Self {
            launch,
            driver,
            paths,
            role: Cell::new(role),
            deferred: Cell::new(false),
            queued_capture: Cell::new(false),
            terminal: RefCell::new(TerminalDiagnostic::default()),
            verified_owner: RefCell::new(None),
            settled: Cell::new(None),
            admitted_clean: Cell::new(false),
            hook_storage_failure: RefCell::new(None),
        }
    }
    pub fn capture(provider: &str) -> Option<Self> {
        let value = std::env::var(ENVIRONMENT).ok()?;
        if value.len() > 1024 {
            return None;
        }
        let launch: HookLaunch = serde_json::from_str(&value).ok()?;
        launch.valid().then_some(())?;
        Some(Self::with_role(
            launch,
            HarnessId::new(provider).ok()?,
            ConfigPaths::discover().ok()?,
            Role::Unknown,
        ))
    }
    fn note_hook_storage_failure(&self, line: String) {
        self.hook_storage_failure.borrow_mut().get_or_insert(line);
    }

    pub(super) fn take_hook_storage_failure(&self) -> Option<String> {
        self.hook_storage_failure.take()
    }

    /// Stop progress stages are transient and must never take the main writer.
    pub fn defer_stop(&self) {
        self.deferred.set(true);
    }
    pub fn capture_queued(&self) {
        self.queued_capture.set(true);
    }
    pub fn queued(&self) -> tmt_adapters::storage::hook_queue::CaptureLearning {
        let TerminalDiagnostic {
            step,
            detail,
            failure,
        } = self.terminal.borrow().clone();
        tmt_adapters::storage::hook_queue::CaptureLearning {
            launch: self.launch.clone(),
            provider: self.driver.as_str().into(),
            step,
            detail,
            failure,
        }
    }
    pub fn enqueue_terminal(&self, deadline: Instant) {
        if !self.deferred.get() || self.queued_capture.get() {
            return;
        }
        let follow_up = tmt_adapters::storage::hook_queue::CaptureFollowUp {
            learning: Some(self.queued()),
            ..Default::default()
        };
        let Ok(event) = tmt_adapters::storage::hook_queue::CaptureEvent::diagnostic(
            &self.paths.database,
            follow_up,
        ) else {
            return;
        };
        if let tmt_adapters::storage::hook_queue::CapturePublication::Unpublished(error) =
            crate::hook_flush_command::enqueue(&self.paths.database, &event, deadline)
            && error.code == tmt_adapters::storage::StorageErrorCode::IncompatibleSchema
        {
            Self::apply_queued(
                &self.queued(),
                &event,
                tmt_adapters::storage::hook_queue::CaptureResult::NotApplicable,
                deadline,
            );
        }
    }
    pub fn apply_queued(
        value: &tmt_adapters::storage::hook_queue::CaptureLearning,
        event: &tmt_adapters::storage::hook_queue::CaptureEvent,
        result: tmt_adapters::storage::hook_queue::CaptureResult,
        deadline: Instant,
    ) {
        let Ok(paths) = ConfigPaths::discover() else {
            return;
        };
        let Ok(driver) = HarnessId::new(&value.provider) else {
            return;
        };
        let learning = Self::with_role(value.launch.clone(), driver, paths, Role::Observer);
        let update = if result == tmt_adapters::storage::hook_queue::CaptureResult::NoAdmittedStart
        {
            Some(Update::Note(NO_ADMITTED_START))
        } else if let Some(detail) = value
            .detail
            .as_deref()
            .and_then(SessionLearningDetail::parse)
        {
            Some(
                if let Some(step) = value.step.as_deref().and_then(SessionLearningStep::parse) {
                    Update::Stage(step, Some(detail))
                } else {
                    Update::Note(detail)
                },
            )
        } else {
            value
                .failure
                .as_deref()
                .and_then(SessionLearningReason::parse)
                .map(Update::Fail)
        };
        if let Some(update) = update {
            let _ = learning.diagnostic_fenced(update, deadline, Some(event));
        } else {
            let _ = learning.succeeded_fenced(deadline, Some(event));
        }
    }

    /// Says what this run can do, once its payload is known.
    pub fn set_role(&self, role: Role) {
        self.role.set(role);
    }
    pub fn is_binding(&self) -> bool {
        self.role.get() == Role::Binding
    }
    pub fn verified_owner(&self) -> Option<ProcessIncarnation> {
        self.verified_owner.borrow().clone()
    }
    #[cfg(test)]
    pub(crate) fn with_verified_owner_for_test(provider: &str, owner: &ProcessIncarnation) -> Self {
        let paths = ConfigPaths {
            global_dir: std::path::PathBuf::new(),
            global_config: std::path::PathBuf::new(),
            local_config: std::path::PathBuf::new(),
            database: std::path::PathBuf::new(),
        };
        let learning = Self::with_role(
            HookLaunch {
                identity_id: "id".into(),
                binding_id: "binding".into(),
                owner_pid: owner.pid(),
                startup_input: true,
                owner_start: owner.start_identity().into(),
            },
            HarnessId::new(provider).unwrap(),
            paths,
            Role::Binding,
        );
        *learning.verified_owner.borrow_mut() = Some(owner.clone());
        learning
    }
    fn owner(&self, deadline: Instant) -> Result<ProcessIncarnation, ()> {
        self.owner_with(&SupervisedProbeRunner, deadline)
    }
    fn owner_with<R: CommandRunner>(
        &self,
        runner: &R,
        deadline: Instant,
    ) -> Result<ProcessIncarnation, ()> {
        if let Some(owner) = self.verified_owner.borrow().as_ref() {
            return Ok(owner.clone());
        }
        let owner = self.launch.owner().ok_or(())?;
        match observe_runtime_process(runner, owner.pid(), deadline).map_err(|_| ())? {
            ProcessObservation::Live(current) if current == owner => {
                *self.verified_owner.borrow_mut() = Some(owner.clone());
                Ok(owner)
            }
            _ => Err(()),
        }
    }
    /// Diagnostics select only a pre-existing launch row. An environment value
    /// never creates one or changes a runtime, preference or delivery decision.
    pub fn stage(&self, step: SessionLearningStep, deadline: Instant) -> Result<(), ()> {
        self.diagnostic(Update::Stage(step, None), deadline)
    }
    /// A stage that already knows why it will not go on.
    pub fn stage_detail(
        &self,
        step: SessionLearningStep,
        detail: SessionLearningDetail,
        deadline: Instant,
    ) -> Result<(), ()> {
        self.diagnostic(Update::Stage(step, Some(detail)), deadline)
    }
    /// Names what the current step stopped on, keeping its step and reason.
    pub fn note(&self, detail: SessionLearningDetail, deadline: Instant) -> Result<(), ()> {
        self.diagnostic(Update::Note(detail), deadline)
    }
    pub fn fail(&self, reason: SessionLearningReason, deadline: Instant) -> Result<(), ()> {
        self.diagnostic(Update::Fail(reason), deadline)
    }
    #[cfg(test)]
    pub(crate) fn stage_with<R: CommandRunner>(
        &self,
        runner: &R,
        step: SessionLearningStep,
        deadline: Instant,
    ) -> Result<(), ()> {
        self.diagnostic_fenced_with(runner, Update::Stage(step, None), deadline, None)
    }
    #[cfg(test)]
    pub(crate) fn note_with<R: CommandRunner>(
        &self,
        runner: &R,
        detail: SessionLearningDetail,
        deadline: Instant,
    ) -> Result<(), ()> {
        self.diagnostic_fenced_with(runner, Update::Note(detail), deadline, None)
    }
    #[cfg(test)]
    pub(crate) fn fail_with<R: CommandRunner>(
        &self,
        runner: &R,
        reason: SessionLearningReason,
        deadline: Instant,
    ) -> Result<(), ()> {
        self.diagnostic_fenced_with(runner, Update::Fail(reason), deadline, None)
    }
    fn diagnostic(&self, update: Update, deadline: Instant) -> Result<(), ()> {
        self.diagnostic_fenced(update, deadline, None)
    }
    fn diagnostic_fenced(
        &self,
        update: Update,
        deadline: Instant,
        event: Option<&tmt_adapters::storage::hook_queue::CaptureEvent>,
    ) -> Result<(), ()> {
        self.diagnostic_fenced_with(&SupervisedProbeRunner, update, deadline, event)
    }
    fn diagnostic_fenced_with<R: CommandRunner>(
        &self,
        runner: &R,
        update: Update,
        deadline: Instant,
        event: Option<&tmt_adapters::storage::hook_queue::CaptureEvent>,
    ) -> Result<(), ()> {
        if self.deferred.get() {
            let mut terminal = self.terminal.borrow_mut();
            match update {
                Update::Stage(_, None) => {}
                Update::Stage(step, Some(detail)) => {
                    terminal.step = Some(step.as_str().into());
                    terminal.detail = Some(detail.as_str().into());
                }
                Update::Note(detail) => terminal.detail = Some(detail.as_str().into()),
                Update::Fail(reason) => terminal.failure = Some(reason.as_str().into()),
            }
            return Ok(());
        }
        if let Some(has_diagnostic) = self.settled.get() {
            return if has_diagnostic { Ok(()) } else { Err(()) };
        }
        if matches!(update, Update::Stage(_, None)) {
            if self.settled.get().is_some() || self.admitted_clean.get() {
                return Ok(());
            }
        } else {
            self.admitted_clean.set(false);
        }
        let owner = self.owner_with(runner, deadline)?;
        // Diagnostics may drop under real contention, so Learning::fail tries once
        // within whatever budget remains without borrowing from HOOK_COMPLETION_RESERVE.
        let mut storage = if matches!(update, Update::Fail(_)) {
            Storage::open_hook_once(&self.paths.database, deadline)
        } else {
            Storage::open_hook(&self.paths.database, deadline)
        }
        .map_err(|_| ())?;
        // Avoid acquiring an IMMEDIATE write lock on stage checks when the launch is already
        // cleanly admitted or settled with a diagnostic (#6529).
        if matches!(update, Update::Stage(_, None))
            && let Some(observed) = storage
                .launch_observation(&self.launch.binding_id, &owner)
                .map_err(|_| ())?
            && observed.driver == self.driver
            && ((observed.status == LaunchStatus::Settled && observed.diagnostic.is_some())
                || (observed.status == LaunchStatus::Admitted && observed.diagnostic.is_none()))
        {
            match observed.status {
                LaunchStatus::Settled => self.settled.set(Some(true)),
                LaunchStatus::Admitted => self.admitted_clean.set(true),
                _ => {}
            }
            return storage.close().map_err(|_| ());
        }
        let operation = |records: &mut dyn BindingRecords<Error = StorageError>| {
            let Some(observed) = records.launch_observation(&self.launch.binding_id, &owner)?
            else {
                return Ok(false);
            };
            if observed.driver != self.driver {
                return Ok(false);
            }
            if observed.status == LaunchStatus::Settled {
                let has_diagnostic = observed.diagnostic.is_some();
                self.settled.set(Some(has_diagnostic));
                return Ok(has_diagnostic);
            }
            // Only a Digest Stop sets or clears its own reason on an admitted launch.
            if observed.status == LaunchStatus::Admitted && digest_owned(&observed) {
                return Ok(true);
            }

            // A run that cannot bind never overwrites what an earlier run stored for a launch
            // that is not admitted yet: the SessionStart refusal is the one worth reading.
            // Such a run names its own reason only when nothing more specific is stored.
            let keeps = self.role.get() != Role::Binding
                && observed.status != LaunchStatus::Admitted
                && observed.diagnostic.is_some();
            if keeps {
                let named = observed.diagnostic.is_some_and(|d| d.detail.is_some());
                if !matches!(update, Update::Note(_)) || named {
                    return Ok(true);
                }
            }
            if observed.status == LaunchStatus::Admitted && matches!(update, Update::Stage(_, None))
            {
                if no_admitted_start(&observed) {
                    let mut next = observed.clone();
                    next.diagnostic = None;
                    return records.set_launch_observation(&observed, &next);
                }
                if observed.diagnostic.is_none() {
                    self.admitted_clean.set(true);
                    return Ok(true);
                }
            }
            let mut next = observed.clone();
            let previous = observed
                .diagnostic
                .unwrap_or(SessionLearningDiagnostic::new(
                    SessionLearningStep::Input,
                    SessionLearningReason::NotAdmitted,
                ));
            next.diagnostic = Some(match update {
                Update::Stage(step, detail) => SessionLearningDiagnostic {
                    step,
                    reason: if observed.status == LaunchStatus::Admitted {
                        SessionLearningReason::InProgress
                    } else {
                        SessionLearningReason::NotAdmitted
                    },
                    detail,
                },
                Update::Note(detail)
                    if detail == NO_ADMITTED_START && observed.status == LaunchStatus::Admitted =>
                {
                    SessionLearningDiagnostic {
                        step: SessionLearningStep::Storage,
                        reason: SessionLearningReason::NotAdmitted,
                        detail: Some(detail),
                    }
                }
                Update::Note(detail) => SessionLearningDiagnostic {
                    detail: Some(detail),
                    ..previous
                },
                Update::Fail(reason) => SessionLearningDiagnostic {
                    reason: if matches!(
                        previous.reason,
                        SessionLearningReason::NotAdmitted | SessionLearningReason::InProgress
                    ) {
                        reason
                    } else {
                        previous.reason
                    },
                    ..previous
                },
            });
            records.set_launch_observation(&observed, &next)
        };
        let result = match event {
            Some(event) => storage.update_hook_capture_learning(event, operation),
            None => storage.with_binding_transaction::<_, StorageError>(operation),
        }
        .map_err(|_| ());
        let closed = storage.close().map_err(|_| ());
        match result {
            Ok(true) => closed,
            _ => Err(()),
        }
    }

    pub fn succeeded(&self, deadline: Instant) -> Result<(), ()> {
        self.succeeded_fenced(deadline, None)
    }
    #[cfg(test)]
    pub(crate) fn succeeded_with<R: CommandRunner>(
        &self,
        runner: &R,
        deadline: Instant,
    ) -> Result<(), ()> {
        self.succeeded_fenced_with(runner, deadline, None)
    }
    fn succeeded_fenced(
        &self,
        deadline: Instant,
        event: Option<&tmt_adapters::storage::hook_queue::CaptureEvent>,
    ) -> Result<(), ()> {
        self.succeeded_fenced_with(&SupervisedProbeRunner, deadline, event)
    }
    fn succeeded_fenced_with<R: CommandRunner>(
        &self,
        runner: &R,
        deadline: Instant,
        event: Option<&tmt_adapters::storage::hook_queue::CaptureEvent>,
    ) -> Result<(), ()> {
        if self.deferred.get() || self.settled.get().is_some() || self.admitted_clean.get() {
            return Ok(());
        }
        let owner = self.owner_with(runner, deadline)?;
        let mut storage = Storage::open_hook(&self.paths.database, deadline).map_err(|_| ())?;
        let operation = |records: &mut dyn BindingRecords<Error = StorageError>| {
            let Some(observed) = records.launch_observation(&self.launch.binding_id, &owner)?
            else {
                return Ok(false);
            };
            if observed.driver != self.driver {
                return Ok(false);
            }
            if observed.status == LaunchStatus::Settled {
                self.settled.set(Some(observed.diagnostic.is_some()));
                return Ok(true);
            }
            if observed.status != LaunchStatus::Admitted
                || observed.diagnostic.is_none()
                || digest_owned(&observed)
                || no_admitted_start(&observed)
            {
                return Ok(true);
            }
            let mut next = observed.clone();
            next.diagnostic = None;
            records.set_launch_observation(&observed, &next)
        };
        let result = match event {
            Some(event) => storage.update_hook_capture_learning(event, operation),
            None => storage.with_binding_transaction::<_, StorageError>(operation),
        }
        .map_err(|_| ());
        let closed = storage.close().map_err(|_| ());
        match result {
            Ok(true) => closed,
            _ => Err(()),
        }
    }

    /// Names why a Digest Stop on this admitted launch ended with no output. It probes no
    /// process: the refused check may be the owner's own start identity, and a fixed token
    /// on a pre-existing admitted row is the only write.
    pub fn digest_stop(
        &self,
        stop: SessionLearningDigestStop,
        deadline: Instant,
    ) -> Result<(), ()> {
        self.digest_outcome(Some(stop.diagnostic()), deadline)
    }
    /// Names an empty boundary while references were due (#5459). Evidence only: it never
    /// replaces a stored refusal, which keeps its own priority until a Digest delivers.
    pub fn digest_empty(
        &self,
        empty: SessionLearningDigestEmpty,
        deadline: Instant,
    ) -> Result<(), ()> {
        self.digest_outcome(Some(empty.diagnostic()), deadline)
    }
    /// A delivered Digest Stop clears the reason or evidence an earlier one stored.
    pub fn digest_delivered(&self, deadline: Instant) -> Result<(), ()> {
        self.digest_outcome(None, deadline)
    }
    fn digest_outcome(
        &self,
        diagnostic: Option<SessionLearningDiagnostic>,
        deadline: Instant,
    ) -> Result<(), ()> {
        let owner = self.launch.owner().ok_or(())?;
        let mut storage = Storage::open_hook(&self.paths.database, deadline).map_err(|_| ())?;
        let result = storage
            .with_binding_transaction::<_, StorageError>(|records| {
                let Some(observed) = records.launch_observation(&self.launch.binding_id, &owner)?
                else {
                    return Ok(false);
                };
                if observed.driver != self.driver || observed.status != LaunchStatus::Admitted {
                    return Ok(false);
                }
                if diagnostic.is_none() && !digest_owned(&observed) {
                    return Ok(true);
                }
                let evidence = |d: &Option<SessionLearningDiagnostic>| {
                    d.is_some_and(|d| {
                        matches!(d.detail, Some(SessionLearningDetail::DigestEmpty(_)))
                    })
                };
                if evidence(&diagnostic) && digest_stopped(&observed) {
                    return Ok(true);
                }
                let mut next = observed.clone();
                next.diagnostic = diagnostic;
                records.set_launch_observation(&observed, &next)
            })
            .map_err(|_| ());
        let closed = storage.close().map_err(|_| ());
        match result {
            Ok(true) => closed,
            _ => Err(()),
        }
    }

    pub fn ended(
        &self,
        stored: &IdentityContextSnapshot,
        process: &ProcessIncarnation,
        event: &dyn LifecycleObservation,
        deadline: Instant,
    ) -> Result<bool, ()> {
        let binding = stored.entry.binding.as_ref().ok_or(())?;
        let owner = self.owner(deadline)?;
        if binding.id != self.launch.binding_id || binding.identity_id != self.launch.identity_id {
            return Err(());
        }
        let mut storage = Storage::open_hook(&self.paths.database, deadline).map_err(|_| ())?;
        let result = storage
            .with_binding_transaction::<_, StorageError>(|records| {
                if records
                    .entry_by_id(&binding.identity_id)?
                    .and_then(|entry| entry.binding)
                    .as_ref()
                    != Some(binding)
                {
                    return Ok(false);
                }
                let Some(observed) = records.launch_observation(&binding.id, &owner)? else {
                    return Ok(false);
                };
                let Some(pending) = observed.pending.as_ref().filter(|pending| {
                    pending.process == *process && pending.session == *event.session()
                }) else {
                    return Ok(false);
                };
                if observed.status != LaunchStatus::Pending || observed.driver != self.driver {
                    return Ok(false);
                }
                let mut next = observed.clone();
                let mut ended = pending.clone();
                ended.transition = SessionTransition::Ended;
                next.pending = Some(ended);
                next.diagnostic = Some(SessionLearningDiagnostic::new(
                    SessionLearningStep::Storage,
                    SessionLearningReason::LaunchEnded,
                ));
                records.set_launch_observation(&observed, &next)
            })
            .map_err(|_| ());
        let closed = storage.close().map_err(|_| ());
        result.and_then(|changed| closed.map(|()| changed))
    }

    /// Retain the single early start only after the ordinary main-provider
    /// verification. The pending row itself never admits or remembers anything.
    pub fn defer(
        &self,
        stored: &IdentityContextSnapshot,
        process: &ProcessIncarnation,
        host: HostEvidence,
        event: &dyn LifecycleObservation,
        lifecycle: &dyn RuntimeLifecycle,
        deadline: Instant,
    ) -> Result<bool, ()> {
        if !matches!(host, HostEvidence::Independent { .. }) {
            return Ok(false);
        }
        let refused = |operation| note_hook_storage_refusal(Some(self), operation, deadline);
        let binding = stored
            .entry
            .binding
            .as_ref()
            .ok_or_else(|| refused(DEFER_BINDING))?;
        let owner = self.owner(deadline).map_err(|()| refused(DEFER_OWNER))?;
        if binding.id != self.launch.binding_id || binding.identity_id != self.launch.identity_id {
            refused(DEFER_BINDING);
            return Err(());
        }
        if binding.session.state == RuntimeState::Running
            && binding.session.launch_owner.as_ref() == Some(&owner)
            && binding
                .session
                .key
                .as_ref()
                .is_some_and(|key| &key.incarnation == process)
        {
            return Ok(false);
        }
        let ancestry_refused = |class| note_hook_refusal_class(Some(self), DEFER_ANCESTRY, class);
        let chain =
            pinned_chain(&SupervisedProbeRunner, process.pid(), deadline).map_err(|error| {
                ancestry_refused(deferred_ancestry_probe_class(
                    &error,
                    Instant::now() >= deadline,
                ));
            })?;
        let provider = chain
            .position(process.pid())
            .ok_or_else(|| ancestry_refused("missing-membership"))?;
        let launch = chain
            .position(owner.pid())
            .ok_or_else(|| ancestry_refused("missing-membership"))?;
        if provider >= launch {
            ancestry_refused("order");
            return Err(());
        }
        if chain.links()[provider].process != *process || chain.links()[launch].process != owner {
            ancestry_refused("incarnation-mismatch");
            return Err(());
        }
        let mode = lifecycle.mode(host).ok_or_else(|| refused(DEFER_MODE))?;
        let previous = stored
            .preferences
            .remembered
            .as_ref()
            .filter(|r| r.harness == self.driver)
            .and_then(|r| r.state.as_ref());
        let now = tmt_adapters::request_runtime::wall_time_ms();
        let pending = PendingStart {
            process: process.clone(),
            transition: event
                .transition()
                .ok_or_else(|| refused(DEFER_TRANSITION))?,
            session: event.session().clone(),
            mode,
            state: event.launch_state(previous, process, self.launch.startup_input, now),
            observed_at_ms: now,
        };
        let mut storage = Storage::open_hook(&self.paths.database, deadline).map_err(|error| {
            note_hook_storage_error(Some(self), DEFER_OPEN, &error);
        })?;
        let result = storage
            .with_binding_transaction::<_, StorageError>(|records| {
                if records
                    .entry_by_id(&binding.identity_id)?
                    .and_then(|entry| entry.binding)
                    .as_ref()
                    != Some(binding)
                    || records.session_preferences(&binding.identity_id)? != stored.preferences
                {
                    return Ok(Deferral::Refused);
                }
                let Some(observed) = records.launch_observation(&binding.id, &owner)? else {
                    return Ok(Deferral::Refused);
                };
                if observed.driver != self.driver || !records.launch_preferences_match(&observed)? {
                    return Ok(Deferral::Refused);
                }
                // A start after an end in an admitted launch (Claude /clear, Codex resume) is
                // past the early-start window; ordinary admission records it (#7245).
                if observed.status == LaunchStatus::Admitted {
                    return Ok(Deferral::Admitted);
                }
                if now >= observed.expires_at_ms
                    || !matches!(
                        observed.status,
                        LaunchStatus::Intent | LaunchStatus::Pending
                    )
                {
                    return Ok(Deferral::Refused);
                }
                if let Some(previous) = &observed.pending {
                    if previous.process == pending.process
                        && previous.session == pending.session
                        && previous.transition == pending.transition
                    {
                        return Ok(Deferral::Deferred);
                    }
                    settle(
                        records,
                        &observed,
                        LaunchStatus::Settled,
                        Some(SessionLearningDiagnostic::new(
                            SessionLearningStep::Storage,
                            SessionLearningReason::Conflict,
                        )),
                    )?;
                    return Ok(Deferral::Refused);
                }
                let mut next = observed.clone();
                next.status = LaunchStatus::Pending;
                next.pending = Some(pending);
                next.diagnostic = Some(SessionLearningDiagnostic::new(
                    SessionLearningStep::Storage,
                    SessionLearningReason::NotAdmitted,
                ));
                Ok(if records.set_launch_observation(&observed, &next)? {
                    Deferral::Deferred
                } else {
                    Deferral::Refused
                })
            })
            .map_err(|error| {
                note_hook_storage_error(Some(self), DEFER_WRITE, &storage.hook_allowance(error));
            });
        let closed = storage.close().map_err(|error| {
            note_hook_storage_error(Some(self), DEFER_CLOSE, &error);
        });
        match result {
            Ok(Deferral::Deferred) => closed.map(|()| true),
            Ok(Deferral::Admitted) => closed.map(|()| false),
            Ok(Deferral::Refused) => {
                refused(DEFER_WRITE);
                Err(())
            }
            Err(()) => Err(()),
        }
    }
}

/// What `Learning::defer` did with an early start.
enum Deferral {
    /// Held as the launch's pending start.
    Deferred,
    /// The launch is already admitted: ordinary admission decides the start.
    Admitted,
    Refused,
}

#[cfg(test)]
pub(crate) const PRINTED_HINTS: &[crate::cli_style_tests::HintSpec] = &[
    crate::cli_style_tests::HintSpec::core(
        "No {driver} hook has arrived yet. Install its hooks, then send the agent a prompt in its pane. Install with: tmt setup {driver}",
        &[""],
        &[("{driver}", "claude")],
    ),
    crate::cli_style_tests::HintSpec::core(
        "No {driver} hook has arrived yet. Launch with `tmt run <name> {driver}` for hooks, then send the agent a prompt in its pane.",
        &["`"],
        &[("{driver}", "pi")],
    ),
];

/// The launch intent is untouched: no hook of this launch has reached Core, not even one it
/// stopped on (that one leaves a detail).
fn no_hook_yet(observed: &LaunchObservation) -> bool {
    observed.status == LaunchStatus::Intent
        && observed.diagnostic.as_ref().is_some_and(|diagnostic| {
            diagnostic.step == SessionLearningStep::Input
                && diagnostic.reason == SessionLearningReason::NotAdmitted
                && diagnostic.detail.is_none()
        })
}

fn digest_stopped(observed: &LaunchObservation) -> bool {
    observed
        .diagnostic
        .is_some_and(|d| matches!(d.detail, Some(SessionLearningDetail::DigestStop(_))))
}

/// A Digest Stop's own refusal or empty-boundary evidence, which only a Digest Stop changes.
fn digest_owned(observed: &LaunchObservation) -> bool {
    observed.diagnostic.is_some_and(|d| {
        matches!(
            d.detail,
            Some(SessionLearningDetail::DigestStop(_) | SessionLearningDetail::DigestEmpty(_))
        )
    })
}

const NO_ADMITTED_START: SessionLearningDetail = SessionLearningDetail::Stopped(
    SessionLearningEvent::Stop,
    SessionLearningStop::NoAdmittedStart,
);

fn no_admitted_start(observed: &LaunchObservation) -> bool {
    observed.diagnostic.and_then(|diagnostic| diagnostic.detail) == Some(NO_ADMITTED_START)
}

/// Called only inside the same writer transaction as session admission/settlement.
pub fn settle(
    records: &mut dyn BindingRecords<Error = StorageError>,
    observed: &LaunchObservation,
    status: LaunchStatus,
    diagnostic: Option<SessionLearningDiagnostic>,
) -> Result<(), StorageError> {
    let mut next = observed.clone();
    next.status = status;
    next.pending = None;
    next.diagnostic = diagnostic;
    if records.set_launch_observation(observed, &next)? {
        Ok(())
    } else {
        Err(StorageError::new(
            tmt_adapters::storage::StorageErrorCode::Unknown,
            "The session-learning observation changed while committing admission",
        ))
    }
}

pub fn finish_records(
    records: &mut dyn BindingRecords<Error = StorageError>,
    binding: &str,
    owner: &ProcessIncarnation,
    diagnostic: Option<SessionLearningDiagnostic>,
) -> Result<(), StorageError> {
    if let Some(observed) = records.launch_observation(binding, owner)?
        && observed.status != LaunchStatus::Settled
    {
        let diagnostic = if observed.status == LaunchStatus::Admitted {
            None
        } else {
            diagnostic
                .or(observed.diagnostic.filter(|diagnostic| {
                    *diagnostic == crate::run_command::admission::FOREGROUND_UNVERIFIED
                }))
                .or(Some(SessionLearningDiagnostic::new(
                    SessionLearningStep::Storage,
                    SessionLearningReason::LaunchEnded,
                )))
        };
        settle(records, &observed, LaunchStatus::Settled, diagnostic)?;
    }
    Ok(())
}
pub fn finish_launch(
    storage: &mut Storage,
    binding: &str,
    owner: &ProcessIncarnation,
    diagnostic: Option<SessionLearningDiagnostic>,
) -> Result<(), StorageError> {
    storage.with_binding_transaction(|records| finish_records(records, binding, owner, diagnostic))
}

#[derive(Debug)]
pub struct LearningView {
    pub step: &'static str,
    pub reason: &'static str,
    pub detail: Option<&'static str>,
    pub next_step: String,
    /// Whether the launch is not admitted. An admitted turn/Digest Stop diagnostic is not.
    pub unbound: bool,
}

const DIGEST_STOP_NEXT_STEP: &str = "Nothing to do now; the next turn end tries the Digest again.";
const NO_ADMITTED_START_NEXT_STEP: &str = "Check the provider's start/stop hook ordering.";
pub fn view(
    storage: &Storage,
    binding: Option<&tmt_core::binding::Binding>,
    identity: &tmt_core::identity::Identity,
    preferences: &tmt_core::binding::session::SessionPreferences,
) -> Result<Option<LearningView>, StorageError> {
    let Some(binding) = binding else {
        return Ok(None);
    };
    let Some(observed) =
        storage.session_learning(&binding.id, tmt_adapters::request_runtime::wall_time_ms())?
    else {
        return Ok(None);
    };
    Ok(from_observation(observed, identity, preferences))
}

fn from_observation(
    observed: LaunchObservation,
    identity: &tmt_core::identity::Identity,
    preferences: &tmt_core::binding::session::SessionPreferences,
) -> Option<LearningView> {
    // An admitted session still shows a dropped final or a Digest Stop's own reason.
    let admitted = observed.status == LaunchStatus::Admitted;
    let missing_start = no_admitted_start(&observed);
    if admitted && !digest_stopped(&observed) && !missing_start {
        return None;
    }
    observed.diagnostic.map(|diagnostic| LearningView {
        step: diagnostic.step.as_str(),
        reason: diagnostic.reason.as_str(),
        detail: diagnostic.detail.map(SessionLearningDetail::as_str),
        next_step: if admitted && missing_start {
            NO_ADMITTED_START_NEXT_STEP.to_owned()
        } else if admitted {
            DIGEST_STOP_NEXT_STEP.to_owned()
        } else if no_hook_yet(&observed) {
            // No hook of this launch arrived at all: the provider's hooks are missing, or, as
            // agy does, it reports its session only at the first prompt (#6444).
            if tmt_core::driver::descriptor::named(observed.driver.as_str()).is_some_and(|d| {
                d.hooks
                    .is_some_and(tmt_core::driver::descriptor::HookFormat::is_per_launch)
            }) {
                format!(
                    "No {driver} hook has arrived yet. Launch with `tmt run <name> {driver}` for hooks, then send the agent a prompt in its pane.",
                    driver = observed.driver.as_str()
                )
            } else {
                format!(
                    "No {driver} hook has arrived yet. Install its hooks, then send the agent a prompt in its pane. Install with: tmt setup {driver}",
                    driver = observed.driver.as_str()
                )
            }
        } else {
            tmt_core::binding::session::launch::session_learning_recovery(
                identity,
                &observed.driver,
                preferences,
            )
        },
        unbound: !admitted,
    })
}
pub fn identity_view(
    storage: &Storage,
    identity: &tmt_core::identity::Identity,
    preferences: &tmt_core::binding::session::SessionPreferences,
) -> Result<Option<LearningView>, StorageError> {
    Ok(storage
        .identity_session_learning(&identity.id, tmt_adapters::request_runtime::wall_time_ms())?
        .and_then(|(_, observed)| from_observation(observed, identity, preferences)))
}

impl LearningView {
    /// The one warning a listing or show gives, for one named identity or for its own.
    pub fn warning(&self, name: Option<&str>) -> String {
        let whose = name
            .map(|name| format!(" for '{name}'"))
            .unwrap_or_default();
        if self.unbound {
            format!(
                "The provider session{whose} was not recorded ({}). Resume may be unavailable.",
                self.cause()
            )
        } else if self.detail == Some(NO_ADMITTED_START.as_str()) {
            format!(
                "The last Stop{whose} had no admitted start ({}).",
                self.cause()
            )
        } else {
            format!(
                "The last Digest Stop{whose} ended without the Digest ({}).",
                self.cause()
            )
        }
    }
    /// `step: reason`, with what the step stopped on when it is known.
    pub fn cause(&self) -> String {
        match self.detail {
            Some(detail) => format!("{}: {}, {detail}", self.step, self.reason),
            None => format!("{}: {}", self.step, self.reason),
        }
    }
}

pub fn document(view: &LearningView) -> serde_json::Value {
    let mut document =
        serde_json::json!({"step":view.step,"reason":view.reason,"nextStep":view.next_step});
    if let Some(detail) = view.detail {
        document["detail"] = detail.into();
    }
    document
}

#[cfg(test)]
pub(crate) mod tests;

#[cfg(test)]
mod launcher_tests;
