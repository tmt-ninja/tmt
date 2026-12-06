//! An advisory cache-only gate. A candidate is never a claim: the warm path
//! must validate the current data root and roster, then observe under the lock.

use super::{age, cache, digest, read_cache};
use crate::{config::Config, reminder::Trace, squad::Squad};
use serde_json::Value;
use std::{fs, path::PathBuf, time::Instant};

pub struct Candidate {
    pub config: PathBuf,
    pub squad: Squad,
    pub cache_age_ms: u64,
}

/// Cold, disabled, fresh and already-claimed observations call no core and
/// acquire no room lock. Ordinary ls/board observations prime this cache.
pub fn candidates(lead: &str, now: u64, deadline: Instant, trace: Trace) -> Vec<Candidate> {
    candidates_at(cache::directory("staleness"), lead, now, deadline, trace)
}

pub(super) fn candidates_at(
    directory: Option<PathBuf>,
    lead: &str,
    now: u64,
    deadline: Instant,
    trace: Trace,
) -> Vec<Candidate> {
    let mut result = Vec::new();
    let Some(entries) = directory.and_then(|path| fs::read_dir(path).ok()) else {
        trace.gate("cache-directory", None, "not-attempted");
        return result;
    };
    for entry in entries.take(128) {
        if Instant::now() >= deadline {
            trace.gate("cache-deadline", None, "not-attempted");
            break;
        }
        let Ok(entry) = entry else { continue };
        let path = entry.path();
        if path.extension().is_none_or(|extension| extension != "json") {
            continue;
        }
        let Some(document) = read_cache(&path) else {
            trace.gate("cache-read", None, "not-attempted");
            continue;
        };
        let cache_age = document["observedAtMs"]
            .as_u64()
            .and_then(|at| now.checked_sub(at));
        if document["leadId"] != lead {
            trace.gate("cache-lead", cache_age, "not-attempted");
            continue;
        }
        let Some(cache_age_ms) = cache_age else {
            trace.gate("cache-time", None, "not-attempted");
            continue;
        };
        let (Some(config), Some(name), Some(room_id)) = (
            document["source"]["config"].as_str(),
            document["source"]["squad"].as_str(),
            document["source"]["roomId"].as_str(),
        ) else {
            trace.gate("cache-source", cache_age, "not-attempted");
            continue;
        };
        let config = PathBuf::from(config);
        if !config.is_absolute()
            || !crate::squad::valid_name(name)
            || !crate::config::uuid_like(room_id)
        {
            trace.gate("cache-source", cache_age, "not-attempted");
            continue;
        }
        let expected = format!(
            "{}-{room_id}.json",
            digest(config.as_os_str().as_encoded_bytes())
        );
        if path
            .file_name()
            .is_none_or(|name| name != expected.as_str())
        {
            trace.gate("cache-file-scope", cache_age, "not-attempted");
            continue;
        }
        if Instant::now() >= deadline {
            trace.gate("cache-deadline", cache_age, "not-attempted");
            break;
        }
        let Ok(settings) = Config::read(config.clone()).and_then(|config| config.reminders(name))
        else {
            trace.gate("cache-settings", cache_age, "not-attempted");
            continue;
        };
        if !settings.enabled {
            trace.gate("cache-disabled", cache_age, "not-attempted");
            continue;
        }
        let pending = |record: &Value, needs_activity: bool| {
            if record["claimed"] == true {
                return false;
            }
            let Some(since) = record["sinceMs"].as_u64() else {
                return false;
            };
            let observed = age(since, now, settings, &record["reasons"]);
            observed["state"] == "stale"
                && (!needs_activity || observed["activityAfterUpdate"] == true)
        };
        if (document["notes"]["leadId"] == lead && pending(&document["notes"], false))
            || document["members"]
                .as_object()
                .is_some_and(|members| members.values().any(|row| pending(row, true)))
        {
            result.push(Candidate {
                config,
                squad: Squad {
                    name: name.into(),
                    room_id: room_id.into(),
                },
                cache_age_ms,
            });
        } else if trace.enabled() {
            let previously_claimed = document["notes"]["claimed"] == true
                || document["members"].as_object().is_some_and(|members| {
                    members.values().any(|record| record["claimed"] == true)
                });
            trace.gate(
                "cache-not-pending",
                cache_age,
                if previously_claimed {
                    "previously-claimed"
                } else {
                    "not-attempted"
                },
            );
        }
    }
    result.sort_by(|a, b| (&a.config, &a.squad.name).cmp(&(&b.config, &b.squad.name)));
    result
}
