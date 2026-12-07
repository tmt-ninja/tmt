//! The stream thread against a fake supervisor that speaks `tmt_pty_protocol` on a Unix socket in a
//! private temporary directory. No tmux, no host server and no Core: the only peer is the test.
use super::*;
use std::{
    io::{Read, Write},
    os::unix::net::UnixListener,
    path::PathBuf,
    sync::atomic::AtomicU32,
    sync::mpsc,
};
use tmt_pty_protocol::{ClientMessage, ServerMessage};

const WAIT: Duration = Duration::from_secs(5);

static NEXT: AtomicU32 = AtomicU32::new(0);

/// Short waits for tests that exercise retries and paced output.
pub(in crate::board) fn quick() -> Timing {
    Timing {
        publish: Duration::from_millis(5),
        handshake: Duration::from_millis(400),
        backoff: Duration::from_millis(10),
        backoff_cap: Duration::from_millis(40),
        attempts: 3,
    }
}

pub(in crate::board) fn size(cols: u16, rows: u16) -> Size {
    Size::new(cols, rows).unwrap()
}

/// A listening socket in a directory of its own.
pub(in crate::board) struct Fake {
    listener: UnixListener,
    pub address: Address,
    dir: PathBuf,
}

impl Fake {
    pub fn new() -> Self {
        let dir = std::env::temp_dir().join(format!(
            "tmt-term-{}-{}",
            std::process::id(),
            NEXT.fetch_add(1, Ordering::Relaxed)
        ));
        std::fs::create_dir_all(&dir).unwrap();
        let socket = dir.join("s");
        let listener = UnixListener::bind(&socket).unwrap();
        Self {
            listener,
            address: Address {
                socket,
                pane: "p1".into(),
            },
            dir,
        }
    }

    pub fn accept(&self) -> Peer {
        let (socket, _) = self.listener.accept().unwrap();
        socket.set_read_timeout(Some(WAIT)).unwrap();
        Peer {
            socket,
            decoder: Decoder::new(),
        }
    }

    /// The viewer under test, with its events on a channel.
    fn viewer(&self, timing: Timing) -> (Stream, mpsc::Receiver<StreamEvent>) {
        self.viewer_keeping(timing, 0)
    }

    fn viewer_keeping(
        &self,
        timing: Timing,
        history: usize,
    ) -> (Stream, mpsc::Receiver<StreamEvent>) {
        let (events, received) = mpsc::channel();
        let stream = Stream::open_with(self.address.clone(), timing, history, move |event| {
            let _ = events.send(event);
        });
        (stream, received)
    }
}

impl Drop for Fake {
    fn drop(&mut self) {
        let _ = std::fs::remove_dir_all(&self.dir);
    }
}

pub(in crate::board) struct Peer {
    socket: UnixStream,
    decoder: Decoder,
}

impl Peer {
    fn receive(&mut self) -> Option<ClientMessage> {
        let mut buffer = [0; 4096];
        loop {
            if let Some(message) = self.decoder.frame::<ClientMessage>().unwrap() {
                return Some(message);
            }
            match self.socket.read(&mut buffer) {
                Ok(0) | Err(_) => return None,
                Ok(read) => self.decoder.push(&buffer[..read]).unwrap(),
            }
        }
    }

    pub fn expect(&mut self) -> ClientMessage {
        self.receive().expect("a frame from the viewer")
    }

    pub fn send(&mut self, message: ServerMessage) {
        self.socket.write_all(&message.encode()).unwrap();
    }

    /// Nothing more arrives within a moment.
    pub fn quiet(&mut self) -> bool {
        self.socket
            .set_read_timeout(Some(Duration::from_millis(150)))
            .unwrap();
        let quiet = self.receive().is_none();
        self.socket.set_read_timeout(Some(WAIT)).unwrap();
        quiet
    }

    /// Welcome, the viewer's `Snapshot`, and a snapshot of `bytes` at `size`.
    pub fn attach(&mut self, size: Size, bytes: &[u8]) {
        assert_eq!(self.expect(), ClientMessage::Hello { version: VERSION });
        self.send(ServerMessage::Welcome {
            version: VERSION,
            size,
        });
        assert_eq!(self.expect(), ClientMessage::Snapshot);
        self.send(ServerMessage::SnapshotStart);
        for chunk in bytes.chunks(7) {
            self.send(ServerMessage::SnapshotData(chunk.to_vec()));
        }
        self.send(ServerMessage::SnapshotEnd(size));
    }
}

fn next(events: &mpsc::Receiver<StreamEvent>) -> StreamEvent {
    events.recv_timeout(WAIT).expect("an event")
}

/// The next screen, skipping the connection notices.
fn screen(events: &mpsc::Receiver<StreamEvent>) -> Arc<Screenful> {
    loop {
        if let StreamEvent::Screen(frame) = next(events) {
            return frame;
        }
    }
}

/// Screens until one satisfies `done`.
fn screen_where(
    events: &mpsc::Receiver<StreamEvent>,
    done: impl Fn(&Screenful) -> bool,
) -> Arc<Screenful> {
    loop {
        let frame = screen(events);
        if done(&frame) {
            return frame;
        }
    }
}

#[test]
fn enqueue_makes_the_worker_descriptor_readable() {
    let (commands, received) = mpsc::channel();
    let (sender, mut receiver) = UnixStream::pair().unwrap();
    sender.set_nonblocking(true).unwrap();
    let stream = Stream {
        commands,
        wake: Some(sender),
        stop: Arc::new(AtomicBool::new(false)),
    };
    let readable = |socket: &UnixStream| {
        let mut ready = [PollFd::new(socket.as_fd(), PollFlags::POLLIN)];
        wait_ready(&mut ready, Some(Instant::now())).unwrap();
        is_ready(&ready[0])
    };
    assert!(!readable(&receiver));
    assert!(stream.input_at(1, b"x"));
    assert!(readable(&receiver));
    let Command::Input { attempt, bytes } = received.try_recv().unwrap() else {
        panic!("expected input on the command queue");
    };
    assert_eq!(attempt, Some(1));
    assert_eq!(bytes.as_slice(), b"x");

    receiver.read_exact(&mut [0]).unwrap();
    assert!(!readable(&receiver));
    stream.resize(size(12, 3));
    assert!(readable(&receiver));
}

#[test]
fn echo_to_live_input_bypasses_the_interval_once_and_passive_output_coalesces() {
    let fake = Fake::new();
    let (stream, events) = fake.viewer(Timing {
        publish: Duration::from_secs(3_600),
        ..quick()
    });
    let mut peer = fake.accept();
    let initial = size(12, 3);
    peer.attach(initial, b"ready");
    assert_eq!(screen(&events).row_text(0), "ready");

    // Earlier live output opened the publish window. The peer then waits for input.
    peer.send(ServerMessage::Output(b"\rfirst".to_vec()));
    assert_eq!(screen(&events).row_text(0), "first");
    assert!(stream.input_at(1, b"x"));
    assert_eq!(peer.expect(), ClientMessage::Input(b"x".to_vec()));
    peer.send(ServerMessage::Output(b"\recho!".to_vec()));
    assert_eq!(screen(&events).row_text(0), "echo!");

    // A burst inside the cap should not queue intermediate screens.
    // The resize publication must contain all the output that preceded it.
    for line in 0..128 {
        peer.send(ServerMessage::Output(
            format!("\rline {line:03}").into_bytes(),
        ));
    }
    peer.send(ServerMessage::Resized(size(14, 3)));
    let frame = screen(&events);
    assert_eq!((frame.cols, frame.rows), (14, 3));
    assert_eq!(frame.row_text(0), "line 127");
}

#[test]
fn publication_deadline_is_anchored_to_the_last_live_publication() {
    let first = Instant::now();
    let interval = Duration::from_millis(33);
    let later = first + Duration::from_millis(10);
    let mut publication = Publication::default();
    assert_eq!(publication.deadline(interval, first), None);
    publication.output(first);
    assert_eq!(publication.deadline(interval, first), Some(first));

    publication.last = Some(first);
    assert_eq!(
        publication.deadline(interval, later),
        Some(first + interval)
    );
    assert_eq!(
        publication.deadline(interval, first + interval * 2),
        Some(first + interval)
    );
}

#[test]
fn input_cannot_extend_an_early_publish_opportunity_or_speed_up_pending_output() {
    let first = Instant::now();
    let interval = Duration::from_millis(33);
    let input = first + Duration::from_millis(1);
    let mut publication = Publication {
        last: Some(first),
        ..Publication::default()
    };
    publication.input(input, interval);
    publication.input(input + Duration::from_millis(3), interval);
    assert_eq!(publication.input_until, Some(input + interval));

    let late_output = input + interval;
    publication.output(late_output);
    assert_eq!(
        publication.deadline(interval, late_output),
        Some(first + interval)
    );
    assert_eq!(publication.input_until, None);

    publication.input(late_output, interval);
    publication.output(late_output);
    assert_eq!(
        publication.deadline(interval, late_output),
        Some(first + interval)
    );
}

#[test]
fn the_snapshot_is_the_first_screen_and_live_output_lands_on_top_of_it() {
    let fake = Fake::new();
    let (_stream, events) = fake.viewer(quick());
    let mut peer = fake.accept();
    assert_eq!(next(&events), StreamEvent::Connecting { attempt: 1 });
    peer.attach(size(20, 4), b"\x1b[1mhello\x1b[0m\r\nsecond");
    let first = screen(&events);
    assert_eq!(first.row_text(0), "hello");
    assert_eq!(first.row_text(1), "second");
    assert!(first.cell(0, 0).unwrap().attr.bold);
    peer.send(ServerMessage::Output(b"\x1b[3;1Hthird".to_vec()));
    let live = screen_where(&events, |frame| frame.row_text(2) == "third");
    assert_eq!(
        live.row_text(0),
        "hello",
        "the snapshot is still under the output"
    );
}

#[test]
fn output_that_comes_before_the_snapshot_is_superseded_by_it() {
    let fake = Fake::new();
    let (_stream, events) = fake.viewer(quick());
    let mut peer = fake.accept();
    assert_eq!(peer.expect(), ClientMessage::Hello { version: VERSION });
    peer.send(ServerMessage::Welcome {
        version: VERSION,
        size: size(10, 2),
    });
    assert_eq!(peer.expect(), ClientMessage::Snapshot);
    peer.send(ServerMessage::Output(b"stale".to_vec()));
    peer.send(ServerMessage::SnapshotStart);
    peer.send(ServerMessage::SnapshotData(b"fresh".to_vec()));
    peer.send(ServerMessage::SnapshotEnd(size(10, 2)));
    let frame = screen(&events);
    assert_eq!(frame.row_text(0), "fresh");
}

#[test]
fn a_second_snapshot_start_discards_one_that_was_not_finished() {
    let fake = Fake::new();
    let (_stream, events) = fake.viewer(quick());
    let mut peer = fake.accept();
    assert_eq!(peer.expect(), ClientMessage::Hello { version: VERSION });
    peer.send(ServerMessage::Welcome {
        version: VERSION,
        size: size(10, 2),
    });
    assert_eq!(peer.expect(), ClientMessage::Snapshot);
    peer.send(ServerMessage::SnapshotStart);
    peer.send(ServerMessage::SnapshotData(b"half".to_vec()));
    peer.send(ServerMessage::SnapshotStart);
    peer.send(ServerMessage::SnapshotData(b"whole".to_vec()));
    peer.send(ServerMessage::SnapshotEnd(size(10, 2)));
    assert_eq!(screen(&events).row_text(0), "whole");
}

#[test]
fn the_size_in_force_is_the_one_the_snapshot_and_resized_report() {
    let fake = Fake::new();
    let (_stream, events) = fake.viewer(quick());
    let mut peer = fake.accept();
    peer.attach(size(12, 3), b"abc");
    let first = screen(&events);
    assert_eq!((first.cols, first.rows), (12, 3));
    peer.send(ServerMessage::Resized(size(30, 5)));
    let resized = screen_where(&events, |frame| frame.cols == 30);
    assert_eq!((resized.cols, resized.rows), (30, 5));
    assert_eq!(resized.row_text(0), "abc");
}

#[test]
fn a_viewer_that_only_watches_never_sends_resize_or_take_sole() {
    let fake = Fake::new();
    let (stream, events) = fake.viewer(quick());
    let mut peer = fake.accept();
    peer.attach(size(10, 2), b"x");
    screen(&events);
    peer.send(ServerMessage::Resized(size(40, 10)));
    screen_where(&events, |frame| frame.cols == 40);
    drop(stream);
    // `attach` saw Hello and Snapshot; after that the viewer sent nothing but its Detach.
    let mut sent = Vec::new();
    while let Some(message) = peer.receive() {
        sent.push(message);
    }
    assert_eq!(sent, vec![ClientMessage::Detach]);
}

#[test]
fn input_and_resize_reach_the_program_in_order_and_input_is_cut_to_frames() {
    let fake = Fake::new();
    let (stream, events) = fake.viewer(quick());
    let mut peer = fake.accept();
    peer.attach(size(10, 2), b"x");
    screen(&events);
    stream.resize(size(33, 7));
    stream.input(b"ls\r");
    let big = vec![b'a'; MAX_INPUT + 10];
    stream.input(&big);
    assert_eq!(peer.expect(), ClientMessage::Resize(size(33, 7)));
    assert_eq!(peer.expect(), ClientMessage::Input(b"ls\r".to_vec()));
    assert_eq!(peer.expect(), ClientMessage::Input(vec![b'a'; MAX_INPUT]));
    assert_eq!(peer.expect(), ClientMessage::Input(vec![b'a'; 10]));
}

#[test]
fn a_paste_is_never_cut_through_a_character() {
    let text = "é".repeat(MAX_INPUT);
    let chunks = input_chunks(text.as_bytes());
    assert!(chunks.iter().all(|chunk| chunk.len() <= MAX_INPUT));
    assert_eq!(chunks.concat(), text.as_bytes());
    for chunk in chunks {
        assert!(
            std::str::from_utf8(chunk).is_ok(),
            "a whole character at each end"
        );
    }
    assert!(input_chunks(b"").is_empty());
}

#[test]
fn member_input_is_refused_until_the_first_screen_then_arrives_in_order() {
    let fake = Fake::new();
    let (stream, events) = fake.viewer(Timing {
        handshake: WAIT,
        ..quick()
    });
    let mut peer = fake.accept();
    assert_eq!(next(&events), StreamEvent::Connecting { attempt: 1 });
    assert_eq!(peer.expect(), ClientMessage::Hello { version: VERSION });
    assert!(stream.input_at(1, b"before welcome"));
    assert_eq!(next(&events), StreamEvent::InputNotSent);

    let size = size(10, 2);
    peer.send(ServerMessage::Welcome {
        version: VERSION,
        size,
    });
    assert_eq!(peer.expect(), ClientMessage::Snapshot);
    peer.send(ServerMessage::SnapshotStart);
    assert!(stream.input_at(1, b"before screen"));
    assert_eq!(next(&events), StreamEvent::InputNotSent);

    peer.send(ServerMessage::SnapshotEnd(size));
    screen(&events);
    assert!(stream.input_at(1, b"ls\r"));
    let paste = b"\x1b[200~lines\x1b[201~";
    assert!(stream.input_at(1, paste));
    assert_eq!(peer.expect(), ClientMessage::Input(b"ls\r".to_vec()));
    assert_eq!(peer.expect(), ClientMessage::Input(paste.to_vec()));
    // The two live inputs were the only Input frames on this socket.
    assert!(peer.quiet());
}

#[test]
fn member_input_from_the_old_attempt_never_reaches_the_new_connection() {
    let fake = Fake::new();
    let (stream, events) = fake.viewer(quick());
    let mut old = fake.accept();
    old.attach(size(10, 2), b"old");
    screen(&events);
    drop(old);

    let mut new = fake.accept();
    assert_eq!(next(&events), StreamEvent::Connecting { attempt: 2 });
    new.attach(size(10, 2), b"new");
    screen(&events);
    assert!(stream.input_at(1, b"stale"));
    assert!(stream.input_at(2, b"current"));
    assert_eq!(new.expect(), ClientMessage::Input(b"current".to_vec()));
    assert_eq!(next(&events), StreamEvent::InputNotSent);
}

#[test]
fn a_lost_connection_reconnects_with_a_new_hello_and_a_new_snapshot() {
    let fake = Fake::new();
    let (_stream, events) = fake.viewer(quick());
    let mut first = fake.accept();
    first.attach(size(10, 2), b"before");
    assert_eq!(screen(&events).row_text(0), "before");
    drop(first);
    let mut second = fake.accept();
    second.attach(size(10, 2), b"after");
    let again = screen_where(&events, |frame| frame.row_text(0) == "after");
    assert_eq!(again.row_text(0), "after");
}

#[test]
fn a_reconnect_asks_for_the_frames_window_before_the_snapshot() {
    let fake = Fake::new();
    let (stream, events) = fake.viewer(quick());
    let mut first = fake.accept();
    first.attach(size(10, 2), b"x");
    screen(&events);
    stream.resize(size(50, 9));
    assert_eq!(first.expect(), ClientMessage::Resize(size(50, 9)));
    drop(first);
    let mut second = fake.accept();
    assert_eq!(second.expect(), ClientMessage::Hello { version: VERSION });
    second.send(ServerMessage::Welcome {
        version: VERSION,
        size: size(50, 9),
    });
    assert_eq!(second.expect(), ClientMessage::Resize(size(50, 9)));
    assert_eq!(second.expect(), ClientMessage::Snapshot);
}

#[test]
fn a_viewer_evicted_for_being_too_slow_comes_back_and_one_taken_over_does_not() {
    let fake = Fake::new();
    let (_stream, events) = fake.viewer(quick());
    let mut first = fake.accept();
    first.attach(size(10, 2), b"slow");
    screen(&events);
    first.send(ServerMessage::Evicted(Eviction::TooSlow));
    let mut second = fake.accept();
    second.attach(size(10, 2), b"back");
    screen_where(&events, |frame| frame.row_text(0) == "back");
    second.send(ServerMessage::Evicted(Eviction::TakenOver));
    loop {
        match next(&events) {
            StreamEvent::Evicted(Eviction::TakenOver) => break,
            StreamEvent::Screen(_) | StreamEvent::Connecting { .. } => {}
            other => panic!("unexpected {other:?}"),
        }
    }
    fake.listener.set_nonblocking(true).unwrap();
    thread::sleep(Duration::from_millis(150));
    assert!(fake.listener.accept().is_err(), "no third connection");
}

#[test]
fn a_kept_terminal_stays_connected_after_the_exit_and_shows_the_relaunched_program() {
    let fake = Fake::new();
    let (_stream, events) = fake.viewer(quick());
    let mut peer = fake.accept();
    peer.attach(size(10, 2), b"one");
    screen(&events);
    peer.send(ServerMessage::Exited(Exit::Code(0)));
    loop {
        match next(&events) {
            StreamEvent::Exited(exit) => {
                assert_eq!(exit, Exit::Code(0));
                break;
            }
            StreamEvent::Screen(_) => {}
            other => panic!("unexpected {other:?}"),
        }
    }
    // A relaunch on the kept terminal: its output follows on the same connection.
    peer.send(ServerMessage::Output(b"\r\ntwo".to_vec()));
    loop {
        match next(&events) {
            StreamEvent::Screen(frame) if frame.row_text(1) == "two" => break,
            StreamEvent::Screen(_) => {}
            other => panic!("unexpected {other:?}"),
        }
    }
    fake.listener.set_nonblocking(true).unwrap();
    assert!(fake.listener.accept().is_err(), "no second connection");
}

#[test]
fn the_program_ending_is_reported_with_its_exit_and_an_older_supervisors_close_ends_the_stream() {
    let fake = Fake::new();
    let (_stream, events) = fake.viewer(quick());
    let mut peer = fake.accept();
    peer.attach(size(10, 2), b"bye");
    screen(&events);
    peer.send(ServerMessage::Output(b"!".to_vec()));
    peer.send(ServerMessage::Exited(Exit::Code(3)));
    // A supervisor from before kept terminals closes after `Exited`.
    drop(peer);
    let mut last_screen = None;
    loop {
        match next(&events) {
            StreamEvent::Screen(frame) => last_screen = Some(frame),
            StreamEvent::Exited(exit) => {
                assert_eq!(exit, Exit::Code(3));
                break;
            }
            other => panic!("unexpected {other:?}"),
        }
    }
    assert_eq!(
        last_screen.unwrap().row_text(0),
        "bye!",
        "output that arrived before the exit is shown"
    );
    assert!(
        events.recv_timeout(Duration::from_millis(100)).is_err(),
        "nothing follows"
    );
    fake.listener.set_nonblocking(true).unwrap();
    assert!(
        fake.listener.accept().is_err(),
        "the viewer does not reconnect"
    );
}

#[test]
fn a_refused_connection_says_why_and_does_not_retry() {
    let fake = Fake::new();
    let (_stream, events) = fake.viewer(quick());
    let mut peer = fake.accept();
    assert_eq!(peer.expect(), ClientMessage::Hello { version: VERSION });
    peer.send(ServerMessage::Refused(Refusal::Owner));
    loop {
        match next(&events) {
            StreamEvent::Refused(Refusal::Owner) => break,
            StreamEvent::Connecting { .. } => {}
            other => panic!("unexpected {other:?}"),
        }
    }
    fake.listener.set_nonblocking(true).unwrap();
    thread::sleep(Duration::from_millis(100));
    assert!(fake.listener.accept().is_err());
}

#[test]
fn a_stream_that_cannot_be_reached_is_lost_after_the_allowed_tries() {
    let fake = Fake::new();
    let address = fake.address.clone();
    drop(fake);
    let (events, received) = mpsc::channel();
    let _stream = Stream::open_with(address, quick(), 0, move |event| {
        let _ = events.send(event);
    });
    let mut attempts = 0;
    loop {
        match next(&received) {
            StreamEvent::Connecting { attempt } => attempts = attempt,
            StreamEvent::Lost(reason) => {
                assert!(reason.contains("could not reach"), "{reason}");
                break;
            }
            other => panic!("unexpected {other:?}"),
        }
    }
    assert_eq!(attempts, 4, "the first try and three retries");
}

#[test]
fn a_connection_that_is_never_welcomed_is_dropped_and_retried() {
    let fake = Fake::new();
    let (_stream, events) = fake.viewer(quick());
    let _silent = fake.accept();
    let mut second = fake.accept();
    second.attach(size(10, 2), b"ok");
    assert_eq!(screen(&events).row_text(0), "ok");
}

#[test]
fn a_frame_the_protocol_does_not_allow_ends_the_connection_and_it_comes_back() {
    let fake = Fake::new();
    let (_stream, events) = fake.viewer(quick());
    let mut first = fake.accept();
    assert_eq!(first.expect(), ClientMessage::Hello { version: VERSION });
    first.socket.write_all(&[0x7f, 0, 0, 0, 0]).unwrap();
    let mut second = fake.accept();
    second.attach(size(10, 2), b"again");
    assert_eq!(screen(&events).row_text(0), "again");
}

#[test]
fn dropping_the_stream_detaches_and_ends_the_thread() {
    let fake = Fake::new();
    let (stream, events) = fake.viewer(quick());
    let mut peer = fake.accept();
    peer.attach(size(10, 2), b"x");
    screen(&events);
    drop(stream);
    loop {
        match peer.receive() {
            Some(ClientMessage::Detach) => break,
            Some(_) => {}
            None => panic!("closed without a Detach"),
        }
    }
    // The sink is dropped with the thread, which closes the channel.
    loop {
        match events.recv_timeout(WAIT) {
            Err(mpsc::RecvTimeoutError::Disconnected) => break,
            Err(mpsc::RecvTimeoutError::Timeout) => panic!("the thread did not end"),
            Ok(_) => {}
        }
    }
}

#[test]
fn a_busy_program_is_published_at_the_publish_rate_not_per_frame() {
    let fake = Fake::new();
    let timing = Timing {
        publish: Duration::from_millis(80),
        ..quick()
    };
    let (_stream, events) = fake.viewer(timing);
    let mut peer = fake.accept();
    peer.attach(size(20, 2), b"x");
    screen(&events);
    for _ in 0..200 {
        peer.send(ServerMessage::Output(b"y".to_vec()));
    }
    thread::sleep(Duration::from_millis(200));
    let mut screens = 0;
    while let Ok(event) = events.try_recv() {
        screens += usize::from(matches!(event, StreamEvent::Screen(_)));
    }
    assert!(
        (1..=4).contains(&screens),
        "200 output frames came out as {screens} screens"
    );
}

#[test]
fn the_reader_scrolls_back_at_once_and_typing_returns_to_the_live_screen_first() {
    use tmt_tui::components::terminal::Scroll;
    let fake = Fake::new();
    let (stream, events) = fake.viewer_keeping(quick(), 50);
    let mut peer = fake.accept();
    peer.attach(size(10, 2), b"");
    screen(&events);
    let lines: String = (1..=6).map(|line| format!("line {line}\r\n")).collect();
    peer.send(ServerMessage::Output(lines.into_bytes()));
    screen_where(&events, |frame| frame.row_text(0) == "line 6");

    stream.scroll(Scroll::Back(2));
    let back = screen_where(&events, |frame| frame.scrolled == 2);
    assert_eq!(back.row_text(0), "line 4");
    assert_eq!(back.cursor, None);

    // Output while scrolled keeps the reader's lines in view.
    peer.send(ServerMessage::Output(b"line 7\r\n".to_vec()));
    let kept = screen_where(&events, |frame| frame.scrolled == 3);
    assert_eq!(kept.row_text(0), "line 4");

    // Typing goes to the program and the view returns to the live screen.
    stream.input(b"x");
    assert_eq!(peer.expect(), ClientMessage::Input(b"x".to_vec()));
    let live = screen_where(&events, |frame| frame.scrolled == 0);
    assert_eq!(live.row_text(0), "line 7");
}
