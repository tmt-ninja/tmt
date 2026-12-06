use super::*;
use std::net::SocketAddr;

#[test]
fn response_drains_input_sent_after_its_fin_until_peer_eof() {
    let listener = TcpListener::bind((Ipv4Addr::LOCALHOST, 0)).unwrap();
    let mut peer = TcpStream::connect(listener.local_addr().unwrap()).unwrap();
    peer.set_read_timeout(Some(limits::RESPONSE)).unwrap();
    peer.set_write_timeout(Some(limits::RESPONSE)).unwrap();
    let (mut socket, _) = listener.accept().unwrap();
    socket.set_read_timeout(Some(limits::RESPONSE)).unwrap();
    let worker = thread::spawn(move || {
        response(&mut socket, &Reply::empty(429)).unwrap();
        socket.set_nonblocking(false).unwrap();
        assert_eq!(socket.read(&mut [0; 1]).unwrap(), 0, "input not drained");
    });
    let mut reply = String::new();
    peer.read_to_string(&mut reply).unwrap();
    assert!(reply.starts_with("HTTP/1.1 429"));
    assert!(reply.ends_with("\r\n\r\n{}"));
    // The server has already sent FIN; the request tail is intentionally late.
    peer.write_all(&vec![b'x'; limits::DRAIN_BYTES]).unwrap();
    peer.shutdown(Shutdown::Write).unwrap();
    worker.join().unwrap();
}

#[test]
fn target_grammar_isolates_prefixes() {
    for valid in [
        "/",
        "/r/ab/append",
        "/x/colab/",
        "/x/colab/app.js",
        "/p/abcd1234",
        "/p/abcd1234?open=1",
        "/p/abcd1234?a=b&c=d-e_f.g~h",
        // App routes carry opaque query values from the app or a redirected short link.
        "/colab/p/abcd1234?a=b",
        "/colab/pages/abcd?read=x&anchor=a-1",
        "/settings?a=b",
        "/colab/pages/abcd?read=tmt-session",
    ] {
        assert!(target(valid), "{valid}");
    }
    for invalid in [
        "",
        "r/x",
        "http://evil.invalid/",
        "/r/ab/append?x=1",
        "/r/ab/%61ppend",
        "/x/colab/../../r/ab/append",
        "/x/colab/./a",
        "/x//colab/",
        "/x/colab//a",
        "/x/colab/a#b",
        "/x\\colab",
        // App/short-link queries have a bounded byte grammar; other routes stay query-free.
        "/p/abcd1234?",
        "/p/abcd1234?a=b#c",
        "/p/abcd1234?a=b c",
        "/p/abcd1234?a=/../x",
        "/p/abcd1234?a=b;c",
        "/p/abcd1234?tmt-session=x",
        "/p/../r/ab/append?a=b",
        "/p//abcd?a=b",
        "/colab/pages/abcd?read=x&tmt-session=y",
        "/home?a=b",
        "/x/colab/?read=a",
        "/r/ab/x/colab/pages/abcd?open=a",
    ] {
        assert!(!target(invalid), "{invalid}");
    }
}

#[test]
fn app_query_values_are_opaque_escapes_and_keys_stay_plain() {
    for route in [
        "/",
        "/settings",
        "/remote/",
        "/colab/",
        "/colab/p/abcd",
        "/p/abcd",
    ] {
        for query in [
            "project=%5B%22blog%22%5D",
            // URLSearchParams over JSON project names: spaces use + and * stays literal.
            "project=%5B%22Q4+plan*%28a%29%21%7E%22%2C%22%E6%96%87%22%5D",
            "read=Q4+plan*",
            "project=%E6%96%87&shortcut=a-1",
            "read=%2f%2F%23%25%3D%26",
            "a=%2e",
            "a=%20",
            "a=%26tmt-session%3Dopaque",
            "a=",
        ] {
            let path = format!("{route}?{query}");
            assert!(target(&path), "{path}");
        }
        for query in [
            "a=%G1",
            "a=%4",
            "a=%",
            "a=x%",
            "a=%1G",
            "tmt%2Dsession=x",
            "%61=b",
            "a+b=x",
            "a*b=x",
            "tmt-session=x",
            "tmt-session=11111111-1111-4111-8111-111111111111",
            "a=b&tmt-session=x",
            "a=b=c",
            "a",
            "a=b&",
            "a=b&&c=d",
            "a=/x",
            "a=b#c",
        ] {
            let path = format!("{route}?{query}");
            assert!(!target(&path), "{path}");
        }
    }
    // Transport handoff keeps its own exact UUID grammar, outside app queries.
    assert!(target(
        "/r/ab/append?tmt-session=11111111-1111-4111-8111-111111111111"
    ));
    for path in [
        "/colab/a%2Fb",
        "/p/a%2Fb?x=y",
        "/r/ab/append?a=%20",
        "/x/colab/?a=%20",
    ] {
        assert!(!target(path), "{path}");
    }
}

/// Admits everything with an unbounded body, so only door-owned bounds apply.
struct Permissive;
impl Handler for Permissive {
    fn admit(&self, _: &Head<'_>) -> Result<usize, Reply> {
        Ok(usize::MAX)
    }
    fn handle(&self, _: Request, _: &mut TcpStream) -> Option<Reply> {
        Some(Reply::empty(200))
    }
}
fn head(addr: SocketAddr, size: usize) -> String {
    format!("POST /a HTTP/1.1\r\nHost: {addr}\r\nContent-Length: {size}\r\n\r\n")
}
fn wait_until(condition: impl Fn() -> bool) {
    let deadline = Instant::now() + std::time::Duration::from_secs(2);
    while !condition() {
        assert!(Instant::now() < deadline, "condition not reached");
        thread::sleep(std::time::Duration::from_millis(5));
    }
}

#[test]
fn door_clamps_handler_limits_and_bounds_in_flight_bodies() {
    let door = Door::bind(0).unwrap();
    let addr = door.socket_addr().unwrap();
    let budget = door.budget.clone();
    let stop = Arc::new(AtomicBool::new(false));
    let flag = Arc::clone(&stop);
    let server = thread::spawn(move || door.run(&flag, Arc::new(Permissive)).unwrap());
    let status = |stream: &mut TcpStream| {
        let mut reply = String::new();
        stream.read_to_string(&mut reply).unwrap();
        reply[9..12].parse::<u16>().unwrap()
    };
    let send = |text: &str| {
        let mut stream = TcpStream::connect(addr).unwrap();
        stream
            .set_read_timeout(Some(std::time::Duration::from_secs(8)))
            .unwrap();
        stream.write_all(text.as_bytes()).unwrap();
        stream
    };
    // Positive control: a small body passes the clamp and the budget.
    assert_eq!(status(&mut send(&format!("{}{{}}", head(addr, 2)))), 200);
    // The handler's unbounded limit is clamped to the door maximum.
    assert_eq!(status(&mut send(&head(addr, limits::BODY_BYTES + 1))), 413);
    // One large body holds its reservation while the next would exceed the budget.
    let large = limits::IN_FLIGHT_BODY_BYTES / 2 + 1;
    let first = send(&head(addr, large));
    wait_until(|| budget.0.load(Ordering::Acquire) == large);
    assert_eq!(status(&mut send(&head(addr, large))), 429);
    // Releasing the first request returns its bytes to the budget.
    drop(first);
    wait_until(|| budget.0.load(Ordering::Acquire) == 0);
    let second = send(&head(addr, large));
    wait_until(|| budget.0.load(Ordering::Acquire) == large);
    drop(second);
    wait_until(|| budget.0.load(Ordering::Acquire) == 0);
    stop.store(true, Ordering::Release);
    server.join().unwrap();
}

#[test]
fn object_http_accepts_one_satisfiable_byte_range() {
    use super::{ByteRange, byte_range};
    let range = |offset, len| Some(ByteRange { offset, len });
    assert_eq!(byte_range("bytes=1-3", 10), range(1, 3));
    assert_eq!(byte_range("bytes=9-", 10), range(9, 1));
    assert_eq!(byte_range("bytes=8-999", 10), range(8, 2));
    assert_eq!(byte_range("bytes=-3", 10), range(7, 3));
    assert_eq!(byte_range("bytes=-20", 10), range(0, 10));
    for invalid in [
        "bytes=9-8",
        "bytes=10-",
        "bytes=-0",
        "bytes=1-2,5-6",
        "bytes=+1-2",
    ] {
        assert_eq!(byte_range(invalid, 10), None, "{invalid}");
    }
    assert_eq!(byte_range("bytes=0-", 0), None);
}

/// Holds every handled request until released, so the door can be filled to its cap.
struct Gated(Arc<(std::sync::Mutex<bool>, std::sync::Condvar)>);
impl Handler for Gated {
    fn admit(&self, _: &Head<'_>) -> Result<usize, Reply> {
        Ok(usize::MAX)
    }
    fn handle(&self, _: Request, _: &mut TcpStream) -> Option<Reply> {
        let (open, released) = &*self.0;
        let mut open = open.lock().unwrap();
        while !*open {
            open = released.wait(open).unwrap();
        }
        Some(Reply::empty(200))
    }
}
struct Full {
    addr: SocketAddr,
    gate: Arc<(std::sync::Mutex<bool>, std::sync::Condvar)>,
    held: Vec<TcpStream>,
    stop: Arc<AtomicBool>,
    server: thread::JoinHandle<()>,
}
/// A door whose 32 workers are all busy.
fn full_door() -> Full {
    let door = Door::bind(0).unwrap();
    let addr = door.socket_addr().unwrap();
    let gate = Arc::new((std::sync::Mutex::new(false), std::sync::Condvar::new()));
    let stop = Arc::new(AtomicBool::new(false));
    let flag = Arc::clone(&stop);
    let handler = Arc::new(Gated(Arc::clone(&gate)));
    let server = thread::spawn(move || door.run(&flag, handler).unwrap());
    let held = (0..limits::SOCKETS).map(|_| connect(addr, true)).collect();
    // The 33rd request is refused only once all 32 are being handled.
    let mut probe = connect(addr, true);
    assert_eq!(reply_status(&mut probe), 429);
    Full {
        addr,
        gate,
        held,
        stop,
        server,
    }
}
impl Full {
    fn finish(self) {
        let (open, released) = &*self.gate;
        *open.lock().unwrap() = true;
        released.notify_all();
        for mut held in self.held {
            assert_eq!(reply_status(&mut held), 200);
        }
        self.stop.store(true, Ordering::Release);
        self.server.join().unwrap();
    }
}
/// Sends one empty request; `close` also ends the client's write half.
fn connect(addr: SocketAddr, close: bool) -> TcpStream {
    let mut stream = TcpStream::connect(addr).unwrap();
    stream
        .set_read_timeout(Some(std::time::Duration::from_secs(8)))
        .unwrap();
    stream.write_all(head(addr, 0).as_bytes()).unwrap();
    if close {
        stream.shutdown(Shutdown::Write).unwrap();
    }
    stream
}
/// The reply's status, or 0 when the door closed the connection without one.
fn reply_status(stream: &mut TcpStream) -> u16 {
    let mut reply = Vec::new();
    let _ = stream.read_to_end(&mut reply);
    std::str::from_utf8(&reply)
        .ok()
        .and_then(|text| text.get(9..12))
        .and_then(|code| code.parse().ok())
        .unwrap_or(0)
}

#[test]
fn finished_workers_free_their_slots_before_a_capacity_refusal() {
    let mut workers: Vec<Worker> = (0..limits::SOCKETS)
        .map(|_| {
            let listener = TcpListener::bind((Ipv4Addr::LOCALHOST, 0)).unwrap();
            Worker {
                socket: TcpStream::connect(listener.local_addr().unwrap()).unwrap(),
                handle: thread::spawn(|| {}),
            }
        })
        .collect();
    wait_until(|| workers.iter().all(|worker| worker.handle.is_finished()));
    reap(&mut workers).unwrap();
    assert!(workers.is_empty());
}

#[test]
fn a_refused_peer_that_stays_open_delays_no_other_refusal() {
    let full = full_door();
    // These peers never end their write half, so their drains run to the deadline.
    let stuck: Vec<_> = (0..3).map(|_| connect(full.addr, false)).collect();
    let started = Instant::now();
    let mut next = connect(full.addr, true);
    assert_eq!(reply_status(&mut next), 429);
    assert!(
        started.elapsed() < limits::RESPONSE / 2,
        "{:?}",
        started.elapsed()
    );
    drop(stuck);
    full.finish();
}

#[test]
fn a_full_refusal_queue_closes_new_refusals_at_once_and_stop_does_not_wait() {
    let full = full_door();
    // Fill the waiting set with answered peers that stay open, then the queue behind it.
    let mut stuck = Vec::new();
    for _ in 0..limits::QUEUED_REFUSALS {
        let mut peer = connect(full.addr, false);
        assert_eq!(reply_status(&mut peer), 429);
        stuck.push(peer);
    }
    for _ in 0..limits::QUEUED_REFUSALS {
        stuck.push(connect(full.addr, false));
    }
    let started = Instant::now();
    let mut next = connect(full.addr, true);
    // No reply is written: the socket is closed rather than queued or answered later.
    assert_eq!(reply_status(&mut next), 0);
    assert!(
        started.elapsed() < limits::RESPONSE / 2,
        "{:?}",
        started.elapsed()
    );
    // Stopping closes queued and waiting refusals without running out their deadlines.
    let stopped = Instant::now();
    full.finish();
    assert!(
        stopped.elapsed() < limits::RESPONSE,
        "{:?}",
        stopped.elapsed()
    );
    drop(stuck);
}

#[test]
fn a_body_is_admitted_only_at_its_exact_length() {
    let door = Door::bind(0).unwrap();
    let addr = door.socket_addr().unwrap();
    let stop = Arc::new(AtomicBool::new(false));
    let flag = Arc::clone(&stop);
    let server = thread::spawn(move || door.run(&flag, Arc::new(Permissive)).unwrap());
    let send = |head_size: usize, body: &[u8]| {
        let mut stream = TcpStream::connect(addr).unwrap();
        stream
            .set_read_timeout(Some(std::time::Duration::from_secs(8)))
            .unwrap();
        stream.write_all(head(addr, head_size).as_bytes()).unwrap();
        stream.write_all(body).unwrap();
        stream.shutdown(Shutdown::Write).unwrap();
        reply_status(&mut stream)
    };
    // A body larger than one read arrives whole.
    assert_eq!(send(200_000, &vec![b'x'; 200_000]), 200);
    // A tail beyond the declared length, or an early end, is refused.
    assert_eq!(send(2, b"{}x"), 400);
    assert_eq!(send(200_000, &vec![b'x'; 200_001]), 400);
    assert_eq!(send(10, b"{}"), 400);
    stop.store(true, Ordering::Release);
    server.join().unwrap();
}

#[test]
fn authority_lost_between_a_read_and_its_write_sends_nothing_of_that_chunk() {
    let listener = TcpListener::bind((Ipv4Addr::LOCALHOST, 0)).unwrap();
    let mut peer = TcpStream::connect(listener.local_addr().unwrap()).unwrap();
    let (mut socket, _) = listener.accept().unwrap();
    let reader = thread::spawn(move || {
        let mut all = Vec::new();
        let _ = peer.read_to_end(&mut all);
        all
    });
    let chunk = 32 * 1024u64;
    let lost = AtomicBool::new(false);
    let result = stream_response(
        &mut socket,
        200,
        &[],
        ByteRange {
            offset: 0,
            len: 3 * chunk,
        },
        Instant::now() + limits::RESPONSE,
        || !lost.load(Ordering::Acquire),
        |offset, bytes| {
            // Authority ends while the second chunk is being read from disk.
            if offset == chunk {
                lost.store(true, Ordering::Release);
            }
            bytes.fill(if offset == 0 { b'a' } else { b'b' });
            Ok(())
        },
    );
    assert_eq!(
        result.unwrap_err().kind(),
        std::io::ErrorKind::PermissionDenied
    );
    socket.shutdown(Shutdown::Both).unwrap();
    let sent = reader.join().unwrap();
    let body = &sent[sent.windows(4).position(|w| w == b"\r\n\r\n").unwrap() + 4..];
    assert_eq!(body.len() as u64, chunk, "only the first chunk was written");
    assert!(body.iter().all(|byte| *byte == b'a'));
}
