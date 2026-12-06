//! Bounded Unix child ownership shared by tmux and caller ancestry discovery.
//! The communication primitive multiplexes pipes; this boundary owns deadlines,
//! per-stream limits, failure classification, and explicit termination/reaping.

pub mod ancestry;
pub mod detached;
pub mod handoff;
pub mod interactive;
mod process_info;
pub mod ps;
pub mod runtime;

use nix::{
    errno::Errno,
    sys::signal::{Signal, killpg},
    unistd::Pid,
};
use std::{
    ffi::{OsStr, OsString},
    fmt,
    io::{self, Write},
    time::{Duration, Instant},
};
use subprocess::{Exec, ExecExt, Job, JobExt, Redirection};

pub(crate) const CLEANUP_TIMEOUT: Duration = Duration::from_secs(1);
// subprocess's resumable communicator cannot wait on our notification socket.
// Only cancellable calls use bounded blocking slices; no reader/signal thread
// can outlive the child owner, and every slice retains the original deadline.
const INTERRUPT_SLICE: Duration = Duration::from_millis(50);

pub struct CommandRequest<'a> {
    pub program: &'a OsStr,
    pub args: &'a [OsString],
    pub input: &'a [u8],
    pub deadline: Instant,
    pub max_output_bytes: usize,
}

#[derive(Debug)]
pub struct CommandOutput {
    pub stdout: Vec<u8>,
    pub stderr: Vec<u8>,
}

/// A shell command's bounded observation, including a terminated partial result.
#[derive(Debug, PartialEq, Eq)]
pub(crate) struct ShellOutput {
    pub stdout: Vec<u8>,
    pub stderr: Vec<u8>,
    pub exit_code: Option<i32>,
    pub signal: Option<i32>,
    pub timed_out: bool,
    pub truncated: bool,
    pub cancelled: bool,
}

#[derive(Clone, Copy)]
pub(crate) enum ShellStream {
    Stdout,
    Stderr,
}

pub(crate) type ShellObserver<'a> =
    dyn FnMut(ShellStream, &[u8], Instant, &dyn Fn() -> bool) -> io::Result<()> + 'a;

#[derive(Default)]
pub(crate) struct ShellControl<'a, 'b> {
    pub interrupt: Option<&'a crate::interrupt::Interrupt>,
    pub lifeline: Option<std::os::fd::BorrowedFd<'a>>,
    pub output: Option<&'a mut ShellObserver<'b>>,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum CommandFailure {
    Spawn,
    Timeout,
    OutputLimit,
    Io,
    Exit {
        code: Option<u32>,
        signal: Option<i32>,
    },
}

#[derive(Debug)]
pub struct CommandError {
    pub kind: CommandFailure,
    pub cleanup_error: Option<io::Error>,
    /// Bounded output only for a fully observed nonzero exit. Never formatted
    /// implicitly; callers must validate a protocol before exposing it.
    pub output: Option<CommandOutput>,
    cause: Option<io::Error>,
}

impl CommandError {
    pub(crate) fn new(kind: CommandFailure) -> Self {
        Self {
            kind,
            cleanup_error: None,
            output: None,
            cause: None,
        }
    }

    fn io(kind: CommandFailure, cause: io::Error) -> Self {
        Self {
            cause: Some(cause),
            ..Self::new(kind)
        }
    }

    pub fn raw_os_error(&self) -> Option<i32> {
        self.cause.as_ref().and_then(io::Error::raw_os_error)
    }

    pub fn cleanup_failed(&self) -> bool {
        self.cleanup_error.is_some()
    }
}

impl fmt::Display for CommandError {
    fn fmt(&self, output: &mut fmt::Formatter<'_>) -> fmt::Result {
        // Neither argv nor subprocess output belongs in public adapter errors.
        write!(output, "External command failed: {:?}", self.kind)?;
        if self.cleanup_failed() {
            write!(output, " (cleanup failed)")?;
        }
        Ok(())
    }
}

impl std::error::Error for CommandError {
    fn source(&self) -> Option<&(dyn std::error::Error + 'static)> {
        self.cause.as_ref().map(|cause| cause as _)
    }
}

/// A native read of one process's text. Only `Read` carries text; a `Denied` process
/// (another user's, readable only by setuid `ps`) and an `Unreadable` one are never
/// completed with a ps read (#7366).
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum NativeText<T> {
    Read(T),
    Denied,
    Unreadable,
}

pub trait CommandRunner {
    /// Native process evidence, when this runner owns real local effects.
    /// Scripted runners retain the ps protocol unless they supply this evidence.
    fn process_observation(
        &self,
        _pid: u64,
        _deadline: Instant,
    ) -> Option<runtime::ProcessObservation> {
        None
    }

    /// Batched native observations for a set of PIDs, or None to fall back to `ps`.
    fn process_observations(
        &self,
        pids: &[u64],
        deadline: Instant,
    ) -> Option<Vec<runtime::ProcessObservation>> {
        pids.iter()
            .map(|pid| self.process_observation(*pid, deadline))
            .collect()
    }

    /// A native parent PID, or None to retain the bounded ps fallback.
    fn process_parent(&self, _pid: u64, _deadline: Instant) -> Option<u64> {
        None
    }

    /// A process with its parent and start order from one native read, or
    /// None to retain the bounded ps fallback.
    fn process_link(&self, _pid: u64, _deadline: Instant) -> Option<ancestry::ProcessLink> {
        None
    }

    /// The process's command name exactly as `ps -o comm=` prints it (Linux
    /// `/proc/<pid>/comm`, macOS `argv[0]`), or None to retain the ps read (#7362, #7366).
    fn process_name(&self, _pid: u64, _deadline: Instant) -> Option<NativeText<String>> {
        None
    }

    /// The process's argument vector, which `ps -o args=` joins with spaces, or None to
    /// retain the ps read (#7366).
    fn process_argv(&self, _pid: u64, _deadline: Instant) -> Option<NativeText<Vec<String>>> {
        None
    }

    fn execute(&self, request: CommandRequest<'_>) -> Result<CommandOutput, CommandError>;

    /// One program that never forks, such as `ps`. The Unix runner keeps it in
    /// the caller's process group, so a supervisor that kills that group also
    /// ends it (#3834); its own failure cleanup signals only its pid.
    fn execute_leaf(&self, request: CommandRequest<'_>) -> Result<CommandOutput, CommandError> {
        self.execute(request)
    }

    /// Observe bounded stderr chunks without changing stdout, deadlines or child ownership.
    /// Scripted runners may return their captured observation at completion; the Unix runner
    /// invokes the observer as pipe bytes arrive. Observers grant no execution authority.
    fn execute_observed(
        &self,
        request: CommandRequest<'_>,
        stderr_limit: usize,
        observer: &mut dyn FnMut(&[u8]),
    ) -> Result<CommandOutput, CommandError> {
        let output = self.execute(request)?;
        if output.stderr.len() > stderr_limit {
            return Err(CommandError::new(CommandFailure::OutputLimit));
        }
        observer(&output.stderr);
        Ok(output)
    }

    /// Forward invocation SIGINT to the owned group and keep collecting its
    /// checkpoint report. A repeat shortens the wait to cleanup, never replay.
    /// Scripted runners may settle synchronously through their existing port.
    fn execute_cancellable(
        &self,
        request: CommandRequest<'_>,
        stderr_limit: usize,
        observer: &mut dyn FnMut(&[u8]),
        _interrupt: &crate::interrupt::Interrupt,
    ) -> Result<CommandOutput, CommandError> {
        self.execute_observed(request, stderr_limit, observer)
    }

    /// Child-only overrides. Runners without this capability refuse before any spawn.
    fn execute_with_environment(
        &self,
        request: CommandRequest<'_>,
        environment: &[(OsString, OsString)],
    ) -> Result<CommandOutput, CommandError> {
        if environment.is_empty() {
            self.execute(request)
        } else {
            Err(CommandError::io(
                CommandFailure::Spawn,
                io::Error::new(
                    io::ErrorKind::Unsupported,
                    "Child environment overrides unsupported",
                ),
            ))
        }
    }
}

/// A borrowed runner, so a short-lived caller (one external host driver per
/// binding session) runs through its handle's runner.
impl<R: CommandRunner + ?Sized> CommandRunner for &R {
    fn execute_cancellable(
        &self,
        request: CommandRequest<'_>,
        stderr_limit: usize,
        observer: &mut dyn FnMut(&[u8]),
        interrupt: &crate::interrupt::Interrupt,
    ) -> Result<CommandOutput, CommandError> {
        (**self).execute_cancellable(request, stderr_limit, observer, interrupt)
    }
    fn execute_observed(
        &self,
        request: CommandRequest<'_>,
        stderr_limit: usize,
        observer: &mut dyn FnMut(&[u8]),
    ) -> Result<CommandOutput, CommandError> {
        (**self).execute_observed(request, stderr_limit, observer)
    }
    fn process_parent(&self, pid: u64, deadline: Instant) -> Option<u64> {
        (**self).process_parent(pid, deadline)
    }

    fn process_link(&self, pid: u64, deadline: Instant) -> Option<ancestry::ProcessLink> {
        (**self).process_link(pid, deadline)
    }

    fn process_name(&self, pid: u64, deadline: Instant) -> Option<NativeText<String>> {
        (**self).process_name(pid, deadline)
    }

    fn process_argv(&self, pid: u64, deadline: Instant) -> Option<NativeText<Vec<String>>> {
        (**self).process_argv(pid, deadline)
    }

    fn process_observation(
        &self,
        pid: u64,
        deadline: Instant,
    ) -> Option<runtime::ProcessObservation> {
        (**self).process_observation(pid, deadline)
    }

    fn process_observations(
        &self,
        pids: &[u64],
        deadline: Instant,
    ) -> Option<Vec<runtime::ProcessObservation>> {
        (**self).process_observations(pids, deadline)
    }

    fn execute(&self, request: CommandRequest<'_>) -> Result<CommandOutput, CommandError> {
        (**self).execute(request)
    }

    fn execute_leaf(&self, request: CommandRequest<'_>) -> Result<CommandOutput, CommandError> {
        (**self).execute_leaf(request)
    }

    fn execute_with_environment(
        &self,
        request: CommandRequest<'_>,
        environment: &[(OsString, OsString)],
    ) -> Result<CommandOutput, CommandError> {
        (**self).execute_with_environment(request, environment)
    }
}

#[derive(Debug, Clone, Copy, Default)]
pub struct UnixCommandRunner;

/// Probes inside an already supervised worker must remain in its process group.
/// The worker must propagate failure to its supervisor, which owns group cleanup.
#[derive(Debug, Clone, Copy, Default)]
pub struct SupervisedProbeRunner;

impl SupervisedProbeRunner {
    /// Abort the worker and all probes before its leader can be reaped. A
    /// post-exit group signal is deliberately not used: its numeric ID may
    /// already be reusable. Never signal an inherited shell/process group.
    pub fn abort_worker_group() -> io::Result<()> {
        let own_pid = nix::unistd::getpid();
        if nix::unistd::getpgrp() != own_pid {
            return Err(io::Error::other("Worker does not own its process group"));
        }
        killpg(own_pid, Signal::SIGKILL).map_err(io::Error::from)
    }
}

/// Whether one native read finds `pid` stopped by job control (state T). A
/// failed, late or unavailable read is not a stop.
pub(crate) fn job_stopped(pid: u64, deadline: Instant) -> bool {
    matches!(
        process_info::observe(pid, deadline),
        Some(runtime::ProcessObservation::Stopped(_))
    )
}

impl CommandRunner for SupervisedProbeRunner {
    fn process_parent(&self, pid: u64, deadline: Instant) -> Option<u64> {
        process_info::parent(pid, deadline)
    }

    fn process_link(&self, pid: u64, deadline: Instant) -> Option<ancestry::ProcessLink> {
        process_info::link(pid, deadline)
    }

    fn process_name(&self, pid: u64, deadline: Instant) -> Option<NativeText<String>> {
        process_info::name(pid, deadline)
    }

    fn process_argv(&self, pid: u64, deadline: Instant) -> Option<NativeText<Vec<String>>> {
        process_info::argv(pid, deadline)
    }

    fn process_observation(
        &self,
        pid: u64,
        deadline: Instant,
    ) -> Option<runtime::ProcessObservation> {
        process_info::observe(pid, deadline)
    }

    fn process_observations(
        &self,
        pids: &[u64],
        deadline: Instant,
    ) -> Option<Vec<runtime::ProcessObservation>> {
        process_info::observe_batch(pids, deadline)
    }

    fn execute(&self, request: CommandRequest<'_>) -> Result<CommandOutput, CommandError> {
        let result = start_command(request, false)?.wait();
        if result.as_ref().is_err_and(|error| {
            error.cleanup_failed()
                || matches!(
                    error.kind,
                    CommandFailure::Timeout | CommandFailure::OutputLimit | CommandFailure::Io
                )
        }) {
            // Observation adapters may map unavailable evidence to None. A
            // failed bounded probe is not absence: abort while the worker owns
            // its group so that such mapping cannot leave descendants alive.
            let _ = Self::abort_worker_group();
        }
        result
    }
}

impl CommandRunner for UnixCommandRunner {
    fn execute_cancellable(
        &self,
        request: CommandRequest<'_>,
        stderr_limit: usize,
        observer: &mut dyn FnMut(&[u8]),
        interrupt: &crate::interrupt::Interrupt,
    ) -> Result<CommandOutput, CommandError> {
        if interrupt.is_interrupted() {
            return Err(CommandError::new(CommandFailure::Timeout));
        }
        self.start(request)?
            .wait_with_interrupt(stderr_limit, observer, Some(interrupt))
    }
    fn execute_observed(
        &self,
        request: CommandRequest<'_>,
        stderr_limit: usize,
        observer: &mut dyn FnMut(&[u8]),
    ) -> Result<CommandOutput, CommandError> {
        self.start(request)?.wait_observed(stderr_limit, observer)
    }
    fn process_parent(&self, pid: u64, deadline: Instant) -> Option<u64> {
        process_info::parent(pid, deadline)
    }

    fn process_link(&self, pid: u64, deadline: Instant) -> Option<ancestry::ProcessLink> {
        process_info::link(pid, deadline)
    }

    fn process_name(&self, pid: u64, deadline: Instant) -> Option<NativeText<String>> {
        process_info::name(pid, deadline)
    }

    fn process_argv(&self, pid: u64, deadline: Instant) -> Option<NativeText<Vec<String>>> {
        process_info::argv(pid, deadline)
    }

    fn process_observation(
        &self,
        pid: u64,
        deadline: Instant,
    ) -> Option<runtime::ProcessObservation> {
        process_info::observe(pid, deadline)
    }

    fn process_observations(
        &self,
        pids: &[u64],
        deadline: Instant,
    ) -> Option<Vec<runtime::ProcessObservation>> {
        process_info::observe_batch(pids, deadline)
    }

    fn execute(&self, request: CommandRequest<'_>) -> Result<CommandOutput, CommandError> {
        self.start(request)?.wait()
    }

    fn execute_leaf(&self, request: CommandRequest<'_>) -> Result<CommandOutput, CommandError> {
        start_command(request, false)?.wait()
    }

    fn execute_with_environment(
        &self,
        request: CommandRequest<'_>,
        environment: &[(OsString, OsString)],
    ) -> Result<CommandOutput, CommandError> {
        start_command_with_environment(request, true, environment)?.wait()
    }
}

impl UnixCommandRunner {
    /// Run a command in an already-verified directory, owning its process group.
    #[cfg(test)]
    pub(crate) fn run_shell_in(
        &self,
        command: &str,
        directory: &std::path::Path,
        timeout: Duration,
        limit: usize,
    ) -> Result<ShellOutput, CommandError> {
        self.run_shell_in_interrupt(command, directory, timeout, limit, ShellControl::default())
    }

    pub(crate) fn run_shell_in_interrupt(
        &self,
        command: &str,
        directory: &std::path::Path,
        timeout: Duration,
        limit: usize,
        control: ShellControl<'_, '_>,
    ) -> Result<ShellOutput, CommandError> {
        let ShellControl {
            interrupt,
            lifeline,
            output,
        } = control;
        let is_cancelled = || {
            interrupt.is_some_and(crate::interrupt::Interrupt::is_interrupted)
                || lifeline.is_some_and(|fd| {
                    let mut fds = [nix::poll::PollFd::new(fd, nix::poll::PollFlags::POLLIN)];
                    match nix::poll::poll(&mut fds, 0u8) {
                        Ok(_) => fds[0].revents().is_some_and(|flags| {
                            use std::os::fd::AsRawFd;
                            flags.intersects(
                                nix::poll::PollFlags::POLLHUP
                                    | nix::poll::PollFlags::POLLERR
                                    | nix::poll::PollFlags::POLLNVAL,
                            ) || (flags.contains(nix::poll::PollFlags::POLLIN)
                                && matches!(
                                    nix::sys::socket::recv(
                                        fd.as_raw_fd(),
                                        &mut [0u8; 1],
                                        nix::sys::socket::MsgFlags::MSG_PEEK
                                            | nix::sys::socket::MsgFlags::MSG_DONTWAIT
                                    ),
                                    Ok(0)
                                ))
                        }),
                        Err(_) => true,
                    }
                })
        };
        if is_cancelled() {
            return Ok(ShellOutput {
                stdout: Vec::new(),
                stderr: Vec::new(),
                exit_code: None,
                signal: None,
                timed_out: false,
                truncated: false,
                cancelled: true,
            });
        }
        let shell = std::env::var_os("SHELL")
            .filter(|value| std::path::Path::new(value).is_absolute())
            .unwrap_or_else(|| "/bin/sh".into());
        let deadline = Instant::now() + timeout;
        let job = Exec::cmd(shell)
            .arg("-c")
            .arg(command)
            .cwd(directory)
            .env_remove("TMUX")
            .env_remove("TMUX_PANE")
            .stdin(Redirection::Null)
            .stdout(Redirection::Pipe)
            .stderr(Redirection::Pipe)
            .setpgid()
            .start()
            .map_err(|cause| CommandError::io(CommandFailure::Spawn, cause))?;
        let mut child = RunningCommand {
            job,
            finished: false,
            deadline,
            max_output_bytes: limit,
            owns_group: true,
        };
        let remaining_bytes = std::cell::Cell::new(limit);
        let truncated = std::cell::Cell::new(false);
        let output = output.map(std::cell::RefCell::new);
        let observe = |stream, bytes: &[u8]| {
            (output.as_ref().expect("observed output").borrow_mut())(
                stream,
                bytes,
                deadline,
                &is_cancelled,
            )
        };
        let sink = output.as_ref().map(|_| &observe as &ShellSink<'_>);
        let mut stdout = ShellCapture {
            bytes: Vec::new(),
            remaining: &remaining_bytes,
            truncated: &truncated,
            stream: ShellStream::Stdout,
            observe: sink,
        };
        let mut stderr = ShellCapture {
            bytes: Vec::new(),
            remaining: &remaining_bytes,
            truncated: &truncated,
            stream: ShellStream::Stderr,
            observe: sink,
        };
        let read = {
            let mut communication = child
                .job
                .communicate()
                .map_err(|cause| CommandError::io(CommandFailure::Io, cause))?;
            loop {
                if is_cancelled() {
                    break Err(io::Error::new(
                        io::ErrorKind::Interrupted,
                        "Shell cancelled",
                    ));
                }
                let left = deadline.saturating_duration_since(Instant::now());
                if left.is_zero() {
                    break Err(io::Error::new(io::ErrorKind::TimedOut, "Shell deadline"));
                }
                communication = communication.limit_time(left.min(INTERRUPT_SLICE));
                match communication.read_to(&mut stdout, &mut stderr) {
                    Err(error) if error.kind() == io::ErrorKind::TimedOut => continue,
                    result => break result,
                }
            }
        };
        let cancelled = is_cancelled();
        let mut timed_out = false;
        if let Err(error) = read {
            if !cancelled && !truncated.get() && error.kind() != io::ErrorKind::TimedOut {
                let mut failure = CommandError::io(CommandFailure::Io, error);
                failure.cleanup_error = child.cleanup().err();
                return Err(failure);
            }
            timed_out = !cancelled && !truncated.get();
        }
        let status = if cancelled || timed_out || truncated.get() {
            None
        } else {
            loop {
                if is_cancelled() {
                    break None;
                }
                let Ok(left) = remaining(deadline) else {
                    break None;
                };
                if let Some(status) = child
                    .job
                    .wait_timeout(left.min(INTERRUPT_SLICE))
                    .map_err(|cause| CommandError::io(CommandFailure::Io, cause))?
                {
                    break Some(status);
                }
            }
        };
        let cancelled = cancelled || (status.is_none() && is_cancelled());
        if status.is_none() && !truncated.get() && !cancelled {
            timed_out = true;
        }
        if status.is_some() {
            child.finished = true;
        } else {
            child
                .cleanup()
                .map_err(|cause| CommandError::io(CommandFailure::Io, cause))?;
        }
        Ok(ShellOutput {
            stdout: stdout.bytes,
            stderr: stderr.bytes,
            exit_code: status
                .and_then(|value| value.code())
                .and_then(|value| i32::try_from(value).ok()),
            signal: status.and_then(|value| value.signal()),
            timed_out,
            truncated: truncated.get(),
            cancelled,
        })
    }
    /// Spawn under a caller's short-lived ownership guard, then wait outside it.
    pub fn start(&self, request: CommandRequest<'_>) -> Result<RunningCommand, CommandError> {
        start_command(request, true)
    }

    /// The same owned, bounded run with the child started in `directory`.
    pub fn execute_in(
        &self,
        request: CommandRequest<'_>,
        directory: &std::path::Path,
        environment: &[(OsString, OsString)],
    ) -> Result<CommandOutput, CommandError> {
        start_command_in(request, true, environment, Some(directory))?.wait()
    }
}

type ShellSink<'a> = dyn Fn(ShellStream, &[u8]) -> io::Result<()> + 'a;

struct ShellCapture<'a> {
    bytes: Vec<u8>,
    remaining: &'a std::cell::Cell<usize>,
    truncated: &'a std::cell::Cell<bool>,
    stream: ShellStream,
    observe: Option<&'a ShellSink<'a>>,
}

impl Write for ShellCapture<'_> {
    fn write(&mut self, bytes: &[u8]) -> io::Result<usize> {
        let allowed = bytes.len().min(self.remaining.get());
        self.bytes.extend_from_slice(&bytes[..allowed]);
        self.remaining.set(self.remaining.get() - allowed);
        if let Some(observe) = self.observe
            && allowed != 0
        {
            observe(self.stream, &bytes[..allowed]).map_err(|error| {
                // write_all retries Interrupted with the same bytes. These
                // bytes are already charged, and Stop needs outer cleanup.
                if error.kind() == io::ErrorKind::Interrupted {
                    io::Error::other(error)
                } else {
                    error
                }
            })?;
        }
        if allowed < bytes.len() {
            self.truncated.set(true);
            return Err(io::Error::other("Shell output limit exceeded"));
        }
        Ok(allowed)
    }
    fn flush(&mut self) -> io::Result<()> {
        Ok(())
    }
}

fn start_command(
    request: CommandRequest<'_>,
    owns_group: bool,
) -> Result<RunningCommand, CommandError> {
    start_command_with_environment(request, owns_group, &[])
}

fn start_command_with_environment(
    request: CommandRequest<'_>,
    owns_group: bool,
    environment: &[(OsString, OsString)],
) -> Result<RunningCommand, CommandError> {
    start_command_in(request, owns_group, environment, None)
}

fn start_command_in(
    request: CommandRequest<'_>,
    owns_group: bool,
    environment: &[(OsString, OsString)],
    directory: Option<&std::path::Path>,
) -> Result<RunningCommand, CommandError> {
    remaining(request.deadline)?;
    let command = Exec::cmd(request.program);
    let command = match directory {
        Some(directory) => command.cwd(directory),
        None => command,
    };
    let command = command
        .env_extend(environment.iter().cloned())
        .args(request.args.iter().cloned())
        .stdin(request.input.to_vec())
        .stdout(Redirection::Pipe)
        .stderr(Redirection::Pipe);
    let command = if owns_group {
        command.setpgid()
    } else {
        command
    };
    let job = command
        .start()
        .map_err(|cause| CommandError::io(CommandFailure::Spawn, cause))?;
    Ok(RunningCommand {
        job,
        finished: false,
        deadline: request.deadline,
        max_output_bytes: request.max_output_bytes,
        owns_group,
    })
}

/// Owns the same bounded child from successful spawn through wait or abandonment.
pub struct RunningCommand {
    job: Job,
    finished: bool,
    deadline: Instant,
    max_output_bytes: usize,
    owns_group: bool,
}

impl RunningCommand {
    pub fn wait(self) -> Result<CommandOutput, CommandError> {
        let limit = self.max_output_bytes;
        self.wait_observed(limit, &mut |_| {})
    }

    fn wait_observed(
        self,
        stderr_limit: usize,
        observer: &mut dyn FnMut(&[u8]),
    ) -> Result<CommandOutput, CommandError> {
        self.wait_with_interrupt(stderr_limit, observer, None)
    }

    fn wait_with_interrupt(
        mut self,
        stderr_limit: usize,
        observer: &mut dyn FnMut(&[u8]),
        interrupt: Option<&crate::interrupt::Interrupt>,
    ) -> Result<CommandOutput, CommandError> {
        match communicate(
            &mut self.job,
            self.deadline,
            self.max_output_bytes,
            stderr_limit,
            observer,
            interrupt,
        ) {
            Ok(output) => {
                self.finished = true;
                Ok(output)
            }
            Err(mut error) => {
                error.cleanup_error = self.cleanup().err();
                Err(error)
            }
        }
    }
}

fn remaining(deadline: Instant) -> Result<Duration, CommandError> {
    deadline
        .checked_duration_since(Instant::now())
        .filter(|remaining| !remaining.is_zero())
        .ok_or_else(|| CommandError::new(CommandFailure::Timeout))
}

fn communicate(
    job: &mut Job,
    deadline: Instant,
    max_output_bytes: usize,
    stderr_limit: usize,
    observer: &mut dyn FnMut(&[u8]),
    interrupt: Option<&crate::interrupt::Interrupt>,
) -> Result<CommandOutput, CommandError> {
    let mut stdout = CappedOutput::new(max_output_bytes);
    let mut stderr = CappedOutput::new(stderr_limit);
    let mut forwarded = false;
    {
        // Keep the Job. Exec::communicate detaches; consuming convenience
        // timeout methods can instead block inside Process::drop on failure.
        let mut communication = job
            .communicate()
            .map_err(|cause| CommandError::io(CommandFailure::Io, cause))?;
        loop {
            forward_interrupt(job, interrupt, &mut forwarded)?;
            let budget = remaining(deadline)?;
            communication = communication.limit_time(if interrupt.is_some() {
                budget.min(INTERRUPT_SLICE)
            } else {
                budget
            });
            match communication.read_to(
                &mut stdout,
                &mut ObservedOutput {
                    output: &mut stderr,
                    observer,
                },
            ) {
                Ok(()) => break,
                Err(cause) => {
                    let kind = if stdout.exceeded || stderr.exceeded {
                        CommandFailure::OutputLimit
                    } else if cause.kind() == io::ErrorKind::TimedOut {
                        if interrupt.is_some() {
                            continue;
                        }
                        CommandFailure::Timeout
                    } else {
                        CommandFailure::Io
                    };
                    return Err(CommandError::io(kind, cause));
                }
            }
        }
    }
    // EOF is not process completion: a child can close both pipes then hang.
    // Conversely, do not reap the leader while a descendant holds its pipes:
    // retaining the leader lets failure cleanup safely signal its group.
    let status = loop {
        forward_interrupt(job, interrupt, &mut forwarded)?;
        let budget = remaining(deadline)?;
        let status = job
            .wait_timeout(if interrupt.is_some() {
                budget.min(INTERRUPT_SLICE)
            } else {
                budget
            })
            .map_err(|cause| CommandError::io(CommandFailure::Io, cause))?;
        if let Some(status) = status {
            break status;
        }
    };
    if !status.success() {
        let mut error = CommandError::new(CommandFailure::Exit {
            code: status.code(),
            signal: status.signal(),
        });
        error.output = Some(CommandOutput {
            stdout: stdout.bytes,
            stderr: stderr.bytes,
        });
        return Err(error);
    }
    Ok(CommandOutput {
        stdout: stdout.bytes,
        stderr: stderr.bytes,
    })
}

fn forward_interrupt(
    job: &Job,
    interrupt: Option<&crate::interrupt::Interrupt>,
    forwarded: &mut bool,
) -> Result<(), CommandError> {
    let Some(interrupt) = interrupt else {
        return Ok(());
    };
    let notifications = interrupt
        .take_notifications()
        .map_err(|cause| CommandError::io(CommandFailure::Io, cause))?;
    if notifications == 0 && !interrupt.is_interrupted() {
        return Ok(());
    }
    if !*forwarded {
        // The unreaped leader still reserves its group ID. Signal only this
        // command's private group, leaving publication/rollback to its owner.
        job.send_signal_group(Signal::SIGINT as i32)
            .map_err(|cause| CommandError::io(CommandFailure::Io, cause))?;
        *forwarded = true;
    }
    if notifications < 2 {
        return Ok(());
    }
    // A repeat expires this wait early. The same RunningCommand performs its
    // ordinary group cleanup; no partial bytes become a confirmed report.
    Err(CommandError::new(CommandFailure::Timeout))
}

struct CappedOutput {
    bytes: Vec<u8>,
    limit: usize,
    exceeded: bool,
}

struct ObservedOutput<'a> {
    output: &'a mut CappedOutput,
    observer: &'a mut dyn FnMut(&[u8]),
}

impl Write for ObservedOutput<'_> {
    fn write(&mut self, bytes: &[u8]) -> io::Result<usize> {
        let written = self.output.write(bytes)?;
        (self.observer)(&bytes[..written]);
        Ok(written)
    }
    fn flush(&mut self) -> io::Result<()> {
        Ok(())
    }
}

impl CappedOutput {
    fn new(limit: usize) -> Self {
        Self {
            bytes: Vec::new(),
            limit,
            exceeded: false,
        }
    }
}

impl Write for CappedOutput {
    fn write(&mut self, bytes: &[u8]) -> io::Result<usize> {
        if bytes.len() > self.limit.saturating_sub(self.bytes.len()) {
            self.exceeded = true;
            return Err(io::Error::other("External command output limit exceeded"));
        }
        self.bytes.extend_from_slice(bytes);
        Ok(bytes.len())
    }

    fn flush(&mut self) -> io::Result<()> {
        Ok(())
    }
}

impl RunningCommand {
    fn cleanup(&mut self) -> io::Result<()> {
        let signal = if self.owns_group {
            self.job.send_signal_group(Signal::SIGKILL as i32)
        } else {
            self.job.send_signal(Signal::SIGKILL as i32)
        };
        let waited = self.job.wait_timeout(CLEANUP_TIMEOUT);
        // An exceptional OS cleanup failure must not turn into an unbounded
        // blocking destructor. No reader threads were spawned by this adapter.
        // Detachment here is reported as failed cleanup, never success.
        if !matches!(waited, Ok(Some(_))) {
            self.job.detach();
        }
        self.finished = true;
        if !self.owns_group && matches!(waited, Ok(Some(_))) {
            return match signal {
                Err(error) if error.raw_os_error() == Some(Errno::ESRCH as i32) => Ok(()),
                result => result,
            };
        }
        match waited {
            Ok(Some(_)) => confirm_group_termination(signal, || {
                let pid = i32::try_from(self.job.pid()).map_err(|_| Errno::EINVAL)?;
                // Read-only, after reaping. Never signal a numeric process group
                // again once its leader may have been recycled by the kernel.
                killpg(Pid::from_raw(pid), None)
            }),
            Ok(None) => Err(io::Error::new(
                io::ErrorKind::TimedOut,
                "External command could not be reaped within the cleanup budget",
            )),
            Err(error) => Err(error),
        }
    }
}

fn confirm_group_termination(
    signal: io::Result<()>,
    inspect: impl FnOnce() -> Result<(), Errno>,
) -> io::Result<()> {
    match signal {
        Err(error) if error.raw_os_error() == Some(Errno::ESRCH as i32) => Ok(()),
        // Darwin may return EPERM when a group contains only a zombie leader.
        // Reaping that leader is not sufficient proof: another member could
        // actually deny signals. Only observed group absence clears the error.
        Err(error) if error.raw_os_error() == Some(Errno::EPERM as i32) => {
            if inspect() == Err(Errno::ESRCH) {
                Ok(())
            } else {
                Err(error)
            }
        }
        result => result,
    }
}

impl Drop for RunningCommand {
    fn drop(&mut self) {
        if !self.finished {
            // Abandonment/unwind fallback. Operational errors clean up explicitly
            // so they can preserve the primary error and expose cleanup failure.
            let _ = self.cleanup();
        }
    }
}

#[cfg(test)]
mod cleanup_policy_tests {
    use super::*;

    #[test]
    fn ready_child_exit_and_expired_wait_both_reap_the_owned_process() {
        use crate::test_support::TestDirectory;
        use nix::{
            sys::{signal::kill, stat::Mode, wait::waitpid},
            unistd::mkfifo,
        };
        use std::{fs, mem::ManuallyDrop};

        // Retain evidence on any failed lifecycle assertion; delete only after
        // both owned processes and their groups have been confirmed absent.
        let directory = ManuallyDrop::new(TestDirectory::new());
        eprintln!("owned ready-child fixture: {}", directory.path.display());
        let release = directory.path.join("release");
        mkfifo(&release, Mode::S_IRUSR | Mode::S_IWUSR).unwrap();
        for mode in ["finish", "blocked"] {
            let ready = directory.path.join(format!("{mode}.ready"));
            let marker = directory.path.join(format!("{mode}.finished"));
            let args = [
                "-i".into(),
                {
                    let mut home = OsString::from("HOME=");
                    home.push(&directory.path);
                    home
                },
                "/bin/sh".into(),
                "-c".into(),
                "printf '%s\\n' \"$$\" > \"$1\"; if [ \"$2\" = blocked ]; then read -r release < \"$3\"; fi; printf finished > \"$4\"".into(),
                "owned-probe".into(),
                ready.clone().into_os_string(),
                mode.into(),
                release.clone().into_os_string(),
                marker.clone().into_os_string(),
            ];
            let deadline = Instant::now() + Duration::from_secs(5);
            let mut running = UnixCommandRunner
                .start(CommandRequest {
                    program: OsStr::new("/usr/bin/env"),
                    args: &args,
                    input: &[],
                    deadline,
                    max_output_bytes: 128,
                })
                .unwrap();
            let pid = Pid::from_raw(i32::try_from(running.job.pid()).unwrap());
            loop {
                match fs::read_to_string(&ready) {
                    Ok(value) if !value.is_empty() => {
                        assert_eq!(value, format!("{pid}\n"));
                        break;
                    }
                    Ok(_) => {}
                    Err(error) if error.kind() == io::ErrorKind::NotFound => {}
                    Err(error) => panic!("read owned probe readiness: {error}"),
                }
                assert!(Instant::now() < deadline, "owned probe was not ready");
                std::thread::sleep(Duration::from_millis(10));
            }
            if mode == "blocked" {
                // Readiness is independent of scheduling. Expiring the private
                // handle now exercises real timeout cleanup of a known live child.
                assert_eq!(kill(pid, None), Ok(()));
                running.deadline = Instant::now();
                let error = running.wait().unwrap_err();
                assert_eq!(error.kind, CommandFailure::Timeout);
                assert!(!error.cleanup_failed());
                assert!(!marker.exists());
            } else {
                let output = running.wait().unwrap();
                assert!(output.stdout.is_empty());
                assert!(output.stderr.is_empty());
                assert_eq!(fs::read_to_string(marker).unwrap(), "finished");
            }
            assert_eq!(kill(pid, None), Err(Errno::ESRCH));
            assert_eq!(killpg(pid, None), Err(Errno::ESRCH));
            assert_eq!(waitpid(pid, None), Err(Errno::ECHILD));
        }
        drop(ManuallyDrop::into_inner(directory));
    }

    #[test]
    fn supervised_probes_stay_in_the_supervisors_group() {
        let args = ["-c".into(), "ps -o pgid= -p $$".into()];
        let request = || CommandRequest {
            program: OsStr::new("/bin/sh"),
            args: &args,
            input: &[],
            deadline: Instant::now() + Duration::from_secs(2),
            max_output_bytes: 128,
        };
        let inherited = SupervisedProbeRunner.execute(request()).unwrap();
        let group: i32 = std::str::from_utf8(&inherited.stdout)
            .unwrap()
            .trim()
            .parse()
            .unwrap();
        assert_eq!(group, nix::unistd::getpgrp().as_raw());
        let separate = UnixCommandRunner.execute(request()).unwrap();
        let group: i32 = std::str::from_utf8(&separate.stdout)
            .unwrap()
            .trim()
            .parse()
            .unwrap();
        assert_ne!(group, nix::unistd::getpgrp().as_raw());
    }

    #[test]
    fn supervised_timeout_cleans_up_with_and_without_group_ownership() {
        use crate::test_support::TestDirectory;
        use nix::sys::signal::kill;

        for mode in ["leader", "supervisor"] {
            let directory = TestDirectory::new();
            let args = timeout_fixture_args(mode, &directory.path);
            // The existing bounded runner owns this fixture group on success,
            // assertion failure and timeout; never use the test runner's group.
            let result = UnixCommandRunner.execute(CommandRequest {
                program: OsStr::new("/usr/bin/env"),
                args: &args,
                input: &[],
                deadline: Instant::now() + Duration::from_secs(15),
                max_output_bytes: 16_384,
            });
            let ready = std::fs::read_to_string(directory.path.join("ready"))
                .expect("probe published deterministic readiness before timeout");
            let ids: Vec<i32> = ready
                .split_whitespace()
                .map(|id| id.parse().unwrap())
                .collect();
            assert_eq!(ids.len(), 2);
            let (probe, group) = (Pid::from_raw(ids[0]), Pid::from_raw(ids[1]));
            let deadline = Instant::now() + Duration::from_secs(2);
            while killpg(group, None) != Err(Errno::ESRCH) {
                assert!(
                    Instant::now() < deadline,
                    "fixture group {group} survived: {result:?}"
                );
                std::thread::sleep(Duration::from_millis(10));
            }
            assert_eq!(kill(probe, None), Err(Errno::ESRCH), "probe was not reaped");
            if mode == "leader" {
                assert_eq!(
                    result.unwrap_err().kind,
                    CommandFailure::Exit {
                        code: None,
                        signal: Some(Signal::SIGKILL as i32),
                    }
                );
            } else {
                result.expect("non-leader helper returned after reaping its probe");
                assert_eq!(
                    std::fs::read_to_string(directory.path.join("result")).unwrap(),
                    "timeout-clean"
                );
            }
        }
    }

    const TIMEOUT_FIXTURE: &str =
        "process::cleanup_policy_tests::supervised_timeout_reaps_probe_before_worker_exit";
    const TIMEOUT_MODE: &str = "TMT_SUPERVISED_TIMEOUT_MODE";
    const TIMEOUT_DIRECTORY: &str = "TMT_SUPERVISED_TIMEOUT_DIRECTORY";

    fn timeout_fixture_args(mode: &str, directory: &std::path::Path) -> Vec<OsString> {
        let mut directory_env = OsString::from(format!("{TIMEOUT_DIRECTORY}="));
        directory_env.push(directory);
        vec![
            format!("{TIMEOUT_MODE}={mode}").into(),
            directory_env,
            std::env::current_exe().unwrap().into_os_string(),
            "--exact".into(),
            TIMEOUT_FIXTURE.into(),
            "--ignored".into(),
            "--nocapture".into(),
            "--test-threads=1".into(),
        ]
    }

    #[test]
    #[ignore = "re-exec helper owned by the supervised timeout test"]
    fn supervised_timeout_reaps_probe_before_worker_exit() {
        use crate::test_support::TestChild;
        use nix::{
            poll::{PollFd, PollFlags, poll},
            unistd::{getpgrp, getpid, setpgid},
        };
        use std::{
            io::{BufRead, BufReader, Read},
            os::{
                fd::AsFd,
                unix::net::{UnixListener, UnixStream},
            },
            path::PathBuf,
            process::{Command, Stdio},
        };

        let Ok(mode) = std::env::var(TIMEOUT_MODE) else {
            return;
        };
        let directory = PathBuf::from(std::env::var_os(TIMEOUT_DIRECTORY).unwrap());
        let socket = directory.join("probe.sock");
        // Leave room for the terminator in macOS's 104-byte sockaddr_un.sun_path.
        assert!(socket.as_os_str().as_encoded_bytes().len() < 104);
        if mode == "probe" {
            let mut stream = UnixStream::connect(socket).unwrap();
            stream
                .set_read_timeout(Some(Duration::from_secs(10)))
                .unwrap();
            writeln!(stream, "{} {}", getpid(), getpgrp()).unwrap();
            let mut release = [0];
            // Readiness is a socket message, not a scheduling delay. The runner
            // must kill and reap this blocked probe before aborting its worker.
            let _ = stream.read_exact(&mut release);
            return;
        }
        if mode == "supervisor" {
            setpgid(Pid::from_raw(0), Pid::from_raw(0)).unwrap();
            let child = Command::new("/usr/bin/env")
                .args(timeout_fixture_args("nonleader", &directory))
                .stdin(Stdio::null())
                .spawn()
                .unwrap();
            let mut child = TestChild::new(child);
            assert!(child.wait_for_exit(Duration::from_secs(10)).success());
            return;
        }
        if mode == "leader" {
            setpgid(Pid::from_raw(0), Pid::from_raw(0)).unwrap();
            assert_eq!(getpid(), getpgrp());
        } else {
            assert_eq!(mode, "nonleader");
            assert_ne!(getpid(), getpgrp());
        }
        let listener = UnixListener::bind(socket).unwrap();
        let args = timeout_fixture_args("probe", &directory);
        std::thread::scope(|scope| {
            let worker = scope.spawn(|| {
                SupervisedProbeRunner.execute(CommandRequest {
                    program: OsStr::new("/usr/bin/env"),
                    args: &args,
                    input: &[],
                    deadline: Instant::now() + Duration::from_secs(5),
                    max_output_bytes: 16_384,
                })
            });
            let mut events = [PollFd::new(listener.as_fd(), PollFlags::POLLIN)];
            assert_eq!(
                poll(&mut events, 2_000u16).unwrap(),
                1,
                "probe readiness deadline"
            );
            let (stream, _) = listener.accept().unwrap();
            stream
                .set_read_timeout(Some(Duration::from_secs(2)))
                .unwrap();
            let mut stream = BufReader::new(stream);
            let mut ready = String::new();
            stream.read_line(&mut ready).unwrap();
            let ids: Vec<i32> = ready
                .split_whitespace()
                .map(|id| id.parse().unwrap())
                .collect();
            assert_eq!(ids.len(), 2);
            assert_eq!(
                ids[1],
                getpgrp().as_raw(),
                "probe must inherit worker group"
            );
            std::fs::write(directory.join("ready"), ready).unwrap();
            // Keep the readiness socket open until cleanup has reaped the probe.
            // A leader never returns here: abort_worker_group kills this process.
            let error = worker.join().unwrap().unwrap_err();
            assert_eq!(mode, "nonleader", "group leader must be killed");
            assert_eq!(error.kind, CommandFailure::Timeout);
            assert!(!error.cleanup_failed());
            assert_eq!(
                nix::sys::signal::kill(Pid::from_raw(ids[0]), None),
                Err(Errno::ESRCH)
            );
            std::fs::write(directory.join("result"), "timeout-clean").unwrap();
            drop(stream);
        });
    }

    const LEAF_FIXTURE: &str =
        "process::cleanup_policy_tests::leaf_probe_caller_waits_on_its_probe";
    const LEAF_DIRECTORY: &str = "TMT_LEAF_PROBE_DIRECTORY";

    /// Like a Core CLI that an extension starts in a new group and then kills
    /// by group (#3834): the probe must not outlive that kill.
    #[test]
    fn a_leaf_probe_dies_with_its_callers_group() {
        use crate::test_support::{TestChild, TestDirectory};
        use nix::sys::signal::kill;
        use std::os::unix::process::CommandExt;

        let directory = TestDirectory::new();
        let mut directory_env = OsString::from(format!("{LEAF_DIRECTORY}="));
        directory_env.push(&directory.path);
        let caller = std::process::Command::new("/usr/bin/env")
            .arg(directory_env)
            .arg(std::env::current_exe().unwrap())
            .args([LEAF_FIXTURE, "--exact", "--ignored", "--nocapture"])
            .args(["--test-threads=1"])
            .stdin(std::process::Stdio::null())
            .process_group(0)
            .spawn()
            .unwrap();
        let mut caller = TestChild::new(caller);
        let caller_group = Pid::from_raw(i32::try_from(caller.child.id()).unwrap());
        let ready = directory.path.join("probe.pid");
        let deadline = Instant::now() + Duration::from_secs(10);
        let probe = loop {
            // A partial write parses as nothing; poll again.
            if let Some(pid) = std::fs::read_to_string(&ready)
                .ok()
                .and_then(|pid| pid.strip_suffix('\n')?.parse().ok())
            {
                break Pid::from_raw(pid);
            }
            assert!(
                caller.child.try_wait().unwrap().is_none(),
                "caller exited before its probe was ready"
            );
            assert!(Instant::now() < deadline, "probe readiness deadline");
            std::thread::sleep(Duration::from_millis(10));
        };
        // Only the group this test created, as tmt-invoke's cleanup does.
        killpg(caller_group, Signal::SIGKILL).unwrap();
        caller.wait_for_exit(Duration::from_secs(5));
        let deadline = Instant::now() + Duration::from_secs(2);
        let survived = loop {
            if kill(probe, None) == Err(Errno::ESRCH) {
                break false;
            }
            if Instant::now() >= deadline {
                break true;
            }
            std::thread::sleep(Duration::from_millis(10));
        };
        if survived && nix::unistd::getpgid(Some(probe)) == Ok(probe) {
            // The leaked probe leads its own group: end the probe this test
            // started, so a failed run leaves nothing behind.
            let _ = killpg(probe, Signal::SIGKILL);
        }
        assert!(!survived, "leaf probe {probe} outlived its caller's group");
    }

    #[test]
    #[ignore = "re-exec helper owned by the leaf probe test"]
    fn leaf_probe_caller_waits_on_its_probe() {
        let Some(directory) = std::env::var_os(LEAF_DIRECTORY) else {
            return;
        };
        let directory = std::path::PathBuf::from(directory);
        let args = [
            "-c".into(),
            // `printf` is a shell builtin and `exec` keeps the pid: the probe
            // never forks.
            "printf '%s\\n' \"$$\" > \"$1\" && exec /bin/sleep 30".into(),
            "leaf-probe".into(),
            directory.join("probe.pid").into_os_string(),
        ];
        let _ = UnixCommandRunner.execute_leaf(CommandRequest {
            program: OsStr::new("/bin/sh"),
            args: &args,
            input: &[],
            deadline: Instant::now() + Duration::from_secs(20),
            max_output_bytes: 128,
        });
    }

    #[test]
    fn permission_failure_requires_observed_group_absence() {
        for observation in [Ok(()), Err(Errno::EPERM), Err(Errno::EIO)] {
            let error = confirm_group_termination(
                Err(io::Error::from_raw_os_error(Errno::EPERM as i32)),
                || observation,
            )
            .unwrap_err();
            assert_eq!(error.raw_os_error(), Some(Errno::EPERM as i32));
        }
        assert!(
            confirm_group_termination(
                Err(io::Error::from_raw_os_error(Errno::EPERM as i32)),
                || Err(Errno::ESRCH),
            )
            .is_ok()
        );
    }

    #[test]
    fn successful_or_missing_groups_do_not_need_an_extra_probe() {
        for signal in [
            Ok(()),
            Err(io::Error::from_raw_os_error(Errno::ESRCH as i32)),
        ] {
            assert!(confirm_group_termination(signal, || panic!("unexpected probe")).is_ok());
        }
    }
}

pub mod terminal;
