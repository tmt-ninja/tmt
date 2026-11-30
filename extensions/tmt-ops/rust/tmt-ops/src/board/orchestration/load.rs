//! Public API reads, kept on the existing selected lane.
use super::model::{Overview, Query, Route, Sending, Snapshot, TalkPair};
use crate::core::{Core, SquadError};
use serde_json::{Value, json};

#[derive(Clone, Debug, PartialEq, Eq)]
pub(in crate::board) struct Read {
    pub query: Query,
    pub cursor: Option<u64>,
    pub follow_now: bool,
}
#[derive(Debug)]
pub(in crate::board) enum Observation {
    /// Boxed: a snapshot is far larger than the other outcomes.
    Ready(Box<Snapshot>),
    Unavailable,
    Failed(String),
}
impl Read {
    pub fn complete(&self, core: &Core) -> Observation {
        let mut observation = self.read_with(|operation, input| core.api(operation, input));
        if let Observation::Ready(snapshot) = &mut observation {
            let owner = crate::digest_owner::read(core).map_err(|error| error.message);
            if let Some(owner) = owner
                .as_ref()
                .ok()
                .and_then(|document| document.owner.as_ref())
            {
                let read = super::super::recent_responses::AnswerRead {
                    key: (None, owner.id.clone()),
                    before: None,
                    held: None,
                    rebuild: false,
                };
                if let super::super::recent_responses::Observation::Observed(page) =
                    read.read_with(|operation, input| core.api(operation, input).ok())
                    && let Some(timeline) = &page.timeline
                {
                    snapshot.owner_talk = super::super::digest_owner::exchanges(timeline);
                }
            }
            snapshot.owner = Some(owner);
        }
        observation
    }
    /// The `routes` pages and the `talks` view for the same members. An older Core refuses
    /// an unknown view (`ORCH_INPUT_INVALID`): that view is not available, never an error.
    fn sending(
        &self,
        api: &mut impl FnMut(&str, Value) -> Result<Value, SquadError>,
    ) -> Result<Sending, String> {
        let mut sending = Sending::default();
        let view = |name: &str, after: Option<&str>| {
            let mut input = json!({"view": name, "limit": ROUTES_PAGE});
            if !self.query.member.is_empty() {
                input["memberQuery"] = self.query.member.clone().into();
            }
            if name == "routes" && !self.follow_now {
                input["atMs"] = self.query.at_ms.into();
            }
            if let Some(after) = after {
                input["after"] = after.into();
            }
            input
        };
        let mut routes = std::collections::BTreeMap::new();
        let mut after: Option<String> = None;
        let mut available = true;
        for page in 0..ROUTES_PAGES {
            let value = match api("orchestration.read", view("routes", after.as_deref())) {
                Ok(value) => value,
                Err(error) if page == 0 && unknown_view(&error) => {
                    available = false;
                    break;
                }
                // More selected members than one matrix covers: say so, show none.
                Err(error) if error.code == "ORCH_LIMIT" => {
                    sending.truncated = true;
                    break;
                }
                Err(error) => return Err(error.message),
            };
            for row in value["routes"]
                .as_array()
                .ok_or("Invalid Orchestration routes.")?
            {
                let (key, route) = Route::read(row).ok_or("Invalid Orchestration route.")?;
                routes.insert(key, route);
            }
            after = value["nextAfter"].as_str().map(str::to_owned);
            if after.is_none() {
                break;
            }
            sending.truncated = page + 1 == ROUTES_PAGES;
        }
        sending.routes = available.then_some(routes);
        let mut pairs = Vec::new();
        let mut after = None;
        for page in 0..ROUTES_PAGES {
            let value = match api("orchestration.read", view("talks", after.as_deref())) {
                Ok(value) => value,
                Err(error) if page == 0 && unknown_view(&error) => return Ok(sending),
                Err(error) => return Err(error.message),
            };
            if page == 0 {
                sending.leads = value["leads"].as_array().map(|rows| {
                    rows.iter()
                        .filter(|row| row["retired"].as_bool() == Some(false))
                        .filter_map(|row| row["identityId"].as_str().map(str::to_owned))
                        .collect()
                });
            }
            for row in value["pairs"]
                .as_array()
                .ok_or("Invalid Orchestration talks.")?
            {
                pairs.push(TalkPair::read(row).ok_or("Invalid Orchestration talk pair.")?);
            }
            after = value["nextAfter"].as_str().map(str::to_owned);
            if after.is_none() {
                break;
            }
            sending.talks_truncated = page + 1 == ROUTES_PAGES;
        }
        sending.talks = Some(pairs);
        Ok(sending)
    }
    pub(super) fn read_with(
        &self,
        mut api: impl FnMut(&str, Value) -> Result<Value, SquadError>,
    ) -> Observation {
        let capabilities = match api("capabilities", json!({})) {
            Ok(value) => value,
            Err(error) if error.code == "API_INPUT_INVALID" => return Observation::Unavailable,
            Err(error) => return Observation::Failed(error.message),
        };
        let Some(operations) = capabilities["operations"].as_array() else {
            return Observation::Failed("Invalid Core capability observation.".into());
        };
        let supports = |operation: &str| operations.iter().any(|v| v.as_str() == Some(operation));
        if !supports("orchestration.read") {
            return Observation::Unavailable;
        }
        let result = api("orchestration.read", self.query.input())
            .map_err(|e| e.message)
            .and_then(Overview::decode)
            .and_then(|document| {
                let sending = self.sending(&mut api)?;
                // A failed jobs read stays in the Jobs section; the rest of the tab still shows.
                let jobs = crate::cron_service::rows::read(&mut api);
                Snapshot::new(document, sending, supports("orchestration.write"), jobs)
            });
        match result {
            Ok(value) => Observation::Ready(Box::new(value)),
            Err(error) => Observation::Failed(error),
        }
    }
}

/// One `routes` page; the bounded read covers up to `ROUTES_PAGES` pages.
const ROUTES_PAGE: u64 = 256;
const ROUTES_PAGES: usize = 32;
fn unknown_view(error: &SquadError) -> bool {
    error.code == "ORCH_INPUT_INVALID"
}
