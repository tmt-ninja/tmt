#[path = "support/core_fixture.rs"]
mod core_fixture;
#[path = "support/process.rs"]
mod fixture_process;
#[path = "cli/question_metadata.rs"]
mod question_metadata;
#[path = "support/store_snapshot.rs"]
mod store_snapshot;
mod support;
#[path = "cli/user_templates.rs"]
mod user_templates;
use fixture_process::{FixtureCommand, OwnedChild};
use nix::{
    errno::Errno,
    sys::signal::{Signal, kill, killpg},
    unistd::Pid,
};
use serde_json::{Value, json};
use std::{
    fs,
    io::{BufRead, BufReader, Read, Write},
    os::unix::{
        fs::PermissionsExt,
        net::{UnixListener, UnixStream},
        process::CommandExt,
    },
    path::PathBuf,
    process::{Command, Stdio},
    sync::atomic::{AtomicUsize, Ordering},
    thread::{self, JoinHandle},
    time::{Duration, Instant},
};
const BINARY: &str = env!("CARGO_BIN_EXE_tmt-colab");
struct Pilot {
    root: PathBuf,
    response: String,
    child: Option<OwnedChild>,
    reader: Option<JoinHandle<()>>,
}
fn quote(s: &str) -> String {
    format!("'{}'", s.replace('\'', "'\\''"))
}
impl Pilot {
    /// The owner's root public key as a reader link prints it (`root`); it derives the space ID.
    fn owner_root(&self) -> String {
        let seed: [u8; 32] = fs::read(self.root.join("selected/colab/owner.key"))
            .unwrap()
            .try_into()
            .unwrap();
        tmt_colab_model::values::encode_binary(
            &ed25519_dalek::SigningKey::from_bytes(&seed)
                .verifying_key()
                .to_bytes(),
        )
    }
    fn new(reply: Option<&str>) -> Self {
        static NEXT: AtomicUsize = AtomicUsize::new(0);
        let root = std::env::temp_dir().join(format!(
            "tmt-847-cli-{}-{}",
            std::process::id(),
            NEXT.fetch_add(1, Ordering::Relaxed)
        ));
        fs::create_dir(&root).unwrap();
        let response = reply
            .map(str::to_owned)
            .unwrap_or_else(|| json!({"dataRoot":root.join("selected")}).to_string());
        let pilot = Self {
            root,
            response,
            child: None,
            reader: None,
        };
        core_fixture::link(&pilot.root, "core", core_fixture::Program::Core);
        // Creation now requires a stable creator. Individual unavailable/unknown controls remove
        // or replace this fixture observation explicitly; no host identity is consulted.
        fs::write(pilot.root.join("publisher"), json!({"identity":{"name":"Fixture agent","id":"50000000-0000-1000-8000-000000000001"}}).to_string()).unwrap();
        assert!(!pilot.root.join("calls").exists());
        pilot
    }
    /// A core stand-in that also answers Remote's `status --json`; everything else is the fixture core.
    fn door_core(&self, status: &str, delay: Option<u32>) -> PathBuf {
        let sleep = delay.map_or(String::new(), |s| format!("sleep {s}\n"));
        fs::write(
            self.root.join("door-status"),
            format!("{sleep}printf '%s\\n' {}\nexit 0\n", quote(status)),
        )
        .unwrap();
        core_fixture::link(&self.root, "core-door", core_fixture::Program::Door)
    }
    /// Creation's optional machine projection; ordinary support remains available to detect fallback.
    fn creation_core(&self, status: Option<&str>, delay: Option<u32>) -> PathBuf {
        let path = self.root.join("core-creation");
        let snapshot = status.map_or_else(
            || "exit 9\n".to_owned(),
            |status| {
                let sleep = delay.map_or(String::new(), |s| format!("sleep {s}\n"));
                let (body, exit) = status
                    .strip_prefix('!')
                    .map_or((status, 0), |body| (body, 1));
                format!("{sleep}printf '%s\\n' {}\nexit {exit}\n", quote(body))
            },
        );
        let script = format!(
            r#"#!/bin/sh
if [ "$1" = remote ]; then
printf '%s\n' "$*" >> {calls}
fi
case "$*" in
'remote status --machine --json')
{snapshot};;
'remote status --json')
printf '%s\n' {ordinary}
exit 0
;;
'remote members --json --limit 10')
printf '%s\n' '{{"members":[],"nextCursor":null}}'
exit 0
;;
esac
exec {core} "$@"
"#,
            calls = quote(self.root.join("creation-remote.calls").to_str().unwrap()),
            ordinary = quote(DOOR),
            core = quote(self.root.join("core").to_str().unwrap()),
        );
        tmt_test_support::write_executable(&path, script.as_bytes(), 0o700).unwrap();
        path
    }
    fn command_with_creation_door(&self, status: &str) -> Command {
        let mut cmd = self.command();
        cmd.env("TMT_EXECUTABLE", self.creation_core(Some(status), None));
        cmd
    }
    fn creation_calls(&self) -> Vec<String> {
        fs::read_to_string(self.root.join("creation-remote.calls"))
            .unwrap_or_default()
            .lines()
            .map(str::to_owned)
            .collect()
    }
    fn assert_creation_acquisitions(&self, count: usize) {
        let calls = self.creation_calls();
        assert_eq!(
            calls
                .iter()
                .filter(|s| *s == "remote status --machine --json")
                .count(),
            count,
            "{calls:?}"
        );
        assert!(
            calls.iter().all(|s| s == "remote status --machine --json"
                || s == "remote members --json --limit 10"
                || s.starts_with("remote launch ")),
            "unexpected call or fallback: {calls:?}"
        );
    }
    /// Wraps a core so `remote launch ...` answers `reply` with `exit`; everything else is delegated.
    /// Colab passes only a short target, so the answer needs no secret.
    fn with_launch(&self, core: &std::path::Path, exit: u32, reply: &str) -> PathBuf {
        static NEXT: AtomicUsize = AtomicUsize::new(0);
        let path = self.root.join(format!(
            "core-launch-{}",
            NEXT.fetch_add(1, Ordering::Relaxed)
        ));
        let script = format!(
            r#"#!/bin/sh
if [ "$1" = remote ] && [ "$2" = launch ]; then
printf '%s\n' "$*" >> {calls}
printf '%s\n' {reply}
exit {exit}
fi
exec {core} "$@"
"#,
            calls = quote(self.root.join("launch.calls").to_str().unwrap()),
            reply = quote(reply),
            core = quote(core.to_str().unwrap()),
        );
        tmt_test_support::write_executable(&path, script.as_bytes(), 0o700).unwrap();
        path
    }
    /// The `remote launch` arguments Colab passed to the wrapped core.
    fn launch_calls(&self) -> Vec<String> {
        fs::read_to_string(self.root.join("launch.calls"))
            .unwrap_or_default()
            .lines()
            .map(str::to_owned)
            .collect()
    }
    fn command_with_door(&self, status: &str) -> Command {
        let mut cmd = self.command();
        cmd.env("TMT_EXECUTABLE", self.door_core(status, None));
        cmd
    }
    fn command(&self) -> Command {
        let mut cmd = Command::new(BINARY);
        cmd.current_dir(&self.root)
            .env_clear()
            // Automatic browser effects are opt-in in fixtures, never a host opener.
            .env("CI", "1")
            .env("HOME", &self.root)
            .env("XDG_CONFIG_HOME", self.root.join("config"))
            .env("XDG_DATA_HOME", self.root.join("data"))
            .env("XDG_STATE_HOME", self.root.join("state"))
            .env("XDG_CACHE_HOME", self.root.join("cache"))
            .env("TMPDIR", &self.root)
            .env("TMT_HOME", self.root.join("selected"))
            .env("TMT_EXECUTABLE", self.root.join("core"))
            .env("TMT_COLAB_TEST_ROOT", &self.root)
            .env("TMT_COLAB_TEST_REPLY", &self.response)
            // A recording stub opener lives in `bin` (see `opener`); behind it only the guard's
            // failing stand-ins, so a real opener is unreachable and `Drop` fails a test that
            // reached one it did not install.
            .env("PATH", self.path());
        cmd
    }
    fn path(&self) -> std::ffi::OsString {
        let guard = core_fixture::opener_guard(&self.root);
        std::env::join_paths(
            std::iter::once(self.root.join("bin")).chain(std::env::split_paths(&guard)),
        )
        .unwrap()
    }
    /// A stand-in for the platform opener (`open` / `xdg-open`) that records each link it gets.
    fn opener(&self, exit: i32) {
        let name = if cfg!(target_os = "macos") {
            "open"
        } else {
            "xdg-open"
        };
        fs::create_dir_all(self.root.join("bin")).unwrap();
        let path = self.root.join("bin").join(name);
        tmt_test_support::write_executable(
            &path,
            format!(
                "#!/bin/sh\nprintf '%s\\n' \"$1\" >> {}\nexit {exit}\n",
                quote(self.root.join("opened").to_str().unwrap())
            )
            .as_bytes(),
            0o700,
        )
        .unwrap();
        assert!(!self.root.join("opened").exists());
    }
    fn opened(&self) -> Vec<String> {
        fs::read_to_string(self.root.join("opened"))
            .unwrap_or_default()
            .lines()
            .map(str::to_owned)
            .collect()
    }
    fn call(&self, args: &[&str]) -> Value {
        let output = self.command().args(args).output().unwrap();
        assert!(output.status.success(), "{args:?}: {output:?}");
        assert!(output.stderr.is_empty());
        assert!(!output.stdout.contains(&0x1b));
        serde_json::from_slice(&output.stdout).unwrap()
    }
    /// Read a fresh anchored range for publication scenarios that replace fixture source.
    /// Scenario assertions still exercise the real patch, decoder, commit and receipt.
    fn patch_args(&self, page: &str, flags: &[&str]) -> Vec<String> {
        let read = self.call(&["page", "read", page, "--json"]);
        let source = read["source"].as_str().unwrap();
        let lines = source.split_inclusive('\n').count().max(1);
        let mut args = vec![
            "page".into(),
            "patch".into(),
            page.into(),
            "--lines".into(),
            format!("1:{lines}"),
            "--range-sha256".into(),
            sha256_hex(source),
        ];
        args.extend(flags.iter().map(|value| (*value).to_owned()));
        args
    }
    fn patch_command(&self, page: &str) -> Command {
        let mut command = self.command();
        command.args(self.patch_args(page, &[]));
        command
    }
    fn patch_call(&self, page: &str, flags: &[&str]) -> Value {
        self.call(&borrowed(&self.patch_args(page, flags)))
    }
    fn start(&mut self) -> Value {
        self.start_with_stderr(Stdio::null())
    }
    /// `start`, with the serve's warnings written to `log`.
    fn start_logging(&mut self, log: &std::path::Path) -> Value {
        self.start_with_stderr(fs::File::create(log).unwrap().into())
    }
    fn start_with_stderr(&mut self, stderr: Stdio) -> Value {
        self.child = Some(
            self.command()
                .args(["serve", "--json"])
                .stdout(Stdio::piped())
                .stderr(stderr)
                .spawn_owned()
                .unwrap(),
        );
        let pipe = self.child.as_mut().unwrap().stdout.take().unwrap();
        let (tx, rx) = std::sync::mpsc::channel();
        self.reader = Some(thread::spawn(move || {
            let mut line = String::new();
            BufReader::new(pipe).read_line(&mut line).unwrap();
            let _ = tx.send(line);
        }));
        let line = rx.recv_timeout(Duration::from_secs(5)).unwrap();
        self.reader.take().unwrap().join().unwrap();
        assert!(!line.contains('\u{1b}'));
        serde_json::from_str(&line).unwrap()
    }
    fn stop(&mut self) {
        let child = self.child.as_mut().unwrap();
        let pid = Pid::from_raw(child.id() as i32);
        kill(pid, Signal::SIGTERM).unwrap();
        let deadline = Instant::now() + Duration::from_secs(3);
        loop {
            match child.try_wait().unwrap() {
                Some(status) => {
                    assert!(status.success());
                    break;
                }
                None => {
                    assert!(Instant::now() < deadline, "foreground process did not stop");
                    thread::sleep(Duration::from_millis(10));
                }
            }
        }
        self.child.take();
        assert_eq!(
            kill(pid, None),
            Err(Errno::ESRCH),
            "foreground process leaked"
        );
    }
}
impl Drop for Pilot {
    fn drop(&mut self) {
        drop(self.child.take());
        fixture_process::clean_root(&self.root);
        if let Some(reader) = self.reader.take() {
            reader.join().unwrap();
        }
        if !std::thread::panicking() {
            core_fixture::assert_no_open(&self.root);
        }
        fs::remove_dir_all(&self.root).unwrap();
    }
}

#[test]
fn fixture_process_guard_reaps_the_whole_group_on_panic_and_early_error() {
    for panic in [false, true] {
        let pilot = Pilot::new(None);
        let mut pids = None;
        let result =
            std::panic::catch_unwind(std::panic::AssertUnwindSafe(|| -> std::io::Result<()> {
                let child = Command::new("/bin/sh")
                    .args([
                        "-c",
                        "sleep 300 & echo $! > grandchild; trap 'wait; exit 0' TERM; wait",
                    ])
                    .current_dir(&pilot.root)
                    .stdout(Stdio::null())
                    .stderr(Stdio::null())
                    .spawn_owned()?;
                Serving::wait_for(&pilot.root.join("grandchild"), "\n");
                let grandchild = pid_file(&pilot, "grandchild");
                pids = Some((Pid::from_raw(child.id() as i32), grandchild));
                assert!(
                    fixture_process::residents(&pilot.root)
                        .unwrap()
                        .contains(&grandchild)
                );
                if panic {
                    panic!("fixture assertion unwind");
                }
                Err(std::io::Error::other("fixture early return"))
            }));
        assert!(if panic {
            result.is_err()
        } else {
            matches!(result, Ok(Err(_)))
        });
        let (child, grandchild) = pids.unwrap();
        assert_gone(child);
        assert_gone(grandchild);
        fixture_process::assert_empty(&pilot.root);
    }
}

#[test]
fn fixture_survivor_control_detects_a_removed_guard_without_harming_a_parallel_root() {
    let pilot = Pilot::new(None);
    let parallel = Pilot::new(None);
    let mut other = Command::new("/bin/sleep")
        .arg("300")
        .current_dir(&parallel.root)
        .stdout(Stdio::null())
        .stderr(Stdio::null())
        .spawn_owned()
        .unwrap();
    let child = Command::new("/bin/sleep")
        .arg("300")
        .current_dir(&pilot.root)
        .stdout(Stdio::null())
        .stderr(Stdio::null())
        .spawn_owned()
        .unwrap();
    let pid = Pid::from_raw(child.id() as i32);
    assert!(
        fixture_process::residents(&pilot.root)
            .unwrap()
            .contains(&pid),
        "the control process was not visible before guard removal"
    );
    // Remove the fixture guard, retaining a bare Child only for independent cleanup.
    let mut unguarded = child.without_guard();
    let failed = std::panic::catch_unwind(|| fixture_process::assert_empty(&pilot.root));
    unguarded
        .kill()
        .expect("sensitivity control could not kill its own child");
    unguarded
        .wait()
        .expect("sensitivity control could not reap its own child");
    let error = failed.expect_err("removing the guard did not fail the survivor assertion");
    let message = error
        .downcast_ref::<String>()
        .map(String::as_str)
        .or_else(|| error.downcast_ref::<&str>().copied())
        .unwrap_or("");
    assert!(message.contains("surviving processes"), "{message}");
    assert_gone(pid);
    assert!(
        other.try_wait().unwrap().is_none(),
        "cleanup signalled a parallel fixture"
    );
    assert!(
        !fixture_process::residents(&pilot.root)
            .unwrap()
            .contains(&Pid::from_raw(other.id() as i32))
    );
    drop(other);
    fixture_process::assert_empty(&parallel.root);
}

#[test]
fn fixture_guard_escalates_to_kill_when_term_is_ignored() {
    let pilot = Pilot::new(None);
    let child = Command::new("/bin/sh")
        .args(["-c", "trap '' TERM; echo ready > ready; exec sleep 300"])
        .current_dir(&pilot.root)
        .stdout(Stdio::null())
        .stderr(Stdio::null())
        .spawn_owned()
        .unwrap();
    let pid = Pid::from_raw(child.id() as i32);
    Serving::wait_for(&pilot.root.join("ready"), "ready");
    // The ignored disposition survives exec: SIGTERM cannot finish this group.
    drop(child);
    assert_gone(pid);
    fixture_process::assert_empty(&pilot.root);
}

#[test]
fn fixture_serving_and_detached_guards_stop_real_workers_when_an_assertion_unwinds() {
    for background in [false, true] {
        let pilot = Pilot::new(None);
        let mut door = None;
        let result = std::panic::catch_unwind(std::panic::AssertUnwindSafe(|| {
            let core = pilot.remote_core(Some(STOPPED), Serve::Wrapped);
            if background {
                let _stop = Detached(&pilot);
                let output = launcher(&pilot, &core, &["--no-open"]).output().unwrap();
                assert!(output.status.success(), "{output:?}");
                door = Some((
                    pid_file(&pilot, "serve.pid"),
                    pid_file(&pilot, "serve.grandchild"),
                ));
                panic!("background fixture assertion unwind");
            } else {
                let serving = Serving::start(&pilot, core, &["--json"]);
                assert_eq!(serving.ready()["state"], "mounted");
                door = Some((
                    pid_file(&pilot, "serve.pid"),
                    pid_file(&pilot, "serve.grandchild"),
                ));
                panic!("foreground fixture assertion unwind");
            }
        }));
        assert!(result.is_err());
        let (remote, grandchild) = door.unwrap();
        assert_gone(remote);
        assert_gone(grandchild);
        fixture_process::assert_empty(&pilot.root);
    }
}

#[test]
fn fixture_detached_stop_failure_cleans_the_worker_and_fails_the_test_loudly() {
    let pilot = Pilot::new(None);
    let core = pilot.remote_core(Some(STOPPED), Serve::Wrapped);
    let output = launcher(&pilot, &core, &["--no-open"]).output().unwrap();
    assert!(output.status.success(), "{output:?}");
    let remote = pid_file(&pilot, "serve.pid");
    let grandchild = pid_file(&pilot, "serve.grandchild");
    // The owner stop cannot discover its storage root once its Core stand-in is unavailable.
    fs::remove_file(pilot.root.join("core")).unwrap();
    let failed = std::panic::catch_unwind(std::panic::AssertUnwindSafe(|| drop(Detached(&pilot))));
    let error = failed.expect_err("a failed detached stop was ignored");
    let message = error
        .downcast_ref::<String>()
        .map(String::as_str)
        .or_else(|| error.downcast_ref::<&str>().copied())
        .unwrap_or("");
    assert!(
        message.contains("detached fixture stop failed"),
        "{message}"
    );
    assert_gone(remote);
    assert_gone(grandchild);
    fixture_process::assert_empty(&pilot.root);
}
#[test]
fn help_and_invalid_core_fail_without_creating_application_state() {
    let pilot = Pilot::new(None);
    let short = pilot.command().args(["serve", "-h"]).output().unwrap();
    let long = pilot.command().args(["help", "serve"]).output().unwrap();
    assert!(short.status.success() && long.status.success());
    assert_eq!(short.stdout, long.stdout);
    assert!(String::from_utf8_lossy(&short.stdout).contains("door.sock"));
    // There is no TCP listener to configure any more.
    for args in [["serve", "--bind", "0.0.0.0"], ["serve", "--port", "0"]] {
        assert!(
            !pilot
                .command()
                .args(args)
                .output()
                .unwrap()
                .status
                .success()
        );
    }
    let invalid = pilot
        .command()
        .args(["serve", "--port", "65536", "--json"])
        .output()
        .unwrap();
    assert!(!invalid.status.success() && invalid.stderr.is_empty());
    assert_eq!(
        serde_json::from_slice::<Value>(&invalid.stdout).unwrap()["error"]["code"],
        "COLAB_INPUT_INVALID"
    );
    for supplied in [None, Some("relative-core")] {
        let mut cmd = pilot.command();
        match supplied {
            None => {
                cmd.env_remove("TMT_EXECUTABLE");
            }
            Some(path) => {
                cmd.env("TMT_EXECUTABLE", path);
            }
        }
        let output = cmd.args(["serve", "--json"]).output().unwrap();
        assert!(!output.status.success());
        assert_eq!(
            serde_json::from_slice::<Value>(&output.stdout).unwrap()["error"]["code"],
            "COLAB_UNAVAILABLE"
        );
        assert!(output.stderr.is_empty());
    }
    assert!(!pilot.root.join("calls").exists());
    assert!(!pilot.root.join("selected").exists());
    for (reply, code) in [
        ("{}", "COLAB_UNAVAILABLE"),
        ("{\"dataRoot\":\"relative\"}", "COLAB_ROOT_INVALID"),
        (
            "{\"error\":{\"code\":\"API_OPERATION_UNKNOWN\"}}",
            "COLAB_UNAVAILABLE",
        ),
    ] {
        let bad = Pilot::new(Some(reply));
        let output = bad.command().args(["spaces", "--json"]).output().unwrap();
        assert!(!output.status.success());
        assert_eq!(
            serde_json::from_slice::<Value>(&output.stdout).unwrap()["error"]["code"],
            code
        );
        assert!(!bad.root.join("selected").exists());
    }
}
#[test]
fn listing_is_read_only_and_foreground_shutdown_releases_state_and_sockets_twice() {
    for _ in 0..2 {
        let mut pilot = Pilot::new(None);
        assert_eq!(pilot.call(&["spaces", "--json"]), json!({"spaces":[]}));
        assert!(!pilot.root.join("selected").exists());
        let descriptor = pilot.start();
        let id = descriptor["spaceId"].as_str().unwrap();
        assert_eq!(
            fs::read_to_string(pilot.root.join("calls")).unwrap(),
            "api\napi\n"
        );
        assert_eq!(
            serde_json::from_slice::<Value>(&fs::read(pilot.root.join("input")).unwrap()).unwrap(),
            json!({"version":1,"operation":"storage.root","input":{}})
        );
        // The descriptor names the socket under the resolved data root.
        let path = fs::canonicalize(&pilot.root)
            .unwrap()
            .join("selected/colab/door.sock");
        assert_eq!(descriptor["socket"], path.to_str().unwrap());
        assert_eq!(descriptor["state"], "mounted");
        assert_eq!(
            fs::metadata(&path).unwrap().permissions().mode() & 0o777,
            0o600
        );
        let mut socket = UnixStream::connect(&path).unwrap();
        socket
            .set_read_timeout(Some(Duration::from_secs(2)))
            .unwrap();
        socket
            .write_all(b"GET / HTTP/1.1\r\nHost: 127.0.0.1:1\r\n\r\n")
            .unwrap();
        let mut page = String::new();
        socket.read_to_string(&mut page).unwrap();
        assert!(page.starts_with("HTTP/1.1 200") && page.contains("Reopen the page to try again."));
        assert!(!page.contains("tmt remote pair"));
        assert_eq!(
            fs::read_to_string(pilot.root.join("calls")).unwrap(),
            "api\napi\n",
            "door invoked core"
        );
        assert_eq!(
            pilot.call(&["spaces", "--json"]),
            json!({"spaces":[{"spaceId":id,"backend":"local","running":true}]})
        );
        let duplicate = pilot.command().args(["serve", "--json"]).output().unwrap();
        assert!(!duplicate.status.success());
        assert_eq!(
            serde_json::from_slice::<Value>(&duplicate.stdout).unwrap()["error"]["code"],
            "COLAB_ALREADY_SERVING"
        );
        let owner = pilot.root.join("selected/colab/owner.key");
        let saved = fs::read(&owner).unwrap();
        pilot.stop();
        assert!(!path.exists(), "socket left behind");
        assert!(UnixStream::connect(&path).is_err(), "listener leaked");
        assert_eq!(
            pilot.call(&["spaces", "--json"]),
            json!({"spaces":[{"spaceId":id,"backend":"local","running":false}]})
        );
        assert_eq!(fs::read(owner).unwrap(), saved);
        assert_eq!(
            fs::read_dir(pilot.root.join("selected")).unwrap().count(),
            1,
            "created core files"
        );
    }
}

#[test]
fn only_a_stale_own_socket_is_replaced_and_long_paths_refuse() {
    let mut pilot = Pilot::new(None);
    let directory = pilot.root.join("selected/colab");
    fs::create_dir_all(&directory).unwrap();
    fs::set_permissions(&directory, fs::Permissions::from_mode(0o700)).unwrap();
    let path = directory.join("door.sock");
    // A non-socket at the path is never removed.
    fs::write(&path, b"keep").unwrap();
    let output = pilot.command().args(["serve", "--json"]).output().unwrap();
    assert!(!output.status.success() && output.stderr.is_empty());
    let error: Value = serde_json::from_slice(&output.stdout).unwrap();
    assert_eq!(error["error"]["code"], "COLAB_STATE_UNSAFE");
    assert_eq!(fs::read(&path).unwrap(), b"keep");
    fs::remove_file(&path).unwrap();
    // A socket left by an earlier serve is replaced, and removed on exit.
    drop(UnixListener::bind(&path).unwrap());
    assert!(path.exists());
    pilot.start();
    assert!(UnixStream::connect(&path).is_ok());
    pilot.stop();
    assert!(!path.exists());
    // A data root too deep for a Unix socket path refuses with the path named.
    let deep = pilot.root.join("d".repeat(60)).join("e".repeat(40));
    fs::create_dir_all(&deep).unwrap();
    let long = Pilot::new(Some(&json!({ "dataRoot": deep }).to_string()));
    let output = long.command().args(["serve", "--json"]).output().unwrap();
    assert!(!output.status.success());
    let error: Value = serde_json::from_slice(&output.stdout).unwrap();
    assert_eq!(error["error"]["code"], "COLAB_SOCKET_PATH_TOO_LONG");
    assert!(
        error["error"]["message"]
            .as_str()
            .unwrap()
            .contains("door.sock")
    );
}

#[test]
fn invalid_explicit_app_path_fails_before_creating_state() {
    let pilot = Pilot::new(None);
    for directory in [pilot.root.join("missing"), PathBuf::from("relative")] {
        let output = pilot
            .command()
            .args(["serve", "--json", "--app-dir"])
            .arg(directory)
            .output()
            .unwrap();
        assert!(!output.status.success() && output.stderr.is_empty());
        let error: Value = serde_json::from_slice(&output.stdout).unwrap();
        assert_eq!(error["error"]["code"], "COLAB_APP_UNAVAILABLE");
        assert!(
            error["error"]["message"]
                .as_str()
                .unwrap()
                .contains(tmt_colab::assets::BUILD_HINT)
        );
        assert!(!pilot.root.join("selected").exists());
    }
}

#[test]
fn package_version_exits_without_core_or_state_access() {
    for flag in ["--version", "-V"] {
        let output = Command::new(BINARY).env_clear().arg(flag).output().unwrap();
        assert!(output.status.success());
        assert!(output.stderr.is_empty());
        assert_eq!(
            output.stdout,
            format!("colab {}\n", env!("CARGO_PKG_VERSION")).as_bytes()
        );
    }
}

const PAGE: &str = "10000000-0000-4000-8000-000000000001";
const MEMBER: &str = "20000000-0000-4000-8000-000000000001";
const LINK: &str = "20000000-0000-4000-8000-000000000002";
const OPERATION: &str = "40000000-0000-4000-8000-000000000001";
fn seed_page(pilot: &Pilot) {
    seed_page_with_title(pilot, "Encrypted π\u{1b}[31m");
}
const DAY_MS: u64 = 86_400_000;
/// What the publisher records once the cloud confirms a page's row: a cloud copy of the page's
/// first epoch that expires `after_ms` from now. Returns that expiry.
fn confirm_cloud_copy(pilot: &Pilot, page: &str, after_ms: u64) -> u64 {
    use std::time::{SystemTime, UNIX_EPOCH};
    let now = u64::try_from(
        SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .unwrap()
            .as_millis(),
    )
    .unwrap();
    let layout = tmt_colab::keyring::Layout::open(&pilot.root.join("selected")).unwrap();
    tmt_colab::store::Store::open(&layout)
        .unwrap()
        .confirm_page_row(page, 1, now + after_ms)
        .unwrap();
    now + after_ms
}
/// Waits, bounded, until `count` page-title rows are current for their page: the serve folds every
/// page without a fresh title once at start and records it, so a test that compares the store's
/// bytes waits for that first. A row left by an earlier serve counts only while the page has not
/// moved since (the key mirrors the store's head-less page progress: epoch, receipts, checkpoints).
fn wait_for_title_rows(database: &std::path::Path, count: i64) {
    let deadline = Instant::now() + Duration::from_secs(30);
    loop {
        let rows: i64 = rusqlite::Connection::open(database)
            .unwrap()
            .query_row(
                "SELECT count(*) FROM page_titles t JOIN pages p ON p.page=t.page
                 WHERE t.progress = p.epoch || ':0:'
                     || (SELECT count(*) FROM receipts r WHERE r.page=p.page AND r.epoch=p.epoch) || ':'
                     || (SELECT count(*) FROM checkpoints c WHERE c.page=p.page AND c.epoch=p.epoch)",
                [],
                |row| row.get(0),
            )
            .unwrap();
        if rows >= count {
            return;
        }
        assert!(
            Instant::now() < deadline,
            "{rows} current title rows of {count}"
        );
        std::thread::sleep(Duration::from_millis(50));
    }
}
fn seed_page_with_title(pilot: &Pilot, title: &str) {
    seed_page_with(pilot, title, None);
}
/// A page written by an editor device, with `work` as its stored `meta.work` when given: how a
/// test holds a value no current writer produces (a task-era version 1, #5825).
fn seed_page_with(pilot: &Pilot, title: &str, work: Option<&Value>) {
    use ed25519_dalek::{Signer, SigningKey};
    use tmt_colab::{
        keyring::{Keyring, Layout},
        store::{
            Envelope, Namespace, Store, StreamScope,
            owner::{Device, Mutation, Recipient},
        },
    };
    use tmt_colab_model::{certificate, object, values, wrap};
    use yrs::{Doc, Map, ReadTxn, StateVector, Text, Transact};
    let layout = Layout::open(&pilot.root.join("selected")).unwrap();
    let key = Keyring::open(&layout).unwrap();
    let mut store = Store::open(&layout).unwrap();
    store.create_page(PAGE).unwrap();
    let editor = SigningKey::from_bytes(&[7; 32]);
    let device = SigningKey::from_bytes(&[9; 32]);
    let device_id = "30000000-0000-4000-8000-000000000001";
    store.owner_transaction(&key.space_id,&key.owner_public(),Mutation {operation_id:OPERATION,digest:[7;32],expected_revision:0},|tx| {
        let owner=key.management_member()?;
        for r in [Recipient {kind:"member".into(),id:owner.id,role:Some("editor".into()),signing_key:owner.signing_key,encryption_key:owner.encryption_key,pages:vec![],revoked:false},
            Recipient {kind:"member".into(),id:MEMBER.into(),role:Some("editor".into()),signing_key:editor.verifying_key().to_bytes(),encryption_key:wrap::RecipientKey::from_seed(&[8;32])?.public_key(),pages:vec![PAGE.into()],revoked:false}] {
            let payload=serde_json::to_vec(&json!({"memberId":r.id,"role":r.role,"signKey":values::encode_binary(&r.signing_key),"encKey":values::encode_binary(&r.encryption_key),"pages":r.pages}))?;
            let statement=key.sign_statement(tx.head(),"member.add",&payload)?;
            tx.append_statement(&statement)?;tx.put_recipient(&r)?;
            if r.id==MEMBER {
                let cert=certificate::input(&certificate::Certificate {space:&key.space_id,issuer_kind:"member",issuer_id:MEMBER,device_id,
                    signing_key:&device.verifying_key().to_bytes(),encryption_key:&wrap::RecipientKey::from_seed(&[10;32])?.public_key(),membership_revision:"2",issued_at:1,expires_at:9007199254740991})?;
                tx.put_device(&Device {revoked:false,chain:serde_json::to_vec(&json!({"version":1,"issuerStatement":values::encode_binary(&statement.hash()?),"deviceCertificate":values::encode_binary(&cert),"issuerSignature":values::encode_binary(&editor.sign(&cert).to_bytes())}))?})?;
            }
        }
        tx.put_epoch_secret(PAGE,1,&[11;32])?;Ok(b"seeded".to_vec())
    }).unwrap();
    let doc = Doc::new();
    let html = doc.get_or_insert_text("html");
    let meta = doc.get_or_insert_map("meta");
    {
        let mut tx = doc.transact_mut();
        html.insert(&mut tx, 0, "<h1>Encrypted source</h1>");
        meta.insert(&mut tx, "title", title);
        if let Some(work) = work {
            meta.insert(
                &mut tx,
                "work",
                yrs::Any::from_json(&work.to_string()).unwrap(),
            );
        }
    }
    let update = doc
        .transact()
        .encode_state_as_update_v1(&StateVector::default());
    let object = object::seal(
        &object::Context {
            space: key.space_id.clone(),
            page: PAGE.into(),
            epoch: "1".into(),
            kind: "update".into(),
            namespace: "content".into(),
            author_device: device_id.into(),
            membership_revision: "2".into(),
            stream_seq: "1".into(),
            prev_hash: [0; 32],
        },
        &[11; 32],
        &device,
        &update,
    )
    .unwrap();
    store
        .append(&Envelope {
            scope: StreamScope {
                page: PAGE,
                epoch: 1,
                stream: device_id,
            },
            namespace: Namespace::Content,
            seq: 1,
            hash: object.hash().unwrap(),
            previous: [0; 32],
            bytes: &object.to_bytes().unwrap(),
        })
        .unwrap();
    store.close().unwrap();
}
fn failure(pilot: &Pilot, args: &[&str], code: &str) -> Value {
    let output = pilot.command().args(args).output().unwrap();
    assert_eq!(output.status.code(), Some(1));
    assert!(output.stderr.is_empty(), "{:?}", output);
    let result: Value = serde_json::from_slice(&output.stdout).unwrap();
    assert_eq!(result["error"]["code"], code, "{result}");
    result
}
/// A refused confirmation names its own consequence and the exact retry, never another
/// command's disclosure.
fn confirmation_required(pilot: &Pilot, args: &[&str], consequence: &str, action: &str) -> Value {
    let result = failure(pilot, args, "COLAB_CONFIRMATION_REQUIRED");
    let message = result["error"]["message"].as_str().unwrap();
    assert!(message.starts_with(consequence), "{message}");
    if args.first() == Some(&"share") {
        assert!(
            message.contains("Ask them to run this in their own terminal: tmt colab share "),
            "{message}"
        );
        assert!(message.ends_with(" --yes"), "{message}");
    } else {
        assert!(
            message.ends_with(&format!(" Run again with --yes to {action}.")),
            "{message}"
        );
    }
    assert!(!message.contains("disclosure in help"), "{message}");
    assert_eq!(
        message.contains("permanent"),
        args.contains(&"delete"),
        "{message}"
    );
    result
}
#[test]
fn management_reads_verify_encrypted_titles_and_preserve_missing_and_existing_state() {
    let pilot = Pilot::new(None);
    assert_eq!(pilot.call(&["ls", "--json"])["pages"], json!([]));
    assert!(!pilot.root.join("selected").exists());
    failure(&pilot, &["show", PAGE, "--json"], "COLAB_PAGE_NOT_FOUND");
    assert!(!pilot.root.join("selected").exists());
    seed_page(&pilot);
    // Nothing is in the cloud yet, so the page has no cloud expiry and nothing to warn of.
    let local = pilot.call(&["show", PAGE, "--json"]);
    assert!(local["page"]["expiresAtMs"].is_null());
    assert_eq!(local["page"]["warnings"], json!([]));
    let human = pilot.command().args(["ls"]).output().unwrap();
    assert!(String::from_utf8_lossy(&human.stdout).contains("local only"));
    assert!(human.stderr.is_empty());
    let expires = confirm_cloud_copy(&pilot, PAGE, 30 * DAY_MS);
    let db = pilot.root.join("selected/colab/space.db");
    let before = fs::read(&db).unwrap();
    let list = pilot.call(&["ls", "--json"]);
    let show = pilot.call(&["show", PAGE, "--json"]);
    assert_eq!(list["pages"][0]["title"], "Encrypted π [31m");
    assert_eq!(show["page"]["title"], "Encrypted π\u{1b}[31m");
    // Plain ls and show expose the same metadata after accounting for display differences.
    let mut listed = list["pages"][0].clone();
    for key in ["path", "link", "shortLink"] {
        listed.as_object_mut().unwrap().remove(key);
    }
    listed["title"] = show["page"]["title"].clone();
    listed["layout"] = show["page"]["layout"].clone();
    assert_eq!(
        show["page"]["progress"],
        json!({"done":0,"inProgress":0,"todo":0,"unknown":0,"total":0})
    );
    assert!(listed.get("progress").is_none());
    listed["progress"] = show["page"]["progress"].clone();
    assert_eq!(show["page"], listed);
    assert_eq!(show["members"][0]["id"], MEMBER);
    assert_eq!(show["page"]["warnings"], json!([]));
    assert_eq!(show["page"]["expiresAtMs"], expires);
    assert_eq!(show["discussions"], "not-available");
    let human = pilot.command().args(["ls"]).output().unwrap();
    assert!(human.status.success());
    assert!(!human.stdout.contains(&0x1b));
    assert!(String::from_utf8_lossy(&human.stdout).contains("expires in 29 days"));
    assert_eq!(fs::read(db).unwrap(), before);
}
#[test]
fn inactive_parent_never_creates_a_child_and_person_gets_terminal_confirmation() {
    let pilot = Pilot::new(None);
    seed_page(&pilot);
    fs::remove_file(pilot.root.join("publisher")).unwrap();
    let refusal = failure(
        &pilot,
        &["share", "mode", PAGE, "link", "--json"],
        "COLAB_CONFIRMATION_REQUIRED",
    );
    assert!(
        refusal["error"]["message"]
            .as_str()
            .unwrap()
            .ends_with("Run again with --yes to share it by link.")
    );
    for (action, code, hint) in [
        ("archive", "COLAB_PAGE_INACTIVE", "unarchive"),
        ("delete", "COLAB_PAGE_DELETED", "top-level page"),
    ] {
        pilot.call(&[action, PAGE, "--yes", "--json"]);
        let before = pilot.call(&["ls", "--archived", "--json"]);
        let before_active = pilot.call(&["ls", "--json"]);
        let rejected = failure(
            &pilot,
            &[
                "subpage",
                "create",
                PAGE,
                "--title",
                "Should never exist",
                "--json",
            ],
            code,
        );
        assert!(
            rejected["error"]["message"]
                .as_str()
                .unwrap()
                .contains(hint),
            "{rejected}"
        );
        assert_eq!(
            pilot.call(&["ls", "--archived", "--json"])["pageIds"],
            before["pageIds"]
        );
        assert_eq!(
            pilot.call(&["ls", "--json"])["pages"],
            before_active["pages"]
        );
    }
}
#[test]
fn management_confirmation_and_input_denials_have_no_state_effects() {
    let pilot = Pilot::new(None);
    seed_page(&pilot);
    let db = pilot.root.join("selected/colab/space.db");
    let before = fs::read(&db).unwrap();
    confirmation_required(
        &pilot,
        &["share", "mode", PAGE, "link", "--json"],
        &format!(
            "Sharing page {PAGE} by link lets anyone with a link read it, and copies can't be recalled later."
        ),
        "share it by link",
    );
    confirmation_required(
        &pilot,
        &["share", "mode", PAGE, "public", "--json"],
        &format!(
            "Making page {PAGE} public lets anyone with the link read it, and copies can't be recalled later."
        ),
        "make it public",
    );
    failure(
        &pilot,
        &["show", "not-a-page", "--json"],
        "COLAB_INPUT_INVALID",
    );
    for args in [
        vec!["retention", PAGE, "0", "--json"],
        vec!["archive", "not-a-page", "--json"],
        vec!["delete", "not-a-page", "--yes", "--json"],
        vec!["share", "members", "list", PAGE, "--json"],
        vec!["share", "history", PAGE, "invalid", "--json"],
    ] {
        failure(&pilot, &args, "COLAB_INPUT_INVALID");
    }
    assert_eq!(fs::read(&db).unwrap(), before);
    let allowed = pilot.call(&["share", "mode", PAGE, "link", "--yes", "--json"]);
    assert!(allowed["operationId"].as_str().is_some());
    assert_eq!(allowed["expectedRevision"], "2");
    assert_eq!(allowed["membershipHead"]["revision"], "3");
    assert_eq!(
        pilot.call(&["show", PAGE, "--json"])["page"]["sharing"],
        "link"
    );
}
#[test]
fn link_add_without_a_seed_file_generates_a_fresh_seed_and_prints_the_reader_link_once() {
    let pilot = Pilot::new(None);
    seed_page(&pilot);
    pilot.call(&["share", "mode", PAGE, "link", "--yes", "--json"]);
    let mut seeds = Vec::new();
    for _ in 0..2 {
        let outcome = pilot.call(&["share", "link", "add", PAGE, "--yes", "--json"]);
        let path = outcome["readerPath"].as_str().unwrap();
        let (route, fragment) = path.split_once('#').unwrap();
        assert_eq!(
            route,
            format!("/read/{}", outcome["linkId"].as_str().unwrap())
        );
        let pairs: Vec<(&str, &str)> = fragment
            .split('&')
            .map(|p| p.split_once('=').unwrap())
            .collect();
        let keys: Vec<&str> = pairs.iter().map(|(k, _)| *k).collect();
        assert_eq!(
            keys,
            [
                "v", "space", "page", "link", "rev", "st", "seed", "root", "role"
            ]
        );
        let get = |k: &str| pairs.iter().find(|(n, _)| *n == k).unwrap().1;
        assert_eq!(get("v"), "1");
        assert_eq!(get("role"), "viewer");
        assert_eq!(get("root"), pilot.owner_root());
        // The root names the space: it is the key the space ID is the digest of.
        assert_eq!(
            tmt_colab_model::crypto::space_id(
                &tmt_colab_model::values::binary(get("root"), 32)
                    .unwrap()
                    .try_into()
                    .unwrap()
            )
            .unwrap(),
            get("space")
        );
        assert_eq!(get("page"), PAGE);
        assert_eq!(get("link"), outcome["linkId"]);
        assert_eq!(get("rev"), outcome["membershipHead"]["revision"]);
        assert_eq!(get("st"), outcome["membershipHead"]["statementHash"]);
        assert_eq!(
            tmt_colab_model::values::binary(get("seed"), 32)
                .unwrap()
                .len(),
            32
        );
        seeds.push(get("seed").to_owned());
        // Neither listing nor the rest of the result carries the seed.
        let listed = pilot
            .call(&["share", "link", "list", PAGE, "--json"])
            .to_string();
        assert!(!listed.contains(get("seed")));
        let mut rest = outcome.clone();
        rest.as_object_mut().unwrap().remove("readerPath");
        assert!(!rest.to_string().contains(get("seed")));
    }
    assert_ne!(seeds[0], seeds[1]);
    let human = pilot
        .command()
        .args(["share", "link", "add", PAGE, "--yes"])
        .output()
        .unwrap();
    assert!(human.status.success());
    let human = String::from_utf8(human.stdout).unwrap();
    let at = human.find("/read/").unwrap();
    let line = human[at..].lines().next().unwrap().trim();
    let (route, fragment) = line.split_once('#').unwrap();
    let id = route.strip_prefix("/read/").unwrap();
    tmt_colab_model::values::generated_id(id).unwrap();
    let shown = pilot.call(&["show", PAGE, "--json"]);
    let space = shown["spaceId"].as_str().unwrap();
    assert!(fragment.starts_with(&format!("v=1&space={space}&page={PAGE}&link={id}&")));
}
#[test]
fn management_link_cli_uses_serving_and_offline_service_with_durable_replay() {
    use tmt_colab_model::values;
    for serving in [false, true] {
        let mut pilot = Pilot::new(None);
        seed_page(&pilot);
        // Seed audience policy through the real engine with the shared test decoder budget.
        {
            use tmt_colab::{
                keyring::{Keyring, Layout},
                store::Store,
                transitions::{Engine, OwnerAction, OwnerRequest, Publication, ShareMode},
            };
            let layout = Layout::open(&pilot.root.join("selected")).unwrap();
            let key = Keyring::read(&layout).unwrap();
            let mut store = Store::open(&layout).unwrap();
            let mut engine =
                Engine::with_decoder_config(support::decoder_config(PathBuf::from(BINARY)))
                    .unwrap();
            engine
                .apply(
                    &mut store,
                    &key,
                    OwnerRequest {
                        operation_id: "40000000-0000-4000-8000-000000000009",
                        expected_revision: 2,
                        action: OwnerAction::Share {
                            page: PAGE,
                            mode: ShareMode::Link,
                            publication: Publication::Loopback,
                        },
                        transport_digest: None,
                        scope: None,
                    },
                    1,
                )
                .unwrap();
            store.close().unwrap();
        }
        let path = pilot.root.join("seed");
        fs::write(&path, values::encode_binary(&[17; 32])).unwrap();
        fs::set_permissions(&path, fs::Permissions::from_mode(0o600)).unwrap();
        if serving {
            pilot.start();
        }
        let op = "40000000-0000-4000-8000-000000000002";
        let args = [
            "share",
            "link",
            "add",
            PAGE,
            "--seed-file",
            path.to_str().unwrap(),
            "--link-id",
            LINK,
            "--yes",
            "--operation-id",
            op,
            "--expected-revision",
            "3",
            "--json",
        ];
        let result = pilot.call(&args);
        assert_eq!(result["operationId"], op);
        assert_eq!(result["expectedRevision"], "3");
        assert_eq!(result["membershipHead"]["revision"], "4");
        let space = pilot.call(&["ls", "--json"])["spaceId"]
            .as_str()
            .unwrap()
            .to_owned();
        assert_eq!(
            result["readerPath"],
            format!(
                "/read/{LINK}#v=1&space={space}&page={PAGE}&link={LINK}&rev=4&st={}&seed={}&root={}&role=viewer",
                result["membershipHead"]["statementHash"].as_str().unwrap(),
                values::encode_binary(&[17; 32]),
                pilot.owner_root()
            )
        );
        if serving {
            pilot.stop();
        }
        let db = pilot.root.join("selected/colab/space.db");
        let committed = fs::read(&db).unwrap();
        assert_eq!(pilot.call(&args), result);
        assert_eq!(fs::read(&db).unwrap(), committed);
        fs::write(&path, values::encode_binary(&[18; 32])).unwrap();
        let conflict = failure(&pilot, &args, "COLAB_CONFLICT");
        assert_eq!(conflict["operationId"], op);
        assert_eq!(fs::read(&db).unwrap(), committed);
        let stale = failure(
            &pilot,
            &[
                "share",
                "link",
                "remove",
                PAGE,
                LINK,
                "--operation-id",
                "40000000-0000-4000-8000-000000000003",
                "--expected-revision",
                "3",
                "--json",
            ],
            "COLAB_STALE_HEAD",
        );
        assert_eq!(stale["expectedRevision"], "3");
        assert_eq!(fs::read(&db).unwrap(), committed);
        let listed = pilot.call(&["share", "link", "list", PAGE, "--json"]);
        assert_eq!(listed, pilot.call(&["share", "link", "ls", PAGE, "--json"]));
        assert!(
            listed["links"]
                .as_array()
                .unwrap()
                .iter()
                .any(|r| r["id"] == LINK && r["role"] == "viewer" && r["revoked"] == false)
        );
        let replacement = "20000000-0000-4000-8000-000000000003";
        let reset = [
            "share",
            "link",
            "reset",
            PAGE,
            LINK,
            "--seed-file",
            path.to_str().unwrap(),
            "--link-id",
            replacement,
            "--json",
        ];
        confirmation_required(
            &pilot,
            &reset,
            &format!(
                "Resetting link {LINK} turns off the old link and creates a new read-only one; anyone with the new link can read page {PAGE}."
            ),
            "reset the link",
        );
        assert_eq!(fs::read(&db).unwrap(), committed);
        let mut confirmed = reset.to_vec();
        confirmed.push("--yes");
        let outcome = pilot.call(&confirmed);
        assert_eq!(outcome["linkId"], replacement);
        assert_eq!(
            outcome["readerPath"],
            format!(
                "/read/{replacement}#v=1&space={space}&page={PAGE}&link={replacement}&rev={}&st={}&seed={}&root={}&role=viewer",
                outcome["membershipHead"]["revision"].as_str().unwrap(),
                outcome["membershipHead"]["statementHash"].as_str().unwrap(),
                values::encode_binary(&[18; 32]),
                pilot.owner_root()
            )
        );
        let listed_text = pilot
            .call(&["share", "link", "list", PAGE, "--json"])
            .to_string();
        assert!(!listed_text.contains(&values::encode_binary(&[18; 32])));
        let listed = pilot.call(&["share", "link", "list", PAGE, "--json"]);
        assert!(
            listed["links"]
                .as_array()
                .unwrap()
                .iter()
                .any(|r| r["id"] == LINK && r["revoked"] == true)
        );
        assert!(
            listed["links"]
                .as_array()
                .unwrap()
                .iter()
                .any(|r| r["id"] == replacement && r["role"] == "viewer" && r["revoked"] == false)
        );
        pilot.call(&["share", "link", "remove", PAGE, replacement, "--json"]);
        assert!(
            pilot.call(&["share", "link", "list", PAGE, "--json"])["links"]
                .as_array()
                .unwrap()
                .iter()
                .all(|r| r["revoked"] == true)
        );
        if serving {
            pilot.start();
            // The serve's start fold records the page's title; compare the store once it has.
            wait_for_title_rows(&db, 1);
        }
        let before = fs::read(&db).unwrap();
        failure(
            &pilot,
            &["share", "mode", PAGE, "public", "--json"],
            "COLAB_CONFIRMATION_REQUIRED",
        );
        assert_eq!(fs::read(&db).unwrap(), before);
        pilot.call(&["share", "mode", PAGE, "public", "--yes", "--json"]);
        assert_eq!(
            pilot.call(&["show", PAGE, "--json"])["page"]["sharing"],
            "public"
        );
        // Narrowing needs no widening confirmation, and encrypted content remains inspectable.
        pilot.call(&["share", "mode", PAGE, "private", "--json"]);
        let shown = pilot.call(&["show", PAGE, "--json"]);
        assert_eq!(shown["page"]["sharing"], "private");
        assert_eq!(shown["page"]["title"], "Encrypted π\u{1b}[31m");
        if serving {
            pilot.stop();
        }
    }
}

#[test]
fn management_seed_admission_and_interrupted_ipc_never_fall_back_to_offline_mutation() {
    use tmt_colab::{keyring::Layout, socket::SOCKET};
    use tmt_colab_model::values;
    let pilot = Pilot::new(None);
    seed_page(&pilot);
    let db = pilot.root.join("selected/colab/space.db");
    let before = fs::read(&db).unwrap();
    let path = pilot.root.join("seed");
    let encoded = values::encode_binary(&[17; 32]);
    fs::write(&path, &encoded).unwrap();
    fs::set_permissions(&path, fs::Permissions::from_mode(0o644)).unwrap();
    let args = [
        "share",
        "link",
        "add",
        PAGE,
        "--seed-file",
        path.to_str().unwrap(),
        "--link-id",
        LINK,
        "--yes",
        "--operation-id",
        "40000000-0000-4000-8000-000000000002",
        "--expected-revision",
        "2",
        "--json",
    ];
    let denial = failure(&pilot, &args, "COLAB_INPUT_INVALID");
    assert!(!denial.to_string().contains(&encoded));
    fs::set_permissions(&path, fs::Permissions::from_mode(0o600)).unwrap();
    let link = pilot.root.join("seed-link");
    std::os::unix::fs::symlink(&path, &link).unwrap();
    let mut symlink_args = args;
    symlink_args[5] = link.to_str().unwrap();
    let output = pilot.command().args(symlink_args).output().unwrap();
    assert!(!output.status.success());
    assert!(!String::from_utf8_lossy(&output.stdout).contains(&encoded));
    let layout = Layout::existing(&pilot.root.join("selected"))
        .unwrap()
        .unwrap();
    let _lock = layout.serve_lock().unwrap();
    let socket = layout.directory.join(SOCKET);
    let listener = UnixListener::bind(&socket).unwrap();
    fs::set_permissions(&socket, fs::Permissions::from_mode(0o600)).unwrap();
    let server = thread::spawn(move || {
        let (mut stream, _) = listener.accept().unwrap();
        stream
            .set_read_timeout(Some(Duration::from_secs(5)))
            .unwrap();
        let mut request = Vec::new();
        let mut header_end = None;
        let mut total = None;
        loop {
            let mut buffer = [0; 4096];
            let n = stream.read(&mut buffer).unwrap();
            assert!(n > 0);
            request.extend_from_slice(&buffer[..n]);
            if header_end.is_none() {
                header_end = request
                    .windows(4)
                    .position(|w| w == b"\r\n\r\n")
                    .map(|n| n + 4);
            }
            if let Some(end) = header_end {
                let headers = String::from_utf8_lossy(&request[..end]);
                let length = headers
                    .lines()
                    .find_map(|line| line.strip_prefix("Content-Length: "))
                    .unwrap()
                    .parse::<usize>()
                    .unwrap();
                total = Some(end + length);
            }
            if total == Some(request.len()) {
                break;
            }
        }
        assert!(request.starts_with(b"POST /.tmt/colab/management HTTP/1.1"));
        assert!(!String::from_utf8_lossy(&request[..header_end.unwrap()]).contains("tmt-device"));
        let body: Value = serde_json::from_slice(&request[header_end.unwrap()..]).unwrap();
        assert_eq!(body["operation"], "link.add");
        // Drop after acquisition, before acknowledgment. A CLI fallback would
        // apply this valid request through the offline service and alter state.
    });
    let unknown = failure(&pilot, &args, "COLAB_OUTCOME_UNKNOWN");
    server.join().unwrap();
    assert_eq!(unknown["linkId"], LINK);
    assert_eq!(unknown["expectedRevision"], "2");
    assert!(!unknown.to_string().contains(&encoded));
    assert_eq!(fs::read(db).unwrap(), before);
    fs::remove_file(socket).unwrap();
}
#[test]
fn management_read_refuses_unsafe_state_without_changes() {
    let pilot = Pilot::new(None);
    seed_page(&pilot);
    let directory = pilot.root.join("selected/colab");
    let db = directory.join("space.db");
    let before = fs::read(&db).unwrap();
    let key = directory.join("owner.key");
    fs::remove_file(&key).unwrap();
    std::os::unix::fs::symlink("missing", &key).unwrap();
    let output = pilot.command().args(["ls", "--json"]).output().unwrap();
    assert!(!output.status.success());
    assert_eq!(fs::read(db).unwrap(), before);
}

#[test]
fn schema_mismatches_name_recovery_in_human_and_json_without_changing_state() {
    for (version, code, message, hint, commands) in [
        (
            4,
            "COLAB_STORE_OUTDATED",
            "This space was saved by an older Colab service.",
            "Run tmt colab stop, then tmt colab serve --background.",
            &["tmt colab stop", "tmt colab serve --background"][..],
        ),
        (
            99,
            "COLAB_STORE_NEWER",
            "This space was saved by a newer Colab.",
            "Run tmt upgrade, then try again.",
            &["tmt upgrade"][..],
        ),
    ] {
        let pilot = Pilot::new(None);
        seed_page(&pilot);
        let db = pilot.root.join("selected/colab/space.db");
        let conn = rusqlite::Connection::open(&db).unwrap();
        let supported: u32 = conn
            .pragma_query_value(None, "user_version", |row| row.get(0))
            .unwrap();
        if version == 4 {
            // Restore the schema-4 fixture used by state.rs, not just its version stamp.
            conn.execute_batch("ALTER TABLE pages DROP COLUMN last_update_at_ms")
                .unwrap();
        }
        conn.pragma_update(None, "user_version", version).unwrap();
        drop(conn);
        let before = fs::read(&db).unwrap();
        for args in [
            vec!["ls"],
            vec!["show", PAGE],
            vec!["page", "read", PAGE],
            vec!["export", PAGE],
        ] {
            let mut json_args = args.clone();
            json_args.push("--json");
            let result = failure(&pilot, &json_args, code);
            assert_eq!(result["error"]["message"], message);
            assert_eq!(result["error"]["storeSchema"], version);
            assert_eq!(result["error"]["supportedSchema"], supported);
            assert_eq!(result["next"], json!(commands));
            let output = pilot.command().args(&args).output().unwrap();
            assert_eq!(output.status.code(), Some(1));
            assert!(output.stdout.is_empty());
            assert_eq!(
                String::from_utf8(output.stderr).unwrap(),
                format!(
                    "error: {}\nhint: {}\n",
                    message.trim_end_matches('.'),
                    hint.trim_end_matches('.')
                )
            );
            assert_eq!(fs::read(&db).unwrap(), before);
        }
        let connection = rusqlite::Connection::open(&db).unwrap();
        assert_eq!(
            connection
                .pragma_query_value(None, "user_version", |row| row.get::<_, u32>(0))
                .unwrap(),
            version
        );
        assert!(!pilot.root.join("selected/colab/door.sock").exists());
        assert!(!pilot.root.join("selected/colab/exports").exists());
    }
}

#[test]
fn serve_migrates_an_older_store_and_preserves_the_page() {
    let mut pilot = Pilot::new(None);
    seed_page(&pilot);
    let page = pilot.call(&["page", "read", PAGE, "--json"]);
    let db = pilot.root.join("selected/colab/space.db");
    let conn = rusqlite::Connection::open(&db).unwrap();
    let supported: u32 = conn
        .pragma_query_value(None, "user_version", |row| row.get(0))
        .unwrap();
    conn.execute_batch("ALTER TABLE owner_operations RENAME TO current_owner_operations;
        CREATE TABLE owner_operations(id TEXT PRIMARY KEY, digest BLOB NOT NULL, outcome BLOB NOT NULL);
        INSERT INTO owner_operations(id,digest,outcome) SELECT id,digest,outcome FROM current_owner_operations;
        DROP TABLE current_owner_operations;
        DROP TABLE edit_decisions; DROP TABLE cloud_page_rows; DROP TABLE link_publications; DROP TABLE link_admissions; DROP TABLE cloud_publications; DROP TABLE attachment_unreferenced; DROP TABLE page_auto_cleaned; DROP TABLE project_pin_choice; DROP TABLE project_pins; DROP TABLE page_pins; DROP TABLE page_titles; DROP TABLE page_projects; DROP TABLE projects; ALTER TABLE pages DROP COLUMN last_activity_at_ms; ALTER TABLE checkpoints DROP COLUMN signer;
        ALTER TABLE pages DROP COLUMN last_update_at_ms; DROP TABLE recovery_operations; ALTER TABLE pages DROP COLUMN history_reclaimed_at_ms; DROP TABLE IF EXISTS page_deletions; DROP TABLE IF EXISTS answer_forms; DROP TABLE IF EXISTS work_title_exclusions; DROP TABLE IF EXISTS work_observed; DROP TABLE IF EXISTS work_status_cache; DROP TABLE IF EXISTS work_release_checks; DROP TABLE IF EXISTS work_release_facts; DROP TABLE IF EXISTS work_numbers; DROP TABLE IF EXISTS work_counters; DROP TABLE IF EXISTS project_meta; PRAGMA user_version=4")
        .unwrap();
    let stored_pages: Vec<(String, String)> = conn
        .prepare("SELECT page, epoch FROM pages ORDER BY page")
        .unwrap()
        .query_map([], |row| Ok((row.get(0)?, row.get(1)?)))
        .unwrap()
        .collect::<rusqlite::Result<_>>()
        .unwrap();
    drop(conn);
    let before = fs::read(&db).unwrap();
    failure(&pilot, &["ls", "--json"], "COLAB_STORE_OUTDATED");
    assert_eq!(fs::read(&db).unwrap(), before);
    let started = pilot.start();
    assert!(started.get("error").is_none(), "serve failed: {started}");
    assert_eq!(pilot.call(&["page", "read", PAGE, "--json"]), page);
    assert_eq!(pilot.call(&["ls", "--json"])["pages"][0]["pageId"], PAGE);
    pilot.stop();
    let copy = tmt_colab::store::backup_path(&db, 4);
    let saved = store_snapshot::assert_snapshot(&copy, &before);
    let copied_pages: Vec<(String, String)> = saved
        .prepare("SELECT page, epoch FROM pages ORDER BY page")
        .unwrap()
        .query_map([], |row| Ok((row.get(0)?, row.get(1)?)))
        .unwrap()
        .collect::<rusqlite::Result<_>>()
        .unwrap();
    assert_eq!(copied_pages, stored_pages);
    drop(saved);
    assert_eq!(
        fs::metadata(&copy).unwrap().permissions().mode() & 0o777,
        0o600
    );
    let conn = rusqlite::Connection::open(&db).unwrap();
    assert_eq!(
        conn.pragma_query_value(None, "user_version", |row| row.get::<_, u32>(0))
            .unwrap(),
        supported
    );
    assert_eq!(
        conn.query_row("SELECT last_update_at_ms FROM pages", [], |row| row
            .get::<_, Option<i64>>(0))
            .unwrap(),
        None
    );
    assert_eq!(pilot.call(&["page", "read", PAGE, "--json"]), page);
    drop(conn);
    // Restore the saved database through the documented stopped-service recovery path.
    fs::copy(&copy, &db).unwrap();
    failure(&pilot, &["ls", "--json"], "COLAB_STORE_OUTDATED");
    pilot.start();
    assert_eq!(pilot.call(&["page", "read", PAGE, "--json"]), page);
    pilot.stop();
}

#[test]
fn serve_reports_a_page_whose_work_it_cannot_read_and_still_starts() {
    let mut pilot = Pilot::new(None);
    // No reader accepts this stored value, so the migration cannot tell what it holds (#5853).
    seed_page_with(&pilot, "Unreadable work", Some(&json!({"version":9})));
    let log = pilot.root.join("serve.log");
    pilot.start_logging(&log);
    pilot.stop();
    let said = fs::read_to_string(&log).unwrap();
    assert!(
        said.contains(&format!(
            "Page {PAGE}: its work could not be read, so it was not checked for task-era work"
        )),
        "{said}"
    );
}

#[test]
fn serve_rewrites_v1_object_envelopes_as_v2_under_the_same_hash() {
    // #5876: a schema 21 store holds v1 JSON envelopes; the serve's open rewrites them once.
    use tmt_colab_model::object::Envelope;
    let mut pilot = Pilot::new(None);
    seed_page(&pilot);
    let page = pilot.call(&["page", "read", PAGE, "--json"]);
    let db = pilot.root.join("selected/colab/space.db");
    let conn = rusqlite::Connection::open(&db).unwrap();
    let rows = |conn: &rusqlite::Connection| -> Vec<(Vec<u8>, Vec<u8>)> {
        conn.prepare(
            "SELECT hash,payload FROM receipts WHERE payload IS NOT NULL
             UNION ALL SELECT hash,payload FROM checkpoints WHERE payload IS NOT NULL",
        )
        .unwrap()
        .query_map([], |row| Ok((row.get(0)?, row.get(1)?)))
        .unwrap()
        .collect::<rusqlite::Result<_>>()
        .unwrap()
    };
    let current = rows(&conn);
    assert!(!current.is_empty());
    for (_, bytes) in &current {
        let v1 = Envelope::from_bytes(bytes).unwrap().to_json_v1().unwrap();
        for table in ["receipts", "checkpoints"] {
            conn.execute(
                &format!("UPDATE {table} SET payload=?1 WHERE payload=?2"),
                rusqlite::params![v1, bytes],
            )
            .unwrap();
        }
    }
    conn.execute_batch("DROP TABLE recovery_operations; ALTER TABLE pages DROP COLUMN history_reclaimed_at_ms; DROP TABLE IF EXISTS page_deletions; DROP TABLE IF EXISTS answer_forms; DROP TABLE IF EXISTS work_title_exclusions; DROP TABLE IF EXISTS work_observed; DROP TABLE IF EXISTS work_status_cache; DROP TABLE IF EXISTS work_release_checks; DROP TABLE IF EXISTS work_release_facts; DROP TABLE IF EXISTS work_numbers; DROP TABLE IF EXISTS work_counters; DROP TABLE IF EXISTS project_meta; PRAGMA user_version=21").unwrap();
    drop(conn);
    failure(&pilot, &["ls", "--json"], "COLAB_STORE_OUTDATED");
    pilot.start();
    assert_eq!(pilot.call(&["page", "read", PAGE, "--json"]), page);
    pilot.stop();
    let conn = rusqlite::Connection::open(&db).unwrap();
    let converted = rows(&conn);
    assert_eq!(converted.len(), current.len());
    for (hash, bytes) in &converted {
        assert_eq!(&bytes[..5], b"TCOB\x02");
        assert_eq!(
            Envelope::from_bytes(bytes)
                .unwrap()
                .hash()
                .unwrap()
                .as_slice(),
            hash
        );
    }
    assert_eq!(
        conn.pragma_query_value(None, "user_version", |row| row.get::<_, u32>(0))
            .unwrap(),
        tmt_colab::store::SCHEMA_VERSION
    );
    drop(conn);
    // A second open changes nothing.
    let before = fs::read(&db).unwrap();
    pilot.start();
    pilot.stop();
    let conn = rusqlite::Connection::open(&db).unwrap();
    assert_eq!(rows(&conn), converted);
    drop(conn);
    assert!(fs::read(&db).unwrap().len() == before.len());
}

#[test]
fn serve_migrates_task_era_work_after_an_owner_only_copy_and_retries_a_page_it_could_not() {
    use std::os::unix::fs::DirBuilderExt;
    const CHILD: &str = "10000000-0000-4000-8000-0000000000c1";
    let mut pilot = Pilot::new(None);
    // Task-era work: a plain task (dropped from the list, kept in the copy) and two tasks that
    // follow one page (one sub-page).
    let legacy = json!({"version":1,"next":4,"order":["T-1","T-2","T-3"],"tasks":{
        "T-1":{"title":"Plain task","state":"in-progress","detail":"Kept in the copy"},
        "T-2":{"title":"Linked","state":"todo","child":CHILD},
        "T-3":{"title":"Linked again","state":"done","child":CHILD}}});
    seed_page_with(&pilot, "Task-era page", Some(&legacy));
    let warnings =
        |pilot: &Pilot| pilot.call(&["show", PAGE, "--json"])["page"]["warnings"].clone();
    let listed = |pilot: &Pilot| pilot.call(&["subpage", "ls", PAGE, "--json"])["children"].clone();
    let selected = pilot.root.join("selected");
    let stored = || {
        let layout = tmt_colab::keyring::Layout::open(&selected).unwrap();
        let key = tmt_colab::keyring::Keyring::open(&layout).unwrap();
        let store = tmt_colab::store::Store::read(&layout).unwrap();
        let mut decoder = tmt_colab::decoder::Decoder::new(BINARY.into()).unwrap();
        let read = tmt_colab::page::read_work(&store, &key, PAGE, &mut decoder).unwrap();
        store.close().unwrap();
        read.legacy
    };
    // Before a serve: read only, as its linked page, and flagged on show and ls.
    assert_eq!(listed(&pilot), json!([CHILD]));
    assert!(
        warnings(&pilot)
            .as_array()
            .unwrap()
            .contains(&json!("work-not-migrated"))
    );
    // `show` refreshed the derived index, so the cached list warns too.
    let listing = pilot.call(&["ls", "--json"]);
    assert!(
        listing["pages"][0]["warnings"]
            .as_array()
            .unwrap()
            .contains(&json!("work-not-migrated")),
        "{listing}"
    );
    // A copy that cannot be written: the page is not rewritten, the serve says so and starts.
    let space = pilot.root.join("selected/colab");
    let copies = space.join("migrations/5825");
    fs::DirBuilder::new()
        .mode(0o700)
        .recursive(true)
        .create(copies.join(format!("{PAGE}.json")))
        .unwrap();
    let log = pilot.root.join("serve.log");
    pilot.start_logging(&log);
    pilot.stop();
    let said = fs::read_to_string(&log).unwrap();
    assert!(
        said.contains(&format!(
            "Page {PAGE} keeps its task-era work until the next serve"
        )),
        "{said}"
    );
    assert_eq!(stored(), Some(legacy.clone()));
    assert!(
        warnings(&pilot)
            .as_array()
            .unwrap()
            .contains(&json!("work-not-migrated"))
    );
    // Until then no ordinary write may rewrite it: each would drop the plain task without its copy.
    // The refusal changes nothing, and a create is refused before it makes a page.
    let pages = pilot.call(&["ls", "--json"])["pages"]
        .as_array()
        .unwrap()
        .len();
    for args in [
        vec![
            "summary", "set", PAGE, "--line1", "Start", "--line2", "Next", "--json",
        ],
        vec!["summary", "clear", PAGE, "--json"],
        vec!["subpage", "create", PAGE, "--title", "New part", "--json"],
    ] {
        let refused = failure(&pilot, &args, "COLAB_WORK_NOT_MIGRATED");
        // The refusal reads right where a serve is already running too (#5853).
        let message = refused["error"]["message"].as_str().unwrap();
        assert!(
            message.contains("work-not-migrated") && message.contains("Restart tmt colab serve"),
            "{refused}"
        );
        assert_eq!(stored(), Some(legacy.clone()), "{args:?}");
    }
    assert_eq!(
        pilot.call(&["ls", "--json"])["pages"]
            .as_array()
            .unwrap()
            .len(),
        pages
    );
    // The next serve writes the copy, then rewrites the page, and names the copy.
    fs::remove_dir(copies.join(format!("{PAGE}.json"))).unwrap();
    pilot.start_logging(&log);
    pilot.stop();
    let said = fs::read_to_string(&log).unwrap();
    let copy = copies.join(format!("{PAGE}.json"));
    // The serve names the copy by its resolved path (macOS temp directories resolve via /private).
    assert!(
        said.contains("task-era work rewritten as sub-pages; its tasks are kept in /")
            && said.contains(&format!("/selected/colab/migrations/5825/{PAGE}.json"))
            && said.contains("an unencrypted copy you may delete"),
        "{said}"
    );
    let kept: Value = serde_json::from_slice(&fs::read(&copy).unwrap()).unwrap();
    assert_eq!(kept, legacy);
    assert_eq!(
        fs::metadata(&copy).unwrap().permissions().mode() & 0o777,
        0o600
    );
    for directory in [&copies, &space.join("migrations")] {
        assert_eq!(
            fs::metadata(directory).unwrap().permissions().mode() & 0o777,
            0o700
        );
    }
    assert_eq!(stored(), None);
    assert_eq!(listed(&pilot), json!([CHILD]));
    assert!(
        !warnings(&pilot)
            .as_array()
            .unwrap()
            .contains(&json!("work-not-migrated"))
    );
    // Idempotent: a later serve has nothing to rewrite and says nothing about it.
    pilot.start_logging(&log);
    pilot.stop();
    let said = fs::read_to_string(&log).unwrap();
    assert!(!said.contains("task-era"), "{said}");
}

#[test]
fn future_schema_keeps_recovery_and_correlation_and_serve_refuses_to_migrate() {
    let pilot = Pilot::new(None);
    seed_page(&pilot);
    let db = pilot.root.join("selected/colab/space.db");
    let conn = rusqlite::Connection::open(&db).unwrap();
    let supported: u32 = conn
        .pragma_query_value(None, "user_version", |row| row.get(0))
        .unwrap();
    conn.pragma_update(None, "user_version", 99).unwrap();
    drop(conn);
    let before = fs::read(&db).unwrap();
    for args in [
        vec![
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "No creation",
            "--layout",
            "column",
            "--json",
        ],
        vec!["serve", "--json"],
    ] {
        let result = failure(&pilot, &args, "COLAB_STORE_NEWER");
        assert_eq!(result["error"]["storeSchema"], 99);
        assert_eq!(result["error"]["supportedSchema"], supported);
        assert_eq!(result["next"], json!(["tmt upgrade"]));
        if args[0] == "page" {
            tmt_colab_model::values::generated_id(result["operationId"].as_str().unwrap()).unwrap();
            tmt_colab_model::values::generated_id(result["pageId"].as_str().unwrap()).unwrap();
        }
        assert_eq!(fs::read(&db).unwrap(), before);
    }
    assert!(!pilot.root.join("selected/colab/door.sock").exists());
}

#[test]
fn dashboard_cli_creates_reads_and_applies_all_actions_offline_and_serving() {
    fn refusal(pilot: &Pilot, args: &[&str], expected: &str) {
        let out = pilot.command().args(args).output().unwrap();
        assert!(!out.status.success(), "{args:?}");
        let error = serde_json::from_slice::<Value>(&out.stdout).unwrap()["error"].clone();
        assert_eq!(error["code"], "COLAB_INPUT_INVALID", "{args:?}: {error}");
        assert!(
            error["message"].as_str().unwrap().contains(expected),
            "{error}"
        );
    }
    fn call(pilot: &Pilot, args: &[&str]) -> Value {
        let out = pilot
            .command()
            .env("TMT_AGENT", "1")
            .env("BROWSER", "/usr/bin/true")
            .args(args)
            .output()
            .unwrap();
        assert!(out.status.success(), "{args:?}: {out:?}");
        assert!(out.stderr.is_empty(), "{args:?}: {out:?}");
        serde_json::from_slice(&out.stdout).unwrap()
    }
    for serving in [false, true] {
        let mut pilot = Pilot::new(None);
        if serving {
            pilot.start();
        }
        let created = call(
            &pilot,
            &[
                "dashboard",
                "create",
                "--title",
                "Release dashboard",
                "--json",
            ],
        );
        assert_eq!(created["opened"], false);
        assert!(pilot.opened().is_empty());
        let id = created["pageId"].as_str().unwrap();
        let source = pilot.root.join("source.html");
        fs::write(&source, "<h1 id=\"plan\">Source</h1>").unwrap();
        let target = call(
            &pilot,
            &[
                "page",
                "create",
                "--html",
                "--reason",
                "Exercise the HTML source path",
                "--title",
                "Source",
                "--layout",
                "column",
                "--file",
                source.to_str().unwrap(),
                "--no-open",
                "--json",
            ],
        );
        let page_id = target["pageId"].as_str().unwrap();
        let first = "10000000-0000-4000-8000-000000000001";
        let second = "10000000-0000-4000-8000-000000000002";
        let file = pilot.root.join("action.json");
        let mut before = call(&pilot, &["dashboard", "read", id, "--json"]);
        assert_eq!(before["pageType"], "shell");
        assert_eq!(before["shell"], json!({"version":1,"items":{},"order":[]}));
        assert!(before.get("source").is_none());
        let initial_revision = before["revision"].as_str().unwrap().to_owned();
        let mut summary = Value::Null;
        for (name, body) in [
            (
                "item-add",
                json!({"itemId":first,"item":{"kind":"page","pageId":page_id}}),
            ),
            (
                "reading-suggest",
                json!({"itemId":second,"pageId":page_id,"readingId":"30000000-0000-4000-8000-000000000001"}),
            ),
            ("item-move", json!({"itemId":second,"beforeId":first})),
            ("item-move", json!({"itemId":second,"beforeId":second})),
            (
                "item-set",
                json!({"itemId":first,"item":{"kind":"anchor","pageId":page_id,"anchor":"plan"}}),
            ),
            (
                "summary-set",
                json!({"line1":"Release plan","line2":"Read before the release"}),
            ),
            ("summary-clear", json!({})),
            ("summary-clear", json!({})),
            ("item-remove", json!({"itemId":first})),
        ] {
            fs::write(&file, body.to_string()).unwrap();
            let mut args = vec![
                "dashboard",
                name,
                id,
                "--expected-revision",
                before["revision"].as_str().unwrap(),
                "--json",
            ];
            if name != "summary-clear" {
                args.extend(["--file", file.to_str().unwrap()]);
            }
            let outcome = call(&pilot, &args);
            assert_eq!(
                outcome["changed"],
                !(name == "summary-clear" && before["shell"].get("summary").is_none()
                    || name == "item-move" && body["itemId"] == body["beforeId"])
            );
            before = call(&pilot, &["dashboard", "read", id, "--json"]);
            if name == "summary-set" {
                summary = before["shell"]["summary"].clone();
                tmt_colab_model::values::generated_id(
                    summary["attribution"]["writerId"].as_str().unwrap(),
                )
                .unwrap();
                assert!(summary["attribution"]["timeMs"].as_u64().unwrap() > 0);
                assert_eq!(
                    summary["attribution"]["displayAgent"],
                    json!({"id":"50000000-0000-1000-8000-000000000001","name":"Fixture agent"})
                );
            }
            if name == "item-move" {
                assert_eq!(before["shell"]["order"], json!([second, first]));
            }
        }
        assert!(!summary.is_null());
        assert_eq!(before["shell"]["order"], json!([second]));
        refusal(
            &pilot,
            &["page", "read", id, "--json"],
            "dashboard read PAGE",
        );
        refusal(
            &pilot,
            &["dashboard", "read", page_id, "--json"],
            "page read PAGE",
        );
        let blocks = call(
            &pilot,
            &["page", "create", "--title", "Tasks", "--no-open", "--json"],
        );
        let blocks_id = blocks["pageId"].as_str().unwrap();
        refusal(
            &pilot,
            &["dashboard", "read", blocks_id, "--json"],
            "block ls PAGE",
        );
        let inserted = call(
            &pilot,
            &[
                "block", "insert", blocks_id, "--type", "todo", "--text", "Release", "--json",
            ],
        );
        let todo = inserted["blockIds"][0].as_str().unwrap();
        refusal(
            &pilot,
            &[
                "block",
                "props",
                blocks_id,
                todo,
                "--set",
                "due=tomorrow",
                "--json",
            ],
            "YYYY-MM-DD",
        );
        call(
            &pilot,
            &[
                "block",
                "props",
                blocks_id,
                todo,
                "--set",
                "due=2026-11-22",
                "--json",
            ],
        );
        let list = call(&pilot, &["ls", "--json", "--work"]);
        let row = list["pages"]
            .as_array()
            .unwrap()
            .iter()
            .find(|row| row["pageId"] == blocks_id)
            .unwrap();
        assert_eq!(row["summary"]["todos"][0]["due"], "2026-11-22", "{row}");
        call(
            &pilot,
            &[
                "block", "props", blocks_id, todo, "--unset", "due", "--json",
            ],
        );
        before = call(&pilot, &["dashboard", "read", id, "--json"]);
        for (action, body, expected) in [
            (
                "item-add",
                json!({"itemId":second,"item":{"kind":"page","pageId":page_id}}),
                second,
            ),
            (
                "summary-set",
                json!({"line1":"a".repeat(25),"line2":"ok"}),
                "line1 is limited to 24",
            ),
            (
                "summary-set",
                json!({"line1":"ok","line2":"a".repeat(61)}),
                "line2 is limited to 60",
            ),
        ] {
            fs::write(&file, body.to_string()).unwrap();
            refusal(
                &pilot,
                &[
                    "dashboard",
                    action,
                    id,
                    "--expected-revision",
                    before["revision"].as_str().unwrap(),
                    "--file",
                    file.to_str().unwrap(),
                    "--json",
                ],
                expected,
            );
        }
        // Neither removing the reference nor suggesting a reading changes the source page.
        assert_eq!(
            call(&pilot, &["page", "read", page_id, "--json"])["source"],
            "<h1 id=\"plan\">Source</h1>"
        );
        let listed = call(&pilot, &["ls", "--json"]);
        assert!(
            listed["pages"]
                .as_array()
                .unwrap()
                .iter()
                .any(|p| p["pageId"] == id && p["title"] == "Release dashboard")
        );
        fs::write(&file, json!({"itemId":second}).to_string()).unwrap();
        let stale = pilot
            .command()
            .env("TMT_AGENT", "1")
            .env("BROWSER", "/usr/bin/true")
            .args([
                "dashboard",
                "item-remove",
                id,
                "--expected-revision",
                &initial_revision,
                "--file",
                file.to_str().unwrap(),
                "--json",
            ])
            .output()
            .unwrap();
        assert!(!stale.status.success());
        assert_eq!(
            serde_json::from_slice::<Value>(&stale.stdout).unwrap()["error"]["code"],
            "COLAB_STALE_BASE"
        );
        fs::write(&file, json!({"itemId":second,"seen":true}).to_string()).unwrap();
        let invalid = pilot
            .command()
            .env("TMT_AGENT", "1")
            .env("BROWSER", "/usr/bin/true")
            .args([
                "dashboard",
                "item-remove",
                id,
                "--expected-revision",
                before["revision"].as_str().unwrap(),
                "--file",
                file.to_str().unwrap(),
                "--json",
            ])
            .output()
            .unwrap();
        assert!(!invalid.status.success());
        assert_eq!(
            serde_json::from_slice::<Value>(&invalid.stdout).unwrap()["error"]["code"],
            "COLAB_INPUT_INVALID"
        );
        assert_eq!(
            call(&pilot, &["dashboard", "read", id, "--json"])["revision"],
            before["revision"]
        );
        for name in ["read", "write"] {
            let mut args = vec!["page", name, id, "--json"];
            if name == "write" {
                args.extend(["--file", source.to_str().unwrap()]);
            }
            let out = pilot
                .command()
                .env("TMT_AGENT", "1")
                .env("BROWSER", "/usr/bin/true")
                .args(args)
                .output()
                .unwrap();
            assert!(!out.status.success());
            assert_eq!(
                serde_json::from_slice::<Value>(&out.stdout).unwrap()["error"]["code"],
                "COLAB_INPUT_INVALID"
            );
        }
        let destination = pilot.root.join("export");
        fs::create_dir(&destination).unwrap();
        let exported = call(
            &pilot,
            &[
                "export",
                id,
                "--dir",
                destination.to_str().unwrap(),
                "--json",
            ],
        );
        let directory = PathBuf::from(exported["directory"].as_str().unwrap());
        assert!(
            exported["disclosure"]
                .as_str()
                .unwrap()
                .contains("shell.json")
        );
        assert!(!directory.join("page.html").exists());
        assert_eq!(
            serde_json::from_slice::<Value>(&fs::read(directory.join("shell.json")).unwrap())
                .unwrap(),
            before["shell"]
        );
        if serving {
            pilot.stop();
        }
        // Advance through the real owner path while stopped, then read the new epoch.
        let layout = tmt_colab::keyring::Layout::existing(&pilot.root.join("selected"))
            .unwrap()
            .unwrap();
        let _lock = layout.serve_lock().unwrap();
        let key = tmt_colab::keyring::Keyring::read(&layout).unwrap();
        let mut store = tmt_colab::store::Store::write_existing(&layout).unwrap();
        let head = store
            .owner_head(&key.space_id, &key.owner_public())
            .unwrap()
            .unwrap();
        let mut engine = tmt_colab::transitions::Engine::with_decoder_config(
            support::decoder_config(BINARY.into()),
        )
        .unwrap();
        let now = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .unwrap()
            .as_millis() as u64;
        engine
            .advance_epoch(
                &mut store,
                &key,
                tmt_colab::transitions::EpochAdvance {
                    operation_id: "40000000-0000-4000-8000-000000000099",
                    expected_revision: head.revision,
                    page: id,
                },
                now,
            )
            .unwrap();
        store.close().unwrap();
        drop(_lock);
        let advanced = call(&pilot, &["dashboard", "read", id, "--json"]);
        assert_eq!(advanced["epoch"], "2");
        assert_eq!(advanced["shell"], before["shell"]);
    }
}

#[test]
fn create_initializes_fresh_space_then_read_write_and_list_work_offline_and_serving() {
    for serving in [false, true] {
        let mut pilot = Pilot::new(None);
        assert_eq!(pilot.call(&["ls", "--json"])["pages"], json!([]));
        if serving {
            pilot.start();
        }
        let source = "<h1>Created 🐈</h1>\r\n";
        let file = pilot.root.join("initial.html");
        fs::write(&file, source).unwrap();
        let created = pilot.call(&[
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Fresh 🐈",
            "--layout",
            "column",
            "--file",
            file.to_str().unwrap(),
            "--json",
        ]);
        let id = created["pageId"].as_str().unwrap();
        tmt_colab_model::values::generated_id(id).unwrap();
        assert_eq!(created["title"], "Fresh 🐈");
        assert_eq!(created["path"], format!("/colab/p/{}", &id[..8]));
        assert_eq!(created["membershipHead"]["revision"], "2");
        let read = pilot.call(&["page", "read", id, "--json"]);
        assert_eq!(read["source"], source);
        assert_eq!(read["title"], "Fresh 🐈");
        assert_eq!(read["epoch"], "1");
        fs::write(&file, "<p>Edited</p>").unwrap();
        pilot.patch_call(
            id,
            &[
                "--file",
                file.to_str().unwrap(),
                "--expected-revision",
                read["revision"].as_str().unwrap(),
                "--json",
            ],
        );
        let edited = pilot.call(&["page", "read", id, "--json"]);
        assert_eq!(edited["source"], "<p>Edited</p>");
        assert_eq!(edited["title"], "Fresh 🐈");
        let listed = pilot.call(&["ls", "--json"]);
        assert_eq!(listed["pages"].as_array().unwrap().len(), 1);
        assert_eq!(listed["pages"][0]["pageId"], id);
        assert_eq!(listed["pages"][0]["title"], "Fresh 🐈");
        assert_eq!(listed["pages"][0]["sharing"], "private");
        if serving {
            pilot.stop();
        }
    }
}
/// The one command a write or patch receipt names when the edit went off-guidance (#5029).
const EDITING_READ: &str = "tmt colab skill editing";
#[test]
fn an_edit_names_the_editing_reference_only_when_it_went_off_guidance() {
    let pilot = Pilot::new(None);
    let rows: String = (0..120)
        .map(|n| format!("<p>Row {n} of the plan</p>\n"))
        .collect();
    assert!(rows.len() > 2048, "{}", rows.len());
    let file = pilot.root.join("page.html");
    let path = file.to_str().unwrap();
    fs::write(&file, &rows).unwrap();
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Plan",
        "--layout",
        "column",
        "--file",
        path,
        "--json",
    ]);
    let id = created["pageId"].as_str().unwrap().to_owned();
    let quiet = |receipt: &Value| {
        assert!(receipt.get("read").is_none(), "{receipt}");
        assert_eq!(receipt["warnings"], json!([]), "{receipt}");
    };

    // A small patch is the normal edit: the receipt names nothing.
    quiet(&pilot.call(&[
        "page",
        "patch",
        &id,
        "--find",
        "Row 7 of",
        "--replace",
        "Row seven of",
        "--json",
    ]));
    let normal = pilot
        .command()
        .args([
            "page",
            "patch",
            &id,
            "--find",
            "Row 10 of",
            "--replace",
            "Row ten of",
        ])
        .output()
        .unwrap();
    assert!(normal.status.success(), "{normal:?}");
    assert!(normal.stderr.is_empty(), "{normal:?}");
    // So is a whole-source write that moves one line.
    let source = pilot.call(&["page", "read", &id, "--json"])["source"]
        .as_str()
        .unwrap()
        .replace("Row 8 of", "Row eight of");
    fs::write(&file, &source).unwrap();
    quiet(&pilot.patch_call(&id, &["--file", path, "--json"]));

    // A lint warning in the result names the reference, on a patch...
    let warned = pilot.call(&[
        "page",
        "patch",
        &id,
        "--find",
        "Row 9 of",
        "--replace",
        "<span class=\"tmt-ui-nonexistent\">Row nine</span> of",
        "--json",
    ]);
    assert!(
        !warned["warnings"].as_array().unwrap().is_empty(),
        "{warned}"
    );
    assert_eq!(warned["read"], json!([EDITING_READ]), "{warned}");
    // Appending more than the page holds touches none of what was there.
    let current = pilot.call(&["page", "read", &id, "--json"])["source"]
        .as_str()
        .unwrap()
        .replace(
            "<span class=\"tmt-ui-nonexistent\">Row nine</span> of",
            "Row nine of",
        );
    fs::write(&file, format!("{current}{}", rows.repeat(2))).unwrap();
    quiet(&pilot.patch_call(&id, &["--file", path, "--json"]));
    // ...and a rewrite of most of a page of 2 KiB or more does too, with nothing to lint.
    fs::write(&file, varied_source(7, 4096)).unwrap();
    let rewritten = pilot.patch_call(&id, &["--file", path, "--json"]);
    assert_eq!(
        rewritten["warnings"][0]["code"], "large-patch",
        "{rewritten}"
    );
    assert_eq!(rewritten["read"], json!([EDITING_READ]), "{rewritten}");
    // The human result says so on stderr, once; a normal edit prints nothing there.
    fs::write(&file, varied_source(9, 4096)).unwrap();
    let human = pilot
        .patch_command(&id)
        .args(["--file", path])
        .output()
        .unwrap();
    let stderr = String::from_utf8(human.stderr).unwrap();
    assert!(human.status.success(), "{stderr}");
    assert_eq!(stderr.matches(EDITING_READ).count(), 1, "{stderr}");
    assert!(
        !String::from_utf8(human.stdout)
            .unwrap()
            .contains(EDITING_READ)
    );
}
#[test]
fn existing_page_writes_are_refused_without_reading_the_source_or_changing_state() {
    for serving in [false, true] {
        let mut pilot = Pilot::new(None);
        if serving {
            pilot.start();
        }
        let file = pilot.root.join("initial.html");
        fs::write(&file, "<p>original</p>").unwrap();
        let created = pilot.call(&[
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Patch only",
            "--layout",
            "column",
            "--file",
            file.to_str().unwrap(),
            "--json",
        ]);
        let id = created["pageId"].as_str().unwrap();
        let before = pilot.call(&["page", "read", id, "--json"]);
        let refused = failure(
            &pilot,
            &[
                "page",
                "write",
                id,
                "--file",
                "/does-not-exist.html",
                "--json",
            ],
            "COLAB_INPUT_INVALID",
        );
        assert!(
            refused["error"]["message"]
                .as_str()
                .unwrap()
                .contains("page patch")
        );
        let after = pilot.call(&["page", "read", id, "--json"]);
        assert_eq!(after["source"], before["source"]);
        assert_eq!(after["revision"], before["revision"]);
        assert_eq!(after["usage"], before["usage"]);
    }
}

#[test]
fn multiple_find_replace_pairs_commit_together_and_large_patches_warn() {
    let pilot = Pilot::new(None);
    let file = pilot.root.join("initial.html");
    fs::write(&file, "<p>alpha</p>\n<p>beta</p>\n").unwrap();
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Atomic pairs",
        "--layout",
        "column",
        "--file",
        file.to_str().unwrap(),
        "--json",
    ]);
    let id = created["pageId"].as_str().unwrap();
    let before = pilot.call(&["page", "read", id, "--json"]);
    let patched = pilot.call(&[
        "page",
        "patch",
        id,
        "--find",
        "alpha",
        "--replace",
        "ALPHA",
        "--find",
        "beta",
        "--replace",
        "BETA",
        "--json",
    ]);
    assert_eq!(patched["changed"], true);
    assert_eq!(patched["count"], 1);
    let after = pilot.call(&["page", "read", id, "--json"]);
    assert_eq!(after["source"], "<p>ALPHA</p>\n<p>BETA</p>\n");
    assert_ne!(after["revision"], before["revision"]);
    failure(
        &pilot,
        &[
            "page",
            "patch",
            id,
            "--find",
            "ALPHA",
            "--replace",
            "changed",
            "--find",
            "missing",
            "--replace",
            "x",
            "--json",
        ],
        "COLAB_PATCH_CONFLICT",
    );
    assert_eq!(
        pilot.call(&["page", "read", id, "--json"])["revision"],
        after["revision"]
    );
    let warned = pilot.call(&[
        "page",
        "patch",
        id,
        "--find",
        after["source"].as_str().unwrap(),
        "--replace",
        "completely different",
        "--json",
    ]);
    assert_eq!(warned["changed"], true);
    assert!(
        warned["warnings"]
            .as_array()
            .unwrap()
            .iter()
            .any(|warning| warning["code"] == "large-patch"),
        "{warned}"
    );
    assert_eq!(
        pilot.call(&["page", "read", id, "--json"])["source"],
        "completely different"
    );
    let human = pilot
        .command()
        .args([
            "page",
            "patch",
            id,
            "--find",
            "completely different",
            "--replace",
            "another revision",
        ])
        .output()
        .unwrap();
    assert!(human.status.success(), "{human:?}");
    let warning = String::from_utf8(human.stderr).unwrap();
    assert!(
        warning.contains("warning") && warning.contains("smaller anchored patches"),
        "{warning}"
    );
}

#[test]
fn patch_warning_counts_removed_bytes_and_keeps_half_appends_and_noops_quiet() {
    let pilot = Pilot::new(None);
    let file = pilot.root.join("initial.html");
    fs::write(&file, "abcdefgh").unwrap();
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Warning boundary",
        "--layout",
        "column",
        "--file",
        file.to_str().unwrap(),
        "--json",
    ]);
    let id = created["pageId"].as_str().unwrap();
    for (find, replace) in [
        ("abcd", "ABCD"),
        ("ABCD", "ABCD"),
        ("ABCD", "ABCD more appended"),
    ] {
        let receipt = pilot.call(&[
            "page",
            "patch",
            id,
            "--find",
            find,
            "--replace",
            replace,
            "--json",
        ]);
        assert_eq!(receipt["warnings"], json!([]), "{receipt}");
    }
    let current = pilot.call(&["page", "read", id, "--json"]);
    let changed = pilot.call(&[
        "page",
        "patch",
        id,
        "--find",
        current["source"].as_str().unwrap(),
        "--replace",
        "another passage",
        "--strict",
        "--json",
    ]);
    assert_eq!(changed["changed"], true);
    assert_eq!(changed["warnings"][0]["code"], "large-patch");
    for flags in [
        vec!["--find", "another", "--replace", "x", "--find", "passage"],
        vec!["--find-file", "-", "--replace-file", "-"],
    ] {
        let mut args = vec!["page", "patch", id];
        args.extend(flags);
        args.push("--json");
        failure(&pilot, &args, "COLAB_INPUT_INVALID");
    }
}

#[test]
fn a_patch_of_two_far_apart_pairs_costs_the_edits_and_not_the_text_between_them() {
    let pilot = Pilot::new(None);
    let page: String = (0..400)
        .map(|n| format!("<p>第{n}行 🐈 row {n} 漢字 ✓</p>\n"))
        .collect();
    let file = pilot.root.join("page.html");
    let path = file.to_str().unwrap();
    fs::write(&file, &page).unwrap();
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Plan",
        "--layout",
        "column",
        "--file",
        path,
        "--json",
    ]);
    let id = created["pageId"].as_str().unwrap().to_owned();
    let edited =
        page.replacen("row 5 ", "ROW FIVE 🐕 ", 1)
            .replacen("row 395 ", "ROW 395 🐕🐕 ", 1);
    fs::write(&file, &edited).unwrap();
    let written = pilot.call(&[
        "page",
        "patch",
        &id,
        "--find",
        "row 5 ",
        "--replace",
        "ROW FIVE 🐕 ",
        "--find",
        "row 395 ",
        "--replace",
        "ROW 395 🐕🐕 ",
        "--json",
    ]);
    assert_eq!(written["changed"], true, "{written}");
    assert_eq!(written["update"]["count"], 1, "{written}");
    // The two changed regions, not the ~16 KB between them.
    let bytes = written["update"]["bytes"].as_u64().unwrap();
    assert!(bytes < 1_500, "{written}");
    assert_eq!(
        pilot.call(&["page", "read", &id, "--json"])["source"],
        edited
    );
    // A patch of two distant hunks costs the same way and leaves the page byte-exact.
    let patched = pilot.call(&[
        "page",
        "patch",
        &id,
        "--find",
        "ROW FIVE 🐕 ",
        "--replace",
        "row 5 ",
        "--json",
    ]);
    assert!(
        patched["update"]["bytes"].as_u64().unwrap() < 1_500,
        "{patched}"
    );
}
/// Printable text that shares no run longer than a few bytes with any other seed's output, so a
/// replacement is a full rewrite of the page rather than a small diff.
fn varied_source(seed: u64, bytes: usize) -> String {
    let mut state = seed.wrapping_mul(0x9e37_79b9_7f4a_7c15) | 1;
    let mut text = String::with_capacity(bytes + 64);
    while text.len() < bytes {
        state ^= state << 13;
        state ^= state >> 7;
        state ^= state << 17;
        text.push(char::from(b'a' + (state % 26) as u8));
        if state.is_multiple_of(61) {
            text.push_str("\r\n");
        }
    }
    text.truncate(bytes);
    text
}
#[test]
fn page_compact_combines_this_devices_changes_and_reports_usage_offline_and_serving() {
    for serving in [false, true] {
        let mut pilot = Pilot::new(None);
        if serving {
            pilot.start();
        }
        let file = pilot.root.join("source.html");
        fs::write(&file, "<p>first</p>").unwrap();
        let created = pilot.call(&[
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Compact",
            "--layout",
            "column",
            "--file",
            file.to_str().unwrap(),
            "--json",
        ]);
        let id = created["pageId"].as_str().unwrap();
        let mut written = Value::Null;
        for i in 0..6 {
            fs::write(&file, format!("<p>first</p><p>{i}</p>")).unwrap();
            written = pilot.patch_call(id, &["--file", file.to_str().unwrap(), "--json"]);
        }
        let read = pilot.call(&["page", "read", id, "--json"]);
        let usage = &read["usage"];
        assert_eq!(
            written["usage"], *usage,
            "a write reports the page as read next"
        );
        assert!(usage["updates"].as_u64().unwrap() >= 6, "{usage}");
        assert_eq!(usage["updateLimit"], 200);
        assert_eq!(usage["tailBytesLimit"], 4 * 1024 * 1024);
        assert_eq!(usage["checkpointBytes"], 0);
        assert_eq!(
            usage["percent"],
            usage["updates"].as_u64().unwrap() * 100 / 200
        );

        let compacted = pilot.call(&["page", "compact", id, "--json"]);
        assert_eq!(compacted["compacted"], true, "{compacted}");
        assert_eq!(compacted["pageId"], id);
        assert_eq!(
            compacted["before"], *usage,
            "the report starts where read ended"
        );
        assert!(
            compacted["mergedObjects"].as_u64().unwrap() >= 6,
            "{compacted}"
        );
        assert_eq!(compacted["sourceSha256"], written["sourceSha256"]);
        assert!(
            compacted["after"]["updates"].as_u64().unwrap()
                < compacted["before"]["updates"].as_u64().unwrap()
        );
        assert!(compacted["after"]["checkpointBytes"].as_u64().unwrap() > 0);
        let after = pilot.call(&["page", "read", id, "--json"]);
        assert_eq!(after["usage"], compacted["after"]);
        assert_eq!(
            after["source"], read["source"],
            "the source is byte-identical"
        );

        // Nothing is left on this device, so a second run reports that and writes nothing.
        let again = pilot.call(&["page", "compact", id, "--json"]);
        assert_eq!(again["compacted"], false, "{again}");
        assert_eq!(again["skipped"], "nothing-to-combine");
        assert_eq!(again["before"], again["after"]);
        assert_eq!(
            pilot.call(&["page", "read", id, "--json"])["revision"],
            after["revision"]
        );

        // Human output names the outcome and both usages.
        fs::write(&file, "<p>first</p><p>again</p>").unwrap();
        pilot.patch_call(id, &["--file", file.to_str().unwrap(), "--json"]);
        let human = pilot
            .command()
            .args(["page", "compact", id])
            .output()
            .unwrap();
        assert!(human.status.success(), "{human:?}");
        let shown = String::from_utf8(human.stdout).unwrap();
        assert!(shown.contains("PAGE COMPACTED"), "{shown}");
        for label in ["before", "after", "covers", "source"] {
            assert!(shown.contains(label), "{label} in {shown}");
        }
        assert!(shown.contains("of 200 changes"), "{shown}");
    }
}

#[test]
fn a_write_reports_the_size_of_the_update_it_committed_offline_and_serving() {
    const SIZE: usize = 300 * 1024;
    for serving in [false, true] {
        let mut pilot = Pilot::new(None);
        if serving {
            pilot.start();
        }
        let file = pilot.root.join("source.html");
        let first = varied_source(1, SIZE);
        fs::write(&file, &first).unwrap();
        let created = pilot.call(&[
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Sized",
            "--layout",
            "column",
            "--file",
            file.to_str().unwrap(),
            "--json",
        ]);
        let id = created["pageId"].as_str().unwrap();
        let write = |args: &[&str]| {
            pilot
                .patch_command(id)
                .args(["--file", file.to_str().unwrap()])
                .args(args)
                .output()
                .unwrap()
        };
        let json = |args: &[&str]| -> Value {
            let output = write(&[args, &["--json"]].concat());
            assert!(output.status.success(), "{output:?}");
            serde_json::from_slice(&output.stdout).unwrap()
        };
        // One character in the middle of a 300 KiB page is one small update, not a page.
        let middle = SIZE / 2;
        let mut edited = first.clone().into_bytes();
        edited[middle] = if edited[middle] == b'z' { b'y' } else { b'z' };
        let edited = String::from_utf8(edited).unwrap();
        fs::write(&file, &edited).unwrap();
        let small = json(&[]);
        assert_eq!(small["changed"], true);
        assert_eq!(small["update"]["count"], 1, "{small}");
        assert_eq!(small["update"]["count"], small["count"]);
        assert_eq!(small["update"]["minimal"], true);
        let bytes = small["update"]["bytes"].as_u64().unwrap();
        assert!(
            0 < bytes && bytes < 2_048,
            "one character cost {bytes} bytes"
        );
        // A full rewrite reports what it really carried, so the number is a measurement.
        let rewritten = varied_source(2, SIZE / 3);
        fs::write(&file, &rewritten).unwrap();
        let large = json(&[]);
        assert!(
            large["update"]["bytes"].as_u64().unwrap() >= (SIZE / 3) as u64,
            "{large}"
        );
        assert_eq!(large["update"]["count"], large["count"]);
        assert_eq!(large["update"]["minimal"], true);
        // Nothing to publish: no batch, no `minimal`.
        let none = json(&[]);
        assert_eq!(none["changed"], false);
        assert_eq!(none["update"], json!({"count": 0, "bytes": 0}));
        // Human output adds one line, and it is the same measurement.
        fs::write(&file, &edited).unwrap();
        let human = write(&[]);
        assert!(human.status.success(), "{human:?}");
        let shown = String::from_utf8(human.stdout).unwrap();
        assert!(shown.contains("PAGE PATCHED"), "{shown}");
        assert!(
            shown
                .lines()
                .any(|line| line.contains("update") && line.contains("bytes")),
            "{shown}"
        );
        let human = write(&[]);
        let shown = String::from_utf8(human.stdout).unwrap();
        assert!(
            shown.contains("PAGE UNCHANGED")
                && shown
                    .lines()
                    .any(|line| line.contains("update") && line.contains("none")),
            "{shown}"
        );
        if serving {
            pilot.stop();
        }
    }
}
fn borrowed(parts: &[String]) -> Vec<&str> {
    parts.iter().map(String::as_str).collect()
}
fn sha256_hex(text: &str) -> String {
    use sha2::{Digest, Sha256};
    Sha256::digest(text.as_bytes())
        .iter()
        .map(|byte| format!("{byte:02x}"))
        .collect()
}
#[test]
fn a_patch_changes_only_the_addressed_text_and_refuses_when_its_anchor_moved() {
    for serving in [false, true] {
        let mut pilot = Pilot::new(None);
        if serving {
            pilot.start();
        }
        let file = pilot.root.join("source.html");
        let filler = varied_source(7, 60 * 1024);
        let mut source = format!(
            "<p>alpha</p>\n<p>beta</p>\n<p>gamma</p>\n<p>beta</p>\n{filler}\n<p>omega</p>\n"
        );
        fs::write(&file, &source).unwrap();
        let created = pilot.call(&[
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Patched",
            "--layout",
            "column",
            "--file",
            file.to_str().unwrap(),
            "--json",
        ]);
        let id = created["pageId"].as_str().unwrap().to_owned();
        let read = || pilot.call(&["page", "read", &id, "--json"]);
        let patch = |args: &[&str]| -> Value {
            let mut command = vec!["page", "patch", &id];
            command.extend_from_slice(args);
            command.push("--json");
            pilot.call(&command)
        };
        let refused = |args: &[&str]| -> Value {
            let mut command = vec!["page", "patch", &id];
            command.extend_from_slice(args);
            command.push("--json");
            failure_args(&pilot, &command)
        };
        let write = |text: &str| {
            fs::write(&file, text).unwrap();
            pilot.patch_call(&id, &["--file", file.to_str().unwrap(), "--json"]);
        };

        // One exact find: only that passage changes, as one small update.
        let done = patch(&["--find", "<p>gamma</p>", "--replace", "<p>GAMMA</p>"]);
        assert_eq!(done["changed"], true);
        assert_eq!(done["update"]["count"], 1, "{done}");
        assert!(done["update"]["bytes"].as_u64().unwrap() < 2_048, "{done}");
        source = source.replacen("<p>gamma</p>", "<p>GAMMA</p>", 1);
        assert_eq!(read()["source"], source);

        // A missing or ambiguous anchor refuses and writes nothing.
        let before = read();
        let ambiguous = refused(&["--find", "<p>beta</p>", "--replace", "x"]);
        assert_eq!(ambiguous["error"]["code"], "COLAB_PATCH_CONFLICT");
        assert!(
            ambiguous["error"]["message"]
                .as_str()
                .unwrap()
                .contains("2 times"),
            "{ambiguous}"
        );
        let missing = refused(&["--find", "<p>nope</p>", "--replace", "x"]);
        assert_eq!(missing["error"]["code"], "COLAB_PATCH_CONFLICT");
        assert_eq!(read(), before, "a refused patch wrote something");
        // A find without its replacement is input, not a conflict.
        let incomplete = refused(&["--find", "<p>omega</p>"]);
        assert_eq!(incomplete["error"]["code"], "COLAB_INPUT_INVALID");

        // An edit elsewhere does not stand in the way: the anchor is the text, not the page.
        let top = format!("<p>top</p>\n{source}");
        write(&top);
        source = top;
        let merged = patch(&["--find", "<p>omega</p>", "--replace", "<p>OMEGA</p>"]);
        assert_eq!(merged["changed"], true);
        source = source.replacen("<p>omega</p>", "<p>OMEGA</p>", 1);
        assert_eq!(read()["source"], source);
        // ...but the whole-page fence still refuses it when asked.
        let stale = before["revision"].as_str().unwrap();
        let fenced = refused(&[
            "--find",
            "<p>OMEGA</p>",
            "--replace",
            "<p>Omega</p>",
            "--expected-revision",
            stale,
        ]);
        assert_eq!(fenced["error"]["code"], "COLAB_STALE_BASE");
        assert_eq!(read()["source"], source);
        // An edit on the anchor itself refuses it.
        let moved = source.replacen("<p>OMEGA</p>", "<p>Omega</p>", 1);
        write(&moved);
        source = moved;
        let changed = refused(&["--find", "<p>OMEGA</p>", "--replace", "<p>Z</p>"]);
        assert_eq!(changed["error"]["code"], "COLAB_PATCH_CONFLICT");
        assert_eq!(read()["source"], source);

        // A line range applies only while its lines still hash to what was read.
        let replacement = pilot.root.join("lines.html");
        fs::write(&replacement, "<p>ALPHA</p>\n<p>BETA</p>\n").unwrap();
        let hash = sha256_hex("<p>top</p>\n<p>alpha</p>\n");
        let lines = |range: &str, hash: &str| {
            [
                "--lines".to_owned(),
                range.to_owned(),
                "--range-sha256".to_owned(),
                hash.to_owned(),
                "--file".to_owned(),
                replacement.to_str().unwrap().to_owned(),
            ]
        };
        let stale_hash = lines("1:2", &sha256_hex("<p>alpha</p>\n<p>beta</p>\n"));
        assert_eq!(
            refused(&borrowed(&stale_hash))["error"]["code"],
            "COLAB_PATCH_CONFLICT"
        );
        let past_end = lines("999999:999999", &hash);
        assert_eq!(
            refused(&borrowed(&past_end))["error"]["code"],
            "COLAB_PATCH_CONFLICT"
        );
        assert_eq!(read()["source"], source);
        let held = lines("1:2", &hash);
        let applied = patch(&borrowed(&held));
        assert_eq!(applied["changed"], true);
        source = source.replacen(
            "<p>top</p>\n<p>alpha</p>\n",
            "<p>ALPHA</p>\n<p>BETA</p>\n",
            1,
        );
        assert_eq!(read()["source"], source);

        // A unified diff applies all of its hunks or none of them.
        let diff = pilot.root.join("change.diff");
        fs::write(
            &diff,
            "--- a/page.html\n+++ b/page.html\n@@ -1,2 +1,2 @@\n <p>ALPHA</p>\n-<p>BETA</p>\n+<p>Beta</p>\n@@ -3,1 +3,1 @@\n-<p>not there</p>\n+<p>x</p>\n",
        )
        .unwrap();
        let bad = refused(&["--diff", diff.to_str().unwrap()]);
        assert_eq!(bad["error"]["code"], "COLAB_PATCH_CONFLICT");
        assert!(
            bad["error"]["message"].as_str().unwrap().contains("Hunk 2"),
            "{bad}"
        );
        assert_eq!(read()["source"], source, "one failed hunk wrote the other");
        fs::write(
            &diff,
            "--- a/page.html\n+++ b/page.html\n@@ -1,2 +1,2 @@\n <p>ALPHA</p>\n-<p>BETA</p>\n+<p>Beta</p>\n",
        )
        .unwrap();
        let applied = patch(&["--diff", diff.to_str().unwrap()]);
        assert_eq!(applied["changed"], true);
        source = source.replacen("<p>BETA</p>", "<p>Beta</p>", 1);
        assert_eq!(read()["source"], source);

        // The markup check runs on the result: --strict refuses findings, and nothing is written.
        let dirty = dirty_page();
        let strict = refused(&["--find", "<p>ALPHA</p>", "--replace", &dirty, "--strict"]);
        assert_eq!(strict["error"]["code"], "COLAB_PAGE_CHECK");
        assert_eq!(read()["source"], source);
        // A source over the page limit is refused at the file before patch evaluation.
        let huge = pilot.root.join("huge.txt");
        fs::write(&huge, "x".repeat(2 * 1024 * 1024 + 1)).unwrap();
        let too_large = refused(&[
            "--find",
            "<p>ALPHA</p>",
            "--replace-file",
            huge.to_str().unwrap(),
        ]);
        assert_eq!(too_large["error"]["code"], "COLAB_CAPACITY");
        assert_eq!(read()["source"], source);
        // Nothing to change is a no-op, and the human output says so in one block.
        let same = patch(&["--find", "<p>ALPHA</p>", "--replace", "<p>ALPHA</p>"]);
        assert_eq!(same["changed"], false);
        assert_eq!(same["update"], json!({"count": 0, "bytes": 0}));
        let human = pilot
            .command()
            .args([
                "page",
                "patch",
                &id,
                "--find",
                "<p>ALPHA</p>",
                "--replace",
                "<p>Alpha</p>",
            ])
            .output()
            .unwrap();
        assert!(human.status.success(), "{human:?}");
        assert!(
            String::from_utf8(human.stdout)
                .unwrap()
                .contains("PAGE PATCHED")
        );
        if serving {
            pilot.stop();
        }
    }
}
#[test]
fn an_offline_replace_combines_a_retained_own_tail_before_admitting_the_next_write() {
    use tmt_colab::{
        decoder::{ContentEdit, Decoder},
        keyring::{Keyring, Layout},
        page::{self, PublicationPreparation},
        store::Store,
    };
    const SIZE: usize = 1_536 * 1024;
    let pilot = Pilot::new(None);
    let file = pilot.root.join("source.html");
    fs::write(&file, varied_source(1, SIZE)).unwrap();
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Retained tail",
        "--layout",
        "column",
        "--file",
        file.to_str().unwrap(),
        "--json",
    ]);
    let id = created["pageId"].as_str().unwrap();
    let second = varied_source(2, SIZE);
    // Retain a real committed write without its best-effort combine. This is the exact
    // durable state left when that combine cannot finish; no timing race is needed.
    {
        let layout = Layout::existing(&pilot.root.join("selected"))
            .unwrap()
            .unwrap();
        let _lock = layout.serve_lock().unwrap();
        let key = Keyring::read(&layout).unwrap();
        let mut store = Store::write_existing(&layout).unwrap();
        let mut decoder = Decoder::with_config(support::decoder_config(BINARY.into())).unwrap();
        let now = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .unwrap()
            .as_millis() as u64;
        let PublicationPreparation::Write(frozen) = page::prepare_publication(
            &store,
            &key,
            id,
            ContentEdit {
                layout: None,
                source: &second,
                publisher_agent: Some("Fixture agent"),
                attachments: None,
            },
            None,
            &mut decoder,
            now,
        )
        .unwrap() else {
            panic!("replacement must prepare a write")
        };
        page::commit_publication(
            &mut store,
            &key,
            frozen.job(),
            frozen.packet(),
            frozen.chain(),
            now,
        )
        .unwrap();
        store.close().unwrap();
    }
    let before = pilot.call(&["page", "read", id, "--json"]);
    assert_eq!(before["source"], second);
    let retained = before["usage"]["tailBytes"].as_u64().unwrap();
    assert!(retained > 3 * 1024 * 1024, "{before}");
    assert_eq!(before["usage"]["checkpointBytes"], 0);
    fs::write(&file, &second).unwrap();
    let noop = pilot.patch_call(id, &["--file", file.to_str().unwrap(), "--json"]);
    assert_eq!(noop["changed"], false);
    assert_eq!(noop["revision"], before["revision"]);
    assert_eq!(noop["usage"]["tailBytes"], retained);
    fs::write(&file, varied_source(3, SIZE)).unwrap();
    let stale = format!("v1:{}", "0".repeat(64));
    failure(
        &pilot,
        &borrowed(&pilot.patch_args(
            id,
            &[
                "--file",
                file.to_str().unwrap(),
                "--expected-revision",
                &stale,
                "--json",
            ],
        )),
        "COLAB_STALE_BASE",
    );
    assert_eq!(
        pilot.call(&["page", "read", id, "--json"])["revision"],
        before["revision"]
    );
    let written = pilot.patch_call(
        id,
        &[
            "--file",
            file.to_str().unwrap(),
            "--expected-revision",
            before["revision"].as_str().unwrap(),
            "--json",
        ],
    );
    assert_eq!(written["changed"], true);
    let after = pilot.call(&["page", "read", id, "--json"]);
    assert_eq!(after["source"], varied_source(3, SIZE));
    assert_eq!(after["revision"], written["revision"]);
    assert!(after["usage"]["checkpointBytes"].as_u64().unwrap() > 0);
    assert!(after["usage"]["tailBytes"].as_u64().unwrap() < retained);
    // The following write fences on the committed checkpoint-inclusive revision.
    fs::write(&file, varied_source(4, SIZE)).unwrap();
    pilot.patch_call(
        id,
        &[
            "--file",
            file.to_str().unwrap(),
            "--expected-revision",
            after["revision"].as_str().unwrap(),
            "--json",
        ],
    );
    assert_eq!(
        pilot.call(&["page", "read", id, "--json"])["source"],
        varied_source(4, SIZE)
    );
}

#[test]
fn a_patch_reports_the_usage_a_fresh_read_reports_with_and_without_a_combine() {
    const SIZE: usize = 600 * 1024;
    for serving in [false, true] {
        let mut pilot = Pilot::new(None);
        if serving {
            pilot.start();
        }
        let file = pilot.root.join("source.html");
        fs::write(&file, "<p>first</p>").unwrap();
        let created = pilot.call(&[
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Usage",
            "--layout",
            "column",
            "--file",
            file.to_str().unwrap(),
            "--json",
        ]);
        let id = created["pageId"].as_str().unwrap();
        let mut combined = false;
        // Two small changes, then whole replacements whose tail passes the combine trigger.
        let sources = [
            "<p>first</p><p>1</p>".to_owned(),
            "<p>first</p><p>2</p>".to_owned(),
            varied_source(2, SIZE),
            varied_source(3, SIZE),
            varied_source(4, SIZE),
        ];
        for source in &sources {
            fs::write(&file, source).unwrap();
            let written = pilot.patch_call(id, &["--file", file.to_str().unwrap(), "--json"]);
            assert_eq!(written["changed"], true, "{written}");
            let read = pilot.call(&["page", "read", id, "--json"]);
            assert_eq!(read["source"], *source);
            assert_eq!(
                written["usage"], read["usage"],
                "a patch reports what a fresh read reports (serving: {serving})"
            );
            combined |= read["usage"]["checkpointBytes"].as_u64().unwrap() > 0;
        }
        assert!(combined, "a write combined its tail (serving: {serving})");
        if serving {
            pilot.stop();
        }
    }
}

#[test]
fn a_page_of_one_and_a_half_mib_is_replaced_whole_three_times_offline_and_serving() {
    const SIZE: usize = 1_536 * 1024;
    for serving in [false, true] {
        let mut pilot = Pilot::new(None);
        if serving {
            pilot.start();
        }
        let file = pilot.root.join("source.html");
        let first = varied_source(1, SIZE);
        fs::write(&file, &first).unwrap();
        let created = pilot.call(&[
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Large",
            "--layout",
            "column",
            "--file",
            file.to_str().unwrap(),
            "--json",
        ]);
        let id = created["pageId"].as_str().unwrap();
        let read = pilot.call(&["page", "read", id, "--json"]);
        assert_eq!(read["source"], first);
        let mut revisions = vec![read["revision"].as_str().unwrap().to_owned()];
        for seed in 2..=4 {
            let source = varied_source(seed, SIZE);
            fs::write(&file, &source).unwrap();
            let output = pilot
                .patch_command(id)
                .args(["--file", file.to_str().unwrap(), "--json"])
                .output()
                .unwrap();
            assert!(
                output.status.success(),
                "write {seed} (serving: {serving}): {output:?}"
            );
            let written: Value = serde_json::from_slice(&output.stdout).unwrap();
            assert_eq!(written["changed"], true);
            assert_eq!(written["pageId"], id);
            let read = pilot.call(&["page", "read", id, "--json"]);
            // The receipt carries the revision after the write's own combine, so it fences the next write.
            assert_eq!(written["revision"], read["revision"]);
            revisions.push(read["revision"].as_str().unwrap().to_owned());
            assert_eq!(
                read["source"], source,
                "write {seed} did not read back exactly"
            );
            let export = pilot.call(&[
                "export",
                id,
                "--dir",
                pilot.root.to_str().unwrap(),
                "--json",
            ]);
            let directory = PathBuf::from(export["directory"].as_str().unwrap());
            assert_eq!(
                fs::read(directory.join("page.html")).unwrap(),
                source.as_bytes(),
                "export differs after write {seed}"
            );
        }
        revisions.dedup();
        assert_eq!(revisions.len(), 4, "each replacement is its own revision");
        if serving {
            pilot.stop();
        }
    }
}
#[test]
fn a_write_names_its_limit_or_stale_base_and_changes_nothing_offline_and_serving() {
    for serving in [false, true] {
        let mut pilot = Pilot::new(None);
        if serving {
            pilot.start();
        }
        let file = pilot.root.join("source.html");
        fs::write(&file, "<p>Original</p>").unwrap();
        let created = pilot.call(&[
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Limits",
            "--layout",
            "column",
            "--file",
            file.to_str().unwrap(),
            "--json",
        ]);
        let id = created["pageId"].as_str().unwrap();
        let before = pilot.call(&["page", "read", id, "--json"]);
        let limit = tmt_colab::decoder::BASELINE_BYTES;
        fs::write(&file, "x".repeat(limit + 1)).unwrap();
        let refused = failure(
            &pilot,
            &borrowed(&pilot.patch_args(id, &["--file", file.to_str().unwrap(), "--json"])),
            "COLAB_CAPACITY",
        );
        let message = refused["error"]["message"].as_str().unwrap();
        assert!(
            message.contains(&format!("{} bytes", limit + 1))
                && message.contains(&format!("at most {limit} bytes (2 MiB)"))
                && message.ends_with("Nothing was written."),
            "{message}"
        );
        // The most a source can be still has to fit the retained tail: replacing a freshly
        // created 2 MiB page with a different 2 MiB source would leave 4 MiB plus overhead.
        let full = pilot.root.join("full.html");
        fs::write(&full, varied_source(7, limit)).unwrap();
        let created = pilot.call(&[
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Full",
            "--layout",
            "column",
            "--file",
            full.to_str().unwrap(),
            "--json",
        ]);
        let full_id = created["pageId"].as_str().unwrap();
        let full_before = pilot.call(&["page", "read", full_id, "--json"]);
        fs::write(&full, varied_source(8, limit)).unwrap();
        let refused = failure(
            &pilot,
            &borrowed(&pilot.patch_args(full_id, &["--file", full.to_str().unwrap(), "--json"])),
            "COLAB_CAPACITY",
        );
        let message = refused["error"]["message"].as_str().unwrap();
        assert!(
            message.contains("is full: this edit would take its changes to")
                && message.contains("more than the 4 MiB (4194304 bytes) one page can hold")
                && message.contains("Nothing was deleted"),
            "{message}"
        );
        assert_eq!(
            pilot.call(&["page", "read", full_id, "--json"]),
            full_before
        );
        // A base the page has moved past is refused before anything is sealed or published.
        fs::write(&file, "<p>Second</p>").unwrap();
        pilot.patch_call(id, &["--file", file.to_str().unwrap(), "--json"]);
        fs::write(&file, "<p>Third</p>").unwrap();
        failure(
            &pilot,
            &borrowed(&pilot.patch_args(
                id,
                &[
                    "--file",
                    file.to_str().unwrap(),
                    "--expected-revision",
                    before["revision"].as_str().unwrap(),
                    "--json",
                ],
            )),
            "COLAB_STALE_BASE",
        );
        let after = pilot.call(&["page", "read", id, "--json"]);
        assert_eq!(after["source"], "<p>Second</p>");
        if serving {
            pilot.stop();
        }
    }
}
#[test]
fn archived_html_source_is_readable_for_conversion_recovery() {
    let pilot = Pilot::new(None);
    let file = pilot.root.join("archive-source.html");
    let original = "<p>Old café 🐈</p>\r\n";
    fs::write(&file, original).unwrap();
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Before conversion",
        "--layout",
        "column",
        "--file",
        file.to_str().unwrap(),
        "--no-open",
        "--json",
    ]);
    let id = created["pageId"].as_str().unwrap();
    pilot.call(&["archive", id, "--json"]);
    assert_eq!(
        pilot.call(&["page", "read", id, "--json"])["source"],
        original
    );
}

#[test]
fn writing_an_archived_page_is_refused_before_anything_is_recorded() {
    let pilot = Pilot::new(None);
    let file = pilot.root.join("source.html");
    fs::write(&file, "<p>Kept</p>").unwrap();
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Archived",
        "--layout",
        "column",
        "--file",
        file.to_str().unwrap(),
        "--json",
    ]);
    let id = created["pageId"].as_str().unwrap();
    pilot.call(&["archive", id, "--json"]);
    fs::write(&file, "<p>Changed</p>").unwrap();
    let db = pilot.root.join("selected/colab/space.db");
    let before = fs::read(&db).unwrap();
    failure(
        &pilot,
        &[
            "page",
            "patch",
            id,
            "--find",
            "<p>Kept</p>",
            "--replace-file",
            file.to_str().unwrap(),
            "--json",
        ],
        "COLAB_PAGE_INACTIVE",
    );
    assert_eq!(fs::read(&db).unwrap(), before, "a refused write left a row");
}
#[test]
fn attachment_read_refuses_without_a_serve_or_a_valid_reference_and_creates_nothing() {
    let pilot = Pilot::new(None);
    let file = pilot.root.join("source.html");
    fs::write(&file, "<p>Kept</p>").unwrap();
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Attachments",
        "--layout",
        "column",
        "--file",
        file.to_str().unwrap(),
        "--json",
    ]);
    let id = created["pageId"].as_str().unwrap();
    let output = pilot.root.join("output");
    fs::create_dir(&output).unwrap();
    let reference = pilot.root.join("reference.json");
    let selector = format!(
        r#"{{"kind":"document-current","attachmentId":"00000000-0000-4000-8000-000000000021","descriptorHash":"{}","contentRevision":"v1:{}"}}"#,
        "b".repeat(64),
        "a".repeat(64)
    );
    let read = |path: &std::path::Path| {
        [
            "attachment",
            "read",
            id,
            "--reference",
            path.to_str().unwrap(),
            "--output",
            output.to_str().unwrap(),
            "--json",
        ]
        .map(str::to_owned)
    };
    // A well-formed reference with no serve: nothing can be read, and nothing is created.
    fs::write(&reference, &selector).unwrap();
    let args = read(&reference);
    failure(
        &pilot,
        &args.iter().map(String::as_str).collect::<Vec<_>>(),
        "COLAB_UNAVAILABLE",
    );
    // Each malformed reference is refused before the serve is asked.
    for malformed in [
        "{}".to_owned(),
        selector.replace(&"b".repeat(64), "short"),
        selector.replace("}", r#","agent":"x"}"#),
        " ".repeat(tmt_colab_model::attachment::REFERENCE_BYTES + 1),
    ] {
        fs::write(&reference, malformed).unwrap();
        let args = read(&reference);
        failure(
            &pilot,
            &args.iter().map(String::as_str).collect::<Vec<_>>(),
            "COLAB_INPUT_INVALID",
        );
    }
    // A missing file is invalid input too, not a serve problem.
    let args = read(&pilot.root.join("missing.json"));
    failure(
        &pilot,
        &args.iter().map(String::as_str).collect::<Vec<_>>(),
        "COLAB_INPUT_INVALID",
    );
    assert_eq!(
        fs::read_dir(&output).unwrap().count(),
        0,
        "a refused read left output behind"
    );
}
/// A stand-in serve that answers one attachment read with `body` typed `content_type`.
fn serve_one_read(pilot: &Pilot, content_type: &str, body: &[u8]) -> JoinHandle<()> {
    use tmt_colab::{keyring::Layout, socket::SOCKET};
    let layout = Layout::existing(&pilot.root.join("selected"))
        .unwrap()
        .unwrap();
    let socket = layout.directory.join(SOCKET);
    let listener = UnixListener::bind(&socket).unwrap();
    fs::set_permissions(&socket, fs::Permissions::from_mode(0o600)).unwrap();
    let reply = [
        format!(
            "HTTP/1.1 200 Response\r\nContent-Type: {content_type}\r\nContent-Length: {}\r\nConnection: close\r\n\r\n",
            body.len()
        )
        .into_bytes(),
        body.to_vec(),
    ]
    .concat();
    thread::spawn(move || {
        let (mut stream, _) = listener.accept().unwrap();
        stream
            .set_read_timeout(Some(Duration::from_secs(5)))
            .unwrap();
        let mut request = Vec::new();
        loop {
            let mut buffer = [0; 4096];
            let n = stream.read(&mut buffer).unwrap();
            assert!(n > 0);
            request.extend_from_slice(&buffer[..n]);
            let Some(end) = request.windows(4).position(|w| w == b"\r\n\r\n") else {
                continue;
            };
            let headers = String::from_utf8_lossy(&request[..end]);
            let length = headers
                .lines()
                .find_map(|line| line.strip_prefix("Content-Length: "))
                .unwrap()
                .parse::<usize>()
                .unwrap();
            if request.len() == end + 4 + length {
                break;
            }
        }
        assert!(request.starts_with(b"POST /.tmt/colab/local/attachment-read HTTP/1.1"));
        stream.write_all(&reply).unwrap();
        let _ = fs::remove_file(&socket);
    })
}
#[test]
fn attachment_read_writes_a_typed_file_to_a_private_temp_directory_never_the_current_directory() {
    use std::os::unix::fs::MetadataExt;
    let pilot = Pilot::new(None);
    seed_page(&pilot);
    let reference = pilot.root.join("reference.json");
    fs::write(
        &reference,
        format!(
            r#"{{"kind":"document-current","attachmentId":"00000000-0000-4000-8000-000000000021","descriptorHash":"{}","contentRevision":"v1:{}"}}"#,
            "b".repeat(64),
            "a".repeat(64)
        ),
    )
    .unwrap();
    // The agent's working directory is a git checkout; a read must leave it exactly as it was.
    let checkout = pilot.root.join("checkout");
    fs::create_dir(&checkout).unwrap();
    let git = |args: &[&str]| {
        let output = Command::new("git")
            .args(args)
            .current_dir(&checkout)
            .output()
            .unwrap();
        assert!(output.status.success(), "{output:?}");
        String::from_utf8(output.stdout).unwrap()
    };
    git(&["init", "-q"]);
    let read = |extra: &[&str]| {
        let mut args = vec![
            "attachment",
            "read",
            PAGE,
            "--reference",
            reference.to_str().unwrap(),
            "--json",
        ];
        args.extend_from_slice(extra);
        let output = pilot
            .command()
            .args(args)
            .current_dir(&checkout)
            .output()
            .unwrap();
        assert!(output.status.success(), "{output:?}");
        serde_json::from_slice::<Value>(&output.stdout).unwrap()
    };
    // Stale or malicious signed labels cannot select the extension: verified bytes do.
    let png: &[u8] = b"\x89PNG\r\n\x1a\n\x00\x00\x00\x0dIHDR\x00\x00\x00\x01\x00\x00\x00\x01";
    for (media_type, bytes, extension) in [
        ("application/pdf", png, "png"),
        ("application/octet-stream", b"%PDF-1.7\n".as_slice(), "pdf"),
        ("image/png", b"Hello\tworld\r\n".as_slice(), "txt"),
        ("text/plain", b"\xff\x00".as_slice(), "bin"),
        ("image/png; name=../escape.sh", png, "png"),
    ] {
        let server = serve_one_read(&pilot, media_type, bytes);
        let result = read(&[]);
        server.join().unwrap();
        let directory = PathBuf::from(result["directory"].as_str().unwrap());
        let file = directory.join(format!("attachment.{extension}"));
        assert_eq!(result["path"], json!(file), "{media_type}");
        assert_eq!(fs::read(&file).unwrap(), bytes, "{media_type}");
        // A fresh private directory directly under the system temporary directory (TMPDIR here).
        assert_eq!(
            directory.canonicalize().unwrap().parent().unwrap(),
            pilot.root.canonicalize().unwrap(),
            "{media_type}"
        );
        assert_eq!(fs::metadata(&directory).unwrap().mode() & 0o777, 0o700);
        assert_eq!(fs::metadata(&file).unwrap().mode() & 0o777, 0o600);
        let manifest: Value =
            serde_json::from_slice(&fs::read(directory.join("manifest.json")).unwrap()).unwrap();
        assert_eq!(
            manifest["file"]["name"],
            json!(format!("attachment.{extension}"))
        );
        // The checkout stays clean and empty of anything the read made.
        assert_eq!(git(&["status", "--porcelain", "--untracked-files=all"]), "");
        assert_eq!(
            fs::read_dir(&checkout)
                .unwrap()
                .map(|entry| entry.unwrap().file_name())
                .collect::<Vec<_>>(),
            vec![std::ffi::OsString::from(".git")],
            "{media_type}"
        );
    }
    // An explicit --output still names the parent, even from inside the checkout.
    let elsewhere = pilot.root.join("elsewhere");
    fs::create_dir(&elsewhere).unwrap();
    let server = serve_one_read(&pilot, "image/png", png);
    let result = read(&["--output", elsewhere.to_str().unwrap()]);
    server.join().unwrap();
    let directory = PathBuf::from(result["directory"].as_str().unwrap());
    assert_eq!(
        directory.canonicalize().unwrap().parent().unwrap(),
        elsewhere.canonicalize().unwrap()
    );
    assert_eq!(fs::read(directory.join("attachment.png")).unwrap(), png);
    assert_eq!(git(&["status", "--porcelain", "--untracked-files=all"]), "");
}
#[test]
fn attachment_attach_help_keeps_requirements_resume_and_changed_page_on_separate_lines() {
    let pilot = Pilot::new(None);
    let output = pilot
        .command()
        .args(["attachment", "attach", "--help"])
        .output()
        .unwrap();
    assert!(output.status.success(), "{output:?}");
    assert!(output.stderr.is_empty());
    let help = String::from_utf8(output.stdout).unwrap();
    let details = help
        .split_once("Details:\n")
        .unwrap()
        .1
        .split_once("\nExamples:\n")
        .unwrap()
        .0;
    assert_eq!(
        details,
        concat!(
            "  Requires a running serve, an editable page and an established object channel.\n",
            "  Pair the browser with tmt remote pair, then open the page once to establish the channel.\n",
            "  The serve copies the file into a private slot, seals it with this device's writer key, uploads it and lists it on the page.\n",
            "  The type is detected from the bytes; the file name is only a label. Files over 8 MiB are refused.\n",
            "  If the reply is lost, rerun with --resume SLOT using the printed slot. It checks the backend before sending and never uploads twice.\n",
            "  If the page changed after the file was sealed, the uploaded original and slot are discarded. Nothing is listed; run attach again for a new slot.\n",
            "  --json prints the exact reference that attachment read takes.\n",
        )
    );
    assert!(!help.contains("stale base") && !help.contains("through tmt remote"));
    assert!(
        !pilot.root.join("selected").exists() && !pilot.root.join("calls").exists(),
        "help invoked core or created application state"
    );
}
#[test]
fn attachment_attach_refuses_what_it_cannot_send_and_creates_nothing_without_a_serve() {
    let pilot = Pilot::new(None);
    let file = pilot.root.join("source.html");
    fs::write(&file, "<p>Kept</p>").unwrap();
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Attach",
        "--layout",
        "column",
        "--file",
        file.to_str().unwrap(),
        "--json",
    ]);
    let id = created["pageId"].as_str().unwrap();
    let notes = pilot.root.join("notes.txt");
    fs::write(&notes, b"notes").unwrap();
    let link = pilot.root.join("link.txt");
    std::os::unix::fs::symlink(&notes, &link).unwrap();
    let big = pilot.root.join("big.bin");
    fs::File::create(&big)
        .unwrap()
        .set_len(tmt_colab_model::attachment::PLAINTEXT_BYTES as u64 + 1)
        .unwrap();
    let attach = |args: &[&str]| {
        let mut all = vec!["attachment", "attach", id];
        all.extend_from_slice(args);
        all.push("--json");
        failure_args(&pilot, &all)
    };
    // A file that cannot be attached is refused before the serve is asked, whatever its state.
    for path in [
        pilot.root.join("absent.txt"),
        link.clone(),
        pilot.root.clone(),
    ] {
        assert_eq!(
            attach(&[path.to_str().unwrap()])["error"]["code"],
            "COLAB_INPUT_INVALID"
        );
    }
    let large = attach(&[big.to_str().unwrap()]);
    assert_eq!(large["error"]["code"], "COLAB_CAPACITY");
    assert!(
        large["error"]["message"]
            .as_str()
            .unwrap()
            .contains("at most 8 MiB"),
        "{large}"
    );
    let declared_type = pilot
        .command()
        .args([
            "attachment",
            "attach",
            id,
            notes.to_str().unwrap(),
            "--type",
            "text/plain",
            "--json",
        ])
        .output()
        .unwrap();
    assert!(
        !declared_type.status.success(),
        "obsolete --type was accepted"
    );
    let diagnostic = format!(
        "{}{}",
        String::from_utf8_lossy(&declared_type.stdout),
        String::from_utf8_lossy(&declared_type.stderr)
    );
    assert!(diagnostic.contains("--type"), "{diagnostic}");
    // A valid file with no serve cannot be staged, and nothing is created for it.
    assert_eq!(
        attach(&[notes.to_str().unwrap()])["error"]["code"],
        "COLAB_UNAVAILABLE"
    );
    assert_eq!(
        attach(&["--resume", &"a".repeat(32)])["error"]["code"],
        "COLAB_UNAVAILABLE"
    );
    fn find(dir: &std::path::Path) -> bool {
        fs::read_dir(dir).unwrap().flatten().any(|entry| {
            entry.file_name() == "attach-slots"
                || (entry.file_type().unwrap().is_dir() && find(&entry.path()))
        })
    }
    assert!(!find(&pilot.root), "a refused attach left a slot behind");
    // A file and a resume together are a usage error, not a serve question.
    let output = pilot
        .command()
        .args([
            "attachment",
            "attach",
            id,
            notes.to_str().unwrap(),
            "--resume",
            &"a".repeat(32),
        ])
        .output()
        .unwrap();
    assert_eq!(output.status.code(), Some(1), "{output:?}");
    assert!(String::from_utf8_lossy(&output.stderr).contains("cannot be used with"));
}
fn failure_args(pilot: &Pilot, args: &[&str]) -> Value {
    let output = pilot.command().args(args).output().unwrap();
    assert_eq!(output.status.code(), Some(1), "{output:?}");
    serde_json::from_slice(&output.stdout).unwrap()
}
#[test]
fn writing_the_source_a_page_already_has_publishes_nothing_offline_and_serving() {
    for serving in [false, true] {
        let mut pilot = Pilot::new(None);
        if serving {
            pilot.start();
        }
        let file = pilot.root.join("source.html");
        fs::write(&file, "<p>Same</p>").unwrap();
        let created = pilot.call(&[
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Same",
            "--layout",
            "column",
            "--file",
            file.to_str().unwrap(),
            "--json",
        ]);
        let id = created["pageId"].as_str().unwrap();
        let before = pilot.call(&["page", "read", id, "--json"]);
        let written = pilot.patch_call(id, &["--file", file.to_str().unwrap(), "--json"]);
        assert_eq!(written["changed"], false);
        assert_eq!(written["revision"], before["revision"]);
        assert!(written.get("operationId").is_none());
        assert_eq!(pilot.call(&["page", "read", id, "--json"]), before);
        if serving {
            pilot.stop();
        }
    }
}
fn read_publication_request(client: &mut UnixStream) -> Vec<u8> {
    let mut request = Vec::new();
    let mut chunk = [0; 65536];
    let body_start = loop {
        let n = client.read(&mut chunk).unwrap();
        assert!(n > 0, "publication request ended before its complete frame");
        request.extend_from_slice(&chunk[..n]);
        if let Some(end) = request.windows(4).position(|w| w == b"\r\n\r\n") {
            break end + 4;
        }
    };
    let head = String::from_utf8_lossy(&request[..body_start]).to_lowercase();
    let length: usize = head
        .lines()
        .find_map(|l| l.strip_prefix("content-length: "))
        .unwrap()
        .trim()
        .parse()
        .unwrap();
    while request.len() < body_start + length {
        let n = client.read(&mut chunk).unwrap();
        assert!(n > 0, "publication request ended before its complete frame");
        request.extend_from_slice(&chunk[..n]);
    }
    request
}
/// Stands in the serve socket's place and forwards each request to the real server, so a test
/// can lose the reply (or the request) the way a dying connection would.
struct Interposer {
    real: PathBuf,
    path: PathBuf,
    forward: bool,
    thread: Option<JoinHandle<()>>,
}
impl Interposer {
    fn start(pilot: &Pilot, forward: bool) -> Self {
        let path = pilot.root.join("selected/colab/door.sock");
        let real = pilot.root.join("selected/colab/real.sock");
        fs::rename(&path, &real).unwrap();
        let listener = UnixListener::bind(&path).unwrap();
        fs::set_permissions(&path, fs::Permissions::from_mode(0o600)).unwrap();
        let target = real.clone();
        let thread = thread::spawn(move || {
            let (mut client, _) = listener.accept().unwrap();
            let request = read_publication_request(&mut client);
            if forward {
                let mut server = UnixStream::connect(target).unwrap();
                server.write_all(&request).unwrap();
                server.shutdown(std::net::Shutdown::Write).unwrap();
                let mut reply = Vec::new();
                server.read_to_end(&mut reply).unwrap();
                assert!(reply.starts_with(b"HTTP/1.1 200"));
            }
            // The reply, if any, is dropped: the writer sees a closed connection.
        });
        Self {
            real,
            path,
            forward,
            thread: Some(thread),
        }
    }
    fn finish(mut self) {
        self.thread.take().unwrap().join().unwrap();
        fs::remove_file(&self.path).unwrap();
        fs::rename(&self.real, &self.path).unwrap();
        let _ = self.forward;
    }
}
#[test]
fn a_revoke_callback_after_cli_capture_changes_membership_without_attachment_rekey() {
    owner_intent_race("revision");
}
// Each control changes the real owner's state after the native CLI has captured its intent.
fn owner_intent_race(control: &str) {
    use tmt_colab::{
        keyring::{Keyring, Layout},
        store::Store,
    };
    let mut pilot = Pilot::new(None);
    seed_page(&pilot);
    pilot.start();
    let path = pilot.socket();
    let real = pilot.root.join("selected/colab/real.sock");
    fs::rename(&path, &real).unwrap();
    let listener = UnixListener::bind(&path).unwrap();
    fs::set_permissions(&path, fs::Permissions::from_mode(0o600)).unwrap();
    listener.set_nonblocking(true).unwrap();
    let target = real.clone();
    let data_root = pilot.root.join("selected");
    let control_owned = control.to_owned();
    let worker = thread::spawn(move || {
        let control = control_owned.as_str();
        let rounds = if control == "once" || control == "twice" {
            2
        } else {
            1
        };
        let mut intents = Vec::new();
        for round in 0..rounds {
            let deadline = Instant::now() + Duration::from_secs(5);
            let mut client = loop {
                match listener.accept() {
                    Ok((client, _)) => break client,
                    Err(e) if e.kind() == std::io::ErrorKind::WouldBlock => {
                        assert!(
                            Instant::now() < deadline,
                            "intent round {round} never arrived"
                        );
                        thread::sleep(Duration::from_millis(10));
                    }
                    Err(e) => panic!("intent interposer: {e}"),
                }
            };
            client
                .set_read_timeout(Some(Duration::from_secs(5)))
                .unwrap();
            client
                .set_write_timeout(Some(Duration::from_secs(5)))
                .unwrap();
            let mut request = Vec::new();
            let mut buffer = [0; 4096];
            let body_start = loop {
                let n = client.read(&mut buffer).unwrap();
                assert!(n > 0);
                request.extend_from_slice(&buffer[..n]);
                if let Some(end) = request.windows(4).position(|w| w == b"\r\n\r\n") {
                    break end + 4;
                }
            };
            let header = String::from_utf8_lossy(&request[..body_start]);
            let length: usize = header
                .lines()
                .find_map(|l| l.strip_prefix("Content-Length: "))
                .unwrap()
                .trim()
                .parse()
                .unwrap();
            while request.len() < body_start + length {
                let n = client.read(&mut buffer).unwrap();
                assert!(n > 0);
                request.extend_from_slice(&buffer[..n]);
            }
            let intent: Value = serde_json::from_slice(&request[body_start..]).unwrap();
            let change = |route: &str, extra: &str, body: Value| {
                let body = body.to_string();
                let mut change = UnixStream::connect(&target).unwrap();
                change
                    .set_read_timeout(Some(Duration::from_secs(15)))
                    .unwrap();
                change
                    .set_write_timeout(Some(Duration::from_secs(5)))
                    .unwrap();
                write!(change, "POST {route} HTTP/1.1\r\nContent-Type: application/json\r\nContent-Length: {}\r\n{extra}\r\n{body}", body.len()).unwrap();
                change.shutdown(std::net::Shutdown::Write).unwrap();
                let mut reply = String::new();
                change.read_to_string(&mut reply).unwrap();
                assert!(reply.starts_with("HTTP/1.1 200"), "{reply}");
            };
            let membership_revision = || {
                let layout = Layout::existing(&data_root).unwrap().unwrap();
                let key = Keyring::read(&layout).unwrap();
                let store = Store::read(&layout).unwrap();
                (
                    key.space_id.clone(),
                    store
                        .owner_head(&key.space_id, &key.owner_public())
                        .unwrap()
                        .unwrap()
                        .revision,
                )
            };
            if (round == 0 && control == "scope") || (round == 1 && control == "twice") {
                let (space, revision) = membership_revision();
                let (operation, payload) = match control {
                    "removed" => ("page.delete", json!({"pageId":PAGE})),
                    "scope" => ("page.history", json!({"pageId":PAGE,"mode":"current"})),
                    _ => (
                        "member.role",
                        json!({"memberId":MEMBER,"pages":[PAGE],"role":"viewer"}),
                    ),
                };
                change(
                    "/.tmt/colab/management",
                    "",
                    json!({"space":space,"page":PAGE,
                    "operationId":"40000000-0000-4000-8000-000000000099","expectedRevision":revision.to_string(),
                    "operation":operation,"payload":tmt_colab_model::values::encode_binary(&serde_json::to_vec(&payload).unwrap())}),
                );
            }
            if round == 0 && control != "unknown" {
                change(
                    "/.tmt/remote/device-events",
                    "tmt-device-event: 1\r\n",
                    json!({
                        "type":"device.revoked", "deviceId":"30000000-0000-4000-8000-000000000001", "grantRevision":2
                    }),
                );
                assert!(
                    membership_revision().1 > 2,
                    "revoke callback did not advance membership"
                );
            }
            let mut server = UnixStream::connect(&target).unwrap();
            server
                .set_read_timeout(Some(Duration::from_secs(15)))
                .unwrap();
            server
                .set_write_timeout(Some(Duration::from_secs(5)))
                .unwrap();
            server.write_all(&request).unwrap();
            server.shutdown(std::net::Shutdown::Write).unwrap();
            let mut response = Vec::new();
            server.read_to_end(&mut response).unwrap();
            if (round == 0 && control != "unknown") || control == "twice" {
                assert!(
                    response.ends_with(b"STALE_HEAD"),
                    "{}",
                    String::from_utf8_lossy(&response)
                );
            } else {
                assert!(response.starts_with(b"HTTP/1.1 200"));
            }
            if control == "unknown" {
                // The actual effect committed. Restore before EOF so an illicit rebuild
                // would reach the live server and make the CLI succeed instead of refusing.
                intents.push(intent);
                fs::remove_file(&path).unwrap();
                fs::rename(&target, &path).unwrap();
                drop(client);
                return intents;
            }
            if control == "removed" {
                // Removal happens after the verified refusal but before fresh target resolution.
                let (space, revision) = membership_revision();
                change(
                    "/.tmt/colab/management",
                    "",
                    json!({"space":space,"page":PAGE,
                    "operationId":"40000000-0000-4000-8000-000000000099","expectedRevision":revision.to_string(),
                    "operation":"page.delete","payload":tmt_colab_model::values::encode_binary(&serde_json::to_vec(&json!({"pageId":PAGE})).unwrap())}),
                );
            }
            client.write_all(&response).unwrap();
            intents.push(intent);
        }
        // Any unexpected rebuild uses the real socket, so frozen/error cases fail observably
        // rather than timing out on an abandoned listener.
        fs::remove_file(&path).unwrap();
        fs::rename(&target, &path).unwrap();
        intents
    });
    let mut args = vec!["share", "mode", PAGE, "link", "--yes", "--json"];
    match control {
        "revision" => args.extend(["--expected-revision", "2"]),
        "operation" => args.extend(["--operation-id", "40000000-0000-4000-8000-000000000098"]),
        _ => {}
    }
    let result = if control == "once" {
        pilot.call(&args)
    } else {
        failure(
            &pilot,
            &args,
            match control {
                "removed" => "COLAB_PAGE_DELETED",
                "scope" => "COLAB_CONFIRMATION_CHANGED",
                "unknown" => "COLAB_OUTCOME_UNKNOWN",
                _ => "COLAB_STALE_HEAD",
            },
        )
    };
    let intents = worker.join().unwrap();
    assert_eq!(intents[0]["expectedRevision"], "2");
    if intents.len() == 2 {
        assert_ne!(intents[0]["operationId"], intents[1]["operationId"]);
        assert_ne!(
            intents[0]["expectedRevision"],
            intents[1]["expectedRevision"]
        );
        assert_eq!(result["operationId"], intents[1]["operationId"]);
        assert_eq!(result["expectedRevision"], intents[1]["expectedRevision"]);
    }
    if control == "unknown" {
        assert_eq!(result["operationId"], intents[0]["operationId"]);
        assert_eq!(result["expectedRevision"], intents[0]["expectedRevision"]);
        assert_eq!(
            pilot.call(&["show", PAGE, "--json"])["page"]["sharing"],
            "link"
        );
    }
    if control == "once" {
        assert_eq!(
            pilot.call(&["show", PAGE, "--json"])["page"]["sharing"],
            "link"
        );
    }
    pilot.stop();
}
#[test]
fn owner_intent_rebuilds_once_after_a_verified_pre_effect_stale_head() {
    owner_intent_race("once");
}
#[test]
fn owner_intent_refuses_a_second_stale_head() {
    owner_intent_race("twice");
}
#[test]
fn owner_intent_never_rebuilds_an_explicit_revision() {
    owner_intent_race("revision");
}
#[test]
fn owner_intent_never_rebuilds_an_explicit_operation_id() {
    owner_intent_race("operation");
}
#[test]
fn owner_intent_revalidates_a_removed_target() {
    owner_intent_race("removed");
}
#[test]
fn owner_intent_never_rebuilds_an_unknown_committed_outcome() {
    owner_intent_race("unknown");
}
#[test]
fn owner_intent_refuses_a_changed_confirmation_scope() {
    owner_intent_race("scope");
}

#[test]
fn a_lost_reply_is_resolved_by_original_status_and_a_lost_request_names_its_operation() {
    let mut pilot = Pilot::new(None);
    pilot.start();
    let file = pilot.root.join("source.html");
    fs::write(&file, "<p>Start</p>").unwrap();
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Doubt",
        "--layout",
        "column",
        "--file",
        file.to_str().unwrap(),
        "--json",
    ]);
    let id = created["pageId"].as_str().unwrap();
    let args = || pilot.patch_args(id, &["--file", file.to_str().unwrap(), "--json"]);
    // The server commits, the reply is lost: the status check finds the original outcome.
    fs::write(&file, "<p>Committed behind a lost reply</p>").unwrap();
    let interposer = Interposer::start(&pilot, true);
    let resolved = pilot.call(&borrowed(&args()));
    interposer.finish();
    assert_eq!(resolved["changed"], true);
    let operation = resolved["operationId"].as_str().unwrap().to_owned();
    assert_eq!(
        pilot.call(&["page", "read", id, "--json"])["source"],
        "<p>Committed behind a lost reply</p>"
    );
    // The same command again finds nothing to publish: the lost reply cannot double-publish.
    let again = pilot.call(&borrowed(&args()));
    assert_eq!(again["changed"], false);
    // The request is lost before the server sees it: nothing exists to resolve, so the result is
    // unknown, names the original operation, and nothing was written or resent.
    fs::write(&file, "<p>Never reached the server</p>").unwrap();
    let interposer = Interposer::start(&pilot, false);
    let unknown = failure(&pilot, &borrowed(&args()), "COLAB_OUTCOME_UNKNOWN");
    interposer.finish();
    let message = unknown["error"]["message"].as_str().unwrap();
    assert!(message.contains("operation "), "{message}");
    assert!(!message.contains(&operation), "{message}");
    assert_eq!(
        pilot.call(&["page", "read", id, "--json"])["source"],
        "<p>Committed behind a lost reply</p>"
    );
    // A plain retry is a fresh preparation and publishes exactly once.
    let retried = pilot.call(&borrowed(&args()));
    assert_eq!(retried["changed"], true);
    assert_eq!(
        pilot.call(&["page", "read", id, "--json"])["source"],
        "<p>Never reached the server</p>"
    );
    pilot.stop();
}
/// Answers one request with canned bytes in the serve socket's place, as a serve of another
/// build would. `read_body` false answers as soon as the headers arrive and closes, the way an
/// older serve refuses a body over its cap. The real socket is restored by `finish`.
struct Scripted {
    real: PathBuf,
    path: PathBuf,
    thread: JoinHandle<Vec<u8>>,
}
impl Scripted {
    fn start(pilot: &Pilot, reply: Vec<u8>, read_body: bool) -> Self {
        let path = pilot.root.join("selected/colab/door.sock");
        let real = pilot.root.join("selected/colab/real.sock");
        fs::rename(&path, &real).unwrap();
        let listener = UnixListener::bind(&path).unwrap();
        fs::set_permissions(&path, fs::Permissions::from_mode(0o600)).unwrap();
        let thread = thread::spawn(move || {
            let (mut client, _) = listener.accept().unwrap();
            let mut request = Vec::new();
            let mut chunk = [0; 65536];
            let body_start = loop {
                let n = client.read(&mut chunk).unwrap();
                request.extend_from_slice(&chunk[..n]);
                if let Some(end) = request.windows(4).position(|w| w == b"\r\n\r\n") {
                    break end + 4;
                }
            };
            if read_body {
                let head = String::from_utf8_lossy(&request[..body_start]).to_lowercase();
                let length: usize = head
                    .lines()
                    .find_map(|l| l.strip_prefix("content-length: "))
                    .unwrap()
                    .trim()
                    .parse()
                    .unwrap();
                while request.len() < body_start + length {
                    let n = client.read(&mut chunk).unwrap();
                    request.extend_from_slice(&chunk[..n]);
                }
            }
            client.write_all(&reply).unwrap();
            request
        });
        Self { real, path, thread }
    }
    /// The request line and headers the writer sent, after restoring the real socket.
    fn finish(self) -> String {
        let request = self.thread.join().unwrap();
        fs::remove_file(&self.path).unwrap();
        fs::rename(&self.real, &self.path).unwrap();
        let end = request.windows(4).position(|w| w == b"\r\n\r\n").unwrap();
        String::from_utf8_lossy(&request[..end]).into_owned()
    }
}
fn http(status: &str, body: &str) -> Vec<u8> {
    format!(
        "HTTP/1.1 {status}\r\nContent-Type: text/plain\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}",
        body.len()
    )
    .into_bytes()
}
#[test]
fn a_serve_that_cannot_understand_the_write_is_a_mismatch_not_an_unknown_outcome() {
    let mut pilot = Pilot::new(None);
    pilot.start();
    let file = pilot.root.join("source.html");
    fs::write(&file, "<p>Start</p>").unwrap();
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Skew",
        "--layout",
        "column",
        "--file",
        file.to_str().unwrap(),
        "--json",
    ]);
    let id = created["pageId"].as_str().unwrap();
    // This scenario checks the server's named refusal, without patch's stale-base retries.
    let base = pilot.call(&["page", "read", id, "--json"]);
    let args = || {
        pilot.patch_args(
            id,
            &[
                "--file",
                file.to_str().unwrap(),
                "--expected-revision",
                base["revision"].as_str().unwrap(),
                "--json",
            ],
        )
    };
    let typed =
        |code: &str| format!(r#"{{"error":{{"code":"{code}","message":"Fixture refusal."}}}}"#);
    // A serve built before CLI batches has no such route (an untyped 404), refuses a body over
    // its cap before reading it (413, answered while the writer is still sending), or, when it
    // is a newer build, names a write version it does not speak with a typed refusal.
    fs::write(&file, "<p>Never published by a mismatched serve</p>").unwrap();
    let mismatched: Vec<(&str, Vec<u8>, bool)> = vec![
        ("untyped 404", http("404 Not Found", "NOT FOUND"), true),
        (
            "untyped 413",
            http("413 Payload Too Large", "TOO LARGE"),
            true,
        ),
        (
            "typed version refusal",
            http("409 Conflict", &typed("COLAB_SERVER_MISMATCH")),
            true,
        ),
    ];
    for (name, reply, read_body) in mismatched {
        let scripted = Scripted::start(&pilot, reply, read_body);
        let refused = failure(&pilot, &borrowed(&args()), "COLAB_SERVER_MISMATCH");
        let head = scripted.finish();
        assert!(
            head.starts_with("POST /.tmt/colab/local/page-publish HTTP/1.1"),
            "{name}"
        );
        let message = refused["error"]["message"].as_str().unwrap();
        assert!(!message.contains("operation "), "{name}: {message}");
        if name.starts_with("untyped") {
            // The CLI's own words; a typed refusal carries the server's.
            assert!(message.contains("Nothing was written"), "{name}: {message}");
            assert!(message.contains("tmt colab stop"), "{name}: {message}");
        }
    }
    // An older serve answers a body over its cap while the writer is still sending it.
    let big: String = (0..1_500_000u32)
        .map(|n| char::from(b'a' + ((n.wrapping_mul(2_654_435_761) >> 13) % 26) as u8))
        .collect();
    fs::write(&file, format!("<p>{big}</p>")).unwrap();
    let scripted = Scripted::start(&pilot, http("413 Payload Too Large", "TOO LARGE"), false);
    failure(&pilot, &borrowed(&args()), "COLAB_SERVER_MISMATCH");
    scripted.finish();
    // Typed refusals keep their own codes, even a typed 404.
    fs::write(&file, "<p>Typed refusals are unchanged</p>").unwrap();
    for (status, code) in [
        ("404 Not Found", "COLAB_STATE_MISSING"),
        ("409 Conflict", "COLAB_STALE_BASE"),
    ] {
        let scripted = Scripted::start(&pilot, http(status, &typed(code)), true);
        failure(&pilot, &borrowed(&args()), code);
        scripted.finish();
    }
    // Anything else after the request was sent stays in doubt, naming its operation.
    for reply in [
        http("503 Unavailable", "BUSY"),
        http("200 OK", "not an outcome"),
        http("404 Not Found", &typed("COLAB_SOMETHING_NEW")),
    ] {
        let scripted = Scripted::start(&pilot, reply, true);
        let unknown = failure(&pilot, &borrowed(&args()), "COLAB_OUTCOME_UNKNOWN");
        scripted.finish();
        assert!(
            unknown["error"]["message"]
                .as_str()
                .unwrap()
                .contains("operation ")
        );
    }
    // Nothing above published: the page still has its first source, and a real serve takes the
    // same write.
    assert_eq!(
        pilot.call(&["page", "read", id, "--json"])["source"],
        "<p>Start</p>"
    );
    let written = pilot.call(&borrowed(&args()));
    assert_eq!(written["changed"], true);
    pilot.stop();
}
#[test]
fn create_supports_empty_source_and_stdin_and_refuses_invalid_input_before_state_creation() {
    let pilot = Pilot::new(None);
    let invalid = pilot
        .command()
        .args([
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "",
            "--layout",
            "column",
            "--json",
        ])
        .output()
        .unwrap();
    assert!(!invalid.status.success());
    assert_eq!(
        serde_json::from_slice::<Value>(&invalid.stdout).unwrap()["error"]["code"],
        "COLAB_INPUT_INVALID"
    );
    assert!(!pilot.root.join("selected/colab").exists());
    let file = pilot.root.join("invalid.html");
    fs::write(&file, [0xff]).unwrap();
    let invalid = pilot
        .command()
        .args([
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Bad",
            "--layout",
            "column",
            "--file",
            file.to_str().unwrap(),
            "--json",
        ])
        .output()
        .unwrap();
    assert!(!invalid.status.success());
    assert_eq!(
        serde_json::from_slice::<Value>(&invalid.stdout).unwrap()["error"]["code"],
        "COLAB_INPUT_INVALID"
    );
    assert!(!pilot.root.join("selected/colab").exists());
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Empty",
        "--layout",
        "column",
        "--json",
    ]);
    let read = pilot.call(&[
        "page",
        "read",
        created["pageId"].as_str().unwrap(),
        "--json",
    ]);
    assert_eq!(read["source"], "");
    assert_eq!(read["title"], "Empty");
    let mut child = pilot
        .command()
        .args([
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Stdin",
            "--layout",
            "column",
            "--file",
            "-",
            "--json",
        ])
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .spawn_owned()
        .unwrap();
    child
        .stdin
        .take()
        .unwrap()
        .write_all(b"<p>From stdin</p>")
        .unwrap();
    let output = child.wait_with_output().unwrap();
    assert!(output.status.success(), "{output:?}");
    let created: Value = serde_json::from_slice(&output.stdout).unwrap();
    assert_eq!(
        pilot.call(&[
            "page",
            "read",
            created["pageId"].as_str().unwrap(),
            "--json"
        ])["source"],
        "<p>From stdin</p>"
    );
    let help = pilot
        .command()
        .args(["help", "page", "create"])
        .output()
        .unwrap();
    assert!(help.status.success());
    assert!(String::from_utf8_lossy(&help.stdout).contains("--title"));
    let human = pilot
        .command()
        .args([
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Human",
            "--layout",
            "column",
        ])
        .output()
        .unwrap();
    assert!(human.status.success(), "{human:?}");
    assert!(human.stderr.is_empty());
    let message = String::from_utf8(human.stdout).unwrap();
    assert!(message.contains("PAGE CREATED"));
    // An unsupported creation projection leaves a neutral relative path.
    assert!(message.contains("/p/"));
    assert!(message.contains("(Remote link unavailable from the creation snapshot"));
    assert!(!message.contains("start tmt remote serve"));
    assert!(!message.contains("tmt remote pair printed"));
}
#[test]
fn bundled_skill_batch_creates_a_tracker_with_todos_a_region_and_a_question() {
    let pilot = Pilot::new(None);
    let output = pilot.command().arg("skill").output().unwrap();
    assert!(output.status.success());
    let guide = String::from_utf8(output.stdout).unwrap();
    let example = guide
        .split_once("```json\n")
        .unwrap()
        .1
        .split_once("```")
        .unwrap()
        .0;
    let file = pilot.root.join("ops.json");
    fs::write(&file, example).unwrap();
    let created = pilot.call(&["page", "create", "--title", "Release board", "--json"]);
    let page = created["pageId"].as_str().unwrap();
    pilot.call(&[
        "block",
        "batch",
        page,
        "--file",
        file.to_str().unwrap(),
        "--json",
    ]);
    let blocks = pilot.call(&["block", "ls", page, "--json"]);
    let rows = blocks["blocks"].as_array().unwrap();
    assert_eq!(
        rows.iter()
            .map(|row| row["type"].as_str().unwrap())
            .collect::<Vec<_>>(),
        [
            "heading",
            "todo",
            "todo",
            "card",
            "paragraph",
            "question",
            "heading",
            "todo"
        ],
    );
    assert_eq!(rows[1]["props"]["checked"], true);
    assert_eq!(rows[3]["props"]["variant"], "section");
    assert_eq!(rows[4]["parent"], rows[3]["id"]);
    assert_eq!(rows[5]["parent"], rows[3]["id"]);
    let question_list = pilot.call(&["question", "ls", page, "--json"]);
    let questions = question_list["questions"].as_array().unwrap();
    assert_eq!(questions.len(), 1);
    assert_eq!(questions[0]["id"], rows[5]["id"]);
    assert_eq!(questions[0]["title"], "Which layout should ship?");
    assert_eq!(questions[0]["state"], "open");
    let progress = &pilot.call(&["show", page, "--json"])["page"]["sectionProgress"];
    assert_eq!(progress["total"], 2);
    assert_eq!(progress["inProgress"], 1);
    assert_eq!(progress["todo"], 1);
}
#[test]
fn composition_recipes_build_their_pages_as_written() {
    // The three pages `skill composition` teaches (#7219) are real batches: each one, as printed,
    // makes its page, so the guide never drifts from the schema or the Markdown it relies on.
    let pilot = Pilot::new(None);
    let output = pilot
        .command()
        .args(["skill", "composition"])
        .output()
        .unwrap();
    assert!(output.status.success(), "{output:?}");
    let guide = String::from_utf8(output.stdout).unwrap();
    let recipes: Vec<&str> = guide
        .split("```json\n")
        .skip(1)
        .map(|part| part.split_once("```").unwrap().0)
        .collect();
    assert_eq!(recipes.len(), 3);
    let build = |title: &str, ops: &str| {
        let file = pilot.root.join("recipe.json");
        fs::write(&file, ops).unwrap();
        let page = pilot.call(&["page", "create", "--title", title, "--json"])["pageId"]
            .as_str()
            .unwrap()
            .to_owned();
        pilot.call(&[
            "block",
            "batch",
            &page,
            "--file",
            file.to_str().unwrap(),
            "--json",
        ]);
        let blocks = pilot.call(&["block", "ls", &page, "--json"])["blocks"]
            .as_array()
            .unwrap()
            .clone();
        (page, blocks)
    };
    let types = |blocks: &[Value]| {
        blocks
            .iter()
            .map(|block| block["type"].as_str().unwrap().to_owned())
            .collect::<Vec<_>>()
    };

    let (status, blocks) = build("Search status", recipes[0]);
    assert_eq!(
        types(&blocks),
        [
            "paragraph",
            "callout",
            "heading",
            "todo",
            "todo",
            "heading",
            "todo",
            "chart",
            "heading",
            "paragraph"
        ]
    );
    // The Markdown the recipe writes is stored as marks, not as delimiters.
    assert_eq!(
        blocks[0]["text"],
        json!({"s": "Search ships on Friday; the empty state is the last open item.", "marks": [
            {"from": 16, "to": 22, "mark": "bold"}
        ]})
    );
    assert_eq!(
        blocks[9]["text"]["marks"],
        json!([{"from": 0, "to": 15, "mark": "highlight", "value": "yellow"}])
    );
    let progress = &pilot.call(&["show", &status, "--json"])["page"]["sectionProgress"];
    assert_eq!(progress["total"], 2);

    let (decision, blocks) = build("Search layout", recipes[1]);
    assert_eq!(
        types(&blocks),
        [
            "paragraph",
            "heading",
            "table",
            "row",
            "row",
            "row",
            "heading",
            "card",
            "paragraph",
            "question"
        ]
    );
    let questions = pilot.call(&["question", "ls", &decision, "--json"]);
    assert_eq!(
        questions["questions"][0]["title"],
        "Which layout should ship?"
    );

    let (_, blocks) = build("Settings review", recipes[2]);
    assert_eq!(
        types(&blocks),
        [
            "callout",
            "heading",
            "quote",
            "heading",
            "mockup",
            "card",
            "paragraph",
            "heading",
            "todo",
            "todo"
        ]
    );
    assert_eq!(blocks[0]["props"]["tone"], "review");
    assert_eq!(
        blocks[2]["text"]["s"],
        "Keep every setting on one sheet at phone width."
    );
    assert_eq!(blocks[5]["props"]["collapsible"], true);
    assert_eq!(blocks[5]["props"]["collapsed"], true);
    assert_eq!(blocks[6]["parent"], blocks[5]["id"]);
}
#[test]
fn html_creation_requires_a_reason_before_template_or_source_reads() {
    let pilot = Pilot::new(None);
    for tail in [
        vec!["--template", "absent"],
        vec!["--layout", "column", "--file", "/nonexistent/source"],
    ] {
        let mut args = vec!["page", "create", "--html", "--title", "Decision", "--json"];
        args.extend(tail);
        let refused = failure(&pilot, &args, "COLAB_INPUT_INVALID");
        let message = refused["error"]["message"].as_str().unwrap();
        assert!(message.contains("block batch") && message.contains("--reason"));
    }
    assert!(!pilot.root.join("selected/colab").exists());
}
#[test]
fn create_refuses_a_missing_or_malformed_layout_choice_before_reading_or_creating_anything() {
    let pilot = Pilot::new(None);
    // The choice comes first: an unreadable source is not even opened, and no state is created.
    let missing = failure(
        &pilot,
        &[
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Plan",
            "--file",
            "/nonexistent/page.html",
            "--json",
        ],
        "COLAB_INPUT_INVALID",
    );
    let message = missing["error"]["message"].as_str().unwrap();
    for wanted in [
        "--layout column",
        "--layout full",
        "--layout canvas --reason",
        "tmt colab skill layout",
    ] {
        assert!(message.contains(wanted), "{message}");
    }
    // The refusal also offers a template, which sets the layout and the source together.
    assert!(message.contains("--template NAME"), "{message}");
    assert!(message.contains("tmt colab template ls"), "{message}");
    for args in [
        vec!["--layout", "canvas"],
        vec!["--layout", "canvas", "--reason", "   "],
        vec!["--layout", "canvas", "--reason", "two\nlines"],
        vec!["--layout", "column"],
        vec!["--layout", "full"],
    ] {
        let mut command = vec!["page", "create", "--html", "--title", "Plan"];
        command.extend(args.iter().copied());
        command.push("--json");
        failure(&pilot, &command, "COLAB_INPUT_INVALID");
    }
    let long = "x".repeat(1025);
    failure(
        &pilot,
        &[
            "page", "create", "--html", "--title", "Plan", "--layout", "canvas", "--reason", &long,
            "--json",
        ],
        "COLAB_INPUT_INVALID",
    );
    // Freeform is what an old page reads as, never something a new page can choose.
    let freeform = pilot
        .command()
        .args([
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Plan",
            "--layout",
            "freeform",
            "--json",
        ])
        .output()
        .unwrap();
    assert!(!freeform.status.success());
    assert!(!pilot.root.join("selected/colab").exists());
}
/// The `read` entries of an HTML page's creation result: the commands every new page starts from,
/// then the page type's own.
fn read_first(own: &[&str]) -> Value {
    json!(
        [
            "tmt colab skill layout",
            "tmt colab skill components",
            "tmt colab skill page-style"
        ]
        .iter()
        .chain(own)
        .collect::<Vec<_>>()
    )
}
#[test]
fn create_and_show_report_layout_while_ls_only_lists_metadata() {
    let pilot = Pilot::new(None);
    let reason = "  A status board draws its own cards  ";
    let cases: [(&[&str], &str, Option<&str>); 3] = [
        (
            &["--layout", "column", "--reason", "HTML column"],
            "column",
            None,
        ),
        (
            &["--layout", "full", "--reason", "HTML canvas alternatives"],
            "full",
            None,
        ),
        (
            &["--layout", "canvas", "--reason", reason],
            "canvas",
            Some("A status board draws its own cards"),
        ),
    ];
    let mut ids = Vec::new();
    for (index, (layout, kind, why)) in cases.iter().enumerate() {
        let title = format!("Layout {index}");
        let mut command = vec!["page", "create", "--html", "--title", title.as_str()];
        command.extend(layout.iter().copied());
        command.push("--json");
        let created = pilot.call(&command);
        assert_eq!(created["layout"], *kind, "{created}");
        // A canvas draws its own frame with the page's script, so it also reads the runtime.
        let expected = if *kind == "canvas" {
            read_first(&["tmt colab skill runtime"])
        } else {
            read_first(&[])
        };
        assert_eq!(created["read"], expected, "{created}");
        match why {
            Some(why) => assert_eq!(created["layoutReason"], *why),
            None => assert!(created.get("layoutReason").is_none(), "{created}"),
        }
        let id = created["pageId"].as_str().unwrap().to_owned();
        let shown = pilot.call(&["show", &id, "--json"]);
        assert_eq!(shown["page"]["layout"], *kind);
        match why {
            Some(why) => assert_eq!(shown["page"]["layoutReason"], *why),
            None => assert!(shown["page"].get("layoutReason").is_none()),
        }
        ids.push(id);
    }
    let listed = pilot.call(&["ls", "--json"]);
    for (index, id) in ids.iter().enumerate() {
        let page = listed["pages"]
            .as_array()
            .unwrap()
            .iter()
            .find(|page| page["pageId"] == id.as_str())
            .unwrap();
        assert_eq!(page["title"], format!("Layout {index}"));
        assert!(page.get("layout").is_none(), "{page}");
        assert!(page.get("layoutReason").is_none(), "{page}");
    }
    let listing = String::from_utf8(pilot.command().args(["ls"]).output().unwrap().stdout).unwrap();
    assert!(!listing.contains("    layout "), "{listing}");
    // The detail view names the layout; a canvas names its whole reason on one line.
    let human = pilot.command().args(["show", &ids[2]]).output().unwrap();
    let text = String::from_utf8(human.stdout).unwrap();
    assert!(text.contains("layout"), "{text}");
    assert!(text.contains("canvas"), "{text}");
    assert!(
        text.contains("A status board draws its own cards"),
        "{text}"
    );
    let column = pilot.command().args(["show", &ids[0]]).output().unwrap();
    assert!(
        String::from_utf8(column.stdout)
            .unwrap()
            .contains("column (max 1280 px)")
    );
    // The human create result points at what to read before writing markup.
    let human = pilot
        .command()
        .args([
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Human",
            "--layout",
            "column",
        ])
        .output()
        .unwrap();
    let text = String::from_utf8(human.stdout).unwrap();
    assert!(text.contains("column (max 1280 px)"), "{text}");
    // One row, so the two topics do not read like a duplicated label.
    assert_eq!(text.matches("read first").count(), 1, "{text}");
    assert!(
        text.contains(
            "tmt colab skill layout · tmt colab skill components · tmt colab skill page-style"
        ),
        "{text}"
    );
}
#[test]
fn create_adds_the_runtime_to_the_read_first_set_only_for_a_page_that_opts_in() {
    let pilot = Pilot::new(None);
    let interactive = pilot.root.join("interactive.html");
    fs::write(
        &interactive,
        "<meta name=\"tmt-colab-runtime\" content=\"react tailwind\">\n<div id=\"app\"></div>\n",
    )
    .unwrap();
    let plain = pilot.root.join("plain.html");
    fs::write(&plain, "<p>Static</p>\n").unwrap();
    for (file, expected) in [
        (&interactive, read_first(&["tmt colab skill runtime"])),
        (&plain, read_first(&[])),
    ] {
        let created = pilot.call(&[
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Opt-in",
            "--layout",
            "column",
            "--file",
            file.to_str().unwrap(),
            "--json",
        ]);
        assert_eq!(created["read"], expected, "{created}");
    }
    // A dashboard has no author markup, so it is sent to its own reference only.
    let dashboard = pilot.call(&["dashboard", "create", "--title", "Board", "--json"]);
    assert_eq!(
        dashboard["read"],
        json!(["tmt colab skill dashboard"]),
        "{dashboard}"
    );
    let human = pilot
        .command()
        .args(["dashboard", "create", "--title", "Board again"])
        .output()
        .unwrap();
    let text = String::from_utf8(human.stdout).unwrap();
    assert_eq!(text.matches("read first").count(), 1, "{text}");
    assert!(text.contains("tmt colab skill dashboard"), "{text}");
    for markup in ["layout", "components", "page-style"] {
        assert!(
            !text.contains(&format!("tmt colab skill {markup}")),
            "{text}"
        );
    }
}
#[test]
fn template_ls_lists_every_template_with_its_layout_and_needs_no_state() {
    let pilot = Pilot::new(None);
    let listed = pilot.call(&["template", "ls", "--json"]);
    let templates: Vec<(&str, &str)> = listed["templates"]
        .as_array()
        .unwrap()
        .iter()
        .map(|entry| {
            assert!(!entry["summary"].as_str().unwrap().is_empty(), "{entry}");
            (
                entry["name"].as_str().unwrap(),
                entry["layout"].as_str().unwrap(),
            )
        })
        .collect();
    assert_eq!(
        templates,
        [
            ("starter", "column"),
            ("report", "column"),
            ("review", "column"),
            ("compare", "column"),
            ("board", "full"),
            ("gallery", "column")
        ]
    );
    let human = pilot.command().args(["template", "ls"]).output().unwrap();
    assert!(
        human.status.success() && human.stderr.is_empty(),
        "{human:?}"
    );
    let text = String::from_utf8(human.stdout).unwrap();
    assert!(text.contains("BUILT-IN 6"), "{text}");
    assert!(text.contains("THIS SPACE 0"), "{text}");
    assert!(
        text.contains("starter") && text.contains("default"),
        "{text}"
    );
    for name in ["report", "review", "compare", "board", "gallery"] {
        assert!(text.contains(name), "{text}");
    }
    // Reading the catalog creates no local state.
    assert!(!pilot.root.join("selected/colab").exists());
}
#[test]
fn create_from_a_template_stores_its_layout_and_a_source_with_fresh_ids() {
    let pilot = Pilot::new(None);
    let mut sources = Vec::new();
    for (name, kind) in [
        ("report", "column"),
        ("review", "column"),
        ("board", "full"),
        ("gallery", "column"),
    ] {
        let created = pilot.call(&[
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            name,
            "--template",
            name,
            "--strict",
            "--json",
        ]);
        assert_eq!(created["template"], name, "{created}");
        assert_eq!(created["layout"], kind, "{created}");
        // A page from a template starts by reading the template's rules.
        let mut read = vec![format!("tmt colab template show {name}")];
        read.extend(
            read_first(&[])
                .as_array()
                .unwrap()
                .iter()
                .map(|command| command.as_str().unwrap().to_owned()),
        );
        assert_eq!(created["read"], json!(read), "{created}");
        assert_eq!(created["warnings"], json!([]), "{created}");
        let id = created["pageId"].as_str().unwrap();
        let shown = pilot.call(&["show", id, "--json"]);
        assert_eq!(shown["page"]["layout"], kind);
        let read = pilot.call(&["page", "read", id, "--json"]);
        let source = read["source"].as_str().unwrap().to_owned();
        assert!(!source.contains("{{"), "{source}");
        assert!(source.contains("tmt colab skill components"), "{source}");
        sources.push(source);
    }
    // A second page from the same template gets its own IDs: an ID is unique on its page.
    let again = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "again",
        "--template",
        "review",
        "--json",
    ]);
    let read = pilot.call(&["page", "read", again["pageId"].as_str().unwrap(), "--json"]);
    let ids = |source: &str| -> Vec<String> {
        source
            .split("data-id=\"")
            .skip(1)
            .map(|rest| rest.split('"').next().unwrap().to_owned())
            .collect()
    };
    let first = ids(&sources[1]);
    let second = ids(read["source"].as_str().unwrap());
    assert_eq!(first.len(), 4);
    assert!(
        first.iter().all(|id| !second.contains(id)),
        "{first:?} {second:?}"
    );
    // The human result names the template next to the layout and what to read.
    let human = pilot
        .command()
        .args([
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Human",
            "--template",
            "compare",
        ])
        .output()
        .unwrap();
    let text = String::from_utf8(human.stdout).unwrap();
    assert!(text.contains("template"), "{text}");
    assert!(text.contains("compare"), "{text}");
    assert!(text.contains("column (max 1280 px)"), "{text}");
}
#[test]
fn a_template_excludes_the_layout_and_source_options_and_unknown_names() {
    let pilot = Pilot::new(None);
    for extra in [vec!["--layout", "column"], vec!["--file", "page.html"]] {
        let mut command = vec![
            "page",
            "create",
            "--html",
            "--title",
            "Plan",
            "--template",
            "report",
        ];
        command.extend(extra.iter().copied());
        let output = pilot.command().args(&command).output().unwrap();
        assert_eq!(output.status.code(), Some(1), "{output:?}");
        assert!(
            String::from_utf8_lossy(&output.stderr).contains("cannot be used with"),
            "{output:?}"
        );
    }
    let unknown = pilot
        .command()
        .args([
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Plan",
            "--template",
            "memo",
        ])
        .output()
        .unwrap();
    assert_eq!(unknown.status.code(), Some(1), "{unknown:?}");
    let message = String::from_utf8_lossy(&unknown.stderr);
    assert!(
        message.contains("No template named memo") && message.contains("tmt colab template ls"),
        "{message}"
    );
    // A refused create leaves nothing behind.
    assert!(!pilot.root.join("selected/colab").exists());
}
#[test]
fn a_page_without_layout_metadata_reads_as_freeform() {
    let pilot = Pilot::new(None);
    seed_page(&pilot);
    let shown = pilot.call(&["show", PAGE, "--json"]);
    assert_eq!(shown["page"]["layout"], "freeform");
    assert!(shown["page"].get("layoutReason").is_none());
    let human = pilot.command().args(["show", PAGE]).output().unwrap();
    assert!(String::from_utf8_lossy(&human.stdout).contains("freeform"));
}
#[test]
fn page_layout_changes_only_the_layout_and_later_writes_keep_it() {
    for serving in [false, true] {
        let mut pilot = Pilot::new(None);
        let created = pilot.call(&[
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Board",
            "--layout",
            "column",
            "--json",
        ]);
        let id = created["pageId"].as_str().unwrap().to_owned();
        let file = pilot.root.join("page.html");
        fs::write(&file, "<p>First source</p>").unwrap();
        pilot.patch_call(&id, &["--file", file.to_str().unwrap(), "--json"]);
        if serving {
            pilot.start();
        }
        if serving {
            // Through the running serve, creation carries the whole layout and its reason too.
            let served = pilot.call(&[
                "page", "create", "--html", "--title", "Served", "--layout", "canvas", "--reason",
                "A board", "--json",
            ]);
            assert_eq!(served["layout"], "canvas", "{served}");
            let shown = pilot.call(&["show", served["pageId"].as_str().unwrap(), "--json"]);
            assert_eq!(shown["page"]["layout"], "canvas");
            assert_eq!(shown["page"]["layoutReason"], "A board");
        }
        let source = |pilot: &Pilot| pilot.call(&["page", "read", &id, "--json"]);
        let before = source(&pilot);
        let layout = |pilot: &Pilot| pilot.call(&["show", &id, "--json"])["page"].clone();
        // Column to canvas needs its reason; the source and the title do not move.
        failure(
            &pilot,
            &["page", "layout", &id, "canvas", "--json"],
            "COLAB_INPUT_INVALID",
        );
        let set = pilot.call(&[
            "page", "layout", &id, "canvas", "--reason", "A board", "--json",
        ]);
        assert_eq!(set["changed"], true, "{set}");
        assert_eq!(set["layout"], "canvas");
        assert_eq!(set["layoutReason"], "A board");
        let after = source(&pilot);
        assert_eq!(after["source"], before["source"]);
        assert_eq!(after["title"], before["title"]);
        assert_ne!(after["revision"], before["revision"]);
        assert_eq!(layout(&pilot)["layout"], "canvas");
        assert_eq!(layout(&pilot)["layoutReason"], "A board");
        // The same layout again publishes nothing.
        let again = pilot.call(&[
            "page", "layout", &id, "canvas", "--reason", "A board", "--json",
        ]);
        assert_eq!(again["changed"], false, "{again}");
        assert_eq!(source(&pilot)["revision"], after["revision"]);
        // A source write and a patch keep the layout and its reason.
        fs::write(&file, "<p>Second source</p>").unwrap();
        pilot.patch_call(&id, &["--file", file.to_str().unwrap(), "--json"]);
        pilot.call(&[
            "page",
            "patch",
            &id,
            "--find",
            "Second",
            "--replace",
            "Third",
            "--json",
        ]);
        assert_eq!(source(&pilot)["source"], "<p>Third source</p>");
        assert_eq!(layout(&pilot)["layout"], "canvas");
        assert_eq!(layout(&pilot)["layoutReason"], "A board");
        // Changing back to a column drops the reason.
        pilot.call(&["page", "layout", &id, "column", "--json"]);
        let page = layout(&pilot);
        assert_eq!(page["layout"], "column");
        assert!(page.get("layoutReason").is_none(), "{page}");
        // A stale revision refuses without changing anything.
        let stale = source(&pilot)["revision"].as_str().unwrap().to_owned();
        pilot.call(&["page", "layout", &id, "full", "--json"]);
        failure(
            &pilot,
            &[
                "page",
                "layout",
                &id,
                "column",
                "--expected-revision",
                &stale,
                "--json",
            ],
            "COLAB_STALE_BASE",
        );
        assert_eq!(layout(&pilot)["layout"], "full");
        // A reason belongs to a canvas only.
        failure(
            &pilot,
            &["page", "layout", &id, "full", "--reason", "nope", "--json"],
            "COLAB_INPUT_INVALID",
        );
        if serving {
            pilot.stop();
        }
    }
}
const CREATION_DOOR: &str = r#"{"running":true,"origin":"http://127.0.0.1:53253","path":"/r/abcdefghijkl2345","machineId":"40000000-0000-4000-8000-000000000001"}"#;
const DOOR: &str = r#"{"running":true,"origin":"http://127.0.0.1:53253","path":"/r/3e2c69f7"}"#;
#[test]
fn reader_links_print_a_full_url_only_while_a_door_runs() {
    let pilot = Pilot::new(None);
    seed_page(&pilot);
    pilot.call(&["share", "mode", PAGE, "link", "--yes", "--json"]);
    let add = |status: Option<&str>, extra: &[&str]| {
        let mut command = status.map_or_else(|| pilot.command(), |s| pilot.command_with_door(s));
        let out = command
            .args(["share", "link", "add", PAGE, "--yes"])
            .args(extra)
            .output()
            .unwrap();
        assert!(out.status.success(), "{out:?}");
        String::from_utf8(out.stdout).unwrap()
    };
    // No door: the path alone, with how to get a full link.
    let plain: Value = serde_json::from_str(&add(None, &["--json"])).unwrap();
    assert!(plain.get("readerUrl").is_none());
    assert!(add(None, &[]).contains("Browser access needs the Remote extension"));
    let running: Value = serde_json::from_str(&add(Some(DOOR), &["--json"])).unwrap();
    let path = running["readerPath"].as_str().unwrap();
    assert_eq!(
        running["readerUrl"],
        format!("http://127.0.0.1:53253{path}")
    );
    let human = add(Some(DOOR), &[]);
    assert!(human.contains("http://127.0.0.1:53253/read/"), "{human}");
    assert!(!human.contains("start tmt remote serve"));
    // The listing never carries a link, with or without a door.
    let listed = pilot
        .command_with_door(DOOR)
        .args(["share", "link", "list", PAGE, "--json"])
        .output()
        .unwrap();
    assert!(!String::from_utf8_lossy(&listed.stdout).contains("readerUrl"));
}
#[test]
fn created_pages_only_print_short_links_and_root_paths_while_a_door_runs() {
    let pilot = Pilot::new(None);
    pilot.opener(0);
    let json = |status: &str| -> Value {
        let before = pilot
            .creation_calls()
            .iter()
            .filter(|s| *s == "remote status --machine --json")
            .count();
        let out = pilot
            .command_with_creation_door(status)
            .args([
                "page",
                "create",
                "--html",
                "--reason",
                "Exercise the HTML source path",
                "--title",
                "Linked",
                "--layout",
                "column",
                "--json",
            ])
            .output()
            .unwrap();
        assert!(out.status.success(), "{out:?}");
        pilot.assert_creation_acquisitions(before + 1);
        serde_json::from_slice(&out.stdout).unwrap()
    };
    // No door (the fixture core has no remote status): relative path, no url.
    let plain = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Plain",
        "--layout",
        "column",
        "--json",
    ]);
    assert!(plain.get("url").is_none());
    for status in [
        r#"{"running":false}"#,
        "not json",
        r#"{"running":true,"origin":"http://127.0.0.1:1/x","path":"/r/ab"}"#,
    ] {
        let value = json(status);
        assert!(
            value["link"].is_null() && value["shortLink"].is_null(),
            "{status}"
        );
        assert!(value["paired"].is_null());
        assert_eq!(value["next"], json!([]));
    }
    let created = json(CREATION_DOOR);
    let read = pilot.call(&[
        "page",
        "read",
        created["pageId"].as_str().unwrap(),
        "--json",
    ]);
    assert_eq!(
        read["creationRecipient"]["agentId"],
        "50000000-0000-1000-8000-000000000001"
    );
    assert_eq!(
        read["creationRecipient"]["machineId"],
        "40000000-0000-4000-8000-000000000001"
    );
    let path = created["path"].as_str().unwrap();
    assert!(path.starts_with("/colab/p/"));
    assert_eq!(
        created["shortLink"],
        format!(
            "http://127.0.0.1:53253/colab/p/{}",
            &created["pageId"].as_str().unwrap()[..8]
        )
    );
    assert!(plain["shortLink"].is_null());
    assert_eq!(created["link"], format!("http://127.0.0.1:53253{path}"));
    let human = pilot
        .command_with_creation_door(CREATION_DOOR)
        .args([
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Human link",
            "--layout",
            "column",
        ])
        .output()
        .unwrap();
    assert!(
        human.status.success() && human.stderr.is_empty(),
        "{human:?}"
    );
    let text = String::from_utf8(human.stdout).unwrap();
    assert!(text.contains("http://127.0.0.1:53253/colab/p/"), "{text}");
    assert!(!text.contains("start tmt remote serve"));
    // A stopped opt-in is exact; an extra field is malformed rather than evidence of stopping.
    let stopped = pilot
        .command_with_creation_door(r#"{"running":false,"lastPort":53253}"#)
        .args([
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Stopped",
            "--layout",
            "column",
        ])
        .output()
        .unwrap();
    let text = String::from_utf8(stopped.stdout).unwrap();
    assert!(
        text.contains("(run tmt colab serve to get a full link)"),
        "{text}"
    );
    let malformed = pilot
        .command_with_creation_door(r#"{"running":false,"lastPort":53253,"future":1}"#)
        .args([
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Malformed stopped",
            "--layout",
            "column",
        ])
        .output()
        .unwrap();
    assert!(malformed.status.success());
    let text = String::from_utf8(malformed.stdout).unwrap();
    assert!(
        text.contains("Remote link unavailable from the creation snapshot"),
        "{text}"
    );
    assert!(!text.contains("run tmt colab serve"));
    // An older command still offers ordinary status; creation must never fall back to it.
    fs::write(
        pilot.root.join("publisher"),
        r#"{"identity":{"name":"creator","id":"50000000-0000-1000-8000-000000000001"}}"#,
    )
    .unwrap();
    let old = pilot
        .command()
        .env("TMT_EXECUTABLE", pilot.creation_core(None, None))
        .args([
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Old CLI",
            "--layout",
            "column",
            "--open",
            "--json",
        ])
        .output()
        .unwrap();
    assert!(old.status.success());
    let old: Value = serde_json::from_slice(&old.stdout).unwrap();
    assert!(old["link"].is_null() && old["shortLink"].is_null() && old["paired"].is_null());
    assert_eq!(old["next"], json!([]));
    assert!(
        pilot
            .call(&["page", "read", old["pageId"].as_str().unwrap(), "--json"])
            .get("creationRecipient")
            .is_none()
    );
    let old_human = pilot
        .command()
        .env("TMT_EXECUTABLE", pilot.creation_core(None, None))
        .args([
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Old CLI human",
            "--layout",
            "column",
            "--open",
        ])
        .output()
        .unwrap();
    assert!(old_human.status.success());
    let text = String::from_utf8(old_human.stdout).unwrap();
    assert!(
        text.contains("Remote link unavailable from the creation snapshot"),
        "{text}"
    );
    for instruction in [
        "install",
        "upgrade",
        "restart",
        "tmt colab serve",
        "tmt remote pair",
    ] {
        assert!(!text.contains(instruction), "{text}");
    }
    assert!(pilot.opened().is_empty());
    pilot.assert_creation_acquisitions(9);
    assert_eq!(
        pilot
            .creation_calls()
            .iter()
            .filter(|s| *s == "remote members --json --limit 10")
            .count(),
        2
    );
}
#[test]
fn a_door_that_does_not_answer_in_time_falls_back_to_the_relative_path() {
    let pilot = Pilot::new(None);
    let mut cmd = pilot.command();
    cmd.env(
        "TMT_EXECUTABLE",
        pilot.creation_core(Some(CREATION_DOOR), Some(8)),
    );
    // Capture to a file and wait on the process itself: a parallel test's child can inherit a pipe
    // end and delay its EOF, which says nothing about this command's own duration.
    let capture = pilot.root.join("slow.out");
    let started = Instant::now();
    let status = cmd
        .args([
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Slow",
            "--layout",
            "column",
            "--json",
        ])
        .stdout(fs::File::create(&capture).unwrap())
        .status()
        .unwrap();
    assert!(status.success());
    pilot.assert_creation_acquisitions(1);
    assert!(
        pilot
            .creation_calls()
            .iter()
            .all(|s| s != "remote members --json --limit 10")
    );
    assert!(
        started.elapsed() >= Duration::from_secs(2),
        "opt-in deadline was not exercised"
    );
    assert!(
        started.elapsed() < Duration::from_secs(7),
        "{:?}",
        started.elapsed()
    );
    let out = fs::read(&capture).unwrap();
    let created: Value = serde_json::from_slice(&out).unwrap();
    assert!(created["link"].is_null() && created["shortLink"].is_null());
    assert!(created["paired"].is_null());
    assert_eq!(created["next"], json!([]));
    assert!(created["path"].as_str().unwrap().starts_with("/colab/p/"));
}

#[test]
fn human_output_is_readable_and_the_decoder_note_is_not_repeated_per_command() {
    let pilot = Pilot::new(None);
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Notes",
        "--layout",
        "column",
        "--json",
    ]);
    let page = created["pageId"].as_str().unwrap();
    confirm_cloud_copy(&pilot, page, 30 * DAY_MS);
    let human = |args: &[&str]| {
        let out = pilot.command().args(args).output().unwrap();
        assert!(out.status.success(), "{out:?}");
        (
            String::from_utf8(out.stdout).unwrap(),
            String::from_utf8(out.stderr).unwrap(),
        )
    };
    // `show` is a summary, not raw JSON blobs.
    let (shown, warning) = human(&["show", page]);
    assert!(
        shown.contains("audience") && shown.contains("private · shared history"),
        "{shown}"
    );
    assert!(
        shown.contains("membership") && shown.contains("revision "),
        "{shown}"
    );
    assert!(shown.contains("links") && shown.contains('–'), "{shown}");
    assert!(!shown.contains('{') && !shown.contains('['), "{shown}");
    assert!(
        shown.contains("expiry") && shown.contains("in 29 days") && !shown.contains(" UTC"),
        "{shown}"
    );
    assert!(warning.is_empty(), "{warning}");
    // Page read/write keep decoder state in JSON only.
    let (source, metadata) = human(&["page", "read", page]);
    assert_eq!(source, "");
    assert!(
        metadata.contains("PAGE SOURCE") && !metadata.contains("decoder"),
        "{metadata}"
    );
    let revision = pilot.call(&["page", "read", page, "--json"]);
    assert!(revision["memoryLimit"].is_string());
    let (written, _) = human(&borrowed(&pilot.patch_args(
        page,
        &[
            "--expected-revision",
            revision["revision"].as_str().unwrap(),
            "--file",
            "-",
        ],
    )));
    // (stdin is empty here, so the write is the same empty source and publishes nothing)
    assert!(
        written.contains("PAGE UNCHANGED") && !written.contains("decoder"),
        "{written}"
    );
    // Help examples cover creating a page and sharing it.
    let (root, _) = human(&["help"]);
    assert!(
        root.contains("page create") && root.contains("share mode"),
        "{root}"
    );
    let (group, _) = human(&["help", "page"]);
    assert!(group.contains("page create"), "{group}");
}
#[test]
fn serve_names_the_link_only_when_a_door_runs_and_never_prints_the_decoder_note() {
    for door in [false, true] {
        let pilot = Pilot::new(None);
        let mut cmd = if door {
            pilot.command_with_door(DOOR)
        } else {
            pilot.command()
        };
        let mut child = cmd
            .args(["serve", "--foreground"])
            .stdout(Stdio::piped())
            .stderr(Stdio::null())
            .spawn_owned()
            .unwrap();
        let mut reader = BufReader::new(child.stdout.take().unwrap());
        let mut text = String::new();
        let deadline = Instant::now() + Duration::from_secs(5);
        let wanted = "create";
        while !text.contains(wanted) && Instant::now() < deadline {
            let mut line = String::new();
            if reader.read_line(&mut line).unwrap() == 0 {
                break;
            }
            text.push_str(&line);
        }
        kill(Pid::from_raw(child.id() as i32), Signal::SIGTERM).unwrap();
        child.wait().unwrap();
        assert!(!text.contains("decoder"), "{text}");
        if door {
            assert!(text.contains("http://127.0.0.1:53253"), "{text}");
        } else {
            assert!(text.contains("local only"), "{text}");
        }
    }
}

fn full_management_cases() -> Vec<(&'static str, Vec<String>)> {
    use ed25519_dalek::SigningKey;
    use tmt_colab_model::{values, wrap};
    let sign = values::encode_binary(&SigningKey::from_bytes(&[19; 32]).verifying_key().to_bytes());
    let enc = values::encode_binary(
        &wrap::RecipientKey::from_seed(&[20; 32])
            .unwrap()
            .public_key(),
    );
    let member = "20000000-0000-4000-8000-000000000009";
    vec![
        (
            "member.add",
            vec![
                "share",
                "member",
                "add",
                PAGE,
                member,
                "viewer",
                "--sign-key",
                &sign,
                "--enc-key",
                &enc,
            ],
        ),
        (
            "member.remove",
            vec!["share", "member", "remove", PAGE, MEMBER],
        ),
        (
            "member.role",
            vec!["share", "member", "role", PAGE, MEMBER, "viewer"],
        ),
        ("history.current", vec!["share", "history", PAGE, "current"]),
        ("history.shared", vec!["share", "history", PAGE, "shared"]),
        ("retention.days", vec!["retention", PAGE, "21"]),
        ("retention.forever", vec!["retention", PAGE, "forever"]),
        ("archive", vec!["archive", PAGE]),
        ("delete", vec!["delete", PAGE]),
    ]
    .into_iter()
    .map(|(name, args)| (name, args.into_iter().map(str::to_owned).collect()))
    .collect()
}
fn words(args: &[String]) -> Vec<&str> {
    args.iter().map(String::as_str).collect()
}
fn frozen_management(base: &[String], operation: &str, revision: &str) -> Vec<String> {
    base.iter()
        .map(String::as_str)
        .chain([
            "--yes",
            "--operation-id",
            operation,
            "--expected-revision",
            revision,
            "--json",
        ])
        .map(str::to_owned)
        .collect()
}

#[test]
fn full_management_cli_serving_and_stopped_commits_policy_and_replays_after_restart() {
    for serving in [false, true] {
        for (name, base) in full_management_cases()
            .into_iter()
            .flat_map(|(name, args)| {
                let short = args
                    .iter()
                    .map(|arg| {
                        if arg == PAGE {
                            PAGE[..8].to_owned()
                        } else {
                            arg.clone()
                        }
                    })
                    .collect();
                [(name, args), (name, short)]
            })
        {
            let mut pilot = Pilot::new(None);
            seed_page(&pilot);
            if serving {
                pilot.start();
            }
            if name == "history.shared" {
                pilot.call(&["share", "history", PAGE, "current", "--json"]);
            }
            let policy = pilot.call(&["retention", PAGE, "--json"]);
            assert_eq!(policy["page"]["retentionDays"], 30);
            let revision = policy["membershipHead"]["revision"].as_str().unwrap();
            let stale_revision = (revision.parse::<u64>().unwrap() - 1).to_string();
            let stale = frozen_management(
                &base,
                "40000000-0000-4000-8000-000000000098",
                &stale_revision,
            );
            failure(&pilot, &words(&stale), "COLAB_STALE_HEAD");
            assert_eq!(pilot.call(&["retention", PAGE, "--json"]), policy);
            let args = frozen_management(&base, "40000000-0000-4000-8000-000000000099", revision);
            let committed = pilot.call(&words(&args));
            assert_eq!(committed["pageId"], PAGE);
            assert_eq!(committed["expectedRevision"], revision);
            assert_eq!(
                pilot.call(&words(&args)),
                committed,
                "{name}: immediate replay"
            );
            if name == "delete" {
                assert_eq!(
                    pilot.call(&["ls", "--archived", "--json"])["pages"],
                    json!([])
                );
                // The delete is listed from the signed log: the page ID and the revision of its
                // statement, which is the head it made (#6739).
                let deleted = pilot.call(&["ls", "--deleted", "--json"]);
                let row = &deleted["deleted"][0];
                assert_eq!(deleted["deleted"].as_array().unwrap().len(), 1, "{deleted}");
                assert_eq!(row["pageId"], PAGE, "{deleted}");
                assert_eq!(
                    row["revision"], committed["membershipHead"]["revision"],
                    "{deleted}"
                );
                // Since schema 29 a delete also records its time and who asked (#6739): this one is a
                // local command, named by the caller's TMT identity (the publisher fixture).
                assert!(
                    row["deletedAt"].as_u64().is_some_and(|at| at > 0),
                    "{deleted}"
                );
                assert_eq!(
                    row["by"],
                    json!({"kind": "cli", "id": "Fixture agent"}),
                    "{deleted}"
                );
                assert_eq!(
                    deleted["membershipHead"], committed["membershipHead"],
                    "{deleted}"
                );
                failure(
                    &pilot,
                    &["delete", PAGE, "--yes", "--json"],
                    "COLAB_PAGE_DELETED",
                );
                let new = frozen_management(
                    &base,
                    "40000000-0000-4000-8000-000000000097",
                    committed["membershipHead"]["revision"].as_str().unwrap(),
                );
                failure(&pilot, &words(&new), "COLAB_DENIED");
                let db = rusqlite::Connection::open_with_flags(
                    pilot.root.join("selected/colab/space.db"),
                    rusqlite::OpenFlags::SQLITE_OPEN_READ_ONLY,
                )
                .unwrap();
                for table in [
                    "streams",
                    "receipts",
                    "checkpoints",
                    "baselines",
                    "wraps",
                    "epoch_secrets",
                ] {
                    let count: i64 = db
                        .query_row(
                            &format!("SELECT count(*) FROM {table} WHERE page=?"),
                            [PAGE],
                            |row| row.get(0),
                        )
                        .unwrap();
                    assert_eq!(count, 0, "deleted {table}");
                }
                assert_eq!(
                    db.query_row("SELECT count(*) FROM pages WHERE page=?", [PAGE], |row| row
                        .get::<_, i64>(0))
                        .unwrap(),
                    1
                );
                assert_eq!(
                    db.query_row(
                        "SELECT count(*) FROM owner_operations WHERE id=?",
                        ["40000000-0000-4000-8000-000000000099"],
                        |row| row.get::<_, i64>(0)
                    )
                    .unwrap(),
                    1
                );
                drop(db);
                pilot.call(&[
                    "page",
                    "create",
                    "--html",
                    "--reason",
                    "Exercise the HTML source path",
                    "--title",
                    "Later page",
                    "--layout",
                    "column",
                    "--json",
                ]);
            } else {
                let detail = pilot.call(&["show", PAGE, "--json"]);
                match name {
                    "member.add" => assert!(detail["members"].as_array().unwrap().iter().any(
                        |m| m["id"] == base[4] && m["role"] == "viewer" && m["revoked"] == false
                    )),
                    "member.remove" => assert!(
                        detail["members"]
                            .as_array()
                            .unwrap()
                            .iter()
                            .any(|m| m["id"] == MEMBER && m["revoked"] == true)
                    ),
                    "member.role" => assert!(
                        detail["members"]
                            .as_array()
                            .unwrap()
                            .iter()
                            .any(|m| m["id"] == MEMBER && m["role"] == "viewer")
                    ),
                    "history.current" => assert_eq!(detail["page"]["history"], "current"),
                    "history.shared" => assert_eq!(detail["page"]["history"], "shared"),
                    "retention.days" => assert_eq!(detail["page"]["retentionDays"], 21),
                    "retention.forever" => assert_eq!(detail["page"]["retentionDays"], Value::Null),
                    "archive" => {
                        assert_eq!(detail["page"]["archived"], true);
                        assert_eq!(detail["page"]["title"], Value::Null);
                        assert_eq!(pilot.call(&["ls", "--json"])["pages"], json!([]));
                        assert_eq!(
                            pilot.call(&["ls", "--archived", "--json"])["pages"]
                                .as_array()
                                .unwrap()
                                .len(),
                            1
                        );
                        failure(
                            &pilot,
                            &["share", "history", PAGE, "shared", "--yes", "--json"],
                            "COLAB_DENIED",
                        );
                    }
                    _ => unreachable!(),
                }
                pilot.call(&["retention", PAGE, "42", "--json"]);
                assert_eq!(
                    pilot.call(&["retention", PAGE, "--json"])["page"]["retentionDays"],
                    42
                );
            }
            let later = pilot.call(&["ls", "--archived", "--json"])["membershipHead"].clone();
            assert_ne!(later, committed["membershipHead"]);
            if serving {
                pilot.stop();
            }
            pilot.start();
            assert_eq!(
                pilot.call(&words(&args)),
                committed,
                "{name}: durable original head after restart"
            );
            let mut conflict = args.clone();
            let position = conflict
                .iter()
                .position(|v| v == "--expected-revision")
                .unwrap();
            conflict[position + 1] = later["revision"].as_str().unwrap().into();
            failure(&pilot, &words(&conflict), "COLAB_CONFLICT");
            assert_eq!(
                pilot.call(&["ls", "--archived", "--json"])["membershipHead"],
                later
            );
            pilot.stop();
        }
    }
}

#[test]
fn full_management_confirmation_input_and_retention_reads_preserve_state() {
    for serving in [false, true] {
        let mut pilot = Pilot::new(None);
        seed_page(&pilot);
        let expires = confirm_cloud_copy(&pilot, PAGE, 30 * DAY_MS);
        if serving {
            pilot.start();
        }
        pilot.call(&["share", "member", "role", PAGE, MEMBER, "viewer", "--json"]);
        pilot.call(&["share", "history", PAGE, "current", "--json"]);
        let before = pilot.call(&["retention", PAGE, "--json"]);
        let add = full_management_cases().remove(0).1;
        let mut unconfirmed_add = add.clone();
        unconfirmed_add.push("--json".into());
        confirmation_required(
            &pilot,
            &words(&unconfirmed_add),
            &format!(
                "Adding member 20000000-0000-4000-8000-000000000009 as viewer gives them access to page {PAGE}, and copies they make can't be recalled later."
            ),
            "add the member",
        );
        for (base, consequence, action) in [
            (
                vec!["share", "member", "role", PAGE, MEMBER, "editor", "--json"],
                format!("Making member {MEMBER} an editor lets them edit page {PAGE}."),
                "change the role",
            ),
            (
                vec!["share", "history", PAGE, "shared", "--json"],
                format!(
                    "Sharing the full history of page {PAGE} lets readers see deleted text, snapshots, comments and agent replies, and copies can't be recalled later."
                ),
                "share the history",
            ),
            (
                vec!["delete", PAGE, "--json"],
                format!(
                    "Deleting page {PAGE} is permanent; copied text and earlier public history can't be recalled."
                ),
                "delete",
            ),
        ] {
            confirmation_required(&pilot, &base, &consequence, action);
        }
        for days in ["0", "-1", "01", "9007199254740992", "1.5", "Forever"] {
            failure(
                &pilot,
                &["retention", PAGE, days, "--json"],
                "COLAB_INPUT_INVALID",
            );
        }
        for (flag, invalid) in [
            ("--sign-key", "AA"),
            ("--enc-key", "AA"),
            ("--enc-key", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"),
        ] {
            let mut args = frozen_management(
                &add,
                "40000000-0000-4000-8000-000000000099",
                before["membershipHead"]["revision"].as_str().unwrap(),
            );
            let position = args.iter().position(|v| v == flag).unwrap();
            args[position + 1] = invalid.into();
            failure(&pilot, &words(&args), "COLAB_INPUT_INVALID");
        }
        assert_eq!(pilot.call(&["retention", PAGE, "--json"]), before);
        let human = pilot.command().args(["retention", PAGE]).output().unwrap();
        assert!(human.status.success());
        let shown = String::from_utf8(human.stdout).unwrap();
        assert!(shown.contains(PAGE));
        assert!(shown.contains("retention") && shown.contains("30 days"));
        assert!(shown.contains("membership") && shown.contains("revision"));
        assert!(!shown.contains("retentionDays") && !shown.contains('{'));
        assert!(!shown.contains("audience") && !shown.contains("epoch"));
        assert!(human.stderr.is_empty());
        assert!(
            shown.contains("last edit") && shown.contains("expiry") && shown.contains("in 29 days")
        );
        assert!(!shown.contains(" UTC"));
        assert_eq!(before["page"]["expiresAtMs"], expires);
        assert_eq!(before["page"]["warnings"], json!([]));
        let catalog = pilot.call(&["ls", "--json"]);
        for field in ["retentionDays", "lastUpdateAtMs", "expiresAtMs", "warnings"] {
            assert_eq!(before["page"][field], catalog["pages"][0][field]);
        }
        pilot.call(&[
            "share", "member", "role", PAGE, MEMBER, "editor", "--yes", "--json",
        ]);
        pilot.call(&["share", "history", PAGE, "shared", "--yes", "--json"]);
        for mut args in [
            add,
            vec![
                "share".into(),
                "member".into(),
                "role".into(),
                PAGE.into(),
                MEMBER.into(),
                "viewer".into(),
            ],
            vec![
                "share".into(),
                "member".into(),
                "remove".into(),
                PAGE.into(),
                MEMBER.into(),
            ],
            vec!["retention".into(), PAGE.into(), "forever".into()],
            vec!["archive".into(), PAGE.into()],
            vec!["delete".into(), PAGE.into()],
        ] {
            args.push("--yes".into());
            let human = pilot.command().args(&args).output().unwrap();
            assert!(human.status.success(), "{human:?}");
            assert!(human.stderr.is_empty());
            let shown = String::from_utf8(human.stdout).unwrap();
            assert!(shown.contains("operation"));
            assert!(shown.contains("expected revision"));
            assert!(shown.contains("membership") && shown.contains("revision"));
            assert!(!shown.contains("operationId") && !shown.contains("expectedRevision"));
            assert!(!shown.contains('{'));
            if args[0] == "retention" {
                let read = pilot.command().args(["retention", PAGE]).output().unwrap();
                assert!(read.status.success());
                let shown = String::from_utf8(read.stdout).unwrap();
                assert!(shown.contains("retention") && shown.contains("forever"));
                assert_eq!(
                    pilot.call(&["retention", PAGE, "--json"])["page"]["retentionDays"],
                    Value::Null
                );
            }
        }
        if serving {
            pilot.stop();
        }
    }
    for command in [
        vec!["share", "member", "add"],
        vec!["share", "member", "remove"],
        vec!["share", "member", "role"],
        vec!["share", "history"],
        vec!["retention"],
        vec!["archive"],
        vec!["delete"],
    ] {
        let pilot = Pilot::new(None);
        let mut args = vec!["help"];
        args.extend(command.iter().copied());
        let help = pilot.command().args(&args).output().unwrap();
        assert!(help.status.success());
        let help = String::from_utf8(help.stdout).unwrap();
        assert!(help.contains("tmt colab"));
        if command == ["share", "member", "add"] {
            assert!(help.contains("Advanced or scripted use"));
        }
        assert!(!pilot.root.join("selected").exists());
    }
}

#[test]
fn every_full_management_mutation_preserves_correlation_and_never_falls_back_after_ipc() {
    use tmt_colab::keyring::Layout;
    for (name, base) in full_management_cases() {
        for response in [Some("DENIED"), None, Some("MALFORMED"), Some("STATUS")] {
            let pilot = Pilot::new(None);
            seed_page(&pilot);
            let db = pilot.root.join("selected/colab/space.db");
            let before = fs::read(&db).unwrap();
            let layout = Layout::existing(&pilot.root.join("selected"))
                .unwrap()
                .unwrap();
            let _lock = layout.serve_lock().unwrap();
            let socket = layout.directory.join(tmt_colab::socket::SOCKET);
            let listener = UnixListener::bind(&socket).unwrap();
            fs::set_permissions(&socket, fs::Permissions::from_mode(0o600)).unwrap();
            let server = thread::spawn(move || {
                let (mut stream, _) = listener.accept().unwrap();
                stream
                    .set_read_timeout(Some(Duration::from_secs(5)))
                    .unwrap();
                let mut request = Vec::new();
                stream.read_to_end(&mut request).unwrap();
                let offset = request.windows(4).position(|w| w == b"\r\n\r\n").unwrap() + 4;
                assert!(request.starts_with(b"POST /.tmt/colab/management HTTP/1.1"));
                assert!(!String::from_utf8_lossy(&request[..offset]).contains("tmt-device"));
                let request: Value = serde_json::from_slice(&request[offset..]).unwrap();
                assert_eq!(
                    request["operationId"],
                    "40000000-0000-4000-8000-000000000099"
                );
                assert_eq!(request["expectedRevision"], "2");
                let operation = match name {
                    "history.current" | "history.shared" => "page.history",
                    "retention.days" | "retention.forever" => "retention.set",
                    "archive" => "page.archive",
                    "delete" => "page.delete",
                    v => v,
                };
                assert_eq!(request["operation"], operation);
                if let Some(response) = response {
                    let (status, body) = if response == "DENIED" {
                        (403, "DENIED")
                    } else if response == "STATUS" {
                        (409, "DENIED")
                    } else {
                        (200, "{invalid")
                    };
                    write!(stream, "HTTP/1.1 {status} Test\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}", body.len()).unwrap();
                }
            });
            let args = frozen_management(&base, "40000000-0000-4000-8000-000000000099", "2");
            let error = failure(
                &pilot,
                &words(&args),
                if response == Some("DENIED") {
                    "COLAB_DENIED"
                } else {
                    "COLAB_OUTCOME_UNKNOWN"
                },
            );
            server.join().unwrap();
            assert_eq!(error["operationId"], "40000000-0000-4000-8000-000000000099");
            assert_eq!(error["expectedRevision"], "2");
            assert_eq!(
                fs::read(&db).unwrap(),
                before,
                "{name}: no offline fallback"
            );
            fs::remove_file(socket).unwrap();
        }
    }
}

#[test]
fn full_management_rejected_inputs_and_missing_confirmations_send_no_ipc() {
    let pilot = Pilot::new(None);
    seed_page(&pilot);
    pilot.call(&["share", "member", "role", PAGE, MEMBER, "viewer", "--json"]);
    pilot.call(&["share", "history", PAGE, "current", "--json"]);
    let layout = tmt_colab::keyring::Layout::existing(&pilot.root.join("selected"))
        .unwrap()
        .unwrap();
    let _lock = layout.serve_lock().unwrap();
    let socket = layout.directory.join(tmt_colab::socket::SOCKET);
    let listener = UnixListener::bind(&socket).unwrap();
    listener.set_nonblocking(true).unwrap();
    fs::set_permissions(&socket, fs::Permissions::from_mode(0o600)).unwrap();
    let mut add = full_management_cases().remove(0).1;
    add.push("--json".into());
    let mut cases = vec![(add.clone(), "COLAB_CONFIRMATION_REQUIRED")];
    for args in [
        vec!["share", "member", "role", PAGE, MEMBER, "editor", "--json"],
        vec!["share", "history", PAGE, "shared", "--json"],
        vec!["delete", PAGE, "--json"],
        vec!["retention", PAGE, "0", "--json"],
        vec!["retention", PAGE, "9007199254740992", "--json"],
    ] {
        let code = if args[0] == "retention" {
            "COLAB_INPUT_INVALID"
        } else {
            "COLAB_CONFIRMATION_REQUIRED"
        };
        cases.push((args.into_iter().map(str::to_owned).collect(), code));
    }
    add.push("--yes".into());
    let key = add.iter().position(|v| v == "--enc-key").unwrap();
    add[key + 1] = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA".into();
    cases.push((add, "COLAB_INPUT_INVALID"));
    for (args, code) in cases {
        failure(&pilot, &words(&args), code);
        assert!(
            matches!(listener.accept(), Err(e) if e.kind() == std::io::ErrorKind::WouldBlock),
            "refused CLI request reached IPC"
        );
    }
    fs::remove_file(socket).unwrap();
}

#[test]
fn cli_member_changes_capture_complete_verified_assignments() {
    use ed25519_dalek::SigningKey;
    use tmt_colab::{
        keyring::{Keyring, Layout},
        store::{Store, owner::Recipient},
        transitions::{Engine, MemberAction, MemberRequest},
    };
    use tmt_colab_model::wrap;
    for serving in [false, true] {
        for action in ["role", "remove"] {
            let mut pilot = Pilot::new(None);
            seed_page(&pilot);
            let second = pilot.call(&[
                "page",
                "create",
                "--html",
                "--reason",
                "Exercise the HTML source path",
                "--title",
                "Second assignment",
                "--layout",
                "column",
                "--json",
            ]);
            let second_id = second["pageId"].as_str().unwrap();
            let target = "20000000-0000-4000-8000-000000000009";
            let layout = Layout::existing(&pilot.root.join("selected"))
                .unwrap()
                .unwrap();
            {
                let _lock = layout.serve_lock().unwrap();
                let key = Keyring::read(&layout).unwrap();
                let mut store = Store::open(&layout).unwrap();
                let mut pages = vec![PAGE.to_owned(), second_id.to_owned()];
                pages.sort();
                let head = store
                    .owner_head(&key.space_id, &key.owner_public())
                    .unwrap()
                    .unwrap();
                let mut engine =
                    Engine::with_decoder_config(support::decoder_config(PathBuf::from(BINARY)))
                        .unwrap();
                engine
                    .member(
                        &mut store,
                        &key,
                        MemberRequest {
                            operation_id: "40000000-0000-4000-8000-000000000099",
                            expected_revision: head.revision,
                            action: MemberAction::Add(Recipient {
                                kind: "member".into(),
                                id: target.into(),
                                role: Some("editor".into()),
                                signing_key: SigningKey::from_bytes(&[19; 32])
                                    .verifying_key()
                                    .to_bytes(),
                                encryption_key: wrap::RecipientKey::from_seed(&[20; 32])
                                    .unwrap()
                                    .public_key(),
                                pages,
                                revoked: false,
                            }),
                        },
                        1,
                    )
                    .unwrap();
                store.close().unwrap();
            }
            if serving {
                pilot.start();
            }
            let first_before = pilot.call(&["show", PAGE, "--json"]);
            let second_before = pilot.call(&["show", second_id, "--json"]);
            let mut args = vec!["share", "member", action, PAGE, target];
            if action == "role" {
                args.push("viewer");
            }
            args.push("--json");
            pilot.call(&args);
            for (id, before) in [(PAGE, first_before), (second_id, second_before)] {
                let detail = pilot.call(&["show", id, "--json"]);
                if action == "remove" {
                    assert_ne!(detail["page"]["epoch"], before["page"]["epoch"]);
                } else {
                    // Role reduction retains read keys; the engine cuts writer sequences.
                    assert_eq!(detail["page"]["epoch"], before["page"]["epoch"]);
                }
                let recipient = detail["members"]
                    .as_array()
                    .unwrap()
                    .iter()
                    .find(|m| m["id"] == target)
                    .unwrap();
                assert_eq!(recipient["pages"].as_array().unwrap().len(), 2);
                if action == "role" {
                    assert_eq!(recipient["role"], "viewer");
                } else {
                    assert_eq!(recipient["revoked"], true);
                }
            }
            if serving {
                pilot.stop();
            }
        }
    }
}

const READY: &str = r#"{"profile":"local-v1","binding":"loopback-http","state":"ready","address":"http://127.0.0.1:53253/r/3e2c69f7","machineId":"m","windowId":"w","startupCoreCalls":2}"#;
const STOPPED: &str = r#"{"running":false,"lastPort":53253}"#;
const PAGE_LINK: &str = "http://127.0.0.1:53253/colab/";
// Remote's JSON envelope joins its message and hint without introducing a hint field (#1734).
const PORT_BUSY: &str = "Remote's port 53253 is in use: stop what is using it to keep this browser paired, or run tmt remote serve --port <n> and pair again";
/// What the stand-in for `tmt remote serve --json` does.
#[derive(Clone, Copy)]
enum Serve {
    /// Exits at once, like a missing extension or a held lock.
    Fail,
    /// Prints an error envelope on either stream, then exits without a descriptor.
    Error { stderr: bool },
    /// Prints its descriptor, then runs until SIGTERM.
    Hold,
    /// Prints its descriptor and more stderr than a pipe holds, then runs until SIGTERM.
    Diagnostics,
    /// Prints its descriptor, then dies on its own.
    Crash,
    /// Runs until SIGTERM without ever printing a descriptor.
    Silent,
    /// Like `Hold`, but its real work is a grandchild that outlives a leader exiting on SIGTERM,
    /// as a wrapper process in front of the door does.
    Wrapped,
}
impl Pilot {
    /// A core stand-in with a scripted Remote: `status` is its `remote status --json` answer
    /// (`None` fails, as an absent extension does); every other command is the fixture core.
    fn remote_core(&self, status: Option<&str>, serve: Serve) -> PathBuf {
        // A leading `!` is an error envelope: printed on stdout, exit 1, like Remote does.
        let status = status.map_or("exit 1".to_owned(), |s| match s.strip_prefix('!') {
            Some(envelope) => format!("printf '%s\\n' {}\nexit 1", quote(envelope)),
            None => format!("printf '%s\\n' {}\nexit 0", quote(s)),
        });
        // Only shell builtins and `/bin` tools: the `PATH` is the opener guard's, without `/usr/bin`.
        let hold = "trap ': > serve.term; exit 0' TERM\nwhile :; do sleep 0.1; done";
        let serve = match serve {
            Serve::Fail => "exit 2".to_owned(),
            Serve::Error { stderr } => {
                let envelope = json!({"error":{"code":"REMOTE_PORT_BUSY","message":PORT_BUSY}});
                format!(
                    "printf '%s\\n' {}{}\nexit 2",
                    quote(&envelope.to_string()),
                    if stderr { " >&2" } else { "" }
                )
            }
            Serve::Hold => format!("printf '%s\\n' {}\n{hold}", quote(READY)),
            Serve::Diagnostics => format!(
                "printf '%s\\n' {}\nprintf 'first diagnostic\\n' >&2\ni=0\nwhile [ \"$i\" -lt 2048 ]; do printf 'a continuing Remote diagnostic line\\n' >&2; i=$((i+1)); done\nprintf 'last diagnostic\\n' >&2\n{hold}",
                quote(READY)
            ),
            Serve::Crash => format!("printf '%s\\n' {}\nsleep 0.5\nexit 3", quote(READY)),
            Serve::Silent => hold.to_owned(),
            Serve::Wrapped => format!(
                "sleep 300 &\necho $! > serve.grandchild\nprintf '%s\\n' {}\ntrap 'exit 0' TERM\nwait",
                quote(READY)
            ),
        };
        fs::write(self.root.join("remote-status"), status).unwrap();
        fs::write(self.root.join("remote-serve"), serve).unwrap();
        core_fixture::link(&self.root, "core-remote", core_fixture::Program::Remote)
    }
    /// What the scripted Remote answers to `members machines`; absent means it gives no answer.
    fn paired_machines(&self, json: &str) {
        fs::write(self.root.join("machines.json"), json).unwrap();
    }
    fn serve_pid(&self) -> Option<Pid> {
        let text = fs::read_to_string(self.root.join("serve.pid")).ok()?;
        Some(Pid::from_raw(text.trim().parse().ok()?))
    }
}
/// A running `tmt-colab serve` whose output goes to files, so no pipe end leaks to other tests.
struct Serving {
    child: OwnedChild,
    out: PathBuf,
    err: PathBuf,
}
impl Serving {
    fn start(pilot: &Pilot, core: PathBuf, args: &[&str]) -> Self {
        let out = pilot.root.join("serve.out");
        let err = pilot.root.join("serve.err");
        let child = pilot
            .command()
            .env("TMT_EXECUTABLE", core)
            .args(["serve", "--foreground"])
            .args(args)
            .stdout(fs::File::create(&out).unwrap())
            .stderr(fs::File::create(&err).unwrap())
            .spawn_owned()
            .unwrap();
        Self { child, out, err }
    }
    fn wait_for(path: &PathBuf, needle: &str) -> String {
        let deadline = Instant::now() + Duration::from_secs(10);
        loop {
            let text = fs::read_to_string(path).unwrap_or_default();
            if text.contains(needle) {
                return text;
            }
            assert!(Instant::now() < deadline, "no {needle:?} in {text:?}");
            thread::sleep(Duration::from_millis(20));
        }
    }
    /// The first JSON line, once printed.
    fn ready(&self) -> Value {
        let text = Self::wait_for(&self.out, "\n");
        serde_json::from_str(text.lines().next().unwrap()).unwrap()
    }
    fn running(&mut self) -> bool {
        self.child.try_wait().unwrap().is_none()
    }
    /// Signals the foreground process and requires a clean, bounded exit.
    fn stop(&mut self, signal: Signal) {
        kill(Pid::from_raw(self.child.id() as i32), signal).unwrap();
        let deadline = Instant::now() + Duration::from_secs(10);
        loop {
            if let Some(status) = self.child.try_wait().unwrap() {
                assert!(status.success(), "{status:?}");
                return;
            }
            assert!(Instant::now() < deadline, "serve did not stop");
            thread::sleep(Duration::from_millis(20));
        }
    }
}
fn pid_file(pilot: &Pilot, name: &str) -> Pid {
    Pid::from_raw(
        fs::read_to_string(pilot.root.join(name))
            .unwrap()
            .trim()
            .parse()
            .unwrap(),
    )
}
/// Rows are padded to the longest key, which differs by platform (the `decoder` row is macOS-only):
/// compare words, not columns.
fn squashed(text: &str) -> String {
    text.lines()
        .map(|line| line.split_whitespace().collect::<Vec<_>>().join(" "))
        .collect::<Vec<_>>()
        .join("\n")
}
fn assert_gone(pid: Pid) {
    assert_eq!(kill(pid, None), Err(Errno::ESRCH), "process {pid} leaked");
}
#[test]
fn serve_attaches_to_a_running_door_and_says_what_to_do_next() {
    let pilot = Pilot::new(None);
    pilot.paired_machines(r#"{"memberId":"fixture-person","machines":[],"nextCursor":null}"#);
    let mut serving = Serving::start(&pilot, pilot.remote_core(Some(DOOR), Serve::Fail), &[]);
    let text = squashed(&Serving::wait_for(&serving.out, "create "));
    // Whole values in the existing LOCAL SPACE layout: state first, then the next steps.
    for wanted in [
        "LOCAL SPACE",
        "(ready)",
        "attached · http://127.0.0.1:53253",
        "no",
        "create tmt colab page create --title <title>",
        "pair for page access: tmt remote pair",
    ] {
        assert!(text.contains(wanted), "{wanted:?} missing in {text}");
    }
    // The link opens only once a browser is paired, so the pairing step comes before it.
    assert!(
        text.find("\npair ").unwrap() < text.find("\nopen ").unwrap(),
        "{text}"
    );
    serving.stop(Signal::SIGTERM);
    assert!(!pilot.root.join("serve.calls").exists());
}
#[test]
fn serve_starts_a_door_without_a_port_and_stops_it_with_ctrl_c() {
    let pilot = Pilot::new(None);
    let mut serving = Serving::start(
        &pilot,
        pilot.remote_core(Some(STOPPED), Serve::Hold),
        &["--json"],
    );
    let ready = serving.ready();
    assert_eq!(ready["door"], "started");
    assert_eq!(ready["url"], PAGE_LINK);
    // The decoder note lives in JSON only.
    assert!(ready["memoryLimit"].as_str().unwrap().contains("limit"));
    // Pairing could not be read: not claimed either way, and the step stays on offer.
    assert!(ready["paired"].is_null());
    assert_eq!(
        ready["next"],
        json!(["tmt remote pair", "tmt colab page create --title <title>"])
    );
    // Remote owns the port policy: Colab passes none and never retries.
    assert_eq!(
        fs::read_to_string(pilot.root.join("serve.calls")).unwrap(),
        "remote serve --json\n"
    );
    let door = pilot.serve_pid().unwrap();
    assert_eq!(kill(door, None), Ok(()));
    serving.stop(Signal::SIGINT);
    assert!(pilot.root.join("serve.term").exists());
    assert_gone(door);
}
#[test]
fn serve_without_remote_runs_local_only_and_names_the_install_step() {
    let pilot = Pilot::new(None);
    let mut serving = Serving::start(&pilot, pilot.remote_core(None, Serve::Fail), &["--json"]);
    let ready = serving.ready();
    assert_eq!(ready["door"], "unavailable");
    assert!(ready["url"].is_null() && ready["origin"].is_null() && ready["paired"].is_null());
    assert_eq!(
        ready["next"],
        json!(["tmt colab page create --title <title>"])
    );
    assert_eq!(
        ready["warning"],
        "Browser access needs the Remote extension: tmt extension install remote --yes"
    );
    assert!(serving.running());
    serving.stop(Signal::SIGTERM);
}
/// A selected release without a verified executable keeps the old service live.
#[test]
fn an_unverified_selected_release_keeps_the_old_service_with_manual_recovery() {
    let pilot = Pilot::new(None);
    let lib = pilot.root.join("lib/tmt-colab");
    for (id, version) in [("old", "0.0.0-running"), ("new", "9.9.9-installed")] {
        let dir = lib.join("releases").join(id);
        fs::create_dir_all(&dir).unwrap();
        fs::write(
            dir.join("receipt.json"),
            json!({"version": version}).to_string(),
        )
        .unwrap();
    }
    let exe = lib.join("releases/old/tmt-colab");
    tmt_test_support::write_executable(&exe, &fs::read(BINARY).unwrap(), 0o755).unwrap();
    let current = lib.join("current");
    std::os::unix::fs::symlink("releases/old", &current).unwrap();
    let base = pilot.command();
    let mut command = Command::new(&exe);
    command.current_dir(&pilot.root).env_clear();
    for (key, value) in base.get_envs() {
        if let Some(value) = value {
            command.env(key, value);
        }
    }
    let out = pilot.root.join("serve.out");
    let err = pilot.root.join("serve.err");
    let child = command
        .env("TMT_EXECUTABLE", pilot.remote_core(None, Serve::Fail))
        .args(["serve", "--foreground", "--no-open"])
        .stdout(fs::File::create(&out).unwrap())
        .stderr(fs::File::create(&err).unwrap())
        .spawn_owned()
        .unwrap();
    let mut serving = Serving { child, out, err };
    Serving::wait_for(&serving.out, "LOCAL SPACE");
    // The running release is the active one: nothing to say, and the serve does not wait for it.
    assert!(
        !fs::read_to_string(&serving.err)
            .unwrap()
            .contains("installed")
    );
    std::fs::remove_file(&current).unwrap();
    std::os::unix::fs::symlink("releases/new", &current).unwrap();
    let warning = Serving::wait_for(&serving.err, "then tmt colab serve --background");
    assert!(
        warning.contains("Colab 9.9.9-installed could not be verified;")
            && warning.contains("keeps running"),
        "{warning}"
    );
    assert_eq!(
        warning.matches("could not be verified").count(),
        1,
        "{warning}"
    );
    assert!(serving.running());
    assert!(exe.is_file());
    serving.stop(Signal::SIGTERM);
}
/// An installed running binary, with all environment inherited solely from the private world.
fn installed_service(pilot: &Pilot, core: PathBuf, json_output: bool) -> (Serving, PathBuf) {
    let lib = pilot.root.join("lib/tmt-colab");
    let old = lib.join("releases/old");
    fs::create_dir_all(&old).unwrap();
    fs::write(
        old.join("receipt.json"),
        json!({"version":env!("CARGO_PKG_VERSION")}).to_string(),
    )
    .unwrap();
    let exe = old.join("tmt-colab");
    tmt_test_support::write_executable(&exe, &fs::read(BINARY).unwrap(), 0o755).unwrap();
    std::os::unix::fs::symlink("releases/old", lib.join("current")).unwrap();
    let base = pilot.command();
    let mut command = Command::new(exe);
    command.current_dir(&pilot.root).env_clear();
    for (key, value) in base.get_envs() {
        if let Some(value) = value {
            command.env(key, value);
        }
    }
    let out = pilot.root.join("serve.out");
    let err = pilot.root.join("serve.err");
    command.args(["serve", "--foreground", "--no-open"]);
    if json_output {
        command.arg("--json");
    }
    let child = command
        .env("TMT_EXECUTABLE", core)
        .stdout(fs::File::create(&out).unwrap())
        .stderr(fs::File::create(&err).unwrap())
        .spawn_owned()
        .unwrap();
    let serving = Serving { child, out, err };
    if json_output {
        assert_eq!(serving.ready()["state"], "mounted");
    } else {
        Serving::wait_for(&serving.out, "LOCAL SPACE");
    }
    (serving, lib)
}

/// A receipt-bound replacement driver supplies the selected version's bounded preflight,
/// then either execs the real current binary or fails after the cutoff. Real Colab owns the
/// migrated store, page patch and socket; the driver only makes two versions reproducible.
/// `before_start` runs after the real serve/door close and before the new CLI opens its store.
fn select_replacement(pilot: &Pilot, lib: &std::path::Path, fail: bool, before_start: &str) {
    use sha2::{Digest, Sha256};
    let layout = tmt_colab::keyring::Layout::existing(&pilot.root.join("selected"))
        .unwrap()
        .unwrap();
    let key = tmt_colab::keyring::Keyring::read(&layout).unwrap();
    let prepared = json!({"state":"prepared","version":"9.9.9-installed","spaceId":key.space_id,
        "schema":tmt_colab::store::SCHEMA_VERSION});
    let program = format!(
        "#!/bin/sh\nif [ \"$2\" = '--upgrade-check' ]; then printf '%s\\n' {}; exit 0; fi\necho $$ > replacement.pid\n{before_start}\n{}\n",
        quote(&prepared.to_string()),
        if fail {
            format!(
                "exec {} \"$@\" --app-dir {}",
                quote(BINARY),
                quote(pilot.root.join("missing-app").to_str().unwrap())
            )
        } else {
            format!("exec {} \"$@\"", quote(BINARY))
        }
    );
    let new = lib.join("releases/new");
    fs::create_dir_all(&new).unwrap();
    let exe = new.join("tmt-colab");
    tmt_test_support::write_executable(&exe, program.as_bytes(), 0o755).unwrap();
    let digest: String = Sha256::digest(program.as_bytes())
        .iter()
        .map(|byte| format!("{byte:02x}"))
        .collect();
    fs::write(
        new.join("receipt.json"),
        json!({"version":"9.9.9-installed","file_sha256":{"tmt-colab":digest}}).to_string(),
    )
    .unwrap();
    // A real door becomes stopped when its owned process exits. The stand-in follows that
    // same discovery boundary, so normal replacement starts a new owned door, not a ghost.
    fs::write(pilot.root.join("remote-status"), format!(
        "if [ ! -f serve.pid ] || kill -0 $(/bin/cat serve.pid) 2>/dev/null; then printf '%s\\n' {}; else printf '%s\\n' {}; fi\nexit 0",
        quote(DOOR), quote(STOPPED))).unwrap();
    fs::remove_file(lib.join("current")).unwrap();
    std::os::unix::fs::symlink("releases/new", lib.join("current")).unwrap();
}

#[test]
fn release_preflight_reads_an_older_store_without_migration_and_refuses_a_future_store() {
    let pilot = Pilot::new(None);
    // Native workspace CI does not build or embed the browser app. This fixture
    // supplies its own admitted inventory rather than relying on checkout output.
    let app = pilot.root.join("app");
    fs::create_dir_all(app.join("assets")).unwrap();
    for name in ["index.html", "renderer.html", "reader.html"] {
        fs::write(app.join(name), b"<html></html>").unwrap();
    }
    fs::write(app.join("assets/app.js"), b"// fixture").unwrap();
    fs::write(app.join("assets/app.css"), b"body {}").unwrap();
    let args = [
        "serve",
        "--upgrade-check",
        "--json",
        "--no-open",
        "--app-dir",
        app.to_str().unwrap(),
    ];
    seed_page(&pilot);
    let db = pilot.root.join("selected/colab/space.db");
    let connection = rusqlite::Connection::open(&db).unwrap();
    connection
        .execute_batch(
            "DROP TABLE edit_decisions; DROP TABLE cloud_page_rows; DROP TABLE link_publications; DROP TABLE link_admissions; DROP TABLE cloud_publications; DROP TABLE attachment_unreferenced; DROP TABLE page_auto_cleaned; DROP TABLE project_pin_choice; DROP TABLE project_pins; DROP TABLE page_pins; DROP TABLE page_titles; DROP TABLE page_projects; DROP TABLE projects; ALTER TABLE pages DROP COLUMN last_activity_at_ms; ALTER TABLE checkpoints DROP COLUMN signer; DROP TABLE recovery_operations; ALTER TABLE pages DROP COLUMN history_reclaimed_at_ms; DROP TABLE IF EXISTS page_deletions; DROP TABLE IF EXISTS answer_forms; DROP TABLE IF EXISTS work_title_exclusions; DROP TABLE IF EXISTS work_observed; DROP TABLE IF EXISTS work_status_cache; DROP TABLE IF EXISTS work_release_checks; DROP TABLE IF EXISTS work_release_facts; DROP TABLE IF EXISTS work_numbers; DROP TABLE IF EXISTS work_counters; DROP TABLE IF EXISTS project_meta; PRAGMA user_version=6",
        )
        .unwrap();
    drop(connection);
    let before = fs::read(&db).unwrap();
    let prepared = pilot.call(&args);
    assert_eq!(prepared["state"], "prepared");
    assert_eq!(prepared["version"], env!("CARGO_PKG_VERSION"));
    assert_eq!(prepared["schema"], tmt_colab::store::SCHEMA_VERSION);
    assert_eq!(prepared.as_object().unwrap().len(), 4);
    assert_eq!(fs::read(&db).unwrap(), before);
    assert!(!pilot.root.join("selected/colab/door.sock").exists());
    let connection = rusqlite::Connection::open(&db).unwrap();
    connection.pragma_update(None, "user_version", 99).unwrap();
    drop(connection);
    let before = fs::read(&db).unwrap();
    failure(&pilot, &args, "COLAB_STORE_NEWER");
    assert_eq!(fs::read(&db).unwrap(), before);
    assert!(!pilot.root.join("selected/colab/door.sock").exists());
}

fn replacement_ready(serving: &Serving) -> Value {
    let deadline = Instant::now() + Duration::from_secs(10);
    loop {
        let text = fs::read_to_string(&serving.out).unwrap();
        let ready: Vec<Value> = text
            .lines()
            .filter_map(|line| serde_json::from_str::<Value>(line).ok())
            .filter(|value| value["state"] == "mounted")
            .collect();
        if ready.len() == 2 {
            return ready[1].clone();
        }
        assert!(
            Instant::now() < deadline,
            "replacement readiness missing in {text}"
        );
        thread::sleep(Duration::from_millis(20));
    }
}

#[test]
fn a_release_replacement_leaves_an_attached_door_untouched() {
    let pilot = Pilot::new(None);
    let core = pilot.remote_core(Some(DOOR), Serve::Fail);
    let (mut serving, lib) = installed_service(&pilot, core, true);
    let first = serving.ready();
    assert_eq!(first["door"], "attached");
    select_replacement(&pilot, &lib, false, "");
    let ready = replacement_ready(&serving);
    assert_eq!(ready["url"], first["url"]);
    assert_eq!(ready["door"], "attached");
    assert!(!pilot.root.join("serve.calls").exists());
    assert!(!pilot.root.join("serve.term").exists());
    serving.stop(Signal::SIGTERM);
    assert!(!pilot.root.join("serve.term").exists());
}

#[test]
fn a_release_replacement_keeps_human_foreground_output_instead_of_printing_json() {
    let pilot = Pilot::new(None);
    let core = pilot.remote_core(Some(DOOR), Serve::Fail);
    let (mut serving, lib) = installed_service(&pilot, core, false);
    select_replacement(&pilot, &lib, false, "");
    let deadline = Instant::now() + Duration::from_secs(10);
    let output = loop {
        let output = fs::read_to_string(&serving.out).unwrap();
        // The success line is written before the LOCAL SPACE detail (serve.rs), so wait for both.
        if output.matches("Colab is running in this terminal").count() == 2
            && output.matches("LOCAL SPACE").count() == 2
        {
            break output;
        }
        assert!(
            Instant::now() < deadline,
            "human replacement readiness missing in {output}"
        );
        thread::sleep(Duration::from_millis(20));
    };
    assert_eq!(output.matches("LOCAL SPACE").count(), 2);
    assert!(!output.contains("\"profile\""), "{output}");
    serving.stop(Signal::SIGTERM);
}

#[test]
fn one_stop_during_release_handoff_stops_the_replacement_and_its_door() {
    let pilot = Pilot::new(None);
    seed_page(&pilot);
    let core = pilot.remote_core(Some(STOPPED), Serve::Hold);
    let gate = pilot.root.join("replacement.go");
    use nix::sys::stat::Mode;
    nix::unistd::mkfifo(&gate, Mode::S_IRUSR | Mode::S_IWUSR).unwrap();
    // Open before exec so the gate can be released even if the shell has
    // just written its PID and has not opened the FIFO for reading yet.
    let mut release = fs::OpenOptions::new()
        .read(true)
        .write(true)
        .open(&gate)
        .unwrap();
    let (mut serving, lib) = installed_service(&pilot, core, true);
    select_replacement(&pilot, &lib, false, "read go < replacement.go || exit 1");
    Serving::wait_for(&pilot.root.join("replacement.pid"), "\n");
    let layout = tmt_colab::keyring::Layout::existing(&pilot.root.join("selected"))
        .unwrap()
        .unwrap();
    assert!(layout.running().unwrap(), "the old flock survives exec");
    assert!(!pilot.socket().exists());
    // At this gate there is no listener to receive a request. A deadline reached in
    // this exact state must never produce a successful stopped answer.
    let fault = tmt_colab::control::request_stop(&layout, Instant::now()).unwrap_err();
    assert_eq!(
        fault
            .downcast_ref::<tmt_colab::control::StopFault>()
            .unwrap()
            .code(),
        "COLAB_UNAVAILABLE"
    );
    let child = pilot
        .command()
        .args(["stop", "--json"])
        .stdout(Stdio::piped())
        .spawn()
        .unwrap();
    release.write_all(b"go\n").unwrap();
    let output = child.wait_with_output().unwrap();
    assert!(output.status.success(), "{output:?}");
    let answer: Value = serde_json::from_slice(&output.stdout).unwrap();
    assert_eq!(answer, json!({"state":"stopped","door":"started"}));
    serving.exits();
    assert_gone(pid_file(&pilot, "serve.pid"));
    assert!(!pilot.socket().exists());
    assert!(!layout.running().unwrap());
}

#[test]
fn replacement_serve_lock_releases_while_its_remote_child_is_alive() {
    let pilot = Pilot::new(None);
    let core = pilot.remote_core(Some(STOPPED), Serve::Hold);
    let (mut serving, lib) = installed_service(&pilot, core, true);
    assert_eq!(serving.ready()["door"], "started");
    let first_door = pilot.serve_pid().unwrap();
    select_replacement(&pilot, &lib, false, "");
    assert_eq!(replacement_ready(&serving)["door"], "started");
    let door = pilot.serve_pid().unwrap();
    assert_ne!(door, first_door);
    let layout = tmt_colab::keyring::Layout::existing(&pilot.root.join("selected"))
        .unwrap()
        .unwrap();
    assert!(layout.running().unwrap());
    // Bypass orderly shutdown: only the kernel can release this process's flock.
    kill(Pid::from_raw(serving.child.id() as i32), Signal::SIGKILL).unwrap();
    assert!(
        !serving
            .child
            .wait_until(Instant::now() + Duration::from_secs(10))
            .unwrap()
            .success()
    );
    let _acquired = layout.serve_lock().unwrap();
    assert_eq!(kill(door, None), Ok(()));
    // Pilot owns and cleans up the surviving private Remote process.
}

#[test]
fn stop_reports_replacement_if_the_locked_listener_never_returns() {
    let pilot = Pilot::new(None);
    let layout = tmt_colab::keyring::Layout::open(&pilot.root.join("selected")).unwrap();
    let _lock = layout.serve_lock().unwrap();
    let deadline = Instant::now() + Duration::from_millis(2);
    let error = tmt_colab::control::request_stop(&layout, deadline).unwrap_err();
    let fault = error
        .downcast_ref::<tmt_colab::control::StopFault>()
        .unwrap();
    assert_eq!(fault.code(), "COLAB_UNAVAILABLE");
    assert!(fault.to_string().contains("replacement is in progress"));
}

#[test]
fn a_release_replacement_migrates_for_the_new_cli_and_restarts_its_owned_door() {
    let pilot = Pilot::new(None);
    seed_page(&pilot);
    let core = pilot.remote_core(Some(STOPPED), Serve::Hold);
    let (mut serving, lib) = installed_service(&pilot, core, true);
    let door = pilot.serve_pid().unwrap();
    let first = serving.ready();
    let db = pilot.root.join("selected/colab/space.db");
    // The driver runs only after serve closes its store and owned door. Hold it before the new
    // CLI opens the database, so this artificial downgrade has exclusive ownership.
    use std::os::unix::fs::OpenOptionsExt;
    let gate = pilot.root.join("replacement.go");
    nix::unistd::mkfifo(
        &gate,
        nix::sys::stat::Mode::S_IRUSR | nix::sys::stat::Mode::S_IWUSR,
    )
    .unwrap();
    // Keep a nonblocking reader so releasing the gate cannot hang if the driver exits early.
    let _gate_reader = fs::OpenOptions::new()
        .read(true)
        .custom_flags(nix::fcntl::OFlag::O_NONBLOCK.bits())
        .open(&gate)
        .unwrap();
    select_replacement(
        &pilot,
        &lib,
        false,
        "read proceed < replacement.go || exit 1",
    );
    Serving::wait_for(&pilot.root.join("replacement.pid"), "\n");
    let new = pid_file(&pilot, "replacement.pid");
    assert_eq!(new.as_raw() as u32, serving.child.id());
    assert_gone(door);
    let connection = rusqlite::Connection::open(&db).unwrap();
    connection
        .execute_batch(
            "DROP TABLE edit_decisions; DROP TABLE cloud_page_rows; DROP TABLE link_publications; DROP TABLE link_admissions; DROP TABLE cloud_publications; DROP TABLE attachment_unreferenced; DROP TABLE page_auto_cleaned; DROP TABLE project_pin_choice; DROP TABLE project_pins; DROP TABLE page_pins; DROP TABLE page_titles; DROP TABLE page_projects; DROP TABLE projects; ALTER TABLE pages DROP COLUMN last_activity_at_ms; ALTER TABLE checkpoints DROP COLUMN signer; DROP TABLE recovery_operations; ALTER TABLE pages DROP COLUMN history_reclaimed_at_ms; DROP TABLE IF EXISTS page_deletions; DROP TABLE IF EXISTS answer_forms; DROP TABLE IF EXISTS work_title_exclusions; DROP TABLE IF EXISTS work_observed; DROP TABLE IF EXISTS work_status_cache; DROP TABLE IF EXISTS work_release_checks; DROP TABLE IF EXISTS work_release_facts; DROP TABLE IF EXISTS work_numbers; DROP TABLE IF EXISTS work_counters; DROP TABLE IF EXISTS project_meta; PRAGMA user_version=6",
        )
        .unwrap();
    assert_eq!(
        connection
            .query_row("PRAGMA quick_check", [], |row| row.get::<_, String>(0))
            .unwrap(),
        "ok"
    );
    drop(connection);
    failure(
        &pilot,
        &["page", "read", PAGE, "--json"],
        "COLAB_STORE_OUTDATED",
    );
    // A new CLI's delete against a store an older Colab still holds is refused before anything is
    // sent, so no serve ever sees its `actor` field; the page survives the upgrade (#6739).
    failure(
        &pilot,
        &["delete", PAGE, "--yes", "--json"],
        "COLAB_STORE_OUTDATED",
    );
    fs::OpenOptions::new()
        .write(true)
        .custom_flags(nix::fcntl::OFlag::O_NONBLOCK.bits())
        .open(&gate)
        .unwrap()
        .write_all(b"proceed\n")
        .unwrap();
    let ready = replacement_ready(&serving);
    assert_eq!(ready["url"], first["url"]);
    assert_eq!(ready["door"], "started");
    let next_door = pilot.serve_pid().unwrap();
    assert_ne!(next_door, door);
    // Mounted readiness follows Store::open, so migration must already be complete.
    let connection = rusqlite::Connection::open(&db).unwrap();
    let version: u32 = connection
        .pragma_query_value(None, "user_version", |row| row.get(0))
        .unwrap();
    assert_eq!(version, tmt_colab::store::SCHEMA_VERSION);
    drop(connection);
    let source = pilot.root.join("upgraded.html");
    fs::write(&source, "<p>Written after the Colab upgrade</p>").unwrap();
    let written = pilot.patch_call(PAGE, &["--file", source.to_str().unwrap(), "--json"]);
    assert_eq!(written["pageId"], PAGE);
    assert_eq!(
        pilot.call(&["page", "read", PAGE, "--json"])["source"],
        "<p>Written after the Colab upgrade</p>"
    );
    assert_eq!(kill(next_door, None), Ok(()));
    assert_eq!(
        fs::read_to_string(pilot.root.join("serve.calls")).unwrap(),
        "remote serve --json\nremote serve --json\n"
    );
    assert!(serving.running());
    serving.stop(Signal::SIGTERM);
    assert_gone(new);
    assert_gone(next_door);
}

#[test]
fn a_post_cutoff_release_failure_names_the_release_and_manual_recovery_without_rollback() {
    let pilot = Pilot::new(None);
    let core = pilot.remote_core(Some(STOPPED), Serve::Hold);
    let (mut serving, lib) = installed_service(&pilot, core, true);
    let door = pilot.serve_pid().unwrap();
    select_replacement(&pilot, &lib, true, "");
    Serving::wait_for(&serving.out, "COLAB_RELEASE_REPLACEMENT");
    let deadline = Instant::now() + Duration::from_secs(10);
    let status = loop {
        if let Some(status) = serving.child.try_wait().unwrap() {
            break status;
        }
        assert!(Instant::now() < deadline, "failed replacement did not exit");
        thread::sleep(Duration::from_millis(20));
    };
    assert!(!status.success());
    let record: Value = serde_json::from_slice(
        &fs::read(pilot.root.join("selected/colab/serve-error.json")).unwrap(),
    )
    .unwrap();
    assert_eq!(record["phase"], "replacement");
    assert_eq!(record["code"], "COLAB_RELEASE_REPLACEMENT");
    let message = record["message"].as_str().unwrap();
    assert!(
        message.contains(env!("CARGO_PKG_VERSION"))
            && message.contains("previous service stopped")
            && message.contains("then tmt colab serve --background."),
        "{message}"
    );
    assert_gone(pid_file(&pilot, "replacement.pid"));
    assert_gone(door);
}

#[test]
fn serve_with_a_door_that_will_not_start_keeps_the_local_space_without_the_install_line() {
    let pilot = Pilot::new(None);
    let mut serving = Serving::start(&pilot, pilot.remote_core(Some(STOPPED), Serve::Fail), &[]);
    // The warning and its hint are written separately: wait for the last of them.
    let warning = Serving::wait_for(&serving.err, "tmt remote serve shows why");
    assert!(warning.contains("did not start"), "{warning}");
    assert!(
        warning.starts_with("warning:") || warning.contains("warning:"),
        "{warning}"
    );
    assert!(!warning.contains("extension install"), "{warning}");
    assert!(warning.contains("tmt remote serve shows why"), "{warning}");
    let text = Serving::wait_for(&serving.out, "local only");
    assert!(
        text.contains("unavailable") && !text.contains("pair"),
        "{text}"
    );
    serving.stop(Signal::SIGTERM);
}
#[test]
fn serve_preserves_remote_start_errors_on_either_stream_in_human_and_json_output() {
    for stderr in [false, true] {
        for json_output in [false, true] {
            let pilot = Pilot::new(None);
            let mut serving = Serving::start(
                &pilot,
                pilot.remote_core(Some(STOPPED), Serve::Error { stderr }),
                if json_output { &["--json"] } else { &[] },
            );
            if json_output {
                let ready = serving.ready();
                assert_eq!(ready["door"], "unavailable");
                assert_eq!(ready["warning"], PORT_BUSY);
                assert!(ready["url"].is_null() && ready["origin"].is_null());
                assert_eq!(
                    ready["next"],
                    json!(["tmt colab page create --title <title>"])
                );
                assert_eq!(fs::read_to_string(&serving.err).unwrap(), "");
            } else {
                let warning = Serving::wait_for(&serving.err, "--port <n> and pair again");
                assert_eq!(warning, format!("warning: {PORT_BUSY}\n"));
                let text = Serving::wait_for(&serving.out, "local only");
                assert!(
                    text.contains("unavailable") && !text.contains("pair"),
                    "{text}"
                );
            }
            assert!(serving.running());
            assert_gone(pilot.serve_pid().unwrap());
            assert_eq!(
                fs::read_to_string(pilot.root.join("serve.calls")).unwrap(),
                "remote serve --json\n"
            );
            serving.stop(Signal::SIGTERM);
        }
    }
}
#[test]
fn a_started_door_keeps_streaming_stderr_without_blocking_or_losing_diagnostics() {
    for json_output in [false, true] {
        let pilot = Pilot::new(None);
        pilot.opener(1);
        let mut serving = Serving::start(
            &pilot,
            pilot.remote_core(Some(STOPPED), Serve::Diagnostics),
            if json_output {
                &["--json", "--open"]
            } else {
                &["--open"]
            },
        );
        if json_output {
            assert_eq!(serving.ready()["door"], "started");
        } else {
            // The failed stub opener makes Colab warn while the door still runs. Forwarding
            // diagnostics must not hold stderr's lock while waiting for more child output.
            Serving::wait_for(&serving.out, "started");
            Serving::wait_for(&serving.err, "warning:");
        }
        let diagnostics = Serving::wait_for(&serving.err, "last diagnostic");
        assert!(diagnostics.contains("first diagnostic\n"), "{diagnostics}");
        assert!(diagnostics.len() > 64 * 1024);
        assert!(serving.running());
        serving.stop(Signal::SIGTERM);
        assert_gone(pilot.serve_pid().unwrap());
    }
}
#[test]
fn a_door_that_dies_is_reported_and_the_local_space_keeps_running() {
    let pilot = Pilot::new(None);
    let mut serving = Serving::start(
        &pilot,
        pilot.remote_core(Some(STOPPED), Serve::Crash),
        &["--json"],
    );
    assert_eq!(serving.ready()["door"], "started");
    let warning = Serving::wait_for(&serving.err, "exited with status 3");
    assert!(warning.contains("keeps running"), "{warning}");
    assert!(serving.running());
    serving.stop(Signal::SIGTERM);
    assert_gone(pilot.serve_pid().unwrap());
}
#[test]
fn ctrl_c_while_a_door_is_still_starting_stops_it_and_leaves_nothing_behind() {
    let pilot = Pilot::new(None);
    let mut serving = Serving::start(
        &pilot,
        pilot.remote_core(Some(STOPPED), Serve::Silent),
        &["--json"],
    );
    let deadline = Instant::now() + Duration::from_secs(10);
    while pilot.serve_pid().is_none() {
        assert!(Instant::now() < deadline, "door never started");
        thread::sleep(Duration::from_millis(20));
    }
    let door = pilot.serve_pid().unwrap();
    serving.stop(Signal::SIGINT);
    assert_gone(door);
}
#[test]
fn stopping_serve_stops_everything_a_wrapped_door_left_behind() {
    let pilot = Pilot::new(None);
    let mut serving = Serving::start(
        &pilot,
        pilot.remote_core(Some(STOPPED), Serve::Wrapped),
        &["--json"],
    );
    assert_eq!(serving.ready()["door"], "started");
    let grandchild = pid_file(&pilot, "serve.grandchild");
    assert_eq!(kill(grandchild, None), Ok(()));
    serving.stop(Signal::SIGTERM);
    assert_gone(pid_file(&pilot, "serve.pid"));
    assert_gone(grandchild);
}
#[test]
fn serve_reports_unpaired_when_all_machines_are_revoked() {
    let pilot = Pilot::new(None);
    pilot.paired_machines(r#"{"memberId":"fixture-person","machines":[{"clientId":"old-browser","revoked":true}],"nextCursor":null}"#);
    let mut serving = Serving::start(
        &pilot,
        pilot.remote_core(Some(DOOR), Serve::Fail),
        &["--json"],
    );
    let ready = serving.ready();
    assert_eq!(ready["paired"], false);
    assert_eq!(ready["devices"], 0);
    assert!(
        ready["next"]
            .as_array()
            .unwrap()
            .contains(&json!("tmt remote pair"))
    );
    serving.stop(Signal::SIGTERM);
}
#[test]
fn a_paired_space_with_a_page_prints_its_link_and_no_pairing_step() {
    let pilot = Pilot::new(None);
    pilot.paired_machines(r#"{"memberId":"fixture-person","machines":[{"clientId":"revoked-browser","revoked":true},{"clientId":"laptop","revoked":false}],"nextCursor":null}"#);
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "First",
        "--layout",
        "column",
        "--json",
    ]);
    let page = created["pageId"].as_str().unwrap();
    let mut serving = Serving::start(
        &pilot,
        pilot.remote_core(Some(DOOR), Serve::Fail),
        &["--json"],
    );
    let ready = serving.ready();
    assert_eq!(ready["door"], "attached");
    assert_eq!(ready["origin"], "http://127.0.0.1:53253");
    assert_eq!(ready["paired"], true);
    assert_eq!(ready["devices"], 1);
    assert_eq!(ready["pages"], 1);
    assert_eq!(
        ready["page"],
        format!("http://127.0.0.1:53253/colab/p/{}", &page[..8])
    );
    assert_eq!(ready["next"], json!([]));
    assert!(ready["warning"].is_null());
    serving.stop(Signal::SIGTERM);
    // The human form drops the pairing row too.
    let mut serving = Serving::start(&pilot, pilot.remote_core(Some(DOOR), Serve::Fail), &[]);
    let text = Serving::wait_for(&serving.out, "yes (1 device)");
    assert!(!text.contains("pair this browser"), "{text}");
    assert!(text.contains(&format!("/colab/p/{}", &page[..8])), "{text}");
    serving.stop(Signal::SIGTERM);
}
impl Pilot {
    /// `tmt colab stop`, returning its parsed `--json` answer.
    fn stop_json(&self) -> Value {
        let out = self.command().args(["stop", "--json"]).output().unwrap();
        assert!(out.status.success(), "{out:?}");
        serde_json::from_slice(&out.stdout).unwrap()
    }
    fn socket(&self) -> PathBuf {
        self.root.join("selected/colab/door.sock")
    }
}
impl Serving {
    /// The serving process exits cleanly by itself, without any signal from the test.
    fn exits(&mut self) {
        let deadline = Instant::now() + Duration::from_secs(15);
        loop {
            if let Some(status) = self.child.try_wait().unwrap() {
                assert!(status.success(), "{status:?}");
                return;
            }
            assert!(Instant::now() < deadline, "serve did not stop");
            thread::sleep(Duration::from_millis(20));
        }
    }
}
#[test]
fn stop_reports_recorded_cleanup_uncertainty_instead_of_claiming_the_door_stopped() {
    let pilot = Pilot::new(None);
    let mut serving = Serving::start(
        &pilot,
        pilot.remote_core(Some(DOOR), Serve::Fail),
        &["--json"],
    );
    assert_eq!(serving.ready()["door"], "attached");
    // Model the private failure report written before this serve releases its lock.
    fs::write(pilot.root.join("selected/colab/serve-error.json"),
        br#"{"version":1,"phase":"cleanup","code":"COLAB_OUTCOME_UNKNOWN","message":"worker join timed out"}"#).unwrap();
    let output = pilot.command().args(["stop", "--json"]).output().unwrap();
    assert!(!output.status.success(), "{output:?}");
    let result: Value = serde_json::from_slice(&output.stdout).unwrap();
    assert_eq!(result["error"]["code"], "COLAB_OUTCOME_UNKNOWN");
    let message = result["error"]["message"].as_str().unwrap();
    assert!(
        message.contains("cleanup") && message.contains("worker join timed out"),
        "{message}"
    );
    assert!(message.contains("tmt remote status --json"), "{message}");
    serving.exits();
    let repeat = pilot.command().args(["stop", "--json"]).output().unwrap();
    assert!(!repeat.status.success());
    let repeat: Value = serde_json::from_slice(&repeat.stdout).unwrap();
    assert_eq!(repeat["error"]["code"], "COLAB_OUTCOME_UNKNOWN");

    // A successful new start clears the stale failure. Absence models an older serve.
    let mut legacy = Serving::start(
        &pilot,
        pilot.remote_core(Some(DOOR), Serve::Fail),
        &["--json"],
    );
    assert_eq!(legacy.ready()["door"], "attached");
    fs::remove_file(pilot.root.join("selected/colab/serve-error.json")).unwrap();
    assert_eq!(
        pilot.stop_json(),
        json!({"state":"stopped","door":"attached"})
    );
    legacy.exits();
}

#[test]
fn stop_ends_serve_and_the_door_it_started_and_is_idempotent() {
    let pilot = Pilot::new(None);
    let mut serving = Serving::start(
        &pilot,
        pilot.remote_core(Some(STOPPED), Serve::Wrapped),
        &["--json"],
    );
    assert_eq!(serving.ready()["door"], "started");
    let door = pid_file(&pilot, "serve.pid");
    let grandchild = pid_file(&pilot, "serve.grandchild");
    assert_eq!(
        pilot.stop_json(),
        json!({"state":"stopped","door":"started"})
    );
    // `stop` returns only once the serving process released its lock, so these are final.
    serving.exits();
    assert_gone(door);
    assert_gone(grandchild);
    assert!(!pilot.socket().exists());
    // Pairings and data are untouched; a second stop has nothing to do and still succeeds.
    assert!(pilot.root.join("selected/colab/space.db").exists());
    assert_eq!(
        pilot.stop_json(),
        json!({"state":"not-running","door":null})
    );
}
#[test]
fn stop_leaves_an_attached_door_running_and_says_so() {
    let pilot = Pilot::new(None);
    let mut serving = Serving::start(&pilot, pilot.remote_core(Some(DOOR), Serve::Fail), &[]);
    Serving::wait_for(&serving.out, "attached");
    let out = pilot.command().arg("stop").output().unwrap();
    assert!(out.status.success(), "{out:?}");
    let text = String::from_utf8(out.stdout).unwrap();
    assert!(text.contains("Colab stopped"), "{text}");
    assert!(
        text.contains("Remote is still running; stop it with tmt remote stop"),
        "{text}"
    );
    assert!(
        text.lines().count() <= 2 && !text.contains('\u{2014}'),
        "{text}"
    );
    serving.exits();
    assert!(!pilot.root.join("serve.calls").exists());
}
#[test]
fn stop_with_nothing_running_is_a_clear_success_even_before_any_state() {
    let pilot = Pilot::new(None);
    let out = pilot.command().arg("stop").output().unwrap();
    assert!(out.status.success(), "{out:?}");
    assert!(String::from_utf8_lossy(&out.stdout).contains("Colab is not running"));
    assert_eq!(
        pilot.stop_json(),
        json!({"state":"not-running","door":null})
    );
    assert!(!pilot.root.join("selected/colab").exists());
}
#[test]
fn a_forwarded_browser_request_cannot_stop_serve() {
    let pilot = Pilot::new(None);
    let mut serving = Serving::start(
        &pilot,
        pilot.remote_core(Some(DOOR), Serve::Fail),
        &["--json"],
    );
    serving.ready();
    let post = |method: &str, extra: &str| {
        let mut socket = UnixStream::connect(pilot.socket()).unwrap();
        write!(
            socket,
            "{method} /.tmt/colab/local/stop HTTP/1.1\r\nHost: localhost\r\n{extra}Content-Length: 0\r\n\r\n"
        )
        .unwrap();
        let mut reply = String::new();
        socket.read_to_string(&mut reply).unwrap();
        reply
    };
    // The same request a browser path would carry once Remote forwarded a device context.
    let forwarded = post(
        "POST",
        "tmt-device-context: {\"owner\":true,\"deviceId\":\"d\",\"deviceName\":\"n\"}\r\n",
    );
    assert!(forwarded.starts_with("HTTP/1.1 403"), "{forwarded}");
    assert!(post("GET", "").starts_with("HTTP/1.1 400"));
    assert!(serving.running());
    serving.stop(Signal::SIGTERM);
}
#[test]
fn without_a_door_the_page_text_gives_the_reason_and_never_a_manual_remote_command() {
    for (core, reason) in [
        (None, "Browser access needs the Remote extension"),
        (Some(STOPPED), "browser access unavailable: see warning"),
    ] {
        let pilot = Pilot::new(None);
        pilot.call(&[
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "First",
            "--layout",
            "column",
            "--json",
        ]);
        let mut serving = Serving::start(&pilot, pilot.remote_core(core, Serve::Fail), &[]);
        let text = Serving::wait_for(&serving.out, "open");
        let open = text
            .lines()
            .find(|l| l.trim_start().starts_with("open"))
            .unwrap();
        assert!(open.contains("/p/") && open.contains(reason), "{open}");
        assert!(!text.contains("tmt remote serve"), "{text}");
        serving.stop(Signal::SIGTERM);
    }
}

#[test]
fn cli_publisher_label_uses_fixed_public_command_and_unknown_writes_clear_it() {
    let pilot = Pilot::new(None);
    let publisher = pilot.root.join("publisher");
    fs::write(
        &publisher,
        json!({"identity":{"name":"publishing-agent","id":"50000000-0000-1000-8000-000000000001"}})
            .to_string(),
    )
    .unwrap();
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Published",
        "--layout",
        "column",
        "--json",
    ]);
    let page = created["pageId"].as_str().unwrap();
    assert_eq!(
        pilot.call(&["page", "read", page, "--json"])["publisherAgent"],
        "publishing-agent"
    );
    let file = pilot.root.join("page.html");
    fs::write(&file, "<p>New content</p>").unwrap();
    for reply in [
        Some(json!({"identity":{"name":"next-agent"}})),
        None,
        Some(json!({"error":{"code":"IDENTITY_REQUIRED"}})),
        Some(json!({"identity":{"name":"é".repeat(65)}})),
    ] {
        let expected = reply
            .as_ref()
            .and_then(|value| value["identity"]["name"].as_str())
            .filter(|value| tmt_colab::decoder::valid_publisher_agent(value))
            .map(str::to_owned);
        if let Some(value) = reply {
            fs::write(&publisher, value.to_string()).unwrap();
        } else {
            fs::remove_file(&publisher).unwrap();
        }
        pilot.patch_call(page, &["--file", file.to_str().unwrap(), "--json"]);
        let read = pilot.call(&["page", "read", page, "--json"]);
        assert_eq!(read["source"], "<p>New content</p>");
        assert_eq!(
            read.get("publisherAgent").and_then(Value::as_str),
            expected.as_deref()
        );
    }
    let calls = fs::read_to_string(pilot.root.join("publisher-calls")).unwrap();
    assert_eq!(
        calls.lines().collect::<Vec<_>>(),
        vec!["identity show --json"; 5]
    );
}

#[test]
fn an_agent_patch_labels_its_publication_with_the_caller_it_already_observed() {
    // #5882: the automatic lock's acquisition and its release check each observe the caller
    // (a lost observation keeps the lock); the display-only publisher label reuses the last one
    // instead of a third Core lookup.
    let pilot = Pilot::new(None);
    fs::write(
        pilot.root.join("publisher"),
        json!({"identity":{"name":"patching-agent","id":"50000000-0000-1000-8000-000000000001"}})
            .to_string(),
    )
    .unwrap();
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Once",
        "--layout",
        "column",
        "--json",
    ]);
    let page = created["pageId"].as_str().unwrap();
    let file = pilot.root.join("page.html");
    fs::write(&file, "<p>Patched by an agent</p>").unwrap();
    let calls = || {
        fs::read_to_string(pilot.root.join("publisher-calls"))
            .unwrap()
            .lines()
            .filter(|line| *line == "identity show --json")
            .count()
    };
    let before = calls();
    let output = pilot
        .command()
        .env("TMT_AGENT", "1")
        .args(pilot.patch_args(page, &["--file", file.to_str().unwrap(), "--json"]))
        .output()
        .unwrap();
    assert!(output.status.success(), "{output:?}");
    assert_eq!(calls() - before, 2);
    let read = pilot.call(&["page", "read", page, "--json"]);
    assert_eq!(read["source"], "<p>Patched by an agent</p>");
    assert_eq!(read["publisherAgent"], "patching-agent");
}

#[test]
fn serve_opens_the_space_home_only_when_told_or_allowed_and_says_so() {
    let pilot = Pilot::new(None);
    pilot.opener(0);
    let home = PAGE_LINK;
    // No terminal under test: without a flag nothing opens and the link is just printed.
    let mut serving = Serving::start(&pilot, pilot.remote_core(Some(DOOR), Serve::Fail), &[]);
    let text = Serving::wait_for(&serving.out, "create");
    assert!(squashed(&text).contains(&format!("open {home}")), "{text}");
    assert!(pilot.opened().is_empty());
    serving.stop(Signal::SIGTERM);
    // `--no-open` and `--json` always skip, even with the setting on and `--open` absent.
    let mut serving = Serving::start(
        &pilot,
        pilot.remote_core(Some(DOOR), Serve::Fail),
        &["--open", "--json"],
    );
    assert_eq!(serving.ready()["opened"], false);
    serving.stop(Signal::SIGTERM);
    assert!(pilot.opened().is_empty());
    // `--open` forces it past the missing terminal, and the row says what happened.
    let mut serving = Serving::start(
        &pilot,
        pilot.remote_core(Some(DOOR), Serve::Fail),
        &["--open"],
    );
    let text = Serving::wait_for(&serving.out, "create");
    assert!(
        text.contains(&format!("opened in your browser: {home}")),
        "{text}"
    );
    serving.stop(Signal::SIGTERM);
    // The space home is the link that lands on the space, the same one a rerun prints.
    let opened = pilot.opened();
    assert_eq!(opened.len(), 1, "{opened:?}");
    assert_eq!(opened[0], home, "{opened:?}");
}
#[test]
fn serve_opens_the_space_home_through_remotes_launch_seam() {
    let pilot = Pilot::new(None);
    pilot.opener(0);
    let core = pilot.with_launch(
        &pilot.remote_core(Some(DOOR), Serve::Fail),
        0,
        LAUNCH_OPENED,
    );
    let mut serving = Serving::start(&pilot, core, &["--open"]);
    let text = Serving::wait_for(&serving.out, "create");
    assert!(
        text.contains(&format!("opened in your browser: {PAGE_LINK}")),
        "{text}"
    );
    serving.stop(Signal::SIGTERM);
    // Remote did the opening: Colab used no plain opener and passed only the short target.
    assert!(pilot.opened().is_empty());
    assert_eq!(pilot.launch_calls(), ["remote launch /colab/ --open"]);
}
#[test]
fn serve_opens_the_single_page_and_the_setting_is_overridden_by_flags_only() {
    let pilot = Pilot::new(None);
    pilot.opener(0);
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Only",
        "--layout",
        "column",
        "--json",
    ]);
    let page = created["pageId"].as_str().unwrap();
    pilot.call(&["settings", "open", "off", "--json"]);
    let core = pilot.remote_core(Some(DOOR), Serve::Fail);
    // `--no-open` wins over `--open` given later? No: the last one given wins.
    let mut serving = Serving::start(&pilot, core.clone(), &["--open", "--no-open"]);
    Serving::wait_for(&serving.out, "open");
    serving.stop(Signal::SIGTERM);
    assert!(pilot.opened().is_empty());
    let mut serving = Serving::start(&pilot, core, &["--open"]);
    Serving::wait_for(&serving.out, "opened in your browser");
    serving.stop(Signal::SIGTERM);
    let opened = pilot.opened();
    assert_eq!(opened.len(), 1);
    assert!(opened[0].starts_with("http://127.0.0.1:53253/colab/p/"));
    assert!(opened[0].ends_with(&page[..8]), "{opened:?}");
}
#[test]
fn a_failing_opener_warns_once_and_keeps_the_printed_link() {
    let pilot = Pilot::new(None);
    pilot.opener(1);
    let mut serving = Serving::start(
        &pilot,
        pilot.remote_core(Some(DOOR), Serve::Fail),
        &["--open"],
    );
    let warning = Serving::wait_for(&serving.err, "Could not open the browser");
    assert_eq!(warning.matches("Could not open").count(), 1, "{warning}");
    let text = Serving::wait_for(&serving.out, "create");
    assert!(
        text.contains(PAGE_LINK) && !text.contains("opened in your browser"),
        "{text}"
    );
    serving.stop(Signal::SIGTERM);
}
#[test]
fn page_create_opener_matrix_is_independent_of_terminal_and_json() {
    // `script` gives the actual native executable a PTY, not a forced presentation setting.
    for tty in [false, true] {
        for json_output in [false, true] {
            for setting in [false, true] {
                for environment in ["local", "ci", "ssh", "forwarded", "no-opener", "no-open"] {
                    let pilot = Pilot::new(None);
                    pilot.opener(0);
                    pilot.call(&[
                        "settings",
                        "open",
                        if setting { "on" } else { "off" },
                        "--json",
                    ]);
                    let mut command = pilot.command_with_creation_door(CREATION_DOOR);
                    command.env_remove("CI").env("DISPLAY", ":fixture");
                    command.args([
                        "page",
                        "create",
                        "--html",
                        "--reason",
                        "Exercise the HTML source path",
                        "--title",
                        "Created",
                        "--layout",
                        "column",
                        "--creator",
                        "50000000-0000-1000-8000-000000000001",
                    ]);
                    if json_output {
                        command.arg("--json");
                    }
                    match environment {
                        "ci" => {
                            command.env("CI", "1");
                        }
                        "ssh" => {
                            command
                                .env("SSH_CONNECTION", "fixture")
                                .env_remove("DISPLAY");
                        }
                        "forwarded" => {
                            command.env("SSH_CONNECTION", "fixture");
                        }
                        "no-opener" => {
                            command.env("PATH", pilot.root.join("empty-bin"));
                        }
                        "no-open" => {
                            command.arg("--no-open");
                        }
                        _ => {}
                    }
                    let out = if tty {
                        let mut wrapped = Command::new("/usr/bin/script");
                        wrapped.current_dir(&pilot.root).env_clear().envs(
                            command
                                .get_envs()
                                .filter_map(|(name, value)| value.map(|v| (name, v))),
                        );
                        if cfg!(target_os = "macos") {
                            wrapped
                                .args(["-q", "/dev/null"])
                                .arg(command.get_program())
                                .args(command.get_args());
                        } else {
                            let line = std::iter::once(command.get_program())
                                .chain(command.get_args())
                                .map(|v| quote(v.to_str().unwrap()))
                                .collect::<Vec<_>>()
                                .join(" ");
                            wrapped.args(["-q", "-e", "-c", &line, "/dev/null"]);
                        }
                        // Keep the PTY's input open until the command exits: immediate EOF
                        // makes macOS script echo a synthetic ^D into captured JSON.
                        let mut child = wrapped
                            .stdin(Stdio::piped())
                            .stdout(Stdio::piped())
                            .stderr(Stdio::piped())
                            .spawn_owned()
                            .unwrap();
                        let input = child.stdin.take();
                        let output = child.wait_with_output().unwrap();
                        drop(input);
                        output
                    } else {
                        command.output().unwrap()
                    };
                    assert!(
                        out.status.success(),
                        "{tty}/{json_output}/{setting}/{environment}: {out:?}"
                    );
                    let expected = setting && matches!(environment, "local" | "forwarded");
                    pilot.assert_creation_acquisitions(1);
                    // No offer exists unless an open was decided: suppression never calls Remote.
                    let launches: Vec<_> = pilot
                        .creation_calls()
                        .into_iter()
                        .filter(|call| call.starts_with("remote launch "))
                        .collect();
                    assert_eq!(
                        launches.len(),
                        usize::from(expected || environment == "no-opener" && setting),
                        "{tty}/{json_output}/{setting}/{environment}: {launches:?}"
                    );
                    let calls = pilot.opened();
                    assert_eq!(
                        calls.len(),
                        usize::from(expected),
                        "{tty}/{json_output}/{setting}/{environment}"
                    );
                    if expected {
                        assert!(
                            calls[0].starts_with("http://127.0.0.1:53253/colab/p/"),
                            "{calls:?}"
                        );
                    }
                    if json_output {
                        // Parsing the entire output rejects extra documents or human/progress text.
                        let result: Value = serde_json::from_slice(&out.stdout).unwrap();
                        assert_eq!(result["opened"], expected);
                        assert!(
                            result["shortLink"]
                                .as_str()
                                .unwrap()
                                .starts_with("http://127.0.0.1:53253/colab/p/")
                        );
                    } else if expected {
                        assert!(
                            String::from_utf8_lossy(&out.stdout)
                                .contains("opened in your browser:")
                        );
                    }
                }
            }
        }
    }
}

#[test]
fn page_create_without_terminal_opens_once_and_failure_or_no_door_keeps_creation() {
    for (door, exit, expected_opened) in [(true, 0, true), (true, 9, false), (false, 0, false)] {
        let pilot = Pilot::new(None);
        pilot.opener(exit);
        let mut command = if door {
            pilot.command_with_creation_door(CREATION_DOOR)
        } else {
            pilot.command()
        };
        let out = command
            .env_remove("CI")
            .env("DISPLAY", ":fixture")
            .args([
                "page",
                "create",
                "--html",
                "--reason",
                "Exercise the HTML source path",
                "--title",
                "Kept",
                "--layout",
                "column",
                "--json",
            ])
            .output()
            .unwrap();
        assert!(out.status.success(), "{out:?}");
        let result: Value = serde_json::from_slice(&out.stdout).unwrap();
        if door {
            pilot.assert_creation_acquisitions(1);
        }
        assert_eq!(result["opened"], expected_opened);
        assert_eq!(pilot.opened().len(), usize::from(door));
        let page = result["pageId"].as_str().unwrap();
        assert_eq!(
            pilot.call(&["page", "read", page, "--json"])["title"],
            "Kept"
        );
        if expected_opened {
            assert_eq!(pilot.opened()[0], result["shortLink"].as_str().unwrap());
        }
    }
}
const LAUNCH_OPENED: &str = r#"{"version":1,"link":"http://127.0.0.1:53253/colab/p/12345678","opened":true,"state":"opened"}"#;
/// Creates a page with the door answering and `launch` replying `(exit, reply)`; returns the output.
fn create_with_launch(
    pilot: &Pilot,
    exit: u32,
    reply: &str,
    extra: &[&str],
) -> std::process::Output {
    let core = pilot.with_launch(&pilot.creation_core(Some(CREATION_DOOR), None), exit, reply);
    let mut command = pilot.command();
    command
        .env_remove("CI")
        .env("DISPLAY", ":fixture")
        .env("TMT_EXECUTABLE", core)
        .args([
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Created",
            "--layout",
            "column",
        ])
        .args(extra);
    command.output().unwrap()
}
#[test]
fn a_page_opens_through_remotes_launch_seam_with_only_the_short_target() {
    let pilot = Pilot::new(None);
    pilot.opener(0);
    let out = create_with_launch(&pilot, 0, LAUNCH_OPENED, &["--json"]);
    assert!(out.status.success(), "{out:?}");
    let result: Value = serde_json::from_slice(&out.stdout).unwrap();
    assert_eq!(result["opened"], true);
    let short = result["shortLink"].as_str().unwrap();
    assert!(
        short.starts_with("http://127.0.0.1:53253/colab/p/"),
        "{short}"
    );
    // Remote opened the browser; Colab did not use the plain opener or learn any launch URL.
    assert!(pilot.opened().is_empty());
    let target = short.strip_prefix("http://127.0.0.1:53253").unwrap();
    assert_eq!(
        pilot.launch_calls(),
        [format!("remote launch {target} --open")]
    );
    let shown = format!(
        "{}{}",
        String::from_utf8_lossy(&out.stdout),
        String::from_utf8_lossy(&out.stderr)
    );
    assert!(
        !shown.contains("auto=") && !shown.contains("/pair"),
        "{shown}"
    );
}
#[test]
fn remotes_other_launch_states_keep_the_short_link_and_never_open_twice() {
    for (reply, opened, shows) in [
        (
            r#"{"version":1,"link":"http://127.0.0.1:53253/colab/p/12345678","opened":false,"state":"skipped"}"#,
            false,
            None,
        ),
        (
            r#"{"version":1,"link":"http://127.0.0.1:53253/colab/p/12345678","opened":false,"state":"no-opener"}"#,
            false,
            None,
        ),
        (
            r#"{"version":1,"link":"http://127.0.0.1:53253/colab/p/12345678","opened":false,"state":"failed"}"#,
            false,
            Some(
                "Could not open the browser. Remote could not start the browser. Open the link above yourself",
            ),
        ),
    ] {
        let pilot = Pilot::new(None);
        pilot.opener(0);
        let out = create_with_launch(&pilot, 0, reply, &[]);
        assert!(out.status.success(), "{out:?}");
        let text = format!(
            "{}{}",
            String::from_utf8_lossy(&out.stdout),
            String::from_utf8_lossy(&out.stderr)
        );
        assert!(text.contains("http://127.0.0.1:53253/colab/p/"), "{text}");
        assert_eq!(text.contains("opened in your browser"), opened, "{text}");
        if let Some(shows) = shows {
            assert!(text.contains(shows), "{text}");
        }
        assert!(pilot.opened().is_empty(), "{reply}");
        assert_eq!(pilot.launch_calls().len(), 1);
    }
    // A versioned error is Remote's answer: print the short link with its reason and open nothing.
    let pilot = Pilot::new(None);
    pilot.opener(0);
    let busy = r#"{"version":1,"error":{"code":"REMOTE_PAIRING_BUSY","message":"A manual pairing is still open. Finish or cancel it first."}}"#;
    let out = create_with_launch(&pilot, 1, busy, &[]);
    assert!(out.status.success(), "{out:?}");
    let text = format!(
        "{}{}",
        String::from_utf8_lossy(&out.stdout),
        String::from_utf8_lossy(&out.stderr)
    );
    assert!(text.contains("http://127.0.0.1:53253/colab/p/"), "{text}");
    assert!(
        text.contains("Could not open the browser. A manual pairing is still open. Finish or cancel it first. Open the link above yourself"),
        "{text}"
    );
    assert!(pilot.opened().is_empty());
}
#[test]
fn a_remote_without_the_seam_leaves_the_plain_opener_and_never_a_guessed_url() {
    // Usage error, an unknown version, an unknown state and unreadable output all mean version skew.
    for (exit, reply) in [
        (2, ""),
        (
            0,
            r#"{"version":2,"link":"http://127.0.0.1:53253/colab/p/12345678","opened":true,"state":"opened"}"#,
        ),
        (
            0,
            r#"{"version":1,"link":"http://127.0.0.1:53253/colab/p/12345678","opened":true,"state":"launched"}"#,
        ),
        (0, "not json"),
    ] {
        let pilot = Pilot::new(None);
        pilot.opener(0);
        let out = create_with_launch(&pilot, exit, reply, &["--json"]);
        assert!(out.status.success(), "{exit} {reply}: {out:?}");
        let result: Value = serde_json::from_slice(&out.stdout).unwrap();
        assert_eq!(result["opened"], true, "{exit} {reply}");
        assert_eq!(pilot.opened(), [result["shortLink"].as_str().unwrap()]);
    }
}
#[test]
fn suppressed_opening_never_calls_remote_so_no_offer_exists() {
    // The last of the two flags wins, so `--no-open` after `--open` still suppresses.
    for extra in [vec!["--no-open"], vec!["--open", "--no-open"]] {
        let pilot = Pilot::new(None);
        pilot.opener(0);
        let out = create_with_launch(&pilot, 0, LAUNCH_OPENED, &extra);
        assert!(out.status.success(), "{out:?}");
        assert!(pilot.launch_calls().is_empty(), "{extra:?}");
        assert!(pilot.opened().is_empty());
    }
}
#[test]
fn explicit_open_hands_off_home_and_resolved_page_without_mutating_content() {
    let pilot = Pilot::new(None);
    pilot.opener(0);
    seed_page_with_title(&pilot, "Existing page");
    pilot.call(&["settings", "open", "off", "--json"]);
    let mut serving = Serving::start(
        &pilot,
        pilot.remote_core(Some(DOOR), Serve::Fail),
        &["--json"],
    );
    serving.ready();
    let database = pilot.root.join("selected/colab/space.db");
    // The serve's start fold records the page's title (display state, not content); compare the
    // store only once that has settled.
    wait_for_title_rows(&database, 1);
    let before = fs::read(&database).unwrap();
    for args in [vec!["open"], vec!["open", &PAGE[..8]]] {
        // Captured stdout is not a terminal: explicit intent still opens.
        let result = pilot.command_with_door(DOOR).args(args).output().unwrap();
        assert!(result.status.success(), "{result:?}");
        assert!(String::from_utf8_lossy(&result.stdout).contains("opened in your browser:"));
    }
    let opened = pilot.opened();
    assert_eq!(opened.len(), 2);
    assert_eq!(opened[0], "http://127.0.0.1:53253/colab/");
    assert_eq!(
        opened[1],
        format!("http://127.0.0.1:53253/colab/p/{}", &PAGE[..8])
    );
    assert_eq!(fs::read(&database).unwrap(), before);
    serving.stop(Signal::SIGTERM);
}
#[test]
fn explicit_open_at_block_resolves_heading_and_todo_without_pairing() {
    let pilot = Pilot::new(None);
    pilot.opener(0);
    let created = pilot.call(&["page", "create", "--title", "Work", "--no-open", "--json"]);
    let page = created["pageId"].as_str().unwrap();
    let insert = |kind, caption| {
        pilot.call(&[
            "block", "insert", page, "--type", kind, "--text", caption, "--json",
        ])["blockIds"][0]
            .as_str()
            .unwrap()
            .to_owned()
    };
    let heading = insert("heading", "Review");
    let todo = insert("todo", "Ship");
    let html = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML outline path",
        "--title",
        "HTML",
        "--no-open",
        "--json",
    ]);
    let html = html["pageId"].as_str().unwrap();
    let mut serving = Serving::start(
        &pilot,
        pilot.remote_core(Some(DOOR), Serve::Fail),
        &["--json"],
    );
    serving.ready();
    let core = pilot.with_launch(&pilot.door_core(DOOR, None), 0, LAUNCH_OPENED);
    let path_for = |id| format!("/colab/p/{}#anchor=block-{id}", &page[..8]);
    for block in [&heading, &todo] {
        let path = path_for(block);
        let url = format!("http://127.0.0.1:53253{path}");
        let run = |flags: &[&str]| {
            let output = pilot
                .command()
                .env("TMT_EXECUTABLE", &core)
                .args(["open", &page[..8], "--block", block])
                .args(flags)
                .output()
                .unwrap();
            assert!(output.status.success(), "{output:?}");
            output.stdout
        };
        let facts: Value = serde_json::from_slice(&run(&["--json"])).unwrap();
        assert_eq!(facts["pageId"], page);
        assert_eq!(facts["path"], path);
        assert_eq!(facts["link"], url);
        assert_eq!(facts["shortLink"], url);
        assert_eq!(facts["opened"], false);
        let human = String::from_utf8(run(&["--no-open"])).unwrap();
        assert!(human.contains(&url), "{human}");
        assert!(pilot.launch_calls().is_empty());
        run(&["--open"]);
        assert_eq!(pilot.opened().last(), Some(&url));
    }
    assert_eq!(pilot.opened().len(), 2);
    assert!(pilot.launch_calls().is_empty());
    failure(
        &pilot,
        &["open", page, "--block", PAGE, "--json"],
        "COLAB_BLOCK_NOT_FOUND",
    );
    let refusal = failure(
        &pilot,
        &["open", html, "--block", "h1", "--json"],
        "COLAB_NOT_STRUCTURED",
    );
    assert!(
        refusal["error"]["message"]
            .as_str()
            .unwrap()
            .contains("without --block")
    );
    pilot.call(&["block", "delete", page, &todo, "--json"]);
    failure(
        &pilot,
        &["open", page, "--block", &todo, "--json"],
        "COLAB_BLOCK_NOT_FOUND",
    );
    serving.stop(Signal::SIGTERM);
    let facts = pilot.call(&["open", page, "--block", &heading, "--json"]);
    assert_eq!(facts["running"], false);
    assert_eq!(facts["path"], path_for(&heading));
    assert!(facts["link"].is_null());
    pilot.call(&["delete", page, "--yes", "--json"]);
    failure(
        &pilot,
        &["open", page, "--block", &heading, "--json"],
        "COLAB_PAGE_DELETED",
    );
}
#[test]
fn explicit_open_hands_the_short_target_to_remotes_launch_seam() {
    let pilot = Pilot::new(None);
    pilot.opener(0);
    seed_page_with_title(&pilot, "Existing page");
    let mut serving = Serving::start(
        &pilot,
        pilot.remote_core(Some(DOOR), Serve::Fail),
        &["--json"],
    );
    serving.ready();
    let core = pilot.with_launch(&pilot.door_core(DOOR, None), 0, LAUNCH_OPENED);
    for args in [vec!["open"], vec!["open", &PAGE[..8]]] {
        let result = pilot
            .command()
            .env("TMT_EXECUTABLE", &core)
            .args(args)
            .output()
            .unwrap();
        assert!(result.status.success(), "{result:?}");
        let text = String::from_utf8_lossy(&result.stdout);
        assert!(text.contains("opened in your browser:"), "{text}");
        assert!(!text.contains("auto="), "{text}");
    }
    assert!(pilot.opened().is_empty());
    assert_eq!(
        pilot.launch_calls(),
        [
            "remote launch /colab/ --open".to_owned(),
            format!("remote launch /colab/p/{} --open", &PAGE[..8])
        ]
    );
    // Suppressed or JSON-only requests create no offer.
    for args in [
        vec!["open", PAGE, "--no-open"],
        vec!["open", PAGE, "--json"],
    ] {
        let result = pilot
            .command()
            .env("TMT_EXECUTABLE", &core)
            .args(args)
            .output()
            .unwrap();
        assert!(result.status.success(), "{result:?}");
    }
    assert_eq!(pilot.launch_calls().len(), 2);
    serving.stop(Signal::SIGTERM);
}
#[test]
fn explicit_open_reports_facts_without_launching_for_json_no_open_or_unavailable_services() {
    let pilot = Pilot::new(None);
    pilot.opener(0);
    seed_page_with_title(&pilot, "Existing page");
    let mut serving = Serving::start(
        &pilot,
        pilot.remote_core(Some(DOOR), Serve::Fail),
        &["--json"],
    );
    serving.ready();
    let result = pilot
        .command_with_door(DOOR)
        .args(["open", &PAGE[..8], "--json"])
        .output()
        .unwrap();
    assert!(result.status.success(), "{result:?}");
    let facts: Value = serde_json::from_slice(&result.stdout).unwrap();
    assert_eq!(facts["pageId"], PAGE);
    assert_eq!(facts["running"], true);
    assert_eq!(facts["opened"], false);
    assert_eq!(
        facts["shortLink"],
        format!("http://127.0.0.1:53253/colab/p/{}", &PAGE[..8])
    );
    for (door, args) in [
        (DOOR, vec!["open", PAGE, "--no-open"]),
        (STOPPED, vec!["open", PAGE]),
    ] {
        let result = pilot.command_with_door(door).args(args).output().unwrap();
        assert!(result.status.success(), "{result:?}");
        assert!(!String::from_utf8_lossy(&result.stdout).contains("opened in your browser"));
    }
    serving.stop(Signal::SIGTERM);
    let result = pilot
        .command_with_door(DOOR)
        .args(["open", PAGE])
        .output()
        .unwrap();
    assert!(result.status.success(), "{result:?}");
    assert!(String::from_utf8_lossy(&result.stdout).contains("tmt colab serve"));
    assert!(pilot.opened().is_empty());
    failure(
        &pilot,
        &["open", "ffffffff", "--json"],
        "COLAB_PAGE_NOT_FOUND",
    );
    pilot.call(&["delete", PAGE, "--yes", "--json"]);
    failure(&pilot, &["open", PAGE, "--json"], "COLAB_PAGE_DELETED");
    assert!(pilot.opened().is_empty());
}
#[test]
fn explicit_open_failure_keeps_the_link_and_warns_once() {
    let pilot = Pilot::new(None);
    pilot.opener(1);
    seed_page_with_title(&pilot, "Existing page");
    let mut serving = Serving::start(
        &pilot,
        pilot.remote_core(Some(DOOR), Serve::Fail),
        &["--json"],
    );
    serving.ready();
    let result = pilot
        .command_with_door(DOOR)
        .args(["open", PAGE])
        .output()
        .unwrap();
    assert!(result.status.success(), "{result:?}");
    assert_eq!(
        String::from_utf8_lossy(&result.stderr)
            .matches("Could not open the browser")
            .count(),
        1
    );
    assert!(
        String::from_utf8_lossy(&result.stdout)
            .contains(&format!("http://127.0.0.1:53253/colab/p/{}", &PAGE[..8]))
    );
    assert!(!String::from_utf8_lossy(&result.stdout).contains("opened in your browser"));
    assert_eq!(pilot.opened().len(), 1);
    serving.stop(Signal::SIGTERM);
}
#[test]
fn settings_show_and_change_open_with_its_source_and_survive_a_damaged_file() {
    let pilot = Pilot::new(None);
    assert_eq!(
        pilot.call(&["settings", "--json"]),
        json!({"open":true,"source":"default","pageExpiryDays":180,"agentPages":true})
    );
    assert!(!pilot.root.join("selected/colab").exists());
    assert_eq!(
        pilot.call(&["settings", "open", "off", "--json"]),
        json!({"open":false,"source":"settings.json","pageExpiryDays":180,"agentPages":true})
    );
    let out = pilot.command().arg("settings").output().unwrap();
    let text = String::from_utf8(out.stdout).unwrap();
    assert!(
        text.contains("open") && text.contains("off (settings.json)"),
        "{text}"
    );
    let file = pilot.root.join("selected/colab/settings.json");
    assert_eq!(fs::read_to_string(&file).unwrap(), r#"{"open":false}"#);
    // A damaged file reads as the defaults with a warning, never an error.
    fs::write(&file, "{").unwrap();
    let out = pilot.command().arg("settings").output().unwrap();
    assert!(out.status.success());
    assert!(String::from_utf8_lossy(&out.stdout).contains("on (default)"));
    assert!(String::from_utf8_lossy(&out.stderr).contains("settings.json could not be read"));
    assert_eq!(
        pilot.call(&["settings", "open", "on", "--json"]),
        json!({"open":true,"source":"settings.json","pageExpiryDays":180,"agentPages":true})
    );
}
#[test]
fn the_page_expiry_setting_is_days_off_or_default_and_keeps_other_settings() {
    let pilot = Pilot::new(None);
    assert_eq!(pilot.call(&["settings", "--json"])["pageExpiryDays"], 180);
    pilot.call(&["settings", "open", "off", "--json"]);
    let file = pilot.root.join("selected/colab/settings.json");
    assert_eq!(
        pilot.call(&["settings", "page-expiry", "90", "--json"]),
        json!({"open":false,"source":"settings.json","pageExpiryDays":90,"agentPages":true})
    );
    assert_eq!(
        fs::read_to_string(&file).unwrap(),
        r#"{"open":false,"pageExpiry":90}"#
    );
    let out = pilot
        .command()
        .args(["settings", "page-expiry"])
        .output()
        .unwrap();
    assert!(String::from_utf8_lossy(&out.stdout).contains("90 days"));
    assert_eq!(
        pilot.call(&["settings", "page-expiry", "off", "--json"])["pageExpiryDays"],
        json!(null)
    );
    assert_eq!(
        fs::read_to_string(&file).unwrap(),
        r#"{"open":false,"pageExpiry":"off"}"#
    );
    let out = pilot.command().arg("settings").output().unwrap();
    assert!(String::from_utf8_lossy(&out.stdout).contains("page-expiry"));
    assert!(String::from_utf8_lossy(&out.stdout).contains("off"));
    assert_eq!(
        pilot.call(&["settings", "page-expiry", "default", "--json"])["pageExpiryDays"],
        180
    );
    assert_eq!(fs::read_to_string(&file).unwrap(), r#"{"open":false}"#);
    for bad in ["0", "3651", "-1", "1.5", "+7", "ninety", "forever"] {
        let out = pilot
            .command()
            .args(["settings", "page-expiry", bad, "--json"])
            .output()
            .unwrap();
        assert!(!out.status.success(), "{bad}");
        let error: Value = serde_json::from_slice(&out.stdout).unwrap();
        assert_eq!(error["error"]["code"], "COLAB_INPUT_INVALID", "{bad}");
    }
    assert_eq!(fs::read_to_string(&file).unwrap(), r#"{"open":false}"#);
}
#[test]
fn the_archive_view_judges_last_activity_by_the_space_setting_and_the_pages_own_retention() {
    use std::time::{SystemTime, UNIX_EPOCH};
    let pilot = Pilot::new(None);
    pilot.paired_machines(r#"{"memberId":"fixture-person","machines":[],"nextCursor":null}"#);
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Idle page",
        "--layout",
        "column",
        "--json",
    ]);
    let id = created["pageId"].as_str().unwrap();
    let day = 86_400_000u64;
    let now = || {
        u64::try_from(
            SystemTime::now()
                .duration_since(UNIX_EPOCH)
                .unwrap()
                .as_millis(),
        )
        .unwrap()
    };
    // Only fixture SQL sets the evidence; production sets it from admitted updates.
    let set_times = |updated: Option<u64>, active: Option<u64>| {
        let db = rusqlite::Connection::open(pilot.root.join("selected/colab/space.db")).unwrap();
        let as_sql = |ms: Option<u64>| ms.map(|value| i64::try_from(value).unwrap());
        db.execute(
            "UPDATE pages SET last_update_at_ms=?1, last_activity_at_ms=?2",
            rusqlite::params![as_sql(updated), as_sql(active)],
        )
        .unwrap();
    };
    let read = || pilot.call(&["retention", id, "--json"])["page"].clone();
    let human = |args: &[&str]| {
        let out = pilot.command().args(args).output().unwrap();
        assert!(out.status.success(), "{out:?}");
        String::from_utf8(out.stdout).unwrap()
    };
    let expiring = || {
        let listed = pilot.call(&["ls", "--expiring", "--json"]);
        listed["pages"].as_array().unwrap().len()
    };

    // The default is 180 days since the last activity; the due time is that activity plus it.
    let active = now() - 10 * day;
    set_times(Some(now() - 20 * day), Some(active));
    let page = read();
    assert_eq!(page["lastActivityAtMs"], active);
    assert_eq!(page["archiveAfterDays"], 180);
    assert_eq!(page["archiveAtMs"], active + 180 * day);
    let text = human(&["show", id]);
    assert!(text.contains("10 days ago"), "{text}");
    assert!(text.contains("auto-archive"), "{text}");
    assert!(text.contains("in 169 days"), "{text}");
    assert!(!text.contains("◷ in 169"), "{text}");
    assert_eq!(expiring(), 0);

    // Within seven days of the due time it is marked and listed; past it, it is due now.
    set_times(None, Some(now() - 175 * day - 3_600_000));
    assert!(human(&["retention", id]).contains("◷ in 4 days"));
    assert_eq!(expiring(), 1);
    set_times(None, Some(now() - 200 * day));
    assert!(human(&["retention", id]).contains("due now"));
    assert_eq!(expiring(), 1);

    // Content-edit time is the evidence before any activity was recorded; with neither it is unknown.
    let edited = now() - 5 * day;
    set_times(Some(edited), None);
    assert_eq!(read()["lastActivityAtMs"], edited);
    set_times(None, None);
    let page = read();
    assert_eq!(page["lastActivityAtMs"], json!(null));
    assert_eq!(page["archiveAfterDays"], 180);
    assert_eq!(page["archiveAtMs"], json!(null), "unknown is not old");
    assert!(human(&["retention", id]).contains("180 days after last activity (none recorded yet)"));
    assert_eq!(expiring(), 0);

    // The space setting changes the days; `off` is never.
    set_times(None, Some(now() - 10 * day));
    pilot.call(&["settings", "page-expiry", "30", "--json"]);
    assert_eq!(read()["archiveAfterDays"], 30);
    assert!(human(&["retention", id]).contains("in 19 days"));
    pilot.call(&["settings", "page-expiry", "off", "--json"]);
    let page = read();
    assert_eq!(page["archiveAfterDays"], json!(null));
    assert_eq!(page["archiveAtMs"], json!(null));
    assert!(human(&["retention", id]).contains("never"));
    assert_eq!(expiring(), 0);

    // A page's own retention wins over the space setting, and forever never archives.
    pilot.call(&["retention", id, "7", "--json"]);
    let page = read();
    assert_eq!(page["archiveAfterDays"], 7);
    assert_eq!(page["retentionDays"], 7);
    assert_eq!(expiring(), 1, "10 days idle against 7 days");
    pilot.call(&["retention", id, "forever", "--json"]);
    assert_eq!(read()["archiveAfterDays"], json!(null));
    assert_eq!(expiring(), 0);

    // The same fields are in the list and detail, and no read changed the evidence.
    pilot.call(&["settings", "page-expiry", "default", "--json"]);
    pilot.call(&["retention", id, "90", "--json"]);
    let listed = pilot.call(&["ls", "--json"]);
    assert_eq!(listed["pages"][0]["archiveAfterDays"], 90);
    assert_eq!(
        pilot.call(&["show", id, "--json"])["page"]["archiveAfterDays"],
        90
    );
}
#[test]
fn expiry_human_lines_are_relative_dim_and_keep_exact_json_and_local_state() {
    use std::time::{SystemTime, UNIX_EPOCH};
    let pilot = Pilot::new(None);
    pilot.paired_machines(r#"{"memberId":"fixture-person","machines":[],"nextCursor":null}"#);
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Relative expiry",
        "--layout",
        "column",
        "--json",
    ]);
    let id = created["pageId"].as_str().unwrap();
    let day = 86_400_000u64;
    // Only fixture SQL sets the observation time. Production still uses admitted content updates.
    let set_updated = |ms: Option<u64>| {
        rusqlite::Connection::open(pilot.root.join("selected/colab/space.db"))
            .unwrap()
            .execute(
                "UPDATE pages SET last_update_at_ms=?1",
                [ms.map(|value| i64::try_from(value).unwrap())],
            )
            .unwrap();
    };
    // Only fixture SQL sets the confirmed cloud row too; production records it when the cloud
    // confirms the page's owner row.
    let set_cloud_row = |row: Option<(&str, u64)>| {
        let db = rusqlite::Connection::open(pilot.root.join("selected/colab/space.db")).unwrap();
        db.execute("DELETE FROM cloud_page_rows", []).unwrap();
        if let Some((epoch, expires)) = row {
            db.execute(
                "INSERT INTO cloud_page_rows SELECT page,?1,?2 FROM pages",
                rusqlite::params![epoch, i64::try_from(expires).unwrap()],
            )
            .unwrap();
        }
    };
    let now = || {
        u64::try_from(
            SystemTime::now()
                .duration_since(UNIX_EPOCH)
                .unwrap()
                .as_millis(),
        )
        .unwrap()
    };
    for (updated, cloud, expiry, list_expiry, last_edit, warning) in [
        (
            Some(now() - 120_000),
            Some(("1", now() + 30 * day - 120_000)),
            "in 29 days",
            "expires in 29 days",
            Some("2 min ago"),
            None,
        ),
        (
            Some(now() - 23 * day - 3_600_000),
            Some(("1", now() + 7 * day - 3_600_000)),
            "◷ in 6 days",
            "◷ expires in 6 days",
            Some("23 days ago"),
            Some("expires-soon"),
        ),
        (
            Some(now() - 32 * day - 3_600_000),
            Some(("1", now() - 2 * day - 3_600_000)),
            "not in the cloud",
            "not in the cloud",
            Some("32 days ago"),
            Some("not-in-cloud"),
        ),
        // The row confirmed is for another epoch: this one was never confirmed.
        (
            Some(now() - 120_000),
            Some(("9", now() + 30 * day)),
            "not in the cloud",
            "not in the cloud",
            Some("2 min ago"),
            Some("not-in-cloud"),
        ),
        // Nothing was ever confirmed, whatever the last edit says: the page is only local.
        (
            Some(now() - 120_000),
            None,
            "local only",
            "local only",
            Some("2 min ago"),
            None,
        ),
        (None, None, "local only", "local only", None, None),
    ] {
        set_cloud_row(cloud);
        set_updated(updated);
        let before = pilot.call(&["show", id, "--json"]);
        assert_eq!(before["page"]["lastUpdateAtMs"], json!(updated));
        assert_eq!(
            before["page"]["expiresAtMs"],
            json!(cloud.filter(|(epoch, _)| *epoch == "1").map(|(_, ms)| ms))
        );
        assert_eq!(
            before["page"]["warnings"],
            json!(warning.into_iter().collect::<Vec<_>>())
        );
        for columns in ["40", "120"] {
            for color in [false, true] {
                let human = |args: &[&str]| {
                    let mut cmd = pilot.command();
                    cmd.env("COLUMNS", columns);
                    if color {
                        cmd.env("CLICOLOR_FORCE", "1");
                    }
                    let out = cmd.args(args).output().unwrap();
                    assert!(out.status.success(), "{out:?}");
                    out
                };
                let list = human(&["ls"]);
                let list_text = String::from_utf8(list.stdout).unwrap();
                let line = if color {
                    format!("    \x1b[2m{list_expiry}\x1b[0m\n")
                } else {
                    format!("    {list_expiry}\n")
                };
                assert!(list_text.contains(&line), "{list_text:?}");
                let link = format!("/colab/p/{}", &id[..8]);
                assert!(
                    list_text.contains(&link),
                    "short link survives narrow output: {list_text}"
                );
                assert!(list_text.find(&link).unwrap() < list_text.find(list_expiry).unwrap());
                for args in [["show", id], ["retention", id]] {
                    let out = human(&args);
                    let text = String::from_utf8(out.stdout).unwrap();
                    assert!(text.contains(expiry), "{args:?}: {text}");
                    if let Some(last_edit) = last_edit {
                        assert!(text.contains(last_edit), "{text}");
                    } else {
                        assert!(!text.contains("last edit"), "legacy time is not invented");
                    }
                    assert!(text.contains("Expiry never deletes your local copy."));
                    assert!(!text.contains(" UTC") && !text.contains("advisory"));
                    // A page that was in the cloud and lost it, or expires soon, prints one line;
                    // a page not put in the cloud for this epoch only reads `not in the cloud`.
                    if warning == Some("expires-soon")
                        || (warning == Some("not-in-cloud")
                            && before["page"]["expiresAtMs"].is_u64())
                    {
                        let stderr = String::from_utf8(out.stderr).unwrap();
                        assert!(
                            stderr.contains(expiry)
                                && stderr.contains("Expiry never deletes your local copy"),
                            "{stderr:?}"
                        );
                    } else {
                        assert!(out.stderr.is_empty());
                    }
                }
            }
        }
        assert_eq!(
            pilot.call(&["show", id, "--json"]),
            before,
            "human reads cannot refresh timestamps or policy"
        );
        let list = pilot.call(&["ls", "--json"]);
        for field in ["retentionDays", "lastUpdateAtMs", "expiresAtMs", "warnings"] {
            assert_eq!(list["pages"][0][field], before["page"][field]);
        }
    }
    // A retention change alone neither moves the cloud expiry nor warns: only a confirmed write
    // of the page's row makes a new one.
    set_updated(Some(now() - 120_000));
    let expires = now() + 30 * day;
    set_cloud_row(Some(("1", expires)));
    pilot.call(&["retention", id, "90", "--json"]);
    let before = pilot.call(&["retention", id, "--json"]);
    assert_eq!(before["page"]["retentionDays"], 90);
    assert_eq!(before["page"]["expiresAtMs"], expires);
    assert_eq!(before["page"]["warnings"], json!([]));
    pilot.call(&["retention", id, "forever", "--json"]);
    for args in [vec!["ls"], vec!["show", id], vec!["retention", id]] {
        let out = pilot.command().args(&args).output().unwrap();
        assert!(out.status.success());
        assert!(
            String::from_utf8(out.stdout)
                .unwrap()
                .contains("kept forever")
        );
        assert!(out.stderr.is_empty());
    }
}
#[test]
fn page_commands_print_the_link_and_the_pairing_step_or_the_reason_there_is_none() {
    let pilot = Pilot::new(None);
    pilot.paired_machines(r#"{"memberId":"fixture-person","machines":[],"nextCursor":null}"#);
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Notes",
        "--layout",
        "column",
        "--json",
    ]);
    let page = created["pageId"].as_str().unwrap();
    let path = format!("/colab/p/{}", &page[..8]);
    let full = format!("http://127.0.0.1:53253/colab/p/{}", &page[..8]);
    let human = |door: Option<&str>, args: &[&str]| {
        let mut cmd = pilot.command();
        if let Some(status) = door {
            cmd.env(
                "TMT_EXECUTABLE",
                pilot.remote_core(Some(status), Serve::Fail),
            );
        }
        let out = cmd.args(args).output().unwrap();
        assert!(out.status.success(), "{out:?}");
        String::from_utf8(out.stdout).unwrap()
    };
    for args in [["show", page], ["ls", ""]] {
        let args: Vec<&str> = args.into_iter().filter(|a| !a.is_empty()).collect();
        // With a door and nobody paired: the whole link, then the pairing step.
        let text = human(Some(DOOR), &args);
        assert!(text.contains(&full), "{args:?}: {text}");
        assert!(
            text.contains("pair for page access: tmt remote pair"),
            "{text}"
        );
        // Without a door: the path and the reason, never a manual `tmt remote serve`.
        let text = human(None, &args);
        assert!(
            text.contains(&path) && text.contains("Browser access needs the Remote"),
            "{text}"
        );
        assert!(
            !text.contains("tmt remote serve") && !text.contains("pair this browser"),
            "{text}"
        );
    }
    // The listing's footer is set off from the rows at the list indent, not tucked under the last page.
    let listing = human(Some(DOOR), &["ls"]);
    let row = listing
        .lines()
        .find(|line| line.contains(&page[..8]))
        .unwrap();
    assert!(row.trim_start().starts_with("Notes"), "{listing}");
    assert!(
        row.find("Notes").unwrap() < row.find(&page[..8]).unwrap(),
        "{row}"
    );
    assert!(
        row.find(&page[..8]).unwrap() < row.find("private").unwrap(),
        "{row}"
    );
    assert!(
        !listing.contains(page),
        "human ls uses eight-character IDs: {listing}"
    );
    assert!(
        listing.contains(
            "\n\n  pair for page access: tmt remote pair\n  Expiry never deletes your local copy."
        ),
        "{listing}"
    );
    let shown = human(Some(DOOR), &["show", page]);
    assert!(
        shown.contains(page),
        "show retains the full page ID: {shown}"
    );
    assert!(!shown.contains("not-available"), "{shown}");
    assert!(
        shown.contains("audience") && shown.contains("history"),
        "{shown}"
    );
    assert!(
        shown.find("link").unwrap() < shown.find("page ").unwrap(),
        "{shown}"
    );
    // JSON: `link` null without a door; `paired` and `next` say what to do.
    let json_of = |door: Option<&str>, args: &[&str]| {
        let mut cmd = pilot.command();
        if let Some(status) = door {
            cmd.env(
                "TMT_EXECUTABLE",
                pilot.remote_core(Some(status), Serve::Fail),
            );
        }
        let out = cmd.args(args).arg("--json").output().unwrap();
        serde_json::from_slice::<Value>(&out.stdout).unwrap()
    };
    let shown = json_of(Some(DOOR), &["show", page]);
    let short_path = format!("/colab/p/{}", &page[..8]);
    let short_link = format!("http://127.0.0.1:53253{short_path}");
    assert_eq!(shown["link"], short_link);
    assert_eq!(shown["shortLink"], full);
    assert_eq!(shown["path"], short_path);
    assert_eq!(shown["paired"], false);
    assert_eq!(shown["next"], json!(["tmt remote pair"]));
    assert!(json_of(None, &["show", page])["link"].is_null());
    let listed = json_of(Some(DOOR), &["ls"]);
    assert_eq!(listed["pages"][0]["link"], short_link);
    assert_eq!(listed["pages"][0]["shortLink"], full);
    assert_eq!(listed["paired"], false);
}
#[test]
fn human_ls_names_an_admitted_empty_title_without_changing_the_json_title() {
    let pilot = Pilot::new(None);
    // Empty document titles are admitted; CLI creation deliberately requires a title.
    seed_page_with_title(&pilot, "");
    for columns in ["40", "120"] {
        let out = pilot
            .command()
            .env("COLUMNS", columns)
            .args(["ls"])
            .output()
            .unwrap();
        assert!(out.status.success(), "{out:?}");
        let listing = String::from_utf8(out.stdout).unwrap();
        let row = listing
            .lines()
            .find(|line| line.contains(&PAGE[..8]))
            .unwrap();
        assert!(row.trim_start().starts_with("Untitled"), "{listing}");
        if columns == "120" {
            assert!(row.trim_start().starts_with("Untitled page"), "{listing}");
        }
        assert!(!listing.contains(PAGE), "{listing}");
    }
    let listed = pilot.call(&["ls", "--json"]);
    assert_eq!(listed["pages"][0]["pageId"], PAGE);
    assert_eq!(listed["pages"][0]["title"], "");
}
#[test]
fn human_ls_uses_the_link_prefix_even_when_a_collision_is_archived_or_deleted() {
    use tmt_colab::{keyring::Layout, store::Store};
    let pilot = Pilot::new(None);
    seed_page_with_title(&pilot, "Original page");
    let other = "10000000-1000-4000-8000-000000000002";
    let layout = Layout::open(&pilot.root.join("selected")).unwrap();
    let store = Store::open(&layout).unwrap();
    // The creation projection reserves this sibling ID even before it has content.
    store.create_page(other).unwrap();
    store.close().unwrap();
    for action in [None, Some("archive"), Some("delete")] {
        if let Some(action) = action {
            let mut args = vec![action, other, "--json"];
            if action == "delete" {
                args.push("--yes");
            }
            pilot.call(&args);
        }
        let out = pilot
            .command_with_door(DOOR)
            .env("COLUMNS", "120")
            .args(["ls"])
            .output()
            .unwrap();
        assert!(out.status.success(), "{out:?}");
        let listing = String::from_utf8(out.stdout).unwrap();
        let row = listing
            .lines()
            .find(|line| line.contains("Original page"))
            .unwrap();
        assert!(row.contains("10000000-0"), "{listing}");
        assert!(
            listing.contains("http://127.0.0.1:53253/colab/p/10000000-0"),
            "{listing}"
        );
        if action.is_none() {
            assert!(
                listing
                    .lines()
                    .any(|line| line.contains("10000000-1") && !line.contains("http")),
                "{listing}"
            );
        } else {
            // Prefixes are chosen from the full catalog, before ls hides archived/deleted rows.
            assert!(!listing.contains("10000000-1"), "{listing}");
        }
        let json = pilot.call(&["ls", "--json"]);
        assert_eq!(json["pages"][0]["pageId"], PAGE);
    }
}
/// Exercise each CLI adapter and sharing selection without opening stdin, seed files or an export.
fn prefix_commands<'a>(prefix: &'a str, file: &'a str, destination: &'a str) -> Vec<Vec<&'a str>> {
    vec![
        vec!["open", prefix, "--json"],
        vec!["show", prefix, "--json"],
        vec!["threads", prefix, "--json"],
        vec![
            "threads",
            "resolve",
            prefix,
            "40000000-0000-4000-8000-000000000001",
            "--json",
        ],
        vec![
            "threads",
            "reopen",
            prefix,
            "40000000-0000-4000-8000-000000000001",
            "--json",
        ],
        vec!["page", "read", prefix, "--json"],
        vec!["page", "write", prefix, "--file", file, "--json"],
        // The operand refuses before the missing patch input is read.
        vec![
            "page",
            "patch",
            prefix,
            "--find-file",
            file,
            "--replace",
            "x",
            "--json",
        ],
        vec!["export", prefix, "--dir", destination, "--json"],
        vec!["retention", prefix, "42", "--json"],
        vec!["archive", prefix, "--json"],
        vec!["delete", prefix, "--yes", "--json"],
        vec!["share", "mode", prefix, "public", "--yes", "--json"],
        vec!["share", "history", prefix, "current", "--json"],
        vec!["share", "link", "ls", prefix, "--json"],
        vec![
            "share",
            "link",
            "add",
            prefix,
            "--seed-file",
            file,
            "--yes",
            "--json",
        ],
        vec![
            "share",
            "link",
            "reset",
            prefix,
            LINK,
            "--seed-file",
            file,
            "--yes",
            "--json",
        ],
        vec!["share", "link", "remove", prefix, LINK, "--json"],
        vec![
            "share",
            "member",
            "add",
            prefix,
            MEMBER,
            "viewer",
            "--sign-key",
            "invalid",
            "--enc-key",
            "invalid",
            "--yes",
            "--json",
        ],
        vec!["share", "member", "remove", prefix, MEMBER, "--json"],
        vec![
            "share", "member", "role", prefix, MEMBER, "editor", "--yes", "--json",
        ],
    ]
}
#[test]
fn page_prefix_refusals_name_candidates_and_leave_every_adapter_without_effects() {
    use tmt_colab::{keyring::Layout, store::Store};
    let pilot = Pilot::new(None);
    seed_page_with_title(&pilot, "Original title");
    let other = "10000000-1000-4000-8000-000000000002";
    let layout = Layout::open(&pilot.root.join("selected")).unwrap();
    let store = Store::open(&layout).unwrap();
    store.create_page(other).unwrap();
    store.close().unwrap();
    let database = layout.directory.join("space.db");
    let source = pilot.root.join("missing-input");
    let destination = pilot.root.join("not-exported");
    let source = source.to_str().unwrap();
    let dest = destination.to_str().unwrap();
    for action in [None, Some("archive"), Some("delete")] {
        if let Some(action) = action {
            let mut args = vec![action, other, "--json"];
            if action == "delete" {
                args.push("--yes");
            }
            pilot.call(&args);
        }
        let before = fs::read(&database).unwrap();
        for args in prefix_commands(&PAGE[..8], source, dest) {
            let result = failure(&pilot, &args, "COLAB_PAGE_AMBIGUOUS");
            assert_eq!(result["candidates"][0]["pageId"], PAGE);
            assert_eq!(result["candidates"][0]["shortId"], "10000000-0");
            assert_eq!(result["candidates"][0]["title"], "Original title");
            assert_eq!(result["candidates"][1]["pageId"], other);
            assert_eq!(result["candidates"][1]["shortId"], "10000000-1");
            assert_eq!(result["candidates"][1]["deleted"], action == Some("delete"));
            let message = result["error"]["message"].as_str().unwrap();
            assert!(
                message.starts_with("Page prefix 10000000 matches 2 pages: "),
                "{result}"
            );
            assert!(message.contains("10000000-0 (Original title)"), "{result}");
            if action == Some("delete") {
                assert_eq!(result["candidates"][1]["title"], "Deleted page");
            }
        }
        assert_eq!(fs::read(&database).unwrap(), before);
        assert!(!destination.exists());
        // A printed prefix remains resolvable even with a hidden sibling.
        assert_eq!(
            pilot.call(&["show", "10000000-0", "--json"])["page"]["pageId"],
            PAGE
        );
    }
    let before = fs::read(&database).unwrap();
    for (prefix, code) in [
        ("10000000-1", "COLAB_PAGE_DELETED"),
        (other, "COLAB_PAGE_DELETED"),
        ("ffffffff", "COLAB_PAGE_NOT_FOUND"),
        ("1000000", "COLAB_INPUT_INVALID"),
        ("10000000x", "COLAB_INPUT_INVALID"),
        ("100000000", "COLAB_INPUT_INVALID"),
        ("10000000-00Z", "COLAB_INPUT_INVALID"),
        ("../10000000", "COLAB_INPUT_INVALID"),
        (
            "00000000-0000-0000-0000-000000000000",
            "COLAB_INPUT_INVALID",
        ),
        (
            "10000000-0000-4000-8000-0000000000010",
            "COLAB_INPUT_INVALID",
        ),
    ] {
        for args in prefix_commands(prefix, source, dest) {
            let result = failure(&pilot, &args, code);
            if code == "COLAB_PAGE_DELETED" {
                assert_eq!(result["pageId"], other);
            }
        }
    }
    assert_eq!(fs::read(&database).unwrap(), before);
    assert!(!destination.exists());
}
#[test]
fn page_patch_refuses_an_unresolved_page_before_reading_stdin() {
    let pilot = Pilot::new(None);
    seed_page_with_title(&pilot, "Original title");
    for (operand, code) in [
        ("ffffffff", "COLAB_PAGE_NOT_FOUND"),
        ("../10000000", "COLAB_INPUT_INVALID"),
    ] {
        // Stdin stays open and empty: reading it first would wait out its own deadline.
        let mut child = pilot
            .command()
            .args([
                "page",
                "patch",
                operand,
                "--find-file",
                "-",
                "--replace",
                "x",
                "--json",
            ])
            .stdin(Stdio::piped())
            .stdout(Stdio::piped())
            .stderr(Stdio::piped())
            .spawn_owned()
            .unwrap();
        let input = child.stdin.take().unwrap();
        let began = Instant::now();
        let mut stdout = child.stdout.take().unwrap();
        let mut text = String::new();
        stdout.read_to_string(&mut text).unwrap();
        let status = child.wait().unwrap();
        assert!(
            began.elapsed() < Duration::from_secs(3),
            "{operand} read stdin first"
        );
        drop(input);
        assert_eq!(status.code(), Some(1));
        let result: Value = serde_json::from_str(&text).unwrap();
        assert_eq!(result["error"]["code"], code, "{result}");
    }
}
#[test]
fn page_prefix_reads_writes_exports_and_confirmations_use_the_resolved_full_id() {
    let pilot = Pilot::new(None);
    seed_page_with_title(&pilot, "Original title");
    let prefix = &PAGE[..8];
    assert_eq!(
        pilot.call(&["show", prefix, "--json"])["page"]["pageId"],
        PAGE
    );
    assert_eq!(
        pilot.call(&["retention", prefix, "--json"])["page"]["pageId"],
        PAGE
    );
    assert_eq!(
        pilot.call(&["share", "link", "ls", prefix, "--json"])["pageId"],
        PAGE
    );
    let threads = pilot.call(&["threads", prefix, "--json"]);
    assert_eq!(threads["pageId"], PAGE);
    assert_eq!(threads["threads"], json!([]));
    let read = pilot.call(&["page", "read", prefix, "--json"]);
    assert_eq!(read["pageId"], PAGE);
    let source = pilot.root.join("edit.html");
    fs::write(&source, "<h1>Edited source</h1>").unwrap();
    let written = pilot.patch_call(
        prefix,
        &[
            "--file",
            source.to_str().unwrap(),
            "--expected-revision",
            read["revision"].as_str().unwrap(),
            "--json",
        ],
    );
    assert_eq!(written["pageId"], PAGE);
    assert_eq!(
        pilot.call(&["page", "read", prefix, "--json"])["source"],
        "<h1>Edited source</h1>"
    );
    let export = pilot.call(&[
        "export",
        prefix,
        "--dir",
        pilot.root.to_str().unwrap(),
        "--json",
    ]);
    assert_eq!(export["pageId"], PAGE);
    let directory = PathBuf::from(export["directory"].as_str().unwrap());
    assert_eq!(
        fs::read_to_string(directory.join("page.html")).unwrap(),
        "<h1>Edited source</h1>"
    );
    let manifest: Value =
        serde_json::from_slice(&fs::read(directory.join("manifest.json")).unwrap()).unwrap();
    assert_eq!(manifest["pageId"], PAGE);
    let database = pilot.root.join("selected/colab/space.db");
    let before = fs::read(&database).unwrap();
    for (args, consequence, action) in [
        (
            vec!["delete", prefix],
            format!("Deleting page {PAGE} is permanent;"),
            "delete",
        ),
        (
            vec!["share", "mode", prefix, "public"],
            format!("Making page {PAGE} public lets anyone with the link read it,"),
            "make it public",
        ),
        (
            vec!["share", "link", "add", prefix],
            format!("Adding a read-only link to page {PAGE} lets anyone who has it read the page,"),
            "add the link",
        ),
        (
            vec!["share", "link", "add", prefix, "--role", "commenter"],
            format!(
                "Adding a commenting link to page {PAGE} lets anyone who has it read and comment on the page,"
            ),
            "add the link",
        ),
        (
            vec!["share", "link", "add", prefix, "--role", "editor"],
            format!(
                "Adding an editing link to page {PAGE} lets anyone who has it read and edit the page,"
            ),
            "add the link",
        ),
    ] {
        let mut json_args = args.clone();
        json_args.push("--json");
        let result = confirmation_required(&pilot, &json_args, &consequence, action);
        assert_eq!(result["pageId"], PAGE);
        assert!(result["error"]["message"].as_str().unwrap().contains(PAGE));
        let human = pilot.command().args(args).output().unwrap();
        assert!(!human.status.success());
        assert!(String::from_utf8_lossy(&human.stderr).contains(PAGE));
    }
    assert_eq!(fs::read(&database).unwrap(), before);
    let mode = pilot.call(&["share", "mode", prefix, "link", "--yes", "--json"]);
    assert_eq!(mode["pageId"], PAGE);
    assert_eq!(
        pilot.call(&["show", PAGE, "--json"])["page"]["sharing"],
        "link"
    );
    let link = pilot.call(&["share", "link", "add", prefix, "--yes", "--json"]);
    assert_eq!(link["pageId"], PAGE);
    assert!(link["readerPath"].as_str().unwrap().contains(PAGE));
    assert!(
        link["readerPath"]
            .as_str()
            .unwrap()
            .ends_with("&role=viewer")
    );
    // The role is chosen at add and a reset keeps it; an unknown role is refused before any effect.
    let editor = pilot.call(&[
        "share", "link", "add", prefix, "--role", "editor", "--yes", "--json",
    ]);
    assert!(
        editor["readerPath"]
            .as_str()
            .unwrap()
            .ends_with("&role=editor")
    );
    let reset = pilot.call(&[
        "share",
        "link",
        "reset",
        prefix,
        editor["linkId"].as_str().unwrap(),
        "--yes",
        "--json",
    ]);
    assert!(
        reset["readerPath"]
            .as_str()
            .unwrap()
            .ends_with("&role=editor")
    );
    assert_ne!(reset["linkId"], editor["linkId"]);
    let refused = pilot
        .command()
        .args(["share", "link", "add", prefix, "--role", "owner", "--yes"])
        .output()
        .unwrap();
    assert!(!refused.status.success());
    let links = pilot.call(&["share", "link", "ls", prefix, "--json"]);
    let roles = |wanted: &str| {
        links["links"]
            .as_array()
            .unwrap()
            .iter()
            .filter(|row| row["role"] == wanted && row["revoked"] != true)
            .count()
    };
    assert_eq!((roles("viewer"), roles("editor")), (1, 1), "{links}");
    let human = pilot.command().args(["archive", prefix]).output().unwrap();
    assert!(human.status.success(), "{human:?}");
    assert!(String::from_utf8_lossy(&human.stdout).contains(PAGE));
    assert_eq!(
        pilot.call(&["show", PAGE, "--json"])["page"]["archived"],
        true
    );
}
#[test]
fn page_prefix_help_is_shared_by_every_page_operand() {
    let pilot = Pilot::new(None);
    for args in prefix_commands(&PAGE[..8], "input", "destination") {
        let end = args.iter().position(|arg| *arg == &PAGE[..8]).unwrap();
        let help = pilot
            .command()
            .args(&args[..end])
            .arg("--help")
            .output()
            .unwrap();
        assert!(help.status.success(), "{help:?}");
        let help = String::from_utf8(help.stdout).unwrap();
        assert!(
            help.contains("unique lowercase UUID prefix") && help.contains("at least 8 characters"),
            "{help}"
        );
    }
}
#[test]
fn unreadable_settings_never_fail_a_committed_page_create_or_a_ready_serve() {
    let pilot = Pilot::new(None);
    pilot.opener(0);
    // A directory where the file belongs: unreadable, and not something this command may fix.
    let colab = pilot.root.join("selected/colab");
    fs::create_dir_all(&colab).unwrap();
    fs::set_permissions(&colab, fs::Permissions::from_mode(0o700)).unwrap();
    fs::create_dir(colab.join("settings.json")).unwrap();
    let out = pilot
        .command()
        .env(
            "TMT_EXECUTABLE",
            pilot.creation_core(Some(CREATION_DOOR), None),
        )
        .args([
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Kept",
            "--layout",
            "column",
            "--open",
        ])
        .output()
        .unwrap();
    assert!(out.status.success(), "{out:?}");
    let text = String::from_utf8_lossy(&out.stdout);
    assert!(
        text.contains("PAGE CREATED") && text.contains("Kept"),
        "{text}"
    );
    let stderr = String::from_utf8_lossy(&out.stderr);
    assert!(
        stderr.contains("settings.json could not be read"),
        "{stderr}"
    );
    // The page exists exactly once: a failure after the commit would have invited a duplicate.
    assert_eq!(
        pilot.call(&["ls", "--json"])["pages"]
            .as_array()
            .unwrap()
            .len(),
        1
    );
    pilot.assert_creation_acquisitions(1);
    // Serve is just as unaffected, and `--open` still works with the defaults.
    let mut serving = Serving::start(
        &pilot,
        pilot.remote_core(Some(DOOR), Serve::Fail),
        &["--open"],
    );
    let warning = Serving::wait_for(&serving.err, "settings.json could not be read");
    assert!(warning.contains("warning:"), "{warning}");
    Serving::wait_for(&serving.out, "opened in your browser");
    assert!(serving.running());
    serving.stop(Signal::SIGTERM);
}
/// Runs `during` while a setter is in the middle of its update: it holds the shared document lock
/// and the file is replaced only when it returns, as a running `tmt colab settings` would.
fn while_a_setter_holds_the_document(pilot: &Pilot, during: impl FnOnce()) {
    let colab = pilot.root.join("selected/colab");
    let document = tmt_extension_state::Document::new(
        &pilot.root.join("selected").canonicalize().unwrap(),
        &colab.join("settings.json"),
        4096,
        "tmt colab settings",
    )
    .unwrap();
    let mut during = Some(during);
    document
        .update(|current| {
            (during.take().unwrap())();
            Ok::<_, std::convert::Infallible>(current.unwrap_or(b"{}").to_vec())
        })
        .unwrap();
}
fn settings_json(pilot: &Pilot) -> Value {
    serde_json::from_slice(&fs::read(pilot.root.join("selected/colab/settings.json")).unwrap())
        .unwrap()
}
#[test]
fn reading_settings_does_not_wait_for_a_setter_and_sees_the_whole_old_file() {
    let pilot = Pilot::new(None);
    pilot.call(&["settings", "open", "off", "--json"]);
    while_a_setter_holds_the_document(&pilot, || {
        // The file is replaced whole at the end of an update, so a reader needs no lock.
        let started = Instant::now();
        let out = pilot
            .command()
            .args(["settings", "--json"])
            .output()
            .unwrap();
        assert!(out.status.success(), "{out:?}");
        assert!(
            started.elapsed() < Duration::from_secs(4),
            "the reader waited"
        );
        assert_eq!(
            serde_json::from_slice::<Value>(&out.stdout).unwrap(),
            json!({"open":false,"source":"settings.json","pageExpiryDays":180,"agentPages":true})
        );
    });
}
#[test]
fn a_setter_waits_for_another_update_and_both_changes_survive() {
    let pilot = Pilot::new(None);
    pilot.call(&["settings", "open", "off", "--json"]);
    let mut setter = None;
    while_a_setter_holds_the_document(&pilot, || {
        let mut child = pilot
            .command()
            .args(["settings", "page-expiry", "90", "--json"])
            .stdout(Stdio::piped())
            .spawn_owned()
            .unwrap();
        thread::sleep(Duration::from_millis(400));
        assert!(
            child.try_wait().unwrap().is_none(),
            "the setter did not wait for the document lock"
        );
        setter = Some(child);
    });
    let out = setter.unwrap().wait_with_output().unwrap();
    assert!(out.status.success(), "{out:?}");
    assert_eq!(
        serde_json::from_slice::<Value>(&out.stdout).unwrap(),
        json!({"open":false,"source":"settings.json","pageExpiryDays":90,"agentPages":true})
    );
}
#[test]
fn a_setter_that_waits_out_the_shared_bound_names_the_file_and_the_exact_retry() {
    let pilot = Pilot::new(None);
    pilot.call(&["settings", "open", "off", "--json"]);
    let before = fs::read(pilot.root.join("selected/colab/settings.json")).unwrap();
    let mut refused = None;
    while_a_setter_holds_the_document(&pilot, || {
        let started = Instant::now();
        let mut child = pilot
            .command()
            .args(["settings", "open", "on"])
            .stderr(Stdio::piped())
            .spawn_owned()
            .unwrap();
        // The shared document wait is five seconds; hold a little past it.
        while child.try_wait().unwrap().is_none() && started.elapsed() < Duration::from_secs(12) {
            thread::sleep(Duration::from_millis(50));
        }
        refused = Some((child.wait_with_output().unwrap(), started.elapsed()));
    });
    let (out, waited) = refused.unwrap();
    assert!(!out.status.success(), "{out:?}");
    assert!(
        waited >= Duration::from_secs(5) && waited < Duration::from_secs(10),
        "{waited:?}"
    );
    let stderr = String::from_utf8_lossy(&out.stderr);
    assert!(
        stderr.contains("settings.json") && stderr.contains("Retry: tmt colab settings open on"),
        "{stderr}"
    );
    assert_eq!(
        fs::read(pilot.root.join("selected/colab/settings.json")).unwrap(),
        before,
        "a refused change wrote the file"
    );
}
#[test]
fn concurrent_setters_each_keep_their_change() {
    let pilot = Pilot::new(None);
    pilot.call(&["settings", "open", "off", "--json"]);
    // Each setter owns a different key, so every change must survive the others.
    let setters: Vec<_> = [
        vec!["settings", "open", "on"],
        vec!["settings", "page-expiry", "90"],
    ]
    .into_iter()
    .map(|args| {
        pilot
            .command()
            .args(args)
            .stdout(Stdio::null())
            .stderr(Stdio::piped())
            .spawn_owned()
            .unwrap()
    })
    .collect();
    for setter in setters {
        let out = setter.wait_with_output().unwrap();
        assert!(out.status.success(), "{out:?}");
    }
    let saved = settings_json(&pilot);
    assert_eq!(saved["open"], true, "{saved}");
    assert_eq!(saved["pageExpiry"], 90, "{saved}");
}
#[test]
fn a_setter_that_died_before_its_rename_leaves_the_old_file_whole_and_the_next_one_recovers() {
    let pilot = Pilot::new(None);
    pilot.call(&["settings", "open", "off", "--json"]);
    // What a setter killed between staging and rename leaves beside the file.
    let staging = pilot.root.join("selected/colab/.settings.json.tmt-staging");
    fs::write(&staging, r#"{"open":true,"half":"#).unwrap();
    fs::set_permissions(&staging, fs::Permissions::from_mode(0o600)).unwrap();
    assert_eq!(
        pilot.call(&["settings", "--json"])["open"],
        false,
        "a reader saw the staged bytes"
    );
    assert_eq!(
        pilot.call(&["settings", "page-expiry", "90", "--json"])["pageExpiryDays"],
        90
    );
    assert!(
        !staging.exists(),
        "the next setter did not recover the staging file"
    );
    let saved = settings_json(&pilot);
    assert_eq!(
        (saved["open"].clone(), saved["pageExpiry"].clone()),
        (json!(false), json!(90))
    );
}
#[test]
fn a_settings_file_past_its_bound_reads_as_the_defaults_and_a_setter_does_not_replace_it() {
    let pilot = Pilot::new(None);
    pilot.call(&["settings", "open", "off", "--json"]);
    let file = pilot.root.join("selected/colab/settings.json");
    let foreign = format!(r#"{{"open":false,"note":"{}"}}"#, "x".repeat(5000));
    fs::write(&file, &foreign).unwrap();
    let out = pilot.command().arg("settings").output().unwrap();
    assert!(out.status.success(), "{out:?}");
    assert!(String::from_utf8_lossy(&out.stdout).contains("on (default)"));
    assert!(String::from_utf8_lossy(&out.stderr).contains("settings.json could not be read"));
    let out = pilot
        .command()
        .args(["settings", "open", "on"])
        .output()
        .unwrap();
    assert!(!out.status.success(), "{out:?}");
    assert!(
        String::from_utf8_lossy(&out.stderr).contains("exceeds its byte bound"),
        "{}",
        String::from_utf8_lossy(&out.stderr)
    );
    assert_eq!(
        fs::read_to_string(&file).unwrap(),
        foreign,
        "the file was replaced"
    );
}
const OUTDATED_ENVELOPE: &str = r#"!{"error":{"code":"REMOTE_SERVE_OUTDATED","message":"The running serve is older; stop it by hand."}}"#;
const OTHER_ENVELOPE: &str =
    r#"!{"error":{"code":"REMOTE_CORE_UNAVAILABLE","message":"Core did not answer."}}"#;
#[test]
fn an_error_envelope_from_remote_is_shown_as_it_is_and_never_starts_a_second_door() {
    for (envelope, shown) in [
        (
            OUTDATED_ENVELOPE,
            "The running Remote serve is older than this Colab. Stop it with Ctrl-C in its terminal, then run tmt colab serve.",
        ),
        (OTHER_ENVELOPE, "Core did not answer."),
    ] {
        let pilot = Pilot::new(None);
        // `Serve::Hold` would answer with a door: reaching it would turn the refusal into a start.
        let mut serving = Serving::start(
            &pilot,
            pilot.remote_core(Some(envelope), Serve::Hold),
            &["--json"],
        );
        let ready = serving.ready();
        assert_eq!(ready["door"], "unavailable", "{ready}");
        assert_eq!(ready["warning"], shown);
        assert!(
            !ready["warning"]
                .as_str()
                .unwrap()
                .contains("extension install")
        );
        assert!(serving.running());
        serving.stop(Signal::SIGTERM);
        assert!(
            !pilot.root.join("serve.calls").exists(),
            "serve was started"
        );
        assert!(!pilot.root.join("serve.pid").exists());
    }
}
#[test]
fn page_commands_say_why_there_is_no_link_when_remote_answers_with_an_error() {
    let pilot = Pilot::new(None);
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Notes",
        "--layout",
        "column",
        "--json",
    ]);
    let page = created["pageId"].as_str().unwrap();
    let human = |envelope: &str, args: &[&str]| {
        let out = pilot
            .command()
            .env(
                "TMT_EXECUTABLE",
                pilot.remote_core(Some(envelope), Serve::Fail),
            )
            .args(args)
            .output()
            .unwrap();
        assert!(out.status.success(), "{out:?}");
        String::from_utf8(out.stdout).unwrap()
    };
    for args in [vec!["show", page], vec!["ls"]] {
        let text = human(OUTDATED_ENVELOPE, &args);
        assert!(text.contains("older than this Colab"), "{args:?}: {text}");
        assert!(
            text.contains("Stop it with Ctrl-C in its terminal"),
            "{text}"
        );
        assert!(
            !text.contains("extension install") && !text.contains("tmt remote serve"),
            "{text}"
        );
        let text = human(OTHER_ENVELOPE, &args);
        assert!(text.contains("Core did not answer."), "{args:?}: {text}");
    }
    pilot.opener(0);
    let mut acquisitions = 0;
    for envelope in [OUTDATED_ENVELOPE, OTHER_ENVELOPE] {
        let core = pilot.creation_core(Some(envelope), None);
        let out = pilot
            .command()
            .env("TMT_EXECUTABLE", &core)
            .args([
                "page",
                "create",
                "--html",
                "--reason",
                "Exercise the HTML source path",
                "--title",
                "Refused link",
                "--layout",
                "column",
                "--open",
            ])
            .output()
            .unwrap();
        acquisitions += 1;
        pilot.assert_creation_acquisitions(acquisitions);
        assert!(out.status.success(), "{out:?}");
        assert!(out.stderr.is_empty());
        let text = String::from_utf8(out.stdout).unwrap();
        assert!(text.contains("PAGE CREATED"), "{text}");
        assert!(text.contains("/p/"), "{text}");
        assert!(
            text.contains("Remote link unavailable from the creation snapshot"),
            "{text}"
        );
        for forbidden in [
            "older than",
            "outdated",
            "Stop",
            "stop",
            "restart",
            "install",
            "upgrade",
            "pair",
            "tmt remote serve",
            "tmt colab serve",
        ] {
            assert!(!text.contains(forbidden), "{text}");
        }
        let out = pilot
            .command()
            .env("TMT_EXECUTABLE", &core)
            .args([
                "page",
                "create",
                "--html",
                "--reason",
                "Exercise the HTML source path",
                "--title",
                "Refused JSON link",
                "--layout",
                "column",
                "--open",
                "--json",
            ])
            .output()
            .unwrap();
        acquisitions += 1;
        pilot.assert_creation_acquisitions(acquisitions);
        assert!(out.status.success(), "{out:?}");
        assert!(out.stderr.is_empty());
        let created: Value = serde_json::from_slice(&out.stdout).unwrap();
        assert!(created["link"].is_null());
        assert!(created["shortLink"].is_null());
        assert!(created["paired"].is_null());
        assert_eq!(created["next"], json!([]));
        let read = pilot.call(&[
            "page",
            "read",
            created["pageId"].as_str().unwrap(),
            "--json",
        ]);
        assert_eq!(read["source"], "");
        assert!(read.get("creationRecipient").is_none());
    }
    pilot.assert_creation_acquisitions(4);
    assert!(
        pilot
            .creation_calls()
            .iter()
            .all(|call| call == "remote status --machine --json")
    );
    assert!(pilot.opened().is_empty());
    assert!(!pilot.root.join("serve.calls").exists());
    assert!(!pilot.root.join("serve.pid").exists());
    let pages = pilot.call(&["ls", "--json"]);
    assert_eq!(pages["pages"].as_array().unwrap().len(), 5);
    for page in pages["pages"].as_array().unwrap() {
        let read = pilot.call(&["page", "read", page["pageId"].as_str().unwrap(), "--json"]);
        assert_eq!(read["source"], "");
        assert!(read.get("creationRecipient").is_none());
    }
}
#[test]
fn serve_says_the_outdated_instruction_once_in_the_warning_and_points_at_it_in_the_row() {
    let pilot = Pilot::new(None);
    pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Kept",
        "--layout",
        "column",
        "--json",
    ]);
    let mut serving = Serving::start(
        &pilot,
        pilot.remote_core(Some(OUTDATED_ENVELOPE), Serve::Fail),
        &[],
    );
    let warning = Serving::wait_for(&serving.err, "older than this Colab");
    let text = Serving::wait_for(&serving.out, "open");
    assert!(
        text.contains("(Remote serve is outdated; see warning)"),
        "{text}"
    );
    assert!(!text.contains("older than this Colab"), "{text}");
    assert!(
        warning.contains("Stop it with Ctrl-C in its terminal"),
        "{warning}"
    );
    serving.stop(Signal::SIGTERM);
}

#[test]
fn skill_is_exact_embedded_bytes_after_relocation_without_core_or_state() {
    let pilot = Pilot::new(None);
    let relocated = pilot.root.join("relocated-colab");
    let binary = fs::read(BINARY).unwrap();
    let mode = fs::metadata(BINARY).unwrap().permissions().mode() & 0o777;
    tmt_test_support::write_executable(&relocated, &binary, mode).unwrap();
    assert_eq!(fs::read(&relocated).unwrap(), binary);
    assert_eq!(
        fs::metadata(&relocated).unwrap().permissions().mode() & 0o777,
        mode
    );
    fs::remove_file(pilot.root.join("core")).unwrap();
    fs::remove_file(pilot.root.join("publisher")).unwrap();
    let invoke = |args: &[&str]| {
        Command::new(&relocated)
            .env_clear()
            .env("HOME", &pilot.root)
            .env("XDG_CONFIG_HOME", pilot.root.join("config"))
            .env("XDG_DATA_HOME", pilot.root.join("data"))
            .env("XDG_STATE_HOME", pilot.root.join("state"))
            .env("XDG_CACHE_HOME", pilot.root.join("cache"))
            .env("TMT_EXECUTABLE", pilot.root.join("missing-core"))
            .env("PATH", "")
            .current_dir(&pilot.root)
            .args(args)
            .output()
            .unwrap()
    };
    let output = invoke(&["skill"]);
    assert!(output.status.success(), "{output:?}");
    assert!(output.stderr.is_empty());
    assert_eq!(
        output.stdout,
        include_bytes!("../../../skills/tmt-colab/SKILL.md")
    );
    let skill = std::str::from_utf8(&output.stdout).unwrap();
    assert!(output.stdout.len() <= 10_400);
    for (name, expected) in [
        (
            "attachments",
            include_bytes!("../../../skills/tmt-colab/references/attachments.md").as_slice(),
        ),
        (
            "legacy-html",
            include_bytes!("../../../skills/tmt-colab/references/legacy-html.md").as_slice(),
        ),
        (
            "questions",
            include_bytes!("../../../skills/tmt-colab/references/questions.md").as_slice(),
        ),
        (
            "reading",
            include_bytes!("../../../skills/tmt-colab/references/reading.md").as_slice(),
        ),
        (
            "reviews",
            include_bytes!("../../../skills/tmt-colab/references/reviews.md").as_slice(),
        ),
        (
            "links",
            include_bytes!("../../../skills/tmt-colab/references/links.md").as_slice(),
        ),
        (
            "page-style",
            include_bytes!("../../../skills/tmt-colab/references/page-style.md").as_slice(),
        ),
        (
            "editing",
            include_bytes!("../../../skills/tmt-colab/references/editing.md").as_slice(),
        ),
        (
            "layout",
            include_bytes!("../../../skills/tmt-colab/references/layout.md").as_slice(),
        ),
        (
            "components",
            include_bytes!("../../../skills/tmt-colab/references/components.md").as_slice(),
        ),
        (
            "dashboard",
            include_bytes!("../../../skills/tmt-colab/references/dashboard.md").as_slice(),
        ),
        (
            "work",
            include_bytes!("../../../skills/tmt-colab/references/work.md").as_slice(),
        ),
        (
            "runtime",
            include_bytes!("../../../skills/tmt-colab/references/runtime.md").as_slice(),
        ),
        (
            "templates",
            include_bytes!("../../../skills/tmt-colab/references/templates.md").as_slice(),
        ),
        (
            "composition",
            include_bytes!("../../../skills/tmt-colab/references/composition.md").as_slice(),
        ),
    ] {
        let reference = invoke(&["skill", name]);
        assert!(reference.status.success(), "{reference:?}");
        assert!(reference.stderr.is_empty());
        assert_eq!(reference.stdout, expected, "reference {name}");
        assert!(skill.contains(&format!("references/{name}.md")));
        assert!(skill.contains(&format!("tmt colab skill {name}")));
    }
    for name in [
        "unknown",
        "message-files",
        "proposals",
        "../page-style",
        "references/links.md",
        "/tmp/proposals",
    ] {
        let refused = invoke(&["skill", name]);
        assert!(!refused.status.success(), "{name}");
        assert!(refused.stdout.is_empty());
        let message = String::from_utf8(refused.stderr).unwrap();
        for valid in [
            "links",
            "page-style",
            "questions",
            "reviews",
            "attachments",
            "editing",
            "layout",
            "components",
            "work",
        ] {
            assert!(message.contains(valid), "{message}");
        }
    }
    let refused = invoke(&["skill", "unknown", "--json"]);
    assert!(!refused.status.success());
    let error: Value = serde_json::from_slice(&refused.stdout).unwrap();
    assert_eq!(error["error"]["code"], "COLAB_INPUT_INVALID");
    assert!(skill.lines().count() <= 500);
    for args in [["skill", "--help"], ["help", "skill"]] {
        let help = invoke(&args);
        assert!(help.status.success(), "{help:?}");
        assert!(
            String::from_utf8(help.stdout)
                .unwrap()
                .contains("tmt colab skill")
        );
        assert!(help.stderr.is_empty());
    }
    let unsupported = invoke(&["skill", "--json"]);
    assert!(!unsupported.status.success());
    assert_eq!(
        serde_json::from_slice::<Value>(&unsupported.stdout).unwrap()["error"]["code"],
        "COLAB_INPUT_INVALID"
    );
    // Only the copied executable exists: pure guidance neither discovers core nor initializes state.
    assert_eq!(fs::read_dir(&pilot.root).unwrap().count(), 1);
}

/// #3708: execute the shipped reference, not a second hand-copied command list.
/// The comment after the starter's `</style>` in the page-style reference (#4311): the question
/// group and the reading anchor an agent copies, which the skill's "Ask and flag" step points to.
fn starter_examples() -> (&'static str, &'static str) {
    let reference = include_str!("../../../skills/tmt-colab/references/page-style.md");
    let comment = reference
        .split("<!-- Examples to copy")
        .nth(1)
        .expect("the starter holds its examples")
        .split("\n-->")
        .next()
        .unwrap();
    let questions_at = comment.find("<tmt-questions").expect("the question group");
    let read_at = comment.find("<tmt-read").expect("the reading anchor");
    assert!(questions_at < read_at, "the group comes first");
    (
        comment[questions_at..read_at].trim_end(),
        comment[read_at..].trim_end(),
    )
}
#[test]
fn the_starters_question_and_reading_examples_pass_the_check_and_publish_as_written() {
    let (questions, read) = starter_examples();
    let pilot = Pilot::new(None);
    let page = format!("<div>\n{questions}\n</div>\n<div>\n{read}\n</div>\n");
    let file = pilot.root.join("ask-and-flag.html");
    fs::write(&file, &page).unwrap();
    let path = file.to_str().unwrap();
    let report = pilot.call(&["page", "check", path, "--json"]);
    assert_eq!(report["ok"], true, "{report}");
    assert_eq!(report["findings"], json!([]));
    assert_eq!(report["questions"], json!({"admitted": 1, "ignored": 0}));
    assert_eq!(report["readings"], json!({"admitted": 1, "ignored": 0}));
    // The skill's own flow: an empty page, then an anchored patch fenced by its revision.
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Ask and flag",
        "--layout",
        "column",
        "--json",
    ]);
    let id = created["pageId"].as_str().unwrap();
    fs::write(
        pilot.root.join("selected-identity"),
        json!({"identity":{"id":"50000000-0000-1000-8000-000000000001","name":"Your agent name"}})
            .to_string(),
    )
    .unwrap();
    pilot.call(&[
        "question",
        "add",
        id,
        "--id",
        "10000000-0000-4000-8000-000000000001",
        "--agent",
        "Your agent name",
        "--title",
        "Which option?",
        "--group",
        "20000000-0000-4000-8000-000000000001",
        "--json",
    ]);
    let empty = pilot.call(&["page", "read", id, "--json"]);
    let written = pilot.patch_call(
        id,
        &[
            "--file",
            path,
            "--expected-revision",
            empty["revision"].as_str().unwrap(),
            "--json",
        ],
    );
    assert_eq!(written["warnings"], json!([]), "{written}");
    assert_eq!(pilot.call(&["page", "read", id, "--json"])["source"], page);
}
#[test]
fn a_grouped_question_inside_a_question_wrapper_is_the_check_refusal_the_skill_names() {
    let (questions, _) = starter_examples();
    let pilot = Pilot::new(None);
    // The wrapper's own question, now also carrying `data-group`.
    let page = questions.replacen(
        "<tmt-question ",
        "<tmt-question data-group=\"20000000-0000-4000-8000-000000000002\" ",
        1,
    );
    assert_ne!(page, questions);
    let file = pilot.root.join("grouped.html");
    fs::write(&file, &page).unwrap();
    let output = pilot
        .command()
        .args(["page", "check", file.to_str().unwrap(), "--json"])
        .output()
        .unwrap();
    assert_eq!(output.status.code(), Some(1), "{output:?}");
    let report: Value = serde_json::from_slice(&output.stdout).unwrap();
    let codes: Vec<String> = finding_codes(&report["findings"])
        .into_iter()
        .map(|(code, _)| code)
        .collect();
    assert!(
        codes.iter().any(|code| code == "question-group-conflict"),
        "{codes:?}"
    );
}
#[test]
fn the_starters_examples_are_inert_in_a_created_page_and_create_no_question_or_reading() {
    let reference = include_str!("../../../skills/tmt-colab/references/page-style.md");
    let starter = reference
        .split("<!-- BEGIN generated page style -->")
        .nth(1)
        .and_then(|region| region.split("```html\n").nth(1))
        .and_then(|block| block.split("```").next())
        .expect("the generated starter");
    let (questions, read) = starter_examples();
    assert!(starter.contains(questions) && starter.contains(read));
    let pilot = Pilot::new(None);
    // A page started from the bare starter, comment included, as the skill tells an agent to.
    let page = format!("{starter}<section>\n  <h2>Summary</h2>\n  <p>Text.</p>\n</section>\n");
    let file = pilot.root.join("from-starter.html");
    fs::write(&file, &page).unwrap();
    let path = file.to_str().unwrap();
    let report = pilot.call(&["page", "check", path, "--json"]);
    assert_eq!(report["ok"], true, "{report}");
    assert_eq!(report["findings"], json!([]));
    assert_eq!(report["questions"], json!({"admitted": 0, "ignored": 0}));
    assert_eq!(report["readings"], json!({"admitted": 0, "ignored": 0}));
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "From the starter",
        "--layout",
        "column",
        "--file",
        path,
        "--json",
    ]);
    assert_eq!(created["warnings"], json!([]), "{created}");
    let id = created["pageId"].as_str().unwrap();
    assert_eq!(pilot.call(&["page", "read", id, "--json"])["source"], page);
    // No answer group or reading thread exists for it.
    assert_eq!(pilot.call(&["threads", id, "--json"])["threads"], json!([]));
}
#[test]
fn dashboard_skill_examples_publish_the_documented_data_without_changing_the_source() {
    let pilot = Pilot::new(None);
    let reading = "30000000-0000-4000-8000-000000000001";
    let source = format!(
        "<h1 id=\"plan\">Source</h1><tmt-read data-id=\"{reading}\" data-agent=\"ada\" data-why=\"Read first\"><h2 data-title>Plan</h2><p>Source text</p></tmt-read>"
    );
    fs::write(pilot.root.join("source.html"), &source).unwrap();
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Source",
        "--layout",
        "column",
        "--file",
        "source.html",
        "--no-open",
        "--json",
    ]);
    let source_id = created["pageId"].as_str().unwrap();
    let mut source_before = Value::Null;
    let reference = include_str!("../../../skills/tmt-colab/references/dashboard.md");
    let mut dashboard_id = String::new();
    let mut commands = Vec::new();
    let mut first_revision = String::new();
    let first = "10000000-0000-4000-8000-000000000001";
    let second = "10000000-0000-4000-8000-000000000002";
    // Fences are deliberately literal single-line commands and JSON, without a shell interpreter.
    for block in reference.split("```").skip(1).step_by(2) {
        let (language, sample) = block.split_once('\n').unwrap();
        if language == "json" {
            let body = sample
                .replace("SOURCE", source_id)
                .replace("READING", reading);
            let _: Value = serde_json::from_str(&body).unwrap();
            fs::write(pilot.root.join("action.json"), body).unwrap();
            continue;
        }
        assert_eq!(language, "sh");
        for line in sample.lines().filter(|line| !line.is_empty()) {
            let revision = if dashboard_id.is_empty() {
                String::new()
            } else {
                pilot.call(&["dashboard", "read", &dashboard_id, "--json"])["revision"]
                    .as_str()
                    .unwrap()
                    .to_owned()
            };
            let line = line
                .replace("DASHBOARD", &dashboard_id)
                .replace("REVISION", &revision);
            let words: Vec<_> = line.split_whitespace().collect();
            assert_eq!(&words[..3], &["tmt", "colab", "dashboard"]);
            let command = words[3];
            commands.push(command.to_owned());
            let result = pilot.call(&words[2..]);
            if command == "create" {
                dashboard_id = result["pageId"].as_str().unwrap().to_owned();
                assert_eq!(result["opened"], false);
                // Creating a dashboard advances the space membership head used by source revisions.
                source_before = pilot.call(&["page", "read", source_id, "--json"]);
            }
            let view = pilot.call(&["dashboard", "read", &dashboard_id, "--json"]);
            assert_eq!(view["pageType"], "shell");
            match command {
                "read" => {
                    first_revision = view["revision"].as_str().unwrap().to_owned();
                    assert_eq!(view["shell"], json!({"version":1,"items":{},"order":[]}));
                }
                "item-add" => assert_eq!(
                    view["shell"]["items"][first],
                    json!({"kind":"page","pageId":source_id,"note":"Start here","audience":"Ben"})
                ),
                "reading-suggest" => assert_eq!(
                    view["shell"]["items"][second],
                    json!({"kind":"reading","pageId":source_id,"readingId":reading})
                ),
                "item-move" => assert_eq!(view["shell"]["order"], json!([second, first])),
                "item-set" => assert_eq!(
                    view["shell"]["items"][first],
                    json!({"kind":"anchor","pageId":source_id,"anchor":"plan"})
                ),
                "summary-set" => {
                    assert_eq!(view["shell"]["summary"]["line1"], "Release plan");
                    assert_eq!(view["shell"]["summary"]["line2"], "Read before the release");
                    assert!(
                        view["shell"]["summary"]["attribution"]["timeMs"]
                            .as_u64()
                            .unwrap()
                            > 0
                    );
                }
                "summary-clear" => assert!(view["shell"].get("summary").is_none()),
                "item-remove" => {
                    assert!(view["shell"]["items"].get(first).is_none());
                    assert_eq!(view["shell"]["order"], json!([second]));
                }
                "create" => (),
                other => panic!("unverified documented command: {other}"),
            }
        }
    }
    assert_eq!(
        commands,
        [
            "create",
            "read",
            "item-add",
            "reading-suggest",
            "item-move",
            "item-set",
            "summary-set",
            "summary-clear",
            "item-remove"
        ]
    );
    let before = pilot.call(&["dashboard", "read", &dashboard_id, "--json"]);
    let revision = before["revision"].as_str().unwrap();
    fs::write(
        pilot.root.join("action.json"),
        json!({"itemId":second,"layout":"wide"}).to_string(),
    )
    .unwrap();
    failure(
        &pilot,
        &[
            "dashboard",
            "item-remove",
            &dashboard_id,
            "--expected-revision",
            revision,
            "--file",
            "action.json",
            "--json",
        ],
        "COLAB_INPUT_INVALID",
    );
    fs::write(
        pilot.root.join("action.json"),
        json!({"itemId":second}).to_string(),
    )
    .unwrap();
    failure(
        &pilot,
        &[
            "dashboard",
            "item-remove",
            &dashboard_id,
            "--expected-revision",
            &first_revision,
            "--file",
            "action.json",
            "--json",
        ],
        "COLAB_STALE_BASE",
    );
    assert_eq!(
        pilot.call(&["dashboard", "read", &dashboard_id, "--json"]),
        before
    );
    let cleared = pilot.call(&[
        "dashboard",
        "summary-clear",
        &dashboard_id,
        "--expected-revision",
        revision,
        "--json",
    ]);
    assert_eq!(cleared["changed"], false);
    let source_after = pilot.call(&["page", "read", source_id, "--json"]);
    assert_eq!(source_after["source"], source);
    assert_eq!(source_after["revision"], source_before["revision"]);
    assert!(pilot.opened().is_empty());
}

/// #3927: a markup sample the layout, component and runtime references teach must be markup `page check`
/// accepts, or an agent that copies it publishes a page the check then refuses.
#[test]
fn every_html_sample_in_the_layout_component_and_runtime_references_passes_page_check() {
    let pilot = Pilot::new(None);
    let mut checked = 0;
    for (name, text) in [
        (
            "layout.md",
            include_str!("../../../skills/tmt-colab/references/layout.md"),
        ),
        (
            "components.md",
            include_str!("../../../skills/tmt-colab/references/components.md"),
        ),
        (
            "runtime.md",
            include_str!("../../../skills/tmt-colab/references/runtime.md"),
        ),
    ] {
        for (index, block) in text.split("```html\n").skip(1).enumerate() {
            let sample = block.split("```").next().unwrap();
            let file = pilot.root.join(format!("{name}-{index}.html"));
            fs::write(&file, sample).unwrap();
            let report = pilot.call(&["page", "check", file.to_str().unwrap(), "--json"]);
            assert_eq!(report["ok"], true, "{name} sample {index}: {report}");
            assert_eq!(report["findings"], json!([]), "{name} sample {index}");
            checked += 1;
        }
    }
    // components.md has one sample per component; a parse that finds none proves nothing.
    assert!(checked >= 11, "only {checked} samples found");
}

/// #2842: the shipped skill teaches only flags the CLI ships, so guidance and `--help` cannot drift
/// apart unnoticed. Help is pure clap output and needs no state. The error codes it names are
/// checked against the contract by the Colab app tests (`ask.test.ts`), which need no binary.
#[test]
fn the_skill_and_its_editing_reference_name_only_flags_the_cli_ships() {
    let help = |args: &[&str]| -> String {
        let output = Command::new(BINARY)
            .env_clear()
            .args(args)
            .arg("--help")
            .output()
            .unwrap();
        assert!(output.status.success(), "{args:?}: {output:?}");
        String::from_utf8(output.stdout).unwrap()
    };
    let editing = [
        "page read",
        "page write",
        "page patch",
        "page lock",
        "page unlock",
        "page compact",
        "page reclaim",
        "export",
        "page create",
        // The editing reference names the icon beside the title (#6997).
        "page icon",
    ]
    .map(|name| (name, help(&name.split(' ').collect::<Vec<_>>())));
    let sources = [
        (
            "SKILL.md",
            include_str!("../../../skills/tmt-colab/SKILL.md"),
        ),
        (
            "editing.md",
            include_str!("../../../skills/tmt-colab/references/editing.md"),
        ),
    ];
    for (name, text) in sources {
        // A command line in a fenced block that names a page subcommand lists only its flags.
        let mut fenced = false;
        for line in text.lines() {
            if line.starts_with("```") {
                fenced = !fenced;
                continue;
            }
            let words: Vec<&str> = line.split_whitespace().collect();
            if !fenced || words.len() < 4 || words[..3] != ["tmt", "colab", "page"] {
                continue;
            }
            let shown = help(&["page", words[3]]);
            for word in words.iter().filter(|word| word.starts_with("--")) {
                assert!(
                    shown.contains(word),
                    "{name}: `{line}` uses {word}, which `page {} --help` does not show",
                    words[3]
                );
            }
        }
    }
    // Every flag the editing reference mentions is one of these commands' own.
    let (_, editing_text) = sources[1];
    for flag in editing_text
        .split(|c: char| !(c.is_ascii_alphanumeric() || c == '-'))
        .filter(|token| token.starts_with("--") && token.len() > 2)
    {
        assert!(
            editing.iter().any(|(_, shown)| shown.contains(flag)),
            "editing.md names {flag}, which no editing command's --help shows"
        );
    }
}

// --- Background serve (#2383): the launcher starts a detached worker and returns once it is ready.
/// Stops a background serve a test started, even when an assertion failed first.
struct Detached<'a>(&'a Pilot);
impl Drop for Detached<'_> {
    fn drop(&mut self) {
        // A refused startup may have an intentionally unsafe state directory and no worker.
        // Absence is proven by inspection; a stop we actually send must still succeed.
        if fixture_process::residents(&self.0.root)
            .as_ref()
            .is_ok_and(|pids| pids.is_empty())
        {
            return;
        }
        let stopped = self
            .0
            .command()
            .args(["stop", "--json"])
            .stdout(Stdio::null())
            .stderr(Stdio::null())
            .spawn_owned()
            .and_then(|mut child| child.wait_until(Instant::now() + Duration::from_secs(20)));
        fixture_process::clean_root(&self.0.root);
        assert!(
            stopped.as_ref().is_ok_and(|status| status.success()),
            "detached fixture stop failed: {stopped:?}"
        );
    }
}
/// One launcher invocation: `serve` with the arguments given, its output captured.
fn launcher(pilot: &Pilot, core: &PathBuf, args: &[&str]) -> Command {
    let mut command = pilot.command();
    command
        .env("TMT_EXECUTABLE", core)
        .arg("serve")
        .args(args)
        .stdin(Stdio::null());
    command
}
fn stdout_of(output: &std::process::Output) -> String {
    String::from_utf8(output.stdout.clone()).unwrap()
}
fn stderr_of(output: &std::process::Output) -> String {
    String::from_utf8(output.stderr.clone()).unwrap()
}
#[test]
fn background_serve_returns_when_ready_and_stop_ends_what_it_started() {
    let pilot = Pilot::new(None);
    let _stop = Detached(&pilot);
    let core = pilot.remote_core(Some(STOPPED), Serve::Hold);
    let output = launcher(&pilot, &core, &["--no-open"]).output().unwrap();
    assert!(output.status.success(), "{output:?}");
    let text = squashed(&stdout_of(&output));
    for wanted in [
        "Colab is running in the background",
        "LOCAL SPACE",
        "(ready)",
        "started · http://127.0.0.1:53253",
        "tmt colab stop",
        "tmt colab serve --foreground",
    ] {
        assert!(text.contains(wanted), "{wanted:?} missing from {text}");
    }
    assert!(!text.contains("Ctrl-C"), "{text}");
    // The door the serve started runs, owned by the detached worker, after the launcher exited.
    let door = pilot.serve_pid().unwrap();
    assert_eq!(kill(door, None), Ok(()));
    let stopped = pilot.command().arg("stop").output().unwrap();
    assert!(stopped.status.success(), "{stopped:?}");
    assert!(
        stdout_of(&stopped).contains("Colab stopped, and the Remote door it started"),
        "{stopped:?}"
    );
    assert_gone(door);
    let again = pilot.command().args(["stop", "--json"]).output().unwrap();
    assert_eq!(
        serde_json::from_slice::<Value>(&again.stdout).unwrap()["state"],
        "not-running"
    );
}
#[test]
fn background_serve_outlives_the_terminal_that_started_it() {
    let pilot = Pilot::new(None);
    let _stop = Detached(&pilot);
    let core = pilot.remote_core(Some(STOPPED), Serve::Hold);
    // The launcher leads its own process group, like a shell job; the worker must not stay in it.
    let mut command = launcher(&pilot, &core, &["--no-open"]);
    let mut launcher_process = command
        .process_group(0)
        .stdout(Stdio::null())
        .stderr(Stdio::null())
        .spawn_owned()
        .unwrap();
    assert!(launcher_process.wait().unwrap().success());
    // A closing terminal hangs up the whole group.
    let _ = killpg(Pid::from_raw(launcher_process.id() as i32), Signal::SIGHUP);
    thread::sleep(Duration::from_millis(300));
    let door = pilot.serve_pid().unwrap();
    assert_eq!(kill(door, None), Ok(()), "the hang-up reached the door");
    let stopped = pilot.command().arg("stop").output().unwrap();
    assert!(
        stdout_of(&stopped).contains("Colab stopped, and the Remote door it started"),
        "the serve did not survive the terminal: {stopped:?}"
    );
    assert_gone(door);
}
#[test]
fn background_json_prints_one_typed_result_and_bare_json_stays_foreground() {
    let pilot = Pilot::new(None);
    let _stop = Detached(&pilot);
    let core = pilot.remote_core(Some(STOPPED), Serve::Hold);
    let output = launcher(&pilot, &core, &["--background", "--json"])
        .output()
        .unwrap();
    assert!(output.status.success(), "{output:?}");
    assert!(output.stderr.is_empty(), "{}", stderr_of(&output));
    let lines: Vec<_> = output
        .stdout
        .split(|b| *b == b'\n')
        .filter(|l| !l.is_empty())
        .collect();
    assert_eq!(lines.len(), 1, "{}", stdout_of(&output));
    let result: Value = serde_json::from_slice(lines[0]).unwrap();
    assert_eq!(result["background"], true);
    assert_eq!(result["state"], "mounted");
    assert_eq!(result["door"], "started");
    assert_eq!(result["opened"], false);
    assert!(result["shortLink"].is_null() || result["shortLink"].is_string());
    let stopped = pilot.command().args(["stop", "--json"]).output().unwrap();
    assert_eq!(
        serde_json::from_slice::<Value>(&stopped.stdout).unwrap()["state"],
        "stopped"
    );
    // Bare --json is the foreground serve: it stays attached until signalled, with no `background` key.
    let mut serving = Serving::start(
        &pilot,
        pilot.remote_core(Some(DOOR), Serve::Fail),
        &["--json"],
    );
    assert!(serving.ready().get("background").is_none());
    assert!(serving.running());
    serving.stop(Signal::SIGTERM);
}
#[test]
fn a_second_start_reports_the_running_serve_and_starts_nothing() {
    let pilot = Pilot::new(None);
    let _stop = Detached(&pilot);
    let core = pilot.remote_core(Some(STOPPED), Serve::Hold);
    let first = launcher(&pilot, &core, &["--no-open"]).output().unwrap();
    assert!(first.status.success(), "{first:?}");
    let door = pilot.serve_pid().unwrap();
    // A person who reruns it gets the running page, not an error, and nothing starts. The door now
    // answers that it runs, as the one the first serve started would.
    let running = pilot.remote_core(Some(DOOR), Serve::Fail);
    let human = launcher(&pilot, &running, &["--no-open"]).output().unwrap();
    assert!(human.status.success(), "{human:?}");
    let text = squashed(&stdout_of(&human));
    assert!(text.contains("Colab is already running"), "{text}");
    assert!(text.contains("http://127.0.0.1:53253"), "{text}");
    assert!(text.contains("tmt colab stop"), "{text}");
    assert!(!text.contains("background"), "{text}");
    assert!(human.stderr.is_empty(), "{}", stderr_of(&human));
    // The same running Colab shows the same link on first start and on rerun.
    let open_row = |text: &str| {
        text.lines()
            .find(|line| line.starts_with("open "))
            .unwrap_or_else(|| panic!("no open row in {text}"))
            .to_owned()
    };
    assert_eq!(open_row(&squashed(&stdout_of(&first))), open_row(&text));
    let opener = pilot.root.join("opened");
    pilot.opener(0);
    let opens = launcher(&pilot, &running, &["--open"]).output().unwrap();
    assert!(opens.status.success(), "{opens:?}");
    assert!(
        fs::read_to_string(&opener)
            .unwrap_or_default()
            .contains("http://127.0.0.1:53253"),
        "the rerun did not open the page under the usual settings"
    );
    let json = launcher(&pilot, &running, &["--background", "--json"])
        .output()
        .unwrap();
    assert!(!json.status.success());
    let error: Value = serde_json::from_slice(&json.stdout).unwrap();
    assert_eq!(error["error"]["code"], "COLAB_ALREADY_SERVING");
    // The first serve is untouched.
    assert_eq!(kill(door, None), Ok(()));
    assert_eq!(pilot.serve_pid().unwrap(), door);
}
#[test]
fn concurrent_starts_leave_exactly_one_serve() {
    let pilot = Pilot::new(None);
    let _stop = Detached(&pilot);
    let core = pilot.remote_core(Some(STOPPED), Serve::Hold);
    let starts: Vec<_> = (0..2)
        .map(|_| {
            let mut command = launcher(&pilot, &core, &["--no-open", "--background", "--json"]);
            thread::spawn(move || command.output().unwrap())
        })
        .collect();
    let outputs: Vec<_> = starts.into_iter().map(|s| s.join().unwrap()).collect();
    let started = outputs.iter().filter(|o| o.status.success()).count();
    assert_eq!(started, 1, "{outputs:?}");
    let refused = outputs.iter().find(|o| !o.status.success()).unwrap();
    let error: Value = serde_json::from_slice(&refused.stdout).unwrap();
    assert_eq!(error["error"]["code"], "COLAB_ALREADY_SERVING");
    let door = pilot.serve_pid().unwrap();
    let stopped = pilot.command().arg("stop").output().unwrap();
    assert!(stdout_of(&stopped).contains("Colab stopped"), "{stopped:?}");
    assert_gone(door);
}
#[test]
fn a_failed_background_start_states_the_cause_and_the_next_step() {
    let pilot = Pilot::new(None);
    let _stop = Detached(&pilot);
    let colab = pilot.root.join("selected").join("colab");
    fs::create_dir_all(&colab).unwrap();
    fs::set_permissions(&colab, fs::Permissions::from_mode(0o755)).unwrap();
    let core = pilot.remote_core(Some(STOPPED), Serve::Hold);
    let human = launcher(&pilot, &core, &["--no-open"]).output().unwrap();
    assert!(!human.status.success());
    let text = stderr_of(&human);
    assert!(text.contains("0700 directory"), "{text}");
    assert!(text.contains("tmt colab serve --foreground"), "{text}");
    assert!(human.stdout.is_empty(), "{}", stdout_of(&human));
    let json = launcher(&pilot, &core, &["--background", "--json"])
        .output()
        .unwrap();
    let error: Value = serde_json::from_slice(&json.stdout).unwrap();
    assert_eq!(error["error"]["code"], "COLAB_STATE_UNSAFE");
    assert!(
        pilot.serve_pid().is_none(),
        "no door started for a refused state"
    );
}
#[test]
fn cancelling_a_launcher_before_the_handoff_leaves_nothing_running() {
    let pilot = Pilot::new(None);
    let _stop = Detached(&pilot);
    // The door never prints its descriptor, so the worker is still starting when the launcher is
    // told to stop.
    let core = pilot.remote_core(Some(STOPPED), Serve::Silent);
    let out = pilot.root.join("launcher.out");
    let err = pilot.root.join("launcher.err");
    let mut child = launcher(&pilot, &core, &["--no-open"])
        .stdout(fs::File::create(&out).unwrap())
        .stderr(fs::File::create(&err).unwrap())
        .spawn_owned()
        .unwrap();
    let deadline = Instant::now() + Duration::from_secs(10);
    while pilot.serve_pid().is_none() {
        assert!(Instant::now() < deadline, "the door never started");
        thread::sleep(Duration::from_millis(20));
    }
    let door = pilot.serve_pid().unwrap();
    kill(Pid::from_raw(child.id() as i32), Signal::SIGTERM).unwrap();
    let deadline = Instant::now() + Duration::from_secs(20);
    let status = loop {
        if let Some(status) = child.try_wait().unwrap() {
            break status;
        }
        assert!(Instant::now() < deadline, "the launcher did not finish");
        thread::sleep(Duration::from_millis(20));
    };
    assert!(!status.success());
    let text = fs::read_to_string(&err).unwrap();
    assert!(text.contains("cancelled"), "{text}");
    assert!(fs::read_to_string(&out).unwrap().is_empty());
    // The launcher returns only after the worker confirmed its cleanup.
    assert_gone(door);
    let stopped = pilot.command().args(["stop", "--json"]).output().unwrap();
    assert_eq!(
        serde_json::from_slice::<Value>(&stopped.stdout).unwrap()["state"],
        "not-running"
    );
}
#[test]
fn foreground_serve_says_how_to_run_in_the_background_next_time() {
    let pilot = Pilot::new(None);
    let mut serving = Serving::start(&pilot, pilot.remote_core(Some(DOOR), Serve::Fail), &[]);
    let text = squashed(&Serving::wait_for(&serving.out, "next time"));
    assert!(text.contains("Ctrl-C"), "{text}");
    assert!(text.contains("tmt colab serve"), "{text}");
    assert!(!text.contains("running in the background"), "{text}");
    serving.stop(Signal::SIGTERM);
}
const CHECK_ID: &str = "10000000-0000-4000-8000-000000000001";
/// A page with one question the browser shows and one it ignores twice over: the id repeats and
/// the kind is unknown. Lines 2 and 3 carry the findings.
fn dirty_page() -> String {
    format!(
        "<p>Intro</p>\n\
         <tmt-question data-id=\"{CHECK_ID}\" data-kind=\"short\"><p data-question>One?</p></tmt-question>\n\
         <tmt-question data-id=\"{CHECK_ID}\" data-kind=\"radio\"><p data-question>Two?</p></tmt-question>\n"
    )
}
fn finding_codes(findings: &Value) -> Vec<(String, u64)> {
    findings
        .as_array()
        .unwrap()
        .iter()
        .map(|f| {
            (
                f["code"].as_str().unwrap().to_owned(),
                f["line"].as_u64().unwrap(),
            )
        })
        .collect()
}
fn expected_dirty() -> Vec<(String, u64)> {
    vec![
        ("question-id-duplicate".to_owned(), 2),
        ("question-id-duplicate".to_owned(), 3),
        ("question-kind-invalid".to_owned(), 3),
    ]
}
#[test]
fn page_check_is_offline_and_names_every_ignored_block_with_its_line() {
    let pilot = Pilot::new(None);
    let file = pilot.root.join("page.html");
    fs::write(&file, dirty_page()).unwrap();
    let path = file.to_str().unwrap();
    let output = pilot
        .command()
        .args(["page", "check", path, "--json"])
        .output()
        .unwrap();
    assert_eq!(output.status.code(), Some(1), "{output:?}");
    assert!(output.stderr.is_empty());
    let report: Value = serde_json::from_slice(&output.stdout).unwrap();
    assert_eq!(report["format"], "tmt-colab-page-check");
    assert_eq!(report["ok"], false);
    assert_eq!(report["error"]["code"], "COLAB_PAGE_CHECK");
    assert_eq!(report["bytes"], dirty_page().len());
    assert_eq!(report["questions"], json!({"admitted": 0, "ignored": 2}));
    assert_eq!(finding_codes(&report["findings"]), expected_dirty());
    assert_eq!(report["findings"][0]["id"], CHECK_ID);
    assert_eq!(report["findings"][0]["element"], "tmt-question");
    assert_eq!(report["findings"][0]["severity"], "ignored");
    assert!(
        report["findings"][2]["message"]
            .as_str()
            .unwrap()
            .contains("data-kind")
    );
    assert!(
        !pilot.root.join("selected").exists() && !pilot.root.join("calls").exists(),
        "check invoked core or created application state"
    );

    // Human output lists the lines on stdout and refuses on stderr.
    let human = pilot
        .command()
        .args(["page", "check", path])
        .output()
        .unwrap();
    assert_eq!(human.status.code(), Some(1));
    let shown = String::from_utf8(human.stdout).unwrap();
    assert!(
        shown.contains("PAGE CHECK") && shown.contains("line 3"),
        "{shown}"
    );
    assert!(shown.contains("question-kind-invalid"), "{shown}");
    assert!(String::from_utf8_lossy(&human.stderr).contains("3 markup problems"));

    // A clean page succeeds with no findings, from a file and from stdin.
    fs::write(&file, "<p>Plain</p>").unwrap();
    let clean = pilot.call(&["page", "check", path, "--json"]);
    assert_eq!(clean["ok"], true);
    assert_eq!(clean["findings"], json!([]));
    assert!(clean.get("error").is_none());
    let mut child = pilot
        .command()
        .args(["page", "check", "-", "--json"])
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .spawn_owned()
        .unwrap();
    child
        .stdin
        .take()
        .unwrap()
        .write_all(dirty_page().as_bytes())
        .unwrap();
    let output = child.wait_with_output().unwrap();
    assert_eq!(output.status.code(), Some(1));
    let report: Value = serde_json::from_slice(&output.stdout).unwrap();
    assert_eq!(finding_codes(&report["findings"]), expected_dirty());
    assert!(!pilot.root.join("selected").exists());
}
#[test]
fn page_check_explains_block_batch_input() {
    let pilot = Pilot::new(None);
    let file = pilot.root.join("ops.json");
    for ops in [
        json!([{"op":"insert","text":"<tmt-question>"}]),
        json!({"ops":[]}),
    ] {
        fs::write(&file, ops.to_string()).unwrap();
        let output = pilot
            .command()
            .args(["page", "check", file.to_str().unwrap(), "--json"])
            .output()
            .unwrap();
        assert!(output.status.success(), "{output:?}");
        let report: Value = serde_json::from_slice(&output.stdout).unwrap();
        assert_eq!(report["findings"], json!([]));
        assert_eq!(report["hints"][0]["code"], "block-ops-input");
    }
    // What the serve would refuse and the file alone shows: a titled question with no description.
    let id = "10000000-0000-4000-8000-000000000002";
    let ops = json!([
        {"op":"insert","id":"10000000-0000-4000-8000-000000000001","type":"question","text":"Ship?",
         "props":{"description":"CI is green."}},
        {"op":"insert","id":id,"type":"question","text":"Ship?"},
    ]);
    fs::write(&file, serde_json::to_string_pretty(&ops).unwrap()).unwrap();
    let output = pilot
        .command()
        .args(["page", "check", file.to_str().unwrap(), "--json"])
        .output()
        .unwrap();
    assert!(!output.status.success(), "{output:?}");
    let report: Value = serde_json::from_slice(&output.stdout).unwrap();
    let findings = &report["findings"];
    assert_eq!(findings.as_array().unwrap().len(), 1, "{report}");
    assert_eq!(findings[0]["code"], "question-description-required");
    assert_eq!(findings[0]["severity"], "blocking");
    assert_eq!(findings[0]["id"], id);
    assert_eq!(findings[0]["ordinal"], 2);
}

#[test]
fn block_writes_link_the_bare_urls_they_write() {
    let pilot = Pilot::new(None);
    let created = pilot.call(&["page", "create", "--title", "Links", "--json"]);
    let page = created["pageId"].as_str().unwrap();
    let marks = |block: &str| {
        pilot.call(&["block", "get", page, block, "--json"])["block"]["text"]["marks"].clone()
    };
    let link = |from: u64, to: u64, url: &str| json!({"from": from, "to": to, "mark": "link", "value": url});
    let inserted = pilot.call(&[
        "block",
        "insert",
        page,
        "--type",
        "paragraph",
        "--text",
        "Read https://example.com/guide.",
        "--json",
    ]);
    let block = inserted["blockIds"][0].as_str().unwrap();
    assert_eq!(
        marks(block),
        json!([link(5, 30, "https://example.com/guide")])
    );
    pilot.call(&[
        "block",
        "text",
        page,
        block,
        "--find",
        "Read",
        "--replace",
        "Read http://a.example or",
        "--json",
    ]);
    assert_eq!(
        marks(block),
        json!([
            link(5, 21, "http://a.example"),
            link(25, 50, "https://example.com/guide")
        ])
    );
    let file = pilot.root.join("ops.json");
    let ids = [
        "10000000-0000-4000-8000-000000000071",
        "10000000-0000-4000-8000-000000000072",
    ];
    fs::write(
        &file,
        json!([
            {"op": "insert", "id": ids[0], "type": "todo", "text": "Check https://b.example"},
            {"op": "insert", "id": ids[1], "type": "paragraph", "text": "https://c.example", "autolink": false},
        ])
        .to_string(),
    )
    .unwrap();
    pilot.call(&[
        "block",
        "batch",
        page,
        "--file",
        file.to_str().unwrap(),
        "--json",
    ]);
    assert_eq!(marks(ids[0]), json!([link(6, 23, "https://b.example")]));
    assert_eq!(marks(ids[1]), json!([]));
}

#[test]
fn block_writes_store_the_inline_markdown_they_write_as_marks() {
    let pilot = Pilot::new(None);
    let created = pilot.call(&["page", "create", "--title", "Markdown", "--json"]);
    let page = created["pageId"].as_str().unwrap();
    let text =
        |block: &str| pilot.call(&["block", "get", page, block, "--json"])["block"]["text"].clone();
    let mark = |from: u64, to: u64, name: &str| json!({"from": from, "to": to, "mark": name});
    let valued = |from: u64, to: u64, name: &str, value: &str| json!({"from": from, "to": to, "mark": name, "value": value});
    let inserted = pilot.call(&[
        "block",
        "insert",
        page,
        "--type",
        "paragraph",
        "--text",
        "Ship **Friday**; [check first]{.highlight-yellow} and [offline]{.color-red} agents wait.",
        "--json",
    ]);
    let block = inserted["blockIds"][0].as_str().unwrap();
    assert_eq!(
        text(block),
        json!({"s": "Ship Friday; check first and offline agents wait.", "marks": [
            mark(5, 11, "bold"),
            valued(13, 24, "highlight", "yellow"),
            valued(29, 36, "color", "red"),
        ]})
    );
    // A replace converts only what it writes, and --no-markdown keeps it as typed.
    pilot.call(&[
        "block",
        "text",
        page,
        block,
        "--find",
        "wait",
        "--replace",
        "~~wait~~",
        "--json",
    ]);
    pilot.call(&[
        "block",
        "text",
        page,
        block,
        "--find",
        "Ship",
        "--replace",
        "*Ship*",
        "--no-markdown",
        "--json",
    ]);
    assert_eq!(
        text(block)["s"],
        json!("*Ship* Friday; check first and offline agents wait.")
    );
    assert_eq!(
        text(block)["marks"].as_array().unwrap().last().unwrap(),
        &mark(46, 50, "strike")
    );
    // The range form sets the marks Markdown has no syntax for.
    pilot.call(&[
        "block",
        "text",
        page,
        block,
        "--mark",
        "underline",
        "--from",
        "0",
        "--to",
        "6",
        "--json",
    ]);
    pilot.call(&[
        "block",
        "text",
        page,
        block,
        "--mark",
        "highlight",
        "--value",
        "green",
        "--from",
        "0",
        "--to",
        "6",
        "--json",
    ]);
    assert_eq!(
        text(block)["marks"].as_array().unwrap()[..2],
        [mark(0, 6, "underline"), valued(0, 6, "highlight", "green")]
    );
    failure(
        &pilot,
        &[
            "block", "text", page, block, "--mark", "color", "--value", "#ff0000", "--from", "0",
            "--to", "6", "--json",
        ],
        "COLAB_INPUT_INVALID",
    );
    // A batch op says "markdown": false to keep its text as typed.
    let file = pilot.root.join("ops.json");
    let ids = [
        "10000000-0000-4000-8000-000000000081",
        "10000000-0000-4000-8000-000000000082",
    ];
    fs::write(
        &file,
        json!([
            {"op": "insert", "id": ids[0], "type": "todo", "text": "Run `tmt colab serve`"},
            {"op": "insert", "id": ids[1], "type": "paragraph", "text": "a **b**", "markdown": false},
        ])
        .to_string(),
    )
    .unwrap();
    pilot.call(&[
        "block",
        "batch",
        page,
        "--file",
        file.to_str().unwrap(),
        "--json",
    ]);
    assert_eq!(
        text(ids[0]),
        json!({"s": "Run tmt colab serve", "marks": [mark(4, 19, "code")]})
    );
    assert_eq!(text(ids[1]), json!({"s": "a **b**", "marks": []}));
}

#[test]
fn block_writes_admit_quote_and_divider_markdown_and_explicit_document_types() {
    let pilot = Pilot::new(None);
    let created = pilot.call(&["page", "create", "--title", "Document blocks", "--json"]);
    let page = created["pageId"].as_str().unwrap();
    let insert = |kind: &str, args: &[&str]| {
        let mut cmd = vec!["block", "insert", page, "--type", kind];
        cmd.extend_from_slice(args);
        cmd.push("--json");
        pilot.call(&cmd)["blockIds"][0].as_str().unwrap().to_owned()
    };
    let get = |block: &str| pilot.call(&["block", "get", page, block, "--json"])["block"].clone();
    let quote = insert("paragraph", &["--text", "> **Quoted** text"]);
    let divider = insert("paragraph", &["--text=---"]);
    assert_eq!(get(&quote)["type"], "quote");
    assert_eq!(
        get(&quote)["text"],
        json!({"s":"Quoted text","marks":[{"from":0,"to":6,"mark":"bold"}]})
    );
    assert_eq!(get(&divider)["type"], "divider");
    assert!(get(&divider).get("text").is_none());
    let edit = insert("paragraph", &["--text", "Replace this"]);
    pilot.call(&[
        "block",
        "text",
        page,
        &edit,
        "--find",
        "Replace this",
        "--replace=---",
        "--json",
    ]);
    assert_eq!(get(&edit)["type"], "divider");
    assert!(get(&edit).get("text").is_none());
    let opt_out = insert("paragraph", &["--text", "> Literal", "--no-markdown"]);
    assert_eq!(get(&opt_out)["type"], "paragraph");
    assert_eq!(get(&opt_out)["text"]["s"], "> Literal");
    let escaped = insert("paragraph", &["--text", r"\---"]);
    assert_eq!(get(&escaped)["type"], "paragraph");
    assert_eq!(get(&escaped)["text"]["s"], "---");

    let direct_quote = insert("quote", &["--text", "Direct quote"]);
    let direct_divider = insert("divider", &[]);
    let toggle = insert(
        "card",
        &[
            "--props",
            r#"{"title":"Details","collapsible":true,"collapsed":true}"#,
        ],
    );
    let child = insert(
        "paragraph",
        &["--parent", &toggle, "--text", "Nested detail"],
    );
    assert_eq!(get(&direct_quote)["type"], "quote");
    assert_eq!(get(&direct_divider)["type"], "divider");
    assert_eq!(
        get(&toggle)["props"],
        json!({"title":"Details","collapsible":true,"collapsed":true})
    );
    assert_eq!(get(&child)["parent"], toggle);
}
#[test]
fn paragraph_list_marker_hints_match_block_writes_and_page_check() {
    let pilot = Pilot::new(None);
    let created = pilot.call(&["page", "create", "--title", "Lists", "--json"]);
    let page = created["pageId"].as_str().unwrap();
    let inserted = pilot.call(&[
        "block",
        "insert",
        page,
        "--type",
        "paragraph",
        "--text=- first",
        "--json",
    ]);
    let warning = &inserted["hints"][0];
    assert_eq!(warning["code"], "list-marker-paragraph");
    assert!(warning["message"].as_str().unwrap().contains("list block"));
    let block = inserted["blockIds"][0].as_str().unwrap();
    assert_eq!(
        pilot.call(&["block", "get", page, block, "--json"])["block"]["base"],
        "- first"
    );

    let file = pilot.root.join("ops.json");
    let path = file.to_str().unwrap();
    for (index, (kind, text, warned)) in [
        ("paragraph", "* one", true),
        ("paragraph", "• one", true),
        ("paragraph", "1. one", true),
        ("paragraph", "a) one", true),
        ("paragraph", "3.14 is a number", false),
        ("paragraph", "A sentence. - an aside", false),
        ("list", "- literal", false),
    ]
    .into_iter()
    .enumerate()
    {
        let ops = json!([{
            "op": "insert",
            "type": kind,
            "id": format!("71030000-0000-4000-8000-{:012}", index + 1),
            "text": text,
        }]);
        fs::write(&file, ops.to_string()).unwrap();
        let report = pilot.call(&["page", "check", path, "--json"]);
        assert_eq!(report["ok"], true);
        assert_eq!(report["findings"], json!([]));
        assert_eq!(
            report["hints"].as_array().unwrap().len(),
            if warned { 2 } else { 1 }
        );
        let result = pilot.call(&["block", "batch", page, "--file", path, "--json"]);
        if warned {
            assert_eq!(&report["hints"][1], warning);
            assert_eq!(&result["hints"][0], warning);
        } else {
            assert!(result.get("hints").is_none(), "{result}");
        }
    }
}

#[test]
fn a_paragraph_turned_into_a_question_is_registered_and_kept_when_turned_back() {
    // #7452: the browser's Turn into question… is one retype with the question's props.
    let pilot = Pilot::new(None);
    let created = pilot.call(&["page", "create", "--title", "Turned", "--json"]);
    let page = created["pageId"].as_str().unwrap();
    let inserted = pilot.call(&[
        "block",
        "insert",
        page,
        "--type",
        "paragraph",
        "--text=Which layout should ship?",
        "--json",
    ]);
    let block = inserted["blockIds"][0].as_str().unwrap();
    assert_eq!(
        pilot.call(&["question", "ls", page, "--json"])["questions"],
        json!([])
    );
    let file = pilot.root.join("turn.json");
    let path = file.to_str().unwrap();
    let batch = |ops: Value| {
        fs::write(&file, ops.to_string()).unwrap();
        pilot.call(&["block", "batch", page, "--file", path, "--json"])
    };
    batch(
        json!([{"op": "retype", "id": block, "type": "question", "props": {
        "kind": "single", "choices": ["List", "Grid"], "other": true,
        "description": "Both pass **review**."}}]),
    );
    let listed = pilot.call(&["question", "ls", page, "--json"]);
    let questions = listed["questions"].as_array().unwrap();
    assert_eq!(questions.len(), 1, "{listed}");
    assert_eq!(questions[0]["id"], block);
    assert_eq!(questions[0]["title"], "Which layout should ship?");
    assert_eq!(questions[0]["state"], "open");
    // Turned back (the browser's undo), it is a paragraph again; the registration stays, as a
    // deleted question's does.
    batch(json!([{"op": "retype", "id": block, "type": "paragraph", "props": {}}]));
    let got = pilot.call(&["block", "get", page, block, "--json"]);
    assert_eq!(got["block"]["type"], "paragraph");
    assert_eq!(
        pilot.call(&["question", "ls", page, "--json"])["questions"][0]["id"],
        block
    );
}

#[test]
fn a_question_asked_in_prose_is_hinted_toward_a_question_block_and_kept() {
    // #7452: a paragraph or list item that ends in a question mark gets advice, never a refusal.
    let pilot = Pilot::new(None);
    let created = pilot.call(&["page", "create", "--title", "Prose", "--json"]);
    let page = created["pageId"].as_str().unwrap();
    let file = pilot.root.join("ops.json");
    let path = file.to_str().unwrap();
    for (index, (kind, text, hinted)) in [
        ("paragraph", "Which layout should ship?", true),
        ("list", "Grid or list？ ", true),
        ("paragraph", "Why? Because it passed.", false),
        ("heading", "What changed?", false),
        ("todo", "Decide the layout?", false),
    ]
    .into_iter()
    .enumerate()
    {
        let id = format!("74520000-0000-4000-8000-{:012}", index + 1);
        let ops = json!([{"op": "insert", "type": kind, "id": id, "text": text}]);
        fs::write(&file, ops.to_string()).unwrap();
        let codes = |value: &Value| -> Vec<String> {
            value["hints"]
                .as_array()
                .into_iter()
                .flatten()
                .map(|hint| hint["code"].as_str().unwrap().to_owned())
                .collect()
        };
        let report = pilot.call(&["page", "check", path, "--json"]);
        assert_eq!(report["ok"], true, "{report}");
        let result = pilot.call(&["block", "batch", page, "--file", path, "--json"]);
        let expected: Vec<String> = if hinted {
            vec!["block-prose-question".into()]
        } else {
            Vec::new()
        };
        assert_eq!(codes(&result), expected, "{text}");
        assert_eq!(
            codes(&report).into_iter().skip(1).collect::<Vec<_>>(),
            expected,
            "{text}"
        );
        if hinted {
            assert!(
                result["hints"][0]["message"]
                    .as_str()
                    .unwrap()
                    .contains("question block")
            );
        }
        let written = pilot.call(&["block", "get", page, &id, "--json"]);
        assert_eq!(written["block"]["base"], text, "the write keeps the text");
    }

    // A page of HTML: the paragraph that asks, never the question that does.
    fs::write(
        pilot.root.join("asks.html"),
        "<p>Which layout should ship?</p>",
    )
    .unwrap();
    let report = pilot.call(&[
        "page",
        "check",
        pilot.root.join("asks.html").to_str().unwrap(),
        "--json",
    ]);
    assert_eq!(report["ok"], true);
    assert_eq!(report["hints"][0]["code"], "prose-question");
    assert!(
        report["hints"][0]["message"]
            .as_str()
            .unwrap()
            .contains("tmt-question")
    );
}

#[test]
fn page_check_hints_at_a_self_styled_page_without_failing_it_and_stays_quiet_otherwise() {
    let pilot = Pilot::new(None);
    let file = pilot.root.join("styled.html");
    let path = file.to_str().unwrap();
    // Its own CSS and nothing of the starter or the design system: a hint, and the check still passes.
    fs::write(&file, "<style>p{color:red}</style><p>Hi</p>").unwrap();
    let output = pilot
        .command()
        .args(["page", "check", path, "--json"])
        .output()
        .unwrap();
    assert_eq!(output.status.code(), Some(0), "{output:?}");
    let report: Value = serde_json::from_slice(&output.stdout).unwrap();
    assert_eq!(report["ok"], true);
    assert_eq!(report["findings"], json!([]));
    let hints = report["hints"].as_array().unwrap();
    assert_eq!(hints.len(), 1, "{report}");
    assert_eq!(hints[0]["code"], "own-style-only");
    // The message names the commands, not the templates they list, and carries no line or severity.
    let message = hints[0]["message"].as_str().unwrap();
    assert!(message.contains("tmt colab template ls"), "{message}");
    assert!(message.contains("tmt colab skill questions"), "{message}");
    assert_eq!(hints[0].as_object().unwrap().len(), 2, "{hints:?}");
    // Human mode says it as a hint line and still exits 0.
    let human = pilot
        .command()
        .args(["page", "check", path])
        .output()
        .unwrap();
    assert_eq!(human.status.code(), Some(0), "{human:?}");
    assert!(
        String::from_utf8_lossy(&human.stderr).contains("hint:"),
        "{human:?}"
    );
    // A bare page, a design-system page, the starter's layer and the earlier starter get no hint.
    for source in [
        "<p>Plain</p>",
        "<style>p{color:red}</style><section class=\"tmt-ui-card\">Hi</section>",
        "<style>@layer tmt-starter{p{margin:0}}</style><p>Hi</p>",
        "<style>:root{--ink:#000;--paper:#fff}</style><p>Hi</p>",
    ] {
        fs::write(&file, source).unwrap();
        let clean = pilot.call(&["page", "check", path, "--json"]);
        assert_eq!(clean["hints"], json!([]), "{source}");
    }
    // A finding and a hint are separate channels: the finding fails the check, the hint rides along.
    fs::write(
        &file,
        format!("<style>p{{color:red}}</style>{}", dirty_page()),
    )
    .unwrap();
    let output = pilot
        .command()
        .args(["page", "check", path, "--json"])
        .output()
        .unwrap();
    assert_eq!(output.status.code(), Some(1), "{output:?}");
    let report: Value = serde_json::from_slice(&output.stdout).unwrap();
    assert_eq!(report["hints"][0]["code"], "own-style-only");
    assert!(
        report["findings"]
            .as_array()
            .unwrap()
            .iter()
            .all(|finding| finding["code"] != "own-style-only")
    );
}
#[test]
fn page_create_shows_the_hint_beside_the_warnings_and_strict_never_refuses_on_it() {
    let pilot = Pilot::new(None);
    let file = pilot.root.join("styled.html");
    fs::write(&file, "<style>p{color:red}</style><p>Hi</p>").unwrap();
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Styled",
        "--layout",
        "column",
        "--file",
        file.to_str().unwrap(),
        "--strict",
        "--json",
    ]);
    assert_eq!(created["warnings"], json!([]));
    assert_eq!(created["hints"][0]["code"], "own-style-only", "{created}");
    // A page from a template carries the starter: no hint.
    let templated = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Report",
        "--template",
        "report",
        "--strict",
        "--json",
    ]);
    assert_eq!(templated["hints"], json!([]));
    // Human mode prints the hint on stderr after the created block.
    let human = pilot
        .command()
        .args([
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Again",
            "--layout",
            "column",
            "--file",
            file.to_str().unwrap(),
        ])
        .output()
        .unwrap();
    assert!(human.status.success(), "{human:?}");
    assert!(
        String::from_utf8_lossy(&human.stderr).contains("hint:"),
        "{human:?}"
    );
}
#[test]
fn page_check_names_a_skipped_group_with_the_questions_it_took_and_warns_on_a_bad_label() {
    let pilot = Pilot::new(None);
    let file = pilot.root.join("groups.html");
    // Group 1 has no title: it is skipped whole, with its two questions. Group 2 is fine except
    // for one control character in a tab label, which only warns.
    let page = [
        r#"<tmt-questions data-id="10000000-0000-4000-8000-000000000100">"#,
        r#"<tmt-question data-id="10000000-0000-4000-8000-000000000001" data-kind="short"><p data-question>A</p></tmt-question>"#,
        r#"<tmt-question data-id="10000000-0000-4000-8000-000000000002" data-kind="short"><p data-question>B</p></tmt-question>"#,
        "</tmt-questions>",
        r#"<tmt-questions data-id="10000000-0000-4000-8000-000000000200"><p data-title>Decisions</p>"#,
        "<tmt-question data-id=\"10000000-0000-4000-8000-000000000003\" data-kind=\"short\" data-label=\"A\u{1}B\"><p data-question>C</p></tmt-question>",
        "</tmt-questions>",
    ]
    .join("\n");
    fs::write(&file, &page).unwrap();
    let path = file.to_str().unwrap();
    let output = pilot
        .command()
        .args(["page", "check", path, "--json"])
        .output()
        .unwrap();
    assert_eq!(output.status.code(), Some(1), "{output:?}");
    let report: Value = serde_json::from_slice(&output.stdout).unwrap();
    assert_eq!(report["questions"], json!({"admitted": 1, "ignored": 2}));
    assert_eq!(
        finding_codes(&report["findings"]),
        [
            ("group-title-missing".to_owned(), 1),
            ("group-label-control".to_owned(), 6)
        ]
    );
    let skipped = &report["findings"][0];
    assert_eq!(skipped["element"], "tmt-questions");
    assert_eq!(skipped["severity"], "ignored");
    assert_eq!(skipped["questionsSkipped"], 2);
    let warned = &report["findings"][1];
    assert_eq!(warned["severity"], "warning");
    assert!(warned.get("questionsSkipped").is_none());

    // Human output says how many questions the skip took.
    let human = pilot
        .command()
        .args(["page", "check", path])
        .output()
        .unwrap();
    let shown = String::from_utf8(human.stdout).unwrap();
    assert!(shown.contains("2 questions skipped with it"), "{shown}");
}
#[test]
fn page_check_reports_review_sections_by_reason_and_keeps_their_questions() {
    let pilot = Pilot::new(None);
    let file = pilot.root.join("reviews.html");
    // Section 1 is shown and holds a question. Section 2 has no heading: it is ignored alone, so
    // the question inside it is still a question. Section 3 repeats section 1's ID.
    let page = [
        r#"<tmt-review data-id="10000000-0000-4000-8000-000000000301" data-agent="Agent 1"><h2 data-title>Plan</h2>"#,
        r#"<tmt-question data-id="10000000-0000-4000-8000-000000000001" data-kind="short"><p data-question>A</p></tmt-question>"#,
        "</tmt-review>",
        r#"<tmt-review data-id="10000000-0000-4000-8000-000000000302"><p>No heading</p>"#,
        r#"<tmt-question data-id="10000000-0000-4000-8000-000000000002" data-kind="short"><p data-question>B</p></tmt-question>"#,
        "</tmt-review>",
        r#"<tmt-review data-id="10000000-0000-4000-8000-000000000301"><h2 data-title>Again</h2></tmt-review>"#,
    ]
    .join("\n");
    fs::write(&file, &page).unwrap();
    let path = file.to_str().unwrap();
    let output = pilot
        .command()
        .args(["page", "check", path, "--json"])
        .output()
        .unwrap();
    assert_eq!(output.status.code(), Some(1), "{output:?}");
    let report: Value = serde_json::from_slice(&output.stdout).unwrap();
    assert_eq!(report["questions"], json!({"admitted": 2, "ignored": 0}));
    assert_eq!(report["reviews"], json!({"admitted": 0, "ignored": 3}));
    assert_eq!(
        finding_codes(&report["findings"]),
        [
            ("review-id-duplicate".to_owned(), 1),
            ("review-heading-missing".to_owned(), 4),
            ("review-id-duplicate".to_owned(), 7)
        ]
    );
    assert_eq!(report["findings"][1]["element"], "tmt-review");
    assert_eq!(report["findings"][1]["severity"], "ignored");

    // Human output names the sections only when the page has any.
    let human = pilot
        .command()
        .args(["page", "check", path])
        .output()
        .unwrap();
    let shown = String::from_utf8(human.stdout).unwrap();
    assert!(shown.contains("0 shown, 3 ignored"), "{shown}");
    let clean = pilot.root.join("clean.html");
    fs::write(
        &clean,
        r#"<tmt-review data-id="10000000-0000-4000-8000-000000000301"><h2 data-title>Plan</h2></tmt-review>"#,
    )
    .unwrap();
    let ok = pilot
        .command()
        .args(["page", "check", clean.to_str().unwrap(), "--json"])
        .output()
        .unwrap();
    assert_eq!(ok.status.code(), Some(0), "{ok:?}");
    let report: Value = serde_json::from_slice(&ok.stdout).unwrap();
    assert_eq!(report["reviews"], json!({"admitted": 1, "ignored": 0}));
    assert_eq!(report["ok"], true);
}
#[test]
fn page_check_reports_reading_admission_and_required_metadata() {
    let pilot = Pilot::new(None);
    let file = pilot.root.join("reading.html");
    fs::write(&file, concat!(
        "<tmt-read data-id=\"10000000-0000-4000-8000-000000000401\" data-agent=\"Agent 1\" data-why=\"Read before deciding\"><h2 data-title>Hosting</h2></tmt-read>\n",
        "<tmt-read data-id=\"10000000-0000-4000-8000-000000000402\"><h2 data-title>Other</h2></tmt-read>"
    )).unwrap();
    let output = pilot
        .command()
        .args(["page", "check", file.to_str().unwrap(), "--json"])
        .output()
        .unwrap();
    assert_eq!(output.status.code(), Some(1), "{output:?}");
    let report: Value = serde_json::from_slice(&output.stdout).unwrap();
    assert_eq!(report["readings"], json!({"admitted": 1, "ignored": 1}));
    assert_eq!(
        finding_codes(&report["findings"]),
        [
            ("reading-agent-invalid".to_owned(), 2),
            ("reading-why-invalid".to_owned(), 2),
        ]
    );
}
#[test]
fn page_check_refuses_input_it_cannot_read_and_pages_it_cannot_find() {
    let pilot = Pilot::new(None);
    let file = pilot.root.join("bad.html");
    fs::write(&file, [0xff]).unwrap();
    let invalid = failure_args(&pilot, &["page", "check", file.to_str().unwrap(), "--json"]);
    assert_ne!(invalid["error"]["code"], "COLAB_PAGE_CHECK");
    let missing = failure_args(&pilot, &["page", "check", "absent.html", "--json"]);
    assert_ne!(missing["error"]["code"], "COLAB_PAGE_CHECK");
    // Resolving references against a page needs the local state; none exists.
    fs::write(&file, "<p>Plain</p>").unwrap();
    let no_state = failure_args(
        &pilot,
        &[
            "page",
            "check",
            file.to_str().unwrap(),
            "--page",
            CHECK_ID,
            "--json",
        ],
    );
    assert_ne!(no_state["error"]["code"], "COLAB_PAGE_CHECK");
    assert!(!pilot.root.join("selected/colab").exists());
}
#[test]
fn create_and_patch_warn_with_the_same_findings_and_strict_commits_nothing() {
    let pilot = Pilot::new(None);
    let dirty = pilot.root.join("dirty.html");
    let source = format!(
        "<p>Intro</p>\n<tmt-review data-id=\"{CHECK_ID}\"><p data-title>One?</p></tmt-review>\n<tmt-review data-id=\"{CHECK_ID}\"><p>Two?</p></tmt-review>\n"
    );
    let expected = vec![
        ("review-id-duplicate".to_owned(), 2),
        ("review-heading-missing".to_owned(), 3),
        ("review-id-duplicate".to_owned(), 3),
    ];
    fs::write(&dirty, &source).unwrap();
    let dirty = dirty.to_str().unwrap();
    // --strict stops a first create before it initializes any state.
    let strict = failure_args(
        &pilot,
        &[
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Strict",
            "--layout",
            "column",
            "--file",
            dirty,
            "--strict",
            "--json",
        ],
    );
    assert_eq!(strict["error"]["code"], "COLAB_PAGE_CHECK");
    assert_eq!(finding_codes(&strict["findings"]), expected);
    assert!(
        !pilot.root.join("selected/colab").exists(),
        "strict create left state"
    );

    // Without --strict the page is created and the findings are warnings.
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Warned",
        "--layout",
        "column",
        "--file",
        dirty,
        "--json",
    ]);
    assert_eq!(finding_codes(&created["warnings"]), expected);
    let id = created["pageId"].as_str().unwrap();
    assert_eq!(
        pilot.call(&["page", "read", id, "--json"])["source"],
        source
    );
    let clean_file = pilot.root.join("clean.html");
    fs::write(&clean_file, "<p>Plain</p>").unwrap();
    let plain = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Plain",
        "--layout",
        "column",
        "--file",
        clean_file.to_str().unwrap(),
        "--json",
    ]);
    assert_eq!(plain["warnings"], json!([]));
    let human = pilot
        .command()
        .args([
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Human",
            "--layout",
            "column",
            "--file",
            dirty,
        ])
        .output()
        .unwrap();
    assert!(human.status.success(), "{human:?}");
    let warned = String::from_utf8(human.stderr).unwrap();
    assert!(
        warned.contains("line 3") && warned.contains("review-heading-missing"),
        "{warned}"
    );

    // A write reports the same findings, also when it changes nothing.
    fs::write(&clean_file, "<p>Edited</p>").unwrap();
    let written = pilot.patch_call(id, &["--file", clean_file.to_str().unwrap(), "--json"]);
    assert_eq!(written["changed"], true);
    assert_eq!(written["warnings"][0]["code"], "large-patch");
    let again = pilot.patch_call(id, &["--file", dirty, "--json"]);
    assert_eq!(again["changed"], true);
    let (large, markup) = again["warnings"].as_array().unwrap().split_last().unwrap();
    assert_eq!(large["code"], "large-patch");
    assert_eq!(finding_codes(&Value::Array(markup.to_vec())), expected);
    let unchanged = pilot.patch_call(id, &["--file", dirty, "--json"]);
    assert_eq!(unchanged["changed"], false);
    assert_eq!(finding_codes(&unchanged["warnings"]), expected);

    // --strict refuses before the write prepares anything: the page stays as it was.
    let stable = pilot.call(&["page", "read", id, "--json"]);
    fs::write(&clean_file, "<p>Strict edit</p>").unwrap();
    let ok = pilot.patch_call(
        id,
        &["--file", clean_file.to_str().unwrap(), "--strict", "--json"],
    );
    assert_eq!(ok["warnings"][0]["code"], "large-patch");
    let after_ok = pilot.call(&["page", "read", id, "--json"]);
    assert_eq!(after_ok["source"], "<p>Strict edit</p>");
    let refused = failure_args(
        &pilot,
        &borrowed(&pilot.patch_args(id, &["--file", dirty, "--strict", "--json"])),
    );
    assert_eq!(refused["error"]["code"], "COLAB_PAGE_CHECK");
    assert_eq!(pilot.call(&["page", "read", id, "--json"]), after_ok);
    assert_ne!(stable["source"], after_ok["source"]);
}
#[test]
fn a_new_page_has_no_attachments_so_every_reference_in_it_is_unresolved() {
    let pilot = Pilot::new(None);
    let file = pilot.root.join("refs.html");
    fs::write(
        &file,
        "<img src=\"colab-attachment:0123abcd\" alt=\"a\">\n\
         <img src=\"colab-attachment:0123ABCD\" alt=\"b\">\n\
         <img src=\"data:image/png;base64,AAAA\" alt=\"c\">\n",
    )
    .unwrap();
    let path = file.to_str().unwrap();
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Refs",
        "--layout",
        "column",
        "--file",
        path,
        "--json",
    ]);
    let mut codes = finding_codes(&created["warnings"]);
    codes.sort();
    assert_eq!(
        codes,
        vec![
            ("attachment-ref-invalid".to_owned(), 2),
            ("attachment-ref-unresolved".to_owned(), 1)
        ]
    );
    // On an existing page with no document attachments the same reference stays unresolved.
    let id = created["pageId"].as_str().unwrap();
    let written = pilot.patch_call(id, &["--file", path, "--json"]);
    let mut codes = finding_codes(&written["warnings"]);
    codes.sort();
    assert_eq!(
        codes,
        vec![
            ("attachment-ref-invalid".to_owned(), 2),
            ("attachment-ref-unresolved".to_owned(), 1)
        ]
    );
    // Without a page, `check` validates the grammar only.
    let checked = failure_args(&pilot, &["page", "check", path, "--json"]);
    assert_eq!(
        finding_codes(&checked["findings"]),
        vec![("attachment-ref-invalid".to_owned(), 2)]
    );
    let resolved = failure_args(&pilot, &["page", "check", path, "--page", id, "--json"]);
    assert_eq!(finding_codes(&resolved["findings"]).len(), 2);
}

fn titled_page(pilot: &Pilot, title: &str) -> String {
    let file = pilot.root.join(format!("{title}.html"));
    fs::write(&file, format!("<p>{title}</p>")).unwrap();
    pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        title,
        "--layout",
        "column",
        "--file",
        file.to_str().unwrap(),
        "--json",
    ])["pageId"]
        .as_str()
        .unwrap()
        .to_owned()
}
fn project_rows(pilot: &Pilot, page: &str) -> i64 {
    let layout = tmt_colab::keyring::Layout::existing(&pilot.root.join("selected"))
        .unwrap()
        .unwrap();
    rusqlite::Connection::open(layout.directory.join("space.db"))
        .unwrap()
        .query_row(
            "SELECT COUNT(*) FROM page_projects WHERE page=?",
            [page],
            |r| r.get(0),
        )
        .unwrap()
}
#[test]
fn page_projects_add_remove_and_list_without_touching_the_owner_log_offline_and_serving() {
    for serving in [false, true] {
        let mut pilot = Pilot::new(None);
        if serving {
            pilot.start();
        }
        let one = titled_page(&pilot, "One");
        let head = pilot.call(&["ls", "--json"])["membershipHead"].clone();
        let added = pilot.call(&["project", "add", &one, "urgent", "q4 plan", "--json"]);
        assert_eq!(added["pageId"], one.as_str());
        assert_eq!(added["projects"], json!(["q4 plan", "urgent"]));
        assert_eq!(added["changed"], true);
        let listed = pilot.call(&["ls", "--json"]);
        assert_eq!(listed["pages"][0]["projects"], json!(["q4 plan", "urgent"]));
        assert_eq!(listed["projects"], json!(["q4 plan", "urgent"]));
        assert_eq!(
            listed["membershipHead"], head,
            "projects are not log statements"
        );
        // Adding what is there changes nothing; a prefix names the page; removing what is not there is fine.
        let again = pilot.call(&["project", "add", &one, "urgent", "--json"]);
        assert_eq!(again["changed"], false);
        let removed = pilot.call(&[
            "project",
            "remove",
            &one[..8],
            "urgent",
            "missing",
            "--json",
        ]);
        assert_eq!(removed["projects"], json!(["q4 plan"]));
        assert_eq!(removed["changed"], true);
        let nothing = pilot.call(&["project", "remove", &one, "missing", "--json"]);
        assert_eq!(nothing["changed"], false);
        // A project with no page left stays, and a name never added is not a project.
        let list = pilot.call(&["project", "list", "--json"]);
        assert_eq!(
            list["projects"],
            json!([{"name":"q4 plan","pages":1,"pinned":1,"releaseTagPrefix":null},{"name":"urgent","pages":0,"pinned":null,"releaseTagPrefix":null}])
        );
        // Names obey the grammar; a page is in at most eight; refusals change nothing.
        failure(
            &pilot,
            &["project", "add", &one, " lead", "--json"],
            "COLAB_INPUT_INVALID",
        );
        failure(
            &pilot,
            &["project", "add", &one, "", "--json"],
            "COLAB_INPUT_INVALID",
        );
        failure(
            &pilot,
            &["project", "add", PAGE, "x", "--json"],
            "COLAB_PAGE_NOT_FOUND",
        );
        let names: Vec<String> = (0..8).map(|n| format!("l{n}")).collect();
        let mut args = vec!["project", "add", one.as_str()];
        args.extend(names.iter().map(String::as_str).take(7));
        args.push("--json");
        assert_eq!(pilot.call(&args)["projects"].as_array().unwrap().len(), 8);
        failure(
            &pilot,
            &["project", "add", &one, "ninth", "--json"],
            "COLAB_CAPACITY",
        );
        assert_eq!(project_rows(&pilot, &one), 8);
        assert_eq!(pilot.call(&["ls", "--json"])["membershipHead"], head);
        if serving {
            pilot.stop();
        }
    }
}
#[test]
fn pinned_pages_lead_the_list_in_pin_order_and_archive_or_delete_drops_the_pin() {
    for serving in [false, true] {
        let mut pilot = Pilot::new(None);
        if serving {
            pilot.start();
        }
        let one = titled_page(&pilot, "One");
        let two = titled_page(&pilot, "Two");
        let three = titled_page(&pilot, "Three");
        let head = pilot.call(&["ls", "--json"])["membershipHead"].clone();
        let ids = |pilot: &Pilot| -> Vec<String> {
            pilot.call(&["ls", "--json"])["pages"]
                .as_array()
                .unwrap()
                .iter()
                .map(|page| page["pageId"].as_str().unwrap().to_owned())
                .collect()
        };
        let pinned = |pilot: &Pilot| -> Vec<String> {
            pilot.call(&["ls", "--json"])["pages"]
                .as_array()
                .unwrap()
                .iter()
                .filter(|page| page["pinned"] == true)
                .map(|page| page["pageId"].as_str().unwrap().to_owned())
                .collect()
        };
        assert!(pinned(&pilot).is_empty());
        let first = pilot.call(&["pin", &three, "--json"]);
        assert_eq!(first["pageId"], three.as_str());
        assert_eq!(first["pinned"], true);
        assert_eq!(first["changed"], true);
        assert_eq!(pilot.call(&["pin", &one, "--json"])["changed"], true);
        assert_eq!(pilot.call(&["pin", &one, "--json"])["changed"], false);
        assert_eq!(pinned(&pilot), [three.clone(), one.clone()]);
        assert_eq!(&ids(&pilot)[..2], [three.clone(), one.clone()]);
        assert_eq!(
            pilot.call(&["ls", "--json"])["membershipHead"],
            head,
            "pins are not log statements"
        );
        let removed = pilot.call(&["unpin", &three, "--json"]);
        assert_eq!(removed["pinned"], false);
        assert_eq!(removed["changed"], true);
        assert_eq!(pilot.call(&["unpin", &three, "--json"])["changed"], false);
        assert_eq!(pinned(&pilot), std::slice::from_ref(&one));
        // Archive drops the pin, and an archived page cannot be pinned.
        pilot.call(&["archive", &one, "--json"]);
        assert!(pinned(&pilot).is_empty());
        failure(&pilot, &["pin", &one, "--json"], "COLAB_PAGE_ARCHIVED");
        // Delete drops it too, and the pin does not come back for the page that is left.
        pilot.call(&["pin", &two, "--json"]);
        pilot.call(&["delete", &two, "--yes", "--json"]);
        assert!(pinned(&pilot).is_empty());
        failure(&pilot, &["pin", PAGE, "--json"], "COLAB_PAGE_NOT_FOUND");
        if serving {
            pilot.stop();
        }
    }
}
#[test]
fn projects_can_be_created_empty_and_filter_the_page_list() {
    for serving in [false, true] {
        let mut pilot = Pilot::new(None);
        if serving {
            pilot.start();
        }
        let one = titled_page(&pilot, "One");
        let two = titled_page(&pilot, "Two");
        let head = pilot.call(&["ls", "--json"])["membershipHead"].clone();
        let created = pilot.call(&["project", "create", "launch", "--json"]);
        assert_eq!(created["name"], "launch");
        assert_eq!(created["changed"], true);
        assert_eq!(
            pilot.call(&["project", "create", "launch", "--json"])["changed"],
            false
        );
        failure(
            &pilot,
            &["project", "create", " lead", "--json"],
            "COLAB_INPUT_INVALID",
        );
        assert_eq!(
            pilot.call(&["project", "ls", "--json"])["projects"],
            json!([{"name":"launch","pages":0,"pinned":null,"releaseTagPrefix":null}])
        );
        assert_eq!(
            pilot.call(&["ls", "--project", "launch", "--json"])["pages"],
            json!([])
        );
        pilot.call(&["project", "add", &one, "launch", "--json"]);
        pilot.call(&["project", "add", &two, "other", "--json"]);
        let only = pilot.call(&["ls", "--project", "launch", "--json"]);
        let pages = only["pages"].as_array().unwrap();
        assert_eq!(pages.len(), 1);
        assert_eq!(pages[0]["pageId"], one.as_str());
        assert_eq!(only["projects"], json!(["launch", "other"]));
        failure(
            &pilot,
            &["ls", "--project", "nope", "--json"],
            "COLAB_PROJECT_NOT_FOUND",
        );
        // Deleting the project removes the grouping only: both pages remain.
        let deleted = pilot.call(&["project", "delete", "launch", "--json"]);
        assert_eq!(deleted["pages"], 1);
        failure(
            &pilot,
            &["ls", "--project", "launch", "--json"],
            "COLAB_PROJECT_NOT_FOUND",
        );
        let listed = pilot.call(&["ls", "--json"]);
        assert_eq!(listed["pages"].as_array().unwrap().len(), 2);
        assert_eq!(listed["projects"], json!(["other"]));
        assert_eq!(listed["membershipHead"], head);
        if serving {
            pilot.stop();
        }
    }
}
#[test]
fn renaming_or_deleting_a_project_changes_every_page_that_is_in_it_in_one_step() {
    for serving in [false, true] {
        let mut pilot = Pilot::new(None);
        if serving {
            pilot.start();
        }
        let one = titled_page(&pilot, "One");
        let two = titled_page(&pilot, "Two");
        pilot.call(&["project", "add", &one, "a", "b", "--json"]);
        pilot.call(&["project", "add", &two, "b", "c", "--json"]);
        // An archived page is still a page the list can show: rename and delete reach it.
        pilot.call(&["archive", &two, "--json"]);
        let renamed = pilot.call(&["project", "rename", "b", "d", "--json"]);
        assert_eq!(renamed["pages"], 2);
        let listed = pilot.call(&["ls", "--archived", "--json"]);
        let projects = |id: &str| {
            listed["pages"]
                .as_array()
                .unwrap()
                .iter()
                .find(|page| page["pageId"] == id)
                .unwrap()["projects"]
                .clone()
        };
        assert_eq!(projects(&one), json!(["a", "d"]));
        assert_eq!(projects(&two), json!(["c", "d"]));
        // Renaming onto a name the page already has merges the two.
        let merged = pilot.call(&["project", "rename", "a", "d", "--json"]);
        assert_eq!(merged["pages"], 1);
        assert_eq!(
            pilot.call(&["ls", "--archived", "--json"])["pages"]
                .as_array()
                .unwrap()
                .iter()
                .find(|page| page["pageId"] == one.as_str())
                .unwrap()["projects"],
            json!(["d"])
        );
        failure(
            &pilot,
            &["project", "rename", "nope", "x", "--json"],
            "COLAB_PROJECT_NOT_FOUND",
        );
        failure(
            &pilot,
            &["project", "rename", "d", " x", "--json"],
            "COLAB_INPUT_INVALID",
        );
        let deleted = pilot.call(&["project", "delete", "d", "--json"]);
        assert_eq!(deleted["pages"], 2);
        assert_eq!(
            pilot.call(&["project", "list", "--json"])["projects"],
            json!([{"name":"c","pages":1,"pinned":null,"releaseTagPrefix":null}])
        );
        failure(
            &pilot,
            &["project", "delete", "d", "--json"],
            "COLAB_PROJECT_NOT_FOUND",
        );
        // Deleting a page takes its assignments with it and the tombstone keeps none; the project stays.
        assert_eq!(project_rows(&pilot, &two), 1);
        pilot.call(&["delete", &two, "--yes", "--json"]);
        assert_eq!(project_rows(&pilot, &two), 0);
        assert_eq!(
            pilot.call(&["project", "list", "--json"])["projects"],
            json!([{"name":"c","pages":0,"pinned":null,"releaseTagPrefix":null}])
        );
        if serving {
            pilot.stop();
        }
    }
}

fn ranged_read_page(pilot: &Pilot, source: &str) -> String {
    let input = pilot.root.join("read-source.html");
    fs::write(&input, source).unwrap();
    pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Ranged source",
        "--layout",
        "column",
        "--file",
        input.to_str().unwrap(),
        "--no-open",
        "--json",
    ])["pageId"]
        .as_str()
        .unwrap()
        .into()
}
fn read_hash(bytes: &[u8]) -> String {
    use sha2::{Digest, Sha256};
    Sha256::digest(bytes)
        .iter()
        .map(|byte| format!("{byte:02x}"))
        .collect()
}
#[test]
fn page_read_ranges_search_and_source_files_share_exact_bytes_and_revision() {
    let pilot = Pilot::new(None);
    let source = "head\r\nélan\nmiddle\nélan\ntail\n";
    let id = ranged_read_page(&pilot, source);
    let whole = pilot.call(&["page", "read", &id, "--json"]);
    assert_eq!(whole["source"], source);
    let selected = pilot.call(&["page", "read", &id, "--lines", "2:4", "--json"]);
    assert_eq!(selected["source"], "élan\nmiddle\nélan\n");
    assert_eq!(
        selected["rangeSha256"],
        read_hash("élan\nmiddle\nélan\n".as_bytes())
    );
    assert_eq!(selected["lineStart"], 2);
    assert_eq!(selected["lineEnd"], 4);
    assert_eq!(selected["revision"], whole["revision"]);
    let search = pilot.call(&[
        "page",
        "read",
        &id,
        "--grep",
        "élan",
        "--context",
        "1",
        "--json",
    ]);
    assert_eq!(search["revision"], whole["revision"]);
    assert_eq!(search["matches"], 2);
    assert!(search.get("source").is_none());
    assert_eq!(search["blocks"].as_array().unwrap().len(), 1);
    assert_eq!(search["blocks"][0]["source"], source);
    assert_eq!(
        search["blocks"][0]["rangeSha256"],
        read_hash(source.as_bytes())
    );
    let none = pilot.call(&["page", "read", &id, "--grep", ".*", "--json"]);
    assert_eq!(none["matches"], 0);
    assert_eq!(none["blocks"], json!([]));
    for (name, range, expected) in [
        ("whole.html", None, source),
        ("range.html", Some("2:4"), "élan\nmiddle\nélan\n"),
    ] {
        let file = pilot.root.join(name);
        let mut args = vec![
            "page",
            "read",
            &id,
            "--out",
            file.to_str().unwrap(),
            "--json",
        ];
        if let Some(range) = range {
            args.extend(["--lines", range]);
        }
        let receipt = pilot.call(&args);
        assert_eq!(receipt["revision"], whole["revision"]);
        assert_eq!(receipt["bytes"], expected.len());
        assert_eq!(receipt["sha256"], read_hash(expected.as_bytes()));
        assert!(receipt.get("source").is_none());
        assert_eq!(fs::read(&file).unwrap(), expected.as_bytes());
        assert_eq!(
            fs::metadata(&file).unwrap().permissions().mode() & 0o777,
            0o600
        );
        assert_eq!(
            PathBuf::from(receipt["path"].as_str().unwrap()),
            file.canonicalize().unwrap()
        );
        let again = pilot.command().args(&args).output().unwrap();
        assert!(!again.status.success());
        assert_eq!(fs::read(&file).unwrap(), expected.as_bytes());
    }
    let plain = pilot
        .command()
        .args(["page", "read", &id])
        .output()
        .unwrap();
    assert!(plain.status.success());
    assert_eq!(plain.stdout, source.as_bytes());
    let numbered = pilot
        .command()
        .args(["page", "read", &id, "--lines", "2:2"])
        .output()
        .unwrap();
    assert!(numbered.status.success());
    assert!(
        String::from_utf8(numbered.stdout)
            .unwrap()
            .ends_with("2\télan\n")
    );
}
#[test]
fn page_read_refusals_publish_no_file_and_preserve_the_page() {
    use std::os::unix::ffi::OsStringExt;
    let pilot = Pilot::new(None);
    let id = ranged_read_page(&pilot, &"x".repeat(1001));
    let before = pilot.call(&["page", "read", &id, "--json"]);
    failure(
        &pilot,
        &["page", "read", &id, "--grep", "x", "--json"],
        "COLAB_READ_TOO_LARGE",
    );
    let out = pilot.root.join("never-created.html");
    failure(
        &pilot,
        &[
            "page",
            "read",
            &id,
            "--lines",
            "1:2",
            "--out",
            out.to_str().unwrap(),
            "--json",
        ],
        "COLAB_READ_RANGE",
    );
    assert!(!out.exists());
    let target = pilot.root.join("existing");
    fs::write(&target, b"keep").unwrap();
    let alias = pilot.root.join("alias");
    std::os::unix::fs::symlink(&target, &alias).unwrap();
    let output = pilot
        .command()
        .args([
            "page",
            "read",
            &id,
            "--out",
            alias.to_str().unwrap(),
            "--json",
        ])
        .output()
        .unwrap();
    assert!(!output.status.success());
    assert_eq!(fs::read(&target).unwrap(), b"keep");
    // Unix paths can contain invalid UTF-8. Exercise the publication boundary directly:
    // macOS refuses creating such a directory, and the CLI's argv is UTF-8.
    let invalid = pilot
        .root
        .join(std::ffi::OsString::from_vec(b"invalid-\xff".to_vec()));
    assert!(tmt_colab::export::publish_source(&invalid, b"not published").is_err());
    assert!(!invalid.exists());
    for directory_path in ["missing-dir/", "missing-dir/."] {
        let output = pilot
            .command()
            .args(["page", "read", &id, "--out", directory_path, "--json"])
            .output()
            .unwrap();
        assert!(!output.status.success());
        assert!(!pilot.root.join("missing-dir").exists());
    }
    let output = pilot
        .command()
        .args(["page", "read", &id, "--out", "../outside.html", "--json"])
        .output()
        .unwrap();
    assert!(!output.status.success());
    assert_eq!(pilot.call(&["page", "read", &id, "--json"]), before);
    assert!(!fs::read_dir(&pilot.root).unwrap().any(|entry| {
        entry
            .unwrap()
            .file_name()
            .to_string_lossy()
            .starts_with(".tmt-colab-source-")
    }));
}
#[test]
fn page_read_empty_and_huge_single_line_sources_have_exact_anchors() {
    let pilot = Pilot::new(None);
    for source in [String::new(), "x".repeat(1024 * 1024)] {
        let id = ranged_read_page(&pilot, &source);
        let selected = pilot.call(&["page", "read", &id, "--lines", "1:1", "--json"]);
        assert_eq!(selected["source"], source);
        assert_eq!(selected["rangeSha256"], read_hash(source.as_bytes()));
        failure(
            &pilot,
            &["page", "read", &id, "--lines", "2:2", "--json"],
            "COLAB_READ_RANGE",
        );
    }
}

#[test]
fn a_large_cached_list_reads_metadata_without_opening_page_content() {
    use tmt_colab::{
        keyring::{Keyring, Layout},
        store::Store,
    };
    let pilot = Pilot::new(None);
    let layout = Layout::open(&pilot.root.join("selected")).unwrap();
    let key = Keyring::open(&layout).unwrap();
    let mut store = Store::open(&layout).unwrap();
    let pages: Vec<_> = (1..=200)
        .map(|n| format!("10000000-0000-4000-8000-{n:012}"))
        .collect();
    // This is a metadata fixture: no page ciphertext or epoch secret is present. A list that
    // tries to inspect page content cannot produce these already-projected titles.
    for page in &pages {
        store.create_page(page).unwrap();
    }
    store
        .project_transaction(&key.space_id, &key.owner_public(), |tx| {
            for (n, page) in pages.iter().enumerate() {
                assert!(tx.record_page_title(
                    page,
                    "1:0:0:0",
                    &format!("Cached page {}", n + 1)
                )?);
            }
            Ok(())
        })
        .unwrap();
    drop(store);
    let stdout = pilot.root.join("list.json");
    let stderr = pilot.root.join("list.err");
    let started = Instant::now();
    let mut child = pilot
        .command()
        .args(["ls", "--json"])
        .stdout(fs::File::create(&stdout).unwrap())
        .stderr(fs::File::create(&stderr).unwrap())
        .spawn_owned()
        .unwrap();
    assert!(
        child
            .wait_until(started + Duration::from_secs(30))
            .unwrap()
            .success(),
        "stdout: {}; stderr: {}",
        fs::read_to_string(&stdout).unwrap(),
        fs::read_to_string(&stderr).unwrap(),
    );
    let elapsed = started.elapsed();
    assert!(fs::read(stderr).unwrap().is_empty());
    let listed: Value = serde_json::from_slice(&fs::read(stdout).unwrap()).unwrap();
    let rows = listed["pages"].as_array().unwrap();
    assert_eq!(rows.len(), 200);
    for (n, row) in rows.iter().enumerate() {
        assert_eq!(row["title"], format!("Cached page {}", n + 1));
        assert!(row.get("error").is_none(), "{row}");
        assert!(row.get("layout").is_none(), "{row}");
    }
    // Observation only: operation-count tests enforce the performance invariant without a
    // flaky wall-clock threshold. The owned command's deadline bounds hangs, not performance.
    eprintln!("200-page cached ls: {} us", elapsed.as_micros());
}

#[test]
fn project_pin_and_unpin_write_the_owners_list_and_ls_reports_each_place() {
    for serving in [false, true] {
        let mut pilot = Pilot::new(None);
        if serving {
            pilot.start();
        }
        titled_page(&pilot, "One");
        let places = |pilot: &Pilot| -> Vec<(String, Value)> {
            pilot.call(&["project", "ls", "--json"])["projects"]
                .as_array()
                .unwrap()
                .iter()
                .map(|project| {
                    (
                        project["name"].as_str().unwrap().to_owned(),
                        project["pinned"].clone(),
                    )
                })
                .collect()
        };
        for name in ["x", "y", "z"] {
            pilot.call(&["project", "create", name, "--json"]);
        }
        // Projects with no page never qualify for the automatic list: nothing is shown yet.
        let list = pilot.call(&["project", "ls", "--json"]);
        assert_eq!(list["pinsAutomatic"], true);
        assert!(places(&pilot).iter().all(|(_, place)| place.is_null()));
        // The first pin makes the list the owner's.
        let first = pilot.call(&["project", "pin", "x", "--json"]);
        assert_eq!(
            first,
            json!({"spaceId":first["spaceId"],"name":"x","pinned":true,"position":1,"changed":true})
        );
        assert_eq!(
            pilot.call(&["project", "ls", "--json"])["pinsAutomatic"],
            false
        );
        assert_eq!(
            pilot.call(&["project", "pin", "y", "--json"])["position"],
            2
        );
        assert_eq!(
            pilot.call(&["project", "pin", "z", "--position", "1", "--json"])["position"],
            1
        );
        // Pinning a pinned project moves it; the same place again changes nothing.
        assert_eq!(
            pilot.call(&["project", "pin", "x", "--position", "3", "--json"])["changed"],
            true
        );
        assert_eq!(
            pilot.call(&["project", "pin", "x", "--position", "3", "--json"])["changed"],
            false
        );
        assert_eq!(
            places(&pilot),
            [("x", json!(3)), ("y", json!(2)), ("z", json!(1))]
                .map(|(name, place)| (name.to_owned(), place))
        );
        let unpinned = pilot.call(&["project", "unpin", "y", "--json"]);
        assert_eq!(unpinned["pinned"], false);
        assert_eq!(unpinned["position"], Value::Null);
        assert_eq!(unpinned["changed"], true);
        assert_eq!(
            pilot.call(&["project", "unpin", "y", "--json"])["changed"],
            false
        );
        assert_eq!(
            places(&pilot),
            [("x", json!(2)), ("y", Value::Null), ("z", json!(1))]
                .map(|(name, place)| (name.to_owned(), place))
        );
        // Refusals change nothing: an unknown project, a place past the end, a name outside the grammar.
        failure(
            &pilot,
            &["project", "pin", "nope", "--json"],
            "COLAB_PROJECT_NOT_FOUND",
        );
        failure(
            &pilot,
            &["project", "unpin", "nope", "--json"],
            "COLAB_PROJECT_NOT_FOUND",
        );
        failure(
            &pilot,
            &["project", "pin", "y", "--position", "4", "--json"],
            "COLAB_INPUT_INVALID",
        );
        failure(
            &pilot,
            &["project", "pin", "y", "--position", "0", "--json"],
            "COLAB_INPUT_INVALID",
        );
        assert_eq!(places(&pilot)[1].1, Value::Null);
        // A pin follows a rename, and a delete takes it out; the list stays the owner's.
        pilot.call(&["project", "rename", "z", "w", "--json"]);
        assert_eq!(
            places(&pilot)
                .iter()
                .find(|(name, _)| name == "w")
                .unwrap()
                .1,
            json!(1)
        );
        pilot.call(&["project", "delete", "w", "--json"]);
        pilot.call(&["project", "delete", "x", "--json"]);
        let after = pilot.call(&["project", "ls", "--json"]);
        assert_eq!(after["pinsAutomatic"], false);
        assert_eq!(
            after["projects"],
            json!([{"name":"y","pages":0,"pinned":null,"releaseTagPrefix":null}])
        );
        if serving {
            pilot.stop();
        }
    }
}

#[test]
fn the_first_pin_keeps_the_automatic_list_that_was_showing_and_a_21st_pin_is_refused() {
    let pilot = Pilot::new(None);
    let one = titled_page(&pilot, "One");
    pilot.call(&["project", "add", &one, "used", "--json"]);
    pilot.call(&["project", "create", "idle", "--json"]);
    // The automatic list holds the project with an active page and not the empty one.
    let list = pilot.call(&["project", "ls", "--json"]);
    assert_eq!(list["pinsAutomatic"], true);
    assert_eq!(
        list["projects"],
        json!([{"name":"idle","pages":0,"pinned":null,"releaseTagPrefix":null},{"name":"used","pages":1,"pinned":1,"releaseTagPrefix":null}])
    );
    // Pinning the empty one adds to what was showing, instead of replacing it; and it is the owner's now.
    assert_eq!(
        pilot.call(&["project", "pin", "idle", "--json"])["position"],
        2
    );
    let list = pilot.call(&["project", "ls", "--json"]);
    assert_eq!(list["pinsAutomatic"], false);
    assert_eq!(
        list["projects"],
        json!([{"name":"idle","pages":0,"pinned":2,"releaseTagPrefix":null},{"name":"used","pages":1,"pinned":1,"releaseTagPrefix":null}])
    );
    // The human output names the place, and says when the list is automatic.
    let human = pilot.command().args(["project", "ls"]).output().unwrap();
    assert!(
        String::from_utf8_lossy(&human.stdout).contains("pinned 1"),
        "{human:?}"
    );
    // Unpinning a shown automatic project writes the rest.
    let fresh = Pilot::new(None);
    let two = titled_page(&fresh, "Two");
    fresh.call(&["project", "add", &two, "only", "--json"]);
    assert_eq!(
        fresh.call(&["project", "unpin", "only", "--json"])["changed"],
        true
    );
    let list = fresh.call(&["project", "ls", "--json"]);
    assert_eq!(list["pinsAutomatic"], false);
    assert_eq!(
        list["projects"],
        json!([{"name":"only","pages":1,"pinned":null,"releaseTagPrefix":null}])
    );
    // At most twenty: the 21st pin is refused and no older pin is dropped.
    let full = Pilot::new(None);
    titled_page(&full, "Three");
    for n in 0..21 {
        full.call(&["project", "create", &format!("p{n:02}"), "--json"]);
    }
    for n in 0..20 {
        full.call(&["project", "pin", &format!("p{n:02}"), "--json"]);
    }
    failure(
        &full,
        &["project", "pin", "p20", "--json"],
        "COLAB_CAPACITY",
    );
    let kept = full.call(&["project", "ls", "--json"]);
    assert_eq!(
        kept["projects"]
            .as_array()
            .unwrap()
            .iter()
            .filter(|project| !project["pinned"].is_null())
            .count(),
        20
    );
}

#[test]
fn page_edit_lock_cli_replaces_and_unlocks_and_stale_requires_observed_nonactive_holder() {
    let pilot = Pilot::new(None);
    fs::write(
        pilot.root.join("source.html"),
        "<h1>Project notes</h1><p>Keep this passage</p>",
    )
    .unwrap();
    let run = |args: &[&str]| {
        let output = pilot.command().args(args).output().unwrap();
        let value: Value = serde_json::from_slice(&output.stdout)
            .unwrap_or_else(|_| panic!("{}", String::from_utf8_lossy(&output.stderr)));
        (output.status.success(), value)
    };
    let (ok, created) = run(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Locked page",
        "--layout",
        "column",
        "--file",
        pilot.root.join("source.html").to_str().unwrap(),
        "--json",
    ]);
    assert!(ok, "{created}");
    let page = created["pageId"].as_str().unwrap();
    let (ok, first) = run(&[
        "page",
        "lock",
        page,
        "--find",
        "Keep this passage",
        "--json",
    ]);
    assert!(ok, "{first}");
    let old = first["locks"][0]["lockId"].as_str().unwrap();
    let (ok, second) = run(&["page", "lock", page, "--whole", "--json"]);
    assert!(ok, "{second}");
    let current = second["locks"][0]["lockId"].as_str().unwrap();
    assert_ne!(current, old);
    let (ok, read) = run(&["page", "read", page, "--json"]);
    assert!(ok, "{read}");
    assert_eq!(read["editLocks"].as_array().unwrap().len(), 1);
    assert_eq!(read["editLocks"][0]["lockId"], current);
    let holder = "50000000-0000-1000-8000-000000000001";
    let observe = |presence: &str, activity: &str| {
        fs::write(pilot.root.join("presence"),json!({"identities":[{"id":holder,"presence":presence,"session":{"activity":{"state":activity}}}]}).to_string()).unwrap()
    };
    observe("active", "idle");
    fs::write(
        pilot.root.join("publisher"),
        json!({"identity":{"name":"Other agent","id":"50000000-0000-1000-8000-000000000002"}})
            .to_string(),
    )
    .unwrap();
    let (ok, denied) = run(&["page", "unlock", page, current, "--json"]);
    assert!(!ok);
    assert_eq!(denied["error"]["code"], "COLAB_LOCK_HELD");
    let (ok, denied) = run(&["page", "unlock", page, current, "--stale", "--json"]);
    assert!(!ok);
    assert_eq!(denied["error"]["code"], "COLAB_LOCK_HELD");
    for (presence, activity) in [("offline", "idle"), ("active", "ended")] {
        observe(presence, activity);
        let (ok, read) = run(&["page", "read", page, "--json"]);
        assert!(ok);
        assert!(read.get("editLocks").is_none());
    }
    // A failed observation never turns into permission to clear a holder's lock.
    observe("active", "idle");
    fs::write(pilot.root.join("presence-status"), "9").unwrap();
    let (ok, read) = run(&["page", "read", page, "--json"]);
    assert!(ok);
    assert_eq!(read["editLocks"][0]["lockId"], current);
    let (ok, _) = run(&["page", "unlock", page, current, "--stale", "--json"]);
    assert!(!ok);
    fs::remove_file(pilot.root.join("presence-status")).unwrap();
    // Unknown keeps the read projection but permits the explicit stale recovery.
    observe("unknown", "unknown");
    let (ok, read) = run(&["page", "read", page, "--json"]);
    assert!(ok);
    assert_eq!(read["editLocks"][0]["lockId"], current);
    let (ok, unlocked) = run(&["page", "unlock", page, current, "--stale", "--json"]);
    assert!(ok, "{unlocked}");
    assert_eq!(unlocked["changed"], true);
    assert_eq!(unlocked["locks"][0]["released"], true);
    let (ok, read) = run(&["page", "read", page, "--json"]);
    assert!(ok);
    assert!(read.get("editLocks").is_none());
    assert_eq!(
        read["source"],
        "<h1>Project notes</h1><p>Keep this passage</p>"
    );
    let (ok, again) = run(&["page", "unlock", page, current, "--stale", "--json"]);
    assert!(ok, "{again}");
    assert_eq!(again["changed"], false);
    let (ok, bad) = run(&["page", "lock", page, "--find", "missing", "--json"]);
    assert!(!ok);
    assert_eq!(bad["error"]["code"], "COLAB_INPUT_INVALID");
}

fn durable_page_locks(pilot: &Pilot, page: &str) -> Vec<tmt_colab::edit_lock::Action> {
    use tmt_colab::{
        decoder::Decoder,
        keyring::{Keyring, Layout},
        store::Store,
    };
    let layout = Layout::existing(&pilot.root.join("selected"))
        .unwrap()
        .unwrap();
    let key = Keyring::read(&layout).unwrap();
    let store = Store::read(&layout).unwrap();
    let mut decoder = Decoder::with_config(support::decoder_config(BINARY.into())).unwrap();
    let locks = tmt_colab::edit_locks::read(&store, &key, page, &mut decoder)
        .unwrap()
        .locks;
    store.close().unwrap();
    locks
}

#[test]
fn holder_patch_releases_a_disjoint_quote_in_the_same_list_item_only_after_success() {
    for serving in [false, true] {
        let mut pilot = Pilot::new(None);
        let source = "<ul><li><b>System search:</b> Alpha passage</li></ul>";
        fs::write(pilot.root.join("source.html"), source).unwrap();
        let created = pilot.call(&[
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Patch lock",
            "--layout",
            "column",
            "--file",
            pilot.root.join("source.html").to_str().unwrap(),
            "--no-open",
            "--json",
        ]);
        let page = created["pageId"].as_str().unwrap();
        if serving {
            pilot.start();
        }
        let locked = pilot.call(&[
            "page",
            "lock",
            page,
            "--find",
            "<b>System search:</b>",
            "--json",
        ]);
        let lock = locked["locks"][0]["lockId"].as_str().unwrap();
        let patch = |find: &str, replace: &str| {
            let output = pilot
                .command()
                .env("TMT_AGENT", "1")
                .args([
                    "page",
                    "patch",
                    page,
                    "--find",
                    find,
                    "--replace",
                    replace,
                    "--json",
                ])
                .output()
                .unwrap();
            (
                output.status.success(),
                serde_json::from_slice::<Value>(&output.stdout).unwrap(),
            )
        };
        let (ok, failed) = patch("missing", "no");
        assert!(!ok, "{failed}");
        assert_eq!(failed["error"]["code"], "COLAB_PATCH_CONFLICT");
        let kept = durable_page_locks(&pilot, page);
        assert_eq!(kept.len(), 1);
        assert_eq!(kept[0].lock_id, lock);
        assert!(!kept[0].released);
        let (ok, patched) = patch("Alpha passage", "Beta passage");
        assert!(ok, "{patched}");
        assert_eq!(patched["lockRelease"]["confirmed"], true);
        assert_eq!(patched["lockRelease"]["released"], json!([lock]));
        assert!(patched["lockRelease"].get("warning").is_none());
        assert_ne!(
            patched["operationId"],
            patched["lockRelease"]["operationId"]
        );
        let released = durable_page_locks(&pilot, page);
        assert_eq!(released.len(), 1);
        assert_eq!(released[0].lock_id, lock);
        assert!(released[0].released);
        let read = pilot.call(&["page", "read", page, "--json"]);
        assert_eq!(read["source"], source.replace("Alpha", "Beta"));
        assert!(read.get("editLocks").is_none());
        assert_eq!(read["revision"], patched["revision"]);
        if serving {
            pilot.stop();
        }
    }
}

#[test]
fn agent_patch_without_canonical_identity_skips_acquisition_and_releases_nothing() {
    for serving in [false, true] {
        for missing_id in [false, true] {
            for held in [false, true] {
                let mut pilot = Pilot::new(None);
                fs::write(pilot.root.join("source.html"), "<p>Locked</p><p>Before</p>").unwrap();
                let created = pilot.call(&[
                    "page",
                    "create",
                    "--html",
                    "--reason",
                    "Exercise the HTML source path",
                    "--title",
                    "Unresolved patch caller",
                    "--layout",
                    "column",
                    "--file",
                    pilot.root.join("source.html").to_str().unwrap(),
                    "--no-open",
                    "--json",
                ]);
                let page = created["pageId"].as_str().unwrap();
                if held {
                    pilot.call(&["page", "lock", page, "--find", "Locked", "--json"]);
                    fs::write(
                        pilot.root.join("presence"),
                        json!({"identities":[{
                            "id":"50000000-0000-1000-8000-000000000001", "presence":"active",
                            "session":{"activity":{"state":"idle"}}
                        }]})
                        .to_string(),
                    )
                    .unwrap();
                }
                let before = serde_json::to_value(durable_page_locks(&pilot, page)).unwrap();
                if serving {
                    pilot.start();
                }
                if missing_id {
                    fs::write(
                        pilot.root.join("publisher"),
                        json!({"identity":{"name":"Display only"}}).to_string(),
                    )
                    .unwrap();
                } else {
                    fs::remove_file(pilot.root.join("publisher")).unwrap();
                }
                let output = pilot
                    .command()
                    .env("TMT_AGENT", "1")
                    .args([
                        "page",
                        "patch",
                        page,
                        "--find",
                        "Before",
                        "--replace",
                        "After",
                        "--json",
                    ])
                    .output()
                    .unwrap();
                let patched: Value = serde_json::from_slice(&output.stdout).unwrap();
                assert!(
                    output.status.success(),
                    "serving={serving}, missing_id={missing_id}, held={held}: {patched}"
                );
                assert!(patched.get("lockRelease").is_none(), "{patched}");
                assert_eq!(
                    pilot.call(&["page", "read", page, "--json"])["source"],
                    "<p>Locked</p><p>After</p>"
                );
                assert_eq!(
                    serde_json::to_value(durable_page_locks(&pilot, page)).unwrap(),
                    before
                );
                if held {
                    let output = pilot
                        .command()
                        .env("TMT_AGENT", "1")
                        .args([
                            "page",
                            "patch",
                            page,
                            "--find",
                            "Locked",
                            "--replace",
                            "Changed",
                            "--json",
                        ])
                        .output()
                        .unwrap();
                    let refused: Value = serde_json::from_slice(&output.stdout).unwrap();
                    assert!(!output.status.success(), "{refused}");
                    assert_eq!(refused["error"]["code"], "COLAB_REGION_LOCKED");
                    assert_eq!(
                        pilot.call(&["page", "read", page, "--json"])["source"],
                        "<p>Locked</p><p>After</p>"
                    );
                    assert_eq!(
                        serde_json::to_value(durable_page_locks(&pilot, page)).unwrap(),
                        before
                    );
                }
                if serving {
                    pilot.stop();
                }
            }
        }
    }
}

#[test]
fn agent_patch_auto_lock_publishes_acquisition_before_content_and_release_after_commit() {
    for serving in [false, true] {
        for form in [
            "find",
            "find-file",
            "lines",
            "diff",
            "long-find",
            "pairs",
            "noop",
        ] {
            let mut pilot = Pilot::new(None);
            let find = if form == "long-find" {
                "x".repeat(tmt_colab::limits::COMMENT_BODY_BYTES + 1)
            } else {
                "Before".into()
            };
            let source = format!("<p>{find}</p>\n<p>Elsewhere</p>\n");
            fs::write(pilot.root.join("source.html"), &source).unwrap();
            let created = pilot.call(&[
                "page",
                "create",
                "--html",
                "--reason",
                "Exercise the HTML source path",
                "--title",
                "Auto lock",
                "--layout",
                "column",
                "--file",
                pilot.root.join("source.html").to_str().unwrap(),
                "--no-open",
                "--json",
            ]);
            let page = created["pageId"].as_str().unwrap();
            if serving {
                pilot.start();
            }
            // Identity observation is an existing seam before content preparation. Read through
            // the real CLI there with the original fixture core, so no recursive wrapper or timer.
            let wrapper = pilot.root.join("core-lock-observer");
            let captured = pilot.root.join("before-content.json");
            let script = format!(
                r#"#!/bin/sh
if [ "$1 $2 $3" = 'identity show --json' ]; then
TMT_EXECUTABLE={core} {binary} page read {page} --json > {captured} || exit 9
fi
exec {core} "$@"
"#,
                core = quote(pilot.root.join("core").to_str().unwrap()),
                binary = quote(BINARY),
                page = quote(page),
                captured = quote(captured.to_str().unwrap())
            );
            tmt_test_support::write_executable(&wrapper, script.as_bytes(), 0o700).unwrap();
            let mut args = vec![
                "page".to_owned(),
                "patch".into(),
                page.into(),
                "--json".into(),
            ];
            match form {
                "lines" => {
                    let read = pilot.call(&["page", "read", page, "--lines", "1:1", "--json"]);
                    fs::write(pilot.root.join("replacement"), "<p>After</p>\n").unwrap();
                    args.extend([
                        "--lines".into(),
                        "1:1".into(),
                        "--range-sha256".into(),
                        read["rangeSha256"].as_str().unwrap().into(),
                        "--file".into(),
                        pilot.root.join("replacement").display().to_string(),
                    ]);
                }
                "diff" => {
                    fs::write(
                        pilot.root.join("patch.diff"),
                        "@@ -1 +1 @@\n-<p>Before</p>\n+<p>After</p>\n",
                    )
                    .unwrap();
                    args.extend([
                        "--diff".into(),
                        pilot.root.join("patch.diff").display().to_string(),
                    ]);
                }
                "find-file" => {
                    fs::write(pilot.root.join("find"), &find).unwrap();
                    args.extend([
                        "--find-file".into(),
                        pilot.root.join("find").display().to_string(),
                        "--replace".into(),
                        "After".into(),
                    ]);
                }
                _ => {
                    args.extend([
                        "--find".into(),
                        find.clone(),
                        "--replace".into(),
                        if form == "noop" {
                            find.clone()
                        } else {
                            "After".into()
                        },
                    ]);
                    if form == "pairs" {
                        args.extend([
                            "--find".into(),
                            "Elsewhere".into(),
                            "--replace".into(),
                            "Also changed".into(),
                        ]);
                    }
                }
            }
            // A caller's revision remains valid through this command's own acquisition.
            let before = pilot.call(&["page", "read", page, "--json"]);
            args.extend([
                "--expected-revision".into(),
                before["revision"].as_str().unwrap().into(),
            ]);
            let output = pilot
                .command()
                .env("TMT_AGENT", "1")
                .env("TMT_EXECUTABLE", wrapper)
                .args(&args)
                .output()
                .unwrap();
            let saved: Value = serde_json::from_slice(&output.stdout).unwrap();
            assert!(output.status.success(), "{form}/{serving}: {saved}");
            let acquired: Value = serde_json::from_slice(&fs::read(captured).unwrap()).unwrap();
            assert_eq!(acquired["source"], source);
            let lock = &acquired["editLocks"][0];
            assert_eq!(lock["released"], false, "{acquired}");
            if matches!(form, "find" | "find-file" | "noop") {
                assert_eq!(lock["target"]["exact"], find);
            } else {
                assert_eq!(lock["target"], json!({"whole":true}));
            }
            assert_eq!(saved["lockRelease"]["confirmed"], true);
            assert_eq!(saved["lockRelease"]["released"], json!([lock["lockId"]]));
            let released = durable_page_locks(&pilot, page);
            assert_eq!(released.len(), 1);
            assert!(released[0].released);
            assert_eq!(released[0].lock_id, lock["lockId"].as_str().unwrap());
            assert_eq!(released[0].revision, "2");
            let read = pilot.call(&["page", "read", page, "--json"]);
            let expected = source.replace(&find, if form == "noop" { &find } else { "After" });
            assert_eq!(saved["changed"], form != "noop");
            assert_eq!(
                read["source"],
                if form == "pairs" {
                    expected.replace("Elsewhere", "Also changed")
                } else {
                    expected
                }
            );
            assert_eq!(read["revision"], saved["revision"]);
            if serving {
                pilot.stop();
            }
        }
    }
}

#[test]
fn agent_patch_auto_lock_is_visible_during_evaluation_and_released_when_evaluation_fails() {
    for strict in [false, true] {
        let mut pilot = Pilot::new(None);
        fs::write(pilot.root.join("source.html"), "<p>Before</p>").unwrap();
        let created = pilot.call(&[
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Failed patch lock",
            "--layout",
            "column",
            "--file",
            pilot.root.join("source.html").to_str().unwrap(),
            "--no-open",
            "--json",
        ]);
        let page = created["pageId"].as_str().unwrap();
        pilot.start();
        let path = pilot.root.join("selected/colab/door.sock");
        let real = pilot.root.join("selected/colab/real.sock");
        fs::rename(&path, &real).unwrap();
        let listener = UnixListener::bind(&path).unwrap();
        fs::set_permissions(&path, fs::Permissions::from_mode(0o600)).unwrap();
        let mut observe = pilot.command();
        observe.args(["page", "read", page, "--json"]);
        let observer = thread::spawn(move || {
            let (mut client, _) = listener.accept().unwrap();
            client
                .set_read_timeout(Some(Duration::from_secs(5)))
                .unwrap();
            let request = read_publication_request(&mut client);
            let mut server = UnixStream::connect(&real).unwrap();
            server
                .set_read_timeout(Some(Duration::from_secs(5)))
                .unwrap();
            server.write_all(&request).unwrap();
            server.shutdown(std::net::Shutdown::Write).unwrap();
            let mut reply = Vec::new();
            server.read_to_end(&mut reply).unwrap();
            assert!(reply.starts_with(b"HTTP/1.1 200"));
            // Acquisition is committed, but its reply has not reached the patch. This
            // real read therefore observes the lock before evaluation can begin.
            let output = observe.output().unwrap();
            assert!(output.status.success());
            let acquired: Value = serde_json::from_slice(&output.stdout).unwrap();
            fs::remove_file(&path).unwrap();
            fs::rename(&real, &path).unwrap();
            client.write_all(&reply).unwrap();
            acquired
        });
        let dirty = dirty_page();
        let mut command = pilot.command();
        command.env("TMT_AGENT", "1").args([
            "page",
            "patch",
            page,
            "--find",
            if strict { "Before" } else { "missing" },
            "--replace",
            if strict { &dirty } else { "no" },
            "--json",
        ]);
        if strict {
            command.arg("--strict");
        }
        let output = command.output().unwrap();
        let acquired = observer.join().unwrap();
        let failed: Value = serde_json::from_slice(&output.stdout).unwrap();
        assert!(!output.status.success(), "{failed}");
        assert_eq!(
            failed["error"]["code"],
            if strict {
                "COLAB_PAGE_CHECK"
            } else {
                "COLAB_PATCH_CONFLICT"
            }
        );
        if strict {
            assert!(!failed["findings"].as_array().unwrap().is_empty());
        }
        let lock = &acquired["editLocks"][0];
        assert_eq!(lock["released"], false);
        assert_eq!(lock["revision"], "1");
        assert_eq!(acquired["source"], "<p>Before</p>");
        let released = durable_page_locks(&pilot, page);
        assert_eq!(released.len(), 1);
        assert!(released[0].released);
        assert_eq!(released[0].revision, "2");
        assert_eq!(released[0].lock_id, lock["lockId"].as_str().unwrap());
        assert_eq!(
            pilot.call(&["page", "read", page, "--json"])["source"],
            "<p>Before</p>"
        );
        // The same failure must preserve a lock announced before this command.
        let explicit = pilot.call(&["page", "lock", page, "--whole", "--json"]);
        let mut command = pilot.command();
        command.env("TMT_AGENT", "1").args([
            "page",
            "patch",
            page,
            "--find",
            if strict { "Before" } else { "missing" },
            "--replace",
            if strict { &dirty } else { "no" },
            "--json",
        ]);
        if strict {
            command.arg("--strict");
        }
        let output = command.output().unwrap();
        let failed: Value = serde_json::from_slice(&output.stdout).unwrap();
        assert!(!output.status.success(), "{failed}");
        assert_eq!(
            failed["error"]["code"],
            if strict {
                "COLAB_PAGE_CHECK"
            } else {
                "COLAB_PATCH_CONFLICT"
            }
        );
        assert_eq!(
            serde_json::to_value(durable_page_locks(&pilot, page)).unwrap(),
            explicit["locks"]
        );
        assert_eq!(
            pilot.call(&["page", "read", page, "--json"])["source"],
            "<p>Before</p>"
        );
        pilot.stop();
    }
}

#[test]
fn agent_patch_reports_failed_automatic_cleanup_without_hiding_the_original_error() {
    for json_output in [false, true] {
        let mut pilot = Pilot::new(None);
        fs::write(pilot.root.join("source.html"), "<p>Before</p>").unwrap();
        let created = pilot.call(&[
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Cleanup failure",
            "--layout",
            "column",
            "--file",
            pilot.root.join("source.html").to_str().unwrap(),
            "--no-open",
            "--json",
        ]);
        let page = created["pageId"].as_str().unwrap();
        pilot.start();
        let path = pilot.root.join("selected/colab/door.sock");
        let real = pilot.root.join("selected/colab/displaced.sock");
        let wrapper = pilot.root.join("core-displace-socket");
        let script = format!(
            r#"#!/bin/sh
if [ "$1 $2 $3" = 'identity show --json' ]; then
if [ -f {observed} ] && [ ! -f {displaced} ]; then
: > {displaced}
mv {path} {real} || exit 9
fi
: > {observed}
fi
exec {core} "$@"
"#,
            core = quote(pilot.root.join("core").to_str().unwrap()),
            path = quote(path.to_str().unwrap()),
            real = quote(real.to_str().unwrap()),
            observed = quote(pilot.root.join("observed").to_str().unwrap()),
            displaced = quote(pilot.root.join("displaced").to_str().unwrap())
        );
        tmt_test_support::write_executable(&wrapper, script.as_bytes(), 0o700).unwrap();
        let mut command = pilot.command();
        command
            .env("TMT_AGENT", "1")
            .env("TMT_EXECUTABLE", wrapper)
            .args([
                "page",
                "patch",
                page,
                "--find",
                "Before",
                "--replace",
                "After",
            ]);
        if json_output {
            command.arg("--json");
        }
        let output = command.output().unwrap();
        fs::rename(real, path).unwrap();
        assert!(!output.status.success());
        let kept = durable_page_locks(&pilot, page);
        assert_eq!(kept.len(), 1);
        assert!(!kept[0].released);
        let unlock = format!("tmt colab page unlock {page} {}", kept[0].lock_id);
        let message = if json_output {
            let failed: Value = serde_json::from_slice(&output.stdout).unwrap();
            assert_eq!(failed["error"]["code"], "COLAB_UNAVAILABLE");
            assert_eq!(failed["lockRelease"]["confirmed"], false);
            assert_eq!(failed["lockRelease"]["released"], json!([]));
            assert!(
                failed["lockRelease"]["warning"]
                    .as_str()
                    .unwrap()
                    .contains(&unlock)
            );
            failed["error"]["message"].as_str().unwrap().to_owned()
        } else {
            String::from_utf8(output.stderr).unwrap()
        };
        assert!(message.contains("no offline fallback"), "{message}");
        assert!(
            message.contains("automatic lock release was not confirmed"),
            "{message}"
        );
        assert!(message.contains(&unlock), "{message}");
        assert!(message.contains("Do not repeat the patch"), "{message}");
        assert_eq!(
            pilot.call(&["page", "read", page, "--json"])["source"],
            "<p>Before</p>"
        );
        pilot.stop();
    }
}

#[test]
fn agent_patch_auto_lock_refuses_stale_input_and_never_replays_an_uncertain_acquisition() {
    let mut pilot = Pilot::new(None);
    fs::write(pilot.root.join("source.html"), "<p>Before</p>").unwrap();
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Acquisition failure",
        "--layout",
        "column",
        "--file",
        pilot.root.join("source.html").to_str().unwrap(),
        "--no-open",
        "--json",
    ]);
    let page = created["pageId"].as_str().unwrap();
    let before = pilot.call(&["page", "read", page, "--json"]);
    let args = [
        "page",
        "patch",
        page,
        "--find",
        "Before",
        "--replace",
        "After",
        "--json",
    ];
    let stale = format!("v1:{}", "0".repeat(64));
    let output = pilot
        .command()
        .env("TMT_AGENT", "1")
        .args(args)
        .args(["--expected-revision", &stale])
        .output()
        .unwrap();
    let refused: Value = serde_json::from_slice(&output.stdout).unwrap();
    assert!(!output.status.success(), "{refused}");
    assert_eq!(refused["error"]["code"], "COLAB_STALE_BASE");
    assert_eq!(pilot.call(&["page", "read", page, "--json"]), before);
    assert!(durable_page_locks(&pilot, page).is_empty());
    pilot.start();
    // The existing interposer drops the first request without forwarding it. The
    // lost automatic acquisition must stop the command, never fall back to local
    // publication or proceed to content while the real serving writer is available.
    let interposer = Interposer::start(&pilot, false);
    let output = pilot
        .command()
        .env("TMT_AGENT", "1")
        .args(args)
        .output()
        .unwrap();
    interposer.finish();
    let unknown: Value = serde_json::from_slice(&output.stdout).unwrap();
    assert!(!output.status.success(), "{unknown}");
    assert_eq!(unknown["error"]["code"], "COLAB_OUTCOME_UNKNOWN");
    assert!(
        unknown["error"]["message"]
            .as_str()
            .unwrap()
            .contains("operation ")
    );
    assert_eq!(pilot.call(&["page", "read", page, "--json"]), before);
    assert!(durable_page_locks(&pilot, page).is_empty());
    pilot.stop();
}

#[test]
fn agent_patch_keeps_its_disjoint_lock_when_caller_observation_is_lost() {
    let pilot = Pilot::new(None);
    fs::write(pilot.root.join("source.html"), "<p>Locked</p><p>Before</p>").unwrap();
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Lost caller",
        "--layout",
        "column",
        "--file",
        pilot.root.join("source.html").to_str().unwrap(),
        "--no-open",
        "--json",
    ]);
    let page = created["pageId"].as_str().unwrap();
    let locked = pilot.call(&["page", "lock", page, "--find", "Locked", "--json"]);
    let wrapper = pilot.root.join("core-lost-caller");
    let script = format!(
        r#"#!/bin/sh
if [ "$1 $2 $3" = 'identity show --json' ]; then
if [ -f {observed} ]; then exit 9; fi
: > {observed}
fi
exec {core} "$@"
"#,
        core = quote(pilot.root.join("core").to_str().unwrap()),
        observed = quote(pilot.root.join("caller-observed").to_str().unwrap())
    );
    tmt_test_support::write_executable(&wrapper, script.as_bytes(), 0o700).unwrap();
    let output = pilot
        .command()
        .env("TMT_AGENT", "1")
        .env("TMT_EXECUTABLE", wrapper)
        .args([
            "page",
            "patch",
            page,
            "--find",
            "Before",
            "--replace",
            "After",
            "--json",
        ])
        .output()
        .unwrap();
    let patched: Value = serde_json::from_slice(&output.stdout).unwrap();
    assert!(output.status.success(), "{patched}");
    assert!(patched.get("lockRelease").is_none());
    assert_eq!(
        pilot.call(&["page", "read", page, "--json"])["source"],
        "<p>Locked</p><p>After</p>"
    );
    let kept = durable_page_locks(&pilot, page);
    assert_eq!(serde_json::to_value(kept).unwrap(), locked["locks"]);
}

#[test]
fn repeated_lock_unlock_and_compaction_keep_one_current_holder_cell() {
    let pilot = Pilot::new(None);
    let run = |args: &[&str]| {
        let output = pilot.command().args(args).output().unwrap();
        let value: Value = serde_json::from_slice(&output.stdout).unwrap();
        assert!(output.status.success(), "{value}");
        value
    };
    let created = run(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Bounded locks",
        "--layout",
        "column",
        "--no-open",
        "--json",
    ]);
    let page = created["pageId"].as_str().unwrap();
    for _ in 0..20 {
        run(&["page", "lock", page, "--whole", "--json"]);
        run(&["page", "unlock", page, "--json"]);
    }
    let layout = tmt_colab::keyring::Layout::existing(&pilot.root.join("selected"))
        .unwrap()
        .unwrap();
    let key = tmt_colab::keyring::Keyring::read(&layout).unwrap();
    let store = tmt_colab::store::Store::read(&layout).unwrap();
    let mut decoder =
        tmt_colab::decoder::Decoder::with_config(support::decoder_config(BINARY.into())).unwrap();
    let before = tmt_colab::edit_locks::read(&store, &key, page, &mut decoder).unwrap();
    assert_eq!(before.locks.len(), 1);
    assert_eq!(before.locks[0].revision, "40");
    assert!(before.locks[0].released);
    store.close().unwrap();
    let compacted = run(&["page", "compact", page, "--json"]);
    let store = tmt_colab::store::Store::read(&layout).unwrap();
    let after = tmt_colab::edit_locks::read(&store, &key, page, &mut decoder).unwrap();
    assert_eq!(
        serde_json::to_value(&after.locks).unwrap(),
        serde_json::to_value(&before.locks).unwrap()
    );
    store.close().unwrap();
    assert_eq!(compacted["compacted"], true);
    assert!(
        compacted["before"]["updates"].as_u64().unwrap()
            > compacted["after"]["updates"].as_u64().unwrap(),
        "{compacted}"
    );
    assert!(
        compacted["after"]["checkpointBytes"].as_u64().unwrap() < 2048,
        "{compacted}"
    );
}

#[test]
fn a_failed_post_patch_release_reports_saved_content_and_the_captured_unlock_command() {
    use tmt_colab::{
        decoder::{Decoder, OwnRecord},
        keyring::{Keyring, Layout},
        page,
        store::Store,
    };
    let pilot = Pilot::new(None);
    fs::write(pilot.root.join("source.html"), "<p>Before</p>").unwrap();
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Release failure",
        "--layout",
        "column",
        "--file",
        pilot.root.join("source.html").to_str().unwrap(),
        "--no-open",
        "--json",
    ]);
    let id = created["pageId"].as_str().unwrap();
    let locked = pilot.call(&["page", "lock", id, "--whole", "--json"]);
    let lock_id = locked["locks"][0]["lockId"].as_str().unwrap();
    // A valid exhausted revision deterministically refuses the follow-up own publication,
    // without adding a production failpoint or interfering with the content commit.
    {
        let layout = Layout::existing(&pilot.root.join("selected"))
            .unwrap()
            .unwrap();
        let _lock = layout.serve_lock().unwrap();
        let key = Keyring::read(&layout).unwrap();
        let mut store = Store::write_existing(&layout).unwrap();
        let mut decoder = Decoder::with_config(support::decoder_config(BINARY.into())).unwrap();
        let mut record = locked["locks"][0].clone();
        record["revision"] = json!(tmt_colab::limits::MAX_SEQUENCE.to_string());
        let record = OwnRecord {
            root: "messages".into(),
            key: format!("{}:edit-lock", record["holder"]["id"].as_str().unwrap()),
            value: record,
        };
        let now = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .unwrap()
            .as_millis() as u64;
        let frozen =
            page::prepare_own_records(&store, &key, id, &[record], &mut decoder, now).unwrap();
        page::commit_publication(
            &mut store,
            &key,
            frozen.job(),
            frozen.packet(),
            frozen.chain(),
            now,
        )
        .unwrap();
        store.close().unwrap();
    }
    let patched = pilot.call(&[
        "page",
        "patch",
        id,
        "--find",
        "<p>Before</p>",
        "--replace",
        "<p>Saved once</p>",
        "--json",
    ]);
    assert_eq!(patched["lockRelease"]["confirmed"], false);
    assert_eq!(patched["lockRelease"]["released"], json!([]));
    let warning = patched["lockRelease"]["warning"].as_str().unwrap();
    assert!(
        warning.contains(&format!("tmt colab page unlock {id} {lock_id}")),
        "{warning}"
    );
    assert!(warning.contains("Do not repeat the patch"));
    let read = pilot.call(&["page", "read", id, "--json"]);
    assert_eq!(read["source"], "<p>Saved once</p>");
    assert_eq!(read["editLocks"][0]["lockId"], lock_id);
    assert_eq!(read["revision"], patched["revision"]);
}

#[test]
fn retired_local_writer_holder_is_hidden_and_can_be_unlocked_by_another_identity() {
    let pilot = Pilot::new(None);
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Retired holder",
        "--layout",
        "column",
        "--no-open",
        "--json",
    ]);
    let page = created["pageId"].as_str().unwrap();
    let locked = pilot.call(&["page", "lock", page, "--whole", "--json"]);
    let lock_id = locked["locks"][0]["lockId"].as_str().unwrap();
    fs::write(
        pilot.root.join("presence"),
        json!({"identities":[]}).to_string(),
    )
    .unwrap();
    let read = pilot.call(&["page", "read", page, "--json"]);
    assert!(read.get("editLocks").is_none(), "{read}");
    fs::write(
        pilot.root.join("publisher"),
        json!({"identity":{"name":"Recovery agent","id":"50000000-0000-1000-8000-000000000002"}})
            .to_string(),
    )
    .unwrap();
    let released = pilot.call(&["page", "unlock", page, lock_id, "--stale", "--json"]);
    assert_eq!(released["locks"][0]["released"], true);
    assert!(
        pilot
            .call(&["page", "read", page, "--json"])
            .get("editLocks")
            .is_none()
    );
}

#[test]
fn agent_patch_refuses_foreign_overlap_but_people_disjoint_and_noop_edits_proceed() {
    for serving in [false, true] {
        let mut pilot = Pilot::new(None);
        let source = "<p>Alpha passage</p><p>Beta passage</p>";
        fs::write(pilot.root.join("source.html"), source).unwrap();
        let created = pilot.call(&[
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Guarded edit",
            "--layout",
            "column",
            "--file",
            pilot.root.join("source.html").to_str().unwrap(),
            "--no-open",
            "--json",
        ]);
        let page = created["pageId"].as_str().unwrap();
        let locked = pilot.call(&["page", "lock", page, "--find", "Alpha passage", "--json"]);
        let lock_id = locked["locks"][0]["lockId"].clone();
        fs::write(pilot.root.join("presence"), json!({"identities":[{"id":"50000000-0000-1000-8000-000000000001","presence":"active","session":{"activity":{"state":"idle"}}}]}).to_string()).unwrap();
        fs::write(
            pilot.root.join("publisher"),
            json!({"identity":{"name":"Other agent","id":"50000000-0000-1000-8000-000000000002"}})
                .to_string(),
        )
        .unwrap();
        if serving {
            pilot.start();
        }
        let patch = |find: &str, replace: &str, agent: bool| {
            let mut command = pilot.command();
            if agent {
                command.env("TMT_AGENT", "1");
            }
            let output = command
                .args([
                    "page",
                    "patch",
                    page,
                    "--find",
                    find,
                    "--replace",
                    replace,
                    "--json",
                ])
                .output()
                .unwrap();
            let value: Value = serde_json::from_slice(&output.stdout).unwrap();
            (output.status.success(), value)
        };
        let before = pilot.call(&["page", "read", page, "--json"]);
        let (ok, denied) = patch("Alpha passage", "Forbidden change", true);
        assert!(!ok, "{denied}");
        assert_eq!(denied["error"]["code"], "COLAB_REGION_LOCKED");
        let message = denied["error"]["message"].as_str().unwrap();
        assert!(
            message.contains("Fixture agent")
                && message.contains("Alpha passage")
                && message.contains("patch a different part")
                && message.contains("--stale")
                && message.contains("retry"),
            "{message}"
        );
        let after = pilot.call(&["page", "read", page, "--json"]);
        assert_eq!(after["source"], source);
        assert_ne!(after["revision"], before["revision"]);
        assert_eq!(after["editLocks"], before["editLocks"]);
        // The public presence fixture lists only the foreign holder, so its read
        // projection hides this local caller. Verify acquisition in durable state.
        let locks = durable_page_locks(&pilot, page);
        assert_eq!(locks.len(), 2);
        let own = serde_json::to_value(&locks[1]).unwrap();
        assert_eq!(own["holder"]["id"], "50000000-0000-1000-8000-000000000002");
        assert_eq!(own["target"]["exact"], "Alpha passage");
        assert_eq!(own["released"], true);
        assert_eq!(own["revision"], "2");
        assert_eq!(after["editLocks"][0]["lockId"], lock_id);
        let (ok, noop) = patch("Alpha passage", "Alpha passage", true);
        assert!(ok, "{noop}");
        assert_eq!(
            pilot.call(&["page", "read", page, "--json"])["source"],
            source
        );
        let (ok, disjoint) = patch("Beta passage", "Other passage", true);
        assert!(ok, "{disjoint}");
        let (ok, human) = patch("Alpha passage", "Person's change", false);
        assert!(ok, "{human}");
        let read = pilot.call(&["page", "read", page, "--json"]);
        assert_eq!(read["source"], "<p>Person's change</p><p>Other passage</p>");
        assert_eq!(read["editLocks"][0]["lockId"], lock_id);
        if serving {
            pilot.stop();
        }
    }
}

#[test]
fn agent_patch_lock_lifecycle_keeps_unknown_and_failed_presence_but_releases_for_own_patch() {
    let pilot = Pilot::new(None);
    fs::write(pilot.root.join("source.html"), "<p>Original</p>").unwrap();
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Lock lifecycle guard",
        "--layout",
        "column",
        "--file",
        pilot.root.join("source.html").to_str().unwrap(),
        "--no-open",
        "--json",
    ]);
    let page = created["pageId"].as_str().unwrap();
    let lock = pilot.call(&["page", "lock", page, "--whole", "--json"]);
    let holder = "50000000-0000-1000-8000-000000000001";
    fs::write(
        pilot.root.join("publisher"),
        json!({"identity":{"name":"Other agent","id":"50000000-0000-1000-8000-000000000002"}})
            .to_string(),
    )
    .unwrap();
    let patch = |find: &str, replace: &str| {
        let output = pilot
            .command()
            .env("TMT_AGENT", "1")
            .args([
                "page",
                "patch",
                page,
                "--find",
                find,
                "--replace",
                replace,
                "--json",
            ])
            .output()
            .unwrap();
        (
            output.status.success(),
            serde_json::from_slice::<Value>(&output.stdout).unwrap(),
        )
    };
    for (presence, activity, allowed) in [
        ("active", "idle", false),
        ("unknown", "ended", false),
        ("offline", "idle", true),
        ("active", "ended", true),
    ] {
        fs::write(pilot.root.join("presence"), json!({"identities":[{"id":holder,"presence":presence,"session":{"activity":{"state":activity}}}]}).to_string()).unwrap();
        let (ok, result) = patch("Original", if allowed { "Temporary" } else { "Denied" });
        assert_eq!(ok, allowed, "{presence}/{activity}: {result}");
        if allowed {
            // Restore as a person; the foreign lock remains and can be observed again.
            pilot.call(&[
                "page",
                "patch",
                page,
                "--find",
                "Temporary",
                "--replace",
                "Original",
                "--json",
            ]);
        } else {
            assert_eq!(result["error"]["code"], "COLAB_REGION_LOCKED");
        }
    }
    fs::write(pilot.root.join("presence-status"), "9").unwrap();
    let (ok, denied) = patch("Original", "Denied");
    assert!(!ok, "{denied}");
    assert_eq!(denied["error"]["code"], "COLAB_REGION_LOCKED");
    fs::remove_file(pilot.root.join("presence-status")).unwrap();
    // Removing this machine's holder is the approved retired-identity recovery case.
    fs::write(pilot.root.join("presence"), "{\"identities\":[]}").unwrap();
    let (ok, saved) = patch("Original", "Retired holder's page");
    assert!(ok, "{saved}");
    fs::write(
        pilot.root.join("publisher"),
        json!({"identity":{"name":"Fixture agent","id":holder}}).to_string(),
    )
    .unwrap();
    let (ok, saved) = patch("Retired holder's page", "Holder's own save");
    assert!(ok, "{saved}");
    assert_eq!(saved["lockRelease"]["confirmed"], true);
    assert_eq!(
        saved["lockRelease"]["released"],
        json!([lock["locks"][0]["lockId"]])
    );
    let read = pilot.call(&["page", "read", page, "--json"]);
    assert_eq!(read["source"], "<p>Holder's own save</p>");
    assert!(read.get("editLocks").is_none());
}

#[test]
fn agent_patch_rechecks_a_lock_acquired_after_its_initial_lock_snapshot() {
    let pilot = Pilot::new(None);
    fs::write(
        pilot.root.join("source.html"),
        "<p>Before</p><p>Elsewhere</p>",
    )
    .unwrap();
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Concurrent lock",
        "--layout",
        "column",
        "--file",
        pilot.root.join("source.html").to_str().unwrap(),
        "--no-open",
        "--json",
    ]);
    let page = created["pageId"].as_str().unwrap();
    pilot.call(&["page", "lock", page, "--find", "Elsewhere", "--json"]);
    fs::write(pilot.root.join("presence"), json!({"identities":[{"id":"50000000-0000-1000-8000-000000000001","presence":"active","session":{"activity":{"state":"idle"}}},{"id":"50000000-0000-1000-8000-000000000002","presence":"active","session":{"activity":{"state":"idle"}}}]}).to_string()).unwrap();
    // The second caller lookup follows the checked patch-lock snapshot. Replace a
    // disjoint lock then, so the commit fence must retry and observe the whole-page lock.
    let wrapper = pilot.root.join("core-lock-race");
    let script = format!(
        r#"#!/bin/sh
if [ "$1 $2 $3" = 'identity show --json' ]; then
if [ -f {observed} ] && [ ! -f {trigger} ]; then
: > {trigger}
TMT_EXECUTABLE={core} {binary} page lock {page} --whole --json > {receipt} || exit 9
fi
: > {observed}
printf '%s\n' '{{"identity":{{"name":"Other agent","id":"50000000-0000-1000-8000-000000000002"}}}}'
exit 0
fi
exec {core} "$@"
"#,
        trigger = quote(pilot.root.join("lock-triggered").to_str().unwrap()),
        observed = quote(pilot.root.join("caller-observed").to_str().unwrap()),
        core = quote(pilot.root.join("core").to_str().unwrap()),
        binary = quote(BINARY),
        page = quote(page),
        receipt = quote(pilot.root.join("concurrent-lock.json").to_str().unwrap())
    );
    tmt_test_support::write_executable(&wrapper, script.as_bytes(), 0o700).unwrap();
    let output = pilot
        .command()
        .env("TMT_AGENT", "1")
        .env("TMT_EXECUTABLE", wrapper)
        .args([
            "page",
            "patch",
            page,
            "--find",
            "Before",
            "--replace",
            "Forbidden",
            "--json",
        ])
        .output()
        .unwrap();
    let refused: Value = serde_json::from_slice(&output.stdout).unwrap();
    assert!(!output.status.success(), "{refused}");
    assert_eq!(refused["error"]["code"], "COLAB_REGION_LOCKED");
    let locked: Value =
        serde_json::from_slice(&fs::read(pilot.root.join("concurrent-lock.json")).unwrap())
            .unwrap();
    let read = pilot.call(&["page", "read", page, "--json"]);
    assert_eq!(read["source"], "<p>Before</p><p>Elsewhere</p>");
    assert_ne!(read["revision"], locked["revision"]);
    assert_eq!(read["editLocks"].as_array().unwrap().len(), 1);
    assert_eq!(read["editLocks"][0], locked["locks"][0]);
    let locks = durable_page_locks(&pilot, page);
    assert_eq!(locks.len(), 2);
    let own = serde_json::to_value(&locks[1]).unwrap();
    assert_eq!(own["holder"]["id"], "50000000-0000-1000-8000-000000000002");
    assert_eq!(own["released"], true);
    assert_eq!(own["revision"], "2");
}

/// A patch's commit reuses the source it read only while the page is still at that revision.
/// Another writer committing between the read and the commit is never overwritten: a fenced
/// patch refuses with the stale base, an unfenced one reads again and keeps both changes.
#[test]
fn a_write_between_a_patch_read_and_its_commit_is_never_overwritten() {
    let pilot = Pilot::new(None);
    fs::write(
        pilot.root.join("source.html"),
        "<p>Before</p><p>Elsewhere</p>",
    )
    .unwrap();
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Concurrent write",
        "--layout",
        "column",
        "--file",
        pilot.root.join("source.html").to_str().unwrap(),
        "--no-open",
        "--json",
    ]);
    let page = created["pageId"].as_str().unwrap();
    // A lock elsewhere makes the patch look up its caller after reading the page and before
    // committing; the wrapper commits another writer's change at that moment, once.
    pilot.call(&["page", "lock", page, "--find", "Elsewhere", "--json"]);
    let race = |name: &str, replacement: &str| {
        let wrapper = pilot.root.join(format!("core-write-race-{name}"));
        let script = format!(
            r#"#!/bin/sh
if [ "$1 $2 $3" = 'identity show --json' ] && [ ! -f {trigger} ]; then
: > {trigger}
TMT_EXECUTABLE={core} {binary} page patch {page} --find Elsewhere --replace {replacement} --json > {receipt} || exit 9
fi
exec {core} "$@"
"#,
            trigger = quote(
                pilot
                    .root
                    .join(format!("{name}-triggered"))
                    .to_str()
                    .unwrap()
            ),
            core = quote(pilot.root.join("core").to_str().unwrap()),
            binary = quote(BINARY),
            page = quote(page),
            replacement = quote(replacement),
            receipt = quote(pilot.root.join(format!("{name}.json")).to_str().unwrap())
        );
        tmt_test_support::write_executable(&wrapper, script.as_bytes(), 0o700).unwrap();
        wrapper
    };

    let before = pilot.call(&["page", "read", page, "--json"]);
    let revision = before["revision"].as_str().unwrap();
    let output = pilot
        .command()
        .env("TMT_EXECUTABLE", race("fenced", "Elsewhere too"))
        .args([
            "page",
            "patch",
            page,
            "--find",
            "Before",
            "--replace",
            "Mine",
            "--expected-revision",
            revision,
            "--json",
        ])
        .output()
        .unwrap();
    let refused: Value = serde_json::from_slice(&output.stdout).unwrap();
    assert!(!output.status.success(), "{refused}");
    assert_eq!(refused["error"]["code"], "COLAB_STALE_BASE");
    assert!(pilot.root.join("fenced.json").exists());
    let read = pilot.call(&["page", "read", page, "--json"]);
    assert_eq!(read["source"], "<p>Before</p><p>Elsewhere too</p>");
    // The other writer held that lock and its patch released it; lock the passage again.
    pilot.call(&["page", "lock", page, "--find", "Elsewhere", "--json"]);

    let output = pilot
        .command()
        .env("TMT_EXECUTABLE", race("unfenced", "Elsewhere again"))
        .args([
            "page",
            "patch",
            page,
            "--find",
            "Before",
            "--replace",
            "Mine",
            "--json",
        ])
        .output()
        .unwrap();
    assert!(output.status.success(), "{output:?}");
    let concurrent = fs::read_to_string(pilot.root.join("unfenced.json")).unwrap();
    assert!(concurrent.contains("\"revision\""), "{concurrent}");
    let read = pilot.call(&["page", "read", page, "--json"]);
    assert_eq!(read["source"], "<p>Mine</p><p>Elsewhere again too</p>");
}

#[test]
fn page_compact_history_current_preserves_native_edits() {
    let pilot = Pilot::new(None);
    let source = pilot.root.join("compact-control.html");
    fs::write(&source, "<p>First source</p>").unwrap();
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Control",
        "--layout",
        "column",
        "--file",
        source.to_str().unwrap(),
        "--json",
    ]);
    let page = created["pageId"].as_str().unwrap();
    pilot.call(&["share", "history", page, "current", "--json"]);
    for value in ["Second source", "Final source"] {
        fs::write(&source, format!("<p>{value}</p>")).unwrap();
        pilot.patch_call(page, &["--file", source.to_str().unwrap(), "--json"]);
    }
    let before = pilot.call(&["page", "read", page, "--json"]);
    let output = pilot
        .command()
        .args(["page", "compact", page, "--json"])
        .output()
        .unwrap();
    assert!(
        output.status.success(),
        "existing compact control: {output:?}"
    );
    let after = pilot.call(&["page", "read", page, "--json"]);
    assert_eq!(before["source"], after["source"]);
    assert_eq!(before["title"], after["title"]);
    assert!(
        after["usage"]["updates"].as_u64().unwrap() < before["usage"]["updates"].as_u64().unwrap()
    );
}

#[test]
fn storage_reclaim_dry_run_keeps_the_page_and_reports_integer_bytes() {
    verify_history_recovery(false);
}

#[test]
#[ignore = "capacity-scale recovery proof; run explicitly with --ignored"]
fn history_recovery_restores_capacity_after_hundreds_of_whole_rewrites() {
    verify_history_recovery(true);
}

fn verify_history_recovery(fill_to_capacity: bool) {
    let pilot = Pilot::new(None);
    let file = pilot.root.join("storage-source.html");
    fs::write(&file, "<p>Keep this page</p>").unwrap();
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Storage",
        "--layout",
        "column",
        "--file",
        file.to_str().unwrap(),
        "--json",
    ]);
    let page = created["pageId"].as_str().unwrap();
    // Keep a real signed discussion alongside the content checkpoints throughout the churn.
    {
        use tmt_colab::{
            decoder::OwnRecord,
            keyring::{Keyring, Layout},
            store::Store,
        };
        let layout = Layout::existing(&pilot.root.join("selected"))
            .unwrap()
            .unwrap();
        let key = Keyring::read(&layout).unwrap();
        let mut store = Store::write_existing(&layout).unwrap();
        let thread = "50000000-0000-4000-8000-000000000018";
        let now = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .unwrap()
            .as_millis() as u64;
        let mut browser = support::BrowserDiscussion::new(&layout, &store, &key, now);
        let writer = support::BrowserDiscussion::ID;
        let record = OwnRecord {
            root: "threads".into(),
            key: format!("{thread}:1"),
            value: json!({"version":1,"kind":"thread","spaceId":key.space_id,"pageId":page,
                "epoch":"1","senderDevice":writer,"revision":"1",
                "deleted":false,"deviceName":"Private owner","at":now.to_string(),"threadId":thread,
                "anchor":{"exact":"page","prefix":"","suffix":""},"resolved":false}),
        };
        let message = "60000000-0000-4000-8000-000000000018";
        let comment = OwnRecord {
            root: "messages".into(),
            key: format!("{message}:1"),
            value: json!({"version":1,"kind":"comment","spaceId":key.space_id,"pageId":page,
                "epoch":"1","senderDevice":writer,"revision":"1","deleted":false,
                "deviceName":"Private owner","at":now.to_string(),"messageId":message,
                "thread":{"writer":writer,"id":thread},"body":"Keep this comment intact."}),
        };
        browser.append(&mut store, &key, page, &[record, comment]);
        store.close().unwrap();
    }
    let mut refused_source = None;
    if fill_to_capacity {
        const CHARACTERS: &[u8] =
            b"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
        let mut state = 0x4567_89ab_cdef_0123_u64;
        for revision in 0..320 {
            let fragment: String = (0..32768)
                .map(|_| {
                    state ^= state << 13;
                    state ^= state >> 7;
                    state ^= state << 17;
                    char::from(CHARACTERS[state as usize % CHARACTERS.len()])
                })
                .collect();
            let source = format!("<p>{fragment}</p>");
            fs::write(&file, &source).unwrap();
            let write = pilot
                .patch_command(page)
                .args(["--file", file.to_str().unwrap(), "--json"])
                .output()
                .unwrap();
            if !write.status.success() {
                let problem: Value = serde_json::from_slice(&write.stdout).unwrap();
                assert_eq!(problem["error"]["code"], "COLAB_CAPACITY", "{problem}");
                assert!(
                    revision >= 150,
                    "only {revision} whole rewrites before capacity"
                );
                refused_source = Some(source);
                break;
            }
        }
        assert!(refused_source.is_some());
    } else {
        for revision in 0..201 {
            let source = format!("<p>{}</p>", sha256_hex(&revision.to_string()));
            fs::write(&file, source).unwrap();
            pilot.patch_call(page, &["--file", file.to_str().unwrap(), "--json"]);
        }
    }
    let before = pilot.call(&["page", "read", page, "--json"]);
    let storage = pilot.call(&["storage", "--json"]);
    let human = pilot.command().args(["storage"]).output().unwrap();
    assert!(human.status.success());
    let human = String::from_utf8(human.stdout).unwrap();
    assert!(
        human.contains(&format!("SPACE  {}", storage["space"].as_str().unwrap())),
        "{human}"
    );
    let row = storage["pages"]
        .as_array()
        .unwrap()
        .iter()
        .find(|item| item["pageId"] == page)
        .unwrap();
    assert!(row["contentBytes"].as_u64().unwrap() > 0, "{row}");
    assert!(row["historyBytes"].is_u64(), "{row}");
    assert!(row["commentsBytes"].as_u64().unwrap() > 0, "{row}");
    assert!(
        row["attachmentsBytes"].is_null(),
        "unknown object inventory must not become zero: {row}"
    );
    assert!(row["unusedAttachmentBytes"].is_null(), "{row}");
    assert!(row["totalBytes"].is_null(), "{row}");
    assert!(
        row["freeable"]["history"].as_u64().unwrap() <= row["historyBytes"].as_u64().unwrap(),
        "{row}"
    );
    let db = pilot.root.join("selected/colab/space.db");
    let lock = pilot.root.join("selected/colab/serve.lock");
    if lock.exists() {
        fs::remove_file(&lock).unwrap();
    }
    let discussion = pilot.call(&["threads", page, "--json"]);
    assert!(
        discussion.to_string().contains("Keep this comment intact."),
        "{discussion}"
    );
    let persisted = fs::read(&db).unwrap();
    let preview = pilot.call(&["page", "reclaim", page, "--dry-run", "--json"]);
    let history = &preview["historyPreview"];
    assert!(history["blocked"].is_null(), "{history}");
    assert!(history["afterGzipBytes"].as_u64().unwrap() > 0);
    assert!(
        history["afterGzipBytes"].as_u64().unwrap() < history["beforeGzipBytes"].as_u64().unwrap(),
        "{history}"
    );
    assert!(history["writeFits"].is_null());
    fs::write(
        &file,
        refused_source
            .as_deref()
            .unwrap_or("<p>Proposed replacement</p>"),
    )
    .unwrap();
    let measured = pilot.call(&[
        "page",
        "reclaim",
        page,
        "--dry-run",
        "--source",
        file.to_str().unwrap(),
        "--json",
    ]);
    assert_eq!(measured["historyPreview"]["writeFits"], true, "{measured}");
    assert!(!lock.exists(), "dry-run created the serve lock");
    assert_eq!(
        fs::read(&db).unwrap(),
        persisted,
        "dry-run changed the database"
    );
    assert_eq!(preview["page"], page);
    assert_eq!(preview["dryRun"], true);
    assert!(preview["freeable"]["history"].is_u64(), "{preview}");
    assert_eq!(preview["freeable"]["files"], 0);
    assert_eq!(pilot.call(&["threads", page, "--json"]), discussion);
    let after = pilot.call(&["page", "read", page, "--json"]);
    assert_eq!(before["source"], after["source"]);
    assert_eq!(before["revision"], after["revision"]);

    // Start from a compacted page and fail after the signed decision and anchor were staged.
    let layout = tmt_colab::keyring::Layout::existing(&pilot.root.join("selected"))
        .unwrap()
        .unwrap();
    let key = tmt_colab::keyring::Keyring::read(&layout).unwrap();
    let mut store = tmt_colab::store::Store::write_existing(&layout).unwrap();
    let mut decoder =
        tmt_colab::decoder::Decoder::with_config(support::decoder_config(BINARY.into())).unwrap();
    let oracle = rusqlite::Connection::open(&db).unwrap();
    let records = |sql| {
        oracle
            .prepare(sql)
            .unwrap()
            .query_map([], |row| row.get::<_, Vec<u8>>(0))
            .unwrap()
            .collect::<rusqlite::Result<Vec<_>>>()
            .unwrap()
    };
    let wrap_query = "SELECT envelope FROM wraps ORDER BY page,epoch,kind,recipient,revision";
    let recipient_query = "SELECT record FROM recipients ORDER BY kind,id";
    let discussion_query = "SELECT payload FROM receipts WHERE namespace='own' AND payload IS NOT NULL ORDER BY stream,seq";
    let wraps = records(wrap_query);
    let recipients = records(recipient_query);
    let own_payloads = records(discussion_query);
    oracle.execute_batch(
        "CREATE TRIGGER refuse_recovery BEFORE INSERT ON checkpoints BEGIN SELECT RAISE(ABORT,'recovery fixture'); END;"
    ).unwrap();
    let recover = |store: &mut tmt_colab::store::Store,
                   decoder: &mut tmt_colab::decoder::Decoder| {
        tmt_colab::page::compact::discard_history(
            store,
            &key,
            page,
            "30000000-0000-4000-8000-000000000001",
            decoder,
            |_, loss| {
                assert!(loss.checkpoints > 0);
                Ok(())
            },
        )
    };
    assert!(recover(&mut store, &mut decoder).is_err());
    store.close().unwrap();
    assert_eq!(
        pilot.call(&["page", "read", page, "--json"])["revision"],
        before["revision"]
    );
    assert_eq!(pilot.call(&["threads", page, "--json"]), discussion);

    oracle
        .execute_batch("DROP TRIGGER refuse_recovery")
        .unwrap();
    let without_yes = pilot
        .command()
        .args([
            "page",
            "reclaim",
            page,
            "--discard-content-history",
            "--json",
        ])
        .output()
        .unwrap();
    assert!(!without_yes.status.success());
    assert_eq!(
        pilot.call(&["page", "read", page, "--json"])["revision"],
        before["revision"]
    );
    let confirmed = pilot
        .command()
        .args([
            "page",
            "reclaim",
            page,
            "--discard-content-history",
            "--yes",
            "--json",
        ])
        .output()
        .unwrap();
    assert!(
        confirmed.status.success(),
        "{}",
        String::from_utf8_lossy(&confirmed.stderr)
    );
    let warning = String::from_utf8(confirmed.stderr).unwrap();
    assert!(warning.contains("This cannot be undone."));
    assert!(
        warning.contains(&format!(
            "{} compressed bytes now, {} in the preview candidate",
            history["beforeGzipBytes"], history["afterGzipBytes"]
        )),
        "warning: {warning}; preview: {history}"
    );
    let result: Value = serde_json::from_slice(&confirmed.stdout).unwrap();
    assert_eq!(result["discarded"], history["discard"]);
    assert_eq!(result["beforeGzipBytes"], history["beforeGzipBytes"]);
    assert!(result["freedGzipBytes"].as_u64().unwrap() > 0, "{result}");
    assert_eq!(
        result["freedGzipBytes"].as_u64().unwrap(),
        result["beforeGzipBytes"].as_u64().unwrap() - result["afterGzipBytes"].as_u64().unwrap()
    );
    assert_eq!(records(wrap_query), wraps);
    assert_eq!(records(recipient_query), recipients);
    assert_eq!(records(discussion_query), own_payloads);
    let recovered = pilot.call(&["page", "read", page, "--json"]);
    assert_eq!(recovered["source"], before["source"]);
    let recovered_discussion = pilot.call(&["threads", page, "--json"]);
    assert_eq!(recovered_discussion["threads"], discussion["threads"]);
    assert_eq!(recovered_discussion["asks"], discussion["asks"]);
    assert_ne!(
        recovered_discussion["membershipHead"],
        discussion["membershipHead"]
    );
    assert!(
        recovered["usage"]["percent"].as_u64().unwrap()
            <= before["usage"]["percent"].as_u64().unwrap()
    );
    if let Some(source) = refused_source {
        eprintln!("History recovery at capacity: {result}");
        pilot.patch_call(page, &["--file", file.to_str().unwrap(), "--json"]);
        assert_eq!(
            pilot.call(&["page", "read", page, "--json"])["source"],
            source
        );
    }
}

#[test]
fn capacity_recovery_accepts_one_local_edit_and_replays_its_receipt() {
    use tmt_colab::{
        keyring::{Keyring, Layout},
        page::{
            compact::{RecoveryEdit, RecoveryIntent},
            ipc,
        },
        store::Store,
    };
    let offline = Pilot::new(None);
    let file = offline.root.join("auto-reclaim.html");
    fs::write(&file, "<p>First source</p>").unwrap();
    let created = offline.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise HTML history recovery",
        "--title",
        "Automatic reclaim",
        "--layout",
        "column",
        "--file",
        file.to_str().unwrap(),
        "--json",
    ]);
    let page = created["pageId"].as_str().unwrap();
    let seed_layout = Layout::existing(&offline.root.join("selected"))
        .unwrap()
        .unwrap();
    // Build a realistic compressed history near the cap with the ordinary offline CLI.
    let mut random = 0x4567_89ab_cdef_0123_u64;
    let mut source = String::new();
    // The first 14 replacements are under 5,000,000 compressed bytes. The next one crosses it.
    for _ in 0..14 {
        source = format!("<p>{}</p>", recovery_fixture_text(&mut random, 450_000));
        fs::write(&file, &source).unwrap();
        let result = offline.patch_call(page, &["--file", file.to_str().unwrap(), "--json"]);
        assert!(
            result["historyReclaimedAtMs"].is_null(),
            "recovery ran early: {result}"
        );
    }
    let next = format!("<p>{}</p>", recovery_fixture_text(&mut random, 450_000));
    // The offline CLI processes have exited. Copy the closed database and its
    // owner key before either mode can mutate them.
    let live = Pilot::new(None);
    let live_layout = Layout::open(&live.root.join("selected")).unwrap();
    for file in ["owner.key", "space.db"] {
        fs::copy(
            seed_layout.directory.join(file),
            live_layout.directory.join(file),
        )
        .unwrap();
    }

    for (serving, mut pilot, layout) in [(false, offline, seed_layout), (true, live, live_layout)] {
        let file = pilot.root.join("auto-reclaim.html");
        let key = Keyring::read(&layout).unwrap();
        if serving {
            // Startup can finish a lossless combine and write the refreshed title on a
            // separate connection. Let that write finish before sampling the recovery fence.
            pilot.start();
            wait_for_title_rows(&layout.directory.join("space.db"), 1);
        }
        let before = pilot.call(&["page", "read", page, "--json"]);
        assert_eq!(before["source"], source);
        let old_revision = before["revision"].as_str().unwrap();
        let intent = || RecoveryIntent {
            space: key.space_id.clone(),
            page: page.to_owned(),
            revision: old_revision.to_owned(),
            operation_id: "30000000-0000-4000-8000-000000000069".into(),
            edit: RecoveryEdit::Html {
                source: next.clone(),
                base: tmt_colab_model::crypto::digest(source.as_bytes()),
                publisher: None,
            },
        };
        if serving {
            // Both forms of forwarding are refused by the same route fence, before intent parsing.
            for header in ["tmt-device-context: {}", "tmt-device-event: {}"] {
                let mut socket = UnixStream::connect(pilot.socket()).unwrap();
                let body = r#"{"version":3}"#;
                write!(socket, "POST /.tmt/colab/local/page-publish HTTP/1.1\r\nHost: localhost\r\n{header}\r\nContent-Length: {}\r\n\r\n{body}", body.len()).unwrap();
                let mut reply = String::new();
                socket.read_to_string(&mut reply).unwrap();
                assert!(reply.starts_with("HTTP/1.1 403"), "{reply}");
            }
            let original = ipc::recover_edit(&layout, &key, &intent())
                .unwrap()
                .unwrap();
            let original = serde_json::to_value(original).unwrap();
            assert!(
                original["receipt"]["historyReclaimedAtMs"].is_u64(),
                "{original}"
            );
            let replay = ipc::recover_edit(&layout, &key, &intent())
                .unwrap()
                .unwrap();
            assert_eq!(serde_json::to_value(replay).unwrap(), original);
            let mut changed = intent();
            changed.edit = RecoveryEdit::Html {
                source: "<p>Different edit</p>".into(),
                base: tmt_colab_model::crypto::digest(source.as_bytes()),
                publisher: None,
            };
            assert!(ipc::recover_edit(&layout, &key, &changed).is_err());
            pilot.stop();
            let db = layout.directory.join("space.db");
            let saved = fs::read(&db).unwrap();
            let mut stale = intent();
            stale.operation_id = "30000000-0000-4000-8000-000000000070".into();
            let mut store = Store::write_existing(&layout).unwrap();
            let mut decoder =
                tmt_colab::decoder::Decoder::with_config(support::decoder_config(BINARY.into()))
                    .unwrap();
            let now = original["receipt"]["historyReclaimedAtMs"]
                .as_u64()
                .unwrap();
            let error =
                tmt_colab::page::compact::recover_edit(&mut store, &key, &stale, &mut decoder, now)
                    .err()
                    .expect("the original revision is stale");
            assert!(matches!(
                error.downcast_ref::<tmt_colab::page::Fault>(),
                Some(tmt_colab::page::Fault::StaleBase)
            ));
            store.close().unwrap();
            assert_eq!(fs::read(db).unwrap(), saved);
        } else {
            fs::write(&file, &next).unwrap();
            let db = layout.directory.join("space.db");
            let oracle = rusqlite::Connection::open(&db).unwrap();
            oracle.execute_batch(
                "CREATE TRIGGER recovery_rollback BEFORE UPDATE OF history_reclaimed_at_ms ON pages
                 BEGIN SELECT RAISE(ABORT,'recovery rollback fixture'); END;",
            ).unwrap();
            let saved = fs::read(&db).unwrap();
            let refused = pilot
                .patch_command(page)
                .args(["--file", file.to_str().unwrap(), "--json"])
                .output()
                .unwrap();
            assert!(!refused.status.success());
            assert_eq!(
                serde_json::from_slice::<Value>(&refused.stdout).unwrap()["error"]["code"],
                "COLAB_CAPACITY"
            );
            assert!(
                fs::read(&db).unwrap() == saved,
                "a failed audit rolled back the whole cut and edit"
            );
            oracle
                .execute_batch("DROP TRIGGER recovery_rollback")
                .unwrap();
            drop(oracle);
            let result = pilot.patch_call(page, &["--file", file.to_str().unwrap(), "--json"]);
            assert!(result["historyReclaimedAtMs"].is_u64(), "{result}");
        }
        let after = pilot.call(&["page", "read", page, "--json"]);
        assert_eq!(after["source"], next);
        assert_eq!(
            after["membershipHead"], before["membershipHead"],
            "the signed page cut did not change policy"
        );
        assert_ne!(after["revision"], before["revision"]);
        assert!(
            after["usage"]["percent"].as_u64().unwrap() < 30,
            "{}",
            after["usage"]
        );
    }
}

fn recovery_fixture_text(random: &mut u64, length: usize) -> String {
    const ALPHABET: &[u8] = b"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
    (0..length)
        .map(|_| {
            *random ^= *random << 13;
            *random ^= *random >> 7;
            *random ^= *random << 17;
            char::from(ALPHABET[*random as usize % ALPHABET.len()])
        })
        .collect()
}

#[test]
fn live_block_batch_recovers_capacity_and_keeps_the_surrounding_blocks() {
    let mut pilot = Pilot::new(None);
    let created = pilot.call(&["page", "create", "--title", "Capacity", "--json"]);
    let page = created["pageId"].as_str().unwrap();
    let ops_file = pilot.root.join("recovery-batch.json");
    let block_ids: Vec<_> = (1..=8)
        .map(|n| format!("31000000-0000-4000-8000-{n:012}"))
        .collect();
    let mut random = 0x6789_0123_4567_abcd;
    let mut current: Vec<_> = block_ids
        .iter()
        .map(|_| recovery_fixture_text(&mut random, 26_000))
        .collect();
    let mut ops = block_ids
        .iter()
        .zip(&current)
        .map(|(id, text)| {
            json!({
                "op":"insert", "id":id, "type":"paragraph", "text":text,
            })
        })
        .collect::<Vec<_>>();
    let marker = "31000000-0000-4000-8000-000000000021";
    ops.push(json!({"op":"insert", "id":marker, "type":"heading", "text":"Keep this heading"}));
    let batch = |pilot: &Pilot, ops: &[Value]| {
        fs::write(&ops_file, serde_json::to_vec(ops).unwrap()).unwrap();
        pilot.call(&[
            "block",
            "batch",
            page,
            "--file",
            ops_file.to_str().unwrap(),
            "--json",
        ])
    };
    batch(&pilot, &ops);
    pilot.start();
    let mut recovered = false;
    for revision in 1..=38 {
        let next: Vec<_> = block_ids
            .iter()
            .map(|_| recovery_fixture_text(&mut random, 26_000))
            .collect();
        let ops = block_ids
            .iter()
            .zip(&current)
            .zip(&next)
            .map(|((id, base), set)| {
                json!({
                    "op":"text", "id":id, "replace":{"find":base,"with":set},
                })
            })
            .collect::<Vec<_>>();
        let receipt = batch(&pilot, &ops);
        assert_eq!(receipt["droppedHunks"], json!([]), "revision {revision}");
        current = next;
        if receipt["historyReclaimedAtMs"].is_u64() {
            assert!(revision >= 28, "recovery ran well before capacity");
            recovered = true;
            break;
        }
    }
    assert!(
        recovered,
        "the live CLI never recovered a compressed capacity refusal"
    );
    for (id, expected) in block_ids.iter().zip(&current) {
        let shown = pilot.call(&["block", "get", page, id, "--json"]);
        assert_eq!(shown["block"]["base"], *expected);
    }
    let heading = pilot.call(&["block", "get", page, marker, "--json"]);
    assert_eq!(heading["block"]["base"], "Keep this heading");
    pilot.call(&[
        "block",
        "text",
        page,
        marker,
        "--find",
        "Keep",
        "--replace",
        "Retain",
        "--json",
    ]);
    assert_eq!(
        pilot.call(&["block", "get", page, marker, "--json"])["block"]["base"],
        "Retain this heading"
    );
    pilot.stop();
}

#[test]
fn storage_reclaim_space_dry_run_reports_pages_without_mutating_them() {
    let pilot = Pilot::new(None);
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Space preview",
        "--layout",
        "column",
        "--json",
    ]);
    let page = created["pageId"].as_str().unwrap();
    let before = pilot.call(&["page", "read", page, "--json"]);
    let lock = pilot.root.join("selected/colab/serve.lock");
    if lock.exists() {
        fs::remove_file(&lock).unwrap();
    }
    let report = pilot.call(&["storage", "reclaim", "--dry-run", "--json"]);
    assert!(!lock.exists(), "dry-run created the serve lock");
    assert_eq!(report["dryRun"], true, "{report}");
    assert!(report["freeable"]["history"].is_u64(), "{report}");
    assert!(
        report["pages"]
            .as_array()
            .unwrap()
            .iter()
            .any(|item| item["page"] == page)
    );
    let after = pilot.call(&["page", "read", page, "--json"]);
    assert_eq!(before["source"], after["source"]);
    assert_eq!(before["revision"], after["revision"]);
}

#[test]
fn storage_reclaim_keeps_page_source_and_reports_actual_result_offline_and_serving() {
    for serving in [false, true] {
        let mut pilot = Pilot::new(None);
        if serving {
            pilot.start();
        }
        let source = pilot.root.join("reclaim-source.html");
        fs::write(&source, "<p>First source</p>").unwrap();
        let created = pilot.call(&[
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Reclaim",
            "--layout",
            "column",
            "--file",
            source.to_str().unwrap(),
            "--json",
        ]);
        let page = created["pageId"].as_str().unwrap();
        pilot.call(&["share", "history", page, "current", "--json"]);
        for value in ["Second source", "Final source"] {
            fs::write(&source, format!("<p>{value}</p>")).unwrap();
            pilot.patch_call(page, &["--file", source.to_str().unwrap(), "--json"]);
        }
        let before = pilot.call(&["page", "read", page, "--json"]);
        let preview = pilot.call(&["page", "reclaim", page, "--dry-run", "--json"]);
        assert_eq!(preview["dryRun"], true, "{preview}");
        assert_eq!(
            pilot.call(&["page", "read", page, "--json"])["revision"],
            before["revision"]
        );
        let result = pilot.call(&["page", "reclaim", page, "--json"]);
        assert_eq!(result["dryRun"], false, "{result}");
        assert!(result["freed"]["history"].is_u64(), "{result}");
        assert_eq!(result["freed"]["files"], 0);
        assert!(result["skipped"].is_null(), "{result}");
        let after = pilot.call(&["page", "read", page, "--json"]);
        assert_eq!(after["source"], before["source"]);
        assert!(
            after["usage"]["updates"].as_u64().unwrap()
                < before["usage"]["updates"].as_u64().unwrap()
        );
    }
}

#[test]
fn storage_reclaim_failure_reports_the_measured_result() {
    let pilot = Pilot::new(None);
    let source = pilot.root.join("failed-reclaim.html");
    fs::write(&source, "<p>Original</p>").unwrap();
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Failed reclaim",
        "--layout",
        "column",
        "--file",
        source.to_str().unwrap(),
        "--json",
    ]);
    let page = created["pageId"].as_str().unwrap();
    pilot.call(&["share", "history", page, "current", "--json"]);
    fs::write(&source, "<p>Changed</p>").unwrap();
    pilot.patch_call(page, &["--file", source.to_str().unwrap(), "--json"]);
    let before = pilot.call(&["page", "read", page, "--json"]);
    let db = rusqlite::Connection::open(pilot.root.join("selected/colab/space.db")).unwrap();
    db.execute_batch("CREATE TRIGGER fail_checkpoint BEFORE INSERT ON checkpoints BEGIN SELECT RAISE(ABORT, 'injected failure'); END;").unwrap();
    let output = pilot
        .command()
        .args(["page", "reclaim", page, "--json"])
        .output()
        .unwrap();
    assert!(!output.status.success(), "{output:?}");
    let result: Value = serde_json::from_slice(&output.stdout).unwrap();
    assert_eq!(result["error"]["code"], "COLAB_UNAVAILABLE");
    assert_eq!(result["page"], page);
    assert_eq!(result["freed"]["history"], 0);
    let batch = pilot
        .command()
        .args(["storage", "reclaim", "--json"])
        .output()
        .unwrap();
    assert!(!batch.status.success(), "{batch:?}");
    let batch: Value = serde_json::from_slice(&batch.stdout).unwrap();
    assert_eq!(batch["error"]["code"], "COLAB_UNAVAILABLE");
    assert_eq!(batch["freed"]["history"], 0);
    assert_eq!(batch["pages"][0]["page"], page);
    assert_eq!(batch["pages"][0]["error"]["code"], "COLAB_UNAVAILABLE");
    let after = pilot.call(&["page", "read", page, "--json"]);
    assert_eq!(before["source"], after["source"]);
}

#[test]
fn storage_reclaim_skips_shared_history_and_keeps_page_revision() {
    let pilot = Pilot::new(None);
    let source = pilot.root.join("shared-history.html");
    fs::write(&source, "<p>Original</p>").unwrap();
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Shared history",
        "--layout",
        "column",
        "--file",
        source.to_str().unwrap(),
        "--json",
    ]);
    let page = created["pageId"].as_str().unwrap();
    fs::write(&source, "<p>New content</p>").unwrap();
    pilot.patch_call(page, &["--file", source.to_str().unwrap(), "--json"]);
    let before = pilot.call(&["page", "read", page, "--json"]);
    let reclaimed = pilot.call(&["page", "reclaim", page, "--json"]);
    assert_eq!(reclaimed["skipped"], "shared-history", "{reclaimed}");
    assert_eq!(reclaimed["freed"]["history"], 0);
    let after = pilot.call(&["page", "read", page, "--json"]);
    assert_eq!(before["source"], after["source"]);
    assert_eq!(before["revision"], after["revision"]);
}

/// Admission failures must not publish a link or create a conversion's orphan page.
fn check_subpage_refusal(case: &str) {
    for serving in [false, true] {
        let mut pilot = Pilot::new(None);
        if serving {
            pilot.start();
        }
        let source = pilot.root.join("hierarchy.html");
        fs::write(&source, "<p>Hierarchy source</p>").unwrap();
        let mut pages = Vec::new();
        for title in ["Parent", "Child", "Other"] {
            let made = pilot.call(&[
                "page",
                "create",
                "--html",
                "--reason",
                "Exercise the HTML source path",
                "--title",
                title,
                "--layout",
                "column",
                "--file",
                source.to_str().unwrap(),
                "--no-open",
                "--json",
            ]);
            let page = made["pageId"].as_str().unwrap().to_owned();
            pages.push(page);
        }
        let (parent, child, other) = (&pages[0], &pages[1], &pages[2]);
        pilot.call(&["subpage", "attach", parent, child, "--json"]);
        let snapshot = || {
            let listed = pilot.call(&["ls", "--json"]);
            let work: Vec<_> = pages
                .iter()
                .map(|page| pilot.call(&["subpage", "ls", page, "--json"]))
                .collect();
            let content: Vec<_> = pages
                .iter()
                .map(|page| {
                    let read = pilot.call(&["page", "read", page, "--json"]);
                    json!({"source":read["source"],"revision":read["revision"]})
                })
                .collect();
            json!({"head":listed["membershipHead"],"pages":listed["pages"].as_array().unwrap().iter().map(|page| page["pageId"].clone()).collect::<Vec<_>>(),"work":work,"content":content})
        };
        let before = snapshot();
        let (args, reason): (Vec<&str>, _) = match case {
            "second-parent" => (
                vec!["subpage", "attach", other, child, "--json"],
                "second-parent",
            ),
            "cycle" => (vec!["subpage", "attach", child, parent, "--json"], "cycle"),
            "self" => (vec!["subpage", "attach", other, other, "--json"], "cycle"),
            _ => unreachable!(),
        };
        let output = pilot
            .command()
            .env("TMT_AGENT", "1")
            .args(&args)
            .output()
            .unwrap();
        let result: Value = serde_json::from_slice(&output.stdout).unwrap();
        assert!(
            !output.status.success(),
            "{case} serving={serving}: {result}"
        );
        assert_eq!(
            result["error"]["code"], "COLAB_LINK_REFUSED",
            "{case}: {result}"
        );
        assert_eq!(result["error"]["reason"], reason, "{case}: {result}");
        assert!(!result["error"]["message"].as_str().unwrap().is_empty());
        assert_eq!(snapshot(), before, "{case}: refusal changed durable state");
    }
}

#[test]
fn subpage_refuses_second_parent_without_writing() {
    check_subpage_refusal("second-parent");
}
#[test]
fn subpage_refuses_cycle_without_writing() {
    check_subpage_refusal("cycle");
}
#[test]
fn subpage_refuses_self_without_writing() {
    check_subpage_refusal("self");
}

/// An archived sub-page keeps its link (#5867): `subpage ls` still lists it, marked archived, so an
/// agent can see and detach it, but it leaves the page's progress and the list row's count.
#[test]
fn an_archived_sub_page_stays_listed_marked_archived_and_leaves_the_counts() {
    let pilot = Pilot::new(None);
    let source = pilot.root.join("archived-sub-page.html");
    fs::write(&source, "<p>Source</p>").unwrap();
    let pages: Vec<String> = ["Parent", "Kept", "Archived"]
        .into_iter()
        .map(|title| {
            let made = pilot.call(&[
                "page",
                "create",
                "--html",
                "--reason",
                "Exercise the HTML source path",
                "--title",
                title,
                "--layout",
                "column",
                "--file",
                source.to_str().unwrap(),
                "--no-open",
                "--json",
            ]);
            made["pageId"].as_str().unwrap().to_owned()
        })
        .collect();
    let (parent, kept, archived) = (&pages[0], &pages[1], &pages[2]);
    pilot.call(&["subpage", "attach", parent, kept, "--json"]);
    pilot.call(&["subpage", "attach", parent, archived, "--json"]);
    pilot.call(&["archive", archived, "--json"]);
    let listed = pilot.call(&["subpage", "ls", parent, "--json"]);
    assert_eq!(listed["children"], json!([kept, archived]), "{listed}");
    assert_eq!(
        listed["subpages"]
            .as_array()
            .unwrap()
            .iter()
            .map(|row| (row["pageId"].clone(), row["archived"].clone()))
            .collect::<Vec<_>>(),
        vec![(json!(kept), json!(false)), (json!(archived), json!(true))],
        "{listed}"
    );
    assert_eq!(listed["progress"]["total"], 1, "{listed}");
    let text = pilot
        .command()
        .args(["subpage", "ls", parent])
        .output()
        .unwrap();
    let text = String::from_utf8(text.stdout).unwrap();
    assert!(
        text.contains(&format!("{archived}  archived  Archived")),
        "{text}"
    );
    let row = pilot.call(&["ls", "--json"])["pages"]
        .as_array()
        .unwrap()
        .iter()
        .find(|page| page["pageId"] == json!(parent))
        .cloned()
        .unwrap();
    assert_eq!(row["work"]["total"], 1, "{row}");
}

/// Sub-pages nest without a depth limit (#5820): a page with a parent takes children, a page with
/// children takes a parent, and a sub-page makes a new page of its own, all with no hierarchy
/// warning.
#[test]
fn subpages_nest_at_any_depth_and_create_below_a_child() {
    for serving in [false, true] {
        let mut pilot = Pilot::new(None);
        if serving {
            pilot.start();
        }
        let source = pilot.root.join("nesting.html");
        fs::write(&source, "<p>Nesting source</p>").unwrap();
        let pages: Vec<_> = ["Top", "Parent", "Child", "Grandchild"]
            .into_iter()
            .map(|title| {
                let made = pilot.call(&[
                    "page",
                    "create",
                    "--html",
                    "--reason",
                    "Exercise the HTML source path",
                    "--title",
                    title,
                    "--layout",
                    "column",
                    "--file",
                    source.to_str().unwrap(),
                    "--no-open",
                    "--json",
                ]);
                made["pageId"].as_str().unwrap().to_owned()
            })
            .collect();
        let (top, parent, child, grandchild) = (&pages[0], &pages[1], &pages[2], &pages[3]);
        pilot.call(&["subpage", "attach", parent, child, "--json"]);
        // A child takes a child of its own, and a page with children becomes a child.
        pilot.call(&["subpage", "attach", child, grandchild, "--json"]);
        pilot.call(&["subpage", "attach", top, parent, "--json"]);
        // The fourth level makes its own sub-page.
        let converted = pilot.call(&["subpage", "create", grandchild, "--title", "Made", "--json"]);
        let made = converted["childPage"].as_str().unwrap().to_owned();
        assert_eq!(
            pilot.call(&["subpage", "ls", grandchild, "--json"])["children"],
            json!([made]),
            "serving={serving}: {converted}"
        );
        for page in [top, parent, child, grandchild, &made] {
            let shown = pilot.call(&["show", page, "--json"]);
            assert!(
                !shown["page"]["warnings"]
                    .as_array()
                    .unwrap()
                    .iter()
                    .any(|flag| flag
                        .as_str()
                        .is_some_and(|flag| flag.starts_with("subpage-"))),
                "serving={serving}: {shown}"
            );
        }
        // A loop through every level is still refused.
        let out = pilot
            .command()
            .args(["subpage", "attach", made.as_str(), top, "--json"])
            .output()
            .unwrap();
        assert!(!out.status.success());
        let refused: Value = serde_json::from_slice(&out.stdout).unwrap();
        assert_eq!(refused["error"]["code"], "COLAB_LINK_REFUSED", "{refused}");
        assert_eq!(refused["error"]["reason"], "cycle", "{refused}");
    }
}

/// `tmt colab subpage` lists, attaches, moves, detaches and creates sub-pages, and the summary
/// stays a page field beside them (#5825); the owner list shows the same direct progress.
#[test]
fn subpage_commands_list_attach_move_detach_and_create_with_the_summary_beside_them() {
    fn run(pilot: &Pilot, args: &[&str]) -> std::process::Output {
        pilot
            .command()
            .env("TMT_AGENT", "1")
            .env("BROWSER", "/usr/bin/true")
            .args(args)
            .output()
            .unwrap()
    }
    for serving in [false, true] {
        let mut pilot = Pilot::new(None);
        if serving {
            pilot.start();
        }
        let source = pilot.root.join("work.html");
        fs::write(&source, "<h1>Plan</h1>").unwrap();
        let create = |title: &str| {
            pilot.call(&[
                "page",
                "create",
                "--html",
                "--reason",
                "Exercise the HTML source path",
                "--title",
                title,
                "--layout",
                "column",
                "--file",
                source.to_str().unwrap(),
                "--no-open",
                "--json",
            ])["pageId"]
                .as_str()
                .unwrap()
                .to_owned()
        };
        let (top, one, two) = (create("Top"), create("One"), create("Two"));
        let listed = |page: &str| pilot.call(&["subpage", "ls", page, "--json"]);
        let empty = listed(&top);
        assert_eq!(empty["children"], json!([]), "serving={serving}: {empty}");
        assert_eq!(empty["stage"], "discussion");
        // A unique prefix names a sub-page like any page.
        pilot.call(&["subpage", "attach", &top, &one[..8], "--json"]);
        pilot.call(&["subpage", "attach", &top, &two, "--before", &one, "--json"]);
        assert_eq!(listed(&top)["children"], json!([two, one]));
        pilot.call(&["subpage", "move", &top, &two, "--json"]);
        assert_eq!(listed(&top)["children"], json!([one, two]));
        pilot.call(&["page", "state", &one, "done", "--json"]);
        let shown = listed(&top);
        assert_eq!(shown["stage"], "in-progress", "{shown}");
        assert_eq!(shown["progress"]["done"], 1);
        assert_eq!(shown["progress"]["total"], 2);
        assert_eq!(shown["subpages"][0]["title"], "One", "{shown}");
        assert_eq!(shown["subpages"][0]["state"], "done", "{shown}");
        // The owner list shows the same direct progress and names each sub-page's parent.
        let rows = pilot.call(&["ls", "--json"]);
        let row = |id: &str| {
            rows["pages"]
                .as_array()
                .unwrap()
                .iter()
                .find(|page| page["pageId"] == id)
                .unwrap()
                .clone()
        };
        assert_eq!(
            row(&top)["work"],
            json!({"stage":"in-progress","done":1,"total":2})
        );
        assert_eq!(row(&one)["parent"], json!({"page":top,"index":0}));
        assert!(row(&top).get("parent").is_none());
        // The summary is beside the list and survives list changes.
        pilot.call(&[
            "summary",
            "set",
            &top,
            "--line1",
            "Half done",
            "--line2",
            "Next: two",
            "--json",
        ]);
        pilot.call(&["subpage", "detach", &top, &one, "--json"]);
        let after = listed(&top);
        assert_eq!(after["children"], json!([two]));
        assert_eq!(after["summary"]["line1"], "Half done", "{after}");
        pilot.call(&["summary", "clear", &top, "--json"]);
        assert!(listed(&top).get("summary").is_none());
        // Refusals name why and change nothing.
        let before = listed(&top);
        for (args, code, words) in [
            (
                vec!["subpage", "attach", &top, &two],
                "COLAB_INPUT_INVALID",
                "already a sub-page here",
            ),
            (
                vec!["subpage", "detach", &top, &one],
                "COLAB_INPUT_INVALID",
                "not a sub-page here",
            ),
            (
                vec!["subpage", "attach", &two, &top],
                "COLAB_LINK_REFUSED",
                "would make a loop",
            ),
            (
                vec!["subpage", "attach", &one, &two],
                "COLAB_LINK_REFUSED",
                "already a sub-page of",
            ),
            (
                vec!["subpage", "attach", &top, &top],
                "COLAB_LINK_REFUSED",
                "its own sub-page",
            ),
        ] {
            let mut args = args;
            args.push("--json");
            let out = run(&pilot, &args);
            assert!(!out.status.success(), "{args:?}: {out:?}");
            let error = serde_json::from_slice::<Value>(&out.stdout).unwrap()["error"].clone();
            assert_eq!(error["code"], code, "{args:?}: {error}");
            assert!(
                error["message"].as_str().unwrap().contains(words),
                "{error}"
            );
        }
        assert_eq!(listed(&top)["revision"], before["revision"]);
        // Create makes an empty blocks page by default, then attaches it.
        let created = pilot.call(&[
            "subpage",
            "create",
            &top,
            "--title",
            "Fresh <one>",
            "--json",
        ]);
        let child = created["childPage"].as_str().unwrap().to_owned();
        assert_eq!(listed(&top)["children"], json!([two, child]));
        let blocks = pilot.call(&["block", "ls", &child, "--json"]);
        assert_eq!(blocks["blocks"], json!([]));
        // An authored HTML page is explicit and retains the title heading.
        let html = pilot.call(&[
            "subpage",
            "create",
            &top,
            "--title",
            "HTML <one>",
            "--html",
            "--json",
        ]);
        let html_id = html["childPage"].as_str().unwrap();
        let read = pilot.call(&["page", "read", html_id, "--json"]);
        assert_eq!(read["source"], "<h1>HTML &lt;one&gt;</h1>\n");
        // The human list names each sub-page with its state.
        let text = String::from_utf8(run(&pilot, &["subpage", "ls", &top]).stdout).unwrap();
        assert!(text.contains("in-progress (0/3 done)"), "{text}");
        assert!(
            text.contains(&format!("{child}  todo  Fresh <one>")),
            "{text}"
        );
        // No task command, setting or flag remains.
        for args in [
            vec!["task", "ls", &top],
            vec!["settings", "wip-limit", "2"],
            vec!["settings", "github-repo", "none"],
        ] {
            assert!(!run(&pilot, &args).status.success(), "{args:?}");
        }
    }
}

/// Publish an old/racing client's valid work value without today's cross-page admission.
fn legacy_subpage_action(pilot: &Pilot, page: &str, action: &str, body: Value) {
    use tmt_colab::{
        decoder::StructuredKind,
        page::{self, PublicationPreparation, StructuredAction},
        store::Store,
    };
    let mut source = page::save::open_source(
        &pilot.root.join("selected"),
        support::decoder_config(BINARY.into()),
    )
    .unwrap();
    let before =
        page::read_work(&source.store, &source.keyring, page, &mut source.decoder).unwrap();
    let now = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .unwrap()
        .as_millis() as u64;
    let prepared = page::prepare_structured_publication(
        &source.store,
        &source.keyring,
        page,
        StructuredAction {
            kind: StructuredKind::Work,
            action,
            body: &body,
            expected_revision: Some(&before.revision),
            display_agent: None,
            operation_id: None,
        },
        &mut source.decoder,
        &|| Ok(now),
    )
    .unwrap();
    source.store.close().unwrap();
    let PublicationPreparation::Write(frozen) = prepared else {
        panic!("legacy fixture must publish a change")
    };
    let mut store = Store::open(&source.layout).unwrap();
    page::commit_publication(
        &mut store,
        &source.keyring,
        frozen.job(),
        frozen.packet(),
        frozen.chain(),
        now,
    )
    .unwrap();
    store.close().unwrap();
}

#[test]
fn subpage_legacy_hierarchies_read_with_warnings_and_can_be_repaired() {
    for (kind, warning) in [
        ("parents", "subpage-multiple-parents"),
        ("cycle", "subpage-cycle"),
    ] {
        let pilot = Pilot::new(None);
        let source = pilot.root.join("legacy.html");
        fs::write(&source, "<p>Legacy content</p>").unwrap();
        let pages: Vec<_> = ["A", "B", "C", "Unrelated", "Free"]
            .into_iter()
            .map(|title| {
                let made = pilot.call(&[
                    "page",
                    "create",
                    "--html",
                    "--reason",
                    "Exercise the HTML source path",
                    "--title",
                    title,
                    "--layout",
                    "column",
                    "--file",
                    source.to_str().unwrap(),
                    "--no-open",
                    "--json",
                ]);
                made["pageId"].as_str().unwrap().to_owned()
            })
            .collect();
        let (a, b, c, d, e) = (&pages[0], &pages[1], &pages[2], &pages[3], &pages[4]);
        let edges = match kind {
            "parents" => vec![(a, c), (b, c)],
            "cycle" => vec![(a, b), (b, a)],
            _ => unreachable!(),
        };
        for (parent, child) in &edges {
            legacy_subpage_action(&pilot, parent, "subpage.attach", json!({"pageId":child}));
        }
        let work_before: Vec<_> = pages
            .iter()
            .map(|page| pilot.call(&["subpage", "ls", page, "--json"]))
            .collect();
        let cache = pilot.root.join("selected/colab/work-index.json");
        assert!(
            cache.exists(),
            "explicit work reads must seed the cache control"
        );
        fs::remove_file(&cache).unwrap();
        for page in [a, b] {
            let shown = pilot.call(&["show", page, "--json"]);
            assert!(
                shown["page"]["warnings"]
                    .as_array()
                    .unwrap()
                    .iter()
                    .any(|flag| flag == warning),
                "{kind}: {shown}"
            );
            let read = pilot.call(&["page", "read", page, "--json"]);
            assert_eq!(read["source"], "<p>Legacy content</p>");
        }
        assert!(
            cache.exists(),
            "show may refresh the rebuildable work cache without changing page data"
        );
        for (page, before) in pages.iter().zip(&work_before) {
            let after = pilot.call(&["subpage", "ls", page, "--json"]);
            assert_eq!(after["children"], before["children"]);
            assert_eq!(after["revision"], before["revision"]);
        }
        for (parent, child) in &edges {
            assert_eq!(
                pilot.call(&["subpage", "ls", parent, "--json"])["children"],
                json!([child])
            );
        }
        let out = pilot
            .command()
            .args(["subpage", "attach", a, d, "--json"])
            .output()
            .unwrap();
        assert!(!out.status.success());
        let refused: Value = serde_json::from_slice(&out.stdout).unwrap();
        assert_eq!(refused["error"]["reason"], "invalid-hierarchy");
        // No global freeze: a disconnected component can still accept a valid link.
        pilot.call(&["subpage", "attach", d, e, "--json"]);
        let (repair_parent, repair_child) = edges[1];
        pilot.call(&["subpage", "detach", repair_parent, repair_child, "--json"]);
        for page in [a, b, c] {
            let shown = pilot.call(&["show", page, "--json"]);
            assert!(
                !shown["page"]["warnings"]
                    .as_array()
                    .unwrap()
                    .iter()
                    .any(|flag| flag
                        .as_str()
                        .is_some_and(|flag| flag.starts_with("subpage-"))),
                "{shown}"
            );
        }
    }
}

#[test]
fn subpage_detach_repairs_a_legacy_cycle() {
    let pilot = Pilot::new(None);
    let source = pilot.root.join("repair.html");
    fs::write(&source, "<p>Repair</p>").unwrap();
    let pages: Vec<_> = ["Top", "Middle"]
        .into_iter()
        .map(|title| {
            let made = pilot.call(&[
                "page",
                "create",
                "--html",
                "--reason",
                "Exercise the HTML source path",
                "--title",
                title,
                "--layout",
                "column",
                "--file",
                source.to_str().unwrap(),
                "--no-open",
                "--json",
            ]);
            made["pageId"].as_str().unwrap().to_owned()
        })
        .collect();
    let (top, middle) = (&pages[0], &pages[1]);
    pilot.call(&["subpage", "attach", top, middle, "--json"]);
    legacy_subpage_action(&pilot, middle, "subpage.attach", json!({"pageId":top}));
    pilot.call(&["subpage", "detach", middle, top, "--json"]);
    let repaired = pilot.call(&["subpage", "ls", middle, "--json"]);
    assert_eq!(repaired["children"], json!([]));
    let shown = pilot.call(&["show", middle, "--json"]);
    assert!(
        !shown["page"]["warnings"]
            .as_array()
            .unwrap()
            .contains(&json!("subpage-cycle"))
    );
}

#[test]
fn subpage_show_refreshes_fingerprints_after_page_edits() {
    for serving in [false, true] {
        let mut pilot = Pilot::new(None);
        if serving {
            pilot.start();
        }
        let source = pilot.root.join("fingerprints.html");
        fs::write(&source, "<p>Before</p>").unwrap();
        let pages: Vec<_> = ["Parent", "Middle"]
            .into_iter()
            .map(|title| {
                let made = pilot.call(&[
                    "page",
                    "create",
                    "--html",
                    "--reason",
                    "Exercise the HTML source path",
                    "--title",
                    title,
                    "--layout",
                    "column",
                    "--file",
                    source.to_str().unwrap(),
                    "--no-open",
                    "--json",
                ]);
                made["pageId"].as_str().unwrap().to_owned()
            })
            .collect();
        let (parent, middle) = (&pages[0], &pages[1]);
        pilot.call(&["subpage", "attach", parent, middle, "--json"]);
        // Warm a current graph, then simulate a publication from an older/racing writer.
        pilot.call(&["subpage", "ls", parent, "--json"]);
        let cache = pilot.root.join("selected/colab/work-index.json");
        let fingerprints =
            || -> Value { serde_json::from_slice(&fs::read(&cache).unwrap()).unwrap() };
        let before = fingerprints();
        assert!(before["pages"][middle]["fingerprint"].is_string());
        legacy_subpage_action(&pilot, middle, "subpage.attach", json!({"pageId":parent}));
        assert_eq!(
            fingerprints(),
            before,
            "publication leaves the derived cache stale"
        );
        let warn = || {
            let shown = pilot.call(&["show", parent, "--json"]);
            assert!(
                shown["page"]["warnings"]
                    .as_array()
                    .unwrap()
                    .contains(&json!("subpage-cycle")),
                "{shown}"
            );
        };
        warn();
        let linked = fingerprints();
        assert_ne!(
            linked["pages"][middle]["fingerprint"], before["pages"][middle]["fingerprint"],
            "show must refresh the edited page's cached fingerprint"
        );
        assert_eq!(linked["pages"][parent], before["pages"][parent]);
        // A source edit changes the progress key without removing the legacy relationship.
        pilot.call(&[
            "page",
            "patch",
            middle,
            "--find",
            "Before",
            "--replace",
            "After",
            "--json",
        ]);
        assert_eq!(fingerprints(), linked);
        warn();
        let edited = fingerprints();
        assert_ne!(
            edited["pages"][middle]["fingerprint"],
            linked["pages"][middle]["fingerprint"]
        );
        assert_eq!(edited["pages"][parent], linked["pages"][parent]);
        warn();
        assert_eq!(
            fingerprints(),
            edited,
            "an unchanged graph keeps its cached entries"
        );
        let read = pilot.call(&["page", "read", middle, "--json"]);
        assert_eq!(read["source"], "<p>After</p>");
        assert_eq!(
            pilot.call(&["subpage", "ls", middle, "--json"])["children"],
            json!([parent])
        );
    }
}

#[test]
fn structured_todo_keeps_its_number_after_edit_delete_and_restore() {
    let pilot = Pilot::new(None);
    let made = pilot.call(&[
        "page",
        "create",
        "--title",
        "Work",
        "--project",
        "Colab",
        "--no-open",
        "--json",
    ]);
    let page = made["pageId"].as_str().unwrap();
    let inserted = pilot.call(&[
        "block", "insert", page, "--type", "todo", "--text", "Ship", "--json",
    ]);
    let block = inserted["blockIds"][0].as_str().expect("block ID");
    let number = || {
        let layout = tmt_colab::keyring::Layout::existing(&pilot.root.join("selected"))
            .unwrap()
            .unwrap();
        tmt_colab::store::Store::read(&layout)
            .unwrap()
            .work_number(&format!("{page}:{block}"))
            .unwrap()
    };
    assert_eq!(number().as_deref(), Some("COLAB-2"));
    pilot.call(&["block", "delete", page, block, "--json"]);
    pilot.call(&["block", "restore", page, block, "--json"]);
    assert_eq!(number().as_deref(), Some("COLAB-2"));
}

#[test]
fn show_resolves_exact_owner_work_references() {
    let pilot = Pilot::new(None);
    let created = pilot.call(&[
        "page",
        "create",
        "--title",
        "Numbered work",
        "--project",
        "Colab",
        "--no-open",
        "--json",
    ]);
    let page = created["pageId"].as_str().unwrap();
    let direct = pilot.call(&["show", page, "--json"]);
    assert_eq!(direct["page"]["workNumber"], "COLAB-1");
    for reference in ["COLAB-1", "tmt/colab/COLAB-1", &page[..8]] {
        assert_eq!(pilot.call(&["show", reference, "--json"]), direct);
    }

    // One more live item than the Work summary carries. Resolve that item using its issued
    // number and canonical block ID, without relying on the summary projection.
    let ops: Vec<Value> = (0..=tmt_colab::limits::WORK_TODOS)
        .map(|n| {
            json!({
                "op": "insert",
                "id": format!("50000000-0000-4000-8000-{n:012}"),
                "type": "todo",
                "text": format!("Task {n}"),
            })
        })
        .collect();
    let file = pilot.root.join("numbered-todos.json");
    fs::write(&file, serde_json::to_vec(&ops).unwrap()).unwrap();
    pilot.call(&[
        "block",
        "batch",
        page,
        "--file",
        file.to_str().unwrap(),
        "--json",
    ]);
    let catalog = pilot.call(&["ls", "--json", "--work"]);
    let summary = catalog["pages"][0]["summary"]["todos"].as_array().unwrap();
    assert_eq!(summary.len(), tmt_colab::limits::WORK_TODOS);
    let blocks = pilot.call(&["block", "ls", page, "--json"]);
    let outside = blocks["blocks"]
        .as_array()
        .unwrap()
        .iter()
        .find(|block| !summary.iter().any(|todo| todo["id"] == block["id"]))
        .unwrap();
    let block = outside["id"].as_str().unwrap();
    let layout = tmt_colab::keyring::Layout::existing(&pilot.root.join("selected"))
        .unwrap()
        .unwrap();
    let store = tmt_colab::store::Store::read(&layout).unwrap();
    let number = store
        .work_number(&format!("{page}:{block}"))
        .unwrap()
        .unwrap();
    store.close().unwrap();
    let qualified = format!("tmt/colab/{number}");
    let todo = pilot.call(&["show", &qualified, "--json"]);
    assert_eq!(todo, pilot.call(&["show", &number, "--json"]));
    assert_eq!(todo["kind"], "todo");
    assert_eq!(todo["workNumber"], number);
    assert_eq!(todo["pageId"], page);
    assert_eq!(todo["blockId"], block);
    assert_eq!(todo["revision"], blocks["revision"]);
    assert_eq!(todo["block"]["text"], outside["text"]);
    assert_eq!(todo["block"]["props"], outside["props"]);
    let human = pilot.command().args(["show", &qualified]).output().unwrap();
    assert!(human.status.success(), "{human:?}");
    let human = String::from_utf8(human.stdout).unwrap();
    for expected in [&number, page, block, outside["text"]["s"].as_str().unwrap()] {
        assert!(human.contains(expected), "{human}");
    }

    let refused = |reference: &str, code: &str| {
        let out = pilot
            .command()
            .args(["show", reference, "--json"])
            .output()
            .unwrap();
        assert!(!out.status.success(), "{out:?}");
        let error: Value = serde_json::from_slice(&out.stdout).unwrap();
        assert_eq!(error["error"]["code"], code, "{error}");
    };
    refused("tmt/github/COLAB-1", "COLAB_WORK_REFERENCE_INVALID");
    refused("tmt/colab/COLAB-01", "COLAB_WORK_REFERENCE_INVALID");
    refused("tmt/colab/COLAB-1000", "COLAB_WORK_ITEM_NOT_FOUND");
    pilot.call(&["block", "delete", page, block, "--json"]);
    refused(&qualified, "COLAB_WORK_ITEM_UNAVAILABLE");
    pilot.call(&["delete", page, "--yes", "--json"]);
    refused("COLAB-1", "COLAB_WORK_ITEM_UNAVAILABLE");
}

fn owner_list_request(pilot: &Pilot, method: &str, path: &str, context: &Value) -> String {
    let mut socket = UnixStream::connect(pilot.socket()).unwrap();
    socket
        .set_read_timeout(Some(Duration::from_secs(5)))
        .unwrap();
    write!(
        socket,
        "{method} {path} HTTP/1.1\r\nHost: localhost\r\ntmt-device-context: {context}\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"
    )
    .unwrap();
    socket.shutdown(std::net::Shutdown::Write).unwrap();
    let mut reply = String::new();
    socket.read_to_string(&mut reply).unwrap();
    reply
}

fn owner_list_context(pilot: &Pilot) -> Value {
    json!({
        "deviceId": "30000000-0000-4000-8000-000000000001",
        "kind": "browser", "origin": "http://localhost", "name": "Fixture browser",
        "publicKey": pilot.owner_root(), "owner": true, "grantRevision": 1,
    })
}

#[test]
fn work_home_local_list_refuses_forwarded_owner_context() {
    let mut pilot = Pilot::new(None);
    pilot.start();
    let reply = owner_list_request(
        &pilot,
        "POST",
        "/.tmt/colab/local/page-list",
        &owner_list_context(&pilot),
    );
    assert!(reply.starts_with("HTTP/1.1 403"), "{reply}");
    pilot.stop();
}

#[test]
fn work_snapshot_and_show_agree_on_section_progress() {
    let pilot = Pilot::new(None);
    let create = |title| pilot.call(&["page", "create", "--title", title, "--no-open", "--json"]);
    let mixed = create("Mixed sections");
    let bare = create("No sections");
    let page = mixed["pageId"].as_str().unwrap();
    let bare = bare["pageId"].as_str().unwrap();
    let insert = |kind, text, props| {
        pilot.call(&[
            "block", "insert", page, "--type", kind, "--text", text, "--props", props, "--json",
        ]);
    };
    insert("heading", "Completed", r#"{"level":2}"#);
    insert("todo", "Shipped", r#"{"checked":true}"#);
    insert("heading", "Working", r#"{"level":2}"#);
    insert("todo", "First", r#"{"checked":true}"#);
    insert("todo", "Second", r#"{"checked":false}"#);
    insert("heading", "Pending", r#"{"level":2}"#);
    insert("todo", "Next", r#"{"checked":false}"#);
    insert("heading", "Excluded", r#"{"level":2,"progress":"off"}"#);
    insert("todo", "Example", r#"{"checked":false}"#);

    let show = |id| pilot.call(&["show", id, "--json"]);
    let expected = json!({"done":1,"inProgress":1,"todo":1,"unknown":0,"total":3});
    let listed = pilot.call(&["ls", "--json", "--work"]);
    let summary = |id| {
        listed["pages"]
            .as_array()
            .unwrap()
            .iter()
            .find(|row| row["pageId"] == id)
            .unwrap()["summary"]
            .clone()
    };
    assert_eq!(summary(page)["sectionProgress"], expected);
    // The page's to-dos (#6997), every one, the excluded section's too.
    assert_eq!(summary(page)["todoCount"], json!({"done":2,"total":5}));
    let shown = show(page);
    assert_eq!(shown["page"]["sectionProgress"], expected);
    assert_eq!(shown["page"]["progress"]["total"], 0);
    assert!(summary(bare).get("sectionProgress").is_none());
    assert!(show(bare)["page"].get("sectionProgress").is_none());
}

#[test]
fn work_home_cli_and_browser_share_the_owner_list_summary() {
    let mut pilot = Pilot::new(None);
    let created = pilot.call(&[
        "page",
        "create",
        "--title",
        "Work",
        "--project",
        "Colab",
        "--no-open",
        "--json",
    ]);
    let page = created["pageId"].as_str().unwrap();
    pilot.call(&[
        "page",
        "set",
        page,
        "--owner",
        "50000000-0000-1000-8000-000000000001",
        "--priority",
        "high",
        "--next",
        "Review",
        "--blocked",
        "Waiting",
        "--json",
    ]);
    pilot.call(&[
        "block",
        "insert",
        page,
        "--type",
        "todo",
        "--text",
        "Ship",
        "--props",
        r#"{"assignee":"Fixture agent"}"#,
        "--json",
    ]);
    let saved = pilot.call(&[
        "work",
        "order",
        "move",
        "Colab",
        "COLAB-1",
        "--last",
        "--revision",
        "0",
        "--json",
    ]);
    let check_list = |catalog: Value, work: bool| {
        if work {
            assert_eq!(catalog["projectOrders"], json!({"Colab": saved}));
            assert_eq!(catalog["projectOrdersOmitted"], json!([]));
        } else {
            assert!(catalog.get("projectOrders").is_none());
            assert!(catalog.get("projectOrdersOmitted").is_none());
        }
        catalog
    };
    let list_summary = |catalog: Value| {
        catalog["pages"]
            .as_array()
            .unwrap()
            .iter()
            .find(|row| row["pageId"] == page)
            .unwrap()["summary"]
            .clone()
    };
    assert!(list_summary(check_list(pilot.call(&["ls", "--json"]), false)).is_null());
    let offline = list_summary(check_list(pilot.call(&["ls", "--json", "--work"]), true));
    assert_eq!(offline["status"], "blocked");
    assert!(offline.get("blockedSinceMs").is_none());
    pilot.start();
    assert!(list_summary(check_list(pilot.call(&["ls", "--json"]), false)).is_null());
    let deadline = Instant::now() + Duration::from_secs(15);
    let local = loop {
        let summary = list_summary(check_list(pilot.call(&["ls", "--json", "--work"]), true));
        if summary.is_object() {
            break summary;
        }
        assert!(Instant::now() < deadline, "serve did not fold the page");
        thread::sleep(Duration::from_millis(20));
    };
    assert!(local["blockedSinceMs"].as_u64().is_some(), "{local}");
    let browser = owner_list_request(&pilot, "GET", "/api/pages", &owner_list_context(&pilot));
    assert!(browser.starts_with("HTTP/1.1 200"), "{browser}");
    assert_eq!(
        local,
        list_summary(serde_json::from_str(browser.split_once("\r\n\r\n").unwrap().1).unwrap())
    );
    assert_eq!(
        local["fields"]["owner"]["id"],
        "50000000-0000-1000-8000-000000000001"
    );
    assert_eq!(local["fields"]["priority"], "high");
    assert_eq!(local["fields"]["next"], "Review");
    assert_eq!(local["fields"]["blocked"], "Waiting");
    assert_eq!(local["todos"][0]["number"], "COLAB-2");
    assert_eq!(local["todos"][0]["assignee"], "Fixture agent");
    pilot.stop();
    assert_eq!(
        list_summary(check_list(pilot.call(&["ls", "--json", "--work"]), true)),
        local
    );
}

#[test]
fn a_numbering_failure_does_not_refuse_a_committed_todo() {
    let pilot = Pilot::new(None);
    let made = pilot.call(&[
        "page",
        "create",
        "--title",
        "Work",
        "--project",
        "Colab",
        "--no-open",
        "--json",
    ]);
    let page = made["pageId"].as_str().unwrap();
    let db = rusqlite::Connection::open(pilot.root.join("selected/colab/space.db")).unwrap();
    db.execute_batch("CREATE TRIGGER refuse_number BEFORE INSERT ON work_numbers BEGIN SELECT RAISE(ABORT, 'number unavailable'); END;").unwrap();
    let inserted = pilot.call(&[
        "block",
        "insert",
        page,
        "--type",
        "todo",
        "--text",
        "Still saved",
        "--json",
    ]);
    let block = inserted["blockIds"][0].as_str().unwrap();
    let listing = pilot.call(&["block", "ls", page, "--json"]);
    assert!(
        listing["blocks"]
            .as_array()
            .unwrap()
            .iter()
            .any(|row| row["id"] == block && row["text"]["s"] == "Still saved")
    );
    db.execute_batch("DROP TRIGGER refuse_number").unwrap();
}

#[test]
fn migration_numbers_existing_pages_in_creation_order() {
    let mut pilot = Pilot::new(None);
    let make = |title: &str| {
        pilot.call(&[
            "page",
            "create",
            "--title",
            title,
            "--project",
            "Colab",
            "--no-open",
            "--json",
        ])["pageId"]
            .as_str()
            .unwrap()
            .to_owned()
    };
    let first = make("First");
    let second = make("Second");
    let todo = pilot.call(&[
        "block",
        "insert",
        &first,
        "--type",
        "todo",
        "--text",
        "Existing task",
        "--json",
    ])["blockIds"][0]
        .as_str()
        .unwrap()
        .to_owned();
    let db = rusqlite::Connection::open(pilot.root.join("selected/colab/space.db")).unwrap();
    db.execute_batch("DROP TABLE recovery_operations; ALTER TABLE pages DROP COLUMN history_reclaimed_at_ms; DROP TABLE IF EXISTS page_deletions; DROP TABLE IF EXISTS answer_forms; DROP TABLE IF EXISTS work_title_exclusions; DROP TABLE IF EXISTS work_observed; DROP TABLE IF EXISTS work_status_cache; DROP TABLE IF EXISTS work_release_checks; DROP TABLE IF EXISTS work_release_facts; DROP TABLE work_numbers; DROP TABLE work_counters; DROP TABLE project_meta; PRAGMA user_version=22;").unwrap();
    drop(db);
    let started = pilot.start();
    assert!(started.get("error").is_none(), "serve failed: {started}");
    let first_number = pilot.call(&["show", &first, "--json"]);
    let second_number = pilot.call(&["show", &second, "--json"]);
    assert_eq!(first_number["page"]["workNumber"], "COLAB-1");
    assert_eq!(second_number["page"]["workNumber"], "COLAB-2");
    let layout = tmt_colab::keyring::Layout::existing(&pilot.root.join("selected"))
        .unwrap()
        .unwrap();
    assert_eq!(
        tmt_colab::store::Store::read(&layout)
            .unwrap()
            .work_number(&format!("{first}:{todo}"))
            .unwrap()
            .as_deref(),
        Some("COLAB-3")
    );
    pilot.stop();
}

#[test]
fn migration_numbers_pages_even_when_a_log_row_cannot_be_read() {
    let pilot = Pilot::new(None);
    let make = |title: &str| {
        pilot.call(&[
            "page",
            "create",
            "--title",
            title,
            "--project",
            "Colab",
            "--no-open",
            "--json",
        ])["pageId"]
            .as_str()
            .unwrap()
            .to_owned()
    };
    let pages = [make("First"), make("Second")];
    let layout = tmt_colab::keyring::Layout::existing(&pilot.root.join("selected"))
        .unwrap()
        .unwrap();
    let db = rusqlite::Connection::open(layout.directory.join("space.db")).unwrap();
    db.execute_batch("UPDATE membership_log SET envelope=X'00' WHERE revision=(SELECT MIN(revision) FROM membership_log); DROP TABLE recovery_operations; ALTER TABLE pages DROP COLUMN history_reclaimed_at_ms; DROP TABLE IF EXISTS page_deletions; DROP TABLE IF EXISTS answer_forms; DROP TABLE IF EXISTS work_title_exclusions; DROP TABLE IF EXISTS work_observed; DROP TABLE IF EXISTS work_status_cache; DROP TABLE IF EXISTS work_release_checks; DROP TABLE IF EXISTS work_release_facts; DROP TABLE work_numbers; DROP TABLE work_counters; DROP TABLE project_meta; PRAGMA user_version=22;").unwrap();
    drop(db);
    let store = tmt_colab::store::Store::open(&layout).unwrap();
    let numbers: Vec<_> = pages
        .iter()
        .map(|page| store.work_number(page).unwrap().unwrap())
        .collect();
    assert!(numbers.iter().all(|number| number.starts_with("COLAB-")));
    assert_ne!(numbers[0], numbers[1]);
}

#[test]
fn invalid_heading_progress_names_the_value_and_clear_form() {
    let pilot = Pilot::new(None);
    let page = pilot.call(&["page", "create", "--title", "Plan", "--no-open", "--json"]);
    let page = page["pageId"].as_str().unwrap();
    let block = pilot.call(&[
        "block", "insert", page, "--type", "heading", "--text", "Scope", "--json",
    ]);
    let id = block["blockIds"][0].as_str().unwrap();
    // `done`, the retired hand mark (#6997), is refused like any other value: progress is counted.
    for value in ["progress=maybe", "progress=done"] {
        let error = pilot
            .command()
            .args(["block", "props", page, id, "--set", value, "--json"])
            .output()
            .unwrap();
        assert!(!error.status.success(), "{value}");
        let reply: Value = serde_json::from_slice(&error.stdout).unwrap();
        assert!(
            reply["error"]["message"]
                .as_str()
                .unwrap()
                .contains("accepts only off"),
            "{value}"
        );
    }
    let ops = pilot.root.join("done-op.json");
    std::fs::write(
        &ops,
        format!(r#"[{{"op":"props","id":"{id}","set":{{"progress":"done"}}}}]"#),
    )
    .unwrap();
    let raw = pilot
        .command()
        .args(["block", "batch", page, "--file"])
        .arg(&ops)
        .arg("--json")
        .output()
        .unwrap();
    assert!(!raw.status.success(), "a raw props op cannot write done");
    pilot.call(&[
        "block",
        "props",
        page,
        id,
        "--set",
        "progress=off",
        "--json",
    ]);
    pilot.call(&["block", "props", page, id, "--set", "progress=", "--json"]);
}
#[test]
fn a_topic_is_an_h2_set_by_block_props_and_exports_as_one_section() {
    let pilot = Pilot::new(None);
    let created = pilot.call(&[
        "page",
        "create",
        "--title",
        "Plan",
        "--structured",
        "--no-open",
        "--json",
    ]);
    let page = created["pageId"].as_str().unwrap();
    let insert = |kind: &str, props: &str, text: &str| {
        pilot.call(&[
            "block", "insert", page, "--type", kind, "--props", props, "--text", text, "--json",
        ])["blockIds"][0]
            .as_str()
            .unwrap()
            .to_owned()
    };
    let topic = insert("heading", r#"{"level":2}"#, "Search");
    insert("paragraph", "{}", "Under it");
    let detail = insert("heading", r#"{"level":3}"#, "Detail");
    insert("heading", r#"{"level":2}"#, "Other");
    pilot.call(&[
        "block",
        "props",
        page,
        &topic,
        "--set",
        "topic=true",
        "--json",
    ]);
    let refused = |id: &str, set: &str| {
        let output = pilot
            .command()
            .args(["block", "props", page, id, "--set", set, "--json"])
            .output()
            .unwrap();
        assert!(!output.status.success(), "{set} on {id}");
    };
    // Only an H2 is a topic: neither marking an H3 nor turning the topic into one is admitted.
    refused(&detail, "topic=true");
    refused(&topic, "level=3");
    let types = pilot.call(&["block", "types", "--json"]);
    assert!(types.to_string().contains("\"topic\""));
    let destination = pilot.root.join("export");
    fs::create_dir(&destination).unwrap();
    let exported = pilot.call(&[
        "export",
        page,
        "--dir",
        destination.to_str().unwrap(),
        "--json",
    ]);
    let html = fs::read_to_string(
        PathBuf::from(exported["directory"].as_str().unwrap()).join("page.html"),
    )
    .unwrap();
    assert!(
        html.contains(
            "<section data-topic>\n<h2 data-topic>Search</h2>\n<p>Under it</p>\n<h3>Detail</h3>\n</section>\n<h2>Other</h2>\n"
        ),
        "{html}"
    );
    pilot.call(&["block", "props", page, &topic, "--unset", "topic", "--json"]);
}

#[test]
fn block_retype_keeps_the_id_text_and_shared_props_and_refuses_other_types() {
    let pilot = Pilot::new(None);
    let page = pilot.call(&["page", "create", "--title", "Plan", "--no-open", "--json"]);
    let page = page["pageId"].as_str().unwrap();
    let made = pilot.call(&[
        "block",
        "insert",
        page,
        "--type",
        "list",
        "--props",
        r#"{"indent":1,"style":"number"}"#,
        "--text",
        "Ship it",
        "--json",
    ]);
    let id = made["blockIds"][0].as_str().unwrap();
    let todo = pilot.call(&["block", "retype", page, id, "--type", "todo", "--json"]);
    assert_eq!(todo["ops"][0], json!({"op": "retype", "id": id}));
    let got = pilot.call(&["block", "get", page, id, "--json"]);
    assert_eq!(got["block"]["type"], "todo", "{got}");
    // A list's indent stays on the to-do; its numbering style does not.
    assert_eq!(got["block"]["props"], json!({"indent": 1}), "{got}");
    assert_eq!(got["block"]["base"], "Ship it", "{got}");
    pilot.call(&[
        "block", "retype", page, id, "--type", "heading", "--level", "3", "--json",
    ]);
    let got = pilot.call(&["block", "get", page, id, "--json"]);
    assert_eq!(got["block"]["props"], json!({"level": 3}), "{got}");
    failure(
        &pilot,
        &[
            "block",
            "retype",
            page,
            id,
            "--type",
            "paragraph",
            "--level",
            "2",
            "--json",
        ],
        "COLAB_INPUT_INVALID",
    );
    let table = pilot.call(&[
        "block",
        "insert",
        page,
        "--type",
        "table",
        "--props",
        r#"{"columns":[{"id":"a","name":"A"}]}"#,
        "--json",
    ]);
    let table = table["blockIds"][0].as_str().unwrap();
    let refused = pilot
        .command()
        .args([
            "block",
            "retype",
            page,
            table,
            "--type",
            "paragraph",
            "--json",
        ])
        .output()
        .unwrap();
    assert!(!refused.status.success());
}
#[test]
fn work_order_moves_a_number_then_reads_the_same_order_offline() {
    let pilot = Pilot::new(None);
    let made = pilot.call(&[
        "page",
        "create",
        "--title",
        "Plan",
        "--project",
        "Alpha",
        "--no-open",
        "--json",
    ]);
    let id = made["pageId"].as_str().unwrap();
    let saved = pilot.call(&[
        "work",
        "order",
        "move",
        "Alpha",
        "ALPHA-1",
        "--last",
        "--revision",
        "0",
        "--json",
    ]);
    assert_eq!(saved, json!({"revision":1,"items":[id]}));
    let shown = pilot.call(&["work", "order", "show", "Alpha", "--json"]);
    assert_eq!(shown["items"], saved["items"]);
    assert_eq!(shown["revision"], saved["revision"]);
    assert_eq!(
        shown["itemDetails"],
        json!([{"id":id,"number":"ALPHA-1","title":"Plan"}])
    );
    let stale = pilot
        .command()
        .args([
            "work",
            "order",
            "move",
            "Alpha",
            "ALPHA-1",
            "--unrank",
            "--revision",
            "0",
            "--json",
        ])
        .output()
        .unwrap();
    assert!(!stale.status.success());
    let err: Value = serde_json::from_slice(&stale.stdout).unwrap();
    assert_eq!(err["error"]["current"], saved);
    assert_eq!(err["error"]["code"], "COLAB_ORDER_CONFLICT");
    let noop = pilot.call(&[
        "work",
        "order",
        "move",
        "Alpha",
        "ALPHA-1",
        "--before",
        "ALPHA-1",
        "--revision",
        "1",
        "--json",
    ]);
    assert_eq!(noop["changed"], false);
    let missing = pilot
        .command()
        .args(["work", "order", "show", "Nobody", "--json"])
        .output()
        .unwrap();
    assert!(!missing.status.success());
    let err: Value = serde_json::from_slice(&missing.stdout).unwrap();
    assert!(err["error"]["message"].as_str().unwrap().contains("Nobody"));
    let readable = pilot
        .command()
        .args(["work", "order", "show", "Alpha"])
        .output()
        .unwrap();
    assert!(
        String::from_utf8(readable.stdout)
            .unwrap()
            .contains("ALPHA-1 Plan")
    );
    assert_eq!(
        pilot.call(&["work", "order", "show", "Alpha", "--json"]),
        shown
    );
}

#[test]
fn project_work_numbers_survive_rename_delete_recreation_and_prefix_collisions() {
    let pilot = Pilot::new(None);
    let create = |title: &str, project: &str| {
        let made = pilot.call(&[
            "page",
            "create",
            "--title",
            title,
            "--project",
            project,
            "--no-open",
            "--json",
        ]);
        let id = made["pageId"].as_str().unwrap();
        pilot.call(&["show", id, "--json"])["page"]["workNumber"]
            .as_str()
            .unwrap()
            .to_owned()
    };
    assert_eq!(create("First", "Alpha"), "ALPHA-1");
    pilot.call(&["project", "rename", "Alpha", "Beta", "--json"]);
    assert_eq!(create("Second", "Beta"), "ALPHA-2");
    pilot.call(&["project", "delete", "Beta", "--json"]);
    assert_eq!(create("Third", "Alpha"), "ALPHA-3");
    create("Fourth", "Gamma");
    let conflict = pilot
        .command()
        .args(["project", "set", "Gamma", "--prefix", "ALPHA", "--json"])
        .output()
        .unwrap();
    assert!(!conflict.status.success());
    assert_eq!(create("Fifth", "Gamma"), "GAMMA-2");
    let set = pilot.call(&[
        "project",
        "set",
        "Gamma",
        "--release-tag-prefix",
        "gui/v",
        "--json",
    ]);
    assert_eq!(set["releaseTagPrefix"], "gui/v");
    let list = pilot.call(&["project", "ls", "--json"]);
    let gamma = list["projects"]
        .as_array()
        .unwrap()
        .iter()
        .find(|row| row["name"] == "Gamma")
        .unwrap();
    assert_eq!(gamma["releaseTagPrefix"], "gui/v");
    let cleared = pilot.call(&[
        "project",
        "set",
        "Gamma",
        "--clear-release-tag-prefix",
        "--json",
    ]);
    assert!(cleared["releaseTagPrefix"].is_null());
}

#[test]
fn page_work_fields_and_number_survive_edits_and_conflicts() {
    let pilot = Pilot::new(None);
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Work",
        "--project",
        "Colab",
        "--no-open",
        "--json",
    ]);
    let page = created["pageId"].as_str().unwrap();
    let before = pilot.call(&["page", "read", page, "--json"]);
    let stale = before["revision"].as_str().unwrap();
    pilot.call(&[
        "page",
        "set",
        page,
        "--owner",
        "50000000-0000-1000-8000-000000000001",
        "--priority",
        "high",
        "--next",
        "Review",
        "--blocked",
        "Waiting",
        "--json",
    ]);
    let shown = pilot.call(&["show", page, "--json"]);
    assert_eq!(shown["page"]["workNumber"], "COLAB-1");
    assert_eq!(shown["page"]["priority"], "high");
    assert_eq!(
        shown["page"]["owner"]["id"],
        "50000000-0000-1000-8000-000000000001"
    );
    assert_eq!(shown["page"]["next"], "Review");
    assert_eq!(shown["page"]["blocked"], "Waiting");
    let list = pilot.call(&["ls", "--json"]);
    let row = list["pages"]
        .as_array()
        .unwrap()
        .iter()
        .find(|row| row["pageId"] == page)
        .unwrap();
    assert_eq!(row["workNumber"], "COLAB-1");
    assert_eq!(row["next"], "Review");
    {
        let layout = tmt_colab::keyring::Layout::existing(&pilot.root.join("selected"))
            .unwrap()
            .unwrap();
        let _lock = layout.serve_lock().unwrap();
        let key = tmt_colab::keyring::Keyring::read(&layout).unwrap();
        let mut store = tmt_colab::store::Store::write_existing(&layout).unwrap();
        let head = store
            .owner_head(&key.space_id, &key.owner_public())
            .unwrap()
            .unwrap();
        let mut engine = tmt_colab::transitions::Engine::with_decoder_config(
            support::decoder_config(BINARY.into()),
        )
        .unwrap();
        let now = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .unwrap()
            .as_millis() as u64;
        engine
            .advance_epoch(
                &mut store,
                &key,
                tmt_colab::transitions::EpochAdvance {
                    operation_id: "40000000-0000-4000-8000-000000000098",
                    expected_revision: head.revision,
                    page,
                },
                now,
            )
            .unwrap();
        store.close().unwrap();
    }
    assert_eq!(
        pilot.call(&["show", page, "--json"])["page"]["next"],
        "Review"
    );
    let refused = pilot
        .command()
        .args([
            "page",
            "set",
            page,
            "--priority",
            "low",
            "--expected-revision",
            stale,
            "--json",
        ])
        .output()
        .unwrap();
    assert!(!refused.status.success());
    assert_eq!(
        pilot.call(&["show", page, "--json"])["page"]["priority"],
        "high"
    );
    pilot.call(&[
        "page",
        "set",
        page,
        "--clear-owner",
        "--clear-next",
        "--clear-blocked",
        "--json",
    ]);
    let cleared = pilot.call(&["show", page, "--json"]);
    assert!(cleared["page"].get("owner").is_none());
    assert!(cleared["page"].get("next").is_none());
    assert!(cleared["page"].get("blocked").is_none());
}

#[test]
fn page_state_and_title_commands_read_filter_and_never_auto_complete() {
    fn call(pilot: &Pilot, args: &[&str]) -> Value {
        let out = pilot
            .command()
            .env("TMT_AGENT", "1")
            .env("BROWSER", "/usr/bin/true")
            .args(args)
            .output()
            .unwrap();
        assert!(out.status.success(), "{args:?}: {out:?}");
        serde_json::from_slice(&out.stdout).unwrap()
    }
    for serving in [false, true] {
        let mut pilot = Pilot::new(None);
        if serving {
            pilot.start();
        }
        let page = call(
            &pilot,
            &[
                "page",
                "create",
                "--html",
                "--reason",
                "Exercise the HTML source path",
                "--title",
                "State test",
                "--layout",
                "column",
                "--no-open",
                "--json",
            ],
        )["pageId"]
            .as_str()
            .unwrap()
            .to_owned();
        let shell = call(
            &pilot,
            &["dashboard", "create", "--title", "Shell", "--json"],
        )["pageId"]
            .as_str()
            .unwrap()
            .to_owned();
        let shell_show = call(&pilot, &["show", &shell, "--json"]);
        assert!(shell_show["page"]["state"].is_null());
        assert!(shell_show["page"]["progress"].is_null());
        let denied = pilot
            .command()
            .env("TMT_AGENT", "1")
            .env("BROWSER", "/usr/bin/true")
            .args(["page", "state", &shell, "done", "--json"])
            .output()
            .unwrap();
        assert!(!denied.status.success());
        let show = || call(&pilot, &["show", &page, "--json"]);
        assert_eq!(show()["page"]["state"], "todo");
        assert_eq!(
            show()["page"]["progress"],
            json!({"done":0,"inProgress":0,"todo":0,"unknown":0,"total":0})
        );
        call(&pilot, &["page", "state", &page, "in-progress", "--json"]);
        // Every sub-page done never completes the page: its state is the owner's alone.
        let child = call(
            &pilot,
            &["subpage", "create", &page, "--title", "Finish", "--json"],
        )["childPage"]
            .as_str()
            .unwrap()
            .to_owned();
        call(&pilot, &["page", "state", &child, "done", "--json"]);
        assert_eq!(show()["page"]["state"], "in-progress");
        assert_eq!(
            show()["page"]["progress"],
            json!({"done":1,"inProgress":0,"todo":0,"unknown":0,"total":1})
        );
        let filtered = call(&pilot, &["ls", "--state", "in-progress", "--json"]);
        assert!(
            filtered["pages"]
                .as_array()
                .unwrap()
                .iter()
                .any(|row| row["pageId"] == page && row["state"] == "in-progress")
        );
        assert!(
            !filtered["pages"]
                .as_array()
                .unwrap()
                .iter()
                .any(|row| row["pageId"] == shell)
        );
        let stale = call(&pilot, &["page", "state", &page, "done", "--json"])["revision"]
            .as_str()
            .unwrap()
            .to_owned();
        assert_eq!(show()["page"]["state"], "done");

        // A rename (#6709) changes the title `show` and `ls` read, and never the page's text.
        let source = call(&pilot, &["page", "read", &page, "--json"])["source"].clone();
        assert!(source.is_string());
        let renamed = call(&pilot, &["page", "title", &page, "Launch plan", "--json"]);
        assert_eq!(renamed["changed"], true);
        assert_eq!(show()["page"]["title"], "Launch plan");
        assert_eq!(
            call(&pilot, &["page", "read", &page, "--json"])["source"],
            source
        );
        assert!(
            call(&pilot, &["ls", "--json"])["pages"]
                .as_array()
                .unwrap()
                .iter()
                .any(|row| row["pageId"] == page && row["title"] == "Launch plan")
        );
        // The same title again changes nothing.
        let again = call(&pilot, &["page", "title", &page, "Launch plan", "--json"]);
        assert_eq!(again["changed"], false);
        // A dashboard is renamed the same way.
        call(&pilot, &["page", "title", &shell, "Team board", "--json"]);
        assert_eq!(
            call(&pilot, &["show", &shell, "--json"])["page"]["title"],
            "Team board"
        );
        // A stale revision, an empty, padded or multi-line title, and an archived page write nothing.
        let refused = |args: &[&str]| {
            let output = pilot
                .command()
                .env("TMT_AGENT", "1")
                .env("BROWSER", "/usr/bin/true")
                .args(args)
                .output()
                .unwrap();
            assert!(!output.status.success(), "{args:?}");
        };
        refused(&[
            "page",
            "title",
            &page,
            "Old base",
            "--expected-revision",
            &stale,
            "--json",
        ]);
        for bad in ["", "   ", " Launch", "Two\nlines"] {
            refused(&["page", "title", &page, bad, "--json"]);
        }
        assert_eq!(show()["page"]["title"], "Launch plan");
        // A page icon (#6997): one emoji the owner sets and clears, which the list's summary reads.
        let summary = || {
            call(&pilot, &["ls", "--json", "--work"])["pages"]
                .as_array()
                .unwrap()
                .iter()
                .find(|row| row["pageId"] == page)
                .unwrap()["summary"]
                .clone()
        };
        let iconed = call(&pilot, &["page", "icon", &page, "🚀", "--json"]);
        assert_eq!(iconed["changed"], true);
        assert_eq!(summary()["icon"], "🚀");
        for bad in ["a", "🚀🚀", "🚀 ", "🇹"] {
            refused(&["page", "icon", &page, bad, "--json"]);
        }
        refused(&["page", "icon", &page, "--json"]);
        assert_eq!(summary()["icon"], "🚀");
        let cleared = call(&pilot, &["page", "icon", &page, "--clear", "--json"]);
        assert_eq!(cleared["changed"], true);
        assert!(summary().get("icon").is_none());
        call(&pilot, &["archive", &child, "--json"]);
        refused(&["page", "title", &child, "Later", "--json"]);
        refused(&["page", "icon", &child, "🚀", "--json"]);
    }
}

#[test]
fn state_filtered_listing_reports_unreadable_pages_and_includes_archived_when_requested() {
    use tmt_colab::{keyring::Layout, store::Store};
    let pilot = Pilot::new(None);
    let active = titled_page(&pilot, "Active state");
    let archived = titled_page(&pilot, "Archived state");
    let archived_unknown = titled_page(&pilot, "Unreadable archived state");
    pilot.call(&["archive", &archived, "--json"]);
    pilot.call(&["archive", &archived_unknown, "--json"]);
    // A catalog-only page has neither epoch secret nor content and cannot supply a state.
    let unknown = "10000000-0000-4000-8000-000000000099";
    let layout = Layout::existing(&pilot.root.join("selected"))
        .unwrap()
        .unwrap();
    let store = Store::open(&layout).unwrap();
    store.create_page(unknown).unwrap();
    drop(store);
    // Simulate an archived page whose local content key cannot decrypt its content.
    let db = rusqlite::Connection::open(layout.directory.join("space.db")).unwrap();
    assert_eq!(
        db.execute(
            "UPDATE epoch_secrets SET secret = zeroblob(32) WHERE page = ?1",
            [&archived_unknown]
        )
        .unwrap(),
        1
    );
    drop(db);
    let filtered = pilot.call(&["ls", "--state", "todo", "--json"]);
    assert_eq!(filtered["stateUnavailable"], json!([unknown]));
    let human = pilot
        .command()
        .args(["ls", "--state", "todo"])
        .output()
        .unwrap();
    assert!(human.status.success());
    let text = String::from_utf8(human.stdout).unwrap();
    assert!(text.contains("State unavailable"));
    assert!(text.contains(unknown));
    assert!(
        filtered["pages"]
            .as_array()
            .unwrap()
            .iter()
            .any(|row| row["pageId"] == active)
    );
    assert!(
        !filtered["pages"]
            .as_array()
            .unwrap()
            .iter()
            .any(|row| row["pageId"] == unknown || row["pageId"] == archived)
    );
    let with_archived = pilot.call(&["ls", "--archived", "--state", "todo", "--json"]);
    let unavailable = with_archived["stateUnavailable"].as_array().unwrap();
    assert_eq!(unavailable.len(), 2);
    assert!(unavailable.contains(&json!(unknown)));
    assert!(unavailable.contains(&json!(archived_unknown)));
    let rows = with_archived["pages"].as_array().unwrap();
    assert!(rows.iter().any(|row| row["pageId"] == active));
    assert!(
        rows.iter()
            .any(|row| row["pageId"] == archived && row["archived"] == true)
    );
}

#[test]
fn show_reuses_one_work_index_including_archived_pages() {
    let pilot = Pilot::new(None);
    let active = titled_page(&pilot, "Active cache");
    let archived = titled_page(&pilot, "Archived cache");
    let deleted = titled_page(&pilot, "Deleted cache");
    pilot.call(&["archive", &archived, "--json"]);
    pilot.call(&["show", &active, "--json"]);
    let cache = pilot.root.join("selected/colab/work-index.json");
    let warm: Value = serde_json::from_slice(&fs::read(&cache).unwrap()).unwrap();
    assert!(warm["pages"][&deleted]["fingerprint"].is_string());
    pilot.call(&["delete", &deleted, "--yes", "--json"]);
    pilot.call(&["show", &active, "--json"]);
    let before = fs::read(&cache).unwrap();
    let parsed: Value = serde_json::from_slice(&before).unwrap();
    assert!(
        parsed["pages"].get(&deleted).is_none(),
        "deleted page must be pruned"
    );
    assert!(
        parsed["pages"][&archived]["fingerprint"].is_string(),
        "archived page must remain indexed"
    );
    let modified = fs::metadata(&cache).unwrap().modified().unwrap();
    pilot.call(&["show", &active, "--json"]);
    assert_eq!(fs::read(&cache).unwrap(), before);
    assert_eq!(
        fs::metadata(&cache).unwrap().modified().unwrap(),
        modified,
        "unchanged show must not rewrite the cache"
    );
}

/// A new epoch of a page of blocks, through the real owner path (#6004): the baseline drops the
/// oldest tombstones of a page over its purge line, a restore of one of them is then refused as not
/// found with nothing written, a tombstone that stayed still restores, and what the page carries
/// beside its blocks (its question registry and its state) survives into the new epoch.
#[test]
fn a_new_epoch_of_a_page_of_blocks_purges_old_tombstones_and_keeps_its_metadata() {
    let pilot = Pilot::new(None);
    let call = |args: &[&str]| pilot.call(args);
    let code = |args: &[&str]| {
        let out = pilot
            .command()
            .env("TMT_AGENT", "1")
            .env("BROWSER", "/usr/bin/true")
            .args(args)
            .output()
            .unwrap();
        assert!(!out.status.success(), "{args:?}: {out:?}");
        serde_json::from_slice::<Value>(&out.stdout).unwrap()["error"]["code"]
            .as_str()
            .unwrap()
            .to_owned()
    };
    let created = call(&[
        "page",
        "create",
        "--title",
        "Big",
        "--structured",
        "--no-open",
        "--json",
    ]);
    let page = created["pageId"].as_str().unwrap();
    call(&["page", "state", page, "done", "--json"]);
    let question = call(&[
        "block",
        "insert",
        page,
        "--type",
        "question",
        "--props",
        r#"{"description":"Why."}"#,
        "--text",
        "Ship?",
        "--json",
    ]);
    assert_eq!(question["blockIds"].as_array().unwrap().len(), 1);
    // 1539 paragraphs: with the question, 1540 blocks, four over the purge line.
    let id = |n: usize| format!("50000000-0000-4000-8000-{n:012}");
    let total = 1539;
    for start in (0..total).step_by(256) {
        let ops: Vec<Value> = (start..(start + 256).min(total))
            .map(|n| json!({"op": "insert", "id": id(n), "type": "paragraph", "text": "x"}))
            .collect();
        let file = pilot.root.join("ops.json");
        fs::write(&file, serde_json::to_vec(&ops).unwrap()).unwrap();
        call(&[
            "block",
            "batch",
            page,
            "--file",
            file.to_str().unwrap(),
            "--json",
        ]);
    }
    // Five deletions, one after another, so their times differ and the first is the oldest.
    for n in 0..5 {
        call(&["block", "delete", page, &id(n), "--json"]);
    }
    let count = |all: bool| {
        let mut args = vec!["block", "ls", page, "--json"];
        if all {
            args.push("--all");
        }
        call(&args)["blocks"].as_array().unwrap().len()
    };
    assert_eq!(count(true), 1540);
    assert_eq!(count(false), 1535);

    let layout = tmt_colab::keyring::Layout::existing(&pilot.root.join("selected"))
        .unwrap()
        .unwrap();
    {
        let _lock = layout.serve_lock().unwrap();
        let key = tmt_colab::keyring::Keyring::read(&layout).unwrap();
        let mut store = tmt_colab::store::Store::write_existing(&layout).unwrap();
        let head = store
            .owner_head(&key.space_id, &key.owner_public())
            .unwrap()
            .unwrap();
        let mut engine = tmt_colab::transitions::Engine::with_decoder_config(
            support::decoder_config(BINARY.into()),
        )
        .unwrap();
        let now = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .unwrap()
            .as_millis() as u64;
        engine
            .advance_epoch(
                &mut store,
                &key,
                tmt_colab::transitions::EpochAdvance {
                    operation_id: "40000000-0000-4000-8000-000000000098",
                    expected_revision: head.revision,
                    page,
                },
                now,
            )
            .unwrap();
        store.close().unwrap();
    }
    // The four oldest tombstones are gone, the newest stayed: 1536 blocks, 1535 of them live.
    assert_eq!(count(true), 1536);
    assert_eq!(count(false), 1535);
    for n in 0..4 {
        assert_eq!(
            code(&["block", "restore", page, &id(n), "--json"]),
            "COLAB_BLOCK_NOT_FOUND"
        );
    }
    assert_eq!(count(true), 1536, "a refused restore writes nothing");
    call(&["block", "restore", page, &id(4), "--json"]);
    assert_eq!(count(false), 1536);
    // The registry and the state came across the new epoch.
    assert_eq!(
        call(&["question", "ls", page, "--json"])["questions"]
            .as_array()
            .unwrap()
            .len(),
        1
    );
    let destination = pilot.root.join("export");
    fs::create_dir(&destination).unwrap();
    let exported = call(&[
        "export",
        page,
        "--dir",
        destination.to_str().unwrap(),
        "--json",
    ]);
    let manifest: Value = serde_json::from_slice(
        &fs::read(PathBuf::from(exported["directory"].as_str().unwrap()).join("manifest.json"))
            .unwrap(),
    )
    .unwrap();
    assert_eq!(manifest["epoch"], "2");
    assert_eq!(manifest["pageType"], "blocks");
}

#[test]
fn a_page_of_blocks_exports_blocks_json_and_rendered_html_offline_and_serving() {
    for serving in [false, true] {
        let mut pilot = Pilot::new(None);
        if serving {
            pilot.start();
        }
        let created = pilot.call(&[
            "page",
            "create",
            "--title",
            "Plan",
            "--structured",
            "--no-open",
            "--json",
        ]);
        let page = created["pageId"].as_str().unwrap();
        pilot.call(&[
            "block", "insert", page, "--type", "heading", "--text", "Roadmap", "--json",
        ]);
        pilot.call(&[
            "block",
            "insert",
            page,
            "--type",
            "paragraph",
            "--text",
            "Ship <it> & go",
            "--json",
        ]);
        let destination = pilot.root.join("export");
        fs::create_dir(&destination).unwrap();
        let exported = pilot.call(&[
            "export",
            page,
            "--dir",
            destination.to_str().unwrap(),
            "--json",
        ]);
        let directory = PathBuf::from(exported["directory"].as_str().unwrap());
        assert_eq!(
            fs::read_to_string(directory.join("page.html")).unwrap(),
            "<style>@layer tmt-starter{section{margin:0 0 16px}section>:last-child{margin-bottom:0}section[data-topic]{padding:12px 16px;border:1px solid var(--tmt-ui-surface-rule,#e6e2da);border-radius:12px;background:var(--tmt-ui-surface-topic,#f6f4ef)}h2[data-topic]::before{content:\"Topic\";display:inline-block;margin-inline-end:8px;padding:0 6px;border:1px solid var(--tmt-ui-surface-rule,#e6e2da);border-radius:6px;font-size:13px;font-weight:500;line-height:1.4;vertical-align:middle}li.list-indent-gap{list-style:none}li.todo{list-style-type:\"\\2610  \"}li.done{list-style-type:\"\\2611  \"}}</style>\n<h2>Roadmap</h2>\n<p>Ship &lt;it&gt; &amp; go</p>\n"
        );
        let blocks: Value =
            serde_json::from_slice(&fs::read(directory.join("blocks.json")).unwrap()).unwrap();
        assert_eq!(blocks.as_object().unwrap().len(), 2, "{blocks}");
        let manifest: Value =
            serde_json::from_slice(&fs::read(directory.join("manifest.json")).unwrap()).unwrap();
        assert_eq!(manifest["pageType"], "blocks");
        let files = manifest["files"].as_array().unwrap();
        let names: Vec<_> = files.iter().map(|f| f["name"].as_str().unwrap()).collect();
        assert_eq!(
            names,
            [
                "blocks.json",
                "page.html",
                "conversations.json",
                "conversations.md"
            ]
        );
        assert_eq!(files[1]["derivedFrom"], "blocks.json");
        assert!(files[0].get("derivedFrom").is_none());
        // The round trip: the exported HTML is a page of its own, byte for byte.
        let html = directory.join("page.html");
        let copy = pilot.call(&[
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Copy",
            "--layout",
            "column",
            "--file",
            html.to_str().unwrap(),
            "--no-open",
            "--json",
        ]);
        let read = pilot.call(&["page", "read", copy["pageId"].as_str().unwrap(), "--json"]);
        assert_eq!(read["source"], fs::read_to_string(&html).unwrap(), "{read}");
    }
}

/// A page of blocks keeps work like any other page (#6004): it gains and loses sub-pages and a
/// summary through the same actions, the blocks stay as they were, and a dashboard still refuses.
#[test]
fn a_page_of_blocks_gains_and_loses_sub_pages_and_a_summary_offline_and_serving() {
    for serving in [false, true] {
        let mut pilot = Pilot::new(None);
        if serving {
            pilot.start();
        }
        let make = |pilot: &Pilot, title: &str| {
            let created = pilot.call(&[
                "page",
                "create",
                "--title",
                title,
                "--structured",
                "--no-open",
                "--json",
            ]);
            created["pageId"].as_str().unwrap().to_owned()
        };
        let (parent, child) = (make(&pilot, "Parent"), make(&pilot, "Child"));
        pilot.call(&[
            "block",
            "insert",
            &parent,
            "--type",
            "paragraph",
            "--text",
            "Kept",
            "--json",
        ]);
        let blocks =
            |pilot: &Pilot| pilot.call(&["block", "ls", &parent, "--json"])["blocks"].clone();
        let before = blocks(&pilot);
        pilot.call(&["subpage", "attach", &parent, &child, "--json"]);
        pilot.call(&[
            "summary", "set", &parent, "--line1", "Start", "--line2", "Next", "--json",
        ]);
        let listed = pilot.call(&["subpage", "ls", &parent, "--json"]);
        assert_eq!(listed["children"].as_array().unwrap().len(), 1, "{listed}");
        assert_eq!(blocks(&pilot), before);
        // The page still takes block edits beside its work, and the work survives them.
        pilot.call(&[
            "block",
            "insert",
            &parent,
            "--type",
            "paragraph",
            "--text",
            "More",
            "--json",
        ]);
        let listed = pilot.call(&["subpage", "ls", &parent, "--json"]);
        assert_eq!(listed["children"].as_array().unwrap().len(), 1, "{listed}");
        pilot.call(&["subpage", "detach", &parent, &child, "--json"]);
        pilot.call(&["summary", "clear", &parent, "--json"]);
        let listed = pilot.call(&["subpage", "ls", &parent, "--json"]);
        assert!(
            listed["children"].as_array().unwrap().is_empty(),
            "{listed}"
        );
    }
}

/// A page of blocks holds attachments only through its list (#6190): an image or file that names
/// one the page does not hold is refused, an https source is not judged, and a detach names a
/// descriptor the page holds. Adding a descriptor needs the object channel, which the decoder and
/// vector tests (`a_page_of_blocks_attaches_and_detaches_with_its_blocks`) stand in for here.
#[test]
fn a_block_naming_an_attachment_the_page_does_not_hold_is_refused_offline_and_serving() {
    for serving in [false, true] {
        let mut pilot = Pilot::new(None);
        if serving {
            pilot.start();
        }
        let run = |args: &[&str]| {
            pilot
                .command()
                .env("TMT_AGENT", "1")
                .env("BROWSER", "/usr/bin/true")
                .args(args)
                .output()
                .unwrap()
        };
        let created: Value = serde_json::from_slice(
            &run(&[
                "page",
                "create",
                "--title",
                "Pictures",
                "--structured",
                "--no-open",
                "--json",
            ])
            .stdout,
        )
        .unwrap();
        let page = created["pageId"].as_str().unwrap();
        let attachment = "30000000-0000-4000-8000-00000000000a";
        let refused = |args: &[&str], expected: &str| {
            let output = run(args);
            assert!(!output.status.success(), "{args:?}: {output:?}");
            let value: Value = serde_json::from_slice(&output.stdout).unwrap();
            assert_eq!(value["error"]["code"], expected, "{args:?}: {value}");
        };
        // A well-formed reference to an attachment the page does not hold is an attachment
        // refusal; a malformed token (or any scheme the URL rule does not allow) never reaches
        // admission, because the block schema refuses it as an invalid prop first.
        for (src, code) in [
            (
                format!("colab-attachment:{attachment}"),
                "COLAB_BLOCK_ATTACHMENT",
            ),
            (
                "colab-attachment:0000000a".to_owned(),
                "COLAB_BLOCK_ATTACHMENT",
            ),
            ("colab-attachment:nope".to_owned(), "COLAB_INPUT_INVALID"),
            ("javascript:alert(1)".to_owned(), "COLAB_INPUT_INVALID"),
        ] {
            let props = serde_json::json!({"images": [{"src": src}]}).to_string();
            refused(
                &[
                    "block", "insert", page, "--type", "image", "--props", &props, "--json",
                ],
                code,
            );
        }
        let props = r#"{"images":[{"src":"https://example.com/a.png"}]}"#;
        let ok = run(&[
            "block", "insert", page, "--type", "image", "--props", props, "--json",
        ]);
        assert!(ok.status.success(), "{ok:?}");
        // Nothing the refused batches did is left on the page.
        let listed: Value =
            serde_json::from_slice(&run(&["block", "ls", page, "--json"]).stdout).unwrap();
        assert_eq!(listed["blocks"].as_array().unwrap().len(), 1, "{listed}");
        // A detach names an attachment the page holds; this one holds none, and a short or
        // malformed ID is an input error before anything is opened.
        refused(
            &["block", "detach", page, attachment, "--json"],
            "COLAB_INPUT_INVALID",
        );
        refused(
            &["block", "detach", page, "0000000a", "--json"],
            "COLAB_INPUT_INVALID",
        );
    }
}

#[test]
fn a_mockup_block_must_pass_the_page_check_offline_and_serving() {
    for serving in [false, true] {
        let mut pilot = Pilot::new(None);
        if serving {
            pilot.start();
        }
        let run = |args: &[&str]| {
            pilot
                .command()
                .env("TMT_AGENT", "1")
                .env("BROWSER", "/usr/bin/true")
                .args(args)
                .output()
                .unwrap()
        };
        let created = run(&[
            "page",
            "create",
            "--title",
            "Mock",
            "--structured",
            "--no-open",
            "--json",
        ]);
        let created: Value = serde_json::from_slice(&created.stdout).unwrap();
        let page = created["pageId"].as_str().unwrap();
        let ok = run(&[
            "block",
            "insert",
            page,
            "--type",
            "mockup",
            "--props",
            r#"{"markup":"<tmt-ui-card heading=\"A\"><p>Hi</p></tmt-ui-card>"}"#,
            "--json",
        ]);
        assert!(ok.status.success(), "{ok:?}");
        // The design-system checks run on the markup under the block's pin (#7244): a stage with
        // no height and a token the system does not have are refused like any other finding.
        for markup in [
            r#"<div data-tmt-ds-scope style=\"width:390px\"><tmt-ui-button>Save</tmt-ui-button></div>"#,
            r#"<div style=\"background:var(--tmt-ui-surface-raised,#fff)\">Hi</div>"#,
        ] {
            let props = format!(r#"{{"markup":"{markup}"}}"#);
            let refused = run(&[
                "block", "insert", page, "--type", "mockup", "--props", &props, "--json",
            ]);
            let value: Value = serde_json::from_slice(&refused.stdout).unwrap();
            assert_eq!(value["error"]["code"], "COLAB_BLOCK_MARKUP", "{value}");
        }
        // The tokens a page may read are the ones `design show` lists, as the refusal's fix says.
        let shown = run(&["design", "show", "tmt-gui", "--json"]);
        let shown: Value = serde_json::from_slice(&shown.stdout).unwrap();
        let tokens = shown["tokens"].as_array().unwrap();
        assert!(tokens.contains(&json!("--tmt-ui-surface-paper")), "{shown}");
        assert!(
            !tokens.contains(&json!("--tmt-ui-surface-raised")),
            "{shown}"
        );
        let bad = run(&[
            "block",
            "insert",
            page,
            "--type",
            "mockup",
            "--props",
            r#"{"markup":"<tmt-question data-id=\"nope\" data-kind=\"single\"></tmt-question>"}"#,
            "--json",
        ]);
        assert!(!bad.status.success(), "{bad:?}");
        let value: Value = serde_json::from_slice(&bad.stdout).unwrap();
        assert_eq!(value["error"]["code"], "COLAB_BLOCK_MARKUP", "{value}");
        let listed = run(&["block", "ls", page, "--json"]);
        let listed: Value = serde_json::from_slice(&listed.stdout).unwrap();
        assert_eq!(listed["blocks"].as_array().unwrap().len(), 1, "{listed}");
    }
}

#[test]
fn a_question_block_registers_with_its_publication_offline_and_serving() {
    for serving in [false, true] {
        let mut pilot = Pilot::new(None);
        if serving {
            pilot.start();
        }
        let run = |args: &[&str]| {
            let out = pilot
                .command()
                .env("TMT_AGENT", "1")
                .env("BROWSER", "/usr/bin/true")
                .args(args)
                .output()
                .unwrap();
            assert!(out.status.success(), "{args:?}: {out:?}");
            serde_json::from_slice::<Value>(&out.stdout).unwrap()
        };
        let created = run(&[
            "page",
            "create",
            "--title",
            "Ask",
            "--structured",
            "--no-open",
            "--json",
        ]);
        let page = created["pageId"].as_str().unwrap();
        assert!(
            run(&["question", "ls", page, "--json"])["questions"]
                .as_array()
                .unwrap()
                .is_empty()
        );
        // A refused write names what to fix and leaves the page as it was.
        let refused = |args: &[&str], names: &str| {
            let out = pilot.command().args(args).output().unwrap();
            assert!(!out.status.success(), "{args:?}: {out:?}");
            let refusal: Value = serde_json::from_slice(&out.stdout).unwrap();
            assert_eq!(refusal["error"]["code"], "COLAB_INPUT_INVALID");
            assert!(
                refusal["error"]["message"]
                    .as_str()
                    .unwrap()
                    .contains(names),
                "{refusal}"
            );
        };
        // A question is asked with a description (#7436), and its title is one line.
        let ask = |props: &'static str, title: &'static str| {
            [
                "block", "insert", page, "--type", "question", "--props", props, "--text", title,
                "--json",
            ]
        };
        refused(
            &ask(r#"{"kind":"single","choices":["Yes","No"]}"#, "Ship it?"),
            "props.description",
        );
        let long = "x".repeat(201);
        refused(
            &[
                "block",
                "insert",
                page,
                "--type",
                "question",
                "--props",
                r#"{"description":"Why."}"#,
                "--text",
                &long,
                "--json",
            ],
            "at most 200 characters",
        );
        assert!(
            run(&["question", "ls", page, "--json"])["questions"]
                .as_array()
                .unwrap()
                .is_empty()
        );
        let question = run(&ask(
            r#"{"kind":"single","choices":["Yes","No"],"description":"CI is green. Waiting moves it to Monday."}"#,
            "Ship it?",
        ));
        assert!(question.get("questionsWithoutDescription").is_none());
        let id = question["blockIds"][0].as_str().unwrap();
        let registry = run(&["question", "ls", page, "--json"]);
        let entries = registry["questions"].as_array().unwrap();
        assert_eq!(entries.len(), 1, "{registry}");
        assert_eq!(entries[0]["id"], id);
        assert_eq!(entries[0]["state"], "open");
        assert_eq!(entries[0]["title"], "Ship it?");
        assert!(entries[0].get("description").is_none(), "{registry}");
        refused(
            &["block", "props", page, id, "--set", "group=one", "--json"],
            "group prop",
        );
        refused(
            &[
                "block",
                "props",
                page,
                id,
                "--unset",
                "description",
                "--json",
            ],
            "cannot be removed",
        );
        // A question from before descriptions keeps working; a write to it and `question ls` say
        // what it lacks until it has one.
        let old = run(&["block", "insert", page, "--type", "question", "--json"]);
        let old = old["blockIds"][0].as_str().unwrap();
        let retitle = pilot.root.join("old-question.json");
        fs::write(
            &retitle,
            json!([{"op":"text","id":old,"set":"Old question?","base":""}]).to_string(),
        )
        .unwrap();
        let titled = run(&[
            "block",
            "batch",
            page,
            "--file",
            retitle.to_str().unwrap(),
            "--json",
        ]);
        assert_eq!(titled["questionsWithoutDescription"], json!([old]));
        assert!(
            titled["hints"]
                .as_array()
                .unwrap()
                .iter()
                .any(|hint| hint["code"] == "block-question-description-missing"),
            "{titled}"
        );
        let lacking = |page: &str| {
            run(&["question", "ls", page, "--json"])["questions"]
                .as_array()
                .unwrap()
                .iter()
                .filter(|entry| entry["description"] == "missing")
                .map(|entry| entry["id"].as_str().unwrap().to_owned())
                .collect::<Vec<_>>()
        };
        assert_eq!(lacking(page), [old]);
        let described = run(&[
            "block",
            "props",
            page,
            old,
            "--set",
            "description=Why this matters.",
            "--json",
        ]);
        assert!(described.get("questionsWithoutDescription").is_none());
        assert!(lacking(page).is_empty());
        run(&["block", "delete", page, old, "--json"]);
        // Editing and deleting a block leave its entry.
        run(&[
            "block",
            "text",
            page,
            id,
            "--find",
            "Ship",
            "--replace",
            "Release",
            "--json",
        ]);
        assert_eq!(
            run(&["question", "ls", page, "--json"])["questions"][0]["title"],
            "Release it?"
        );
        run(&["block", "delete", page, id, "--json"]);
        let after = run(&["question", "ls", page, "--json"]);
        assert_eq!(after["questions"].as_array().unwrap().len(), 2, "{after}");
    }
}

#[test]
fn question_capacity_counts_live_blocks_instead_of_lifetime_registrations() {
    let mut pilot = Pilot::new(None);
    let created = pilot.call(&[
        "page",
        "create",
        "--structured",
        "--no-open",
        "--title",
        "Question capacity",
        "--json",
    ]);
    let page = created["pageId"].as_str().unwrap();
    let path = pilot.root.join("question-batch.json");
    let args = [
        "block",
        "batch",
        page,
        "--file",
        path.to_str().unwrap(),
        "--json",
    ];
    let batch = |pilot: &Pilot, ops: Vec<Value>| {
        fs::write(&path, serde_json::to_vec(&ops).unwrap()).unwrap();
        pilot.call(&args)
    };
    let id = |n: u32| format!("30000000-0000-4000-8000-{n:012}");
    let question = |n, parent: &str| json!({"op":"insert","id":id(n),"type":"question","parent":parent,"text":"Ready?","props":{"description":"Why."}});
    let section = id(100);
    let mut first = vec![json!({"op":"insert","id":section,"type":"card",
                                "props":{"variant":"section"}})];
    first.extend((1..=24).map(|n| question(n, &section)));
    batch(&pilot, first);
    batch(&pilot, (25..=50).map(|n| question(n, "root")).collect());

    let mut deletes = vec![json!({"op":"delete","id":section})];
    deletes.extend((25..=44).map(|n| json!({"op":"delete","id":id(n)})));
    batch(&pilot, deletes);
    let live_ids = |pilot: &Pilot| {
        let listed = pilot.call(&["block", "ls", page, "--json"]);
        let mut ids: Vec<_> = listed["blocks"]
            .as_array()
            .unwrap()
            .iter()
            .filter(|block| block["type"] == "question")
            .map(|block| block["id"].as_str().unwrap().to_owned())
            .collect();
        ids.sort();
        ids
    };
    assert_eq!(live_ids(&pilot), (45..=50).map(id).collect::<Vec<_>>());

    batch(&pilot, (51..=75).map(|n| question(n, "root")).collect());
    batch(&pilot, (76..=94).map(|n| question(n, "root")).collect());
    let full = (45..=94).map(id).collect::<Vec<_>>();
    assert_eq!(live_ids(&pilot), full);

    pilot.start();
    fs::write(&path, serde_json::to_vec(&[question(95, "root")]).unwrap()).unwrap();
    let refused = pilot.command().args(args).output().unwrap();
    assert!(!refused.status.success(), "{refused:?}");
    assert_eq!(
        serde_json::from_slice::<Value>(&refused.stdout).unwrap(),
        json!({"error": {
            "code": "COLAB_CAPACITY",
            "message": "This page allows at most 50 live question blocks. It currently has 50, and this write would leave 51. Nothing was written."
        }})
    );
    assert_eq!(live_ids(&pilot), full);

    batch(
        &pilot,
        vec![json!({"op":"delete","id":id(45)}), question(95, "root")],
    );
    assert_eq!(live_ids(&pilot), (46..=95).map(id).collect::<Vec<_>>());
    pilot.stop();
}

#[test]
fn diagram_text_admission_reports_findings_and_keeps_the_whole_batch_atomic() {
    for serving in [false, true] {
        let mut pilot = Pilot::new(None);
        if serving {
            pilot.start();
        }
        let run = |args: &[&str], success| {
            let out = pilot
                .command()
                .env("TMT_AGENT", "1")
                .args(args)
                .output()
                .unwrap();
            assert_eq!(out.status.success(), success, "{args:?}: {out:?}");
            serde_json::from_slice::<Value>(&out.stdout).unwrap()
        };
        let created = run(
            &["page", "create", "--title", "Plan", "--no-open", "--json"],
            true,
        );
        let page = created["pageId"].as_str().unwrap();
        let good = "flowchart LR\n  A --> B";
        let inserted = run(
            &[
                "block", "insert", page, "--type", "diagram", "--text", good, "--json",
            ],
            true,
        );
        let id = inserted["blockIds"][0].as_str().unwrap();

        let assert_refusal = |args: &[&str], operation, line, reason| {
            let refused = run(args, false);
            assert_eq!(refused["error"]["code"], "COLAB_INPUT_INVALID", "{refused}");
            let rows = refused["findings"]
                .as_array()
                .unwrap_or_else(|| panic!("{args:?}: {refused}"));
            assert_eq!(rows.len(), 1, "{refused}");
            assert_eq!(rows[0]["operation"], operation, "{refused}");
            assert_eq!(rows[0]["line"], line, "{refused}");
            assert_eq!(rows[0]["code"], reason, "{refused}");
        };

        assert_refusal(
            &["block", "insert", page, "--type", "diagram", "--json"],
            1,
            1,
            "diagram-empty",
        );
        assert_refusal(
            &[
                "block",
                "text",
                page,
                id,
                "--find",
                "flowchart LR",
                "--replace",
                "%% comment\npie",
                "--json",
            ],
            1,
            2,
            "diagram-kind",
        );

        let (base, replacement, ops) = (
            pilot.root.join("diagram-base.txt"),
            pilot.root.join("diagram-next.txt"),
            pilot.root.join("diagram-ops.json"),
        );
        fs::write(&base, good).unwrap();
        fs::write(&replacement, "").unwrap();
        assert_refusal(
            &[
                "block",
                "text",
                page,
                id,
                "--base-file",
                base.to_str().unwrap(),
                "--file",
                replacement.to_str().unwrap(),
                "--json",
            ],
            1,
            1,
            "diagram-empty",
        );

        fs::write(
            &ops,
            json!([
                {"op": "insert", "id": "10000000-0000-4000-8000-000000000001", "type": "paragraph", "text": "Must not be written"},
                {"op": "text", "id": id, "base": good, "set": "%% comment\n%%{init}\nflowchart LR"}
            ])
            .to_string(),
        )
        .unwrap();
        assert_refusal(
            &[
                "block",
                "batch",
                page,
                "--file",
                ops.to_str().unwrap(),
                "--json",
            ],
            2,
            2,
            "diagram-directive",
        );

        let all = run(&["block", "ls", page, "--json"], true);
        assert_eq!(all["blocks"].as_array().unwrap().len(), 1, "{all}");
        let saved = run(&["block", "get", page, id, "--json"], true);
        assert_eq!(saved["block"]["base"], good);
    }
}

#[test]
fn block_cli_builds_and_edits_a_structured_page_offline_and_serving() {
    fn output(pilot: &Pilot, args: &[&str]) -> std::process::Output {
        pilot
            .command()
            .env("TMT_AGENT", "1")
            .env("BROWSER", "/usr/bin/true")
            .args(args)
            .output()
            .unwrap()
    }
    fn call(pilot: &Pilot, args: &[&str]) -> Value {
        let out = output(pilot, args);
        assert!(out.status.success(), "{args:?}: {out:?}");
        assert!(out.stderr.is_empty(), "{args:?}: {out:?}");
        serde_json::from_slice(&out.stdout).unwrap()
    }
    fn code(pilot: &Pilot, args: &[&str]) -> String {
        let out = output(pilot, args);
        assert!(!out.status.success(), "{args:?}: {out:?}");
        serde_json::from_slice::<Value>(&out.stdout).unwrap()["error"]["code"]
            .as_str()
            .unwrap()
            .to_owned()
    }
    for serving in [false, true] {
        let mut pilot = Pilot::new(None);
        if serving {
            pilot.start();
        }
        let created = call(
            &pilot,
            &["page", "create", "--title", "Plan", "--no-open", "--json"],
        );
        let page = created["pageId"].as_str().unwrap();
        let blocks = |all: bool| {
            let mut args = vec!["block", "ls", page, "--json"];
            if all {
                args.push("--all");
            }
            call(&pilot, &args)["blocks"].as_array().unwrap().clone()
        };
        assert!(blocks(false).is_empty());

        // Build: a heading, a paragraph, a card holding a todo, a table with a row.
        let heading = call(
            &pilot,
            &[
                "block", "insert", page, "--type", "heading", "--text", "Roadmap", "--json",
            ],
        );
        let heading_id = heading["blockIds"][0].as_str().unwrap().to_owned();
        let paragraph = call(
            &pilot,
            &[
                "block",
                "insert",
                page,
                "--type",
                "paragraph",
                "--text",
                "The quick brown fox jumps",
                "--json",
            ],
        );
        let paragraph_id = paragraph["blockIds"][0].as_str().unwrap().to_owned();
        let card = call(
            &pilot,
            &[
                "block",
                "insert",
                page,
                "--type",
                "card",
                "--props",
                r#"{"title":"Next"}"#,
                "--json",
            ],
        )["blockIds"][0]
            .as_str()
            .unwrap()
            .to_owned();
        let todo = call(
            &pilot,
            &[
                "block", "insert", page, "--type", "todo", "--parent", &card, "--text", "ship",
                "--json",
            ],
        )["blockIds"][0]
            .as_str()
            .unwrap()
            .to_owned();
        let table = call(
            &pilot,
            &[
                "block",
                "insert",
                page,
                "--type",
                "table",
                "--props",
                r#"{"columns":[{"id":"a","name":"Item"}]}"#,
                "--json",
            ],
        )["blockIds"][0]
            .as_str()
            .unwrap()
            .to_owned();
        let row = call(
            &pilot,
            &[
                "block", "table", page, &table, "add-row", "--cell", "a=alpha", "--json",
            ],
        )["blockIds"][0]
            .as_str()
            .unwrap()
            .to_owned();
        let reference = format!("colab://block/{page}/{heading_id}");
        let linked = output(&pilot, &["block", "link", &page[..8], &heading_id]);
        assert!(linked.status.success(), "{linked:?}");
        assert_eq!(
            String::from_utf8(linked.stdout).unwrap(),
            format!("{reference}\n")
        );
        assert_eq!(
            call(&pilot, &["block", "link", page, &heading_id, "--json"]),
            json!({"pageId": page, "blockId": heading_id, "reference": reference})
        );
        assert_eq!(
            code(&pilot, &["block", "link", page, &row, "--json"]),
            "COLAB_BLOCK_NOT_FOUND"
        );
        assert_eq!(
            code(&pilot, &["block", "link", page, "missing", "--json"]),
            "COLAB_BLOCK_NOT_FOUND"
        );
        let tree = blocks(false);
        let order: Vec<(&str, u64)> = tree
            .iter()
            .map(|b| (b["id"].as_str().unwrap(), b["depth"].as_u64().unwrap()))
            .collect();
        assert_eq!(
            order,
            [
                (heading_id.as_str(), 0),
                (paragraph_id.as_str(), 0),
                (card.as_str(), 0),
                (todo.as_str(), 1),
                (table.as_str(), 0),
                (row.as_str(), 1),
            ]
        );

        // Edits: props, a find/replace, a mark, a move, and the refusals of the closed rules.
        call(
            &pilot,
            &[
                "block",
                "props",
                page,
                &todo,
                "--set",
                "checked=true",
                "--json",
            ],
        );
        call(
            &pilot,
            &[
                "block",
                "text",
                page,
                &paragraph_id,
                "--find",
                "brown",
                "--replace",
                "red",
                "--json",
            ],
        );
        call(
            &pilot,
            &[
                "block",
                "text",
                page,
                &paragraph_id,
                "--mark",
                "bold",
                "--from",
                "0",
                "--to",
                "3",
                "--json",
            ],
        );
        call(
            &pilot,
            &["block", "move", page, &paragraph_id, "--first", "--json"],
        );
        assert_eq!(blocks(false)[0]["id"], paragraph_id.as_str());
        assert_eq!(
            code(
                &pilot,
                &[
                    "block",
                    "text",
                    page,
                    &paragraph_id,
                    "--find",
                    "zebra",
                    "--replace",
                    "x",
                    "--json"
                ]
            ),
            "COLAB_BLOCK_TEXT_NOT_FOUND"
        );
        assert_eq!(
            code(
                &pilot,
                &[
                    "block",
                    "text",
                    page,
                    &paragraph_id,
                    "--find",
                    "e",
                    "--replace",
                    "E",
                    "--json"
                ]
            ),
            "COLAB_BLOCK_TEXT_AMBIGUOUS"
        );
        assert_eq!(
            code(
                &pilot,
                &[
                    "block",
                    "move",
                    page,
                    &heading_id,
                    "--parent",
                    &card,
                    "--after",
                    &heading_id,
                    "--json"
                ]
            ),
            "COLAB_BLOCK_BAD_AFTER"
        );
        assert_eq!(
            code(
                &pilot,
                &[
                    "block",
                    "props",
                    page,
                    "10000000-0000-4000-8000-0000000000ff",
                    "--set",
                    "tone=muted",
                    "--json"
                ]
            ),
            "COLAB_BLOCK_NOT_FOUND"
        );
        assert_eq!(
            code(
                &pilot,
                &["block", "props", page, &todo, "--set", "nope=1", "--json"]
            ),
            "COLAB_INPUT_INVALID"
        );

        // A whole-text replacement carries the base `block get` returned and keeps what others
        // changed meanwhile: here a concurrent edit of another word.
        let got = call(&pilot, &["block", "get", page, &paragraph_id, "--json"]);
        let base = got["block"]["base"].as_str().unwrap().to_owned();
        assert_eq!(base, "The quick red fox jumps");
        call(
            &pilot,
            &[
                "block",
                "text",
                page,
                &paragraph_id,
                "--find",
                "quick",
                "--replace",
                "slow",
                "--json",
            ],
        );
        let (base_file, new_file) = (pilot.root.join("base.txt"), pilot.root.join("new.txt"));
        fs::write(&base_file, &base).unwrap();
        fs::write(&new_file, "The quick red fox leaps").unwrap();
        let merged = call(
            &pilot,
            &[
                "block",
                "text",
                page,
                &paragraph_id,
                "--file",
                new_file.to_str().unwrap(),
                "--base-file",
                base_file.to_str().unwrap(),
                "--json",
            ],
        );
        assert_eq!(merged["droppedHunks"], json!([]));
        let after = call(&pilot, &["block", "get", page, &paragraph_id, "--json"]);
        assert_eq!(after["block"]["base"], "The slow red fox leaps");
        // An overlapping change is dropped, reported, and the page's own text stays.
        fs::write(&base_file, "The slow red fox leaps").unwrap();
        fs::write(&new_file, "The SLOW red fox leaps").unwrap();
        call(
            &pilot,
            &[
                "block",
                "text",
                page,
                &paragraph_id,
                "--find",
                "slow",
                "--replace",
                "swift",
                "--json",
            ],
        );
        let overlap = call(
            &pilot,
            &[
                "block",
                "text",
                page,
                &paragraph_id,
                "--file",
                new_file.to_str().unwrap(),
                "--base-file",
                base_file.to_str().unwrap(),
                "--json",
            ],
        );
        assert_eq!(overlap["droppedHunks"].as_array().unwrap().len(), 1);
        assert_eq!(
            call(&pilot, &["block", "get", page, &paragraph_id, "--json"])["block"]["base"],
            "The swift red fox leaps"
        );

        // Delete and restore keep the block's place; a batch is all or nothing.
        call(&pilot, &["block", "delete", page, &heading_id, "--json"]);
        assert!(!blocks(false).iter().any(|b| b["id"] == heading_id.as_str()));
        assert!(blocks(true).iter().any(|b| b["id"] == heading_id.as_str()));
        assert_eq!(
            code(&pilot, &["block", "link", page, &heading_id, "--json"]),
            "COLAB_BLOCK_NOT_FOUND"
        );
        call(&pilot, &["block", "restore", page, &heading_id, "--json"]);
        assert_eq!(
            call(&pilot, &["block", "link", page, &heading_id, "--json"])["reference"],
            reference
        );
        let ops = pilot.root.join("ops.json");
        let extra = "10000000-0000-4000-8000-0000000000aa";
        fs::write(
            &ops,
            json!([
                {"op": "insert", "id": extra, "type": "callout", "text": "Heads up", "props": {"tone": "waiting"}},
                {"op": "props", "id": extra, "set": {"tone": "not-a-tone"}},
            ])
            .to_string(),
        )
        .unwrap();
        let before = blocks(true).len();
        assert_eq!(
            code(
                &pilot,
                &[
                    "block",
                    "batch",
                    page,
                    "--file",
                    ops.to_str().unwrap(),
                    "--json"
                ]
            ),
            "COLAB_INPUT_INVALID"
        );
        assert_eq!(blocks(true).len(), before);

        // A structured page has no HTML source to write or patch; an HTML page has no blocks.
        // A newly created blocks page has no retained legacy source, even though its HTML root is empty.
        assert_eq!(
            code(&pilot, &["page", "read", page, "--legacy", "--json"]),
            "COLAB_INPUT_INVALID"
        );
        assert_eq!(
            code(
                &pilot,
                &[
                    "page",
                    "create",
                    "--title",
                    "Needs html",
                    "--layout",
                    "column",
                    "--json"
                ],
            ),
            "COLAB_INPUT_INVALID"
        );
        assert_eq!(
            code(
                &pilot,
                &[
                    "page",
                    "patch",
                    page,
                    "--find",
                    "a",
                    "--replace",
                    "b",
                    "--json"
                ]
            ),
            "COLAB_STRUCTURED_PAGE"
        );
        let html = call(
            &pilot,
            &[
                "page",
                "create",
                "--html",
                "--reason",
                "Exercise the HTML source path",
                "--title",
                "Html",
                "--layout",
                "column",
                "--no-open",
                "--json",
            ],
        )["pageId"]
            .as_str()
            .unwrap()
            .to_owned();
        assert_eq!(
            code(&pilot, &["block", "ls", &html, "--json"]),
            "COLAB_NOT_STRUCTURED"
        );
        assert_eq!(
            code(&pilot, &["block", "link", &html, &heading_id, "--json"]),
            "COLAB_NOT_STRUCTURED"
        );
    }
}

#[test]
fn conversion_keeps_legacy_and_revert_requires_confirmation_for_blocks() {
    let pilot = Pilot::new(None);
    let source = "<p>café 🐈</p>\r\n";
    let file = pilot.root.join("source.html");
    fs::write(&file, source).unwrap();
    let run = |args: &[&str]| {
        pilot
            .command()
            .env("TMT_AGENT", "1")
            .env("BROWSER", "/usr/bin/true")
            .args(args)
            .output()
            .unwrap()
    };
    let call = |args: &[&str]| {
        let out = run(args);
        assert!(out.status.success(), "{args:?}: {out:?}");
        serde_json::from_slice::<Value>(&out.stdout).unwrap()
    };
    let created = call(&[
        "page",
        "create",
        "--html",
        "--title",
        "Legacy",
        "--layout",
        "canvas",
        "--reason",
        "A custom frame",
        "--file",
        file.to_str().unwrap(),
        "--no-open",
        "--json",
    ]);
    let page = created["pageId"].as_str().unwrap();
    assert!(
        !run(&["page", "read", page, "--legacy", "--json"])
            .status
            .success()
    );
    let refused = run(&["page", "convert", page, "--json"]);
    assert!(!refused.status.success());
    call(&["page", "convert", page, "--yes", "--json"]);
    assert_eq!(
        call(&["page", "read", page, "--legacy", "--json"])["source"],
        source
    );
    let repeated = run(&["page", "convert", page, "--yes", "--json"]);
    assert!(!repeated.status.success());
    assert_eq!(
        call(&["page", "read", page, "--legacy", "--json"])["source"],
        source
    );
    let destination = pilot.root.join("legacy-export");
    fs::create_dir(&destination).unwrap();
    let exported = call(&[
        "export",
        page,
        "--dir",
        destination.to_str().unwrap(),
        "--json",
    ]);
    let directory = PathBuf::from(exported["directory"].as_str().unwrap());
    assert_eq!(
        fs::read(directory.join("legacy.html")).unwrap(),
        source.as_bytes()
    );
    assert!(
        !fs::read_to_string(directory.join("page.html"))
            .unwrap()
            .contains("café")
    );
    call(&[
        "block",
        "insert",
        page,
        "--type",
        "paragraph",
        "--text",
        "New",
        "--json",
    ]);
    let refused = run(&["page", "convert", page, "--revert", "--json"]);
    assert!(!refused.status.success());
    assert!(String::from_utf8_lossy(&refused.stdout).contains("removes the 1 block"));
    let seen = call(&["block", "ls", page, "--json"]);
    let seen_revision = seen["revision"].as_str().unwrap();
    call(&[
        "block",
        "insert",
        page,
        "--type",
        "paragraph",
        "--text",
        "Later",
        "--json",
    ]);
    let stale_revert = run(&[
        "page",
        "convert",
        page,
        "--revert",
        "--yes",
        "--expected-revision",
        seen_revision,
        "--json",
    ]);
    assert!(!stale_revert.status.success());
    assert_eq!(
        call(&["block", "ls", page, "--json"])["blocks"]
            .as_array()
            .unwrap()
            .len(),
        2
    );
    // A new epoch must retain the original layout before reverting.
    call(&["page", "compact", page, "--json"]);
    call(&["page", "convert", page, "--revert", "--yes", "--json"]);
    assert_eq!(call(&["page", "read", page, "--json"])["source"], source);
    let restored = call(&["show", page, "--json"]);
    assert_eq!(restored["page"]["layout"], "canvas");
    assert_eq!(restored["page"]["layoutReason"], "A custom frame");

    fs::write(&file, "").unwrap();
    let empty = call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Empty",
        "--layout",
        "column",
        "--file",
        file.to_str().unwrap(),
        "--no-open",
        "--json",
    ]);
    let empty_page = empty["pageId"].as_str().unwrap();
    call(&["page", "convert", empty_page, "--yes", "--json"]);
    assert_eq!(
        call(&["page", "read", empty_page, "--legacy", "--json"])["source"],
        ""
    );
    call(&["page", "convert", empty_page, "--revert", "--json"]);

    fs::write(&file, source).unwrap();
    let stale = call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Stale",
        "--layout",
        "column",
        "--file",
        file.to_str().unwrap(),
        "--no-open",
        "--json",
    ]);
    let stale_page = stale["pageId"].as_str().unwrap();
    let before = call(&["page", "read", stale_page, "--json"]);
    let revision = before["revision"].as_str().unwrap();
    call(&[
        "page",
        "patch",
        stale_page,
        "--find",
        "café",
        "--replace",
        "Café",
        "--json",
    ]);
    let refused = run(&[
        "page",
        "convert",
        stale_page,
        "--yes",
        "--expected-revision",
        revision,
        "--json",
    ]);
    assert!(!refused.status.success());
    assert_eq!(
        call(&["page", "read", stale_page, "--json"])["source"],
        source.replace("café", "Café")
    );
}

fn diagnostic_page(pilot: &Pilot) -> String {
    pilot.call(&[
        "page",
        "create",
        "--title",
        "Diagnostics",
        "--no-open",
        "--json",
    ])["pageId"]
        .as_str()
        .unwrap()
        .to_owned()
}
#[test]
fn diagnostic_unknown_thread_points_to_its_page_threads() {
    let pilot = Pilot::new(None);
    let page = diagnostic_page(&pilot);
    let id = "20000000-0000-4000-8000-000000000001";
    for action in ["resolve", "reopen"] {
        let result = failure(
            &pilot,
            &["threads", action, &page, id, "--json"],
            "COLAB_INPUT_INVALID",
        );
        let text = result["error"]["message"].as_str().unwrap();
        assert!(
            text.contains(id) && text.contains(&format!("tmt colab threads {page} --json")),
            "{text}"
        );
    }
}
#[test]
fn diagnostic_unknown_attachment_names_page_and_listing() {
    let pilot = Pilot::new(None);
    let page = diagnostic_page(&pilot);
    let result = failure(
        &pilot,
        &["attachment", "read", &page, "deadbeef", "--json"],
        "COLAB_STATE_MISSING",
    );
    let text = result["error"]["message"].as_str().unwrap();
    assert!(
        text.contains("deadbeef")
            && text.contains(&format!("tmt colab threads {page} --json"))
            && text.contains("export manifest"),
        "{text}"
    );
}
#[test]
fn diagnostic_export_names_missing_directory() {
    let pilot = Pilot::new(None);
    let page = diagnostic_page(&pilot);
    let dir = pilot.root.join("absent-directory");
    let result = failure(
        &pilot,
        &["export", &page, "--dir", dir.to_str().unwrap(), "--json"],
        "COLAB_UNAVAILABLE",
    );
    assert_eq!(
        result["error"]["message"],
        format!("Output directory {} must already exist.", dir.display())
    );
}
#[test]
fn diagnostic_block_page_read_names_block_ls() {
    let pilot = Pilot::new(None);
    let page = diagnostic_page(&pilot);
    let result = failure(
        &pilot,
        &["page", "read", &page, "--json"],
        "COLAB_STRUCTURED_PAGE",
    );
    assert!(
        result["error"]["message"]
            .as_str()
            .unwrap()
            .starts_with("Read this page with `tmt colab block ls")
    );
}
#[test]
fn diagnostic_split_question_groups_explain_each_rule() {
    let pilot = Pilot::new(None);
    let group = "20000000-0000-4000-8000-000000000001";
    let question = |i: usize, group: &str| {
        format!(
            r#"<tmt-question data-id="10000000-0000-4000-8000-{i:012}" data-group="{group}" data-kind="short"><p data-question>Ready?</p></tmt-question>"#
        )
    };
    let mut html = format!(
        r#"<tmt-questions data-id="{group}"><p data-title>Decisions</p>{}</tmt-questions>{}"#,
        question(1, group),
        question(2, "invalid")
    );
    for i in 3..3 + tmt_colab::limits::GROUP_QUESTIONS + 1 {
        html.push_str(&question(i, "30000000-0000-4000-8000-000000000001"));
    }
    let file = pilot.root.join("groups.html");
    fs::write(&file, html).unwrap();
    let report = failure(
        &pilot,
        &["page", "check", file.to_str().unwrap(), "--json"],
        "COLAB_PAGE_CHECK",
    );
    for (code, rule) in [
        ("question-group-conflict", "Remove data-group"),
        ("question-group-id-invalid", "lowercase UUID"),
        ("question-group-limit", "split the rest"),
    ] {
        assert!(
            report["findings"]
                .as_array()
                .unwrap()
                .iter()
                .any(|f| f["code"] == code && f["message"].as_str().unwrap().contains(rule)),
            "{report}"
        );
    }
}

#[test]
fn lifecycle_block_template_names_supported_page_type() {
    let pilot = Pilot::new(None);
    let page = diagnostic_page(&pilot);
    let result = failure(
        &pilot,
        &["template", "save", &page, "--name", "release", "--json"],
        "COLAB_TEMPLATE_UNSUPPORTED",
    );
    assert_eq!(
        result["error"]["message"],
        "A block page cannot be saved as a template. Save an HTML page instead."
    );
}
#[test]
fn lifecycle_summary_refusal_names_the_overlong_field() {
    let pilot = Pilot::new(None);
    let page = diagnostic_page(&pilot);
    for (first, second, field, limit) in [
        ("界".repeat(25), "ok".into(), "line1", 24),
        ("ok".into(), "界".repeat(61), "line2", 60),
    ] {
        let result = failure(
            &pilot,
            &[
                "summary", "set", &page, "--line1", &first, "--line2", &second, "--json",
            ],
            "COLAB_INPUT_INVALID",
        );
        assert!(
            result["error"]["message"]
                .as_str()
                .unwrap()
                .contains(&format!("--{field} allows at most {limit} characters"))
        );
    }
    pilot.call(&[
        "summary",
        "set",
        &page,
        "--line1",
        &"界".repeat(24),
        "--line2",
        &"界".repeat(60),
        "--json",
    ]);
}
#[test]
fn lifecycle_parent_option_points_to_subpage_create() {
    let pilot = Pilot::new(None);
    let result = failure(
        &pilot,
        &[
            "page", "create", "--title", "Child", "--parent", CHECK_ID, "--json",
        ],
        "COLAB_INPUT_INVALID",
    );
    let message = result["error"]["message"].as_str().unwrap();
    assert!(message.contains("subpage create PARENT --title TITLE") && !message.contains("--open"));
}
#[test]
fn a_team_moves_to_another_page_once_its_holder_is_archived() {
    // #7508: an archived page is frozen and the team tree leaves it out, so it holds no team.
    let pilot = Pilot::new(None);
    let create = |title: &str| {
        pilot.call(&["page", "create", "--title", title, "--no-open", "--json"])["pageId"]
            .as_str()
            .unwrap()
            .to_owned()
    };
    let (old, new, other) = (
        create("Go rewrite"),
        create("Go tracker"),
        create("Go notes"),
    );
    let team_of = |page: &str| pilot.call(&["show", page, "--json"])["page"]["team"].clone();
    pilot.call(&["page", "set", &old, "--team", "tmt-go", "--json"]);
    let taken = failure(
        &pilot,
        &["page", "set", &new, "--team", "tmt-go", "--json"],
        "COLAB_TEAM_TAKEN",
    );
    assert_eq!(taken["error"]["reason"], "team-taken", "{taken}");
    assert!(
        taken["error"]["message"]
            .as_str()
            .unwrap()
            .contains(&old[..8]),
        "{taken}"
    );
    pilot.call(&["archive", &old, "--json"]);
    pilot.call(&["page", "set", &new, "--team", "tmt-go", "--json"]);
    assert_eq!(team_of(&new), "tmt-go");
    // Archiving froze the old page as it was; it keeps the name but no longer holds it.
    assert_eq!(team_of(&old), "tmt-go");
    // Unarchiving never refuses: both keep the team, as two writers racing could leave it.
    assert_eq!(pilot.call(&["unarchive", &old, "--json"])["changed"], true);
    assert_eq!(team_of(&old), "tmt-go");
    // A page that does not hold it still cannot take a team a live page holds.
    failure(
        &pilot,
        &["page", "set", &other, "--team", "tmt-go", "--json"],
        "COLAB_TEAM_TAKEN",
    );
}

/// A core stand-in for agent-page sync (#7522): `user.person` and `rooms.roster` from files in
/// the fixture root (a missing `roster-ROOM` file is an unknown room); everything else is the
/// fixture at `base`, written to `at`. Shell builtins and `/bin` only: the fixture PATH has no
/// `/usr/bin`.
fn agents_core(pilot: &Pilot, at: &str, base: &str) -> PathBuf {
    let path = pilot.root.join(at);
    let script = format!(
        r#"#!/bin/sh
if [ "$1" = api ]; then
input=$(cat)
case "$input" in
*'"user.person"'*) cat {root}/person; exit 0 ;;
*'"rooms.roster"'*)
for roster in {root}/roster-*; do
case "$input" in *"\"room\":\"${{roster##*/roster-}}\""*) cat "$roster"; exit 0 ;; esac
done
printf '%s\n' '{{"error":{{"code":"ROOM_NOT_FOUND","message":"Active room was not found."}}}}'
exit 1 ;;
esac
printf '%s' "$input" | {core} api
exit $?
fi
exec {core} "$@"
"#,
        root = quote(pilot.root.to_str().unwrap()),
        core = quote(pilot.root.join(base).to_str().unwrap()),
    );
    tmt_test_support::write_executable(&path, script.as_bytes(), 0o700).unwrap();
    path
}

#[test]
fn agents_sync_makes_each_saved_agent_one_page_under_its_team_and_keeps_its_name() {
    const BUILDER: &str = "50000000-0000-4000-8000-0000000000a1";
    const SCRATCH: &str = "50000000-0000-4000-8000-0000000000a2";
    const PERSON: &str = "50000000-0000-4000-8000-0000000000a3";
    const LOOSE: &str = "50000000-0000-4000-8000-0000000000a4";
    let pilot = Pilot::new(None);
    let create = |title: &str| {
        pilot.call(&["page", "create", "--title", title, "--no-open", "--json"])["pageId"]
            .as_str()
            .unwrap()
            .to_owned()
    };
    let work = create("GUI work");
    pilot.call(&["page", "set", &work, "--team", "tmt-gui", "--json"]);
    let listing = |builder: &str| {
        json!({"identities": [
            {"id": BUILDER, "name": builder, "lifetime": "saved", "presence": "active"},
            {"id": SCRATCH, "name": "scratch", "lifetime": "temporary"},
            {"id": PERSON, "name": "ben", "lifetime": "saved"},
            {"id": LOOSE, "name": "loose", "lifetime": "saved"},
        ]})
        .to_string()
    };
    fs::write(pilot.root.join("presence"), listing("builder")).unwrap();
    fs::write(
        pilot.root.join("person"),
        json!({"person": {"identityId": PERSON, "name": "ben"}}).to_string(),
    )
    .unwrap();
    fs::write(
        pilot.root.join("roster-squad-tmt-gui"),
        json!({"room": {"name": "squad-tmt-gui"}, "members": [{"id": BUILDER, "name": "builder"}]})
            .to_string(),
    )
    .unwrap();
    let core = agents_core(&pilot, "core-agents", "core");
    let sync = || {
        let output = pilot
            .command()
            .env("TMT_EXECUTABLE", &core)
            .args(["agents", "sync", "--json"])
            .output()
            .unwrap();
        let reply = serde_json::from_slice::<Value>(&output.stdout)
            .unwrap_or_else(|_| panic!("{output:?}"));
        (output.status.success(), reply)
    };
    let shown = |page: &str| pilot.call(&["show", page, "--json"])["page"].clone();

    // A saved agent gets one page, under the Work page of its one team; the temporary identity
    // and the person get none, and an agent in no squad room starts at the top.
    let (ok, first) = sync();
    assert!(ok, "{first}");
    let created = first["created"].as_array().unwrap();
    assert_eq!(created.len(), 2, "{first}");
    assert_eq!(
        (
            created[0]["name"].clone(),
            created[0]["parentPageId"].clone()
        ),
        (json!("builder"), json!(work))
    );
    assert_eq!(
        (
            created[1]["name"].clone(),
            created[1]["parentPageId"].clone()
        ),
        (json!("loose"), Value::Null)
    );
    let own = created[0]["pageId"].as_str().unwrap().to_owned();
    let page = shown(&own);
    assert_eq!(page["title"], "builder", "{page}");
    assert_eq!(
        page["agent"],
        json!({"id": BUILDER, "name": "builder"}),
        "{page}"
    );
    assert_eq!(
        page["owner"],
        json!({"id": BUILDER, "name": "builder"}),
        "{page}"
    );
    assert_eq!(
        pilot.call(&["subpage", "ls", &work, "--json"])["children"],
        json!([own])
    );

    // Again: nothing to do.
    assert_eq!(
        sync(),
        (true, json!({"created": [], "renamed": [], "skipped": []}))
    );

    // An agent has one page of its own.
    let other = create("Builder notes");
    fs::write(
        pilot.root.join("selected-identity"),
        json!({"identity": {"name": "builder", "id": BUILDER}}).to_string(),
    )
    .unwrap();
    let taken = failure(
        &pilot,
        &["page", "set", &other, "--agent", "builder", "--json"],
        "COLAB_AGENT_TAKEN",
    );
    assert_eq!(taken["error"]["reason"], "agent-taken", "{taken}");

    // A renamed agent's page takes the new name, and the title that was still the old name.
    fs::write(pilot.root.join("presence"), listing("builder-2")).unwrap();
    let (ok, renamed) = sync();
    assert!(ok, "{renamed}");
    assert_eq!(
        renamed["renamed"],
        json!([{"agentId": BUILDER, "name": "builder-2", "pageId": own, "previous": "builder", "retitled": true}])
    );
    let page = shown(&own);
    assert_eq!(
        (page["title"].clone(), page["agent"]["name"].clone()),
        (json!("builder-2"), json!("builder-2"))
    );

    // An archived own page is not made again, and frees the agent for another page.
    pilot.call(&["archive", &own, "--json"]);
    let (ok, kept) = sync();
    assert!(ok, "{kept}");
    assert_eq!(kept["created"], json!([]), "{kept}");
    assert_eq!(kept["skipped"][0]["reason"], "archived", "{kept}");
    pilot.call(&["page", "set", &other, "--agent", "builder", "--json"]);
    let (_, moved) = sync();
    assert_eq!(moved["renamed"][0]["pageId"], other.as_str(), "{moved}");
    // A title that was never the agent's name stays.
    assert_eq!(moved["renamed"][0]["retitled"], false, "{moved}");
    assert_eq!(shown(&other)["title"], "Builder notes");

    // A Core that cannot list identities changes nothing: no page, no rename, no binding.
    let pages = pilot.call(&["ls", "--json"])["pages"]
        .as_array()
        .unwrap()
        .len();
    fs::write(pilot.root.join("presence"), listing("builder-3")).unwrap();
    fs::write(pilot.root.join("presence-status"), "1").unwrap();
    let (ok, failed) = sync();
    assert!(!ok, "{failed}");
    assert_eq!(
        failed["error"]["code"], "COLAB_IDENTITIES_UNAVAILABLE",
        "{failed}"
    );
    assert_eq!(
        pilot.call(&["ls", "--json"])["pages"]
            .as_array()
            .unwrap()
            .len(),
        pages
    );
    assert_eq!(
        shown(&other)["agent"],
        json!({"id": BUILDER, "name": "builder-2"})
    );
    assert_eq!(shown(&other)["title"], "Builder notes");
}

#[test]
fn with_agent_pages_off_serve_leaves_them_and_two_syncs_through_it_make_one_page() {
    const BUILDER: &str = "50000000-0000-4000-8000-0000000000c1";
    let mut pilot = Pilot::new(None);
    fs::rename(pilot.root.join("core"), pilot.root.join("core-base")).unwrap();
    agents_core(&pilot, "core", "core-base");
    fs::write(
        pilot.root.join("presence"),
        json!({"identities": [{"id": BUILDER, "name": "builder", "lifetime": "saved"}]})
            .to_string(),
    )
    .unwrap();
    fs::write(pilot.root.join("person"), r#"{"person":null}"#).unwrap();
    assert_eq!(
        pilot.call(&["settings", "agent-pages", "off", "--json"])["agentPages"],
        false
    );
    pilot.start();
    let spawn = || {
        pilot
            .command()
            .args(["agents", "sync", "--json"])
            .stdout(Stdio::piped())
            .spawn()
            .unwrap()
    };
    let (first, second) = (spawn(), spawn());
    for sync in [first, second] {
        let output = sync.wait_with_output().unwrap();
        assert!(output.status.success(), "{output:?}");
    }
    let pages = pilot.call(&["ls", "--json"])["pages"].clone();
    let titled = pages
        .as_array()
        .unwrap()
        .iter()
        .filter(|page| page["title"] == "builder")
        .count();
    assert_eq!(titled, 1, "{pages}");
    // The serve, with the setting off, read no identities itself: only the two syncs did.
    let reads = fs::read_to_string(pilot.root.join("presence-calls")).unwrap();
    assert_eq!(reads.lines().count(), 2, "{reads}");
    pilot.stop();
}

#[test]
fn serve_makes_agent_pages_at_start_and_after_a_hook_marks_a_change() {
    // #7522: serve syncs once it is up, and again shortly after the lifecycle hook marks a change.
    const BUILDER: &str = "50000000-0000-4000-8000-0000000000b1";
    const REVIEWER: &str = "50000000-0000-4000-8000-0000000000b2";
    let mut pilot = Pilot::new(None);
    // Every command this pilot runs, serve and its own sync included, reads the agents core.
    fs::rename(pilot.root.join("core"), pilot.root.join("core-base")).unwrap();
    agents_core(&pilot, "core", "core-base");
    let listing = |agents: &[(&str, &str)]| {
        let rows: Vec<Value> = agents
            .iter()
            .map(|(id, name)| json!({"id": id, "name": name, "lifetime": "saved"}))
            .collect();
        json!({"identities": rows}).to_string()
    };
    fs::write(
        pilot.root.join("presence"),
        listing(&[(BUILDER, "builder")]),
    )
    .unwrap();
    fs::write(pilot.root.join("person"), r#"{"person":null}"#).unwrap();
    // Two squads with Work pages: builder is in both, reviewer only in the core squad.
    let mut work = std::collections::BTreeMap::new();
    for (title, team) in [("GUI squad", "tmt-gui"), ("Core squad", "tmt-core")] {
        let page =
            pilot.call(&["page", "create", "--title", title, "--no-open", "--json"])["pageId"]
                .as_str()
                .unwrap()
                .to_owned();
        pilot.call(&["page", "set", &page, "--team", team, "--json"]);
        work.insert(team, page);
    }
    let roster = |ids: &[&str]| {
        let members: Vec<Value> = ids.iter().map(|id| json!({"id": id})).collect();
        json!({"members": members}).to_string()
    };
    fs::write(pilot.root.join("roster-squad-tmt-gui"), roster(&[BUILDER])).unwrap();
    fs::write(
        pilot.root.join("roster-squad-tmt-core"),
        roster(&[BUILDER, REVIEWER]),
    )
    .unwrap();
    let titles = |pilot: &Pilot| {
        let mut titles: Vec<String> = pilot.call(&["ls", "--json"])["pages"]
            .as_array()
            .unwrap()
            .iter()
            .filter_map(|page| page["title"].as_str().map(str::to_owned))
            .collect();
        titles.sort();
        titles
    };
    let log = pilot.root.join("serve.log");
    pilot.start_logging(&log);
    let wait_for = |pilot: &Pilot, wanted: &[&str]| {
        let deadline = Instant::now() + Duration::from_secs(40);
        while titles(pilot) != wanted {
            assert!(
                Instant::now() < deadline,
                "pages {:?}, wanted {wanted:?}; serve: {}",
                titles(pilot),
                fs::read_to_string(&log).unwrap_or_default()
            );
            thread::sleep(Duration::from_millis(200));
        }
    };
    wait_for(&pilot, &["Core squad", "GUI squad", "builder"]);
    // A new agent: the hook marks it, and serve syncs once the marker settles.
    fs::write(
        pilot.root.join("presence"),
        listing(&[(BUILDER, "builder"), (REVIEWER, "reviewer")]),
    )
    .unwrap();
    let mut hook = pilot
        .command()
        .args(["__tmt-hooks", "1", "observe"])
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .spawn()
        .unwrap();
    hook.stdin
        .take()
        .unwrap()
        .write_all(json!({"version": 1, "events": [{"kind": "identity.created", "identityId": REVIEWER, "lifetime": "saved", "retired": false}]}).to_string().as_bytes())
        .unwrap();
    let marked = hook.wait_with_output().unwrap();
    assert!(
        marked.status.success() && marked.stdout.is_empty(),
        "{marked:?}"
    );
    wait_for(&pilot, &["Core squad", "GUI squad", "builder", "reviewer"]);
    // An agent in one squad is placed under its Work page; each agent page's list row names the
    // agent's teams from the sync's snapshot, for My team.
    let reviewer_page = |pilot: &Pilot| {
        pilot.call(&["ls", "--json"])["pages"]
            .as_array()
            .unwrap()
            .iter()
            .find(|page| page["title"] == "reviewer")
            .unwrap()["pageId"]
            .clone()
    };
    assert_eq!(
        pilot.call(&["subpage", "ls", work["tmt-core"].as_str(), "--json"])["children"],
        json!([reviewer_page(&pilot)])
    );
    let deadline = Instant::now() + Duration::from_secs(20);
    loop {
        let rows = pilot.call(&["ls", "--json", "--work"])["pages"].clone();
        let teams = |title: &str| {
            rows.as_array()
                .unwrap()
                .iter()
                .find(|page| page["title"] == title)
                .map(|page| page["summary"]["teams"].clone())
                .unwrap_or(Value::Null)
        };
        if teams("builder") == json!(["tmt-core", "tmt-gui"])
            && teams("reviewer") == json!(["tmt-core"])
        {
            break;
        }
        assert!(Instant::now() < deadline, "{rows}");
        thread::sleep(Duration::from_millis(200));
    }
    pilot.stop();
}

#[test]
fn the_hook_names_its_capability_and_marks_only_a_space_that_exists() {
    let pilot = Pilot::new(None);
    let run = |args: &[&str], input: &str| {
        let mut child = pilot
            .command()
            .args(args)
            .stdin(Stdio::piped())
            .stdout(Stdio::piped())
            .spawn()
            .unwrap();
        child
            .stdin
            .take()
            .unwrap()
            .write_all(input.as_bytes())
            .unwrap();
        child.wait_with_output().unwrap()
    };
    let capabilities = run(&["__tmt-hooks", "1", "capabilities"], "");
    assert!(capabilities.status.success());
    assert_eq!(
        capabilities.stdout,
        b"TMT-HOOKS/1\nlifecycle_observations_v1\n"
    );
    let marker = pilot.root.join("selected/colab/agents-changed");
    let event = r#"{"version":1,"events":[{"kind":"identity.renamed","identityId":"x"}]}"#;
    // No space yet: nothing to mark, and no Colab directory is made.
    assert!(
        run(&["__tmt-hooks", "1", "observe"], event)
            .status
            .success()
    );
    assert!(!pilot.root.join("selected/colab").exists());
    pilot.call(&["page", "create", "--title", "Notes", "--no-open", "--json"]);
    assert!(
        run(&["__tmt-hooks", "1", "observe"], event)
            .status
            .success()
    );
    let first = fs::read(&marker).unwrap();
    assert_eq!(
        fs::metadata(&marker).unwrap().permissions().mode() & 0o777,
        0o600
    );
    assert!(
        run(&["__tmt-hooks", "1", "observe"], event)
            .status
            .success()
    );
    assert_ne!(fs::read(&marker).unwrap(), first, "each mark differs");
    // A link in the marker's place is never followed.
    let target = pilot.root.join("elsewhere");
    fs::write(&target, "kept").unwrap();
    fs::remove_file(&marker).unwrap();
    std::os::unix::fs::symlink(&target, &marker).unwrap();
    assert_eq!(
        run(&["__tmt-hooks", "1", "observe"], event).status.code(),
        Some(1)
    );
    assert_eq!(fs::read_to_string(&target).unwrap(), "kept");
    // Another protocol version or a batch that is not one is refused.
    assert_eq!(
        run(&["__tmt-hooks", "2", "observe"], event).status.code(),
        Some(2)
    );
    assert_eq!(
        run(&["__tmt-hooks", "1", "observe"], "not json")
            .status
            .code(),
        Some(2)
    );
}

#[test]
fn lifecycle_unarchive_restores_the_page_and_preserves_the_active_head() {
    let pilot = Pilot::new(None);
    let page = diagnostic_page(&pilot);
    let archive = pilot.call(&["archive", &page, "--json"]);
    assert_eq!(
        pilot.call(&["show", &page, "--json"])["page"]["archived"],
        true
    );
    let restored = pilot.call(&["unarchive", &page, "--json"]);
    assert_eq!(restored["changed"], true);
    assert_eq!(
        restored["expectedRevision"],
        archive["membershipHead"]["revision"]
    );
    assert_eq!(
        pilot.call(&["show", &page, "--json"])["page"]["archived"],
        false
    );
    let replay = pilot.call(&[
        "unarchive",
        &page,
        "--operation-id",
        restored["operationId"].as_str().unwrap(),
        "--expected-revision",
        restored["expectedRevision"].as_str().unwrap(),
        "--json",
    ]);
    assert_eq!(replay, restored);
    let again = pilot.call(&["unarchive", &page, "--json"]);
    assert_eq!(again["changed"], false);
    assert_eq!(again["membershipHead"], restored["membershipHead"]);
}

#[test]
fn space_design_checker_reads_the_current_component_page_only_while_serving() {
    let mut pilot = Pilot::new(None);
    let fixture = pilot.root.join("design.html");
    let create = |pilot: &Pilot, title: &str, source: &str| {
        fs::write(&fixture, source).unwrap();
        pilot.call(&[
            "page",
            "create",
            "--no-open",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            title,
            "--layout",
            "column",
            "--file",
            fixture.to_str().unwrap(),
            "--json",
        ])["pageId"]
            .as_str()
            .unwrap()
            .to_owned()
    };
    let component = create(
        &pilot,
        "Button",
        r#"<script type="application/json" data-tmt-ds="component">{"tag":"button","props":{"size":{"enum":["small"]}}}</script>"#,
    );
    let root = create(
        &pilot,
        "Space design",
        &format!(
            r#"<script type="application/json" data-tmt-ds="design-system">{{"name":"Studio","prefix":"studio","components":[{{"tag":"button","page":"{component}"}}],"releases":[]}}</script>"#
        ),
    );
    fs::write(
        &fixture,
        format!(
            r#"<meta name="tmt-ds" content="{root}"><studio-button size="small"></studio-button>"#
        ),
    )
    .unwrap();
    let check = ["page", "check", fixture.to_str().unwrap(), "--json"];
    let skipped = |result: &Value| {
        result["hints"]
            .as_array()
            .unwrap()
            .iter()
            .filter(|h| h["code"] == "space-design-unchecked")
            .count()
    };
    assert_eq!(skipped(&pilot.call(&check)), 1);
    pilot.start();
    let result = pilot.call(&check);
    assert_eq!(skipped(&result), 0);
    assert_eq!(result["findings"], json!([]));
    pilot.call(&[
        "page",
        "patch",
        &component,
        "--find",
        "small",
        "--replace",
        "large",
        "--json",
    ]);
    let output = pilot.command().args(check).output().unwrap();
    assert!(!output.status.success());
    let report: Value = serde_json::from_slice(&output.stdout).unwrap();
    assert!(
        report.to_string().contains("invalid-ds-prop") && report.to_string().contains("large"),
        "{report}"
    );
    pilot.stop();
    assert_eq!(skipped(&pilot.call(&check)), 1);
}

#[test]
fn resource_cli_requires_a_door_and_rejects_an_unindexed_key() {
    let pilot = Pilot::new(None);
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise resource CLI admission",
        "--title",
        "Resource CLI fixture",
        "--layout",
        "column",
        "--json",
        "--no-open",
    ]);
    let page = created["pageId"].as_str().unwrap();
    let key = format!("url:{}", "0".repeat(64));
    let list = ["resource", "ls", page, "--json"];
    let update = [
        "resource", "update", page, &key, "--status", "merged", "--json",
    ];
    let stopped = r#"{"running":false,"lastPort":null}"#;
    let mounted =
        r#"{"running":true,"origin":"http://127.0.0.1:53253","path":"/r/abcdefghijklmnop"}"#;
    for args in [&list[..], &update[..]] {
        let output = pilot
            .command_with_door(stopped)
            .args(args)
            .output()
            .unwrap();
        assert!(!output.status.success());
        let text = String::from_utf8(output.stdout).unwrap();
        assert!(
            text.contains("COLAB_UNAVAILABLE") && text.contains("Start tmt colab serve"),
            "{text}"
        );
    }
    let before = pilot
        .command_with_door(mounted)
        .args(list)
        .output()
        .unwrap();
    assert!(before.status.success(), "{before:?}");
    let before_body: Value = serde_json::from_slice(&before.stdout).unwrap();
    assert_eq!(before_body["resources"], json!([]));
    let denied = pilot
        .command_with_door(mounted)
        .args(update)
        .output()
        .unwrap();
    assert!(!denied.status.success());
    let text = String::from_utf8(denied.stdout).unwrap();
    assert!(
        text.contains("COLAB_INPUT_INVALID")
            && text.contains("Resource key is not in the current index"),
        "{text}"
    );
    let after = pilot
        .command_with_door(mounted)
        .args(list)
        .output()
        .unwrap();
    assert!(after.status.success(), "{after:?}");
    assert_eq!(
        before_body,
        serde_json::from_slice::<Value>(&after.stdout).unwrap()
    );
}
