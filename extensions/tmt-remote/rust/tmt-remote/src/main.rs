mod members_cli;
mod open_cli;
mod serve;

use clap::{Arg, ArgAction, Command};
use serde_json::json;
use std::{
    io::{BufRead, BufReader, Write},
    process::ExitCode,
    sync::atomic::{AtomicBool, Ordering},
};
use tmt_cli_style::{CommandSpec, Example, Interaction, Mode, OutputModes, Route};
use tmt_remote::{
    control::{self, StatusProjection},
    core::CoreClient,
    error::RemoteError,
    open, settings,
    state::Layout,
    store::Store,
};
const ROOT: CommandSpec = CommandSpec {
    name: "remote",
    summary: "Optional local remote door (pilot)",
    examples: &[Example {
        command: "tmt remote serve",
        note: "Open the owner-device loopback door",
    }],
    outputs: OutputModes::Human,
    details: "Paired devices dispatch through the public core API. Held sends require local approval. Core never listens.",
};
const STOP: CommandSpec = CommandSpec {
    name: "stop",
    summary: "Gracefully stop the running door and keep paired devices",
    examples: &[Example {
        command: "tmt remote stop --json",
        note: "Stop through the owner-only control socket and wait for cleanup",
    }],
    outputs: OutputModes::HumanAndJson,
    details: "Uses the same shutdown path as Ctrl-C/SIGTERM. Keeps pairings and grants.\nWaits at most 40 seconds for the lifecycle lease after acknowledgment; never signals a PID.",
};
const RESTART: CommandSpec = CommandSpec {
    name: "restart",
    summary: "Restart an idle background Remote at the same endpoint",
    examples: &[Example {
        command: "tmt remote restart --json --no-open",
        note: "Let Remote admit and perform one restart",
    }],
    outputs: OutputModes::HumanAndJson,
    details: "Foreground, legacy and busy services are left running. Uses the existing stop and startup bounds; never signals a discovered PID or retries an uncertain restart.",
};
const STATUS: CommandSpec = CommandSpec {
    name: "status",
    summary: "Inspect the running door address without changing Remote state",
    examples: &[
        Example {
            command: "tmt remote status --json",
            note: "Discover the live origin and route path, or the last port when stopped",
        },
        Example {
            command: "tmt remote status --objects --json",
            note: "Observe Local object-channel readiness without starting a channel",
        },
    ],
    outputs: OutputModes::HumanAndJson,
    details: "Read-only; does not start the door or pair a device. Live addresses come from serve.
Stopped status reports only the remembered port, which is not a live address.
--machine adds the running owner's machine UUID. --machine and --objects each require --json and cannot be combined; an older running door may not support these optional projections.",
};
const DIAGNOSTICS: CommandSpec = CommandSpec {
    name: "diagnostics",
    summary: "Export recent local connection diagnostics",
    examples: &[Example {
        command: "tmt remote diagnostics --since 30m --json",
        note: "Copy the door and last reported tab events from the past 30 minutes",
    }],
    outputs: OutputModes::HumanAndJson,
    details: "Reads bounded diagnostic rings from the running local door. --since takes a positive number of seconds, minutes or hours up to 24h. Observations contain only event categories, close codes and timings.",
};
const PAIR: CommandSpec = CommandSpec {
    name: "pair",
    summary: "Authorize one device on the running remote",
    examples: &[Example {
        command: "tmt remote pair",
        note: "Open the pairing link in your browser, then confirm the device here",
    }],
    outputs: OutputModes::HumanAndJson,
    details: "The device opens the link or enters the code. Compare the four words on both sides, then confirm once.\nNew pairings default to read only with no expiry. --name <text> overrides the device name; --expires <duration|never> narrows its lifetime (positive s, m, h or d, e.g. 1h or 7d).\n--talk allows this device to send to agents. --agents <uuid,...> and --hold require --talk and narrow its sending policy.\n--json streams one event per line and reads confirm or refuse from stdin.",
};
const SETTINGS: CommandSpec = CommandSpec {
    name: "settings",
    summary: "Show or change local Remote settings",
    examples: &[
        Example {
            command: "tmt remote settings open off",
            note: "Print pairing links without opening the browser",
        },
        Example {
            command: "tmt remote settings remote-name 'Studio Remote'",
            note: "Name this local Remote",
        },
    ],
    outputs: OutputModes::HumanAndJson,
    details: "Browser opening defaults to on. sessions-per-device accepts a positive integer or off (default: off); changes apply at the next session open. remote-name sets the local Remote presentation name. Settings are stored only in Remote's data directory.",
};
const SERVE: CommandSpec = CommandSpec {
    name: "serve",
    summary: "Start the IPv4-loopback owner-device door",
    examples: &[Example {
        command: "tmt remote serve --json",
        note: "Print the bound descriptor for local testing",
    }],
    outputs: OutputModes::HumanAndJson,
    details: "Human output starts in the background; use status and stop to inspect and end it.\n--foreground owns the door until Ctrl-C or SIGTERM. Bare --json remains foreground; use --background --json to detach.\nSigned direct sends reach core; held sends wait for local approval.\nMounts colab under <prefix>/x/colab/ while its owner-only socket exists.\nWithout --port, reuse the last bound port; if busy, refuse until freed or explicitly overridden. --port 0 selects a random unused port.",
};
const APPROVE: CommandSpec = CommandSpec {
    name: "approve",
    summary: "Confirm one frozen held operation locally",
    examples: &[Example {
        command: "tmt remote approve <operation-id>",
        note: "Inspect the exact frozen message, then confirm once",
    }],
    outputs: OutputModes::HumanAndJson,
    details: "Only the local owner can approve. --json emits held/ended events and reads one confirm/refuse JSON line from stdin.",
};
const CANCEL: CommandSpec = CommandSpec {
    name: "cancel",
    summary: "Cancel one held operation locally",
    examples: &[Example {
        command: "tmt remote cancel <operation-id>",
        note: "Cancel without creating a core request",
    }],
    outputs: OutputModes::HumanAndJson,
    details: "Cancellation cannot undo a dispatch that already started.",
};
fn grammar() -> Command {
    tmt_cli_style::command(&ROOT)
        .bin_name("tmt remote")
        .version(env!("CARGO_PKG_VERSION"))
        .arg(tmt_cli_style::version_arg(ArgAction::Version))
        .subcommand_required(true)
        .subcommand(open_cli::command(false))
        .subcommand(open_cli::command(true))
        .subcommand(members_cli::command())
        .subcommand(
            tmt_cli_style::command(&SERVE)
                .arg(
                    Arg::new("foreground")
                        .long("foreground")
                        .action(ArgAction::SetTrue)
                        .conflicts_with("background")
                        .help("Keep the door owned by this command"),
                )
                .arg(
                    Arg::new("background")
                        .long("background")
                        .action(ArgAction::SetTrue)
                        .help("Detach after the private readiness handoff"),
                )
                .arg(
                    Arg::new("worker")
                        .long("worker")
                        .hide(true)
                        .action(ArgAction::SetTrue)
                        .requires("foreground"),
                )
                .arg(
                    Arg::new("port")
                        .long("port")
                        .value_parser(clap::value_parser!(u16))
                        .help(
                            "Loopback port; omitted reuses the last port, 0 selects an unused port",
                        ),
                ),
        )
        .subcommand(
            tmt_cli_style::command(&DIAGNOSTICS).arg(
                Arg::new("since")
                    .long("since")
                    .default_value("30m")
                    .value_parser(diagnostics_window)
                    .help("Time window, for example 30m"),
            ),
        )
        .subcommand(tmt_cli_style::command(&STOP))
        .subcommand(
            tmt_cli_style::command(&RESTART).arg(
                Arg::new("no-open")
                    .long("no-open")
                    .action(ArgAction::SetTrue)
                    .help("Keep browser opening suppressed"),
            ),
        )
        .subcommand(
            tmt_cli_style::command(&STATUS)
                .arg(
                    Arg::new("machine")
                        .long("machine")
                        .action(ArgAction::SetTrue)
                        .requires("json")
                        .help("Include the live machine UUID (requires --json)"),
                )
                .arg(
                    Arg::new("objects")
                        .long("objects")
                        .action(ArgAction::SetTrue)
                        .requires("json")
                        .conflicts_with("machine")
                        .help("Include live Local object-channel readiness (requires --json)"),
                ),
        )
        .subcommand(
            tmt_cli_style::command(&PAIR)
                .arg(
                    Arg::new("name")
                        .long("name")
                        .value_name("text")
                        .help("Owner's final device name"),
                )
                .arg(
                    Arg::new("expires")
                        .long("expires")
                        .value_name("duration|never")
                        .default_value("never")
                        .help("Grant lifetime, such as 1h or 7d; default never"),
                )
                .arg(
                    Arg::new("talk")
                        .long("talk")
                        .action(ArgAction::SetTrue)
                        .help("Allow this device to send to agents"),
                )
                .arg(
                    Arg::new("agents")
                        .long("agents")
                        .value_delimiter(',')
                        .num_args(1..)
                        .requires("talk")
                        .help("Limit sending to these agent UUIDs"),
                )
                .arg(
                    Arg::new("hold")
                        .long("hold")
                        .action(ArgAction::SetTrue)
                        .requires("talk")
                        .help("Hold sending for local approval"),
                )
                .arg(
                    Arg::new("open")
                        .long("open")
                        .action(ArgAction::SetTrue)
                        .conflicts_with("no-open")
                        .help(
                            "Open the browser when the environment permits, overriding the setting",
                        ),
                )
                .arg(
                    Arg::new("no-open")
                        .long("no-open")
                        .action(ArgAction::SetTrue)
                        .help("Print the pairing link without opening the browser"),
                ),
        )
        .subcommand(
            tmt_cli_style::command(&SETTINGS)
                .arg(
                    Arg::new("key")
                        .value_parser(["open", "sessions-per-device", "remote-name"])
                        .requires("value"),
                )
                .arg(Arg::new("value").requires("key")),
        )
        .subcommand(tmt_cli_style::command(&APPROVE).arg(Arg::new("operation-id").required(true)))
        .subcommand(tmt_cli_style::command(&CANCEL).arg(Arg::new("operation-id").required(true)))
}
fn run(matches: &clap::ArgMatches) -> Result<(), RemoteError> {
    let (name, arguments) = matches.subcommand().expect("required subcommand");
    if matches!(name, "open" | "launch") {
        return open_cli::run(arguments, name == "launch");
    }
    if matches!(name, "approve" | "cancel") {
        return approval_command(name, arguments);
    }
    if name == "pair" {
        let mut agents = arguments
            .get_many::<String>("agents")
            .map(|values| values.cloned().collect::<Vec<_>>());
        if let Some(ids) = &mut agents {
            ids.sort();
        }
        let policy = tmt_remote::pairing::PairingPolicy {
            talk: arguments.get_flag("talk"),
            agents,
            hold: arguments.get_flag("hold"),
            name: arguments.get_one::<String>("name").cloned(),
            ..Default::default()
        };
        policy.validate()?;
        let expires = arguments
            .get_one::<String>("expires")
            .expect("default expiry");
        pairing_expiry(expires, 0)?; // Validate before opening an offer or discovering state.
        return pair(
            arguments.get_flag("json"),
            open::flag(arguments),
            policy,
            expires,
        );
    }
    if name == "diagnostics" {
        let since_ms = *arguments.get_one::<u64>("since").expect("default window");
        let report = control::diagnostics(&discovery_root()?.join("remote"), since_ms)?;
        let json_output = arguments.get_flag("json");
        let mut output = tmt_cli_style::stream::stdout(json_output);
        if json_output {
            writeln!(output, "{report}")?;
        } else {
            writeln!(output, "{report:#}")?;
        }
        return Ok(());
    }
    if name == "status" {
        return status(
            arguments.get_flag("json"),
            if arguments.get_flag("objects") {
                StatusProjection::Objects
            } else if arguments.get_flag("machine") {
                StatusProjection::Machine
            } else {
                StatusProjection::Ordinary
            },
        );
    }
    if name == "stop" {
        return stop_command(arguments.get_flag("json"));
    }
    if name == "restart" {
        return serve::restart(arguments.get_flag("json"));
    }
    if name == "settings" {
        return settings_command(arguments);
    }
    if name == "members" {
        return members_cli::run(arguments);
    }
    serve::run(arguments)
}
fn diagnostics_window(value: &str) -> Result<u64, &'static str> {
    const ERROR: &str = "use a positive duration in s, m or h, up to 24h";
    let (amount, factor) = value
        .strip_suffix('s')
        .map(|n| (n, 1_000))
        .or_else(|| value.strip_suffix('m').map(|n| (n, 60_000)))
        .or_else(|| value.strip_suffix('h').map(|n| (n, 3_600_000)))
        .ok_or(ERROR)?;
    amount
        .parse::<u64>()
        .ok()
        .and_then(|n| n.checked_mul(factor))
        .filter(|ms| (1..=tmt_remote::diagnostics::MAX_WINDOW_MS).contains(ms))
        .ok_or(ERROR)
}

fn discovery_root() -> Result<std::path::PathBuf, RemoteError> {
    CoreClient::discover()?
        .storage_root(&AtomicBool::new(false))
        .map_err(|error| {
            if error.code.starts_with("REMOTE_") {
                error
            } else {
                RemoteError::new(
                    "REMOTE_CORE_UNAVAILABLE",
                    &format!("Core storage.root failed: {error}"),
                )
            }
        })
}
fn stop_command(json_output: bool) -> Result<(), RemoteError> {
    let root = discovery_root()?;
    let stopped = match Layout::existing(&root)? {
        None => false,
        Some(layout) => {
            if control::request_stop(&layout.directory)? {
                let _lease = layout
                    .wait_for_release(std::time::Instant::now() + tmt_remote::limits::STOP_WAIT)?;
                match std::fs::symlink_metadata(layout.directory.join(control::SOCKET)) {
                    Err(error) if error.kind() == std::io::ErrorKind::NotFound => {}
                    Ok(_) => {
                        return Err(RemoteError::new(
                            "REMOTE_STOP_UNCONFIRMED",
                            "Shutdown was requested, but the control socket remains; a new serve may have started.",
                        ));
                    }
                    Err(error) => return Err(error.into()),
                }
                true
            } else {
                // No socket is not enough when a foreground or its invocation
                // child still retains the lease. Refuse rather than guess a PID.
                if let Some(lease) = layout.existing_serve_lock()? {
                    // Use the same read-only state admission as stopped status.
                    Store::stopped_port(&lease)?;
                }
                false
            }
        }
    };
    let mut output = tmt_cli_style::stream::stdout(json_output);
    if json_output {
        writeln!(
            output,
            "{}",
            if stopped {
                json!({"stopped":true})
            } else {
                json!({"running":false})
            }
        )?;
    } else {
        let terminal = output.terminal();
        if stopped {
            tmt_cli_style::message::success(
                &mut output,
                terminal,
                "Stopped Remote; paired devices are kept",
            )?;
        } else {
            tmt_cli_style::message::warning(&mut output, terminal, "Remote is not running", None)?;
        }
    }
    Ok(())
}
/// Public discovery for local extensions. Only the control socket supplies
/// live values; stopped reads hold the same lease as every database opener.
fn status(json_output: bool, projection: StatusProjection) -> Result<(), RemoteError> {
    let root = discovery_root()?;
    let answer = match Layout::existing(&root)? {
        None => json!({"running":false,"lastPort":null}),
        Some(layout) => match control::status_projection(&layout.directory, projection) {
            Ok(Some(answer)) => answer,
            Ok(None) => {
                let last_port = match layout.existing_serve_lock()? {
                    Some(serving) => Store::stopped_port(&serving)?,
                    None => None,
                };
                json!({"running":false,"lastPort":last_port})
            }
            Err(error) => return Err(error),
        },
    };
    let mut output = tmt_cli_style::stream::stdout(json_output);
    if json_output {
        writeln!(output, "{answer}")?;
    } else {
        let terminal = output.terminal();
        if answer["running"] == true {
            tmt_cli_style::message::success(&mut output, terminal, "Remote is running")?;
            writeln!(
                output,
                "{}{}",
                answer["origin"].as_str().unwrap(),
                answer["path"].as_str().unwrap()
            )?;
        } else {
            let detail = answer["lastPort"]
                .as_u64()
                .map(|port| format!("Remote is not running; last bound port {port}"))
                .unwrap_or_else(|| "Remote is not running".into());
            tmt_cli_style::message::warning(&mut output, terminal, &detail, None)?;
        }
    }
    Ok(())
}
fn approval_command(action: &str, arguments: &clap::ArgMatches) -> Result<(), RemoteError> {
    let json_output = arguments.get_flag("json");
    if action == "approve"
        && !json_output
        && Interaction::detect(false).prompt() != Mode::Interactive
    {
        return Err(RemoteError::new(
            "REMOTE_CONFIRMATION_REQUIRED",
            "Approval needs a terminal, or --json confirmation.",
        ));
    }
    let id = arguments.get_one::<String>("operation-id").unwrap();
    if !tmt_remote::canonical::is_core_id(id) {
        return Err(RemoteError::new(
            "REMOTE_INPUT_INVALID",
            "Invalid operation ID.",
        ));
    }
    let core = CoreClient::discover()?;
    let root = core.storage_root(&AtomicBool::new(false))?;
    let mut stream = control::connect(&root.join("remote"))?;
    writeln!(stream, "{}", json!({"op":action,"operationId":id}))?;
    let mut events = BufReader::new(stream.try_clone()?);
    let mut output = tmt_cli_style::stream::stdout(json_output);
    loop {
        let mut line = String::new();
        if events.read_line(&mut line)? == 0 {
            return Err(RemoteError::new("REMOTE_IO", "Approval connection ended."));
        }
        let event: serde_json::Value = serde_json::from_str(&line)
            .map_err(|_| RemoteError::new("REMOTE_IO", "Invalid approval response."))?;
        if let Some(error) = event.get("error") {
            return Err(RemoteError::new(
                error["code"].as_str().unwrap_or("REMOTE_IO"),
                error["message"].as_str().unwrap_or("Approval refused."),
            ));
        }
        if json_output {
            writeln!(output, "{event}")?;
            output.flush()?;
        }
        if event["event"] != "held" {
            if !json_output {
                let terminal = output.terminal();
                tmt_cli_style::detail::write(
                    &mut output,
                    terminal,
                    "OPERATION",
                    &[
                        (
                            "state",
                            event["state"].as_str().unwrap_or("uncertain").into(),
                        ),
                        ("operation", id.clone()),
                    ],
                )?;
            }
            return Ok(());
        }
        if !json_output {
            let terminal = output.terminal();
            let details = [
                ("device", event["deviceName"].as_str().unwrap_or("").into()),
                ("source", event["clientId"].as_str().unwrap_or("").into()),
                (
                    "recipient",
                    event["recipientId"].as_str().unwrap_or("").into(),
                ),
                ("message", event["message"].as_str().unwrap_or("").into()),
            ];
            tmt_cli_style::detail::write(&mut output, terminal, "HELD MESSAGE", &details)?;
            output.flush()?;
            let mut prompt = tmt_cli_style::stream::stderr();
            write!(prompt, "Send this frozen message? [y/N] ")?;
            prompt.flush()?;
        }
        let mut answer = String::new();
        let read = std::io::stdin().read_line(&mut answer)?;
        let confirmed = read > 0
            && if json_output {
                tmt_remote::wire::strict_json(answer.as_bytes())
                    .is_some_and(|v| v == json!({"op":"confirm"}))
            } else {
                matches!(answer.trim(), "y" | "yes")
            };
        writeln!(
            stream,
            "{}",
            json!({"op":if confirmed {"confirm"}else{"refuse"}})
        )?;
    }
}
/// `tmt remote pair`: open the single offer on the running serve and relay
/// the owner's one confirmation. State is reached only through serve.
fn pair(
    json_output: bool,
    flag: open::Flag,
    mut policy: tmt_remote::pairing::PairingPolicy,
    expires: &str,
) -> Result<(), RemoteError> {
    let interaction = Interaction::detect(json_output);
    if !json_output && interaction.prompt() != Mode::Interactive {
        return Err(RemoteError::new(
            "REMOTE_CONFIRMATION_REQUIRED",
            "Pairing needs a terminal for the owner's confirmation, or --json.",
        ));
    }
    let stop = AtomicBool::new(false);
    let root = CoreClient::discover()?.storage_root(&stop)?;
    let root = std::fs::canonicalize(&root).map_err(|_| not_running())?;
    let loaded = settings::read_or_default(&root);
    let mut stream = control::connect(&root.join("remote"))?;
    stream.write_all(b"{\"op\":\"pair\"}\n")?;
    let mut events = BufReader::new(stream.try_clone()?);
    let answering = AtomicBool::new(false);
    let mut output = tmt_cli_style::stream::stdout(json_output);
    let mut paired = Err(RemoteError::new("REMOTE_PAIRING_ENDED", "Pairing ended."));
    let (selected, choice) = std::sync::mpsc::channel();
    let mut paired_name = String::new();
    let mut paired_member = None;
    loop {
        let mut line = String::new();
        if events.read_line(&mut line)? == 0 {
            break;
        }
        let mut event: serde_json::Value = serde_json::from_str(&line)
            .map_err(|_| RemoteError::new("REMOTE_IO", "Remote sent an invalid control line."))?;
        if let Some(error) = event.get("error") {
            return Err(RemoteError::new(
                error["code"].as_str().unwrap_or("REMOTE_IO"),
                error["message"].as_str().unwrap_or("Pairing failed."),
            ));
        }
        // Auto-upgrade can replace this CLI while an older serve is still running.
        // Refuse before exposing an offer that cannot honor the owner's narrowing.
        if event["event"] == "offer"
            && event["ownerPolicyVersion"] != tmt_remote::pairing::OWNER_POLICY_VERSION
        {
            return Err(control::outdated_serve());
        }
        if event["event"] == "candidate" {
            if !answering.load(Ordering::Acquire) {
                policy.expires_at_ms = pairing_expiry(expires, tmt_remote::pairing::now_ms()?)?;
            }
            if let Some(name) = &policy.name {
                event["proposedName"] = event["name"].clone();
                event["name"] = json!(name);
            }
            event["expiresAtMs"] = json!(policy.expires_at_ms);
        } else if event["event"] == "ended" && event["reason"] == "paired" {
            event["name"] = json!(paired_name);
            event["expiresAtMs"] = json!(policy.expires_at_ms);
        }
        if json_output {
            writeln!(output, "{event}")?;
            output.flush()?;
        }
        match event["event"].as_str() {
            Some("offer") if !json_output => {
                let terminal = output.terminal();
                let link = event["link"].as_str().unwrap_or("");
                // Opened first, so the result is a row of the same block as the link.
                let opened = open::open_link(link, flag, loaded.open(), json_output);
                let mut rows = vec![
                    ("link", link.to_owned()),
                    ("code", event["code"].as_str().unwrap_or("").into()),
                    ("expires", "in 10 minutes".into()),
                ];
                rows.extend(open_row(&opened));
                tmt_cli_style::detail::write(&mut output, terminal, "PAIR A DEVICE", &rows)?;
                output.flush()?;
                warn_settings(&loaded)?;
                if let open::Outcome::Failed(why) = opened {
                    let mut diagnostic = tmt_cli_style::stream::stderr();
                    let terminal = diagnostic.terminal();
                    tmt_cli_style::message::warning(
                        &mut diagnostic,
                        terminal,
                        &format!("Could not open the browser ({why}); use the link above"),
                        None,
                    )?;
                }
            }
            Some("candidate") => {
                paired_name = event["name"].as_str().unwrap_or("").to_owned();
                if !json_output {
                    let words: Vec<&str> = event["words"]
                        .as_array()
                        .into_iter()
                        .flatten()
                        .filter_map(serde_json::Value::as_str)
                        .collect();
                    let terminal = output.terminal();
                    tmt_cli_style::detail::write(
                        &mut output,
                        terminal,
                        "DEVICE",
                        &[
                            ("kind", event["kind"].as_str().unwrap_or("").into()),
                            ("origin", event["origin"].as_str().unwrap_or("").into()),
                            ("name", event["name"].as_str().unwrap_or("").into()),
                            ("words", words.join(" ")),
                            ("grant", pairing_grant_row(&policy, expires)),
                        ],
                    )?;
                    output.flush()?;
                }
                // One answer per offer, written back by its own thread so an
                // offer that ends first (expiry, refusal) is still reported.
                if !answering.swap(true, Ordering::AcqRel) {
                    let mut control = stream.try_clone()?;
                    let policy = policy.clone();
                    let selected = selected.clone();
                    std::thread::spawn(move || {
                        let selected_policy = pairing_answer(
                            &mut std::io::stdin().lock(),
                            &mut tmt_cli_style::stream::stderr(),
                            json_output,
                            policy,
                        );
                        let line = match selected_policy {
                            Ok(Some(policy)) => {
                                // Publish the choice before confirm: the owner's paired event
                                // cannot arrive before this write, so reporting never waits on stdin.
                                let _ = selected.send(policy.talk);
                                json!({"op":"confirm","policy":policy})
                            }
                            _ => json!({"op":"refuse"}),
                        };
                        let _ = writeln!(control, "{line}");
                    });
                }
            }
            Some("ended") => {
                let reason = event["reason"].as_str().unwrap_or("ended");
                paired = if reason == "paired" {
                    paired_member = event["memberId"].as_str().map(str::to_owned);
                    Ok(())
                } else {
                    Err(RemoteError::new(
                        "REMOTE_PAIRING_ENDED",
                        &format!("Pairing ended: {reason}."),
                    ))
                };
                break;
            }
            _ => {}
        }
    }
    if paired.is_ok() && !json_output {
        let terminal = output.terminal();
        let message = pairing_result(
            &paired_name,
            paired_member.as_deref(),
            choice.try_recv().unwrap_or(policy.talk),
            policy.hold,
        );
        tmt_cli_style::message::success(&mut output, terminal, &message)?;
    }
    paired
}
const PAIR_TRUST_PROMPT: &str = "Trust this device if the words match? [y/N] ";
const PAIR_TALK_PROMPT: &str = "Also allow this device to send to agents? [y/N] ";
fn pairing_result(name: &str, member: Option<&str>, talk: bool, hold: bool) -> String {
    if talk {
        format!(
            "Paired {name}. It can send to agents{}.",
            if hold { " · held" } else { "" }
        )
    } else if let Some(member) = member {
        format!(
            "Paired {name} as read only. To allow sending: tmt remote members sending {} on",
            tmt_remote::state::shell_quote(member)
        )
    } else {
        format!(
            "Paired {name} as read only. Run tmt remote members to find its member ID, then tmt remote members sending <member-id> on."
        )
    }
}
/// Owner flags resolve once when the candidate is shown; issuance rechecks the deadline.
fn pairing_expiry(value: &str, now_ms: u64) -> Result<Option<u64>, RemoteError> {
    if value == "never" {
        return Ok(None);
    }
    let invalid = || {
        RemoteError::new(
            "REMOTE_INPUT_INVALID",
            "--expires must be never or a positive integer followed by s, m, h or d (for example 1h or 7d).",
        )
    };
    let (digits, unit) = value
        .split_at_checked(value.len().saturating_sub(1))
        .ok_or_else(invalid)?;
    let factor = match unit {
        "s" => 1000,
        "m" => 60_000,
        "h" => 3_600_000,
        "d" => 86_400_000,
        _ => return Err(invalid()),
    };
    if digits.is_empty()
        || digits.starts_with('0')
        || !digits.bytes().all(|byte| byte.is_ascii_digit())
    {
        return Err(invalid());
    }
    digits
        .parse::<u64>()
        .ok()
        .and_then(|count| count.checked_mul(factor))
        .and_then(|duration| now_ms.checked_add(duration))
        .filter(|expiry| *expiry < 1 << 53)
        .map(Some)
        .ok_or_else(invalid)
}
fn pairing_grant_row(policy: &tmt_remote::pairing::PairingPolicy, expires: &str) -> String {
    let expiry = if expires == "never" {
        "no expiry".to_owned()
    } else {
        format!("expires in {expires}")
    };
    if !policy.talk {
        return format!("Read only · {expiry}");
    }
    format!(
        "Read and send · {} · {} · {expiry}",
        policy.agents.as_ref().map_or_else(
            || "all agents".into(),
            |ids| format!(
                "{} {}",
                ids.len(),
                if ids.len() == 1 { "agent" } else { "agents" }
            )
        ),
        if policy.hold { "held" } else { "direct" },
    )
}
/// Trust and sending are separate owner choices. JSON consumes only the trust
/// answer; its sending policy comes exclusively from the owner's explicit flag.
fn pairing_answer(
    input: &mut impl BufRead,
    prompt: &mut impl Write,
    json_output: bool,
    mut policy: tmt_remote::pairing::PairingPolicy,
) -> std::io::Result<Option<tmt_remote::pairing::PairingPolicy>> {
    if !json_output {
        write!(prompt, "{PAIR_TRUST_PROMPT}")?;
        prompt.flush()?;
    }
    let mut answer = String::new();
    if input.read_line(&mut answer)? == 0 || !matches!(answer.trim(), "y" | "yes" | "confirm") {
        return Ok(None);
    }
    if !json_output && !policy.talk {
        write!(prompt, "{PAIR_TALK_PROMPT}")?;
        prompt.flush()?;
        answer.clear();
        input.read_line(&mut answer)?;
        policy.talk = matches!(answer.trim(), "y" | "yes");
    }
    Ok(Some(policy))
}
/// The `open` row of the pairing detail block, present only when a browser was handed the link.
fn open_row(outcome: &open::Outcome) -> Option<(&'static str, String)> {
    matches!(outcome, open::Outcome::Opened).then(|| ("open", "opened in your browser".to_owned()))
}
fn warn_settings(loaded: &settings::RemoteSettings) -> Result<(), RemoteError> {
    if loaded.malformed {
        let mut output = tmt_cli_style::stream::stderr();
        let terminal = output.terminal();
        tmt_cli_style::message::warning(&mut output, terminal, settings::UNREADABLE, None)?;
    }
    Ok(())
}
fn settings_command(arguments: &clap::ArgMatches) -> Result<(), RemoteError> {
    let root = discovery_root()?;
    let loaded = match arguments.get_one::<String>("value") {
        Some(value) => match arguments.get_one::<String>("key").map(String::as_str) {
            Some("open") if matches!(value.as_str(), "on" | "off") => {
                settings::set_open(&root, value == "on")?
            }
            Some("remote-name") => settings::set_remote_name(&root, value)?,
            Some("sessions-per-device") => {
                let limit = if value == "off" {
                    None
                } else {
                    Some(
                        value
                            .parse::<usize>()
                            .ok()
                            .filter(|n| *n > 0 && n.to_string() == *value)
                            .ok_or_else(|| {
                                RemoteError::new(
                                    "REMOTE_INPUT_INVALID",
                                    "Session limit must be a positive integer or off.",
                                )
                            })?,
                    )
                };
                settings::set_sessions_per_device(&root, limit)?
            }
            _ => {
                return Err(RemoteError::new(
                    "REMOTE_INPUT_INVALID",
                    "Browser opening must be on or off.",
                ));
            }
        },
        None => settings::read_or_default(&root),
    };
    let json_output = arguments.get_flag("json");
    let mut output = tmt_cli_style::stream::stdout(json_output);
    if json_output {
        let mut value = loaded.json();
        value["remoteName"] = json!(loaded.remote_name());
        writeln!(output, "{}", value)?;
    } else {
        let terminal = output.terminal();
        tmt_cli_style::detail::write(
            &mut output,
            terminal,
            "REMOTE SETTINGS",
            &[
                (
                    "remote-name",
                    loaded.remote_name().unwrap_or("not set").to_owned(),
                ),
                (
                    "open",
                    format!(
                        "{} ({})",
                        if loaded.open() { "on" } else { "off" },
                        loaded.source()
                    ),
                ),
                (
                    "sessions-per-device",
                    format!(
                        "{} ({})",
                        loaded
                            .sessions_per_device()
                            .map_or_else(|| "off (unlimited)".into(), |n| n.to_string()),
                        loaded.sessions_source()
                    ),
                ),
            ],
        )?;
        warn_settings(&loaded)?;
    }
    Ok(())
}
/// Whether any subcommand on the chain asked for `--json`.
fn wants_json(matches: &clap::ArgMatches) -> bool {
    matches.subcommand().is_some_and(|(_, m)| {
        m.try_get_one::<bool>("json").ok().flatten() == Some(&true) || wants_json(m)
    })
}
fn not_running() -> RemoteError {
    RemoteError::new(
        "REMOTE_NOT_RUNNING",
        "Remote is not running; start it with tmt remote serve.",
    )
}
fn main() -> ExitCode {
    let words: Vec<String> = std::env::args().skip(1).collect();
    let grammar = grammar();
    if let Route::Help(mut command) = tmt_cli_style::route(&grammar, &words) {
        let _ = command.print_help();
        return ExitCode::SUCCESS;
    }
    let matches = match grammar.try_get_matches() {
        Ok(m) => m,
        Err(e) => {
            let success = matches!(
                e.kind(),
                clap::error::ErrorKind::DisplayHelp | clap::error::ErrorKind::DisplayVersion
            );
            let _ = e.print();
            return if success {
                ExitCode::SUCCESS
            } else {
                ExitCode::FAILURE
            };
        }
    };
    match run(&matches) {
        Ok(()) => ExitCode::SUCCESS,
        Err(error) => {
            if error.code == "REMOTE_SYNC_REPORTED" {
                return ExitCode::FAILURE;
            }
            if (matches.subcommand_name() == Some("launch") || wants_json(&matches))
                && error.code != "REMOTE_READY_OUTPUT"
            {
                let mut value = error.json_value();
                if matches.subcommand_name() == Some("launch") {
                    value["version"] = json!(1);
                }
                let _ = writeln!(tmt_cli_style::stream::stdout(true), "{}", value);
            } else {
                let mut output = tmt_cli_style::stream::stderr();
                let terminal = output.terminal();
                let mut hints = error.hint.as_deref().unwrap_or("").lines();
                let _ = tmt_cli_style::message::error(
                    &mut output,
                    terminal,
                    &error.message,
                    hints.next(),
                );
                for hint in hints {
                    let _ = tmt_cli_style::message::hint(&mut output, terminal, hint);
                }
            }
            ExitCode::FAILURE
        }
    }
}

#[cfg(test)]
mod cli_style_allowlist;

#[cfg(test)]
mod tests {
    use super::{cli_style_allowlist, grammar, open::Outcome, open_row};

    #[test]
    fn members_cli_registers_the_people_command() {
        let parsed = grammar().try_get_matches_from(["tmt-remote", "members", "--json"]);
        assert!(
            parsed.is_ok(),
            "members must be a registered public command: {parsed:?}"
        );
    }

    #[test]
    fn members_cli_person_and_exact_machine_actions_parse_separately() {
        for words in [
            vec![
                "tmt-remote",
                "members",
                "rename",
                "person",
                "New person",
                "--json",
            ],
            vec![
                "tmt-remote",
                "members",
                "sending",
                "person",
                "on",
                "--member-revision",
                "2",
                "--json",
            ],
            vec!["tmt-remote", "members", "revoke", "person", "--json"],
            vec![
                "tmt-remote",
                "members",
                "rename-machine",
                "client-id",
                "Laptop",
                "--json",
            ],
            vec![
                "tmt-remote",
                "members",
                "remove-machine",
                "client-id",
                "--grant-revision",
                "2",
                "--json",
            ],
            vec!["tmt-remote", "members", "designate", "client-id", "--json"],
            vec!["tmt-remote", "members", "undesignate", "--json"],
        ] {
            assert!(grammar().try_get_matches_from(words).is_ok());
        }
        assert!(
            grammar()
                .try_get_matches_from(["tmt-remote", "members", "remove-machine"])
                .is_err()
        );
    }

    #[test]
    fn members_cli_rejects_removed_devices_without_an_alias() {
        for words in [
            vec!["tmt-remote", "devices", "--json"],
            vec!["tmt-remote", "devices", "talk", "client-id", "on", "--json"],
            vec!["tmt-remote", "devices", "designate", "client-id", "--json"],
        ] {
            assert!(grammar().try_get_matches_from(words).is_err());
        }
        assert!(
            grammar()
                .try_get_matches_from([
                    "tmt-remote",
                    "members",
                    "terminal-command",
                    "client-id",
                    "on"
                ])
                .is_err()
        );
        let help = grammar().render_long_help().to_string();
        assert!(!help.contains("\n  devices "));
        assert!(help.contains("members"));
    }

    #[test]
    fn hidden_commands_are_listed_with_a_reason_and_double_underscore_commands_are_hidden() {
        let report = tmt_cli_style::audit::hidden_report(
            &grammar(),
            &["tmt", "remote"],
            cli_style_allowlist::HIDDEN,
        );
        assert!(report.is_empty(), "{}", report.join("\n"));
    }

    #[test]
    fn trust_confirmation_and_sending_choice_are_separate_and_default_to_read_only() {
        use tmt_remote::pairing::PairingPolicy;
        for (text, delta) in [
            ("never", None),
            ("1s", Some(1000)),
            ("1h", Some(3_600_000)),
            ("7d", Some(604_800_000)),
        ] {
            assert_eq!(
                super::pairing_expiry(text, 100).unwrap(),
                delta.map(|ms| ms + 100)
            );
        }
        for text in [
            "",
            "0s",
            "01h",
            "-1h",
            "1",
            "1.5h",
            "1w",
            "never ",
            "99999999999999999999d",
            "é",
        ] {
            assert_eq!(
                super::pairing_expiry(text, 100).unwrap_err().code,
                "REMOTE_INPUT_INVALID"
            );
        }
        assert!(super::pairing_expiry("1h", (1 << 53) - 1).is_err());
        for json in [false, true] {
            let matches = super::grammar()
                .try_get_matches_from(if json {
                    vec![
                        "tmt-remote",
                        "pair",
                        "--name",
                        "Owner tablet",
                        "--expires",
                        "7d",
                        "--json",
                    ]
                } else {
                    vec![
                        "tmt-remote",
                        "pair",
                        "--name",
                        "Owner tablet",
                        "--expires",
                        "7d",
                    ]
                })
                .unwrap();
            let pair = matches.subcommand().unwrap().1;
            assert_eq!(pair.get_one::<String>("name").unwrap(), "Owner tablet");
            assert_eq!(pair.get_one::<String>("expires").unwrap(), "7d");
            let policy = PairingPolicy {
                name: Some("Owner tablet".into()),
                expires_at_ms: Some(604_800_100),
                ..Default::default()
            };
            let mut prompts = Vec::new();
            let selected = super::pairing_answer(
                &mut "confirm\nn\n".as_bytes(),
                &mut prompts,
                json,
                policy.clone(),
            )
            .unwrap()
            .unwrap();
            assert_eq!(
                serde_json::to_value(selected).unwrap(),
                serde_json::to_value(policy).unwrap()
            );
            assert_eq!(
                prompts,
                if json {
                    Vec::new()
                } else {
                    format!("{}{}", super::PAIR_TRUST_PROMPT, super::PAIR_TALK_PROMPT).into_bytes()
                }
            );
        }
        for (input, json, opt_in, expected, second) in [
            ("y\nn\n", false, false, Some(false), true),
            ("y\n\n", false, false, Some(false), true),
            ("y\ny\n", false, false, Some(true), true),
            ("y\n", false, true, Some(true), false),
            ("confirm\n", true, false, Some(false), false),
            ("confirm\n", true, true, Some(true), false),
            ("n\n", false, false, None, false),
            ("y\n", false, false, Some(false), true),
            ("", false, false, None, false),
        ] {
            let mut prompts = Vec::new();
            let answer = super::pairing_answer(
                &mut input.as_bytes(),
                &mut prompts,
                json,
                PairingPolicy {
                    talk: opt_in,
                    ..Default::default()
                },
            )
            .unwrap();
            assert_eq!(answer.map(|policy| policy.talk), expected);
            let expected_prompt = if json {
                "".into()
            } else if second {
                format!("{}{}", super::PAIR_TRUST_PROMPT, super::PAIR_TALK_PROMPT)
            } else {
                super::PAIR_TRUST_PROMPT.to_owned()
            };
            assert_eq!(String::from_utf8(prompts).unwrap(), expected_prompt);
        }
        assert_eq!(
            super::pairing_grant_row(&PairingPolicy::default(), "never"),
            "Read only · no expiry"
        );
        assert_eq!(
            super::pairing_grant_row(
                &PairingPolicy {
                    talk: true,
                    ..Default::default()
                },
                "never"
            ),
            "Read and send · all agents · direct · no expiry"
        );
        assert_eq!(
            super::pairing_grant_row(
                &PairingPolicy {
                    talk: true,
                    hold: true,
                    agents: Some(vec!["11111111-1111-4111-8111-111111111111".into()]),
                    ..Default::default()
                },
                "never"
            ),
            "Read and send · 1 agent · held · no expiry"
        );
        assert_eq!(
            super::pairing_result("Fixture device", Some("member's id"), false, false),
            "Paired Fixture device as read only. To allow sending: tmt remote members sending 'member'\\''s id' on"
        );
        for (talk, hold, expected) in [
            (
                false,
                false,
                "Paired Fixture device as read only. Run tmt remote members to find its member ID, then tmt remote members sending <member-id> on.",
            ),
            (true, false, "Paired Fixture device. It can send to agents."),
            (
                true,
                true,
                "Paired Fixture device. It can send to agents · held.",
            ),
        ] {
            assert_eq!(
                super::pairing_result("Fixture device", None, talk, hold),
                expected
            );
        }
    }

    #[test]
    fn only_a_handed_over_link_gets_an_open_row() {
        assert_eq!(
            open_row(&Outcome::Opened),
            Some(("open", "opened in your browser".to_owned()))
        );
        for outcome in [
            Outcome::Skipped,
            Outcome::NoOpener,
            Outcome::Failed("exit 9".into()),
        ] {
            assert_eq!(open_row(&outcome), None);
        }
    }
}
