//! Declared tab controls; public reads are requested by demand, never from input.
use super::super::{
    app::{App, Effect},
    shell::OpsTab,
};
use ratatui::crossterm::event::{MouseButton, MouseEvent, MouseEventKind};
#[derive(Clone, Copy, Debug)]
pub(in crate::board) enum Control {
    Range(u8),
    Plan(usize),
    PreviousTime,
    NextTime,
    /// A timeline cell: the start of the first interval inside it.
    Now,
    MatrixCell(usize, usize, Option<super::route_matrix::Header>),
    MatrixExpand,
    MatrixScope,
    MatrixEdit,
    /// Allow the selected blocked route once.
    Allow,
    /// Personal focus for the selected member: `Some` for one hour, `None` ends it.
    Focus(bool),
    /// Release the selected pair's held messages.
    Resume,
    /// Read the selected member's decisions.
    Why,
    /// Tab: the next section of the left column.
    Section,
    PreviousSection,
    SelectSection(super::Section),
    /// `[` or `]`: the previous or next deck page.
    Turn(bool),
    /// Focus the deck on one page.
    Page(super::DeckPage),
    /// Select the Rules page's "N ended" row.
    EndedRow,
    /// Open or fold the ended rules under their row.
    EndedOpen,
    Bar(bool),
    /// A Jobs row.
    Job(usize),
    /// Pause or resume, run now, edit or add a job.
    JobPause,
    JobRun,
    JobEdit,
    JobNew,
    /// Turn the selected plan on or off, after Core's preview.
    PlanToggle,
    /// Say which command edits the selected plan.
    PlanEdit,
    PlanNew,
    JobOpen,
    /// The Digest owner view: choose the owner, select, apply or dismiss a card.
    OwnerChoose,
    OwnerCard(usize),
    OwnerApply(usize),
    OwnerDismiss(usize),
}
impl App {
    /// A bound action on the Orchestration tab: its own controls, and the list moves read as moves
    /// through members, plans or matrix cells. Any other action keeps its usual meaning.
    pub(in crate::board) fn orchestration_bound(
        &mut self,
        action: crate::action::OpsUiAction,
    ) -> Option<Effect> {
        use super::Section;
        use crate::action::OpsUiAction as Ui;
        let focus = self.orchestration.focus();
        let rules = self.orchestration.on_page(super::DeckPage::Rules);
        let jobs = self.orchestration.on_page(super::DeckPage::Jobs);
        if action == Ui::Zoom {
            return Some(self.activity_zoom());
        }
        if action == Ui::DeckPrevious || action == Ui::DeckNext {
            return Some(self.orchestration_control(Control::Turn(action == Ui::DeckNext)));
        }
        if action == Ui::OwnerView {
            return Some(self.owner_toggle());
        }
        if self.orchestration.on_page(super::DeckPage::Owner)
            && let Some(effect) = self.owner_bound(action)
        {
            return Some(effect);
        }
        if action == Ui::DismissSuggestion {
            return Some(Effect::None);
        }
        if focus == Section::Matrix
            && let Some(effect) = self.matrix_bound(action)
        {
            return Some(effect);
        }
        let control = match action {
            Ui::Fold | Ui::Expand if focus == Section::Chart => Control::Bar(action == Ui::Expand),
            Ui::Previous | Ui::Next | Ui::First | Ui::Last if focus == Section::Agents => {
                let rows = super::super::digest_dashboard::activity_visible_rows(self);
                let at = rows
                    .iter()
                    .position(|index| *index == self.selected)
                    .unwrap_or(0);
                let position = match action {
                    Ui::Previous => at.saturating_sub(1),
                    Ui::Next => (at + 1).min(rows.len().saturating_sub(1)),
                    Ui::First => 0,
                    _ => rows.len().saturating_sub(1),
                };
                if let Some(&index) = rows.get(position) {
                    self.workspace_select(index);
                }
                return Some(Effect::None);
            }
            // Up and down bring each allowance provider into the band's one line (#7232).
            Ui::Previous | Ui::Next | Ui::First | Ui::Last if focus == Section::Chart => {
                self.digest_allowance.step(
                    matches!(action, Ui::Next | Ui::Last),
                    matches!(action, Ui::First | Ui::Last),
                );
                return Some(Effect::None);
            }
            Ui::OrchestrationDay => Control::Range(1),
            Ui::OrchestrationWeek => Control::Range(7),
            Ui::OrchestrationMonth => Control::Range(30),
            Ui::OrchestrationPlans => Control::Page(super::DeckPage::Rules),
            Ui::OrchestrationNow => Control::Now,
            Ui::OrchestrationEarlier => Control::PreviousTime,
            Ui::OrchestrationLater => Control::NextTime,
            Ui::AllowOnce => Control::Allow,
            Ui::FocusHour => Control::Focus(true),
            Ui::EndFocus => Control::Focus(false),
            Ui::ReleaseHeld if focus == Section::Matrix => Control::Resume,
            // r does it now everywhere: release a held pair, or run the selected job (#7256).
            Ui::ReleaseHeld if jobs => Control::JobRun,
            Ui::ReleaseHeld => return Some(Effect::None),
            Ui::Why if matches!(focus, Section::Chart | Section::Agents) || jobs => {
                return Some(self.workspace_action(Ui::WorkspaceSnapshots));
            }
            Ui::Why => Control::Why,
            Ui::OrchestrationSection => Control::Section,
            Ui::JobPause => Control::JobPause,
            Ui::JobRun => Control::JobRun,
            Ui::OrchestrationEdit if rules => Control::PlanEdit,
            Ui::OrchestrationEdit => Control::JobEdit,
            Ui::JobNew if jobs => Control::JobNew,
            Ui::JobNew if rules => Control::PlanNew,
            Ui::JobNew => return Some(Effect::None),
            Ui::PlanToggle if rules => Control::PlanToggle,
            // Space turns things on and off: a rule, or a job's pause (#7256).
            Ui::PlanToggle if jobs => Control::JobPause,
            Ui::PlanToggle => return Some(Effect::None),
            Ui::PlanOnly if jobs => Control::JobOpen,
            Ui::PlanOnly if focus == Section::Agents => {
                let effect = if self.workspace_selected_member().is_some() {
                    self.perform(
                        &crate::action::Action::parse("talk").expect("factory Talk action"),
                    )
                } else {
                    Effect::None
                };
                return Some(effect);
            }
            Ui::PlanOnly if rules && self.orchestration.on_ended => Control::EndedOpen,
            Ui::PlanOnly if rules => Control::PlanEdit,
            Ui::PlanOnly => return Some(Effect::None),
            Ui::Fold => Control::PreviousTime,
            Ui::Expand => Control::NextTime,
            Ui::Previous | Ui::Next | Ui::First | Ui::Last if jobs => {
                let state = &self.orchestration;
                let rows = &state.snapshot()?.jobs.listed()?.rows;
                let current = rows
                    .iter()
                    .position(|job| Some(&job.job_id) == state.job.as_ref())
                    .unwrap_or(0);
                let last = rows.len().saturating_sub(1);
                Control::Job(match action {
                    Ui::Previous => current.saturating_sub(1),
                    Ui::Next => (current + 1).min(last),
                    Ui::First => 0,
                    _ => last,
                })
            }
            Ui::Previous | Ui::Next | Ui::First | Ui::Last if rules => {
                let state = &self.orchestration;
                let rows = state.rule_rows();
                let current = state
                    .selected_rule_row()
                    .and_then(|row| rows.iter().position(|r| *r == row))
                    .unwrap_or(0);
                let index = match action {
                    Ui::Previous => current.saturating_sub(1),
                    Ui::Next => (current + 1).min(rows.len().saturating_sub(1)),
                    Ui::First => 0,
                    _ => rows.len().saturating_sub(1),
                };
                match rows.get(index)? {
                    super::RuleRow::Plan(plan) => Control::Plan(*plan),
                    super::RuleRow::Ended(_) => Control::EndedRow,
                }
            }
            Ui::Previous | Ui::Next | Ui::First | Ui::Last => return Some(Effect::None),
            _ => return None,
        };
        Some(self.orchestration_control(control))
    }
    pub(in crate::board) fn orchestration_mouse(&mut self, mouse: MouseEvent) -> Option<Effect> {
        if mouse.kind != MouseEventKind::Down(MouseButton::Left) {
            return None;
        }
        let control = self
            .orchestration
            .hits
            .borrow()
            .iter()
            .find(|(rect, _)| rect.contains((mouse.column, mouse.row).into()))
            .map(|(_, c)| *c)?;
        Some(self.orchestration_control(control))
    }
    pub(in crate::board) fn orchestration_control(&mut self, control: Control) -> Effect {
        if self.shell.tab != OpsTab::Activity {
            return Effect::None;
        }
        match control {
            Control::MatrixCell(row, column, header) => {
                return self.matrix_select(row, column, header);
            }
            Control::MatrixExpand => return self.matrix_expand(),
            Control::MatrixScope => return self.matrix_scopes(),
            Control::MatrixEdit => return self.matrix_edit(),
            Control::Allow if self.orchestration.focus() == super::Section::Matrix => {
                return self.matrix_allow();
            }
            Control::PlanNew | Control::PlanEdit => {
                return self.activity_plan_open(matches!(control, Control::PlanNew));
            }
            Control::JobOpen => return self.orchestration_job_message(),
            Control::OwnerChoose
            | Control::OwnerCard(_)
            | Control::OwnerApply(_)
            | Control::OwnerDismiss(_) => return self.owner_control(control),
            _ => {}
        }
        if matches!(control, Control::Resume)
            && self.orchestration.focus() == super::Section::Matrix
            && (self.orchestration.failure.is_some()
                || self.orchestration.unavailable
                || self
                    .orchestration
                    .snapshot()
                    .is_none_or(|s| s.sending.routes.is_none()))
        {
            return Effect::Refresh;
        }
        if let Some(effect) = self.orchestration_action(control) {
            return effect;
        }
        if matches!(control, Control::Why) {
            return self.orchestration_open_why();
        }
        let focusable = matches!(control, Control::Section | Control::PreviousSection)
            .then(|| super::super::activity_tab::focusable(self))
            .unwrap_or_default();
        let state = &mut self.orchestration;
        match control {
            Control::MatrixCell(..)
            | Control::MatrixExpand
            | Control::MatrixScope
            | Control::MatrixEdit
            | Control::OwnerChoose
            | Control::OwnerCard(_)
            | Control::OwnerApply(_)
            | Control::OwnerDismiss(_)
            | Control::Allow
            | Control::Focus(_)
            | Control::Resume
            | Control::JobPause
            | Control::JobRun
            | Control::JobEdit
            | Control::JobNew
            | Control::PlanToggle
            | Control::PlanNew
            | Control::PlanEdit
            | Control::JobOpen => {}
            Control::Why => {}
            Control::Bar(forward) => {
                let count = self.orchestration.chart_bars.get();
                if let Some(at) = self.orchestration.selected_bar(count) {
                    self.orchestration.bar = Some(if forward {
                        (at + 1).min(count - 1)
                    } else {
                        at.saturating_sub(1)
                    });
                }
            }
            Control::SelectSection(section) => {
                state.section = section;
                state.zoom = None;
                if section != super::Section::Matrix {
                    state.matrix.expanded = false;
                }
            }
            Control::Section | Control::PreviousSection if !focusable.is_empty() => {
                let sections = focusable;
                let at = sections
                    .iter()
                    .position(|s| *s == state.focus())
                    .unwrap_or(0);
                let step = if matches!(control, Control::PreviousSection) {
                    sections.len() - 1
                } else {
                    1
                };
                state.section = sections[(at + step) % sections.len()];
                state.zoom = None;
                if state.section != super::Section::Matrix {
                    state.matrix.expanded = false;
                }
            }
            Control::Section | Control::PreviousSection => {}
            Control::Turn(later) => {
                state.turn_deck(later);
            }
            Control::EndedRow => {
                state.section = super::Section::Deck;
                state.deck = super::DeckPage::Rules;
                state.on_ended = true;
            }
            Control::EndedOpen => state.ended_open = !state.ended_open,
            Control::Page(page) => {
                state.section = super::Section::Deck;
                state.deck = page;
                state.matrix.expanded = false;
            }
            Control::Job(index) => {
                let job = state
                    .snapshot()
                    .and_then(|s| s.jobs.listed()?.rows.get(index))
                    .map(|job| job.job_id.clone());
                if job.is_some() {
                    state.section = super::Section::Deck;
                    state.deck = super::DeckPage::Jobs;
                    state.job = job;
                }
            }
            Control::Range(days) => state.range(days),
            Control::Now => state.now(crate::status::now_ms()),
            Control::Plan(index) => {
                state.on_ended = false;
                state.section = super::Section::Deck;
                state.deck = super::DeckPage::Rules;
                state.plan_selection = state
                    .snapshot()
                    .and_then(|s| s.document.plans.get(index))
                    .and_then(|p| p["id"].as_str().map(str::to_owned));
            }
            Control::PreviousTime | Control::NextTime => {
                state.step(matches!(control, Control::NextTime));
            }
        }
        self.invalidate_frame_geometry();
        Effect::None
    }
    fn orchestration_open_why(&mut self) -> Effect {
        let state = &self.orchestration;
        // The selected member's decisions; with a matrix cell, those to its recipient.
        let Some(snapshot) = state.snapshot() else {
            return Effect::None;
        };
        let find = |id: &Option<String>| {
            snapshot
                .document
                .members
                .iter()
                .find(|m| Some(&m.identity_id) == id.as_ref())
        };
        let (who, target) = if state.focus() == super::Section::Matrix {
            let Some((from, to)) = super::route_matrix::selected(self) else {
                return Effect::None;
            };
            if state.matrix.header == Some(super::route_matrix::Header::Recipient) {
                (Some(to), None)
            } else {
                (Some(from), state.matrix.header.is_none().then_some(to))
            }
        } else {
            (find(&state.selected), find(&state.target))
        };
        let Some(who) = who else {
            return Effect::None;
        };
        let cell = state.focus() == super::Section::Matrix;
        // On a cell, what Core records on delivery belongs to the recipient: its page
        // first, and `a` reads the sender's.
        let why = match target.filter(|to| cell && to.identity_id != who.identity_id) {
            Some(to) => super::why::Why::new(
                to.identity_id.clone(),
                to.name.clone(),
                Some((who.name.clone(), to.name.clone())),
                Some((who.identity_id.clone(), who.name.clone())),
            ),
            None => super::why::Why::new(who.identity_id.clone(), who.name.clone(), None, None),
        };
        let effect = super::why::read(&why, None);
        self.orchestration.why = Some(std::cell::RefCell::new(why));
        self.invalidate_frame_geometry();
        effect
    }
    /// Enter on the selected job opens its full stored message.
    fn orchestration_job_message(&self) -> Effect {
        let state = &self.orchestration;
        let Some(job) = state
            .selected_job()
            .filter(|_| state.on_page(super::DeckPage::Jobs))
        else {
            return Effect::None;
        };
        Effect::Orchestration(super::write::Task {
            step: super::write::Step::JobMessage {
                job_id: job.job_id.clone(),
            },
        })
    }
}

impl App {
    /// The write and journal controls: each starts Core's preview (or read) on the lane.
    fn orchestration_action(&mut self, control: Control) -> Option<Effect> {
        if let Some(result) = self.orchestration_job(control) {
            return Some(result.unwrap_or_else(|notice| self.say(notice)));
        }
        match self.orchestration_request(control)? {
            Ok(effect) => Some(effect),
            Err(notice) => Some(self.say(notice)),
        }
    }
    /// The squad that holds `room_id`, by name, from the workspace roster.
    fn orchestration_squad(&self, room_id: &str) -> String {
        self.workspace_snapshot()
            .and_then(|w| w.roster.squads.iter().find(|s| s.room_id == room_id))
            .map_or_else(|| room_id.to_owned(), |s| s.name.clone())
    }
    /// The job controls: pause and run now confirm first; edit and new open the Timers forms.
    /// `Err` is a notice for a control that has nothing to do here.
    fn orchestration_job(&mut self, control: Control) -> Option<Result<Effect, String>> {
        use super::write::{JobForm, JobOp, Step, Task};
        use crate::cron_service::rows::JobState;
        if !matches!(
            control,
            Control::JobPause | Control::JobRun | Control::JobEdit | Control::JobNew
        ) {
            return None;
        }
        let state = &self.orchestration;
        let snapshot = state.snapshot()?;
        match &snapshot.jobs {
            super::model::Jobs::Listed(_) => {}
            super::model::Jobs::Unavailable => {
                return Some(Err("This Core does not list jobs.".into()));
            }
            super::model::Jobs::Failed(reason) => {
                return Some(Err(format!("Could not read jobs · {reason}")));
            }
        }
        if matches!(control, Control::JobNew) {
            let member = snapshot
                .document
                .members
                .iter()
                .find(|m| Some(&m.identity_id) == state.selected.as_ref())?;
            let room = self.workspace_snapshot().and_then(|w| {
                w.roster
                    .squads
                    .iter()
                    .find(|s| s.members.contains(&member.identity_id))
                    .map(|s| (s.name.clone(), s.room_id.clone()))
            });
            let Some((squad, room_id)) = room else {
                return Some(Err(format!(
                    "{} is in no squad to add a job to.",
                    member.name
                )));
            };
            return Some(Ok(Effect::Orchestration(Task {
                step: Step::JobForm(JobForm::New {
                    squad,
                    room_id,
                    owner: member.name.clone(),
                }),
            })));
        }
        let Some(job) = state
            .selected_job()
            .filter(|_| state.on_page(super::DeckPage::Jobs))
        else {
            return Some(Err("Tab to Jobs and select a job first.".into()));
        };
        let Some(key) = job.key.clone() else {
            return Some(Err(format!(
                "{} was made with tmt orch job; change it there.",
                job.display_id
            )));
        };
        let squad = self.orchestration_squad(&key.room_id);
        let name = format!("{} · {}", job.display_id, job.name());
        let revision = job.revision;
        let task = |op| {
            Box::new(Task {
                step: Step::Job {
                    key: key.clone(),
                    revision,
                    squad: squad.clone(),
                    op,
                },
            })
        };
        let choice = super::super::app::Choice::OrchestrationTask;
        Some(Ok(match control {
            Control::JobPause => match job.state {
                JobState::NoOwner => {
                    return Some(Err(format!(
                        "{} has no owner; reassign it in Timers.",
                        job.display_id
                    )));
                }
                JobState::Paused => self.confirm(
                    format!("Resume {name}?"),
                    vec![format!("{} runs on its schedule again.", job.display_id)],
                    "Resume".into(),
                    choice(task(JobOp::Resume)),
                ),
                _ => self.confirm(
                    format!("Pause {name}?"),
                    vec![format!(
                        "{} stops running until it is resumed.",
                        job.display_id
                    )],
                    "Pause".into(),
                    choice(task(JobOp::Pause)),
                ),
            },
            Control::JobRun => self.confirm(
                format!("Run {name} now?"),
                vec![format!(
                    "Sends its message to {} once now; the schedule does not change.",
                    job.owner_name.as_deref().unwrap_or("its owner")
                )],
                "Run now".into(),
                choice(task(JobOp::Run)),
            ),
            _ => Effect::Orchestration(Task {
                step: Step::JobForm(JobForm::Edit {
                    job_id: job.job_id.clone(),
                    key,
                    revision,
                    squad,
                }),
            }),
        }))
    }
    /// `Err` is a notice for a control that has nothing to do here.
    fn orchestration_request(&self, control: Control) -> Option<Result<Effect, String>> {
        use super::write::{Step, Task};
        let state = &self.orchestration;
        let snapshot = state.snapshot()?;
        let members = &snapshot.document.members;
        let member =
            |id: &Option<String>| members.iter().find(|m| Some(&m.identity_id) == id.as_ref());
        let preview = |title: String, mutation: serde_json::Value| {
            Some(Ok(Effect::Orchestration(Task {
                step: Step::Preview { title, mutation },
            })))
        };
        if !snapshot.writes
            && matches!(
                control,
                Control::Allow | Control::Focus(_) | Control::Resume | Control::PlanToggle
            )
        {
            return Some(Err("This Core does not offer Orchestration changes.".into()));
        }
        let now = crate::status::now_ms();
        match control {
            Control::Allow => {
                let (from, to) = (member(&state.selected)?, member(&state.target)?);
                let route = snapshot.sending.route(&from.identity_id, &to.identity_id)?;
                if route.verdict != super::model::Verdict::Blocked {
                    return Some(Err(format!(
                        "{} may already message {}; nothing to allow.",
                        from.name, to.name
                    )));
                }
                // Until the sender's current slot ends, at most 24 hours.
                let cap = now + 86_400_000;
                let until = from.next_change_at_ms.map_or(cap, |end| end.min(cap));
                preview(
                    format!("Allow {} → {} once", from.name, to.name),
                    serde_json::json!({"kind": "route.allow", "fromId": from.identity_id, "toId": to.identity_id, "untilMs": until}),
                )
            }
            Control::PlanToggle => {
                let id = state.plan_selection.as_ref()?;
                let plan = snapshot
                    .document
                    .plans
                    .iter()
                    .find(|p| p["id"].as_str() == Some(id))?;
                let on = plan["enabled"].as_bool() != Some(true);
                let mut candidate = plan.clone();
                candidate["enabled"] = on.into();
                preview(
                    format!(
                        "Turn {} {}",
                        if on { "on" } else { "off" },
                        plan["name"].as_str().unwrap_or("?")
                    ),
                    serde_json::json!({"kind": "plan.set", "plan": id, "candidate": candidate}),
                )
            }
            Control::Focus(on) => {
                let selected_usage =
                    self.workspace_selected_member()
                        .and_then(|target| match target {
                            super::super::workspace::OpsTarget::Member { identity_id, .. } => {
                                Some(identity_id.clone())
                            }
                            _ => None,
                        });
                let who = member(&selected_usage).or_else(|| member(&state.selected))?;
                if on {
                    preview(
                        format!("Focus {} for one hour", who.name),
                        serde_json::json!({"kind": "focus.set", "identityId": who.identity_id, "startMs": now, "endMs": now + 3_600_000}),
                    )
                } else {
                    preview(
                        format!("End {}'s focus", who.name),
                        serde_json::json!({"kind": "focus.clear", "identityId": who.identity_id}),
                    )
                }
            }
            Control::Resume => {
                let (a, b) = if state.focus() == super::Section::Matrix {
                    if state.matrix.header.is_some() || !state.follow_now {
                        return Some(Err("Select a current route to release messages.".into()));
                    }
                    super::route_matrix::selected(self)?
                } else {
                    (member(&state.selected)?, member(&state.target)?)
                };
                let held = snapshot
                    .sending
                    .pair(&a.identity_id, &b.identity_id)
                    .is_some_and(|pair| pair.held);
                if !held {
                    return Some(Err(format!(
                        "Nothing is held between {} and {}.",
                        a.name, b.name
                    )));
                }
                preview(
                    format!("Release held {} ⇄ {}", a.name, b.name),
                    serde_json::json!({"kind": "talks.resume", "aId": a.identity_id, "bId": b.identity_id}),
                )
            }
            _ => None,
        }
    }

    pub(in crate::board) fn finished_orchestration(
        &mut self,
        completed: super::write::Completed,
    ) -> Effect {
        use super::write::{Step, preview_lines};
        if let Some(effect) = self.owner_finished(&completed) {
            return effect;
        }
        if matches!(&completed.task.step, Step::Preview { .. })
            && let Some(form) = &mut self.orchestration.form
        {
            form.waiting = false;
        }
        match (completed.task.step, completed.result) {
            (Step::Preview { title, .. }, Ok(preview)) => {
                let names = self
                    .orchestration
                    .snapshot()
                    .map(|s| s.document.members.clone())
                    .unwrap_or_default();
                let lines = preview_lines(&preview, |id| {
                    names
                        .iter()
                        .find(|m| m.identity_id == id)
                        .map_or_else(|| id.to_owned(), |m| m.name.clone())
                });
                // The button names what it does, as every confirm in the board does.
                let action = match preview["mutation"]["kind"].as_str() {
                    Some("talks.resume") => "Release",
                    Some("route.allow") => "Allow once",
                    Some("focus.set") => "Focus",
                    Some("focus.clear") => "End focus",
                    Some("plan.add") => "Save",
                    Some("plan.rm") => "Delete",
                    Some("plan.set") if title.starts_with("Turn on") => "Turn on",
                    Some("plan.set") if title.starts_with("Turn off") => "Turn off",
                    Some("plan.set") => "Save",
                    _ => "Apply",
                };
                let choice = super::super::app::Choice::OrchestrationApply(Box::new(preview));
                // A reviewed rule edit (Review rule changes) opens on Save; every other confirm
                // opens on Cancel.
                if action == "Save" {
                    self.confirm_reviewed(title, lines, action.into(), choice)
                } else {
                    self.confirm(title, lines, action.into(), choice)
                }
            }
            (Step::Apply(preview), Ok(_)) => {
                let notice = match preview["mutation"]["kind"].as_str() {
                    Some("plan.add") => "Rule added",
                    Some("plan.set") => "Rule saved",
                    Some("plan.rm") => "Rule deleted",
                    Some("talks.resume") => "Held talk released",
                    _ => "Orchestration saved",
                };
                if notice.starts_with("Rule")
                    && self
                        .orchestration
                        .form
                        .as_ref()
                        .is_some_and(|form| form.shown)
                {
                    self.orchestration.form = None;
                }
                self.set_notice(Some(notice.into()), false);
                Effect::Refresh
            }
            (Step::Job { .. }, Ok(done)) => {
                self.set_notice(done["done"].as_str().map(str::to_owned), false);
                self.orchestration.job_message = None;
                Effect::Refresh
            }
            (Step::JobMessage { job_id }, Ok(page)) => {
                if let Some(message) = page["job"]["definition"]["message"].as_str() {
                    let title = self
                        .orchestration
                        .selected_job()
                        .filter(|job| job.job_id == job_id)
                        .map_or_else(|| "Scheduled job".into(), |job| job.name().to_string());
                    if self.shell.tab == OpsTab::Activity
                        && self.orchestration.on_page(super::DeckPage::Jobs)
                        && self.orchestration.job.as_ref() == Some(&job_id)
                    {
                        self.orchestration.job_text = Some(
                            super::super::activity_tab::JobText::new(title, message.to_owned()),
                        );
                    }
                    self.orchestration.job_message = Some((job_id, message.to_owned()));
                    self.invalidate_frame_geometry();
                }
                Effect::None
            }
            (Step::JobForm(form), Ok(found)) => {
                // The worker always sends the actor it resolved; a missing one opens no form,
                // so an unattributed write can never start here.
                let (Some(id), Some(name)) =
                    (found["actorId"].as_str(), found["actorName"].as_str())
                else {
                    return self.say("Could not tell who is changing the job.");
                };
                let actor = crate::cron_service::CronActor {
                    id: id.to_owned(),
                    name: name.to_owned(),
                };
                match form {
                    super::write::JobForm::New {
                        squad,
                        room_id,
                        owner,
                    } => self.cron_new_form(actor, squad, room_id, owner),
                    super::write::JobForm::Edit {
                        key,
                        revision,
                        squad,
                        ..
                    } => {
                        let definition = &found["job"]["definition"];
                        let schedule =
                            match tmt_ops::cron::Schedule::from_document(&definition["schedule"]) {
                                Ok(schedule) => schedule,
                                Err(error) => return self.say(error.message),
                            };
                        self.cron_change_form(
                            super::super::cronboard::FormKind::Edit,
                            actor,
                            squad,
                            key,
                            revision,
                            definition["message"]
                                .as_str()
                                .unwrap_or_default()
                                .to_owned(),
                            &schedule,
                            found["job"]["target"]["identityName"]
                                .as_str()
                                .map(str::to_owned),
                        )
                    }
                }
            }
            (
                Step::Why {
                    identity_id,
                    before,
                },
                result,
            ) => {
                // A page for a dialog that was closed or moved on is dropped.
                if let Some(why) = &self.orchestration.why {
                    let mut why = why.borrow_mut();
                    if why.identity_id == identity_id {
                        match result {
                            Ok(page) => why.page(before, &page),
                            Err(error) => why.fail(error.message),
                        }
                        why.invalidate();
                    }
                }
                Effect::None
            }
            // Their results are the owner view's (`owner_finished`, above).
            (Step::Owner { .. } | Step::Settle { .. }, Ok(_)) => Effect::Refresh,
            (_, Err(error)) => {
                let text = match error.code.as_str() {
                    "ORCH_CONFLICT" => {
                        "Orchestration changed since the preview; nothing was saved. Try again."
                            .to_owned()
                    }
                    _ => error.message,
                };
                self.set_notice(Some(text), true);
                Effect::None
            }
        }
    }
}
