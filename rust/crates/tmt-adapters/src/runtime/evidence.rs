//! Runtime-owned ancestry proof; tmux supplies only the verified pane PID.

use crate::process::{
    CommandRunner,
    ps::query_ps,
    runtime::{ProcessObservation, observe_runtime_process},
};
use std::{
    collections::{HashMap, HashSet},
    path::Path,
    time::Instant,
};
use tmt_core::{binding::session::RuntimeLiveness, endpoint::ProcessIncarnation};

/// Select only a unique immediate named child, then pin it to this owned launch.
/// Recognition of the launcher remains with the driver's lifecycle policy.
pub(crate) fn observe_direct_main_child(
    runner: &impl CommandRunner,
    launcher: &ProcessIncarnation,
    owner: &ProcessIncarnation,
    pane: u64,
    deadline: Instant,
    executable: &str,
) -> Result<Option<ProcessIncarnation>, crate::process::ancestry::AncestryError> {
    use crate::process::ancestry::{AncestryError, pinned_chain_through};
    let snapshot = || {
        query_ps(
            runner,
            &["-A".into(), "-o".into(), "pid=,ppid=,comm=".into()],
            deadline,
            4 * 1024 * 1024,
        )
        .map_err(AncestryError::Command)
        .and_then(|out| String::from_utf8(out.stdout).map_err(|_| AncestryError::Unavailable))
    };
    let exact_live = |expected: &ProcessIncarnation| {
        observe_runtime_process(runner, expected.pid(), deadline)
            .map(|actual| actual.matches(expected) == RuntimeLiveness::Alive)
            .map_err(AncestryError::Command)
    };
    let Some(pid) = direct_child(&snapshot()?, launcher.pid(), executable)? else {
        return Ok(None);
    };
    let ProcessObservation::Live(native) =
        observe_runtime_process(runner, pid, deadline).map_err(AncestryError::Command)?
    else {
        return Err(AncestryError::Unavailable);
    };
    // Pin the path to the pane, including the launch owner even when the pane
    // is one of the two nearer processes. The pane's ancestors do not enter
    // the placement proof.
    let endpoint = if pane == native.pid() || pane == launcher.pid() {
        owner.pid()
    } else {
        pane
    };
    let chain = pinned_chain_through(runner, native.pid(), endpoint, deadline)?;
    if chain
        .links()
        .first()
        .is_none_or(|link| link.process != native)
        || chain
            .links()
            .get(1)
            .is_none_or(|link| &link.process != launcher)
        || chain
            .links()
            .get(2)
            .is_none_or(|link| &link.process != owner)
    {
        return Err(AncestryError::Unavailable);
    }
    // Read native before this snapshot: classify_recorded's incarnation check
    // then proves the row belonged to this process throughout that read.
    let verified = snapshot()?;
    let verified_rows = rows(&verified).ok_or(AncestryError::Unavailable)?;
    if row(&verified_rows, launcher.pid()).map(|(parent, _)| parent) != Some(owner.pid())
        || direct_child(&verified, launcher.pid(), executable)? != Some(native.pid())
        || classify_recorded(runner, &verified, &native, pane, deadline) != RecordedRuntime::Main
        || !exact_live(launcher)?
        || !exact_live(owner)?
        || Instant::now() >= deadline
    {
        return Err(AncestryError::Unavailable);
    }
    Ok(Some(native))
}

fn direct_child(
    text: &str,
    parent: u64,
    executable: &str,
) -> Result<Option<u64>, crate::process::ancestry::AncestryError> {
    use crate::process::ancestry::AncestryError;
    let parsed = rows(text).ok_or(AncestryError::Unavailable)?;
    // This is an absence/uniqueness proof, like replacement discovery: a bad
    // row could hide a second candidate, so it cannot be ignored here.
    if parsed.values().any(Option::is_none) || row(&parsed, parent).is_none() {
        return Err(AncestryError::Unavailable);
    }
    let mut children = parsed.iter().filter_map(|(&pid, value)| {
        let (observed_parent, command) = value.as_ref()?;
        (*observed_parent == parent
            && Path::new(command).file_name() == Some(std::ffi::OsStr::new(executable)))
        .then_some(pid)
    });
    let first = children.next();
    if children.next().is_some() {
        return Err(AncestryError::Unavailable);
    }
    Ok(first)
}

/// A direct conversation or an independent hook must belong to the pane's
/// main provider, never a nested invocation. Reuse the same native process
/// snapshot and incarnation boundary.
pub(crate) fn observe_main_in_pane(
    runner: &impl CommandRunner,
    caller: u64,
    pane: u64,
    deadline: Instant,
    executable: &str,
) -> Option<ProcessIncarnation> {
    let ancestry = Ancestry::read(runner, caller, deadline)?;
    let process = main_ancestor_in(&ancestry.rows()?, caller, pane, executable)?;
    match observe_runtime_process(runner, process, deadline).ok()? {
        ProcessObservation::Live(value) => Some(value),
        _ => None,
    }
}

/// Prove both placements on one snapshot, then recheck both incarnations.
/// Callers must have captured `recorded` before this snapshot.
pub(crate) fn live_supersession(
    runner: &impl CommandRunner,
    caller: u64,
    pane: u64,
    incoming: &ProcessIncarnation,
    recorded: &ProcessIncarnation,
    deadline: Instant,
    executable: &str,
) -> bool {
    if incoming == recorded {
        return false;
    }
    let Ok(snapshot) = query_ps(
        runner,
        &["-A".into(), "-o".into(), "pid=,ppid=,comm=".into()],
        deadline,
        4 * 1024 * 1024,
    ) else {
        return false;
    };
    let Ok(text) = std::str::from_utf8(&snapshot.stdout) else {
        return false;
    };
    if main_ancestor(text, caller, pane, executable) != Some(incoming.pid())
        || classify_recorded(runner, text, recorded, pane, deadline)
            != RecordedRuntime::ProvenNonMain
    {
        return false;
    }
    observe_runtime_process(runner, incoming.pid(), deadline)
        .is_ok_and(|observed| observed.matches(incoming) == RuntimeLiveness::Alive)
        && Instant::now() < deadline
}

fn main_ancestor(text: &str, caller: u64, pane: u64, executable: &str) -> Option<u64> {
    main_ancestor_in(&rows(text)?, caller, pane, executable)
}

fn main_ancestor_in(rows: &Rows<'_>, caller: u64, pane: u64, executable: &str) -> Option<u64> {
    let process = named_ancestor_in(rows, caller, pane, executable, false)?;
    // Starting above this provider must find no second provider on the same
    // pane ancestry. The pane itself may be the provider after shell exec.
    if process != pane
        && crate::drivers::Registry::builtin()
            .iter()
            .filter(|driver| driver.runtime.is_some())
            .flat_map(|driver| driver.descriptor.executables.iter())
            .any(|name| named_ancestor_in(rows, process, pane, name, false).is_some())
    {
        return None;
    }
    Some(process)
}

/// Recovery is based on a unique new runtime below the verified container,
/// never the shell PID or a provider name remembered in application state.
pub(crate) fn observe_replacement(
    runner: &impl CommandRunner,
    pane_pid: u64,
    deadline: Instant,
    executable: &str,
) -> Option<ProcessIncarnation> {
    let snapshot = query_ps(
        runner,
        &["-A".into(), "-o".into(), "pid=,ppid=,comm=".into()],
        deadline,
        4 * 1024 * 1024,
    )
    .ok()?;
    let text = std::str::from_utf8(&snapshot.stdout).ok()?;
    // Uniqueness is proved by absence: a bad row could hide a second runtime,
    // so this reader keeps the strict rule that every row is good (#5354).
    if rows(text)?.values().any(Option::is_none) {
        return None;
    }
    let mut candidates = Vec::new();
    for line in text.lines() {
        let (pid, tail) = line.trim().split_once(char::is_whitespace)?;
        let (_, command) = tail.trim_start().split_once(char::is_whitespace)?;
        if Path::new(command.trim()).file_name() != Some(std::ffi::OsStr::new(executable)) {
            continue;
        }
        let pid = pid.parse::<u64>().ok()?;
        if named_ancestor(text, pid, pane_pid, executable, true) == Some(pid) {
            candidates.push(pid);
        }
    }
    let [pid] = candidates.as_slice() else {
        return None;
    };
    match observe_runtime_process(runner, *pid, deadline).ok()? {
        ProcessObservation::Live(value) => Some(value),
        _ => None,
    }
}

/// Unlike replacement discovery, this selects only the captured incarnation.
/// It must still be this driver's main process under the verified pane, and
/// must not be the pane itself: stopping that process would close the pane.
pub(crate) fn movable_process(
    runner: &impl CommandRunner,
    recorded: &ProcessIncarnation,
    pane: u64,
    deadline: Instant,
    executable: &str,
) -> Option<ProcessIncarnation> {
    if recorded.pid() == pane {
        return None;
    }
    let ancestry = Ancestry::read(runner, recorded.pid(), deadline)?;
    let parsed = ancestry.rows()?;
    if Path::new(row(&parsed, recorded.pid())?.1).file_name()
        != Some(std::ffi::OsStr::new(executable))
    {
        return None;
    }
    (classify_rows(runner, &parsed, recorded, pane, deadline) == RecordedRuntime::Main)
        .then(|| recorded.clone())
}

/// Where a recorded runtime sits relative to its verified pane (#3919).
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum RecordedRuntime {
    /// No other built-in provider sits between it and the pane.
    Main,
    /// Below another provider in the pane, or on a complete chain outside it.
    ProvenNonMain,
    /// The snapshot or the process observation proves neither.
    Unknown,
}

/// Classifies `recorded` against the verified `pane` on `snapshot`, a
/// `pid=,ppid=,comm=` listing. `recorded` must have been read from the binding
/// before `snapshot` was captured: an incarnation that still matches after it
/// was then alive throughout, so the snapshot row for its PID is its own, not
/// a reuser's. A reparenting during the read is not covered.
pub(crate) fn classify_recorded(
    runner: &impl CommandRunner,
    snapshot: &str,
    recorded: &ProcessIncarnation,
    pane: u64,
    deadline: Instant,
) -> RecordedRuntime {
    match rows(snapshot) {
        Some(rows) => classify_rows(runner, &rows, recorded, pane, deadline),
        None => RecordedRuntime::Unknown,
    }
}

fn classify_rows(
    runner: &impl CommandRunner,
    rows: &Rows<'_>,
    recorded: &ProcessIncarnation,
    pane: u64,
    deadline: Instant,
) -> RecordedRuntime {
    let placement = placement_in(rows, recorded.pid(), pane);
    if placement == RecordedRuntime::Unknown {
        return placement;
    }
    match observe_runtime_process(runner, recorded.pid(), deadline) {
        Ok(observation) if observation.matches(recorded) == RuntimeLiveness::Alive => placement,
        _ => RecordedRuntime::Unknown,
    }
}

/// Only a complete chain decides: a provider seen below a missing link, a
/// loop or the step bound is still `Unknown`. The walk ends at the pane or at
/// the PID 1 row, and the pane is checked first.
#[cfg(test)]
fn placement(text: &str, recorded: u64, pane: u64) -> RecordedRuntime {
    match rows(text) {
        Some(rows) => placement_in(&rows, recorded, pane),
        None => RecordedRuntime::Unknown,
    }
}

fn placement_in(rows: &Rows<'_>, recorded: u64, pane: u64) -> RecordedRuntime {
    if row(rows, recorded).is_none() {
        return RecordedRuntime::Unknown;
    }
    // The pane process itself may be the provider after a shell exec.
    if recorded == pane {
        return RecordedRuntime::Main;
    }
    let mut nested = false;
    let mut pid = recorded;
    let mut seen = HashSet::new();
    for _ in 0..64 {
        if !seen.insert(pid) {
            return RecordedRuntime::Unknown;
        }
        let Some((parent, command)) = row(rows, pid) else {
            return RecordedRuntime::Unknown;
        };
        if pid == pane {
            return if nested || builtin_provider(command) {
                RecordedRuntime::ProvenNonMain
            } else {
                RecordedRuntime::Main
            };
        }
        nested |= pid != recorded && builtin_provider(command);
        if pid == 1 {
            return RecordedRuntime::ProvenNonMain;
        }
        if parent == 0 {
            return RecordedRuntime::Unknown;
        }
        pid = parent;
    }
    RecordedRuntime::Unknown
}

fn builtin_provider(command: &str) -> bool {
    let name = Path::new(command).file_name();
    crate::drivers::Registry::builtin()
        .iter()
        .filter(|driver| driver.runtime.is_some())
        .flat_map(|driver| driver.descriptor.executables.iter())
        .any(|executable| name == Some(std::ffi::OsStr::new(executable)))
}

#[cfg(test)]
fn ancestor(text: &str, caller: u64, pane: u64, executable: &str) -> Option<u64> {
    named_ancestor(text, caller, pane, executable, false)
}

/// Each PID's `(parent, command)` row; `None` for a malformed or repeated row.
type Rows<'a> = HashMap<u64, Option<(u64, &'a str)>>;

/// The rows a walk up from one process needs (#7368). A runner that reads links and names
/// natively gives the verified named chain from that process to PID 1: another user's
/// process and the PID 1 anchor have empty names, so they never match a provider, and an
/// unverifiable chain is no answer at all, never a ps read. Only a runner without native
/// reads keeps the one bounded `ps -A` snapshot.
enum Ancestry {
    Native(Vec<crate::process::ancestry::NamedLink>),
    Snapshot(String),
}

impl Ancestry {
    fn read(runner: &impl CommandRunner, from: u64, deadline: Instant) -> Option<Self> {
        match crate::process::ancestry::native_named_links(runner, from, deadline) {
            Some(links) => links.ok().map(Self::Native),
            None => {
                let snapshot = query_ps(
                    runner,
                    &["-A".into(), "-o".into(), "pid=,ppid=,comm=".into()],
                    deadline,
                    4 * 1024 * 1024,
                )
                .ok()?;
                String::from_utf8(snapshot.stdout).ok().map(Self::Snapshot)
            }
        }
    }

    fn rows(&self) -> Option<Rows<'_>> {
        match self {
            Self::Native(links) => {
                let mut rows: Rows<'_> = links
                    .iter()
                    .map(|(pid, parent, name)| (*pid, Some((*parent, name.as_str()))))
                    .collect();
                if links.last().is_some_and(|(_, parent, _)| *parent == 1) {
                    rows.insert(1, Some((0, "")));
                }
                Some(rows)
            }
            Self::Snapshot(text) => rows(text),
        }
    }
}

/// One `pid=,ppid=,comm=` row per PID. A line that does not start with a PID
/// makes the whole snapshot unusable. A PID whose row is malformed or repeated
/// has no usable row (`None`): a walk that reaches it proves nothing, and a walk
/// that does not is unaffected by it, since other processes start and exit
/// while ps reads the table (#5354). A reader that proves something by the
/// absence of rows, as replacement discovery does, must refuse any `None`.
fn rows(text: &str) -> Option<Rows<'_>> {
    let mut rows = HashMap::new();
    for line in text.lines().map(str::trim).filter(|line| !line.is_empty()) {
        let (pid, tail) = line.split_once(char::is_whitespace).unwrap_or((line, ""));
        let pid = pid.parse::<u64>().ok()?;
        let row = tail
            .trim_start()
            .split_once(char::is_whitespace)
            .and_then(|(parent, command)| Some((parent.parse::<u64>().ok()?, command.trim())));
        rows.entry(pid)
            .and_modify(|repeated| *repeated = None)
            .or_insert(row);
    }
    Some(rows)
}

/// The PID's one well-formed row, if it has one.
fn row<'a>(rows: &Rows<'a>, pid: u64) -> Option<(u64, &'a str)> {
    rows.get(&pid).copied().flatten()
}

fn named_ancestor(
    text: &str,
    caller: u64,
    pane: u64,
    executable: &str,
    include_caller: bool,
) -> Option<u64> {
    named_ancestor_in(&rows(text)?, caller, pane, executable, include_caller)
}

fn named_ancestor_in(
    rows: &Rows<'_>,
    caller: u64,
    pane: u64,
    executable: &str,
    include_caller: bool,
) -> Option<u64> {
    let mut pid = caller;
    let mut seen = HashSet::new();
    let mut runtime = None;
    for _ in 0..64 {
        if !seen.insert(pid) {
            return None;
        }
        let (parent, command) = row(rows, pid)?;
        if (include_caller || pid != caller)
            && Path::new(command)
                .file_name()
                .is_some_and(|name| name == executable)
            && runtime.is_none()
        {
            runtime = Some(pid);
        }
        if pid == pane {
            return runtime;
        }
        if parent <= 1 {
            return None;
        }
        pid = parent;
    }
    None
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn main_provider_refuses_nested_and_unrelated_native_callers() {
        let tree = "10 1 sh\n20 10 claude\n30 20 sh\n40 30 claude\n50 40 tmt\n";
        assert_eq!(main_ancestor(tree, 30, 10, "claude"), Some(20));
        assert_eq!(main_ancestor(tree, 30, 20, "claude"), Some(20));
        assert_eq!(main_ancestor(tree, 50, 10, "claude"), None);
        assert_eq!(
            main_ancestor(
                &tree.replace("40 30 claude", "40 30 codex"),
                50,
                10,
                "codex"
            ),
            None
        );
        assert_eq!(main_ancestor(tree, 50, 99, "claude"), None);
        assert_eq!(main_ancestor(tree, 30, 10, "codex"), None);
        assert_eq!(
            main_ancestor("10 20 sh\n20 10 claude\n30 20 tmt\n", 30, 99, "claude"),
            None
        );
    }
    #[test]
    fn only_the_terminal_provider_of_a_daemon_tree_is_the_main_provider() {
        // A terminal Claude that starts a daemon, a pty host and a worker: four
        // Claude processes on one pane ancestry, each with its own hook caller.
        let tree = "10 1 zsh\n20 10 /opt/bin/claude\n21 20 tmt\n30 20 claude\n31 30 tmt\n\
                    40 30 claude\n41 40 tmt\n50 40 claude\n60 50 sh\n61 60 tmt\n";
        assert_eq!(main_ancestor(tree, 21, 10, "claude"), Some(20));
        for caller in [31, 41, 61] {
            assert_eq!(main_ancestor(tree, caller, 10, "claude"), None, "{caller}");
        }
        // A provider that is the pane process, after shell exec, is the main one.
        assert_eq!(main_ancestor(tree, 21, 20, "claude"), Some(20));
        assert_eq!(
            main_ancestor("20 1 claude\n21 20 tmt\n", 21, 20, "claude"),
            Some(20)
        );
    }
    #[test]
    fn claude_must_be_on_the_chain_in_the_verified_pane() {
        let tree = "10 1 /bin/zsh\n20 10 /opt/bin/claude\n30 20 /bin/sh\n40 30 /bin/tmt\n50 40 /bin/tmt\n60 1 /bin/zsh\n";
        assert_eq!(ancestor(tree, 50, 10, "claude"), Some(20));
        assert_eq!(ancestor(tree, 50, 20, "claude"), Some(20));
        assert_eq!(ancestor(tree, 50, 60, "claude"), None);
        assert_eq!(
            ancestor(
                &tree.replace("/opt/bin/claude", "/opt/bin/codex"),
                50,
                10,
                "claude"
            ),
            None
        );
        assert_eq!(
            ancestor(&format!("{tree}20 10 claude\n"), 50, 10, "claude"),
            None
        );
        assert_eq!(
            ancestor(&tree.replace("30 20", "30 40"), 50, 10, "claude"),
            None
        );
    }

    use RecordedRuntime::{Main, ProvenNonMain, Unknown};

    const DAEMON: &str = "1 0 launchd\n10 1 zsh\n20 10 claude\n30 20 claude\n40 30 claude\n";

    #[test]
    fn a_recorded_runtime_is_main_only_with_no_provider_up_to_its_pane() {
        assert_eq!(placement(DAEMON, 20, 10), Main);
        assert_eq!(
            placement("10 1 zsh\n15 10 tmt\n20 15 claude\n", 20, 10),
            Main
        );
        // After a shell exec the pane process is the provider, whatever runs
        // above the pane.
        assert_eq!(placement(DAEMON, 20, 20), Main);
        assert_eq!(placement("5 1 claude\n20 5 claude\n", 20, 20), Main);
    }

    #[test]
    fn a_provider_up_to_the_pane_proves_the_recorded_runtime_nested() {
        assert_eq!(placement(DAEMON, 40, 10), ProvenNonMain);
        assert_eq!(placement(DAEMON, 30, 10), ProvenNonMain);
        // The pane process itself is a provider above the recorded one.
        assert_eq!(
            placement("20 1 claude\n30 20 sh\n40 30 claude\n", 40, 20),
            ProvenNonMain
        );
        assert_eq!(
            placement(
                &DAEMON.replace("20 10 claude", "20 10 /opt/bin/codex"),
                40,
                10
            ),
            ProvenNonMain
        );
        assert_eq!(
            placement("10 1 zsh\n20 10 claude\n30 20 sh\n40 30 codex\n", 40, 10),
            ProvenNonMain
        );
    }

    #[test]
    fn only_the_pid_1_row_ends_a_chain_outside_the_pane() {
        let outside = "1 0 launchd\n10 1 zsh\n20 10 claude\n30 1 claude\n40 30 claude\n";
        assert_eq!(placement(outside, 40, 10), ProvenNonMain);
        assert_eq!(
            placement(&outside.replace("1 0 launchd\n", ""), 40, 10),
            Unknown
        );
        assert_eq!(
            placement("2 0 kthreadd\n10 2 zsh\n40 2 claude\n", 40, 10),
            Unknown
        );
        // The pane is checked before the root.
        assert_eq!(placement("1 0 launchd\n40 1 claude\n", 40, 1), Main);
        assert_eq!(
            placement("1 0 launchd\n30 1 claude\n40 30 claude\n", 40, 1),
            ProvenNonMain
        );
    }

    #[test]
    fn an_incomplete_chain_is_unknown_even_after_a_provider() {
        assert_eq!(placement(DAEMON, 99, 10), Unknown);
        assert_eq!(
            placement(&DAEMON.replace("30 20 claude\n", ""), 40, 10),
            Unknown
        );
        // Provider 30 is seen before the missing link 20.
        assert_eq!(
            placement(&DAEMON.replace("20 10 claude\n", ""), 40, 10),
            Unknown
        );
        assert_eq!(placement("30 40 claude\n40 30 claude\n", 40, 10), Unknown);
        assert_eq!(placement("30 40 sh\n40 30 claude\n", 40, 10), Unknown);
        // A line that is not a PID row, or a second row for a walked PID.
        for malformed in ["x 1 sh\n", "40 1 claude\n"] {
            assert_eq!(
                placement(&format!("{DAEMON}{malformed}"), 40, 10),
                Unknown,
                "{malformed}"
            );
        }
        // A bad row of a process off the walk changes nothing (#5354).
        for unrelated in ["50 y sh\n", "50\n"] {
            assert_eq!(
                placement(&format!("{DAEMON}{unrelated}"), 40, 10),
                ProvenNonMain,
                "{unrelated}"
            );
        }
    }

    #[test]
    fn the_walk_visits_at_most_64_processes_counting_the_recorded_one() {
        // Pane 1000 under PID 1; the recorded runtime is `length` processes
        // down from it, counting both.
        let chain = |length: u64| {
            let mut text = String::from("1 0 launchd\n1000 1 zsh\n");
            for pid in 1001..1000 + length {
                text.push_str(&format!("{pid} {} sh\n", pid - 1));
            }
            text
        };
        assert_eq!(placement(&chain(64), 1063, 1000), Main);
        assert_eq!(placement(&chain(65), 1064, 1000), Unknown);
        assert_eq!(placement(&chain(200), 1199, 5), Unknown);
    }

    const LIVE: &str = "Sun Sep 27 10:00:00 2026 S+\n";

    fn recorded(pid: u64) -> ProcessIncarnation {
        ProcessIncarnation::new(pid, "ps-v1:Sun Sep 27 10:00:00 2026").unwrap()
    }

    fn soon() -> Instant {
        Instant::now() + std::time::Duration::from_secs(5)
    }

    #[test]
    fn a_classified_runtime_is_still_the_recorded_incarnation_after_the_snapshot() {
        use crate::scripted_runner::ScriptedRunner;
        for (pid, placed) in [(20, Main), (40, ProvenNonMain)] {
            let runner = ScriptedRunner::new([Ok(LIVE)]);
            assert_eq!(
                classify_recorded(&runner, DAEMON, &recorded(pid), 10, soon()),
                placed
            );
            let calls = runner.calls.borrow();
            assert_eq!(calls.len(), 1);
            assert!(calls[0].args.contains(&pid.to_string()));
        }
        // A reused PID (another start), a stopped or zombie process, and an
        // unreadable answer prove nothing about the recorded incarnation.
        for answer in [
            "Sun Sep 27 10:00:01 2026 S+\n",
            "Sun Sep 27 10:00:00 2026 T+\n",
            "Sun Sep 27 10:00:00 2026 Z\n",
            "",
            "busy\n",
        ] {
            let runner = ScriptedRunner::new([Ok(answer)]);
            assert_eq!(
                classify_recorded(&runner, DAEMON, &recorded(40), 10, soon()),
                Unknown,
                "{answer:?}"
            );
        }
    }

    #[test]
    fn a_failed_observation_or_placement_classifies_nothing() {
        use crate::scripted_runner::{ScriptedRunner, failure};
        let runner = ScriptedRunner::new([Err(failure(true))]);
        assert_eq!(
            classify_recorded(&runner, DAEMON, &recorded(40), 10, soon()),
            Unknown
        );
        // A plain probe failure falls back to the observer's existence check;
        // this PID can't exist, so no live process is checked.
        let tree = "1 0 launchd\n10 1 zsh\n20 10 claude\n2147483647 20 claude\n";
        let runner = ScriptedRunner::new([Err(failure(false))]);
        assert_eq!(
            classify_recorded(&runner, tree, &recorded(2147483647), 10, soon()),
            Unknown
        );
        // An unknown placement asks nothing.
        let runner = ScriptedRunner::new([]);
        assert_eq!(
            classify_recorded(&runner, DAEMON, &recorded(99), 10, soon()),
            Unknown
        );
        assert!(runner.calls.borrow().is_empty());
    }

    /// Pane 10, its main provider 20, the hook 30 and its worker 40.
    const HOOK: &str = "1 0 init\n10 1 sh\n20 10 claude\n30 20 tmt\n40 30 tmt\n";

    fn answers(outputs: &[&str]) -> crate::scripted_runner::ScriptedRunner {
        let runner = crate::scripted_runner::ScriptedRunner::default();
        for output in outputs {
            runner.push_output(output.as_bytes().to_vec(), Vec::new());
        }
        runner
    }

    #[test]
    fn live_replacement_requires_one_snapshot_proving_both_incarnations() {
        let tree = "1 0 init\n10 1 sh\n20 10 claude\n30 20 tmt\n40 1 claude\n50 40 tmt\n";
        assert!(live_supersession(
            &answers(&[tree, LIVE, LIVE]),
            30,
            10,
            &recorded(20),
            &recorded(40),
            soon(),
            "claude"
        ));
        for (snapshot, caller, old, old_live, new_live) in [
            (tree, 30, 20, LIVE, LIVE), // the recorded key is the main provider
            (
                "1 0 init\n10 1 sh\n20 10 claude\n30 20 tmt\n40 10 claude\n",
                30,
                40,
                LIVE,
                LIVE,
            ), // another main provider
            (
                "1 0 init\n10 1 sh\n20 10 claude\n30 20 tmt\n40 x claude\n",
                30,
                40,
                LIVE,
                LIVE,
            ),
            (
                "1 0 init\n10 1 sh\n20 10 claude\n30 20 tmt\n40 41 claude\n",
                30,
                40,
                LIVE,
                LIVE,
            ), // missing ancestor
            (
                "1 0 init\n10 1 sh\n20 10 claude\n30 20 tmt\n40 41 claude\n41 40 sh\n",
                30,
                40,
                LIVE,
                LIVE,
            ), // loop
            (tree, 50, 40, LIVE, LIVE), // a nested or forked caller is not main
            (tree, 30, 40, "Sun Sep 27 10:00:01 2026 S+\n", LIVE), // reused recorded PID
            (tree, 30, 40, LIVE, "Sun Sep 27 10:00:01 2026 S+\n"), // reused incoming PID
        ] {
            assert!(!live_supersession(
                &answers(&[snapshot, old_live, new_live]),
                caller,
                10,
                &recorded(20),
                &recorded(old),
                soon(),
                "claude"
            ));
        }
    }

    #[test]
    fn a_bad_row_of_a_process_off_the_walk_leaves_the_main_provider_found() {
        // Other processes start and exit while ps reads the table (#5354).
        for unrelated in [
            "90 1\n",
            "90 x sh\n",
            "91 1 sh\n91 1 sh\n",
            "92 1 claude\n92 10 sh\n",
        ] {
            let text = format!("{HOOK}{unrelated}");
            assert_eq!(
                main_ancestor(&text, 40, 10, "claude"),
                Some(20),
                "{unrelated:?}"
            );
            assert_eq!(placement(&text, 20, 10), Main, "{unrelated:?}");
            assert_eq!(
                observe_main_in_pane(&answers(&[&text, LIVE]), 40, 10, soon(), "claude"),
                Some(recorded(20)),
                "{unrelated:?}"
            );
            assert_eq!(
                movable_process(
                    &answers(&[&text, LIVE]),
                    &recorded(20),
                    10,
                    soon(),
                    "claude"
                ),
                Some(recorded(20)),
                "{unrelated:?}"
            );
        }
    }

    #[test]
    fn a_replacement_is_unique_only_on_a_snapshot_with_no_bad_row() {
        // Pane 10 and provider 20. A second provider 21 sits under shell 22, so
        // 20 is not unique; a bad row must not hide 21 (#5354 review).
        let competing = "1 0 init\n10 1 sh\n20 10 claude\n21 22 claude\n22 10 sh\n";
        assert_eq!(
            observe_replacement(&answers(&[competing]), 10, soon(), "claude"),
            None
        );
        for text in [
            format!("{competing}22 10 sh\n"),
            format!("{competing}21 22 claude\n"),
            competing.replace("21 22 claude", "21 x claude"),
            format!("{competing}90 1\n"),
        ] {
            // A live answer is ready, so a wrongly admitted 20 shows as Some.
            assert_eq!(
                observe_replacement(&answers(&[&text, LIVE]), 10, soon(), "claude"),
                None,
                "{text:?}"
            );
        }
        // With no bad row, the one provider under the pane is the replacement.
        let single = "1 0 init\n10 1 sh\n20 10 claude\n22 10 sh\n";
        assert_eq!(
            observe_replacement(&answers(&[single, LIVE]), 10, soon(), "claude"),
            Some(recorded(20))
        );
    }

    #[test]
    fn a_bad_or_missing_row_on_the_walk_still_proves_nothing() {
        let row = |pid: u64| {
            HOOK.lines()
                .find(|line| line.starts_with(&format!("{pid} ")))
                .unwrap()
                .to_owned()
        };
        // The worker, the hook, the provider and the pane are each on the walk.
        for pid in [40, 30, 20, 10] {
            let line = row(pid);
            for text in [
                HOOK.replace(&format!("{line}\n"), ""),
                HOOK.replace(&line, &format!("{pid} 1")),
                HOOK.replace(&line, &format!("{pid} x claude")),
                format!("{HOOK}{line}\n"),
            ] {
                assert_eq!(main_ancestor(&text, 40, 10, "claude"), None, "{text:?}");
                assert_eq!(
                    observe_main_in_pane(&answers(&[&text]), 40, 10, soon(), "claude"),
                    None,
                    "{text:?}"
                );
                if pid <= 20 {
                    assert_eq!(placement(&text, 20, 10), Unknown, "{text:?}");
                    assert_eq!(
                        movable_process(&answers(&[&text]), &recorded(20), 10, soon(), "claude"),
                        None,
                        "{text:?}"
                    );
                }
            }
        }
        // A line that is not a PID row cannot be placed, so no row is trusted.
        let text = format!("{HOOK}x 1 sh\n");
        assert_eq!(main_ancestor(&text, 40, 10, "claude"), None);
        assert_eq!(placement(&text, 20, 10), Unknown);
    }

    #[test]
    fn a_move_proves_the_exact_main_driver_and_never_the_pane_or_a_nested_agent() {
        use crate::scripted_runner::ScriptedRunner;
        let runner = ScriptedRunner::new([Ok(DAEMON), Ok(LIVE)]);
        assert_eq!(
            movable_process(&runner, &recorded(20), 10, soon(), "claude"),
            Some(recorded(20))
        );
        let runner = ScriptedRunner::new([Ok(DAEMON), Ok(LIVE)]);
        assert_eq!(
            movable_process(&runner, &recorded(40), 10, soon(), "claude"),
            None
        );
        let runner = ScriptedRunner::new([]);
        assert_eq!(
            movable_process(&runner, &recorded(20), 20, soon(), "claude"),
            None
        );
        assert!(runner.calls.borrow().is_empty());
        let runner = ScriptedRunner::new([Ok(DAEMON)]);
        assert_eq!(
            movable_process(&runner, &recorded(20), 10, soon(), "codex"),
            None
        );
        assert_eq!(runner.calls.borrow().len(), 1);
        for answer in [
            "Sun Sep 27 10:00:01 2026 S+\n",
            "Sun Sep 27 10:00:00 2026 T+\n",
            "busy\n",
        ] {
            let runner = ScriptedRunner::new([Ok(DAEMON), Ok(answer)]);
            assert_eq!(
                movable_process(&runner, &recorded(20), 10, soon(), "claude"),
                None
            );
        }
    }
}

#[cfg(test)]
mod direct_child_tests {
    use super::*;

    use crate::process::{
        CommandError, CommandOutput, CommandRequest,
        ancestry::{ProcessLink, StartOrder},
    };
    use std::{cell::Cell, time::Duration};

    struct LaunchTree {
        parent: u64,
        reused: Option<u64>,
        replace_native: bool,
        native_reads: Cell<u32>,
        reads: Cell<u32>,
    }
    fn incarnation(pid: u64) -> ProcessIncarnation {
        ProcessIncarnation::new(pid, "fixture-start").unwrap()
    }
    impl CommandRunner for LaunchTree {
        fn execute(&self, _: CommandRequest<'_>) -> Result<CommandOutput, CommandError> {
            self.reads.set(self.reads.get() + 1);
            Ok(CommandOutput {
                stdout: format!(
                    "1 0 init\n4 1 sh\n5 4 tmt\n10 {} node\n20 10 codex\n",
                    self.parent
                )
                .into_bytes(),
                stderr: vec![],
            })
        }
        fn process_observation(&self, pid: u64, _: Instant) -> Option<ProcessObservation> {
            self.reads.set(self.reads.get() + 1);
            if pid == 20 {
                self.native_reads.set(self.native_reads.get() + 1);
            }
            let reused = self.reused == Some(pid)
                || (pid == 20 && self.replace_native && self.native_reads.get() > 1);
            Some(ProcessObservation::Live(if reused {
                ProcessIncarnation::new(pid, "replacement-start").unwrap()
            } else {
                incarnation(pid)
            }))
        }
        fn process_link(&self, pid: u64, deadline: Instant) -> Option<ProcessLink> {
            Some(ProcessLink {
                observation: self.process_observation(pid, deadline).unwrap(),
                parent: match pid {
                    20 => 10,
                    10 => self.parent,
                    5 => 4,
                    4 => 1,
                    1 => 0,
                    _ => return None,
                },
                start: StartOrder::precise(1, 0),
            })
        }
    }

    #[test]
    fn selection_pins_both_launch_edges_and_every_incarnation() {
        for (parent, reused, replace_native, accepted) in [
            (5, None, false, true),
            (4, None, false, false),
            (5, Some(10), false, false),
            (5, Some(5), false, false),
            (5, None, true, false),
        ] {
            let runner = LaunchTree {
                parent,
                reused,
                replace_native,
                native_reads: Cell::new(0),
                reads: Cell::new(0),
            };
            let result = observe_direct_main_child(
                &runner,
                &incarnation(10),
                &incarnation(5),
                4,
                Instant::now() + Duration::from_secs(1),
                "codex",
            );
            assert_eq!(
                result.ok().flatten(),
                accepted.then(|| incarnation(20)),
                "parent={parent} reused={reused:?} replace_native={replace_native}"
            );
            if accepted {
                // Two snapshots, one initial native read, four pinned links
                // through the pane, and three final incarnation checks.
                assert_eq!(runner.reads.get(), 10);
            }
        }
    }

    #[test]
    fn native_selection_requires_one_immediate_child_and_complete_rows() {
        assert_eq!(
            direct_child("10 1 node\n20 10 codex\n30 20 codex\n", 10, "codex").unwrap(),
            Some(20)
        );
        assert_eq!(
            direct_child("10 1 node\n20 11 codex\n", 10, "codex").unwrap(),
            None
        );
        for text in [
            "10 1 node\n20 10 codex\n21 10 codex\n",
            "10 1 node\n20 10 codex\n20 10 codex\n",
            "10 1 node\n20 invalid\n",
            "20 10 codex\n",
        ] {
            assert!(direct_child(text, 10, "codex").is_err(), "{text}");
        }
    }

    /// A runner that answers links, names and observations natively and launches no
    /// process: every walk-up read must come from the verified native chain (#7368).
    struct NativeTree {
        /// pid -> (parent, start seconds, name); `None` names another user's process.
        links: HashMap<u64, (u64, u64, Option<&'static str>)>,
        /// Pids whose name cannot be read.
        unreadable: Vec<u64>,
    }

    impl NativeTree {
        fn new(rows: &[(u64, u64, Option<&'static str>)]) -> Self {
            Self {
                links: rows
                    .iter()
                    .enumerate()
                    .map(|(depth, (pid, parent, name))| {
                        (*pid, (*parent, 10_000 - depth as u64, *name))
                    })
                    .collect(),
                unreadable: Vec::new(),
            }
        }

        fn incarnation(&self, pid: u64) -> ProcessIncarnation {
            ProcessIncarnation::new(pid, &format!("native-{}", self.links[&pid].1)).unwrap()
        }
    }

    impl CommandRunner for NativeTree {
        fn process_link(
            &self,
            pid: u64,
            _: Instant,
        ) -> Option<crate::process::ancestry::ProcessLink> {
            let (parent, start, _) = self.links.get(&pid)?;
            Some(crate::process::ancestry::ProcessLink {
                observation: ProcessObservation::Live(self.incarnation(pid)),
                parent: *parent,
                start: crate::process::ancestry::StartOrder::precise(*start, 0),
            })
        }

        fn process_name(&self, pid: u64, _: Instant) -> Option<crate::process::NativeText<String>> {
            use crate::process::NativeText;
            Some(match self.links.get(&pid) {
                _ if self.unreadable.contains(&pid) => NativeText::Unreadable,
                Some((_, _, Some(name))) => NativeText::Read((*name).to_owned()),
                Some((_, _, None)) => NativeText::Denied,
                None => NativeText::Unreadable,
            })
        }

        fn process_observation(&self, pid: u64, _: Instant) -> Option<ProcessObservation> {
            Some(ProcessObservation::Live(self.incarnation(pid)))
        }

        fn execute(
            &self,
            _: crate::process::CommandRequest<'_>,
        ) -> Result<crate::process::CommandOutput, crate::process::CommandError> {
            panic!("a native walk-up read must not launch ps")
        }
    }

    fn soon() -> Instant {
        Instant::now() + std::time::Duration::from_secs(5)
    }

    /// The caller 50 runs under tmt 40, a shell 30, Claude 20 and the pane shell 10.
    fn pane_tree(between: Option<&'static str>) -> NativeTree {
        NativeTree::new(&[
            (50, 40, Some("tmt")),
            (40, 30, Some("/usr/local/bin/tmt")),
            (30, 20, between),
            (20, 10, Some("claude")),
            (10, 5, Some("-zsh")),
            (5, 1, Some("tmux")),
        ])
    }

    #[test]
    fn the_main_provider_in_a_pane_is_found_from_native_links_without_ps() {
        let tree = pane_tree(Some("sh"));
        assert_eq!(
            observe_main_in_pane(&tree, 50, 10, soon(), "claude"),
            Some(tree.incarnation(20))
        );
        // Another user's process between the provider and the caller is verified but named
        // by nothing, so it is never a provider and never hides the main one.
        let denied = pane_tree(None);
        assert_eq!(
            observe_main_in_pane(&denied, 50, 10, soon(), "claude"),
            Some(denied.incarnation(20))
        );
        // A nested provider makes no main one; an unreadable name fails closed, never ps.
        let nested = pane_tree(Some("claude"));
        assert_eq!(
            observe_main_in_pane(&nested, 50, 10, soon(), "claude"),
            None
        );
        let mut unreadable = pane_tree(Some("sh"));
        unreadable.unreadable.push(30);
        assert_eq!(
            observe_main_in_pane(&unreadable, 50, 10, soon(), "claude"),
            None
        );
    }

    #[test]
    fn a_recorded_runtime_is_placed_from_native_links_without_ps() {
        let tree = pane_tree(Some("sh"));
        let recorded = tree.incarnation(20);
        assert_eq!(
            movable_process(&tree, &recorded, 10, soon(), "claude"),
            Some(recorded.clone())
        );
        // Outside the pane: the chain reaches the PID 1 anchor, a proven non-main runtime.
        assert_eq!(
            movable_process(&tree, &recorded, 99, soon(), "claude"),
            None
        );
        let tree = pane_tree(Some("claude"));
        assert_eq!(
            movable_process(&tree, &tree.incarnation(30), 10, soon(), "claude"),
            None
        );
        let built = Ancestry::read(&tree, 30, soon()).unwrap();
        let built = built.rows().unwrap();
        assert_eq!(row(&built, 1), Some((0, "")), "the anchor row has no name");
        assert_eq!(placement_in(&built, 30, 10), RecordedRuntime::ProvenNonMain);
        assert_eq!(placement_in(&built, 30, 99), RecordedRuntime::ProvenNonMain);
    }
}
