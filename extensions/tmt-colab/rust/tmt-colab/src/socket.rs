//! Colab's owner-only socket `<dataRoot>/colab/door.sock`, reached only
//! through the remote door's mount. Remote owns Host, Origin, cookies and the
//! browser-facing framing; colab trusts `tmt-device-context` because only
//! this user can connect to the socket, and answers its own pages and
//! WebSocket upgrades. Relocated from colab's former loopback door: the
//! bounded single-request reader and the drained reply are unchanged.
use crate::{
    Result,
    assets::{self, App},
    attachments::slots::StagingSlots,
    cloud_sync::{self, ActivePage, CloudSync, PageRef},
    control::{self, Control, StopReply},
    keyring::{Layout, StateFault},
    limits, management,
    object_channel::ChannelOwner,
    registration::{self, OwnerAdmission, Registration},
    rekeyer::{Nudge, Rekeyer},
    serve_release::ServeRelease,
    store::Store,
    sync::{Progress, Server},
};
use nix::poll::{PollFd, PollFlags, poll};
use serde_json::Value;
use std::{
    collections::BTreeSet,
    fs,
    io::{Read, Write},
    os::{
        fd::AsFd,
        unix::{
            fs::{FileTypeExt, MetadataExt, PermissionsExt},
            net::{UnixListener, UnixStream},
        },
    },
    path::PathBuf,
    sync::{
        Arc, Mutex, TryLockError,
        atomic::{AtomicBool, AtomicUsize, Ordering},
    },
    thread::{self, JoinHandle},
    time::{Duration, Instant},
};

pub const SOCKET: &str = "door.sock";
/// The longest socket path every supported platform accepts (`sun_path`
/// holds 104 bytes on macOS, including the terminating NUL).
const SOCKET_PATH_BYTES: usize = 103;
/// The device context header the remote door sets for an owner session.
const CONTEXT_HEADER: &str = "tmt-device-context";
const EVENTS: &str = "/.tmt/remote/device-events";
const DESCRIBE: &str = "/.tmt/remote/describe";
const PROTOCOL: &str = "colab-sync-v2";
const MINT_BATCH_PROTOCOL: &str = "colab-sync-v2-mint-batch";
/// The protocol a tab from before #5876 offers: it is answered once with `upgradeRequired`, which
/// that tab already shows, and closed, so a reload picks up the current app.
const STALE_PROTOCOL: &str = "colab-sync-v1";
/// Offered beside `colab-sync-v2` by a tab that reads a block batch's commit position (#6735).
/// Never selected: an older serve ignores it, and the reply stays `colab-sync-v2`.
const COMMIT_POSITION: &str = "colab-commit-position-v1";
const POLICY: &str = "default-src 'none'; base-uri 'none'; frame-ancestors 'none'";

/// Tunnel bounds; colab caps its own tunnels even though the door does too.
#[derive(Clone, Copy)]
pub struct Tunnels {
    pub cap: usize,
    /// A tunnel that receives no inbound bytes for this long closes, until
    /// colab-sync-v2 heartbeats exist.
    pub idle: Duration,
}
impl Tunnels {
    pub const PRODUCT: Self = Self {
        cap: limits::TUNNELS,
        idle: limits::TUNNEL_IDLE,
    };
}

/// Why the socket could not be bound.
#[derive(Debug)]
pub enum SocketFault {
    PathTooLong(PathBuf),
    /// Something other than this user's socket holds the path.
    Occupied(PathBuf),
}
impl SocketFault {
    pub fn code(&self) -> &'static str {
        match self {
            Self::PathTooLong(_) => "COLAB_SOCKET_PATH_TOO_LONG",
            Self::Occupied(_) => "COLAB_STATE_UNSAFE",
        }
    }
}
impl std::fmt::Display for SocketFault {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        match self {
            Self::PathTooLong(path) => write!(
                f,
                "Colab socket path {} is longer than {SOCKET_PATH_BYTES} bytes; choose a shorter data root.",
                path.display()
            ),
            Self::Occupied(path) => write!(
                f,
                "{} exists and is not this user's socket; remove it to serve.",
                path.display()
            ),
        }
    }
}
impl std::error::Error for SocketFault {}

pub struct MountSocket {
    listener: UnixListener,
    pub path: PathBuf,
    /// The bound socket's inode, so cleanup never removes a replacement.
    identity: (u64, u64),
    browser: Browser,
    tunnels: Tunnels,
    registration: Option<Arc<Mutex<Registration>>>,
    sync: Option<Server<OwnerAdmission>>,
    objects: Arc<ChannelOwner>,
    slots: Option<Arc<StagingSlots>>,
    cloud: Option<Cloud>,
}
/// Everything the cloud-sync worker is started with, held until the serve loop begins.
struct Cloud {
    activity: ActivePage,
    config: cloud_sync::Config,
    layout: Layout,
    owner: [u8; 32],
}
#[derive(Clone)]
struct Browser {
    space_id: String,
    layout: Layout,
    work_facts: Arc<crate::work_facts::Facts>,
    app: Option<Arc<App>>,
    /// How a root-local stop request is answered and acted on.
    control: Control,
    /// Whether this serve is older than the installed release; absent for a bare socket.
    release: Option<Arc<ServeRelease>>,
}
struct Worker {
    socket: UnixStream,
    handle: JoinHandle<()>,
}
impl MountSocket {
    /// Bind under the held serve lock. An existing socket owned by this user is
    /// a stale leftover of an earlier serve and is replaced; anything else
    /// refuses.
    pub fn bind(layout: &Layout, space_id: &str, tunnels: Tunnels) -> Result<Self> {
        // The bind-then-chmod window is safe only because nobody else can
        // enter this directory, so recheck it right before binding.
        let directory = fs::symlink_metadata(&layout.directory)?;
        if !directory.is_dir()
            || directory.uid() != nix::unistd::getuid().as_raw()
            || directory.mode() & 0o077 != 0
        {
            return Err(StateFault::UnsafeDirectory.into());
        }
        let path = layout.directory.join(SOCKET);
        if path.as_os_str().len() > SOCKET_PATH_BYTES {
            return Err(SocketFault::PathTooLong(path).into());
        }
        match fs::symlink_metadata(&path) {
            Ok(m) if m.file_type().is_socket() && m.uid() == nix::unistd::getuid().as_raw() => {
                fs::remove_file(&path)?
            }
            Ok(_) => return Err(SocketFault::Occupied(path).into()),
            Err(e) if e.kind() == std::io::ErrorKind::NotFound => {}
            Err(e) => return Err(e.into()),
        }
        let listener = UnixListener::bind(&path)?;
        fs::set_permissions(&path, fs::Permissions::from_mode(0o600))?;
        listener.set_nonblocking(true)?;
        let metadata = fs::symlink_metadata(&path)?;
        Ok(Self {
            listener,
            identity: (metadata.dev(), metadata.ino()),
            path,
            browser: Browser {
                space_id: space_id.to_owned(),
                layout: layout.clone(),
                work_facts: Arc::new(crate::work_facts::Facts::default()),
                app: None,
                control: Control::new(),
                release: None,
            },
            tunnels,
            registration: None,
            sync: None,
            objects: Arc::new(ChannelOwner::new(Arc::new(|| None))),
            slots: None,
            cloud: None,
        })
    }
    /// Share the serve's owner-activity observations with the owner list (#6474).
    pub fn with_work_facts(mut self, facts: Arc<crate::work_facts::Facts>) -> Self {
        self.browser.work_facts = facts;
        self
    }
    /// Record how the Remote door is held (one of `control::DOORS`) for a stop request to report.
    pub fn with_door(mut self, door: &'static str) -> Self {
        self.browser.control.door = door;
        self
    }
    pub fn with_release(mut self, release: Arc<ServeRelease>) -> Self {
        self.browser.release = Some(release);
        self
    }
    /// The executable refreshes live public Remote discovery for each handshake;
    /// this socket owns strict parsing, generation replacement and teardown.
    pub fn with_object_discovery(
        mut self,
        discover: impl Fn() -> Option<(String, String)> + Send + Sync + 'static,
    ) -> Self {
        self.objects = Arc::new(ChannelOwner::new(Arc::new(discover)));
        self
    }
    pub fn with_app(mut self, app: Option<App>) -> Self {
        self.browser.app = app.map(Arc::new);
        self
    }
    pub fn with_registration(
        mut self,
        layout: &Layout,
        registration: Arc<Mutex<Registration>>,
    ) -> Result<Self> {
        self.sync = Some(Server::new(
            Store::open(layout)?,
            OwnerAdmission(Arc::clone(&registration)),
        ));
        self.registration = Some(registration);
        self.slots = Some(Arc::new(StagingSlots::open(layout)?));
        Ok(self)
    }
    /// Run the native cloud-sync worker for this space while serving. It follows the pages the
    /// sync server reports as active and needs the registered sync server first.
    pub fn with_cloud_sync(
        mut self,
        layout: &Layout,
        owner: [u8; 32],
        config: cloud_sync::Config,
    ) -> Result<Self> {
        let sync = self
            .sync
            .as_ref()
            .ok_or("Cloud sync needs the registered sync server.")?;
        let activity = ActivePage::default();
        sync.set_activity(activity.clone())
            .map_err(|_| "Sync lock poisoned.")?;
        self.cloud = Some(Cloud {
            activity,
            config,
            layout: layout.clone(),
            owner,
        });
        Ok(self)
    }
    pub fn run(self, stop: &AtomicBool) -> Result<()> {
        self.run_until_replacement(stop, &AtomicBool::new(false))
            .map(|_| ())
    }

    /// A verified replacement waits for an idle point for at most a minute. Once draining,
    /// no new request is admitted; already admitted saves and maintenance finish before close.
    /// The caller performs normal door cleanup after this socket and registration close.
    pub fn run_until_replacement(
        mut self,
        stop: &AtomicBool,
        replacement: &AtomicBool,
    ) -> Result<bool> {
        let mut workers: Vec<Worker> = Vec::new();
        let live = Arc::new(AtomicUsize::new(0));
        let active = Arc::new(Mutex::new(Vec::new()));
        let browser = Arc::new(self.browser.clone());
        let stopping = Arc::clone(&self.browser.control.stopping);
        // The worker that re-seals attachments after an epoch advance (#2293).
        let rekeyer = match (&self.registration, &self.sync, &self.slots) {
            (Some(registration), Some(sync), Some(slots)) => Some(Rekeyer::start(
                Arc::clone(&self.objects),
                Arc::clone(slots),
                Arc::clone(registration),
                sync.clone(),
            )?),
            _ => None,
        };
        let activity = self.cloud.as_ref().map(|cloud| cloud.activity.clone());
        let cloud = match (self.cloud.take(), &self.sync) {
            (Some(cloud), Some(sync)) => Some(CloudSync::serve(
                Arc::clone(&self.objects),
                cloud.activity,
                cloud.config,
                cloud.layout,
                cloud.owner,
                self.browser.space_id.clone(),
                sync.clone(),
            )?),
            _ => None,
        };
        let result = (|| -> Result<bool> {
            let mut requested = None;
            let mut draining = false;
            // SIGTERM/SIGINT or a root-local stop request ends serving the same way.
            let halted = || stop.load(Ordering::Acquire) || stopping.load(Ordering::Acquire);
            while !halted() {
                for i in (0..workers.len()).rev() {
                    if workers[i].handle.is_finished() {
                        workers
                            .swap_remove(i)
                            .handle
                            .join()
                            .map_err(|_| "Socket worker panicked.")?;
                    }
                }
                let busy = workers.len().saturating_sub(live.load(Ordering::Acquire));
                let saves_idle = self.sync.as_ref().is_none_or(Server::is_idle);
                if replacement.load(Ordering::Acquire) {
                    let since = requested.get_or_insert_with(Instant::now);
                    let maintenance_idle = rekeyer.as_ref().is_none_or(Rekeyer::is_idle);
                    if !draining
                        && ((busy == 0 && saves_idle && maintenance_idle)
                            || since.elapsed() >= Duration::from_secs(60))
                    {
                        if let Some(sync) = &self.sync {
                            sync.drain().map_err(|_| "Sync drain failed.")?;
                        }
                        if let Some(rekeyer) = &rekeyer {
                            rekeyer.request_stop();
                        }
                        draining = true;
                    }
                    if draining {
                        // Finished, rather than merely idle, closes the race with a maintenance
                        // pass that was about to start when the stop request arrived.
                        if busy == 0
                            && saves_idle
                            && rekeyer.as_ref().is_none_or(Rekeyer::is_finished)
                        {
                            return Ok(true);
                        }
                        thread::sleep(Duration::from_millis(100));
                        continue;
                    }
                }
                let mut events = [PollFd::new(self.listener.as_fd(), PollFlags::POLLIN)];
                match poll(&mut events, 100u16) {
                    Ok(_) => {}
                    Err(nix::errno::Errno::EINTR) => continue,
                    Err(e) => return Err(e.into()),
                }
                for _ in 0..limits::SOCKETS {
                    let (mut socket, _) = match self.listener.accept() {
                        Ok(c) => c,
                        Err(e) if e.kind() == std::io::ErrorKind::WouldBlock => break,
                        Err(e) if e.kind() == std::io::ErrorKind::Interrupted => continue,
                        Err(e) => return Err(e.into()),
                    };
                    if halted() {
                        break;
                    }
                    socket.set_nonblocking(false)?;
                    let busy = workers.len().saturating_sub(live.load(Ordering::Acquire));
                    if busy >= limits::SOCKETS {
                        let _ = response(&mut socket, 429, b"CAPACITY", false);
                        continue;
                    }
                    let retained = socket.try_clone()?;
                    let (live, browser, tunnels) =
                        (Arc::clone(&live), Arc::clone(&browser), self.tunnels);
                    let registration = self.registration.clone();
                    let sync = self.sync.clone();
                    let active = Arc::clone(&active);
                    let objects = Arc::clone(&self.objects);
                    let slots = self.slots.clone();
                    let rekey = rekeyer.as_ref().map(Rekeyer::nudge);
                    let activity = activity.clone();
                    let handle =
                        thread::Builder::new()
                            .name("colab-socket".into())
                            .spawn(move || {
                                serve(
                                    socket,
                                    &browser,
                                    &live,
                                    tunnels,
                                    MountedServices {
                                        registration: registration.as_ref(),
                                        sync: sync.as_ref(),
                                        active: &active,
                                        objects: &objects,
                                        slots: slots.as_deref(),
                                        rekey: rekey.as_ref(),
                                        activity: activity.as_ref(),
                                    },
                                )
                            })?;
                    workers.push(Worker {
                        socket: retained,
                        handle,
                    });
                }
            }
            Ok(false)
        })();
        // Close retained handles before joining, interrupting blocked reads,
        // writes and held tunnels.
        for worker in &workers {
            let _ = worker.socket.shutdown(std::net::Shutdown::Both);
        }
        // End object correlations before joining peers that may be waiting for
        // a backend result. Their retained clients cannot prolong shutdown.
        self.objects.close();
        if let Some(rekeyer) = rekeyer {
            rekeyer.stop();
        }
        if let Some(cloud) = cloud {
            cloud.stop();
        }
        let mut panicked = false;
        for worker in workers {
            panicked |= worker.handle.join().is_err();
        }
        if panicked {
            return Err("Socket worker cleanup failed.".into());
        }
        result
    }
}
impl Drop for MountSocket {
    /// Remove the socket on exit, only while it is still the one bound here.
    fn drop(&mut self) {
        if fs::symlink_metadata(&self.path).is_ok_and(|m| (m.dev(), m.ino()) == self.identity) {
            let _ = fs::remove_file(&self.path);
        }
    }
}
/// What one request asks for, after framing admission.
struct Request {
    /// When the whole request had been read; a publish measures its combine window from here.
    received: std::time::Instant,
    path: String,
    method: String,
    /// The owner device's name, when remote forwarded an owner context.
    owner: Option<String>,
    context: Option<String>,
    origin: Option<String>,
    mount: Option<String>,
    body: Vec<u8>,
    event: Option<String>,
    describe: Option<String>,
    /// `tmt-describe-features`: the optional describe fields Remote admits (`modules`, #5811).
    describe_features: Option<String>,
    prefetched: Vec<u8>,
    head: Vec<u8>,
    upgrade: bool,
    key: Option<String>,
    version: Option<String>,
    protocols: Vec<String>,
}
struct MountedServices<'a> {
    registration: Option<&'a Arc<Mutex<Registration>>>,
    sync: Option<&'a Server<OwnerAdmission>>,
    active: &'a ActiveTunnels,
    objects: &'a ChannelOwner,
    slots: Option<&'a StagingSlots>,
    rekey: Option<&'a Nudge>,
    /// Wakes the cloud-sync worker for a page.
    activity: Option<&'a ActivePage>,
}
fn serve(
    mut socket: UnixStream,
    browser: &Browser,
    live: &AtomicUsize,
    tunnels: Tunnels,
    services: MountedServices<'_>,
) {
    let MountedServices {
        registration,
        sync,
        active,
        objects,
        slots,
        rekey,
        activity,
    } = services;
    let request = match acquire(&mut socket) {
        Ok(request) => request,
        Err(status) => {
            let _ = response(&mut socket, status, b"INVALID", false);
            return;
        }
    };
    if request.path == "/.tmt/remote/object-channel-v1" {
        // The neutral owner validates the exact raw head, including all fields
        // and any pipelined bytes, before writing its only handshake response.
        let _ = objects.accept(
            socket,
            &request.head,
            &request.prefetched,
            request.received + limits::ACQUISITION,
        );
        return;
    }
    if let Some(pair) = request.path.strip_prefix("/.tmt/objects/confirm/") {
        let valid = request.method == "GET"
            && !request.upgrade
            && request.body.is_empty()
            && request.owner.is_none()
            && crate::short_links::mounted_root(request.mount.as_deref()).is_some()
            && pair
                .split_once('/')
                .is_some_and(|(id, proof)| objects.confirm_http_read(id, proof));
        let _ = response_as(
            &mut socket,
            if valid { 204 } else { 404 },
            b"",
            "application/json",
        );
        return;
    }
    if request.path == DESCRIBE {
        let result = (|| {
            if request.method != "GET"
                || request.upgrade
                || !request.body.is_empty()
                || request.describe.as_deref() != Some("1")
                || crate::short_links::mounted_root(request.mount.as_deref()).is_none()
            {
                return Err(registration::Code::Invalid);
            }
            // An older Remote sends no features and gets the exact primary-only answer.
            let features =
                registration::DescribeFeatures::parse(request.describe_features.as_deref());
            match registration
                .ok_or(registration::Code::Unavailable)?
                .try_lock()
            {
                Ok(service) => service.describe(features),
                Err(TryLockError::WouldBlock) => {
                    serde_json::to_vec(&Registration::navigation_description(features))
                        .map_err(|_| registration::Code::Unavailable)
                }
                Err(TryLockError::Poisoned(_)) => Err(registration::Code::Unavailable),
            }
        })();
        let (status, body) = match result {
            Ok(body) => (200, body),
            Err(code) => (
                code.status(),
                serde_json::to_vec(&serde_json::json!({
                    "error":{"code":format!("COLAB_{}",code.text())}
                }))
                .expect("fixed describe refusal"),
            ),
        };
        let _ = response_as(&mut socket, status, &body, "application/json");
        return;
    }
    if request.path == EVENTS {
        let result =
            if request.method != "POST" || request.upgrade || request.event.as_deref() != Some("1")
            {
                Err(registration::Code::Invalid)
            } else {
                apply_event(&request.body, sync, active)
            };
        let (status, text) = match result {
            Ok(changed) => {
                // Only an owner transition can advance epochs; rename/replay/tombstone cannot.
                if changed && let Some(rekey) = rekey {
                    rekey.now();
                }
                (200, "OK")
            }
            Err(code) => (code.status(), code.text()),
        };
        let _ = response(&mut socket, status, text.as_bytes(), false);
        return;
    }
    if matches!(
        request.path.as_str(),
        crate::storage_ipc::LOCAL_READ
            | crate::storage_ipc::LOCAL_RECLAIM
            | crate::storage_ipc::BROWSER_READ
            | crate::storage_ipc::BROWSER_RECLAIM
    ) {
        let browser = matches!(
            request.path.as_str(),
            crate::storage_ipc::BROWSER_READ | crate::storage_ipc::BROWSER_RECLAIM
        );
        let reclaim = matches!(
            request.path.as_str(),
            crate::storage_ipc::LOCAL_RECLAIM | crate::storage_ipc::BROWSER_RECLAIM
        );
        let result = (|| -> Result<(u16, Vec<u8>)> {
            if (!browser && local_denied(&request)) || (browser && request.event.is_some()) {
                return Err(crate::page::Fault::Denied.into());
            }
            if request.method != "POST" || request.upgrade {
                return Err(crate::page::Fault::Invalid.into());
            }
            let input = crate::storage_ipc::parse(&request.body)?;
            let server = sync.ok_or(crate::page::Fault::Unavailable)?;
            if reclaim {
                let report = server.reclaim_storage(
                    &input.page,
                    request.context.as_deref(),
                    browser,
                    input.dry_run,
                    request.received,
                )?;
                let status = if report.error.is_some() { 503 } else { 200 };
                Ok((status, serde_json::to_vec(&report)?))
            } else {
                let mut row =
                    server.read_storage(&input.page, request.context.as_deref(), browser)?;
                // Admission is complete and the sync lock is released before this optional read.
                let source = registration.and_then(|service| service.lock().ok()?.save_source());
                if let Some(source) = source {
                    let deadline =
                        std::time::Instant::now() + std::time::Duration::from_millis(500);
                    row.apply_attachment_usage(objects.storage_usage(
                        &input.page,
                        &source,
                        deadline,
                    ));
                    let clocks = objects
                        .lists_objects()
                        .then(|| source().ok()?.store.unreferenced(&input.page).ok())
                        .flatten();
                    row.apply_unreferenced(clocks.as_deref());
                }
                Ok((200, serde_json::to_vec(&row)?))
            }
        })();
        match result {
            Ok((status, bytes)) => {
                let _ = response_as(&mut socket, status, &bytes, "application/json");
            }
            Err(error) => {
                let failure = crate::page::ipc::WriteError::from_error(error.as_ref());
                if let Ok(bytes) = serde_json::to_vec(&failure) {
                    let _ = response_as(&mut socket, failure.status(), &bytes, "application/json");
                }
            }
        }
        return;
    }
    if request.path == crate::page::ipc::PATH {
        let result = (|| -> Result<Vec<u8>> {
            if local_denied(&request) {
                return Err(crate::page::Fault::Denied.into());
            }
            if request.method != "POST" || request.upgrade {
                return Err(crate::page::Fault::Invalid.into());
            }
            if crate::page::ipc::recovery_version(&request.body) {
                return sync
                    .ok_or(crate::page::Fault::Unavailable)?
                    .recover_edit(&request.body, registration::now_ms()?);
            }
            let published = sync.ok_or(crate::page::Fault::Unavailable)?.publish(
                &request.body,
                registration::now_ms()?,
                request.received,
            )?;
            crate::page::ipc::reply_json(&published)
        })();
        match result {
            Ok(bytes) => {
                let _ = response_as(&mut socket, 200, &bytes, "application/json");
            }
            Err(error) => {
                let failure = crate::page::ipc::WriteError::from_error(error.as_ref());
                if let Ok(bytes) = serde_json::to_vec(&failure) {
                    let _ = response_as(&mut socket, failure.status(), &bytes, "application/json");
                }
            }
        }
        return;
    }
    if request.path == crate::page::compact_ipc::PATH {
        // Requested combine of this device's own stream. Like the publish route, the authority
        // is this owned private socket; it runs under the sync mutex that excludes every write.
        let result = (|| -> Result<Vec<u8>> {
            if local_denied(&request) {
                return Err(crate::page::Fault::Denied.into());
            }
            if request.method != "POST" || request.upgrade {
                return Err(crate::page::Fault::Invalid.into());
            }
            let page = crate::page::compact_ipc::parse(&request.body)?;
            let report = sync
                .ok_or(crate::page::Fault::Unavailable)?
                .compact_page(&page, request.received)?;
            Ok(serde_json::to_vec(&report)?)
        })();
        match result {
            Ok(bytes) => {
                let _ = response_as(&mut socket, 200, &bytes, "application/json");
            }
            Err(error) => {
                let failure = crate::page::ipc::WriteError::from_error(error.as_ref());
                if let Ok(bytes) = serde_json::to_vec(&failure) {
                    let _ = response_as(&mut socket, failure.status(), &bytes, "application/json");
                }
            }
        }
        return;
    }
    if request.path == crate::attachments::ipc::PATH {
        // Native root-local admitted read through this serve's established object channel. The
        // authority is this owned private socket; it never activates storage, opens a backend
        // or answers a browser, and the plaintext reaches only this local caller.
        let result = (|| -> Result<(Vec<u8>, String)> {
            if local_denied(&request) {
                return Err(crate::page::Fault::Denied.into());
            }
            if request.method != "POST" || request.upgrade {
                return Err(crate::page::Fault::Invalid.into());
            }
            let (page, selector) = crate::attachments::ipc::parse(&request.body)?;
            let source = registration
                .and_then(|service| service.lock().ok()?.save_source())
                .ok_or(crate::page::Fault::Unavailable)?;
            objects.read_root_local(
                &page,
                &selector,
                source,
                request.received + limits::OBJECT_REPLY,
            )
        })();
        match result {
            // The type is the verified descriptor's own label (lowercase `type/subtype`, so safe
            // in a header); the caller only ever looks it up in an allow-list.
            Ok((bytes, media_type)) => {
                let _ = write_response(
                    &mut socket,
                    200,
                    &bytes,
                    &media_type,
                    POLICY,
                    NO_STORE,
                    limits::ATTACHMENT_RESPONSE,
                );
            }
            Err(error) => {
                let failure = crate::page::ipc::WriteError::from_error(error.as_ref());
                if let Ok(bytes) = serde_json::to_vec(&failure) {
                    let _ = response_as(&mut socket, failure.status(), &bytes, "application/json");
                }
            }
        }
        return;
    }
    if request.path == crate::attachments::attach_ipc::STAGE_PATH
        || request.path == crate::attachments::attach_ipc::ATTACH_PATH
        || request.path == crate::attachments::attach_ipc::PENDING_PATH
        || request.path == crate::attachments::attach_ipc::CANCEL_PATH
    {
        // Native attach (#2291): stage a file in a slot the serve names, then seal, upload and
        // publish it as the root-local writer. Like the read route, the authority is this owned
        // private socket; a browser or Remote context never reaches it.
        let result = (|| -> Result<Vec<u8>> {
            if local_denied(&request) {
                return Err(crate::page::Fault::Denied.into());
            }
            if request.method != "POST" || request.upgrade {
                return Err(crate::page::Fault::Invalid.into());
            }
            use crate::attachments::attach_ipc as attach;
            let slots = slots.ok_or(crate::page::Fault::Unavailable)?;
            if request.path == attach::PENDING_PATH {
                attach::parse_pending(&request.body)?;
                return Ok(serde_json::to_vec(&slots.pending()?)?);
            }
            let source = registration
                .and_then(|service| service.lock().ok()?.save_source())
                .ok_or(crate::page::Fault::Unavailable)?;
            match request.path.as_str() {
                attach::STAGE_PATH => attach_stage(&request, slots, objects, &source),
                attach::CANCEL_PATH => {
                    let slot = attach::parse_cancel(&request.body)?;
                    let deadline = request.received + limits::ATTACH_BUDGET;
                    let result = objects.cancel_root_local(slots, &slot, &source, deadline)?;
                    Ok(serde_json::to_vec(&result)?)
                }
                _ => attach_run(&request, slots, objects, &source, sync),
            }
        })();
        match result {
            Ok(bytes) => {
                let _ = response_as(&mut socket, 200, &bytes, "application/json");
            }
            Err(error) => {
                let failure = crate::page::ipc::WriteError::from_error(error.as_ref());
                if let Ok(bytes) = serde_json::to_vec(&failure) {
                    let _ = response_as(&mut socket, failure.status(), &bytes, "application/json");
                }
            }
        }
        return;
    }
    if request.path == control::STOP_PATH {
        if local_denied(&request) {
            let _ = response(&mut socket, 403, b"DENIED", false);
        } else if request.method != "POST" || request.upgrade {
            let _ = response(&mut socket, 400, b"INVALID", false);
        } else if let Ok(bytes) = serde_json::to_vec(&StopReply::new(&browser.control)) {
            // Answer first: the accept loop closes retained sockets once it sees the flag.
            let _ = response_as(&mut socket, 200, &bytes, "application/json");
            browser.control.stopping.store(true, Ordering::Release);
        }
        return;
    }
    if request.path == management::PATH || request.path == management::LOCAL_PATH {
        let result = if request.path == management::LOCAL_PATH && local_denied(&request) {
            Err(management::Code::Denied)
        } else if request.method != "POST" || request.upgrade {
            Err(management::Code::Invalid)
        } else {
            apply_management(&request, &browser.space_id, sync)
        };
        match result {
            Ok(committed) => {
                let mut bytes = committed.body;
                // A change may have advanced an epoch; the worker looks for attachments to re-seal.
                if let Some(rekey) = rekey {
                    rekey.now();
                }
                // Links, members and policy decide what the cloud copy must hold or no longer hold,
                // so the worker looks at the pages they concern without waiting for an edit.
                if let (Some(activity), Some(registration)) = (activity, registration) {
                    for page in &committed.touched {
                        let epoch = registration.lock().ok().and_then(|r| r.page_epoch(page));
                        if let Some(epoch) = epoch {
                            activity.touch(PageRef {
                                space: browser.space_id.clone(),
                                page: page.clone(),
                                epoch,
                            });
                        }
                    }
                }
                if let Some(page) = committed.deleted_page
                    && let Some(source) =
                        registration.and_then(|service| service.lock().ok()?.save_source())
                    && let Ok(mut reply) = serde_json::from_slice::<serde_json::Value>(&bytes)
                {
                    // The transaction and sync invalidation finished before this
                    // bounded request; callbacks recheck the signed tombstone.
                    let storage = objects.remove_page_namespace(
                        &page,
                        &source,
                        request.received + limits::ACQUISITION,
                    );
                    reply["storage"] = serde_json::json!(storage);
                    if storage == management::Storage::Unsupported {
                        reply["storageHint"] =
                            serde_json::json!(tmt_extension_objects::unsupported_hint());
                    }
                    if let Ok(updated) = serde_json::to_vec(&reply) {
                        bytes = updated;
                    }
                }
                let _ = response_as(&mut socket, 200, &bytes, "application/json");
            }
            Err(code) => {
                let _ = response(
                    &mut socket,
                    management::status(code),
                    code.text().as_bytes(),
                    false,
                );
            }
        }
        return;
    }
    if request.path == registration::ipc::PAGE_LIST_PATH {
        let result = if local_denied(&request) {
            Err(registration::Code::Denied)
        } else if request.method != "POST" || request.upgrade || !request.body.is_empty() {
            Err(registration::Code::Invalid)
        } else {
            registration
                .ok_or(registration::Code::Unavailable)
                .and_then(|s| {
                    s.lock()
                        .map_err(|_| registration::Code::Unavailable)?
                        .local_pages()
                })
        };
        match result {
            Ok(bytes) => {
                let _ = response_as(&mut socket, 200, &bytes, "application/json");
            }
            Err(code) => {
                let _ = response(&mut socket, code.status(), code.text().as_bytes(), false);
            }
        }
        return;
    }
    if request.path == "/.tmt" || request.path.starts_with("/.tmt/") {
        let _ = response(&mut socket, 404, b"NOT FOUND", false);
        return;
    }
    if matches!(
        request.path.as_str(),
        crate::readers::CHALLENGE_PATH | crate::readers::SESSION_PATH
    ) {
        let mut result = Err(registration::Code::Unavailable);
        if request.method != "POST" || request.upgrade {
            result = Err(registration::Code::Invalid);
        } else if let Some(server) = sync {
            let _ = server.update_admission(|admission| {
                result = admission
                    .0
                    .lock()
                    .map_err(|_| registration::Code::Unavailable)
                    .and_then(|mut service| service.reader_request(&request.path, &request.body));
            });
        }
        let (status, body) = match result {
            Ok(bytes) => (200, bytes),
            Err(code) => (
                code.status(),
                serde_json::to_vec(&serde_json::json!({"code":code.text()})).expect("error JSON"),
            ),
        };
        let _ = response_as(&mut socket, status, &body, "application/json");
        return;
    }
    if request.method == "POST" && request.path == registration::PATH && !request.upgrade {
        let result = registration
            .ok_or(registration::Code::Unavailable)
            .and_then(|service| {
                let mut service = service
                    .lock()
                    .map_err(|_| registration::Code::Unavailable)?;
                let now = registration::now_ms()?;
                service.register(request.context.as_deref(), &request.body, now)
            });
        match result {
            Ok(bytes) => {
                let _ = response_as(&mut socket, 200, &bytes, "application/json");
            }
            Err(code) => {
                let _ = response(&mut socket, code.status(), code.text().as_bytes(), false);
            }
        }
        return;
    }
    if request.method == "POST"
        && !request.upgrade
        && request.path == registration::DIAGRAM_DRAWS_PATH
    {
        use registration::Code;
        let result = (|| {
            let service = registration.ok_or(Code::Unavailable)?;
            let device = service
                .lock()
                .map_err(|_| Code::Unavailable)?
                .diagram_report_device(request.context.as_deref())?;
            let report = crate::page::diagram_draws::Report::parse(&request.body)
                .map_err(|_| Code::Invalid)?;
            let stop = sync
                .ok_or(Code::Unavailable)?
                .owner_page_token(&device, &report.page_id)
                .ok_or(Code::Denied)?;
            let key =
                crate::keyring::Keyring::read(&browser.layout).map_err(|_| Code::Unavailable)?;
            let store = Store::read(&browser.layout).map_err(|_| Code::Unavailable)?;
            let exe = std::env::current_exe().map_err(|_| Code::Unavailable)?;
            let mut decoder = crate::decoder::Decoder::new(exe).map_err(|_| Code::Unavailable)?;
            let page = crate::page::read_blocks(&store, &key, &report.page_id, &mut decoder)
                .map_err(|_| Code::Conflict)?;
            store.close().map_err(|_| Code::Unavailable)?;
            service
                .lock()
                .map_err(|_| Code::Unavailable)?
                .record_diagram_report(request.context.as_deref(), &stop, &page, &report)
        })();
        let (status, body) = match result {
            Ok(accepted) => (200, serde_json::json!({ "accepted": accepted })),
            Err(code) => (code.status(), serde_json::json!({ "code": code.text() })),
        };
        let _ = response_as(
            &mut socket,
            status,
            body.to_string().as_bytes(),
            "application/json",
        );
        return;
    }
    if request.method == "POST"
        && !request.upgrade
        && request.path == registration::WORK_NUMBERS_PATH
    {
        let result = registration
            .ok_or(registration::Code::Unavailable)
            .and_then(|service| {
                service
                    .lock()
                    .map_err(|_| registration::Code::Unavailable)?
                    .work_numbers(request.context.as_deref(), &request.body)
            });
        let (status, body) = match result {
            Ok(bytes) => (200, bytes),
            Err(code) => (
                code.status(),
                serde_json::to_vec(&serde_json::json!({"code":code.text()})).expect("error JSON"),
            ),
        };
        let _ = response_as(&mut socket, status, &body, "application/json");
        return;
    }
    if request.method == "POST"
        && !request.upgrade
        && request.path == registration::WORK_ACTIVITY_PATH
    {
        // Work home (#6474): one bounded batch on the browser's own events; the list answer never
        // waits for it and shows these observations on its next read.
        let result = (|| {
            let owners = registration
                .ok_or(registration::Code::Unavailable)?
                .lock()
                .map_err(|_| registration::Code::Unavailable)?
                .work_activity_owners(request.context.as_deref(), &request.body)?;
            let observed = browser
                .work_facts
                .activities(&owners, &std::sync::atomic::AtomicBool::new(false));
            let rows: serde_json::Map<String, serde_json::Value> = observed
                .into_iter()
                .map(|(owner, activity)| {
                    (
                        owner,
                        serde_json::json!({
                            "state": activity.state,
                            "lastActivityMs": activity.last_activity_ms,
                            "observedAtMs": activity.observed_at_ms,
                        }),
                    )
                })
                .collect();
            serde_json::to_vec(&serde_json::json!({ "owners": rows }))
                .map_err(|_| registration::Code::Unavailable)
        })();
        let (status, body) = match result {
            Ok(bytes) => (200, bytes),
            Err(code) => (
                code.status(),
                serde_json::to_vec(&serde_json::json!({"code":code.text()})).expect("error JSON"),
            ),
        };
        let _ = response_as(&mut socket, status, &body, "application/json");
        return;
    }
    if request.method == "POST" && !request.upgrade && request.path == registration::WORK_FACTS_PATH
    {
        let result = (|| {
            let service = registration.ok_or(registration::Code::Unavailable)?;
            let registration::WorkFactsInput {
                device,
                page,
                projection,
                never_written,
                last_activity_at_ms,
                prefix,
                repository,
                numbers,
                numbered_blocks,
                exclusion,
                block,
                number,
                fingerprint,
            } = service
                .lock()
                .map_err(|_| registration::Code::Unavailable)?
                .work_facts_input(request.context.as_deref(), &request.body)?;
            let server = sync.ok_or(registration::Code::Unavailable)?;
            let stop = server
                .owner_page_token(&device, &page)
                .ok_or(registration::Code::Denied)?;
            let projection = match projection {
                Some(projection) => projection,
                None if never_written => crate::summary::SummaryProjection {
                    answer_bindings: Vec::new(),
                    summary: crate::summary::Summary {
                        comments: 0,
                        waiting: false,
                        needs_you: 0,
                        author: None,
                        icon: None,
                        todo_count: None,
                        work: None,
                    },
                    readings: Vec::new(),
                    needs: Vec::new(),
                    latest: None,
                    pr_links: Some(Vec::new()),
                    todo_counts: Some((0, 0)),
                    todo_items: Vec::new(),
                    sections: Vec::new(),
                    sections_omitted: false,
                },
                None => {
                    return Ok(
                        serde_json::json!({"pageId":page,"known":false,"pulls":[],"state":"unknown","activity":null,"lastActivityAtMs":last_activity_at_ms,"asOfMs":registration::now_ms()?}),
                    );
                }
            };
            let fields = projection.summary.work.as_ref().map(|work| &work.fields);
            let owner = fields
                .and_then(|fields| fields.pointer("/owner/id"))
                .and_then(serde_json::Value::as_str);
            let activity_read = owner.map(|owner| browser.work_facts.activity(owner, &stop));
            let mut busy_unknown = activity_read.as_ref().is_some_and(|read| read.busy_unknown);
            let activity = activity_read.and_then(|read| read.observation);
            let owner_activity = match activity.as_ref() {
                Some(activity) => activity.activity(),
                None if owner.is_none() => crate::work_index::OwnerActivity::Other,
                None => crate::work_index::OwnerActivity::Unknown,
            };
            let known = projection.pr_links.is_some();
            let todo = block
                .as_deref()
                .and_then(|id| projection.todo_items.iter().find(|todo| todo.id == id));
            let mut links = if let Some(todo) = todo {
                let mut urls = Vec::new();
                crate::work_facts::text_urls(&todo.text, &mut urls);
                crate::work_facts::pulls(urls).unwrap_or_default()
            } else {
                projection.pr_links.unwrap_or_default()
            };
            let explicit = links.len();
            let mut pulls = Vec::new();
            let mut statuses = Vec::new();
            // A page may link many PRs; keep one refresh bounded even when every provider is slow.
            let fact_deadline = Instant::now() + Duration::from_secs(30);
            let item = block
                .as_ref()
                .map_or_else(|| page.clone(), |id| format!("{page}:{id}"));
            let mut ignored_urls = Vec::new();
            let mut todo_statuses = Vec::new();
            if exclusion.is_some() && (number.is_none() || repository.is_none()) {
                return Err(registration::Code::Invalid);
            }
            let mut discovery = "unconfigured";
            if let (Some(repo), Some(number)) = (&repository, &number) {
                let repo_key = repo.to_ascii_lowercase();
                let store = if exclusion.is_some() {
                    Store::write_existing(&browser.layout)
                } else {
                    Store::read(&browser.layout)
                }
                .map_err(|_| registration::Code::Unavailable)?;
                if let Some(change) = exclusion {
                    let link = crate::work_facts::PullLink::parse(&change.url)
                        .ok_or(registration::Code::Invalid)?;
                    let pr = i64::try_from(link.number).map_err(|_| registration::Code::Invalid)?;
                    if !repo.eq_ignore_ascii_case(&format!("{}/{}", link.owner, link.repo))
                        || stop.load(Ordering::Acquire)
                    {
                        return Err(registration::Code::Invalid);
                    }
                    store
                        .set_title_exclusion(&item, &repo_key, pr, change.ignore)
                        .map_err(|_| registration::Code::Unavailable)?;
                }
                let ignored = store
                    .title_exclusions(&item, &repo_key)
                    .map_err(|_| registration::Code::Unavailable)?;
                ignored_urls.extend(
                    ignored
                        .iter()
                        .map(|n| format!("https://github.com/{repo}/pull/{n}")),
                );
                for (matched_number, matches, status) in browser
                    .work_facts
                    .discover(repo, &numbers, &stop, &|| {
                        !stop.load(Ordering::Acquire) && Instant::now() < fact_deadline
                    })
                    .map_err(|_| registration::Code::Invalid)?
                {
                    if &matched_number != number {
                        if block.is_none()
                            && !matches.is_empty()
                            && let Some(id) = numbered_blocks.get(&matched_number)
                            && let Some(todo) = projection.todo_items.iter().find(|t| &t.id == id)
                        {
                            let key = format!("{page}:{id}");
                            let ignored = store
                                .title_exclusions(&key, &repo_key)
                                .map_err(|_| registration::Code::Unavailable)?;
                            let mut facts = Vec::new();
                            let mut urls = Vec::new();
                            for link in matches
                                .iter()
                                .filter(|l| !ignored.contains(&(l.number as i64)))
                            {
                                let read = browser.work_facts.observe(
                                    &browser.layout,
                                    link,
                                    prefix.as_deref(),
                                    &stop,
                                    || {
                                        !stop.load(Ordering::Acquire)
                                            && Instant::now() < fact_deadline
                                    },
                                );
                                facts.push(
                                    read.fact
                                        .as_ref()
                                        .map_or(crate::work_index::PullRequestFact::Unknown, |f| {
                                            f.status()
                                        }),
                                );
                                urls.push(link.url());
                            }
                            if status != "complete" {
                                for fact in &mut facts {
                                    if matches!(
                                        fact,
                                        crate::work_index::PullRequestFact::Merged { .. }
                                    ) {
                                        *fact = crate::work_index::PullRequestFact::Unknown;
                                    }
                                }
                                facts.push(crate::work_index::PullRequestFact::Unknown);
                            }
                            let at = registration::now_ms()?;
                            let state = crate::work_index::computed_state(
                                Some((usize::from(todo.checked), 1)),
                                false,
                                todo.ask == Some("needs-you"),
                                Some(&facts),
                                crate::work_index::OwnerActivity::Other,
                                at,
                            );
                            todo_statuses.push((
                                key,
                                serde_json::json!({"state":state,"asOfMs":at,"pulls":urls}),
                            ));
                        }
                        continue;
                    }
                    discovery = status;
                    for link in matches {
                        if ignored.contains(&(link.number as i64)) {
                            continue;
                        }
                        if links.iter().any(|l| l.same_pull(&link)) {
                            continue;
                        }
                        if links.len() == 20 {
                            discovery = "partial";
                            break;
                        }
                        links.push(link);
                    }
                }
            }
            for link in &links {
                let observed = browser.work_facts.observe(
                    &browser.layout,
                    link,
                    prefix.as_deref(),
                    &stop,
                    || !stop.load(Ordering::Acquire) && Instant::now() < fact_deadline,
                );
                busy_unknown |= observed.busy_unknown;
                let fact = observed.fact;
                statuses.push(
                    fact.as_ref()
                        .map_or(crate::work_index::PullRequestFact::Unknown, |f| f.status()),
                );
                pulls.push(
                    serde_json::json!({"url":link.url(),"fact":fact.map(|fact| fact.json())}),
                );
            }
            if stop.load(Ordering::Acquire) {
                return Err(registration::Code::Denied);
            }
            if links.len() > explicit && discovery != "complete" {
                for fact in &mut statuses[explicit..] {
                    if matches!(fact, crate::work_index::PullRequestFact::Merged { .. }) {
                        *fact = crate::work_index::PullRequestFact::Unknown;
                    }
                }
                statuses.push(crate::work_index::PullRequestFact::Unknown);
            }
            let blocked = fields
                .and_then(|fields| fields.get("blocked"))
                .and_then(serde_json::Value::as_str)
                .is_some_and(|reason| !reason.is_empty());
            let as_of = registration::now_ms()?;
            let todos = todo
                .map(|t| (usize::from(t.checked), 1))
                .or(projection.todo_counts);
            let state = |needs_you| {
                crate::work_index::computed_state(
                    todos,
                    blocked,
                    needs_you,
                    known.then_some(statuses.as_slice()),
                    owner_activity,
                    as_of,
                )
            };
            let page_state = state(projection.summary.waiting);
            // A page of blocks marks its waiting questions in its outline (#6997), and only
            // questions wait on one: its own status names the rest of its work. `state` keeps
            // them for the page list, so Work home still finds the page.
            let own_state = (todo.is_none() && projection.todo_counts.is_some())
                .then(|| state(false))
                .filter(|own| *own != page_state);
            let state = page_state;
            let activity = activity.map(|activity| serde_json::json!({"state":activity.state,"lastActivityMs":activity.last_activity_ms,"observedAtMs":activity.observed_at_ms}));
            // Each section reads the facts of the PRs it links to, read once above for the page
            // (#6619).
            let sections = crate::sections::summary(&projection.sections, |section| {
                let facts: Option<Vec<_>> = known.then(|| {
                    section
                        .pulls
                        .iter()
                        .map(|link| {
                            links
                                .iter()
                                .position(|candidate| candidate == link)
                                .and_then(|at| statuses.get(at).copied())
                                .unwrap_or(crate::work_index::PullRequestFact::Unknown)
                        })
                        .collect()
                });
                section.state(facts.as_deref(), as_of)
            });
            let mut result = serde_json::json!({"pageId":page,"known":known,"pulls":pulls,"state":state,"activity":activity,"lastActivityAtMs":last_activity_at_ms,"asOfMs":as_of,"sections":sections});
            if number.is_some() {
                result["titleDiscovery"] = serde_json::json!({"state":discovery,"number":number,"explicitCount":explicit,"ignored":ignored_urls});
            }
            if projection.sections_omitted {
                result["sectionsOmitted"] = serde_json::json!(true);
            }
            if let Some(own) = own_state {
                result["ownState"] = serde_json::json!(own);
            }
            let current = service
                .lock()
                .map_err(|_| registration::Code::Unavailable)?
                .work_facts_input(request.context.as_deref(), &request.body)?;
            if current.fingerprint != fingerprint
                || current.repository != repository
                || current.number != number
                || stop.load(Ordering::Acquire)
            {
                return Err(registration::Code::Unavailable);
            }
            if !busy_unknown && let Ok(store) = Store::write_existing(&browser.layout) {
                let _ = store.remember_work_status(&item, &fingerprint, &result);
                for (key, status) in todo_statuses {
                    let _ = store.remember_work_status(&key, &fingerprint, &status);
                }
            }
            if stop.load(Ordering::Acquire) {
                return Err(registration::Code::Denied);
            }
            Ok(result)
        })();
        let (status, body) = match result {
            Ok(value) => (200, serde_json::to_vec(&value).expect("work facts JSON")),
            Err(code) => (
                code.status(),
                serde_json::to_vec(&serde_json::json!({"code":code.text()})).expect("error JSON"),
            ),
        };
        let _ = response_as(&mut socket, status, &body, "application/json");
        return;
    }
    if request.method == "GET"
        && !request.upgrade
        && let Some((page, include_answer_bindings)) = summary_details_page(&request.path)
    {
        let result = if !request.body.is_empty() {
            Err(registration::Code::Invalid)
        } else {
            registration
                .ok_or(registration::Code::Unavailable)
                .and_then(|service| {
                    service
                        .lock()
                        .map_err(|_| registration::Code::Unavailable)?
                        .page_summary_details(
                            request.context.as_deref(),
                            page,
                            include_answer_bindings,
                        )
                })
        };
        let (status, body) = match result {
            Ok(bytes) => (200, bytes),
            Err(code) => (
                code.status(),
                serde_json::to_vec(&serde_json::json!({"code":code.text()})).expect("error JSON"),
            ),
        };
        let _ = response_as(&mut socket, status, &body, "application/json");
        return;
    }
    if let Some(after) = page_list_after(&request.path) {
        let result = if request.method != "GET" || request.upgrade {
            Err(registration::Code::Invalid)
        } else {
            registration
                .ok_or(registration::Code::Unavailable)
                .and_then(|service| {
                    held_page_list(service, &socket, request.context.as_deref(), after)
                })
        };
        let (status, body) = match result {
            Ok(bytes) => (200, bytes),
            Err(code) => (
                code.status(),
                serde_json::to_vec(&serde_json::json!({"code":code.text()})).expect("error JSON"),
            ),
        };
        let _ = response_as(&mut socket, status, &body, "application/json");
        return;
    }
    if request.method == "GET"
        && matches!(request.path.as_str(), "/api/session" | "/api/pages")
        && !request.upgrade
    {
        let result = if request.path == "/api/session" {
            Registration::session(request.context.as_deref())
        } else {
            registration
                .ok_or(registration::Code::Unavailable)
                .and_then(|s| {
                    s.lock()
                        .map_err(|_| registration::Code::Unavailable)?
                        .pages(request.context.as_deref())
                })
        };
        let (status, body) = match result {
            Ok(bytes) => (200, bytes),
            Err(code) => (
                code.status(),
                serde_json::to_vec(&serde_json::json!({"code":code.text()})).expect("error JSON"),
            ),
        };
        let _ = response_as(&mut socket, status, &body, "application/json");
        return;
    }
    if request.method == "GET" && request.path == TEMPLATES && !request.upgrade {
        // Admitted as the page list is; the templates are folded outside the service lock.
        let result = registration
            .ok_or(registration::Code::Unavailable)
            .and_then(|service| {
                service
                    .lock()
                    .map_err(|_| registration::Code::Unavailable)?
                    .templates_source(request.context.as_deref())
            })
            .and_then(|open| Registration::templates(&open));
        let (status, body) = match result {
            Ok(bytes) => (200, bytes),
            Err(code) => (
                code.status(),
                serde_json::to_vec(&serde_json::json!({"code":code.text()})).expect("error JSON"),
            ),
        };
        let _ = response_as(&mut socket, status, &body, "application/json");
        return;
    }
    if request.method == "GET" && request.path == "/api/serve-release" && !request.upgrade {
        // Admission is the same device context as `/api/session`; the body is read-only.
        let (status, body) = match Registration::session(request.context.as_deref()) {
            Ok(_) => {
                let stale = browser.release.as_ref().and_then(|release| release.stale());
                let running = browser.release.as_ref().map(|release| release.version());
                (
                    200,
                    serde_json::to_vec(&match stale {
                        Some(stale) => {
                            let failed = browser.release.as_ref().and_then(|release| release.failed_version())
                                .as_ref() == Some(&stale.installed);
                            let mut value = serde_json::json!({"running": stale.running, "installed": stale.installed});
                            if failed { value["restartFailed"] = serde_json::json!(true); }
                            value
                        },
                        None => serde_json::json!({"running": running}),
                    })
                    .expect("release JSON"),
                )
            }
            Err(code) => (
                code.status(),
                serde_json::to_vec(&serde_json::json!({"code":code.text()})).expect("error JSON"),
            ),
        };
        let _ = response_as(&mut socket, status, &body, "application/json");
        return;
    }
    if request.upgrade {
        let accepted = request.method == "GET"
            && request.body.is_empty()
            && request.path == "/sync"
            && request.version.as_deref() == Some("13")
            && request.key.as_deref().is_some_and(websocket_key)
            && request.protocols.iter().any(|p| p == PROTOCOL);
        if !accepted
            && request.path == "/sync"
            && request.protocols.iter().any(|p| p == STALE_PROTOCOL)
            && let Some(key) = request.key.as_deref().filter(|key| websocket_key(key))
        {
            upgrade_required(&mut socket, key);
            return;
        }
        let Some(key) = request.key.filter(|_| accepted) else {
            let _ = response(&mut socket, 400, b"INVALID", false);
            return;
        };
        let token = match crate::readers::upgrade_token(&request.protocols) {
            Ok(token) => token,
            Err(code) => {
                let _ = response(&mut socket, code.status(), code.text().as_bytes(), false);
                return;
            }
        };
        let reader = token.is_some();
        if request.owner.is_none() && token.is_none() {
            let _ = response(&mut socket, 403, b"DENIED", false);
            return;
        }
        let Some(server) = sync else {
            let _ = response(&mut socket, 403, b"DENIED", false);
            return;
        };
        // Publish the retained tunnel under the sync lock, serializing admission
        // with durable revocation even before the peer has sent hello.
        let mut admitted = Err(registration::Code::Unavailable);
        let retained = match socket.try_clone() {
            Ok(s) => Arc::new(s),
            Err(_) => return,
        };
        if server
            .update_admission(|admission| {
                admitted = (|| {
                    let mut service = admission
                        .0
                        .lock()
                        .map_err(|_| registration::Code::Unavailable)?;
                    if let Some(token) = token {
                        let (principal, device) = service.reader_upgrade(&token)?;
                        active
                            .lock()
                            .map_err(|_| registration::Code::Unavailable)?
                            .push((device, Arc::clone(&retained)));
                        return Ok(principal);
                    }
                    service.active_device(request.context.as_deref(), registration::now_ms()?)?;
                    let context: Value = serde_json::from_str(
                        request
                            .context
                            .as_deref()
                            .ok_or(registration::Code::Denied)?,
                    )
                    .map_err(|_| registration::Code::Denied)?;
                    let device = context["deviceId"]
                        .as_str()
                        .ok_or(registration::Code::Denied)?
                        .to_owned();
                    active
                        .lock()
                        .map_err(|_| registration::Code::Unavailable)?
                        .push((device.clone(), Arc::clone(&retained)));
                    Ok(device)
                })();
            })
            .is_err()
        {
            return;
        }
        let device = match admitted {
            Ok(device) => device,
            Err(code) => {
                let _ = response(&mut socket, code.status(), code.text().as_bytes(), false);
                return;
            }
        };
        let _guard = TunnelGuard {
            active,
            socket: retained,
        };
        let reserved = live
            .fetch_update(Ordering::AcqRel, Ordering::Acquire, |n| {
                (n < tunnels.cap).then_some(n + 1)
            })
            .is_ok();
        if !reserved {
            let _ = server.update_admission(|a| {
                if let Ok(mut s) = a.0.lock() {
                    s.release_reader(&device);
                }
            });
            let _ = response(&mut socket, 503, b"CAPACITY", false);
            return;
        }
        let mut object_peer = Err(crate::object_channel::Missing::Unavailable);
        let _ = server.update_admission(|admission| {
            object_peer = objects.peer(
                request.origin.as_deref(),
                device.clone(),
                request.context.clone(),
                reader,
                admission.clone(),
            );
        });
        drive(
            socket,
            &key,
            tunnels.idle,
            server,
            device.clone(),
            request.prefetched,
            PeerSetup {
                objects: object_peer,
                commit_position: request.protocols.iter().any(|p| p == COMMIT_POSITION),
                mint_batch: request.protocols.iter().any(|p| p == MINT_BATCH_PROTOCOL),
            },
        );
        let _ = server.update_admission(|a| {
            if let Ok(mut s) = a.0.lock() {
                s.release_reader(&device);
            }
        });
        live.fetch_sub(1, Ordering::AcqRel);
        return;
    }
    if request.path.starts_with("/p/") || request.path.starts_with("/read/") {
        let id = request.path.split('/').nth(2).unwrap_or_default();
        if request.method != "GET"
            || request.path.matches('/').count() != 2
            || !(4..=64).contains(&id.len())
            || !id
                .bytes()
                .all(|b| b.is_ascii_alphanumeric() || matches!(b, b'_' | b'-'))
        {
            let _ = response(&mut socket, 404, b"NOT FOUND", false);
            return;
        }
        let Some(mount) = crate::short_links::mounted_root(request.mount.as_deref()) else {
            let _ = response(&mut socket, 400, b"INVALID", false);
            return;
        };
        // Public bootstrap never consults the page or link catalog, even for a known device.
        let reader = request.path.starts_with("/read/");
        let html = if reader {
            browser
                .app
                .as_ref()
                .and_then(|app| app.find("/reader.html"))
                .and_then(|(_, bytes)| std::str::from_utf8(bytes).ok())
                .map(|html| {
                    html.replace("./assets/", &format!("{mount}assets/"))
                        .replace(
                            "</head>",
                            &format!("<meta name=\"tmt-colab-mount\" content=\"{mount}\"></head>"),
                        )
                })
        } else {
            Some(public_entry(browser, mount))
        };
        if let Some(html) = html {
            let _ = response_with_policy(
                &mut socket,
                200,
                html.as_bytes(),
                "text/html; charset=utf-8",
                assets::POLICY,
            );
        } else {
            let _ = response(&mut socket, 503, b"UNAVAILABLE", false);
        }
        return;
    }
    if request.method == "GET"
        && request.path == "/"
        && request.owner.is_none()
        && let Some(mount) = crate::short_links::mounted_root(request.mount.as_deref())
    {
        let html = public_entry(browser, mount);
        let _ = response_with_policy(
            &mut socket,
            200,
            html.as_bytes(),
            "text/html; charset=utf-8",
            assets::POLICY,
        );
        return;
    }
    if request.method == "GET"
        && let Some(file) = assets::anonymous_file(&request.path)
    {
        if file == crate::chrome::STYLESHEET_PATH {
            let _ = response_with_policy(
                &mut socket,
                200,
                crate::chrome::stylesheet().as_bytes(),
                "text/css; charset=utf-8",
                assets::POLICY,
            );
        } else if let Some((kind, bytes)) = browser.app.as_ref().and_then(|app| app.find(file)) {
            let policy = if file == "/renderer.html" {
                assets::RENDERER_POLICY
            } else {
                assets::POLICY
            };
            let _ = if assets::is_runtime_chunk(file) {
                response_immutable(&mut socket, bytes, kind, policy)
            } else {
                response_with_policy(&mut socket, 200, bytes, kind, policy)
            };
        } else {
            let _ = response(&mut socket, 404, b"NOT FOUND", false);
        }
        return;
    }
    if request.method == "GET"
        && request.owner.is_some()
        && let Some(app) = &browser.app
    {
        if request.path == "/assets/colab-module.js"
            && let Some(location) = app.versioned_module_location()
        {
            let _ = response_with_headers(
                &mut socket,
                307,
                b"",
                "text/plain; charset=utf-8",
                assets::POLICY,
                &format!("Location: {location}\r\n"),
            );
            return;
        }
        if let Some((kind, bytes)) = app.versioned_asset(&request.path) {
            let _ = if kind == "text/javascript; charset=utf-8" {
                write_response(
                    &mut socket,
                    200,
                    bytes,
                    kind,
                    assets::POLICY,
                    PRIVATE_IMMUTABLE,
                    limits::RESPONSE,
                )
            } else {
                response_with_policy(&mut socket, 200, bytes, kind, assets::POLICY)
            };
            return;
        }
        if let Some((kind, bytes)) = app.find(&request.path) {
            let policy = if request.path == "/renderer.html" {
                assets::RENDERER_POLICY
            } else {
                assets::POLICY
            };
            if matches!(request.path.as_str(), "/" | "/index.html")
                && let Ok(html) = std::str::from_utf8(bytes)
            {
                let mut html = app.version_index(html);
                // Legacy entry discovery can canonicalize the visible URL to a short link.
                if let Some(mount) = crate::short_links::mounted_root(request.mount.as_deref()) {
                    html = html.replace(
                        "</head>",
                        &format!("<meta name=\"tmt-colab-mount\" content=\"{mount}\"></head>"),
                    );
                }
                let _ = response_with_policy(&mut socket, 200, html.as_bytes(), kind, policy);
            } else {
                let _ = response_with_policy(&mut socket, 200, bytes, kind, policy);
            }
            return;
        }
    }
    // A page's deep link (Home's recent pages, #4218): the app keeps one mounted entry, so the
    // owner is sent on to it with the page as the fragment target it already accepts. Static
    // markup only; anyone else gets the plain not-found below.
    if request.method == "GET"
        && request.owner.is_some()
        && let Some(page) = request.path.strip_prefix("/pages/")
        && tmt_colab_model::values::generated_id(page).is_ok()
    {
        let target = format!("../#path=%2Fpages%2F{page}");
        let html = format!(
            "<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\">\
             <meta name=\"referrer\" content=\"no-referrer\">\
             <meta http-equiv=\"refresh\" content=\"0;url={target}\"><title>Colab</title></head>\
             <body><a href=\"{target}\">Open the page in Colab</a></body></html>"
        );
        let _ = response_with_policy(
            &mut socket,
            200,
            html.as_bytes(),
            "text/html; charset=utf-8",
            assets::POLICY,
        );
        return;
    }
    if request.path.starts_with("/assets/")
        || request.path == "/index.html"
        || request.path == "/renderer.html"
        || request.path == "/reader.html"
        || request.path == "/THIRD-PARTY-NOTICES.txt"
    {
        let (status, bytes): (_, &[u8]) = if request.owner.is_none() {
            (403, b"DENIED")
        } else {
            (404, b"NOT FOUND")
        };
        let _ = response(&mut socket, status, bytes, false);
        return;
    }
    if request.method != "GET" || request.path != "/" {
        let _ = response(&mut socket, 404, b"NOT FOUND", false);
        return;
    }
    let recovery = request.owner.is_none()
        && browser
            .app
            .as_ref()
            .is_some_and(|app| app.find("/assets/recovery.js").is_some());
    let page = guidance_page(
        request.owner.as_deref(),
        &browser.space_id,
        "./",
        "",
        recovery,
    );
    let _ = response_with_policy(
        &mut socket,
        200,
        page.as_bytes(),
        "text/html; charset=utf-8",
        assets::POLICY,
    );
}
/// This entry contains no inventory or authority; all owner assets remain admitted.
fn public_entry(browser: &Browser, mount: &str) -> String {
    let meta = format!("<meta name=\"tmt-colab-mount\" content=\"{mount}\">");
    let recovery = browser
        .app
        .as_ref()
        .is_some_and(|app| app.find("/assets/recovery.js").is_some());
    guidance_page(None, "", mount, &meta, recovery)
}
fn guidance_page(
    owner: Option<&str>,
    space: &str,
    assets: &str,
    meta: &str,
    recovery: bool,
) -> String {
    let (eyebrow, heading, detail) = match owner {
        Some(name) => (
            "Signed-in space",
            "Update Colab to open this page",
            format!(
                "<p>Colab space {} is running. You are signed in as {}.</p><p>Update Colab on this machine, then restart the serving process.</p><div class=\"tmt-ui-command\"><code class=\"tmt-ui-command-text\">tmt extension upgrade colab</code></div>",
                escape(space),
                escape(name),
            ),
        ),
        None => (
            "Private space",
            if recovery {
                "Opening Colab"
            } else {
                "Could not reconnect"
            },
            "<p>Reopen the page to try again.</p>".into(),
        ),
    };
    let stylesheet = format!("<link rel=\"stylesheet\" href=\"{assets}assets/chrome.css\">");
    let screen_title = if owner.is_some() {
        "App unavailable"
    } else {
        "Open Colab"
    };
    let recovery_status = if recovery {
        "<p id=\"colab-recovery-status\" class=\"guidance-status\" role=\"status\">Opening your paired browser…</p>"
    } else {
        ""
    };
    let hidden = if recovery { " hidden" } else { "" };
    let script = if recovery {
        format!("<script type=\"module\" src=\"{assets}assets/recovery.js\"></script>")
    } else {
        String::new()
    };
    // Lucide Diamond/Circle geometry (lucide-react 1.52.0, ISC); text carries the state.
    let mark = "<svg class=\"guidance-mark lucide\" aria-hidden=\"true\" xmlns=\"http://www.w3.org/2000/svg\" viewBox=\"0 0 24 24\" fill=\"none\" stroke=\"currentColor\"><path d=\"M2.7 10.3a2.41 2.41 0 0 0 0 3.41l7.59 7.59a2.41 2.41 0 0 0 3.41 0l7.59-7.59a2.41 2.41 0 0 0 0-3.41l-7.59-7.59a2.41 2.41 0 0 0-3.41 0Z\"/></svg>";
    let mark = if owner.is_some() {
        mark
    } else {
        "<svg class=\"guidance-mark lucide\" aria-hidden=\"true\" xmlns=\"http://www.w3.org/2000/svg\" viewBox=\"0 0 24 24\" fill=\"none\" stroke=\"currentColor\"><circle cx=\"12\" cy=\"12\" r=\"10\"/></svg>"
    };
    let (state, state_label) = if owner.is_some() {
        ("waiting", "Update needed")
    } else {
        ("muted", "not connected")
    };
    // The browser leaf's static-host header mark; socket tests enforce byte equality.
    let brand_mark =
        include_str!("../../../../../design/browser-ui/generated/brand-mark-static.svg").trim();
    format!(
        "<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\"><meta name=\"viewport\" content=\"width=device-width, initial-scale=1\"><title>Colab</title>{meta}{stylesheet}</head><body class=\"guidance\"><div id=\"root\"><header class=\"tmt-ui-header\"><span class=\"tmt-ui-brand\">{brand_mark}<span class=\"tmt-ui-wordmark\">Colab</span></span><h1 class=\"tmt-ui-title\">{screen_title}</h1><div class=\"tmt-ui-actions\"></div></header><main class=\"guidance-main\"><section class=\"guidance-card tmt-ui-notice\" data-tone=\"{state}\"><div class=\"tmt-ui-notice-eyebrow\">{eyebrow}</div><div class=\"tmt-ui-notice-mark\"><span aria-hidden=\"true\">{mark}</span><span>{state_label}</span></div><h2 class=\"tmt-ui-notice-heading\">{heading}</h2><div class=\"tmt-ui-notice-body\">{recovery_status}<div id=\"colab-guidance\" class=\"guidance-detail\"{hidden}>{detail}</div></div></section></main></div>{script}</body></html>"
    )
}
type ActiveTunnels = Arc<Mutex<Vec<(String, Arc<UnixStream>)>>>;
struct TunnelGuard<'a> {
    active: &'a ActiveTunnels,
    socket: Arc<UnixStream>,
}
impl Drop for TunnelGuard<'_> {
    fn drop(&mut self) {
        if let Ok(mut active) = self.active.lock() {
            active.retain(|(_, socket)| !Arc::ptr_eq(socket, &self.socket));
        }
    }
}
#[derive(serde::Deserialize)]
#[serde(tag = "type", deny_unknown_fields)]
enum DeviceEvent {
    #[serde(rename = "device.revoked")]
    Revoked {
        #[serde(rename = "deviceId")]
        device: String,
        #[serde(rename = "grantRevision")]
        revision: u64,
    },
    #[serde(rename = "device.renamed")]
    Renamed {
        #[serde(rename = "deviceId")]
        device: String,
        #[serde(rename = "grantRevision")]
        revision: u64,
        name: String,
    },
}
fn apply_event(
    body: &[u8],
    server: Option<&Server<OwnerAdmission>>,
    active: &ActiveTunnels,
) -> std::result::Result<bool, registration::Code> {
    use registration::Code;
    let event: DeviceEvent = serde_json::from_slice(body).map_err(|_| Code::Invalid)?;
    let (device, revision) = match &event {
        DeviceEvent::Revoked { device, revision }
        | DeviceEvent::Renamed {
            device, revision, ..
        } => (device, *revision),
    };
    tmt_colab_model::values::generated_id(device)?;
    if revision == 0 || revision > 9_007_199_254_740_991 {
        return Err(Code::Invalid);
    }
    if let DeviceEvent::Renamed { name, .. } = &event {
        if name.is_empty()
            || name.len() > 64
            || name.trim().is_empty()
            || name.chars().any(char::is_control)
        {
            return Err(Code::Invalid);
        }
        // Colab owns no remote presentation state or rename effects.
        return Ok(false);
    }
    let mut result = Err(Code::Unavailable);
    server
        .ok_or(Code::Unavailable)?
        .update_admission(|admission| {
            result = (|| {
                // Lock the handles before committing so a poisoned registry cannot
                // acknowledge a tombstone whose tunnels were left open.
                let mut handles = active.lock().map_err(|_| Code::Unavailable)?;
                let effect = admission
                    .0
                    .lock()
                    .map_err(|_| Code::Unavailable)?
                    .revoke_event(device, revision)
                    .map_err(|_| Code::Unavailable)?;
                if effect != registration::Revocation::Unchanged {
                    handles.retain(|(id, socket)| {
                        if id != device {
                            return true;
                        }
                        let _ = socket.shutdown(std::net::Shutdown::Both);
                        false
                    });
                }
                Ok(effect == registration::Revocation::MembershipChanged)
            })();
        })
        .map_err(|_| Code::Unavailable)?;
    result
}
/// Sync first, then Registration, matching upgrade/event and per-turn admission.
/// The callback commits owner effects before pending subscriptions are rechecked.
/// Reserved local routes derive authority from the socket, never forwarded headers.
fn local_denied(request: &Request) -> bool {
    request.context.is_some() || request.event.is_some()
}
/// Open a staging slot for a page that can take an attachment now. StagingSlots no one is going to
/// finish are swept first, and the original of an aged started slot is discarded before it goes.
fn attach_stage(
    request: &Request,
    slots: &StagingSlots,
    objects: &ChannelOwner,
    source: &crate::page::save::SourceOpener,
) -> Result<Vec<u8>> {
    use crate::attachments::attach_ipc::{Staged, parse_stage, stage_reply};
    let (page, filename) = parse_stage(&request.body)?;
    let now = registration::now_ms()?;
    objects.sweep_slots(slots, source, now);
    {
        let view = source()?;
        crate::page::snapshot(&view.store, &view.keyring, &page, true)?;
    }
    let slot = slots.create(&page, &filename, now)?;
    stage_reply(&Staged {
        slot: slot.id().to_owned(),
        path: slot.source_path().to_string_lossy().into_owned(),
    })
}
/// Seal, upload and publish the staged file of one slot, within one budget counted from when the
/// request was read.
fn attach_run(
    request: &Request,
    slots: &StagingSlots,
    objects: &ChannelOwner,
    source: &crate::page::save::SourceOpener,
    sync: Option<&Server<OwnerAdmission>>,
) -> Result<Vec<u8>> {
    use crate::attachments::attach_ipc::{Attached, attach_reply, parse_attach};
    use tmt_colab_model::{attachment::AttachmentSelector, values};
    let (page, slot, digest) = parse_attach(&request.body)?;
    let deadline = request.received + limits::ATTACH_BUDGET;
    // One attach per slot at a time: a retry that overlaps the first waits, then finds it done.
    let _claim = slots.claim(&slot, deadline)?;
    let slot = slots.load(&slot)?;
    if slot.record.page != page {
        return Err(crate::page::Fault::Missing.into());
    }
    let publisher = ServePublish(sync.ok_or(crate::page::Fault::Unavailable)?);
    let attached =
        objects.attach_root_local(slot, digest, Arc::clone(source), &publisher, deadline)?;
    let descriptor = attached.descriptor;
    let descriptor_hash: String = descriptor
        .hash()?
        .iter()
        .map(|byte| format!("{byte:02x}"))
        .collect();
    attach_reply(Attached {
        attachment_id: descriptor.attachment_id.clone(),
        descriptor_hash: descriptor_hash.clone(),
        filename: descriptor.filename.clone(),
        media_type: descriptor.media_type.clone(),
        plaintext_bytes: values::decimal(&descriptor.plaintext_bytes, true)?,
        reference: AttachmentSelector::DocumentCurrent {
            attachment_id: descriptor.attachment_id,
            descriptor_hash,
            content_revision: attached.revision,
        },
    })
}
/// The serve's single writer, driven in process for a publication the serve itself prepared.
pub(crate) struct ServePublish<'a>(pub(crate) &'a Server<OwnerAdmission>);
impl crate::object_channel::attach::Publish for ServePublish<'_> {
    fn publish(
        &self,
        key: &crate::keyring::Keyring,
        frozen: &crate::page::FrozenPublication,
    ) -> Result<crate::page::Published> {
        let body = crate::page::ipc::local_write_body(key, frozen)?;
        self.0
            .publish(&body, registration::now_ms()?, Instant::now())
    }
}
fn apply_management(
    request: &Request,
    space: &str,
    server: Option<&Server<OwnerAdmission>>,
) -> std::result::Result<management::Applied, management::Code> {
    use management::Code;
    server.ok_or(Code::Unavailable)?.manage(|admission| {
        let mut service = admission.0.lock().map_err(|_| Code::Unavailable)?;
        let now = registration::now_ms().map_err(|_| Code::Unavailable)?;
        if request.path == management::LOCAL_PATH {
            // Authority is this owned private Unix socket, not context headers.
            management::local(&mut service, space, &request.body, now)
        } else {
            management::browser(
                &mut service,
                space,
                request.context.as_deref(),
                &request.body,
                now,
            )
        }
    })
}
/// Count inbound bytes, including partial frames, for the existing idle bound.
struct Transport {
    socket: UnixStream,
    prefetched: std::io::Cursor<Vec<u8>>,
    received: Arc<Mutex<Instant>>,
}
impl Read for Transport {
    fn read(&mut self, bytes: &mut [u8]) -> std::io::Result<usize> {
        let n = if self.prefetched.position() < self.prefetched.get_ref().len() as u64 {
            self.prefetched.read(bytes)?
        } else {
            self.socket.read(bytes)?
        };
        if n > 0 {
            *self
                .received
                .lock()
                .map_err(|_| std::io::ErrorKind::Other)? = Instant::now();
        }
        Ok(n)
    }
}
impl Write for Transport {
    fn write(&mut self, bytes: &[u8]) -> std::io::Result<usize> {
        self.socket.write(bytes)
    }
    fn flush(&mut self) -> std::io::Result<()> {
        self.socket.flush()
    }
}
/// What the upgrade settled for the peer before its socket runs.
struct PeerSetup {
    objects:
        std::result::Result<crate::object_channel::PeerObjects, crate::object_channel::Missing>,
    /// It offered `COMMIT_POSITION`.
    commit_position: bool,
    mint_batch: bool,
}
fn drive(
    mut socket: UnixStream,
    key: &str,
    idle: Duration,
    server: &Server<OwnerAdmission>,
    device: String,
    prefetched: Vec<u8>,
    setup: PeerSetup,
) {
    let PeerSetup {
        mut objects,
        commit_position,
        mint_batch,
    } = setup;
    let protocol = if mint_batch {
        MINT_BATCH_PROTOCOL
    } else {
        PROTOCOL
    };
    let accept = tungstenite::handshake::derive_accept_key(key.as_bytes());
    let head = format!(
        "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: {accept}\r\nSec-WebSocket-Protocol: {protocol}\r\n\r\n"
    );
    if socket.set_write_timeout(Some(limits::RESPONSE)).is_err()
        || socket.write_all(head.as_bytes()).is_err()
        || socket.set_nonblocking(true).is_err()
    {
        return;
    }
    let readiness = match socket.try_clone() {
        Ok(s) => s,
        Err(_) => return,
    };
    let received = Arc::new(Mutex::new(Instant::now()));
    let transport = Transport {
        socket,
        prefetched: std::io::Cursor::new(prefetched),
        received: Arc::clone(&received),
    };
    let Ok(mut connection) = server.connect(transport, device) else {
        return;
    };
    if commit_position {
        connection.report_commit_positions();
    }
    if mint_batch && let Ok(objects) = &mut objects {
        objects.negotiate_batch_mint();
    }
    connection.attach_objects(objects);
    let mut watch_reply_ready = true;
    loop {
        if received.lock().map_or(true, |last| last.elapsed() >= idle) {
            break;
        }
        match connection.poll() {
            Progress::Closed => break,
            Progress::Advanced => continue,
            Progress::Pending => {
                let reply_ready = connection
                    .object_reply_ready()
                    .filter(|_| watch_reply_ready);
                match wait_for_sync(&readiness, connection.pending_write(), reply_ready) {
                    Ok(watch) => watch_reply_ready = watch,
                    Err(nix::errno::Errno::EINTR) => {}
                    Err(_) => break,
                }
            }
        }
    }
    let _ = readiness.shutdown(std::net::Shutdown::Both);
}
/// A wake schedules another ordinary poll turn. Only that turn can admit and publish a reply.
fn wait_for_sync(
    socket: &UnixStream,
    pending_write: bool,
    reply_ready: Option<&UnixStream>,
) -> nix::Result<bool> {
    let socket = PollFd::new(socket.as_fd(), sync_interest(pending_write));
    let Some(mut wake) = reply_ready else {
        // The timer also services ordinary fanout and acquisition/write deadlines.
        poll(&mut [socket], 20u16)?;
        return Ok(false);
    };
    let mut events = [socket, PollFd::new(wake.as_fd(), PollFlags::POLLIN)];
    poll(&mut events, 20u16)?;
    let flags = events[1].revents().unwrap_or_else(PollFlags::empty);
    if flags.contains(PollFlags::POLLIN) {
        let mut bytes = [0; 64];
        loop {
            match wake.read(&mut bytes) {
                Ok(0) => return Ok(false),
                Ok(_) => {}
                Err(error) if error.kind() == std::io::ErrorKind::Interrupted => {}
                Err(error) if error.kind() == std::io::ErrorKind::WouldBlock => break,
                Err(_) => return Ok(false),
            }
        }
    }
    // A terminated worker must not leave a permanently readable hangup in the poll set.
    Ok(!flags.intersects(PollFlags::POLLHUP | PollFlags::POLLERR | PollFlags::POLLNVAL))
}

fn sync_interest(pending_write: bool) -> PollFlags {
    let mut flags = PollFlags::POLLIN;
    if pending_write {
        flags |= PollFlags::POLLOUT;
    }
    flags
}
/// RFC 6455: the key is the base64 of exactly 16 bytes, so 22 symbols (the
/// last one carrying no unused bits) and `==`.
fn websocket_key(key: &str) -> bool {
    const ALPHABET: &[u8] = b"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
    let bytes = key.as_bytes();
    bytes.len() == 24
        && bytes.ends_with(b"==")
        && bytes[..22].iter().all(|b| ALPHABET.contains(b))
        && ALPHABET
            .iter()
            .position(|b| *b == bytes[21])
            .is_some_and(|value| value & 0b1111 == 0)
}
fn escape(text: &str) -> String {
    text.replace('&', "&amp;")
        .replace('<', "&lt;")
        .replace('>', "&gt;")
        .replace('"', "&quot;")
}
fn response(socket: &mut UnixStream, status: u16, body: &[u8], html: bool) -> std::io::Result<()> {
    let kind = if html {
        "text/html; charset=utf-8"
    } else {
        "text/plain; charset=utf-8"
    };
    response_as(socket, status, body, kind)
}
fn response_as(
    socket: &mut UnixStream,
    status: u16,
    body: &[u8],
    kind: &str,
) -> std::io::Result<()> {
    response_with_policy(socket, status, body, kind, POLICY)
}
fn response_with_policy(
    socket: &mut UnixStream,
    status: u16,
    body: &[u8],
    kind: &str,
    policy: &str,
) -> std::io::Result<()> {
    response_with_headers(socket, status, body, kind, policy, "")
}
fn response_with_headers(
    socket: &mut UnixStream,
    status: u16,
    body: &[u8],
    kind: &str,
    policy: &str,
    headers: &str,
) -> std::io::Result<()> {
    write_response(
        socket,
        status,
        body,
        kind,
        policy,
        &format!("{NO_STORE}{headers}"),
        limits::RESPONSE,
    )
}
/// A runtime chunk (#6085): its name carries its content hash, so a browser may keep it for good.
/// Every other response, including the shells that name the chunks, stays `no-store`.
fn response_immutable(
    socket: &mut UnixStream,
    body: &[u8],
    kind: &str,
    policy: &str,
) -> std::io::Result<()> {
    write_response(socket, 200, body, kind, policy, IMMUTABLE, limits::RESPONSE)
}
const IMMUTABLE: &str = "Cache-Control: public, max-age=31536000, immutable\r\n";
const PRIVATE_IMMUTABLE: &str = "Cache-Control: private, max-age=31536000, immutable\r\n";
const NO_STORE: &str = "Cache-Control: no-store\r\n";
/// One response written, and its peer's close awaited, within `wait` altogether. `headers` carries the
/// response's `Cache-Control` line (`NO_STORE` or `IMMUTABLE`) and any others.
fn write_response(
    socket: &mut UnixStream,
    status: u16,
    body: &[u8],
    kind: &str,
    policy: &str,
    headers: &str,
    wait: std::time::Duration,
) -> std::io::Result<()> {
    let deadline = Instant::now() + wait;
    let bytes = format!(
        "HTTP/1.1 {status} Response\r\nContent-Type: {kind}\r\nContent-Length: {}\r\nConnection: close\r\nContent-Security-Policy: {policy}\r\nReferrer-Policy: no-referrer\r\nX-Content-Type-Options: nosniff\r\n{headers}\r\n",
        body.len()
    );
    for mut bytes in [bytes.as_bytes(), body] {
        while !bytes.is_empty() {
            let remaining = deadline
                .checked_duration_since(Instant::now())
                .filter(|d| !d.is_zero())
                .ok_or(std::io::ErrorKind::TimedOut)?;
            socket.set_write_timeout(Some(remaining))?;
            match socket.write(bytes) {
                Ok(0) => return Err(std::io::ErrorKind::WriteZero.into()),
                Ok(n) => bytes = &bytes[n..],
                Err(e) if e.kind() == std::io::ErrorKind::Interrupted => continue,
                Err(e) => return Err(e),
            }
        }
    }
    socket.shutdown(std::net::Shutdown::Write)?;
    // FIN lets the peer finish reading the response before closing its write half.
    // Wait for that EOF: immediately readable bytes alone omit input in flight,
    // and a final close with unread input can reset a fully written capacity reply.
    // The write and drain share one deadline and the drain has a byte budget.
    socket.set_nonblocking(true)?;
    let mut discarded = [0; 1024];
    let mut remaining_bytes = limits::HEADER_BYTES + limits::HTTP_BODY_BYTES;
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
/// One request only; no pipelining, forwarded authority or HTTP transfer encoding.
fn acquire(socket: &mut UnixStream) -> std::result::Result<Request, u16> {
    let deadline = Instant::now() + limits::ACQUISITION;
    let mut bytes = Vec::new();
    let mut chunk = [0; 1024];
    let end = loop {
        if bytes.len() >= limits::HEADER_BYTES {
            return Err(413);
        }
        read(socket, &mut bytes, &mut chunk, deadline)?;
        if let Some(p) = bytes.windows(4).position(|w| w == b"\r\n\r\n") {
            break p + 4;
        }
    };
    if end > limits::HEADER_BYTES {
        return Err(413);
    }
    if bytes[..end].iter().enumerate().any(|(i, b)| {
        (*b == b'\n' && (i == 0 || bytes[i - 1] != b'\r'))
            || (*b == b'\r' && bytes.get(i + 1) != Some(&b'\n'))
    }) {
        return Err(400);
    }
    let mut fields = [httparse::EMPTY_HEADER; limits::HEADER_FIELDS];
    let mut parsed = httparse::Request::new(&mut fields);
    if parsed.parse(&bytes[..end]).map_err(|_| 400u16)? != httparse::Status::Complete(end)
        || parsed.version != Some(1)
    {
        return Err(400);
    }
    let mut seen = BTreeSet::new();
    let mut request = Request {
        received: std::time::Instant::now(),
        path: parsed.path.ok_or(400u16)?.to_owned(),
        method: parsed.method.ok_or(400u16)?.to_owned(),
        owner: None,
        context: None,
        origin: None,
        mount: None,
        body: Vec::new(),
        event: None,
        describe: None,
        describe_features: None,
        prefetched: Vec::new(),
        head: bytes[..end].to_vec(),
        upgrade: false,
        key: None,
        version: None,
        protocols: Vec::new(),
    };
    let mut size = 0;
    for header in parsed.headers.iter() {
        let name = header.name.to_ascii_lowercase();
        if !seen.insert(name.clone())
            || [
                "transfer-encoding",
                "forwarded",
                "x-forwarded-host",
                "x-forwarded-proto",
            ]
            .contains(&name.as_str())
        {
            return Err(400);
        }
        let value = std::str::from_utf8(header.value).map_err(|_| 400u16)?;
        match name.as_str() {
            "upgrade" => request.upgrade |= value.eq_ignore_ascii_case("websocket"),
            "sec-websocket-key" => request.key = Some(value.to_owned()),
            "sec-websocket-version" => request.version = Some(value.to_owned()),
            "sec-websocket-protocol" => {
                request.protocols = value.split(',').map(|p| p.trim().to_owned()).collect()
            }
            "tmt-device-event" => request.event = Some(value.to_owned()),
            "tmt-describe" => request.describe = Some(value.to_owned()),
            "tmt-describe-features" => request.describe_features = Some(value.to_owned()),
            CONTEXT_HEADER => request.context = Some(value.to_owned()),
            "tmt-origin" => request.origin = Some(value.to_owned()),
            "tmt-mount" => request.mount = Some(value.to_owned()),
            "content-length" => {
                if value.is_empty()
                    || !value.bytes().all(|b| b.is_ascii_digit())
                    || (value.len() > 1 && value.starts_with('0'))
                {
                    return Err(400);
                }
                size = value.parse::<usize>().map_err(|_| 413u16)?;
                if size > limits::http_body_bytes(&request.path) {
                    return Err(413);
                }
            }
            _ => {}
        }
    }
    if !request.path.starts_with('/') || request.path.contains(['?', '#', '%']) {
        return Err(400);
    }
    if request
        .path
        .split('/')
        .any(|part| matches!(part, "." | ".."))
        || request.path.contains('\\')
        || request.path.starts_with("//")
    {
        return Err(400);
    }
    // Drop header borrows before acquiring the bounded body; no body is interpreted.
    while bytes.len() < end + size {
        read(socket, &mut bytes, &mut chunk, deadline)?;
    }
    if bytes.len() != end + size && !request.upgrade {
        return Err(400);
    }
    request.body = bytes[end..end + size].to_vec();
    request.prefetched = bytes[end + size..].to_vec();
    request.received = std::time::Instant::now();
    if !matches!(
        request.path.as_str(),
        registration::PATH
            | EVENTS
            | DESCRIBE
            | "/api/session"
            | "/api/serve-release"
            | "/api/pages"
            | registration::ipc::PAGE_LIST_PATH
            | registration::WORK_NUMBERS_PATH
            | registration::DIAGRAM_DRAWS_PATH
            | registration::WORK_FACTS_PATH
            | registration::WORK_ACTIVITY_PATH
            | TEMPLATES
            | management::PATH
            | management::LOCAL_PATH
            | crate::page::ipc::PATH
            | crate::page::compact_ipc::PATH
            | crate::storage_ipc::LOCAL_READ
            | crate::storage_ipc::LOCAL_RECLAIM
            | crate::storage_ipc::BROWSER_READ
            | crate::storage_ipc::BROWSER_RECLAIM
            | crate::attachments::ipc::PATH
            | control::STOP_PATH
            | crate::readers::CHALLENGE_PATH
            | crate::readers::SESSION_PATH
    ) && summary_details_page(&request.path).is_none()
        && page_list_after(&request.path).is_none()
    {
        request.owner = request.context.as_deref().map(owner_name).transpose()?;
    }
    Ok(request)
}
/// The owner's template list (#5077).
pub const TEMPLATES: &str = "/api/templates";
/// The route shape is recognized before context admission; Registration validates its UUID.
/// The `<token>` of `GET /api/pages/after/<token>`: 64 lowercase hex digits, the list token a
/// previous reply carried.
fn page_list_after(path: &str) -> Option<&str> {
    let token = path.strip_prefix("/api/pages/after/")?;
    (token.len() == 64
        && token
            .bytes()
            .all(|b| matches!(b, b'0'..=b'9' | b'a'..=b'f')))
    .then_some(token)
}
/// Held page-list reads waiting now, across this serve (`limits::PAGE_LIST_HOLDS`).
static PAGE_LIST_HELD: AtomicUsize = AtomicUsize::new(0);
/// Wait until the owner's page list no longer has `after` as its token, then answer the full list;
/// after `limits::PAGE_LIST_HOLD` answer `{listToken, unchanged:true}`. The service lock is held
/// only for each check, never across the wait. Past the cap the read is refused with CAPACITY,
/// which the browser treats as "read the list now and then on its slow backoff".
fn held_page_list(
    service: &Arc<Mutex<Registration>>,
    client: &UnixStream,
    context: Option<&str>,
    after: &str,
) -> std::result::Result<Vec<u8>, registration::Code> {
    let reserved = PAGE_LIST_HELD
        .fetch_update(Ordering::AcqRel, Ordering::Acquire, |n| {
            (n < limits::PAGE_LIST_HOLDS).then_some(n + 1)
        })
        .is_ok();
    if !reserved {
        return Err(registration::Code::Capacity);
    }
    struct Release;
    impl Drop for Release {
        fn drop(&mut self) {
            PAGE_LIST_HELD.fetch_sub(1, Ordering::AcqRel);
        }
    }
    let _release = Release;
    let deadline = std::time::Instant::now() + limits::PAGE_LIST_HOLD;
    loop {
        let token = service
            .lock()
            .map_err(|_| registration::Code::Unavailable)?
            .page_list_token(context)?;
        if token != after {
            return service
                .lock()
                .map_err(|_| registration::Code::Unavailable)?
                .pages(context);
        }
        let now = std::time::Instant::now();
        if now >= deadline {
            return serde_json::to_vec(&serde_json::json!({"listToken":token,"unchanged":true}))
                .map_err(|_| registration::Code::Unavailable);
        }
        // A client that left, or a serve that is stopping (it shuts every worker's socket down),
        // ends the wait at once instead of after the hold.
        if client_closed(client) {
            return Err(registration::Code::Unavailable);
        }
        std::thread::sleep(limits::PAGE_LIST_POLL.min(deadline - now));
    }
}
/// Whether the peer closed or this end was shut down. Every byte of the request was read before it
/// was served, so a held client that is still there has nothing to read and no hang-up.
fn client_closed(client: &UnixStream) -> bool {
    let mut events = [PollFd::new(client.as_fd(), PollFlags::POLLIN)];
    match poll(&mut events, 0u16) {
        Ok(0) => false,
        Ok(_) => true,
        Err(nix::errno::Errno::EINTR) => false,
        Err(_) => true,
    }
}
fn summary_details_page(path: &str) -> Option<(&str, bool)> {
    let (path, include_bindings) = path
        .strip_suffix("/answer-bindings")
        .map_or((path, false), |base| (base, true));
    let page = path
        .strip_prefix("/api/pages/")?
        .strip_suffix("/summary-details")?;
    (!page.is_empty() && !page.contains('/')).then_some((page, include_bindings))
}
/// The owner device name from the remote door's context; anything other than
/// an owner context with a device ID and name is malformed.
fn owner_name(value: &str) -> std::result::Result<String, u16> {
    let context: Value = serde_json::from_str(value).map_err(|_| 400u16)?;
    let valid = context["owner"] == true && context["deviceId"].is_string();
    match context["name"].as_str() {
        Some(name) if valid => Ok(name.to_owned()),
        _ => Err(400),
    }
}

fn read(
    socket: &mut UnixStream,
    bytes: &mut Vec<u8>,
    chunk: &mut [u8],
    deadline: Instant,
) -> std::result::Result<(), u16> {
    let remaining = deadline
        .checked_duration_since(Instant::now())
        .filter(|d| !d.is_zero())
        .ok_or(408u16)?;
    socket
        .set_read_timeout(Some(remaining))
        .map_err(|_| 400u16)?;
    let n = socket.read(chunk).map_err(|_| 408u16)?;
    if n == 0 {
        return Err(400);
    }
    bytes.extend_from_slice(&chunk[..n]);
    Ok(())
}
#[cfg(test)]
#[path = "socket_tests.rs"]
mod tests;

/// Completes a stale tab's handshake under its own protocol, then sends one `upgradeRequired`
/// error and a normal close: nothing of the page is read or sent (#5876).
fn upgrade_required(socket: &mut (impl Write + ?Sized), key: &str) {
    let accept = tungstenite::handshake::derive_accept_key(key.as_bytes());
    let text = br#"{"type":"error","code":"upgradeRequired"}"#;
    let mut out = format!(
        "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: {accept}\r\nSec-WebSocket-Protocol: {STALE_PROTOCOL}\r\n\r\n"
    )
    .into_bytes();
    // One unmasked server text frame, then a close frame with status 1000.
    out.extend([0x81, text.len() as u8]);
    out.extend_from_slice(text);
    out.extend([0x88, 0x02, 0x03, 0xe8]);
    let _ = socket.write_all(&out);
}
