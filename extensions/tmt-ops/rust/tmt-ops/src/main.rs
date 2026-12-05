//! `tmt ops`: an optional extension reached through TMT's
//! external command dispatch. Core owns authoritative state; disposable
//! extension caches hold derived values and observed ages.

mod action;
mod attention;
mod back;
mod board;
mod cache;
pub mod checklist;
mod checklist_command;
mod config;
mod consent;
mod core;
pub(crate) mod cron_clock;
mod cron_command;
pub mod cron_service;
mod digest;
mod digest_command;
mod digest_owner;
mod display_rows;
mod effects;
mod filter;
mod hook_protocol;
mod hotkeys;
mod id;
mod idle_alert;
mod labels;
mod launch;
mod layout;
mod limits_command;
mod links;
mod look;
mod management;
mod me;
mod member_actions;
mod membership;
mod observe;
mod paths;
mod plan_fields;
mod playbook;
mod provider;
mod reminder;
mod requests;
mod rows;
mod runner;
mod send;
mod settings;
mod source;
mod specs;
mod split;
mod squad;
mod staleness;
mod status;
mod tab_view;
mod tabs;
mod template;
#[cfg(test)]
mod test_support;
mod theme;
mod view;

use crate::{
    config::Config, consent::Consent, core::Core, core::SquadError, membership::Outcome,
    squad::Squad,
};
use clap::{Arg, ArgAction, ArgMatches, Command, error::ErrorKind};
use serde_json::{Value, json};
use std::{
    ffi::OsString,
    io::{self, Write},
    process::ExitCode,
};
use tmt_cli_style::{CliOutput, Interaction, Mode, Render, RenderFailure, Route};
use tmt_cli_style::{
    Terminal, Token,
    list::Section,
    message,
    table::{Cell, Column, Table},
    value,
};

const SKILL: &str = include_str!("../../../skills/tmt-ops/SKILL.md");
/// The skill's on-demand references, printed by name; the entry point indexes each one.
const SKILL_REFERENCES: &[(&str, &str)] = &[
    (
        "views",
        include_str!("../../../skills/tmt-ops/references/views.md"),
    ),
    (
        "layout",
        include_str!("../../../skills/tmt-ops/references/layout.md"),
    ),
    (
        "appearance",
        include_str!("../../../skills/tmt-ops/references/appearance.md"),
    ),
    (
        "snapshots",
        include_str!("../../../skills/tmt-ops/references/snapshots.md"),
    ),
    (
        "activity",
        include_str!("../../../skills/tmt-ops/references/activity.md"),
    ),
    (
        "cron",
        include_str!("../../../skills/tmt-ops/references/cron.md"),
    ),
    (
        "checklists",
        include_str!("../../../skills/tmt-ops/references/checklists.md"),
    ),
    (
        "conversations",
        include_str!("../../../skills/tmt-ops/references/conversations.md"),
    ),
    (
        "keys",
        include_str!("../../../skills/tmt-ops/references/keys.md"),
    ),
    (
        "idle-alerts",
        include_str!("../../../skills/tmt-ops/references/idle-alerts.md"),
    ),
    (
        "configuration",
        include_str!("../../../skills/tmt-ops/references/configuration.md"),
    ),
    (
        "markup",
        include_str!("../../../skills/tmt-ops/references/markup.md"),
    ),
];

fn squad_option() -> Arg {
    Arg::new("squad")
        .long("squad")
        .value_name("NAME")
        .help("Select a squad; optional when exactly one exists")
}

/// The name is fixed, never argv[0]: `tmt-ops` prints
/// byte-identical help, errors and completion.
fn grammar() -> Command {
    let operand = |name: &'static str, help: &'static str| Arg::new(name).required(true).help(help);
    let build = tmt_cli_style::command;
    let squad = build(specs::SQUAD).alias("sq")
        .bin_name("tmt ops squad")
        .subcommand(
            build(specs::INIT)
                .arg(operand(
                    "name",
                    "Squad name: [a-z][a-z0-9-], up to 24 characters",
                ))
                .arg(
                    Arg::new("me")
                        .long("me")
                        .value_name("NAME")
                        .help("Also set your name (same as tmt ops squad me <name>)"),
                ),
        )
        .subcommand(
            build(specs::ME)
                .arg(Arg::new("name").help("Your name: the identity that is you")),
        )
        .subcommand(
            build(specs::LEAD)
                .arg(Arg::new("name").help("Saved identity to lead").required_unless_present("none"))
                .arg(Arg::new("none").long("none").action(ArgAction::SetTrue)
                    .conflicts_with("name").help("Clear leadership; former leads remain members"))
                .arg(Arg::new("yes").long("yes").action(ArgAction::SetTrue)
                    .help("Approve the displayed replacement of Core's global leads"))
                .arg(squad_option()),
        )
        .subcommand(
            build(specs::ADD)
                .arg(operand("names", "Identities to add").num_args(1..))
                .arg(squad_option()),
        )
        .subcommand(
            build(specs::REMOVE).alias("remove")
                .arg(operand("name", "Member to remove"))
                .arg(squad_option()),
        )
        .subcommand(
            build(specs::DELETE_SQUAD)
                .arg(operand("name", "Squad to delete"))
                .arg(Arg::new("print").long("print").action(ArgAction::SetTrue)
                    .conflicts_with("yes").help("Print the deletion plan without applying it"))
                .arg(Arg::new("yes").long("yes").action(ArgAction::SetTrue)
                    .help("Approve moving the agents and deleting the squad")),
        )
        .subcommand(
            build(specs::RENAME)
                .arg(operand("old", "Current squad name"))
                .arg(operand("new", "New squad name"))
                .arg(Arg::new("room-id").long("room-id").required_if_eq("repair", "true").help("Exact room UUID for the retained repair"))
                .arg(Arg::new("repair").long("repair").action(ArgAction::SetTrue).requires("room-id").help("Repair the retained Ops step without repeating a confirmed room rename")),
        )
        .subcommand(
            build(specs::SET)
                .arg(operand("member", "Member to update"))
                .arg(operand("fields", "field=value pairs").num_args(1..))
                .arg(squad_option()),
        )
        .subcommand(
            build(specs::LS)
                .alias("status").alias("list")
                .arg(squad_option())
                .arg(Arg::new("tab").long("tab").value_name("NAME")
                    .conflicts_with_all(["squad", "refresh-fields"])
                    .help("List the same rows as a built-in or configured board tab"))
                .arg(
                    Arg::new("refresh-fields")
                        .long("refresh-fields")
                        .action(ArgAction::SetTrue)
                        .help("Run field providers that are due before listing"),
                ),
        )
        .subcommand(
            build(specs::JUMP)
                .arg(
                    operand("member", "Member or lead to show")
                        .required(false)
                        .required_unless_present("lead")
                        .conflicts_with("lead"),
                )
                .arg(
                    Arg::new("lead")
                        .long("lead")
                        .action(ArgAction::SetTrue)
                        .help("Show the squad's lead: your own squad's, without --squad"),
                )
                .arg(squad_option()),
        )
        .subcommand(
            build(specs::BACK),
        )
        .subcommand(
            build(specs::OPEN)
                .arg(operand("member", "Member or lead"))
                .arg(
                    Arg::new("link")
                        .long("link")
                        .value_name("FIELD")
                        .help("The field holding the link"),
                )
                .arg(squad_option()),
        )
        .subcommand(
            build(specs::COPY)
                .arg(operand("member", "Member or lead"))
                .arg(
                    Arg::new("format")
                        .long("format")
                        .value_name("TEMPLATE")
                        .allow_hyphen_values(true)
                        .help("Text with {field} placeholders [default: \"{name}: {task} ({state})\"]"),
                )
                .arg(squad_option()),
        )
        .subcommand(layout::grammar())
        .subcommand(settings::grammar())
        .subcommand(theme::grammar())
        .subcommand(view::grammar())
        .subcommand(cron_command::grammar())
        .subcommand(digest_command::grammar())
        .subcommand(checklist_command::grammar());
    build(specs::ROOT)
        .bin_name("tmt ops")
        .version(env!("CARGO_PKG_VERSION"))
        .arg(tmt_cli_style::version_arg(ArgAction::Version))
        .arg(Arg::new("json").long("json").global(true)
            .action(ArgAction::SetTrue).help("Output one JSON document"))
        .subcommand(squad)
        .subcommand(
            build(specs::UI)
                .arg(Arg::new("squad").long("squad").value_name("NAME")
                    .action(ArgAction::Append)
                    .help("Show only this squad for this session; repeat for several squads; Esc clears"))
                .arg(Arg::new("view").long("view").value_name("NAME")
                    .value_parser(board::ViewLayer::parse).default_value("default")
                    .help("Retain this board's view in a named layer (1–32 lowercase letters, digits or hyphens)"))
                .arg(Arg::new("tab").long("tab").value_name("agents|activity")
                    .value_parser(config::StartupTab::flag)
                    .help("Open this tab (also 1–2; overview opens Agents), overriding the startup preference and retained tab"))
                .arg(Arg::new("reset-view").long("reset-view").action(ArgAction::SetTrue)
                    .help("Clear the selected view layer before opening the board (terminal required)"))
                .arg(Arg::new("tabs").long("tabs").value_name("NAMES")
                    .help("Retired squad-tab selector; use Hide squad or repeatable --squad"))
                .arg(
                    Arg::new("popup")
                        .long("popup")
                        .action(ArgAction::SetTrue)
                        .help("Close after a successful jump (for a tmux popup)"),
                )
                .arg(
                    Arg::new("reload-all")
                        .long("reload-all")
                        .action(ArgAction::SetTrue)
                        .conflicts_with_all(["squad", "tabs", "popup", "view", "reset-view", "tab"])
                        .help("Reload every open board in place once it is idle, keeping its tab and place"),
                ),
        )
        .subcommand(
            build(specs::HOTKEYS)
                .subcommand_required(true)
                .subcommand(
                    build(specs::HOTKEYS_INSTALL)
                        .arg(
                            Arg::new("print")
                                .long("print")
                                .action(ArgAction::SetTrue)
                                .help("Print the bindings and the line; change nothing"),
                        )
                        .arg(
                            Arg::new("yes")
                                .long("yes")
                                .action(ArgAction::SetTrue)
                                .help("Consent without a prompt"),
                        )
                        .arg(
                            Arg::new("config")
                                .long("config")
                                .value_name("PATH")
                                .help("The tmux configuration to inspect (absolute path)"),
                        ),
                )
                .subcommand(
                    build(specs::HOTKEYS_REMOVE).alias("remove")
                        .arg(
                            Arg::new("yes")
                                .long("yes")
                                .action(ArgAction::SetTrue)
                                .help("Consent without a prompt"),
                        ),
                )
                .subcommand(build(specs::HOTKEYS_SHOW))
                .subcommand(
                    build(specs::HOTKEYS_INVOKE).arg(
                        Arg::new("slot").required(true)
                            .value_parser(["return", "popup", "pane", "lead"])
                            .help("The named key in the current driver's settings"),
                    ),
                ),
        )
        .subcommand(playbook::grammar())
        .subcommand(build(specs::LIMITS))
        .subcommand(
            build(specs::SKILL)
                .subcommand_required(true)
                .subcommand(
                    build(specs::SKILL_SHOW).arg(
                        Arg::new("reference")
                            .value_name("name")
                            .value_parser(clap::builder::PossibleValuesParser::new(
                                SKILL_REFERENCES.iter().map(|(name, _)| *name),
                            ))
                            .help("Print one reference instead of the entry point"),
                    ),
                ),
        )
        .subcommand(
            Command::new("__complete").hide(true).arg(
                Arg::new("words")
                    .num_args(0..)
                    .trailing_var_arg(true)
                    .allow_hyphen_values(true),
            ),
        )
}

/// What the command line asks for.
enum Request {
    /// `tmt ops help [command...]`: print that command's help.
    Help(Box<Command>),
    Run(ArgMatches),
}

/// Preserve the squad node's `help <command>` route after nesting it under Ops.
fn root_help_words(mut words: Vec<String>) -> Vec<String> {
    if words.len() >= 2 && matches!(words[0].as_str(), "squad" | "sq") && words[1] == "help" {
        words.swap(0, 1);
    }
    words
}

/// `help <command>` resolves through the shared route, so it prints what
/// `<command> -h` prints; everything else, `-h` included, is clap's.
fn request(argv: &[OsString]) -> Result<Request, clap::Error> {
    let words: Option<Vec<String>> = argv
        .iter()
        .skip(1)
        .filter(|word| *word != "--json")
        .map(|word| word.to_str().map(str::to_owned))
        .collect();
    if let Some(words) = words {
        match tmt_cli_style::route(&grammar(), &root_help_words(words)) {
            Route::Help(command) => return Ok(Request::Help(command)),
            Route::Unknown(word) => {
                return Err(grammar().error(
                    ErrorKind::InvalidSubcommand,
                    format!("unrecognized subcommand '{word}'"),
                ));
            }
            Route::Other => {}
        }
    }
    grammar().try_get_matches_from(argv).map(Request::Run)
}

/// Completion v1: literal candidates for the unfinished word; empty output
/// lets the shell fall back to file completion.
fn complete(words: &[String]) -> Vec<String> {
    let words = words.strip_prefix(&["--".to_owned()]).unwrap_or(words);
    let words = root_help_words(words.to_vec());
    let (current, before) = words
        .split_last()
        .map_or(("", &[][..]), |(last, rest)| (last.as_str(), rest));
    let root = grammar();
    // `help <command>` completes the command names, never options.
    let helping = before.first().is_some_and(|word| word == "help");
    let before = if helping { &before[1..] } else { before };
    // Descend through subcommand names (`hotkeys install`); any other word
    // before the cursor is a value, which falls back to the shell.
    let mut command = &root;
    for word in before {
        match command.find_subcommand(word) {
            Some(sub) => command = sub,
            None => return Vec::new(),
        }
    }
    let mut candidates: Vec<String> = if current.starts_with('-') && helping {
        Vec::new()
    } else if current.starts_with('-') {
        command
            .get_arguments()
            .filter_map(|arg| arg.get_long().map(|long| format!("--{long}")))
            .chain(["--json".to_owned()])
            .collect()
    } else {
        command
            .get_subcommands()
            .filter(|sub| !sub.is_hide_set())
            .map(|sub| sub.get_name().to_owned())
            .chain(
                (!helping
                    && (before.is_empty()
                        || (before.len() == 1 && matches!(before[0].as_str(), "squad" | "sq"))))
                .then(|| "help".to_owned()),
            )
            .collect()
    };
    candidates.retain(|candidate| candidate.starts_with(current));
    candidates.sort();
    candidates.dedup();
    candidates
}

/// Where the user already binds the default back key, which install leaves out.
fn skipped(document: &Value) -> impl Iterator<Item = &str> {
    document["skipped"]
        .as_array()
        .into_iter()
        .flatten()
        .filter_map(Value::as_str)
}

fn hotkeys_text(document: &Value, terminal: Terminal) -> String {
    let path = |value: &Value| value.as_str().unwrap_or_default().to_owned();
    if let Some(action) = document["hotkeyAction"].as_str() {
        let message = match action {
            "go-to-board" => "Focused the Ops board.",
            "popup" | "split" => "Opened the Ops board.",
            "lead" => "Focused the squad lead.",
            "back" if document["pane"].is_null() => "Nothing to go back to.",
            "back" => "Returned to the previous pane.",
            _ => "Started the configured command.",
        };
        return done(terminal, message);
    }
    if document["bindings"].is_string() && document["installed"].is_null() {
        // --print: exactly what install would write, then any default key left out.
        let mut text = format!(
            "# {}\n{}\n# add to {}:\n{}\n",
            path(&document["squadFile"]),
            document["bindings"].as_str().unwrap_or_default(),
            path(&document["target"]),
            path(&document["line"])
        );
        for skipped in skipped(document) {
            text.push_str(&format!("# back key left out, already bound: {skipped}\n"));
        }
        return text;
    }
    if document["installed"] == true && document.get("changed").is_some() {
        return if document["changed"] == true {
            done(
                terminal,
                &format!(
                    "Saved {}. For future sessions, add this line to {}:\n{}",
                    path(&document["squadFile"]),
                    path(&document["target"]),
                    path(&document["line"])
                ),
            )
        } else {
            format!(
                "Bindings are current. To load them at tmux startup, add this line to {}:\n{}\n",
                path(&document["target"]),
                path(&document["line"])
            )
        };
    }
    if document.get("removed").is_some() {
        return if document["changed"] == true {
            done(
                terminal,
                &format!("Removed Ops hotkeys ({})", document["removed"]),
            )
        } else {
            "No Ops hotkeys were installed; nothing changed.\n".into()
        };
    }
    // The report: label/value rows, home-abbreviated paths, one next step.
    let home = std::env::var_os("HOME").map(std::path::PathBuf::from);
    let shown = |value: &Value| {
        value::home_path(
            std::path::Path::new(value.as_str().unwrap_or_default()),
            home.as_deref(),
        )
    };
    let mut table = Table::new(&[Column::Fixed, Column::Detail]);
    table.row([
        Cell::styled("installed", Token::Dim),
        Cell::from(if document["installed"] == true {
            "yes"
        } else {
            "no"
        }),
    ]);
    table.row([
        Cell::styled("keys", Token::Dim),
        Cell::from(format!(
            "popup {}, pane {}{}",
            path(&document["keys"]["popup"]),
            path(&document["keys"]["pane"]),
            document["keys"]["back"]
                .as_str()
                .map_or(String::new(), |key| format!(", back {key}")),
        )),
    ]);
    table.row([
        Cell::styled("ops file", Token::Dim),
        Cell::from(format!(
            "{}{}",
            shown(&document["squadFile"]),
            if document["current"] == true {
                ""
            } else {
                " (out of date)"
            }
        )),
    ]);
    for skipped in skipped(document) {
        table.row([
            Cell::styled("left out", Token::Dim),
            Cell::from(format!("back, already bound: {skipped}")),
        ]);
    }
    if document["executableExists"] == false {
        table.row([
            Cell::styled("tmt", Token::Dim),
            Cell::from(format!(
                "{} (no longer exists)",
                shown(&document["executable"])
            )),
        ]);
    }
    let stale = document["current"] != true || document["executableExists"] == false;
    let section = Section {
        title: "hotkeys",
        count: None,
        rows: table,
        note: None,
        hint: stale.then_some("tmt ops hotkeys install"),
    };
    let mut output = Vec::new();
    let _ = section.write(&mut output, terminal);
    String::from_utf8(output).unwrap_or_default()
}

/// `me`: who "you" is and where it comes from, or the one step to set it.
fn me_text(document: &Value, terminal: Terminal) -> String {
    let name = document["me"]["name"].as_str().unwrap_or_default();
    match (document["action"].as_str(), document["source"].as_str()) {
        (Some("set"), _) => done(terminal, &format!("You are {name} (user.name in Core)")),
        (_, Some("recorded")) => format!("You are {name} (user.name in Core).\n"),
        (_, Some("pane")) => {
            format!("You are {name}: this pane's saved identity. Core has no user name.\n")
        }
        _ => {
            let mut output =
                b"Core has no user name for you, and this pane has no saved identity.\n".to_vec();
            let _ = message::hint(&mut output, terminal, "tmt ops squad me <name>");
            String::from_utf8(output).unwrap_or_default()
        }
    }
}

/// One `✓ <past tense> <object>` line, rendered for `terminal`.
fn done(terminal: Terminal, text: &str) -> String {
    let mut line = Vec::new();
    let _ = message::success(&mut line, terminal, text);
    String::from_utf8(line).unwrap_or_default()
}

fn human(command: &str, document: &Value, terminal: Terminal) -> String {
    if command == "lead" && !document["coreLeads"].is_null() {
        let mut squad = document.clone();
        squad.as_object_mut().unwrap().remove("coreLeads");
        let mut output = human(command, &squad, terminal);
        if let Ok(preview) = membership::publish::Preview::from_document(&document["coreLeads"]) {
            output.push_str(&format!("{}\n", preview.text()));
        } else if document["coreLeads"]["status"] != "failed"
            && let Some(message) = membership::publish::message(&document["coreLeads"])
        {
            output.push_str(&format!("{message}\n"));
        }
        return output;
    }
    let text = |value: &Value| value.as_str().unwrap_or_default().to_owned();
    match command {
        "ls" | "ui" => status::text(document, terminal),
        "hotkeys" => hotkeys_text(document, terminal),
        "playbook" => playbook::text(document, terminal),
        "layout" => done(
            terminal,
            &format!("Valid layout: {}", text(&document["file"])),
        ),
        "config" => settings::text(document, terminal),
        "theme" => theme::text(document, terminal),
        "view" => view::text(document, terminal),
        "cron" => cron_command::text(document, terminal),
        "limits" => limits_command::text(document, terminal),
        "digest" => digest_command::text(document, terminal),
        "checklist" => checklist_command::text_output(document, terminal),
        "jump" => {
            let mut output = done(
                terminal,
                &format!(
                    "Jumped to {} ({})",
                    text(&document["member"]),
                    text(&document["focused"]["pane"])
                ),
            );
            if let Some(warning) = document["warning"].as_str() {
                let mut line = Vec::new();
                let _ = message::warning(&mut line, terminal, warning, None);
                output.push_str(&String::from_utf8(line).unwrap_or_default());
            }
            output
        }
        "back" => match document["back"]["focused"]["pane"].as_str() {
            Some(pane) => done(terminal, &format!("Went back to {pane}")),
            None => "Nothing to go back to.\n".into(),
        },
        "open" => done(terminal, &format!("Opened {}", text(&document["opened"]))),
        "copy" => done(terminal, &text(&document["message"])),
        "init" => {
            let name = text(&document["squad"]["name"]);
            let you = document["me"]
                .as_str()
                .map_or(String::new(), |me| format!("; you are {me}"));
            if document["created"] == true {
                done(
                    terminal,
                    &format!("Created squad {name} (room squad-{name}){you}"),
                )
            } else {
                format!("Squad {name} already exists (room squad-{name}){you}.\n")
            }
        }
        "me" => me_text(document, terminal),
        "lead" => {
            let replaced = names(&document["replaced"]);
            let retained = if replaced.is_empty() {
                String::new()
            } else if document["replaced"]
                .as_array()
                .is_some_and(|names| names.len() == 1)
            {
                format!("; {replaced} remains a member")
            } else {
                format!("; {replaced} remain members")
            };
            if document["lead"].is_null() {
                return done(
                    terminal,
                    &format!("Squad {} has no lead{retained}", text(&document["squad"])),
                );
            }
            done(
                terminal,
                &format!(
                    "{} leads squad {}{}",
                    text(&document["lead"]["name"]),
                    text(&document["squad"]),
                    if replaced.is_empty() {
                        String::new()
                    } else {
                        format!(" (replaces {replaced}{retained})")
                    }
                ),
            )
        }
        "add" => document["results"]
            .as_array()
            .into_iter()
            .flatten()
            .filter(|result| result.get("error").is_none())
            .map(|result| {
                let state = match result["stateSet"].as_str() {
                    Some(state) => format!(" (state {state})"),
                    None => String::new(),
                };
                if result["added"] == false {
                    return format!(
                        "{} is already in squad {}{state}.\n",
                        tmt_cli_style::table::escape(&text(&result["name"])),
                        text(&document["squad"])
                    );
                }
                done(
                    terminal,
                    &format!(
                        "Added {} to squad {}{state}",
                        text(&result["name"]),
                        text(&document["squad"])
                    ),
                )
            })
            .collect(),
        "delete" => membership::workspace::delete_text(document),
        "rename" if document["ownedStatus"] == "Applied" => done(
            terminal,
            &format!(
                "Renamed squad {} to {} (room {})",
                text(&document["old"]),
                text(&document["new"]),
                text(&document["roomId"])
            ),
        ),
        "rename" => String::new(),
        "rm" if document["removed"].is_null() => String::new(),
        "rm" => {
            let cleared = fields(&document["cleared"]);
            done(
                terminal,
                &format!(
                    "Removed {} from squad {}{}",
                    text(&document["removed"]["name"]),
                    text(&document["squad"]),
                    if cleared.is_empty() {
                        String::new()
                    } else {
                        format!("; cleared {cleared}")
                    }
                ),
            )
        }
        "set" => {
            let applied = fields(&document["applied"]);
            if applied.is_empty() {
                String::new()
            } else {
                done(
                    terminal,
                    &format!("Set {applied} on {}", text(&document["member"])),
                )
            }
        }
        _ => unreachable!("tmt ops squad {command} has no human output"),
    }
}

/// Partial failures of a multi-step command, as `error:` lines for stderr.
fn human_failures(command: &str, document: &Value) -> Vec<(String, Option<String>)> {
    let text = |value: &Value| value["message"].as_str().unwrap_or_default().to_owned();
    match command {
        "lead" if document["coreLeads"]["status"] == "failed" => vec![(
            membership::publish::message(&document["coreLeads"]).unwrap(),
            None,
        )],
        "checklist" => checklist_command::failure(document),
        "add" => document["results"]
            .as_array()
            .into_iter()
            .flatten()
            .filter(|result| result.get("error").is_some())
            .map(|result| {
                (
                    format!(
                        "Could not add {}: {}",
                        result["name"].as_str().unwrap_or_default(),
                        text(&result["error"])
                    ),
                    None,
                )
            })
            .collect(),
        "rename" if document.get("failed").is_some() => vec![(
            format!(
                "Room rename {}; Ops namespaces incomplete: {}",
                document["roomStatus"].as_str().unwrap_or("Unknown"),
                text(&document["failed"]["error"])
            ),
            document["repair"].as_str().map(str::to_owned),
        )],
        "rm" if document.get("failed").is_some() => {
            let paused = document["pausedTimers"]
                .as_array()
                .into_iter()
                .flatten()
                .filter_map(Value::as_str)
                .collect::<Vec<_>>()
                .join(", ");
            vec![(
                format!(
                    "Removal {} at {}: {}{} Refresh membership before another attempt.",
                    document["failed"]["status"].as_str().unwrap_or("Unknown"),
                    document["failed"]["stage"]
                        .as_str()
                        .unwrap_or("unknown stage"),
                    text(&document["failed"]["error"]),
                    if paused.is_empty() {
                        String::new()
                    } else {
                        format!(" Timers {paused} are paused.")
                    }
                ),
                None,
            )]
        }
        "set" if document.get("failed").is_some() => {
            let skipped = document["notAttempted"]
                .as_array()
                .into_iter()
                .flatten()
                .filter_map(Value::as_str)
                .collect::<Vec<_>>()
                .join(" ");
            vec![(
                format!(
                    "Could not set {} on {}: {}",
                    field(document["failed"]["key"].as_str().unwrap_or_default()),
                    document["member"].as_str().unwrap_or_default(),
                    text(&document["failed"]["error"])
                ),
                (!skipped.is_empty()).then(|| {
                    format!(
                        "tmt ops squad set {} {skipped}",
                        document["member"].as_str().unwrap_or_default()
                    )
                }),
            )]
        }
        _ => Vec::new(),
    }
}

/// A member field's name, from its full `squad.<name>.<field>` key.
fn field(key: &str) -> &str {
    key.rsplit_once('.').map_or(key, |(_, field)| field)
}

/// Field keys as their names, comma separated.
fn fields(keys: &Value) -> String {
    keys.as_array()
        .into_iter()
        .flatten()
        .filter_map(Value::as_str)
        .map(field)
        .collect::<Vec<_>>()
        .join(", ")
}

/// Identity names, comma separated.
fn names(values: &Value) -> String {
    values
        .as_array()
        .into_iter()
        .flatten()
        .filter_map(Value::as_str)
        .collect::<Vec<_>>()
        .join(", ")
}

/// `playbook`: `list` and `show` are pure; `install` and `remove` reach core
/// only through the extension-skill door, never the provider directories.
fn playbook_command(matches: &ArgMatches, interaction: Interaction) -> Result<Outcome, SquadError> {
    let (action, flags) = matches.subcommand().expect("subcommand required");
    let flag = |name: &str| flags.try_get_one::<bool>(name).ok().flatten() == Some(&true);
    let name = flags
        .try_get_one::<String>("playbook")
        .ok()
        .flatten()
        .map(String::as_str)
        .unwrap_or_default();
    match action {
        "ls" => Ok(playbook::catalog()),
        "show" => playbook::embedded(name),
        "install" => playbook::install(
            &Core::discover()?,
            name,
            flag("print"),
            Consent::new(flag("yes"), interaction.prompt()),
            flag("force"),
        ),
        _ => playbook::remove(
            &Core::discover()?,
            name,
            Consent::new(flag("yes"), interaction.prompt()),
        ),
    }
    .map(Outcome::from)
}

/// `me`: shows who "you" is and where that comes from, or sets your name in
/// Core (`user.name`). It never asks.
fn me_command(core: &Core, name: Option<&str>) -> Result<Outcome, SquadError> {
    let shown =
        |me: Option<&me::Me>| me.map_or(Value::Null, |me| json!({"id": me.id, "name": me.name}));
    if let Some(name) = name {
        let user = me::set(core, name)?;
        return Ok(json!({"action": "set", "me": shown(Some(&user)), "source": "recorded"}).into());
    }
    let you = me::resolve_you(core)?;
    Ok(json!({
        "action": "show",
        "me": shown(you.as_ref().map(|(me, _)| me)),
        "source": you.map(|(_, source)| source.as_str()),
    })
    .into())
}

fn run(
    command: &str,
    matches: &ArgMatches,
    interaction: Interaction,
) -> Result<Outcome, SquadError> {
    if command == "playbook" {
        return playbook_command(matches, interaction);
    }
    // One local cache file: no core, config or storage discovery.
    if command == "limits" {
        return Ok(limits_command::run().into());
    }
    // Offline authoring check: no core, config or storage discovery.
    if command == "layout" {
        return layout::run(matches).map(Outcome::from);
    }
    if command == "checklist" {
        let invocation = match checklist_command::parse(matches) {
            Ok(invocation) => invocation,
            Err(error) => return Ok(checklist_command::finish(Err(error))),
        };
        let core = Core::discover()?;
        return Ok(checklist_command::run(&core, invocation));
    }
    let core = Core::discover()?;
    let text = |name: &str| matches.get_one::<String>(name).map(String::as_str);
    let many = |name: &str| {
        matches
            .get_many::<String>(name)
            .into_iter()
            .flatten()
            .cloned()
            .collect::<Vec<_>>()
    };
    if command == "back" {
        return member_actions::back(&core);
    }
    let mut config = Config::load(&core)?;
    me::migrate(&core, &mut config)?;
    if command == "digest" {
        return digest_command::run(&core, matches).map(Outcome::from);
    }
    if command == "cron" {
        return cron_command::run(&core, &config, matches).map(|document| Outcome {
            complete: document["complete"] != false,
            document,
        });
    }
    if command == "config" {
        return settings::run(&mut config, matches).map(Outcome::from);
    }
    if command == "view" {
        return view::run(&mut config, matches).map(Outcome::from);
    }
    if command == "theme" {
        return theme::run(&mut config, matches).map(Outcome::from);
    }
    if command == "hotkeys" {
        let (action, flags) = matches.subcommand().expect("subcommand required");
        let flag = |name: &str| flags.try_get_one::<bool>(name).ok().flatten() == Some(&true);
        let explicit = flags
            .try_get_one::<String>("config")
            .ok()
            .flatten()
            .map(std::path::Path::new);
        return match action {
            "install" => hotkeys::install(
                &core,
                &config,
                explicit,
                flag("print"),
                Consent::new(flag("yes"), interaction.prompt()),
            ),
            "rm" => hotkeys::remove(
                &core,
                &config,
                Consent::new(flag("yes"), interaction.prompt()),
            ),
            "invoke" => hotkeys::invoke(
                &core,
                &config,
                flags.get_one::<String>("slot").expect("slot is required"),
            ),
            _ => hotkeys::report(&core, &config),
        }
        .map(Outcome::from);
    }
    if command == "init" {
        return membership::init(&core, text("name").unwrap_or_default(), text("me"));
    }
    if command == "me" {
        return me_command(&core, text("name"));
    }
    if command == "delete" {
        return membership::workspace::delete_command(
            &core,
            text("name").expect("required squad name"),
            matches.get_flag("print"),
            Consent::new(matches.get_flag("yes"), interaction.prompt()),
            Consent::new(false, interaction.prompt()),
        );
    }
    if command == "rename" {
        let old = text("old").unwrap_or_default();
        let room_id = match text("room-id") {
            Some(id) => id.to_owned(),
            None => Squad::resolve(&core, Some(old))?.room_id,
        };
        return membership::rename_squad(
            &core,
            &mut config,
            &membership::Rename {
                room_id,
                old: old.into(),
                new: text("new").unwrap_or_default().into(),
                expected_revision: None,
                repair: matches.get_flag("repair"),
            },
        );
    }
    if matches!(command, "ls" | "ui") {
        // One `tmt api --session` serves the listing's API reads, not a process each (#5862).
        let core = core.with_api_session()?;
        let refresh_fields = command == "ls" && matches.get_flag("refresh-fields");
        if command == "ls"
            && let Some(tab) = text("tab")
        {
            return ls_tab_document(&core, &mut config, tab);
        }
        if command == "ui" {
            board::reject_retired_tabs(text("tabs"))?;
            let squads = board::launch_scope(&core, &many("squad"), false)?;
            if !squads.is_empty() {
                let single = squads.len() == 1;
                return squads_document(&core, &mut config, squads, single, false);
            }
        }
        return ls_document(&core, &mut config, text("squad"), refresh_fields);
    }
    if command == "jump" && matches.get_flag("lead") {
        let squad = member_actions::caller_squad(&core, text("squad"))?;
        return member_actions::jump_lead(&core, &squad, &config);
    }
    let squad = Squad::resolve(&core, text("squad"))?;
    match command {
        "lead" => Ok(membership::publish::command(
            &core,
            membership::lead(&core, &squad, text("name"))?,
            Consent::new(matches.get_flag("yes"), interaction.prompt()),
        )),
        "add" => membership::add(&core, &squad, config.layout(&squad.name)?, &many("names")),
        "rm" => membership::remove(&core, &squad, text("name").unwrap_or_default()),
        "jump" => member_actions::jump(&core, &squad, &config, text("member").unwrap_or_default()),
        "open" => member_actions::open(
            &core,
            &squad,
            &config,
            text("member").unwrap_or_default(),
            text("link"),
        ),
        "copy" => member_actions::copy(
            &core,
            &squad,
            &config,
            text("member").unwrap_or_default(),
            text("format"),
        ),
        "set" => membership::set(
            &core,
            &squad,
            text("member").unwrap_or_default(),
            &many("fields"),
        ),
        _ => unreachable!("tmt ops squad {command} is dispatched above"),
    }
}

/// List one aggregate tab through the same owner as the board worker.
fn ls_tab_document(core: &Core, config: &mut Config, name: &str) -> Result<Outcome, SquadError> {
    let key = tab_view::key(config, name)?;
    let squads = Squad::list(core)?;
    let names = squads
        .iter()
        .map(|squad| squad.name.clone())
        .collect::<Vec<_>>();
    let (tabs, _) = tabs::arrange(&names, &config.tabs()?);
    let you = me::resolve_you(core)?;
    let mut document = tab_view::load(
        core,
        config,
        &squads,
        &tabs,
        you.as_ref().map(|(me, _)| me),
        &key,
    )?
    .document;
    document["you"] = you.map_or(
        Value::Null,
        |(me, source)| json!({"id": me.id, "name": me.name, "source": source.as_str()}),
    );
    Ok(document.into())
}

/// `ls` (and `ui` without a person at a terminal). With `--squad`, that
/// squad's document; without it, always `{squads: [...], you}` in name order,
/// even for one squad or none, so a script's shape never depends on how many
/// squads exist. "You" is resolved once for all of them.
fn ls_document(
    core: &Core,
    config: &mut Config,
    explicit: Option<&str>,
    refresh_fields: bool,
) -> Result<Outcome, SquadError> {
    let squads = match explicit {
        Some(_) => vec![Squad::resolve(core, explicit)?],
        None => {
            let mut squads = Squad::list(core)?;
            squads.sort_by(|a, b| a.name.cmp(&b.name));
            squads
        }
    };
    squads_document(core, config, squads, explicit.is_some(), refresh_fields)
}

/// Existing listing projection shared by ls and the UI's noninteractive scope.
fn squads_document(
    core: &Core,
    config: &mut Config,
    squads: Vec<Squad>,
    single: bool,
    refresh_fields: bool,
) -> Result<Outcome, SquadError> {
    let you = me::resolve_you(core)?;
    let mut documents = Vec::with_capacity(squads.len());
    let mut active_ids = std::collections::BTreeSet::new();
    for squad in &squads {
        let layout = config.layout(&squad.name)?;
        let sections = config.sections(&squad.name)?;
        let states = config.states(&squad.name, layout)?;
        let rows = config.rows(&squad.name)?;
        let providers = config.providers(&squad.name)?;
        let reminders = config.reminders(&squad.name)?;
        let idle_alert = config.idle_alert(&squad.name)?;
        let mut observation = observe::observe(
            core,
            config.path(),
            squad,
            reminders,
            &providers,
            observe::Mode::Read(observe::Reads {
                metadata: rows.reads_metadata(),
                notes: false,
            }),
        )?;
        active_ids.extend(observation.members.iter().map(|member| member.id.clone()));
        if refresh_fields {
            provider::refresh(
                &squad.name,
                &providers,
                &observation.members,
                status::now_ms(),
            );
            observation.cached = provider::Cache::load(&squad.name);
        }
        let mut document = observation
            .document(
                core,
                squad,
                you.as_ref().map(|(me, _)| me),
                &providers,
                observe::Shape {
                    layout,
                    states: &states,
                    sections: &sections,
                    rows: &rows,
                    idle_alert,
                },
            )?
            .document;
        document["squad"]["attention"] = attention::Attention::of(&document).document();
        let rows = rows.value();
        document["columns"] = rows["columns"].clone();
        document["lines"] = rows["lines"].clone();
        if let Some(hidden) = rows.get("hidden_columns") {
            document["hidden_columns"] = hidden.clone();
        }
        documents.push(document);
    }
    let mut document = match (single, <[Value; 1]>::try_from(documents)) {
        (true, Ok([one])) => one,
        (_, Ok([one])) => json!({"squads": [one]}),
        (_, Err(all)) => json!({"squads": all}),
    };
    digest::enrich(core, &mut [&mut document], &active_ids);
    document["you"] = you.map_or(
        Value::Null,
        |(me, source)| json!({"id": me.id, "name": me.name, "source": source.as_str()}),
    );
    Ok(document.into())
}

/// `tmt ops squad` with no command (options such as `--json` aside) is `ls`,
/// which always lists members; `tmt ops ui` opens the TUI.
fn bare_is_list(argv: Vec<OsString>) -> Vec<OsString> {
    let Some((index, node)) = argv
        .iter()
        .enumerate()
        .skip(1)
        .find(|(_, word)| *word != "--json")
    else {
        return argv;
    };
    if !matches!(node.to_str(), Some("squad" | "sq")) {
        return argv;
    }
    if argv[index + 1..].iter().all(|word| word == "--json") {
        let mut words = argv;
        words.insert(index + 1, "ls".into());
        return words;
    }
    argv
}

fn main() -> ExitCode {
    let argv: Vec<OsString> = std::env::args_os().collect();
    // Core's hook protocol, before the grammar: never a user command.
    if argv
        .get(1)
        .is_some_and(|argument| argument == hook_protocol::PREFIX)
    {
        return hook_protocol::run(&argv[1..]);
    }
    let json = argv.iter().skip(1).any(|arg| arg == "--json");
    let output = CliOutput::new(json);
    let routed = bare_is_list(argv.clone());
    let bare = routed != argv;
    let matches = match request(&routed) {
        Ok(Request::Run(matches)) => matches,
        Ok(Request::Help(mut command)) => return print_help(&command.render_help(), json),
        Err(error) if error.kind() == ErrorKind::DisplayHelp => {
            return print_help(&error.render(), json);
        }
        // Version, like help, has no JSON form.
        Err(error) if json && error.kind() == ErrorKind::DisplayVersion => {
            return json_unsupported();
        }
        // Clap's rendered text names the argument and the usage, as Core's does.
        Err(error) if json && error.use_stderr() => {
            let message = error.render().to_string();
            let failure = SquadError::new("USAGE_ERROR", message.trim_end());
            return finish(&output, Err::<CommandReport<'_>, _>(failure));
        }
        Err(error) => {
            let _ = error.print();
            return ExitCode::from(if error.use_stderr() { USAGE_EXIT } else { 0 });
        }
    };
    let Some((root, flags)) = matches.subcommand() else {
        return print_help(&grammar().render_help(), json);
    };
    let (command, sub) = if root == "squad" {
        flags.subcommand().expect("bare squad is routed to ls")
    } else {
        (root, flags)
    };
    if command == "__complete" {
        let words: Vec<String> = sub
            .get_many::<String>("words")
            .into_iter()
            .flatten()
            .cloned()
            .collect();
        return print_completion(&complete(&words));
    }
    // Decided once: whether a person can see the board or answer a question.
    let interaction = Interaction::detect(json);
    if command == "skill" {
        let reference = sub
            .subcommand_matches("show")
            .and_then(|show| show.get_one::<String>("reference"));
        return print_embedded(match reference {
            None => SKILL,
            Some(name) => {
                SKILL_REFERENCES
                    .iter()
                    .find(|(key, _)| key == name)
                    .expect("reference admitted by the command grammar")
                    .1
            }
        });
    }
    if command == "ui" && sub.get_flag("reload-all") {
        return reload_all(&output);
    }
    if command == "ui" && sub.get_flag("reset-view") && interaction.view() != Mode::Interactive {
        let failure = SquadError::new(
            "USAGE_ERROR",
            "--reset-view requires an interactive terminal.",
        );
        return finish(&output, Err::<CommandReport<'_>, _>(failure));
    }
    // The board needs a person at a terminal; otherwise it is `ls`.
    if command == "ui" && interaction.view() == Mode::Interactive {
        let squads: Vec<String> = sub
            .get_many::<String>("squad")
            .into_iter()
            .flatten()
            .cloned()
            .collect();
        let popup = sub.get_flag("popup");
        let picks = sub.get_one::<String>("tabs").cloned();
        return match Core::discover().and_then(|core| {
            board::reject_retired_tabs(picks.as_deref())?;
            board::run(
                core,
                squads,
                popup,
                sub.get_one::<board::ViewLayer>("view")
                    .cloned()
                    .unwrap_or_default(),
                sub.get_flag("reset-view"),
                sub.get_one::<config::StartupTab>("tab").copied(),
                interaction,
            )
        }) {
            Ok(signal) => ExitCode::from(board::exit_status(signal)),
            Err(failure) => {
                report(&failure);
                ExitCode::from(1)
            }
        };
    }
    let boundary = output_boundary(command, sub.subcommand_name())
        .unwrap_or_else(|| unreachable!("no report boundary for {command}"));
    let report = run(command, sub, interaction).map(|outcome| CommandReport {
        command,
        outcome,
        bare,
    });
    match boundary {
        OpsOutput::Paired => finish(&output, report),
        OpsOutput::View | OpsOutput::Streaming | OpsOutput::Embedded => {
            finish_exception(json, report)
        }
        OpsOutput::Completion => unreachable!("completion exits before dispatch"),
    }
}

#[derive(Clone, Copy, Debug, Eq, PartialEq)]
enum OpsOutput {
    Paired,
    View,
    Streaming,
    Embedded,
    Completion,
}

fn output_boundary(command: &str, action: Option<&str>) -> Option<OpsOutput> {
    use OpsOutput::*;
    Some(match (command, action) {
        (
            "init" | "me" | "lead" | "add" | "rm" | "delete" | "rename" | "set" | "ls" | "jump"
            | "back" | "open" | "copy" | "digest" | "limits" | "ui",
            None,
        )
        | ("digest", Some("suggest" | "suggestions"))
        | ("layout", Some("validate"))
        | ("config", Some("show" | "set"))
        | ("theme", None | Some("ls" | "set" | "rm"))
        | ("hotkeys", Some("show" | "install" | "rm" | "invoke"))
        | ("playbook", Some("ls" | "install" | "rm"))
        | (
            "cron",
            Some(
                "ls" | "show" | "add" | "edit" | "rm" | "pause" | "resume" | "reassign" | "send"
                | "tick" | "clock",
            ),
        )
        | (
            "checklist",
            Some(
                "ls" | "events" | "show" | "add" | "done" | "create" | "edit" | "assign"
                | "unassign" | "complete" | "reopen" | "archive" | "restore" | "delete" | "reorder",
            ),
        ) => Paired,
        ("view", None | Some("ls" | "set" | "rm")) => View,
        ("cron", Some("run")) => Streaming,
        ("skill" | "playbook", Some("show")) => Embedded,
        ("__complete", None) => Completion,
        _ => return None,
    })
}

struct CommandReport<'a> {
    command: &'a str,
    outcome: Outcome,
    bare: bool,
}

impl Render for CommandReport<'_> {
    fn human(
        &self,
        stdout: &mut dyn Write,
        mut stderr: &mut dyn Write,
        out: Terminal,
        err: Terminal,
    ) -> io::Result<()> {
        let document = &self.outcome.document;
        let mut body = human(self.command, document, out);
        if self.bare {
            body.push_str("\ntmt ops ui opens the board\n");
        }
        let written = stdout
            .write_all(body.as_bytes())
            .and_then(|()| stdout.flush());
        if self.command == "cron" {
            for warning in document["warnings"].as_array().into_iter().flatten() {
                let _ = message::warning(
                    &mut stderr,
                    err,
                    warning["error"]["message"]
                        .as_str()
                        .unwrap_or("Cron follow-up failed"),
                    None,
                );
            }
        }
        for (what, hint) in human_failures(self.command, document) {
            let _ = message::error(&mut stderr, err, &what, hint.as_deref());
        }
        written
    }

    fn json(&self, stdout: &mut dyn Write) -> io::Result<()> {
        write_document(stdout, &self.outcome.document)
    }

    fn exit_status(&self) -> u8 {
        u8::from(!self.outcome.complete)
    }
}

impl Render for SquadError {
    fn human(
        &self,
        _: &mut dyn Write,
        mut stderr: &mut dyn Write,
        _: Terminal,
        terminal: Terminal,
    ) -> io::Result<()> {
        let (what, hint) = SquadError::human(self);
        let _ = message::error(&mut stderr, terminal, what, hint);
        Ok(())
    }

    fn json(&self, stdout: &mut dyn Write) -> io::Result<()> {
        write_document(stdout, &self.to_json())
    }
}

impl RenderFailure for SquadError {
    fn exit_status(&self) -> u8 {
        1
    }
}

fn finish(output: &CliOutput, result: Result<impl Render, SquadError>) -> ExitCode {
    output
        .finish(result)
        .map_or(ExitCode::FAILURE, ExitCode::from)
}

fn finish_exception(json: bool, result: Result<CommandReport<'_>, SquadError>) -> ExitCode {
    match result {
        Ok(report) if json => print_document(&report.outcome.document, report.exit_status()),
        Ok(report) => {
            let mut stdout = tmt_cli_style::stream::stdout(false);
            let mut stderr = tmt_cli_style::stream::stderr();
            let out = stdout.terminal();
            let err = stderr.terminal();
            report
                .human(&mut stdout, &mut stderr, out, err)
                .map_or(ExitCode::FAILURE, |()| ExitCode::from(report.exit_status()))
        }
        Err(failure) if json => print_document(&failure.to_json(), 1),
        Err(failure) => {
            report(&failure);
            ExitCode::FAILURE
        }
    }
}

/// `ui --reload-all` records the request without starting a board.
fn reload_all(output: &CliOutput) -> ExitCode {
    let now_ms = status::now_ms();
    finish(
        output,
        board::request_reload_all(now_ms).map(|()| ReloadReport(now_ms)),
    )
}

struct ReloadReport(u64);

impl Render for ReloadReport {
    fn human(
        &self,
        mut stdout: &mut dyn Write,
        _: &mut dyn Write,
        terminal: Terminal,
        _: Terminal,
    ) -> io::Result<()> {
        message::success(
            &mut stdout,
            terminal,
            "Every open board reloads when it is idle",
        )
        .and_then(|()| stdout.flush())
    }

    fn json(&self, stdout: &mut dyn Write) -> io::Result<()> {
        write_document(stdout, &json!({"requested": true, "atMs": self.0}))
    }
}

/// Invalid command syntax exits 1, as in Core; failures of a valid command use their own codes.
const USAGE_EXIT: u8 = 1;

/// `--json` on help or version: one error document, as Core answers.
fn json_unsupported() -> ExitCode {
    let failure = SquadError::new("JSON_UNSUPPORTED", "This command does not support --json.");
    print_document(&failure.to_json(), 1)
}

/// Both help routes use the shared rendered-clap formatter before core discovery.
/// Help is text: with `--json` it is refused rather than printed.
fn print_help(help: &clap::builder::StyledStr, json: bool) -> ExitCode {
    if json {
        return json_unsupported();
    }
    let mut stdout = tmt_cli_style::stream::stdout(false);
    let text = tmt_cli_style::rendered_help(help, stdout.terminal());
    match stdout
        .write_all(text.as_bytes())
        .and_then(|()| stdout.flush())
    {
        Ok(()) => ExitCode::SUCCESS,
        Err(_) => ExitCode::FAILURE,
    }
}

/// `--json`: one document and a newline, unstyled.
fn print_document(document: &Value, code: u8) -> ExitCode {
    let mut stdout = tmt_cli_style::stream::stdout(true);
    match write_document(&mut stdout, document) {
        Ok(()) => ExitCode::from(code),
        Err(_) => ExitCode::FAILURE,
    }
}

fn write_document(stdout: &mut dyn Write, document: &Value) -> io::Result<()> {
    writeln!(stdout, "{document}").and_then(|()| stdout.flush())
}

/// `__complete`: one candidate per line, for the shell.
fn print_completion(candidates: &[String]) -> ExitCode {
    let mut stdout = tmt_cli_style::stream::stdout(true);
    let written = candidates
        .iter()
        .try_for_each(|candidate| writeln!(stdout, "{candidate}"))
        .and_then(|()| stdout.flush());
    if written.is_ok() {
        ExitCode::SUCCESS
    } else {
        ExitCode::FAILURE
    }
}

/// `skill show`: the embedded skill, byte for byte.
fn print_embedded(text: &str) -> ExitCode {
    let mut stdout = tmt_cli_style::stream::stdout(true);
    match stdout
        .write_all(text.as_bytes())
        .and_then(|()| stdout.flush())
    {
        Ok(()) => ExitCode::SUCCESS,
        Err(_) => ExitCode::FAILURE,
    }
}

/// A human failure: `error: <what>`, then `hint: <next>` when there is one.
/// The code is for `--json`; human output does not repeat it.
fn report(failure: &SquadError) {
    let mut stderr = tmt_cli_style::stream::stderr();
    let terminal = stderr.terminal();
    let (what, hint) = failure.human();
    let _ = message::error(&mut stderr, terminal, what, hint);
}

#[cfg(test)]
mod cli_style_tests;

#[cfg(test)]
mod tests {
    use super::*;

    /// The entry point indexes exactly the shipped references, each one by the
    /// `skill show` name that prints it, and stays small enough to load every turn.
    #[test]
    fn skill_show_prints_every_indexed_reference_and_the_entry_stays_small() {
        let dir = std::path::Path::new(env!("CARGO_MANIFEST_DIR"))
            .join("../../skills/tmt-ops/references");
        let mut files: Vec<String> = std::fs::read_dir(&dir)
            .unwrap()
            .map(|entry| {
                let name = entry.unwrap().file_name().into_string().unwrap();
                name.strip_suffix(".md")
                    .expect("a Markdown reference")
                    .to_owned()
            })
            .collect();
        files.sort();
        let mut indexed: Vec<String> = SKILL
            .split("`tmt ops skill show ")
            .skip(1)
            .filter_map(|rest| rest.split_once('`').map(|(name, _)| name.to_owned()))
            .filter(|name| name != "<name>")
            .collect();
        indexed.sort();
        let mut table: Vec<String> = SKILL_REFERENCES
            .iter()
            .map(|(name, _)| (*name).to_owned())
            .collect();
        table.sort();
        assert_eq!(indexed, files);
        assert_eq!(table, files);
        for (name, text) in SKILL_REFERENCES {
            let when = text.lines().nth(2).unwrap();
            assert!(when.starts_with("Read when "), "{name}: {when}");
            assert!(SKILL.contains(&format!("(`tmt ops skill show {name}`): {when}")));
            assert!(
                grammar()
                    .try_get_matches_from(["tmt-ops", "skill", "show", name])
                    .is_ok()
            );
        }
        assert!(
            grammar()
                .try_get_matches_from(["tmt-ops", "skill", "show", "missing"])
                .is_err()
        );
        assert!(SKILL.len() <= 18_000, "{} bytes", SKILL.len());
    }

    #[test]
    fn every_command_leaf_has_an_output_boundary() {
        fn walk(parent: &Command, family: Option<&str>) {
            for child in parent.get_subcommands() {
                let name = child.get_name();
                let boundary = match family {
                    Some(command) => output_boundary(command, Some(name)),
                    None => output_boundary(name, None),
                };
                if child.get_subcommands().next().is_none() {
                    assert!(
                        boundary.is_some(),
                        "missing output boundary: {family:?} {name}"
                    );
                } else {
                    walk(child, (name != "squad").then_some(name));
                }
                for alias in child.get_all_aliases() {
                    let canonical = parent.find_subcommand(alias).expect("alias resolves");
                    assert_eq!(canonical.get_name(), name);
                }
            }
        }
        walk(&grammar(), None);
        assert_eq!(output_boundary("checklist", Some("counts")), None);
    }

    #[test]
    fn every_command_has_human_output() {
        // `skill show` prints the embedded skill before reaching `human`;
        // hidden commands are protocols, not user commands.
        let grammar = grammar();
        for command in grammar
            .get_subcommands()
            .filter(|command| command.get_name() != "squad")
            .chain(grammar.find_subcommand("squad").unwrap().get_subcommands())
            .filter(|command| !command.is_hide_set())
            .map(Command::get_name)
        {
            if command == "skill" {
                continue;
            }
            let output = std::panic::catch_unwind(|| {
                human(
                    command,
                    &serde_json::json!({"action": "ls"}),
                    Terminal::PLAIN,
                )
            });
            assert!(
                output.is_ok(),
                "tmt ops squad {command} has no human output"
            );
        }
    }

    #[test]
    fn set_reports_applied_fields_and_the_one_that_failed() {
        let document = serde_json::json!({
            "squad": "product", "member": "coder",
            "applied": ["squad.product.state"],
            "failed": {"key": "squad.product.note",
                       "error": {"code": "STORAGE_UNAVAILABLE", "message": "Disk full."}},
            "notAttempted": ["task=ship", "pending="],
        });
        assert_eq!(
            human("set", &document, Terminal::PLAIN),
            "✓ Set state on coder\n"
        );
        assert_eq!(
            human_failures("set", &document),
            [(
                "Could not set note on coder: Disk full.".to_owned(),
                Some("tmt ops squad set coder task=ship pending=".to_owned())
            )]
        );
    }

    #[test]
    fn the_hotkeys_report_is_a_section_with_the_next_step_only_when_stale() {
        let report = |current: bool| {
            serde_json::json!({"installed": true, "current": current,
                "keys": {"popup": "S", "pane": "B", "back": "G"},
                "squadFile": "/nowhere/ops.tmux.conf"})
        };
        let text = hotkeys_text(&report(true), Terminal::PLAIN);
        assert!(text.starts_with("HOTKEYS\n  installed  yes\n"), "{text}");
        assert!(
            text.contains("keys       popup S, pane B, back G\n"),
            "{text}"
        );
        assert!(!text.contains("hint:"), "{text}");
        let mut left_out = report(true);
        left_out["keys"]["back"] = serde_json::Value::Null;
        left_out["skipped"] = serde_json::json!(["prefix G in /h/.tmux.conf: bind G last-window"]);
        let text = hotkeys_text(&left_out, Terminal::PLAIN);
        assert!(
            text.contains(
                "left out   back, already bound: prefix G in /h/.tmux.conf: bind G last-window\n"
            ),
            "{text}"
        );
        let stale = hotkeys_text(&report(false), Terminal::PLAIN);
        assert!(
            stale.contains("/nowhere/ops.tmux.conf (out of date)"),
            "{stale}"
        );
        assert!(
            stale.ends_with("hint: tmt ops hotkeys install\n"),
            "{stale}"
        );
    }

    fn words(line: &str) -> Vec<String> {
        line.split(' ').map(str::to_owned).collect()
    }

    #[test]
    fn ui_view_layer_admission_and_reload_all_conflicts_are_local() {
        for args in [
            vec!["tmt-ops", "ui"],
            vec!["tmt-ops", "ui", "--reload-all"],
            vec![
                "tmt-ops",
                "ui",
                "--view",
                "popup-2",
                "--popup",
                "--squad",
                "product",
                "--reset-view",
            ],
        ] {
            assert!(grammar().try_get_matches_from(args).is_ok());
        }
        for args in [
            vec!["tmt-ops", "ui", "--view", "../default"],
            vec!["tmt-ops", "ui", "--view", "UPPER"],
            vec!["tmt-ops", "ui", "--view", "popup", "--reload-all"],
            vec!["tmt-ops", "ui", "--reset-view", "--reload-all"],
        ] {
            assert!(grammar().try_get_matches_from(args).is_err());
        }
    }

    #[test]
    fn startup_tab_flag_admits_fixed_destinations_and_rejects_invalid_values() {
        for (name, expected) in [
            ("agents", config::StartupTab::Agents),
            ("1", config::StartupTab::Agents),
            ("activity", config::StartupTab::Activity),
            ("2", config::StartupTab::Activity),
        ] {
            let parsed = grammar()
                .try_get_matches_from(["tmt-ops", "ui", "--tab", name])
                .unwrap();
            assert_eq!(
                parsed
                    .subcommand()
                    .unwrap()
                    .1
                    .get_one::<config::StartupTab>("tab"),
                Some(&expected)
            );
        }
        for name in ["last", "work", "digest", "orchestration", "0", "3", "bogus"] {
            let error = grammar()
                .try_get_matches_from(["tmt-ops", "ui", "--tab", name])
                .unwrap_err()
                .to_string();
            assert!(error.contains("Tab must be agents or activity"));
        }
        assert!(
            grammar()
                .try_get_matches_from(["tmt-ops", "ui", "--tab", "agents", "--reload-all"])
                .is_err()
        );
        let help = grammar()
            .find_subcommand_mut("ui")
            .unwrap()
            .render_long_help()
            .to_string();
        assert!(help.contains("--tab"));
        assert!(help.contains("retained tab"));
    }

    #[test]
    fn completion_offers_literal_subcommands_and_options_only() {
        assert_eq!(complete(&words("-- s")), ["skill", "squad"]);
        assert_eq!(
            complete(&words("-- ")),
            [
                "help", "hotkeys", "limits", "playbook", "skill", "squad", "ui"
            ]
        );
        assert_eq!(complete(&words("-- squad l")), ["layout", "lead", "ls"]);
        assert_eq!(complete(&words("-- sq l")), ["layout", "lead", "ls"]);
        assert_eq!(complete(&words("-- squad view ")), ["ls", "rm", "set"]);
        assert_eq!(
            complete(&words("-- squad view set --")),
            ["--help", "--json", "--squad"]
        );
        assert!(
            complete(&words("-- squad b"))
                .iter()
                .all(|word| word != "board")
        );
        assert_eq!(complete(&words("-- h")), ["help", "hotkeys"]);
        assert_eq!(
            complete(&words("-- help ho")),
            ["hotkeys"],
            "help completes command names"
        );
        assert_eq!(complete(&words("-- help hotkeys i")), ["install", "invoke"]);
        assert!(complete(&words("-- help --")).is_empty());
        assert!(!complete(&words("-- help ")).contains(&"help".to_owned()));
        assert_eq!(
            complete(&words("-- squad status --")),
            ["--help", "--json", "--refresh-fields", "--squad", "--tab"]
        );
        assert_eq!(
            complete(&words("-- ui --")),
            [
                "--help",
                "--json",
                "--popup",
                "--reload-all",
                "--reset-view",
                "--squad",
                "--tab",
                "--tabs",
                "--view"
            ]
        );
        assert_eq!(complete(&words("-- skill s")), ["show"]);
        assert_eq!(
            complete(&words("-- playbook ")),
            ["install", "ls", "rm", "show"]
        );
        assert_eq!(
            complete(&words("-- playbook install --")),
            ["--force", "--help", "--json", "--print", "--yes"]
        );
        assert_eq!(
            complete(&words("-- hotkeys ")),
            ["install", "invoke", "rm", "show"]
        );
        assert_eq!(
            complete(&words("-- hotkeys install --")),
            ["--config", "--help", "--json", "--print", "--yes"]
        );
        assert!(
            complete(&words("-- squad set auth-fix st")).is_empty(),
            "values fall back to the shell"
        );
        assert!(
            complete(&words("-- __c")).is_empty(),
            "hidden entry points stay hidden"
        );
    }

    fn argv(line: &str) -> Vec<OsString> {
        std::iter::once("tmt-ops")
            .chain(line.split(' ').filter(|word| !word.is_empty()))
            .map(OsString::from)
            .collect()
    }

    fn help_of(line: &str) -> String {
        help_for_terminal(line, Terminal::PLAIN)
    }

    fn help_for_terminal(line: &str, terminal: Terminal) -> String {
        match request(&argv(line)) {
            Ok(Request::Help(command)) => tmt_cli_style::help_text(&command, terminal),
            Err(error) if error.kind() == ErrorKind::DisplayHelp => {
                tmt_cli_style::rendered_help(&error.render(), terminal)
            }
            Err(error) => error.to_string(),
            Ok(Request::Run(_)) => panic!("{line:?} is not a help request"),
        }
    }

    #[test]
    fn help_prints_what_dash_h_prints_and_does_not_reach_a_command() {
        assert_eq!(help_of("help"), help_of("--help"));
        assert_eq!(help_of("help squad status"), help_of("squad status -h"));
        for node in ["squad", "sq"] {
            assert_eq!(help_of(&format!("{node} help")), help_of("squad -h"));
            assert_eq!(
                help_of(&format!("{node} help cron run --json")),
                help_of("squad cron run -h")
            );
            assert_eq!(
                complete(&words(&format!("-- {node} help cron ru"))),
                ["run"]
            );
            assert_eq!(complete(&words(&format!("-- {node} h"))), ["help"]);
        }
        assert_eq!(
            help_of("help hotkeys install"),
            help_of("hotkeys install --help")
        );
        assert_eq!(help_of("help skill show --json"), help_of("skill show -h"));
        assert!(help_of("help hotkeys install").contains("Usage: tmt ops hotkeys install"));
        // A word that is no command is an error, never a command that runs.
        for line in [
            "help nope",
            "help init product",
            "help status --squad x",
            "help __complete",
            "squad help bogus",
            "sq help ui",
        ] {
            let Err(error) = request(&argv(line)) else {
                panic!("{line:?} did not fail");
            };
            assert_eq!(error.kind(), ErrorKind::InvalidSubcommand, "{line}");
        }
    }

    #[test]
    fn clap_and_routed_help_share_terminal_wrapping_and_unchanged_pipe_bytes() {
        use unicode_width::UnicodeWidthStr;
        for path in ["", "squad cron", "squad cron clock", "hotkeys install"] {
            let short = format!("{path} -h");
            let long = format!("{path} --help");
            let routed = format!("help {path}");
            let Err(error) = request(&argv(&long)) else {
                panic!("{long:?} did not return clap help");
            };
            let original = error.to_string();
            assert_eq!(help_of(&short), original);
            assert_eq!(help_of(&long), original);
            assert_eq!(help_of(&routed), original);
            for color in [false, true] {
                let terminal = Terminal {
                    color,
                    width: Some(80),
                    theme: None,
                };
                let text = help_for_terminal(&long, terminal);
                assert_eq!(help_for_terminal(&short, terminal), text);
                assert_eq!(help_for_terminal(&routed, terminal), text);
                if color {
                    continue;
                }
                assert!(
                    text.split("Examples:")
                        .next()
                        .unwrap()
                        .lines()
                        .all(|line| line.width() <= 80)
                );
                assert_eq!(
                    text.split_whitespace().collect::<Vec<_>>(),
                    original.split_whitespace().collect::<Vec<_>>()
                );
                assert_eq!(
                    tmt_cli_style::examples(&text),
                    tmt_cli_style::examples(&original)
                );
                if path == "squad cron" {
                    assert_ne!(text, original);
                }
            }
        }
    }

    #[test]
    fn version_prints_ops_and_the_package_version() {
        for flag in ["--version", "-V"] {
            let Err(error) = request(&argv(flag)) else {
                panic!("{flag} ran a command");
            };
            assert_eq!(error.kind(), ErrorKind::DisplayVersion, "{flag}");
            assert!(!error.use_stderr(), "{flag}");
            assert_eq!(
                error.to_string(),
                format!("ops {}\n", env!("CARGO_PKG_VERSION")),
                "{flag}"
            );
        }
    }

    #[test]
    fn a_bare_invocation_lists_members_but_help_and_version_are_not() {
        let argv = |words: &[&str]| -> Vec<OsString> {
            std::iter::once("tmt-ops")
                .chain(words.iter().copied())
                .map(Into::into)
                .collect()
        };
        for node in ["squad", "sq"] {
            assert_eq!(bare_is_list(argv(&[node])), argv(&[node, "ls"]));
            assert_eq!(
                bare_is_list(argv(&["--json", node])),
                argv(&["--json", node, "ls"])
            );
            assert_eq!(
                bare_is_list(argv(&[node, "--json"])),
                argv(&[node, "ls", "--json"])
            );
        }
        for kept in [
            &[][..],
            &["--json"],
            &["playbook", "show", "squad"],
            &["squad", "--help"],
            &["-h"],
            &["--help"],
            &["-V"],
            &["--version"],
            &["ls"],
            &["help"],
        ] {
            assert_eq!(bare_is_list(argv(kept)), argv(kept), "{kept:?}");
        }
    }

    #[test]
    fn human_lead_preview_is_readable_without_core_json() {
        let document = json!({"squad":"product","lead":null,"replaced":[],"coreLeads":{
            "status":"preview","before":[],"after":[],"preview":{
                "schemaVersion":1,"requiresConsent":true,"mutation":{"kind":"leads.set","identityIds":[]},
                "configurationRevision":7,"previewAtMs":1,"previewDigest":"digest"
            }
        }});
        let shown = human("lead", &document, Terminal::PLAIN);
        assert!(shown.contains("0 removed · 0 added"), "{shown}");
        assert!(
            shown.contains("Core's leads list will be empty."),
            "{shown}"
        );
        assert!(!shown.contains("previewDigest"));
        assert!(!shown.contains("Core preview:"));
    }

    #[test]
    fn lead_requires_exactly_one_name_or_none() {
        for accepted in [
            "squad lead sol",
            "squad lead --none",
            "squad lead --none --squad product",
            "squad lead sol --yes",
            "squad lead --none --yes --json",
        ] {
            assert!(
                matches!(request(&argv(accepted)), Ok(Request::Run(_))),
                "{accepted}"
            );
        }
        for refused in ["squad lead", "squad lead sol --none"] {
            assert!(request(&argv(refused)).is_err(), "{refused}");
        }
    }

    #[test]
    fn help_names_the_command_not_the_executable() {
        let help = grammar().render_help().to_string();
        assert!(
            help.contains("Usage: tmt ops [OPTIONS] [COMMAND]"),
            "{help}"
        );
        assert!(help.contains("squad"));
        assert!(
            !help
                .lines()
                .any(|line| line.trim_start().starts_with("board "))
        );
        assert!(!help.contains("__complete"));
        grammar().debug_assert();
    }
}
