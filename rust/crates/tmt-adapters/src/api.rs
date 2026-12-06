//! Versioned local process protocol. Resource owners retain admission and encoding.

mod agent_skills;
mod changes;
mod consumption;
mod digest;
mod dispatch;
mod drivers;
mod extensions;
mod forms;
mod identities;
mod identity_hooks;
mod notes;
mod orchestration;
mod pane;
mod references;
mod requests;
mod responses;
mod rooms;
#[cfg(test)]
mod session_tests;
mod shell;
mod skills;
mod terminal;
pub mod terminal_send;
mod timeline;
mod user;
pub use user::configured_person;

use crate::{
    config::{ConfigFiles, ConfigPaths},
    request_history::ListQuery,
    skill_installation,
    storage::{Storage, StorageError},
};
use serde::Deserialize;
use serde_json::{json, value::RawValue};
use tmt_core::{
    dispatch::DispatchInput, identity::Identity, identity_hooks::IdentityHook, room::RoomWrite,
};

// Preserve the canonical message limit even when every byte is JSON-escaped.
pub const INPUT_LIMIT: usize = crate::dispatch::INPUT_LIMIT + 4096;
pub const OUTPUT_LIMIT: usize = 12 * 1_048_576 + 65_536;
const OPS: &[&str] = &[
    "orchestration.read",
    "orchestration.write",
    "orchestration.job.run",
    "tick.status",
    "digest.receiving.sync",
    "digest.wake.step",
    "digest.policy.set",
    "digest.policy.clear",
    "digest.policy.show",
    "digest.checklist.dueNow",
    "digest.checklist.flush",
    "digest.stats.show",
    "digest.checklist.read",
    "digest.checklist.history",
    "digest.checklist.claim",
    "digest.checklist.settle",
    "digest.wakeTurns",
    "capabilities",
    "storage.root",
    "workspace.capture",
    "changes.cursor",
    "requests.list",
    "requests.show",
    "keptReplies.list",
    "keptReplies.show",
    "keptReplies.remove",
    "keptReplies.add",
    "requests.sendNow",
    "requests.ack",
    "responses.recent",
    "responses.timeline",
    "pane.screen",
    "terminal.stream",
    "terminal.resume",
    "terminal.relaunch",
    "terminal.open",
    "terminal.run",
    "terminal.list",
    "terminal.rename",
    "terminal.read",
    "terminal.close",
    "terminalSends.list",
    "terminalSends.answer",
    "terminal.command.target",
    "terminal.command.run",
    "terminal.command.keep",
    "terminal.saved.list",
    "terminal.saved.get",
    "terminal.saved.move",
    "terminal.saved.remove",
    "terminal.saved.openShell",
    "shell.run",
    "forms.list",
    "forms.answer",
    "dispatch.show",
    "dispatch.create",
    "rooms.write",
    "rooms.retire",
    "rooms.roster",
    "notes.read",
    "identityHooks.register",
    "identityHooks.pending",
    "identityHooks.attempt",
    "identityHooks.ack",
    "skills.install",
    "skills.remove",
    "skills.list",
    "references.resolve",
    "identities.status",
    "identity.meta.apply",
    "identity.rename",
    "identity.stop",
    "identity.remove",
    "user.identity",
    "user.person",
    "consumption.history",
    "consumption.changes",
    "consumption.retired",
    "consumption.limits",
    "drivers.models",
    "extensions.uses",
];

#[derive(Debug)]
pub struct Fault {
    code: &'static str,
    message: std::borrow::Cow<'static, str>,
    storage_access: Option<(StorageError, &'static str)>,
    detail: Option<Box<FaultDetail>>,
}

/// A fault's one resource-specific field beside `code` and `message`.
#[derive(Debug)]
enum FaultDetail {
    MetadataConflicts(tmt_core::identity_metadata::MetadataConflicts),
    /// For an `identity.stop` refusal: whether a TERM or KILL was, or may have been, sent.
    Signalled(bool),
    TerminalOpenId(String),
}
impl Fault {
    pub fn new(code: &'static str, message: &'static str) -> Self {
        Self {
            code,
            message: message.into(),
            storage_access: None,
            detail: None,
        }
    }
    /// A fault whose message names the specific skill, path or owner.
    pub fn detailed(code: &'static str, message: String) -> Self {
        Self {
            code,
            message: message.into(),
            storage_access: None,
            detail: None,
        }
    }
    pub fn unavailable() -> Self {
        Self::new(
            "API_UNAVAILABLE",
            "Operation could not be confirmed. For a write, inspect its operation receipt or current revision before retrying.",
        )
    }
    pub(super) fn with_storage_open(self, error: StorageError) -> Self {
        self.with_storage_access(error, "No API operation was performed.")
    }
    pub(super) fn with_storage_access(mut self, error: StorageError, effect: &'static str) -> Self {
        self.storage_access = Some((error, effect));
        self
    }

    /// Public CLI presentation consumes the typed cause; other API consumers
    /// retain the existing resource-specific fault envelope.
    pub fn take_storage_access(&mut self) -> Option<(StorageError, &'static str)> {
        self.storage_access.take()
    }

    pub(super) fn with_metadata_conflicts(
        mut self,
        current: tmt_core::identity_metadata::MetadataConflicts,
    ) -> Self {
        self.detail = Some(Box::new(FaultDetail::MetadataConflicts(current)));
        self
    }

    pub(super) fn with_signalled(mut self, signalled: bool) -> Self {
        self.detail = Some(Box::new(FaultDetail::Signalled(signalled)));
        self
    }

    pub(super) fn terminal_open_unconfirmed(message: String, terminal_id: String) -> Self {
        let mut fault = Self::detailed("TERMINAL_OPEN_UNCONFIRMED", message);
        fault.detail = Some(Box::new(FaultDetail::TerminalOpenId(terminal_id)));
        fault
    }

    pub fn status(&self) -> u8 {
        if self.code == "METADATA_CONFLICT" {
            5
        } else {
            1
        }
    }

    pub fn code(&self) -> &'static str {
        self.code
    }
    pub fn message(&self) -> &str {
        &self.message
    }

    pub fn encode(&self) -> Vec<u8> {
        let mut error = json!({"code":self.code,"message":self.message});
        match self.detail.as_deref() {
            Some(FaultDetail::MetadataConflicts(current)) => error["current"] = json!(current),
            Some(FaultDetail::Signalled(signalled)) => error["signalled"] = json!(signalled),
            Some(FaultDetail::TerminalOpenId(id)) => error["terminalId"] = json!(id),
            None => (),
        }
        if self.code == "API_VERSION_UNSUPPORTED" {
            error["supported"] = json!({"min":1,"max":1});
        }
        serde_json::to_vec(&json!({"error":error})).expect("bounded error")
    }
}
fn invalid() -> Fault {
    Fault::new(
        "API_INPUT_INVALID",
        "Invalid operation, fields or bounded input.",
    )
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Envelope {
    version: u64,
    operation: String,
    #[serde(default)]
    identity: Option<String>,
    /// `"anonymous"`: no writer identity, as the CLI without `--identity`.
    #[serde(default)]
    originator: Option<String>,
    input: Box<RawValue>,
}
/// Local originator selection. Saved IDs never fall back to display names.
pub enum DispatchIdentity {
    Explicit(String),
    SavedId(String),
}

pub enum Request {
    TickStatus,
    Orchestration(Box<crate::orchestration::OrchReadQuery>),
    OrchestrationWrite(Box<crate::orchestration::OrchWriteQuery>),
    JobRun {
        identity: Option<DispatchIdentity>,
        input: Box<crate::orchestration::JobRunDocument>,
    },
    Digest(Box<digest::Operation>),
    Capabilities,
    ConsumptionLimits,
    /// Read-only: best-effort model and effort choices per AI tool.
    DriverModels,
    ConversationTimeline {
        identity_id: String,
        limit: u64,
        before: Option<u64>,
    },
    RecentResponses {
        identity_id: String,
        limit: u64,
        before: Option<u64>,
    },
    PaneScreen {
        identity_id: String,
    },
    /// Read-only: the skills one member's agent can invoke.
    AgentSkills {
        identity_id: String,
        if_stamp: Option<String>,
    },
    TerminalStream {
        identity_id: String,
    },
    /// Continues a built-in member stopped by job control.
    TerminalResume {
        identity_id: String,
    },
    /// Starts a program on an ended built-in member's kept terminal.
    TerminalRelaunch {
        identity_id: String,
        kind: crate::pty::protocol::RelaunchKind,
    },
    /// Submits one confirmed command to the current member launch's idle extra shell.
    TerminalRun {
        identity_id: String,
        terminal_id: String,
        command: String,
    },
    /// One line into a member's extra terminal (#7184). Built only by `tmt terminal send`
    /// from its own caller evidence; no JSON operation decodes it.
    TerminalSend {
        sender_id: String,
        terminal_id: String,
        line: String,
    },
    /// The lines waiting for the person's Allow or Deny.
    TerminalSendsList,
    /// The person's Allow or Deny for one waiting line.
    TerminalSendsAnswer {
        send_id: String,
        allow: bool,
        /// Where the person answered: a short label the client gives (a Remote device's name).
        via: Option<String>,
    },
    /// Opens an extra terminal under a member on any host (#6301).
    TerminalOpen {
        identity_id: String,
    },
    /// Read-only: a member's extra terminals, after its binding check.
    TerminalList {
        identity_id: String,
    },
    /// Read-only: several members' extra terminals from one scan, without a host probe.
    TerminalListMany {
        identity_ids: Vec<String>,
    },
    /// Read-only: the open provider forms, of one identity or all (#6424).
    FormsList {
        identity_id: Option<String>,
    },
    /// Checks an answer against an open form; no provider takes one yet.
    FormsAnswer {
        form_id: String,
        answer: forms::Answer,
    },
    /// Changes the display name held by one live extra terminal.
    TerminalRename {
        terminal_id: String,
        name: Option<String>,
    },
    /// Read-only: one live extra terminal's visible screen as plain text.
    TerminalRead {
        terminal_id: String,
    },
    /// Closes one extra terminal, ending a running program only with `force`.
    TerminalClose {
        terminal_id: String,
        force: bool,
    },
    SavedTerminal(Box<shell::SavedTerminalRequest>),
    ShellRun {
        identity_id: String,
        command: String,
    },
    ConsumptionHistory {
        identities: Vec<String>,
        windows: Vec<u64>,
        max_buckets: u64,
        include_retired: bool,
        through_ms: Option<u64>,
    },
    /// Read-only: retired identities with rollup evidence after `from_ms` (#4283).
    ConsumptionRetired {
        from_ms: u64,
    },
    /// Read-only: the identities whose usage changed since a usage cursor (#6364).
    ConsumptionChanges {
        since: u64,
        windows: Vec<u64>,
        max_buckets: u64,
    },
    /// Read-only: the selected data directory, without opening storage.
    StorageRoot,
    /// Advisory capture of recorded native server incarnations only.
    WorkspaceCapture,
    /// Read-only: the durable change cursor.
    ChangeCursor,
    History(ListQuery),
    Detail(String),
    KeptReplies(requests::KeptOperation),
    /// Types one held or waiting message now; the envelope identity is the caller.
    SendNow {
        identity: Option<DispatchIdentity>,
        request_id: String,
    },
    /// Acknowledges what answered the envelope identity's messages.
    Acknowledge {
        identity: Option<DispatchIdentity>,
        items: Vec<(String, u64)>,
    },
    Receipt(String),
    Dispatch {
        /// `None` is the anonymous originator.
        identity: Option<DispatchIdentity>,
        input: DispatchInput,
    },
    Room {
        /// `None` is the anonymous originator.
        identity: Option<String>,
        id: String,
        input: RoomWrite,
    },
    RoomRetire {
        /// `None` is the anonymous originator.
        identity: Option<String>,
        id: String,
        expected_revision: u64,
    },
    Notes(String),
    Roster {
        room: String,
        prefix: Option<String>,
    },
    /// Identity-retirement hooks, always scoped to the named consumer.
    HookRegister(IdentityHook),
    HookPending {
        consumer: String,
        limit: usize,
    },
    HookAttempt(IdentityHook),
    HookAck(IdentityHook),
    /// Extension-owned skills; the caller has obtained the user's consent.
    SkillsInstall {
        owner: String,
        skills: Vec<skill_installation::OwnedSkill>,
        force: bool,
    },
    SkillsRemove {
        owner: String,
        skills: Option<Vec<String>>,
    },
    /// Read-only states of identities and rooms named by UUID.
    References {
        identities: Vec<String>,
        rooms: Vec<String>,
    },
    /// Read-only self-reported statuses of identities named by UUID.
    IdentityStatuses {
        identities: Vec<String>,
    },
    IdentityRename {
        identity_id: String,
        expected_name: String,
        name: String,
    },
    /// The verified stop of one exact UUID while its name is unchanged.
    IdentityStop {
        identity_id: String,
        expected_name: String,
        close: bool,
    },
    /// The guarded removal of one exact UUID while its name is unchanged.
    IdentityRemove {
        identity_id: String,
        expected_name: String,
    },
    MetadataApply {
        identity_id: String,
        changes: tmt_core::identity_metadata::MetadataChanges,
    },
    /// The person's saved identity (#513); created and marked on first use.
    UserIdentity,
    UserPerson,
    /// Read-only availability of an optional use of another extension.
    ExtensionUse {
        extension: String,
        feature: String,
    },
}

/// Bound on UUIDs per `references.resolve` call, identities and rooms together.
const REFERENCE_LIMIT: usize = 256;

pub fn decode(body: &str) -> Result<Request, Fault> {
    if body.len() > INPUT_LIMIT {
        return Err(invalid());
    }
    let wire: Envelope = serde_json::from_str(body).map_err(|_| invalid())?;
    if wire.version != 1 {
        return Err(Fault::new(
            "API_VERSION_UNSUPPORTED",
            "Unsupported API major version.",
        ));
    }
    // API v1 `input` is a JSON object for every operation (#7163). serde would bind a struct
    // from an array by position, so an array or any other value is refused here, once.
    if !wire.input.get().trim_start().starts_with('{') {
        return Err(invalid());
    }
    let input = wire.input.get().as_bytes();
    let writing = matches!(
        wire.operation.as_str(),
        "dispatch.create"
            | "orchestration.job.run"
            | "rooms.write"
            | "rooms.retire"
            | "requests.sendNow"
            | "requests.ack"
    );
    // Originator-attributed writes name exactly one identity or `"anonymous"`.
    // Other operations, including metadata target mutations, name neither.
    let anonymous = match wire.originator.as_deref() {
        None => false,
        Some("anonymous") => true,
        Some(_) => return Err(invalid()),
    };
    let valid_originator = if writing {
        wire.identity.is_some() != anonymous
    } else {
        wire.identity.is_none() && !anonymous
    };
    if !valid_originator
        || wire
            .identity
            .as_ref()
            .is_some_and(|id| id.trim().is_empty() || id.len() > 256)
    {
        return Err(invalid());
    }
    Ok(match wire.operation.as_str() {
        "orchestration.read" => Request::Orchestration(Box::new(
            crate::orchestration::decode_orch_query(input).map_err(|_| invalid())?,
        )),
        "orchestration.write" => Request::OrchestrationWrite(Box::new(
            crate::orchestration::decode_orch_write(input).map_err(|_| invalid())?,
        )),
        "capabilities"
            if serde_json::from_slice::<serde_json::Value>(input).is_ok_and(|v| v == json!({})) =>
        {
            Request::Capabilities
        }
        "tick.status"
            if serde_json::from_slice::<serde_json::Value>(input).is_ok_and(|v| v == json!({})) =>
        {
            Request::TickStatus
        }
        "storage.root"
            if serde_json::from_slice::<serde_json::Value>(input).is_ok_and(|v| v == json!({})) =>
        {
            Request::StorageRoot
        }
        "consumption.limits"
            if serde_json::from_slice::<serde_json::Value>(input).is_ok_and(|v| v == json!({})) =>
        {
            Request::ConsumptionLimits
        }
        "drivers.models"
            if serde_json::from_slice::<serde_json::Value>(input).is_ok_and(|v| v == json!({})) =>
        {
            Request::DriverModels
        }
        "workspace.capture"
            if serde_json::from_slice::<serde_json::Value>(input).is_ok_and(|v| v == json!({})) =>
        {
            Request::WorkspaceCapture
        }
        "changes.cursor"
            if serde_json::from_slice::<serde_json::Value>(input).is_ok_and(|v| v == json!({})) =>
        {
            Request::ChangeCursor
        }
        "user.identity"
            if serde_json::from_slice::<serde_json::Value>(input).is_ok_and(|v| v == json!({})) =>
        {
            Request::UserIdentity
        }
        "user.person"
            if serde_json::from_slice::<serde_json::Value>(input).is_ok_and(|v| v == json!({})) =>
        {
            Request::UserPerson
        }
        op if op.starts_with("digest.") => digest::decode(op, input)?,
        "requests.list" => Request::History(requests::decode_list(input)?),
        "requests.show" => Request::Detail(requests::decode_show(input)?),
        "keptReplies.list" | "keptReplies.show" | "keptReplies.remove" | "keptReplies.add" => {
            Request::KeptReplies(requests::decode_kept(&wire.operation, input)?)
        }
        "requests.sendNow" => Request::SendNow {
            identity: wire.identity.map(DispatchIdentity::Explicit),
            request_id: requests::decode_show(input)?,
        },
        "requests.ack" => Request::Acknowledge {
            identity: wire.identity.map(DispatchIdentity::Explicit),
            items: requests::decode_ack(input)?,
        },
        "responses.recent" => responses::decode(input)?,
        "responses.timeline" => timeline::decode(input)?,
        "pane.screen" => pane::decode(input)?,
        "terminal.stream" => terminal::decode(input)?,
        "terminal.resume" => terminal::decode_resume(input)?,
        "terminal.relaunch" => terminal::decode_relaunch(input)?,
        "terminal.open" => terminal::decode_open(input)?,
        "terminal.run" => terminal::decode_run(input)?,
        "terminal.list" => terminal::decode_list(input)?,
        "terminal.close" => terminal::decode_close(input)?,
        "terminal.rename" => terminal::decode_rename(input)?,
        "terminal.read" => terminal::decode_read(input)?,
        "terminalSends.list" => terminal_send::decode_list(input)?,
        "terminalSends.answer" => terminal_send::decode_answer(input)?,
        "terminal.command.target"
        | "terminal.command.run"
        | "terminal.command.keep"
        | "terminal.saved.list"
        | "terminal.saved.get"
        | "terminal.saved.move"
        | "terminal.saved.remove"
        | "terminal.saved.openShell" => shell::decode_saved(&wire.operation, input)?,
        "shell.run" => shell::decode(input)?,
        "forms.list" => forms::decode_list(input)?,
        "forms.answer" => forms::decode_answer(input)?,
        "dispatch.show" => Request::Receipt(dispatch::decode_show(input)?),
        "orchestration.job.run" => Request::JobRun {
            identity: wire.identity.map(DispatchIdentity::Explicit),
            input: Box::new(
                crate::orchestration::JobRunDocument::decode(input).map_err(|_| invalid())?,
            ),
        },
        "dispatch.create" => Request::Dispatch {
            identity: wire.identity.map(DispatchIdentity::Explicit),
            input: dispatch::decode_create(input)?,
        },
        "rooms.write" => rooms::decode_write(wire)?,
        "rooms.retire" => rooms::decode_retire(wire)?,
        "rooms.roster" => rooms::decode_roster(input)?,
        "identityHooks.register" => Request::HookRegister(identity_hooks::hook(input)?),
        "identityHooks.attempt" => Request::HookAttempt(identity_hooks::hook(input)?),
        "identityHooks.ack" => Request::HookAck(identity_hooks::hook(input)?),
        "references.resolve" => references::decode(input)?,
        "identities.status" => identities::decode(input)?,
        "identity.meta.apply" => identities::decode_metadata(input)?,
        "identity.rename" => identities::decode_rename(input)?,
        "identity.stop" => identities::decode_stop(input)?,
        "identity.remove" => identities::decode_remove(input)?,
        "consumption.history" => consumption::decode(input)?,
        "consumption.changes" => consumption::decode_changes(input)?,
        "consumption.retired" => consumption::decode_retired(input)?,
        "extensions.uses" => extensions::decode(input)?,
        "identityHooks.pending" => identity_hooks::decode_pending(input)?,
        "skills.install" => skills::decode_install(input)?,
        "skills.remove" => skills::decode_remove(input)?,
        "skills.list" => agent_skills::decode(input)?,
        "notes.read" => notes::decode(input)?,
        _ => return Err(invalid()),
    })
}

pub fn capabilities() -> Vec<u8> {
    serde_json::to_vec(&json!({"version":1,"supported":{"min":1,"max":1},"operations":OPS,"limits":{"inputBytes":INPUT_LIMIT,"outputBytes":OUTPUT_LIMIT},"commands":["identity","list","room","x","reply","result","notes"],"session":{"framing":"ndjson","terminalCommandOutput":true}})).expect("constant capabilities")
}

fn identity(storage: &mut Storage, selector: &str) -> Result<String, Fault> {
    Ok(identity_entry(storage, selector)?.id)
}

fn identity_entry(storage: &mut Storage, selector: &str) -> Result<Identity, Fault> {
    let found = storage
        .resolve_identity(selector)
        .map_err(|_| Fault::unavailable())?;
    found.ok_or_else(|| {
        Fault::new(
            "NAME_NOT_FOUND",
            "Explicit originator identity was not found.",
        )
    })
}

pub const SESSION_STALE: &str = "API_SESSION_STALE";

impl Request {
    /// Correlation for an explicitly tagged Keep on the framed session.
    pub fn keep_reply_tag(&self) -> Option<u64> {
        match self {
            Self::SavedTerminal(request) => request.keep_reply_tag(),
            _ => None,
        }
    }
}

pub type CommandProgress<'a> =
    dyn FnMut(&[u8], std::time::Instant, &dyn Fn() -> bool) -> std::io::Result<()> + 'a;

/// One invocation owns this connection. Request admission and settings are never cached.
pub struct Session {
    paths: ConfigPaths,
    storage: Option<Storage>,
    saved_command: shell::SavedCommandSession,
}
impl Session {
    pub fn new(paths: ConfigPaths) -> Self {
        Self {
            paths,
            storage: None,
            saved_command: Default::default(),
        }
    }
    pub fn paths(&self) -> &ConfigPaths {
        &self.paths
    }
    pub fn validate_schema(&self) -> Result<(), Fault> {
        if let Some(storage) = &self.storage {
            let version = storage.schema_version().map_err(|_| Fault::unavailable())?;
            if version != Storage::compiled_schema_version() {
                return Err(Fault::new(
                    SESSION_STALE,
                    "Core storage changed schema; reopen the API session with the current executable.",
                ));
            }
        }
        Ok(())
    }
    pub fn execute(&mut self, request: Request) -> Result<Vec<u8>, Fault> {
        self.execute_with_lifeline(request, None)
    }
    pub fn execute_with_lifeline(
        &mut self,
        request: Request,
        lifeline: Option<std::os::fd::BorrowedFd<'_>>,
    ) -> Result<Vec<u8>, Fault> {
        self.execute_with_progress(request, lifeline, None)
    }

    pub fn execute_with_progress(
        &mut self,
        request: Request,
        lifeline: Option<std::os::fd::BorrowedFd<'_>>,
        progress: Option<&mut CommandProgress<'_>>,
    ) -> Result<Vec<u8>, Fault> {
        self.validate_schema()?;
        let pending = self.run(request, lifeline, progress);
        if let Some(storage) = &self.storage {
            storage.flush_observations();
        }
        let body = pending?;
        if body.len() > OUTPUT_LIMIT {
            return Err(Fault::new(
                "API_OUTPUT_TOO_LARGE",
                "Response exceeds the API bound; request a smaller page.",
            ));
        }
        Ok(body)
    }
    pub fn close(mut self) -> Result<(), Fault> {
        if let Some(mut storage) = self.storage.take() {
            storage.close().map_err(|_| Fault::unavailable())?;
        }
        Ok(())
    }
    fn run(
        &mut self,
        request: Request,
        lifeline: Option<std::os::fd::BorrowedFd<'_>>,
        progress: Option<&mut CommandProgress<'_>>,
    ) -> Result<Vec<u8>, Fault> {
        let paths = &self.paths;
        if matches!(request, Request::Capabilities) {
            return Ok(capabilities());
        }
        if matches!(request, Request::TickStatus) {
            let value =
                crate::tick::status(&paths.global_dir, crate::request_runtime::wall_time_ms())
                    .map_err(|e| Fault::detailed(e.code(), e.to_string()))?;
            return serde_json::to_vec(&value).map_err(|_| Fault::unavailable());
        }
        if matches!(request, Request::StorageRoot) {
            let root = crate::config::normalize(
                &std::path::absolute(&paths.global_dir).map_err(|_| Fault::unavailable())?,
            );
            let root = root.to_str().ok_or_else(Fault::unavailable)?;
            return serde_json::to_vec(&json!({"dataRoot": root}))
                .map_err(|_| Fault::unavailable());
        }
        if matches!(request, Request::ConsumptionLimits) {
            return consumption::limits(&paths.global_dir);
        }
        if let Request::TerminalRename { terminal_id, name } = &request {
            return terminal::rename(paths, terminal_id, name.as_deref());
        }
        if let Request::TerminalRead { terminal_id } = &request {
            return terminal::read(paths, terminal_id);
        }
        if let Request::TerminalClose { terminal_id, force } = &request {
            return terminal::close(paths, terminal_id, *force);
        }
        if matches!(request, Request::DriverModels) {
            return drivers::models();
        }
        if matches!(request, Request::WorkspaceCapture) {
            let report =
                crate::workspace::capture_recorded(paths).map_err(|_| Fault::unavailable())?;
            return serde_json::to_vec(&report).map_err(|_| Fault::unavailable());
        }
        if let Request::SkillsInstall {
            owner,
            skills,
            force,
        } = request
        {
            return skills::install(&paths.global_dir, &owner, &skills, force);
        }
        if let Request::SkillsRemove { owner, skills } = request {
            return skills::remove(&paths.global_dir, &owner, skills);
        }
        if let Request::ExtensionUse { extension, feature } = request {
            let prefix = crate::native_install::default_install_prefix()
                .map_err(|_| Fault::unavailable())?;
            return extensions::uses(&prefix, &extension, &feature);
        }
        // Delivery uses configured input delay and the user identity the `user.name` setting; reads
        // do not depend on unrelated config.
        let settings = if matches!(
            request,
            Request::Dispatch { .. }
                | Request::TerminalSend { .. }
                | Request::JobRun { .. }
                | Request::SendNow { .. }
                | Request::UserIdentity
                | Request::UserPerson
                | Request::KeptReplies(_)
                | Request::History(crate::request_history::ListQuery::Conversation(_))
        ) || matches!(&request, Request::Digest(operation) if matches!(**operation, digest::Operation::Flush { .. }))
        {
            Some(
                ConfigFiles {
                    paths: paths.clone(),
                }
                .load()
                .map_err(|_| Fault::new("CONFIG_ERROR", "Could not load delivery settings."))?
                .settings,
            )
        } else {
            None
        };
        if self.storage.is_none() {
            let storage = Storage::open(&paths.database).map_err(|error| {
                if matches!(&request, Request::Notes(_)) {
                    notes::open_fault(error)
                } else {
                    Fault::unavailable().with_storage_open(error)
                }
            })?;
            self.storage = Some(storage);
            self.validate_schema()?;
        }
        let storage = self.storage.as_mut().expect("opened storage");
        match request {
            Request::Notes(id) => notes::read(paths, storage, id),
            Request::Capabilities
            | Request::TickStatus
            | Request::StorageRoot
            | Request::ConsumptionLimits
            | Request::DriverModels
            | Request::TerminalClose { .. }
            | Request::TerminalRename { .. }
            | Request::TerminalRead { .. }
            | Request::WorkspaceCapture
            | Request::ExtensionUse { .. }
            | Request::SkillsInstall { .. }
            | Request::SkillsRemove { .. } => unreachable!("handled before storage"),
            Request::ConversationTimeline {
                identity_id,
                limit,
                before,
            } => timeline::read(storage, &identity_id, limit, before),
            Request::RecentResponses {
                identity_id,
                limit,
                before,
            } => responses::recent(storage, &identity_id, limit, before),
            Request::PaneScreen { identity_id } => pane::screen(storage, &identity_id),
            Request::AgentSkills {
                identity_id,
                if_stamp,
            } => agent_skills::list(paths, storage, &identity_id, if_stamp.as_deref()),
            Request::TerminalStream { identity_id } => terminal::stream(storage, &identity_id),
            Request::TerminalResume { identity_id } => terminal::resume(storage, &identity_id),
            Request::TerminalRelaunch { identity_id, kind } => {
                terminal::relaunch(paths, storage, &identity_id, kind)
            }
            Request::TerminalOpen { identity_id } => terminal::open(paths, storage, &identity_id),
            Request::TerminalRun {
                identity_id,
                terminal_id,
                command,
            } => terminal::run(paths, storage, &identity_id, &terminal_id, &command),
            Request::TerminalSend {
                sender_id,
                terminal_id,
                line,
            } => terminal_send::send(
                paths,
                storage,
                settings.as_ref().expect("terminal send settings"),
                &sender_id,
                &terminal_id,
                &line,
            ),
            Request::TerminalSendsList => terminal_send::list(paths, storage),
            Request::TerminalSendsAnswer {
                send_id,
                allow,
                via,
            } => terminal_send::answer(paths, storage, &send_id, allow, via.as_deref()),
            Request::SavedTerminal(request) => shell::execute_saved(
                paths,
                storage,
                *request,
                &mut self.saved_command,
                lifeline,
                progress,
            ),
            Request::ShellRun {
                identity_id,
                command,
            } => shell::run(storage, &identity_id, &command, lifeline),
            Request::TerminalList { identity_id } => terminal::list(paths, storage, &identity_id),
            Request::TerminalListMany { identity_ids } => {
                terminal::list_many(paths, storage, &identity_ids)
            }
            Request::FormsList { identity_id } => forms::list(storage, identity_id.as_deref()),
            Request::FormsAnswer { form_id, answer } => forms::answer(storage, &form_id, &answer),
            Request::ConsumptionHistory {
                identities,
                windows,
                max_buckets,
                include_retired,
                through_ms,
            } => consumption::history(
                storage,
                identities,
                windows,
                max_buckets,
                include_retired,
                through_ms,
            ),
            Request::ConsumptionChanges {
                since,
                windows,
                max_buckets,
            } => consumption::changes(storage, since, windows, max_buckets),
            Request::ConsumptionRetired { from_ms } => consumption::retired(storage, from_ms),
            Request::Digest(operation) => digest::execute(
                storage,
                *operation,
                std::time::Duration::from_secs_f64(
                    settings
                        .as_ref()
                        .map_or(0.0, |settings| settings.paste_enter_delay_ms / 1000.0),
                ),
            ),
            Request::ChangeCursor => changes::cursor(storage),
            Request::Orchestration(query) => orchestration::read(storage, *query),
            Request::OrchestrationWrite(query) => orchestration::write(storage, *query),
            Request::Roster { room, prefix } => rooms::roster(storage, room, prefix),
            Request::References { identities, rooms } => {
                references::resolve(storage, identities, rooms)
            }
            Request::IdentityStatuses { identities } => identities::status(storage, identities),
            Request::IdentityRename {
                identity_id,
                expected_name,
                name,
            } => identities::rename(storage, &identity_id, &expected_name, &name),
            Request::IdentityStop {
                identity_id,
                expected_name,
                close,
            } => identities::stop(storage, paths, &identity_id, &expected_name, close),
            Request::IdentityRemove {
                identity_id,
                expected_name,
            } => identities::remove(storage, paths, &identity_id, &expected_name),
            Request::MetadataApply {
                identity_id,
                changes,
            } => identities::apply_metadata(storage, &identity_id, &changes),
            Request::UserIdentity => user::identity(
                storage,
                settings.as_ref().expect("user identity settings"),
                crate::user::login_name().as_deref(),
            ),
            Request::UserPerson => user::person(
                storage,
                settings.as_ref().expect("user person settings"),
                crate::user::login_name().as_deref(),
            ),
            Request::HookRegister(hook) => identity_hooks::register(storage, hook),
            Request::HookPending { consumer, limit } => {
                identity_hooks::pending(storage, consumer, limit)
            }
            Request::HookAttempt(hook) => identity_hooks::attempt(storage, hook),
            Request::HookAck(hook) => identity_hooks::ack(storage, hook),
            Request::History(query) => requests::list_history(storage, query, settings.as_ref()),
            Request::Detail(id) => requests::show_request(storage, id),
            Request::KeptReplies(operation) => requests::kept(
                storage,
                settings.as_ref().expect("kept reply settings"),
                operation,
            ),
            Request::SendNow {
                identity: selector,
                request_id,
            } => requests::send_now(storage, selector, &request_id, settings),
            Request::Acknowledge {
                identity: selector,
                items,
            } => requests::acknowledge(storage, selector, items),
            Request::Receipt(id) => dispatch::show_receipt(storage, id),
            Request::Room {
                identity: selector,
                id,
                input,
            } => rooms::write(storage, selector, id, input),
            Request::RoomRetire {
                identity: selector,
                id,
                expected_revision,
            } => rooms::retire(storage, selector, id, expected_revision),
            Request::JobRun { identity, input } => orchestration::run_job(
                storage,
                identity,
                *input,
                settings.expect("job execution settings"),
            ),
            Request::Dispatch {
                identity: selector,
                input,
            } => dispatch::create_dispatch(storage, selector, input, settings),
        }
    }
}

pub fn execute(paths: &ConfigPaths, request: Request) -> Result<Vec<u8>, Fault> {
    let mut session = Session::new(paths.clone());
    let pending = session.execute(request);
    let closed = session.close();
    let body = pending?;
    closed?;
    Ok(body)
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::Value;

    #[test]
    fn shell_run_admits_only_a_bounded_script_and_exact_identity() {
        let id = "11111111-1111-4111-8111-111111111111";
        let request =
            |input| json!({"version":1,"operation":"shell.run","input":input}).to_string();
        assert!(decode(&request(json!({"identityId":id,"command":"pwd"}))).is_ok());
        assert!(decode(&request(json!({"identityId":id,"command":"cd src\n\tpwd"}))).is_ok());
        assert!(
            decode(&request(
                json!({"identityId":id,"command":"x".repeat(4096)})
            ))
            .is_ok()
        );
        assert!(capabilities_list().contains(&"shell.run".to_owned()));
        for input in [
            json!({"identityId":"missing","command":"pwd"}),
            json!({"identityId":id,"command":""}),
            json!({"identityId":id,"command":"a\rb"}),
            json!({"identityId":id,"command":" \n\t"}),
            json!({"identityId":id,"command":"x".repeat(4097)}),
            json!({"identityId":id,"command":"a\u{202e}b"}),
            json!({"identityId":id,"command":"pwd","cwd":"/tmp"}),
        ] {
            assert!(decode(&request(input)).is_err());
        }
    }

    #[test]
    fn recent_responses_default_and_explicit_limit_are_admitted_without_an_originator() {
        let id = "11111111-1111-4111-8111-111111111111";
        for input in [
            json!({"identityId": id}),
            json!({"identityId": id, "limit": 1}),
            json!({"identityId": id, "limit": 10}),
            json!({"identityId": id, "limit": 50, "before": 7}),
        ] {
            let body = json!({"version": 1, "operation": "responses.recent", "input": input});
            assert!(decode(&body.to_string()).is_ok(), "{body}");
        }
        assert!(capabilities_list().contains(&"responses.recent".to_owned()));
        for input in [
            json!({"identityId": id, "limit": 0}),
            json!({"identityId": id, "limit": 51}),
            json!({"identityId": id, "before": -1}),
            json!({"identityId": id, "before": null}),
            json!({"identityId": id, "limit": null}),
            json!({"identityId": "Ada"}),
            json!({"identityId": id, "extra": true}),
        ] {
            let body = json!({"version": 1, "operation": "responses.recent", "input": input});
            assert_eq!(
                decode(&body.to_string()).err().unwrap().code(),
                "API_INPUT_INVALID"
            );
        }
        let body = json!({"version": 1, "operation": "responses.recent", "identity": "Ada", "input": {"identityId": id}});
        assert_eq!(
            decode(&body.to_string()).err().unwrap().code(),
            "API_INPUT_INVALID"
        );
    }

    #[test]
    fn storage_root_reports_selected_directory_without_creating_or_opening_state() {
        let directory = crate::test_support::TestDirectory::new();
        let selected = directory.path.join("selected-data");
        let paths = ConfigPaths::resolve(
            &directory.path,
            &directory.path,
            Some(&selected),
            Some(&directory.path.join("ignored-xdg")),
        );
        let request = || decode(r#"{"version":1,"operation":"storage.root","input":{}}"#).unwrap();
        let body = execute(&paths, request()).unwrap();
        assert_eq!(
            serde_json::from_slice::<Value>(&body).unwrap(),
            json!({"dataRoot": selected})
        );
        assert!(
            !selected.exists(),
            "discovery must not create the data directory"
        );
        assert_eq!(std::fs::read_dir(&directory.path).unwrap().count(), 0);

        // Existing invalid core files cannot affect discovery and remain untouched.
        std::fs::create_dir(&selected).unwrap();
        std::fs::write(&paths.database, b"not a SQLite database").unwrap();
        std::fs::write(&paths.global_config, b"not JSON").unwrap();
        assert_eq!(execute(&paths, request()).unwrap(), body);
        assert_eq!(
            std::fs::read(&paths.database).unwrap(),
            b"not a SQLite database"
        );
        assert_eq!(std::fs::read(&paths.global_config).unwrap(), b"not JSON");
        assert_eq!(std::fs::read_dir(&selected).unwrap().count(), 2);
        assert!(capabilities_list().contains(&"storage.root".to_owned()));
        assert!(
            serde_json::from_slice::<Value>(&capabilities())
                .unwrap()
                .get("dataRoot")
                .is_none()
        );
    }

    /// #7163: API v1 `input` is an object. An array is refused for every operation, including
    /// the ones whose fields are all optional, and a non-empty array never binds by position.
    #[test]
    fn an_array_input_is_refused_for_every_operation() {
        let refused = |body: &str| {
            matches!(
                decode(body),
                Err(Fault {
                    code: "API_INPUT_INVALID",
                    ..
                })
            )
        };
        for operation in ["forms.list", "references.resolve", "terminal.saved.list"] {
            let object = format!(r#"{{"version":1,"operation":"{operation}","input":{{}}}}"#);
            assert!(decode(&object).is_ok(), "{operation} accepts an object");
            let array = format!(r#"{{"version":1,"operation":"{operation}","input":[]}}"#);
            assert!(refused(&array), "{operation}");
        }
        let positional = r#"{"version":1,"operation":"references.resolve","input":[["00000000-0000-4000-8000-000000000001"],[]]}"#;
        assert!(refused(positional), "{positional}");
        for operation in capabilities_list() {
            for input in ["[]", " [{}]", "null", "1", r#""text""#] {
                let body = format!(
                    r#"{{"version":1,"operation":"{operation}","identity":"A","input":{input}}}"#
                );
                assert!(refused(&body), "{body}");
            }
        }
    }

    #[test]
    fn storage_root_requires_empty_input_and_no_originator() {
        for body in [
            r#"{"version":1,"operation":"storage.root","input":{"path":"/tmp"}}"#,
            r#"{"version":1,"operation":"storage.root","input":null}"#,
            r#"{"version":1,"operation":"storage.root","input":[]}"#,
            r#"{"version":1,"operation":"storage.root","identity":"Ada","input":{}}"#,
            r#"{"version":1,"operation":"storage.root","originator":"anonymous","input":{}}"#,
            r#"{"version":1,"operation":"storage.root","input":{},"extra":true}"#,
        ] {
            assert!(
                matches!(
                    decode(body),
                    Err(Fault {
                        code: "API_INPUT_INVALID",
                        ..
                    })
                ),
                "{body}"
            );
        }
    }

    #[test]
    fn storage_free_reads_are_listed_and_require_empty_input_and_no_originator() {
        for operation in ["consumption.limits", "drivers.models"] {
            assert!(capabilities_list().contains(&operation.to_owned()));
            let decoded = decode(&format!(
                r#"{{"version":1,"operation":"{operation}","input":{{}}}}"#
            ));
            assert!(
                matches!(
                    (operation, decoded),
                    ("consumption.limits", Ok(Request::ConsumptionLimits))
                        | ("drivers.models", Ok(Request::DriverModels))
                ),
                "{operation}"
            );
            for body in [
                r#""input":{"driver":"claude"}"#,
                r#""input":null"#,
                r#""input":[]"#,
                r#""identity":"Ada","input":{}"#,
                r#""originator":"anonymous","input":{}"#,
                r#""input":{},"extra":true"#,
            ] {
                let body = format!(r#"{{"version":1,"operation":"{operation}",{body}}}"#);
                assert!(
                    matches!(
                        decode(&body),
                        Err(Fault {
                            code: "API_INPUT_INVALID",
                            ..
                        })
                    ),
                    "{body}"
                );
            }
        }
    }

    #[test]
    fn storage_root_makes_a_selected_relative_path_absolute_without_canonicalizing() {
        let directory = crate::test_support::TestDirectory::new();
        let paths = ConfigPaths::resolve(
            &directory.path,
            &directory.path,
            Some(std::path::Path::new("missing-parent/../selected-data")),
            None,
        );
        let body = execute(&paths, Request::StorageRoot).unwrap();
        let result: Value = serde_json::from_slice(&body).unwrap();
        let expected = std::env::current_dir().unwrap().join("selected-data");
        assert_eq!(result, json!({"dataRoot": expected}));
        assert_eq!(std::fs::read_dir(&directory.path).unwrap().count(), 0);
    }

    #[test]
    fn version_and_nested_admission_preserve_strict_resource_decoders() {
        let bad = [
            r#"{"version":1,"operation":"rooms.write","identity":"A","input":{"roomId":"00000000-0000-4000-8000-000000000001","room":{"expectedRevision":0,"name":"A","name":"B","memberIds":[]}}}"#,
            r#"{"version":1,"operation":"capabilities","identity":"A","input":{}}"#,
            r#"{"version":1,"operation":"notes.read","input":{"identityId":"../../notes"}}"#,
            r#"{"version":1,"operation":"requests.list","input":{"limit":1}}"#,
            r#"{"version":1,"operation":"unknown","input":{}}"#,
        ];
        for body in bad {
            assert!(matches!(
                decode(body),
                Err(Fault {
                    code: "API_INPUT_INVALID",
                    ..
                })
            ));
        }
        let error = decode(r#"{"version":2,"operation":"capabilities","input":{}}"#)
            .err()
            .unwrap();
        assert_eq!(
            serde_json::from_slice::<serde_json::Value>(&error.encode()).unwrap()["error"]["supported"],
            json!({"min":1,"max":1})
        );
    }

    #[test]
    fn identity_hooks_are_scoped_to_their_consumer_and_keep_lifecycle_semantics() {
        let directory = crate::test_support::TestDirectory::new();
        let paths = ConfigPaths::resolve(
            &directory.path,
            &directory.path,
            Some(&directory.path),
            None,
        );
        let call = |operation: &str,
                    input: serde_json::Value|
         -> Result<serde_json::Value, String> {
            let body = json!({"version": 1, "operation": operation, "input": input}).to_string();
            let request = decode(&body).map_err(|fault| fault.code.to_owned())?;
            execute(&paths, request)
                .map(|bytes| serde_json::from_slice(&bytes).unwrap())
                .map_err(|fault| fault.code.to_owned())
        };
        let active = "11111111-1111-4111-8111-111111111111";
        let retired = "22222222-2222-4222-8222-222222222222";
        {
            Storage::open(&paths.database).unwrap().close().unwrap();
            rusqlite::Connection::open(&paths.database).unwrap().execute_batch(&format!(
                "INSERT INTO identities (id, name, canonical_name, created_at, updated_at, lifetime) VALUES ('{active}', 'Ada', 'ada', 't', 't', 'saved'), ('{retired}', 'Old', 'old', 't', 't', 'saved');
                 UPDATE identities SET retired_at_ms = 5 WHERE id = '{retired}';"
            )).unwrap();
        }
        let hook = |consumer: &str, id: &str| json!({"consumer": consumer, "identityId": id, "reference": "scope-a"});
        assert_eq!(
            call("identityHooks.register", hook("tmt-office", active)).unwrap(),
            json!({"state": "registered"})
        );
        // Registration after retirement is pending at once.
        assert_eq!(
            call("identityHooks.register", hook("tmt-office", retired)).unwrap(),
            json!({"state": "pending"})
        );
        assert_eq!(
            call("identityHooks.register", hook("other", retired)).unwrap(),
            json!({"state": "pending"})
        );
        assert_eq!(
            call(
                "identityHooks.register",
                hook("tmt-office", "33333333-3333-4333-8333-333333333333")
            ),
            Err("IDENTITY_NOT_FOUND".into())
        );

        // Each consumer sees and settles only its own hooks.
        let page = call(
            "identityHooks.pending",
            json!({"consumer": "tmt-office", "limit": 16}),
        )
        .unwrap();
        assert_eq!(
            page,
            json!({"hooks": [{"identityId": retired, "reference": "scope-a", "attemptCount": 0}], "pending": 1})
        );
        assert_eq!(
            call("identityHooks.attempt", hook("tmt-office", retired)).unwrap(),
            json!({"recorded": true})
        );
        assert_eq!(
            call("identityHooks.ack", hook("third", retired)),
            Err("HOOK_NOT_FOUND".into())
        );
        assert_eq!(
            call("identityHooks.attempt", hook("tmt-office", active)),
            Err("HOOK_NOT_PENDING".into())
        );
        assert_eq!(
            call("identityHooks.ack", hook("tmt-office", retired)).unwrap(),
            json!({"acknowledged": true})
        );
        // Delivered is terminal: repeats change nothing, and re-registration keeps it delivered.
        assert_eq!(
            call("identityHooks.ack", hook("tmt-office", retired)).unwrap(),
            json!({"acknowledged": false})
        );
        assert_eq!(
            call("identityHooks.attempt", hook("tmt-office", retired)).unwrap(),
            json!({"recorded": false})
        );
        assert_eq!(
            call("identityHooks.register", hook("tmt-office", retired)).unwrap(),
            json!({"state": "delivered"})
        );
        assert_eq!(
            call(
                "identityHooks.pending",
                json!({"consumer": "tmt-office", "limit": 16})
            )
            .unwrap(),
            json!({"hooks": [], "pending": 0})
        );
        assert_eq!(
            call(
                "identityHooks.pending",
                json!({"consumer": "other", "limit": 16})
            )
            .unwrap()["pending"],
            1
        );

        for (operation, input) in [
            (
                "identityHooks.pending",
                json!({"consumer": "tmt-office", "limit": 0}),
            ),
            (
                "identityHooks.pending",
                json!({"consumer": "tmt-office", "limit": 17}),
            ),
            (
                "identityHooks.pending",
                json!({"consumer": "Office", "limit": 1}),
            ),
            ("identityHooks.pending", json!({"limit": 1})),
            (
                "identityHooks.attempt",
                json!({"consumer": "tmt-office", "identityId": "not-a-uuid", "reference": "r"}),
            ),
            (
                "identityHooks.ack",
                json!({"consumer": "tmt-office", "identityId": active, "reference": "r", "extra": 1}),
            ),
            (
                "identityHooks.register",
                json!({"consumer": "", "identityId": active, "reference": "r"}),
            ),
        ] {
            assert_eq!(
                call(operation, input.clone()),
                Err("API_INPUT_INVALID".into()),
                "{operation} {input}"
            );
        }
        // Hook operations are not identity-attributed writes.
        assert!(decode(&json!({"version": 1, "operation": "identityHooks.ack", "identity": "Ada", "input": hook("tmt-office", active)}).to_string()).is_err());
        let capabilities: serde_json::Value = serde_json::from_slice(&capabilities()).unwrap();
        for operation in [
            "identityHooks.register",
            "identityHooks.pending",
            "identityHooks.attempt",
            "identityHooks.ack",
        ] {
            assert!(
                capabilities["operations"]
                    .as_array()
                    .unwrap()
                    .contains(&json!(operation))
            );
        }
    }

    #[test]
    fn skills_operations_require_consent_and_strict_shapes() {
        let code = |operation: &str, input: Value, identity: Option<&str>| {
            let mut body = json!({"version": 1, "operation": operation, "input": input});
            if let Some(identity) = identity {
                body["identity"] = json!(identity);
            }
            match decode(&body.to_string()) {
                Ok(_) => "OK".to_owned(),
                Err(fault) => fault.code.to_owned(),
            }
        };
        let skills = json!([{"name": "tmt-ops", "files": [{"path": "SKILL.md", "content": "x"}]}]);
        assert_eq!(
            code(
                "skills.install",
                json!({"owner": "squad", "consent": true, "skills": skills}),
                None
            ),
            "OK"
        );
        assert_eq!(
            code(
                "skills.install",
                json!({"owner": "squad", "consent": false, "skills": skills}),
                None
            ),
            "API_CONSENT_REQUIRED"
        );
        assert_eq!(
            code(
                "skills.remove",
                json!({"owner": "squad", "consent": false}),
                None
            ),
            "API_CONSENT_REQUIRED"
        );
        assert_eq!(
            code(
                "skills.remove",
                json!({"owner": "squad", "consent": true}),
                None
            ),
            "OK"
        );
        for (input, identity) in [
            (json!({"owner": "squad", "skills": skills}), None),
            (
                json!({"owner": "squad", "consent": true, "skills": skills, "extra": 1}),
                None,
            ),
            (
                json!({"owner": "squad", "consent": true, "skills": skills}),
                Some("Ben"),
            ),
            (
                json!({"owner": "squad", "consent": true, "skills": [{"name": "x", "files": [{"path": "SKILL.md", "bytes": "x"}]}]}),
                None,
            ),
        ] {
            assert_eq!(
                code("skills.install", input.clone(), identity),
                "API_INPUT_INVALID",
                "{input}"
            );
        }
        let listed: Value = serde_json::from_slice(&capabilities()).unwrap();
        let operations = listed["operations"].as_array().unwrap();
        assert!(operations.contains(&json!("skills.install")));
        assert!(operations.contains(&json!("skills.remove")));
    }

    #[test]
    fn references_resolve_reports_states_and_not_found_without_errors() {
        let directory = crate::test_support::TestDirectory::new();
        let paths = ConfigPaths::resolve(
            &directory.path,
            &directory.path,
            Some(&directory.path),
            None,
        );
        let active = "11111111-1111-4111-8111-111111111111";
        let retired = "22222222-2222-4222-8222-222222222222";
        let missing = "33333333-3333-4333-8333-333333333333";
        let room = "44444444-4444-4444-8444-444444444444";
        Storage::open(&paths.database).unwrap().close().unwrap();
        rusqlite::Connection::open(&paths.database).unwrap().execute_batch(&format!(
            "INSERT INTO identities (id, name, canonical_name, created_at, updated_at, lifetime) VALUES ('{active}', 'Ada', 'ada', 't', 't', 'saved'), ('{retired}', 'Old', 'old', 't', 't', 'temporary');
             UPDATE identities SET retired_at_ms = 5 WHERE id = '{retired}';
             INSERT INTO office_meeting_rooms (room_id, name, revision, retired) VALUES ('{room}', 'Review', 2, 1);"
        )).unwrap();
        let call = |input: serde_json::Value| {
            let body = json!({"version": 1, "operation": "references.resolve", "input": input})
                .to_string();
            decode(&body).map(|request| {
                serde_json::from_slice::<serde_json::Value>(&execute(&paths, request).unwrap())
                    .unwrap()
            })
        };
        assert_eq!(
            call(json!({"identityIds": [active, retired, missing], "roomIds": [room, missing]}))
                .unwrap(),
            json!({
                "identities": [
                    {"id": active, "found": true, "name": "Ada", "lifetime": "saved", "retired": false},
                    {"id": retired, "found": true, "name": "Old", "lifetime": "temporary", "retired": true},
                    {"id": missing, "found": false},
                ],
                "rooms": [
                    {"id": room, "found": true, "retired": true},
                    {"id": missing, "found": false},
                ],
            })
        );
        assert_eq!(
            call(json!({})).unwrap(),
            json!({"identities": [], "rooms": []})
        );
        let too_many: Vec<String> = (0..257).map(|_| active.to_owned()).collect();
        for input in [
            json!({"identityIds": too_many}),
            json!({"identityIds": ["not-a-uuid"]}),
            json!({"roomIds": ["44444444444444444444444444444444"]}),
            json!({"identityIds": [active], "extra": true}),
        ] {
            assert!(
                matches!(
                    call(input.clone()),
                    Err(Fault {
                        code: "API_INPUT_INVALID",
                        ..
                    })
                ),
                "{input}"
            );
        }
        let exact: Vec<String> = (0..256).map(|_| active.to_owned()).collect();
        assert!(call(json!({"identityIds": exact})).is_ok());
    }

    #[test]
    fn identities_status_reports_status_expiry_and_not_found_without_errors() {
        let directory = crate::test_support::TestDirectory::new();
        let paths = ConfigPaths::resolve(
            &directory.path,
            &directory.path,
            Some(&directory.path),
            None,
        );
        let fresh = "11111111-1111-4111-8111-111111111111";
        let expired = "22222222-2222-4222-8222-222222222222";
        let plain = "33333333-3333-4333-8333-333333333333";
        let missing = "44444444-4444-4444-8444-444444444444";
        Storage::open(&paths.database).unwrap().close().unwrap();
        let now = crate::request_runtime::wall_time_ms() as i64;
        rusqlite::Connection::open(&paths.database).unwrap().execute_batch(&format!(
            "INSERT INTO identities (id, name, canonical_name, created_at, updated_at, lifetime) VALUES
               ('{fresh}', 'Ada', 'ada', 't', 't', 'saved'),
               ('{expired}', 'Old', 'old', 't', 't', 'saved'),
               ('{plain}', 'Cy', 'cy', 't', 't', 'saved');
             INSERT INTO identity_status (identity_id, activity, mood, updated_at_ms, expires_at_ms) VALUES
               ('{fresh}', 'Reviewing', 'calm', {now}, {}),
               ('{expired}', 'Was busy', NULL, 1000, 5000);",
            now + 3_600_000
        )).unwrap();
        let call = |input: serde_json::Value| {
            let body =
                json!({"version": 1, "operation": "identities.status", "input": input}).to_string();
            decode(&body).map(|request| {
                serde_json::from_slice::<serde_json::Value>(&execute(&paths, request).unwrap())
                    .unwrap()
            })
        };
        let result = call(json!({"identityIds": [fresh, expired, plain, missing]})).unwrap();
        let entries = result["identities"].as_array().unwrap();
        assert_eq!(entries.len(), 4);
        assert_eq!(entries[0]["status"]["activity"], "Reviewing");
        assert_eq!(entries[0]["status"]["stale"], false);
        assert_eq!(entries[1]["status"]["activity"], "Was busy");
        assert_eq!(entries[1]["status"]["stale"], true);
        assert_eq!(
            entries[2],
            json!({"id": plain, "found": true, "status": null,
                "session": {"activity": {"state":"unknown", "sinceMs":null, "lastActivityMs":null, "providers":{}}},
                "canPassthrough": {"available": false, "reason": "no_pane"}})
        );
        assert_eq!(entries[3], json!({"id": missing, "found": false}));
        let too_many: Vec<String> = (0..257).map(|_| fresh.to_owned()).collect();
        for input in [
            json!({"identityIds": too_many}),
            json!({"identityIds": ["not-a-uuid"]}),
            json!({}),
            json!({"identityIds": [fresh], "extra": true}),
        ] {
            assert!(
                matches!(
                    call(input.clone()),
                    Err(Fault {
                        code: "API_INPUT_INVALID",
                        ..
                    })
                ),
                "{input}"
            );
        }
    }

    #[test]
    fn roster_is_a_read_with_a_strict_room_and_key_prefix() {
        let roster = |input: &str| {
            decode(&format!(
                r#"{{"version":1,"operation":"rooms.roster","input":{input}}}"#
            ))
        };
        let Request::Roster { room, prefix } =
            roster(r#"{"room":"Design room","metadataPrefix":"squad.a."}"#).unwrap()
        else {
            panic!("roster");
        };
        assert_eq!(
            (room.as_str(), prefix.as_deref()),
            ("Design room", Some("squad.a."))
        );
        assert!(matches!(
            roster(r#"{"room":"00000000-0000-4000-8000-000000000001"}"#),
            Ok(Request::Roster { prefix: None, .. })
        ));
        let long = format!(r#"{{"room":"{}"}}"#, "r".repeat(257));
        for input in [
            r#"{"room":""}"#,
            long.as_str(),
            r#"{"room":"A","metadataPrefix":""}"#,
            r#"{"room":"A","metadataPrefix":"Squad."}"#,
            r#"{"room":"A","metadataPrefix":"squad a"}"#,
            r#"{"room":"A","presence":true}"#,
            r#"{"room":"A","room":"B"}"#,
            r#"{}"#,
        ] {
            assert!(
                matches!(
                    roster(input),
                    Err(Fault {
                        code: "API_INPUT_INVALID",
                        ..
                    })
                ),
                "{input}"
            );
        }
        assert!(matches!(
            decode(
                r#"{"version":1,"operation":"rooms.roster","identity":"A","input":{"room":"A"}}"#
            ),
            Err(Fault {
                code: "API_INPUT_INVALID",
                ..
            })
        ));
        let capabilities: serde_json::Value = serde_json::from_slice(&capabilities()).unwrap();
        assert!(
            capabilities["operations"]
                .as_array()
                .unwrap()
                .contains(&json!("rooms.roster"))
        );
    }

    #[test]
    fn envelope_allows_canonical_maximum_message_after_json_escaping() {
        let message = "\u{1b}".repeat(tmt_core::exact_text::MAX_EXCHANGE_TEXT_BYTES);
        let body = json!({"version":1,"operation":"dispatch.create","identity":"Sender","input":{
            "operationId":"00000000-0000-4000-8000-000000000001",
            "recipientIds":["00000000-0000-4000-8000-000000000002"],"message":message
        }})
        .to_string();
        assert!(body.len() < INPUT_LIMIT);
        let Request::Dispatch { input, .. } = decode(&body).unwrap() else {
            panic!("dispatch");
        };
        assert_eq!(input.message, message);
    }

    #[test]
    fn unattributed_operations_reject_either_or_both_originator_fields() {
        let id = "11111111-1111-4111-8111-111111111111";
        let hook = json!({"consumer": "extension", "identityId": id, "reference": "scope"});
        for (operation, input) in [
            ("capabilities", json!({})),
            ("storage.root", json!({})),
            ("changes.cursor", json!({})),
            ("requests.list", json!({"recipientId": id})),
            ("requests.show", json!({"requestId": format!("req_{id}")})),
            ("dispatch.show", json!({"operationId": id})),
            ("rooms.roster", json!({"room": id})),
            ("notes.read", json!({"identityId": id})),
            ("references.resolve", json!({"identityIds": [id]})),
            ("identities.status", json!({"identityIds": [id]})),
            ("identityHooks.register", hook.clone()),
            (
                "identityHooks.pending",
                json!({"consumer": "extension", "limit": 1}),
            ),
            ("identityHooks.attempt", hook.clone()),
            ("identityHooks.ack", hook),
            (
                "skills.install",
                json!({"owner": "extension", "consent": true,
                "skills": [{"name": "extension", "files": [{"path": "SKILL.md", "content": "skill"}]}]}),
            ),
            (
                "skills.remove",
                json!({"owner": "extension", "consent": true}),
            ),
        ] {
            let envelope = json!({"version": 1, "operation": operation, "input": input});
            assert!(decode(&envelope.to_string()).is_ok(), "{envelope}");
            for extra in [
                json!({"identity": "Ada"}),
                json!({"originator": "anonymous"}),
                json!({"identity": "Ada", "originator": "anonymous"}),
            ] {
                let mut body = envelope.clone();
                for (key, value) in extra.as_object().unwrap() {
                    body[key] = value.clone();
                }
                let fault = decode(&body.to_string()).err().expect("originator refused");
                assert_eq!(
                    serde_json::from_slice::<Value>(&fault.encode()).unwrap(),
                    json!({"error": {"code": "API_INPUT_INVALID",
                        "message": "Invalid operation, fields or bounded input."}}),
                    "{body}"
                );
            }
        }
    }

    #[test]
    fn writes_name_exactly_one_originator_and_anonymous_stores_no_identity() {
        let directory = crate::test_support::TestDirectory::new();
        let paths = ConfigPaths::resolve(
            &directory.path,
            &directory.path,
            Some(&directory.path),
            None,
        );
        Storage::open(&paths.database).unwrap().close().unwrap();
        let ada = "11111111-1111-4111-8111-111111111111";
        let room = "55555555-5555-4555-8555-555555555555";
        rusqlite::Connection::open(&paths.database)
            .unwrap()
            .execute(
                "INSERT INTO identities (id, name, canonical_name, created_at, updated_at, lifetime) VALUES (?, 'Ada', 'ada', 't', 't', 'saved')",
                [ada],
            )
            .unwrap();
        let dispatch = json!({"operationId": "66666666-6666-4666-8666-666666666666",
            "recipientIds": [ada], "message": "hello"});
        let room_write = json!({"roomId": room,
            "room": {"expectedRevision": 0, "name": "Review", "memberIds": [ada]}});
        let decode_with = |operation: &str, extra: serde_json::Value, input: &serde_json::Value| {
            let mut envelope = json!({"version": 1, "operation": operation, "input": input});
            for (key, value) in extra.as_object().unwrap() {
                envelope[key] = value.clone();
            }
            decode(&envelope.to_string())
        };
        let room_retire = json!({"roomId": room, "expectedRevision": 1});
        let send_now = json!({"requestId": "req_77777777-7777-4777-8777-777777777777"});
        let ack = json!({"items": [{"requestId": "req_77777777-7777-4777-8777-777777777777", "revision": 1}]});
        for (operation, input) in [
            ("dispatch.create", &dispatch),
            ("rooms.write", &room_write),
            ("rooms.retire", &room_retire),
            ("requests.sendNow", &send_now),
            ("requests.ack", &ack),
        ] {
            assert!(decode_with(operation, json!({"originator": "anonymous"}), input).is_ok());
            assert!(decode_with(operation, json!({"identity": "Ada"}), input).is_ok());
            for extra in [
                json!({}),
                json!({"identity": "Ada", "originator": "anonymous"}),
                json!({"originator": "owner"}),
                json!({"originator": ""}),
            ] {
                assert!(
                    matches!(
                        decode_with(operation, extra.clone(), input),
                        Err(Fault {
                            code: "API_INPUT_INVALID",
                            ..
                        })
                    ),
                    "{operation} {extra}"
                );
            }
        }
        // Reads never accept an originator.
        assert!(
            decode_with(
                "capabilities",
                json!({"originator": "anonymous"}),
                &json!({})
            )
            .is_err()
        );

        let run = |operation: &str, input: &serde_json::Value| {
            let request =
                decode_with(operation, json!({"originator": "anonymous"}), input).unwrap();
            serde_json::from_slice::<serde_json::Value>(&execute(&paths, request).unwrap()).unwrap()
        };
        let written = run("rooms.write", &room_write);
        assert_eq!(written["id"], room);
        let receipt = run("dispatch.create", &dispatch);
        assert_eq!(receipt["items"][0]["recipientId"], ada);
        let originators: Vec<Option<String>> = rusqlite::Connection::open(&paths.database)
            .unwrap()
            .prepare("SELECT originator_identity_id FROM request_attempts")
            .unwrap()
            .query_map([], |row| row.get(0))
            .unwrap()
            .collect::<Result<_, _>>()
            .unwrap();
        assert_eq!(originators, vec![None]);
    }

    #[test]
    fn send_now_names_its_caller_and_refuses_before_touching_a_request() {
        let directory = crate::test_support::TestDirectory::new();
        let paths = ConfigPaths::resolve(
            &directory.path,
            &directory.path,
            Some(&directory.path),
            None,
        );
        Storage::open(&paths.database).unwrap().close().unwrap();
        let ada = "11111111-1111-4111-8111-111111111111";
        rusqlite::Connection::open(&paths.database)
            .unwrap()
            .execute(
                "INSERT INTO identities (id, name, canonical_name, created_at, updated_at, lifetime) VALUES (?, 'Ada', 'ada', 't', 't', 'saved')",
                [ada],
            )
            .unwrap();
        let input = json!({"requestId": "req_77777777-7777-4777-8777-777777777777"});
        let code = |extra: serde_json::Value| {
            let mut envelope =
                json!({"version": 1, "operation": "requests.sendNow", "input": input});
            for (key, value) in extra.as_object().unwrap() {
                envelope[key] = value.clone();
            }
            let request = decode(&envelope.to_string()).unwrap();
            execute(&paths, request).expect_err("refused").code
        };
        // No caller is not the person: refused without a lookup.
        assert_eq!(
            code(json!({"originator": "anonymous"})),
            "SEND_NOW_NOT_ALLOWED"
        );
        assert_eq!(code(json!({"identity": "Nobody"})), "NAME_NOT_FOUND");
        // A known caller reaches the request lookup.
        assert_eq!(code(json!({"identity": "Ada"})), "REQUEST_NOT_FOUND");

        // Only the originator sends a real request now; a third identity is refused.
        let bob = "22222222-2222-4222-8222-222222222222";
        let eve = "33333333-3333-4333-8333-333333333333";
        for (id, name) in [(bob, "Bob"), (eve, "Eve")] {
            rusqlite::Connection::open(&paths.database)
                .unwrap()
                .execute(
                    "INSERT INTO identities (id, name, canonical_name, created_at, updated_at, lifetime) VALUES (?, ?, lower(?), 't', 't', 'saved')",
                    [id, name, name],
                )
                .unwrap();
        }
        let dispatch = json!({"version": 1, "operation": "dispatch.create", "identity": "Ada",
            "input": {"operationId": "66666666-6666-4666-8666-666666666666",
                "recipientIds": [bob], "message": "hello"}});
        let receipt: serde_json::Value = serde_json::from_slice(
            &execute(&paths, decode(&dispatch.to_string()).unwrap()).unwrap(),
        )
        .unwrap();
        let request_id = receipt["items"][0]["requestId"]
            .as_str()
            .unwrap()
            .to_owned();
        let send = |caller: &str| {
            let body = json!({"version": 1, "operation": "requests.sendNow", "identity": caller,
                "input": {"requestId": request_id}});
            execute(&paths, decode(&body.to_string()).unwrap())
        };
        assert_eq!(
            send("Eve").expect_err("refused").code,
            "SEND_NOW_NOT_ALLOWED"
        );
        assert_eq!(
            send("Bob").expect_err("refused").code,
            "SEND_NOW_NOT_ALLOWED"
        );
        // The originator reaches delivery; an unbound recipient has nowhere to type.
        assert_eq!(
            send("Ada").expect_err("refused").code,
            "SEND_NOW_UNREACHABLE"
        );
    }

    #[test]
    fn requests_ack_acknowledges_the_callers_own_requests_item_by_item() {
        let directory = crate::test_support::TestDirectory::new();
        let paths = ConfigPaths::resolve(
            &directory.path,
            &directory.path,
            Some(&directory.path),
            None,
        );
        Storage::open(&paths.database).unwrap().close().unwrap();
        let (ada, bob) = (
            "11111111-1111-4111-8111-111111111111",
            "22222222-2222-4222-8222-222222222222",
        );
        for (id, name) in [(ada, "Ada"), (bob, "Bob")] {
            rusqlite::Connection::open(&paths.database)
                .unwrap()
                .execute(
                    "INSERT INTO identities (id, name, canonical_name, created_at, updated_at, lifetime) VALUES (?, ?, lower(?), 't', 't', 'saved')",
                    [id, name, name],
                )
                .unwrap();
        }
        let call = |caller: serde_json::Value, input: serde_json::Value| {
            let mut envelope = json!({"version": 1, "operation": "requests.ack", "input": input});
            for (key, value) in caller.as_object().unwrap() {
                envelope[key] = value.clone();
            }
            decode(&envelope.to_string())
                .and_then(|request| execute(&paths, request))
                .map(|bytes| serde_json::from_slice::<serde_json::Value>(&bytes).unwrap())
        };
        let ada_calls = |input: serde_json::Value| call(json!({"identity": "Ada"}), input);
        let dispatch = json!({"version": 1, "operation": "dispatch.create", "identity": "Ada",
            "input": {"operationId": "66666666-6666-4666-8666-666666666666",
                "recipientIds": [bob], "message": "hello"}});
        let receipt: serde_json::Value = serde_json::from_slice(
            &execute(&paths, decode(&dispatch.to_string()).unwrap()).unwrap(),
        )
        .unwrap();
        let request = receipt["items"][0]["requestId"]
            .as_str()
            .unwrap()
            .to_owned();
        let revision: u64 = rusqlite::Connection::open(&paths.database)
            .unwrap()
            .query_row(
                "SELECT attention_revision FROM request_attempts WHERE request_id=?",
                [&request],
                |row| row.get::<_, i64>(0),
            )
            .unwrap() as u64;
        let unknown = "req_77777777-7777-4777-8777-777777777777";
        let status =
            |value: &serde_json::Value, index: usize| value["items"][index]["status"].clone();

        // A stale revision, an unknown request and the right revision settle one by one.
        let first = ada_calls(json!({"items": [
            {"requestId": request, "revision": revision + 1},
            {"requestId": unknown, "revision": 1},
            {"requestId": request, "revision": revision}
        ]}));
        assert!(first.is_err(), "the same request twice is invalid input");
        let first = ada_calls(json!({"items": [
            {"requestId": request, "revision": revision + 1},
            {"requestId": unknown, "revision": 1}
        ]}))
        .unwrap();
        assert_eq!(status(&first, 0), "conflict");
        assert_eq!(first["items"][0]["current"], revision);
        assert_eq!(status(&first, 1), "notFound");
        let cursor = || {
            let request =
                decode(r#"{"version":1,"operation":"changes.cursor","input":{}}"#).unwrap();
            serde_json::from_slice::<serde_json::Value>(&execute(&paths, request).unwrap()).unwrap()
                ["cursor"]
                .as_u64()
                .unwrap()
        };
        let before = cursor();
        let acked =
            ada_calls(json!({"items": [{"requestId": request, "revision": revision}]})).unwrap();
        assert_eq!(status(&acked, 0), "acknowledged");
        assert!(cursor() > before, "an acknowledgment is a durable change");
        let again =
            ada_calls(json!({"items": [{"requestId": request, "revision": revision}]})).unwrap();
        assert_eq!(status(&again, 0), "already");

        // Only the originator's own request is found; anonymous and unknown callers are refused.
        let bobs = call(
            json!({"identity": "Bob"}),
            json!({"items": [{"requestId": request, "revision": revision}]}),
        )
        .unwrap();
        assert_eq!(status(&bobs, 0), "notFound");
        assert_eq!(
            call(
                json!({"originator": "anonymous"}),
                json!({"items": [{"requestId": request, "revision": revision}]})
            )
            .expect_err("anonymous has no attention")
            .code,
            "API_INPUT_INVALID"
        );
        assert_eq!(
            call(
                json!({"identity": "Nobody"}),
                json!({"items": [{"requestId": request, "revision": revision}]})
            )
            .expect_err("unknown caller")
            .code,
            "NAME_NOT_FOUND"
        );

        // Input bounds: 1 to 50 distinct requests, a positive safe-integer revision, no extras.
        let id = |n: usize| format!("req_{n:08}-0000-4000-8000-000000000000");
        let items = |n: usize| {
            (1..=n)
                .map(|i| json!({"requestId": id(i), "revision": 1}))
                .collect::<Vec<_>>()
        };
        assert_eq!(
            ada_calls(json!({"items": items(50)})).unwrap()["items"]
                .as_array()
                .unwrap()
                .len(),
            50
        );
        for bad in [
            json!({"items": []}),
            json!({"items": items(51)}),
            json!({"items": [{"requestId": request, "revision": 0}]}),
            json!({"items": [{"requestId": request, "revision": 9_007_199_254_740_992u64}]}),
            json!({"items": [{"requestId": "not-an-id", "revision": 1}]}),
            json!({"items": [{"requestId": request, "revision": 1, "extra": true}]}),
            json!({"items": items(1), "extra": true}),
            json!({}),
        ] {
            assert_eq!(
                ada_calls(bad.clone()).expect_err("invalid").code,
                "API_INPUT_INVALID",
                "{bad}"
            );
        }
    }

    /// The cursor is the same for every read and advances with each write,
    /// whichever operation made it.
    #[test]
    fn changes_cursor_advances_with_writes_and_never_with_reads() {
        let directory = crate::test_support::TestDirectory::new();
        let paths = ConfigPaths::resolve(
            &directory.path,
            &directory.path,
            Some(&directory.path),
            None,
        );
        Storage::open(&paths.database).unwrap().close().unwrap();
        let ada = "11111111-1111-4111-8111-111111111111";
        let room = "55555555-5555-4555-8555-555555555555";
        rusqlite::Connection::open(&paths.database)
            .unwrap()
            .execute(
                "INSERT INTO identities (id, name, canonical_name, created_at, updated_at, lifetime) VALUES (?, 'Ada', 'ada', 't', 't', 'saved')",
                [ada],
            )
            .unwrap();
        let run = |operation: &str, extra: serde_json::Value, input: serde_json::Value| {
            let mut envelope = json!({"version": 1, "operation": operation, "input": input});
            for (key, value) in extra.as_object().unwrap() {
                envelope[key] = value.clone();
            }
            let request = decode(&envelope.to_string()).unwrap();
            serde_json::from_slice::<serde_json::Value>(&execute(&paths, request).unwrap()).unwrap()
        };
        let cursor = || {
            run("changes.cursor", json!({}), json!({}))["cursor"]
                .as_u64()
                .unwrap()
        };
        let reads = || {
            run("capabilities", json!({}), json!({}));
            run("requests.list", json!({}), json!({"recipientId": ada}));
            run("requests.list", json!({}), json!({"roomId": room}));
            run(
                "identities.status",
                json!({}),
                json!({"identityIds": [ada]}),
            );
            run(
                "references.resolve",
                json!({}),
                json!({"identityIds": [ada], "roomIds": [room]}),
            );
        };

        let start = cursor();
        reads();
        assert_eq!(cursor(), start, "reads never advance it");
        run(
            "rooms.write",
            json!({"originator": "anonymous"}),
            json!({"roomId": room, "room": {"expectedRevision": 0, "name": "Review", "memberIds": [ada]}}),
        );
        let written = cursor();
        assert!(written > start, "a room write advances it");
        reads();
        run("rooms.roster", json!({}), json!({"room": "Review"}));
        assert_eq!(cursor(), written);
        run(
            "dispatch.create",
            json!({"originator": "anonymous"}),
            json!({"operationId": "66666666-6666-4666-8666-666666666666",
                "recipientIds": [ada], "message": "hello"}),
        );
        assert!(cursor() > written, "a request advances it");
        assert!(capabilities_list().contains(&"changes.cursor".to_owned()));
        // The sampler's writes move `usage` and leave `cursor` (#5019).
        let both = || run("changes.cursor", json!({}), json!({}));
        let (change, usage) = (both()["cursor"].clone(), both()["usage"].clone());
        assert!(usage.as_u64().is_some(), "{usage}");
        let sampler = rusqlite::Connection::open(&paths.database).unwrap();
        sampler.execute_batch("PRAGMA foreign_keys = OFF").unwrap();
        sampler
            .execute(
                "INSERT INTO consumption_sources (identity_id, binding_id, driver, session) VALUES (?, 'fixture-binding', 'claude', 'fixture-session')",
                [ada],
            )
            .unwrap();
        let after = both();
        assert_eq!(
            after["cursor"], change,
            "a usage write does not wake the board"
        );
        assert_ne!(after["usage"], usage, "it advances the usage cursor");
        // Strict input, as every other operation.
        assert!(
            decode(
                &json!({"version": 1, "operation": "changes.cursor", "input": {"since": 1}})
                    .to_string()
            )
            .is_err()
        );
    }

    fn capabilities_list() -> Vec<String> {
        serde_json::from_slice::<serde_json::Value>(&capabilities()).unwrap()["operations"]
            .as_array()
            .unwrap()
            .iter()
            .map(|operation| operation.as_str().unwrap().to_owned())
            .collect()
    }

    #[test]
    fn rooms_retire_uses_the_expected_revision_and_the_shared_originator_rule() {
        let directory = crate::test_support::TestDirectory::new();
        let paths = ConfigPaths::resolve(
            &directory.path,
            &directory.path,
            Some(&directory.path),
            None,
        );
        Storage::open(&paths.database).unwrap().close().unwrap();
        let room = "55555555-5555-4555-8555-555555555555";
        let unknown = "66666666-6666-4666-8666-666666666666";
        let call = |operation: &str, extra: serde_json::Value, input: serde_json::Value| {
            let mut envelope = json!({"version": 1, "operation": operation, "input": input});
            for (key, value) in extra.as_object().unwrap() {
                envelope[key] = value.clone();
            }
            decode(&envelope.to_string()).and_then(|request| {
                execute(&paths, request)
                    .map(|body| serde_json::from_slice::<serde_json::Value>(&body).unwrap())
            })
        };
        let anonymous = || json!({"originator": "anonymous"});
        call(
            "rooms.write",
            anonymous(),
            json!({"roomId": room, "room": {"expectedRevision": 0, "name": "Review", "memberIds": []}}),
        )
        .unwrap();
        let retire = |id: &str, revision: u64| {
            call(
                "rooms.retire",
                anonymous(),
                json!({"roomId": id, "expectedRevision": revision}),
            )
        };
        let stale = retire(room, 9).unwrap_err();
        let conflict = stale.code;
        assert_eq!(conflict, "ROOM_REVISION_CONFLICT");
        assert_eq!(retire(unknown, 1).unwrap_err().code, "ROOM_NOT_FOUND");
        let retired = retire(room, 1).unwrap();
        assert_eq!(retired["id"], room);
        assert_eq!(retired["retired"], true);
        // A retry with the pre- or post-retirement revision is idempotent; anything
        // else against a retired room is a conflict.
        assert_eq!(retire(room, 1).unwrap()["retired"], true);
        assert_eq!(retire(room, 2).unwrap()["retired"], true);
        assert_eq!(retire(room, 5).unwrap_err().code, "ROOM_REVISION_CONFLICT");
        for extra in [
            json!({}),
            json!({"identity": "Ada", "originator": "anonymous"}),
        ] {
            assert!(matches!(
                call(
                    "rooms.retire",
                    extra,
                    json!({"roomId": room, "expectedRevision": 1})
                ),
                Err(Fault {
                    code: "API_INPUT_INVALID",
                    ..
                })
            ));
        }
        for input in [
            json!({"roomId": room, "expectedRevision": 0}),
            json!({"roomId": "not-a-uuid", "expectedRevision": 1}),
            json!({"roomId": room}),
        ] {
            assert!(matches!(
                call("rooms.retire", anonymous(), input),
                Err(Fault {
                    code: "API_INPUT_INVALID",
                    ..
                })
            ));
        }
    }
}

#[cfg(test)]
mod workspace_capture_tests {
    use super::*;
    #[test]
    fn workspace_capture_accepts_only_empty_unattributed_input_and_creates_no_store() {
        let root = crate::test_support::TestDirectory::new();
        let paths = ConfigPaths::resolve(
            &root.path,
            &root.path,
            Some(&root.path.join("global")),
            None,
        );
        let request = r#"{"version":1,"operation":"workspace.capture","input":{}}"#;
        assert_eq!(
            serde_json::from_slice::<serde_json::Value>(
                &execute(&paths, decode(request).unwrap()).unwrap()
            )
            .unwrap(),
            json!({"attempted":0,"published":0,"skipped":0})
        );
        assert!(!paths.database.exists());
        assert!(!paths.global_dir.join("workspace").exists());
        assert!(
            serde_json::from_slice::<serde_json::Value>(&capabilities()).unwrap()["operations"]
                .as_array()
                .unwrap()
                .contains(&json!("workspace.capture"))
        );
        for input in [
            json!({"socket":"/tmp/foreign"}),
            json!([]),
            json!(null),
            json!({"timeoutMs":10}),
        ] {
            assert_eq!(
                decode(
                    &json!({"version":1,"operation":"workspace.capture","input":input}).to_string()
                )
                .err()
                .expect("invalid capture input must refuse")
                .code(),
                "API_INPUT_INVALID"
            );
        }
        for key in ["identity", "originator"] {
            let mut envelope = json!({"version":1,"operation":"workspace.capture","input":{}});
            envelope[key] = json!("anonymous");
            assert_eq!(
                decode(&envelope.to_string())
                    .err()
                    .expect("invalid capture input must refuse")
                    .code(),
                "API_INPUT_INVALID"
            );
        }
        assert!(
            decode(r#"{"version":1,"operation":"workspace.capture","input":{},"input":{}}"#)
                .is_err()
        );
    }
}
