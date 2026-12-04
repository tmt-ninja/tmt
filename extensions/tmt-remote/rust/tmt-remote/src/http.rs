//! Bounded loopback HTTP workers, relocated from the colab door.
//! The door owns sockets, strict framing, Host admission, bounds and shutdown;
//! a [`Handler`] owns routes, Origin policy and authority.
use crate::{error::RemoteError, limits};
use nix::poll::{PollFd, PollFlags, poll};
use std::{
    collections::BTreeSet,
    io::{Read, Write},
    net::{Ipv4Addr, Shutdown, SocketAddr, TcpListener, TcpStream},
    os::fd::AsFd,
    sync::{
        Arc,
        atomic::{AtomicBool, AtomicUsize, Ordering},
        mpsc::{SyncSender, TrySendError, sync_channel},
    },
    thread::{self, JoinHandle},
    time::Instant,
};

/// Framed request head, offered to the handler before any body byte is read.
pub struct Head<'a> {
    pub method: &'a str,
    pub path: &'a str,
    pub origin: Option<&'a str>,
    pub cookie: Option<&'a str>,
    pub content_type: Option<&'a str>,
    pub content_length: Option<usize>,
    pub upgrade: bool,
}
pub struct Request {
    pub method: String,
    pub path: String,
    pub origin: Option<String>,
    pub cookie: Option<String>,
    pub upgrade: bool,
    /// Every admitted header with a lowercase name, in arrival order.
    pub headers: Vec<(String, String)>,
    pub body: Vec<u8>,
    /// Held until the request is dropped, so handling counts against the budget.
    _reserved: Reservation,
}
/// Door-wide in-flight body budget shared by all workers.
#[derive(Clone, Default)]
struct Budget(Arc<AtomicUsize>);
struct Reservation {
    budget: Budget,
    bytes: usize,
}
impl Budget {
    fn reserve(&self, bytes: usize) -> Option<Reservation> {
        self.0
            .fetch_update(Ordering::AcqRel, Ordering::Acquire, |used| {
                used.checked_add(bytes)
                    .filter(|total| *total <= limits::IN_FLIGHT_BODY_BYTES)
            })
            .ok()?;
        Some(Reservation {
            budget: self.clone(),
            bytes,
        })
    }
}
impl Drop for Reservation {
    fn drop(&mut self) {
        self.budget.0.fetch_sub(self.bytes, Ordering::AcqRel);
    }
}
/// One complete reply. The door adds framing headers and fills any absent
/// [`SECURITY_DEFAULTS`]; the reply's own headers (for example a mounted
/// extension's CSP) are never overridden.
pub struct Reply {
    pub status: u16,
    /// Lowercase names; framing headers are owned by the door.
    pub headers: Vec<(String, String)>,
    pub body: Vec<u8>,
}
pub const SECURITY_DEFAULTS: [(&str, &str); 4] = [
    ("cache-control", "no-store"),
    (
        "content-security-policy",
        "default-src 'none'; base-uri 'none'; frame-ancestors 'none'",
    ),
    ("referrer-policy", "no-referrer"),
    ("x-content-type-options", "nosniff"),
];
/// Hop-by-hop and framing headers the door writes itself.
pub const FRAMING: [&str; 5] = [
    "connection",
    "content-length",
    "keep-alive",
    "transfer-encoding",
    "upgrade",
];
impl Reply {
    /// Delivery-only refusal: the status reports framing, never authority.
    pub fn empty(status: u16) -> Self {
        Self {
            status,
            headers: vec![("content-type".into(), "application/json".into())],
            body: b"{}".to_vec(),
        }
    }
}
/// Application owns routes and authority. The door admits framing and Host first.
pub trait Handler: Send + Sync {
    /// Display-only declaration lookup for a root app query; never widens its byte grammar.
    fn extra_app_route(&self, _path: &str) -> bool {
        false
    }
    /// Admit a head and return its body limit, or refuse before reading the body.
    fn admit(&self, head: &Head<'_>) -> Result<usize, Reply>;
    /// Return a reply for the door to write, or `None` after taking over the
    /// client socket (an upgraded tunnel). Door shutdown closes that socket.
    fn handle(&self, request: Request, client: &mut TcpStream) -> Option<Reply>;
    /// Called once when the door stops, before its workers are joined, to end
    /// anything the handler took over.
    fn shutdown(&self) {}
    fn maintain(&self) -> Result<(), RemoteError> {
        Ok(())
    }
}

pub struct Door {
    listener: TcpListener,
    /// Exact `http://127.0.0.1:<port>` origin; also the only admitted Host authority.
    pub origin: String,
    host: String,
    budget: Budget,
}
struct Worker {
    socket: TcpStream,
    handle: JoinHandle<()>,
}
/// Join finished workers so their slots are free again.
fn reap(workers: &mut Vec<Worker>) -> Result<(), RemoteError> {
    for i in (0..workers.len()).rev() {
        if workers[i].handle.is_finished() {
            workers
                .swap_remove(i)
                .handle
                .join()
                .map_err(|_| worker_failure())?;
        }
    }
    Ok(())
}
/// Capacity refusals are answered by one thread, never by the accept loop. The reply is
/// written at once; the thread then waits for each refused peer's EOF together, with the
/// same deadline and drain budget as any reply, so a peer that keeps its connection open
/// delays no accept and no other refusal. Queue and waiting set are both bounded; beyond
/// them a refused socket is closed at once.
struct Refusals {
    queue: Option<SyncSender<TcpStream>>,
    stopping: Arc<AtomicBool>,
    handle: JoinHandle<()>,
}
struct Draining {
    socket: TcpStream,
    deadline: Instant,
    budget: usize,
}
impl Refusals {
    fn start() -> std::io::Result<Self> {
        let (queue, sockets) = sync_channel::<TcpStream>(limits::QUEUED_REFUSALS);
        let stopping = Arc::new(AtomicBool::new(false));
        let stop = Arc::clone(&stopping);
        let handle = thread::Builder::new()
            .name("remote-http-refuse".into())
            .spawn(move || refuse_until_stopped(&sockets, &stop))?;
        Ok(Self {
            queue: Some(queue),
            stopping,
            handle,
        })
    }
    fn refuse(&self, socket: TcpStream) {
        let queue = self.queue.as_ref().expect("refusals run until stop");
        if let Err(TrySendError::Full(socket) | TrySendError::Disconnected(socket)) =
            queue.try_send(socket)
        {
            let _ = socket.shutdown(Shutdown::Both);
        }
    }
    /// Sockets still queued or draining are closed without waiting.
    fn stop(mut self) -> bool {
        self.stopping.store(true, Ordering::Release);
        self.queue = None;
        self.handle.join().is_err()
    }
}
fn refuse_until_stopped(sockets: &std::sync::mpsc::Receiver<TcpStream>, stop: &AtomicBool) {
    let mut draining: Vec<Draining> = Vec::new();
    while !stop.load(Ordering::Acquire) {
        // Take new refusals only while the waiting set has room; the queue holds the rest.
        while draining.len() < limits::QUEUED_REFUSALS {
            let next = if draining.is_empty() {
                sockets
                    .recv_timeout(REFUSAL_TICK)
                    .map_err(|e| e == std::sync::mpsc::RecvTimeoutError::Disconnected)
            } else {
                sockets
                    .try_recv()
                    .map_err(|e| e == std::sync::mpsc::TryRecvError::Disconnected)
            };
            match next {
                Ok(socket) => draining.extend(refusal(socket)),
                Err(true) if draining.is_empty() => return,
                Err(_) => break,
            }
        }
        if draining.is_empty() {
            continue;
        }
        let mut events: Vec<PollFd<'_>> = draining
            .iter()
            .map(|d| PollFd::new(d.socket.as_fd(), PollFlags::POLLIN))
            .collect();
        let _ = poll(&mut events, REFUSAL_TICK.as_millis() as u16);
        drop(events);
        let now = Instant::now();
        draining.retain_mut(|d| now < d.deadline && drain(d));
    }
}
/// Write the 429 and half-close; the peer's EOF is then awaited with the others.
fn refusal(mut socket: TcpStream) -> Option<Draining> {
    let deadline = Instant::now() + limits::RESPONSE;
    let reply = Reply::empty(429);
    let head = head(reply.status, &reply.headers, Some(reply.body.len()));
    write_response_bytes(&mut socket, head.as_bytes(), deadline, || true).ok()?;
    write_response_bytes(&mut socket, &reply.body, deadline, || true).ok()?;
    socket.shutdown(Shutdown::Write).ok()?;
    socket.set_nonblocking(true).ok()?;
    Some(Draining {
        socket,
        deadline,
        budget: limits::DRAIN_BYTES,
    })
}
/// Discard what is readable now; keep waiting only while the peer has not sent EOF.
fn drain(draining: &mut Draining) -> bool {
    let mut discarded = [0; 1024];
    while draining.budget != 0 {
        let size = draining.budget.min(discarded.len());
        match draining.socket.read(&mut discarded[..size]) {
            Ok(0) => return false,
            Ok(n) => draining.budget -= n,
            Err(e) if e.kind() == std::io::ErrorKind::Interrupted => {}
            Err(e) if e.kind() == std::io::ErrorKind::WouldBlock => return true,
            Err(_) => return false,
        }
    }
    false
}
/// How long the refusal thread sleeps between checks of its queue and waiting peers.
const REFUSAL_TICK: std::time::Duration = std::time::Duration::from_millis(10);

impl Door {
    pub fn bind(port: u16) -> Result<Self, RemoteError> {
        let listener = TcpListener::bind((Ipv4Addr::LOCALHOST, port)).map_err(|error| {
            if error.kind() == std::io::ErrorKind::AddrInUse {
                RemoteError::new(
                    "REMOTE_PORT_BUSY",
                    &format!("Loopback port {port} is busy; choose another with --port, or use --port 0 for a free port."),
                )
            } else {
                error.into()
            }
        })?;
        listener.set_nonblocking(true)?;
        let host = listener.local_addr()?.to_string();
        Ok(Self {
            listener,
            origin: format!("http://{host}"),
            host,
            budget: Budget::default(),
        })
    }
    pub fn socket_addr(&self) -> std::io::Result<SocketAddr> {
        self.listener.local_addr()
    }
    /// Serve until `stop`; shutdown closes retained sockets before joining workers.
    pub fn run(self, stop: &AtomicBool, handler: Arc<dyn Handler>) -> Result<(), RemoteError> {
        let mut workers: Vec<Worker> = Vec::new();
        let refusals = Refusals::start()?;
        let result = (|| -> Result<(), RemoteError> {
            while !stop.load(Ordering::Acquire) {
                handler.maintain()?;
                reap(&mut workers)?;
                let mut events = [PollFd::new(self.listener.as_fd(), PollFlags::POLLIN)];
                match poll(&mut events, 100u16) {
                    Ok(_) => {}
                    Err(nix::errno::Errno::EINTR) => continue,
                    Err(e) => return Err(std::io::Error::from(e).into()),
                }
                for _ in 0..limits::SOCKETS {
                    let (mut socket, _) = match self.listener.accept() {
                        Ok(c) => c,
                        Err(e) if e.kind() == std::io::ErrorKind::WouldBlock => break,
                        Err(e) if e.kind() == std::io::ErrorKind::Interrupted => continue,
                        Err(e) => return Err(e.into()),
                    };
                    if stop.load(Ordering::Acquire) {
                        break;
                    }
                    socket.set_nonblocking(false)?;
                    if workers.len() == limits::SOCKETS {
                        // Workers that finished during this batch free their slots first.
                        reap(&mut workers)?;
                    }
                    if workers.len() == limits::SOCKETS {
                        refusals.refuse(socket);
                        continue;
                    }
                    let retained = socket.try_clone()?;
                    let host = self.host.clone();
                    let budget = self.budget.clone();
                    let handler = Arc::clone(&handler);
                    let handle =
                        thread::Builder::new()
                            .name("remote-http".into())
                            .spawn(move || {
                                let reply =
                                    match acquire(&mut socket, &host, &budget, handler.as_ref()) {
                                        Ok(request) => handler.handle(request, &mut socket),
                                        Err(reply) => Some(reply),
                                    };
                                if let Some(reply) = reply {
                                    let _ = response(&mut socket, &reply);
                                }
                            })?;
                    workers.push(Worker {
                        socket: retained,
                        handle,
                    });
                }
            }
            Ok(())
        })();
        drop(self.listener);
        let mut panicked = refusals.stop();
        handler.shutdown();
        // Close retained handles before joining, interrupting blocked reads/writes.
        for worker in &workers {
            let _ = worker.socket.shutdown(Shutdown::Both);
        }
        for worker in workers {
            panicked |= worker.handle.join().is_err();
        }
        if panicked {
            return Err(worker_failure());
        }
        result
    }
}
fn worker_failure() -> RemoteError {
    RemoteError::new("REMOTE_IO", "HTTP worker cleanup failed.")
}
/// Serialize a response head with door-owned framing and absent security defaults.
pub fn head(status: u16, headers: &[(String, String)], length: Option<usize>) -> String {
    let mut text = format!("HTTP/1.1 {status} Response\r\n");
    for (name, value) in headers {
        if !FRAMING.contains(&name.as_str()) {
            text.push_str(&format!("{name}: {value}\r\n"));
        }
    }
    for (name, value) in SECURITY_DEFAULTS {
        if !headers.iter().any(|(present, _)| present == name) {
            text.push_str(&format!("{name}: {value}\r\n"));
        }
    }
    match length {
        Some(_) if status == 304 => text.push_str("connection: close\r\n\r\n"),
        Some(length) => text.push_str(&format!(
            "content-length: {length}\r\nconnection: close\r\n\r\n"
        )),
        None => text.push_str("connection: upgrade\r\nupgrade: websocket\r\n\r\n"),
    }
    text
}
fn response(socket: &mut TcpStream, reply: &Reply) -> std::io::Result<()> {
    let deadline = Instant::now() + limits::RESPONSE;
    let status = reply.status;
    let body = reply.body.as_slice();
    let bytes = head(status, &reply.headers, Some(body.len()));
    write_response_bytes(socket, bytes.as_bytes(), deadline, || true)?;
    write_response_bytes(socket, body, deadline, || true)?;
    finish_response(socket, deadline)
}

/// The same bounded partial-write loop serves complete replies and authorized object streams.
/// The stream's live fence is checked immediately before each write attempt.
fn write_response_bytes(
    socket: &mut TcpStream,
    mut bytes: &[u8],
    deadline: Instant,
    current: impl Fn() -> bool,
) -> std::io::Result<()> {
    while !bytes.is_empty() {
        let remaining = deadline
            .checked_duration_since(Instant::now())
            .filter(|duration| !duration.is_zero())
            .ok_or(std::io::ErrorKind::TimedOut)?;
        socket.set_write_timeout(Some(remaining))?;
        if !current() {
            return Err(std::io::ErrorKind::PermissionDenied.into());
        }
        match socket.write(bytes) {
            Ok(0) => return Err(std::io::ErrorKind::WriteZero.into()),
            Ok(n) => bytes = &bytes[n..],
            Err(e) if e.kind() == std::io::ErrorKind::Interrupted => continue,
            Err(e) => return Err(e),
        }
    }
    Ok(())
}

/// A single byte range, inclusive on the wire and represented as offset and length here.
/// Callers check the live permit before interpreting either conditional request header.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(crate) struct ByteRange {
    pub offset: u64,
    pub len: u64,
}

pub(crate) fn byte_range(value: &str, total: u64) -> Option<ByteRange> {
    let (first, last) = value.strip_prefix("bytes=")?.split_once('-')?;
    let decimal = |value: &str| {
        (!value.is_empty() && value.bytes().all(|byte| byte.is_ascii_digit()))
            .then(|| value.parse::<u64>().ok())
            .flatten()
    };
    if total == 0 {
        return None;
    }
    if first.is_empty() {
        let len = decimal(last)?.min(total);
        return (len > 0).then(|| ByteRange {
            offset: total - len,
            len,
        });
    }
    let offset = decimal(first)?;
    let end = if last.is_empty() {
        total - 1
    } else {
        decimal(last)?.min(total - 1)
    };
    (offset <= end).then(|| ByteRange {
        offset,
        len: end - offset + 1,
    })
}

/// Respond directly without buffering a full encrypted object in a door worker.
/// The object owner supplies the bounded exact-offset reader and the live delivery fence.
pub(crate) fn stream_response(
    socket: &mut TcpStream,
    status: u16,
    headers: &[(String, String)],
    range: ByteRange,
    deadline: Instant,
    current: impl Fn() -> bool,
    mut read_at: impl FnMut(u64, &mut [u8]) -> std::io::Result<()>,
) -> std::io::Result<()> {
    let len = usize::try_from(range.len).map_err(|_| std::io::ErrorKind::InvalidInput)?;
    let head = head(status, headers, Some(len));
    write_response_bytes(socket, head.as_bytes(), deadline, &current)?;
    let mut buffer = [0u8; 32 * 1024];
    let mut offset = range.offset;
    let mut remaining = len;
    while remaining != 0 {
        let count = remaining.min(buffer.len());
        if !current() {
            return Err(std::io::ErrorKind::PermissionDenied.into());
        }
        let bytes = &mut buffer[..count];
        read_at(offset, bytes)?;
        write_response_bytes(socket, bytes, deadline, &current)?;
        offset += count as u64;
        remaining -= count;
    }
    finish_response(socket, deadline)
}

fn finish_response(socket: &mut TcpStream, deadline: Instant) -> std::io::Result<()> {
    socket.shutdown(Shutdown::Write)?;
    // FIN lets the peer finish reading the response before closing its write half.
    // Wait for that EOF: immediately readable bytes alone omit input in flight,
    // and a final close with unread input can reset a fully written capacity reply.
    // The write and drain share one deadline and the drain has a byte budget.
    socket.set_nonblocking(true)?;
    let mut discarded = [0; 1024];
    let mut remaining_bytes = limits::DRAIN_BYTES;
    while remaining_bytes != 0 {
        let Some(remaining_time) = deadline.checked_duration_since(Instant::now()) else {
            break;
        };
        let size = remaining_bytes.min(discarded.len());
        match socket.read(&mut discarded[..size]) {
            Ok(0) => break,
            Ok(n) => remaining_bytes -= n,
            Err(e) if e.kind() == std::io::ErrorKind::Interrupted => continue,
            Err(e) if e.kind() == std::io::ErrorKind::WouldBlock => {
                let mut events = [PollFd::new(socket.as_fd(), PollFlags::POLLIN)];
                let timeout = remaining_time.as_millis().min(u16::MAX as u128) as u16;
                match poll(&mut events, timeout) {
                    Ok(0) => break,
                    Ok(_) | Err(nix::errno::Errno::EINTR) => continue,
                    Err(_) => break,
                }
            }
            Err(_) => break,
        }
    }
    Ok(())
}
/// Origin-form target: transport handoff, discarded legacy `/pair` query or opaque app/short-link
/// query values. Paths have no fragments,
/// escapes, dot segments or empty inner segments; only the last segment may be empty (a directory
/// such as `<prefix>/x/colab/`). Isolation between the operation routes and the mount
/// space relies on it.
fn target(path: &str) -> bool {
    target_with_app(path, false)
}
fn target_with_app(path: &str, extra_app: bool) -> bool {
    // Only this fixed legacy redirect discards a query. Other route grammars stay strict.
    if let Some(query) = path.strip_prefix("/pair?") {
        return query.bytes().all(|b| b.is_ascii_graphic() && b != b'#');
    }
    // Route only on the path; values remain opaque bytes for the app or 308 Location.
    let path = match path.split_once('?') {
        Some((route, query))
            if route.starts_with("/p/") || crate::pages::app_route(route) || extra_app =>
        {
            if !app_query(query) {
                return false;
            }
            route
        }
        _ => path,
    };
    let path = if let Some((path, id)) = path.split_once("?tmt-session=") {
        if !crate::canonical::is_core_id(id)
            || id.as_bytes()[14] != b'4'
            || !matches!(id.as_bytes()[19], b'8' | b'9' | b'a' | b'b')
        {
            return false;
        }
        path
    } else {
        path
    };
    let Some(rest) = path.strip_prefix('/') else {
        return false;
    };
    let segments: Vec<&str> = rest.split('/').collect();
    !path.contains(['?', '#', '%', '\\'])
        && segments
            .iter()
            .enumerate()
            .all(|(i, s)| (!s.is_empty() || i + 1 == segments.len()) && *s != "." && *s != "..")
}
/// Pair separators and keys stay literal; percent escapes are admitted only as value bytes.
fn app_query(query: &str) -> bool {
    let unreserved =
        |byte: u8| byte.is_ascii_alphanumeric() || matches!(byte, b'-' | b'_' | b'.' | b'~');
    !query.is_empty()
        && query.split('&').all(|pair| {
            let Some((key, value)) = pair.split_once('=') else {
                return false;
            };
            if key.is_empty() || key == "tmt-session" || !key.bytes().all(unreserved) {
                return false;
            }
            let mut bytes = value.bytes();
            while let Some(byte) = bytes.next() {
                if byte == b'%' {
                    if !bytes.next().is_some_and(|b| b.is_ascii_hexdigit())
                        || !bytes.next().is_some_and(|b| b.is_ascii_hexdigit())
                    {
                        return false;
                    }
                } else if !unreserved(byte) && !matches!(byte, b'+' | b'*') {
                    return false;
                }
            }
            true
        })
}

/// One request only; no pipelining, forwarded authority or HTTP transfer encoding.
fn acquire(
    socket: &mut TcpStream,
    host: &str,
    budget: &Budget,
    handler: &dyn Handler,
) -> Result<Request, Reply> {
    let deadline = Instant::now() + limits::ACQUISITION;
    let mut bytes = Vec::new();
    let mut chunk = [0; 1024];
    let end = loop {
        if bytes.len() >= limits::HEADER_BYTES {
            return Err(Reply::empty(413));
        }
        // Only the new bytes, and the three before them, can complete the terminator.
        let from = bytes.len().saturating_sub(3);
        read(socket, &mut bytes, &mut chunk, deadline)?;
        if let Some(p) = bytes[from..].windows(4).position(|w| w == b"\r\n\r\n") {
            break from + p + 4;
        }
    };
    if end > limits::HEADER_BYTES {
        return Err(Reply::empty(413));
    }
    if bytes[..end].iter().enumerate().any(|(i, b)| {
        (*b == b'\n' && (i == 0 || bytes[i - 1] != b'\r'))
            || (*b == b'\r' && bytes.get(i + 1) != Some(&b'\n'))
    }) {
        return Err(Reply::empty(400));
    }
    let mut fields = [httparse::EMPTY_HEADER; limits::HEADER_FIELDS];
    let mut request = httparse::Request::new(&mut fields);
    if request
        .parse(&bytes[..end])
        .map_err(|_| Reply::empty(400))?
        != httparse::Status::Complete(end)
        || request.version != Some(1)
    {
        return Err(Reply::empty(400));
    }
    let mut seen = BTreeSet::new();
    let mut actual_host = None;
    let mut origin = None;
    let mut cookie = None;
    let mut content_type = None;
    let mut size = None;
    let mut upgrade = false;
    let mut headers = Vec::new();
    for header in request.headers.iter() {
        let name = header.name.to_ascii_lowercase();
        if !seen.insert(name.clone())
            || [
                "transfer-encoding",
                "authorization",
                "forwarded",
                "x-forwarded-host",
                "x-forwarded-proto",
            ]
            .contains(&name.as_str())
        {
            return Err(Reply::empty(400));
        }
        let value = std::str::from_utf8(header.value).map_err(|_| Reply::empty(400))?;
        headers.push((name.clone(), value.to_owned()));
        match name.as_str() {
            "host" => actual_host = Some(value),
            "origin" => origin = Some(value),
            "cookie" => cookie = Some(value),
            "content-type" => content_type = Some(value),
            "upgrade" => upgrade = true,
            "connection" => {
                upgrade |= value
                    .split(',')
                    .any(|v| v.trim().eq_ignore_ascii_case("upgrade"))
            }
            "content-length" => {
                if value.is_empty()
                    || !value.bytes().all(|b| b.is_ascii_digit())
                    || (value.len() > 1 && value.starts_with('0'))
                {
                    return Err(Reply::empty(400));
                }
                size = Some(value.parse::<usize>().map_err(|_| Reply::empty(413))?);
            }
            _ => {}
        }
    }
    // Exact numeric authority defeats DNS rebinding; no alias is admitted.
    if actual_host != Some(host) {
        return Err(Reply::empty(400));
    }
    let method = request.method.ok_or_else(|| Reply::empty(400))?;
    let path = request.path.ok_or_else(|| Reply::empty(400))?;
    if !target(path)
        && !path.split_once('?').is_some_and(|(route, query)| {
            crate::pages::extra_app_path(route)
                && app_query(query)
                && handler.extra_app_route(route)
                && target_with_app(path, true)
        })
    {
        return Err(Reply::empty(400));
    }
    let limit = handler.admit(&Head {
        method,
        path,
        origin,
        cookie,
        content_type,
        content_length: size,
        upgrade,
    })?;
    let size = size.unwrap_or(0);
    // A handler can narrow, never widen, the door-owned body bound.
    if size > limit.min(limits::BODY_BYTES) {
        return Err(Reply::empty(413));
    }
    // Reserve before reading so concurrent unauthenticated bodies stay bounded.
    let reserved = budget.reserve(size).ok_or_else(|| Reply::empty(429))?;
    let request = Request {
        method: method.to_owned(),
        path: path.to_owned(),
        origin: origin.map(str::to_owned),
        cookie: cookie.map(str::to_owned),
        upgrade,
        headers,
        body: Vec::new(),
        _reserved: reserved,
    };
    // Header borrows end here; the body is acquired only after admission, into one
    // buffer of the admitted size. Each read asks for one byte more than remains, so a
    // pipelined or overlong tail in the same read is refused as before.
    if bytes.len() > end + size {
        return Err(Reply::empty(400));
    }
    let mut body = Vec::with_capacity(size);
    body.extend_from_slice(&bytes[end..]);
    drop(bytes);
    let mut chunk = vec![0; size.saturating_sub(body.len()).min(BODY_CHUNK - 1) + 1];
    while body.len() < size {
        let want = (size - body.len() + 1).min(chunk.len());
        read(socket, &mut body, &mut chunk[..want], deadline)?;
    }
    if body.len() != size {
        return Err(Reply::empty(400));
    }
    Ok(Request { body, ..request })
}
/// Largest single body read; a body never needs more than one such buffer per worker.
const BODY_CHUNK: usize = 64 * 1024;
fn read(
    socket: &mut TcpStream,
    bytes: &mut Vec<u8>,
    chunk: &mut [u8],
    deadline: Instant,
) -> Result<(), Reply> {
    let remaining = deadline
        .checked_duration_since(Instant::now())
        .filter(|d| !d.is_zero())
        .ok_or_else(|| Reply::empty(408))?;
    socket
        .set_read_timeout(Some(remaining))
        .map_err(|_| Reply::empty(400))?;
    let n = socket.read(chunk).map_err(|_| Reply::empty(408))?;
    if n == 0 {
        return Err(Reply::empty(400));
    }
    bytes.extend_from_slice(&chunk[..n]);
    Ok(())
}

#[cfg(test)]
#[path = "http_tests.rs"]
mod tests;
