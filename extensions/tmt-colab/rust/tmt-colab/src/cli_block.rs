//! `tmt colab block ...`: read and change the blocks of a structured page. Every change is one
//! batch of ops through the same entry point the browser's save uses (`page::blocks`): one
//! validator, one receipt, one history entry. Ops are granular and merge with concurrent edits;
//! none carries a revision lock. The only operation that needs a base is a whole-text replacement,
//! which carries the text `block get` returned and is merged with whatever the page holds now.
use crate::cli_management::{fail, fresh_id, resolve_page};
use clap::{Arg, ArgAction, ArgMatches, Command};
use serde_json::{Map, Value, json};
use std::{
    io::{Read, Write},
    path::Path,
    sync::OnceLock,
    time::{SystemTime, UNIX_EPOCH},
};
use tmt_cli_style::Example;
use tmt_colab::{
    Result,
    blocks::schema::{BLOCK_TYPES, TYPES},
    decoder::Decoder,
    keyring::{Keyring, Layout},
    limits,
    page::{self, Fault},
    store::Store,
};

const MARKS: [&str; 6] = ["bold", "italic", "code", "link", "agent", "block"];
const TABLE_ACTIONS: [&str; 7] = [
    "add-row",
    "remove-row",
    "set-cell",
    "add-column",
    "rename-column",
    "move-column",
    "remove-column",
];

macro_rules! example {
    ($command:literal) => {
        &[Example {
            command: $command,
            note: "Run this command",
        }]
    };
}
fn spec(
    name: &'static str,
    summary: &'static str,
    details: &'static str,
    examples: &'static [Example],
) -> Command {
    crate::cli_work::spec(name, summary, details, examples)
}
fn id_arg() -> Arg {
    Arg::new("id")
        .index(2)
        .required(true)
        .value_name("BLOCK")
        .help("A block's UUID (see ls)")
}
fn flag(name: &'static str, help: &'static str) -> Arg {
    Arg::new(name)
        .long(name)
        .action(ArgAction::SetTrue)
        .help(help)
}
fn option(name: &'static str, value: &'static str, help: &'static str) -> Arg {
    Arg::new(name).long(name).value_name(value).help(help)
}
fn placement(command: Command) -> Command {
    command
        .arg(option(
            "parent",
            "BLOCK|root",
            "The card it sits in, or root for the page itself",
        ))
        .arg(option(
            "after",
            "BLOCK",
            "Place it right after this sibling; without --after or --first it goes last",
        ))
        .arg(flag("first", "Place it first").conflicts_with("after"))
}
fn page() -> Arg {
    crate::cli_grammar::page()
}

fn block_details() -> &'static str {
    static DETAILS: OnceLock<&'static str> = OnceLock::new();
    DETAILS.get_or_init(|| {
        let types = TYPES.join(", ");
        Box::leak(
            format!(
                "A structured page (tmt colab page create --structured) is made of blocks, not HTML. Every command is a granular edit that merges with what others change at the same time, so none needs a revision; a batch refused because the page moved before its commit is prepared again, up to 3 more times. A whole-text replacement carries the text block get returned (--base-file) and keeps what others typed meanwhile; when your change overlaps theirs, theirs stays and the receipt lists your hunk under droppedHunks: run block get again and reapply it. Types: {types}. Run tmt colab block types for props and insert examples, and read tmt colab skill blocks first."
            )
            .into_boxed_str(),
        )
    })
}

pub fn command() -> Command {
    spec(
        "block",
        "Read and change the blocks of a structured page",
        block_details(),
        example!("tmt colab block types"),
    )
    .subcommand_required(true)
    .subcommand(spec(
        "types",
        "List every admitted block type, its props, and a minimal insert example",
        "Read only, generated directly from the Rust block admission schema. Pass --json for machine-readable prop types, ranges, defaults and examples.",
        example!("tmt colab block types --json"),
    ))
    .subcommand(
        spec(
            "ls",
            "List the page's blocks as a tree",
            "Read only. Each block with its type, parent, props and text. Deleted blocks are listed with --all.",
            example!("tmt colab block ls 10000000-0000-4000-8000-000000000001 --json"),
        )
        .alias("list")
        .arg(page())
        .arg(flag("all", "Include deleted blocks")),
    )
    .subcommand(
        spec(
            "get",
            "Read one block, with the base for a text replacement",
            "Prints the block and, as base, its text now. Send it back with block text --base-file when you replace the whole text.",
            example!("tmt colab block get 10000000-0000-4000-8000-000000000001 20000000-0000-4000-8000-000000000002 --json"),
        )
        .arg(page())
        .arg(id_arg())
        .arg(option("cell", "COLUMN", "Read this cell of a table row instead"))
        .arg(option("write-text", "FILE", "Also write the block's text to this file")),
    )
    .subcommand(
        spec(
            "link",
            "Print a stable reference to a live block for a reply",
            "Prints a host-independent Colab block citation for a Chat or annotation reply on the same page.",
            example!("tmt colab block link 10000000-0000-4000-8000-000000000001 20000000-0000-4000-8000-000000000002"),
        )
        .arg(page())
        .arg(id_arg()),
    )
    .subcommand(
        placement(spec(
            "insert",
            "Add a block",
            "Returns the new block's ID. A text block can change type later with block retype; other types cannot. A table's rows come from block table add-row. A chart's props are its data: each value is a whole number from 0 or null (no value), shown divided by 10 to the power of decimals (0 to 3), so 62.5 is stored as 625 with decimals 1. A diagram's text is its Mermaid source; the page draws flowcharts, sequence, state, Gantt and class diagrams.",
            &[
                Example {
                    command: "tmt colab block insert 10000000-0000-4000-8000-000000000001 --type paragraph --text 'Hello' --json",
                    note: "Run this command",
                },
                Example {
                    command: r#"tmt colab block insert 10000000-0000-4000-8000-000000000001 --type chart --props '{"kind":"bar","title":"Pass rate (%)","categories":["Mon","Tue"],"series":[{"name":"Pass","values":[625,980]}],"decimals":1}' --json"#,
                    note: "A bar chart of 62.5 and 98.0",
                },
                Example {
                    command: r#"tmt colab block insert 10000000-0000-4000-8000-000000000001 --type diagram --props '{"title":"Release"}' --text $'flowchart LR\n  A[Build] --> B{Green?}\n  B -->|yes| C[Ship]' --json"#,
                    note: "A flowchart; sequenceDiagram, stateDiagram-v2, gantt and classDiagram draw too",
                },
            ],
        ))
        .arg(page())
        .arg(Arg::new("type").long("type").required(true).value_name("TYPE").value_parser(TYPES))
        .arg(option("id", "UUID", "The new block's ID (generated when omitted)"))
        .arg(option("props", "JSON", "Props as a JSON object, checked against the type"))
        .arg(option("text", "TEXT", "The text of a block that has text"))
        .arg(option("text-file", "FILE|-", "Read the text from a file or stdin").conflicts_with("text")),
    )
    .subcommand(
        spec(
            "props",
            "Change a block's props",
            "Only the listed keys change, each checked against the type's schema. A value is read as JSON when it parses (true, 3, [\"a\"]) and as text otherwise.",
            example!("tmt colab block props 10000000-0000-4000-8000-000000000001 20000000-0000-4000-8000-000000000002 --set checked=true"),
        )
        .arg(page())
        .arg(id_arg())
        .arg(Arg::new("set").long("set").value_name("KEY=VALUE").action(ArgAction::Append))
        .arg(Arg::new("unset").long("unset").value_name("KEY").action(ArgAction::Append)),
    )
    .subcommand(
        spec(
            "retype",
            "Turn a text block into another text type",
            "In place: the block keeps its ID, its text and everything that points at it (discussion threads, block mentions, to-do numbers). Only between paragraph, heading, list, todo, callout and code. Props both types have stay (a list's and a to-do's indent); --level sets a heading's. Into code, the marks go.",
            example!("tmt colab block retype 10000000-0000-4000-8000-000000000001 20000000-0000-4000-8000-000000000002 --type heading --level 3"),
        )
        .arg(page())
        .arg(id_arg())
        .arg(
            Arg::new("type")
                .long("type")
                .required(true)
                .value_name("TYPE")
                .value_parser(["paragraph", "heading", "list", "todo", "callout", "code"]),
        )
        .arg(option("level", "2|3", "A heading's level").value_parser(["2", "3"])),
    )
    .subcommand(
        spec(
            "text",
            "Change a block's text",
            "Replace one quoted piece (--find/--replace, which must occur once), replace the whole text (--file with --base-file: the text block get returned), or set an inline mark on a range (--mark).",
            example!("tmt colab block text 10000000-0000-4000-8000-000000000001 20000000-0000-4000-8000-000000000002 --find 'old' --replace 'new'"),
        )
        .arg(page())
        .arg(id_arg())
        .arg(option("cell", "COLUMN", "Edit this cell of a table row"))
        .arg(option("find", "TEXT", "The text to replace; it must occur exactly once").requires("replace"))
        .arg(option("replace", "TEXT", "What replaces it").requires("find"))
        .arg(option("file", "FILE|-", "The new whole text").requires("base-file"))
        .arg(option("base-file", "FILE", "The text block get returned, which the new text is merged from"))
        .arg(option("mark", "MARK", "Set an inline mark on a range").value_parser(MARKS).requires_all(["from", "to"]))
        .arg(option("from", "N", "Range start, in characters").value_parser(clap::value_parser!(u64)))
        .arg(option("to", "N", "Range end, in characters").value_parser(clap::value_parser!(u64)))
        .arg(option("value", "VALUE", "The mark's value: a link's URL, an agent's name, or a block's ID (PAGE/ID for a block on another page)"))
        .arg(flag("clear", "Remove the mark instead"))
        .group(
            clap::ArgGroup::new("change")
                .args(["find", "file", "mark"])
                .required(true)
                .multiple(false),
        ),
    )
    .subcommand(
        placement(spec(
            "move",
            "Move a block, with what is under it",
            "Within the page or into a card (a card holds no card). The last move wins when two people move one block.",
            example!("tmt colab block move 10000000-0000-4000-8000-000000000001 20000000-0000-4000-8000-000000000002 --first"),
        ))
        .arg(page())
        .arg(id_arg()),
    )
    .subcommand(
        spec(
            "delete",
            "Delete a block",
            "A deleted block keeps its history and its comments and can be restored until compaction removes it (after 7 days, sooner on a nearly full page).",
            example!("tmt colab block delete 10000000-0000-4000-8000-000000000001 20000000-0000-4000-8000-000000000002"),
        )
        .arg(page())
        .arg(id_arg()),
    )
    .subcommand(
        spec(
            "restore",
            "Bring a deleted block back",
            "Refused as not found once compaction has removed the block.",
            example!("tmt colab block restore 10000000-0000-4000-8000-000000000001 20000000-0000-4000-8000-000000000002"),
        )
        .arg(page())
        .arg(id_arg()),
    )
    .subcommand(
        spec(
            "detach",
            "Release an attachment the page no longer shows",
            "Removes the attachment from the page's list (refused while a live image or file block still names it: delete or change the block first). Detaching frees the descriptor's place in the page's list; the file itself is swept 30 days after no block on the page references it, whether or not it is detached. Add one with tmt colab attachment attach, then name it in an image block's src as colab-attachment:<ID>.",
            example!("tmt colab block detach 10000000-0000-4000-8000-000000000001 20000000-0000-4000-8000-000000000002"),
        )
        .arg(page())
        .arg(
            Arg::new("attachment")
                .index(2)
                .required(true)
                .value_name("ATTACHMENT")
                .help("The attachment's full ID, as the page lists it"),
        ),
    )
    .subcommand(
        placement(spec(
            "table",
            "Change a table's rows, cells and columns",
            "ACTION is add-row, remove-row, set-cell, add-column, rename-column, move-column or remove-column. Rows keep their IDs; a cell is plain text with inline marks.",
            example!("tmt colab block table 10000000-0000-4000-8000-000000000001 20000000-0000-4000-8000-000000000002 add-row --cell a=Alpha"),
        ))
        .arg(page())
        .arg(id_arg())
        .arg(Arg::new("action").index(3).required(true).value_name("ACTION").value_parser(TABLE_ACTIONS))
        .arg(option("row", "UUID", "The row (generated for add-row when omitted)"))
        .arg(option("column", "ID", "The column"))
        .arg(option("name", "NAME", "A column's name"))
        .arg(option("width", "auto|narrow", "A column's width").value_parser(["auto", "narrow"]))
        .arg(flag("hide-narrow", "Hide the column on a narrow screen"))
        .arg(Arg::new("cell").long("cell").value_name("COLUMN=TEXT").action(ArgAction::Append))
        .arg(option("text", "TEXT", "A cell's new text (set-cell)"))
        .arg(option("base-file", "FILE", "The cell's text as read, to merge a set-cell from")),
    )
    .subcommand(
        spec(
            "batch",
            "Make many changes at once",
            "All of them or none. FILE holds a JSON array of ops, or {\"ops\": [...]}; see tmt colab skill blocks for each op's shape.",
            example!("tmt colab block batch 10000000-0000-4000-8000-000000000001 --file ops.json --json"),
        )
        .arg(page())
        .arg(option("file", "FILE|-", "The ops").required(true)),
    )
}

fn now() -> Result<u64> {
    Ok(SystemTime::now()
        .duration_since(UNIX_EPOCH)?
        .as_millis()
        .try_into()?)
}
fn text_of<'a>(args: &'a ArgMatches, name: &str) -> Option<&'a str> {
    args.get_one::<String>(name).map(String::as_str)
}
/// A file's text, or stdin for `-`.
fn read_input(path: &str) -> Result<String> {
    let mut text = String::new();
    if path == "-" {
        std::io::stdin().read_to_string(&mut text)?;
    } else {
        text = std::fs::read_to_string(path).map_err(|error| {
            fail(
                "COLAB_INPUT_INVALID",
                &format!("Could not read {path}: {error}"),
            )
        })?;
    }
    Ok(text)
}
fn parse_value(text: &str) -> Value {
    serde_json::from_str(text).unwrap_or_else(|_| Value::String(text.into()))
}
fn split_pair<'a>(pair: &'a str, what: &str) -> Result<(&'a str, &'a str)> {
    pair.split_once('=').ok_or_else(|| {
        fail(
            "COLAB_INPUT_INVALID",
            &format!("{what} takes KEY=VALUE, not {pair}."),
        )
    })
}

fn place(args: &ArgMatches, op: &mut Value) {
    if let Some(parent) = text_of(args, "parent") {
        op["parent"] = json!(parent);
    }
    if args.get_flag("first") {
        op["after"] = Value::Null;
    } else if let Some(after) = text_of(args, "after") {
        op["after"] = json!(after);
    }
}

/// `--level` names a heading's level, so it goes only with `--type heading`.
fn require_heading(args: &ArgMatches) -> Result<()> {
    if text_of(args, "type") == Some("heading") {
        Ok(())
    } else {
        Err(fail(
            "COLAB_INPUT_INVALID",
            "--level goes with --type heading.",
        ))
    }
}

fn ops_for(verb: &str, args: &ArgMatches) -> Result<Value> {
    let id = text_of(args, "id").unwrap_or_default();
    Ok(match verb {
        "insert" => {
            let mut op = json!({
                "op": "insert",
                "id": text_of(args, "id").map_or_else(fresh_id, |id| Ok(id.to_owned()))?,
                "type": text_of(args, "type"),
            });
            place(args, &mut op);
            if let Some(props) = text_of(args, "props") {
                op["props"] = serde_json::from_str(props)
                    .map_err(|_| fail("COLAB_INPUT_INVALID", "--props takes a JSON object."))?;
            }
            if let Some(text) = text_of(args, "text") {
                op["text"] = json!(text);
            } else if let Some(path) = text_of(args, "text-file") {
                op["text"] = json!(read_input(path)?);
            }
            json!([op])
        }
        "props" => {
            let mut op = json!({"op": "props", "id": id});
            let mut set = Map::new();
            let mut unset: Vec<&str> = args
                .get_many::<String>("unset")
                .into_iter()
                .flatten()
                .map(String::as_str)
                .collect();
            for pair in args.get_many::<String>("set").into_iter().flatten() {
                let (key, value) = split_pair(pair, "--set")?;
                let parsed = parse_value(value);
                if key == "progress" {
                    if value.is_empty() {
                        unset.push(key);
                        continue;
                    }
                    if parsed.as_str() != Some("off") {
                        return Err(fail(
                            "COLAB_INPUT_INVALID",
                            "Heading progress accepts only off: a section's progress is counted from its to-dos. Use --unset progress or --set progress= to clear it.",
                        ));
                    }
                }
                set.insert(key.into(), parsed);
            }
            if !set.is_empty() {
                op["set"] = Value::Object(set);
            }
            if !unset.is_empty() {
                op["unset"] = json!(unset);
            }
            json!([op])
        }
        "text" => {
            let mut op = json!({"op": "text", "id": id});
            if let Some(cell) = text_of(args, "cell") {
                op["cell"] = json!(cell);
            }
            if let Some(find) = text_of(args, "find") {
                op["replace"] = json!({"find": find, "with": text_of(args, "replace")});
            } else if let Some(file) = text_of(args, "file") {
                op["set"] = json!(read_input(file)?);
                op["base"] = json!(read_input(text_of(args, "base-file").unwrap_or_default())?);
            } else {
                let mark = text_of(args, "mark").unwrap_or_default();
                let flag_mark = matches!(mark, "bold" | "italic" | "code");
                let value = match (flag_mark, args.get_flag("clear")) {
                    (true, clear) => json!(!clear),
                    (false, true) => Value::Null,
                    (false, false) => json!(text_of(args, "value").ok_or_else(|| {
                        fail(
                            "COLAB_INPUT_INVALID",
                            "This mark needs --value (or --clear).",
                        )
                    })?),
                };
                op["format"] = json!({
                    "from": args.get_one::<u64>("from"),
                    "to": args.get_one::<u64>("to"),
                    "mark": mark,
                    "value": value,
                });
            }
            json!([op])
        }
        "move" => {
            let mut op = json!({"op": "move", "id": id});
            place(args, &mut op);
            json!([op])
        }
        "delete" | "restore" => json!([{"op": verb, "id": id}]),
        "retype" => {
            let mut op = json!({"op": "retype", "id": id, "type": text_of(args, "type")});
            if let Some(level) = text_of(args, "level") {
                require_heading(args)?;
                op["level"] = json!(level.parse::<u64>().unwrap_or(2));
            }
            json!([op])
        }
        "table" => json!([table_op(args)?]),
        _ => unreachable!("clap admits only the block verbs"),
    })
}

fn table_op(args: &ArgMatches) -> Result<Value> {
    let action = text_of(args, "action").unwrap_or_default();
    let mut op = json!({"op": "table", "id": text_of(args, "id"), "action": action});
    let need = |name: &str| -> Result<String> {
        text_of(args, name)
            .map(str::to_owned)
            .ok_or_else(|| fail("COLAB_INPUT_INVALID", &format!("{action} needs --{name}.")))
    };
    let after = |op: &mut Value| {
        if args.get_flag("first") {
            op["after"] = Value::Null;
        } else if let Some(after) = text_of(args, "after") {
            op["after"] = json!(after);
        }
    };
    match action {
        "add-row" => {
            op["row"] =
                json!(text_of(args, "row").map_or_else(fresh_id, |row| Ok(row.to_owned()))?);
            after(&mut op);
            let mut cells = Map::new();
            for pair in args.get_many::<String>("cell").into_iter().flatten() {
                let (column, text) = split_pair(pair, "--cell")?;
                cells.insert(column.into(), json!(text));
            }
            if !cells.is_empty() {
                op["cells"] = Value::Object(cells);
            }
        }
        "remove-row" => op["row"] = json!(need("row")?),
        "set-cell" => {
            op["row"] = json!(need("row")?);
            op["column"] = json!(need("column")?);
            op["text"] = json!(need("text")?);
            if let Some(base) = text_of(args, "base-file") {
                op["base"] = json!(read_input(base)?);
            }
        }
        "add-column" => {
            let mut column = json!({"id": need("column")?, "name": need("name")?});
            if let Some(width) = text_of(args, "width") {
                column["width"] = json!(width);
            }
            if args.get_flag("hide-narrow") {
                column["hideNarrow"] = json!(true);
            }
            op["column"] = column;
            after(&mut op);
        }
        "rename-column" => {
            op["column"] = json!(need("column")?);
            op["name"] = json!(need("name")?);
        }
        "move-column" => {
            op["column"] = json!(need("column")?);
            after(&mut op);
        }
        _ => op["column"] = json!(need("column")?),
    }
    Ok(op)
}

/// The tree of a block map: depth and ID in page order, deleted blocks only when asked for.
fn tree(blocks: &Value, all: bool) -> Vec<(usize, String)> {
    let map = blocks.as_object().cloned().unwrap_or_default();
    fn children<'a>(map: &'a Map<String, Value>, parent: &str, all: bool) -> Vec<&'a str> {
        let mut kids: Vec<(&str, &str)> = map
            .iter()
            .filter(|(_, b)| b["parent"] == parent && (all || b.get("deleted").is_none()))
            .map(|(id, b)| (b["pos"].as_str().unwrap_or_default(), id.as_str()))
            .collect();
        kids.sort_unstable();
        kids.into_iter().map(|(_, id)| id).collect()
    }
    let mut out = Vec::new();
    let mut stack: Vec<(usize, String)> = children(&map, "root", all)
        .into_iter()
        .rev()
        .map(|id| (0, id.to_owned()))
        .collect();
    while let Some((depth, id)) = stack.pop() {
        stack.extend(
            children(&map, &id, all)
                .into_iter()
                .rev()
                .map(|c| (depth + 1, c.to_owned())),
        );
        out.push((depth, id));
    }
    out
}
fn preview(block: &Value) -> String {
    let text = block["text"]["s"]
        .as_str()
        .map(str::to_owned)
        .unwrap_or_else(|| {
            block["cells"]
                .as_object()
                .map(|cells| {
                    cells
                        .values()
                        .filter_map(|c| c["s"].as_str())
                        .collect::<Vec<_>>()
                        .join(" | ")
                })
                .or_else(|| block["props"]["title"].as_str().map(str::to_owned))
                .unwrap_or_default()
        });
    let one: String = text
        .chars()
        .map(|c| if c == '\n' { ' ' } else { c })
        .take(60)
        .collect();
    one
}

struct Opened {
    page_id: String,
    read: page::BlocksPage,
    diagrams: std::collections::BTreeMap<String, Value>,
}
fn read(root: &Path, page_arg: &str) -> Result<Opened> {
    let layout = Layout::existing(root)?.ok_or(Fault::Missing)?;
    let key = Keyring::read(&layout)?;
    let store = Store::read(&layout)?;
    store.require_current_schema()?;
    let page_id = resolve_page(&store, &key, page_arg)?;
    let mut decoder = Decoder::new(std::env::current_exe()?)?;
    let read = page::read_blocks(&store, &key, &page_id, &mut decoder)?;
    let diagrams = page::diagram_draws::statuses(&store, &key, &read)?;
    Ok(Opened {
        page_id,
        read,
        diagrams,
    })
}

fn show_block(id: &str, block: &Value, depth: usize) -> Value {
    let mut value = block.clone();
    value["id"] = json!(id);
    value["depth"] = json!(depth);
    value
}

fn list(root: &Path, args: &ArgMatches) -> Result<()> {
    let opened = read(root, text_of(args, "page").unwrap_or_default())?;
    let all = args.get_flag("all");
    let rows = tree(&opened.read.blocks, all);
    let json_output = args.get_flag("json");
    let mut output = tmt_cli_style::stream::stdout(json_output);
    if json_output {
        let blocks: Vec<Value> = rows
            .iter()
            .map(|(depth, id)| {
                let mut block = show_block(id, &opened.read.blocks[id], *depth);
                if let Some(status) = opened.diagrams.get(id) {
                    block["diagramStatus"] = status.clone();
                }
                block
            })
            .collect();
        let value = json!({"pageId": opened.page_id, "title": opened.read.title,
            "revision": opened.read.revision, "blocks": blocks});
        writeln!(output, "{value}")?;
        return Ok(());
    }
    writeln!(
        output,
        "{}  {}  revision {}",
        opened.page_id, opened.read.title, opened.read.revision
    )?;
    for (depth, id) in rows {
        let block = &opened.read.blocks[&id];
        writeln!(
            output,
            "{}{}  {}{}  {}{}",
            "  ".repeat(depth),
            id,
            block["type"].as_str().unwrap_or_default(),
            if block.get("deleted").is_some() {
                " (deleted)"
            } else {
                ""
            },
            preview(block),
            opened.diagrams.get(&id).map_or_else(String::new, |status| {
                format!("  ({})", page::diagram_draws::status_label(status))
            })
        )?;
    }
    Ok(())
}

/// Block citations and browser jumps use the same admission for a decoded block.
pub(crate) fn linkable_block(blocks: &Value, id: &str) -> bool {
    blocks.get(id).is_some_and(|entry| {
        entry.get("deleted").is_none() && entry["type"] != tmt_colab::blocks::schema::ROW
    })
}

fn link(root: &Path, args: &ArgMatches) -> Result<()> {
    let opened = read(root, text_of(args, "page").unwrap_or_default())?;
    let id = text_of(args, "id").unwrap_or_default();
    if !linkable_block(&opened.read.blocks, id) {
        return Err(Fault::BlockNotFound.into());
    }
    let reference = format!("colab://block/{}/{id}", opened.page_id);
    let json_output = args.get_flag("json");
    let mut output = tmt_cli_style::stream::stdout(json_output);
    if json_output {
        writeln!(
            output,
            "{}",
            json!({"pageId": opened.page_id, "blockId": id, "reference": reference})
        )?;
    } else {
        writeln!(output, "{reference}")?;
    }
    Ok(())
}

fn get(root: &Path, args: &ArgMatches) -> Result<()> {
    let opened = read(root, text_of(args, "page").unwrap_or_default())?;
    let id = text_of(args, "id").unwrap_or_default();
    let block =
        opened.read.blocks.get(id).ok_or_else(|| {
            Box::<dyn std::error::Error + Send + Sync>::from(Fault::BlockNotFound)
        })?;
    let cell = text_of(args, "cell");
    let text = match cell {
        Some(column) => block["cells"][column]["s"].as_str().unwrap_or_default(),
        None => block["text"]["s"].as_str().unwrap_or_default(),
    };
    if let Some(path) = text_of(args, "write-text") {
        std::fs::write(path, text)?;
    }
    let json_output = args.get_flag("json");
    let mut output = tmt_cli_style::stream::stdout(json_output);
    let mut shown = show_block(id, block, 0);
    shown["base"] = json!(text);
    if json_output {
        let value =
            json!({"pageId": opened.page_id, "revision": opened.read.revision, "block": shown});
        writeln!(output, "{value}")?;
        return Ok(());
    }
    let terminal = output.terminal();
    tmt_cli_style::detail::write(
        &mut output,
        terminal,
        "BLOCK",
        &[
            ("page", opened.page_id.clone()),
            ("block", id.to_owned()),
            (
                "type",
                block["type"].as_str().unwrap_or_default().to_owned(),
            ),
            (
                "parent",
                block["parent"].as_str().unwrap_or_default().to_owned(),
            ),
            ("props", block["props"].to_string()),
            ("text", text.to_owned()),
        ],
    )?;
    Ok(())
}

/// Explicit CLI inserts are complete diagram sources. Live browser typing remains editable.
fn check_diagram_inserts(ops: &Value) -> Result<()> {
    let problems = ops
        .as_array()
        .into_iter()
        .flatten()
        .enumerate()
        .filter_map(|(i, op)| {
            if op["op"] != "insert" || op["type"] != "diagram" {
                return None;
            }
            let source = match op.get("text") {
                Some(text) => text.as_str()?,
                None => "",
            };
            let finding = tmt_colab::blocks::diagram::check(source)?;
            let message = tmt_colab::blocks::diagram::message(finding.code, finding.limit)?;
            Some((i + 1, op["id"].as_str(), finding, message))
        })
        .collect::<Vec<_>>();
    if problems.is_empty() {
        return Ok(());
    }
    let message = problems
        .iter()
        .map(|(op, _, finding, message)| {
            format!("Operation {op}, diagram line {}: {message}", finding.line)
        })
        .collect::<Vec<_>>()
        .join("\n");
    let findings: Vec<Value> = problems
        .into_iter()
        .map(|(op, id, finding, message)| {
            json!({ "operation": op, "id": id, "line": finding.line, "code": finding.code,
                "message": message, "limit": finding.limit })
        })
        .collect();
    Err(Box::new(crate::cli_management::ManagementFault {
        code: "COLAB_INPUT_INVALID",
        message,
        correlation: json!({ "findings": findings }),
        source: None,
    }))
}

/// One batch of ops through the shared entry point, as the owner device. The batch carries no
/// revision and its ops address blocks by ID, so a page that moved between the snapshot and the
/// commit (the commit then refuses `COLAB_STALE_BASE`, writing nothing) is no reason to fail: the
/// batch is prepared again from a fresh snapshot, at most `SAVE_EVALUATIONS` more times, as
/// `page patch` does. Only that confirmed refusal is retried; an outcome in doubt and every other
/// refusal end the command (#6220).
pub(crate) fn write_blocks(
    root: &Path,
    page_arg: &str,
    ops: &Value,
    attachments: Option<&tmt_colab_model::attachment::DocumentChange>,
) -> Result<(page::Receipt, Value)> {
    page::blocks::validate(ops, attachments)?;
    check_diagram_inserts(ops)?;
    retry_stale(|| write_blocks_once(root, page_arg, ops, attachments))
}

/// `attempt` again after a confirmed `COLAB_STALE_BASE`, at most `SAVE_EVALUATIONS` more times.
fn retry_stale<T>(mut attempt: impl FnMut() -> Result<T>) -> Result<T> {
    let mut retries = 0;
    loop {
        match attempt() {
            Err(error)
                if retries < limits::SAVE_EVALUATIONS
                    && crate::error_code(error.as_ref()) == Fault::StaleBase.code() =>
            {
                retries += 1;
            }
            done => return done,
        }
    }
}

/// One preparation from a fresh snapshot and its commit.
fn write_blocks_once(
    root: &Path,
    page_arg: &str,
    ops: &Value,
    attachments: Option<&tmt_colab_model::attachment::DocumentChange>,
) -> Result<(page::Receipt, Value)> {
    let layout = Layout::existing(root)?.ok_or(Fault::Missing)?;
    let lock = crate::write_owner(&layout)?;
    let key = Keyring::read(&layout)?;
    let store = Store::read(&layout)?;
    store.require_current_schema()?;
    let page_id = resolve_page(&store, &key, page_arg)?;
    let mut decoder = Decoder::new(std::env::current_exe()?)?;
    let caller = crate::core::caller_snapshot();
    let diagram_writer = caller
        .as_ref()
        .and_then(|caller| caller.agent_id.as_deref());
    let display_agent = caller.as_ref().map(|caller| {
        let mut value = json!({"name": caller.name});
        if let Some(id) = &caller.agent_id {
            value["id"] = json!(id);
        }
        value
    });
    let recovery_revision = if attachments.is_none() {
        Some(page::revision(&store, &key, &page_id)?)
    } else {
        None
    };
    let body = page::blocks::body(ops, attachments);
    let mut action = page::blocks::action(&body, display_agent.clone(), None);
    action.expected_revision = recovery_revision.as_deref();
    let prepared = page::prepare_blocks_publication(
        &store,
        &key,
        &page_id,
        action,
        &mut decoder,
        &now,
        diagram_writer,
    );
    let closed = store.close();
    let (prepared, receipt) = match prepared {
        Err(original)
            if page::compact::compressed_capacity(original.as_ref())
                && recovery_revision.is_some() =>
        {
            closed?;
            let intent = page::compact::RecoveryIntent {
                space: key.space_id.clone(),
                page: page_id,
                revision: recovery_revision.ok_or(Fault::Invalid)?,
                operation_id: page::fresh_id()?,
                edit: page::compact::RecoveryEdit::Blocks {
                    ops: ops.clone(),
                    agent: display_agent,
                    diagram_writer: diagram_writer.map(str::to_owned),
                },
            };
            let saved = crate::recover_content_owned(
                &layout,
                &key,
                &intent,
                &mut decoder,
                now()?,
                lock.as_ref(),
                original,
            )?;
            return Ok((saved.receipt, saved.blocks.ok_or(Fault::Invalid)?));
        }
        settled => settled?,
    };
    closed?;
    let published = crate::publish_structured_owned(
        &layout,
        &key,
        &page_id,
        prepared,
        &mut decoder,
        now,
        lock.as_ref(),
    )?;
    Ok((published, receipt))
}

fn block_types_json() -> Value {
    json!({
        "types": BLOCK_TYPES.iter().map(|spec| spec.to_json()).collect::<Vec<_>>()
    })
}

pub fn run_types(args: &ArgMatches) -> Result<()> {
    let json_output = args.get_flag("json");
    let mut output = tmt_cli_style::stream::stdout(json_output);
    if json_output {
        writeln!(output, "{}", block_types_json())?;
        return Ok(());
    }
    for (index, spec) in BLOCK_TYPES.iter().enumerate() {
        if index > 0 {
            writeln!(output)?;
        }
        let text_mode = match (spec.has_text, spec.rich) {
            (true, true) => "rich text",
            (true, false) => "plain text",
            (false, _) => "no text",
        };
        writeln!(output, "{} ({text_mode}) — {}", spec.name, spec.purpose)?;
        if !spec.props.is_empty() {
            let props = spec
                .props
                .iter()
                .map(|prop| prop.summary())
                .collect::<Vec<_>>()
                .join(", ");
            writeln!(output, "  props: {props}")?;
        }
        writeln!(output, "  example: {}", spec.example_command())?;
    }
    Ok(())
}

pub fn run(root: &Path, args: &ArgMatches) -> Result<()> {
    let (verb, args) = args.subcommand().expect("required block command");
    match verb {
        "types" => return run_types(args),
        "ls" => return list(root, args),
        "get" => return get(root, args),
        "link" => return link(root, args),
        _ => {}
    }
    // A detach is a batch of no ops that removes one descriptor (#6190).
    let detach = (verb == "detach")
        .then(|| -> Result<tmt_colab_model::attachment::DocumentChange> {
            let id = text_of(args, "attachment").unwrap_or_default();
            tmt_colab_model::values::generated_id(id).map_err(|_| {
                fail(
                    "COLAB_INPUT_INVALID",
                    "The attachment must be a full attachment ID, as the page lists it.",
                )
            })?;
            Ok(serde_json::from_value(json!({ "remove": [id] }))?)
        })
        .transpose()?;
    let ops = if detach.is_some() {
        json!([])
    } else if verb == "batch" {
        let parsed: Value =
            serde_json::from_str(&read_input(text_of(args, "file").unwrap_or_default())?)
                .map_err(|_| fail("COLAB_INPUT_INVALID", "The ops file is not JSON."))?;
        match parsed {
            Value::Array(_) => parsed,
            Value::Object(mut object) => object
                .remove("ops")
                .filter(|ops| ops.is_array() && object.is_empty())
                .ok_or_else(|| {
                    fail(
                        "COLAB_INPUT_INVALID",
                        "Use a JSON array of ops, or {\"ops\": [...]}.",
                    )
                })?,
            _ => {
                return Err(fail(
                    "COLAB_INPUT_INVALID",
                    "Use a JSON array of ops, or {\"ops\": [...]}.",
                ));
            }
        }
    } else {
        ops_for(verb, args)?
    };
    let (receipt, blocks) = write_blocks(
        root,
        text_of(args, "page").unwrap_or_default(),
        &ops,
        detach.as_ref(),
    )?;
    let inserted: Vec<&str> = blocks["ops"]
        .as_array()
        .into_iter()
        .flatten()
        .filter(|op| matches!(op["op"].as_str(), Some("insert" | "table.add-row")))
        .filter_map(|op| op["id"].as_str())
        .collect();
    let hints = crate::cli_page_check::block_batch_hints(&ops);
    let json_output = args.get_flag("json");
    let mut output = tmt_cli_style::stream::stdout(json_output);
    if json_output {
        let mut value = serde_json::to_value(&receipt)?;
        value["ops"] = blocks["ops"].clone();
        value["droppedHunks"] = blocks["droppedHunks"].clone();
        value["blockIds"] = json!(inserted);
        if let Some(message) = crate::reopened_question_hint(&receipt) {
            value["questionHint"] = json!(message);
        }
        if blocks.get("attachments").is_some() {
            value["attachments"] = blocks["attachments"].clone();
        }
        if !hints.is_empty() {
            value["hints"] = crate::cli_page_check::hints_json(&hints);
        }
        writeln!(output, "{value}")?;
        return Ok(());
    }
    let terminal = output.terminal();
    let dropped = blocks["droppedHunks"]
        .as_array()
        .cloned()
        .unwrap_or_default();
    let mut rows = vec![
        ("page", receipt.page_id.clone()),
        ("revision", receipt.revision.clone()),
        (
            "ops",
            blocks["ops"]
                .as_array()
                .into_iter()
                .flatten()
                .map(|op| op["op"].as_str().unwrap_or_default())
                .collect::<Vec<_>>()
                .join(" "),
        ),
    ];
    if let Some(message) = crate::reopened_question_hint(&receipt) {
        rows.push(("questions", message));
    }
    if receipt.history_reclaimed_at_ms.is_some() {
        rows.push((
            "history",
            "Old content history was discarded to fit this edit.".into(),
        ));
    }
    if !inserted.is_empty() {
        rows.push(("block", inserted.join(" ")));
    }
    if let Some(removed) = blocks["attachments"]["remove"].as_array() {
        for id in removed.iter().filter_map(Value::as_str) {
            rows.push(("detached", id.to_owned()));
        }
    }
    for hunk in &dropped {
        rows.push((
            "not applied",
            format!(
                "{}: your change to {}..{} overlapped a newer edit, which stays; run block get {} and apply it again",
                hunk["id"].as_str().unwrap_or_default(),
                hunk["from"],
                hunk["to"],
                hunk["id"].as_str().unwrap_or_default()
            ),
        ));
    }
    tmt_cli_style::detail::write(
        &mut output,
        terminal,
        if receipt.changed {
            "BLOCKS UPDATED"
        } else {
            "BLOCKS UNCHANGED"
        },
        &rows,
    )?;
    crate::cli_page_check::print_hints(&hints)?;
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::retry_stale;
    use tmt_colab::{
        Result,
        page::{Fault, OutcomeUnknown},
    };

    #[test]
    fn a_refused_diagram_batch_reports_every_insert_before_opening_the_store() {
        let batch = serde_json::json!([
            {"op": "insert", "type": "diagram", "text": "graph LR\nA --> B"},
            {"op": "insert", "type": "diagram", "text": "pie"},
            {"op": "insert", "type": "diagram", "text": "%% only a comment"}
        ]);
        let root = std::env::temp_dir().join(tmt_colab::page::fresh_id().unwrap());
        let Err(error) = super::write_blocks(&root, "unused", &batch, None) else {
            panic!("refused diagrams must stop the batch");
        };
        let refusal = error
            .downcast_ref::<crate::cli_management::ManagementFault>()
            .unwrap();
        assert_eq!(refusal.code, "COLAB_INPUT_INVALID");
        let findings = refusal.correlation["findings"].as_array().unwrap();
        assert_eq!(findings.len(), 2);
        assert_eq!(findings[0]["operation"], 2);
        assert_eq!(findings[0]["code"], "diagram-kind");
        assert_eq!(findings[1]["operation"], 3);
        assert_eq!(findings[1]["code"], "diagram-empty");
        assert!(!root.exists());
    }

    /// An attempt that refuses as `fault` for its first `refusals` calls and then succeeds.
    fn attempts(fault: impl Fn() -> Fault, refusals: usize) -> (usize, Result<usize>) {
        let mut calls = 0;
        let done = retry_stale(|| {
            calls += 1;
            if calls <= refusals {
                Err(fault().into())
            } else {
                Ok(calls)
            }
        });
        (calls, done)
    }

    #[test]
    fn a_batch_the_page_moved_under_is_prepared_again_and_then_succeeds() {
        // A competing commit between the snapshot and the commit refuses once; the next
        // preparation sees the page as it is now.
        let (calls, done) = attempts(|| Fault::StaleBase, 1);
        assert_eq!(calls, 2);
        assert_eq!(done.unwrap(), 2);
        // The last of the three retries still counts.
        let (calls, done) = attempts(|| Fault::StaleBase, 3);
        assert_eq!(calls, 4);
        assert_eq!(done.unwrap(), 4);
    }

    #[test]
    fn four_stale_refusals_in_a_row_end_with_the_stale_base() {
        let (calls, done) = attempts(|| Fault::StaleBase, usize::MAX);
        assert_eq!(calls, 4, "one attempt and three more");
        let error = done.unwrap_err();
        assert_eq!(crate::error_code(error.as_ref()), Fault::StaleBase.code());
    }

    #[test]
    fn no_other_refusal_is_prepared_again() {
        for fault in [
            Fault::Invalid,
            Fault::Capacity,
            Fault::Denied,
            Fault::Unavailable,
        ] {
            let mut calls = 0;
            let done: Result<()> = retry_stale(|| {
                calls += 1;
                Err(fault.into())
            });
            assert_eq!(calls, 1, "{}", fault.code());
            assert_eq!(crate::error_code(done.unwrap_err().as_ref()), fault.code());
        }
    }

    #[test]
    fn an_outcome_in_doubt_is_never_prepared_again() {
        let mut calls = 0;
        let done: Result<()> = retry_stale(|| {
            calls += 1;
            Err(OutcomeUnknown {
                operation_id: "10000000-0000-4000-8000-000000000001".into(),
            }
            .into())
        });
        assert_eq!(calls, 1);
        assert_eq!(
            crate::error_code(done.unwrap_err().as_ref()),
            "COLAB_OUTCOME_UNKNOWN"
        );
    }

    #[test]
    fn block_help_and_types_command_cover_every_admitted_type() {
        let mut cmd = super::command();
        let help = cmd.render_long_help().to_string();
        let expected_types = format!("Types: {}.", super::TYPES.join(", "));
        assert!(
            help.contains(&expected_types),
            "block --help missing generated Types line:\n{help}"
        );
        let payload = super::block_types_json();
        let listed: Vec<&str> = payload["types"]
            .as_array()
            .expect("types array")
            .iter()
            .map(|entry| entry["type"].as_str().expect("type name"))
            .collect();
        assert_eq!(listed, super::TYPES);
    }
}
