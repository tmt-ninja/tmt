//! Confirmed workspace operations use public Core ports and the same Ops
//! membership service as CLI commands. Frozen room/identity IDs are authority;
//! display names never substitute a different target.
use super::*;

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct RoomTarget {
    pub id: String,
    pub name: String,
    pub revision: u64,
}
impl RoomTarget {
    pub(crate) fn admit(&self, core: &Core) -> Result<Squad, SquadError> {
        let shown = core.json(&["room", "show", &self.id])?;
        let room = &shown["room"];
        if room["id"] != self.id
            || room["name"] != squad::room_name(&self.name)
            || room["revision"] != self.revision
            || room["retired"] != false
        {
            return Err(SquadError::new(
                "ROOM_REVISION_CONFLICT",
                "The displayed squad changed; close and refresh before applying.",
            ));
        }
        Ok(Squad {
            name: self.name.clone(),
            room_id: self.id.clone(),
        })
    }
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Operation {
    Create {
        name: String,
        lead: Option<String>,
        members: Vec<String>,
    },
    Add {
        room: RoomTarget,
        member: String,
    },
    Lead {
        room: RoomTarget,
        member: Option<String>,
    },
    Remove {
        room: RoomTarget,
        member: String,
    },
    Assign {
        source: Option<RoomTarget>,
        destination: RoomTarget,
        member: String,
        move_member: bool,
    },
    RenameSquad {
        room: RoomTarget,
        name: String,
    },
    /// Move the reviewed members to Common pool, retire the room and optionally
    /// publish the lead replacement the user saw in that same review.
    DeleteSquad {
        room: RoomTarget,
        members: Vec<String>,
        publication: Option<publish::Preview>,
    },
}
fn failed(mut document: Value, stage: &str, error: SquadError) -> Outcome {
    document["failed"] = json!({"stage":stage,"status":"Unknown or partially applied","error":{"code":error.code,"message":error.message}});
    Outcome {
        document,
        complete: false,
    }
}
pub fn apply(
    core: &Core,
    config: &mut Config,
    operation: Operation,
) -> Result<Outcome, SquadError> {
    match operation {
        Operation::Create {
            name,
            lead: leader,
            members,
        } => {
            if !valid_name(&name) {
                return Err(name_invalid(&name));
            }
            let layout = config.layout(&name)?;
            // Resolve every requested identity before creating anything.
            let members = members
                .iter()
                .map(|id| saved(core, id).map(|identity| identity.id))
                .collect::<Result<Vec<_>, _>>()?;
            let leader = leader
                .map(|id| saved(core, &id).map(|identity| identity.id))
                .transpose()?;
            match core.json(&["room", "show", &squad::room_name(&name)]) {
                Err(error) if error.code == "ROOM_NOT_FOUND" => {}
                Err(error) => return Err(error),
                Ok(_) => {
                    return Err(SquadError::new(
                        "SQUAD_ALREADY_EXISTS",
                        "That squad already exists; nothing created.",
                    ));
                }
            }
            let created = init(core, &name, None)?;
            if created.document["created"] != true {
                return Err(SquadError::new(
                    "SQUAD_ALREADY_EXISTS",
                    "That squad now exists; no members were changed.",
                ));
            }
            let room_id = created.document["squad"]["roomId"]
                .as_str()
                .filter(|id| crate::config::uuid_like(id))
                .ok_or_else(|| {
                    SquadError::new(
                        "SQUAD_CORE_UNAVAILABLE",
                        "Core did not confirm the new room UUID; refresh before trying again.",
                    )
                })?;
            let squad = Squad {
                name: name.clone(),
                room_id: room_id.into(),
            };
            let mut document = json!({"created":created.document,"members":null,"lead":null});
            match add(core, &squad, layout, &members) {
                Ok(added) => {
                    document["members"] = added.document;
                    if !added.complete {
                        return Ok(Outcome {
                            document,
                            complete: false,
                        });
                    }
                }
                Err(error) => return Ok(failed(document, "members", error)),
            }
            match lead(core, &squad, leader.as_deref()) {
                Ok(changed) => {
                    document["lead"] = changed.document;
                    Ok(Outcome {
                        document,
                        complete: changed.complete,
                    })
                }
                Err(error) => Ok(failed(document, "lead", error)),
            }
        }
        Operation::Add { room, member } => {
            let squad = room.admit(core)?;
            add(core, &squad, config.layout(&squad.name)?, &[member])
        }
        Operation::Lead { room, member } => lead(core, &room.admit(core)?, member.as_deref()),
        Operation::Remove { room, member } => remove(core, &room.admit(core)?, &member),
        Operation::Assign {
            source,
            destination,
            member,
            move_member,
        } => {
            let source = source.map(|room| room.admit(core)).transpose()?;
            let destination = destination.admit(core)?;
            assign(
                core,
                source.as_ref(),
                &destination,
                &member,
                move_member,
                config.layout(&destination.name)?,
            )
        }
        Operation::DeleteSquad {
            room,
            members,
            publication,
        } => {
            let mut outcome = delete_squad(core, &room, &members)?;
            if outcome.complete
                && let Some(preview) = publication
            {
                let applied = publish::apply_after_delete(core, &preview);
                outcome.document["coreLeads"] = applied.document["coreLeads"].clone();
            }
            Ok(outcome)
        }
        Operation::RenameSquad { room, name } => {
            room.admit(core)?;
            rename_squad(
                core,
                config,
                &Rename {
                    room_id: room.id,
                    old: room.name,
                    new: name,
                    expected_revision: Some(room.revision),
                    repair: false,
                },
            )
        }
    }
}

pub(crate) fn delete_command(
    core: &Core,
    name: &str,
    print: bool,
    consent: crate::consent::Consent,
    publish_consent: crate::consent::Consent,
) -> Result<Outcome, SquadError> {
    let squad = Squad::resolve(core, Some(name))?;
    let roster = squad.roster_snapshot(core, false)?;
    let room = deletion_target(&squad, &roster.room)?;
    let lead = roster.members.iter().any(|member| member.is_lead());
    let plan = json!({
        "squad": name, "roomId": room.id, "revision": room.revision, "lead": lead,
        "members": roster.members.iter()
            .map(|member| json!({"id":member.id,"name":member.name}))
            .collect::<Vec<_>>(),
    });
    if print {
        return Ok(plan.into());
    }
    crate::consent::ask(consent, delete_text(&plan).trim_end(), "Delete this squad?")?;
    let members = roster
        .members
        .into_iter()
        .map(|member| member.id)
        .collect::<Vec<_>>();
    let mut outcome = delete_squad(core, &room, &members)?;
    outcome.document["plan"] = plan;
    Ok(if lead && outcome.complete {
        publish::command(core, outcome, publish_consent)
    } else {
        outcome
    })
}

pub(crate) fn delete_text(document: &Value) -> String {
    let squad = document["squad"].as_str().unwrap_or_default();
    let names = |rows: &Value| {
        rows.as_array()
            .into_iter()
            .flatten()
            .filter_map(|row| row["name"].as_str())
            .map(tmt_cli_style::table::escape)
            .collect::<Vec<_>>()
            .join(", ")
    };
    if let Some(members) = document.get("members") {
        let members = names(members);
        return if members.is_empty() {
            format!("Delete squad {squad}. Its history is kept.\n")
        } else {
            format!(
                "Delete squad {squad}. Move {members} to Common pool and keep them running. Room history is kept.\n"
            )
        };
    }
    let mut result = String::new();
    let moved = names(&document["moved"]);
    if !moved.is_empty() {
        result.push_str(&format!("Moved {moved} to Common pool.\n"));
    }
    if document["closed"] == true {
        result.push_str(&format!("Deleted squad {squad}. Room history is kept.\n"));
    } else if let Some(error) = document["failed"]["error"]["message"].as_str() {
        result.push_str(&format!(
            "Deletion of {squad} was not confirmed. {}\n",
            tmt_cli_style::table::escape(error)
        ));
    }
    let publication = &document["coreLeads"];
    if let Ok(preview) = publish::Preview::from_document(publication) {
        result.push_str(&preview.text());
        result.push('\n');
    } else if let Some(message) = publish::message(publication) {
        result.push_str(&format!("{message}\n"));
    }
    result
}

fn deletion_target(squad: &Squad, room: &Value) -> Result<RoomTarget, SquadError> {
    let changed = || {
        SquadError::new(
            "ROOM_REVISION_CONFLICT",
            "The squad changed. Review it again before deleting.",
        )
    };
    let revision = room["revision"]
        .as_u64()
        .filter(|revision| *revision > 0)
        .ok_or_else(changed)?;
    if room["id"] != squad.room_id
        || room["name"] != squad::room_name(&squad.name)
        || room["retired"] != false
    {
        return Err(changed());
    }
    Ok(RoomTarget {
        id: squad.room_id.clone(),
        name: squad.name.clone(),
        revision,
    })
}

/// Members leave one by one through the ordinary remove; the first failure stops before
/// the room is touched, so the squad stays. Only a fully emptied squad is retired.
fn delete_squad(core: &Core, room: &RoomTarget, members: &[String]) -> Result<Outcome, SquadError> {
    let squad = Squad {
        name: room.name.clone(),
        room_id: room.id.clone(),
    };
    let roster = squad.roster_snapshot(core, false)?;
    if deletion_target(&squad, &roster.room)? != *room {
        return Err(SquadError::new(
            "ROOM_REVISION_CONFLICT",
            "The squad changed. Review it again before deleting.",
        ));
    }
    let mut current: Vec<_> = roster.members.into_iter().map(|member| member.id).collect();
    let mut frozen = members.to_vec();
    current.sort();
    frozen.sort();
    if current != frozen {
        return Err(SquadError::new(
            "ROOM_REVISION_CONFLICT",
            "The squad's agents changed; close and refresh before deleting.",
        ));
    }
    let mut document = json!({"squad": squad.name, "moved": [], "failed": null, "closed": false});
    for id in members {
        let removed = match remove(core, &squad, id) {
            Ok(removed) => removed,
            Err(error) => {
                let mut outcome = removal_failed(document, "membership", &error);
                outcome.document["failed"]["id"] = json!(id);
                return Ok(outcome);
            }
        };
        if !removed.complete {
            let mut failed = removed.document["failed"].clone();
            failed["id"] = json!(id);
            document["failed"] = failed;
            return Ok(Outcome {
                document,
                complete: false,
            });
        }
        document["moved"]
            .as_array_mut()
            .expect("moved list")
            .push(removed.document["removed"].clone());
    }
    let retired = (|| {
        let roster = squad.roster_snapshot(core, false)?;
        let target = deletion_target(&squad, &roster.room)?;
        if !roster.members.is_empty() {
            return Err(SquadError::new(
                "ROOM_REVISION_CONFLICT",
                "The squad has new members. Review it again before deleting.",
            ));
        }
        let result = core.api_write(
            "rooms.retire",
            json!({"roomId": target.id, "expectedRevision": target.revision}),
            None,
        )?;
        if result["id"] != target.id || result["retired"] != true {
            return Err(SquadError::new(
                "SQUAD_CORE_UNAVAILABLE",
                "Core did not confirm the room retirement.",
            ));
        }
        Ok(())
    })();
    if let Err(error) = retired {
        return Ok(removal_failed(document, "room", &error));
    }
    document["closed"] = json!(true);
    Ok(document.into())
}
