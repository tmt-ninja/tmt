//! Checklist owns every nested screen; no child menu lives in App.menu.
use super::*;
use crate::board::app::{App, Effect, Request as BoardRequest};
use crate::checklist::{
    Code,
    model::{Action, Confirmation, Mutation},
};
use ratatui::crossterm::event::{
    Event, KeyCode, KeyEventKind, KeyModifiers, MouseButton, MouseEvent, MouseEventKind,
};
use tmt_tui::components::{ListRow, PickerEvent, PickerField, PickerInput};

impl App {
    /// A count is a control before the row's text can start a selection.
    pub(in crate::board) fn room_checklist_mouse(&mut self, event: MouseEvent) -> Option<Effect> {
        if event.kind != MouseEventKind::Down(MouseButton::Left) {
            return None;
        }
        let room =
            self.workspace_strip_hits
                .borrow()
                .iter()
                .find_map(|(area, choice)| match choice {
                    crate::board::app::Choice::RoomChecklist(room)
                        if area.contains((event.column, event.row).into()) =>
                    {
                        Some(room.clone())
                    }
                    _ => None,
                })?;
        Some(self.open_room_checklist(room))
    }

    pub(in crate::board) fn open_room_checklist(&mut self, room: String) -> Effect {
        use crate::board::{app::Choice, workspace::OpsTarget};
        let target = OpsTarget::Squad(room.clone());
        if self.loading()
            || self.modal_open()
            || self.input.is_some()
            || !self.workspace_rows().iter().any(|row| row.target == target)
        {
            return Effect::None;
        }
        if self.checklist.as_ref().is_some_and(|c| {
            c.room.as_ref().map(Id::as_str) != Some(room.as_str()) && c.holds_intent()
        }) {
            return self
                .say("Finish the retained Checklist in its original room before opening another.");
        }
        self.choose(Choice::WorkspaceTarget(target.clone()));
        if self.workspace.selected.as_ref() == Some(&target) && self.workspace_selection_visible() {
            self.open_checklist()
        } else {
            Effect::None
        }
    }

    pub(in crate::board) fn checklist_shown(&self) -> bool {
        self.checklist.as_ref().is_some_and(|c| c.active)
    }
    pub(in crate::board) fn open_checklist(&mut self) -> Effect {
        if self.input.is_some()
            || self.settings.is_some()
            || self.theme_picker.is_some()
            || self.cron_list.is_some()
        {
            return self.say("Close the current input or overlay before opening Checklist.");
        }
        self.menu = None;
        let room = if self.workspace_snapshot().is_some() {
            self.workspace_selection_visible()
                .then(|| self.workspace_squad())
                .flatten()
                .and_then(|squad| Id::parse(&squad.room_id).ok())
        } else {
            self.view
                .as_ref()
                .filter(|v| {
                    v.home.is_none()
                        && self
                            .shown_tab()
                            .is_some_and(|tab| !crate::tabs::aggregate(tab))
                })
                .and_then(|v| v.document["squad"]["roomId"].as_str())
                .and_then(|id| Id::parse(id).ok())
        };
        let return_to = Return {
            tab: self.shown_tab().map(str::to_owned),
            room: self
                .view
                .as_ref()
                .and_then(|v| v.document["squad"]["roomId"].as_str())
                .map(str::to_owned),
            pane: self.focused(),
            row: self.row_target(self.selected),
        };
        // A retained draft belongs to its original room even after the board navigates.
        if self
            .checklist
            .as_ref()
            .is_none_or(|c| c.room != room && !c.holds_intent())
        {
            self.checklist_generation += 1;
            self.checklist = Some(Controller::new(self.checklist_generation, room));
        }
        let controller = self.checklist.as_mut().unwrap();
        if !controller.active && controller.screen == Screen::Form {
            controller.form_reopened = true;
        }
        controller.active = true;
        controller.return_to = Some(return_to);
        controller.read()
    }
    pub(in crate::board) fn checklist_event(&mut self, event: &Event) -> Option<Effect> {
        let opener = self.view.as_ref().and_then(|v| v.opener.clone());
        let mut controller = self.checklist.take()?;
        let effect = controller.input(event, opener);
        let hidden = !controller.active && controller.submitting();
        self.checklist_restore(&mut controller);
        self.checklist = Some(controller);
        if hidden {
            return Some(self.say(CHECKLIST_RUNNING));
        }
        Some(effect)
    }
    /// Esc or an outside press: a running update hides and keeps going, as Esc does.
    pub(in crate::board) fn checklist_close(&mut self) -> Effect {
        let Some(mut controller) = self.checklist.take() else {
            return Effect::None;
        };
        controller.active = false;
        controller.invalidate();
        let hidden = controller.submitting();
        self.checklist_restore(&mut controller);
        self.checklist = Some(controller);
        if hidden {
            self.say(CHECKLIST_RUNNING)
        } else {
            Effect::None
        }
    }
    /// After Checklist closes, the board returns to the row and pane it was opened from.
    fn checklist_restore(&mut self, controller: &mut Controller) {
        if !controller.active
            && let Some(saved) = controller.return_to.take()
        {
            let room = self
                .view
                .as_ref()
                .and_then(|v| v.document["squad"]["roomId"].as_str());
            // The workspace already retains its UUID selection and focus while
            // Checklist owns input. Legacy row indexes must not retarget it.
            if self.workspace_snapshot().is_none()
                && self.shown_tab() == saved.tab.as_deref()
                && room == saved.room.as_deref()
            {
                if let Some(target) = saved.row
                    && let Some(index) = (0..self.rows().len())
                        .find(|index| self.row_target(*index).as_ref() == Some(&target))
                {
                    self.select(index);
                }
                if let Some(position) = self
                    .effective_board()
                    .and_then(|board| board.panes.iter().position(|pane| *pane == saved.pane))
                {
                    self.focus = position;
                }
            }
        }
    }
    pub(in crate::board) fn finished_checklist(&mut self, completed: load::Completed) {
        let Some(controller) = &mut self.checklist else {
            return;
        };
        let hidden = !controller.active && controller.submitting();
        if controller.loaded(completed)
            && let Some(current) = controller.current()
        {
            self.notes.observe_room(current, std::time::Instant::now());
        }
        let Some(controller) = &self.checklist else {
            return;
        };
        if hidden && !controller.submitting() {
            let line = controller
                .failure
                .as_ref()
                .map(|error| format!("✕ {}", error.message))
                .or_else(|| controller.notice.clone());
            if let Some(line) = line {
                self.set_notice(Some(format!("{line} · {CHECKLIST_REOPEN}")), false);
            }
        }
    }
}
/// Room Checklist has no key of its own; it opens from Actions or the squad's checklist chip.
const CHECKLIST_REOPEN: &str = "Checklist in Actions reopens it or its result.";
const CHECKLIST_RUNNING: &str =
    "⠋ Updating the checklist. Checklist in Actions reopens it or its result.";
impl Controller {
    /// A submitted update whose result has not arrived.
    fn submitting(&self) -> bool {
        self.pending.is_some() && self.submit.is_some()
    }
    fn holds_intent(&self) -> bool {
        self.draft.is_some() || self.submit.is_some() || !self.unknown.is_empty()
    }

    pub(in crate::board) fn owns_typing(&self) -> bool {
        self.active
            && self.screen == Screen::Form
            && self.pending.is_none()
            && self
                .panel
                .borrow()
                .picker
                .list
                .selected()
                .is_some_and(|field| {
                    self.draft.is_some() && matches!(field, "title" | "body" | "reference")
                })
    }
    pub(super) fn loaded(&mut self, completed: load::Completed) -> bool {
        if self.pending.as_ref() != Some(&completed.key) {
            return false;
        }
        let observed = matches!(
            &completed.outcome,
            load::Outcome::Read(Ok(_)) | load::Outcome::Apply(Ok(_))
        ) || matches!(&completed.outcome, load::Outcome::Apply(Err(error)) if error.current.is_some());
        self.pending = None;
        match completed.outcome {
            load::Outcome::Rooms(result) => match result {
                Ok(rooms) => {
                    self.rooms = rooms;
                    self.failure = None;
                }
                Err(error) => self.failure = Some(error),
            },
            load::Outcome::Read(result) => match result {
                Ok(preview) => {
                    self.preview = Some(preview);
                    self.failure = None;
                    if !self.unknown.is_empty() {
                        self.notice = Some(
                            "Current state refreshed; original update outcome remains unknown."
                                .into(),
                        );
                    }
                }
                Err(error) => self.failure = Some(error),
            },
            load::Outcome::Ids(result) => match result {
                Ok(ids) => {
                    if let Some(preview) = &self.preview {
                        self.draft = Some(forms::Draft::create(preview, ids));
                        self.screen = Screen::Form;
                        self.reset_panel(Some("title"));
                    }
                }
                Err(error) => self.failure = Some(error),
            },
            load::Outcome::Apply(result) => match result {
                Ok(applied) => {
                    let action = self.submit.as_ref().map(action_name).unwrap_or("update");
                    let hidden = applied
                        .item_id
                        .as_ref()
                        .and_then(|id| applied.current.items.iter().find(|v| &v.item.id == id))
                        .is_some_and(|v| !self.matches(v));
                    self.notice = if self.submit.as_ref().is_some_and(|request| {
                        matches!(
                            &request.action,
                            Action::Item {
                                mutation: Mutation::Complete,
                                ..
                            }
                        )
                    }) {
                        Some(format!(
                            "✓ Completed {}{}",
                            self.target_label.as_deref().unwrap_or("item"),
                            if self.unknown.is_empty() {
                                ""
                            } else {
                                ". Original update outcome remains unknown."
                            }
                        ))
                    } else {
                        Some(format!(
                            "✓ Checklist {action} acknowledged{}{}.{}",
                            if applied.changed {
                                ""
                            } else {
                                "; nothing changed"
                            },
                            if hidden {
                                "; item now hidden by filters"
                            } else {
                                ""
                            },
                            if self.unknown.is_empty() {
                                ""
                            } else {
                                " Original update outcome remains unknown."
                            }
                        ))
                    };
                    if let Some(preview) = &mut self.preview {
                        preview.current = applied.current;
                    }
                    self.draft = None;
                    self.submit = None;
                    self.screen = Screen::List;
                    self.focus = 0;
                    self.failure = None;
                }
                Err(error) => {
                    self.reviewed = false;
                    if let Some(draft) = &mut self.draft {
                        draft.fresh = false;
                    }
                    if error.code == Code::OutcomeUnknown {
                        self.unknown.push(self.target_text());
                    }
                    // Authorized conflict current is separate from the retained intent/draft.
                    if let Some(current) = &error.current
                        && let Some(preview) = &mut self.preview
                    {
                        preview.current = *current.clone();
                    }
                    self.failure = Some(error);
                    self.reset_panel(Some("cancel"));
                }
            },
        }
        self.reconcile();
        self.invalidate();
        observed
    }
    fn reset_panel(&self, selected: Option<&str>) {
        *self.panel.borrow_mut() = picker_surface::State::new(None, vec![], None);
        self.readable.set(false);
        *self.reading.borrow_mut() = picker_surface::State::new(None, vec![], None);
        if let Some(id) = selected {
            let rows = self.choice_rows();
            let mut panel = self.panel.borrow_mut();
            panel.reconcile(
                rows.iter()
                    .map(|r| ListRow {
                        id: r.id.clone(),
                        disabled: r.disabled,
                    })
                    .collect(),
            );
            panel.select(id);
        }
    }
    fn reconcile(&self) {
        let rows = self.choice_rows();
        let state = if self.screen == Screen::List {
            &self.list
        } else {
            &self.panel
        };
        state.borrow_mut().reconcile(
            rows.into_iter()
                .map(|row| ListRow {
                    id: row.id,
                    disabled: row.disabled,
                })
                .collect(),
        );
    }
    fn screen(&mut self, screen: Screen, selected: Option<&str>) -> Effect {
        self.screen = screen;
        self.focus = 0;
        self.reset_panel(selected);
        self.reconcile();
        Effect::None
    }
    fn problem(&mut self, message: impl Into<String>) -> Effect {
        self.notice = Some(message.into());
        Effect::None
    }
    pub(super) fn input(&mut self, event: &Event, opener: Option<Vec<String>>) -> Effect {
        if let Event::Resize(..) = event {
            self.invalidate();
            return Effect::None;
        }
        if let Event::Key(key) = event {
            if key.kind == KeyEventKind::Release {
                return Effect::None;
            }
            if matches!(key.code, KeyCode::Esc | KeyCode::Char('q'))
                && !(self.screen == Screen::Form && key.code == KeyCode::Char('q'))
            {
                if self.submitting() {
                    self.active = false;
                    return Effect::None;
                }
                // A confirm or a menu is its own layer and closes first, back to its parent;
                // any other screen hides the dialog where it is.
                return match self.screen.clone() {
                    Screen::Confirm => self.choose("cancel", opener),
                    Screen::Actions | Screen::Filters | Screen::Members(None) => {
                        self.screen(Screen::List, None)
                    }
                    Screen::Members(Some(item)) => self.screen(Screen::Details(item), None),
                    Screen::OrderActions(item) => self.screen(Screen::Reorder, Some(item.as_str())),
                    _ => {
                        self.active = false;
                        self.invalidate();
                        Effect::None
                    }
                };
            }
            if self.pending.is_some() {
                return Effect::None;
            }
            if self.screen == Screen::List && key.modifiers.is_empty() {
                // ↓ past the last row reaches the Filters/Actions chips below the list; ←→
                // move between them and ↑ returns.
                let chips: Vec<_> = self
                    .controls
                    .get()
                    .iter()
                    .enumerate()
                    .filter(|(_, rect)| rect.width > 0)
                    .map(|(index, _)| index + 1)
                    .collect();
                let last = self
                    .rows()
                    .into_iter()
                    .rev()
                    .find(|row| !row.disabled)
                    .map(|row| row.id);
                if self.focus == 0
                    && key.code == KeyCode::Down
                    && !chips.is_empty()
                    && (last.is_none()
                        || self.list.borrow().picker.list.selected() == last.as_deref())
                {
                    self.focus = chips[0];
                    return Effect::None;
                }
                if self.focus > 0 {
                    match key.code {
                        KeyCode::Up => self.focus = 0,
                        KeyCode::Left | KeyCode::Right if !chips.is_empty() => {
                            let at = chips.iter().position(|c| *c == self.focus).unwrap_or(0);
                            let n = chips.len();
                            self.focus =
                                chips[(at + if key.code == KeyCode::Left { n - 1 } else { 1 }) % n];
                        }
                        _ => {}
                    }
                    if key.code != KeyCode::Enter {
                        return Effect::None;
                    }
                }
            }
            if let Screen::Details(_) = self.screen
                && key.modifiers.is_empty()
            {
                // ↓ past the end of the reading reaches the actions; ↑ on the first one reads.
                let first = self
                    .rows()
                    .into_iter()
                    .find(|row| !row.disabled)
                    .map(|row| row.id);
                let to_actions = self.focus == 0 && key.code == KeyCode::Down && {
                    let reading = self.reading.borrow();
                    let scroll = &reading.picker.list.scroll;
                    scroll.offset() >= scroll.limit()
                };
                let to_reading = self.focus == 1
                    && key.code == KeyCode::Up
                    && first.is_some()
                    && self.panel.borrow().picker.list.selected() == first.as_deref();
                if to_actions || to_reading {
                    self.focus = usize::from(to_actions);
                    self.invalidate();
                    return Effect::None;
                }
            }
            if self.screen == Screen::List && self.focus > 0 {
                if key.code == KeyCode::Enter && self.controls.get()[self.focus - 1].width > 0 {
                    return self.screen(
                        if self.focus == 1 {
                            Screen::Filters
                        } else {
                            Screen::Actions
                        },
                        None,
                    );
                }
                return Effect::None;
            }
            if self.screen == Screen::Form {
                let field = self
                    .panel
                    .borrow()
                    .picker
                    .list
                    .selected()
                    .map(str::to_owned);
                if let Some(field) = field
                    && let Some(text) = self.draft.as_mut().and_then(|d| d.text_mut(&field))
                {
                    let limit = match field.as_str() {
                        "body" => 65536,
                        "title" => 1024,
                        _ => 4096,
                    };
                    match key.code {
                        KeyCode::Char('u') if key.modifiers.contains(KeyModifiers::CONTROL) => {
                            text.clear()
                        }
                        KeyCode::Char(ch)
                            if !key
                                .modifiers
                                .intersects(KeyModifiers::CONTROL | KeyModifiers::ALT)
                                && !ch.is_control() =>
                        {
                            if text.len() + ch.len_utf8() <= limit {
                                text.push(ch);
                            }
                        }
                        KeyCode::Backspace => {
                            text.pop();
                        }
                        KeyCode::Enter if field == "body" && text.len() < limit => {
                            text.push('\n');
                        }
                        _ => {}
                    }
                    if matches!(key.code, KeyCode::Char(_) | KeyCode::Backspace)
                        || key.code == KeyCode::Enter && field == "body"
                    {
                        self.invalidate();
                        return Effect::None;
                    }
                }
            }
        }
        if let Event::Paste(value) = event
            && self.screen == Screen::Form
        {
            let field = self
                .panel
                .borrow()
                .picker
                .list
                .selected()
                .map(str::to_owned);
            if let Some(field) = field
                && let Some(text) = self.draft.as_mut().and_then(|d| d.text_mut(&field))
            {
                let limit = match field.as_str() {
                    "body" => 65536,
                    "title" => 1024,
                    _ => 4096,
                };
                if text.len() + value.len() <= limit
                    && value.chars().all(|ch| {
                        !ch.is_control() || field == "body" && matches!(ch, '\n' | '\r' | '\t')
                    })
                {
                    text.push_str(value);
                } else {
                    return self.problem(
                        "Pasted text exceeds the field limit or contains unsupported controls.",
                    );
                }
                self.invalidate();
            }
            return Effect::None;
        }
        if self.screen == Screen::Unknown
            || matches!(self.screen, Screen::Details(_)) && self.focus == 0
        {
            if matches!(event,Event::Key(key) if key.code==KeyCode::Enter)
                && self.screen != Screen::Unknown
            {
                self.focus = 1;
                return Effect::None;
            }
            self.reading.borrow_mut().picker.list.scroll.input(event);
            return Effect::None;
        }
        if let Event::Mouse(mouse) = event
            && self.screen == Screen::List
            && mouse.kind
                == ratatui::crossterm::event::MouseEventKind::Down(
                    ratatui::crossterm::event::MouseButton::Left,
                )
        {
            let control = self
                .controls
                .get()
                .iter()
                .position(|rect| rect.contains((mouse.column, mouse.row).into()));
            if let Some(control) = control {
                return self.screen(
                    if control == 0 {
                        Screen::Filters
                    } else {
                        Screen::Actions
                    },
                    None,
                );
            }
        }
        self.reconcile();
        let input = if self.screen == Screen::List {
            self.list.borrow_mut().input(event, PickerField::List)
        } else {
            self.panel.borrow_mut().input(event, PickerField::List)
        };
        match input {
            Some(PickerInput::Event(PickerEvent::Confirm(id))) => self.choose(&id, opener),
            _ => Effect::None,
        }
    }
    fn choose(&mut self, id: &str, opener: Option<Vec<String>>) -> Effect {
        match self.screen.clone() {
            Screen::Unknown => Effect::None,
            Screen::Rooms => {
                if id == "refresh" {
                    self.read()
                } else if let Ok(room) = Id::parse(id) {
                    self.room = Some(room);
                    self.screen = Screen::List;
                    self.read()
                } else {
                    Effect::None
                }
            }
            Screen::List => {
                if let Ok(item) = Id::parse(id) {
                    self.screen(Screen::Details(item), None)
                } else {
                    Effect::None
                }
            }
            Screen::Actions => match id {
                "refresh" => self.read(),
                "create" if self.writable() => self.task(load::Job::Ids),
                "unknown" => self.screen(Screen::Unknown, None),
                "resume" => {
                    self.form_reopened = true;
                    self.screen(Screen::Form, None)
                }
                "resume-operation" => self.confirm(),
                "reorder" if self.manager() && self.writable() => {
                    self.target_label = None;
                    let current = self.current().unwrap();
                    self.submit = Some(Request {
                        room_id: current.room.id.clone(),
                        checklist_id: current.checklist_id.clone().unwrap(),
                        action: Action::Reorder {
                            inventory_revision: current.inventory_revision.unwrap(),
                            order: current.items.iter().map(|v| v.item.id.clone()).collect(),
                        },
                    });
                    self.reviewed = true;
                    self.screen(Screen::Reorder, None)
                }
                _ => Effect::None,
            },
            Screen::Filters => {
                match id {
                    "squad" => self.assignment = Assignment::All,
                    "unassigned" => self.assignment = Assignment::Unassigned,
                    "member" => return self.screen(Screen::Members(None), None),
                    _ => {}
                }
                self.screen(Screen::List, None)
            }
            Screen::Members(assign) => {
                if let Ok(member) = Id::parse(id) {
                    if assign.is_some() {
                        return self.mutation(Mutation::Assign(member));
                    }
                    self.assignment = Assignment::Member(member);
                }
                self.screen(Screen::List, None)
            }
            Screen::Details(item) => match id {
                "back" => self.screen(Screen::List, None),
                "refresh" => self.read(),
                "edit" if self.writable() => {
                    self.draft = self
                        .preview
                        .as_ref()
                        .and_then(|p| forms::Draft::edit(p, &item));
                    self.screen(Screen::Form, Some("title"))
                }
                "assign" => self.screen(Screen::Members(Some(item.clone())), None),
                "reference" => self
                    .item(&item)
                    .and_then(|v| v.item.content.reference.clone())
                    .map_or(Effect::None, |link| {
                        Effect::Act(BoardRequest::Open { link, opener })
                    }),
                "complete" => self.mutation(Mutation::Complete),
                "unassign" => self.mutation(Mutation::Unassign),
                "archive" => self.mutation(Mutation::Archive),
                "delete" => {
                    let current = self.current().unwrap();
                    let revision = self.item(&item).unwrap().item.revision;
                    self.mutation(Mutation::Delete {
                        inventory_revision: current.inventory_revision.unwrap(),
                        confirmation: Confirmation {
                            item_id: item,
                            item_revision: revision,
                        },
                    })
                }
                _ => Effect::None,
            },
            Screen::Form => match id {
                // Back keeps the draft for Actions → Resume; only Discard drops it.
                "back" => {
                    self.form_reopened = false;
                    self.screen(Screen::List, None)
                }
                "discard" => {
                    self.draft = None;
                    self.submit = None;
                    self.form_reopened = false;
                    self.screen(Screen::List, None)
                }
                "review" => self.review(),
                "refresh" => self.read(),
                "apply" => {
                    let result = self.draft.as_ref().unwrap().submit();
                    match result {
                        Ok(request) => {
                            self.target_label = Some(self.draft.as_ref().unwrap().title.clone());
                            self.submit = Some(request);
                            self.reviewed = true;
                            self.confirm()
                        }
                        Err(error) => self.problem(error.message),
                    }
                }
                _ => Effect::None,
            },
            Screen::Confirm => match id {
                // Cancel returns to the screen that asked for the confirm. Reorder keeps its
                // moved order; any other source drops the reviewed request.
                "cancel" => match self.confirm_from.take() {
                    Some(Screen::Reorder) => self.screen(Screen::Reorder, None),
                    Some(Screen::Details(item) | Screen::Members(Some(item)))
                        if self.item(&item).is_some() =>
                    {
                        self.submit = None;
                        self.screen(Screen::Details(item), None)
                    }
                    Some(source @ (Screen::Form | Screen::Actions)) => {
                        self.submit = None;
                        self.screen(source, None)
                    }
                    _ => {
                        self.submit = None;
                        if self.draft.is_some() {
                            self.screen(Screen::Form, None)
                        } else {
                            self.screen(Screen::List, None)
                        }
                    }
                },
                "refresh" => self.read(),
                "review" => self.review(),
                "confirm" => self.apply(),
                _ => Effect::None,
            },
            Screen::Reorder => match id {
                "cancel" => {
                    self.submit = None;
                    self.screen(Screen::List, None)
                }
                "apply" => self.confirm(),
                _ => Id::parse(id).map_or(Effect::None, |item| {
                    self.screen(Screen::OrderActions(item), None)
                }),
            },
            Screen::OrderActions(item) => {
                let visible = self
                    .current()
                    .map(|current| {
                        current
                            .items
                            .iter()
                            .filter(|view| super::super::conversation_checklist::open_item(view))
                            .map(|view| view.item.id.clone())
                            .collect::<std::collections::BTreeSet<_>>()
                    })
                    .unwrap_or_default();
                if let Some(Request {
                    action: Action::Reorder { order, .. },
                    ..
                }) = &mut self.submit
                {
                    let positions: Vec<_> = order
                        .iter()
                        .enumerate()
                        .filter_map(|(index, id)| visible.contains(id).then_some(index))
                        .collect();
                    if let Some(at) = positions.iter().position(|&index| order[index] == item) {
                        let next = if id == "up" {
                            at.checked_sub(1)
                        } else {
                            at.checked_add(1).filter(|&next| next < positions.len())
                        };
                        if let Some(next) = next {
                            order.swap(positions[at], positions[next]);
                        }
                    }
                }
                self.screen(Screen::Reorder, Some(item.as_str()))
            }
        }
    }
    fn mutation(&mut self, mutation: Mutation) -> Effect {
        if !self.writable() {
            return self.problem("Read current admitted state before submitting.");
        }
        let item_id = match &self.screen {
            Screen::Details(id) => Some(id.clone()),
            Screen::Members(Some(id)) => Some(id.clone()),
            _ => None,
        };
        let Some(item_id) = item_id else {
            return Effect::None;
        };
        let current = self.current().unwrap();
        let Some(item) = self.item(&item_id) else {
            return self.problem("The exact item is no longer available.");
        };
        let revision = item.item.revision;
        let title = item.item.content.title.clone();
        let room_id = current.room.id.clone();
        let checklist_id = current.checklist_id.clone().unwrap();
        self.target_label = Some(title);
        self.submit = Some(Request {
            room_id,
            checklist_id,
            action: Action::Item {
                item_id,
                revision,
                mutation,
            },
        });
        self.reviewed = true;
        self.confirm()
    }
    /// Opens the confirm over the current screen, which Cancel returns to.
    fn confirm(&mut self) -> Effect {
        self.confirm_from = Some(self.screen.clone());
        self.screen(Screen::Confirm, Some("cancel"))
    }
    fn review(&mut self) -> Effect {
        if self.failure.is_some() {
            return self.problem("Refresh admitted current state first; draft remains retained.");
        }
        let Some(preview) = &self.preview else {
            return Effect::None;
        };
        let result = if let Some(draft) = &mut self.draft {
            draft.review(preview)
        } else if let Some(request) = &mut self.submit {
            forms::review(request, preview)
        } else {
            return Effect::None;
        };
        match result {
            Ok(()) => {
                if self.draft.is_some() && self.submit.is_some() {
                    match self.draft.as_ref().unwrap().submit() {
                        Ok(request) => self.submit = Some(request),
                        Err(error) => return self.problem(error.message),
                    }
                }
                self.reviewed = true;
                self.notice=Some("Current expectations reviewed; submit explicitly. Original Unknown stays unknown.".into());
                self.reset_panel(Some("cancel"));
                Effect::None
            }
            Err(error) => self.problem(error.message),
        }
    }
    fn apply(&mut self) -> Effect {
        let confirm_visible = self
            .panel
            .borrow()
            .frame
            .as_ref()
            .and_then(|map| map.list.as_ref())
            .is_some_and(|map| {
                map.geometry.iter().any(|row| {
                    row.id == "confirm" && row.visible.height > 0 && row.visible.width >= 14
                })
            });
        if !confirm_visible {
            return self.problem(
                "Confirm is not visible in the current frame; enlarge or scroll before submitting.",
            );
        }
        let destructive = self.submit.as_ref().is_some_and(|r| {
            matches!(
                r.action,
                Action::Item {
                    mutation: Mutation::Delete { .. },
                    ..
                }
            )
        });
        if destructive && !self.readable.get() {
            return self.problem(
                "Exact target and Cancel/Confirm do not fit readably; enlarge the terminal.",
            );
        }
        if !self.writable() {
            return self.problem("Refresh and review admitted current state before submitting.");
        }
        if !self.reviewed || self.draft.as_ref().is_some_and(|d| !d.fresh) {
            return self.problem("Review the retained draft against current state first.");
        }
        let actor = self.preview.as_ref().unwrap().actor_id.clone();
        let request = self.submit.clone().unwrap();
        self.task(load::Job::Apply {
            actor,
            request: Box::new(request),
        })
    }
}
pub(super) fn action_name(request: &Request) -> &'static str {
    match &request.action {
        Action::Create { .. } => "create",
        Action::Reorder { .. } => "reorder",
        Action::Item { mutation, .. } => match mutation {
            Mutation::Edit(_) => "edit",
            Mutation::Assign(_) => "assign",
            Mutation::Unassign => "unassign",
            Mutation::Complete => "complete",
            Mutation::Reopen => "reopen",
            Mutation::Archive => "archive",
            Mutation::Restore => "restore",
            Mutation::Delete { .. } => "delete",
        },
    }
}
