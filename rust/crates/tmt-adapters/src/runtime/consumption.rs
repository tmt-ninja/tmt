//! Driver-owned completed-request counters. Claude tracks appended records,
//! not context growth; Codex reports cumulative counters itself. The source
//! formats are unofficial, and evidence loss establishes a new baseline.
use super::transcript;
mod attribution;
mod credits;
pub mod family;
mod rate_limits;
pub use attribution::ModelUsage;
pub(crate) use attribution::valid_service_tier;
pub use credits::Credits;
pub(crate) use rate_limits::timestamp_ms;
pub use rate_limits::{AccountLimits, NoLimits, RateAccount, RateLimits, Window as RateWindow};
pub(crate) const MAX_MODELS: usize = 4;
use serde::{Deserialize, Serialize};
use serde_json::{Value, json};
use sha2::{Digest, Sha256};
use std::{
    io::{BufRead, BufReader, Read, Seek, SeekFrom},
    os::unix::fs::MetadataExt,
    path::Path,
    time::Instant,
};
use tmt_core::limits::is_valid_js_safe_integer;

#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Counts {
    input: u64,
    output: u64,
    cached: u64,
}

impl Counts {
    fn valid(self) -> bool {
        self.cached <= self.input
            && self
                .input
                .checked_add(self.output)
                .is_some_and(is_valid_js_safe_integer)
    }

    fn add(self, other: Self) -> Option<Self> {
        let next = Self {
            input: self.input.checked_add(other.input)?,
            output: self.output.checked_add(other.output)?,
            cached: self.cached.checked_add(other.cached)?,
        };
        next.valid().then_some(next)
    }

    /// What `self` has beyond `other`, or None when any counter is lower.
    fn sub(self, other: Self) -> Option<Self> {
        let next = Self {
            input: self.input.checked_sub(other.input)?,
            output: self.output.checked_sub(other.output)?,
            cached: self.cached.checked_sub(other.cached)?,
        };
        next.valid().then_some(next)
    }

    /// What `self` gained over an earlier reading of the same cumulative
    /// counters: each counter's rise, with cached input kept inside input.
    fn gained(self, earlier: Self) -> Self {
        let input = self.input.saturating_sub(earlier.input);
        Self {
            input,
            output: self.output.saturating_sub(earlier.output),
            cached: self.cached.saturating_sub(earlier.cached).min(input),
        }
    }

    /// No counter is lower than `other`'s.
    fn covers(self, other: Self) -> bool {
        self.input >= other.input && self.output >= other.output && self.cached >= other.cached
    }
}

/// The public contract. Cached input is already part of input; sequence and
/// epoch are evidence boundaries, not request identities or generation times.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct Consumption {
    pub input_tokens: u64,
    pub output_tokens: u64,
    pub cached_input_tokens: u64,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub cache_write_tokens: Option<u64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub model_id: Option<String>,
    /// Normalized increments since the preceding sequence, grouped by the
    /// model actually recorded for each accepted request/turn, not launch model.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub delta_by_model: Option<Vec<ModelUsage>>,
    /// The account's rate-limit windows from the driver's source, with that
    /// source's own observation time, independently of the token counters.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub rate_limits: Option<RateLimits>,
    /// The Codex credit balance on the newest accepted source line. Absent when
    /// the line carries none or any field is invalid.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub credits: Option<Credits>,
    /// The provider's service tier id (`default`, `priority`) from the newest
    /// settings event in the bounded tail. Absent means unknown, never `default`.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub service_tier: Option<String>,
    pub epoch: String,
    pub sequence: u64,
    pub observed_at_ms: u64,
    pub complete: bool,
    pub gap: bool,
    /// Why an incomplete reading is incomplete, when the reader knows (#6082); one of
    /// [`INCOMPLETE_REASONS`]. Absent on a complete reading.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub incomplete_reason: Option<String>,
}

/// The reasons a reading names for being incomplete (#6082):
/// - `partial-line`: the session's own newest line is still being written;
/// - `child-usage-unreadable`: a started session's new lines hold a usage event whose
///   counters cannot be read, so its usage is unknown;
/// - `child-unreadable`: a started session's new lines cannot be read or are not
///   provider records;
/// - `child-backlog`: a started session grew past the bounded read;
/// - `family-budget`: this tick's time or read budget ran out before every started
///   session was read;
/// - `family-scan`: the session tree could not be listed whole, or a header is pending;
/// - `family-members`: more started sessions than are followed;
/// - `family`: an earlier tick found the started sessions incomplete and none read since;
/// - `no-token-source`: the provider's transcript carries no token counts.
pub const INCOMPLETE_REASONS: &[&str] = &[
    "partial-line",
    "child-usage-unreadable",
    "child-unreadable",
    "child-backlog",
    "family-budget",
    "family-scan",
    "family-members",
    "family",
    "no-token-source",
];

impl Consumption {
    fn baseline(now: u64, gap: bool) -> Self {
        Self {
            input_tokens: 0,
            output_tokens: 0,
            cached_input_tokens: 0,
            cache_write_tokens: None,
            model_id: None,
            delta_by_model: None,
            rate_limits: None,
            credits: None,
            service_tier: None,
            epoch: uuid::Uuid::new_v4().to_string(),
            sequence: 1,
            observed_at_ms: now,
            complete: !gap,
            gap,
            incomplete_reason: None,
        }
    }

    fn counts(&self) -> Counts {
        Counts {
            input: self.input_tokens,
            output: self.output_tokens,
            cached: self.cached_input_tokens,
        }
    }

    fn set_counts(&mut self, counts: Counts) {
        self.input_tokens = counts.input;
        self.output_tokens = counts.output;
        self.cached_input_tokens = counts.cached;
    }

    pub(crate) fn advance(&mut self, now: u64) -> Option<()> {
        if now < self.observed_at_ms {
            return None;
        }
        self.sequence = self
            .sequence
            .checked_add(1)
            .filter(|n| is_valid_js_safe_integer(*n))?;
        self.observed_at_ms = now;
        Some(())
    }

    pub(crate) fn valid(&self) -> bool {
        self.counts().valid()
            && self
                .cache_write_tokens
                .is_none_or(|n| n <= self.input_tokens)
            && self
                .model_id
                .as_deref()
                .is_none_or(attribution::valid_model)
            && self
                .delta_by_model
                .as_ref()
                .is_none_or(|rows| attribution::valid(rows, self.counts()))
            && self.rate_limits.as_ref().is_none_or(RateLimits::valid)
            && self.credits.as_ref().is_none_or(Credits::valid)
            && self
                .service_tier
                .as_deref()
                .is_none_or(attribution::valid_service_tier)
            && uuid::Uuid::parse_str(&self.epoch).is_ok()
            && self.sequence > 0
            && is_valid_js_safe_integer(self.sequence)
            && self.observed_at_ms > 0
            && is_valid_js_safe_integer(self.observed_at_ms)
            && !(self.complete && self.gap)
            && self
                .incomplete_reason
                .as_deref()
                .is_none_or(|reason| !self.complete && INCOMPLETE_REASONS.contains(&reason))
    }

    pub fn document(&self) -> Value {
        json!(self)
    }
}

/// Compact opaque cursor data stays inside DriverState's existing 4 KiB cap.
/// Hashes retain equality, not provider IDs or paths. Only the last counted
/// message is retained: unexpected noncontiguous repeats may count again.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
struct SourceCursor {
    dev: u64,
    ino: u64,
    offset: u64,
    #[serde(skip_serializing_if = "Option::is_none")]
    last: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    request: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    counts: Option<Counts>,
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    discard: bool,
}

/// What the sessions a Codex session started have contributed to `value`'s
/// counters (see [`family`]), carried unchanged by reads that do not look at them.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
struct Carry {
    input: u64,
    output: u64,
    cached: u64,
    /// The family was still being discovered or followed when this was taken.
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    incomplete: bool,
}

impl Carry {
    fn counts(self) -> Counts {
        Counts {
            input: self.input,
            output: self.output,
            cached: self.cached,
        }
    }
    /// Nothing contributed and nothing missing is the absent form.
    fn of(counts: Counts, incomplete: bool) -> Option<Self> {
        (counts != Counts::default() || incomplete).then_some(Self {
            input: counts.input,
            output: counts.output,
            cached: counts.cached,
            incomplete,
        })
    }
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct State {
    pub value: Consumption,
    #[serde(skip_serializing_if = "Option::is_none")]
    cursor: Option<SourceCursor>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    family: Option<Carry>,
}

impl State {
    pub fn read(value: &Value) -> Option<Self> {
        let mut value = value.clone();
        if let Some(rows) = value
            .pointer_mut("/value/deltaByModel")
            .and_then(Value::as_array_mut)
        {
            // The opaque cursor stores tuples to stay under its existing cap;
            // public projections always use named fields. A sixth element, the
            // one-hour writes, is present only when it is not zero.
            for row in rows {
                if let Value::Array(tuple) = row {
                    if !(5..=6).contains(&tuple.len()) {
                        return None;
                    }
                    let long = tuple.get(5).cloned().unwrap_or(json!(0));
                    *row = json!({"modelId":tuple[0],"inputTokens":tuple[1],"outputTokens":tuple[2],"cachedInputTokens":tuple[3],"cacheWriteTokens":tuple[4],"cacheWrite1hTokens":long});
                }
            }
        }
        let state: Self = serde_json::from_value(value).ok()?;
        let hash = |hash: &str| hash.len() == 64 && hash.bytes().all(|b| b.is_ascii_hexdigit());
        (state.value.valid()
            && state.family.is_none_or(|carry| {
                carry.counts().valid() && state.value.counts().covers(carry.counts())
            })
            && state.cursor.as_ref().is_none_or(|cursor| {
                cursor.last.as_deref().is_none_or(hash)
                    && cursor.request.as_deref().is_none_or(hash)
                    && cursor.counts.is_none_or(Counts::valid)
                    && cursor.last.is_some() == cursor.counts.is_some()
                    && (cursor.last.is_some() || cursor.request.is_none())
            }))
        .then_some(state)
    }

    pub fn document(&self) -> Value {
        let mut value = json!(self);
        if let Some(rows) = self.value.delta_by_model.as_ref() {
            value["value"]["deltaByModel"] = json!(
                rows.iter()
                    .map(|row| {
                        let mut tuple = json!([
                            row.model_id,
                            row.input_tokens,
                            row.output_tokens,
                            row.cached_input_tokens,
                            row.cache_write_tokens
                        ]);
                        if row.cache_write_1h_tokens != 0 {
                            tuple
                                .as_array_mut()
                                .unwrap()
                                .push(json!(row.cache_write_1h_tokens));
                        }
                        tuple
                    })
                    .collect::<Vec<_>>()
            );
        }
        // A member snapshot retains the existing window shape. Independent observation ages
        // belong to the account store, which the public limits view reads afresh.
        if let Some(windows) = value
            .pointer_mut("/value/rateLimits/windows")
            .and_then(Value::as_array_mut)
        {
            for window in windows {
                if let Some(window) = window.as_object_mut() {
                    window.remove("observedAtMs");
                }
            }
        }
        value
    }
}

fn fingerprint(id: &str) -> Option<String> {
    if id.is_empty() || id.len() > 256 || id.trim().is_empty() || id.chars().any(char::is_control) {
        return None;
    }
    Some(
        Sha256::digest(id.as_bytes())
            .iter()
            .map(|byte| format!("{byte:02x}"))
            .collect(),
    )
}

fn optional_count(value: &Value, key: &str) -> Option<u64> {
    match value.get(key) {
        None => Some(0),
        Some(value) => value.as_u64(),
    }
}

struct Message {
    id: String,
    request: Option<String>,
    counts: Counts,
    cache_write: Option<u64>,
    /// The part of `cache_write` written for one hour, as the source split it.
    cache_write_1h: u64,
    model: Option<String>,
}

/// Ok(None) is a foreign, sidechain or synthetic record; Err means a main
/// assistant record cannot establish its consumption safely.
fn claude_message(line: &str) -> Result<Option<Message>, ()> {
    // Without an assistant value or any escapes this cannot be a main
    // record. Validate syntax without constructing its (often large) content:
    // malformed foreign records must still gap, just as candidate records do.
    if !line.contains("\"assistant\"")
        && !line.contains('\\')
        // RawValue does not enforce Value's recursion limit. A conservative
        // delimiter count keeps deeply nested evidence on the existing path.
        && line.bytes().filter(|b| matches!(b, b'{' | b'[')).take(128).count() < 128
    {
        serde_json::from_str::<&serde_json::value::RawValue>(line).map_err(|_| ())?;
        return Ok(None);
    }
    let entry: Value = serde_json::from_str(line).map_err(|_| ())?;
    if entry["type"] != "assistant"
        || entry["isSidechain"] == true
        || entry["message"]["model"] == "<synthetic>"
    {
        return Ok(None);
    }
    let message = &entry["message"];
    let usage = &message["usage"];
    let cached = optional_count(usage, "cache_read_input_tokens").ok_or(())?;
    let counts = Counts {
        input: usage["input_tokens"]
            .as_u64()
            .ok_or(())?
            .checked_add(cached)
            .ok_or(())?
            .checked_add(optional_count(usage, "cache_creation_input_tokens").ok_or(())?)
            .ok_or(())?,
        output: usage["output_tokens"].as_u64().ok_or(())?,
        cached,
    };
    let cache_write = usage["cache_creation_input_tokens"]
        .as_u64()
        .filter(|n| *n <= counts.input);
    // The TTL split is optional evidence: a malformed or oversized one counts no
    // one-hour writes, and those writes are priced at the shortest retention.
    let cache_write_1h = optional_count(&usage["cache_creation"], "ephemeral_1h_input_tokens")
        .filter(|n| cache_write.is_some_and(|write| *n <= write))
        .unwrap_or(0);
    let id = fingerprint(message["id"].as_str().ok_or(())?).ok_or(())?;
    let request = match entry.get("requestId") {
        None => None,
        Some(value) => Some(fingerprint(value.as_str().ok_or(())?).ok_or(())?),
    };
    if !counts.valid() {
        return Err(());
    }
    Ok(Some(Message {
        id,
        request,
        counts,
        cache_write,
        cache_write_1h,
        model: attribution::model(&message["model"]),
    }))
}

/// Ok(None) is a foreign, sidechain or synthetic record; Err means a main
/// assistant record cannot establish its consumption safely.
fn agy_message(line: &str) -> Result<Option<Message>, ()> {
    agy_message_with_model(line, None)
}

fn agy_message_with_model(line: &str, observed_model: Option<&str>) -> Result<Option<Message>, ()> {
    if !line.contains("\"PLANNER_RESPONSE\"")
        && !line.contains('\\')
        && line
            .bytes()
            .filter(|b| matches!(b, b'{' | b'['))
            .take(128)
            .count()
            < 128
    {
        serde_json::from_str::<&serde_json::value::RawValue>(line).map_err(|_| ())?;
        return Ok(None);
    }
    let entry: Value = serde_json::from_str(line).map_err(|_| ())?;
    if entry["type"] != "PLANNER_RESPONSE" || entry["source"] != "MODEL" {
        return Ok(None);
    }
    if entry.get("input_tokens").is_none() && entry.get("output_tokens").is_none() {
        return Ok(None);
    }
    let cached = optional_count(&entry, "cache_read_tokens").ok_or(())?;
    let counts = Counts {
        input: entry["input_tokens"]
            .as_u64()
            .ok_or(())?
            .checked_add(cached)
            .ok_or(())?,
        output: entry["output_tokens"].as_u64().ok_or(())?,
        cached,
    };
    let step_index = entry["step_index"].as_u64().ok_or(())?;
    let id = fingerprint(&step_index.to_string()).ok_or(())?;
    if !counts.valid() {
        return Err(());
    }
    Ok(Some(Message {
        id,
        request: None,
        counts,
        cache_write: None,
        cache_write_1h: 0,
        // Only an omitted field may use the current hook's observation. An
        // explicit invalid/auto model is uncertainty, never fallback authority.
        model: match entry.get("model") {
            Some(value) => attribution::model(value),
            None => observed_model
                .filter(|model| attribution::valid_model(model))
                .map(str::to_owned),
        }
        .filter(|model| !model.eq_ignore_ascii_case("auto")),
    }))
}

/// First observation baselines at EOF, without replaying historical requests.
/// A lost cursor also baselines at EOF, explicitly marked as a gap.
pub fn claude(
    root: &Path,
    path: &Path,
    previous: Option<&State>,
    now: u64,
    deadline: Instant,
) -> Option<State> {
    claude_until(root, path, previous, now, || Instant::now() >= deadline)
}

pub fn agy(
    root: &Path,
    path: &Path,
    previous: Option<&State>,
    now: u64,
    deadline: Instant,
) -> Option<State> {
    appended_until(root, path, previous, now, agy_message, false, || {
        Instant::now() >= deadline
    })
}

/// Agy may omit the model from its completed response. Its driver may supply
/// the model observed by an admitted hook during this same turn, never a
/// remembered launch model. Explicit transcript evidence always wins.
pub fn agy_with_model(
    root: &Path,
    path: &Path,
    previous: Option<&State>,
    observed_model: Option<&str>,
    now: u64,
    deadline: Instant,
) -> Option<State> {
    // A new cursor absorbs historical responses; the current hook cannot
    // supply a missing model for one of those older requests.
    let model_for_rows = previous.and(observed_model);
    let mut state = appended_until(
        root,
        path,
        previous,
        now,
        |line| agy_message_with_model(line, model_for_rows),
        false,
        || Instant::now() >= deadline,
    )?;
    if state.value.input_tokens == 0
        && state.value.output_tokens == 0
        && state.value.cached_input_tokens == 0
        && state.value.complete
    {
        state.value.complete = false;
        state.value.incomplete_reason = Some("no-token-source".to_owned());
    }
    let absorbed_historical_tokens =
        previous.is_none() && state.cursor.as_ref().is_some_and(|c| c.counts.is_some());
    if !absorbed_historical_tokens
        && state
            .value
            .delta_by_model
            .as_ref()
            .is_none_or(Vec::is_empty)
        && let Some(model) = observed_model.filter(|model| attribution::valid_model(model))
    {
        state.value.delta_by_model = Some(vec![ModelUsage {
            model_id: model.to_owned(),
            input_tokens: 0,
            output_tokens: 0,
            cached_input_tokens: 0,
            cache_write_tokens: None,
            cache_write_1h_tokens: 0,
        }]);
    }
    Some(state)
}

/// Pi session JSONL (`docs/session-format.md`, `docs/message-types.md`):
/// `type == "message"` with `message.role == "assistant"` or `type == "usage"`,
/// carrying `usage: { input, output, cacheRead, cacheWrite, totalTokens }` and
/// the provider's `model` ID.
pub fn pi(
    root: &Path,
    path: &Path,
    previous: Option<&State>,
    now: u64,
    deadline: Instant,
) -> Option<State> {
    appended_until(root, path, previous, now, pi_message, true, || {
        Instant::now() >= deadline
    })
}

fn pi_message(line: &str) -> Result<Option<Message>, ()> {
    let entry: Value = serde_json::from_str(line).map_err(|_| ())?;
    let kind = entry.get("type").and_then(Value::as_str).ok_or(())?;
    let (usage, model, id) = match kind {
        "message" => {
            let message = entry.get("message").and_then(Value::as_object).ok_or(())?;
            if message.get("role").and_then(Value::as_str) != Some("assistant") {
                return Ok(None);
            }
            let Some(usage) = message.get("usage") else {
                return Ok(None);
            };
            let id = entry
                .get("id")
                .and_then(Value::as_str)
                .and_then(fingerprint)
                .ok_or(())?;
            (usage, message.get("model").and_then(attribution::model), id)
        }
        "usage" => {
            let usage = entry.get("usage").ok_or(())?;
            let id = entry
                .get("id")
                .and_then(Value::as_str)
                .and_then(fingerprint)
                .ok_or(())?;
            (usage, entry.get("model").and_then(attribution::model), id)
        }
        _ => return Ok(None),
    };
    let cached = optional_count(usage, "cacheRead").ok_or(())?;
    let cache_write = optional_count(usage, "cacheWrite").ok_or(())?;
    let input = usage
        .get("input")
        .and_then(Value::as_u64)
        .ok_or(())?
        .checked_add(cached)
        .ok_or(())?
        .checked_add(cache_write)
        .ok_or(())?;
    let output = usage.get("output").and_then(Value::as_u64).ok_or(())?;
    let counts = Counts {
        input,
        output,
        cached,
    };
    if !counts.valid() {
        return Err(());
    }
    Ok(Some(Message {
        id,
        request: None,
        counts,
        cache_write: usage
            .get("cacheWrite")
            .and_then(Value::as_u64)
            .filter(|n| *n <= counts.input),
        cache_write_1h: 0,
        model,
    }))
}

fn claude_until(
    root: &Path,
    path: &Path,
    previous: Option<&State>,
    now: u64,
    expired: impl FnMut() -> bool,
) -> Option<State> {
    appended_until(root, path, previous, now, claude_message, true, expired)
}

fn appended_until(
    root: &Path,
    path: &Path,
    previous: Option<&State>,
    now: u64,
    parse: impl Fn(&str) -> Result<Option<Message>, ()>,
    tracks_cache_write: bool,
    mut expired: impl FnMut() -> bool,
) -> Option<State> {
    if now == 0 || !is_valid_js_safe_integer(now) {
        return None;
    }
    let mut file = transcript::open(root, path)?;
    let metadata = file.metadata().ok()?;
    let end = metadata.len();
    let boundary = if end == 0 {
        true
    } else {
        file.seek(SeekFrom::Start(end - 1)).ok()?;
        let mut byte = [0];
        file.read_exact(&mut byte).ok()?;
        byte[0] == b'\n'
    };
    let baseline = |gap| State {
        value: Consumption::baseline(now, gap),
        cursor: Some(SourceCursor {
            dev: metadata.dev(),
            ino: metadata.ino(),
            offset: end,
            last: None,
            request: None,
            counts: None,
            discard: !boundary,
        }),
        family: None,
    };
    let Some(previous) = previous else {
        if end == 0 {
            let mut next = baseline(false);
            if tracks_cache_write {
                next.value.cache_write_tokens = Some(0);
            }
            next.value.delta_by_model = Some(Vec::new());
            return Some(next);
        }
        // Inspect one bounded captured tail. Foreign-only transcripts (for
        // example Agy's index-0 USER_INPUT) still establish the pre-turn cursor;
        // otherwise the first assistant response would become the baseline.
        // Invalid evidence is not a foreign record and cannot prove zero usage.
        let tail = transcript::read_tail(&mut file, end)?;
        let text = std::str::from_utf8(&tail).ok()?;
        let complete = if boundary {
            text
        } else {
            text.rsplit_once('\n').map_or("", |(lines, _)| lines)
        };
        let mut latest = None;
        for line in complete.lines().filter(|line| !line.trim().is_empty()) {
            if expired() {
                return None;
            }
            if let Some(message) = parse(line).ok()? {
                latest = Some(message);
            }
        }
        if expired() {
            return None;
        }
        // A clipped tail with no assistant cannot prove the whole initial
        // source was foreign-only; keep that observation unavailable.
        if latest.is_none() && end > transcript::TAIL_LIMIT {
            return None;
        }
        let mut next = baseline(false);
        next.value.complete = boundary;
        if tracks_cache_write {
            next.value.cache_write_tokens = Some(0);
        }
        next.value.delta_by_model = Some(Vec::new());
        // Absorb an existing historical group, but never invent one for an
        // initial transcript containing only user/foreign records.
        if let Some(message) = latest {
            next.value.model_id = message.model;
            let cursor = next.cursor.as_mut()?;
            cursor.last = Some(message.id);
            cursor.request = message.request;
            cursor.counts = Some(message.counts);
        }
        return Some(next);
    };
    if now < previous.value.observed_at_ms {
        return None;
    }
    let cursor = previous.cursor.as_ref()?;
    if cursor.dev != metadata.dev()
        || cursor.ino != metadata.ino()
        || end < cursor.offset
        || end - cursor.offset > transcript::TAIL_LIMIT
    {
        return Some(baseline(true));
    }
    // A caught-up read at a line end has nothing left to observe, so after a
    // gap the loop below records it as a complete zero observation (#5122).
    if end == cursor.offset && (previous.value.complete || !boundary) {
        return Some(previous.clone());
    }
    file.seek(SeekFrom::Start(cursor.offset)).ok()?;
    let mut reader = BufReader::with_capacity(8192, file.take(end - cursor.offset));
    // Only the bounded appended tail is eligible. Backlog outside that tail
    // establishes a gap above, without replaying the old prefix.
    let mut raw = Vec::with_capacity(transcript::TAIL_LIMIT as usize);
    let mut next = previous.clone();
    next.value.delta_by_model = Some(Vec::new());
    let mut consumed = 0u64;
    let mut read = 0u64;
    let complete = loop {
        if consumed == end - cursor.offset {
            break true;
        }
        if expired() {
            break false;
        }
        let available = reader.fill_buf().ok()?;
        if expired() {
            break false;
        }
        if available.is_empty() {
            if read != end - cursor.offset {
                return None;
            }
            break false;
        }
        let size = available
            .iter()
            .position(|byte| *byte == b'\n')
            .map_or(available.len(), |index| index + 1);
        if raw.len() + size > transcript::TAIL_LIMIT as usize {
            return Some(baseline(true));
        }
        raw.extend_from_slice(&available[..size]);
        reader.consume(size);
        read += size as u64;
        if raw.last() != Some(&b'\n') {
            continue;
        }
        if next.cursor.as_ref()?.discard {
            consumed = read;
            next.cursor.as_mut()?.discard = false;
            raw.clear();
            continue;
        }
        let Ok(line) = std::str::from_utf8(&raw) else {
            return Some(baseline(true));
        };
        if line.trim().is_empty() {
            consumed = read;
            raw.clear();
            continue;
        }
        if expired() {
            break false;
        }
        let parsed = parse(line);
        raw.clear();
        // Checkpoint only after validation, even if parsing crossed the
        // deadline. The next iteration checks time before reading more.
        let message = match parsed {
            Ok(Some(message)) => message,
            Ok(None) => {
                consumed = read;
                continue;
            }
            Err(()) => return Some(baseline(true)),
        };
        consumed = read;
        let cursor = next.cursor.as_mut()?;
        if cursor.last.as_ref() == Some(&message.id) {
            if cursor.request != message.request || cursor.counts != Some(message.counts) {
                return Some(baseline(true));
            }
            continue;
        }
        let Some(counts) = next.value.counts().add(message.counts) else {
            return Some(baseline(true));
        };
        next.value.set_counts(counts);
        next.value.cache_write_tokens = next
            .value
            .cache_write_tokens
            .zip(message.cache_write)
            .and_then(|(a, b)| a.checked_add(b));
        next.value.model_id = message.model.clone();
        attribution::add(
            &mut next.value.delta_by_model,
            message.model,
            message.counts,
            message.cache_write,
            message.cache_write_1h,
        );
        cursor.last = Some(message.id);
        cursor.request = message.request;
        cursor.counts = Some(message.counts);
    };
    if consumed == 0 && complete == previous.value.complete {
        return Some(previous.clone());
    }
    next.cursor.as_mut()?.offset += consumed;
    next.value.complete = complete;
    if complete {
        next.value.incomplete_reason = None;
    }
    next.value.gap = false;
    next.value.advance(now)?;
    Some(next)
}

/// What a followed rollout's growth since `previous` holds, when [`codex_with`] found no
/// usage to read in it (#6082).
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(super) enum Growth {
    /// Every new whole line is a provider record that is not a usage event: nothing
    /// was used, and the rollout is read up to `offset` (the end of its last whole line).
    NoUsage { offset: u64 },
    /// A new usage event whose counters cannot be read: its usage is unknown.
    UsageUnreadable,
    /// The growth cannot be read, or holds a line that is not a provider record.
    Unreadable,
    /// The growth is larger than one bounded read.
    Backlog,
}

impl Growth {
    pub(super) fn reason(self) -> Option<&'static str> {
        match self {
            Self::NoUsage { .. } => None,
            Self::UsageUnreadable => Some("child-usage-unreadable"),
            Self::Unreadable => Some("child-unreadable"),
            Self::Backlog => Some("child-backlog"),
        }
    }
}

/// Reads every new whole line of a followed Codex rollout since `previous`'s cursor. Only
/// lines known not to be usage count as no usage; a `token_count` event, readable or
/// not, never does, so a format change cannot silently read as idle.
pub(super) fn codex_growth(root: &Path, path: &Path, previous: &State) -> Growth {
    let Some(mut file) = transcript::open(root, path) else {
        return Growth::Unreadable;
    };
    let (Ok(metadata), Some(cursor)) = (file.metadata(), previous.cursor.as_ref()) else {
        return Growth::Unreadable;
    };
    let end = metadata.len();
    if cursor.dev != metadata.dev() || cursor.ino != metadata.ino() || end < cursor.offset {
        return Growth::Unreadable;
    }
    if end - cursor.offset > transcript::TAIL_LIMIT {
        return Growth::Backlog;
    }
    let mut grown = Vec::new();
    if file.seek(SeekFrom::Start(cursor.offset)).is_err()
        || file
            .take(end - cursor.offset)
            .read_to_end(&mut grown)
            .is_err()
        || grown.len() as u64 != end - cursor.offset
    {
        return Growth::Unreadable;
    }
    // A last line still being written is left for the next read.
    let whole = grown
        .iter()
        .rposition(|byte| *byte == b'\n')
        .map_or(0, |index| index + 1);
    let Ok(text) = std::str::from_utf8(&grown[..whole]) else {
        return Growth::Unreadable;
    };
    let mut usage = false;
    for line in text.lines().filter(|line| !line.trim().is_empty()) {
        let Ok(entry) = serde_json::from_str::<Value>(line) else {
            return Growth::Unreadable;
        };
        if !entry["type"].is_string() {
            return Growth::Unreadable;
        }
        if entry["type"] == "event_msg" && entry["payload"]["type"] == "token_count" {
            if codex_counts(&entry).is_none() {
                return Growth::UsageUnreadable;
            }
            usage = true;
        }
    }
    if usage {
        // Readable usage that the newest-event read did not take is not idle.
        return Growth::Unreadable;
    }
    Growth::NoUsage {
        offset: cursor.offset + whole as u64,
    }
}

fn codex_counts(entry: &Value) -> Option<Counts> {
    let usage = &entry["payload"]["info"]["total_token_usage"];
    let counts = Counts {
        input: usage["input_tokens"].as_u64()?,
        output: usage["output_tokens"].as_u64()?,
        cached: usage["cached_input_tokens"].as_u64()?,
    };
    // The provider's total includes output (including reasoning) once.
    (counts.valid()
        && usage["total_tokens"].as_u64()? == counts.input.checked_add(counts.output)?)
    .then_some(counts)
}

pub fn codex(root: &Path, path: &Path, previous: Option<&State>, now: u64) -> Option<State> {
    codex_with(root, path, previous, None, now)
}

/// The session's own rollout, plus what the sessions it started contributed
/// (`family`, from [`family::advance`]). Without a `family` the previous
/// contribution is carried unchanged, so a read that does not look at the
/// started sessions never moves the totals back.
pub fn codex_with(
    root: &Path,
    path: &Path,
    previous: Option<&State>,
    family: Option<&family::Contribution>,
    now: u64,
) -> Option<State> {
    if now == 0 || !is_valid_js_safe_integer(now) {
        return None;
    }
    let mut file = transcript::open(root, path)?;
    let metadata = file.metadata().ok()?;
    // A recognized but invalid newest event stops the search. Older valid
    // counters must not masquerade as a fresh accepted observation.
    let (latest, complete) = transcript::latest_complete_at(&mut file, metadata.len(), |line| {
        let entry: Value = match serde_json::from_str(line) {
            Ok(entry) => entry,
            Err(_) => return Some(None),
        };
        (entry["type"] == "event_msg" && entry["payload"]["type"] == "token_count").then(|| {
            // Invalid limits only omit themselves; they never invalidate counters.
            codex_counts(&entry)
                .map(|counts| (counts, rate_limits::codex(&entry), credits::codex(&entry)))
        })
    })?;
    let (counts, rate_limits, credits) = latest?;
    let carried = previous.and_then(|state| state.family);
    let (contribution, family_incomplete) = match family {
        Some(family) => (family.counts, !family.complete),
        None => carried.map_or((Counts::default(), false), |carry| {
            (carry.counts(), carry.incomplete)
        }),
    };
    // Why the reading is incomplete, for the usage report (#6082).
    let reason = if !complete {
        Some("partial-line")
    } else if family_incomplete {
        Some(family.and_then(|family| family.reason).unwrap_or("family"))
    } else {
        None
    }
    .map(str::to_owned);
    let total = counts.add(contribution)?;
    let cursor = SourceCursor {
        dev: metadata.dev(),
        ino: metadata.ino(),
        offset: metadata.len(),
        last: None,
        request: None,
        counts: None,
        discard: false,
    };
    let Some(previous) = previous else {
        let mut value = Consumption::baseline(now, false);
        value.set_counts(total);
        value.rate_limits = rate_limits;
        value.credits = credits;
        value.complete = complete && !family_incomplete;
        value.incomplete_reason = reason;
        if let Some(details) = attribution::codex(&mut file, metadata.len(), None) {
            value.cache_write_tokens = details.0;
            value.model_id = details.1;
            value.service_tier = details.3;
        }
        return Some(State {
            value,
            cursor: Some(cursor),
            family: Carry::of(contribution, family_incomplete),
        });
    };
    if now < previous.value.observed_at_ms {
        return None;
    }
    let carried_counts = carried.map_or(Counts::default(), Carry::counts);
    let carried_incomplete = carried.is_some_and(|carry| carry.incomplete);
    // The session's own counters, without what its family added to the total.
    let own = previous.value.counts().sub(carried_counts);
    let old_cursor = previous.cursor.as_ref()?;
    let replaced = cursor.dev != old_cursor.dev
        || cursor.ino != old_cursor.ino
        || cursor.offset < old_cursor.offset;
    // As in `appended_until`, an unchanged complete read after a gap goes on to
    // record a complete zero observation (#5122).
    if own == Some(counts)
        && cursor == *old_cursor
        && contribution == carried_counts
        && family_incomplete == carried_incomplete
        && (previous.value.complete || !complete || family_incomplete)
    {
        return Some(previous.clone());
    }
    let own_before = State {
        value: Consumption {
            input_tokens: own.map_or(0, |own| own.input),
            output_tokens: own.map_or(0, |own| own.output),
            cached_input_tokens: own.map_or(0, |own| own.cached),
            ..previous.value.clone()
        },
        cursor: previous.cursor.clone(),
        family: None,
    };
    let details =
        own.and_then(|_| attribution::codex(&mut file, metadata.len(), Some(&own_before)));
    // A family that lost ground is lost evidence, like a counter that did.
    let decreased = replaced
        || own.is_none_or(|own| !counts.covers(own))
        || !contribution.covers(carried_counts);
    let mut value = if decreased {
        Consumption::baseline(now, true)
    } else {
        previous.value.clone()
    };
    value.set_counts(total);
    value.rate_limits = rate_limits;
    value.credits = credits;
    value.cache_write_tokens = details.as_ref().and_then(|details| details.0);
    value.model_id = details.as_ref().and_then(|details| details.1.clone());
    value.service_tier = details.as_ref().and_then(|details| details.3.clone());
    value.delta_by_model = if decreased {
        None
    } else {
        family::merge_rows(
            details.and_then(|details| details.2),
            family.and_then(|family| family.rows.clone()),
        )
    };
    if !decreased {
        value.gap = false;
        value.complete = complete && !family_incomplete;
        value.incomplete_reason = reason;
        value.advance(now)?;
    }
    Some(State {
        value,
        cursor: Some(cursor),
        family: Carry::of(contribution, family_incomplete),
    })
}

#[cfg(test)]
mod tests;
