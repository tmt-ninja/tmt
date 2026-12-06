//! A member's extra terminals (#5991). Each one is its own supervisor serving a login shell in
//! the member's launch directory, at `term_<32 hex>` beside the member supervisors. The
//! supervisor is the one record of whose terminal it is (`Control::Terminal`): Core keeps no
//! table, so nothing outlives the process. Only this module scans the directory, and only for
//! `term_` sockets; the member host never does, so a terminal is never a pane, binding or Talk
//! target.

use super::{Connection, socket_path};
use crate::{
    config::ConfigPaths,
    file_lock,
    private_file::ensure_private_directory,
    process::{
        UnixCommandRunner, detached,
        runtime::{ProcessObservation, observe_runtime_process},
    },
};
use std::{
    ffi::{OsStr, OsString},
    fs::{self, OpenOptions},
    io,
    os::unix::fs::OpenOptionsExt,
    path::Path,
    sync::mpsc,
    time::{Duration, Instant, SystemTime, UNIX_EPOCH},
};
use tmt_pty_protocol::{Control, ControlReply};

/// At most this many terminals per member.
pub const TERMINAL_LIMIT: usize = 8;
const PREFIX: &str = "term_";
/// One terminal's answer while listing; a supervisor slower than this is left out.
const PER_SOCKET: Duration = Duration::from_millis(500);
/// How long an open may wait for another open of the same member.
const OPEN_LOCK_WAIT: Duration = Duration::from_secs(2);
/// How long a closed terminal's process may take to end, for one or for all of a member's.
const CLOSE_WAIT: Duration = Duration::from_secs(5);

/// The member a terminal belongs to: its identity and the incarnation of the process whose
/// life the terminal follows, the member supervisor on the built-in host and the bound pane's
/// process on tmux or Herdr (#6301).
pub struct Owner<'a> {
    pub identity: &'a str,
    pub pid: u64,
    pub start: &'a str,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Terminal {
    pub id: String,
    pub socket: String,
    pub busy: bool,
    pub created_ms: u64,
    /// The name of the terminal's shell, from a supervisor that reports it (#6112).
    pub shell: Option<String>,
    /// The name of the program in the foreground, only while `busy` and known.
    pub program: Option<String>,
    pub name: Option<String>,
}

/// What a terminal supervisor says about itself.
struct Answer {
    owner: String,
    created_ms: u64,
    busy: bool,
    shell: Option<String>,
    program: Option<String>,
    name: Option<String>,
}

impl Answer {
    fn terminal(self, pty: &Path, id: String) -> Terminal {
        Terminal {
            socket: socket_path(pty, &id).to_string_lossy().into_owned(),
            id,
            busy: self.busy,
            created_ms: self.created_ms,
            shell: self.shell,
            program: self.program,
            name: self.name,
        }
    }
}

#[derive(Debug)]
pub enum TerminalError {
    /// The member already has `TERMINAL_LIMIT` terminals.
    Limit,
    /// Nothing was started.
    NotStarted(io::Error),
    /// A supervisor may have started; never retried.
    Unconfirmed {
        id: String,
        cause: io::Error,
    },
    NotFound,
    /// A program other than the shell runs there and `force` was not given.
    Busy,
    /// `Close` was not confirmed, or the process did not end in time.
    CloseUnconfirmed(io::Error),
}

impl std::fmt::Display for TerminalError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        match self {
            Self::Limit => write!(f, "the member already has {TERMINAL_LIMIT} terminals"),
            Self::NotStarted(error) => write!(f, "no terminal was opened: {error}"),
            Self::Unconfirmed { id, cause } => write!(f, "terminal {id} is not confirmed: {cause}"),
            Self::NotFound => write!(f, "no such terminal"),
            Self::Busy => write!(f, "a program is still running in this terminal"),
            Self::CloseUnconfirmed(error) => write!(f, "closing is not confirmed: {error}"),
        }
    }
}

impl std::error::Error for TerminalError {}

/// What a terminal's shell starts without: tmux and pty host locators, approved hosts'
/// caller variables, and every agent runtime's session variables, so nothing run there is
/// taken for the member or for an agent.
pub fn environment() -> Vec<(OsString, Option<OsString>)> {
    let mut names: Vec<String> = crate::host::Host::pty_environment(Path::new("/"), "unused")
        .into_iter()
        .map(|(name, _)| name.to_string_lossy().into_owned())
        .collect();
    names.extend(
        crate::drivers::Registry::builtin()
            .session_env()
            .into_iter()
            .map(str::to_owned),
    );
    names.sort();
    names.dedup();
    names
        .into_iter()
        .map(|name| (OsString::from(name), None))
        .collect()
}

/// How often a terminal compares its owner process's start identity, off its loop.
const START_CHECK: Duration = Duration::from_secs(30);

/// Whether the owner process `pid` (`Owner`), started at `start`, still runs. It is called on the
/// supervisor's loop, so each call only signals the PID (`kill(pid, 0)`, no fork, no wait):
/// a PID that is gone ends the terminal. The start identity, which needs `ps`, is compared on a
/// helper thread at the first call and then every `START_CHECK`; a reused PID with another
/// start is gone. An observation that fails keeps the terminal: unknown never ends it.
pub fn member_alive(pid: u64, start: String) -> Box<dyn FnMut() -> bool + Send> {
    member_alive_every(pid, start, START_CHECK)
}

fn member_alive_every(pid: u64, start: String, every: Duration) -> Box<dyn FnMut() -> bool + Send> {
    let mut checked: Option<Instant> = None;
    let mut pending: Option<mpsc::Receiver<bool>> = None;
    Box::new(move || {
        let Ok(raw) = i32::try_from(pid) else {
            return false;
        };
        if nix::sys::signal::kill(nix::unistd::Pid::from_raw(raw), None)
            == Err(nix::errno::Errno::ESRCH)
        {
            return false;
        }
        if let Some(answer) = &pending {
            match answer.try_recv() {
                Ok(same) => {
                    pending = None;
                    if !same {
                        return false;
                    }
                }
                Err(mpsc::TryRecvError::Disconnected) => pending = None,
                Err(mpsc::TryRecvError::Empty) => {}
            }
        }
        if pending.is_none() && checked.is_none_or(|at| at.elapsed() >= every) {
            checked = Some(Instant::now());
            let (sender, answer) = mpsc::channel();
            let start = start.clone();
            std::thread::spawn(move || {
                let same = match observe_runtime_process(
                    &UnixCommandRunner,
                    pid,
                    Instant::now() + Duration::from_secs(3),
                ) {
                    Ok(
                        ProcessObservation::Live(process) | ProcessObservation::Stopped(process),
                    ) => process.start_identity() == start,
                    Ok(_) => false,
                    Err(_) => true,
                };
                let _ = sender.send(same);
            });
            pending = Some(answer);
        }
        true
    })
}

/// Whether `value` has the shape of a terminal id, `term_` and 32 lowercase hex digits.
pub fn is_terminal_id(value: &str) -> bool {
    value.strip_prefix(PREFIX).is_some_and(|hex| {
        hex.len() == 32
            && hex
                .bytes()
                .all(|b| b.is_ascii_digit() || (b'a'..=b'f').contains(&b))
    })
}

/// Unix milliseconds now.
pub fn now_ms() -> u64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map_or(0, |since| {
            u64::try_from(since.as_millis()).unwrap_or(u64::MAX)
        })
}

/// Opens a terminal for `owner`, running `shell` in `directory`.
pub fn open(
    executable: &OsStr,
    paths: &ConfigPaths,
    owner: &Owner<'_>,
    directory: &Path,
    shell: &[String],
) -> Result<Terminal, TerminalError> {
    let pty = paths.pty_directory();
    ensure_private_directory(&pty).map_err(TerminalError::NotStarted)?;
    // Counting and starting are one step, so two opens cannot pass the limit.
    let _lock = open_lock(&pty, owner.identity).map_err(TerminalError::NotStarted)?;
    if list(paths, owner.identity).len() >= TERMINAL_LIMIT {
        return Err(TerminalError::Limit);
    }
    let id = format!("{PREFIX}{}", uuid::Uuid::new_v4().simple());
    super::validate(&pty, &id).map_err(TerminalError::NotStarted)?;
    let log_path = pty.join(format!("{id}.startup.log"));
    let log = OpenOptions::new()
        .write(true)
        .create_new(true)
        .mode(0o600)
        .open(&log_path)
        .map_err(TerminalError::NotStarted)?;
    let created_ms = now_ms();
    let mut argv: Vec<OsString> = vec![
        "__pty-serve".into(),
        "--terminal-owner".into(),
        owner.identity.into(),
        "--member-pid".into(),
        owner.pid.to_string().into(),
        "--member-start".into(),
        owner.start.into(),
        "--created-ms".into(),
        created_ms.to_string().into(),
        "--terminal-directory".into(),
        directory.as_os_str().into(),
        pty.as_os_str().into(),
        id.clone().into(),
        "80".into(),
        "24".into(),
    ];
    argv.extend(shell.iter().map(OsString::from));
    let uncertain = |cause: io::Error| TerminalError::Unconfirmed {
        id: id.clone(),
        cause,
    };
    detached::start_line(executable, &argv, log, b"ready ", None).map_err(|error| {
        uncertain(io::Error::other(format!(
            "terminal startup is not confirmed: {error}; diagnostics: {}",
            log_path.display()
        )))
    })?;
    let terminal = ask(&pty, &id, Instant::now() + Duration::from_secs(3)).map_err(uncertain)?;
    let _ = fs::remove_file(&log_path);
    match terminal {
        Some(answer) if answer.owner == owner.identity => Ok(answer.terminal(&pty, id)),
        _ => Err(uncertain(io::Error::other(
            "the terminal did not name its owner",
        ))),
    }
}

/// The live terminals of `identity`, oldest first. All supervisors are asked in parallel
/// within one `PER_SOCKET`; one that does not answer, or names another owner, is left out.
pub fn list(paths: &ConfigPaths, identity: &str) -> Vec<Terminal> {
    list_owned(paths, &[identity.to_owned()])
        .remove(identity)
        .unwrap_or_default()
}

/// The live terminals of each of `identities`, oldest first, from one scan (#6301): every
/// supervisor is asked once and in parallel within one `PER_SOCKET`, whatever the number of
/// members, and each terminal goes to the owner it names. Every requested identity is a key.
pub fn list_owned(
    paths: &ConfigPaths,
    identities: &[String],
) -> std::collections::BTreeMap<String, Vec<Terminal>> {
    let mut owned: std::collections::BTreeMap<String, Vec<Terminal>> = identities
        .iter()
        .map(|identity| (identity.clone(), Vec::new()))
        .collect();
    let pty = paths.pty_directory();
    // Every supervisor is asked at once, so hung ones cost one `PER_SOCKET` in all.
    let deadline = Instant::now() + PER_SOCKET;
    let (sender, answers) = mpsc::channel();
    let ids = terminal_ids(&pty);
    for id in &ids {
        let (sender, pty, id) = (sender.clone(), pty.clone(), id.clone());
        std::thread::spawn(move || {
            let answer = ask(&pty, &id, deadline).ok().flatten();
            let _ = sender.send((id, answer));
        });
    }
    drop(sender);
    for _ in &ids {
        let remaining = deadline.saturating_duration_since(Instant::now());
        let Ok((id, answer)) = answers.recv_timeout(remaining + Duration::from_millis(50)) else {
            break;
        };
        if let Some(answer) = answer
            && let Some(terminals) = owned.get_mut(&answer.owner)
        {
            terminals.push(answer.terminal(&pty, id));
        }
    }
    for terminals in owned.values_mut() {
        terminals.sort_by(|a, b| a.created_ms.cmp(&b.created_ms).then(a.id.cmp(&b.id)));
    }
    owned
}

/// A command is submitted at most once. An error after sending leaves the effect unknown;
/// callers must never turn it into an automatic retry.
#[derive(Debug)]
pub(crate) enum RunError {
    NotFound,
    Unavailable(io::Error),
    Unsupported,
    Refused(tmt_pty_protocol::TerminalRunResult),
    Unconfirmed(io::Error),
}

pub(crate) fn run(
    paths: &ConfigPaths,
    id: &str,
    owner: &Owner<'_>,
    command: &str,
) -> Result<(), RunError> {
    let pty = paths.pty_directory();
    if !is_terminal_id(id) || super::validate(&pty, id).is_err() {
        return Err(RunError::NotFound);
    }
    let mut client = Connection::connect(&pty, id).map_err(|error| {
        if error.kind() == io::ErrorKind::NotFound {
            RunError::NotFound
        } else {
            RunError::Unavailable(error)
        }
    })?;
    // Only a supervisor that says so runs a multi-line script as one unit; an older one or
    // a non-POSIX shell is never sent one (#7254).
    let ControlReply::Capabilities {
        terminal_run: true,
        terminal_script,
        ..
    } = client
        .control(Control::Capabilities, PER_SOCKET)
        .map_err(RunError::Unavailable)?
    else {
        return Err(RunError::Unsupported);
    };
    if tmt_pty_protocol::staged(command) && !terminal_script {
        return Err(RunError::Unsupported);
    }
    match client
        .control(
            Control::TerminalRun {
                owner: owner.identity.to_owned(),
                member_pid: owner.pid,
                member_start: owner.start.to_owned(),
                command: command.to_owned(),
            },
            PER_SOCKET,
        )
        .map_err(RunError::Unconfirmed)?
    {
        ControlReply::TerminalRan(tmt_pty_protocol::TerminalRunResult::Submitted) => Ok(()),
        ControlReply::TerminalRan(result) => Err(RunError::Refused(result)),
        _ => Err(RunError::Unconfirmed(io::Error::other(
            "unexpected terminal run reply",
        ))),
    }
}

const SAVED_PREFIX: &str = "saved_";

pub fn is_saved_shell_id(id: &str) -> bool {
    id.strip_prefix(SAVED_PREFIX).is_some_and(|hex| {
        hex.len() == 32
            && hex
                .bytes()
                .all(|byte| byte.is_ascii_digit() || (b'a'..=b'f').contains(&byte))
    })
}

pub(crate) fn new_saved_shell_id() -> String {
    format!("{SAVED_PREFIX}{}", uuid::Uuid::new_v4().simple())
}

/// A saved shell lives under its saved record ID, outside the member-terminal
/// namespace. Its socket and own supervisor incarnation prove attachment.
pub(crate) struct SavedShellView {
    pub terminal: Terminal,
    pub process: tmt_core::endpoint::ProcessIncarnation,
}

fn saved_unknown(message: &'static str) -> TerminalError {
    TerminalError::CloseUnconfirmed(io::Error::other(message))
}

fn saved_process_gone(process: &tmt_core::endpoint::ProcessIncarnation, deadline: Instant) -> bool {
    use tmt_core::binding::session::RuntimeLiveness;
    matches!(
        observe_runtime_process(&UnixCommandRunner, process.pid(), deadline),
        Ok(observation) if observation.matches(process) == RuntimeLiveness::Gone
    )
}

fn connect_saved_shell(
    paths: &ConfigPaths,
    owner: &str,
    id: &str,
    expected: Option<&tmt_core::endpoint::ProcessIncarnation>,
    deadline: Instant,
) -> Result<Option<(Connection, SavedShellView)>, TerminalError> {
    use tmt_core::endpoint::ProcessIncarnation;

    let pty = paths.pty_directory();
    if !is_saved_shell_id(id) || super::validate(&pty, id).is_err() {
        return Err(TerminalError::NotFound);
    }
    let socket = socket_path(&pty, id);
    match fs::symlink_metadata(&socket) {
        Err(error) if error.kind() == io::ErrorKind::NotFound => {
            let gone = if let Some(process) = expected {
                saved_process_gone(process, deadline)
            } else {
                // The API operation lock excludes a concurrent launcher for this reservation.
                // A free supervisor lock plus an absent socket excludes a live holder.
                file_lock::exclusive(&super::lock_path(&pty, id)).is_ok_and(|_lock| {
                    matches!(fs::symlink_metadata(&socket), Err(error) if error.kind() == io::ErrorKind::NotFound)
                })
            };
            return if gone {
                Ok(None)
            } else {
                Err(saved_unknown("the saved shell's absence is unconfirmed"))
            };
        }
        Ok(metadata) if std::os::unix::fs::FileTypeExt::is_socket(&metadata.file_type()) => {}
        _ => {
            return Err(saved_unknown(
                "the saved shell socket could not be verified",
            ));
        }
    }
    let mut client =
        Connection::connect_until(&pty, id, deadline).map_err(TerminalError::CloseUnconfirmed)?;
    let left = || {
        deadline
            .saturating_duration_since(Instant::now())
            .max(Duration::from_millis(1))
    };
    let ControlReply::Terminal {
        owner: reported,
        created_ms,
        busy,
    } = client
        .control(Control::Terminal, left())
        .map_err(TerminalError::CloseUnconfirmed)?
    else {
        return Err(saved_unknown(
            "the socket did not name a saved terminal owner",
        ));
    };
    if reported != owner {
        return Err(saved_unknown("the saved shell's owner changed"));
    }
    let ControlReply::State {
        supervisor_pid,
        ended: None,
        ..
    } = client
        .control(Control::Inspect, left())
        .map_err(TerminalError::CloseUnconfirmed)?
    else {
        return Err(saved_unknown(
            "the saved shell did not confirm its live supervisor",
        ));
    };
    let process = match observe_runtime_process(&UnixCommandRunner, supervisor_pid.into(), deadline)
    {
        Ok(ProcessObservation::Live(process)) => process,
        _ => return Err(saved_unknown("the saved shell incarnation is unconfirmed")),
    };
    if expected.is_some_and(|previous: &ProcessIncarnation| previous != &process) {
        return Err(saved_unknown("the saved shell's supervisor changed"));
    }
    let terminal = Answer {
        owner: reported,
        created_ms,
        busy,
        shell: None,
        program: None,
        name: None,
    }
    .terminal(&pty, id.into());
    Ok(Some((client, SavedShellView { terminal, process })))
}

pub(crate) fn saved_shell(
    paths: &ConfigPaths,
    owner: &str,
    id: &str,
    expected: Option<&tmt_core::endpoint::ProcessIncarnation>,
) -> Result<Option<SavedShellView>, TerminalError> {
    connect_saved_shell(paths, owner, id, expected, Instant::now() + CLOSE_WAIT)
        .map(|opened| opened.map(|(_, view)| view))
}

pub(crate) fn start_saved_shell(
    executable: &OsStr,
    paths: &ConfigPaths,
    owner: &str,
    id: &str,
    directory: &Path,
    shell: &[String],
) -> Result<SavedShellView, TerminalError> {
    let pty = paths.pty_directory();
    if !is_saved_shell_id(id) {
        return Err(TerminalError::NotFound);
    }
    ensure_private_directory(&pty).map_err(TerminalError::NotStarted)?;
    super::validate(&pty, id).map_err(TerminalError::NotStarted)?;
    let log_path = pty.join(format!("{id}.startup.log"));
    let log = OpenOptions::new()
        .write(true)
        .create_new(true)
        .mode(0o600)
        .open(&log_path)
        .map_err(TerminalError::NotStarted)?;
    let mut argv: Vec<OsString> = vec![
        "__pty-serve".into(),
        "--terminal-owner".into(),
        owner.into(),
        "--created-ms".into(),
        now_ms().to_string().into(),
        "--terminal-directory".into(),
        directory.as_os_str().into(),
        pty.as_os_str().into(),
        id.into(),
        "80".into(),
        "24".into(),
    ];
    argv.extend(shell.iter().map(OsString::from));
    let unconfirmed = |cause: io::Error| TerminalError::Unconfirmed {
        id: id.into(),
        cause,
    };
    let started = detached::start_line(executable, &argv, log, b"ready ", None);
    let _ = fs::remove_file(&log_path);
    started.map_err(unconfirmed)?;
    saved_shell(paths, owner, id, None)
        .map_err(|error| unconfirmed(io::Error::other(error)))?
        .ok_or_else(|| unconfirmed(io::Error::other("saved shell stopped before verification")))
}

pub(crate) fn close_saved_shell(
    paths: &ConfigPaths,
    owner: &str,
    id: &str,
    expected: Option<&tmt_core::endpoint::ProcessIncarnation>,
    force: bool,
) -> Result<(), TerminalError> {
    let deadline = Instant::now() + CLOSE_WAIT;
    let Some((client, view)) = connect_saved_shell(paths, owner, id, expected, deadline)? else {
        return Ok(());
    };
    if view.terminal.busy && !force {
        return Err(TerminalError::Busy);
    }
    close_connected(&paths.pty_directory(), id, client, deadline)?;
    while Instant::now() < deadline {
        if saved_process_gone(&view.process, deadline) {
            return Ok(());
        }
        std::thread::sleep(Duration::from_millis(20));
    }
    Err(saved_unknown(
        "the saved shell supervisor did not confirm exit",
    ))
}

#[derive(Debug)]
pub(crate) enum RenameError {
    NotFound,
    Unsupported,
    Unavailable(io::Error),
}

pub(crate) fn rename(paths: &ConfigPaths, id: &str, name: Option<&str>) -> Result<(), RenameError> {
    let pty = paths.pty_directory();
    if !is_terminal_id(id) || super::validate(&pty, id).is_err() {
        return Err(RenameError::NotFound);
    }
    let deadline = Instant::now() + PER_SOCKET;
    let mut client =
        Connection::connect_until(&pty, id, deadline).map_err(|error| match error.kind() {
            io::ErrorKind::NotFound | io::ErrorKind::ConnectionRefused => RenameError::NotFound,
            _ => RenameError::Unavailable(error),
        })?;
    let remaining = || deadline.saturating_duration_since(Instant::now());
    if !matches!(
        client
            .control(Control::Capabilities, remaining())
            .map_err(RenameError::Unavailable)?,
        ControlReply::Capabilities {
            terminal_rename: true,
            ..
        }
    ) {
        return Err(RenameError::Unsupported);
    }
    match client
        .control(
            Control::TerminalRename(name.map(str::to_owned)),
            remaining(),
        )
        .map_err(RenameError::Unavailable)?
    {
        ControlReply::Applied(true) => Ok(()),
        ControlReply::Applied(false) => Err(RenameError::NotFound),
        _ => Err(RenameError::Unavailable(io::Error::other(
            "unexpected terminal rename reply",
        ))),
    }
}

/// At most this many snapshot bytes are read for `terminal.read`; a larger screen fails whole.
pub(crate) const READ_LIMIT: usize = 1024 * 1024;

/// `terminal.read` waits this long for the whole snapshot.
const READ_WAIT: Duration = Duration::from_secs(1);

/// One extra terminal's visible screen as plain text: one line per row, trailing spaces
/// trimmed, without scrollback.
#[derive(Debug, PartialEq, Eq)]
pub(crate) struct ScreenText {
    pub cols: u16,
    pub rows: u16,
    pub cursor: (u16, u16),
    pub lines: Vec<String>,
}

impl ScreenText {
    /// Applies a snapshot to an empty terminal of its size, as a stream view does.
    fn from_snapshot(size: tmt_pty_protocol::Size, bytes: &[u8]) -> Self {
        let mut parser = vt100::Parser::new(
            std::num::NonZeroU16::new(size.rows).unwrap_or(std::num::NonZeroU16::MIN),
            std::num::NonZeroU16::new(size.cols).unwrap_or(std::num::NonZeroU16::MIN),
            0,
        );
        parser.process(bytes);
        let screen = parser.screen();
        Self {
            cols: size.cols,
            rows: size.rows,
            cursor: screen.cursor_position(),
            lines: screen
                .rows(0, size.cols)
                // Cell text is untrusted: control, bidi and hidden format characters are dropped.
                .map(|row| {
                    tmt_pty_protocol::sanitize_output(row.as_bytes())
                        .trim_end()
                        .to_owned()
                })
                .collect(),
        }
    }
}

#[derive(Debug)]
pub(crate) enum ReadError {
    NotFound,
    TooLarge,
    Unavailable(io::Error),
}

/// Reads terminal `id`'s current screen. The connection only says Hello, asks for one
/// Snapshot and detaches. It never resizes, types or takes the terminal, so the size and
/// input of anyone viewing it are unchanged.
pub(crate) fn read(paths: &ConfigPaths, id: &str) -> Result<ScreenText, ReadError> {
    use tmt_pty_protocol::{ClientMessage, ServerMessage};
    let pty = paths.pty_directory();
    if !is_terminal_id(id) || super::validate(&pty, id).is_err() {
        return Err(ReadError::NotFound);
    }
    let deadline = Instant::now() + READ_WAIT;
    let mut client =
        Connection::connect_until(&pty, id, deadline).map_err(|error| match error.kind() {
            io::ErrorKind::NotFound | io::ErrorKind::ConnectionRefused => ReadError::NotFound,
            _ => ReadError::Unavailable(error),
        })?;
    client
        .send(&ClientMessage::Snapshot)
        .map_err(ReadError::Unavailable)?;
    let mut bytes = Vec::new();
    let mut started = false;
    let result = loop {
        let remaining = deadline.saturating_duration_since(Instant::now());
        let message = match client.receive(remaining) {
            Ok(Some(message)) => message,
            Ok(None) => {
                break Err(ReadError::Unavailable(io::Error::new(
                    io::ErrorKind::TimedOut,
                    "the terminal did not send its screen in time",
                )));
            }
            Err(error) if error.kind() == io::ErrorKind::UnexpectedEof => {
                break Err(ReadError::NotFound);
            }
            Err(error) => break Err(ReadError::Unavailable(error)),
        };
        match message {
            // A second start discards a snapshot not yet complete.
            ServerMessage::SnapshotStart => {
                started = true;
                bytes.clear();
            }
            ServerMessage::SnapshotData(data) if started => {
                if bytes.len() + data.len() > READ_LIMIT {
                    break Err(ReadError::TooLarge);
                }
                bytes.extend_from_slice(&data);
            }
            ServerMessage::SnapshotEnd(size) if started => {
                break Ok(ScreenText::from_snapshot(size, &bytes));
            }
            // An extra terminal ends with its shell.
            ServerMessage::Exited(_) => break Err(ReadError::NotFound),
            ServerMessage::Evicted(_) | ServerMessage::Refused(_) => {
                break Err(ReadError::Unavailable(io::Error::other(
                    "the terminal dropped this reader",
                )));
            }
            // Output before the snapshot is superseded by it.
            _ => {}
        }
    };
    let _ = client.send(&ClientMessage::Detach);
    result
}

/// Who owns live terminal `id`, and its label: its name, else `Terminal N` by its place
/// among the owner's live terminals, oldest first. `None` when no supervisor answers as it.
pub(crate) fn owner(paths: &ConfigPaths, id: &str) -> Option<(String, String)> {
    let pty = paths.pty_directory();
    if !is_terminal_id(id) || super::validate(&pty, id).is_err() {
        return None;
    }
    let answer = ask(&pty, id, Instant::now() + PER_SOCKET).ok()??;
    let label = match answer.name {
        Some(name) => name,
        None => {
            let place = list(paths, &answer.owner)
                .iter()
                .position(|terminal| terminal.id == id)?;
            format!("Terminal {}", place + 1)
        }
    };
    Some((answer.owner, label))
}

/// Closes terminal `id`: refused while busy unless `force`, then confirmed once its
/// supervisor ended.
pub fn close(paths: &ConfigPaths, id: &str, force: bool) -> Result<(), TerminalError> {
    let pty = paths.pty_directory();
    if !is_terminal_id(id) || super::validate(&pty, id).is_err() {
        return Err(TerminalError::NotFound);
    }
    let Some(answer) = ask(&pty, id, Instant::now() + PER_SOCKET).ok().flatten() else {
        return Err(TerminalError::NotFound);
    };
    if answer.busy && !force {
        return Err(TerminalError::Busy);
    }
    close_now(&pty, id, Instant::now() + CLOSE_WAIT)
}

/// Closes every terminal of `identity` at once, within one `CLOSE_WAIT`; returns the ids
/// still running afterwards. Used when the member is closed or removed.
pub fn close_all(paths: &ConfigPaths, identity: &str) -> Vec<String> {
    let pty = paths.pty_directory();
    let deadline = Instant::now() + CLOSE_WAIT;
    let (sender, results) = mpsc::channel();
    let ids: Vec<_> = list(paths, identity).into_iter().map(|t| t.id).collect();
    for id in &ids {
        let (sender, pty, id) = (sender.clone(), pty.clone(), id.clone());
        std::thread::spawn(move || {
            let closed = close_now(&pty, &id, deadline).is_ok();
            let _ = sender.send((id, closed));
        });
    }
    drop(sender);
    let mut left = Vec::new();
    let mut answered = 0;
    while answered < ids.len() {
        let wait = deadline.saturating_duration_since(Instant::now()) + Duration::from_millis(200);
        match results.recv_timeout(wait) {
            Ok((id, closed)) => {
                answered += 1;
                if !closed {
                    left.push(id);
                }
            }
            Err(_) => break,
        }
    }
    // A close that never answered counts as still running.
    let unanswered: Vec<_> = ids
        .into_iter()
        .filter(|id| socket_path(&pty, id).exists() && !left.contains(id))
        .collect();
    left.extend(unanswered);
    left.sort();
    left.dedup();
    left
}

fn close_now(pty: &Path, id: &str, deadline: Instant) -> Result<(), TerminalError> {
    let client =
        Connection::connect_until(pty, id, deadline).map_err(|_| TerminalError::NotFound)?;
    close_connected(pty, id, client, deadline)
}

fn close_connected(
    pty: &Path,
    id: &str,
    mut client: Connection,
    deadline: Instant,
) -> Result<(), TerminalError> {
    let remaining = deadline.saturating_duration_since(Instant::now());
    match client.control(Control::Close, remaining.max(Duration::from_millis(1))) {
        Ok(ControlReply::Applied(true)) => {}
        Ok(other) => {
            return Err(TerminalError::CloseUnconfirmed(io::Error::other(format!(
                "unexpected answer {other:?}"
            ))));
        }
        Err(error) => return Err(TerminalError::CloseUnconfirmed(error)),
    }
    drop(client);
    // The supervisor removes its socket when it has ended.
    while socket_path(pty, id).exists() {
        if Instant::now() >= deadline {
            return Err(TerminalError::CloseUnconfirmed(io::Error::new(
                io::ErrorKind::TimedOut,
                "the terminal did not end in time",
            )));
        }
        std::thread::sleep(Duration::from_millis(20));
    }
    Ok(())
}

/// What a terminal supervisor says about itself, `None` from anything else. A
/// supervisor that grants the terminal-detail capability also names its shell and
/// foreground program; an older one is asked the released `Control::Terminal`.
fn ask(pty: &Path, id: &str, deadline: Instant) -> io::Result<Option<Answer>> {
    let mut client = Connection::connect_until(pty, id, deadline)?;
    let remaining = || {
        deadline
            .saturating_duration_since(Instant::now())
            .max(Duration::from_millis(1))
    };
    let request = match client.control(Control::Capabilities, remaining())? {
        ControlReply::Capabilities {
            terminal_rename: true,
            ..
        } => Control::TerminalNamedDetail,
        ControlReply::Capabilities {
            terminal_detail: true,
            ..
        } => Control::TerminalDetail,
        _ => Control::Terminal,
    };
    Ok(match client.control(request, remaining())? {
        ControlReply::Terminal {
            owner,
            created_ms,
            busy,
        } => Some(Answer {
            owner,
            created_ms,
            busy,
            shell: None,
            program: None,
            name: None,
        }),
        ControlReply::TerminalDetail {
            owner,
            created_ms,
            busy,
            shell,
            program,
            name,
        } => Some(Answer {
            owner,
            created_ms,
            busy,
            shell,
            program,
            name,
        }),
        _ => None,
    })
}

/// The `term_` ids with a socket in the pty directory.
fn terminal_ids(pty: &Path) -> Vec<String> {
    let Ok(entries) = fs::read_dir(pty) else {
        return Vec::new();
    };
    entries
        .flatten()
        .filter_map(|entry| {
            let name = entry.file_name().into_string().ok()?;
            let id = name.strip_suffix(".sock")?;
            (id.starts_with(PREFIX) && super::validate(pty, id).is_ok()).then(|| id.to_owned())
        })
        .collect()
}

/// Serialize saved-shell reservation, startup, recovery and removal. The fixed
/// lock has one inode per data root and never requires a transaction during I/O.
pub(crate) fn saved_shell_operation(
    paths: &ConfigPaths,
) -> Result<nix::fcntl::Flock<fs::File>, TerminalError> {
    let pty = paths.pty_directory();
    ensure_private_directory(&pty).map_err(TerminalError::CloseUnconfirmed)?;
    open_lock(&pty, "saved-shell").map_err(TerminalError::CloseUnconfirmed)
}

/// One open at a time per member. The name is not a supervisor id, so startup reclamation
/// leaves it alone.
fn open_lock(pty: &Path, identity: &str) -> io::Result<nix::fcntl::Flock<fs::File>> {
    let path = pty.join(format!("open-{}.lock", identity.replace('-', "")));
    let deadline = Instant::now() + OPEN_LOCK_WAIT;
    loop {
        match file_lock::exclusive(&path) {
            Ok(lock) => return Ok(lock),
            Err(error)
                if error.kind() == io::ErrorKind::WouldBlock && Instant::now() < deadline =>
            {
                std::thread::sleep(Duration::from_millis(20));
            }
            Err(error) => return Err(error),
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn own_start() -> String {
        match observe_runtime_process(
            &UnixCommandRunner,
            u64::from(std::process::id()),
            Instant::now() + Duration::from_secs(3),
        )
        .unwrap()
        {
            ProcessObservation::Live(process) => process.start_identity().to_owned(),
            other => panic!("{other:?}"),
        }
    }

    /// Calls the check as the supervisor loop does until `until` holds; every call must
    /// return at once, since the start comparison runs on a helper thread.
    fn calls_until(check: &mut Box<dyn FnMut() -> bool + Send>, until: bool) {
        let deadline = Instant::now() + Duration::from_secs(10);
        loop {
            let started = Instant::now();
            let alive = check();
            assert!(
                started.elapsed() < Duration::from_millis(50),
                "the check blocked the loop for {:?}",
                started.elapsed()
            );
            if alive == until {
                return;
            }
            assert!(Instant::now() < deadline, "never {until}");
            std::thread::sleep(Duration::from_millis(10));
        }
    }

    #[test]
    fn the_member_check_never_blocks_and_ends_only_on_proof() {
        let pid = u64::from(std::process::id());
        // The same incarnation stays alive through several start comparisons.
        let mut same = member_alive_every(pid, own_start(), Duration::from_millis(20));
        let until = Instant::now() + Duration::from_millis(300);
        while Instant::now() < until {
            calls_until(&mut same, true);
        }

        // A live PID with another start is a reused PID: gone, found off the loop.
        let mut reused = member_alive_every(pid, "ps-v1:another".into(), START_CHECK);
        calls_until(&mut reused, false);

        // A PID that is gone ends the terminal on the first call.
        let mut child = std::process::Command::new("/bin/sh")
            .args(["-c", "exit 0"])
            .spawn()
            .unwrap();
        let gone = u64::from(child.id());
        child.wait().unwrap();
        let mut ended = member_alive_every(gone, own_start(), START_CHECK);
        assert!(!ended());
    }
}
