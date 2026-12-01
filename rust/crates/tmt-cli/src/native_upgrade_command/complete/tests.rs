use super::*;
use std::num::NonZeroU16;
use std::{cell::RefCell, collections::VecDeque};
use tmt_adapters::process::{CommandError, CommandOutput};

fn plan() -> Plan {
    Plan {
        installed: upgrade_all::Plan {
            products: vec![
                json!({"product":"digest","status":"skippedPinned","version":"0.1.0-alpha.1"}),
            ],
            pending: vec![],
        },
        missing: vec![
            json!({"product":"ops","action":"install","channel":"alpha","version":"0.1.0-alpha.2","status":"pending","selected":true,"hint":"tmt extension install ops --yes"}),
        ],
        providers: vec![
            json!({"provider":"claude","status":"pending","selected":false,"skills":[],"hooks":[],"hint":"tmt setup claude"}),
        ],
    }
}
struct Runner {
    replies: RefCell<VecDeque<(Value, Vec<u8>, u32)>>,
    calls: RefCell<Vec<(Vec<std::ffi::OsString>, Vec<u8>)>>,
}
impl Runner {
    fn new(replies: Vec<(Value, Vec<u8>, u32)>) -> Self {
        Self {
            replies: RefCell::new(replies.into()),
            calls: RefCell::new(vec![]),
        }
    }
}
impl CommandRunner for Runner {
    fn execute(&self, request: CommandRequest<'_>) -> Result<CommandOutput, CommandError> {
        assert_eq!(request.program, "/active/new/tmt");
        self.calls
            .borrow_mut()
            .push((request.args.to_vec(), request.input.to_vec()));
        let (document, stderr, status) = self
            .replies
            .borrow_mut()
            .pop_front()
            .expect("unexpected child/apply retry");
        if status == 0 {
            return Ok(CommandOutput {
                stdout: serde_json::to_vec(&document).unwrap(),
                stderr,
            });
        }
        assert!(stderr.is_empty());
        UnixCommandRunner.execute(CommandRequest {
            program: std::ffi::OsStr::new("/bin/sh"),
            args: &[
                "-c".into(),
                "printf '%s' \"$1\"; exit \"$2\"".into(),
                "fixture".into(),
                document.to_string().into(),
                status.to_string().into(),
            ],
            input: &[],
            deadline: request.deadline,
            max_output_bytes: request.max_output_bytes,
        })
    }
}
fn result() -> Value {
    json!({"products":[{"product":"digest","status":"skippedPinned","version":"0.1.0-alpha.1"},
    {"product":"ops","status":"changed","version":"0.1.0-alpha.2"}],
    "providers":[{"provider":"claude","status":"consentRequired","hint":"tmt setup claude"}],"interrupted":false})
}

#[test]
fn no_consent_never_invokes_the_activated_executable() {
    let runner = Runner::new(vec![]);
    let outcome = run(
        Path::new("/active/new/tmt"),
        &plan(),
        false,
        OutputMode { json: true },
        &runner,
        None,
    );
    assert!(runner.calls.borrow().is_empty());
    assert_eq!(outcome.products[1]["status"], "consentRequired");
    assert_eq!(outcome.providers[0]["hint"], "tmt setup claude");
}
#[test]
fn negotiated_apply_receives_the_exact_selection_once_and_reports_missing_provider_consent() {
    let approved = plan();
    let runner = Runner::new(vec![
        (
            approved.document(),
            upgrade_all::complete::CAPABILITY.to_vec(),
            0,
        ),
        (result(), vec![], 0),
    ]);
    let outcome = run(
        Path::new("/active/new/tmt"),
        &approved,
        true,
        OutputMode { json: true },
        &runner,
        None,
    );
    assert_eq!(outcome.products[1]["status"], "changed");
    assert_eq!(outcome.providers[0]["status"], "consentRequired");
    let calls = runner.calls.borrow();
    assert_eq!(calls.len(), 2);
    assert_eq!(
        calls[0].1,
        serde_json::to_vec(&approved.document()).unwrap()
    );
    assert_eq!(
        calls[1].1,
        serde_json::to_vec(&approved.document()).unwrap()
    );
    assert!(calls[1].0.contains(&"--complete".into()));
}
#[test]
fn scope_drift_refuses_before_apply_and_malformed_apply_never_replays() {
    let approved = plan();
    let mut changed = approved.document();
    changed["missing"][0]["version"] = "0.1.0-alpha.3".into();
    let runner = Runner::new(vec![(
        changed,
        upgrade_all::complete::CAPABILITY.to_vec(),
        0,
    )]);
    let outcome = run(
        Path::new("/active/new/tmt"),
        &approved,
        true,
        OutputMode { json: true },
        &runner,
        None,
    );
    assert_eq!(runner.calls.borrow().len(), 1);
    assert_eq!(outcome.products[1]["status"], "failed");
    let runner = Runner::new(vec![
        (
            approved.document(),
            upgrade_all::complete::CAPABILITY.to_vec(),
            0,
        ),
        (json!({"unconfirmed":true}), vec![], 0),
    ]);
    let outcome = run(
        Path::new("/active/new/tmt"),
        &approved,
        true,
        OutputMode { json: true },
        &runner,
        None,
    );
    assert_eq!(runner.calls.borrow().len(), 2);
    assert_eq!(outcome.products[1]["status"], "failed");
}
#[test]
fn an_old_target_gets_only_legacy_planning_and_no_missing_item_apply() {
    let approved = plan();
    let runner = Runner::new(vec![
        (json!({}), vec![], 2),
        (
            approved.installed.document(),
            crate::native_progress::child::CAPABILITY.to_vec(),
            0,
        ),
    ]);
    let outcome = run(
        Path::new("/active/new/tmt"),
        &approved,
        true,
        OutputMode { json: true },
        &runner,
        None,
    );
    assert_eq!(outcome.products[0]["status"], "skippedPinned");
    assert_eq!(outcome.products[1]["status"], "consentRequired");
    let calls = runner.calls.borrow();
    assert_eq!(calls.len(), 2);
    assert_eq!(
        calls[0].1,
        serde_json::to_vec(&approved.document()).unwrap()
    );
    assert_eq!(
        calls[1].1,
        serde_json::to_vec(&approved.installed.document()).unwrap()
    );
}
#[test]
fn apply_results_cannot_claim_unapproved_provider_changes_or_new_targets() {
    let approved = plan();
    assert!(parse_results(&serde_json::to_vec(&result()).unwrap(), 0, &approved).is_some());
    let mut document = result();
    document["providers"][0]["status"] = "changed".into();
    assert!(parse_results(&serde_json::to_vec(&document).unwrap(), 0, &approved).is_none());
    let mut document = result();
    document["products"][1]["version"] = "0.1.0-alpha.3".into();
    assert!(parse_results(&serde_json::to_vec(&document).unwrap(), 0, &approved).is_none());
    let mut document = result();
    document["products"][1]["status"] = "failed".into();
    assert!(parse_results(&serde_json::to_vec(&document).unwrap(), 0, &approved).is_none());
    assert!(parse_results(&serde_json::to_vec(&document).unwrap(), 1, &approved).is_some());
}

#[test]
fn yes_with_only_pinned_products_and_unselected_provider_scopes_needs_no_child() {
    let mut approved = plan();
    approved.missing.clear();
    let runner = Runner::new(vec![]);
    let outcome = run(
        Path::new("/active/new/tmt"),
        &approved,
        true,
        OutputMode { json: true },
        &runner,
        None,
    );
    assert!(runner.calls.borrow().is_empty());
    assert_eq!(outcome.products[0]["status"], "skippedPinned");
    assert_eq!(outcome.providers[0]["status"], "consentRequired");
}

/// The approved extension upgrade the real-path PTY fixture applies.
fn pending_plan() -> Plan {
    Plan {
        installed: upgrade_all::Plan {
            products: vec![],
            pending: PTY_PRODUCTS
                .iter()
                .map(|(product, from, to)| (*product, (*from).to_owned(), (*to).to_owned()))
                .collect(),
        },
        missing: vec![],
        providers: vec![],
    }
}

const PTY_PRODUCTS: [(native_install::Product, &str, &str); 3] = [
    (
        native_install::Product::Ops,
        "0.1.0-alpha.342",
        "0.1.0-alpha.343",
    ),
    (
        native_install::Product::Digest,
        "0.1.0-alpha.119",
        "0.1.0-alpha.120",
    ),
    (
        native_install::Product::Colab,
        "0.1.0-alpha.532",
        "0.1.0-alpha.533",
    ),
];

/// Answers the capability probe, then streams each product's progress records
/// with pauses long enough for the spinner to turn, as the activated CLI does.
struct PacedChild {
    probed: std::cell::Cell<bool>,
}
impl CommandRunner for PacedChild {
    fn execute(&self, _request: CommandRequest<'_>) -> Result<CommandOutput, CommandError> {
        assert!(!self.probed.replace(true), "one probe");
        Ok(CommandOutput {
            stdout: serde_json::to_vec(&pending_plan().document()).unwrap(),
            stderr: upgrade_all::complete::CAPABILITY.to_vec(),
        })
    }
    fn execute_observed(
        &self,
        _request: CommandRequest<'_>,
        _stderr_limit: usize,
        observer: &mut dyn FnMut(&[u8]),
    ) -> Result<CommandOutput, CommandError> {
        let mut stderr = Vec::new();
        let mut rows = Vec::new();
        for (product, _, version) in PTY_PRODUCTS {
            for event in [
                json!({"kind":"selected","version":version,"archive_bytes":2_000_000}),
                json!({"kind":"download","received_bytes":1_000_000,"total_bytes":2_000_000}),
                json!({"kind":"download","received_bytes":2_000_000,"total_bytes":2_000_000}),
                json!({"kind":"downloaded"}),
                json!({"kind":"verifying"}),
                json!({"kind":"verified"}),
                json!({"kind":"activating"}),
                json!({"kind":"activated"}),
                json!({"kind":"settled","warning":false}),
            ] {
                let mut record = serde_json::to_vec(
                    &json!({"version":1,"product":product.as_str(),"event":event}),
                )
                .unwrap();
                record.push(b'\n');
                observer(&record);
                stderr.extend(record);
                std::thread::sleep(Duration::from_millis(120));
            }
            rows.push(json!({"product":product.as_str(),"status":"changed","version":version}));
        }
        Ok(CommandOutput {
            stdout: serde_json::to_vec(
                &json!({"products":rows,"providers":[],"interrupted":false}),
            )
            .unwrap(),
            stderr,
        })
    }
}

/// Run only by `real_upgrade_blocks_stay_on_their_own_rows_on_a_pty`: the core block
/// on its own screen, a line printed after it, then the extension blocks drawn from
/// the activated CLI's progress records through `run`, the path `tmt upgrade` takes.
#[test]
fn real_upgrade_pty_fixture() {
    if std::env::var_os("TMT_TEST_UPGRADE_PTY").is_none() {
        return;
    }
    use native_install::ProgressEvent;
    let pause = || std::thread::sleep(Duration::from_millis(120));
    let interaction = tmt_cli_style::Interaction::detect(false);
    let mut core = crate::native_progress::InstallProgress::new(
        "Upgrading",
        native_install::Product::Cli,
        interaction,
    );
    core.observe(ProgressEvent::Selected {
        version: "5.0.0-alpha.688",
        archive_bytes: 6_400_000,
    });
    for received in [3_200_000, 6_400_000] {
        pause();
        core.observe(ProgressEvent::Download {
            received_bytes: received,
            total_bytes: Some(6_400_000),
        });
    }
    for event in [
        ProgressEvent::Downloaded,
        ProgressEvent::Verifying,
        ProgressEvent::Verified,
        ProgressEvent::Activating,
        ProgressEvent::Activated,
    ] {
        core.observe(event);
        pause();
    }
    core.settled(false);
    drop(core);
    println!("warning: printed between the core and extension blocks");
    let outcome = run(
        Path::new("/active/new/tmt"),
        &pending_plan(),
        true,
        OutputMode { json: false },
        &PacedChild {
            probed: std::cell::Cell::new(false),
        },
        None,
    );
    assert!(
        outcome
            .products
            .iter()
            .all(|row| row["status"] == "changed")
    );
}

/// `vt100` ignores autowrap mode (DECAWM, `?7`), which every terminal TMT supports
/// honors. This feeds a stream through it the way such a terminal does: while
/// autowrap is off, a character written once the cursor sits in the last column
/// is dropped instead of wrapping. `after_line` runs after each newline.
/// While autowrap is on, `vt100` wraps as any terminal does.
#[derive(Default)]
struct Decawm {
    off: bool,
    at_margin: bool,
}
impl Decawm {
    fn process(
        &mut self,
        parser: &mut vt100::Parser,
        stream: &str,
        mut after_line: impl FnMut(&vt100::Parser, usize),
    ) {
        let cols = parser.screen().size().1.get();
        let mut chars = stream.char_indices().peekable();
        while let Some((index, ch)) = chars.next() {
            if ch == '\x1b' {
                let mut sequence = String::from(ch);
                if let Some((_, '[')) = chars.peek() {
                    sequence.push(chars.next().unwrap().1);
                    for (_, next) in chars.by_ref() {
                        sequence.push(next);
                        if ('\x40'..='\x7e').contains(&next) {
                            break;
                        }
                    }
                } else if let Some((_, next)) = chars.next() {
                    sequence.push(next);
                }
                match sequence.as_str() {
                    "\x1b[?7l" => self.off = true,
                    "\x1b[?7h" => self.off = false,
                    _ => {}
                }
                self.at_margin = false;
                parser.process(sequence.as_bytes());
                continue;
            }
            if ch.is_control() {
                self.at_margin = false;
                parser.process(ch.to_string().as_bytes());
                if ch == '\n' {
                    after_line(parser, index);
                }
                continue;
            }
            if self.off && self.at_margin {
                continue;
            }
            parser.process(ch.to_string().as_bytes());
            // `vt100` parks the cursor past the last column after filling it.
            self.at_margin = self.off && parser.screen().cursor_position().1 >= cols;
        }
    }
}

/// The upgrade titles in the order they must stay on screen.
fn pty_titles() -> Vec<String> {
    std::iter::once("Upgrading tmt 5.0.0-alpha.688".to_owned())
        .chain(
            PTY_PRODUCTS
                .iter()
                .map(|(product, _, to)| format!("Upgrading {} {to}", product.as_str())),
        )
        .collect()
}

/// Every title shows at most once and in order, and each block's three step rows
/// sit directly under its title.
fn blocks_in_place(screen: &vt100::Screen, complete: bool) -> Result<(), String> {
    let rows = screen
        .contents()
        .lines()
        .map(str::to_owned)
        .collect::<Vec<_>>();
    let mut last = None;
    for title in pty_titles() {
        let at = rows
            .iter()
            .enumerate()
            .filter(|(_, row)| row.trim() == title)
            .map(|(index, _)| index)
            .collect::<Vec<_>>();
        match at.as_slice() {
            [] if !complete => continue,
            [index] => {
                if last.is_some_and(|last| *index <= last) {
                    return Err(format!("{title} is out of order"));
                }
                let steps = rows[*index + 1..]
                    .iter()
                    .take(3)
                    .map(|row| row.split_whitespace().nth(1).unwrap_or(""))
                    .collect::<Vec<_>>();
                if complete && steps != ["Download", "Verify", "Activate"] {
                    return Err(format!("{title} rows are broken: {steps:?}"));
                }
                last = Some(*index);
            }
            _ => return Err(format!("{title} shows {} times", at.len())),
        }
    }
    Ok(())
}

#[test]
fn real_upgrade_blocks_stay_on_their_own_rows_on_a_pty() {
    use std::io::Read;
    for cols in [100u16, 80] {
        let mut command = std::process::Command::new(std::env::current_exe().unwrap());
        command
            .args([
                "--exact",
                "native_upgrade_command::complete::tests::real_upgrade_pty_fixture",
                "--nocapture",
                "-q",
            ])
            .env("TMT_TEST_UPGRADE_PTY", "1")
            .env_remove("NO_COLOR")
            .env_remove("CLICOLOR")
            .env_remove("CLICOLOR_FORCE")
            // No tmux is involved: the fixture's only terminal is this private PTY.
            .env_remove("TMUX")
            .env_remove("TMUX_PANE")
            .env("TERM", "xterm-256color")
            .stdin(std::process::Stdio::null())
            .stderr(std::process::Stdio::null());
        let size = nix::pty::Winsize {
            ws_row: 48,
            ws_col: cols,
            ws_xpixel: 0,
            ws_ypixel: 0,
        };
        let pty = nix::pty::openpty(Some(&size), None).unwrap();
        let mut child = command
            .stdout(std::process::Stdio::from(pty.slave))
            .spawn()
            .unwrap();
        drop(command);
        let mut master = std::fs::File::from(pty.master);
        let mut bytes = Vec::new();
        let _ = master.read_to_end(&mut bytes);
        assert!(
            child.wait().unwrap().success(),
            "{cols} cols fixture failed"
        );
        let text = String::from_utf8(bytes).unwrap();
        // A terminal that draws East Asian ambiguous-width glyphs two cells wide (an
        // option in common terminals, usual with a CJK locale) is modelled by
        // doubling those glyphs; the renderer measured them one cell wide.
        let wide = text
            .replace('━', "━━")
            .replace('─', "──")
            .replace('·', "··")
            .replace('…', "……");
        for (glyphs, stream) in [("narrow", &text), ("ambiguous-wide", &wide)] {
            let mut parser = vt100::Parser::new(
                NonZeroU16::new(48).unwrap(),
                NonZeroU16::new(cols).unwrap(),
                0,
            );
            // Every intermediate screen keeps each block on its own rows, too.
            Decawm::default().process(&mut parser, stream, |parser, index| {
                if let Err(error) = blocks_in_place(parser.screen(), false) {
                    panic!(
                        "{cols} cols, {glyphs} glyphs, at char {index}: {error}\n{}",
                        parser.screen().contents()
                    );
                }
            });
            let screen = parser.screen();
            if let Err(error) = blocks_in_place(screen, true) {
                panic!(
                    "{cols} cols, {glyphs} glyphs: {error}\n{}",
                    screen.contents()
                );
            }
            let contents = screen.contents();
            let note = contents
                .lines()
                .position(|row| row.starts_with("warning: printed between"))
                .expect("the line printed between blocks stays");
            let core = contents
                .lines()
                .position(|row| row.trim() == pty_titles()[0])
                .unwrap();
            let ops = contents
                .lines()
                .position(|row| row.trim() == pty_titles()[1])
                .unwrap();
            assert_eq!(
                (core + 4, note + 1),
                (note, ops),
                "{cols} cols, {glyphs}:\n{contents}"
            );
            assert!(!screen.hide_cursor(), "the caret is shown again");
        }
    }
}
