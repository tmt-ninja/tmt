//! Read-only oracle for the native retired tmux option proof.
use std::{
    path::Path,
    time::{Duration, Instant},
};
use tmt_adapters::{process::UnixCommandRunner, tmux::Tmux};
use tmt_core::{
    binding::{Binding, BindingEntry},
    endpoint::ServerEvidence,
    host::HostKind,
    identity::{Identity, Lifetime},
};

fn main() {
    let [
        socket,
        server_id,
        server_pid,
        server_start_time,
        pane_id,
        pane_pid,
        pane_start,
        identity_id,
        binding_id,
    ]: [String; 9] = std::env::args()
        .skip(1)
        .collect::<Vec<_>>()
        .try_into()
        .expect("private proof coordinates");
    let socket_path = Path::new(&socket);
    assert_eq!(socket_path.parent(), Some(std::env::temp_dir().as_path()));
    assert_eq!(
        socket_path.file_name().and_then(|entry| entry.to_str()),
        Some("s")
    );
    assert!(std::env::var_os("TMUX").is_none() && std::env::var_os("TMUX_PANE").is_none());
    let entry = BindingEntry {
        identity: Identity {
            id: identity_id.clone(),
            name: "Worker".into(),
            canonical_name: "worker".into(),
            lifetime: Lifetime::Saved,
            created_at: String::new(),
            updated_at: String::new(),
        },
        binding: Some(Binding {
            id: binding_id,
            identity_id,
            server: ServerEvidence {
                host: HostKind::Tmux,
                server_id,
                socket_path: socket,
                server_pid: server_pid.parse().unwrap(),
                server_start_time,
            },
            pane_id,
            pane_pid: pane_pid.parse().unwrap(),
            pane_incarnation: (!pane_start.is_empty()).then_some(pane_start),
            session: Default::default(),
        }),
    };
    let result = Tmux::new(UnixCommandRunner)
        .prepare_option_rename(&entry, Instant::now() + Duration::from_secs(3));
    println!(
        "{}",
        match result {
            Ok(None) => "skipped",
            Ok(Some(_)) => "proved",
            Err(_) => "refused",
        }
    );
}
