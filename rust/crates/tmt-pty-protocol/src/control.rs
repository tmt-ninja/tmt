//! Core-internal controls, on the supervisor socket at protocol version 1.
//! These kinds are separate from the attach stream; they are not its public API.

use crate::{Exit, Frame, MAX_PAYLOAD, ProtocolError};

const INSPECT: u8 = 0x20;
const PUBLISH: u8 = 0x21;
const CLEAR: u8 = 0x22;
const CAPTURE: u8 = 0x23;
const PASTE: u8 = 0x24;
const ENTER: u8 = 0x25;
const AWAIT_LAUNCH: u8 = 0x26;
const LAUNCH_READY: u8 = 0x27;
const WAIT_LAUNCHER: u8 = 0x28;
const PUBLISH_IF: u8 = 0x29;
const CAPABILITIES: u8 = 0x2a;
const RESUME: u8 = 0x2b;
const RELAUNCH: u8 = 0x2c;
const CLOSE: u8 = 0x2d;
const TERMINAL: u8 = 0x2e;
const TERMINAL_DETAIL: u8 = 0x2f;
const TERMINAL_RUN: u8 = 0x30;
const TERMINAL_RENAME: u8 = 0x31;
const TERMINAL_NAMED_DETAIL: u8 = 0x32;
const STOP_KEY: u8 = 0x33;
const FEATURES: u8 = 0x34;
const STATE: u8 = 0xa0;
const APPLIED: u8 = 0xa1;
const SCREEN: u8 = 0xa2;
const ERROR: u8 = 0xa3;
const LAUNCHED: u8 = 0xa4;
const CAPABILITY_FLAGS: u8 = 0xa5;
const TERMINAL_OWNER: u8 = 0xa6;
const TERMINAL_DETAILS: u8 = 0xa7;
const TERMINAL_RAN: u8 = 0xa8;
const TERMINAL_NAMED_DETAILS: u8 = 0xa9;
const STOP_KEYED: u8 = 0xaa;
const FEATURE_BITS: u8 = 0xab;
/// Bit 0 of `ControlReply::Features`: a member supervisor answers `Control::StopKey` (#7252).
pub const FEATURE_STOP_KEYS: u32 = 0x1;
/// The longest driver quit command `Control::StopKey` types.
pub const STOP_COMMAND_LIMIT: usize = 16;
/// Bit 0 of the capability flags: the supervisor answers `Control::Resume`.
const RESUME_FLAG: u8 = 0x01;
/// Bit 1: the supervisor keeps its terminal after the program ends and answers
/// `Control::Relaunch`.
const RELAUNCH_FLAG: u8 = 0x02;
/// Bit 2: the supervisor answers `Control::Close`.
const CLOSE_FLAG: u8 = 0x04;
/// Bit 3: the supervisor serves one of a member's extra terminals and answers
/// `Control::Terminal`.
const TERMINAL_FLAG: u8 = 0x08;
/// Bit 4: the extra terminal also answers `Control::TerminalDetail` (#6112).
const TERMINAL_DETAIL_FLAG: u8 = 0x10;
const TERMINAL_RUN_FLAG: u8 = 0x20;
const TERMINAL_RENAME_FLAG: u8 = 0x40;
/// Bit 7: the terminal's shell runs a multi-line script as one unit (#7254). The byte is now
/// full: a further capability needs a new reply, which older readers refuse.
const TERMINAL_SCRIPT_FLAG: u8 = 0x80;
/// Maximum bytes in a human-confirmed, single-line terminal command.
pub const COMMAND_LIMIT: usize = 4096;

/// Commands shown in a confirmation must contain no hidden input or line breaks.
pub fn valid_command(command: &str) -> bool {
    !command.trim().is_empty()
        && command.len() <= COMMAND_LIMIT
        && !command.chars().any(|c| c.is_control() || hidden(c))
}

/// A human-confirmed shell script: like [`valid_command`], but LF and TAB are allowed and
/// CRLF becomes LF. Returns the normalized script that alone may run (#7254).
pub fn script(command: &str) -> Option<String> {
    let script = command.replace("\r\n", "\n");
    (!script.trim().is_empty()
        && script.len() <= COMMAND_LIMIT
        && !script
            .chars()
            .any(|c| (c.is_control() && !matches!(c, '\n' | '\t')) || hidden(c)))
    .then_some(script)
}

/// Whether a terminal must run this admitted script from a file rather than type it: a
/// typed LF would submit early and a typed TAB would ask the shell to complete (#7254).
pub fn staged(script: &str) -> bool {
    script.contains(['\n', '\t'])
}

/// Format characters that hide or reorder what a confirmation shows.
fn hidden(c: char) -> bool {
    matches!(c, '\u{00ad}' | '\u{034f}' | '\u{061c}' | '\u{180e}' | '\u{200b}'..='\u{200f}' | '\u{2028}'..='\u{202e}' | '\u{2060}'..='\u{206f}' | '\u{feff}' | '\u{fff9}'..='\u{fffb}')
}
/// A shell or program name is display text; this bounds it in bytes.
pub const NAME_LIMIT: usize = 64;
/// An identity UUID and a start identity are short; this bounds a reply.
const OWNER_LIMIT: usize = 128;
/// At most this many program words in one relaunch.
const PROGRAM_WORDS: usize = 256;
const KEY_LIMIT: usize = 128;
const MARKER_LIMIT: usize = 2048;

/// One Core operation. Paste is not a real keystroke and never changes the size.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Control {
    Inspect,
    /// Ask which optional controls are supported. A supervisor that answers at
    /// all supports conditional publication; older ones reply `Applied(true)`,
    /// newer ones `ControlReply::Capabilities` with further flags.
    Capabilities,
    /// Legacy v1 publication frame, retained for existing clients.
    Publish {
        pane_pid: u32,
        key: String,
        marker: String,
    },
    /// Conditional publication; None expects an empty marker.
    PublishIf {
        pane_pid: u32,
        key: String,
        expected_key: Option<String>,
        marker: String,
    },
    Clear {
        key: String,
    },
    Capture,
    Paste(Vec<u8>),
    Enter,
    /// Wait for the managed wrapper to finish launch admission; output still flows.
    AwaitLaunch,
    /// Gate managed preparation until its launcher is listening for the result.
    WaitLauncher,
    /// A launch receipt, never binding or runtime authority.
    LaunchReady {
        pane_pid: u32,
    },
    /// Continue a member stopped by job control. Idempotent; a supervisor
    /// that predates it closes the connection on the unknown kind.
    Resume,
    /// Start a new program on the kept terminal of a member whose program has
    /// ended. Refused while a program runs; `kind` is recorded, not interpreted.
    Relaunch {
        kind: RelaunchKind,
        program: Vec<String>,
    },
    /// End the supervisor: hang up a running program, tell clients, remove the
    /// socket and lock. Idempotent from Core's side.
    Close,
    /// Ask an extra terminal whose it is and whether a program other than its
    /// shell runs there (#5991). A member supervisor closes the connection.
    Terminal,
    /// `Terminal` plus the names of its shell and of the program in the
    /// foreground (#6112). Only a supervisor that sets the terminal-detail
    /// capability answers it; the reply to `Terminal` keeps its released bytes,
    /// because a released decoder refuses trailing bytes.
    TerminalDetail,
    /// Details including the name, on a supervisor that grants the rename capability.
    TerminalNamedDetail,
    /// Set or clear the display name of this live extra terminal.
    TerminalRename(Option<String>),
    /// Submit once to an extra terminal's idle shell, only for this member launch.
    TerminalRun {
        owner: String,
        member_pid: u64,
        member_start: String,
        command: String,
    },
    /// Ask which features beyond the one-byte `Capabilities` the supervisor has, as
    /// `ControlReply::Features`. An older supervisor refuses the unknown kind and acts on
    /// nothing, so its answer is no features.
    Features,
    /// Type one key of the agent's own quit for `tmt stop`, only while the exact process
    /// `pid`/`start` leads the terminal's foreground group (#7252). Never a typing channel:
    /// the key is Escape, Enter or a short slash command.
    StopKey {
        pid: u64,
        start: String,
        key: StopKey,
    },
}

/// One key of a driver's quit sequence.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum StopKey {
    Escape,
    Enter,
    /// A slash command such as `/exit`: `/` and 1-15 lowercase ASCII letters.
    Command(String),
}

/// Whether `text` is a quit command `Control::StopKey` may type.
pub fn stop_command(text: &str) -> bool {
    text.len() <= STOP_COMMAND_LIMIT
        && text
            .strip_prefix('/')
            .is_some_and(|name| !name.is_empty() && name.bytes().all(|b| b.is_ascii_lowercase()))
}

/// Closed result of `Control::StopKey`: typed, or refused with nothing typed.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum StopKeyResult {
    Typed,
    /// Another process group holds the terminal's foreground.
    NotForeground,
    /// The process is gone or is not the recorded incarnation.
    Replaced,
    /// Input is pending, the member is paused or the terminal is closing.
    Busy,
}

/// Closed result of an atomic ownership/foreground check and submission.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum TerminalRunResult {
    Submitted,
    Stale,
    Busy,
    Ended,
}

/// What a relaunch starts. Only `Shell` changes what the supervisor reports:
/// a shell is not the member's agent, so it never takes the member's pane PID.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum RelaunchKind {
    Resume,
    New,
    Shell,
}

impl RelaunchKind {
    fn byte(self) -> u8 {
        match self {
            Self::Resume => 0,
            Self::New => 1,
            Self::Shell => 2,
        }
    }
}

/// A reply to the one outstanding control on a connection. Output can precede it.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum ControlReply {
    State {
        supervisor_pid: u32,
        pane_pid: u32,
        key_idle_ms: Option<u64>,
        marker: Option<String>,
        /// The member is stopped by job control. One trailing byte; a payload
        /// from a supervisor that predates it omits the byte and reads as false.
        paused: bool,
        /// How the member's program ended, while no program runs on the kept
        /// terminal. With `shell` and `relaunching`, a trailing group of seven
        /// bytes that older supervisors omit (read as none and false).
        ended: Option<Exit>,
        /// A relaunched shell, not the member's agent, holds the terminal.
        shell: bool,
        /// A relaunched agent launcher has not yet bound: `pane_pid` and
        /// `marker` are in transition, and the binding they replace is restored
        /// if the launcher ends first, so no reader may judge that binding lost.
        relaunching: bool,
    },
    Applied(bool),
    TerminalRan(TerminalRunResult),
    Screen(String),
    Error(String),
    /// The committed binding marker accompanying a managed-launch receipt.
    Launched(String),
    /// The answer to `Control::StopKey`.
    StopKeyed(StopKeyResult),
    /// The answer to `Control::Features`: `FEATURE_*` bits; unknown bits are ignored.
    Features(u32),
    /// The answer to `Control::Capabilities` from a supervisor that has optional
    /// controls beyond conditional publication. One flag byte, every bit assigned since
    /// #7254 (an older reader ignores the bits it does not know).
    Capabilities {
        resume: bool,
        relaunch: bool,
        close: bool,
        terminal: bool,
        terminal_detail: bool,
        terminal_run: bool,
        terminal_rename: bool,
        terminal_script: bool,
    },
    /// The answer to `Control::Terminal`: the identity UUID the terminal was
    /// opened for, when it started (Unix milliseconds), and whether the
    /// terminal's foreground job is not its shell.
    Terminal {
        owner: String,
        created_ms: u64,
        busy: bool,
    },
    /// The answer to `Control::TerminalDetail`. `shell` is the name of the
    /// program the terminal started; `program` names the foreground job's
    /// leader and is present only while `busy`. Both are untrusted display
    /// text, cleaned by [`display_name`] on write and again on read.
    TerminalDetail {
        owner: String,
        created_ms: u64,
        busy: bool,
        shell: Option<String>,
        program: Option<String>,
        /// Only a reply to TerminalNamedDetail can include a custom name.
        name: Option<String>,
    },
}

/// A process or shell name as display text: control characters (ESC among
/// them) and bidirectional overrides are dropped, surrounding space is trimmed,
/// and the result is cut to [`NAME_LIMIT`] bytes on a character boundary.
/// Nothing left reads as no name.
pub fn display_name(raw: &str) -> Option<String> {
    let mut name = String::new();
    for c in raw.trim().chars().filter(|c| {
        !c.is_control() && !matches!(c, '\u{202a}'..='\u{202e}' | '\u{2066}'..='\u{2069}')
    }) {
        if name.len() + c.len_utf8() > NAME_LIMIT {
            break;
        }
        name.push(c);
    }
    let name = name.trim();
    (!name.is_empty()).then(|| name.to_owned())
}

fn malformed() -> ProtocolError {
    ProtocolError::Malformed("invalid Core control payload")
}
fn take<'a>(bytes: &mut &'a [u8], length: usize) -> Result<&'a [u8], ProtocolError> {
    let (value, rest) = bytes.split_at_checked(length).ok_or_else(malformed)?;
    *bytes = rest;
    Ok(value)
}
fn string(bytes: &mut &[u8], limit: usize) -> Result<String, ProtocolError> {
    let size = u16::from_be_bytes(take(bytes, 2)?.try_into().unwrap()) as usize;
    if size > limit {
        return Err(ProtocolError::Oversized);
    }
    std::str::from_utf8(take(bytes, size)?)
        .map(str::to_owned)
        .map_err(|_| malformed())
}
fn put(out: &mut Vec<u8>, text: &str) {
    out.extend_from_slice(
        &u16::try_from(text.len())
            .expect("bounded control string")
            .to_be_bytes(),
    );
    out.extend_from_slice(text.as_bytes());
}
fn done(bytes: &[u8]) -> Result<(), ProtocolError> {
    if bytes.is_empty() {
        Ok(())
    } else {
        Err(malformed())
    }
}
fn nonempty(text: String) -> Result<String, ProtocolError> {
    if text.is_empty() {
        Err(malformed())
    } else {
        Ok(text)
    }
}

impl Frame for Control {
    fn kind(&self) -> u8 {
        match self {
            Self::Inspect => INSPECT,
            Self::Capabilities => CAPABILITIES,
            Self::Publish { .. } => PUBLISH,
            Self::PublishIf { .. } => PUBLISH_IF,
            Self::Clear { .. } => CLEAR,
            Self::Capture => CAPTURE,
            Self::Paste(_) => PASTE,
            Self::Enter => ENTER,
            Self::AwaitLaunch => AWAIT_LAUNCH,
            Self::WaitLauncher => WAIT_LAUNCHER,
            Self::LaunchReady { .. } => LAUNCH_READY,
            Self::Resume => RESUME,
            Self::Relaunch { .. } => RELAUNCH,
            Self::Close => CLOSE,
            Self::Terminal => TERMINAL,
            Self::TerminalDetail => TERMINAL_DETAIL,
            Self::TerminalNamedDetail => TERMINAL_NAMED_DETAIL,
            Self::TerminalRename(_) => TERMINAL_RENAME,
            Self::TerminalRun { .. } => TERMINAL_RUN,
            Self::Features => FEATURES,
            Self::StopKey { .. } => STOP_KEY,
        }
    }
    fn write_payload(&self, out: &mut Vec<u8>) {
        match self {
            Self::Publish {
                pane_pid,
                key,
                marker,
            } => {
                out.extend_from_slice(&pane_pid.to_be_bytes());
                put(out, key);
                put(out, marker);
            }
            Self::PublishIf {
                pane_pid,
                key,
                expected_key,
                marker,
            } => {
                out.extend_from_slice(&pane_pid.to_be_bytes());
                put(out, key);
                put(out, marker);
                put(out, expected_key.as_deref().unwrap_or(""));
            }
            Self::TerminalRun {
                owner,
                member_pid,
                member_start,
                command,
            } => {
                put(out, owner);
                out.extend_from_slice(&member_pid.to_be_bytes());
                put(out, member_start);
                put(out, command);
            }
            Self::StopKey { pid, start, key } => {
                out.extend_from_slice(&pid.to_be_bytes());
                put(out, start);
                match key {
                    StopKey::Escape => out.push(0),
                    StopKey::Enter => out.push(1),
                    StopKey::Command(text) => {
                        out.push(2);
                        put(out, text);
                    }
                }
            }
            Self::TerminalRename(name) => put(out, name.as_deref().unwrap_or("")),
            Self::Clear { key } => put(out, key),
            Self::Paste(bytes) => out.extend_from_slice(bytes),
            Self::LaunchReady { pane_pid } => out.extend_from_slice(&pane_pid.to_be_bytes()),
            Self::Relaunch { kind, program } => {
                out.push(kind.byte());
                out.extend_from_slice(
                    &u16::try_from(program.len())
                        .expect("bounded program words")
                        .to_be_bytes(),
                );
                for word in program {
                    put(out, word);
                }
            }
            Self::Inspect
            | Self::Capabilities
            | Self::Capture
            | Self::Enter
            | Self::AwaitLaunch
            | Self::WaitLauncher
            | Self::Resume
            | Self::Close
            | Self::Terminal
            | Self::TerminalDetail
            | Self::TerminalNamedDetail
            | Self::Features => {}
        }
    }
    fn read(kind: u8, mut bytes: &[u8]) -> Result<Self, ProtocolError> {
        let value = match kind {
            INSPECT => Self::Inspect,
            CAPABILITIES => Self::Capabilities,
            CAPTURE => Self::Capture,
            ENTER => Self::Enter,
            AWAIT_LAUNCH => Self::AwaitLaunch,
            WAIT_LAUNCHER => Self::WaitLauncher,
            RESUME => Self::Resume,
            CLOSE => Self::Close,
            TERMINAL => Self::Terminal,
            TERMINAL_DETAIL => Self::TerminalDetail,
            TERMINAL_NAMED_DETAIL => Self::TerminalNamedDetail,
            FEATURES => Self::Features,
            STOP_KEY => {
                let pid = u64::from_be_bytes(take(&mut bytes, 8)?.try_into().unwrap());
                let start = nonempty(string(&mut bytes, OWNER_LIMIT)?)?;
                let key = match take(&mut bytes, 1)? {
                    [0] => StopKey::Escape,
                    [1] => StopKey::Enter,
                    [2] => {
                        let text = string(&mut bytes, STOP_COMMAND_LIMIT)?;
                        if !stop_command(&text) {
                            return Err(malformed());
                        }
                        StopKey::Command(text)
                    }
                    _ => return Err(malformed()),
                };
                if pid == 0 {
                    return Err(malformed());
                }
                Self::StopKey { pid, start, key }
            }
            TERMINAL_RENAME => {
                let name = string(&mut bytes, NAME_LIMIT)?;
                Self::TerminalRename(if name.is_empty() {
                    None
                } else {
                    Some(display_name(&name).ok_or_else(malformed)?)
                })
            }
            TERMINAL_RUN => {
                let owner = nonempty(string(&mut bytes, OWNER_LIMIT)?)?;
                let member_pid = u64::from_be_bytes(take(&mut bytes, 8)?.try_into().unwrap());
                let member_start = nonempty(string(&mut bytes, OWNER_LIMIT)?)?;
                let command = string(&mut bytes, COMMAND_LIMIT)?;
                // The wire carries only an already-normalized script.
                if member_pid == 0 || script(&command).as_deref() != Some(command.as_str()) {
                    return Err(malformed());
                }
                Self::TerminalRun {
                    owner,
                    member_pid,
                    member_start,
                    command,
                }
            }
            RELAUNCH => {
                let kind = match take(&mut bytes, 1)? {
                    [0] => RelaunchKind::Resume,
                    [1] => RelaunchKind::New,
                    [2] => RelaunchKind::Shell,
                    _ => return Err(malformed()),
                };
                let count = u16::from_be_bytes(take(&mut bytes, 2)?.try_into().unwrap()) as usize;
                if count == 0 || count > PROGRAM_WORDS {
                    return Err(malformed());
                }
                let mut program = Vec::with_capacity(count);
                for _ in 0..count {
                    program.push(string(&mut bytes, MAX_PAYLOAD)?);
                }
                if program[0].is_empty() {
                    return Err(malformed());
                }
                Self::Relaunch { kind, program }
            }
            LAUNCH_READY => {
                let pane_pid = u32::from_be_bytes(take(&mut bytes, 4)?.try_into().unwrap());
                if pane_pid == 0 {
                    return Err(malformed());
                }
                Self::LaunchReady { pane_pid }
            }
            PUBLISH | PUBLISH_IF => {
                let pane_pid = u32::from_be_bytes(take(&mut bytes, 4)?.try_into().unwrap());
                if pane_pid == 0 {
                    return Err(malformed());
                }
                let key = nonempty(string(&mut bytes, KEY_LIMIT)?)?;
                let marker = nonempty(string(&mut bytes, MARKER_LIMIT)?)?;
                if kind == PUBLISH {
                    Self::Publish {
                        pane_pid,
                        key,
                        marker,
                    }
                } else {
                    let expected = string(&mut bytes, KEY_LIMIT)?;
                    Self::PublishIf {
                        pane_pid,
                        key,
                        expected_key: (!expected.is_empty()).then_some(expected),
                        marker,
                    }
                }
            }
            CLEAR => Self::Clear {
                key: nonempty(string(&mut bytes, KEY_LIMIT)?)?,
            },
            PASTE => {
                if bytes.is_empty() || bytes.len() > MAX_PAYLOAD {
                    return Err(malformed());
                }
                let value = Self::Paste(bytes.to_vec());
                bytes = &[];
                value
            }
            other => return Err(ProtocolError::UnknownKind(other)),
        };
        done(bytes)?;
        Ok(value)
    }
}
impl Frame for ControlReply {
    fn kind(&self) -> u8 {
        match self {
            Self::State { .. } => STATE,
            Self::Applied(_) => APPLIED,
            Self::TerminalRan(_) => TERMINAL_RAN,
            Self::Screen(_) => SCREEN,
            Self::Error(_) => ERROR,
            Self::Launched(_) => LAUNCHED,
            Self::StopKeyed(_) => STOP_KEYED,
            Self::Features(_) => FEATURE_BITS,
            Self::Capabilities { .. } => CAPABILITY_FLAGS,
            Self::Terminal { .. } => TERMINAL_OWNER,
            Self::TerminalDetail { name: Some(_), .. } => TERMINAL_NAMED_DETAILS,
            Self::TerminalDetail { name: None, .. } => TERMINAL_DETAILS,
        }
    }
    fn write_payload(&self, out: &mut Vec<u8>) {
        match self {
            Self::State {
                supervisor_pid,
                pane_pid,
                key_idle_ms,
                marker,
                paused,
                ended,
                shell,
                relaunching,
            } => {
                out.extend_from_slice(&supervisor_pid.to_be_bytes());
                out.extend_from_slice(&pane_pid.to_be_bytes());
                out.extend_from_slice(&key_idle_ms.unwrap_or(u64::MAX).to_be_bytes());
                put(out, marker.as_deref().unwrap_or(""));
                out.push(u8::from(*paused));
                let (tag, value) = match ended {
                    None => (0u8, 0),
                    Some(Exit::Code(code)) => (1, *code),
                    Some(Exit::Signal(signal)) => (2, *signal),
                };
                out.push(tag);
                out.extend_from_slice(&value.to_be_bytes());
                out.push(u8::from(*shell));
                out.push(u8::from(*relaunching));
            }
            Self::TerminalRan(result) => out.push(match result {
                TerminalRunResult::Submitted => 0,
                TerminalRunResult::Stale => 1,
                TerminalRunResult::Busy => 2,
                TerminalRunResult::Ended => 3,
            }),
            Self::Applied(value) => out.push(u8::from(*value)),
            Self::StopKeyed(result) => out.push(match result {
                StopKeyResult::Typed => 0,
                StopKeyResult::NotForeground => 1,
                StopKeyResult::Replaced => 2,
                StopKeyResult::Busy => 3,
            }),
            Self::Features(bits) => out.extend_from_slice(&bits.to_be_bytes()),
            Self::Capabilities {
                resume,
                relaunch,
                close,
                terminal,
                terminal_detail,
                terminal_run,
                terminal_rename,
                terminal_script,
            } => out.push(
                [
                    (resume, RESUME_FLAG),
                    (relaunch, RELAUNCH_FLAG),
                    (close, CLOSE_FLAG),
                    (terminal, TERMINAL_FLAG),
                    (terminal_detail, TERMINAL_DETAIL_FLAG),
                    (terminal_run, TERMINAL_RUN_FLAG),
                    (terminal_rename, TERMINAL_RENAME_FLAG),
                    (terminal_script, TERMINAL_SCRIPT_FLAG),
                ]
                .into_iter()
                .filter(|(granted, _)| **granted)
                .fold(0, |flags, (_, bit)| flags | bit),
            ),
            Self::Terminal {
                owner,
                created_ms,
                busy,
            } => {
                put(out, owner);
                out.extend_from_slice(&created_ms.to_be_bytes());
                out.push(u8::from(*busy));
            }
            Self::TerminalDetail {
                owner,
                created_ms,
                busy,
                shell,
                program,
                name: custom_name,
            } => {
                put(out, owner);
                out.extend_from_slice(&created_ms.to_be_bytes());
                out.push(u8::from(*busy));
                let name = |name: &Option<String>| name.as_deref().and_then(display_name);
                put(out, name(shell).as_deref().unwrap_or(""));
                put(
                    out,
                    name(program).filter(|_| *busy).as_deref().unwrap_or(""),
                );
                if custom_name.is_some() {
                    put(out, name(custom_name).as_deref().unwrap_or(""));
                }
            }
            Self::Screen(text) | Self::Error(text) | Self::Launched(text) => {
                out.extend_from_slice(text.as_bytes())
            }
        }
    }
    fn read(kind: u8, mut bytes: &[u8]) -> Result<Self, ProtocolError> {
        let value = match kind {
            STATE => {
                let supervisor_pid = u32::from_be_bytes(take(&mut bytes, 4)?.try_into().unwrap());
                let pane_pid = u32::from_be_bytes(take(&mut bytes, 4)?.try_into().unwrap());
                if supervisor_pid == 0 || pane_pid == 0 {
                    return Err(malformed());
                }
                let idle = u64::from_be_bytes(take(&mut bytes, 8)?.try_into().unwrap());
                let marker = string(&mut bytes, MARKER_LIMIT)?;
                // Each later field is a trailing group an older supervisor omits.
                let flag = |byte: u8| match byte {
                    0 => Ok(false),
                    1 => Ok(true),
                    _ => Err(malformed()),
                };
                let (paused, ended, shell, relaunching) = match bytes {
                    [] => (false, None, false, false),
                    [paused] => (flag(*paused)?, None, false, false),
                    [paused, tag, a, b, c, d, shell, relaunching] => {
                        let value = i32::from_be_bytes([*a, *b, *c, *d]);
                        let ended = match (tag, value) {
                            (0, 0) => None,
                            (1, code) => Some(Exit::Code(code)),
                            (2, signal) => Some(Exit::Signal(signal)),
                            _ => return Err(malformed()),
                        };
                        (flag(*paused)?, ended, flag(*shell)?, flag(*relaunching)?)
                    }
                    _ => return Err(malformed()),
                };
                bytes = &[];
                Self::State {
                    supervisor_pid,
                    pane_pid,
                    key_idle_ms: (idle != u64::MAX).then_some(idle),
                    marker: (!marker.is_empty()).then_some(marker),
                    paused,
                    ended,
                    shell,
                    relaunching,
                }
            }
            TERMINAL_RAN => Self::TerminalRan(match take(&mut bytes, 1)? {
                [0] => TerminalRunResult::Submitted,
                [1] => TerminalRunResult::Stale,
                [2] => TerminalRunResult::Busy,
                [3] => TerminalRunResult::Ended,
                _ => return Err(malformed()),
            }),
            STOP_KEYED => Self::StopKeyed(match take(&mut bytes, 1)? {
                [0] => StopKeyResult::Typed,
                [1] => StopKeyResult::NotForeground,
                [2] => StopKeyResult::Replaced,
                [3] => StopKeyResult::Busy,
                _ => return Err(malformed()),
            }),
            FEATURE_BITS => {
                Self::Features(u32::from_be_bytes(take(&mut bytes, 4)?.try_into().unwrap()))
            }
            APPLIED => {
                let answer = match take(&mut bytes, 1)? {
                    [0] => false,
                    [1] => true,
                    _ => return Err(malformed()),
                };
                Self::Applied(answer)
            }
            CAPABILITY_FLAGS => {
                let [flags] = take(&mut bytes, 1)? else {
                    unreachable!("take returns exactly one byte")
                };
                Self::Capabilities {
                    resume: flags & RESUME_FLAG != 0,
                    relaunch: flags & RELAUNCH_FLAG != 0,
                    close: flags & CLOSE_FLAG != 0,
                    terminal: flags & TERMINAL_FLAG != 0,
                    terminal_detail: flags & TERMINAL_DETAIL_FLAG != 0,
                    terminal_run: flags & TERMINAL_RUN_FLAG != 0,
                    terminal_rename: flags & TERMINAL_RENAME_FLAG != 0,
                    terminal_script: flags & TERMINAL_SCRIPT_FLAG != 0,
                }
            }
            TERMINAL_OWNER | TERMINAL_DETAILS | TERMINAL_NAMED_DETAILS => {
                let owner = nonempty(string(&mut bytes, OWNER_LIMIT)?)?;
                let created_ms = u64::from_be_bytes(take(&mut bytes, 8)?.try_into().unwrap());
                let busy = match take(&mut bytes, 1)? {
                    [0] => false,
                    [1] => true,
                    _ => return Err(malformed()),
                };
                if kind == TERMINAL_OWNER {
                    Self::Terminal {
                        owner,
                        created_ms,
                        busy,
                    }
                } else {
                    let shell = display_name(&string(&mut bytes, NAME_LIMIT)?);
                    let program = display_name(&string(&mut bytes, NAME_LIMIT)?).filter(|_| busy);
                    Self::TerminalDetail {
                        owner,
                        created_ms,
                        busy,
                        shell,
                        program,
                        name: if kind == TERMINAL_NAMED_DETAILS {
                            display_name(&string(&mut bytes, NAME_LIMIT)?)
                        } else {
                            None
                        },
                    }
                }
            }
            LAUNCHED => {
                if bytes.len() > MARKER_LIMIT {
                    return Err(ProtocolError::Oversized);
                }
                let marker = std::str::from_utf8(bytes)
                    .map_err(|_| malformed())?
                    .to_owned();
                bytes = &[];
                Self::Launched(nonempty(marker)?)
            }
            SCREEN | ERROR => {
                let limit = if kind == SCREEN { MAX_PAYLOAD } else { 256 };
                if bytes.len() > limit {
                    return Err(ProtocolError::Oversized);
                }
                let text = std::str::from_utf8(bytes)
                    .map_err(|_| malformed())?
                    .to_owned();
                bytes = &[];
                if kind == SCREEN {
                    Self::Screen(text)
                } else {
                    Self::Error(nonempty(text)?)
                }
            }
            other => return Err(ProtocolError::UnknownKind(other)),
        };
        done(bytes)?;
        Ok(value)
    }
}
