//! Owner browser reads of the sampled limit history, Digest usage and what Digest
//! saved. Each read runs one fixed public
//! command through the supplied `tmt` executable and answers `{version,state,...}`; the
//! contract is "Owner browser reads" in `remote-channel-v1.md`. Nothing here grants anything:
//! the route admission is the composed shell's, and no read is a generic command endpoint.
use crate::limits;
use serde_json::{Map, Value, json};
use std::{
    collections::HashMap,
    ffi::OsString,
    path::PathBuf,
    sync::{Arc, Condvar, Mutex, MutexGuard, PoisonError, atomic::AtomicBool},
    time::{Duration, Instant, SystemTime, UNIX_EPOCH},
};
use tmt_invoke::{Cleanup, FailureKind, InvokeError, Request};

#[cfg(test)]
mod tests;

/// The ranges `tmt digest usage report` and `tmt digest decisions --report` offer; the browser
/// derives shorter windows itself.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash)]
pub(crate) enum Range {
    Day,
    Week,
    Month,
}
impl Range {
    fn parse(text: &str) -> Option<Self> {
        match text {
            "24h" => Some(Self::Day),
            "7d" => Some(Self::Week),
            "30d" => Some(Self::Month),
            _ => None,
        }
    }
    fn text(self) -> &'static str {
        match self {
            Self::Day => "24h",
            Self::Week => "7d",
            Self::Month => "30d",
        }
    }
}

/// The intervals the simulation read recomputes with (#7347): a closed set, so the route is
/// never a generic command; each variant is its length in minutes. The flush count is always the
/// configured one.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash)]
pub(crate) enum Interval {
    Two,
    Five,
    Ten,
    Fifteen,
}
impl Interval {
    pub(crate) const ALL: [Self; 4] = [Self::Two, Self::Five, Self::Ten, Self::Fifteen];
    fn parse(text: &str) -> Option<Self> {
        Self::ALL
            .into_iter()
            .find(|interval| interval.text() == text)
    }
    pub(crate) fn text(self) -> &'static str {
        match self {
            Self::Two => "2m",
            Self::Five => "5m",
            Self::Ten => "10m",
            Self::Fifteen => "15m",
        }
    }
    fn ms(self) -> u64 {
        match self {
            Self::Two => 120_000,
            Self::Five => 300_000,
            Self::Ten => 600_000,
            Self::Fifteen => 900_000,
        }
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash)]
pub(crate) enum Target {
    Limits,
    Digest(Range),
    /// What the delivered digests saved: `digest decisions --report` (#6752).
    Savings(Range),
    /// The same report with another interval recomputed: an estimate (#7347).
    Simulation(Range, Interval),
}
impl Target {
    /// `rest` is the path after `<prefix>/x/-/`: `limits`, `digest/<range>`,
    /// `digest/savings/<range>` or `digest/savings/<range>/<interval>`, with `<range>` `24h`, `7d`
    /// or `30d` and `<interval>` one of [`Interval`]. Both are path segments because the edge
    /// refuses every query string outside its two fixed forms; any other path is not a read route.
    pub(crate) fn route(rest: &str) -> Option<Self> {
        match rest {
            "limits" => Some(Self::Limits),
            _ => match rest.strip_prefix("digest/savings/") {
                Some(rest) => match rest.split_once('/') {
                    Some((range, interval)) => Some(Self::Simulation(
                        Range::parse(range)?,
                        Interval::parse(interval)?,
                    )),
                    None => Range::parse(rest).map(Self::Savings),
                },
                None => rest
                    .strip_prefix("digest/")
                    .and_then(Range::parse)
                    .map(Self::Digest),
            },
        }
    }
    fn cap(self) -> usize {
        match self {
            Self::Limits => limits::READ_LIMITS_BYTES,
            Self::Digest(_) | Self::Savings(_) | Self::Simulation(..) => limits::READ_DIGEST_BYTES,
        }
    }
}

/// Why a read has nothing to show. The closed set `remote-channel-v1.md` names; each code is
/// one empty state in the web app, and an unavailable read is never an empty list.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(crate) enum Reason {
    /// The extension command is absent.
    NotInstalled,
    CoreUnavailable,
    Timeout,
    /// Non-zero exit, invalid JSON or an unexpected document version.
    ReadFailed,
    TooLarge,
    /// Limits only: the board has kept no samples (it samples only while open).
    NotSampled,
}
impl Reason {
    fn code(self) -> &'static str {
        match self {
            Self::NotInstalled => "not_installed",
            Self::CoreUnavailable => "core_unavailable",
            Self::Timeout => "timeout",
            Self::ReadFailed => "read_failed",
            Self::TooLarge => "too_large",
            Self::NotSampled => "not_sampled",
        }
    }
}
fn reason_of(error: InvokeError) -> Reason {
    if matches!(error.cleanup, Cleanup::Unconfirmed(_)) {
        return Reason::CoreUnavailable;
    }
    match error.kind {
        FailureKind::Deadline => Reason::Timeout,
        FailureKind::OutputLimit(_) => Reason::TooLarge,
        _ => Reason::CoreUnavailable,
    }
}

#[derive(Default)]
struct Slot {
    running: bool,
    fresh: Option<(Instant, Arc<Vec<u8>>)>,
}
/// Browser slots are demand-driven and serve-local: one request at a time per key,
/// with a finished answer shared for `READ_FRESH`. Background summaries bypass
/// those slots; the publisher owns their cadence and separate read deadline.
pub struct Reads {
    executable: PathBuf,
    stop: Arc<AtomicBool>,
    slots: Mutex<HashMap<Target, Slot>>,
    done: Condvar,
    wait: Duration,
}
impl Reads {
    /// `executable` is the absolute public `tmt` the door was started with.
    pub fn new(executable: PathBuf, stop: Arc<AtomicBool>) -> Self {
        Self {
            executable,
            stop,
            slots: Mutex::default(),
            done: Condvar::new(),
            wait: limits::READ_WAIT,
        }
    }
    #[cfg(test)]
    fn with_wait(mut self, wait: Duration) -> Self {
        self.wait = wait;
        self
    }
    fn lock(&self) -> MutexGuard<'_, HashMap<Target, Slot>> {
        self.slots.lock().unwrap_or_else(PoisonError::into_inner)
    }
    /// The JSON body to send for `read`, waiting at most `READ_WAIT` in total.
    pub(crate) fn body(&self, read: Target) -> Arc<Vec<u8>> {
        let deadline = Instant::now() + self.wait;
        let mut slots = self.lock();
        loop {
            let slot = slots.entry(read).or_default();
            if let Some((at, body)) = &slot.fresh
                && at.elapsed() < limits::READ_FRESH
            {
                return Arc::clone(body);
            }
            if !slot.running {
                slot.running = true;
                break;
            }
            let left = deadline.saturating_duration_since(Instant::now());
            if left.is_zero() {
                return Arc::new(unavailable(Reason::Timeout));
            }
            slots = self
                .done
                .wait_timeout(slots, left)
                .unwrap_or_else(PoisonError::into_inner)
                .0;
        }
        drop(slots);
        let mut flight = Flight {
            reads: self,
            read,
            body: None,
        };
        let body = Arc::new(self.answer(read, deadline));
        flight.body = Some(Arc::clone(&body));
        body
    }
    fn answer(&self, read: Target, deadline: Instant) -> Vec<u8> {
        match self.fetch(read, deadline) {
            Ok(payload) => {
                let mut object = Map::new();
                object.insert("version".into(), json!(1));
                object.insert("state".into(), json!("ok"));
                object.insert("observedAtMs".into(), json!(now_ms()));
                object.extend(payload);
                let bytes = serde_json::to_vec(&Value::Object(object)).expect("JSON value");
                if bytes.len() > read.cap() {
                    return unavailable(Reason::TooLarge);
                }
                bytes
            }
            Err(reason) => unavailable(reason),
        }
    }
    fn fetch(&self, read: Target, deadline: Instant) -> Result<Map<String, Value>, Reason> {
        match read {
            Target::Limits => {
                let history = self.json(&["ops", "limits", "--json"], deadline)?;
                if history["version"] != 1 {
                    return Err(Reason::ReadFailed);
                }
                match history["limitHistory"].as_array() {
                    None => Err(Reason::ReadFailed),
                    Some(kept) if kept.is_empty() => Err(Reason::NotSampled),
                    Some(_) => {
                        let Value::Object(payload) =
                            json!({"limitHistory": history["limitHistory"]})
                        else {
                            unreachable!("object literal")
                        };
                        Ok(payload)
                    }
                }
            }
            Target::Digest(range) => {
                let report = self.json(
                    &[
                        "digest",
                        "usage",
                        "report",
                        "--since",
                        range.text(),
                        "--json",
                    ],
                    deadline,
                )?;
                if report["version"] != 1 || report["since"] != range.text() {
                    return Err(Reason::ReadFailed);
                }
                let Value::Object(payload) = json!({"since": range.text(), "report": report})
                else {
                    unreachable!("object literal")
                };
                Ok(payload)
            }
            Target::Savings(range) => {
                // Never --recompute: the browser reads what was measured, not an estimate.
                let report = self.json(
                    &[
                        "digest",
                        "decisions",
                        "--report",
                        "--since",
                        range.text(),
                        "--json",
                    ],
                    deadline,
                )?;
                if !delivery_report(&report, range) {
                    return Err(Reason::ReadFailed);
                }
                let Value::Object(payload) = json!({"since": range.text(), "report": report})
                else {
                    unreachable!("object literal")
                };
                Ok(payload)
            }
            Target::Simulation(range, interval) => {
                // Never --flush-count: the configured one, as the terminal's recompute uses.
                let report = self.json(
                    &[
                        "digest",
                        "decisions",
                        "--report",
                        "--since",
                        range.text(),
                        "--recompute",
                        interval.text(),
                        "--json",
                    ],
                    deadline,
                )?;
                if !delivery_report(&report, range)
                    || report["recompute"]["intervalMs"] != interval.ms()
                    || report["recompute"]["estimate"] != true
                {
                    return Err(Reason::ReadFailed);
                }
                let Value::Object(payload) =
                    json!({"since": range.text(), "interval": interval.text(), "report": report})
                else {
                    unreachable!("object literal")
                };
                Ok(payload)
            }
        }
    }
    /// One fixed public command; exit 0 must print one JSON document.
    fn json(&self, argv: &[&str], deadline: Instant) -> Result<Value, Reason> {
        self.json_input(argv, &[], deadline)
    }
    fn json_input(&self, argv: &[&str], input: &[u8], deadline: Instant) -> Result<Value, Reason> {
        let args: Vec<OsString> = argv.iter().map(OsString::from).collect();
        let output = tmt_invoke::invoke(
            Request {
                program: &self.executable,
                args: &args,
                input,
                deadline,
                max_stream_bytes: limits::READ_SUBPROCESS_BYTES,
                launch: Default::default(),
            },
            Some(&self.stop),
        )
        .map_err(reason_of)?;
        let document: Option<Value> = serde_json::from_slice(&output.stdout).ok();
        if output.status.success() {
            return document.ok_or(Reason::ReadFailed);
        }
        // A fixed argv can only be a usage error when its extension command is absent.
        Err(
            match document.as_ref().and_then(|d| d["error"]["code"].as_str()) {
                Some("USAGE_ERROR") => Reason::NotInstalled,
                _ => Reason::ReadFailed,
            },
        )
    }
}

/// Ends a read: frees the key (also when the read panics) and publishes its answer.
struct Flight<'a> {
    reads: &'a Reads,
    read: Target,
    body: Option<Arc<Vec<u8>>>,
}
impl Drop for Flight<'_> {
    fn drop(&mut self) {
        let mut slots = self.reads.lock();
        let slot = slots.entry(self.read).or_default();
        slot.running = false;
        if let Some(body) = self.body.take() {
            slot.fresh = Some((Instant::now(), body));
        }
        self.reads.done.notify_all();
    }
}

fn unavailable(reason: Reason) -> Vec<u8> {
    serde_json::to_vec(&json!({
        "version": 1,
        "state": "unavailable",
        "observedAtMs": now_ms(),
        "reason": reason.code(),
    }))
    .expect("JSON value")
}
fn now_ms() -> u64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .unwrap_or(Duration::ZERO)
        .as_millis() as u64
}

/// A `digest decisions --report` document for the requested range.
fn delivery_report(report: &Value, range: Range) -> bool {
    report["version"] == 1
        && report["since"] == range.text()
        && report["members"].is_array()
        && report["total"].is_object()
}
