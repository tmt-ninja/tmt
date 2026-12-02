//! A parent command typed alone (#7153): every command that has subcommands either runs its
//! own bare form or answers with clap's usage error, never a translation panic.
use super::*;

fn parents(command: &clap::Command, path: &mut Vec<String>, out: &mut Vec<Vec<String>>) {
    for child in command.get_subcommands() {
        path.push(child.get_name().to_owned());
        if child.has_subcommands() {
            out.push(path.clone());
            parents(child, path, out);
        }
        path.pop();
    }
}

#[test]
fn every_bare_parent_command_parses_or_returns_usage() {
    let mut all = Vec::new();
    parents(&crate::grammar::grammar(), &mut Vec::new(), &mut all);
    assert!(all.iter().any(|path| path == &["workspace"]), "{all:?}");
    let mut panicked = Vec::new();
    for path in &all {
        let argv: Vec<OsString> = path.iter().map(OsString::from).collect();
        match std::panic::catch_unwind(|| crate::parser::parse_core(&argv)) {
            Err(_) => panicked.push(path.join(" ")),
            Ok(Err(error)) => assert_eq!(
                error.code,
                "USAGE_ERROR",
                "tmt {}: {}",
                path.join(" "),
                error.message
            ),
            // A parent with its own bare form (`tmt config`, `tmt x`, ...) runs it.
            Ok(Ok(_)) => {}
        }
    }
    assert!(panicked.is_empty(), "bare parents panic: {panicked:?}");
}
