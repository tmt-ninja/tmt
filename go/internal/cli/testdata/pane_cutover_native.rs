//! Private fixture entry for the native post-upgrade cutover.
use std::path::Path;

mod output {
    pub use tmt_core::names::command_word as shell_word;
}

#[path = "../../../../rust/crates/tmt-cli/src/native_upgrade_command/rename.rs"]
mod rename;

fn main() {
    assert!(std::env::var_os("TMUX_PANE").is_none());
    if let Ok(claim) = std::env::var("TMUX") {
        let socket = claim.rsplitn(3, ',').last().expect("private fixture claim");
        let path = Path::new(socket);
        let temp = std::env::temp_dir();
        assert_eq!(path.parent(), Some(temp.as_path()));
        assert_eq!(path.file_name().and_then(|name| name.to_str()), Some("s"));
    }
    for hint in rename::hints() {
        println!("{hint}");
    }
}
