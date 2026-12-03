/// Maximum work budget accepted by the private lifecycle worker protocol.
pub const MAXIMUM_HOOK_WORK_BUDGET_MS: u64 = 2_000;

/// Default and cap the private worker's supplied remainder without renewing it.
pub fn hook_worker_duration(work_budget_ms: Option<u64>) -> std::time::Duration {
    std::time::Duration::from_millis(
        work_budget_ms
            .unwrap_or(MAXIMUM_HOOK_WORK_BUDGET_MS)
            .min(MAXIMUM_HOOK_WORK_BUDGET_MS),
    )
}

/// The launcher selects one channel policy, independent of provider names.
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq)]
pub enum ChannelMode {
    #[default]
    Default,
    Disabled,
    Required,
}

#[derive(Debug, Clone, PartialEq)]
pub enum Invocation {
    Tick(TickOperation),
    Extension {
        name: String,
        args: Vec<std::ffi::OsString>,
        help: bool,
        prefix: Vec<std::ffi::OsString>,
    },
    Help(Vec<String>),
    Version,
    Api,
    ApiSession,
    ConsumptionSample,
    /// The first-party Claude mod hands over the rate-limit windows it measured (#5187).
    AllowancePush {
        provider: String,
    },
    /// Agent-facing local stdio MCP tools bound to one saved identity.
    Mcp {
        identity: String,
    },
    Completion {
        shell: Option<String>,
    },
    CompletionScript(String),
    Complete(Vec<std::ffi::OsString>),
    Learn {
        skill: Option<String>,
        reference: Option<LearnReference>,
    },
    Init,
    WorkspaceRestore {
        socket: Option<String>,
        /// `--host pty`: the built-in host's store instead of a tmux socket.
        builtin: bool,
        name: Option<tmt_core::workspace::SnapshotSelector>,
        expect: Option<String>,
        layout_only: bool,
        /// `--fresh` (built-in only): a new conversation instead of the remembered one.
        fresh: bool,
    },
    WorkspaceShow {
        socket: Option<String>,
        /// `--host pty`: the built-in host's store instead of a tmux socket.
        builtin: bool,
        name: Option<tmt_core::workspace::SnapshotSelector>,
    },
    WorkspaceSave {
        socket: Option<String>,
        /// `--host pty`: the built-in host's store instead of a tmux socket.
        builtin: bool,
        name: tmt_core::workspace::SnapshotName,
    },
    WorkspaceList {
        socket: Option<String>,
        /// `--host pty`: the built-in host's store instead of a tmux socket.
        builtin: bool,
    },
    WorkspaceRemove {
        socket: Option<String>,
        /// `--host pty`: the built-in host's store instead of a tmux socket.
        builtin: bool,
        name: tmt_core::workspace::SnapshotName,
    },
    Run {
        host: Option<String>,
        name: String,
        command: Vec<std::ffi::OsString>,
        resume: bool,
        save: bool,
        /// A known agent's model and effort, applied by its driver (#5564).
        model: Option<String>,
        effort: Option<String>,
        /// Channel policy selected by the launcher grammar.
        channel: ChannelMode,
    },
    /// The hidden stdio server a provider starts for an enrolled launch.
    ChannelServer {
        harness: String,
        binding_id: String,
        generation: String,
        directory: std::path::PathBuf,
    },
    /// The hidden supervisor of one built-in-host member.
    PtyServe {
        directory: std::path::PathBuf,
        id: String,
        cols: u16,
        rows: u16,
        program: Vec<std::ffi::OsString>,
        terminal: Option<PtyTerminal>,
    },
    Resume {
        host: Option<String>,
        name: Option<String>,
        driver: Option<String>,
        move_running: bool,
        fresh: bool,
        show: bool,
        forget_launch: bool,
        model: Option<String>,
        effort: Option<String>,
        forget: bool,
        retry: bool,
        channel: ChannelMode,
    },
    /// `tmt channel inspect|recover`: one binding's message-channel enrollments.
    Channel(ChannelRequest),
    List {
        target: Option<String>,
        room: Option<String>,
        scope: ListScope,
    },
    Bind {
        pane: Option<String>,
        name: String,
        save: bool,
    },
    Discover {
        host: Option<String>,
        socket: Option<String>,
    },
    GuardedBind {
        pane: String,
        name: Option<String>,
        identity: Option<String>,
        expect: String,
        socket: Option<String>,
        save: bool,
    },
    BindMarked {
        name: String,
        save: bool,
    },
    Remove {
        name: String,
        force: bool,
    },
    Stop {
        name: String,
        close: bool,
    },
    Rename {
        old: String,
        new: String,
    },
    Whoami,
    WhoamiContext,
    Unbind,
    Talk {
        target: String,
        message: String,
        originator: Option<String>,
        options: TalkOptions,
    },
    /// One request to a named Remote peer. A UUID target is pinned and carries its expected name.
    TalkRemote {
        remote: String,
        target: String,
        expect_name: Option<String>,
        message: String,
        originator: Option<String>,
    },
    Check {
        target: String,
        lines: Option<u64>,
        capture_only: bool,
        expect_name: Option<String>,
    },
    /// An identity name, or a pane target (for example a previous `from`).
    Focus {
        target: String,
        into: Option<tmt_core::host::SwapDirection>,
    },
    /// Read-only: the invoker's tmux client and the pane it shows.
    FocusClient,
    Attach {
        target: String,
        detach_others: bool,
    },
    Config(ConfigRequest),
    ExtensionHooks(ExtensionHooksRequest),
    Driver(DriverRequest),
    Host(HostRequest),
    ExtensionInstall(ExtensionInstallRequest),
    Identity(IdentityRequest),
    Room(RoomOperation),
    Terminal(TerminalOperation),
    Orch(OrchOperation),
    NotesPath {
        identity: Option<String>,
    },
    Preamble(PreambleRequest),
    Role {
        identity: Option<String>,
        operation: RoleOperation,
    },
    ExchangeFlow {
        window_ms: u64,
        bucket_ms: u64,
    },
    Exchange {
        identity: Option<String>,
        operation: ExchangeOperation,
    },
    Reply {
        request_id: String,
        receipt: String,
        input: ContentInput,
        /// A confirmation-only reply: its notice never wakes the sender (#6985).
        quiet: bool,
    },
    Result {
        request_id: String,
    },
    /// Requests waiting on the selected identity for a final.
    Inbox {
        identity: Option<String>,
        from: Option<String>,
        limit: Option<u64>,
    },
    /// Answers what `from` waits on the selected identity for, or the
    /// explicit `request`; no receipt.
    Answer {
        identity: Option<String>,
        from: Option<String>,
        request: Option<String>,
        input: ContentInput,
    },
    /// Sends one held or waiting message now; the originator or a person only.
    SendNow {
        request_id: String,
        identity: Option<String>,
    },
    Install {
        target: Option<String>,
        directory: Option<String>,
        force: bool,
        extension: bool,
        yes: bool,
    },
    Setup {
        provider: Option<String>,
        status: bool,
        remove: bool,
        usage: tmt_core::driver::descriptor::UsageHook,
        yes: bool,
    },
    DigestHook {
        provider: String,
        launch: Option<String>,
        worker: bool,
        work_budget_ms: Option<u64>,
    },
    ProviderHook {
        caller_session: bool,
        activity_only: bool,
        provider: String,
        worker: bool,
        work_budget_ms: Option<u64>,
    },
    HookFlush {
        log_id: String,
    },
    ReplyNoticeWorker {
        batch_id: String,
        log_id: String,
    },
    RequestObserver {
        request_id: String,
    },
    Upgrade {
        channel: Option<tmt_core::native_install::Channel>,
        exact: Option<String>,
        unpin: bool,
        yes: bool,
        allow_schema_ahead: bool,
    },
    NativeRefreshSkills {
        managed: bool,
    },
    NativeRefreshIntegrations,
    NativeRenameDatabase,
    NativeCompactDatabase,
    Storage,
    NativeUpgradeExtensions {
        plan: bool,
        progress: bool,
        complete: bool,
    },
    Uninstall {
        purge: bool,
        yes: bool,
        prefix: Option<String>,
    },
    NativeInstallHandoff {
        probe: bool,
        version: u32,
    },
    NativeSchema {
        source_sha: String,
    },
    NativeInstall {
        product: tmt_core::native_install::Product,
        archive: String,
        manifest: String,
        prefix: String,
        channel: tmt_core::native_install::Channel,
        pin: tmt_core::native_install::PinAction,
    },
}
/// Explicit output boundary inventory. The exhaustive match forces every new invocation
/// to be classified before it can be dispatched.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum OutputBoundary {
    Paired,
    Exact,
    Protocol,
    Interactive,
    External,
    Streaming,
}

impl Invocation {
    pub fn output_boundary(&self) -> OutputBoundary {
        match self {
            Self::Init
            | Self::Config(..)
            | Self::NotesPath { .. }
            | Self::Identity(..)
            | Self::Room(..)
            | Self::Terminal(..)
            | Self::Role { .. }
            | Self::Preamble(..)
            | Self::WhoamiContext
            | Self::Discover { .. }
            | Self::List { .. }
            | Self::Bind { .. }
            | Self::GuardedBind { .. }
            | Self::BindMarked { .. }
            | Self::Remove { .. }
            | Self::Rename { .. }
            | Self::Whoami
            | Self::Unbind
            | Self::Reply { .. }
            | Self::Result { .. }
            | Self::ExchangeFlow { .. }
            | Self::SendNow { .. }
            | Self::Inbox { .. }
            | Self::Answer { .. }
            | Self::Host(..)
            | Self::Install { .. }
            | Self::Storage
            | Self::Channel(..)
            | Self::Check { .. }
            | Self::ExtensionHooks(..)
            | Self::Completion { .. }
            | Self::FocusClient => OutputBoundary::Paired,
            Self::Setup { status: true, .. } | Self::Tick(TickOperation::Status) => {
                OutputBoundary::Paired
            }
            Self::Exchange {
                operation: ExchangeOperation::Listen { .. },
                ..
            } => OutputBoundary::Streaming,
            Self::Exchange { .. } => OutputBoundary::Paired,
            Self::Help(..)
            | Self::Version
            | Self::CompletionScript(..)
            | Self::Complete(..)
            | Self::Learn { .. } => OutputBoundary::Exact,
            Self::Api
            | Self::ApiSession
            | Self::ConsumptionSample
            | Self::AllowancePush { .. }
            | Self::Mcp { .. }
            | Self::ChannelServer { .. }
            | Self::PtyServe { .. }
            | Self::DigestHook { .. }
            | Self::ProviderHook { .. }
            | Self::HookFlush { .. }
            | Self::ReplyNoticeWorker { .. }
            | Self::RequestObserver { .. }
            | Self::NativeRefreshSkills { .. }
            | Self::NativeRefreshIntegrations
            | Self::NativeRenameDatabase
            | Self::NativeCompactDatabase
            | Self::NativeUpgradeExtensions { .. }
            | Self::NativeSchema { .. }
            | Self::NativeInstall { .. }
            | Self::NativeInstallHandoff { .. } => OutputBoundary::Protocol,
            Self::Run { .. } | Self::Resume { .. } | Self::Attach { .. } => {
                OutputBoundary::Interactive
            }
            Self::Extension { .. } => OutputBoundary::External,
            Self::Talk { .. }
            | Self::TalkRemote { .. }
            | Self::Orch(..)
            | Self::Driver(..)
            | Self::WorkspaceRestore { .. }
            | Self::WorkspaceShow { .. }
            | Self::WorkspaceSave { .. }
            | Self::WorkspaceList { .. }
            | Self::WorkspaceRemove { .. }
            | Self::ExtensionInstall(..)
            | Self::Setup { .. }
            | Self::Upgrade { .. }
            | Self::Uninstall { .. }
            | Self::Stop { .. }
            | Self::Focus { .. }
            | Self::Tick(..) => OutputBoundary::Streaming,
        }
    }
}

/// A member's extra terminals, read through the extension API's `terminal.*` operations.
#[derive(Debug, Clone, PartialEq)]
pub enum TerminalOperation {
    /// Read-only: the member's extra terminals, oldest first (`terminal.list`).
    List { member: String },
    /// Read-only: one extra terminal's screen as text (`terminal.read`), by its
    /// `tmt/terminal/<id>` reference or bare id.
    Read { terminal: String },
}

#[derive(Debug, Clone, PartialEq)]
pub enum RoomOperation {
    Create(String),
    List,
    Show(String),
    Retire(String),
    Membership {
        room: String,
        identity: Option<String>,
        change: tmt_core::room::MembershipChange,
    },
    Dispatch {
        room: String,
        message: String,
        identity: Option<String>,
        operation_id: Option<String>,
        kind: tmt_core::request::RequestKind,
    },
}

#[derive(Debug, Clone, PartialEq)]
pub struct TalkOptions {
    pub urgent: bool,
    /// A person's own text typed into the agent's pane as is, not a request to the agent.
    pub passthrough: bool,
    pub digest_kind: tmt_core::request::digest::DigestKind,
    pub room: Option<String>,
    pub force: bool,
    pub detach: bool,
    pub delay_seconds: Option<f64>,
    pub timeout_seconds: Option<f64>,
    pub no_preamble: bool,
}

pub use tmt_command_output::ContentInput;

#[derive(Debug, Clone, PartialEq)]
pub enum ExtensionInstallRequest {
    Install {
        name: String,
        prefix: Option<String>,
        channel: Option<tmt_core::native_install::Channel>,
        to: Option<String>,
        archive: Option<String>,
        manifest: Option<String>,
        yes: bool,
        /// Restore the exact recorded artifact, retaining the damaged release.
        repair: bool,
        /// Publish the release's agent skills without asking.
        skills: bool,
    },
    Upgrade {
        name: String,
        prefix: Option<String>,
        channel: Option<tmt_core::native_install::Channel>,
        to: Option<String>,
        unpin: bool,
        yes: bool,
    },
    Uninstall {
        name: String,
        prefix: Option<String>,
        yes: bool,
    },
    List {
        prefix: Option<String>,
        check: bool,
    },
}

/// `tmt driver`: approve, list and remove consented host drivers.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum DriverRequest {
    Install { path: String, yes: bool },
    List,
    Remove(String),
}

/// `tmt host`: what each terminal host offers.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum HostRequest {
    Templates,
}

#[derive(Debug, Clone, PartialEq)]
pub enum ExtensionHooksRequest {
    Enable(String),
    Disable(String),
    List,
}

/// Which binding's enrollments a `tmt channel` command acts on.
#[derive(Debug, Clone, PartialEq)]
pub enum EnrollmentSelector {
    /// An identity name, UUID or pane, resolved to its current binding.
    Target(String),
    /// An exact binding ID, which may no longer be current.
    Binding(String),
}

#[derive(Debug, Clone, PartialEq)]
pub struct ChannelRequest {
    pub selector: EnrollmentSelector,
    /// `None` inspects; `Some` recovers exactly this generation.
    pub recover: Option<String>,
}

#[derive(Debug, Clone, PartialEq)]
pub enum ConfigRequest {
    Show,
    Set {
        key: String,
        value: String,
        global: bool,
    },
    Clear {
        key: Option<String>,
    },
}

#[derive(Debug, Clone, PartialEq)]
pub enum IdentityRequest {
    Create(String),
    /// `expect_name` pins the selected UUID to the name its caller last saw.
    Show {
        name: Option<String>,
        expect_name: Option<String>,
    },
    List(Vec<IdentityFilterRequest>),
    Metadata {
        identity: Option<String>,
        operation: IdentityMetadataRequest,
    },
    Status {
        identity: Option<String>,
        operation: IdentityStatusRequest,
    },
}

#[derive(Debug, Clone, PartialEq)]
pub enum IdentityStatusRequest {
    Show,
    Set {
        activity: String,
        mood: Option<String>,
        ttl_ms: u64,
    },
    Clear,
}

#[derive(Debug, Clone, PartialEq)]
pub enum IdentityFilterRequest {
    Equals { key: String, value: String },
    Has(String),
}

#[derive(Debug, Clone, PartialEq)]
pub enum IdentityMetadataRequest {
    Apply,
    Set { key: String, value: String },
    Get { key: String },
    List,
    Remove { key: String },
}

#[derive(Debug, Clone, PartialEq)]
pub enum PreambleRequest {
    Show(Option<String>),
    Set { name: String, content: String },
    Clear(String),
}

#[derive(Debug, Clone, PartialEq)]
pub enum RoleOperation {
    Show,
    Set(ContentInput),
    Clear,
}

#[derive(Debug, Clone, PartialEq)]
pub enum ExchangeOperation {
    Withdraw {
        request_id: String,
        reason: String,
    },
    List {
        limit: Option<u64>,
        after: Option<u64>,
    },
    Show {
        request_id: String,
        incoming: bool,
    },
    Ack {
        request_id: String,
        revision: u64,
        incoming: bool,
    },
    Ackall {
        incoming: bool,
    },
    Listen {
        room: Option<String>,
        timeout_seconds: f64,
        debounce_seconds: f64,
    },
}

pub use tmt_command_output::OutputMode;

#[derive(Debug, PartialEq)]
pub struct Parsed {
    /// Bare root invocation: show local getting-started guidance before help.
    pub start_here: bool,
    /// The launch-baked legacy root spelling; never changes the invocation.
    pub legacy_hook: bool,
    pub invocation: Invocation,
    pub mode: OutputMode,
}

#[derive(Debug, PartialEq)]
pub struct ParseError {
    pub hint: Option<String>,
    pub code: &'static str,
    pub message: String,
    pub mode: OutputMode,
}

/// Which identities `tmt ls` shows: one lifetime or both, only the caller's
/// tmux session, and whether offline identities with nothing to resume are
/// folded into one line. `detected` adds one discovery scan; the other
/// fields never select what it scans.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct ListScope {
    pub lifetime: Option<tmt_core::identity::Lifetime>,
    pub here: bool,
    pub all: bool,
    pub detected: Option<DetectedScope>,
}

/// What `tmt ls --detected` scans: discovery's own selection, or the host and
/// socket given with it.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct DetectedScope {
    pub host: Option<String>,
    pub socket: Option<String>,
}
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum OrchOperation {
    SendJob {
        job: String,
        identity: Option<String>,
        operation_id: Option<String>,
        yes: bool,
    },
    Jobs {
        owner: Option<String>,
        room: Option<String>,
        limit: u16,
        cursor: Option<String>,
    },
    ShowJob {
        job: String,
    },
    Write {
        operation: OrchWriteOperation,
        yes: bool,
    },
    Overview {
        range_days: u8,
        at: Option<String>,
        plan: Option<String>,
        member_query: Option<String>,
    },
    Plans {
        plan: Option<String>,
    },
    Preview {
        file: std::path::PathBuf,
        range_days: u8,
        at: Option<String>,
        plan: Option<String>,
        member_query: Option<String>,
    },
    Why {
        subject: String,
        before: Option<u64>,
        limit: u16,
    },
    Talks {
        member_query: Option<String>,
        limit: Option<u16>,
        after: Option<String>,
    },
    Routes {
        at: Option<String>,
        member_query: Option<String>,
        limit: Option<u16>,
        after: Option<String>,
    },
}
/// What `learn --skill` prints instead of the entry: one embedded reference,
/// or the list of reference topics.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum LearnReference {
    Topic(String),
    Topics,
}
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum OrchWriteOperation {
    AddJob {
        file: std::path::PathBuf,
    },
    EditJob {
        job: String,
        file: std::path::PathBuf,
    },
    PauseJob {
        job: String,
    },
    ResumeJob {
        job: String,
    },
    RemoveJob {
        job: String,
    },
    ReassignJob {
        job: String,
        member: String,
    },
    AddPlan {
        file: std::path::PathBuf,
    },
    SetPlan {
        plan: String,
        file: std::path::PathBuf,
    },
    RemovePlan {
        plan: String,
    },
    Focus {
        member: String,
        duration_ms: Option<u64>,
    },
    SetLeads {
        members: Vec<String>,
        identity: Option<String>,
    },
    /// `duration_ms` `None` lasts to the end of the restricting slot, at most 24 hours.
    AllowRoute {
        from: String,
        to: String,
        duration_ms: Option<u64>,
        identity: Option<String>,
    },
    ResumeTalks {
        first: String,
        second: String,
        identity: Option<String>,
    },
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum TickTimerAction {
    Preview,
    Status,
    Install,
    Remove,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum TickOperation {
    Timer { action: TickTimerAction, yes: bool },
    Once,
    Run,
    Status,
}

/// The owner of one of a member's extra terminals, for `__pty-serve` (#5991).
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct PtyTerminal {
    pub owner: String,
    pub member_pid: u64,
    pub member_start: String,
    pub created_ms: u64,
    pub directory: std::path::PathBuf,
}

#[cfg(test)]
mod output_boundary_tests {
    use super::*;

    #[test]
    fn exchange_list_is_paired_and_listener_keeps_its_live_boundary() {
        let exchange = |operation| Invocation::Exchange {
            identity: None,
            operation,
        };
        assert_eq!(
            exchange(ExchangeOperation::List {
                limit: None,
                after: None
            })
            .output_boundary(),
            OutputBoundary::Paired
        );
        assert_eq!(
            exchange(ExchangeOperation::Listen {
                room: None,
                timeout_seconds: 1.0,
                debounce_seconds: 0.1
            })
            .output_boundary(),
            OutputBoundary::Streaming
        );
    }
}
