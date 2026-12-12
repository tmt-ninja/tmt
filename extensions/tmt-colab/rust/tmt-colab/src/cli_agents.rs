//! `tmt colab agents sync` (#7522): every saved agent gets a page of its own, once, and that page
//! keeps the agent's current name. Serve runs it at start, every ten minutes and within ten seconds
//! of the lifecycle hook marking an identity or room change, unless the `agentPages` setting is
//! off. The hook (`tmt-colab __tmt-hooks 1 ...`) only marks; it never writes a page.
use crate::cli_management::{fail, mutate};
use clap::{ArgMatches, Command};
use serde_json::{Value, json};
use std::{
    collections::{BTreeMap, BTreeSet},
    io::{Read, Write},
    path::{Path, PathBuf},
    process::ExitCode,
    sync::{
        Arc,
        atomic::{AtomicBool, Ordering},
    },
    time::{Duration, Instant},
};
use tmt_cli_style::Example;
use tmt_colab::{
    Result,
    core::{self, SavedAgent},
    decoder::{Decoder, StructuredKind},
    inspection,
    keyring::{Keyring, Layout},
    settings,
    store::Store,
    subpage_create, work_index,
};

/// The refusal when Core cannot list the saved identities: sync changed nothing, and a serve
/// skips that run without a warning, as it does on a Core that has no such list.
const IDENTITIES_UNAVAILABLE: &str = "COLAB_IDENTITIES_UNAVAILABLE";
/// How often a serve syncs without a marker.
const INTERVAL: Duration = Duration::from_secs(10 * 60);
/// How often a serve looks at the marker.
const POLL: Duration = Duration::from_secs(2);
/// How long the marker stays unchanged before a serve syncs: a new agent and the squad room write
/// that follows it land in one sync, so the page is placed under its team.
const SETTLE: Duration = Duration::from_secs(10);
/// The bound on one sync a serve runs.
const SYNC_DEADLINE: Duration = Duration::from_secs(120);

pub fn command() -> Command {
    crate::cli_work::spec(
        "agents",
        "Keep a page of its own for every saved agent",
        "Each saved agent gets one page of its own (#7522); serve keeps them made unless tmt colab settings agent-pages off.",
        &[
            Example {
                command: "tmt colab agents sync",
                note: "Make the page of every saved agent that has none",
            },
            Example {
                command: "tmt colab agents sync --json",
                note: "Print the pages made, renamed and kept",
            },
        ],
    )
    .subcommand_required(true)
    .subcommand(crate::cli_work::spec(
        "sync",
        "Make missing agent pages and keep their names current",
        "Reads the saved identities from Core (tmt ls), skipping temporary identities and the configured person. An agent with no page of its own gets one, titled with its name, owned by it and placed under the Work page of its team when exactly one squad room (squad-<team>) lists it. A renamed agent's page takes the new name, and its title too while the title is still the old name. An archived or deleted agent page is not made again; page set --agent binds another page. Nothing changes when Core cannot list identities; one agent's failed change is reported and the others go on. Serve runs this itself unless the agent-pages setting is off.",
        &[Example {
            command: "tmt colab agents sync --json",
            note: "Make the page of every saved agent that has none",
        }],
    ))
}

/// The unarchived page that holds an agent, and the agent name it holds.
#[derive(Clone, Debug, PartialEq, Eq)]
struct Holder {
    page: String,
    name: String,
}

/// What sync reads from the space.
#[derive(Debug, Default)]
struct Space {
    /// Every page that is not deleted, archived ones included.
    live: BTreeSet<String>,
    /// The pages that are not archived.
    unarchived: BTreeSet<String>,
    /// The unarchived page holding each agent ID.
    holders: BTreeMap<String, Holder>,
    /// Each unarchived Work page by its team.
    teams: BTreeMap<String, String>,
}

/// One agent's change.
#[derive(Clone, Debug, PartialEq, Eq)]
enum Step {
    Create {
        agent: SavedAgent,
        page: String,
        parent: Option<String>,
    },
    Rename {
        agent: SavedAgent,
        page: String,
        previous: String,
    },
    Skip {
        agent: SavedAgent,
        page: String,
        reason: &'static str,
    },
}

/// The steps for `agents`, in their order. `page_of` is an agent's own page ID; `deleted` is read
/// only when some agent has neither a holder nor a live page, and `teams_of` only when one is made.
/// When either read fails, the pages it would make wait for the next sync (`unavailable`), since
/// a page is placed once; renames go on.
fn plan(
    agents: &[SavedAgent],
    space: &Space,
    page_of: &dyn Fn(&str) -> String,
    deleted: &mut dyn FnMut() -> Result<BTreeSet<String>>,
    teams_of: &mut dyn FnMut() -> Result<BTreeMap<String, Vec<String>>>,
) -> Vec<Step> {
    let mut steps = Vec::new();
    let mut missing = Vec::new();
    for agent in agents {
        if let Some(holder) = space.holders.get(&agent.id) {
            if holder.name != agent.name {
                steps.push(Step::Rename {
                    agent: agent.clone(),
                    page: holder.page.clone(),
                    previous: holder.name.clone(),
                });
            }
            continue;
        }
        let page = page_of(&agent.id);
        if space.live.contains(&page) {
            // Its own page is archived, or a person cleared its binding: either is theirs to undo.
            let reason = if space.unarchived.contains(&page) {
                "unbound"
            } else {
                "archived"
            };
            steps.push(Step::Skip {
                agent: agent.clone(),
                page,
                reason,
            });
        } else {
            missing.push((agent, page));
        }
    }
    let wait = |steps: &mut Vec<Step>, waiting: Vec<(&SavedAgent, String)>| {
        steps.extend(waiting.into_iter().map(|(agent, page)| Step::Skip {
            agent: agent.clone(),
            page,
            reason: "unavailable",
        }));
    };
    if missing.is_empty() {
        return steps;
    }
    let Ok(deleted) = deleted() else {
        wait(&mut steps, missing);
        return steps;
    };
    let mut creating = Vec::new();
    for (agent, page) in missing {
        if deleted.contains(&page) {
            steps.push(Step::Skip {
                agent: agent.clone(),
                page,
                reason: "deleted",
            });
        } else {
            creating.push((agent, page));
        }
    }
    if creating.is_empty() {
        return steps;
    }
    let teams = if space.teams.is_empty() {
        BTreeMap::new()
    } else {
        match teams_of() {
            Ok(teams) => teams,
            Err(_) => {
                wait(&mut steps, creating);
                return steps;
            }
        }
    };
    for (agent, page) in creating {
        // Exactly one team is a place; none or several leave the page at the top for a person.
        let parent = match teams.get(&agent.id).map(Vec::as_slice) {
            Some([team]) => space.teams.get(team).cloned(),
            _ => None,
        };
        steps.push(Step::Create {
            agent: agent.clone(),
            page,
            parent,
        });
    }
    steps
}

fn read_space(layout: &Layout, key: &Keyring, decoder: &mut Decoder) -> Result<Space> {
    let store = Store::read(layout)?;
    store.require_current_schema()?;
    let read = (|| -> Result<Space> {
        let catalog = inspection::catalog(&store, key)?;
        let live = inspection::catalog_page_ids(&catalog);
        let unarchived = inspection::catalog_active_page_ids(&catalog);
        let found =
            work_index::scan_with_live(layout, &store, key, decoder, &unarchived, Some(&live))?;
        let mut space = Space {
            live: live.into_iter().collect(),
            unarchived: unarchived.iter().cloned().collect(),
            ..Space::default()
        };
        for (page, work) in &found {
            let Some(work) = work else { continue };
            if let Some(agent) = work.fields.get("agent")
                && let (Some(id), Some(name)) = (agent["id"].as_str(), agent["name"].as_str())
            {
                space.holders.entry(id.to_owned()).or_insert(Holder {
                    page: page.clone(),
                    name: name.to_owned(),
                });
            }
            if let Some(team) = work.fields.get("team").and_then(Value::as_str) {
                space
                    .teams
                    .entry(team.to_owned())
                    .or_insert_with(|| page.clone());
            }
        }
        Ok(space)
    })();
    let closed = store.close();
    let space = read?;
    closed?;
    Ok(space)
}

/// The deleted pages of the space, from the owner log; a space with no log yet has none.
fn deleted_pages(layout: &Layout, key: &Keyring) -> Result<BTreeSet<String>> {
    let store = Store::read(layout)?;
    let deleted = match store.owner_head(&key.space_id, &key.owner_public()) {
        Ok(None) => Ok(json!({"deleted": []})),
        Ok(Some(_)) => inspection::deleted(&store, key),
        Err(error) => Err(error),
    };
    let closed = store.close();
    let deleted = deleted?;
    closed?;
    Ok(deleted["deleted"]
        .as_array()
        .into_iter()
        .flatten()
        .filter_map(|row| row["pageId"].as_str().map(str::to_owned))
        .collect())
}

/// Each agent's teams, from the Core room `squad-<team>` of every Work page's team.
fn memberships(teams: &BTreeMap<String, String>) -> Result<BTreeMap<String, Vec<String>>> {
    let mut found: BTreeMap<String, Vec<String>> = BTreeMap::new();
    for team in teams.keys() {
        for member in core::room_members(&format!("squad-{team}"))?.unwrap_or_default() {
            found.entry(member).or_default().push(team.clone());
        }
    }
    Ok(found)
}

fn make_page(
    layout: &Layout,
    space: &str,
    agent: &SavedAgent,
    parent: Option<&str>,
) -> Result<Value> {
    let operation = subpage_create::agent_page_operation_id(space, &agent.id);
    let who = json!({"id": agent.id, "name": agent.name});
    let mut payload = json!({
        "pageId": subpage_create::new_page_id(space, &operation),
        "title": agent.name,
        "owner": who,
        "agent": who,
    });
    if let Some(parent) = parent {
        payload["parentPageId"] = json!(parent);
    }
    let body = serde_json::to_vec(&json!({
        "space": space,
        "page": tmt_colab_model::auth::SPACE_SCOPE_PAGE,
        "expectedRevision": "",
        "operationId": operation,
        "operation": tmt_colab_model::auth::PAGE_NEW,
        "payload": tmt_colab_model::values::encode_binary(&serde_json::to_vec(&payload)?),
    }))?;
    Ok(serde_json::from_slice(&mutate(layout, space, &body)?)?)
}

/// The page takes the agent's new name, from one read of it: the title first, only while it is
/// the name the page holds, then `meta.agent`, each write fenced on the revision before it. A
/// person's change in between is a stale base; a failed second write is planned again next sync.
/// Returns whether the title changed.
fn rename(layout: &Layout, key: &Keyring, agent: &SavedAgent, page: &str) -> Result<bool> {
    let read = {
        let store = Store::read(layout)?;
        let mut decoder = Decoder::new(std::env::current_exe()?)?;
        let read = tmt_colab::page::read_work(&store, key, page, &mut decoder);
        store.close()?;
        read?
    };
    let bound = &read.fields["agent"];
    // A person cleared or moved the binding since the plan: theirs stands.
    if bound["id"].as_str() != Some(&agent.id) {
        return Err(tmt_colab::page::Fault::StaleBase.into());
    }
    let mut revision = read.revision;
    let retitle = bound["name"].as_str() == Some(&read.title) && read.title != agent.name;
    if retitle {
        revision = crate::cli_metadata::publish_owner_change(
            layout,
            key,
            page,
            StructuredKind::Title,
            "page.title",
            &json!({"title": agent.name}),
            &revision,
        )?
        .revision;
    }
    if bound["name"].as_str() != Some(&agent.name) {
        crate::cli_metadata::publish_owner_change(
            layout,
            key,
            page,
            StructuredKind::WorkFields,
            "page.set",
            &json!({"agent": {"id": agent.id, "name": agent.name}}),
            &revision,
        )?;
    }
    Ok(retitle)
}

pub fn run(root: &Path, args: &ArgMatches) -> Result<()> {
    let Some(("sync", args)) = args.subcommand() else {
        unreachable!("agents has one required subcommand");
    };
    let json_output = args.get_flag("json");
    // Core first: a failed read changes nothing and never reads as agents that are gone.
    let agents = core::saved_agents().map_err(|error| {
        fail(
            IDENTITIES_UNAVAILABLE,
            &format!("{error} Run tmt ls --json to check, then tmt colab agents sync again."),
        )
    })?;
    let mut report = json!({"created": [], "renamed": [], "skipped": []});
    if let Some(layout) = Layout::existing(root)? {
        let key = Keyring::read(&layout)?;
        let mut decoder = Decoder::new(std::env::current_exe()?)?;
        let space = read_space(&layout, &key, &mut decoder)?;
        let space_id = key.space_id.clone();
        // Every agent's teams, read once: where a new page goes, and My team's snapshot. A failed
        // read keeps the last snapshot.
        let teams = if agents.is_empty() || space.teams.is_empty() {
            Some(BTreeMap::new())
        } else {
            memberships(&space.teams).ok()
        };
        let steps = plan(
            &agents,
            &space,
            &|agent| {
                subpage_create::new_page_id(
                    &space_id,
                    &subpage_create::agent_page_operation_id(&space_id, agent),
                )
            },
            &mut || deleted_pages(&layout, &key),
            &mut || {
                teams
                    .clone()
                    .ok_or_else(|| "Core could not read the squad rooms.".into())
            },
        );
        for step in steps {
            match step {
                Step::Create {
                    agent,
                    page,
                    parent,
                } => match make_page(&layout, &space_id, &agent, parent.as_deref()) {
                    Ok(reply) => {
                        let attached = parent.filter(|_| reply["parentAttached"] == true);
                        push(
                            &mut report["created"],
                            json!({"agentId": agent.id, "name": agent.name,
                                "pageId": page, "parentPageId": attached}),
                        );
                    }
                    Err(error) => failed(&mut report, &agent, &page, error.as_ref()),
                },
                Step::Rename {
                    agent,
                    page,
                    previous,
                } => match rename(&layout, &key, &agent, &page) {
                    Ok(retitled) => push(
                        &mut report["renamed"],
                        json!({"agentId": agent.id, "name": agent.name,
                        "pageId": page, "previous": previous, "retitled": retitled}),
                    ),
                    Err(error) => failed(&mut report, &agent, &page, error.as_ref()),
                },
                Step::Skip {
                    agent,
                    page,
                    reason,
                } => {
                    push(
                        &mut report["skipped"],
                        json!({"agentId": agent.id, "name": agent.name,
                        "pageId": page, "reason": reason}),
                    );
                }
            }
        }
        // My team's snapshot: the saved agents' teams, replaced only when they changed.
        if let Some(teams) = &teams {
            let snapshot: tmt_colab::agent_teams::Teams = agents
                .iter()
                .filter_map(|agent| Some((agent.id.clone(), teams.get(&agent.id)?.clone())))
                .collect();
            if tmt_colab::agent_teams::read(&layout) != snapshot {
                tmt_colab::agent_teams::write(&layout, &snapshot)?;
            }
        }
    }
    let mut output = tmt_cli_style::stream::stdout(json_output);
    if json_output {
        writeln!(output, "{report}")?;
        return Ok(());
    }
    let terminal = output.terminal();
    let mut rows = Vec::new();
    for (kind, label) in [
        ("created", "made"),
        ("renamed", "renamed"),
        ("skipped", "kept"),
    ] {
        for row in report[kind].as_array().into_iter().flatten() {
            let page = row["pageId"].as_str().unwrap_or_default();
            let detail = match kind {
                "skipped" => format!(
                    "{} ({})",
                    short(page),
                    row["reason"].as_str().unwrap_or_default()
                ),
                _ => short(page).to_owned(),
            };
            rows.push((
                label,
                format!("{}  {detail}", row["name"].as_str().unwrap_or_default()),
            ));
        }
    }
    if rows.is_empty() {
        rows.push((
            "agents",
            format!("{} saved, every one has its page", agents.len()),
        ));
    }
    tmt_cli_style::detail::write(&mut output, terminal, "AGENT PAGES", &rows)?;
    Ok(())
}

/// One agent's change failed: the others still run, and the next sync plans it again.
fn failed(
    report: &mut Value,
    agent: &SavedAgent,
    page: &str,
    error: &(dyn std::error::Error + Send + Sync + 'static),
) {
    push(
        &mut report["skipped"],
        json!({"agentId": agent.id, "name": agent.name, "pageId": page, "reason": "failed",
            "error": {"code": crate::error_code(error), "message": error.to_string()}}),
    );
}

fn push(list: &mut Value, row: Value) {
    if let Some(list) = list.as_array_mut() {
        list.push(row);
    }
}

fn short(page: &str) -> &str {
    page.get(..8).unwrap_or(page)
}

/// When the next serve sync is due after a marker change: [`SETTLE`] from now, but never later
/// than it already was, so changes closer than that cannot hold back a sync, nor the interval.
fn settle(due: Instant, now: Instant) -> Instant {
    due.min(now + SETTLE)
}

/// The serve's sync loop: once at start, then every [`INTERVAL`], or [`SETTLE`] after the hook
/// rewrote the marker, while the setting is on. `cancel` ends the loop and a running sync. A
/// failed sync is one warning; the next one tries again.
pub(crate) fn watch(
    root: PathBuf,
    cancel: Arc<AtomicBool>,
    warn: fn(&str),
) -> std::thread::JoinHandle<()> {
    std::thread::spawn(move || {
        let marker = || {
            Layout::existing(&root)
                .ok()
                .flatten()
                .and_then(|layout| layout.read_marker())
        };
        let mut seen = marker();
        let mut due = Instant::now();
        while !cancel.load(Ordering::Acquire) {
            let current = marker();
            if current != seen {
                seen = current;
                due = settle(due, Instant::now());
            }
            if Instant::now() >= due {
                due = Instant::now() + INTERVAL;
                if settings::read_or_default(&root).agent_pages() {
                    match sync_once(&cancel) {
                        Ok(failures) if failures.is_empty() => {}
                        Ok(failures) => warn(&format!(
                            "Some agent pages were not synced; serve tries again: {}",
                            failures.join("; ")
                        )),
                        Err(error) => warn(&format!(
                            "Agent pages were not synced; serve tries again: {error}"
                        )),
                    }
                }
            }
            let wake = Instant::now() + POLL;
            while !cancel.load(Ordering::Acquire) && Instant::now() < wake {
                std::thread::sleep(Duration::from_millis(100));
            }
        }
    })
}

/// One bounded `agents sync` in its own process, through this serve's socket like any caller.
/// Returns the agents whose change failed, as `name: message`.
fn sync_once(cancel: &AtomicBool) -> Result<Vec<String>> {
    let program = std::env::current_exe()?;
    let output = tmt_invoke::invoke(
        tmt_invoke::Request {
            program: &program,
            args: &["agents".into(), "sync".into(), "--json".into()],
            input: &[],
            deadline: Instant::now() + SYNC_DEADLINE,
            max_stream_bytes: 256 * 1024,
            launch: Default::default(),
        },
        Some(cancel),
    )?;
    let reply: Value = serde_json::from_slice(&output.stdout).unwrap_or(Value::Null);
    if !output.status.success() && reply["error"]["code"] == IDENTITIES_UNAVAILABLE {
        return Ok(Vec::new());
    }
    if !output.status.success() {
        return Err(reply["error"]["message"]
            .as_str()
            .unwrap_or("agents sync failed")
            .to_owned()
            .into());
    }
    Ok(reply["skipped"]
        .as_array()
        .into_iter()
        .flatten()
        .filter(|row| row["reason"] == "failed")
        .map(|row| {
            format!(
                "{}: {}",
                row["name"].as_str().unwrap_or_default(),
                row["error"]["message"].as_str().unwrap_or_default()
            )
        })
        .collect())
}

/// Colab's side of the consented extension hook protocol (`tmt extension hooks enable colab`):
/// `capabilities` names lifecycle observations, and `observe` rewrites the private marker for an
/// identity or room event so a running serve syncs soon. It writes no page and starts no service.
pub(crate) fn hook(arguments: &[String]) -> ExitCode {
    const INPUT_LIMIT: u64 = 64 * 1024;
    match arguments {
        [version, operation] if version == "1" && operation == "capabilities" => {
            let mut stdout = tmt_cli_style::stream::stdout(true);
            match stdout
                .write_all(b"TMT-HOOKS/1\nlifecycle_observations_v1\n")
                .and_then(|()| stdout.flush())
            {
                Ok(()) => ExitCode::SUCCESS,
                Err(_) => ExitCode::FAILURE,
            }
        }
        [version, operation] if version == "1" && operation == "observe" => {
            let mut input = Vec::new();
            let read = std::io::stdin()
                .lock()
                .take(INPUT_LIMIT + 1)
                .read_to_end(&mut input);
            if read.is_err() || input.len() as u64 > INPUT_LIMIT {
                return ExitCode::from(2);
            }
            let Some(marks) = marks(&input) else {
                return ExitCode::from(2);
            };
            if !marks {
                return ExitCode::SUCCESS;
            }
            match mark() {
                Ok(()) => ExitCode::SUCCESS,
                Err(_) => ExitCode::FAILURE,
            }
        }
        _ => ExitCode::from(2),
    }
}

/// Whether an observation batch names an identity or room event; `None` when it is not
/// `{"version":1,"events":[...]}`.
fn marks(input: &[u8]) -> Option<bool> {
    let value: Value = serde_json::from_slice(input).ok()?;
    if value["version"] != 1 {
        return None;
    }
    let events = value["events"].as_array()?;
    Some(events.iter().any(|event| {
        event["kind"]
            .as_str()
            .is_some_and(|kind| kind.starts_with("identity.") || kind.starts_with("room."))
    }))
}

/// Rewrite the marker in an existing Colab directory; a machine with no space has nothing to sync.
fn mark() -> Result<()> {
    let stop = AtomicBool::new(false);
    let root = core::data_root_within(&stop, Duration::from_millis(300))?;
    if let Some(layout) = Layout::existing(&root)? {
        layout.write_marker()?;
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    fn agent(n: u8, name: &str) -> SavedAgent {
        SavedAgent {
            id: format!("50000000-0000-4000-8000-0000000000{n:02x}"),
            name: name.into(),
        }
    }
    fn page_of(id: &str) -> String {
        format!("page-{}", &id[34..])
    }
    fn space(holders: &[(&SavedAgent, &str)], live: &[String], teams: &[(&str, &str)]) -> Space {
        Space {
            live: live.iter().cloned().collect(),
            unarchived: holders
                .iter()
                .map(|(agent, _)| page_of(&agent.id))
                .collect(),
            holders: holders
                .iter()
                .map(|(agent, name)| {
                    (
                        agent.id.clone(),
                        Holder {
                            page: page_of(&agent.id),
                            name: (*name).into(),
                        },
                    )
                })
                .collect(),
            teams: teams
                .iter()
                .map(|(t, p)| ((*t).into(), (*p).into()))
                .collect(),
        }
    }
    fn no_deletions() -> Result<BTreeSet<String>> {
        Ok(BTreeSet::new())
    }

    #[test]
    fn an_agent_without_a_page_gets_one_under_its_single_team() {
        let (solo, shared, loose) = (agent(1, "solo"), agent(2, "shared"), agent(3, "loose"));
        let space = space(
            &[],
            &[],
            &[("tmt-gui", "gui-page"), ("tmt-core", "core-page")],
        );
        let mut reads = 0;
        let steps = plan(
            &[solo.clone(), shared.clone(), loose.clone()],
            &space,
            &page_of,
            &mut no_deletions,
            &mut || {
                reads += 1;
                Ok(BTreeMap::from([
                    (solo.id.clone(), vec!["tmt-gui".to_owned()]),
                    (
                        shared.id.clone(),
                        vec!["tmt-gui".to_owned(), "tmt-core".to_owned()],
                    ),
                ]))
            },
        );
        assert_eq!(reads, 1);
        assert_eq!(
            steps,
            [
                Step::Create {
                    page: page_of(&solo.id),
                    agent: solo,
                    parent: Some("gui-page".into())
                },
                // Two teams, or none, leave the page at the top until a person picks a parent.
                Step::Create {
                    page: page_of(&shared.id),
                    agent: shared,
                    parent: None
                },
                Step::Create {
                    page: page_of(&loose.id),
                    agent: loose,
                    parent: None
                },
            ]
        );
    }

    #[test]
    fn a_held_agent_changes_only_when_renamed_and_reads_nothing_more() {
        let (same, renamed) = (agent(1, "same"), agent(2, "gui-claude"));
        let live = vec![page_of(&same.id), page_of(&renamed.id)];
        let space = space(
            &[(&same, "same"), (&renamed, "gui-4")],
            &live,
            &[("tmt-gui", "gui-page")],
        );
        let steps = plan(
            &[same, renamed.clone()],
            &space,
            &page_of,
            &mut || panic!("no deletion read"),
            &mut || panic!("no roster read"),
        );
        assert_eq!(
            steps,
            [Step::Rename {
                page: page_of(&renamed.id),
                agent: renamed,
                previous: "gui-4".into()
            }]
        );
    }

    #[test]
    fn an_archived_unbound_or_deleted_own_page_is_not_made_again() {
        let (archived, unbound, deleted) = (agent(1, "a"), agent(2, "b"), agent(3, "c"));
        // A person archived the first page and cleared the second one's binding.
        let mut space = space(&[], &[page_of(&archived.id), page_of(&unbound.id)], &[]);
        space.unarchived.insert(page_of(&unbound.id));
        let steps = plan(
            &[archived.clone(), unbound.clone(), deleted.clone()],
            &space,
            &page_of,
            &mut || Ok(BTreeSet::from([page_of(&deleted.id)])),
            &mut || panic!("nothing is made"),
        );
        assert_eq!(
            steps,
            [
                Step::Skip {
                    page: page_of(&archived.id),
                    agent: archived,
                    reason: "archived"
                },
                Step::Skip {
                    page: page_of(&unbound.id),
                    agent: unbound,
                    reason: "unbound"
                },
                Step::Skip {
                    page: page_of(&deleted.id),
                    agent: deleted,
                    reason: "deleted"
                },
            ]
        );
    }

    #[test]
    fn a_failed_room_or_deletion_read_defers_only_the_new_pages() {
        let (held, solo) = (agent(1, "gui-claude"), agent(2, "solo"));
        let space = space(
            &[(&held, "gui-4")],
            &[page_of(&held.id)],
            &[("tmt-gui", "gui-page")],
        );
        let rename = Step::Rename {
            agent: held.clone(),
            page: page_of(&held.id),
            previous: "gui-4".into(),
        };
        let waiting = Step::Skip {
            agent: solo.clone(),
            page: page_of(&solo.id),
            reason: "unavailable",
        };
        let agents = [held.clone(), solo.clone()];
        assert_eq!(
            plan(&agents, &space, &page_of, &mut no_deletions, &mut || {
                Err("roster unavailable".into())
            }),
            [rename.clone(), waiting.clone()]
        );
        assert_eq!(
            plan(
                &agents,
                &space,
                &page_of,
                &mut || Err("log unreadable".into()),
                &mut || panic!("no roster read")
            ),
            [rename, waiting]
        );
    }

    #[test]
    fn marker_changes_bring_a_sync_closer_and_never_push_it_away() {
        let start = Instant::now();
        let mut due = start + INTERVAL;
        let mut runs = Vec::new();
        // A room write every 3 s for 15 minutes, checked every POLL.
        let mut now = start;
        while now < start + Duration::from_secs(15 * 60) {
            if (now - start).as_secs().is_multiple_of(3) {
                due = settle(due, now);
            }
            if now >= due {
                runs.push((now - start).as_secs());
                due = now + INTERVAL;
            }
            now += POLL;
        }
        // The first change syncs within SETTLE, and the interval keeps its pace after it.
        assert_eq!(runs.first(), Some(&SETTLE.as_secs()));
        assert!(runs.len() >= 2, "{runs:?}");
        assert!(
            runs.windows(2)
                .all(|pair| pair[1] - pair[0] <= INTERVAL.as_secs()),
            "{runs:?}"
        );
    }

    #[test]
    fn identity_and_room_events_mark_and_other_batches_are_refused() {
        let batch =
            |events: Value| serde_json::to_vec(&json!({"version": 1, "events": events})).unwrap();
        for kind in ["identity.created", "identity.renamed", "room.updated"] {
            assert_eq!(marks(&batch(json!([{"kind": kind}]))), Some(true), "{kind}");
        }
        assert_eq!(marks(&batch(json!([{"kind": "turn.ended"}]))), Some(false));
        assert_eq!(marks(&batch(json!([]))), Some(false));
        assert_eq!(marks(br#"{"version":2,"events":[]}"#), None);
        assert_eq!(marks(b"not json"), None);
    }
}
