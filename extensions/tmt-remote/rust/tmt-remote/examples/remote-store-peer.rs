//! Test-only process peer for the Go/Rust Remote store reopen pair.
use ed25519_dalek::{Signer, SigningKey};
use serde_json::json;
use std::{env, error::Error, fs, path::PathBuf};
use tmt_remote::{
    crypto,
    state::Layout,
    store::{Grant, Store},
};

const MARKER: &str = "private-remote-store-pair";
const CLIENT: &str = "11111111-1111-4111-8111-111111111111";
const PORT: u16 = 8765;
const CHALLENGE: &[u8] = b"Remote store parity";

fn main() -> Result<(), Box<dyn Error>> {
    let dir = env::current_dir()?;
    let action = env::var("TMT_REMOTE_STORE_PEER_ACTION")?;
    if env::var_os("TMPDIR").map(PathBuf::from).as_ref() != Some(&dir)
        || fs::read(dir.join(MARKER))? != MARKER.as_bytes()
        || !matches!(action.as_str(), "create" | "reopen")
    {
        return Err("Remote peer requires a private marked fixture directory".into());
    }
    let root = dir.join("data");
    let serving = if action == "create" {
        Layout::open(&root)?.serve_lock()?
    } else {
        let layout = Layout::existing(&root)?.ok_or("missing fixture store directory")?;
        let serving = layout
            .existing_serve_lock()?
            .ok_or("missing fixture serving lease")?;
        if Store::stopped_port(&serving)? != Some(PORT) {
            return Err("stopped port differs from the fixture port".into());
        }
        serving
    };
    let mut store = Store::open(&serving)?;
    let key = SigningKey::from_bytes(&[42; 32]);
    let expected = Grant {
        client_id: CLIENT.to_owned(),
        public_key: key.verifying_key().to_bytes(),
        kind: "browser".into(),
        origin: "http://127.0.0.1:8765".into(),
        name: "Browser".into(),
        agents: "all".into(),
        scopes: vec!["status.read".into()],
        mode: "direct".into(),
        issued_at_ms: 1_700_000_000_000,
        expires_at_ms: None,
        revision: 1,
        disabled: false,
    };
    if action == "create" {
        store.remember_port(PORT)?;
        store.insert_grant(&expected)?;
    }
    let machine = store.machine()?;
    let grant = store.grant(CLIENT)?.ok_or("missing fixture grant")?;
    let port = store.remembered_port()?.ok_or("missing fixture port")?;
    if grant != expected || port != PORT {
        return Err("persisted grant or port differs from the fixture".into());
    }
    let members = store.members()?;
    let member = members
        .iter()
        .find(|member| member.remote_id == machine.id && member.member_id == CLIENT)
        .ok_or("missing fixture member")?;
    let signature = key.sign(CHALLENGE).to_bytes();
    let public_key: String = grant
        .public_key
        .iter()
        .map(|b| format!("{b:02x}"))
        .collect();
    fs::write(
        dir.join("peer-result.json"),
        serde_json::to_vec(&json!({
            "machine": machine.id, "path": machine.route_prefix, "port": port,
            "client": grant.client_id, "key": public_key, "name": grant.name, "origin": grant.origin,
            "agents": grant.agents, "scopes": grant.scopes, "mode": grant.mode,
            "issuedAtMs": grant.issued_at_ms, "revision": grant.revision,
            "member": member.member_id, "role": member.role,
            "signatureOk": crypto::verify_signature(&grant.public_key, CHALLENGE, &signature).is_ok(),
        }))?,
    )?;
    Ok(())
}
