//! Advice about a page, not findings about its markup: a hint never ignores a block, never makes
//! `--strict` refuse and never changes an exit code. It has a stable code and a sentence the command
//! words; the shape is `{code, message}`, so later codes fit the same array.

use super::tree::Tree;

/// A source that contains any of these, ignoring ASCII case, uses the design system. A plain text
/// test with no parsing: the renderer frame makes the same one to paint the page, the exports carry
/// the design system for it, and `vectors/design-marker-v1.json` pins the frame's, the browser
/// export's and this one.
const DESIGN_MARKERS: [&str; 3] = ["tmt-ui-", "<tmt-icon", "tmt-starter"];

/// The custom properties the earlier starter (before the design system) declared; pages made from it
/// still carry them.
const EARLIER_STARTER: [&str; 2] = ["--ink:", "--paper:"];

/// One piece of advice about a page.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Hint {
    pub code: &'static str,
}

/// Whether `source` uses the design system: it contains `tmt-ui-`, `<tmt-icon` or `tmt-starter`,
/// ignoring ASCII case.
#[must_use]
pub fn uses_design(source: &str) -> bool {
    let lower = source.to_ascii_lowercase();
    DESIGN_MARKERS.iter().any(|marker| lower.contains(marker))
}

/// The page carries the starter: the design system's markers, or the earlier starter's properties.
fn carries_starter(source: &str) -> bool {
    let lower = source.to_ascii_lowercase();
    uses_design(source)
        || EARLIER_STARTER
            .iter()
            .all(|property| lower.contains(property))
}

/// The page has CSS of its own, a `<style>` element or a `style` attribute.
fn styles_itself(tree: &Tree) -> bool {
    tree.elements()
        .into_iter()
        .any(|id| tree.name(id) == "style" || tree.attr(id, "style").is_some())
}

/// Text that ends in a question mark (ASCII or full width), past trailing whitespace: what a
/// paragraph or list item addressed to the reader ends in when it asks them something (#7452).
#[must_use]
pub fn asks_in_prose(text: &str) -> bool {
    text.trim_end().ends_with(['?', '\u{ff1f}'])
}

/// A paragraph or list item of the page's own prose that ends in a question mark: outside a
/// question, a quoted or preformatted passage and anything the page hides.
fn prose_question(tree: &Tree) -> bool {
    tree.elements().into_iter().any(|id| {
        matches!(tree.name(id), "p" | "li")
            && !tree.excluded(id)
            && tree
                .closest(
                    id,
                    &[
                        "tmt-question",
                        "tmt-questions",
                        "blockquote",
                        "pre",
                        "code",
                        "template",
                    ],
                )
                .is_none()
            && !tree.ancestors(id).any(|ancestor| tree.excluded(ancestor))
            && asks_in_prose(&tree.visible_text_of(id))
    })
}

/// The hints for `source`, in a stable order.
pub(super) fn of(source: &str, tree: &Tree) -> Vec<Hint> {
    let mut hints = Vec::new();
    // Hand-styled pages that bypass both the starter and the design system. A bare page has nothing
    // to nudge toward, and a page that carries either is where it should be.
    if styles_itself(tree) && !carries_starter(source) {
        hints.push(Hint {
            code: "own-style-only",
        });
    }
    // A question in prose has no answer path: nothing reaches its writer (#7452). Advice only.
    if prose_question(tree) {
        hints.push(Hint {
            code: "prose-question",
        });
    }
    hints
}

#[cfg(test)]
mod tests {
    use super::*;

    fn hints(source: &str) -> Vec<&'static str> {
        let Ok(tree) = Tree::parse(source) else {
            panic!("the source nests too deep");
        };
        of(source, &tree).iter().map(|hint| hint.code).collect()
    }

    #[test]
    fn a_page_with_its_own_css_and_no_starter_is_hinted() {
        assert_eq!(
            hints("<style>p{color:red}</style><p>Hi</p>"),
            ["own-style-only"]
        );
        assert_eq!(hints("<p style=\"color:red\">Hi</p>"), ["own-style-only"]);
    }

    #[test]
    fn a_bare_page_a_design_page_and_an_earlier_starter_page_are_not() {
        assert!(hints("<p>Hi</p>").is_empty());
        assert!(
            hints("<style>p{color:red}</style><section class=\"tmt-ui-card\">Hi</section>")
                .is_empty()
        );
        assert!(hints("<style>@layer tmt-starter{p{margin:0}}</style><p>Hi</p>").is_empty());
        assert!(hints("<style>:root{--ink:#000;--paper:#fff}</style><p>Hi</p>").is_empty());
        // One earlier-starter property alone is not the starter.
        assert_eq!(
            hints("<style>:root{--ink:#000}</style><p>Hi</p>"),
            ["own-style-only"]
        );
    }

    #[test]
    fn tailwind_utility_classes_raise_no_hint_and_no_finding() {
        // Every page compiles Tailwind's utilities (#6077): classes are how a page lays itself out.
        let source = "<div class=\"flex gap-2 p-4 text-secondary bg-sheet border border-rule rounded\"><section class=\"tmt-ui-card\">Hi</section><p class=\"grid grid-cols-2 md:grid-cols-3\">x</p></div>";
        assert!(hints(source).is_empty());
        assert!(hints("<p class=\"p-4 text-secondary\">Hi</p>").is_empty());
        let report = super::super::check(source).unwrap();
        assert!(report.findings.is_empty(), "{:?}", report.findings);
    }

    #[test]
    fn a_paragraph_or_list_item_that_asks_in_prose_is_hinted_once() {
        assert_eq!(
            hints("<p>Which layout should ship?</p><ul><li>Grid or list?</li></ul>"),
            ["prose-question"]
        );
        assert_eq!(hints("<ul><li>要哪一個？ </li></ul>"), ["prose-question"]);
        assert_eq!(
            hints("<li><p>Should we <b>ship</b> it?</p></li>"),
            ["prose-question"]
        );
    }

    #[test]
    fn a_question_quoted_preformatted_hidden_or_mid_sentence_is_not() {
        for source in [
            "<p>Ship it. Why? Because it passed.</p>",
            "<h2>What changed?</h2>",
            "<blockquote><p>Why not?</p></blockquote>",
            "<pre>Why not?</pre>",
            "<p hidden>Why not?</p>",
            "<div hidden><p>Why not?</p></div>",
            "<tmt-question data-id=\"10000000-0000-4000-8000-000000000001\" data-kind=\"short\"><p data-question>Which one?</p></tmt-question>",
        ] {
            assert!(hints(source).is_empty(), "{source}");
        }
    }

    #[test]
    fn the_markers_are_read_as_text_in_any_case() {
        assert!(uses_design("<P CLASS=\"TMT-UI-CARD\">x</P>"));
        assert!(uses_design("<!-- tmt-starter -->"));
        assert!(!uses_design("<p class=\"tmt-uix\">x</p>"));
    }
}
