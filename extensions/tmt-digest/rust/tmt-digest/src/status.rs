//! One read-only Core observation, projected into Digest's public status contract.

use crate::{
    core::{Core, Error},
    settings::{DigestConfig, MemberSetting, Mode, canonical_uuid},
};
use serde_json::{Value, json};
use std::time::{Duration, Instant};

const MAX_NUMBER: u64 = 9_007_199_254_740_991;

pub fn execute(window: crate::history::Window, buckets: Option<u64>) -> Result<Value, Error> {
    let core = Core::discover()?.until(Instant::now() + Duration::from_secs(15));
    let settings = DigestConfig::load(&core.settings_path()?)?;
    let identities = inventory(&core.json(&["identity", "ls"])?)?;
    // The price fetch runs while Core is read and is joined before prices are used.
    let root = core.data_root().ok();
    let lookup = root
        .as_deref()
        .zip(crate::tick::now_ms().ok())
        .map(|(root, now)| crate::pricing::Lookup::start(root, now));
    let mut stats = Vec::with_capacity(identities.len());
    for batch in identities.chunks(256) {
        let ids: Vec<_> = batch.iter().map(|(id, _)| id.as_str()).collect();
        let document = core.api("digest.stats.show", json!({"identities":ids}));
        // Failed or mismatched observations never turn known identities into an empty list.
        let rows = document
            .as_ref()
            .ok()
            .and_then(|value| value["stats"].as_array());
        let matched = rows.filter(|rows| {
            rows.len() == ids.len()
                && rows
                    .iter()
                    .zip(&ids)
                    .all(|(row, id)| row["identityId"] == *id)
        });
        stats.extend(
            (0..batch.len()).map(|index| matched.and_then(|rows| Observation::parse(&rows[index]))),
        );
    }
    let now = crate::tick::now_ms()?;
    let mut document = project(&settings, &identities, &stats, now)?;
    let prices = lookup.map_or_else(crate::pricing::Resolved::built_in, |lookup| lookup.finish());
    document["pricing"] = prices.document();
    document["global"] = global(&settings);
    document["tick"] = json!({"lastAtMs": root.as_deref().and_then(crate::tick::last_tick_ms)});
    let history = root.and_then(|root| crate::history::Store::open(&root, false).ok().flatten());
    if let Some(mut history) = history {
        for (row, observation) in document["members"]
            .as_array_mut()
            .expect("projected rows")
            .iter_mut()
            .zip(&stats)
        {
            let id = row["identityId"].as_str().expect("projected id").to_owned();
            row["savings"] = history
                .status(
                    &id,
                    (window, buckets),
                    now,
                    observation.and_then(|stats| stats.delivered),
                    prices.table(),
                )
                .unwrap_or(Value::Null);
            row["lastDelivery"] = history.last_delivery(&id).unwrap_or(Value::Null);
        }
    }
    Ok(document)
}

/// The one switch and the default it would restore, as the Ops board labels it.
fn global(settings: &DigestConfig) -> Value {
    let default = settings.default.text();
    let enabled = settings.enabled();
    json!({"enabled":enabled,"default":default,
        "text":if enabled { format!("Digest: on ({default})") } else { "Digest: off".into() }})
}

fn invalid() -> Error {
    Error::new(
        "CORE_RESPONSE_INVALID",
        "Core returned an invalid identity inventory",
    )
}
pub(crate) fn inventory(document: &Value) -> Result<Vec<(String, String)>, Error> {
    let mut identities = document["identities"]
        .as_array()
        .ok_or_else(invalid)?
        .iter()
        .map(|row| {
            let id = row["id"]
                .as_str()
                .filter(|id| canonical_uuid(id))
                .ok_or_else(invalid)?;
            let name = row["name"].as_str().ok_or_else(invalid)?;
            Ok((id.to_owned(), name.to_owned()))
        })
        .collect::<Result<Vec<_>, Error>>()?;
    identities.sort_by(|a, b| a.0.cmp(&b.0));
    if identities.windows(2).any(|pair| pair[0].0 == pair[1].0) {
        return Err(invalid());
    }
    Ok(identities)
}

#[derive(Clone, Copy)]
struct Observation {
    held: u64,
    observed: u64,
    age: Option<u64>,
    delivered: Option<u64>,
    next_eligible: Option<u64>,
}
impl Observation {
    fn parse(value: &Value) -> Option<Self> {
        let number = |key: &str| value[key].as_u64().filter(|n| *n <= MAX_NUMBER);
        Some(Self {
            held: number("heldCount")?,
            delivered: number("deliveredDigests"),
            next_eligible: number("nextEligibleAtMs"),
            observed: number("observedAtMs")?,
            age: if value.get("oldestHeldAgeMs")?.is_null() {
                None
            } else {
                Some(number("oldestHeldAgeMs")?)
            },
        })
    }
}

fn project(
    settings: &DigestConfig,
    identities: &[(String, String)],
    observations: &[Option<Observation>],
    now: u64,
) -> Result<Value, Error> {
    if now > MAX_NUMBER {
        return Err(Error::new(
            "DIGEST_CLOCK_INVALID",
            "Status timestamp is not JS-safe",
        ));
    }
    let members = identities
        .iter()
        .zip(observations)
        .map(|((id, name), observation)| member(settings, id, name, *observation, now))
        .collect::<Result<Vec<_>, _>>()?;
    Ok(json!({"version":1,"observedAtMs":now,"members":members}))
}

fn member(
    settings: &DigestConfig,
    id: &str,
    name: &str,
    observation: Option<Observation>,
    now: u64,
) -> Result<Value, Error> {
    let setting = settings.member_setting(id)?;
    let mode = settings.effective(id)?;
    let inherited = setting == MemberSetting::Default;
    let value = if inherited {
        "default".into()
    } else {
        normalized(&mode)
    };
    let interval = match mode {
        Mode::Interval { milliseconds, .. } => Some(milliseconds),
        _ => None,
    };
    // The hold ends at the oldest message plus this long, or at this many messages.
    let caps = (mode == Mode::Auto)
        .then(|| settings.auto_caps(id))
        .transpose()?;
    let hold = interval.or(caps.map(|caps| caps.max_wait_ms));
    let limit = caps.map_or(settings.flush_count as u64, |caps| caps.max_count);
    let held = observation.map(|stats| stats.held);
    let deadline = observation
        .filter(|stats| stats.held > 0)
        .and_then(|stats| {
            stats
                .observed
                .checked_sub(stats.age?)
                .and_then(|oldest| oldest.checked_add(hold?))
                .filter(|deadline| *deadline <= MAX_NUMBER)
        });
    let time = if hold.is_some() && held.is_some_and(|n| n >= limit) {
        Some(0)
    } else {
        deadline.map(|deadline| deadline.saturating_sub(now))
    };
    let mut labels = vec![
        json!({"text":mode_label(&mode),"colorClass":if mode == Mode::Off {"dim"} else {"text"},
        "action":choose(&settings.default,&mode,id,&value)}),
    ];
    if let Some(count) = held.filter(|n| *n > 0) {
        labels.push(label(format!("{count} held"), "muted"));
    }
    if mode != Mode::Off && held != Some(0) {
        let (text, color) = match held {
            None => ("Unknown".into(), "dim"),
            Some(_) => match time {
                None => ("Unknown".into(), "dim"),
                Some(0) => ("Due now".into(), "waiting"),
                Some(ms) if mode == Mode::Auto => (format!("Latest in {}", clock(ms)), "muted"),
                Some(ms) => (format!("In {}", countdown(ms)), "muted"),
            },
        };
        labels.push(label(text, color));
    }
    let mut row = json!({"identityId":id,"name":name,
        "mode":match mode { Mode::Auto => "auto", Mode::Off => "off", Mode::Interval {..} => "interval" },
        "intervalMs":interval,"settingSource":if inherited {"default"} else {"member"},
        "settingValue":value,"heldCount":held,"statsObservedAtMs":observation.map(|stats| stats.observed),
        "oldestHeldAgeMs":observation.and_then(|stats| stats.age),"deliveredDigests":observation.and_then(|stats| stats.delivered),
        "nextSendAtMs":deadline,"timeToSendMs":time,"savings":null,"lastDelivery":null,"labels":labels,
        "nextEligibleAtMs":observation.and_then(|stats| stats.next_eligible),
        "ownerBypass":owner_bypass(settings, id, &mode)});
    if let Some(caps) = caps {
        row["autoCaps"] = json!({"maxWaitMs":caps.max_wait_ms,"maxCount":caps.max_count});
    }
    if !inherited {
        if let Some(setter) = settings.setter(id) {
            row["setByIdentityId"] = json!(setter);
        }
        if let Some(at) = settings.set_at_ms(id) {
            row["setAtMs"] = json!(at);
        }
    }
    Ok(row)
}
/// Whether a recorded owner's messages pass this member's hold. A member whose
/// setting names no setter other than itself owns its own hold, so only `--urgent`
/// passes; `off` holds nothing, so the question does not arise.
fn owner_bypass(settings: &DigestConfig, id: &str, mode: &Mode) -> Value {
    if *mode == Mode::Off {
        return Value::Null;
    }
    json!(
        settings
            .recorded_setter(id)
            .is_some_and(|setter| setter != id)
    )
}
fn label(text: impl Into<String>, color: &str) -> Value {
    json!({"text":text.into(),"colorClass":color,"action":null})
}
fn duration(ms: u64) -> String {
    for (unit, suffix) in [
        (86_400_000, "d"),
        (3_600_000, "h"),
        (60_000, "m"),
        (1000, "s"),
        (1, "ms"),
    ] {
        if ms.is_multiple_of(unit) {
            return format!("{}{suffix}", ms / unit);
        }
    }
    unreachable!("every integer is an exact millisecond duration")
}
/// `m:ss`, or `h:mm:ss` past an hour: the exact time left, rounded up to the second.
fn clock(ms: u64) -> String {
    let seconds = ms.div_ceil(1000);
    match seconds {
        0..3600 => format!("{}:{:02}", seconds / 60, seconds % 60),
        _ => format!(
            "{}:{:02}:{:02}",
            seconds / 3600,
            seconds / 60 % 60,
            seconds % 60
        ),
    }
}
fn countdown(ms: u64) -> String {
    // Round in seconds first: the JS-safe upper bound may round above MAX_NUMBER ms.
    let seconds = ms.div_ceil(1000);
    for (unit, suffix) in [(86_400, "d"), (3600, "h"), (60, "m"), (1, "s")] {
        if seconds.is_multiple_of(unit) {
            return format!("{}{suffix}", seconds / unit);
        }
    }
    unreachable!("every integer is an exact second duration")
}
fn normalized(mode: &Mode) -> String {
    match mode {
        Mode::Interval { milliseconds, .. } => duration(*milliseconds),
        _ => mode.text().into(),
    }
}
fn mode_label(mode: &Mode) -> String {
    match mode {
        Mode::Auto => "Auto".into(),
        Mode::Off => "Off".into(),
        Mode::Interval { milliseconds, .. } => format!("Every {}", duration(*milliseconds)),
    }
}
fn choose(default: &Mode, mode: &Mode, id: &str, current: &str) -> Value {
    let mut options = vec![
        json!({"label":format!("Default ({})",mode_label(default)),"value":"default"}),
        json!({"label":"Auto","value":"auto"}),
    ];
    const PRESETS: [&str; 5] = ["1m", "5m", "10m", "30m", "1h"];
    options.extend(
        PRESETS
            .iter()
            .map(|value| json!({"label":format!("Every {value}"),"value":value})),
    );
    let custom = normalized(mode);
    if matches!(mode, Mode::Interval { .. }) && !PRESETS.contains(&custom.as_str()) {
        options.push(json!({"label":format!("Every {custom} (custom)"),"value":custom}));
    }
    options.push(json!({"label":"Off","value":"off"}));
    json!({"kind":"choose","options":options,"current":current,"argv":["digest",id,"{value}"]})
}

#[cfg(test)]
#[path = "status/tests.rs"]
mod tests;
