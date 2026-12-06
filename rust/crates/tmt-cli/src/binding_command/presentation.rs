//! Public projections deliberately omit binding markers and process evidence.
//! Human output follows design/cli-style.md: `ls` is agent-first, with a state
//! mark, the name, one `driver:identifier` address and the working folder.

use super::{ListedRow, Report};
use crate::output::identity_document;
use serde_json::{Value, json};
use std::{
    io::{self, Write},
    path::Path,
};
use tmt_adapters::host::PaneRefresh;
use tmt_cli_style::{
    Terminal, Token,
    list::{self, Section},
    mark::Mark,
    message,
    table::{Cell, Column, Table},
    value,
};
use tmt_core::{
    binding::{
        IdentityPresence, Presence,
        session::{HarnessId, RememberedSession, RuntimeState},
    },
    driver::descriptor::{self, Support},
    endpoint::PaneObservation,
    host::HostKind,
    identity::{Identity, Lifetime},
};

fn pane_document(pane: &PaneObservation) -> Value {
    let mut value = json!({"id": pane.id, "command": pane.command});
    if let Some(target) = &pane.target {
        value["target"] = target.clone().into();
    }
    if let Some(cwd) = &pane.cwd {
        value["cwd"] = cwd.clone().into();
    }
    // Absent, never null, when the host did not observe a location.
    if let Some(location) = &pane.location {
        let mut place = json!({"host": location.host});
        for (key, part) in [("session", &location.session), ("window", &location.window)] {
            if let Some(part) = part {
                place[key] = part.clone().into();
            }
        }
        value["location"] = place;
    }
    // Absent, never null, when the host reports no agent name for the pane.
    if let Some(agent_name) = &pane.agent_name {
        value["agentName"] = agent_name.clone().into();
    }
    value
}

fn bound_document(identity: &Identity, pane: &str) -> Value {
    json!({"bound": true, "id": identity.id, "name": identity.name,
        "pane": pane, "lifetime": identity.lifetime.as_str()})
}

fn presence_document(row: &IdentityPresence) -> Value {
    let mut value = identity_document(&row.identity);
    value["presence"] = row.presence.as_str().into();
    value["pane"] = row.pane.as_ref().map(|pane| pane.id.clone()).into();
    value["command"] = row
        .pane
        .as_ref()
        .map_or("", |pane| pane.command.as_str())
        .into();
    if let Some(pane) = &row.pane {
        let details = pane_document(pane);
        for key in ["target", "cwd", "location", "agentName"] {
            if let Some(detail) = details.get(key) {
                value[key] = detail.clone();
            }
        }
    }
    value
}

pub(super) fn document(report: &Report) -> Value {
    match report {
        Report::Bound(result) => bound_document(
            &result.presence.identity,
            &result.presence.pane.as_ref().expect("verified binding").id,
        ),
        Report::Caller {
            pane,
            identity,
            runtime,
            unbound,
            ..
        } => {
            let mut value = identity.as_ref().map_or_else(
                || json!({"bound": false, "pane": pane}),
                |identity| bound_document(identity, pane),
            );
            if identity.is_some() {
                value["session"] = json!({"unbound":unbound});
            }
            value["interfaceKind"] = "container".into();
            value["sessionState"] = runtime.as_str().into();
            value
        }
        Report::Unbound { pane, result, .. } => json!({"unbound": true, "id": result.identity.id,
            "name": result.identity.name, "pane": pane, "lifetime": result.identity.lifetime.as_str(), "retired": result.retired}),
        Report::Removed {
            entry,
            terminals_left,
        } => {
            let mut value =
                json!({"removed": true, "identity": identity_document(&entry.identity)});
            if !terminals_left.is_empty() {
                value["terminalsLeft"] = json!(terminals_left);
            }
            value
        }
        Report::Renamed { result, pane } => json!({
            "renamed": result.changed(),
            "previousName": result.previous.name,
            "identity": identity_document(&result.identity),
            "pane": pane.as_ref().map(|(id, refresh)| json!({
                "id": id, "updated": *refresh == PaneRefresh::Updated,
            })),
        }),
        Report::Listed { rows, detected, .. } => {
            let mut document = json!({"identities": rows.iter().map(|row| {
            let mut value = presence_document(&row.presence);
            value["session"] = json!({"activity":row.activity,"unbound":row.unbound,"learning":row.learning.as_ref().map(crate::session_learning::document),"startRefusal":row.presence.binding.as_ref().and_then(|binding| binding.session.start_refusal.as_ref()).map(|refusal| refusal.reason.as_str())});
            if let Some(resume) = &row.resume {
                value["resume"] = resume.clone();
            }
            if let Some(driver) = &row.running_driver {
                value["runningDriver"] = driver.clone().into();
                if let Some(provider) = descriptor::named(driver) {
                    value["hue"] = provider.hue.as_str().into();
                }
            }
            if let Some(support) = row.driver_support {
                value["driverSupport"] = support.as_str().into();
            }
            if let Some(program) = &row.plain_program {
                value["plainProgram"] = program.as_str().into();
            }
            with_address(value, address(&row.presence, row.remembered.as_ref()))
        }).collect::<Vec<_>>()});
            // Present exactly when `--detected` was given (#4471).
            let Some(detected) = detected else {
                return document;
            };
            let identities = document["identities"].take();
            // A partial list is one document: the shared error envelope, the
            // complete members and the failed scan.
            let mut document = match detected.failure() {
                Some(failure) => {
                    let mut document = failure.document();
                    document["status"] = "partial".into();
                    document
                }
                None => json!({}),
            };
            document["identities"] = identities;
            document["detected"] = detected.document.clone();
            document
        }
        Report::Named {
            target,
            row,
            remembered,
            learning,
            activity,
            unbound,
        } => {
            let mut value = json!({"target": target, "identity": identity_document(&row.identity),
            "presence": row.presence.as_str(), "pane": row.pane.as_ref().map(pane_document)});
            value["session"] = json!({"activity":activity,"unbound":unbound,"learning":learning.as_deref().map(crate::session_learning::document),"startRefusal":row.binding.as_ref().and_then(|binding| binding.session.start_refusal.as_ref()).map(|refusal| refusal.reason.as_str())});
            with_address(value, address(row, remembered.as_ref()))
        }
        Report::Pane {
            target,
            pane,
            identity,
            ..
        } => json!({"target": target,
            "identity": identity.as_ref().map(identity_document), "pane": pane_document(pane)}),
    }
}

/// Fresh runtime evidence and the admitted session identify a running driver;
/// the address may still name a remembered driver after its process ends.
pub(super) fn running_driver(
    row: &IdentityPresence,
    remembered: Option<&RememberedSession>,
    runtime: RuntimeState,
    registry: &tmt_adapters::runtime::RuntimeRegistry,
) -> Option<String> {
    if row.presence != Presence::Active || row.pane.is_none() || runtime != RuntimeState::Running {
        return None;
    }
    let remembered = remembered?;
    let key = row.binding.as_ref()?.session.key.as_ref()?;
    if key.provider_session.as_ref() != Some(&remembered.provider_session) {
        return None;
    }
    registry.lifecycle(&remembered.harness)?;
    Some(remembered.harness.as_str().into())
}

/// The level of the driver TMT already identifies for a row: the remembered
/// session's harness, else the preferred harness, else, for a live pane, the
/// built-in driver whose executable is exactly the foreground command. Advisory
/// like `driver`: it needs no liveness for a remembered harness, adds no probe,
/// and a harness that is not a built-in driver has no level.
pub(super) fn driver_support(
    row: &IdentityPresence,
    remembered: Option<&RememberedSession>,
    preferred: Option<&HarnessId>,
) -> Option<Support> {
    let harness = remembered.map(|session| &session.harness).or(preferred);
    let driver = match harness {
        Some(harness) => descriptor::named(harness.as_str()),
        None => row
            .pane
            .as_ref()
            .filter(|_| row.presence == Presence::Active)
            .and_then(|pane| descriptor::for_executable(&pane.command)),
    };
    driver.map(|driver| driver.support)
}

/// Additive `address`/`driver` keys, full values; existing keys keep their order.
fn with_address(mut value: Value, address: Option<Address>) -> Value {
    value["address"] = address.as_ref().map(Address::full).into();
    value["driver"] = address.map(|address| address.driver).into();
    value
}

#[cfg(test)]
mod caller_tests;
#[cfg(test)]
mod list_tests;
#[cfg(test)]
mod rename_tests;

/// Foreground commands that mean a bound pane has no agent in it. A pane
/// running anything else is treated as an agent, even one started without
/// `tmt run`, whose runtime state TMT cannot see.
const SHELLS: &[&str] = &["sh", "bash", "zsh", "fish", "dash", "ksh", "tcsh", "nu"];

fn is_shell(command: &str) -> bool {
    // A login shell reports itself with a leading dash (`-zsh`).
    SHELLS.contains(&command.strip_prefix('-').unwrap_or(command))
}

/// What a row's leading mark says.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
enum State {
    /// An agent is running in the bound pane.
    Running,
    /// The bound pane has only a shell in it.
    Shell,
    /// No live pane.
    Offline,
}

impl State {
    fn mark(self) -> Mark {
        match self {
            Self::Running => Mark::Running,
            Self::Shell => Mark::Idle,
            Self::Offline => Mark::Offline,
        }
    }
}

fn running(row: &IdentityPresence) -> bool {
    row.binding
        .as_ref()
        .is_some_and(|binding| binding.session.state == RuntimeState::Running)
}

fn state(row: &IdentityPresence) -> State {
    match (&row.presence, &row.pane) {
        (Presence::Active, Some(pane)) if running(row) || !is_shell(&pane.command) => {
            State::Running
        }
        (Presence::Active, Some(_)) => State::Shell,
        _ => State::Offline,
    }
}

/// Where an agent lives: its driver's session when TMT knows it, otherwise
/// the tmux pane. Human output shortens the identifier; JSON keeps it whole.
#[derive(Debug, Clone, PartialEq, Eq)]
struct Address {
    driver: String,
    identifier: String,
}

impl Address {
    fn full(&self) -> String {
        format!("{}:{}", self.driver, self.identifier)
    }

    fn short(&self) -> String {
        value::address(&self.driver, &self.identifier)
    }
}

fn address(row: &IdentityPresence, remembered: Option<&RememberedSession>) -> Option<Address> {
    let session = |session: &RememberedSession| Address {
        driver: session.harness.as_str().into(),
        identifier: session.provider_session.as_str().into(),
    };
    // An active row's pane is on its binding's host.
    let live = row
        .pane
        .as_ref()
        .zip(row.binding.as_ref())
        .filter(|_| row.presence == Presence::Active);
    // A running agent's own session, only when the binding observed that
    // session: Codex may start before it discloses its thread.
    let observed = row
        .binding
        .as_ref()
        .and_then(|binding| binding.session.key.as_ref())
        .and_then(|key| key.provider_session.as_ref());
    match (live, remembered) {
        (Some(_), Some(remembered))
            if running(row) && observed == Some(&remembered.provider_session) =>
        {
            Some(session(remembered))
        }
        (Some((pane, binding)), _) => Some(Address {
            driver: binding.server.host.as_str().into(),
            identifier: binding
                .server
                .host
                .pane_address(&pane.id, pane.target.as_deref())
                .into(),
        }),
        (None, Some(remembered)) => Some(session(remembered)),
        (None, None) => None,
    }
}

/// `tmt resume` with the name as exactly one shell word. A name that starts with a dash follows
/// `--`, because quoting alone does not stop option parsing.
fn resume_command(name: &str) -> String {
    let word = crate::output::shell_word(name);
    if name.starts_with('-') {
        format!("tmt resume -- {word}")
    } else {
        format!("tmt resume {word}")
    }
}

/// The trailing action, only where one is possible.
fn action(row: &IdentityPresence, remembered: Option<&RememberedSession>) -> Option<String> {
    let state = state(row);
    match remembered {
        Some(session) if session.stale_at_ms.is_some() => Some("stale".into()),
        Some(_) if state != State::Running => Some(format!(
            "{} {}",
            Mark::Resumable.glyph(tmt_cli_style::Glyphs::current()),
            resume_command(&row.identity.name)
        )),
        _ => (state == State::Shell).then(|| "shell".into()),
    }
}

/// Advice on live rows of a host with agent names. TMT sets the agent name
/// and never imports it into the identity, so a host's name that differs is
/// repaired by an explicit `tmt this`, which replaces it. It never names the
/// pane label.
fn agent_name_advice(rows: &[ListedRow]) -> Vec<(String, String)> {
    let mut advice = Vec::new();
    for row in rows {
        let presence = &row.presence;
        let (Some(pane), Some(binding)) = (&presence.pane, &presence.binding) else {
            continue;
        };
        let HostKind::External(host) = binding.server.host else {
            continue;
        };
        if presence.presence != Presence::Active {
            continue;
        }
        let name = &presence.identity.name;
        let word = crate::output::shell_word(name);
        if let Some(agent_name) = pane.agent_name.as_ref().filter(|agent| *agent != name) {
            advice.push((
                format!(
                    "{name}'s agent has the {} agent name {agent_name}, not {name}",
                    host.as_str()
                ),
                format!("In {word}'s pane run: tmt this {word}"),
            ));
        }
    }
    advice
}

fn folder(pane: Option<&PaneObservation>, home: Option<&Path>) -> String {
    pane.and_then(|pane| pane.cwd.as_deref())
        .map_or_else(String::new, |cwd| value::home_path(Path::new(cwd), home))
}

const COLUMNS: [Column; 4] = [Column::Fixed, Column::Name, Column::Fixed, Column::Detail];

fn row_cells(row: &ListedRow, home: Option<&Path>) -> [Cell; 4] {
    let presence = &row.presence;
    let mark = state(presence).mark();
    let address = address(presence, row.remembered.as_ref());
    [
        Cell::styled(mark.glyph(tmt_cli_style::Glyphs::current()), mark.token()),
        presence.identity.name.as_str().into(),
        address.map_or_else(
            || Cell::styled("-", Token::Dim),
            |address| Cell::styled(address.short(), crate::driver_style::token(&address.driver)),
        ),
        folder(presence.pane.as_ref(), home).into(),
    ]
}

fn write_listing(
    output: &mut impl Write,
    terminal: Terminal,
    rows: &[ListedRow],
    all: bool,
    detected: Option<&DetectedSection>,
    home: Option<&Path>,
) -> io::Result<()> {
    if rows.is_empty() {
        writeln!(output, "No identities found.")?;
        message::hint(output, terminal, "tmt name <name>")?;
        return match detected {
            Some(detected) => {
                writeln!(output)?;
                detected.write(output, terminal)
            }
            None => Ok(()),
        };
    }
    let mut built = Vec::new();
    for (title, lifetime) in [
        ("saved", Lifetime::Saved),
        ("temporary", Lifetime::Temporary),
    ] {
        let mut members: Vec<&ListedRow> = rows
            .iter()
            .filter(|row| row.presence.identity.lifetime == lifetime)
            .collect();
        if members.is_empty() {
            continue;
        }
        members.sort_by(|a, b| {
            a.presence
                .identity
                .canonical_name
                .cmp(&b.presence.identity.canonical_name)
        });
        let mut table = Table::new(&COLUMNS);
        let mut folded = Vec::new();
        for row in &members {
            match action(&row.presence, row.remembered.as_ref()) {
                Some(action) => {
                    table.row_with_action(row_cells(row, home), &action);
                }
                // Offline with nothing to do: one line for all of them.
                None if !all && state(&row.presence) == State::Offline => {
                    folded.push(row.presence.identity.name.as_str());
                }
                // A basic driver reports no activity or model; say so, so the
                // missing detail never reads as idle.
                None if row.driver_support == Some(Support::Basic)
                    && state(&row.presence) == State::Running =>
                {
                    table.row_with_note(row_cells(row, home), Support::Basic.as_str());
                }
                None => {
                    table.row(row_cells(row, home));
                }
            }
        }
        let note = (!folded.is_empty()).then(|| format!("offline: {}", folded.join(" · ")));
        built.push((title, members.len(), table, note));
    }
    let mut sections: Vec<Section<'_>> = built
        .iter()
        .map(|(title, count, table, note)| Section {
            title,
            count: Some(*count),
            rows: table.clone(),
            note: note.as_deref(),
            hint: None,
        })
        .collect();
    if let Some(detected) = detected {
        sections.push(detected.section());
    }
    list::write(output, terminal, &sections)
}

/// The `DETECTED` section: panes no stored binding holds, in scan order.
/// Each row is a dim `?`, the host's target, the agent name as dim display
/// text in the address column, and the folder. Every display string is
/// escaped by the table.
struct DetectedSection {
    rows: Table,
    count: usize,
    /// The sources that are not `ok`, such as `herdr: unknown (timeout)`.
    note: Option<String>,
    /// One guarded add per adoptable row; the name stays a placeholder.
    adds: Vec<String>,
}

fn detected_section(document: &Value, home: Option<&Path>) -> DetectedSection {
    let text = |value: &Value| value.as_str().unwrap_or_default().to_owned();
    let candidates = document["candidates"]
        .as_array()
        .map_or(&[][..], Vec::as_slice);
    let mut rows = Table::new(&COLUMNS);
    let mut adds = Vec::new();
    for row in candidates {
        let target = row["target"]
            .as_str()
            .or(row["pane"].as_str())
            .unwrap_or("-");
        let folder = match row["display"]["cwd"].as_str() {
            Some(cwd) if !cwd.is_empty() => value::home_path(Path::new(cwd), home),
            _ => String::new(),
        };
        let cells = [
            Cell::styled("?", Token::Dim),
            target.into(),
            Cell::styled(text(&row["display"]["agentName"]), Token::Dim),
            folder.into(),
        ];
        match (row["expect"].as_str(), row["socket"].as_str()) {
            (Some(digest), Some(socket)) if row["adoptable"] == true => {
                rows.row(cells);
                let pane = crate::output::shell_word(&text(&row["pane"]));
                let socket = crate::output::shell_word(socket);
                adds.push(format!(
                    "tmt add {pane} <name> --expect {digest} --socket {socket}"
                ));
            }
            _ => match row["reason"].as_str() {
                Some(reason) => {
                    rows.row_with_note(cells, reason);
                }
                None => {
                    rows.row(cells);
                }
            },
        }
    }
    let failed: Vec<String> = document["sources"]
        .as_array()
        .map_or(&[][..], Vec::as_slice)
        .iter()
        .filter(|source| source["status"] != "ok")
        .map(|source| {
            // A selection that failed before it chose a host names none.
            let host = source["host"].as_str().unwrap_or("scan");
            match source["reason"].as_str() {
                Some(reason) => format!("{host}: {} ({reason})", text(&source["status"])),
                None => format!("{host}: {}", text(&source["status"])),
            }
        })
        .collect();
    DetectedSection {
        rows,
        count: candidates.len(),
        note: (!failed.is_empty()).then(|| failed.join(" · ")),
        adds,
    }
}

impl DetectedSection {
    fn section(&self) -> Section<'_> {
        Section {
            title: "detected",
            count: Some(self.count),
            rows: self.rows.clone(),
            note: self.note.as_deref(),
            hint: None,
        }
    }

    fn write(&self, output: &mut impl Write, terminal: Terminal) -> io::Result<()> {
        list::write(output, terminal, &[self.section()])
    }

    /// After every section: the adds, then why a stale add refuses.
    fn write_adds(&self, output: &mut impl Write, terminal: Terminal) -> io::Result<()> {
        for add in &self.adds {
            message::hint(output, terminal, add)?;
        }
        if self.adds.is_empty() {
            return Ok(());
        }
        message::hint(
            output,
            terminal,
            "a changed pane refuses with PANE_CHANGED; run: tmt ls --detected",
        )
    }
}

/// Full values for one identity or pane: the tmux location and the whole
/// session identifier live here, not in the list.
fn identity_fields(
    row: &IdentityPresence,
    remembered: Option<&RememberedSession>,
) -> Vec<(&'static str, String)> {
    let dash = || "-".to_owned();
    let pane = row.pane.as_ref();
    let mut fields = vec![
        ("lifetime", row.identity.lifetime.as_str().to_owned()),
        (
            "state",
            format!(
                "{} {}",
                state(row).mark().glyph(tmt_cli_style::Glyphs::current()),
                row.presence.as_str()
            ),
        ),
        (
            "address",
            address(row, remembered).map_or_else(dash, |address| address.full()),
        ),
        ("pane", pane.map_or_else(dash, |pane| pane.id.clone())),
        (
            "target",
            pane.and_then(|pane| pane.target.clone())
                .unwrap_or_else(dash),
        ),
        (
            "cwd",
            pane.and_then(|pane| pane.cwd.clone()).unwrap_or_else(dash),
        ),
        (
            "command",
            pane.map_or_else(dash, |pane| pane.command.clone()),
        ),
    ];
    if let Some(session) = remembered {
        let mut resume = format!(
            "{}:{} ({})",
            session.harness.as_str(),
            session.provider_session.as_str(),
            session.mode.as_str()
        );
        if session.stale_at_ms.is_some() {
            resume.push_str(", stale");
        }
        fields.push(("resume", resume));
    }
    fields
}

pub(super) fn text(output: &mut impl Write, terminal: Terminal, report: &Report) -> io::Result<()> {
    match report {
        Report::Renamed { result, .. } if result.changed() => message::success(
            output,
            terminal,
            &format!(
                "Renamed {} to {}",
                result.previous.name, result.identity.name
            ),
        ),
        Report::Renamed { result, .. } => writeln!(
            output,
            "{} already has this name",
            tmt_cli_style::table::escape(&result.identity.name)
        ),
        Report::Bound(result) => message::success(
            output,
            terminal,
            &format!(
                "Bound {} identity '{}' on pane {}",
                result.presence.identity.lifetime.as_str(),
                result.presence.identity.name,
                result
                    .presence
                    .pane
                    .as_ref()
                    .map(|pane| HostKind::label(&pane.id, pane.target.as_deref()))
                    .expect("verified binding")
            ),
        ),
        Report::Caller {
            label: pane,
            identity: Some(identity),
            ..
        } => writeln!(
            output,
            "{} ({}) on pane {pane}",
            identity.name,
            identity.lifetime.as_str()
        ),
        Report::Caller {
            label: pane,
            identity: None,
            ..
        } => {
            writeln!(output, "Pane {pane} is unbound")?;
            message::hint(output, terminal, "tmt name <name>")
        }
        Report::Unbound {
            label: pane,
            result,
            ..
        } => message::success(
            output,
            terminal,
            &format!(
                "Unbound '{}' from pane {pane}; identity {}",
                result.identity.name,
                if result.retired {
                    "retired"
                } else {
                    "saved offline"
                }
            ),
        ),
        Report::Removed {
            entry,
            terminals_left,
        } => {
            message::success(
                output,
                terminal,
                &format!(
                    "Removed identity '{}'; exchanges are retained",
                    entry.identity.name
                ),
            )?;
            if terminals_left.is_empty() {
                return Ok(());
            }
            message::warning(
                output,
                terminal,
                &format!(
                    "its terminals {} were still running; each ends once its member is gone",
                    terminals_left.join(", ")
                ),
                None,
            )
        }
        Report::Listed {
            rows,
            scope,
            detected,
            ..
        } => {
            let home = std::env::var_os("HOME").map(std::path::PathBuf::from);
            let detected = detected
                .as_ref()
                .map(|detected| detected_section(&detected.document, home.as_deref()));
            write_listing(
                output,
                terminal,
                rows,
                scope.all,
                detected.as_ref(),
                home.as_deref(),
            )?;
            if let Some(detected) = &detected {
                detected.write_adds(output, terminal)?;
            }
            // A name kept from before a host's driver was approved that now
            // reads as one of its pane targets.
            match rows
                .iter()
                .find(|row| tmt_core::names::names_pane_target(&row.presence.identity.name))
            {
                Some(row) => message::hint(
                    output,
                    terminal,
                    &format!(
                        "{} reads as a pane target; rename it: tmt mv {} <name>",
                        row.presence.identity.name,
                        crate::output::shell_word(&row.presence.identity.name)
                    ),
                ),
                None => Ok(()),
            }?;
            for row in rows {
                if let Some(learning) = &row.learning {
                    message::warning(
                        output,
                        terminal,
                        &learning.warning(Some(&row.presence.identity.name)),
                        Some(&learning.next_step),
                    )?;
                }
            }
            for (what, fix) in agent_name_advice(rows) {
                message::warning(output, terminal, &what, Some(&fix))?;
            }
            Ok(())
        }
        Report::Named {
            row,
            remembered,
            learning,
            ..
        } => {
            tmt_cli_style::detail::write(
                output,
                terminal,
                &row.identity.name,
                &identity_fields(row, remembered.as_ref()),
            )?;
            if let Some(learning) = learning {
                message::warning(
                    output,
                    terminal,
                    &learning.warning(None),
                    Some(&learning.next_step),
                )?;
            }
            Ok(())
        }
        Report::Pane {
            pane,
            identity,
            remembered,
            ..
        } => match identity {
            Some(identity) => {
                let row = IdentityPresence {
                    identity: identity.clone(),
                    presence: Presence::Active,
                    pane: Some(pane.clone()),
                    binding: None,
                };
                tmt_cli_style::detail::write(
                    output,
                    terminal,
                    &identity.name,
                    &identity_fields(&row, remembered.as_ref()),
                )
            }
            None => {
                let label = HostKind::label(&pane.id, pane.target.as_deref());
                tmt_cli_style::detail::write(
                    output,
                    terminal,
                    label,
                    &[
                        ("target", pane.target.clone().unwrap_or_else(|| "-".into())),
                        ("cwd", pane.cwd.clone().unwrap_or_else(|| "-".into())),
                        ("command", pane.command.clone()),
                    ],
                )?;
                message::hint(output, terminal, &format!("tmt add {label} <name>"))
            }
        },
    }
}

/// Non-fatal problems after a committed change, for standard error.
pub(super) fn warnings(
    output: &mut impl Write,
    terminal: tmt_cli_style::Terminal,
    report: &Report,
) -> io::Result<()> {
    match report {
        Report::Renamed {
            result,
            pane: Some((pane, PaneRefresh::Failed)),
        } => message::warning(
            output,
            terminal,
            &format!(
                "Pane {pane} still shows the previous name {}.",
                result.previous.name
            ),
            Some(&format!(
                "In pane {pane}, run: tmt this {}",
                crate::output::shell_word(&result.identity.name)
            )),
        ),
        _ => Ok(()),
    }
}

/// The host did not confirm the agent name after a committed bind or rename:
/// the cause, that the binding stays, and the fix.
pub(super) fn agent_name_warning(
    output: &mut impl Write,
    terminal: tmt_cli_style::Terminal,
    name: &str,
    error: &tmt_adapters::host::HostError,
) -> io::Result<()> {
    let (what, fix) = agent_name_text(name, error);
    message::warning(output, terminal, &what, Some(&fix))
}

/// Adds the agent-name member, or its warning, to a bind's JSON document.
pub(super) fn add_agent_name(document: &mut Value, outcome: &super::AgentNameOutcome) {
    let (member, warning) = agent_name_json(outcome);
    if let Some(member) = member {
        document["agentName"] = member;
    }
    if let Some(warning) = warning {
        document["warnings"] = json!([warning]);
    }
}

/// The JSON of a bind or rename that asked the host for the agent name: the
/// `agentName` member for a definite answer, or one `warnings` entry when
/// there was no agent yet or the outcome is unknown. `set`: the host confirmed
/// it. `not_linked`: the host has no agent names. `refused`: the host said no,
/// and the agent keeps its earlier name. An unknown outcome is never reported
/// as `set` or `refused`.
fn agent_name_json(outcome: &super::AgentNameOutcome) -> (Option<Value>, Option<Value>) {
    use tmt_adapters::host::{AgentNameRefusal, AgentNaming};
    let name = &outcome.name;
    let error = match &outcome.result {
        Ok(AgentNaming::Done) => return (Some(json!({"status": "set", "name": name})), None),
        Ok(AgentNaming::NotLinked) => return (Some(json!({"status": "not_linked"})), None),
        Err(error) => error,
    };
    let code = match AgentNameRefusal::of(error) {
        AgentNameRefusal::Refused => {
            let refused = json!({"status": "refused", "name": name, "message": error.to_string()});
            return (Some(refused), None);
        }
        AgentNameRefusal::NoAgent => "AGENT_NAME_NO_AGENT",
        AgentNameRefusal::NotReady => "AGENT_NAME_NOT_READY",
        AgentNameRefusal::Uncertain => "AGENT_NAME_UNCONFIRMED",
    };
    let (message, _) = agent_name_text(name, error);
    (None, Some(json!({"code": code, "message": message})))
}

/// The warning and its fix for an agent name the host did not confirm. A
/// definite refusal says the name was not set; any other failure says the
/// outcome is unknown, since the host may have set the name before it failed.
fn agent_name_text(name: &str, error: &tmt_adapters::host::HostError) -> (String, String) {
    use tmt_adapters::host::AgentNameRefusal;
    let name = crate::output::shell_word(name);
    match AgentNameRefusal::of(error) {
        AgentNameRefusal::Refused => (
            format!("The agent name {name} was not set: {error}. The binding stays."),
            format!("Choose a name the host takes: tmt mv {name} <name>"),
        ),
        AgentNameRefusal::NoAgent | AgentNameRefusal::NotReady => (
            format!("No agent to name yet: {error}. The binding stays."),
            format!("When the agent runs, in its pane run: tmt this {name}"),
        ),
        AgentNameRefusal::Uncertain => (
            format!(
                "TMT could not confirm the agent name {name}: {error}. The host may or may not \
                 have set it; the ls command shows the agent name the host reports. The binding stays."
            ),
            format!("To retry setting the agent name, in the agent's pane run: tmt this {name}"),
        ),
    }
}

// Source-checked command samples for the printed-command guard.
#[cfg(test)]
pub(crate) const PRINTED_HINTS: &[crate::cli_style_tests::HintSpec] = &[
    crate::cli_style_tests::HintSpec::core(
        "Choose a name the host takes: tmt mv {name} <name>",
        &[""],
        &[],
    ),
    crate::cli_style_tests::HintSpec::core(
        "When the agent runs, in its pane run: tmt this {name}",
        &[""],
        &[],
    ),
    crate::cli_style_tests::HintSpec::core(
        "To retry setting the agent name, in the agent's pane run: tmt this {name}",
        &[""],
        &[],
    ),
    crate::cli_style_tests::HintSpec::core("In {word}'s pane run: tmt this {word}", &[""], &[]),
    crate::cli_style_tests::HintSpec::core("In pane {pane}, run: tmt this {}", &[""], &[]),
    crate::cli_style_tests::HintSpec::core("tmt add {label} <name>", &[""], &[]),
    crate::cli_style_tests::HintSpec::core("tmt name <name>", &[""], &[]),
    crate::cli_style_tests::HintSpec::core(
        "tmt add {pane} <name> --expect {digest} --socket {socket}",
        &[""],
        &[
            ("{pane}", "%3"),
            (
                "{digest}",
                "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
            ),
            ("{socket}", "'/tmp/agent host.sock'"),
        ],
    ),
    crate::cli_style_tests::HintSpec::core(
        "a changed pane refuses with PANE_CHANGED; run: tmt ls --detected",
        &[""],
        &[],
    ),
    crate::cli_style_tests::HintSpec::core(
        "{} reads as a pane target; rename it: tmt mv {} <name>",
        &[""],
        &[],
    ),
    crate::cli_style_tests::HintSpec::core("tmt resume {word}", &[""], &[]),
    crate::cli_style_tests::HintSpec::core("tmt resume -- {word}", &[""], &[]),
];
