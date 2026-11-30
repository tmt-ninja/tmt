//! The Digest owner: one agent the person picks to suggest plan changes, and its suggestion
//! cards. Ops keeps both in its state database; nothing here changes a Core setting. A card is
//! applied only through the board's existing orchestration Preview → confirm → Apply, after
//! which it records who suggested and who applied it.
use crate::core::{Core, SquadError};
use serde_json::{Map, Value, json};
use std::path::Path;
use tmt_ops::state::{Cause, Database, Refusal, Slot, StateFailure};

const LIMIT: u64 = 1024 * 1024;
/// Open cards at once; a newer one retires the oldest.
pub(crate) const MAX_OPEN: usize = 10;
/// Settled cards kept as the record of who suggested and who applied.
pub(crate) const MAX_SETTLED: usize = 50;
const NOTE: usize = 500;
const VERSION: u64 = 1;

#[derive(Clone, Debug, PartialEq, Eq)]
pub(crate) struct Owner {
    pub id: String,
    pub name: String,
    pub set_by: String,
    pub set_at_ms: u64,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(crate) enum State {
    Open,
    Applied,
    Dismissed,
    /// Retired without a decision: the owner changed, or newer cards pushed it out.
    Superseded,
}
impl State {
    fn word(self) -> &'static str {
        match self {
            Self::Open => "open",
            Self::Applied => "applied",
            Self::Dismissed => "dismissed",
            Self::Superseded => "superseded",
        }
    }
    fn read(word: &str) -> Option<Self> {
        [Self::Open, Self::Applied, Self::Dismissed, Self::Superseded]
            .into_iter()
            .find(|state| state.word() == word)
    }
}

/// One plan field before and after; `"inherit"` stands for an unset field.
#[derive(Clone, Debug, PartialEq, Eq)]
pub(crate) struct Change {
    pub field: String,
    pub from: Value,
    pub to: Value,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub(crate) struct Suggestion {
    pub id: String,
    pub by: String,
    pub by_name: String,
    pub created_at_ms: u64,
    pub note: Option<String>,
    pub plan_id: String,
    pub plan_name: String,
    pub plan_revision: u64,
    /// Core's normalized `plan.set` from the validating preview; Apply previews it again.
    pub mutation: Value,
    pub changes: Vec<Change>,
    /// (identity UUID, name) of the agents whose effective policy changes.
    pub affects: Vec<(String, String)>,
    pub state: State,
    pub settled_at_ms: Option<u64>,
    pub settled_by: Option<String>,
    pub applied_revision: Option<u64>,
}

#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub(crate) struct Document {
    pub revision: u64,
    pub owner: Option<Owner>,
    pub suggestions: Vec<Suggestion>,
}

fn invalid() -> SquadError {
    SquadError::new(
        "SQUAD_DIGEST_OWNER_INVALID",
        "The stored Digest owner document is not readable by this Ops; nothing was changed.",
    )
}
fn text(value: &Value, key: &str) -> Result<String, SquadError> {
    value[key].as_str().map(str::to_owned).ok_or_else(invalid)
}
fn number(value: &Value, key: &str) -> Result<u64, SquadError> {
    value[key].as_u64().ok_or_else(invalid)
}
fn optional<T>(
    value: &Value,
    key: &str,
    read: impl Fn(&Value) -> Option<T>,
) -> Result<Option<T>, SquadError> {
    match &value[key] {
        Value::Null => Ok(None),
        present => read(present).map(Some).ok_or_else(invalid),
    }
}

impl Document {
    pub(crate) fn open(&self) -> impl Iterator<Item = &Suggestion> {
        self.suggestions
            .iter()
            .filter(|suggestion| suggestion.state == State::Open)
    }

    pub(crate) fn encode(&self) -> Value {
        json!({
            "version": VERSION,
            "revision": self.revision,
            "owner": self.owner.as_ref().map(|owner| json!({
                "identityId": owner.id, "name": owner.name,
                "setBy": owner.set_by, "setAtMs": owner.set_at_ms,
            })),
            "suggestions": self.suggestions.iter().map(|card| json!({
                "id": card.id, "by": card.by, "byName": card.by_name,
                "createdAtMs": card.created_at_ms, "note": card.note,
                "plan": {"id": card.plan_id, "name": card.plan_name, "revision": card.plan_revision},
                "mutation": card.mutation,
                "changes": card.changes.iter().map(|change| json!({
                    "field": change.field, "from": change.from, "to": change.to,
                })).collect::<Vec<_>>(),
                "affects": card.affects.iter().map(|(id, name)| json!({"identityId": id, "name": name}))
                    .collect::<Vec<_>>(),
                "state": card.state.word(),
                "settledAtMs": card.settled_at_ms, "settledBy": card.settled_by,
                "appliedRevision": card.applied_revision,
            })).collect::<Vec<_>>(),
        })
    }

    pub(crate) fn decode(value: &Value) -> Result<Self, SquadError> {
        if value["version"].as_u64() != Some(VERSION) {
            return Err(invalid());
        }
        let owner = match &value["owner"] {
            Value::Null => None,
            owner @ Value::Object(_) => Some(Owner {
                id: text(owner, "identityId")?,
                name: text(owner, "name")?,
                set_by: text(owner, "setBy")?,
                set_at_ms: number(owner, "setAtMs")?,
            }),
            _ => return Err(invalid()),
        };
        let suggestions = value["suggestions"]
            .as_array()
            .ok_or_else(invalid)?
            .iter()
            .map(|card| {
                let plan = &card["plan"];
                Ok(Suggestion {
                    id: text(card, "id")?,
                    by: text(card, "by")?,
                    by_name: text(card, "byName")?,
                    created_at_ms: number(card, "createdAtMs")?,
                    note: optional(card, "note", |v| v.as_str().map(str::to_owned))?,
                    plan_id: text(plan, "id")?,
                    plan_name: text(plan, "name")?,
                    plan_revision: number(plan, "revision")?,
                    mutation: card["mutation"].clone(),
                    changes: card["changes"]
                        .as_array()
                        .ok_or_else(invalid)?
                        .iter()
                        .map(|change| {
                            Ok(Change {
                                field: text(change, "field")?,
                                from: change["from"].clone(),
                                to: change["to"].clone(),
                            })
                        })
                        .collect::<Result<_, SquadError>>()?,
                    affects: card["affects"]
                        .as_array()
                        .ok_or_else(invalid)?
                        .iter()
                        .map(|member| Ok((text(member, "identityId")?, text(member, "name")?)))
                        .collect::<Result<_, SquadError>>()?,
                    state: card["state"]
                        .as_str()
                        .and_then(State::read)
                        .ok_or_else(invalid)?,
                    settled_at_ms: optional(card, "settledAtMs", Value::as_u64)?,
                    settled_by: optional(card, "settledBy", |v| v.as_str().map(str::to_owned))?,
                    applied_revision: optional(card, "appliedRevision", Value::as_u64)?,
                })
            })
            .collect::<Result<_, SquadError>>()?;
        Ok(Self {
            revision: number(value, "revision")?,
            owner,
            suggestions,
        })
    }

    /// Retire the oldest open cards beyond the bound and keep only the newest settled ones.
    fn trim(&mut self, now_ms: u64) {
        let open = self.open().count();
        if open > MAX_OPEN {
            let mut retire = open - MAX_OPEN;
            for card in &mut self.suggestions {
                if retire > 0 && card.state == State::Open {
                    card.state = State::Superseded;
                    card.settled_at_ms = Some(now_ms);
                    retire -= 1;
                }
            }
        }
        let settled = self
            .suggestions
            .iter()
            .filter(|card| card.state != State::Open)
            .count();
        let mut drop = settled.saturating_sub(MAX_SETTLED);
        self.suggestions.retain(|card| {
            if drop > 0 && card.state != State::Open {
                drop -= 1;
                false
            } else {
                true
            }
        });
    }
}

fn slot(root: &Path) -> Slot {
    Slot {
        kind: "digest-owner",
        key: String::new(),
        // No earlier release stored a Digest owner, so this legacy name is one nothing creates.
        legacy: root.join("digest-owner.json"),
        limit: LIMIT,
    }
}

fn refused(refusal: Refusal) -> SquadError {
    let mut message = refusal.message;
    if refusal.cause == Cause::Busy {
        message.push_str(" Run the same command again.");
    }
    SquadError::new("SQUAD_DIGEST_OWNER_STORE", message)
}
fn failed(failure: StateFailure<SquadError>) -> SquadError {
    match failure {
        StateFailure::Refused(refusal) => refused(refusal),
        StateFailure::Change(error) => error,
    }
}
fn decode_bytes(bytes: Option<&[u8]>) -> Result<Document, SquadError> {
    match bytes {
        None => Ok(Document::default()),
        Some(bytes) => serde_json::from_slice(bytes)
            .map_err(|_| invalid())
            .and_then(|value| Document::decode(&value)),
    }
}

/// The current document; an absent store reads as no owner and no cards, creating nothing.
pub(crate) fn read_at(root: &Path) -> Result<Document, SquadError> {
    let slot = slot(root);
    match Database::open_existing(root, &slot.legacy).map_err(refused)? {
        None => Ok(Document::default()),
        Some(mut database) => database.read(&slot, decode_bytes).map_err(failed),
    }
}
pub(crate) fn read(core: &Core) -> Result<Document, SquadError> {
    read_at(&crate::migration::state_root(core)?)
}

/// Change the document in one write transaction; `change` sees the stored revision.
fn update<T>(
    root: &Path,
    change: impl FnOnce(&mut Document) -> Result<T, SquadError>,
) -> Result<(Document, T), SquadError> {
    let slot = slot(root);
    let mut database = Database::open(root).map_err(refused)?;
    database
        .update(
            &slot,
            |bytes| {
                let mut document = decode_bytes(bytes)?;
                let value = change(&mut document)?;
                document.revision += 1;
                let bytes = serde_json::to_vec(&document.encode()).map_err(|_| invalid())?;
                Ok((Some(bytes), (document, value)))
            },
            |_, _| Ok(()),
        )
        .map_err(failed)
}

fn conflict() -> SquadError {
    SquadError::new(
        "SQUAD_DIGEST_OWNER_CONFLICT",
        "The Digest owner changed since it was read; refresh and try again.",
    )
}

/// Set or clear the owner. A former owner's open cards retire without a decision.
pub(crate) fn assign(
    root: &Path,
    expected_revision: u64,
    owner: Option<(String, String)>,
    by: &str,
    now_ms: u64,
) -> Result<Document, SquadError> {
    update(root, |document| {
        if document.revision != expected_revision {
            return Err(conflict());
        }
        let owner = owner.map(|(id, name)| Owner {
            id,
            name,
            set_by: by.to_owned(),
            set_at_ms: now_ms,
        });
        for card in &mut document.suggestions {
            if card.state == State::Open && owner.as_ref().is_none_or(|owner| owner.id != card.by) {
                card.state = State::Superseded;
                card.settled_at_ms = Some(now_ms);
            }
        }
        document.owner = owner;
        document.trim(now_ms);
        Ok(())
    })
    .map(|(document, ())| document)
}

/// Close an open card: applied (with Core's resulting configuration revision) or dismissed.
pub(crate) fn settle(
    root: &Path,
    id: &str,
    state: State,
    by: &str,
    applied_revision: Option<u64>,
    now_ms: u64,
) -> Result<Document, SquadError> {
    update(root, |document| {
        let card = document
            .suggestions
            .iter_mut()
            .find(|card| card.id == id && card.state == State::Open)
            .ok_or_else(|| {
                SquadError::new(
                    "SQUAD_DIGEST_SUGGESTION_SETTLED",
                    "That suggestion is no longer open; refresh to see its outcome.",
                )
            })?;
        card.state = state;
        card.settled_at_ms = Some(now_ms);
        card.settled_by = Some(by.to_owned());
        card.applied_revision = applied_revision;
        document.trim(now_ms);
        Ok(())
    })
    .map(|(document, ())| document)
}

/// What `tmt ops digest suggest` asks for, already parsed from its arguments.
pub(crate) struct Request<'a> {
    pub identity: Option<&'a str>,
    pub plan: &'a str,
    pub sets: Vec<(String, String)>,
    pub note: Option<String>,
}

/// The owner proposes a plan change. Core previews it to validate; nothing is applied.
pub(crate) fn suggest(core: &Core, request: Request<'_>) -> Result<Suggestion, SquadError> {
    let root = crate::migration::state_root(core)?;
    let actor = crate::management::actor(core, request.identity, &crate::management::DIGEST)?;
    let owner = read_at(&root)?.owner;
    admit(owner.as_ref(), &actor.id)?;
    if request
        .note
        .as_ref()
        .is_some_and(|note| note.chars().count() > NOTE)
    {
        return Err(SquadError::new(
            "SQUAD_INPUT_INVALID",
            format!("A note may have at most {NOTE} characters."),
        ));
    }
    let plans = core.api(
        "orchestration.read",
        json!({"view": "plans", "plan": request.plan}),
    )?;
    let plan = match plans["plans"].as_array().map(Vec::as_slice) {
        Some([plan]) => plan.clone(),
        _ => {
            return Err(SquadError::new(
                "ORCH_PLAN_NOT_FOUND",
                format!("No single plan matches {}.", request.plan),
            ));
        }
    };
    let mut fields = plan["fields"].as_object().cloned().unwrap_or_default();
    for (key, value) in &request.sets {
        crate::plan_fields::set(&mut fields, key, value)
            .map_err(|message| SquadError::new("SQUAD_INPUT_INVALID", message))?;
    }
    let changes = changes(plan["fields"].as_object(), &fields);
    if changes.is_empty() {
        return Err(SquadError::new(
            "SQUAD_INPUT_INVALID",
            "This suggestion changes nothing in the plan.",
        ));
    }
    let mut candidate = plan.clone();
    candidate["fields"] = Value::Object(fields);
    let plan_id = text(&plan, "id").map_err(|_| core_reference())?;
    let preview = core.api(
        "orchestration.write",
        json!({"phase": "preview", "mutation": {"kind": "plan.set", "plan": plan_id, "candidate": candidate}}),
    )?;
    let names = |id: &str| {
        preview["after"]["members"]
            .as_array()
            .into_iter()
            .flatten()
            .find(|member| member["identityId"] == id)
            .and_then(|member| member["name"].as_str())
            .unwrap_or(id)
            .to_owned()
    };
    let affects = preview["changes"]
        .as_array()
        .into_iter()
        .flatten()
        .filter_map(|change| change["identityId"].as_str())
        .map(|id| (id.to_owned(), names(id)))
        .collect();
    let now_ms = crate::status::now_ms();
    let card = Suggestion {
        id: crate::id::new_v4()
            .map_err(|error| SquadError::new("SQUAD_DIGEST_OWNER_STORE", error.to_string()))?,
        by: actor.id.clone(),
        by_name: actor.name.clone(),
        created_at_ms: now_ms,
        note: request.note,
        plan_id,
        plan_name: plan["name"].as_str().unwrap_or_default().to_owned(),
        plan_revision: plan["revision"].as_u64().ok_or_else(core_reference)?,
        mutation: preview["mutation"].clone(),
        changes,
        affects,
        state: State::Open,
        settled_at_ms: None,
        settled_by: None,
        applied_revision: None,
    };
    let stored = card.clone();
    update(&root, move |document| {
        // The owner may have changed while Core previewed.
        admit(document.owner.as_ref(), &stored.by)?;
        document.suggestions.push(stored);
        document.trim(now_ms);
        Ok(())
    })?;
    Ok(card)
}

fn core_reference() -> SquadError {
    SquadError::new(
        "SQUAD_CORE_UNAVAILABLE",
        "Core returned an incomplete plan.",
    )
}

/// Only the current owner suggests.
fn admit(owner: Option<&Owner>, actor: &str) -> Result<(), SquadError> {
    match owner {
        Some(owner) if owner.id == actor => Ok(()),
        Some(owner) => Err(SquadError::new(
            "SQUAD_DIGEST_PERMISSION_DENIED",
            format!(
                "Only the Digest owner ({}) can suggest plan changes.",
                owner.name
            ),
        )),
        None => Err(SquadError::new(
            "SQUAD_DIGEST_PERMISSION_DENIED",
            "No Digest owner is assigned; the person picks one in Ops Activity.",
        )),
    }
}

fn changes(before: Option<&Map<String, Value>>, after: &Map<String, Value>) -> Vec<Change> {
    let inherit = Value::from("inherit");
    crate::plan_fields::KEYS
        .iter()
        .filter_map(|key| {
            let from = before
                .and_then(|fields| fields.get(*key))
                .unwrap_or(&inherit);
            let to = after.get(*key).unwrap_or(&inherit);
            (from != to).then(|| Change {
                field: (*key).to_owned(),
                from: from.clone(),
                to: to.clone(),
            })
        })
        .collect()
}

#[cfg(test)]
mod tests;
