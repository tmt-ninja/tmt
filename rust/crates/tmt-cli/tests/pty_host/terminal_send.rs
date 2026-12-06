//! `tmt terminal send` on the built-in host (#7184): run from an agent's own pane, the owner's
//! line types at once, and any other agent's line waits for the person's Allow (typed once)
//! or Deny (nothing typed), with the outcome as the request's final.
use super::member_terminals::{call, open};
use super::*;

/// A saved member whose program is a shell reading the commands typed into its pane.
fn shell_member(world: &mut World, name: &str) -> (String, String) {
    let started = world.run(&["run", "--no-channel", "--save", name, "sh"]);
    assert!(started.status.success(), "{started:?}");
    let listed = world.json(&["ls", "--json"]);
    let row = listed["identities"]
        .as_array()
        .unwrap()
        .iter()
        .find(|row| row["name"] == name)
        .expect("the member is listed")
        .clone();
    (
        row["id"].as_str().unwrap().to_owned(),
        row["pane"].as_str().unwrap().to_owned(),
    )
}

/// Runs `tmt terminal send` inside `pane`, as that member, and returns its JSON answer.
fn send_from(world: &World, pane: &str, terminal: &str, line: &str, tag: &str) -> Value {
    let out = world.root.join(format!("send-{tag}.json"));
    let typed = format!(
        "'{}' terminal send 'tmt/terminal/{terminal}' '{line}' --json > '{}' 2>&1\r",
        env!("CARGO_BIN_EXE_tmt"),
        out.display()
    );
    Connection::connect(&support::state_dir(&world.root).join("pty"), pane)
        .unwrap()
        .input(typed.as_bytes())
        .unwrap();
    let deadline = Instant::now() + WAIT;
    loop {
        if let Ok(text) = fs::read_to_string(&out)
            && let Ok(value) = serde_json::from_str::<Value>(&text)
        {
            return value;
        }
        assert!(
            Instant::now() < deadline,
            "tmt terminal send did not answer"
        );
        std::thread::sleep(Duration::from_millis(20));
    }
}

fn wait_for(path: &std::path::Path, expected: &str) {
    let deadline = Instant::now() + WAIT;
    while fs::read_to_string(path).unwrap_or_default() != expected {
        assert!(
            Instant::now() < deadline,
            "{} never read {expected:?}",
            path.display()
        );
        std::thread::sleep(Duration::from_millis(10));
    }
}

fn detail(world: &World, request: &str) -> Value {
    call(
        world,
        "requests.show",
        serde_json::json!({"requestId": request}),
    )
}

#[test]
fn the_owner_types_directly_and_another_agent_waits_for_allow_or_deny() {
    let mut world = World::new();
    let person = call(&world, "user.identity", serde_json::json!({}));
    let person = person["identityId"]
        .as_str()
        .unwrap_or_else(|| panic!("{person}"))
        .to_owned();
    let (owner, owner_pane) = shell_member(&mut world, "owner");
    let (worker, worker_pane) = shell_member(&mut world, "worker");
    let terminal = open(&mut world, &owner)["terminalId"]
        .as_str()
        .unwrap()
        .to_owned();

    // The owning member's line types at once.
    let own = world.root.join("own");
    let direct = send_from(
        &world,
        &owner_pane,
        &terminal,
        &format!("printf own >> {}", own.display()),
        "own",
    );
    assert_eq!(direct["state"], "typed", "{direct}");
    wait_for(&own, "own");

    // Another agent's line waits, as a request from it to the person.
    let allowed = world.root.join("allowed");
    let pending = send_from(
        &world,
        &worker_pane,
        &terminal,
        &format!("printf once >> {}", allowed.display()),
        "allow",
    );
    assert_eq!(pending["state"], "pending", "{pending}");
    let send = pending["sendId"].as_str().unwrap().to_owned();
    let listed = call(&world, "terminalSends.list", serde_json::json!({}));
    let row = &listed["sends"][0];
    assert_eq!(
        (
            &row["sendId"],
            &row["member"],
            &row["sender"],
            &row["terminal"],
            &row["state"]
        ),
        (
            &Value::from(send.as_str()),
            &Value::from("owner"),
            &Value::from("worker"),
            &Value::from("Terminal 1"),
            &Value::from("pending")
        ),
        "{listed}"
    );
    let shown = detail(&world, &send);
    assert_eq!(shown["recipientId"], person.as_str(), "{shown}");
    assert_eq!(shown["sender"]["identityId"], worker.as_str(), "{shown}");
    assert_eq!(shown["terminalSend"]["state"], "pending", "{shown}");
    assert!(!allowed.exists(), "nothing types before Allow");

    // Allow types it once; a second answer, on any device, is refused.
    let answered = call(
        &world,
        "terminalSends.answer",
        serde_json::json!({"sendId": send, "allow": true, "via": "phone"}),
    );
    assert_eq!(answered["state"], "typed", "{answered}");
    assert_eq!(answered["answeredVia"], "phone", "{answered}");
    wait_for(&allowed, "once");
    let again = call(
        &world,
        "terminalSends.answer",
        serde_json::json!({"sendId": send, "allow": true}),
    );
    assert_eq!(again["error"]["code"], "TERMINAL_SEND_NOT_OPEN", "{again}");
    let shown = detail(&world, &send);
    assert_eq!(shown["terminalSend"]["state"], "typed", "{shown}");
    assert_eq!(
        shown["final"]["response"], "Allowed: the line was typed into owner › Terminal 1.",
        "{shown}"
    );

    // Deny types nothing.
    let denied = world.root.join("denied");
    // One line a second per sender and terminal: a send inside the window stores nothing.
    let mut attempt = 0;
    let pending = loop {
        attempt += 1;
        let answer = send_from(
            &world,
            &worker_pane,
            &terminal,
            &format!("printf no >> {}", denied.display()),
            &format!("deny-{attempt}"),
        );
        if answer["error"]["code"] != "TERMINAL_SEND_RATE" {
            break answer;
        }
        assert!(attempt < 50, "the rate window never passed");
        std::thread::sleep(Duration::from_millis(100));
    };
    let send = pending["sendId"]
        .as_str()
        .unwrap_or_else(|| panic!("{pending}"))
        .to_owned();
    let answered = call(
        &world,
        "terminalSends.answer",
        serde_json::json!({"sendId": send, "allow": false}),
    );
    assert_eq!(answered["state"], "denied", "{answered}");
    assert_eq!(
        detail(&world, &send)["final"]["response"],
        "Denied: nothing was typed."
    );
    // Settled lines stay listed with how they ended, so every open card can show it.
    let listed = call(&world, "terminalSends.list", serde_json::json!({}));
    let states: Vec<(&str, &str)> = listed["sends"]
        .as_array()
        .unwrap()
        .iter()
        .map(|send| {
            (
                send["state"].as_str().unwrap(),
                send["answeredVia"].as_str().unwrap_or(""),
            )
        })
        .collect();
    assert_eq!(states, [("typed", "phone"), ("denied", "")], "{listed}");
    // The board's Talk thread keeps settled sends from this exact sender-scoped query
    // (tmt-ops `terminal_send::read`), so a real Core must accept and answer it.
    let thread = call(
        &world,
        "requests.list",
        serde_json::json!({
            "view": "results", "originatorId": worker, "recipientId": person, "limit": 50,
        }),
    );
    let settled: Vec<&str> = thread["items"]
        .as_array()
        .unwrap_or_else(|| panic!("{thread}"))
        .iter()
        .filter_map(|item| item["terminalSend"]["state"].as_str())
        .collect();
    assert_eq!(settled.len(), 2, "{thread}");
    assert!(
        settled.contains(&"typed") && settled.contains(&"denied"),
        "{thread}"
    );
    // A waiting or just-settled send carries what the card needs to place it.
    let open = &listed["sends"][0];
    assert_eq!(open["senderId"], worker.as_str(), "{listed}");
    assert!(open["createdAtMs"].as_u64().is_some(), "{listed}");
    // The allowed line ran exactly once.
    std::thread::sleep(Duration::from_millis(200));
    assert_eq!(fs::read_to_string(&allowed).unwrap(), "once");
    assert!(!denied.exists());
    assert!(world.clean());
}
