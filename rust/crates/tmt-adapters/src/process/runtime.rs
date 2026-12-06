//! Bounded process-start observations. These do not establish interface ownership.

use super::{CommandError, CommandRequest, CommandRunner, ps::query_ps};
use nix::{errno::Errno, sys::signal::kill, unistd::Pid};
use std::{
    collections::{BTreeSet, HashMap},
    ffi::{OsStr, OsString},
    time::{Duration, Instant},
};
use tmt_core::binding::session::RuntimeLiveness;
use tmt_core::endpoint::ProcessIncarnation;

#[derive(Debug, Clone, PartialEq, Eq)]
pub enum ProcessObservation {
    Live(ProcessIncarnation),
    /// Present but stopped: refuse a second foreground launch, without treating
    /// the suspended process as a deliverable runtime.
    Stopped(ProcessIncarnation),
    /// A zombie, or a process that is exiting (ps flag E). Only an owned,
    /// unreaped child's probe retains this identity. Ordinary runtime
    /// observation maps both to Gone, and this never permits input.
    UnreapedZombie(ProcessIncarnation),
    Gone,
    Unknown,
}

impl ProcessObservation {
    pub fn matches(&self, expected: &ProcessIncarnation) -> RuntimeLiveness {
        match self {
            Self::Live(actual) if actual == expected => RuntimeLiveness::Alive,
            Self::Stopped(actual) if actual == expected => RuntimeLiveness::Unknown,
            Self::Live(_) | Self::Stopped(_) | Self::UnreapedZombie(_) | Self::Gone => {
                RuntimeLiveness::Gone
            }
            Self::Unknown => RuntimeLiveness::Unknown,
        }
    }
}

/// Uses native runner evidence, with bounded ps fallback when unavailable.
/// Fallback probes retain the shared child deadline/output/cleanup owner.
/// ps start identities have second resolution; they are not cryptographic tokens.
/// Callers must also establish that this process belongs to the target interface.
pub fn observe_runtime_process<R: CommandRunner>(
    runner: &R,
    pid: u64,
    deadline: Instant,
) -> Result<ProcessObservation, CommandError> {
    observe_process(runner, pid, deadline).map(|observation| match observation {
        ProcessObservation::UnreapedZombie(_) => ProcessObservation::Gone,
        other => other,
    })
}

#[derive(Debug)]
pub enum StopRuntimeError {
    Unverified(Unverifiable),
    TimedOut,
    Command(CommandError),
}

/// Why a stop could not verify the exact incarnation, named in its refusal (#7357).
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Unverifiable {
    /// The read started before its deadline and finished after it, on the monotonic clock.
    LateRead,
    /// The same incarnation is stopped.
    Stopped,
    /// An in-time read gave no evidence: an unrecognized state or a failed probe.
    Unreadable,
}
impl Unverifiable {
    pub fn code(self) -> &'static str {
        match self {
            Self::LateRead => "late_read",
            Self::Stopped => "stopped",
            Self::Unreadable => "unreadable",
        }
    }
}

/// What one bounded read of the expected incarnation proved.
enum Verdict {
    Alive,
    Gone,
    Unverifiable(Unverifiable),
}

/// One read of `expected`, timed on the monotonic clock. A late read is decided by when the
/// read started and finished, never inferred from its result.
fn verdict<R: CommandRunner>(
    runner: &R,
    expected: &ProcessIncarnation,
    deadline: Instant,
) -> Result<Verdict, CommandError> {
    let started = Instant::now();
    let observation = observe_runtime_process(runner, expected.pid(), deadline)?;
    let finished = Instant::now();
    Ok(match observation.matches(expected) {
        RuntimeLiveness::Alive => Verdict::Alive,
        RuntimeLiveness::Gone => Verdict::Gone,
        RuntimeLiveness::Unknown => {
            Verdict::Unverifiable(if started < deadline && finished >= deadline {
                Unverifiable::LateRead
            } else if matches!(observation, ProcessObservation::Stopped(_)) {
                Unverifiable::Stopped
            } else {
                Unverifiable::Unreadable
            })
        }
    })
}

/// The incarnation's liveness for a caller that refuses whatever it cannot verify.
pub(crate) fn verified_liveness<R: CommandRunner>(
    runner: &R,
    expected: &ProcessIncarnation,
    deadline: Instant,
) -> Result<bool, StopRuntimeError> {
    match verdict(runner, expected, deadline).map_err(StopRuntimeError::Command)? {
        Verdict::Alive => Ok(true),
        Verdict::Gone => Ok(false),
        Verdict::Unverifiable(why) => Err(StopRuntimeError::Unverified(why)),
    }
}

impl std::fmt::Display for StopRuntimeError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        match self {
            Self::Unverified(why) => write!(
                f,
                "The agent's process incarnation could not be verified (observation: {})",
                why.code()
            ),
            Self::TimedOut => {
                f.write_str("The agent did not conclusively exit within the stop allowance")
            }
            Self::Command(error) => error.fmt(f),
        }
    }
}
impl std::error::Error for StopRuntimeError {}

/// A requested stop is observation only after its one TERM. Waiting belongs
/// outside the binding writer; dropping this handle never signals anything.
pub struct RuntimeStop<'a, R> {
    runner: &'a R,
    expected: Option<ProcessIncarnation>,
    deadline: Instant,
}

impl<R: CommandRunner> RuntimeStop<'_, R> {
    pub fn wait(self) -> Result<(), StopRuntimeError> {
        let deadline = self.deadline;
        self.wait_until(deadline)
    }

    pub(crate) fn wait_until(self, deadline: Instant) -> Result<(), StopRuntimeError> {
        let Some(expected) = self.expected else {
            return Ok(());
        };
        wait_for_runtime_exit(self.runner, &expected, deadline)
    }
}

pub(crate) fn wait_for_runtime_exit<R: CommandRunner>(
    runner: &R,
    expected: &ProcessIncarnation,
    deadline: Instant,
) -> Result<(), StopRuntimeError> {
    loop {
        if Instant::now() >= deadline {
            return Err(StopRuntimeError::TimedOut);
        }
        match verdict(runner, expected, deadline).map_err(StopRuntimeError::Command)? {
            Verdict::Gone => return Ok(()),
            // The allowance ended while the read ran: no conclusive exit, which is a timeout.
            // Any signal that follows re-verifies the exact incarnation first.
            Verdict::Unverifiable(Unverifiable::LateRead) => {
                return Err(StopRuntimeError::TimedOut);
            }
            Verdict::Unverifiable(why) => return Err(StopRuntimeError::Unverified(why)),
            Verdict::Alive => (),
        }
        std::thread::sleep(
            Duration::from_millis(25).min(deadline.saturating_duration_since(Instant::now())),
        );
    }
}

/// The caller must first prove this incarnation belongs exclusively to its
/// verified binding, and is not the pane process. Recheck immediately before
/// one TERM; never signal a process group, force termination, or retry.
/// Request under the binding coordination lock, then release it before wait.
pub fn request_runtime_stop<'a, R: CommandRunner>(
    runner: &'a R,
    expected: &ProcessIncarnation,
    deadline: Instant,
) -> Result<RuntimeStop<'a, R>, StopRuntimeError> {
    request_runtime_signal(runner, expected, deadline, StopSignal::Term)
}

#[derive(Clone, Copy)]
pub(crate) enum StopSignal {
    Term,
    Kill,
}

pub(crate) fn request_runtime_signal<'a, R: CommandRunner>(
    runner: &'a R,
    expected: &ProcessIncarnation,
    deadline: Instant,
    signal: StopSignal,
) -> Result<RuntimeStop<'a, R>, StopRuntimeError> {
    if Instant::now() >= deadline {
        return Err(StopRuntimeError::TimedOut);
    }
    // Re-verified immediately before the one signal: whatever cannot be verified, a late read
    // included, refuses with no signal.
    if !verified_liveness(runner, expected, deadline)? {
        return Ok(RuntimeStop {
            runner,
            expected: None,
            deadline,
        });
    }
    runner
        .execute(CommandRequest {
            program: OsStr::new("/bin/kill"),
            args: &[
                match signal {
                    StopSignal::Term => "-TERM",
                    StopSignal::Kill => "-KILL",
                }
                .into(),
                expected.pid().to_string().into(),
            ],
            input: &[],
            deadline,
            max_output_bytes: 1024,
        })
        .map_err(StopRuntimeError::Command)?;
    Ok(RuntimeStop {
        runner,
        expected: Some(expected.clone()),
        deadline,
    })
}

/// Runtime liveness of a binding whose endpoint the caller has verified. This
/// neither establishes presence nor grants routing authority; every host uses
/// it after its own endpoint check.
pub fn binding_runtime<R: CommandRunner>(
    runner: &R,
    binding: &tmt_core::binding::Binding,
    deadline: Instant,
) -> Result<tmt_core::binding::session::RuntimeState, CommandError> {
    use tmt_core::binding::session::{RuntimeState, SessionTransition};
    let mut runtime = binding.session.state;
    if let Some(key) = &binding.session.key {
        let observation = observe_runtime_process(runner, key.incarnation.pid(), deadline)?;
        runtime = match observation.matches(&key.incarnation) {
            RuntimeLiveness::Alive
                if runtime == RuntimeState::Ended
                    || (runtime == RuntimeState::Unknown
                        && binding.session.last_transition == Some(SessionTransition::Ended)) =>
            {
                // A provider session may end while its pane runtime still accepts
                // input. Shared servers outside that pane cannot prove readiness.
                // This observation never repairs the stored session.
                match super::ancestry::chain(runner, key.incarnation.pid(), deadline) {
                    Ok(chain) if chain.contains(&binding.pane_pid) => RuntimeState::Running,
                    Err(super::ancestry::AncestryError::Command(error))
                        if error.cleanup_failed() =>
                    {
                        return Err(error);
                    }
                    _ => RuntimeState::Unknown,
                }
            }
            RuntimeLiveness::Alive => runtime,
            RuntimeLiveness::Gone => RuntimeState::Ended,
            RuntimeLiveness::Unknown => RuntimeState::Unknown,
        };
        if runtime == RuntimeState::Running
            && let Some(owner) = &binding.session.launch_owner
        {
            let observation = observe_runtime_process(runner, owner.pid(), deadline)?;
            if observation.matches(owner) != RuntimeLiveness::Alive {
                runtime = RuntimeState::Unknown;
            }
        }
    } else if runtime == RuntimeState::Running {
        runtime = RuntimeState::Unknown;
    }
    Ok(runtime)
}

/// Whether a recorded process is conclusively gone (`ESRCH`); anything else,
/// including a reused PID we cannot tell apart, is not proof of loss.
pub fn recorded_process_gone(pid: u64) -> bool {
    i32::try_from(pid)
        .ok()
        .filter(|pid| *pid > 0)
        .is_some_and(|pid| kill(Pid::from_raw(pid), None) == Err(Errno::ESRCH))
}

/// Called only while InteractiveChild still owns an unreaped PID. This is not
/// a general routing probe: retained zombie evidence is lifecycle-only.
pub(super) fn observe_owned_child<R: CommandRunner>(
    runner: &R,
    child: &super::interactive::InteractiveChild,
    deadline: Instant,
) -> Result<ProcessObservation, CommandError> {
    observe_process(runner, u64::from(child.pid()), deadline)
}

fn observe_process<R: CommandRunner>(
    runner: &R,
    pid: u64,
    deadline: Instant,
) -> Result<ProcessObservation, CommandError> {
    if Instant::now() >= deadline {
        return Ok(ProcessObservation::Unknown);
    }
    let Ok(raw_pid) = i32::try_from(pid) else {
        return Ok(ProcessObservation::Unknown);
    };
    if raw_pid <= 0 {
        return Ok(ProcessObservation::Unknown);
    }
    if let Some(observation) = runner.process_observation(pid, deadline) {
        return Ok(if Instant::now() < deadline {
            observation
        } else {
            ProcessObservation::Unknown
        });
    }
    let args: Vec<OsString> = ["-p", &pid.to_string(), "-o", "lstart=", "-o", "stat="]
        .into_iter()
        .map(Into::into)
        .collect();
    match query_ps(runner, &args, deadline, 512) {
        Ok(output) => return Ok(parse_process_observation(pid, &output.stdout)),
        Err(error) if error.cleanup_failed() => return Err(error),
        Err(_) => {}
    }
    Ok(if kill(Pid::from_raw(raw_pid), None) == Err(Errno::ESRCH) {
        ProcessObservation::Gone
    } else {
        ProcessObservation::Unknown
    })
}

/// The start token of a live or stopped process, recorded beside its pid so
/// a reused pid can later be told apart. `None` when the process can't be
/// observed or is gone; only a child that could not be cleaned up fails.
pub fn observe_start<R: CommandRunner>(
    runner: &R,
    pid: u64,
    deadline: Instant,
) -> Result<Option<String>, CommandError> {
    Ok(match observe_runtime_process(runner, pid, deadline)? {
        ProcessObservation::Live(process) | ProcessObservation::Stopped(process) => {
            Some(process.start_identity().to_owned())
        }
        _ => None,
    })
}

/// The incarnations of several processes, with one batched ps fallback, for an
/// external host's verification (#570): its server and its scoped pane
/// shells. A pid that is gone, a zombie, exiting or not parsed is absent, and
/// a failed call leaves every pid absent; an absent pid is unknown, never
/// evidence.
/// Only a fallback child that could not be cleaned up fails.
pub fn observe_starts<R: CommandRunner>(
    runner: &R,
    pids: &[u64],
    deadline: Instant,
) -> Result<HashMap<u64, ProcessIncarnation>, CommandError> {
    let pids: BTreeSet<u64> = pids
        .iter()
        .copied()
        .filter(|pid| i32::try_from(*pid).is_ok_and(|pid| pid > 0))
        .collect();
    if pids.is_empty() {
        return Ok(HashMap::new());
    }
    // Fall back as a whole batch, preserving all-unknown acquisition failures.
    let pid_list: Vec<u64> = pids.iter().copied().collect();
    let native = runner.process_observations(&pid_list, deadline);
    if let Some(native) = native {
        if Instant::now() >= deadline {
            return Ok(HashMap::new());
        }
        return Ok(native
            .into_iter()
            .filter_map(|value| match value {
                ProcessObservation::Live(process) | ProcessObservation::Stopped(process) => {
                    Some((process.pid(), process))
                }
                _ => None,
            })
            .collect());
    }
    let list = pids
        .iter()
        .map(u64::to_string)
        .collect::<Vec<_>>()
        .join(",");
    let args: Vec<OsString> = ["-p", &list, "-o", "pid=", "-o", "lstart=", "-o", "stat="]
        .into_iter()
        .map(Into::into)
        .collect();
    let output = match query_ps(runner, &args, deadline, 128 * pids.len()) {
        Ok(output) => output,
        Err(error) if error.cleanup_failed() => return Err(error),
        Err(_) => return Ok(HashMap::new()),
    };
    let Ok(text) = std::str::from_utf8(&output.stdout) else {
        return Ok(HashMap::new());
    };
    Ok(text
        .lines()
        .filter_map(|line| {
            let (pid, rest) = line.trim_start().split_once(char::is_whitespace)?;
            let pid = pid.parse::<u64>().ok().filter(|pid| pids.contains(pid))?;
            match parse_process_observation(pid, rest.as_bytes()) {
                ProcessObservation::Live(process) | ProcessObservation::Stopped(process) => {
                    Some((pid, process))
                }
                _ => None,
            }
        })
        .collect())
}

pub(super) fn parse_process_observation(pid: u64, bytes: &[u8]) -> ProcessObservation {
    let Ok(text) = std::str::from_utf8(bytes) else {
        return ProcessObservation::Unknown;
    };
    let fields: Vec<_> = text.split_whitespace().collect();
    if bytes.len() > 512
        || fields.len() != 6
        || !["Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"].contains(&fields[0])
        || ![
            "Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec",
        ]
        .contains(&fields[1])
        || !fields[2]
            .parse::<u8>()
            .is_ok_and(|day| (1..=31).contains(&day))
        || fields[3].len() != 8
        || fields[3].split(':').count() != 3
        || !fields[3]
            .split(':')
            .all(|part| part.len() == 2 && part.bytes().all(|b| b.is_ascii_digit()))
        || fields[4].len() != 4
        || !fields[4].bytes().all(|b| b.is_ascii_digit())
    {
        return ProcessObservation::Unknown;
    }
    if fields[5].starts_with('Z') {
        return ProcessIncarnation::new(pid, &format!("ps-v1:{}", fields[..5].join(" ")))
            .map(ProcessObservation::UnreapedZombie)
            .unwrap_or(ProcessObservation::Unknown);
    }
    if matches!(fields[5].as_bytes().first(), Some(b'X' | b'x')) {
        return ProcessObservation::Gone;
    }
    // BSD ps flag E: the process is trying to exit. Darwin's native read
    // fails then, and ps shows the state as `?E` until it is a zombie.
    if fields[5].bytes().skip(1).any(|flag| flag == b'E') {
        return ProcessIncarnation::new(pid, &format!("ps-v1:{}", fields[..5].join(" ")))
            .map(ProcessObservation::UnreapedZombie)
            .unwrap_or(ProcessObservation::Unknown);
    }
    if matches!(fields[5].as_bytes().first(), Some(b'T' | b't')) {
        return ProcessIncarnation::new(pid, &format!("ps-v1:{}", fields[..5].join(" ")))
            .map(ProcessObservation::Stopped)
            .unwrap_or(ProcessObservation::Unknown);
    }
    if !matches!(
        fields[5].as_bytes().first(),
        Some(b'R' | b'S' | b'I' | b'D' | b'U')
    ) {
        return ProcessObservation::Unknown;
    }
    ProcessIncarnation::new(pid, &format!("ps-v1:{}", fields[..5].join(" ")))
        .map(ProcessObservation::Live)
        .unwrap_or(ProcessObservation::Unknown)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::process::{CommandFailure, CommandOutput, CommandRequest, UnixCommandRunner};
    use std::time::Duration;

    struct NativeOnly(ProcessObservation);

    impl CommandRunner for NativeOnly {
        fn process_observation(&self, pid: u64, deadline: Instant) -> Option<ProcessObservation> {
            assert_eq!(pid, 42);
            assert!(Instant::now() < deadline, "expired before acquisition");
            Some(self.0.clone())
        }

        fn execute(&self, _: CommandRequest<'_>) -> Result<CommandOutput, CommandError> {
            panic!("available native evidence must not launch ps");
        }
    }

    #[test]
    fn single_native_observations_preserve_states_without_launching_ps() {
        let key = ProcessIncarnation::new(42, "ps-v1:Sun Sep 27 10:00:00 2026").unwrap();
        for observation in [
            ProcessObservation::Live(key.clone()),
            ProcessObservation::Stopped(key.clone()),
            ProcessObservation::UnreapedZombie(key),
            ProcessObservation::Gone,
            ProcessObservation::Unknown,
        ] {
            let runner = NativeOnly(observation.clone());
            let deadline = Instant::now() + Duration::from_secs(5);
            assert_eq!(
                observe_process(&runner, 42, deadline).unwrap(),
                observation,
                "owned-child acquisition must retain zombie identity"
            );
            let expected = match observation {
                ProcessObservation::UnreapedZombie(_) => ProcessObservation::Gone,
                other => other,
            };
            assert_eq!(
                observe_runtime_process(&runner, 42, deadline).unwrap(),
                expected
            );
        }
    }

    #[test]
    fn single_observation_refuses_expired_budgets_and_invalid_pids_before_acquisition() {
        let runner = NativeOnly(ProcessObservation::Unknown);
        for pid in [0, i32::MAX as u64 + 1, u64::MAX] {
            assert_eq!(
                observe_runtime_process(&runner, pid, Instant::now() + Duration::from_secs(5))
                    .unwrap(),
                ProcessObservation::Unknown
            );
        }
        assert_eq!(
            observe_runtime_process(&runner, 42, Instant::now()).unwrap(),
            ProcessObservation::Unknown
        );
    }

    #[test]
    fn late_native_evidence_is_unknown_without_a_second_probe() {
        struct Late;
        impl CommandRunner for Late {
            fn process_observation(&self, _: u64, deadline: Instant) -> Option<ProcessObservation> {
                // Model an acquisition consuming its budget, not a readiness wait.
                std::thread::sleep(deadline.saturating_duration_since(Instant::now()));
                Some(ProcessObservation::Gone)
            }
            fn execute(&self, _: CommandRequest<'_>) -> Result<CommandOutput, CommandError> {
                panic!("late native evidence must not start another probe");
            }
        }
        assert_eq!(
            observe_runtime_process(&Late, 42, Instant::now() + Duration::from_millis(1)).unwrap(),
            ProcessObservation::Unknown
        );
    }

    #[cfg(any(target_os = "macos", target_os = "linux"))]
    #[test]
    fn native_runners_identify_the_worker_without_executable_ps() {
        struct NoPs<R>(R);
        impl<R: CommandRunner> CommandRunner for NoPs<R> {
            fn process_observation(
                &self,
                pid: u64,
                deadline: Instant,
            ) -> Option<ProcessObservation> {
                self.0.process_observation(pid, deadline)
            }
            fn execute(&self, _: CommandRequest<'_>) -> Result<CommandOutput, CommandError> {
                panic!("worker identification must work when ps execution is denied");
            }
        }
        let pid = u64::from(std::process::id());
        let deadline = Instant::now() + Duration::from_secs(5);
        let ordinary = observe_runtime_process(&NoPs(UnixCommandRunner), pid, deadline).unwrap();
        let worker =
            observe_runtime_process(&NoPs(super::super::SupervisedProbeRunner), pid, deadline)
                .unwrap();
        assert!(matches!(worker, ProcessObservation::Live(_)));
        assert_eq!(ordinary, worker);
    }

    #[test]
    fn strict_observations_distinguish_reused_pid_zombie_and_uncertainty() {
        let first = parse_process_observation(42, b"Sun Sep 27 10:00:00 2026 S+\n");
        let ProcessObservation::Live(key) = &first else {
            panic!("valid process");
        };
        assert_eq!(first.matches(key), RuntimeLiveness::Alive);
        assert_eq!(
            parse_process_observation(42, b"Sun Sep 27 10:00:00 2026 T+\n"),
            ProcessObservation::Stopped(key.clone())
        );
        assert_eq!(
            parse_process_observation(42, b"Sun Sep 27 10:00:00 2026 X\n").matches(key),
            RuntimeLiveness::Gone,
            "a process being reaped has ended"
        );
        assert_eq!(
            parse_process_observation(42, b"Sun Sep 27 10:00:01 2026 S+\n").matches(key),
            RuntimeLiveness::Gone
        );
        assert_eq!(
            parse_process_observation(42, b"Sun Sep 27 10:00:00 2026 Z\n").matches(key),
            RuntimeLiveness::Gone
        );
        for bytes in [
            b"".as_slice(),
            b"noise",
            b"Sun Sep 27 10:00:00 2026 S extra",
            b"Sun Sep 27 10:00:00 2026 ?",
            b"Sun Sep 27 10:00:00 2026 T",
            b"Sun Sep 27 10:00:00 2026 T+",
            b"Sun Sep 27 10:00:00 2026 t",
        ] {
            assert_eq!(
                parse_process_observation(42, bytes).matches(key),
                RuntimeLiveness::Unknown
            );
        }
    }

    #[test]
    fn an_exiting_process_has_ended_with_its_exact_start() {
        // Darwin ps, captured while an owned child was in exit (#4875). The
        // native read had failed, and `kill -0` still found the pid.
        let exiting: &[u8] = b"Wed Oct 28 06:13:42 2026     ?E   \n";
        let key = ProcessIncarnation::new(42, "ps-v1:Wed Oct 28 06:13:42 2026").unwrap();
        for bytes in [exiting, b"Wed Oct 28 06:13:42 2026 SE\n"] {
            assert_eq!(
                parse_process_observation(42, bytes),
                ProcessObservation::UnreapedZombie(key.clone()),
                "{}",
                String::from_utf8_lossy(bytes)
            );
        }
        // Without the exit flag, an unknown state is still no evidence.
        for bytes in [
            b"Wed Oct 28 06:13:42 2026 ?\n".as_slice(),
            b"Wed Oct 28 06:13:42 2026 ?+\n",
            b"Wed Oct 28 06:13:42 2026 E\n",
        ] {
            assert_eq!(
                parse_process_observation(42, bytes),
                ProcessObservation::Unknown,
                "{}",
                String::from_utf8_lossy(bytes)
            );
        }
        struct Exiting;
        impl CommandRunner for Exiting {
            fn execute(&self, _: CommandRequest<'_>) -> Result<CommandOutput, CommandError> {
                Ok(CommandOutput {
                    stdout: b"Wed Oct 28 06:13:42 2026     ?E   \n".to_vec(),
                    stderr: vec![],
                })
            }
        }
        let deadline = Instant::now() + Duration::from_secs(1);
        // Ordinary observation: ended. An owned child keeps its exact start.
        assert_eq!(
            observe_runtime_process(&Exiting, 42, deadline).unwrap(),
            ProcessObservation::Gone
        );
        let owned = observe_process(&Exiting, 42, deadline).unwrap();
        assert_eq!(owned, ProcessObservation::UnreapedZombie(key.clone()));
        assert_eq!(owned.matches(&key), RuntimeLiveness::Gone);
    }

    #[test]
    fn a_recorded_start_is_the_runtime_observations_token_or_unknown() {
        let pid = u64::from(std::process::id());
        let deadline = Instant::now() + Duration::from_secs(5);
        let ProcessObservation::Live(single) =
            observe_runtime_process(&UnixCommandRunner, pid, deadline).unwrap()
        else {
            panic!("the test process is live");
        };
        assert_eq!(
            observe_start(&UnixCommandRunner, pid, deadline)
                .unwrap()
                .as_deref(),
            Some(single.start_identity())
        );
        struct Runner(&'static [u8]);
        impl CommandRunner for Runner {
            fn execute(&self, _: CommandRequest<'_>) -> Result<CommandOutput, CommandError> {
                Ok(CommandOutput {
                    stdout: self.0.to_vec(),
                    stderr: vec![],
                })
            }
        }
        for (stdout, expected) in [
            (
                b"Sun Sep 27 10:00:00 2026 T\n".as_slice(),
                Some("ps-v1:Sun Sep 27 10:00:00 2026"),
            ),
            (b"Sun Sep 27 10:00:00 2026 Z\n", None),
            (b"garbage\n", None),
        ] {
            assert_eq!(
                observe_start(&Runner(stdout), 42, deadline)
                    .unwrap()
                    .as_deref(),
                expected,
                "{stdout:?}"
            );
        }
    }

    #[test]
    fn one_ps_call_observes_many_starts_and_drops_what_it_cannot_prove() {
        struct Runner(std::cell::Cell<usize>, Result<&'static [u8], ()>);
        impl CommandRunner for Runner {
            fn execute(&self, request: CommandRequest<'_>) -> Result<CommandOutput, CommandError> {
                self.0.set(self.0.get() + 1);
                assert_eq!(
                    request.args[3..]
                        .iter()
                        .map(|v| v.to_str().unwrap())
                        .collect::<Vec<_>>(),
                    [
                        "-p",
                        "7,42,43,44",
                        "-o",
                        "pid=",
                        "-o",
                        "lstart=",
                        "-o",
                        "stat="
                    ]
                );
                assert_eq!(request.max_output_bytes, 4 * 128);
                self.1
                    .map(|stdout| CommandOutput {
                        stdout: stdout.to_vec(),
                        stderr: vec![],
                    })
                    .map_err(|()| {
                        CommandError::new(CommandFailure::Exit {
                            code: Some(1),
                            signal: None,
                        })
                    })
            }
        }
        let deadline = Instant::now() + Duration::from_secs(1);
        let runner = Runner(
            std::cell::Cell::new(0),
            Ok(b"   42 Sun Sep 27 10:00:00 2026 S+
   43 Sun Sep 27 10:00:01 2026 T
   44 Sun Sep 27 10:00:02 2026 Z
   99 Sun Sep 27 10:00:03 2026 S
    7 garbage
"),
        );
        // Duplicates and invalid pids are dropped before the one call.
        let observed =
            observe_starts(&runner, &[44, 42, 0, 43, 42, 7, u64::MAX], deadline).unwrap();
        assert_eq!(runner.0.get(), 1);
        assert_eq!(
            observed,
            HashMap::from([
                (
                    42,
                    ProcessIncarnation::new(42, "ps-v1:Sun Sep 27 10:00:00 2026").unwrap()
                ),
                (
                    43,
                    ProcessIncarnation::new(43, "ps-v1:Sun Sep 27 10:00:01 2026").unwrap()
                ),
            ]),
            "a zombie, an unasked pid and an unparsed line are absent"
        );
        // A failed call proves nothing about any pid; no pids, no call.
        let failed = Runner(std::cell::Cell::new(0), Err(()));
        assert_eq!(
            observe_starts(&failed, &[7, 42, 43, 44], deadline).unwrap(),
            HashMap::new()
        );
        let idle = Runner(std::cell::Cell::new(0), Err(()));
        assert_eq!(
            observe_starts(&idle, &[0], deadline).unwrap(),
            HashMap::new()
        );
        assert_eq!(idle.0.get(), 0);
        // A real batched observation equals the single one.
        let pid = u64::from(std::process::id());
        let ProcessObservation::Live(single) =
            observe_runtime_process(&UnixCommandRunner, pid, deadline).unwrap()
        else {
            panic!("the test process is live");
        };
        assert_eq!(
            observe_starts(&UnixCommandRunner, &[pid], deadline)
                .unwrap()
                .get(&pid),
            Some(&single)
        );
    }

    #[test]
    fn native_batch_filters_states_and_falls_back_as_a_whole() {
        struct Native {
            unavailable: bool,
            calls: std::cell::Cell<usize>,
        }
        impl CommandRunner for Native {
            fn process_observation(&self, pid: u64, _: Instant) -> Option<ProcessObservation> {
                let key = ProcessIncarnation::new(pid, "ps-v1:Sun Sep 27 10:00:00 2026").unwrap();
                match pid {
                    42 => Some(ProcessObservation::Live(key)),
                    43 => Some(ProcessObservation::Stopped(key)),
                    44 if self.unavailable => None,
                    _ => Some(ProcessObservation::UnreapedZombie(key)),
                }
            }
            fn execute(&self, request: CommandRequest<'_>) -> Result<CommandOutput, CommandError> {
                self.calls.set(self.calls.get() + 1);
                assert_eq!(request.args[4], "42,43,44");
                Err(CommandError::new(CommandFailure::Exit {
                    code: Some(1),
                    signal: None,
                }))
            }
        }
        let deadline = Instant::now() + Duration::from_secs(5);
        let runner = Native {
            unavailable: false,
            calls: std::cell::Cell::new(0),
        };
        let observed = observe_starts(&runner, &[42, 43, 44, 42, 0], deadline).unwrap();
        assert_eq!(observed.len(), 2);
        assert!(observed.contains_key(&42) && observed.contains_key(&43));
        assert_eq!(runner.calls.get(), 0);
        let runner = Native {
            unavailable: true,
            calls: std::cell::Cell::new(0),
        };
        assert!(
            observe_starts(&runner, &[42, 43, 44], deadline)
                .unwrap()
                .is_empty()
        );
        assert_eq!(
            runner.calls.get(),
            1,
            "fallback failure discards native positives too"
        );
    }

    #[test]
    fn native_batch_omits_gone_pid_without_ps_fallback() {
        struct GoneBatch {
            calls: std::cell::Cell<usize>,
        }
        impl CommandRunner for GoneBatch {
            fn process_observation(&self, pid: u64, _: Instant) -> Option<ProcessObservation> {
                let key = ProcessIncarnation::new(pid, "ps-v1:Sun Sep 27 10:00:00 2026").unwrap();
                match pid {
                    42 => Some(ProcessObservation::Live(key)),
                    43 => Some(ProcessObservation::Stopped(key)),
                    44 => Some(ProcessObservation::Gone),
                    _ => None,
                }
            }
            fn execute(&self, _: CommandRequest<'_>) -> Result<CommandOutput, CommandError> {
                self.calls.set(self.calls.get() + 1);
                panic!("gone pid must not trigger ps fallback");
            }
        }
        let deadline = Instant::now() + Duration::from_secs(5);
        let runner = GoneBatch {
            calls: std::cell::Cell::new(0),
        };
        let observed = observe_starts(&runner, &[42, 43, 44], deadline).unwrap();
        assert_eq!(runner.calls.get(), 0);
        assert_eq!(observed.len(), 2);
        assert!(observed.contains_key(&42));
        assert!(observed.contains_key(&43));
        assert!(!observed.contains_key(&44));
    }

    #[test]
    fn probe_passes_fixed_locale_and_caller_budget_to_existing_owner() {
        struct Runner(Instant);
        impl CommandRunner for Runner {
            fn execute(&self, request: CommandRequest<'_>) -> Result<CommandOutput, CommandError> {
                assert_eq!(request.program, "/usr/bin/env");
                assert_eq!(request.deadline, self.0);
                assert_eq!(request.max_output_bytes, 512);
                assert_eq!(
                    request
                        .args
                        .iter()
                        .map(|v| v.to_str().unwrap())
                        .collect::<Vec<_>>(),
                    [
                        "LC_ALL=C", "TZ=UTC", "/bin/ps", "-p", "42", "-o", "lstart=", "-o", "stat="
                    ]
                );
                Ok(CommandOutput {
                    stdout: b"Sun Sep 27 10:00:00 2026 S\n".to_vec(),
                    stderr: vec![],
                })
            }
        }
        let deadline = Instant::now() + Duration::from_secs(1);
        assert!(matches!(
            observe_runtime_process(&Runner(deadline), 42, deadline).unwrap(),
            ProcessObservation::Live(_)
        ));
    }

    #[test]
    fn missing_ps_uses_only_the_second_fixed_candidate_with_the_same_budget() {
        struct Runner(std::cell::Cell<usize>, Instant);
        impl CommandRunner for Runner {
            fn execute(&self, request: CommandRequest<'_>) -> Result<CommandOutput, CommandError> {
                let call = self.0.get();
                self.0.set(call + 1);
                assert_eq!(request.program, "/usr/bin/env");
                assert_eq!(request.deadline, self.1);
                assert_eq!(request.max_output_bytes, 512);
                assert_eq!(request.args[2], ["/bin/ps", "/usr/bin/ps"][call]);
                if call == 0 {
                    Err(CommandError::new(CommandFailure::Exit {
                        code: Some(127),
                        signal: None,
                    }))
                } else {
                    Ok(CommandOutput {
                        stdout: b"Sun Sep 27 10:00:00 2026 S\n".to_vec(),
                        stderr: vec![],
                    })
                }
            }
        }
        let deadline = Instant::now() + Duration::from_secs(1);
        let runner = Runner(std::cell::Cell::new(0), deadline);
        assert!(matches!(
            observe_runtime_process(&runner, 42, deadline).unwrap(),
            ProcessObservation::Live(_)
        ));
        assert_eq!(runner.0.get(), 2);
    }

    #[test]
    fn current_process_has_repeatable_start_identity() {
        let read = || {
            observe_runtime_process(
                &UnixCommandRunner,
                u64::from(std::process::id()),
                Instant::now() + Duration::from_secs(1),
            )
            .unwrap()
        };
        let first = read();
        assert!(matches!(first, ProcessObservation::Live(_)));
        assert_eq!(first, read());
    }

    /// Native observations and the signal command are scripted separately:
    /// no test PID is ever signalled, even when the incarnation is invalid.
    #[test]
    fn stopping_a_runtime_signals_only_one_verified_incarnation_and_requires_confirmed_exit() {
        use std::cell::RefCell;
        use std::collections::VecDeque;
        struct StopRunner {
            observations: RefCell<VecDeque<ProcessObservation>>,
            signals: RefCell<Vec<Vec<OsString>>>,
            fail: bool,
        }
        impl CommandRunner for StopRunner {
            fn execute(
                &self,
                request: CommandRequest<'_>,
            ) -> Result<super::super::CommandOutput, CommandError> {
                if request.program == OsStr::new("/usr/bin/env") {
                    let observation = self
                        .observations
                        .borrow_mut()
                        .pop_front()
                        .expect("unexpected probe");
                    let text = match observation {
                        ProcessObservation::Live(process) => format!(
                            "{} S+\n",
                            process.start_identity().strip_prefix("ps-v1:").unwrap()
                        ),
                        ProcessObservation::Stopped(process) => format!(
                            "{} T+\n",
                            process.start_identity().strip_prefix("ps-v1:").unwrap()
                        ),
                        ProcessObservation::Gone | ProcessObservation::UnreapedZombie(_) => {
                            "Sun Sep 27 10:00:00 2026 Z\n".into()
                        }
                        ProcessObservation::Unknown => "unavailable\n".into(),
                    };
                    return Ok(super::super::CommandOutput {
                        stdout: text.into_bytes(),
                        stderr: vec![],
                    });
                }
                assert_eq!(request.program, OsStr::new("/bin/kill"));
                assert!(request.input.is_empty());
                self.signals.borrow_mut().push(request.args.to_vec());
                if self.fail {
                    Err(crate::scripted_runner::failure(false))
                } else {
                    Ok(super::super::CommandOutput {
                        stdout: vec![],
                        stderr: vec![],
                    })
                }
            }
        }
        let expected = ProcessIncarnation::new(42, "ps-v1:Sun Sep 27 10:00:00 2026").unwrap();
        let live = ProcessObservation::Live(expected.clone());
        for (signal, argument) in [(StopSignal::Term, "-TERM"), (StopSignal::Kill, "-KILL")] {
            for (case, observations, fail, signal_count, success) in [
                (
                    "exited",
                    vec![live.clone(), live.clone(), ProcessObservation::Gone],
                    false,
                    1,
                    true,
                ),
                (
                    "unknown-before",
                    vec![ProcessObservation::Unknown],
                    false,
                    0,
                    false,
                ),
                (
                    "stopped-before",
                    vec![ProcessObservation::Stopped(expected.clone())],
                    false,
                    0,
                    false,
                ),
                (
                    "reused-before",
                    vec![ProcessObservation::Live(
                        ProcessIncarnation::new(42, "ps-v1:Sun Sep 27 10:00:01 2026").unwrap(),
                    )],
                    false,
                    0,
                    true,
                ),
                (
                    "gone-before",
                    vec![ProcessObservation::Gone],
                    false,
                    0,
                    true,
                ),
                (
                    "unknown-after",
                    vec![live.clone(), ProcessObservation::Unknown],
                    false,
                    1,
                    false,
                ),
                ("refused-signal", vec![live.clone()], true, 1, false),
            ] {
                let runner = StopRunner {
                    observations: RefCell::new(observations.into()),
                    signals: RefCell::new(vec![]),
                    fail,
                };
                let result = request_runtime_signal(
                    &runner,
                    &expected,
                    Instant::now() + Duration::from_secs(2),
                    signal,
                )
                .and_then(RuntimeStop::wait);
                assert_eq!(result.is_ok(), success, "{case}: {result:?}");
                let signals = runner.signals.borrow();
                assert_eq!(signals.len(), signal_count, "{case}");
                for args in signals.iter() {
                    assert_eq!(args, &[OsString::from(argument), OsString::from("42")]);
                }
                assert!(runner.observations.borrow().is_empty(), "{case}");
            }
        }
        let runner = StopRunner {
            observations: RefCell::new(VecDeque::new()),
            signals: RefCell::new(vec![]),
            fail: false,
        };
        assert!(matches!(
            request_runtime_stop(&runner, &expected, Instant::now()).and_then(RuntimeStop::wait),
            Err(StopRuntimeError::TimedOut)
        ));
        assert!(runner.signals.borrow().is_empty());
    }

    /// The pane shell reaps an agent right after its TERM, and a poll can land
    /// while the kernel reports it as dead (`X`): that is an exit, not doubt.
    #[test]
    fn a_stop_whose_agent_is_seen_being_reaped_has_exited() {
        use std::cell::RefCell;
        use std::collections::VecDeque;
        struct Runner(RefCell<VecDeque<&'static str>>);
        impl CommandRunner for Runner {
            fn execute(
                &self,
                request: CommandRequest<'_>,
            ) -> Result<super::super::CommandOutput, CommandError> {
                let stdout = if request.program == OsStr::new("/usr/bin/env") {
                    self.0.borrow_mut().pop_front().expect("unexpected probe")
                } else {
                    assert_eq!(request.program, OsStr::new("/bin/kill"));
                    ""
                };
                Ok(super::super::CommandOutput {
                    stdout: stdout.as_bytes().to_vec(),
                    stderr: vec![],
                })
            }
        }
        let expected = ProcessIncarnation::new(42, "ps-v1:Sun Sep 27 10:00:00 2026").unwrap();
        let runner = Runner(RefCell::new(
            [
                "Sun Sep 27 10:00:00 2026 S+\n",
                "Sun Sep 27 10:00:00 2026 R+\n",
                "Sun Sep 27 10:00:00 2026 X\n",
            ]
            .into(),
        ));
        request_runtime_stop(&runner, &expected, Instant::now() + Duration::from_secs(2))
            .and_then(RuntimeStop::wait)
            .unwrap();
        assert!(runner.0.borrow().is_empty());
    }
}

/// #7357: a stop's wait that reads past its own deadline has timed out; it has not met an
/// unverifiable process. The signal that may follow re-verifies the exact incarnation first.
#[cfg(test)]
mod late_read_tests {
    use super::*;
    use crate::process::{CommandOutput, CommandRequest};
    use std::{
        cell::{Cell, RefCell},
        collections::VecDeque,
        time::Duration,
    };

    /// Native reads in order; a `late` read starts before its deadline and ends after it.
    /// Records every signal request.
    struct Script {
        reads: RefCell<VecDeque<(bool, ProcessObservation)>>,
        kills: Cell<usize>,
    }
    impl Script {
        fn new(reads: impl IntoIterator<Item = (bool, ProcessObservation)>) -> Self {
            Self {
                reads: RefCell::new(reads.into_iter().collect()),
                kills: Cell::new(0),
            }
        }
    }
    impl CommandRunner for Script {
        fn process_observation(&self, _: u64, deadline: Instant) -> Option<ProcessObservation> {
            let (late, observation) = self
                .reads
                .borrow_mut()
                .pop_front()
                .expect("a scripted read");
            if late {
                std::thread::sleep(
                    deadline.saturating_duration_since(Instant::now()) + Duration::from_millis(2),
                );
            }
            Some(observation)
        }
        fn execute(&self, request: CommandRequest<'_>) -> Result<CommandOutput, CommandError> {
            assert_eq!(request.program, OsStr::new("/bin/kill"));
            self.kills.set(self.kills.get() + 1);
            Ok(CommandOutput {
                stdout: vec![],
                stderr: vec![],
            })
        }
    }

    fn key() -> ProcessIncarnation {
        ProcessIncarnation::new(42, "ps-v1:Sun Sep 27 10:00:00 2026").unwrap()
    }

    #[test]
    fn a_read_that_ends_past_the_wait_deadline_is_a_timeout() {
        let key = key();
        let runner = Script::new([
            (false, ProcessObservation::Live(key.clone())),
            (true, ProcessObservation::Live(key.clone())),
        ]);
        // The first read is in time and the process lives; the next one is still running when
        // the allowance ends.
        let deadline = Instant::now() + Duration::from_millis(30);
        assert!(matches!(
            wait_for_runtime_exit(&runner, &key, deadline),
            Err(StopRuntimeError::TimedOut)
        ));
        assert_eq!(runner.kills.get(), 0);
    }

    #[test]
    fn only_a_measured_late_read_is_a_timeout() {
        let key = key();
        let deadline = || Instant::now() + Duration::from_secs(5);
        // In time, these stay unverifiable and refuse as before, naming what was seen.
        for (observation, why) in [
            (
                ProcessObservation::Stopped(key.clone()),
                Unverifiable::Stopped,
            ),
            (ProcessObservation::Unknown, Unverifiable::Unreadable),
        ] {
            let runner = Script::new([(false, observation)]);
            match wait_for_runtime_exit(&runner, &key, deadline()) {
                Err(StopRuntimeError::Unverified(seen)) => assert_eq!(seen, why),
                other => panic!("{why:?}: {other:?}"),
            }
        }
        // An Unknown that is not late is not a timeout, even close to the deadline.
        let runner = Script::new([(false, ProcessObservation::Unknown)]);
        assert!(matches!(
            wait_for_runtime_exit(&runner, &key, Instant::now() + Duration::from_millis(200)),
            Err(StopRuntimeError::Unverified(Unverifiable::Unreadable))
        ));
        assert_eq!(
            StopRuntimeError::Unverified(Unverifiable::LateRead).to_string(),
            "The agent's process incarnation could not be verified (observation: late_read)"
        );
    }

    #[test]
    fn after_a_late_read_the_signal_re_verifies_the_exact_incarnation_or_sends_nothing() {
        let key = key();
        let reused = ProcessIncarnation::new(42, "ps-v1:Sun Sep 27 10:00:05 2026").unwrap();
        let fresh = || Instant::now() + Duration::from_secs(5);
        // The wait times out on a late read; the pid then belongs to another process.
        let runner = Script::new([
            (true, ProcessObservation::Live(key.clone())),
            (false, ProcessObservation::Live(reused)),
        ]);
        assert!(matches!(
            wait_for_runtime_exit(&runner, &key, Instant::now() + Duration::from_millis(5)),
            Err(StopRuntimeError::TimedOut)
        ));
        let stop = request_runtime_signal(&runner, &key, fresh(), StopSignal::Term)
            .map_err(|error| error.to_string())
            .unwrap();
        assert!(stop.expected.is_none(), "a changed incarnation has exited");
        assert_eq!(runner.kills.get(), 0, "no signal reaches another process");

        // The re-verification itself cannot verify: refuse, with no signal, for TERM and KILL.
        for signal in [StopSignal::Term, StopSignal::Kill] {
            for (late, observation, why) in [
                (
                    true,
                    ProcessObservation::Live(key.clone()),
                    Unverifiable::LateRead,
                ),
                (
                    false,
                    ProcessObservation::Stopped(key.clone()),
                    Unverifiable::Stopped,
                ),
                (false, ProcessObservation::Unknown, Unverifiable::Unreadable),
            ] {
                let runner = Script::new([(late, observation)]);
                let deadline = if late {
                    Instant::now() + Duration::from_millis(5)
                } else {
                    fresh()
                };
                match request_runtime_signal(&runner, &key, deadline, signal) {
                    Err(StopRuntimeError::Unverified(seen)) => assert_eq!(seen, why),
                    Err(other) => panic!("{why:?}: {other}"),
                    Ok(_) => panic!("{why:?}: a signal was requested"),
                }
                assert_eq!(runner.kills.get(), 0, "{why:?}");
            }
        }
        // The exact incarnation, verified in time, gets its one signal.
        let runner = Script::new([(false, ProcessObservation::Live(key.clone()))]);
        let stop = request_runtime_signal(&runner, &key, fresh(), StopSignal::Kill)
            .map_err(|error| error.to_string())
            .unwrap();
        assert_eq!(stop.expected.as_ref(), Some(&key));
        assert_eq!(runner.kills.get(), 1);
    }
}
