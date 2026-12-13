//! Global identity observations acquired once by the refresh worker. Message
//! completion and conversation metadata consume the same snapshot.
use std::collections::BTreeMap;
use tmt_tui::components::Candidate;

/// Worker-acquired global references, including agents without a squad. IDs
/// come from Core identities and squad rooms, never display-name aliases.
#[derive(Clone, Debug, Default)]
pub(super) struct Inventory {
    pub candidates: Vec<Candidate>,
    pub generation: std::sync::Arc<()>,
    pub agents: BTreeMap<String, Agent>,
    pub error: Option<String>,
    /// Live member terminals by id: owner identity and `member > name`. The board fills it
    /// from its `terminal.list` rows.
    pub terminals: BTreeMap<String, TerminalLink>,
    /// Terminals the board saw end, or found absent from a list asked for them.
    pub ended_terminals: std::collections::BTreeSet<String>,
    /// Terminal ids a message named that are neither live nor ended; the board drains them and
    /// lists every member once for them (#7189). Shared by clones of one listing.
    pub unknown_terminals: std::sync::Arc<std::sync::Mutex<std::collections::BTreeSet<String>>>,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub(super) struct TerminalLink {
    pub identity: String,
    pub label: String,
}
#[derive(Clone, Debug, Default)]
pub(super) struct Agent {
    /// Unmodified documented Core observation fields; never request/capture bodies.
    pub parameters: serde_json::Value,
    pub runtime: Option<String>,
    pub provider_hue: Option<tmt_cli_style::Role>,
    /// The display hue Core publishes for this identity's driver (`hue`).
    pub hue: Option<String>,
    pub model: Option<String>,
    pub context: Option<ContextUsage>,
    /// Core's `driverSupport` is `basic`: the driver reports no activity, model or
    /// runtime, so their absence is not idleness and the board says so.
    pub basic: bool,
    pub name: String,
    pub canonical: String,
}

/// The one provider color map of the board's charts and per-provider numbers, keyed on
/// the hue Core publishes for a driver: amber is orange, green keeps the default
/// foreground (`None`), cyan is blue, and neutral, unknown or missing is dim gray.
pub(super) fn provider_role(hue: Option<&str>) -> Option<tmt_cli_style::Role> {
    use tmt_cli_style::Role;
    match hue {
        Some("amber") => Some(Role::Waiting),
        Some("green") => None,
        Some("cyan") => Some(Role::Accent),
        _ => Some(Role::Dim),
    }
}

fn provider_hue(row: &serde_json::Value) -> Option<tmt_cli_style::Role> {
    use tmt_cli_style::Role;
    match row["hue"].as_str()? {
        "magenta" => Some(Role::Review),
        "cyan" => Some(Role::Link),
        "amber" => Some(Role::Waiting),
        "green" => Some(Role::Working),
        "neutral" => Some(Role::Muted),
        _ => None,
    }
}

impl Agent {
    /// The name a `tmt/` mention writes: the canonical name, which links back to this
    /// agent, or the display name when Core gave none.
    pub(super) fn mention(&self) -> &str {
        if self.canonical.is_empty() {
            &self.name
        } else {
            &self.canonical
        }
    }
    /// The plain program this identity runs instead of an agent (Core's `plainProgram`, a
    /// bounded program name, never its arguments), shown where a model would be (#5769).
    pub(super) fn plain_program(&self) -> Option<&str> {
        self.parameters["plainProgram"]
            .as_str()
            .filter(|program| !program.is_empty())
    }
}

/// A public, worker-acquired usage observation; no model-window inference.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(super) struct ContextUsage {
    pub used_tokens: u64,
    pub window_tokens: Option<u64>,
    pub observed_at_ms: u64,
}
impl ContextUsage {
    fn from_row(row: &serde_json::Value) -> Option<Self> {
        row["runningDriver"]
            .as_str()
            .filter(|driver| !driver.is_empty())?;
        let usage = &row["resume"]["usage"];
        let window_tokens = match usage.get("windowTokens") {
            None | Some(serde_json::Value::Null) => None,
            Some(value) => Some(value.as_u64().filter(|window| *window > 0)?),
        };
        Some(Self {
            used_tokens: usage["tokens"].as_u64()?,
            window_tokens,
            observed_at_ms: usage["observedAtMs"].as_u64()?,
        })
    }
}

impl Inventory {
    /// A driver's color from [`provider_role`], by the hue Core published for an
    /// identity running it. No driver (an identity without a runtime) keeps the default.
    pub(super) fn driver_role(&self, driver: &str) -> Option<tmt_cli_style::Role> {
        if driver.is_empty() {
            return None;
        }
        provider_role(
            self.agents
                .values()
                .filter(|agent| agent.runtime.as_deref() == Some(driver))
                .find_map(|agent| agent.hue.as_deref()),
        )
    }

    pub(super) fn from_listed(listed: &Result<serde_json::Value, crate::core::SquadError>) -> Self {
        // The mention picker offers agents only; a mention reads `tmt/<name>`.
        let mut candidates = BTreeMap::new();
        let mut agents = BTreeMap::new();
        if let Ok(listed) = listed {
            for row in listed["identities"].as_array().into_iter().flatten() {
                let (Some(id), Some(name)) = (row["id"].as_str(), row["name"].as_str()) else {
                    continue;
                };
                let text = |value: &serde_json::Value| {
                    value
                        .as_str()
                        .filter(|text| !text.is_empty())
                        .map(str::to_owned)
                };
                agents.insert(
                    id.to_owned(),
                    Agent {
                        parameters: serde_json::Value::Object(
                            [
                                "runningDriver",
                                "pane",
                                "driverSupport",
                                "resume",
                                "location",
                                "session",
                                "plainProgram",
                            ]
                            .into_iter()
                            .filter_map(|key| {
                                row.get(key).map(|value| (key.to_owned(), value.clone()))
                            })
                            .collect(),
                        ),
                        name: name.into(),
                        canonical: row["canonicalName"].as_str().unwrap_or("").into(),
                        runtime: text(&row["runningDriver"]),
                        provider_hue: provider_hue(row),
                        hue: text(&row["hue"]),
                        model: super::rate::resume_model(&row["resume"]).map(str::to_owned),
                        context: ContextUsage::from_row(row),
                        basic: row["driverSupport"] == "basic",
                    },
                );
                let mention = agents[id].mention().to_owned();
                let id = format!("agent:{id}");
                candidates.insert(
                    id.clone(),
                    Candidate {
                        id,
                        kind: "agent".into(),
                        label: name.into(),
                        insertion: format!("{}{mention}", super::mentions::TRIGGER),
                    },
                );
            }
        }
        let mut candidates: Vec<_> = candidates.into_values().collect();
        candidates.sort_by(|a, b| (&a.label, &a.kind, &a.id).cmp(&(&b.label, &b.kind, &b.id)));
        Self {
            generation: Default::default(),
            candidates,
            agents,
            error: listed.as_ref().err().map(ToString::to_string),
            terminals: BTreeMap::new(),
            ended_terminals: Default::default(),
            unknown_terminals: Default::default(),
        }
    }
}

#[cfg(test)]
mod tests {
    use super::Inventory;
    use serde_json::json;

    #[test]
    fn provider_colors_follow_the_published_hue() {
        use tmt_cli_style::Role;
        for (hue, role) in [
            (Some("amber"), Some(Role::Waiting)),
            (Some("green"), None),
            (Some("cyan"), Some(Role::Accent)),
            (Some("neutral"), Some(Role::Dim)),
            (Some("magenta"), Some(Role::Dim)),
            (None, Some(Role::Dim)),
        ] {
            assert_eq!(super::provider_role(hue), role, "{hue:?}");
        }
        let inventory = Inventory::from_listed(&Ok(json!({"identities": [
            {"id": "a", "name": "a", "runningDriver": "first", "hue": "amber"},
            {"id": "b", "name": "b", "runningDriver": "second"},
        ]})));
        assert_eq!(inventory.driver_role("first"), Some(Role::Waiting));
        assert_eq!(inventory.driver_role("second"), Some(Role::Dim));
        assert_eq!(inventory.driver_role("absent"), Some(Role::Dim));
        assert_eq!(inventory.driver_role(""), None);
    }

    #[test]
    fn provider_hue_accepts_public_roles_and_ignores_unrecognized_values() {
        use tmt_cli_style::Role;

        for (hue, expected) in [
            (json!("amber"), Some(Role::Waiting)),
            (json!("green"), Some(Role::Working)),
            (json!("magenta"), Some(Role::Review)),
            (json!("cyan"), Some(Role::Link)),
            (json!("neutral"), Some(Role::Muted)),
            (json!("#ff0044"), None),
            (json!(null), None),
        ] {
            let inventory = Inventory::from_listed(&Ok(json!({
                "identities": [{"id":"agent-id", "name":"worker", "hue":hue}]
            })));
            assert_eq!(inventory.agents["agent-id"].provider_hue, expected);
        }
    }

    #[test]
    fn agent_model_is_the_last_completed_turn_then_the_starting_hook_then_unknown() {
        let listed = Ok(json!({"identities": [
            {"id": "a", "name": "switched", "runningDriver": "claude",
             "resume": {"model": "start", "consumption": {"modelId": "later"}}},
            {"id": "b", "name": "no-turn-yet", "resume": {"model": "start"}},
            {"id": "c", "name": "unusable", "resume": {"consumption": {"modelId": ""}}},
            {"id": "d", "name": "no-resume"},
        ]}));
        let inventory = Inventory::from_listed(&listed);
        let model = |id: &str| inventory.agents[id].model.as_deref();
        assert_eq!(model("a"), Some("later"));
        assert_eq!(model("b"), Some("start"));
        assert_eq!(model("c"), None);
        assert_eq!(model("d"), None);
        assert_eq!(inventory.agents["a"].runtime.as_deref(), Some("claude"));
    }

    #[test]
    fn only_a_listed_plain_program_marks_a_plain_shell() {
        let listed = Ok(json!({"identities": [
            {"id": "a", "name": "sh-1", "plainProgram": "zsh"},
            {"id": "b", "name": "agent", "runningDriver": "codex"},
            {"id": "c", "name": "odd", "plainProgram": 1},
            {"id": "d", "name": "blank", "plainProgram": ""},
        ]}));
        let inventory = Inventory::from_listed(&listed);
        let plain = |id: &str| inventory.agents[id].plain_program();
        assert_eq!(plain("a"), Some("zsh"));
        assert_eq!((plain("b"), plain("c"), plain("d")), (None, None, None));
    }

    #[test]
    fn only_an_exact_basic_driver_support_marks_an_agent_basic() {
        let listed = Ok(json!({"identities": [
            {"id": "a", "name": "pi-1", "driverSupport": "basic"},
            {"id": "b", "name": "claude-1", "driverSupport": "full",
             "runningDriver": "claude", "resume": {"model": "m"}},
            {"id": "c", "name": "unknown"},
            {"id": "d", "name": "odd", "driverSupport": "Basic"},
            {"id": "e", "name": "typed", "driverSupport": 1},
        ]}));
        let inventory = Inventory::from_listed(&listed);
        let basic = |id: &str| inventory.agents[id].basic;
        assert!(basic("a"));
        assert!(!basic("b") && !basic("c") && !basic("d") && !basic("e"));
        // The marker adds no runtime or model: those stay absent, never invented.
        assert_eq!(inventory.agents["a"].runtime, None);
        assert_eq!(inventory.agents["a"].model, None);
    }
}

#[cfg(test)]
mod context_tests {
    use super::*;
    use serde_json::json;
    #[test]
    fn context_is_a_running_driver_observation_not_a_model_guess() {
        let mut row =
            json!({"runningDriver":"codex","resume":{"usage":{"tokens":0,"observedAtMs":123}}});
        assert_eq!(
            ContextUsage::from_row(&row),
            Some(ContextUsage {
                used_tokens: 0,
                window_tokens: None,
                observed_at_ms: 123
            })
        );
        row["resume"]["usage"]["windowTokens"] = json!(258000);
        assert_eq!(
            ContextUsage::from_row(&row).unwrap().window_tokens,
            Some(258000)
        );
        row["runningDriver"] = serde_json::Value::Null;
        assert!(ContextUsage::from_row(&row).is_none());
        row["runningDriver"] = json!("claude");
        row["resume"]["usage"]["windowTokens"] = serde_json::Value::Null;
        assert_eq!(ContextUsage::from_row(&row).unwrap().window_tokens, None);
        row["resume"]["usage"]["observedAtMs"] = serde_json::Value::Null;
        assert!(ContextUsage::from_row(&row).is_none());
    }
}
