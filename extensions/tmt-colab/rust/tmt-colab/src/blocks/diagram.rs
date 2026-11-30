//! The native writer's drawability pre-check. Keep its decisions in parity with
//! `admitDiagram` in the browser; Mermaid owns actual parsing and layout.

const SOURCE_BYTES: usize = 16 * 1024;

pub const CODES: [&str; 5] = [
    "diagram-empty",
    "diagram-kind",
    "diagram-size",
    "diagram-directive",
    "diagram-lines",
];

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct Finding {
    pub code: &'static str,
    pub line: usize,
    pub limit: Option<usize>,
}

#[derive(Clone, Copy, PartialEq, Eq)]
enum Kind {
    Flowchart,
    Sequence,
    State,
    Gantt,
    Class,
}

impl Kind {
    fn from_first_line(line: &str) -> Option<Self> {
        match line.split(js_space).next()? {
            "flowchart" | "graph" => Some(Self::Flowchart),
            "sequenceDiagram" => Some(Self::Sequence),
            "stateDiagram" | "stateDiagram-v2" => Some(Self::State),
            "gantt" => Some(Self::Gantt),
            "classDiagram" | "classDiagram-v2" => Some(Self::Class),
            _ => None,
        }
    }

    const fn line_limit(self) -> Option<usize> {
        match self {
            Self::Flowchart => None,
            Self::Sequence | Self::Gantt => Some(400),
            Self::State | Self::Class => Some(300),
        }
    }

    fn strips_style(self, line: &str) -> bool {
        let Some((word, _)) = line.split_once(js_space) else {
            return false;
        };
        let choices: &[&str] = match self {
            Self::Flowchart => return false, // The browser leaves flowchart line work to Mermaid.
            Self::Sequence => &["link", "links", "properties", "details"],
            Self::State => &["classDef", "class", "style", "click"],
            Self::Gantt => &["click", "tickInterval", "todayMarker", "excludes"],
            Self::Class => &["style", "classDef", "cssClass", "click", "link", "callback"],
        };
        choices.iter().any(|keyword| {
            if self == Self::Class {
                word == *keyword
            } else {
                word.eq_ignore_ascii_case(keyword)
            }
        })
    }
}

// The JS trim/regexp whitespace set keeps the two admission ports aligned even on Unicode edges.
fn js_space(c: char) -> bool {
    matches!(c, '\t'..='\r' | ' ' | '\u{a0}' | '\u{1680}' | '\u{2000}'..='\u{200a}' |
        '\u{2028}' | '\u{2029}' | '\u{202f}' | '\u{205f}' | '\u{3000}' | '\u{feff}')
}

fn draws(line: &str) -> bool {
    !line.is_empty() && !line.starts_with("%%")
}

fn without_classes(line: &str) -> String {
    let mut kept = String::with_capacity(line.len());
    let mut rest = line;
    while let Some((before, after)) = rest.split_once(":::") {
        kept.push_str(before);
        let name = after
            .bytes()
            .take_while(|byte| byte.is_ascii_alphanumeric() || matches!(byte, b'_' | b'-'))
            .count();
        if name == 0 {
            // Keep one colon and reconsider the rest for overlapping triples.
            kept.push(':');
            rest = &rest[before.len() + 1..];
        } else {
            rest = &after[name..];
        }
    }
    kept.push_str(rest);
    kept
}

fn line_at(source: &str, index: usize) -> usize {
    source
        .bytes()
        .take(index)
        .filter(|byte| *byte == b'\n')
        .count()
        + 1
}

pub fn check(source: &str) -> Option<Finding> {
    let finding = |code, line, limit| Some(Finding { code, line, limit });
    if source.len() > SOURCE_BYTES {
        return finding(
            "diagram-size",
            line_at(source, SOURCE_BYTES),
            Some(SOURCE_BYTES),
        );
    }
    if let Some(index) = source.find("%%{") {
        return finding("diagram-directive", line_at(source, index), None);
    }
    let lines = || {
        source
            .split('\n')
            .map(|line| line.trim_start_matches(js_space))
            .enumerate()
    };
    let Some((first_line, first)) = lines().find(|(_, line)| draws(line)) else {
        return finding("diagram-empty", 1, None);
    };
    let Some(kind) = Kind::from_first_line(first) else {
        return finding("diagram-kind", first_line + 1, None);
    };
    let limit = kind.line_limit()?;
    lines()
        .filter(|(_, line)| {
            if !draws(line) || kind.strips_style(line) {
                return false;
            }
            if kind == Kind::Sequence || !line.contains(":::") {
                return true;
            }
            draws(without_classes(line).trim_matches(js_space))
        })
        .nth(limit)
        .and_then(|(index, _)| finding("diagram-lines", index + 1, Some(limit)))
}

pub fn message(code: &str, limit: Option<usize>) -> Option<String> {
    Some(match code {
        "diagram-empty" => "Not drawable by Colab: supply a diagram kind and source.".into(),
        "diagram-kind" => {
            "Not drawable by Colab: use flowchart, sequence, state, Gantt, or class.".into()
        }
        "diagram-size" => {
            format!("Not drawable by Colab: keep the source within {SOURCE_BYTES} UTF-8 bytes.")
        }
        "diagram-directive" => "Not drawable by Colab: remove the Mermaid directive.".into(),
        "diagram-lines" => match limit {
            Some(limit) => format!("Not drawable by Colab: keep at most {limit} drawing lines."),
            None => {
                "Not drawable by Colab: the source exceeds its diagram kind's drawing line limit."
                    .into()
            }
        },
        _ => return None,
    })
}
