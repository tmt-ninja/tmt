//! Workspace action vocabulary. Keys belong to Config scopes; this catalog
//! supplies one name/label/description used by parsing, menus and key guidance.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum OpsUiAction {
    ResizePane,
    Agents,
    Activity,
    QuotaDetails,
    SavingsUnit,
    UsageControls,
    CycleTokRange,
    CycleActivityWindow,
    DigestPreviousWindow,
    Inspect,
    MonitorDetails,
    Rename,
    DigestDetails,
    MemberSession,
    SwitchTool,
    MemberNotes,
    MemberLabel,
    MarkRead,
    Unread,
    KeepReply,
    KeepMessage,
    MemberBack,
    TerminalNew,
    TerminalType,
    TerminalFullScreen,
    TerminalClose,
    TerminalRename,
    /// The focused pane full screen; Esc returns (#7256).
    Zoom,
    Previous,
    Next,
    Fold,
    Expand,
    PageUp,
    PageDown,
    First,
    Last,
    Search,
    Help,
    Quit,
    Sort,
    ReverseSort,
    PaneTalk,
    PaneMeasure,
    Timers,
    AllTimers,
    WorkspaceSnapshots,
    OpenWeb,
    DiscoverAgents,
    HideSquad,
    ShowSquad,
    RevealHidden,
    ClearScope,
    Manage,
    CreateSquad,
    NewMember,
    RunCommand,
    IdleAlert,
    RemoveMembership,
    MoveMembership,
    OrderMember,
    RenameMember,
    RemoveMember,
    DeleteSquad,
    ScrollUp,
    ScrollDown,
    ScrollPageUp,
    ScrollPageDown,
    ScrollTop,
    ScrollBottom,
    // Orchestration tab controls (#4893); they act only on that tab.
    OrchestrationDay,
    OrchestrationWeek,
    OrchestrationMonth,
    OrchestrationPlans,
    OrchestrationNow,
    OrchestrationEarlier,
    OrchestrationLater,
    AllowOnce,
    OwnerView,
    DeckPrevious,
    DeckNext,
    DismissSuggestion,
    FocusHour,
    EndFocus,
    ReleaseHeld,
    Why,
    OrchestrationSection,
    JobPause,
    JobRun,
    OrchestrationEdit,
    JobNew,
    PlanToggle,
    PlanOnly,
}

pub struct OpsUiSpec {
    pub action: OpsUiAction,
    pub name: &'static str,
    pub label: &'static str,
    pub description: &'static str,
    pub rank: u8,
}
macro_rules! spec {
    ($action:ident, $name:literal, $label:literal, $description:literal, $rank:literal) => {
        OpsUiSpec {
            action: OpsUiAction::$action,
            name: $name,
            label: $label,
            description: $description,
            rank: $rank,
        }
    };
}
const SPECS: &[OpsUiSpec] = &[
    spec!(
        Rename,
        "rename",
        "rename",
        "rename the selected agent or squad in Edit",
        7
    ),
    spec!(
        SwitchTool,
        "switch-tool",
        "switch tool",
        "switch the selected agent to another AI tool through its host template",
        13
    ),
    spec!(
        IdleAlert,
        "idle-alert",
        "idle alert",
        "edit the selected squad idle alert",
        7
    ),
    spec!(
        RunCommand,
        "run-command",
        "run command",
        "run a local command and review its result",
        11
    ),
    spec!(
        NewMember,
        "new-member",
        "new",
        "create an agent using the selected host launch template",
        7
    ),
    spec!(
        MemberSession,
        "member-session",
        "Session…",
        "read the selected agent's host and remembered session, then review resume or move",
        12
    ),
    spec!(
        MemberNotes,
        "member-checklist",
        "checklist",
        "read and edit the selected agent's Checklist",
        12
    ),
    spec!(
        MemberLabel,
        "member-label",
        "label",
        "label the selected agent",
        14
    ),
    spec!(
        MemberBack,
        "member-back",
        "back",
        "leave a built-in-host agent's full-screen terminal for the board; the key never reaches the agent",
        6
    ),
    spec!(
        TerminalNew,
        "terminal-new",
        "new terminal",
        "open a login shell under the selected built-in-host agent, in its working directory",
        6
    ),
    spec!(
        TerminalType,
        "terminal-type",
        "type",
        "type into the selected terminal; the back key returns to the list",
        6
    ),
    spec!(
        TerminalFullScreen,
        "terminal-full-screen",
        "full screen",
        "show the selected terminal full screen; the back key returns to the list",
        6
    ),
    spec!(
        Zoom,
        "zoom",
        "zoom",
        "show the focused pane full screen; Esc returns",
        6
    ),
    spec!(
        TerminalRename,
        "terminal-rename",
        "rename terminal",
        "change the selected terminal's name for as long as it stays open",
        6
    ),
    spec!(
        TerminalClose,
        "terminal-close",
        "close",
        "close the selected terminal, asking first while a program runs in it",
        6
    ),
    spec!(
        Unread,
        "unread",
        "unread",
        "show the unread answers of the selected agent or squad, or of everyone",
        12
    ),
    spec!(
        MarkRead,
        "mark-read",
        "mark read",
        "mark every answer of the selected agent's conversation read",
        12
    ),
    spec!(
        ResizePane,
        "resize-pane",
        "resize",
        "adjust a visible pane boundary or reset its default",
        24
    ),
    spec!(
        MonitorDetails,
        "monitor-details",
        "details",
        "read the selected agent's full monitor values",
        12
    ),
    spec!(
        DigestDetails,
        "digest-details",
        "details tab",
        "show the next Digest Details tab: Impact, Delivery, Evidence",
        12
    ),
    spec!(
        ScrollUp,
        "scroll-up",
        "scroll up",
        "scroll the focused response one line up",
        21
    ),
    spec!(
        ScrollDown,
        "scroll-down",
        "scroll down",
        "scroll the focused response one line down",
        21
    ),
    spec!(
        ScrollPageUp,
        "scroll-page-up",
        "page up",
        "scroll the focused response one page up",
        23
    ),
    spec!(
        ScrollPageDown,
        "scroll-page-down",
        "page down",
        "scroll the focused response one page down",
        23
    ),
    spec!(
        ScrollTop,
        "scroll-top",
        "top",
        "scroll to the start of the focused response",
        23
    ),
    spec!(
        ScrollBottom,
        "scroll-bottom",
        "bottom",
        "scroll to the end of the focused response",
        23
    ),
    spec!(Agents, "agents", "Agents", "show the squad workspace", 20),
    spec!(
        Activity,
        "activity",
        "Activity",
        "show usage, rules and jobs",
        20
    ),
    spec!(
        UsageControls,
        "usage-controls",
        "usage chart",
        "focus interval, range and usage buckets",
        12
    ),
    spec!(
        CycleTokRange,
        "cycle-tok-range",
        "TOK range",
        "cycle the shared Agents and Digest TOK range",
        12
    ),
    spec!(
        CycleActivityWindow,
        "cycle-activity-window",
        "activity window",
        "cycle the Agents activity window",
        12
    ),
    spec!(
        DigestPreviousWindow,
        "digest-previous-window",
        "previous range",
        "select the preceding Digest window",
        12
    ),
    spec!(
        SavingsUnit,
        "savings-unit",
        "unit",
        "cycle the Digest estimate between tokens, percent and list-price cost",
        12
    ),
    spec!(
        QuotaDetails,
        "quota-details",
        "quota details",
        "inspect reported subscription windows",
        13
    ),
    spec!(
        Inspect,
        "inspect",
        "inspect",
        "inspect the selected target",
        0
    ),
    spec!(
        Previous,
        "previous",
        "previous",
        "select the previous visible target",
        21
    ),
    spec!(Next, "next", "next", "select the next visible target", 21),
    spec!(Fold, "fold", "collapse", "collapse the selected squad", 22),
    spec!(Expand, "expand", "expand", "expand the selected squad", 22),
    spec!(PageUp, "page-up", "page up", "move one page up", 23),
    spec!(PageDown, "page-down", "page down", "move one page down", 23),
    spec!(
        First,
        "first",
        "first",
        "select the first visible target",
        23
    ),
    spec!(Last, "last", "last", "select the last visible target", 23),
    spec!(Search, "search", "search", "search the current list", 15),
    spec!(Help, "help", "help", "show effective scoped bindings", 25),
    spec!(Quit, "quit", "quit", "close the board", 26),
    spec!(Sort, "sort", "sort", "cycle the squad tree sort", 10),
    spec!(PaneTalk, "pane-talk", "Talk", "show the Talk pane", 11),
    spec!(
        PaneMeasure,
        "pane-measure",
        "Measure",
        "show the Measure pane",
        11
    ),
    spec!(
        ReverseSort,
        "reverse-sort",
        "reverse",
        "reverse the current sort",
        11
    ),
    spec!(
        Timers,
        "timers",
        "timers",
        "show the selected scope's timers",
        12
    ),
    spec!(
        AllTimers,
        "all-timers",
        "timers",
        "show all-room timers",
        12
    ),
    spec!(
        HideSquad,
        "hide-squad",
        "Hide squad",
        "hide the selected squad in Agents",
        6
    ),
    spec!(
        ShowSquad,
        "show-squad",
        "Show squad",
        "remove the selected squad from saved hidden squads",
        6
    ),
    spec!(
        RevealHidden,
        "reveal-hidden",
        "show",
        "reveal hidden squads for this session",
        12
    ),
    spec!(
        ClearScope,
        "clear-scope",
        "clears",
        "clear this session's launch scope",
        12
    ),
    spec!(
        WorkspaceSnapshots,
        "workspace-snapshots",
        "snapshots",
        "preview saved workspace snapshots and review a guarded restore",
        12
    ),
    spec!(
        OpenWeb,
        "open-web",
        "web",
        "open the web UI in the browser with tmt remote open",
        12
    ),
    spec!(
        DiscoverAgents,
        "discover-agents",
        "add agent",
        "find an agent already running and review its binding",
        13
    ),
    spec!(Manage, "manage", "manage", "manage the selected squad", 6),
    spec!(
        RenameMember,
        "rename-member",
        "rename",
        "review a UUID-safe member rename",
        7
    ),
    spec!(
        RemoveMember,
        "remove-member",
        "close",
        "stop through its host and delete this identity after confirmation",
        8
    ),
    spec!(
        DeleteSquad,
        "delete-squad",
        "delete",
        "move this squad's agents to Common pool, then close its room after confirmation",
        8
    ),
    spec!(
        CreateSquad,
        "create-squad",
        "create",
        "create a squad with reviewed lead and members",
        7
    ),
    spec!(
        RemoveMembership,
        "remove-membership",
        "leave squad",
        "confirm removal of this squad membership only",
        8
    ),
    spec!(
        OrchestrationDay,
        "orchestration-day",
        "day",
        "show one day of plans and policies on the Orchestration tab",
        14
    ),
    spec!(
        OrchestrationWeek,
        "orchestration-week",
        "week",
        "show seven days on the Orchestration tab",
        14
    ),
    spec!(
        OrchestrationMonth,
        "orchestration-month",
        "month",
        "show thirty days on the Orchestration tab",
        14
    ),
    spec!(
        OrchestrationPlans,
        "orchestration-plans",
        "plans",
        "switch the Orchestration tab between members and plans",
        10
    ),
    spec!(
        OrchestrationNow,
        "orchestration-now",
        "now",
        "show the Orchestration tab at the current time",
        12
    ),
    spec!(
        OrchestrationEarlier,
        "orchestration-earlier",
        "earlier",
        "move the Orchestration time to the previous change",
        11
    ),
    spec!(
        OrchestrationLater,
        "orchestration-later",
        "later",
        "move the Orchestration time to the next change",
        11
    ),
    spec!(
        AllowOnce,
        "allow-once",
        "allow once",
        "preview allowing the selected blocked route once",
        7
    ),
    spec!(
        OwnerView,
        "owner-view",
        "owner",
        "open the Digest owner page of Activity's bottom deck",
        7
    ),
    spec!(
        DeckPrevious,
        "deck-previous",
        "previous page",
        "show the previous page of Activity's bottom deck: Rules, Jobs or Owner",
        7
    ),
    spec!(
        DeckNext,
        "deck-next",
        "next page",
        "show the next page of Activity's bottom deck: Rules, Jobs or Owner",
        7
    ),
    spec!(
        DismissSuggestion,
        "dismiss-suggestion",
        "dismiss",
        "drop the selected Digest owner suggestion without changing anything",
        7
    ),
    spec!(
        FocusHour,
        "focus-hour",
        "focus",
        "preview one hour of focus for the selected member",
        7
    ),
    spec!(
        EndFocus,
        "end-focus",
        "end focus",
        "preview ending the selected member's focus",
        8
    ),
    spec!(
        ReleaseHeld,
        "release-held",
        "release held",
        "preview releasing the selected pair's held messages",
        8
    ),
    spec!(
        Why,
        "why",
        "why",
        "read the selected member's recorded decisions",
        9
    ),
    spec!(
        OrchestrationSection,
        "orchestration-section",
        "section",
        "move to the next Orchestration section",
        6
    ),
    spec!(
        JobPause,
        "job-pause",
        "pause",
        "pause or resume the selected job, after a confirm",
        7
    ),
    spec!(
        JobRun,
        "job-run",
        "run now",
        "run the selected job once now, after a confirm",
        7
    ),
    spec!(
        OrchestrationEdit,
        "orchestration-edit",
        "edit",
        "edit the selected job, or show the command that edits the selected plan",
        8
    ),
    spec!(
        JobNew,
        "job-new",
        "new",
        "add a job for the selected member",
        8
    ),
    spec!(
        PlanToggle,
        "plan-toggle",
        "on/off",
        "turn the selected plan on or off, after a confirm",
        7
    ),
    spec!(
        PlanOnly,
        "plan-only",
        "its members",
        "show only the members the selected plan applies to; again shows all",
        6
    ),
    spec!(
        OrderMember,
        "order-member",
        "move",
        "reorder or nest the selected member in the Agents tree",
        9
    ),
    spec!(
        MoveMembership,
        "move-membership",
        "move",
        "add or move the selected member to a squad",
        9
    ),
    spec!(
        KeepReply,
        "keep-reply",
        "keep reply",
        "toggle keeping the reply to this message in Talk",
        7
    ),
    spec!(
        KeepMessage,
        "keep-message",
        "keep",
        "keep one of this conversation's recent replies",
        7
    ),
];
impl OpsUiAction {
    pub fn parse(name: &str) -> Option<Self> {
        SPECS
            .iter()
            .find(|spec| spec.name == name)
            .map(|spec| spec.action)
    }
    pub fn spec(self) -> &'static OpsUiSpec {
        SPECS
            .iter()
            .find(|spec| spec.action == self)
            .expect("every UI action has a catalog entry")
    }
    /// Strip controls already carry their configured key beside the control.
    pub fn footer_hint(self) -> bool {
        !matches!(self, Self::PaneTalk | Self::PaneMeasure)
    }
    pub fn strip_actions() -> impl Iterator<Item = Self> {
        SPECS
            .iter()
            .map(|spec| spec.action)
            .filter(|action| !action.footer_hint())
    }
    pub fn menu_label(self) -> Option<&'static str> {
        match self {
            Self::MonitorDetails => Some("Observed values (Measure)"),
            Self::MemberSession => Some("Member session"),
            Self::MemberLabel => Some("Label agent"),
            Self::RenameMember => Some("Rename agent"),
            Self::RemoveMember => Some("Close and delete"),
            Self::MoveMembership => Some("Move to squad"),
            _ => None,
        }
    }
    /// These member actions remain discoverable without a keyboard binding.
    pub fn menu_actions() -> impl Iterator<Item = Self> {
        SPECS
            .iter()
            .map(|spec| spec.action)
            .filter(|action| action.menu_label().is_some())
    }
    /// Controls of the Orchestration tab, bound only in its key scope.
    pub fn orchestration(self) -> bool {
        matches!(
            self,
            Self::OrchestrationDay
                | Self::OrchestrationWeek
                | Self::OrchestrationMonth
                | Self::OrchestrationPlans
                | Self::OrchestrationNow
                | Self::OrchestrationEarlier
                | Self::OrchestrationLater
                | Self::AllowOnce
                | Self::OwnerView
                | Self::DeckPrevious
                | Self::DeckNext
                | Self::DismissSuggestion
                | Self::FocusHour
                | Self::EndFocus
                | Self::ReleaseHeld
                | Self::Why
                | Self::OrchestrationSection
                | Self::JobPause
                | Self::JobRun
                | Self::OrchestrationEdit
                | Self::JobNew
                | Self::PlanToggle
                | Self::PlanOnly
        )
    }
    pub fn acts_on_member(self) -> bool {
        matches!(
            self,
            Self::RemoveMember
                | Self::RemoveMembership
                | Self::MoveMembership
                | Self::OrderMember
                | Self::RenameMember
                | Self::MonitorDetails
                | Self::MemberSession
                | Self::SwitchTool
                | Self::MemberNotes
                | Self::MarkRead
                | Self::MemberBack
        )
    }
}

/// Stable names for retained pane ratios and explicitly authored resize actions.
#[derive(Debug, Clone, Copy, PartialEq, Eq, PartialOrd, Ord)]
pub enum ResizeBoundary {
    AgentsColumns,
    AgentsRows,
    AgentsUsage,
    DigestColumns,
    DigestRows,
}
impl ResizeBoundary {
    pub const ALL: [Self; 5] = [
        Self::AgentsColumns,
        Self::AgentsRows,
        Self::AgentsUsage,
        Self::DigestColumns,
        Self::DigestRows,
    ];
    pub fn name(self) -> &'static str {
        match self {
            Self::AgentsColumns => "agents-columns",
            Self::AgentsRows => "agents-rows",
            Self::AgentsUsage => "agents-usage",
            Self::DigestColumns => "digest-columns",
            Self::DigestRows => "digest-rows",
        }
    }
    /// The current name, or the Overview name that the merged Agents tab kept under a new one.
    pub fn parse(name: &str) -> Option<Self> {
        Self::ALL
            .into_iter()
            .find(|id| id.name() == name)
            .or(match name {
                "overview-columns" => Some(Self::AgentsColumns),
                "overview-usage" => Some(Self::AgentsUsage),
                _ => None,
            })
    }
    pub fn columns(self) -> bool {
        matches!(self, Self::AgentsColumns | Self::DigestColumns)
    }
    pub fn accepts(self, direction: &str) -> bool {
        direction == "reset"
            || if self.columns() {
                matches!(direction, "left" | "right")
            } else {
                matches!(direction, "up" | "down")
            }
    }
}
