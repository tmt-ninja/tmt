//! `tmt terminal`: a member's extra terminals for agents, through the extension API's
//! `terminal.*` operations. Core checks the member and asks each terminal's supervisor; this
//! command only resolves names and prints the answer. `send` names its sender from the
//! caller's own pane, never from an option, and Core decides whether the line types now or
//! waits for the person (#7184).

use crate::{
    identity_context::{self, Selector},
    invocation::TerminalOperation,
    output::{Failure, after_cleanup},
};
use std::io::{self, Write};
use tmt_adapters::{api, config::ConfigPaths, request_runtime::wall_time_ms, storage::Storage};

/// How a message refers to one terminal; the id alone selects it.
pub(crate) const REFERENCE_PREFIX: &str = "tmt/terminal/";

/// One row of `terminal.list`; names are untrusted display text Core already cleaned.
#[derive(Debug)]
pub(crate) struct Terminal {
    terminal_id: String,
    busy: bool,
    created_ms: u64,
    name: Option<String>,
    shell: Option<String>,
    program: Option<String>,
}

impl Terminal {
    fn from_wire(value: &serde_json::Value) -> Option<Self> {
        let text = |key: &str| value.get(key).and_then(|v| v.as_str()).map(str::to_owned);
        Some(Self {
            terminal_id: text("terminalId")?,
            busy: value.get("busy")?.as_bool()?,
            created_ms: value.get("createdMs")?.as_u64()?,
            name: text("name"),
            shell: text("shell"),
            program: text("program"),
        })
    }
}

pub(crate) enum Report {
    List(Listing),
    /// `terminal.read`'s resource, printed as is for `--json`, and its screen text.
    Screen {
        resource: serde_json::Value,
        text: String,
    },
    /// `typed`, or `pending` with the send's request id.
    Sent(serde_json::Value),
}

pub(crate) struct Listing {
    member: String,
    /// `terminal.list`'s resource, printed as is for `--json`.
    resource: serde_json::Value,
    terminals: Vec<Terminal>,
    now_ms: u64,
}

/// The terminal id from `tmt/terminal/<id>` or a bare id; Core checks its form.
fn terminal_id(reference: &str) -> &str {
    reference
        .strip_prefix(REFERENCE_PREFIX)
        .unwrap_or(reference)
}

fn paths() -> Result<ConfigPaths, Failure> {
    ConfigPaths::discover().map_err(|error| {
        Failure::new("CONFIG_ERROR", "Could not resolve configuration paths.", 1).caused_by(error)
    })
}

/// The member's identity UUID; a name is read from storage and never probes a host.
fn member_id(paths: &ConfigPaths, member: &str) -> Result<(String, String), Failure> {
    let mut storage = Storage::open(&paths.database).map_err(|error| {
        Failure::storage_access(
            error,
            &paths.global_dir,
            "No terminal was read.",
            "STORAGE_UNAVAILABLE",
            "Could not access identity storage.",
        )
    })?;
    let pending = identity_context::resolve(&mut storage, Selector::Explicit(member.to_owned()))
        .map(|identity| (identity.id, identity.name));
    after_cleanup(pending, || storage.close())
}

fn call(paths: &ConfigPaths, request: api::Request) -> Result<Vec<u8>, Failure> {
    api::execute(paths, request).map_err(|fault| {
        let status = if fault.code() == "NAME_NOT_FOUND" {
            3
        } else {
            1
        };
        Failure::new(fault.code(), fault.message().to_owned(), status)
    })
}

fn unreadable(error: serde_json::Error) -> Failure {
    Failure::new("API_UNAVAILABLE", "Could not read Core's answer.", 1).caused_by(error)
}

pub(crate) fn run(operation: TerminalOperation) -> Result<Report, Failure> {
    let paths = paths()?;
    match operation {
        TerminalOperation::List { member } => {
            let (id, name) = member_id(&paths, &member)?;
            let body = call(&paths, api::Request::TerminalList { identity_id: id })?;
            let resource: serde_json::Value = serde_json::from_slice(&body).map_err(unreadable)?;
            let terminals = resource["terminals"]
                .as_array()
                .and_then(|rows| {
                    rows.iter()
                        .map(Terminal::from_wire)
                        .collect::<Option<Vec<_>>>()
                })
                .ok_or_else(|| {
                    Failure::new("API_UNAVAILABLE", "Could not read Core's answer.", 1)
                })?;
            Ok(Report::List(Listing {
                member: name,
                resource,
                terminals,
                now_ms: wall_time_ms(),
            }))
        }
        TerminalOperation::Read { terminal } => {
            let terminal_id = terminal_id(&terminal).to_owned();
            if !tmt_adapters::pty::terminal::is_terminal_id(&terminal_id) {
                return Err(Failure::new(
                    "USAGE_ERROR",
                    format!("'{terminal}' is not a terminal reference; use tmt/terminal/<id>."),
                    1,
                ));
            }
            let body = call(&paths, api::Request::TerminalRead { terminal_id })?;
            let resource: serde_json::Value = serde_json::from_slice(&body).map_err(unreadable)?;
            let text = resource["text"]
                .as_str()
                .ok_or_else(|| Failure::new("API_UNAVAILABLE", "Could not read Core's answer.", 1))?
                .to_owned();
            Ok(Report::Screen { resource, text })
        }
        TerminalOperation::Send { terminal, line } => {
            let terminal_id = terminal_id(&terminal).to_owned();
            if !tmt_adapters::pty::terminal::is_terminal_id(&terminal_id) {
                return Err(Failure::new(
                    "USAGE_ERROR",
                    format!("'{terminal}' is not a terminal reference; use tmt/terminal/<id>."),
                    1,
                ));
            }
            let line = api::terminal_send::line(&line).ok_or_else(|| {
                Failure::new(
                    "TERMINAL_SEND_INVALID",
                    "Send one nonblank line of at most 4096 bytes, without newlines, tabs or control characters. Nothing was sent.",
                    1,
                )
            })?;
            let sender = caller(&paths)?;
            let body = call(
                &paths,
                api::Request::TerminalSend {
                    sender_id: sender,
                    terminal_id,
                    line,
                },
            )?;
            Ok(Report::Sent(
                serde_json::from_slice(&body).map_err(unreadable)?,
            ))
        }
    }
}

/// The verified caller's identity UUID. Without a pane bound to one identity there is no
/// sender, and nothing is sent.
fn caller(paths: &ConfigPaths) -> Result<String, Failure> {
    let ambiguous = || {
        Failure::new(
            "CALLER_IDENTITY_AMBIGUOUS",
            "Send from your own agent pane: this pane is not bound to one agent, so the sender is unknown. Nothing was sent.",
            1,
        )
    };
    let selector = match identity_context::required(None) {
        Ok(selector @ Selector::Pane(_)) => selector,
        Ok(_) => return Err(ambiguous()),
        Err(failure) if failure.code == "IDENTITY_REQUIRED" => return Err(ambiguous()),
        Err(failure) => return Err(failure),
    };
    let mut storage = Storage::open(&paths.database).map_err(|error| {
        Failure::storage_access(
            error,
            &paths.global_dir,
            "Nothing was sent.",
            "STORAGE_UNAVAILABLE",
            "Could not access identity storage.",
        )
    })?;
    let pending = match identity_context::resolve(&mut storage, selector) {
        Ok(identity) => Ok(identity.id),
        Err(failure) if failure.code == "IDENTITY_REQUIRED" => Err(ambiguous()),
        Err(failure) => Err(failure),
    };
    after_cleanup(pending, || storage.close())
}

/// What runs in the terminal now: the shell when idle, else its foreground program.
fn running(terminal: &Terminal) -> String {
    match (terminal.busy, &terminal.program, &terminal.shell) {
        (true, Some(program), _) => format!("busy {program}"),
        (true, None, _) => "busy".into(),
        (false, _, Some(shell)) => format!("idle {shell}"),
        (false, _, None) => "idle".into(),
    }
}

fn write_list(
    out: &mut impl Write,
    terminal: tmt_cli_style::Terminal,
    report: &Listing,
) -> io::Result<()> {
    use tmt_cli_style::{
        Token,
        list::{self, Section},
        table::{Cell, Column, Table},
        value,
    };
    let mut rows = Table::new(&[Column::Name, Column::Fixed, Column::Fixed, Column::Fixed]);
    for item in &report.terminals {
        rows.row([
            Cell::from(item.name.as_deref().unwrap_or("-")),
            Cell::from(running(item)),
            Cell::styled(
                value::relative_time(report.now_ms.saturating_sub(item.created_ms)),
                Token::Dim,
            ),
            Cell::from(format!("{REFERENCE_PREFIX}{}", item.terminal_id)),
        ]);
    }
    list::write(
        out,
        terminal,
        &[Section {
            title: "terminals",
            count: Some(report.terminals.len()),
            rows,
            note: None,
            hint: None,
        }],
    )
}

impl tmt_cli_style::Render for Report {
    fn human(
        &self,
        mut out: &mut dyn Write,
        _stderr: &mut dyn Write,
        terminal: tmt_cli_style::Terminal,
        _stderr_terminal: tmt_cli_style::Terminal,
    ) -> io::Result<()> {
        match self {
            Report::List(listing) if listing.terminals.is_empty() => {
                writeln!(out, "{} has no extra terminals.", listing.member)
            }
            Report::List(listing) => write_list(&mut out, terminal, listing),
            // Core already dropped control, bidi and hidden characters from the screen.
            Report::Screen { text, .. } => writeln!(out, "{text}"),
            Report::Sent(resource) if resource["state"] == "typed" => {
                writeln!(
                    out,
                    "Typed into {REFERENCE_PREFIX}{}.",
                    resource["terminalId"].as_str().unwrap_or("")
                )
            }
            Report::Sent(resource) => writeln!(
                out,
                "Waiting for the person to Allow or Deny (up to 10 minutes); the answer arrives as the result of request {}.",
                resource["sendId"].as_str().unwrap_or("")
            ),
        }
    }

    fn json(&self, out: &mut dyn Write) -> io::Result<()> {
        match self {
            Report::List(Listing { resource, .. })
            | Report::Screen { resource, .. }
            | Report::Sent(resource) => {
                writeln!(out, "{resource}")
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn report(terminals: Vec<Terminal>) -> Listing {
        Listing {
            member: "worker".into(),
            resource: serde_json::Value::Null,
            terminals,
            now_ms: 600_000,
        }
    }

    fn terminal(id: &str, busy: bool, program: Option<&str>, name: Option<&str>) -> Terminal {
        Terminal {
            terminal_id: id.into(),
            busy,
            created_ms: 0,
            name: name.map(Into::into),
            shell: Some("zsh".into()),
            program: program.map(Into::into),
        }
    }

    #[test]
    fn terminals_list_with_what_runs_and_the_reference_a_message_uses() {
        let mut output = Vec::new();
        write_list(
            &mut output,
            tmt_cli_style::Terminal::PLAIN,
            &report(vec![
                terminal("term_a", false, None, Some("build")),
                terminal("term_b", true, Some("cargo"), None),
            ]),
        )
        .unwrap();
        assert_eq!(
            String::from_utf8(output).unwrap(),
            "TERMINALS 2\n  build  idle zsh    10m ago  tmt/terminal/term_a\n  -      busy cargo  10m ago  tmt/terminal/term_b\n"
        );
    }
}
