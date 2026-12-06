//! `tmt driver install|ls|rm` end to end (#570 slice 6): a shell-script
//! driver in a disposable home. A driver is approved only with consent:
//! `--yes`, or an answer on a terminal (typescript/test/e2e covers the
//! question); anything refused leaves the registry untouched.
#![cfg(unix)]
// This fixture uses only the shared private command environment.
#[allow(dead_code)]
mod support;

use serde_json::Value;
use std::{
    fs,
    os::unix::fs::PermissionsExt,
    path::{Path, PathBuf},
    process::{Command, Output, Stdio},
};

/// Answers `capabilities` from the file beside it.
const DRIVER: &str = r#"#!/bin/sh
cat "$(dirname "$0")/capabilities"
"#;

fn capabilities(name: &str, prefix: &str, target: &str) -> String {
    format!(
        r#"{{"ok":{{"protocols":[1],"kind":"host","name":"{name}","version":"0.0.0-test","ops":["caller","server","snapshot","publish","clear"],"paneId":{{"prefix":"{prefix}"}},"target":"{target}","callerEnv":["FAKE_PANE_ID"]}}}}"#
    )
}

/// `capabilities` plus the `launch` template the driver publishes (#4580).
fn capabilities_with_launch(name: &str, prefix: &str, target: &str, launch: &[&str]) -> String {
    let mut value: Value = serde_json::from_str(&capabilities(name, prefix, target)).unwrap();
    value["ok"]["launch"] = serde_json::json!(launch);
    value.to_string()
}

struct Fixture {
    root: PathBuf,
}

impl Fixture {
    fn new(name: &str) -> Self {
        let root =
            std::env::temp_dir().join(format!("tmt-driver-cmd-{}-{name}", std::process::id()));
        let _ = fs::remove_dir_all(&root);
        for dir in ["home", "xdg", "state", "tmux"] {
            fs::create_dir_all(root.join(dir)).unwrap();
        }
        Self { root }
    }

    /// A driver executable in its own directory, declaring `capabilities`.
    fn driver(&self, dir: &str, capabilities: &str) -> PathBuf {
        let dir = self.root.join(dir);
        fs::create_dir_all(&dir).unwrap();
        fs::set_permissions(&dir, fs::Permissions::from_mode(0o755)).unwrap();
        let driver = dir.join("tmt-driver");
        fs::write(&driver, DRIVER).unwrap();
        fs::set_permissions(&driver, fs::Permissions::from_mode(0o755)).unwrap();
        fs::write(dir.join("capabilities"), capabilities).unwrap();
        driver
    }

    fn registry(&self) -> PathBuf {
        self.root.join("state/drivers.json")
    }

    fn tmt(&self, args: &[&str]) -> Output {
        self.tmt_with(args, &[])
    }

    fn tmt_with(&self, args: &[&str], env: &[(&str, &str)]) -> Output {
        support::command(&self.root, args)
            .envs(env.iter().copied())
            .env("TMT_HOME", self.root.join("state"))
            .env("XDG_CONFIG_HOME", self.root.join("xdg"))
            .env("TMUX_TMPDIR", self.root.join("tmux"))
            .env("PATH", "/usr/bin:/bin:/usr/sbin:/sbin")
            .env("LANG", "en_US.UTF-8")
            .current_dir(&self.root)
            .stdin(Stdio::null())
            .output()
            .unwrap()
    }

    fn json(&self, args: &[&str]) -> (i32, Value) {
        // JSON answers and JSON errors both print on stdout.
        let output = self.tmt(args);
        let value = serde_json::from_slice(&output.stdout)
            .unwrap_or_else(|_| panic!("tmt {args:?}: {output:?}"));
        (output.status.code().unwrap(), value)
    }
}

impl Drop for Fixture {
    fn drop(&mut self) {
        let _ = fs::remove_dir_all(&self.root);
    }
}

fn text(bytes: &[u8]) -> String {
    String::from_utf8_lossy(bytes).into_owned()
}

/// Everything a human run printed, on either stream. The style layer ends a
/// status or error line without a period.
fn printed(output: &Output) -> String {
    text(&output.stdout) + &text(&output.stderr)
}

fn path(value: &Path) -> &str {
    value.to_str().unwrap()
}

#[test]
fn yes_approves_after_showing_what_the_driver_declares() {
    let fixture = Fixture::new("yes");
    let driver = fixture.driver("fake", &capabilities("fake", "fake-", "f{n}"));
    let output = fixture.tmt(&["driver", "install", path(&driver), "--yes"]);
    assert!(output.status.success(), "{output:?}");
    let stdout = text(&output.stdout);
    let canonical = fs::canonicalize(&driver).unwrap();
    for line in [
        "Host driver fake".to_owned(),
        "  version     0.0.0-test".to_owned(),
        "  protocol    1".to_owned(),
        format!("  executable  {}", canonical.display()),
        "  operations  caller, server, snapshot, publish, clear".to_owned(),
        "  reads       FAKE_PANE_ID".to_owned(),
        "TMT will run this program for these operations whenever it works with fake panes."
            .to_owned(),
        "Approved host driver fake. Remove it with: tmt driver rm fake".to_owned(),
    ] {
        assert!(stdout.contains(&line), "missing {line:?} in:\n{stdout}");
    }
    assert!(!stdout.contains("[y/N]"));
    let (code, listed) = fixture.json(&["driver", "ls", "--json"]);
    assert_eq!(code, 0);
    assert_eq!(listed["drivers"][0]["name"], "fake");
    assert_eq!(listed["drivers"][0]["state"], "ok");
    assert_eq!(listed["drivers"][0]["path"], path(&canonical));
}

#[test]
fn without_yes_and_a_terminal_nothing_is_approved() {
    let fixture = Fixture::new("refuse");
    let driver = fixture.driver("fake", &capabilities("fake", "fake-", "f{n}"));
    let output = fixture.tmt(&["driver", "install", path(&driver)]);
    assert_eq!(output.status.code(), Some(1), "{output:?}");
    assert!(
        printed(&output)
            .contains("Approving host driver fake requires explicit --yes; nothing changed")
    );
    // The user still sees what they would approve.
    assert!(text(&output.stdout).contains("  sha256      "));
    let (code, refused) = fixture.json(&["driver", "install", path(&driver), "--json"]);
    assert_eq!(code, 1);
    assert_eq!(refused["error"]["code"], "DRIVER_CONSENT_REQUIRED");
    assert!(!fixture.registry().exists());
}

#[test]
fn json_approval_reports_the_record() {
    let fixture = Fixture::new("json");
    let driver = fixture.driver("fake", &capabilities("fake", "fake-", "f{n}"));
    let (code, approved) = fixture.json(&["driver", "install", path(&driver), "--yes", "--json"]);
    assert_eq!(code, 0);
    let record = &approved["approved"];
    assert_eq!(record["name"], "fake");
    assert_eq!(record["protocol"], 1);
    assert_eq!(record["callerEnv"], serde_json::json!(["FAKE_PANE_ID"]));
    assert_eq!(record["sha256"].as_str().unwrap().len(), 64);
    assert!(record["approvedAtMs"].as_u64().unwrap() > 0);
}

#[test]
fn a_refused_driver_is_refused_before_any_question() {
    let fixture = Fixture::new("refused");
    let not_driver = fixture.driver("broken", "not json");
    // A built-in host's name: refused even with consent.
    let builtin = fixture.driver("builtin", &capabilities("tmux", "tm-", "t{n}"));
    let unsafe_driver = fixture.driver("open", &capabilities("open", "open-", "o{n}"));
    fs::set_permissions(&unsafe_driver, fs::Permissions::from_mode(0o777)).unwrap();
    for (driver, code) in [
        (&not_driver, "DRIVER_REFUSED"),
        (&builtin, "DRIVER_REFUSED"),
        (&unsafe_driver, "DRIVER_UNSAFE"),
    ] {
        let output = fixture.tmt(&["driver", "install", path(driver)]);
        assert_eq!(output.status.code(), Some(1), "{output:?}");
        assert!(!text(&output.stdout).contains("Host driver"), "{output:?}");
        let (_, refused) = fixture.json(&["driver", "install", path(driver), "--yes", "--json"]);
        assert_eq!(refused["error"]["code"], code, "{driver:?}");
    }
    assert!(!fixture.registry().exists());
}

#[test]
fn ls_shows_a_changed_or_missing_driver_with_its_fix() {
    let fixture = Fixture::new("ls");
    assert_eq!(
        text(&fixture.tmt(&["driver", "ls"]).stdout).trim(),
        "No host drivers are approved."
    );
    let changed = fixture.driver("changed", &capabilities("changed", "ch-", "c{n}"));
    let missing = fixture.driver("missing", &capabilities("missing", "mi-", "m{n}"));
    for driver in [&changed, &missing] {
        assert!(
            fixture
                .tmt(&["driver", "install", path(driver), "--yes"])
                .status
                .success()
        );
    }
    let mut script = fs::read_to_string(&changed).unwrap();
    script.push_str("# edited after approval\n");
    fs::write(&changed, script).unwrap();
    fs::remove_file(&missing).unwrap();
    let (_, listed) = fixture.json(&["driver", "ls", "--json"]);
    let states: Vec<(&str, &str)> = listed["drivers"]
        .as_array()
        .unwrap()
        .iter()
        .map(|driver| {
            (
                driver["name"].as_str().unwrap(),
                driver["state"].as_str().unwrap(),
            )
        })
        .collect();
    assert_eq!(states, [("changed", "changed"), ("missing", "missing")]);
    // One section, a state mark per row, and re-approval as the row's action.
    let human = text(&fixture.tmt(&["driver", "ls"]).stdout);
    let lines: Vec<&str> = human.lines().collect();
    assert_eq!(lines[0], "HOST DRIVERS 2", "{human}");
    for (line, (mark, state, driver)) in lines[1..]
        .iter()
        .zip([("✕", "changed", &changed), ("○", "missing", &missing)])
    {
        let canonical = fs::canonicalize(driver.parent().unwrap())
            .unwrap()
            .join("tmt-driver");
        let words: Vec<&str> = line.split_whitespace().collect();
        assert_eq!(words[0], mark, "{line}");
        assert_eq!(words[3], state, "{line}");
        assert!(
            line.ends_with(&format!("tmt driver install {}", canonical.display())),
            "{line}"
        );
    }
    // A set locale that is not UTF-8 draws each mark as its ASCII form.
    for locale in ["C", "en_US.ISO-8859-1"] {
        let ascii = text(
            &fixture
                .tmt_with(&["driver", "ls"], &[("LC_ALL", locale)])
                .stdout,
        );
        let marks: Vec<&str> = ascii
            .lines()
            .skip(1)
            .take(2)
            .filter_map(|line| line.split_whitespace().next())
            .collect();
        assert_eq!(marks, ["x", "o"], "{locale}: {ascii}");
    }
}

#[test]
fn rm_withdraws_an_approval_without_asking() {
    let fixture = Fixture::new("rm");
    let driver = fixture.driver("fake", &capabilities("fake", "fake-", "f{n}"));
    assert!(
        fixture
            .tmt(&["driver", "install", path(&driver), "--yes"])
            .status
            .success()
    );
    let output = fixture.tmt(&["driver", "rm", "fake"]);
    assert!(output.status.success(), "{output:?}");
    assert!(printed(&output).contains(
        "Removed host driver fake. Its bindings stay stored and read as unavailable until it is approved again"
    ));
    let (_, listed) = fixture.json(&["driver", "ls", "--json"]);
    assert_eq!(listed["drivers"], serde_json::json!([]));
    let output = fixture.tmt(&["driver", "rm", "fake"]);
    assert_eq!(output.status.code(), Some(1));
    assert!(printed(&output).contains("No host driver named fake is approved"));
    let (code, missing) = fixture.json(&["driver", "rm", "fake", "--json"]);
    assert_eq!(code, 1);
    assert_eq!(missing["error"]["code"], "DRIVER_NOT_FOUND");
}

/// Approval waits past the protocol's one-second `capabilities` bound, so a
/// driver slow to start on a busy machine isn't refused as "not a driver".
#[test]
fn a_driver_slow_to_start_is_still_approved() {
    let fixture = Fixture::new("slow");
    let driver = fixture.driver("slow", &capabilities("slow", "slow-", "s{n}"));
    fs::write(
        &driver,
        "#!/bin/sh\nsleep 1.5\ncat \"$(dirname \"$0\")/capabilities\"\n",
    )
    .unwrap();
    let output = fixture.tmt(&["driver", "install", path(&driver), "--yes"]);
    assert!(output.status.success(), "{output:?}");
}

/// A first-party driver ships with a managed native installation; a dev
/// build has none, and says how to approve an executable instead.
#[test]
fn a_first_party_name_outside_a_managed_install_is_refused_with_the_path_form() {
    let fixture = Fixture::new("first-party");
    let (code, refused) = fixture.json(&["driver", "install", "herdr", "--yes", "--json"]);
    assert_eq!(code, 1);
    assert_eq!(refused["error"]["code"], "DRIVER_REFUSED");
    let message = refused["error"]["message"].as_str().unwrap();
    assert!(
        message.contains("ships only with a managed native installation")
            && message.contains("tmt driver install <path>"),
        "{message}"
    );
    assert!(!fixture.registry().exists());
}

const HERDR_HINT: &str = "Herdr panes need the Herdr driver: tmt driver install herdr";

#[test]
fn a_herdr_pane_without_its_driver_gets_the_hint_once_a_day() {
    let fixture = Fixture::new("hint");
    let pane = |id: &'static str| [("HERDR_PANE_ID", id), ("HERDR_SOCKET_PATH", "/tmp/h.sock")];
    let plain = fixture.tmt(&["whoami"]);
    let first = fixture.tmt_with(&["whoami"], &pane("w1:p1"));
    // The command's own result is unchanged; the hint follows it.
    assert_eq!(first.status.code(), plain.status.code(), "{first:?}");
    assert_eq!(first.stdout, plain.stdout);
    let stderr = text(&first.stderr);
    assert!(stderr.starts_with(&text(&plain.stderr)), "{stderr}");
    assert_eq!(stderr.matches(HERDR_HINT).count(), 1, "{stderr}");
    // Once a day for each pane.
    let again = fixture.tmt_with(&["whoami"], &pane("w1:p1"));
    assert_eq!(again.stderr, plain.stderr);
    let other = fixture.tmt_with(&["whoami"], &pane("w1:p2"));
    assert!(text(&other.stderr).contains(HERDR_HINT), "{other:?}");
    // Off, machine output and driver management never show it.
    for (args, env) in [
        (&["whoami"][..], &[("TMT_HINTS", "off")][..]),
        (&["whoami", "--json"][..], &[][..]),
        (&["driver", "ls"][..], &[][..]),
    ] {
        let mut env = env.to_vec();
        env.extend(pane("w2:p1"));
        let output = fixture.tmt_with(args, &env);
        assert!(
            !printed(&output).contains(HERDR_HINT),
            "{args:?}: {output:?}"
        );
    }
    assert!(
        text(&fixture.tmt_with(&["whoami"], &pane("w2:p1")).stderr).contains(HERDR_HINT),
        "still due after the silenced runs"
    );
}

#[test]
fn an_approved_herdr_driver_silences_the_hint() {
    let fixture = Fixture::new("hint-approved");
    let driver = fixture.driver("herdr", &capabilities("herdr", "term_", "w{n}:p{n}"));
    let approved = fixture.tmt(&["driver", "install", path(&driver), "--yes"]);
    assert!(approved.status.success(), "{approved:?}");
    let output = fixture.tmt_with(
        &["whoami"],
        &[
            ("HERDR_PANE_ID", "w1:p1"),
            ("HERDR_SOCKET_PATH", "/tmp/h.sock"),
        ],
    );
    assert!(!printed(&output).contains(HERDR_HINT), "{output:?}");
}

/// A dev build ships no Herdr driver, so a Herdr pane approves nothing on its
/// own (#3220): the registry stays byte for byte, the result is unchanged and
/// the install hint still shows. The shipped-driver rules are tested with the
/// managed-install fixtures in `tmt-adapters`.
#[test]
fn a_herdr_pane_never_approves_a_path_driver_or_changes_the_registry() {
    let fixture = Fixture::new("auto-path");
    let pane = [
        ("HERDR_PANE_ID", "w1:p1"),
        ("HERDR_SOCKET_PATH", "/tmp/h.sock"),
    ];
    let before = fixture.tmt(&["whoami", "--json"]);
    let in_pane = fixture.tmt_with(&["whoami", "--json"], &pane);
    assert_eq!(in_pane.stdout, before.stdout, "{in_pane:?}");
    assert_eq!(in_pane.stderr, before.stderr, "{in_pane:?}");
    assert!(!fixture.registry().exists());
    let human = fixture.tmt_with(&["whoami"], &pane);
    assert!(!printed(&human).contains("Approved"), "{human:?}");
    assert!(text(&human.stderr).contains(HERDR_HINT), "{human:?}");
    // A driver the user approved by path is theirs: removing it is remembered
    // only so a later shipped Herdr driver is not approved behind their back.
    let driver = fixture.driver("herdr", &capabilities("herdr", "term_", "w{n}:p{n}"));
    assert!(
        fixture
            .tmt(&["driver", "install", path(&driver), "--yes"])
            .status
            .success()
    );
    let approved = fs::read_to_string(fixture.registry()).unwrap();
    assert!(!approved.contains("declined"), "{approved}");
    let again = fixture.tmt_with(&["whoami"], &pane);
    assert!(!printed(&again).contains("Approved"), "{again:?}");
    assert_eq!(fs::read_to_string(fixture.registry()).unwrap(), approved);
    let removed = fixture.tmt(&["driver", "rm", "herdr"]);
    assert!(removed.status.success(), "{removed:?}");
    let registry = fs::read_to_string(fixture.registry()).unwrap();
    assert!(registry.contains(r#""declined""#), "{registry}");
    // An explicit install lifts the removal.
    assert!(
        fixture
            .tmt(&["driver", "install", path(&driver), "--yes"])
            .status
            .success()
    );
    assert!(
        !fs::read_to_string(fixture.registry())
            .unwrap()
            .contains("declined")
    );
}

/// A runtime fixture answers capabilities and locations independently.
fn runtime_driver(fixture: &Fixture, name: &str, executable: &str, skills: &str) -> PathBuf {
    let directory = fixture.root.join(name);
    fs::create_dir_all(&directory).unwrap();
    let driver = directory.join("tmt-driver");
    let capabilities = serde_json::json!({"ok": {"protocols": [1], "kind": "runtime",
        "name": name, "version": "0.1.0", "ops": ["locations", "resume", "usage"],
        "executables": [executable], "env": ["AGENT_HOME"], "sessionEnv": "AGENT_SESSION",
        "hooks": {"format": "sessionHooksJson", "fields": {"event": "/event", "session": "/session", "transcript": "/transcript"},
        "events": [{"name": "Stop", "effect": "idle"}]}}});
    fs::write(directory.join("capabilities"), capabilities.to_string()).unwrap();
    fs::write(
        directory.join("locations"),
        serde_json::json!({"ok": {
        "configDirs": [fixture.root.join("home/.agent")], "skills": skills,
        "hookSettings": fixture.root.join("home/.agent/settings.json"),
        "transcriptRoot": fixture.root.join("home/.agent/sessions")}})
        .to_string(),
    )
    .unwrap();
    publish_driver(&driver, b"#!/bin/sh\ncat \"$(dirname \"$0\")/$3\"\n");
    driver
}

// A short-lived writer publishes a closed inode before concurrent test forks can exec it.
fn publish_driver(driver: &Path, script: &[u8]) {
    let mut writer = Command::new("/bin/sh")
        .args([
            "-c",
            "cat > \"$1.new\" && chmod 755 \"$1.new\" && mv \"$1.new\" \"$1\"",
            "writer",
        ])
        .arg(driver)
        .stdin(Stdio::piped())
        .spawn()
        .unwrap();
    use std::io::Write;
    writer.stdin.take().unwrap().write_all(script).unwrap();
    assert!(writer.wait().unwrap().success());
}

#[test]
fn runtime_consent_discloses_locations_and_removal_preserves_host_records() {
    let fixture = Fixture::new("runtime-consent");
    let driver = runtime_driver(
        &fixture,
        "agent",
        "agent",
        path(&fixture.root.join("home/.agent/skills")),
    );
    let refused = fixture.tmt(&["driver", "install", path(&driver)]);
    assert_eq!(refused.status.code(), Some(1));
    let disclosure = text(&refused.stdout);
    for field in [
        "Runtime driver agent",
        "agent",
        "true",
        "argv[0]",
        "AGENT_HOME",
        "AGENT_SESSION",
        "Stop",
        "configDirs",
        "skills",
        "hookSettings",
        "transcriptRoot",
    ] {
        assert!(disclosure.contains(field), "missing {field}: {disclosure}");
    }
    assert!(!fixture.registry().exists());
    let host = fixture.driver("host", &capabilities("host", "hh-", "h{n}"));
    assert_eq!(
        fixture
            .json(&["driver", "install", path(&host), "--yes", "--json"])
            .0,
        0
    );
    let host_before = fs::read(fixture.registry()).unwrap();
    assert_eq!(
        fixture
            .json(&["driver", "install", path(&driver), "--yes", "--json"])
            .0,
        0
    );
    let (code, listed) = fixture.json(&["driver", "ls", "--json"]);
    assert_eq!(code, 0);
    assert_eq!(listed["drivers"][0]["kind"], "runtime");
    assert_eq!(listed["drivers"][0]["state"], "ok");
    assert_eq!(listed["drivers"][0]["claims"], true);
    assert_eq!(fixture.json(&["driver", "rm", "agent", "--json"]).0, 0);
    let host_after = fs::read(fixture.registry()).unwrap();
    assert_eq!(host_before, host_after);
}

#[test]
fn runtime_approval_refuses_claims_names_and_outside_write_targets() {
    let fixture = Fixture::new("runtime-guards");
    let valid = fixture.root.join("home/.agent/skills");
    for (name, executable, skills) in [
        ("taken", "codex", path(&valid)),
        ("codex", "agent", path(&valid)),
        ("tmux", "agent", path(&valid)),
        ("outside", "agent", "/tmp/other/skills"),
    ] {
        let driver = runtime_driver(&fixture, name, executable, skills);
        let (code, answer) = fixture.json(&["driver", "install", path(&driver), "--yes", "--json"]);
        assert_eq!(code, 1, "{answer}");
        assert_eq!(answer["error"]["code"], "DRIVER_REFUSED");
        assert!(!fixture.registry().exists());
    }
    let unclaimed = runtime_driver(&fixture, "unclaimed", "codex", path(&valid));
    let capabilities_file = unclaimed.parent().unwrap().join("capabilities");
    let mut declaration: Value =
        serde_json::from_slice(&fs::read(&capabilities_file).unwrap()).unwrap();
    declaration["ok"]["claims"] = serde_json::json!(false);
    fs::write(capabilities_file, declaration.to_string()).unwrap();
    assert_eq!(
        fixture
            .json(&["driver", "install", path(&unclaimed), "--yes", "--json"])
            .0,
        0
    );
    let driver = runtime_driver(&fixture, "first", "agent", path(&valid));
    assert_eq!(
        fixture
            .json(&["driver", "install", path(&driver), "--yes", "--json"])
            .0,
        0
    );
    let before = fs::read(fixture.registry()).unwrap();
    let other = runtime_driver(&fixture, "second", "agent", path(&valid));
    assert_eq!(
        fixture
            .json(&["driver", "install", path(&other), "--yes", "--json"])
            .0,
        1
    );
    assert_eq!(fs::read(fixture.registry()).unwrap(), before);
}

#[test]
fn changed_runtime_requires_reapproval_and_bad_locations_leave_approval_intact() {
    let fixture = Fixture::new("runtime-changed");
    let valid = fixture.root.join("home/.agent/skills");
    let driver = runtime_driver(&fixture, "agent", "agent", path(&valid));
    assert_eq!(
        fixture
            .json(&["driver", "install", path(&driver), "--yes", "--json"])
            .0,
        0
    );
    let before = fs::read(fixture.registry()).unwrap();
    // Replacing the executable changes its fingerprint even when its declaration is unchanged.
    runtime_driver(&fixture, "agent", "agent", path(&valid));
    assert_eq!(
        fixture.json(&["driver", "ls", "--json"]).1["drivers"][0]["state"],
        "changed"
    );
    fs::write(driver.parent().unwrap().join("locations"), "{bad json}").unwrap();
    assert_eq!(
        fixture
            .json(&["driver", "install", path(&driver), "--yes", "--json"])
            .0,
        1
    );
    assert_eq!(fs::read(fixture.registry()).unwrap(), before);
    runtime_driver(&fixture, "agent", "agent", path(&valid));
    assert_eq!(
        fixture
            .json(&["driver", "install", path(&driver), "--yes", "--json"])
            .0,
        0
    );
    assert_eq!(
        fixture.json(&["driver", "ls", "--json"]).1["drivers"][0]["state"],
        "ok"
    );
}

#[test]
fn runtime_locations_timeout_never_commits_or_retries() {
    let fixture = Fixture::new("runtime-timeout");
    let driver = runtime_driver(
        &fixture,
        "agent",
        "agent",
        path(&fixture.root.join("home/.agent/skills")),
    );
    assert_eq!(
        fixture
            .json(&["driver", "install", path(&driver), "--yes", "--json"])
            .0,
        0
    );
    let before = fs::read(fixture.registry()).unwrap();
    // Capabilities remains a success; only locations exceeds its real one-second bound.
    let script = "#!/bin/sh\nif [ \"$3\" = locations ]; then echo attempt >> \"$0.attempts\"; sleep 10; fi\ncat \"$(dirname \"$0\")/$3\"\n";
    publish_driver(&driver, script.as_bytes());
    let started = std::time::Instant::now();
    let (code, answer) = fixture.json(&["driver", "install", path(&driver), "--yes", "--json"]);
    assert_eq!(code, 1, "{answer}");
    assert_eq!(answer["error"]["code"], "DRIVER_REFUSED");
    assert!(started.elapsed() < std::time::Duration::from_secs(8));
    assert_eq!(fs::read(fixture.registry()).unwrap(), before);
    assert_eq!(
        fs::read_to_string(driver.with_file_name("tmt-driver.attempts")).unwrap(),
        "attempt\n"
    );
}

#[test]
fn full_runtime_registry_refuses_growth_without_losing_approvals() {
    let fixture = Fixture::new("runtime-capacity");
    let config = fixture.root.join("home/.agent").join("a/".repeat(400));
    let skills = config.join("skills");
    let mut before = Vec::new();
    for index in 0..16 {
        let name = format!("agent{index}");
        let driver = runtime_driver(&fixture, &name, &name, path(&skills));
        fs::write(
            driver.parent().unwrap().join("locations"),
            serde_json::json!({"ok": {
            "configDirs": [config], "skills": skills, "hookSettings": config.join("settings.json"),
            "transcriptRoot": config.join("sessions")}})
            .to_string(),
        )
        .unwrap();
        let (code, answer) = fixture.json(&["driver", "install", path(&driver), "--yes", "--json"]);
        if code != 0 {
            assert!(index > 0, "first approval must fit: {answer}");
            assert_eq!(answer["error"]["code"], "DRIVER_REGISTRY_INVALID");
            assert_eq!(fs::read(fixture.registry()).unwrap(), before);
            let (code, listed) = fixture.json(&["driver", "ls", "--json"]);
            assert_eq!(code, 0, "{listed}");
            assert_eq!(listed["drivers"].as_array().unwrap().len(), index);
            return;
        }
        before = fs::read(fixture.registry()).unwrap();
    }
    panic!("the byte bound must refuse these sixteen large location records");
}

#[test]
fn host_refusal_names_the_conflict_and_stale_grammar_does_not_block_approval() {
    let fixture = Fixture::new("host-stale");
    let first = fixture.driver("first", &capabilities("first", "aa-", "a{n}"));
    assert_eq!(
        fixture
            .json(&["driver", "install", path(&first), "--yes", "--json"])
            .0,
        0
    );
    let second = fixture.driver("second", &capabilities("second", "aa-", "a{n}"));
    let (code, refused) = fixture.json(&["driver", "install", path(&second), "--yes", "--json"]);
    assert_eq!(code, 1);
    assert!(
        refused["error"]["message"]
            .as_str()
            .unwrap()
            .contains("Host driver second can't be installed beside first:")
    );
    let mut document: Value =
        serde_json::from_slice(&fs::read(fixture.registry()).unwrap()).unwrap();
    document["drivers"][0]["capabilities"]["paneId"]["prefix"] = serde_json::json!("");
    fs::write(fixture.registry(), document.to_string()).unwrap();
    let (code, approved) = fixture.json(&["driver", "install", path(&second), "--yes", "--json"]);
    assert_eq!(code, 0, "{approved}");
    let stored: Value = serde_json::from_slice(&fs::read(fixture.registry()).unwrap()).unwrap();
    assert_eq!(stored["drivers"].as_array().unwrap().len(), 2);
    assert_eq!(stored["drivers"][0], document["drivers"][0]);
}

#[test]
fn workspace_recovery_refuses_an_external_caller_but_explicit_socket_selects_tmux() {
    let fixture = Fixture::new("workspace-unsupported");
    let directory = fixture.root.join("workspace-driver");
    fs::create_dir(&directory).unwrap();
    let driver = directory.join("tmt-driver");
    let capabilities = capabilities("fake", "fake-", "f{n}");
    let script = format!(
        r#"#!/bin/sh
case "$3" in
  capabilities) printf '%s' '{}' ;;
  caller) cat >/dev/null; printf '{{"ok":{{"pane":{{"id":"fake-1","socket":"/fake/socket","shellPid":%s}}}}}}' "$PPID" ;;
  *) printf '{{"error":{{"code":"unsupported","message":"fixture has no workspace port"}}}}' ;;
esac
"#,
        capabilities
    );
    tmt_test_support::write_executable(&driver, script.as_bytes(), 0o755).unwrap();
    let installed = fixture.tmt(&["driver", "install", path(&driver), "--yes", "--json"]);
    assert!(installed.status.success(), "{installed:?}");
    let registry = fs::read(fixture.registry()).unwrap();
    for args in [
        vec!["workspace", "ls", "--json"],
        vec!["workspace", "show", "--json"],
        vec!["workspace", "save", "work", "--json"],
        vec!["workspace", "rm", "work", "--json"],
        vec!["workspace", "restore", "--layout-only", "--json"],
    ] {
        let output = fixture.tmt_with(&args, &[("FAKE_PANE_ID", "fake-1")]);
        let value: Value = serde_json::from_slice(&output.stdout).unwrap();
        assert_eq!(output.status.code(), Some(1), "{output:?}");
        assert_eq!(
            value["error"]["code"], "WORKSPACE_HOST_UNSUPPORTED",
            "{output:?}"
        );
        assert!(!fixture.root.join("state/workspace").exists());
        assert!(!fixture.root.join("state/tmt.db").exists());
        assert_eq!(fs::read(fixture.registry()).unwrap(), registry);
    }
    // Explicit recovery input is independent of the caller's active host.
    let output = fixture.tmt_with(
        &[
            "workspace",
            "ls",
            "--socket",
            "/absent/task-owned/socket",
            "--json",
        ],
        &[("FAKE_PANE_ID", "fake-1")],
    );
    assert!(output.status.success(), "{output:?}");
    let value: Value = serde_json::from_slice(&output.stdout).unwrap();
    assert_eq!(value["snapshots"], serde_json::json!([]));
    assert!(!fixture.root.join("state/workspace").exists());
    assert_eq!(fs::read(fixture.registry()).unwrap(), registry);
}

#[test]
fn a_driver_publishes_its_launch_template_and_host_templates_reads_it() {
    let fixture = Fixture::new("launch");
    let screen = fixture.driver(
        "screen",
        &capabilities_with_launch(
            "screen",
            "sc-",
            "s{n}",
            &["screen-open", "--in", "{session}", "--", "{command}"],
        ),
    );
    let output = fixture.tmt(&["driver", "install", path(&screen), "--yes"]);
    assert!(output.status.success(), "{output:?}");
    // The user sees the command line before approving it.
    assert!(
        text(&output.stdout)
            .contains("  opens panes with  screen-open --in {session} -- {command}"),
        "{output:?}"
    );
    // A driver from before launch templates publishes none.
    let old = fixture.driver("old", &capabilities("old", "ol-", "o{n}"));
    assert!(
        fixture
            .tmt(&["driver", "install", path(&old), "--yes"])
            .status
            .success()
    );

    let (code, listed) = fixture.json(&["driver", "ls", "--json"]);
    assert_eq!(code, 0);
    let driver = |name: &str| {
        listed["drivers"]
            .as_array()
            .unwrap()
            .iter()
            .find(|driver| driver["name"] == name)
            .unwrap()
    };
    assert_eq!(
        driver("screen")["launch"],
        serde_json::json!(["screen-open", "--in", "{session}", "--", "{command}"])
    );
    assert!(driver("old").get("launch").is_none());

    let (code, templates) = fixture.json(&["host", "templates", "--json"]);
    assert_eq!(code, 0, "{templates}");
    assert_eq!(templates["version"], 1);
    let hosts = templates["hosts"].as_array().unwrap();
    // The built-in hosts (tmux, then pty) first, then the approved drivers in the registry's order.
    assert_eq!(hosts[0]["host"], "tmux");
    assert_eq!(hosts[1]["host"], "pty");
    assert_eq!(hosts[1]["state"], "builtin");
    assert_eq!(hosts[0]["state"], "builtin");
    assert_eq!(
        hosts[0]["launch"]["placeholders"],
        serde_json::json!(["session", "command"])
    );
    assert_eq!(hosts[0]["launch"]["argv"][0], "sh", "{templates}");
    assert_eq!(hosts[0]["launch"]["argv"][1], "-c");
    let host = |name: &str| hosts.iter().find(|host| host["host"] == name).unwrap();
    assert_eq!(hosts.len(), 4);
    assert_eq!(host("screen")["state"], "ok");
    assert_eq!(
        host("screen")["launch"]["argv"],
        serde_json::json!(["screen-open", "--in", "{session}", "--", "{command}"])
    );
    assert_eq!(host("old")["launch"], Value::Null);

    // The advisory default is the host the caller's locators name; nothing is run for it.
    assert_eq!(templates["callerHost"], Value::Null, "a plain terminal");
    let caller_host = |env: &[(&str, &str)]| {
        let output = fixture.tmt_with(&["host", "templates", "--json"], env);
        assert!(output.status.success(), "{output:?}");
        serde_json::from_slice::<Value>(&output.stdout).unwrap()
    };
    let socket = fixture.root.join("tmux/advisory");
    let tmux = format!("{},1,0", socket.display());
    assert_eq!(
        caller_host(&[("TMUX", &tmux), ("TMUX_PANE", "%1")])["callerHost"],
        "tmux"
    );
    assert_eq!(
        caller_host(&[("TMT_PTY_PANE", "pty_1")])["callerHost"],
        "pty"
    );
    // Both test drivers declare the same variable: two hosts named, so no advice at all.
    let ambiguous = caller_host(&[("FAKE_PANE_ID", "sc-1")]);
    assert!(ambiguous.get("callerHost").is_none(), "{ambiguous}");
    let plain = caller_host(&[]);
    assert!(
        plain.get("callerHost").is_some_and(Value::is_null),
        "{plain}"
    );
    assert!(!socket.exists(), "no tmux server was asked");

    // Read-only: no session, no pane, no registry change.
    let human = fixture.tmt(&["host", "templates"]);
    assert!(human.status.success(), "{human:?}");
    let shown = text(&human.stdout);
    assert!(shown.contains("Host screen"), "{shown}");
    assert!(
        shown.contains("screen-open --in {session} -- {command}"),
        "{shown}"
    );
    assert!(shown.contains("opens a pane with  none"), "{shown}");
}

#[test]
fn an_unsafe_launch_template_is_refused_before_any_question() {
    let fixture = Fixture::new("launch-refused");
    for (label, launch) in [
        ("one word", vec!["screen-open"]),
        ("no command", vec!["screen-open", "{session}"]),
        (
            "embedded placeholder",
            vec!["screen-open", "--in={session}", "{command}"],
        ),
        (
            "unknown placeholder",
            vec!["screen-open", "{session}", "{name}", "{command}"],
        ),
        ("placeholder program", vec!["{command}", "{session}"]),
        (
            "two commands",
            vec!["screen-open", "{session}", "{command}", "{command}"],
        ),
    ] {
        let driver = fixture.driver(
            "screen",
            &capabilities_with_launch("screen", "sc-", "s{n}", &launch),
        );
        let (code, refused) =
            fixture.json(&["driver", "install", path(&driver), "--yes", "--json"]);
        assert_eq!(code, 1, "{label}");
        assert_eq!(
            refused["error"]["code"], "DRIVER_REFUSED",
            "{label}: {refused}"
        );
        assert!(
            refused["error"]["message"]
                .as_str()
                .unwrap()
                .contains("launch"),
            "{label}: {refused}"
        );
    }
    assert!(!fixture.registry().exists());
}

#[test]
fn a_driver_changed_after_approval_offers_no_launch_template() {
    let fixture = Fixture::new("launch-changed");
    let screen = fixture.driver(
        "screen",
        &capabilities_with_launch(
            "screen",
            "sc-",
            "s{n}",
            &["screen-open", "{session}", "{command}"],
        ),
    );
    assert!(
        fixture
            .tmt(&["driver", "install", path(&screen), "--yes"])
            .status
            .success()
    );
    // The approval covered these bytes; a different executable's command line was not shown.
    fs::write(&screen, format!("{DRIVER}# changed\n")).unwrap();
    let (code, templates) = fixture.json(&["host", "templates", "--json"]);
    assert_eq!(code, 0, "{templates}");
    let screen = templates["hosts"]
        .as_array()
        .unwrap()
        .iter()
        .find(|host| host["host"] == "screen")
        .unwrap();
    assert_eq!(screen["state"], "changed");
    assert_eq!(screen["launch"], Value::Null);
}
