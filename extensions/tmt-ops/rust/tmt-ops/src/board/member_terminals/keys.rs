//! The keys of a member's terminals (#5991): `t` opens one, `⏎` types into the selected one in
//! the right panel, `z` shows it full screen, `x` closes it (asking first while a program runs),
//! and the back key (Ctrl-g) returns to the list. Each one only changes board state or queues a
//! lane task; nothing here calls Core.
use super::Row;
use crate::{
    action::OpsUiAction,
    board::{
        app::{App, Choice, Effect, Overlay, TerminalKeyOwner},
        terminal_tab::{discovery::Address, tab::Condition},
        workspace::OpsTarget,
    },
};
use ratatui::{
    Frame,
    crossterm::event::{Event, KeyCode, KeyEvent, MouseButton, MouseEvent, MouseEventKind},
    layout::Rect,
    text::Line,
};
use std::cell::RefCell;
use tmt_cli_style::Role;
use tmt_pty_protocol::{NAME_LIMIT, display_name};
use tmt_tui::components::{
    Button, Dialog, DialogHits, DialogInput, DialogKind, DialogLook, DialogState, Editor,
    FieldKind, Focus, Placement, strip, terminal::paste_bytes,
};

const NAME_FIELD: &[FieldKind] = &[FieldKind::Text];

pub(in crate::board) struct RenameForm {
    identity: String,
    terminal: String,
    name: Editor,
    state: DialogState,
    hits: RefCell<DialogHits>,
}

fn rename_dialog() -> Dialog<'static> {
    Dialog {
        title: "Rename terminal".into(),
        kind: DialogKind::Form,
        placement: Placement::Center,
        buttons: vec![Button::primary("Save"), Button::secondary("Cancel")],
        hints: "Leave blank to reset".into(),
    }
}

impl RenameForm {
    pub(in crate::board) fn editing(&self) -> bool {
        matches!(self.state.focus, Focus::Field(_))
    }
}

/// Whether a frame or stream key names one of these terminals rather than a member.
pub(in crate::board) fn is_terminal_key(key: &str) -> bool {
    key.starts_with("term_")
}

impl App {
    pub(in crate::board) fn can_type_in_terminal(&self, row: &Row) -> bool {
        !row.ended
            && self
                .terminal
                .view(&row.id)
                .is_some_and(|view| view.condition == Condition::Live)
    }

    /// A press on the selected terminal panel focuses it without changing the viewport.
    pub(in crate::board) fn terminal_panel_focus(&mut self, event: MouseEvent) -> Option<Effect> {
        if self.framed() || event.kind != MouseEventKind::Down(MouseButton::Left) {
            return None;
        }
        let (_, row) = self.selected_terminal()?;
        if row.ended {
            return None;
        }
        self.terminals
            .panel_contains(&row.id, (event.column, event.row).into())
            .then(|| self.terminal_action(OpsUiAction::TerminalType))
    }

    pub(in crate::board) fn terminal_action(&mut self, action: OpsUiAction) -> Effect {
        match action {
            OpsUiAction::TerminalNew => {
                let Some(identity) = self.terminals_owner().map(str::to_owned) else {
                    return Effect::None;
                };
                if !self.bound_member(&identity) {
                    return self.say("Only an agent with a live pane has terminals.");
                }
                self.terminals.open(&identity);
                Effect::None
            }
            OpsUiAction::TerminalType => {
                let Some((_, row)) = self.selected_terminal() else {
                    return Effect::None;
                };
                if row.ended {
                    return self.say("This terminal has ended; x removes it.");
                }
                if !self.can_type_in_terminal(row) {
                    return self.say("You can type when the terminal is ready.");
                }
                let id = row.id.clone();
                self.terminals.set_typing(Some(&id));
                self.focus = 1;
                Effect::None
            }
            OpsUiAction::TerminalFullScreen => {
                let Some((_, row)) = self.selected_terminal() else {
                    return Effect::None;
                };
                if row.ended {
                    return self.say("This terminal has ended; x removes it.");
                }
                let id = row.id.clone();
                self.terminals.set_typing(None);
                self.terminal.open_frame(&id);
                self.invalidate_frame_geometry();
                Effect::None
            }
            OpsUiAction::TerminalRename => {
                let Some((_, row)) = self.selected_terminal() else {
                    return Effect::None;
                };
                let terminal = row.id.clone();
                self.open_terminal_rename(&terminal)
            }
            OpsUiAction::TerminalClose => {
                let Some((identity, row)) = self.selected_terminal() else {
                    return Effect::None;
                };
                let (identity, id, title, ended, busy, program) = (
                    identity.to_owned(),
                    row.id.clone(),
                    row.title(),
                    row.ended,
                    row.busy,
                    row.program.clone(),
                );
                if ended {
                    self.terminals.forget(&identity, &id);
                    self.select_member_of(&identity);
                    return Effect::None;
                }
                if busy {
                    return self.confirm(
                        format!("Close {title}?"),
                        vec![match program {
                            Some(program) => format!(
                                "A program is still running ({}). Closing ends it.",
                                program_label(&program)
                            ),
                            None => "A program is still running. Closing ends it.".into(),
                        }],
                        "Close".into(),
                        Choice::CloseTerminal {
                            identity,
                            terminal: id,
                        },
                    );
                }
                self.terminals.close(&identity, &id, false);
                Effect::None
            }
            _ => Effect::None,
        }
    }

    pub(in crate::board) fn open_terminal_rename(&mut self, terminal: &str) -> Effect {
        let Some((identity, row)) = self.terminals.find(terminal).filter(|(_, row)| !row.ended)
        else {
            return Effect::None;
        };
        self.terminal_rename = Some(RenameForm {
            name: Editor::from(row.name.as_deref().unwrap_or("")),
            identity: identity.into(),
            terminal: terminal.into(),
            state: DialogState::new(NAME_FIELD, &rename_dialog().buttons),
            hits: RefCell::new(DialogHits::default()),
        });
        Effect::None
    }

    pub(in crate::board) fn terminal_rename_event(&mut self, event: &Event) -> Effect {
        let Some(form) = self.terminal_rename.as_mut() else {
            return Effect::None;
        };
        let dialog = rename_dialog();
        let input = match event {
            Event::Key(key) => form
                .state
                .key(dialog.kind, key, NAME_FIELD, &dialog.buttons),
            Event::Mouse(mouse) => form
                .state
                .mouse(mouse, &form.hits.borrow(), &dialog.buttons),
            Event::Paste(text) if form.editing() => {
                if let Some(text) = display_name(text) {
                    form.name.insert(&text, NAME_LIMIT);
                }
                return Effect::None;
            }
            _ => return Effect::None,
        };
        match input {
            DialogInput::Field(_, key) => {
                if !matches!(key.code, KeyCode::Char(ch) if ch != ' ' && display_name(ch.encode_utf8(&mut [0; 4])).is_none())
                {
                    form.name.key(key, NAME_LIMIT as u16 + 1, NAME_LIMIT);
                }
            }
            DialogInput::Cancel | DialogInput::Choose(1) => {
                self.close_overlay(Overlay::TerminalRename);
            }
            DialogInput::Choose(0) => {
                let form = self.terminal_rename.take().expect("open rename form");
                let name = form.name.as_str().trim();
                self.terminals.rename(
                    form.identity,
                    form.terminal,
                    (!name.is_empty()).then(|| name.to_owned()),
                );
            }
            _ => {}
        }
        Effect::None
    }

    pub(in crate::board) fn render_terminal_rename(&self, frame: &mut Frame, area: Rect) {
        let Some(form) = self.terminal_rename.as_ref() else {
            return;
        };
        let look = self.look();
        let dialog = rename_dialog();
        let areas = dialog.areas(area, [NAME_LIMIT as u16 + 5, 5], false);
        let mut hits = dialog.paint(
            areas,
            &form.state,
            frame.buffer_mut(),
            DialogLook {
                theme: &look.theme,
                depth: look.depth,
                active: true,
                hovered: None,
            },
        );
        if !areas.content.is_empty() {
            let field = Rect {
                height: 1,
                ..areas.content
            };
            let style = crate::board::input_field::style(look, false);
            strip::paint_left(
                frame.buffer_mut(),
                field,
                Line::styled(" ".repeat(usize::from(field.width)), style),
            );
            let layout = form.name.layout(field.width);
            let cursor = layout.paint(
                frame.buffer_mut(),
                field,
                layout.cursor.0,
                form.name.selection(),
                style,
                look.selection(),
            );
            if form.editing()
                && let Some(cursor) = cursor
            {
                frame.set_cursor_position(cursor);
            }
            hits.fields.push(field);
        }
        self.peek_areas
            .set(Overlay::TerminalRename, Some(hits.outer));
        form.hits.replace(hits);
    }

    /// The confirmed close of a busy terminal ends its program.
    pub(in crate::board) fn close_terminal_confirmed(
        &mut self,
        identity: &str,
        terminal: &str,
    ) -> Effect {
        self.terminals.close(identity, terminal, true);
        Effect::None
    }

    /// Back on the member row after its terminal row went away.
    fn select_member_of(&mut self, identity: &str) {
        if let Some(OpsTarget::Terminal { room_id, .. }) = self.workspace.selected.clone() {
            self.workspace.selected = Some(OpsTarget::Member {
                room_id,
                identity_id: identity.to_owned(),
            });
            self.invalidate_frame_geometry();
        }
    }

    /// The terminal keys go to while typing in the right panel: still selected and live.
    fn typing_terminal(&mut self) -> Option<String> {
        let typing = self.terminals.typing()?.to_owned();
        let live = self
            .selected_terminal()
            .is_some_and(|(_, row)| row.id == typing && !row.ended);
        if !live {
            self.terminals.set_typing(None);
            return None;
        }
        Some(typing)
    }

    /// While typing in the right panel every key is the terminal's, byte for byte, except the
    /// back key, which returns to the list.
    pub(in crate::board) fn terminal_typing_key(
        &mut self,
        key: KeyEvent,
    ) -> Option<(Effect, TerminalKeyOwner)> {
        if self.framed() {
            return None;
        }
        self.typing_terminal()?;
        if self.back_key(key) {
            self.terminals.set_typing(None);
            self.focus = 0;
            return Some((Effect::None, TerminalKeyOwner::Board));
        }
        Some((Effect::None, TerminalKeyOwner::Child))
    }

    pub(in crate::board) fn terminal_typing_paste(&mut self, text: &str) -> Option<Effect> {
        if self.framed() {
            return None;
        }
        self.typing_terminal()?;
        if !text.is_empty() {
            self.send_terminal_input(|modes| Some(paste_bytes(text, modes)));
        }
        Some(Effect::None)
    }

    /// The terminal stream the board keeps open, when it is one of these terminals: the one
    /// full screen, else the live one selected in the list.
    pub(in crate::board) fn wanted_terminal_stream(&self) -> Option<(String, Address)> {
        if let Some((_, address)) = self.standalone.framed_shell(self.terminal.framed()) {
            return Some((address.pane.clone(), address.clone()));
        }
        let id = match self.terminal.framed() {
            Some(key) if is_terminal_key(key) => key.to_owned(),
            Some(_) => return None,
            None => {
                let (_, row) = self.selected_terminal()?;
                if row.ended {
                    return None;
                }
                row.id.clone()
            }
        };
        let (_, row) = self.terminals.find(&id)?;
        Some((
            id.clone(),
            Address {
                socket: row.socket.clone(),
                pane: id,
            },
        ))
    }
}

/// The widest a program's name runs in the close confirm, in display cells (#6112 review);
/// a longer one ends in an ellipsis, and the dialog itself never outgrows the board.
const PROGRAM_COLUMNS: usize = 24;

pub(super) fn program_label(program: &str) -> String {
    crate::board::view::fit(
        program,
        PROGRAM_COLUMNS.min(unicode_width::UnicodeWidthStr::width(program)),
    )
}
