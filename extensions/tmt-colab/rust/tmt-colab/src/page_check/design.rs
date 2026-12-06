//! Validate component markup against the same generated release used by the page frame.
use std::sync::LazyLock;

use serde_json::Value;

use super::{
    Finding, Report, Severity,
    tree::{Id, Tree},
};
use crate::design_bundle::BUILT_IN_BUNDLE;

static TEXTS: LazyLock<Value> = LazyLock::new(|| {
    serde_json::from_str(include_str!(
        "../../../../../../design/systems/finding-texts.json"
    ))
    .expect("design finding texts")
});

// Substitute only in the template: an attribute value may itself contain a placeholder.
fn fill(mut template: &str, fields: &[(&str, &str)]) -> String {
    let mut result = String::new();
    while let Some((before, rest)) = template.split_once('{') {
        let Some((name, after)) = rest.split_once('}') else {
            break;
        };
        result.push_str(before);
        if let Some((_, value)) = fields.iter().find(|(key, _)| *key == name) {
            result.push_str(value);
        } else {
            result.push('{');
            result.push_str(name);
            result.push('}');
        }
        template = after;
    }
    result.push_str(template);
    result
}

pub fn design_message(code: &str, tag: &str) -> Option<String> {
    Some(fill(
        TEXTS["codes"][code]["message"].as_str()?,
        &[("tag", tag)],
    ))
}

fn fix(code: &str, variant: &str, fields: &[(&str, &str)]) -> String {
    fill(
        TEXTS["codes"][code]["fix"][variant]
            .as_str()
            .unwrap_or("Check the component definition with tmt colab design show."),
        fields,
    )
}

static RELEASE: LazyLock<Value> =
    LazyLock::new(|| serde_json::from_str(BUILT_IN_BUNDLE).expect("generated design release"));
static PAGE_ELEMENTS: LazyLock<Vec<String>> = LazyLock::new(|| {
    #[derive(serde::Deserialize)]
    struct Host {
        elements: Vec<String>,
    }
    serde_json::from_str::<Host>(include_str!(
        "../../../../contracts/vectors/page-elements-v1.json"
    ))
    .expect("Colab page elements")
    .elements
});

#[derive(serde::Deserialize)]
struct SharedAttributes {
    names: Vec<String>,
    prefixes: Vec<String>,
}

impl SharedAttributes {
    fn accepts(&self, attribute: &str) -> bool {
        self.names.iter().any(|name| attribute == name)
            || self.prefixes.iter().any(|prefix| {
                attribute
                    .strip_prefix(prefix)
                    .is_some_and(|suffix| !suffix.is_empty())
            })
    }
}

static SHARED: LazyLock<SharedAttributes> = LazyLock::new(|| {
    serde_json::from_str(include_str!(
        "../../../../../../design/systems/shared-attributes.json"
    ))
    .expect("design system shared attributes")
});

/// Suggest a unique nearest name (a component's tag or a token) within two single-character edits.
fn nearest<'a>(
    tag: &str,
    prefix: &str,
    candidates: impl IntoIterator<Item = &'a str>,
) -> Option<&'a str> {
    let name = tag.strip_prefix(prefix)?;
    if !name.is_ascii() || name.len() > 64 {
        return None;
    }
    let mut best = 3;
    let mut suggestion = None;
    for candidate in candidates {
        let Some(other) = candidate.strip_prefix(prefix) else {
            continue;
        };
        if name.len().abs_diff(other.len()) > 2 {
            continue;
        }
        let mut row: Vec<usize> = (0..=other.len()).collect();
        for (i, a) in name.bytes().enumerate() {
            let mut diagonal = row[0];
            row[0] = i + 1;
            for (j, b) in other.bytes().enumerate() {
                let previous = row[j + 1];
                row[j + 1] = (diagonal + usize::from(a != b))
                    .min(previous + 1)
                    .min(row[j] + 1);
                diagonal = previous;
            }
        }
        let distance = row[other.len()];
        if distance < best {
            best = distance;
            suggestion = Some(candidate);
        } else if distance == best {
            suggestion = None;
        }
    }
    suggestion
}

pub(super) fn check(tree: &Tree, elements: &[(Id, usize)], report: &mut Report) {
    let mut pins = elements
        .iter()
        .copied()
        .filter(|&(id, _)| tree.name(id) == "meta" && tree.attr(id, "name") == Some("tmt-ds"));
    let Some((pin, ordinal)) = pins.next() else {
        return;
    };
    let mut warn = |id, ordinal, code, fix| {
        report.findings.push(Finding {
            element: tree.name(id).to_owned(),
            ordinal,
            id: tree.attr(id, "data-id").map(str::to_owned),
            questions_skipped: None,
            line: tree.line(id),
            severity: Severity::Warning,
            code,
            fix: Some(fix),
        })
    };
    for (extra, ordinal) in pins {
        warn(
            extra,
            ordinal,
            "multiple-ds-pins",
            "Keep one tmt-ds meta element for this page.".to_owned(),
        );
    }
    let content = tree.attr(pin, "content").unwrap_or_default().trim();
    let (system, lock) = content
        .split_once('@')
        .map_or((content, None), |(s, l)| (s, Some(l)));
    if system != RELEASE["system"].as_str().unwrap() {
        return;
    }
    if let Some(lock) = lock {
        let shipped = format!(
            "{}#{}",
            RELEASE["version"].as_str().unwrap(),
            RELEASE["hash"].as_str().unwrap()
        );
        if lock != shipped {
            warn(
                pin,
                ordinal,
                "unknown-ds-release",
                fix("unknown-ds-release", "lock", &[("system", system)]),
            );
            return;
        }
    }
    components(tree, elements, &RELEASE, system, &mut warn);
    stages_and_tokens(tree, elements, &RELEASE, system, &mut warn);
}

pub fn space_findings(source: &str, system: &str, bundle: &Value) -> Vec<Finding> {
    let Ok(tree) = Tree::parse(source) else {
        return Vec::new();
    };
    let mut counts = std::collections::HashMap::new();
    let elements = tree
        .elements()
        .into_iter()
        .map(|id| {
            let ordinal = counts.entry(tree.name(id)).or_insert(0);
            *ordinal += 1;
            (id, *ordinal)
        })
        .collect::<Vec<_>>();
    let mut findings = Vec::new();
    let mut warn = |id, ordinal, code, fix| {
        findings.push(Finding {
            element: tree.name(id).to_owned(),
            ordinal,
            id: tree.attr(id, "data-id").map(str::to_owned),
            questions_skipped: None,
            line: tree.line(id),
            severity: Severity::Warning,
            code,
            fix: Some(fix),
        })
    };
    components(&tree, &elements, bundle, system, &mut warn);
    stages_and_tokens(&tree, &elements, bundle, system, &mut warn);
    findings
}

/// The properties that give a stage a block size of its own.
const STAGE_SIZES: [&str; 5] = [
    "height",
    "block-size",
    "min-height",
    "min-block-size",
    "aspect-ratio",
];

/// Values that leave a stage with no size of its own (#7287).
const NO_SIZE: [&str; 7] = [
    "",
    "auto",
    "initial",
    "inherit",
    "unset",
    "revert",
    "revert-layer",
];

/// Whether some declarations (a `style` attribute or a rule's body) give an element a block size:
/// a size property with a real value. `sizesItself` in compiler.mjs is the same rule.
fn sizes_itself(style: &str) -> bool {
    style.split(';').any(|declaration| {
        declaration.split_once(':').is_some_and(|(name, value)| {
            STAGE_SIZES.contains(&name.trim().to_ascii_lowercase().as_str()) && {
                let value = value.trim().to_ascii_lowercase();
                let value = value
                    .strip_suffix("important")
                    .and_then(|rest| rest.trim_end().strip_suffix('!'))
                    .unwrap_or(&value);
                !NO_SIZE.contains(&value.trim())
            }
        })
    })
}

/// The `.class` and `#id` selectors the page's own `<style>` rules size (#7287): a rule's selector
/// list entry must be exactly one class or one ID. `sizedSelectors` in compiler.mjs; like its
/// pattern, a rule is the text after one brace and up to the next opening brace, then a body
/// holding no brace.
fn sized_selectors(tree: &Tree, elements: &[(Id, usize)]) -> std::collections::HashSet<String> {
    let mut sized = std::collections::HashSet::new();
    for &(id, _) in elements {
        if tree.name(id) != "style" {
            continue;
        }
        let css = without_comments(&tree.text(id));
        let mut start = 0;
        let mut at = 0;
        while let Some(offset) = css[at..].find(['{', '}']) {
            let brace = at + offset;
            if css.as_bytes()[brace] == b'}' {
                start = brace + 1;
                at = brace + 1;
                continue;
            }
            let after = brace + 1;
            match css[after..].find(['{', '}']).map(|offset| after + offset) {
                Some(end) if css.as_bytes()[end] == b'}' => {
                    if sizes_itself(&css[after..end]) {
                        sized.extend(
                            css[start..brace]
                                .split(',')
                                .map(str::trim)
                                .filter(|selector| simple_selector(selector))
                                .map(str::to_owned),
                        );
                    }
                    start = end + 1;
                    at = end + 1;
                }
                _ => {
                    start = after;
                    at = after;
                }
            }
        }
    }
    sized
}

/// CSS with its `/* ... */` comments taken out; an unclosed one stays, as the JS pattern leaves it.
fn without_comments(css: &str) -> String {
    let mut out = String::with_capacity(css.len());
    let mut rest = css;
    while let Some(open) = rest.find("/*") {
        let Some(close) = rest[open + 2..].find("*/") else {
            break;
        };
        out.push_str(&rest[..open]);
        rest = &rest[open + 2 + close + 2..];
    }
    out.push_str(rest);
    out
}

/// Exactly one class or one ID: `.name` or `#name`, a name that starts with a letter, `_` or `-`.
fn simple_selector(selector: &str) -> bool {
    let mut chars = selector.chars();
    matches!(chars.next(), Some('.' | '#'))
        && chars
            .next()
            .is_some_and(|c| c.is_ascii_alphabetic() || c == '_' || c == '-')
        && chars.all(|c| c.is_ascii_alphanumeric() || c == '_' || c == '-')
}

const TOKEN: &str = "--tmt-ui-";

/// The `--tmt-ui-*` properties in some CSS, each as written, in order.
fn token_names(css: &str) -> impl Iterator<Item = &str> {
    css.match_indices(TOKEN).map(|(start, _)| {
        let end = css[start + TOKEN.len()..]
            .find(|c: char| !(c.is_ascii_alphanumeric() || c == '-' || c == '_'))
            .map_or(css.len(), |at| start + TOKEN.len() + at);
        &css[start..end]
    })
}

/// The `--tmt-ui-*` properties some CSS reads with `var()`, each once, in order.
fn token_reads(css: &str) -> Vec<&str> {
    let mut reads = Vec::new();
    for (at, _) in css.match_indices("var(") {
        let rest = css[at + 4..].trim_start();
        if let Some(name) = rest
            .starts_with(TOKEN)
            .then(|| token_names(rest).next())
            .flatten()
            && !reads.contains(&name)
        {
            reads.push(name);
        }
    }
    reads
}

/// Every `--tmt-ui-*` property a release's CSS defines or reads: the tokens a page may read
/// (`releaseTokens` in compiler.mjs), sorted.
pub fn release_tokens(bundle: &Value) -> std::collections::BTreeSet<&str> {
    std::iter::once(bundle["tokensCss"].as_str().unwrap_or_default())
        .chain(
            bundle["components"]
                .as_array()
                .into_iter()
                .flatten()
                .filter_map(|component| component["css"].as_str()),
        )
        .flat_map(token_names)
        .collect()
}

/// What draws nothing or paints the wrong theme (#7244), as the frame's check finds it
/// (`checkElements` in compiler.mjs): a `data-tmt-ds-scope` stage is a size container, so one whose
/// own style sets no height collapses to nothing; and a `--tmt-ui-*` property the release never
/// names falls back to whatever the author wrote after it.
fn stages_and_tokens(
    tree: &Tree,
    elements: &[(Id, usize)],
    bundle: &Value,
    system: &str,
    warn: &mut impl FnMut(Id, usize, &'static str, String),
) {
    let tokens = release_tokens(bundle);
    let sized = sized_selectors(tree, elements);
    for &(id, ordinal) in elements {
        let tag = tree.name(id);
        if tree.attr(id, "data-tmt-ds-scope").is_some()
            && !sizes_itself(tree.attr(id, "style").unwrap_or_default())
            && !tree
                .attr(id, "class")
                .unwrap_or_default()
                .split_ascii_whitespace()
                .any(|name| sized.contains(&format!(".{name}")))
            && !tree
                .attr(id, "id")
                .is_some_and(|value| !value.is_empty() && sized.contains(&format!("#{value}")))
        {
            warn(
                id,
                ordinal,
                "ds-scope-unsized",
                fix("ds-scope-unsized", "list", &[("tag", tag)]),
            );
        }
        // A system whose CSS names no `--tmt-ui-*` property has no such tokens to check against.
        if tokens.is_empty() {
            continue;
        }
        let css = format!(
            "{}\n{}",
            tree.attr(id, "style").unwrap_or_default(),
            if tag == "style" {
                tree.text(id)
            } else {
                String::new()
            }
        );
        for token in token_reads(&css) {
            if tokens.contains(token) {
                continue;
            }
            let fields = [("tag", tag), ("token", token), ("system", system)];
            warn(
                id,
                ordinal,
                "unknown-ds-token",
                nearest(token, TOKEN, tokens.iter().copied()).map_or_else(
                    || fix("unknown-ds-token", "list", &fields),
                    |near| {
                        fix(
                            "unknown-ds-token",
                            "near",
                            &[("tag", tag), ("token", token), ("near", near)],
                        )
                    },
                ),
            );
        }
    }
}

fn components(
    tree: &Tree,
    elements: &[(Id, usize)],
    bundle: &Value,
    system: &str,
    warn: &mut impl FnMut(Id, usize, &'static str, String),
) {
    let prefix = format!("{}-", bundle["prefix"].as_str().unwrap());
    for &(id, ordinal) in elements {
        let tag = tree.name(id);
        if !tag.contains('-') || PAGE_ELEMENTS.iter().any(|own| own == tag) {
            continue;
        }
        let Some(component) = bundle["components"]
            .as_array()
            .unwrap()
            .iter()
            .find(|item| item["tag"] == tag)
        else {
            let code = if tag.starts_with(&prefix) {
                "unknown-ds-component"
            } else {
                "ds-prefix-mismatch"
            };
            warn(
                id,
                ordinal,
                code,
                nearest(
                    tag,
                    &prefix,
                    bundle["components"]
                        .as_array()
                        .unwrap()
                        .iter()
                        .filter_map(|component| component["tag"].as_str()),
                )
                .map_or_else(
                    || fix(code, "list", &[("tag", tag), ("system", system)]),
                    |near| fix(code, "near", &[("near", near)]),
                ),
            );
            continue;
        };
        for name in tree.attr_names(id) {
            let Some(prop) = component["props"].get(name) else {
                if !SHARED.accepts(name) {
                    warn(
                        id,
                        ordinal,
                        "invalid-ds-prop",
                        fix(
                            "invalid-ds-prop",
                            "unknown",
                            &[("prop", name), ("tag", tag), ("system", system)],
                        ),
                    );
                }
                continue;
            };
            let value = tree.attr(id, name).unwrap_or_default();
            if let Some(values) = prop["enum"].as_array() {
                if !values.iter().any(|item| item == value) {
                    let accepted = values
                        .iter()
                        .filter_map(Value::as_str)
                        .collect::<Vec<_>>()
                        .join(", ");
                    warn(
                        id,
                        ordinal,
                        "invalid-ds-prop",
                        fix(
                            "invalid-ds-prop",
                            "allowed",
                            &[
                                ("tag", tag),
                                ("prop", name),
                                ("value", value),
                                ("allowed", &accepted),
                            ],
                        ),
                    );
                }
            } else if prop["type"] == "boolean" && !value.is_empty() && value != name {
                warn(
                    id,
                    ordinal,
                    "invalid-ds-prop",
                    fix(
                        "invalid-ds-prop",
                        "boolean",
                        &[("tag", tag), ("prop", name), ("value", value)],
                    ),
                );
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn unknown_and_unclosed_placeholders_remain_visible() {
        assert_eq!(
            fill("{future}/{tag}/{tail", &[("tag", "button")]),
            "{future}/button/{tail"
        );
    }

    #[test]
    fn shared_templates_use_only_fields_supplied_by_their_callers() {
        assert_eq!(
            fix("invalid-ds-prop", "missing", &[]),
            "Check the component definition with tmt colab design show."
        );
        for (code, entry) in TEXTS["codes"].as_object().unwrap() {
            let message = design_message(code, "sample").unwrap();
            assert!(!message.contains(['{', '}']), "{code}: {message}");
            for variant in entry["fix"].as_object().unwrap().keys() {
                let names: &[&str] = match (code.as_str(), variant.as_str()) {
                    ("unknown-ds-release", "lock") => &["system"],
                    ("ds-prefix-mismatch" | "unknown-ds-component", "list") => &["tag", "system"],
                    ("ds-prefix-mismatch" | "unknown-ds-component", "near") => &["near"],
                    ("invalid-ds-prop", "unknown") => &["prop", "tag", "system"],
                    ("invalid-ds-prop", "allowed") => &["tag", "prop", "value", "allowed"],
                    ("invalid-ds-prop", "boolean") => &["tag", "prop", "value"],
                    ("ds-scope-unsized", "list") => &["tag"],
                    ("unknown-ds-token", "list") => &["tag", "token", "system"],
                    ("unknown-ds-token", "near") => &["tag", "token", "near"],
                    _ => panic!("Check the caller fields for {code}/{variant}"),
                };
                let fields: Vec<_> = names.iter().map(|&name| (name, "sample")).collect();
                let rendered = fix(code, variant, &fields);
                assert!(
                    !rendered.contains(['{', '}']),
                    "{code}/{variant}: {rendered}"
                );
            }
        }
    }
    #[test]
    fn nearest_tag_matches_the_frame_vectors() {
        let cases: Vec<Value> = serde_json::from_str(include_str!(
            "../../../../contracts/vectors/design-nearest-tag-v1.json"
        ))
        .unwrap();
        for case in cases {
            let tags = case["tags"].as_array().unwrap().iter();
            assert_eq!(
                nearest(
                    case["tag"].as_str().unwrap(),
                    case["prefix"].as_str().unwrap(),
                    tags.map(|tag| tag.as_str().unwrap())
                ),
                case["near"].as_str(),
                "{case}"
            );
        }
    }
    #[test]
    fn typo_and_enum_repairs_name_the_component_and_rejected_value() {
        let report = crate::page_check::check(r#"<meta name="tmt-ds" content="tmt-gui"><tmt-ui-buton></tmt-ui-buton><tmt-ui-button variant="garbage"></tmt-ui-button><tmt-ui-completely-unrelated></tmt-ui-completely-unrelated>"#).unwrap();
        assert_eq!(report.findings.len(), 3);
        assert_eq!(
            report.findings[0].fix.as_deref(),
            Some("Did you mean <tmt-ui-button>?")
        );
        let repair = report.findings[1].fix.as_deref().unwrap();
        assert!(repair.contains("variant=\"garbage\""));
        assert!(repair.contains("default, outline, secondary, ghost, destructive, link"));
        assert!(
            !report.findings[2]
                .fix
                .as_deref()
                .unwrap()
                .contains("Did you mean")
        );
    }

    #[test]
    fn rejected_attribute_value_is_inserted_verbatim() {
        let report = crate::page_check::check(r#"<meta name="tmt-ds" content="tmt-gui"><tmt-ui-button variant='{allowed}"'></tmt-ui-button>"#).unwrap();
        let fix = report.findings[0].fix.as_deref().unwrap();
        assert!(fix.contains(r#"variant="{allowed}""."#), "{fix}");
    }

    #[test]
    fn duplicate_meta_and_unavailable_lock_name_the_line_and_recovery() {
        for (second, code) in [
            (
                "<meta name=tmt-ds content=tmt-gui>\n<meta name=tmt-ds content=tmt-gui>",
                "multiple-ds-pins",
            ),
            (
                "<p>Title</p>\n<meta name=tmt-ds content=tmt-gui@9.9.9#bad>",
                "unknown-ds-release",
            ),
        ] {
            let report = crate::page_check::check(second).unwrap();
            assert_eq!(report.findings.len(), 1);
            let finding = &report.findings[0];
            assert_eq!((finding.line, finding.code), (2, code));
            assert!(finding.fix.is_some());
        }
    }

    #[test]
    fn component_cases_match_the_frame() {
        let cases: Vec<Value> = serde_json::from_str(include_str!(
            "../../../../contracts/vectors/design-component-check-v1.json"
        ))
        .unwrap();
        for case in cases {
            let tag = case["tag"].as_str().unwrap();
            let attrs = case["attrs"]
                .as_object()
                .unwrap()
                .iter()
                .map(|(name, value)| format!(" {name}=\"{}\"", value.as_str().unwrap()))
                .collect::<String>();
            let text = case["text"].as_str().unwrap_or_default();
            // The page's own `<style>`, when the case has one, goes on the line before (#7287).
            let style = case["style"].as_str();
            let source = format!(
                "<meta name=\"tmt-ds\" content=\"tmt-gui\">\n{}<{tag}{attrs}>{text}</{tag}>",
                style.map_or(String::new(), |css| format!("<style>{css}</style>\n"))
            );
            let report = crate::page_check::check(&source).unwrap();
            let codes = report
                .findings
                .iter()
                .map(|finding| {
                    assert_eq!(finding.line, if style.is_some() { 3 } else { 2 });
                    finding.code
                })
                .collect::<Vec<_>>();
            assert_eq!(serde_json::json!(codes), case["codes"], "{source}");
        }
    }
}
