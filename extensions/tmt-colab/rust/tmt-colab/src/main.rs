mod cli_attachments;
mod cli_block;
mod cli_compact;
mod cli_dashboard;
mod cli_design;
mod cli_edit_hint;
mod cli_edit_locks;
mod cli_grammar;
mod cli_layout;
mod cli_management;
mod cli_metadata;
mod cli_page_check;
mod cli_patch;
mod cli_pins;
mod cli_projects;
mod cli_read;
mod cli_storage;
mod cli_template;
mod cli_threads;
mod cli_work;
mod door;
mod open;
mod reach;
mod serve;
mod settings_cli;
mod status;
mod supervisor;
const IPC_RESPONSE_BYTES: usize = 8192;
const SKILL: &str = include_str!("../../../skills/tmt-colab/SKILL.md");
/// The other skills installed with Colab, printed by name like a reference.
const COMPANION_SKILLS: &[(&str, &str)] = &[(
    "tmt-design-system",
    include_str!("../../../skills/tmt-design-system/SKILL.md"),
)];
const SKILL_REFERENCES: &[(&str, &str)] = &[
    (
        "attachments",
        include_str!("../../../skills/tmt-colab/references/attachments.md"),
    ),
    (
        "components",
        include_str!("../../../skills/tmt-colab/references/components.md"),
    ),
    (
        "editing",
        include_str!("../../../skills/tmt-colab/references/editing.md"),
    ),
    (
        "legacy-html",
        include_str!("../../../skills/tmt-colab/references/legacy-html.md"),
    ),
    (
        "layout",
        include_str!("../../../skills/tmt-colab/references/layout.md"),
    ),
    (
        "links",
        include_str!("../../../skills/tmt-colab/references/links.md"),
    ),
    (
        "page-style",
        include_str!("../../../skills/tmt-colab/references/page-style.md"),
    ),
    (
        "projects",
        include_str!("../../../skills/tmt-colab/references/projects.md"),
    ),
    (
        "questions",
        include_str!("../../../skills/tmt-colab/references/questions.md"),
    ),
    (
        "reading",
        include_str!("../../../skills/tmt-colab/references/reading.md"),
    ),
    (
        "reviews",
        include_str!("../../../skills/tmt-colab/references/reviews.md"),
    ),
    (
        "runtime",
        include_str!("../../../skills/tmt-colab/references/runtime.md"),
    ),
    (
        "templates",
        include_str!("../../../skills/tmt-colab/references/templates.md"),
    ),
    (
        "dashboard",
        include_str!("../../../skills/tmt-colab/references/dashboard.md"),
    ),
    (
        "work",
        include_str!("../../../skills/tmt-colab/references/work.md"),
    ),
    (
        "blocks",
        include_str!("../../../skills/tmt-colab/references/blocks.md"),
    ),
    (
        "composition",
        include_str!("../../../skills/tmt-colab/references/composition.md"),
    ),
];
use clap::{Arg, ArgAction, Command};
use serde_json::json;
use std::{
    io::Write,
    process::ExitCode,
    sync::{Arc, atomic::AtomicBool},
};
use tmt_cli_style::{CommandSpec, Example, OutputModes, Route};
use tmt_colab::{
    Result, core,
    keyring::{Keyring, Layout},
    store::Store,
};

/// `--open` / `--no-open`: per command, over the `open` setting.
fn open_args(command: Command) -> Command {
    command
        .arg(
            Arg::new("open")
                .long("open")
                .action(ArgAction::SetTrue)
                .overrides_with("no-open")
                .help("Open the link in your browser even when the setting or environment says not to"),
        )
        .arg(
            Arg::new("no-open")
                .long("no-open")
                .action(ArgAction::SetTrue)
                .overrides_with("open")
                .help("Only print the link"),
        )
}
fn grammar() -> Command {
    const ROOT: CommandSpec = CommandSpec {
        name: "colab",
        summary: "Local collaborative-space pilot",
        examples: &[
            Example {
                command: "tmt colab serve",
                note: "Run the space; stop it with tmt colab stop",
            },
            Example {
                command: "tmt colab page create --title Notes --json",
                note: "Create a page and print its link",
            },
            Example {
                command: "tmt colab share mode 10000000-0000-4000-8000-000000000001 link --yes",
                note: "Allow read-only share links for a page",
            },
        ],
        outputs: OutputModes::Human,
        details: "Every command that names a page prints its full link: give that link to the person, not JSON. The space is reached through tmt remote, which mounts it for paired browsers. Serve the bundled browser app, or build it for local development. Local root-authorized management uses the same owner service as mounted browser requests.",
    };
    const SKILL_COMMAND: CommandSpec = CommandSpec {
        name: "skill",
        summary: "Print the bundled Colab agent skill",
        examples: &[Example {
            command: "tmt colab skill",
            note: "Read the exact instructions shipped with this executable",
        }],
        outputs: OutputModes::Human,
        details: "Prints the canonical skill bytes without core discovery, storage access or a running server. Install through tmt extension install colab --skills; this command only reads the embedded instructions. An optional reference name prints its exact bundled bytes; tmt-design-system prints the companion skill for using design systems.",
    };
    const HOSTING_BUNDLE: CommandSpec = CommandSpec {
        name: "hosting-bundle",
        summary: "Print the manifest of this release's hosted files",
        examples: &[Example {
            command: "tmt colab hosting-bundle --json",
            note: "Read public file paths and integrity metadata for Remote deployment",
        }],
        outputs: OutputModes::Json,
        details: "Returns absolute paths, lengths, digests, content types and CSP for the installed plain hosted tree (dev: dist-hosted). No asset bytes, copy, core discovery, app override, storage or network. An executable built without a hosted inventory returns COLAB_UNAVAILABLE.",
    };
    const SERVE: CommandSpec = CommandSpec {
        name: "serve",
        summary: "Serve a local space in the background",
        examples: &[
            Example {
                command: "tmt colab serve",
                note: "Serve the space on its owner-only socket for tmt remote",
            },
            Example {
                command: "tmt colab serve --foreground",
                note: "Keep the serve attached to this terminal until Ctrl-C",
            },
            Example {
                command: "tmt colab serve --background --json",
                note: "For an agent: print one status line and keep serving",
            },
        ],
        outputs: OutputModes::HumanAndJson,
        details: "Human output starts in the background and returns once the space and the Remote door are ready; use tmt colab stop to end it.\n--foreground keeps the serve owned by this command until Ctrl-C or SIGTERM. Bare --json remains foreground; use --background --json to detach.\nRunning it again while it serves shows the running page and opens it per your settings; --json reports COLAB_ALREADY_SERVING.\nListens only on <data root>/colab/door.sock. Attaches to a running Remote door, or starts tmt remote serve itself, and prints the state and the next step (pairing for page access stays explicit: tmt remote pair; sending to agents requires tmt remote pair --talk or enabling sending in Remote settings).\nStopping closes the socket, its workers and tunnels, then stops a door it started; an attached door keeps running.",
    };
    const DEPLOY_DECLARATION: CommandSpec = CommandSpec {
        name: "deploy-declaration",
        summary: "Print Colab's Firestore backend declaration",
        examples: &[Example {
            command: "tmt colab deploy-declaration --json",
            note: "Read the declaration and admission Rules compiled into this executable",
        }],
        outputs: OutputModes::Json,
        details: "For tmt remote deploy firestore, which runs it through the installed tmt. One strict JSON object, a pure function of this executable: it reads no Colab state, network or provider and changes nothing.",
    };
    const STOP: CommandSpec = CommandSpec {
        name: "stop",
        summary: "Stop the running tmt colab serve",
        examples: &[Example {
            command: "tmt colab stop",
            note: "Ask the serving Colab to shut down, then wait until it has",
        }],
        outputs: OutputModes::HumanAndJson,
        details: "Asks the serving process over its owner-only socket, never by signalling a pid. A Remote door that serve started stops with it; a door it only attached to keeps running. Pairings and data are untouched. Not running is not an error.",
    };
    const OPEN: CommandSpec = CommandSpec {
        name: "open",
        summary: "Open the existing space or a page in your browser",
        examples: &[
            Example {
                command: "tmt colab open",
                note: "Open the running space home",
            },
            Example {
                command: "tmt colab open 10000000-0000-4000-8000-000000000001",
                note: "Open an existing page; a unique UUID prefix also works",
            },
        ],
        outputs: OutputModes::HumanAndJson,
        details: "Omit PAGE for the existing space home. With PAGE, --block ID opens at an existing block on a page of blocks. This explicit request opens even without a terminal or with the automatic-open setting off, but under an agent (TMT_AGENT set) it only prints the link unless --open is passed. --no-open and --json only print link facts. Uses the running Colab and Remote services; never starts another service, pairs a browser or changes page access. If Colab is stopped, run tmt colab serve. Missing, deleted or ambiguous pages are refused before opening.",
    };
    const SETTINGS: CommandSpec = CommandSpec {
        name: "settings",
        summary: "Show or change Colab settings",
        examples: &[
            Example {
                command: "tmt colab settings",
                note: "Show each setting and where its value comes from",
            },
            Example {
                command: "tmt colab settings page-expiry 90",
                note: "Archive pages after 90 days without activity",
            },
        ],
        outputs: OutputModes::HumanAndJson,
        details: "open (default on) controls whether serve and page create open the link in your browser. Page create opens even without a terminal or with --json; serve skips in those modes. Automatic opening is skipped in CI, in an SSH session without a display and when no opener is installed; --open and --no-open override it per command. page-expiry DAYS (default 180) is how many days without activity (an edit, a comment or a reply, never a read) a page may sit before serve archives it; page-expiry off never archives, page-expiry default restores 180, and a page's own retention overrides it. Stored in <data root>/colab/settings.json.",
    };
    const SPACES: CommandSpec = CommandSpec {
        name: "spaces",
        summary: "List the local space and its running state",
        examples: &[Example {
            command: "tmt colab spaces --json",
            note: "Read configured local-space metadata",
        }],
        outputs: OutputModes::HumanAndJson,
        details: "Uses only the extension subtree of core's reported data directory.",
    };
    const EXPORT: CommandSpec = CommandSpec {
        name: "export",
        summary: "Export a page as unencrypted HTML and a manifest",
        examples: &[Example {
            command: "tmt colab export 10000000-0000-4000-8000-000000000001 --json",
            note: "Create a private UUID-named export directory",
        }],
        outputs: OutputModes::HumanAndJson,
        details: "This creates an unencrypted copy of the page. Anyone with these files can read it.\nA dashboard exports shell.json in place of page.html. The export includes conversations.json, conversations.md, manifest.json and an attachments/ directory in a new UUID subdirectory of --dir (default: current directory). The parent must exist; aliases resolve to a canonical path. Created entries cannot be symlinks; parent traversal and overwrite are refused. The conversations files hold the page's verified threads, comments and Ask conversations for the current epoch (names and times are labels). The manifest lists every attachment of the page; each file is read through the running serve under current access, so an attachment that cannot be read is listed as missing or unavailable with its reason and nothing of it is written. Without tmt colab serve every attachment is unavailable. For a standalone copy of a page following a space design system draft, export from the browser or lock the page to a published release and export again. Archived or deleted pages cannot be exported yet.",
    };
    const PAGE: CommandSpec = CommandSpec {
        name: "page",
        summary: "Create, read and write local pages",
        examples: &[
            Example {
                command: "tmt colab page create --title Notes --json",
                note: "Create a private page and print its link",
            },
            Example {
                command: "tmt colab page title 10000000-0000-4000-8000-000000000001 Plans --json",
                note: "Rename the page",
            },
        ],
        outputs: OutputModes::Human,
        details: "Root-local page access using existing encrypted state.",
    };
    const CREATE: CommandSpec = CommandSpec {
        name: "create",
        summary: "Create a private local page",
        examples: &[Example {
            command: "tmt colab page create --title Notes --json",
            note: "Create a page editable by your registered owner browsers",
        }],
        outputs: OutputModes::HumanAndJson,
        details: "Creates an empty structured page by default; edit it with tmt colab block. Use --html --reason TEXT for an HTML page, with --file, --layout or --template as needed. Use --file - for bounded UTF-8 stdin. Initializes a fresh local space when needed and commits through the owner service. While a Remote door runs, the page opens in the owner's browser unless --no-open, the open setting or the environment says not to. JSON includes opened and the shortLink fallback. HTML source findings print as warnings; --strict refuses before creation.",
    };
    const WRITE: CommandSpec = CommandSpec {
        name: "write",
        summary: "Existing pages must use anchored patches",
        examples: &[Example {
            command: "tmt colab page write 10000000-0000-4000-8000-000000000001 --file page.html --json",
            note: "Refused: use page patch for existing pages",
        }],
        outputs: OutputModes::HumanAndJson,
        details: "Refuses existing pages without reading a source file or stdin. Use page patch for anchored edits and page create --html --file for a new page. Repeat --find/--replace pairs to make several changes in one revision.",
    };
    cli_grammar::extend(
        tmt_cli_style::command(&ROOT)
            .bin_name("tmt colab")
            .version(env!("CARGO_PKG_VERSION"))
            .arg(tmt_cli_style::version_arg(ArgAction::Version))
            .subcommand_required(true)
            .subcommand(open_args(
                tmt_cli_style::command(&SERVE)
                    .arg(
                        Arg::new("foreground")
                            .long("foreground")
                            .action(ArgAction::SetTrue)
                            .conflicts_with("background")
                            .help("Keep the serve owned by this command"),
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
                    .arg(Arg::new("inherit-serve-lock").long("inherit-serve-lock").hide(true).action(clap::ArgAction::SetTrue))
                    .arg(
                        Arg::new("upgrade-check")
                            .long("upgrade-check")
                            .hide(true)
                            .action(ArgAction::SetTrue)
                            .requires("json")
                            .conflicts_with_all(["worker", "background"]),
                    )
                    .arg(
                        Arg::new("app-dir")
                            .long("app-dir")
                            .value_name("DIRECTORY")
                            .value_parser(clap::value_parser!(std::path::PathBuf))
                            .help(
                                "Override embedded or checkout app bytes with an absolute build directory",
                            ),
                    ),
            ))
            .subcommand(tmt_cli_style::command(&SKILL_COMMAND).arg(
                Arg::new("reference")
                    .value_name("name")
                    .value_parser(clap::builder::PossibleValuesParser::new(
                        SKILL_REFERENCES
                            .iter()
                            .chain(COMPANION_SKILLS)
                            .map(|(name, _)| *name),
                    )),
            ))
            .subcommand(
                tmt_cli_style::command(&DEPLOY_DECLARATION)
                    .hide(true)
                    .arg(
                        Arg::new("json")
                            .long("json")
                            .required(true)
                            .action(ArgAction::SetTrue)
                            .help("Output one JSON document"),
                    ),
            )
            .subcommand(tmt_cli_style::command(&HOSTING_BUNDLE).arg(
                Arg::new("json").long("json").action(ArgAction::SetTrue).help("Print the versioned bundle as JSON"),
            ))
            .subcommand(tmt_cli_style::command(&STOP))
            .subcommand(open_args(
                tmt_cli_style::command(&OPEN)
                    .arg(cli_grammar::page().required(false))
                    .arg(
                        Arg::new("block")
                            .long("block")
                            .value_name("ID")
                            .requires("page")
                            .help("Open at this block ID on the page"),
                    ),
            ))
            .subcommand(
                tmt_cli_style::command(&SETTINGS)
                    .arg(
                        Arg::new("key")
                            .value_name("setting")
                            .value_parser(["open", "page-expiry"]),
                    )
                    .arg(
                        Arg::new("value")
                            .value_name("on|off|DAYS|default")
                            .requires("key"),
                    ),
            )
            .subcommand(tmt_cli_style::command(&SPACES))
            .subcommand(cli_threads::command())
            .subcommand(cli_attachments::command())
            .subcommand(cli_storage::command())
            .subcommand(cli_projects::command())
            .subcommand(cli_work::order_command())
            .subcommand(cli_design::command())
            .subcommands(cli_pins::commands())
            .subcommand(cli_dashboard::command())
            .subcommand(cli_block::command())
            .subcommand(cli_work::subpage_command())
            .subcommand(cli_work::summary_command())
            .subcommand(cli_metadata::question_command())
            .subcommand(cli_template::command())
            .subcommand(
                tmt_cli_style::command(&PAGE)
                    .subcommand_required(true)
                    .subcommand(
                        open_args(
                            cli_template::create_arg(cli_layout::create_args(
                                tmt_cli_style::command(&CREATE)
                                    .arg(cli_page_check::strict())
                                    .arg(Arg::new("creator").long("creator").value_name("NAME|UUID").help("Creator for new drafts; uses the invoking identity when known, otherwise leaves no creator"))
                                    .arg(Arg::new("title").long("title").required(true).value_name("TITLE"))
                                    .arg(Arg::new("project").long("project").value_name("NAME").help("Assign the page to a project at creation"))
                                    .arg(Arg::new("file").long("file").value_name("path|-")
                                        .value_parser(clap::value_parser!(std::path::PathBuf)))
                                    .arg(Arg::new("html").long("html").action(ArgAction::SetTrue)
                                        .conflicts_with("structured")
                                        .help("Create a legacy HTML page instead of a structured page"))
                                    .arg(Arg::new("structured").long("structured").action(ArgAction::SetTrue)
                                        .conflicts_with_all(["file", "layout", "reason", "template", "creator"])
                                        .help("Create a page of blocks, edited with tmt colab block (no HTML source)")),
                            )),
                        ),
                    )
                    .subcommand(cli_page_check::command())
                    .subcommand(cli_compact::command())
                    .subcommand(cli_storage::page_command())
                    .subcommand(cli_read::command())
                    .subcommand(cli_read::convert_command())
                    .subcommand(
                        tmt_cli_style::command(&WRITE)
                            .arg(cli_grammar::page())
                            .arg(cli_page_check::strict())
                            .arg(
                                Arg::new("file")
                                    .long("file")
                                    .required(true)
                                    .value_name("path|-")
                                    .value_parser(clap::value_parser!(std::path::PathBuf))
                                    .help("Not read; existing pages must use page patch"),
                            )
                            .arg(
                                Arg::new("expected-revision")
                                    .long("expected-revision")
                                    .value_name("revision")
                                    .value_parser(revision_token)
                                    .help("Refuse unless the page is still at this revision from page read"),
                            ),
                    )
                    .subcommand(cli_patch::command())
                    .subcommand(cli_edit_locks::lock_command())
                    .subcommand(cli_edit_locks::unlock_command())
                    .subcommand(cli_layout::command())
                    .subcommand(cli_metadata::creator_command())
                    .subcommand(cli_metadata::state_command())
                    .subcommand(cli_metadata::title_command())
                    .subcommand(cli_metadata::icon_command())
                    .subcommand(cli_metadata::set_command()),
            )
            .subcommand(
                tmt_cli_style::command(&EXPORT)
                    .arg(cli_grammar::page())
                    .arg(
                        Arg::new("dir")
                            .long("dir")
                            .value_name("destination")
                            .value_parser(clap::value_parser!(std::path::PathBuf)),
                    ),
            ),
    )
}
/// The opaque revision `page read` returns, as `--expected-revision` takes it.
fn revision_token(value: &str) -> std::result::Result<String, &'static str> {
    if value.strip_prefix("v1:").is_some_and(|h| {
        h.len() == 64
            && h.bytes()
                .all(|b| b.is_ascii_digit() || (b'a'..=b'f').contains(&b))
    }) {
        Ok(value.to_owned())
    } else {
        Err("Use the opaque revision returned by page read")
    }
}
fn run(matches: &clap::ArgMatches) -> Result<()> {
    let (command, args) = matches.subcommand().expect("required subcommand");
    if command == "skill" {
        let mut output = tmt_cli_style::stream::stdout(false);
        let text = match args.get_one::<String>("reference") {
            None => SKILL,
            Some(name) => {
                SKILL_REFERENCES
                    .iter()
                    .chain(COMPANION_SKILLS)
                    .find(|(key, _)| *key == name)
                    .expect("reference admitted by the command grammar")
                    .1
            }
        };
        output.write_all(text.as_bytes())?;
        output.flush()?;
        return Ok(());
    }
    if command == "template" {
        return cli_template::run(args);
    }
    if command == "deploy-declaration" {
        return tmt_colab::deploy_declaration::run();
    }
    if command == "hosting-bundle" {
        let mut output = tmt_cli_style::stream::stdout(true);
        output.write_all(&tmt_colab::hosting::bundle()?)?;
        output.write_all(b"\n")?;
        output.flush()?;
        return Ok(());
    }
    // Ordinary markup needs no core or local store. The checker resolves a space design pin
    // on demand; --page additionally needs the current attachment and question registry.
    if command == "page"
        && let Some(("check", check)) = args.subcommand()
        && check.get_one::<String>("page").is_none()
    {
        return cli_page_check::run(None, check);
    }
    if command == "block"
        && let Some(("types", types)) = args.subcommand()
    {
        return cli_block::run_types(types);
    }
    let stop = Arc::new(AtomicBool::new(false));
    let launcher = command == "serve" && serve::is_launcher(args);
    let _signals = tmt_extension_serve::Signals::register(&stop, launcher)?;
    let root = core::data_root(&stop)?;
    if command == "page" {
        return page(&root, args);
    }
    if command == "storage" {
        return cli_storage::run(&root, args);
    }
    if command == "threads" {
        return cli_threads::run(&root, args);
    }
    if command == "attachment" {
        return cli_attachments::run(&root, args);
    }
    if command == "design" {
        return cli_design::run(&root, args);
    }
    if command == "work" {
        return cli_work::run_order(&root, args);
    }
    if command == "project" {
        return cli_projects::run(&root, args);
    }
    if command == "pin" || command == "unpin" {
        return cli_pins::run(&root, command, args);
    }
    if command == "dashboard" {
        return cli_dashboard::run(&root, args);
    }
    if command == "block" {
        return cli_block::run(&root, args);
    }
    if command == "subpage" || command == "summary" {
        return cli_work::run(&root, command, args);
    }
    if command == "question" {
        return cli_metadata::run(&root, command, args);
    }
    let json_output = args.get_flag("json");
    if command == "spaces" {
        return spaces(&root, json_output);
    }
    if command == "settings" {
        return settings_cli::run(&root, args, json_output);
    }
    if command == "stop" {
        return stop_serving(&root, json_output);
    }
    if command == "export" {
        return export(&root, args);
    }
    if command != "serve" {
        return cli_management::run(command, args, &root, json_output);
    }
    serve::run(&root, args, &stop)
}
/// How long a stop request waits for the serving process to release its lock: the door's grace
/// period plus socket and worker shutdown.
const STOP_WAIT: std::time::Duration = std::time::Duration::from_secs(10);
fn stop_serving(root: &std::path::Path, json_output: bool) -> Result<()> {
    use std::time::Instant;
    use tmt_colab::control::{self, StopFault};
    let layout = Layout::existing(root)?;
    let (stopped, door) = match &layout {
        Some(layout) if layout.running()? => {
            let reply =
                control::request_stop(layout, Instant::now() + std::time::Duration::from_secs(5))?;
            let deadline = Instant::now() + STOP_WAIT;
            while reply.is_some() && layout.running()? {
                if Instant::now() >= deadline {
                    return Err(StopFault::Slow.into());
                }
                std::thread::sleep(std::time::Duration::from_millis(50));
            }
            (true, reply.and_then(|answer| answer.door()))
        }
        _ => (false, None),
    };
    if let Some(layout) = &layout {
        control::confirm_cleanup(layout)?;
    }
    let mut output = tmt_cli_style::stream::stdout(json_output);
    if json_output {
        let state = if stopped { "stopped" } else { "not-running" };
        writeln!(output, "{}", json!({"state":state,"door":door}))?;
        return Ok(());
    }
    let terminal = output.terminal();
    let done = match door {
        None if stopped => "Colab stopped",
        None => "Colab is not running",
        Some("started") => "Colab stopped, and the Remote door it started",
        Some(_) => "Colab stopped",
    };
    tmt_cli_style::message::success(&mut output, terminal, done)?;
    if door == Some("attached") {
        let note = tmt_cli_style::table::escape(door::Door::ATTACHED_STOP_NOTE);
        writeln!(
            output,
            "{}",
            terminal.paint(tmt_cli_style::palette::Token::Dim, &note)
        )?;
    }
    Ok(())
}
fn export(root: &std::path::Path, args: &clap::ArgMatches) -> Result<()> {
    use tmt_colab::export::{Bundle, DISCLOSURE, Fault};
    let layout = Layout::existing(root)?.ok_or(Fault::MissingState)?;
    let keyring = Keyring::read(&layout)?;
    let store = Store::read(&layout)?;
    store.require_current_schema()?;
    let page_id = cli_management::resolve_page(
        &store,
        &keyring,
        args.get_one::<String>("page").expect("required page"),
    )?;
    let mut decoder = tmt_colab::decoder::Decoder::new(std::env::current_exe()?)?;
    let now = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)?
        .as_millis()
        .try_into()?;
    // The build's page runtime (#1693) and design system (#5057), for the standalone copy of a page
    // that needs them: the same bytes the app serves, from the embedded inventory or a local build.
    let app = tmt_colab::assets::App::selected(None).ok().flatten();
    let text = |path: &str| {
        let (_, bytes) = app.as_ref()?.find(path)?;
        std::str::from_utf8(bytes).ok()
    };
    // The copy inlines every runtime chunk (#6085), in load order, then the renderer's seal.
    let runtime_script = app
        .as_ref()
        .and_then(tmt_colab::assets::App::runtime_script);
    // A page that pins a design system (#6157) carries every pinned chunk and the binder instead.
    let pinned = app
        .as_ref()
        .and_then(tmt_colab::assets::App::standalone_runtime);
    // Any other page carries the base alone, which compiles Tailwind's utilities (#6077).
    let base_script = app.as_ref().and_then(tmt_colab::assets::App::base_script);
    let base_style = text("/assets/colab-runtime.css")
        .map(|theme| format!("{}{theme}", tmt_colab::export::standalone::UTILITIES_ONLY));
    // The design system's two texts (#5057), one file: `{style, script}`.
    let page_ui = text("/assets/colab-page-ui.json")
        .and_then(|json| serde_json::from_str::<serde_json::Value>(json).ok());
    let assets = tmt_colab::export::standalone::Assets {
        runtime: runtime_script
            .as_deref()
            .zip(text("/assets/colab-runtime.css"))
            .map(|(script, style)| tmt_colab::export::standalone::Runtime { script, style }),
        base: base_script
            .as_deref()
            .zip(base_style.as_deref())
            .map(|(script, style)| tmt_colab::export::standalone::Runtime { script, style }),
        design: page_ui
            .as_ref()
            .and_then(|ui| ui["script"].as_str().zip(ui["style"].as_str()))
            .map(|(script, style)| tmt_colab::export::standalone::Design { script, style }),
        standalone: pinned
            .as_ref()
            .map(|pinned| tmt_colab::export::standalone::Standalone {
                theme: pinned.theme,
                binder: pinned.binder,
                chunks: &pinned.chunks,
                terminal: pinned.terminal,
            }),
    };
    let bundle = Bundle::capture_with_assets(
        &store,
        &keyring,
        &page_id,
        &mut decoder,
        now,
        &tmt_colab::export::attachments::Serve(&layout),
        &assets,
    );
    let closed = store.close();
    let bundle = bundle?;
    closed?;
    let json_output = args.get_flag("json");
    if !json_output {
        let mut warning = tmt_cli_style::stream::stderr();
        let terminal = warning.terminal();
        tmt_cli_style::detail::write(
            &mut warning,
            terminal,
            "PLAINTEXT EXPORT",
            &[("disclosure", DISCLOSURE.into())],
        )?;
    }
    let parent = args
        .get_one::<std::path::PathBuf>("dir")
        .cloned()
        .unwrap_or(std::env::current_dir()?);
    let published = bundle.publish(&parent)?;
    let mut output = tmt_cli_style::stream::stdout(json_output);
    if json_output {
        let mut value = serde_json::to_value(&published)?;
        use tmt_colab::export::standalone::{DESIGN_DRAFT_UNAVAILABLE, explanation};
        if published.standalone.and_then(|outcome| outcome.reason) == Some(DESIGN_DRAFT_UNAVAILABLE)
        {
            value["standalone"]["message"] = json!(explanation(DESIGN_DRAFT_UNAVAILABLE));
        }
        value["pageId"] = json!(page_id);
        writeln!(output, "{value}")?;
    } else {
        let terminal = output.terminal();
        tmt_cli_style::detail::write(
            &mut output,
            terminal,
            "PAGE EXPORTED",
            &[
                ("page", page_id),
                ("directory", published.directory.display().to_string()),
                (
                    "files",
                    published
                        .files
                        .iter()
                        .map(|file| file.name.as_str())
                        .filter(|name| !name.starts_with("attachments/"))
                        .collect::<Vec<_>>()
                        .join(", "),
                ),
                (
                    "attachments",
                    format!(
                        "{} included; manifest.json lists any that are missing or unavailable",
                        published
                            .files
                            .iter()
                            .filter(|file| file.name.starts_with("attachments/"))
                            .count()
                    ),
                ),
                (
                    "discussions",
                    "included for the current epoch (conversations.json, conversations.md)".into(),
                ),
            ],
        )?;
        // A page that asks for the runtime says what became of its standalone copy.
        if let Some(outcome) = published.standalone.filter(|outcome| !outcome.included) {
            tmt_cli_style::detail::write(
                &mut output,
                terminal,
                "STANDALONE COPY",
                &[(
                    "not created",
                    tmt_colab::export::standalone::explanation(outcome.reason.unwrap_or_default())
                        .into(),
                )],
            )?;
        }
    }
    Ok(())
}
/// One whole-source commit against the page's current state: prepares the minimal text diff
/// from `store`'s snapshot, closes `store`, and publishes the frozen batch. Patch and layout
/// edits share size limits, revision fences, no-op and lost-reply behavior here.
/// `base_source_sha256` refuses a source that changed after evaluating the patch.
#[allow(clippy::too_many_arguments)]
fn commit_source(
    layout: &Layout,
    key: &Keyring,
    store: Store,
    id: &str,
    source: &str,
    expected_revision: Option<&str>,
    base_source_sha256: Option<[u8; 32]>,
    page_layout: Option<&tmt_colab::decoder::PageLayout>,
    base: Option<&tmt_colab::page::PatchBase>,
    checked: Option<&tmt_colab::page_check::Checked<'_>>,
    decoder: &mut tmt_colab::decoder::Decoder,
) -> Result<tmt_colab::page::Receipt> {
    use tmt_colab::page::{self, PublishOptions};
    // One offline owner spans the original fences, any deferred combine, and commit.
    // A running serve retains its existing IPC preparation/publication path.
    let write_lock = write_owner(layout)?;
    let publisher_agent = core::publisher_agent();
    // Read once after the page snapshot to prepare, and again to commit.
    let clock = || -> tmt_colab::Result<u64> {
        Ok(std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)?
            .as_millis()
            .try_into()?)
    };
    let prepare = |store: &Store,
                   expected_revision: Option<&str>,
                   decoder: &mut tmt_colab::decoder::Decoder| {
        page::prepare_publication_with_clock(
            store,
            key,
            id,
            tmt_colab::decoder::ContentEdit {
                source,
                publisher_agent: publisher_agent.as_deref(),
                layout: page_layout,
                attachments: None,
            },
            PublishOptions {
                expected_revision,
                base_source_sha256,
                operation_id: None,
                base,
                checked,
            },
            decoder,
            &clock,
        )
    };
    // Capture the exact revision before preparation. It is only used for the recovery intent;
    // an intervening write makes the owner reject that intent without touching history.
    let recovery_revision = if base_source_sha256.is_some() && page_layout.is_none() {
        Some(page::revision(&store, key, id)?)
    } else {
        None
    };
    let preparation = match prepare(&store, expected_revision, decoder) {
        Ok(prepared) => {
            store.close()?;
            prepared
        }
        Err(original) => {
            if page::compact::compressed_capacity(original.as_ref())
                && let (Some(revision), Some(base)) = (recovery_revision, base_source_sha256)
            {
                store.close()?;
                let intent = page::compact::RecoveryIntent {
                    space: key.space_id.clone(),
                    page: id.into(),
                    revision,
                    operation_id: page::fresh_id()?,
                    edit: page::compact::RecoveryEdit::Html {
                        source: source.into(),
                        base,
                        publisher: publisher_agent,
                    },
                };
                return recover_content_owned(
                    layout,
                    key,
                    &intent,
                    decoder,
                    clock()?,
                    write_lock.as_ref(),
                    original,
                )
                .map(|saved| saved.receipt);
            }
            let tail_full = matches!(original.downcast_ref::<tmt_colab::store::owner::OwnerFault>(),
                Some(tmt_colab::store::owner::OwnerFault::PageCapacity(capacity))
                    if capacity.edit && capacity.compactable);
            store.close()?;
            if write_lock.is_none() || !tail_full {
                return Err(original);
            }
            // No publication was frozen or sent on the failed preparation. Its revision and
            // source fences passed under this same guard. Try one pending own combine only;
            // a failed/insufficient combine keeps the original refusal, never a new write.
            let recovered = (|| -> Result<_> {
                let mut store = Store::write_existing(layout)?;
                if page::compact::deferred_write(&mut store, key, id, decoder)?.is_none() {
                    return Err(page::Fault::Capacity.into());
                }
                let revision = expected_revision
                    .map(|_| page::revision(&store, key, id))
                    .transpose()?;
                let prepared = prepare(&store, revision.as_deref(), decoder);
                let closed = store.close();
                let prepared = prepared?;
                closed?;
                Ok(prepared)
            })();
            match recovered {
                Ok(prepared) => prepared,
                Err(_) => return Err(original),
            }
        }
    };
    let mut receipt = match preparation {
        page::PublicationPreparation::Noop {
            epoch,
            membership_head,
            base_revision,
            memory_limit,
        } => page::Receipt::unchanged(
            key,
            id,
            source,
            epoch,
            membership_head,
            base_revision,
            memory_limit,
        ),
        page::PublicationPreparation::Write(frozen) => {
            let published = publish_write_owned(
                layout,
                key,
                id,
                &frozen,
                decoder,
                clock()?,
                write_lock.as_ref(),
            )?;
            let mut receipt = page::publication_receipt(frozen.job(), &published.record)?;
            receipt.scale = frozen.scale();
            receipt.reopened_questions = frozen.reopened_questions;
            // A write's combine can move the revision after its outcome was retained. The
            // revision read by the writer that excluded every other writer is the one a next
            // `--expected-revision` must carry; a lost reply leaves the committed one.
            if let Some(revision) = published.revision {
                receipt.revision = revision;
            }
            receipt
        }
    };
    // How full the page is now. The write is done: a page that cannot be read back right after it
    // reports no usage rather than failing the command.
    receipt.usage = Store::read(layout).ok().and_then(|store| {
        let usage = match base {
            Some(base) => page::usage_after_patch(&store, key, id, decoder, base),
            None => page::usage(&store, key, id, decoder),
        };
        store.close().ok()?;
        usage.ok()
    });
    Ok(receipt)
}
/// The result of `page patch`: JSON, or one detail block and the warnings.
fn reopened_question_hint(receipt: &tmt_colab::page::Receipt) -> Option<String> {
    (!receipt.reopened_questions.is_empty()).then(|| {
        format!(
            "A fresh answer is needed for {}. The previous answer applies to an earlier version.",
            receipt.reopened_questions.join(", ")
        )
    })
}

fn print_receipt(
    receipt: tmt_colab::page::Receipt,
    warnings: &[tmt_colab::page_check::Finding],
    hints: &[tmt_colab::page_check::Hint],
    json_output: bool,
    written: &str,
    lock_release: Option<&cli_edit_locks::PatchRelease>,
) -> Result<()> {
    let mut output = tmt_cli_style::stream::stdout(json_output);
    // A normal edit stays quiet; the reference is named only when the edit went off-guidance.
    let large_patch = (receipt.changed && receipt.scale.is_large_rewrite())
        .then(|| format!(
            "This patch replaced {} of {} source bytes (more than half). Prefer smaller anchored patches; use several unique ranges in one commit.",
            receipt.scale.replaced_bytes, receipt.scale.base_bytes
        ));
    let off_guidance = cli_edit_hint::reason(warnings.len(), &receipt.update, receipt.scale);
    if json_output {
        let mut value = serde_json::to_value(&receipt)?;
        if let Some(message) = reopened_question_hint(&receipt) {
            value["questionHint"] = json!(message);
        }
        value["warnings"] = cli_page_check::warnings_json(warnings);
        if !hints.is_empty() {
            value["hints"] = cli_page_check::hints_json(hints);
        }
        if let Some(message) = &large_patch {
            value["warnings"]
                .as_array_mut()
                .expect("warnings array")
                .push(json!({"code":"large-patch", "message":message}));
        }
        if let Some(release) = lock_release {
            value["lockRelease"] = serde_json::to_value(release)?;
        }
        if off_guidance.is_some() {
            value["read"] = json!([cli_edit_hint::EDITING]);
        }
        writeln!(output, "{value}")?;
    } else {
        let terminal = output.terminal();
        let mut rows = vec![
            ("page", receipt.page_id.clone()),
            ("revision", receipt.revision.clone()),
            ("epoch", receipt.epoch.clone()),
            ("update", receipt.update.to_string()),
        ];
        // Quiet until the page is nearly full: the full numbers are in `page read --json`.
        if let Some(message) = reopened_question_hint(&receipt) {
            rows.push(("questions", message));
        }
        if receipt.history_reclaimed_at_ms.is_some() {
            rows.push((
                "history",
                "Old content history was discarded to fit this edit.".into(),
            ));
        }
        if let Some(usage) = receipt.usage.filter(|usage| usage.percent >= 80) {
            rows.push(("usage", cli_compact::nearly_full(&usage, &receipt.page_id)));
        }
        tmt_cli_style::detail::write(
            &mut output,
            terminal,
            if receipt.changed {
                written
            } else {
                "PAGE UNCHANGED"
            },
            &rows,
        )?;
        cli_page_check::print_warnings(warnings)?;
        cli_page_check::print_hints(hints)?;
        if let Some(message) = &large_patch {
            let mut err = tmt_cli_style::stream::stderr();
            let terminal = err.terminal();
            tmt_cli_style::message::warning(&mut err, terminal, message, None)?;
        }
        if let Some(warning) = lock_release.and_then(|release| release.warning.as_deref()) {
            let mut err = tmt_cli_style::stream::stderr();
            let terminal = err.terminal();
            tmt_cli_style::message::hint(&mut err, terminal, warning)?;
        }
        if let Some(reason) = off_guidance {
            let mut err = tmt_cli_style::stream::stderr();
            let terminal = err.terminal();
            tmt_cli_style::message::hint(&mut err, terminal, &reason.hint())?;
        }
    }
    Ok(())
}
fn page(root: &std::path::Path, args: &clap::ArgMatches) -> Result<()> {
    use tmt_colab::{decoder::Decoder, page::Fault};
    let (command, args) = args.subcommand().expect("required page command");
    if command == "reclaim" {
        return cli_storage::page(root, args);
    }
    if matches!(command, "creator" | "state" | "set" | "title" | "icon") {
        return cli_metadata::run(root, command, args);
    }
    if command == "create" && !args.get_flag("html") {
        if args.get_one::<std::path::PathBuf>("file").is_some()
            || args.get_one::<String>("layout").is_some()
            || args.get_one::<String>("reason").is_some()
            || args.get_one::<String>("template").is_some()
            || args.get_one::<String>("creator").is_some()
            || args.get_flag("strict")
        {
            return Err(cli_management::fail(
                "COLAB_INPUT_INVALID",
                "HTML source, layout, template, creator and --strict require --html. Structured pages are created empty; use tmt colab block to add content.",
            ));
        }
        return cli_management::create_blocks_page(root, args);
    }
    if command == "create" {
        let reason = args.get_one::<String>("reason").map(|value| value.trim());
        if !reason.is_some_and(tmt_colab::decoder::valid_layout_reason) {
            return Err(cli_management::fail(
                "COLAB_INPUT_INVALID",
                "For a block page, omit --html and add content with tmt colab block batch. To create HTML, give --reason with one line of text (at most 1024 bytes).",
            ));
        }
        // The layout is chosen before any state is initialized or any source is read. A template
        // brings its own layout and source (clap keeps it apart from --layout and --file); a
        // create that names none of the three starts from the space's default template.
        let start = cli_template::start(root, args)?;
        let page_layout = match &start {
            Some(start) => start.layout.clone(),
            None => cli_layout::choice(args)?,
        };
        let mut metadata =
            cli_metadata::creation(args, start.as_ref().map(|start| start.name.as_str()))?;
        if let Some(start) = &start {
            metadata.template_page = start.page.clone();
            metadata.template_default = start.by_default;
        }
        let source = match &start {
            Some(start) => start.source(&metadata)?,
            None => args
                .get_one::<std::path::PathBuf>("file")
                .map(|path| page_source(path))
                .transpose()?
                .unwrap_or_default(),
        };
        if start.is_none() {
            cli_metadata::admit_create_file(&source, args, &metadata)?;
        }
        // A new page has no attachments: every reference in its first source is unresolved.
        let (warnings, hints) =
            cli_page_check::gate_with_hints(&source, args, cli_page_check::Attachments::NewPage)?;
        return cli_management::create_page(
            root,
            args,
            source,
            &page_layout,
            &warnings,
            &hints,
            metadata,
        );
    }
    if matches!(command, "lock" | "unlock") {
        return cli_edit_locks::run(root, command, args);
    }
    if command == "patch" {
        return cli_patch::run(root, args);
    }
    if command == "layout" {
        return cli_layout::run(root, args);
    }
    if command == "compact" {
        return cli_compact::run(root, args);
    }
    if command == "read" {
        return cli_read::run(root, args);
    }
    if command == "convert" {
        return cli_read::convert(root, args);
    }
    let layout = Layout::existing(root)?.ok_or(Fault::Missing)?;
    let key = Keyring::read(&layout)?;
    let store = Store::read(&layout)?;
    store.require_current_schema()?;
    let id = cli_management::resolve_page(
        &store,
        &key,
        args.get_one::<String>("page").expect("required page"),
    )?;

    if command == "write" {
        store.close()?;
        return Err(cli_management::fail(
            "COLAB_INPUT_INVALID",
            "Existing pages must use `tmt colab page patch`. Read `tmt colab skill editing` for anchored edits; create a new page with `page create --html --file`. Nothing was written.",
        ));
    }
    let mut decoder = Decoder::new(std::env::current_exe()?)?;
    let result = cli_page_check::run(Some((&store, &key, &id, &mut decoder)), args);
    let closed = store.close();
    result?;
    closed
}
/// One frozen publication reaches exactly one writer: the serve process when it holds the
/// lifecycle lock, otherwise this process under that lock. Doubt about a serving exchange is
/// resolved by original-operation status; the batch is never re-prepared, resent or committed
/// offline behind a running server.
fn publish_write(
    layout: &Layout,
    key: &Keyring,
    page_id: &str,
    frozen: &tmt_colab::page::FrozenPublication,
    decoder: &mut tmt_colab::decoder::Decoder,
    now: u64,
) -> Result<tmt_colab::page::Published> {
    let lock = write_owner(layout)?;
    publish_write_owned(layout, key, page_id, frozen, decoder, now, lock.as_ref())
}
fn write_owner(layout: &Layout) -> Result<Option<nix::fcntl::Flock<std::fs::File>>> {
    match layout.serve_lock() {
        Ok(lock) => Ok(Some(lock)),
        Err(error)
            if error.downcast_ref::<tmt_colab::keyring::StateFault>()
                == Some(&tmt_colab::keyring::StateFault::AlreadyServing) =>
        {
            Ok(None)
        }
        Err(error) => Err(error),
    }
}
/// Finish a closed structured action through the same publication/no-op owner for every CLI
/// caller. The caller has closed its read snapshot before entering the write owner.
fn publish_structured_owned(
    layout: &Layout,
    key: &Keyring,
    page_id: &str,
    prepared: tmt_colab::page::PublicationPreparation,
    decoder: &mut tmt_colab::decoder::Decoder,
    clock: fn() -> Result<u64>,
    write_lock: Option<&nix::fcntl::Flock<std::fs::File>>,
) -> Result<tmt_colab::page::Receipt> {
    use tmt_colab::page;
    Ok(match prepared {
        page::PublicationPreparation::Noop {
            epoch,
            membership_head,
            base_revision,
            memory_limit,
        } => page::Receipt::unchanged(
            key,
            page_id,
            "",
            epoch,
            membership_head,
            base_revision,
            memory_limit,
        ),
        page::PublicationPreparation::Write(frozen) => {
            let published =
                publish_write_owned(layout, key, page_id, &frozen, decoder, clock()?, write_lock)?;
            let mut receipt = page::publication_receipt(frozen.job(), &published.record)?;
            if let Some(revision) = published.revision {
                receipt.revision = revision;
            }
            receipt.reopened_questions = frozen.reopened_questions;
            receipt
        }
    })
}

fn recover_content_owned(
    layout: &Layout,
    key: &Keyring,
    intent: &tmt_colab::page::compact::RecoveryIntent,
    decoder: &mut tmt_colab::decoder::Decoder,
    now: u64,
    write_lock: Option<&nix::fcntl::Flock<std::fs::File>>,
    original: Box<dyn std::error::Error + Send + Sync>,
) -> Result<tmt_colab::page::compact::RecoveredEdit> {
    use tmt_colab::page::{self, OutcomeUnknown};
    let saved = if let Some(_lock) = write_lock {
        let mut store = Store::write_existing(layout)?;
        let effect = page::compact::recover_edit(&mut store, key, intent, decoder, now);
        let closed = store.close();
        let effect = effect.map_err(|error| {
            if error.is::<tmt_colab::blocks::diagram::Refused>() {
                error
            } else {
                original
            }
        })?;
        closed?;
        effect
    } else {
        match page::ipc::recover_edit(layout, key, intent) {
            Ok(Some(saved)) => saved,
            // A definite refusal preserves the ordinary capacity error. An uncertain reply
            // never retries the intent, including on the offline path.
            Err(error) => {
                return Err(
                    if error
                        .downcast_ref::<page::ipc::WriteError>()
                        .is_some_and(|error| !error.findings().is_empty())
                    {
                        error
                    } else {
                        original
                    },
                );
            }
            Ok(None) => Store::read(layout)
                .ok()
                .and_then(|store| {
                    page::compact::recovery_status(&store, key, intent, now)
                        .ok()
                        .flatten()
                })
                .ok_or_else(|| OutcomeUnknown {
                    operation_id: intent.operation_id.clone(),
                })?,
        }
    };
    Ok(saved)
}

fn publish_write_owned(
    layout: &Layout,
    key: &Keyring,
    page_id: &str,
    frozen: &tmt_colab::page::FrozenPublication,
    decoder: &mut tmt_colab::decoder::Decoder,
    now: u64,
    write_lock: Option<&nix::fcntl::Flock<std::fs::File>>,
) -> Result<tmt_colab::page::Published> {
    use tmt_colab::{
        page::{self, OutcomeUnknown, Published},
        publication::Outcome,
        store::Accepted,
    };
    match write_lock {
        Some(_lock) => {
            let mut store = Store::write_existing(layout)?;
            let committed = page::commit_publication(
                &mut store,
                key,
                frozen.job(),
                frozen.packet(),
                frozen.chain(),
                now,
            );
            if matches!(
                frozen.job().manifest.kind,
                tmt_colab::publication::PublicationKind::Content
            ) && committed.as_ref().is_ok_and(|done| {
                done.accepted == Accepted::New
                    && matches!(done.record.outcome, Outcome::Committed { .. })
            }) {
                // The publication is already durable; the next owner scan can retry a missing label.
                let _ = page::backfill_page_todos(&mut store, key, page_id, decoder);
            }
            if let Ok(done) = &committed
                && done.accepted == Accepted::New
                && matches!(done.record.outcome, Outcome::Committed { .. })
                && let Err(error) = page::compact::compact(
                    &mut store,
                    key,
                    page_id,
                    decoder,
                    page::compact::Trigger::default(),
                )
            {
                // The write is durable; the next write tries to combine again.
                let mut stderr = tmt_cli_style::stream::stderr();
                let terminal = stderr.terminal();
                tmt_cli_style::message::warning(
                    &mut stderr,
                    terminal,
                    &format!("The page was written but could not be combined yet: {error}"),
                    None,
                )?;
            }
            // The serve lifecycle lock excludes every other writer, so this read is the revision
            // this write and its combine produced.
            let record = committed.as_ref().ok().map(|done| &done.record);
            let revision = record
                .filter(|record| matches!(record.outcome, Outcome::Committed { .. }))
                .and_then(|_| page::revision(&store, key, page_id).ok());
            let closed = store.close();
            let record = committed?.record;
            closed?;
            Ok(Published { record, revision })
        }
        None => {
            if let Some(published) = page::ipc::publish(layout, key, frozen)? {
                return Ok(published);
            }
            let original = frozen.job().key()?;
            let status = Store::read(layout).and_then(|store| {
                let status = page::publication_status(&store, key, &original, frozen.chain(), now);
                let closed = store.close();
                let status = status?;
                closed?;
                Ok(status)
            });
            match status {
                Ok(record) if !matches!(record.outcome, Outcome::Unknown { .. }) => Ok(Published {
                    record,
                    revision: None,
                }),
                _ => Err(OutcomeUnknown {
                    operation_id: original.operation_id,
                }
                .into()),
            }
        }
    }
}
fn page_source(path: &std::path::Path) -> Result<String> {
    use nix::poll::{PollFd, PollFlags, poll};
    use std::{
        io::Read,
        os::fd::AsFd,
        os::unix::fs::OpenOptionsExt,
        time::{Duration, Instant},
    };
    use tmt_colab::{
        decoder::BASELINE_BYTES,
        page::{Fault, SourceTooLarge},
    };
    let mut bytes = Vec::new();
    if path == std::path::Path::new("-") {
        let deadline = Instant::now() + Duration::from_secs(5);
        let stdin = std::io::stdin();
        let input = stdin.lock();
        let mut chunk = [0; 4096];
        loop {
            let remaining = deadline
                .checked_duration_since(Instant::now())
                .ok_or(Fault::Invalid)?;
            let mut fds = [PollFd::new(input.as_fd(), PollFlags::POLLIN)];
            match poll(&mut fds, remaining.as_millis().min(u16::MAX as u128) as u16) {
                Ok(0) => return Err(Fault::Invalid.into()),
                Err(nix::errno::Errno::EINTR) => continue,
                Err(e) => return Err(e.into()),
                Ok(_) => {}
            }
            let size = chunk.len().min(BASELINE_BYTES + 1 - bytes.len());
            let n = match nix::unistd::read(input.as_fd(), &mut chunk[..size]) {
                Ok(n) => n,
                Err(nix::errno::Errno::EINTR) => continue,
                Err(e) => return Err(e.into()),
            };
            if n == 0 {
                break;
            }
            bytes.extend_from_slice(&chunk[..n]);
            if bytes.len() > BASELINE_BYTES {
                return Err(SourceTooLarge::at_least(bytes.len(), BASELINE_BYTES).into());
            }
        }
    } else {
        let mut file = std::fs::OpenOptions::new()
            .read(true)
            .custom_flags(nix::fcntl::OFlag::O_NONBLOCK.bits())
            .open(path)?;
        let metadata = file.metadata()?;
        if !metadata.is_file() {
            return Err(Fault::Invalid.into());
        }
        Read::by_ref(&mut file)
            .take((BASELINE_BYTES + 1) as u64)
            .read_to_end(&mut bytes)?;
        if bytes.len() > BASELINE_BYTES {
            let size = usize::try_from(metadata.len()).unwrap_or(usize::MAX);
            return Err(SourceTooLarge::exact(size.max(bytes.len()), BASELINE_BYTES).into());
        }
    }
    String::from_utf8(bytes).map_err(|_| Fault::Invalid.into())
}
fn spaces(root: &std::path::Path, json_output: bool) -> Result<()> {
    let space = Layout::existing(root)?
        .map(|layout| {
            let exists = match std::fs::symlink_metadata(layout.directory.join("owner.key")) {
                Ok(_) => true,
                Err(e) if e.kind() == std::io::ErrorKind::NotFound => false,
                Err(e) => return Err(e.into()),
            };
            Ok::<_, Box<dyn std::error::Error + Send + Sync>>(if exists {
                Some(layout)
            } else {
                None
            })
        })
        .transpose()?
        .flatten()
        .map(|layout| {
            Ok::<_, Box<dyn std::error::Error + Send + Sync>>((
                Keyring::read(&layout)?.space_id,
                layout.running()?,
            ))
        })
        .transpose()?;
    let mut output = tmt_cli_style::stream::stdout(json_output);
    if json_output {
        let values: Vec<_> = space
            .into_iter()
            .map(|(id, running)| json!({"spaceId":id,"backend":"local","running":running}))
            .collect();
        writeln!(output, "{}", json!({"spaces":values}))?;
    } else {
        use tmt_cli_style::{
            list::Section,
            mark::Mark,
            table::{Cell, Column, Table},
        };
        let mut rows = Table::new(&[Column::Fixed, Column::Fixed, Column::Fixed]);
        if let Some((id, running)) = &space {
            let mark = if *running {
                Mark::Running
            } else {
                Mark::Offline
            };
            rows.row([
                Cell::styled(mark.symbol(), mark.token()),
                id.clone().into(),
                "local".into(),
            ]);
        }
        let terminal = output.terminal();
        Section {
            title: "SPACES",
            count: Some(usize::from(space.is_some())),
            rows,
            note: None,
            hint: None,
        }
        .write(&mut output, terminal)?;
    }
    Ok(())
}
fn error_code(error: &(dyn std::error::Error + Send + Sync + 'static)) -> &'static str {
    if error.is::<tmt_colab::blocks::diagram::Refused>() {
        return "COLAB_INPUT_INVALID";
    }
    if let Some(refused) = error.downcast_ref::<tmt_colab::question_registry::Refused>() {
        return refused.code();
    }
    if let Some(refusal) = error.downcast_ref::<tmt_colab::template_catalog::Refusal>() {
        return refusal.code();
    }
    if error.is::<cli_work::OrderConflict>() {
        return "COLAB_ORDER_CONFLICT";
    }
    if error.is::<supervisor::CleanupUnconfirmed>() {
        return "COLAB_OUTCOME_UNKNOWN";
    }
    if error.is::<tmt_colab::attachments::CapacityRefusal>() {
        return "COLAB_CAPACITY";
    }
    error
        .downcast_ref::<tmt_colab::keyring::StateFault>()
        .map(|e| e.code())
        .or_else(|| {
            error
                .downcast_ref::<tmt_colab::socket::SocketFault>()
                .map(|e| e.code())
        })
        .or_else(|| {
            error
                .downcast_ref::<tmt_colab::control::StopFault>()
                .map(|e| e.code())
        })
        .or_else(|| {
            error
                .downcast_ref::<tmt_colab::page::ipc::WriteError>()
                .map(|e| e.code())
        })
        .or_else(|| {
            error
                .downcast_ref::<tmt_colab::page::Fault>()
                .map(|e| e.code())
        })
        .or_else(|| {
            error
                .downcast_ref::<tmt_colab::page::SourceTooLarge>()
                .map(|e| e.code())
        })
        .or_else(|| {
            error
                .downcast_ref::<tmt_colab::page::OutcomeUnknown>()
                .map(|e| e.code())
        })
        .or_else(|| {
            error
                .downcast_ref::<cli_management::ManagementFault>()
                .map(|e| e.code)
        })
        .or_else(|| {
            error
                .downcast_ref::<tmt_colab::export::Fault>()
                .map(|e| e.code())
        })
        .or_else(|| {
            matches!(
                error.downcast_ref::<tmt_colab::store::owner::OwnerFault>(),
                Some(tmt_colab::store::owner::OwnerFault::PageCapacity(_))
            )
            .then_some("COLAB_CAPACITY")
        })
        .or_else(|| {
            error
                .downcast_ref::<tmt_colab::assets::AssetFault>()
                .map(|_| "COLAB_APP_UNAVAILABLE")
        })
        .or_else(|| schema_fault(error).and_then(tmt_colab::store::Fault::code))
        .unwrap_or("COLAB_UNAVAILABLE")
}
/// Correlation adapters preserve the source so schema recovery remains typed.
fn schema_fault<'a>(
    error: &'a (dyn std::error::Error + 'static),
) -> Option<&'a tmt_colab::store::Fault> {
    let mut cause = Some(error);
    while let Some(error) = cause {
        if let Some(fault) = error.downcast_ref::<tmt_colab::store::Fault>() {
            return Some(fault);
        }
        cause = error.source();
    }
    None
}
fn command_refusal(error: clap::Error, words: &[String]) -> clap::Error {
    use clap::error::{ContextKind, ContextValue, ErrorKind};
    let mut args = words
        .iter()
        .map(String::as_str)
        .filter(|word| *word != "--json");
    let hint = match (args.next(), args.next(), error.kind()) {
        (Some("page"), Some("create"), ErrorKind::UnknownArgument) if matches!(error.get(ContextKind::InvalidArg), Some(ContextValue::String(arg)) if arg == "--parent") => {
            "To create a child page, use `tmt colab subpage create PARENT --title TITLE`. Add --html for an HTML page."
        }
        _ => return error,
    };
    clap::Error::raw(error.kind(), hint)
}

fn main() -> ExitCode {
    if std::env::args().nth(1).as_deref() == Some("__decoder") {
        return tmt_colab::decoder::child_main();
    }
    let words: Vec<String> = std::env::args().skip(1).collect();
    let json_output = words.iter().any(|s| s == "--json");
    let command = if json_output {
        grammar().color(clap::ColorChoice::Never)
    } else {
        grammar()
    };
    if let Route::Help(mut command) = tmt_cli_style::route(&command, &words) {
        let _ = command.print_help();
        return ExitCode::SUCCESS;
    }
    let matches = match command.try_get_matches() {
        Ok(m) => m,
        Err(e) => {
            let e = command_refusal(e, &words);
            let help = matches!(
                e.kind(),
                clap::error::ErrorKind::DisplayHelp | clap::error::ErrorKind::DisplayVersion
            );
            if json_output && !help {
                let _ = writeln!(
                    tmt_cli_style::stream::stdout(true),
                    "{}",
                    json!({"error":{"code":"COLAB_INPUT_INVALID","message":e.to_string()}})
                );
            } else {
                let _ = e.print();
            }
            return if help {
                ExitCode::SUCCESS
            } else {
                ExitCode::FAILURE
            };
        }
    };
    match run(&matches) {
        Ok(()) => ExitCode::SUCCESS,
        Err(reported_error) => {
            let patch_failure = reported_error.downcast_ref::<cli_edit_locks::PatchFailure>();
            let error =
                patch_failure.map_or(reported_error.as_ref(), |failure| failure.cause.as_ref());
            let cli_failure = error.downcast_ref::<cli_management::ManagementFault>();
            let start = error.downcast_ref::<serve::StartFault>();
            let code = start.map_or_else(|| error_code(error), |fault| fault.code.as_str());
            let schema = schema_fault(error);
            let next = schema.and_then(tmt_colab::store::Fault::next);
            // Creation keeps correlation in ManagementFault; its typed refusal still owns the fix.
            let template_refusal = error
                .downcast_ref::<tmt_colab::template_catalog::Refusal>()
                .or_else(|| {
                    cli_failure
                        .and_then(|failure| failure.source.as_deref())
                        .and_then(|cause| {
                            cause.downcast_ref::<tmt_colab::template_catalog::Refusal>()
                        })
                });
            let hint = start
                .and_then(|fault| fault.hint.as_deref())
                .or_else(|| template_refusal.and_then(tmt_colab::template_catalog::Refusal::hint))
                .or_else(|| schema.and_then(tmt_colab::store::Fault::hint));
            if json_output {
                let mut value = cli_failure
                    .map(|e| e.correlation.clone())
                    .unwrap_or_else(|| json!({}));
                value["error"] = json!({"code":code,"message":reported_error.to_string()});
                if let Some(conflict) = error.downcast_ref::<cli_work::OrderConflict>() {
                    value["error"]["current"] = conflict.0.clone();
                }
                if let Some(reason) = tmt_colab::work_admission::reason(error) {
                    value["error"]["reason"] = json!(reason);
                }
                if let Some(failure) = patch_failure {
                    value["lockRelease"] = json!(failure.release);
                }
                if let Some(hint) = hint {
                    value["error"]["hint"] = json!(hint);
                }
                if let Some(refused) = error.downcast_ref::<tmt_colab::question_registry::Refused>()
                {
                    value["findings"] = cli_page_check::findings_json(&refused.findings);
                }
                let diagram_findings = error
                    .downcast_ref::<tmt_colab::blocks::diagram::Refused>()
                    .map(|refused| refused.0.as_slice())
                    .or_else(|| {
                        error
                            .downcast_ref::<tmt_colab::page::ipc::WriteError>()
                            .map(|error| error.findings())
                    });
                if let Some(findings) = diagram_findings.filter(|findings| !findings.is_empty()) {
                    value["findings"] = json!(findings);
                }
                if let Some(usage) = error
                    .downcast_ref::<tmt_colab::page::ipc::WriteError>()
                    .and_then(|error| error.usage())
                    .or_else(|| {
                        error
                            .downcast_ref::<tmt_colab::attachments::CapacityRefusal>()
                            .map(|error| &error.0)
                    })
                {
                    value["error"]["usage"] = json!(usage);
                }
                if let Some(counts) = error
                    .downcast_ref::<tmt_colab::page::ipc::WriteError>()
                    .and_then(|error| error.attachment_slots())
                {
                    value["error"]["attachmentSlots"] = json!(counts);
                }
                if let Some((stored, supported)) =
                    schema.and_then(tmt_colab::store::Fault::schema_versions)
                {
                    value["error"]["storeSchema"] = json!(stored);
                    value["error"]["supportedSchema"] = json!(supported);
                }
                if let Some(next) = next {
                    value["next"] = json!(next);
                }
                if let Some(path) = error
                    .downcast_ref::<tmt_colab::export::Fault>()
                    .and_then(|fault| fault.partial_directory())
                {
                    value["error"]["partialDirectory"] = json!(path);
                }
                let _ = writeln!(tmt_cli_style::stream::stdout(true), "{}", value);
            } else {
                let mut output = tmt_cli_style::stream::stderr();
                let terminal = output.terminal();
                let _ = tmt_cli_style::message::error(
                    &mut output,
                    terminal,
                    &reported_error.to_string(),
                    hint,
                );
            }
            ExitCode::FAILURE
        }
    }
}

#[cfg(test)]
mod cli_style_allowlist;
#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn schema_restart_hint_parses_without_execution() {
        let fault = tmt_colab::store::Fault::OutdatedSchema(4);
        let hint = fault.hint().unwrap();
        assert_eq!(
            hint,
            "Run tmt colab stop, then tmt colab serve --background."
        );
        for command in fault.next().unwrap() {
            let words = Example {
                command,
                note: "Stop the old service, then start the migration-owning serve",
            }
            .argv()
            .unwrap();
            assert_eq!(&words[..2], &["tmt", "colab"]);
            grammar()
                .try_get_matches_from(
                    std::iter::once("colab").chain(words[2..].iter().map(String::as_str)),
                )
                .unwrap();
        }
        // Upgrade is a core-owned command, covered by its existing printed-command guard.
        assert_eq!(
            tmt_colab::store::Fault::UnsupportedSchema(99, None).hint(),
            Some("Run tmt upgrade, then try again.")
        );
        assert_eq!(
            tmt_colab::store::Fault::UnsupportedSchema(99, None).next(),
            Some(&["tmt upgrade"][..])
        );
    }
    #[test]
    fn hidden_commands_are_listed_with_a_reason_and_double_underscore_commands_are_hidden() {
        let report = tmt_cli_style::audit::hidden_report(
            &grammar(),
            &["tmt", "colab"],
            cli_style_allowlist::HIDDEN,
        );
        assert!(report.is_empty(), "{}", report.join("\n"));
    }
    #[test]
    fn help_and_examples_obey_shared_style() {
        let help = |words: &[String]| match tmt_cli_style::route(&grammar(), words) {
            Route::Help(command) => Ok(tmt_cli_style::help_text(
                &command,
                tmt_cli_style::Terminal::PLAIN,
            )),
            _ => match grammar().try_get_matches_from(
                std::iter::once("colab").chain(words.iter().map(String::as_str)),
            ) {
                Err(e) if e.kind() == clap::error::ErrorKind::DisplayHelp => Ok(e.to_string()),
                Err(e) => Err(e.to_string()),
                Ok(_) => Err("Not a help request.".into()),
            },
        };
        let parse = |words: &[String]| {
            grammar()
                .try_get_matches_from(
                    std::iter::once("colab").chain(words.iter().map(String::as_str)),
                )
                .map(|_| ())
                .map_err(|e| e.to_string())
        };
        let violations = tmt_cli_style::audit::walk(
            &grammar(),
            &tmt_cli_style::audit::Probe {
                program: &["tmt", "colab"],
                help: &help,
                parse: &parse,
            },
        );
        assert!(violations.is_empty(), "{violations:?}");
        assert!(
            tmt_cli_style::audit::list_spelling_report(&grammar(), &["tmt", "colab"]).is_empty()
        );
    }
}
