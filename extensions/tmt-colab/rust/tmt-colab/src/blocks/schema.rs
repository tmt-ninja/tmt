//! The closed shape of a structured page's `blocks` value: a map from block id to block, each
//! block's type with its own props schema, its place in the tree, and its text. The decoder, both
//! folds and the batch validator accept exactly this; the TypeScript fold mirrors it and runs the
//! same `contracts/vectors/blocks-v1.json`.
use super::{pos, text};
use crate::{
    closed::{
        Invalid, Result, canonical, id, keys, multiline, nonempty, object, plain, require, text,
    },
    limits,
};
use serde_json::{Map, Value, json};
use std::collections::{BTreeMap, BTreeSet};
use tmt_colab_model::values;

/// Validator and schema metadata for one block prop.
pub enum Prop {
    Bool,
    Enum(&'static [&'static str]),
    Int(u64, u64),
    Text(usize),
    Date,
    Id,
    Custom(fn(&Value) -> Result<()>, &'static str),
}

/// One prop of a block type's schema.
pub struct PropSpec {
    pub name: &'static str,
    pub kind: Prop,
    pub required: bool,
    pub default: Option<&'static str>,
}

impl PropSpec {
    const fn opt(name: &'static str, kind: Prop) -> Self {
        Self {
            name,
            kind,
            required: false,
            default: None,
        }
    }
    const fn opt_default(name: &'static str, kind: Prop, default: &'static str) -> Self {
        Self {
            name,
            kind,
            required: false,
            default: Some(default),
        }
    }
    const fn req(name: &'static str, kind: Prop) -> Self {
        Self {
            name,
            kind,
            required: true,
            default: None,
        }
    }
    pub fn to_json(&self) -> Value {
        let mut map = Map::new();
        map.insert("name".into(), json!(self.name));
        match self.kind {
            Prop::Bool => {
                map.insert("type".into(), json!("boolean"));
            }
            Prop::Enum(values) => {
                map.insert("type".into(), json!("enum"));
                map.insert("values".into(), json!(values));
            }
            Prop::Int(min, max) => {
                map.insert("type".into(), json!("integer"));
                map.insert("min".into(), json!(min));
                map.insert("max".into(), json!(max));
            }
            Prop::Text(max) => {
                map.insert("type".into(), json!("string"));
                map.insert("maxBytes".into(), json!(max));
            }
            Prop::Date => {
                map.insert("type".into(), json!("date"));
                map.insert("format".into(), json!("YYYY-MM-DD"));
            }
            Prop::Id => {
                map.insert("type".into(), json!("uuid"));
            }
            Prop::Custom(_, shape) => {
                map.insert("type".into(), json!("custom"));
                map.insert("shape".into(), json!(shape));
            }
        }
        if self.required {
            map.insert("required".into(), json!(true));
        }
        if let Some(default) = self.default {
            map.insert("default".into(), json!(default));
        }
        Value::Object(map)
    }
    pub fn summary(&self) -> String {
        let mut kind = match self.kind {
            Prop::Bool => "bool".to_owned(),
            Prop::Enum(values) => values.join("|"),
            Prop::Int(min, max) => format!("{min}..{max}"),
            Prop::Text(max) => format!("text(<={max}B)"),
            Prop::Date => "YYYY-MM-DD".to_owned(),
            Prop::Id => "uuid".to_owned(),
            Prop::Custom(_, shape) => shape.to_owned(),
        };
        if self.required {
            kind.push_str(", required");
        }
        if let Some(default) = self.default {
            kind.push_str(&format!(", default {default}"));
        }
        format!("{} ({kind})", self.name)
    }
}

/// Minimal insert example for a block type, checked against real admission in tests.
pub struct BlockExample {
    pub props: Option<&'static str>,
    pub text: Option<&'static str>,
}

/// Complete declarative specification of one insertable block type: the single owner read by
/// admission, `tmt colab block --help`, and `tmt colab block types [--json]`.
pub struct BlockTypeSpec {
    pub name: &'static str,
    pub purpose: &'static str,
    pub has_text: bool,
    pub rich: bool,
    pub props: &'static [PropSpec],
    pub example: BlockExample,
}

impl BlockTypeSpec {
    pub fn example_command(&self) -> String {
        let mut cmd = format!("tmt colab block insert PAGE --type {}", self.name);
        if let Some(props) = self.example.props {
            cmd.push_str(&format!(" --props '{props}'"));
        }
        if let Some(text) = self.example.text {
            if text.contains('\n') {
                let escaped = text.replace('\n', "\\n");
                cmd.push_str(&format!(" --text $'{escaped}'"));
            } else {
                cmd.push_str(&format!(" --text '{text}'"));
            }
        }
        cmd.push_str(" --json");
        cmd
    }
    pub fn to_json(&self) -> Value {
        let mut example = Map::new();
        if let Some(props) = self.example.props {
            example.insert(
                "props".into(),
                serde_json::from_str(props).expect("valid example props JSON"),
            );
        }
        if let Some(text) = self.example.text {
            example.insert("text".into(), json!(text));
        }
        example.insert("command".into(), json!(self.example_command()));
        json!({
            "type": self.name,
            "purpose": self.purpose,
            "hasText": self.has_text,
            "richText": self.rich,
            "retypeable": RETYPE.contains(&self.name),
            "props": self.props.iter().map(PropSpec::to_json).collect::<Vec<_>>(),
            "example": Value::Object(example),
        })
    }
}

const INDENT: Prop = Prop::Int(0, 2);

/// The single declarative table of all insertable block types. A table's rows are blocks
/// too (type `row`), but only `table add-row` makes one.
pub const BLOCK_TYPES: [BlockTypeSpec; 17] = [
    BlockTypeSpec {
        name: "paragraph",
        purpose: "Body prose paragraph (supports rich text marks).",
        has_text: true,
        rich: true,
        props: &[PropSpec::opt_default(
            "tone",
            Prop::Enum(&["default", "muted"]),
            "default",
        )],
        example: BlockExample {
            props: None,
            text: Some("Key update."),
        },
    },
    BlockTypeSpec {
        name: "quote",
        purpose: "A quoted passage with rich text marks.",
        has_text: true,
        rich: true,
        props: &[],
        example: BlockExample {
            props: None,
            text: Some("A quoted passage."),
        },
    },
    BlockTypeSpec {
        name: "divider",
        purpose: "A horizontal break between parts of the document.",
        has_text: false,
        rich: false,
        props: &[],
        example: BlockExample {
            props: None,
            text: None,
        },
    },
    BlockTypeSpec {
        name: "heading",
        purpose: "Section heading (levels 2-3); starts a progress section.",
        has_text: true,
        rich: true,
        props: &[
            PropSpec::opt_default("level", Prop::Int(2, 3), "2"),
            // `progress` overrides whether the heading's section counts as progress (#6619): absent is
            // automatic and `off` keeps it out of the count. `done`, the retired hand mark (#6997), is
            // still read from older pages but counts for nothing, and no op can write it.
            PropSpec::opt_default("progress", Prop::Enum(&["done", "off"]), "auto"),
            // `topic` marks an H2 as a topic, the page's big ticket (#7243): an H2 only.
            PropSpec::opt_default("topic", Prop::Bool, "false"),
            PropSpec::opt(
                "code",
                Prop::Custom(
                    check_topic_code,
                    "T- plus 4 to 32 uppercase hexadecimal digits",
                ),
            ),
        ],
        example: BlockExample {
            props: Some(r#"{"level":2}"#),
            text: Some("Plan"),
        },
    },
    BlockTypeSpec {
        name: "list",
        purpose: "Bulleted or numbered list item (indent 0-2).",
        has_text: true,
        rich: true,
        props: &[
            PropSpec::opt_default("style", Prop::Enum(&["bullet", "number"]), "bullet"),
            PropSpec::opt_default("indent", INDENT, "0"),
        ],
        example: BlockExample {
            props: Some(r#"{"style":"bullet"}"#),
            text: Some("First item"),
        },
    },
    BlockTypeSpec {
        name: "todo",
        purpose: "Checkable task item with optional assignee, due date, and indent.",
        has_text: true,
        rich: true,
        props: &[
            PropSpec::opt_default("checked", Prop::Bool, "false"),
            PropSpec::opt("assignee", Prop::Text(128)),
            PropSpec::opt("due", Prop::Date),
            // The comment thread whose Ask made this to-do (#6474); the only link to the request.
            PropSpec::opt("thread", Prop::Id),
            PropSpec::opt_default("indent", INDENT, "0"),
        ],
        example: BlockExample {
            props: Some(r#"{"checked":false}"#),
            text: Some("Ship release"),
        },
    },
    BlockTypeSpec {
        name: "table",
        purpose: "Structured table; add rows with `block table PAGE TABLE add-row`.",
        has_text: false,
        rich: false,
        props: &[
            PropSpec::opt("label", Prop::Text(256)),
            PropSpec::opt(
                "columns",
                Prop::Custom(columns, "array[{id, name, width?, hideNarrow?}]"),
            ),
            PropSpec::opt_default("header", Prop::Bool, "true"),
            PropSpec::opt_default("density", Prop::Enum(&["roomy", "compact"]), "roomy"),
        ],
        example: BlockExample {
            props: Some(
                r#"{"columns":[{"id":"item","name":"Item"},{"id":"owner","name":"Owner"}]}"#,
            ),
            text: None,
        },
    },
    BlockTypeSpec {
        name: "card",
        purpose: "Grouped container or collapsible section holding child blocks (no nested cards).",
        has_text: false,
        rich: false,
        props: &[
            PropSpec::opt_default("variant", Prop::Enum(&["card", "section"]), "card"),
            PropSpec::opt("title", Prop::Text(256)),
            PropSpec::opt("meta", Prop::Text(128)),
            PropSpec::opt_default("collapsible", Prop::Bool, "false"),
            PropSpec::opt_default("collapsed", Prop::Bool, "false"),
        ],
        example: BlockExample {
            props: Some(r#"{"title":"Details","collapsible":true}"#),
            text: None,
        },
    },
    BlockTypeSpec {
        name: "question",
        purpose: "Interactive question awaiting a reader's single, multiple, or short answer.",
        has_text: true,
        rich: false,
        props: &[
            PropSpec::opt_default(
                "kind",
                Prop::Enum(&["single", "multiple", "short"]),
                "single",
            ),
            // Required of a new question by the batch validator (`ops.rs`), not by this shape:
            // questions made before the prop keep decoding.
            PropSpec::req(
                "description",
                Prop::Custom(description, "text, line feeds allowed (<=2000B)"),
            ),
            PropSpec::opt("agent", Prop::Text(128)),
            PropSpec::opt("choices", Prop::Custom(choices, "array[string] (<=20)")),
            PropSpec::opt_default("other", Prop::Bool, "false"),
            PropSpec::opt("otherMax", Prop::Int(1, 2000)),
            PropSpec::opt_default(
                "state",
                Prop::Enum(&["waiting", "answered", "dismissed"]),
                "waiting",
            ),
            PropSpec::opt("answer", Prop::Text(2000)),
            // The serve writes these two, only through `reask` (#7452): the round asked now and
            // the rounds asked before it, oldest first, each as it was asked.
            PropSpec::opt("round", Prop::Int(2, limits::QUESTION_ROUNDS)),
            PropSpec::opt(
                "rounds",
                Prop::Custom(
                    rounds,
                    "array[{round,title,kind,choices?,other?,description?}] (<=9)",
                ),
            ),
        ],
        example: BlockExample {
            props: Some(
                r#"{"kind":"single","choices":["Ship now","Wait"],"description":"The release notes are ready and CI is green. Waiting moves the release to Monday."}"#,
            ),
            text: Some("Ready to ship?"),
        },
    },
    BlockTypeSpec {
        name: "callout",
        purpose: "Highlighted status or notice box with optional label and heading.",
        has_text: true,
        rich: true,
        props: &[
            PropSpec::opt(
                "tone",
                Prop::Enum(&["working", "waiting", "review", "blocked"]),
            ),
            PropSpec::opt("label", Prop::Text(64)),
            PropSpec::opt("heading", Prop::Text(256)),
        ],
        example: BlockExample {
            props: Some(r#"{"tone":"waiting","heading":"Blocked"}"#),
            text: Some("Waiting on review."),
        },
    },
    BlockTypeSpec {
        name: "code",
        purpose: "Monospace code block with optional language and filename.",
        has_text: true,
        rich: false,
        props: &[
            PropSpec::opt("language", Prop::Text(32)),
            PropSpec::opt("filename", Prop::Text(256)),
        ],
        example: BlockExample {
            props: Some(r#"{"language":"sh"}"#),
            text: Some("tmt colab ls --json"),
        },
    },
    BlockTypeSpec {
        name: "image",
        purpose: "Image gallery or file attachment list (https:// or colab-attachment:).",
        has_text: false,
        rich: false,
        props: &[
            PropSpec::opt(
                "images",
                Prop::Custom(
                    images,
                    "array[{src, alt?, caption?, tag?, filename?, status?}]",
                ),
            ),
            PropSpec::opt(
                "files",
                Prop::Custom(files, "array[{name, size?, type?, href?}]"),
            ),
            PropSpec::opt_default(
                "layout",
                Prop::Enum(&["carousel", "grid", "single"]),
                "single",
            ),
            PropSpec::opt_default("size", Prop::Enum(&["s", "m", "l"]), "m"),
            PropSpec::opt_default("variant", Prop::Enum(&["image", "file"]), "image"),
        ],
        example: BlockExample {
            props: Some(
                r#"{"images":[{"src":"https://example.com/preview.png","alt":"Preview"}]}"#,
            ),
            text: None,
        },
    },
    BlockTypeSpec {
        name: "mockup",
        purpose: "Sandboxed design-system UI mockup rendered from component markup.",
        has_text: false,
        rich: false,
        props: &[
            PropSpec::opt("system", Prop::Text(64)),
            PropSpec::opt("lock", Prop::Text(64)),
            PropSpec::opt_default(
                "preset",
                Prop::Enum(&["auto", "390", "1440", "custom"]),
                "auto",
            ),
            PropSpec::opt("width", Prop::Int(1, 4000)),
            PropSpec::opt("theme", Prop::Enum(&["light", "dark", "both"])),
            // The space a stage reserves until it first draws (gui-smooth); a drawn stage is as
            // tall as its content (#7244).
            PropSpec::opt("height", Prop::Int(0, 100_000)),
            PropSpec::opt("toolbarLabels", Prop::Text(512)),
            // One of `markup` or `screens` (#7449).
            PropSpec::opt(
                "markup",
                Prop::Custom(markup, "string (<=64KiB markup); this or screens"),
            ),
            PropSpec::opt(
                "screens",
                Prop::Custom(
                    screens,
                    "1-8 {markup, label?, preset?, width?, theme?}; this or markup",
                ),
            ),
            PropSpec::opt_default(
                "layout",
                Prop::Enum(&["carousel", "grid", "single"]),
                "carousel",
            ),
        ],
        example: BlockExample {
            props: Some(
                r#"{"system":"tmt-gui","markup":"<tmt-ui-card heading=\"Preview\"></tmt-ui-card>"}"#,
            ),
            text: None,
        },
    },
    BlockTypeSpec {
        name: "work-bundle",
        purpose: "Work item summary card linked to a page and optional GitHub tickets.",
        has_text: false,
        rich: false,
        props: &[
            PropSpec::req("page", Prop::Id),
            PropSpec::opt("number", Prop::Int(1, u32::MAX as u64)),
            PropSpec::opt("work", Prop::Text(2000)),
            PropSpec::opt_default("editable", Prop::Bool, "false"),
            PropSpec::opt("tickets", Prop::Custom(tickets, "array[{label, href}]")),
        ],
        example: BlockExample {
            props: Some(r#"{"page":"10000000-0000-4000-8000-000000000001","number":1}"#),
            text: None,
        },
    },
    BlockTypeSpec {
        name: "page-view",
        purpose: "Embedded filtered/sorted view over pages or rows.",
        has_text: false,
        rich: false,
        props: &[
            PropSpec::opt("label", Prop::Text(128)),
            PropSpec::opt("rows", Prop::Custom(rows, "array[object] (<=200, <=24KiB)")),
            PropSpec::opt(
                "filters",
                Prop::Custom(filters, "array[{field: project|state|owner, value}]"),
            ),
            PropSpec::opt(
                "columns",
                Prop::Custom(column_names, "array[string] (<=32)"),
            ),
            PropSpec::opt_default("sort", Prop::Enum(&["updated", "title"]), "updated"),
            PropSpec::opt("limit", Prop::Int(1, 200)),
            PropSpec::opt_default(
                "groupBy",
                Prop::Enum(&["state", "project", "owner", "none"]),
                "none",
            ),
            PropSpec::opt_default(
                "state",
                Prop::Enum(&["auto", "loading", "empty", "error"]),
                "auto",
            ),
            PropSpec::opt_default(
                "density",
                Prop::Enum(&["compact", "comfortable"]),
                "comfortable",
            ),
            PropSpec::opt("selected", Prop::Text(128)),
            PropSpec::opt_default("selectable", Prop::Bool, "false"),
        ],
        example: BlockExample {
            props: Some(r#"{"label":"Open work","sort":"updated"}"#),
            text: None,
        },
    },
    // A chart is data only (#6746): the page draws it, nothing in it is markup or script.
    BlockTypeSpec {
        name: "chart",
        purpose: "Data chart (bar, stacked-bar, or meter) drawn in the design system.",
        has_text: false,
        rich: false,
        props: &[
            PropSpec::req("kind", Prop::Enum(&["bar", "stacked-bar", "meter"])),
            PropSpec::req(
                "title",
                Prop::Custom(chart_title, "non-empty string (<=128B)"),
            ),
            PropSpec::req(
                "categories",
                Prop::Custom(categories, "array[string] (1..=60)"),
            ),
            PropSpec::req(
                "series",
                Prop::Custom(chart_series, "array[{name, values: (int|null)[]}] (1..=8)"),
            ),
            PropSpec::opt_default("max", Prop::Int(1, 9_007_199_254_740_991), "100"),
            // Values are whole numbers; one is shown divided by 10^decimals (625 at 1 is 62.5).
            PropSpec::opt_default("decimals", Prop::Int(0, 3), "0"),
        ],
        example: BlockExample {
            props: Some(
                r#"{"kind":"bar","title":"Pass rate (%)","categories":["Mon","Tue"],"series":[{"name":"Pass","values":[625,980]}],"decimals":1}"#,
            ),
            text: None,
        },
    },
    // A diagram's text is its Mermaid source (#6746); the page draws only what it admits.
    BlockTypeSpec {
        name: "diagram",
        purpose: "Mermaid diagram (flowchart, sequence, state, gantt, or class) in block text.",
        has_text: true,
        rich: false,
        props: &[PropSpec::opt("title", Prop::Text(128))],
        example: BlockExample {
            props: Some(r#"{"title":"Release"}"#),
            text: Some("flowchart LR\n  A[Build] --> B[Ship]"),
        },
    },
];

const fn type_names<const N: usize>(specs: &[BlockTypeSpec; N]) -> [&'static str; N] {
    let mut out = [""; N];
    let mut i = 0;
    while i < N {
        out[i] = specs[i].name;
        i += 1;
    }
    out
}

/// The block types a page can insert, derived directly from [`BLOCK_TYPES`].
pub const TYPES: [&str; 17] = type_names(&BLOCK_TYPES);
pub const ROW: &str = "row";
/// The parent of a block that sits on the page itself.
pub const ROOT: &str = "root";

/// Look up the declarative schema for one insertable block type.
pub fn type_spec(block_type: &str) -> Option<&'static BlockTypeSpec> {
    BLOCK_TYPES.iter().find(|spec| spec.name == block_type)
}

/// A block of this type has text, and may carry marks only when `rich`.
pub fn has_text(block_type: &str) -> bool {
    type_spec(block_type).is_some_and(|spec| spec.has_text)
}
/// The types a block may change between, keeping its ID, its text and what points at it (#6742).
pub const RETYPE: [&str; 7] = [
    "paragraph",
    "heading",
    "list",
    "todo",
    "quote",
    "callout",
    "code",
];

/// The text types a block turns into a question from, and back to (#7452): the retype types but
/// code, which holds no question.
pub const QUESTION_RETYPE: [&str; 6] = ["paragraph", "heading", "list", "todo", "quote", "callout"];

/// Whether a `retype` may turn a `from` block into a `to` block: between the retype types (#6742),
/// or between a question and a text type (#7452).
#[must_use]
pub fn retypes(from: &str, to: &str) -> bool {
    from != to
        && ((RETYPE.contains(&from) && RETYPE.contains(&to))
            || (to == "question" && QUESTION_RETYPE.contains(&from))
            || (from == "question" && QUESTION_RETYPE.contains(&to)))
}

/// Whether a block of `block_type` may hold the prop `name` with this `value`: a retype keeps a
/// prop the two types share only when its value is one the new type allows (#6742).
pub fn keeps_prop(block_type: &str, name: &str, value: &Value) -> bool {
    schema(block_type)
        .iter()
        .find(|prop| prop.name == name)
        .is_some_and(|prop| check_prop(&prop.kind, value).is_ok())
}

/// A prop value pages may still hold but no op may write (#6997): progress is counted from the
/// page's to-dos alone, so a heading cannot be marked done by hand.
pub fn retired_prop(block_type: &str, name: &str, value: &Value) -> bool {
    block_type == "heading" && name == "progress" && value == "done"
}

pub fn rich(block_type: &str) -> bool {
    type_spec(block_type).is_some_and(|spec| spec.rich)
}

fn schema(block_type: &str) -> &'static [PropSpec] {
    type_spec(block_type).map_or(&[], |spec| spec.props)
}

/// What a type's props may hold in all, as canonical JSON bytes.
fn props_bytes(block_type: &str) -> usize {
    match block_type {
        "mockup" => 72 * 1024,
        "question" => limits::QUESTION_PROPS_BYTES,
        "image" | "page-view" => 32 * 1024,
        _ => limits::BLOCK_PROPS_BYTES,
    }
}

fn int(value: &Value, low: u64, high: u64) -> Result<()> {
    require(value.as_u64().is_some_and(|n| (low..=high).contains(&n)))
}
pub(super) fn date(value: &str) -> bool {
    let b = value.as_bytes();
    b.len() == 10
        && b[4] == b'-'
        && b[7] == b'-'
        && b.iter()
            .enumerate()
            .all(|(i, c)| matches!(i, 4 | 7) || c.is_ascii_digit())
        && matches!(
            &value[5..7],
            "01" | "02" | "03" | "04" | "05" | "06" | "07" | "08" | "09" | "10" | "11" | "12"
        )
        && matches!(value[8..10].parse::<u8>(), Ok(1..=31))
}
fn list(value: &Value, max: usize) -> Result<&Vec<Value>> {
    let items = value.as_array().ok_or(Invalid)?;
    require(items.len() <= max)?;
    Ok(items)
}
fn column_id(value: &Value) -> Result<&str> {
    let value = text(value)?;
    require(
        (1..=32).contains(&value.len())
            && value
                .bytes()
                .all(|b| b.is_ascii_alphanumeric() || b == b'_' || b == b'-'),
    )?;
    Ok(value)
}
fn columns(value: &Value) -> Result<()> {
    let mut seen = std::collections::BTreeSet::new();
    for column in list(value, limits::BLOCK_TABLE_COLUMNS)? {
        keys(column, &["id", "name"], &["width", "hideNarrow"])?;
        require(seen.insert(column_id(&column["id"])?))?;
        nonempty(&column["name"], 128)?;
        if let Some(width) = column.get("width") {
            require(matches!(text(width)?, "auto" | "narrow"))?;
        }
        if let Some(hide) = column.get("hideNarrow") {
            require(hide.is_boolean())?;
        }
    }
    Ok(())
}
fn description(value: &Value) -> Result<()> {
    multiline(value, limits::QUESTION_DESCRIPTION_BYTES).map(drop)
}
/// A question's earlier rounds (#7452): at most nine, numbered 1, 2, … in order, each the title,
/// kind, choices, Other and description it was asked with.
fn rounds(value: &Value) -> Result<()> {
    let rounds = list(value, (limits::QUESTION_ROUNDS - 1) as usize)?;
    require(!rounds.is_empty())?;
    for (index, round) in rounds.iter().enumerate() {
        keys(
            round,
            &["round", "title", "kind"],
            &["choices", "other", "description"],
        )?;
        require(round["round"].as_u64() == Some(index as u64 + 1))?;
        let title = nonempty(&round["title"], limits::BLOCK_TEXT_BYTES)?;
        require(
            !title.trim().is_empty() && title.chars().count() <= limits::QUESTION_TITLE_POINTS,
        )?;
        require(matches!(
            round["kind"].as_str(),
            Some("single" | "multiple" | "short")
        ))?;
        round.get("choices").map(choices).transpose()?;
        if let Some(other) = round.get("other") {
            require(other.is_boolean())?;
        }
        round.get("description").map(description).transpose()?;
    }
    Ok(())
}
fn choices(value: &Value) -> Result<()> {
    list(value, 20)?
        .iter()
        .try_for_each(|c| nonempty(c, 256).map(drop))
}
fn images(value: &Value) -> Result<()> {
    for image in list(value, 100)? {
        keys(
            image,
            &["src"],
            &["alt", "caption", "tag", "filename", "status"],
        )?;
        require(text::image_source(nonempty(&image["src"], 2048)?))?;
        for key in ["alt", "caption", "tag", "filename"] {
            image.get(key).map(|v| plain(v, 1024)).transpose()?;
        }
        if let Some(status) = image.get("status") {
            require(matches!(text(status)?, "loading" | "error"))?;
        }
    }
    Ok(())
}
fn files(value: &Value) -> Result<()> {
    for file in list(value, 100)? {
        keys(file, &["name"], &["size", "type", "href"])?;
        nonempty(&file["name"], 256)?;
        for (key, max) in [("size", 32), ("type", 128)] {
            file.get(key).map(|v| plain(v, max)).transpose()?;
        }
        if let Some(href) = file.get("href") {
            require(text::file_href(plain(href, 2048)?))?;
        }
    }
    Ok(())
}
fn tickets(value: &Value) -> Result<()> {
    for ticket in list(value, 20)? {
        keys(ticket, &["label", "href"], &[])?;
        nonempty(&ticket["label"], 128)?;
        require(plain(&ticket["href"], 2048)?.starts_with("https://github.com/"))?;
    }
    Ok(())
}
fn rows(value: &Value) -> Result<()> {
    list(value, 200)?;
    require(canonical(value)?.len() <= 24 * 1024 && json_shape(value, 0))
}
/// Strings, integers, booleans, arrays and objects of bounded depth: no floats, no null.
fn json_shape(value: &Value, depth: usize) -> bool {
    depth <= 4
        && match value {
            Value::String(s) => s.len() <= 1024 && !s.chars().any(char::is_control),
            Value::Bool(_) => true,
            Value::Number(n) => n.is_u64(),
            Value::Array(items) => items.iter().all(|v| json_shape(v, depth + 1)),
            Value::Object(map) => map
                .iter()
                .all(|(k, v)| k.len() <= 64 && json_shape(v, depth + 1)),
            Value::Null => false,
        }
}
fn filters(value: &Value) -> Result<()> {
    for filter in list(value, 20)? {
        keys(filter, &["field", "value"], &[])?;
        require(matches!(
            text(&filter["field"])?,
            "project" | "state" | "owner"
        ))?;
        plain(&filter["value"], 128)?;
    }
    Ok(())
}
fn column_names(value: &Value) -> Result<()> {
    list(value, 32)?
        .iter()
        .try_for_each(|c| nonempty(c, 64).map(drop))
}
fn chart_title(value: &Value) -> Result<()> {
    nonempty(value, 128).map(drop)
}
fn categories(value: &Value) -> Result<()> {
    let items = list(value, 60)?;
    require(!items.is_empty())?;
    items.iter().try_for_each(|c| nonempty(c, 64).map(drop))
}
/// One to eight series, each a name and one value per category: a whole number from 0 up, or
/// `null` for no value (no bar is drawn, and it never reads as zero).
fn chart_series(value: &Value) -> Result<()> {
    let items = list(value, 8)?;
    require(!items.is_empty())?;
    for series in items {
        keys(series, &["name", "values"], &[])?;
        nonempty(&series["name"], 64)?;
        for value in list(&series["values"], 60)? {
            if !value.is_null() {
                crate::closed::integer(value)?;
            }
        }
    }
    Ok(())
}
/// Every series has one value per category, and a bar chart or a meter draws exactly one series.
fn chart(map: &Map<String, Value>) -> Result<()> {
    for key in ["kind", "title", "categories", "series"] {
        require(map.contains_key(key))?;
    }
    let count = map["categories"].as_array().map_or(0, Vec::len);
    let series = map["series"].as_array().ok_or(Invalid)?;
    require(
        series
            .iter()
            .all(|s| s["values"].as_array().is_some_and(|v| v.len() == count)),
    )?;
    if matches!(map["kind"].as_str(), Some("bar" | "meter")) {
        require(series.len() == 1)?;
    }
    Ok(())
}
fn markup(value: &Value) -> Result<()> {
    multiline(value, 64 * 1024).map(drop)
}
/// A mockup's screens (#7449): one to eight, each its own markup and how it opens.
fn screens(value: &Value) -> Result<()> {
    let screens = list(value, 8)?;
    require(!screens.is_empty())?;
    for screen in screens {
        keys(screen, &["markup"], &["label", "preset", "width", "theme"])?;
        markup(&screen["markup"])?;
        for (key, kind) in [
            ("label", Prop::Text(64)),
            ("preset", Prop::Enum(&["auto", "390", "1440", "custom"])),
            ("width", Prop::Int(1, 4000)),
            ("theme", Prop::Enum(&["light", "dark", "both"])),
        ] {
            screen.get(key).map(|v| check_prop(&kind, v)).transpose()?;
        }
    }
    Ok(())
}

/// One prop's value against its kind.
fn check_prop(kind: &Prop, value: &Value) -> Result<()> {
    match kind {
        Prop::Bool => require(value.is_boolean()),
        Prop::Enum(allowed) => require(allowed.contains(&text(value)?)),
        Prop::Int(low, high) => int(value, *low, *high),
        Prop::Text(max) => plain(value, *max).map(drop),
        Prop::Date => require(date(text(value)?)),
        Prop::Id => id(value).map(drop),
        Prop::Custom(check, _) => check(value),
    }
}

/// The props of one block: only keys of its type's schema, each valid, within the type's size.
pub fn validate_props(block_type: &str, props: &Value) -> Result<()> {
    let map = object(props)?;
    require(canonical(props)?.len() <= props_bytes(block_type))?;
    for (key, value) in map {
        let prop = schema(block_type)
            .iter()
            .find(|prop| prop.name == key)
            .ok_or(Invalid)?;
        check_prop(&prop.kind, value)?;
    }
    // A mockup draws its markup or its screens, one of the two; a work card nothing without its
    // page, and a chart nothing without its kind, title and data.
    match block_type {
        "mockup" => require(map.contains_key("markup") != map.contains_key("screens")),
        // A topic is an H2 (#7243).
        "heading" if map.get("topic") == Some(&Value::Bool(true)) => {
            require(map.get("level").is_none_or(|level| level == 2))
        }
        "work-bundle" => require(map.contains_key("page")),
        "chart" => chart(map),
        // Round N has the N - 1 rounds before it, and the first round has none (#7452).
        "question" => require(
            map.get("round").and_then(Value::as_u64).unwrap_or(1)
                == map
                    .get("rounds")
                    .and_then(Value::as_array)
                    .map_or(0, Vec::len) as u64
                    + 1,
        ),
        _ => Ok(()),
    }
}

/// A block of a valid document, read from its projection.
pub struct Block<'a> {
    pub id: &'a str,
    pub value: &'a Value,
}
impl Block<'_> {
    pub fn block_type(&self) -> &str {
        self.value["type"].as_str().unwrap_or_default()
    }
    pub fn parent(&self) -> &str {
        self.value["parent"].as_str().unwrap_or_default()
    }
    pub fn pos(&self) -> &str {
        self.value["pos"].as_str().unwrap_or_default()
    }
    pub fn deleted(&self) -> Option<u64> {
        self.value.get("deleted").and_then(Value::as_u64)
    }
}

fn validate_block(key: &str, block: &Value, all: &Map<String, Value>) -> Result<()> {
    keys(
        block,
        &["type", "parent", "pos", "props"],
        &["text", "cells", "deleted"],
    )?;
    let block_type = text(&block["type"])?;
    let parent = text(&block["parent"])?;
    require(parent != key && pos::valid(text(&block["pos"])?))?;
    if let Some(deleted) = block.get("deleted") {
        values::time(crate::closed::integer(deleted)?).map_err(|_| Invalid)?;
        require(deleted.is_u64())?;
    }
    let parent_type = all
        .get(parent)
        .and_then(|p| p["type"].as_str())
        .unwrap_or_default();
    if block_type == ROW {
        require(
            block["props"].as_object().is_some_and(Map::is_empty) && block.get("text").is_none(),
        )?;
        require(parent_type == "table")?;
        let cells = object(block.get("cells").ok_or(Invalid)?)?;
        require(cells.len() <= limits::BLOCK_ROW_CELLS)?;
        for (column, cell) in cells {
            column_id(&Value::String(column.clone()))?;
            text::validate_value(cell, true, limits::BLOCK_CELL_BYTES)?;
        }
        return Ok(());
    }
    require(TYPES.contains(&block_type) && block.get("cells").is_none())?;
    require(parent == ROOT || (parent_type == "card" && block_type != "card"))?;
    validate_props(block_type, &block["props"])?;
    match (has_text(block_type), block.get("text")) {
        (true, Some(value)) => {
            text::validate_value(value, rich(block_type), limits::BLOCK_TEXT_BYTES)?;
        }
        (false, None) => {}
        _ => return Err(Invalid),
    }
    Ok(())
}

fn check_topic_code(value: &Value) -> Result<()> {
    let digits = text(value)?.strip_prefix("T-").ok_or(Invalid)?;
    require(
        (4..=32).contains(&digits.len())
            && digits
                .bytes()
                .all(|b| b.is_ascii_digit() || (b'A'..=b'F').contains(&b)),
    )
}

fn topic_digits(id: &str) -> String {
    id.replace('-', "").to_ascii_uppercase()
}

pub fn is_topic(block: &Value) -> bool {
    block["type"] == "heading"
        && block["props"]["topic"] == true
        && block["props"]["level"] != 3
        && block.get("deleted").is_none()
}

/// Assigned codes stay on their headings, including when the topic mark is cleared. Legacy
/// topics take their shortest free prefix in ID order before a new owner edit assigns codes.
pub fn topic_codes(blocks: &Map<String, Value>) -> BTreeMap<String, String> {
    let mut codes: BTreeMap<String, String> = blocks
        .iter()
        .filter_map(|(id, block)| Some((id.clone(), block["props"]["code"].as_str()?.to_owned())))
        .collect();
    let mut used: BTreeSet<String> = codes.values().cloned().collect();
    let missing: BTreeSet<&String> = blocks
        .iter()
        .filter(|(id, block)| is_topic(block) && !codes.contains_key(*id))
        .map(|(id, _)| id)
        .collect();
    for id in missing {
        let digits = topic_digits(id);
        for len in 4..=digits.len() {
            let code = format!("T-{}", &digits[..len]);
            if used.insert(code.clone()) {
                codes.insert(id.clone(), code);
                break;
            }
        }
    }
    codes
}

/// The whole `blocks` value: at most [`limits::BLOCKS`] entries (tombstones included), every one
/// valid, no table holding too many rows, and the whole within the document size.
pub fn validate(blocks: &Value) -> Result<()> {
    let all = object(blocks)?;
    require(all.len() <= limits::BLOCKS)?;
    let mut rows: BTreeMap<&str, usize> = BTreeMap::new();
    let mut codes = BTreeSet::new();
    for (key, block) in all {
        values::generated_id(key).map_err(|_| Invalid)?;
        validate_block(key, block, all)?;
        if let Some(code) = block["props"]["code"].as_str() {
            require(topic_digits(key).starts_with(&code[2..]) && codes.insert(code))?;
        }
        if block["type"] == ROW {
            let count = rows
                .entry(block["parent"].as_str().unwrap_or_default())
                .or_default();
            *count += 1;
            require(*count <= limits::BLOCK_TABLE_ROWS)?;
        }
    }
    require(canonical(blocks)?.len() <= limits::BLOCK_DOCUMENT_BYTES)
}

pub fn empty() -> Value {
    Value::Object(Map::new())
}

#[cfg(test)]
mod tests {
    use super::*;

    /// The shared vectors the TypeScript validator runs too: `blocks-reference.py` regenerates them.
    fn vectors() -> Value {
        serde_json::from_str(include_str!("../../../../contracts/vectors/blocks-v1.json")).unwrap()
    }

    #[test]
    fn valid_vectors_are_accepted() {
        for case in vectors()["valid"].as_array().unwrap() {
            assert!(validate(&case["blocks"]).is_ok(), "{}", case["name"]);
        }
    }

    #[test]
    fn invalid_vectors_are_refused() {
        let vectors = vectors();
        let invalid = vectors["invalid"].as_array().unwrap();
        assert!(invalid.len() > 50);
        for case in invalid {
            assert!(validate(&case["blocks"]).is_err(), "{}", case["name"]);
        }
    }

    #[test]
    fn every_admitted_type_is_in_catalog_and_every_example_passes_admission() {
        let mut seen = std::collections::BTreeSet::new();
        assert_eq!(BLOCK_TYPES.len(), TYPES.len());
        for (index, spec) in BLOCK_TYPES.iter().enumerate() {
            assert_eq!(TYPES[index], spec.name);
            assert!(seen.insert(spec.name), "duplicate type {}", spec.name);
            assert!(!spec.purpose.is_empty(), "empty purpose for {}", spec.name);
            let mut op = json!({
                "op": "insert",
                "id": format!("20000000-0000-4000-8000-{:012x}", index + 1),
                "type": spec.name,
            });
            if let Some(props) = spec.example.props {
                let parsed: Value = serde_json::from_str(props)
                    .unwrap_or_else(|err| panic!("{} example props JSON: {err}", spec.name));
                op["props"] = parsed;
            }
            if let Some(text) = spec.example.text {
                op["text"] = json!(text);
            }
            let applied = crate::blocks::ops::apply(
                &empty(),
                &json!({ "ops": [op] }),
                &json!({ "timeMs": 1_700_000_000_000u64 }),
            )
            .unwrap_or_else(|err| panic!("{} example rejected by admission: {err:?}", spec.name));
            validate(&applied.next).unwrap_or_else(|err| {
                panic!("{} example failed schema validate: {err:?}", spec.name)
            });
            let entry = spec.to_json();
            assert_eq!(entry["type"], spec.name);
            assert_eq!(entry["hasText"], spec.has_text);
            assert!(
                entry["example"]["command"]
                    .as_str()
                    .is_some_and(|cmd| cmd.contains(&format!("--type {}", spec.name)))
            );
        }
    }
}
