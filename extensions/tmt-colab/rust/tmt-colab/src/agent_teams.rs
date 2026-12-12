//! The owner-local snapshot of each saved agent's teams (#7522): what agent-page sync last read
//! from Core's squad rooms (`squad-<team>`, `rooms.roster`) for the teams that have a Work page.
//! It is display data for My team, never signed, synced, published or shared, and it is replaced
//! whole by an atomic rename. A missing, unreadable or malformed file is no snapshot.
use crate::{Result, keyring::Layout};
use serde_json::{Value, json};
use std::collections::BTreeMap;
use tmt_extension_state::{Document, UpdateError};

const FILE: &str = "agent-teams.json";
/// The snapshot's byte bound: far more agents and teams than a space lists.
const LIMIT: u64 = 256 * 1024;
/// Teams one agent may be listed in.
const TEAMS: usize = 64;

/// Each agent ID's teams, in name order.
pub type Teams = BTreeMap<String, Vec<String>>;

fn document(layout: &Layout) -> Result<Document> {
    let state_root = layout
        .directory
        .parent()
        .ok_or(crate::keyring::StateFault::RootNotAbsolute)?;
    Ok(Document::new(
        state_root,
        &layout.directory.join(FILE),
        LIMIT,
        "tmt colab agents sync",
    )?)
}

/// The last snapshot; empty when there is none or it cannot be read.
pub fn read(layout: &Layout) -> Teams {
    document(layout)
        .ok()
        .and_then(|document| document.read().ok().flatten())
        .and_then(|bytes| parse(&bytes))
        .unwrap_or_default()
}

/// Replace the snapshot whole.
pub fn write(layout: &Layout, teams: &Teams) -> Result<()> {
    let bytes = serde_json::to_vec(&json!({"version": 1, "agents": teams}))?;
    document(layout)?
        .update(|_| Ok::<_, std::convert::Infallible>(bytes.clone()))
        .map_err(|error| match error {
            UpdateError::State(error) => error.into(),
            UpdateError::Change(never) => match never {},
        })
}

fn parse(bytes: &[u8]) -> Option<Teams> {
    let value: Value = serde_json::from_slice(bytes).ok()?;
    if value["version"] != 1 {
        return None;
    }
    let mut teams = Teams::new();
    for (agent, names) in value["agents"].as_object()? {
        tmt_colab_model::values::core_id(agent).ok()?;
        let names = names.as_array()?;
        if names.len() > TEAMS {
            return None;
        }
        let names = names
            .iter()
            .map(|name| {
                crate::page_state::valid_team(name).then(|| name.as_str().map(str::to_owned))?
            })
            .collect::<Option<Vec<_>>>()?;
        teams.insert(agent.clone(), names);
    }
    Some(teams)
}

#[cfg(test)]
mod tests {
    use super::*;
    const A: &str = "50000000-0000-4000-8000-0000000000a1";

    #[test]
    fn a_snapshot_reads_back_and_anything_malformed_is_none() {
        let root = std::env::temp_dir().join(format!("tmt-agent-teams-{}", std::process::id()));
        let layout = Layout::open(&root).unwrap();
        assert!(read(&layout).is_empty());
        let teams = Teams::from([(
            A.to_owned(),
            vec!["tmt-core".to_owned(), "tmt-gui".to_owned()],
        )]);
        write(&layout, &teams).unwrap();
        assert_eq!(read(&layout), teams);
        for broken in [
            json!({"version": 2, "agents": {}}),
            json!({"version": 1, "agents": {"not-a-uuid": ["tmt-gui"]}}),
            json!({"version": 1, "agents": {A: ["Not A Team"]}}),
            json!({"version": 1, "agents": {A: "tmt-gui"}}),
        ] {
            assert_eq!(parse(broken.to_string().as_bytes()), None, "{broken}");
        }
        std::fs::remove_dir_all(&root).unwrap();
    }
}
