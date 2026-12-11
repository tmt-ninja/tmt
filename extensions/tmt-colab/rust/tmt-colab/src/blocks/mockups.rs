//! A mockup block draws its `markup`, or each of its `screens` (#7449), in a frame, so the markup must
//! pass the page check as a page's source does: the mockups a batch adds, or whose markup it changes,
//! are checked with
//! `page_check::check` and refused when it has any finding. The markup is checked as the frame
//! draws it, pinned to the block's `system` and `lock` (`mockupSource` in the app's
//! `block-parts.ts`), so the design-system checks run too: for the built-in system, an unknown
//! component or prop, a stage with no height and an unknown token refuse the batch (#7244). The
//! parent admits it before the decoder is asked to prepare the batch (as it checks an HTML page's
//! source), so the isolated decoder and both folds take the stored value as it is.
use super::ops::Refusal;
use serde_json::Value;

/// The markups a mockup that is not deleted draws: its `markup`, or each of its `screens` (#7449).
fn markups(block: &Value) -> Vec<&str> {
    if block["type"] != "mockup" || block.get("deleted").is_some() {
        return Vec::new();
    }
    match block["props"]["screens"].as_array() {
        Some(screens) => screens
            .iter()
            .filter_map(|screen| screen["markup"].as_str())
            .collect(),
        None => block["props"]["markup"].as_str().into_iter().collect(),
    }
}

/// The frame's source: the markup with the block's pin written in (`pinContent` and `writePin` in
/// the app), or as it is when the pin is not a pin's grammar.
fn pinned(block: &Value, markup: &str) -> String {
    let system = block["props"].get("system").unwrap_or(&Value::Null);
    let system = if system.is_null() {
        Some("tmt-gui")
    } else {
        system.as_str()
    };
    let lock = match block["props"].get("lock") {
        None | Some(Value::Null) => Some(None),
        Some(Value::String(lock)) if lock == "follow" => Some(None),
        Some(Value::String(lock)) => Some(Some(lock.as_str())),
        Some(_) => None,
    };
    let content = system.zip(lock).map(|(system, lock)| match lock {
        None => system.to_owned(),
        Some(lock) => format!("{system}@{lock}"),
    });
    let Some(content) = content.filter(|content| {
        crate::export::standalone::parse_pin(content).is_some()
            && content.trim_matches(|c: char| c.is_whitespace() || c == '\u{feff}') == content
    }) else {
        return markup.to_owned();
    };
    let meta = format!("<meta name=\"tmt-ds\" content=\"{content}\">");
    // The first `<meta name="tmt-ds" content="...">` as written, in any case, is replaced.
    const OPEN: &str = "<meta name=\"tmt-ds\" content=\"";
    let lower = markup.to_ascii_lowercase();
    if let Some(start) = lower.find(OPEN)
        && let Some(end) = markup[start + OPEN.len()..].find('"')
        && markup[start + OPEN.len() + end + 1..].starts_with('>')
    {
        let close = start + OPEN.len() + end + 2;
        return format!("{}{meta}{}", &markup[..start], &markup[close..]);
    }
    format!("{meta}\n{markup}")
}

/// `Ok` when every new or changed mockup in `next` passes the page check.
pub fn check(before: &Value, next: &Value) -> Result<(), Refusal> {
    let Some(next) = next.as_object() else {
        return Ok(());
    };
    for (id, block) in next {
        let previous = before.get(id);
        // A markup the block already drew under the same pin was admitted then.
        let drawn: Vec<String> = previous
            .map(|previous| {
                markups(previous)
                    .into_iter()
                    .map(|source| pinned(previous, source))
                    .collect()
            })
            .unwrap_or_default();
        for source in markups(block) {
            let source = pinned(block, source);
            if drawn.contains(&source) {
                continue;
            }
            let report = crate::page_check::check(&source).map_err(|_| Refusal::Capacity)?;
            if !report.findings.is_empty() {
                return Err(Refusal::Markup);
            }
        }
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    fn page(markup: &str) -> Value {
        json!({"m": {"type": "mockup", "parent": "root", "pos": "V", "props": {"markup": markup}}})
    }

    #[test]
    fn clean_markup_passes_and_an_unchanged_mockup_is_not_rechecked() {
        assert_eq!(
            check(
                &json!({}),
                &page("<tmt-ui-card heading=\"A\"><p>Hi</p></tmt-ui-card>")
            ),
            Ok(())
        );
        // A stored mockup stays admitted when only something else changes.
        let bad = page("<tmt-question data-id=\"nope\" data-kind=\"single\"></tmt-question>");
        assert_eq!(check(&bad, &bad), Ok(()));
    }

    #[test]
    fn every_screen_is_checked_and_a_screen_drawn_before_is_not_rechecked() {
        let screens = |first: &str, second: &str| {
            json!({"m": {"type": "mockup", "parent": "root", "pos": "V", "props": {"screens": [
                {"markup": first, "label": "Desktop"},
                {"markup": second, "label": "Phone"},
            ]}}})
        };
        let bad = "<tmt-question data-id=\"nope\" data-kind=\"single\"></tmt-question>";
        assert_eq!(check(&json!({}), &screens("<p>a</p>", "<p>b</p>")), Ok(()));
        // A flagged markup on any screen refuses the batch (#7449).
        assert_eq!(
            check(&json!({}), &screens("<p>a</p>", bad)),
            Err(Refusal::Markup)
        );
        // A stored screen stays admitted when another screen changes.
        let stored = screens("<p>a</p>", bad);
        assert_eq!(check(&stored, &screens("<p>c</p>", bad)), Ok(()));
    }

    #[test]
    fn markup_the_page_check_flags_is_refused() {
        let bad = page("<tmt-question data-id=\"nope\" data-kind=\"single\"></tmt-question>");
        assert_eq!(check(&json!({}), &bad), Err(Refusal::Markup));
        // Changing a stored mockup to flagged markup is refused too.
        assert_eq!(check(&page("<p>ok</p>"), &bad), Err(Refusal::Markup));
    }

    #[test]
    fn the_design_system_checks_run_on_the_pinned_markup() {
        // A stage with no height, an unknown token, a tag of no system and an invalid prop, each
        // drawn under the block's default tmt-gui pin (#7244).
        for markup in [
            "<div data-tmt-ds-scope style=\"width:390px\"><tmt-ui-button>Save</tmt-ui-button></div>",
            "<div style=\"background:var(--tmt-ui-surface-raised,#fff)\">Hi</div>",
            "<tmt-card>Hi</tmt-card>",
            "<tmt-ui-button variant=\"loud\">Save</tmt-ui-button>",
        ] {
            assert_eq!(
                check(&json!({}), &page(markup)),
                Err(Refusal::Markup),
                "{markup}"
            );
        }
        let sized = "<div data-tmt-ds-scope style=\"width:390px;height:844px\"><tmt-ui-button>Save</tmt-ui-button></div>";
        assert_eq!(check(&json!({}), &page(sized)), Ok(()));
        // A pin in the markup gives way to the block's, as the frame's source does.
        let own = format!(
            "<META name=\"tmt-ds\" content=\"tmt-gui@9.9.9#sha256-{}\">{sized}",
            "0".repeat(64)
        );
        assert_eq!(check(&json!({}), &page(&own)), Ok(()));
        // Another system's markup is checked only when it is drawn: its release is not here.
        let mut other = page("<acme-button>Hi</acme-button>");
        other["m"]["props"]["system"] = json!("acme");
        assert_eq!(check(&json!({}), &other), Ok(()));
        // Changing only the system checks the stored markup again.
        let mut moved = other.clone();
        moved["m"]["props"]["system"] = json!("tmt-gui");
        assert_eq!(check(&other, &moved), Err(Refusal::Markup));
    }
}
