//! Colab's owner-only socket on real Unix sockets: framing bounds, the device
//! context from the remote door, the colab-sync-v2 handshake, tunnel bounds,
//! capacity and shutdown.
#[path = "support/process.rs"]
#[allow(dead_code)] // This target uses only the shared fixture's owned-process subset.
mod fixture_process;
mod support;
use fixture_process::FixtureCommand;
use std::{
    fs,
    io::{Read, Write},
    os::unix::{fs::PermissionsExt, net::UnixStream},
    path::PathBuf,
    sync::{
        Arc, Mutex,
        atomic::{AtomicBool, AtomicI32, AtomicUsize, Ordering},
    },
    thread::JoinHandle,
    time::{Duration, Instant},
};
use tmt_colab::{
    keyring::{Keyring, Layout, StateFault},
    limits,
    registration::Registration,
    socket::{MountSocket, Tunnels},
    store::{Store, StreamScope},
};

const SPACE: &str = "space-1";
const DEVICE: &str = "00000000-0000-4000-8000-000000000004";
const OTHER: &str = "00000000-0000-4000-8000-000000000005";
const PAGE: &str = "00000000-0000-4000-8000-000000000001";
use ed25519_dalek::{Signer, SigningKey};
use serde_json::{Value, json};
use tmt_colab_model::{framing, link::Transport as LinkTransport, object, values};
use tungstenite::{Message, WebSocket, protocol::Role};
fn context(id: &str) -> String {
    json!({"deviceId":id,"kind":"browser","origin":"http://127.0.0.1:1","name":"<b>Laptop</b>",
        "publicKey":values::encode_binary(SigningKey::from_bytes(&[9;32]).verifying_key().as_bytes()),
        "owner":true,"grantRevision":1}).to_string()
}
fn owner(id: &str) -> String {
    format!("tmt-device-context: {}", context(id))
}
fn signing(id: &str) -> SigningKey {
    SigningKey::from_bytes(&[if id == DEVICE { 10 } else { 11 }; 32])
}
fn now() -> u64 {
    std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .unwrap()
        .as_millis() as u64
}
fn registration_body(id: &str) -> Vec<u8> {
    let issued = now();
    let cert = |purpose: &str, key: &[u8; 32]| {
        let input = framing::frame(&[
            b"tmt-ext-cert-v1",
            b"colab",
            purpose.as_bytes(),
            key,
            issued.to_string().as_bytes(),
        ])
        .unwrap();
        json!({"publicKey":values::encode_binary(key),"issuedAtMs":issued,
            "signature":values::encode_binary(&SigningKey::from_bytes(&[9;32]).sign(&input).to_bytes())})
    };
    serde_json::to_vec(&json!({"deviceId":id,"sign":cert("sign",signing(id).verifying_key().as_bytes()),"enc":cert("enc",&[7;32])})).unwrap()
}

const UPGRADE: &str = "Connection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Protocol: colab-sync-v2\r\n";

static NEXT: AtomicUsize = AtomicUsize::new(0);
/// A test parks a save's preparation here, with the sync lock free, until it releases it.
type SaveGate = Arc<Mutex<Option<(std::sync::mpsc::Sender<()>, std::sync::mpsc::Receiver<()>)>>>;
struct Running {
    save_gate: SaveGate,
    /// Skip this many SourceOpener calls before the next gate; zero keeps existing scenarios.
    save_gate_skip: Arc<AtomicUsize>,
    /// Parks a save after its snapshot is taken, so the page can move under the snapshot.
    snapshot_gate: SaveGate,
    replacement: Arc<AtomicBool>,
    /// Reads of the serve's reader clock still to succeed before one fails; `-1`: none fails.
    clock_fault: Arc<AtomicI32>,
    registration: Arc<Mutex<Registration>>,
    root: PathBuf,
    path: PathBuf,
    space: String,
    stop: Arc<AtomicBool>,
    worker: Option<JoinHandle<()>>,
}
impl Running {
    /// Reopen the private data root left by a killed fixture process.
    fn resume(root: PathBuf) -> Self {
        let layout = Layout::existing(&root).unwrap().unwrap();
        let key = Keyring::read(&layout).unwrap();
        let space = key.space_id.clone();
        let store = Store::open(&layout).unwrap();
        let save_root = root.clone();
        let mut registration = Registration::with_decoder_config(
            store,
            key,
            support::decoder_config(env!("CARGO_BIN_EXE_tmt-colab").into()),
        )
        .unwrap()
        .with_save_source(Arc::new(move || {
            tmt_colab::page::save::open_source(
                &save_root,
                support::decoder_config(env!("CARGO_BIN_EXE_tmt-colab").into()),
            )
        }));
        for id in [DEVICE, OTHER] {
            registration
                .register(Some(&context(id)), &registration_body(id), now())
                .unwrap();
        }
        let registration = Arc::new(Mutex::new(registration));
        let socket = MountSocket::bind(&layout, &space, Tunnels::PRODUCT)
            .unwrap()
            .with_registration(&layout, Arc::clone(&registration))
            .unwrap();
        let path = socket.path.clone();
        let stop = Arc::new(AtomicBool::new(false));
        let flag = Arc::clone(&stop);
        let replacement = Arc::new(AtomicBool::new(false));
        let requested = Arc::clone(&replacement);
        let worker = std::thread::spawn(move || {
            socket.run_until_replacement(&flag, &requested).unwrap();
        });
        Self {
            save_gate: Arc::default(),
            save_gate_skip: Arc::default(),
            snapshot_gate: Arc::default(),
            replacement,
            clock_fault: Arc::new(AtomicI32::new(-1)),
            registration,
            root,
            path,
            space,
            stop,
            worker: Some(worker),
        }
    }
    fn start(tunnels: Tunnels) -> Self {
        Self::start_with_app(tunnels, None)
    }
    fn start_with_app(tunnels: Tunnels, app: Option<tmt_colab::assets::App>) -> Self {
        Self::start_with(tunnels, app, None)
    }
    fn start_with(
        tunnels: Tunnels,
        app: Option<tmt_colab::assets::App>,
        release: Option<Arc<tmt_colab::serve_release::ServeRelease>>,
    ) -> Self {
        Self::start_with_rekey_probe(tunnels, app, release, None)
    }
    fn start_with_rekey_probe(
        tunnels: Tunnels,
        app: Option<tmt_colab::assets::App>,
        release: Option<Arc<tmt_colab::serve_release::ServeRelease>>,
        rekey_probe: Option<std::sync::mpsc::Sender<()>>,
    ) -> Self {
        Self::start_all(tunnels, app, release, rekey_probe, Arc::default(), false)
    }
    /// The page is a page of blocks made by the create transition, as `page create --structured`.
    fn start_blocks() -> Self {
        Self::start_all(Tunnels::PRODUCT, None, None, None, Arc::default(), true)
    }
    fn start_all(
        tunnels: Tunnels,
        app: Option<tmt_colab::assets::App>,
        release: Option<Arc<tmt_colab::serve_release::ServeRelease>>,
        rekey_probe: Option<std::sync::mpsc::Sender<()>>,
        save_gate: SaveGate,
        blocks: bool,
    ) -> Self {
        // Short absolute root: Unix socket paths are limited to about 100 bytes.
        let root = PathBuf::from(format!(
            "/tmp/tmt-1039-colab-{}-{}",
            std::process::id(),
            NEXT.fetch_add(1, Ordering::Relaxed)
        ));
        fs::create_dir(&root).unwrap();
        let layout = Layout::open(&root).unwrap();
        let key = Keyring::open(&layout).unwrap();
        let space = key.space_id.clone();
        let store = Store::open(&layout).unwrap();
        if !blocks {
            store.create_page(PAGE).unwrap();
        }
        let gate = Arc::clone(&save_gate);
        let save_gate_skip = Arc::new(AtomicUsize::new(0));
        let skipped = Arc::clone(&save_gate_skip);
        let snapshot_gate: SaveGate = Arc::default();
        let after_snapshot = Arc::clone(&snapshot_gate);
        let save_root = root.clone();
        let clock_fault = Arc::new(AtomicI32::new(-1));
        let faulty_clock = Arc::clone(&clock_fault);
        let observes_rekey = rekey_probe.is_some();
        let mut registration = Registration::with_decoder_config(
            store,
            key,
            support::decoder_config(env!("CARGO_BIN_EXE_tmt-colab").into()),
        )
        .unwrap()
        .with_save_source(Arc::new(move || {
            if std::thread::current().name() == Some("colab-rekey")
                && let Some(probe) = &rekey_probe
            {
                probe.send(()).unwrap();
            }
            let pause = {
                let mut gate = gate.lock().unwrap();
                if gate.is_some() && skipped.load(Ordering::SeqCst) > 0 {
                    skipped.fetch_sub(1, Ordering::SeqCst);
                    None
                } else {
                    gate.take()
                }
            };
            if let Some((entered, release)) = pause {
                entered.send(()).unwrap();
                release.recv_timeout(Duration::from_secs(30)).unwrap();
            }
            let source = tmt_colab::page::save::open_source(
                &save_root,
                support::decoder_config(env!("CARGO_BIN_EXE_tmt-colab").into()),
            );
            if let Some((entered, release)) = after_snapshot.lock().unwrap().take() {
                entered.send(()).unwrap();
                release.recv_timeout(Duration::from_secs(30)).unwrap();
            }
            source
        }))
        .with_reader_clock(move || match faulty_clock.load(Ordering::SeqCst) {
            0 => {
                faulty_clock.store(-1, Ordering::SeqCst);
                Err(tmt_colab::registration::Code::Unavailable)
            }
            reads if reads > 0 => {
                faulty_clock.store(reads - 1, Ordering::SeqCst);
                Ok(now())
            }
            _ => Ok(now()),
        });
        if blocks {
            registration
                .apply_owner(
                    tmt_colab::transitions::OwnerRequest {
                        operation_id: "40000000-0000-4000-8000-0000000000b1",
                        expected_revision: 0,
                        action: tmt_colab::transitions::OwnerAction::CreateBlocks {
                            work_fields: None,
                            creator: None,
                            project: None,
                            page: PAGE,
                            title: "Pictures",
                            publisher_agent: None,
                            creation_recipient: None,
                        },
                        transport_digest: None,
                        scope: None,
                    },
                    now(),
                )
                .unwrap();
        }
        for id in [DEVICE, OTHER] {
            registration
                .register(Some(&context(id)), &registration_body(id), now())
                .unwrap();
        }
        let registration = Arc::new(Mutex::new(registration));
        let socket = MountSocket::bind(&layout, &space, tunnels)
            .unwrap()
            .with_registration(&layout, Arc::clone(&registration))
            .unwrap()
            .with_app(app);
        let socket = match release {
            Some(release) => socket.with_release(release),
            None => socket,
        };
        let socket = if observes_rekey {
            socket.with_object_discovery(|| {
                Some(("127.0.0.1:51234".into(), "/r/fixture/x/colab/".into()))
            })
        } else {
            socket
        };
        let path = socket.path.clone();
        assert_eq!(
            fs::metadata(&path).unwrap().permissions().mode() & 0o777,
            0o600
        );
        let stop = Arc::new(AtomicBool::new(false));
        let flag = Arc::clone(&stop);
        let replacement = Arc::new(AtomicBool::new(false));
        let requested = Arc::clone(&replacement);
        let worker = std::thread::spawn(move || {
            socket.run_until_replacement(&flag, &requested).unwrap();
        });
        Self {
            save_gate,
            save_gate_skip,
            snapshot_gate,
            replacement,
            clock_fault,
            registration,
            root,
            path,
            space,
            stop,
            worker: Some(worker),
        }
    }
    fn connect(&self) -> UnixStream {
        let socket = UnixStream::connect(&self.path).unwrap();
        socket
            .set_read_timeout(Some(Duration::from_secs(3)))
            .unwrap();
        socket
    }
    fn request(&self, request: &str) -> String {
        self.request_with_timeout(request, Duration::from_secs(3))
    }
    fn request_with_timeout(&self, request: &str, timeout: Duration) -> String {
        let mut socket = self.connect();
        socket.set_read_timeout(Some(timeout)).unwrap();
        socket.write_all(request.as_bytes()).unwrap();
        let mut response = String::new();
        socket.read_to_string(&mut response).unwrap();
        response
    }
    fn get(path: &str, headers: &str) -> String {
        format!("GET {path} HTTP/1.1\r\nHost: 127.0.0.1:1\r\n{headers}\r\n")
    }
    /// Upgrade and return the client after the 101 head.
    fn tunnel(&self) -> (UnixStream, String) {
        self.tunnel_for(DEVICE)
    }
    fn tunnel_for(&self, id: &str) -> (UnixStream, String) {
        let owner_header = owner(id);
        self.open_tunnel(&format!("{owner_header}\r\n{UPGRADE}"))
    }
    fn open_tunnel(&self, headers: &str) -> (UnixStream, String) {
        let mut socket = self.connect();
        socket
            .write_all(Self::get("/sync", headers).as_bytes())
            .unwrap();
        let mut head = Vec::new();
        let mut byte = [0; 1];
        while !head.ends_with(b"\r\n\r\n") {
            socket.read_exact(&mut byte).unwrap();
            head.push(byte[0]);
        }
        (socket, String::from_utf8(head).unwrap())
    }
}
impl Drop for Running {
    fn drop(&mut self) {
        self.stop.store(true, Ordering::Release);
        if let Some(worker) = self.worker.take() {
            worker.join().unwrap();
        }
        assert!(!self.path.exists(), "socket left behind");
        fs::remove_dir_all(&self.root).unwrap();
    }
}
fn closed(socket: &mut UnixStream) -> bool {
    matches!(socket.read(&mut [0; 1]), Ok(0))
        || matches!(socket.read(&mut [0; 1]), Err(ref e) if e.kind() == std::io::ErrorKind::ConnectionReset)
}

/// The page runtime (#1693) is public library code, so a reader's page may load it; the names are
/// exact (a chunk by its vector name and content hash, #6085), and nothing else under its prefix
/// is public.
#[test]
fn the_page_runtime_assets_are_public_by_exact_name() {
    for path in [
        "/assets/colab-runtime.css",
        "/assets/colab-runtime-base-0123456789abcdef.js",
        "/assets/colab-runtime-rich-input-0123456789abcdef.js",
    ] {
        assert_eq!(tmt_colab::assets::anonymous_file(path), Some(path));
    }
    for path in [
        "/assets/colab-runtime.js",
        "/assets/colab-runtime-base-0123456789abcdef.js.map",
        "/assets/colab-runtime.css.map",
        "/assets/colab-runtime.html",
        "/assets/colab-runtime",
        "/assets/colab-runtime-unknown-0123456789abcdef.js",
    ] {
        assert_eq!(tmt_colab::assets::anonymous_file(path), None, "{path}");
    }
}

/// A runtime chunk's name carries its content hash, so anyone may cache it for good; the shells
/// that name the chunks, and the unhashed theme, stay uncached (#6085).
#[test]
fn runtime_chunks_are_immutable_and_the_shells_stay_uncached() {
    let server = Running::start_with_app(Tunnels::PRODUCT, Some(fixture_app()));
    let mount = "tmt-mount: /r/abcdefghijklmnop/x/colab/\r\n";
    let admitted = format!("{}\r\n{mount}", owner(DEVICE));
    for headers in [mount.to_owned(), admitted] {
        let chunk = server.request(&Running::get(RUNTIME_BASE, &headers));
        assert!(chunk.starts_with("HTTP/1.1 200"), "{chunk}");
        assert!(chunk.contains("Content-Type: text/javascript; charset=utf-8"));
        assert!(chunk.contains("Cache-Control: public, max-age=31536000, immutable\r\n"));
        assert_eq!(chunk.matches("Cache-Control").count(), 1, "{chunk}");
        assert!(chunk.ends_with("window.__colabDefine = 1;"));
        for path in ["/renderer.html", "/assets/colab-runtime.css"] {
            let shell = server.request(&Running::get(path, &headers));
            assert!(shell.starts_with("HTTP/1.1 200"), "{path}: {shell}");
            assert!(shell.contains("Cache-Control: no-store\r\n"), "{path}");
        }
        let unknown = server.request(&Running::get(
            "/assets/colab-runtime-ui-0123456789abcdef.js",
            &headers,
        ));
        assert!(unknown.starts_with("HTTP/1.1 404"), "{unknown}");
    }
}

#[test]
fn owner_script_cache_keys_change_when_a_release_replaces_same_named_bytes() {
    let mount = "tmt-mount: /r/abcdefghijklmnop/x/colab/\r\n";
    let admitted = format!("{}\r\n{mount}", owner(DEVICE));
    let open_release = |module: &[u8]| {
        Running::start_with_app(Tunnels::PRODUCT, Some(fixture_app_with_module(module)))
    };
    let check_release = |server: &Running, expected: &str| {
        let request = |path: &str| server.request(&Running::get(path, &admitted));
        let alias = request("/assets/colab-module.js");
        assert!(alias.starts_with("HTTP/1.1 307"), "{alias}");
        assert!(alias.contains("Cache-Control: no-store\r\n"), "{alias}");
        let location = alias
            .lines()
            .find_map(|line| line.strip_prefix("Location: ./"))
            .expect("relative redirect under /assets/");
        let path = format!("/assets/{location}");
        let module = request(&path);
        assert!(module.starts_with("HTTP/1.1 200"), "{module}");
        assert!(module.contains("Cache-Control: private, max-age=31536000, immutable\r\n"));
        assert!(module.ends_with(expected), "{module}");
        let version_root = path.strip_suffix("colab-module.js").unwrap();
        let index = request("/");
        assert!(index.contains("Cache-Control: no-store\r\n"), "{index}");
        assert!(
            index.contains(&format!("src=\".{version_root}app.js\"")),
            "{index}"
        );
        let dependency = request(&format!("{version_root}app.js"));
        assert!(dependency.contains("Cache-Control: private, max-age=31536000, immutable\r\n"));
        let style = request(&format!("{version_root}app.css"));
        assert!(style.contains("Cache-Control: no-store\r\n"), "{style}");
        let legacy = request("/assets/app.js");
        assert!(legacy.contains("Cache-Control: no-store\r\n"), "{legacy}");
        let reader = server.request(&Running::get(&path, mount));
        assert!(reader.starts_with("HTTP/1.1 403"), "{reader}");
        assert!(reader.contains("Cache-Control: no-store\r\n"), "{reader}");
        path
    };
    let first = open_release(b"export const release = 1;");
    let first_path = check_release(&first, "export const release = 1;");
    let second = open_release(b"export const release = 2;");
    let second_path = check_release(&second, "export const release = 2;");
    assert_ne!(first_path, second_path);
    let stale = second.request(&Running::get(&first_path, &admitted));
    assert!(stale.starts_with("HTTP/1.1 404"), "{stale}");
    assert!(stale.contains("Cache-Control: no-store\r\n"), "{stale}");
}

#[test]
fn the_renderer_shell_is_kept_at_its_build_version() {
    let mount = "tmt-mount: /r/abcdefghijklmnop/x/colab/\r\n";
    let admitted = format!("{}\r\n{mount}", owner(DEVICE));
    let version_root = |server: &Running| {
        let alias = server.request(&Running::get("/assets/colab-module.js", &admitted));
        let location = alias
            .lines()
            .find_map(|line| line.strip_prefix("Location: ./"))
            .expect("relative redirect under /assets/");
        format!(
            "/assets/{}",
            location.strip_suffix("colab-module.js").unwrap()
        )
    };
    let first = Running::start_with_app(
        Tunnels::PRODUCT,
        Some(fixture_app_with_renderer(
            b"<!doctype html><title>One</title>",
        )),
    );
    let root = version_root(&first);
    let plain = first.request(&Running::get("/renderer.html", &admitted));
    let policy = plain
        .lines()
        .find(|line| line.starts_with("Content-Security-Policy:"))
        .unwrap()
        .to_owned();
    // The owner's frames and a reader's alike, as `/renderer.html` serves both (#7449).
    for headers in [admitted.as_str(), mount] {
        let shell = first.request(&Running::get(&format!("{root}renderer.html"), headers));
        assert!(shell.starts_with("HTTP/1.1 200"), "{shell}");
        assert!(shell.contains("Cache-Control: private, max-age=31536000, immutable\r\n"));
        assert_eq!(shell.matches("Cache-Control").count(), 1, "{shell}");
        assert!(shell.lines().any(|line| line == policy), "{shell}");
        assert!(shell.ends_with("<title>One</title>"), "{shell}");
        // Another build's path draws this build's shell, uncached, as `/renderer.html` does.
        let stale = first.request(&Running::get(
            &format!("/assets/{}/renderer.html", "0".repeat(64)),
            headers,
        ));
        assert!(stale.starts_with("HTTP/1.1 200"), "{stale}");
        assert!(stale.contains("Cache-Control: no-store\r\n"), "{stale}");
        assert!(stale.lines().any(|line| line == policy), "{stale}");
        assert!(stale.ends_with("<title>One</title>"), "{stale}");
    }
    // A build that changes only the renderer moves it to a new path.
    let second = Running::start_with_app(
        Tunnels::PRODUCT,
        Some(fixture_app_with_renderer(
            b"<!doctype html><title>Two</title>",
        )),
    );
    assert_ne!(version_root(&second), root);
}

const RUNTIME_BASE: &str = "/assets/colab-runtime-base-0123456789abcdef.js";

/// The smallest valid app inventory; public-entry proofs need no SPA build.
const APP_FIXTURE: [(&str, &str, &[u8]); 14] = [
    (
        "index.html",
        "text/html; charset=utf-8",
        br#"<link href="./assets/app.css"><script type="module" src="./assets/app.js"></script>"#,
    ),
    (
        "renderer.html",
        "text/html; charset=utf-8",
        b"<!doctype html><title>Renderer</title>",
    ),
    (
        "reader.html",
        "text/html; charset=utf-8",
        br#"<script type="module" src="./assets/reader.js"></script>"#,
    ),
    (
        "assets/reader.js",
        "text/javascript; charset=utf-8",
        b"export const reader = true;",
    ),
    (
        "assets/reader.css",
        "text/css; charset=utf-8",
        b"body{color:blue}",
    ),
    (
        "assets/reader-fold.js",
        "text/javascript; charset=utf-8",
        b"export const fold = true;",
    ),
    (
        "assets/app.js",
        "text/javascript; charset=utf-8",
        b"export {};",
    ),
    (
        "assets/recovery.js",
        "text/javascript; charset=utf-8",
        b"export const recovery = true;",
    ),
    (
        "assets/colab-runtime-base-0123456789abcdef.js",
        "text/javascript; charset=utf-8",
        b"window.__colabDefine = 1;",
    ),
    (
        "assets/colab-runtime.css",
        "text/css; charset=utf-8",
        b"@theme inline {}",
    ),
    (
        "assets/app.css",
        "text/css; charset=utf-8",
        b"body{color:red}",
    ),
    (
        "assets/font.woff2",
        "font/woff2",
        b"wOF2\0\xfffont-test-bytes",
    ),
    (
        "assets/font.woff",
        "font/woff",
        b"wOFF\0\xfffont-test-bytes",
    ),
    (
        "THIRD-PARTY-NOTICES.txt",
        "text/plain; charset=utf-8",
        b"test-only notice",
    ),
];

fn fixture_app() -> tmt_colab::assets::App {
    load_fixture_app(None)
}

fn fixture_app_with_module(bytes: &[u8]) -> tmt_colab::assets::App {
    load_fixture_app(Some(bytes))
}

/// The same module in every build, so only the renderer tells two builds apart.
fn fixture_app_with_renderer(bytes: &[u8]) -> tmt_colab::assets::App {
    load_fixture_app_with(Some(b"export const release = 1;"), Some(bytes))
}

fn load_fixture_app(module: Option<&[u8]>) -> tmt_colab::assets::App {
    load_fixture_app_with(module, None)
}

fn load_fixture_app_with(module: Option<&[u8]>, renderer: Option<&[u8]>) -> tmt_colab::assets::App {
    use std::sync::atomic::{AtomicUsize, Ordering};
    static NEXT: AtomicUsize = AtomicUsize::new(0);
    let directory = PathBuf::from(format!(
        "/tmp/tmt-2385-app-{}-{}",
        std::process::id(),
        NEXT.fetch_add(1, Ordering::Relaxed)
    ));
    fs::create_dir_all(directory.join("assets")).unwrap();
    for (name, _, bytes) in APP_FIXTURE {
        fs::write(directory.join(name), bytes).unwrap();
    }
    if let Some(module) = module {
        fs::write(directory.join("assets/colab-module.js"), module).unwrap();
    }
    if let Some(renderer) = renderer {
        fs::write(directory.join("renderer.html"), renderer).unwrap();
    }
    let app = tmt_colab::assets::App::load(&directory).unwrap();
    fs::remove_dir_all(&directory).unwrap();
    app
}

#[test]
fn public_page_entries_keep_inventory_resolution_behind_admission() {
    let app = fixture_app();
    let server = Running::start_with_app(Tunnels::PRODUCT, Some(app));
    let mount = "tmt-mount: /r/abcdefghijklmnop/x/colab/\r\n";
    let known = server.request(&Running::get("/p/00000000", mount));
    assert!(known.starts_with("HTTP/1.1 200"), "{known}");
    assert!(!known.contains("Location:"));
    assert!(known.contains("/r/abcdefghijklmnop/x/colab/assets/recovery.js"));
    assert!(known.contains("Cache-Control: no-store"));
    assert!(known.contains("Referrer-Policy: no-referrer"));
    for prefix in ["99999999", "FFFFFFFF", "other-entry"] {
        assert_eq!(
            server.request(&Running::get(&format!("/p/{prefix}"), mount)),
            known
        );
    }
    let admitted = format!("{}\r\n{mount}", owner(DEVICE));
    assert_eq!(
        server.request(&Running::get("/p/00000000", &admitted)),
        known
    );
    let other = "00000000-1000-4000-8000-000000000002";
    server
        .oracle()
        .execute(
            "INSERT INTO pages(page,epoch) VALUES (?,?)",
            rusqlite::params![other, "1"],
        )
        .unwrap();
    assert_eq!(server.request(&Running::get("/p/00000000", mount)), known);
    for path in ["/p/abc", "/p/00000000/extra"] {
        assert!(
            server
                .request(&Running::get(path, mount))
                .starts_with("HTTP/1.1 404"),
            "{path}"
        );
    }
    for path in ["/p/a%20b", "/p/00000000?x=1"] {
        assert!(
            server
                .request(&Running::get(path, mount))
                .starts_with("HTTP/1.1 400"),
            "{path}"
        );
    }
    assert!(
        server
            .request(&format!(
                "POST /p/00000000 HTTP/1.1\r\nHost: 127.0.0.1:1\r\n{mount}\r\n"
            ))
            .starts_with("HTTP/1.1 404")
    );
}

#[test]
fn anonymous_root_page_aliases_do_not_disclose_known_absent_archived_or_deleted_pages() {
    let app = fixture_app();
    let server = Running::start_with_app(Tunnels::PRODUCT, Some(app));
    use yrs::{Doc, Map, ReadTxn, StateVector, Text, Transact};
    server
        .oracle()
        .execute(
            "INSERT INTO epoch_secrets VALUES (?,?,?)",
            rusqlite::params![PAGE, format!("{:020}", 1), [8u8; 32].as_slice()],
        )
        .unwrap();
    let private_title = "Private page title must not reach public entry";
    let doc = Doc::with_client_id(77);
    doc.get_or_insert_text("html")
        .insert(&mut doc.transact_mut(), 0, "<p>Private title proof</p>");
    doc.get_or_insert_map("meta")
        .insert(&mut doc.transact_mut(), "title", private_title);
    let update = doc
        .transact()
        .encode_state_as_update_v1(&StateVector::default());
    let mut peer = server.peer(DEVICE);
    hello(&server, &mut peer, DEVICE);
    let (append, _, _) = server.append_payload(DEVICE, 1, [0; 32], &update);
    send(&mut peer, append);
    assert_eq!(receive(&mut peer)["type"], "receipt");
    assert_eq!(receive(&mut peer)["type"], "broadcast");
    let layout = Layout::open(&server.root).unwrap();
    let key = Keyring::read(&layout).unwrap();
    let store = Store::read(&layout).unwrap();
    let mut decoder = tmt_colab::decoder::Decoder::with_config(support::decoder_config(
        env!("CARGO_BIN_EXE_tmt-colab").into(),
    ))
    .unwrap();
    assert_eq!(
        tmt_colab::page::read(&store, &key, PAGE, &mut decoder)
            .unwrap()
            .title,
        private_title
    );
    store.close().unwrap();
    let mount = "tmt-mount: /r/abcdefghijklmnop/x/colab/\r\n";
    let get = |prefix: &str| server.request(&Running::get(&format!("/p/{prefix}"), mount));
    let known = get("00000000");
    let absent = get("99999999");
    assert!(known.starts_with("HTTP/1.1 200"));
    let (known_headers, known_body) = known.split_once("\r\n\r\n").unwrap();
    let (absent_headers, absent_body) = absent.split_once("\r\n\r\n").unwrap();
    assert_eq!(
        known_headers,
        absent_headers.replace("99999999", "00000000")
    );
    assert_eq!(known_body, absent_body.replace("99999999", "00000000"));
    assert!(known_body.contains("assets/recovery.js"));
    // Use actual admitted lifecycle operations, then compare the same public request.
    // No owner context is forwarded in any alias request, including archived/deleted states.
    for (revision, operation) in [(1, "page.archive"), (2, "page.delete")] {
        let body = local_management(
            &server,
            &format!("90000000-0000-4000-8000-{revision:012}"),
            revision,
            operation,
            json!({"pageId":PAGE}),
        );
        management_response(
            &server,
            &server.event(tmt_colab::management::LOCAL_PATH, "", &body),
            &(revision + 1).to_string(),
        );
        let catalog = server.request(&Running::get(
            "/api/pages",
            &format!("{}\r\n", owner(DEVICE)),
        ));
        let catalog: Value =
            serde_json::from_str(catalog.split_once("\r\n\r\n").unwrap().1).unwrap();
        if operation == "page.archive" {
            assert_eq!(catalog["pages"][0]["archived"], true);
        } else {
            assert_eq!(catalog["pages"], json!([]));
            assert_eq!(catalog["pageIds"][0]["deleted"], true);
        }
        let reply = get("00000000");
        let (headers, body) = reply.split_once("\r\n\r\n").unwrap();
        assert_eq!(headers, known_headers, "{operation}");
        assert_eq!(body, known_body, "{operation}");
    }
    for reply in [&known, &absent] {
        for private in [
            PAGE,
            server.space.as_str(),
            DEVICE,
            OTHER,
            "Laptop",
            private_title,
            "author",
            "pageId",
            "spaceId",
        ] {
            assert!(
                !reply.contains(private),
                "private marker {private}: {reply}"
            );
        }
    }
}

#[test]
fn anonymous_reader_entries_do_not_disclose_active_absent_revoked_or_deleted_links() {
    let app = fixture_app();
    let server = Running::start_with_app(Tunnels::PRODUCT, Some(app));
    let mount = "tmt-mount: /r/abcdefghijklmnop/x/colab/\r\n";
    let link = "70000000-0000-4000-8000-000000000001";
    let absent = "70000000-0000-4000-8000-000000000002";
    let get = |id: &str| server.request(&Running::get(&format!("/read/{id}"), mount));
    let apply = |revision: u64, operation: &str, value: Value| {
        let body = management_body(
            &server,
            &format!("90000000-0000-4000-8000-{revision:012}"),
            revision,
            operation,
            value,
            DEVICE,
            now(),
        );
        let reply = server.event(
            tmt_colab::management::PATH,
            &format!("{}\r\n", owner(DEVICE)),
            &body,
        );
        assert!(reply.starts_with("HTTP/1.1 200"), "{operation}: {reply}");
        let ack: Value = serde_json::from_str(reply.split_once("\r\n\r\n").unwrap().1).unwrap();
        ack["membershipHead"]["revision"]
            .as_str()
            .unwrap()
            .parse::<u64>()
            .unwrap()
    };
    // As in the existing link lifecycle fixture, establish the signed link policy and epoch key.
    let layout = Layout::existing(&server.root).unwrap().unwrap();
    let key = Keyring::read(&layout).unwrap();
    let mut store = Store::open(&layout).unwrap();
    store
        .owner_transaction(
            &server.space,
            &key.owner_public(),
            tmt_colab::store::owner::Mutation {
                operation_id: "80000000-0000-4000-8000-000000000001",
                digest: [19; 32],
                expected_revision: 1,
            },
            |tx| {
                let payload =
                    serde_json::to_vec(&json!({"pageId":PAGE,"mode":"link","epoch":"1"}))?;
                tx.append_statement(&key.sign_statement(tx.head(), "page.share", &payload)?)?;
                tx.put_epoch_secret(PAGE, 1, &[8; 32])?;
                Ok(b"fixture link policy".to_vec())
            },
        )
        .unwrap();
    store.close().unwrap();
    let revision = 2;
    let revision = apply(
        revision,
        "link.add",
        json!({"linkId":link,"role":"viewer","pages":[PAGE],"seed":values::encode_binary(&[31;32])}),
    );
    let active = get(link);
    assert!(active.starts_with("HTTP/1.1 200"));
    assert!(active.contains("/r/abcdefghijklmnop/x/colab/assets/reader.js"));
    assert!(!active.contains("Location:"));
    assert_eq!(active, get(absent));
    let revision = apply(
        revision,
        "link.remove",
        json!({"linkId":link,"pages":[PAGE],"replacement":null}),
    );
    assert_eq!(active, get(link), "revoked link");
    let revision = apply(revision, "page.archive", json!({"pageId":PAGE}));
    assert_eq!(active, get(link), "archived associated page");
    apply(revision, "page.delete", json!({"pageId":PAGE}));
    assert_eq!(active, get(link), "deleted associated page");
    for private in [
        PAGE,
        server.space.as_str(),
        DEVICE,
        "Laptop",
        "seed=",
        "spaceId",
        "pageId",
    ] {
        assert!(!active.contains(private), "{private}");
    }
}

#[test]
fn public_entries_use_remote_mount_for_mounted_and_root_forwarded_requests() {
    let app = fixture_app();
    let server = Running::start_with_app(Tunnels::PRODUCT, Some(app));
    for mount in [
        "/r/abcdefghijklmnop/x/colab/",
        "/r/234567abcdefghij/x/colab/",
    ] {
        // Remote forwards both entry forms as the same extension-relative /p/ path.
        // The external request path is never the base for the returned Location.
        let mounted_entry = format!("{mount}p/00000000");
        for entry in [mounted_entry.as_str(), "/p/00000000"] {
            let forwarded = entry
                .strip_prefix(mount)
                .map(|p| format!("/{p}"))
                .unwrap_or_else(|| entry.to_owned());
            for admitted in [false, true] {
                let context = if admitted {
                    format!("{}\r\n", owner(DEVICE))
                } else {
                    String::new()
                };
                let reply = server.request(&Running::get(
                    &forwarded,
                    &format!("{context}tmt-mount: {mount}\r\n"),
                ));
                assert!(reply.starts_with("HTTP/1.1 200"), "{entry}: {reply}");
                assert!(reply.contains(&format!("content=\"{mount}\"")));
                assert!(reply.contains(&format!("src=\"{mount}assets/recovery.js\"")));
                assert!(!reply.contains("Location:"));
                if !admitted {
                    assert!(!reply.contains(&server.space));
                    assert!(!reply.contains(PAGE));
                }
            }
        }
    }
    for headers in [
        "".to_owned(),
        "tmt-mount: /r/abcdefghijklmnop/x/colab/\r\ntmt-mount: /r/abcdefghijklmnop/x/colab/\r\n"
            .to_owned(),
    ]
    .into_iter()
    .chain(
        [
            "",
            "../",
            "//evil.test/r/abcdefghijklmnop/x/colab/",
            "https://evil.test/r/abcdefghijklmnop/x/colab/",
            "/r/abcdefghijklmnop/x/remote/",
            "/r/abcdefghijklmnop/x/colab",
            "/r/abcdefghijklmno/x/colab/",
            "/r/abcdefghijklmnopq/x/colab/",
            "/r/ABCDEFGHIJKLMNOP/x/colab/",
            "/r/abcdefghijklmn01/x/colab/",
            "/r/abcdefghijklmnop/x/colab/?next=/",
            "/r/abcdefghijklmnop/x/colab/#fragment",
            "/r/abcdefghijklmnop/x/colab/../",
            "/r/abcdefghijklmnop/x/colab/%2e%2e/",
            "/r/abcdefghijklmnop/x/colab/ extra",
        ]
        .into_iter()
        .map(|mount| format!("tmt-mount: {mount}\r\n")),
    ) {
        for context in [String::new(), format!("{}\r\n", owner(DEVICE))] {
            let reply =
                server.request(&Running::get("/p/00000000", &format!("{context}{headers}")));
            assert!(reply.starts_with("HTTP/1.1 400"), "{headers:?}: {reply}");
            assert!(!reply.contains("Location:"), "{reply}");
        }
    }
}

#[test]
#[ignore = "Invoked explicitly by the cross-screen browser chrome test"]
fn chrome_browser_responses() {
    let directory =
        PathBuf::from(std::env::var_os("COLAB_CHROME_FIXTURE_DIR").expect("fixture directory"));
    assert!(directory.is_absolute() && directory.is_dir());
    let server = Running::start(Tunnels::PRODUCT);
    let recovering = Running::start_with_app(Tunnels::PRODUCT, Some(fixture_app()));
    let responses = [
        ("private", server.request(&Running::get("/", ""))),
        ("recovery", recovering.request(&Running::get("/", ""))),
        (
            "public-recovery",
            recovering.request(&Running::get(
                "/",
                "tmt-mount: /r/abcdefghijklmnop/x/colab/\r\n",
            )),
        ),
        (
            "owner",
            server.request(&Running::get(
                "/",
                &format!("{}\r\n", owner(DEVICE).replace("<b>Laptop</b>", "Laptop")),
            )),
        ),
        (
            "css",
            server.request(&Running::get("/assets/chrome.css", "")),
        ),
    ];
    for (name, response) in responses {
        let (head, body) = response.split_once("\r\n\r\n").unwrap();
        assert!(head.starts_with("HTTP/1.1 200"));
        let headers: std::collections::BTreeMap<_, _> = head
            .lines()
            .skip(1)
            .map(|line| {
                let (key, value) = line.split_once(": ").unwrap();
                (key.to_ascii_lowercase(), value)
            })
            .collect();
        fs::write(
            directory.join(format!("{name}.json")),
            serde_json::to_vec(&json!({"headers":headers,"body":body})).unwrap(),
        )
        .unwrap();
    }
    drop(server);
}

// A tab that outlives an upgrade must be able to read the served build uncached, and a
// reload must fetch it: the app root and the bundles it names are never cached.
#[test]
fn app_root_and_assets_are_served_uncached() {
    let server = Running::start(Tunnels::PRODUCT);
    let admitted = format!("{}\r\n", owner(DEVICE));
    for path in ["/", "/assets/chrome.css"] {
        let response = server.request(&Running::get(path, &admitted));
        assert!(response.starts_with("HTTP/1.1 200"), "{path}: {response}");
        assert!(
            response.contains("Cache-Control: no-store"),
            "{path}: {response}"
        );
    }
}

#[test]
fn pages_follow_the_forwarded_owner_context_within_the_door_bounds() {
    let server = Running::start(Tunnels::PRODUCT);
    let private = server.request(&Running::get("/", ""));
    assert!(private.starts_with("HTTP/1.1 200"));
    assert!(private.contains("<title>Work</title>"));
    assert!(private.contains("<h2 class=\"tmt-ui-notice-heading\">Could not reconnect</h2>"));
    assert!(private.contains("<p>Reopen the page to try again.</p>"));
    assert!(!private.contains("Your pairing is unchanged."));
    assert!(!private.contains("tmt remote pair"));
    assert!(private.contains("<main class=\"guidance-main\">"));
    assert!(!private.contains("./assets/reader.css"));
    assert!(private.contains("./assets/chrome.css"));
    assert!(!private.contains("colab-recovery-status"));
    assert!(!private.contains("./assets/recovery.js"));
    assert!(!private.contains("class=\"guidance-detail\" hidden"));
    assert!(private.contains("data-tone=\"muted\""));
    assert!(private.contains("not connected"));
    assert!(private.contains("class=\"tmt-ui-header\""));
    let chrome = server.request(&Running::get("/assets/chrome.css", ""));
    assert!(chrome.starts_with("HTTP/1.1 200"));
    assert!(chrome.contains("Content-Type: text/css; charset=utf-8"));
    assert!(chrome.contains(&format!(
        "Content-Security-Policy: {}",
        tmt_colab::assets::POLICY
    )));
    assert!(chrome.contains("Referrer-Policy: no-referrer"));
    assert!(chrome.contains("X-Content-Type-Options: nosniff"));
    assert!(chrome.contains("Cache-Control: no-store"));
    assert!(chrome.contains("--tmt-ui-header-height: 62px"));
    assert!(chrome.contains(".tmt-ui-header"));
    assert_eq!(
        tmt_colab::assets::anonymous_file("/assets/chrome.css"),
        Some("/assets/chrome.css")
    );
    assert_eq!(
        chrome,
        server.request(&Running::get("/assets/chrome.css", ""))
    );
    assert!(
        server
            .request(
                "POST /assets/chrome.css HTTP/1.1\r\nHost: localhost\r\nContent-Length: 0\r\n\r\n"
            )
            .starts_with("HTTP/1.1 403")
    );
    assert!(private.contains("Referrer-Policy: no-referrer"));
    assert!(private.contains("Content-Security-Policy: default-src 'none'"));
    assert!(private.contains(&format!(
        "Content-Security-Policy: {}\r\n",
        tmt_colab::assets::POLICY
    )));
    assert!(!private.contains("unsafe-inline"));
    let owner_header = owner(DEVICE);
    let owned = server.request(&Running::get("/", &format!("{owner_header}\r\n")));
    assert!(owned.contains(&format!(
        "Work space {} is running. You are signed in as &lt;b&gt;Laptop&lt;/b&gt;.",
        server.space,
    )));
    assert!(owned.contains("tmt extension upgrade colab"));
    assert!(owned.contains("Update Work to open this page"));
    assert!(owned.contains("Update needed"));
    assert!(owned.contains("data-tone=\"waiting\""));
    assert!(!owned.contains("guidance-mark live"));
    assert!(!owned.contains("Work is running"));
    assert!(!owned.contains(tmt_colab::assets::BUILD_HINT));
    for context in [
        "tmt-device-context: {}\r\n",
        "tmt-device-context: not json\r\n",
        "tmt-device-context: {\"deviceId\":\"x\",\"name\":\"n\",\"owner\":false}\r\n",
    ] {
        assert!(
            server
                .request(&Running::get("/", context))
                .starts_with("HTTP/1.1 400"),
            "{context}"
        );
    }
    let fields = (0..31)
        .map(|i| format!("X-Field-{i}: value\r\n"))
        .collect::<String>();
    assert!(
        server
            .request(&Running::get("/", &fields))
            .starts_with("HTTP/1.1 200")
    );
    for (request, status) in [
        (
            Running::get("/", &format!("{fields}X-Overflow: value\r\n")),
            400,
        ),
        ("GET / HTTP/1.1\nHost: x\r\n\r\n".into(), 400),
        (Running::get("/", "Transfer-Encoding: chunked\r\n"), 400),
        (Running::get("/", "Forwarded: host=evil\r\n"), 400),
        (Running::get("/", "Content-Length: 00\r\n"), 400),
        (
            Running::get("/", "Content-Length: 0\r\nContent-Length: 0\r\n"),
            400,
        ),
        (Running::get("http://evil.invalid/", ""), 400),
        (Running::get("/?q=1", ""), 400),
        (Running::get("/api", "Content-Length: 65537\r\n"), 413),
        (
            format!("GET / HTTP/1.1\r\nX-Fill: {}", "x".repeat(8192)),
            413,
        ),
        (Running::get("/other", ""), 404),
    ] {
        assert!(
            server
                .request(&request)
                .starts_with(&format!("HTTP/1.1 {status}")),
            "{request:.60}"
        );
    }
    // A full bounded body is read and the request still answered.
    let body = "x".repeat(limits::HTTP_BODY_BYTES);
    assert!(
        server
            .request(&format!(
                "POST / HTTP/1.1\r\nHost: x\r\nContent-Length: {}\r\n\r\n{body}",
                body.len()
            ))
            .starts_with("HTTP/1.1 404")
    );
}

#[test]
fn owner_upgrades_are_accepted_capped_and_closed_when_idle() {
    let server = Running::start(Tunnels {
        cap: 2,
        idle: Duration::from_millis(500),
    });
    let (mut first, head) = server.tunnel();
    assert!(head.starts_with("HTTP/1.1 101"));
    // RFC 6455 section 1.3 sample key and accept value.
    assert!(head.contains("Sec-WebSocket-Accept: s3pPLMBiTxaQ9kYGzzhZRbK+xOo=\r\n"));
    assert!(head.contains("Sec-WebSocket-Protocol: colab-sync-v2\r\n"));
    let (_second, _) = server.tunnel();
    let owner_header = owner(DEVICE);
    let refused = server.request(&Running::get(
        "/sync",
        &format!("{owner_header}\r\n{UPGRADE}"),
    ));
    assert!(refused.starts_with("HTTP/1.1 503"), "{refused:.40}");
    // No frame is sent: the idle timer must fire without inbound readiness.
    for (headers, status) in [
        (UPGRADE.to_owned(), 403),
        (
            format!(
                "{owner_header}\r\n{}",
                UPGRADE.replace("colab-sync-v2", "chat")
            ),
            400,
        ),
        (
            format!(
                "{owner_header}\r\n{}",
                UPGRADE.replace("Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n", "")
            ),
            400,
        ),
        (
            format!(
                "{owner_header}\r\n{}",
                UPGRADE.replace("Version: 13", "Version: 8")
            ),
            400,
        ),
        (
            format!(
                "{owner_header}\r\n{}",
                UPGRADE.replace("dGhlIHNhbXBsZSBub25jZQ==", "c2hvcnQ=")
            ),
            400,
        ),
    ] {
        assert!(
            server
                .request(&Running::get("/sync", &headers))
                .starts_with(&format!("HTTP/1.1 {status}")),
            "{headers:.60}"
        );
    }
    // After the idle bound both tunnels close and the cap frees.
    let start = Instant::now();
    assert!(closed(&mut first));
    assert!(start.elapsed() < Duration::from_secs(3));
    let deadline = Instant::now() + Duration::from_secs(3);
    loop {
        let (mut again, head) = server.tunnel();
        if head.starts_with("HTTP/1.1 101") {
            drop(again.write_all(b"x"));
            break;
        }
        assert!(Instant::now() < deadline, "cap never freed");
        std::thread::sleep(Duration::from_millis(50));
    }
}

#[test]
fn capacity_and_shutdown_close_retained_sockets_and_tunnels_twice() {
    for _ in 0..2 {
        let server = Running::start(Tunnels::PRODUCT);
        let (mut tunnel, head) = server.tunnel();
        assert!(head.starts_with("HTTP/1.1 101"));
        let mut retained = Vec::new();
        for _ in 0..limits::SOCKETS {
            let mut socket = server.connect();
            socket.write_all(b"GET / HTTP/1.1\r\n").unwrap();
            retained.push(socket);
        }
        // A held tunnel does not count against request workers.
        assert!(
            server
                .request(&Running::get("/", ""))
                .starts_with("HTTP/1.1 429")
        );
        let start = Instant::now();
        drop(server);
        assert!(start.elapsed() < Duration::from_secs(1));
        assert!(closed(&mut tunnel), "tunnel leaked");
        for mut socket in retained {
            assert!(closed(&mut socket), "socket leaked");
        }
    }
    let server = Running::start(Tunnels::PRODUCT);
    assert!(
        server
            .request("GET / HTTP/1.1\r\n")
            .starts_with("HTTP/1.1 408")
    );
}

#[test]
fn bind_refuses_a_colab_directory_others_can_enter() {
    let root = PathBuf::from(format!(
        "/tmp/tmt-1039-colab-{}-{}",
        std::process::id(),
        NEXT.fetch_add(1, Ordering::Relaxed)
    ));
    fs::create_dir(&root).unwrap();
    let layout = Layout::open(&root).unwrap();
    fs::set_permissions(&layout.directory, fs::Permissions::from_mode(0o755)).unwrap();
    let error = MountSocket::bind(&layout, SPACE, Tunnels::PRODUCT)
        .err()
        .expect("a group/other-enterable directory refuses");
    assert_eq!(
        error.downcast_ref::<StateFault>(),
        Some(&StateFault::UnsafeDirectory)
    );
    assert!(!layout.directory.join("door.sock").exists());
    fs::remove_dir_all(&root).unwrap();
}

impl Running {
    fn peer(&self, id: &str) -> WebSocket<UnixStream> {
        let (socket, head) = self.tunnel_for(id);
        assert!(head.starts_with("HTTP/1.1 101"), "{head}");
        WebSocket::from_raw_socket(socket, Role::Client, None)
    }
    fn frame(&self, kind: &str, fields: Value) -> Value {
        let mut frame = json!({"version":1,"type":kind,"space":self.space,"page":PAGE,"epoch":"1"});
        frame
            .as_object_mut()
            .unwrap()
            .extend(fields.as_object().unwrap().clone());
        frame
    }
    fn append(&self, id: &str, seq: u64, previous: [u8; 32]) -> (Value, Vec<u8>, [u8; 32]) {
        self.append_payload(id, seq, previous, b"opaque update")
    }
    fn append_payload(
        &self,
        id: &str,
        seq: u64,
        previous: [u8; 32],
        payload: &[u8],
    ) -> (Value, Vec<u8>, [u8; 32]) {
        self.append_in_namespace(id, seq, previous, "content", payload)
    }
    fn append_in_namespace(
        &self,
        id: &str,
        seq: u64,
        previous: [u8; 32],
        namespace: &str,
        payload: &[u8],
    ) -> (Value, Vec<u8>, [u8; 32]) {
        let context = object::Context {
            space: self.space.clone(),
            page: PAGE.into(),
            epoch: "1".into(),
            kind: "update".into(),
            namespace: namespace.into(),
            author_device: id.into(),
            membership_revision: "1".into(),
            stream_seq: seq.to_string(),
            prev_hash: previous,
        };
        let envelope = object::seal(&context, &[8; 32], &signing(id), payload).unwrap();
        let hash = envelope.hash().unwrap();
        let bytes = envelope.to_bytes().unwrap();
        (self.frame("append",json!({"streamId":id,"seq":seq.to_string(),"envelopeHash":values::encode_binary(&hash),"envelope":values::encode_binary(&bytes)})),bytes,hash)
    }
    fn append_browser_discussion(
        &self,
        peer: &mut WebSocket<UnixStream>,
        root: &str,
        key: &str,
        record: &Value,
    ) {
        use yrs::{Doc, Map, ReadTxn, StateVector, Transact};
        let doc = Doc::new();
        doc.get_or_insert_map(root).insert(
            &mut doc.transact_mut(),
            key,
            yrs::Any::from_json(&record.to_string()).unwrap(),
        );
        let data = doc
            .transact()
            .encode_state_as_update_v1(&StateVector::default());
        let device = record["senderDevice"].as_str().unwrap();
        let (frame, _, hash) = self.append_in_namespace(device, 1, [0; 32], "own", &data);
        send(peer, frame);
        assert_eq!(receive(peer)["type"], "receipt");
        let broadcast = receive(peer);
        assert_eq!(broadcast["type"], "broadcast");
        assert_eq!(broadcast["envelopeHash"], values::encode_binary(&hash));
    }
    fn event(&self, path: &str, header: &str, body: &str) -> String {
        self.request_with_timeout(&format!("POST {path} HTTP/1.1\r\nContent-Type: application/json\r\nContent-Length: {}\r\n{header}\r\n{body}",body.len()), support::DECODER_DEADLINE)
    }
    fn oracle(&self) -> rusqlite::Connection {
        rusqlite::Connection::open(self.root.join("colab/space.db")).unwrap()
    }
}
fn send(peer: &mut WebSocket<UnixStream>, frame: Value) {
    peer.send(Message::Text(frame.to_string().into())).unwrap();
}
fn receive(peer: &mut WebSocket<UnixStream>) -> Value {
    loop {
        let message = peer.read().unwrap();
        match &message {
            Message::Text(text) => {
                return serde_json::from_str(text)
                    .unwrap_or_else(|_| panic!("not JSON: {message:?}"));
            }
            Message::Ping(_) | Message::Pong(_) => continue,
            Message::Binary(_) => return frame_json(&message),
            _ => panic!("expected a JSON text frame: {message:?}"),
        }
    }
}
#[test]
fn receive_skips_websocket_keepalive_frames_before_json() {
    let (client, server) = UnixStream::pair().unwrap();
    client
        .set_read_timeout(Some(Duration::from_secs(3)))
        .unwrap();
    let mut server = WebSocket::from_raw_socket(server, Role::Server, None);
    server.send(Message::Ping(Vec::new().into())).unwrap();
    server.send(Message::Pong(vec![1].into())).unwrap();
    let expected = json!({"type": "saved", "seq": "1"});
    server
        .send(Message::Text(expected.to_string().into()))
        .unwrap();
    let mut client = WebSocket::from_raw_socket(client, Role::Client, None);
    assert_eq!(receive(&mut client), expected);
}

fn hello(server: &Running, peer: &mut WebSocket<UnixStream>, id: &str) -> Vec<Value> {
    hello_on(server, peer, id, PAGE)
}
/// `hello` for a session on another page of the space.
fn hello_on(
    server: &Running,
    peer: &mut WebSocket<UnixStream>,
    id: &str,
    page_id: &str,
) -> Vec<Value> {
    let on = |mut frame: Value| {
        frame["page"] = page_id.into();
        frame
    };
    send(
        peer,
        on(server.frame(
            "hello",
            json!({"membershipRevision":"0","device":id,"cursors":[]}),
        )),
    );
    let first = receive(peer);
    assert_eq!(first["type"], "catchup");
    let key = Keyring::read(&Layout::open(&server.root).unwrap()).unwrap();
    let head = Store::open(&Layout::open(&server.root).unwrap())
        .unwrap()
        .owner_head(&server.space, &key.owner_public())
        .unwrap()
        .unwrap();
    assert_eq!(
        first["membershipHead"]["statementHash"],
        json!(values::encode_binary(&head.hash))
    );
    assert_eq!(first["baseline"], Value::Null);
    send(peer, on(server.frame("ack", json!({"cursors":[]}))));
    let mut pages = vec![first];
    for _ in 0..8 {
        let page = receive(peer);
        assert_eq!(page["type"], "catchup");
        let more = page["more"].as_bool().unwrap();
        send(peer, on(server.frame("ack", json!({"cursors":[]}))));
        if page.get("wraps").is_some() && more {
            continue;
        }
        pages.push(page);
        if !more {
            return pages;
        }
    }
    panic!("catchup did not finish");
}

#[test]
fn two_owner_tabs_append_broadcast_retry_and_catch_up_over_mounted_socket_twice() {
    for _ in 0..2 {
        let server = Running::start(Tunnels::PRODUCT);
        let mut first = server.peer(DEVICE);
        let mut second = server.peer(OTHER);
        assert_eq!(hello(&server, &mut first, DEVICE).len(), 2);
        assert_eq!(hello(&server, &mut second, OTHER).len(), 2);
        let (append, bytes, hash) = server.append(DEVICE, 1, [0; 32]);
        send(&mut first, append.clone());
        assert_eq!(receive(&mut first)["type"], "receipt");
        let broadcast = receive(&mut first);
        assert_eq!(broadcast["type"], "broadcast");
        assert_eq!(receive(&mut second), broadcast);
        assert_eq!(
            values::binary(broadcast["envelope"].as_str().unwrap(), bytes.len()).unwrap(),
            bytes
        );
        let (other, other_bytes, _) = server.append(OTHER, 1, [0; 32]);
        send(&mut second, other);
        assert_eq!(receive(&mut second)["type"], "receipt");
        assert_eq!(receive(&mut second)["streamId"], OTHER);
        assert_eq!(receive(&mut first)["streamId"], OTHER);
        send(&mut first, append);
        assert_eq!(receive(&mut first)["type"], "receipt");
        // A ping/pong barrier proves the retry produced no extra broadcast.
        first.send(Message::Ping(vec![1].into())).unwrap();
        assert!(matches!(first.read().unwrap(), Message::Pong(_)));
        drop(second);
        let mut reopened = server.peer(OTHER);
        let pages = hello(&server, &mut reopened, OTHER);
        assert_eq!(pages.len(), 4);
        let tails: Vec<_> = pages
            .iter()
            .flat_map(|p| p["streams"].as_array().unwrap())
            .flat_map(|s| s["tail"].as_array().unwrap())
            .collect();
        assert_eq!(tails.len(), 2);
        assert!(
            tails
                .iter()
                .any(|t| t["envelopeHash"] == values::encode_binary(&hash))
        );
        let store = Store::open(&Layout::open(&server.root).unwrap()).unwrap();
        for (id, expected) in [(DEVICE, bytes), (OTHER, other_bytes)] {
            assert_eq!(
                store
                    .payload(
                        StreamScope {
                            page: PAGE,
                            epoch: 1,
                            stream: id
                        },
                        1
                    )
                    .unwrap(),
                Some(expected)
            );
        }
    }
}

#[test]
fn the_first_object_channel_does_not_wait_for_local_history_maintenance() {
    use tmt_extension_objects::{Budgets, Bus, Caps, Offer, Uuid4, negotiate};
    let (probe, _passes) = std::sync::mpsc::channel();
    let (entered, started) = std::sync::mpsc::channel();
    let (release, blocked) = std::sync::mpsc::channel();
    let gate = Arc::new(Mutex::new(Some((entered, blocked))));
    let server = Running::start_all(Tunnels::PRODUCT, None, None, Some(probe), gate, false);
    let started = started.recv_timeout(Duration::from_secs(10));
    let channel = started.is_ok().then(|| {
        negotiate(Instant::now() + Duration::from_secs(3), || {
            Ok((
                server.connect(),
                Offer {
                    host: "127.0.0.1:51234".into(),
                    mount: "/r/fixture/x/colab/".into(),
                    generation: Uuid4::parse("40000000-0000-4000-8000-000000000095").unwrap(),
                },
            ))
        })
        .map(|link| Bus::start(link, Budgets::contract(), Caps::contract(), None))
    });
    // Always release before asserting, so a failed handshake still joins the held worker.
    // A successful send also proves the gate had not timed out before the handshake completed.
    let released = release.send(());
    assert!(
        started.is_ok(),
        "startup history scan did not enter its gate"
    );
    assert!(
        released.is_ok(),
        "history gate ended before the channel handshake"
    );
    let _channel = channel
        .unwrap()
        .expect("first channel blocked on maintenance")
        .unwrap();
}

#[test]
fn device_revoke_wakes_the_running_rekey_worker_but_rename_and_own_updates_do_not() {
    use tmt_colab::{page, publication::Outcome};
    use tmt_extension_objects::{Budgets, Bus, Caps, Offer, Uuid4, negotiate};
    let (probe, passes) = std::sync::mpsc::channel();
    let server = Running::start_with_rekey_probe(Tunnels::PRODUCT, None, None, Some(probe));
    let layout = Layout::existing(&server.root).unwrap().unwrap();
    let key = Keyring::read(&layout).unwrap();
    let db = server.oracle();
    db.execute(
        "INSERT INTO epoch_secrets VALUES (?,?,?)",
        rusqlite::params![PAGE, format!("{:020}", 1), [8u8; 32].as_slice()],
    )
    .unwrap();
    let content = prepare_write(&layout, &key, "source survives callback revoke");
    let published = page::ipc::publish(&layout, &key, &content)
        .unwrap()
        .unwrap();
    assert!(matches!(
        published.record.outcome,
        Outcome::Committed { count: 1, .. }
    ));

    // The shared read probe also observes local history maintenance, which starts without a
    // channel. Account for that independent startup scan before testing rekey wakeups.
    passes
        .recv_timeout(Duration::from_secs(10))
        .expect("initial local history scan without an object channel");
    // Keep a real object channel established throughout: its first generation starts one pass.
    let link = negotiate(Instant::now() + Duration::from_secs(3), || {
        Ok((
            server.connect(),
            Offer {
                host: "127.0.0.1:51234".into(),
                mount: "/r/fixture/x/colab/".into(),
                generation: Uuid4::parse("40000000-0000-4000-8000-000000000001").unwrap(),
            },
        ))
    })
    .unwrap();
    let _objects = Bus::start(link, Budgets::contract(), Caps::contract(), None).unwrap();
    passes
        .recv_timeout(Duration::from_secs(10))
        .expect("initial channel pass");
    let no_pass = || {
        assert_eq!(
            passes.recv_timeout(Duration::from_secs(2)),
            Err(std::sync::mpsc::RecvTimeoutError::Timeout),
            "an event without an epoch advance started a rekey pass",
        )
    };
    no_pass();

    let rename = json!({"type":"device.renamed","deviceId":DEVICE,"grantRevision":2,"name":"Renamed browser"});
    assert!(
        server
            .event(
                "/.tmt/remote/device-events",
                "tmt-device-event: 1\r\n",
                &rename.to_string()
            )
            .starts_with("HTTP/1.1 200")
    );
    no_pass();

    // Comments arrive on the own sync stream, rather than the device-event callback.
    let mut device = server.peer(OTHER);
    hello(&server, &mut device, OTHER);
    let message = "40000000-0000-4000-8000-000000000002";
    let comment = json!({"version":1,"kind":"comment","spaceId":key.space_id,"pageId":PAGE,
        "epoch":"1","senderDevice":OTHER,"revision":"1","deleted":false,
        "deviceName":"Fixture browser","at":now().to_string(),"messageId":message,
        "thread":{"writer":DEVICE,"id":DEVICE},"body":"An ordinary comment"});
    server.append_browser_discussion(&mut device, "messages", &format!("{message}:1"), &comment);
    no_pass();

    let before = rotation_rows(&db);
    let revoke = json!({"type":"device.revoked","deviceId":DEVICE,"grantRevision":3});
    assert!(
        server
            .event(
                "/.tmt/remote/device-events",
                "tmt-device-event: 1\r\n",
                &revoke.to_string()
            )
            .starts_with("HTTP/1.1 200")
    );
    assert_ne!(
        rotation_rows(&db),
        before,
        "the callback did not advance an epoch"
    );
    passes
        .recv_timeout(Duration::from_secs(10))
        .expect("callback revoke must wake the existing worker without a serve restart");
}

#[test]
fn strict_device_events_close_live_and_prehello_tunnels_only_after_durable_revoke() {
    let server = Running::start(Tunnels::PRODUCT);
    let db = server.oracle();
    // Page creation's initial epoch key, seeded only for the real rotation case.
    db.execute(
        "INSERT INTO epoch_secrets VALUES (?,?,?)",
        rusqlite::params![PAGE, format!("{:020}", 1), [8u8; 32].as_slice()],
    )
    .unwrap();
    let mut live = server.peer(DEVICE);
    hello(&server, &mut live, DEVICE);
    let (mut prehello, _) = server.tunnel();
    let mut survivor = server.peer(OTHER);
    hello(&server, &mut survivor, OTHER);
    let revoke = json!({"type":"device.revoked","deviceId":DEVICE,"grantRevision":2}).to_string();
    use yrs::{Doc, Map, ReadTxn, StateVector, Text, Transact};
    let doc = Doc::with_client_id(77);
    doc.get_or_insert_text("html")
        .insert(&mut doc.transact_mut(), 0, "source survives revoke");
    doc.get_or_insert_map("meta")
        .insert(&mut doc.transact_mut(), "title", "revoke title");
    let update = doc
        .transact()
        .encode_state_as_update_v1(&StateVector::default());
    let (append, _, hash) = server.append_payload(DEVICE, 1, [0; 32], &update);
    send(&mut live, append);
    assert_eq!(receive(&mut live)["type"], "receipt");
    assert_eq!(receive(&mut live)["type"], "broadcast");
    assert_eq!(receive(&mut survivor)["type"], "broadcast");
    let before = rotation_rows(&db);

    db.execute_batch("CREATE TRIGGER reject_revoke BEFORE UPDATE ON device_registrations BEGIN SELECT RAISE(ABORT,'injected'); END;").unwrap();
    assert!(
        server
            .event(
                "/.tmt/remote/device-events",
                "tmt-device-event: 1\r\n",
                &revoke
            )
            .starts_with("HTTP/1.1 503")
    );
    live.send(Message::Ping(vec![2].into())).unwrap();
    assert!(matches!(live.read().unwrap(), Message::Pong(_)));
    let revoked: bool = db
        .query_row(
            "SELECT revoked FROM device_registrations WHERE device_id=?",
            [DEVICE],
            |r| r.get(0),
        )
        .unwrap();
    assert!(!revoked);
    assert_eq!(rotation_rows(&db), before);
    db.execute_batch("DROP TRIGGER reject_revoke;").unwrap();
    assert!(
        server
            .event(
                "/.tmt/remote/device-events",
                "tmt-device-event: 1\r\n",
                &revoke
            )
            .starts_with("HTTP/1.1 200")
    );
    assert!(closed(&mut prehello));
    assert!(live.read().is_err(), "revoked tunnel still open");
    let (revoked, binding, revision): (bool, Option<Vec<u8>>, String) = db
        .query_row(
            "SELECT revoked,binding,grant_revision FROM device_registrations WHERE device_id=?",
            [DEVICE],
            |r| Ok((r.get(0)?, r.get(1)?, r.get(2)?)),
        )
        .unwrap();
    assert!(revoked);
    assert!(binding.is_none());
    assert_eq!(revision, "00000000000000000002");
    let layout = Layout::open(&server.root).unwrap();
    let key = Keyring::read(&layout).unwrap();
    let store = Store::open(&layout).unwrap();
    let saved = store.baseline(PAGE, 2).unwrap().unwrap();
    let descriptor: Value = serde_json::from_slice(&saved.descriptor).unwrap();
    let baseline = object::Envelope::from_bytes(&saved.envelope).unwrap();
    let context = object::Header::decode(baseline.header()).unwrap().context;
    let secret: Vec<u8> = db
        .query_row(
            "SELECT secret FROM epoch_secrets WHERE page=? AND epoch=?",
            rusqlite::params![PAGE, format!("{:020}", 2)],
            |r| r.get(0),
        )
        .unwrap();
    let secret: [u8; 32] = secret.try_into().unwrap();
    assert_ne!(secret, [8; 32]);
    let body: Value = serde_json::from_slice(
        &object::open(
            &baseline,
            &context,
            &secret,
            &key.management_member().unwrap().signing_key,
        )
        .unwrap(),
    )
    .unwrap();
    assert_eq!(body["source"], "source survives revoke");
    assert_eq!(descriptor["title"], "revoke title");
    assert_eq!(
        descriptor["objectEnvelopeHash"],
        values::encode_binary(&baseline.hash().unwrap())
    );
    let mut head = None;
    let mut query = db
        .prepare("SELECT envelope FROM membership_log ORDER BY revision")
        .unwrap();
    let log = query
        .query_map([], |r| r.get::<_, Vec<u8>>(0))
        .unwrap()
        .collect::<Result<Vec<_>, _>>()
        .unwrap();
    assert_eq!(log.len(), 3);
    for bytes in log {
        let statement = tmt_colab_model::statement::Envelope::from_json(&bytes).unwrap();
        let verified = statement
            .verify_next(&server.space, &key.owner_public(), head.as_ref())
            .unwrap();
        match verified.payload {
            tmt_colab_model::payload::Payload::DeviceRevoke(p) => {
                assert_eq!(p.device_id, DEVICE);
                assert_eq!(p.cuts.as_slice().len(), 2);
            }
            tmt_colab_model::payload::Payload::EpochAdvance(p) => {
                assert_eq!(p.epoch, "2");
                assert_eq!(p.cuts.as_slice().len(), 2);
                for cut in p.cuts.as_slice() {
                    let framed = values::binary(&cut.cut, 2048).unwrap();
                    let c = tmt_colab_model::stream_cut::decode(&framed).unwrap();
                    assert_eq!(c.stream_id, DEVICE);
                    if cut.namespace == "content" {
                        assert_eq!(c.tail_head_seq, "1");
                        assert_eq!(*c.tail_head_hash, hash);
                    }
                }
                assert_eq!(p.wraps.as_slice().len(), 2);
                for wrapped in p.wraps.as_slice() {
                    wrapped.verify_owner(&key.owner_public()).unwrap();
                    let h = wrapped.header().unwrap();
                    assert_eq!(h.epoch, "2");
                    assert_ne!(h.recipient_id, DEVICE);
                    assert!(
                        h.recipient_id == OTHER
                            || h.recipient_id == key.management_member().unwrap().id
                    );
                }
            }
            _ => {}
        }
        head = Some(verified.head);
    }
    let after = rotation_rows(&db);
    // A trigger proves equal/older event delivery does not write again.
    db.execute_batch("CREATE TRIGGER reject_replay BEFORE UPDATE ON device_registrations BEGIN SELECT RAISE(ABORT,'replay wrote'); END;").unwrap();
    for revision in [2, 1] {
        let replay =
            json!({"type":"device.revoked","deviceId":DEVICE,"grantRevision":revision}).to_string();
        assert!(
            server
                .event(
                    "/.tmt/remote/device-events",
                    "tmt-device-event: 1\r\n",
                    &replay
                )
                .starts_with("HTTP/1.1 200")
        );
    }
    assert_eq!(rotation_rows(&db), after);
    let denied = server.request(&Running::get(
        "/sync",
        &format!("{}\r\n{UPGRADE}", owner(DEVICE)),
    ));
    assert!(denied.starts_with("HTTP/1.1 403"));
    // Epoch-1 subscriptions lose admission; the surviving identity can reopen.
    let mut reopened = server.peer(OTHER);
    let hello = server.frame(
        "hello",
        json!({"membershipRevision":"0","device":OTHER,"cursors":[],"epoch":"2"}),
    );
    send(&mut reopened, hello);
    let first = receive(&mut reopened);
    assert_eq!(first["membershipHead"]["revision"], "3");
    assert_eq!(first["baseline"], values::encode_binary(&saved.descriptor));
    // The real mounted admission now supplies the stored reset descriptor;
    // native bootstrap must deliver its matching encrypted object as well.
    assert_eq!(
        first["baselineObject"]["envelopeHash"],
        values::encode_binary(&baseline.hash().unwrap())
    );
    assert_eq!(
        first["baselineObject"]["envelope"],
        values::encode_binary(&saved.envelope)
    );
    let final_page = receive(&mut reopened);
    assert!(final_page.get("baselineObject").is_none());
    assert_eq!(final_page["more"], true);
    let proof_page = receive(&mut reopened);
    assert_eq!(proof_page["more"], true);
    assert_eq!(proof_page["chains"].as_array().unwrap().len(), 1);
    assert_eq!(proof_page["chains"][0]["deviceId"], DEVICE);
    let anchor = receive(&mut reopened);
    assert_eq!(anchor["streams"][0]["streamId"], DEVICE);
    assert_eq!(anchor["streams"][0]["anchor"]["seq"], "1");
    assert_eq!(
        anchor["streams"][0]["anchor"]["envelopeHash"],
        values::encode_binary(&hash)
    );
    assert_eq!(receive(&mut reopened)["more"], false);
    reopened.send(Message::Ping(vec![3].into())).unwrap();
    assert!(matches!(reopened.read().unwrap(), Message::Pong(_)));
}

#[test]
fn device_event_header_body_and_reserved_path_are_strict_and_rename_has_no_state() {
    let server = Running::start(Tunnels::PRODUCT);
    let valid = json!({"type":"device.revoked","deviceId":DEVICE,"grantRevision":2}).to_string();
    for header in [
        "",
        "tmt-device-event: 0\r\n",
        "tmt-device-event: 01\r\n",
        "tmt-device-event: 1\r\ntmt-device-event: 1\r\n",
    ] {
        assert!(
            server
                .event("/.tmt/remote/device-events", header, &valid)
                .starts_with("HTTP/1.1 400")
        );
    }
    for body in [
        valid.replace("device.revoked", "unknown"),
        valid.replace("\"grantRevision\":2", "\"grantRevision\":0"),
        valid.replace("\"grantRevision\":2", "\"grantRevision\":9007199254740992"),
        valid.replace("\"grantRevision\":2", "\"grantRevision\":2.0"),
        valid.replace(DEVICE, "bad"),
        valid.replace(DEVICE, "ABCDEFAB-0000-4000-8000-000000000004"),
        format!("{{\"extra\":1,{}", &valid[1..]),
        format!("{{\"type\":\"device.revoked\",{}", &valid[1..]),
        format!("{{\"deviceId\":\"{DEVICE}\",{}", &valid[1..]),
        format!("{{\"name\":\"n\",{}", &valid[1..]),
        "{}".into(),
    ] {
        assert!(
            server
                .event(
                    "/.tmt/remote/device-events",
                    "tmt-device-event: 1\r\n",
                    &body
                )
                .starts_with("HTTP/1.1 400"),
            "{body}"
        );
    }
    for path in [
        "/.tmt/remote/device-events/",
        "/r/p/x/colab/.tmt/remote/device-events",
    ] {
        assert!(
            server
                .event(path, "tmt-device-event: 1\r\n", &valid)
                .starts_with("HTTP/1.1 404")
        );
    }
    for name in ["", "   ", "bad\nname", &"x".repeat(65)] {
        let body = json!({"type":"device.renamed","deviceId":DEVICE,"grantRevision":2,"name":name})
            .to_string();
        assert!(
            server
                .event(
                    "/.tmt/remote/device-events",
                    "tmt-device-event: 1\r\n",
                    &body
                )
                .starts_with("HTTP/1.1 400")
        );
    }
    for body in [
        json!({"type":"device.renamed","deviceId":DEVICE,"grantRevision":2}).to_string(),
        format!("{{\"grantRevision\":2,{}", &valid[1..]),
    ] {
        assert!(
            server
                .event(
                    "/.tmt/remote/device-events",
                    "tmt-device-event: 1\r\n",
                    &body
                )
                .starts_with("HTTP/1.1 400")
        );
    }
    let db = server.oracle();
    db.execute_batch("CREATE TRIGGER reject_rename BEFORE UPDATE ON device_registrations BEGIN SELECT RAISE(ABORT,'rename wrote'); END;").unwrap();
    let mut peer = server.peer(DEVICE);
    for _ in 0..2 {
        let rename =
            json!({"type":"device.renamed","deviceId":DEVICE,"grantRevision":9,"name":"New name"})
                .to_string();
        assert!(
            server
                .event(
                    "/.tmt/remote/device-events",
                    "tmt-device-event: 1\r\n",
                    &rename
                )
                .starts_with("HTTP/1.1 200")
        );
    }
    peer.send(Message::Ping(vec![4].into())).unwrap();
    assert!(matches!(peer.read().unwrap(), Message::Pong(_)));
    let revision: String = db
        .query_row(
            "SELECT grant_revision FROM device_registrations WHERE device_id=?",
            [DEVICE],
            |r| r.get(0),
        )
        .unwrap();
    assert_eq!(revision, "00000000000000000001");
}

#[test]
fn mounted_sync_rechecks_epoch_revision_registered_key_and_live_owner_projection() {
    let server = Running::start(Tunnels::PRODUCT);
    let mut peer = server.peer(DEVICE);
    hello(&server, &mut peer, DEVICE);
    for (revision, epoch, bad_key, expected) in [
        ("2", "1", false, "DENIED"),
        ("1", "2", false, "STALE_EPOCH"),
        ("1", "1", true, "INVALID"),
    ] {
        let mut peer = server.peer(DEVICE);
        let context = object::Context {
            space: server.space.clone(),
            page: PAGE.into(),
            epoch: epoch.into(),
            kind: "update".into(),
            namespace: "content".into(),
            author_device: DEVICE.into(),
            membership_revision: revision.into(),
            stream_seq: "1".into(),
            prev_hash: [0; 32],
        };
        let key = if bad_key {
            signing(OTHER)
        } else {
            signing(DEVICE)
        };
        let envelope = object::seal(&context, &[8; 32], &key, b"not admitted").unwrap();
        let mut frame = server.frame("append",json!({"streamId":DEVICE,"seq":"1","envelopeHash":values::encode_binary(&envelope.hash().unwrap()),"envelope":values::encode_binary(&envelope.to_bytes().unwrap())}));
        frame["epoch"] = json!(epoch);
        send(&mut peer, frame);
        let error = receive(&mut peer);
        assert_eq!(error["type"], "error");
        assert_eq!(error["code"], expected);
    }
    assert_eq!(
        server
            .oracle()
            .query_row("SELECT count(*) FROM receipts", [], |r| r.get::<_, i64>(0))
            .unwrap(),
        0
    );
    let mut context: Value = serde_json::from_str(&context(DEVICE)).unwrap();
    context["deviceId"] = json!("00000000-0000-4000-8000-000000000006");
    let denied = server.request(&Running::get(
        "/sync",
        &format!("tmt-device-context: {context}\r\n{UPGRADE}"),
    ));
    assert!(denied.starts_with("HTTP/1.1 403"));
    // The durable issuer projection must be checked on silent delivery turns too.
    let db = server.oracle();
    let record: Vec<u8> = db
        .query_row(
            "SELECT record FROM recipients WHERE kind='member'",
            [],
            |r| r.get(0),
        )
        .unwrap();
    let mut recipient: tmt_colab::store::owner::Recipient =
        serde_json::from_slice(&record).unwrap();
    recipient.revoked = true;
    db.execute(
        "UPDATE recipients SET record=? WHERE kind='member'",
        [serde_json::to_vec(&recipient).unwrap()],
    )
    .unwrap();
    assert!(
        matches!(peer.read().unwrap(), Message::Close(_)),
        "revoked issuer did not close subscriber"
    );
}

#[test]
fn upgrade_read_ahead_reaches_sync_and_equal_revoke_has_no_tunnel_effect() {
    let server = Running::start(Tunnels::PRODUCT);
    let mut socket = server.connect();
    let hello = server
        .frame(
            "hello",
            json!({"membershipRevision":"0","device":DEVICE,"cursors":[]}),
        )
        .to_string()
        .into_bytes();
    assert!(hello.len() < 65536);
    let mut request =
        Running::get("/sync", &format!("{}\r\n{UPGRADE}", owner(DEVICE))).into_bytes();
    // Independently frame a masked text message following the HTTP head in one write.
    request.extend([0x81, 0x80 | 126]);
    request.extend((hello.len() as u16).to_be_bytes());
    let mask = [1, 2, 3, 4];
    request.extend(mask);
    request.extend(hello.iter().enumerate().map(|(i, b)| b ^ mask[i % 4]));
    socket.write_all(&request).unwrap();
    let mut head = Vec::new();
    while !head.ends_with(b"\r\n\r\n") {
        let mut byte = [0];
        socket.read_exact(&mut byte).unwrap();
        head.push(byte[0]);
    }
    assert!(head.starts_with(b"HTTP/1.1 101"));
    let mut peer = WebSocket::from_raw_socket(socket, Role::Client, None);
    assert_eq!(receive(&mut peer)["membershipHead"]["revision"], "1");
    assert_eq!(receive(&mut peer)["more"], false);
    server.oracle().execute_batch("CREATE TRIGGER reject_equal BEFORE UPDATE ON device_registrations BEGIN SELECT RAISE(ABORT,'equal wrote'); END;").unwrap();
    let equal = json!({"type":"device.revoked","deviceId":DEVICE,"grantRevision":1}).to_string();
    assert!(
        server
            .event(
                "/.tmt/remote/device-events",
                "tmt-device-event: 1\r\n",
                &equal
            )
            .starts_with("HTTP/1.1 200")
    );
    peer.send(Message::Ping(vec![5].into())).unwrap();
    assert!(matches!(peer.read().unwrap(), Message::Pong(_)));
}

fn rotation_rows(db: &rusqlite::Connection) -> Vec<i64> {
    [
        "membership_log",
        "epoch_secrets",
        "baselines",
        "wraps",
        "owner_operations",
    ]
    .iter()
    .map(|table| {
        db.query_row(&format!("SELECT count(*) FROM {table}"), [], |r| r.get(0))
            .unwrap()
    })
    .collect()
}

#[test]
fn owner_discovery_and_paged_log_bootstrap_use_exact_signed_bytes() {
    let server = Running::start(Tunnels::PRODUCT);
    for path in ["/api/session", "/api/pages"] {
        let denied = server.request(&Running::get(path, ""));
        assert!(denied.starts_with("HTTP/1.1 403"));
        assert_eq!(
            denied.split("\r\n\r\n").nth(1).unwrap(),
            "{\"code\":\"DENIED\"}"
        );
        let mut nonowner: Value = serde_json::from_str(&context(DEVICE)).unwrap();
        nonowner["owner"] = false.into();
        let denied = server.request(&Running::get(
            path,
            &format!("tmt-device-context: {nonowner}\r\n"),
        ));
        assert!(denied.starts_with("HTTP/1.1 403"));
    }
    let response = server.request(&Running::get(
        "/api/session",
        &format!("{}\r\n", owner(DEVICE)),
    ));
    let session: Value = serde_json::from_str(response.split("\r\n\r\n").nth(1).unwrap()).unwrap();
    let c: Value = serde_json::from_str(&context(DEVICE)).unwrap();
    assert_eq!(
        session,
        json!({"deviceId":DEVICE,"publicKey":c["publicKey"],"grantRevision":"1","name":c["name"]})
    );
    let layout = Layout::open(&server.root).unwrap();
    let key = Keyring::read(&layout).unwrap();
    let mut store = Store::open(&layout).unwrap();
    let mut expected = Vec::new();
    for n in 2..=130 {
        let head = store
            .owner_head(&server.space, &key.owner_public())
            .unwrap()
            .unwrap();
        let body = serde_json::to_vec(
            &json!({"pageId":PAGE,"mode":if n==130 {"current"} else {"shared"}}),
        )
        .unwrap();
        let envelope = key
            .sign_statement(Some(&head), "page.history", &body)
            .unwrap();
        let bytes = envelope.to_json().unwrap();
        expected.push(bytes.clone());
        store
            .owner_transaction(
                &server.space,
                &key.owner_public(),
                tmt_colab::store::owner::Mutation {
                    operation_id: &format!("00000000-0000-4000-8000-{n:012}"),
                    digest: [n as u8; 32],
                    expected_revision: n - 1,
                },
                |tx| {
                    tx.append_statement(&envelope)?;
                    Ok(bytes)
                },
            )
            .unwrap();
    }
    let listed = |server: &Running| -> Value {
        let response = server.request(&Running::get(
            "/api/pages",
            &format!("{}\r\n", owner(DEVICE)),
        ));
        let mut list: Value =
            serde_json::from_str(response.split("\r\n\r\n").nth(1).unwrap()).unwrap();
        // The live-list token and each page's revision and content revision are opaque digests:
        // shape only here (their changes are pinned by
        // a_held_page_list_answers_when_a_page_changes_and_refuses_past_its_cap).
        let token = list.as_object_mut().unwrap().remove("listToken").unwrap();
        assert!(token.as_str().is_some_and(|t| t.len() == 64));
        for page in list["pages"].as_array_mut().unwrap() {
            let revision = page.as_object_mut().unwrap().remove("revision").unwrap();
            assert!(revision.as_str().is_some_and(|r| r.starts_with("v1:")));
            let content = page
                .as_object_mut()
                .unwrap()
                .remove("contentRevision")
                .unwrap();
            assert!(content.as_str().is_some_and(|c| c.len() == 64));
        }
        list
    };
    let page = |projects: Value, orders: Value, prefixes: Value| {
        json!({"spaceId":server.space,"ownerKey":values::encode_binary(&key.owner_public()),"revision":"130","pageIds":[{"pageId":PAGE,"deleted":false}],
        "projects":projects,"projectPins":{"names":[],"automatic":true},
        "projectOrders":orders,"projectOrdersOmitted":[],"projectPrefixes":prefixes,
        "pages":[{"pageId":PAGE,"epoch":"1","sharing":"private","history":"current","archived":false,"retentionDays":30,"lastUpdateAtMs":null,"expiresAtMs":null,"warnings":[],"projects":projects,"state":null,"stateError":"page-unavailable"}]})
    };
    // The reply names the space's projects and every entry the projects it is in (display-only,
    // from the owner store, sorted), empty by default. The sidebar pins are the automatic default
    // (no page has been updated, so none qualifies) until the owner writes a list.
    assert_eq!(listed(&server), page(json!([]), json!({}), json!({})));
    // This fixture creates the page without its epoch secret, which page creation always commits
    // and deletion removes; an open page is one that still has it.
    rusqlite::Connection::open(layout.directory.join("space.db"))
        .unwrap()
        .execute(
            "INSERT INTO epoch_secrets(page,epoch,secret) VALUES (?,'1',zeroblob(32))",
            [PAGE],
        )
        .unwrap();
    store
        .project_transaction(&server.space, &key.owner_public(), |tx| {
            tx.set_projects(&[(PAGE.to_owned(), vec!["b".to_owned(), "a b".to_owned()])])
        })
        .unwrap();
    assert_eq!(
        listed(&server),
        page(
            json!(["a b", "b"]),
            json!({"a b":{"revision":0,"items":[]},"b":{"revision":0,"items":[]}}),
            json!({"a b":{"prefix":"AB","issued":false},"b":{"prefix":"B","issued":false}})
        )
    );
    // A project with no page is still listed, in the space's names and in no entry.
    store
        .project_transaction(&server.space, &key.owner_public(), |tx| {
            tx.manage_project(&tmt_colab::projects::Change::Create("empty".to_owned()))
        })
        .unwrap();
    let with_empty = listed(&server);
    assert_eq!(with_empty["projects"], json!(["a b", "b", "empty"]));
    assert_eq!(with_empty["pages"][0]["projects"], json!(["a b", "b"]));
    // Projects are not log statements: the membership revision did not move.
    assert_eq!(listed(&server)["revision"], "130");
    let mut peer = server.peer(DEVICE);
    send(
        &mut peer,
        server.frame(
            "hello",
            json!({"device":DEVICE,"membershipRevision":"1","cursors":[]}),
        ),
    );
    let first = receive(&mut peer);
    assert_eq!(
        first["membershipHead"]["statements"]
            .as_array()
            .unwrap()
            .len(),
        64
    );
    assert_eq!(first["membershipHead"]["more"], true);
    let mut received = first["membershipHead"]["statements"]
        .as_array()
        .unwrap()
        .clone();
    send(&mut peer, server.frame("ack", json!({"cursors":[]})));
    for count in [64, 1] {
        let frame = receive(&mut peer);
        assert_eq!(
            frame["membership"]["statements"].as_array().unwrap().len(),
            count
        );
        assert!(frame["streams"].as_array().unwrap().is_empty());
        received.extend(
            frame["membership"]["statements"]
                .as_array()
                .unwrap()
                .clone(),
        );
        send(&mut peer, server.frame("ack", json!({"cursors":[]})));
    }
    assert_eq!(
        received
            .iter()
            .map(|v| values::binary(v.as_str().unwrap(), 65536).unwrap())
            .collect::<Vec<_>>(),
        expected
    );
    assert_eq!(receive(&mut peer)["more"], false);
    // A hole is unknown history, never silently truncated or skipped.
    server
        .oracle()
        .execute(
            "DELETE FROM membership_log WHERE revision=?",
            [format!("{:020}", 100)],
        )
        .unwrap();
    let mut peer = server.peer(DEVICE);
    send(
        &mut peer,
        server.frame(
            "hello",
            json!({"device":DEVICE,"membershipRevision":"100","cursors":[]}),
        ),
    );
    assert_eq!(receive(&mut peer)["code"], "RESYNC_REQUIRED");
}

#[test]
fn retained_device_and_member_wraps_are_scoped_paged_and_ordered() {
    use tmt_colab_model::{crypto, wrap};
    let server = Running::start(Tunnels::PRODUCT);
    let layout = Layout::open(&server.root).unwrap();
    let key = Keyring::read(&layout).unwrap();
    let member = key.management_member().unwrap();
    let mut store = Store::open(&layout).unwrap();
    let head = store
        .owner_head(&server.space, &key.owner_public())
        .unwrap()
        .unwrap();
    let change = key
        .sign_statement(
            Some(&head),
            "page.history",
            &serde_json::to_vec(&json!({"pageId":PAGE,"mode":"shared"})).unwrap(),
        )
        .unwrap();
    let genesis: Vec<u8> = server
        .oracle()
        .query_row(
            "SELECT envelope FROM membership_log WHERE revision=?",
            [format!("{:020}", 1)],
            |r| r.get(0),
        )
        .unwrap();
    let mut expected_statements = vec![
        values::encode_binary(&genesis),
        values::encode_binary(&change.to_json().unwrap()),
    ];
    let mut expected = Vec::new();
    store
        .owner_transaction(
            &server.space,
            &key.owner_public(),
            tmt_colab::store::owner::Mutation {
                operation_id: OTHER,
                digest: [13; 32],
                expected_revision: 1,
            },
            |tx| {
                tx.append_statement(&change)?;
                for epoch in 1..=65 {
                    tx.put_epoch_secret(PAGE, epoch, &[epoch as u8; 32])?;
                    if epoch > 1 {
                        let revision = tx.head().unwrap().revision + 1;
                        // This transport fixture admits signed policy, without materializing baselines.
                        let descriptor = json!({"pageId":PAGE,"epoch":epoch.to_string(),
                            "sourceDigest":values::encode_binary(&[1;32]),"baselineCommitment":values::encode_binary(&[2;32]),
                            "title":"","objectEnvelopeHash":values::encode_binary(&[3;32]),"membershipRevision":revision.to_string()});
                        let advanced = key.sign_statement(tx.head(), "epoch.advance",
                            &serde_json::to_vec(&json!({"pageId":PAGE,"epoch":epoch.to_string(),"cuts":[],
                                "baseline":descriptor,"wraps":[]}))?)?;
                        tx.append_statement(&advanced)?;
                        tx.advance_epoch(PAGE, epoch - 1)?;
                        expected_statements.push(values::encode_binary(&advanced.to_json()?));
                    }
                    for (kind, id) in [
                        ("device", DEVICE),
                        ("device", OTHER),
                        ("member", member.id.as_str()),
                    ] {
                        let envelope = key.seal_wrap(
                            &wrap::Header {
                                space: server.space.clone(),
                                page: PAGE.into(),
                                epoch: epoch.to_string(),
                                recipient_kind: kind.into(),
                                recipient_id: id.into(),
                                recipient_key: member.encryption_key,
                                signer_key: key.owner_public(),
                                membership_revision: tx.head().unwrap().revision.to_string(),
                            },
                            &[epoch as u8; 32],
                        )?;
                        tx.put_wrap(&envelope)?;
                        if epoch >= 2 && id != OTHER {
                            expected.push(values::encode_binary(&envelope.to_json()?));
                        }
                    }
                }
                Ok(Vec::new())
            },
        )
        .unwrap();
    let mut peer = server.peer(DEVICE);
    let mut hello = server.frame(
        "hello",
        json!({"device":DEVICE,"membershipRevision":"0","cursors":[]}),
    );
    hello["epoch"] = "65".into();
    send(&mut peer, hello);
    let first = receive(&mut peer);
    let mut statements = first["membershipHead"]["statements"]
        .as_array()
        .unwrap()
        .clone();
    let ack = |peer: &mut WebSocket<UnixStream>| {
        let mut frame = server.frame("ack", json!({"cursors":[]}));
        frame["epoch"] = "65".into();
        send(peer, frame);
    };
    ack(&mut peer);
    let mut actual = Vec::new();
    let mut count = 0;
    loop {
        let page = receive(&mut peer);
        assert!(page["streams"].as_array().unwrap().is_empty());
        if let Some(membership) = page.get("membership") {
            statements.extend(membership["statements"].as_array().unwrap().clone());
            ack(&mut peer);
            continue;
        }
        if let Some(wraps) = page.get("wraps") {
            let wraps = wraps.as_array().unwrap();
            assert!(wraps.len() <= 512);
            assert!(page.to_string().len() <= 65536);
            actual.extend(wraps.iter().map(|v| v.as_str().unwrap().to_owned()));
            count += 1;
        } else {
            // The owner-only prior-proof phase follows the retained wrap pages.
            assert_eq!(actual, expected);
            assert!(page.get("chains").is_some() || page["more"] == false);
            if let Some(chains) = page.get("chains") {
                assert!(chains.as_array().unwrap().is_empty());
                assert_eq!(page["more"], true);
            }
        }
        ack(&mut peer);
        if page["more"] == false {
            break;
        }
    }
    assert!(count > 1);
    assert_eq!(actual, expected);
    assert_eq!(
        statements,
        expected_statements
            .into_iter()
            .map(Value::String)
            .collect::<Vec<_>>()
    );
    let root = values::binary(first["membershipHead"]["ownerKey"].as_str().unwrap(), 32).unwrap();
    assert_eq!(
        crypto::space_id(root.as_slice().try_into().unwrap()).unwrap(),
        server.space
    );
}
#[test]
fn revoked_author_chain_is_verifiable_but_signed_log_denies_its_objects() {
    use tmt_colab_model::{certificate, payload, statement};
    let server = Running::start(Tunnels::PRODUCT);
    let mut writer = server.peer(DEVICE);
    hello(&server, &mut writer, DEVICE);
    let (frame, _, _) = server.append(DEVICE, 1, [0; 32]);
    send(&mut writer, frame);
    receive(&mut writer);
    receive(&mut writer);
    let layout = Layout::open(&server.root).unwrap();
    let key = Keyring::read(&layout).unwrap();
    let mut store = Store::open(&layout).unwrap();
    let head = store
        .owner_head(&server.space, &key.owner_public())
        .unwrap()
        .unwrap();
    let revoke = key
        .sign_statement(
            Some(&head),
            "device.revoke",
            &serde_json::to_vec(&json!({"deviceId":DEVICE,"cuts":[]})).unwrap(),
        )
        .unwrap();
    store
        .owner_transaction(
            &server.space,
            &key.owner_public(),
            tmt_colab::store::owner::Mutation {
                operation_id: OTHER,
                digest: [15; 32],
                expected_revision: 1,
            },
            |tx| {
                tx.append_statement(&revoke)?;
                Ok(Vec::new())
            },
        )
        .unwrap();
    let mut reader = server.peer(OTHER);
    let frames = hello(&server, &mut reader, OTHER);
    let mut verified = None;
    let mut revoked = Vec::new();
    let mut issuer = None;
    for raw in frames[0]["membershipHead"]["statements"]
        .as_array()
        .unwrap()
    {
        let bytes = values::binary(raw.as_str().unwrap(), 65536).unwrap();
        let envelope = statement::Envelope::from_json(&bytes).unwrap();
        let next = envelope
            .verify_next(&server.space, &key.owner_public(), verified.as_ref())
            .unwrap();
        if next.head.revision == 1 {
            issuer = Some(next.head.clone());
        }
        if let payload::Payload::DeviceRevoke(p) = next.payload {
            revoked.push(p.device_id);
        }
        verified = Some(next.head);
    }
    let page = frames
        .iter()
        .find(|p| p["streams"].as_array().is_some_and(|v| !v.is_empty()))
        .unwrap();
    let bytes = values::binary(page["chains"][0]["chain"].as_str().unwrap(), 16384).unwrap();
    let chain = certificate::Chain::from_json(&bytes).unwrap();
    let cert = chain.certificate().unwrap();
    let issuer = issuer.unwrap();
    chain
        .verify(&issuer.hash, &cert, &issuer.owner_member.signing_key)
        .unwrap();
    let entry = &page["streams"][0]["tail"][0];
    let object = object::Envelope::from_bytes(
        &values::binary(entry["envelope"].as_str().unwrap(), 65536).unwrap(),
    )
    .unwrap();
    tmt_colab_model::crypto::verify_signature(
        cert.signing_key,
        &object.signature_input().unwrap(),
        object.signature(),
    )
    .unwrap();
    // Positive chain/signature control passes; current verified revocation alone
    // denies this author, exactly the consumer's admission requirement.
    assert_eq!(cert.device_id, DEVICE);
    assert!(revoked.iter().any(|id| id == cert.device_id));
}

#[test]
fn large_membership_statement_bootstraps_with_exact_chunks_and_frame_credit() {
    let server = Running::start(Tunnels::PRODUCT);
    let layout = Layout::open(&server.root).unwrap();
    let key = Keyring::read(&layout).unwrap();
    let mut store = Store::open(&layout).unwrap();
    let head = store
        .owner_head(&server.space, &key.owner_public())
        .unwrap()
        .unwrap();
    let descriptor = json!({"pageId":PAGE,"epoch":"2","sourceDigest":values::encode_binary(&[1;32]),"baselineCommitment":values::encode_binary(&[2;32]),
        "title":"x".repeat(250*1024),"objectEnvelopeHash":values::encode_binary(&[3;32]),"membershipRevision":"2"});
    let statement = key
        .sign_statement(
            Some(&head),
            "epoch.advance",
            &serde_json::to_vec(
                &json!({"pageId":PAGE,"epoch":"2","cuts":[],"baseline":descriptor,"wraps":[]}),
            )
            .unwrap(),
        )
        .unwrap();
    let bytes = statement.to_json().unwrap();
    assert!(bytes.len() > 64 * 1024);
    assert!(bytes.len().div_ceil(limits::CHUNK_BYTES) > limits::SEND_QUEUE_FRAMES);
    store
        .owner_transaction(
            &server.space,
            &key.owner_public(),
            tmt_colab::store::owner::Mutation {
                operation_id: OTHER,
                digest: [14; 32],
                expected_revision: 1,
            },
            |tx| {
                tx.append_statement(&statement)?;
                Ok(Vec::new())
            },
        )
        .unwrap();
    let second_head = store
        .owner_head(&server.space, &key.owner_public())
        .unwrap()
        .unwrap();
    let successor = key
        .sign_statement(
            Some(&second_head),
            "page.history",
            &serde_json::to_vec(&json!({"pageId":PAGE,"mode":"current"})).unwrap(),
        )
        .unwrap();
    store
        .owner_transaction(
            &server.space,
            &key.owner_public(),
            tmt_colab::store::owner::Mutation {
                operation_id: "00000000-0000-4000-8000-000000000006",
                digest: [15; 32],
                expected_revision: 2,
            },
            |tx| {
                tx.append_statement(&successor)?;
                Ok(Vec::new())
            },
        )
        .unwrap();
    let genesis_bytes: Vec<u8> = server
        .oracle()
        .query_row(
            "SELECT envelope FROM membership_log WHERE revision=?",
            [format!("{:020}", 1)],
            |r| r.get(0),
        )
        .unwrap();
    let genesis = tmt_colab_model::statement::Envelope::from_json(&genesis_bytes).unwrap();
    let initial = genesis
        .verify_next(&server.space, &key.owner_public(), None)
        .unwrap()
        .head;
    // Fresh and resumed clients exercise a reference in later and first pages.
    for revision in ["0", "1"] {
        let mut peer = server.peer(DEVICE);
        send(
            &mut peer,
            server.frame(
                "hello",
                json!({"device":DEVICE,"membershipRevision":revision,"cursors":[]}),
            ),
        );
        let first = receive(&mut peer);
        assert_eq!(first["membershipHead"]["revision"], "3");
        assert_eq!(
            first["membershipHead"]["statementHash"],
            values::encode_binary(&successor.hash().unwrap())
        );
        let reference = if revision == "0" {
            assert_eq!(
                first["membershipHead"]["statements"],
                json!([values::encode_binary(&genesis.to_json().unwrap())])
            );
            receive(&mut peer)
        } else {
            first
        };
        let membership = if revision == "0" {
            &reference["membership"]
        } else {
            &reference["membershipHead"]
        };
        let hash = values::encode_binary(&statement.hash().unwrap());
        assert_eq!(membership["statements"], json!([{"statementHash":hash}]));
        assert_eq!(membership["more"], true);
        let count = bytes.len().div_ceil(limits::CHUNK_BYTES);
        let mut joined = Vec::new();
        let mut outstanding = if revision == "0" { 2 } else { 1 };
        for index in 0..count {
            let chunk = receive(&mut peer);
            assert_eq!(chunk["type"], "chunk");
            // A binary chunk (#5876): kind, hash, index, count and bytes, no scope fields.
            assert_eq!(chunk.as_object().unwrap().len(), 5);
            assert_eq!(chunk["statementHash"], hash);
            assert_eq!(chunk["index"], index);
            assert_eq!(chunk["count"], count);
            let part =
                values::binary(chunk["bytes"].as_str().unwrap(), limits::CHUNK_BYTES).unwrap();
            assert!(!part.is_empty());
            if index + 1 < count {
                assert_eq!(part.len(), limits::CHUNK_BYTES);
            }
            joined.extend(part);
            outstanding += 1;
            if outstanding == limits::SEND_QUEUE_FRAMES {
                peer.get_mut()
                    .set_read_timeout(Some(Duration::from_millis(100)))
                    .unwrap();
                assert!(
                    matches!(peer.read(), Err(tungstenite::Error::Io(e)) if matches!(e.kind(), std::io::ErrorKind::WouldBlock | std::io::ErrorKind::TimedOut))
                );
                peer.get_mut()
                    .set_read_timeout(Some(Duration::from_secs(3)))
                    .unwrap();
                for _ in 0..outstanding {
                    send(&mut peer, server.frame("ack", json!({"cursors":[]})));
                }
                outstanding = 0;
            }
        }
        assert_eq!(joined, bytes);
        let decoded = tmt_colab_model::statement::Envelope::from_json(&joined).unwrap();
        assert_eq!(decoded.hash().unwrap(), statement.hash().unwrap());
        let verified = decoded
            .verify_next(&server.space, &key.owner_public(), Some(&initial))
            .unwrap();
        assert_eq!(verified.head, second_head);
        for _ in 0..outstanding {
            send(&mut peer, server.frame("ack", json!({"cursors":[]})));
        }
        let next = receive(&mut peer);
        assert_eq!(
            next["membership"]["statements"],
            json!([values::encode_binary(&successor.to_json().unwrap())])
        );
        assert_eq!(next["membership"]["more"], false);
        send(&mut peer, server.frame("ack", json!({"cursors":[]})));
        assert_eq!(receive(&mut peer)["more"], false);
    }
    let stored: Vec<u8> = server
        .oracle()
        .query_row(
            "SELECT envelope FROM membership_log WHERE revision=?",
            [format!("{:020}", 2)],
            |r| r.get(0),
        )
        .unwrap();
    assert_eq!(stored, bytes);
}

#[test]
fn mounted_owner_rejects_corrupt_oversized_membership_log() {
    let server = Running::start(Tunnels::PRODUCT);
    // Owner admission verifies page policy before transport reads the corrupted log.
    let layout = Layout::open(&server.root).unwrap();
    let key = Keyring::read(&layout).unwrap();
    let mut store = Store::open(&layout).unwrap();
    let head = store
        .owner_head(&server.space, &key.owner_public())
        .unwrap()
        .unwrap();
    let statement = key
        .sign_statement(
            Some(&head),
            "page.history",
            &serde_json::to_vec(&json!({"pageId":PAGE,"mode":"current"})).unwrap(),
        )
        .unwrap();
    store
        .owner_transaction(
            &server.space,
            &key.owner_public(),
            tmt_colab::store::owner::Mutation {
                operation_id: OTHER,
                digest: [16; 32],
                expected_revision: 1,
            },
            |tx| {
                tx.append_statement(&statement)?;
                Ok(Vec::new())
            },
        )
        .unwrap();
    server
        .oracle()
        .execute(
            "UPDATE membership_log SET envelope=zeroblob(?) WHERE revision=?",
            rusqlite::params![(limits::STATEMENT_BYTES + 1) as i64, format!("{:020}", 2)],
        )
        .unwrap();
    let mut peer = server.peer(DEVICE);
    send(
        &mut peer,
        server.frame(
            "hello",
            json!({"device":DEVICE,"membershipRevision":"0","cursors":[]}),
        ),
    );
    assert_eq!(receive(&mut peer)["code"], "DENIED");
    let size: i64 = server
        .oracle()
        .query_row(
            "SELECT length(envelope) FROM membership_log WHERE revision=?",
            [format!("{:020}", 2)],
            |r| r.get(0),
        )
        .unwrap();
    assert_eq!(size, (limits::STATEMENT_BYTES + 1) as i64);
}

#[test]
fn owner_static_assets_have_exact_bytes_types_and_no_filesystem_path_resolution() {
    use tmt_colab::assets::{App, POLICY, RENDERER_POLICY};
    let directory = PathBuf::from(format!("/tmp/tmt-1253-build-{}", std::process::id()));
    fs::create_dir_all(directory.join("assets")).unwrap();
    assert!(!POLICY.contains("unsafe-inline"));
    assert!(RENDERER_POLICY.ends_with("sandbox allow-scripts"));
    let files = APP_FIXTURE;
    for (name, _, bytes) in files {
        fs::write(directory.join(name), bytes).unwrap();
    }
    let app = App::load(&directory).unwrap();
    fs::remove_dir_all(&directory).unwrap(); // No request-time file reads are possible.
    let server = Running::start_with_app(Tunnels::PRODUCT, Some(app));
    // The browser must load before Colab registration. This forwarded owner is
    // deliberately absent from the active device registrations above.
    let unregistered = "00000000-0000-4000-8000-000000000006";
    let headers = format!("{}\r\n", owner(unregistered));
    for (name, content_type, bytes) in files {
        let path = if name == "index.html" {
            "/".into()
        } else {
            format!("/{name}")
        };
        let mut socket = server.connect();
        socket
            .write_all(Running::get(&path, &headers).as_bytes())
            .unwrap();
        let mut reply = Vec::new();
        socket.read_to_end(&mut reply).unwrap();
        let end = reply.windows(4).position(|s| s == b"\r\n\r\n").unwrap() + 4;
        let head = std::str::from_utf8(&reply[..end]).unwrap();
        assert!(head.starts_with("HTTP/1.1 200"));
        assert!(head.contains(&format!("Content-Type: {content_type}\r\n")));
        assert!(head.contains(&format!("Content-Length: {}\r\n", reply.len() - end)));
        let policy = if name == "renderer.html" {
            RENDERER_POLICY
        } else {
            POLICY
        };
        assert!(head.contains(&format!("Content-Security-Policy: {policy}\r\n")));
        if name == "index.html" {
            let html = std::str::from_utf8(&reply[end..]).unwrap();
            let version = html
                .split_once("./assets/")
                .unwrap()
                .1
                .split_once('/')
                .unwrap()
                .0;
            assert_eq!(version.len(), 64);
            assert!(version.bytes().all(|byte| byte.is_ascii_hexdigit()));
            assert_eq!(
                html.replace(&format!("./assets/{version}/"), "./assets/")
                    .as_bytes(),
                bytes,
            );
        } else {
            assert_eq!(&reply[end..], bytes);
        }
        if tmt_colab::assets::anonymous_file(&path).is_some() {
            // The reader entry and its files are public static bytes.
            let public = server.request(&Running::get(&path, ""));
            assert!(public.starts_with("HTTP/1.1 200"), "{path}");
            assert!(public.ends_with(std::str::from_utf8(bytes).unwrap()));
            assert!(public.contains(&format!("Content-Security-Policy: {policy}\r\n")));
        } else if path != "/" {
            assert!(
                server
                    .request(&Running::get(&path, ""))
                    .starts_with("HTTP/1.1 403")
            );
        }
    }
    let guidance = server.request(&Running::get("/", ""));
    assert!(guidance.contains("Reopen the page to try again."));
    // The browser leaf owns the mark; the guidance page embeds its static-host copy exactly.
    let shared_mark =
        include_str!("../../../../../design/browser-ui/generated/brand-mark-static.svg");
    assert!(guidance.contains(&format!(
        r#"<span class="tmt-ui-brand">{}<span class="tmt-ui-wordmark">"#,
        shared_mark.trim()
    )));
    assert!(guidance.contains(r#"</svg><span class="tmt-ui-wordmark">Work</span></span>"#));
    assert!(!guidance.contains(r#"<span class="tmt-ui-mark""#));
    assert!(guidance.contains("<svg class=\"guidance-mark lucide\""));
    assert!(guidance.contains("<h2 class=\"tmt-ui-notice-heading\">Opening Work</h2>"));
    assert!(!guidance.contains("tmt remote pair"));
    assert!(guidance.contains("<link rel=\"stylesheet\" href=\"./assets/chrome.css\">"));
    assert!(guidance.contains("<main class=\"guidance-main\">"));
    assert!(
        guidance.contains("id=\"colab-recovery-status\" class=\"guidance-status\" role=\"status\"")
    );
    assert!(guidance.contains("id=\"colab-guidance\" class=\"guidance-detail\" hidden"));
    assert!(guidance.contains("<script type=\"module\" src=\"./assets/recovery.js\"></script>"));
    assert!(guidance.contains(&format!("Content-Security-Policy: {POLICY}\r\n")));
    assert!(!guidance.contains("unsafe-inline"));
    let read = server.request(&Running::get("/read", ""));
    assert!(read.starts_with("HTTP/1.1 200"));
    assert!(read.contains("Content-Type: text/html; charset=utf-8\r\n"));
    assert!(read.contains(&format!("Content-Security-Policy: {POLICY}\r\n")));
    assert!(read.ends_with(r#"<script type="module" src="./assets/reader.js"></script>"#));
    for path in ["/read/", "/read?x=1", "/reader.html"] {
        let reply = server.request(&Running::get(path, ""));
        assert!(!reply.starts_with("HTTP/1.1 200"), "{path}");
    }
    for path in [
        "/../index.html",
        "/assets/../index.html",
        "/assets/./app.js",
        "/assets/%2e%2e/index.html",
        "/assets/app.js?x=1",
        "/assets\\app.js",
        "//assets/app.js",
    ] {
        assert!(
            server
                .request(&Running::get(path, &headers))
                .starts_with("HTTP/1.1 400"),
            "{path}"
        );
    }
    assert!(
        server
            .request(&Running::get("/sync", &format!("{headers}{UPGRADE}")))
            .starts_with("HTTP/1.1 403")
    );
    assert!(
        server
            .request(&Running::get("/assets/missing.js", &headers))
            .starts_with("HTTP/1.1 404")
    );
    // Existing discovery dispatch keeps its JSON policy with an app loaded,
    // and still admits the forwarded owner before extension-key registration.
    for path in ["/api/session", "/api/pages"] {
        let reply = server.request(&Running::get(path, &headers));
        let (head, body) = reply.split_once("\r\n\r\n").unwrap();
        assert!(head.starts_with("HTTP/1.1 200"));
        assert!(head.contains("Content-Type: application/json"));
        assert!(!head.contains("unsafe-inline"));
        let body: Value = serde_json::from_str(body).unwrap();
        if path == "/api/session" {
            assert_eq!(body["deviceId"], unregistered);
            assert_eq!(body["grantRevision"], "1");
        } else {
            assert_eq!(body["spaceId"], server.space);
            assert_eq!(body["pages"][0]["pageId"], PAGE);
        }
        assert!(
            server
                .request(&Running::get(path, ""))
                .starts_with("HTTP/1.1 403")
        );
    }
    assert!(
        server
            .request("POST /assets/app.js HTTP/1.1\r\nHost: x\r\n\r\n")
            .starts_with("HTTP/1.1 403")
    );
    assert!(
        server
            .request(&format!("POST /assets/app.js HTTP/1.1\r\n{headers}\r\n"))
            .starts_with("HTTP/1.1 404")
    );
}

fn management_body(
    server: &Running,
    id: &str,
    revision: u64,
    operation: &str,
    payload: Value,
    sender: &str,
    issued: u64,
) -> String {
    let payload = serde_json::to_vec(&payload).unwrap();
    let request = tmt_colab_model::auth::management_input(&tmt_colab_model::auth::Management {
        space: &server.space,
        page: PAGE,
        expected_revision: &revision.to_string(),
        operation_id: id,
        operation,
        payload: &payload,
        sender_device: sender,
        issued_at: issued,
        expires_at: issued + 60_000,
    })
    .unwrap();
    json!({"request":values::encode_binary(&request),"payload":values::encode_binary(&payload),
        "signature":values::encode_binary(&signing(sender).sign(&request).to_bytes())})
    .to_string()
}
fn local_management(
    server: &Running,
    id: &str,
    revision: u64,
    operation: &str,
    payload: Value,
) -> String {
    json!({"space":server.space,"page":PAGE,"expectedRevision":revision.to_string(),"operationId":id,
        "operation":operation,"payload":values::encode_binary(&serde_json::to_vec(&payload).unwrap())}).to_string()
}
fn management_member(id: &str, seed: u8) -> Value {
    json!({"memberId":id,"role":"viewer","pages":[PAGE],
        "signKey":values::encode_binary(SigningKey::from_bytes(&[seed;32]).verifying_key().as_bytes()),
        "encKey":values::encode_binary(&tmt_colab_model::wrap::RecipientKey::from_seed(&[seed+1;32]).unwrap().public_key())})
}
fn management_recipient(
    server: &Running,
    kind: &str,
    id: &str,
) -> tmt_colab::store::owner::Recipient {
    let bytes: Vec<u8> = server
        .oracle()
        .query_row(
            "SELECT record FROM recipients WHERE kind=? AND id=?",
            [kind, id],
            |r| r.get(0),
        )
        .unwrap();
    serde_json::from_slice(&bytes).unwrap()
}
fn management_response(server: &Running, raw: &str, revision: &str) -> Value {
    assert!(raw.starts_with("HTTP/1.1 200"), "{raw}");
    let body: Value = serde_json::from_str(raw.split_once("\r\n\r\n").unwrap().1).unwrap();
    assert_eq!(body["membershipHead"]["revision"], revision);
    assert_eq!(
        values::binary(
            body["membershipHead"]["statementHash"].as_str().unwrap(),
            32
        )
        .unwrap()
        .len(),
        32
    );
    let key = Keyring::read(&Layout::existing(&server.root).unwrap().unwrap()).unwrap();
    let db = server.oracle();
    let mut log = db
        .prepare("SELECT envelope FROM membership_log ORDER BY revision")
        .unwrap();
    let mut head = None;
    let mut deleted = false;
    for bytes in log.query_map([], |r| r.get::<_, Vec<u8>>(0)).unwrap() {
        let envelope = tmt_colab_model::statement::Envelope::from_json(&bytes.unwrap()).unwrap();
        let verified = envelope
            .verify_next(&server.space, &key.owner_public(), head.as_ref())
            .unwrap();
        deleted = verified.header.operation == "page.delete";
        head = Some(verified.head);
        if head.as_ref().unwrap().revision.to_string() == revision {
            break;
        }
    }
    assert_eq!(body.as_object().unwrap().len(), if deleted { 3 } else { 2 });
    if deleted {
        assert_eq!(body["storage"], "pending");
    }
    let head = head.unwrap();
    assert_eq!(head.revision.to_string(), revision);
    assert_eq!(
        values::encode_binary(&head.hash),
        body["membershipHead"]["statementHash"]
    );
    body
}
#[test]
fn management_owner_admission_exact_replay_local_ipc_and_epoch_close_twice() {
    const OP: &str = "40000000-0000-4000-8000-000000000001";
    const LOCAL: &str = "40000000-0000-4000-8000-000000000002";
    const ADVANCE: &str = "40000000-0000-4000-8000-000000000003";
    const STALE: &str = "40000000-0000-4000-8000-000000000004";
    let path = tmt_colab::management::PATH;
    let ipc = tmt_colab::management::LOCAL_PATH;
    for _ in 0..2 {
        let server = Running::start(Tunnels::PRODUCT);
        server
            .oracle()
            .execute(
                "INSERT INTO epoch_secrets(page,epoch,secret) VALUES (?, '00000000000000000001', ?)",
                rusqlite::params![PAGE, [8u8; 32].as_slice()],
            )
            .unwrap();
        let issued = now();
        let payload = management_member("60000000-0000-4000-8000-000000000001", 20);
        let body = management_body(
            &server,
            OP,
            1,
            "member.add",
            payload.clone(),
            DEVICE,
            issued,
        );
        let header = format!("{}\r\n", owner(DEVICE));
        let denied = server.event(path, "", &body);
        assert!(
            denied.starts_with("HTTP/1.1 403") && denied.ends_with("DENIED"),
            "{denied}"
        );
        let wrong_device = server.event(path, &format!("{}\r\n", owner(OTHER)), &body);
        assert!(
            wrong_device.starts_with("HTTP/1.1 403") && wrong_device.ends_with("DENIED"),
            "{wrong_device}"
        );
        let mut non_owner: Value = serde_json::from_str(&context(DEVICE)).unwrap();
        non_owner["owner"] = false.into();
        let non_owner_header = format!("tmt-device-context: {non_owner}\r\n");
        assert!(
            server
                .event(path, &non_owner_header, &body)
                .ends_with("DENIED")
        );
        let expired = management_body(
            &server,
            OP,
            1,
            "member.add",
            payload.clone(),
            DEVICE,
            issued - 120_000,
        );
        assert!(server.event(path, &header, &expired).ends_with("EXPIRED"));
        let mut bad_signature: Value = serde_json::from_str(&body).unwrap();
        bad_signature["signature"] = values::encode_binary(&[0; 64]).into();
        assert!(
            server
                .event(path, &header, &bad_signature.to_string())
                .ends_with("DENIED")
        );
        let computed = management_body(
            &server,
            OP,
            1,
            "member.add",
            json!({"pageId":PAGE,"cuts":[]}),
            DEVICE,
            issued,
        );
        assert!(server.event(path, &header, &computed).ends_with("INVALID"));
        let rows = |table| {
            server
                .oracle()
                .query_row(&format!("SELECT count(*) FROM {table}"), [], |r| {
                    r.get::<_, i64>(0)
                })
                .unwrap()
        };
        assert_eq!(rows("membership_log"), 1);
        assert_eq!(rows("owner_operations"), 1);
        let response = server.event(path, &header, &body);
        let result = management_response(&server, &response, "2");
        assert_eq!(result["operationId"], OP);
        let added = management_recipient(&server, "member", "60000000-0000-4000-8000-000000000001");
        assert_eq!(added.role.as_deref(), Some("viewer"));
        assert_eq!(added.pages, [PAGE]);
        assert!(!added.revoked);
        assert_eq!(rows("membership_log"), 2);
        assert_eq!(server.event(path, &header, &body), response);
        assert_eq!(rows("owner_operations"), 2);
        let changed = management_body(
            &server,
            OP,
            1,
            "member.add",
            payload.clone(),
            DEVICE,
            issued - 1,
        );
        assert!(server.event(path, &header, &changed).ends_with("CONFLICT"));
        let stale = management_body(
            &server,
            STALE,
            1,
            "member.add",
            management_member("60000000-0000-4000-8000-000000000003", 24),
            DEVICE,
            issued,
        );
        let stale_response = server.event(path, &header, &stale);
        assert!(stale_response.ends_with("STALE_HEAD"), "{stale_response}");
        assert_eq!(rows("membership_log"), 2);
        let local = local_management(
            &server,
            LOCAL,
            2,
            "member.add",
            management_member("60000000-0000-4000-8000-000000000002", 22),
        );
        // The reserved socket route is root-authorized even without a Remote device.
        let local_added = server.event(ipc, "", &local);
        management_response(&server, &local_added, "3");
        assert!(
            server
                .event(ipc, &non_owner_header, &local)
                .ends_with("DENIED")
        );
        assert_eq!(
            server.event(path, &header, &body),
            response,
            "replay must retain its original head after later commits"
        );
        assert!(
            server
                .request(&Running::get(ipc, ""))
                .starts_with("HTTP/1.1 400")
        );
        assert!(server.event(ipc, "", &body).ends_with("INVALID"));
        let mut peer = server.peer(DEVICE);
        hello(&server, &mut peer, DEVICE);
        let advance =
            local_management(&server, ADVANCE, 3, "epoch.advance", json!({"pageId":PAGE}));
        management_response(&server, &server.event(ipc, "", &advance), "4");
        match peer.read() {
            Ok(Message::Close(Some(close))) => assert_eq!(close.reason, "STALE_EPOCH"),
            other => panic!("epoch advance did not close the subscribed peer: {other:?}"),
        }
        let role = management_body(
            &server,
            "40000000-0000-4000-8000-000000000005",
            4,
            "member.role",
            json!({"memberId":"60000000-0000-4000-8000-000000000001","role":"commenter","pages":[PAGE]}),
            DEVICE,
            now(),
        );
        management_response(&server, &server.event(path, &header, &role), "5");
        assert_eq!(
            management_recipient(&server, "member", "60000000-0000-4000-8000-000000000001")
                .role
                .as_deref(),
            Some("commenter")
        );
        let remove = management_body(
            &server,
            "40000000-0000-4000-8000-000000000006",
            5,
            "member.remove",
            json!({"memberId":"60000000-0000-4000-8000-000000000001","pages":[PAGE]}),
            DEVICE,
            now(),
        );
        management_response(&server, &server.event(path, &header, &remove), "7");
        assert!(
            management_recipient(&server, "member", "60000000-0000-4000-8000-000000000001").revoked
        );
        assert_eq!(rows("membership_log"), 7);
        assert_eq!(rows("owner_operations"), 6);
        server
            .oracle()
            .execute(
                "UPDATE device_registrations SET revoked=1 WHERE device_id=?",
                [DEVICE],
            )
            .unwrap();
        let revoked = server.event(path, &header, &body);
        assert!(revoked.starts_with("HTTP/1.1 403") && revoked.ends_with("DENIED"));
        assert_eq!(rows("owner_operations"), 6);
        drop(peer);
        let socket_path = server.path.clone();
        drop(server);
        assert!(!socket_path.exists());
    }
}
#[test]
fn management_receipt_failure_rolls_back_signed_membership_and_remains_retryable() {
    const OP: &str = "50000000-0000-4000-8000-000000000001";
    let server = Running::start(Tunnels::PRODUCT);
    server
        .oracle()
        .execute(
            "INSERT INTO epoch_secrets(page,epoch,secret) VALUES (?, '00000000000000000001', ?)",
            rusqlite::params![PAGE, [8u8; 32].as_slice()],
        )
        .unwrap();
    server.oracle().execute_batch(&format!("CREATE TRIGGER reject_management BEFORE INSERT ON owner_operations WHEN NEW.id='{OP}' BEGIN SELECT RAISE(ABORT,'injected receipt failure'); END;")).unwrap();
    let body = management_body(
        &server,
        OP,
        1,
        "member.add",
        management_member("60000000-0000-4000-8000-000000000001", 20),
        DEVICE,
        now(),
    );
    let header = format!("{}\r\n", owner(DEVICE));
    let failed = server.event(tmt_colab::management::PATH, &header, &body);
    assert!(
        failed.starts_with("HTTP/1.1 503") && failed.ends_with("UNAVAILABLE"),
        "{failed}"
    );
    assert_eq!(
        server
            .oracle()
            .query_row("SELECT count(*) FROM membership_log", [], |r| r
                .get::<_, i64>(0))
            .unwrap(),
        1
    );
    assert_eq!(
        server
            .oracle()
            .query_row("SELECT count(*) FROM owner_operations", [], |r| r
                .get::<_, i64>(0))
            .unwrap(),
        1
    );
    server
        .oracle()
        .execute_batch("DROP TRIGGER reject_management")
        .unwrap();
    management_response(
        &server,
        &server.event(tmt_colab::management::PATH, &header, &body),
        "2",
    );
}

#[test]
fn management_link_add_reset_remove_fence_scope_replay_and_seed_disclosure() {
    const OLD: &str = "70000000-0000-4000-8000-000000000001";
    const NEW: &str = "70000000-0000-4000-8000-000000000002";
    const ADD: &str = "80000000-0000-4000-8000-000000000001";
    const RESET: &str = "80000000-0000-4000-8000-000000000002";
    const REMOVE: &str = "80000000-0000-4000-8000-000000000003";
    const BAD_SCOPE: &str = "80000000-0000-4000-8000-000000000004";
    let server = Running::start(Tunnels::PRODUCT);
    let layout = Layout::existing(&server.root).unwrap().unwrap();
    let key = Keyring::read(&layout).unwrap();
    // Fixture setup establishes an owner-signed link policy and initial key;
    // all tested management changes go through the mounted socket and runner.
    let mut store = Store::open(&layout).unwrap();
    store
        .owner_transaction(
            &server.space,
            &key.owner_public(),
            tmt_colab::store::owner::Mutation {
                operation_id: "90000000-0000-4000-8000-000000000001",
                digest: [19; 32],
                expected_revision: 1,
            },
            |tx| {
                let payload =
                    serde_json::to_vec(&json!({"pageId":PAGE,"mode":"link","epoch":"1"}))?;
                tx.append_statement(&key.sign_statement(tx.head(), "page.share", &payload)?)?;
                tx.put_epoch_secret(PAGE, 1, &[8; 32])?;
                Ok(b"fixture link policy".to_vec())
            },
        )
        .unwrap();
    store.close().unwrap();
    let header = format!("{}\r\n", owner(DEVICE));
    let link = |id, seed| json!({"linkId":id,"role":"viewer","pages":[PAGE],"seed":values::encode_binary(&[seed;32])});
    let old_seed = values::encode_binary(&[31; 32]);
    let new_seed = values::encode_binary(&[33; 32]);
    let add = management_body(&server, ADD, 2, "link.add", link(OLD, 31), DEVICE, now());
    management_response(
        &server,
        &server.event(tmt_colab::management::PATH, &header, &add),
        "3",
    );
    assert!(!management_recipient(&server, "link", OLD).revoked);
    let bad = management_body(
        &server,
        BAD_SCOPE,
        3,
        "link.remove",
        json!({"linkId":OLD,"pages":[PAGE,OTHER],"replacement":null}),
        DEVICE,
        now(),
    );
    assert!(
        server
            .event(tmt_colab::management::PATH, &header, &bad)
            .ends_with("STALE_HEAD")
    );
    let mut peer = server.peer(DEVICE);
    hello(&server, &mut peer, DEVICE);
    let reset_payload = json!({"linkId":OLD,"pages":[PAGE],"replacement":link(NEW,33)});
    let reset = management_body(
        &server,
        RESET,
        3,
        "link.remove",
        reset_payload.clone(),
        DEVICE,
        now(),
    );
    let response = server.event(tmt_colab::management::PATH, &header, &reset);
    management_response(&server, &response, "6");
    assert!(management_recipient(&server, "link", OLD).revoked);
    assert!(!management_recipient(&server, "link", NEW).revoked);
    match peer.read() {
        Ok(Message::Close(Some(close))) => assert_eq!(close.reason, "STALE_EPOCH"),
        other => panic!("Reset left a stale subscription alive: {other:?}"),
    }
    assert_eq!(
        server.event(tmt_colab::management::PATH, &header, &reset),
        response
    );
    let mut changed = reset_payload;
    changed["replacement"]["seed"] = values::encode_binary(&[34; 32]).into();
    let changed = management_body(&server, RESET, 3, "link.remove", changed, DEVICE, now());
    assert!(
        server
            .event(tmt_colab::management::PATH, &header, &changed)
            .ends_with("CONFLICT")
    );
    let remove = management_body(
        &server,
        REMOVE,
        6,
        "link.remove",
        json!({"linkId":NEW,"pages":[PAGE],"replacement":null}),
        DEVICE,
        now(),
    );
    management_response(
        &server,
        &server.event(tmt_colab::management::PATH, &header, &remove),
        "8",
    );
    assert!(management_recipient(&server, "link", NEW).revoked);
    assert_eq!(
        server
            .oracle()
            .query_row("SELECT count(*) FROM membership_log", [], |r| r
                .get::<_, i64>(0))
            .unwrap(),
        8
    );
    let db = server.oracle();
    let mut rows = db
        .prepare(
            "SELECT outcome FROM owner_operations UNION ALL SELECT envelope FROM membership_log",
        )
        .unwrap();
    for bytes in rows.query_map([], |r| r.get::<_, Vec<u8>>(0)).unwrap() {
        let bytes = bytes.unwrap();
        for seed in [
            old_seed.as_bytes(),
            new_seed.as_bytes(),
            [31u8; 32].as_slice(),
            [33u8; 32].as_slice(),
        ] {
            assert!(
                !bytes.windows(seed.len()).any(|part| part == seed),
                "seed leaked into durable public output"
            );
        }
    }
    assert!(!response.contains(&old_seed) && !response.contains(&new_seed));
}
#[test]
fn management_page_policy_lifecycle_keeps_archived_reads_and_closes_deleted_peers() {
    let server = Running::start(Tunnels::PRODUCT);
    server
        .oracle()
        .execute(
            "INSERT INTO epoch_secrets(page,epoch,secret) VALUES (?, '00000000000000000001', ?)",
            rusqlite::params![PAGE, [8u8; 32].as_slice()],
        )
        .unwrap();
    let path = tmt_colab::management::PATH;
    let header = format!("{}\r\n", owner(DEVICE));
    for (index, (operation, payload)) in [
        ("page.share", json!({"pageId":PAGE,"mode":"link"})),
        ("page.history", json!({"pageId":PAGE,"mode":"current"})),
        ("retention.set", json!({"pageId":PAGE,"days":30})),
    ]
    .into_iter()
    .enumerate()
    {
        let revision = index as u64 + 1;
        let body = management_body(
            &server,
            &format!("90000000-0000-4000-8000-{revision:012}"),
            revision,
            operation,
            payload,
            DEVICE,
            now(),
        );
        management_response(
            &server,
            &server.event(path, &header, &body),
            &(revision + 1).to_string(),
        );
    }
    let mut peer = server.peer(DEVICE);
    hello(&server, &mut peer, DEVICE);
    let archive = management_body(
        &server,
        "90000000-0000-4000-8000-000000000004",
        4,
        "page.archive",
        json!({"pageId":PAGE}),
        DEVICE,
        now(),
    );
    let archived = server.event(path, &header, &archive);
    management_response(&server, &archived, "5");
    match peer.read() {
        Ok(Message::Close(Some(close))) => assert_eq!(close.reason, "RESYNC_REQUIRED"),
        other => panic!("archive did not invalidate the old page view: {other:?}"),
    }
    let mut peer = server.peer(DEVICE);
    hello(&server, &mut peer, DEVICE);
    // Replaying the archive does not invalidate the fresh read connection.
    assert_eq!(server.event(path, &header, &archive), archived);
    peer.send(Message::Ping(vec![4].into())).unwrap();
    assert!(
        matches!(peer.read().unwrap(), Message::Pong(_)),
        "archive preserves read access"
    );
    let mut writer = server.peer(OTHER);
    hello(&server, &mut writer, OTHER);
    let (append, _, _) = server.append(OTHER, 1, [0; 32]);
    send(&mut writer, append);
    assert_eq!(receive(&mut writer)["code"], "DENIED");
    assert_eq!(
        server
            .oracle()
            .query_row("SELECT count(*) FROM receipts", [], |row| row
                .get::<_, i64>(0))
            .unwrap(),
        0
    );
    let page_list = server.request(&Running::get("/api/pages", &header));
    let pages: Value = serde_json::from_str(page_list.split_once("\r\n\r\n").unwrap().1).unwrap();
    assert_eq!(pages["pages"][0]["archived"], true);
    assert_eq!(pages["pages"][0]["sharing"], "link");
    assert_eq!(pages["pages"][0]["history"], "current");
    let restore = management_body(
        &server,
        "90000000-0000-4000-8000-000000000005",
        5,
        "page.unarchive",
        json!({"pageId":PAGE}),
        DEVICE,
        now(),
    );
    let restored = server.event(path, &header, &restore);
    management_response(&server, &restored, "6");
    match peer.read() {
        Ok(Message::Close(Some(close))) => assert_eq!(close.reason, "RESYNC_REQUIRED"),
        other => panic!("restore reused the archived page admission: {other:?}"),
    }
    let mut peer = server.peer(DEVICE);
    let frames = hello(&server, &mut peer, DEVICE);
    assert_eq!(frames[0]["membershipHead"]["revision"], "6");
    assert_eq!(server.event(path, &header, &restore), restored);
    peer.send(Message::Ping(vec![6].into())).unwrap();
    assert!(matches!(peer.read().unwrap(), Message::Pong(_)));
    let page_list = server.request(&Running::get("/api/pages", &header));
    let pages: Value = serde_json::from_str(page_list.split_once("\r\n\r\n").unwrap().1).unwrap();
    assert_eq!(pages["pages"][0]["archived"], false);
    assert_eq!(pages["pages"][0]["sharing"], "link");
    assert_eq!(pages["pages"][0]["history"], "current");
    // Only a newly admitted session with the restored membership cut can write.
    let context = object::Context {
        space: server.space.clone(),
        page: PAGE.into(),
        epoch: "1".into(),
        kind: "update".into(),
        namespace: "content".into(),
        author_device: DEVICE.into(),
        membership_revision: "6".into(),
        stream_seq: "1".into(),
        prev_hash: [0; 32],
    };
    let envelope = object::seal(&context, &[8; 32], &signing(DEVICE), b"restored update").unwrap();
    send(
        &mut peer,
        server.frame(
            "append",
            json!({
                "streamId":DEVICE,"seq":"1",
                "envelopeHash":values::encode_binary(&envelope.hash().unwrap()),
                "envelope":values::encode_binary(&envelope.to_bytes().unwrap())
            }),
        ),
    );
    let (receipt, before) = receive_until(&mut peer, "receipt");
    assert_eq!(receipt["type"], "receipt");
    if !before.iter().any(|frame| frame["type"] == "broadcast") {
        assert_eq!(receive(&mut peer)["type"], "broadcast");
    }
    let delete = local_management(
        &server,
        "90000000-0000-4000-8000-000000000006",
        6,
        "page.delete",
        json!({"pageId":PAGE}),
    );
    let deleted = server.event(tmt_colab::management::LOCAL_PATH, "", &delete);
    management_response(&server, &deleted, "7");
    match peer.read() {
        Ok(Message::Close(Some(close))) => assert_eq!(close.reason, "DENIED"),
        other => panic!("delete left a subscribed peer alive: {other:?}"),
    }
    assert_eq!(
        server.event(tmt_colab::management::LOCAL_PATH, "", &delete),
        deleted
    );
    assert_eq!(
        server.event(path, &header, &archive),
        archived,
        "replay retains its committed head after deletion"
    );
    let db = server.oracle();
    for (table, expected) in [
        ("membership_log", 7),
        ("owner_operations", 7),
        ("epoch_secrets", 0),
    ] {
        let count: i64 = db
            .query_row(&format!("SELECT count(*) FROM {table}"), [], |r| r.get(0))
            .unwrap();
        assert_eq!(count, expected);
    }
    let page_list = server.request(&Running::get("/api/pages", &header));
    let pages: Value = serde_json::from_str(page_list.split_once("\r\n\r\n").unwrap().1).unwrap();
    assert_eq!(pages["pages"], json!([]));
    assert_eq!(pages["pageIds"], json!([{"pageId":PAGE,"deleted":true}]));
    let alias_header = format!("{header}tmt-mount: /r/abcdefghijklmnop/x/colab/\r\n");
    let alias = server.request(&Running::get(&format!("/p/{PAGE}"), &alias_header));
    assert!(alias.starts_with("HTTP/1.1 200"), "{alias}");
    assert!(!alias.contains("Location:"));
    // Deletion followed by a new page with the same short prefix cannot rebind the old link.
    let later = "00000000-1000-4000-8000-000000000002";
    server
        .oracle()
        .execute("INSERT INTO pages(page,epoch) VALUES (?, '1')", [later])
        .unwrap();
    let historical = server.request(&Running::get("/p/00000000", &alias_header));
    assert_eq!(
        historical, alias,
        "public entry does not resolve the tombstone or collision"
    );
    assert!(!historical.contains(&format!("%2Fpages%2F{later}")));
    let list = server.request(&Running::get("/api/pages", &header));
    let list: Value = serde_json::from_str(list.split_once("\r\n\r\n").unwrap().1).unwrap();
    assert_eq!(
        list["pageIds"],
        json!([{"pageId":PAGE,"deleted":true},{"pageId":later,"deleted":false}])
    );
}
#[test]
fn management_public_share_uses_trusted_loopback_and_owner_published_keys() {
    let server = Running::start(Tunnels::PRODUCT);
    server
        .oracle()
        .execute(
            "INSERT INTO epoch_secrets(page,epoch,secret) VALUES (?, '00000000000000000001', ?)",
            rusqlite::params![PAGE, [8u8; 32].as_slice()],
        )
        .unwrap();
    let path = tmt_colab::management::PATH;
    let header = format!("{}\r\n", owner(DEVICE));
    let id = "90000000-0000-4000-8000-000000000006";
    let invalid = management_body(
        &server,
        id,
        1,
        "page.share",
        json!({"pageId":PAGE,"mode":"public","publication":"cloud"}),
        DEVICE,
        now(),
    );
    assert!(server.event(path, &header, &invalid).ends_with("INVALID"));
    let body = management_body(
        &server,
        id,
        1,
        "page.share",
        json!({"pageId":PAGE,"mode":"public"}),
        DEVICE,
        now(),
    );
    management_response(&server, &server.event(path, &header, &body), "3");
    let db = server.oracle();
    let bytes: Vec<u8> = db
        .query_row(
            "SELECT envelope FROM membership_log WHERE revision=?",
            [format!("{:020}", 3)],
            |r| r.get(0),
        )
        .unwrap();
    let envelope: Value = serde_json::from_slice(&bytes).unwrap();
    let payload: Value = serde_json::from_slice(
        &values::binary(envelope["payload"].as_str().unwrap(), 65536).unwrap(),
    )
    .unwrap();
    assert_eq!(payload["mode"], "public");
    assert_eq!(payload["epoch"], "2");
    assert_eq!(payload["publishedKeys"].as_array().unwrap().len(), 2);
    for (index, epoch) in [1, 2].into_iter().enumerate() {
        let secret: Vec<u8> = db
            .query_row(
                "SELECT secret FROM epoch_secrets WHERE page=? AND epoch=?",
                rusqlite::params![PAGE, format!("{epoch:020}")],
                |r| r.get(0),
            )
            .unwrap();
        assert_eq!(payload["publishedKeys"][index]["epoch"], epoch.to_string());
        assert_eq!(
            payload["publishedKeys"][index]["key"],
            values::encode_binary(&secret)
        );
    }
}
#[test]
fn management_root_ipc_rejects_forwarded_headers_before_parsing_without_effects() {
    let server = Running::start(Tunnels::PRODUCT);
    server
        .oracle()
        .execute(
            "INSERT INTO epoch_secrets(page,epoch,secret) VALUES (?, '00000000000000000001', ?)",
            rusqlite::params![PAGE, [8u8; 32].as_slice()],
        )
        .unwrap();
    let path = tmt_colab::management::LOCAL_PATH;
    let body = local_management(
        &server,
        "40000000-0000-4000-8000-000000000007",
        1,
        "member.add",
        management_member("60000000-0000-4000-8000-000000000001", 20),
    );
    for header in [
        format!("{}\r\n", owner(DEVICE)),
        "tmt-device-context: not json\r\n".into(),
        "tmt-device-context: \r\n".into(),
        "tmt-device-event: 1\r\n".into(),
        "tmt-device-event: forged\r\n".into(),
        "tmt-device-event: \r\n".into(),
        format!("{}\r\ntmt-device-event: 1\r\n", owner(DEVICE)),
    ] {
        for body in [body.as_str(), "not json"] {
            let response = server.event(path, &header, body);
            assert!(
                response.starts_with("HTTP/1.1 403") && response.ends_with("DENIED"),
                "{response}"
            );
        }
    }
    for table in ["membership_log", "owner_operations", "recipients"] {
        let count: i64 = server
            .oracle()
            .query_row(&format!("SELECT count(*) FROM {table}"), [], |r| r.get(0))
            .unwrap();
        assert_eq!(count, 1, "forwarded local request changed {table}");
    }
    // The same frozen request remains usable by a root-local caller without headers.
    management_response(&server, &server.event(path, "", &body), "2");
}

/// A running server, its page key, and one subscribed browser-style peer.
fn publish_fixture() -> (
    Running,
    tmt_colab::keyring::Layout,
    Keyring,
    WebSocket<UnixStream>,
) {
    let server = Running::start(Tunnels::PRODUCT);
    let layout = Layout::existing(&server.root).unwrap().unwrap();
    let key = Keyring::read(&layout).unwrap();
    // The fixture supplies an existing page key; the CLI must not initialize it.
    server
        .oracle()
        .execute(
            "INSERT INTO epoch_secrets VALUES (?,?,?)",
            rusqlite::params![PAGE, format!("{:020}", 1), [8u8; 32].as_slice()],
        )
        .unwrap();
    let (socket, head) = server.tunnel();
    assert!(head.starts_with("HTTP/1.1 101"));
    let mut peer = WebSocket::from_raw_socket(socket, Role::Client, None);
    hello(&server, &mut peer, DEVICE);
    (server, layout, key, peer)
}
fn prepare_write(
    layout: &tmt_colab::keyring::Layout,
    key: &Keyring,
    source: &str,
) -> tmt_colab::page::FrozenPublication {
    use tmt_colab::{
        decoder::{ContentEdit, Decoder},
        page::{self, PublicationPreparation},
    };
    let store = Store::read(layout).unwrap();
    let mut decoder = Decoder::with_config(support::decoder_config(
        env!("CARGO_BIN_EXE_tmt-colab").into(),
    ))
    .unwrap();
    let prepared = page::prepare_publication(
        &store,
        key,
        PAGE,
        ContentEdit {
            layout: None,
            source,
            publisher_agent: None,
            attachments: None,
        },
        None,
        &mut decoder,
        now(),
    )
    .unwrap();
    store.close().unwrap();
    match prepared {
        PublicationPreparation::Write(frozen) => frozen,
        PublicationPreparation::Noop { .. } => panic!("expected a write"),
    }
}
fn author_key(frozen: &tmt_colab::page::FrozenPublication) -> [u8; 32] {
    *tmt_colab_model::certificate::Chain::from_json(frozen.chain())
        .unwrap()
        .certificate()
        .unwrap()
        .signing_key
}

/// Drain a committed batch on this socket, returning exact authenticated envelope bytes.
/// Each wire frame releases only its own credit; chunks must remain consecutive within an entry.
fn receive_batch(
    server: &Running,
    peer: &mut WebSocket<UnixStream>,
    count: usize,
    cursor: &mut Option<Value>,
) -> Vec<(Value, Vec<u8>)> {
    let mut entries = Vec::new();
    let mut previous: Option<(String, u64, [u8; 32])> = None;
    let mut credits = 0;
    let mut credited = |peer: &mut WebSocket<UnixStream>, cursor: &Option<Value>| {
        let frame = receive(peer);
        credits += 1;
        if credits == limits::SEND_QUEUE_FRAMES {
            let timeout = peer.get_ref().read_timeout().unwrap();
            peer.get_ref()
                .set_read_timeout(Some(Duration::from_millis(50)))
                .unwrap();
            assert!(
                matches!(peer.read(), Err(tungstenite::Error::Io(e))
                if matches!(e.kind(), std::io::ErrorKind::WouldBlock | std::io::ErrorKind::TimedOut)),
                "a ninth unacknowledged frame bypassed the credit bound"
            );
            peer.get_ref().set_read_timeout(timeout).unwrap();
            for _ in 0..credits {
                send(
                    peer,
                    server.frame("ack", json!({"cursors":cursor.iter().collect::<Vec<_>>()})),
                );
            }
            credits = 0;
        }
        frame
    };
    for _ in 0..count {
        let broadcast = credited(peer, cursor);
        assert_eq!(broadcast["type"], "broadcast", "{broadcast}");
        assert_eq!(broadcast["space"], server.space);
        assert_eq!(broadcast["page"], PAGE);
        assert_eq!(broadcast["epoch"], "1");
        let bytes = if let Some(inline) = broadcast["envelope"].as_str() {
            values::binary(inline, limits::OBJECT_BYTES).unwrap()
        } else {
            let mut bytes = Vec::new();
            let mut count = None;
            for index in 0..limits::OBJECT_BYTES.div_ceil(limits::CHUNK_BYTES) {
                let chunk = credited(peer, cursor);
                assert_eq!(chunk["type"], "chunk", "{chunk}");
                // A binary chunk (#5876) names its transfer by hash; the scope is the reference's.
                assert_eq!(chunk["envelopeHash"], broadcast["envelopeHash"]);
                assert_eq!(chunk["index"], index);
                let n = *count.get_or_insert_with(|| chunk["count"].as_u64().unwrap() as usize);
                assert!(n > 0 && n <= limits::OBJECT_BYTES.div_ceil(limits::CHUNK_BYTES));
                assert_eq!(chunk["count"], n);
                let part =
                    values::binary(chunk["bytes"].as_str().unwrap(), limits::CHUNK_BYTES).unwrap();
                if index + 1 < n {
                    assert_eq!(part.len(), limits::CHUNK_BYTES);
                }
                bytes.extend(part);
                if index + 1 == n {
                    break;
                }
            }
            assert!(bytes.len() > limits::CHUNK_BYTES && bytes.len() <= limits::OBJECT_BYTES);
            bytes
        };
        let envelope = object::Envelope::from_bytes(&bytes).unwrap();
        let hash = envelope.hash().unwrap();
        assert_eq!(broadcast["envelopeHash"], values::encode_binary(&hash));
        let header = object::Header::decode(envelope.header()).unwrap();
        let c = &header.context;
        assert_eq!(c.space, server.space);
        assert_eq!(c.page, PAGE);
        assert_eq!(c.epoch, "1");
        assert_eq!(c.kind, "update");
        assert_eq!(c.namespace, "content");
        assert_eq!(broadcast["seq"], c.stream_seq);
        assert_eq!(broadcast["streamId"], c.author_device);
        if broadcast["envelope"].is_object() {
            assert_eq!(broadcast["envelope"]["objectId"], header.object_id);
        }
        let seq = values::decimal(&c.stream_seq, false).unwrap();
        if let Some((stream, old, head)) = &previous {
            assert_eq!(&c.author_device, stream);
            assert_eq!(seq, old + 1);
            assert_eq!(&c.prev_hash, head);
        }
        assert_eq!(broadcast["chains"].as_array().unwrap().len(), 1);
        assert_eq!(broadcast["chains"][0]["deviceId"], c.author_device);
        let chain = values::binary(
            broadcast["chains"][0]["chain"].as_str().unwrap(),
            tmt_colab::publication::CHAIN_BYTES,
        )
        .unwrap();
        let chain = tmt_colab_model::certificate::Chain::from_json(&chain).unwrap();
        let cert = chain.certificate().unwrap();
        assert_eq!(cert.device_id, c.author_device);
        tmt_colab_model::crypto::verify_signature(
            cert.signing_key,
            &envelope.signature_input().unwrap(),
            envelope.signature(),
        )
        .unwrap();
        *cursor = Some(
            json!({"streamId":c.author_device,"namespace":c.namespace,"seq":c.stream_seq,"envelopeHash":values::encode_binary(&hash)}),
        );
        previous = Some((c.author_device.clone(), seq, hash));
        entries.push((broadcast, bytes));
    }
    for _ in 0..credits {
        send(
            peer,
            server.frame("ack", json!({"cursors":cursor.iter().collect::<Vec<_>>()})),
        );
    }
    entries
}
/// The notices a combine sent to this peer, one frame per namespace: the identity of a stored
/// checkpoint and nothing else. Each frame is released as a browser does.
fn receive_announced(
    server: &Running,
    peer: &mut WebSocket<UnixStream>,
    namespaces: &[&str],
) -> Vec<Value> {
    let mut frames = Vec::new();
    for namespace in namespaces {
        let frame = receive(peer);
        send(peer, server.frame("ack", json!({"cursors":[]})));
        assert_eq!(frame["type"], "checkpoint", "{frame}");
        assert_eq!(frame["namespace"], *namespace, "{frame}");
        assert!(
            frame.get("envelope").is_none(),
            "a notice has no envelope: {frame}"
        );
        frames.push(frame);
    }
    frames
}

#[test]
fn root_local_attachment_read_is_refused_for_remote_callers_and_never_opens_storage() {
    use tmt_colab::attachments;
    let (server, layout, _key, _peer) = publish_fixture();
    let hash = "b".repeat(64);
    let selector = format!(
        r#"{{"kind":"document-current","attachmentId":"{OTHER}","descriptorHash":"{hash}","contentRevision":"v1:{}"}}"#,
        "a".repeat(64)
    );
    let body = format!(r#"{{"version":1,"page":"{PAGE}","selector":{selector}}}"#);
    let before = fs::read(layout.directory.join("space.db")).unwrap();
    for header in [
        format!("{}\r\n", owner(DEVICE)),
        "tmt-device-event: 1\r\n".into(),
    ] {
        let denied = server.event(attachments::ipc::PATH, &header, &body);
        assert!(
            denied.contains("403") && denied.contains("COLAB_DENIED"),
            "{denied}"
        );
    }
    let wrong_method = server.request_with_timeout(
        &format!("GET {} HTTP/1.1\r\n\r\n", attachments::ipc::PATH),
        support::DECODER_DEADLINE,
    );
    assert!(
        wrong_method.contains("COLAB_INPUT_INVALID"),
        "{wrong_method}"
    );
    for malformed in [
        "{}".to_owned(),
        body.replace(r#""version":1"#, r#""version":1,"agent":"x""#),
        body.replace(&hash, "short"),
    ] {
        let refused = server.event(attachments::ipc::PATH, "", &malformed);
        assert!(
            refused.contains("400") && refused.contains("COLAB_INPUT_INVALID"),
            "{refused}"
        );
    }
    // A well-formed request on a serve with no established object channel is unavailable: the
    // route neither opens a backend nor falls back to anything else.
    let unavailable = server.event(attachments::ipc::PATH, "", &body);
    assert!(
        unavailable.contains("503") && unavailable.contains("COLAB_UNAVAILABLE"),
        "{unavailable}"
    );
    let selector =
        tmt_colab_model::attachment::AttachmentSelector::from_json(selector.as_bytes()).unwrap();
    let error = attachments::ipc::read(&layout, PAGE, &selector)
        .err()
        .expect("remote callers are refused");
    assert_eq!(
        error
            .downcast_ref::<tmt_colab::page::ipc::WriteError>()
            .map(|failure| failure.code()),
        Some("COLAB_UNAVAILABLE")
    );
    assert_eq!(fs::read(layout.directory.join("space.db")).unwrap(), before);
}
/// Remote's one startup activation of Colab's object channel failed (`setup`, #6308), so the
/// serve has no channel. A CLI attachment read (`attachment read`, `design show`) is refused
/// with a message about attachments that says how to recover, never one naming a page write
/// (#6307).
#[test]
fn a_cli_attachment_read_without_an_object_channel_names_attachments_not_a_write() {
    use tmt_colab::attachments;
    // The serve must stay up while the CLI reads through its socket.
    let (_server, layout, _key, _peer) = publish_fixture();
    let selector = format!(
        r#"{{"kind":"document-current","attachmentId":"{OTHER}","descriptorHash":"{}","contentRevision":"v1:{}"}}"#,
        "b".repeat(64),
        "a".repeat(64)
    );
    let selector =
        tmt_colab_model::attachment::AttachmentSelector::from_json(selector.as_bytes()).unwrap();
    let error = attachments::ipc::read(&layout, PAGE, &selector)
        .err()
        .expect("a serve without an object channel cannot read an attachment");
    let failure = error
        .downcast_ref::<tmt_colab::page::ipc::WriteError>()
        .expect("the serve's typed refusal");
    assert_eq!(failure.code(), "COLAB_UNAVAILABLE");
    assert_eq!(
        failure.to_string(),
        "Colab attachments are unavailable until a Colab page is opened in the browser or Remote restarts."
    );
}
#[test]
fn root_local_attach_routes_are_refused_for_remote_callers_and_stage_nothing() {
    use tmt_colab::attachments::attach_ipc;
    let (server, layout, _key, _peer) = publish_fixture();
    let slots = layout.directory.join("attach-slots");
    let stage = format!(r#"{{"version":1,"page":"{PAGE}","filename":"notes.txt"}}"#);
    let attach = format!(
        r#"{{"version":1,"page":"{PAGE}","slot":"{}","sha256":"{}"}}"#,
        "a".repeat(32),
        "b".repeat(64)
    );
    let pending = r#"{"version":1}"#.to_owned();
    let cancel = format!(r#"{{"version":1,"slot":"{}"}}"#, "a".repeat(32));
    let before = fs::read(layout.directory.join("space.db")).unwrap();
    for (path, body) in [
        (attach_ipc::STAGE_PATH, &stage),
        (attach_ipc::ATTACH_PATH, &attach),
        (attach_ipc::PENDING_PATH, &pending),
        (attach_ipc::CANCEL_PATH, &cancel),
    ] {
        // A Remote caller or a browser event never reaches either route.
        for header in [
            format!("{}\r\n", owner(DEVICE)),
            "tmt-device-event: 1\r\n".into(),
        ] {
            let denied = server.event(path, &header, body);
            assert!(
                denied.contains("403") && denied.contains("COLAB_DENIED"),
                "{path}: {denied}"
            );
        }
        let wrong_method = server.request_with_timeout(
            &format!("GET {path} HTTP/1.1\r\n\r\n"),
            support::DECODER_DEADLINE,
        );
        assert!(
            wrong_method.contains("COLAB_INPUT_INVALID"),
            "{wrong_method}"
        );
        // Each malformed part is refused on its own.
        for malformed in [
            "{}".to_owned(),
            body.replace(r#""version":1"#, r#""version":1,"path":"/etc""#),
            r#"{"version":"not-a-version"}"#.to_owned(),
        ]
        .into_iter()
        .chain(
            body.contains(PAGE)
                .then(|| body.replace(PAGE, "not-a-page")),
        ) {
            let refused = server.event(path, "", &malformed);
            assert!(
                refused.contains("400") && refused.contains("COLAB_INPUT_INVALID"),
                "{path}: {refused}"
            );
        }
    }
    for malformed in [
        stage.replace("notes.txt", ""),
        stage.replace(r#""version":1"#, r#""version":1,"mediaType":"text/plain""#),
    ] {
        let refused = server.event(attach_ipc::STAGE_PATH, "", &malformed);
        assert!(
            refused.contains("400") && refused.contains("COLAB_INPUT_INVALID"),
            "{refused}"
        );
    }
    let short = attach.replace(&"b".repeat(64), "short");
    assert!(
        server
            .event(attach_ipc::ATTACH_PATH, "", &short)
            .contains("COLAB_INPUT_INVALID")
    );
    // Every refusal above stages nothing.
    assert_eq!(fs::read_dir(&slots).unwrap().count(), 0);
    // A valid stage opens one private slot named by a random ID, and answers where to stream.
    let staged = attach_ipc::stage(&layout, PAGE, "notes.txt").unwrap();
    assert_eq!(staged.slot.len(), 32);
    let directory = slots.join(&staged.slot);
    assert_eq!(staged.path, directory.join("source").to_string_lossy());
    assert_eq!(
        fs::metadata(&directory).unwrap().permissions().mode() & 0o777,
        0o700
    );
    assert_eq!(fs::read_dir(&slots).unwrap().count(), 1);
    // No object channel is established here, so an attach is unavailable and keeps its slot; a
    // slot that does not exist, or belongs to another page, is missing.
    let code = |error: Box<dyn std::error::Error + Send + Sync>| {
        error
            .downcast_ref::<tmt_colab::page::ipc::WriteError>()
            .map(|failure| failure.code())
    };
    assert_eq!(
        code(attach_ipc::attach(&layout, PAGE, &staged.slot, Some([7; 32])).unwrap_err()),
        Some("COLAB_UNAVAILABLE")
    );
    assert_eq!(
        code(attach_ipc::attach(&layout, PAGE, &"c".repeat(32), Some([7; 32])).unwrap_err()),
        Some("COLAB_STATE_MISSING")
    );
    assert_eq!(fs::read_dir(&slots).unwrap().count(), 1);
    let limit = tmt_colab::attachments::slots::MAX_SLOTS;
    for _ in 1..limit {
        attach_ipc::stage(&layout, PAGE, "notes.txt").unwrap();
    }
    let pending = attach_ipc::pending(&layout).unwrap();
    assert_eq!(pending.counts.limit, limit);
    assert_eq!(pending.counts.unsealed, limit);
    assert_eq!(pending.slots.len(), limit);
    let error = attach_ipc::stage(&layout, PAGE, "notes.txt").unwrap_err();
    let error = error
        .downcast_ref::<tmt_colab::page::ipc::WriteError>()
        .unwrap();
    assert_eq!(error.code(), "COLAB_ATTACHMENT_SLOTS_FULL");
    assert_eq!(error.attachment_slots(), Some(&pending.counts));
    assert_eq!(
        attach_ipc::cancel(&layout, &staged.slot).unwrap(),
        attach_ipc::Cancelled::Cancelled
    );
    assert_eq!(
        attach_ipc::cancel(&layout, &staged.slot).unwrap(),
        attach_ipc::Cancelled::Absent
    );
    assert_eq!(
        attach_ipc::pending(&layout).unwrap().counts.unsealed,
        limit - 1
    );
    assert!(!directory.exists());
    attach_ipc::stage(&layout, PAGE, "notes.txt").unwrap();
    assert_eq!(fs::read(layout.directory.join("space.db")).unwrap(), before);
}
#[test]
fn root_local_page_publish_broadcasts_each_entry_in_order_and_replays_without_fanout() {
    use tmt_colab::{
        decoder::Decoder,
        page,
        publication::{LocalWrite, Outcome, Rejection, WriteAction},
    };
    let (server, layout, key, mut peer) = publish_fixture();
    // Two updates, each over one chunk, so ordering and chunk transfer are both observable.
    let source = "source 🐈\r\n".repeat(20_000);
    let frozen = prepare_write(&layout, &key, &source);
    let base = prepare_write(&layout, &key, "stale");
    let entries = frozen.job().manifest.entries.len();
    assert!((2..=4).contains(&entries), "{entries}");
    let author = author_key(&frozen);
    let body = LocalWrite {
        version: 2,
        action: WriteAction::Write,
        signed_job: frozen.job().clone(),
        packet: values::encode_binary(frozen.packet()),
        chain: values::encode_binary(frozen.chain()),
    }
    .to_json(&author)
    .unwrap();
    let body = String::from_utf8(body).unwrap();
    assert!(body.len() > limits::HTTP_BODY_BYTES);
    assert!(body.len() < limits::http_body_bytes(page::ipc::PATH));
    let before = fs::read(layout.directory.join("space.db")).unwrap();
    for header in [
        format!("{}\r\n", owner(DEVICE)),
        "tmt-device-event: 1\r\n".into(),
    ] {
        let denied = server.event(page::ipc::PATH, &header, &body);
        assert!(denied.contains("COLAB_DENIED"));
        assert_eq!(fs::read(layout.directory.join("space.db")).unwrap(), before);
    }
    // A body that names another write version, or a later shape of one, is refused by name
    // before it is read as this build's: another build wrote it, and nothing changes.
    for version in [1, 4] {
        let mut other: Value = serde_json::from_str(&body).unwrap();
        other["version"] = json!(version);
        other["fieldOfALaterBuild"] = json!(true);
        let refused = server.event(page::ipc::PATH, "", &other.to_string());
        assert!(refused.contains("409"), "{refused}");
        assert!(refused.contains("COLAB_SERVER_MISMATCH"), "{refused}");
        assert_eq!(fs::read(layout.directory.join("space.db")).unwrap(), before);
    }
    let published = page::ipc::publish(&layout, &key, &frozen)
        .unwrap()
        .expect("the server answered");
    // The revision rides the reply, read under the lock that excludes every other writer.
    let store = Store::read(&layout).unwrap();
    assert_eq!(
        published.revision.as_deref(),
        Some(page::revision(&store, &key, PAGE).unwrap().as_str())
    );
    store.close().unwrap();
    let record = published.record;
    let Outcome::Committed { count, .. } = &record.outcome else {
        panic!("{:?}", record.outcome)
    };
    assert_eq!(*count, entries);
    // One broadcast per entry, carrying the author's chain; envelopes over a chunk follow as chunks.
    let verified = frozen
        .job()
        .verify_packet(frozen.packet(), &author)
        .unwrap();
    let chunked = verified
        .iter()
        .filter(|entry| entry.bytes.len() > limits::CHUNK_BYTES)
        .map(|entry| entry.bytes.len().div_ceil(limits::CHUNK_BYTES))
        .sum::<usize>();
    assert!(chunked > 0);
    let mut cursor = None;
    let received = receive_batch(&server, &mut peer, entries, &mut cursor);
    for ((broadcast, bytes), entry) in received.iter().zip(&verified) {
        assert_eq!(bytes, &entry.bytes);
        assert_eq!(
            broadcast["chains"][0]["chain"],
            values::encode_binary(frozen.chain())
        );
    }
    let before = fs::read(layout.directory.join("space.db")).unwrap();
    let replay = page::ipc::publish(&layout, &key, &frozen).unwrap().unwrap();
    assert_eq!(replay.record.bytes, record.bytes);
    assert_eq!(fs::read(layout.directory.join("space.db")).unwrap(), before);
    peer.send(Message::Ping(vec![1].into())).unwrap();
    assert!(
        matches!(peer.read().unwrap(), Message::Pong(_)),
        "replay broadcast again"
    );
    // A write prepared on the old base is a terminal refusal that publishes nothing.
    let stale = page::ipc::publish(&layout, &key, &base).unwrap().unwrap();
    assert_eq!(stale.revision, None);
    let stale = stale.record;
    assert!(matches!(
        stale.outcome,
        Outcome::Rejected {
            code: Rejection::StaleBase,
            ..
        }
    ));
    assert_eq!(
        page::publication_receipt(base.job(), &stale)
            .err()
            .unwrap()
            .downcast_ref::<page::Fault>(),
        Some(&page::Fault::StaleBase)
    );
    peer.send(Message::Ping(vec![2].into())).unwrap();
    assert!(
        matches!(peer.read().unwrap(), Message::Pong(_)),
        "a refused write was broadcast"
    );
    let store = Store::read(&layout).unwrap();
    let mut decoder = Decoder::with_config(support::decoder_config(
        env!("CARGO_BIN_EXE_tmt-colab").into(),
    ))
    .unwrap();
    assert_eq!(
        page::read(&store, &key, PAGE, &mut decoder).unwrap().source,
        source
    );
    // An unfinished original operation resolves by status, never by another writer.
    let status = page::publication_status(
        &store,
        &key,
        &frozen.job().key().unwrap(),
        frozen.chain(),
        now(),
    )
    .unwrap();
    assert_eq!(status.bytes, record.bytes);
    drop(store);
    // A failed local request never switches writers; removing the socket refuses without sending.
    drop(peer);
    drop(server);
    assert_eq!(
        page::ipc::publish(&layout, &key, &frozen)
            .err()
            .unwrap()
            .downcast_ref::<page::Fault>(),
        Some(&page::Fault::Unavailable)
    );
}

#[test]
fn root_local_page_publish_carries_an_own_status_job_to_peers_and_later_readers() {
    use tmt_colab::{
        decoder::Decoder,
        discussion::{self, StatusEdit},
        page,
        publication::Outcome,
    };
    const THREAD: &str = "40000000-0000-4000-8000-000000000001";
    let (server, layout, key, mut peer) = publish_fixture();
    let mut decoder = Decoder::with_config(support::decoder_config(
        env!("CARGO_BIN_EXE_tmt-colab").into(),
    ))
    .unwrap();
    // The local writer's stream ID is the one a content job names.
    let stream = prepare_write(&layout, &key, "unused")
        .job()
        .manifest
        .stream_id
        .clone();
    // Seed one anchored thread through the paired browser's own stream, then resolve it locally.
    let thread = json!({"version":1,"kind":"thread","spaceId":key.space_id,"pageId":PAGE,
        "epoch":"1","senderDevice":DEVICE,"revision":"1","deleted":false,
        "deviceName":"Fixture browser","at":now().to_string(),"threadId":THREAD,
        "anchor":{"exact":"x","prefix":"","suffix":""},"resolved":false});
    server.append_browser_discussion(&mut peer, "threads", &format!("{THREAD}:1"), &thread);
    let own_broadcast = |peer: &mut WebSocket<UnixStream>, frozen: &page::FrozenPublication| {
        let frame = receive(peer);
        assert_eq!(frame["type"], "broadcast");
        assert_eq!(frame["streamId"], stream);
        let entry = &frozen
            .job()
            .verify_packet(frozen.packet(), &author_key(frozen))
            .unwrap()[0];
        assert_eq!(frame["seq"], entry.header.context.stream_seq);
        assert_eq!(
            frame["envelopeHash"],
            values::encode_binary(&entry.envelope.hash().unwrap())
        );
        // The broadcast names no namespace: the sealed header the peer authenticates does.
        let sent =
            values::binary(frame["envelope"].as_str().unwrap(), limits::UPDATE_BYTES).unwrap();
        let header =
            object::Header::decode(object::Envelope::from_bytes(&sent).unwrap().header()).unwrap();
        assert_eq!(header.context.namespace, "own");
        entry.envelope.hash().unwrap()
    };
    let store = Store::read(&layout).unwrap();
    let before = discussion::read(&store, &key, PAGE, &mut decoder).unwrap();
    assert!(!before.conversations.threads[0].resolved);
    let (status, action) = discussion::prepare_status(
        &store,
        &key,
        PAGE,
        StatusEdit {
            thread: THREAD,
            resolved: true,
            agent_name: Some("Review agent"),
        },
        &mut decoder,
        now(),
    )
    .unwrap()
    .unwrap();
    store.close().unwrap();
    let published = page::ipc::publish(&layout, &key, &status).unwrap().unwrap();
    let Outcome::Committed {
        count,
        final_position,
        ..
    } = &published.record.outcome
    else {
        panic!("{:?}", published.record.outcome)
    };
    assert_eq!((*count, final_position.seq.as_str()), (1, "1"));
    let hash = own_broadcast(&mut peer, &status);
    // An exact replay answers with the retained bytes and broadcasts nothing.
    let replay = page::ipc::publish(&layout, &key, &status).unwrap().unwrap();
    assert_eq!(replay.record.bytes, published.record.bytes);
    peer.send(Message::Ping(vec![3].into())).unwrap();
    assert!(
        matches!(peer.read().unwrap(), Message::Pong(_)),
        "a replay was broadcast again"
    );
    // A later native reader sees the authenticated resolved state and the agent's label.
    let store = Store::read(&layout).unwrap();
    let after = discussion::read(&store, &key, PAGE, &mut decoder).unwrap();
    let row = &after.conversations.threads[0];
    assert!(row.resolved);
    assert_eq!(row.status.as_ref().unwrap().reference.id, action.action_id);
    assert_eq!(
        row.status.as_ref().unwrap().action.agent_name.as_deref(),
        Some("Review agent")
    );
    assert_eq!(
        page::publication_receipt(status.job(), &published.record)
            .unwrap()
            .publication
            .unwrap()
            .envelope_hash,
        values::encode_binary(&hash)
    );
    store.close().unwrap();
    // A second browser peer that joins afterwards catches up with the status envelope.
    let mut reader = server.peer(OTHER);
    let pages = hello(&server, &mut reader, OTHER);
    assert!(
        pages
            .iter()
            .flat_map(|p| p["streams"].as_array().unwrap())
            .flat_map(|s| s["tail"].as_array().unwrap())
            .any(|t| t["envelopeHash"] == values::encode_binary(&hash)),
        "{pages:?}"
    );
}

fn checkpoint_rows(server: &Running) -> i64 {
    server
        .oracle()
        .query_row("SELECT count(*) FROM checkpoints", [], |r| r.get(0))
        .unwrap()
}
/// A write whose own tail passes the combine trigger (1 MiB of updates).
fn combinable_source() -> String {
    "wide 🐈\r\n".repeat(150_000)
}

#[test]
fn a_publish_combines_before_it_replies() {
    use tmt_colab::{page, publication::Outcome};
    let (server, layout, key, _peer) = publish_fixture();
    let frozen = prepare_write(&layout, &key, &combinable_source());
    let published = page::ipc::publish(&layout, &key, &frozen).unwrap().unwrap();
    assert!(matches!(
        published.record.outcome,
        Outcome::Committed { .. }
    ));
    assert!(
        checkpoint_rows(&server) > 0,
        "the control combine did not run"
    );
}

#[test]
fn a_publish_that_starts_after_its_combine_window_commits_but_never_combines() {
    use tmt_colab::{page, publication::Outcome};
    let (server, layout, key, _peer) = publish_fixture();
    let frozen = prepare_write(&layout, &key, &combinable_source());
    // The serve is busy past the combine window after it has read the request.
    let registration = Arc::clone(&server.registration);
    let hold = limits::PUBLISH_COMBINE + Duration::from_millis(500);
    let (held, wait) = std::sync::mpsc::channel();
    let holder = std::thread::spawn(move || {
        let _guard = registration.lock().unwrap();
        held.send(()).unwrap();
        std::thread::sleep(hold);
    });
    wait.recv().unwrap();
    let published = page::ipc::publish(&layout, &key, &frozen).unwrap().unwrap();
    holder.join().unwrap();
    assert!(matches!(
        published.record.outcome,
        Outcome::Committed { .. }
    ));
    assert_eq!(
        checkpoint_rows(&server),
        0,
        "a combine published after its window"
    );
    // The reply still names the revision of the page it reports, and the page stays put.
    let store = Store::read(&layout).unwrap();
    assert_eq!(
        published.revision.as_deref(),
        Some(page::revision(&store, &key, PAGE).unwrap().as_str())
    );
    store.close().unwrap();
    std::thread::sleep(Duration::from_secs(3));
    assert_eq!(checkpoint_rows(&server), 0, "a late combine published");
}

#[test]
fn a_batch_wider_than_the_send_queue_delivers_in_order_without_replacing_the_live_peer() {
    use tmt_colab::{decoder::Decoder, page, publication::Outcome};
    let (server, layout, key, mut peer) = publish_fixture();
    let initial = prepare_write(&layout, &key, "<h1>Before batch</h1>");
    assert_eq!(initial.job().manifest.entries.len(), 1);
    page::ipc::publish(&layout, &key, &initial)
        .unwrap()
        .unwrap();
    let mut cursor = None;
    receive_batch(&server, &mut peer, 1, &mut cursor);
    assert_eq!(cursor.as_ref().unwrap()["seq"], "1");
    let source = distinct(1_572_864, "1998-cli");
    let frozen = prepare_write(&layout, &key, &source);
    let entries = frozen.job().manifest.entries.len();
    // The old per-entry queue overflowed before this healthy peer could drain it.
    assert!(entries * 2 > limits::SEND_QUEUE_FRAMES, "{entries}");
    let record = page::ipc::publish(&layout, &key, &frozen)
        .unwrap()
        .unwrap()
        .record;
    assert!(matches!(record.outcome, Outcome::Committed { .. }));
    assert_eq!(entries, 8, "seq1 then eight updates checkpoints at9");
    assert_eq!(
        server
            .oracle()
            .query_row(
                "SELECT max(seq) FROM checkpoints WHERE page=?",
                [PAGE],
                |r| r.get::<_, String>(0)
            )
            .unwrap(),
        "00000000000000000009"
    );
    assert_eq!(
        server
            .oracle()
            .query_row(
                "SELECT count(*) FROM receipts WHERE page=? AND seq=? AND payload IS NOT NULL",
                [PAGE, "00000000000000000001"],
                |r| r.get::<_, i64>(0)
            )
            .unwrap(),
        0
    );
    let received = receive_batch(&server, &mut peer, entries, &mut cursor);
    let verified = frozen
        .job()
        .verify_packet(frozen.packet(), &author_key(&frozen))
        .unwrap();
    for ((broadcast, bytes), entry) in received.iter().zip(&verified) {
        assert_eq!(bytes, &entry.bytes);
        assert_eq!(
            broadcast["chains"][0]["chain"],
            values::encode_binary(frozen.chain())
        );
    }
    // The combine that stored the checkpoint at 9 is announced after the batch.
    receive_announced(&server, &mut peer, &["content"]);
    peer.send(Message::Ping(vec![9].into())).unwrap();
    assert!(
        matches!(peer.read().unwrap(), Message::Pong(_)),
        "the original socket did not survive"
    );
    let store = Store::read(&layout).unwrap();
    let mut decoder = Decoder::with_config(support::decoder_config(
        env!("CARGO_BIN_EXE_tmt-colab").into(),
    ))
    .unwrap();
    assert_eq!(
        page::read(&store, &key, PAGE, &mut decoder).unwrap().source,
        source
    );
}

impl Running {
    fn publish(&self) {
        use tmt_colab::{
            store::owner::Mutation,
            transitions::{Engine, OwnerAction, OwnerRequest, Publication, ShareMode},
        };
        let layout = Layout::open(&self.root).unwrap();
        let key = Keyring::read(&layout).unwrap();
        let mut store = Store::open(&layout).unwrap();
        let head = store
            .owner_head(&self.space, &key.owner_public())
            .unwrap()
            .unwrap();
        store
            .owner_transaction(
                &self.space,
                &key.owner_public(),
                Mutation {
                    operation_id: "40000000-0000-4000-8000-000000000001",
                    expected_revision: head.revision,
                    digest: [1; 32],
                },
                |tx| {
                    tx.put_epoch_secret(PAGE, 1, &[8; 32])?;
                    tx.append_statement(&key.sign_statement(
                        tx.head(),
                        "retention.set",
                        &serde_json::to_vec(&json!({"pageId":PAGE,"days":null}))?,
                    )?)?;
                    Ok(Vec::new())
                },
            )
            .unwrap();
        Engine::with_decoder_config(support::decoder_config(
            env!("CARGO_BIN_EXE_tmt-colab").into(),
        ))
        .unwrap()
        .apply(
            &mut store,
            &key,
            OwnerRequest {
                operation_id: "40000000-0000-4000-8000-000000000002",
                expected_revision: head.revision + 1,
                action: OwnerAction::Share {
                    page: PAGE,
                    mode: ShareMode::Public,
                    publication: Publication::Loopback,
                },
                transport_digest: None,
                scope: None,
            },
            now(),
        )
        .unwrap();
    }
    fn reader_session(&self) -> Value {
        let response = self.event(
            tmt_colab::readers::CHALLENGE_PATH,
            "",
            &json!({"kind":"public","space":self.space,"page":PAGE}).to_string(),
        );
        assert!(response.starts_with("HTTP/1.1 200"), "{response}");
        let c: Value = serde_json::from_str(response.split_once("\r\n\r\n").unwrap().1).unwrap();
        let response = self.event(
            tmt_colab::readers::SESSION_PATH,
            "",
            &json!({"kind":"public","challengeId":c["challengeId"]}).to_string(),
        );
        assert!(response.starts_with("HTTP/1.1 200"), "{response}");
        serde_json::from_str(response.split_once("\r\n\r\n").unwrap().1).unwrap()
    }
    fn reader_peer(&self, s: &Value) -> WebSocket<UnixStream> {
        let carrier = format!(
            "Sec-WebSocket-Protocol: colab-reader-v1.{}, colab-sync-v2\r\n",
            s["token"].as_str().unwrap()
        );
        let headers = UPGRADE.replace("Sec-WebSocket-Protocol: colab-sync-v2\r\n", &carrier);
        let (socket, head) = self.open_tunnel(&headers);
        assert!(head.starts_with("HTTP/1.1 101"), "{head}");
        assert!(head.contains("Sec-WebSocket-Protocol: colab-sync-v2\r\n"));
        assert!(!head.contains(s["token"].as_str().unwrap()));
        assert!(!head.contains("colab-reader-v1."));
        WebSocket::from_raw_socket(socket, Role::Client, None)
    }
    fn reader_frame(&self, s: &Value, kind: &str, fields: Value) -> Value {
        let mut v = self.frame(kind, fields);
        v["epoch"] = s["epoch"].clone();
        v
    }
    /// The page shared by link with one link of `role`, and a ticket for that link's device.
    fn link_session(&self, role: &str) -> Value {
        use tmt_colab::{
            store::owner::Mutation,
            transitions::{
                Engine, LinkAction, LinkSpec, OwnerAction, OwnerRequest, Publication, ShareMode,
            },
        };
        const LINK: &str = LINK_ID;
        const LINK_DEVICE: &str = "30000000-0000-4000-8000-000000000001";
        const SEED: [u8; 32] = LINK_SEED_BYTES;
        let layout = Layout::open(&self.root).unwrap();
        let key = Keyring::read(&layout).unwrap();
        let mut store = Store::open(&layout).unwrap();
        let head = |store: &Store| {
            store
                .owner_head(&self.space, &key.owner_public())
                .unwrap()
                .unwrap()
        };
        let revision = head(&store).revision;
        store
            .owner_transaction(
                &self.space,
                &key.owner_public(),
                Mutation {
                    operation_id: "40000000-0000-4000-8000-000000000001",
                    expected_revision: revision,
                    digest: [1; 32],
                },
                |tx| {
                    tx.put_epoch_secret(PAGE, 1, &[8; 32])?;
                    tx.append_statement(&key.sign_statement(
                        tx.head(),
                        "retention.set",
                        &serde_json::to_vec(&json!({"pageId":PAGE,"days":null}))?,
                    )?)?;
                    Ok(Vec::new())
                },
            )
            .unwrap();
        let mut engine = Engine::with_decoder_config(support::decoder_config(
            env!("CARGO_BIN_EXE_tmt-colab").into(),
        ))
        .unwrap();
        for (operation, action) in [
            (
                "40000000-0000-4000-8000-000000000002",
                OwnerAction::Share {
                    page: PAGE,
                    mode: ShareMode::Link,
                    publication: Publication::Loopback,
                },
            ),
            (
                "40000000-0000-4000-8000-000000000003",
                OwnerAction::Link(LinkAction::Add(LinkSpec {
                    id: LINK,
                    role,
                    pages: vec![PAGE.into()],
                    seed: &SEED,
                })),
            ),
        ] {
            let expected_revision = head(&store).revision;
            engine
                .apply(
                    &mut store,
                    &key,
                    OwnerRequest {
                        operation_id: operation,
                        expected_revision,
                        action,
                        transport_digest: None,
                        scope: None,
                    },
                    now(),
                )
                .unwrap();
        }
        // The last statement is the `link.add` the device chain must name.
        let issuer = head(&store);
        let link = tmt_colab_model::link::Keys::derive(&SEED, &self.space, LINK).unwrap();
        let device = SigningKey::from_bytes(&[19; 32]);
        let encryption = tmt_colab_model::wrap::RecipientKey::from_seed(&[20; 32])
            .unwrap()
            .public_key();
        let certificate =
            tmt_colab_model::certificate::input(&tmt_colab_model::certificate::Certificate {
                space: &self.space,
                issuer_kind: "link",
                issuer_id: LINK,
                device_id: LINK_DEVICE,
                signing_key: &device.verifying_key().to_bytes(),
                encryption_key: &encryption,
                membership_revision: &head(&store).revision.to_string(),
                issued_at: 0,
                expires_at: 9_007_199_254_740_991,
            })
            .unwrap();
        let chain = serde_json::to_vec(&json!({"version":1,
            "issuerStatement":values::encode_binary(&issuer.hash),
            "deviceCertificate":values::encode_binary(&certificate),
            "issuerSignature":values::encode_binary(&link.certify(
                &tmt_colab_model::certificate::decode(&certificate).unwrap()).unwrap())}))
        .unwrap();
        let mut session = self.link_exchange(&chain, &device);
        session["chain"] = json!(values::encode_binary(&chain));
        session
    }
    /// Another session of the link `session` came from: the same device, chain and keys, as a
    /// second holder of the link opens it.
    fn reopen_link_session(&self, session: &Value) -> Value {
        let chain = values::binary(session["chain"].as_str().unwrap(), 16 * 1024).unwrap();
        let mut again = self.link_exchange(&chain, &SigningKey::from_bytes(&[19; 32]));
        again["chain"] = session["chain"].clone();
        again
    }
    /// A session of the link `session` came from, as the holder of the device the link's seed
    /// derives for `transport`: its chain names the same `link.add` statement the first one does.
    fn derived_link_session(&self, session: &Value, transport: LinkTransport) -> (Value, String) {
        let named = values::binary(session["chain"].as_str().unwrap(), 16 * 1024).unwrap();
        let named: Value = serde_json::from_slice(&named).unwrap();
        let statement: [u8; 32] = values::binary(named["issuerStatement"].as_str().unwrap(), 32)
            .unwrap()
            .try_into()
            .unwrap();
        let certificate =
            values::binary(named["deviceCertificate"].as_str().unwrap(), 1024).unwrap();
        let revision = tmt_colab_model::certificate::decode(&certificate)
            .unwrap()
            .membership_revision
            .to_string();
        let chain = tmt_colab_model::link::device_chain(
            &LINK_SEED_BYTES,
            &self.space,
            LINK_ID,
            &revision,
            &statement,
            transport,
        )
        .unwrap();
        let signer =
            tmt_colab_model::link::device_signer(&LINK_SEED_BYTES, &self.space, LINK_ID, transport)
                .unwrap();
        let device =
            tmt_colab_model::link::device_id(&LINK_SEED_BYTES, &self.space, LINK_ID, transport)
                .unwrap();
        let mut derived = self.link_exchange(&chain, &signer);
        derived["chain"] = json!(values::encode_binary(&chain));
        (derived, device)
    }
    fn link_exchange(&self, chain: &[u8], device: &SigningKey) -> Value {
        let response = self.event(
            tmt_colab::readers::CHALLENGE_PATH,
            "",
            &json!({"kind":"link","space":self.space,"page":PAGE,
                "chain":values::encode_binary(chain)})
            .to_string(),
        );
        assert!(response.starts_with("HTTP/1.1 200"), "{response}");
        let c: Value = serde_json::from_str(response.split_once("\r\n\r\n").unwrap().1).unwrap();
        let input = framing::frame(&[
            b"tmt-colab-reader-session-v1",
            b"1",
            c["challengeId"].as_str().unwrap().as_bytes(),
            &values::binary(c["nonce"].as_str().unwrap(), 32).unwrap(),
            self.space.as_bytes(),
            PAGE.as_bytes(),
            c["epoch"].as_str().unwrap().as_bytes(),
            &values::binary(c["chainDigest"].as_str().unwrap(), 32).unwrap(),
            c["expiresAt"].as_u64().unwrap().to_string().as_bytes(),
        ])
        .unwrap();
        let response = self.event(
            tmt_colab::readers::SESSION_PATH,
            "",
            &json!({"kind":"link","challengeId":c["challengeId"],
                "signature":values::encode_binary(&device.sign(&input).to_bytes())})
            .to_string(),
        );
        assert!(response.starts_with("HTTP/1.1 200"), "{response}");
        serde_json::from_str(response.split_once("\r\n\r\n").unwrap().1).unwrap()
    }
}
#[test]
fn rotated_link_catchup_does_not_receive_prior_owner_chains() {
    let server = Running::start(Tunnels::PRODUCT);
    {
        use yrs::{Doc, Map, ReadTxn, StateVector, Text, Transact};
        let doc = Doc::with_client_id(93);
        doc.get_or_insert_text("html")
            .insert(&mut doc.transact_mut(), 0, "owner-authored source");
        doc.get_or_insert_map("meta").insert(
            &mut doc.transact_mut(),
            "title",
            "link proof fixture",
        );
        let update = doc
            .transact()
            .encode_state_as_update_v1(&StateVector::default());
        let mut owner = server.peer(DEVICE);
        hello(&server, &mut owner, DEVICE);
        let (append, _, _) = server.append_payload(DEVICE, 1, [0; 32], &update);
        send(&mut owner, append);
        assert_eq!(receive(&mut owner)["type"], "receipt");
        assert_eq!(receive(&mut owner)["type"], "broadcast");
    }
    let session = server.link_session("viewer");
    let revision: i64 = server
        .oracle()
        .query_row("SELECT count(*) FROM membership_log", [], |row| row.get(0))
        .unwrap();
    let advance = local_management(
        &server,
        "40000000-0000-4000-8000-000000000099",
        revision.try_into().unwrap(),
        "epoch.advance",
        json!({"pageId":PAGE}),
    );
    management_response(
        &server,
        &server.event(tmt_colab::management::LOCAL_PATH, "", &advance),
        &(revision + 1).to_string(),
    );
    let session = server.reopen_link_session(&session);
    assert_eq!(session["epoch"], "2");
    let capture = |session: &Value| {
        let mut peer = server.reader_peer(session);
        send(
            &mut peer,
            server.reader_frame(
                session,
                "hello",
                json!({"device":session["principal"],"membershipRevision":"0","cursors":[]}),
            ),
        );
        let mut bytes = Vec::new();
        for _ in 0..64 {
            let raw = match peer.read().unwrap() {
                Message::Text(raw) => raw.to_string(),
                other => panic!("expected text catchup, got {other:?}"),
            };
            let frame: Value = serde_json::from_str(&raw).unwrap();
            assert_eq!(frame["type"], "catchup");
            assert!(frame.get("chains").is_none(), "{frame}");
            bytes.push(raw);
            if frame["more"] == false {
                assert!(frame.get("wraps").is_some(), "{frame}");
                return bytes;
            }
        }
        panic!("link catchup did not complete");
    };
    let first = capture(&session);
    let next_session = server.reopen_link_session(&session);
    assert_eq!(first, capture(&next_session));
}

#[test]
fn mounted_public_readers_catch_up_and_cannot_publish_or_claim_owner_context_twice() {
    for _ in 0..2 {
        let server = Running::start(Tunnels::PRODUCT);
        server.publish();
        let s = server.reader_session();
        let mut peer = server.reader_peer(&s);
        send(
            &mut peer,
            server.reader_frame(
                &s,
                "hello",
                json!({"device":s["principal"],"membershipRevision":"0","cursors":[]}),
            ),
        );
        let first = receive(&mut peer);
        assert_eq!(first["type"], "catchup");
        assert_eq!(first["membershipHead"]["ownerKey"], s["ownerKey"]);
        send(
            &mut peer,
            server.reader_frame(&s, "ack", json!({"cursors":[]})),
        );
        let wraps = receive(&mut peer);
        assert_eq!(wraps["wraps"], json!([]));
        assert_eq!(wraps["more"], false);
        let count = server
            .oracle()
            .query_row("SELECT count(*) FROM receipts", [], |r| r.get::<_, i64>(0))
            .unwrap();
        for (kind, fields) in [
            (
                "awareness",
                json!({"device":s["principal"],"data":values::encode_binary(b"presence")}),
            ),
            (
                "append",
                json!({"streamId":s["principal"],"seq":"1","envelopeHash":values::encode_binary(&[0;32]),"envelope":{"objectId":"00".repeat(32)}}),
            ),
            (
                "chunk",
                json!({"objectId":"00".repeat(32),"envelopeHash":values::encode_binary(&[0;32]),"index":0,"count":1,"bytes":values::encode_binary(b"x")}),
            ),
        ] {
            let s = server.reader_session();
            let mut p = server.reader_peer(&s);
            send(
                &mut p,
                server.reader_frame(&s, "subscribe", json!({"cursors":[]})),
            );
            send(&mut p, server.reader_frame(&s, kind, fields));
            let denial = receive(&mut p);
            assert_eq!(denial["code"], "DENIED", "{denial}");
        }
        assert_eq!(
            server
                .oracle()
                .query_row("SELECT count(*) FROM receipts", [], |r| r.get::<_, i64>(0))
                .unwrap(),
            count
        );
        let revision = server
            .oracle()
            .query_row("SELECT count(*) FROM membership_log", [], |r| {
                r.get::<_, i64>(0)
            })
            .unwrap();
        let management = management_body(
            &server,
            "40000000-0000-4000-8000-000000000003",
            revision as u64,
            "page.archive",
            json!({"pageId":PAGE}),
            DEVICE,
            now(),
        );
        let denial = server.event(
            tmt_colab::management::PATH,
            &format!(
                "Sec-WebSocket-Protocol: colab-reader-v1.{}\r\n",
                s["token"].as_str().unwrap()
            ),
            &management,
        );
        assert!(
            denial.starts_with("HTTP/1.1 403") && denial.ends_with("DENIED"),
            "{denial}"
        );
        assert_eq!(
            server
                .oracle()
                .query_row("SELECT count(*) FROM membership_log", [], |r| r
                    .get::<_, i64>(0))
                .unwrap(),
            revision
        );
        for path in ["/api/session", "/api/pages"] {
            assert!(
                server
                    .request(&Running::get(path, ""))
                    .starts_with("HTTP/1.1 403")
            );
        }
        assert!(
            server
                .event(
                    tmt_colab::registration::PATH,
                    "",
                    &registration_body(DEVICE)
                        .into_iter()
                        .map(char::from)
                        .collect::<String>()
                )
                .starts_with("HTTP/1.1 403")
        );
        let wrong = UPGRADE.replace(
            "colab-sync-v2",
            "colab-sync-v2, colab-reader-v1.AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
        );
        assert!(server.open_tunnel(&wrong).1.starts_with("HTTP/1.1 403"));
        let replay = UPGRADE.replace(
            "colab-sync-v2",
            &format!(
                "colab-sync-v2, colab-reader-v1.{}",
                s["token"].as_str().unwrap()
            ),
        );
        assert!(server.open_tunnel(&replay).1.starts_with("HTTP/1.1 403"));
    }
}

#[test]
fn archived_owner_pages_remain_readable_but_deny_all_publication() {
    let server = Running::start(Tunnels::PRODUCT);
    let mut peer = server.peer(DEVICE);
    hello(&server, &mut peer, DEVICE);
    let awareness = server.frame(
        "awareness",
        json!({"device":DEVICE,"data":values::encode_binary(b"presence")}),
    );
    send(&mut peer, awareness.clone());
    assert_eq!(receive(&mut peer)["type"], "awareness");
    let layout = Layout::open(&server.root).unwrap();
    let key = Keyring::read(&layout).unwrap();
    let mut store = Store::open(&layout).unwrap();
    store
        .owner_transaction(
            &server.space,
            &key.owner_public(),
            tmt_colab::store::owner::Mutation {
                operation_id: OTHER,
                digest: [23; 32],
                expected_revision: 1,
            },
            |tx| {
                tx.append_statement(&key.sign_statement(
                    tx.head(),
                    "page.archive",
                    &serde_json::to_vec(&json!({"pageId":PAGE}))?,
                )?)?;
                Ok(Vec::new())
            },
        )
        .unwrap();
    // Archive preserves owner catchup, but freezes presence and uploads too.
    let mut reader = server.peer(DEVICE);
    let catchup = hello(&server, &mut reader, DEVICE);
    assert_eq!(catchup[0]["membershipHead"]["revision"], "2");
    for frame in [
        awareness,
        server.frame("append", json!({"streamId":DEVICE,"seq":"1","envelopeHash":values::encode_binary(&[0;32]),"envelope":{"objectId":"00".repeat(32)}})),
        server.frame("chunk", json!({"objectId":"00".repeat(32),"envelopeHash":values::encode_binary(&[0;32]),"index":0,"count":1,"bytes":values::encode_binary(b"x")})),
    ] {
        send(&mut peer, frame);
        assert_eq!(receive(&mut peer)["code"], "DENIED");
    }
    assert_eq!(
        server
            .oracle()
            .query_row("SELECT count(*) FROM receipts", [], |r| r.get::<_, i64>(0))
            .unwrap(),
        0
    );
}

// ---- Browser Save over the owner-authenticated sync socket (#2032) ----

fn sha(bytes: &[u8]) -> String {
    values::encode_binary(&tmt_colab_model::crypto::digest(bytes))
}
/// A source no compressor can shrink, so a size really is that size on the wire.
fn distinct(bytes: usize, seed: &str) -> String {
    let mut out = String::new();
    let mut counter = 0u64;
    while out.len() < bytes {
        out.push_str(&sha(format!("{seed}:{counter}").as_bytes()).replace(['-', '_'], "a"));
        counter += 1;
    }
    out.truncate(bytes);
    out
}
impl Running {
    /// The frames of one save: inline when it fits one frame, else a reference and its chunks.
    fn save_frames(&self, operation: &str, base: &str, source: &str) -> Vec<Value> {
        let bytes = source.as_bytes();
        let hash = sha(bytes);
        let fields = |source: Value| {
            json!({"operationId":operation,"baseSha256":sha(base.as_bytes()),
                "sourceSha256":hash,"source":source})
        };
        if bytes.len() <= limits::CHUNK_BYTES {
            return vec![self.frame("save", fields(json!(values::encode_binary(bytes))))];
        }
        let object = hash_hex(bytes);
        let count = bytes.len().div_ceil(limits::CHUNK_BYTES);
        let mut frames = vec![self.frame("save", fields(json!({"objectId":object})))];
        for (index, chunk) in bytes.chunks(limits::CHUNK_BYTES).enumerate() {
            frames.push(self.frame(
                "chunk",
                json!({"objectId":object,"envelopeHash":hash,"index":index,"count":count,
                    "bytes":values::encode_binary(chunk)}),
            ));
        }
        frames
    }
    fn save(
        &self,
        peer: &mut WebSocket<UnixStream>,
        operation: &str,
        base: &str,
        source: &str,
    ) -> (Value, Vec<Value>) {
        for frame in self.save_frames(operation, base, source) {
            send(peer, frame);
        }
        receive_until(peer, "saveresult")
    }
}
fn hash_hex(bytes: &[u8]) -> String {
    tmt_colab_model::crypto::digest(bytes)
        .iter()
        .map(|b| format!("{b:02x}"))
        .collect()
}
/// The first frame of `kind`, and every other frame that came before it.
fn receive_until(peer: &mut WebSocket<UnixStream>, kind: &str) -> (Value, Vec<Value>) {
    let mut others = Vec::new();
    loop {
        let frame = receive(peer);
        if frame["type"] == kind {
            return (frame, others);
        }
        others.push(frame);
    }
}
fn native_source(layout: &tmt_colab::keyring::Layout, key: &Keyring) -> String {
    let store = Store::read(layout).unwrap();
    let mut decoder = tmt_colab::decoder::Decoder::with_config(support::decoder_config(
        env!("CARGO_BIN_EXE_tmt-colab").into(),
    ))
    .unwrap();
    let source = tmt_colab::page::read(&store, key, PAGE, &mut decoder)
        .unwrap()
        .source;
    store.close().unwrap();
    source
}
const SAVE_ONE: &str = "50000000-0000-4000-8000-000000000001";
const SAVE_TWO: &str = "50000000-0000-4000-8000-000000000002";
const SAVE_THREE: &str = "50000000-0000-4000-8000-000000000003";

#[test]
fn a_browser_save_commits_as_the_root_local_writer_fans_out_replays_and_answers_status() {
    let (server, layout, key, mut first) = publish_fixture();
    let mut second = server.peer(OTHER);
    hello(&server, &mut second, OTHER);
    let source = "<p>Saved by the browser 🐈</p>";
    let (result, before) = server.save(&mut first, SAVE_ONE, "", source);
    assert!(before.is_empty(), "{before:?}");
    assert_eq!(result["state"], "committed", "{result}");
    assert_eq!(result["operationId"], SAVE_ONE);
    let revision = result["revision"].as_str().unwrap().to_owned();
    // Every subscriber gets the broadcast; its author is the root-local writer, not a browser.
    let broadcast = receive(&mut second);
    assert_eq!(broadcast["type"], "broadcast");
    // The author is the root-local writer's stream, never one of the browser devices.
    let author = broadcast["streamId"].as_str().unwrap();
    assert!(author != DEVICE && author != OTHER, "{broadcast}");
    assert_eq!(
        broadcast["chains"][0]["deviceId"].as_str(),
        Some(author),
        "{broadcast}"
    );
    assert_eq!(receive(&mut first)["type"], "broadcast");
    assert_eq!(native_source(&layout, &key), source);
    let store = Store::read(&layout).unwrap();
    assert_eq!(
        tmt_colab::page::revision(&store, &key, PAGE).unwrap(),
        revision
    );
    store.close().unwrap();
    // The same source again is a no-op under a fresh operation ID: nothing is published.
    let (again, _) = server.save(&mut first, SAVE_TWO, source, source);
    assert_eq!(again["state"], "unchanged", "{again}");
    // An operation ID that already committed refuses different bytes, with no state change.
    let (reused, _) = server.save(&mut first, SAVE_ONE, source, "<p>Another source</p>");
    assert_eq!(reused["state"], "rejected", "{reused}");
    assert_eq!(reused["code"], "COLAB_OPERATION_CONFLICT", "{reused}");
    assert_eq!(native_source(&layout, &key), source);
    // A lost reply is resolved by one status request on the original operation.
    for (operation, state) in [(SAVE_ONE, "committed"), (SAVE_THREE, "absent")] {
        send(
            &mut first,
            server.frame("savestatus", json!({"operationId":operation})),
        );
        let (status, _) = receive_until(&mut first, "saveresult");
        assert_eq!(status["state"], state, "{status}");
        assert_eq!(status["operationId"], operation);
        if state == "committed" {
            assert_eq!(status["revision"], revision.as_str());
        }
    }
    // Exactly one commit's broadcast reached the other tab.
    second.send(Message::Ping(vec![1].into())).unwrap();
    assert!(matches!(second.read().unwrap(), Message::Pong(_)));
}

/// A browser save moves the page's content revision in the owner list, as well as its revision
/// (#6179): a follower reads the page again. A membership change moves only the revision
/// (`a_held_page_list_answers_when_a_page_changes_and_refuses_past_its_cap`).
#[test]
fn a_save_moves_the_listed_content_revision() {
    let (server, _layout, _key, mut first) = publish_fixture();
    let header = format!("{}\r\n", owner(DEVICE));
    let listed = || -> (String, String) {
        let raw = server.request(&Running::get("/api/pages", &header));
        assert!(raw.starts_with("HTTP/1.1 200"), "{raw}");
        let list: Value = serde_json::from_str(raw.split_once("\r\n\r\n").unwrap().1).unwrap();
        let row = list["pages"]
            .as_array()
            .unwrap()
            .iter()
            .find(|row| row["pageId"] == PAGE)
            .unwrap()
            .clone();
        (
            row["revision"].as_str().unwrap().to_owned(),
            row["contentRevision"].as_str().unwrap().to_owned(),
        )
    };
    let (revision, content) = listed();
    let (result, _) = server.save(&mut first, SAVE_ONE, "", "<p>Saved for #6179</p>");
    assert_eq!(result["state"], "committed", "{result}");
    let (saved, moved) = listed();
    assert_ne!(saved, revision);
    assert_ne!(moved, content);
    // Reading again with no write names the same content revision.
    assert_eq!(listed().1, moved);
}

fn saved_count(server: &Running, operation: &str) -> usize {
    let bytes: Vec<u8> = server
        .oracle()
        .query_row(
            "SELECT outcome FROM owner_operations WHERE id=? AND publication_kind='content'",
            [operation],
            |row| row.get(0),
        )
        .unwrap();
    let outcome: tmt_colab::publication::Outcome = serde_json::from_slice(&bytes).unwrap();
    let tmt_colab::publication::Outcome::Committed { count, .. } = outcome else {
        panic!("{outcome:?}")
    };
    count
}

#[test]
fn a_one_and_a_half_mib_browser_save_uploads_in_chunks_and_every_peer_follows() {
    let (server, layout, key, mut first) = publish_fixture();
    let mut second = server.peer(OTHER);
    hello(&server, &mut second, OTHER);
    // A large preparation in a debug build outlasts the fixture's three-second read timeout.
    for peer in [&first, &second] {
        peer.get_ref()
            .set_read_timeout(Some(Duration::from_secs(60)))
            .unwrap();
    }
    let mut first_cursor = None;
    let mut second_cursor = None;
    let source = distinct(1_572_864, "a");
    let started = std::time::Instant::now();
    let (result, before) = server.save(&mut first, SAVE_ONE, "", &source);
    assert!(before.is_empty(), "{before:?}");
    send(&mut first, server.frame("ack", json!({"cursors":[]})));
    println!("1.5 MiB browser save took {:?}", started.elapsed());
    assert_eq!(result["state"], "committed", "{result}");
    assert_eq!(result["operationId"], SAVE_ONE);
    let entries = saved_count(&server, SAVE_ONE);
    assert!(entries * 2 > limits::SEND_QUEUE_FRAMES);
    // Both healthy peers drain concurrently; leaving one unread during the other's
    // deliberate credit probes would exercise the separate stalled-write deadline.
    std::thread::scope(|scope| {
        let other = scope.spawn(|| {
            let batch = receive_batch(&server, &mut second, entries, &mut second_cursor);
            receive_announced(&server, &mut second, &["content"]);
            batch
        });
        let delivered = receive_batch(&server, &mut first, entries, &mut first_cursor);
        receive_announced(&server, &mut first, &["content"]);
        assert_eq!(other.join().unwrap(), delivered);
    });
    assert!(native_source(&layout, &key) == source);
    // The same two live sockets follow a second wide replacement, not a quiet replacement socket.
    let next = distinct(1_572_864, "b");
    let (result, before) = server.save(&mut first, SAVE_TWO, &source, &next);
    assert!(before.is_empty(), "{before:?}");
    assert_eq!(result["state"], "committed", "{result}");
    send(&mut first, server.frame("ack", json!({"cursors":[]})));
    let entries = saved_count(&server, SAVE_TWO);
    // Both healthy peers drain concurrently; leaving one unread during the other's
    // deliberate credit probes would exercise the separate stalled-write deadline.
    std::thread::scope(|scope| {
        let other = scope.spawn(|| {
            let batch = receive_batch(&server, &mut second, entries, &mut second_cursor);
            receive_announced(&server, &mut second, &["content"]);
            batch
        });
        let delivered = receive_batch(&server, &mut first, entries, &mut first_cursor);
        receive_announced(&server, &mut first, &["content"]);
        assert_eq!(other.join().unwrap(), delivered);
    });
    assert!(native_source(&layout, &key) == next);
    for peer in [&mut first, &mut second] {
        peer.send(Message::Ping(vec![1].into())).unwrap();
        assert!(
            matches!(peer.read().unwrap(), Message::Pong(_)),
            "the original socket did not survive"
        );
    }
}

#[test]
fn a_save_that_breaks_the_upload_rules_is_refused_and_leaves_the_page_alone() {
    let (server, layout, key, mut peer) = publish_fixture();
    let big = distinct(100_000, "c");
    let frames = server.save_frames(SAVE_ONE, "", &big);
    assert!(frames.len() > 2);
    // A second upload while one assembles is a protocol error that drops the first.
    send(&mut peer, frames[0].clone());
    send(&mut peer, frames[0].clone());
    assert_eq!(receive(&mut peer)["type"], "error");
    // Chunks out of order, a wrong digest and an over-long count are refused the same way.
    let mut skipped = frames.clone();
    skipped.remove(1);
    for broken in [skipped, {
        let mut frames = frames.clone();
        frames[1]["envelopeHash"] = json!(sha(b"something else"));
        frames
    }] {
        for frame in broken {
            send(&mut peer, frame);
        }
        assert_eq!(receive_until(&mut peer, "error").0["type"], "error");
    }
    let mut counted = frames.clone();
    counted[1]["count"] = json!(limits::SAVE_CHUNKS + 1);
    for frame in counted.iter().take(2) {
        send(&mut peer, frame.clone());
    }
    assert_eq!(receive_until(&mut peer, "error").0["type"], "error");
    // A source whose bytes do not match the digest bound to it never commits.
    let mut lying = server.save_frames(SAVE_TWO, "", "<p>small</p>");
    lying[0]["sourceSha256"] = json!(sha(b"another"));
    send(&mut peer, lying.remove(0));
    assert_eq!(receive_until(&mut peer, "error").0["type"], "error");
    assert_eq!(native_source(&layout, &key), "");
    // A status request while an upload assembles is refused too.
    send(&mut peer, frames[0].clone());
    send(
        &mut peer,
        server.frame("savestatus", json!({"operationId":SAVE_THREE})),
    );
    assert_eq!(receive_until(&mut peer, "error").0["type"], "error");
}

#[test]
fn a_save_with_a_typed_attachment_change_is_checked_against_its_source_and_the_page() {
    let oracle: Value = serde_json::from_str(include_str!(
        "../../../contracts/vectors/attachment-change-v1.json"
    ))
    .unwrap();
    let source = oracle["source"].as_str().unwrap();
    // Bound to another source, free-form beyond `set`/`remove`, or not an ID at all: the frame
    // is a protocol violation (an error or a closed socket) and nothing commits.
    for broken in [
        json!({"set":[oracle["descriptors"]["foreignDigest"]]}),
        json!({"set":[],"remove":[],"meta":{"title":"x"}}),
        json!({"remove":["not-an-id"]}),
    ] {
        let (server, layout, key, mut peer) = publish_fixture();
        let mut frames = server.save_frames(SAVE_ONE, "", source);
        frames[0]["attachments"] = broken;
        for frame in frames {
            send(&mut peer, frame);
        }
        loop {
            let message = peer.read().unwrap();
            if message.is_close()
                || message
                    .to_text()
                    .is_ok_and(|text| text.contains("\"type\":\"error\""))
            {
                break;
            }
        }
        assert_eq!(native_source(&layout, &key), "");
    }
    // A well-formed change that names a reference the page does not hold is a terminal
    // refusal of that operation: nothing is published.
    let (server, layout, key, mut peer) = publish_fixture();
    let mut frames = server.save_frames(SAVE_TWO, "", source);
    frames[0]["attachments"] = json!({"remove":[oracle["descriptors"]["a"]["attachmentId"]]});
    for frame in frames {
        send(&mut peer, frame);
    }
    let (result, _) = receive_until(&mut peer, "saveresult");
    assert_eq!(result["state"], "rejected");
    assert_eq!(native_source(&layout, &key), "");
}

#[test]
fn a_reused_operation_id_never_reports_success_for_a_different_save() {
    let oracle: Value = serde_json::from_str(include_str!(
        "../../../contracts/vectors/attachment-change-v1.json"
    ))
    .unwrap();
    let source = oracle["source"].as_str().unwrap();
    let (server, layout, key, mut peer) = publish_fixture();
    let mut a = oracle["descriptors"]["a"].clone();
    a["space"] = json!(key.space_id);
    a["page"] = json!(PAGE);
    a["epoch"] = json!("1");
    let save = |peer: &mut _, operation: &str, base: &str, change: Option<Value>| {
        let mut frames = server.save_frames(operation, base, source);
        if let Some(change) = change {
            frames[0]["attachments"] = change;
        }
        for frame in frames {
            send(peer, frame);
        }
        receive_until(peer, "saveresult").0
    };
    let committed = save(&mut peer, SAVE_ONE, "", None);
    assert_eq!(committed["state"], "committed", "{committed}");
    let revision = |layout: &_| {
        let store = Store::read(layout).unwrap();
        let revision = tmt_colab::page::revision(&store, &key, PAGE).unwrap();
        store.close().unwrap();
        revision
    };
    let before = revision(&layout);
    // The same operation ID and source with an attachment change, an empty one or none: it is
    // not the save that committed, so none of them may answer committed or unchanged. A change
    // that would do something is refused on its own merits; one that would do nothing is a
    // reuse of the ID.
    for (change, code) in [
        (Some(json!({"set":[a]})), None),
        (Some(json!({"remove":[a["attachmentId"]]})), None),
        (Some(json!({})), Some("COLAB_OPERATION_CONFLICT")),
        (None, Some("COLAB_OPERATION_CONFLICT")),
    ] {
        let reused = save(&mut peer, SAVE_ONE, source, change.clone());
        assert_eq!(reused["state"], "rejected", "{change:?} {reused}");
        if let Some(code) = code {
            assert_eq!(reused["code"], code, "{change:?} {reused}");
        }
        assert_eq!(revision(&layout), before);
    }
    // A fresh operation ID with nothing to change is still just unchanged.
    let fresh = save(&mut peer, SAVE_TWO, source, None);
    assert_eq!(fresh["state"], "unchanged", "{fresh}");
    // Only status reports what the original operation did.
    send(
        &mut peer,
        server.frame("savestatus", json!({"operationId":SAVE_ONE})),
    );
    let (status, _) = receive_until(&mut peer, "saveresult");
    assert_eq!(status["state"], "committed", "{status}");
}

/// The first frame of `kind`, acknowledging every frame read: the connection sends at most eight
/// frames before the peer acknowledges some, and a work action's reply follows commits' broadcasts.
fn receive_acked(server: &Running, peer: &mut WebSocket<UnixStream>, kind: &str) -> Value {
    loop {
        let frame = receive(peer);
        send(peer, server.frame("ack", json!({"cursors":[]})));
        if frame["type"] == kind {
            return frame;
        }
    }
}
const WORK_ONE: &str = "60000000-0000-4000-8000-000000000001";
const WORK_TWO: &str = "60000000-0000-4000-8000-000000000002";
const WORK_THREE: &str = "60000000-0000-4000-8000-000000000003";
const WORK_FOUR: &str = "60000000-0000-4000-8000-000000000004";
const WORK_FIVE: &str = "60000000-0000-4000-8000-000000000005";
fn native_work(layout: &tmt_colab::keyring::Layout, key: &Keyring) -> Vec<String> {
    let store = Store::read(layout).unwrap();
    let mut decoder = tmt_colab::decoder::Decoder::with_config(support::decoder_config(
        env!("CARGO_BIN_EXE_tmt-colab").into(),
    ))
    .unwrap();
    let children = tmt_colab::page::read_work(&store, key, PAGE, &mut decoder)
        .unwrap()
        .children;
    store.close().unwrap();
    children
}
/// A published page with work, and a `work` frame sender that waits for its reply.
fn work_fixture() -> (Running, Layout, Keyring, WebSocket<UnixStream>) {
    let (server, layout, key, mut peer) = publish_fixture();
    // Each action prepares natively, which outlasts the fixture's three-second read timeout when
    // the machine is busy.
    peer.get_ref()
        .set_read_timeout(Some(Duration::from_secs(60)))
        .unwrap();
    for frame in server.save_frames(SAVE_ONE, "", "<p>A page with work</p>") {
        send(&mut peer, frame);
    }
    let saved = receive_acked(&server, &mut peer, "saveresult");
    assert_eq!(saved["state"], "committed", "{saved}");
    (server, layout, key, peer)
}
fn work_action(
    server: &Running,
    peer: &mut WebSocket<UnixStream>,
    operation: &str,
    action: &str,
    body: Value,
) -> Value {
    send(
        peer,
        server.frame(
            "work",
            json!({"operationId":operation,"action":action,"body":body}),
        ),
    );
    receive_acked(server, peer, "workresult")
}

/// A page of blocks and a browser peer on it: the `blocks` frame carries ops and, since #6190, an
/// optional typed attachment change.
fn blocks_fixture() -> (Running, Layout, Keyring, WebSocket<UnixStream>) {
    blocks_fixture_offering(false)
}
/// `positions`: the upgrade also offers `colab-commit-position-v1` beside `colab-sync-v2`.
fn blocks_fixture_offering(positions: bool) -> (Running, Layout, Keyring, WebSocket<UnixStream>) {
    let server = Running::start_blocks();
    let layout = Layout::existing(&server.root).unwrap().unwrap();
    let key = Keyring::read(&layout).unwrap();
    let (socket, head) = if positions {
        server.open_tunnel(&format!(
            "{}\r\n{}",
            owner(DEVICE),
            UPGRADE.replace(
                "Sec-WebSocket-Protocol: colab-sync-v2",
                "Sec-WebSocket-Protocol: colab-sync-v2, colab-commit-position-v1",
            )
        ))
    } else {
        server.tunnel()
    };
    assert!(head.starts_with("HTTP/1.1 101"));
    // The answer names one protocol on one line, whatever was offered: the Remote door refuses a
    // repeated header with 502 (#6735).
    let named: Vec<_> = head
        .lines()
        .filter(|line| {
            line.to_ascii_lowercase()
                .starts_with("sec-websocket-protocol:")
        })
        .collect();
    assert_eq!(named, ["Sec-WebSocket-Protocol: colab-sync-v2"], "{head}");
    let mut peer = WebSocket::from_raw_socket(socket, Role::Client, None);
    hello(&server, &mut peer, DEVICE);
    // Each batch prepares natively, which outlasts the fixture's three-second read timeout when the
    // machine is busy.
    peer.get_ref()
        .set_read_timeout(Some(Duration::from_secs(60)))
        .unwrap();
    (server, layout, key, peer)
}
fn blocks_action(
    server: &Running,
    peer: &mut WebSocket<UnixStream>,
    operation: &str,
    ops: Value,
    attachments: Option<Value>,
) -> Value {
    let mut fields = json!({"operationId": operation, "ops": ops});
    if let Some(change) = attachments {
        fields["attachments"] = change;
    }
    send(peer, server.frame("blocks", fields));
    receive_acked(server, peer, "blocksresult")
}
fn native_blocks(layout: &tmt_colab::keyring::Layout, key: &Keyring) -> Value {
    let store = Store::read(layout).unwrap();
    let mut decoder = tmt_colab::decoder::Decoder::with_config(support::decoder_config(
        env!("CARGO_BIN_EXE_tmt-colab").into(),
    ))
    .unwrap();
    let blocks = tmt_colab::page::read_blocks(&store, key, PAGE, &mut decoder).unwrap();
    store.close().unwrap();
    blocks.blocks
}

#[test]
fn a_tab_that_offers_commit_positions_learns_what_a_committed_batch_applied_through() {
    let (server, _layout, _key, mut peer) = blocks_fixture_offering(true);
    let paragraph = |n: u32| {
        json!({"op": "insert", "id": format!("20000000-0000-4000-8000-{n:012}"),
            "type": "paragraph", "parent": "root", "after": null, "text": format!("Line {n}")})
    };
    let op = |n: u32| format!("71000000-0000-4000-8000-{n:012}");
    let first = blocks_action(&server, &mut peer, &op(1), json!([paragraph(1)]), None);
    assert_eq!(first["state"], "committed", "{first}");
    let through = &first["appliedThrough"];
    let mut keys: Vec<_> = through.as_object().unwrap().keys().cloned().collect();
    keys.sort();
    assert_eq!(keys, ["seq", "streamId"], "{first}");
    let seq = |v: &Value| {
        v["appliedThrough"]["seq"]
            .as_str()
            .unwrap()
            .parse::<u64>()
            .unwrap()
    };
    // The next batch on the same writer stream applies through a later sequence.
    let second = blocks_action(&server, &mut peer, &op(2), json!([paragraph(2)]), None);
    assert_eq!(
        second["appliedThrough"]["streamId"], through["streamId"],
        "{second}"
    );
    assert!(seq(&second) > seq(&first), "{first} {second}");
    // A status read after a lost reply names the same position, so a recovered batch waits the
    // same way.
    send(
        &mut peer,
        server.frame("savestatus", json!({"operationId": op(1)})),
    );
    let status = receive_acked(&server, &mut peer, "saveresult");
    assert_eq!(status["state"], "committed", "{status}");
    assert_eq!(
        status["appliedThrough"], first["appliedThrough"],
        "{status}"
    );
    // A refused batch applied through nothing.
    let refused = blocks_action(&server, &mut peer, &op(3), json!([paragraph(1)]), None);
    assert_eq!(refused["state"], "rejected", "{refused}");
    assert!(refused.get("appliedThrough").is_none(), "{refused}");
}

#[test]
fn a_browser_blocks_frame_carries_an_attachment_change_and_meets_the_same_rules_as_the_command() {
    let (server, layout, key, mut peer) = blocks_fixture();
    let op = |n: u32| format!("70000000-0000-4000-8000-{n:012}");
    let image = |n: u32, src: &str| {
        json!({"op": "insert", "id": format!("20000000-0000-4000-8000-{n:012}"), "type": "image",
            "parent": "root", "after": null, "props": {"images": [{"src": src}]}})
    };
    // An image that names no attachment commits as an ordinary batch does.
    let shown = blocks_action(
        &server,
        &mut peer,
        &op(1),
        json!([image(1, "https://example.com/a.png")]),
        None,
    );
    assert_eq!(shown["state"], "committed", "{shown}");
    // A tab that did not offer `colab-commit-position-v1` gets the reply it always got (#6735).
    assert!(shown.get("appliedThrough").is_none(), "{shown}");
    send(
        &mut peer,
        server.frame("savestatus", json!({"operationId": op(1)})),
    );
    let status = receive_acked(&server, &mut peer, "saveresult");
    assert_eq!(status["state"], "committed", "{status}");
    assert!(status.get("appliedThrough").is_none(), "{status}");
    // One that names an attachment the page does not hold is refused, whole batch, and nothing of
    // it is on the page.
    let missing = "30000000-0000-4000-8000-00000000000a";
    let dangling = blocks_action(
        &server,
        &mut peer,
        &op(2),
        json!([image(2, &format!("colab-attachment:{missing}"))]),
        None,
    );
    assert_eq!(dangling["state"], "rejected", "{dangling}");
    assert_eq!(dangling["code"], "COLAB_BLOCK_ATTACHMENT", "{dangling}");
    // A change with no ops detaches what the page holds; this page holds nothing, so the frame
    // reaches the same input refusal the command gives.
    let detach = blocks_action(
        &server,
        &mut peer,
        &op(3),
        json!([]),
        Some(json!({"remove": [missing]})),
    );
    assert_eq!(detach["state"], "rejected", "{detach}");
    assert_eq!(detach["code"], "COLAB_INPUT_INVALID", "{detach}");
    // A descriptor the page can not vouch for (nothing was uploaded or proved) never lands.
    let descriptor = json!({
        "version": 1, "attachmentId": missing, "space": "a".repeat(32), "page": PAGE, "epoch": "1",
        "namespace": "content", "objectId": "a".repeat(64),
        "authorDevice": "20000000-0000-4000-8000-000000000093", "membershipRevision": "1",
        "source": {"kind": "document", "sourceDigest": "b".repeat(64)},
        "envelopeHash": "c".repeat(64),
        "signature": values::encode_binary(&[1u8; 64]),
        "payloadSha256": "d".repeat(64), "payloadBytes": "10", "plaintextBytes": "5",
        "filename": "a.png", "mediaType": "image/png"});
    let forged = blocks_action(
        &server,
        &mut peer,
        &op(4),
        json!([image(4, &format!("colab-attachment:{missing}"))]),
        Some(json!({"set": [descriptor]})),
    );
    assert_eq!(forged["state"], "rejected", "{forged}");
    // Only the first batch is on the page: every refusal wrote nothing.
    let page = native_blocks(&layout, &key);
    assert_eq!(page.as_object().unwrap().len(), 1, "{page}");
}

fn native_page(
    layout: &tmt_colab::keyring::Layout,
    key: &Keyring,
    page: &str,
) -> tmt_colab::page::Page {
    let store = Store::read(layout).unwrap();
    let mut decoder = tmt_colab::decoder::Decoder::with_config(support::decoder_config(
        env!("CARGO_BIN_EXE_tmt-colab").into(),
    ))
    .unwrap();
    let view = tmt_colab::page::read(&store, key, page, &mut decoder).unwrap();
    store.close().unwrap();
    view
}
fn page_ids(layout: &tmt_colab::keyring::Layout, key: &Keyring) -> Vec<String> {
    let store = Store::read(layout).unwrap();
    let ids = tmt_colab::inspection::all_page_ids(&store, key).unwrap();
    store.close().unwrap();
    ids
}

#[test]
fn a_browser_create_makes_the_derived_page_attaches_it_and_answers_status_with_the_page() {
    let (server, layout, key, mut peer) = work_fixture();
    let before = page_ids(&layout, &key);
    let created = work_action(
        &server,
        &mut peer,
        WORK_ONE,
        "subpage.create",
        json!({"title":"Draft <the> export"}),
    );
    assert_eq!(created["state"], "committed", "{created}");
    assert_eq!(created["operationId"], WORK_ONE);
    assert!(created.get("taskId").is_none(), "{created}");
    // The page is the one this operation names, and no other page was made.
    let child = tmt_colab::subpage_create::child_page_id(&key.space_id, WORK_ONE);
    assert_eq!(created["childPage"], child, "{created}");
    let after = page_ids(&layout, &key);
    assert_eq!(after.len(), before.len() + 1);
    assert!(after.contains(&child));
    // The default child is a structured page with the requested title and no blocks.
    let store = Store::read(&layout).unwrap();
    let mut decoder = tmt_colab::decoder::Decoder::with_config(support::decoder_config(
        env!("CARGO_BIN_EXE_tmt-colab").into(),
    ))
    .unwrap();
    let made = tmt_colab::page::read_blocks(&store, &key, &child, &mut decoder).unwrap();
    assert_eq!(made.title, "Draft <the> export");
    assert_eq!(made.blocks, json!({}));
    store.close().unwrap();
    assert_eq!(native_work(&layout, &key), std::slice::from_ref(&child));
    // A lost reply is answered by the operation: the attach landed and the page is named.
    send(
        &mut peer,
        server.frame("savestatus", json!({"operationId":WORK_ONE})),
    );
    let status = receive_acked(&server, &mut peer, "saveresult");
    assert_eq!(status["state"], "committed", "{status}");
    assert_eq!(status["childPage"], child, "{status}");
    // Nothing but the title is accepted: no source or layout rides along, and nothing is made.
    for (operation, body) in [
        (WORK_TWO, json!({"title":"Mine","source":"<p>x</p>"})),
        (WORK_THREE, json!({"title":"  "})),
        (WORK_FOUR, json!({})),
    ] {
        let refused = work_action(&server, &mut peer, operation, "subpage.create", body);
        assert_eq!(refused["state"], "rejected", "{refused}");
        assert_eq!(refused["code"], "COLAB_INPUT_INVALID", "{refused}");
        assert!(refused.get("childPage").is_none(), "{refused}");
    }
    assert_eq!(page_ids(&layout, &key), after);
}

#[test]
fn a_browser_batch_makes_ordered_children_and_replays_without_duplicates() {
    let (server, layout, key, mut peer) = work_fixture();
    let before = page_ids(&layout, &key);
    let body = json!({"titles":["One", "One", "Two"], "format":"html"});
    let created = work_action(
        &server,
        &mut peer,
        WORK_ONE,
        "subpage.createBatch",
        body.clone(),
    );
    assert_eq!(created["state"], "committed", "{created}");
    assert_eq!(created["nextIndex"], 3, "{created}");
    let expected: Vec<_> = (0..3)
        .map(|index| {
            let operation =
                tmt_colab::subpage_create::batch_operation_id(&key.space_id, WORK_ONE, index);
            tmt_colab::subpage_create::child_page_id(&key.space_id, &operation)
        })
        .collect();
    let entries = created["entries"].as_array().unwrap();
    assert_eq!(entries.len(), expected.len(), "{created}");
    for (entry, child) in entries.iter().zip(&expected) {
        assert_eq!(entry["state"], "committed", "{entry}");
        assert_eq!(entry["childPage"], *child, "{entry}");
    }
    assert_eq!(native_work(&layout, &key), expected);
    assert_eq!(page_ids(&layout, &key).len(), before.len() + 3);
    let replay = work_action(&server, &mut peer, WORK_ONE, "subpage.createBatch", body);
    assert_eq!(replay["state"], "committed", "{replay}");
    assert_eq!(replay["entries"], created["entries"]);
    assert_eq!(page_ids(&layout, &key).len(), before.len() + 3);
}

#[test]
fn a_browser_batch_rejects_invalid_input_before_creating_any_page() {
    let (server, layout, key, mut peer) = work_fixture();
    let before = page_ids(&layout, &key);
    for (operation, body) in [
        (WORK_ONE, json!({"titles":[]})),
        (WORK_TWO, json!({"titles":["Valid", " "]})),
        (WORK_THREE, json!({"titles":["Valid"], "format":"blocks"})),
        (WORK_FOUR, json!({"titles":vec!["x"; 129]})),
    ] {
        let refused = work_action(&server, &mut peer, operation, "subpage.createBatch", body);
        assert_eq!(refused["state"], "rejected", "{refused}");
        assert_eq!(refused["code"], "COLAB_INPUT_INVALID", "{refused}");
        assert_eq!(page_ids(&layout, &key), before);
    }
}

#[test]
fn a_dropped_browser_batch_reports_running_and_resumes_without_duplicates() {
    for skip in [0, 1] {
        dropped_browser_batch_at_open(skip);
    }
}

fn dropped_browser_batch_at_open(skip: usize) {
    let (server, layout, key, mut peer) = work_fixture();
    let before = page_ids(&layout, &key);
    let (entered, parked) = std::sync::mpsc::channel();
    let (release, wait) = std::sync::mpsc::channel();
    server.save_gate_skip.store(skip, Ordering::SeqCst);
    *server.save_gate.lock().unwrap() = Some((entered, wait));
    let body = json!({"titles":["One", "Two"], "format":"html"});
    send(
        &mut peer,
        server.frame(
            "work",
            json!({
                "operationId":WORK_ONE, "action":"subpage.createBatch", "body":body,
            }),
        ),
    );
    parked.recv_timeout(Duration::from_secs(10)).unwrap();
    // The second source open occurs after the child is created, before its link is prepared.
    assert_eq!(page_ids(&layout, &key).len(), before.len() + skip);
    drop(peer);
    let mut observer = server.peer(DEVICE);
    observer
        .get_ref()
        .set_read_timeout(Some(Duration::from_secs(60)))
        .unwrap();
    send(
        &mut observer,
        server.frame("savestatus", json!({"operationId":WORK_ONE})),
    );
    let running = receive_acked(&server, &mut observer, "saveresult");
    assert_eq!(running["state"], "running", "{running}");
    assert_eq!(running["nextIndex"], 0, "{running}");
    assert_eq!(running["entries"], json!([]));
    let duplicate = work_action(
        &server,
        &mut observer,
        WORK_ONE,
        "subpage.createBatch",
        body.clone(),
    );
    assert_eq!(duplicate["state"], "running", "{duplicate}");
    release.send(()).unwrap();
    let deadline = Instant::now() + Duration::from_secs(30);
    loop {
        send(
            &mut observer,
            server.frame("savestatus", json!({"operationId":WORK_ONE})),
        );
        let status = receive_acked(&server, &mut observer, "saveresult");
        if status["state"] == "absent" {
            break;
        }
        assert_eq!(status["state"], "running", "{status}");
        assert!(Instant::now() < deadline, "batch did not settle");
        std::thread::sleep(Duration::from_millis(20));
    }
    let recovered = work_action(
        &server,
        &mut observer,
        WORK_ONE,
        "subpage.createBatch",
        body,
    );
    assert_eq!(recovered["state"], "committed", "{recovered}");
    assert_eq!(recovered["nextIndex"], 2, "{recovered}");
    assert_eq!(page_ids(&layout, &key).len(), before.len() + 2);
    assert_eq!(native_work(&layout, &key).len(), 2);
}

#[test]
fn a_browser_batch_preserves_a_concurrent_page_edit_and_replays_safely() {
    let (server, layout, key, mut peer) = work_fixture();
    let before = page_ids(&layout, &key);
    let (entered, parked) = std::sync::mpsc::channel();
    let (release, wait) = std::sync::mpsc::channel();
    *server.snapshot_gate.lock().unwrap() = Some((entered, wait));
    let body = json!({"titles":["One", "Two"], "format":"html"});
    send(
        &mut peer,
        server.frame(
            "work",
            json!({
                "operationId":WORK_ONE, "action":"subpage.createBatch", "body":body,
            }),
        ),
    );
    parked.recv_timeout(Duration::from_secs(10)).unwrap();
    let publication = prepare_write(&layout, &key, "<p>Concurrent edit</p>");
    let written = tmt_colab::page::ipc::publish(&layout, &key, &publication)
        .unwrap()
        .expect("the concurrent write is accepted while batch preparation is parked");
    assert!(matches!(
        written.record.outcome,
        tmt_colab::publication::Outcome::Committed { .. }
    ));
    release.send(()).unwrap();
    let first = receive_acked(&server, &mut peer, "workresult");
    if first["state"] == "rejected" {
        assert_eq!(first["code"], "COLAB_STALE_BASE", "{first}");
    } else {
        assert_eq!(first["state"], "committed", "{first}");
    }
    let resumed = work_action(&server, &mut peer, WORK_ONE, "subpage.createBatch", body);
    assert_eq!(resumed["state"], "committed", "{resumed}");
    assert_eq!(resumed["nextIndex"], 2, "{resumed}");
    assert_eq!(native_source(&layout, &key), "<p>Concurrent edit</p>");
    assert_eq!(native_work(&layout, &key).len(), 2);
    assert_eq!(page_ids(&layout, &key).len(), before.len() + 2);
}

#[test]
fn a_browser_batch_survives_a_process_kill_between_and_during_entries() {
    const MARKER: &str = "TMT_TEST_BATCH_CRASH_MARKER";
    const SKIP: &str = "TMT_TEST_BATCH_CRASH_SKIP";
    if let Ok(marker) = std::env::var(MARKER) {
        let skip: usize = std::env::var(SKIP).unwrap().parse().unwrap();
        let (server, _, _, mut peer) = work_fixture();
        fs::write(&marker, format!("{}\nstarting", server.root.display())).unwrap();
        let (entered, parked) = std::sync::mpsc::channel();
        let (_release, wait) = std::sync::mpsc::channel();
        server.save_gate_skip.store(skip, Ordering::SeqCst);
        *server.save_gate.lock().unwrap() = Some((entered, wait));
        send(
            &mut peer,
            server.frame(
                "work",
                json!({
                    "operationId":WORK_ONE, "action":"subpage.createBatch",
                    "body":{"titles":["One", "Two"], "format":"html"},
                }),
            ),
        );
        parked.recv_timeout(Duration::from_secs(20)).unwrap();
        fs::write(&marker, format!("{}\nready", server.root.display())).unwrap();
        loop {
            std::thread::park();
        }
    }

    struct CrashWorld(PathBuf);
    impl Drop for CrashWorld {
        fn drop(&mut self) {
            if let Ok(marker) = fs::read_to_string(&self.0)
                && let Some(root) = marker.lines().next()
                && root.starts_with("/tmp/tmt-1039-colab-")
            {
                let _ = fs::remove_dir_all(root);
            }
            let _ = fs::remove_file(&self.0);
        }
    }
    for skip in [1, 2] {
        let marker = std::env::temp_dir().join(format!(
            "tmt-batch-crash-{}-{}",
            std::process::id(),
            NEXT.fetch_add(1, Ordering::Relaxed)
        ));
        let world = CrashWorld(marker.clone());
        let mut child = std::process::Command::new(std::env::current_exe().unwrap())
            .arg("--exact")
            .arg("a_browser_batch_survives_a_process_kill_between_and_during_entries")
            .arg("--nocapture")
            .env(MARKER, &marker)
            .env(SKIP, skip.to_string())
            .env_remove("TMUX")
            .env_remove("TMUX_PANE")
            .spawn_owned()
            .unwrap();
        let deadline = Instant::now() + Duration::from_secs(30);
        let root = loop {
            if let Ok(contents) = fs::read_to_string(&marker) {
                let mut lines = contents.lines();
                if let (Some(root), Some("ready")) = (lines.next(), lines.next()) {
                    break PathBuf::from(root);
                }
            }
            assert!(
                child.try_wait().unwrap().is_none(),
                "crash fixture exited before its barrier"
            );
            assert!(
                Instant::now() < deadline,
                "crash fixture did not reach its barrier"
            );
            std::thread::sleep(Duration::from_millis(20));
        };
        child.kill().unwrap();
        assert!(!child.wait().unwrap().success(), "fixture was not killed");
        let server = Running::resume(root);
        let layout = Layout::existing(&server.root).unwrap().unwrap();
        let key = Keyring::read(&layout).unwrap();
        assert_eq!(
            page_ids(&layout, &key).len(),
            2,
            "one child exists at both barriers"
        );
        assert_eq!(native_work(&layout, &key).len(), skip - 1);
        let mut peer = server.peer(DEVICE);
        peer.get_ref()
            .set_read_timeout(Some(Duration::from_secs(60)))
            .unwrap();
        send(
            &mut peer,
            server.frame("savestatus", json!({"operationId":WORK_ONE})),
        );
        let status = receive_acked(&server, &mut peer, "saveresult");
        assert_eq!(status["state"], "absent", "{status}");
        let resumed = work_action(
            &server,
            &mut peer,
            WORK_ONE,
            "subpage.createBatch",
            json!({
                "titles":["One", "Two"], "format":"html",
            }),
        );
        assert_eq!(resumed["state"], "committed", "{resumed}");
        assert_eq!(resumed["nextIndex"], 2, "{resumed}");
        assert_eq!(page_ids(&layout, &key).len(), 3);
        assert_eq!(native_work(&layout, &key).len(), 2);
        drop(peer);
        drop(server);
        drop(world);
    }
}

#[test]
fn browser_list_actions_commit_and_meet_the_same_admission_as_the_write_command() {
    let (server, layout, key, mut peer) = work_fixture();
    let one = work_action(
        &server,
        &mut peer,
        WORK_ONE,
        "subpage.create",
        json!({"title":"One"}),
    );
    let two = work_action(
        &server,
        &mut peer,
        WORK_TWO,
        "subpage.create",
        json!({"title":"Two"}),
    );
    let (one, two) = (
        one["childPage"].as_str().unwrap().to_owned(),
        two["childPage"].as_str().unwrap().to_owned(),
    );
    assert_eq!(native_work(&layout, &key), [one.clone(), two.clone()]);
    let moved = work_action(
        &server,
        &mut peer,
        WORK_THREE,
        "subpage.move",
        json!({"pageId":two,"before":one}),
    );
    assert_eq!(moved["state"], "committed", "{moved}");
    assert_eq!(native_work(&layout, &key), [two.clone(), one.clone()]);
    let detached = work_action(
        &server,
        &mut peer,
        WORK_FOUR,
        "subpage.detach",
        json!({"pageId":two}),
    );
    assert_eq!(detached["state"], "committed", "{detached}");
    // A page that is not there, the page itself, and a page already listed are refused.
    for (number, body, code, reason) in [
        (
            6,
            json!({"pageId":"70000000-0000-4000-8000-0000000000ff"}),
            "COLAB_LINK_REFUSED",
            Some("unavailable"),
        ),
        (
            7,
            json!({"pageId":PAGE}),
            "COLAB_LINK_REFUSED",
            Some("cycle"),
        ),
        (8, json!({"pageId":one}), "COLAB_INPUT_INVALID", None),
    ] {
        let operation = format!("60000000-0000-4000-8000-{number:012}");
        let refused = work_action(&server, &mut peer, &operation, "subpage.attach", body);
        assert_eq!(refused["state"], "rejected", "{refused}");
        assert_eq!(refused["code"], code, "{refused}");
        assert_eq!(
            refused.get("reason").and_then(Value::as_str),
            reason,
            "{refused}"
        );
    }
    let reattached = work_action(
        &server,
        &mut peer,
        WORK_FIVE,
        "subpage.attach",
        json!({"pageId":two}),
    );
    assert_eq!(reattached["state"], "committed", "{reattached}");
    assert_eq!(native_work(&layout, &key), [one.clone(), two.clone()]);
    // The summary is a work action of the browser too, and keeps the list.
    let summary = work_action(
        &server,
        &mut peer,
        "60000000-0000-4000-8000-00000000000a",
        "summary.set",
        json!({"line1":"Shipping","line2":"Two sub-pages left"}),
    );
    assert_eq!(summary["state"], "committed", "{summary}");
    assert_eq!(native_work(&layout, &key), [one, two]);
    // An action the contract does not name is a protocol violation, and nothing is read for it.
    send(
        &mut peer,
        server.frame(
            "work",
            json!({"operationId":"60000000-0000-4000-8000-000000000009",
                "action":"task.add","body":{"task":{"title":"x"}}}),
        ),
    );
    assert_eq!(receive_acked(&server, &mut peer, "error")["type"], "error");
}

#[test]
fn a_create_whose_page_exists_finds_it_and_an_attach_that_cannot_land_still_names_the_page() {
    let (server, layout, key, mut peer) = work_fixture();
    let first = work_action(
        &server,
        &mut peer,
        WORK_ONE,
        "subpage.create",
        json!({"title":"One"}),
    );
    assert_eq!(first["state"], "committed", "{first}");
    let child = first["childPage"].as_str().unwrap().to_owned();
    let pages = page_ids(&layout, &key);
    // The same operation finds the page already made instead of making a second one; the page is
    // already listed, so the attach is refused, and the reply still names the page.
    let replay = work_action(
        &server,
        &mut peer,
        WORK_ONE,
        "subpage.create",
        json!({"title":"Two"}),
    );
    assert_eq!(replay["childPage"], child, "{replay}");
    assert_eq!(page_ids(&layout, &key), pages);
    assert_eq!(native_work(&layout, &key), [child]);
}

#[test]
fn no_reader_and_no_link_can_send_a_work_action_or_make_a_page_by_creating() {
    // `subpage.create` is the one action that makes a page, so it is tried beside an ordinary one.
    for (action, body) in [
        ("summary.clear", json!({})),
        ("subpage.create", json!({"title":"x"})),
    ] {
        let work = |server: &Running, session: &_| {
            server.reader_frame(
                session,
                "work",
                json!({"operationId":WORK_ONE,"action":action,"body":body}),
            )
        };
        // A public reader has no write access.
        let server = Running::start(Tunnels::PRODUCT);
        server.publish();
        let session = server.reader_session();
        let mut reader = server.reader_peer(&session);
        send(&mut reader, work(&server, &session));
        let (error, before) = receive_until(&mut reader, "error");
        assert_eq!(error["type"], "error", "{action}");
        assert!(
            before.iter().all(|frame| frame["type"] != "workresult"),
            "{action}"
        );
        // Nor does any link: a work action is the owner device's alone, and nothing is written.
        for role in ["viewer", "commenter", "editor"] {
            let server = Running::start(Tunnels::PRODUCT);
            let session = server.link_session(role);
            let layout = Layout::existing(&server.root).unwrap().unwrap();
            let key = Keyring::read(&layout).unwrap();
            let pages = page_ids(&layout, &key);
            let mut link = server.reader_peer(&session);
            send(&mut link, work(&server, &session));
            let (error, before) = receive_until(&mut link, "error");
            assert_eq!(error["type"], "error", "{role} {action}");
            assert!(
                before.iter().all(|frame| frame["type"] != "workresult"),
                "{role} {action}"
            );
            assert!(
                native_work(&layout, &key).is_empty(),
                "{role} {action}: the refused action wrote a sub-page"
            );
            assert_eq!(
                page_ids(&layout, &key),
                pages,
                "{role} {action}: a page was made"
            );
        }
    }
}

#[test]
fn a_public_reader_cannot_save_or_ask_about_a_save() {
    let server = Running::start(Tunnels::PRODUCT);
    server.publish();
    let session = server.reader_session();
    let mut reader = server.reader_peer(&session);
    for frame in [
        server.reader_frame(
            &session,
            "save",
            json!({"operationId":SAVE_ONE,"baseSha256":sha(b""),
                "sourceSha256":sha(b"x"),"source":values::encode_binary(b"x")}),
        ),
        server.reader_frame(&session, "savestatus", json!({"operationId":SAVE_ONE})),
    ] {
        send(&mut reader, frame);
        assert_eq!(receive_until(&mut reader, "error").0["type"], "error");
    }
}

#[test]
fn no_link_can_save_page_text_through_its_session_and_none_has_the_rest_of_a_writer() {
    let source = "<p>Saved through an editor link</p>";
    for role in ["viewer", "commenter", "editor"] {
        let server = Running::start(Tunnels::PRODUCT);
        let session = server.link_session(role);
        let mut link = server.reader_peer(&session);
        let save = |operation: &str, attachments: bool| {
            let mut fields = json!({"operationId":operation,"baseSha256":sha(b""),
                "sourceSha256":sha(source.as_bytes()),"source":values::encode_binary(source.as_bytes())});
            if attachments {
                fields["attachments"] = json!({});
            }
            server.reader_frame(&session, "save", fields)
        };
        // An editor link asks for a text change with an edit request, so no link saves one, with
        // or without attachments, and none asks about a save either.
        for frame in [
            save(SAVE_ONE, true),
            save(SAVE_TWO, false),
            server.reader_frame(&session, "savestatus", json!({"operationId":SAVE_TWO})),
        ] {
            send(&mut link, frame);
            assert_eq!(
                receive_until(&mut link, "error").0["type"],
                "error",
                "{role}"
            );
        }
        let layout = Layout::existing(&server.root).unwrap().unwrap();
        let key = Keyring::read(&layout).unwrap();
        assert_eq!(native_source(&layout, &key), "", "{role}");
        // Awareness, usage and compaction belong to no link.
        for kind in ["usage", "compact"] {
            send(&mut link, server.reader_frame(&session, kind, json!({})));
            assert_eq!(
                receive_until(&mut link, "error").0["type"],
                "error",
                "{role} {kind}"
            );
        }
    }
}

#[test]
fn a_concurrent_edit_is_not_blocked_by_a_large_prepare_and_the_save_then_reports_a_stale_base() {
    let (server, layout, key, mut peer) = publish_fixture();
    let (entered, parked) = std::sync::mpsc::channel();
    let (release, wait) = std::sync::mpsc::channel();
    *server.save_gate.lock().unwrap() = Some((entered, wait));
    let source = distinct(1_572_864, "d");
    for frame in server.save_frames(SAVE_ONE, "", &source) {
        send(&mut peer, frame);
    }
    // The save is parked in its preparation, holding no sync lock...
    parked.recv_timeout(Duration::from_secs(10)).unwrap();
    // ...so another writer commits meanwhile, through the same serve. It is the first publisher,
    // so it also issues the root-local writer's certificate, a few milliseconds after the save
    // started: the save must not read that certificate as issued in its own future.
    std::thread::sleep(Duration::from_millis(5));
    let small = prepare_write(&layout, &key, "<p>Someone else's edit</p>");
    let published = tmt_colab::page::ipc::publish(&layout, &key, &small)
        .unwrap()
        .expect("the server answered while a save was preparing");
    assert!(matches!(
        published.record.outcome,
        tmt_colab::publication::Outcome::Committed { .. }
    ));
    release.send(()).unwrap();
    // The save was prepared from the page it saw, so it refuses to overwrite the other edit.
    let (result, _) = receive_until(&mut peer, "saveresult");
    assert_eq!(result["state"], "rejected", "{result}");
    assert_eq!(result["code"], "COLAB_STALE_BASE", "{result}");
    assert_eq!(native_source(&layout, &key), "<p>Someone else's edit</p>");
}

const FIVE: &str = "one\ntwo\nthree\nfour\nfive\n";

fn hunk(old_start: u32, old: &str, new: &str) -> Value {
    json!({"oldStart":old_start,"old":old,"new":new})
}

impl Running {
    /// One save that also carries the editor's change as hunks, for a page that moved.
    fn save_merging(
        &self,
        peer: &mut WebSocket<UnixStream>,
        operation: &str,
        base: &str,
        source: &str,
        hunks: Value,
    ) -> Value {
        let mut frames = self.save_frames(operation, base, source);
        frames[0]["hunks"] = hunks;
        for frame in frames {
            send(peer, frame);
        }
        receive_until(peer, "saveresult").0
    }
}

#[test]
fn a_save_with_hunks_merges_into_a_page_that_moved_and_refuses_hunks_that_no_longer_fit() {
    let (server, layout, key, mut peer) = publish_fixture();
    let (first, _) = server.save(&mut peer, SAVE_ONE, "", FIVE);
    assert_eq!(first["state"], "committed", "{first}");
    assert!(first.get("merged").is_none(), "{first}");
    // Someone else edits the last line meanwhile.
    let elsewhere = "one\ntwo\nthree\nfour\nFIVE elsewhere\n";
    let moved = prepare_write(&layout, &key, elsewhere);
    tmt_colab::page::ipc::publish(&layout, &key, &moved)
        .unwrap()
        .expect("the server answered");
    // The editor opened FIVE and changed the first line: that merges into the page as it is now.
    let draft = "ONE\ntwo\nthree\nfour\nfive\n";
    let merged = server.save_merging(
        &mut peer,
        SAVE_TWO,
        FIVE,
        draft,
        json!([hunk(1, "one\ntwo\n", "ONE\ntwo\n")]),
    );
    assert_eq!(merged["state"], "committed", "{merged}");
    assert_eq!(merged["merged"], true, "{merged}");
    let combined = "ONE\ntwo\nthree\nfour\nFIVE elsewhere\n";
    assert_eq!(native_source(&layout, &key), combined);
    // The editor never held this source, so the reply names it by digest.
    assert_eq!(merged["sourceSha256"], sha(combined.as_bytes()), "{merged}");
    let store = Store::read(&layout).unwrap();
    assert_eq!(
        tmt_colab::page::revision(&store, &key, PAGE).unwrap(),
        merged["revision"]
    );
    store.close().unwrap();
    // The same operation asked again is the same answer, not a second commit.
    send(
        &mut peer,
        server.frame("savestatus", json!({"operationId":SAVE_TWO})),
    );
    let (status, _) = receive_until(&mut peer, "saveresult");
    assert_eq!(status["state"], "committed", "{status}");
    // The editor changed the line that someone else changed: the hunk's text is no longer there.
    // Nothing is written; the reply names the hunk that does not fit (the second of two).
    let conflicting = server.save_merging(
        &mut peer,
        "50000000-0000-4000-8000-000000000004",
        FIVE,
        "1\ntwo\nthree\nfour\n5\n",
        json!([
            hunk(1, "one\ntwo\n", "1\ntwo\n"),
            hunk(4, "four\nfive\n", "four\n5\n")
        ]),
    );
    assert_eq!(conflicting["state"], "rejected", "{conflicting}");
    assert_eq!(conflicting["code"], "COLAB_PATCH_CONFLICT", "{conflicting}");
    assert_eq!(conflicting["conflicts"], json!([0, 1]), "{conflicting}");
    assert!(conflicting.get("merged").is_none(), "{conflicting}");
    assert_eq!(native_source(&layout, &key), combined);
    // A page that is still the source the editor opened is saved as written, hunks unused.
    let plain = server.save_merging(
        &mut peer,
        "50000000-0000-4000-8000-000000000005",
        combined,
        "ONE\ntwo\nthree\nfour\nFIVE\n",
        json!([hunk(5, "no such text\n", "x\n")]),
    );
    assert_eq!(plain["state"], "committed", "{plain}");
    assert!(plain.get("merged").is_none(), "{plain}");
    assert!(plain.get("sourceSha256").is_none(), "{plain}");
    assert_eq!(
        native_source(&layout, &key),
        "ONE\ntwo\nthree\nfour\nFIVE\n"
    );
}

#[test]
fn a_save_whose_page_moves_after_the_snapshot_evaluates_its_hunks_again() {
    let (server, layout, key, mut peer) = publish_fixture();
    let (first, _) = server.save(&mut peer, SAVE_ONE, "", FIVE);
    assert_eq!(first["state"], "committed", "{first}");
    let (entered, parked) = std::sync::mpsc::channel();
    let (release, wait) = std::sync::mpsc::channel();
    *server.snapshot_gate.lock().unwrap() = Some((entered, wait));
    let mut frames = server.save_frames(SAVE_TWO, FIVE, "ONE\ntwo\nthree\nfour\nfive\n");
    frames[0]["hunks"] = json!([hunk(1, "one\ntwo\n", "ONE\ntwo\n")]);
    for frame in frames {
        send(&mut peer, frame);
    }
    // The save holds a snapshot that is still FIVE, so its source commits cleanly... until the
    // page moves under it. The commit then finds a stale base and the hunks are evaluated again.
    parked.recv_timeout(Duration::from_secs(10)).unwrap();
    let moved = prepare_write(&layout, &key, "one\ntwo\nthree\nfour\nFIVE elsewhere\n");
    tmt_colab::page::ipc::publish(&layout, &key, &moved)
        .unwrap()
        .expect("the server answered while a save was preparing");
    release.send(()).unwrap();
    let (result, _) = receive_until(&mut peer, "saveresult");
    assert_eq!(result["state"], "committed", "{result}");
    assert_eq!(result["merged"], true, "{result}");
    let combined = "ONE\ntwo\nthree\nfour\nFIVE elsewhere\n";
    assert_eq!(native_source(&layout, &key), combined);
    assert_eq!(result["sourceSha256"], sha(combined.as_bytes()), "{result}");
}

#[test]
fn a_save_with_hunks_outside_the_bounds_or_with_attachments_is_a_protocol_violation() {
    let oracle: Value = serde_json::from_str(include_str!(
        "../../../contracts/vectors/attachment-change-v1.json"
    ))
    .unwrap();
    let many: Vec<Value> = (0..65)
        .map(|n| hunk(1, &format!("line {n}\n"), "x\n"))
        .collect();
    let cases: Vec<(&str, Value, Option<Value>)> = vec![
        ("too many", json!(many), None),
        ("empty list", json!([]), None),
        ("empty anchor", json!([hunk(1, "", "x\n")]), None),
        ("line zero", json!([hunk(0, "a\n", "x\n")]), None),
        (
            "with attachments",
            json!([hunk(1, "a\n", "x\n")]),
            Some(json!({"remove":[oracle["descriptors"]["a"]["attachmentId"]]})),
        ),
    ];
    for (name, hunks, attachments) in cases {
        let (server, layout, key, mut peer) = publish_fixture();
        let mut frames = server.save_frames(SAVE_ONE, "", "a\n");
        frames[0]["hunks"] = hunks;
        if let Some(attachments) = attachments {
            frames[0]["attachments"] = attachments;
        }
        for frame in frames {
            send(&mut peer, frame);
        }
        loop {
            let message = peer.read().unwrap();
            if message.is_close()
                || message
                    .to_text()
                    .is_ok_and(|text| text.contains("\"type\":\"error\""))
            {
                break;
            }
        }
        assert_eq!(native_source(&layout, &key), "", "{name}");
    }
}

#[test]
fn a_service_replacement_finishes_an_admitted_save_before_closing_the_socket() {
    let (mut server, layout, key, mut peer) = publish_fixture();
    let (entered, parked) = std::sync::mpsc::channel();
    let (release, wait) = std::sync::mpsc::channel();
    *server.save_gate.lock().unwrap() = Some((entered, wait));
    let source = "<p>Saved before the service replacement</p>";
    for frame in server.save_frames(SAVE_ONE, "", source) {
        send(&mut peer, frame);
    }
    parked.recv_timeout(Duration::from_secs(10)).unwrap();
    server.replacement.store(true, Ordering::Release);
    let mut observer = server.peer(DEVICE);
    send(
        &mut observer,
        server.frame("savestatus", json!({"operationId":SAVE_ONE})),
    );
    let (status, _) = receive_until(&mut observer, "saveresult");
    assert_eq!(status["state"], "pending", "{status}");
    assert!(!server.worker.as_ref().unwrap().is_finished());
    assert_eq!(native_source(&layout, &key), "");
    release.send(()).unwrap();
    let deadline = Instant::now() + Duration::from_secs(15);
    while !server.worker.as_ref().unwrap().is_finished() {
        assert!(
            Instant::now() < deadline,
            "replacement never completed its admitted save"
        );
        std::thread::sleep(Duration::from_millis(20));
    }
    server.worker.take().unwrap().join().unwrap();
    assert_eq!(native_source(&layout, &key), source);
    assert!(!server.path.exists());
}

#[test]
fn a_status_request_while_a_dropped_save_still_prepares_is_pending_never_absent() {
    let (server, layout, key, mut peer) = publish_fixture();
    let (entered, parked) = std::sync::mpsc::channel();
    let (release, wait) = std::sync::mpsc::channel();
    *server.save_gate.lock().unwrap() = Some((entered, wait));
    let source = distinct(100_000, "p");
    for frame in server.save_frames(SAVE_ONE, "", &source) {
        send(&mut peer, frame);
    }
    parked.recv_timeout(Duration::from_secs(10)).unwrap();
    // The originator is gone while its save is still preparing on the serve.
    drop(peer);
    let mut again = server.peer(DEVICE);
    again
        .get_ref()
        .set_read_timeout(Some(Duration::from_secs(60)))
        .unwrap();
    for _ in 0..3 {
        send(
            &mut again,
            server.frame("savestatus", json!({"operationId":SAVE_ONE})),
        );
        let (result, _) = receive_until(&mut again, "saveresult");
        assert_eq!(result["state"], "pending", "{result}");
    }
    assert_eq!(native_source(&layout, &key), "");
    release.send(()).unwrap();
    // Once the preparation finishes the answer is final, and it is never "absent" on the way.
    let mut settled = Value::Null;
    for _ in 0..200 {
        send(
            &mut again,
            server.frame("savestatus", json!({"operationId":SAVE_ONE})),
        );
        let (result, _) = receive_until(&mut again, "saveresult");
        assert_ne!(result["state"], "absent", "{result}");
        if result["state"] != "pending" {
            settled = result;
            break;
        }
        std::thread::sleep(Duration::from_millis(50));
    }
    assert_eq!(settled["state"], "committed", "{settled}");
    assert_eq!(native_source(&layout, &key), source);
}

#[test]
fn a_save_reads_the_clock_after_its_snapshot_so_a_later_certificate_cannot_deny_it() {
    let (server, layout, key, _peer) = publish_fixture();
    let root = server.root.clone();
    let open: tmt_colab::page::save::SourceOpener = Arc::new(move || {
        tmt_colab::page::save::open_source(
            &root,
            support::decoder_config(env!("CARGO_BIN_EXE_tmt-colab").into()),
        )
    });
    let save = tmt_colab::page::save::Save {
        page: PAGE.into(),
        operation_id: SAVE_ONE.into(),
        base_sha256: tmt_colab_model::crypto::digest(b""),
        source: "<p>Late clock</p>".into(),
        attachments: None,
    };
    // The reading is taken now, and then another writer commits as the page's first publisher,
    // which issues the root-local certificate a few milliseconds after that reading. If the clock
    // were read before the snapshot, the snapshot would hold a certificate from the save's own
    // future and the save would be denied. Read after it, that certificate is simply not in the
    // snapshot, and preparation succeeds.
    let calls = std::cell::Cell::new(0);
    let prepared = tmt_colab::page::save::prepare(&open, &save, &|| {
        calls.set(calls.get() + 1);
        let reading = now();
        std::thread::sleep(Duration::from_millis(5));
        let small = prepare_write(&layout, &key, "<p>Someone else's edit</p>");
        tmt_colab::page::ipc::publish(&layout, &key, &small)
            .unwrap()
            .expect("the server answered");
        Ok(reading)
    });
    assert!(prepared.is_ok(), "{:?}", prepared.err());
    assert_eq!(calls.get(), 1, "the clock is read exactly once");
}

/// An installed layout `<root>/lib/tmt-colab/releases/<id>/tmt-colab` with a receipt per release.
fn install_layout(root: &std::path::Path, active: &str) -> PathBuf {
    let lib = root.join("lib/tmt-colab");
    for (id, version) in [("old", "0.0.0-running"), ("new", "9.9.9-installed")] {
        let dir = lib.join("releases").join(id);
        fs::create_dir_all(&dir).unwrap();
        fs::write(dir.join("tmt-colab"), b"binary").unwrap();
        fs::write(
            dir.join("receipt.json"),
            json!({"version": version}).to_string(),
        )
        .unwrap();
    }
    std::os::unix::fs::symlink(format!("releases/{active}"), lib.join("current")).unwrap();
    lib.join("releases/old/tmt-colab")
}

#[test]
fn serve_release_route_names_both_versions_only_when_the_install_moved() {
    for (active, stale) in [("old", false), ("new", true)] {
        let scratch = PathBuf::from(format!(
            "/tmp/tmt-2218-release-{}-{}",
            std::process::id(),
            NEXT.fetch_add(1, Ordering::Relaxed)
        ));
        fs::create_dir_all(&scratch).unwrap();
        let exe = install_layout(&scratch, active);
        let running = tmt_colab::serve_release::Running::at(&exe, "0.0.0-running").unwrap();
        let release = Arc::new(tmt_colab::serve_release::ServeRelease::new(Some(running)));
        let server = Running::start_with(Tunnels::PRODUCT, None, Some(Arc::clone(&release)));
        // Same admission as `/api/session`: no context and a non-owner are refused.
        let denied = server.request(&Running::get("/api/serve-release", ""));
        assert!(denied.starts_with("HTTP/1.1 403"), "{denied}");
        let mut nonowner: Value = serde_json::from_str(&context(DEVICE)).unwrap();
        nonowner["owner"] = false.into();
        let denied = server.request(&Running::get(
            "/api/serve-release",
            &format!("tmt-device-context: {nonowner}\r\n"),
        ));
        assert!(denied.starts_with("HTTP/1.1 403"), "{denied}");
        let reply = server.request(&Running::get(
            "/api/serve-release",
            &format!("{}\r\n", owner(DEVICE)),
        ));
        let (head, body) = reply.split_once("\r\n\r\n").unwrap();
        assert!(
            head.starts_with("HTTP/1.1 200") && head.contains("Content-Type: application/json")
        );
        let body: Value = serde_json::from_str(body).unwrap();
        if stale {
            assert_eq!(
                body,
                json!({"running":"0.0.0-running","installed":"9.9.9-installed"})
            );
        } else {
            assert_eq!(body, json!({"running":"0.0.0-running"}));
        }
        release.verification_failed("9.9.9-installed".into());
        let reply = server.request(&Running::get(
            "/api/serve-release",
            &format!("{}\r\n", owner(DEVICE)),
        ));
        let (_, body) = reply.split_once("\r\n\r\n").unwrap();
        let body: Value = serde_json::from_str(body).unwrap();
        if stale {
            assert_eq!(
                body,
                json!({"running":"0.0.0-running","installed":"9.9.9-installed","restartFailed":true})
            );
        } else {
            assert_eq!(body, json!({"running":"0.0.0-running"}));
        }
        // Reading it neither moves the install nor changes the served pages.
        assert!(
            scratch
                .join("lib/tmt-colab/releases/old/tmt-colab")
                .is_file()
        );
        // A POST is not a read.
        let post = server.request(&format!(
            "POST /api/serve-release HTTP/1.1\r\nHost: x\r\n{}\r\nContent-Length: 0\r\n\r\n",
            owner(DEVICE)
        ));
        assert!(!post.starts_with("HTTP/1.1 200"), "{post}");
        drop(server);
        let _ = fs::remove_dir_all(&scratch);
    }
}

#[test]
fn a_requested_compaction_runs_in_the_serve_for_the_local_cli_only_and_keeps_live_peers_and_source()
{
    use tmt_colab::{decoder::Decoder, page, publication::Outcome};
    let (server, layout, key, mut peer) = publish_fixture();
    let mut cursor = None;
    let mut last = String::new();
    for i in 0..3 {
        last = format!("<h1>Source {i}</h1>");
        let frozen = prepare_write(&layout, &key, &last);
        let published = page::ipc::publish(&layout, &key, &frozen).unwrap().unwrap();
        assert!(matches!(
            published.record.outcome,
            Outcome::Committed { .. }
        ));
        receive_batch(&server, &mut peer, 1, &mut cursor);
    }
    let body = format!(r#"{{"version":1,"page":"{PAGE}"}}"#);
    let db = layout.directory.join("space.db");
    let before = fs::read(&db).unwrap();
    // A forwarded browser context, or any device event, never combines a stream.
    for header in [
        format!("{}\r\n", owner(DEVICE)),
        "tmt-device-event: 1\r\n".into(),
    ] {
        let denied = server.event(page::compact_ipc::PATH, &header, &body);
        assert!(
            denied.contains("403") && denied.contains("COLAB_DENIED"),
            "{denied}"
        );
    }
    let wrong_method = server.request_with_timeout(
        &format!("GET {} HTTP/1.1\r\n\r\n", page::compact_ipc::PATH),
        support::DECODER_DEADLINE,
    );
    assert!(
        wrong_method.contains("COLAB_INPUT_INVALID"),
        "{wrong_method}"
    );
    for malformed in [
        "{}".to_owned(),
        body.replace(r#""version":1"#, r#""version":1,"agent":"x""#),
        body.replace(PAGE, "page"),
    ] {
        let refused = server.event(page::compact_ipc::PATH, "", &malformed);
        assert!(
            refused.contains("400") && refused.contains("COLAB_INPUT_INVALID"),
            "{refused}"
        );
    }
    let other_version = server.event(
        page::compact_ipc::PATH,
        "",
        &body.replace(r#""version":1"#, r#""version":2"#),
    );
    assert!(
        other_version.contains("409") && other_version.contains("COLAB_SERVER_MISMATCH"),
        "{other_version}"
    );
    assert_eq!(fs::read(&db).unwrap(), before, "a refusal changes nothing");

    let report = page::compact_ipc::request(&layout, PAGE).unwrap();
    assert!(report.compacted && report.skipped.is_none(), "{report:?}");
    assert!(report.merged_objects >= 3, "{report:?}");
    assert!(report.after.updates < report.before.updates, "{report:?}");
    let digest = tmt_colab_model::crypto::digest(last.as_bytes());
    let hex = digest
        .iter()
        .map(|byte| format!("{byte:02x}"))
        .collect::<String>();
    assert_eq!(report.source_sha256, hex);
    // The live peer is told of the checkpoint the combine stored: the stream, the namespace and
    // the sequence it covers, and nothing of the checkpoint itself.
    // (A browser that later needs the page revision learns the checkpoint through catch-up.)
    let (announced, _) = receive_until(&mut peer, "checkpoint");
    assert_eq!(announced["streamId"], report.by.as_str(), "{announced}");
    assert_eq!(announced["namespace"], "content", "{announced}");
    assert_eq!(announced["seq"], report.through.to_string(), "{announced}");
    assert!(announced.get("envelope").is_none(), "{announced}");
    let again = page::compact_ipc::request(&layout, PAGE).unwrap();
    assert!(!again.compacted, "{again:?}");
    assert_eq!(
        again.skipped,
        Some(page::compact::Skipped::NothingToCombine)
    );

    // The live peer survived (nothing more was announced for a combine that changed nothing), a
    // write after the combine reaches it, and the source is exact.
    peer.send(Message::Ping(vec![7].into())).unwrap();
    assert!(matches!(peer.read().unwrap(), Message::Pong(_)));
    last = "<h1>After the combine</h1>".into();
    let frozen = prepare_write(&layout, &key, &last);
    page::ipc::publish(&layout, &key, &frozen).unwrap().unwrap();
    receive_batch(&server, &mut peer, 1, &mut cursor);
    let store = Store::read(&layout).unwrap();
    let mut decoder = Decoder::with_config(support::decoder_config(
        env!("CARGO_BIN_EXE_tmt-colab").into(),
    ))
    .unwrap();
    assert_eq!(
        page::read(&store, &key, PAGE, &mut decoder).unwrap().source,
        last
    );
}

#[test]
fn the_automatic_combine_of_a_write_announces_its_checkpoint_to_live_peers() {
    use tmt_colab::{page, publication::Outcome};
    let (server, layout, key, mut peer) = publish_fixture();
    // The root-local stream combines itself once 50 updates sit after its last checkpoint.
    let writes = tmt_colab::page::compact::TRIGGER_UPDATES + 2;
    let mut announced = Vec::new();
    let mut broadcasts = 0;
    for i in 0..writes {
        let frozen = prepare_write(&layout, &key, &format!("<h1>Source {i}</h1>"));
        let published = page::ipc::publish(&layout, &key, &frozen).unwrap().unwrap();
        assert!(matches!(
            published.record.outcome,
            Outcome::Committed { .. }
        ));
        // The write's broadcast, and after it the checkpoint its combine stored. Each frame
        // releases its own credit, as a browser does.
        let mut broadcast = false;
        while !broadcast {
            let frame = receive(&mut peer);
            send(&mut peer, server.frame("ack", json!({"cursors":[]})));
            match frame["type"].as_str() {
                Some("broadcast") => {
                    broadcasts += 1;
                    broadcast = true;
                }
                Some("checkpoint") => announced.push((broadcasts, frame)),
                other => panic!("unexpected {other:?}"),
            }
        }
    }
    assert_eq!(announced.len(), 1, "one combine, one announcement");
    let (after_broadcasts, frame) = &announced[0];
    assert_eq!(frame["namespace"], "content", "{frame}");
    let seq: usize = frame["seq"].as_str().unwrap().parse().unwrap();
    assert_eq!(
        seq,
        tmt_colab::page::compact::TRIGGER_UPDATES,
        "it covers the stream up to the write that triggered it"
    );
    assert_eq!(
        *after_broadcasts, seq,
        "announced right after the update it stands at"
    );
}

#[test]
fn an_owner_device_asks_for_usage_and_a_combine_and_a_public_reader_cannot() {
    use tmt_colab::{decoder::Decoder, page, publication::Outcome};
    let (server, layout, key, mut peer) = publish_fixture();
    let mut cursor = None;
    for i in 0..3 {
        let frozen = prepare_write(&layout, &key, &format!("<h1>Source {i}</h1>"));
        let published = page::ipc::publish(&layout, &key, &frozen).unwrap().unwrap();
        assert!(matches!(
            published.record.outcome,
            Outcome::Committed { .. }
        ));
        receive_batch(&server, &mut peer, 1, &mut cursor);
    }
    send(&mut peer, server.frame("usage", json!({})));
    let (usage, _) = receive_until(&mut peer, "usageresult");
    assert!(usage["usage"]["updates"].as_u64().unwrap() >= 3, "{usage}");
    assert_eq!(usage["usage"]["updateLimit"], 200);
    assert!(usage.get("error").is_none(), "{usage}");

    send(&mut peer, server.frame("compact", json!({})));
    let (combined, before_reply) = receive_until(&mut peer, "compactresult");
    let report = &combined["report"];
    assert_eq!(report["compacted"], true, "{combined}");
    // The checkpoint reaches the asking device too, before the reply that says it was stored.
    assert!(
        before_reply
            .iter()
            .any(|frame| frame["type"] == "checkpoint" && frame["namespace"] == "content"),
        "{before_reply:?}"
    );
    assert_eq!(
        report["before"], usage["usage"],
        "the report starts where usage ended"
    );
    assert!(
        report["after"]["updates"].as_u64().unwrap()
            < report["before"]["updates"].as_u64().unwrap()
    );
    send(&mut peer, server.frame("usage", json!({})));
    let (after, _) = receive_until(&mut peer, "usageresult");
    assert_eq!(after["usage"], report["after"]);
    send(&mut peer, server.frame("compact", json!({})));
    let (again, _) = receive_until(&mut peer, "compactresult");
    assert_eq!(again["report"]["compacted"], false, "{again}");
    assert_eq!(again["report"]["skipped"], "nothing-to-combine");

    // The peer keeps receiving writes, and the source is exact.
    let last = "<h1>After the combine</h1>";
    let frozen = prepare_write(&layout, &key, last);
    page::ipc::publish(&layout, &key, &frozen).unwrap().unwrap();
    receive_batch(&server, &mut peer, 1, &mut cursor);
    let store = Store::read(&layout).unwrap();
    let mut decoder = Decoder::with_config(support::decoder_config(
        env!("CARGO_BIN_EXE_tmt-colab").into(),
    ))
    .unwrap();
    assert_eq!(
        page::read(&store, &key, PAGE, &mut decoder).unwrap().source,
        last
    );

    // A public reader can neither ask how full the page is nor combine it.
    server.publish();
    let session = server.reader_session();
    let mut reader = server.reader_peer(&session);
    let before = fs::read(layout.directory.join("space.db")).unwrap();
    for kind in ["usage", "compact"] {
        send(&mut reader, server.reader_frame(&session, kind, json!({})));
        assert_eq!(
            receive_until(&mut reader, "error").0["type"],
            "error",
            "{kind}"
        );
    }
    assert_eq!(fs::read(layout.directory.join("space.db")).unwrap(), before);
}

const REQUEST_LINK: &str = "20000000-0000-4000-8000-000000000001";
const REQUEST_DEVICE: &str = "30000000-0000-4000-8000-000000000001";
const LINK_ID: &str = "20000000-0000-4000-8000-000000000001";
const LINK_SEED_BYTES: [u8; 32] = [17; 32];
fn request_op(n: u64) -> String {
    format!("60000000-0000-4000-8000-{n:012x}")
}
/// The link device's own stream as a holder writes it: each request is a delta of its `own`
/// document, sealed as that device and appended in sequence.
struct RequestStream {
    device: String,
    key: SigningKey,
    updates: Vec<Vec<u8>>,
    previous: [u8; 32],
}
impl RequestStream {
    fn new() -> Self {
        Self::of(REQUEST_DEVICE.into(), SigningKey::from_bytes(&[19; 32]))
    }
    /// The empty stream of another device.
    fn of(device: String, key: SigningKey) -> Self {
        Self {
            device,
            key,
            updates: Vec::new(),
            previous: [0; 32],
        }
    }
    /// The same stream as another holder of its device has it now.
    fn as_held_by_another(&self) -> Self {
        Self {
            device: self.device.clone(),
            key: self.key.clone(),
            updates: self.updates.clone(),
            previous: self.previous,
        }
    }
    /// The `append` frame carrying one edit request, which the session's connection stores.
    fn request(
        &mut self,
        server: &Running,
        session: &Value,
        operation: &str,
        base: &str,
        source: &str,
        hunks: Option<Value>,
    ) -> Value {
        let mut record = json!({"version":1,"kind":"edit-request","operationId":operation,
            "baseSha256":sha(base.as_bytes()),"sourceSha256":sha(source.as_bytes()),"source":source});
        if let Some(hunks) = hunks {
            record["hunks"] = hunks;
        }
        self.record(server, session, "intents", operation, record)
    }
    fn record(
        &mut self,
        server: &Running,
        session: &Value,
        root: &str,
        operation: &str,
        record: Value,
    ) -> Value {
        use tmt_colab::decoder::{Decoder, Namespace, OwnRecord, UpdateBatch};
        let mut decoder = Decoder::with_config(support::decoder_config(
            env!("CARGO_BIN_EXE_tmt-colab").into(),
        ))
        .unwrap();
        let prior: Vec<&[u8]> = self.updates.iter().map(Vec::as_slice).collect();
        let update = decoder
            .prepare_own(
                UpdateBatch {
                    namespace: Namespace::Own,
                    baseline: &[],
                    updates: &prior,
                },
                &[OwnRecord {
                    root: root.into(),
                    key: operation.into(),
                    value: record,
                }],
                None,
            )
            .unwrap()
            .merged;
        let layout = Layout::existing(&server.root).unwrap().unwrap();
        let store = Store::read(&layout).unwrap();
        let head = store
            .owner_head(
                &server.space,
                &Keyring::read(&layout).unwrap().owner_public(),
            )
            .unwrap()
            .unwrap()
            .revision;
        let seq = self.updates.len() as u64 + 1;
        let envelope = object::seal(
            &object::Context {
                space: server.space.clone(),
                page: PAGE.into(),
                epoch: "1".into(),
                kind: "update".into(),
                namespace: "own".into(),
                author_device: self.device.clone(),
                membership_revision: head.to_string(),
                stream_seq: seq.to_string(),
                prev_hash: self.previous,
            },
            &[8; 32],
            &self.key,
            &update,
        )
        .unwrap();
        self.previous = envelope.hash().unwrap();
        self.updates.push(update);
        server.reader_frame(
            session,
            "append",
            json!({"streamId":self.device,"seq":seq.to_string(),
                "envelopeHash":values::encode_binary(&self.previous),
                "envelope":values::encode_binary(&envelope.to_bytes().unwrap())}),
        )
    }
}
impl Running {
    /// The state the serve recorded for an edit request, once it has.
    fn decision(&self, operation: &str) -> String {
        let deadline = Instant::now() + Duration::from_secs(30);
        loop {
            let state: Option<String> = self
                .oracle()
                .query_row(
                    "SELECT state FROM edit_decisions WHERE operation=?",
                    [operation],
                    |row| row.get(0),
                )
                .ok();
            if let Some(state) = state {
                return state;
            }
            assert!(Instant::now() < deadline, "no decision for {operation}");
            std::thread::sleep(Duration::from_millis(50));
        }
    }
}

#[test]
fn an_editor_links_edit_requests_are_saved_through_the_save_merge_and_decided_once() {
    let server = Running::start(Tunnels::PRODUCT);
    let session = server.link_session("editor");
    let mut link = server.reader_peer(&session);
    let layout = Layout::existing(&server.root).unwrap().unwrap();
    let key = Keyring::read(&layout).unwrap();
    let mut stream = RequestStream::new();
    let mut ask = |n: u64, base: &str, source: &str, hunks: Option<Value>| {
        let frame = stream.request(&server, &session, &request_op(n), base, source, hunks);
        send(&mut link, frame);
        assert_eq!(receive_until(&mut link, "receipt").0["type"], "receipt");
        server.decision(&request_op(n))
    };
    // A request from the page it was edited from is applied, signed by no link.
    assert_eq!(ask(1, "", FIVE, None), "applied");
    assert_eq!(native_source(&layout, &key), FIVE);
    let upper = "ONE\ntwo\nthree\nfour\nfive\n";
    assert_eq!(
        ask(2, FIVE, upper, Some(json!([hunk(1, "one\n", "ONE\n")]))),
        "applied"
    );
    assert_eq!(native_source(&layout, &key), upper);
    // From the older page, a change that does not overlap merges into the page as it is now...
    let last = "one\ntwo\nthree\nfour\nFIVE\n";
    assert_eq!(
        ask(3, FIVE, last, Some(json!([hunk(5, "five\n", "FIVE\n")]))),
        "applied"
    );
    let merged = "ONE\ntwo\nthree\nfour\nFIVE\n";
    assert_eq!(native_source(&layout, &key), merged);
    // ...and one whose text has moved is a conflict, as is a request with no hunks at all. Neither
    // writes anything.
    let moved = "uno\ntwo\nthree\nfour\nfive\n";
    assert_eq!(
        ask(4, FIVE, moved, Some(json!([hunk(1, "one\n", "uno\n")]))),
        "conflict"
    );
    assert_eq!(ask(5, FIVE, moved, None), "conflict");
    assert_eq!(native_source(&layout, &key), merged);
    let decided: i64 = server
        .oracle()
        .query_row("SELECT count(*) FROM edit_decisions", [], |row| row.get(0))
        .unwrap();
    assert_eq!(decided, 5);
}

#[test]
fn two_holders_of_one_editor_link_race_for_the_next_sequence_and_the_loser_sends_again() {
    let server = Running::start(Tunnels::PRODUCT);
    let session = server.link_session("editor");
    let mut first = server.reader_peer(&session);
    let layout = Layout::existing(&server.root).unwrap().unwrap();
    let key = Keyring::read(&layout).unwrap();
    // Two holders of the link write its one stream with the same key; both hold it as it was
    // and each seals sequence 1.
    let mut winner = RequestStream::new();
    let mut loser = RequestStream::new();
    let won = winner.request(&server, &session, &request_op(1), "", FIVE, None);
    let lost = loser.request(&server, &session, &request_op(2), "", "other\n", None);
    send(&mut first, won);
    assert_eq!(receive_until(&mut first, "receipt").0["type"], "receipt");
    assert_eq!(server.decision(&request_op(1)), "applied");
    // The second original at the taken sequence is refused, and refused alone: the stream is
    // not frozen, nothing of it is stored, and no decision exists for its request.
    send(&mut first, lost);
    assert_eq!(receive_until(&mut first, "error").0["code"], "CONFLICT");
    let frozen = |server: &Running| -> bool {
        server
            .oracle()
            .query_row(
                "SELECT frozen FROM streams WHERE stream=?",
                [REQUEST_DEVICE],
                |row| row.get(0),
            )
            .unwrap()
    };
    assert!(!frozen(&server), "a lost race froze the link's stream");
    let stored: i64 = server
        .oracle()
        .query_row(
            "SELECT count(*) FROM receipts WHERE stream=?",
            [REQUEST_DEVICE],
            |row| row.get(0),
        )
        .unwrap();
    assert_eq!(stored, 1);
    let decided: i64 = server
        .oracle()
        .query_row(
            "SELECT count(*) FROM edit_decisions WHERE operation=?",
            [request_op(2)],
            |row| row.get(0),
        )
        .unwrap();
    assert_eq!(decided, 0);
    // The loser learns the stream as it is now and sends again at the new head, from a new
    // connection: its request is stored in sequence and applied.
    let second = server.reopen_link_session(&session);
    let mut again = server.reader_peer(&second);
    let upper = "ONE\ntwo\nthree\nfour\nfive\n";
    let mut caught_up = winner.as_held_by_another();
    let retry = caught_up.request(
        &server,
        &second,
        &request_op(3),
        FIVE,
        upper,
        Some(json!([hunk(1, "one\n", "ONE\n")])),
    );
    send(&mut again, retry);
    assert_eq!(receive_until(&mut again, "receipt").0["type"], "receipt");
    assert_eq!(server.decision(&request_op(3)), "applied");
    assert_eq!(native_source(&layout, &key), upper);
    assert!(!frozen(&server));
}

#[test]
fn an_editor_links_door_and_hosted_devices_write_streams_of_their_own_and_both_requests_apply() {
    let server = Running::start(Tunnels::PRODUCT);
    let session = server.link_session("editor");
    let layout = Layout::existing(&server.root).unwrap().unwrap();
    let key = Keyring::read(&layout).unwrap();
    // The link's seed derives one device per transport; each holder signs its transport's stream.
    let (door, door_id) = server.derived_link_session(&session, LinkTransport::Door);
    let (hosted, hosted_id) = server.derived_link_session(&session, LinkTransport::Hosted);
    assert_ne!(door_id, hosted_id, "the transports share no stream");
    let signer = |transport| {
        tmt_colab_model::link::device_signer(&LINK_SEED_BYTES, &server.space, LINK_ID, transport)
            .unwrap()
    };
    let mut door_peer = server.reader_peer(&door);
    let mut hosted_peer = server.reader_peer(&hosted);
    let mut door_stream = RequestStream::of(door_id.clone(), signer(LinkTransport::Door));
    let mut hosted_stream = RequestStream::of(hosted_id.clone(), signer(LinkTransport::Hosted));
    // Each holder sends the next sequence of its own stream, which is sequence 1 of both: where
    // one stream would have forked, there are two, and both requests are applied.
    let upper = "ONE\ntwo\nthree\nfour\nfive\n";
    let first = door_stream.request(&server, &door, &request_op(1), "", FIVE, None);
    send(&mut door_peer, first);
    assert_eq!(
        receive_until(&mut door_peer, "receipt").0["type"],
        "receipt"
    );
    assert_eq!(server.decision(&request_op(1)), "applied");
    let second = hosted_stream.request(
        &server,
        &hosted,
        &request_op(2),
        FIVE,
        upper,
        Some(json!([hunk(1, "one\n", "ONE\n")])),
    );
    send(&mut hosted_peer, second);
    assert_eq!(
        receive_until(&mut hosted_peer, "receipt").0["type"],
        "receipt"
    );
    assert_eq!(server.decision(&request_op(2)), "applied");
    assert_eq!(native_source(&layout, &key), upper);
    for device in [&door_id, &hosted_id] {
        let (stored, frozen): (i64, i64) = server
            .oracle()
            .query_row(
                "SELECT (SELECT count(*) FROM receipts WHERE stream=?1),
                        (SELECT frozen FROM streams WHERE stream=?1)",
                [device],
                |row| Ok((row.get(0)?, row.get(1)?)),
            )
            .unwrap();
        assert_eq!((stored, frozen), (1, 0), "{device}");
    }
}

#[test]
fn a_second_original_at_a_taken_sequence_still_freezes_an_owner_devices_stream() {
    let server = Running::start(Tunnels::PRODUCT);
    let mut peer = server.peer(DEVICE);
    hello(&server, &mut peer, DEVICE);
    let (first, _, _) = server.append_payload(DEVICE, 1, [0; 32], b"first");
    send(&mut peer, first);
    assert_eq!(receive(&mut peer)["type"], "receipt");
    // The device signed two originals for one sequence: a fork, which freezes its stream.
    let (fork, _, _) = server.append_payload(DEVICE, 1, [0; 32], b"fork");
    send(&mut peer, fork);
    assert_eq!(receive_until(&mut peer, "error").0["code"], "CONFLICT");
    let frozen: bool = server
        .oracle()
        .query_row(
            "SELECT frozen FROM streams WHERE stream=?",
            [DEVICE],
            |row| row.get(0),
        )
        .unwrap();
    assert!(frozen);
}

#[test]
fn a_commenter_links_edit_request_is_refused_and_writes_nothing() {
    let server = Running::start(Tunnels::PRODUCT);
    let session = server.link_session("commenter");
    let mut link = server.reader_peer(&session);
    let layout = Layout::existing(&server.root).unwrap().unwrap();
    let key = Keyring::read(&layout).unwrap();
    let frame = RequestStream::new().request(
        &server,
        &session,
        &request_op(1),
        "",
        "<p>Asked by a commenter</p>\n",
        None,
    );
    send(&mut link, frame);
    assert_eq!(receive_until(&mut link, "receipt").0["type"], "receipt");
    assert_eq!(server.decision(&request_op(1)), "refused");
    assert_eq!(native_source(&layout, &key), "");
}

#[test]
fn a_request_whose_link_ends_before_it_is_decided_writes_nothing_and_ends_the_holders_session() {
    use tmt_colab::transitions::{Engine, LinkAction, OwnerAction, OwnerRequest};
    let server = Running::start(Tunnels::PRODUCT);
    let session = server.link_session("editor");
    let mut link = server.reader_peer(&session);
    let layout = Layout::existing(&server.root).unwrap().unwrap();
    let key = Keyring::read(&layout).unwrap();
    // Park the serve just as it starts to read the page for the request...
    let (entered, parked) = std::sync::mpsc::channel();
    let (release, wait) = std::sync::mpsc::channel();
    *server.save_gate.lock().unwrap() = Some((entered, wait));
    let frame = RequestStream::new().request(
        &server,
        &session,
        &request_op(1),
        "",
        "<p>Asked just before the link ended</p>\n",
        None,
    );
    send(&mut link, frame);
    parked.recv_timeout(Duration::from_secs(30)).unwrap();
    // ...end the link meanwhile...
    let mut store = Store::open(&layout).unwrap();
    let expected_revision = store
        .owner_head(&server.space, &key.owner_public())
        .unwrap()
        .unwrap()
        .revision;
    Engine::with_decoder_config(support::decoder_config(
        env!("CARGO_BIN_EXE_tmt-colab").into(),
    ))
    .unwrap()
    .apply(
        &mut store,
        &key,
        OwnerRequest {
            operation_id: "40000000-0000-4000-8000-000000000009",
            expected_revision,
            action: OwnerAction::Link(LinkAction::Remove {
                link_id: REQUEST_LINK,
            }),
            transport_digest: None,
            scope: None,
        },
        now(),
    )
    .unwrap();
    // ...and let it go on. The holder's session ends rather than waiting for an answer, and
    // the page keeps the text it had.
    release.send(()).unwrap();
    let deadline = Instant::now() + Duration::from_secs(30);
    loop {
        match link.read() {
            Ok(Message::Close(_)) | Err(_) => break,
            Ok(_) => assert!(Instant::now() < deadline, "the session did not end"),
        }
    }
    assert_eq!(native_source(&layout, &key), "");
    let applied: i64 = server
        .oracle()
        .query_row(
            "SELECT count(*) FROM edit_decisions WHERE state='applied'",
            [],
            |row| row.get(0),
        )
        .unwrap();
    assert_eq!(applied, 0);
}

#[test]
fn a_request_the_serve_could_get_no_answer_for_stays_undecided_until_a_later_try_settles_it() {
    // The clock fails at the first read of the request's link (before the save is prepared) and
    // at the second (when the prepared save is about to commit): neither is a refusal of the link.
    for reads_before_failure in [0, 1] {
        let server = Running::start(Tunnels::PRODUCT);
        let session = server.link_session("editor");
        let mut link = server.reader_peer(&session);
        let layout = Layout::existing(&server.root).unwrap().unwrap();
        let key = Keyring::read(&layout).unwrap();
        let mut stream = RequestStream::new();
        // Park the serve just as it starts to read the page for the request, so the failure
        // is armed after the append that carried the request was admitted.
        let (entered, parked) = std::sync::mpsc::channel();
        let (release, wait) = std::sync::mpsc::channel();
        *server.save_gate.lock().unwrap() = Some((entered, wait));
        let frame = stream.request(&server, &session, &request_op(1), "", FIVE, None);
        send(&mut link, frame);
        parked.recv_timeout(Duration::from_secs(30)).unwrap();
        server
            .clock_fault
            .store(reads_before_failure, Ordering::SeqCst);
        release.send(()).unwrap();
        assert_eq!(receive_until(&mut link, "receipt").0["type"], "receipt");
        let deadline = Instant::now() + Duration::from_secs(30);
        while server.clock_fault.load(Ordering::SeqCst) != -1 {
            assert!(
                Instant::now() < deadline,
                "the serve never failed its clock"
            );
            std::thread::sleep(Duration::from_millis(20));
        }
        std::thread::sleep(Duration::from_millis(500));
        let decided: i64 = server
            .oracle()
            .query_row("SELECT count(*) FROM edit_decisions", [], |row| row.get(0))
            .unwrap();
        assert_eq!(decided, 0, "a failed clock decided the request");
        assert_eq!(native_source(&layout, &key), "");
        // The next request on the page settles both, the first one applied rather than refused.
        let upper = "ONE\ntwo\nthree\nfour\nfive\n";
        let frame = stream.request(
            &server,
            &session,
            &request_op(2),
            FIVE,
            upper,
            Some(json!([hunk(1, "one\n", "ONE\n")])),
        );
        send(&mut link, frame);
        assert_eq!(receive_until(&mut link, "receipt").0["type"], "receipt");
        assert_eq!(server.decision(&request_op(1)), "applied");
        assert_eq!(server.decision(&request_op(2)), "applied");
        assert_eq!(native_source(&layout, &key), upper);
    }
}

#[test]
fn a_page_with_a_full_epoch_of_decisions_saves_no_further_request() {
    let server = Running::start(Tunnels::PRODUCT);
    let session = server.link_session("editor");
    let mut link = server.reader_peer(&session);
    let layout = Layout::existing(&server.root).unwrap().unwrap();
    let key = Keyring::read(&layout).unwrap();
    // The epoch already holds its most decisions.
    let mut oracle = server.oracle();
    oracle.busy_timeout(Duration::from_secs(10)).unwrap();
    let tx = oracle.transaction().unwrap();
    for n in 0..tmt_colab::store::EDIT_DECISIONS as u64 {
        tx.execute(
            "INSERT INTO edit_decisions(page,epoch,writer,operation,state) VALUES (?,?,?,?,?)",
            rusqlite::params![PAGE, "1", REQUEST_DEVICE, request_op(1000 + n), "applied"],
        )
        .unwrap();
    }
    tx.commit().unwrap();
    // A further request is neither saved nor decided, whatever the number of triggers.
    let mut stream = RequestStream::new();
    for n in 1..=2 {
        let frame = stream.request(&server, &session, &request_op(n), "", FIVE, None);
        send(&mut link, frame);
        assert_eq!(receive_until(&mut link, "receipt").0["type"], "receipt");
    }
    std::thread::sleep(Duration::from_millis(500));
    let held: i64 = server
        .oracle()
        .query_row(
            "SELECT count(*) FROM edit_decisions WHERE operation IN (?,?)",
            [request_op(1), request_op(2)],
            |row| row.get(0),
        )
        .unwrap();
    assert_eq!(held, 0);
    assert_eq!(native_source(&layout, &key), "", "a request was saved");
}

/// Owns only a newly created describe fixture directory until Running takes it.
struct DescribeRoot(Option<PathBuf>);
impl DescribeRoot {
    fn new() -> Self {
        use std::os::unix::fs::DirBuilderExt;
        let path = PathBuf::from(format!(
            "/tmp/tmt-describe-{}-{}",
            std::process::id(),
            NEXT.fetch_add(1, Ordering::Relaxed)
        ));
        fs::DirBuilder::new().mode(0o700).create(&path).unwrap();
        Self(Some(path))
    }
    fn path(&self) -> &std::path::Path {
        self.0.as_deref().unwrap()
    }
    fn into_path(mut self) -> PathBuf {
        self.0.take().unwrap()
    }
}
impl Drop for DescribeRoot {
    fn drop(&mut self) {
        if let Some(path) = self.0.take() {
            fs::remove_dir_all(path).unwrap();
        }
    }
}

fn describe_fixture(root: DescribeRoot) -> tmt_colab::Result<Running> {
    let layout = Layout::open(root.path())?;
    let key = Keyring::open(&layout)?;
    let space = key.space_id.clone();
    let registration = Arc::new(Mutex::new(Registration::with_decoder_config(
        Store::open(&layout)?,
        key,
        support::decoder_config(env!("CARGO_BIN_EXE_tmt-colab").into()),
    )?));
    let mount = MountSocket::bind(&layout, &space, Tunnels::PRODUCT)?
        .with_registration(&layout, Arc::clone(&registration))?;
    let path = mount.path.clone();
    let stop = Arc::new(AtomicBool::new(false));
    let flag = Arc::clone(&stop);
    let worker = Some(std::thread::spawn(move || mount.run(&flag).unwrap()));
    Ok(Running {
        save_gate: Arc::default(),
        save_gate_skip: Arc::default(),
        snapshot_gate: Arc::default(),
        replacement: Arc::default(),
        clock_fault: Arc::new(AtomicI32::new(-1)),
        registration,
        root: root.into_path(),
        path,
        space,
        stop,
        worker,
    })
}

#[test]
fn describe_fixture_removes_its_root_when_bind_fails() {
    let root = DescribeRoot::new();
    let path = root.path().to_path_buf();
    let layout = Layout::open(&path).unwrap();
    fs::write(layout.directory.join("door.sock"), b"occupied").unwrap();
    let error = describe_fixture(root).err();
    let leftover = path.exists();
    // The negative control must clean its own known root even when the owner fails this assertion.
    if leftover {
        fs::remove_dir_all(&path).unwrap();
    }
    assert!(matches!(
        error
            .as_ref()
            .and_then(|error| error.downcast_ref::<tmt_colab::socket::SocketFault>()),
        Some(tmt_colab::socket::SocketFault::Occupied(_))
    ));
    assert!(
        !leftover,
        "the failed bind left its fixture directory behind"
    );
}

#[test]
fn describe_adds_the_design_module_only_when_remote_admits_modules() {
    let running = describe_fixture(DescribeRoot::new()).unwrap();
    let body = |features: &str| -> Value {
        let answer = running.request(&Running::get(
            "/.tmt/remote/describe",
            &format!("tmt-describe: 1\r\n{features}tmt-mount: /r/abcdefghijklmnop/x/colab/\r\n"),
        ));
        assert!(answer.starts_with("HTTP/1.1 200"), "{answer}");
        serde_json::from_str(answer.split_once("\r\n\r\n").unwrap().1).unwrap()
    };
    // An older Remote sends no features: the exact primary-only answer.
    let old = body("");
    assert!(old.get("modules").is_none(), "{old}");
    for features in [
        "tmt-describe-features: modules\r\n",
        "tmt-describe-features: x, modules\r\n",
    ] {
        let new = body(features);
        assert_eq!(
            new["modules"],
            serde_json::json!([{
                "id":"design",
                "rootAppFamily":"/design",
                "rail":{"label":"Design","icon":"palette","path":"/design/","order":101},
                "menu":[],
                "settings":[],
                "entry":"/assets/colab-module.js"
            }])
        );
        let mut primary = new.clone();
        primary.as_object_mut().unwrap().remove("modules");
        assert_eq!(primary, old, "the primary is unchanged beside the extra");
    }
    assert!(
        body("tmt-describe-features: modulesx\r\n")
            .get("modules")
            .is_none()
    );
    // The busy path answers the same shape.
    let held = running.registration.lock().unwrap();
    assert_eq!(
        body("tmt-describe-features: modules\r\n")["modules"][0]["id"],
        "design"
    );
    assert!(body("").get("modules").is_none());
    drop(held);
}

#[test]
fn describe_keeps_navigation_without_unknown_counts_and_during_busy_catalog() {
    let running = describe_fixture(DescribeRoot::new()).unwrap();
    let layout = Layout::open(&running.root).unwrap();
    let callback = Running::get(
        "/.tmt/remote/describe",
        "tmt-describe: 1\r\ntmt-mount: /r/abcdefghijklmnop/x/colab/\r\n",
    );
    let answer = running.request(&callback);
    assert!(answer.starts_with("HTTP/1.1 200"), "{answer}");
    let body: Value = serde_json::from_str(answer.split_once("\r\n\r\n").unwrap().1).unwrap();
    assert_eq!(body["version"], 1);
    assert_eq!(
        body["needsYou"], 0,
        "empty catalog has a known zero, not missing evidence"
    );
    assert_eq!(body["rail"]["path"], "/");
    Store::open(&layout).unwrap().create_page(PAGE).unwrap();
    let answer = running.request(&callback);
    assert!(answer.starts_with("HTTP/1.1 200"), "{answer}");
    let body: Value = serde_json::from_str(answer.split_once("\r\n\r\n").unwrap().1).unwrap();
    assert_eq!(body["rail"]["label"], "Work");
    assert!(
        body.get("needsYou").is_none(),
        "unknown must never become zero"
    );
    assert_eq!(body["menu"][0]["path"], "/work/list");
    assert_eq!(body["menu"][0]["count"]["value"], 1);
    assert!(
        body.get("home").is_none(),
        "a page without a projected title has no card"
    );
    // The card's deep link is the owner's: it sends the app to the page's fragment target.
    let owner_header = format!("{}\r\n", owner(DEVICE));
    let link = running.request(&Running::get(&format!("/pages/{PAGE}"), &owner_header));
    assert!(link.starts_with("HTTP/1.1 200"), "{link}");
    assert!(link.contains(&format!("content=\"0;url=../#path=%2Fpages%2F{PAGE}\"")));
    for refused in [
        running.request(&Running::get(&format!("/pages/{PAGE}"), "")),
        running.request(&Running::get("/pages/not-a-page", &owner_header)),
    ] {
        assert!(refused.starts_with("HTTP/1.1 404"), "{refused}");
    }
    let held = running.registration.lock().unwrap();
    let answer = running.request(&callback);
    assert!(answer.starts_with("HTTP/1.1 200"), "{answer}");
    let body: Value = serde_json::from_str(answer.split_once("\r\n\r\n").unwrap().1).unwrap();
    assert_eq!(body["rail"]["label"], "Work");
    assert_eq!(body["menu"][0]["path"], "/work/list");
    assert_eq!(body["menu"][0]["label"], "All pages");
    assert_eq!(body["entry"], "/assets/colab-module.js");
    assert!(
        body["menu"][0].get("count").is_none(),
        "busy count is unknown"
    );
    assert!(
        body.get("needsYou").is_none(),
        "busy waiting count is unknown"
    );
    assert!(
        body.get("home").is_none(),
        "busy catalog discloses no cards"
    );
    drop(held);
    let answer = running.request(&callback);
    assert!(answer.starts_with("HTTP/1.1 200"), "{answer}");
    let body: Value = serde_json::from_str(answer.split_once("\r\n\r\n").unwrap().1).unwrap();
    assert_eq!(body["menu"][0]["count"]["value"], 1);
    let refused = running.request(&Running::get("/.tmt/remote/describe", ""));
    assert!(refused.starts_with("HTTP/1.1 400"));
    let registration = Arc::clone(&running.registration);
    assert!(
        std::thread::spawn(move || {
            let _held = registration.lock().unwrap();
            panic!("poison the registration to verify discovery remains refused");
        })
        .join()
        .is_err()
    );
    let refused = running.request(&callback);
    assert!(refused.starts_with("HTTP/1.1 503"), "{refused}");
    let body: Value = serde_json::from_str(refused.split_once("\r\n\r\n").unwrap().1).unwrap();
    assert_eq!(body["error"]["code"], "COLAB_UNAVAILABLE");
}

#[path = "socket/metadata.rs"]
mod metadata;

#[test]
fn storage_routes_refuse_forwarded_local_and_unpaired_browser_requests() {
    let server = Running::start(Tunnels::PRODUCT);
    let body = format!(r#"{{"version":1,"page":"{PAGE}","dryRun":true}}"#);
    for path in ["/.tmt/colab/local/storage", "/.tmt/colab/local/reclaim"] {
        let response = server.event(path, &format!("{}\r\n", owner(DEVICE)), &body);
        assert!(response.contains("403"), "{path}: {response}");
    }
    for path in ["/api/storage", "/api/storage/reclaim"] {
        let response = server.event(path, "tmt-device-context: malformed\r\n", &body);
        assert!(
            response.contains("403") || response.contains("400"),
            "{path}: {response}"
        );
    }
}

#[test]
fn storage_routes_allow_local_and_registered_owner_reads_and_safe_preview() {
    let (server, layout, key, mut peer) = publish_fixture();
    let frozen = prepare_write(&layout, &key, "<p>storage route source</p>");
    tmt_colab::page::ipc::publish(&layout, &key, &frozen)
        .unwrap()
        .unwrap();
    let mut cursor = None;
    receive_batch(&server, &mut peer, 1, &mut cursor);
    let body = format!(r#"{{"version":1,"page":"{PAGE}","dryRun":true}}"#);
    for (path, header) in [
        ("/.tmt/colab/local/storage", String::new()),
        ("/api/storage", format!("{}\r\n", owner(DEVICE))),
    ] {
        let response = server.event(path, &header, &body);
        assert!(response.starts_with("HTTP/1.1 200"), "{path}: {response}");
        let json: Value = serde_json::from_str(response.split_once("\r\n\r\n").unwrap().1).unwrap();
        assert_eq!(json["pageId"], PAGE);
        assert!(json["contentBytes"].as_u64().unwrap() > 0, "{json}");
    }
    let preview = tmt_colab::storage_ipc::reclaim(&layout, PAGE, true).unwrap();
    assert!(preview.dry_run);
    assert_eq!(preview.page, PAGE);
    assert_eq!(preview.freed.history, Some(0));
    let response = server.event(
        "/api/storage/reclaim",
        &format!("{}\r\n", owner(DEVICE)),
        &body,
    );
    assert!(response.starts_with("HTTP/1.1 200"), "{response}");
    let json: Value = serde_json::from_str(response.split_once("\r\n\r\n").unwrap().1).unwrap();
    assert_eq!(json["dryRun"], true);
    assert_eq!(json["page"], PAGE);
    // A previously valid owner loses both read and reclaim access on revocation.
    server
        .oracle()
        .execute(
            "UPDATE device_registrations SET revoked=1 WHERE device_id=?1",
            [DEVICE],
        )
        .unwrap();
    for path in ["/api/storage", "/api/storage/reclaim"] {
        let refused = server.event(path, &format!("{}\r\n", owner(DEVICE)), &body);
        assert!(
            refused.starts_with("HTTP/1.1 403"),
            "revoked {path}: {refused}"
        );
    }
}

#[test]
fn storage_reclaim_failure_returns_a_measured_error_to_owner_and_local_client() {
    let (server, layout, key, _peer) = publish_fixture();
    let body = local_management(
        &server,
        "40000000-0000-4000-8000-000000000098",
        1,
        "page.history",
        json!({"pageId": PAGE, "mode": "current"}),
    );
    management_response(
        &server,
        &server.event(tmt_colab::management::LOCAL_PATH, "", &body),
        "2",
    );
    let frozen = prepare_write(&layout, &key, "<p>preserve this source</p>");
    tmt_colab::page::ipc::publish(&layout, &key, &frozen)
        .unwrap()
        .unwrap();
    server.oracle().execute_batch("CREATE TRIGGER fail_storage_checkpoint BEFORE INSERT ON checkpoints BEGIN SELECT RAISE(ABORT, 'injected failure'); END;").unwrap();
    let request = format!(r#"{{"version":1,"page":"{PAGE}","dryRun":false}}"#);
    let response = server.event(
        "/api/storage/reclaim",
        &format!("{}\r\n", owner(DEVICE)),
        &request,
    );
    assert!(response.starts_with("HTTP/1.1 503"), "{response}");
    let value: Value = serde_json::from_str(response.split_once("\r\n\r\n").unwrap().1).unwrap();
    assert_eq!(value["error"]["code"], "COLAB_UNAVAILABLE");
    assert_eq!(value["freed"]["history"], 0);
    let report = tmt_colab::storage_ipc::reclaim(&layout, PAGE, false).unwrap();
    assert!(report.error.is_some());
    assert_eq!(report.freed.history, Some(0));
}

#[test]
fn storage_read_returns_charged_namespace_usage_to_owner_and_local_client() {
    use tmt_extension_objects::{
        Admit, AdmitInput, Budgets, Bus, Call, Caps, Checkpoint, Context, Counter, Decision,
        Disclosure, Frame, Offer, Operation, Outcome, ResultFrame, Success, Usage, Uuid4,
        negotiate,
    };
    let (probe, _passes) = std::sync::mpsc::channel();
    let server = Running::start_with_rekey_probe(Tunnels::PRODUCT, None, None, Some(probe));
    let layout = Layout::existing(&server.root).unwrap().unwrap();
    let key = Keyring::read(&layout).unwrap();
    server
        .oracle()
        .execute(
            "INSERT INTO epoch_secrets VALUES (?,?,?)",
            rusqlite::params![PAGE, format!("{:020}", 1), [8u8; 32].as_slice()],
        )
        .unwrap();
    let frozen = prepare_write(&layout, &key, "<p>storage usage</p>");
    tmt_colab::page::ipc::publish(&layout, &key, &frozen)
        .unwrap()
        .unwrap();
    let link = negotiate(Instant::now() + Duration::from_secs(3), || {
        Ok((
            server.connect(),
            Offer {
                host: "127.0.0.1:51234".into(),
                mount: "/r/fixture/x/colab/".into(),
                generation: Uuid4::parse("40000000-0000-4000-8000-000000000095").unwrap(),
            },
        ))
    })
    .unwrap();
    let bus = Bus::start(link, Budgets::contract(), Caps::contract(), None).unwrap();
    let remote = std::thread::spawn(move || {
        for turn in 0..3 {
            let Frame::Request(request) = bus
                .recv(Some(Instant::now() + Duration::from_secs(5)))
                .unwrap()
            else {
                panic!("usage request");
            };
            let Call::Usage(scope) = request.call else {
                panic!("namespace usage");
            };
            let usage = Usage {
                charged_bytes: 2048,
                entries: 1,
                active_uploads: 0,
                retained_identities: 0,
            };
            for (offset, boundary, disclosure) in [
                (1, Checkpoint::Acquire, None),
                (2, Checkpoint::Disclose, Some(Disclosure::Usage(usage))),
            ] {
                bus.send(&Frame::Admit(Admit {
                    generation: request.generation,
                    callback_id: Counter::new(turn * 2 + offset).unwrap(),
                    request_id: request.request_id,
                    boundary,
                    context: Context::LocalExtension,
                    operation: Operation {
                        input: AdmitInput::Usage(scope),
                        disclosure,
                    },
                }))
                .unwrap();
                let Frame::Admission(answer) = bus
                    .recv(Some(Instant::now() + Duration::from_secs(5)))
                    .unwrap()
                else {
                    panic!("admission reply");
                };
                assert_eq!(answer.decision, Decision::Allow);
            }
            bus.send(&Frame::Result(ResultFrame {
                generation: request.generation,
                request_id: request.request_id,
                method: Call::Usage(scope).method(),
                transfer_id: None,
                outcome: Outcome::Success(Success::Usage(usage)),
            }))
            .unwrap();
        }
    });
    let body = format!(r#"{{"version":1,"page":"{PAGE}","dryRun":false}}"#);
    let response = server.event("/api/storage", &format!("{}\r\n", owner(DEVICE)), &body);
    assert!(response.starts_with("HTTP/1.1 200"), "{response}");
    let value: Value = serde_json::from_str(response.split_once("\r\n\r\n").unwrap().1).unwrap();
    assert_eq!(value["attachmentsBytes"], 2048);
    assert!(value["unusedAttachmentBytes"].is_null());
    let row = tmt_colab::storage_ipc::read(&layout, PAGE, Duration::from_secs(2)).unwrap();
    assert_eq!(row.attachments_bytes, Some(2048));
    assert_eq!(
        row.total_bytes,
        Some(row.content_bytes + row.history_bytes + row.comments_bytes + 2048)
    );
    // The root-local storage CLI uses the live owner service for the same bounded usage.
    let _serve_lock = layout.serve_lock().unwrap();
    let core = server.root.join("storage-test-core");
    tmt_test_support::write_executable(
        &core,
        b"#!/bin/sh\ncat >/dev/null\nprintf '%s\\n' \"$TMT_COLAB_TEST_REPLY\"\n",
        0o700,
    )
    .unwrap();
    let reply = json!({"dataRoot": server.root}).to_string();
    let output = std::process::Command::new(env!("CARGO_BIN_EXE_tmt-colab"))
        .args(["storage", "--json"])
        .env_clear()
        .env("HOME", &server.root)
        .env("TMT_HOME", &server.root)
        .env("TMT_EXECUTABLE", &core)
        .env("TMT_COLAB_TEST_REPLY", reply)
        .env("PATH", "/usr/bin:/bin")
        .env("TMT_AGENT", "1")
        .env("BROWSER", "/usr/bin/false")
        .output()
        .unwrap();
    assert!(output.status.success(), "{output:?}");
    let cli: Value = serde_json::from_slice(&output.stdout).unwrap();
    let row = cli["pages"]
        .as_array()
        .unwrap()
        .iter()
        .find(|item| item["pageId"] == PAGE)
        .unwrap();
    assert_eq!(row["attachmentsBytes"], 2048, "{row}");
    remote.join().unwrap();
}

/// A fixture publication at the same boundary an older device would use.
fn hierarchy_fixture_action(layout: &Layout, key: &Keyring, page: &str, action: &str, body: Value) {
    use tmt_colab::{
        decoder::{Decoder, StructuredKind},
        page::{self, PublicationPreparation, StructuredAction},
    };
    let store = Store::read(layout).unwrap();
    let mut decoder = Decoder::with_config(support::decoder_config(
        env!("CARGO_BIN_EXE_tmt-colab").into(),
    ))
    .unwrap();
    let read = page::read_work(&store, key, page, &mut decoder).unwrap();
    let time = now();
    let prepared = page::prepare_structured_publication(
        &store,
        key,
        page,
        StructuredAction {
            kind: StructuredKind::Work,
            action,
            body: &body,
            expected_revision: Some(&read.revision),
            display_agent: None,
            operation_id: None,
        },
        &mut decoder,
        &|| Ok(time),
    )
    .unwrap();
    store.close().unwrap();
    let PublicationPreparation::Write(frozen) = prepared else {
        panic!("fixture must publish")
    };
    let mut store = Store::open(layout).unwrap();
    page::commit_publication(
        &mut store,
        key,
        frozen.job(),
        frozen.packet(),
        frozen.chain(),
        time,
    )
    .unwrap();
    store.close().unwrap();
}

#[test]
fn browser_subpages_nest_and_refusals_have_reasons_and_create_makes_no_orphan() {
    let (server, layout, key, mut peer) = work_fixture();
    let work = |peer: &mut _, number: u32, action: &str, body: Value| {
        let operation = format!("60000000-0000-4000-8000-{number:012}");
        work_action(&server, peer, &operation, action, body)
    };
    let parent = work(&mut peer, 101, "subpage.create", json!({"title":"Parent"}));
    let other = work(&mut peer, 102, "subpage.create", json!({"title":"Other"}));
    let parent = parent["childPage"].as_str().unwrap().to_owned();
    let other = other["childPage"].as_str().unwrap().to_owned();
    work(&mut peer, 103, "subpage.detach", json!({"pageId":parent}));
    work(&mut peer, 104, "subpage.detach", json!({"pageId":other}));
    hierarchy_fixture_action(
        &layout,
        &key,
        &parent,
        "subpage.attach",
        json!({"pageId":PAGE}),
    );
    // This page is a sub-page of `parent`, and still takes a sub-page of its own (#5820).
    let nested = work(&mut peer, 105, "subpage.attach", json!({"pageId":other}));
    assert_eq!(nested["state"], "committed", "{nested}");
    let loop_refused = work(&mut peer, 106, "subpage.attach", json!({"pageId":parent}));
    assert_eq!(loop_refused["reason"], "cycle", "{loop_refused}");
    // A racing writer closes a loop parent > this page > other > parent; the component is then
    // invalid and creation is refused before any page is made.
    hierarchy_fixture_action(
        &layout,
        &key,
        &other,
        "subpage.attach",
        json!({"pageId":parent}),
    );
    let before = page_ids(&layout, &key);
    let source = native_page(&layout, &key, PAGE);
    let listed = native_work(&layout, &key);
    let refused = work(&mut peer, 107, "subpage.create", json!({"title":"Another"}));
    assert_eq!(refused["state"], "rejected", "{refused}");
    assert_eq!(refused["code"], "COLAB_LINK_REFUSED", "{refused}");
    assert_eq!(refused["reason"], "invalid-hierarchy", "{refused}");
    assert!(refused.get("childPage").is_none(), "{refused}");
    assert_eq!(page_ids(&layout, &key), before);
    assert_eq!(native_work(&layout, &key), listed);
    let after = native_page(&layout, &key, PAGE);
    assert_eq!(after.source, source.source);
    assert_eq!(after.revision, source.revision);
    // If this operation made a page earlier, a later hierarchy refusal must still name it.
    let replay = work(&mut peer, 101, "subpage.create", json!({"title":"Parent"}));
    assert_eq!(replay["reason"], "invalid-hierarchy", "{replay}");
    assert_eq!(replay["childPage"], parent, "{replay}");
    assert_eq!(page_ids(&layout, &key), before);
    // Detach stays available to repair the loop.
    let repaired = work(&mut peer, 108, "subpage.detach", json!({"pageId":other}));
    assert_eq!(repaired["state"], "committed", "{repaired}");
}

/// A received frame as JSON: a binary chunk (#5876) reads as the text chunk's fields it carries.
fn frame_json(message: &tungstenite::Message) -> serde_json::Value {
    if let tungstenite::Message::Binary(bytes) = message {
        let hash = tmt_colab_model::values::encode_binary(&bytes[1..33]);
        let mut frame = serde_json::json!({
            "type": "chunk",
            "index": u32::from_be_bytes(bytes[33..37].try_into().unwrap()),
            "count": u32::from_be_bytes(bytes[37..41].try_into().unwrap()),
            "bytes": tmt_colab_model::values::encode_binary(&bytes[41..]),
        });
        frame[if bytes[0] == 0 {
            "envelopeHash"
        } else {
            "statementHash"
        }] = hash.into();
        return frame;
    }
    serde_json::from_str(message.to_text().unwrap()).unwrap()
}

#[test]
fn a_held_page_list_answers_when_a_page_changes_and_refuses_past_its_cap() {
    let server = Running::start(Tunnels::PRODUCT);
    server
        .oracle()
        .execute(
            "INSERT INTO epoch_secrets(page,epoch,secret) VALUES (?, '00000000000000000001', ?)",
            rusqlite::params![PAGE, [8u8; 32].as_slice()],
        )
        .unwrap();
    let header = format!("{}\r\n", owner(DEVICE));
    let body = |raw: &str| -> Value {
        assert!(raw.starts_with("HTTP/1.1 200"), "{raw}");
        serde_json::from_str(raw.split_once("\r\n\r\n").unwrap().1).unwrap()
    };
    let held = |token: &str| {
        server.request_with_timeout(
            &Running::get(&format!("/api/pages/after/{token}"), &header),
            Duration::from_secs(15),
        )
    };
    let share = |revision: u64, mode: &str| {
        let event = management_body(
            &server,
            &format!("91000000-0000-4000-8000-{revision:012}"),
            revision,
            "page.share",
            json!({"pageId":PAGE,"mode":mode}),
            DEVICE,
            now(),
        );
        let raw = server.event(tmt_colab::management::PATH, &header, &event);
        assert!(raw.starts_with("HTTP/1.1 200"), "{raw}");
    };
    let first = body(&server.request(&Running::get("/api/pages", &header)));
    let token = first["listToken"].as_str().unwrap().to_owned();
    assert_eq!(token.len(), 64);
    let revision = first["pages"][0]["revision"].as_str().unwrap().to_owned();
    assert!(revision.starts_with("v1:"), "{revision}");
    // The page's content revision (#6179): 64 hex digits, moved only by the page's own content.
    let content = first["pages"][0]["contentRevision"]
        .as_str()
        .unwrap()
        .to_owned();
    assert!(
        content.len() == 64
            && content
                .bytes()
                .all(|b| b.is_ascii_hexdigit() && !b.is_ascii_uppercase()),
        "{content}"
    );
    // A non-owner or malformed read is refused before it waits.
    assert!(
        server
            .request(&Running::get(&format!("/api/pages/after/{token}"), ""))
            .starts_with("HTTP/1.1 403")
    );
    assert!(
        server
            .request(&Running::get("/api/pages/after/NOT-A-TOKEN", &header))
            .starts_with("HTTP/1.1 404")
    );

    // A change while the read waits answers it at once with the new list and the page's new revision.
    let started = std::time::Instant::now();
    let changed = std::thread::scope(|scope| {
        let waiting = scope.spawn(|| held(&token));
        std::thread::sleep(Duration::from_millis(500));
        share(1, "link");
        waiting.join().unwrap()
    });
    assert!(started.elapsed() < Duration::from_secs(5));
    let changed = body(&changed);
    let next = changed["listToken"].as_str().unwrap().to_owned();
    assert_ne!(next, token);
    assert_eq!(changed["pages"][0]["sharing"], "link");
    assert_ne!(changed["pages"][0]["revision"].as_str().unwrap(), revision);
    // A share is a membership change: the revision moves, the content revision does not, so a
    // follower keeps the docs it read (#6179).
    assert_eq!(changed["pages"][0]["contentRevision"], content.as_str());

    // A write through another store connection (a CLI write under the serve's lifecycle lock, or
    // a worker's own handle) answers a waiting read too: the idle check's write generation moves
    // with SQLite's data_version, not only with the serve connection's own changes (#6177).
    let idle = body(&server.request(&Running::get("/api/pages", &header)))["listToken"]
        .as_str()
        .unwrap()
        .to_owned();
    assert_eq!(idle, next);
    let started = std::time::Instant::now();
    let elsewhere = std::thread::scope(|scope| {
        let waiting = scope.spawn(|| held(&next));
        std::thread::sleep(Duration::from_millis(500));
        server
            .oracle()
            .execute(
                "INSERT INTO pages(page,epoch) VALUES ('10000000-0000-4000-8000-0000000061a7','1')",
                [],
            )
            .unwrap();
        waiting.join().unwrap()
    });
    assert!(started.elapsed() < Duration::from_secs(5));
    let elsewhere = body(&elsewhere);
    assert_ne!(elsewhere["listToken"].as_str().unwrap(), next);
    let next = elsewhere["listToken"].as_str().unwrap().to_owned();
    let row = |list: &Value| {
        list["pages"]
            .as_array()
            .unwrap()
            .iter()
            .find(|row| row["pageId"] == PAGE)
            .unwrap()
            .clone()
    };
    assert_eq!(row(&elsewhere)["contentRevision"], content.as_str());

    // Four reads wait at once; a fifth is refused with CAPACITY, never queued. One change
    // answers the four.
    std::thread::scope(|scope| {
        let waiting: Vec<_> = (0..4).map(|_| scope.spawn(|| held(&next))).collect();
        std::thread::sleep(Duration::from_millis(500));
        let refused = held(&next);
        assert!(refused.starts_with("HTTP/1.1 503"), "{refused}");
        assert_eq!(
            refused.split_once("\r\n\r\n").unwrap().1,
            "{\"code\":\"CAPACITY\"}"
        );
        share(2, "public");
        for read in waiting {
            assert_ne!(body(&read.join().unwrap())["listToken"], next.as_str());
        }
    });

    // Nothing changes: the read answers after its hold with the same token and no pages.
    let current = body(&server.request(&Running::get("/api/pages", &header)))["listToken"]
        .as_str()
        .unwrap()
        .to_owned();
    let started = std::time::Instant::now();
    let unchanged = body(&held(&current));
    assert!(started.elapsed() >= tmt_colab::limits::PAGE_LIST_HOLD);
    assert_eq!(unchanged, json!({"listToken":current,"unchanged":true}));

    // Clients that leave free their slots at once, not after the hold: four reads that go away,
    // then a fifth is still admitted (it answers unchanged after its hold, not CAPACITY).
    let request = Running::get(&format!("/api/pages/after/{current}"), &header);
    for _ in 0..4 {
        let mut left = server.connect();
        left.write_all(request.as_bytes()).unwrap();
        std::thread::sleep(Duration::from_millis(100));
        drop(left);
    }
    std::thread::sleep(tmt_colab::limits::PAGE_LIST_POLL * 3);
    let admitted = std::thread::scope(|scope| {
        let reads: Vec<_> = (0..4).map(|_| scope.spawn(|| held(&current))).collect();
        reads
            .into_iter()
            .map(|read| read.join().unwrap())
            .collect::<Vec<_>>()
    });
    for read in admitted {
        assert_eq!(body(&read), json!({"listToken":current,"unchanged":true}));
    }
}

#[test]
fn the_held_page_list_path_admits_exactly_the_vector_tokens() {
    let vector: Value =
        serde_json::from_str(include_str!("../../../contracts/vectors/page-list-v1.json")).unwrap();
    let server = Running::start(Tunnels::PRODUCT);
    // Without an owner context an admitted token is refused before any wait; a malformed one has no
    // route at all.
    for token in vector["listToken"]["valid"].as_array().unwrap() {
        let reply = server.request(&Running::get(
            &format!("/api/pages/after/{}", token.as_str().unwrap()),
            "",
        ));
        assert!(reply.starts_with("HTTP/1.1 403"), "{token}: {reply}");
    }
    for token in vector["listToken"]["invalid"].as_array().unwrap() {
        let reply = server.request(&Running::get(
            &format!("/api/pages/after/{}", token.as_str().unwrap()),
            "",
        ));
        assert!(reply.starts_with("HTTP/1.1 404"), "{token}: {reply}");
    }
}

/// A signed `page.new` (#5076): the space scope page and no revision.
fn new_page_body(server: &Running, id: &str, payload: Value, sender: &str, issued: u64) -> String {
    space_body(server, id, "page.new", payload, sender, issued)
}
/// A signed space-scoped management request with no revision.
fn space_body(
    server: &Running,
    id: &str,
    operation: &str,
    payload: Value,
    sender: &str,
    issued: u64,
) -> String {
    let payload = serde_json::to_vec(&payload).unwrap();
    let request = tmt_colab_model::auth::management_input(&tmt_colab_model::auth::Management {
        space: &server.space,
        page: tmt_colab_model::auth::SPACE_SCOPE_PAGE,
        expected_revision: "",
        operation_id: id,
        operation,
        payload: &payload,
        sender_device: sender,
        issued_at: issued,
        expires_at: issued + 60_000,
    })
    .unwrap();
    json!({"request":values::encode_binary(&request),"payload":values::encode_binary(&payload),
        "signature":values::encode_binary(&signing(sender).sign(&request).to_bytes())})
    .to_string()
}
fn read_page(server: &Running, page: &str) -> tmt_colab::page::Page {
    let layout = Layout::existing(&server.root).unwrap().unwrap();
    let key = Keyring::read(&layout).unwrap();
    let store = Store::read(&layout).unwrap();
    let mut decoder = tmt_colab::decoder::Decoder::with_config(support::decoder_config(
        env!("CARGO_BIN_EXE_tmt-colab").into(),
    ))
    .unwrap();
    tmt_colab::page::read(&store, &key, page, &mut decoder).unwrap()
}
fn page_exists(server: &Running, page: &str) -> bool {
    server
        .registration
        .lock()
        .unwrap()
        .page_epoch(page)
        .is_some()
}
fn owner_operations(server: &Running) -> i64 {
    server
        .oracle()
        .query_row("SELECT count(*) FROM owner_operations", [], |r| r.get(0))
        .unwrap()
}

#[test]
fn a_browser_new_page_seeds_work_fields_and_attaches_once() {
    let server = Running::start(Tunnels::PRODUCT);
    let header = format!("{}\r\n", owner(DEVICE));
    let id = |n: u8| format!("40000000-0000-4000-8000-0000000000{n:02x}");
    let page = |n| tmt_colab::subpage_create::new_page_id(&server.space, &id(n));
    let send = |n, mut fields: Value| {
        fields["pageId"] = json!(page(n));
        fields["title"] = json!("A < B");
        server.event(
            tmt_colab::management::PATH,
            &header,
            &new_page_body(&server, &id(n), fields, DEVICE, now()),
        )
    };
    let read = |n| {
        let layout = Layout::existing(&server.root).unwrap().unwrap();
        tmt_colab::page::read_work(
            &Store::read(&layout).unwrap(),
            &Keyring::read(&layout).unwrap(),
            &page(n),
            &mut tmt_colab::decoder::Decoder::with_config(support::decoder_config(
                env!("CARGO_BIN_EXE_tmt-colab").into(),
            ))
            .unwrap(),
        )
        .unwrap()
    };
    let created = send(1, json!({"team":"alpha"}));
    assert!(created.starts_with("HTTP/1.1 200"), "{created}");
    assert_eq!(read(1).fields["team"], "alpha");
    let before = owner_operations(&server);
    for (fields, code) in [
        (json!({"kind":"canvas"}), "INVALID"),
        (json!({"template":"starter","kind":"html"}), "INVALID"),
        (json!({"team":"Upper"}), "INVALID"),
        (json!({"owner":{"name":"x"}}), "INVALID"),
        (json!({"parentPageId":page(9)}), "INVALID"),
        (json!({"team":"alpha"}), "COLAB_TEAM_TAKEN"),
    ] {
        let refusal = send(2, fields);
        assert!(refusal.ends_with(code), "{refusal}");
        assert!(!page_exists(&server, &page(2)));
        assert_eq!(owner_operations(&server), before);
    }
    let agent = json!({"id":"30000000-0000-4000-8000-000000000001","name":"gui-6"});
    let payload = json!({"kind":"html","team":"beta","parentPageId":page(1),"owner":agent});
    for _ in 0..2 {
        let response = send(2, payload.clone());
        assert!(response.starts_with("HTTP/1.1 200"), "{response}");
        let result: Value =
            serde_json::from_str(response.split_once("\r\n\r\n").unwrap().1).unwrap();
        assert_eq!(result["pageId"], page(2));
        assert_eq!(result["parentAttached"], true);
        assert_eq!(read(1).children, [page(2)]);
        assert_eq!(read(2).fields["owner"], agent);
        assert_eq!(read(2).fields["team"], "beta");
        assert_eq!(
            read_page(&server, &page(2)).source,
            tmt_colab::subpage_create::child_source("A < B")
        );
        // One create and one parent publication, including after a replay.
        assert_eq!(owner_operations(&server), before + 2);
    }
}

#[test]
fn a_browser_new_page_starts_from_a_compiled_template_once_per_operation() {
    const OP: &str = "40000000-0000-4000-8000-0000000000a1";
    const NEXT_OP: &str = "40000000-0000-4000-8000-0000000000a2";
    let path = tmt_colab::management::PATH;
    let server = Running::start(Tunnels::PRODUCT);
    let header = format!("{}\r\n", owner(DEVICE));
    let page = tmt_colab::subpage_create::new_page_id(&server.space, OP);
    let payload = json!({"pageId":page,"title":"Week 43","template":"starter"});
    let body = new_page_body(&server, OP, payload.clone(), DEVICE, now());
    let before = owner_operations(&server);

    // Refusals write nothing: no context, another device's context, a bad signature, a payload
    // the template brings (source, layout) or that is not admitted, and a page ID the operation
    // does not name.
    let refused = |headers: &str, body: &str, code: &str| {
        let response = server.event(path, headers, body);
        assert!(response.ends_with(code), "{code}: {response}");
        assert!(!page_exists(&server, &page));
        assert_eq!(owner_operations(&server), before);
    };
    refused("", &body, "DENIED");
    refused(&format!("{}\r\n", owner(OTHER)), &body, "DENIED");
    let mut non_owner: Value = serde_json::from_str(&context(DEVICE)).unwrap();
    non_owner["owner"] = false.into();
    refused(
        &format!("tmt-device-context: {non_owner}\r\n"),
        &body,
        "DENIED",
    );
    let mut bad_signature: Value = serde_json::from_str(&body).unwrap();
    bad_signature["signature"] = values::encode_binary(&[0; 64]).into();
    refused(&header, &bad_signature.to_string(), "DENIED");
    let other_signer = new_page_body(&server, OP, payload.clone(), OTHER, now());
    refused(&header, &other_signer, "DENIED");
    for (field, value) in [
        ("template", json!("weekly")),
        ("template", json!("")),
        ("title", json!("")),
        ("title", json!("   ")),
        ("title", json!("a\nb")),
        ("title", json!("x".repeat(513))),
        (
            "pageId",
            json!(tmt_colab::subpage_create::new_page_id(
                &server.space,
                NEXT_OP
            )),
        ),
        ("pageId", json!(PAGE)),
        ("source", json!("<h1>Mine</h1>")),
        ("layout", json!({"kind":"full"})),
        ("creator", json!({"agent":"tmt-gui-lead"})),
    ] {
        let mut changed = payload.clone();
        changed[field] = value;
        refused(
            &header,
            &new_page_body(&server, OP, changed, DEVICE, now()),
            "INVALID",
        );
    }

    let response = server.event(path, &header, &body);
    assert!(response.starts_with("HTTP/1.1 200"), "{response}");
    let reply: Value = serde_json::from_str(response.split_once("\r\n\r\n").unwrap().1).unwrap();
    assert_eq!(reply["operationId"], OP);
    assert_eq!(reply["pageId"], page.as_str());
    let made = read_page(&server, &page);
    assert_eq!(made.title, "Week 43");
    // The starter's own source, block IDs fresh per copy, its questions unassigned.
    assert!(tmt_colab::templates::admits("starter", &made.source, None));
    assert!(!made.source.contains("data-agent=\""));
    assert_eq!(made.from_template, Some(json!({"name":"starter"})));
    assert_eq!(made.publisher_agent, None);
    let operations = owner_operations(&server);
    assert_eq!(operations, before + 1);

    // A replay answers with the same page and writes nothing; a new operation makes a new page.
    let replay = server.event(path, &header, &body);
    let replayed: Value = serde_json::from_str(replay.split_once("\r\n\r\n").unwrap().1).unwrap();
    assert_eq!(replayed["pageId"], page.as_str());
    assert_eq!(owner_operations(&server), operations);
    let next = tmt_colab::subpage_create::new_page_id(&server.space, NEXT_OP);
    let second = server.event(
        path,
        &header,
        &new_page_body(
            &server,
            NEXT_OP,
            json!({"pageId":next,"title":"Report","template":"report","project":"Ops"}),
            DEVICE,
            now(),
        ),
    );
    assert!(second.starts_with("HTTP/1.1 200"), "{second}");
    assert_ne!(next, page);
    assert_eq!(
        read_page(&server, &next).from_template,
        Some(json!({"name":"report"}))
    );
    // The page starts in the project the request names (#6707), and no template makes a page of
    // blocks in it, as `page create` does by default; a bad project name writes nothing.
    let projects_of = |page: &str| -> Vec<String> {
        let db = server.oracle();
        let mut query = db
            .prepare("SELECT project FROM page_projects WHERE page=? ORDER BY project")
            .unwrap();
        query
            .query_map([page], |r| r.get(0))
            .unwrap()
            .map(Result::unwrap)
            .collect()
    };
    assert_eq!(projects_of(&next), ["Ops"]);
    const BLANK_OP: &str = "40000000-0000-4000-8000-0000000000a4";
    let blank = tmt_colab::subpage_create::new_page_id(&server.space, BLANK_OP);
    let made = server.event(
        path,
        &header,
        &new_page_body(
            &server,
            BLANK_OP,
            json!({"pageId":blank,"title":"Notes","project":"Ops"}),
            DEVICE,
            now(),
        ),
    );
    assert!(made.starts_with("HTTP/1.1 200"), "{made}");
    let layout = Layout::existing(&server.root).unwrap().unwrap();
    let blocks = tmt_colab::page::read_blocks(
        &Store::read(&layout).unwrap(),
        &Keyring::read(&layout).unwrap(),
        &blank,
        &mut tmt_colab::decoder::Decoder::with_config(support::decoder_config(
            env!("CARGO_BIN_EXE_tmt-colab").into(),
        ))
        .unwrap(),
    );
    assert!(blocks.is_ok(), "a blank page is a page of blocks");
    assert_eq!(projects_of(&blank), ["Ops"]);
    const BAD_OP: &str = "40000000-0000-4000-8000-0000000000a5";
    let bad = tmt_colab::subpage_create::new_page_id(&server.space, BAD_OP);
    let operations = owner_operations(&server);
    let refused = server.event(
        path,
        &header,
        &new_page_body(
            &server,
            BAD_OP,
            json!({"pageId":bad,"title":"Bad","project":" spaced "}),
            DEVICE,
            now(),
        ),
    );
    assert!(refused.ends_with("INVALID"), "{refused}");
    assert!(!page_exists(&server, &bad));
    assert_eq!(owner_operations(&server), operations);

    // A revoked owner device is refused even with a valid signature, and nothing is made.
    server
        .oracle()
        .execute(
            "UPDATE device_registrations SET revoked=1 WHERE device_id=?",
            [DEVICE],
        )
        .unwrap();
    const REVOKED_OP: &str = "40000000-0000-4000-8000-0000000000a3";
    let revoked_page = tmt_colab::subpage_create::new_page_id(&server.space, REVOKED_OP);
    let operations = owner_operations(&server);
    let revoked = server.event(
        path,
        &header,
        &new_page_body(
            &server,
            REVOKED_OP,
            json!({"pageId":revoked_page,"title":"Late","template":"starter"}),
            DEVICE,
            now(),
        ),
    );
    assert!(
        revoked.starts_with("HTTP/1.1 403") && revoked.ends_with("DENIED"),
        "{revoked}"
    );
    assert!(!page_exists(&server, &revoked_page));
    assert_eq!(owner_operations(&server), operations);
}

#[test]
fn a_browser_new_page_copies_a_user_template_as_it_is_now() {
    use tmt_colab::{
        decoder::{Decoder, StructuredKind},
        page::{self, PublicationPreparation, StructuredAction},
        publication::{LocalWrite, WriteAction},
    };
    const TEMPLATE: &str = "00000000-0000-4000-8000-0000000000c1";
    const OP: &str = "40000000-0000-4000-8000-0000000000c2";
    let server = Running::start(Tunnels::PRODUCT);
    let layout = Layout::existing(&server.root).unwrap().unwrap();
    let key = Keyring::read(&layout).unwrap();
    let head: i64 = server
        .oracle()
        .query_row(
            "SELECT max(CAST(revision AS INTEGER)) FROM membership_log",
            [],
            |r| r.get(0),
        )
        .unwrap();
    let source = "<h1>Week</h1>\n<!-- rule: one row per merged item -->\n<p>Shipped</p>\n";
    let create = json!({"space":server.space,"page":TEMPLATE,"expectedRevision":head.to_string(),
        "operationId":"40000000-0000-4000-8000-0000000000c3","operation":"page.create",
        "payload":values::encode_binary(&serde_json::to_vec(&json!({"pageId":TEMPLATE,
            "title":"Weekly review","source":source,"layout":{"kind":"column"}})).unwrap())});
    let made = server.event(tmt_colab::management::LOCAL_PATH, "", &create.to_string());
    assert!(made.starts_with("HTTP/1.1 200"), "{made}");
    // Mark it as the template weekly-review, as `template save` does.
    let frozen = {
        let store = Store::read(&layout).unwrap();
        let mut decoder = Decoder::with_config(support::decoder_config(
            env!("CARGO_BIN_EXE_tmt-colab").into(),
        ))
        .unwrap();
        let revision = page::read(&store, &key, TEMPLATE, &mut decoder)
            .unwrap()
            .revision;
        let prepared = page::prepare_structured_publication(
            &store,
            &key,
            TEMPLATE,
            StructuredAction {
                kind: StructuredKind::Template,
                action: "template.set",
                body: &json!({"name":"weekly-review","description":"Shipped, open, risks"}),
                expected_revision: Some(&revision),
                display_agent: None,
                operation_id: None,
            },
            &mut decoder,
            &|| Ok(now()),
        )
        .unwrap();
        store.close().unwrap();
        match prepared {
            PublicationPreparation::Write(frozen) => frozen,
            PublicationPreparation::Noop { .. } => panic!("expected a write"),
        }
    };
    let body = LocalWrite {
        version: 2,
        action: WriteAction::Write,
        signed_job: frozen.job().clone(),
        packet: values::encode_binary(frozen.packet()),
        chain: values::encode_binary(frozen.chain()),
    }
    .to_json(&author_key(&frozen))
    .unwrap();
    let marked = server.event(page::ipc::PATH, "", &String::from_utf8(body).unwrap());
    assert!(marked.starts_with("HTTP/1.1 200"), "{marked}");

    let header = format!("{}\r\n", owner(DEVICE));
    let page_id = tmt_colab::subpage_create::new_page_id(&server.space, OP);
    let request = new_page_body(
        &server,
        OP,
        json!({"pageId":page_id,"title":"Week 43","template":"weekly-review"}),
        DEVICE,
        now(),
    );
    let response = server.event(tmt_colab::management::PATH, &header, &request);
    assert!(response.starts_with("HTTP/1.1 200"), "{response}");
    let copy = read_page(&server, &page_id);
    let template = read_page(&server, TEMPLATE);
    assert_eq!(copy.title, "Week 43");
    assert_eq!(copy.source, source);
    assert_eq!(copy.template, None);
    let from = copy.from_template.unwrap();
    assert_eq!(from["name"], "weekly-review");
    assert!(from["revision"].as_str().unwrap().starts_with("v1:"));
    assert_eq!(
        template.template,
        Some(json!({"name":"weekly-review","description":"Shipped, open, risks"}))
    );
}

#[test]
fn the_owner_lists_templates_and_sets_the_serving_machines_default() {
    let path = tmt_colab::management::PATH;
    let server = Running::start(Tunnels::PRODUCT);
    let header = format!("{}\r\n", owner(DEVICE));
    let list = |headers: &str| server.request(&Running::get("/api/templates", headers));
    let listed = |headers: &str| -> Value {
        let response = list(headers);
        assert!(response.starts_with("HTTP/1.1 200"), "{response}");
        serde_json::from_str(response.split_once("\r\n\r\n").unwrap().1).unwrap()
    };
    let refused = list("");
    assert!(refused.starts_with("HTTP/1.1 4"), "{refused}");
    let mut non_owner: Value = serde_json::from_str(&context(DEVICE)).unwrap();
    non_owner["owner"] = false.into();
    let refused = list(&format!("tmt-device-context: {non_owner}\r\n"));
    assert!(refused.starts_with("HTTP/1.1 4"), "{refused}");
    let first = listed(&header);
    assert_eq!(first["default"], "starter");
    assert_eq!(
        first["templates"].as_array().unwrap().len(),
        tmt_colab::templates::TEMPLATES.len()
    );

    let set = |id: &str, template: Value, sender: &str| {
        server.event(
            path,
            &header,
            &space_body(
                &server,
                id,
                "template.default",
                json!({"template":template}),
                sender,
                now(),
            ),
        )
    };
    let settings = || fs::read_to_string(server.root.join("colab/settings.json")).ok();
    let before = settings();
    for (template, code) in [(json!("weekly"), "INVALID"), (json!(""), "INVALID")] {
        let response = set("40000000-0000-4000-8000-0000000000e1", template, DEVICE);
        assert!(response.ends_with(code), "{response}");
        assert_eq!(settings(), before);
    }
    let response = set(
        "40000000-0000-4000-8000-0000000000e1",
        json!("report"),
        OTHER,
    );
    assert!(response.ends_with("DENIED"), "{response}");
    assert_eq!(settings(), before);
    let response = set(
        "40000000-0000-4000-8000-0000000000e2",
        json!("report"),
        DEVICE,
    );
    assert!(response.starts_with("HTTP/1.1 200"), "{response}");
    assert!(response.ends_with(r#""default":"report"}"#), "{response}");
    assert_eq!(listed(&header)["default"], "report");
    assert!(settings().unwrap().contains(r#""defaultTemplate""#));
    // Setting it again is the same change; none returns to starter.
    let again = set(
        "40000000-0000-4000-8000-0000000000e2",
        json!("report"),
        DEVICE,
    );
    assert!(again.starts_with("HTTP/1.1 200"), "{again}");
    let reset = set("40000000-0000-4000-8000-0000000000e3", Value::Null, DEVICE);
    assert!(reset.starts_with("HTTP/1.1 200"), "{reset}");
    assert_eq!(listed(&header)["default"], "starter");
}
