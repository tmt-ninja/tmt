//! Member settings grammar, admitted before Core discovery or file effects.

use clap::{Arg, ArgAction, ArgGroup, Command};
use tmt_cli_style::{CommandSpec, Example, OutputModes};

const ROOT: CommandSpec = CommandSpec {
    name: "digest",
    summary: "Set a member's digest mode",
    examples: &[
        Example {
            command: "tmt digest worker 5m",
            note: "Save an interval for a member",
        },
        Example {
            command: "tmt digest worker auto --max-wait 90s --max-count 3",
            note: "Auto for this member, sent after 90 seconds or 3 held messages",
        },
        Example {
            command: "tmt digest worker default",
            note: "Remove the member setting and inherit the global default",
        },
    ],
    outputs: OutputModes::Human,
    details: "Use a duration, auto or off to save a member override (off delivers messages normally). With auto, --max-wait (30s to 1h, default 5m) and --max-count (1 to 100, default 5) set when a hold must end; a value left out keeps the stored one, then the global one, then the default. Use default to remove it and inherit the global default. Set the global default with tmt digest global; the flush count (flushCount) is configured in digest.toml. Run tmt digest tick once a minute to apply settings and deliver due digests; Core still checks that each member is ready to receive them.",
};

const GLOBAL: CommandSpec = CommandSpec {
    name: "global",
    summary: "Turn Digest on or off for everyone, or set the global default mode",
    examples: &[
        Example {
            command: "tmt digest global off",
            note: "Send every message one by one; all stored settings are kept",
        },
        Example {
            command: "tmt digest global on",
            note: "Batch again with the settings you had",
        },
        Example {
            command: "tmt digest global auto --max-wait 90s --max-count 5",
            note: "Auto for everyone without their own setting, ending a hold after 90 seconds or 5 messages",
        },
    ],
    outputs: OutputModes::Human,
    details: "A mode (auto or a duration such as 10m) saves what every member without its own setting inherits, turns Digest on, and records who set it; that person's messages pass the hold of every member that inherits it. A person marked with tmt identity meta set user true already passes every hold and does not need this. Without a caller identity nothing is recorded. off turns Digest off for everyone: nothing is held or merged, held messages are sent now, and no stored member or default setting changes. on turns it back on with the settings you had. A tick starts now to apply the change without waiting for the next minute. The switch is the enabled key in digest.toml (absent means on). With auto, --max-wait (30s to 1h, default 5m) and --max-count (1 to 100, default 5) set the caps of every auto member that has none of its own; they stay stored when the default later changes.",
};

const TICK: CommandSpec = CommandSpec {
    name: "tick",
    summary: "Run the unified finite clock, including Digest delivery",
    examples: &[Example {
        command: "tmt digest tick",
        note: "Run jobs and Digest for this minute through Core",
    }],
    outputs: OutputModes::Human,
    details: "This entry forwards to the unified tmt tick owner. A competing clock refuses with its current holder. Each finite run observes jobs and Digest delivery until this minute ends. With an interval, held messages are delivered once the oldest has waited that long, or sooner when the flush count is reached. With auto, messages are held while the member is busy and delivered as one digest when it is idle or its turn ends, and at the latest once five are held or the oldest has waited five minutes; the tick keeps the hold alive, so without it auto falls back to normal delivery within two minutes. off delivers messages normally.",
};

const SKILL: CommandSpec = CommandSpec {
    name: "skill",
    summary: "Print the bundled Digest skill",
    examples: &[Example {
        command: "tmt digest skill",
        note: "Read the bundled instructions",
    }],
    outputs: OutputModes::Human,
    details: "Prints the exact bundled skill without Core discovery or storage access.",
};

const STATUS: CommandSpec = CommandSpec {
    name: "status",
    summary: "Read digest settings, held messages and labels for all members",
    examples: &[Example {
        command: "tmt digest status --json",
        note: "Read one status document without changing settings or delivering messages",
    }],
    outputs: OutputModes::Json,
    details: "Reads Core identities and held-message stats in batches. Unavailable stats stay unknown. Savings estimate context inputs avoided since Digest collection began, never billed tokens. This command does not tick or deliver messages.",
};

const DECISIONS: CommandSpec = CommandSpec {
    name: "decisions",
    summary: "List the delivery decisions each tick recorded, or report what the digests saved",
    examples: &[
        Example {
            command: "tmt digest decisions --json",
            note: "List the last 24 hours of recorded decisions as one JSON document",
        },
        Example {
            command: "tmt digest decisions --report --json",
            note: "Turns saved and delay against delivering every message on its own",
        },
        Example {
            command: "tmt digest decisions --report --recompute 20m --json",
            note: "Also estimate what a 20m interval would have done",
        },
    ],
    outputs: OutputModes::Json,
    details: "Each row names the rule that decided a member (interval_deadline, flush_count, auto_hold, auto_cap, auto_idle_point (rows recorded before auto held messages), off or not_due), the held count and oldest held age it saw, and Core's answer to the delivery opportunity. Rows hold counts and times only, never message text. A row is written when a member's rule, answer or oldest held message changes, and holds until that member's next row. With --report, every member and the total show the messages delivered, the deliveries that took them (the baseline is one delivery per message), the turns saved (an upper bound, because a busy agent may combine queued messages anyway), and the delay from arrival to delivery; --recompute INTERVAL adds the same figures for that interval, estimated from arrival times only, so its delay is a lower bound and it compares rules rather than predicting them. This command does not tick or deliver messages.",
};

const USAGE: CommandSpec = CommandSpec {
    name: "usage",
    summary: "Report token usage, account limits and message flow",
    examples: &[Example {
        command: "tmt digest usage report --json",
        note: "Read the last 24 hours as one JSON document",
    }],
    outputs: OutputModes::Human,
    details: "Reads Core only; Digest keeps no usage store.",
};

const REPORT: CommandSpec = CommandSpec {
    name: "report",
    summary: "Report token usage, account limits and message flow for all members",
    examples: &[
        Example {
            command: "tmt digest usage report --json",
            note: "Read the last 24 hours as one JSON document",
        },
        Example {
            command: "tmt digest usage report --since 7d --csv usage",
            note: "Export the week's token usage per member and model as CSV",
        },
        Example {
            command: "tmt digest usage report --from 2026-12-01T00:00:00+08:00 --json",
            note: "Read spend per provider since the start of a billing period",
        },
    ],
    outputs: OutputModes::Json,
    details: "Windows end at the last completed 5-minute boundary (window.toMs). Missing evidence is reported as unavailable, never as zero; Claude account limits are unavailable because Core has no source for them. CSV rows equal the JSON rows; a text cell starting with =, +, -, @, tab or carriage return gets a leading ' so a spreadsheet never reads it as a formula.",
};

/// The two `auto` caps, validated before any write.
fn cap_args(command: Command) -> Command {
    command
        .arg(
            Arg::new("max-wait")
                .long("max-wait")
                .value_name("DURATION")
                .help("With auto: end a hold after this long (30s to 1h, default 5m)")
                .value_parser(|text: &str| {
                    crate::settings::max_wait(text)
                        .map(|_| text.to_owned())
                        .map_err(|error| error.message)
                }),
        )
        .arg(
            Arg::new("max-count")
                .long("max-count")
                .value_name("COUNT")
                .help("With auto: end a hold at this many messages (1 to 100, default 5)")
                .value_parser(|text: &str| {
                    text.parse::<u64>()
                        .map_err(|_| {
                            "The most messages held must be a whole number from 1 to 100".to_owned()
                        })
                        .and_then(|count| {
                            crate::settings::max_count(count).map_err(|error| error.message)
                        })
                }),
        )
}

pub fn command() -> Command {
    tmt_cli_style::command(&ROOT)
        .bin_name("tmt digest")
        .version(env!("CARGO_PKG_VERSION"))
        .subcommand_negates_reqs(true)
        .subcommand(
            cap_args(tmt_cli_style::command(&GLOBAL)).arg(
                Arg::new("value")
                    .value_name("on|off|auto|DURATION")
                    .required(true)
                    .help("on or off for everyone, or auto or a duration such as 30s, 5m or 1h")
                    .value_parser(|text: &str| {
                        if text == "on" {
                            return Ok(text.to_owned());
                        }
                        match crate::settings::Mode::parse(text) {
                            Ok(_) => Ok(text.to_owned()),
                            Err(error) => Err(error.message),
                        }
                    }),
            ),
        )
        .subcommand(tmt_cli_style::command(&TICK)
            .arg(clap::Arg::new("component-lease").long("component-lease").hide(true)
                .requires("component-until-ms").help("Run only under the exact unified clock parent lease"))
            .arg(clap::Arg::new("component-until-ms").long("component-until-ms").hide(true)
                .requires("component-lease").value_parser(clap::value_parser!(u64).range(1..=9_007_199_254_740_991))
                .help("Stop before the parent clock minute ends")))
        .subcommand(tmt_cli_style::command(&SKILL))
        .subcommand(
            tmt_cli_style::command(&USAGE)
                .subcommand_required(true)
                .subcommand(
                    tmt_cli_style::command(&REPORT)
                        .arg(
                            Arg::new("since")
                                .long("since")
                                .default_value("24h")
                                .value_parser(["24h", "7d", "30d"])
                                .help("Window ending at the last completed 5-minute boundary"),
                        )
                        .arg(
                            Arg::new("from")
                                .long("from")
                                .value_name("RFC3339")
                                .value_parser(|text: &str| {
                                    crate::usage::parse_instant(text).ok_or_else(|| {
                                        "Use an RFC 3339 instant such as 2026-12-01T00:00:00+08:00"
                                            .to_owned()
                                    })
                                })
                                .conflicts_with_all(["since", "csv"])
                                .help("Report from this instant (at most 32 days ago) to now, with spend per provider"),
                        )
                        .arg(
                            Arg::new("json")
                                .long("json")
                                .action(ArgAction::SetTrue)
                                .help("Output one JSON document"),
                        )
                        .arg(
                            Arg::new("csv")
                                .long("csv")
                                .value_name("TABLE")
                                .value_parser(["usage", "credits", "exchange"])
                                .help("Output one CSV table: usage, credits or exchange"),
                        )
                        .group(ArgGroup::new("format").args(["json", "csv"]).required(true)),
                ),
        )
        .subcommand(
            tmt_cli_style::command(&DECISIONS)
                .arg(
                    Arg::new("since")
                        .long("since")
                        .default_value("24h")
                        .value_parser(["24h", "7d", "30d"])
                        .help("Window ending now"),
                )
                .arg(
                    Arg::new("report")
                        .long("report")
                        .action(ArgAction::SetTrue)
                        .help("Report the turns the delivered digests saved, instead of listing decisions"),
                )
                .arg(
                    Arg::new("recompute")
                        .long("recompute")
                        .value_name("INTERVAL")
                        .requires("report")
                        .help("Also estimate the same arrivals under another interval, such as 20m")
                        .value_parser(|text: &str| match crate::settings::Mode::parse(text) {
                            Ok(crate::settings::Mode::Interval { .. }) => Ok(text.to_owned()),
                            Ok(_) => Err("auto and off cannot be recomputed; give a duration such as 20m".to_owned()),
                            Err(error) => Err(error.message),
                        }),
                )
                .arg(
                    Arg::new("flush-count")
                        .long("flush-count")
                        .value_name("N")
                        .requires("recompute")
                        .help("Flush count for the recomputed interval (default: the configured one)")
                        .value_parser(clap::value_parser!(u64).range(1..=1_000_000)),
                )
                .arg(
                    Arg::new("json")
                        .long("json")
                        .required(true)
                        .action(ArgAction::SetTrue)
                        .help("Output one JSON document"),
                ),
        )
        .subcommand(
            tmt_cli_style::command(&STATUS)
                .arg(
                    Arg::new("window")
                        .long("window")
                        .default_value(crate::history::Window::Day.text())
                        .value_parser(crate::history::Window::ALL.map(crate::history::Window::text))
                        .help("Savings window ending at the collected evidence watermark"),
                )
                .arg(
                    Arg::new("max-buckets")
                        .long("max-buckets")
                        .value_name("N")
                        .value_parser(
                            clap::value_parser!(u64).range(1..=crate::history::MAX_BUCKETS),
                        )
                        .help("Cut savings.series as Core's consumption.history maxBuckets does (1-720; not with lifetime)"),
                )
                .arg(
                    Arg::new("json")
                        .long("json")
                        .required(true)
                        .action(ArgAction::SetTrue)
                        .help("Output one JSON document"),
                ),
        )
        .arg(tmt_cli_style::version_arg(ArgAction::Version))
        .arg(
            Arg::new("member")
                .value_name("MEMBER")
                .required(true)
                .requires("value")
                .help("Saved identity name or UUID"),
        )
        .args(cap_args(Command::new("caps")).get_arguments().cloned())
        .arg(
            Arg::new("value")
                .value_name("DURATION|auto|off|default")
                .required(true)
                .requires("member")
                .help("Duration such as 30s, 5m or 1h, or auto, off or default")
                .value_parser(|text: &str| {
                    crate::settings::MemberSetting::parse(text)
                        .map(|_| text.to_owned())
                        .map_err(|error| error.message)
                }),
        )
}
