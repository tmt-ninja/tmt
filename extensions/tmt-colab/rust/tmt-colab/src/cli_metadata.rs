//! Root-local question, creator and resource commands. Routing references are resolved before the existing
//! conditional content publisher runs; selecting an identity never changes writer authority.
use crate::cli_management::{fail, resolve_page};
use clap::{Arg, ArgMatches, Command};
use serde_json::{Value, json};
use std::{
    io::Write,
    path::Path,
    time::{SystemTime, UNIX_EPOCH},
};
use tmt_cli_style::Example;
use tmt_colab::{
    Result,
    core::{self, IdentityLookup},
    decoder::{Decoder, StructuredKind},
    keyring::{Keyring, Layout},
    page::{self, Fault},
    store::Store,
};

fn spec(name: &'static str, summary: &'static str, details: &'static str) -> Command {
    let examples: &'static [Example] = match name {
        "add" => &[Example {
            command: "tmt colab question add 10000000-0000-4000-8000-000000000001 --id 10000000-0000-4000-8000-000000000001 --agent NAME --json",
            note: "Register a question before writing its source",
        }],
        "handle" => &[Example {
            command: "tmt colab question handle 10000000-0000-4000-8000-000000000001 10000000-0000-4000-8000-000000000001 --json",
            note: "Mark a registered question handled",
        }],
        "reask" => &[Example {
            command: "tmt colab question reask 10000000-0000-4000-8000-000000000001 20000000-0000-4000-8000-000000000002 --file round.json --json",
            note: "Ask an answered question again in the same block with the next round's choices",
        }],
        "reopen" => &[Example {
            command: "tmt colab question reopen 10000000-0000-4000-8000-000000000001 10000000-0000-4000-8000-000000000001 --json",
            note: "Reopen a handled question",
        }],
        "creator" => &[Example {
            command: "tmt colab page creator 10000000-0000-4000-8000-000000000001 NAME --json",
            note: "Change the creator used by new drafts",
        }],
        _ => &[Example {
            command: "tmt colab question ls 10000000-0000-4000-8000-000000000001 --json",
            note: "Inspect registered questions",
        }],
    };
    crate::cli_work::spec(name, summary, details, examples)
}

fn revision() -> Arg {
    Arg::new("expected-revision")
        .long("expected-revision")
        .value_parser(crate::revision_token)
        .help("Refuse unless this revision is still current; otherwise use the revision just read")
}
pub fn resource_command() -> Command {
    let mut command = crate::cli_work::spec(
        "resource",
        "Manage a page's conversation resources",
        "Only the page owner can change resources. Removed resources stay removed until explicitly restored.",
        &[Example {
            command: "tmt colab resource pin 01234567 url:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef --json",
            note: "Pin a resource by its exact key",
        }],
    )
    .subcommand_required(true)
    .subcommand(
        crate::cli_work::spec(
            "ls",
            "List resources from this page's Chat and Comments",
            "Shows admitted links and files in the current epoch, with first and latest provenance.",
            &[Example {
                command: "tmt colab resource ls 01234567 --json",
                note: "Read resource keys and the fenced revision",
            }],
        )
        .alias("list")
        .arg(crate::cli_grammar::page()),
    );
    const ACTIONS: [(&str, &str, &[Example]); 5] = [
        (
            "rename",
            "Set a resource's display title",
            &[Example {
                command: "tmt colab resource rename 01234567 url:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef \"Release notes\" --json",
                note: "Use the exact resource key.",
            }],
        ),
        (
            "pin",
            "Pin a resource",
            &[Example {
                command: "tmt colab resource pin 01234567 url:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef --json",
                note: "Use the exact resource key.",
            }],
        ),
        (
            "remove",
            "Hide a resource until explicitly restored",
            &[Example {
                command: "tmt colab resource remove 01234567 url:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef --json",
                note: "Use the exact resource key.",
            }],
        ),
        (
            "restore",
            "Restore a removed resource",
            &[Example {
                command: "tmt colab resource restore 01234567 url:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef --json",
                note: "Use the exact resource key.",
            }],
        ),
        (
            "update",
            "Set an agent title or status",
            &[Example {
                command: "tmt colab resource update 01234567 url:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef --status ci-running --json",
                note: "Use the exact resource key.",
            }],
        ),
    ];
    for (name, summary, examples) in ACTIONS {
        let mut action = crate::cli_work::spec(
            name,
            summary,
            "Uses the exact resource key. An invalid action or stale page revision leaves the page unchanged.",
            examples,
        )
        .arg(crate::cli_grammar::page())
        .arg(Arg::new("key").required(true).index(2).value_name("RESOURCE_KEY"))
        .arg(revision());
        if name == "rename" {
            action = action.arg(
                Arg::new("title")
                    .required(true)
                    .index(3)
                    .value_name("TITLE"),
            );
        }
        if name == "update" {
            action = action
                .arg(
                    Arg::new("title")
                        .long("title")
                        .value_name("TITLE")
                        .required_unless_present("status"),
                )
                .arg(
                    Arg::new("status")
                        .long("status")
                        .value_parser(tmt_colab::resources::STATUSES),
                );
        }
        command = command.subcommand(action);
    }
    command
}

pub fn state_command() -> Command {
    crate::cli_work::spec(
        "state",
        "Set the page's manual state",
        "Only an explicit owner action changes the state; progress never changes it.",
        &[Example {
            command: "tmt colab page state 10000000-0000-4000-8000-000000000001 done --json",
            note: "Mark a page done",
        }],
    )
    .arg(crate::cli_grammar::page())
    .arg(
        Arg::new("state")
            .required(true)
            .index(2)
            .value_parser(["todo", "in-progress", "done"]),
    )
    .arg(revision())
}

pub fn title_command() -> Command {
    crate::cli_work::spec(
        "title",
        "Rename a page",
        "Changes the page's title everywhere it is read live; the page's own text, headings included, stays as written. Messages already sent keep the title they were sent with.",
        &[Example {
            command: "tmt colab page title 10000000-0000-4000-8000-000000000001 'Launch plan' --json",
            note: "Rename a page",
        }],
    )
    .arg(crate::cli_grammar::page())
    .arg(Arg::new("title").required(true).index(2).value_name("TITLE"))
    .arg(revision())
}

pub fn icon_command() -> Command {
    crate::cli_work::spec(
        "icon",
        "Set or remove a page's icon",
        "The icon is one emoji, shown before the page's title, in its bar and in the page lists. --clear removes it.",
        &[
            Example {
                command: "tmt colab page icon 10000000-0000-4000-8000-000000000001 '🧭' --json",
                note: "Give a page an icon",
            },
            Example {
                command: "tmt colab page icon 10000000-0000-4000-8000-000000000001 --clear --json",
                note: "Remove it",
            },
        ],
    )
    .arg(crate::cli_grammar::page())
    .arg(
        Arg::new("icon")
            .index(2)
            .value_name("EMOJI")
            .required_unless_present("clear")
            .conflicts_with("clear"),
    )
    .arg(
        Arg::new("clear")
            .long("clear")
            .action(clap::ArgAction::SetTrue)
            .help("Remove the page's icon"),
    )
    .arg(revision())
}

pub fn set_command() -> Command {
    let mut command = crate::cli_work::spec(
        "set",
        "Change a page's work fields",
        "Only named fields change; explicit clear flags remove optional values.",
        &[Example {
            command: "tmt colab page set 01234567 --priority high --next 'Review the result' --json",
            note: "Update two work fields in one revision",
        }],
    )
    .arg(crate::cli_grammar::page())
    .arg(revision());
    for name in ["owner", "priority", "next", "blocked", "team", "agent"] {
        let mut arg = Arg::new(name).long(name).value_name("VALUE");
        if name == "priority" {
            arg = arg.value_parser(["high", "normal", "low"]);
        }
        if name == "agent" {
            arg = arg
                .value_name("NAME|UUID")
                .help("Make this the agent's own page (#7522); an agent has one");
        }
        command = command.arg(arg);
    }
    for (name, field) in [
        ("clear-owner", "owner"),
        ("clear-next", "next"),
        ("clear-blocked", "blocked"),
        ("clear-team", "team"),
        ("clear-agent", "agent"),
    ] {
        command = command.arg(
            Arg::new(name)
                .long(name)
                .action(clap::ArgAction::SetTrue)
                .conflicts_with(field),
        );
    }
    command
}

pub fn question_command() -> Command {
    let mut command = spec("question", "Register and handle a page's questions",
        "Question registration and handling are editor-owned content. Answered state comes from verified answers, independently of Ask delivery. Changes use the current verified revision and never open a browser.")
        .subcommand_required(true)
        .subcommand(spec("ls", "List registered questions", "Reads the current registry without writing.").alias("list").arg(crate::cli_grammar::page()));
    for (name, summary) in [
        ("add", "Register a question or update its routing and title"),
        ("handle", "Mark a registered question handled"),
        ("reopen", "Reopen a handled question"),
    ] {
        let mut action = spec(
            name,
            summary,
            "An invalid question, identity, task or stale revision refuses the entire change.",
        )
        .arg(crate::cli_grammar::page())
        .arg(revision());
        if name == "add" {
            action = action
                .arg(Arg::new("id").long("id").required(true).value_name("UUID"))
                .arg(
                    Arg::new("agent")
                        .long("agent")
                        .value_name("NAME|UUID")
                        .help("Assign this identity; omit to inherit the creator or keep answers on the page"),
                )
                .arg(Arg::new("title").long("title").value_name("TITLE"))
                .arg(Arg::new("group").long("group").value_name("UUID"));
        } else {
            action = action.arg(Arg::new("id").index(2).required(true).value_name("UUID"));
            if name == "handle" {
                action = action.arg(Arg::new("task").long("task").value_name("T-N"));
            }
        }
        command = command.subcommand(action);
    }
    command.subcommand(
        spec(
            "reask",
            "Ask an answered or handled question again in the same block",
            "The round asked now stays readable under the next one (question ls lists each earlier round with its answer). FILE is JSON with any of title, description, kind, choices and other: what the next round asks; the rest stays. A question that is still open is changed in place instead, with tmt colab block text or props. Its answers go to the same recipient. At most 10 rounds.",
        )
        .arg(crate::cli_grammar::page())
        .arg(Arg::new("block").index(2).required(true).value_name("BLOCK"))
        .arg(
            Arg::new("file")
                .long("file")
                .required(true)
                .value_name("FILE")
                .help("JSON with the next round's title, description, kind, choices or other"),
        ),
    )
}

/// `question reask` (#7452): the next round's changes as one `reask` block op, written as a block
/// batch is. Only the keys a round asks are read; anything else refuses before a write.
fn reask(root: &Path, args: &ArgMatches) -> Result<()> {
    let path = args.get_one::<String>("file").expect("file");
    let round: Value =
        serde_json::from_str(&std::fs::read_to_string(path)?).map_err(|_| Fault::Invalid)?;
    let fields = round.as_object().ok_or(Fault::Invalid)?;
    if fields.is_empty()
        || !fields.keys().all(|name| {
            matches!(
                name.as_str(),
                "title" | "description" | "kind" | "choices" | "other"
            )
        })
    {
        return Err(fail(
            "COLAB_INPUT_INVALID",
            "A round file is JSON with any of title, description, kind, choices and other. Nothing was written.",
        ));
    }
    let block = args.get_one::<String>("block").expect("block");
    let mut op = serde_json::json!({"op": "reask", "id": block});
    if let Some(title) = fields.get("title") {
        op["text"] = title.clone();
    }
    let props: serde_json::Map<String, Value> = fields
        .iter()
        .filter(|(name, _)| name.as_str() != "title")
        .map(|(name, value)| (name.clone(), value.clone()))
        .collect();
    if !props.is_empty() {
        op["props"] = Value::Object(props);
    }
    let page = args.get_one::<String>("page").expect("page");
    let (receipt, blocks) =
        crate::cli_block::write_blocks(root, page, &serde_json::json!([op]), None)?;
    let json_output = args.get_flag("json");
    let mut output = tmt_cli_style::stream::stdout(json_output);
    if json_output {
        let mut value = serde_json::to_value(&receipt)?;
        value["ops"] = blocks["ops"].clone();
        if let Some(message) = crate::reopened_question_hint(&receipt) {
            value["questionHint"] = serde_json::json!(message);
        }
        writeln!(output, "{value}")?;
    } else {
        let terminal = output.terminal();
        tmt_cli_style::message::success(&mut output, terminal, "Asked again in the same block")?;
    }
    Ok(())
}
pub fn creator_command() -> Command {
    spec("creator", "Change the page creator used by new question drafts",
        "Selects a stable identity reference, attributed to the current editor. It changes neither the original author nor already-sent messages.")
        .arg(crate::cli_grammar::page()).arg(Arg::new("agent").index(2).required(true).value_name("NAME|UUID")).arg(revision())
}

/// A transient lookup observation; only the stable ID and observed label enter content metadata.
pub(crate) struct SelectedAgent {
    pub agent: Value,
    pub unverified: bool,
}
pub(crate) fn select_agent(
    selector: &str,
    stored: &[Value],
    retry: &str,
    uuid_fix: &str,
) -> Result<SelectedAgent> {
    select_observed(
        selector,
        stored,
        core::identity_lookup(selector),
        retry,
        uuid_fix,
    )
}
fn select_observed(
    selector: &str,
    stored: &[Value],
    lookup: IdentityLookup,
    retry: &str,
    uuid_fix: &str,
) -> Result<SelectedAgent> {
    match lookup {
        IdentityLookup::Found(caller) => Ok(SelectedAgent {
            agent: json!({"id":caller.agent_id.expect("resolved ID"),"name":caller.name}),
            unverified: false,
        }),
        IdentityLookup::NotFound => Err(fail(
            "COLAB_QUESTION_AGENT_UNKNOWN",
            &format!(
                "The identity {selector:?} was not found. Nothing was written. Select a known identity and retry: {retry}"
            ),
        )),
        IdentityLookup::Unavailable => {
            let matching: Vec<_> = stored
                .iter()
                .filter(|agent| agent["id"] == selector || agent["name"] == selector)
                .collect();
            if let Some(agent) = matching.first()
                && matching.iter().all(|other| other["id"] == agent["id"])
            {
                return Ok(SelectedAgent {
                    agent: (*agent).clone(),
                    unverified: true,
                });
            }
            if tmt_colab_model::values::core_id(selector).is_ok() {
                return Ok(SelectedAgent {
                    agent: json!({"id":selector,"name":selector}),
                    unverified: true,
                });
            }
            Err(fail(
                "COLAB_IDENTITY_UNVERIFIED",
                &format!(
                    "Core identity lookup is unavailable, so this new name cannot be bound to an ID. Nothing was written. Replace UUID with the identity's canonical UUID: {uuid_fix}. Or retry when lookup is available: {retry}"
                ),
            ))
        }
    }
}
/// Captured once before source admission or local initialization.
pub(crate) struct CreateMetadata {
    pub caller: Option<core::CallerSnapshot>,
    pub selected: Option<SelectedAgent>,
    /// The name of the template the page starts from.
    pub template: Option<String>,
    /// The page of that template when it is a user template.
    pub template_page: Option<String>,
    /// The template was not named: it is the space's default.
    pub template_default: bool,
}
pub(crate) fn creation(args: &ArgMatches, template: Option<&str>) -> Result<CreateMetadata> {
    let caller = core::caller_snapshot();
    let selected = if let Some(selector) = args.get_one::<String>("creator") {
        let option = tmt_colab::repair::option;
        let title = option("title", args.get_one::<String>("title").expect("title"));
        // These commands bind the identity before a create. The original source/layout options
        // remain on the command the caller retries; no source is silently dropped.
        let prefix = format!("tmt colab page create --html {title}");
        let mut suffix = String::new();
        if let Some(template) = template {
            suffix.push_str(&format!(" {}", option("template", template)));
        } else {
            if let Some(layout) = args.get_one::<String>("layout") {
                suffix.push_str(&format!(" {}", option("layout", layout)));
            }
            if let Some(file) = args.get_one::<std::path::PathBuf>("file") {
                suffix.push_str(&format!(" {}", option("file", &file.to_string_lossy())));
            }
        }
        if let Some(reason) = args.get_one::<String>("reason") {
            suffix.push_str(&format!(" {}", option("reason", reason)));
        }
        Some(select_agent(
            selector,
            &[],
            &format!("{prefix} {}{suffix}", option("creator", selector)),
            &format!("{prefix} --creator UUID{suffix}"),
        )?)
    } else {
        default_creator(caller.as_ref())
    };
    Ok(CreateMetadata {
        caller,
        selected,
        template: template.map(str::to_owned),
        template_page: None,
        template_default: false,
    })
}
pub(crate) fn default_creator(caller: Option<&core::CallerSnapshot>) -> Option<SelectedAgent> {
    caller.and_then(|caller| {
        caller.agent_id.as_ref().map(|id| SelectedAgent {
            agent: json!({"id":id,"name":caller.name}),
            unverified: false,
        })
    })
}
/// Anonymous templates register unassigned questions; an observed creator fills their target.
pub(crate) fn template_source(
    template: &tmt_colab::templates::Template,
    metadata: &CreateMetadata,
) -> Result<String> {
    Ok(tmt_colab::templates::source_for_creator(
        &template.source()?,
        metadata
            .selected
            .as_ref()
            .and_then(|selected| selected.agent["name"].as_str()),
    ))
}
pub(crate) fn admit_create_file(
    source: &str,
    args: &ArgMatches,
    metadata: &CreateMetadata,
) -> Result<()> {
    let report = tmt_colab::page_check::check(source).map_err(|_| Fault::Capacity)?;
    if report.question_sources.is_empty() {
        return Ok(());
    }
    let quote = tmt_colab::repair::argument;
    let option = tmt_colab::repair::option;
    let selected = metadata
        .selected
        .as_ref()
        .and_then(|selected| selected.agent["id"].as_str());
    let mut create = format!(
        "tmt colab page create --html {}",
        option("title", args.get_one::<String>("title").expect("title")),
    );
    if let Some(creator) = selected {
        create.push_str(&format!(" --creator {}", quote(creator)));
    }
    for field in ["layout", "reason"] {
        if let Some(value) = args.get_one::<String>(field) {
            create.push_str(&format!(" {}", option(field, value)));
        }
    }
    let mut lines = vec![create + " --no-open"];
    for question in &report.question_sources {
        if !tmt_colab::page_check::valid_question_id(&question.id) {
            continue;
        }
        let mut register = format!("tmt colab question add PAGE --id {}", quote(&question.id));
        if !question.agent.trim().is_empty() {
            let agent = if tmt_colab::decoder::valid_publisher_agent(question.agent.trim()) {
                question.agent.trim()
            } else {
                "AGENT_UUID"
            };
            register.push_str(&format!(" {}", option("agent", agent)));
        }
        if let Some(accepted) = report
            .questions
            .iter()
            .find(|value| value.id == question.id)
        {
            register.push_str(&format!(" {}", option("title", &accepted.title)));
            if let Some(group) = &accepted.group {
                register.push_str(&format!(" --group {}", quote(group)));
            }
        }
        lines.push(register);
    }
    let file = args
        .get_one::<std::path::PathBuf>("file")
        .expect("authored file");
    lines.push("tmt colab page read PAGE --json".into());
    lines.push(format!(
        "tmt colab page patch PAGE --lines A:B --range-sha256 HASH {}",
        option("file", &file.to_string_lossy())
    ));
    Err(fail(
        "COLAB_QUESTION_UNREGISTERED",
        &format!(
            "Authored question blocks must be registered before their first source write. Nothing was created. Run the create command, replacing UUID with a known canonical identity UUID when shown, replace PAGE below with its returned page ID, then register and patch (replace A:B with the current source line range and HASH with its rangeSha256 from page read --lines A:B --json; for stdin, save the source in a file first):\n{}",
            lines.join("\n")
        ),
    ))
}

pub(crate) fn now() -> Result<u64> {
    Ok(SystemTime::now()
        .duration_since(UNIX_EPOCH)?
        .as_millis()
        .try_into()?)
}

/// One owner change of a page's work fields or title, fenced on `expected` (the revision the
/// caller read; a change since then is a stale base), published as `page set` and `page title`
/// publish theirs: through the serve when one runs (#7522 sync).
pub(crate) fn publish_owner_change(
    layout: &Layout,
    key: &Keyring,
    page_id: &str,
    kind: StructuredKind,
    action: &str,
    body: &Value,
    expected: &str,
) -> Result<page::Receipt> {
    let lock = crate::write_owner(layout)?;
    let store = Store::read(layout)?;
    store.require_current_schema()?;
    let mut decoder = Decoder::new(std::env::current_exe()?)?;
    let prepared = page::prepare_structured_publication(
        &store,
        key,
        page_id,
        page::StructuredAction {
            kind,
            action,
            body,
            expected_revision: Some(expected),
            display_agent: None,
            operation_id: None,
        },
        &mut decoder,
        &now,
    );
    let closed = store.close();
    let prepared = prepared?;
    closed?;
    crate::publish_structured_owned(
        layout,
        key,
        page_id,
        prepared,
        &mut decoder,
        now,
        lock.as_ref(),
    )
}

pub fn run(root: &Path, group: &str, args: &ArgMatches) -> Result<()> {
    let resource = group == "resource";
    let (name, args) = if group == "question" || resource {
        args.subcommand().expect("required metadata command")
    } else {
        (group, args)
    };
    if group == "question" && name == "reask" {
        return reask(root, args);
    }
    let resource_base = if resource && matches!(name, "ls" | "update") {
        match crate::door::Door::lookup() {
            crate::door::Lookup::Running(door) => Some(door.url("x/colab/")),
            _ => {
                return Err(fail(
                    "COLAB_UNAVAILABLE",
                    "Start tmt colab serve before listing or updating resources.",
                ));
            }
        }
    } else {
        None
    };
    let layout = Layout::existing(root)?.ok_or(Fault::Missing)?;
    let key = Keyring::read(&layout)?;
    let lock = if name == "ls" {
        None
    } else {
        crate::write_owner(&layout)?
    };
    let store = Store::read(&layout)?;
    store.require_current_schema()?;
    let page_id = resolve_page(&store, &key, args.get_one::<String>("page").expect("page"))?;
    let mut decoder = Decoder::new(std::env::current_exe()?)?;
    let resource_listing = resource_base
        .as_deref()
        .map(|base| tmt_colab::resources::read(&store, &key, &page_id, &mut decoder, base))
        .transpose()?;
    if resource && name == "ls" {
        let listing = resource_listing.expect("required Resources listing");
        store.close()?;
        let mut output = tmt_cli_style::stream::stdout(args.get_flag("json"));
        if args.get_flag("json") {
            writeln!(output, "{}", serde_json::to_string(&listing)?)?;
        } else {
            let terminal = output.terminal();
            let mut rows = vec![("revision", listing.revision)];
            rows.extend(
                listing
                    .resources
                    .iter()
                    .map(|row| (row.key.as_str(), format!("{} · {}", row.group, row.title))),
            );
            tmt_cli_style::detail::write(&mut output, terminal, "RESOURCES", &rows)?;
        }
        return Ok(());
    }
    // A rename needs only the revision, so it reaches a dashboard too, which has no metadata read.
    let (current, current_revision) = if let Some(listing) = resource_listing {
        if args
            .get_one::<String>("expected-revision")
            .is_some_and(|expected| *expected != listing.revision)
        {
            return Err(Fault::StaleBase.into());
        }
        let key = args.get_one::<String>("key").expect("resource key");
        if !listing.resources.iter().any(|row| &row.key == key) {
            return Err(fail(
                "COLAB_INPUT_INVALID",
                "Resource key is not in the current index. Run tmt colab resource ls again.",
            ));
        }
        (None, listing.revision)
    } else if resource || matches!(name, "title" | "icon") {
        (None, page::revision(&store, &key, &page_id)?)
    } else {
        let read = page::read_metadata(&store, &key, &page_id, &mut decoder)?;
        let revision = read.revision.clone();
        (Some(read), revision)
    };
    if name == "ls" {
        let current = current.expect("metadata read");
        store.close()?;
        let value = json!({"pageId":page_id,"revision":current.revision,"questions":current.question_states});
        let mut output = tmt_cli_style::stream::stdout(args.get_flag("json"));
        if args.get_flag("json") {
            writeln!(output, "{value}")?;
        } else {
            let creator = current.creator.as_ref().map(|value| value["agent"].clone()).or_else(||
                current.creation_recipient.as_ref().map(|recipient| json!({"id":recipient.agent_id,"name":current.original_author.as_deref().unwrap_or(&recipient.agent_id)})));
            let terminal = output.terminal();
            let rows: Vec<_> = value["questions"]
                .as_array()
                .expect("registry")
                .iter()
                .map(|entry| {
                    (
                        entry["id"].as_str().unwrap_or_default(),
                        format!(
                            "{} · {} · {}{}",
                            entry["state"].as_str().unwrap_or_default(),
                            tmt_colab::question_registry::question_agent(entry, creator.as_ref())
                                .and_then(|agent| agent["name"].as_str())
                                .unwrap_or("On this page"),
                            entry["title"].as_str().unwrap_or_default(),
                            // A question block made before descriptions were required (#7436).
                            if entry["description"] == "missing" {
                                " · no description"
                            } else {
                                ""
                            }
                        ),
                    )
                })
                .collect();
            tmt_cli_style::detail::write(&mut output, terminal, "QUESTIONS", &rows)?;
        }
        return Ok(());
    }
    let mut body = json!({});
    let mut identity_verified = None;
    let (kind, action) = if resource {
        body["key"] = json!(args.get_one::<String>("key").expect("resource key"));
        body["op"] = json!(if name == "update" {
            "agentUpdate"
        } else {
            name
        });
        if matches!(name, "rename" | "update")
            && let Some(title) = args.get_one::<String>("title")
        {
            body["title"] = json!(title);
        }
        if name == "update"
            && let Some(status) = args.get_one::<String>("status")
        {
            body["status"] = json!(status);
        }
        (StructuredKind::Resources, "page.resource")
    } else if name == "set" {
        for field in ["priority", "next", "blocked", "team"] {
            if let Some(value) = args.get_one::<String>(field) {
                body[field] = json!(value);
            }
        }
        for (flag, field) in [
            ("clear-owner", "owner"),
            ("clear-next", "next"),
            ("clear-blocked", "blocked"),
            ("clear-team", "team"),
            ("clear-agent", "agent"),
        ] {
            if args.get_flag(flag) {
                body[field] = Value::Null;
            }
        }
        if let Some(selector) = args.get_one::<String>("agent") {
            let selected = select_agent(
                selector,
                &[],
                &format!(
                    "tmt colab page set {page_id} {}",
                    tmt_colab::repair::option("agent", selector)
                ),
                &format!("tmt colab page set {page_id} --agent UUID"),
            )?;
            body["agent"] = selected.agent;
            identity_verified = Some(!selected.unverified);
        }
        if let Some(selector) = args.get_one::<String>("owner") {
            let selected = select_agent(
                selector,
                &[],
                &format!(
                    "tmt colab page set {page_id} {}",
                    tmt_colab::repair::option("owner", selector)
                ),
                &format!("tmt colab page set {page_id} --owner UUID"),
            )?;
            body["owner"] = selected.agent;
            identity_verified = Some(!selected.unverified);
        }
        (StructuredKind::WorkFields, "page.set")
    } else if name == "title" {
        body["title"] = json!(args.get_one::<String>("title").expect("title"));
        (StructuredKind::Title, "page.title")
    } else if name == "icon" {
        body["icon"] = args
            .get_one::<String>("icon")
            .map_or(Value::Null, |icon| json!(icon));
        (StructuredKind::Icon, "page.icon")
    } else if name == "state" {
        body["state"] = json!(args.get_one::<String>("state").expect("state"));
        (StructuredKind::PageState, "page.state")
    } else if name == "creator" {
        (StructuredKind::Creator, "creator.set")
    } else {
        (
            StructuredKind::Questions,
            match name {
                "add" => "question.add",
                "handle" => "question.handle",
                "reopen" => "question.reopen",
                _ => unreachable!(),
            },
        )
    };
    if !resource && !matches!(name, "creator" | "state" | "set" | "title" | "icon") {
        body["id"] = json!(args.get_one::<String>("id").expect("id"));
        for field in if name == "add" {
            &["title", "group"][..]
        } else if name == "handle" {
            &["task"][..]
        } else {
            &[][..]
        } {
            if let Some(value) = args.get_one::<String>(field) {
                body[*field] = json!(value);
            }
        }
    }
    if matches!(name, "add" | "creator")
        && let Some(selector) = args.get_one::<String>("agent")
    {
        let current = current.as_ref().expect("metadata read");
        let mut stored = Vec::new();
        if let Some(creator) = &current.creator {
            stored.push(creator["agent"].clone());
        } else if let Some(recipient) = &current.creation_recipient {
            stored.push(json!({"id":recipient.agent_id,"name":current.original_author.as_deref().unwrap_or(&recipient.agent_id)}));
        }
        if let Some(entries) = current.questions.as_ref().and_then(Value::as_array) {
            stored.extend(
                entries
                    .iter()
                    .filter_map(|entry| entry.get("agent").cloned()),
            );
        }
        let quote = tmt_colab::repair::argument;
        let prefix = if name == "creator" {
            format!("tmt colab page creator {page_id}")
        } else {
            format!(
                "tmt colab question add {page_id} --id {}",
                quote(body["id"].as_str().expect("id"))
            )
        };
        let mut suffix = String::new();
        for field in ["title", "group"] {
            if let Some(value) = body.get(field).and_then(Value::as_str) {
                suffix.push_str(&format!(" {}", tmt_colab::repair::option(field, value)));
            }
        }
        if let Some(revision) = args.get_one::<String>("expected-revision") {
            suffix.push_str(&format!(" --expected-revision {}", quote(revision)));
        }
        let (retry, uuid_fix) = if name == "creator" {
            // Positional names may begin with a hyphen; flags belong before the terminator.
            (
                format!("{prefix}{suffix} -- {}", quote(selector)),
                format!("{prefix}{suffix} -- UUID"),
            )
        } else {
            (
                format!(
                    "{prefix} {}{suffix}",
                    tmt_colab::repair::option("agent", selector)
                ),
                format!("{prefix} --agent UUID{suffix}"),
            )
        };
        let selected = select_agent(selector, &stored, &retry, &uuid_fix)?;
        body["agent"] = selected.agent;
        identity_verified = Some(!selected.unverified);
    }
    let display_agent = core::caller_snapshot().map(|caller| {
        let mut agent = json!({"name":caller.name});
        if let Some(id) = caller.agent_id {
            agent["id"] = json!(id);
        }
        agent
    });
    if resource
        && name == "update"
        && !display_agent
            .as_ref()
            .is_some_and(|agent| agent.get("id").is_some())
    {
        return Err(fail(
            "COLAB_INVALID",
            "Resource updates require an identified local agent.",
        ));
    }
    let expected = args
        .get_one::<String>("expected-revision")
        .map(String::as_str)
        .unwrap_or(&current_revision);
    // A team has one Work page (#7314), as the browser's `page.set` admits.
    if let Some(team) = body.get("team").and_then(Value::as_str) {
        tmt_colab::work_admission::admit_team(&layout, &store, &key, &mut decoder, &page_id, team)?;
    }
    // An agent has one page of its own (#7522).
    if let Some(agent) = body.get("agent").filter(|agent| !agent.is_null()) {
        tmt_colab::work_admission::admit_agent(
            &layout,
            &store,
            &key,
            &mut decoder,
            &page_id,
            agent,
        )?;
    }
    let prepared = page::prepare_structured_publication(
        &store,
        &key,
        &page_id,
        page::StructuredAction {
            kind,
            action,
            body: &body,
            expected_revision: Some(expected),
            display_agent,
            operation_id: None,
        },
        &mut decoder,
        &now,
    );
    let closed = store.close();
    let prepared = prepared?;
    closed?;
    let receipt = crate::publish_structured_owned(
        &layout,
        &key,
        &page_id,
        prepared,
        &mut decoder,
        now,
        lock.as_ref(),
    )?;
    let mut output = tmt_cli_style::stream::stdout(args.get_flag("json"));
    if args.get_flag("json") {
        let mut value = serde_json::to_value(receipt)?;
        if let Some(verified) = identity_verified {
            value["identityVerified"] = json!(verified);
        }
        writeln!(output, "{value}")?;
    } else {
        let terminal = output.terminal();
        let mut rows = vec![("page", receipt.page_id), ("revision", receipt.revision)];
        if identity_verified == Some(false) {
            rows.push((
                "identity",
                "unverified (Core lookup unavailable)".to_owned(),
            ));
        }
        tmt_cli_style::detail::write(
            &mut output,
            terminal,
            if receipt.changed {
                "METADATA UPDATED"
            } else {
                "METADATA UNCHANGED"
            },
            &rows,
        )?;
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn unavailable_lookup_reuses_references_accepts_only_explicit_new_ids_and_offers_both_repairs()
    {
        let id = "50000000-0000-1000-8000-000000000001";
        let stored = vec![json!({"id":id,"name":"known"})];
        for selector in ["known", id] {
            let selected = select_observed(
                selector,
                &stored,
                IdentityLookup::Unavailable,
                "retry",
                "uuid fix",
            )
            .unwrap();
            assert_eq!(selected.agent, stored[0]);
            assert!(selected.unverified);
        }
        let explicit =
            select_observed(id, &[], IdentityLookup::Unavailable, "retry", "uuid fix").unwrap();
        assert_eq!(explicit.agent["id"], id);
        assert!(explicit.unverified);
        let error = select_observed(
            "new",
            &stored,
            IdentityLookup::Unavailable,
            "plain-retry",
            "canonical-uuid-fix",
        )
        .err()
        .unwrap()
        .to_string();
        assert!(error.contains("plain-retry") && error.contains("canonical-uuid-fix"));
        assert!(
            select_observed("known", &stored, IdentityLookup::NotFound, "retry", "fix").is_err()
        );
        let ambiguous = vec![
            json!({"id":id,"name":"reused"}),
            json!({"id":"50000000-0000-1000-8000-000000000002","name":"reused"}),
        ];
        assert!(
            select_observed(
                "reused",
                &ambiguous,
                IdentityLookup::Unavailable,
                "retry",
                "uuid fix"
            )
            .is_err()
        );
    }
}
