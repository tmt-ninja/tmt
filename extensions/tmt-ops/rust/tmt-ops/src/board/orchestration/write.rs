//! Orchestration writes and on-demand reads on the existing ordered action lane. Every
//! write is Core's preview first; only an explicit confirm applies that exact preview.
use crate::core::{Core, SquadError};
use serde_json::{Value, json};

#[derive(Clone, Debug, PartialEq, Eq)]
pub(in crate::board) enum Step {
    /// Ask Core for the effect of `mutation`; it carries no actor yet.
    Preview { title: String, mutation: Value },
    /// Apply exactly the preview the person confirmed.
    Apply(Box<Value>),
    /// Read the decision journal for one identity.
    /// One page of the member's decisions, newest first; `before` reads the page after.
    Why {
        identity_id: String,
        before: Option<u64>,
    },
    /// A confirmed job change, through the Timers' own write owner (`cron_service`).
    Job {
        key: crate::cron_service::JobKey,
        revision: u64,
        squad: String,
        op: JobOp,
    },
    /// Read one job's full message for the inspector.
    JobMessage { job_id: String },
    /// Resolve who acts (and, for an edit, the stored job) before a Timers form opens.
    JobForm(JobForm),
    /// The person sets or clears the Digest owner (Ops state, compare-and-swap).
    Owner {
        expected_revision: u64,
        owner: Option<(String, String)>,
    },
    /// The person closes a suggestion card: applied with Core's resulting revision, or dismissed.
    Settle {
        id: String,
        applied_revision: Option<u64>,
    },
}
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(in crate::board) enum JobOp {
    Pause,
    Resume,
    Run,
}
#[derive(Clone, Debug, PartialEq, Eq)]
pub(in crate::board) enum JobForm {
    Edit {
        key: crate::cron_service::JobKey,
        revision: u64,
        squad: String,
        job_id: String,
    },
    New {
        squad: String,
        room_id: String,
        owner: String,
    },
}
#[derive(Clone, Debug, PartialEq, Eq)]
pub(in crate::board) struct Task {
    pub step: Step,
}
#[derive(Debug)]
pub(in crate::board) struct Completed {
    pub task: Task,
    pub result: Result<Value, SquadError>,
}

/// Mutations that record who allowed or resumed: a verified agent caller other than the
/// recorded person is attributed (Core admits only a current lead); the person is not.
const ATTRIBUTED: [&str; 2] = ["route.allow", "talks.resume"];

/// The Digest owner and its cards belong to the person at this terminal, never to an agent.
fn person(core: &Core) -> Result<String, SquadError> {
    let person = crate::me::current(core)?.ok_or_else(|| {
        SquadError::new(
            "SQUAD_SENDER_UNKNOWN",
            "Record yourself with tmt ops squad me <name> before choosing a Digest owner.",
        )
    })?;
    if crate::me::caller(core)?.is_some_and(|caller| caller.me.id != person.id) {
        return Err(SquadError::new(
            "SQUAD_DIGEST_PERMISSION_DENIED",
            "Only the recorded user chooses the Digest owner and applies its suggestions.",
        ));
    }
    Ok(person.id)
}

fn actor(core: &Core) -> Result<Option<String>, SquadError> {
    let person = crate::me::current(core)?;
    Ok(crate::me::caller(core)?
        .map(|caller| caller.me.id)
        .filter(|id| person.as_ref().is_none_or(|person| &person.id != id)))
}

pub(in crate::board) fn complete(core: &Core, task: Task) -> Completed {
    let result = match &task.step {
        Step::Preview { mutation, .. } => (|| {
            let mut mutation = mutation.clone();
            if ATTRIBUTED.contains(&mutation["kind"].as_str().unwrap_or_default())
                && let Some(id) = actor(core)?
            {
                mutation["actorId"] = id.into();
            }
            core.api(
                "orchestration.write",
                json!({"phase": "preview", "mutation": mutation}),
            )
        })(),
        Step::Apply(preview) => core.api(
            "orchestration.write",
            json!({
                "phase": "apply",
                "mutation": preview["mutation"],
                "expectedConfigurationRevision": preview["configurationRevision"],
                "previewAtMs": preview["previewAtMs"],
                "previewDigest": preview["previewDigest"],
                "consent": true,
            }),
        ),
        Step::Job {
            key,
            revision,
            squad,
            op,
        } => (|| {
            use super::super::cronboard::{CronRequest, Op, act};
            let actor = crate::cron_service::actor(core, None)?;
            let op = match op {
                JobOp::Pause => Op::Pause,
                JobOp::Resume => Op::Resume,
                JobOp::Run => Op::Send,
            };
            act(
                core,
                CronRequest::Existing {
                    actor,
                    squad: squad.clone(),
                    key: key.clone(),
                    revision: *revision,
                    op,
                },
            )
            .map(|done| json!({ "done": done }))
            .map_err(|message| SquadError::new("SQUAD_CRON_FAILED", &message))
        })(),
        Step::Owner {
            expected_revision,
            owner,
        } => person(core).and_then(|person| {
            crate::digest_owner::assign(
                &crate::migration::state_root(core)?,
                *expected_revision,
                owner.clone(),
                &person,
                crate::status::now_ms(),
            )
            .map(|document| document.encode())
        }),
        Step::Settle {
            id,
            applied_revision,
        } => person(core).and_then(|person| {
            let state = if applied_revision.is_some() {
                crate::digest_owner::State::Applied
            } else {
                crate::digest_owner::State::Dismissed
            };
            crate::digest_owner::settle(
                &crate::migration::state_root(core)?,
                id,
                state,
                &person,
                *applied_revision,
                crate::status::now_ms(),
            )
            .map(|document| document.encode())
        }),
        Step::JobMessage { job_id } => core.api(
            "orchestration.read",
            json!({"view": "job", "jobId": job_id}),
        ),
        Step::JobForm(form) => (|| {
            let actor = crate::cron_service::actor(core, None)?;
            let mut value = json!({"actorId": actor.id, "actorName": actor.name});
            if let JobForm::Edit { job_id, .. } = form {
                value["job"] = core.api(
                    "orchestration.read",
                    json!({"view": "job", "jobId": job_id}),
                )?["job"]
                    .take();
            }
            Ok(value)
        })(),
        Step::Why {
            identity_id,
            before,
        } => {
            let mut input = json!({"view": "why", "subject": {"kind": "identity", "id": identity_id}, "limit": 100});
            if let Some(before) = before {
                input["before"] = (*before).into();
            }
            core.api("orchestration.read", input)
        }
    };
    Completed { task, result }
}

/// What the confirm dialog shows for a preview: Core's own effect, never a local guess.
pub(in crate::board) fn preview_lines(
    preview: &Value,
    name: impl Fn(&str) -> String,
) -> Vec<String> {
    let mut lines = Vec::new();
    match preview["mutation"]["kind"].as_str() {
        Some("talks.resume") => {
            let releases = preview["releases"].as_u64().unwrap_or(0);
            let held = preview["held"].as_array().map_or(0, Vec::len);
            lines.push(format!("Releases {releases} of {held} held messages."));
            if releases < held as u64 {
                lines.push("Expired held messages stay unsent.".into());
            }
            lines.push("They go out through normal delivery; the pair's hour restarts.".into());
        }
        _ => {
            let changes = preview["changes"].as_array().map_or(&[][..], Vec::as_slice);
            if changes.is_empty() {
                lines.push("No member's effective policy changes at this time.".into());
            }
            let plan = matches!(
                preview["mutation"]["kind"].as_str(),
                Some("plan.add" | "plan.set" | "plan.rm")
            );
            if plan {
                let noun = if changes.len() == 1 {
                    "agent"
                } else {
                    "agents"
                };
                lines.push(format!("Affects {} {noun}", changes.len()));
            }
            for change in changes.iter().take(8) {
                let id = change["identityId"].as_str().unwrap_or("?");
                let fields: Vec<_> = change["fields"]
                    .as_array()
                    .into_iter()
                    .flatten()
                    .filter_map(Value::as_str)
                    .collect();
                if plan {
                    let member = |phase| {
                        preview[phase]["members"].as_array().and_then(|members| {
                            members.iter().find(|member| member["identityId"] == id)
                        })
                    };
                    let before = member("before");
                    let after = member("after");
                    for field in fields {
                        let label = |view: Option<&Value>| {
                            view.and_then(|member| member["effective"][field].get("value"))
                                .map_or_else(
                                    || "—".to_owned(),
                                    |value| super::model::field_value(field, value),
                                )
                        };
                        lines.push(format!(
                            "{} · {field}: {} → {}",
                            name(id),
                            label(before),
                            label(after)
                        ));
                    }
                } else {
                    lines.push(format!("{} · {}", name(id), fields.join(", ")));
                }
            }
            if changes.len() > 8 {
                lines.push(format!("… and {} more members", changes.len() - 8));
            }
        }
    }
    lines.push("Running work is never interrupted.".into());
    lines
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_resume_preview_says_how_many_go_out_and_that_expired_ones_stay() {
        let lines = preview_lines(
            &json!({
                "mutation": {"kind": "talks.resume"},
                "releases": 1,
                "held": [{}, {}],
            }),
            str::to_owned,
        );
        assert_eq!(lines[0], "Releases 1 of 2 held messages.");
        assert_eq!(lines[1], "Expired held messages stay unsent.");
    }

    #[test]
    fn a_plan_preview_uses_returned_values_and_counts_each_affected_agent_once() {
        let member = |mode| json!({"identityId":"a", "effective":{"receiving":{"value":mode}}});
        let lines = preview_lines(
            &json!({
                "mutation":{"kind":"plan.set"},
                "before":{"members":[member(json!({"mode":"direct"}))]},
                "after":{"members":[member(json!({"mode":"batch","intervalMs":300000}))]},
                "changes":[{"identityId":"a","fields":["receiving"]}],
            }),
            |_| "worker".into(),
        );
        assert_eq!(
            &lines[..2],
            ["Affects 1 agent", "worker · receiving: direct → batch 5m"]
        );
    }

    #[test]
    fn a_policy_preview_lists_core_changes() {
        let lines = preview_lines(
            &json!({
                "mutation": {"kind": "focus.set"},
                "changes": [{"identityId": "a", "fields": ["state", "receiving"]}],
            }),
            |id| format!("name-{id}"),
        );
        assert_eq!(lines[0], "name-a · state, receiving");
    }
}
