//! The price table Digest quotes with: standard list prices per model for four token
//! classes (uncached input, cached input, cache writes, output), never historical bills.
//! One public file, `extensions/tmt-digest/pricing/pricing-v2.json`, is embedded as the
//! built-in table and refetched anonymously by `status` (see the contract's Pricing file).

mod cache;
mod fetch;
#[cfg(test)]
mod tests;

use crate::history::MAX;
use serde::{Deserialize, Serialize};
use serde_json::{Value, json};
use std::{
    path::Path,
    sync::{OnceLock, mpsc},
    time::Duration,
};

const BUILT_IN: &str = include_str!("../../../pricing/pricing-v2.json");
const SCHEMA: &str = "tmt-digest-pricing-v2";
const BASIS: &str = "standard-list";
const MAX_MODELS: usize = 64;
const MAX_FILE_BYTES: usize = 32 * 1024;
/// Attempts are at least this far apart; a failed attempt counts.
const ATTEMPT_EVERY_MS: u64 = 30_000;
/// The fetch has its own deadline; this only bounds the wait for its thread.
const WAIT: Duration = Duration::from_millis(2_500);

/// One model's list prices in USD micros per million tokens. `input` is the uncached input
/// rate and always known; another class is null when the provider page states no rate for it.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Deserialize, Serialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
struct Rates {
    input: u64,
    // `deserialize_with` makes the key required: a class is null, never left out.
    #[serde(deserialize_with = "Option::deserialize")]
    cached_input: Option<u64>,
    #[serde(deserialize_with = "Option::deserialize")]
    cache_write: Option<u64>,
    #[serde(deserialize_with = "Option::deserialize")]
    output: Option<u64>,
}

impl Rates {
    const ZERO: Self = Self {
        input: 0,
        cached_input: Some(0),
        cache_write: Some(0),
        output: Some(0),
    };

    fn json(self) -> Value {
        json!({"input": self.input, "cachedInput": self.cached_input,
            "cacheWrite": self.cache_write, "output": self.output})
    }
}

#[derive(Clone, Debug, PartialEq, Eq, Deserialize, Serialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
struct Rate {
    model_id: String,
    /// The first UTC day this row prices, or null for no start. A model's rows have distinct
    /// starts, and each applies until the next one begins.
    #[serde(deserialize_with = "Option::deserialize")]
    effective_from: Option<String>,
    usd_micros_per_million: Rates,
    source: String,
    as_of: String,
}

/// Anthropic bills a one-hour cache write at twice the model's input rate (#7008). The
/// table's `cacheWrite` is the five-minute rate; this rule prices the one-hour part.
const ANTHROPIC_HOUR_WRITE_MULTIPLE: u64 = 2;

/// Models the owner's plan does not bill per token (#6081). They are valued at zero
/// unless a table prices them; any other model missing from the table stays unpriced.
const UNBILLED: &[&str] = &["codex-auto-review"];
/// Where the unbilled rule is recorded, as the `source` of its zero rows.
const UNBILLED_SOURCE: &str = "https://github.com/tmt-ninja/tmt/blob/main/extensions/tmt-digest/contracts/digest-v1.md#unbilled-models";

/// The billing vendors a model id belongs to, by prefix, ascending by vendor. A key is billed
/// by its vendor whichever driver spent it, so this is the spend report's `provider`.
pub const PROVIDERS: [(&str, &[&str]); 3] = [
    ("anthropic", &["claude-"]),
    ("google", &["gemini-"]),
    ("openai", &["gpt-", "codex-auto-review"]),
];

/// The billing vendor of `model`, or None for an id no prefix names.
pub fn provider_of(model: &str) -> Option<&'static str> {
    PROVIDERS
        .iter()
        .find(|(_, prefixes)| prefixes.iter().any(|prefix| model.starts_with(prefix)))
        .map(|(provider, _)| *provider)
}

/// The tokens one quote prices, as Core counts them: `input` includes the cached input and
/// the cache writes. `cache_write` is None when the source reported no cache-write count.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub struct Tokens {
    pub input: u64,
    pub cached: u64,
    pub cache_write: Option<u64>,
    /// The part of `cache_write` the source reported as written for one hour (#7008).
    pub cache_write_1h: u64,
    pub output: u64,
}

impl Tokens {
    /// Tokens priced as uncached input alone, as the avoided-input savings are.
    pub fn uncached_input(input: u64) -> Self {
        Self {
            input,
            cache_write: Some(0),
            ..Self::default()
        }
    }
}

/// A Core row's one-hour cache writes (`cacheWrite1hTokens`): absent is none, and a count
/// is part of the row's known writes. None when it is not a safe integer or outgrows them.
pub fn long_writes(row: &Value, cache_write: Option<u64>) -> Option<u64> {
    match row.get("cacheWrite1hTokens") {
        None => Some(0),
        Some(count) => count
            .as_u64()
            .filter(|n| *n == 0 || cache_write.is_some_and(|write| *n <= write)),
    }
}

/// Why a quote is a floor: the provider bills cache writes and the source reported none.
pub const CACHE_WRITE_UNREPORTED: &str = "cache_write_unreported";

/// Why a quote has no figure. The text is the report's reason id.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Unpriced {
    /// The model has no row.
    NoPrice,
    /// A class with tokens has no rate.
    ClassPriceMissing,
    /// Counts that do not add up, or arithmetic past the safe integer.
    Unsafe,
}

impl Unpriced {
    pub fn reason(self) -> &'static str {
        match self {
            Self::NoPrice => "no_price",
            Self::ClassPriceMissing => "class_price_missing",
            Self::Unsafe => "unsafe_cost",
        }
    }
}

/// One model's priced tokens. `lower_bound` marks a floor: the provider bills cache writes
/// but the source reported none, so any writes were priced at the input rate.
#[derive(Clone, Debug, PartialEq)]
pub struct Quote {
    pub usd_micros: u64,
    pub lower_bound: bool,
    json: Value,
}

impl Quote {
    pub fn json(&self) -> &Value {
        &self.json
    }
}

/// One validated price file. Equal `version`s always mean equal tables.
#[derive(Clone, Debug, PartialEq, Eq, Deserialize, Serialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
pub struct Table {
    schema: String,
    version: String,
    basis: String,
    models: Vec<Rate>,
}

impl Table {
    /// Strict parse: UTF-8 JSON with exactly the file's keys and valid values.
    pub fn parse(bytes: &[u8]) -> Option<Self> {
        if bytes.len() > MAX_FILE_BYTES {
            return None;
        }
        let table: Self = serde_json::from_slice(bytes).ok()?;
        table.valid().then_some(table)
    }

    fn valid(&self) -> bool {
        self.schema == SCHEMA
            && date(&self.version)
            && self.basis == BASIS
            && (1..=MAX_MODELS).contains(&self.models.len())
            && self.models.iter().enumerate().all(|(index, rate)| {
                rate.valid(&self.version)
                    // A model's rows are listed by start, each later than the one before
                    // (null first), so two rows never claim one day.
                    && self.models[..index].iter().all(|other| {
                        other.model_id != rate.model_id || other.effective_from < rate.effective_from
                    })
            })
    }

    /// May this table be used next to `known`? Never an older version, and a
    /// version already known is the same table: a price change takes a new version.
    fn follows(&self, known: &Self) -> bool {
        self.version > known.version || self == known
    }

    /// The model's row in effect on the UTC day of `observed_at`: the latest start on or
    /// before that day. A model with rows but none started yet has no price.
    fn rate(&self, model: &str, observed_at: u64) -> Option<(Rates, Option<&str>)> {
        let day = utc_day(observed_at);
        let mut rows = self
            .models
            .iter()
            .filter(|rate| rate.model_id == model)
            .peekable();
        if rows.peek().is_none() {
            return UNBILLED.contains(&model).then_some((Rates::ZERO, None));
        }
        rows.filter(|rate| {
            rate.effective_from
                .as_deref()
                .is_none_or(|from| from <= day.as_str())
        })
        .max_by(|a, b| a.effective_from.cmp(&b.effective_from))
        .map(|rate| (rate.usd_micros_per_million, rate.effective_from.as_deref()))
    }

    /// Prices `tokens` of `model` at this table's list rates, rounding the sum once to the
    /// nearest micro-dollar, half upward. A class with tokens needs a rate. Unreported cache
    /// writes of a model whose provider bills them separately make the quote a floor. An
    /// Anthropic model's one-hour writes take twice its input rate; every other write,
    /// including writes reported without a retention split, takes `cacheWrite`.
    pub fn quote(&self, model: &str, observed_at: u64, tokens: Tokens) -> Result<Quote, Unpriced> {
        let counts = [tokens.input, tokens.cached, tokens.output]
            .into_iter()
            .chain(tokens.cache_write);
        if observed_at > MAX
            || counts.into_iter().any(|n| n > MAX)
            || (tokens.cache_write_1h != 0
                && tokens
                    .cache_write
                    .is_none_or(|write| tokens.cache_write_1h > write))
        {
            return Err(Unpriced::Unsafe);
        }
        let (rates, effective_from) = self.rate(model, observed_at).ok_or(Unpriced::NoPrice)?;
        let hour_rate = (provider_of(model) == Some("anthropic"))
            .then(|| rates.input.checked_mul(ANTHROPIC_HOUR_WRITE_MULTIPLE))
            .flatten();
        let long = if hour_rate.is_some() {
            tokens.cache_write_1h
        } else {
            0
        };
        let uncached = tokens
            .input
            .checked_sub(tokens.cached)
            .and_then(|rest| rest.checked_sub(tokens.cache_write.unwrap_or(0)))
            .ok_or(Unpriced::Unsafe)?;
        let write = tokens.cache_write.unwrap_or(0) - long;
        let lower_bound =
            tokens.cache_write.is_none() && uncached > 0 && rates.cache_write != Some(rates.input);
        let mut sum = u128::from(uncached) * u128::from(rates.input);
        for (count, rate) in [
            (tokens.cached, rates.cached_input),
            (write, rates.cache_write),
            (long, hour_rate),
            (tokens.output, rates.output),
        ] {
            if count > 0 {
                sum += u128::from(count) * u128::from(rate.ok_or(Unpriced::ClassPriceMissing)?);
            }
        }
        let micros = u64::try_from((sum + 500_000) / 1_000_000)
            .ok()
            .filter(|n| *n <= MAX)
            .ok_or(Unpriced::Unsafe)?;
        let mut per_million = rates.json();
        per_million["cacheWrite1h"] = json!(hour_rate);
        Ok(Quote {
            usd_micros: micros,
            lower_bound,
            json: json!({
                "usdMicros": micros, "modelId": model, "modelObservedAtMs": observed_at,
                "pricingVersion": self.version, "effectiveFrom": effective_from,
                "tokens": {"uncachedInput": uncached, "cachedInput": tokens.cached,
                    "cacheWrite": tokens.cache_write, "cacheWrite1h": long,
                    "output": tokens.output},
                "usdMicrosPerMillion": per_million,
                "lowerBound": lower_bound,
                "lowerBoundReason": lower_bound.then_some(CACHE_WRITE_UNREPORTED),
            }),
        })
    }

    /// Every UTC midnight on which a model's row takes effect, ascending: the instants at
    /// which a dated quote can change.
    pub fn rate_starts(&self) -> Vec<u64> {
        let starts: std::collections::BTreeSet<u64> = self
            .models
            .iter()
            .filter_map(|rate| rate.effective_from.as_deref().and_then(day_start_ms))
            .collect();
        starts.into_iter().collect()
    }

    pub(crate) fn document(&self) -> Value {
        let rows = self.models.iter().map(|rate| {
            json!({"modelId": rate.model_id, "effectiveFrom": rate.effective_from,
                "usdMicrosPerMillion": rate.usd_micros_per_million.json(),
                "source": rate.source, "asOf": rate.as_of})
        });
        let unbilled = UNBILLED
            .iter()
            .filter(|model| !self.models.iter().any(|rate| rate.model_id == **model))
            .map(|model| {
                json!({"modelId": model, "effectiveFrom": null,
                    "usdMicrosPerMillion": Rates::ZERO.json(),
                    "source": UNBILLED_SOURCE, "asOf": self.version})
            });
        // The table's date is its newest verification: no row is newer than the version.
        let as_of = self.models.iter().map(|rate| &rate.as_of).max();
        json!({"version": self.version, "asOf": as_of, "basis": self.basis,
            "models": rows.chain(unbilled).collect::<Vec<_>>()})
    }
}

impl Rate {
    fn valid(&self, version: &str) -> bool {
        let id = self.model_id.as_bytes();
        let rates = self.usd_micros_per_million;
        (1..=64).contains(&id.len())
            && id
                .iter()
                .all(|c| c.is_ascii_alphanumeric() || matches!(c, b'.' | b'_' | b'-'))
            && [rates.input]
                .into_iter()
                .chain(rates.cached_input)
                .chain(rates.cache_write)
                .chain(rates.output)
                .all(|rate| rate <= MAX)
            && self.source.starts_with("https://")
            && self.source.len() <= 256
            && self.source.bytes().all(|c| (0x21..=0x7e).contains(&c))
            && date(&self.as_of)
            && self.as_of.as_str() <= version
            && self.effective_from.as_deref().is_none_or(date)
    }
}

/// The UTC calendar day of a millisecond time, as `YYYY-MM-DD` (Hinnant's civil-from-days).
fn utc_day(ms: u64) -> String {
    let days = i64::try_from(ms / 86_400_000).unwrap_or(i64::MAX / 2) + 719_468;
    let era = days.div_euclid(146_097);
    let day_of_era = days.rem_euclid(146_097);
    let year_of_era =
        (day_of_era - day_of_era / 1_460 + day_of_era / 36_524 - day_of_era / 146_096) / 365;
    let day_of_year = day_of_era - (365 * year_of_era + year_of_era / 4 - year_of_era / 100);
    let shifted = (5 * day_of_year + 2) / 153;
    let day = day_of_year - (153 * shifted + 2) / 5 + 1;
    let month = if shifted < 10 {
        shifted + 3
    } else {
        shifted - 9
    };
    let year = year_of_era + era * 400 + i64::from(month <= 2);
    format!("{year:04}-{month:02}-{day:02}")
}

/// The UTC midnight starting a real `YYYY-MM-DD` date, in Unix milliseconds: the inverse
/// of `utc_day`.
pub(crate) fn day_start_ms(text: &str) -> Option<u64> {
    if !date(text) {
        return None;
    }
    let part = |range: std::ops::Range<usize>| text[range].parse::<i64>().ok();
    let (year, month, day) = (part(0..4)?, part(5..7)?, part(8..10)?);
    let year = if month <= 2 { year - 1 } else { year };
    let era = year.div_euclid(400);
    let year_of_era = year.rem_euclid(400);
    let shifted = if month > 2 { month - 3 } else { month + 9 };
    let day_of_year = (153 * shifted + 2) / 5 + day - 1;
    let day_of_era = year_of_era * 365 + year_of_era / 4 - year_of_era / 100 + day_of_year;
    let days = era * 146_097 + day_of_era - 719_468;
    u64::try_from(days).ok()?.checked_mul(86_400_000)
}

/// A real `YYYY-MM-DD` date, as the file's `version` and `asOf` are.
fn date(text: &str) -> bool {
    let number = |range: std::ops::Range<usize>| {
        text.get(range)
            .filter(|part| part.bytes().all(|c| c.is_ascii_digit()))
            .and_then(|part| part.parse::<u32>().ok())
    };
    let bytes = text.as_bytes();
    if bytes.len() != 10 || bytes[4] != b'-' || bytes[7] != b'-' {
        return false;
    }
    let (Some(year), Some(month), Some(day)) = (number(0..4), number(5..7), number(8..10)) else {
        return false;
    };
    let leap = year % 4 == 0 && (year % 100 != 0 || year % 400 == 0);
    let days = match month {
        1 | 3 | 5 | 7 | 8 | 10 | 12 => 31,
        4 | 6 | 9 | 11 => 30,
        2 if leap => 29,
        2 => 28,
        _ => return false,
    };
    year >= 2000 && (1..=days).contains(&day)
}

/// The table compiled into this build; the tests prove it parses.
pub fn built_in() -> &'static Table {
    static TABLE: OnceLock<Table> = OnceLock::new();
    TABLE.get_or_init(|| {
        Table::parse(BUILT_IN.as_bytes()).expect("the embedded price file is valid")
    })
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Origin {
    Fetched,
    Cached,
    BuiltIn,
}

/// The table in use for one status document and where it came from.
#[derive(Clone, Debug)]
pub struct Resolved {
    table: Table,
    origin: Origin,
    fetched_at_ms: Option<u64>,
}

impl Resolved {
    pub fn built_in() -> Self {
        Self {
            table: built_in().clone(),
            origin: Origin::BuiltIn,
            fetched_at_ms: None,
        }
    }

    /// The usage read never fetches or writes the cache. Status owns its refresh.
    pub fn read_only(root: &Path) -> Self {
        cache::read(root)
            .as_ref()
            .and_then(Self::cached)
            .unwrap_or_else(Self::built_in)
    }

    pub fn table(&self) -> &Table {
        &self.table
    }

    /// The status document's `pricing` object.
    pub fn document(&self) -> Value {
        let mut document = self.table.document();
        document["origin"] = match self.origin {
            Origin::Fetched => "fetched",
            Origin::Cached => "cached",
            Origin::BuiltIn => "built-in",
        }
        .into();
        if let Some(time) = self.fetched_at_ms {
            document["fetchedAtMs"] = time.into();
        }
        document
    }

    /// The cached file, when it still follows the built-in table.
    fn cached(state: &cache::State) -> Option<Self> {
        let table = state
            .file
            .as_ref()
            .filter(|file| file.follows(built_in()))?;
        Some(Self {
            table: table.clone(),
            origin: Origin::Cached,
            fetched_at_ms: state.fetched_at_ms,
        })
    }
}

/// One fetch started alongside the Core read and joined before prices are used.
pub struct Lookup {
    fallback: Resolved,
    pending: Option<mpsc::Receiver<Option<Resolved>>>,
}

impl Lookup {
    pub fn start(root: &Path, now: u64) -> Self {
        Self::begin(root, now, fetch::target())
    }

    fn begin(root: &Path, now: u64, target: Option<fetch::Target>) -> Self {
        let state = cache::read(root);
        let fallback = state
            .as_ref()
            .and_then(Resolved::cached)
            .unwrap_or_else(Resolved::built_in);
        let due = state.as_ref().is_none_or(|state| state.due(now));
        let Some(target) = target.filter(|_| due) else {
            return Self {
                fallback,
                pending: None,
            };
        };
        let (sender, receiver) = mpsc::channel();
        let root = root.to_owned();
        std::thread::spawn(move || {
            let _ = sender.send(attempt(&root, now, &target, state));
        });
        Self {
            fallback,
            pending: Some(receiver),
        }
    }

    /// The fetched table, or the cache and then the built-in table when the fetch
    /// failed, was dropped or is still running after its deadline.
    pub fn finish(self) -> Resolved {
        self.pending
            .and_then(|pending| pending.recv_timeout(WAIT).ok())
            .flatten()
            .unwrap_or(self.fallback)
    }
}

fn attempt(
    root: &Path,
    now: u64,
    target: &fetch::Target,
    state: Option<cache::State>,
) -> Option<Resolved> {
    let known = state.as_ref().and_then(|state| state.file.as_ref());
    let fetched = fetch::get(target)
        .and_then(|bytes| Table::parse(&bytes))
        .filter(|table| {
            table.follows(built_in()) && known.is_none_or(|known| table.follows(known))
        });
    let next = match &fetched {
        Some(table) => cache::State {
            attempted_at_ms: now,
            fetched_at_ms: Some(now),
            file: Some(table.clone()),
        },
        // A failed attempt keeps the last file that still follows the built-in table.
        None => {
            let kept = state.as_ref().filter(|state| {
                state
                    .file
                    .as_ref()
                    .is_some_and(|file| file.follows(built_in()))
            });
            cache::State {
                attempted_at_ms: now,
                fetched_at_ms: kept.and_then(|state| state.fetched_at_ms),
                file: kept.and_then(|state| state.file.clone()),
            }
        }
    };
    // Best effort: without a cache the next status simply asks again.
    let _ = cache::write(root, &next);
    fetched.map(|table| Resolved {
        table,
        origin: Origin::Fetched,
        fetched_at_ms: Some(now),
    })
}
