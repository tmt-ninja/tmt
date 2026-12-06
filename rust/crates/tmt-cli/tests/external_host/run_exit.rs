//! What `tmt run` says when it cannot record its command's exit (#4008): a
//! real `tmt run` owns a waiting command in the fake pane, the test changes
//! the fixture's store after admission, then lets the command exit.
//!
//! A newer tmt that migrated the store, a launch that lost its binding and
//! any other storage failure each get their own warning, and the exit status
//! never changes. The store is read with raw SQL: `Storage::open` refuses an
//! upgraded store, as it should.
use super::*;
use rusqlite::OptionalExtension;

const NEWER: &str = "warning: tmt: command exited, but a newer tmt upgraded identity storage \
    while it ran, so this exit was not recorded; no command was retried\n\
    hint: to continue this pane's remembered session, use the current tmt: tmt resume\n";
const REPLACED: &str = "warning: tmt: command exited, but its final state was not stored \
    because this launch no longer owns the identity's binding; no command was retried\n";
const UNSTORED: &str = "warning: tmt: command exited, but its final state could not be stored: ";

/// The worker binding's session columns, or `None` without a binding.
#[derive(Debug, PartialEq)]
struct Row {
    state: String,
    transition: Option<String>,
    runtime_pid: Option<i64>,
    owner_pid: Option<i64>,
}

fn row(fixture: &Fixture) -> Option<Row> {
    let connection = rusqlite::Connection::open_with_flags(
        fixture.state().join("tmt.db"),
        rusqlite::OpenFlags::SQLITE_OPEN_READ_ONLY,
    )
    .unwrap();
    connection
        .query_row(
            "SELECT b.runtime_state, b.last_transition, b.runtime_pid, b.launch_owner_pid \
             FROM bindings AS b JOIN identities AS i ON i.id = b.identity_id \
             WHERE i.name = 'worker'",
            [],
            |row| {
                Ok(Row {
                    state: row.get(0)?,
                    transition: row.get(1)?,
                    runtime_pid: row.get(2)?,
                    owner_pid: row.get(3)?,
                })
            },
        )
        .optional()
        .unwrap()
}

/// Starts `tmt run worker` and waits until its launch is admitted: the row
/// is running with a launch owner, so the run will try its final write.
fn admitted_run(name: &str) -> (Fixture, Launched, Row) {
    register();
    let fixture = Fixture::new(name);
    fixture.approve();
    let run = run_agent(&fixture);
    let mut admitted = None;
    wait_until("the launch is admitted", || {
        admitted = row(&fixture).filter(|row| row.state == "running" && row.owner_pid.is_some());
        admitted.is_some()
    });
    (fixture, run, admitted.unwrap())
}

/// A write to the fixture's own store, as another binary would make it.
fn mutate(fixture: &Fixture, sql: &str) {
    let connection = rusqlite::Connection::open(fixture.state().join("tmt.db")).unwrap();
    connection
        .busy_timeout(std::time::Duration::from_secs(5))
        .unwrap();
    connection.execute_batch(sql).unwrap();
}

fn last_migration(fixture: &Fixture) -> i64 {
    rusqlite::Connection::open_with_flags(
        fixture.state().join("tmt.db"),
        rusqlite::OpenFlags::SQLITE_OPEN_READ_ONLY,
    )
    .unwrap()
    .query_row("SELECT max(version) FROM _migrations", [], |row| row.get(0))
    .unwrap()
}

/// The control: an unchanged store records the exit without a warning.
#[test]
fn an_exit_is_recorded_without_a_warning() {
    let (fixture, run, admitted) = admitted_run("exit-recorded");
    let (code, stderr) = run.finish();
    assert_eq!(code, Some(7), "{stderr}");
    assert!(!stderr.contains("warning:"), "{stderr}");
    assert_eq!(
        row(&fixture),
        Some(Row {
            state: "ended".into(),
            transition: Some("ended".into()),
            ..admitted
        })
    );
}

/// A newer tmt migrated the store while the run was live: the run says so,
/// points to `tmt resume`, and writes nothing.
#[test]
fn an_exit_after_a_newer_tmt_upgraded_storage_says_so_and_writes_nothing() {
    let (fixture, run, _) = admitted_run("exit-newer");
    let next = last_migration(&fixture) + 1;
    mutate(
        &fixture,
        &format!(
            "INSERT INTO _migrations (version, name, applied_at) \
             VALUES ({next}, 'a future migration', '2026-10-20T00:00:00.000Z')"
        ),
    );
    let baseline = row(&fixture);
    let (code, stderr) = run.finish();
    assert_eq!(code, Some(7), "{stderr}");
    assert_eq!(stderr.matches(NEWER).count(), 1, "{stderr}");
    assert!(!stderr.contains(REPLACED), "{stderr}");
    assert!(!stderr.contains(UNSTORED), "{stderr}");
    assert_eq!(
        baseline.as_ref().map(|row| row.state.as_str()),
        Some("running")
    );
    assert_eq!(row(&fixture), baseline);
}

/// The binding went away while the run was live: the run says that it no
/// longer owns it, not that storage failed.
#[test]
fn an_exit_after_the_binding_was_replaced_says_so() {
    let (fixture, run, _) = admitted_run("exit-replaced");
    mutate(&fixture, "DELETE FROM bindings");
    let (code, stderr) = run.finish();
    assert_eq!(code, Some(7), "{stderr}");
    assert_eq!(stderr.matches(REPLACED).count(), 1, "{stderr}");
    assert!(!stderr.contains("upgraded identity storage"), "{stderr}");
    assert!(!stderr.contains(UNSTORED), "{stderr}");
    assert_eq!(row(&fixture), None);
}

/// Storage that fails for another reason: the warning names the cause.
#[test]
fn an_exit_with_unreadable_storage_names_the_cause() {
    let (fixture, run, _) = admitted_run("exit-unreadable");
    let last = last_migration(&fixture);
    mutate(
        &fixture,
        &format!("UPDATE _migrations SET name = 'changed' WHERE version = {last}"),
    );
    let baseline = row(&fixture);
    let (code, stderr) = run.finish();
    assert_eq!(code, Some(7), "{stderr}");
    let cause = format!("{UNSTORED}Migration {last} has changed from changed to ");
    assert_eq!(stderr.matches(&cause).count(), 1, "{stderr}");
    assert!(!stderr.contains("upgraded identity storage"), "{stderr}");
    assert!(!stderr.contains(REPLACED), "{stderr}");
    assert_eq!(row(&fixture), baseline);
}

/// The worker row's activity state as `tmt ls --json` shows it.
fn listed_activity(fixture: &Fixture) -> Value {
    worker(&fixture.json(&["ls", "--json"]))["session"]["activity"]["state"].clone()
}

/// After an exit the old binary could not record, a reader that knows the
/// schema shows the row as ended once both of its processes are gone: the
/// runtime state comes from fresh process evidence, not from the stale row,
/// and the read leaves the stored session observations as they were.
#[test]
fn a_reader_shows_an_unrecorded_exit_as_ended_once_its_processes_are_gone() {
    let (fixture, run, _) = admitted_run("exit-read");
    assert_ne!(listed_activity(&fixture), "ended");
    let next = last_migration(&fixture) + 1;
    let future = format!(
        "INSERT INTO _migrations (version, name, applied_at) \
         VALUES ({next}, 'a future migration', '2026-10-20T00:00:00.000Z')"
    );
    mutate(&fixture, &future);
    let (code, stderr) = run.finish();
    assert_eq!(code, Some(7), "{stderr}");
    assert_eq!(stderr.matches(NEWER).count(), 1, "{stderr}");
    // Simulates the newer binary as the reader: it knows every recorded
    // migration. This is not a two-version compatibility test.
    mutate(
        &fixture,
        &format!("DELETE FROM _migrations WHERE version = {next}"),
    );
    let stale = row(&fixture);
    assert_eq!(
        stale.as_ref().map(|row| row.state.as_str()),
        Some("running")
    );
    let listed = worker(&fixture.json(&["ls", "--json"])).clone();
    assert_eq!(listed["session"]["activity"]["state"], "ended", "{listed}");
    // Supplementary: a plain command never has a running driver; binding
    // presentation tests own the Running-versus-Ended proof of this key.
    assert!(listed.get("runningDriver").is_none(), "{listed}");
    assert_eq!(row(&fixture), stale);
}

/// A launch owner killed before it could record anything, then its agent, leaves a
/// `running` row no exit path will write (#6761). The next delivery probe sees the
/// recorded runtime gone with no replacement and settles the row as ended, keeping
/// its key and owner, so storage-only readers such as `consumption.history` no
/// longer report a live seat that is merely unsampled.
#[test]
fn a_delivery_probe_settles_a_runtime_lost_with_its_launch_owner() {
    let (fixture, mut run, admitted) = admitted_run("exit-lost");
    // The admitted provider session a real agent reports, so the row reads as a
    // sampled seat (`not_sampled`) while it stays running.
    mutate(
        &fixture,
        "UPDATE bindings SET observed_provider_session_id = 'lost-session'",
    );
    run.kill();
    run.owned[0].kill();
    wait_until("the agent ends", || run.owned[0].ended());
    assert_eq!(row(&fixture).unwrap().state, "running");
    let talk = fixture.tmt(&["talk", "worker", "hello", "--detach", "--json"]);
    assert!(talk.status.success(), "{talk:?}");
    let queued: Value = serde_json::from_slice(&talk.stdout).unwrap();
    assert_eq!(queued["offline"], true, "{queued}");
    assert_eq!(
        row(&fixture),
        Some(Row {
            state: "ended".into(),
            transition: Some("ended".into()),
            ..admitted
        })
    );
    let id: String = rusqlite::Connection::open_with_flags(
        fixture.state().join("tmt.db"),
        rusqlite::OpenFlags::SQLITE_OPEN_READ_ONLY,
    )
    .unwrap()
    .query_row(
        "SELECT id FROM identities WHERE name = 'worker'",
        [],
        |row| row.get(0),
    )
    .unwrap();
    let mut storage = Storage::open(fixture.state().join("tmt.db")).unwrap();
    let history = storage
        .consumption_history(
            std::slice::from_ref(&id),
            &[3_600_000],
            12,
            tmt_adapters::request_runtime::wall_time_ms(),
            false,
            None,
        )
        .unwrap();
    storage.close().unwrap();
    let entry = &history["identities"][0];
    assert_eq!(entry["reporting"], false, "{history}");
    assert_eq!(entry["cause"], "no_agent", "{history}");
}

/// A native-shaped peer, invoked only by this test's private npm launcher.
#[test]
fn native_peer() {
    if std::env::var_os("TMT_TEST_NPM_NATIVE_PEER").is_none() {
        return;
    }
    let root = PathBuf::from(std::env::var_os("TMT_TEST_ROOT").unwrap());
    assert!(root.is_absolute() && std::env::temp_dir().starts_with(&root));
    fs::write(
        root.join("native.staged"),
        format!("{}\n", std::process::id()),
    )
    .unwrap();
    fs::rename(root.join("native.staged"), root.join("native.pid")).unwrap();
    let end = std::time::Instant::now() + std::time::Duration::from_secs(30);
    while !root.join("release").exists() {
        assert!(std::time::Instant::now() < end, "native release timed out");
        std::thread::sleep(std::time::Duration::from_millis(10));
    }
    std::process::exit(7);
}

#[test]
fn wrapper_exit_does_not_end_a_live_or_stopped_native_or_stale_its_resume() {
    use nix::sys::signal::{Signal, kill};
    use tmt_core::binding::{
        BindingRepository,
        session::{HarnessId, ProviderSessionId, RuntimeMode},
    };
    use tmt_core::identity::IdentityReader;
    for (resuming, stopped, wrapper_exits, invalid_package) in [
        (false, false, false, false),
        (false, false, true, false),
        (false, true, true, false),
        (true, false, true, false),
        (true, true, true, false),
        (false, false, false, true),
    ] {
        register();
        let fixture = Fixture::new(&format!(
            "npm-exit-{resuming}-{stopped}-{wrapper_exits}-{invalid_package}"
        ));
        fixture.approve();
        let native = fixture.root.join("native/codex");
        fs::create_dir(native.parent().unwrap()).unwrap();
        tmt_test_support::write_executable(
            &native,
            &fs::read(std::env::current_exe().unwrap()).unwrap(),
            0o755,
        )
        .unwrap();
        let package = fixture.root.join("node_modules/@openai/codex");
        fs::create_dir_all(package.join("bin")).unwrap();
        let package_name = if invalid_package {
            // The same launcher and native child run, but the selected package
            // cannot prove it owns the Codex npm shim.
            "different-package"
        } else {
            "@openai/codex"
        };
        fs::write(
            package.join("package.json"),
            serde_json::json!({"name":package_name,"bin":{"codex":"bin/codex.js"}}).to_string(),
        )
        .unwrap();
        let script = format!(
            r#"#!/usr/bin/env node
const fs = require('node:fs');
const {{spawn}} = require('node:child_process');
const child = spawn('{native}', ['--exact', 'run_exit::native_peer', '--nocapture'], {{stdio:'inherit'}});
process.on('SIGUSR1', () => process.exit(23));
fs.writeFileSync('{root}/launcher.pid', String(process.pid)+'\n');
child.on('exit', (code, signal) => {{ if (signal) process.kill(process.pid,signal); else process.exit(code ?? 1); }});
"#,
            native = native.display(),
            root = fixture.root.display()
        );
        tmt_test_support::write_executable(&package.join("bin/codex.js"), script.as_bytes(), 0o755)
            .unwrap();
        fs::create_dir(fixture.root.join("bin")).unwrap();
        std::os::unix::fs::symlink(package.join("bin/codex.js"), fixture.root.join("bin/codex"))
            .unwrap();
        let node = tmt_adapters::skill_installation::ProviderEnvironment::capture()
            .unwrap()
            .find_command("node")
            .unwrap();
        std::os::unix::fs::symlink(node, fixture.root.join("bin/node")).unwrap();
        let path = std::env::join_paths([
            fixture.root.join("bin"),
            PathBuf::from("/usr/bin"),
            PathBuf::from("/bin"),
        ])
        .unwrap();
        if resuming {
            fixture.json(&["identity", "create", "worker", "--json"]);
            let mut storage = Storage::open(fixture.state().join("tmt.db")).unwrap();
            let identity = storage.find_identity("worker").unwrap().unwrap();
            storage
                .with_binding_transaction::<_, tmt_adapters::storage::StorageError>(|records| {
                    let mut prefs = records.session_preferences(&identity.id)?;
                    prefs.remember(
                        HarnessId::new("codex").unwrap(),
                        RuntimeMode::new(tmt_adapters::drivers::codex::MODE_EMBEDDED).unwrap(),
                        ProviderSessionId::new("11111111-1111-4111-8111-111111111111").unwrap(),
                    );
                    records.set_session_preferences(&identity.id, &prefs)?;
                    Ok(())
                })
                .unwrap();
            storage.close().unwrap();
            let settings = fixture.root.join("home/.codex/hooks.json");
            fs::create_dir_all(settings.parent().unwrap()).unwrap();
            fs::write(settings,serde_json::json!({"hooks":{"SessionStart":[tmt_adapters::runtime::hook_protocol::command_entry("codex",env!("CARGO_BIN_EXE_tmt"))]}}).to_string()).unwrap();
        }
        let args = if resuming {
            vec!["resume", "--no-channel", "--retry", "worker"]
        } else {
            vec!["run", "--no-channel", "worker", "codex"]
        };
        let mut command = fixture.command_in(Some("f1"), &args);
        command
            .env("PATH", path)
            .env("TMT_TEST_NPM_NATIVE_PEER", "1")
            .env("TMT_NPM_LAUNCH_DEBUG", "1")
            .env("NODE_DISABLE_COMPILE_CACHE", "1");
        let launch_started = std::time::Instant::now();
        let mut run = Launched::start(&fixture, command);
        run.adopt("native.pid", false);
        let launch_to_pid = launch_started.elapsed();
        run.adopt("launcher.pid", false);
        let native_pid = run.owned[0].incarnation.pid();
        let owner_pid = u64::from(run.child.as_ref().unwrap().id());
        super::driver_switch::wait_with_launch_diagnostics(
            &fixture,
            owner_pid,
            if invalid_package {
                "the launcher records a foreground verification refusal"
            } else {
                "the exact native foreground is admitted"
            },
            format_args!(
                "provider=codex, resuming={resuming}, stopped={stopped}, wrapper_exits={wrapper_exits}, invalid_package={invalid_package}, expected native PID={native_pid}, launch to native.pid={launch_to_pid:?}"
            ),
            || {
                let stored = row(&fixture);
                if !invalid_package
                    && stored.as_ref().is_some_and(|r| {
                        r.state == "running"
                            && r.runtime_pid == Some(native_pid as i64)
                            && r.owner_pid == Some(owner_pid as i64)
                    })
                {
                    return None;
                }
                // This native peer never runs a hook. Once the exact launch
                // owner records the refusal, no later hook can admit it.
                let unverified = super::driver_switch::launch_observation(&fixture, owner_pid)
                    .ok()
                    .flatten()
                    .is_some_and(|observation| observation.foreground_unverified());
                if unverified {
                    assert!(
                        invalid_package,
                        "launcher refused to admit its native child: {stored:?}"
                    );
                    let stored = stored.expect("the worker binding remains present");
                    assert_eq!(stored.state, "unknown");
                    assert_eq!(stored.runtime_pid, None);
                    assert_eq!(stored.owner_pid, None);
                    return None;
                }
                Some(stored)
            },
        );
        let baseline = row(&fixture);
        if !wrapper_exits {
            let (status, stderr) = run.finish();
            assert_eq!(status, Some(7), "{stderr}");
            if invalid_package {
                assert!(stderr.contains("step=package_selection, comm=unread, exe=unread, argv=unread, remaining_ms="), "{stderr}");
                assert_eq!(
                    row(&fixture),
                    baseline,
                    "unverified child must not update the binding"
                );
            } else {
                assert_eq!(row(&fixture).unwrap().state, "ended");
            }
            continue;
        }
        if stopped {
            assert_eq!(run.owned[0].seen(), Seen::Live);
            kill(run.owned[0].pid(), Signal::SIGSTOP).unwrap();
            wait_until("native stopped", || run.owned[0].seen() == Seen::Stopped);
        }
        assert_eq!(run.owned[1].seen(), Seen::Live);
        kill(run.owned[1].pid(), Signal::SIGUSR1).unwrap();
        let status = support::wait(&mut run.child, std::time::Duration::from_secs(20))
            .wait()
            .unwrap();
        assert_eq!(status.code(), Some(23));
        assert_eq!(
            run.owned[0].seen(),
            if stopped { Seen::Stopped } else { Seen::Live }
        );
        assert_eq!(
            row(&fixture),
            baseline,
            "wrapper exit must not end native state"
        );
        if resuming {
            let mut storage = Storage::open(fixture.state().join("tmt.db")).unwrap();
            let identity = storage.find_identity("worker").unwrap().unwrap();
            let remembered = storage
                .session_preferences(&identity.id)
                .unwrap()
                .remembered
                .unwrap();
            assert!(remembered.stale_at_ms.is_none());
            assert!(remembered.resume_pending_at_ms.is_some());
            storage.close().unwrap();
        }
        if stopped {
            kill(run.owned[0].pid(), Signal::SIGCONT).unwrap();
        }
        fs::write(fixture.root.join("release"), "").unwrap();
        run.assert_owned_gone();
    }
}

#[test]
fn provider_config_reaches_only_the_selected_child_and_invalid_input_refuses_spawn() {
    register();
    let fixture = Fixture::new("provider-config");
    fixture.approve();
    let wrapper = fixture.root.join("launch-wrapper");
    let explicit = fixture.root.join("agy");
    let marker = fixture.root.join("spawned");
    for script in [&wrapper, &explicit] {
        fs::write(
            script,
            "#!/bin/sh\nprintf '%s\\n' \"${0##*/}\" \"$LIMIT\" \"$KEEP\" \"${EMPTY-unset}\" \"$@\" > \"$MARKER\"\n",
        ).unwrap();
        fs::set_permissions(script, fs::Permissions::from_mode(0o700)).unwrap();
    }
    let config = fixture.state().join("providers.toml");
    let configured = format!(
        "[agy]\ncommand = [{}, 'two words', '', '--', '$literal']\n[agy.env]\nLIMIT = 'file'\nEMPTY = ''\n",
        serde_json::to_string(wrapper.to_str().unwrap()).unwrap()
    );
    fs::write(&config, &configured).unwrap();
    let run = |command: &[&str]| {
        fixture
            .command_in(Some("f1"), command)
            .env("MARKER", &marker)
            .env("LIMIT", "inherited")
            .env("KEEP", "preserved")
            .output()
            .unwrap()
    };

    let output = run(&["run", "worker", "agy"]);
    assert!(output.status.success(), "{output:?}");
    assert_eq!(
        fs::read_to_string(&marker).unwrap(),
        format!(
            "launch-wrapper\nfile\npreserved\n\ntwo words\n\n--add-dir\n{}\n--\n$literal\n",
            fixture.state().display()
        )
    );
    let output = run(&[
        "run",
        "worker",
        explicit.to_str().unwrap(),
        "--",
        "only this",
    ]);
    assert!(output.status.success(), "{output:?}");
    assert_eq!(
        fs::read_to_string(&marker).unwrap(),
        format!(
            "agy\nfile\npreserved\n\n--add-dir\n{}\n--\nonly this\n",
            fixture.state().display()
        )
    );
    assert_eq!(fs::read_to_string(&config).unwrap(), configured);

    fs::remove_file(&marker).unwrap();
    let enabled = fixture.tmt(&["config", "set", "--global", "experimental.channel", "true"]);
    assert!(enabled.status.success(), "{enabled:?}");
    let blocked = run(&["run", "--channel", "worker", "agy"]);
    assert_eq!(blocked.status.code(), Some(1), "{blocked:?}");
    let error = String::from_utf8(blocked.stderr).unwrap();
    assert!(
        error.contains("Provider env from providers.toml"),
        "{error}"
    );
    assert!(!marker.exists());

    fs::write(&config, "[agy]\nunknown = 'do not echo'\n").unwrap();
    let output = run(&["run", "worker", "agy"]);
    assert_eq!(output.status.code(), Some(1), "{output:?}");
    let stderr = String::from_utf8(output.stderr).unwrap();
    assert!(
        stderr.contains("providers.toml:2:1: unknown provider launch field"),
        "{stderr}"
    );
    assert!(!stderr.contains("do not echo"));
    assert!(!marker.exists());
}

#[test]
fn exact_resume_uses_provider_file_env_and_keeps_the_driver_command() {
    use tmt_core::binding::session::{
        HarnessId, ProviderSessionId, RememberedSession, RuntimeMode,
    };
    use tmt_core::{binding::BindingRepository, identity::IdentityReader};

    register();
    let fixture = Fixture::new("provider-config-resume");
    fixture.approve();
    let bound = fixture.tmt_in(Some("f1"), &["name", "worker", "--save"]);
    assert!(bound.status.success(), "{bound:?}");
    let session = super::move_session::SESSION;
    let mut storage = Storage::open(fixture.state().join("tmt.db")).unwrap();
    let identity = storage.find_identity("worker").unwrap().unwrap();
    storage
        .with_binding_transaction::<_, tmt_adapters::storage::StorageError>(|records| {
            let mut preferences = records.session_preferences(&identity.id)?;
            let harness = HarnessId::new("agy").unwrap();
            preferences.launched(&harness);
            preferences.remembered = Some(RememberedSession {
                harness,
                mode: RuntimeMode::new("default").unwrap(),
                provider_session: ProviderSessionId::new(session).unwrap(),
                state: None,
                stale_at_ms: None,
                resume_pending_at_ms: None,
            });
            records.set_session_preferences(&identity.id, &preferences)
        })
        .unwrap();
    storage.close().unwrap();

    let bin = fixture.root.join("bin");
    fs::create_dir(&bin).unwrap();
    tmt_test_support::write_executable(
        &bin.join("agy"),
        b"#!/bin/sh\nprintf '%s\\n' \"$LIMIT\" \"$@\" > resume-child\n",
        0o700,
    )
    .unwrap();
    fs::write(
        fixture.state().join("providers.toml"),
        "[agy]\ncommand = ['/missing-provider-wrapper', '--fresh-only']\n[agy.env]\nLIMIT = '500000'\n",
    )
    .unwrap();
    let output = fixture
        .command_in(Some("f1"), &["resume", "--no-channel", "worker"])
        .env("PATH", format!("{}:/usr/bin:/bin", bin.display()))
        .env("LIMIT", "ambient")
        .output()
        .unwrap();
    assert!(output.status.success(), "{output:?}");
    assert_eq!(
        fs::read_to_string(fixture.root.join("resume-child")).unwrap(),
        format!(
            "500000\n--conversation\n{session}\n--add-dir\n{}\n",
            fixture.state().display()
        )
    );
}
