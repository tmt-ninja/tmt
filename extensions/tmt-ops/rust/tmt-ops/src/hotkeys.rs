//! `tmt ops hotkeys`: tmux prefix keys that open the board. The bindings
//! live in an Ops-owned file. The user controls whether to source it from
//! their tmux configuration.

mod panes;
pub(crate) use panes::{Registration, swap_herdr};

use crate::{
    config::{Config, DriverKey, DriverKeys, KeyAction, KeyDriver},
    consent::{Consent, ask},
    core::{Core, SquadError},
    effects, runner,
};
use serde_json::{Value, json};
use std::{
    ffi::OsString,
    fs, io,
    path::{Path, PathBuf},
    time::Duration,
};

/// Notes that mark squad's own bindings in `list-keys`.
const NOTE: &str = "tmt ops";
const FORMER_NOTE: &str = "tmt squad";
const FORMER_MARK: &str = "# tmt squad hotkeys";
const MARK: &str = "# tmt ops hotkeys";
const FILE: &str = "ops.tmux.conf";
const FORMER_FILE: &str = "squad.tmux.conf";
const GENERATED: &str =
    "# tmt ops hotkeys: generated; `tmt ops hotkeys install` replaces this file.";

fn owned_note(note: &str) -> bool {
    [NOTE, FORMER_NOTE].iter().any(|prefix| {
        note.strip_prefix(prefix)
            .is_some_and(|suffix| suffix.starts_with(' '))
    })
}

fn failed(code: &str, message: impl Into<String>) -> SquadError {
    SquadError::new(code, message)
}

/// The stable command to record: the first `tmt` on PATH that resolves to
/// the running executable (for example `~/.local/bin/tmt`), so an upgrade
/// that moves the release does not strand the bindings.
pub fn launcher(executable: &Path, search: Option<OsString>) -> PathBuf {
    let Ok(target) = fs::canonicalize(executable) else {
        return executable.to_path_buf();
    };
    search
        .iter()
        .flat_map(std::env::split_paths)
        .map(|directory| directory.join("tmt"))
        .find(|candidate| fs::canonicalize(candidate).is_ok_and(|resolved| resolved == target))
        .unwrap_or_else(|| executable.to_path_buf())
}

/// A path as one single-quoted shell and tmux word. Paths that would need
/// escaping (quotes, `#`, `$`, `\`, control characters) are refused.
fn quoted(path: &Path) -> Result<String, SquadError> {
    let text = path
        .to_str()
        .filter(|text| {
            path.is_absolute()
                && !text
                    .chars()
                    .any(|c| c.is_control() || "'\"#$\\".contains(c))
        })
        .ok_or_else(|| {
            failed(
                "SQUAD_ACTION_REFUSED",
                format!(
                    "{} cannot be written into tmux configuration safely; use a plain absolute path.",
                    path.display()
                ),
            )
        })?;
    Ok(format!("'{text}'"))
}

/// The squad-owned tmux file: every line is generated.
pub(crate) fn bindings(keys: &DriverKeys, launcher: &Path) -> Result<String, SquadError> {
    let tmt = quoted(launcher)?;
    let mut output = format!("{GENERATED}\n# launcher {tmt}\n");
    for (slot, binding) in keys.entries() {
        let command = invocation_slot(slot);
        let table = if binding.prefix { "" } else { "-T root " };
        let action = match binding.action {
            KeyAction::Popup => {
                format!("display-popup -E -w 90% -h 85% \"exec {tmt} ops ui --popup\"")
            }
            KeyAction::Split => format!("split-window -h \"exec {tmt} ops ui\""),
            KeyAction::Back => format!("run-shell \"{tmt} ops squad back\""),
            KeyAction::Lead => {
                format!("run-shell \"TMUX_PANE=#{{pane_id}} {tmt} ops squad jump --lead\"")
            }
            KeyAction::GoToBoard | KeyAction::Command(_) => {
                format!(
                    "run-shell -b \"TMUX_PANE=#{{pane_id}} {tmt} ops hotkeys invoke {command}\""
                )
            }
        };
        output.push_str(&format!(
            "bind-key -N \"{NOTE} {slot}\" {table}{} {action}\n",
            binding.key
        ));
    }
    Ok(output)
}

/// The line the user can add to their tmux configuration.
pub fn owned_line(file: &Path) -> Result<String, SquadError> {
    Ok(format!("source-file -q {} {MARK}", quoted(file)?))
}

/// The files tmux 3.x loads, in its order (observed with 3.7: all that exist).
pub fn candidates(home: &Path, xdg: Option<&Path>) -> Vec<PathBuf> {
    let mut paths = vec![home.join(".tmux.conf")];
    if let Some(xdg) = xdg.filter(|xdg| xdg.is_absolute()) {
        paths.push(xdg.join("tmux/tmux.conf"));
    }
    let config = home.join(".config/tmux/tmux.conf");
    if !paths.contains(&config) {
        paths.push(config);
    }
    paths
}

fn contains_line(text: &str, line: &str) -> bool {
    text.lines().any(|existing| existing == line)
}

/// Prefix-table keys a configuration text binds (`bind`/`bind-key`).
fn file_keys(text: &str) -> Vec<(bool, String, String)> {
    let mut found = Vec::new();
    for line in text.lines() {
        let mut words = line.split_whitespace();
        if !matches!(words.next(), Some("bind" | "bind-key")) {
            continue;
        }
        let mut table = "prefix".to_owned();
        while let Some(word) = words.next() {
            match word {
                "-T" => table = words.next().unwrap_or_default().to_owned(),
                "-N" => {
                    // A quoted note may span words.
                    let note = words.next().unwrap_or_default();
                    if note.starts_with('"') && !(note.len() > 1 && note.ends_with('"')) {
                        for rest in words.by_ref() {
                            if rest.ends_with('"') {
                                break;
                            }
                        }
                    }
                }
                "-n" => table = "root".into(),
                flag if flag.starts_with('-') && flag.len() > 1 => {}
                key => {
                    if matches!(table.as_str(), "prefix" | "root") {
                        found.push((
                            table == "prefix",
                            key.trim_matches('"').to_owned(),
                            line.trim().to_owned(),
                        ));
                    }
                    break;
                }
            }
        }
    }
    found
}

#[derive(Debug, PartialEq, Eq)]
struct LiveKey {
    prefix: bool,
    key: String,
    note: String,
    command: String,
}

impl LiveKey {
    fn matches(&self, binding: &DriverKey) -> bool {
        self.prefix == binding.prefix && self.key == binding.key
    }
}

/// Join the live command and note listings, including root-table bindings.
fn parse_keys(prefix: bool, notes: &str, commands: &str) -> Vec<LiveKey> {
    let table = if prefix { "-T prefix" } else { "-T root" };
    let notes: std::collections::BTreeMap<&str, &str> = notes
        .lines()
        .filter_map(|line| {
            let (key, note) = line.trim_start().split_once(char::is_whitespace)?;
            Some((key, note.trim()))
        })
        .collect();
    commands
        .lines()
        .filter_map(|line| {
            let (_, bound) = line.split_once(table)?;
            let (key, command) = bound.trim_start().split_once(char::is_whitespace)?;
            Some(LiveKey {
                prefix,
                key: key.to_owned(),
                note: notes.get(key).copied().unwrap_or_default().to_owned(),
                command: command.trim().to_owned(),
            })
        })
        .collect()
}

fn server_keys(socket: &str) -> Result<Vec<LiveKey>, SquadError> {
    let mut live = Vec::new();
    for (prefix, table) in [(true, "prefix"), (false, "root")] {
        let notes = tmux(socket, &["list-keys", "-N", "-P", "", "-T", table])?;
        let commands = tmux(socket, &["list-keys", "-T", table])?;
        live.extend(parse_keys(prefix, &notes, &commands));
    }
    Ok(live)
}

fn tmux(socket: &str, args: &[&str]) -> Result<String, SquadError> {
    let mut argv: Vec<OsString> = vec!["-S".into(), socket.into()];
    argv.extend(args.iter().map(OsString::from));
    let finished = runner::run(
        Path::new("tmux"),
        &argv,
        b"",
        Duration::from_secs(5),
        1024 * 1024,
    )
    .map_err(|_| failed("SQUAD_ACTION_FAILED", "tmux did not respond."))?;
    if !finished.success {
        return Err(failed(
            "SQUAD_ACTION_FAILED",
            format!("tmux {} failed.", args.join(" ")),
        ));
    }
    Ok(String::from_utf8_lossy(&finished.stdout).into_owned())
}

/// Existing bindings of this chord that belong to the user.
fn bound(binding: &DriverKey, files: &[(PathBuf, String)], server: &[LiveKey]) -> Vec<String> {
    let table = if binding.prefix { "prefix" } else { "root" };
    let key = &binding.key;
    let mut found = Vec::new();
    for (path, text) in files {
        for (prefix, bound, line) in file_keys(text) {
            if prefix == binding.prefix && &bound == key {
                found.push(format!("{table} {key} in {}: {line}", path.display()));
            }
        }
    }
    for live in server {
        if live.matches(binding) && !owned_note(&live.note) {
            found.push(format!(
                "{table} {key} on the running server: {}",
                live.command
            ));
        }
    }
    found
}

fn stale_key(keys: &DriverKeys, live: &LiveKey) -> bool {
    owned_note(&live.note) && !keys.entries().any(|(_, binding)| live.matches(binding))
}

fn unbind(socket: &str, live: &LiveKey) -> Result<(), SquadError> {
    let table = if live.prefix { "prefix" } else { "root" };
    tmux(socket, &["unbind-key", "-T", table, &live.key]).map(|_| ())
}

fn collisions(keys: &DriverKeys, files: &[(PathBuf, String)], server: &[LiveKey]) -> Vec<String> {
    keys.entries()
        .flat_map(|(_, binding)| bound(binding, files, server))
        .collect()
}

fn read(path: &Path) -> Result<Option<Vec<u8>>, SquadError> {
    match fs::read(path) {
        Ok(bytes) => Ok(Some(bytes)),
        Err(error) if error.kind() == std::io::ErrorKind::NotFound => Ok(None),
        Err(error) => Err(failed(
            "SQUAD_ACTION_FAILED",
            format!("Could not read {}: {error}", path.display()),
        )),
    }
}

/// Reads generated bindings without accepting a symlink or another file type.
fn read_generated(path: &Path) -> Result<Option<Vec<u8>>, SquadError> {
    let refuse = || {
        failed(
            "SQUAD_ACTION_REFUSED",
            format!(
                "{} must be a regular file generated by Ops.",
                path.display()
            ),
        )
    };
    match fs::symlink_metadata(path) {
        Ok(metadata) if metadata.is_file() => read(path)?.map_or(Ok(None), |bytes| {
            if bytes.is_empty() || bytes.starts_with(GENERATED.as_bytes()) {
                Ok(Some(bytes))
            } else {
                Err(refuse())
            }
        }),
        Ok(_) => Err(refuse()),
        Err(error) if error.kind() == io::ErrorKind::NotFound => Ok(None),
        Err(error) => Err(failed(
            "SQUAD_ACTION_FAILED",
            format!("Could not inspect {}: {error}", path.display()),
        )),
    }
}

/// Atomically replaces the generated file, with an admission check at publication.
fn publish(path: &Path, expected: Option<&[u8]>, text: &str) -> Result<(), SquadError> {
    let mut refusal = None;
    let result = crate::cache::replace_if(path, text.as_bytes(), || {
        refusal = match read_generated(path) {
            Ok(bytes) if bytes.as_deref() == expected => return Ok(()),
            Ok(_) => Some(failed(
                "SQUAD_CONFIG_CHANGED",
                format!(
                    "{} changed after the plan was shown. Run the command again.",
                    path.display()
                ),
            )),
            Err(error) => Some(error),
        };
        Err(io::Error::other("hotkey file changed"))
    });
    result.map_err(|error| {
        refusal.unwrap_or_else(|| failed(
            "SQUAD_ACTION_FAILED",
            format!("Could not write {}: {error}. See hotkeys install --print for the setup instructions.", path.display()),
        ))
    })
}

/// Everything a command needs to plan: the files, the keys and the texts.
struct Plan {
    keys: DriverKeys,
    squad_file: PathBuf,
    former_file: PathBuf,
    former_line: String,
    bindings: String,
    line: String,
    candidates: Vec<(PathBuf, Option<Vec<u8>>)>,
    target: PathBuf,
    socket: Option<String>,
    /// Prefix bindings on the running server, read only.
    server: Vec<LiveKey>,
    /// Where the user already binds the default `back` key, which squad then
    /// leaves out.
    skipped: Vec<String>,
}

impl Plan {
    /// The user's tmux files that exist, as text.
    fn files(&self) -> Vec<(PathBuf, String)> {
        self.candidates
            .iter()
            .filter_map(|(path, bytes)| Some((path.clone(), text(&Some(bytes.clone()?)))))
            .collect()
    }
}

fn plan(core: &Core, config: &Config, explicit: Option<&Path>) -> Result<Plan, SquadError> {
    let mut keys = config.driver_keys(KeyDriver::Tmux)?;
    let squad_file = config
        .path()
        .parent()
        .ok_or_else(|| failed("SQUAD_CONFIG_INVALID", "ops.toml has no directory."))?
        .join(FILE);
    let former_file = squad_file.with_file_name(FORMER_FILE);
    let former_line = format!("source-file -q {} {FORMER_MARK}", quoted(&former_file)?);
    let tmt = launcher(core.executable(), std::env::var_os("PATH"));
    let home = std::env::var_os("HOME")
        .map(PathBuf::from)
        .filter(|home| home.is_absolute())
        .ok_or_else(|| failed("SQUAD_ACTION_REFUSED", "HOME must be an absolute path."))?;
    let xdg = std::env::var_os("XDG_CONFIG_HOME").map(PathBuf::from);
    let mut paths = candidates(&home, xdg.as_deref());
    if let Some(explicit) = explicit {
        if !explicit.is_absolute() {
            return Err(failed(
                "SQUAD_ACTION_REFUSED",
                "--config must be an absolute path.",
            ));
        }
        paths.retain(|path| path != explicit);
        paths.insert(0, explicit.to_path_buf());
    }
    let candidates = paths
        .into_iter()
        .map(|path| Ok((path.clone(), read(&path)?)))
        .collect::<Result<Vec<_>, SquadError>>()?;
    let target = match explicit {
        Some(explicit) => explicit.to_path_buf(),
        None => candidates
            .iter()
            .find(|(_, bytes)| bytes.is_some())
            .map_or_else(|| home.join(".tmux.conf"), |(path, _)| path.clone()),
    };
    let socket = effects::tmux_socket();
    let server = match &socket {
        Some(socket) => server_keys(socket)?,
        None => Vec::new(),
    };
    let mut plan = Plan {
        bindings: String::new(),
        line: owned_line(&squad_file)?,
        keys: keys.clone(),
        squad_file,
        former_file,
        former_line,
        candidates,
        target,
        socket,
        server,
        skipped: Vec::new(),
    };
    plan.skipped = give_way(&mut keys, &plan.files(), &plan.server);
    plan.bindings = bindings(&keys, &tmt)?;
    plan.keys = keys;
    Ok(plan)
}

/// The default back key never takes a key the user already binds: it is left
/// out, and the bindings that hold it are returned. A chosen key stays, and
/// install refuses it as a collision instead.
fn give_way(keys: &mut DriverKeys, files: &[(PathBuf, String)], server: &[LiveKey]) -> Vec<String> {
    let Some(back) = keys.back.as_ref().filter(|_| !keys.back_chosen) else {
        return Vec::new();
    };
    let found = bound(back, files, server);
    if !found.is_empty() {
        keys.back = None;
    }
    found
}

fn text(bytes: &Option<Vec<u8>>) -> String {
    bytes
        .as_deref()
        .map(|bytes| String::from_utf8_lossy(bytes).into_owned())
        .unwrap_or_default()
}

fn keys_json(keys: &DriverKeys) -> Value {
    let key = |binding: &Option<DriverKey>| binding.as_ref().map(|binding| binding.key.clone());
    let mut document =
        json!({"popup": key(&keys.popup), "pane": key(&keys.pane), "back": key(&keys.back)});
    if let Some(lead) = &keys.lead {
        document["lead"] = json!(lead.key);
    }
    document
}
pub fn install(
    core: &Core,
    config: &Config,
    explicit: Option<&Path>,
    print: bool,
    consent: Consent,
) -> Result<Value, SquadError> {
    let plan = plan(core, config, explicit)?;
    let user_config_exists = plan
        .candidates
        .iter()
        .any(|(path, bytes)| path == &plan.target && bytes.is_some());
    let initial_collisions = collisions(&plan.keys, &plan.files(), &plan.server);
    let mut document = json!({
        "target": plan.target,
        "targetExists": user_config_exists,
        "line": plan.line,
        "squadFile": plan.squad_file,
        "bindings": plan.bindings,
        "keys": keys_json(&plan.keys),
        "loadsRunningServer": plan.socket.is_some(),
        "collisions": initial_collisions,
        "skipped": plan.skipped,
    });
    if print {
        return Ok(document);
    }
    if !initial_collisions.is_empty() {
        return Err(taken(&initial_collisions));
    }
    let previous = read_generated(&plan.squad_file)?;
    let current = previous.as_deref() == Some(plan.bindings.as_bytes());
    let on_server = plan.socket.as_ref().is_none_or(|_| {
        plan.keys.entries().all(|(_, key)| {
            plan.server
                .iter()
                .any(|live| live.matches(key) && owned_note(&live.note))
        }) && !plan.server.iter().any(|live| stale_key(&plan.keys, live))
    });
    document["installed"] = json!(true);
    document["changed"] = json!(!current || !on_server);
    if current && on_server {
        return Ok(document);
    }
    let summary = format!(
        "tmt ops hotkeys will write {}.\n  For future tmux sessions, add this line to {}:\n    {}{}",
        plan.squad_file.display(),
        plan.target.display(),
        plan.line,
        if plan.socket.is_some() {
            "\n  Ops will load its generated bindings into the running server."
        } else {
            ""
        }
    ) + &skipped_text(&plan.skipped);
    ask(consent, &summary, "Install these tmux hotkeys?")?;
    let mut files = Vec::new();
    for (path, _) in &plan.candidates {
        if let Some(bytes) = read(path)? {
            files.push((path.clone(), text(&Some(bytes))));
        }
    }
    let live = plan.socket.as_deref().map(server_keys).transpose()?;
    let collisions = collisions(&plan.keys, &files, live.as_deref().unwrap_or_default());
    if !collisions.is_empty() {
        return Err(taken(&collisions));
    }
    if !current {
        publish(&plan.squad_file, previous.as_deref(), &plan.bindings)?;
    }
    if let Some(socket) = &plan.socket {
        let squad_file = plan.squad_file.to_string_lossy().into_owned();
        tmux(socket, &["source-file", &squad_file])?;
        for key in server_keys(socket)?
            .iter()
            .filter(|key| stale_key(&plan.keys, key))
        {
            unbind(socket, key)?;
        }
    }
    Ok(document)
}

/// Neutralize the generated file and unbind live keys still owned by Ops.
pub fn remove(core: &Core, config: &Config, consent: Consent) -> Result<Value, SquadError> {
    let plan = plan(core, config, None)?;
    let previous = read_generated(&plan.squad_file)?;
    let current = previous.as_deref().is_some_and(|bytes| !bytes.is_empty());
    let ours = plan.server.iter().any(|live| owned_note(&live.note));
    if !current && !ours {
        return Ok(json!({"removed": [], "unbound": [], "changed": false}));
    }
    let summary = format!(
        "tmt ops hotkeys will disable {} and unbind its keys on this server.\n  You can remove this line from your tmux configuration:\n    {}",
        plan.squad_file.display(),
        plan.line,
    );
    ask(consent, &summary, "Remove these tmux hotkeys?")?;
    if current {
        publish(&plan.squad_file, previous.as_deref(), "")?;
    }
    let mut unbound = Vec::new();
    if let Some(socket) = &plan.socket {
        for live in server_keys(socket)?
            .into_iter()
            .filter(|live| owned_note(&live.note))
        {
            unbind(socket, &live)?;
            unbound.push(live.key);
        }
    }
    let removed: Vec<_> = current.then_some(plan.squad_file).into_iter().collect();
    Ok(json!({"removed": removed, "unbound": unbound, "changed": true}))
}

/// The executable a generated file records, if any.
fn recorded(bindings: &str) -> Option<PathBuf> {
    let start = bindings
        .find("# launcher '")
        .map(|start| start + "# launcher '".len())
        .or_else(|| bindings.find("exec '").map(|start| start + "exec '".len()))?;
    let end = bindings[start..].find('\'')? + start;
    Some(PathBuf::from(&bindings[start..end]))
}

/// `show`: read-only status.
pub fn report(core: &Core, config: &Config) -> Result<Value, SquadError> {
    let plan = plan(core, config, None)?;
    let generated = read_generated(&plan.squad_file)?;
    let former = read(&plan.former_file)?;
    let installed_in: Vec<&PathBuf> = plan
        .candidates
        .iter()
        .filter(|(_, bytes)| {
            let config = text(bytes);
            (generated.as_ref().is_some_and(|bytes| !bytes.is_empty())
                && contains_line(&config, &plan.line))
                || (former.as_ref().is_some_and(|bytes| !bytes.is_empty())
                    && contains_line(&config, &plan.former_line))
        })
        .map(|(path, _)| path)
        .collect();
    let written = generated
        .or(former)
        .map(|bytes| String::from_utf8_lossy(&bytes).into_owned());
    let executable = written.as_deref().and_then(recorded);
    let server_keys = plan
        .server
        .iter()
        .filter(|live| owned_note(&live.note))
        .map(|live| &live.key)
        .collect::<Vec<_>>();
    Ok(json!({
        "installed": !installed_in.is_empty() || !server_keys.is_empty(),
        "sourcedFrom": installed_in,
        "squadFile": plan.squad_file,
        "keys": keys_json(&plan.keys),
        "current": written.as_deref() == Some(plan.bindings.as_str()),
        "executable": executable,
        "executableExists": executable.as_ref().map(|path| path.exists()),
        "serverKeys": server_keys,
        "skipped": plan.skipped,
    }))
}

fn invocation_slot(slot: &str) -> &str {
    if slot == "back" { "return" } else { slot }
}

pub(crate) fn invoke(core: &Core, config: &Config, slot: &str) -> Result<Value, SquadError> {
    let driver = KeyDriver::current();
    if driver == KeyDriver::Hosted {
        return Err(failed(
            "SQUAD_ACTION_REFUSED",
            "Run this key from a tmux or Herdr pane.",
        ));
    }
    let keys = config.driver_keys(driver)?;
    let action = keys
        .entries()
        .find(|(name, _)| invocation_slot(name) == slot)
        .map(|(_, binding)| &binding.action)
        .ok_or_else(|| failed("SQUAD_ACTION_REFUSED", "This Ops key is disabled."))?;
    match action {
        KeyAction::GoToBoard => panes::go(core),
        KeyAction::Popup => panes::open_board(core, true),
        KeyAction::Split => panes::open_board(core, false),
        KeyAction::Lead => {
            let squad = crate::member_actions::caller_squad(core, None)?;
            let outcome = crate::member_actions::jump_lead(core, &squad, config)?;
            Ok(json!({"hotkeyAction":"lead", "jump":outcome.document}))
        }
        KeyAction::Back => {
            let focus = crate::back::back(core)?;
            Ok(json!({"hotkeyAction":"back", "pane":focus.map(|focus| focus.pane)}))
        }
        KeyAction::Command(argv) => {
            effects::spawn(argv).map_err(|error| failed("SQUAD_ACTION_FAILED", error))?;
            Ok(json!({"hotkeyAction":"command"}))
        }
    }
}

#[derive(Debug, Clone)]
pub(crate) struct KeyObservation {
    pub driver: KeyDriver,
    pub pane: Option<String>,
    pub return_key: Option<String>,
    pub rows: Vec<KeyRow>,
    pub settings: DriverKeys,
    pub configured: bool,
    pub show_guide: bool,
}

#[derive(Debug, Clone)]
pub(crate) struct KeyRow {
    pub slot: &'static str,
    pub label: String,
    pub description: String,
    pub taken: bool,
}

fn name_action(action: &KeyAction) -> &'static str {
    match action {
        KeyAction::GoToBoard => "Go to the Ops board",
        KeyAction::Back => "Back to where I was before z",
        KeyAction::Popup => "Open the board as a popup",
        KeyAction::Split => "Open the board beside this pane",
        KeyAction::Lead => "Go to the squad lead",
        KeyAction::Command(_) => "Run my command",
    }
}

pub(crate) fn observe_driver(core: &Core, driver: KeyDriver) -> Result<KeyObservation, SquadError> {
    let config = Config::load(core)?;
    let keys = config.driver_keys(driver)?;
    let tmux = if driver == KeyDriver::Tmux {
        effects::tmux_socket().and_then(|socket| {
            let live = server_keys(&socket).ok()?;
            let prefix = tmux(&socket, &["show-options", "-gv", "prefix"]).ok()?;
            Some((live, prefix.trim().to_owned()))
        })
    } else {
        None
    };
    let herdr = (driver == KeyDriver::Herdr).then(herdr_keys).flatten();
    let pane = match driver {
        KeyDriver::Tmux => std::env::var("TMUX_PANE").ok(),
        KeyDriver::Herdr => std::env::var("HERDR_PANE_ID").ok(),
        KeyDriver::Hosted => None,
    };
    let mut status = KeyObservation {
        driver,
        pane,
        return_key: None,
        rows: Vec::new(),
        settings: keys.clone(),
        configured: config.has_driver_key_settings(driver),
        show_guide: false,
    };
    for (slot, binding) in keys.entries() {
        let prefix = tmux
            .as_ref()
            .map(|(_, prefix)| prefix.as_str())
            .or_else(|| {
                herdr.as_ref().and_then(|document| {
                    document
                        .document
                        .get("keys")?
                        .as_table_like()?
                        .get("prefix")?
                        .as_str()
                })
            })
            .unwrap_or("C-b");
        let label = if binding.prefix {
            format!("{prefix} {}", binding.key)
        } else {
            binding.key.clone()
        };
        let (active, taken, command) = match driver {
            KeyDriver::Tmux => tmux
                .as_ref()
                .and_then(|(keys, _)| keys.iter().find(|key| key.matches(binding)))
                .map_or((false, false, None), |key| {
                    let ours = owned_note(&key.note);
                    (ours, !ours, Some(key.command.clone()))
                }),
            KeyDriver::Herdr => herdr.as_ref().map_or((false, false, None), |document| {
                herdr_binding(document, binding)
            }),
            KeyDriver::Hosted => (true, false, None),
        };
        if active
            && (matches!(binding.action, KeyAction::GoToBoard | KeyAction::Back)
                || driver == KeyDriver::Hosted && binding.action == KeyAction::Popup)
            && status.return_key.is_none()
        {
            status.return_key = Some(label.clone());
        }
        let description = match (active, taken, command) {
            (_, true, Some(command)) => format!("Taken: {command}"),
            (true, _, Some(command)) => format!("{} · {command}", name_action(&binding.action)),
            (true, _, _) => name_action(&binding.action).into(),
            _ => format!("{} · set up", name_action(&binding.action)),
        };
        status.rows.push(KeyRow {
            slot,
            label,
            description,
            taken,
        });
    }
    status.show_guide =
        !status.configured && (driver == KeyDriver::Hosted || status.return_key.is_none());
    Ok(status)
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct SaveKey {
    pub driver: KeyDriver,
    pub slot: &'static str,
    pub binding: Option<DriverKey>,
    pub before: Box<DriverKeys>,
    pub jump: Option<String>,
}

pub(crate) fn save_key(core: &Core, save: &SaveKey) -> Result<Option<String>, SquadError> {
    let mut config = Config::load(core)?;
    if config.driver_keys(save.driver)? != *save.before {
        return Err(failed(
            "SQUAD_CONFIG_CHANGED",
            "Terminal keys changed. Reopen the editor to review them.",
        ));
    }
    if let Some(binding) = &save.binding {
        let taken_keys = match save.driver {
            KeyDriver::Tmux => {
                let plan = plan(core, &config, None)?;
                bound(binding, &plan.files(), &plan.server)
            }
            KeyDriver::Herdr => herdr_keys()
                .and_then(|document| {
                    let (_, taken, command) = herdr_binding(&document, binding);
                    taken.then_some(command.unwrap_or_else(|| herdr_chord(binding)))
                })
                .into_iter()
                .collect(),
            KeyDriver::Hosted => Vec::new(),
        };
        if !taken_keys.is_empty() {
            return Err(taken(&taken_keys));
        }
    }
    config.set_driver_key(
        save.driver,
        save.slot,
        save.binding.as_ref(),
        save.jump.as_deref(),
    )?;
    let instructions = match save.driver {
        KeyDriver::Tmux => {
            let plan = plan(core, &config, None)?;
            let taken_keys = collisions(&plan.keys, &plan.files(), &plan.server);
            if !taken_keys.is_empty() {
                return Err(failed(
                    "SQUAD_HOTKEY_TAKEN",
                    format!(
                        "Saved the choice in Ops. Pick a free key before generating bindings: {}.",
                        taken_keys.join(", ")
                    ),
                ));
            }
            let previous = read_generated(&plan.squad_file)?;
            if previous.as_deref() != Some(plan.bindings.as_bytes()) {
                publish(&plan.squad_file, previous.as_deref(), &plan.bindings)?;
            }
            let target = if std::env::var_os("HOME")
                .is_some_and(|home| PathBuf::from(home).join(".tmux.conf") == plan.target)
            {
                "~/.tmux.conf".into()
            } else {
                quoted(&plan.target)?
            };
            let check = plan.keys.back.as_ref().map_or_else(
                || "tmux list-keys".into(),
                |key| {
                    format!(
                        "tmux list-keys -T {} {}",
                        if key.prefix { "prefix" } else { "root" },
                        key.key
                    )
                },
            );
            Some(format!(
                "Add this line to {target} if it is missing:\n{}\nReload: tmux source-file {target}\nCheck: {check}",
                plan.line,
            ))
        }
        KeyDriver::Herdr => {
            let launcher = launcher(core.executable(), std::env::var_os("PATH"));
            let tmt = quoted(&launcher)?;
            let keys = config.driver_keys(KeyDriver::Herdr)?;
            let mut block = String::from("# BEGIN tmt ops herdr keys\n");
            for (slot, binding) in keys.entries() {
                let chord = herdr_chord(binding);
                let slot = invocation_slot(slot);
                // A temporary Herdr command pane gives Core verifiable shell
                // ancestry. Keep its shell alive until Ops has focused.
                let command =
                    toml_edit::Value::from(format!("{tmt} ops hotkeys invoke {slot}; exit $?"));
                block.push_str(&format!(
                    "[[keys.command]]\nkey = \"{chord}\"\ntype = \"pane\"\ncommand = {command}\n"
                ));
            }
            block.push_str("# END tmt ops herdr keys");
            Some(format!(
                "Review this block for Herdr's configuration. If it replaces a previous Ops return key, remove the old binding first. Run herdr config check and reload Herdr.\n{block}"
            ))
        }
        KeyDriver::Hosted => None,
    };
    Ok(instructions)
}

struct HerdrKeys {
    document: toml_edit::DocumentMut,
    managed: Vec<(String, String)>,
}

fn herdr_keys() -> Option<HerdrKeys> {
    let path = std::env::var_os("HERDR_CONFIG_PATH")
        .map(PathBuf::from)
        .or_else(|| {
            std::env::var_os("XDG_CONFIG_HOME")
                .map(PathBuf::from)
                .or_else(|| {
                    std::env::var_os("HOME").map(|home| PathBuf::from(home).join(".config"))
                })
                .map(|directory| directory.join("herdr/config.toml"))
        })?;
    path.is_absolute().then_some(())?;
    let text = fs::read_to_string(path).ok()?;
    let document = text.parse().ok()?;
    let mut managed = Vec::new();
    for (begin, end) in [
        ("# BEGIN tmt ops herdr keys", "# END tmt ops herdr keys"),
        (
            "# BEGIN tmt herdr keys (managed by tmt install herdr)",
            "# END tmt herdr keys",
        ),
    ] {
        let Some((_, block)) = text.split_once(begin) else {
            continue;
        };
        let Some((block, _)) = block.split_once(end) else {
            continue;
        };
        if let Ok(block) = block.parse::<toml_edit::DocumentMut>() {
            managed.extend(
                herdr_commands(&block).map(|(key, command)| (key.to_owned(), command.to_owned())),
            );
        }
    }
    Some(HerdrKeys { document, managed })
}

fn herdr_commands(document: &toml_edit::DocumentMut) -> impl Iterator<Item = (&str, &str)> {
    document
        .get("keys")
        .and_then(toml_edit::Item::as_table_like)
        .and_then(|keys| keys.get("command"))
        .and_then(toml_edit::Item::as_array_of_tables)
        .into_iter()
        .flatten()
        .filter_map(|entry| Some((entry.get("key")?.as_str()?, entry.get("command")?.as_str()?)))
}

fn herdr_binding(config: &HerdrKeys, binding: &DriverKey) -> (bool, bool, Option<String>) {
    let chord = herdr_chord(binding);
    let Some(keys) = config
        .document
        .get("keys")
        .and_then(toml_edit::Item::as_table_like)
    else {
        return (false, false, None);
    };
    if let Some((name, _)) = keys
        .iter()
        .find(|(_, value)| value.as_str() == Some(chord.as_str()))
    {
        return (false, true, Some(name.replace('_', " ")));
    }
    let mut matching = herdr_commands(&config.document).filter(|(key, _)| *key == chord);
    let Some((_, command)) = matching.next() else {
        return (false, false, None);
    };
    let active = matching.next().is_none()
        && config
            .managed
            .iter()
            .any(|(key, managed)| key == &chord && managed == command);
    (active, !active, Some(command.to_owned()))
}

fn herdr_chord(binding: &DriverKey) -> String {
    let chord = if let Some(key) = binding.key.strip_prefix("C-") {
        format!("ctrl+{key}")
    } else if let Some(key) = binding.key.strip_prefix("M-") {
        format!("alt+{key}")
    } else {
        binding.key.clone()
    };
    if binding.prefix {
        format!("prefix+{chord}")
    } else {
        chord
    }
}

/// The plan's note on a default key left out because the user binds it.
fn skipped_text(skipped: &[String]) -> String {
    if skipped.is_empty() {
        return String::new();
    }
    format!(
        "\n  leave out the back key, which you already bind ({}); choose one with [tmux] back in ops.toml",
        skipped.join("; ")
    )
}

/// Keys another binding already uses, and where to choose others.
fn taken(collisions: &[String]) -> SquadError {
    SquadError::hinted(
        "SQUAD_HOTKEY_TAKEN",
        &format!("Nothing was changed: {}.", collisions.join("; ")),
        " ",
        "Choose other keys under [tmux] in ops.toml.",
    )
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn taken_keys_keep_their_json_message_and_split_the_next_step() {
        let error = taken(&[
            "prefix S is bound to x".into(),
            "prefix B is bound to y".into(),
        ]);
        assert_eq!(
            error.to_json().to_string(),
            r#"{"error":{"code":"SQUAD_HOTKEY_TAKEN","message":"Nothing was changed: prefix S is bound to x; prefix B is bound to y. Choose other keys under [tmux] in ops.toml."}}"#
        );
        assert_eq!(
            error.human().1,
            Some("Choose other keys under [tmux] in ops.toml.")
        );
    }

    fn key(key: &str, action: KeyAction) -> DriverKey {
        DriverKey {
            key: key.into(),
            prefix: true,
            action,
        }
    }

    fn keys() -> DriverKeys {
        DriverKeys {
            popup: Some(key("S", KeyAction::Popup)),
            pane: Some(key("B", KeyAction::Split)),
            back: None,
            back_chosen: false,
            lead: None,
        }
    }

    fn live(key: &str, note: &str, command: &str) -> LiveKey {
        LiveKey {
            prefix: true,
            key: key.into(),
            note: note.into(),
            command: command.into(),
        }
    }

    fn scratch(name: &str) -> PathBuf {
        let path =
            std::env::temp_dir().join(format!("tmt-ops-hotkeys-{name}-{}", std::process::id()));
        let _ = fs::remove_dir_all(&path);
        fs::create_dir_all(&path).unwrap();
        path
    }

    #[test]
    fn the_default_back_key_gives_way_to_a_user_binding_and_a_chosen_one_does_not() {
        let default = || DriverKeys {
            back: Some(key("G", KeyAction::GoToBoard)),
            ..keys()
        };
        let mine = |note: &str| vec![live("G", note, "copy-mode")];
        let mut free = default();
        assert!(give_way(&mut free, &[], &[]).is_empty());
        assert_eq!(
            free.back.as_ref().map(|binding| binding.key.as_str()),
            Some("G")
        );
        // Squad's own earlier binding is not the user's.
        let mut ours = default();
        assert!(give_way(&mut ours, &[], &mine("tmt ops back")).is_empty());
        assert_eq!(
            ours.back.as_ref().map(|binding| binding.key.as_str()),
            Some("G")
        );
        let mut on_server = default();
        assert_eq!(
            give_way(&mut on_server, &[], &mine("")),
            ["prefix G on the running server: copy-mode"]
        );
        assert_eq!(on_server.back, None);
        let file = (
            PathBuf::from("/h/.tmux.conf"),
            "bind G last-window\n".to_owned(),
        );
        let mut in_file = default();
        assert_eq!(
            give_way(&mut in_file, std::slice::from_ref(&file), &[]),
            ["prefix G in /h/.tmux.conf: bind G last-window"]
        );
        assert_eq!(in_file.back, None);
        let mut chosen = DriverKeys {
            back_chosen: true,
            ..default()
        };
        assert!(give_way(&mut chosen, std::slice::from_ref(&file), &[]).is_empty());
        assert_eq!(
            chosen.back.as_ref().map(|binding| binding.key.as_str()),
            Some("G")
        );
        assert_eq!(
            collisions(&chosen, &[file], &[]),
            ["prefix G in /h/.tmux.conf: bind G last-window"],
            "install refuses a chosen key the user binds"
        );
    }

    #[test]
    fn the_stable_launcher_is_recorded_not_the_release_it_resolves_to() {
        let root = scratch("launcher");
        let release = root.join("releases/abc123/bin");
        fs::create_dir_all(&release).unwrap();
        fs::write(release.join("tmt"), "").unwrap();
        let bin = root.join("bin");
        fs::create_dir_all(&bin).unwrap();
        std::os::unix::fs::symlink(release.join("tmt"), bin.join("tmt")).unwrap();
        let other = root.join("other");
        fs::create_dir_all(&other).unwrap();
        fs::write(other.join("tmt"), "").unwrap();
        let path = std::env::join_paths([&other, &bin]).unwrap();
        assert_eq!(launcher(&release.join("tmt"), Some(path)), bin.join("tmt"));
        assert_eq!(
            launcher(&release.join("tmt"), None),
            release.join("tmt"),
            "without a matching PATH entry the executable itself is used"
        );
        let _ = fs::remove_dir_all(root);
    }

    #[test]
    fn generated_bindings_carry_notes_and_one_quoted_launcher() {
        let text = bindings(&keys(), Path::new("/Users/me/.local/bin/tmt")).unwrap();
        assert_eq!(
            text.lines().skip(2).collect::<Vec<_>>(),
            [
                "bind-key -N \"tmt ops popup\" S display-popup -E -w 90% -h 85% \"exec '/Users/me/.local/bin/tmt' ops ui --popup\"",
                "bind-key -N \"tmt ops pane\" B split-window -h \"exec '/Users/me/.local/bin/tmt' ops ui\"",
            ]
        );
        let with_back = bindings(
            &DriverKeys {
                back: Some(key("b", KeyAction::Back)),
                ..keys()
            },
            Path::new("/x/tmt"),
        )
        .unwrap();
        assert!(
            with_back.ends_with(
                "bind-key -N \"tmt ops back\" b run-shell \"'/x/tmt' ops squad back\"\n"
            )
        );
        // The lead key passes its own pane, which a run-shell job lacks.
        let with_lead = bindings(
            &DriverKeys {
                lead: Some(key("J", KeyAction::Lead)),
                ..keys()
            },
            Path::new("/x/tmt"),
        )
        .unwrap();
        assert!(with_lead.ends_with(
            "bind-key -N \"tmt ops lead\" J run-shell \"TMUX_PANE=#{pane_id} '/x/tmt' ops squad jump --lead\"\n"
        ));
        assert!(!with_back.contains("jump --lead"), "lead is opt-in");
        assert_eq!(
            recorded(&text),
            Some(PathBuf::from("/Users/me/.local/bin/tmt"))
        );
        for bad in [
            "relative/tmt",
            "/a'b/tmt",
            "/a#b/tmt",
            "/a$b/tmt",
            "/a\"b/tmt",
            "/a\nb",
        ] {
            assert!(bindings(&keys(), Path::new(bad)).is_err(), "{bad}");
        }
        assert_eq!(
            owned_line(Path::new("/c/tmt-local/squad.tmux.conf")).unwrap(),
            "source-file -q '/c/tmt-local/squad.tmux.conf' # tmt ops hotkeys"
        );
    }

    #[test]
    fn tmux_loads_home_then_xdg_then_dot_config() {
        let home = Path::new("/h");
        assert_eq!(
            candidates(home, Some(Path::new("/x"))),
            [
                PathBuf::from("/h/.tmux.conf"),
                PathBuf::from("/x/tmux/tmux.conf"),
                PathBuf::from("/h/.config/tmux/tmux.conf")
            ]
        );
        assert_eq!(candidates(home, Some(Path::new("/h/.config"))).len(), 2);
        assert_eq!(candidates(home, Some(Path::new("relative"))).len(), 2);
    }

    #[test]
    fn collisions_come_from_files_and_foreign_server_bindings_only() {
        let files = vec![(
            PathBuf::from("/h/.tmux.conf"),
            "bind S choose-session\nbind -n B send-keys x\nbind-key -T copy-mode S x\nbind-key -r -N \"my note\" B resize-pane -L\n".to_owned(),
        )];
        let server = vec![
            live("S", "tmt ops popup", "display-popup …"),
            live("B", "", "split-window"),
            live("p", "", "previous-window"),
        ];
        let found = collisions(&keys(), &files, &server);
        assert_eq!(
            found,
            [
                "prefix S in /h/.tmux.conf: bind S choose-session",
                "prefix B in /h/.tmux.conf: bind-key -r -N \"my note\" B resize-pane -L",
                "prefix B on the running server: split-window",
            ]
        );
    }

    #[test]
    fn a_direct_key_only_checks_the_direct_key_table() {
        let keys = DriverKeys {
            back: Some(DriverKey {
                key: "M-g".into(),
                prefix: false,
                action: KeyAction::GoToBoard,
            }),
            ..keys()
        };
        let text = bindings(&keys, Path::new("/x/tmt")).unwrap();
        assert!(text.contains("bind-key -N \"tmt ops back\" -T root M-g run-shell"));
        let files = [(
            PathBuf::from("/h/.tmux.conf"),
            "bind -n M-g last-window".into(),
        )];
        assert_eq!(
            collisions(
                &keys,
                &files,
                &[live("M-g", "someone else's key", "choose-tree")]
            ),
            ["root M-g in /h/.tmux.conf: bind -n M-g last-window"]
        );
    }

    #[test]
    fn publishing_generated_keys_does_not_follow_a_link_into_user_config() {
        use std::os::unix::fs::symlink;
        let root = scratch("links");
        let user = root.join("tmux.conf");
        let generated = root.join(FILE);
        fs::write(&user, "set -g mouse on\n").unwrap();
        symlink(&user, &generated).unwrap();

        assert_eq!(
            publish(&generated, None, "bindings\n").unwrap_err().code,
            "SQUAD_ACTION_REFUSED"
        );
        assert_eq!(fs::read_to_string(&user).unwrap(), "set -g mouse on\n");
        assert!(
            fs::symlink_metadata(&generated)
                .unwrap()
                .file_type()
                .is_symlink()
        );
        fs::remove_dir_all(root).unwrap();
    }

    #[test]
    fn server_listings_from_tmux_3_3_and_3_7_parse_alike() {
        let commands = "bind-key -r -T prefix B       resize-pane -L\n\
            bind-key    -T prefix S       display-popup -E -h \"85%\" -w \"90%\" \"exec '/x y/tmt' ops ui --popup\"\n\
            bind-key    -T prefix p       previous-window\n\
            bind-key    -T root   S       send-keys x\n";
        for notes in [
            "S       tmt ops popup\np       Select the previous window\n",
            " S       tmt ops popup\n p       Select the previous window\n",
        ] {
            assert_eq!(
                parse_keys(true, notes, commands),
                [
                    live("B", "", "resize-pane -L"),
                    live(
                        "S",
                        "tmt ops popup",
                        "display-popup -E -h \"85%\" -w \"90%\" \"exec '/x y/tmt' ops ui --popup\""
                    ),
                    live("p", "Select the previous window", "previous-window"),
                ]
            );
        }
    }

    #[test]
    fn publication_rechecks_the_generated_file_before_replacing_it() {
        let root = scratch("publish");
        let path = root.join(FILE);
        let original = format!("{GENERATED}\n# original\n");
        let replacement = format!("{GENERATED}\n# replacement\n");
        publish(&path, None, &original).unwrap();
        publish(&path, Some(original.as_bytes()), &replacement).unwrap();

        let changed = publish(&path, Some(original.as_bytes()), "").unwrap_err();
        assert_eq!(changed.code, "SQUAD_CONFIG_CHANGED");
        assert_eq!(fs::read_to_string(&path).unwrap(), replacement);
        assert_eq!(fs::read_dir(&root).unwrap().count(), 1);
        fs::remove_dir_all(root).unwrap();
    }
}
