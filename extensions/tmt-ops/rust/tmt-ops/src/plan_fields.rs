//! Plan policy fields as a person types them. The Activity plan form and
//! `tmt ops digest suggest` both build candidates here, so the field rules have one owner;
//! Core's preview still validates the whole candidate.
use serde_json::{Map, Value, json};

/// The fields a plan may set, in the order people read them.
pub(crate) const KEYS: [&str; 5] = ["state", "receiving", "sending", "routine", "talkLimit"];

fn one_of(value: &str, allowed: &[&str], error: &'static str) -> Result<Value, &'static str> {
    if allowed.contains(&value) {
        Ok(value.into())
    } else {
        Err(error)
    }
}

/// Set one field, or remove it for `inherit`. Receiving is a mode or `batch:<minutes>`;
/// a talk limit is a positive hourly count or `unlimited`.
pub(crate) fn set(
    fields: &mut Map<String, Value>,
    key: &str,
    value: &str,
) -> Result<(), &'static str> {
    let value = value.trim();
    if value == "inherit" {
        fields.remove(key);
        return Ok(());
    }
    let parsed = match key {
        "state" => one_of(
            value,
            &["awake", "low", "focus", "sleep"],
            "State is inherit, awake, low, focus or sleep.",
        )?,
        "sending" => one_of(
            value,
            &["anyone", "leads", "paused"],
            "Sending is inherit, anyone, leads or paused.",
        )?,
        "routine" => one_of(value, &["run", "hold"], "Routine is inherit, run or hold.")?,
        "receiving" => match value.split_once(':') {
            Some(("batch", minutes)) => {
                let minutes = minutes
                    .trim()
                    .parse::<u64>()
                    .ok()
                    .filter(|minutes| (1..=1440).contains(minutes))
                    .ok_or("Batch minutes must be 1–1440.")?;
                json!({"mode": "batch", "intervalMs": minutes * 60_000})
            }
            None if value == "batch" => return Err("Batch minutes must be 1–1440."),
            None if ["auto", "direct", "urgent", "hold"].contains(&value) => {
                json!({"mode": value})
            }
            _ => {
                return Err("Receiving is inherit, auto, direct, batch:<minutes>, urgent or hold.");
            }
        },
        "talkLimit" if value == "unlimited" => Value::Null,
        "talkLimit" => value
            .parse::<u32>()
            .ok()
            .filter(|count| *count > 0)
            .ok_or("Talk limit must be positive, unlimited, or inherit.")?
            .into(),
        _ => return Err("Fields are state, receiving, sending, routine and talkLimit."),
    };
    fields.insert(key.into(), parsed);
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn typed_values_become_plan_fields_and_inherit_removes_one() {
        let mut fields = Map::new();
        set(&mut fields, "receiving", "batch:10").unwrap();
        set(&mut fields, "talkLimit", "12").unwrap();
        set(&mut fields, "state", "focus").unwrap();
        assert_eq!(
            Value::Object(fields.clone()),
            json!({"receiving":{"mode":"batch","intervalMs":600_000},"talkLimit":12,"state":"focus"})
        );
        set(&mut fields, "state", "inherit").unwrap();
        set(&mut fields, "talkLimit", "unlimited").unwrap();
        assert_eq!(
            Value::Object(fields),
            json!({"receiving":{"mode":"batch","intervalMs":600_000},"talkLimit":null})
        );
        for (key, value) in [
            ("receiving", "batch:0"),
            ("talkLimit", "0"),
            ("sending", "all"),
            ("priority", "1"),
        ] {
            assert!(set(&mut Map::new(), key, value).is_err(), "{key}={value}");
        }
    }
}
