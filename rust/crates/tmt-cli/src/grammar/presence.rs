//! Identity bindings, live presence and pane-view command grammar.

use crate::grammar::{general, list_filter, operand, option, with_options};
use clap::{Arg, ArgAction, Command};

pub(in crate::grammar) fn list_command() -> Command {
    general(spec!(
        "ls",
        "List global identities, lifetime and live presence",
        [
            "List identities and whether they are live" => "tmt ls",
            "List the members of a room" => "tmt ls --room reviewers",
            "The same, as JSON" => "tmt ls --json",
        ]
    ))
    .alias("list")
    .arg(operand("target", false).conflicts_with("room"))
    .arg(option("room"))
    .arg(list_filter("saved", "Only saved identities").conflicts_with("temp"))
    .arg(list_filter("temp", "Only temporary identities"))
    .arg(list_filter("here", "Only agents in this tmux session"))
    .arg(list_filter("all", "Show offline identities one per row"))
    .arg(
        list_filter("detected", "Also show agent panes that have no identity")
            .conflicts_with_all(["room", "here"]),
    )
    .arg(
        Arg::new("host")
            .long("host")
            .value_name("HOST")
            .requires("detected")
            .help("Host the --detected scan observes; members are listed as usual"),
    )
    .arg(
        Arg::new("socket")
            .long("socket")
            .value_name("PATH")
            .requires("detected")
            .help("Exact host socket for the --detected scan; no directory search"),
    )
}

pub(in crate::grammar) fn add() -> Command {
    with_options(
        general(spec!(
            "add",
            "Bind an explicit pane; temporary unless saved",
            [
                "Bind a pane by its tmux id" => "tmt add %3 worker",
                "Keep the identity after the pane is gone" => "tmt add --save %3 worker",
            ]
        )),
        &["save"],
    )
    .arg(operand("pane-target", true))
    .arg(
        operand("name", false)
            .required_unless_present("identity")
            .conflicts_with("identity"),
    )
    .arg(option("identity").global(false).requires("expect"))
    .arg(
        Arg::new("expect")
            .long("expect")
            .value_name("DIGEST")
            .help("Require the exact discovery target digest before binding"),
    )
    .arg(
        Arg::new("socket")
            .long("socket")
            .value_name("PATH")
            .requires("expect")
            .help("Exact discovered host socket"),
    )
}

pub(in crate::grammar) fn name() -> Command {
    with_options(
        general(spec!(
            "name",
            "Bind this pane; temporary unless saved",
            [
                "Name this pane" => "tmt name worker",
                "Keep the identity after the pane is gone" => "tmt name --save worker",
            ]
        )),
        &["save"],
    )
    .visible_alias("this")
    .arg(operand("name", true))
}

pub(in crate::grammar) fn marked() -> Command {
    with_options(
        general(spec!(
            "marked",
            "Bind the pane explicitly marked in tmux; temporary unless saved",
            [
                "Bind the pane you marked in tmux" => "tmt marked worker",
            ]
        )),
        &["save"],
    )
    .arg(operand("name", true))
}

pub(in crate::grammar) fn remove() -> Command {
    with_options(
        general(spec!(
            "rm",
            "Retire identity and remove role/preamble; keep pane/exchanges (--force for saved)",
            [
                "Retire a temporary identity" => "tmt rm worker",
                "Retire a saved identity" => "tmt rm --force worker",
            ]
        )),
        &["force"],
    )
    .alias("remove")
    .arg(operand("name", true))
}

pub(in crate::grammar) fn stop() -> Command {
    with_options(
        general(spec!(
            "stop",
            "Stop an agent safely, keeping its identity, binding and session",
            details = "Stops only a private main agent process proven by PID and start under a verified pane, with a verified graceful quit on tmux and the built-in host when supported by the driver, then at most one TERM and one KILL if it keeps running. A shared, nested, pane-process or unverifiable agent refuses before any stop action. Resume it afterwards with tmt resume. A built-in-host member keeps its terminal after a plain stop, ready to relaunch there. --close then closes the pane only when its host says tmt opened it; a pane you created, or one whose origin is unknown, is left open and the command says so. tmt rm also closes a built-in member's kept terminal.",
            [
                "Stop an agent by name" => "tmt stop worker",
                "Stop an agent by its identity UUID" => "tmt stop 7f0c2f2e-2b1a-4c1e-9d2a-0a1b2c3d4e5f",
                "Stop an agent and close the pane tmt opened for it" => "tmt stop worker --close",
            ]
        )),
        &["close"],
    )
    .arg(operand("name", true))
}

pub(in crate::grammar) fn check() -> Command {
    with_options(
        general(spec!(
            "check",
            "Capture diagnostic pane output",
            details = "A check may hand off one retained checklist after Digest expires/is cleared or its held range is marked due, after verifying that exact live session is idle; --capture-only never does. Capture-only accepts a canonical UUIDv4; --expect-name pins it and refuses a renamed or retired identity before capture. Capture never proves a final response.",
            [
                "Show recent output from an agent's pane" => "tmt check worker",
                "Show the last 50 lines" => "tmt check worker 50",
                "Pin a capture to an identity and its expected name" => "tmt check 7f0c2f2e-2b1a-4c1e-9d2a-0a1b2c3d4e5f --capture-only --expect-name reviewer",
            ]
        )),
        &["lines", "capture-only", "expect-name"],
    )
    .visible_alias("read")
    .arg(operand("target", true))
    .arg(operand("capture-lines", false))
}

pub(in crate::grammar) fn focus() -> Command {
    general(spec!(
        "focus",
        "Show an identity by name or UUID, or a pane, in your client",
        details = "Pane focus changes what your client shows. A built-in member attaches to live output; Ctrl-\\ leaves it running, and the screen may stay blank until the program draws. For recurring message batching, see tmt digest --help and tmt digest skill (the optional Digest extension).",
        [
            "Show an agent's pane in your tmux client" => "tmt focus worker",
            "Name your client and the pane it shows" => "tmt focus --client",
            "Swap an agent beside this pane without moving focus" => "tmt focus worker --into left",
        ]
    ))
    .arg(operand("target", false).required_unless_present("client"))
    .arg(
        Arg::new("into")
            .long("into")
            .value_parser(["left", "right", "up", "down"])
            .conflicts_with("client")
            .help("Swap the target beside this pane in the given direction; keep focus"),
    )
    .arg(
        Arg::new("client")
            .long("client")
            .action(ArgAction::SetTrue)
            .conflicts_with("target")
            .help("Name your tmux client and the pane it shows; takes no target, switches nothing"),
    )
}

pub(in crate::grammar) fn whoami() -> Command {
    general(spec!(
        "whoami",
        "Show this pane's verified identity",
        [
            "Show this pane's identity" => "tmt whoami",
            "Include pending work" => "tmt whoami --context",
        ]
    ))
    .arg(
        Arg::new("context")
            .long("context")
            .action(ArgAction::SetTrue)
            .help("Read bounded identity and pending-work context without changing state"),
    )
}

pub(in crate::grammar) fn unbind() -> Command {
    general(spec!(
        "unbind",
        "Detach this pane; retire temporary identity",
        [
            "Detach this pane from its identity" => "tmt unbind",
        ]
    ))
}

pub(in crate::grammar) fn attach() -> Command {
    general(spec!(
        "attach",
        "Use a built-in-host member's terminal; Ctrl-\\ leaves it running",
        details = "Passes live output through unchanged. The screen may stay blank until the program draws.\nRequires an interactive terminal; TMT keeps no scrollback.",
        [
            "Attach to a member" => "tmt attach worker",
            "Detach the other viewers" => "tmt attach -d worker",
        ]
    ))
    .arg(operand("target", true).help("Identity name or UUID"))
    .arg(Arg::new("detach-others").short('d').action(ArgAction::SetTrue).help("Detach the other viewers before using the terminal"))
}

pub(in crate::grammar) fn discover() -> Command {
    general(spec!("discover","Observe bounded candidate panes without changing state",[
        "Inspect this host's candidate panes"=>"tmt discover --json",
        "Inspect an exact tmux socket"=>"tmt discover --host tmux --socket /tmp/agents.sock --json",
    ])).arg(Arg::new("host").long("host").value_name("HOST").help("Host to observe: tmux or an approved host driver"))
    .arg(Arg::new("socket").long("socket").value_name("PATH").help("Exact host socket; no directory search"))
}
