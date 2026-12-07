//! The member frame's connection to a member's supervisor, on a thread of its own. The board queues
//! commands and signals the thread through a nonblocking local wake socket. Only the thread reads or
//! writes the connection to the supervisor.
//!
//! The order is the contract's: `Hello`, `Welcome`, one `Snapshot`, then live `Output` applied on
//! top of the snapshot. Frames before `SnapshotStart` are superseded by it. The member frame sends
//! `Resize` for the room under its header (#5989); a view never sends `TakeSole` and never sends
//! or interprets Core's controls.
use super::discovery::Address;
use nix::{
    errno::Errno,
    poll::{PollFd, PollFlags, PollTimeout, poll},
};
use std::{
    io::{self, ErrorKind, Read, Write},
    os::{fd::AsFd, unix::net::UnixStream},
    sync::{
        Arc,
        atomic::{AtomicBool, Ordering},
        mpsc::{Receiver, Sender, TryRecvError, channel},
    },
    thread,
    time::{Duration, Instant},
};
use tmt_pty_protocol::{
    ClientMessage, Decoder, Eviction, Exit, Frame, MAX_INPUT, Refusal, ServerMessage, Size, VERSION,
};
use tmt_tui::components::terminal::{Frame as Screenful, Screen, Scroll};

/// What the board hears from the thread.
#[derive(Clone, Debug, PartialEq, Eq)]
pub(in crate::board) enum StreamEvent {
    /// A connection attempt began: the first, or a retry after the stream was lost.
    Connecting { attempt: u32 },
    /// The screen to show now. Live output is paced, with one early frame for a fresh input
    /// response on a clean stream.
    Screen(Arc<Screenful>),
    /// The program ended. A supervisor that keeps its terminal stays connected and a relaunched
    /// program's output follows on the same stream; an older one closes, which ends the stream.
    Exited(Exit),
    /// Another client took sole use of the terminal. It does not come back by itself.
    Evicted(Eviction),
    /// The supervisor would not attach this viewer.
    Refused(Refusal),
    /// The stream could not be had again after the allowed tries, for this reason.
    Lost(String),
    /// A member input command was rejected before writing to the supervisor.
    InputNotSent,
    /// A write failed after the input may have reached the supervisor.
    InputUnconfirmed,
}

/// What the board tells the thread.
#[derive(Debug)]
enum Command {
    Input {
        attempt: Option<u32>,
        bytes: Vec<u8>,
    },
    Resize(Size),
    /// The reader moved through the screen's history.
    Scroll(Scroll),
}

/// How long the thread waits, polls and backs off.
#[derive(Clone, Copy, Debug)]
pub(in crate::board) struct Timing {
    /// The ordinary interval between screens published for live output.
    pub publish: Duration,
    /// How long `Welcome` may take.
    pub handshake: Duration,
    /// The first wait before a retry; it doubles up to [`Timing::backoff_cap`].
    pub backoff: Duration,
    pub backoff_cap: Duration,
    /// Failed tries in a row before the stream is called lost.
    pub attempts: u32,
}

impl Default for Timing {
    fn default() -> Self {
        Self {
            publish: Duration::from_millis(33),
            handshake: Duration::from_secs(5),
            backoff: Duration::from_millis(500),
            backoff_cap: Duration::from_secs(5),
            attempts: 12,
        }
    }
}

/// The board's end of one connection. Dropping it detaches and ends the thread.
pub(in crate::board) struct Stream {
    commands: Sender<Command>,
    wake: Option<UnixStream>,
    stop: Arc<AtomicBool>,
}

struct Inbox {
    commands: Receiver<Command>,
    wake: UnixStream,
    stop: Arc<AtomicBool>,
    /// How many lines scrolled off the top each screen keeps.
    history: usize,
}

impl Inbox {
    fn stopped(&self) -> bool {
        self.stop.load(Ordering::Relaxed)
    }

    fn clear_wake(&mut self) -> bool {
        let mut bytes = [0; 4096];
        match self.wake.read(&mut bytes) {
            Ok(read) => read != 0,
            Err(error) => matches!(error.kind(), ErrorKind::WouldBlock | ErrorKind::Interrupted),
        }
    }
}

impl Stream {
    /// `history` is how many lines scrolled off the top the screen keeps for the reader.
    pub fn open(
        address: Address,
        history: usize,
        sink: impl Fn(StreamEvent) + Send + 'static,
    ) -> Self {
        Self::open_with(address, Timing::default(), history, sink)
    }

    pub fn open_with(
        address: Address,
        timing: Timing,
        history: usize,
        sink: impl Fn(StreamEvent) + Send + 'static,
    ) -> Self {
        let (commands, received) = channel();
        let stop = Arc::new(AtomicBool::new(false));
        let pair = UnixStream::pair().and_then(|(sender, receiver)| {
            sender.set_nonblocking(true)?;
            receiver.set_nonblocking(true)?;
            Ok((sender, receiver))
        });
        let (wake, worker_wake) = match pair {
            Ok(pair) => pair,
            Err(error) => {
                sink(StreamEvent::Lost(format!(
                    "could not wake the terminal stream: {error}"
                )));
                return Self {
                    commands,
                    wake: None,
                    stop,
                };
            }
        };
        let mut inbox = Inbox {
            commands: received,
            wake: worker_wake,
            stop: Arc::clone(&stop),
            history,
        };
        thread::Builder::new()
            .name("tmt-ops-terminal".into())
            .spawn(move || run(&address, timing, &sink, &mut inbox))
            .expect("a thread for the terminal stream");
        Self {
            commands,
            wake: Some(wake),
            stop,
        }
    }

    /// Keystrokes or a paste, in order, in frames the protocol allows. Input queued before
    /// `Welcome` was applied is dropped, never sent late.
    pub fn input(&self, bytes: &[u8]) {
        self.enqueue_input(None, bytes);
    }

    /// Input for the member screen shown on this connection attempt.
    pub fn input_at(&self, attempt: u32, bytes: &[u8]) -> bool {
        self.enqueue_input(Some(attempt), bytes)
    }

    fn enqueue_input(&self, attempt: Option<u32>, bytes: &[u8]) -> bool {
        bytes.is_empty()
            || self.enqueue(Command::Input {
                attempt,
                bytes: bytes.to_vec(),
            })
    }

    /// The window the frame gives the program: the board less its header row. A reconnect
    /// sends it again.
    pub fn resize(&self, size: Size) {
        self.enqueue(Command::Resize(size));
    }

    /// Moves the view through the screen's history; typed input returns it to the live screen.
    pub fn scroll(&self, by: Scroll) {
        self.enqueue(Command::Scroll(by));
    }

    fn enqueue(&self, command: Command) -> bool {
        if self.commands.send(command).is_err() {
            return false;
        }
        self.wake_worker();
        true
    }

    fn wake_worker(&self) {
        let Some(mut wake) = self.wake.as_ref() else {
            return;
        };
        while let Err(error) = wake.write(&[0]) {
            if error.kind() != ErrorKind::Interrupted {
                // A full wake socket is already readable. If it is closed, the worker ended.
                break;
            }
        }
    }
}

impl Drop for Stream {
    fn drop(&mut self) {
        self.stop.store(true, Ordering::Relaxed);
        self.wake_worker();
    }
}

/// Pieces of at most [`MAX_INPUT`] bytes that never cut a UTF-8 character in two.
fn input_chunks(bytes: &[u8]) -> Vec<&[u8]> {
    let mut chunks = Vec::new();
    let mut rest = bytes;
    while !rest.is_empty() {
        let mut end = rest.len().min(MAX_INPUT);
        // Back up to the start of a character when the cut would split one.
        while end < rest.len() && end > 0 && (rest[end] & 0b1100_0000) == 0b1000_0000 {
            end -= 1;
        }
        if end == 0 {
            end = rest.len().min(MAX_INPUT);
        }
        let (chunk, tail) = rest.split_at(end);
        chunks.push(chunk);
        rest = tail;
    }
    chunks
}

/// How one connection ended.
enum End {
    /// The board dropped the stream.
    Stopped,
    /// Over for good: say so and finish.
    Over(StreamEvent),
    /// Over for good with nothing more to say: an older supervisor closing after `Exited`.
    Closed,
    /// Lost: try again. `live` says whether the screen had been shown, which restarts the count.
    Lost { reason: String, live: bool },
}

fn run(address: &Address, timing: Timing, sink: &impl Fn(StreamEvent), inbox: &mut Inbox) {
    let mut attempt = 0;
    let mut failures = 0;
    let mut window: Option<Size> = None;
    loop {
        if inbox.stopped() {
            return;
        }
        attempt += 1;
        sink(StreamEvent::Connecting { attempt });
        match session(address, timing, sink, inbox, &mut window, attempt) {
            End::Stopped | End::Closed => return,
            End::Over(event) => {
                sink(event);
                return;
            }
            End::Lost { reason, live } => {
                failures = if live { 1 } else { failures + 1 };
                if failures > timing.attempts {
                    sink(StreamEvent::Lost(reason));
                    return;
                }
                let wait = timing
                    .backoff
                    .saturating_mul(1 << (failures - 1).min(10))
                    .min(timing.backoff_cap);
                if !wait_to_retry(inbox, wait) {
                    return;
                }
            }
        }
    }
}

/// Wait until the retry is due. Queued commands stay queued until the next connection.
fn wait_to_retry(inbox: &mut Inbox, wait: Duration) -> bool {
    let until = Instant::now() + wait;
    while Instant::now() < until {
        if inbox.stopped() {
            return false;
        }
        let mut ready = [PollFd::new(inbox.wake.as_fd(), PollFlags::POLLIN)];
        if wait_ready(&mut ready, Some(until)).is_err()
            || (is_ready(&ready[0]) && !inbox.clear_wake())
        {
            return false;
        }
    }
    !inbox.stopped()
}

fn wait_ready(fds: &mut [PollFd<'_>], deadline: Option<Instant>) -> io::Result<()> {
    loop {
        let timeout = deadline.map_or(PollTimeout::NONE, |deadline| {
            // Round up so a fraction of a millisecond does not spin before its deadline.
            let nanos = deadline
                .saturating_duration_since(Instant::now())
                .as_nanos();
            let millis = nanos.div_ceil(1_000_000).min(i32::MAX as u128) as u32;
            PollTimeout::try_from(millis).expect("bounded poll timeout")
        });
        match poll(fds, timeout) {
            Ok(_) => return Ok(()),
            Err(Errno::EINTR) => continue,
            Err(error) => return Err(error.into()),
        }
    }
}

fn is_ready(fd: &PollFd<'_>) -> bool {
    fd.revents().is_none_or(|events| !events.is_empty())
}

/// Where a connection is between `Hello` and live output.
enum Phase {
    /// `Hello` is sent; the first frame back must be `Welcome`.
    Handshake(Instant),
    /// `Snapshot` is asked for. Output that comes first is superseded by it.
    Asked,
    /// The snapshot is arriving.
    Receiving(Vec<u8>),
    Live(Box<Screen>),
}

/// The most a snapshot may hold: far more than any screen the protocol sizes allow.
const SNAPSHOT_LIMIT: usize = 8 * 1024 * 1024;
const COMMANDS_PER_TURN: usize = 64;

#[derive(Default)]
struct Pumped {
    more: bool,
    live_input: bool,
    /// The view moved through the history, so the screen is published at once.
    scrolled: bool,
}

/// Takes what the board has told the thread so far. Input goes out only once connected, and
/// not at all when `discard_input` is set; the window is kept either way.
fn pump(
    commands: &Receiver<Command>,
    socket: &mut UnixStream,
    window: &mut Option<Size>,
    connected: bool,
    discard_input: bool,
    mut live: Option<(u32, &mut Screen)>,
    sink: &impl Fn(StreamEvent),
) -> Result<Pumped, String> {
    let ready_attempt = live.as_ref().map(|(attempt, _)| *attempt);
    let mut pumped = Pumped::default();
    let mut rejected = false;
    for _ in 0..COMMANDS_PER_TURN {
        match commands.try_recv() {
            Ok(Command::Input { attempt, bytes }) => {
                if let Some(expected) = attempt {
                    if ready_attempt != Some(expected) {
                        if !rejected {
                            sink(StreamEvent::InputNotSent);
                            rejected = true;
                        }
                        continue;
                    }
                } else if !connected || discard_input {
                    continue;
                }
                // Typing or a paste goes to the live screen, so the view returns there first.
                if let Some((_, screen)) = live.as_mut() {
                    pumped.scrolled |= screen.scroll(Scroll::Bottom);
                }
                for chunk in input_chunks(&bytes) {
                    if let Err(error) = send(socket, &ClientMessage::Input(chunk.to_vec())) {
                        if attempt.is_some() {
                            sink(StreamEvent::InputUnconfirmed);
                        }
                        return Err(error);
                    }
                }
                pumped.live_input |= ready_attempt.is_some();
            }
            Ok(Command::Resize(size)) => {
                *window = Some(size);
                if connected {
                    send(socket, &ClientMessage::Resize(size))?;
                }
            }
            Ok(Command::Scroll(by)) => {
                if let Some((_, screen)) = live.as_mut() {
                    pumped.scrolled |= screen.scroll(by);
                }
            }
            Err(TryRecvError::Empty | TryRecvError::Disconnected) => return Ok(pumped),
        }
    }
    pumped.more = true;
    Ok(pumped)
}

fn session(
    address: &Address,
    timing: Timing,
    sink: &impl Fn(StreamEvent),
    inbox: &mut Inbox,
    window: &mut Option<Size>,
    attempt: u32,
) -> End {
    let lost = |reason: String| End::Lost {
        reason,
        live: false,
    };
    let mut socket = match UnixStream::connect(&address.socket) {
        Ok(socket) => socket,
        Err(error) => return lost(format!("could not reach the terminal: {error}")),
    };
    if socket.set_write_timeout(Some(timing.handshake)).is_err() {
        return lost("could not set up the terminal connection".into());
    }
    if let Err(error) = send(&mut socket, &ClientMessage::Hello { version: VERSION }) {
        return lost(error);
    }
    let mut decoder = Decoder::new();
    let mut phase = Phase::Handshake(Instant::now() + timing.handshake);
    let mut shown = false;
    // The program ended; a close from here on is an older supervisor finishing, not a loss.
    let mut exited = false;
    let mut publication = Publication::default();
    let mut buffer = [0; 16 * 1024];
    loop {
        if inbox.stopped() {
            let _ = send(&mut socket, &ClientMessage::Detach);
            return End::Stopped;
        }
        let now = Instant::now();
        let mut deadline = publication.deadline(timing.publish, now);
        if deadline.is_some_and(|deadline| deadline <= now) {
            publish(&phase, sink);
            publication.dirty = false;
            publication.last = Some(Instant::now());
            deadline = None;
        }
        if let Phase::Handshake(handshake) = phase {
            deadline = Some(handshake);
        }
        let connected = !matches!(phase, Phase::Handshake(_));
        let live = match &mut phase {
            Phase::Live(screen) => Some((attempt, &mut **screen)),
            _ => None,
        };
        let pumped = match pump(
            &inbox.commands,
            &mut socket,
            window,
            connected,
            false,
            live,
            sink,
        ) {
            Ok(pumped) => pumped,
            Err(reason) => {
                return End::Lost {
                    reason,
                    live: shown,
                };
            }
        };

        if pumped.scrolled {
            publish(&phase, sink);
            publication.dirty = false;
            publication.last = Some(Instant::now());
        }
        if pumped.live_input {
            publication.input(Instant::now(), timing.publish);
        }

        let mut ready = [
            PollFd::new(inbox.wake.as_fd(), PollFlags::POLLIN),
            PollFd::new(socket.as_fd(), PollFlags::POLLIN),
        ];
        let deadline = if pumped.more {
            Some(Instant::now())
        } else {
            deadline
        };
        if let Err(error) = wait_ready(&mut ready, deadline) {
            return End::Lost {
                reason: format!("could not wait for the terminal: {error}"),
                live: shown,
            };
        }
        let wake_ready = is_ready(&ready[0]);
        let socket_ready = is_ready(&ready[1]);
        if (wake_ready && !inbox.clear_wake()) || inbox.stopped() {
            let _ = send(&mut socket, &ClientMessage::Detach);
            return End::Stopped;
        }
        if !socket_ready {
            if let Phase::Handshake(deadline) = phase
                && Instant::now() >= deadline
            {
                return lost("the terminal did not welcome the connection".into());
            }
            continue;
        }
        match socket.read(&mut buffer) {
            Ok(0) if exited => return End::Closed,
            Ok(0) => {
                return End::Lost {
                    reason: "the terminal closed".into(),
                    live: shown,
                };
            }
            Ok(read) => {
                if decoder.push(&buffer[..read]).is_err() {
                    return End::Lost {
                        reason: "the terminal sent a frame the protocol does not allow".into(),
                        live: shown,
                    };
                }
                loop {
                    let message = match decoder.frame::<ServerMessage>() {
                        Ok(Some(message)) => message,
                        Ok(None) => break,
                        Err(_) => {
                            return End::Lost {
                                reason: "the terminal sent a frame the protocol does not allow"
                                    .into(),
                                live: shown,
                            };
                        }
                    };
                    let handshaking = matches!(phase, Phase::Handshake(_));
                    match apply(message, &mut phase, &mut socket, *window, inbox.history) {
                        Step::Continue => {
                            if handshaking && !matches!(phase, Phase::Handshake(_)) {
                                // `Welcome` was just applied: whatever was typed before it
                                // predates the first screen, so it is dropped, not sent late.
                                loop {
                                    match pump(
                                        &inbox.commands,
                                        &mut socket,
                                        window,
                                        true,
                                        true,
                                        None,
                                        sink,
                                    ) {
                                        Ok(pumped) if pumped.more && !inbox.stopped() => {}
                                        Ok(_) => break,
                                        Err(reason) => {
                                            return End::Lost {
                                                reason,
                                                live: shown,
                                            };
                                        }
                                    }
                                }
                            }
                        }
                        Step::Changed { immediate } => {
                            shown |= matches!(phase, Phase::Live(_));
                            if immediate {
                                publish(&phase, sink);
                                publication.dirty = false;
                            } else {
                                publication.output(Instant::now());
                            }
                        }
                        Step::Exited(exit) => {
                            publish(&phase, sink);
                            publication.dirty = false;
                            publication.input_until = None;
                            sink(StreamEvent::Exited(exit));
                            exited = true;
                        }
                        Step::End(end) => {
                            publish(&phase, sink);
                            return match end {
                                End::Lost { reason, .. } => End::Lost {
                                    reason,
                                    live: shown,
                                },
                                other => other,
                            };
                        }
                    }
                }
            }
            Err(error) if matches!(error.kind(), ErrorKind::WouldBlock | ErrorKind::TimedOut) => {}
            Err(error) => {
                return End::Lost {
                    reason: format!("the terminal could not be read: {error}"),
                    live: shown,
                };
            }
        }
        if let Phase::Handshake(deadline) = phase
            && Instant::now() > deadline
        {
            return lost("the terminal did not welcome the connection".into());
        }
    }
}

/// A clean stream can publish the first output after live input early. There is no echo
/// identifier on the wire, so the opportunity expires after one ordinary interval.
#[derive(Default)]
struct Publication {
    last: Option<Instant>,
    dirty: bool,
    input_until: Option<Instant>,
}

impl Publication {
    fn input(&mut self, now: Instant, interval: Duration) {
        if !self.dirty && self.input_until.is_none_or(|until| now >= until) {
            self.input_until = Some(now + interval);
        }
    }

    fn output(&mut self, now: Instant) {
        if self.input_until.take().is_some_and(|until| now < until) {
            self.last = None;
        }
        self.dirty = true;
    }

    fn deadline(&self, interval: Duration, now: Instant) -> Option<Instant> {
        self.dirty
            .then(|| self.last.map_or(now, |last| last + interval))
    }
}

fn publish(phase: &Phase, sink: &impl Fn(StreamEvent)) {
    if let Phase::Live(screen) = phase {
        sink(StreamEvent::Screen(Arc::new(screen.frame())));
    }
}

enum Step {
    Continue,
    /// The screen changed; `immediate` publishes it now rather than at the next tick.
    Changed {
        immediate: bool,
    },
    /// The program ended; the connection stays for a relaunch on the kept terminal.
    Exited(Exit),
    End(End),
}

fn apply(
    message: ServerMessage,
    phase: &mut Phase,
    socket: &mut UnixStream,
    window: Option<Size>,
    history: usize,
) -> Step {
    let ended = |reason: &str| {
        Step::End(End::Lost {
            reason: reason.into(),
            live: false,
        })
    };
    match message {
        ServerMessage::Welcome { version, .. } => {
            if !matches!(phase, Phase::Handshake(_)) {
                return ended("the terminal welcomed the connection twice");
            }
            if version != VERSION {
                return Step::End(End::Over(StreamEvent::Refused(Refusal::Version)));
            }
            *phase = Phase::Asked;
            // While the viewer is typing, the window it typed in is still its window.
            let sent = window
                .map_or(Ok(()), |size| send(socket, &ClientMessage::Resize(size)))
                .and_then(|()| send(socket, &ClientMessage::Snapshot));
            match sent {
                Ok(()) => Step::Continue,
                Err(error) => Step::End(End::Lost {
                    reason: error,
                    live: false,
                }),
            }
        }
        ServerMessage::Refused(refusal) => Step::End(End::Over(StreamEvent::Refused(refusal))),
        // Core's controls share the socket but are not part of this stream.
        ServerMessage::Control(_) => Step::Continue,
        _ if matches!(phase, Phase::Handshake(_)) => ended("the terminal did not welcome first"),
        ServerMessage::Output(bytes) => {
            if let Phase::Live(screen) = phase {
                screen.feed(&bytes);
                Step::Changed { immediate: false }
            } else {
                // Before the snapshot starts, or inside one, output is superseded by it.
                Step::Continue
            }
        }
        ServerMessage::SnapshotStart => {
            *phase = Phase::Receiving(Vec::new());
            Step::Continue
        }
        ServerMessage::SnapshotData(bytes) => {
            if let Phase::Receiving(held) = phase {
                if held.len() + bytes.len() > SNAPSHOT_LIMIT {
                    return ended("the terminal sent a snapshot that is too large");
                }
                held.extend_from_slice(&bytes);
            }
            Step::Continue
        }
        ServerMessage::SnapshotEnd(size) => {
            if let Phase::Receiving(held) = phase {
                let screen = Screen::from_snapshot(size.cols, size.rows, history, held);
                *phase = Phase::Live(Box::new(screen));
                Step::Changed { immediate: true }
            } else {
                Step::Continue
            }
        }
        ServerMessage::Resized(size) => {
            if let Phase::Live(screen) = phase {
                screen.resize(size.cols, size.rows);
                Step::Changed { immediate: true }
            } else {
                Step::Continue
            }
        }
        ServerMessage::Exited(exit) => Step::Exited(exit),
        ServerMessage::Evicted(Eviction::TakenOver) => {
            Step::End(End::Over(StreamEvent::Evicted(Eviction::TakenOver)))
        }
        ServerMessage::Evicted(Eviction::TooSlow) => ended("the terminal could not keep up"),
    }
}

fn send(socket: &mut UnixStream, message: &ClientMessage) -> Result<(), String> {
    socket
        .write_all(&message.encode())
        .map_err(|error| format!("the terminal could not be written: {error}"))
}

#[cfg(test)]
pub(in crate::board) mod tests;
