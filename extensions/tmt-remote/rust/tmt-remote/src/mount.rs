//! `<prefix>/x/<extension>/` mounts, under the machine's unpredictable route
//! prefix so the door cookie scoped there is not sent to other loopback
//! listeners at a guessable path. Remote owns admission (Host, Origin, framing and
//! bounds) and forwards to an owner-only local socket in the extension's data
//! subtree, adding the authenticated device context only for owner sessions.
//! The extension owns its replies: content type, CSP and other headers.
use crate::{
    canonical,
    http::{self, Head, Reply, Request},
    limits,
    members::Role,
    reads::{Reads, Target},
    shell::{Description, Shell, Source},
};
use nix::poll::{PollFd, PollFlags, poll};
use nix::sys::socket::{AddressFamily, SockFlag, SockType, UnixAddr, connect, socket};
use serde_json::{Value, json};
use std::{
    fs,
    io::{self, Read, Write},
    net::{Shutdown, TcpStream},
    os::{
        fd::{AsFd, AsRawFd},
        unix::{
            fs::{FileTypeExt, MetadataExt},
            net::UnixStream,
        },
    },
    path::{Path, PathBuf},
    sync::{
        Arc, Mutex, Weak,
        atomic::{AtomicBool, AtomicUsize, Ordering},
    },
    thread::{self, JoinHandle},
    time::{Duration, Instant},
};

/// One owner-installed extension the door may mount, with its own request and
/// reply bounds.
pub struct Extension {
    pub name: &'static str,
    pub body_bytes: usize,
    pub reply_bytes: usize,
    /// Live upgraded tunnels. Tunnels run outside the door's edge sockets, so
    /// open pages cannot starve `/r/`, pairing or page loads.
    pub tunnels: usize,
    /// A tunnel with no bytes in either direction for this long is closed.
    pub tunnel_idle: Duration,
    /// Whether Remote may open the private object channel to this extension.
    pub objects: ObjectDeclaration,
}
/// The trusted, static decision whether an installed extension has an object channel.
/// Nothing at run time (request, environment, setting or command) can change it.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum ObjectDeclaration {
    /// No channel is opened and no object storage is prepared for the extension.
    Disabled,
    /// Remote may open the channel and serve this extension's object storage.
    Local,
}
/// Slice 1 mounts exactly colab; a general enabled-extension registry is later work.
/// Only Colab declares Local objects; its current callback must admit each operation.
pub static EXTENSIONS: [Extension; 1] = [Extension {
    name: "colab",
    body_bytes: 64 * 1024,
    reply_bytes: 16 * 1024 * 1024,
    tunnels: 16,
    tunnel_idle: Duration::from_secs(120),
    objects: ObjectDeclaration::Local,
}];
/// Root public entries are Remote-owned, not extension-declared registrations.
struct PublicEntrySet {
    extension: &'static str,
    homes: &'static [&'static str],
    ids: &'static [&'static str],
}
// `/colab/...` is a route of the one TMT app and `/p/<id>` redirects into it (pages.rs); only
// the shell-free reader entry stays an extension-forwarded public entry.
const PUBLIC_ENTRIES: &[PublicEntrySet] = &[PublicEntrySet {
    extension: "colab",
    homes: &[],
    ids: &["/read/"],
}];
fn public_entry(path: &str) -> Option<(&'static str, &str)> {
    for entries in PUBLIC_ENTRIES {
        if entries.homes.contains(&path) {
            return Some((entries.extension, "/"));
        }
        for prefix in entries.ids {
            if let Some(id) = path.strip_prefix(prefix)
                && (4..=64).contains(&id.len())
                && id
                    .bytes()
                    .all(|b| b.is_ascii_alphanumeric() || matches!(b, b'_' | b'-'))
            {
                return Some((entries.extension, path));
            }
        }
    }
    None
}
/// Seconds a client should wait before retrying a refused upgrade.
pub const RETRY_AFTER_SECONDS: u32 = 5;
/// Socket file name inside `<dataRoot>/<extension>/`.
pub const SOCKET: &str = "door.sock";
/// Set only by remote; never copied from a client request.
pub const CONTEXT_HEADER: &str = "tmt-device-context";
/// The path segment between the route prefix and an extension name: `<prefix>/x/<extension>/`.
pub const MOUNT_SEGMENT: &str = "x";
/// The mount the forwarded path was taken from, for example `/r/<prefix>/x/colab/`.
pub const MOUNT_HEADER: &str = "tmt-mount";
/// The origin of a websocket upgrade to an extension with an object channel: one lowercase
/// UUIDv4 set only by Remote, never copied from a client, and never on a non-upgrade request.
pub const ORIGIN_HEADER: &str = "tmt-origin";
/// Reserved for remote-to-extension callbacks, never browser mount traffic.
pub const DEVICE_EVENT_PATH: &str = "/.tmt/remote/device-events";
pub const DEVICE_EVENT_HEADER: &str = "tmt-device-event";
const DEVICE_EVENT_WAIT: Duration = Duration::from_secs(1);
/// Client request headers an extension may see. Cookie (the remote door
/// session) and anything else are dropped.
const FORWARDED: [&str; 9] = [
    "accept",
    "accept-language",
    "content-type",
    "if-modified-since",
    "if-none-match",
    "sec-websocket-extensions",
    "sec-websocket-key",
    "sec-websocket-protocol",
    "sec-websocket-version",
];
const METHODS: [&str; 5] = ["GET", "POST", "PUT", "PATCH", "DELETE"];

/// Authenticated owner-device context, as defined by the extension channel API.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct DeviceContext {
    pub device_id: String,
    pub kind: String,
    pub origin: String,
    pub name: String,
    /// The grant's raw Ed25519 device key; forwarded only as canonical
    /// unpadded base64url, so an extension can verify `tmt-ext-cert-v1`.
    pub public_key: [u8; 32],
    pub grant_revision: u64,
}
impl DeviceContext {
    /// Compact JSON with every non-ASCII or control character escaped, so the
    /// value is header-safe without a second encoding.
    pub fn header_value(&self) -> String {
        let text = json!({
            "deviceId": self.device_id,
            "kind": self.kind,
            "origin": self.origin,
            "name": self.name,
            "publicKey": canonical::base64url(&self.public_key),
            "owner": true,
            "grantRevision": self.grant_revision,
        })
        .to_string();
        let mut value = String::with_capacity(text.len());
        for c in text.chars() {
            if c.is_ascii() && !c.is_ascii_control() {
                value.push(c);
            } else {
                for unit in c.encode_utf16(&mut [0; 2]) {
                    value.push_str(&format!("\\u{unit:04x}"));
                }
            }
        }
        value
    }
}
/// Resolves a door session cookie to an owner device, rechecking its grant.
/// `session::DoorSessions` is the serving implementation.
pub trait Sessions: Send + Sync {
    /// `cookie` is the request's raw `Cookie` header.
    fn context(&self, cookie: Option<&str>) -> Option<Admitted>;
    /// Recheck the live session and, when known, its browser member role for the shell.
    fn shell_context(&self, cookie: Option<&str>) -> Option<(Admitted, Option<Role>)> {
        self.context(cookie).map(|admitted| (admitted, None))
    }
    /// Authenticate a diagnostic observation without extending the session's idle lifetime.
    fn observation_context(&self, cookie: Option<&str>) -> Option<Admitted> {
        self.context(cookie)
    }
    fn context_for(&self, cookie: Option<&str>, session: Option<&str>) -> Option<Admitted> {
        if session.is_some() {
            None
        } else {
            self.context(cookie)
        }
    }
    /// Whether the owner session an upgrade was admitted under is still the live one, with
    /// the same device and grant revision, not ended, idle-expired or revoked. It must not
    /// wait on the session owner past a short bound, and answers `false` when it cannot
    /// tell. The default knows no sessions.
    fn current(&self, _binding: &OwnerBinding) -> bool {
        false
    }
}
pub struct NoSessions;
impl Sessions for NoSessions {
    fn context(&self, _: Option<&str>) -> Option<Admitted> {
        None
    }
}
/// An owner request admitted through a live door session.
pub struct Admitted {
    pub context: DeviceContext,
    pub session: Arc<SessionState>,
}
fn same_live_device(admitted: &Admitted, current: &Admitted) -> bool {
    !admitted.session.ended()
        && current.context.device_id == admitted.context.device_id
        && current.context.grant_revision == admitted.context.grant_revision
        && !current.session.ended()
}
/// The owner session an upgrade was admitted under, retained for as long as the tunnel
/// lives so the session can be checked again; it proves nothing by itself.
#[derive(Clone)]
pub struct OwnerBinding {
    pub session: Arc<SessionState>,
    pub device_id: String,
    pub grant_revision: u64,
}
/// Where the life of tunnels to object-declared extensions is reported. The object service
/// implements it; mounts name neither it nor the object protocol.
pub trait OriginSink: Send + Sync {
    /// A websocket upgrade to `extension` is about to be forwarded. `None` when the
    /// extension has no active object channel: that connection gets no object work.
    fn pending(
        &self,
        extension: &str,
        owner: Option<OwnerBinding>,
    ) -> Option<Arc<dyn OriginTicket>>;
}
/// Demand-triggered setup cannot change whether an admitted websocket is forwarded.
/// The setup owner, not mounts, coalesces attempts and owns their short budget.
pub trait ActivationSink: Send + Sync {
    /// True only when an installed live channel may supply an origin ticket.
    fn prepare(&self, extension: &str, deadline: Instant) -> bool;
    fn close(&self);
}
/// One tunnel's origin. It is Pending until the tunnel is adopted, then established, and a
/// close ends it for good: establishing after a close does nothing. Dropping the last
/// handle closes it, and closing never blocks on a socket or on sessions.
pub trait OriginTicket: Send + Sync {
    /// The origin as the one lowercase UUIDv4 the extension is given.
    fn id(&self) -> String;
    fn establish(&self);
    /// Bind the tunnel's nonblocking shutdown to this origin's removal. A ticket
    /// already removed closes it immediately; the callback runs outside registry locks.
    fn bind_transport(&self, close: Box<dyn FnOnce() + Send>);
    fn close(&self);
}
/// Monotonic time source shared by session idle checks and activity touches.
pub type IdleClock = Arc<dyn Fn() -> Instant + Send + Sync>;

/// What a session's tunnels share with it: ending the session (revocation or
/// authority loss) closes them, and their traffic counts as use.
pub struct SessionState {
    clock: IdleClock,
    ended: AtomicBool,
    used: Mutex<Instant>,
    transports: Mutex<usize>,
}
impl Default for SessionState {
    fn default() -> Self {
        Self::with_clock(Arc::new(Instant::now))
    }
}
impl SessionState {
    pub(crate) fn with_clock(clock: IdleClock) -> Self {
        Self {
            used: Mutex::new(clock()),
            transports: Mutex::default(),
            clock,
            ended: AtomicBool::new(false),
        }
    }
    pub fn has_transport(&self) -> bool {
        self.transports.lock().is_ok_and(|active| *active > 0)
    }
    fn attach(self: &Arc<Self>) -> Option<SessionTransport> {
        let mut transports = self.transports.lock().ok()?;
        if self.ended() {
            return None;
        }
        *transports += 1;
        self.touch();
        Some(SessionTransport(Arc::clone(self)))
    }
    /// Linearize capacity eviction with attachment without ending an attached session.
    pub(crate) fn end_if_detached(&self) -> bool {
        self.transports.lock().is_ok_and(|active| {
            if *active != 0 {
                return false;
            }
            self.ended.store(true, Ordering::Release);
            true
        })
    }
    pub fn end(&self) {
        self.ended.store(true, Ordering::Release);
    }
    pub fn ended(&self) -> bool {
        self.ended.load(Ordering::Acquire)
    }
    pub fn touch(&self) {
        if let Ok(mut used) = self.used.lock() {
            *used = (self.clock)();
        }
    }
    pub fn idle(&self) -> Duration {
        self.used.lock().map_or(Duration::MAX, |used| {
            (self.clock)().saturating_duration_since(*used)
        })
    }
}

struct SessionTransport(Arc<SessionState>);
impl Drop for SessionTransport {
    fn drop(&mut self) {
        if let Ok(mut transports) = self.0.transports.lock() {
            *transports -= 1;
            if *transports == 0 {
                // Start the reattach grace from last close, even after a quiet tunnel.
                self.0.touch();
            }
        }
    }
}

/// A connected object channel socket and the values its handshake must offer.
pub struct ObjectEndpoint {
    pub stream: UnixStream,
    pub host: String,
    pub mount: String,
}

pub struct Mounts {
    root: PathBuf,
    /// `<prefix>/x/`, the start of every mount path.
    base: String,
    origin: String,
    host: String,
    sessions: Arc<dyn Sessions>,
    shell: Shell,
    /// Owner browser reads of the Ops board, Digest usage and savings; none without an executable.
    reads: Option<Reads>,
    extensions: &'static [Extension],
    /// Live tunnels per extension, indexed like `extensions`.
    active: Vec<Arc<AtomicUsize>>,
    connections: Mutex<MountConnections>,
    diagnostics: Option<Arc<crate::diagnostics::Diagnostics>>,
    /// Receives the origins of upgrades to object-declared extensions, when there is one.
    origins: Option<Arc<dyn OriginSink>>,
    http_reads: Option<crate::object_service::HttpReads>,
    activation: Option<Arc<dyn ActivationSink>>,
    #[cfg(test)]
    before_slot_drop: Option<Arc<dyn Fn() + Send + Sync>>,
}
#[derive(Default)]
struct MountConnections {
    closed: bool,
    running: Vec<(TcpStream, JoinHandle<()>)>,
    requests: Vec<Weak<UnixStream>>,
}
struct TunnelOrigin {
    ticket: Option<Arc<dyn OriginTicket>>,
    trace: Option<crate::diagnostics::TunnelTrace>,
}
/// One reserved tunnel slot, released when its splice ends.
struct TunnelSlot(Arc<AtomicUsize>);
impl Drop for TunnelSlot {
    fn drop(&mut self) {
        self.0.fetch_sub(1, Ordering::AcqRel);
    }
}
impl Mounts {
    /// `root` is the absolute core data root; `origin` the door's exact
    /// origin; `prefix` the machine's `/r/<16 lowercase base32>` route prefix.
    pub fn new(root: PathBuf, origin: &str, prefix: &str, sessions: Arc<dyn Sessions>) -> Self {
        Self::with_extensions(root, origin, prefix, sessions, &EXTENSIONS)
    }
    /// As [`Mounts::new`] with an explicit allowlist and bounds.
    pub fn with_extensions(
        root: PathBuf,
        origin: &str,
        prefix: &str,
        sessions: Arc<dyn Sessions>,
        extensions: &'static [Extension],
    ) -> Self {
        Self {
            root,
            base: format!("{prefix}/{MOUNT_SEGMENT}/"),
            host: origin.trim_start_matches("http://").to_owned(),
            origin: origin.to_owned(),
            sessions,
            shell: Shell::new(),
            reads: None,
            extensions,
            active: extensions.iter().map(|_| Arc::default()).collect(),
            connections: Mutex::default(),
            diagnostics: None,
            origins: None,
            http_reads: None,
            activation: None,
            #[cfg(test)]
            before_slot_drop: None,
        }
    }
    /// The session resolver the mounts admit owner requests with.
    pub fn sessions(&self) -> Arc<dyn Sessions> {
        Arc::clone(&self.sessions)
    }
    /// Report the origins of upgrades to object-declared extensions to `origins`.
    pub fn with_origins(mut self, origins: Arc<dyn OriginSink>) -> Self {
        self.origins = Some(origins);
        self
    }
    /// Serve `x/-/limits`, `x/-/digest` and `x/-/digest/savings` from `reads`.
    pub fn with_reads(mut self, reads: Reads) -> Self {
        self.reads = Some(reads);
        self
    }
    pub(crate) fn with_http_reads(mut self, reads: crate::object_service::HttpReads) -> Self {
        self.http_reads = Some(reads);
        self
    }
    pub fn with_diagnostics(mut self, diagnostics: Arc<crate::diagnostics::Diagnostics>) -> Self {
        self.diagnostics = Some(diagnostics);
        self
    }
    pub fn with_activation(mut self, activation: Arc<dyn ActivationSink>) -> Self {
        self.activation = Some(activation);
        self
    }
    /// Close pending requests and tunnels before the door joins its request workers.
    /// The same fence refuses requests and tunnel handoffs after shutdown.
    pub fn shutdown(&self) {
        self.shell.shutdown();
        if let Some(reads) = &self.http_reads {
            reads.clear();
        }
        if let Some(activation) = &self.activation {
            activation.close();
        }
        let (requests, running) = match self.connections.lock() {
            Ok(mut connections) => {
                connections.closed = true;
                (
                    std::mem::take(&mut connections.requests),
                    std::mem::take(&mut connections.running),
                )
            }
            Err(_) => return,
        };
        for request in requests.into_iter().filter_map(|request| request.upgrade()) {
            let _ = request.shutdown(Shutdown::Both);
        }
        for (client, _) in &running {
            let _ = client.shutdown(Shutdown::Both);
        }
        for (_, thread) in running {
            let _ = thread.join();
        }
    }
    /// The caller retains this handle until forwarding finishes; the registry owns no
    /// extra socket once the request returns or hands its stream to a tunnel.
    fn retain_request(&self, stream: &UnixStream) -> Option<Arc<UnixStream>> {
        let retained = Arc::new(stream.try_clone().ok()?);
        let mut connections = self.connections.lock().ok()?;
        if connections.closed {
            let _ = stream.shutdown(Shutdown::Both);
            return None;
        }
        connections
            .requests
            .retain(|request| request.strong_count() > 0);
        connections.requests.push(Arc::downgrade(&retained));
        Some(retained)
    }
    fn reserve(&self, index: usize) -> Option<TunnelSlot> {
        let active = &self.active[index];
        active
            .fetch_update(Ordering::AcqRel, Ordering::Acquire, |n| {
                (n < self.extensions[index].tunnels).then_some(n + 1)
            })
            .ok()?;
        Some(TunnelSlot(Arc::clone(active)))
    }
    /// Run a splice on its own thread so it leaves the door's edge sockets. `true` once the
    /// tunnel is retained and its thread runs; when the splice ends the origin is closed.
    fn adopt(
        &self,
        client: TcpStream,
        extension: UnixStream,
        slot: TunnelSlot,
        idle: Duration,
        session: Option<SessionTransport>,
        origin: TunnelOrigin,
    ) -> bool {
        let Ok(mut connections) = self.connections.lock() else {
            return false;
        };
        connections
            .running
            .retain(|(_, thread)| !thread.is_finished());
        let Ok(retained) = client.try_clone() else {
            return false;
        };
        if connections.closed {
            let _ = client.shutdown(Shutdown::Both);
            return false;
        }
        let client = Arc::new(client);
        let extension = Arc::new(extension);
        if let Some(origin) = &origin.ticket {
            let (client, extension) = (Arc::clone(&client), Arc::clone(&extension));
            origin.bind_transport(Box::new(move || {
                let _ = client.shutdown(Shutdown::Both);
                let _ = extension.shutdown(Shutdown::Both);
            }));
        }
        #[cfg(test)]
        let before_slot_drop = self.before_slot_drop.clone();
        let diagnostics = self.diagnostics.clone();
        let spawned = thread::Builder::new()
            .name("remote-tunnel".into())
            .spawn(move || {
                let _slot = slot;
                if let (Some(diagnostics), Some(trace)) = (&diagnostics, &origin.trace) {
                    diagnostics.opened(trace);
                }
                splice(
                    &client,
                    &extension,
                    idle,
                    session.as_ref().map(|t| t.0.as_ref()),
                    diagnostics.as_deref(),
                    origin.trace,
                );
                if let Some(origin) = origin.ticket {
                    origin.close();
                }
                #[cfg(test)]
                if let Some(observe) = before_slot_drop {
                    observe();
                }
            });
        match spawned {
            Ok(thread) => {
                connections.running.push((retained, thread));
                true
            }
            Err(_) => false,
        }
    }
    /// Whether `path` is in the mount space; everything there is the
    /// mounts' to admit or refuse.
    pub fn serves(&self, path: &str) -> bool {
        path.starts_with(&self.base)
    }
    /// The cookie path covering every mount.
    pub fn base(&self) -> &str {
        &self.base
    }
    /// The allowlisted extension whose mount contains `path`, and that mount,
    /// from the door's own mapping; the SDK uses it to scope a page's
    /// extension certificates.
    pub fn extension_of(&self, path: &str) -> Option<(&'static str, String)> {
        self.extension(path)
            .map(|(_, extension, _)| (extension.name, self.mount(extension)))
            .or_else(|| {
                self.public_extension(path)
                    .map(|(extension, _)| (extension.name, self.mount(extension)))
            })
            .or_else(|| {
                // A route of the one web app named for a mounted extension (`/colab/...`): the
                // page the extension's module renders in.
                let bare = path.split(['?', '#']).next().unwrap_or(path);
                let name =
                    crate::pages::app_extension(bare).or_else(|| self.extra_app_extension(bare))?;
                self.extensions
                    .iter()
                    .find(|extension| extension.name == name)
                    .map(|extension| (extension.name, self.mount(extension)))
            })
    }
    /// Recognized entry families, including malformed IDs which receive page refusals.
    pub fn short_route(path: &str) -> bool {
        let path = path.split('?').next().unwrap_or(path);
        PUBLIC_ENTRIES.iter().any(|entries| {
            entries.homes.contains(&path)
                || entries
                    .ids
                    .iter()
                    .any(|prefix| path == prefix.trim_end_matches('/') || path.starts_with(prefix))
        })
    }
    pub(crate) fn valid_short_route(path: &str) -> bool {
        public_entry(path).is_some()
    }
    fn public_extension<'a>(&self, path: &'a str) -> Option<(&'static Extension, &'a str)> {
        let (name, rest) = public_entry(path)?;
        self.extensions
            .iter()
            .find(|extension| extension.name == name)
            .map(|extension| (extension, rest))
    }
    /// Public entries deliberately never resolve a cookie or session. They share only
    /// mount framing/forwarding and reply bounds, not mounted-request authority.
    pub(crate) fn handle_short(&self, request: Request, client: &mut TcpStream) -> Option<Reply> {
        if header(&request.headers, "sec-fetch-site") == Some("cross-site") {
            return Some(Reply::empty(403));
        }
        let Some((extension, rest)) = self.public_extension(&request.path) else {
            return Some(Reply::empty(404));
        };
        let Some(socket) = self.socket(extension) else {
            return Some(Reply::empty(404));
        };
        let deadline = Instant::now() + limits::MOUNT_RESPONSE;
        let Ok(mut stream) = connect_event(&socket, deadline) else {
            return Some(Reply::empty(503));
        };
        let Some(_request) = self.retain_request(&stream) else {
            return Some(Reply::empty(503));
        };
        let forwarded = self.forward(&request, rest, extension, None, false, None);
        if send(&mut stream, forwarded.as_bytes(), deadline).is_err() {
            return Some(Reply::empty(502));
        }
        let Ok(reply) = read_head(&mut stream, deadline) else {
            return Some(Reply::empty(502));
        };
        relay_http(
            client,
            &mut stream,
            reply,
            extension.reply_bytes,
            deadline,
            true,
        )
    }

    fn mount(&self, extension: &Extension) -> String {
        format!("{}{}/", self.base, extension.name)
    }
    /// `<prefix>/x/<name>/<rest>` for an allowlisted name; `rest` keeps its
    /// leading slash.
    fn extension<'a>(&self, path: &'a str) -> Option<(usize, &'static Extension, &'a str)> {
        let path = path.split('?').next()?;
        let below = path.strip_prefix(&self.base)?;
        let (name, _) = below.split_once('/')?;
        let grammar = canonical::extension_name(name);
        let extensions: &'static [Extension] = self.extensions;
        let index = extensions.iter().position(|e| grammar && e.name == name)?;
        Some((index, &extensions[index], &below[name.len()..]))
    }
    /// The extension's socket, only if both it and its directory are owned by
    /// this user, grant nothing to group/other and are not symlinks. The 0700
    /// directory keeps other users from swapping the socket after the check.
    fn socket(&self, extension: &Extension) -> Option<PathBuf> {
        private_socket(&self.root.join(extension.name))
    }
    /// Connect to the owner-only socket of an extension that declares an object channel,
    /// with the exact `Host` and mount values the door sets on every request it sends
    /// that extension. Nothing is written: the caller owns the handshake.
    pub fn open_object_channel(&self, name: &str, deadline: Instant) -> io::Result<ObjectEndpoint> {
        let extension = self
            .extensions
            .iter()
            .find(|extension| {
                extension.name == name && extension.objects == ObjectDeclaration::Local
            })
            .ok_or(io::ErrorKind::NotFound)?;
        let path = self.socket(extension).ok_or(io::ErrorKind::NotFound)?;
        Ok(ObjectEndpoint {
            stream: connect_event(&path, deadline)?,
            host: self.host.clone(),
            mount: self.mount(extension),
        })
    }
    /// Internal bridge on the same checked extension socket. This path is
    /// reserved at the browser edge and carries no browser-forwarded headers.
    pub(crate) fn confirm_object_read(
        &self,
        extension: &str,
        id: &str,
        proof: &str,
        deadline: Instant,
    ) -> bool {
        (|| -> io::Result<bool> {
            let mut endpoint = self.open_object_channel(extension, deadline)?;
            let request = format!(
                "GET /.tmt/objects/confirm/{id}/{proof} HTTP/1.1\r\nHost: {}\r\ntmt-mount: {}\r\nConnection: close\r\n\r\n",
                endpoint.host, endpoint.mount,
            );
            send(&mut endpoint.stream, request.as_bytes(), deadline)?;
            let reply = read_head(&mut endpoint.stream, deadline)?;
            Ok(reply.status == 204 && reply.rest.is_empty())
        })().unwrap_or(false)
    }

    fn diagnostics_route(&self, path: &str) -> bool {
        path.strip_prefix(&self.base) == Some("-/diagnostics")
    }
    pub fn admit(&self, head: &Head<'_>) -> Result<usize, Reply> {
        if self.diagnostics_route(head.path) {
            if self.diagnostics.is_none() || head.method != "POST" || head.upgrade {
                return Err(Reply::empty(404));
            }
            if head.origin != Some(self.origin.as_str()) {
                return Err(Reply::empty(403));
            }
            return Ok(crate::diagnostics::TAB_REPORT_BYTES);
        }
        if self.is_shell(head.path) {
            if head.method != "GET" || head.upgrade || head.content_length.is_some_and(|n| n != 0) {
                return Err(Reply::empty(404));
            }
            if head.origin.is_some_and(|o| o != self.origin) {
                return Err(Reply::empty(403));
            }
            return Ok(0);
        }
        if self.read_route(head.path).is_some() {
            if head.method != "GET" || head.upgrade || head.content_length.is_some_and(|n| n != 0) {
                return Err(Reply::empty(404));
            }
            if head.origin.is_some_and(|o| o != self.origin) {
                return Err(Reply::empty(403));
            }
            return Ok(0);
        }
        if head.path.contains('?') && !head.upgrade {
            return Err(Reply::empty(404));
        }
        let Some((_, extension, rest)) = self.extension(head.path) else {
            return Err(Reply::empty(404));
        };
        if rest.starts_with("/objects/read/") && self.http_reads.is_some() {
            if extension.objects != ObjectDeclaration::Local
                || head.method != "GET"
                || head.upgrade
                || head.content_length.is_some_and(|length| length != 0)
            {
                return Err(Reply::empty(404));
            }
            if head.origin.is_some_and(|origin| origin != self.origin) {
                return Err(Reply::empty(403));
            }
            return Ok(0);
        }
        if reserved(rest) {
            return Err(Reply::empty(404));
        }
        if !METHODS.contains(&head.method) || (head.upgrade && head.method != "GET") {
            return Err(Reply::empty(404));
        }
        // Browsers omit Origin on top-level navigation; every other request and
        // every upgrade must come from the door's own origin.
        match head.origin {
            Some(origin) if origin == self.origin => {}
            None if head.method == "GET" && !head.upgrade => {}
            _ => return Err(Reply::empty(403)),
        }
        Ok(extension.body_bytes)
    }
    pub fn handle(&self, request: Request, client: &mut TcpStream) -> Option<Reply> {
        if self.diagnostics_route(&request.path) {
            return Some(self.record_diagnostics(&request));
        }
        if self.is_shell(&request.path) {
            return Some(self.shell_reply(&request));
        }
        if let Some(target) = self.read_route(&request.path) {
            return Some(self.read_reply(&request, target));
        }
        let (index, extension, rest) = self.extension(&request.path)?;
        if let Some(id) = rest.strip_prefix("/objects/read/") {
            if header(&request.headers, "sec-fetch-site") == Some("cross-site") {
                return Some(Reply::empty(403));
            }
            return self.http_reads.as_ref().map_or_else(
                || Some(Reply::empty(404)),
                |reads| reads.serve(self, extension.name, id, &request, client),
            );
        }
        if reserved(rest) {
            return Some(Reply::empty(404));
        }
        let websocket = request.upgrade
            && header(&request.headers, "upgrade")
                .is_some_and(|v| v.eq_ignore_ascii_case("websocket"));
        if request.upgrade && !websocket {
            return Some(Reply::empty(400));
        }
        // Fetch metadata, when the browser sends it, refuses other sites outright.
        if header(&request.headers, "sec-fetch-site") == Some("cross-site") {
            return Some(Reply::empty(403));
        }
        let upgrade_started =
            (websocket && self.diagnostics.is_some() && extension.name == "colab")
                .then(Instant::now);
        let requested = request.path.split_once("?tmt-session=").map(|(_, id)| id);
        let admitted = self
            .sessions
            .context_for(request.cookie.as_deref(), requested);
        let elapsed_ms = |at: Instant| u64::try_from(at.elapsed().as_millis()).unwrap_or(u64::MAX);
        let auth_ms = upgrade_started.map(elapsed_ms);
        if requested.is_some() && admitted.is_none() {
            return Some(Reply::empty(404));
        }
        let Some(socket) = self.socket(extension) else {
            return Some(Reply::empty(404));
        };
        // Reserve before connecting, so a full tunnel pool never reaches the extension.
        let slot = match websocket.then(|| self.reserve(index)) {
            Some(None) => {
                let mut busy = Reply::empty(503);
                busy.headers
                    .push(("retry-after".into(), RETRY_AFTER_SECONDS.to_string()));
                return Some(busy);
            }
            Some(slot) => slot,
            None => None,
        };
        let deadline = Instant::now() + limits::MOUNT_RESPONSE;
        let object_ready = if websocket
            && extension.objects == ObjectDeclaration::Local
            && let Some(activation) = &self.activation
        {
            activation.prepare(extension.name, deadline)
        } else {
            true
        };
        let Some(mut stream) = UnixStream::connect(&socket)
            .and_then(|s| s.set_nonblocking(true).map(|()| s))
            .ok()
        else {
            return Some(Reply::empty(503));
        };
        let Some(_request) = self.retain_request(&stream) else {
            return Some(Reply::empty(503));
        };
        let context = admitted.as_ref().map(|a| &a.context);
        // An origin exists only for a websocket upgrade to an extension that declares
        // objects and has an active channel; anything else carries no origin header.
        let origin = match (&self.origins, websocket) {
            (Some(sink), true) if object_ready && extension.objects == ObjectDeclaration::Local => {
                sink.pending(
                    extension.name,
                    admitted.as_ref().map(|a| OwnerBinding {
                        session: Arc::clone(&a.session),
                        device_id: a.context.device_id.clone(),
                        grant_revision: a.context.grant_revision,
                    }),
                )
            }
            _ => None,
        };
        let origin_id = origin.as_ref().map(|ticket| ticket.id());
        let forwarded = self.forward(
            &request,
            rest,
            extension,
            context,
            websocket,
            origin_id.as_deref(),
        );
        if send(&mut stream, forwarded.as_bytes(), deadline)
            .and_then(|()| send(&mut stream, &request.body, deadline))
            .is_err()
        {
            return Some(Reply::empty(502));
        }
        let Ok(ReplyHead {
            status,
            headers,
            rest: body,
        }) = read_head(&mut stream, deadline)
        else {
            return Some(Reply::empty(502));
        };
        if status == 101 {
            if !websocket {
                return Some(Reply::empty(502));
            }
            // Count only an established upgrade; failed extension handshakes leave it unattached.
            let session_transport = match admitted.as_ref().map(|a| a.session.attach()) {
                Some(Some(transport)) => Some(transport),
                Some(None) => return Some(Reply::empty(404)),
                None => None,
            };
            let head = http::head(101, &headers, None);
            if let (Some(slot), Ok(owned)) = (slot, client.try_clone())
                && write_all(client, head.as_bytes(), deadline)
                    .and_then(|()| write_all(client, &body, deadline))
                    .is_ok()
            {
                let adopted = self.adopt(
                    owned,
                    stream,
                    slot,
                    extension.tunnel_idle,
                    session_transport,
                    TunnelOrigin {
                        ticket: origin.clone(),
                        trace: auth_ms.zip(upgrade_started).map(|(auth_ms, started)| {
                            crate::diagnostics::TunnelTrace::new(
                                &body,
                                auth_ms,
                                elapsed_ms(started),
                            )
                        }),
                    },
                );
                // Established only once the session is attached, the browser has its
                // 101 and the tunnel runs; a close that already happened wins.
                if let (true, Some(origin)) = (adopted, &origin) {
                    origin.establish();
                }
            }
            return None;
        }
        relay_http(
            client,
            &mut stream,
            ReplyHead {
                status,
                headers,
                rest: body,
            },
            extension.reply_bytes,
            deadline,
            false,
        )
    }

    fn record_diagnostics(&self, request: &Request) -> Reply {
        if header(&request.headers, "sec-fetch-site") == Some("cross-site") {
            return Reply::empty(403);
        }
        let Some(admitted) = self.sessions.observation_context(request.cookie.as_deref()) else {
            return Reply::empty(404);
        };
        let Some(diagnostics) = &self.diagnostics else {
            return Reply::empty(404);
        };
        if admitted.session.ended() {
            return Reply::empty(404);
        }
        if header(&request.headers, "content-type") != Some("application/json") {
            return Reply::empty(400);
        }
        Reply::empty(if diagnostics.record_tab(&request.body) {
            204
        } else {
            400
        })
    }

    fn is_shell(&self, path: &str) -> bool {
        path == format!("{}-/shell", self.base)
    }
    /// Display or read work that waited must not outlive its authority: the same device and
    /// grant revision still hold a live session.
    fn still_admitted(&self, admitted: &Admitted, request: &Request) -> bool {
        !admitted.session.ended()
            && self
                .sessions
                .context(request.cookie.as_deref())
                .is_some_and(|current| same_live_device(admitted, &current))
    }
    /// `x/-/limits`, `x/-/digest/<range>` or `x/-/digest/savings/<range>/<interval>`, only when
    /// reads are configured.
    fn read_route(&self, path: &str) -> Option<Target> {
        self.reads.as_ref()?;
        Target::route(path.strip_prefix(&self.base)?.strip_prefix("-/")?)
    }
    /// The composed shell's admission: a live owner-device session, rechecked after the
    /// read, else the generic 404.
    fn read_reply(&self, request: &Request, target: Target) -> Reply {
        if header(&request.headers, "sec-fetch-site") == Some("cross-site") {
            return Reply::empty(403);
        }
        let Some(admitted) = self.sessions.context(request.cookie.as_deref()) else {
            return Reply::empty(404);
        };
        let Some(reads) = &self.reads else {
            return Reply::empty(404);
        };
        let body = reads.body(target);
        if !self.still_admitted(&admitted, request) {
            return Reply::empty(404);
        }
        let mut reply = Reply::empty(200);
        reply
            .headers
            .push(("content-type".into(), "application/json".into()));
        reply.body = body.to_vec();
        reply
    }
    /// Display-only root claims use the same finite callbacks, cache and socket fence.
    /// The static shell grants no Session, cookie, script or content access.
    pub(crate) fn extra_app_extension(&self, path: &str) -> Option<&'static str> {
        let path = path.split(['?', '#']).next().unwrap_or(path);
        if !crate::pages::extra_app_path(path) {
            return None;
        }
        let value = self.shell_snapshot();
        let modules = value["modules"].as_array()?;
        let module = modules.iter().find(|module| {
            module["module"].is_string()
                && module["rootAppFamily"]
                    .as_str()
                    .is_some_and(|family| crate::pages::app_family(path, family))
        })?;
        self.extensions
            .iter()
            .find(|e| Some(e.name) == module["extension"].as_str())
            .map(|e| e.name)
    }
    fn shell_snapshot(&self) -> Value {
        let deadline = Instant::now() + limits::SHELL_WAIT;
        let sources = self
            .extensions
            .iter()
            .filter(|e| canonical::extension_name(e.name))
            .map(|e| {
                let socket = self.root.join(e.name).join(SOCKET);
                let identity = self
                    .socket(e)
                    .and_then(|path| fs::symlink_metadata(path).ok())
                    .map(|m| (m.dev(), m.ino()));
                Source {
                    name: e.name,
                    socket,
                    identity,
                    host: self.host.clone(),
                    mount: self.mount(e),
                }
            })
            .collect();
        self.shell.snapshot(sources, &self.origin, deadline)
    }
    fn shell_reply(&self, request: &Request) -> Reply {
        if header(&request.headers, "sec-fetch-site") == Some("cross-site") {
            return Reply::empty(403);
        }
        let Some(admitted) = self.sessions.context(request.cookie.as_deref()) else {
            return Reply::empty(404);
        };
        let mut value = self.shell_snapshot();
        let settings = crate::settings::read_or_default(&self.root);
        // Recheck the admitted session after waiting; cached display data never bypasses revocation.
        let Some((current, role)) = self.sessions.shell_context(request.cookie.as_deref()) else {
            return Reply::empty(404);
        };
        if !same_live_device(&admitted, &current) {
            return Reply::empty(404);
        }
        if let Some(name) = settings.remote_name() {
            value["machineName"] = json!(name);
        }
        if let Some(role) = role {
            value["role"] = json!(role);
        }
        let mut reply = Reply::empty(200);
        reply
            .headers
            .push(("content-type".into(), "application/json".into()));
        reply.body = serde_json::to_vec(&value).expect("bounded shell display");
        reply
    }

    /// Remote's only event channel uses the same admitted owner-only socket and
    /// HTTP framing as mounts. Browser headers cannot acquire this marker.
    /// A 2xx head acknowledges; errors and malformed replies are retryable.
    pub fn device_event(&self, event: &Value) -> bool {
        let body = event.to_string();
        let mut acknowledged = true;
        for extension in self.extensions {
            let result = (|| -> io::Result<()> {
                let path = self.socket(extension).ok_or(io::ErrorKind::NotFound)?;
                if body.len() > extension.body_bytes {
                    return Err(io::ErrorKind::InvalidData.into());
                }
                let deadline = Instant::now() + DEVICE_EVENT_WAIT;
                let mut stream = connect_event(&path, deadline)?;
                let head = format!(
                    "POST {DEVICE_EVENT_PATH} HTTP/1.1\r\nHost: {}\r\n{DEVICE_EVENT_HEADER}: 1\r\n{MOUNT_HEADER}: {}\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n",
                    self.host,
                    self.mount(extension),
                    body.len(),
                );
                send(&mut stream, head.as_bytes(), deadline)?;
                send(&mut stream, body.as_bytes(), deadline)?;
                let reply = read_head(&mut stream, deadline)?;
                if !(200..300).contains(&reply.status) {
                    return Err(io::ErrorKind::InvalidData.into());
                }
                Ok(())
            })();
            acknowledged &= result.is_ok();
        }
        acknowledged
    }
    fn forward(
        &self,
        request: &Request,
        rest: &str,
        extension: &Extension,
        context: Option<&DeviceContext>,
        websocket: bool,
        origin: Option<&str>,
    ) -> String {
        let mut text = format!(
            "{} {rest} HTTP/1.1\r\nhost: {}\r\n{MOUNT_HEADER}: {}\r\n",
            request.method,
            self.host,
            self.mount(extension)
        );
        if let Some(origin) = &request.origin {
            text.push_str(&format!("origin: {origin}\r\n"));
        }
        for (name, value) in &request.headers {
            if FORWARDED.contains(&name.as_str()) {
                text.push_str(&format!("{name}: {value}\r\n"));
            }
        }
        if let Some(origin) = origin {
            text.push_str(&format!("{ORIGIN_HEADER}: {origin}\r\n"));
        }
        if let Some(context) = context {
            text.push_str(&format!("{CONTEXT_HEADER}: {}\r\n", context.header_value()));
        }
        text.push_str(if websocket {
            "connection: upgrade\r\nupgrade: websocket\r\n"
        } else {
            "connection: close\r\n"
        });
        text.push_str(&format!("content-length: {}\r\n\r\n", request.body.len()));
        text
    }
}
/// Shared bounded non-upgrade relay. Public entries cannot cache run-specific mounts;
/// ordinary mounted replies retain their existing cache policy.
fn relay_http(
    client: &mut TcpStream,
    stream: &mut UnixStream,
    reply: ReplyHead,
    reply_bytes: usize,
    deadline: Instant,
    no_store: bool,
) -> Option<Reply> {
    let ReplyHead {
        status,
        headers,
        rest: mut body,
    } = reply;
    if !(200..=599).contains(&status) {
        return Some(Reply::empty(502));
    }
    let length = match header(&headers, "content-length") {
        Some(value) if value.bytes().all(|b| b.is_ascii_digit()) && !value.is_empty() => {
            value.parse::<usize>().ok()
        }
        None if matches!(status, 204 | 304) => Some(0),
        _ => None,
    };
    let Some(length) = length.filter(|n| *n <= reply_bytes && body.len() <= *n) else {
        return Some(Reply::empty(502));
    };
    // Stream the body so each worker holds one chunk, not a whole reply.
    // A reply that fails after its head is sent ends with a short body.
    let headers: Vec<_> = headers
        .into_iter()
        .filter(|(name, value)| {
            name != "set-cookie"
                && (!no_store || name != "cache-control")
                && referrer_kept(name, value)
        })
        .collect();
    let head = http::head(status, &headers, Some(length));
    let _ = (|| -> io::Result<()> {
        write_all(client, head.as_bytes(), deadline)?;
        write_all(client, &body, deadline)?;
        let mut sent = body.len();
        while sent < length {
            body.clear();
            read_some(stream, &mut body, deadline)?;
            body.truncate(length - sent);
            write_all(client, &body, deadline)?;
            sent += body.len();
        }
        client.shutdown(Shutdown::Write)
    })();
    None
}
fn header<'a>(headers: &'a [(String, String)], name: &str) -> Option<&'a str> {
    headers
        .iter()
        .find(|(present, _)| present == name)
        .map(|(_, value)| value.as_str())
}
fn remaining(deadline: Instant) -> io::Result<std::time::Duration> {
    deadline
        .checked_duration_since(Instant::now())
        .filter(|d| !d.is_zero())
        .ok_or_else(|| io::ErrorKind::TimedOut.into())
}
/// Blocking write to the browser client within the deadline.
fn write_all(stream: &mut TcpStream, mut bytes: &[u8], deadline: Instant) -> io::Result<()> {
    while !bytes.is_empty() {
        stream.set_write_timeout(Some(remaining(deadline)?))?;
        match stream.write(bytes) {
            Ok(0) => return Err(io::ErrorKind::WriteZero.into()),
            Ok(n) => bytes = &bytes[n..],
            Err(e) if e.kind() == io::ErrorKind::Interrupted => {}
            Err(e) => return Err(e),
        }
    }
    Ok(())
}
fn reserved(path: &str) -> bool {
    let decoded = path.replace("%2e", ".").replace("%2E", ".");
    let mut segments = decoded.split('/').filter(|s| !s.is_empty() && *s != ".");
    let first = segments.next();
    first == Some(".tmt") || first == Some("..") || segments.any(|s| s == "..")
}

/// The one mount/callback admission rule: private, same-user, real directory and socket.
fn private_socket(directory: &Path) -> Option<PathBuf> {
    let uid = nix::unistd::getuid().as_raw();
    let private = |path: &Path, socket: bool| {
        fs::symlink_metadata(path).is_ok_and(|m| {
            (if socket {
                m.file_type().is_socket()
            } else {
                m.file_type().is_dir()
            }) && m.uid() == uid
                && m.mode() & 0o077 == 0
        })
    };
    let socket = directory.join(SOCKET);
    (private(directory, false) && private(&socket, true)).then_some(socket)
}

/// One finite describe attempt, using the same socket admission and HTTP I/O as device events.
pub(crate) fn describe(source: &Source) -> Option<Description> {
    let current = || {
        let path = private_socket(source.socket.parent()?)?;
        let metadata = fs::symlink_metadata(path).ok()?;
        (Some((metadata.dev(), metadata.ino())) == source.identity).then_some(())
    };
    current()?;
    let deadline = Instant::now() + limits::DESCRIBE_WAIT;
    let mut stream = connect_event(&source.socket, deadline).ok()?;
    let request = format!(
        "GET /.tmt/remote/describe HTTP/1.1\r\nHost: {}\r\ntmt-describe: 1\r\ntmt-describe-features: modules, home\r\n{MOUNT_HEADER}: {}\r\nConnection: close\r\n\r\n",
        source.host, source.mount
    );
    send(&mut stream, request.as_bytes(), deadline).ok()?;
    let reply = read_head(&mut stream, deadline).ok()?;
    if reply.status != 200 || header(&reply.headers, "content-type") != Some("application/json") {
        return None;
    }
    let length = header(&reply.headers, "content-length")?;
    if length.is_empty() || !length.bytes().all(|b| b.is_ascii_digit()) {
        return None;
    }
    let length = length.parse::<usize>().ok()?;
    let mut body = reply.rest;
    if length > limits::DESCRIBE_BYTES || body.len() > length {
        return None;
    }
    while body.len() < length {
        read_some(&mut stream, &mut body, deadline).ok()?;
        if body.len() > length {
            return None;
        }
    }
    current()?;
    Description::parse(&body)
}

/// Nonblocking connect also bounds a full extension accept backlog. Unix EAGAIN
/// means no connection was queued; retry it through the worker's backoff.
fn connect_event(path: &Path, deadline: Instant) -> io::Result<UnixStream> {
    let fd = socket(
        AddressFamily::Unix,
        SockType::Stream,
        SockFlag::empty(),
        None,
    )?;
    nix::fcntl::fcntl(
        &fd,
        nix::fcntl::FcntlArg::F_SETFD(nix::fcntl::FdFlag::FD_CLOEXEC),
    )?;
    let address = UnixAddr::new(path)?;
    let stream = UnixStream::from(fd);
    stream.set_nonblocking(true)?;
    let pending = connect(stream.as_raw_fd(), &address);
    match pending {
        Ok(()) => {}
        Err(nix::errno::Errno::EINPROGRESS) => {
            ready(&stream, PollFlags::POLLOUT, deadline)?;
            if let Some(error) = stream.take_error()? {
                return Err(error);
            }
        }
        Err(error) => return Err(error.into()),
    }
    Ok(stream)
}

/// Wait until `stream` is ready for `flags` or the deadline passes. Polling
/// replaces per-read socket timeouts, which macOS refuses with EINVAL once
/// the peer has closed even though buffered bytes remain readable.
fn ready(stream: &UnixStream, flags: PollFlags, deadline: Instant) -> io::Result<()> {
    loop {
        let timeout = remaining(deadline)?.as_millis().min(u16::MAX as u128) as u16;
        let mut events = [PollFd::new(stream.as_fd(), flags)];
        match poll(&mut events, timeout) {
            Ok(0) => return Err(io::ErrorKind::TimedOut.into()),
            Ok(_) => return Ok(()),
            Err(nix::errno::Errno::EINTR) => {}
            Err(e) => return Err(e.into()),
        }
    }
}
/// Nonblocking write of every byte to the extension within the deadline.
fn send(stream: &mut UnixStream, mut bytes: &[u8], deadline: Instant) -> io::Result<()> {
    while !bytes.is_empty() {
        match stream.write(bytes) {
            Ok(0) => return Err(io::ErrorKind::WriteZero.into()),
            Ok(n) => bytes = &bytes[n..],
            Err(e) if e.kind() == io::ErrorKind::WouldBlock => {
                ready(stream, PollFlags::POLLOUT, deadline)?
            }
            Err(e) if e.kind() == io::ErrorKind::Interrupted => {}
            Err(e) => return Err(e),
        }
    }
    Ok(())
}
/// Nonblocking read of at least one byte from the extension within the deadline.
fn read_some(stream: &mut UnixStream, bytes: &mut Vec<u8>, deadline: Instant) -> io::Result<()> {
    let mut chunk = [0; 16 * 1024];
    loop {
        match stream.read(&mut chunk) {
            Ok(0) => return Err(io::ErrorKind::UnexpectedEof.into()),
            Ok(n) => {
                bytes.extend_from_slice(&chunk[..n]);
                return Ok(());
            }
            Err(e) if e.kind() == io::ErrorKind::WouldBlock => {
                ready(stream, PollFlags::POLLIN, deadline)?
            }
            Err(e) if e.kind() == io::ErrorKind::Interrupted => {}
            Err(e) => return Err(e),
        }
    }
}
/// Bounded extension reply head.
struct ReplyHead {
    status: u16,
    headers: Vec<(String, String)>,
    /// Bytes after the head: the start of the body or of the tunnel.
    rest: Vec<u8>,
}
fn read_head(stream: &mut UnixStream, deadline: Instant) -> io::Result<ReplyHead> {
    let invalid = || io::Error::from(io::ErrorKind::InvalidData);
    let mut bytes = Vec::new();
    let end = loop {
        if let Some(p) = bytes.windows(4).position(|w| w == b"\r\n\r\n") {
            break p + 4;
        }
        if bytes.len() >= limits::HEADER_BYTES {
            return Err(invalid());
        }
        read_some(stream, &mut bytes, deadline)?;
    };
    if end > limits::HEADER_BYTES {
        return Err(invalid());
    }
    let mut fields = [httparse::EMPTY_HEADER; limits::HEADER_FIELDS];
    let mut reply = httparse::Response::new(&mut fields);
    if reply.parse(&bytes[..end]).map_err(|_| invalid())? != httparse::Status::Complete(end)
        || reply.version != Some(1)
    {
        return Err(invalid());
    }
    let status = reply.code.ok_or_else(invalid)?;
    let mut headers = Vec::new();
    for field in reply.headers.iter() {
        let name = field.name.to_ascii_lowercase();
        let value = std::str::from_utf8(field.value).map_err(|_| invalid())?;
        if name == "transfer-encoding"
            || headers.iter().any(|(seen, _)| *seen == name) && !name.eq("set-cookie")
        {
            return Err(invalid());
        }
        headers.push((name, value.to_owned()));
    }
    let rest = bytes.split_off(end);
    Ok(ReplyHead {
        status,
        headers,
        rest,
    })
}
/// Copy bytes both ways, unchanged and unparsed, until either side closes.
/// Each direction holds at most one bounded chunk; reads stop while it is
/// unflushed, so a slow peer applies backpressure instead of growing memory.
/// Pending bytes that make no progress within the write bound end the tunnel,
/// and door shutdown closes the client socket, which ends it too.
/// Page URLs contain the machine prefix, so a mounted reply may only narrow
/// the door's `no-referrer` default to `same-origin`; any other policy is
/// dropped and the default applies.
fn referrer_kept(name: &str, value: &str) -> bool {
    name != "referrer-policy" || matches!(value.trim(), "no-referrer" | "same-origin")
}
/// `session` is the owner session the upgrade was admitted under, if any.
fn splice(
    client: &TcpStream,
    extension: &UnixStream,
    idle: Duration,
    session: Option<&SessionState>,
    diagnostics: Option<&crate::diagnostics::Diagnostics>,
    mut trace: Option<crate::diagnostics::TunnelTrace>,
) {
    use crate::diagnostics::{Peer, TunnelEnd};
    let mut client = client;
    let mut extension = extension;
    const CHUNK: usize = 16 * 1024;
    let result = (|| -> io::Result<TunnelEnd> {
        client.set_nonblocking(true)?;
        extension.set_nonblocking(true)?;
        // Pending bytes client→extension and extension→client.
        let (mut upstream, mut downstream) = (Vec::with_capacity(CHUNK), Vec::with_capacity(CHUNK));
        let mut closing = None;
        let mut progress = Instant::now();
        let mut activity = Instant::now();
        loop {
            if let Some(reason) = closing
                && upstream.is_empty()
                && downstream.is_empty()
            {
                return Ok(reason);
            }
            if session.is_some_and(SessionState::ended) {
                return Ok(TunnelEnd::SessionEnded);
            }
            if upstream.is_empty() && downstream.is_empty() && activity.elapsed() >= idle {
                return Ok(TunnelEnd::Idle);
            }
            if !(upstream.is_empty() && downstream.is_empty())
                && progress.elapsed() >= limits::SPLICE_WRITE
            {
                return Ok(TunnelEnd::WriteTimeout);
            }
            let interest = |read: bool, write: bool| {
                let mut flags = PollFlags::empty();
                flags.set(PollFlags::POLLIN, read);
                flags.set(PollFlags::POLLOUT, write);
                flags
            };
            let mut events = [
                PollFd::new(
                    client.as_fd(),
                    interest(
                        closing.is_none() && upstream.is_empty(),
                        !downstream.is_empty(),
                    ),
                ),
                PollFd::new(
                    extension.as_fd(),
                    interest(
                        closing.is_none() && downstream.is_empty(),
                        !upstream.is_empty(),
                    ),
                ),
            ];
            match poll(&mut events, 100u16) {
                Ok(_) => {}
                Err(nix::errno::Errno::EINTR) => continue,
                Err(e) => return Err(e.into()),
            }
            let ready = |e: &PollFd<'_>| e.revents().unwrap_or(PollFlags::empty());
            let (client_events, extension_events) = (ready(&events[0]), ready(&events[1]));
            let hangup = PollFlags::POLLHUP | PollFlags::POLLERR;
            if client_events.intersects(PollFlags::POLLIN | hangup)
                && upstream.is_empty()
                && closing.is_none()
            {
                if fill(&mut client, &mut upstream, CHUNK)? {
                    closing = Some(TunnelEnd::Browser);
                }
                if !upstream.is_empty() {
                    activity = Instant::now();
                    if let Some(trace) = &mut trace {
                        trace.observe(Peer::Browser, &upstream);
                    }
                    session.inspect(|s| s.touch());
                }
            }
            if extension_events.intersects(PollFlags::POLLIN | hangup)
                && downstream.is_empty()
                && closing.is_none()
            {
                if fill(&mut extension, &mut downstream, CHUNK)? {
                    closing = Some(TunnelEnd::Extension);
                }
                if !downstream.is_empty() {
                    activity = Instant::now();
                    if let Some(trace) = &mut trace {
                        trace.observe(Peer::Extension, &downstream);
                    }
                    session.inspect(|s| s.touch());
                }
            }
            if drain(&mut client, &mut downstream)? | drain(&mut extension, &mut upstream)? {
                progress = Instant::now();
            }
        }
    })();
    if let (Some(diagnostics), Some(trace)) = (diagnostics, trace) {
        diagnostics.closed(result.unwrap_or(TunnelEnd::Io), trace);
    }
    let _ = client.shutdown(Shutdown::Both);
    let _ = extension.shutdown(Shutdown::Both);
}
/// Read into an empty buffer; `true` means the peer closed.
fn fill(stream: &mut impl Read, buffer: &mut Vec<u8>, chunk: usize) -> io::Result<bool> {
    buffer.resize(chunk, 0);
    match stream.read(buffer) {
        Ok(n) => {
            buffer.truncate(n);
            Ok(n == 0)
        }
        Err(e)
            if matches!(
                e.kind(),
                io::ErrorKind::WouldBlock | io::ErrorKind::Interrupted
            ) =>
        {
            buffer.clear();
            Ok(false)
        }
        Err(e) => Err(e),
    }
}
/// Write as much pending data as the peer accepts; `true` if any was written.
fn drain(stream: &mut impl Write, buffer: &mut Vec<u8>) -> io::Result<bool> {
    let mut wrote = false;
    while !buffer.is_empty() {
        match stream.write(buffer) {
            Ok(0) => return Err(io::ErrorKind::WriteZero.into()),
            Ok(n) => {
                buffer.drain(..n);
                wrote = true;
            }
            Err(e)
                if matches!(
                    e.kind(),
                    io::ErrorKind::WouldBlock | io::ErrorKind::Interrupted
                ) =>
            {
                break;
            }
            Err(e) => return Err(e),
        }
    }
    Ok(wrote)
}

#[cfg(test)]
mod session_cap_tests {
    use super::*;

    #[test]
    fn capacity_end_and_attach_share_one_transport_fence() {
        let attached = Arc::new(SessionState::default());
        let transport = attached.attach().unwrap();
        assert!(!attached.end_if_detached());
        assert!(!attached.ended());
        drop(transport);
        assert!(attached.end_if_detached());
        assert!(attached.attach().is_none());
        let detached = Arc::new(SessionState::default());
        assert!(detached.end_if_detached());
        assert!(detached.attach().is_none());
    }
}

#[cfg(test)]
mod reconnect_tests {
    use super::*;
    use crate::{
        http::{Door, Handler},
        pages::Pages,
        routes::Routes,
        site::Site,
    };
    use std::{
        fs,
        net::TcpListener,
        os::unix::fs::PermissionsExt,
        sync::{atomic::AtomicBool, mpsc},
    };

    const WAIT: Duration = Duration::from_secs(5);
    const PREFIX: &str = "/r/k7qxm4tz2pbwn6rh";
    const ONE: &[Extension] = &[Extension {
        tunnels: 1,
        ..EXTENSIONS[0]
    }];

    struct Mounted {
        root: PathBuf,
        address: std::net::SocketAddr,
        origin: String,
        mounts: Arc<Mounts>,
        stop: Arc<AtomicBool>,
        door: Option<JoinHandle<()>>,
        listener: std::os::unix::net::UnixListener,
    }
    impl Mounted {
        fn new(barrier: Arc<dyn Fn() + Send + Sync>) -> Self {
            static NEXT: AtomicUsize = AtomicUsize::new(0);
            let root = PathBuf::from(format!(
                "/tmp/t2217-{}-{}",
                std::process::id(),
                NEXT.fetch_add(1, Ordering::Relaxed)
            ));
            fs::create_dir_all(root.join("colab")).unwrap();
            fs::set_permissions(root.join("colab"), fs::Permissions::from_mode(0o700)).unwrap();
            let listener =
                std::os::unix::net::UnixListener::bind(root.join("colab/door.sock")).unwrap();
            fs::set_permissions(
                root.join("colab/door.sock"),
                fs::Permissions::from_mode(0o600),
            )
            .unwrap();
            let door = Door::bind(0).unwrap();
            let address = door.socket_addr().unwrap();
            let origin = door.origin.clone();
            let mut mounts =
                Mounts::with_extensions(root.clone(), &origin, PREFIX, Arc::new(NoSessions), ONE);
            mounts.before_slot_drop = Some(barrier);
            let mounts = Arc::new(mounts);
            let site = Arc::new(Site::new(
                Routes::new(1024, PREFIX.into()).unwrap(),
                Arc::clone(&mounts),
                Some(Pages::new(
                    &origin,
                    "fixture".into(),
                    "window".into(),
                    PREFIX,
                )),
            ));
            let stop = Arc::new(AtomicBool::new(false));
            let flag = Arc::clone(&stop);
            let running = thread::spawn(move || door.run(&flag, site as Arc<dyn Handler>).unwrap());
            Self {
                root,
                address,
                origin,
                mounts,
                stop,
                door: Some(running),
                listener,
            }
        }
        fn request(&self, upgrade: bool) -> TcpStream {
            let mut client = TcpStream::connect(self.address).unwrap();
            client.set_read_timeout(Some(WAIT)).unwrap();
            let path = if upgrade {
                format!("{PREFIX}/x/colab/sync")
            } else {
                format!("{PREFIX}/append")
            };
            let headers = if upgrade {
                "Connection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n"
            } else {
                ""
            };
            write!(
                client,
                "GET {path} HTTP/1.1\r\nHost: {}\r\nOrigin: {}\r\n{headers}\r\n",
                self.address, self.origin
            )
            .unwrap();
            client
        }
        fn refused(&self) {
            let mut response = String::new();
            self.request(true).read_to_string(&mut response).unwrap();
            assert!(response.starts_with("HTTP/1.1 503"), "{response}");
            assert!(response.contains("retry-after: 5\r\n"), "{response}");
            self.listener.set_nonblocking(true).unwrap();
            assert!(
                matches!(self.listener.accept(), Err(error) if error.kind() == io::ErrorKind::WouldBlock),
                "full pool forwarded another request"
            );
            self.listener.set_nonblocking(false).unwrap();
            let mut edge = String::new();
            self.request(false).read_to_string(&mut edge).unwrap();
            assert!(
                edge.starts_with("HTTP/1.1 404"),
                "edge sockets starved: {edge}"
            );
        }
    }
    impl Drop for Mounted {
        fn drop(&mut self) {
            self.stop.store(true, Ordering::Release);
            self.door.take().unwrap().join().unwrap();
            self.mounts.shutdown();
            fs::remove_dir_all(&self.root).unwrap();
        }
    }
    fn head(stream: &mut impl Read) -> Vec<u8> {
        let mut bytes = Vec::new();
        while !bytes.ends_with(b"\r\n\r\n") {
            let mut byte = [0];
            stream.read_exact(&mut byte).unwrap();
            bytes.push(byte[0]);
            assert!(bytes.len() <= 4096);
        }
        bytes
    }
    fn reconnect(buffered: bool) {
        let (finished, observed) = mpsc::channel();
        let (release, released) = mpsc::channel();
        let gate = Mutex::new(Some(released));
        let barrier = Arc::new(move || {
            let receiver = gate.lock().unwrap().take();
            if let Some(receiver) = receiver {
                finished.send(()).unwrap();
                receiver.recv_timeout(WAIT).unwrap();
            }
        });
        let door = Mounted::new(barrier);
        let tcp = TcpListener::bind("127.0.0.1:0").unwrap();
        let mut old = TcpStream::connect(tcp.local_addr().unwrap()).unwrap();
        let (client, _) = tcp.accept().unwrap();
        let (mut upstream, mut extension) = UnixStream::pair().unwrap();
        extension.set_read_timeout(Some(WAIT)).unwrap();
        let mut queued = Vec::new();
        if buffered {
            // Fill the real upstream socket before adoption. It cannot drain until this
            // test reads: EOF with later payload must preserve every queued byte.
            nix::sys::socket::setsockopt(&upstream, nix::sys::socket::sockopt::SndBuf, &1024)
                .unwrap();
            upstream.set_nonblocking(true).unwrap();
            for _ in 0..64 {
                match upstream.write(&[b'P'; 1024]) {
                    Ok(n) => queued.extend_from_slice(&vec![b'P'; n]),
                    Err(error) if error.kind() == io::ErrorKind::WouldBlock => break,
                    result => panic!("socket fill failed: {result:?}"),
                }
            }
            assert!(!queued.is_empty());
            assert!(
                matches!(upstream.write(b"P"), Err(error) if error.kind() == io::ErrorKind::WouldBlock)
            );
        }
        let slot = door.mounts.reserve(0).unwrap();
        assert!(door.mounts.adopt(
            client,
            upstream,
            slot,
            ONE[0].tunnel_idle,
            None,
            TunnelOrigin {
                ticket: None,
                trace: None
            },
        ));
        door.refused(); // A still-attached tunnel consumes its one slot.
        if buffered {
            let payload = vec![b'B'; 32 * 1024];
            old.write_all(&payload).unwrap();
            queued.extend_from_slice(&payload);
        }
        old.shutdown(Shutdown::Write).unwrap();
        if buffered {
            door.refused(); // The closed writer does not free a draining tunnel.
            assert!(matches!(
                observed.try_recv(),
                Err(mpsc::TryRecvError::Empty)
            ));
            let mut bytes = vec![0; queued.len()];
            extension.read_exact(&mut bytes).unwrap();
            assert_eq!(
                bytes, queued,
                "buffered teardown dropped or reordered bytes"
            );
        }
        observed.recv_timeout(WAIT).unwrap();
        assert_eq!(
            extension.read(&mut [0]).unwrap(),
            0,
            "splice did not close the extension"
        );
        assert_eq!(door.mounts.active[0].load(Ordering::Acquire), 1);
        door.refused(); // Splice ended, but the worker still owns its slot.
        release.send(()).unwrap();
        let (_, worker) = door.mounts.connections.lock().unwrap().running.remove(0);
        worker.join().unwrap();
        assert_eq!(
            door.mounts.active[0].load(Ordering::Acquire),
            0,
            "slot did not release exactly once"
        );
        // Scoped ownership also joins the fixture server if a reconnect assertion fails.
        thread::scope(|scope| {
            let server = door.listener.try_clone().unwrap();
            let served = scope.spawn(move || {
            let mut ready = [PollFd::new(server.as_fd(), PollFlags::POLLIN)];
            assert!(poll(&mut ready, u16::try_from(WAIT.as_millis()).unwrap()).unwrap() > 0, "replacement never reached the extension");
            let (mut stream, _) = server.accept().unwrap();
            stream.set_read_timeout(Some(WAIT)).unwrap();
            assert!(head(&mut stream).starts_with(b"GET /sync HTTP/1.1"));
            stream.write_all(b"HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n").unwrap();
            let mut bytes = [0; 4];
            stream.read_exact(&mut bytes).unwrap();
            stream.write_all(&bytes).unwrap();
        });
            let mut replacement = door.request(true);
            assert!(head(&mut replacement).starts_with(b"HTTP/1.1 101"));
            replacement.write_all(b"ping").unwrap();
            let mut echo = [0; 4];
            replacement.read_exact(&mut echo).unwrap();
            assert_eq!(&echo, b"ping");
            served.join().unwrap();
        });
    }
    #[test]
    fn quiet_teardown_keeps_capacity_until_its_worker_exits() {
        reconnect(false);
    }
    #[test]
    fn buffered_teardown_keeps_capacity_and_drains_before_reconnect() {
        reconnect(true);
    }
}
