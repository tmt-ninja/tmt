//! Owner overrides for resources projected from a page's admitted conversations.
use crate::closed;
use serde_json::{Value, json};

const MAX_ENTRIES: usize = 512;
const MAX_TITLE_BYTES: usize = 128;
const MAX_MAP_BYTES: usize = 64 * 1024;

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(crate) enum Fault {
    Invalid,
    Capacity,
}

impl From<Fault> for crate::page::Fault {
    fn from(fault: Fault) -> Self {
        match fault {
            Fault::Invalid => Self::Invalid,
            Fault::Capacity => Self::Capacity,
        }
    }
}

enum Action<'a> {
    Rename(&'a str),
    ClearTitle,
    Pin,
    Unpin,
    Remove,
    Restore,
}

fn valid_key(key: &str) -> bool {
    key.split_once(':').is_some_and(|(kind, digest)| {
        matches!(kind, "url" | "colab" | "attachment")
            && digest.len() == 64
            && digest
                .bytes()
                .all(|byte| matches!(byte, b'0'..=b'9' | b'a'..=b'f'))
    })
}

fn title(value: &Value) -> closed::Result<&str> {
    let title = closed::nonempty(value, MAX_TITLE_BYTES)?;
    closed::require(title.trim() == title)?;
    Ok(title)
}

fn action(body: &Value) -> Result<(&str, Action<'_>), Fault> {
    let key = body["key"]
        .as_str()
        .filter(|key| valid_key(key))
        .ok_or(Fault::Invalid)?;
    let name = body["op"].as_str().ok_or(Fault::Invalid)?;
    if name == "rename" {
        closed::keys(body, &["key", "op", "title"], &[]).map_err(|_| Fault::Invalid)?;
        let name = title(&body["title"]).map_err(|_| {
            if body["title"]
                .as_str()
                .is_some_and(|title| title.len() > MAX_TITLE_BYTES)
            {
                Fault::Capacity
            } else {
                Fault::Invalid
            }
        })?;
        return Ok((key, Action::Rename(name)));
    }
    closed::keys(body, &["key", "op"], &[]).map_err(|_| Fault::Invalid)?;
    let action = match name {
        "clearTitle" => Action::ClearTitle,
        "pin" => Action::Pin,
        "unpin" => Action::Unpin,
        "remove" => Action::Remove,
        "restore" => Action::Restore,
        _ => return Err(Fault::Invalid),
    };
    Ok((key, action))
}

pub(crate) fn validate_action(body: &Value) -> Result<(), Fault> {
    action(body).map(|_| ())
}

pub(crate) fn valid(value: &Value) -> bool {
    closed::keys(value, &["version", "entries"], &[]).is_ok()
        && closed::integer(&value["version"]) == Ok(1)
        && value["entries"].as_object().is_some_and(|entries| {
            !entries.is_empty()
                && entries.len() <= MAX_ENTRIES
                && entries.iter().all(|(key, entry)| {
                    valid_key(key)
                        && closed::keys(entry, &[], &["title", "pinned", "removed"]).is_ok()
                        && entry.as_object().is_some_and(|fields| !fields.is_empty())
                        && entry.get("title").is_none_or(|value| title(value).is_ok())
                        && ["pinned", "removed"].iter().all(|field| {
                            entry
                                .get(field)
                                .is_none_or(|value| value.as_bool() == Some(true))
                        })
                })
        })
        && within_size(value)
}

fn within_size(value: &Value) -> bool {
    closed::canonical(value).is_ok_and(|bytes| bytes.len() <= MAX_MAP_BYTES)
}

/// Apply a single action to a validated snapshot. Only Restore clears a removal, even when the
/// target appears in a newer conversation record or another owner device changes its flags.
pub(crate) fn apply(current: Option<&Value>, body: &Value) -> Result<Option<Value>, Fault> {
    let (key, action) = action(body)?;
    let mut next = current
        .cloned()
        .unwrap_or_else(|| json!({"version": 1, "entries": {}}));
    let entries = next["entries"].as_object_mut().ok_or(Fault::Invalid)?;
    let mut entry = entries
        .get(key)
        .and_then(Value::as_object)
        .cloned()
        .unwrap_or_default();
    match action {
        Action::Rename(title) => {
            entry.insert("title".into(), json!(title));
        }
        Action::ClearTitle => {
            entry.remove("title");
        }
        Action::Pin => {
            entry.insert("pinned".into(), json!(true));
        }
        Action::Unpin => {
            entry.remove("pinned");
        }
        Action::Remove => {
            entry.insert("removed".into(), json!(true));
        }
        Action::Restore => {
            entry.remove("removed");
        }
    }
    if entry.is_empty() {
        entries.remove(key);
    } else {
        entries.insert(key.into(), Value::Object(entry));
    }
    if entries.is_empty() {
        return Ok(None);
    }
    if entries.len() > MAX_ENTRIES || !within_size(&next) {
        return Err(Fault::Capacity);
    }
    Ok(Some(next))
}

#[cfg(test)]
mod tests {
    use super::*;

    fn key(index: usize) -> String {
        format!("url:{index:064x}")
    }

    #[test]
    fn only_restore_clears_a_removal() {
        let key = key(1);
        let body = |op| json!({"key": key, "op": op});
        let removed = apply(None, &body("remove")).unwrap().unwrap();
        let renamed = apply(
            Some(&removed),
            &json!({"key": key, "op": "rename", "title": "A title"}),
        )
        .unwrap()
        .unwrap();
        let pinned = apply(Some(&renamed), &body("pin")).unwrap().unwrap();
        assert_eq!(
            pinned["entries"][&key],
            json!({"title": "A title", "pinned": true, "removed": true})
        );
        let restored = apply(Some(&pinned), &body("restore")).unwrap().unwrap();
        assert_eq!(
            restored["entries"][&key],
            json!({"title": "A title", "pinned": true})
        );
        assert_eq!(apply(Some(&removed), &body("restore")), Ok(None));
    }

    #[test]
    fn capacity_refuses_new_entries_and_allows_restoration() {
        let mut entries = serde_json::Map::new();
        for index in 0..MAX_ENTRIES {
            entries.insert(key(index), json!({"removed": true}));
        }
        let full = json!({"version": 1, "entries": entries});
        assert!(valid(&full));
        let new = json!({"key": key(MAX_ENTRIES), "op": "remove"});
        assert_eq!(apply(Some(&full), &new), Err(Fault::Capacity));
        let shrunk = apply(Some(&full), &json!({"key": key(0), "op": "restore"}))
            .unwrap()
            .unwrap();
        assert!(apply(Some(&shrunk), &new).is_ok());
        assert_eq!(
            apply(
                None,
                &json!({"key": key(0), "op": "rename", "title": "é".repeat(65)})
            ),
            Err(Fault::Capacity)
        );
    }

    #[test]
    fn version_keys_and_sparse_records_are_closed() {
        let key = key(1);
        for value in [
            json!({"version": 2, "entries": {(&key): {"removed": true}}}),
            json!({"version": 1, "entries": {(&key): {}}}),
            json!({"version": 1, "entries": {(&key): {"pinned": false}}}),
            json!({"version": 1, "entries": {(&key): {"title": "   "}}}),
            json!({"version": 1, "entries": {(&key): {"other": true}}}),
            json!({"version": 1, "entries": {"raw-url": {"removed": true}}}),
            json!({"version": 1, "entries": {}}),
        ] {
            assert!(!valid(&value), "{value}");
        }
        assert_eq!(
            validate_action(&json!({"key": key, "op": "pin", "removed": false})),
            Err(Fault::Invalid)
        );
        let entries: serde_json::Map<_, _> = (0..MAX_ENTRIES)
            .map(|index| {
                (
                    self::key(index),
                    json!({"title": "a".repeat(MAX_TITLE_BYTES)}),
                )
            })
            .collect();
        assert!(!valid(&json!({"version": 1, "entries": entries})));
    }
}
