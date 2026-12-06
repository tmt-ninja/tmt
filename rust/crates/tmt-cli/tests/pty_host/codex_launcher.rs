//! The public launch and hook path through a private Node/native provider pair.
use super::attach::{quote, wait_for};
use super::*;
use std::{io::Read, os::unix::fs::symlink, path::Path};

#[test]
fn an_npm_codex_launch_keeps_its_current_session_and_final() {
    let mut world = World::new();
    let node = tmt_adapters::skill_installation::ProviderEnvironment::capture()
        .unwrap()
        .find_command("node")
        .expect("Node fixture prerequisite");
    symlink(node, world.root.join("bin/node")).unwrap();
    let native = world.root.join("native/codex");
    fs::create_dir(native.parent().unwrap()).unwrap();
    let example = std::path::Path::new(env!("CARGO_BIN_EXE_tmt"))
        .parent()
        .unwrap()
        .join("examples/provider-script-fixture");
    tmt_test_support::write_executable(
        &native,
        &fs::read(example).expect("build provider-script-fixture first"),
        0o755,
    )
    .unwrap();
    let package = world.root.join("node_modules/@openai/codex");
    fs::create_dir_all(package.join("bin")).unwrap();
    fs::write(
        package.join("package.json"),
        br#"{"name":"@openai/codex","bin":{"codex":"bin/codex.js"}}"#,
    )
    .unwrap();
    let shim = format!(
        r#"#!/usr/bin/env node
const fs = require('node:fs');
const {{spawn}} = require('node:child_process');
fs.writeFileSync('{root}/beta.pid', String(process.pid));
const child = spawn('{native}', process.argv.slice(2), {{stdio:'inherit'}});
child.on('exit', (code, signal) => {{ if (signal) process.kill(process.pid, signal); else process.exit(code ?? 1); }});
"#,
        root = world.root.display(),
        native = native.display()
    );
    tmt_test_support::write_executable(&package.join("bin/codex.js"), shim.as_bytes(), 0o755)
        .unwrap();
    symlink(package.join("bin/codex.js"), world.root.join("bin/codex")).unwrap();
    let session = "11111111-1111-4111-8111-111111111111";
    let cli = quote(env!("CARGO_BIN_EXE_tmt"));
    let script = format!(
        r#"#!/bin/sh
printf '%s' "$PPID" > '{root}/alpha.pid'
printf '%s' "$$" > '{root}/alpha-peer.pid'
printf '%s' '{{"hook_event_name":"SessionStart","session_id":"{session}","source":"startup","model":"fixture-model"}}' | TMT_HOOK_DEBUG=1 {cli} __hook codex > '{root}/start.out' 2> '{root}/start.err'
printf '%s' "$?" > '{root}/start.status'
IFS= read -r turn
printf '%s' '{{"hook_event_name":"UserPromptSubmit","session_id":"{session}","turn_id":"native-turn","prompt":"private question"}}' | {cli} __hook codex > '{root}/prompt.out' 2> '{root}/prompt.err'
printf '%s' '{{"hook_event_name":"Stop","session_id":"{session}","turn_id":"native-turn","last_assistant_message":"native answer retained","transcript_path":null,"stop_hook_active":false}}' | {cli} __hook codex > '{root}/stop.out' 2> '{root}/stop.err'
printf '%s' "$?" > '{root}/stop.status'
IFS= read -r quit
exit 7
"#,
        root = world.root.display()
    );
    let interpreter = world.root.join("interpreter");
    tmt_test_support::write_executable(&interpreter, script.as_bytes(), 0o755).unwrap();
    world.interpreter = Some(interpreter);
    let settings = world.root.join("home/.codex/hooks.json");
    fs::create_dir_all(settings.parent().unwrap()).unwrap();
    fs::write(settings, serde_json::json!({"hooks":{"Stop":[tmt_adapters::runtime::hook_protocol::command_entry("codex", env!("CARGO_BIN_EXE_tmt"))]}}).to_string()).unwrap();
    let mut command = world.command(&["run", "--no-channel", "--save", "alpha", "codex"]);
    command.env("TMT_NPM_LAUNCH_DEBUG", "1");
    let launch = world.start_command(command);
    let output = world.finish(launch);
    assert!(output.status.success(), "{output:?}");
    let database = support::state_dir(&world.root).join("tmt.db");
    let state = || {
        let db = rusqlite::Connection::open_with_flags(
            &database,
            rusqlite::OpenFlags::SQLITE_OPEN_READ_ONLY,
        )
        .unwrap();
        db.query_row("SELECT b.observed_provider_session_id,b.runtime_pid,b.launch_owner_pid FROM bindings b JOIN identities i ON i.id=b.identity_id WHERE i.name='alpha'", [], |r| Ok((r.get::<_,Option<String>>(0)?,r.get::<_,Option<i64>>(1)?,r.get::<_,Option<i64>>(2)?))).unwrap()
    };
    support::with_launch_failure_context(
        &database,
        &[],
        || {
            wait_for("the startup hook", || {
                world.root.join("start.status").exists()
            });
            assert_eq!(
                fs::read_to_string(world.root.join("start.status")).unwrap(),
                "0"
            );
            wait_for("the exact native session", || {
                state().0.as_deref() == Some(session)
            });
        },
        || startup_failure_details(&world.root, &output.stderr),
    );
    let admitted = state();
    assert_eq!(
        admitted.1,
        Some(
            fs::read_to_string(world.root.join("alpha.pid"))
                .unwrap()
                .parse()
                .unwrap()
        )
    );
    assert_ne!(
        admitted.1,
        Some(
            fs::read_to_string(world.root.join("beta.pid"))
                .unwrap()
                .parse()
                .unwrap()
        )
    );
    assert!(admitted.2.is_some());
    let listed = world.json(&["ls", "--json"]);
    let row = listed["identities"]
        .as_array()
        .unwrap()
        .iter()
        .find(|r| r["name"] == "alpha")
        .unwrap();
    let pane = row["pane"].as_str().unwrap();
    let mut terminal =
        Connection::connect(&support::state_dir(&world.root).join("pty"), pane).unwrap();
    terminal.input(b"answer\r").unwrap();
    // The shell creates stop.status before printf writes the code, so wait for content.
    let status = world.root.join("stop.status");
    wait_for("the Stop hook", || {
        fs::read_to_string(&status).is_ok_and(|code| !code.is_empty())
    });
    assert_eq!(fs::read_to_string(&status).unwrap(), "0");
    wait_for("the retained final", || {
        let db = rusqlite::Connection::open_with_flags(
            &database,
            rusqlite::OpenFlags::SQLITE_OPEN_READ_ONLY,
        )
        .unwrap();
        db.query_row("SELECT count(*) FROM recent_responses WHERE session_id=?1 AND text='native answer retained'", [session], |r|r.get::<_,i64>(0)).unwrap() == 1
    });
    // Pin the three live incarnations before quit. Let each parent reap its
    // child before cleanup can signal the still-running supervisor.
    let programs: Vec<_> = [
        ("native provider", "alpha"),
        ("Node shim", "beta"),
        ("script interpreter", "alpha-peer"),
    ]
    .into_iter()
    .map(|(name, file)| {
        let pid = fs::read_to_string(world.root.join(format!("{file}.pid")))
            .unwrap()
            .parse()
            .unwrap();
        (name, world.own_pid(pid))
    })
    .collect();
    terminal.input(b"quit\r").unwrap();
    drop(terminal);
    let deadline = Instant::now() + WAIT;
    loop {
        let pending: Vec<_> = programs
            .iter()
            .filter(|(_, process)| {
                !recorded_process_gone(process.pid())
                    && !matches!(
                        observe_runtime_process(&UnixCommandRunner, process.pid(), deadline),
                        Ok(ProcessObservation::Live(now) | ProcessObservation::Stopped(now))
                            if now != *process
                    )
            })
            .collect();
        if pending.is_empty() {
            break;
        }
        assert!(
            Instant::now() < deadline,
            "provider processes not confirmed reaped: {pending:?}"
        );
        std::thread::sleep(Duration::from_millis(10));
    }
    world.remember();
    world.remember_programs();
    assert!(world.clean());
}

/// The fixture owns these files. Read only a prefix, on failure, and keep the
/// stage evidence out of successful runs.
fn startup_failure_details(root: &Path, launch_stderr: &[u8]) {
    let bounded = |name: &str, limit: u64| {
        let mut bytes = Vec::new();
        match fs::File::open(root.join(name))
            .and_then(|file| file.take(limit).read_to_end(&mut bytes))
        {
            Ok(_) => String::from_utf8_lossy(&bytes).into_owned(),
            Err(error) => format!("unavailable: {error}"),
        }
    };
    let hook_stderr = bounded("start.err", 2048);
    let hook_failure = if hook_stderr
        .lines()
        .any(|line| line == "tmt: hook budget spent.")
    {
        "hook budget spent"
    } else if hook_stderr
        .lines()
        .any(|line| line == "tmt: lifecycle context unavailable; continuing without context.")
    {
        "lifecycle context unavailable (budget not reported)"
    } else {
        "no hook failure marker"
    };
    let launch_stderr = String::from_utf8_lossy(&launch_stderr[..launch_stderr.len().min(4096)]);
    let foreground_refusal = launch_stderr
        .lines()
        .find(|line| line.contains("Codex npm foreground refused:"));
    eprintln!(
        "npm Codex startup: hook class={hook_failure}, hook status={:?}, hook stderr={hook_stderr:?}, foreground refusal={foreground_refusal:?}, Node PID={:?}, native PID={:?}, interpreter PID={:?}",
        bounded("start.status", 32),
        bounded("beta.pid", 32),
        bounded("alpha.pid", 32),
        bounded("alpha-peer.pid", 32),
    );
}
