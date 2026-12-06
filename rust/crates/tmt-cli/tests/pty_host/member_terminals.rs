//! A member's extra terminals (#5991) through the public API, as the Ops board calls it: each
//! is a login shell the member owns, found again by any later process, never a Talk target, and
//! gone once the member is closed, removed or its supervisor ends.
use super::terminal_stream::View;
use super::*;
use std::io::{BufRead, BufReader, Write};
use tmt_adapters::pty::protocol::{ClientMessage, ServerMessage};

pub(super) fn call(world: &World, operation: &str, input: Value) -> Value {
    let mut child = world
        .command(&["api"])
        .stdin(Stdio::piped())
        .spawn()
        .unwrap();
    let request = serde_json::json!({"version": 1, "operation": operation, "input": input});
    child
        .stdin
        .take()
        .unwrap()
        .write_all(request.to_string().as_bytes())
        .unwrap();
    let output = child.wait_with_output().unwrap();
    serde_json::from_slice(&output.stdout).unwrap_or_else(|_| panic!("{output:?}"))
}

/// Starts a saved member whose program waits for input, and returns its identity UUID.
fn member(world: &mut World, name: &str) -> String {
    let started = world.run(&[
        "run",
        "--no-channel",
        "--save",
        name,
        "sh",
        "-c",
        "while IFS= read -r line; do :; done",
    ]);
    assert!(started.status.success(), "{started:?}");
    let listed = world.json(&["ls", "--json"]);
    listed["identities"]
        .as_array()
        .unwrap()
        .iter()
        .find(|row| row["name"] == name)
        .expect("the member is listed")["id"]
        .as_str()
        .unwrap()
        .to_owned()
}

/// Ends a member's plain program by EOF in its own terminal, which `tmt rm` requires; the
/// supervisor keeps the terminal and the binding.
fn end_program(world: &mut World, name: &str) {
    let listed = world.json(&["ls", "--json"]);
    let pane = listed["identities"]
        .as_array()
        .unwrap()
        .iter()
        .find(|row| row["name"] == name)
        .unwrap()["pane"]
        .as_str()
        .unwrap()
        .to_owned();
    Connection::connect(&support::state_dir(&world.root).join("pty"), &pane)
        .unwrap()
        .input(b"\x04")
        .unwrap();
    wait_program_ended(world, name);
}

fn no_terminal_socket(world: &World) -> bool {
    fs::read_dir(support::state_dir(&world.root).join("pty"))
        .unwrap()
        .flatten()
        .all(|file| !file.file_name().to_string_lossy().starts_with("term_"))
}

pub(super) fn open(world: &mut World, identity: &str) -> Value {
    let opened = call(
        world,
        "terminal.open",
        serde_json::json!({"identityId": identity}),
    );
    // The terminal's supervisor and shell are owned by this world from here on.
    world.remember();
    opened
}

fn listed(world: &World, identity: &str) -> Vec<String> {
    let listed = call(
        world,
        "terminal.list",
        serde_json::json!({"identityId": identity}),
    );
    assert_eq!(listed["identityId"], identity, "{listed}");
    listed["terminals"]
        .as_array()
        .unwrap_or_else(|| panic!("{listed}"))
        .iter()
        .map(|terminal| terminal["terminalId"].as_str().unwrap().to_owned())
        .collect()
}

fn close(world: &World, terminal: &str, force: bool) -> Value {
    call(
        world,
        "terminal.close",
        serde_json::json!({"terminalId": terminal, "force": force}),
    )
}

#[test]
fn a_terminal_name_is_visible_to_new_clients_until_clear_or_close() {
    let mut world = World::new();
    let identity = member(&mut world, "terminal-name");
    let first = open(&mut world, &identity);
    let id = first["terminalId"].as_str().unwrap();
    let rename = |name: Value| {
        call(
            &world,
            "terminal.rename",
            serde_json::json!({"terminalId": id, "name": name}),
        )
    };
    assert!(first.get("name").is_none());
    for _ in 0..2 {
        assert_eq!(
            rename(serde_json::json!("Build shell")),
            serde_json::json!({"terminalId": id, "name": "Build shell"})
        );
    }
    let list = call(
        &world,
        "terminal.list",
        serde_json::json!({"identityId": identity}),
    );
    assert_eq!(list["terminals"][0]["name"], "Build shell");
    let batch = call(
        &world,
        "terminal.list",
        serde_json::json!({"identityIds": [identity]}),
    );
    assert_eq!(batch["lists"][0]["terminals"][0]["name"], "Build shell");
    for _ in 0..2 {
        assert_eq!(
            rename(Value::Null),
            serde_json::json!({"terminalId": id, "name": null})
        );
    }
    let list = call(
        &world,
        "terminal.list",
        serde_json::json!({"identityId": identity}),
    );
    assert!(list["terminals"][0].get("name").is_none());
    assert_eq!(
        rename(serde_json::json!("Closing soon"))["name"],
        "Closing soon"
    );
    assert_eq!(close(&world, id, false)["closed"], true);
    assert_eq!(
        rename(serde_json::json!("Too late"))["error"]["code"],
        "TERMINAL_NOT_FOUND"
    );
    let second = open(&mut world, &identity);
    let next_id = second["terminalId"].as_str().unwrap();
    assert_ne!(id, next_id);
    assert!(second.get("name").is_none());
    assert_eq!(close(&world, next_id, false)["closed"], true);
    end_program(&mut world, "terminal-name");
    assert!(
        world
            .run(&["rm", "--force", "terminal-name"])
            .status
            .success()
    );
}

#[test]
fn a_read_returns_the_screen_as_text_without_moving_an_attached_viewer() {
    use tmt_adapters::pty::protocol::Size;
    let mut world = World::new();
    let identity = member(&mut world, "terminal-read");
    let opened = open(&mut world, &identity);
    let id = opened["terminalId"].as_str().unwrap().to_owned();
    let read = || {
        call(
            &world,
            "terminal.read",
            serde_json::json!({"terminalId": id}),
        )
    };

    // A viewer sets its own size and types; a read must change neither.
    let mut view = View::open(&PathBuf::from(opened["socket"].as_str().unwrap()));
    let size = Size::new(73, 19).unwrap();
    view.send(&ClientMessage::Resize(size));
    while !matches!(view.next(), ServerMessage::Resized(now) if now == size) {}
    view.send(&ClientMessage::Input(
        b"printf 'BEFORE-%s\\n' READ\r".to_vec(),
    ));
    view.output_until("BEFORE-READ");

    let screen = read();
    assert_eq!(screen["terminalId"], id.as_str(), "{screen}");
    assert_eq!(
        (screen["cols"].clone(), screen["rows"].clone()),
        (73.into(), 19.into()),
        "{screen}"
    );
    let text = screen["text"]
        .as_str()
        .unwrap_or_else(|| panic!("{screen}"));
    assert!(text.lines().any(|line| line == "BEFORE-READ"), "{text}");
    // `lines()` would drop an empty last row; the text is the rows joined by newlines.
    assert_eq!(text.split('\n').count(), 19, "one line per row: {text}");
    assert!(text.split('\n').all(|line| !line.ends_with(' ')), "{text}");
    assert!(
        screen["cursor"]["row"].is_u64() && screen["cursor"]["col"].is_u64(),
        "{screen}"
    );

    // The viewer sees no resize or eviction, and its next line runs as typed: the read
    // sent no Input, Resize or TakeSole.
    view.send(&ClientMessage::Input(
        b"printf 'AFTER-%s\\n' READ\r".to_vec(),
    ));
    let mut output = String::new();
    while !output.contains("AFTER-READ") {
        match view.next() {
            ServerMessage::Output(bytes) => output.push_str(&String::from_utf8_lossy(&bytes)),
            other @ (ServerMessage::Resized(_) | ServerMessage::Evicted(_)) => {
                panic!("a read moved the viewer: {other:?}")
            }
            _ => {}
        }
    }
    let again = read();
    assert_eq!(
        (again["cols"].clone(), again["rows"].clone()),
        (73.into(), 19.into()),
        "{again}"
    );

    let invalid = call(
        &world,
        "terminal.read",
        serde_json::json!({"terminalId": "term_x"}),
    );
    assert_eq!(invalid["error"]["code"], "API_INPUT_INVALID", "{invalid}");
    assert_eq!(close(&world, &id, false)["closed"], true);
    assert_eq!(read()["error"]["code"], "TERMINAL_NOT_FOUND");
    end_program(&mut world, "terminal-read");
    assert!(
        world
            .run(&["rm", "--force", "terminal-read"])
            .status
            .success()
    );
}

#[test]
fn a_changed_member_command_target_refuses_before_running() {
    let mut world = World::new();
    let identity = member(&mut world, "command-target");
    let observed = call(
        &world,
        "terminal.command.target",
        serde_json::json!({"identityId":identity}),
    );
    assert!(observed["paneIncarnation"].is_string(), "{observed}");
    let changed = world.root.join("changed-directory");
    fs::create_dir(&changed).unwrap();
    let marker = world.root.join("command-started");
    let mut session = world
        .command(&["api", "--session"])
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .spawn()
        .unwrap();
    let mut input = session.stdin.take().unwrap();
    writeln!(input, "{}", serde_json::json!({
        "version": 1, "operation":"terminal.command.run",
        "input":{
            "target": {"kind":"member","identityId":identity,"cwd":changed,
                "bindingId":observed["bindingId"],"paneIncarnation":observed["paneIncarnation"]},
            "command":format!("printf started > '{}'", marker.display()),
        },
    })).unwrap();
    let mut line = String::new();
    BufReader::new(session.stdout.take().unwrap())
        .read_line(&mut line)
        .unwrap();
    drop(input);
    assert!(session.wait().unwrap().success());
    let result: Value = serde_json::from_str(&line).unwrap();
    assert_eq!(
        result["error"]["code"], "TERMINAL_COMMAND_TARGET_CHANGED",
        "{result}"
    );
    assert!(!marker.exists());
}

#[test]
fn a_standalone_command_streams_before_completion_and_keeps_only_its_final() {
    use std::os::{fd::OwnedFd, unix::net::UnixStream};

    let mut world = World::new();
    let (reader, writer) = UnixStream::pair().unwrap();
    reader
        .set_read_timeout(Some(Duration::from_secs(10)))
        .unwrap();
    let mut child = world
        .command(&["api", "--session"])
        .stdin(Stdio::piped())
        .stdout(Stdio::from(OwnedFd::from(writer)))
        .spawn()
        .unwrap();
    let mut input = child.stdin.take().unwrap();
    world.commands.push(Some(child));
    let mut output = BufReader::new(reader);
    let mut read = || {
        let mut line = String::new();
        assert_ne!(output.read_line(&mut line).unwrap(), 0, "expected a frame");
        serde_json::from_str::<Value>(&line).unwrap()
    };

    let request = serde_json::json!({
        "version":1,"operation":"terminal.command.run",
        "input":{
            "target":{"kind":"local","cwd":world.root},
            "command":"printf 'first\\n'; while [ ! -f release ]; do /bin/sleep 0.02; done; printf 'second\\n' >&2",
            "stream":true,
        }
    });
    writeln!(input, "{request}").unwrap();
    assert_eq!(
        read(),
        serde_json::json!({"commandOutput":{"sequence":0,"stream":"stdout","text":"first\n"}}),
        "stdout must arrive while the producer is still waiting"
    );
    fs::write(world.root.join("release"), b"").unwrap();
    assert_eq!(
        read(),
        serde_json::json!({"commandOutput":{"sequence":1,"stream":"stderr","text":"second\n"}})
    );
    let final_frame = read();
    assert_eq!(final_frame["stdout"], "first\n");
    assert_eq!(final_frame["stderr"], "second\n");
    assert_eq!(final_frame["exitCode"], 0);
    assert!(final_frame["runId"].is_string());
    assert!(final_frame.get("commandOutput").is_none());

    let wrong_keep = serde_json::json!({
        "version":1,"operation":"terminal.command.keep",
        "input":{"runId":"00000000-0000-4000-8000-000000000000","replyTag":1},
    });
    writeln!(input, "{wrong_keep}").unwrap();
    let fault = read();
    assert_eq!(fault["keepReply"]["replyTag"], 1);
    assert_eq!(
        fault["keepReply"]["resource"]["error"]["code"],
        "TERMINAL_COMMAND_RESULT_UNAVAILABLE"
    );
    let keep = serde_json::json!({
        "version":1,"operation":"terminal.command.keep",
        "input":{"runId":final_frame["runId"],"replyTag":2},
    });
    writeln!(input, "{keep}").unwrap();
    let receipt = read();
    assert_eq!(receipt["keepReply"]["replyTag"], 2);
    assert!(receipt["keepReply"]["resource"]["terminalId"].is_string());
    drop(input);
    assert!(world.finish(0).status.success());
}

#[test]
fn a_kept_command_opens_one_independent_shell_and_removes_it_with_the_result() {
    let mut world = World::new();
    let cwd = world.root.join("saved-command");
    fs::create_dir(&cwd).unwrap();
    let mut session = world
        .command(&["api", "--session"])
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .spawn()
        .unwrap();
    let mut input = session.stdin.take().unwrap();
    let mut output = BufReader::new(session.stdout.take().unwrap());
    let mut request = |operation: &str, data: Value| {
        let envelope = serde_json::json!({"version":1,"operation":operation,"input":data});
        writeln!(input, "{envelope}").unwrap();
        let mut line = String::new();
        output.read_line(&mut line).unwrap();
        let value: Value = serde_json::from_str(&line).unwrap_or_else(|_| panic!("{line:?}"));
        assert!(value.get("error").is_none(), "{operation}: {value}");
        value
    };
    let result = request(
        "terminal.command.run",
        serde_json::json!({"command":"printf result; exit 7","target":{"kind":"local","cwd":cwd}}),
    );
    assert_eq!(result["exitCode"], 7);
    assert_eq!(result["stdout"], "result");
    assert_eq!(
        call(&world, "terminal.saved.list", serde_json::json!({}))["terminals"],
        serde_json::json!([])
    );
    let saved = request(
        "terminal.command.keep",
        serde_json::json!({"runId":result["runId"]}),
    );
    drop(input);
    assert!(session.wait().unwrap().success());
    let id = &saved["terminalId"];
    let opening = serde_json::json!({"terminalId":id,"expectedRevision":saved["revision"]});
    let (first, second) = std::thread::scope(|scope| {
        let first = scope.spawn(|| call(&world, "terminal.saved.openShell", opening.clone()));
        let second = scope.spawn(|| call(&world, "terminal.saved.openShell", opening.clone()));
        (first.join().unwrap(), second.join().unwrap())
    });
    world.remember();
    let (opened, refused) = if first.get("socket").is_some() {
        (first, second)
    } else {
        (second, first)
    };
    assert_eq!(
        refused["error"]["code"], "TERMINAL_SAVED_REVISION_CONFLICT",
        "{refused}"
    );
    let socket = PathBuf::from(
        opened["socket"]
            .as_str()
            .unwrap_or_else(|| panic!("{opened}")),
    );
    assert!(socket.starts_with(support::state_dir(&world.root)));
    assert!(
        no_terminal_socket(&world),
        "the member namespace is untouched"
    );
    assert_eq!(
        world.json(&["ls", "--json"])["identities"],
        serde_json::json!([])
    );
    let mut view = View::open(&socket);
    view.send(&ClientMessage::Input(
        b"pwd > shell-cwd; printf 'SHELL-%s\\n' READY\r".to_vec(),
    ));
    view.output_until("SHELL-READY");
    assert_eq!(
        PathBuf::from(fs::read_to_string(cwd.join("shell-cwd")).unwrap().trim())
            .canonicalize()
            .unwrap(),
        cwd.canonicalize().unwrap(),
    );
    drop(view);

    let current = serde_json::json!({"terminalId":id,"expectedRevision":opened["revision"]});
    assert_eq!(
        call(&world, "terminal.saved.openShell", current.clone()),
        opened
    );
    let mut view = View::open(&socket);
    view.send(&ClientMessage::Input(b"/bin/sleep 60\r".to_vec()));
    let pty = socket.parent().unwrap();
    let shell_id = opened["shellId"].as_str().unwrap();
    let mut control = Connection::connect(pty, shell_id).unwrap();
    let deadline = Instant::now() + WAIT;
    loop {
        use tmt_adapters::pty::protocol::{Control, ControlReply};
        if matches!(
            control.control(Control::Terminal, WAIT).unwrap(),
            ControlReply::Terminal { busy: true, .. }
        ) {
            break;
        }
        assert!(
            Instant::now() < deadline,
            "the saved shell never became busy"
        );
        std::thread::sleep(Duration::from_millis(20));
    }
    let busy = call(&world, "terminal.saved.remove", current.clone());
    assert_eq!(busy["error"]["code"], "TERMINAL_SAVED_SHELL_BUSY", "{busy}");
    assert!(socket.exists());
    drop(view);
    drop(control);
    let loaded = call(
        &world,
        "terminal.saved.get",
        serde_json::json!({"terminalId":id}),
    );
    assert_eq!(loaded["stdout"], "result");
    assert_eq!(loaded["exitCode"], 7);
    assert_eq!(
        call(
            &world,
            "terminal.saved.remove",
            serde_json::json!({
                "terminalId":id, "expectedRevision":opened["revision"], "force":true,
            })
        ),
        serde_json::json!({"removed":true})
    );
    assert!(!socket.exists());
    assert_eq!(
        call(
            &world,
            "terminal.saved.get",
            serde_json::json!({"terminalId":id})
        )["error"]["code"],
        "TERMINAL_SAVED_NOT_FOUND"
    );
}

#[test]
fn a_member_opens_lists_types_into_and_closes_its_own_terminals() {
    let mut world = World::new();
    let identity = member(&mut world, "owner");
    let other = member(&mut world, "other");
    let rows_before = world.json(&["ls", "--json"])["identities"]
        .as_array()
        .unwrap()
        .len();

    let opened = open(&mut world, &identity);
    assert_eq!(opened["identityId"], identity.as_str(), "{opened}");
    let terminal = opened["terminalId"].as_str().unwrap().to_owned();
    assert!(terminal.starts_with("term_"), "{opened}");
    assert_eq!(opened["pane"], terminal.as_str());
    let socket = PathBuf::from(opened["socket"].as_str().unwrap());
    assert!(socket.is_absolute() && socket.exists(), "{opened}");
    assert!(
        opened["directory"]
            .as_str()
            .is_some_and(|d| d.starts_with('/')),
        "{opened}"
    );

    // A new-terminal Run uses exactly open -> run, before any view or manual input.
    let fresh = world.root.join("fresh-command");
    let submitted = call(
        &world,
        "terminal.run",
        serde_json::json!({"identityId":identity,"terminalId":terminal,"command":format!("printf '%s' 'fresh command' > '{}'", fresh.display())}),
    );
    assert_eq!(submitted["submitted"], true, "{submitted}");
    let deadline = Instant::now() + WAIT;
    while std::fs::read_to_string(&fresh).unwrap_or_default() != "fresh command" {
        assert!(
            Instant::now() < deadline,
            "the fresh shell did not run the command"
        );
        std::thread::sleep(Duration::from_millis(10));
    }

    // Each call is a new process, as after an Ops board restart: the terminal is found again,
    // only under its own member.
    assert_eq!(listed(&world, &identity), std::slice::from_ref(&terminal));
    assert!(listed(&world, &other).is_empty());
    // The batch form lists every bound member from one scan and leaves an unknown id out
    // (#6301).
    let unknown = "99999999-9999-4999-8999-999999999999";
    let batch = call(
        &world,
        "terminal.list",
        serde_json::json!({"identityIds": [identity, other, unknown]}),
    );
    let mut lists: Vec<(String, usize)> = batch["lists"]
        .as_array()
        .unwrap_or_else(|| panic!("{batch}"))
        .iter()
        .map(|entry| {
            (
                entry["identityId"].as_str().unwrap().to_owned(),
                entry["terminals"].as_array().unwrap().len(),
            )
        })
        .collect();
    lists.sort();
    let mut expected = vec![(identity.clone(), 1), (other.clone(), 0)];
    expected.sort();
    assert_eq!(lists, expected, "{batch}");
    // The world has no `SHELL`, so the terminal runs `/bin/sh`; at its prompt no
    // program is named (#6112).
    let idle = call(
        &world,
        "terminal.list",
        serde_json::json!({"identityId": identity}),
    );
    assert_eq!(idle["terminals"][0]["shell"], "sh", "{idle}");
    assert!(idle["terminals"][0].get("program").is_none(), "{idle}");

    // The stream is the member stream protocol; a shell inside is not the member.
    let mut view = View::open(&socket);
    let whoami = world.root.join("whoami.json");
    let typed = format!(
        "'{}' whoami --json > '{}' 2>&1; printf 'WHO-%s\\n' DONE\r",
        env!("CARGO_BIN_EXE_tmt"),
        whoami.display()
    );
    view.send(&ClientMessage::Input(typed.into_bytes()));
    // The echoed command line spells `WHO-%s`; only the printed answer says `WHO-DONE`.
    view.output_until("WHO-DONE");
    let who = fs::read_to_string(&whoami).unwrap();
    assert!(
        !who.contains("\"owner\""),
        "the terminal is not the member: {who}"
    );

    // The public command owner refuses another member and hidden/multiline input without
    // typing anything, then submits the exact quoted command once to the selected shell.
    let ran = world.root.join("command-result");
    let command = format!(
        "printf '%s' 'one quoted value' > '{}'; printf 'RUN-%s\\n' DONE",
        ran.display()
    );
    let request = |id: &str, command: &str| serde_json::json!({"identityId": id, "terminalId": terminal, "command": command});
    let refused = call(&world, "terminal.run", request(&other, &command));
    assert_eq!(refused["error"]["code"], "TERMINAL_STALE", "{refused}");
    assert!(!ran.exists());
    let invalid = call(
        &world,
        "terminal.run",
        request(&identity, &(command.clone() + "\r")),
    );
    assert_eq!(invalid["error"]["code"], "API_INPUT_INVALID", "{invalid}");
    assert!(!ran.exists());
    let submitted = call(&world, "terminal.run", request(&identity, &command));
    assert_eq!(
        submitted,
        serde_json::json!({"identityId": identity, "terminalId": terminal, "submitted": true})
    );
    view.output_until("RUN-DONE");
    assert_eq!(fs::read_to_string(&ran).unwrap(), "one quoted value");

    // Never a pane, binding or Talk target.
    let rows = world.json(&["ls", "--json"]);
    assert_eq!(rows["identities"].as_array().unwrap().len(), rows_before);
    assert!(!rows.to_string().contains(&terminal), "{rows}");
    let talked = world.run(&["talk", &terminal, "hello", "--detach", "--json"]);
    assert!(!talked.status.success(), "{talked:?}");
    assert!(
        String::from_utf8_lossy(&talked.stdout).contains("NAME_NOT_FOUND"),
        "{talked:?}"
    );

    // A running program makes it busy; closing then needs force.
    view.send(&ClientMessage::Input(b"/bin/sleep 60\r".to_vec()));
    let deadline = Instant::now() + WAIT;
    loop {
        let terminals = call(
            &world,
            "terminal.list",
            serde_json::json!({"identityId": identity}),
        );
        // The job holds the terminal from the shell's fork until `sleep` is exec'd, so
        // its name is awaited too.
        if terminals["terminals"][0]["busy"] == true
            && terminals["terminals"][0]["program"] == "sleep"
        {
            assert_eq!(terminals["terminals"][0]["shell"], "sh", "{terminals}");
            break;
        }
        assert!(Instant::now() < deadline, "never busy: {terminals}");
        std::thread::sleep(Duration::from_millis(50));
    }
    let refused_run = call(
        &world,
        "terminal.run",
        serde_json::json!({"identityId": identity, "terminalId": terminal, "command": format!("printf bad > '{}'", ran.display())}),
    );
    assert_eq!(
        refused_run["error"]["code"], "TERMINAL_BUSY",
        "{refused_run}"
    );
    assert_eq!(fs::read_to_string(&ran).unwrap(), "one quoted value");
    let refused = close(&world, &terminal, false);
    assert_eq!(refused["error"]["code"], "TERMINAL_BUSY", "{refused}");
    assert!(socket.exists(), "a refused close leaves it running");
    let closed = close(&world, &terminal, true);
    assert_eq!(
        closed,
        serde_json::json!({"terminalId": terminal, "closed": true})
    );
    assert!(!socket.exists());
    loop {
        match view.next() {
            ServerMessage::Exited(_) => break,
            ServerMessage::Output(_) | ServerMessage::Resized(_) => {}
            other => panic!("expected the hang-up: {other:?}"),
        }
    }
    let again = close(&world, &terminal, true);
    assert_eq!(again["error"]["code"], "TERMINAL_NOT_FOUND", "{again}");
    assert!(listed(&world, &identity).is_empty());

    // At most eight per member.
    for _ in 0..8 {
        let opened = open(&mut world, &identity);
        assert!(opened["terminalId"].is_string(), "{opened}");
    }
    let ninth = open(&mut world, &identity);
    assert_eq!(ninth["error"]["code"], "TERMINAL_LIMIT", "{ninth}");
    assert_eq!(listed(&world, &identity).len(), 8);

    // Removing the member through the API closes all of them, all at once.
    end_program(&mut world, "owner");
    let removed = call(
        &world,
        "identity.remove",
        serde_json::json!({"identityId": identity, "expectedName": "owner"}),
    );
    assert_eq!(removed["outcome"], "removed", "{removed}");
    assert!(removed.get("terminalsLeft").is_none(), "{removed}");
    assert!(no_terminal_socket(&world), "no terminal socket is left");
    assert!(world.clean());
}

#[test]
fn removing_a_member_or_losing_its_supervisor_ends_its_terminals() {
    let mut world = World::new();
    let removed = member(&mut world, "removed");
    let lost = member(&mut world, "lost");
    let gone = open(&mut world, &removed);
    let orphan = open(&mut world, &lost);
    let gone = PathBuf::from(gone["socket"].as_str().unwrap());
    let orphan = PathBuf::from(orphan["socket"].as_str().unwrap());

    end_program(&mut world, "removed");
    let result = world.run(&["rm", "removed", "--force", "--json"]);
    assert!(result.status.success(), "{result:?}");
    let document: Value = serde_json::from_slice(&result.stdout).unwrap();
    assert!(document.get("terminalsLeft").is_none(), "{document}");
    assert!(!gone.exists(), "rm closed the terminal");

    // A member supervisor that dies takes its terminals with it.
    let listed = world.json(&["ls", "--json"]);
    let pane = listed["identities"]
        .as_array()
        .unwrap()
        .iter()
        .find(|row| row["name"] == "lost")
        .unwrap()["pane"]
        .as_str()
        .unwrap()
        .to_owned();
    let ControlReply::State { supervisor_pid, .. } =
        Connection::connect(&support::state_dir(&world.root).join("pty"), &pane)
            .unwrap()
            .control(Control::Inspect, WAIT)
            .unwrap()
    else {
        panic!("supervisor evidence")
    };
    kill(Pid::from_raw(supervisor_pid as i32), Signal::SIGKILL).unwrap();
    let deadline = Instant::now() + WAIT;
    while orphan.exists() {
        assert!(
            Instant::now() < deadline,
            "the orphaned terminal kept running"
        );
        std::thread::sleep(Duration::from_millis(50));
    }
    assert!(world.clean());
}

fn stop_started_member(ignore_quit: bool) -> (World, Vec<String>) {
    let mut world = World::new();
    let provider = super::e2e::replying_provider(&mut world);
    if ignore_quit {
        fs::write(world.root.join("alpha.ignore-quit"), b"").unwrap();
    }
    let started = world.run(&[
        "run",
        "--no-channel",
        "--save",
        "alpha",
        provider.to_str().unwrap(),
    ]);
    assert!(started.status.success(), "{started:?}");
    record_provider_session(&world, None, super::e2e::SESSION);
    world.remember();
    let stopped = world.run(&["stop", "alpha"]);
    assert!(stopped.status.success(), "{stopped:?}");
    let lines = fs::read_to_string(world.root.join("alpha.lines"))
        .unwrap_or_default()
        .lines()
        .map(str::to_owned)
        .collect();
    (world, lines)
}

#[test]
fn stop_types_the_agents_own_quit_on_the_built_in_host() {
    let (mut world, lines) = stop_started_member(false);
    // Escape, /exit and Enter reached the agent as one typed line; it quit by itself.
    assert_eq!(
        lines.last().map(String::as_str),
        Some("\u{1b}/exit"),
        "{lines:?}"
    );
    assert!(world.clean());
}

#[test]
fn stop_falls_back_to_term_when_the_agent_ignores_its_quit() {
    let (mut world, lines) = stop_started_member(true);
    assert_eq!(
        lines.last().map(String::as_str),
        Some("\u{1b}/exit"),
        "{lines:?}"
    );
    assert!(world.clean());
}

#[test]
fn stopping_a_member_with_close_closes_its_terminals() {
    let mut world = World::new();
    let provider = super::e2e::replying_provider(&mut world);
    let started = world.run(&[
        "run",
        "--no-channel",
        "--save",
        "alpha",
        provider.to_str().unwrap(),
    ]);
    assert!(started.status.success(), "{started:?}");
    // A recorded session is what lets `tmt stop` prove the agent.
    let (identity, _, _) = record_provider_session(&world, None, super::e2e::SESSION);
    world.remember();
    for _ in 0..2 {
        let opened = open(&mut world, &identity);
        assert!(opened["terminalId"].is_string(), "{opened}");
    }
    let stopped = world.json(&["stop", "alpha", "--close", "--json"]);
    assert_eq!(stopped["pane"], "closed", "{stopped}");
    assert!(stopped.get("terminalsLeft").is_none(), "{stopped}");
    assert!(
        no_terminal_socket(&world),
        "stop --close closed every terminal"
    );
    assert!(world.clean());
}
