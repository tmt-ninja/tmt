//! The only core access: fixed public API calls through the invoking executable.
use crate::Result;
use serde_json::{Value, json};
use std::{
    path::PathBuf,
    sync::atomic::AtomicBool,
    time::{Duration, Instant},
};
use tmt_invoke::Request;

pub fn data_root(stop: &AtomicBool) -> Result<PathBuf> {
    data_root_within(stop, Duration::from_secs(5))
}

/// [`data_root`] within `wait`: the lifecycle hook shares a short Core deadline.
pub fn data_root_within(stop: &AtomicBool, wait: Duration) -> Result<PathBuf> {
    let executable = tmt_invoke::invoking_tmt()?;
    let args = ["api".into()];
    let input = serde_json::to_vec(&json!({"version":1,"operation":"storage.root","input":{}}))?;
    let output = tmt_invoke::invoke(
        Request {
            program: &executable,
            args: &args,
            input: &input,
            deadline: Instant::now() + wait,
            max_stream_bytes: 64 * 1024,
            launch: Default::default(),
        },
        Some(stop),
    )?;
    if !output.status.success() {
        return Err(
            "Core storage.root is unavailable; use a core supporting that operation.".into(),
        );
    }
    root_from_reply(&output.stdout)
}

pub fn root_from_reply(bytes: &[u8]) -> Result<PathBuf> {
    let value: Value = serde_json::from_slice(bytes)?;
    let root = value["dataRoot"]
        .as_str()
        .filter(|s| !s.is_empty())
        .ok_or("Core storage.root did not report dataRoot.")?;
    let root = PathBuf::from(root);
    if !root.is_absolute() {
        return Err(crate::keyring::StateFault::RootNotAbsolute.into());
    }
    Ok(root)
}

/// One best-effort public caller snapshot: a display-only name and an optional
/// canonical ID for the creation preference. Neither grants identity or authority.
#[derive(Clone, Debug)]
pub struct CallerSnapshot {
    pub name: String,
    pub agent_id: Option<String>,
}
/// The display-only publisher label (#5882): the caller this process already observed, else one
/// lookup. Edit locks observe the caller themselves at each step; this label never decides one.
pub fn publisher_agent() -> Option<String> {
    let observed = OBSERVED.lock().ok().and_then(|value| value.clone());
    observed.or_else(caller_snapshot).map(|caller| caller.name)
}
static OBSERVED: std::sync::Mutex<Option<CallerSnapshot>> = std::sync::Mutex::new(None);
pub fn caller_snapshot() -> Option<CallerSnapshot> {
    let output = identity_reply(None)?;
    let caller = output
        .status
        .success()
        .then(|| caller_from_reply(&output.stdout))
        .flatten()?;
    if let Ok(mut observed) = OBSERVED.lock() {
        *observed = Some(caller.clone());
    }
    Some(caller)
}

/// A selected reference is descriptive, never publication authority. Only an explicit public
/// not-found reply establishes absence; timeouts and malformed replies stay unverified.
pub enum IdentityLookup {
    Found(CallerSnapshot),
    NotFound,
    Unavailable,
}
pub fn identity_lookup(selector: &str) -> IdentityLookup {
    let Some(output) = identity_reply(Some(selector)) else {
        return IdentityLookup::Unavailable;
    };
    if output.status.success() {
        return caller_from_reply(&output.stdout)
            .filter(|caller| caller.agent_id.is_some())
            .filter(|caller| {
                tmt_colab_model::values::core_id(selector).is_err()
                    || caller.agent_id.as_deref() == Some(selector)
            })
            .map(IdentityLookup::Found)
            .unwrap_or(IdentityLookup::Unavailable);
    }
    let value: Value = serde_json::from_slice(&output.stdout).unwrap_or(Value::Null);
    match value["error"]["code"].as_str() {
        Some("NAME_NOT_FOUND" | "IDENTITY_NOT_FOUND") => IdentityLookup::NotFound,
        _ => IdentityLookup::Unavailable,
    }
}
fn identity_reply(selector: Option<&str>) -> Option<tmt_invoke::Output> {
    let executable = tmt_invoke::invoking_tmt().ok()?;
    let mut args = vec!["identity".into(), "show".into(), "--json".into()];
    if let Some(selector) = selector {
        args.extend(["--".into(), selector.into()]);
    }
    tmt_invoke::invoke(
        Request {
            program: &executable,
            args: &args,
            input: &[],
            deadline: Instant::now() + Duration::from_secs(1),
            max_stream_bytes: 64 * 1024,
            launch: Default::default(),
        },
        None,
    )
    .ok()
}
fn caller_from_reply(bytes: &[u8]) -> Option<CallerSnapshot> {
    let value: Value = serde_json::from_slice(bytes).ok()?;
    let name = value.get("identity")?.get("name")?.as_str()?;
    crate::decoder::valid_publisher_agent(name).then(|| CallerSnapshot {
        name: name.to_owned(),
        agent_id: value["identity"]["id"]
            .as_str()
            .filter(|id| tmt_colab_model::values::core_id(id).is_ok())
            .map(str::to_owned),
    })
}

/// One optional public batch lookup for registered references. Failed or incomplete discovery is
/// unverified, not a not-found result; it cannot by itself refuse a source write.
pub fn reference_names(ids: &[String]) -> Option<crate::question_registry::Identities> {
    if ids.is_empty()
        || ids.len() > 256
        || ids
            .iter()
            .any(|id| tmt_colab_model::values::core_id(id).is_err())
    {
        return None;
    }
    let executable = tmt_invoke::invoking_tmt().ok()?;
    let input = serde_json::to_vec(
        &json!({"version":1,"operation":"references.resolve","input":{"identityIds":ids}}),
    )
    .ok()?;
    let output = tmt_invoke::invoke(
        Request {
            program: &executable,
            args: &["api".into()],
            input: &input,
            deadline: Instant::now() + Duration::from_secs(1),
            max_stream_bytes: 64 * 1024,
            launch: Default::default(),
        },
        None,
    )
    .ok()?;
    if !output.status.success() {
        return None;
    }
    references_from_reply(&output.stdout, ids)
}

fn references_from_reply(
    bytes: &[u8],
    ids: &[String],
) -> Option<crate::question_registry::Identities> {
    let value: Value = serde_json::from_slice(bytes).ok()?;
    let rows = value["identities"].as_array()?;
    if rows.len() != ids.len() {
        return None;
    }
    let mut known = crate::question_registry::Identities::new();
    for (row, id) in rows.iter().zip(ids) {
        if row["id"].as_str()? != id {
            return None;
        }
        let name = if row["found"].as_bool()? {
            let name = row["name"].as_str()?;
            if !crate::decoder::valid_publisher_agent(name) {
                return None;
            }
            Some(name.to_owned())
        } else {
            None
        };
        if known.insert(id.clone(), name).is_some() {
            return None;
        }
    }
    Some(known)
}
#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn reference_lookup_distinguishes_not_found_from_incomplete_or_invalid_observation() {
        let id = "50000000-0000-1000-8000-000000000001".to_owned();
        let ids = vec![id.clone()];
        let found =
            serde_json::to_vec(&json!({"identities":[{"id":id,"found":true,"name":"agent"}]}))
                .unwrap();
        assert_eq!(
            references_from_reply(&found, &ids).unwrap()[&id].as_deref(),
            Some("agent")
        );
        let missing = serde_json::to_vec(&json!({"identities":[{"id":id,"found":false}]})).unwrap();
        assert_eq!(references_from_reply(&missing, &ids).unwrap()[&id], None);
        for reply in [
            b"{}".as_slice(),
            br#"{"identities":[]}"#,
            br#"{"identities":[{"id":"wrong","found":false}]}"#,
        ] {
            assert!(references_from_reply(reply, &ids).is_none());
        }
    }
    fn publisher_from_reply(bytes: &[u8]) -> Option<String> {
        caller_from_reply(bytes).map(|caller| caller.name)
    }
    #[test]
    fn caller_snapshot_keeps_the_canonical_id_separate_from_its_display_name() {
        let valid = caller_from_reply(
            br#"{"identity":{"name":"renamed-agent","id":"50000000-0000-1000-8000-000000000001"}}"#,
        )
        .unwrap();
        assert_eq!(valid.name, "renamed-agent");
        assert_eq!(
            valid.agent_id.as_deref(),
            Some("50000000-0000-1000-8000-000000000001")
        );
        for id in [
            "",
            "not-an-id",
            "00000000-0000-0000-0000-000000000000",
            "ABCDEF00-0000-1000-8000-000000000001",
        ] {
            let caller = caller_from_reply(
                &serde_json::to_vec(&json!({"identity":{"name":"display","id":id}})).unwrap(),
            )
            .unwrap();
            assert_eq!(caller.name, "display");
            assert_eq!(caller.agent_id, None);
        }
    }
    #[test]
    fn publisher_reply_is_optional_and_bounded() {
        assert_eq!(
            publisher_from_reply(br#"{"identity":{"name":"publisher"}}"#),
            Some("publisher".into())
        );
        for reply in [
            b"{}".as_slice(),
            br#"{"error":{"code":"IDENTITY_REQUIRED"}}"#,
            br#"{"identity":{"name":null}}"#,
            br#"{"identity":{"name":""}}"#,
            br#"{"identity":{"name":"bad\nname"}}"#,
            b"not json",
        ] {
            assert_eq!(publisher_from_reply(reply), None);
        }
        assert_eq!(
            publisher_from_reply(
                &serde_json::to_vec(&json!({"identity":{"name":"x".repeat(129)}})).unwrap()
            ),
            None
        );
    }
}

/// One bounded public presence snapshot, containing only observed IDs. The lock owner
/// distinguishes local retirement from foreign absence. Failed reads clear nothing.
pub fn lock_presence(
    ids: &[String],
) -> crate::Result<std::collections::BTreeMap<String, crate::edit_lock::LockHolderState>> {
    if ids
        .iter()
        .any(|id| tmt_colab_model::values::core_id(id).is_err())
    {
        return Err("Invalid lock holder identity.".into());
    }
    if ids.is_empty() {
        return Ok(Default::default());
    }
    let executable = tmt_invoke::invoking_tmt()?;
    let output = tmt_invoke::invoke(
        Request {
            program: &executable,
            args: &["ls".into(), "--json".into()],
            input: &[],
            deadline: Instant::now() + Duration::from_secs(5),
            max_stream_bytes: 4 * 1024 * 1024,
            launch: Default::default(),
        },
        None,
    )?;
    if !output.status.success() {
        return Err(
            "Could not observe lock holders. Reconnect and retry; no lock was cleared.".into(),
        );
    }
    lock_presence_from_reply(&output.stdout, ids)
        .ok_or_else(|| "Could not verify lock-holder presence; no lock was cleared.".into())
}
/// A saved agent, as agent-page sync reads it from Core (#7522).
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct SavedAgent {
    pub id: String,
    pub name: String,
}

/// Every saved, unretired identity except the configured person, from the public `ls --json`
/// rows and `user.person` (#7522). Only `id`, `name`, `lifetime` and `retired` are read. Any
/// failed, slow, oversized or malformed read is an error: the caller skips that sync, and never
/// takes a missing list as agents that are gone.
pub fn saved_agents() -> Result<Vec<SavedAgent>> {
    let executable = tmt_invoke::invoking_tmt()?;
    let output = tmt_invoke::invoke(
        Request {
            program: &executable,
            args: &["ls".into(), "--json".into()],
            input: &[],
            deadline: Instant::now() + Duration::from_secs(5),
            max_stream_bytes: 4 * 1024 * 1024,
            launch: Default::default(),
        },
        None,
    )?;
    if !output.status.success() {
        return Err("Core could not list identities; no agent page changed.".into());
    }
    let person = api("user.person", json!({}))?;
    saved_agents_from_reply(&output.stdout, &person).ok_or_else(|| {
        "Core listed identities in an unexpected shape; no agent page changed.".into()
    })
}
fn saved_agents_from_reply(bytes: &[u8], person: &Value) -> Option<Vec<SavedAgent>> {
    let value: Value = serde_json::from_slice(bytes).ok()?;
    let person = match &person["person"] {
        Value::Null => None,
        found => Some(found["identityId"].as_str()?),
    };
    let mut agents = Vec::new();
    for row in value["identities"].as_array()? {
        let id = row["id"].as_str()?;
        let name = row["name"].as_str()?;
        tmt_colab_model::values::core_id(id).ok()?;
        let retired = match row.get("retired") {
            None | Some(Value::Null) => false,
            Some(retired) => retired.as_bool()?,
        };
        if row["lifetime"].as_str()? != "saved" || retired || person == Some(id) {
            continue;
        }
        if !crate::decoder::valid_publisher_agent(name)
            || agents.iter().any(|a: &SavedAgent| a.id == id)
        {
            return None;
        }
        agents.push(SavedAgent {
            id: id.to_owned(),
            name: name.to_owned(),
        });
    }
    Some(agents)
}

/// The member identity IDs of the room named `room` (#7522), or `None` when Core has no such
/// active room or the name is shared. Any other failure is an error.
pub fn room_members(room: &str) -> Result<Option<Vec<String>>> {
    match api("rooms.roster", json!({"room": room})) {
        Ok(reply) => reply["members"]
            .as_array()
            .and_then(|members| {
                members
                    .iter()
                    .map(|member| {
                        let id = member["id"].as_str()?;
                        tmt_colab_model::values::core_id(id).ok()?;
                        Some(id.to_owned())
                    })
                    .collect::<Option<Vec<_>>>()
            })
            .map(Some)
            .ok_or_else(|| "Core read a room roster in an unexpected shape.".into()),
        Err(error)
            if matches!(
                error.code.as_deref(),
                Some("ROOM_NOT_FOUND" | "ROOM_AMBIGUOUS")
            ) =>
        {
            Ok(None)
        }
        Err(error) => Err(error.into()),
    }
}

/// A failed public API call, with Core's error code when it gave one.
#[derive(Debug)]
pub struct ApiError {
    pub code: Option<String>,
    operation: &'static str,
}
impl std::fmt::Display for ApiError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(f, "Core {} is unavailable", self.operation)?;
        match &self.code {
            Some(code) => write!(f, " ({code})."),
            None => f.write_str("."),
        }
    }
}
impl std::error::Error for ApiError {}

/// One bounded `tmt api` call: two seconds and 1 MiB, a JSON object reply.
fn api(operation: &'static str, input: Value) -> std::result::Result<Value, ApiError> {
    let failed = |code: Option<String>| ApiError { code, operation };
    let executable = tmt_invoke::invoking_tmt().map_err(|_| failed(None))?;
    let request = serde_json::to_vec(&json!({"version":1,"operation":operation,"input":input}))
        .map_err(|_| failed(None))?;
    let output = tmt_invoke::invoke(
        Request {
            program: &executable,
            args: &["api".into()],
            input: &request,
            deadline: Instant::now() + Duration::from_secs(2),
            max_stream_bytes: 1024 * 1024,
            launch: Default::default(),
        },
        None,
    )
    .map_err(|_| failed(None))?;
    let value: Value = serde_json::from_slice(&output.stdout).map_err(|_| failed(None))?;
    if !output.status.success() || value.get("error").is_some() {
        return Err(failed(value["error"]["code"].as_str().map(str::to_owned)));
    }
    value
        .is_object()
        .then_some(value)
        .ok_or_else(|| failed(None))
}

fn lock_presence_from_reply(
    bytes: &[u8],
    ids: &[String],
) -> Option<std::collections::BTreeMap<String, crate::edit_lock::LockHolderState>> {
    use crate::edit_lock::LockHolderState;
    let value: Value = serde_json::from_slice(bytes).ok()?;
    let rows = value["identities"].as_array()?;
    let mut found = std::collections::BTreeMap::new();
    for row in rows {
        let id = row["id"].as_str()?;
        tmt_colab_model::values::core_id(id).ok()?;
        let presence = match row["presence"].as_str()? {
            "active"
                if row
                    .pointer("/session/activity/state")
                    .and_then(Value::as_str)
                    == Some("ended") =>
            {
                LockHolderState::Ended
            }
            "active" => LockHolderState::Active,
            "offline" => LockHolderState::Offline,
            "unknown" => LockHolderState::Unknown,
            _ => return None,
        };
        if found.insert(id.to_owned(), presence).is_some() {
            return None;
        }
    }
    // Absence is meaningful for a local-writer lock only after the whole snapshot is valid.
    found.retain(|id, _| ids.iter().any(|wanted| wanted == id));
    Some(found)
}

#[cfg(test)]
mod edit_lock_tests {
    use super::*;
    use crate::edit_lock::LockHolderState;
    const ID: &str = "50000000-0000-7000-8000-000000000001";
    #[test]
    fn public_presence_preserves_absence_and_distinguishes_ended() {
        let ids = vec![ID.to_owned()];
        assert!(
            lock_presence_from_reply(br#"{"identities":[]}"#, &ids)
                .unwrap()
                .is_empty()
        );
        for (presence, activity, expected) in [
            ("active", "idle", LockHolderState::Active),
            ("active", "ended", LockHolderState::Ended),
            ("offline", "unknown", LockHolderState::Offline),
            ("unknown", "unknown", LockHolderState::Unknown),
        ] {
            let bytes=serde_json::to_vec(&json!({"identities":[{"id":ID,"presence":presence,"session":{"activity":{"state":activity}}}]})).unwrap();
            assert_eq!(
                lock_presence_from_reply(&bytes, &ids).unwrap()[ID],
                expected
            );
        }
        for reply in [
            br#"{}"#.as_slice(),
            br#"{"identities":[{"id":"50000000-0000-7000-8000-000000000001"}]}"#,
            br#"{"identities":[{"id":"50000000-0000-7000-8000-000000000001","presence":"guess"}]}"#,
            br#"{"identities":[{"id":"invalid","presence":"active"}]}"#,
            br#"{"identities":[{"id":"50000000-0000-7000-8000-000000000002","presence":"guess"}]}"#,
            br#"{"identities":[{"id":"50000000-0000-7000-8000-000000000002","presence":"active"},{"id":"50000000-0000-7000-8000-000000000002","presence":"active"}]}"#,
        ] {
            assert!(lock_presence_from_reply(reply, &ids).is_none());
        }
    }
}

#[cfg(test)]
mod agent_tests {
    use super::*;
    const A: &str = "50000000-0000-4000-8000-00000000000a";
    const B: &str = "50000000-0000-4000-8000-00000000000b";
    const T: &str = "50000000-0000-4000-8000-00000000000c";
    const P: &str = "50000000-0000-4000-8000-00000000000d";
    const R: &str = "50000000-0000-4000-8000-00000000000e";
    fn rows(rows: Value) -> Vec<u8> {
        serde_json::to_vec(&json!({ "identities": rows })).unwrap()
    }

    #[test]
    fn saved_agents_are_the_saved_unretired_identities_but_the_person() {
        let listed = rows(json!([
            {"id": A, "name": "builder", "lifetime": "saved", "presence": "active"},
            {"id": T, "name": "scratch", "lifetime": "temporary"},
            {"id": P, "name": "ben", "lifetime": "saved"},
            {"id": R, "name": "gone", "lifetime": "saved", "retired": true},
            {"id": B, "name": "reviewer", "lifetime": "saved", "retired": false},
        ]));
        let person = json!({"person": {"identityId": P, "name": "ben"}});
        let names =
            |agents: Vec<SavedAgent>| agents.into_iter().map(|a| a.name).collect::<Vec<_>>();
        assert_eq!(
            names(saved_agents_from_reply(&listed, &person).unwrap()),
            ["builder", "reviewer"]
        );
        // With no configured person, every saved identity is an agent.
        assert_eq!(
            names(saved_agents_from_reply(&listed, &json!({"person": null})).unwrap()),
            ["builder", "ben", "reviewer"]
        );
    }

    #[test]
    fn a_malformed_listing_is_no_listing_rather_than_fewer_agents() {
        let person = json!({"person": null});
        for broken in [
            json!([{"id": "not-a-uuid", "name": "builder", "lifetime": "saved"}]),
            json!([{"id": A, "name": "builder"}]),
            json!([{"id": A, "name": "builder", "lifetime": "saved", "retired": "yes"}]),
            json!([{"id": A, "name": "", "lifetime": "saved"}]),
            json!([
                {"id": A, "name": "builder", "lifetime": "saved"},
                {"id": A, "name": "builder", "lifetime": "saved"}
            ]),
        ] {
            assert_eq!(saved_agents_from_reply(&rows(broken), &person), None);
        }
        assert_eq!(saved_agents_from_reply(b"{}", &person), None);
        assert_eq!(
            saved_agents_from_reply(&rows(json!([])), &json!({"person": {"name": "ben"}})),
            None
        );
    }
}
