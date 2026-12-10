//! Question blocks register in the same publication as their block changes. Admission counts
//! live questions, while inactive entries can preserve routing and state for a later restore
//! until the registry needs their space. HTML registration follows its own rules.
use super::{ops::Refusal, schema::ROOT};
use crate::{limits, question_registry};
use serde_json::{Map, Value, json};
use std::collections::BTreeSet;

/// Whether a question's `description` prop says something.
pub fn described(value: Option<&Value>) -> bool {
    value
        .and_then(Value::as_str)
        .is_some_and(|text| !text.trim().is_empty())
}

/// Whether `op` inserts a titled question with no description (#7436): the batch validator refuses
/// it, and `page check` reports it for a batch file. An untitled one is the browser's new block.
pub fn asks_without_description(op: &Value) -> bool {
    op["op"] == "insert"
        && op["type"] == "question"
        && op["text"]
            .as_str()
            .is_some_and(|title| !title.trim().is_empty())
        && !described(op.get("props").and_then(|props| props.get("description")))
}

/// The live question blocks among `touched` (a batch receipt's `ops`) that have no description
/// after the batch: what a write tells its caller, since questions made before the prop keep theirs
/// missing until someone adds it.
pub fn undescribed(blocks: &Value, touched: &Value) -> Vec<String> {
    let Some(blocks) = blocks.as_object() else {
        return Vec::new();
    };
    let live = live_questions(blocks);
    let mut ids: Vec<String> = touched
        .as_array()
        .into_iter()
        .flatten()
        .filter_map(|op| op["id"].as_str())
        .filter(|id| live.contains(id) && !described(blocks[*id]["props"].get("description")))
        .map(str::to_owned)
        .collect();
    ids.sort_unstable();
    ids.dedup();
    ids
}

fn live_questions(blocks: &Map<String, Value>) -> BTreeSet<&str> {
    blocks
        .iter()
        .filter(|(_, block)| {
            // The block schema allows a question at the root or under a root card.
            block["type"] == "question"
                && block.get("deleted").is_none()
                && block["parent"].as_str().is_some_and(|parent| {
                    parent == ROOT
                        || blocks
                            .get(parent)
                            .is_some_and(|card| card.get("deleted").is_none())
                })
        })
        .map(|(id, _)| id.as_str())
        .collect()
}

/// The round a question block asks now (#7452): `props.round`, else the first.
pub fn round(block: &Value) -> u64 {
    block["props"]["round"].as_u64().unwrap_or(1)
}

/// The live questions this batch asked again (#7452): their round grew.
fn reasked<'a>(before: &Map<String, Value>, next: &'a Map<String, Value>) -> Vec<&'a str> {
    live_questions(next)
        .into_iter()
        .filter(|id| {
            before
                .get(*id)
                .is_some_and(|was| round(&next[*id]) > round(was))
        })
        .collect()
}

/// The registry after the block batch, or `None` when the entries are unchanged. A question asked
/// again (#7452) that was handled opens again in the same publication.
pub fn register(
    meta: &Value,
    before: &Value,
    next: &Value,
    attribution: &Value,
) -> Result<Option<Value>, Refusal> {
    let (Some(before_blocks), Some(next_blocks)) = (before.as_object(), next.as_object()) else {
        return Ok(None);
    };
    let reopened = reopen(meta, before_blocks, next_blocks, attribution)?;
    let meta = &match &reopened {
        Some(questions) => json!({ "questions": questions }),
        None => meta.clone(),
    };
    let before = live_questions(before_blocks);
    let next = live_questions(next_blocks);
    if next.is_subset(&before) {
        // Let a page that merged concurrent inserts above the limit still edit or remove them.
        return Ok(reopened);
    }
    if next.len() > limits::QUESTION_PAGE {
        return Err(Refusal::QuestionCapacity {
            current: before.len(),
            requested: next.len(),
        });
    }

    let mut entries = meta["questions"].as_array().cloned().unwrap_or_default();
    let new_ids: Vec<_> = next
        .difference(&before)
        .filter(|id| !entries.iter().any(|entry| entry["id"] == **id))
        .collect();
    if new_ids.is_empty() {
        return Ok(reopened);
    }

    // Retain as much inactive history as fits, evicting oldest inactive entries first.
    let mut excess = (entries.len() + new_ids.len()).saturating_sub(limits::QUESTION_PAGE);
    entries.retain(|entry| {
        if excess > 0 && !entry["id"].as_str().is_some_and(|id| next.contains(id)) {
            excess -= 1;
            return false;
        }
        true
    });
    let mut registry = Value::Array(entries);
    for id in new_ids {
        registry =
            question_registry::apply(&registry, "question.add", &json!({ "id": id }), attribution)
                .map_err(|_| Refusal::Invalid)?;
    }
    Ok(Some(registry))
}

/// The registry with each handled question this batch asked again open, or `None` when none was.
fn reopen(
    meta: &Value,
    before: &Map<String, Value>,
    next: &Map<String, Value>,
    attribution: &Value,
) -> Result<Option<Value>, Refusal> {
    let mut registry = meta["questions"].clone();
    let mut changed = false;
    for id in reasked(before, next) {
        let handled = registry
            .as_array()
            .into_iter()
            .flatten()
            .any(|entry| entry["id"] == id && entry["state"] == "handled");
        if handled {
            registry = question_registry::apply(
                &registry,
                "question.reopen",
                &json!({ "id": id }),
                attribution,
            )
            .map_err(|_| Refusal::Invalid)?;
            changed = true;
        }
    }
    Ok(changed.then_some(registry))
}

#[cfg(test)]
mod tests {
    use super::*;

    const A: &str = "10000000-0000-4000-8000-000000000001";
    const B: &str = "10000000-0000-4000-8000-000000000002";

    fn attribution() -> Value {
        json!({"writerId": "30000000-0000-4000-8000-000000000001", "timeMs": 1_700_000_000_000u64})
    }
    fn blocks(items: &[(&str, &str)]) -> Value {
        let map: serde_json::Map<String, Value> = items
            .iter()
            .map(|(id, kind)| {
                (
                    (*id).to_owned(),
                    json!({"type": kind, "parent": "root", "pos": "V", "props": {}}),
                )
            })
            .collect();
        Value::Object(map)
    }

    #[test]
    fn a_new_question_block_is_registered_open_without_an_agent() {
        let next = blocks(&[(A, "question"), (B, "paragraph")]);
        let got = register(&json!({}), &blocks(&[]), &next, &attribution())
            .unwrap()
            .unwrap();
        assert_eq!(got.as_array().unwrap().len(), 1);
        assert_eq!(got[0]["id"], A);
        assert_eq!(got[0]["state"], "open");
        assert!(got[0].get("agent").is_none());
    }

    #[test]
    fn nothing_changes_for_other_blocks_or_a_question_already_there() {
        let both = blocks(&[(A, "question"), (B, "paragraph")]);
        assert_eq!(register(&json!({}), &both, &both, &attribution()), Ok(None));
        let only_text = blocks(&[(B, "paragraph")]);
        assert_eq!(
            register(&json!({}), &blocks(&[]), &only_text, &attribution()),
            Ok(None)
        );
    }

    #[test]
    fn inactive_entries_make_room_without_changing_live_metadata() {
        let before = blocks(&[(A, "question")]);
        let next = blocks(&[(A, "question"), (B, "question")]);
        let mut entries: Vec<Value> = (0..limits::QUESTION_PAGE - 1)
            .map(|n| {
                json!({"id": format!("20000000-0000-4000-8000-{n:012}"), "state": "open",
                       "attribution": attribution()})
            })
            .collect();
        entries.push(
            json!({"id": A, "state": "handled", "title": "Keep my title",
                            "attribution": attribution()}),
        );
        let meta = json!({"questions": entries});
        let got = register(&meta, &before, &next, &attribution())
            .unwrap()
            .unwrap();
        let got = got.as_array().unwrap();
        assert_eq!(&got[..limits::QUESTION_PAGE - 1], &entries[1..]);
        assert_eq!(got.last().unwrap()["id"], B);
        assert_eq!(
            register(&meta, &blocks(&[]), &before, &attribution()),
            Ok(None)
        );
    }
}
