//! Build complete plan candidates. The existing Orchestration lane previews and applies them.

use super::{
    model::Member,
    write::{Step, Task},
};
use crate::board::app::{App, Effect};
use ratatui::{
    Frame,
    crossterm::event::{Event, KeyCode},
    layout::Rect,
    text::Line,
};
use serde_json::{Value, json};
use sha2::{Digest, Sha256};
use std::{
    cell::RefCell,
    sync::atomic::{AtomicU64, Ordering},
};
use tmt_cli_style::Role;
use tmt_tui::components::{
    Button, Dialog, DialogHits, DialogInput, DialogKind, DialogLook, DialogState, Editor,
    FieldKind, Focus, Placement, strip,
};

const LABELS: [&str; 10] = [
    "Name",
    "Targets",
    "Schedule",
    "Priority",
    "State",
    "Receiving",
    "Batch minutes",
    "Sending",
    "Routine",
    "Talk limit",
];
const FIELDS: [FieldKind; LABELS.len()] = [
    FieldKind::Text,
    FieldKind::Text,
    FieldKind::Text,
    FieldKind::Text,
    FieldKind::Choice,
    FieldKind::Choice,
    FieldKind::Text,
    FieldKind::Choice,
    FieldKind::Choice,
    FieldKind::Text,
];
const MAX_FIELD: usize = 1024;

fn options(index: usize) -> &'static [&'static str] {
    match index {
        4 => &["inherit", "awake", "low", "focus", "sleep"],
        5 => &["inherit", "auto", "direct", "batch", "urgent", "hold"],
        7 => &["inherit", "anyone", "leads", "paused"],
        8 => &["inherit", "run", "hold"],
        _ => &[],
    }
}

pub(in crate::board) struct Form {
    original: Value,
    new_id: Option<String>,
    values: [Editor; LABELS.len()],
    state: DialogState,
    hits: RefCell<DialogHits>,
    pub shown: bool,
    pub waiting: bool,
}

impl Form {
    fn new(original: Option<Value>) -> Self {
        let new_id = original.is_none().then(|| {
            static NEXT: AtomicU64 = AtomicU64::new(0);
            let seed = format!(
                "ops-plan:{}:{:?}:{}",
                std::process::id(),
                std::time::SystemTime::now(),
                NEXT.fetch_add(1, Ordering::Relaxed)
            );
            tmt_ops::operation::uuid_v8(&Sha256::digest(seed.as_bytes()))
        });
        let original = original.unwrap_or_else(|| {
            json!({"revision":1,"name":"","enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{},"members":[]})
        });
        let fields = &original["fields"];
        let text = |key| fields[key].as_str().unwrap_or("inherit");
        let targets = original["targets"]
            .as_array()
            .into_iter()
            .flatten()
            .filter_map(|target| match target["kind"].as_str()? {
                "all" => Some("all".into()),
                "identity" => Some(format!("@{}", target["id"].as_str()?)),
                "pattern" => Some(format!("glob:{}", target["pattern"].as_str()?)),
                _ => None,
            })
            .collect::<Vec<_>>()
            .join(", ");
        let values = [
            original["name"].as_str().unwrap_or("").to_owned(),
            targets,
            schedule_text(&original["schedule"]),
            original["priority"].as_i64().unwrap_or(0).to_string(),
            text("state").to_owned(),
            fields["receiving"]["mode"]
                .as_str()
                .unwrap_or("inherit")
                .to_owned(),
            fields["receiving"]["intervalMs"]
                .as_u64()
                .map_or_else(|| "5".into(), |ms| (ms / 60_000).to_string()),
            text("sending").to_owned(),
            text("routine").to_owned(),
            match fields.get("talkLimit") {
                None => "inherit".into(),
                Some(Value::Null) => "unlimited".into(),
                Some(value) => value.to_string(),
            },
        ]
        .map(Editor::from);
        Self {
            original,
            new_id,
            values,
            state: DialogState {
                focus: Focus::Field(0),
            },
            hits: Default::default(),
            shown: true,
            waiting: false,
        }
    }

    fn existing_id(&self) -> Option<&str> {
        self.original["id"].as_str()
    }

    fn dialog(&self) -> Dialog<'static> {
        let editing = self.existing_id().is_some();
        let mut buttons = vec![
            Button::primary("Preview").enabled(!self.waiting),
            Button::secondary("Cancel"),
        ];
        if editing {
            buttons.push(Button::secondary("Delete").enabled(!self.waiting));
        }
        Dialog {
            title: if editing { "Edit plan" } else { "New plan" }.into(),
            kind: DialogKind::Form,
            placement: Placement::Center,
            buttons,
            hints: "↑↓ fields · ←→ choices · Esc close".into(),
        }
    }

    pub(in crate::board) fn paint(&self, frame: &mut Frame, app: &App, body: Rect) -> Rect {
        let dialog = self.dialog();
        let areas = dialog.areas(body, [76, LABELS.len() as u16 + 2], false);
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
        let focused = match self.state.focus {
            Focus::Field(index) => Some(index),
            _ => None,
        };
        let room = usize::from(hits.content.height);
        let first = focused.unwrap_or(0).saturating_sub(room.saturating_sub(1));
        hits.fields.resize(LABELS.len(), Rect::default());
        for (index, label) in LABELS.iter().enumerate().skip(first).take(room) {
            let rect = Rect::new(
                hits.content.x,
                hits.content.y + (index - first) as u16,
                hits.content.width,
                1,
            );
            let value = self.values[index].as_str();
            let text = if FIELDS[index] == FieldKind::Choice {
                format!("{label:<14} ‹ {value} ›")
            } else {
                format!("{label:<14} {value}")
            };
            let style = look.selected(focused == Some(index), look.role(Role::Text));
            strip::paint_left(
                frame.buffer_mut(),
                rect,
                Line::styled(
                    super::super::view::fit(&text, usize::from(rect.width)),
                    style,
                ),
            );
            hits.fields[index] = rect;
        }
        let outer = hits.outer;
        self.hits.replace(hits);
        outer
    }

    fn input(&mut self, event: &Event) -> DialogInput {
        let dialog = self.dialog();
        let action = match event {
            Event::Key(key) => self.state.key(dialog.kind, key, &FIELDS, &dialog.buttons),
            Event::Mouse(mouse) => self
                .state
                .mouse(mouse, &self.hits.borrow(), &dialog.buttons),
            Event::Paste(text) => {
                if let Focus::Field(index) = self.state.focus
                    && FIELDS[index] == FieldKind::Text
                {
                    self.values[index].insert(&super::super::notes::single_line(text), MAX_FIELD);
                }
                DialogInput::Ignored
            }
            _ => DialogInput::Ignored,
        };
        if let DialogInput::Field(index, key) = action {
            let values = options(index);
            if values.is_empty() {
                self.values[index].key(key, 60, MAX_FIELD);
            } else {
                let at = values
                    .iter()
                    .position(|value| *value == self.values[index].as_str())
                    .unwrap_or(0);
                let next = if key.code == KeyCode::Left {
                    at + values.len() - 1
                } else {
                    at + 1
                };
                self.values[index] = Editor::from(values[next % values.len()]);
            }
        }
        action
    }

    fn mutation(&self, remove: bool, members: &[Member]) -> Result<Value, &'static str> {
        let id = self.existing_id();
        if remove {
            let id = id.ok_or("Select a plan to delete.")?;
            return Ok(json!({"kind":"plan.rm","plan":id}));
        }
        let field = |index: usize| self.values[index].as_str().trim();
        if field(0).is_empty() {
            return Err("Enter a plan name.");
        }
        let mut candidate = self.original.clone();
        candidate["name"] = field(0).into();
        candidate["targets"] = field(1)
            .split(',')
            .map(|target| {
                let target = target.trim();
                if target == "all" {
                    Ok(json!({"kind":"all"}))
                } else if let Some(who) = target.strip_prefix('@') {
                    let id = members
                        .iter()
                        .find(|member| member.name == who)
                        .map_or(who, |member| &member.identity_id);
                    if crate::config::uuid_like(id) {
                        Ok(json!({"kind":"identity","id":id}))
                    } else {
                        Err("Targets use all, @member, @UUID or glob:PATTERN.")
                    }
                } else if let Some(pattern) = target
                    .strip_prefix("glob:")
                    .filter(|pattern| !pattern.is_empty())
                {
                    Ok(json!({"kind":"pattern","pattern":pattern}))
                } else {
                    Err("Targets use all, @member, @UUID or glob:PATTERN.")
                }
            })
            .collect::<Result<Vec<_>, _>>()?
            .into();
        candidate["schedule"] = schedule(field(2))?;
        candidate["priority"] = field(3)
            .parse::<i32>()
            .map_err(|_| "Priority must be an integer.")?
            .into();
        let mut fields = serde_json::Map::new();
        for (index, key) in [(4, "state"), (7, "sending"), (8, "routine")] {
            if field(index) != "inherit" {
                fields.insert(key.into(), field(index).into());
            }
        }
        if field(5) != "inherit" {
            let mut receiving = json!({"mode":field(5)});
            if field(5) == "batch" {
                let minutes = field(6)
                    .parse::<u64>()
                    .ok()
                    .filter(|minutes| (1..=1440).contains(minutes))
                    .ok_or("Batch minutes must be 1–1440.")?;
                receiving["intervalMs"] = (minutes * 60_000).into();
            }
            fields.insert("receiving".into(), receiving);
        }
        match field(9) {
            "inherit" => {}
            "unlimited" => {
                fields.insert("talkLimit".into(), Value::Null);
            }
            count => {
                let count = count
                    .parse::<u32>()
                    .ok()
                    .filter(|count| *count > 0)
                    .ok_or("Talk limit must be positive, unlimited, or inherit.")?;
                fields.insert("talkLimit".into(), count.into());
            }
        }
        candidate["fields"] = fields.into();
        Ok(if let Some(id) = id {
            json!({"kind":"plan.set","plan":id,"candidate":candidate})
        } else {
            candidate["id"] = json!(self.new_id);
            json!({"kind":"plan.add","candidate":candidate})
        })
    }
}

fn timestamp(ms: &Value) -> String {
    ms.as_i64()
        .and_then(|ms| jiff::Timestamp::from_millisecond(ms).ok())
        .map_or_else(String::new, |value| value.to_string())
}

fn schedule_text(value: &Value) -> String {
    let clock = |key| value[key].as_str().unwrap_or("00:00");
    let hours = if value["allDay"] == true {
        "all-day".into()
    } else {
        format!("{} {}", clock("start"), clock("end"))
    };
    match value["kind"].as_str() {
        Some("daily") => format!("daily {hours}"),
        Some("once") => format!(
            "once {} {}",
            timestamp(&value["startMs"]),
            timestamp(&value["endMs"])
        ),
        Some("weekly") => {
            let days = value["weekdays"]
                .as_array()
                .into_iter()
                .flatten()
                .map(Value::to_string)
                .collect::<Vec<_>>()
                .join(",");
            format!(
                "weekly {} {} {days} {hours}",
                clock("anchorDate"),
                value["intervalWeeks"]
            )
        }
        _ => "always".into(),
    }
}

fn schedule(value: &str) -> Result<Value, &'static str> {
    const HELP: &str = "Schedule: always; once START END (RFC3339); daily HH:MM HH:MM or all-day; weekly DATE WEEKS DAYS followed by hours or all-day.";
    let parts = value.split_whitespace().collect::<Vec<_>>();
    fn hours<'a>(parts: &[&'a str]) -> Result<(&'a str, &'a str, bool), &'static str> {
        match parts {
            ["all-day"] => Ok(("00:00", "00:00", true)),
            [start, end] => Ok((*start, *end, false)),
            _ => Err(HELP),
        }
    }
    match parts.as_slice() {
        ["always"] => Ok(json!({"kind":"always"})),
        ["once", from, to] => {
            let ms = |value: &str| {
                value
                    .parse::<jiff::Timestamp>()
                    .map(|time| time.as_millisecond())
                    .map_err(|_| HELP)
            };
            Ok(json!({"kind":"once","startMs":ms(from)?,"endMs":ms(to)?}))
        }
        ["daily", tail @ ..] => {
            let (start, end, all_day) = hours(tail)?;
            Ok(json!({"kind":"daily","start":start,"end":end,"allDay":all_day}))
        }
        ["weekly", date, weeks, days, tail @ ..] => {
            let (start, end, all_day) = hours(tail)?;
            let weeks = weeks.parse::<u8>().map_err(|_| HELP)?;
            let days = days
                .split(',')
                .map(str::parse::<u8>)
                .collect::<Result<Vec<_>, _>>()
                .map_err(|_| HELP)?;
            Ok(
                json!({"kind":"weekly","anchorDate":date,"intervalWeeks":weeks,"weekdays":days,"start":start,"end":end,"allDay":all_day}),
            )
        }
        _ => Err(HELP),
    }
}

impl App {
    pub(in crate::board) fn activity_plan_open(&mut self, new: bool) -> Effect {
        let state = &mut self.orchestration;
        let Some(snapshot) = state.snapshot().filter(|snapshot| snapshot.writes) else {
            return self.say("Plan changes are unavailable.");
        };
        let original = if new {
            None
        } else {
            let Some(plan) = state.selected_plan().and_then(|selected| {
                snapshot
                    .document
                    .plans
                    .iter()
                    .find(|plan| plan["id"] == selected.id)
            }) else {
                return self.say("Select a plan to edit.");
            };
            Some(plan.clone())
        };
        let id = original.as_ref().and_then(|plan| plan["id"].as_str());
        match &mut state.form {
            Some(form) if form.existing_id() == id => form.shown = true,
            _ => state.form = Some(Box::new(Form::new(original))),
        }
        self.invalidate_frame_geometry();
        Effect::None
    }

    pub(in crate::board) fn activity_plan_event(&mut self, event: &Event) -> Effect {
        let Some(form) = self.orchestration.form.as_mut() else {
            return Effect::None;
        };
        let choice = match form.input(event) {
            DialogInput::Cancel => {
                form.shown = false;
                return Effect::None;
            }
            DialogInput::Choose(1) => {
                form.shown = false;
                return Effect::None;
            }
            DialogInput::Choose(index) => index,
            _ => return Effect::None,
        };
        let Some(snapshot) = self
            .orchestration
            .snapshot()
            .filter(|snapshot| snapshot.writes)
        else {
            return self.say("Plan changes are unavailable.");
        };
        let remove = choice == 2;
        let form = self.orchestration.form.as_ref().unwrap();
        match form.mutation(remove, &snapshot.document.members) {
            Ok(mutation) => {
                self.orchestration.form.as_mut().unwrap().waiting = true;
                Effect::Orchestration(Task {
                    step: Step::Preview {
                        title: if remove {
                            "Delete plan?"
                        } else {
                            "Review plan changes"
                        }
                        .into(),
                        mutation,
                    },
                })
            }
            Err(reason) => self.say(reason),
        }
    }
}

#[cfg(test)]
pub(in crate::board) fn preview_case(look: crate::look::Look) -> App {
    use ratatui::crossterm::event::{KeyEvent, KeyModifiers};
    let mut app = super::tests::captures::case("orchestration-plans", look);
    let key = |code| KeyEvent::new(code, KeyModifiers::NONE);
    assert_eq!(app.key(key(KeyCode::Enter)), Effect::None);
    let form = app
        .orchestration
        .form
        .as_mut()
        .expect("the plan editor opens");
    form.values[5] = Editor::from("batch");
    form.values[6] = Editor::from("5");
    let Effect::Orchestration(task) = app.key(key(KeyCode::Enter)) else {
        panic!("plan edit must request a preview");
    };
    let Step::Preview { mutation, .. } = &task.step else {
        panic!("plan edit must preview before apply");
    };
    assert_eq!(mutation["kind"], "plan.set");
    let members = &app.orchestration.snapshot().unwrap().document.members;
    let ids: Vec<_> = members
        .iter()
        .take(2)
        .map(|member| member.identity_id.clone())
        .collect();
    let effective = |interval, sending| {
        ids.iter()
            .enumerate()
            .map(|(index, id)| {
                json!({"identityId":id, "effective":{
                    "receiving":{"value":{"mode":"batch","intervalMs":interval}},
                    "sending":{"value": if index == 0 { sending } else { "anyone" }},
                }})
            })
            .collect::<Vec<_>>()
    };
    let changes = ids
        .iter()
        .enumerate()
        .map(|(index, id)| {
            let fields = if index == 0 {
                vec!["receiving", "sending"]
            } else {
                vec!["receiving"]
            };
            json!({"identityId":id,"fields":fields})
        })
        .collect::<Vec<_>>();
    let preview = json!({"mutation":mutation, "configurationRevision":9, "previewAtMs":1000,
        "previewDigest":"fixture-plan", "before":{"members":effective(1_800_000, "leads")},
        "after":{"members":effective(300_000, "anyone")}, "changes":changes});
    app.finished_orchestration(super::write::Completed {
        task,
        result: Ok(preview),
    });
    app
}

#[cfg(test)]
mod tests {
    use super::*;

    fn candidate() -> Value {
        json!({"id":"10000000-0000-4000-8000-000000000001","name":"Night","revision":7,
            "priority":10,"enabled":true,"targets":[{"kind":"all"}],
            "schedule":{"kind":"daily","start":"22:00","end":"06:00","allDay":false},
            "fields":{"talkLimit":null},"members":[{"identityId":"10000000-0000-4000-8000-000000000002","fields":{"state":"low"}}]})
    }

    #[test]
    fn draft_edits_only_the_candidate_and_preserves_the_revision_and_member_overrides() {
        let original = candidate();
        let mut form = Form::new(Some(original.clone()));
        form.values[5] = Editor::from("batch");
        form.values[6] = Editor::from("5");
        let mutation = form.mutation(false, &[]).unwrap();
        let mut expected = original.clone();
        expected["fields"]["receiving"] = json!({"mode":"batch","intervalMs":300000});
        assert_eq!(
            mutation,
            json!({"kind":"plan.set","plan":original["id"],"candidate":expected})
        );
        assert_eq!(
            form.mutation(true, &[]).unwrap(),
            json!({"kind":"plan.rm","plan":original["id"]})
        );

        let mut form = Form::new(None);
        form.values[0] = Editor::from("New");
        let mutation = form.mutation(false, &[]).unwrap();
        assert_eq!(mutation["kind"], "plan.add");
        assert_eq!(mutation["candidate"]["name"], "New");
        assert!(
            mutation["candidate"]["id"]
                .as_str()
                .is_some_and(crate::config::uuid_like)
        );
        assert_eq!(form.mutation(false, &[]).unwrap(), mutation);
        assert!(mutation.get("plan").is_none());
    }

    #[test]
    fn an_empty_name_keeps_the_stored_plan_id_for_edit_and_delete() {
        use ratatui::crossterm::event::{KeyEvent, KeyModifiers};

        let mut app = super::super::tests::captures::case(
            "orchestration-plans",
            crate::look::Look::default(),
        );
        let id = app.orchestration.selected_plan().unwrap().id.clone();
        let mut snapshot = app.orchestration.snapshot().unwrap().clone();
        let original = snapshot
            .document
            .plans
            .iter_mut()
            .find(|plan| plan["id"] == id)
            .unwrap();
        original["name"] = "".into();
        app.orchestration.apply(
            app.orchestration.read(),
            super::super::Observation::Ready(Box::new(snapshot)),
        );

        assert_eq!(app.activity_plan_open(false), Effect::None);
        let form = app.orchestration.form.as_mut().unwrap();
        let dialog = form.dialog();
        assert_eq!(dialog.title, "Edit plan");
        assert_eq!(dialog.buttons[2].label, "Delete");
        assert_eq!(
            form.mutation(true, &[]).unwrap(),
            json!({"kind":"plan.rm","plan":id})
        );
        form.values[0] = Editor::from("Named plan");
        let enter = KeyEvent::new(KeyCode::Enter, KeyModifiers::NONE);
        let Effect::Orchestration(task) = app.activity_plan_event(&Event::Key(enter)) else {
            panic!("Editing the plan must request a preview");
        };
        let Step::Preview { mutation, .. } = task.step else {
            panic!("Editing must preview before applying");
        };
        assert_eq!(mutation["kind"], "plan.set");
        assert_eq!(mutation["plan"], id);
        assert_eq!(mutation["candidate"]["id"], id);
        assert_eq!(mutation["candidate"]["name"], "Named plan");

        assert_eq!(app.activity_plan_open(true), Effect::None);
        let form = app.orchestration.form.as_ref().unwrap();
        assert_eq!(form.dialog().title, "New plan");
        assert!(form.values[0].as_str().is_empty());
    }

    #[test]
    fn plan_save_starts_with_preview_and_cancel_keeps_the_draft() {
        use ratatui::crossterm::event::{KeyEvent, KeyModifiers};
        let key = |code| KeyEvent::new(code, KeyModifiers::NONE);
        let mut app = super::super::tests::captures::case(
            "orchestration-plans",
            crate::look::Look::default(),
        );
        app.key(key(KeyCode::Enter));
        assert!(
            app.orchestration
                .form
                .as_ref()
                .is_some_and(|form| form.shown)
        );
        let Effect::Orchestration(task) = app.key(key(KeyCode::Enter)) else {
            panic!("Preview must be the first action");
        };
        let Step::Preview { mutation, .. } = &task.step else {
            panic!("Preview never applies directly");
        };
        assert_eq!(mutation["kind"], "plan.set");
        let preview = json!({"mutation":mutation, "configurationRevision":0, "previewAtMs":1000, "previewDigest":"example", "changes":[]});
        app.finished_orchestration(super::super::write::Completed {
            task,
            result: Ok(preview),
        });
        assert_eq!(app.overlay(), Some(crate::board::app::Overlay::Confirm));
        app.key(key(KeyCode::Esc));
        assert_eq!(
            app.overlay(),
            Some(crate::board::app::Overlay::ActivityPlan)
        );
        assert!(
            app.orchestration
                .form
                .as_ref()
                .is_some_and(|form| !form.waiting)
        );
    }

    #[test]
    fn the_activity_plan_follows_the_close_rule() {
        let build = || {
            let mut app = super::super::tests::captures::case(
                "orchestration-plans",
                crate::look::Look::default(),
            );
            app.orchestration.form = Some(Box::new(Form::new(Some(candidate()))));
            app
        };
        let mut escape = build();
        let mut outside = build();
        crate::board::home::tests::dialog_dismiss::assert_close_rule(
            &mut escape,
            &mut outside,
            crate::board::app::Overlay::ActivityPlan,
        );
        assert!(escape.orchestration.form.is_some() && outside.orchestration.form.is_some());
    }
}
