//! `tmt ops hotkeys`: tmux prefix keys that open the board. The bindings
//! live in an Ops-owned file. The user controls whether to source it from
//! their tmux configuration.

use crate::{
    config::{Config, TmuxKeys},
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

/// What the board says once on tmux while no hotkeys are installed.
/// Key-free, because `[tmux]` may choose other keys or a default may give way, and short
/// enough for the footer at 80 columns.
pub const OFFER: &str = "Keys: tmt ops hotkeys install --print";
/// The same offer under Herdr, whose back key Core's installer owns.
pub const HERDR_OFFER: &str = "Back key: tmt install herdr";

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
pub fn bindings(keys: &TmuxKeys, launcher: &Path) -> Result<String, SquadError> {
    let tmt = quoted(launcher)?;
    let mut text = format!(
        "{GENERATED}\n\
         bind-key -N \"{NOTE} popup\" {popup} display-popup -E -w 90% -h 85% \"exec {tmt} ops ui --popup\"\n\
         bind-key -N \"{NOTE} pane\" {pane} split-window -h \"exec {tmt} ops ui\"\n",
        popup = keys.popup,
        pane = keys.pane,
    );
    if let Some(back) = &keys.back {
        text.push_str(&format!(
            "bind-key -N \"{NOTE} back\" {back} run-shell \"{tmt} ops squad back\"\n"
        ));
    }
    // A run-shell job has `TMUX` but no `TMUX_PANE`; the key's own pane says
    // whose lead to show.
    if let Some(lead) = &keys.lead {
        text.push_str(&format!(
            "bind-key -N \"{NOTE} lead\" {lead} run-shell \"TMUX_PANE=#{{pane_id}} {tmt} ops squad jump --lead\"\n"
        ));
    }
    Ok(text)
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
fn file_keys(text: &str) -> Vec<(String, String)> {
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
                    if table == "prefix" {
                        found.push((key.trim_matches('"').to_owned(), line.trim().to_owned()));
                    }
                    break;
                }
            }
        }
    }
    found
}

/// Parses `list-keys -N -P "" -T prefix` (key, note) and `list-keys -T
/// prefix` (key, command) into `(key, note, command)`. `list-keys -F` is
/// newer than tmux 3.2, so only these forms are used (3.3a and 3.7 checked;
/// 3.7 indents the note listing by one space).
fn parse_keys(notes: &str, commands: &str) -> Vec<(String, String, String)> {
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
            let (_, bound) = line.split_once("-T prefix")?;
            let (key, command) = bound.trim_start().split_once(char::is_whitespace)?;
            Some((
                key.to_owned(),
                notes.get(key).copied().unwrap_or_default().to_owned(),
                command.trim().to_owned(),
            ))
        })
        .collect()
}

/// Prefix bindings on the running server: `(key, note, command)`.
fn server_keys(socket: &str) -> Result<Vec<(String, String, String)>, SquadError> {
    let notes = tmux(socket, &["list-keys", "-N", "-P", "", "-T", "prefix"])?;
    let commands = tmux(socket, &["list-keys", "-T", "prefix"])?;
    Ok(parse_keys(&notes, &commands))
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

fn chosen(keys: &TmuxKeys) -> Vec<&str> {
    let mut all = vec![keys.popup.as_str(), keys.pane.as_str()];
    all.extend(keys.back.as_deref());
    all.extend(keys.lead.as_deref());
    all
}

/// Existing bindings of `key` that are not squad's.
fn bound(
    key: &str,
    files: &[(PathBuf, String)],
    server: &[(String, String, String)],
) -> Vec<String> {
    let mut found = Vec::new();
    for (path, text) in files {
        for (bound, line) in file_keys(text) {
            if bound == key {
                found.push(format!("prefix {key} in {}: {line}", path.display()));
            }
        }
    }
    for (bound, note, command) in server {
        if bound == key && !owned_note(note) {
            found.push(format!("prefix {key} on the running server: {command}"));
        }
    }
    found
}

/// Existing bindings for the chosen keys that are not squad's.
fn collisions(
    keys: &TmuxKeys,
    files: &[(PathBuf, String)],
    server: &[(String, String, String)],
) -> Vec<String> {
    chosen(keys)
        .into_iter()
        .flat_map(|key| bound(key, files, server))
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
    keys: TmuxKeys,
    squad_file: PathBuf,
    former_file: PathBuf,
    former_line: String,
    bindings: String,
    line: String,
    candidates: Vec<(PathBuf, Option<Vec<u8>>)>,
    target: PathBuf,
    socket: Option<String>,
    /// Prefix bindings on the running server, read only.
    server: Vec<(String, String, String)>,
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
    let mut keys = config.tmux_keys()?;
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
fn give_way(
    keys: &mut TmuxKeys,
    files: &[(PathBuf, String)],
    server: &[(String, String, String)],
) -> Vec<String> {
    let Some(back) = keys.back.as_deref().filter(|_| !keys.back_chosen) else {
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

fn keys_json(keys: &TmuxKeys) -> Value {
    json!({"popup": keys.popup, "pane": keys.pane, "back": keys.back, "lead": keys.lead})
}

/// `install [--print] [--yes] [--config <path>]`.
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
    let collisions = collisions(&plan.keys, &plan.files(), &plan.server);
    let mut document = json!({
        "target": plan.target,
        "targetExists": user_config_exists,
        "line": plan.line,
        "squadFile": plan.squad_file,
        "bindings": plan.bindings,
        "keys": keys_json(&plan.keys),
        "loadsRunningServer": plan.socket.is_some(),
        "collisions": collisions,
        "skipped": plan.skipped,
    });
    if print {
        return Ok(document);
    }
    if !collisions.is_empty() {
        return Err(taken(&collisions));
    }
    let previous = read_generated(&plan.squad_file)?;
    let current = previous.as_deref() == Some(plan.bindings.as_bytes());
    let on_server = plan.socket.as_ref().is_none_or(|_| {
        chosen(&plan.keys).into_iter().all(|key| {
            plan.server
                .iter()
                .any(|(bound, note, _)| bound == key && owned_note(note))
        })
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
    }
    Ok(document)
}

/// Neutralize the generated file and unbind live keys still owned by Ops.
pub fn remove(core: &Core, config: &Config, consent: Consent) -> Result<Value, SquadError> {
    let plan = plan(core, config, None)?;
    let previous = read_generated(&plan.squad_file)?;
    let current = previous.as_deref().is_some_and(|bytes| !bytes.is_empty());
    let owned = |bindings: &[(String, String, String)]| {
        bindings
            .iter()
            .filter(|(_, note, _)| owned_note(note))
            .map(|(key, _, _)| key.clone())
            .collect::<Vec<_>>()
    };
    let ours = owned(&plan.server);
    if !current && ours.is_empty() {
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
        for key in owned(&server_keys(socket)?) {
            tmux(socket, &["unbind-key", "-T", "prefix", &key])?;
            unbound.push(key);
        }
    }
    let removed: Vec<_> = current.then_some(plan.squad_file).into_iter().collect();
    Ok(json!({"removed": removed, "unbound": unbound, "changed": true}))
}

/// The executable a generated file records, if any.
fn recorded(bindings: &str) -> Option<PathBuf> {
    let start = bindings.find("exec '")? + "exec '".len();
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
        .filter(|(_, note, _)| owned_note(note))
        .map(|(key, _, _)| key)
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

/// [`OFFER`] the first time the board opens on tmux without squad's hotkeys
/// file. A marker in squad's cache keeps it to once; the user's tmux
/// configuration is neither read nor written.
pub fn offer_once(config: &Config, tmux: bool) -> Option<&'static str> {
    let directory = config.path().parent()?;
    if !tmux
        || [FILE, FORMER_FILE]
            .iter()
            .any(|file| directory.join(file).exists())
    {
        return None;
    }
    let marker = crate::cache::directory("board")?.join("hotkeys-offered");
    if fs::symlink_metadata(&marker).is_ok() {
        return None;
    }
    crate::cache::replace(&marker, b"").ok()?;
    Some(OFFER)
}

/// [`HERDR_OFFER`] the first time the board opens under Herdr. Only the
/// marker is written; the Herdr configuration is neither read nor written.
pub fn herdr_offer_once(herdr: bool) -> Option<&'static str> {
    if !herdr {
        return None;
    }
    let marker = crate::cache::directory("board")?.join("herdr-keys-offered");
    if fs::symlink_metadata(&marker).is_ok() {
        return None;
    }
    crate::cache::replace(&marker, b"").ok()?;
    Some(HERDR_OFFER)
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

    fn keys() -> TmuxKeys {
        TmuxKeys {
            popup: "S".into(),
            pane: "B".into(),
            back: None,
            back_chosen: false,
            lead: None,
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
        let default = || TmuxKeys {
            back: Some("G".into()),
            ..keys()
        };
        let mine = |note: &str| vec![("G".to_owned(), note.to_owned(), "copy-mode".to_owned())];
        let mut free = default();
        assert!(give_way(&mut free, &[], &[]).is_empty());
        assert_eq!(free.back.as_deref(), Some("G"));
        // Squad's own earlier binding is not the user's.
        let mut ours = default();
        assert!(give_way(&mut ours, &[], &mine("tmt ops back")).is_empty());
        assert_eq!(ours.back.as_deref(), Some("G"));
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
        let mut chosen = TmuxKeys {
            back_chosen: true,
            ..default()
        };
        assert!(give_way(&mut chosen, std::slice::from_ref(&file), &[]).is_empty());
        assert_eq!(chosen.back.as_deref(), Some("G"));
        assert_eq!(
            collisions(&chosen, &[file], &[]),
            ["prefix G in /h/.tmux.conf: bind G last-window"],
            "install refuses a chosen key the user binds"
        );
    }

    #[test]
    fn the_board_offers_the_keys_once_on_tmux_while_none_are_installed() {
        let root = scratch("offer");
        let path = root.join("ops.toml");
        fs::write(&path, "").unwrap();
        let config = Config::read(path).unwrap();
        let marker = crate::cache::directory("board")
            .unwrap()
            .join("hotkeys-offered");
        let _ = fs::remove_file(&marker);
        assert_eq!(offer_once(&config, false), None, "only on tmux");
        assert!(!marker.exists());
        fs::write(root.join(FILE), "").unwrap();
        assert_eq!(
            offer_once(&config, true),
            None,
            "installed keys need no offer"
        );
        fs::remove_file(root.join(FILE)).unwrap();
        assert_eq!(offer_once(&config, true), Some(OFFER));
        assert_eq!(offer_once(&config, true), None, "once");
        let _ = fs::remove_file(&marker);
        let _ = fs::remove_dir_all(root);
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
            text.lines().skip(1).collect::<Vec<_>>(),
            [
                "bind-key -N \"tmt ops popup\" S display-popup -E -w 90% -h 85% \"exec '/Users/me/.local/bin/tmt' ops ui --popup\"",
                "bind-key -N \"tmt ops pane\" B split-window -h \"exec '/Users/me/.local/bin/tmt' ops ui\"",
            ]
        );
        let with_back = bindings(
            &TmuxKeys {
                back: Some("b".into()),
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
            &TmuxKeys {
                lead: Some("J".into()),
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
            (
                "S".to_owned(),
                "tmt ops popup".to_owned(),
                "display-popup …".to_owned(),
            ),
            ("B".to_owned(), String::new(), "split-window".to_owned()),
            ("p".to_owned(), String::new(), "previous-window".to_owned()),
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
                parse_keys(notes, commands),
                [
                    ("B".into(), String::new(), "resize-pane -L".into()),
                    (
                        "S".into(),
                        "tmt ops popup".into(),
                        "display-popup -E -h \"85%\" -w \"90%\" \"exec '/x y/tmt' ops ui --popup\""
                            .into()
                    ),
                    (
                        "p".into(),
                        "Select the previous window".into(),
                        "previous-window".into()
                    ),
                ]
            );
        }
    }

    #[test]
    fn publication_rechecks_backs_up_byte_for_byte_and_keeps_the_mode() {
        let root = scratch("publish");
        let path = root.join(".tmux.conf");
        let original = b"set -g mouse on\r\n\xff raw\n".to_vec();
        fs::write(&path, &original).unwrap();
        fs::set_permissions(&path, fs::Permissions::from_mode(0o600)).unwrap();
        let backup = publish(&path, Some(&original), "new\n").unwrap().unwrap();
        assert_eq!(fs::read(&backup).unwrap(), original);
        assert_eq!(fs::read_to_string(&path).unwrap(), "new\n");
        assert_eq!(
            fs::metadata(&path).unwrap().permissions().mode() & 0o777,
            0o600
        );

        let changed = publish(&path, Some(&original), "other\n").unwrap_err();
        assert_eq!(changed.code, "SQUAD_CONFIG_CHANGED");
        assert_eq!(
            fs::read_to_string(&path).unwrap(),
            "new\n",
            "nothing written"
        );

        let created = root.join("fresh/.tmux.conf");
        assert_eq!(
            publish(&created, None, "line\n").unwrap(),
            None,
            "no backup of nothing"
        );
        assert_eq!(fs::read_to_string(&created).unwrap(), "line\n");
        let leftovers = fs::read_dir(&root)
            .unwrap()
            .filter_map(|entry| entry.ok())
            .filter(|entry| {
                let name = entry.file_name().to_string_lossy().into_owned();
                name.contains(".tmt-ops-") && !name.contains("backup")
            })
            .count();
        assert_eq!(leftovers, 0, "no temporary files remain");
        let _ = fs::remove_dir_all(root);
    }
}
