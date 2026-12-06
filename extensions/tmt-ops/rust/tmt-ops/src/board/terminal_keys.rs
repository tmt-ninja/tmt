//! An explicit save is the only path from the keyboard setup to configuration.

use super::app::{App, Effect};
use crate::{
    config::{DriverKey, DriverKeys, HOST_ACTION_KEY, KeyAction, KeyDriver},
    hotkeys::{KeyObservation, SaveKey},
};
use ratatui::{
    Frame,
    crossterm::event::{Event, KeyCode},
    layout::Rect,
    text::Line,
};
use std::cell::RefCell;
use tmt_cli_style::Role;
use tmt_tui::components::{
    Button, Dialog, DialogHits, DialogInput, DialogKind, DialogLook, DialogState, Editor,
    FieldKind, Focus, Placement, strip,
};

#[derive(Clone, Copy, PartialEq, Eq)]
enum Page {
    Return,
    Jump,
    Instructions,
}

pub(super) struct Form {
    guide: bool,
    driver: KeyDriver,
    before: DriverKeys,
    slot: &'static str,
    page: Page,
    chord: Editor,
    custom: Editor,
    prefix: bool,
    action: usize,
    return_choice: usize,
    jump: usize,
    jump_command: Editor,
    jump_changed: bool,
    instructions: String,
    instructions_top: usize,
    waiting: bool,
    state: DialogState,
    hits: RefCell<DialogHits>,
}

impl Form {
    #[cfg(test)]
    pub(in crate::board) fn capture_geometry(&self) -> serde_json::Value {
        let hits = self.hits.borrow();
        serde_json::json!({
            "focus": format!("{:?}", self.state.focus),
            "fields": format!("{:?}", hits.fields),
            "buttons": format!("{:?}", hits.buttons),
            "outer": format!("{:?}", hits.outer),
        })
    }

    pub(super) fn owns_typing(&self) -> bool {
        matches!(self.state.focus, Focus::Field(index)
            if self.fields().get(index).is_some_and(|(kind, _)| *kind == FieldKind::Text))
    }

    pub(super) fn new(keys: &KeyObservation, slot: &'static str, guide: bool) -> Self {
        let binding = keys
            .settings
            .entries()
            .find(|(name, _)| *name == slot)
            .map(|(_, key)| key);
        let action = match binding.map(|key| &key.action) {
            None | Some(KeyAction::GoToBoard) => 0,
            Some(KeyAction::Back) => 1,
            Some(KeyAction::Popup) => 2,
            Some(KeyAction::Command(_)) => 3,
            Some(KeyAction::Split) => 4,
            Some(KeyAction::Lead) => 5,
        };
        let command = binding
            .and_then(|key| {
                if let KeyAction::Command(argv) = &key.action {
                    Some(argv)
                } else {
                    None
                }
            })
            .map(|argv| {
                argv.iter()
                    .map(|arg| format!("'{}'", arg.replace('\'', "'\\''")))
                    .collect::<Vec<_>>()
                    .join(" ")
            })
            .unwrap_or_default();
        let mut form = Self {
            guide,
            driver: keys.driver,
            before: keys.settings.clone(),
            slot,
            page: Page::Return,
            chord: Editor::from(binding.map_or("", |key| key.key.as_str())),
            custom: Editor::from(command),
            prefix: binding.is_some_and(|key| key.prefix),
            action,
            return_choice: 0,
            jump: 0,
            jump_command: Editor::default(),
            jump_changed: false,
            instructions: String::new(),
            instructions_top: 0,
            waiting: false,
            state: DialogState {
                focus: Focus::Field(0),
            },
            hits: Default::default(),
        };
        // A first-run guide opens on its primary button when its first field takes typing, so
        // keys pressed before the person picks a field are not typed into it (#7365).
        if guide && form.owns_typing() {
            form.state.focus = Focus::Buttons(0);
        }
        form
    }

    fn driver_name(&self) -> &'static str {
        match self.driver {
            KeyDriver::Hosted => "TMT hosted",
            KeyDriver::Tmux => "tmux",
            KeyDriver::Herdr => "Herdr",
        }
    }

    fn dialog(&self) -> Dialog<'static> {
        let title = match (self.guide, self.page, self.driver) {
            (_, Page::Instructions, _) => format!("Finish setup · {}", self.driver_name()),
            (true, _, KeyDriver::Hosted) => "Welcome · TMT hosted".into(),
            (true, Page::Return, _) => format!("Set up Ops for {} · 1 / 2", self.driver_name()),
            (true, Page::Jump, _) => format!("Set up Ops for {} · 2 / 2", self.driver_name()),
            (false, _, _) => format!("Change key · {}", self.driver_name()),
        };
        let buttons = if self.page == Page::Instructions {
            vec![Button::primary("Done"), Button::secondary("Copy")]
        } else {
            let caption = match (self.guide, self.page, self.driver) {
                (true, _, KeyDriver::Hosted) => "Got it",
                (true, Page::Return, _) => "Next",
                _ => "Save",
            };
            let alt = if self.page == Page::Jump {
                "Back"
            } else {
                "Later"
            };
            vec![
                Button::primary(caption).enabled(!self.waiting),
                Button::secondary(alt),
            ]
        };
        Dialog {
            title,
            kind: if self.page == Page::Instructions {
                DialogKind::List
            } else {
                DialogKind::Form
            },
            placement: Placement::Center,
            buttons,
            hints: if self.page == Page::Instructions {
                "↑↓ scroll · c copy · r recheck · Esc close".into()
            } else if self.guide && self.driver != KeyDriver::Hosted {
                "↑↓ choose · Esc later".into()
            } else {
                "↑↓ fields · ←→ choices · Esc later".into()
            },
        }
    }

    fn choices(&self) -> Vec<String> {
        let back = format!("Back to where I was before {HOST_ACTION_KEY}");
        let choices: &[&str] = if self.driver == KeyDriver::Hosted {
            &[
                "Go to the Ops board",
                "Back to the board",
                "Open the board",
                "Run my command",
            ]
        } else if self.driver == KeyDriver::Herdr {
            &[
                "Go to the Ops board",
                &back,
                "Open a zoomed board split",
                "Run my command",
                "Open a board split",
                "Go to the squad lead",
            ]
        } else {
            &[
                "Go to the Ops board",
                &back,
                "Open the board as a popup",
                "Run my command",
                "Open a board split",
                "Go to the squad lead",
            ]
        };
        choices.iter().map(|choice| (*choice).to_owned()).collect()
    }

    fn fields(&self) -> Vec<(FieldKind, String)> {
        if self.page == Page::Instructions {
            return Vec::new();
        }
        if self.page == Page::Jump {
            let mut fields = radio_rows(
                &[
                    "Go to its pane",
                    "Swap it next to this board",
                    "Open its conversation here",
                    "Custom command…",
                ],
                self.jump,
            );
            if self.jump == 3 {
                fields.push((
                    FieldKind::Text,
                    format!("Command   {}", self.jump_command.as_str()),
                ));
            }
            return fields;
        }
        if self.return_picker() {
            let mut fields = radio_rows(
                &[
                    "Prefix + G   ·   uses your prefix",
                    "M-g          ·   no prefix",
                    "Custom key…   ·   → edit",
                    "None         ·   switch windows yourself",
                ],
                self.return_choice,
            );
            if self.return_choice == 2 {
                fields.extend(self.binding_fields());
            }
            return fields;
        }
        self.binding_fields()
    }

    fn return_picker(&self) -> bool {
        self.guide && self.page == Page::Return && self.driver != KeyDriver::Hosted
    }

    fn binding_fields(&self) -> Vec<(FieldKind, String)> {
        let mut fields = vec![(
            FieldKind::Text,
            format!("Key             {}", self.chord.as_str()),
        )];
        if self.driver != KeyDriver::Hosted {
            fields.push((
                FieldKind::Choice,
                format!(
                    "Prefix          ‹ {} ›",
                    if self.prefix { "Yes" } else { "No" }
                ),
            ));
        }
        fields.push((
            FieldKind::Choice,
            format!(
                "Action          ‹ {} ›",
                self.choices()
                    .get(self.action)
                    .map_or("Go to the Ops board", String::as_str)
            ),
        ));
        if self.action == 3 {
            fields.push((
                FieldKind::Text,
                format!("Command         {}", self.custom.as_str()),
            ));
        }
        fields
    }

    pub(super) fn paint(&self, frame: &mut Frame, app: &App, body: Rect) -> Rect {
        let dialog = self.dialog();
        let fields = self.fields();
        let intro = match (self.page, self.driver) {
            (Page::Instructions, _) => self.instructions.clone(),
            (Page::Jump, _) => format!("What should {HOST_ACTION_KEY} do on an agent?"),
            (Page::Return, KeyDriver::Hosted) => format!(
                "Press {HOST_ACTION_KEY} to open an agent’s terminal. Use this key to come back."
            ),
            (Page::Return, _) if self.return_picker() => {
                "From an agent pane, how do you come back here?".into()
            }
            (Page::Return, _) => "Clear the key to stop using it.".into(),
        };
        let tail = if self.return_picker() {
            match self.driver {
                KeyDriver::Tmux => {
                    Some("Ops saves its own ops.tmux.conf. Load it in tmux to use the key.")
                }
                KeyDriver::Herdr => Some("Ops shows what to add to your Herdr configuration."),
                KeyDriver::Hosted => None,
            }
            .map(str::to_owned)
        } else if self.page == Page::Jump {
            let target = app.workspace_snapshot().and_then(|snapshot| {
                let target = app.workspace.selected.as_ref()?;
                snapshot
                    .rows
                    .get(target)
                    .filter(|row| row["pane"]["id"].is_string())
                    .or_else(|| {
                        snapshot
                            .rows
                            .values()
                            .find(|row| row["pane"]["id"].is_string())
                    })
            });
            let preview = match self.jump {
                1 => "swap the agent next to this board".into(),
                2 => "open the agent’s conversation here".into(),
                3 => self.jump_command.as_str().to_owned(),
                _ => target.map_or_else(
                    || "go to the agent’s pane".into(),
                    |row| {
                        let name = row["name"].as_str().unwrap_or("agent");
                        let pane = row["pane"]["id"].as_str().unwrap_or_default();
                        let window = row["pane"]["location"]["window"].as_str();
                        match window {
                            Some(window) => format!("{name} → {window}, pane {pane}"),
                            None => format!("{name} → pane {pane}"),
                        }
                    },
                ),
            };
            let back = match self.return_choice {
                0 => "prefix + G",
                1 => "M-g",
                2 => self.chord.as_str(),
                _ => "switch windows",
            };
            Some(format!("Preview   z → {preview}   ·   Back: {back}"))
        } else {
            None
        };
        let width = usize::from(dialog.areas(body, [72, 4], false).content.width).max(1);
        let intro = super::notes::wrap(&intro, width);
        let tail = tail.map_or_else(Vec::new, |text| super::notes::wrap(&text, width));
        // The shared modal reserves two borders, the footer and its position row.
        let demand = u16::try_from(intro.len() + fields.len() + tail.len() + 4).unwrap_or(u16::MAX);
        let areas = dialog.areas(body, [72, demand], false);
        let look = app.look();
        let mut hits = dialog.paint(
            areas,
            &self.state,
            frame.buffer_mut(),
            DialogLook {
                theme: &look.theme,
                depth: look.depth,
                active: true,
                hovered: None,
            },
        );
        let width = usize::from(hits.content.width);
        let focused = match self.state.focus {
            Focus::Field(index) => Some(index),
            _ => None,
        };
        let reserved = focused.map_or(0, |_| 1);
        let mut y = hits.content.y;
        let visible = usize::from(hits.content.height).saturating_sub(reserved);
        let top = self
            .instructions_top
            .min(intro.len().saturating_sub(visible));
        for line in intro.into_iter().skip(top).take(visible) {
            strip::paint_left(
                frame.buffer_mut(),
                Rect::new(hits.content.x, y, hits.content.width, 1),
                Line::styled(line, look.role(Role::Muted)),
            );
            y += 1;
        }
        let room = usize::from(hits.content.bottom().saturating_sub(y));
        let first = focused.unwrap_or(0).saturating_sub(room.saturating_sub(1));
        hits.fields.resize(fields.len(), Rect::default());
        for (index, (_, text)) in fields.iter().enumerate().skip(first).take(room) {
            let rect = Rect::new(hits.content.x, y, hits.content.width, 1);
            strip::paint_left(
                frame.buffer_mut(),
                rect,
                Line::styled(
                    super::view::fit(text, width),
                    look.selected(focused == Some(index), look.role(Role::Text)),
                ),
            );
            hits.fields[index] = rect;
            y += 1;
        }
        for line in tail
            .into_iter()
            .take(usize::from(hits.content.bottom().saturating_sub(y)))
        {
            strip::paint_left(
                frame.buffer_mut(),
                Rect::new(hits.content.x, y, hits.content.width, 1),
                Line::styled(line, look.role(Role::Muted)),
            );
            y += 1;
        }
        let outer = hits.outer;
        self.hits.replace(hits);
        outer
    }

    fn save(&mut self) -> Result<Effect, String> {
        let action = match self.action {
            1 => KeyAction::Back,
            2 => KeyAction::Popup,
            3 => KeyAction::Command(
                tmt_cli_style::help::shell_words(self.custom.as_str())
                    .filter(|argv| !argv.is_empty())
                    .ok_or("Enter a command with valid quoting.")?,
            ),
            4 => KeyAction::Split,
            5 => KeyAction::Lead,
            _ => KeyAction::GoToBoard,
        };
        let reset = |key: &str, prefix| {
            Some(DriverKey {
                key: key.into(),
                prefix,
                action: KeyAction::GoToBoard,
            })
        };
        let binding = match (self.page, self.return_choice) {
            (Page::Jump, 0) => reset("G", true),
            (Page::Jump, 1) => reset("M-g", false),
            (Page::Jump, 3) => None,
            _ => (!self.chord.as_str().trim().is_empty()).then(|| DriverKey {
                key: self.chord.as_str().trim().to_owned(),
                prefix: self.prefix,
                action,
            }),
        };
        let jump = if self.page == Page::Jump && self.jump_changed {
            Some(match self.jump {
                0 => "jump".into(),
                1 => "swap right".into(),
                2 => "inspect".into(),
                _ => {
                    let command = format!("run {}", self.jump_command.as_str().trim());
                    crate::action::Action::parse(&command)?;
                    command
                }
            })
        } else {
            None
        };
        self.waiting = true;
        Ok(Effect::SaveDriverKey(Box::new(SaveKey {
            driver: self.driver,
            slot: self.slot,
            binding,
            before: Box::new(self.before.clone()),
            jump,
        })))
    }

    fn event(&mut self, event: &Event) -> Result<Effect, String> {
        let dialog = self.dialog();
        let fields: Vec<_> = self.fields().into_iter().map(|(kind, _)| kind).collect();
        let input = match event {
            Event::Key(key) => self.state.key(dialog.kind, key, &fields, &dialog.buttons),
            Event::Mouse(mouse) => self
                .state
                .mouse(mouse, &self.hits.borrow(), &dialog.buttons),
            _ => DialogInput::Ignored,
        };
        let step = |left: bool, at: usize, len: usize| {
            if left {
                at.saturating_sub(1)
            } else {
                (at + 1).min(len - 1)
            }
        };
        match input {
            DialogInput::Cancel => Ok(Effect::CloseDriverKeys),
            DialogInput::Choose(0) if self.page == Page::Instructions => {
                Ok(Effect::CloseDriverKeys)
            }
            DialogInput::Choose(1) if self.page == Page::Instructions => {
                Ok(Effect::CopyDriverInstructions)
            }
            DialogInput::Content(key) if key.code == KeyCode::Char('c') => {
                Ok(Effect::CopyDriverInstructions)
            }
            DialogInput::Content(key) if key.code == KeyCode::Char('r') => {
                Ok(Effect::RefreshDriverKeys)
            }
            DialogInput::Content(key) if self.page == Page::Instructions => {
                match key.code {
                    KeyCode::Up => self.instructions_top = self.instructions_top.saturating_sub(1),
                    KeyCode::Down => {
                        let area = self.hits.borrow().content;
                        let lines =
                            super::notes::wrap(&self.instructions, usize::from(area.width).max(1));
                        self.instructions_top = (self.instructions_top + 1)
                            .min(lines.len().saturating_sub(usize::from(area.height)));
                    }
                    KeyCode::Left | KeyCode::Right => {
                        let Focus::Buttons(at) = self.state.focus else {
                            return Ok(Effect::None);
                        };
                        self.state.focus = Focus::Buttons(step(
                            key.code == KeyCode::Left,
                            at,
                            dialog.buttons.len(),
                        ));
                    }
                    KeyCode::Enter if self.state.focus == Focus::Buttons(1) => {
                        return Ok(Effect::CopyDriverInstructions);
                    }
                    KeyCode::Enter => return Ok(Effect::CloseDriverKeys),
                    _ => {}
                }
                Ok(Effect::None)
            }
            DialogInput::Choose(0)
                if self.guide && self.page == Page::Return && self.driver != KeyDriver::Hosted =>
            {
                self.page = Page::Jump;
                self.state.focus = Focus::Field(0);
                Ok(Effect::None)
            }
            DialogInput::Choose(0) if !self.waiting => self.save(),
            DialogInput::Choose(1) if self.page == Page::Jump => {
                self.page = Page::Return;
                self.state.focus = Focus::Field(self.return_choice);
                Ok(Effect::None)
            }
            DialogInput::Choose(1) => Ok(Effect::CloseDriverKeys),
            DialogInput::Moved => {
                if let Focus::Field(index @ 0..=3) = self.state.focus {
                    if self.page == Page::Jump {
                        self.jump_changed |= self.jump != index;
                        self.jump = index;
                    } else if self.return_picker() {
                        self.return_choice = index;
                    }
                }
                Ok(Effect::None)
            }
            DialogInput::Field(_, key) if self.page == Page::Jump => {
                if self.state.focus == Focus::Field(4) {
                    self.jump_command.key(key, 60, 1024);
                    self.jump_changed = true;
                }
                Ok(Effect::None)
            }
            DialogInput::Field(2, key) if self.return_picker() && key.code == KeyCode::Right => {
                self.state.focus = Focus::Field(4);
                Ok(Effect::None)
            }
            DialogInput::Field(index, key) => {
                let offset = if self.return_picker() { 4 } else { 0 };
                match index.checked_sub(offset) {
                    Some(0) => {
                        self.chord.key(key, 30, 24);
                    }
                    Some(1) if self.driver != KeyDriver::Hosted => self.prefix = !self.prefix,
                    Some(index) if index == fields.len() - offset - 1 && self.action == 3 => {
                        self.custom.key(key, 60, 1024);
                    }
                    Some(_) => {
                        self.action =
                            step(key.code == KeyCode::Left, self.action, self.choices().len())
                    }
                    None => {}
                }
                Ok(Effect::None)
            }
            _ => Ok(Effect::None),
        }
    }
}

fn radio_rows(labels: &[&str], choice: usize) -> Vec<(FieldKind, String)> {
    labels
        .iter()
        .enumerate()
        .map(|(index, label)| {
            let mark = if index == choice { '●' } else { '○' };
            (FieldKind::Choice, format!("{mark} {label}"))
        })
        .collect()
}

impl App {
    pub(super) fn edit_terminal_key(&mut self, slot: &'static str, guide: bool) -> Effect {
        if let Some(keys) = &self.driver_keys {
            let draft = self.terminal_keys_draft.take().filter(|form| {
                form.driver == keys.driver
                    && form.slot == slot
                    && (form.guide == guide || form.page == Page::Instructions)
                    && (form.before == keys.settings
                        || form.waiting
                        || form.page == Page::Instructions)
            });
            self.terminal_keys = Some(draft.unwrap_or_else(|| Form::new(keys, slot, guide)));
            self.invalidate_frame_geometry();
        }
        Effect::None
    }

    pub(super) fn hide_terminal_keys(&mut self) {
        if let Some(form) = self.terminal_keys.take() {
            self.terminal_keys_draft = (form.page != Page::Instructions).then_some(form);
            if self
                .terminal_keys_draft
                .as_ref()
                .is_some_and(|form| form.waiting)
            {
                self.set_notice(Some("Saving terminal keys…".into()), false);
            }
        }
        self.invalidate_frame_geometry();
    }

    pub(super) fn terminal_keys_event(&mut self, event: &Event) -> Effect {
        let Some(form) = &mut self.terminal_keys else {
            return Effect::None;
        };
        match form.event(event) {
            Ok(Effect::CloseDriverKeys) => {
                self.hide_terminal_keys();
                Effect::None
            }
            Ok(Effect::CopyDriverInstructions) => {
                let text = form.instructions.clone();
                self.link_copy(text)
            }
            Ok(effect) => effect,
            Err(error) => self.say(error),
        }
    }

    pub(super) fn terminal_key_saved(
        &mut self,
        result: Result<Option<String>, crate::core::SquadError>,
    ) {
        let pending = if self.terminal_keys.as_ref().is_some_and(|form| form.waiting) {
            &mut self.terminal_keys
        } else {
            &mut self.terminal_keys_draft
        };
        let Some(form) = pending.as_mut().filter(|form| form.waiting) else {
            return;
        };
        form.waiting = false;
        match result {
            Ok(Some(instructions)) => {
                form.instructions = instructions;
                form.instructions_top = 0;
                form.page = Page::Instructions;
                form.state.focus = Focus::Buttons(0);
            }
            Ok(None) => *pending = None,
            Err(error) => self.set_notice(Some(error.message), true),
        }
        self.invalidate_frame_geometry();
    }
}

#[cfg(test)]
pub(in crate::board) mod tests {
    use super::*;
    use ratatui::{
        Terminal,
        backend::TestBackend,
        crossterm::event::{KeyEvent, KeyModifiers},
    };

    fn observation(driver: KeyDriver) -> KeyObservation {
        KeyObservation {
            driver,
            pane: None,
            return_key: None,
            rows: Vec::new(),
            settings: DriverKeys {
                popup: None,
                pane: None,
                lead: None,
                back_chosen: false,
                back: Some(DriverKey {
                    key: if driver == KeyDriver::Hosted {
                        "C-g"
                    } else {
                        "G"
                    }
                    .into(),
                    prefix: driver != KeyDriver::Hosted,
                    action: KeyAction::GoToBoard,
                }),
            },
            configured: false,
            show_guide: true,
        }
    }

    pub(in crate::board) fn capture_case(
        scene: &str,
        look: crate::look::Look,
        width: u16,
        height: u16,
    ) -> App {
        let mut app = crate::board::app::workspace::tests::board();
        let view = app.view.as_mut().unwrap();
        view.look = look;
        // The workspace fixture resolves squad looks from the process environment.
        // Every captured scene uses the explicitly requested look instead.
        view.home.as_mut().unwrap().workspace.squad_looks.clear();
        if scene == "terminal-keys-before" {
            return app;
        }
        let driver = if scene.contains("hosted") {
            KeyDriver::Hosted
        } else if scene.contains("herdr") {
            KeyDriver::Herdr
        } else {
            KeyDriver::Tmux
        };
        let mut keys = observation(driver);
        keys.pane = match driver {
            KeyDriver::Hosted => None,
            KeyDriver::Tmux => Some("%5".into()),
            KeyDriver::Herdr => Some("w1:p1".into()),
        };
        let label = if driver == KeyDriver::Hosted {
            "C-g"
        } else {
            "C-b G"
        };
        let taken = scene.ends_with("taken");
        if !taken && (driver == KeyDriver::Hosted || !scene.contains("-setup-")) {
            keys.return_key = Some(label.into());
        }
        keys.rows.push(crate::hotkeys::KeyRow {
            slot: "back",
            label: label.into(),
            description: if taken {
                "Taken: last-window".into()
            } else {
                "Go to the Ops board".into()
            },
            taken,
        });
        if driver == KeyDriver::Tmux {
            keys.rows.push(crate::hotkeys::KeyRow {
                slot: "popup",
                label: "C-b S".into(),
                description: "Open the board as a popup".into(),
                taken: false,
            });
        }
        app.driver = driver;
        app.driver_keys = Some(keys);
        if scene.contains("-setup-") {
            app.edit_terminal_key("back", true);
            let form = app.terminal_keys.as_mut().unwrap();
            if scene.ends_with("-z") {
                form.page = Page::Jump;
            } else if scene.ends_with("-copy") {
                form.page = Page::Instructions;
                form.state.focus = Focus::Buttons(0);
                form.instructions = if driver == KeyDriver::Herdr {
                    "Add the block to Herdr’s configuration.\n[[keys.command]]\nkey = \"prefix+G\"\ntype = \"pane\"\ncommand = \"tmt ops hotkeys invoke return; exit $?\"\nRun herdr config check, then reload Herdr.".into()
                } else {
                    "Add this line to ~/.tmux.conf if it is missing:\nsource-file -q ~/.config/tmt/ops.tmux.conf\nReload: tmux source-file ~/.tmux.conf\nCheck: tmux list-keys -T prefix G".into()
                };
            }
        } else if scene.ends_with("-edit") {
            app.edit_terminal_key("back", false);
        } else if scene.ends_with("-keys") || taken {
            let mut terminal = Terminal::new(TestBackend::new(width, height)).unwrap();
            terminal
                .draw(|frame| {
                    crate::board::view::prepare(&mut app, frame.area());
                    crate::board::view::render(frame, &app);
                })
                .unwrap();
            let anchor = app
                .workspace_strip_hits
                .borrow()
                .iter()
                .find_map(|(rect, choice)| {
                    matches!(choice, crate::board::app::Choice::DriverKeys(_)).then_some(*rect)
                });
            if let Some(anchor) = anchor {
                app.open_driver_keys(anchor);
            }
        }
        app
    }

    #[test]
    fn the_terminal_keys_guide_follows_the_close_rule() {
        let build = || {
            let mut app = crate::board::app::workspace::tests::board();
            app.driver_keys = Some(observation(KeyDriver::Tmux));
            app.edit_terminal_key("back", true);
            app
        };
        crate::board::home::tests::dialog_dismiss::assert_close_rule(
            &mut build(),
            &mut build(),
            super::super::app::Overlay::TerminalKeys,
        );
    }

    #[test]
    fn tmux_finish_fits_the_instructions_and_c_copies_the_complete_text() {
        let mut app = capture_case("tmux-setup-copy", App::new(None).look(), 100, 36);
        let instructions = app.terminal_keys.as_ref().unwrap().instructions.clone();
        let mut terminal = Terminal::new(TestBackend::new(100, 36)).unwrap();
        terminal
            .draw(|frame| {
                app.terminal_keys
                    .as_ref()
                    .unwrap()
                    .paint(frame, &app, frame.area());
            })
            .unwrap();
        let hits = app.terminal_keys.as_ref().unwrap().hits.borrow();
        assert_eq!(
            usize::from(hits.content.height),
            instructions.lines().count()
        );
        drop(hits);
        assert!(matches!(
            app.terminal_keys_event(&Event::Key(KeyEvent::new(KeyCode::Char('c'), KeyModifiers::NONE))),
            Effect::Act(super::super::app::Request::Copy { text, .. })
                if text == instructions
                    && text.contains("tmux source-file ~/.tmux.conf")
                    && text.ends_with("tmux list-keys -T prefix G")
        ));
    }

    #[test]
    fn terminal_keys_menu_walk_stays_on_drawn_choices() {
        let key = |code| KeyEvent::new(code, KeyModifiers::NONE);
        for (width, height) in [
            (240, 36),
            (160, 36),
            (100, 36),
            (60, 36),
            (44, 36),
            (80, 12),
        ] {
            for scene in ["hosted-keys", "tmux-keys", "tmux-taken", "herdr-keys"] {
                let mut app = capture_case(scene, App::new(None).look(), width, height);
                let Some(menu) = &app.menu else {
                    assert!(width <= 60, "missing menu at {width} for {scene}");
                    continue;
                };
                let first = menu.selected;
                let last = menu.entries.len() - 1;
                let mut terminal = Terminal::new(TestBackend::new(width, height)).unwrap();
                let pass = |app: &mut App, terminal: &mut Terminal<TestBackend>, index| {
                    terminal
                        .draw(|frame| {
                            crate::board::view::prepare(app, frame.area());
                            crate::board::view::render(frame, app);
                        })
                        .unwrap();
                    let menu = app.menu.as_ref().unwrap();
                    assert_eq!(menu.selected, index, "{scene}: {width}×{height}");
                    let surface = menu.surface.borrow();
                    let area = surface
                        .as_ref()
                        .and_then(|surface| surface.outer())
                        .unwrap();
                    let cursor_visible = (area.y..area.bottom()).any(|y| {
                        (area.x..area.right())
                            .any(|x| terminal.backend().buffer()[(x, y)].symbol() == "›")
                    });
                    assert!(cursor_visible, "{scene}: {width}×{height}");
                };
                app.key(key(KeyCode::Up));
                pass(&mut app, &mut terminal, first);
                for index in first..=last {
                    pass(&mut app, &mut terminal, index);
                    app.key(key(KeyCode::Tab));
                    pass(&mut app, &mut terminal, index);
                    app.key(key(KeyCode::Down));
                }
                pass(&mut app, &mut terminal, last);
                for index in (first..last).rev() {
                    app.key(key(KeyCode::Up));
                    pass(&mut app, &mut terminal, index);
                }
                app.key(key(KeyCode::Esc));
                assert!(app.menu.is_none());
            }
        }
    }

    #[test]
    fn terminal_keys_walk_keeps_focus_visible_and_clamps_at_each_size() {
        let app = App::new(None);
        for driver in [KeyDriver::Hosted, KeyDriver::Tmux, KeyDriver::Herdr] {
            for (width, height) in [
                (240, 36),
                (160, 36),
                (100, 36),
                (60, 36),
                (44, 36),
                (80, 12),
            ] {
                let mut form = Form::new(&observation(driver), "back", true);
                let mut terminal = Terminal::new(TestBackend::new(width, height)).unwrap();
                let key = |code| Event::Key(KeyEvent::new(code, KeyModifiers::NONE));
                let pass = |form: &Form, terminal: &mut Terminal<TestBackend>| {
                    terminal
                        .draw(|frame| {
                            form.paint(frame, &app, frame.area());
                        })
                        .unwrap();
                    let hits = form.hits.borrow();
                    match form.state.focus {
                        Focus::Field(index) => assert!(
                            !hits.fields[index].is_empty(),
                            "{driver:?} {width}×{height}"
                        ),
                        Focus::Buttons(index) => assert!(
                            hits.buttons[index].is_some_and(|hit| !hit.is_empty()),
                            "{driver:?} {width}×{height}"
                        ),
                    }
                };
                let bottom = form.fields().len();
                for _ in 0..=bottom + 1 {
                    pass(&form, &mut terminal);
                    assert_eq!(form.event(&key(KeyCode::Down)).unwrap(), Effect::None);
                }
                assert_eq!(form.state.focus, Focus::Buttons(0));
                for _ in 0..=bottom + 1 {
                    assert_eq!(form.event(&key(KeyCode::Up)).unwrap(), Effect::None);
                    pass(&form, &mut terminal);
                }
                assert_eq!(form.state.focus, Focus::Field(0));
                assert_eq!(form.event(&key(KeyCode::Tab)).unwrap(), Effect::None);
                assert_eq!(form.state.focus, Focus::Field(0));
                if driver != KeyDriver::Hosted {
                    assert_eq!(form.event(&key(KeyCode::Enter)).unwrap(), Effect::None);
                    assert!(form.page == Page::Jump);
                    for index in 0..=4 {
                        assert_eq!(form.state.focus, Focus::Field(index));
                        pass(&form, &mut terminal);
                        assert_eq!(form.event(&key(KeyCode::Tab)).unwrap(), Effect::None);
                        assert_eq!(form.state.focus, Focus::Field(index));
                        assert_eq!(form.event(&key(KeyCode::Down)).unwrap(), Effect::None);
                    }
                    pass(&form, &mut terminal);
                    assert_eq!(form.state.focus, Focus::Buttons(0));
                    assert_eq!(form.event(&key(KeyCode::Down)).unwrap(), Effect::None);
                    assert_eq!(form.state.focus, Focus::Buttons(0));
                    for index in (0..=4).rev() {
                        assert_eq!(form.event(&key(KeyCode::Up)).unwrap(), Effect::None);
                        assert_eq!(form.state.focus, Focus::Field(index));
                        pass(&form, &mut terminal);
                    }
                    assert_eq!(form.event(&key(KeyCode::Up)).unwrap(), Effect::None);
                    assert_eq!(form.state.focus, Focus::Field(0));
                    form.page = Page::Instructions;
                    form.state.focus = Focus::Buttons(0);
                    form.instructions = "One line of setup instructions\n".repeat(40);
                    pass(&form, &mut terminal);
                    assert_eq!(form.event(&key(KeyCode::Up)).unwrap(), Effect::None);
                    assert_eq!(form.instructions_top, 0);
                    assert_eq!(form.event(&key(KeyCode::Down)).unwrap(), Effect::None);
                    assert_eq!(form.instructions_top, 1);
                    assert_eq!(form.event(&key(KeyCode::Right)).unwrap(), Effect::None);
                    assert_eq!(form.state.focus, Focus::Buttons(1));
                    pass(&form, &mut terminal);
                    assert_eq!(form.event(&key(KeyCode::Tab)).unwrap(), Effect::None);
                    assert_eq!(form.state.focus, Focus::Buttons(1));
                }
                assert_eq!(
                    form.event(&key(KeyCode::Esc)).unwrap(),
                    Effect::CloseDriverKeys
                );
            }
        }
    }

    /// #7365: keys pressed before the person picks a field never land in the first-run Key field.
    #[test]
    fn first_run_hosted_welcome_ignores_typing_until_a_field_is_picked() {
        let key = |code| Event::Key(KeyEvent::new(code, KeyModifiers::NONE));
        let mut form = Form::new(&observation(KeyDriver::Hosted), "back", true);
        let chord = form.chord.as_str().to_owned();
        assert_eq!(form.state.focus, Focus::Buttons(0));
        assert!(!form.owns_typing());
        for code in [KeyCode::Char('1'), KeyCode::Char('z'), KeyCode::Backspace] {
            assert_eq!(form.event(&key(code)).unwrap(), Effect::None);
        }
        assert_eq!(form.chord.as_str(), chord);
        assert_eq!(form.event(&key(KeyCode::Up)).unwrap(), Effect::None);
        assert_eq!(form.event(&key(KeyCode::Up)).unwrap(), Effect::None);
        assert_eq!(form.state.focus, Focus::Field(0));
        assert!(form.owns_typing());
        // The explicit Change-key dialog still opens ready to type.
        let change = Form::new(&observation(KeyDriver::Hosted), "back", false);
        assert_eq!(change.state.focus, Focus::Field(0));
    }
}
