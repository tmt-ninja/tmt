//! `ops.toml`: the user's file, beside TMT's global configuration.
//! Named edits pass through one format-preserving writer.

use crate::core::{Core, SquadError};
use crate::split::{Size, Split};
use crate::{
    action::{Bindings, parse_bindings, preset},
    filter::{Filter, Row},
};
use serde_json::{Value, json};
use std::{
    collections::BTreeMap,
    fs,
    io::{self, Read},
    path::{Path, PathBuf},
    time::Duration,
};
use tmt_extension_state::{Document as StateDocument, UpdateError};
use toml_edit::{DocumentMut, Item, Table, TableLike, value};

mod edit;
mod idle_alert;
mod launch;
mod rebind;
mod rename;
mod settings;
mod sourced;
mod states;
mod unread;
mod workspace;
pub use states::{Rank, States};
pub(crate) use unread::ReadMarkers;
pub use workspace::{
    ActivityWindow, BoardLabel, DigestPanel, DigestPanels, LabelEdit, OpsKeyScope, OpsLayout,
    OpsPreferences, OpsSort, OverviewColumn, OverviewDirection, OverviewPanel, OverviewPanels,
    Panel, PanelSetting, Panels, TokRange, WorkspaceLabels,
};
pub(crate) use workspace::{
    HOST_ACTION_KEY, admit_action as admit_workspace_action, defaults as workspace_defaults,
    valid_label_glyph, valid_label_name,
};

/// A Config-owned write location. The event is always a separate literal key.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum BindingLocation {
    Global,
    Host(String),
    Section { squad: String, index: usize },
}
/// Effective dispatch value and its authored write owner, kept separate for retired entries.
pub struct ResolvedBinding {
    pub action: Option<crate::action::Action>,
    pub owner: Option<BindingLocation>,
    pub authored: Option<crate::action::Action>,
}

impl BindingLocation {
    pub fn label(&self, event: &str) -> String {
        let event = toml_edit::Key::new(event).to_string();
        match self {
            Self::Global => format!("bind.{event}"),
            Self::Host(host) => format!("bind.{host}.{event}"),
            Self::Section { squad, index } => {
                format!("squad.{squad}.section[{index}].bind.{event}")
            }
        }
    }
}

const FILE_LIMIT: u64 = 1024 * 1024;
/// What a busy document lock tells the user to do; an edit is never retried silently.
const WRITE_RETRY: &str = "Try the same change again.";
const MAX_SECTIONS: usize = 16;

fn split_value(split: &Split) -> Value {
    match split {
        Split::Pane(pane) => json!(pane.title()),
        Split::Group {
            direction,
            children,
        } => json!({
            "direction": match direction { Direction::LeftRight => "left-right", Direction::TopBottom => "top-bottom" },
            "sizes": children.iter().map(|(size, _)| match size {
                Size::Percent(n) => json!(n), Size::Grow(n) => json!(format!("{n}fr")),
            }).collect::<Vec<_>>(),
            "panes": children.iter().map(|(_, child)| split_value(child)).collect::<Vec<_>>(),
        }),
    }
}

/// The cold-start destination; `last` delegates to the retained view layer.
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq)]
pub enum StartupTab {
    #[default]
    Last,
    Agents,
    Activity,
}
impl StartupTab {
    pub fn parse(value: &str) -> Option<Self> {
        match value {
            "last" => Some(Self::Last),
            // Overview was merged into Agents: its name and saved value open Agents.
            "overview" | "agents" | "1" => Some(Self::Agents),
            "activity" | "2" => Some(Self::Activity),
            _ => None,
        }
    }
    pub fn flag(value: &str) -> Result<Self, String> {
        Self::parse(value)
            .filter(|tab| *tab != Self::Last)
            .ok_or_else(|| {
                "Tab must be agents or activity (also 1–2; overview opens agents).".into()
            })
    }
    pub fn name(self) -> &'static str {
        match self {
            Self::Last => "last",
            Self::Agents => "agents",
            Self::Activity => "activity",
        }
    }
}

/// Per-squad observation/reminder policy; enabling never installs hooks.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct Reminders {
    pub enabled: bool,
    pub stale_after: Duration,
}

impl Default for Reminders {
    fn default() -> Self {
        Self {
            enabled: false,
            stale_after: Duration::from_secs(1800),
        }
    }
}

pub use idle_alert::IdleAlert;

/// The Digest tab's window: the supplier's savings window and, while the tab shows, the
/// usage range. It is per-viewer view state, never Config.
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq)]
pub enum DigestWindow {
    #[default]
    Day,
    Week,
    Month,
}

impl DigestWindow {
    pub const ALL: [Self; 3] = [Self::Day, Self::Week, Self::Month];

    pub fn parse(value: &str) -> Option<Self> {
        match value {
            "24h" | "1d" => Some(Self::Day),
            "7d" => Some(Self::Week),
            "30d" => Some(Self::Month),
            _ => None,
        }
    }

    pub fn argument(self) -> &'static str {
        match self {
            Self::Day => "24h",
            Self::Week => "7d",
            Self::Month => "30d",
        }
    }

    pub fn label(self) -> &'static str {
        match self {
            Self::Day => "1d",
            Self::Week => "7d",
            Self::Month => "30d",
        }
    }

    /// The usage range the Digest tab reads for this window.
    pub fn range(self) -> TokRange {
        match self {
            Self::Day => TokRange::Day,
            Self::Week => TokRange::Week,
            Self::Month => TokRange::Month,
        }
    }
}

/// How the shared Digest estimate is shown. Every unit comes from the one status
/// document already held, so choosing one never needs a new acquisition.
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq)]
pub enum SavingsUnit {
    #[default]
    Tokens,
    Percent,
    Cost,
}

impl SavingsUnit {
    pub fn parse(value: &str) -> Option<Self> {
        match value {
            "tokens" => Some(Self::Tokens),
            "percent" => Some(Self::Percent),
            "cost" => Some(Self::Cost),
            _ => None,
        }
    }

    pub fn argument(self) -> &'static str {
        match self {
            Self::Tokens => "tokens",
            Self::Percent => "percent",
            Self::Cost => "cost",
        }
    }

    /// Click and keyboard order on every surface: tokens, percent, cost, and back.
    pub fn next(self) -> Self {
        match self {
            Self::Tokens => Self::Percent,
            Self::Percent => Self::Cost,
            Self::Cost => Self::Tokens,
        }
    }
}

/// A board observation window, never persisted usage history.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct TokenWindow(u64);

impl Default for TokenWindow {
    fn default() -> Self {
        Self::MINUTE
    }
}

impl TokenWindow {
    pub const MINUTE: Self = Self(60_000);
    pub const FIVE_MINUTES: Self = Self(300_000);
    pub const HOUR: Self = Self(3_600_000);
    pub const DEFAULTS: [Self; 3] = [Self::MINUTE, Self::FIVE_MINUTES, Self::HOUR];

    pub fn parse(value: &str) -> Option<Self> {
        let (number, scale) = value
            .strip_suffix('m')
            .map(|n| (n, 60_000))
            .or_else(|| value.strip_suffix('h').map(|n| (n, 3_600_000)))?;
        if number.is_empty() || !number.bytes().all(|b| b.is_ascii_digit()) {
            return None;
        }
        let milliseconds = number.parse::<u64>().ok()?.checked_mul(scale)?;
        (60_000..=86_400_000)
            .contains(&milliseconds)
            .then_some(Self(milliseconds))
    }
    pub fn milliseconds(self) -> u64 {
        self.0
    }
    pub fn available(self, windows: [Self; 3]) -> Self {
        if windows.contains(&self) {
            self
        } else {
            windows[0]
        }
    }
    pub fn next(self, windows: [Self; 3]) -> Self {
        windows[(windows.iter().position(|w| *w == self).unwrap_or(2) + 1) % 3]
    }
    pub fn label(self) -> String {
        if self.0 >= 3_600_000 && self.0.is_multiple_of(3_600_000) {
            format!("{}h", self.0 / 3_600_000)
        } else {
            format!("{}m", self.0 / 60_000)
        }
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct TokenRate {
    pub enabled: bool,
    pub every: Duration,
    pub reduced_motion: bool,
    pub window: TokenWindow,
    pub windows: [TokenWindow; 3],
}

impl Default for TokenRate {
    fn default() -> Self {
        Self {
            enabled: false,
            every: Duration::from_secs(5),
            reduced_motion: false,
            window: TokenWindow::MINUTE,
            windows: TokenWindow::DEFAULTS,
        }
    }
}

/// One sort key; `-field` sorts descending. `state` follows the layout's order.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct SortKey {
    pub field: String,
    pub descending: bool,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Section {
    pub title: String,
    /// None shows every row.
    pub filter: Option<Filter>,
    pub sort: Vec<SortKey>,
    /// This section's own bindings, over `[bind]` and the host preset.
    pub bind: Bindings,
}

impl Section {
    fn read(table: &Table, place: &str) -> Result<Self, SquadError> {
        let text = |key: &str| -> Result<Option<&str>, SquadError> {
            table
                .get(key)
                .map(|item| {
                    item.as_str()
                        .ok_or_else(|| invalid(format!("`{place}.{key}` must be a string.")))
                })
                .transpose()
        };
        if let Some(key) = table
            .iter()
            .map(|(key, _)| key)
            .find(|key| !["title", "filter", "sort", "bind"].contains(key))
        {
            return Err(invalid(format!(
                "`{place}.{key}` is not a section setting."
            )));
        }
        let title = text("title")?
            .filter(|title| {
                !title.trim().is_empty()
                    && title.len() <= 80
                    && !title.chars().any(char::is_control)
            })
            .ok_or_else(|| invalid(format!("`{place}.title` must be one line of 1-80 bytes.")))?;
        let filter = text("filter")?
            .map(|filter| {
                Filter::parse(filter)
                    .map_err(|error| invalid(format!("`{place}.filter`: {error}.")))
            })
            .transpose()?;
        let sort = match table.get("sort") {
            None => Vec::new(),
            Some(item) => item
                .as_array()
                .ok_or_else(|| invalid(format!("`{place}.sort` must be an array of field names.")))?
                .iter()
                .map(|value| {
                    let key = value.as_str().unwrap_or_default();
                    let (descending, field) = key
                        .strip_prefix('-')
                        .map_or((false, key), |field| (true, field));
                    (!field.is_empty()
                        && field.bytes().all(|b| {
                            b.is_ascii_lowercase() || b.is_ascii_digit() || b == b'_' || b == b'-'
                        }))
                    .then(|| SortKey {
                        field: field.into(),
                        descending,
                    })
                    .ok_or_else(|| {
                        invalid(format!(
                            "`{place}.sort` entries are field names, optionally prefixed with '-'."
                        ))
                    })
                })
                .collect::<Result<_, _>>()?,
        };
        let bind = match table.get("bind") {
            None => Bindings::new(),
            Some(bind) => bindings_table(bind, &format!("{place}.bind"))?,
        };
        Ok(Self {
            title: title.into(),
            filter,
            sort,
            bind,
        })
    }

    pub fn includes(&self, row: &impl Row) -> bool {
        self.filter
            .as_ref()
            .is_none_or(|filter| filter.matches(row))
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Layout {
    Crew,
    PrQueue,
    Minimal,
    Team,
}

impl Layout {
    fn parse(name: &str) -> Option<Self> {
        match name {
            "crew" => Some(Self::Crew),
            "pr-queue" => Some(Self::PrQueue),
            "minimal" => Some(Self::Minimal),
            "team" => Some(Self::Team),
            _ => None,
        }
    }

    pub fn as_str(self) -> &'static str {
        match self {
            Self::Crew => "crew",
            Self::PrQueue => "pr-queue",
            Self::Minimal => "minimal",
            Self::Team => "team",
        }
    }

    /// Ordered state vocabulary; `add` starts members in the first state.
    pub fn states(self) -> &'static [&'static str] {
        match self {
            Self::Crew | Self::Team => &["working", "idle", "blocked", "review", "testing", "hold"],
            Self::PrQueue => &["preparing", "ready", "sent", "merged"],
            Self::Minimal => &[],
        }
    }

    /// Default state colors; `squad.<name>.states` overrides them.
    fn state_colors(self) -> &'static [(&'static str, &'static str)] {
        match self {
            Self::Crew | Self::Team => &[
                ("working", "working"),
                ("idle", "dim"),
                ("blocked", "blocked"),
                ("review", "review"),
                ("testing", "accent"),
                ("hold", "dim"),
            ],
            Self::PrQueue => &[
                ("preparing", "dim"),
                ("ready", "working"),
                ("sent", "review"),
                ("merged", "dim"),
            ],
            Self::Minimal => &[],
        }
    }

    /// Crew and team sort rows that owe the user a decision (`pending`) first.
    pub fn pending_first(self) -> bool {
        matches!(self, Self::Crew | Self::Team)
    }
}

/// Default team settings, expressed in the same configuration grammar as overrides.
const TEAM: &str = r#"
[team.board]
token_rate = { enabled = true }
[team.rows]
columns = [
    { name = "member", width = "22%", min = 12, max = 24 },
    { name = "state", width = "14%", min = 9, max = 10 },
    { name = "task", grow = 1, min = 20 },
    { name = "pr", width = "24%", min = 12, max = 28, priority = 6 },
    { name = "model", from = "session.model", max = 8, priority = 2 },
    { name = "tok_1", from = "usage.w1", format = "tokens", width = 7, min = 5, align = "right", priority = 1 },
    { name = "tok_2", from = "usage.w2", format = "tokens", width = 7, min = 5, align = "right", priority = 8 },
    { name = "tok_3", from = "usage.w3", format = "tokens", width = 7, min = 5, align = "right", priority = 9 },
]
lines = [["member", "state", "task", "pr", "model", "tok_1", "tok_2", "tok_3"], ["", "", { field = "pending", span = 6, token = "waiting" }]]
[team.fields.pr]
preset = "github-pr"
every = "60s"
[team.reminders]
enabled = true
stale_after = "30m"
"#;

const CREW: &str = r#"
[crew.rows]
columns = [
    { name = "member", width = 14 },
    { name = "state", width = 10 },
    { name = "task", grow = 1, min = 20 },
    { name = "pr_link", title = "PR", width = 12, priority = 6 },
    { name = "model", from = "session.model", max = 8, priority = 2 },
    { name = "tok_1", from = "usage.w1", format = "tokens", width = 7, min = 5, align = "right", priority = 1 },
    { name = "tok_2", from = "usage.w2", format = "tokens", width = 7, min = 5, align = "right", priority = 8 },
    { name = "tok_3", from = "usage.w3", format = "tokens", width = 7, min = 5, align = "right", priority = 9 },
]
lines = [["member", "state", "task", "pr_link", "model", "tok_1", "tok_2", "tok_3"]]
"#;

fn crew() -> &'static DocumentMut {
    static PRESET: std::sync::OnceLock<DocumentMut> = std::sync::OnceLock::new();
    PRESET.get_or_init(|| CREW.parse().expect("the crew preset is valid TOML"))
}

fn team() -> &'static DocumentMut {
    static PRESET: std::sync::OnceLock<DocumentMut> = std::sync::OnceLock::new();
    PRESET.get_or_init(|| TEAM.parse().expect("the team preset is valid TOML"))
}

/// `[tabs]`: see [`Config::tabs`]. Entries are tab keys: a squad name, or
/// [`crate::board::LEADS`] for the built-in tab.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Tabs {
    pub order: Vec<String>,
    /// Tabs that come first and stay in view when the tab line scrolls.
    pub pin: Vec<String>,
    pub hide: Vec<String>,
    pub colors: TabColors,
    /// `[tabs.leads.bind]`, over `[bind]` and the host preset.
    pub leads: Bindings,
    /// `[tabs.all.bind]`, over the `all` tab's own preset.
    pub all: Bindings,
    pub user: Vec<UserTab>,
}

impl Default for Tabs {
    fn default() -> Self {
        Self {
            order: vec![crate::tabs::ALL.into(), crate::tabs::LEADS.into()],
            pin: vec![crate::tabs::ALL.into()],
            hide: Vec::new(),
            colors: TabColors::default(),
            leads: Bindings::new(),
            all: Bindings::new(),
            user: Vec::new(),
        }
    }
}

/// A configured member view; selection applies before section shaping.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct UserTab {
    pub name: String,
    pub selection: Section,
    pub sections: Vec<Section>,
}

impl UserTab {
    fn read(name: &str, item: &Item) -> Result<Self, SquadError> {
        let place = format!("tabs.{name}");
        if !crate::squad::valid_name(name) {
            return Err(invalid(format!("`{place}` must use a squad-style name.")));
        }
        let mut table = item
            .as_table()
            .cloned()
            .ok_or_else(|| invalid(format!("`{place}` must be a [tabs.{name}] table.")))?;
        if let Some(key) = table
            .iter()
            .map(|(key, _)| key)
            .find(|key| !["filter", "sort", "section", "bind"].contains(key))
        {
            return Err(invalid(format!(
                "`{place}.{key}` is not a tab setting; use filter, sort, section or bind."
            )));
        }
        let sections = read_sections(
            table.remove("section").as_ref(),
            &format!("{place}.section"),
        )?;
        table.insert("title", value(name));
        let selection = Section::read(&table, &place)?;
        Ok(Self {
            name: name.into(),
            selection,
            sections,
        })
    }
}

fn read_sections(item: Option<&Item>, place: &str) -> Result<Vec<Section>, SquadError> {
    let Some(item) = item else {
        return Ok(Vec::new());
    };
    let tables = item
        .as_array_of_tables()
        .ok_or_else(|| invalid(format!("`{place}` must be [[{place}]] tables.")))?;
    if tables.len() > MAX_SECTIONS {
        return Err(invalid(format!(
            "`{place}` allows at most {MAX_SECTIONS} sections."
        )));
    }
    tables
        .iter()
        .enumerate()
        .map(|(index, table)| Section::read(table, &format!("{place}[{index}]")))
        .collect()
}

/// A built-in tab's table: only `bind`.
fn tab_bindings(item: &Item, place: &str) -> Result<Bindings, SquadError> {
    let table = item
        .as_table_like()
        .ok_or_else(|| invalid(format!("`{place}` must be a table.")))?;
    let mut bindings = Bindings::new();
    for (key, item) in table.iter() {
        match key {
            "bind" => bindings = bindings_table(item, &format!("{place}.bind"))?,
            other => {
                return Err(invalid(format!(
                    "`{place}.{other}` is not a tab setting; use bind."
                )));
            }
        }
    }
    Ok(bindings)
}

/// A list of tab names as tab keys, each at most once.
fn tab_list(item: &Item, place: &str) -> Result<Vec<String>, SquadError> {
    let array = item
        .as_array()
        .ok_or_else(|| invalid(format!("`{place}` must be a list of tab names.")))?;
    let mut keys: Vec<String> = Vec::new();
    for entry in array.iter() {
        let name = entry
            .as_str()
            .ok_or_else(|| invalid(format!("`{place}` must be a list of tab names.")))?;
        let key = match name {
            "leads" => crate::board::LEADS.to_owned(),
            "all" => crate::board::ALL.to_owned(),
            _ if name.starts_with("tab:") => {
                let tab = &name[4..];
                if !crate::squad::valid_name(tab) || crate::tabs::reserved(tab) {
                    return Err(invalid(format!(
                        "`{place}` names invalid user tab `{name}`."
                    )));
                }
                crate::tabs::user_key(tab)
            }
            _ => {
                let squad = name.strip_prefix("squad:").unwrap_or(name);
                if !crate::squad::valid_name(squad) {
                    return Err(invalid(format!(
                        "`{place}` names `{name}`, which is not `leads`, `all` or a squad name."
                    )));
                }
                squad.to_owned()
            }
        };
        if keys.contains(&key) {
            return Err(invalid(format!("`{place}` names `{name}` twice.")));
        }
        keys.push(key);
    }
    Ok(keys)
}

/// `[tabs.colors]`: the `waiting` and `blocked` tokens by default; any
/// token, or an older color name, may replace them.
fn tab_colors(item: &Item) -> Result<TabColors, SquadError> {
    let mut colors = TabColors::default();
    let table = item
        .as_table_like()
        .ok_or_else(|| invalid("`tabs.colors` must be a table."))?;
    for (key, value) in table.iter() {
        let slot = match key {
            "waiting" => &mut colors.waiting,
            "blocked" => &mut colors.blocked,
            other => {
                return Err(invalid(format!(
                    "`tabs.colors.{other}` is not a tab state; use waiting or blocked."
                )));
            }
        };
        *slot = value
            .as_str()
            .filter(|color| crate::look::known(color))
            .ok_or_else(|| {
                invalid(format!(
                    "`tabs.colors.{key}` must be {}.",
                    crate::look::names()
                ))
            })?
            .into();
    }
    Ok(colors)
}

/// Tab colors by attention state; a normal tab keeps the board's own style.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct TabColors {
    pub waiting: String,
    pub blocked: String,
}

impl Default for TabColors {
    fn default() -> Self {
        Self {
            waiting: "waiting".into(),
            blocked: "blocked".into(),
        }
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, PartialOrd, Ord)]
pub enum Pane {
    Rows,
    Notes,
    Detail,
    Replies,
}

impl Pane {
    pub(crate) fn parse(name: &str) -> Option<Self> {
        match name {
            "rows" => Some(Self::Rows),
            "notes" => Some(Self::Notes),
            "detail" => Some(Self::Detail),
            "replies" => Some(Self::Replies),
            _ => None,
        }
    }

    pub fn title(self) -> &'static str {
        match self {
            Self::Rows => "rows",
            Self::Notes => "notes",
            Self::Detail => "detail",
            Self::Replies => "replies",
        }
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum BoardMode {
    Split,
    Tabs,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Direction {
    LeftRight,
    TopBottom,
}

/// Width-based presentation defaults; toggles remain session-local.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct FoldBelow {
    pub width: u16,
    pub panes: std::collections::BTreeSet<Pane>,
}

/// `[squad.<name>.board]`: which panes the board shows and how they sit.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Board {
    /// The shared boxed member list; custom compositions retain their row grid.
    pub members: bool,
    pub mode: BoardMode,
    /// Every pane in focus order (split) or tab order (tabs).
    pub panes: Vec<Pane>,
    /// Split mode: how the panes sit, possibly nested.
    pub split: crate::split::Split,
    /// Initial presentation state; runtime toggles never write configuration.
    pub collapsed: std::collections::BTreeSet<Pane>,
    pub fold_below: Option<FoldBelow>,
}

impl Board {
    fn read_collapsed(&mut self, item: Option<&Item>, place: &str) -> Result<(), SquadError> {
        let Some(item) = item else { return Ok(()) };
        let place = format!("{place}.collapsed");
        if self.mode != BoardMode::Split {
            return Err(invalid(format!("`{place}` applies to split mode only.")));
        }
        self.collapsed = self.read_panes(Some(item), &place)?;
        Ok(())
    }

    fn read_panes(
        &self,
        item: Option<&Item>,
        place: &str,
    ) -> Result<std::collections::BTreeSet<Pane>, SquadError> {
        let names = item
            .and_then(Item::as_array)
            .ok_or_else(|| invalid(format!("`{place}` must list panes.")))?;
        let mut panes = std::collections::BTreeSet::new();
        for (index, name) in names.iter().enumerate() {
            let pane = name.as_str().and_then(Pane::parse).ok_or_else(|| {
                invalid(format!(
                    "`{place}[{index}]` must be rows, notes, detail or replies."
                ))
            })?;
            if !self.panes.contains(&pane) {
                return Err(invalid(format!(
                    "`{place}[{index}]` names {} which is not on this board.",
                    pane.title()
                )));
            }
            if !panes.insert(pane) {
                return Err(invalid(format!("`{place}` lists {} twice.", pane.title())));
            }
        }
        Ok(panes)
    }

    fn read_fold_below(&mut self, item: Option<&Item>, place: &str) -> Result<(), SquadError> {
        let Some(item) = item else { return Ok(()) };
        let place = format!("{place}.fold_below");
        if self.mode != BoardMode::Split {
            return Err(invalid(format!("`{place}` applies to split mode only.")));
        }
        let table = item
            .as_table_like()
            .ok_or_else(|| invalid(format!("`{place}` must be a table.")))?;
        for (key, _) in table.iter() {
            if !["width", "panes"].contains(&key) {
                return Err(invalid(format!("`{place}.{key}` is not a fold setting.")));
            }
        }
        let width = table
            .get("width")
            .and_then(Item::as_integer)
            .filter(|width| (1..=1000).contains(width))
            .ok_or_else(|| {
                invalid(format!(
                    "`{place}.width` must be an integer from 1 to 1000."
                ))
            })? as u16;
        let panes = self.read_panes(table.get("panes"), &format!("{place}.panes"))?;
        self.fold_below = Some(FoldBelow { width, panes });
        Ok(())
    }

    fn from_settings(table: &dyn TableLike, place: &str) -> Result<Self, SquadError> {
        let split = crate::split::read(
            table.get("layout").expect("preset layout"),
            &format!("{place}.layout"),
        )?;
        let mut board = Self {
            members: false,
            mode: BoardMode::Split,
            panes: split.panes(),
            split,
            collapsed: Default::default(),
            fold_below: None,
        };
        board.read_collapsed(table.get("collapsed"), place)?;
        board.read_fold_below(table.get("fold_below"), place)?;
        Ok(board)
    }

    fn factory(view: crate::view::ViewName) -> Self {
        let mut board =
            Self::from_settings(view.settings(), view.name()).expect("factory view is valid");
        board.members = view == crate::view::ViewName::Members;
        board
    }

    /// Crew keeps rows and the lead's notes side by side; pr-queue pairs rows
    /// with the selected row's detail; minimal shows rows only. Team nests all
    /// four panes, with full-width lead notes below the rows/detail/replies.
    fn preset(layout: Layout) -> Self {
        if layout == Layout::Team {
            return Self::factory(crate::view::ViewName::Team);
        }
        let (direction, panes, sizes) = match layout {
            Layout::Crew => (
                Direction::LeftRight,
                vec![Pane::Rows, Pane::Notes],
                vec![60, 40],
            ),
            Layout::PrQueue => (
                Direction::TopBottom,
                vec![Pane::Rows, Pane::Detail],
                vec![70, 30],
            ),
            Layout::Minimal => (Direction::LeftRight, vec![Pane::Rows], vec![100]),
            Layout::Team => unreachable!("team uses its nested split"),
        };
        Self::simple(BoardMode::Split, direction, panes, &sizes)
    }

    /// The one-level form: `panes` side by side or stacked at `sizes`.
    pub fn simple(mode: BoardMode, direction: Direction, panes: Vec<Pane>, sizes: &[u16]) -> Self {
        Self {
            members: false,
            mode,
            split: crate::split::Split::simple(direction, &panes, sizes),
            panes,
            collapsed: Default::default(),
            fold_below: None,
        }
    }
}

/// How the notes pane shows the lead's notebook.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum NotesRender {
    Markdown,
    Plain,
}

fn field_name(value: &str) -> bool {
    !value.is_empty()
        && value
            .bytes()
            .all(|b| b.is_ascii_lowercase() || b.is_ascii_digit() || b == b'_' || b == b'-')
}

/// A host token as Core publishes it: a driver name, `[a-z][a-z0-9-]{0,31}`.
fn valid_host(name: &str) -> bool {
    let bytes = name.as_bytes();
    (1..=32).contains(&bytes.len())
        && bytes[0].is_ascii_lowercase()
        && bytes[1..]
            .iter()
            .all(|b| b.is_ascii_lowercase() || b.is_ascii_digit() || *b == b'-')
}

fn bindings_table(item: &Item, place: &str) -> Result<Bindings, SquadError> {
    let table = item
        .as_table_like()
        .ok_or_else(|| invalid(format!("`{place}` must be a table of bindings.")))?;
    parse_bindings(
        table.iter().map(|(event, action)| (event, action.as_str())),
        place,
    )
    .map_err(invalid)
}

/// The editable question presented before asking the squad lead.
pub const DEFAULT_ASK_LEAD: &str = "List what waits on me: one line each with who, the decision, your suggestion and what happens if I wait.";

/// The board's reload interval when nothing sets one.
pub const DEFAULT_REFRESH: Duration = Duration::from_secs(5);
/// Lines a built-in terminal keeps for the reader to scroll back through (`[terminal] scrollback`).
pub const DEFAULT_TERMINAL_SCROLLBACK: usize = 10_000;
/// The most `[terminal] scrollback` may ask a terminal to keep.
pub const MAX_TERMINAL_SCROLLBACK: usize = 100_000;

/// Convert whole-unit durations; callers retain their units, ranges and errors.
pub(crate) fn duration(text: &str, units: &[char]) -> Option<Duration> {
    let (number, multiplier) = [('s', 1), ('m', 60), ('h', 3600)]
        .into_iter()
        .filter(|(unit, _)| units.contains(unit))
        .find_map(|(unit, multiplier)| {
            text.strip_suffix(unit).map(|number| (number, multiplier))
        })?;
    let seconds = number.parse::<u64>().ok()?.saturating_mul(multiplier);
    Some(Duration::from_secs(seconds))
}

/// `"off"`, or whole seconds or minutes such as `"2s"` or `"1m"`, from 1 s to
/// 1 h: often enough to be useful, never a busy loop.
fn refresh(item: &Item, place: &str) -> Result<Option<Duration>, SquadError> {
    let wrong = || {
        invalid(format!(
            "`{place}` must be \"off\" or 1s-60m, such as \"5s\" or \"1m\"."
        ))
    };
    let text = item.as_str().ok_or_else(wrong)?;
    if text == "off" {
        return Ok(None);
    }
    duration(text, &['s', 'm'])
        .filter(|duration| (1..=3600).contains(&duration.as_secs()))
        .map(Some)
        .ok_or_else(wrong)
}

fn program(item: &Item, place: &str) -> Result<Vec<String>, SquadError> {
    let malformed = || {
        invalid(format!(
            "`{place}` must be a program argv, for example [\"pbcopy\"]."
        ))
    };
    let argv: Vec<String> = item
        .as_array()
        .ok_or_else(malformed)?
        .iter()
        .map(|value| value.as_str().map(str::to_owned))
        .collect::<Option<_>>()
        .ok_or_else(malformed)?;
    let runnable = argv
        .first()
        .is_some_and(|name| !name.is_empty() && (name.starts_with('/') || !name.contains('/')));
    if !runnable || argv.iter().any(|arg| arg.chars().any(char::is_control)) {
        return Err(malformed());
    }
    Ok(argv)
}

/// The `back` key when `[tmux]` does not name one: free in tmux's default
/// prefix table and in common plugin sets, and next to the frame's `ctrl-g`.
pub const DEFAULT_BACK: &str = "G";

#[derive(Debug, Default, Clone, Copy, PartialEq, Eq)]
pub(crate) enum KeyDriver {
    Tmux,
    Herdr,
    #[default]
    Hosted,
}

impl KeyDriver {
    pub(crate) fn current() -> Self {
        if crate::effects::tmux_socket().is_some() {
            Self::Tmux
        } else if std::env::var_os("HERDR_PANE_ID").is_some()
            && std::env::var_os("HERDR_SOCKET_PATH").is_some()
        {
            Self::Herdr
        } else {
            Self::Hosted
        }
    }

    pub(crate) fn table(self) -> &'static str {
        match self {
            Self::Tmux => "tmux",
            Self::Herdr => "herdr",
            Self::Hosted => "hosted",
        }
    }
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) enum KeyAction {
    GoToBoard,
    Back,
    Popup,
    Split,
    Lead,
    Command(Vec<String>),
}

impl KeyAction {
    pub(crate) fn setting(&self) -> &'static str {
        match self {
            Self::GoToBoard => "go-to-board",
            Self::Back => "back",
            Self::Popup => "popup",
            Self::Split => "split",
            Self::Lead => "lead",
            Self::Command(_) => "command",
        }
    }
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct DriverKey {
    pub key: String,
    pub prefix: bool,
    pub action: KeyAction,
}

impl DriverKey {
    pub(crate) fn event_name(&self) -> String {
        if let Some(key) = self.key.strip_prefix("C-") {
            format!("ctrl-{}", key.to_ascii_lowercase())
        } else if let Some(key) = self.key.strip_prefix("M-") {
            format!("alt-{}", key.to_ascii_lowercase())
        } else if self.key.starts_with('F') && self.key.len() > 1 {
            self.key.to_ascii_lowercase()
        } else {
            self.key.clone()
        }
    }
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct DriverKeys {
    pub popup: Option<DriverKey>,
    pub pane: Option<DriverKey>,
    pub back: Option<DriverKey>,
    pub lead: Option<DriverKey>,
    /// The factory return chord gives way to other bindings.
    pub back_chosen: bool,
}

impl DriverKeys {
    pub(crate) fn entries(&self) -> impl Iterator<Item = (&'static str, &DriverKey)> {
        [
            ("popup", &self.popup),
            ("pane", &self.pane),
            ("back", &self.back),
            ("lead", &self.lead),
        ]
        .into_iter()
        .filter_map(|(name, key)| key.as_ref().map(|key| (name, key)))
    }
}

/// A tmux key that needs no quoting: one printable character other than
/// quotes, `;`, `#`, `$`, `\\`, `{`, `}` or `~`; `C-` or `M-` with a letter or
/// digit; or F1 through F12.
fn tmux_key(key: &str) -> bool {
    let plain = |c: char| c.is_ascii_graphic() && !"\"';#\\{}~$".contains(c);
    let mut chars = key.chars();
    match (chars.next(), chars.next()) {
        (Some(c), None) => plain(c),
        _ => {
            let modified = key
                .strip_prefix("C-")
                .or_else(|| key.strip_prefix("M-"))
                .is_some_and(|rest| rest.len() == 1 && rest.as_bytes()[0].is_ascii_alphanumeric());
            let function = key
                .strip_prefix('F')
                .and_then(|number| number.parse::<u8>().ok())
                .is_some_and(|number| (1..=12).contains(&number) && !key.starts_with("F0"));
            modified || function
        }
    }
}

fn theme_settings(item: Option<&Item>, place: &str) -> Result<Vec<(String, String)>, SquadError> {
    let Some(item) = item else {
        return Ok(Vec::new());
    };
    let table = item
        .as_table_like()
        .ok_or_else(|| invalid(format!("`{place}` must be a table.")))?;
    table
        .iter()
        .map(|(key, value)| {
            value
                .as_str()
                .map(|text| (key.to_owned(), text.to_owned()))
                .ok_or_else(|| invalid(format!("`{place}.{key}` must be a string.")))
        })
        .collect()
}

fn invalid(message: impl Into<String>) -> SquadError {
    SquadError::new("SQUAD_CONFIG_INVALID", message)
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum BudgetPeriod {
    Week,
    Month,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct AllowanceBudget {
    pub name: String,
    pub provider: String,
    pub limit_usd_micros: u64,
    pub period: BudgetPeriod,
}

#[derive(Clone)]
pub struct Config {
    path: PathBuf,
    original: Option<Vec<u8>>,
    document: DocumentMut,
    /// The global `theme` as `tmt config show` reports it, as written;
    /// empty when it names none, or for a file read on its own.
    global_theme: Vec<(String, String)>,
    /// Why the global theme is not used: `config show`'s `themeError`.
    theme_error: Option<String>,
}

impl Config {
    /// The file lives next to the global config that `tmt config show` reports,
    /// so TMT alone owns path discovery. A missing file is an empty document.
    pub fn load(core: &Core) -> Result<Self, SquadError> {
        let shown = core.config_show()?;
        let mut config = Self::read(crate::paths::config(core, Some(&shown))?)?;
        config.global_theme(&shown);
        Ok(config)
    }

    /// Takes the global theme, and why it is not used, from `config show`.
    fn global_theme(&mut self, shown: &serde_json::Value) {
        self.global_theme = shown["resolved"]["theme"]
            .as_object()
            .into_iter()
            .flatten()
            .filter_map(|(key, value)| Some((key.clone(), value.as_str()?.to_owned())))
            .collect();
        self.theme_error = shown["themeError"].as_object().map(|problem| {
            format!(
                "{} {}",
                problem
                    .get("key")
                    .and_then(serde_json::Value::as_str)
                    .unwrap_or("theme"),
                problem
                    .get("message")
                    .and_then(serde_json::Value::as_str)
                    .unwrap_or_default()
                    .trim_end_matches('.')
            )
        });
    }

    /// The invocation's config path.
    pub fn locate(core: &Core) -> Result<PathBuf, SquadError> {
        crate::paths::config(core, None)
    }

    pub fn read(path: PathBuf) -> Result<Self, SquadError> {
        let original = read_bounded(&path)
            .map_err(|error| invalid(format!("Could not read {}: {error}", path.display())))?;
        let text = std::str::from_utf8(original.as_deref().unwrap_or_default())
            .map_err(|_| invalid(format!("{} is not UTF-8.", path.display())))?;
        let document = text
            .parse::<DocumentMut>()
            .map_err(|error| invalid(format!("{}: {error}", path.display())))?;
        let config = Self {
            path,
            original,
            document,
            global_theme: Vec::new(),
            theme_error: None,
        };
        config.me()?;
        config.me_id()?;
        config.validate_views()?;
        config.tabs()?;
        config.links()?;
        config.allowance_budgets()?;
        Ok(config)
    }

    /// User-owned provider budgets. An absent setting adds no rows.
    pub(crate) fn allowance_budgets(&self) -> Result<Vec<AllowanceBudget>, SquadError> {
        const PLACE: &str = "board.allowance.budgets";
        let Some(allowance) = self
            .document
            .get("board")
            .and_then(Item::as_table_like)
            .and_then(|board| board.get("allowance"))
        else {
            return Ok(Vec::new());
        };
        let allowance = allowance
            .as_table_like()
            .ok_or_else(|| invalid("`board.allowance` must be a table."))?;
        let Some(budgets) = allowance.get("budgets") else {
            return Ok(Vec::new());
        };
        let tables = budgets
            .as_array_of_tables()
            .ok_or_else(|| invalid(format!("`{PLACE}` must be [[{PLACE}]] tables.")))?;
        tables
            .iter()
            .enumerate()
            .map(|(index, budget)| {
                let field = |key| budget.get(key).and_then(Item::as_str);
                let problem =
                    |key, message| invalid(format!("`{PLACE}[{index}].{key}` {message}."));
                if let Some((key, _)) = budget
                    .iter()
                    .find(|(key, _)| !matches!(*key, "name" | "provider" | "limit" | "period"))
                {
                    return Err(problem(key, "is not a budget setting"));
                }
                let name = field("name")
                    .map(str::trim)
                    .filter(|name| !name.is_empty() && !name.chars().any(char::is_control))
                    .ok_or_else(|| problem("name", "must be nonempty display text"))?;
                let provider = field("provider")
                    .filter(|id| matches!(*id, "anthropic" | "openai" | "google"))
                    .ok_or_else(|| problem("provider", "must be anthropic, openai or google"))?;
                let limit = budget
                    .get("limit")
                    .and_then(|item| {
                        item.as_float()
                            .or_else(|| item.as_integer().map(|n| n as f64))
                    })
                    .map(|dollars| (dollars * 1_000_000.0).round())
                    // Keep amounts in the interoperable integer range for a JSON quote.
                    .filter(|micros| (1.0..=9_007_199_254_740_991.0).contains(micros))
                    .ok_or_else(|| problem("limit", "must be a positive USD amount"))?;
                let period = match field("period") {
                    Some("week") => BudgetPeriod::Week,
                    Some("month") => BudgetPeriod::Month,
                    _ => return Err(problem("period", "must be week or month")),
                };
                Ok(AllowanceBudget {
                    name: name.into(),
                    provider: provider.into(),
                    limit_usd_micros: limit as u64,
                    period,
                })
            })
            .collect()
    }

    pub fn path(&self) -> &Path {
        &self.path
    }

    /// The host preset's bindings, overridden by top-level `[bind]`.
    pub fn bindings(&self, tmux: bool, panes: &[Pane]) -> Result<Bindings, SquadError> {
        let mut bindings = preset(tmux, panes);
        bindings.extend(self.configured_bindings()?);
        crate::action::drop_unbound(&mut bindings);
        Ok(bindings)
    }

    /// Shared tab-binding assembly, also used by the board's load path.
    pub fn bindings_for_tab(
        &self,
        key: &str,
        tmux: bool,
        panes: &[Pane],
    ) -> Result<Bindings, SquadError> {
        let settings = self.tabs()?;
        if key == crate::tabs::ALL {
            let mut bindings = crate::action::all_preset();
            bindings.extend(settings.all);
            crate::action::drop_unbound(&mut bindings);
            return Ok(bindings);
        }
        let mut bindings = self.bindings(tmux, panes)?;
        if key == crate::tabs::LEADS {
            bindings.extend(settings.leads);
        }
        if let Some(tab) = settings
            .user
            .iter()
            .find(|tab| Some(tab.name.as_str()) == crate::tabs::user_name(key))
        {
            bindings.extend(tab.selection.bind.clone());
        }
        crate::action::drop_unbound(&mut bindings);
        Ok(bindings)
    }

    /// The flat `[bind]` entries; `[bind.<host>]` tables are [`Self::host_bindings`].
    pub fn configured_bindings(&self) -> Result<Bindings, SquadError> {
        let Some(item) = self.document.get("bind") else {
            return Ok(Bindings::new());
        };
        let table = item
            .as_table_like()
            .ok_or_else(|| invalid("`bind` must be a table of bindings."))?;
        parse_bindings(
            table
                .iter()
                .filter(|(_, entry)| !entry.is_table_like())
                .map(|(event, action)| (event, action.as_str())),
            "bind",
        )
        .map_err(invalid)
    }

    /// `[bind.<host>]`: bindings for rows on one host, over `[bind]` and the
    /// preset. The host is the token Core publishes in a row's `location`.
    pub fn host_bindings(&self) -> Result<BTreeMap<String, Bindings>, SquadError> {
        let Some(table) = self.document.get("bind").and_then(Item::as_table_like) else {
            return Ok(BTreeMap::new());
        };
        table
            .iter()
            .filter(|(_, entry)| entry.is_table_like())
            .map(|(host, entry)| {
                if !valid_host(host) {
                    return Err(invalid(format!(
                        "`bind.{host}` is not a host name; a table in `bind` is named for a host such as `tmux`."
                    )));
                }
                bindings_table(entry, &format!("bind.{host}")).map(|bindings| (host.to_owned(), bindings))
            })
            .collect()
    }

    /// Top-level `opener` and `clipboard`: programs that replace the system
    /// opener and the built-in clipboard route.
    pub fn program(&self, key: &str) -> Result<Option<Vec<String>>, SquadError> {
        self.document
            .get(key)
            .map(|item| program(item, key))
            .transpose()
    }

    /// Programs authorized only by the user's `[links]` table.
    pub fn links(&self) -> Result<crate::links::Handlers, SquadError> {
        let mut handlers = crate::links::Handlers::new();
        if let Some(item) = self.document.get("links") {
            let table = item
                .as_table_like()
                .ok_or_else(|| invalid("`links` must be a table."))?;
            if table.len() > 32 {
                return Err(invalid("`links` allows at most 32 handlers."));
            }
            for (name, value) in table.iter() {
                if !crate::links::scheme(name) || ["http", "https", "file", "tmt"].contains(&name) {
                    return Err(invalid(format!("`links.{name}` is not a custom scheme.")));
                }
                let action = value
                    .as_str()
                    .ok_or_else(|| invalid(format!("`links.{name}` must be a run binding.")))?;
                let action = crate::action::Action::parse(action).map_err(invalid)?;
                if action.verb != crate::action::Verb::Run {
                    return Err(invalid(format!("`links.{name}` must use run.")));
                }
                // Only {path} is available; reject misspelled/row placeholders at load.
                action
                    .argv(&serde_json::json!({"fields":{"path":"example"}}))
                    .map_err(invalid)?;
                handlers.insert(name.to_owned(), action);
            }
        }
        Ok(handlers)
    }

    /// Driver keys extend the named slots in the driver's own table.
    pub(crate) fn driver_keys(&self, driver: KeyDriver) -> Result<DriverKeys, SquadError> {
        const SLOTS: [&str; 4] = ["popup", "pane", "back", "lead"];
        let section = driver.table();
        let table = self
            .document
            .get(section)
            .map(|item| {
                item.as_table_like()
                    .ok_or_else(|| invalid(format!("`{section}` must be a table.")))
            })
            .transpose()?;
        let item = |name: &str| table.and_then(|table| table.get(name));
        if let Some(unknown) = table
            .into_iter()
            .flat_map(|table| table.iter().map(|(key, _)| key))
            .find(|field| {
                !SLOTS.iter().any(|name| {
                    *field == *name
                        || field.strip_prefix(*name).is_some_and(|suffix| {
                            ["_prefix", "_action", "_command"].contains(&suffix)
                        })
                })
            })
        {
            return Err(invalid(format!(
                "`{section}.{unknown}` is not a key setting."
            )));
        }
        let binding = |name: &str, default: Option<&str>, action: KeyAction| {
            let place = format!("{section}.{name}");
            let flag = format!("{name}_prefix");
            let operation = format!("{name}_action");
            let command = format!("{name}_command");
            let key = item(name).map_or(Ok(default), |value| {
                value
                    .as_str()
                    .map(Some)
                    .ok_or_else(|| invalid(format!("`{place}` must be a key string.")))
            })?;
            let prefix = item(&flag).map_or(Ok(driver != KeyDriver::Hosted), |value| {
                value
                    .as_bool()
                    .ok_or_else(|| invalid(format!("`{section}.{flag}` must be a boolean.")))
            })?;
            if prefix && driver == KeyDriver::Hosted {
                return Err(invalid(format!(
                    "`{section}.{flag}` must be false for hosted keys."
                )));
            }
            let action = match item(&operation) {
                None => action,
                Some(value) => match value.as_str() {
                    Some("go-to-board") => KeyAction::GoToBoard,
                    Some("back") => KeyAction::Back,
                    Some("popup") => KeyAction::Popup,
                    Some("split") => KeyAction::Split,
                    Some("lead") => KeyAction::Lead,
                    Some("command") => KeyAction::Command(program(
                        item(&command).ok_or_else(|| {
                            invalid(format!(
                                "`{section}.{command}` is required for the command action."
                            ))
                        })?,
                        &format!("{section}.{command}"),
                    )?),
                    _ => {
                        return Err(invalid(format!(
                            "`{section}.{operation}` must be go-to-board, back, popup, split, lead or command."
                        )));
                    }
                },
            };
            if item(&command).is_some() && !matches!(action, KeyAction::Command(_)) {
                return Err(invalid(format!(
                    "`{section}.{command}` requires the command action."
                )));
            }
            let Some(key) = key.filter(|key| {
                !key.is_empty() || (driver == KeyDriver::Tmux && ["popup", "pane"].contains(&name))
            }) else {
                return Ok(None);
            };
            if !tmux_key(key) {
                return Err(invalid(format!(
                    "`{place}` must be a key such as \"G\", \"C-g\", \"M-g\" or \"F5\"."
                )));
            }
            Ok(Some(DriverKey {
                key: key.to_owned(),
                prefix,
                action,
            }))
        };
        let is_tmux = driver == KeyDriver::Tmux;
        let back_default = if driver == KeyDriver::Hosted {
            "C-g"
        } else {
            DEFAULT_BACK
        };
        let back_chosen = ["back", "back_prefix", "back_action", "back_command"]
            .into_iter()
            .any(|name| item(name).is_some());
        let mut keys = DriverKeys {
            popup: binding("popup", is_tmux.then_some("S"), KeyAction::Popup)?,
            pane: binding("pane", is_tmux.then_some("B"), KeyAction::Split)?,
            back: binding("back", Some(back_default), KeyAction::GoToBoard)?,
            lead: binding("lead", None, KeyAction::Lead)?,
            back_chosen,
        };
        let same_chord = |left: &DriverKey, right: &DriverKey| {
            left.prefix == right.prefix && left.key == right.key
        };
        if !back_chosen
            && keys.back.as_ref().is_some_and(|back| {
                keys.entries()
                    .any(|(name, other)| name != "back" && same_chord(back, other))
            })
        {
            keys.back = None;
        }
        let chosen: Vec<_> = keys.entries().map(|(_, key)| key).collect();
        if driver == KeyDriver::Hosted {
            if chosen
                .iter()
                .any(|key| matches!(key.action, KeyAction::Split | KeyAction::Lead))
            {
                return Err(invalid(
                    "Hosted terminal keys cannot open a split or jump to the squad lead.",
                ));
            }
            if !chosen.iter().any(|key| {
                matches!(
                    key.action,
                    KeyAction::GoToBoard | KeyAction::Back | KeyAction::Popup
                )
            }) {
                return Err(invalid("Choose a return key for the hosted terminal."));
            }
        }
        if (1..chosen.len()).any(|index| {
            chosen[..index]
                .iter()
                .any(|key| same_chord(key, chosen[index]))
        }) {
            return Err(invalid(format!(
                "`{section}` key chords must differ from each other."
            )));
        }
        Ok(keys)
    }

    pub(crate) fn has_driver_key_settings(&self, driver: KeyDriver) -> bool {
        self.document.get(driver.table()).is_some()
    }

    pub(crate) fn set_driver_key(
        &mut self,
        driver: KeyDriver,
        slot: &str,
        key: Option<&DriverKey>,
        jump: Option<&str>,
    ) -> Result<(), SquadError> {
        if !["popup", "pane", "back", "lead"].contains(&slot) {
            return Err(invalid("Unknown Ops key."));
        }
        if driver == KeyDriver::Hosted && slot == "back" && key.is_none() {
            return Err(invalid("Choose a return key for the hosted terminal."));
        }
        let prefix = format!("{slot}_prefix");
        let action = format!("{slot}_action");
        let command = format!("{slot}_command");
        let edit = |document: &mut DocumentMut| {
            let root = document
                .entry(driver.table())
                .or_insert_with(|| Item::Table(Table::new()));
            let table = root
                .as_table_like_mut()
                .expect("driver key settings validated");
            table.insert(
                slot,
                toml_edit::value(key.map_or("", |key| key.key.as_str())),
            );
            if let Some(key) = key {
                table.insert(&prefix, toml_edit::value(key.prefix));
                table.insert(&action, toml_edit::value(key.action.setting()));
            } else {
                table.remove(&prefix);
                table.remove(&action);
            }
            if let Some(DriverKey {
                action: KeyAction::Command(argv),
                ..
            }) = key
            {
                table.insert(
                    &command,
                    toml_edit::value(argv.iter().collect::<toml_edit::Array>()),
                );
            } else {
                table.remove(&command);
            }
        };
        self.driver_keys(driver)?;
        let mut proposed = self.clone();
        edit(&mut proposed.document);
        proposed.driver_keys(driver)?;
        if let Some(jump) = jump {
            let host = if driver == KeyDriver::Hosted {
                "pty"
            } else {
                driver.table()
            };
            proposed =
                proposed.preview_binding(&BindingLocation::Host(host.into()), "z", Some(jump))?;
        }
        self.write(|document| *document = proposed.document)
    }

    /// `[labels] sources`: the tmt extensions asked for member-row labels, in
    /// order. Each answers `tmt <name> status --json`; the default is one source
    /// and an empty array turns the labels off.
    pub fn label_sources(&self) -> Result<Vec<String>, SquadError> {
        const MAX_SOURCES: usize = 8;
        let invalid_sources = || {
            invalid(format!(
                "`labels.sources` must list up to {MAX_SOURCES} distinct extension names such as \"digest\"."
            ))
        };
        let Some(item) = self.document.get("labels") else {
            return Ok(vec!["digest".into()]);
        };
        let table = item
            .as_table_like()
            .ok_or_else(|| invalid("`labels` must be a table."))?;
        if let Some(unknown) = table
            .iter()
            .map(|(key, _)| key)
            .find(|key| *key != "sources")
        {
            return Err(invalid(format!(
                "`labels.{unknown}` is not a setting; use sources."
            )));
        }
        let Some(sources) = table.get("sources") else {
            return Ok(vec!["digest".into()]);
        };
        let names = sources
            .as_array()
            .ok_or_else(invalid_sources)?
            .iter()
            .map(|name| name.as_str().map(str::to_owned))
            .collect::<Option<Vec<_>>>()
            .ok_or_else(invalid_sources)?;
        let plain = |name: &str| {
            name.starts_with(|c: char| c.is_ascii_lowercase())
                && name
                    .chars()
                    .all(|c| c.is_ascii_lowercase() || c.is_ascii_digit() || c == '-')
        };
        // `ops` is this extension; asking it for labels would only ask itself.
        if names.len() > MAX_SOURCES
            || names.iter().any(|name| !plain(name) || name == "ops")
            || (1..names.len()).any(|index| names[..index].contains(&names[index]))
        {
            return Err(invalid_sources());
        }
        Ok(names)
    }

    /// Top-level `me`: the user an earlier squad recorded. Core's `user.name`
    /// owns the user now; `me::migrate` carries this record there once.
    pub fn me(&self) -> Result<Option<&str>, SquadError> {
        match self.document.get("me") {
            None => Ok(None),
            Some(item) => item
                .as_str()
                .filter(|name| !name.trim().is_empty())
                .map(Some)
                .ok_or_else(|| invalid("`me` must be a non-empty identity name.")),
        }
    }

    /// Top-level `me_id`: the UUID `me` named when it was recorded (read only
    /// by `me::migrate`, like `me`).
    pub fn me_id(&self) -> Result<Option<&str>, SquadError> {
        match self.document.get("me_id") {
            None => Ok(None),
            Some(item) => item
                .as_str()
                .filter(|id| uuid_like(id))
                .map(Some)
                .ok_or_else(|| invalid("`me_id` must be the UUID of a saved identity.")),
        }
    }

    /// The `[squad.<name>]` table, when the user configured one.
    fn squad_table(&self, squad: &str) -> Result<Option<&dyn TableLike>, SquadError> {
        let Some(section) = self.document.get("squad") else {
            return Ok(None);
        };
        let table = section
            .as_table_like()
            .ok_or_else(|| invalid("`squad` must be a table of squads."))?;
        table
            .get(squad)
            .map(|entry| {
                entry
                    .as_table_like()
                    .ok_or_else(|| invalid(format!("`squad.{squad}` must be a table.")))
            })
            .transpose()
    }

    /// Team and crew defaults enter the ordinary row/provider/reminder readers.
    /// Whole row grids are replaced; provider fields and reminder keys override
    /// their matching defaults. No other layout's settings are changed.
    fn preset_settings(&self, squad: &str) -> Result<Option<Table>, SquadError> {
        let own = self.squad_table(squad)?;
        let preset = match self.layout(squad)? {
            Layout::Team => team()["team"].as_table(),
            Layout::Crew => crew()["crew"].as_table(),
            _ => None,
        };
        let Some(preset) = preset else {
            return Ok(own.map(|table| {
                table
                    .iter()
                    .map(|(key, value)| (key, value.clone()))
                    .collect()
            }));
        };
        let mut settings = preset.clone();
        // Board::preset owns the pane layout, not this settings projection.
        settings.remove("board");
        if let Some(own) = own {
            if own.get("rows").is_some() || own.get("columns").is_some() {
                settings.remove("rows");
            }
            for (key, item) in own.iter() {
                if matches!(key, "fields" | "reminders")
                    && let Some(overrides) = item.as_table_like()
                {
                    let Some(defaults) = settings.get_mut(key).and_then(Item::as_table_mut) else {
                        settings.insert(key, item.clone());
                        continue;
                    };
                    for (name, value) in overrides.iter() {
                        defaults.insert(name, value.clone());
                    }
                    continue;
                }
                settings.insert(key, item.clone());
            }
        }
        Ok(Some(settings))
    }

    /// `[squad.<name>.reminders]`, off except team. No global enable switch.
    pub fn reminders(&self, squad: &str) -> Result<Reminders, SquadError> {
        let place = format!("squad.{squad}.reminders");
        let settings = self.preset_settings(squad)?;
        let Some(item) = settings.as_ref().and_then(|table| table.get("reminders")) else {
            return Ok(Reminders::default());
        };
        let table = item
            .as_table_like()
            .ok_or_else(|| invalid(format!("`{place}` must be a table.")))?;
        let mut reminders = Reminders::default();
        for (key, item) in table.iter() {
            match key {
                "enabled" => {
                    reminders.enabled = item.as_bool().ok_or_else(|| {
                        invalid(format!("`{place}.enabled` must be true or false."))
                    })?
                }
                "stale_after" => {
                    let wrong = || {
                        invalid(format!(
                            "`{place}.stale_after` must be 1m-24h in whole s/m/h units, such as \"30m\"."
                        ))
                    };
                    let text = item.as_str().ok_or_else(wrong)?;
                    reminders.stale_after = duration(text, &['s', 'm', 'h'])
                        // Reminders historically require digits, unlike the older timings.
                        .filter(|_| text.as_bytes().first().is_some_and(u8::is_ascii_digit))
                        .filter(|duration| (60..=86400).contains(&duration.as_secs()))
                        .ok_or_else(wrong)?;
                }
                _ => {
                    return Err(invalid(format!(
                        "`{place}.{key}` is not a reminder setting; use enabled and stale_after."
                    )));
                }
            }
        }
        Ok(reminders)
    }

    /// Resolve the explicit preset or the compatible default in one place.
    fn resolve_layout(&self, squad: &str) -> Result<Layout, SquadError> {
        self.layout_setting(squad).map(|resolved| resolved.0)
    }

    /// Squads without a layout key use team unless the simple board form keeps crew.
    pub fn layout(&self, squad: &str) -> Result<Layout, SquadError> {
        self.resolve_layout(squad)
    }

    /// User-defined `[[squad.<name>.section]]` entries, in order. None means
    /// the single default list. `bind` is shape-checked here and used by the
    /// board's actions; it never comes from row data.
    pub fn sections(&self, squad: &str) -> Result<Vec<Section>, SquadError> {
        read_sections(
            self.squad_table(squad)?
                .and_then(|table| table.get("section")),
            &format!("squad.{squad}.section"),
        )
    }

    /// How rows are laid out: `[squad.<name>.rows]`, the older `columns`
    /// table, or the preset.
    /// The board's theme: core, then `[board.theme]`, then the squad's
    /// `[squad.<name>.theme]`. Invalid core appearance falls back to the
    /// built-in base before Squad overrides, with a notice. Invalid Squad
    /// layers remain configuration errors.
    pub fn theme(&self, squad: &str) -> Result<(tmt_cli_style::Theme, Option<String>), SquadError> {
        let place = format!("squad.{squad}.theme");
        let own = theme_settings(
            self.squad_table(squad)?
                .and_then(|table| table.get("theme")),
            &place,
        )?;
        let board = self.board_theme()?;
        use crate::look::Problem;
        // A broken global theme is TMT's config, not this file's: the board
        // keeps the squad's own theme over the default and says why.
        let (global, notice) = match &self.theme_error {
            Some(problem) => (&[][..], Some(problem.clone())),
            None => (&self.global_theme[..], None),
        };
        let (theme, notice) = match crate::look::board_theme(global, &board, &own, &place) {
            Ok(theme) => (theme, notice),
            Err(Problem::Global(problem)) => (
                crate::look::board_theme(&[], &board, &own, &place).map_err(
                    |problem| match problem {
                        Problem::Global(message)
                        | Problem::Board(message)
                        | Problem::Squad(message) => invalid(message),
                    },
                )?,
                Some(problem),
            ),
            Err(Problem::Board(message) | Problem::Squad(message)) => return Err(invalid(message)),
        };
        Ok((
            theme,
            notice.map(|notice| format!("{notice}; the board ignores the invalid CLI theme")),
        ))
    }

    fn board_theme(&self) -> Result<Vec<(String, String)>, SquadError> {
        let board = self
            .document
            .get("board")
            .map(|item| {
                item.as_table_like()
                    .ok_or_else(|| invalid("`board` must be a table."))
            })
            .transpose()?;
        theme_settings(board.and_then(|table| table.get("theme")), "board.theme")
    }

    /// The layer supplying the effective base, separately from token overrides.
    pub fn theme_source(&self, squad: &str) -> Result<&'static str, SquadError> {
        Ok(self.theme_setting(squad, "base")?.1)
    }

    /// Authored token and provenance through the same validated theme layers.
    fn theme_setting(
        &self,
        squad: &str,
        name: &str,
    ) -> Result<(Option<String>, &'static str), SquadError> {
        let (_, notice) = self.theme(squad)?;
        let own = theme_settings(
            self.squad_table(squad)?
                .and_then(|table| table.get("theme")),
            &format!("squad.{squad}.theme"),
        )?;
        let board = self.board_theme()?;
        for (source, settings) in [
            ("squad", &own[..]),
            ("board", &board[..]),
            ("cli", &self.global_theme[..]),
        ] {
            if source == "cli" && notice.is_some() {
                continue;
            }
            if let Some((_, value)) = settings.iter().find(|(key, _)| key == name) {
                return Ok((Some(value.clone()), source));
            }
        }
        Ok((None, "default"))
    }

    /// Edit only a base; all token overrides and unrelated TOML stay intact.
    pub fn set_theme_base(
        &mut self,
        scope: &crate::theme::ThemeScope,
        base: tmt_cli_style::Base,
    ) -> Result<bool, SquadError> {
        self.edit_theme_base(scope, Some(base))
    }

    /// Remove only the selected layer's base, retaining token overrides.
    pub fn remove_theme_base(
        &mut self,
        scope: &crate::theme::ThemeScope,
    ) -> Result<bool, SquadError> {
        self.edit_theme_base(scope, None)
    }

    fn edit_theme_base(
        &mut self,
        scope: &crate::theme::ThemeScope,
        base: Option<tmt_cli_style::Base>,
    ) -> Result<bool, SquadError> {
        let draft = self.theme_draft(scope, base)?;
        draft.theme(scope.squad().unwrap_or(""))?;
        draft.refresh(scope.squad().unwrap_or(""))?;
        let changed = draft.document.to_string() != self.document.to_string();
        self.write(|document| *document = draft.document)?;
        Ok(changed)
    }

    /// Preview a base through exactly the same layer edits without writing.
    pub fn preview_theme_base(
        &self,
        scope: &crate::theme::ThemeScope,
        base: tmt_cli_style::Base,
        squad: &str,
    ) -> Result<tmt_cli_style::Theme, SquadError> {
        self.theme_draft(scope, Some(base))?
            .theme(squad)
            .map(|(theme, _)| theme)
    }

    fn theme_draft(
        &self,
        scope: &crate::theme::ThemeScope,
        base: Option<tmt_cli_style::Base>,
    ) -> Result<Self, SquadError> {
        let mut draft = self.clone();
        let path: Vec<&str> = match scope {
            crate::theme::ThemeScope::Board => vec!["board", "theme"],
            crate::theme::ThemeScope::Squad(name) => vec!["squad", name, "theme"],
        };
        let mut table: &mut dyn toml_edit::TableLike = draft.document.as_table_mut();
        for (index, key) in path.iter().enumerate() {
            if !table.contains_key(key) {
                if base.is_none() {
                    return Ok(draft);
                }
                let mut child = Table::new();
                child.set_implicit(index + 1 < path.len());
                table.insert(key, Item::Table(child));
            }
            table = table
                .get_mut(key)
                .and_then(Item::as_table_like_mut)
                .ok_or_else(|| {
                    invalid(format!(
                        "`{}` must be a table to edit its base.",
                        path[..=index].join(".")
                    ))
                })?;
        }
        match base {
            Some(base) => {
                if table.get("base").and_then(Item::as_str) == Some(base.name()) {
                    return Ok(draft);
                }
                // Retain an existing base's decoration as well as token overrides.
                let decor = table
                    .get("base")
                    .and_then(Item::as_value)
                    .map(|value| value.decor().clone());
                let mut item = value(base.name());
                if let (Some(decor), Some(value)) = (decor, item.as_value_mut()) {
                    *value.decor_mut() = decor;
                }
                table.insert("base", item);
            }
            None => {
                table.remove("base");
            }
        }
        Ok(draft)
    }

    /// `[squad.<name>.fields]`: the squad's field providers.
    pub fn providers(&self, squad: &str) -> Result<Vec<crate::provider::Provider>, SquadError> {
        crate::provider::read(
            self.preset_settings(squad)?
                .as_ref()
                .map(|table| table as &dyn TableLike),
            squad,
            crate::rows::field_name,
            |field| crate::rows::OWN_FIELDS.contains(&field),
        )
    }

    pub fn rows(&self, squad: &str) -> Result<crate::rows::Rows, SquadError> {
        self.rows_setting(squad).map(|resolved| resolved.0)
    }
    fn read_rows(&self, squad: &str) -> Result<crate::rows::Rows, SquadError> {
        let rate = self.token_rate(squad)?;
        let mut rows = crate::rows::read_with_windows(
            self.preset_settings(squad)?
                .as_ref()
                .map(|table| table as &dyn TableLike),
            squad,
            rate.windows,
        )?;
        if rate.enabled {
            rows.select_window(
                rate.windows
                    .iter()
                    .position(|window| *window == rate.window)
                    .unwrap_or(0),
            );
        } else {
            for column in &rows.columns {
                if column
                    .from
                    .as_ref()
                    .and_then(crate::source::ColumnSource::window)
                    .is_some()
                    && !rows.hidden_columns.contains(&column.field)
                {
                    rows.hidden_columns.push(column.field.clone());
                }
            }
        }
        Ok(rows)
    }

    fn view_setting(
        &self,
        squad: Option<&str>,
    ) -> Result<Option<crate::view::ViewName>, SquadError> {
        let (item, place) = match squad {
            Some(name) => (
                self.squad_table(name)?.and_then(|table| table.get("board")),
                format!("squad.{name}.board"),
            ),
            None => (self.document.get("board"), "board".into()),
        };
        let Some(item) = item else { return Ok(None) };
        let table = item
            .as_table_like()
            .ok_or_else(|| invalid(format!("`{place}` must be a table.")))?;
        table
            .get("view")
            .map(|item| {
                item.as_str()
                    .and_then(crate::view::ViewName::parse)
                    .ok_or_else(|| {
                        invalid(format!(
                            "`{place}.view` must be members, team, focus, notes, detail or wide."
                        ))
                    })
            })
            .transpose()
    }

    fn validate_views(&self) -> Result<(), SquadError> {
        self.view_setting(None)?;
        if let Some(table) = self.document.get("squad").and_then(Item::as_table_like) {
            for (name, _) in table.iter() {
                self.view_setting(Some(name))?;
            }
        }
        Ok(())
    }

    pub fn custom_board(&self, squad: &str) -> Result<bool, SquadError> {
        Ok(self
            .squad_table(squad)?
            .and_then(|table| table.get("board"))
            .and_then(Item::as_table_like)
            .is_some_and(|table| table.get("layout").is_some() || table.get("panes").is_some()))
    }

    /// Arrangement precedence stays separate from the workflow layout decision.
    pub fn view_source(
        &self,
        squad: &str,
    ) -> Result<(Option<crate::view::ViewName>, &'static str), SquadError> {
        let global = self.view_setting(None)?;
        let own = self.view_setting(Some(squad))?;
        Ok(if self.custom_board(squad)? {
            (None, "custom")
        } else if let Some(view) = own {
            (Some(view), "squad")
        } else if let Some(view) = global {
            (Some(view), "board")
        } else if self.resolve_layout(squad)? != Layout::Team
            && self
                .squad_table(squad)?
                .and_then(|s| s.get("board"))
                .is_some_and(|board| {
                    ["direction", "sizes"]
                        .iter()
                        .any(|key| board.get(key).is_some())
                })
        {
            (None, "layout")
        } else {
            (Some(crate::view::ViewName::Members), "default")
        })
    }

    pub fn set_view(
        &mut self,
        scope: &crate::view::ViewScope,
        view: crate::view::ViewName,
    ) -> Result<bool, SquadError> {
        if let Some(name) = scope.squad() {
            self.refuse_custom_view(name)?;
        }
        self.edit_view(scope, Some(view))
    }

    fn refuse_custom_view(&self, squad: &str) -> Result<(), SquadError> {
        if self.custom_board(squad)? {
            return Err(SquadError::hinted(
                "SQUAD_VIEW_CUSTOM",
                &format!("squad {squad} has a hand-written board layout"),
                "; ",
                &format!(
                    "remove squad.{squad}.board.layout or panes from ops.toml manually before saving a view"
                ),
            ));
        }
        Ok(())
    }

    pub fn remove_view(&mut self, scope: &crate::view::ViewScope) -> Result<bool, SquadError> {
        self.edit_view(scope, None)
    }

    fn edit_view(
        &mut self,
        scope: &crate::view::ViewScope,
        view: Option<crate::view::ViewName>,
    ) -> Result<bool, SquadError> {
        let draft = self.view_draft(scope, view)?;
        draft.board(scope.squad().unwrap_or(""))?;
        draft.refresh(scope.squad().unwrap_or(""))?;
        if scope.squad().is_none()
            && let Some(squads) = draft.document.get("squad").and_then(Item::as_table_like)
        {
            for (name, _) in squads.iter() {
                draft.board(name)?;
            }
        }
        let changed = draft.document.to_string() != self.document.to_string();
        self.write(|document| *document = draft.document)?;
        Ok(changed)
    }

    fn view_draft(
        &self,
        scope: &crate::view::ViewScope,
        view: Option<crate::view::ViewName>,
    ) -> Result<Self, SquadError> {
        let mut draft = self.clone();
        let path = match scope {
            crate::view::ViewScope::Board => vec!["board"],
            crate::view::ViewScope::Squad(name) => vec!["squad", name, "board"],
        };
        let mut table: &mut dyn TableLike = draft.document.as_table_mut();
        for (index, key) in path.iter().enumerate() {
            if !table.contains_key(key) {
                if view.is_none() {
                    return Ok(draft);
                }
                let mut child = Table::new();
                child.set_implicit(index + 1 < path.len());
                table.insert(key, Item::Table(child));
            }
            table = table
                .get_mut(key)
                .and_then(Item::as_table_like_mut)
                .ok_or_else(|| {
                    invalid(format!(
                        "`{}` must be a table to edit its view.",
                        path[..=index].join(".")
                    ))
                })?;
        }
        let had_view = table.contains_key("view");
        match view {
            Some(view) if table.get("view").and_then(Item::as_str) != Some(view.name()) => {
                let decor = table
                    .get("view")
                    .and_then(Item::as_value)
                    .map(|value| value.decor().clone());
                let mut item = value(view.name());
                if let (Some(decor), Some(value)) = (decor, item.as_value_mut()) {
                    *value.decor_mut() = decor;
                }
                table.insert("view", item);
            }
            None => {
                table.remove("view");
            }
            _ => {}
        }
        if view.is_none() && had_view && table.is_empty() {
            let mut parent: &mut dyn TableLike = draft.document.as_table_mut();
            for key in &path[..path.len() - 1] {
                parent = parent
                    .get_mut(key)
                    .and_then(Item::as_table_like_mut)
                    .expect("validated view parent");
            }
            let key = path.last().unwrap();
            if parent.get(key).is_some_and(empty_table_without_comments) {
                parent.remove(key);
            }
        }
        Ok(draft)
    }

    /// Custom preview suppresses arrangement keys only on a disposable copy.
    /// Save still checks the untouched opening configuration and refuses custom.
    pub fn preview_view(
        &self,
        scope: &crate::view::ViewScope,
        view: Option<crate::view::ViewName>,
        squad: &str,
    ) -> Result<Self, SquadError> {
        let mut draft = self.view_draft(scope, view)?;
        if view.is_some() && self.custom_board(squad)? {
            let table = draft.document["squad"][squad]["board"]
                .as_table_like_mut()
                .expect("custom board table");
            for key in [
                "layout",
                "panes",
                "direction",
                "sizes",
                "mode",
                "collapsed",
                "fold_below",
            ] {
                table.remove(key);
            }
        }
        Ok(draft)
    }

    /// A bad authored startup preference never prevents the board opening.
    pub fn startup_tab(&self) -> (StartupTab, Option<String>) {
        let Some(item) = self
            .document
            .get("board")
            .and_then(|board| board.get("startup_tab"))
        else {
            return (StartupTab::Last, None);
        };
        if item.as_str() == Some("work") {
            return (StartupTab::Agents, None);
        }
        match item.as_str().and_then(StartupTab::parse) {
            Some(tab) => (tab, None),
            None => (
                StartupTab::Last,
                Some("Ignored board.startup_tab: use last, agents or activity (overview opens agents).".into()),
            ),
        }
    }

    /// Retained Work settings are inert and stay in the user's document.
    pub fn obsolete_work_notice(&self) -> Option<&'static str> {
        (self.source_item(&["board", "work"]).is_some() || self.source_item(&["work"]).is_some())
            .then_some("Work tab settings are ignored.")
    }

    /// Recognize obsolete board settings without interpreting or rewriting them.
    pub fn obsolete_board_notice(&self) -> Option<&'static str> {
        let replies = self.source_item(&["board", "home_replies"]).is_some();
        let checklist = self.source_item(&["board", "checklist_enter"]).is_some();
        match (replies, checklist) {
            (true, true) => Some(
                "board.home_replies and board.checklist_enter are deprecated and ignored; e expands row details and Enter opens links.",
            ),
            (true, false) => {
                Some("board.home_replies is deprecated and ignored; e expands row details.")
            }
            (false, true) => {
                Some("board.checklist_enter is deprecated and ignored; Enter opens links.")
            }
            (false, false) => None,
        }
    }

    /// Validate both layers even when the squad masks the global question.
    pub fn ask_lead(&self, squad: &str) -> Result<String, SquadError> {
        let mut question = DEFAULT_ASK_LEAD.to_owned();
        for path in [
            vec!["board", "ask_lead"],
            vec!["squad", squad, "board", "ask_lead"],
        ] {
            if let Some(item) = self.source_item(&path) {
                let text = item.as_str().filter(|text| !text.trim().is_empty() && text.chars().count() <= 4000 && !text.chars().any(char::is_control))
                    .ok_or_else(|| invalid(format!("`{}` must be a nonempty single-line question of at most 4000 characters.", path.join("."))))?;
                question = text.to_owned();
            }
        }
        Ok(question)
    }

    /// `[squad.<name>.board]` over the layout's preset. Validated before the
    /// terminal changes mode, so a mistake never leaves a half-drawn screen.
    pub fn board(&self, squad: &str) -> Result<Board, SquadError> {
        self.board_setting(squad).map(|resolved| resolved.0)
    }
    fn read_board(&self, squad: &str) -> Result<Board, SquadError> {
        let layout = self.resolve_layout(squad)?;
        let (view, _) = self.view_source(squad)?;
        let preset = view.map_or_else(|| Board::preset(layout), Board::factory);
        let place = format!("squad.{squad}.board");
        let Some(item) = self
            .squad_table(squad)?
            .and_then(|table| table.get("board"))
        else {
            return Ok(preset);
        };
        let table = item
            .as_table_like()
            .ok_or_else(|| invalid(format!("`{place}` must be a table.")))?;
        let text = |key: &str| table.get(key).map(|value| value.as_str());
        for (key, _) in table.iter() {
            if ![
                "mode",
                "direction",
                "panes",
                "sizes",
                "layout",
                "refresh",
                "collapsed",
                "fold_below",
                "token_rate",
                "tok",
                "view",
                "hidden_columns",
                "ask_lead",
            ]
            .contains(&key)
            {
                return Err(invalid(format!("`{place}.{key}` is not a board setting.")));
            }
        }
        let mode = match text("mode") {
            None => preset.mode,
            Some(Some("split")) => BoardMode::Split,
            Some(Some("tabs")) => BoardMode::Tabs,
            Some(_) => return Err(invalid(format!("`{place}.mode` must be split or tabs."))),
        };
        // The full form: a nested split. The one-level keys are its simple
        // form, so the two are never mixed.
        if let Some(layout) = table.get("layout") {
            if let Some(key) = ["direction", "panes", "sizes"]
                .into_iter()
                .find(|key| table.get(key).is_some())
            {
                return Err(invalid(format!(
                    "`{place}` sets both `layout` and `{key}`; keep `layout`."
                )));
            }
            if mode == BoardMode::Tabs {
                return Err(invalid(format!(
                    "`{place}.layout` applies to split mode only."
                )));
            }
            let split = crate::split::read(layout, &format!("{place}.layout"))?;
            let mut board = Board {
                members: false,
                mode,
                panes: split.panes(),
                split,
                collapsed: Default::default(),
                fold_below: None,
            };
            board.read_collapsed(table.get("collapsed"), &place)?;
            board.read_fold_below(table.get("fold_below"), &place)?;
            return Ok(board);
        }
        if (layout == Layout::Team || view.is_some()) && table.get("panes").is_none() {
            if let Some(key) = ["direction", "sizes"]
                .into_iter()
                .find(|key| table.get(key).is_some())
            {
                return Err(invalid(format!(
                    "`{place}.{key}` cannot partially override the resolved arrangement; set `{place}.layout` or `{place}.panes`."
                )));
            }
            let mut board = Board { mode, ..preset };
            if mode == BoardMode::Tabs {
                board.fold_below = None;
                board.collapsed.clear();
            }
            board.read_collapsed(table.get("collapsed"), &place)?;
            board.read_fold_below(table.get("fold_below"), &place)?;
            return Ok(board);
        }
        let (mut direction, mut panes, mut sizes) = match &preset.split {
            crate::split::Split::Group {
                direction,
                children,
            } => (
                *direction,
                preset.panes.clone(),
                children
                    .iter()
                    .map(|(size, _)| match size {
                        crate::split::Size::Percent(percent) => *percent,
                        crate::split::Size::Grow(_) => 0,
                    })
                    .collect::<Vec<u16>>(),
            ),
            crate::split::Split::Pane(_) => (Direction::LeftRight, preset.panes.clone(), vec![100]),
        };
        match text("direction") {
            None => {}
            Some(Some("left-right")) => direction = Direction::LeftRight,
            Some(Some("top-bottom")) => direction = Direction::TopBottom,
            Some(_) => {
                return Err(invalid(format!(
                    "`{place}.direction` must be left-right or top-bottom."
                )));
            }
        }
        let panes_set = table.get("panes").is_some();
        if let Some(names) = table.get("panes") {
            let names = names
                .as_array()
                .ok_or_else(|| invalid(format!("`{place}.panes` must list panes.")))?;
            let mut chosen = Vec::new();
            for name in names.iter() {
                let pane = name.as_str().and_then(Pane::parse).ok_or_else(|| {
                    invalid(format!(
                        "`{place}.panes` entries are rows, notes, detail or replies."
                    ))
                })?;
                if chosen.contains(&pane) {
                    return Err(invalid(format!(
                        "`{place}.panes` lists {} twice.",
                        pane.title()
                    )));
                }
                chosen.push(pane);
            }
            if !chosen.contains(&Pane::Rows) {
                return Err(invalid(format!("`{place}.panes` must include rows.")));
            }
            panes = chosen;
        }
        match (table.get("sizes"), mode) {
            (Some(_), BoardMode::Tabs) => {
                return Err(invalid(format!(
                    "`{place}.sizes` applies to split mode only."
                )));
            }
            (Some(given), BoardMode::Split) => {
                sizes = given
                    .as_array()
                    .ok_or_else(|| invalid(format!("`{place}.sizes` must list percentages.")))?
                    .iter()
                    .map(|size| {
                        size.as_integer()
                            .and_then(|size| u16::try_from(size).ok())
                            .filter(|size| (10..=100).contains(size))
                            .ok_or_else(|| {
                                invalid(format!("`{place}.sizes` entries must be 10-100."))
                            })
                    })
                    .collect::<Result<_, _>>()?;
            }
            // Changed panes without sizes share the width equally.
            (None, _) if panes_set => {
                let share = 100 / panes.len() as u16;
                sizes = vec![share; panes.len()];
                if let Some(last) = sizes.last_mut() {
                    *last += 100 - share * panes.len() as u16;
                }
            }
            (None, _) => {}
        }
        if mode == BoardMode::Split
            && (sizes.len() != panes.len() || sizes.iter().sum::<u16>() != 100)
        {
            return Err(invalid(format!(
                "`{place}.sizes` needs one percentage per pane, summing to 100."
            )));
        }
        // In tabs mode the lead's full notes always get their own tab.
        if mode == BoardMode::Tabs && !panes.contains(&Pane::Notes) {
            panes.push(Pane::Notes);
            sizes.push(0);
        }
        let mut board = Board::simple(mode, direction, panes, &sizes);
        board.read_collapsed(table.get("collapsed"), &place)?;
        board.read_fold_below(table.get("fold_below"), &place)?;
        Ok(board)
    }

    /// How often the board reloads everything: `[squad.<name>.board] refresh`,
    /// then top-level `[board] refresh`, then [`DEFAULT_REFRESH`]. `None` is
    /// "off": only ctrl-r and the board's own actions reload.
    pub fn refresh(&self, squad: &str) -> Result<Option<Duration>, SquadError> {
        self.refresh_setting(squad).map(|resolved| resolved.0)
    }

    /// Validate both layers, including a masked global value; source is for settings inspection.
    pub fn token_windows(&self, squad: &str) -> Result<([TokenWindow; 3], String), SquadError> {
        let mut result = (TokenWindow::DEFAULTS, "default".to_owned());
        for (item, place) in [
            (
                self.document
                    .get("board")
                    .and_then(Item::as_table_like)
                    .and_then(|t| t.get("tok")),
                "board.tok".to_owned(),
            ),
            (
                self.squad_table(squad)?
                    .and_then(|t| t.get("board"))
                    .and_then(Item::as_table_like)
                    .and_then(|t| t.get("tok")),
                format!("squad.{squad}.board.tok"),
            ),
        ] {
            let Some(item) = item else { continue };
            let windows: Option<[TokenWindow; 3]> = item.as_str().and_then(|text| {
                text.split('/')
                    .map(TokenWindow::parse)
                    .collect::<Option<Vec<_>>>()?
                    .try_into()
                    .ok()
            });
            let windows = windows.filter(|w| w[0].0 < w[1].0 && w[1].0 < w[2].0)
                .ok_or_else(|| invalid(format!("`{place}` needs three distinct ascending whole m/h durations from 1m through 24h (for example 1m/5m/60m).")))?;
            result = (windows, place);
        }
        Ok(result)
    }

    /// Preset, then global, then per-squad keys; no implicit second team path.
    pub fn token_rate(&self, squad: &str) -> Result<TokenRate, SquadError> {
        let mut settings = TokenRate::default();
        let own = self
            .squad_table(squad)?
            .and_then(|table| table.get("board"))
            .and_then(Item::as_table_like)
            .and_then(|table| table.get("token_rate"));
        let preset = (self.resolve_layout(squad)? == Layout::Team)
            .then(|| &team()["team"]["board"]["token_rate"]);
        let global = self
            .document
            .get("board")
            .and_then(Item::as_table_like)
            .and_then(|table| table.get("token_rate"));
        for (item, place) in [
            (preset, "team.board.token_rate".to_owned()),
            (global, "board.token_rate".to_owned()),
            (own, format!("squad.{squad}.board.token_rate")),
        ] {
            let Some(item) = item else { continue };
            let table = item
                .as_table_like()
                .ok_or_else(|| invalid(format!("`{place}` must be a table.")))?;
            for (key, item) in table.iter() {
                match key {
                    "enabled" | "reduced_motion" => {
                        let value = item.as_bool().ok_or_else(|| {
                            invalid(format!("`{place}.{key}` must be a boolean."))
                        })?;
                        if key == "enabled" {
                            settings.enabled = value;
                        } else {
                            settings.reduced_motion = value;
                        }
                    }
                    "window" => {
                        settings.window =
                            item.as_str().and_then(TokenWindow::parse).ok_or_else(|| {
                                invalid(format!("`{place}.window` must be a whole m/h duration from 1m through 24h."))
                            })?;
                    }
                    "every" => {
                        settings.every = refresh(item, &format!("{place}.every"))?
                            .filter(|every| {
                                (Duration::from_secs(5)..=Duration::from_secs(10)).contains(every)
                            })
                            .ok_or_else(|| {
                                invalid(format!("`{place}.every` must be 5s through 10s."))
                            })?;
                    }
                    _ => {
                        return Err(invalid(format!(
                            "`{place}.{key}` is not a token-rate setting."
                        )));
                    }
                }
            }
        }
        settings.windows = self.token_windows(squad)?.0;
        settings.window = settings.window.available(settings.windows);
        Ok(settings)
    }

    /// `[squad.<name>.notes] render = "markdown" | "plain"`; markdown by default.
    pub fn notes_render(&self, squad: &str) -> Result<NotesRender, SquadError> {
        self.notes_setting(squad).map(|resolved| resolved.0)
    }

    /// `[tabs]` (#507): the tab order, hidden tabs, the colors by attention
    /// and the built-in tabs' own bindings. In `order` and `hide`, `leads`
    /// and `all` are the built-in tabs and `squad:<name>` names a squad whose
    /// name is taken by a built-in; any other entry is a squad name.
    pub fn tabs(&self) -> Result<Tabs, SquadError> {
        let mut tabs = Tabs::default();
        let Some(item) = self.document.get("tabs") else {
            return Ok(tabs);
        };
        let table = item
            .as_table_like()
            .ok_or_else(|| invalid("`tabs` must be a table."))?;
        // Any explicit ordering policy, including an empty array, keeps the
        // user's existing arrangement. Hide alone still uses the new defaults.
        if table.contains_key("order") || table.contains_key("pin") {
            tabs.order.clear();
            tabs.pin.clear();
        }
        for (key, item) in table.iter() {
            match key {
                "order" => tabs.order = tab_list(item, "tabs.order")?,
                "hide" => tabs.hide = tab_list(item, "tabs.hide")?,
                "pin" => tabs.pin = tab_list(item, "tabs.pin")?,
                "colors" => tabs.colors = tab_colors(item)?,
                "leads" => tabs.leads = tab_bindings(item, "tabs.leads")?,
                "all" => tabs.all = tab_bindings(item, "tabs.all")?,
                other => tabs.user.push(UserTab::read(other, item)?),
            }
        }
        if tabs.user.len() > MAX_SECTIONS {
            return Err(invalid(format!(
                "`tabs` allows at most {MAX_SECTIONS} user tabs."
            )));
        }
        for (place, list) in [
            ("order", &tabs.order),
            ("hide", &tabs.hide),
            ("pin", &tabs.pin),
        ] {
            for key in list {
                if let Some(name) = crate::tabs::user_name(key)
                    && !tabs.user.iter().any(|tab| tab.name == name)
                {
                    return Err(invalid(format!(
                        "`tabs.{place}` references undefined `tabs.{name}`."
                    )));
                }
            }
        }
        Ok(tabs)
    }

    /// Resolve the layout's exact states and per-squad ordered glob patterns.
    pub fn states(&self, squad: &str, layout: Layout) -> Result<States, SquadError> {
        States::read(self.squad_table(squad)?, squad, layout)
    }

    /// Removes `me` and `me_id` by replacing the file atomically; the rest of
    /// the file is kept. Refuses if another editor changed the file since it
    /// was read, rather than overwriting their edit.
    pub fn clear_me(&mut self) -> Result<(), SquadError> {
        self.write(|document| {
            document.remove("me");
            document.remove("me_id");
        })
    }

    /// Writes `[tabs] order` (#507), keeping the rest of the file as it is.
    /// `keys` are tab keys; each is written as `order` reads it back.
    pub fn set_tab_order(&mut self, keys: &[String]) -> Result<(), SquadError> {
        let names: toml_edit::Array = keys
            .iter()
            .map(|key| match key.as_str() {
                crate::board::LEADS => "leads".to_owned(),
                crate::board::ALL => "all".to_owned(),
                "leads" | "all" => format!("squad:{key}"),
                key if crate::tabs::user_name(key).is_some() => {
                    format!("tab:{}", crate::tabs::user_name(key).unwrap())
                }
                squad => squad.to_owned(),
            })
            .collect();
        if !matches!(self.document.get("tabs"), None | Some(Item::Table(_))) {
            return Err(invalid(
                "`tabs` is not a [tabs] table, so the order cannot be saved; edit ops.toml.",
            ));
        }
        self.write(|document| {
            let tabs = document
                .entry("tabs")
                .or_insert_with(|| Item::Table(Table::new()));
            tabs["order"] = toml_edit::value(names);
        })
    }

    /// Read-only preflight for a compound edit. Each later write still performs its own CAS.
    pub(crate) fn ensure_current(&self) -> Result<(), SquadError> {
        let current = read_bounded(&self.path).map_err(|error| write_failed(&self.path, error))?;
        if current != self.original {
            return Err(SquadError::new(
                "SQUAD_CONFIG_CHANGED",
                "Ops settings changed; reopen and review the edit.",
            ));
        }
        Ok(())
    }

    /// Replaces the file atomically with one edit applied. Refuses if another
    /// editor changed the file since it was read, rather than overwriting
    /// their edit. The comparison and the replacement run under one document
    /// lock, so two editors cannot both pass the comparison and then overwrite
    /// each other.
    fn write(&mut self, edit: impl FnOnce(&mut DocumentMut)) -> Result<(), SquadError> {
        let changed = || {
            SquadError::new(
                "SQUAD_CONFIG_CHANGED",
                format!(
                    "{} changed while squad was running; retry.",
                    self.path.display()
                ),
            )
        };
        let mut next = self.document.clone();
        edit(&mut next);
        let bytes = next.to_string().into_bytes();
        if bytes.len() as u64 > FILE_LIMIT {
            return Err(too_large());
        }
        if self.original.as_deref().unwrap_or_default() == bytes {
            // Nothing to publish, so no lock and no replacement; a file that moved on
            // since it was read is still reported.
            let current =
                read_bounded(&self.path).map_err(|error| write_failed(&self.path, error))?;
            return if current == self.original {
                Ok(())
            } else {
                Err(changed())
            };
        }
        let outcome = self.state_document()?.update(|current| {
            if current != self.original.as_deref() {
                return Err(changed());
            }
            Ok(bytes.clone())
        });
        self.settled(outcome)?;
        self.document = next;
        self.original = Some(bytes);
        Ok(())
    }

    /// The shared lock and atomic replacement behind every write to the file.
    fn state_document(&self) -> Result<StateDocument, SquadError> {
        let directory = self
            .path
            .parent()
            .ok_or_else(|| write_failed(&self.path, io::Error::other("no parent directory")))?;
        fs::create_dir_all(directory).map_err(|error| write_failed(&self.path, error))?;
        StateDocument::new(directory, &self.path, FILE_LIMIT, WRITE_RETRY)
            .map_err(|error| write_failed(&self.path, io::Error::other(error)))
    }

    fn settled(&self, outcome: Result<(), UpdateError<SquadError>>) -> Result<(), SquadError> {
        match outcome {
            Ok(()) => Ok(()),
            Err(UpdateError::Change(error)) => Err(error),
            Err(UpdateError::State(error)) => {
                Err(write_failed(&self.path, io::Error::other(error)))
            }
        }
    }
}

fn too_large() -> SquadError {
    invalid("The edited Ops configuration would exceed 1 MiB.")
}

/// The shape core gives identity UUIDs; anything else is a hand edit.
pub fn uuid_like(value: &str) -> bool {
    tmt_ops::operation::uuid_like(value)
}

fn write_failed(path: &Path, error: io::Error) -> SquadError {
    SquadError::new(
        "SQUAD_CONFIG_WRITE_FAILED",
        format!("Could not write {}: {error}", path.display()),
    )
}

fn read_bounded(path: &Path) -> io::Result<Option<Vec<u8>>> {
    let file = match fs::File::open(path) {
        Err(error) if error.kind() == io::ErrorKind::NotFound => return Ok(None),
        result => result?,
    };
    if !file.metadata()?.is_file() {
        return Err(io::Error::other("not a regular file"));
    }
    let mut bytes = Vec::new();
    file.take(FILE_LIMIT + 1).read_to_end(&mut bytes)?;
    if bytes.len() as u64 > FILE_LIMIT {
        return Err(io::Error::other("larger than 1 MiB"));
    }
    Ok(Some(bytes))
}

fn empty_table_without_comments(item: &Item) -> bool {
    item.as_table().is_some_and(|table| {
        table.is_empty()
            && [table.decor().prefix(), table.decor().suffix()]
                .into_iter()
                .all(|raw| {
                    raw.and_then(|raw| raw.as_str())
                        .is_none_or(|text| text.trim().is_empty())
                })
    })
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::{split::Split, test_support::Scratch};

    #[test]
    fn allowance_budgets_are_opt_in_and_validated() {
        let (_scratch, path) = temp("allowance-budgets");
        let empty = Config::read(path.clone()).unwrap();
        assert!(empty.allowance_budgets().unwrap().is_empty());
        let valid = r#"
[[board.allowance.budgets]]
name = "Anthropic work"
provider = "anthropic"
limit = 500
period = "month"

[[board.allowance.budgets]]
name = "OpenAI week"
provider = "openai"
limit = 12.50
period = "week"
"#;
        fs::write(&path, valid).unwrap();
        assert_eq!(
            Config::read(path.clone())
                .unwrap()
                .allowance_budgets()
                .unwrap(),
            [
                AllowanceBudget {
                    name: "Anthropic work".into(),
                    provider: "anthropic".into(),
                    limit_usd_micros: 500_000_000,
                    period: BudgetPeriod::Month,
                },
                AllowanceBudget {
                    name: "OpenAI week".into(),
                    provider: "openai".into(),
                    limit_usd_micros: 12_500_000,
                    period: BudgetPeriod::Week,
                },
            ]
        );
        for (from, to, field) in [
            ("Anthropic work", " ", "name"),
            (
                "provider = \"anthropic\"",
                "provider = \"claude\"",
                "provider",
            ),
            ("limit = 500", "limit = -1", "limit"),
            ("limit = 500", "limit = nan", "limit"),
            ("period = \"month\"", "period = \"year\"", "period"),
            (
                "period = \"month\"",
                "scope = \"test\"\nperiod = \"month\"",
                "scope",
            ),
        ] {
            fs::write(&path, valid.replacen(from, to, 1)).unwrap();
            let error = Config::read(path.clone())
                .and_then(|config| config.allowance_budgets())
                .unwrap_err();
            assert_eq!(error.code, "SQUAD_CONFIG_INVALID");
            assert!(error.message.contains(field), "{error:?}");
            if field == "provider" {
                assert!(error.message.contains("anthropic, openai or google"));
            }
        }
    }

    #[test]
    fn link_handlers_are_explicit_validated_run_bindings() {
        let (_scratch, path) = temp("links");
        fs::write(&path, "[links]\ngh='run gh issue view {path}'").unwrap();
        let handlers = Config::read(path.clone()).unwrap().links().unwrap();
        let handler = &handlers["gh"];
        assert_eq!(
            handler
                .argv(&serde_json::json!({"fields":{"path":"a b;$(id)"}}))
                .unwrap(),
            ["gh", "issue", "view", "a b;$(id)"]
        );
        assert!(
            handler
                .argv(&serde_json::json!({"fields":{"path":"--repo=evil"}}))
                .is_err()
        );
        for value in [
            "gh='open {path}'",
            "tmt='run tmt {path}'",
            "gh='run {path}'",
            "gh='run gh {name}'",
            "gh=42",
        ] {
            fs::write(&path, format!("[links]\n{value}")).unwrap();
            assert!(Config::read(path.clone()).is_err(), "{value}");
        }
    }

    #[test]
    fn reminders_are_per_squad_team_enabled_by_default_and_bounded() {
        let (_scratch, path) = temp("reminders-valid");
        fs::write(
            &path,
            "[squad.product.reminders]\nenabled = true\nstale_after = \"30m\"\n",
        )
        .unwrap();
        let config = Config::read(path.clone()).unwrap();
        assert_eq!(
            config.reminders("product").unwrap(),
            Reminders {
                enabled: true,
                stale_after: Duration::from_secs(1800)
            }
        );
        assert_eq!(
            config.reminders("other").unwrap(),
            Reminders {
                enabled: true,
                ..Reminders::default()
            }
        );
        for (value, seconds) in [
            ("60s", 60),
            ("1m", 60),
            ("0005m", 300),
            ("1h", 3600),
            ("24h", 86400),
            ("1440m", 86400),
            ("86400s", 86400),
        ] {
            fs::write(
                &path,
                format!("[squad.product.reminders]\nstale_after = {value:?}\n"),
            )
            .unwrap();
            let config = Config::read(path.clone()).unwrap();
            assert_eq!(
                config.reminders("product").unwrap().stale_after,
                Duration::from_secs(seconds)
            );
            assert!(config.reminders("product").unwrap().enabled);
        }
    }

    #[test]
    fn invalid_reminders_never_mutate_config() {
        let (_scratch, path) = temp("reminders-invalid");
        for setting in [
            "enabled = 1",
            "enabled = \"true\"",
            "stale_after = 60",
            "extra = true",
            "stale_after = \"59s\"",
            "stale_after = \"25h\"",
            "stale_after = \"1.5m\"",
            "stale_after = \"+1m\"",
            "stale_after = \"-1m\"",
            // Non-ASCII input deliberately exercises the parser boundary.
            "stale_after = \"1分钟\"",
            "stale_after = \"5分\"",
            "stale_after = \"5秒\"",
            "stale_after = \"18446744073709551615h\"",
        ] {
            let original = format!("[squad.product.reminders]\n{setting}\n");
            fs::write(&path, &original).unwrap();
            let config = Config::read(path.clone()).unwrap();
            let error = config.reminders("product").unwrap_err();
            assert_eq!(error.code, "SQUAD_CONFIG_INVALID");
            assert!(error.message.contains("squad.product.reminders"), "{error}");
            assert_eq!(fs::read_to_string(&path).unwrap(), original);
        }
        fs::write(&path, "[squad.product]\nreminders = true\n").unwrap();
        assert!(
            Config::read(path.clone())
                .unwrap()
                .reminders("product")
                .is_err()
        );
    }

    #[test]
    fn theme_base_edits_keep_the_exact_surrounding_document_and_tokens() {
        use crate::theme::ThemeScope;
        use tmt_cli_style::{Base, Depth, Role};
        let (_scratch, path) = temp("theme-base-preservation");
        let original = "# personal board\nopaque = { future = 42 }\n\n[board]\nrefresh = \"off\" # manual\n\n[board.theme] # colors\nbase = \"tmt\" # dark\naccent = \"blue\"\n\n[squad.product.theme]\nwaiting = \"red\" # attention\n";
        fs::write(&path, original).unwrap();
        let mut config = Config::read(path.clone()).unwrap();
        assert!(
            config
                .set_theme_base(&ThemeScope::Board, Base::TmtLight)
                .unwrap()
        );
        assert_eq!(
            fs::read_to_string(&path).unwrap(),
            original.replacen("base = \"tmt\"", "base = \"tmt-light\"", 1)
        );
        let (theme, _) = config.theme("product").unwrap();
        assert_eq!(theme.base, Base::TmtLight);
        assert_eq!(
            theme.style(Role::Waiting, Depth::TrueColor),
            tmt_cli_style::Theme::parse("expected", [("waiting", "red")])
                .unwrap()
                .style(Role::Waiting, Depth::TrueColor)
        );
        assert!(config.remove_theme_base(&ThemeScope::Board).unwrap());
        assert_eq!(
            fs::read_to_string(&path).unwrap(),
            original.replace("base = \"tmt\" # dark\n", "")
        );
        assert_eq!(config.theme_source("product").unwrap(), "default");
        assert!(!config.remove_theme_base(&ThemeScope::Board).unwrap());
    }

    #[test]
    fn theme_layers_resolve_each_token_and_report_the_base_source() {
        use crate::theme::ThemeScope;
        use tmt_cli_style::{Base, Depth, Role, Theme};
        let (_scratch, path) = temp("theme-three-layers");
        fs::write(&path, "[board.theme]\nbase = \"terminal\"\naccent = \"green\"\n[squad.product.theme]\nbase = \"mono\"\nwaiting = \"blue\"\n").unwrap();
        let mut config = Config::read(path.clone()).unwrap();
        config.global_theme(&serde_json::json!({"resolved":{"theme":{"base":"tmt-light", "accent":"red", "blocked":"yellow"}}}));
        let (actual, _) = config.theme("product").unwrap();
        let expected = Theme::parse(
            "expected",
            [
                ("base", "mono"),
                ("accent", "green"),
                ("waiting", "blue"),
                ("blocked", "yellow"),
            ],
        )
        .unwrap();
        for role in Role::ALL {
            assert_eq!(
                actual.style(role, Depth::TrueColor),
                expected.style(role, Depth::TrueColor)
            );
        }
        assert_eq!(config.theme_source("product").unwrap(), "squad");
        config
            .remove_theme_base(&ThemeScope::Squad("product".into()))
            .unwrap();
        assert_eq!(config.theme("product").unwrap().0.base, Base::Terminal);
        assert_eq!(config.theme_source("product").unwrap(), "board");
        config.remove_theme_base(&ThemeScope::Board).unwrap();
        assert_eq!(config.theme("product").unwrap().0.base, Base::TmtLight);
        assert_eq!(config.theme_source("product").unwrap(), "cli");
        config.global_theme(&serde_json::json!({"resolved":{"theme":{"base":"invalid"}}}));
        assert_eq!(config.theme_source("product").unwrap(), "default");
        assert!(config.theme("product").unwrap().1.is_some());
    }

    #[test]
    fn byte_cas_refuses_a_moved_away_config_without_recreating_it() {
        let (_scratch, path) = temp("moved-cas");
        fs::write(&path, "[board.theme]\nbase='tmt'\n").unwrap();
        let mut old = Config::read(path.clone()).unwrap();
        fs::rename(&path, path.with_extension("toml.moved")).unwrap();
        assert_eq!(
            old.set_theme_base(&crate::theme::ThemeScope::Board, tmt_cli_style::Base::Mono)
                .unwrap_err()
                .code,
            "SQUAD_CONFIG_CHANGED"
        );
        assert!(!path.exists());
    }

    #[test]
    fn theme_writes_refuse_changed_files_even_for_an_identical_base() {
        use crate::theme::ThemeScope;
        use tmt_cli_style::Base;
        let (_scratch, path) = temp("theme-stale-write");
        fs::write(&path, "[board.theme]\nbase = \"mono\"\n").unwrap();
        let mut config = Config::read(path.clone()).unwrap();
        let original_document = config.document.to_string();
        fs::write(
            &path,
            "# edited elsewhere\n[board.theme]\nbase = \"mono\"\n",
        )
        .unwrap();
        let changed_bytes = fs::read(&path).unwrap();
        assert_eq!(
            config
                .set_theme_base(&ThemeScope::Board, Base::Mono)
                .unwrap_err()
                .code,
            "SQUAD_CONFIG_CHANGED"
        );
        assert_eq!(
            config
                .remove_theme_base(&ThemeScope::Board)
                .unwrap_err()
                .code,
            "SQUAD_CONFIG_CHANGED"
        );
        assert_eq!(fs::read(&path).unwrap(), changed_bytes);
        assert_eq!(config.document.to_string(), original_document);
    }

    #[test]
    fn failed_publication_keeps_config_and_does_not_leak_the_draft_into_a_later_write() {
        use crate::theme::ThemeScope;
        use tmt_cli_style::Base;
        let (_scratch, path) = temp("theme-failed-publish");
        let original = "[board.theme]\nbase = \"tmt\"\n";
        fs::write(&path, original).unwrap();
        let mut config = Config::read(path.clone()).unwrap();
        // The document's reserved staging name is taken by something that is not a file it
        // may clear, so the replacement is refused before it starts.
        let staged = path.parent().unwrap().join(".ops.toml.tmt-staging");
        fs::create_dir(&staged).unwrap();
        assert_eq!(
            config
                .set_theme_base(&ThemeScope::Board, Base::Mono)
                .unwrap_err()
                .code,
            "SQUAD_CONFIG_WRITE_FAILED"
        );
        assert_eq!(config.document.to_string(), original);
        assert_eq!(config.original.as_deref(), Some(original.as_bytes()));
        assert_eq!(fs::read_to_string(&path).unwrap(), original);
        fs::remove_dir(staged).unwrap();
        config.set_tab_order(&["all".to_owned()]).unwrap();
        let written = fs::read_to_string(&path).unwrap();
        assert!(written.contains(original), "{written}");
        assert!(!written.contains("mono"), "{written}");
    }

    #[test]
    fn eight_editors_racing_from_one_read_never_overwrite_each_other() {
        use crate::theme::ThemeScope;
        use tmt_cli_style::Base;
        let (_scratch, path) = temp("eight-editors");
        fs::write(&path, "[board.theme]\nbase = \"tmt\"\n").unwrap();
        let barrier = std::sync::Arc::new(std::sync::Barrier::new(8));
        let threads: Vec<_> = (0..8)
            .map(|n| {
                let (path, barrier) = (path.clone(), barrier.clone());
                std::thread::spawn(move || {
                    // Every editor starts from the same original bytes; losers re-read.
                    let mut config = Config::read(path.clone()).unwrap();
                    barrier.wait();
                    let scope = ThemeScope::Squad(format!("squad{n}"));
                    let mut refused = 0;
                    loop {
                        match config.set_theme_base(&scope, Base::Mono) {
                            Ok(_) => return refused,
                            Err(error) if error.code == "SQUAD_CONFIG_CHANGED" => {
                                refused += 1;
                                config = Config::read(path.clone()).unwrap();
                            }
                            Err(error) => panic!("{error:?}"),
                        }
                    }
                })
            })
            .collect();
        let refused: u32 = threads.into_iter().map(|t| t.join().unwrap()).sum();
        // The editors raced from one read, so most were told to retry rather than overwrite.
        assert!(refused > 0);
        let text = fs::read_to_string(&path).unwrap();
        for n in 0..8 {
            assert!(
                text.contains(&format!("squad{n}")),
                "squad{n} lost:\n{text}"
            );
        }
        assert!(
            text.starts_with("[board.theme]\nbase = \"tmt\"\n"),
            "{text}"
        );
        let leftovers: Vec<_> = fs::read_dir(path.parent().unwrap())
            .unwrap()
            .map(|entry| entry.unwrap().file_name().to_string_lossy().into_owned())
            .filter(|name| name.starts_with('.'))
            .collect();
        assert!(leftovers.is_empty(), "{leftovers:?}");
    }

    #[test]
    fn theme_noop_preserves_quoted_bytes_and_does_not_publish() {
        use crate::theme::ThemeScope;
        use tmt_cli_style::Base;
        let (_scratch, path) = temp("theme-noop");
        let original = "[board.theme]\nbase = 'mono' # untouched\n";
        fs::write(&path, original).unwrap();
        let mut config = Config::read(path.clone()).unwrap();
        // A write would be refused: the document's staging name is taken by a directory.
        fs::create_dir(path.parent().unwrap().join(".ops.toml.tmt-staging")).unwrap();
        assert!(
            !config
                .set_theme_base(&ThemeScope::Board, Base::Mono)
                .unwrap()
        );
        assert!(
            !config
                .remove_theme_base(&ThemeScope::Squad("other".into()))
                .unwrap()
        );
        assert_eq!(fs::read_to_string(&path).unwrap(), original);
    }

    #[test]
    fn theme_edits_create_valid_tables_and_preserve_inline_overrides() {
        use crate::theme::ThemeScope;
        use tmt_cli_style::Base;
        let (_scratch, path) = temp("theme-create-inline");
        let mut config = Config::read(path.clone()).unwrap();
        assert!(!config.remove_theme_base(&ThemeScope::Board).unwrap());
        assert!(!path.exists());
        config
            .set_theme_base(&ThemeScope::Squad("product".into()), Base::Mono)
            .unwrap();
        let reread = Config::read(path.clone()).unwrap();
        assert_eq!(reread.theme("product").unwrap().0.base, Base::Mono);
        fs::write(&path, "board = { theme = { base = \"tmt\", accent = \"blue\" }, refresh = \"off\" } # inline\n").unwrap();
        let mut config = Config::read(path.clone()).unwrap();
        config
            .set_theme_base(&ThemeScope::Board, Base::Terminal)
            .unwrap();
        assert_eq!(
            fs::read_to_string(&path).unwrap(),
            "board = { theme = { base = \"terminal\", accent = \"blue\" }, refresh = \"off\" } # inline\n"
        );
    }

    #[test]
    fn invalid_board_theme_is_not_hidden_by_a_squad_override_or_written() {
        use crate::theme::ThemeScope;
        use tmt_cli_style::Base;
        let (_scratch, path) = temp("theme-invalid-board");
        for bad in [
            "waiting = \"orange\"",
            "waiting = 42",
            "unexpected = \"red\"",
        ] {
            let original = format!(
                "[board.theme]\n{bad}\n[squad.product.theme]\nbase = \"mono\"\nwaiting = \"blue\"\n"
            );
            fs::write(&path, &original).unwrap();
            let mut config = Config::read(path.clone()).unwrap();
            assert!(
                config
                    .theme("product")
                    .unwrap_err()
                    .message
                    .contains("board.theme")
            );
            assert!(
                config
                    .set_theme_base(&ThemeScope::Squad("product".into()), Base::Tmt)
                    .is_err()
            );
            assert_eq!(fs::read_to_string(&path).unwrap(), original);
        }
    }

    #[test]
    fn obsolete_board_keys_are_ignored_with_one_notice_and_preserve_authored_toml() {
        let (_scratch, path) = temp("obsolete-home-replies");
        for (key, notice) in [
            (
                "home_replies",
                "board.home_replies is deprecated and ignored; e expands row details.",
            ),
            (
                "checklist_enter",
                "board.checklist_enter is deprecated and ignored; Enter opens links.",
            ),
        ] {
            for value in ["false", "true", "'tick'", "42"] {
                let body = format!("# keep this comment\n[board]\n{key}={value}\n");
                fs::write(&path, &body).unwrap();
                let mut config = Config::read(path.clone()).unwrap();
                assert!(config.refresh("").is_ok());
                assert_eq!(config.obsolete_board_notice(), Some(notice));
                let shown = config
                    .settings(Some(crate::tabs::ALL), false, None)
                    .unwrap()
                    .value();
                assert!(
                    !shown["entries"]
                        .as_array()
                        .unwrap()
                        .iter()
                        .any(|entry| entry["key"] == format!("board.{key}"))
                );
                assert_eq!(
                    shown["notices"]
                        .as_array()
                        .unwrap()
                        .iter()
                        .filter(|notice| notice.as_str() == config.obsolete_board_notice())
                        .count(),
                    1
                );
                assert!(!config.can_edit_setting(&format!("board.{key}"), None));
                assert!(
                    config
                        .set_setting(None, &format!("board.{key}"), "false")
                        .is_err()
                );
                assert_eq!(fs::read_to_string(&path).unwrap(), body);
            }
        }
        let both = "[board]\nhome_replies=true\nchecklist_enter='tick'\n";
        fs::write(&path, both).unwrap();
        let config = Config::read(path.clone()).unwrap();
        assert!(config.refresh("").is_ok());
        let notice = config.obsolete_board_notice().unwrap();
        assert!(notice.contains("board.home_replies") && notice.contains("board.checklist_enter"));
        let settings = config
            .settings(Some(crate::tabs::ALL), false, None)
            .unwrap()
            .value();
        assert_eq!(
            settings["notices"]
                .as_array()
                .unwrap()
                .iter()
                .filter(|entry| entry.as_str() == Some(notice))
                .count(),
            1
        );
        assert_eq!(fs::read_to_string(&path).unwrap(), both);
        fs::write(&path, "[board]\nunknown=true\n").unwrap();
        let config = Config::read(path.clone()).unwrap();
        assert!(
            config.refresh("").is_err(),
            "other unknown board keys remain errors"
        );
        assert!(config.obsolete_board_notice().is_none());
    }

    #[test]
    fn ask_lead_layers_and_writer_validate_before_publication() {
        let (_scratch, path) = temp("ask-lead");
        std::fs::write(&path, "[board]\nask_lead = 'Global question'\n[squad.x.board]\nask_lead = 'Scoped question'\n").unwrap();
        let mut config = Config::read(path.clone()).unwrap();
        assert_eq!(config.ask_lead("x").unwrap(), "Scoped question");
        assert_eq!(config.ask_lead("y").unwrap(), "Global question");
        config
            .set_setting(Some("x"), "board.ask_lead", "New scoped question")
            .unwrap();
        config
            .set_setting(None, "board.ask_lead", "New global question")
            .unwrap();
        assert_eq!(
            Config::read(path.clone()).unwrap().ask_lead("x").unwrap(),
            "New scoped question"
        );
        assert_eq!(config.ask_lead("y").unwrap(), "New global question");
        let before = std::fs::read(&path).unwrap();
        for invalid in ["", "   ", "two\nlines"] {
            assert!(config.set_setting(None, "board.ask_lead", invalid).is_err());
            assert_eq!(std::fs::read(&path).unwrap(), before);
        }
        assert!(
            config
                .preview_setting(None, "board.ask_lead", &"q".repeat(4001))
                .is_err()
        );
    }

    /// A private directory and the `ops.toml` path inside it; the directory goes with the guard.
    fn temp(name: &str) -> (Scratch, PathBuf) {
        let scratch = Scratch::new(name);
        let path = scratch.join("ops.toml");
        (scratch, path)
    }

    #[test]
    fn reset_drops_only_an_empty_comment_free_parent_and_preserves_siblings() {
        let (_scratch, path) = temp("reset-empty-parent");
        for (prefix, suffix, sibling, keep_parent) in [
            ("", "", "", false),
            ("# keep meter note\n", "", "", true),
            ("", " # keep header note", "", true),
            ("", "", "reduced_motion = true # keep sibling\n", true),
        ] {
            let authored = format!(
                "# keep authored file\n[board.token_rate]\nwindow = '5m'\n[squad.x.board]\nrefresh = '10s' # keep refresh\n{prefix}[squad.x.board.token_rate]{suffix}\nwindow = '1h'\n{sibling}[squad.y.board]\nview = 'members' # keep other squad\n"
            );
            fs::write(&path, authored).unwrap();
            let mut config = Config::read(path.clone()).unwrap();
            assert!(
                config
                    .reset_setting("x", "board.token_rate.window")
                    .unwrap()
            );
            assert!(
                !config
                    .reset_setting("x", "board.token_rate.window")
                    .unwrap()
            );
            let saved = fs::read_to_string(&path).unwrap();
            assert_eq!(saved.contains("[squad.x.board.token_rate]"), keep_parent);
            for retained in [
                "# keep authored file",
                "window = '5m'",
                "refresh = '10s' # keep refresh",
                "view = 'members' # keep other squad",
                prefix,
                suffix,
                sibling,
            ] {
                assert!(saved.contains(retained), "{retained}: {saved}");
            }
            let reopened = Config::read(path.clone()).unwrap();
            assert_eq!(
                reopened.token_rate("x").unwrap().window,
                TokenWindow::FIVE_MINUTES
            );
            assert!(!reopened.has_setting_override("x", "board.token_rate.window"));
        }
    }

    #[test]
    fn settings_view_preview_and_save_share_the_catalog_writer_and_custom_refusal() {
        let (_scratch, path) = temp("settings-view");
        fs::write(&path, "# preserved\n[squad.x]\nlayout='crew'\n").unwrap();
        let mut config = Config::read(path.clone()).unwrap();
        let before = fs::read(&path).unwrap();
        assert!(config.board("x").unwrap().members);
        assert!(config.can_edit_setting("board.view", Some("x")));
        let draft = config
            .preview_setting(Some("x"), "board.view", "team")
            .unwrap();
        assert_eq!(fs::read(&path).unwrap(), before);
        assert_eq!(
            draft.board("x").unwrap(),
            Board::factory(crate::view::ViewName::Team)
        );
        assert_eq!(draft.rows("x").unwrap(), config.rows("x").unwrap());
        assert!(config.set_setting(Some("x"), "board.view", "team").unwrap());
        assert_eq!(
            Config::read(path.clone()).unwrap().board("x").unwrap(),
            draft.board("x").unwrap()
        );
        assert_eq!(config.layout("x").unwrap(), Layout::Crew);
        config.set_setting(None, "board.view", "members").unwrap();
        assert!(config.board("y").unwrap().members);
        let before = fs::read(&path).unwrap();
        assert!(config.set_setting(None, "board.view", "bogus").is_err());
        assert_eq!(fs::read(&path).unwrap(), before);
        fs::write(&path, "[squad.x.board]\npanes=['rows']\n").unwrap();
        let config = Config::read(path.clone()).unwrap();
        assert!(!config.can_edit_setting("board.view", Some("x")));
        assert!(
            config
                .preview_setting(Some("x"), "board.view", "team")
                .is_err()
        );
        assert!(config.preview_setting(None, "board.view", "team").is_ok());
        assert!(!config.board("x").unwrap().members);
    }

    #[test]
    fn settings_edits_use_existing_scopes_and_keep_custom_structure() {
        let (_scratch, path) = temp("setting-scopes");
        fs::write(&path, "[squad.x.board]\ndirection='left-right'\n[squad.x.states.working]\nsort=7 # preserve rank\n[squad.x.columns]\nshow=['member','state','task','pr_link']\npr_link={width=12}\n").unwrap();
        let config = Config::read(path.clone()).unwrap();
        let draft = config
            .preview_setting(Some("x"), "board.direction", "top-bottom")
            .unwrap();
        let board = draft.board("x").unwrap();
        assert_eq!(
            board.split,
            Board::simple(
                BoardMode::Split,
                Direction::TopBottom,
                vec![Pane::Rows, Pane::Notes],
                &[60, 40]
            )
            .split
        );
        assert_eq!(draft.layout("x").unwrap(), Layout::Crew);
        let mut writer = config.clone();
        writer
            .set_setting(Some("x"), "board.direction", "top-bottom")
            .unwrap();
        let pinned = Config::read(path.clone()).unwrap();
        assert_eq!(pinned.board("x").unwrap().split, board.split);
        assert_eq!(
            pinned.document["squad"]["x"]["layout"].as_str(),
            Some("crew")
        );
        for key in ["direction", "panes", "sizes"] {
            assert!(pinned.document["squad"]["x"]["board"].get(key).is_some());
        }
        let resized = draft
            .preview_setting(Some("x"), "board.sizes", "[70,30]")
            .unwrap()
            .settings(Some("x"), false, None)
            .unwrap();
        assert_eq!(
            resized
                .entries
                .iter()
                .find(|entry| entry.key == "board.sizes")
                .unwrap()
                .value,
            serde_json::json!([70, 30])
        );
        let draft = config
            .preview_setting(Some("x"), "states.working.color", "blue")
            .unwrap();
        assert!(draft.document["squad"]["x"].get("layout").is_none());
        assert!(
            draft
                .document
                .to_string()
                .contains("sort=7 # preserve rank")
        );
        assert_eq!(
            draft
                .states("x", Layout::Crew)
                .unwrap()
                .color(Some("working")),
            Some("blue")
        );
        assert!(
            config
                .preview_setting(None, "notes.render", "plain")
                .is_err()
        );
        assert!(
            config
                .preview_setting(Some("x"), "states.working.sort", "1")
                .is_err()
        );
        let hidden = config
            .preview_setting(Some("x"), "board.hidden_columns", "[\"pr_link\"]")
            .unwrap();
        assert_eq!(
            hidden.rows("x").unwrap().columns,
            config.rows("x").unwrap().columns
        );
        assert!(hidden.document.to_string().contains("pr_link={width=12}"));
        let tabs = config
            .preview_setting(Some("x"), "tabs.hide", "[\"leads\"]")
            .unwrap();
        assert_eq!(tabs.tabs().unwrap().hide, [crate::tabs::LEADS]);
        assert!(tabs.document.get("tabs").is_some());
        assert!(tabs.document["squad"]["x"].get("tabs").is_none());
        fs::write(&path, "[squad.x.board]\nlayout={direction='left-right',sizes=[60,40],panes=['rows',{direction='top-bottom',sizes=[50,50],panes=['notes','detail']}]}\n").unwrap();
        let config = Config::read(path.clone()).unwrap();
        let before = config.document.to_string();
        assert!(!config.can_edit_setting("board.panes", Some("x")));
        assert!(
            config
                .preview_setting(Some("x"), "board.panes", "[\"rows\"]")
                .err()
                .unwrap()
                .message
                .contains("Nested")
        );
        assert_eq!(
            config
                .preview_setting(Some("x"), "notes.render", "plain")
                .unwrap()
                .board("x")
                .unwrap(),
            config.board("x").unwrap()
        );
        assert_eq!(config.document.to_string(), before);
    }

    #[test]
    fn setting_drafts_preserve_grids_and_refuse_invalid_or_changed_files() {
        let (_scratch, path) = temp("setting-edits");
        let original = "# kept\nopaque='keep me'\n[squad.x.rows]\ncolumns=[{name='member'},{name='state'},{name='task'},{name='pr_link'}]\nlines=[['member','state',{field='task',span=2}],[{field='member',span=4}]]\n[squad.x.board]\nrefresh='5s' # retain\n";
        fs::write(&path, original).unwrap();
        let mut config = Config::read(path.clone()).unwrap();
        let opening = config.rows("x").unwrap();
        let draft = config
            .preview_setting(Some("x"), "board.hidden_columns", "[\"pr_link\"]")
            .unwrap();
        assert_eq!(draft.rows("x").unwrap().lines, opening.lines);
        assert_eq!(draft.rows("x").unwrap().columns, opening.columns);
        assert_eq!(draft.rows("x").unwrap().hidden_columns, ["pr_link"]);
        assert_eq!(fs::read_to_string(&path).unwrap(), original);
        for value in [
            "[\"unknown\"]",
            "[\"state\",\"state\"]",
            "[\"member\",\"state\",\"task\",\"pr_link\"]",
        ] {
            let error = config
                .set_setting(Some("x"), "board.hidden_columns", value)
                .unwrap_err();
            assert!(error.message.contains("squad.x.board.hidden_columns"));
            assert_eq!(fs::read_to_string(&path).unwrap(), original);
        }
        assert!(
            config
                .set_setting(Some("x"), "bind.o", "run touch /never")
                .is_err()
        );
        assert!(
            config
                .set_setting(Some("x"), "board.refresh", "0s")
                .is_err()
        );
        config
            .set_setting(Some("x"), "board.refresh", "10s")
            .unwrap();
        let saved = fs::read_to_string(&path).unwrap();
        assert!(
            saved.contains("# kept")
                && saved.contains("# retain")
                && saved.contains("opaque='keep me'")
        );
        config
            .set_setting(Some("x"), "board.hidden_columns", "[\"pr_link\"]")
            .unwrap();
        config
            .set_setting(Some("x"), "board.hidden_columns", "[]")
            .unwrap();
        assert_eq!(config.rows("x").unwrap(), opening);
        fs::write(&path, "# external editor\n").unwrap();
        assert_eq!(
            config
                .set_setting(Some("x"), "notes.render", "plain")
                .unwrap_err()
                .code,
            "SQUAD_CONFIG_CHANGED"
        );
        assert_eq!(fs::read_to_string(&path).unwrap(), "# external editor\n");
    }

    #[test]
    fn clearing_me_removes_only_me_and_its_id() {
        let (_scratch, path) = temp("clear-me");
        let user = "# my board\n[squad.product]\nlayout = \"pr-queue\" # queue\n";
        fs::write(
            &path,
            format!("me = \"ada\"\nme_id = \"7c41e9d2-77aa-4c3d-9f10-3b2a1c0d9e8f\"\n{user}"),
        )
        .unwrap();
        let mut config = Config::read(path.clone()).unwrap();
        config.clear_me().unwrap();
        assert_eq!(fs::read_to_string(&path).unwrap(), user);
        let reread = Config::read(path.clone()).unwrap();
        assert_eq!(
            (reread.me().unwrap(), reread.me_id().unwrap()),
            (None, None)
        );
        assert_eq!(reread.layout("product").unwrap(), Layout::PrQueue);
        // An edit made after the read is refused, not overwritten.
        let mut config = Config::read(path.clone()).unwrap();
        fs::write(&path, "me = \"Someone\"\n").unwrap();
        assert_eq!(config.clear_me().unwrap_err().code, "SQUAD_CONFIG_CHANGED");
        assert_eq!(fs::read_to_string(&path).unwrap(), "me = \"Someone\"\n");
    }

    #[test]
    fn invalid_documents_and_values_are_rejected_before_use() {
        let (_scratch, path) = temp("invalid");
        assert_eq!(Config::read(path.clone()).unwrap().me().unwrap(), None);
        for text in [
            "me = 3\n",
            "me = \"\"\n",
            "me_id = \"not-a-uuid\"\n",
            "[squad\n",
            "squad = 1\n",
        ] {
            fs::write(&path, text).unwrap();
            let result = Config::read(path.clone()).and_then(|config| config.layout("x"));
            assert_eq!(result.unwrap_err().code, "SQUAD_CONFIG_INVALID", "{text}");
        }
        fs::write(&path, "[squad.x]\nlayout = \"kanban\"\n").unwrap();
        let config = Config::read(path.clone()).unwrap();
        assert_eq!(config.layout("x").unwrap_err().code, "SQUAD_CONFIG_INVALID");
    }

    #[test]
    fn sections_are_optional_ordered_and_strictly_validated() {
        let (_scratch, path) = temp("sections");
        fs::write(
            &path,
            r#"[squad.product]
layout = "crew"
[[squad.product.section]]
title = "Needs me"
filter = "pending or state = blocked"
[squad.product.section.bind]
enter = "reply"
[[squad.product.section]]
title = "Everyone"
sort = ["state", "-name"]
"#,
        )
        .unwrap();
        let config = Config::read(path.clone()).unwrap();
        assert!(config.sections("other").unwrap().is_empty());
        let sections = config.sections("product").unwrap();
        assert_eq!(
            sections
                .iter()
                .map(|s| s.title.as_str())
                .collect::<Vec<_>>(),
            ["Needs me", "Everyone"]
        );
        assert!(sections[0].filter.is_some() && sections[1].filter.is_none());
        assert_eq!(sections[0].bind["enter"].verb, crate::action::Verb::Reply);
        assert!(sections[1].bind.is_empty());
        assert_eq!(
            sections[1].sort,
            [
                SortKey {
                    field: "state".into(),
                    descending: false
                },
                SortKey {
                    field: "name".into(),
                    descending: true
                }
            ]
        );
        for body in [
            "[squad.x]\nsection = 1\n",
            "[[squad.x.section]]\nfilter = \"a\"\n",
            "[[squad.x.section]]\ntitle = \"\"\n",
            "[[squad.x.section]]\ntitle = \"T\"\nfilter = \"a and\"\n",
            "[[squad.x.section]]\ntitle = \"T\"\nsort = [\"Bad\"]\n",
            "[[squad.x.section]]\ntitle = \"T\"\ncolour = \"red\"\n",
            "[[squad.x.section]]\ntitle = \"T\"\n[squad.x.section.bind]\no = 3\n",
        ] {
            fs::write(&path, body).unwrap();
            let code = Config::read(path.clone())
                .and_then(|config| config.sections("x"))
                .err()
                .map(|error| error.code);
            assert_eq!(code.as_deref(), Some("SQUAD_CONFIG_INVALID"), "{body}");
        }
    }

    #[test]
    fn programs_are_argv_arrays_that_never_need_a_shell() {
        let (_scratch, path) = temp("programs");
        fs::write(
            &path,
            "opener = [\"firefox\", \"--new-tab\"]\nclipboard = [\"/usr/bin/xclip\", \"-selection\", \"clipboard\"]\n",
        )
        .unwrap();
        let config = Config::read(path.clone()).unwrap();
        assert_eq!(
            config.program("opener").unwrap().unwrap(),
            ["firefox", "--new-tab"]
        );
        assert_eq!(
            config.program("clipboard").unwrap().unwrap()[0],
            "/usr/bin/xclip"
        );
        fs::write(&path, "").unwrap();
        let config = Config::read(path.clone()).unwrap();
        assert_eq!(config.program("opener").unwrap(), None);
        for body in [
            "opener = \"open\"\n",
            "opener = []\n",
            "opener = [\"bin/open\"]\n",
            "opener = [\"open\", 1]\n",
            "opener = [\"\"]\n",
            "opener = [\"open\", \"a\\u001bb\"]\n",
        ] {
            fs::write(&path, body).unwrap();
            let error = Config::read(path.clone())
                .and_then(|config| config.program("opener"))
                .unwrap_err();
            assert_eq!(error.code, "SQUAD_CONFIG_INVALID", "{body}");
        }
    }

    #[test]
    fn label_sources_default_to_one_extension_and_an_empty_list_turns_labels_off() {
        let (_scratch, path) = temp("label-sources");
        for (body, expected) in [
            ("", vec!["digest"]),
            ("[labels]\n", vec!["digest"]),
            ("[labels]\nsources = []\n", vec![]),
            (
                "[labels]\nsources = [\"digest\", \"tuning-2\"]\n",
                vec!["digest", "tuning-2"],
            ),
        ] {
            fs::write(&path, body).unwrap();
            let sources = Config::read(path.clone()).unwrap().label_sources().unwrap();
            assert_eq!(sources, expected, "{body}");
        }
        for body in [
            "labels = 1\n",
            "[labels]\nsource = [\"digest\"]\n",
            "[labels]\nsources = \"digest\"\n",
            "[labels]\nsources = [1]\n",
            "[labels]\nsources = [\"digest\", \"digest\"]\n",
            "[labels]\nsources = [\"--version\"]\n",
            "[labels]\nsources = [\"Digest\"]\n",
            "[labels]\nsources = [\"\"]\n",
            "[labels]\nsources = [\"ops\"]\n",
            "[labels]\nsources = [\"a\",\"b\",\"c\",\"d\",\"e\",\"f\",\"g\",\"h\",\"i\"]\n",
        ] {
            fs::write(&path, body).unwrap();
            let error = Config::read(path.clone())
                .unwrap()
                .label_sources()
                .unwrap_err();
            assert_eq!(error.code, "SQUAD_CONFIG_INVALID", "{body}");
        }
    }

    #[test]
    fn tmux_keys_default_to_s_b_and_back_g_and_lead_is_opt_in() {
        let (_scratch, path) = temp("tmux-keys");
        fs::write(&path, "").unwrap();
        let keys = Config::read(path.clone())
            .unwrap()
            .driver_keys(KeyDriver::Tmux)
            .unwrap();
        let chord = |binding: &Option<DriverKey>| {
            binding
                .as_ref()
                .map(|binding| binding.key.as_str().to_owned())
        };
        assert_eq!(chord(&keys.popup).as_deref(), Some("S"));
        assert_eq!(chord(&keys.pane).as_deref(), Some("B"));
        assert_eq!(chord(&keys.back).as_deref(), Some("G"));
        assert!(!keys.back_chosen);
        assert_eq!(keys.lead, None);
        fs::write(&path, "[tmux]\nback = \"\"\n").unwrap();
        let keys = Config::read(path.clone())
            .unwrap()
            .driver_keys(KeyDriver::Tmux)
            .unwrap();
        assert_eq!(
            (keys.back, keys.back_chosen),
            (None, true),
            "\"\" turns back off"
        );
        // The default gives way to a key the user chose for something else.
        fs::write(&path, "[tmux]\nlead = \"G\"\n").unwrap();
        let keys = Config::read(path.clone())
            .unwrap()
            .driver_keys(KeyDriver::Tmux)
            .unwrap();
        assert_eq!((keys.back, chord(&keys.lead).as_deref()), (None, Some("G")));
        fs::write(
            &path,
            "[tmux]\npopup = \"C-s\"\npane = \"F5\"\nback = \"b\"\nlead = \"J\"\n",
        )
        .unwrap();
        let keys = Config::read(path.clone())
            .unwrap()
            .driver_keys(KeyDriver::Tmux)
            .unwrap();
        assert_eq!(chord(&keys.popup).as_deref(), Some("C-s"));
        assert_eq!(chord(&keys.pane).as_deref(), Some("F5"));
        assert_eq!(chord(&keys.back).as_deref(), Some("b"));
        assert_eq!(chord(&keys.lead).as_deref(), Some("J"));
        for body in [
            "[tmux]\npopup = \"\"\n",
            "[tmux]\npopup = \"SS\"\n",
            "[tmux]\npopup = \";\"\n",
            "[tmux]\npopup = \"'\"\n",
            "[tmux]\npopup = \"#\"\n",
            "[tmux]\npane = \"F13\"\n",
            "[tmux]\npane = \"C-\"\n",
            "[tmux]\npane = \"C-ab\"\n",
            "[tmux]\npane = \"S\"\n",
            "[tmux]\nback = \"B\"\n",
            "[tmux]\nlead = \"S\"\n",
            "[tmux]\nback = \"J\"\nlead = \"J\"\n",
            "[tmux]\nlead = \"#\"\n",
            "[tmux]\nhotkey = \"S\"\n",
            "tmux = \"S\"\n",
            "[tmux]\npopup = 1\n",
        ] {
            fs::write(&path, body).unwrap();
            let error = Config::read(path.clone())
                .and_then(|config| config.driver_keys(KeyDriver::Tmux))
                .unwrap_err();
            assert_eq!(error.code, "SQUAD_CONFIG_INVALID", "{body}");
        }
    }

    #[test]
    fn driver_key_settings_extend_the_existing_slots_and_distinguish_key_tables() {
        let (_scratch, path) = temp("driver-keys");
        fs::write(
            &path,
            r#"
[tmux]
popup = "G"
popup_action = "split"
back = "G"
back_prefix = false
back_action = "go-to-board"
lead = "M-l"
lead_prefix = false
lead_action = "command"
lead_command = ["notice", "literal $argument"]

[herdr]
back = "M-g"
back_prefix = false

[hosted]
back = "C-b"
"#,
        )
        .unwrap();
        let config = Config::read(path.clone()).unwrap();
        let tmux = config.driver_keys(KeyDriver::Tmux).unwrap();
        assert_eq!(
            tmux.popup.unwrap(),
            DriverKey {
                key: "G".into(),
                prefix: true,
                action: KeyAction::Split
            }
        );
        assert_eq!(
            tmux.back.unwrap(),
            DriverKey {
                key: "G".into(),
                prefix: false,
                action: KeyAction::GoToBoard
            }
        );
        assert_eq!(
            tmux.lead.unwrap().action,
            KeyAction::Command(vec!["notice".into(), "literal $argument".into()])
        );
        assert_eq!(
            config.driver_keys(KeyDriver::Herdr).unwrap().back.unwrap(),
            DriverKey {
                key: "M-g".into(),
                prefix: false,
                action: KeyAction::GoToBoard
            }
        );
        assert_eq!(
            config.driver_keys(KeyDriver::Hosted).unwrap().back.unwrap(),
            DriverKey {
                key: "C-b".into(),
                prefix: false,
                action: KeyAction::GoToBoard
            }
        );

        for (driver, config) in [
            (KeyDriver::Tmux, "[tmux]\nback_prefix = \"false\"\n"),
            (KeyDriver::Tmux, "[tmux]\nback_action = \"command\"\n"),
            (KeyDriver::Herdr, "[herdr]\nback_command = [\"notice\"]\n"),
            (KeyDriver::Hosted, "[hosted]\nback_prefix = true\n"),
        ] {
            fs::write(&path, config).unwrap();
            assert_eq!(
                Config::read(path.clone())
                    .unwrap()
                    .driver_keys(driver)
                    .unwrap_err()
                    .code,
                "SQUAD_CONFIG_INVALID",
                "{config}"
            );
        }
    }

    #[test]
    fn bind_overrides_the_host_preset_and_rejects_bad_actions_at_load() {
        let (_scratch, path) = temp("bind");
        fs::write(
            &path,
            "[bind]\nenter = \"open {pr_link}\"\nf5 = \"refresh\"\n",
        )
        .unwrap();
        let config = Config::read(path.clone()).unwrap();
        for tmux in [true, false] {
            let bindings = config.bindings(tmux, &[]).unwrap();
            assert_eq!(bindings["enter"].verb, crate::action::Verb::Open);
            assert_eq!(bindings["f5"].verb, crate::action::Verb::Refresh);
            assert_eq!(bindings["y"].verb, crate::action::Verb::Copy, "preset kept");
        }
        fs::write(&path, "").unwrap();
        let config = Config::read(path.clone()).unwrap();
        for tmux in [true, false] {
            assert!(!config.bindings(tmux, &[]).unwrap().contains_key("f5"));
            assert_eq!(
                config.bindings(tmux, &[]).unwrap()["ctrl-r"].verb,
                crate::action::Verb::Refresh
            );
        }
        fs::write(&path, "[bind]\nf5 = \"copy\"\n").unwrap();
        let rebound = Config::read(path.clone()).unwrap();
        for tmux in [true, false] {
            assert_eq!(
                rebound.bindings(tmux, &[]).unwrap()["f5"].verb,
                crate::action::Verb::Copy
            );
        }
        assert_eq!(
            config.bindings(false, &[]).unwrap()["double-click"].verb,
            crate::action::Verb::Menu
        );
        // `unbound` removes a preset key for every reader of `[bind]`, and leaves the rest.
        fs::write(&path, "[bind]\ny = \"unbound\"\nf5 = \"unbound\"\n").unwrap();
        let unbound = Config::read(path.clone()).unwrap();
        for tmux in [true, false] {
            let bindings = unbound.bindings(tmux, &[]).unwrap();
            assert!(!bindings.contains_key("y") && !bindings.contains_key("f5"));
            assert_eq!(bindings["ctrl-r"].verb, crate::action::Verb::Refresh);
            let tab = unbound.bindings_for_tab("squad", tmux, &[]).unwrap();
            assert!(!tab.contains_key("y"));
        }
        for body in [
            "[bind]\nhold = \"refresh\"\n",
            "[bind]\no = \"launch\"\n",
            "[bind]\no = \"run ./script {name}\"\n",
            "[bind]\no = \"open {pr link}\"\n",
            "[bind]\no = 1\n",
            "bind = \"o\"\n",
        ] {
            fs::write(&path, body).unwrap();
            let error = Config::read(path.clone())
                .and_then(|config| config.bindings(true, &[]))
                .unwrap_err();
            assert_eq!(error.code, "SQUAD_CONFIG_INVALID", "{body}");
        }
    }

    #[test]
    fn host_tables_in_bind_parse_apart_from_the_flat_table_with_located_errors() {
        let (_scratch, path) = temp("bind-hosts");
        fs::write(
            &path,
            "[bind]\nf5 = \"copy\"\n\n[bind.tmux]\nenter = \"run tmux switch-client -t {pane}\"\n\n\
             [bind.herdr]\nenter = \"run herdr pane focus {pane}\"\nb = \"refresh\"\n",
        )
        .unwrap();
        let config = Config::read(path.clone()).unwrap();
        let flat = config.configured_bindings().unwrap();
        assert_eq!(
            flat.keys().collect::<Vec<_>>(),
            ["f5"],
            "tables are not flat entries"
        );
        assert_eq!(
            config.bindings(true, &[]).unwrap()["f5"].verb,
            crate::action::Verb::Copy
        );
        assert_eq!(
            config.bindings(true, &[]).unwrap()["enter"].verb,
            crate::action::Verb::Jump,
            "a host table never changes the preset"
        );
        let hosts = config.host_bindings().unwrap();
        assert_eq!(hosts.keys().collect::<Vec<_>>(), ["herdr", "tmux"]);
        assert_eq!(hosts["tmux"]["enter"].verb, crate::action::Verb::Run);
        assert_eq!(hosts["herdr"]["b"].verb, crate::action::Verb::Refresh);
        for (body, expected) in [
            (
                "[bind.tmux]\nenter = 1\n",
                "`bind.tmux.enter` must be an action string",
            ),
            (
                "[bind.tmux]\nnope = \"jump\"\n",
                "`bind.tmux.nope` is not a bindable key or mouse event",
            ),
            ("[bind.tmux]\nenter = \"launch\"\n", "`bind.tmux.enter`"),
            (
                "[bind.tmux]\nenter = \"run ./x {pane}\"\n",
                "`bind.tmux.enter`",
            ),
            (
                "[bind.tmux.deeper]\nenter = \"jump\"\n",
                "`bind.tmux.deeper` is not a bindable key or mouse event",
            ),
            (
                "[bind.\"Tmux X\"]\nenter = \"jump\"\n",
                "`bind.Tmux X` is not a host name",
            ),
            (
                "[bind.\"9x\"]\nenter = \"jump\"\n",
                "`bind.9x` is not a host name",
            ),
        ] {
            fs::write(&path, body).unwrap();
            let error = Config::read(path.clone())
                .and_then(|config| config.host_bindings())
                .unwrap_err();
            assert_eq!(error.code, "SQUAD_CONFIG_INVALID", "{body}");
            assert!(
                error.message.contains(expected),
                "{body}: {}",
                error.message
            );
        }
        // A scalar `bind` and a bad flat entry still fail where they always did.
        for body in ["bind = \"o\"\n", "[bind]\no = 1\n"] {
            fs::write(&path, body).unwrap();
            let config = Config::read(path.clone()).unwrap();
            assert!(config.configured_bindings().is_err(), "{body}");
        }
    }

    #[test]
    fn configured_group_toggle_preserves_overrides_and_rejects_duplicate_or_unknown_panes() {
        let (_scratch, path) = temp("toggle-group");
        let panes = [Pane::Detail, Pane::Replies];
        for line in ["toggle detail replies", "toggle notes"] {
            fs::write(&path, format!("[bind]\nd = \"{line}\"\n")).unwrap();
            let config = Config::read(path.clone()).unwrap();
            for tmux in [false, true] {
                assert_eq!(config.bindings(tmux, &panes).unwrap()["d"].text, line);
            }
        }
        for line in [
            "toggle",
            "toggle detail detail",
            "toggle detail unknown",
            "toggle {pane}",
        ] {
            fs::write(&path, format!("[bind]\nd = \"{line}\"\n")).unwrap();
            let error = Config::read(path.clone())
                .unwrap()
                .bindings(true, &panes)
                .unwrap_err();
            assert_eq!(error.code, "SQUAD_CONFIG_INVALID");
            assert!(error.message.contains("bind.d"));
        }
    }

    #[test]
    fn the_board_theme_layers_the_squad_over_the_global_one() {
        use tmt_cli_style::{Base, Role};
        let (_scratch, path) = temp("theme");
        fs::write(
            &path,
            "[squad.product.theme]\nwaiting = \"#010203\"\n[squad.bad.theme]\nwaiting = \"orange\"\n\
             [squad.odd]\ntheme = \"mono\"\n",
        )
        .unwrap();
        let mut config = Config::read(path.clone()).unwrap();
        config.global_theme(&serde_json::json!({
            "resolved": {"theme": {"base": "mono", "accent": "blue"}},
            "themeError": null
        }));
        let (theme, notice) = config.theme("product").unwrap();
        assert_eq!((theme.base, notice), (Base::Mono, None));
        let (other, _) = config.theme("other").unwrap();
        assert_ne!(
            theme.style(Role::Waiting, tmt_cli_style::Depth::TrueColor),
            other.style(Role::Waiting, tmt_cli_style::Depth::TrueColor),
            "the squad's override applies to its own board only"
        );
        let error = |config: &Config, squad| config.theme(squad).unwrap_err().to_string();
        assert!(
            error(&config, "bad").contains("`squad.bad.theme.waiting`"),
            "{}",
            error(&config, "bad")
        );
        assert!(error(&config, "odd").contains("`squad.odd.theme` must be a table"));

        // A broken global theme is TMT's config, not this file's: the board
        // draws with the default theme and says why.
        config.global_theme(&serde_json::json!({
            "resolved": {"theme": {}},
            "themeError": {"key": "theme.base", "message": "unknown base dark."}
        }));
        let (theme, notice) = config.theme("product").unwrap();
        assert_eq!(theme.base, Base::Auto);
        assert_eq!(
            notice.as_deref(),
            Some("theme.base unknown base dark; the board ignores the invalid CLI theme")
        );
        // The same when only the theme's meaning is wrong and core reported
        // no themeError: the global layer fails, the squad's still applies.
        config.global_theme(&serde_json::json!({
            "resolved": {"theme": {"base": "dark"}},
            "themeError": null
        }));
        let (fallback, notice) = config.theme("product").unwrap();
        assert_eq!(fallback.base, Base::Auto);
        assert_eq!(
            fallback.style(Role::Waiting, tmt_cli_style::Depth::TrueColor),
            theme.style(Role::Waiting, tmt_cli_style::Depth::TrueColor),
            "the squad's override survives a bad global theme"
        );
        assert!(
            notice
                .as_deref()
                .is_some_and(|notice| notice.starts_with("`theme.base`")
                    && notice.ends_with("; the board ignores the invalid CLI theme")),
            "{notice:?}"
        );
        // A bad squad theme stays this file's error under either global one.
        assert!(error(&config, "bad").contains("`squad.bad.theme.waiting`"));
    }

    #[test]
    fn columns_and_state_colors_default_by_layout_and_override_strictly() {
        let (_scratch, path) = temp("board");
        fs::write(
            &path,
            "[squad.product.columns]\nshow = [\"member\", \"state\", \"note\"]\nnote = { title = \"WHY\", width = 30 }\n\
             [squad.product.states]\nblocked = { color = \"red\" }\nparked = { color = \"dim\" }\n",
        )
        .unwrap();
        let config = Config::read(path.clone()).unwrap();
        let defaults = config.rows("other").unwrap().columns;
        assert_eq!(
            defaults
                .iter()
                .map(|c| c.field.as_str())
                .collect::<Vec<_>>(),
            [
                "member", "state", "task", "pr", "model", "tok_1", "tok_2", "tok_3"
            ]
        );
        let columns = config.rows("product").unwrap().columns;
        assert_eq!(
            (columns[2].field.as_str(), columns[2].title.as_str()),
            ("note", "WHY")
        );
        assert_eq!(
            (columns[2].width, columns[2].grow),
            (Some(tmt_cli_style::grid::Basis::Cells(30)), 0)
        );
        assert_eq!(columns[0].title, "MEMBER");
        let states = config.states("product", Layout::Crew).unwrap();
        assert_eq!(states.color(Some("blocked")).unwrap(), "red");
        assert_eq!(states.color(Some("parked")).unwrap(), "dim");
        assert_eq!(
            states.color(Some("working")).unwrap(),
            "working",
            "layout defaults remain"
        );
        assert!(
            config
                .states("other", Layout::Minimal)
                .unwrap()
                .color(Some("working"))
                .is_none()
        );
        for body in [
            "[squad.x.columns]\nshow = []\n",
            "[squad.x.columns]\nshow = [\"Bad\"]\n",
            "[squad.x.columns]\ntask = { width = 5 }\nshow = [\"member\"]\n",
            "[squad.x.columns]\nmember = { width = 0 }\n",
            "[squad.x.columns]\nmember = { align = \"left\" }\n",
            "[squad.x.states]\nworking = { color = \"teal\" }\n",
            "[squad.x.states]\nworking = { sort = 1000 }\n",
            "[squad.x.states]\nworking = { sort = \"first\" }\n",
            "[squad.x.states]\nworking = { order = 1 }\n",
        ] {
            fs::write(&path, body).unwrap();
            let config = Config::read(path.clone()).unwrap();
            let code = config
                .rows("x")
                .and_then(|_| config.states("x", Layout::Crew))
                .err()
                .map(|error| error.code);
            assert_eq!(code.as_deref(), Some("SQUAD_CONFIG_INVALID"), "{body}");
        }
    }

    #[test]
    fn refresh_preserves_accepted_numbers_units_and_off() {
        for (text, seconds) in [
            ("1s", Some(1)),
            ("+5s", Some(5)),
            ("005s", Some(5)),
            ("5m", Some(300)),
            ("+5m", Some(300)),
            ("60m", Some(3600)),
            ("3600s", Some(3600)),
            ("off", None),
        ] {
            assert_eq!(
                refresh(&value(text), "board.refresh").unwrap(),
                seconds.map(Duration::from_secs),
                "{text}"
            );
        }
    }

    #[test]
    fn refresh_non_ascii_duration_reports_the_setting_without_panicking() {
        // Multi-byte suffixes reproduce the old byte-index split panic.
        for place in ["board.refresh", "squad.x.board.refresh"] {
            for text in ["5分", "5秒"] {
                let error = refresh(&value(text), place).unwrap_err();
                assert_eq!(error.code, "SQUAD_CONFIG_INVALID");
                assert!(error.message.contains(place), "{error}");
            }
        }
    }

    #[test]
    fn terminal_scrollback_defaults_to_ten_thousand_lines_and_refuses_bad_values() {
        let (_scratch, path) = temp("scrollback");
        let read = |body: &str| {
            fs::write(&path, body).unwrap();
            Config::read(path.clone()).unwrap().terminal_scrollback()
        };
        assert_eq!(read(""), Ok((10_000, "default:10000".into())));
        assert_eq!(read("[terminal]\n"), Ok((10_000, "default:10000".into())));
        for (lines, value) in [("0", 0), ("2500", 2500), ("100000", 100_000)] {
            assert_eq!(
                read(&format!("[terminal]\nscrollback = {lines}\n")),
                Ok((value, "terminal.scrollback".into()))
            );
        }
        for bad in ["-1", "100001", "\"10000\"", "1.5"] {
            let error = read(&format!("[terminal]\nscrollback = {bad}\n")).unwrap_err();
            assert!(
                error.message.contains("from 0 to 100000"),
                "{bad}: {error:?}"
            );
        }
        let error = read("[terminal]\nhistory = 5\n").unwrap_err();
        assert!(
            error
                .message
                .contains("`terminal.history` is not a terminal setting")
        );
        assert!(read("terminal = 5\n").is_err());
    }

    #[test]
    fn refresh_is_per_squad_then_global_then_five_seconds() {
        let (_scratch, path) = temp("refresh");
        let read = |body: &str| {
            fs::write(&path, body).unwrap();
            Config::read(path.clone()).unwrap()
        };
        let secs = |seconds| Ok(Some(Duration::from_secs(seconds)));
        assert_eq!(read("").refresh("x"), secs(5));
        let config = read("[board]\nrefresh = \"2m\"\n[squad.x.board]\nrefresh = \"2s\"\n");
        assert_eq!(config.refresh("x"), secs(2));
        assert_eq!(config.refresh("y"), secs(120), "the global value");
        assert_eq!(read("[board]\nrefresh = \"off\"\n").refresh("x"), Ok(None));
        assert_eq!(
            read("[board]\nrefresh = \"60m\"\n").refresh("x"),
            secs(3600)
        );
        assert_eq!(
            read("[squad.x]\nlayout = \"crew\"\n[squad.x.board]\nrefresh = \"1s\"\n")
                .board("x")
                .map(|board| board.panes),
            Ok(vec![Pane::Rows, Pane::Notes]),
            "refresh is a board setting beside the panes"
        );
        for body in [
            "[board]\nrefresh = \"0s\"\n",
            "[board]\nrefresh = \"61m\"\n",
            "[board]\nrefresh = 5\n",
            "[board]\nrefresh = \"5\"\n",
            "[board]\nrefresh = \"5h\"\n",
            "[board]\nrefresh = \"1h\"\n",
            "[board]\nrefresh = \"fast\"\n",
            "[board]\npanes = [\"rows\"]\n",
            "board = 5\n",
            "[squad.x.board]\nrefresh = \"500ms\"\n",
        ] {
            fs::write(&path, body).unwrap();
            let code = Config::read(path.clone())
                .and_then(|config| config.refresh("x"))
                .err()
                .map(|error| error.code);
            assert_eq!(code.as_deref(), Some("SQUAD_CONFIG_INVALID"), "{body}");
        }
    }

    #[test]
    fn members_are_default_and_workflow_presets_keep_their_overrides() {
        let (_scratch, path) = temp("team");
        let read = |body: &str| {
            fs::write(&path, body).unwrap();
            Config::read(path.clone()).unwrap()
        };
        let default = read("");
        assert_eq!(default.layout("x").unwrap(), Layout::Team);
        let previous_rows = crate::rows::Rows::preset();
        for layout in ["crew", "pr-queue", "minimal"] {
            let config = read(&format!("[squad.x]\nlayout = \"{layout}\"\n"));
            if layout == "crew" {
                assert_eq!(config.rows("x").unwrap().columns.len(), 8);
            } else {
                assert_eq!(config.rows("x").unwrap(), previous_rows);
            }
            assert!(config.providers("x").unwrap().is_empty());
            assert_eq!(config.reminders("x").unwrap(), Reminders::default());
        }
        for layout in [Layout::Crew, Layout::PrQueue, Layout::Minimal] {
            let expected = Board::factory(crate::view::ViewName::Members);
            for body in ["[squad.x.board]\n", "[squad.x.board]\nrefresh = \"10s\"\n"] {
                assert_eq!(
                    read(&format!(
                        "[squad.x]\nlayout = {:?}\n{body}",
                        layout.as_str()
                    ))
                    .board("x")
                    .unwrap(),
                    expected
                );
            }
        }
        let config = read("[squad.x]\nlayout = \"team\"\n");
        let layout = config.layout("x").unwrap();
        assert_eq!(layout, Layout::Team);
        assert_eq!(layout.states(), Layout::Crew.states());
        assert_eq!(
            config.states("x", layout).unwrap(),
            default.states("x", Layout::Crew).unwrap()
        );
        assert!(layout.pending_first());
        let rows = config.rows("x").unwrap();
        assert_eq!(
            rows.fields(),
            [
                "member", "state", "task", "pr", "model", "tok_1", "tok_2", "tok_3", "pending"
            ]
        );
        assert_eq!(rows.columns[4].from.as_ref().unwrap().path, "session.model");
        assert!(
            !rows.reads_metadata(),
            "model uses the existing presence projection"
        );
        assert_eq!(rows.lines[1][2].field.as_deref(), Some("pending"));
        assert_eq!(rows.lines[1][2].span, 6);
        assert_eq!(rows.lines[1][2].token, Some(tmt_cli_style::Role::Waiting));
        assert_eq!(config.providers("x").unwrap()[0].name, "pr");
        assert_eq!(
            config.providers("x").unwrap()[0].every(),
            Duration::from_secs(60)
        );
        assert_eq!(
            config.reminders("x").unwrap(),
            Reminders {
                enabled: true,
                ..Reminders::default()
            }
        );
        let preset = config.board("x").unwrap();
        assert!(preset.members);
        assert_eq!(preset.panes, [Pane::Rows, Pane::Notes]);
        assert_eq!(
            preset.split,
            crate::split::read(
                crate::view::ViewName::Members
                    .settings()
                    .get("layout")
                    .unwrap(),
                "team"
            )
            .unwrap()
        );
        let refresh = read("[squad.x]\nlayout = \"team\"\n[squad.x.board]\nrefresh = \"10s\"\n");
        assert_eq!(refresh.board("x").unwrap(), preset);
        for setting in ["direction = \"left-right\"", "sizes = [50, 50]"] {
            let partial = read(&format!(
                "[squad.x]\nlayout = \"team\"\n[squad.x.board]\n{setting}\n"
            ));
            let error = partial.board("x").unwrap_err();
            assert_eq!(error.code, "SQUAD_CONFIG_INVALID");
            assert!(error.message.contains("squad.x.board"));
            assert!(
                error
                    .message
                    .contains("partially override the resolved arrangement")
            );
        }
        let added = read(
            "[squad.x]\nlayout = \"team\"\n[squad.x.fields.ci]\nrun = [\"echo\", \"ready\"]\n",
        );
        let added_providers = added.providers("x").unwrap();
        let names: std::collections::BTreeSet<_> = added_providers
            .iter()
            .map(|provider| provider.name.as_str())
            .collect();
        assert_eq!(names, std::collections::BTreeSet::from(["ci", "pr"]));
        let overrides = read(
            r#"
[squad.x]
layout = "team"
[squad.x.rows]
columns = [{ name = "member" }, { name = "pr", from = "fields.pr" }]
[squad.x.fields.pr]
run = ["echo", "custom"]
every = "2m"
[squad.x.reminders]
enabled = false
[squad.x.board]
panes = ["rows", "notes"]
"#,
        );
        assert_eq!(overrides.rows("x").unwrap().fields(), ["member", "pr"]);
        assert_eq!(
            overrides.providers("x").unwrap()[0].every(),
            Duration::from_secs(120)
        );
        assert!(!overrides.reminders("x").unwrap().enabled);
        assert_eq!(
            overrides.board("x").unwrap().panes,
            [Pane::Rows, Pane::Notes]
        );
        let tabs = read("[squad.x]\nlayout = \"team\"\n[squad.x.board]\nmode = \"tabs\"\n");
        assert_eq!(tabs.board("x").unwrap().mode, BoardMode::Tabs);
        let legacy = read("[squad.x]\nlayout = \"team\"\n[squad.x.columns]\nshow = [\"member\"]\n");
        assert_eq!(legacy.rows("x").unwrap().fields(), ["member"]);
        let invalid = read("[squad.x]\nlayout = \"team\"\nreminders = false\n");
        assert_eq!(
            invalid.reminders("x").unwrap_err().code,
            "SQUAD_CONFIG_INVALID"
        );
    }

    #[test]
    fn board_presets_overrides_and_validation() {
        let (_scratch, path) = temp("panes");
        let read = |body: &str| {
            fs::write(&path, body).unwrap();
            Config::read(path.clone()).unwrap()
        };
        let crew =
            read("[squad.x]\nlayout = \"crew\"\n[squad.x.board]\npanes=[\"rows\",\"notes\"]\nsizes=[60,40]\n")
                .board("x")
                .unwrap();
        assert_eq!(
            crew.split,
            Split::simple(Direction::LeftRight, &[Pane::Rows, Pane::Notes], &[60, 40])
        );
        let queue = read(
            "[squad.x]\nlayout = \"pr-queue\"\n[squad.x.board]\npanes=[\"rows\",\"detail\"]\nsizes=[70,30]\n",
        )
        .board("x")
        .unwrap();
        assert_eq!(
            queue.split,
            Split::simple(Direction::TopBottom, &[Pane::Rows, Pane::Detail], &[70, 30])
        );
        assert_eq!(
            read("[squad.x]\nlayout = \"minimal\"\n[squad.x.board]\npanes=[\"rows\"]\n")
                .board("x")
                .unwrap()
                .panes,
            [Pane::Rows]
        );

        let custom = read("[squad.x.board]\ndirection = \"top-bottom\"\npanes = [\"detail\", \"rows\", \"replies\"]\n")
            .board("x")
            .unwrap();
        assert_eq!(custom.panes, [Pane::Detail, Pane::Rows, Pane::Replies]);
        assert_eq!(
            custom.split,
            Split::simple(
                Direction::TopBottom,
                &[Pane::Detail, Pane::Rows, Pane::Replies],
                &[33, 33, 34]
            ),
            "unsized panes share the space"
        );
        // The handbook's nested layout: rows beside detail over notes.
        let nested = read(
            "[squad.x.board]\nlayout = { direction = \"left-right\", sizes = [60, 40], panes = [\n  \"rows\",\n  { direction = \"top-bottom\", sizes = [40, 60], panes = [\"detail\", \"notes\"] },\n] }\n",
        )
        .board("x")
        .unwrap();
        assert_eq!(nested.panes, [Pane::Rows, Pane::Detail, Pane::Notes]);
        assert_eq!(
            nested.split,
            Split::Group {
                direction: Direction::LeftRight,
                children: vec![
                    (crate::split::Size::Percent(60), Split::Pane(Pane::Rows)),
                    (
                        crate::split::Size::Percent(40),
                        Split::simple(
                            Direction::TopBottom,
                            &[Pane::Detail, Pane::Notes],
                            &[40, 60]
                        )
                    ),
                ],
            }
        );
        let tabs = read("[squad.x.board]\nmode = \"tabs\"\npanes = [\"rows\", \"detail\"]\n")
            .board("x")
            .unwrap();
        assert_eq!(
            tabs.panes,
            [Pane::Rows, Pane::Detail, Pane::Notes],
            "notes always get a tab"
        );

        for body in [
            "[squad.x.board]\nmode = \"grid\"\n",
            "[squad.x.board]\ndirection = \"diagonal\"\n",
            "[squad.x.board]\npanes = [\"notes\"]\n",
            "[squad.x.board]\npanes = [\"rows\", \"rows\"]\n",
            "[squad.x.board]\npanes = [\"rows\", \"chat\"]\n",
            "[squad.x.board]\nsizes = [50, 40]\n",
            "[squad.x.board]\nsizes = [95, 5]\n",
            "[squad.x.board]\nsizes = [100]\n",
            "[squad.x.board]\nmode = \"tabs\"\nsizes = [60, 40]\n",
            "[squad.x.board]\ncolumns = 2\n",
            "[squad.x.board]\ndirection = \"left-right\"\nlayout = { direction = \"left-right\", panes = [\"rows\"] }\n",
            "[squad.x.board]\nmode = \"tabs\"\nlayout = { direction = \"left-right\", panes = [\"rows\"] }\n",
        ] {
            let code = read(body).board("x").err().map(|error| error.code);
            assert_eq!(code.as_deref(), Some("SQUAD_CONFIG_INVALID"), "{body}");
        }
    }

    #[test]
    fn state_sort_overrides_reorder_known_and_new_states() {
        let (_scratch, path) = temp("order");
        fs::write(
            &path,
            "[squad.x.states]\nblocked = { color = \"amber\", sort = 0 }\nparked = { sort = 3 }\n",
        )
        .unwrap();
        let states = Config::read(path.clone())
            .unwrap()
            .states("x", Layout::Crew)
            .unwrap();
        let mut names = [
            "working", "idle", "blocked", "review", "testing", "hold", "parked",
        ];
        names.sort_by_key(|state| (states.rank(Some(state)), *state));
        assert_eq!(
            names,
            [
                "blocked", "working", "idle", "parked", "review", "testing", "hold"
            ]
        );
        assert!(states.rank(Some("blocked")) < states.rank(Some("working")));
        assert!(states.rank(Some("unknown")) > states.rank(Some("hold")));
    }

    #[test]
    fn notes_render_defaults_to_markdown_and_accepts_plain() {
        let (_scratch, path) = temp("notes");
        let read = |body: &str| {
            fs::write(&path, body).unwrap();
            Config::read(path.clone()).unwrap().notes_render("x")
        };
        assert_eq!(read("").unwrap(), NotesRender::Markdown);
        assert_eq!(
            read("[squad.x.notes]\nrender = \"plain\"\n").unwrap(),
            NotesRender::Plain
        );
        for body in [
            "[squad.x.notes]\nrender = \"html\"\n",
            "[squad.x.notes]\nwrap = false\n",
            "[squad.x]\nnotes = \"plain\"\n",
        ] {
            assert_eq!(
                read(body).err().map(|e| e.code).as_deref(),
                Some("SQUAD_CONFIG_INVALID"),
                "{body}"
            );
        }
    }

    #[test]
    fn saving_the_tab_order_keeps_the_rest_of_the_file_and_reads_back() {
        let (_scratch, path) = temp("tab-order");
        let original = "# my board\n[tabs] # arranged by hand\nhide = [\"quiet\"]\n\n[bind]\no = \"open {pr_link}\"\n";
        fs::write(&path, original).unwrap();
        let mut config = Config::read(path.clone()).unwrap();
        let keys: Vec<String> = [crate::board::ALL, "product", "leads", crate::board::LEADS]
            .map(String::from)
            .to_vec();
        config.set_tab_order(&keys).unwrap();
        let written = fs::read_to_string(&path).unwrap();
        assert_eq!(
            written,
            "# my board\n[tabs] # arranged by hand\nhide = [\"quiet\"]\norder = [\"all\", \"product\", \"squad:leads\", \"leads\"]\n\n[bind]\no = \"open {pr_link}\"\n"
        );
        assert_eq!(
            Config::read(path.clone())
                .and_then(|config| config.tabs())
                .unwrap()
                .order,
            keys
        );

        // A file with no [tabs] gains one; an edit made meanwhile is kept.
        fs::write(&path, "me = \"Ben\"\n").unwrap();
        let mut config = Config::read(path.clone()).unwrap();
        fs::write(&path, "me = \"Ben\"\n# edited meanwhile\n").unwrap();
        assert_eq!(
            config.set_tab_order(&keys).unwrap_err().code,
            "SQUAD_CONFIG_CHANGED"
        );
        assert!(
            fs::read_to_string(&path)
                .unwrap()
                .contains("edited meanwhile")
        );
        let mut config = Config::read(path.clone()).unwrap();
        config.set_tab_order(&keys[..1]).unwrap();
        let written = fs::read_to_string(&path).unwrap();
        // The file's trailing comment stays last, after the new table.
        assert_eq!(
            written,
            "me = \"Ben\"\n\n[tabs]\norder = [\"all\"]\n# edited meanwhile\n"
        );
        fs::write(&path, "tabs = { order = [] }\n").unwrap();
        let mut config = Config::read(path.clone()).unwrap();
        assert_eq!(
            config.set_tab_order(&keys).unwrap_err().code,
            "SQUAD_CONFIG_INVALID"
        );
    }

    #[test]
    fn tabs_read_order_hide_colors_and_the_leads_bindings() {
        let (_scratch, path) = temp("tabs");
        let read = |body: &str| {
            fs::write(&path, body).unwrap();
            Config::read(path.clone()).and_then(|config| config.tabs())
        };
        assert_eq!(read("").unwrap(), Tabs::default());
        let tabs = read(
            "[tabs]\norder = [\"leads\", \"infra\", \"squad:leads\", \"all\"]\nhide = [\"quiet\"]\npin = [\"all\"]\n\
             [tabs.colors]\nblocked = \"magenta\"\n[tabs.leads.bind]\nenter = \"run herdr agent focus {pane}\"\n",
        )
        .unwrap();
        // `squad:leads` is the squad named leads, not the built-in tab.
        assert_eq!(tabs.order, ["@leads", "infra", "leads", "@all"]);
        assert_eq!(tabs.hide, ["quiet"]);
        assert_eq!(tabs.pin, ["@all"]);
        assert_eq!(
            tabs.colors,
            TabColors {
                waiting: "waiting".into(),
                blocked: "magenta".into()
            }
        );
        assert_eq!(tabs.leads["enter"].verb, crate::action::Verb::Run);
        for body in [
            "tabs = 1\n",
            "[tabs]\nsort = []\n",
            "[tabs]\norder = \"leads\"\n",
            "[tabs]\norder = [1]\n",
            "[tabs]\norder = [\"Infra\"]\n",
            "[tabs]\norder = [\"everyone\", \"squad:x y\"]\n",
            "[tabs.all]\nbind = 1\n",
            "[tabs]\nhide = [\"infra\", \"infra\"]\n",
            "[tabs]\npin = \"infra\"\n",
            "[tabs.colors]\nwaiting = \"pink\"\n",
            "[tabs.colors]\nnormal = \"dim\"\n",
            "[tabs]\ncolors = \"amber\"\n",
            "[tabs.leads]\nrows = 1\n",
            "[tabs.leads.bind]\nenter = \"launch\"\n",
        ] {
            assert_eq!(
                read(body).err().map(|e| e.code).as_deref(),
                Some("SQUAD_CONFIG_INVALID"),
                "{body}"
            );
        }
    }
    #[test]
    fn home_defaults_respect_explicit_empty_order_pin_and_hide() {
        let (_scratch, path) = temp("home-defaults");
        let squads = ["product".into(), "infra".into()];
        for (body, expected, pinned) in [
            ("", vec!["@all", "@leads", "product", "infra"], 1),
            (
                "[tabs]\nhide = [\"all\"]",
                vec!["@leads", "product", "infra"],
                0,
            ),
            (
                "[tabs]\norder = []",
                vec!["product", "infra", "@leads", "@all"],
                0,
            ),
            (
                "[tabs]\npin = []",
                vec!["product", "infra", "@leads", "@all"],
                0,
            ),
            (
                "[tabs]\norder = [\"infra\", \"all\"]",
                vec!["infra", "@all", "product", "@leads"],
                0,
            ),
            (
                "[tabs]\npin = [\"infra\"]",
                vec!["infra", "product", "@leads", "@all"],
                1,
            ),
        ] {
            fs::write(&path, body).unwrap();
            let config = Config::read(path.clone()).unwrap();
            assert_eq!(
                crate::tabs::arrange(&squads, &config.tabs().unwrap()),
                (expected.into_iter().map(String::from).collect(), pinned),
                "{body}"
            );
            assert_eq!(
                fs::read_to_string(&path).unwrap(),
                body,
                "reading never writes"
            );
        }
    }

    #[test]
    fn user_tabs_validate_eagerly_and_keep_distinct_squad_keys() {
        let (_scratch, path) = temp("user-tabs");
        let body = r#"[tabs]
order = ["tab:needs-me", "needs-me", "all"]
pin = ["tab:needs-me"]
hide = ["tab:quiet"]
[tabs.needs-me]
filter = "pending or waiting_on_you"
sort = ["squad", "-name"]
[tabs.needs-me.bind]
enter = "jump"
[[tabs.needs-me.section]]
title = "Blocked"
filter = "state = blocked"
[tabs.needs-me.section.bind]
o = "tab"
[tabs.quiet]
filter = "not pending"
"#;
        fs::write(&path, body).unwrap();
        let mut config = Config::read(path.clone()).unwrap();
        let tabs = config.tabs().unwrap();
        assert_eq!(tabs.user[0].name, "needs-me");
        assert_eq!(
            tabs.user[0].sections[0].bind["o"].verb,
            crate::action::Verb::Tab
        );
        let (keys, pinned) = crate::tabs::arrange(&["needs-me".into()], &tabs);
        assert_eq!(keys, ["@tab:needs-me", "needs-me", "@all", "@leads"]);
        assert_eq!(pinned, 1);
        config.set_tab_order(&keys).unwrap();
        assert_eq!(
            Config::read(path.clone()).unwrap().tabs().unwrap().order,
            keys
        );
        for (body, place) in [
            (
                "[tabs.hidden]\nfilter = 'pending and'",
                "tabs.hidden.filter",
            ),
            ("[tabs.hidden]\nsort = [1]", "tabs.hidden.sort"),
            ("[tabs.hidden]\nrows = {}", "tabs.hidden.rows"),
            ("[tabs.hidden.bind]\nx = 'launch'", "tabs.hidden.bind"),
            (
                "[[tabs.hidden.section]]\ntitle = 'X'\nfilter = '('",
                "tabs.hidden.section[0].filter",
            ),
            ("[tabs]\nhide = ['tab:missing']", "tabs.hide"),
            ("[tabs.leads]\nfilter = 'pending'", "tabs.leads.filter"),
            ("[tabs.Bad]", "tabs.Bad"),
        ] {
            fs::write(&path, body).unwrap();
            let error = Config::read(path.clone()).err().unwrap();
            assert_eq!(error.code, "SQUAD_CONFIG_INVALID");
            assert!(error.message.contains(place), "{error:?}");
        }
    }

    #[test]
    fn implicit_team_preserves_simple_board_configs_and_explicit_team_is_strict() {
        let (_scratch, path) = temp("layout-resolution");
        let read = |body: &str| {
            fs::write(&path, body).unwrap();
            Config::read(path.clone()).unwrap()
        };
        let team = read("");
        assert_eq!(team.layout("x").unwrap(), Layout::Team);
        assert_eq!(
            team.board("x").unwrap(),
            Board::factory(crate::view::ViewName::Members)
        );
        for key in [
            "direction = \"top-bottom\"",
            "panes = [\"rows\", \"notes\"]",
            "sizes = [60, 40]",
        ] {
            let body = format!("[squad.x.board]\n{key}\n");
            let implicit = read(&body);
            assert_eq!(implicit.layout("x").unwrap(), Layout::Crew);
            let board = implicit.board("x").unwrap();
            assert!(board.fold_below.is_none());
            let explicit = read(&format!("[squad.x]\nlayout = \"crew\"\n{body}"));
            assert_eq!(board, explicit.board("x").unwrap());
            assert_eq!(implicit.rows("x").unwrap(), explicit.rows("x").unwrap());
            assert_eq!(
                implicit.reminders("x").unwrap(),
                explicit.reminders("x").unwrap()
            );
        }
        for key in ["direction = \"top-bottom\"", "sizes = [60, 40]"] {
            let explicit = read(&format!(
                "[squad.x]\nlayout = \"team\"\n[squad.x.board]\n{key}\n"
            ));
            assert_eq!(explicit.layout("x").unwrap(), Layout::Team);
            assert!(
                explicit
                    .board("x")
                    .unwrap_err()
                    .message
                    .contains("partially override the resolved arrangement")
            );
        }
    }

    #[test]
    fn fold_below_validates_width_panes_and_mode_with_placed_errors() {
        let (_scratch, path) = temp("fold-below");
        for (value, suffix) in [
            ("{ width = 0, panes = [] }", "width"),
            ("{ width = 1001, panes = [] }", "width"),
            ("{ width = 100.5, panes = [] }", "width"),
            ("{ panes = [] }", "width"),
            ("{ width = 100 }", "panes"),
            ("{ width = 100, panes = [\"missing\"] }", "panes[0]"),
            ("{ width = 100, panes = [\"notes\"] }", "panes[0]"),
            ("{ width = 100, panes = [\"detail\", \"detail\"] }", "panes"),
            ("{ width = 100, panes = [], extra = true }", "extra"),
        ] {
            fs::write(
                &path,
                format!("[squad.x.board]\npanes = [\"rows\", \"detail\"]\nfold_below = {value}\n"),
            )
            .unwrap();
            let error = Config::read(path.clone()).unwrap().board("x").unwrap_err();
            assert!(
                error
                    .message
                    .contains(&format!("squad.x.board.fold_below.{suffix}")),
                "{error}"
            );
        }
        fs::write(
            &path,
            "[squad.x.board]\nmode = \"tabs\"\nfold_below = { width = 100, panes = [] }\n",
        )
        .unwrap();
        assert!(
            Config::read(path.clone())
                .unwrap()
                .board("x")
                .unwrap_err()
                .message
                .contains("fold_below")
        );
        fs::write(&path, "[squad.x.board]\nview = \"team\"\nfold_below = { width = 80, panes = [\"detail\"] }\ncollapsed = [\"notes\"]\n").unwrap();
        let board = Config::read(path.clone()).unwrap().board("x").unwrap();
        assert_eq!(
            board.fold_below.unwrap(),
            FoldBelow {
                width: 80,
                panes: [Pane::Detail].into()
            }
        );
        assert_eq!(board.collapsed, [Pane::Notes].into());
    }

    #[test]
    fn collapsed_is_strict_and_validates_the_resolved_board_before_use() {
        let (_scratch, path) = temp("collapsed");
        for layout in [
            "panes = [\"rows\", \"detail\"]\n",
            "layout = { direction = \"left-right\", panes = [\"rows\", { direction = \"top-bottom\", panes = [\"detail\", \"notes\"] }] }\n",
        ] {
            fs::write(
                &path,
                format!("[squad.x.board]\n{layout}collapsed = [\"detail\"]\n"),
            )
            .unwrap();
            let board = Config::read(path.clone()).unwrap().board("x").unwrap();
            assert_eq!(
                board.collapsed,
                std::collections::BTreeSet::from([Pane::Detail])
            );
        }
        for value in [
            "3",
            "\"detail\"",
            "[1]",
            "[\"other\"]",
            "[\"detail\",\"detail\"]",
            "[\"notes\"]",
        ] {
            let bytes =
                format!("[squad.x.board]\npanes = [\"rows\",\"detail\"]\ncollapsed = {value}\n");
            fs::write(&path, &bytes).unwrap();
            let error = Config::read(path.clone()).unwrap().board("x").unwrap_err();
            assert_eq!(error.code, "SQUAD_CONFIG_INVALID");
            assert!(
                error.message.contains("squad.x.board.collapsed"),
                "{error:?}"
            );
            assert_eq!(fs::read_to_string(&path).unwrap(), bytes);
        }
        fs::write(&path, "[squad.x.board]\nmode = \"tabs\"\ncollapsed = []\n").unwrap();
        assert!(
            Config::read(path.clone())
                .unwrap()
                .board("x")
                .unwrap_err()
                .message
                .contains("squad.x.board.collapsed")
        );
        fs::write(&path, "[squad.x.board]\ncollapsed = []\n").unwrap();
        assert!(
            Config::read(path.clone())
                .unwrap()
                .board("x")
                .unwrap()
                .collapsed
                .is_empty()
        );
    }
    #[test]
    fn token_rate_defaults_and_layered_overrides_are_strict() {
        let read = |text: &str, name: &str| {
            let (_scratch, path) = temp("token-rate");
            fs::write(&path, text).unwrap();
            let config = Config::read(path.clone()).unwrap();
            config.token_rate(name)
        };
        assert!(read("", "p").unwrap().enabled);
        for layout in ["crew", "minimal", "pr-queue"] {
            assert!(
                !read(&format!("[squad.p]\nlayout='{layout}'\n"), "p")
                    .unwrap()
                    .enabled
            );
        }
        let config=read("[board.token_rate]\nenabled=false\nevery='10s'\nreduced_motion=true\n[squad.p.board.token_rate]\nenabled=true\nevery='5s'\n","p").unwrap();
        assert!(config.enabled && config.reduced_motion);
        assert_eq!(config.every, Duration::from_secs(5));
        assert_eq!(
            read("[board.token_rate]\nwindow='1m'\nevery='10s'", "p")
                .unwrap()
                .window,
            TokenWindow::MINUTE
        );
        assert_eq!(
            read("[board.token_rate]\nwindow='5m'", "p").unwrap().window,
            TokenWindow::FIVE_MINUTES
        );
        for value in ["off", "4s", "11s"] {
            assert!(read(&format!("[board.token_rate]\nevery='{value}'"), "p").is_err());
        }
        for setting in [
            "enabled=1",
            "reduced_motion='yes'",
            "window='5s'",
            "every=5",
        ] {
            assert!(read(&format!("[squad.p.board.token_rate]\n{setting}"), "p").is_err());
        }
    }
    #[test]
    fn crew_sampling_policy_publishes_hidden_windows_and_active_column_priority() {
        let (_scratch, path) = temp("crew-window-policy");
        for enabled in [false, true] {
            fs::write(
                &path,
                format!(
                    "[squad.p]\nlayout='crew'\n[squad.p.board.token_rate]\nenabled={enabled}\n"
                ),
            )
            .unwrap();
            let config = Config::read(path.clone()).unwrap();
            let mut rows = config.rows("p").unwrap();
            assert!(!rows.hidden_columns.contains(&"model".into()));
            if !enabled {
                assert_eq!(rows.hidden_columns, ["tok_1", "tok_2", "tok_3"]);
            }
            for selected in 0..3 {
                rows.select_window(selected);
                let metadata = rows.value();
                assert_eq!(metadata["columns"][2]["min"], 20);
                let priorities: Vec<_> = rows.columns[5..]
                    .iter()
                    .map(|column| column.priority.unwrap())
                    .collect();
                assert_eq!(
                    priorities[selected],
                    *priorities.iter().min().unwrap(),
                    "the selected supplied window retains the strongest published priority"
                );
                assert_eq!(
                    metadata.get("hidden_columns").cloned().unwrap_or(json!([])),
                    json!(rows.hidden_columns)
                );
                assert_eq!(metadata.get("hidden_columns").is_some(), !enabled);
            }
        }
    }

    #[test]
    fn sampled_preset_model_and_usage_columns_keep_their_published_source_policy() {
        let (_scratch, path) = temp("model-track-sizing");
        for layout in ["crew", "team"] {
            fs::write(
                &path,
                format!("[squad.p]\nlayout='{layout}'\n[squad.p.board.token_rate]\nenabled=true\n"),
            )
            .unwrap();
            let config = Config::read(path.clone()).unwrap();
            let mut rows = config.rows("p").unwrap();
            for selected in 0..3 {
                rows.select_window(selected);
                let metadata = rows.value();
                assert_eq!(metadata["columns"][4]["from"], "session.model");
                assert_eq!(metadata["columns"][4]["max"], 8);
                assert_eq!(metadata["columns"][2]["min"], 20);
                assert_eq!(metadata["columns"][5 + selected]["priority"], 1);
                assert_eq!(
                    metadata["columns"][5 + selected]["from"],
                    format!("usage.w{}", selected + 1)
                );
                assert_eq!(
                    metadata["columns"][3]["field"],
                    if layout == "crew" { "pr_link" } else { "pr" }
                );
            }
        }
    }

    #[test]
    fn tok_windows_validate_masked_layers_and_report_the_source() {
        let (_scratch, path) = temp("tok-windows");
        for text in [
            "1m/1m/60m",
            "5m/1m/60m",
            "1m/5m",
            "0m/5m/60m",
            "1m/5m/25h",
            "1s/5m/60m",
            "1m/5m/60m/24h",
            "1m /5m/60m",
        ] {
            fs::write(
                &path,
                format!("[board]\ntok='{text}'\n[squad.p.board]\ntok='1m/5m/60m'\n"),
            )
            .unwrap();
            let config = Config::read(path.clone()).unwrap();
            assert!(
                config
                    .token_windows("p")
                    .unwrap_err()
                    .message
                    .contains("board.tok"),
                "{text}"
            );
        }
        fs::write(
            &path,
            "[board]\ntok='5m/60m/24h'\n[squad.p.board]\ntok='1m/5m/60m'\n[squad.p.rows]\ncolumns=[{name='observed',from='usage.w1',title='OBSERVED'}]\nlines=[['observed']]\n",
        )
        .unwrap();
        let config = Config::read(path.clone()).unwrap();
        let (windows, source) = config.token_windows("other").unwrap();
        assert_eq!(
            windows.map(|w| w.milliseconds()),
            [300_000, 3_600_000, 86_400_000]
        );
        assert_eq!(source, "board.tok");
        assert_eq!(
            config.rows("other").unwrap().columns[5..]
                .iter()
                .map(|column| column.title.as_str())
                .collect::<Vec<_>>(),
            ["5m", "1h", "24h"]
        );
        assert_eq!(
            config.token_windows("p").unwrap(),
            (TokenWindow::DEFAULTS, "squad.p.board.tok".into())
        );
        assert_eq!(config.token_rate("other").unwrap().window, windows[0]);
        assert_eq!(config.rows("p").unwrap().columns[0].title, "OBSERVED");
    }
    #[test]
    fn startup_tab_setting_saves_through_the_existing_writer_and_keeps_comments() {
        let (_scratch, path) = temp("startup-tab");
        fs::write(
            &path,
            "# keep\n[board]\nstartup_tab = 'last' # choice\nrefresh = '2s'\n",
        )
        .unwrap();
        let mut cfg = Config::read(path.clone()).unwrap();
        cfg.set_setting(None, "board.startup_tab", "activity")
            .unwrap();
        let saved = fs::read_to_string(&path).unwrap();
        assert!(
            saved.contains("# keep")
                && saved.contains("# choice")
                && saved.contains("refresh = '2s'")
        );
        assert_eq!(
            Config::read(path.clone()).unwrap().startup_tab(),
            (StartupTab::Activity, None)
        );
        assert!(cfg.set_setting(None, "board.startup_tab", "bad").is_err());
        assert_eq!(fs::read_to_string(&path).unwrap(), saved);
        let mut stale = Config::read(path.clone()).unwrap();
        cfg.set_setting(None, "board.startup_tab", "agents")
            .unwrap();
        assert!(
            stale
                .set_setting(None, "board.startup_tab", "overview")
                .is_err()
        );
        assert_eq!(
            Config::read(path.clone()).unwrap().startup_tab().0,
            StartupTab::Agents
        );
    }
}
