//! Native selected-process acquisition. Callers retain policy and ps fallback.

use super::{
    NativeText,
    ancestry::{ProcessLink, StartOrder},
    runtime::ProcessObservation,
};
use nix::{errno::Errno, sys::signal::kill, unistd::Pid};
use std::time::Instant;
use tmt_core::endpoint::ProcessIncarnation;

/// One native read of a process: start (whole seconds, and the subsecond
/// part), state and parent.
struct Info {
    seconds: u64,
    /// `None` when the platform's value is out of range; only the start order
    /// needs it, so `observe` does not depend on it.
    micros: Option<u32>,
    state: u8,
    parent: u64,
}

fn gone_if_esrch(pid: i32) -> Option<ProcessObservation> {
    (kill(Pid::from_raw(pid), None) == Err(Errno::ESRCH)).then_some(ProcessObservation::Gone)
}

pub(super) fn observe(pid: u64, deadline: Instant) -> Option<ProcessObservation> {
    if Instant::now() >= deadline {
        return Some(ProcessObservation::Unknown);
    }
    let raw = i32::try_from(pid).ok().filter(|pid| *pid > 0)?;
    let observation = match platform::info(raw) {
        Some(info) => observation(pid, info.seconds, info.state),
        // A gone pid (ESRCH) is conclusively not live; keep None on any other error
        // or unsupported state so callers still fall back to ps.
        None => gone_if_esrch(raw),
    };
    // A late read is never current evidence. No background work survives it.
    if Instant::now() >= deadline {
        Some(ProcessObservation::Unknown)
    } else {
        observation
    }
}

/// Observes a batch of PIDs natively. On Linux this reads `/proc/stat` `btime`
/// once for the batch instead of once per PID; macOS stays per-PID `process_record`.
pub(super) fn observe_batch(pids: &[u64], deadline: Instant) -> Option<Vec<ProcessObservation>> {
    if Instant::now() >= deadline {
        return Some(vec![ProcessObservation::Unknown; pids.len()]);
    }
    #[cfg(target_os = "linux")]
    {
        let clock = platform::LinuxClock::read()?;
        let observations: Option<Vec<_>> = pids
            .iter()
            .map(|&pid| {
                if Instant::now() >= deadline {
                    return Some(ProcessObservation::Unknown);
                }
                let raw = i32::try_from(pid).ok().filter(|pid| *pid > 0)?;
                match platform::info_with_clock(raw, clock) {
                    Some(info) => observation(pid, info.seconds, info.state),
                    None => gone_if_esrch(raw),
                }
            })
            .collect();
        if Instant::now() >= deadline {
            Some(vec![ProcessObservation::Unknown; pids.len()])
        } else {
            observations
        }
    }
    #[cfg(not(target_os = "linux"))]
    {
        pids.iter().map(|pid| observe(*pid, deadline)).collect()
    }
}

/// A process, its parent and its start order from the same native read, so
/// no other process can take the pid between them. `None` when the read is
/// unavailable or late.
pub(super) fn link(pid: u64, deadline: Instant) -> Option<ProcessLink> {
    if Instant::now() >= deadline {
        return None;
    }
    let raw = i32::try_from(pid).ok().filter(|pid| *pid > 0)?;
    let info = platform::info(raw)?;
    let observation = observation(pid, info.seconds, info.state)?;
    (Instant::now() < deadline).then_some(ProcessLink {
        observation,
        parent: info.parent,
        start: StartOrder::precise(info.seconds, info.micros?),
    })
}

/// The command name as `ps -o comm=` prints it: Linux `/proc/<pid>/comm`, macOS
/// `argv[0]` (#7366). A read past `deadline` is unreadable.
pub(super) fn name(pid: u64, deadline: Instant) -> Option<NativeText<String>> {
    #[cfg(target_os = "linux")]
    {
        Some(within(deadline, || {
            let raw = i32::try_from(pid).ok().filter(|pid| *pid > 0)?;
            tmt_sys::process_name(raw).map(NativeText::Read)
        }))
    }
    #[cfg(target_os = "macos")]
    {
        Some(match argv(pid, deadline)? {
            NativeText::Read(argv) => NativeText::Read(argv.into_iter().next()?),
            NativeText::Denied => NativeText::Denied,
            NativeText::Unreadable => NativeText::Unreadable,
        })
    }
    #[cfg(not(any(target_os = "linux", target_os = "macos")))]
    {
        let _ = (pid, deadline);
        None
    }
}

/// The argument vector `ps -o args=` joins (macOS `KERN_PROCARGS2`, Linux
/// `/proc/<pid>/cmdline`). A read past `deadline` is unreadable.
pub(super) fn argv(pid: u64, deadline: Instant) -> Option<NativeText<Vec<String>>> {
    #[cfg(any(target_os = "linux", target_os = "macos"))]
    {
        Some(within(deadline, || {
            let raw = i32::try_from(pid).ok().filter(|pid| *pid > 0)?;
            Some(match tmt_sys::process_argv(raw) {
                Ok(argv) => NativeText::Read(argv),
                Err(tmt_sys::ArgsError::Denied) => NativeText::Denied,
                Err(_) => NativeText::Unreadable,
            })
        }))
    }
    #[cfg(not(any(target_os = "linux", target_os = "macos")))]
    {
        let _ = (pid, deadline);
        None
    }
}

#[cfg(any(target_os = "linux", target_os = "macos"))]
fn within<T>(deadline: Instant, read: impl FnOnce() -> Option<NativeText<T>>) -> NativeText<T> {
    if Instant::now() >= deadline {
        return NativeText::Unreadable;
    }
    let text = read().unwrap_or(NativeText::Unreadable);
    if Instant::now() >= deadline {
        return NativeText::Unreadable;
    }
    text
}

pub(super) fn parent(pid: u64, deadline: Instant) -> Option<u64> {
    if Instant::now() >= deadline {
        return None;
    }
    let pid = i32::try_from(pid).ok().filter(|pid| *pid > 0)?;
    let parent = platform::parent(pid)?;
    (Instant::now() < deadline && parent > 0 && parent <= i32::MAX as u64).then_some(parent)
}

fn observation(pid: u64, seconds: u64, state: u8) -> Option<ProcessObservation> {
    let date = time::OffsetDateTime::from_unix_timestamp(i64::try_from(seconds).ok()?).ok()?;
    if !(1000..=9999).contains(&date.year()) {
        return None;
    }
    let weekday = ["Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"]
        [date.weekday().number_days_from_monday() as usize];
    let month = [
        "Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec",
    ][date.month() as usize - 1];
    // ps's whitespace is normalized by the existing parser: days have no padding.
    let token = format!(
        "ps-v1:{weekday} {month} {} {:02}:{:02}:{:02} {}",
        date.day(),
        date.hour(),
        date.minute(),
        date.second(),
        date.year()
    );
    let incarnation = ProcessIncarnation::new(pid, &token).ok()?;
    Some(match state {
        b'Z' => ProcessObservation::UnreapedZombie(incarnation),
        b'T' | b't' => ProcessObservation::Stopped(incarnation),
        b'R' | b'S' | b'I' | b'D' | b'U' => ProcessObservation::Live(incarnation),
        // Reaped: the parent is collecting it, so it has ended. A stop's wait
        // sees this state when the pane shell reaps the agent it just TERMed.
        b'X' | b'x' => ProcessObservation::Gone,
        _ => ProcessObservation::Unknown,
    })
}

#[cfg(target_os = "macos")]
mod platform {

    // One owner for macOS links: the kernel record ps reads (`sysctl KERN_PROC_PID`), which
    // the kernel answers for every user's process. `proc_pidinfo` refuses root's processes
    // and PID 1 to a caller that is not root (#7372).
    pub(super) fn parent(pid: i32) -> Option<u64> {
        u64::try_from(tmt_sys::process_record(pid).ok()?.parent).ok()
    }

    pub(super) fn info(pid: i32) -> Option<super::Info> {
        // A gone or unreadable record is no link; `observe` asks the kernel (ESRCH) whether the
        // process is gone, so an unreadable record is never taken for a gone one.
        let record = tmt_sys::process_record(pid).ok()?;
        if record.start_seconds <= 0 {
            return None;
        }
        // Darwin sys/proc.h states, from the same record ps reads for stat and lstart. The
        // token keeps whole seconds, as ps does; only the ancestry start order uses the
        // microseconds.
        let state = match record.status {
            1 => return None, // SIDL: defer process creation to ps
            2 => b'R',        // SRUN
            3 => b'S',        // SSLEEP
            4 => b'T',        // SSTOP
            5 => b'Z',        // SZOMB
            _ => return None,
        };
        Some(super::Info {
            seconds: u64::try_from(record.start_seconds).ok()?,
            micros: u32::try_from(record.start_micros)
                .ok()
                .filter(|micros| *micros < 1_000_000),
            state,
            parent: u64::try_from(record.parent).ok()?,
        })
    }
}

#[cfg(target_os = "linux")]
mod platform {
    use nix::unistd::{SysconfVar, sysconf};
    use std::path::Path;

    #[derive(Clone, Copy)]
    pub(super) struct LinuxClock {
        hz: u64,
        boot: u64,
    }

    impl LinuxClock {
        pub(super) fn read() -> Option<Self> {
            let hz = u64::try_from(sysconf(SysconfVar::CLK_TCK).ok()??)
                .ok()
                .filter(|hz| *hz > 0)?;
            // Re-read boot time, as ps does, rather than caching across clock changes.
            let bytes =
                crate::bounded_file::read_no_follow(Path::new("/proc/stat"), 1024 * 1024).ok()?;
            let boot = std::str::from_utf8(&bytes)
                .ok()?
                .lines()
                .find_map(|line| line.strip_prefix("btime "))?
                .trim()
                .parse::<u64>()
                .ok()?;
            Some(Self { hz, boot })
        }
    }

    fn stat(pid: i32) -> Option<(u8, u64, u64)> {
        let bytes =
            crate::bounded_file::read_no_follow(Path::new(&format!("/proc/{pid}/stat")), 8192)
                .ok()?;
        parse_stat(pid, &bytes)
    }

    pub(super) fn parent(pid: i32) -> Option<u64> {
        stat(pid).map(|(_, _, parent)| parent)
    }

    pub(super) fn info(pid: i32) -> Option<super::Info> {
        let (state, ticks, parent) = stat(pid)?;
        let clock = LinuxClock::read()?;
        info_from_stat(state, ticks, parent, clock)
    }

    pub(super) fn info_with_clock(pid: i32, clock: LinuxClock) -> Option<super::Info> {
        let (state, ticks, parent) = stat(pid)?;
        info_from_stat(state, ticks, parent, clock)
    }

    fn info_from_stat(
        state: u8,
        ticks: u64,
        parent: u64,
        clock: LinuxClock,
    ) -> Option<super::Info> {
        Some(super::Info {
            seconds: clock.boot.checked_add(ticks / clock.hz)?,
            // btime has whole seconds; the subsecond part comes from the ticks.
            micros: u32::try_from(ticks % clock.hz * 1_000_000 / clock.hz).ok(),
            state,
            parent,
        })
    }

    pub(super) fn parse_stat(pid: i32, bytes: &[u8]) -> Option<(u8, u64, u64)> {
        // comm can contain spaces, newlines and parentheses. The final ')' is
        // its delimiter; the numeric suffix cannot contain one.
        let open = bytes.iter().position(|b| *b == b'(')?;
        let close = bytes.iter().rposition(|b| *b == b')')?;
        if open >= close
            || std::str::from_utf8(&bytes[..open])
                .ok()?
                .trim()
                .parse::<i32>()
                .ok()?
                != pid
        {
            return None;
        }
        let mut fields = bytes
            .get(close + 1..)?
            .split(|b| b.is_ascii_whitespace())
            .filter(|f| !f.is_empty());
        let state = fields.next()?;
        if state.len() != 1 {
            return None;
        }
        // Suffix begins at field 3 (state); starttime is field 22.
        let parent = std::str::from_utf8(fields.next()?).ok()?.parse().ok()?;
        let ticks = std::str::from_utf8(fields.nth(17)?).ok()?.parse().ok()?;
        Some((state[0], ticks, parent))
    }
}

#[cfg(not(any(target_os = "macos", target_os = "linux")))]
mod platform {
    pub(super) fn parent(_: i32) -> Option<u64> {
        None
    }
    pub(super) fn info(_: i32) -> Option<super::Info> {
        None
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::process::{
        CommandError, CommandOutput, CommandRequest, CommandRunner, UnixCommandRunner,
        runtime::observe_start,
    };
    use std::time::Duration;

    #[test]
    fn a_native_link_is_the_observation_and_parent_of_one_read() {
        let pid = u64::from(std::process::id());
        let deadline = Instant::now() + Duration::from_secs(5);
        let link = link(pid, deadline).expect("native link");
        assert_eq!(Some(link.observation), observe(pid, deadline));
        assert_eq!(link.parent, nix::unistd::getppid().as_raw() as u64);
        assert_eq!(
            super::link(pid, Instant::now()),
            None,
            "a late read is no link"
        );
        // The subsecond start reaches the order, not only whole seconds.
        let info = platform::info(pid as i32).unwrap();
        assert_eq!(
            link.start,
            StartOrder::precise(info.seconds, info.micros.unwrap())
        );
    }

    #[test]
    fn stopped_and_exited_owned_children_keep_batch_parity() {
        use crate::process::runtime::observe_starts;
        use nix::{
            sys::{
                signal::{Signal, kill},
                wait::{WaitPidFlag, WaitStatus, waitpid},
            },
            unistd::Pid,
        };
        // Keep the real-ps oracle and all state parity in the existing pinned
        // environment case, including the single-process native-first path.
        struct Ps;
        impl CommandRunner for Ps {
            fn execute(&self, request: CommandRequest<'_>) -> Result<CommandOutput, CommandError> {
                UnixCommandRunner.execute(request)
            }
        }
        let pid = u64::from(std::process::id());
        let deadline = Instant::now() + Duration::from_secs(5);
        let ProcessObservation::Live(native) = observe(pid, deadline).expect("native acquisition")
        else {
            panic!("test process is live");
        };
        assert_eq!(
            Some(native.start_identity()),
            observe_start(&Ps, pid, deadline).unwrap().as_deref()
        );
        assert_eq!(
            parent(pid, deadline),
            Some(nix::unistd::getppid().as_raw() as u64)
        );
        struct Child(std::process::Child);
        impl Drop for Child {
            fn drop(&mut self) {
                let _ = self.0.kill();
                let _ = self.0.wait();
            }
        }
        let mut child = Child(
            std::process::Command::new("/bin/sleep")
                .arg("60")
                .spawn()
                .unwrap(),
        );
        let pid = u64::from(child.0.id());
        let raw = Pid::from_raw(child.0.id() as i32);
        kill(raw, Signal::SIGSTOP).unwrap();
        assert!(matches!(
            waitpid(raw, Some(WaitPidFlag::WUNTRACED)).unwrap(),
            WaitStatus::Stopped(_, Signal::SIGSTOP)
        ));
        let deadline = Instant::now() + Duration::from_secs(5);
        let native = observe_starts(&UnixCommandRunner, &[pid], deadline).unwrap();
        assert_eq!(
            native.len(),
            1,
            "stopped process still has a start identity"
        );
        assert_eq!(native, observe_starts(&Ps, &[pid], deadline).unwrap());
        child.0.kill().unwrap();
        child.0.wait().unwrap();
        let current_pid = u64::from(std::process::id());
        assert_eq!(observe(pid, deadline), Some(ProcessObservation::Gone));
        let batch = observe_batch(&[current_pid, pid], deadline).expect("native batch without ps");
        assert!(matches!(
            batch.as_slice(),
            [ProcessObservation::Live(_), ProcessObservation::Gone]
        ));
        let mixed = observe_starts(&UnixCommandRunner, &[current_pid, pid], deadline).unwrap();
        assert_eq!(mixed.len(), 1);
        assert!(mixed.contains_key(&current_pid));
        assert!(!mixed.contains_key(&pid));
        assert!(
            observe_starts(&UnixCommandRunner, &[pid], deadline)
                .unwrap()
                .is_empty()
        );
    }

    #[test]
    fn utc_tokens_and_states_preserve_the_ps_contract() {
        // 2000-01-01 00:00:00 UTC: single-digit day, leap-century year.
        let live = observation(42, 946684800, b'S').unwrap();
        let ProcessObservation::Live(key) = live else {
            panic!("live")
        };
        assert_eq!(key.start_identity(), "ps-v1:Sat Jan 1 00:00:00 2000");
        assert_eq!(
            observation(42, 946684800, b'T'),
            Some(ProcessObservation::Stopped(key.clone()))
        );
        assert_eq!(
            observation(42, 946684800, b'Z'),
            Some(ProcessObservation::UnreapedZombie(key))
        );
        for reaped in *b"Xx" {
            assert_eq!(
                observation(42, 946684800, reaped),
                Some(ProcessObservation::Gone),
                "a process being reaped has ended"
            );
        }
        assert_eq!(
            observation(42, 946684800, b'?'),
            Some(ProcessObservation::Unknown)
        );
        assert_eq!(observation(42, u64::MAX, b'S'), None);
        assert_eq!(parent(42, Instant::now()), None);
        assert_eq!(
            observe(42, Instant::now()),
            Some(ProcessObservation::Unknown)
        );
    }

    #[cfg(target_os = "linux")]
    #[test]
    fn proc_stat_parses_comm_delimiters_and_rejects_incomplete_evidence() {
        let stat = b"42 (odd ) name\n(x)) S 7 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 12345 0";
        assert_eq!(platform::parse_stat(42, stat), Some((b'S', 12345, 7)));
        assert_eq!(platform::parse_stat(43, stat), None);
        assert_eq!(platform::parse_stat(42, b"42 (comm) S 7"), None);
    }

    /// #7372: a root-owned ancestor (such as `/usr/bin/login` under Terminal.app or iTerm2
    /// without tmux) and PID 1 have native links for a caller that is not root, as ps reads
    /// them, so a verified native chain through them does not fail closed.
    #[cfg(target_os = "macos")]
    #[test]
    fn a_root_owned_process_and_pid_one_have_native_links() {
        let output = std::process::Command::new("ps")
            .args(["-A", "-o", "pid=,uid=,ppid="])
            .output()
            .unwrap();
        let text = String::from_utf8(output.stdout).unwrap();
        let deadline = Instant::now() + std::time::Duration::from_secs(5);
        let (root, parent) = text
            .lines()
            .filter_map(|line| {
                let mut fields = line.split_whitespace();
                let pid = fields.next()?.parse::<u64>().ok()?;
                let uid = fields.next()?;
                let parent = fields.next()?.parse::<u64>().ok()?;
                (pid > 1 && uid == "0").then_some((pid, parent))
            })
            .next()
            .expect("a root process");
        let root_link = link(root, deadline).expect("a root-owned process has a native link");
        assert_eq!(root_link.parent, parent);
        assert!(matches!(root_link.observation, ProcessObservation::Live(_)));
        assert_eq!(
            link(1, deadline).expect("PID 1 has a native link").parent,
            0
        );
    }
}
