//! Delete a squad from its row: the shared Delete dialog freezes the room and its agents,
//! the membership service moves each agent to Common pool, and only an emptied room retires.
use super::{
    OpsTarget,
    close_member::Close,
    manage::{Change, Draft, Kind, Stage, review_start, room},
};
use crate::{
    board::app::{App, Effect, Request},
    core::SquadError,
    membership::{
        Outcome,
        publish::Preview,
        workspace::{Operation, RoomTarget},
    },
};
use std::cell::Cell;

/// What the person reviewed: the room and its agents (UUID, shown name) in list order.
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct Frozen {
    pub room: RoomTarget,
    pub members: Vec<(String, String)>,
    pub lead: bool,
    pub publication: Option<Result<Preview, SquadError>>,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub(in crate::board) struct LeadPreview {
    pub room: RoomTarget,
    pub result: Result<Preview, SquadError>,
}

impl Frozen {
    pub(super) fn review(&self, timers: Option<String>) -> Vec<String> {
        if self.members.is_empty() {
            return vec![format!(
                "{} has no agents. Its room history is kept.",
                self.room.name
            )];
        }
        let names: Vec<_> = self.members.iter().map(|(_, name)| name.as_str()).collect();
        let moves = match names.len() {
            1 => "1 agent moves to Common pool and keeps running".to_owned(),
            count => format!("{count} agents move to Common pool and keep running"),
        };
        let mut lines = vec![
            format!("{moves}: {}.", names.join(", ")),
            if self.lead {
                "The squad's lead setting is cleared. Its room history is kept."
            } else {
                "Its room history is kept."
            }
            .to_owned(),
        ];
        lines.extend(timers);
        lines
    }

    fn name(&self, id: &str) -> String {
        self.members
            .iter()
            .find(|(member, _)| member == id)
            .map_or_else(|| id.to_owned(), |(_, name)| name.clone())
    }

    /// The bottom-line result: who moved, who did not, and whether the squad still exists.
    pub(super) fn notice(&self, outcome: &Result<Outcome, SquadError>) -> (String, bool) {
        let squad = &self.room.name;
        let document = match outcome {
            Ok(outcome) => &outcome.document,
            Err(error) => {
                return (
                    format!(
                        "Could not delete {squad}: {}. Nothing moved.",
                        reason(&error.message)
                    ),
                    true,
                );
            }
        };
        let moved: Vec<_> = document["moved"]
            .as_array()
            .into_iter()
            .flatten()
            .filter_map(|member| member["id"].as_str())
            .map(|id| self.name(id))
            .collect();
        let failed = &document["failed"];
        if failed.is_null() && document["closed"] == true {
            return match moved.len() {
                0 => (format!("✓ Deleted squad {squad}."), false),
                1 => (
                    format!("✓ Deleted squad {squad}. {} is in Common pool.", moved[0]),
                    false,
                ),
                _ => (
                    format!(
                        "✓ Deleted squad {squad}. {} are in Common pool.",
                        and_list(&moved)
                    ),
                    false,
                ),
            };
        }
        let unknown = failed["status"] == "Unknown";
        let error = reason(
            failed["error"]["message"]
                .as_str()
                .unwrap_or("not confirmed"),
        );
        let message = if failed["stage"] == "room" {
            let closing = if unknown {
                "closing the room was not confirmed"
            } else {
                "closing the room failed"
            };
            if moved.is_empty() {
                format!("Could not delete {squad}: {error}. Nothing moved.")
            } else {
                format!(
                    "Moved {} to Common pool; {closing}: {error}. {squad} still exists.",
                    and_list(&moved)
                )
            }
        } else {
            let member = self.name(failed["id"].as_str().unwrap_or_default());
            let state = if unknown { "not confirmed" } else { "failed" };
            if moved.is_empty() {
                format!("Could not delete {squad}: {member} {state} ({error}). Nothing moved.")
            } else {
                format!(
                    "Moved {} to Common pool; {member} {state}. {squad} still exists.",
                    and_list(&moved)
                )
            }
        };
        (message, true)
    }
}

fn reason(message: &str) -> &str {
    message.trim().trim_end_matches('.')
}

fn and_list(names: &[String]) -> String {
    match names {
        [] => String::new(),
        [one] => one.clone(),
        [rest @ .., last] => format!("{} and {last}", rest.join(", ")),
    }
}

impl App {
    /// `x` on a squad row. Common pool and Hidden are not squads, so they never reach here.
    pub(in crate::board) fn delete_squad_begin(&mut self) -> Effect {
        if self
            .workspace_form
            .as_ref()
            .is_some_and(|draft| draft.stage == Stage::Pending)
        {
            return self.say("An operation is still pending; wait for its result.");
        }
        let Some(OpsTarget::Squad(id)) = self.workspace.selected.clone() else {
            return self.say("Select a squad first.");
        };
        if !self.workspace_selection_visible() {
            return self.say("Select a visible target explicitly.");
        }
        let (Some(snapshot), Some(target)) = (self.workspace_snapshot(), room(self, &id)) else {
            return self.say("The squad is not fully observed; refresh first.");
        };
        let Some(squad) = snapshot
            .roster
            .squads
            .iter()
            .find(|squad| squad.room_id == id)
        else {
            return self.say("The squad is not fully observed; refresh first.");
        };
        let members: Option<Vec<_>> =
            super::OpsWorkspace::placement_members(&snapshot.roster, Some(&id))
                .into_iter()
                .map(|member| {
                    snapshot
                        .roster
                        .members
                        .get(member)
                        .map(|found| (found.id.clone(), found.name.clone()))
                })
                .collect();
        let Some(members) = members else {
            return self.say("The squad is not fully observed; refresh first.");
        };
        let lead = squad.lead.is_some();
        let identities = snapshot.roster.members.clone();
        let timer_impact = if self.cron.failure.is_none() {
            self.cron.cron.as_ref().map(|cron| {
                cron.jobs
                    .iter()
                    .filter(|job| {
                        job.job.room_id == id
                            && job.job.owner_id.as_ref().is_some_and(|owner| {
                                members.iter().any(|(member, _)| member == owner)
                            })
                    })
                    .count()
            })
        } else {
            None
        };
        let mut close = Close::new(self.view.as_ref().and_then(|view| view.me.clone()));
        close.squad = Some(Frozen {
            room: target.clone(),
            members: members.clone(),
            lead,
            publication: None,
        });
        self.workspace_form = Some(Draft {
            kind: Kind::DeleteSquad,
            stage: Stage::Review,
            room: Some(target.clone()),
            member: None,
            identities,
            values: Vec::new(),
            operation: Some(Change::Membership(Operation::DeleteSquad {
                room: target.clone(),
                members: members.into_iter().map(|(id, _)| id).collect(),
                publication: None,
            })),
            shown: true,
            timer_impact,
            loses_lead: lead,
            scroll: Default::default(),
            controls: Cell::new([None; 3]),
            typed: String::new(),
            reopened: false,
            review: review_start(Kind::DeleteSquad, false),
            fields_button: None,
            close: Some(close),
        });
        if lead {
            Effect::Act(Request::DeleteSquadLeadPreview(target))
        } else {
            Effect::None
        }
    }

    pub(in crate::board) fn finished_delete_squad_lead_preview(&mut self, preview: LeadPreview) {
        let Some(draft) = self
            .workspace_form
            .as_mut()
            .filter(|draft| draft.kind == Kind::DeleteSquad && draft.stage == Stage::Review)
        else {
            return;
        };
        let Some(squad) = draft
            .close
            .as_mut()
            .and_then(|close| close.squad.as_mut())
            .filter(|squad| squad.room == preview.room && squad.lead)
        else {
            return;
        };
        let cancel = if preview.result.is_ok() { 2 } else { 1 };
        squad.publication = Some(preview.result);
        draft.review.focus = tmt_tui::components::Focus::Buttons(cancel);
        draft.invalidate();
    }

    pub(in crate::board) fn delete_squad_submit(&mut self, publish: bool) -> Effect {
        let viewer = self.view.as_ref().and_then(|view| view.me.clone());
        let Some(draft) = self.workspace_form.as_mut().filter(|draft| {
            draft.kind == Kind::DeleteSquad
                && draft.stage == Stage::Review
                && draft
                    .close
                    .as_ref()
                    .is_some_and(|close| close.viewer == viewer)
        }) else {
            return Effect::None;
        };
        let Some(Change::Membership(Operation::DeleteSquad { room, members, .. })) =
            draft.operation.as_ref()
        else {
            return Effect::None;
        };
        let publication = if publish {
            let Some(Ok(preview)) = draft
                .close
                .as_ref()
                .and_then(|close| close.squad.as_ref())
                .and_then(|squad| squad.publication.as_ref())
            else {
                return Effect::None;
            };
            Some(preview.clone())
        } else {
            None
        };
        let operation = Change::Membership(Operation::DeleteSquad {
            room: room.clone(),
            members: members.clone(),
            publication,
        });
        draft.stage = Stage::Pending;
        draft.invalidate();
        Effect::Act(Request::WorkspaceOperation(operation))
    }

    /// Close the review on completion and keep the squad and publication outcomes distinct.
    pub(in crate::board) fn finished_delete_squad(&mut self, outcome: Result<Outcome, SquadError>) {
        let Some(draft) = self
            .workspace_form
            .as_ref()
            .filter(|draft| draft.kind == Kind::DeleteSquad && draft.stage == Stage::Pending)
        else {
            return;
        };
        let frozen = draft
            .close
            .as_ref()
            .and_then(|close| close.squad.as_ref())
            .expect("frozen squad");
        let (mut message, mut failed) = frozen.notice(&outcome);
        if let Ok(outcome) = &outcome
            && outcome.document["closed"] == true
        {
            self.workspace.selected = Some(OpsTarget::Pool);
            self.workspace.pool_expanded = true;
            if frozen.lead {
                (message, failed) = match outcome.document["coreLeads"]["status"].as_str() {
                    Some("applied") => ("Squad deleted. Leads updated.".into(), false),
                    Some("failed") => ("Squad deleted. Leads not updated.".into(), true),
                    _ => ("Squad deleted. Leads unchanged.".into(), false),
                };
            }
        }
        self.workspace_form = None;
        self.set_notice(Some(message), failed);
    }
}

#[cfg(test)]
pub(in crate::board) mod tests;
