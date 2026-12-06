//! A process's parent chain from bounded native reads or `ps` calls. A host
//! proves that a caller runs inside one of its panes by finding that pane's
//! process in this chain; the nearest such pane is the caller's own.

use super::{
    CommandError, CommandFailure, CommandRequest, CommandRunner, NativeText,
    ps::query_ps,
    runtime::{ProcessObservation, parse_process_observation},
};
use std::{ffi::OsString, time::Instant};
use tmt_core::{endpoint::ProcessIncarnation, limits::MAX_JS_SAFE_INTEGER};

const MAX_DEPTH: usize = 64;
const MAX_OUTPUT: usize = 64 * 1024;

#[derive(Debug)]
pub enum AncestryError {
    Command(CommandError),
    /// The chain was malformed, cyclic, too deep or out of time, or (pinned
    /// chain only) an entry ended or had a reused pid.
    Unavailable,
}

impl std::fmt::Display for AncestryError {
    fn fmt(&self, output: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        match self {
            Self::Unavailable => {
                output.write_str("The process ancestry was incomplete or invalid.")
            }
            Self::Command(error) if error.cleanup_failed() => {
                output.write_str("The process ancestry probe could not be cleaned up.")
            }
            Self::Command(error) => match error.kind {
                CommandFailure::Spawn
                    if matches!(
                        error.raw_os_error(),
                        Some(nix::libc::EPERM | nix::libc::EACCES)
                    ) =>
                {
                    output.write_str("The process ancestry probe was not permitted to start.")
                }
                CommandFailure::Spawn => {
                    output.write_str("The process ancestry probe could not start.")
                }
                CommandFailure::Timeout => {
                    output.write_str("The process ancestry probe timed out.")
                }
                CommandFailure::OutputLimit => {
                    output.write_str("The process ancestry probe exceeded its output limit.")
                }
                CommandFailure::Io => {
                    output.write_str("The process ancestry probe could not be read.")
                }
                CommandFailure::Exit {
                    signal: Some(signal),
                    ..
                } => write!(
                    output,
                    "The process ancestry probe ended with signal {signal}."
                ),
                CommandFailure::Exit {
                    code: Some(code), ..
                } => write!(
                    output,
                    "The process ancestry probe exited with status {code}."
                ),
                CommandFailure::Exit {
                    code: None,
                    signal: None,
                } => output.write_str("The process ancestry probe ended without an exit status."),
            },
        }
    }
}

impl std::error::Error for AncestryError {
    fn source(&self) -> Option<&(dyn std::error::Error + 'static)> {
        match self {
            Self::Command(error) => Some(error),
            Self::Unavailable => None,
        }
    }
}

/// One ancestry read and one absolute budget for the registered caller observers.
pub struct CallerSnapshot<'a> {
    runner: &'a dyn CommandRunner,
    pub(crate) chain: Vec<(u32, String)>,
    deadline: Instant,
}

impl<'a> CallerSnapshot<'a> {
    pub(crate) fn capture(
        runner: &'a dyn CommandRunner,
        pid: u32,
        deadline: Instant,
    ) -> Result<Self, AncestryError> {
        let chain = command_chain(&runner, pid, deadline)?;
        Ok(Self {
            runner,
            chain,
            deadline,
        })
    }

    /// Only the driver recognizing this executable reads its argv (see [`process_text`]).
    pub(crate) fn arguments(&self, pid: u32) -> Result<String, AncestryError> {
        process_text(
            &self.runner,
            u64::from(pid),
            PsField::Args,
            self.deadline,
            16384,
        )
        .map_err(|error| match error {
            TextError::Command(error) => AncestryError::Command(error),
            TextError::Unavailable | TextError::InvalidUtf8 => AncestryError::Unavailable,
        })
    }
}

/// The `ps -o` field a [`process_text`] read stands in for.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum PsField {
    /// `comm=`: the command name (Linux `/proc/<pid>/comm`, macOS `argv[0]`).
    Comm,
    /// `args=`: the argument vector joined with spaces.
    Args,
}

/// Why a [`process_text`] read has no text.
#[derive(Debug)]
pub(crate) enum TextError {
    Unavailable,
    InvalidUtf8,
    /// The ps read itself failed, such as its deadline.
    Command(CommandError),
}

/// One process's `ps -o comm=` or `args=` text. A runner that reads it natively never
/// spawns ps for it (#7366, #7368): the process's link is read before and after and must
/// agree, so an exit or a reused pid mid-read refuses, and a denied or unreadable process
/// refuses too. Only a runner with no native read keeps the bounded ps read (`cap` bytes).
pub(crate) fn process_text<R: CommandRunner + ?Sized>(
    runner: &R,
    pid: u64,
    field: PsField,
    deadline: Instant,
    cap: usize,
) -> Result<String, TextError> {
    let before = runner.process_link(pid, deadline);
    let native = match field {
        PsField::Comm => runner.process_name(pid, deadline),
        PsField::Args => runner.process_argv(pid, deadline).map(|read| match read {
            NativeText::Read(argv) => NativeText::Read(argv.join(" ")),
            NativeText::Denied => NativeText::Denied,
            NativeText::Unreadable => NativeText::Unreadable,
        }),
    };
    if let Some(read) = native {
        let NativeText::Read(text) = read else {
            return Err(TextError::Unavailable);
        };
        let after = runner.process_link(pid, deadline);
        if before.is_none() || before != after {
            return Err(TextError::Unavailable);
        }
        return Ok(text);
    }
    let output = query_ps(
        &runner,
        &[
            "-o".into(),
            match field {
                PsField::Comm => "comm=",
                PsField::Args => "args=",
            }
            .into(),
            "-p".into(),
            pid.to_string().into(),
        ],
        deadline,
        cap,
    )
    .map_err(TextError::Command)?;
    String::from_utf8(output.stdout).map_err(|_| TextError::InvalidUtf8)
}

/// The PIDs on `first`'s chain from native parent reads, nearest first, ending before PID 1;
/// `None` when any hop has no native read, a cycle or more than 64 entries.
fn native_pids<R: CommandRunner>(runner: &R, first: u32, deadline: Instant) -> Option<Vec<u32>> {
    let mut pids = Vec::new();
    let mut pid = first;
    for _ in 0..MAX_DEPTH {
        if pid <= 1 {
            return Some(pids);
        }
        if pids.contains(&pid) {
            return None;
        }
        pids.push(pid);
        pid = u32::try_from(runner.process_link(u64::from(pid), deadline)?.parent).ok()?;
    }
    None
}

/// Executable names along one complete caller chain, from a single bounded ps
/// read. Where native parent reads find the chain's PIDs, `ps` reads only those rows
/// (`-p`), not the whole process table (#5862); the names and the parent links the walk
/// follows still come from that one `ps` read, so a PID reused in between breaks the walk
/// rather than naming another process. Only the rows the walk visits are read: each
/// visited PID must have exactly one well-formed row. A malformed or repeated row of an
/// unrelated process (one that started or exited while `ps` read the table) does not
/// matter, but a line that does not start with a PID is not a ps row at all. Missing,
/// cyclic or truncated evidence is unavailable, never human.
pub fn command_chain<R: CommandRunner>(
    runner: &R,
    first: u32,
    deadline: Instant,
) -> Result<Vec<(u32, String)>, AncestryError> {
    use std::collections::{HashMap, HashSet};
    // A runner that reads links and `ps`-exact names natively walks with no subprocess
    // (#7362); only one without both keeps the single ps read below.
    if first > 1
        && let Some(link) = runner.process_link(u64::from(first), deadline)
        && let Some(name) = runner.process_name(u64::from(first), deadline)
    {
        let name = native_name(Some(name))?;
        let (walked, _) =
            verified_native_walk(runner, u64::from(first), (link, Some(name)), deadline)?;
        return walked
            .into_iter()
            .map(|(pid, name)| {
                Ok((
                    u32::try_from(pid).map_err(|_| AncestryError::Unavailable)?,
                    name.ok_or(AncestryError::Unavailable)?,
                ))
            })
            .collect();
    }
    /// What the snapshot holds for one PID, before any of its fields are read.
    enum Rows<'a> {
        One(&'a str),
        Repeated,
    }
    let selection: Vec<std::ffi::OsString> = match native_pids(runner, first, deadline) {
        Some(pids) if !pids.is_empty() => {
            let list = pids
                .iter()
                .map(u32::to_string)
                .collect::<Vec<_>>()
                .join(",");
            vec![
                "-o".into(),
                "pid=,ppid=,comm=".into(),
                "-p".into(),
                list.into(),
            ]
        }
        _ => vec!["-A".into(), "-o".into(), "pid=,ppid=,comm=".into()],
    };
    let output =
        query_ps(runner, &selection, deadline, 4 * 1024 * 1024).map_err(AncestryError::Command)?;
    let text = std::str::from_utf8(&output.stdout).map_err(|_| AncestryError::Unavailable)?;
    let mut rows: HashMap<u32, Rows<'_>> = HashMap::new();
    for line in text.lines().filter(|line| !line.trim().is_empty()) {
        let (pid, rest) = line
            .trim()
            .split_once(char::is_whitespace)
            .unwrap_or((line.trim(), ""));
        let pid = pid.parse::<u32>().map_err(|_| AncestryError::Unavailable)?;
        rows.entry(pid)
            .and_modify(|row| *row = Rows::Repeated)
            .or_insert(Rows::One(rest));
    }
    let mut pid = first;
    let mut seen = HashSet::new();
    let mut chain = Vec::new();
    for _ in 0..MAX_DEPTH {
        if pid <= 1 {
            return Ok(chain);
        }
        if !seen.insert(pid) {
            return Err(AncestryError::Unavailable);
        }
        let Some(&Rows::One(rest)) = rows.get(&pid) else {
            return Err(AncestryError::Unavailable);
        };
        let (parent, executable) = rest
            .trim_start()
            .split_once(char::is_whitespace)
            .ok_or(AncestryError::Unavailable)?;
        let parent = parent
            .parse::<u32>()
            .map_err(|_| AncestryError::Unavailable)?;
        chain.push((pid, executable.trim().to_owned()));
        pid = parent;
    }
    Err(AncestryError::Unavailable)
}

/// The chain from native link reads alone (#6705): pids nearest first, ending with PID 1
/// when init parents it. See [`verified_native_walk`].
fn native_link_chain<R: CommandRunner>(
    runner: &R,
    first: u64,
    first_link: ProcessLink,
    deadline: Instant,
) -> Result<Vec<u64>, AncestryError> {
    let (walked, init) = verified_native_walk(runner, first, (first_link, None), deadline)?;
    let mut chain: Vec<u64> = walked.into_iter().map(|(pid, _)| pid).collect();
    if init {
        chain.push(1);
    }
    Ok(chain)
}

/// A verified native walk: each link's pid and (when asked for) name, nearest first, and
/// whether PID 1 ends it.
type NativeWalk = (Vec<(u64, Option<String>)>, bool);

/// One link of a verified named chain: `(pid, parent, name)`.
pub(crate) type NamedLink = (u64, u64, String);

/// `first` and its ancestors as `(pid, parent, name)`, nearest first, from one verified
/// native walk with names (the rules of [`verified_native_walk`]); the last link's parent is
/// 1 (the anchor, never an entry) or 0. `None` when the runner reads no native links or
/// names, so the caller may keep its ps read; `Some(Err)` fails closed and is never
/// completed with ps (#7368).
pub(crate) fn native_named_links<R: CommandRunner>(
    runner: &R,
    first: u64,
    deadline: Instant,
) -> Option<Result<Vec<NamedLink>, AncestryError>> {
    if first <= 1 {
        return None;
    }
    let link = runner.process_link(first, deadline)?;
    let name = runner.process_name(first, deadline)?;
    Some((|| {
        let name = native_name(Some(name))?;
        let (walked, init) = verified_native_walk(runner, first, (link, Some(name)), deadline)?;
        let parents: Vec<u64> = walked
            .iter()
            .skip(1)
            .map(|(pid, _)| *pid)
            .chain([u64::from(init)])
            .collect();
        Ok(walked
            .into_iter()
            .zip(parents)
            .map(|((pid, name), parent)| (pid, parent, name.unwrap_or_default()))
            .collect())
    })())
}

/// The name a verified native walk keeps for one link. Another user's process (#7366) is
/// named by nothing: an empty name no executable matcher accepts, so it never counts as a
/// provider or a host, while its pid, parent and start are still verified. A runner that
/// stops answering, or an unreadable name, fails the walk closed.
fn native_name(read: Option<NativeText<String>>) -> Result<String, AncestryError> {
    match read {
        Some(NativeText::Read(name)) if !name.is_empty() => Ok(name),
        Some(NativeText::Denied) => Ok(String::new()),
        _ => Err(AncestryError::Unavailable),
    }
}

/// One verified native walk: each link's pid, parent and start (and, when `first` came
/// with a name, its command name) from one read; a parent never started after its child
/// (a reused pid); and a second read of every link agreeing on all of them. A read that
/// fails, disagrees or sees a process that is not live fails closed; it is never
/// completed with ps. Returns the links nearest first, and whether PID 1 (unread) ends it.
fn verified_native_walk<R: CommandRunner>(
    runner: &R,
    first: u64,
    first_read: (ProcessLink, Option<String>),
    deadline: Instant,
) -> Result<NativeWalk, AncestryError> {
    let named = first_read.1.is_some();
    let read = |pid: u64| -> Result<(ProcessLink, Option<String>), AncestryError> {
        let link = runner
            .process_link(pid, deadline)
            .ok_or(AncestryError::Unavailable)?;
        let name = if named {
            Some(native_name(runner.process_name(pid, deadline))?)
        } else {
            None
        };
        Ok((link, name))
    };
    let mut links: Vec<(u64, (ProcessLink, Option<String>))> = Vec::new();
    let (mut pid, mut current) = (first, first_read);
    let mut init = false;
    for _ in 0..MAX_DEPTH {
        if pid <= 1 || pid > MAX_JS_SAFE_INTEGER || links.iter().any(|(seen, _)| *seen == pid) {
            return Err(AncestryError::Unavailable);
        }
        if Instant::now() >= deadline {
            return Err(timeout());
        }
        if !matches!(
            current.0.observation,
            ProcessObservation::Live(_) | ProcessObservation::Stopped(_)
        ) {
            return Err(AncestryError::Unavailable);
        }
        if let Some((_, (child, _))) = links.last()
            && current.0.start.later_than(child.start)
        {
            return Err(AncestryError::Unavailable);
        }
        let parent = current.0.parent;
        links.push((pid, current));
        match parent {
            0 => break,
            1 => {
                init = true;
                break;
            }
            _ => {}
        }
        pid = parent;
        current = read(pid)?;
    }
    if !init && links.last().is_none_or(|(_, (link, _))| link.parent != 0) {
        return Err(AncestryError::Unavailable);
    }
    for (pid, first_read) in &links {
        if read(*pid)? != *first_read {
            return Err(AncestryError::Unavailable);
        }
    }
    Ok((
        links
            .into_iter()
            .map(|(pid, (_, name))| (pid, name))
            .collect(),
        init,
    ))
}

fn native_chain_pids<R: CommandRunner>(
    runner: &R,
    first: u64,
    deadline: Instant,
) -> Option<Vec<u64>> {
    let mut pids = Vec::new();
    let mut pid = first;
    for _ in 0..MAX_DEPTH {
        if pid == 0 || pid > MAX_JS_SAFE_INTEGER || pids.contains(&pid) {
            return None;
        }
        pids.push(pid);
        if pid == 1 {
            return Some(pids);
        }
        let parent = runner.process_parent(pid, deadline)?;
        if parent == 0 {
            return Some(pids);
        }
        pid = parent;
    }
    None
}

fn batched_chain<R: CommandRunner>(
    runner: &R,
    pids: &[u64],
    first: u64,
    deadline: Instant,
) -> Result<Vec<u64>, AncestryError> {
    use std::collections::{HashMap, HashSet};
    enum Rows {
        One(u64),
        Repeated,
    }
    if Instant::now() >= deadline {
        return Err(timeout());
    }
    let list = pids
        .iter()
        .map(u64::to_string)
        .collect::<Vec<_>>()
        .join(",");
    let selection: Vec<OsString> = ["-o", "pid=,ppid=", "-p", &list]
        .into_iter()
        .map(Into::into)
        .collect();
    let output =
        query_ps(runner, &selection, deadline, MAX_OUTPUT).map_err(AncestryError::Command)?;
    let text = std::str::from_utf8(&output.stdout).map_err(|_| AncestryError::Unavailable)?;
    let mut rows: HashMap<u64, Rows> = HashMap::new();
    for line in text.lines().filter(|line| !line.trim().is_empty()) {
        let fields: Vec<_> = line.split_whitespace().collect();
        if fields.len() != 2 {
            return Err(AncestryError::Unavailable);
        }
        let row_pid = decimal(fields[0]).ok_or(AncestryError::Unavailable)?;
        let parent = decimal(fields[1]).ok_or(AncestryError::Unavailable)?;
        rows.entry(row_pid)
            .and_modify(|row| *row = Rows::Repeated)
            .or_insert(Rows::One(parent));
    }
    let mut chain = Vec::new();
    let mut seen = HashSet::new();
    let mut pid = first;
    for _ in 0..MAX_DEPTH {
        if pid == 0 || pid > MAX_JS_SAFE_INTEGER || !seen.insert(pid) {
            return Err(AncestryError::Unavailable);
        }
        chain.push(pid);
        let Some(&Rows::One(parent)) = rows.get(&pid) else {
            return Err(AncestryError::Unavailable);
        };
        if parent == 0 {
            return Ok(chain);
        }
        pid = parent;
    }
    Err(AncestryError::Unavailable)
}

/// `first` and its ancestors, nearest first, ending before PID 0.
pub fn chain<R: CommandRunner>(
    runner: &R,
    first: u64,
    deadline: Instant,
) -> Result<Vec<u64>, AncestryError> {
    // A runner that reads links natively proves the chain with no subprocess (#6705); only a
    // runner with no native link read uses ps.
    if first > 1
        && let Some(link) = runner.process_link(first, deadline)
    {
        return native_link_chain(runner, first, link, deadline);
    }
    if let Some(pids) = native_chain_pids(runner, first, deadline) {
        return batched_chain(runner, &pids, first, deadline);
    }
    let mut chain = Vec::new();
    let mut pid = first;
    for _ in 0..MAX_DEPTH {
        if pid == 0 || pid > MAX_JS_SAFE_INTEGER || chain.contains(&pid) {
            return Err(AncestryError::Unavailable);
        }
        chain.push(pid);
        if Instant::now() >= deadline {
            return Err(timeout());
        }
        let args: Vec<OsString> = ["-o", "pid=,ppid=", "-p", &pid.to_string()]
            .into_iter()
            .map(Into::into)
            .collect();
        let output = runner
            .execute(CommandRequest {
                program: "ps".as_ref(),
                args: &args,
                input: &[],
                deadline,
                max_output_bytes: MAX_OUTPUT,
            })
            .map_err(AncestryError::Command)?;
        let text = String::from_utf8_lossy(&output.stdout);
        let lines: Vec<_> = text.trim().lines().collect();
        let [line] = lines.as_slice() else {
            return Err(AncestryError::Unavailable);
        };
        let fields: Vec<_> = line.split_whitespace().collect();
        if fields.len() != 2 || decimal(fields[0]) != Some(pid) {
            return Err(AncestryError::Unavailable);
        }
        let parent = decimal(fields[1]).ok_or(AncestryError::Unavailable)?;
        if parent == 0 {
            return Ok(chain);
        }
        pid = parent;
    }
    Err(AncestryError::Unavailable)
}

/// When a process started, for ordering a parent before its child. Native
/// reads give microseconds; the ps fallback gives whole seconds only.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct StartOrder {
    seconds: u64,
    micros: Option<u32>,
}

impl StartOrder {
    pub(crate) fn precise(seconds: u64, micros: u32) -> Self {
        Self {
            seconds,
            micros: Some(micros),
        }
    }

    fn whole_seconds(seconds: u64) -> Self {
        Self {
            seconds,
            micros: None,
        }
    }

    /// Whether this start is later than `other`. Two starts of different
    /// resolution compare at whole seconds: a child read by ps at 10 s (its
    /// real start 10.7 s) under a parent read natively at 10.3 s is in order.
    pub(crate) fn later_than(self, other: Self) -> bool {
        match (self.micros, other.micros) {
            (Some(own), Some(theirs)) => (self.seconds, own) > (other.seconds, theirs),
            _ => self.seconds > other.seconds,
        }
    }
}

/// One process as a single read saw it: its state and start, its parent, and
/// its start order. The read is the evidence; nothing in it comes from a
/// second call.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct ProcessLink {
    pub observation: ProcessObservation,
    pub parent: u64,
    pub start: StartOrder,
}

/// One entry of a pinned chain: the process (pid and start token) and its
/// parent pid, from the same read.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct PinnedLink {
    pub process: ProcessIncarnation,
    pub parent: u64,
    start: StartOrder,
}

/// A caller's ancestry, nearest first, where every entry is pinned by its
/// start. Each link names the next one as its parent, and no parent started
/// after its child, so a pid that was reused during the read is not in it.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct PinnedChain {
    links: Vec<PinnedLink>,
}

impl PinnedChain {
    pub fn links(&self) -> &[PinnedLink] {
        &self.links
    }

    /// The index of `pid` on the chain, nearest first.
    pub fn position(&self, pid: u64) -> Option<usize> {
        self.links.iter().position(|link| link.process.pid() == pid)
    }
}

/// `first` and its ancestors, nearest first, ending before PID 1 (a fixed anchor that is
/// never read) or PID 0, with each
/// entry's parent and start from one read: native where the runner has it,
/// else one fixed-locale, UTC `ps` call (so the start tokens equal the native
/// ones). An entry that is gone, a zombie or unreadable, a link whose parent
/// started after its child (a reused pid), a cycle, more than 64 entries or
/// the deadline makes the whole chain unavailable; it is never partial.
pub fn pinned_chain<R: CommandRunner>(
    runner: &R,
    first: u64,
    deadline: Instant,
) -> Result<PinnedChain, AncestryError> {
    read_pinned_chain(runner, first, None, deadline)
}

/// Pin the path through the required endpoint. Its ancestors are outside this
/// proof; reaching the root without reaching the endpoint is inconclusive.
pub(crate) fn pinned_chain_through<R: CommandRunner>(
    runner: &R,
    first: u64,
    endpoint: u64,
    deadline: Instant,
) -> Result<PinnedChain, AncestryError> {
    read_pinned_chain(runner, first, Some(endpoint), deadline)
}

#[cfg(test)]
thread_local! {
    /// Pinned-chain reads started on this thread: plain [`chain`] reads native links too, so
    /// a test that a path reads no pinned chain counts these, not link reads.
    pub(crate) static PINNED_READS: std::cell::Cell<usize> = const { std::cell::Cell::new(0) };
}

fn read_pinned_chain<R: CommandRunner>(
    runner: &R,
    first: u64,
    endpoint: Option<u64>,
    deadline: Instant,
) -> Result<PinnedChain, AncestryError> {
    #[cfg(test)]
    PINNED_READS.with(|reads| reads.set(reads.get() + 1));
    let mut links: Vec<PinnedLink> = Vec::new();
    let mut pid = first;
    for _ in 0..MAX_DEPTH {
        if pid == 0
            || pid > MAX_JS_SAFE_INTEGER
            || links.iter().any(|link| link.process.pid() == pid)
        {
            return Err(AncestryError::Unavailable);
        }
        if Instant::now() >= deadline {
            return Err(timeout());
        }
        let link = match runner.process_link(pid, deadline) {
            Some(link) => link,
            None => ps_link(runner, pid, deadline)?,
        };
        // A late read is never current evidence.
        if Instant::now() >= deadline {
            return Err(timeout());
        }
        let (ProcessObservation::Live(process) | ProcessObservation::Stopped(process)) =
            link.observation
        else {
            return Err(AncestryError::Unavailable);
        };
        if process.pid() != pid
            || link.parent > MAX_JS_SAFE_INTEGER
            || links
                .last()
                .is_some_and(|child| link.start.later_than(child.start))
        {
            return Err(AncestryError::Unavailable);
        }
        let parent = link.parent;
        links.push(PinnedLink {
            process,
            parent,
            start: link.start,
        });
        if endpoint.map_or(parent == 0, |endpoint| pid == endpoint) {
            return Ok(PinnedChain { links });
        }
        // PID 1 is a fixed anchor (#7368): it cannot exit or be reused while its system or
        // container namespace lives, and it started before every other process, so a link
        // whose parent is 1 ends the chain there with no read of it (macOS refuses a native
        // read of launchd to a non-root caller, which cost a ps spawn per hook). PID 1 is
        // never an entry, so it is never a provider, host or named match.
        if parent == 1 {
            return match endpoint {
                None | Some(1) => Ok(PinnedChain { links }),
                Some(_) => Err(AncestryError::Unavailable),
            };
        }
        pid = parent;
    }
    Err(AncestryError::Unavailable)
}

fn timeout() -> AncestryError {
    AncestryError::Command(CommandError::new(CommandFailure::Timeout))
}

/// One `ps` row: pid, parent, start and state, in UTC.
fn ps_link<R: CommandRunner>(
    runner: &R,
    pid: u64,
    deadline: Instant,
) -> Result<ProcessLink, AncestryError> {
    let args: Vec<OsString> = [
        "-p",
        &pid.to_string(),
        "-o",
        "pid=",
        "-o",
        "ppid=",
        "-o",
        "lstart=",
        "-o",
        "stat=",
    ]
    .into_iter()
    .map(Into::into)
    .collect();
    // ps exits 1 for a gone pid: that is absence, not a failed command. A
    // timeout or a failed cleanup stays a command error.
    let output = query_ps(runner, &args, deadline, 512).map_err(|error| {
        if !error.cleanup_failed() && matches!(error.kind, CommandFailure::Exit { .. }) {
            AncestryError::Unavailable
        } else {
            AncestryError::Command(error)
        }
    })?;
    let text = std::str::from_utf8(&output.stdout).map_err(|_| AncestryError::Unavailable)?;
    let lines: Vec<_> = text.trim().lines().collect();
    let [line] = lines.as_slice() else {
        return Err(AncestryError::Unavailable);
    };
    let fields: Vec<_> = line.split_whitespace().collect();
    let [own, parent, start @ ..] = fields.as_slice() else {
        return Err(AncestryError::Unavailable);
    };
    if decimal(own) != Some(pid) {
        return Err(AncestryError::Unavailable);
    }
    let parent = decimal(parent).ok_or(AncestryError::Unavailable)?;
    let observation = parse_process_observation(pid, start.join(" ").as_bytes());
    let seconds = utc_seconds(start).ok_or(AncestryError::Unavailable)?;
    Ok(ProcessLink {
        observation,
        parent,
        start: StartOrder::whole_seconds(seconds),
    })
}

/// Seconds since the epoch of a UTC `lstart` ("Mon Oct 19 07:24:35 2026"),
/// whose shape the observation parser has already checked.
fn utc_seconds(fields: &[&str]) -> Option<u64> {
    let [_, month, day, clock, year, ..] = fields else {
        return None;
    };
    let month = [
        "Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec",
    ]
    .iter()
    .position(|name| name == month)?;
    let month = time::Month::try_from(u8::try_from(month + 1).ok()?).ok()?;
    let mut clock = clock.split(':').map(|part| part.parse::<u8>().ok());
    let (hour, minute, second) = (clock.next()??, clock.next()??, clock.next()??);
    let date = time::Date::from_calendar_date(year.parse().ok()?, month, day.parse().ok()?).ok()?;
    let time = time::Time::from_hms(hour, minute, second).ok()?;
    u64::try_from(
        time::PrimitiveDateTime::new(date, time)
            .assume_utc()
            .unix_timestamp(),
    )
    .ok()
}

/// `ps` prints decimal integers; signs, hex and exponents are not evidence.
fn decimal(text: &str) -> Option<u64> {
    if text.is_empty() || !text.bytes().all(|byte| byte.is_ascii_digit()) {
        return None;
    }
    text.parse()
        .ok()
        .filter(|value| tmt_core::limits::is_valid_js_safe_integer(*value))
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::process::{CommandOutput, UnixCommandRunner};
    use std::{cell::RefCell, collections::HashMap, time::Duration};

    /// A scripted process tree: some pids answer natively, others only to
    /// `ps`. Every `ps` call is recorded.
    #[derive(Default)]
    struct Tree {
        native: HashMap<u64, (u64, u64, u32, ProcessState)>,
        ps: HashMap<u64, String>,
        ps_calls: RefCell<Vec<Vec<String>>>,
    }

    #[derive(Clone, Copy)]
    enum ProcessState {
        Live,
        Zombie,
    }

    impl Tree {
        fn native(mut self, pid: u64, parent: u64, seconds: u64, micros: u32) -> Self {
            self.native
                .insert(pid, (parent, seconds, micros, ProcessState::Live));
            self
        }

        fn zombie(mut self, pid: u64, parent: u64, seconds: u64) -> Self {
            self.native
                .insert(pid, (parent, seconds, 0, ProcessState::Zombie));
            self
        }

        fn ps(mut self, pid: u64, parent: u64, lstart: &str) -> Self {
            self.ps.insert(pid, format!("{pid} {parent} {lstart} Ss\n"));
            self
        }

        fn row(mut self, pid: u64, text: &str) -> Self {
            self.ps.insert(pid, text.into());
            self
        }
    }

    impl CommandRunner for Tree {
        fn process_link(&self, pid: u64, _: Instant) -> Option<ProcessLink> {
            let &(parent, seconds, micros, state) = self.native.get(&pid)?;
            let process = ProcessIncarnation::new(pid, &format!("native {seconds}")).unwrap();
            let observation = match state {
                ProcessState::Live => ProcessObservation::Live(process),
                ProcessState::Zombie => ProcessObservation::UnreapedZombie(process),
            };
            Some(ProcessLink {
                observation,
                parent,
                start: StartOrder::precise(seconds, micros),
            })
        }

        fn execute(&self, request: CommandRequest<'_>) -> Result<CommandOutput, CommandError> {
            let args: Vec<String> = request
                .args
                .iter()
                .map(|arg| arg.to_string_lossy().into_owned())
                .collect();
            let pid: u64 = args[args.iter().position(|arg| arg == "-p").unwrap() + 1]
                .parse()
                .unwrap();
            self.ps_calls.borrow_mut().push(args);
            // Real ps exits 1 and prints nothing for a pid that is gone.
            let row = self.ps.get(&pid).ok_or_else(|| {
                CommandError::new(CommandFailure::Exit {
                    code: Some(1),
                    signal: None,
                })
            })?;
            Ok(CommandOutput {
                stdout: row.clone().into_bytes(),
                stderr: vec![],
            })
        }
    }

    fn soon() -> Instant {
        Instant::now() + Duration::from_secs(5)
    }

    fn pids(chain: &PinnedChain) -> Vec<u64> {
        chain
            .links()
            .iter()
            .map(|link| link.process.pid())
            .collect()
    }

    fn refused(tree: &Tree, first: u64) -> bool {
        matches!(
            pinned_chain(tree, first, soon()),
            Err(AncestryError::Unavailable)
        )
    }

    /// caller 100 > 90 > 80 > launchd 1, read natively; each parent started
    /// before its child (100 in the same second as 90, later microseconds).
    fn native_tree() -> Tree {
        Tree::default()
            .native(100, 90, 3_000, 500)
            .native(90, 80, 3_000, 400)
            .native(80, 1, 2_000, 0)
            .native(1, 0, 1_000, 0)
    }

    #[test]
    fn a_native_chain_is_pinned_nearest_first_from_one_read_per_entry() {
        let tree = native_tree();
        let chain = pinned_chain(&tree, 100, soon()).unwrap();
        assert_eq!(pids(&chain), [100, 90, 80]);
        assert_eq!(
            chain
                .links()
                .iter()
                .map(|link| link.parent)
                .collect::<Vec<_>>(),
            [90, 80, 1]
        );
        assert_eq!(chain.position(80), Some(2));
        assert_eq!(chain.position(70), None);
        assert!(
            tree.ps_calls.borrow().is_empty(),
            "no ps call beside native reads"
        );
    }

    /// #7368: PID 1 ends a pinned chain as a fixed anchor. Here it has neither a native
    /// read nor a ps row, so any read of it would refuse; the chain still ends at 1, with
    /// PID 1 never an entry and no ps call. An endpoint above the anchor is still refused.
    #[test]
    fn pid_one_is_an_anchor_that_is_never_read() {
        let tree = Tree::default()
            .native(100, 90, 3_000, 500)
            .native(90, 80, 3_000, 400)
            .native(80, 1, 2_000, 0);
        let chain = pinned_chain(&tree, 100, soon()).unwrap();
        assert_eq!(pids(&chain), [100, 90, 80]);
        assert_eq!(chain.links().last().unwrap().parent, 1);
        assert_eq!(chain.position(1), None);
        assert!(tree.ps_calls.borrow().is_empty(), "no ps call for PID 1");
        assert!(matches!(
            pinned_chain_through(&tree, 100, 70, soon()),
            Err(AncestryError::Unavailable)
        ));
        assert_eq!(
            pids(&pinned_chain_through(&tree, 100, 90, soon()).unwrap()),
            [100, 90]
        );
    }

    #[test]
    fn a_parent_that_started_after_its_child_is_a_reused_pid() {
        // Native microseconds: 90 started 0.1 s after its child 100.
        assert!(refused(&native_tree().native(90, 80, 3_000, 600), 100));
        // Whole seconds through ps: 90 started 1 s after its child.
        let ps = |parent_start: &str| {
            Tree::default()
                .ps(100, 90, "Thu Jan 1 00:50:00 1970")
                .ps(90, 1, parent_start)
                .ps(1, 0, "Thu Jan 1 00:00:00 1970")
        };
        assert!(refused(&ps("Thu Jan 1 00:50:01 1970"), 100));
        // Controls: the same trees with the parent not later admit.
        assert!(pinned_chain(&native_tree(), 100, soon()).is_ok());
        assert_eq!(
            pids(&pinned_chain(&ps("Thu Jan 1 00:50:00 1970"), 100, soon()).unwrap()),
            [100, 90]
        );
    }

    #[test]
    fn mixed_resolutions_compare_at_whole_seconds() {
        // The child is read by ps at 3000 s (its real start may be 3000.7 s);
        // a native parent at 3000.3 s is in order, one at 3001 s is not.
        let tree = |parent_seconds, parent_micros| {
            Tree::default()
                .ps(100, 90, "Thu Jan 1 00:50:00 1970")
                .native(90, 1, parent_seconds, parent_micros)
                .native(1, 0, 1_000, 0)
        };
        assert_eq!(
            pids(&pinned_chain(&tree(3_000, 300_000), 100, soon()).unwrap()),
            [100, 90]
        );
        assert!(refused(&tree(3_001, 0), 100));
    }

    #[test]
    fn an_entry_that_is_gone_a_zombie_or_unreadable_makes_no_chain() {
        // 90 is neither native nor in ps: gone.
        let gone = Tree::default()
            .native(100, 90, 3_000, 0)
            .native(1, 0, 1_000, 0);
        assert!(refused(&gone, 100));
        assert!(refused(&native_tree().zombie(90, 80, 3_000), 100));
        let unreadable = |row: &str| {
            Tree::default()
                .native(100, 90, 3_000, 0)
                .row(90, row)
                .native(1, 0, 1_000, 0)
        };
        assert!(refused(&unreadable("garbage\n"), 100));
        assert!(refused(
            &unreadable("91 1 Thu Jan 1 00:20:00 1970 S\n"),
            100
        ));
        assert!(refused(
            &unreadable("90 1 Thu Jan 1 00:20:00 1970 Z\n"),
            100
        ));
        assert!(refused(
            &unreadable("90 1 Thu Jan 1 00:20:00 1970 S\n90 1 Thu Jan 1 00:20:00 1970 S\n"),
            100
        ));
        // Control: the same tree with a valid row for 90.
        assert_eq!(
            pids(
                &pinned_chain(&unreadable("90 1 Thu Jan 1 00:20:00 1970 S\n"), 100, soon())
                    .unwrap()
            ),
            [100, 90]
        );
    }

    #[test]
    fn cycles_depth_pid_zero_and_the_deadline_bound_the_read() {
        let cycle = Tree::default()
            .native(100, 90, 3_000, 0)
            .native(90, 100, 2_000, 0);
        assert!(refused(&cycle, 100));
        let deep = (2..=70).fold(Tree::default().native(1, 0, 0, 0), |tree, pid| {
            tree.native(pid, pid - 1, pid, 0)
        });
        // PID 1 is an anchor, not an entry: 2..=65 is the longest chain admitted.
        assert!(refused(&deep, 66));
        assert_eq!(pids(&pinned_chain(&deep, 65, soon()).unwrap()).len(), 64);
        assert!(refused(&native_tree(), 0));
        assert!(matches!(
            pinned_chain(&native_tree(), 100, Instant::now()),
            Err(AncestryError::Command(error)) if error.kind == CommandFailure::Timeout
        ));
    }

    #[test]
    fn the_ps_fallback_reads_one_row_per_entry_in_utc_with_a_fixed_locale() {
        let tree = Tree::default().ps(100, 90, "Mon Oct 19 07:24:35 2026").ps(
            90,
            1,
            "Sat Oct 10 13:00:36 2026",
        );
        // PID 1 is the anchor: two entries, two rows, and no row read for it.
        assert_eq!(pids(&pinned_chain(&tree, 100, soon()).unwrap()), [100, 90]);
        let calls = tree.ps_calls.borrow();
        assert_eq!(calls.len(), 2);
        for call in calls.iter() {
            assert_eq!(&call[..3], ["LC_ALL=C", "TZ=UTC", "/bin/ps"]);
            assert_eq!(
                &call[5..],
                ["-o", "pid=", "-o", "ppid=", "-o", "lstart=", "-o", "stat="]
            );
        }
        assert_eq!(
            utc_seconds(&["Thu", "Jan", "1", "00:00:00", "1970"]),
            Some(0)
        );
        assert_eq!(
            utc_seconds(&["Mon", "Oct", "19", "07:24:35", "2026"]),
            Some(1_792_394_675)
        );
        assert_eq!(utc_seconds(&["Mon", "Feb", "30", "07:24:35", "2026"]), None);
    }

    #[test]
    fn a_real_chain_is_the_same_natively_and_through_ps() {
        // Without native reads the runner takes the ps fallback. Equal tokens
        // prove both read the same start in UTC; equal pids match `chain`.
        struct PsOnly;
        impl CommandRunner for PsOnly {
            fn execute(&self, request: CommandRequest<'_>) -> Result<CommandOutput, CommandError> {
                UnixCommandRunner.execute(request)
            }
        }
        let pid = u64::from(std::process::id());
        let native = pinned_chain(&UnixCommandRunner, pid, soon()).unwrap();
        let ps = pinned_chain(&PsOnly, pid, soon()).unwrap();
        assert_eq!(
            native
                .links()
                .iter()
                .map(|link| &link.process)
                .collect::<Vec<_>>(),
            ps.links()
                .iter()
                .map(|link| &link.process)
                .collect::<Vec<_>>()
        );
        // The plain chain names PID 1 at its end without reading it; a pinned chain has
        // no entry for the anchor.
        let mut plain = chain(&UnixCommandRunner, pid, soon()).unwrap();
        assert_eq!(plain.pop(), Some(1));
        assert_eq!(pids(&native), plain);
        assert_eq!(native.position(pid), Some(0));
        // A reaped child is gone for both reads, and its exit is no command error.
        let mut child = std::process::Command::new("/usr/bin/true").spawn().unwrap();
        let gone = u64::from(child.id());
        child.wait().unwrap();
        for runner in [&UnixCommandRunner as &dyn CommandRunner, &PsOnly] {
            assert!(matches!(
                pinned_chain(&runner, gone, soon()),
                Err(AncestryError::Unavailable)
            ));
        }
    }
    fn walk(snapshot: &str, first: u32) -> Result<Vec<(u32, String)>, AncestryError> {
        let runner = crate::scripted_runner::ScriptedRunner::default();
        runner.push_output(snapshot.as_bytes().to_vec(), vec![]);
        command_chain(&runner, first, soon())
    }

    fn expected() -> Vec<(u32, String)> {
        [
            (1200, "codex"),
            (900, "-zsh"),
            (700, "tmux: server"),
            (500, "launchd"),
        ]
        .map(|(pid, name)| (pid, name.to_owned()))
        .into()
    }

    const CHAIN: &str =
        "  500     1 launchd\n  700   500 tmux: server\n  900   700 -zsh\n 1200   900 codex\n";

    #[test]
    fn a_complete_chain_keeps_executable_names_with_spaces() {
        assert_eq!(walk(CHAIN, 1200).unwrap(), expected());
        // PID 1 and below end the walk; a start at the root has no chain.
        assert_eq!(walk(CHAIN, 1).unwrap(), Vec::new());
    }

    #[test]
    fn native_parents_narrow_the_one_ps_read_to_the_chain() {
        // The cost guard for #5862: with native parent reads, one `ps -p` names only the chain's
        // PIDs instead of reading the whole table; names and links still come from that read.
        struct Narrow(Tree, RefCell<Vec<Vec<String>>>);
        impl CommandRunner for Narrow {
            fn process_link(&self, pid: u64, deadline: Instant) -> Option<ProcessLink> {
                self.0.process_link(pid, deadline)
            }
            fn execute(&self, request: CommandRequest<'_>) -> Result<CommandOutput, CommandError> {
                let args = request
                    .args
                    .iter()
                    .map(|a| a.to_string_lossy().into_owned());
                self.1.borrow_mut().push(args.collect());
                Ok(CommandOutput {
                    stdout: CHAIN.as_bytes().to_vec(),
                    stderr: vec![],
                })
            }
        }
        let tree = Tree::default()
            .native(1200, 900, 4_000, 0)
            .native(900, 700, 3_000, 0)
            .native(700, 500, 2_000, 0)
            .native(500, 1, 1_000, 0);
        let runner = Narrow(tree, RefCell::default());
        assert_eq!(command_chain(&runner, 1200, soon()).unwrap(), expected());
        let calls = runner.1.borrow();
        assert_eq!(calls.len(), 1, "one ps spawn");
        assert!(!calls[0].iter().any(|arg| arg == "-A"));
        assert!(calls[0].ends_with(&["-p".into(), "1200,900,700,500".into()]));
        // A hop without a native read keeps the whole-table read.
        let partial = Narrow(
            Tree::default().native(1200, 900, 4_000, 0),
            RefCell::default(),
        );
        assert_eq!(command_chain(&partial, 1200, soon()).unwrap(), expected());
        assert!(partial.1.borrow()[0].iter().any(|arg| arg == "-A"));
    }

    #[test]
    fn chain_batches_ten_deep_native_pids_into_one_ps_read() {
        // 10-deep chain: 1000 -> 900 -> 800 -> 700 -> 600 -> 500 -> 400 -> 300 -> 200 -> 1 -> 0
        const PAIRS: &[(u64, u64)] = &[
            (1000, 900),
            (900, 800),
            (800, 700),
            (700, 600),
            (600, 500),
            (500, 400),
            (400, 300),
            (300, 200),
            (200, 1),
            (1, 0),
        ];
        struct BatchedRunner {
            tree: Tree,
            use_native: bool,
            calls: RefCell<Vec<Vec<String>>>,
        }
        impl CommandRunner for BatchedRunner {
            fn process_parent(&self, pid: u64, deadline: Instant) -> Option<u64> {
                self.use_native
                    .then(|| {
                        self.tree
                            .process_link(pid, deadline)
                            .map(|link| link.parent)
                    })
                    .flatten()
            }
            fn execute(&self, request: CommandRequest<'_>) -> Result<CommandOutput, CommandError> {
                let args: Vec<String> = request
                    .args
                    .iter()
                    .map(|a| a.to_string_lossy().into_owned())
                    .collect();
                let list = &args[args.iter().position(|a| a == "-p").unwrap() + 1];
                let mut stdout = String::new();
                for pid in list.split(',').map(|p| p.parse::<u64>().unwrap()) {
                    if let Some(&(_, parent)) = PAIRS.iter().find(|&&(p, _)| p == pid) {
                        stdout.push_str(&format!("{pid} {parent}\n"));
                    }
                }
                self.calls.borrow_mut().push(args);
                Ok(CommandOutput {
                    stdout: stdout.into_bytes(),
                    stderr: vec![],
                })
            }
        }
        let mut tree = Tree::default();
        for (i, &(pid, parent)) in PAIRS.iter().enumerate() {
            if pid != 1 {
                tree = tree.native(pid, parent, 10_000 - i as u64 * 100, 0);
            }
        }
        let expected: Vec<u64> = PAIRS.iter().map(|&(p, _)| p).collect();

        let batched = BatchedRunner {
            tree,
            use_native: true,
            calls: RefCell::default(),
        };
        assert_eq!(chain(&batched, 1000, soon()).unwrap(), expected);
        let calls = batched.calls.borrow();
        assert_eq!(calls.len(), 1, "10-deep native chain takes 1 ps spawn");
        assert!(
            calls[0].ends_with(&["-p".into(), "1000,900,800,700,600,500,400,300,200,1".into()])
        );

        // Without native process_link, falls back to 10 sequential per-PID ps spawns.
        let fallback = BatchedRunner {
            tree: Tree::default(),
            use_native: false,
            calls: RefCell::default(),
        };
        assert_eq!(chain(&fallback, 1000, soon()).unwrap(), expected);
        assert_eq!(fallback.calls.borrow().len(), 10);
    }

    #[test]
    fn chain_never_mixes_native_and_ps_walks_and_fails_closed_on_missing_pid() {
        struct DivergentRunner {
            tree: Tree,
            ps_stdout: &'static str,
        }
        impl CommandRunner for DivergentRunner {
            fn process_parent(&self, pid: u64, deadline: Instant) -> Option<u64> {
                self.tree
                    .process_link(pid, deadline)
                    .map(|link| link.parent)
            }
            fn execute(&self, _: CommandRequest<'_>) -> Result<CommandOutput, CommandError> {
                Ok(CommandOutput {
                    stdout: self.ps_stdout.as_bytes().to_vec(),
                    stderr: vec![],
                })
            }
        }
        let native_tree = || {
            Tree::default()
                .native(1000, 900, 4_000, 0)
                .native(900, 700, 3_000, 0)
                .native(700, 1, 2_000, 0)
        };

        // 1) A PID that exited between process_parent and query_ps fails closed.
        let exited = DivergentRunner {
            tree: native_tree(),
            ps_stdout: "1000 900\n700 1\n1 0\n",
        };
        assert!(matches!(
            chain(&exited, 1000, soon()),
            Err(AncestryError::Unavailable)
        ));

        // 2) Reparenting to a PID absent from the ps snapshot fails closed.
        let reparented_outside = DivergentRunner {
            tree: native_tree(),
            ps_stdout: "1000 900\n900 500\n700 1\n1 0\n",
        };
        assert!(matches!(
            chain(&reparented_outside, 1000, soon()),
            Err(AncestryError::Unavailable)
        ));

        // 3) When ps stays complete on an already-sampled ancestor (1000 -> 700 -> 1),
        // the atomic ps snapshot wins without mixing in the stale 900 native hop.
        let reparented_inside = DivergentRunner {
            tree: native_tree(),
            ps_stdout: "1000 700\n900 700\n700 1\n1 0\n",
        };
        assert_eq!(
            chain(&reparented_inside, 1000, soon()).unwrap(),
            [1000, 700, 1]
        );
    }

    #[test]
    fn a_malformed_or_repeated_row_off_the_chain_does_not_refuse_it() {
        for noise in [
            "  3000\n",                     // no parent, no command
            "  3001 abc zsh\n",             // parent is not a number
            "  3002     1\n",               // no command
            "  3003 -4 zsh\n",              // parent is not an unsigned number
            "  4000   1 a\n  4000   1 b\n", // a repeated PID
            "\n   \n",                      // blank lines
        ] {
            let snapshot = format!("{noise}{CHAIN}{noise}");
            assert_eq!(
                walk(&snapshot, 1200).unwrap(),
                expected(),
                "noise {noise:?}"
            );
        }
    }

    #[test]
    fn a_bad_missing_or_repeated_row_on_the_chain_is_unavailable() {
        let others = |without: u32| -> String {
            CHAIN
                .lines()
                .filter(|line| line.split_whitespace().next() != Some(&without.to_string()))
                .map(|line| format!("{line}\n"))
                .collect()
        };
        for pid in [1200, 900, 700, 500] {
            for broken in [
                String::new(),                     // missing
                format!("{pid}\n"),                // no parent
                format!("{pid} abc zsh\n"),        // parent is not a number
                format!("{pid} 1\n"),              // no command
                format!("{pid} 1 a\n{pid} 1 b\n"), // repeated
            ] {
                let snapshot = format!("{}{broken}", others(pid));
                assert!(
                    matches!(walk(&snapshot, 1200), Err(AncestryError::Unavailable)),
                    "pid {pid}, {broken:?}"
                );
            }
        }
    }

    #[test]
    fn a_line_that_does_not_start_with_a_pid_refuses_the_snapshot() {
        for line in ["garbage\n", "x 1 zsh\n", "-5 1 zsh\n", " 12abc 1 zsh\n"] {
            let snapshot = format!("{CHAIN}{line}");
            assert!(
                matches!(walk(&snapshot, 1200), Err(AncestryError::Unavailable)),
                "{line:?}"
            );
        }
    }

    #[test]
    fn a_cycle_or_a_chain_past_the_depth_bound_is_still_unavailable() {
        assert!(matches!(
            walk("  800   801 a\n  801   800 b\n", 800),
            Err(AncestryError::Unavailable)
        ));
        let deep: String = (2..=(MAX_DEPTH as u32 + 3))
            .map(|pid| format!("{pid} {} p\n", pid + 1))
            .collect();
        assert!(matches!(walk(&deep, 2), Err(AncestryError::Unavailable)));
    }

    #[test]
    fn observation_error_context_is_bounded_and_keeps_private_probe_evidence_out_of_display() {
        use std::error::Error;
        let cases = [
            (
                CommandFailure::Spawn,
                "The process ancestry probe could not start.",
            ),
            (
                CommandFailure::Timeout,
                "The process ancestry probe timed out.",
            ),
            (
                CommandFailure::OutputLimit,
                "The process ancestry probe exceeded its output limit.",
            ),
            (
                CommandFailure::Io,
                "The process ancestry probe could not be read.",
            ),
            (
                CommandFailure::Exit {
                    code: Some(126),
                    signal: None,
                },
                "The process ancestry probe exited with status 126.",
            ),
            (
                CommandFailure::Exit {
                    code: None,
                    signal: Some(15),
                },
                "The process ancestry probe ended with signal 15.",
            ),
            (
                CommandFailure::Exit {
                    code: None,
                    signal: None,
                },
                "The process ancestry probe ended without an exit status.",
            ),
        ];
        for (kind, expected) in cases {
            let mut command = CommandError::new(kind);
            command.output = Some(CommandOutput {
                stdout: b"private process inventory".to_vec(),
                stderr: b"private path and environment".to_vec(),
            });
            let error = AncestryError::Command(command);
            assert_eq!(error.to_string(), expected);
            assert!(expected.len() < 128);
            let source = error
                .source()
                .unwrap()
                .downcast_ref::<CommandError>()
                .unwrap();
            assert_eq!(source.kind, kind);
            assert_eq!(
                source.output.as_ref().unwrap().stderr,
                b"private path and environment"
            );
        }
        assert_eq!(
            AncestryError::Unavailable.to_string(),
            "The process ancestry was incomplete or invalid."
        );
        assert!(AncestryError::Unavailable.source().is_none());
    }

    #[test]
    fn kernel_permission_and_cleanup_failures_have_safe_specific_context() {
        use std::io;
        for code in [nix::libc::EPERM, nix::libc::EACCES] {
            let command =
                CommandError::io(CommandFailure::Spawn, io::Error::from_raw_os_error(code));
            assert_eq!(
                AncestryError::Command(command).to_string(),
                "The process ancestry probe was not permitted to start."
            );
        }
        let mut command = CommandError::new(CommandFailure::Timeout);
        command.cleanup_error = Some(io::Error::other("private cleanup details"));
        assert_eq!(
            AncestryError::Command(command).to_string(),
            "The process ancestry probe could not be cleaned up."
        );
    }

    /// #6705: native links walk and verify the chain with no subprocess. Under load a `ps`
    /// spawn in a hook's caller discovery spent most of the hook budget.
    struct NativeOnly {
        tree: Tree,
        /// Reads of each pid; `second` answers a pid's second and later reads.
        second: HashMap<u64, Option<(u64, u64, u32)>>,
        reads: RefCell<HashMap<u64, usize>>,
    }
    impl NativeOnly {
        fn new(tree: Tree) -> Self {
            Self {
                tree,
                second: HashMap::new(),
                reads: RefCell::default(),
            }
        }
        fn then(mut self, pid: u64, link: Option<(u64, u64, u32)>) -> Self {
            self.second.insert(pid, link);
            self
        }
    }
    impl CommandRunner for NativeOnly {
        fn process_link(&self, pid: u64, deadline: Instant) -> Option<ProcessLink> {
            let mut reads = self.reads.borrow_mut();
            let count = reads.entry(pid).or_default();
            *count += 1;
            if *count > 1
                && let Some(again) = self.second.get(&pid)
            {
                let (parent, seconds, micros) = (*again)?;
                return Some(ProcessLink {
                    observation: ProcessObservation::Live(
                        ProcessIncarnation::new(pid, &format!("native {seconds}")).unwrap(),
                    ),
                    parent,
                    start: StartOrder::precise(seconds, micros),
                });
            }
            self.tree.process_link(pid, deadline)
        }
        fn execute(&self, _: CommandRequest<'_>) -> Result<CommandOutput, CommandError> {
            panic!("available native evidence must not launch ps");
        }
    }

    fn native_chain() -> Tree {
        Tree::default()
            .native(1000, 900, 4_000, 0)
            .native(900, 700, 3_000, 0)
            .native(700, 1, 2_000, 0)
    }

    #[test]
    fn native_links_build_the_chain_without_a_subprocess() {
        let runner = NativeOnly::new(native_chain());
        assert_eq!(chain(&runner, 1000, soon()).unwrap(), [1000, 900, 700, 1]);
        // Every link was read twice: the walk, then the agreement check.
        assert!(runner.reads.borrow().values().all(|reads| *reads == 2));
        // A parent that started in the same instant as its child is in order.
        let same = NativeOnly::new(
            Tree::default()
                .native(1000, 900, 4_000, 5)
                .native(900, 1, 4_000, 5),
        );
        assert_eq!(chain(&same, 1000, soon()).unwrap(), [1000, 900, 1]);
    }

    #[test]
    fn a_native_chain_that_cannot_be_verified_fails_closed_without_ps() {
        let unavailable = |runner: &NativeOnly| {
            matches!(chain(runner, 1000, soon()), Err(AncestryError::Unavailable))
        };
        // A parent that started after its child is a reused pid, not the parent.
        let reused = NativeOnly::new(
            Tree::default()
                .native(1000, 900, 4_000, 0)
                .native(900, 700, 4_000, 1)
                .native(700, 1, 2_000, 0),
        );
        assert!(unavailable(&reused));
        // A mid-chain native read that fails is never completed by ps.
        let missing = NativeOnly::new(
            Tree::default()
                .native(1000, 900, 4_000, 0)
                .native(700, 1, 2_000, 0),
        );
        assert!(unavailable(&missing));
        // A link reparented between the walk and the second read.
        assert!(unavailable(
            &NativeOnly::new(native_chain()).then(900, Some((500, 3_000, 0)))
        ));
        // A link whose start changed: another process now holds the pid.
        assert!(unavailable(
            &NativeOnly::new(native_chain()).then(700, Some((1, 2_500, 0)))
        ));
        // A link that is gone at the second read.
        assert!(unavailable(
            &NativeOnly::new(native_chain()).then(1000, None)
        ));
        // A zombie on the chain is not a live ancestor.
        let zombie = NativeOnly::new(
            Tree::default()
                .native(1000, 900, 4_000, 0)
                .zombie(900, 700, 3_000)
                .native(700, 1, 2_000, 0),
        );
        assert!(unavailable(&zombie));
    }

    /// #7362: with native links and names, the named caller chain reads no `ps`. `names`
    /// answers `process_name`; `renamed` answers a pid's second and later name reads.
    struct NamedNative {
        links: NativeOnly,
        names: HashMap<u64, &'static str>,
        renamed: HashMap<u64, &'static str>,
        denied: Vec<u64>,
        argv: HashMap<u64, NativeText<Vec<String>>>,
        name_reads: RefCell<HashMap<u64, usize>>,
    }
    impl NamedNative {
        fn new(links: NativeOnly) -> Self {
            Self {
                links,
                names: HashMap::from([(1000, "codex"), (900, "zsh"), (700, "tmux: server")]),
                renamed: HashMap::new(),
                denied: Vec::new(),
                argv: HashMap::new(),
                name_reads: RefCell::default(),
            }
        }
    }
    impl CommandRunner for NamedNative {
        fn process_link(&self, pid: u64, deadline: Instant) -> Option<ProcessLink> {
            self.links.process_link(pid, deadline)
        }
        fn process_name(&self, pid: u64, _: Instant) -> Option<NativeText<String>> {
            let mut reads = self.name_reads.borrow_mut();
            let count = reads.entry(pid).or_default();
            *count += 1;
            if self.denied.contains(&pid) {
                return Some(NativeText::Denied);
            }
            if *count > 1
                && let Some(name) = self.renamed.get(&pid)
            {
                return Some(NativeText::Read((*name).to_owned()));
            }
            Some(self.names.get(&pid).map_or(NativeText::Unreadable, |name| {
                NativeText::Read((*name).to_owned())
            }))
        }
        fn process_argv(&self, pid: u64, _: Instant) -> Option<NativeText<Vec<String>>> {
            Some(
                self.argv
                    .get(&pid)
                    .cloned()
                    .unwrap_or(NativeText::Unreadable),
            )
        }
        fn execute(&self, request: CommandRequest<'_>) -> Result<CommandOutput, CommandError> {
            self.links.execute(request)
        }
    }

    #[test]
    fn native_links_and_names_build_the_named_chain_without_a_subprocess() {
        let runner = NamedNative::new(NativeOnly::new(native_chain()));
        assert_eq!(
            command_chain(&runner, 1000, soon()).unwrap(),
            [
                (1000, "codex".to_owned()),
                (900, "zsh".to_owned()),
                (700, "tmux: server".to_owned())
            ]
        );
        assert!(runner.name_reads.borrow().values().all(|reads| *reads == 2));
    }

    #[test]
    fn a_named_native_chain_that_cannot_be_verified_fails_closed_without_ps() {
        let unavailable = |runner: &NamedNative| {
            matches!(
                command_chain(runner, 1000, soon()),
                Err(AncestryError::Unavailable)
            )
        };
        // A name that changed between the reads: another program now holds the pid.
        let mut renamed = NamedNative::new(NativeOnly::new(native_chain()));
        renamed.renamed.insert(900, "sh");
        assert!(unavailable(&renamed));
        // A name missing mid-chain is never read from ps instead.
        let mut nameless = NamedNative::new(NativeOnly::new(native_chain()));
        nameless.names.remove(&900);
        assert!(unavailable(&nameless));
        // The link rules hold too: a reparent between reads, and a reused parent pid.
        assert!(unavailable(&NamedNative::new(
            NativeOnly::new(native_chain()).then(900, Some((500, 3_000, 0)))
        )));
        let reused = NativeOnly::new(
            Tree::default()
                .native(1000, 900, 4_000, 0)
                .native(900, 700, 4_000, 1)
                .native(700, 1, 2_000, 0),
        );
        assert!(unavailable(&NamedNative::new(reused)));
    }

    /// #7366: another user's process (setuid `ps` could name it, a native read cannot) keeps
    /// its verified link but no name, so it never matches an executable.
    #[test]
    fn a_denied_link_is_verified_but_named_by_nothing() {
        let mut runner = NamedNative::new(NativeOnly::new(native_chain()));
        runner.denied.push(700);
        let chain = command_chain(&runner, 1000, soon()).unwrap();
        assert_eq!(
            chain,
            [
                (1000, "codex".to_owned()),
                (900, "zsh".to_owned()),
                (700, String::new())
            ]
        );
        assert!(
            chain
                .iter()
                .filter(|(_, name)| std::path::Path::new(name).file_name().is_some())
                .all(|(pid, _)| *pid != 700)
        );
    }

    /// #7366: a recognized executable's argv is read natively, with its link agreeing before
    /// and after; a denied or unreadable vector refuses and never reads ps.
    #[test]
    fn caller_arguments_are_read_natively_and_fail_closed() {
        let mut runner = NamedNative::new(NativeOnly::new(native_chain()));
        runner.argv.insert(
            1000,
            NativeText::Read(vec!["codex".into(), "app-server".into()]),
        );
        runner.argv.insert(900, NativeText::Denied);
        let snapshot = CallerSnapshot::capture(&runner, 1000, soon()).unwrap();
        assert_eq!(snapshot.arguments(1000).unwrap(), "codex app-server");
        for pid in [900, 700] {
            assert!(matches!(
                snapshot.arguments(pid),
                Err(AncestryError::Unavailable)
            ));
        }
        // The process exited or its pid was reused between the link reads.
        let mut reused =
            NamedNative::new(NativeOnly::new(native_chain()).then(1000, Some((900, 9_000, 0))));
        reused
            .argv
            .insert(1000, NativeText::Read(vec!["codex".into()]));
        let snapshot = CallerSnapshot {
            runner: &reused,
            chain: Vec::new(),
            deadline: soon(),
        };
        assert!(matches!(
            snapshot.arguments(1000),
            Err(AncestryError::Unavailable)
        ));
    }

    /// On Linux the native name is what `ps -o comm=` prints for the same process, the
    /// 15-character kernel truncation included: both read `/proc/<pid>/comm`.
    /// On macOS the native name is `argv[0]`, which is what `ps -o comm=` prints there; a
    /// process of another user is named by nothing natively and checked to be one (#7366).
    #[cfg(any(target_os = "linux", target_os = "macos"))]
    #[test]
    fn native_names_match_ps_comm_on_a_live_chain() {
        fn own_uid() -> String {
            let output = std::process::Command::new("id").arg("-u").output().unwrap();
            String::from_utf8(output.stdout).unwrap().trim().to_owned()
        }
        let runner = crate::process::UnixCommandRunner;
        let first = std::process::id();
        let native = command_chain(&runner, first, soon()).unwrap();
        assert!(!native.is_empty());
        let pids = native
            .iter()
            .map(|(pid, _)| pid.to_string())
            .collect::<Vec<_>>()
            .join(",");
        let output = std::process::Command::new("ps")
            .args(["-ww", "-o", "pid=,uid=,comm=", "-p", &pids])
            .env("LC_ALL", "C")
            .output()
            .unwrap();
        let text = String::from_utf8(output.stdout).unwrap();
        for (pid, name) in &native {
            let row = text
                .lines()
                .find(|line| line.split_whitespace().next() == Some(&pid.to_string()))
                .unwrap_or_else(|| panic!("{pid} not in ps"));
            let rest = row.trim_start();
            let rest = rest[rest.find(char::is_whitespace).unwrap()..].trim_start();
            let uid_end = rest.find(char::is_whitespace).unwrap();
            let (uid, comm) = (&rest[..uid_end], rest[uid_end..].trim());
            if name.is_empty() {
                // Denied natively: only another user's process may be, and setuid ps names it.
                assert_ne!(uid, own_uid(), "{pid} {comm}");
                continue;
            }
            assert_eq!(comm, name, "{pid}");
            #[cfg(target_os = "linux")]
            assert!(name.chars().count() <= 15, "{name}");
        }
    }
}
