//! Inline Markdown in written text (#7218): the one rule the serve applies to an op with
//! `markdown: true` and the browser applies to typed and pasted text. Mirrors `block-markdown.ts`;
//! `blocks-v1.json` (`markdown`) holds the shared cases.
//!
//! - `**bold**`, `*italic*`, `_italic_`, `~~strike~~` and `` `code` `` (code content is literal).
//! - `[text](url)` when the URL passes the link rule, and the Pandoc span `[text]{.class ...}` with
//!   `.underline`, `.color-<name>` and `.highlight-<name>` (a palette name), each kind once.
//! - A delimiter run counts only at its exact length (1 for `*`, `_` and a backtick; 2 for `**` and
//!   `~~`), and a closer matches its opener's run. An opener is followed by a non-space and a closer
//!   is preceded by one; `_` never opens or closes inside a word. Nothing crosses a line feed.
//! - `\` before one of ``\ * _ ` ~ [ ] { } ( ) > -`` keeps that character literal.
//!
//! Only a construct with a character in a written span converts, and none under a `code` mark, so
//! literal asterisks in text an op did not write stay as they are. Offsets count scalar values.
use super::text::{LINK_SCHEMES, PALETTE, safe_url};

/// The marks a bracket's tail sets: a mark name and its value, if it takes one.
type TailMarks = Vec<(&'static str, Option<String>)>;

const ESCAPABLE: [char; 13] = [
    '\\', '*', '_', '`', '~', '[', ']', '{', '}', '(', ')', '>', '-',
];

/// Markdown that changes the kind of a paragraph, rather than marking its text.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(crate) enum BlockMarker {
    Quote,
    Divider,
}

pub(super) fn block_marker(
    chars: &[char],
    coded: &impl Fn(usize) -> bool,
    written: &[(usize, usize)],
) -> Option<BlockMarker> {
    let (kind, end) = match chars {
        ['>', ' ', rest @ ..] if rest.iter().any(|c| !c.is_whitespace()) => (BlockMarker::Quote, 2),
        ['-', '-', '-', rest @ ..]
            if rest.iter().all(|c| matches!(c, ' ' | '\t' | '\r' | '\n')) =>
        {
            (BlockMarker::Divider, 3)
        }
        _ => return None,
    };
    let touched = written.iter().any(|&(from, to)| from < to && from < end);
    (touched && !(0..end).any(coded)).then_some(kind)
}

/// Advice for a paragraph kept as literal markup by a CLI write or a page check.
pub fn paragraph_marker_hint(source: &str) -> Option<&'static str> {
    let chars: Vec<_> = source.chars().collect();
    match block_marker(&chars, &|_| false, &[(0, chars.len())])? {
        BlockMarker::Quote => Some("quote-marker-paragraph"),
        BlockMarker::Divider => Some("divider-marker-paragraph"),
    }
}

/// One construct in the source, by its character offsets.
#[derive(Debug)]
enum Node {
    Escape(usize),
    /// A delimiter pair: the opener's offset, its run length, the closer's offset and the mark.
    Pair {
        open: usize,
        len: usize,
        close: usize,
        mark: &'static str,
        children: Vec<Node>,
    },
    Code {
        open: usize,
        close: usize,
    },
    /// `[text](url)` or `[text]{...}`: `[` at `open`, `]` at `mid`, the closing `)` or `}` at `close`.
    Bracket {
        open: usize,
        mid: usize,
        close: usize,
        marks: TailMarks,
        children: Vec<Node>,
    },
}

impl Node {
    fn extent(&self) -> (usize, usize) {
        match self {
            Node::Escape(at) => (*at, at + 2),
            Node::Pair {
                open, len, close, ..
            } => (*open, close + len),
            Node::Code { open, close } => (*open, close + 1),
            Node::Bracket { open, close, .. } => (*open, close + 1),
        }
    }
}

/// What converting the written constructs does: the source ranges to remove (ascending, disjoint)
/// and the marks to add, on the text as it is once they are removed.
#[derive(Debug, Default, PartialEq, Eq)]
pub struct Converted {
    pub removed: Vec<(usize, usize)>,
    pub marks: Vec<(usize, usize, &'static str, Option<String>)>,
}

impl Converted {
    pub fn is_empty(&self) -> bool {
        self.removed.is_empty() && self.marks.is_empty()
    }
    /// Where a source offset ends up once the removed ranges are gone.
    pub fn moved(&self, at: usize) -> usize {
        at - self
            .removed
            .iter()
            .map(|&(from, to)| to.min(at).saturating_sub(from))
            .sum::<usize>()
    }
}

/// Convert the constructs in `chars` that touch a `written` span and lie under no `code` mark
/// (`coded` says whether a character is under one).
pub fn convert(
    chars: &[char],
    coded: &dyn Fn(usize) -> bool,
    written: &[(usize, usize)],
) -> Converted {
    convert_with_links(chars, coded, written, &|url| safe_url(url, &LINK_SCHEMES))
}

/// Read the same Markdown structure under a caller's link policy without admitting block marks.
pub(crate) fn convert_with_links(
    chars: &[char],
    coded: &dyn Fn(usize) -> bool,
    written: &[(usize, usize)],
    valid_link: &dyn Fn(&str) -> bool,
) -> Converted {
    let mut nodes = Vec::new();
    let mut start = 0;
    for (at, c) in chars.iter().enumerate().chain([(chars.len(), &'\n')]) {
        if *c == '\n' {
            nodes.extend(parse(chars, start, at, valid_link));
            start = at + 1;
        }
    }
    let mut removed = Vec::new();
    let mut marks = Vec::new();
    for node in &nodes {
        let (from, to) = node.extent();
        let touched = written.iter().any(|&(a, b)| a < b && from < b && to > a);
        if touched && !(from..to).any(coded) {
            emit(node, &mut removed, &mut marks);
        }
    }
    removed.sort_unstable();
    let mut merged: Vec<(usize, usize)> = Vec::new();
    for (from, to) in removed {
        match merged.last_mut() {
            Some(last) if last.1 == from => last.1 = to,
            _ => merged.push((from, to)),
        }
    }
    let mut out = Converted {
        removed: merged,
        marks: Vec::new(),
    };
    let mut placed: Vec<_> = marks
        .into_iter()
        .map(|(from, to, mark, value)| (out.moved(from), out.moved(to), mark, value))
        .filter(|(from, to, ..)| from < to)
        .collect();
    placed.sort();
    out.marks = placed;
    out
}

fn emit(
    node: &Node,
    removed: &mut Vec<(usize, usize)>,
    marks: &mut Vec<(usize, usize, &'static str, Option<String>)>,
) {
    match node {
        Node::Escape(at) => removed.push((*at, at + 1)),
        Node::Pair {
            open,
            len,
            close,
            mark,
            children,
        } => {
            removed.extend([(*open, open + len), (*close, close + len)]);
            marks.push((open + len, *close, mark, None));
            children
                .iter()
                .for_each(|child| emit(child, removed, marks));
        }
        Node::Code { open, close } => {
            removed.extend([(*open, open + 1), (*close, close + 1)]);
            marks.push((open + 1, *close, "code", None));
        }
        Node::Bracket {
            open,
            mid,
            close,
            marks: added,
            children,
        } => {
            removed.extend([(*open, open + 1), (*mid, close + 1)]);
            for (mark, value) in added {
                marks.push((open + 1, *mid, mark, value.clone()));
            }
            children
                .iter()
                .for_each(|child| emit(child, removed, marks));
        }
    }
}

fn run(chars: &[char], at: usize, end: usize) -> usize {
    let c = chars[at];
    chars[at..end].iter().take_while(|&&x| x == c).count()
}

/// The offset just past a code span or escape that starts at `at`, if one does.
fn skip(chars: &[char], at: usize, end: usize) -> Option<usize> {
    match chars[at] {
        '\\' if at + 1 < end && ESCAPABLE.contains(&chars[at + 1]) => Some(at + 2),
        '`' => code_close(chars, at, end).map(|close| close + 1),
        _ => None,
    }
}

fn code_close(chars: &[char], open: usize, end: usize) -> Option<usize> {
    if run(chars, open, end) != 1 {
        return None;
    }
    let mut at = open + 1;
    while at < end {
        if chars[at] == '`' {
            let len = run(chars, at, end);
            if len == 1 && at > open + 1 {
                return Some(at);
            }
            at += len;
        } else {
            at += 1;
        }
    }
    None
}

fn word(c: Option<&char>) -> bool {
    c.is_some_and(|c| c.is_alphanumeric())
}

fn pair_mark(c: char, len: usize) -> Option<&'static str> {
    match (c, len) {
        ('*', 1) | ('_', 1) => Some("italic"),
        ('*', 2) => Some("bold"),
        ('~', 2) => Some("strike"),
        _ => None,
    }
}

fn pair_close(chars: &[char], open: usize, len: usize, end: usize) -> Option<usize> {
    let c = chars[open];
    let mut at = open + len;
    while at < end {
        if let Some(next) = skip(chars, at, end) {
            at = next;
            continue;
        }
        if chars[at] != c {
            at += 1;
            continue;
        }
        let found = run(chars, at, end);
        let flanked = !chars[at - 1].is_whitespace() && (c != '_' || !word(chars.get(at + found)));
        if found == len && at > open + len && flanked {
            return Some(at);
        }
        at += found;
    }
    None
}

/// The `]` that closes a bracket opened at `open`, skipping escapes and code spans.
fn bracket_mid(chars: &[char], open: usize, end: usize) -> Option<usize> {
    let mut at = open + 1;
    while at < end {
        if let Some(next) = skip(chars, at, end) {
            at = next;
            continue;
        }
        match chars[at] {
            ']' => return (at > open + 1).then_some(at),
            '[' => return None,
            _ => at += 1,
        }
    }
    None
}

/// `(url)` after `]`: balanced parentheses, no space, and the link rule.
fn link_tail(
    chars: &[char],
    mid: usize,
    end: usize,
    valid_link: &dyn Fn(&str) -> bool,
) -> Option<(usize, String)> {
    let mut depth = 0usize;
    let mut at = mid + 2;
    while at < end {
        match chars[at] {
            '(' => depth += 1,
            ')' if depth == 0 => {
                let url: String = chars[mid + 2..at].iter().collect();
                return valid_link(&url).then_some((at, url));
            }
            ')' => depth -= 1,
            c if c.is_whitespace() || c.is_control() => return None,
            _ => {}
        }
        at += 1;
    }
    None
}

/// `{.class ...}` after `]`: one or more of the span classes, each kind at most once.
fn span_tail(chars: &[char], mid: usize, end: usize) -> Option<(usize, TailMarks)> {
    let close = (mid + 2..end).find(|&at| chars[at] == '}')?;
    let inside: String = chars[mid + 2..close].iter().collect();
    let mut marks: TailMarks = Vec::new();
    for class in inside.split(' ').filter(|part| !part.is_empty()) {
        let (mark, value) = match class.strip_prefix('.')? {
            "underline" => ("underline", None),
            other => {
                let (mark, name) = if let Some(name) = other.strip_prefix("color-") {
                    ("color", name)
                } else {
                    ("highlight", other.strip_prefix("highlight-")?)
                };
                (
                    mark,
                    Some(PALETTE.iter().find(|&&p| p == name)?.to_string()),
                )
            }
        };
        if marks.iter().any(|(seen, _)| *seen == mark) {
            return None;
        }
        marks.push((mark, value));
    }
    (!marks.is_empty()).then_some((close, marks))
}

/// The constructs in `[from, end)`, one line, left to right.
fn parse(chars: &[char], from: usize, end: usize, valid_link: &dyn Fn(&str) -> bool) -> Vec<Node> {
    let mut nodes = Vec::new();
    let mut at = from;
    while at < end {
        let c = chars[at];
        if c == '\\' && at + 1 < end && ESCAPABLE.contains(&chars[at + 1]) {
            nodes.push(Node::Escape(at));
            at += 2;
            continue;
        }
        if c == '`' {
            if let Some(close) = code_close(chars, at, end) {
                nodes.push(Node::Code { open: at, close });
                at = close + 1;
            } else {
                at += run(chars, at, end);
            }
            continue;
        }
        if c == '[' {
            let tail = bracket_mid(chars, at, end).and_then(|mid| match chars.get(mid + 1) {
                Some('(') if mid + 1 < end => link_tail(chars, mid, end, valid_link)
                    .map(|(close, url)| (mid, close, vec![("link", Some(url))])),
                Some('{') if mid + 1 < end => {
                    span_tail(chars, mid, end).map(|(close, marks)| (mid, close, marks))
                }
                _ => None,
            });
            if let Some((mid, close, marks)) = tail {
                nodes.push(Node::Bracket {
                    open: at,
                    mid,
                    close,
                    marks,
                    children: parse(chars, at + 1, mid, valid_link),
                });
                at = close + 1;
            } else {
                at += 1;
            }
            continue;
        }
        if matches!(c, '*' | '_' | '~') {
            let len = run(chars, at, end);
            let opens = at + len < end
                && !chars[at + len].is_whitespace()
                && (c != '_' || at == 0 || !word(chars.get(at - 1)));
            let pair = pair_mark(c, len)
                .filter(|_| opens)
                .zip(pair_close(chars, at, len, end));
            if let Some((mark, close)) = pair {
                nodes.push(Node::Pair {
                    open: at,
                    len,
                    close,
                    mark,
                    children: parse(chars, at + len, close, valid_link),
                });
                at = close + len;
            } else {
                at += len;
            }
            continue;
        }
        at += 1;
    }
    nodes
}

#[cfg(test)]
mod tests {
    use super::super::text::RichText;
    use serde_json::{Value, json};

    /// The shared cases the browser's `inlineMarkdown` runs too: `blocks-reference.py` writes them.
    #[test]
    fn markdown_follows_the_shared_vectors() {
        let vectors: Value =
            serde_json::from_str(include_str!("../../../../contracts/vectors/blocks-v1.json"))
                .unwrap();
        let cases = vectors["markdown"].as_array().unwrap();
        assert!(cases.len() >= 30);
        for case in cases {
            let marks = case.get("marks").cloned().unwrap_or_else(|| json!([]));
            let mut text =
                RichText::from_value(&json!({"s": case["text"], "marks": marks}), true, 1 << 20)
                    .unwrap();
            let written: Vec<(usize, usize)> = match case.get("written") {
                Some(spans) => spans
                    .as_array()
                    .unwrap()
                    .iter()
                    .map(|span| {
                        (
                            span[0].as_u64().unwrap() as usize,
                            span[1].as_u64().unwrap() as usize,
                        )
                    })
                    .collect(),
                None => vec![(0, text.len())],
            };
            text.markdown(&written).unwrap();
            assert_eq!(text.to_value(), case["expect"], "{}", case["name"]);
        }
    }
}
