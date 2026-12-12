//! Manual page state and the progress derived from a page's direct sub-pages.
use serde::{Deserialize, Serialize};
use std::collections::BTreeSet;

/// Validate an explicit state change before any publication is prepared.
pub(crate) fn validate_action(action: &str, body: &serde_json::Value) -> crate::closed::Result<()> {
    crate::closed::require(action == "page.state")?;
    crate::closed::keys(body, &["state"], &[])?;
    crate::closed::require(crate::decoder::valid_page_state(&body["state"]))
}

/// A rename (#6709): the new title under the sub-page title grammar (trimmed, non-empty, inert,
/// within the page title bound), which `page_titles` and every baseline accept.
pub(crate) fn validate_title<'a>(
    action: &str,
    body: &'a serde_json::Value,
) -> crate::closed::Result<&'a str> {
    crate::closed::require(action == "page.title")?;
    crate::closed::keys(body, &["title"], &[])?;
    let title = crate::subpage_create::title(&body["title"])?;
    // Stored exactly as sent: a title with outer spaces is refused, not silently changed.
    crate::closed::require(title.len() == body["title"].as_str().map_or(0, str::len))?;
    Ok(title)
}

/// The page's icon (#6997): `page.icon {icon}` sets one emoji, and `null` removes it.
pub(crate) fn validate_icon<'a>(
    action: &str,
    body: &'a serde_json::Value,
) -> crate::closed::Result<Option<&'a str>> {
    crate::closed::require(action == "page.icon")?;
    // Exactly the one key, which may be null (a clear): `closed::keys` refuses null values.
    let map = body.as_object().ok_or(crate::closed::Invalid)?;
    crate::closed::require(map.len() == 1 && map.contains_key("icon"))?;
    match &body["icon"] {
        serde_json::Value::Null => Ok(None),
        value => {
            crate::closed::require(valid_icon(value))?;
            Ok(value.as_str())
        }
    }
}

/// The most UTF-8 bytes a page icon holds: the longest family and subdivision flags fit.
pub(crate) const ICON_BYTES: usize = 32;

fn regional(c: char) -> bool {
    ('\u{1F1E6}'..='\u{1F1FF}').contains(&c)
}

fn skin_tone(c: char) -> bool {
    ('\u{1F3FB}'..='\u{1F3FF}').contains(&c)
}

fn pictographic(c: char) -> bool {
    matches!(c as u32,
        0x1F000..=0x1FAFF | 0x2600..=0x27BF | 0x2300..=0x23FF | 0x2B00..=0x2BFF
        | 0x2194..=0x21AA | 0x25AA..=0x25FE | 0x3030 | 0x303D | 0x3297 | 0x3299 | 0xA9 | 0xAE
        | 0x203C | 0x2049 | 0x2122 | 0x2139 | 0x24C2 | 0x2934 | 0x2935)
        && !regional(c)
        && !skin_tone(c)
}

/// One emoji: a pictographic character (optionally with VS16 and a skin tone), a ZWJ sequence of
/// them, a regional-indicator flag pair, a keycap, or a black flag with its subdivision tags. Text,
/// spaces and several emoji side by side are refused.
pub(crate) fn valid_icon(value: &serde_json::Value) -> bool {
    let Some(text) = value.as_str() else {
        return false;
    };
    if text.is_empty() || text.len() > ICON_BYTES {
        return false;
    }
    let chars: Vec<char> = text.chars().collect();
    match chars.as_slice() {
        [a, b] if regional(*a) && regional(*b) => return true,
        [key, '\u{FE0F}', '\u{20E3}'] | [key, '\u{20E3}']
            if key.is_ascii_digit() || matches!(key, '#' | '*') =>
        {
            return true;
        }
        ['\u{1F3F4}', tags @ .., '\u{E007F}']
            if !tags.is_empty() && tags.iter().all(|c| ('\u{E0020}'..='\u{E007E}').contains(c)) =>
        {
            return true;
        }
        _ => {}
    }
    let mut rest = chars.as_slice();
    loop {
        let [first, tail @ ..] = rest else {
            return false;
        };
        if !pictographic(*first) {
            return false;
        }
        rest = tail;
        if let ['\u{FE0F}', tail @ ..] = rest {
            rest = tail;
        }
        if let [tone, tail @ ..] = rest
            && skin_tone(*tone)
        {
            rest = tail;
        }
        match rest {
            [] => return true,
            ['\u{200D}', tail @ ..] => rest = tail,
            _ => return false,
        }
    }
}

/// The optional work fields are signed content, not an authorization grant. `team` names the
/// squad whose Work page this is (#7314); the owner admits one page per team. `agent` names the
/// saved agent whose own page this is (#7522), `{id, name}` like `owner`; the owner admits one
/// page per agent ID, and only the owner's CLI and agent-page sync write it.
pub(crate) const WORK_FIELDS: [&str; 6] = ["owner", "priority", "next", "blocked", "team", "agent"];

/// A team name: 1 to 64 lowercase letters, digits and hyphens, starting and ending with a letter
/// or digit (`contracts/vectors/team-name-v1.json`).
pub(crate) fn valid_team(value: &serde_json::Value) -> bool {
    value.as_str().is_some_and(|name| {
        let bytes = name.as_bytes();
        let edge = |byte: &u8| byte.is_ascii_lowercase() || byte.is_ascii_digit();
        (1..=64).contains(&bytes.len())
            && bytes.first().is_some_and(edge)
            && bytes.last().is_some_and(edge)
            && bytes.iter().all(|byte| edge(byte) || *byte == b'-')
    })
}

pub(crate) fn valid_work_field(key: &str, value: &serde_json::Value) -> bool {
    match key {
        "owner" | "agent" => crate::question_registry::validate_agent(value).is_ok(),
        "priority" => matches!(value.as_str(), Some("high" | "normal" | "low")),
        "team" => valid_team(value),
        "next" | "blocked" => value.as_str().is_some_and(|value| {
            !value.is_empty()
                && value.chars().count() <= 200
                && !value.chars().any(char::is_control)
        }),
        _ => false,
    }
}

/// Null clears a field; omission leaves it unchanged. At least one field must be named.
pub(crate) fn validate_work_edit(body: &serde_json::Value) -> crate::closed::Result<()> {
    let object = body.as_object().ok_or(crate::closed::Invalid)?;
    crate::closed::require(!object.is_empty())?;
    for (key, value) in object {
        crate::closed::require(WORK_FIELDS.contains(&key.as_str()))?;
        crate::closed::require(value.is_null() || valid_work_field(key, value))?;
    }
    Ok(())
}

#[derive(Clone, Debug, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct Progress {
    pub done: u32,
    pub in_progress: u32,
    pub todo: u32,
    pub unknown: u32,
    pub total: u32,
}

impl Progress {
    /// A cached projection is untrusted and must still satisfy the sub-page bound.
    pub fn valid(&self) -> bool {
        self.total as usize <= crate::work::SUBPAGES
            && self
                .done
                .checked_add(self.in_progress)
                .and_then(|n| n.checked_add(self.todo))
                .and_then(|n| n.checked_add(self.unknown))
                == Some(self.total)
    }
    /// The page list's stage: `discussion` without sub-pages, `done` when every one is done,
    /// `in-progress` otherwise (an unknown sub-page is not done).
    pub fn stage(&self) -> &'static str {
        match (self.total, self.done) {
            (0, _) => "discussion",
            (total, done) if total == done => "done",
            _ => "in-progress",
        }
    }
}

/// Count direct sub-pages by their manual state, each once; an inaccessible one is unknown.
pub fn progress(children: &[String], child_state: &dyn Fn(&str) -> Option<String>) -> Progress {
    let mut result = Progress::default();
    let mut seen = BTreeSet::new();
    for child in children {
        if !seen.insert(child) {
            continue;
        }
        result.total += 1;
        // A sub-page supplies only the three page states. Missing or stale data is unknown.
        match child_state(child).as_deref() {
            Some("done") => result.done += 1,
            Some("in-progress") => result.in_progress += 1,
            Some("todo") => result.todo += 1,
            _ => result.unknown += 1,
        }
    }
    result
}

#[cfg(test)]
mod tests {
    use super::*;

    /// The shared vectors (`contracts/vectors/page-icon-v1.json`) the browser's fold also reads.
    #[test]
    fn a_page_icon_is_one_emoji_as_the_shared_vectors_say() {
        let vectors: serde_json::Value =
            serde_json::from_str(include_str!("../../../contracts/vectors/page-icon-v1.json"))
                .unwrap();
        for case in vectors["cases"].as_array().unwrap() {
            assert_eq!(
                valid_icon(&case["icon"]),
                case["valid"].as_bool().unwrap(),
                "{}",
                case["name"]
            );
        }
        // The action takes one icon, or null to clear it, and nothing else.
        let set = serde_json::json!({"icon": "🚀"});
        assert_eq!(validate_icon("page.icon", &set).unwrap(), Some("🚀"));
        assert_eq!(
            validate_icon("page.icon", &serde_json::json!({"icon": null})).unwrap(),
            None
        );
        assert!(validate_icon("page.title", &set).is_err());
        assert!(validate_icon("page.icon", &serde_json::json!({"icon": "ab"})).is_err());
        assert!(validate_icon("page.icon", &serde_json::json!({})).is_err());
        assert!(validate_icon("page.icon", &serde_json::json!({"icon": "🚀", "x": 1})).is_err());
    }

    #[test]
    fn a_team_name_follows_the_shared_vectors() {
        let vectors: serde_json::Value =
            serde_json::from_str(include_str!("../../../contracts/vectors/team-name-v1.json"))
                .unwrap();
        for case in vectors["cases"].as_array().unwrap() {
            assert_eq!(
                valid_work_field("team", &case["team"]),
                case["valid"].as_bool().unwrap(),
                "{}",
                case["name"]
            );
        }
        // Null clears it, as for every work field.
        assert!(validate_work_edit(&serde_json::json!({"team": null})).is_ok());
        assert!(validate_work_edit(&serde_json::json!({"team": "Tmt"})).is_err());
    }

    #[test]
    fn progress_counts_each_sub_page_once_and_reports_unknown() {
        let children: Vec<String> = ["a", "b", "c", "a", "missing", "odd"]
            .map(str::to_owned)
            .to_vec();
        let actual = progress(&children, &|id| match id {
            "a" => Some("done".to_owned()),
            "b" => Some("in-progress".to_owned()),
            "c" => Some("todo".to_owned()),
            "odd" => Some("blocked".to_owned()),
            _ => None,
        });
        assert_eq!(
            actual,
            Progress {
                done: 1,
                in_progress: 1,
                todo: 1,
                unknown: 2,
                total: 5
            }
        );
        assert_eq!(actual.stage(), "in-progress");
        assert_eq!(progress(&[], &|_| None), Progress::default());
        assert_eq!(Progress::default().stage(), "discussion");
        let done = progress(&children[..1], &|_| Some("done".to_owned()));
        assert_eq!(done.stage(), "done");
    }
}
