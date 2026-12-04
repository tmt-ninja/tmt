//! One block's text: characters with the inline marks a `Y.Text` carries as attributes (bold,
//! italic, code, strike, underline, link, @agent, @block, color, highlight), in the canonical projection `{"s": text, "marks": [...]}`.
//! Offsets count Unicode scalar values, as in [`super::merge`]. Pure: no Yjs.
use crate::closed::{Invalid, Result, integer, keys, require, text};
use serde_json::{Value, json};
use tmt_colab_model::values;

/// Every mark, in the order that breaks a tie between two ranges that start and end together. The
/// flags come first; the marks #7218 added sit after the older ones of their kind, so a stored
/// value keeps its canonical order.
pub const MARKS: [&str; 10] = [
    "bold",
    "italic",
    "code",
    "strike",
    "underline",
    "link",
    "agent",
    "block",
    "color",
    "highlight",
];
const FLAGS: usize = 5;
const CODE: usize = 2;
const LINK: usize = 5;

/// The names a `color` or `highlight` mark may carry (#7218). Each is a design token in light and
/// dark; a page never carries a colour value of its own.
pub const PALETTE: [&str; 9] = [
    "grey", "brown", "orange", "yellow", "green", "blue", "purple", "pink", "red",
];

/// A flag mark (value `true`), as opposed to one that carries a value.
pub fn is_flag(mark: &str) -> bool {
    MARKS[..FLAGS].contains(&mark)
}

fn kind(mark: &str) -> Result<usize> {
    MARKS.iter().position(|m| *m == mark).ok_or(Invalid)
}

/// The schemes a link mark, and a file's `href`, may use.
pub const LINK_SCHEMES: [&str; 3] = ["https://", "http://", "mailto:"];
const ATTACHMENT: &str = "colab-attachment:";

/// The one URL rule: at most 2048 bytes, one of `schemes` followed by something, and no control or
/// whitespace character. A `javascript:` or `data:` URL, a relative one and one with a space are
/// all refused, whatever block or mark carries them.
pub fn safe_url(value: &str, schemes: &[&str]) -> bool {
    value.len() <= 2048
        && schemes
            .iter()
            .any(|scheme| value.len() > scheme.len() && value.starts_with(scheme))
        && !value.chars().any(|c| c.is_control() || c.is_whitespace())
}

/// The token of a `colab-attachment:` reference, the grammar an HTML page uses: 8 lowercase hex
/// digits (a unique ID prefix) or a full attachment ID. `None` is anything else.
pub fn attachment_token(value: &str) -> Option<&str> {
    let token = value.strip_prefix(ATTACHMENT)?;
    let prefix = token.len() == 8
        && token
            .bytes()
            .all(|byte| byte.is_ascii_digit() || (b'a'..=b'f').contains(&byte));
    (prefix || values::generated_id(token).is_ok()).then_some(token)
}

/// An image's `src`: an attachment reference or an `https` URL, nothing else (an image is fetched
/// when its page opens, so no plain `http`, and no scheme that runs).
pub fn image_source(value: &str) -> bool {
    attachment_token(value).is_some() || safe_url(value, &LINK_SCHEMES[..1])
}

/// A file's `href`: an attachment reference or a link's URL.
pub fn file_href(value: &str) -> bool {
    attachment_token(value).is_some() || safe_url(value, &LINK_SCHEMES)
}

/// The value of a link, agent, block, color or highlight mark; the flag marks carry none.
pub fn valid_mark_value(mark: &str, value: &str) -> bool {
    match mark {
        "color" | "highlight" => PALETTE.contains(&value),
        "link" => safe_url(value, &LINK_SCHEMES),
        "agent" => {
            !value.is_empty()
                && value.len() <= 128
                && !value.chars().any(|c| c.is_control() || c.is_whitespace())
        }
        // A block on this page by its ID, or on another page as `<pageId>/<blockId>` (#6208).
        "block" => match value.split_once('/') {
            None => values::generated_id(value).is_ok(),
            Some((page, block)) => {
                values::generated_id(page).is_ok() && values::generated_id(block).is_ok()
            }
        },
        _ => false,
    }
}

/// Line feeds and tabs are text; every other control character is not.
pub fn valid_text(value: &str, bytes: usize) -> bool {
    value.len() <= bytes
        && !value
            .chars()
            .any(|c| c.is_control() && c != '\n' && c != '\t')
}

/// Per-character marks: the flags and the interned values of the valued marks (0 = none).
#[derive(Clone, Copy, Default, PartialEq, Eq)]
struct Attrs {
    flags: u8,
    values: [u32; MARKS.len() - FLAGS],
}
impl Attrs {
    fn get(self, mark: usize) -> u32 {
        if mark < FLAGS {
            u32::from(self.flags >> mark & 1)
        } else {
            self.values[mark - FLAGS]
        }
    }
    fn set(&mut self, mark: usize, value: u32) {
        if mark < FLAGS {
            self.flags = self.flags & !(1 << mark) | (u8::from(value != 0) << mark);
        } else {
            self.values[mark - FLAGS] = value;
        }
    }
}

/// One run of a `Y.Text`: its characters and the marks (name, and value for a valued mark) on them.
pub type Run = (String, Vec<(String, Option<String>)>);

fn value_parts(value: &Value, rich: bool, bytes: usize) -> Result<(&str, &[Value])> {
    keys(value, &["s", "marks"], &[])?;
    let s = text(&value["s"])?;
    require(valid_text(s, bytes))?;
    let marks = value["marks"].as_array().ok_or(Invalid)?;
    require(rich || marks.is_empty())?;
    Ok((s, marks))
}

/// Check a projected text value without building per-character mark state for unmarked text.
pub(super) fn validate_value(value: &Value, rich: bool, bytes: usize) -> Result<()> {
    let (text, marks) = value_parts(value, rich, bytes)?;
    if marks.is_empty() {
        return Ok(());
    }
    RichText::parse_marks(value, text, marks).map(drop)
}

#[derive(Clone, Default, PartialEq, Eq)]
pub struct RichText {
    chars: Vec<char>,
    attrs: Vec<Attrs>,
    table: Vec<String>,
}

impl RichText {
    pub fn plain(value: &str) -> Self {
        let chars: Vec<char> = value.chars().collect();
        Self {
            attrs: vec![Attrs::default(); chars.len()],
            chars,
            table: Vec::new(),
        }
    }
    pub fn len(&self) -> usize {
        self.chars.len()
    }
    pub fn is_empty(&self) -> bool {
        self.chars.is_empty()
    }
    pub fn string(&self) -> String {
        self.chars.iter().collect()
    }
    fn intern(&mut self, value: &str) -> u32 {
        let index = self
            .table
            .iter()
            .position(|v| v == value)
            .unwrap_or_else(|| {
                self.table.push(value.into());
                self.table.len() - 1
            });
        index as u32 + 1
    }

    /// Parse `{"s","marks"}`: exact keys, text within `bytes`, marks only when `rich`, ranges
    /// inside the text, valid values, one value per mark and character, and the canonical
    /// order and run merging (so a value has exactly one spelling).
    pub fn from_value(value: &Value, rich: bool, bytes: usize) -> Result<Self> {
        let (text, marks) = value_parts(value, rich, bytes)?;
        if marks.is_empty() {
            return Ok(Self::plain(text));
        }
        Self::parse_marks(value, text, marks)
    }

    fn parse_marks(value: &Value, source: &str, marks: &[Value]) -> Result<Self> {
        let mut out = Self::plain(source);
        for mark in marks {
            keys(mark, &["from", "to", "mark"], &["value"])?;
            let name = text(&mark["mark"])?;
            let index = kind(name)?;
            let (from, to) = (
                integer(&mark["from"])? as usize,
                integer(&mark["to"])? as usize,
            );
            require(from < to && to <= out.len())?;
            let id = if index < FLAGS {
                require(mark.get("value").is_none())?;
                1
            } else {
                let given = text(mark.get("value").ok_or(Invalid)?)?;
                require(valid_mark_value(name, given))?;
                out.intern(given)
            };
            for attrs in &mut out.attrs[from..to] {
                require(attrs.get(index) == 0)?;
                attrs.set(index, id);
            }
        }
        require(out.to_value() == *value)?;
        Ok(out)
    }

    /// The canonical projection: maximal runs of one mark and value, ordered by start, end and
    /// mark.
    pub fn to_value(&self) -> Value {
        if self.attrs.iter().all(|attrs| *attrs == Attrs::default()) {
            return plain_value(&self.string());
        }
        self.reconstruct_value()
    }

    fn reconstruct_value(&self) -> Value {
        let mut runs: Vec<(usize, usize, usize, u32)> = Vec::new();
        for mark in 0..MARKS.len() {
            let mut start = 0;
            while start < self.attrs.len() {
                let id = self.attrs[start].get(mark);
                let mut end = start + 1;
                while end < self.attrs.len() && self.attrs[end].get(mark) == id {
                    end += 1;
                }
                if id != 0 {
                    runs.push((start, end, mark, id));
                }
                start = end;
            }
        }
        runs.sort_unstable();
        let marks: Vec<Value> = runs
            .into_iter()
            .map(|(from, to, mark, id)| {
                let mut value = json!({"from": from, "to": to, "mark": MARKS[mark]});
                if mark >= FLAGS {
                    value["value"] = Value::String(self.table[id as usize - 1].clone());
                }
                value
            })
            .collect();
        json!({"s": self.string(), "marks": marks})
    }

    /// The bare URLs a writer links when it autolinks (#7202), as `(from, to, url)` on scalar
    /// offsets: a token of non-space, non-control characters that starts with `https://` or
    /// `http://`, after any opening bracket or quote, without its trailing punctuation or an
    /// unmatched `)` or `]`. Each passes the link mark's rule and overlaps no `link` or `code`
    /// mark. Mirrors `autolinks` in `blocks.ts`; `blocks-v1.json` holds the shared cases.
    pub fn autolinks(&self) -> Vec<(usize, usize, String)> {
        let breaks = |c: char| c.is_control() || c.is_whitespace();
        let chars = &self.chars;
        let mut out = Vec::new();
        let mut at = 0;
        while at < chars.len() {
            if breaks(chars[at]) {
                at += 1;
                continue;
            }
            let mut end = at;
            while end < chars.len() && !breaks(chars[end]) {
                end += 1;
            }
            let mut start = at;
            while start < end && matches!(chars[start], '(' | '[' | '<' | '"' | '\'') {
                start += 1;
            }
            let token: String = chars[start..end].iter().collect();
            if token.starts_with("https://") || token.starts_with("http://") {
                let mut stop = end;
                while stop > start {
                    let count = |c: char| chars[start..stop].iter().filter(|&&x| x == c).count();
                    let last = chars[stop - 1];
                    let unmatched = match last {
                        ')' => count('(') < count(')'),
                        ']' => count('[') < count(']'),
                        _ => false,
                    };
                    if unmatched
                        || matches!(
                            last,
                            '.' | ',' | ';' | ':' | '!' | '?' | '*' | '>' | '"' | '\''
                        )
                    {
                        stop -= 1;
                    } else {
                        break;
                    }
                }
                let url: String = chars[start..stop].iter().collect();
                let covered = self.attrs[start..stop]
                    .iter()
                    .any(|attrs| attrs.get(CODE) != 0 || attrs.get(LINK) != 0);
                if safe_url(&url, &LINK_SCHEMES[..2]) && !covered {
                    out.push((start, stop, url));
                }
            }
            at = end;
        }
        out
    }

    pub(crate) fn block_marker(
        &self,
        written: &[(usize, usize)],
    ) -> Option<super::markdown::BlockMarker> {
        super::markdown::block_marker(&self.chars, &|at| self.attrs[at].get(CODE) != 0, written)
    }

    /// Convert the inline Markdown that touches the `written` spans ([`super::markdown`], #7218):
    /// drop its delimiters and escapes and set its marks. The result says what changed, so a
    /// writer can send the same steps.
    pub fn markdown(&mut self, written: &[(usize, usize)]) -> Result<super::markdown::Converted> {
        let coded: Vec<bool> = self
            .attrs
            .iter()
            .map(|attrs| attrs.get(CODE) != 0)
            .collect();
        let converted = super::markdown::convert(&self.chars, &|at| coded[at], written);
        for &(from, to) in converted.removed.iter().rev() {
            self.splice(from, to, "");
        }
        for (from, to, mark, value) in &converted.marks {
            self.format(*from, *to, mark, Some(value.as_deref().unwrap_or("true")))?;
        }
        Ok(converted)
    }

    /// Replace `[from, to)` by unmarked text, as the decoder writes an edit: the new characters
    /// carry no mark, and a range that spanned the edit is split around it.
    pub fn splice(&mut self, from: usize, to: usize, replacement: &str) {
        let added: Vec<char> = replacement.chars().collect();
        self.attrs
            .splice(from..to, vec![Attrs::default(); added.len()]);
        self.chars.splice(from..to, added);
    }

    /// Set (`value` is the mark's value, `true` for a flag) or clear one mark on `[from, to)`.
    pub fn format(
        &mut self,
        from: usize,
        to: usize,
        mark: &str,
        value: Option<&str>,
    ) -> Result<()> {
        let index = kind(mark)?;
        require(from < to && to <= self.len())?;
        let id = match (index < FLAGS, value) {
            (_, None) => 0,
            (true, Some(_)) => 1,
            (false, Some(given)) => {
                require(valid_mark_value(mark, given))?;
                self.intern(given)
            }
        };
        for attrs in &mut self.attrs[from..to] {
            attrs.set(index, id);
        }
        Ok(())
    }

    /// Build from the runs of a `Y.Text`: each run's text and its marks.
    pub fn from_runs(runs: &[Run]) -> Result<Self> {
        let mut out = Self::default();
        for (piece, marks) in runs {
            let mut attrs = Attrs::default();
            for (name, value) in marks {
                let index = kind(name)?;
                let id = match (index < FLAGS, value) {
                    (true, None) => 1,
                    (false, Some(given)) => {
                        require(valid_mark_value(name, given))?;
                        out.intern(given)
                    }
                    _ => return Err(Invalid),
                };
                attrs.set(index, id);
            }
            for c in piece.chars() {
                out.chars.push(c);
                out.attrs.push(attrs);
            }
        }
        Ok(out)
    }
}

/// A `{"s","marks"}` value that is not rich text (a code block, a question): no marks.
pub fn plain_value(value: &str) -> Value {
    json!({"s": value, "marks": []})
}

pub fn empty_value() -> Value {
    plain_value("")
}

#[cfg(test)]
mod autolink_tests {
    use super::*;

    /// The shared cases the browser's `autolinks` runs too: `blocks-reference.py` writes them.
    #[test]
    fn autolinks_follow_the_shared_vectors() {
        let vectors: Value =
            serde_json::from_str(include_str!("../../../../contracts/vectors/blocks-v1.json"))
                .unwrap();
        let cases = vectors["autolink"].as_array().unwrap();
        assert!(cases.len() >= 20);
        for case in cases {
            let value = json!({"s": case["text"], "marks": case.get("marks").cloned().unwrap_or_else(|| json!([]))});
            let text = RichText::from_value(&value, true, 1 << 20).unwrap();
            let links: Vec<Value> = text
                .autolinks()
                .into_iter()
                .map(|(from, to, value)| json!({"from": from, "to": to, "value": value}))
                .collect();
            assert_eq!(Value::Array(links), case["links"], "{}", case["name"]);
        }
    }
}

#[cfg(test)]
mod projection_tests {
    use super::*;

    #[test]
    fn fast_path_matches_full_mark_reconstruction() {
        let bold = ("bold".to_string(), None);
        let link = ("link".to_string(), Some("https://example.com".to_string()));
        for runs in [
            vec![],
            vec![("plain 🐈\n".into(), vec![])],
            vec![("all bold".into(), vec![bold.clone()])],
            vec![
                ("🐈".into(), vec![]),
                ("marked".into(), vec![bold.clone(), link]),
                (" end".into(), vec![]),
            ],
        ] {
            let text = RichText::from_runs(&runs).unwrap();
            let prior = text.reconstruct_value();
            assert_eq!(text.to_value(), prior);
            assert_eq!(
                RichText::from_value(&prior, true, 128)
                    .unwrap()
                    .reconstruct_value(),
                prior
            );
            validate_value(&prior, true, 128).unwrap();
        }

        for malformed in [
            json!({"s": "bad\u{0000}", "marks": []}),
            json!({"s": "plain", "marks": [], "unexpected": true}),
            json!({"s": "plain", "marks": {}}),
        ] {
            assert!(validate_value(&malformed, true, 128).is_err());
        }
        assert!(validate_value(&plain_value("🐈"), true, 3).is_err());
    }
}

#[cfg(test)]
mod url_tests {
    use super::*;

    #[test]
    fn one_rule_admits_what_a_renderer_may_write_and_nothing_that_runs_or_leaks() {
        let id = "30000000-0000-4000-8000-00000000000a";
        let attachment = format!("colab-attachment:{id}");
        for ok in ["https://a.example/p.png", "colab-attachment:abcdef01"] {
            assert!(image_source(ok), "{ok}");
        }
        assert!(image_source(&attachment));
        for ok in [
            "https://a/f",
            "http://a/f",
            "mailto:a@b",
            "colab-attachment:abcdef01",
        ] {
            assert!(file_href(ok), "{ok}");
            assert!(
                valid_mark_value("link", ok) == (!ok.starts_with("colab")),
                "{ok}"
            );
        }
        for bad in [
            "javascript:alert(1)",
            "data:image/png;base64,AAAA",
            "http://a/p.png",
            "mailto:a@b",
            "/p.png",
            "p.png",
            "https://a/a b",
            "https://a/a\u{a0}b",
            "https://a/a\n",
            "https://",
            "HTTPS://a/p.png",
            "colab-attachment:ABCDEF01",
            "colab-attachment:abcdef0",
            "colab-attachment:",
            "",
        ] {
            assert!(!image_source(bad), "{bad:?}");
        }
        assert!(!file_href("javascript:alert(1)") && !file_href("ftp://a/f") && !file_href(""));
        assert!(!safe_url(
            &format!("https://{}", "a".repeat(2048)),
            &LINK_SCHEMES
        ));
        assert_eq!(attachment_token(&attachment), Some(id));
        assert_eq!(
            attachment_token("colab-attachment:abcdef01"),
            Some("abcdef01")
        );
        assert_eq!(attachment_token("https://a/b"), None);
    }
}
