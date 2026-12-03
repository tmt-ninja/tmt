//! A member's extra terminals, read through the extension API.

use crate::grammar::{operand, storage};
use clap::Command;

pub(in crate::grammar) fn terminal() -> Command {
    storage(spec!(
        "terminal",
        "List and read a member's extra terminals",
        details = "Extra terminals are login shells a member or person opened under that member. Reading never types into them.",
        [
            "List a member's terminals" => "tmt terminal ls worker",
            "Read one terminal's screen" => "tmt terminal read tmt/terminal/term_0123456789abcdef0123456789abcdef",
        ]
    ))
    .subcommand_required(true)
    .subcommand(
        storage(spec!(
            "ls",
            "List a member's extra terminals, oldest first",
            [
                "List a member's terminals" => "tmt terminal ls worker",
                "The same, as JSON" => "tmt terminal ls worker --json",
            ]
        ))
        .alias("list")
        .arg(operand("member", true).help("Identity name or UUID")),
    )
    .subcommand(
        storage(spec!(
            "read",
            "Print an extra terminal's current screen as text",
            details = "Reads the visible screen without scrollback. It never resizes, types into or takes the terminal. For a member's own screen, use tmt check <name>.",
            [
                "Read a terminal's screen" => "tmt terminal read tmt/terminal/term_0123456789abcdef0123456789abcdef",
                "The same, as JSON" => "tmt terminal read term_0123456789abcdef0123456789abcdef --json",
            ]
        ))
        .arg(operand("terminal", true).help("tmt/terminal/<id> or the terminal id")),
    )
}
