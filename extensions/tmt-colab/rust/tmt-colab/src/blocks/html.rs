//! A page of blocks as HTML, for export: the document's live blocks in order, one deterministic
//! rendering that the TypeScript exporter (`blocks-html.ts`) reproduces byte for byte (both run
//! `contracts/vectors/blocks-html-v1.json`). Deleted blocks and what is under them are left out;
//! siblings come in `(pos, id)` order; adjacent list and to-do items form one nested list.
//! Everything authored is escaped; a mockup's markup is written as stored, because a batch only
//! stores markup that passed the page check. Pure: no Yjs, storage or authority.
use serde_json::{Map, Value};

/// The order marks nest in, outermost first. A colour sits inside a link so the link does not
/// repaint it; a highlight is outermost so its background is one piece.
const MARKS: [&str; 10] = [
    "highlight",
    "link",
    "color",
    "bold",
    "italic",
    "strike",
    "underline",
    "code",
    "agent",
    "block",
];

pub fn escape(value: &str) -> String {
    let mut out = String::with_capacity(value.len());
    for c in value.chars() {
        match c {
            '&' => out.push_str("&amp;"),
            '<' => out.push_str("&lt;"),
            '>' => out.push_str("&gt;"),
            '"' => out.push_str("&quot;"),
            '\'' => out.push_str("&#39;"),
            c => out.push(c),
        }
    }
    out
}

fn str_of<'a>(value: &'a Value, key: &str) -> Option<&'a str> {
    value.get(key).and_then(Value::as_str)
}

/// The text of a `{s, marks}` value with its inline marks as tags; line feeds become `<br>`.
fn rich(value: &Value) -> String {
    let text: Vec<char> = str_of(value, "s").unwrap_or_default().chars().collect();
    let marks: &[Value] = value
        .get("marks")
        .and_then(Value::as_array)
        .map_or(&[], Vec::as_slice);
    let mut cuts: Vec<usize> = vec![0, text.len()];
    for mark in marks {
        for key in ["from", "to"] {
            if let Some(at) = mark[key].as_u64() {
                cuts.push((at as usize).min(text.len()));
            }
        }
    }
    cuts.sort_unstable();
    cuts.dedup();
    let mut out = String::new();
    for window in cuts.windows(2) {
        let (from, to) = (window[0], window[1]);
        let covering = |name: &str| {
            marks.iter().find(|mark| {
                mark["mark"] == name
                    && mark["from"].as_u64().is_some_and(|f| f as usize <= from)
                    && mark["to"].as_u64().is_some_and(|t| t as usize >= to)
            })
        };
        let mut open = String::new();
        let mut close = String::new();
        for name in MARKS {
            let Some(mark) = covering(name) else { continue };
            let value = escape(str_of(mark, "value").unwrap_or_default());
            let (start, end) = match name {
                "link" => (format!("<a href=\"{value}\">"), "</a>"),
                "bold" => ("<strong>".to_owned(), "</strong>"),
                "italic" => ("<em>".to_owned(), "</em>"),
                "code" => ("<code>".to_owned(), "</code>"),
                "strike" => ("<s>".to_owned(), "</s>"),
                "underline" => ("<u>".to_owned(), "</u>"),
                // A palette name, never a colour: a reader with the tokens draws it (#7218).
                "color" => (format!("<span data-color=\"{value}\">"), "</span>"),
                "highlight" => (format!("<mark data-highlight=\"{value}\">"), "</mark>"),
                "agent" => (format!("<span data-agent=\"{value}\">"), "</span>"),
                // A block on another page names its page too (#6208).
                _ => match value.split_once('/') {
                    Some((page, block)) => (
                        format!("<span data-page=\"{page}\" data-block=\"{block}\">"),
                        "</span>",
                    ),
                    None => (format!("<span data-block=\"{value}\">"), "</span>"),
                },
            };
            open.push_str(&start);
            close.insert_str(0, end);
        }
        let piece: String = text[from..to].iter().collect();
        out.push_str(&open);
        out.push_str(&escape(&piece).replace('\n', "<br>"));
        out.push_str(&close);
    }
    out
}

fn plain(value: &Value) -> String {
    escape(str_of(value, "s").unwrap_or_default()).replace('\n', "<br>")
}

fn live_children<'a>(all: &'a Map<String, Value>, parent: &str) -> Vec<(&'a str, &'a Value)> {
    let mut items: Vec<_> = all
        .iter()
        .filter(|(_, b)| b["parent"] == parent && b.get("deleted").is_none())
        .map(|(id, b)| (id.as_str(), b))
        .collect();
    items.sort_by(|(ia, a), (ib, b)| (str_of(a, "pos"), ia).cmp(&(str_of(b, "pos"), ib)));
    items
}

fn is_item(block: &Value) -> bool {
    matches!(block["type"].as_str(), Some("list" | "todo"))
}

fn item(block: &Value) -> String {
    let props = &block["props"];
    if block["type"] != "todo" {
        return rich(&block["text"]);
    }
    let mut note: Vec<String> = Vec::new();
    if let Some(who) = str_of(props, "assignee") {
        note.push(escape(who));
    }
    if let Some(due) = str_of(props, "due") {
        note.push(format!("due {}", escape(due)));
    }
    let note = if note.is_empty() {
        String::new()
    } else {
        format!(" ({})", note.join(", "))
    };
    format!("{}{note}", rich(&block["text"]))
}

fn start_list(tag: &str, depth: usize) -> &'static str {
    match (tag, depth) {
        ("ol", 0) => "<ol>",
        ("ol", 1) => "<ol type=\"a\">",
        ("ol", _) => "<ol type=\"i\">",
        (_, 0) => "<ul>",
        (_, 1) => "<ul type=\"circle\">",
        (_, _) => "<ul type=\"square\">",
    }
}

/// Adjacent items as nested `ul`/`ol`. A jump in depth gets markerless intermediate parents.
fn list_run(out: &mut String, run: &[(&str, &Value)]) {
    let mut open: Vec<&str> = Vec::new();
    for (_, block) in run {
        let depth = block["props"]["indent"].as_u64().unwrap_or(0).min(2) as usize;
        let tag = if block["type"] == "list" && block["props"]["style"] == "number" {
            "ol"
        } else {
            "ul"
        };
        while open.len() > depth + 1 {
            out.push_str(&format!("</li></{}>", open.pop().unwrap_or("ul")));
        }
        if open.len() == depth + 1 {
            if open[depth] == tag {
                out.push_str("</li>");
            } else {
                out.push_str(&format!("</li></{}>", open[depth]));
                out.push_str(start_list(tag, depth));
                open[depth] = tag;
            }
        }
        let carried = open.len();
        while open.len() < depth + 1 {
            if !open.is_empty() && open.len() > carried {
                out.push_str("<li class=\"list-indent-gap\" role=\"presentation\">");
            }
            let level = open.len();
            let kind = if level == depth { tag } else { "ul" };
            out.push_str(start_list(kind, level));
            open.push(kind);
        }
        out.push_str(
            match (block["type"].as_str(), block["props"]["checked"] == true) {
                (Some("todo"), true) => "<li class=\"todo done\">",
                (Some("todo"), false) => "<li class=\"todo\">",
                _ => "<li>",
            },
        );
        out.push_str(&item(block));
    }
    while let Some(tag) = open.pop() {
        out.push_str(&format!("</li></{tag}>"));
    }
    out.push('\n');
}

fn table(out: &mut String, all: &Map<String, Value>, id: &str, block: &Value) {
    let props = &block["props"];
    let columns: &[Value] = props
        .get("columns")
        .and_then(Value::as_array)
        .map_or(&[], Vec::as_slice);
    out.push_str("<section class=\"tmt-ui-section\">");
    if let Some(label) = str_of(props, "label") {
        out.push_str(&format!(
            "<h2 class=\"tmt-ui-section-heading\" data-variant=\"label\">{}</h2>",
            escape(label)
        ));
    }
    out.push_str("<table>");
    if props["header"] != false && !columns.is_empty() {
        out.push_str("<thead><tr>");
        for column in columns {
            let name = escape(str_of(column, "name").unwrap_or_default());
            out.push_str(&format!("<th>{name}</th>"));
        }
        out.push_str("</tr></thead>");
    }
    out.push_str("<tbody>");
    for (_, row) in live_children(all, id) {
        out.push_str("<tr>");
        for column in columns {
            let cell = str_of(column, "id")
                .and_then(|column| row["cells"].get(column))
                .map(rich)
                .unwrap_or_default();
            out.push_str(&format!("<td>{cell}</td>"));
        }
        out.push_str("</tr>");
    }
    out.push_str("</tbody></table></section>\n");
}

fn block(out: &mut String, all: &Map<String, Value>, id: &str, block: &Value) {
    let props = &block["props"];
    let kind = block["type"].as_str().unwrap_or_default();
    match kind {
        "paragraph" => out.push_str(&format!("<p>{}</p>\n", rich(&block["text"]))),
        "quote" => out.push_str(&format!(
            "<blockquote>{}</blockquote>\n",
            rich(&block["text"])
        )),
        "divider" => out.push_str("<hr>\n"),
        "heading" => {
            let level = if props["level"] == 3 { 3 } else { 2 };
            // A topic, the page's big ticket, is an H2 (#7243).
            let topic = if level == 2 && props["topic"] == true {
                " data-topic"
            } else {
                ""
            };
            out.push_str(&format!(
                "<h{level}{topic}>{}</h{level}>\n",
                rich(&block["text"])
            ));
        }
        "table" => table(out, all, id, block),
        "card" => {
            let title = str_of(props, "title").map(escape);
            let meta = str_of(props, "meta").map(escape);
            if props["collapsible"] == true {
                let open = if props["collapsed"] == true {
                    ""
                } else {
                    " open"
                };
                out.push_str(&format!(
                    "<details class=\"tmt-ui-disclosure\"{open}><summary>{}</summary>",
                    title.as_deref().unwrap_or_default()
                ));
                if let Some(meta) = &meta {
                    out.push_str(&format!("<p><small>{meta}</small></p>"));
                }
                out.push('\n');
                children(out, all, id);
                out.push_str("</details>\n");
            } else if props["variant"] == "section" {
                out.push_str("<section class=\"tmt-ui-section\">");
                if let Some(title) = &title {
                    out.push_str(&format!(
                        "<h2 class=\"tmt-ui-section-heading\" data-variant=\"label\">{title}</h2>"
                    ));
                }
                out.push('\n');
                children(out, all, id);
                out.push_str("</section>\n");
            } else {
                out.push_str("<section class=\"tmt-ui-section\"><div class=\"tmt-ui-card\">");
                if title.is_some() || meta.is_some() {
                    out.push_str("<div class=\"tmt-ui-card-head\">");
                    if let Some(title) = &title {
                        out.push_str(&format!("<h3 class=\"tmt-ui-card-title\">{title}</h3>"));
                    }
                    if let Some(meta) = &meta {
                        out.push_str(&format!("<span class=\"tmt-ui-card-meta\">{meta}</span>"));
                    }
                    out.push_str("</div>");
                }
                out.push('\n');
                children(out, all, id);
                out.push_str("</div></section>\n");
            }
        }
        "question" => {
            let choices: &[Value] = props
                .get("choices")
                .and_then(Value::as_array)
                .map_or(&[], Vec::as_slice);
            let kind = str_of(props, "kind").unwrap_or(if choices.is_empty() {
                "short"
            } else {
                "single"
            });
            out.push_str(&format!(
                "<tmt-question data-id=\"{}\" data-kind=\"{}\"",
                escape(id),
                escape(kind)
            ));
            // Routing lives in the page's question registry, which a rendering must agree with
            // and an unassigned entry has no agent, so the markup carries no `data-agent`.
            out.push_str(&format!("><p data-question>{}</p>", plain(&block["text"])));
            if let Some(description) = str_of(props, "description").filter(|d| !d.trim().is_empty())
            {
                out.push_str(&format!(
                    "<p data-question-description>{}</p>",
                    escape(description)
                ));
            }
            for choice in choices {
                out.push_str(&format!(
                    "<span data-choice>{}</span>",
                    escape(choice.as_str().unwrap_or_default())
                ));
            }
            out.push_str("</tmt-question>\n");
        }
        "callout" => {
            out.push_str("<div class=\"tmt-ui-notice\" data-tinted");
            if let Some(tone) = str_of(props, "tone") {
                out.push_str(&format!(" data-tone=\"{}\"", escape(tone)));
            }
            out.push('>');
            if let Some(label) = str_of(props, "label") {
                out.push_str(&format!(
                    "<div class=\"tmt-ui-notice-eyebrow\">{}</div>",
                    escape(label)
                ));
            }
            if let Some(heading) = str_of(props, "heading") {
                out.push_str(&format!(
                    "<h3 class=\"tmt-ui-notice-heading\">{}</h3>",
                    escape(heading)
                ));
            }
            out.push_str(&format!(
                "<div class=\"tmt-ui-notice-body\">{}</div></div>\n",
                rich(&block["text"])
            ));
        }
        "code" => {
            out.push_str("<pre");
            if let Some(name) = str_of(props, "filename") {
                out.push_str(&format!(" data-filename=\"{}\"", escape(name)));
            }
            out.push_str("><code");
            if let Some(language) = str_of(props, "language") {
                out.push_str(&format!(" class=\"language-{}\"", escape(language)));
            }
            let body = escape(str_of(&block["text"], "s").unwrap_or_default());
            out.push_str(&format!(">{body}</code></pre>\n"));
        }
        "image" => {
            if props["variant"] == "file" {
                out.push_str("<ul>");
                for file in props
                    .get("files")
                    .and_then(Value::as_array)
                    .into_iter()
                    .flatten()
                {
                    let name = escape(str_of(file, "name").unwrap_or_default());
                    let label = match str_of(file, "href") {
                        Some(href) => format!("<a href=\"{}\">{name}</a>", escape(href)),
                        None => name,
                    };
                    out.push_str(&format!("<li>{label}</li>"));
                }
                out.push_str("</ul>\n");
            } else {
                for image in props
                    .get("images")
                    .and_then(Value::as_array)
                    .into_iter()
                    .flatten()
                {
                    out.push_str(&format!(
                        "<figure><img src=\"{}\"",
                        escape(str_of(image, "src").unwrap_or_default())
                    ));
                    if let Some(alt) = str_of(image, "alt") {
                        out.push_str(&format!(" alt=\"{}\"", escape(alt)));
                    }
                    out.push('>');
                    if let Some(caption) = str_of(image, "caption") {
                        out.push_str(&format!("<figcaption>{}</figcaption>", escape(caption)));
                    }
                    out.push_str("</figure>\n");
                }
            }
        }
        "mockup" => match props["screens"]
            .as_array()
            .filter(|screens| !screens.is_empty())
        {
            // One element per screen (#7449), named by its label; a one-markup block is one screen.
            Some(screens) => {
                for screen in screens {
                    out.push_str("<div data-mockup");
                    if let Some(label) = str_of(screen, "label") {
                        out.push_str(&format!(" data-label=\"{}\"", escape(label)));
                    }
                    out.push_str(&format!(
                        ">{}</div>\n",
                        str_of(screen, "markup").unwrap_or_default()
                    ));
                }
            }
            None => out.push_str(&format!(
                "<div data-mockup>{}</div>\n",
                str_of(props, "markup").unwrap_or_default()
            )),
        },
        "work-bundle" => {
            out.push_str(&format!(
                "<div data-work-bundle=\"{}\"",
                escape(str_of(props, "page").unwrap_or_default())
            ));
            if let Some(number) = props["number"].as_u64() {
                out.push_str(&format!(" data-number=\"{number}\""));
            }
            out.push('>');
            if let Some(work) = str_of(props, "work") {
                out.push_str(&format!("<p>{}</p>", escape(work)));
            }
            let tickets: &[Value] = props
                .get("tickets")
                .and_then(Value::as_array)
                .map_or(&[], Vec::as_slice);
            if !tickets.is_empty() {
                out.push_str("<ul>");
                for ticket in tickets {
                    out.push_str(&format!(
                        "<li><a href=\"{}\">{}</a></li>",
                        escape(str_of(ticket, "href").unwrap_or_default()),
                        escape(str_of(ticket, "label").unwrap_or_default())
                    ));
                }
                out.push_str("</ul>");
            }
            out.push_str("</div>\n");
        }
        "page-view" => {
            out.push_str("<section class=\"tmt-ui-section\" data-page-view>");
            if let Some(label) = str_of(props, "label") {
                out.push_str(&format!(
                    "<h2 class=\"tmt-ui-section-heading\" data-variant=\"label\">{}</h2>",
                    escape(label)
                ));
            }
            let rows: &[Value] = props
                .get("rows")
                .and_then(Value::as_array)
                .map_or(&[], Vec::as_slice);
            if !rows.is_empty() {
                out.push_str("<ul>");
                for row in rows {
                    out.push_str(&format!(
                        "<li>{}</li>",
                        escape(str_of(row, "name").unwrap_or_default())
                    ));
                }
                out.push_str("</ul>");
            }
            out.push_str("</section>\n");
        }
        "chart" => chart(out, props),
        // The source and a note: the export is the same bytes from every renderer, so the drawn
        // diagram, which depends on the browser and the theme, stays in Colab (#6746).
        "diagram" => {
            out.push_str("<figure data-diagram>");
            if let Some(title) = str_of(props, "title") {
                out.push_str(&format!("<figcaption>{}</figcaption>", escape(title)));
            }
            let body = escape(str_of(&block["text"], "s").unwrap_or_default());
            out.push_str(&format!(
                "<pre><code class=\"language-mermaid\">{body}</code></pre><p>{DIAGRAM_NOTE}</p></figure>\n"
            ));
        }
        _ => {}
    }
}

/// A stored whole number with `decimals` places, exactly: 625 at 1 is `62.5`, 600 at 1 is `60.0`.
fn shown(value: u64, decimals: u32) -> String {
    if decimals == 0 {
        return value.to_string();
    }
    let unit = 10u64.pow(decimals);
    format!(
        "{}.{:0width$}",
        value / unit,
        value % unit,
        width = decimals as usize
    )
}

/// A chart exports as its data: the title, then one row per series with a value per category
/// (`—` where it has none), so it reads offline with nothing to run (#6746).
/// What an exported diagram says under its source.
const DIAGRAM_NOTE: &str = "Open this page in Colab to see the diagram drawn.";

fn chart(out: &mut String, props: &Value) {
    let decimals = props["decimals"].as_u64().unwrap_or(0).min(3) as u32;
    let list = |key: &str| -> &[Value] {
        props
            .get(key)
            .and_then(Value::as_array)
            .map_or(&[], Vec::as_slice)
    };
    out.push_str(&format!(
        "<figure data-chart=\"{}\"><figcaption>{}</figcaption><table><thead><tr><th></th>",
        escape(str_of(props, "kind").unwrap_or_default()),
        escape(str_of(props, "title").unwrap_or_default())
    ));
    for category in list("categories") {
        out.push_str(&format!(
            "<th>{}</th>",
            escape(category.as_str().unwrap_or_default())
        ));
    }
    out.push_str("</tr></thead><tbody>");
    for series in list("series") {
        out.push_str(&format!(
            "<tr><th>{}</th>",
            escape(str_of(series, "name").unwrap_or_default())
        ));
        for value in series["values"].as_array().map_or(&[][..], Vec::as_slice) {
            match crate::closed::integer(value) {
                Ok(value) => out.push_str(&format!("<td>{}</td>", shown(value, decimals))),
                Err(_) => out.push_str("<td>—</td>"),
            }
        }
        out.push_str("</tr>");
    }
    out.push_str("</tbody></table></figure>\n");
}

/// A level 2 heading, and whether it is a topic (#7243).
fn h2(block: &Value) -> Option<bool> {
    (block["type"] == "heading" && block["props"]["level"] != 3)
        .then(|| block["props"]["topic"] == true)
}

fn children(out: &mut String, all: &Map<String, Value>, parent: &str) {
    let items = live_children(all, parent);
    // On the page's own level, a topic and everything up to the next H2 is one section (#7243).
    let mut topic = false;
    let mut at = 0;
    while at < items.len() {
        if let Some(marked) = h2(items[at].1).filter(|_| parent == "root") {
            if topic {
                out.push_str("</section>\n");
            }
            if marked {
                out.push_str("<section data-topic>\n");
            }
            topic = marked;
        }
        if is_item(items[at].1) {
            let end = items[at..]
                .iter()
                .position(|(_, b)| !is_item(b))
                .map_or(items.len(), |n| at + n);
            list_run(out, &items[at..end]);
            at = end;
        } else {
            block(out, all, items[at].0, items[at].1);
            at += 1;
        }
    }
    if topic {
        out.push_str("</section>\n");
    }
}

/// The first line of a rendering: the starter layer's section rhythm, which also marks the page as
/// one that uses the design system, so Colab paints its plain elements with the editorial layer.
const STARTER: &str = "<style>@layer tmt-starter{section{margin:0 0 16px}section>:last-child{margin-bottom:0}section[data-topic]{padding:12px 16px;border:1px solid var(--tmt-ui-surface-rule,#e6e2da);border-radius:12px;background:var(--tmt-ui-surface-topic,#f6f4ef)}h2[data-topic]::before{content:\"Topic\";display:inline-block;margin-inline-end:8px;padding:0 6px;border:1px solid var(--tmt-ui-surface-rule,#e6e2da);border-radius:6px;font-size:13px;font-weight:500;line-height:1.4;vertical-align:middle}li.list-indent-gap{list-style:none}li.todo{list-style-type:\"\\2610  \"}li.done{list-style-type:\"\\2611  \"}}</style>\n";

/// The page's live blocks as HTML, each block-level fragment on its own line; nothing for a page
/// without live blocks.
pub fn render(blocks: &Value) -> String {
    let mut body = String::new();
    if let Some(all) = blocks.as_object() {
        children(&mut body, all, "root");
    }
    if body.is_empty() {
        body
    } else {
        format!("{STARTER}{body}")
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::blocks::schema;
    use serde_json::json;
    use std::path::PathBuf;

    fn id(n: u32) -> String {
        format!("40000000-0000-4000-8000-{n:012}")
    }
    fn rich(s: &str, marks: Value) -> Value {
        json!({"s": s, "marks": marks})
    }
    fn block(kind: &str, parent: &str, pos: &str, props: Value, text: Option<Value>) -> Value {
        let mut value = json!({"type": kind, "parent": parent, "pos": pos, "props": props});
        if let Some(text) = text {
            value["text"] = text;
        }
        value
    }
    fn doc(blocks: Vec<(u32, Value)>) -> Value {
        Value::Object(blocks.into_iter().map(|(n, b)| (id(n), b)).collect())
    }

    /// Named documents the TypeScript renderer runs too.
    fn cases() -> Vec<(&'static str, Value)> {
        let root = "root";
        let p = |pos: &str, text: Value| block("paragraph", root, pos, json!({}), Some(text));
        let item = |parent: &str, pos: &str, kind: &str, props: Value, text: &str| {
            block(kind, parent, pos, props, Some(rich(text, json!([]))))
        };
        let mut tombstone = p("V", rich("gone", json!([])));
        tombstone["deleted"] = json!(1_700_000_000_000u64);
        vec![
            ("an empty page", doc(vec![])),
            (
                "quoted marks, a divider, and a quote in a collapsed card",
                doc(vec![
                    (
                        1,
                        block(
                            "quote",
                            root,
                            "V",
                            json!({}),
                            Some(rich(
                                "Quoted text",
                                json!([{"from": 0, "to": 6, "mark": "bold"}]),
                            )),
                        ),
                    ),
                    (2, block("divider", root, "W", json!({}), None)),
                    (
                        3,
                        block(
                            "card",
                            root,
                            "X",
                            json!({"title": "Details", "collapsible": true, "collapsed": true}),
                            None,
                        ),
                    ),
                    (4, item(&id(3), "V", "quote", json!({}), "Nested quote")),
                ]),
            ),
            (
                "a block mark naming a block on another page",
                doc(vec![(
                    1,
                    p(
                        "V",
                        rich(
                            "see it",
                            json!([{
                                "from": 4,
                                "to": 6,
                                "mark": "block",
                                "value": format!("50000000-0000-4000-8000-000000000008/{}", id(9)),
                            }]),
                        ),
                    ),
                )]),
            ),
            (
                "strike, underline, colour and highlight, nested with a link (#7218)",
                doc(vec![(
                    1,
                    p(
                        "V",
                        rich(
                            "old plan, see the guide now",
                            json!([
                                {"from": 0, "to": 3, "mark": "color", "value": "red"},
                                {"from": 0, "to": 8, "mark": "strike"},
                                {"from": 10, "to": 13, "mark": "underline"},
                                {"from": 14, "to": 23, "mark": "link", "value": "https://example.com/guide"},
                                {"from": 14, "to": 27, "mark": "highlight", "value": "yellow"},
                                {"from": 18, "to": 23, "mark": "color", "value": "blue"},
                            ]),
                        ),
                    ),
                )]),
            ),
            (
                "marks, escaping, line feeds and astral characters",
                doc(vec![
                    (
                        1,
                        p(
                            "V",
                            rich(
                                "a <b> & \"q\" it's 🐈 end\nnext",
                                json!([
                                    {"from": 0, "to": 5, "mark": "bold"},
                                    {"from": 2, "to": 8, "mark": "italic"},
                                    {"from": 10, "to": 12, "mark": "code"},
                                    {"from": 13, "to": 16, "mark": "link", "value": "https://example.com/?a=1&b=2"},
                                    {"from": 17, "to": 20, "mark": "agent", "value": "Ada"},
                                    {"from": 21, "to": 25, "mark": "block", "value": id(9)},
                                ]),
                            ),
                        ),
                    ),
                    (
                        2,
                        block(
                            "heading",
                            root,
                            "W",
                            json!({"level": 3}),
                            Some(rich("Third", json!([]))),
                        ),
                    ),
                    (
                        3,
                        block(
                            "heading",
                            root,
                            "X",
                            json!({}),
                            Some(rich("Second", json!([]))),
                        ),
                    ),
                ]),
            ),
            (
                "a topic and what follows it up to the next H2 form one section (#7243)",
                doc(vec![
                    (
                        1,
                        block(
                            "heading",
                            root,
                            "V",
                            json!({"topic": true}),
                            Some(rich("Search", json!([]))),
                        ),
                    ),
                    (2, p("W", rich("Under the topic", json!([])))),
                    (
                        3,
                        block(
                            "heading",
                            root,
                            "X",
                            json!({"level": 3}),
                            Some(rich("Inside", json!([]))),
                        ),
                    ),
                    (
                        4,
                        block(
                            "heading",
                            root,
                            "Y",
                            json!({}),
                            Some(rich("Not a topic", json!([]))),
                        ),
                    ),
                    (5, p("Z", rich("Outside", json!([])))),
                ]),
            ),
            (
                "siblings in pos then id order, deleted blocks left out",
                doc(vec![
                    (3, p("b", rich("third", json!([])))),
                    (2, p("a", rich("second", json!([])))),
                    (1, p("a", rich("first", json!([])))),
                    (4, tombstone),
                ]),
            ),
            (
                "nested lists and to-dos",
                doc(vec![
                    (
                        1,
                        item(root, "V", "list", json!({"style": "bullet"}), "one"),
                    ),
                    (
                        2,
                        item(
                            root,
                            "W",
                            "list",
                            json!({"style": "bullet", "indent": 1}),
                            "one.a",
                        ),
                    ),
                    (
                        3,
                        item(
                            root,
                            "X",
                            "list",
                            json!({"style": "number", "indent": 2}),
                            "one.a.i",
                        ),
                    ),
                    (
                        4,
                        item(root, "Y", "list", json!({"style": "bullet"}), "two"),
                    ),
                    (
                        5,
                        item(
                            root,
                            "Z",
                            "todo",
                            json!({"checked": true, "assignee": "Ada", "due": "2026-11-09"}),
                            "ship",
                        ),
                    ),
                    (6, item(root, "a", "todo", json!({}), "write <docs>")),
                    (7, p("b", rich("after", json!([])))),
                    (
                        8,
                        item(root, "c", "list", json!({"style": "number"}), "again"),
                    ),
                ]),
            ),
            (
                "list depth gaps, numbering styles and restarts",
                doc(vec![
                    (
                        1,
                        item(
                            root,
                            "M",
                            "list",
                            json!({"style":"number","indent":2}),
                            "Deep first",
                        ),
                    ),
                    (
                        2,
                        item(root, "N", "list", json!({"style":"number"}), "Parent"),
                    ),
                    (
                        3,
                        item(
                            root,
                            "O",
                            "list",
                            json!({"style":"number","indent":1}),
                            "Child",
                        ),
                    ),
                    (
                        4,
                        item(
                            root,
                            "P",
                            "todo",
                            json!({"checked":true,"indent":2}),
                            "Done",
                        ),
                    ),
                    (
                        5,
                        item(
                            root,
                            "Q",
                            "list",
                            json!({"style":"number","indent":1}),
                            "Another child",
                        ),
                    ),
                    (
                        6,
                        item(root, "R", "list", json!({"style":"number"}), "New parent"),
                    ),
                    (
                        7,
                        item(
                            root,
                            "S",
                            "list",
                            json!({"style":"number","indent":1}),
                            "Restart",
                        ),
                    ),
                ]),
            ),
            (
                "a table with a caption, a missing cell and a deleted row",
                {
                    let mut gone = json!({"type": "row", "parent": id(1), "pos": "X", "props": {},
                        "cells": {"a": rich("deleted", json!([]))}});
                    gone["deleted"] = json!(1_700_000_000_000u64);
                    doc(vec![
                        (
                            1,
                            block(
                                "table",
                                root,
                                "V",
                                json!({"label": "Items & costs",
                            "columns": [{"id": "a", "name": "Item"}, {"id": "b", "name": "Cost"}]}),
                                None,
                            ),
                        ),
                        (
                            2,
                            json!({"type": "row", "parent": id(1), "pos": "V", "props": {},
                            "cells": {"a": rich("bolt", json!([{"from": 0, "to": 4, "mark": "bold"}])),
                                      "b": rich("1", json!([]))}}),
                        ),
                        (
                            3,
                            json!({"type": "row", "parent": id(1), "pos": "W", "props": {},
                            "cells": {"a": rich("nut", json!([]))}}),
                        ),
                        (4, gone),
                        (
                            5,
                            block(
                                "table",
                                root,
                                "W",
                                json!({"header": false,
                            "columns": [{"id": "a", "name": "Only"}]}),
                                None,
                            ),
                        ),
                    ])
                },
            ),
            (
                "cards, a collapsed one, and a deleted one with a live child",
                {
                    let mut card = block("card", root, "X", json!({"title": "Gone"}), None);
                    card["deleted"] = json!(1_700_000_000_000u64);
                    doc(vec![
                        (
                            1,
                            block(
                                "card",
                                root,
                                "V",
                                json!({"title": "Plan", "meta": "owner: Ada"}),
                                None,
                            ),
                        ),
                        (2, item(&id(1), "V", "todo", json!({}), "inside")),
                        (
                            3,
                            block(
                                "card",
                                root,
                                "W",
                                json!({"title": "More", "collapsible": true, "collapsed": true}),
                                None,
                            ),
                        ),
                        (
                            4,
                            item(&id(3), "V", "list", json!({"style": "bullet"}), "hidden"),
                        ),
                        (5, card),
                        (
                            6,
                            item(&id(5), "V", "list", json!({"style": "bullet"}), "orphan"),
                        ),
                    ])
                },
            ),
            (
                "question, callout, code and image blocks",
                doc(vec![
                    (
                        1,
                        block(
                            "question",
                            root,
                            "V",
                            json!({"kind": "multiple", "agent": "Ada", "choices": ["Yes", "No"],
                                "description": "CI is <green>.\nWaiting moves it to Monday."}),
                            Some(rich("Ship <it>?", json!([]))),
                        ),
                    ),
                    (
                        2,
                        block(
                            "question",
                            root,
                            "W",
                            json!({}),
                            Some(rich("Why?", json!([]))),
                        ),
                    ),
                    (
                        3,
                        block(
                            "callout",
                            root,
                            "X",
                            json!({"tone": "review", "label": "Review", "heading": "Needs a look"}),
                            Some(rich(
                                "Details",
                                json!([{"from": 0, "to": 7, "mark": "italic"}]),
                            )),
                        ),
                    ),
                    (
                        4,
                        block(
                            "code",
                            root,
                            "Y",
                            json!({"language": "rust", "filename": "main.rs"}),
                            Some(rich("fn main() {\n    println!(\"<hi>\");\n}", json!([]))),
                        ),
                    ),
                    (
                        5,
                        block(
                            "image",
                            root,
                            "Z",
                            json!({"images": [{"src": "colab-attachment:0123abcd", "alt": "A \"cat\"", "caption": "Cat"}, {"src": "https://example.com/b.png"}]}),
                            None,
                        ),
                    ),
                    (
                        6,
                        block(
                            "image",
                            root,
                            "a",
                            json!({"variant": "file", "files": [{"name": "a.pdf", "href": "https://example.com/a.pdf"}, {"name": "b.txt"}]}),
                            None,
                        ),
                    ),
                ]),
            ),
            (
                "mockup, work bundle and page view",
                doc(vec![
                    (
                        1,
                        block(
                            "mockup",
                            root,
                            "V",
                            json!({"markup": "<tmt-card title=\"A\"><p>Hi</p></tmt-card>"}),
                            None,
                        ),
                    ),
                    (
                        2,
                        block(
                            "work-bundle",
                            root,
                            "W",
                            json!({"page": id(7), "number": 6004, "work": "Blocks & CLI",
                        "tickets": [{"label": "#6004", "href": "https://github.com/tmt-ninja/tmt/issues/6004"}]}),
                            None,
                        ),
                    ),
                    (
                        3,
                        block(
                            "page-view",
                            root,
                            "X",
                            json!({"label": "Open pages", "rows": [{"id": id(8), "name": "Plan"}, {"id": id(9), "name": "Notes & ideas"}]}),
                            None,
                        ),
                    ),
                ]),
            ),
            (
                "a chart with a gap and a meter, as their data",
                doc(vec![
                    (
                        1,
                        block(
                            "chart",
                            root,
                            "V",
                            json!({"kind": "stacked-bar", "title": "Tokens <a week>", "categories": ["Mon", "Tue & Wed"],
                        "series": [{"name": "Codex", "values": [1200, null]}, {"name": "Claude", "values": [0, 34]}]}),
                            None,
                        ),
                    ),
                    (
                        2,
                        block(
                            "chart",
                            root,
                            "W",
                            json!({"kind": "meter", "title": "Allowance", "categories": ["Codex", "Claude"], "max": 2000,
                        "decimals": 1, "series": [{"name": "Left", "values": [1105, 7]}]}),
                            None,
                        ),
                    ),
                ]),
            ),
            (
                "diagrams as their source, with and without a title",
                doc(vec![
                    (
                        1,
                        block(
                            "diagram",
                            root,
                            "V",
                            json!({"title": "Delete <a page>"}),
                            Some(rich(
                                "flowchart LR\n  A[Delete] --> B{Version & key?}\n  B -->|yes| C[\"<b>log</b>\"]",
                                json!([]),
                            )),
                        ),
                    ),
                    (
                        2,
                        block("diagram", root, "W", json!({}), Some(rich("", json!([])))),
                    ),
                ]),
            ),
            (
                "a mockup of several screens, one labelled",
                doc(vec![(
                    1,
                    block(
                        "mockup",
                        root,
                        "V",
                        json!({"layout": "grid", "screens": [
                            {"markup": "<tmt-ui-card heading=\"Wide\"></tmt-ui-card>", "label": "Desktop \"wide\""},
                            {"markup": "<p>Phone</p>", "preset": "390"},
                        ]}),
                        None,
                    ),
                )]),
            ),
        ]
    }

    fn generate() -> String {
        let cases: Vec<String> = cases()
            .into_iter()
            .map(|(name, blocks)| {
                schema::validate(&blocks).unwrap_or_else(|_| panic!("invalid case: {name}"));
                serde_json::to_string(
                    &json!({"name": name, "blocks": blocks, "html": render(&blocks)}),
                )
                .unwrap()
            })
            .collect();
        format!(
            "{{\n  \"format\": \"tmt-colab-blocks-html\",\n  \"version\": 1,\n  \"description\": \"A page of blocks and the HTML export renders for it. The native renderer (blocks::html) produced the html, which was read through case by case; the TypeScript renderer must match it byte for byte. Regenerate with TMT_BLESS_VECTORS=1 cargo test -p tmt-colab blocks::html.\",\n  \"cases\": [\n    {}\n  ]\n}}\n",
            cases.join(",\n    ")
        )
    }

    #[test]
    fn the_html_vectors_are_current() {
        let path = PathBuf::from(env!("CARGO_MANIFEST_DIR"))
            .join("../../contracts/vectors/blocks-html-v1.json");
        let fresh = generate();
        if std::env::var_os("TMT_BLESS_VECTORS").is_some() {
            std::fs::write(&path, &fresh).unwrap();
            return;
        }
        let stored = std::fs::read_to_string(&path).expect("blocks-html-v1.json");
        assert!(
            stored == fresh,
            "blocks-html-v1.json is stale; run TMT_BLESS_VECTORS=1 cargo test -p tmt-colab blocks::html"
        );
    }

    #[test]
    fn a_rendered_question_agrees_with_the_registry_a_new_question_block_gets() {
        // The registry entry a question block gets has no agent, so the markup must carry none.
        let (_, blocks) = cases()
            .into_iter()
            .find(|(name, _)| name.starts_with("question"))
            .unwrap();
        let html = render(&blocks);
        assert!(!html.contains("data-agent=\"Ada\"><p data-question"));
        let report = crate::page_check::check(&html).unwrap();
        let attribution = json!({"writerId": id(99), "timeMs": 1_700_000_000_000u64});
        let meta = json!({"questions": [
            {"id": id(1), "state": "open", "attribution": attribution},
            {"id": id(2), "state": "open", "attribution": attribution},
        ]});
        let findings = crate::question_registry::findings(&report, &meta, &id(50), None);
        assert!(findings.is_empty(), "{findings:?}");
    }

    #[test]
    fn every_rendering_passes_the_page_check() {
        for (name, blocks) in cases() {
            let html = render(&blocks);
            let report = crate::page_check::check(&html).unwrap();
            // Registry findings are independent of the exported markup. The empty diagram
            // deliberately preserves unfinished source and should produce the offline warning.
            let findings: Vec<_> = report
                .findings
                .iter()
                .filter(|finding| finding.element != "tmt-question")
                .map(|finding| (finding.element.as_str(), finding.ordinal, finding.code))
                .collect();
            let expected: &[(&str, usize, &str)] =
                if name == "diagrams as their source, with and without a title" {
                    &[("code", 2, "diagram-empty")]
                } else {
                    &[]
                };
            assert_eq!(findings, expected, "{name}: {:?}", report.findings);
        }
    }
}
