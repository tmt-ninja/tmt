//! The write owner's admission of one sub-page action, shared by the write command and the serve's
//! browser frame so the link rules cannot drift between them. The stored value never carries these
//! rules (contract: Sub-pages); they run before an action is prepared, and a refusal writes
//! nothing.
use crate::{
    decoder::Decoder,
    inspection,
    keyring::{Keyring, Layout},
    store::Store,
    work, work_index,
    work_links::{Graph, Refusal},
};
use serde_json::Value;
use std::path::Path;

/// A refused action: the stable code and the words a person reads.
#[derive(Debug)]
pub struct Refused {
    pub code: &'static str,
    pub message: String,
    pub reason: Option<&'static str>,
}
impl std::fmt::Display for Refused {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.write_str(&self.message)
    }
}
impl std::error::Error for Refused {}
pub(crate) fn refused(
    code: &'static str,
    message: impl Into<String>,
) -> Box<dyn std::error::Error + Send + Sync> {
    Box::new(Refused {
        code,
        message: message.into(),
        reason: None,
    })
}

pub fn invalid(message: &str) -> Box<dyn std::error::Error + Send + Sync> {
    refused("COLAB_INPUT_INVALID", message)
}

/// A page whose task-era work the serve has not migrated yet takes no action but the serve's own
/// `work.migrate`: any other write would rewrite it without the copy of its tasks.
pub fn not_migrated(page: &str) -> Box<dyn std::error::Error + Send + Sync> {
    refused(
        "COLAB_WORK_NOT_MIGRATED",
        format!(
            "{} still holds task-era work that has not been migrated (work-not-migrated); nothing was changed. Restart tmt colab serve, which copies its tasks and then migrates it when it opens the space, and try again.",
            short(page)
        ),
    )
}

/// The data root a space is read from, as the admission needs it.
pub struct Space<'a> {
    pub root: &'a Path,
    pub layout: &'a Layout,
    pub store: &'a Store,
    pub key: &'a Keyring,
}

fn short(page: &str) -> &str {
    page.get(..8).unwrap_or(page)
}
/// Why `child` may not become a sub-page of `page`, in words.
pub fn link_refusal(
    why: &Refusal,
    page: &str,
    child: &str,
) -> Box<dyn std::error::Error + Send + Sync> {
    let message = match why {
        Refusal::Itself => "A page cannot be its own sub-page.".to_owned(),
        Refusal::Unavailable => format!(
            "{} is not a page of this space, or cannot be read now.",
            short(child)
        ),
        Refusal::HasParent { page: parent } => format!(
            "{} is already a sub-page of {}. A page has one parent: detach it there first (tmt colab subpage detach {} {}).",
            short(child),
            short(parent),
            short(parent),
            short(child)
        ),
        Refusal::InvalidHierarchy => format!(
            "{} belongs to a hierarchy with conflicting links. Inspect tmt colab show {} --json and repair it with tmt colab subpage detach before adding a link.",
            short(page),
            short(page)
        ),
        Refusal::Loop => format!(
            "{} has {} below it, so attaching it there would make a loop.",
            short(child),
            short(page)
        ),
    };
    Box::new(Refused {
        code: "COLAB_LINK_REFUSED",
        message,
        reason: Some(why.reason()),
    })
}

/// Preserve the reason when a CLI adds context to the original admission refusal.
pub fn reason(mut error: &(dyn std::error::Error + 'static)) -> Option<&'static str> {
    loop {
        if let Some(refused) = error.downcast_ref::<Refused>() {
            return refused.reason;
        }
        error = error.source()?;
    }
}

fn space_work(space: &Space<'_>, decoder: &mut Decoder) -> crate::Result<work_index::Found> {
    let pages = inspection::all_page_ids(space.store, space.key)?;
    work_index::scan_with_live(
        space.layout,
        space.store,
        space.key,
        decoder,
        &pages,
        Some(&pages),
    )
}

/// The other page that already holds `team`, if any (#7314). A page that cannot be read now is
/// not counted.
fn team_holder<'a>(found: &'a work_index::Found, page: &str, team: &str) -> Option<&'a str> {
    found.iter().find_map(|(id, work)| {
        let held = work.as_ref()?.fields.get("team")?.as_str()?;
        (id != page && held == team).then_some(id.as_str())
    })
}

/// A team has one Work page (#7314): naming a team another page holds is refused, by the CLI's
/// `page set --team` and the browser's `page.set` alike. Clearing a team needs no admission. An
/// archived page holds no team (#7508): it is frozen, so it could not give the name up, and the
/// team tree leaves it out, so admission counts the same pages the tree shows.
pub fn admit_team(
    layout: &Layout,
    store: &Store,
    key: &Keyring,
    decoder: &mut Decoder,
    page: &str,
    team: &str,
) -> crate::Result<()> {
    let catalog = inspection::catalog(store, key)?;
    let live = inspection::catalog_page_ids(&catalog);
    let unarchived = inspection::catalog_active_page_ids(&catalog);
    let found = work_index::scan_with_live(layout, store, key, decoder, &unarchived, Some(&live))?;
    match team_holder(&found, page, team) {
        Some(other) => Err(Box::new(Refused {
            code: "COLAB_TEAM_TAKEN",
            message: format!(
                "{team} already has a Work page, {}; a team has one. Clear it there first, or name another team.",
                short(other)
            ),
            reason: Some("team-taken"),
        })),
        None => Ok(()),
    }
}

/// The other page that already holds the agent `id`, if any (#7522). A page that cannot be read
/// now is not counted.
pub(crate) fn agent_holder<'a>(
    found: &'a work_index::Found,
    page: &str,
    id: &str,
) -> Option<&'a str> {
    found.iter().find_map(|(other, work)| {
        let held = work.as_ref()?.fields.get("agent")?.get("id")?.as_str()?;
        (other != page && held == id).then_some(other.as_str())
    })
}

/// An agent has one page of its own (#7522): binding an agent another page holds is refused, by
/// `page set --agent` and agent-page creation alike, with the rules a team follows. Clearing needs
/// no admission, and an archived page holds no agent.
pub fn admit_agent(
    layout: &Layout,
    store: &Store,
    key: &Keyring,
    decoder: &mut Decoder,
    page: &str,
    agent: &Value,
) -> crate::Result<()> {
    let id = agent["id"].as_str().unwrap_or_default();
    let catalog = inspection::catalog(store, key)?;
    let live = inspection::catalog_page_ids(&catalog);
    let unarchived = inspection::catalog_active_page_ids(&catalog);
    let found = work_index::scan_with_live(layout, store, key, decoder, &unarchived, Some(&live))?;
    match agent_holder(&found, page, id) {
        Some(other) => Err(Box::new(Refused {
            code: "COLAB_AGENT_TAKEN",
            message: format!(
                "{} already has a page of its own, {}; an agent has one. Clear it there first.",
                agent["name"].as_str().unwrap_or(id),
                short(other)
            ),
            reason: Some("agent-taken"),
        })),
        None => Ok(()),
    }
}

/// Shared by the CLI and the browser's `subpage.create`, before either makes a page.
pub fn admit_creation(space: &Space<'_>, decoder: &mut Decoder, page: &str) -> crate::Result<()> {
    let found = space_work(space, decoder)?;
    // Refused before the new page is made, as the attach would be.
    if Graph(&found).legacy(page) {
        return Err(not_migrated(page));
    }
    if let Some(why) = Graph(&found).creation_refusal(page) {
        return Err(link_refusal(&why, page, ""));
    }
    Ok(())
}

/// Admits one sub-page action on `page`, whose list now is `before`: the action applies to the
/// list, and an attach takes a page that has no other parent and closes no loop. Detach and move
/// need only the list, so a stored conflict can always be repaired.
pub fn admit(
    space: &Space<'_>,
    decoder: &mut Decoder,
    page: &str,
    stored: Option<&Value>,
    before: &Value,
    action: &str,
    body: &Value,
) -> crate::Result<()> {
    if action != work::MIGRATE && stored.is_some_and(work::is_legacy) {
        return Err(not_migrated(page));
    }
    if action == "subpage.attach"
        && let Some(child) = body["pageId"].as_str()
        && let Some(why) = Graph(&space_work(space, decoder)?).refusal(page, child)
    {
        return Err(link_refusal(&why, page, child));
    }
    // The summary is the value's own rule (`work::apply`); only the list needs the space.
    if !work::SUBPAGE_ACTIONS.contains(&action) {
        return Ok(());
    }
    work::apply(before, action, body, &Value::Null).map_err(|_| match action {
        "subpage.attach" => invalid("That page is already a sub-page here; nothing was changed."),
        _ => invalid("That page is not a sub-page here; tmt colab subpage ls shows the list."),
    })?;
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    fn work(fields: Value) -> Option<work_index::PageWork> {
        Some(work_index::PageWork {
            fields,
            state: "todo".to_owned(),
            children: Vec::new(),
            legacy: false,
        })
    }

    #[test]
    fn a_team_has_one_page_and_the_holder_keeps_it() {
        let found: work_index::Found = [
            ("gui".to_owned(), work(json!({"team": "tmt-gui"}))),
            (
                "core".to_owned(),
                work(json!({"team": "tmt-core", "priority": "high"})),
            ),
            ("plain".to_owned(), work(json!({}))),
            ("shell".to_owned(), None),
        ]
        .into_iter()
        .collect();
        // Another page naming a held team is refused, with the holder named.
        assert_eq!(team_holder(&found, "plain", "tmt-gui"), Some("gui"));
        // The holder may write its own team again; a free team is free.
        assert_eq!(team_holder(&found, "gui", "tmt-gui"), None);
        assert_eq!(team_holder(&found, "plain", "tmt-remote"), None);
    }
}
