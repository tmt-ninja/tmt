//! A settings snapshot and disposable edit, saved through the opening Config only.
pub(in crate::board) mod host_action;

use super::picker_surface;
use crate::{config::Config, look::Look, settings::BoardSettings};
use ratatui::{
    Frame,
    crossterm::event::{Event, KeyCode, KeyEvent, KeyModifiers, MouseEvent},
    layout::Rect,
};
use serde_json::{Value, json};
use std::{
    cell::{Cell, RefCell},
    collections::{BTreeMap, BTreeSet},
};
use tmt_cli_style::{Role, grid::Align, mark::Mark, table::escape};
use tmt_tui::{
    binding::Schema,
    components::{Editor, ListRow, PickerField},
};
use unicode_width::UnicodeWidthStr;

pub(super) enum Input {
    None,
    Preview,
    Save,
    Reset,
    Close,
    /// Enter on a picker row: the id of what the board should open or cycle.
    Pick(&'static str),
}

/// A row that opens a picker or cycles a value, in place of a default key.
pub(super) struct Pick {
    pub id: &'static str,
    pub name: &'static str,
    pub value: String,
    pub hint: &'static str,
}

fn config_picks(settings: &BoardSettings) -> Vec<Pick> {
    let theme = settings
        .entries
        .iter()
        .find(|entry| entry.key == "theme.base")
        .map_or_else(
            || "auto".into(),
            |entry| crate::settings::display(&entry.value),
        );
    vec![
        Pick {
            id: "actions",
            name: "Actions…",
            value: String::new(),
            hint: "Enter open",
        },
        Pick {
            id: "launch-templates",
            name: "Launch templates…",
            value: String::new(),
            hint: "Enter edit",
        },
        Pick {
            id: "theme",
            name: "Theme",
            value: theme,
            hint: "Enter pick",
        },
    ]
}

const PICK_GROUP: &str = "choose";
fn pick_row_id(pick: &Pick) -> String {
    format!("pick:{}", pick.id)
}

const PROVIDERS_GROUP: &str = "group:providers";

#[derive(Debug)]
enum ProviderSource {
    Detected,
    File,
}

impl ProviderSource {
    fn decode(field: &Value) -> Option<Self> {
        match field["source"].as_str()? {
            "detected" => Some(Self::Detected),
            "file" => Some(Self::File),
            _ => None,
        }
    }

    fn label(&self) -> &'static str {
        match self {
            Self::Detected => "detected",
            Self::File => "file",
        }
    }
}

#[derive(Debug)]
struct ProviderCommand {
    value: Vec<String>,
    source: ProviderSource,
}

#[derive(Debug)]
struct Provider {
    provider: String,
    command: ProviderCommand,
    env: BTreeMap<String, ProviderSource>,
}

#[derive(Debug)]
pub(super) struct Providers {
    providers: Vec<Provider>,
}

impl Providers {
    fn decode(document: &Value) -> Option<Self> {
        let mut providers = Vec::new();
        for row in document["providers"].as_array()? {
            let command = &row["command"];
            let value = command["value"]
                .as_array()?
                .iter()
                .map(|arg| arg.as_str().map(str::to_owned))
                .collect::<Option<Vec<_>>>()?;
            // Omit "value". Environment values do not cross the worker boundary.
            let env = row["env"]
                .as_object()?
                .iter()
                .map(|(name, field)| Some((name.clone(), ProviderSource::decode(field)?)))
                .collect::<Option<BTreeMap<_, _>>>()?;
            providers.push(Provider {
                provider: row["provider"].as_str()?.to_owned(),
                command: ProviderCommand {
                    value,
                    source: ProviderSource::decode(command)?,
                },
                env,
            });
        }
        providers.sort_by(|a, b| a.provider.cmp(&b.provider));
        if providers
            .windows(2)
            .any(|pair| pair[0].provider == pair[1].provider)
        {
            return None;
        }
        Some(Self { providers })
    }
}

pub(super) fn read_providers(core: &crate::core::Core) -> Result<Providers, &'static str> {
    let document = core.json(&["providers", "show"]).map_err(|error| {
        if error.code == "PROVIDER_CONFIG_INVALID" {
            "Could not read provider settings. Check providers.toml."
        } else {
            "Provider settings are unavailable."
        }
    })?;
    Providers::decode(&document).ok_or("Could not read provider settings.")
}

enum ProviderSection {
    Loading,
    Ready(Providers),
    Unavailable(&'static str),
}

impl Provider {
    fn row_id(&self) -> String {
        format!("provider:{}", self.provider)
    }

    fn command_lines(&self, width: usize) -> Vec<String> {
        let command = crate::launch::line(&self.command.value);
        let units = super::terminal_send::visible(&command);
        super::terminal_send::hard_wrap(&units, width)
            .into_iter()
            .map(|line| line.into_iter().map(|unit| unit.text).collect())
            .collect()
    }

    fn paint_row(&self, width: usize) -> Value {
        let id = self.row_id();
        let name = super::notes::single_line(&self.provider);
        let wrap_entry = |text: &str, source: &'static str| {
            super::notes::wrap(text, width)
                .into_iter()
                .enumerate()
                .map(move |(index, value)| (value, if index == 0 { source } else { "" }))
        };
        let lines = self
            .command_lines(width)
            .into_iter()
            .enumerate()
            .map(|(index, value)| {
                (
                    value,
                    if index == 0 {
                        self.command.source.label()
                    } else {
                        ""
                    },
                )
            })
            .chain(self.env.iter().flat_map(|(name, entry)| {
                wrap_entry(
                    &format!("{} · hidden", super::notes::single_line(name)),
                    entry.label(),
                )
            }))
            .enumerate()
            .map(|(index, (value, source))| {
                json!({"id":format!("line:{index}"), "name":if index == 0 {name.as_str()} else {""},
                    "value":value, "source":source})
            })
            .collect::<Vec<_>>();
        json!({"id":id, "disabled":false, "lines":[], "provider_lines":lines,
            "description":[], "heading":[]})
    }
}

struct SettingNotice {
    message: String,
    mark: Mark,
}
impl SettingNotice {
    fn error(message: String, key: &str, scope: Option<&str>) -> Self {
        let short = setting_name(key).1;
        let mut message = message;
        if let Some(scope) = scope {
            message = message.replace(&format!("`squad.{scope}.{key}`"), short);
        }
        Self {
            message: message
                .replace(&format!("`{key}`"), short)
                .replace('`', "")
                .replace(
                    "whole s/m/h units, such as \"30m\"",
                    "whole s, m or h, e.g. 30m",
                ),
            mark: Mark::Failed,
        }
    }
    fn display(&self, width: u16, path: &str) -> String {
        // Keep the controller's complete diagnostic; only its terminal projection
        // abbreviates the known config path and budgets its leading word.
        let file = std::path::Path::new(path)
            .file_name()
            .and_then(|name| name.to_str())
            .unwrap_or("ops.toml");
        let message = self.message.replace(path, file);
        let split = message.find(char::is_whitespace).unwrap_or(message.len());
        let first = &message[..split];
        // Leave the following word boundary inside the shared wrap budget, too.
        let budget = width.saturating_sub(self.mark.symbol().width() as u16 + 2);
        if escape(first).width() <= usize::from(budget) {
            return format!("{} {message}", self.mark.symbol());
        }
        let first =
            tmt_tui::text::fit_line(first, budget, tmt_tui::style::TextFlow::Middle, Align::Left);
        format!("{} {first}{}", self.mark.symbol(), &message[split..])
    }
}

struct CachedTemplate<K> {
    key: K,
    template: tmt_tui::components::surface::Template<()>,
}

#[derive(PartialEq, Eq)]
struct ReferenceStyle {
    host_title: Option<String>,
    squad_title: Option<String>,
    key_width: usize,
    source_width: usize,
    notice_role: &'static str,
}

#[derive(PartialEq, Eq)]
struct PromptStyle {
    host_title: Option<String>,
    width: u16,
    height: usize,
    notice_role: &'static str,
}

pub(super) struct Overlay {
    pub settings: BoardSettings,
    pub surface: RefCell<picker_surface::State>,
    prompt: RefCell<picker_surface::State>,
    reference_template: RefCell<Option<CachedTemplate<ReferenceStyle>>>,
    prompt_template: RefCell<Option<CachedTemplate<PromptStyle>>>,
    display_path: String,
    config: Option<Config>,
    pub draft: Option<Config>,
    editing: Option<(String, Editor)>,
    /// The Scope row, below a binding command, holds the horizontal scope keys.
    binding_scope: bool,
    notice: Option<SettingNotice>,
    section: Option<usize>,
    pub squad_keys: Vec<String>,
    pub opening_focus: usize,
    pub staleness: Option<crate::staleness::Snapshot>,
    pub picks: Vec<Pick>,
    overrides: BTreeSet<String>,
    /// `keys.*` rows whose key is not the default; keys are global, so they are not squad overrides.
    rebound: BTreeSet<String>,
    host_action: Option<host_action::HostAction>,
    providers: Option<ProviderSection>,
    /// Opened for one squad from the `?` panel's settings rows: a refresh does not close it
    /// for showing another tab.
    pub(in crate::board) from_menu: bool,
    /// Edit text Esc kept, by setting key, with the value it was typed over: Enter on the same
    /// key reopens it while that value is unchanged; Ctrl-U clears.
    kept: BTreeMap<String, (String, String)>,
    /// The text the open edit started from, so an unchanged edit is not kept.
    edit_start: Option<String>,
    /// The open edit came back from `kept`: its footer says so.
    edit_kept: bool,
    /// Scroll the idle alert group (its rows and hint) into view once the list has painted.
    pub(in crate::board) reveal_idle: Cell<bool>,
}
impl Overlay {
    pub fn new(mut settings: BoardSettings) -> Self {
        group_entries(&mut settings);
        let display_path = std::env::var("HOME")
            .ok()
            .and_then(|home| {
                settings
                    .path
                    .strip_prefix(&format!("{home}/"))
                    .map(|path| format!("~/{path}"))
            })
            .unwrap_or_else(|| settings.path.clone());
        let rows = list_rows(&settings, &[], None);
        Self {
            settings,
            reference_template: RefCell::new(None),
            prompt_template: RefCell::new(None),
            display_path,
            surface: RefCell::new(picker_surface::State::new(None, rows, None)),
            prompt: RefCell::new(picker_surface::State::new(None, Vec::new(), None)),
            config: None,
            draft: None,
            editing: None,
            binding_scope: false,
            notice: None,
            section: None,
            squad_keys: Vec::new(),
            opening_focus: 0,
            staleness: None,
            picks: Vec::new(),
            overrides: BTreeSet::new(),
            rebound: BTreeSet::new(),
            host_action: None,
            providers: None,
            from_menu: false,
            reveal_idle: Cell::new(false),
            kept: BTreeMap::new(),
            edit_start: None,
            edit_kept: false,
        }
    }
    pub fn open(
        config: Config,
        context: Option<&str>,
        section: Option<usize>,
        window: Option<String>,
    ) -> Result<Self, crate::core::SquadError> {
        let mut overlay = Self::new(config.settings(
            context,
            crate::effects::tmux_socket().is_some(),
            section,
        )?);
        overlay.picks = config_picks(&overlay.settings);
        overlay.picks.extend(window.map(|value| Pick {
            id: "window",
            name: "Token window",
            value,
            hint: "Enter next",
        }));
        // A fresh list: the menu opens on its first row, Actions….
        overlay.surface = RefCell::new(picker_surface::State::new(
            None,
            list_rows(&overlay.settings, &overlay.picks, None),
            None,
        ));
        overlay.config = Some(config);
        overlay.section = section;
        overlay.refresh();
        Ok(overlay)
    }

    pub fn open_host_action(
        config: Config,
        selection: host_action::Selection,
        board_pane: Option<String>,
    ) -> Result<Self, crate::core::SquadError> {
        let mut host = host_action::HostAction {
            selection,
            board_pane,
            destination: None,
        };
        let settings = host.settings(&config)?;
        let mut overlay = Self::new(settings);
        overlay.picks = host_action::HostAction::picks(
            overlay.settings.entries[0]
                .value
                .as_str()
                .unwrap_or_default(),
        );
        overlay.surface = RefCell::new(picker_surface::State::new(
            None,
            list_rows(&overlay.settings, &overlay.picks, None),
            None,
        ));
        overlay.overrides = overlay
            .settings
            .entries
            .iter()
            .filter(|entry| entry.source != "workspace default")
            .map(|entry| entry.key.clone())
            .collect();
        overlay.config = Some(config);
        overlay.host_action = Some(host);
        Ok(overlay)
    }

    #[cfg(test)]
    pub(in crate::board) fn captured_binding_geometry(&self) -> Value {
        let state = if self.editing() {
            self.prompt.borrow()
        } else {
            self.surface.borrow()
        };
        let rect = |rect: ratatui::layout::Rect| [rect.x, rect.y, rect.width, rect.height];
        let map = state.frame.as_ref().expect("binding surface painted");
        for hit in &map.hits {
            assert_eq!(
                hit.rect.intersection(map.areas.outer),
                hit.rect,
                "binding hit outside admitted modal"
            );
        }
        json!({"outer":rect(map.areas.outer), "query":rect(map.query),
            "hits": map.hits.iter().map(|hit| json!({"id":hit.id, "row":hit.row_id, "rect":rect(hit.rect)})).collect::<Vec<_>>(),
            "list":format!("{:?}",map.list), "selected":state.picker.list.selected()})
    }

    /// The new value of a row that cycles in place.
    pub fn set_pick(&mut self, id: &str, value: String) {
        if let Some(pick) = self.picks.iter_mut().find(|pick| pick.id == id) {
            pick.value = value;
        }
    }

    pub(super) fn begin_providers(&mut self) {
        self.providers = Some(ProviderSection::Loading);
        self.reconcile_rows();
    }

    pub(super) fn finish_providers(&mut self, result: Result<Providers, &'static str>) -> bool {
        if !matches!(self.providers, Some(ProviderSection::Loading)) {
            return false;
        }
        self.providers = Some(match result {
            Ok(providers) => ProviderSection::Ready(providers),
            Err(message) => ProviderSection::Unavailable(message),
        });
        self.reconcile_rows();
        true
    }

    fn reconcile_rows(&mut self) {
        self.surface.borrow_mut().reconcile(list_rows(
            &self.settings,
            &self.picks,
            self.providers.as_ref(),
        ));
    }

    fn provider_selected(&self) -> bool {
        self.surface
            .borrow()
            .picker
            .list
            .selected()
            .is_some_and(|id| id.starts_with("provider:"))
    }

    fn page_provider(&self, key: KeyEvent) -> bool {
        if !self.provider_selected()
            || !matches!(key.code, KeyCode::PageDown | KeyCode::PageUp)
            || !key.modifiers.is_empty()
        {
            return false;
        }
        let mut state = self.surface.borrow_mut();
        let Some(frame) = state.frame.as_ref().and_then(|map| map.list.as_ref()) else {
            return false;
        };
        let selected = state.picker.list.selected();
        let Some(row) = frame
            .geometry
            .iter()
            .find(|row| Some(row.id.as_str()) == selected)
        else {
            return false;
        };
        let height = usize::from(frame.viewport.height);
        let offset = state.picker.list.scroll.offset();
        if frame.offset != offset
            || match key.code {
                KeyCode::PageDown => row.lines.end <= offset + height,
                KeyCode::PageUp => row.lines.start >= offset,
                _ => unreachable!(),
            }
        {
            return false;
        }
        state.picker.list.scroll.input(&Event::Key(key))
    }

    fn selected_pick(&self) -> Option<&Pick> {
        let id = self
            .surface
            .borrow()
            .picker
            .list
            .selected()
            .map(str::to_owned)?;
        self.picks.iter().find(|pick| pick_row_id(pick) == id)
    }
    pub fn config(&self) -> Option<&Config> {
        self.draft.as_ref().or(self.config.as_ref())
    }
    pub fn editing(&self) -> bool {
        self.editing.is_some()
    }
    fn scope(&self) -> Option<&str> {
        self.settings
            .context
            .as_deref()
            .filter(|key| !crate::tabs::aggregate(key))
    }
    fn edit_scope(&self, key: &str) -> Option<&str> {
        if self
            .config
            .as_ref()
            .is_some_and(|config| config.can_edit_setting(key, None))
        {
            None
        } else {
            self.scope()
        }
    }
    fn pick_key(id: &str) -> Option<&str> {
        match id {
            "theme" => Some("theme.base"),
            "view" => Some("board.view"),
            "window" => Some("board.token_rate.window"),
            _ => None,
        }
    }
    fn selected_key(&self) -> Option<&str> {
        self.selected_pick()
            .and_then(|pick| Self::pick_key(pick.id))
            .or_else(|| self.selected_entry().map(|entry| entry.key.as_str()))
    }
    fn selected_override(&self) -> bool {
        self.selected_key()
            .is_some_and(|key| self.overrides.contains(key) || self.rebound.contains(key))
    }
    fn refresh(&mut self) {
        let config = self.config.as_ref().expect("config-backed overlay");
        if let Some(host) = &mut self.host_action {
            let context = self.settings.context.clone();
            self.settings = host.settings(config).expect("validated host action write");
            self.overrides = self
                .settings
                .entries
                .iter()
                .filter(|entry| entry.source != "workspace default")
                .map(|entry| entry.key.clone())
                .collect();
            self.settings.context = context;
            self.picks = host_action::HostAction::picks(
                self.settings.entries[0].value.as_str().unwrap_or_default(),
            );
            group_entries(&mut self.settings);
            self.reconcile_rows();
            return;
        }
        self.settings = config
            .settings(
                self.settings.context.as_deref(),
                self.settings.host == "tmux",
                self.section,
            )
            .expect("validated settings write");
        group_entries(&mut self.settings);
        self.overrides = self
            .scope()
            .map(|squad| {
                self.settings
                    .entries
                    .iter()
                    .filter(|entry| config.has_setting_override(squad, &entry.key))
                    .map(|entry| entry.key.clone())
                    .collect()
            })
            .unwrap_or_default();
        self.rebound = self
            .settings
            .entries
            .iter()
            .filter(|entry| entry.key.starts_with("keys.") && entry.source != "workspace default")
            .map(|entry| entry.key.clone())
            .collect();
        let picks = config_picks(&self.settings);
        for pick in picks {
            self.set_pick(pick.id, pick.value);
        }
        if let Some(value) = self
            .settings
            .entries
            .iter()
            .find(|entry| entry.key == "board.token_rate.window")
            .map(|entry| crate::settings::display(&entry.value))
        {
            self.set_pick("window", value);
        }
        self.reconcile_rows();
    }
    pub fn reset(&mut self) -> bool {
        if !self.selected_override() {
            return false;
        }
        let key = self.selected_key().unwrap().to_owned();
        if let Some(host) = &self.host_action {
            let event = key.strip_prefix("bind.").unwrap();
            let location = self
                .config
                .as_ref()
                .unwrap()
                .binding(
                    host.selection.scope,
                    &host.locations(self.config.as_ref().unwrap()).unwrap(),
                    event,
                    &host.selection.factory_bindings,
                )
                .unwrap()
                .owner;
            let Some(location) = location else {
                return false;
            };
            return match self
                .config
                .as_mut()
                .unwrap()
                .set_binding(&location, event, None)
            {
                Ok(_) => {
                    self.refresh();
                    self.notice = Some(SettingNotice {
                        mark: Mark::Done,
                        message: "Override removed; using inherited binding".into(),
                    });
                    true
                }
                Err(error) => {
                    self.notice = Some(SettingNotice::error(error.message, &key, None));
                    false
                }
            };
        }
        if let Some(action) = key.strip_prefix("keys.") {
            return match self.config.as_mut().unwrap().reset_rebind(action) {
                Ok(_) => {
                    self.refresh();
                    self.notice = Some(SettingNotice {
                        mark: Mark::Done,
                        message: "Default key restored".into(),
                    });
                    true
                }
                Err(error) => {
                    self.notice = Some(SettingNotice::error(error.message, &key, None));
                    false
                }
            };
        }
        let squad = self.scope().unwrap().to_owned();
        match self.config.as_mut().unwrap().reset_setting(&squad, &key) {
            Ok(_) => {
                self.refresh();
                self.notice = Some(SettingNotice {
                    mark: Mark::Done,
                    message: "Using the all-boards value".into(),
                });
                true
            }
            Err(error) => {
                self.notice = Some(SettingNotice::error(error.message, &key, Some(&squad)));
                false
            }
        }
    }
    pub fn save_window(&mut self, window: crate::config::TokenWindow) -> bool {
        match self.config.as_mut().unwrap().set_setting(
            None,
            "board.token_rate.window",
            &window.label(),
        ) {
            Ok(_) => {
                self.refresh();
                true
            }
            Err(error) => {
                self.notice = Some(SettingNotice::error(
                    error.message,
                    "board.token_rate.window",
                    None,
                ));
                false
            }
        }
    }
    pub fn key(&mut self, key: KeyEvent) -> Input {
        if self.host_action.is_some() && self.editing.is_some() {
            let readonly = self
                .selected_pick()
                .is_some_and(|pick| pick.id != "host-custom");
            match key.code {
                KeyCode::Down if !readonly => {
                    self.binding_scope = true;
                    self.prompt
                        .borrow_mut()
                        .picker
                        .list
                        .scroll
                        .step(tmt_tui::components::Step::Top);
                    return Input::Preview;
                }
                KeyCode::Up if !readonly => {
                    self.binding_scope = false;
                    self.prompt
                        .borrow_mut()
                        .picker
                        .list
                        .scroll
                        .step(tmt_tui::components::Step::Top);
                    return Input::Preview;
                }
                KeyCode::Left | KeyCode::Right if readonly || self.binding_scope => {
                    self.host_action.as_mut().unwrap().cycle_destination(
                        self.config.as_ref().unwrap(),
                        key.code == KeyCode::Right,
                    );
                    self.preview();
                    return Input::Preview;
                }
                KeyCode::PageUp | KeyCode::PageDown => {
                    if self
                        .prompt
                        .borrow_mut()
                        .picker
                        .list
                        .scroll
                        .input(&Event::Key(key))
                    {
                        return Input::Preview;
                    }
                    return Input::None;
                }
                KeyCode::Home | KeyCode::End if readonly || self.binding_scope => {
                    if self
                        .prompt
                        .borrow_mut()
                        .picker
                        .list
                        .scroll
                        .input(&Event::Key(key))
                    {
                        return Input::Preview;
                    }
                    return Input::None;
                }
                _ => {}
            }
            if !readonly && self.binding_scope && !matches!(key.code, KeyCode::Enter | KeyCode::Esc)
            {
                return Input::None;
            }
        }
        if self.host_action.is_some()
            && self.editing.is_some()
            && self
                .selected_pick()
                .is_some_and(|pick| pick.id != "host-custom")
        {
            return match key.code {
                KeyCode::Char('s') => Input::Save,
                KeyCode::Esc => {
                    self.editing = None;
                    self.draft = None;
                    self.notice = None;
                    Input::Preview
                }
                _ => Input::None,
            };
        }
        if self.editing.is_none() {
            self.notice = None;
        }
        if let Some((_, text)) = &mut self.editing {
            match key.code {
                // Esc closes the edit and keeps changed text for that key.
                KeyCode::Esc => {
                    let (name, text) = self.editing.take().expect("an open edit");
                    match self.edit_start.take() {
                        Some(start) if start != text.as_str() => {
                            self.kept.insert(name, (text.into_string(), start));
                        }
                        _ => {
                            self.kept.remove(&name);
                        }
                    }
                    self.edit_start = None;
                    self.edit_kept = false;
                    self.draft = None;
                    if self.host_action.is_some() {
                        self.notice = None;
                    }
                    return Input::Preview;
                }
                KeyCode::Enter => {
                    return if self.draft.is_some() {
                        Input::Save
                    } else {
                        Input::Preview
                    };
                }
                KeyCode::Char('u') if key.modifiers.contains(KeyModifiers::CONTROL) => text.clear(),
                _ if text.key(key, u16::MAX, usize::MAX) => {}
                _ => return Input::None,
            }
            self.preview();
            return Input::Preview;
        }
        match key.code {
            KeyCode::Esc | KeyCode::Char('q') | KeyCode::Char(',') => return Input::Close,
            KeyCode::Char('r') => {
                return if self.selected_override() {
                    Input::Reset
                } else {
                    Input::None
                };
            }
            KeyCode::Enter if self.selected_pick().is_some() => {
                if let Some(host) = &self.host_action {
                    let current = self
                        .settings
                        .entries
                        .iter()
                        .find(|entry| {
                            entry.key == format!("bind.{}", crate::config::HOST_ACTION_KEY)
                        })
                        .and_then(|entry| entry.value.as_str())
                        .unwrap_or_default();
                    if let Some(line) =
                        host.pick(self.selected_pick().expect("selected pick").id, current)
                    {
                        self.edit_start = Some(line.clone());
                        self.edit_kept = false;
                        self.editing = Some((
                            format!("bind.{}", crate::config::HOST_ACTION_KEY),
                            line.into(),
                        ));
                        self.begin_binding(crate::config::HOST_ACTION_KEY);
                        self.preview();
                        return Input::Preview;
                    }
                }
                return Input::Pick(self.selected_pick().expect("a picker row").id);
            }
            KeyCode::Char(' ') if self.config.is_some() && self.selected_toggle().is_some() => {
                let (key, on) = self.selected_toggle().expect("a toggle row");
                self.editing = Some((key, (!on).to_string().into()));
                self.preview();
                return if self.draft.is_some() {
                    Input::Save
                } else {
                    Input::Preview
                };
            }
            KeyCode::PageUp | KeyCode::PageDown if self.page_provider(key) => return Input::None,
            KeyCode::Enter if self.provider_selected() => return Input::None,
            KeyCode::Enter if self.config.is_some() => {
                if let Some(entry) = self.selected_entry() {
                    if !entry.editable {
                        self.notice = Some(SettingNotice {
                            message: "This setting is read-only; edit ops.toml.".into(),
                            mark: Mark::Warning,
                        });
                        return Input::None;
                    }
                    let key = entry.key.clone();
                    let text = if self.host_action.is_some() {
                        entry.value.as_str().unwrap_or_default().to_owned()
                    } else {
                        crate::settings::display(&entry.value)
                    };
                    if self.host_action.is_some() {
                        self.begin_binding(key.strip_prefix("bind.").unwrap());
                    }
                    // Kept text only comes back over the value it was typed over; a value changed
                    // since (another board, a config set, a reset) drops it.
                    let kept = match self.kept.remove(&key) {
                        Some((kept, base)) if base == text => Some(kept),
                        Some(_) => {
                            self.edit_start = Some(text.clone());
                            self.edit_kept = false;
                            self.editing = Some((key, text.into()));
                            self.preview();
                            self.notice = Some(SettingNotice {
                                message: "kept text dropped: value changed".into(),
                                mark: Mark::Warning,
                            });
                            return Input::Preview;
                        }
                        None => None,
                    };
                    self.edit_start = Some(text.clone());
                    self.edit_kept = kept.is_some();
                    self.editing = Some((key, kept.unwrap_or(text).into()));
                    self.preview();
                }
                return Input::Preview;
            }
            _ => {}
        }
        self.surface
            .borrow_mut()
            .input(&Event::Key(key), PickerField::List);
        Input::None
    }
    fn begin_binding(&mut self, event: &str) {
        self.binding_scope = false;
        self.host_action
            .as_mut()
            .unwrap()
            .begin(self.config.as_ref().unwrap(), event);
        self.prompt
            .borrow_mut()
            .picker
            .list
            .scroll
            .step(tmt_tui::components::Step::Top);
    }

    /// The selected on/off setting that this squad may change: Space flips it.
    fn selected_toggle(&self) -> Option<(String, bool)> {
        let entry = self.selected_entry()?;
        match entry.value {
            Value::Bool(on) if entry.editable => Some((entry.key.clone(), on)),
            _ => None,
        }
    }
    fn selected_entry(&self) -> Option<&crate::settings::BoardSetting> {
        let id = self
            .surface
            .borrow()
            .picker
            .list
            .selected()
            .map(str::to_owned)?;
        self.settings.entries.iter().find(|entry| entry.key == id)
    }
    fn preview(&mut self) {
        let (name, text) = self.editing.as_ref().expect("editing value").clone();
        self.draft = None;
        self.notice = None;
        if let Some(host) = &self.host_action {
            match self.config.as_ref().unwrap().preview_binding(
                host.destination.as_ref().unwrap(),
                name.strip_prefix("bind.").unwrap(),
                Some(&text),
            ) {
                Ok(config) => {
                    self.draft = Some(config);
                    let preview = host.preview(&text);
                    self.notice = Some(SettingNotice {
                        mark: if preview.is_ok() {
                            Mark::Done
                        } else {
                            Mark::Warning
                        },
                        message: format!(
                            "{} · {}",
                            host.destination_notice(
                                self.config.as_ref().unwrap(),
                                name.strip_prefix("bind.").unwrap()
                            ),
                            preview.unwrap_or_else(|error| format!("Preview unavailable: {error}"))
                        ),
                    });
                }
                Err(error) => self.notice = Some(SettingNotice::error(error.message, &name, None)),
            }
            return;
        }
        match self
            .config
            .as_ref()
            .unwrap()
            .preview_setting(self.edit_scope(&name), &name, &text)
        {
            Ok(config) => self.draft = Some(config),
            Err(error) => {
                self.notice = Some(SettingNotice::error(error.message, &name, self.scope()))
            }
        }
    }

    pub fn save(&mut self) -> bool {
        let (name, text) = self.editing.as_ref().unwrap().clone();
        if let Some(host) = &self.host_action {
            let destination = host.destination.as_ref().unwrap().clone();
            let destination_notice = host.destination_notice(
                self.config.as_ref().unwrap(),
                name.strip_prefix("bind.").unwrap(),
            );
            match self.config.as_mut().unwrap().set_binding(
                &destination,
                name.strip_prefix("bind.").unwrap(),
                Some(&text),
            ) {
                Ok(_) => {
                    self.kept.remove(&name);
                    self.editing = None;
                    self.draft = None;
                    self.refresh();
                    self.notice = Some(SettingNotice {
                        mark: Mark::Done,
                        message: format!("Saved · {destination_notice}"),
                    });
                    return true;
                }
                Err(error) => {
                    self.notice = Some(SettingNotice::error(error.message, &name, None));
                    return false;
                }
            }
        }
        let scope = self.edit_scope(&name).map(str::to_owned);
        match self
            .config
            .as_mut()
            .unwrap()
            .set_setting(scope.as_deref(), &name, &text)
        {
            Ok(_) => {
                self.kept.remove(&name);
                self.refresh();
                self.editing = None;
                self.draft = None;
                let pinning = crate::settings::saved_notice(
                    self.config.as_ref().unwrap(),
                    scope.as_deref(),
                    &name,
                )
                .expect("validated saved setting");
                self.notice = Some(SettingNotice {
                    mark: if pinning.is_some() {
                        Mark::Warning
                    } else {
                        Mark::Done
                    },
                    message: pinning.unwrap_or_else(|| "Saved to ops.toml".into()),
                });
                true
            }
            Err(error) => {
                self.notice = Some(SettingNotice::error(error.message, &name, scope.as_deref()));
                false
            }
        }
    }
    pub fn mouse(&self, event: MouseEvent) {
        if self.host_action.is_some() && self.editing.is_some() {
            self.prompt
                .borrow_mut()
                .picker
                .list
                .scroll
                .input(&Event::Mouse(event));
        } else if self.editing.is_none() {
            self.surface
                .borrow_mut()
                .input(&Event::Mouse(event), PickerField::List);
        }
    }
}

// Keep keyboard selection in the same order as the grouped presentation.
fn group_entries(settings: &mut BoardSettings) {
    let mut groups = Vec::new();
    for entry in &settings.entries {
        let group = setting_name(&entry.key).0.to_owned();
        if !groups.contains(&group) {
            groups.push(group);
        }
    }
    settings.entries.sort_by_key(|entry| {
        groups
            .iter()
            .position(|group| group == setting_name(&entry.key).0)
            .unwrap()
    });
}

fn setting_name(key: &str) -> (&str, &str) {
    if key == "board.startup_tab" {
        return ("board", "startup tab");
    }
    key.split_once('.').unwrap_or(match key {
        "layout" => ("layout", "preset"),
        "rows" => ("rows", "grid"),
        "state_patterns" => ("states", "patterns"),
        _ => ("programs", key),
    })
}

// Serialized JSON punctuation is a break opportunity only outside quoted strings.
fn value_lines(text: &str, width: usize, structured: bool) -> Vec<String> {
    let (mut quoted, mut escaped) = (false, false);
    let mut lines = Vec::new();
    let mut line = String::new();
    for token in text.split_inclusive(|ch| {
        if ch == '"' && !escaped {
            quoted = !quoted;
        }
        let boundary = structured && !quoted && matches!(ch, ',' | ':');
        escaped = quoted && ch == '\\' && !escaped;
        boundary
    }) {
        if !line.is_empty() && line.width() + token.width() > width {
            lines.push(std::mem::take(&mut line));
        }
        if token.width() <= width {
            line.push_str(token);
        } else {
            let mut parts = super::notes::wrap(token, width);
            line = parts.pop().unwrap_or_default();
            lines.extend(parts);
        }
    }
    if !line.is_empty() || lines.is_empty() {
        lines.push(line);
    }
    if lines.len() > 4 {
        let more = lines.len() - 3;
        lines.truncate(3);
        lines.push(tmt_tui::components::design_system::MoreHint::label(
            more as u64,
            tmt_tui::components::design_system::MoreDirection::Truncated,
            false,
        ));
    }
    lines
}

fn list_rows(
    settings: &BoardSettings,
    picks: &[Pick],
    providers: Option<&ProviderSection>,
) -> Vec<ListRow> {
    let mut rows = Vec::new();
    let mut grouped = false;
    for pick in picks {
        if pick.id != "actions" && !grouped {
            rows.push(ListRow {
                id: format!("group:{PICK_GROUP}"),
                disabled: true,
            });
            grouped = true;
        }
        rows.push(ListRow {
            id: pick_row_id(pick),
            disabled: false,
        });
    }
    if let Some(providers) = providers {
        rows.push(ListRow {
            id: PROVIDERS_GROUP.into(),
            disabled: true,
        });
        if let ProviderSection::Ready(providers) = providers {
            rows.extend(providers.providers.iter().map(|provider| ListRow {
                id: provider.row_id(),
                disabled: false,
            }));
        }
    }
    let mut previous = None;
    for entry in &settings.entries {
        let group = setting_name(&entry.key).0;
        if previous != Some(group) {
            rows.push(ListRow {
                id: format!("group:{group}"),
                disabled: true,
            });
            previous = Some(group);
        }
        rows.push(ListRow {
            id: entry.key.clone(),
            disabled: false,
        });
    }
    rows
}

const FILE: &str = "squad.settings.xml";
fn template(
    key_width: usize,
    source_width: usize,
    role: &str,
    host_title: Option<&str>,
    squad_title: Option<&str>,
) -> tmt_tui::components::surface::Template<()> {
    let escaped = squad_title.map(|title| {
        title
            .replace('&', "&amp;")
            .replace('<', "&lt;")
            .replace('"', "&quot;")
    });
    let title = host_title
        .or(escaped.as_deref())
        .unwrap_or("settings · Enter edit · * read-only");
    let host_action = host_title.is_some();
    let reference = if host_action {
        "<tmt-text token=\"dim\" wrap=\"true\">Parameters: {row:/pane/id} · {ops:/runningDriver} · {board_pane}; {{ }} for braces</tmt-text>"
    } else {
        "<tmt-text token=\"dim\" class=\"truncate\">Full values: tmt ops sq config show --json (--squad/--tab)</tmt-text>"
    };
    let query = if host_action {
        ""
    } else {
        r#"<tmt-text bind="$.query" token="dim" class="truncate-middle"/>"#
    };
    let path = if host_action {
        r#"<tmt-text bind="$.saved_path" token="dim" class="truncate-middle"/>"#
    } else {
        ""
    };
    let list_markup = format!(
        r#"<tmt-row class="flex-col"><tmt-repeat each="row.lines" as="line"><tmt-row id-bind="line.id" class="grid grid-cols-[1_1_{key_width}_1fr_{source_width}] gap-x-1 shrink-0"><tmt-text bind="line.cursor"/><tmt-text id="mark" bind="line.mark"/><tmt-text id="name" bind="line.name" token="accent" class="truncate-middle"/><tmt-text id="value" bind="line.value" token="text" wrap="true"/><tmt-text bind="line.source" token="dim" class="truncate-middle"/></tmt-row></tmt-repeat><tmt-repeat each="row.provider_lines" as="line"><tmt-row id-bind="line.id" class="grid grid-cols-[11_1fr_8] gap-x-1 shrink-0"><tmt-text id="name" bind="line.name" token="accent"/><tmt-text id="value" bind="line.value" token="text" wrap="true"/><tmt-text bind="line.source" token="dim"/></tmt-row></tmt-repeat><tmt-repeat each="row.description" as="description"><tmt-row class="grid grid-cols-[1_1_{key_width}_1fr_{source_width}] gap-x-1 shrink-0"><tmt-text/><tmt-text/><tmt-text/><tmt-text bind="description.text" token="muted" wrap="true" class="col-span-2"/></tmt-row></tmt-repeat><tmt-repeat each="row.heading" as="heading"><tmt-text bind="heading.text" token="dim" class="shrink-0"/></tmt-repeat></tmt-row>"#
    );
    // Groups are disabled rows; setting identity and selection remain owned by the list.
    let markup = format!(
        r#"<tmt-view version="1"><tmt-modal id="settings" title="{title}" placement="body"><tmt-scroll id="body">{query}<tmt-repeat each="$.overrides" as="override"><tmt-text bind="override.text" token="muted" class="truncate"/></tmt-repeat>{reference}<tmt-repeat each="$.notes" as="note"><tmt-text bind="note.text" token="waiting" wrap="true"/></tmt-repeat><tmt-list id="choices" bind="$.rows" empty="(no settings)">{list_markup}</tmt-list>{path}</tmt-scroll><tmt-text slot="status" bind="$.status" token="{role}" wrap="true"/><tmt-text slot="footer" bind="$.footer" token="muted"/></tmt-modal></tmt-view>"#
    );
    let scalar_row = |fields: &[&str]| {
        Schema::Collection(Box::new(Schema::Object(
            fields
                .iter()
                .map(|name| {
                    (
                        name.to_string(),
                        if *name == "id" {
                            Schema::StableId
                        } else {
                            Schema::Scalar
                        },
                    )
                })
                .collect(),
        )))
    };
    let mut schema = picker_surface::schema(&[]);
    let Schema::Object(root) = &mut schema else {
        unreachable!()
    };
    root.insert("overrides".into(), scalar_row(&["text"]));
    root.insert("saved_path".into(), Schema::Scalar);
    root.insert(
        "rows".into(),
        Schema::Collection(Box::new(Schema::Object(BTreeMap::from([
            ("id".into(), Schema::StableId),
            ("disabled".into(), Schema::Boolean),
            (
                "lines".into(),
                scalar_row(&["id", "cursor", "mark", "name", "value", "source"]),
            ),
            (
                "provider_lines".into(),
                scalar_row(&["id", "name", "value", "source"]),
            ),
            ("description".into(), scalar_row(&["text"])),
            ("heading".into(), scalar_row(&["text"])),
        ])))),
    );
    picker_surface::compile(FILE, &markup, schema)
}
fn notice_role(notice: Option<&SettingNotice>) -> &'static str {
    notice
        .map_or(Role::Dim, |notice| {
            notice.mark.token().role().expect("notice mark has a role")
        })
        .name()
}

/// Where the settings sheet, or the edit prompt over it, was last painted.
pub(super) fn modal_outer(overlay: &Overlay) -> Option<Rect> {
    if overlay.editing.is_some() {
        overlay.prompt.borrow().outer()
    } else {
        overlay.surface.borrow().outer()
    }
}

pub(super) fn render(frame: &mut Frame, overlay: &Overlay, look: Look, body: Rect) {
    if let (Some(host), Some((_, text))) = (&overlay.host_action, &overlay.editing) {
        host.render_preview(frame, overlay, text, look, body);
        return;
    }
    if let Some((name, text)) = &overlay.editing {
        // Raw edit text stays in the existing Config controller. Markup owns
        // fitting, wrapped validation, docking, opacity and fixed key hints.
        let width = tmt_tui::components::Modal {
            title: String::new(),
            placement: tmt_tui::components::Placement::Docked,
        }
        .areas(body, [body.width, body.height], true, true)
        .content
        .width;
        let status = overlay
            .notice
            .as_ref()
            .map(|notice| notice.display(width, &overlay.settings.path))
            .unwrap_or_else(|| format!("{} valid", Mark::Done.symbol()));
        let height = tmt_tui::text::lines(&status, width, tmt_tui::style::TextFlow::Wrap)
            .len()
            .saturating_add(5)
            .min(usize::from(u16::MAX));
        let title = "settings · preview";
        let markup = format!(
            r#"<tmt-view version="1"><tmt-modal id="settings-edit" title="{title}" placement="docked" class="w-{} h-{height}"><tmt-scroll id="body"/><tmt-text slot="query" bind="$.query" token="text" class="truncate-middle"/><tmt-text slot="status" bind="$.status" token="{}" wrap="true"/><tmt-text slot="footer" bind="$.footer" token="muted"/></tmt-modal></tmt-view>"#,
            body.width,
            notice_role(overlay.notice.as_ref())
        );
        let key = PromptStyle {
            host_title: None,
            width: body.width,
            height,
            notice_role: notice_role(overlay.notice.as_ref()),
        };
        let mut cache = overlay.prompt_template.borrow_mut();
        if cache.as_ref().is_none_or(|old| old.key != key) {
            *cache = Some(CachedTemplate {
                key,
                template: picker_surface::compile(FILE, &markup, picker_surface::schema(&["name"])),
            });
        }
        let template = &cache.as_ref().unwrap().template;
        overlay.prompt.borrow_mut().render_modal(FILE, template, json!({"rows":[], "query":format!("{name}: {}▏{}", &text[..text.cursor()], &text[text.cursor()..]), "status":status, "footer":if overlay.edit_kept {"kept text · Enter save · Esc keep · Ctrl-U clear"} else {"Enter save · Esc keep · Ctrl-U clear"}, "height":height, "width":body.width}), frame, look, body);
        return;
    }
    let width = usize::from(body.width.saturating_sub(4));
    let row_width = width.saturating_sub(2);
    // The key is never cut while the value and the provenance can still give
    // way: the narrowest columns they keep are `MIN_VALUE` and `MIN_SOURCE`.
    const MIN_VALUE: usize = 12;
    const MIN_SOURCE: usize = 12;
    let key_width = overlay
        .settings
        .entries
        .iter()
        .map(|entry| setting_name(&entry.key).1.width() + usize::from(!entry.editable))
        .chain(overlay.picks.iter().map(|pick| pick.name.width()))
        .max()
        .unwrap_or(0)
        .min(
            row_width
                .saturating_sub(6 + MIN_VALUE + MIN_SOURCE)
                .max(row_width / 4),
        );
    let source_width = (row_width / 3)
        .min(42)
        .min(row_width.saturating_sub(key_width + 6 + MIN_VALUE))
        .max(MIN_SOURCE.min(row_width / 3));
    // Two one-cell mark tracks and four one-cell gaps. Shared geometry owns
    // the actual grid fitting at tiny widths.
    let value_width = row_width
        .saturating_sub(key_width + source_width + 6)
        .max(1);
    let selected = overlay
        .surface
        .borrow()
        .picker
        .list
        .selected()
        .map(str::to_owned);
    let mut rows = Vec::new();
    let mut grouped = false;
    for pick in &overlay.picks {
        if pick.id != "actions" && !grouped {
            rows.push(json!({"id":format!("group:{PICK_GROUP}"),"disabled":true,"lines":[],"provider_lines":[],"description":[],"heading":[{"text":if overlay.host_action.is_some() {format!("{} presets", crate::config::HOST_ACTION_KEY)} else {PICK_GROUP.to_owned()}}]}));
            grouped = true;
        }
        let id = pick_row_id(pick);
        let overridden =
            Overlay::pick_key(pick.id).is_some_and(|key| overlay.overrides.contains(key));
        let mark = if overlay.host_action.is_some() && !pick.value.is_empty() {
            "●"
        } else if overridden {
            "≠"
        } else {
            ""
        };
        let cursor = if selected.as_deref() == Some(&id) {
            "›"
        } else {
            ""
        };
        rows.push(json!({"id":id, "disabled":false, "lines":[{"id":"line:0", "cursor":cursor, "mark":mark, "name":pick.name.to_owned(), "value":escape(&pick.value), "source":if overridden { "this squad · r reset" } else {pick.hint}}], "provider_lines":[], "description":[], "heading":[]}));
    }
    if let Some(providers) = &overlay.providers {
        let path = std::path::Path::new(&overlay.display_path).with_file_name("providers.toml");
        let hint = format!(
            "Edit {}",
            super::notes::single_line(&path.to_string_lossy())
        );
        let status = match providers {
            ProviderSection::Loading => Some("Reading providers…"),
            ProviderSection::Unavailable(message) => Some(*message),
            ProviderSection::Ready(providers) if providers.providers.is_empty() => {
                Some("No providers reported.")
            }
            ProviderSection::Ready(_) => None,
        };
        let heading: Vec<_> = ["Providers", hint.as_str()]
            .into_iter()
            .chain(status)
            .flat_map(|text| super::notes::wrap(text, row_width))
            .map(|text| json!({"text":text}))
            .collect();
        rows.push(
            json!({"id":PROVIDERS_GROUP, "disabled":true, "lines":[], "provider_lines":[],
            "description":[], "heading":heading}),
        );
        if let ProviderSection::Ready(providers) = providers {
            rows.extend(
                providers
                    .providers
                    .iter()
                    .map(|provider| provider.paint_row(row_width.saturating_sub(21))),
            );
        }
    }
    let mut previous = None;
    for entry in &overlay.settings.entries {
        let group = setting_name(&entry.key).0;
        if previous != Some(group) {
            rows.push(json!({"id":format!("group:{group}"), "disabled":true, "lines":[], "provider_lines":[], "description":[], "heading":[{"text":if overlay.host_action.is_some() {"Bindings"} else {group}}]}));
            previous = Some(group);
        }
        let value = match &entry.value {
            Value::Null if overlay.host_action.is_some() => "unassigned".into(),
            Value::Null => "unset".into(),
            Value::Array(items) if items.is_empty() => "none".into(),
            Value::String(keys) if entry.key.starts_with("keys.") => {
                super::view::footer::short_keys(keys)
            }
            value => crate::settings::display(value),
        };
        let name = format!(
            "{}{}",
            setting_name(&entry.key).1,
            if entry.editable { "" } else { "*" }
        );
        let rebound = overlay.rebound.contains(&entry.key);
        let overridden = rebound || overlay.overrides.contains(&entry.key);
        let source = if rebound {
            format!("{} · r reset", entry.source)
        } else if overridden && overlay.host_action.is_none() {
            "this squad · r reset".into()
        } else {
            entry.source.clone()
        };
        let lines: Vec<_> = value_lines(&escape(&value), value_width, entry.value.is_array() || entry.value.is_object()).into_iter().enumerate().map(|(index,value)| json!({"id":format!("line:{index}"), "cursor":if selected.as_deref() == Some(&entry.key) {"›"} else {""}, "mark":if index == 0 && overridden {"≠"} else {""}, "name":if index == 0 {name.as_str()} else {""}, "value":value, "source":if index == 0 {source.as_str()} else {""}})).collect();
        rows.push(json!({"id":entry.key, "disabled":false, "lines":lines, "provider_lines":[], "description":entry.description.as_ref().map(|text| vec![json!({"text":text})]).unwrap_or_default(), "heading":[]}));
    }
    let key = ReferenceStyle {
        host_title: overlay
            .host_action
            .as_ref()
            .map(|host| host.title("Bindings")),
        squad_title: overlay.from_menu.then(|| {
            format!(
                "Squad settings: {}",
                crate::board::workspace::render::safe(
                    overlay.settings.context.as_deref().unwrap_or("")
                )
            )
        }),
        key_width,
        source_width,
        notice_role: notice_role(overlay.notice.as_ref()),
    };
    let mut cache = overlay.reference_template.borrow_mut();
    if cache.as_ref().is_none_or(|old| old.key != key) {
        *cache = Some(CachedTemplate {
            template: template(
                key_width,
                source_width,
                key.notice_role,
                key.host_title.as_deref(),
                key.squad_title.as_deref(),
            ),
            key,
        });
    }
    let template = &cache.as_ref().unwrap().template;
    let reset_hint = overlay.selected_override();
    let query = format!(
        "{} {} · {}",
        overlay
            .settings
            .context
            .as_deref()
            .unwrap_or("board defaults"),
        overlay.settings.host,
        overlay.display_path
    );
    let footer = if overlay.host_action.is_some() {
        if reset_hint {
            "↑↓ choose · Enter edit · r reset · Esc close"
        } else {
            "↑↓ choose · Enter edit · Esc close"
        }
    } else if overlay.provider_selected() {
        "↑↓ select · PgUp/PgDn page · Esc close"
    } else {
        let space = if overlay.selected_toggle().is_some() {
            "Space on/off · "
        } else {
            ""
        };
        let reset = if reset_hint { "r reset · " } else { "" };
        &format!("↑↓ select · {space}Enter edit · {reset}PgUp/PgDn page · Esc close")
    };
    let mut state = overlay.surface.borrow_mut();
    let value = json!({"rows":rows, "overrides": if overlay.overrides.is_empty() { vec![] } else { vec![json!({"text": if overlay.host_action.is_some() {format!("{} authored bindings · source at right", overlay.overrides.len())} else {format!("{} {} from all boards", overlay.overrides.len(), if overlay.overrides.len() == 1 {"setting differs"} else {"settings differ"})}})] }, "query":query, "notes":overlay.settings.notices.iter().enumerate().map(|(index,text)| json!({"id":format!("notice:{index}"),"text":text})).collect::<Vec<_>>(), "status":overlay.notice.as_ref().map(|notice| notice.display(width as u16, &overlay.settings.path)).unwrap_or_default(), "saved_path":format!("Saved to {}", overlay.display_path), "footer":footer, "tracks":[key_width,source_width], "role":notice_role(overlay.notice.as_ref())});
    state.render(FILE, template, value.clone(), frame, look, body);
    // Opened from the Workspace menu: show the idle alert rows and their hint whole, then repaint.
    if overlay.reveal_idle.get()
        && let Some(moved) = state.reveal_group("group:idle_alert", "idle_alert.enabled", 1)
    {
        overlay.reveal_idle.set(false);
        if moved {
            state.render(FILE, template, value, frame, look, body);
        }
    }
    if let Some(map) = &state.frame {
        for hit in &map.hits {
            let Some(id) = hit.row_id.as_ref() else {
                continue;
            };
            let entry = overlay
                .settings
                .entries
                .iter()
                .find(|entry| &entry.key == id);
            let key = id
                .strip_prefix("pick:")
                .and_then(Overlay::pick_key)
                .unwrap_or(id);
            let overridden = overlay.overrides.contains(key) || overlay.rebound.contains(key);
            let role = match hit.id.last().map(String::as_str) {
                Some("mark") if overridden => Role::Waiting,
                Some("name") if entry.is_some_and(|entry| !entry.editable) => Role::Muted,
                Some("value") if overridden => Role::Text,
                Some("value")
                    if entry.is_some_and(|entry| {
                        entry.value.is_null() || entry.value.as_array().is_some_and(Vec::is_empty)
                    }) =>
                {
                    Role::Dim
                }
                _ => continue,
            };
            let selected = selected.as_ref() == Some(id);
            frame.buffer_mut().set_style(
                hit.rect,
                look.row_span(selected, look.role(role), role == Role::Waiting),
            );
        }
    }
}

#[cfg(test)]
pub(in crate::board) mod tests {
    pub(in crate::board) mod host_action;
    mod keys;

    use super::*;
    use crate::config::Pane;
    use ratatui::{Terminal, backend::TestBackend, crossterm::event::KeyModifiers};

    #[test]
    fn the_settings_sheet_follows_the_close_rule() {
        let mut esc = fixture("close-rule-esc", "");
        let mut f = fixture("close-rule", "");
        crate::board::home::tests::dialog_dismiss::assert_close_rule(
            &mut esc.app,
            &mut f.app,
            crate::board::app::Overlay::Settings,
        );
        for f in [esc, f] {
            assert_eq!(
                std::fs::read_to_string(&f.path).unwrap(),
                f.original,
                "closing writes nothing"
            );
        }
    }

    #[test]
    fn an_outside_press_drops_an_open_edit_prompt_with_the_sheet_and_writes_nothing() {
        let mut f = fixture("outside-press-edit", "");
        let overlay = f.app.settings.as_mut().unwrap();
        overlay.surface.borrow_mut().select("board.refresh");
        assert_eq!(
            press(&mut f.app, KeyCode::Enter),
            crate::board::app::Effect::None
        );
        assert!(
            f.app.settings.as_ref().unwrap().editing(),
            "an edit is open"
        );
        crate::board::home::tests::dialog_dismiss::assert_outside_press_closes(
            &mut f.app,
            crate::board::app::Overlay::Settings,
        );
        assert!(f.app.settings.is_none(), "the sheet closes with the prompt");
        assert_eq!(
            std::fs::read_to_string(&f.path).unwrap(),
            f.original,
            "nothing is written"
        );
    }

    #[test]
    fn esc_keeps_the_edit_text_for_its_key_and_the_reopened_prompt_says_so() {
        use ratatui::{Terminal, backend::TestBackend};
        let mut f = fixture("esc-keeps-edit", "");
        let overlay = f.app.settings.as_mut().unwrap();
        overlay.surface.borrow_mut().select("board.refresh");
        overlay.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE));
        let start = overlay.editing.as_ref().unwrap().1.as_str().to_owned();
        overlay.key(KeyEvent::new(KeyCode::Char('9'), KeyModifiers::NONE));
        let typed = format!("{start}9");
        overlay.key(KeyEvent::new(KeyCode::Esc, KeyModifiers::NONE));
        assert!(!overlay.editing(), "Esc closes the prompt");
        overlay.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE));
        assert_eq!(
            overlay.editing.as_ref().unwrap().1.as_str(),
            typed,
            "the same key reopens the kept text"
        );
        let mut terminal = Terminal::new(TestBackend::new(120, 30)).unwrap();
        terminal
            .draw(|frame| {
                super::render(
                    frame,
                    f.app.settings.as_ref().unwrap(),
                    crate::look::Look::default(),
                    frame.area(),
                )
            })
            .unwrap();
        let text: String = terminal
            .backend()
            .buffer()
            .content
            .iter()
            .map(|cell| cell.symbol())
            .collect();
        assert!(text.contains("kept text · Enter save · Esc keep · Ctrl-U clear"));
        let overlay = f.app.settings.as_mut().unwrap();
        // Ctrl-U clears it; Esc on the starting text keeps nothing.
        overlay.key(KeyEvent::new(KeyCode::Char('u'), KeyModifiers::CONTROL));
        assert_eq!(overlay.editing.as_ref().unwrap().1, "");
        overlay.editing.as_mut().unwrap().1 = start.clone().into();
        overlay.key(KeyEvent::new(KeyCode::Esc, KeyModifiers::NONE));
        overlay.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE));
        assert_eq!(overlay.editing.as_ref().unwrap().1.as_str(), start);
        assert!(!overlay.edit_kept);
        assert_eq!(
            std::fs::read_to_string(&f.path).unwrap(),
            f.original,
            "nothing is written"
        );
    }

    #[test]
    fn kept_text_is_dropped_when_the_value_changed_under_it() {
        let mut f = fixture("kept-stale", "");
        let overlay = f.app.settings.as_mut().unwrap();
        overlay.surface.borrow_mut().select("board.refresh");
        overlay.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE));
        overlay.key(KeyEvent::new(KeyCode::Char('9'), KeyModifiers::NONE));
        overlay.key(KeyEvent::new(KeyCode::Esc, KeyModifiers::NONE));
        // Another board or a config set changes the saved value meanwhile.
        let entry = overlay
            .settings
            .entries
            .iter_mut()
            .find(|entry| entry.key == "board.refresh")
            .unwrap();
        entry.value = serde_json::json!("7s");
        let fresh = crate::settings::display(&entry.value);
        overlay.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE));
        assert_eq!(
            overlay.editing.as_ref().unwrap().1.as_str(),
            fresh,
            "the prompt opens on the new value"
        );
        assert!(!overlay.edit_kept);
        assert_eq!(
            overlay.notice.as_ref().unwrap().message,
            "kept text dropped: value changed"
        );
    }

    #[test]
    fn shared_window_override_reset_and_reopen_preserve_authored_keys() {
        let mut f = fixture("shared-window-reset", "");
        let authored = "# hand edited\nunknown = 'kept'\n[board.token_rate]\nwindow = '5m'\n[squad.product]\nlayout = 'team'\n[squad.product.token_note]\ntext = 'kept'\n[squad.product.board.token_rate]\nwindow = '1h' # local window\nreduced_motion = true # keep sibling\n[squad.product.theme]\nbase = 'mono'\n";
        std::fs::write(&f.path, authored).unwrap();
        f.app
            .open_settings(Config::read(f.path.clone()).unwrap())
            .unwrap();
        let overlay = f.app.settings.as_mut().unwrap();
        assert!(overlay.overrides.contains("theme.base"));
        assert!(
            !overlay.overrides.contains("theme.text"),
            "inherited base is not a token override"
        );
        assert!(overlay.save_window(crate::config::TokenWindow::MINUTE));
        let saved = Config::read(f.path.clone()).unwrap();
        assert_eq!(
            saved.token_rate("other").unwrap().window,
            crate::config::TokenWindow::MINUTE
        );
        assert_eq!(
            saved.token_rate("product").unwrap().window,
            crate::config::TokenWindow::HOUR
        );
        overlay
            .surface
            .borrow_mut()
            .select("board.token_rate.window");
        assert!(matches!(
            overlay.key(KeyEvent::new(KeyCode::Char('r'), KeyModifiers::NONE)),
            Input::Reset
        ));
        assert!(overlay.reset());
        assert!(!overlay.overrides.contains("board.token_rate.window"));
        let reopened = Config::read(f.path.clone()).unwrap();
        assert_eq!(
            reopened.token_rate("product").unwrap().window,
            crate::config::TokenWindow::MINUTE
        );
        let bytes = std::fs::read_to_string(&f.path).unwrap();
        for kept in [
            "# hand edited",
            "unknown = 'kept'",
            "text = 'kept'",
            "reduced_motion = true # keep sibling",
            "base = 'mono'",
        ] {
            assert!(bytes.contains(kept), "{kept}");
        }
        assert!(!overlay.reset());
        assert!(matches!(
            overlay.key(KeyEvent::new(KeyCode::Char('r'), KeyModifiers::NONE)),
            Input::None
        ));
    }

    #[test]
    fn stale_reset_and_window_write_leave_effective_projection_unchanged() {
        let mut f = fixture("stale-reset-window", "refresh = 'off'\n");
        let overlay = f.app.settings.as_mut().unwrap();
        overlay.surface.borrow_mut().select("board.refresh");
        let before = overlay.settings.value();
        let newer = format!("{}\n# concurrent author\n", f.original);
        std::fs::write(&f.path, &newer).unwrap();
        assert!(!overlay.reset());
        assert_eq!(overlay.settings.value(), before);
        assert!(!overlay.save_window(crate::config::TokenWindow::HOUR));
        assert_eq!(overlay.settings.value(), before);
        assert_eq!(std::fs::read_to_string(&f.path).unwrap(), newer);
        assert_eq!(overlay.notice.as_ref().unwrap().mark, Mark::Failed);
    }
    #[test]
    fn unpublished_reset_and_window_keep_effective_state_and_can_recover() {
        let mut f = fixture("unpublished-reset-window", "refresh = 'off'\n");
        let staged = f.root.join(".ops.toml.tmt-staging");
        std::fs::create_dir(&staged).unwrap();
        let overlay = f.app.settings.as_mut().unwrap();
        overlay.surface.borrow_mut().select("board.refresh");
        let before = overlay.settings.value();
        assert!(!overlay.reset());
        assert!(!overlay.save_window(crate::config::TokenWindow::HOUR));
        assert_eq!(overlay.settings.value(), before);
        assert_eq!(std::fs::read_to_string(&f.path).unwrap(), f.original);
        assert_eq!(overlay.notice.as_ref().unwrap().mark, Mark::Failed);
        std::fs::remove_dir(staged).unwrap();
        assert!(overlay.reset());
        assert!(overlay.save_window(crate::config::TokenWindow::HOUR));
        let reopened = Config::read(f.path.clone()).unwrap();
        assert!(!reopened.has_setting_override("product", "board.refresh"));
        assert_eq!(
            reopened.token_rate("other").unwrap().window,
            crate::config::TokenWindow::HOUR
        );
    }

    #[test]
    fn malformed_concurrent_file_is_not_overwritten_by_reset_or_window() {
        let mut f = fixture("malformed-reset-window", "refresh = 'off'\n");
        let malformed = "[squad.product.board\nrefresh = 'off'\n";
        std::fs::write(&f.path, malformed).unwrap();
        let overlay = f.app.settings.as_mut().unwrap();
        overlay.surface.borrow_mut().select("board.refresh");
        let before = overlay.settings.value();
        assert!(!overlay.reset());
        assert!(!overlay.save_window(crate::config::TokenWindow::HOUR));
        assert_eq!(overlay.settings.value(), before);
        assert_eq!(std::fs::read_to_string(&f.path).unwrap(), malformed);
        assert_eq!(overlay.notice.as_ref().unwrap().mark, Mark::Failed);
        assert!(Config::read(f.path.clone()).is_err());
    }

    #[test]
    fn structured_values_break_at_punctuation_preserve_quotes_and_cap_lines() {
        for text in ["x,y:z", r#"x\"y,z:q"#] {
            let value = serde_json::json!({"a":text, "b":1}).to_string();
            let lines = value_lines(&escape(&value), 20, true);
            assert_eq!(lines.concat(), value);
            assert!(
                lines[..lines.len() - 1]
                    .iter()
                    .all(|line| line.ends_with([',', ':']))
            );
        }
        let lines = value_lines(
            &serde_json::json!((0..40).collect::<Vec<_>>()).to_string(),
            12,
            true,
        );
        assert_eq!(lines.len(), 4);
        assert!(lines[3].starts_with('+') && lines[3].ends_with(" more"));
    }
    #[test]
    fn overlay_scrolls_escaped_values_and_closes_without_row_actions() {
        let mut shown = BoardSettings {
            path: "/isolated/ops.toml".into(),
            context: Some("x".into()),
            host: "plain",
            entries: Vec::new(),
            notices: Vec::new(),
        };
        shown.push("board.mode", serde_json::Value::Null, "preset:team");
        shown.push("board.collapsed", serde_json::json!([]), "preset:team");
        // CJK fixture data exercises wide terminal cells.
        for index in 0..20 {
            shown.push(
                format!("key.{index}"),
                serde_json::json!("long value with wide characters 日本語 and\nnewlines"),
                "preset:team",
            );
        }
        let mut overlay = Overlay::new(shown);
        let look = Look::new(tmt_cli_style::Theme::default());
        for width in [80, 24, 80] {
            let mut terminal = Terminal::new(TestBackend::new(width, 12)).unwrap();
            terminal
                .draw(|frame| render(frame, &overlay, look, frame.area()))
                .unwrap();
            let buffer = terminal.backend().buffer();
            let text: String = buffer.content.iter().map(|cell| cell.symbol()).collect();
            if width >= 80 {
                assert!(text.contains("unset") && text.contains("none"));
            }
            assert_eq!(buffer[(1, 1)].symbol(), " ", "content has inset padding");
            assert!(matches!(
                overlay.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE)),
                Input::None
            ));
            overlay.key(KeyEvent::new(KeyCode::End, KeyModifiers::NONE));
            terminal
                .draw(|frame| render(frame, &overlay, look, frame.area()))
                .unwrap();
            assert!(overlay.surface.borrow().picker.list.scroll.offset() > 0);
            overlay.key(KeyEvent::new(KeyCode::Home, KeyModifiers::NONE));
            assert_eq!(
                overlay.surface.borrow().picker.list.selected(),
                Some("board.mode")
            );
            terminal
                .draw(|frame| render(frame, &overlay, look, frame.area()))
                .unwrap();
            let state = overlay.surface.borrow();
            let map = state.frame.as_ref().unwrap();
            assert!(
                map.list
                    .as_ref()
                    .unwrap()
                    .geometry
                    .iter()
                    .any(|row| row.id == "board.mode" && row.visible.height > 0)
            );
        }
        let mut app = super::super::app::App::new(Some("x".into()));
        app.apply(super::super::app::tests::snapshot(
            "x",
            serde_json::json!([]),
        ));
        app.settings = Some(overlay);
        assert_eq!(
            app.key(KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE)),
            super::super::app::Effect::None
        );
        app.apply(super::super::app::tests::snapshot(
            "x",
            serde_json::json!([]),
        ));
        assert!(
            app.settings.is_some(),
            "refresh retains the opening settings snapshot"
        );
        assert_eq!(
            app.key(KeyEvent::new(KeyCode::Esc, KeyModifiers::NONE)),
            super::super::app::Effect::CancelSettings
        );
        assert!(app.settings.is_none());
    }

    struct Fixture {
        root: std::path::PathBuf,
        path: std::path::PathBuf,
        app: crate::board::app::App,
        original: String,
    }
    impl Drop for Fixture {
        fn drop(&mut self) {
            std::fs::remove_dir_all(&self.root).unwrap();
        }
    }
    fn fixture_file(name: &str, extra: &str) -> (std::path::PathBuf, std::path::PathBuf, String) {
        let root =
            std::env::temp_dir().join(format!("tmt-settings-editor-{name}-{}", std::process::id()));
        std::fs::create_dir_all(&root).unwrap();
        let path = root.join("ops.toml");
        let original = format!(
            "# preserve comments\nunknown = 'opaque'\n[squad.product]\nlayout = 'crew'\n[squad.product.board]\npanes = ['rows', 'notes']\nsizes = [60, 40]\n{extra}"
        ).replace("{marker}", root.join("unexpected").to_str().unwrap());
        std::fs::write(&path, &original).unwrap();
        (root, path, original)
    }

    fn fixture(name: &str, extra: &str) -> Fixture {
        let (root, path, original) = fixture_file(name, extra);
        let config = Config::read(path.clone()).unwrap();
        let mut app = crate::board::app::App::new(Some("product".into()));
        let mut snapshot = crate::board::app::tests::snapshot(
            "product",
            serde_json::json!([{"rows":[{"name":"before", "state":"working", "fields":{"task":"kept"}}]}]),
        );
        let view = snapshot.view.as_mut().unwrap();
        view.board = config.board("product").unwrap();
        view.rows = config.rows("product").unwrap();
        view.bindings = config.bindings(true, &view.board.panes).unwrap();
        (snapshot.tabs, snapshot.pinned) =
            crate::tabs::arrange(&snapshot.squad_keys, &config.tabs().unwrap());
        app.apply(snapshot);
        app.set_body_width(120);
        app.open_settings(config).unwrap();
        Fixture {
            root,
            path,
            app,
            original,
        }
    }
    fn press(app: &mut crate::board::app::App, code: KeyCode) -> crate::board::app::Effect {
        app.key(KeyEvent::new(code, KeyModifiers::NONE))
    }
    fn provider_document() -> Value {
        json!({"providers":[
            {"provider":"codex","command":{"value":["codex"],"source":"detected"},"env":{
                "CODEX_TOKEN":{"value":"never-print-test-value","source":"detected"}}},
            {"provider":"agy","command":{"value":["agy","--model","name with spaces"],"source":"file"},"env":{
                "LIMIT":{"value":"never-print-test-value","source":"file"}}}
        ]})
    }

    pub(in crate::board) fn capture_providers(look: Look) -> crate::board::app::App {
        let mut app = crate::board::app::workspace::tests::capture_case("agents", look);
        let mut overlay = Overlay::new(BoardSettings {
            path: "/fixture/ops.toml".into(),
            context: None,
            host: "tmux",
            entries: Vec::new(),
            notices: Vec::new(),
        });
        overlay.begin_providers();
        assert!(overlay.finish_providers(Ok(Providers::decode(&provider_document()).unwrap())));
        app.settings = Some(overlay);
        app
    }

    #[test]
    fn providers_are_read_only_and_keyboard_selection_stays_visible() {
        for width in [160, 100, 80, 60] {
            let mut f = fixture(&format!("providers-{width}"), "");
            let overlay = f.app.settings.as_mut().unwrap();
            overlay.display_path = "/fixture/ops.toml".into();
            assert!(
                !overlay.finish_providers(Ok(Providers::decode(&provider_document()).unwrap()))
            );
            overlay.begin_providers();
            let providers = Providers::decode(&provider_document()).unwrap();
            assert!(!format!("{providers:?}").contains("never-print-test-value"));
            assert!(overlay.finish_providers(Ok(providers)));
            select(&mut f, "provider:agy");
            let first = settings_screen(&f, width);
            for text in [
                "Providers",
                "providers.toml",
                "agy --model 'name with spaces'",
                "file",
                "LIMIT",
                "hidden",
            ] {
                assert!(first.contains(text), "{width}: missing {text}\n{first}");
            }
            assert!(!first.contains("never-print-test-value"), "{first}");
            let styles = |f: &Fixture| {
                let buffer = settings_buffer(f, width);
                let style_for = |name: &str| {
                    buffer
                        .content
                        .chunks(usize::from(width))
                        .find_map(|cells| {
                            cells
                                .windows(name.len())
                                .find(|slice| {
                                    slice
                                        .iter()
                                        .zip(name.bytes())
                                        .all(|(cell, byte)| cell.symbol().as_bytes() == [byte])
                                })
                                .map(|slice| slice[0].style())
                        })
                        .expect("provider name is visible")
                };
                (style_for("agy"), style_for("codex"))
            };
            let (highlighted, plain) = styles(&f);
            assert_ne!(highlighted, plain);
            assert!(
                !first
                    .lines()
                    .filter(|line| line.contains("agy") || line.contains("codex"))
                    .any(|line| line.contains('›')),
                "{first}"
            );
            let _ = press(&mut f.app, KeyCode::Down);
            assert!(settings_screen(&f, width).contains("detected"));
            assert_eq!(styles(&f), (plain, highlighted));
            let _ = press(&mut f.app, KeyCode::Tab);
            assert_eq!(styles(&f), (plain, highlighted));
            let _ = press(&mut f.app, KeyCode::Up);
            assert_eq!(styles(&f), (highlighted, plain));
            assert_eq!(
                press(&mut f.app, KeyCode::Enter),
                crate::board::app::Effect::None
            );
            assert!(!f.app.settings.as_ref().unwrap().editing());
            assert_eq!(std::fs::read_to_string(&f.path).unwrap(), f.original);
        }
    }

    #[test]
    fn provider_command_uses_posix_quotes_and_keeps_every_character_across_wraps() {
        let mut document = provider_document();
        document["providers"][1]["command"]["value"] =
            json!(["agy", "--model", "name  with spaces", "it's", "", "漢字"]);
        let providers = Providers::decode(&document).unwrap();
        let shown = providers.providers[0].command_lines(9);
        assert!(shown.iter().all(|line| line.width() <= 9));
        assert_eq!(
            shown.concat(),
            "agy --model 'name  with spaces' 'it'\\''s' '' '漢字'"
        );
    }

    #[test]
    fn provider_command_that_exceeds_the_screen_can_be_read_with_page_down() {
        let mut f = fixture("provider-page", "");
        let mut document = provider_document();
        document["providers"][1]["command"]["value"] = json!(["agy", "a".repeat(1200), "zz"]);
        let overlay = f.app.settings.as_mut().unwrap();
        overlay.begin_providers();
        assert!(overlay.finish_providers(Ok(Providers::decode(&document).unwrap())));
        select(&mut f, "provider:agy");
        let first = settings_screen(&f, 60);
        assert!(!first.contains("zz"), "{first}");
        let mut visited_tail = false;
        for _ in 0..8 {
            let _ = press(&mut f.app, KeyCode::PageDown);
            let page = settings_screen(&f, 60);
            if page.contains("zz") {
                visited_tail = true;
                assert!(f.app.settings.as_ref().unwrap().provider_selected());
                break;
            }
        }
        assert!(visited_tail, "the rest of the command must stay reachable");
    }

    fn cycle_window(f: &mut Fixture) {
        assert_eq!(
            press(&mut f.app, KeyCode::Enter),
            crate::board::app::Effect::CycleTokenWindow
        );
        let next = f.app.next_token_window().unwrap();
        assert!(f.app.settings.as_mut().unwrap().save_window(next));
        let saved = Config::read(f.path.clone()).unwrap();
        f.app.notice = Some(f.app.apply_token_window(&saved));
    }
    fn edit(app: &mut crate::board::app::App, key: &str, text: &str) {
        let overlay = app.settings.as_mut().unwrap();
        overlay.surface.borrow_mut().select(key);
        assert_eq!(press(app, KeyCode::Enter), crate::board::app::Effect::None);
        app.key(KeyEvent::new(KeyCode::Char('u'), KeyModifiers::CONTROL));
        for ch in text.chars() {
            press(app, KeyCode::Char(ch));
        }
    }
    #[test]
    fn the_longest_setting_key_is_shown_whole_at_every_usable_width() {
        let f = fixture("key-width", "");
        let overlay = f.app.settings.as_ref().unwrap();
        let longest = overlay
            .settings
            .entries
            .iter()
            .map(|entry| {
                setting_name(&entry.key).1.to_owned() + if entry.editable { "" } else { "*" }
            })
            .max_by_key(|name| name.width())
            .unwrap();
        assert!(longest.width() > 20, "{longest}");
        for width in [160u16, 120, 100, 80] {
            let mut terminal = Terminal::new(TestBackend::new(width, 60)).unwrap();
            terminal
                .draw(|frame| render(frame, overlay, f.app.look(), frame.area()))
                .unwrap();
            let lines: Vec<String> = terminal
                .backend()
                .buffer()
                .content
                .chunks(usize::from(width))
                .map(|cells| cells.iter().map(|cell| cell.symbol()).collect())
                .collect();
            assert!(
                lines.iter().any(|line| line.contains(&longest)),
                "{width}: {longest} is cut: {lines:#?}"
            );
        }
    }
    fn settings_buffer(f: &Fixture, width: u16) -> ratatui::buffer::Buffer {
        let overlay = f.app.settings.as_ref().unwrap();
        let mut terminal = Terminal::new(TestBackend::new(width, 40)).unwrap();
        terminal
            .draw(|frame| render(frame, overlay, f.app.look(), frame.area()))
            .unwrap();
        terminal.backend().buffer().clone()
    }
    fn settings_screen(f: &Fixture, width: u16) -> String {
        settings_buffer(f, width)
            .content
            .chunks(usize::from(width))
            .map(|cells| cells.iter().map(|cell| cell.symbol()).collect::<String>())
            .collect::<Vec<_>>()
            .join("\n")
    }
    fn select(f: &mut Fixture, key: &str) {
        f.app
            .settings
            .as_mut()
            .unwrap()
            .surface
            .borrow_mut()
            .select(key);
    }
    #[test]
    fn space_flips_the_selected_on_off_setting_through_the_cli_writer() {
        let mut f = fixture("idle-toggle", "");
        select(&mut f, "idle_alert.enabled");
        let screen = settings_screen(&f, 120);
        assert!(screen.contains("Space on/off"), "{screen}");
        assert!(
            screen.contains("Tells the lead once when a member stays idle longer"),
            "{screen}"
        );
        assert_eq!(
            press(&mut f.app, KeyCode::Char(' ')),
            crate::board::app::Effect::SaveSetting
        );
        assert!(f.app.settings.as_mut().unwrap().save());
        let saved = std::fs::read_to_string(&f.path).unwrap();
        assert!(
            Config::read(f.path.clone())
                .unwrap()
                .idle_alert("product")
                .unwrap()
                .enabled
        );
        // The board writes the bytes `tmt ops sq config set` writes.
        let cli = f.root.join("cli.toml");
        std::fs::write(&cli, &f.original).unwrap();
        Config::read(cli.clone())
            .unwrap()
            .set_setting(Some("product"), "idle_alert.enabled", "true")
            .unwrap();
        assert_eq!(saved, std::fs::read_to_string(&cli).unwrap());
        select(&mut f, "idle_alert.enabled");
        assert_eq!(
            press(&mut f.app, KeyCode::Char(' ')),
            crate::board::app::Effect::SaveSetting
        );
        assert!(f.app.settings.as_mut().unwrap().save());
        assert!(
            !Config::read(f.path.clone())
                .unwrap()
                .idle_alert("product")
                .unwrap()
                .enabled
        );
    }
    #[test]
    fn space_does_nothing_on_a_value_row_and_the_hint_names_only_what_a_row_accepts() {
        let mut f = fixture("idle-space", "");
        select(&mut f, "idle_alert.after");
        let screen = settings_screen(&f, 120);
        assert!(!screen.contains("Space on/off"), "{screen}");
        assert_eq!(
            press(&mut f.app, KeyCode::Char(' ')),
            crate::board::app::Effect::None
        );
        assert!(f.app.settings.as_ref().unwrap().editing.is_none());
        assert_eq!(std::fs::read_to_string(&f.path).unwrap(), f.original);
    }
    #[test]
    fn an_idle_time_outside_five_minutes_to_a_day_shows_core_text_and_never_writes() {
        let mut f = fixture("idle-range", "");
        for bad in ["4m", "25h", "1.5m", "30"] {
            edit(&mut f.app, "idle_alert.after", bad);
            assert!(f.app.settings.as_ref().unwrap().draft.is_none(), "{bad}");
            let screen = settings_screen(&f, 120);
            assert!(screen.contains("idle_alert"), "{bad}: {screen}");
            assert_eq!(
                press(&mut f.app, KeyCode::Enter),
                crate::board::app::Effect::None
            );
            press(&mut f.app, KeyCode::Esc);
            assert_eq!(
                std::fs::read_to_string(&f.path).unwrap(),
                f.original,
                "{bad}"
            );
        }
        edit(&mut f.app, "idle_alert.after", "20m");
        assert_eq!(
            press(&mut f.app, KeyCode::Enter),
            crate::board::app::Effect::SaveSetting
        );
        assert!(f.app.settings.as_mut().unwrap().save());
        assert_eq!(
            Config::read(f.path.clone())
                .unwrap()
                .idle_alert("product")
                .unwrap()
                .after
                .as_secs(),
            1200
        );
    }
    #[test]
    fn admitted_settings_rows_use_current_hits_and_restore_list_after_raw_edit() {
        use ratatui::crossterm::event::{MouseButton, MouseEventKind};
        let mut f = fixture("component-hits", "");
        let mut terminal = Terminal::new(TestBackend::new(80, 24)).unwrap();
        let look = f.app.look();
        let paint = |frame: &mut Frame, app: &crate::board::app::App| {
            render(frame, app.settings.as_ref().unwrap(), look, frame.area());
        };
        f.app
            .settings
            .as_ref()
            .unwrap()
            .surface
            .borrow_mut()
            .select("board.sizes");
        terminal.draw(|frame| paint(frame, &f.app)).unwrap();
        let hit = f
            .app
            .settings
            .as_ref()
            .unwrap()
            .surface
            .borrow()
            .frame
            .as_ref()
            .unwrap()
            .list
            .as_ref()
            .unwrap()
            .geometry
            .iter()
            .find(|row| row.id == "board.sizes")
            .unwrap()
            .visible;
        assert!(hit.height > 0);
        let mouse = MouseEvent {
            kind: MouseEventKind::Down(MouseButton::Left),
            column: hit.x,
            row: hit.y,
            modifiers: KeyModifiers::NONE,
        };
        f.app.settings.as_ref().unwrap().mouse(mouse);
        assert_eq!(
            f.app
                .settings
                .as_ref()
                .unwrap()
                .surface
                .borrow()
                .picker
                .list
                .selected(),
            Some("board.sizes")
        );
        let before = f
            .app
            .settings
            .as_ref()
            .unwrap()
            .surface
            .borrow()
            .picker
            .list
            .scroll
            .offset();
        edit(&mut f.app, "board.sizes", "[30,70]");
        let overlay = f.app.settings.as_ref().unwrap();
        overlay.mouse(MouseEvent {
            kind: MouseEventKind::ScrollDown,
            ..mouse
        });
        assert_eq!(overlay.surface.borrow().picker.list.scroll.offset(), before);
        terminal.draw(|frame| paint(frame, &f.app)).unwrap();
        let overlay = f.app.settings.as_ref().unwrap();
        let prompt = overlay.prompt.borrow();
        let map = prompt.frame.as_ref().unwrap();
        assert_eq!(map.areas.outer.bottom(), 24);
        assert!(map.areas.outer.height <= 7);
        assert!(map.list.is_none());
        assert_eq!(prompt.picker.list.scroll.content(), 0);
        drop(prompt);
        press(&mut f.app, KeyCode::Esc);
        assert!(!f.app.settings.as_ref().unwrap().editing());
        assert_eq!(
            f.app
                .settings
                .as_ref()
                .unwrap()
                .surface
                .borrow()
                .picker
                .list
                .selected(),
            Some("board.sizes")
        );
        assert_eq!(std::fs::read_to_string(&f.path).unwrap(), f.original);
        f.app.invalidate_frame_geometry();
        let old = f
            .app
            .settings
            .as_ref()
            .unwrap()
            .surface
            .borrow()
            .picker
            .list
            .selected()
            .map(str::to_owned);
        f.app.settings.as_ref().unwrap().mouse(mouse);
        assert_eq!(
            f.app
                .settings
                .as_ref()
                .unwrap()
                .surface
                .borrow()
                .picker
                .list
                .selected(),
            old.as_deref()
        );
    }
    #[test]
    fn docked_edit_reserves_width_for_query_and_wrapped_validation_at_all_board_widths() {
        let mut f = fixture("prompt-width", "");
        edit(&mut f.app, "board.sizes", "[30,70]");
        for width in [160, 100, 80, 24, 160] {
            let mut terminal = Terminal::new(TestBackend::new(width, 30)).unwrap();
            let overlay = f.app.settings.as_ref().unwrap();
            terminal
                .draw(|frame| render(frame, overlay, f.app.look(), frame.area()))
                .unwrap();
            let state = overlay.prompt.borrow();
            let map = state.frame.as_ref().unwrap();
            assert_eq!(
                map.areas.outer.width,
                if width < 100 { width } else { width * 9 / 10 }
            );
            assert_eq!(map.areas.outer.bottom(), 30);
            let text: String = terminal
                .backend()
                .buffer()
                .content
                .iter()
                .map(|cell| cell.symbol())
                .collect();
            assert!(text.contains("▏"));
            assert!(text.contains("✓ valid"));
            if width >= 80 {
                assert!(text.contains("board.sizes: [30,70]▏"));
            }
        }
        assert_eq!(std::fs::read_to_string(&f.path).unwrap(), f.original);
    }
    #[test]
    fn saved_error_and_warning_notices_use_admitted_existing_roles() {
        let mut f = fixture("notice-roles", "");
        for mark in [Mark::Done, Mark::Failed, Mark::Warning] {
            let overlay = f.app.settings.as_mut().unwrap();
            overlay.notice = Some(SettingNotice {
                mark,
                message: "Retained result".into(),
            });
            let role = mark.token().role().unwrap();
            assert_eq!(notice_role(overlay.notice.as_ref()), role.name());
            let look = Look::new(tmt_cli_style::Theme::default());
            let mut terminal = Terminal::new(TestBackend::new(80, 24)).unwrap();
            terminal
                .draw(|frame| render(frame, overlay, look, frame.area()))
                .unwrap();
            let state = overlay.surface.borrow();
            let status = state.frame.as_ref().unwrap().areas.status;
            let buffer = terminal.backend().buffer();
            assert_eq!(buffer[(status.x, status.y)].symbol(), mark.symbol());
            assert_eq!(
                buffer[(status.x, status.y)].fg,
                look.role(role).fg.unwrap_or_default()
            );
        }
    }
    #[test]
    fn narrow_notices_keep_mark_with_short_file_or_long_leading_word() {
        let mut f = fixture("narrow-notice", "");
        edit(&mut f.app, "notes.render", "plain");
        let concurrent = format!("{}\n# external writer retained\n", f.original);
        std::fs::write(&f.path, &concurrent).unwrap();
        assert!(!f.app.settings.as_mut().unwrap().save());
        assert!(
            f.app
                .settings
                .as_ref()
                .unwrap()
                .notice
                .as_ref()
                .unwrap()
                .message
                .contains(f.path.to_str().unwrap())
        );
        for width in [80, 24] {
            let overlay = f.app.settings.as_ref().unwrap();
            let mut terminal = Terminal::new(TestBackend::new(width, 30)).unwrap();
            terminal
                .draw(|frame| render(frame, overlay, f.app.look(), frame.area()))
                .unwrap();
            let state = overlay.prompt.borrow();
            let area = state.frame.as_ref().unwrap().areas.status;
            let line: String = (area.x..area.right())
                .map(|x| terminal.backend().buffer()[(x, area.y)].symbol())
                .collect();
            assert!(line.starts_with("✕ ops.toml"), "{line:?}");
            assert!(!line.contains("/private/"));
        }
        let notice = SettingNotice {
            message: format!("{} needs attention", "unbreakable".repeat(20)),
            mark: Mark::Warning,
        };
        for width in [76, 20] {
            let display = notice.display(width, f.path.to_str().unwrap());
            let lines = tmt_tui::text::lines(&display, width, tmt_tui::style::TextFlow::Wrap);
            assert!(lines[0].starts_with("! unbreak"));
            assert!(lines[0].contains('…'));
            assert!(lines.join(" ").contains("needs attention"));
        }
        assert_eq!(std::fs::read_to_string(&f.path).unwrap(), concurrent);
    }
    #[test]
    fn each_supported_area_previews_without_writing_and_cancel_restores_it() {
        let mut f = fixture("areas", "");
        let baseline_board = f.app.view.as_ref().unwrap().board.clone();
        let baseline_rows = f.app.view.as_ref().unwrap().rows.value();
        let baseline_tabs = f.app.tabs.clone();
        for (key, text) in [
            ("layout", "pr-queue"),
            ("board.direction", "top-bottom"),
            ("board.sizes", "[30,70]"),
            ("board.panes", "[\"rows\",\"detail\"]"),
            ("board.refresh", "off"),
            ("notes.render", "plain"),
            ("board.hidden_columns", "[\"task\"]"),
            ("states.working.color", "red"),
            ("tabs.order", "[\"product\",\"infra\"]"),
            ("tabs.hide", "[\"infra\"]"),
        ] {
            edit(&mut f.app, key, text);
            assert!(f.app.settings.as_ref().unwrap().draft.is_some(), "{key}");
            let view = f.app.view.as_ref().unwrap();
            match key {
                "layout" => {
                    assert!(view.document["sections"][0]["rows"][0]["colors"]["state"].is_null())
                }
                "board.direction" => assert_ne!(view.board, baseline_board),
                "board.sizes" => assert_ne!(view.board, baseline_board),
                "board.panes" => {
                    assert_eq!(view.board.panes, [Pane::Rows, Pane::Detail]);
                    assert!(
                        !f.app.bindings().contains_key("d"),
                        "authored panes must not restore a retired fold binding"
                    );
                }
                "board.refresh" => assert!(view.refresh.is_none()),
                "notes.render" => assert_eq!(view.render, crate::config::NotesRender::Plain),
                "board.hidden_columns" => assert_eq!(
                    view.rows.hidden_columns,
                    ["task", "tok_1", "tok_2", "tok_3"]
                ),
                "states.working.color" => assert_eq!(
                    view.document["sections"][0]["rows"][0]["colors"]["state"],
                    "red"
                ),
                "tabs.order" => assert_eq!(f.app.tabs[0], "product"),
                "tabs.hide" => assert!(!f.app.tabs.iter().any(|key| key == "infra")),
                _ => unreachable!(),
            }
            assert_eq!(std::fs::read_to_string(&f.path).unwrap(), f.original);
            press(&mut f.app, KeyCode::Esc);
            assert!(f.app.settings.as_ref().unwrap().draft.is_none());
            assert_eq!(f.app.view.as_ref().unwrap().board, baseline_board);
            assert_eq!(f.app.view.as_ref().unwrap().rows.value(), baseline_rows);
            // The original tab policy adds the built-ins to the acquired squad keys.
            assert_eq!(&f.app.tabs[..baseline_tabs.len()], baseline_tabs);
        }
    }
    #[test]
    fn config_preview_keeps_latest_data_without_reviving_notes_focus() {
        let mut f = fixture("refresh", "");
        f.app.focus = 1;
        edit(&mut f.app, "board.panes", "[\"rows\",\"detail\"]");
        let mut latest = crate::board::app::tests::snapshot(
            "product",
            serde_json::json!([{"rows":[{"name":"newest"}]}]),
        );
        latest.tabs.push("new-squad".into());
        latest.squad_keys.push("new-squad".into());
        f.app.apply(latest);
        assert_eq!(
            f.app.view.as_ref().unwrap().board.panes,
            [Pane::Rows, Pane::Detail]
        );
        assert!(f.app.tabs.iter().any(|key| key == "new-squad"));
        press(&mut f.app, KeyCode::Esc);
        assert_eq!(
            f.app.view.as_ref().unwrap().board.panes,
            [Pane::Rows, Pane::Notes]
        );
        assert_eq!(
            f.app.focused_pane(),
            Some(Pane::Rows),
            "old Notes placement cannot restore workspace Reader focus without a visible response pane"
        );
        assert_eq!(
            f.app.view.as_ref().unwrap().document["sections"][0]["rows"][0]["name"],
            "newest"
        );
        assert_eq!(std::fs::read_to_string(&f.path).unwrap(), f.original);
        assert_eq!(
            press(&mut f.app, KeyCode::Esc),
            crate::board::app::Effect::CancelSettings
        );
        assert!(f.app.settings.is_none());
    }
    #[test]
    fn confirm_preserves_file_and_sources_then_conflicting_save_refuses() {
        let mut f = fixture("save-notes.render", "");
        edit(&mut f.app, "board.sizes", "[30,70]");
        assert_eq!(
            press(&mut f.app, KeyCode::Enter),
            crate::board::app::Effect::SaveSetting
        );
        assert!(f.app.settings.as_mut().unwrap().save());
        f.app.settings_preview();
        let saved = std::fs::read_to_string(&f.path).unwrap();
        assert!(saved.starts_with("# preserve comments\nunknown = 'opaque'"));
        let persisted = Config::read(f.path.clone())
            .unwrap()
            .settings(Some("product"), false, None)
            .unwrap();
        let sizes = persisted
            .entries
            .iter()
            .find(|entry| entry.key == "board.sizes")
            .unwrap();
        assert_eq!(sizes.value, serde_json::json!([30, 70]));
        assert_eq!(sizes.source, "squad.product.board.sizes");
        assert!(
            f.app
                .settings
                .as_ref()
                .unwrap()
                .notice
                .as_ref()
                .unwrap()
                .message
                .contains("Later preset changes won't override them.")
        );
        edit(&mut f.app, "notes.render", "plain");
        let external = format!("{saved}\n# concurrent edit\n");
        std::fs::write(&f.path, &external).unwrap();
        assert_eq!(
            press(&mut f.app, KeyCode::Enter),
            crate::board::app::Effect::SaveSetting
        );
        assert!(!f.app.settings.as_mut().unwrap().save());
        assert_eq!(std::fs::read_to_string(&f.path).unwrap(), external);
        assert!(
            f.app
                .settings
                .as_ref()
                .unwrap()
                .notice
                .as_ref()
                .unwrap()
                .message
                .contains("changed")
        );
        assert!(
            f.app
                .settings
                .as_ref()
                .unwrap()
                .notice
                .as_ref()
                .unwrap()
                .message
                .contains(f.path.to_str().unwrap()),
            "conflict identifies the actual file even when its path contains the edited key"
        );
        press(&mut f.app, KeyCode::Esc);
        assert_eq!(
            f.app.view.as_ref().unwrap().render,
            crate::config::NotesRender::Markdown
        );
    }
    #[test]
    fn invalid_input_and_configured_commands_never_write_or_dispatch_actions() {
        let mut f = fixture(
            "readonly",
            "[squad.product.fields.probe]\nrun = ['touch', '{marker}']\n[bind]\nenter = 'run touch {marker}'\n",
        );
        for key in ["fields.probe", "bind.enter", "board.layout"] {
            let overlay = f.app.settings.as_mut().unwrap();
            overlay.surface.borrow_mut().select(key);
            assert_eq!(
                press(&mut f.app, KeyCode::Enter),
                crate::board::app::Effect::None
            );
            assert!(!f.app.settings.as_ref().unwrap().editing());
            assert!(
                f.app
                    .settings
                    .as_ref()
                    .unwrap()
                    .notice
                    .as_ref()
                    .unwrap()
                    .message
                    .contains("read-only")
            );
        }
        edit(&mut f.app, "board.sizes", "[0,100]");
        assert!(f.app.settings.as_ref().unwrap().draft.is_none());
        assert_eq!(
            press(&mut f.app, KeyCode::Enter),
            crate::board::app::Effect::None
        );
        assert!(f.app.settings.as_ref().unwrap().editing());
        assert_eq!(std::fs::read_to_string(&f.path).unwrap(), f.original);
        assert!(!f.root.join("unexpected").exists());
        // Ordinary configured Enter is consumed.
        press(&mut f.app, KeyCode::Esc);
        assert_eq!(std::fs::read_to_string(&f.path).unwrap(), f.original);
    }

    #[test]
    fn reminder_preview_cancel_save_and_reload_use_existing_age_evidence() {
        let mut f = fixture(
            "reminders",
            "[squad.product.reminders]\nenabled = true\nstale_after = '30m'\n",
        );
        let mut evidence = serde_json::json!({"state":"fresh", "ageMs":120000, "unchangedSinceMs":10, "activityAfterUpdate":true, "reasons":["pending"]});
        let view = f.app.view.as_mut().unwrap();
        view.document["sections"][0]["rows"][0]["id"] = "member-id".into();
        view.document["sections"][0]["rows"][0]["staleness"] = evidence.clone();
        view.document["squad"]["notesStaleness"] = evidence.clone();
        f.app
            .open_settings(Config::read(f.path.clone()).unwrap())
            .unwrap();
        edit(&mut f.app, "reminders.stale_after", "1m");
        assert_eq!(
            f.app.view.as_ref().unwrap().document["squad"]["notesStaleness"]["state"],
            "stale"
        );
        assert_eq!(
            f.app.view.as_ref().unwrap().document["sections"][0]["rows"][0]["staleness"]["reasons"],
            evidence["reasons"]
        );
        assert_eq!(std::fs::read_to_string(&f.path).unwrap(), f.original);
        evidence["ageMs"] = 90000.into();
        let mut latest = crate::board::app::tests::snapshot(
            "product",
            serde_json::json!([{"rows":[{"id":"member-id", "name":"latest", "staleness":evidence}]}]),
        );
        latest.view.as_mut().unwrap().document["squad"]["notesStaleness"] = evidence.clone();
        f.app.apply(latest);
        assert_eq!(
            f.app.view.as_ref().unwrap().document["squad"]["notesStaleness"]["state"],
            "stale"
        );
        assert_eq!(
            f.app.view.as_ref().unwrap().document["sections"][0]["rows"][0]["name"],
            "latest"
        );
        press(&mut f.app, KeyCode::Esc);
        assert_eq!(
            f.app.view.as_ref().unwrap().document["squad"]["notesStaleness"],
            evidence
        );
        edit(&mut f.app, "reminders.enabled", "false");
        assert_eq!(
            f.app.view.as_ref().unwrap().document["sections"][0]["rows"][0]["staleness"]["state"],
            "disabled"
        );
        assert!(
            crate::staleness::label(
                &f.app.view.as_ref().unwrap().document["squad"]["notesStaleness"]
            )
            .is_none()
        );
        press(&mut f.app, KeyCode::Esc);
        assert_eq!(
            f.app.view.as_ref().unwrap().document["squad"]["notesStaleness"],
            evidence
        );
        for invalid in ["59s", "25h", "1.5m", "+1m"] {
            edit(&mut f.app, "reminders.stale_after", invalid);
            assert!(f.app.settings.as_ref().unwrap().draft.is_none());
            assert_eq!(
                press(&mut f.app, KeyCode::Enter),
                crate::board::app::Effect::None
            );
            press(&mut f.app, KeyCode::Esc);
        }
        edit(&mut f.app, "reminders.stale_after", "24h");
        assert_eq!(
            press(&mut f.app, KeyCode::Enter),
            crate::board::app::Effect::SaveSetting
        );
        assert!(f.app.settings.as_mut().unwrap().save());
        let reloaded = Config::read(f.path.clone()).unwrap();
        assert_eq!(
            reloaded.reminders("product").unwrap().stale_after.as_secs(),
            86400
        );
        let saved = std::fs::read_to_string(&f.path).unwrap();
        assert!(saved.contains("unknown = 'opaque'"));
        edit(&mut f.app, "reminders.enabled", "false");
        std::fs::write(&f.path, format!("{saved}\n# other writer\n")).unwrap();
        assert!(!f.app.settings.as_mut().unwrap().save());
        assert_eq!(
            std::fs::read_to_string(&f.path).unwrap(),
            format!("{saved}\n# other writer\n")
        );
    }
    #[test]
    fn aggregate_settings_offer_global_policy_and_consume_edit_keys() {
        let mut f = fixture("aggregate", "");
        f.app.current = Some(crate::tabs::ALL.into());
        f.app.apply(crate::board::app::tests::snapshot(
            crate::tabs::ALL,
            serde_json::json!([]),
        ));
        f.app
            .open_settings(Config::read(f.path.clone()).unwrap())
            .unwrap();
        assert!(
            !f.app
                .settings
                .as_ref()
                .unwrap()
                .settings
                .entries
                .iter()
                .any(|entry| entry.key.starts_with("reminders."))
        );
        edit(&mut f.app, "tabs.hide", "[\"infra\"]");
        assert!(!f.app.tabs.iter().any(|key| key == "infra"));
        assert_eq!(f.app.view.as_ref().unwrap().board.panes, [Pane::Rows]);
        assert_eq!(std::fs::read_to_string(&f.path).unwrap(), f.original);
        press(&mut f.app, KeyCode::Esc);
        assert!(f.app.tabs.iter().any(|key| key == "infra"));
    }

    #[test]
    fn picker_rows_open_the_pickers_and_cycle_the_token_window_in_place() {
        use crate::board::app::Effect;
        let mut f = fixture("pick-rows", "");
        let path = f.path.clone();
        let config = move || Config::read(path.clone()).unwrap();
        let names = |f: &Fixture| {
            f.app
                .settings
                .as_ref()
                .unwrap()
                .picks
                .iter()
                .map(|pick| (pick.name, pick.value.clone()))
                .collect::<Vec<_>>()
        };
        let select = |f: &mut Fixture, id: &str| {
            f.app
                .settings
                .as_ref()
                .unwrap()
                .surface
                .borrow_mut()
                .select(id);
        };
        // No meter: no token window row.
        assert_eq!(
            names(&f),
            [
                ("Actions…", String::new()),
                ("Launch templates…", String::new()),
                ("Theme", "auto".to_owned())
            ]
        );
        assert_eq!(
            f.app
                .settings
                .as_ref()
                .unwrap()
                .surface
                .borrow()
                .picker
                .list
                .selected(),
            Some("pick:actions"),
            "the menu opens on its first row"
        );
        assert_eq!(press(&mut f.app, KeyCode::Enter), Effect::None);
        assert!(f.app.settings.is_none());
        assert!(
            f.app
                .menu
                .as_ref()
                .unwrap()
                .entries
                .iter()
                .any(|entry| entry.choice == crate::board::app::Choice::Checklist)
        );
        f.app.menu = None;
        f.app.open_settings(config()).unwrap();
        select(&mut f, "pick:theme");
        assert_eq!(press(&mut f.app, KeyCode::Enter), Effect::PickTheme);
        assert!(f.app.settings.is_none(), "the picker replaces the menu");
        f.app.open_settings(config()).unwrap();
        assert!(
            !names(&f).iter().any(|(name, _)| *name == "View"),
            "retired factory views must not reopen through Settings"
        );
        // A sampling squad adds the window, which cycles without closing.
        f.app.meter = Some(crate::board::meter::Meter::new(
            crate::config::TokenRate {
                enabled: true,
                ..Default::default()
            },
            &crate::board::rate::tests::input(100),
            std::time::Instant::now(),
        ));
        f.app.open_settings(config()).unwrap();
        let before = f.app.token_window.label().to_owned();
        assert_eq!(names(&f)[3], ("Token window", before.clone()));
        select(&mut f, "pick:window");
        cycle_window(&mut f);
        let after = f.app.token_window.label().to_owned();
        assert_ne!(before, after);
        assert_eq!(names(&f)[3], ("Token window", after));
        assert!(f.app.settings.is_some(), "cycling keeps the menu open");
        // The window is durable; opening another edit does not publish its draft.
        let saved_window = std::fs::read_to_string(&f.path).unwrap();
        edit(&mut f.app, "board.refresh", "10s");
        assert_eq!(std::fs::read_to_string(&f.path).unwrap(), saved_window);
    }

    fn factory_fixture(name: &str) -> Fixture {
        let mut f = fixture(name, "");
        f.original = f.original.replace(
            "panes = ['rows', 'notes']\nsizes = [60, 40]",
            "view = 'members'",
        );
        std::fs::write(&f.path, &f.original).unwrap();
        f.app
            .open_settings(Config::read(f.path.clone()).unwrap())
            .unwrap();
        f.app.settings_preview();
        f
    }

    fn quick_row(f: &Fixture, name: &str) -> String {
        let mut terminal = Terminal::new(TestBackend::new(80, 24)).unwrap();
        terminal
            .draw(|frame| {
                render(
                    frame,
                    f.app.settings.as_ref().unwrap(),
                    f.app.look(),
                    frame.area(),
                );
            })
            .unwrap();
        terminal
            .backend()
            .buffer()
            .content
            .chunks(80)
            .map(|cells| cells.iter().map(|cell| cell.symbol()).collect::<String>())
            .find(|line| line.contains(name))
            .unwrap()
    }

    #[test]
    fn selected_override_keeps_cursor_and_mark_columns_in_every_color_depth() {
        use tmt_cli_style::Depth;
        let f = fixture("override-cursor-mark", "");
        std::fs::write(
            &f.path,
            "[board]\nview = 'members'\n[squad.product.board]\nview = 'team'\n",
        )
        .unwrap();
        let overlay = Overlay::open(
            Config::read(f.path.clone()).unwrap(),
            Some("product"),
            None,
            None,
        )
        .unwrap();
        for depth in [Depth::TrueColor, Depth::Ansi16, Depth::None] {
            let look = Look {
                theme: tmt_cli_style::Theme::default(),
                depth,
            };
            for (id, name) in [("board.view", "view")] {
                for selected in [false, true] {
                    overlay
                        .surface
                        .borrow_mut()
                        .select(if selected { id } else { "pick:actions" });
                    let mut terminal = Terminal::new(TestBackend::new(100, 40)).unwrap();
                    terminal
                        .draw(|frame| render(frame, &overlay, look, frame.area()))
                        .unwrap();
                    let cells = terminal
                        .backend()
                        .buffer()
                        .content
                        .chunks(100)
                        .find(|cells| {
                            let line: String = cells.iter().map(|cell| cell.symbol()).collect();
                            line.contains(name) && line.contains("this squad")
                        })
                        .unwrap();
                    let words: Vec<_> = name.chars().map(|ch| ch.to_string()).collect();
                    let name_x = cells
                        .windows(words.len())
                        .position(|cells| {
                            cells
                                .iter()
                                .zip(&words)
                                .all(|(cell, word)| cell.symbol() == word)
                        })
                        .unwrap();
                    let leading = name_x - 4;
                    assert_eq!(
                        cells[leading].symbol(),
                        if selected { "›" } else { " " },
                        "{depth:?} {id} selected={selected}: cursor stays in column 1"
                    );
                    assert_eq!(
                        cells[leading + 2].symbol(),
                        "≠",
                        "{depth:?} {id} selected={selected}: override stays in column 3"
                    );
                }
            }
        }
    }

    #[test]
    fn override_count_uses_singular_plural_and_disappears_after_last_reset() {
        let f = fixture("override-count-grammar", "");
        std::fs::write(
            &f.path,
            "[squad.product.board]\nview = 'team'\n[squad.product.theme]\nbase = 'mono'\n",
        )
        .unwrap();
        let mut overlay = Overlay::open(
            Config::read(f.path.clone()).unwrap(),
            Some("product"),
            None,
            None,
        )
        .unwrap();
        let text = |overlay: &Overlay| {
            let mut terminal = Terminal::new(TestBackend::new(100, 40)).unwrap();
            terminal
                .draw(|frame| render(frame, overlay, Look::default(), frame.area()))
                .unwrap();
            terminal
                .backend()
                .buffer()
                .content
                .iter()
                .map(|cell| cell.symbol())
                .collect::<String>()
        };
        assert!(text(&overlay).contains("2 settings differ from all boards"));
        overlay.surface.borrow_mut().select("pick:theme");
        assert!(overlay.reset());
        assert_eq!(overlay.overrides.len(), 1);
        assert!(text(&overlay).contains("1 setting differs from all boards"));
        overlay.surface.borrow_mut().select("board.view");
        assert!(overlay.reset());
        assert!(!text(&overlay).contains("from all boards"));
    }

    #[test]
    fn authored_cli_view_saves_keep_selection_and_the_live_token_window() {
        use crate::board::app::Effect;
        let mut f = factory_fixture("saved-quick-view");
        f.app.meter = Some(crate::board::meter::Meter::new(
            crate::config::TokenRate {
                enabled: true,
                ..Default::default()
            },
            &crate::board::rate::tests::input(100),
            std::time::Instant::now(),
        ));
        f.app
            .open_settings(Config::read(f.path.clone()).unwrap())
            .unwrap();
        f.app
            .settings
            .as_ref()
            .unwrap()
            .surface
            .borrow_mut()
            .select("pick:window");
        cycle_window(&mut f);
        let live_window = f.app.token_window;
        assert_ne!(live_window.label(), "1m");
        assert!(quick_row(&f, "Token window").contains(&live_window.label()));
        edit(&mut f.app, "board.view", "team");
        assert_eq!(press(&mut f.app, KeyCode::Enter), Effect::SaveSetting);
        assert!(f.app.settings.as_mut().unwrap().save());
        f.app.settings_preview();
        assert_eq!(
            f.app
                .settings
                .as_ref()
                .unwrap()
                .surface
                .borrow()
                .picker
                .list
                .selected(),
            Some("board.view")
        );
        let saved = Config::read(f.path.clone()).unwrap();
        assert_eq!(saved.view_source("").unwrap().0.unwrap().name(), "team");
        assert_eq!(
            saved.view_source("product").unwrap().0.unwrap().name(),
            "members"
        );
        assert_eq!(
            f.app.view.as_ref().unwrap().board,
            saved.board("product").unwrap()
        );
        assert!(
            !f.app
                .settings
                .as_ref()
                .unwrap()
                .picks
                .iter()
                .any(|pick| pick.id == "view")
        );
        assert_eq!(f.app.token_window, live_window);
        assert!(quick_row(&f, "Token window").contains(&live_window.label()));
    }

    #[test]
    fn failed_authored_cli_view_saves_preserve_durable_configuration() {
        for (name, value, stale) in [
            ("invalid-quick-view", "not-a-view", false),
            ("stale-quick-view", "team", true),
        ] {
            let mut f = factory_fixture(name);
            edit(&mut f.app, "board.view", value);
            let durable = if stale {
                format!("{}\n# concurrent edit\n", f.original)
            } else {
                f.original.clone()
            };
            std::fs::write(&f.path, &durable).unwrap();
            assert!(!f.app.settings.as_mut().unwrap().save());
            assert_eq!(std::fs::read_to_string(&f.path).unwrap(), durable);
            assert_eq!(
                Config::read(f.path.clone())
                    .unwrap()
                    .view_source("product")
                    .unwrap()
                    .0
                    .unwrap()
                    .name(),
                "members"
            );
            press(&mut f.app, KeyCode::Esc);
            assert!(
                !f.app
                    .settings
                    .as_ref()
                    .unwrap()
                    .picks
                    .iter()
                    .any(|pick| pick.id == "view")
            );
        }
    }

    #[test]
    fn clearing_tab_order_previews_core_order_and_cancel_restores_the_saved_policy() {
        let mut f = fixture("tab-order", "[tabs]\norder = ['product','infra']\n");
        assert_eq!(&f.app.tabs[..2], ["product", "infra"]);
        edit(&mut f.app, "tabs.order", "[]");
        assert_eq!(&f.app.tabs[..2], ["infra", "product"]);
        assert_eq!(std::fs::read_to_string(&f.path).unwrap(), f.original);
        press(&mut f.app, KeyCode::Esc);
        assert_eq!(&f.app.tabs[..2], ["product", "infra"]);
    }

    #[test]
    fn saved_notice_stays_visible_when_the_settings_list_is_scrolled_and_resized() {
        let mut f = fixture("notice", "");
        let look = Look::new(tmt_cli_style::Theme::default());
        press(&mut f.app, KeyCode::End);
        let mut terminal = Terminal::new(TestBackend::new(80, 12)).unwrap();
        terminal
            .draw(|frame| render(frame, f.app.settings.as_ref().unwrap(), look, frame.area()))
            .unwrap();
        edit(&mut f.app, "board.sizes", "[30,70]");
        assert!(f.app.settings.as_mut().unwrap().save());
        for width in [80, 24, 80] {
            let mut terminal = Terminal::new(TestBackend::new(width, 16)).unwrap();
            terminal
                .draw(|frame| render(frame, f.app.settings.as_ref().unwrap(), look, frame.area()))
                .unwrap();
            let text: String = terminal
                .backend()
                .buffer()
                .content
                .iter()
                .map(|cell| cell.symbol())
                .collect();
            assert!(text.contains("Saved layout crew"));
            assert!(
                text.contains("override them."),
                "pinning warning stays complete at width {width}: {text}"
            );
        }
    }
}
