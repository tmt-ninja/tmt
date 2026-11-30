//! An explicit save is the only path from the keyboard setup to configuration.

use super::app::{App, Effect};
use crate::{
    config::{DriverKey, DriverKeys, KeyAction, KeyDriver},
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
    jump: usize,
    jump_changed: bool,
    instructions: String,
    waiting: bool,
    state: DialogState,
    hits: RefCell<DialogHits>,
}

impl Form {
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
        Self {
            guide,
            driver: keys.driver,
            before: keys.settings.clone(),
            slot,
            page: Page::Return,
            chord: Editor::from(binding.map_or("", |key| key.key.as_str())),
            custom: Editor::from(command),
            prefix: binding.is_some_and(|key| key.prefix),
            action,
            jump: 0,
            jump_changed: false,
            instructions: String::new(),
            waiting: false,
            state: DialogState {
                focus: Focus::Field(0),
            },
            hits: Default::default(),
        }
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
                "c copy · r recheck · Esc close".into()
            } else {
                "↑↓ fields · ←→ choices · Esc later".into()
            },
        }
    }

    fn choices(&self) -> &'static [&'static str] {
        if self.driver == KeyDriver::Hosted {
            &[
                "Go to the Ops board",
                "Back to the board",
                "Open the board",
                "Run my command",
            ]
        } else if self.driver == KeyDriver::Herdr {
            &[
                "Go to the Ops board",
                "Back to where I was before z",
                "Open a zoomed board split",
                "Run my command",
                "Open a board split",
                "Go to the squad lead",
            ]
        } else {
            &[
                "Go to the Ops board",
                "Back to where I was before z",
                "Open the board as a popup",
                "Run my command",
                "Open a board split",
                "Go to the squad lead",
            ]
        }
    }

    fn fields(&self) -> Vec<(FieldKind, String)> {
        if self.page == Page::Instructions {
            return Vec::new();
        }
        if self.page == Page::Jump {
            let choices = [
                "Go to its pane",
                "Swap it next to this board",
                "Open its conversation here",
            ];
            return vec![(
                FieldKind::Choice,
                format!("z on an agent   ‹ {} ›", choices[self.jump]),
            )];
        }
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
                    .unwrap_or(&"Go to the Ops board")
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
        let demand = if self.page == Page::Instructions {
            20
        } else {
            fields.len() as u16 + 5
        };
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
        let intro = match (self.page, self.driver) {
            (Page::Instructions, _) => self.instructions.as_str(),
            (Page::Jump, _) => "What should z do on an agent?",
            (Page::Return, KeyDriver::Hosted) => {
                "Press z to open an agent’s terminal. Use this key to come back."
            }
            (Page::Return, _) => {
                "Choose how to return from an agent pane. Clear the key to skip it."
            }
        };
        let width = usize::from(hits.content.width);
        let focused = match self.state.focus {
            Focus::Field(index) => Some(index),
            _ => None,
        };
        let reserved = focused.map_or(0, |_| 1);
        let mut y = hits.content.y;
        for line in super::notes::wrap(intro, width.max(1))
            .into_iter()
            .take(usize::from(hits.content.height).saturating_sub(reserved))
        {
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
        let binding = (!self.chord.as_str().trim().is_empty()).then(|| DriverKey {
            key: self.chord.as_str().trim().to_owned(),
            prefix: self.prefix,
            action,
        });
        let jump = (self.page == Page::Jump && self.jump_changed)
            .then(|| ["jump", "swap right", "inspect"][self.jump].into());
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
            DialogInput::Content(key) if key.code == KeyCode::Enter => Ok(Effect::CloseDriverKeys),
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
                self.state.focus = Focus::Field(0);
                Ok(Effect::None)
            }
            DialogInput::Choose(1) => Ok(Effect::CloseDriverKeys),
            DialogInput::Field(_, key) if self.page == Page::Jump => {
                let jump = step(key.code == KeyCode::Left, self.jump, 3);
                self.jump_changed |= jump != self.jump;
                self.jump = jump;
                Ok(Effect::None)
            }
            DialogInput::Field(0, key) => {
                self.chord.key(key, 30, 24);
                Ok(Effect::None)
            }
            DialogInput::Field(1, _) if self.driver != KeyDriver::Hosted => {
                self.prefix = !self.prefix;
                Ok(Effect::None)
            }
            DialogInput::Field(index, key) if index == fields.len() - 1 && self.action == 3 => {
                self.custom.key(key, 60, 1024);
                Ok(Effect::None)
            }
            DialogInput::Field(_, key) => {
                self.action = step(key.code == KeyCode::Left, self.action, self.choices().len());
                Ok(Effect::None)
            }
            _ => Ok(Effect::None),
        }
    }
}

impl App {
    pub(super) fn edit_terminal_key(&mut self, slot: &'static str, guide: bool) -> Effect {
        if let Some(keys) = &self.driver_keys {
            self.terminal_keys = Some(Form::new(keys, slot, guide));
            self.invalidate_frame_geometry();
        }
        Effect::None
    }

    pub(super) fn terminal_keys_event(&mut self, event: &Event) -> Effect {
        let Some(form) = &mut self.terminal_keys else {
            return Effect::None;
        };
        match form.event(event) {
            Ok(Effect::CloseDriverKeys) => {
                self.terminal_keys = None;
                self.invalidate_frame_geometry();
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
        let Some(form) = &mut self.terminal_keys else {
            return;
        };
        form.waiting = false;
        match result {
            Ok(Some(instructions)) => {
                form.instructions = instructions;
                form.page = Page::Instructions;
                form.state.focus = Focus::Buttons(0);
            }
            Ok(None) => self.terminal_keys = None,
            Err(error) => self.set_notice(Some(error.message), true),
        }
        self.invalidate_frame_geometry();
    }
}

#[cfg(test)]
mod tests {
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
    fn terminal_keys_walk_keeps_focus_visible_and_clamps_at_each_size() {
        let app = App::new(None);
        for driver in [KeyDriver::Hosted, KeyDriver::Tmux, KeyDriver::Herdr] {
            for (width, height) in [(240, 36), (160, 36), (100, 36), (60, 12)] {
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
                    pass(&form, &mut terminal);
                }
                assert_eq!(
                    form.event(&key(KeyCode::Esc)).unwrap(),
                    Effect::CloseDriverKeys
                );
            }
        }
    }
}
