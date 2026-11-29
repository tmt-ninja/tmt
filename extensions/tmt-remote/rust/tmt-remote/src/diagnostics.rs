//! Bounded, serve-local observations for the owner diagnostics export.
use serde::{Deserialize, Serialize};
use serde_json::{Value, json};
use std::{collections::VecDeque, sync::Mutex, time::Instant};

const EVENT_LIMIT: usize = 50;
pub(crate) const TAB_REPORT_BYTES: usize = 8192;
pub const MAX_WINDOW_MS: u64 = 24 * 60 * 60 * 1000;

#[derive(Clone, Copy, Deserialize, Serialize)]
#[serde(rename_all = "kebab-case")]
enum Visibility {
    Visible,
    Hidden,
}

#[derive(Clone, Copy, Deserialize, Serialize)]
#[serde(rename_all = "kebab-case")]
enum Phase {
    Reconnect,
    Auth,
    Sync,
    FirstPaint,
    AttachmentsReady,
}

#[derive(Clone, Copy, Deserialize, Serialize)]
#[serde(rename_all = "kebab-case")]
enum Cause {
    Access,
    Revoked,
    Expired,
    Mismatch,
    Gone,
    Session,
    Large,
    Unpaired,
    Capacity,
    Generic,
}

#[derive(Clone, Copy, Deserialize, Serialize)]
#[serde(rename_all = "kebab-case")]
enum Recovery {
    Resync,
    Session,
    Reopen,
    Retry,
    None,
}

#[derive(Clone, Copy, Deserialize, Serialize)]
#[serde(rename_all = "kebab-case")]
enum DropSide {
    Client,
    Unknown,
}

#[derive(Clone, Copy, Deserialize, Serialize)]
#[serde(rename_all = "kebab-case")]
enum DropCategory {
    Offline,
    SessionEnded,
    Resync,
    ConnectionFailure,
    CloseEvent,
    SocketError,
}

#[derive(Clone, Deserialize, Serialize)]
#[serde(
    tag = "event",
    rename_all = "kebab-case",
    rename_all_fields = "camelCase",
    deny_unknown_fields
)]
enum TabEvent {
    Drop {
        at_ms: u64,
        side: DropSide,
        category: DropCategory,
        #[serde(skip_serializing_if = "Option::is_none")]
        code: Option<u16>,
        visibility: Visibility,
    },
    Failure {
        at_ms: u64,
        cause: Cause,
        recovery: Recovery,
    },
    Phase {
        at_ms: u64,
        phase: Phase,
        elapsed_ms: u32,
    },
}

impl TabEvent {
    fn at_ms(&self) -> u64 {
        match self {
            Self::Drop { at_ms, .. } | Self::Failure { at_ms, .. } | Self::Phase { at_ms, .. } => {
                *at_ms
            }
        }
    }

    fn valid(&self, now_ms: u64) -> bool {
        (now_ms.saturating_sub(MAX_WINDOW_MS)..=now_ms.saturating_add(5_000))
            .contains(&self.at_ms())
            && match self {
                Self::Drop {
                    side,
                    category,
                    code,
                    ..
                } => {
                    matches!(
                        (side, category),
                        (
                            DropSide::Client,
                            DropCategory::Offline
                                | DropCategory::SessionEnded
                                | DropCategory::Resync
                                | DropCategory::ConnectionFailure
                        ) | (
                            DropSide::Unknown,
                            DropCategory::CloseEvent | DropCategory::SocketError
                        )
                    ) && code.is_none_or(|code| (1000..5000).contains(&code))
                }
                Self::Phase { elapsed_ms, .. } => u64::from(*elapsed_ms) <= MAX_WINDOW_MS,
                Self::Failure { .. } => true,
            }
    }
}

#[derive(Clone, Copy, Serialize)]
#[serde(rename_all = "kebab-case")]
pub(crate) enum TunnelEnd {
    Browser,
    Extension,
    SessionEnded,
    Idle,
    WriteTimeout,
    Io,
}

#[derive(Clone, Copy, Serialize)]
#[serde(rename_all = "kebab-case")]
pub(crate) enum Peer {
    Browser,
    Extension,
}

/// Observes only WebSocket control opcodes and the optional two-byte close code.
/// Data payloads and the remainder of control payloads are skipped by length.
#[derive(Default)]
struct FrameTimes {
    header: [u8; 14],
    have: usize,
    remaining: u64,
    opcode: u8,
    code: [u8; 2],
    code_have: usize,
    mask: Option<[u8; 4]>,
    ping: Option<Instant>,
    pong: Option<Instant>,
    close: Option<(Instant, Option<u16>)>,
}

impl FrameTimes {
    fn observe(&mut self, mut bytes: &[u8], at: Instant) {
        while !bytes.is_empty() {
            if self.remaining == 0 {
                while self.have < 2 && !bytes.is_empty() {
                    self.header[self.have] = bytes[0];
                    self.have += 1;
                    bytes = &bytes[1..];
                }
                if self.have < 2 {
                    return;
                }
                let short = self.header[1] & 0x7f;
                let length_bytes = match short {
                    126 => 2,
                    127 => 8,
                    _ => 0,
                };
                let masked = self.header[1] & 0x80 != 0;
                let need = 2 + length_bytes + if masked { 4 } else { 0 };
                let add = bytes.len().min(need - self.have);
                self.header[self.have..self.have + add].copy_from_slice(&bytes[..add]);
                self.have += add;
                bytes = &bytes[add..];
                if self.have < need {
                    return;
                }
                self.opcode = self.header[0] & 0x0f;
                self.remaining = match length_bytes {
                    2 => u64::from(u16::from_be_bytes(self.header[2..4].try_into().unwrap())),
                    8 => u64::from_be_bytes(self.header[2..10].try_into().unwrap()),
                    _ => u64::from(short),
                };
                self.mask = masked.then(|| self.header[need - 4..need].try_into().unwrap());
                self.have = 0;
                self.code_have = 0;
            }
            let take = usize::try_from(self.remaining)
                .unwrap_or(usize::MAX)
                .min(bytes.len());
            if self.opcode == 8 {
                for byte in &bytes[..take.min(2 - self.code_have)] {
                    let index = self.code_have;
                    self.code[index] = *byte ^ self.mask.map_or(0, |mask| mask[index]);
                    self.code_have += 1;
                }
            }
            bytes = &bytes[take..];
            self.remaining -= take as u64;
            if self.remaining == 0 {
                match self.opcode {
                    8 => {
                        let code = u16::from_be_bytes(self.code);
                        self.close.get_or_insert((
                            at,
                            (self.code_have == 2 && (1000..5000).contains(&code)).then_some(code),
                        ));
                    }
                    9 => self.ping = Some(at),
                    10 => self.pong = Some(at),
                    _ => {}
                }
            }
        }
    }
}

pub(crate) struct TunnelTrace {
    started: Instant,
    auth_ms: u64,
    upgrade_ms: u64,
    browser_activity: Option<Instant>,
    extension_activity: Option<Instant>,
    browser: FrameTimes,
    extension: FrameTimes,
}

impl TunnelTrace {
    pub(crate) fn new(upgrade_bytes: &[u8], auth_ms: u64, upgrade_ms: u64) -> Self {
        let mut trace = Self {
            started: Instant::now(),
            auth_ms,
            upgrade_ms,
            browser_activity: None,
            extension_activity: None,
            browser: FrameTimes::default(),
            extension: FrameTimes::default(),
        };
        trace.observe(Peer::Extension, upgrade_bytes);
        trace
    }

    pub(crate) fn observe(&mut self, peer: Peer, bytes: &[u8]) {
        if bytes.is_empty() {
            return;
        }
        let at = Instant::now();
        match peer {
            Peer::Browser => {
                self.browser_activity = Some(at);
                self.browser.observe(bytes, at);
            }
            Peer::Extension => {
                self.extension_activity = Some(at);
                self.extension.observe(bytes, at);
            }
        }
    }

    fn close(self, reason: TunnelEnd) -> DoorClose {
        let age_ms = |at: Instant| u64::try_from(at.elapsed().as_millis()).unwrap_or(u64::MAX);
        let close = [
            self.browser
                .close
                .map(|(at, code)| (at, Peer::Browser, code)),
            self.extension
                .close
                .map(|(at, code)| (at, Peer::Extension, code)),
        ]
        .into_iter()
        .flatten()
        .min_by_key(|(at, _, _)| *at);
        DoorClose {
            at_ms: (crate::objects::system_clock())(),
            reason,
            elapsed_ms: age_ms(self.started),
            browser_activity_age_ms: self.browser_activity.map(age_ms),
            extension_activity_age_ms: self.extension_activity.map(age_ms),
            ping_age_ms: self.extension.ping.map(age_ms),
            pong_age_ms: self.browser.pong.map(age_ms),
            close_peer: close.map(|(_, peer, _)| peer),
            close_code: close.and_then(|(_, _, code)| code),
        }
    }
}

#[derive(Serialize)]
#[serde(rename_all = "camelCase")]
struct DoorClose {
    at_ms: u64,
    reason: TunnelEnd,
    elapsed_ms: u64,
    browser_activity_age_ms: Option<u64>,
    extension_activity_age_ms: Option<u64>,
    ping_age_ms: Option<u64>,
    pong_age_ms: Option<u64>,
    close_peer: Option<Peer>,
    close_code: Option<u16>,
}

#[derive(Serialize)]
#[serde(
    tag = "event",
    rename_all = "kebab-case",
    rename_all_fields = "camelCase"
)]
enum DoorEvent {
    Opened {
        at_ms: u64,
        auth_ms: u64,
        upgrade_ms: u64,
    },
    Closed(DoorClose),
}

impl DoorEvent {
    fn at_ms(&self) -> u64 {
        match self {
            Self::Opened { at_ms, .. } => *at_ms,
            Self::Closed(close) => close.at_ms,
        }
    }
}

#[derive(Default)]
pub struct Diagnostics {
    door: Mutex<VecDeque<DoorEvent>>,
    tab: Mutex<Vec<TabEvent>>,
}

impl Diagnostics {
    pub(crate) fn opened(&self, trace: &TunnelTrace) {
        self.record_door(DoorEvent::Opened {
            at_ms: (crate::objects::system_clock())(),
            auth_ms: trace.auth_ms,
            upgrade_ms: trace.upgrade_ms,
        });
    }

    pub(crate) fn closed(&self, reason: TunnelEnd, trace: TunnelTrace) {
        self.record_door(DoorEvent::Closed(trace.close(reason)));
    }

    fn record_door(&self, event: DoorEvent) {
        // Diagnostics must not block a tunnel on a concurrent export.
        if let Ok(mut door) = self.door.try_lock() {
            if door.len() == EVENT_LIMIT {
                door.pop_front();
            }
            door.push_back(event);
        }
    }

    pub(crate) fn record_tab(&self, bytes: &[u8]) -> bool {
        if bytes.len() > TAB_REPORT_BYTES {
            return false;
        }
        let Ok(report) = serde_json::from_slice::<Vec<TabEvent>>(bytes) else {
            return false;
        };
        let now_ms = (crate::objects::system_clock())();
        if report.is_empty()
            || report.len() > EVENT_LIMIT
            || !report.iter().all(|event| event.valid(now_ms))
        {
            return false;
        }
        let Ok(mut tab) = self.tab.lock() else {
            return false;
        };
        *tab = report;
        true
    }

    pub(crate) fn snapshot(&self, since_ms: u64) -> Value {
        let cutoff = (crate::objects::system_clock())().saturating_sub(since_ms);
        let door = self.door.lock().map_or_else(
            |_| json!([]),
            |events| {
                json!(
                    events
                        .iter()
                        .filter(|event| event.at_ms() >= cutoff)
                        .collect::<Vec<_>>()
                )
            },
        );
        let tab = self.tab.lock().map_or_else(
            |_| json!([]),
            |events| {
                json!(
                    events
                        .iter()
                        .filter(|event| event.at_ms() >= cutoff)
                        .collect::<Vec<_>>()
                )
            },
        );
        json!({"door":door,"tab":tab,"sinceMs":since_ms})
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn observes_split_control_frames_without_treating_data_as_control() {
        let mut trace = TunnelTrace::new(&[0x82, 0x02, 0x89], 0, 0);
        trace.observe(Peer::Extension, &[0, 0x89]);
        trace.observe(Peer::Extension, &[0]);
        // Masked browser Pong and Close, with the two code bytes split across reads.
        trace.observe(
            Peer::Browser,
            &[0x8a, 0x80, 1, 2, 3, 4, 0x88, 0x82, 1, 2, 3, 4, 0x02],
        );
        trace.observe(Peer::Browser, &[0xea]);
        let report = serde_json::to_value(trace.close(TunnelEnd::Extension)).unwrap();
        assert!(report["pingAgeMs"].is_u64());
        assert!(report["pongAgeMs"].is_u64());
        assert_eq!(report["closePeer"], "browser");
        assert_eq!(report["closeCode"], 1000);
    }

    #[test]
    fn an_export_does_not_block_the_tunnel_observer() {
        let diagnostics = Diagnostics::default();
        let export = diagnostics.door.lock().unwrap();
        diagnostics.closed(TunnelEnd::Idle, TunnelTrace::new(&[], 0, 0));
        assert!(export.is_empty());
    }

    #[test]
    fn retains_only_the_latest_events_and_rejects_tab_data_outside_the_schema() {
        let diagnostics = Diagnostics::default();
        for _ in 0..5 {
            diagnostics.closed(TunnelEnd::Idle, TunnelTrace::new(&[], 0, 0));
        }
        for _ in 0..50 {
            diagnostics.closed(TunnelEnd::Browser, TunnelTrace::new(&[], 0, 0));
        }
        let at = (crate::objects::system_clock())();
        let event = json!({"event":"drop","atMs":at,"side":"unknown","category":"close-event","code":1006,"visibility":"visible"});
        let offline = json!({"event":"drop","atMs":at,"side":"client","category":"offline","visibility":"visible"});
        let mut inconsistent = offline.clone();
        inconsistent["side"] = json!("unknown");
        assert!(!diagnostics.record_tab(&serde_json::to_vec(&[inconsistent]).unwrap()));
        assert!(diagnostics.record_tab(&serde_json::to_vec(&[&event, &offline]).unwrap()));
        let mut invalid = event.clone();
        invalid["detail"] = json!("private");
        assert!(!diagnostics.record_tab(&serde_json::to_vec(&[invalid]).unwrap()));
        assert!(!diagnostics.record_tab(&serde_json::to_vec(&vec![&event; 51]).unwrap()));
        let snapshot = diagnostics.snapshot(MAX_WINDOW_MS);
        assert_eq!(snapshot["door"].as_array().unwrap().len(), 50);
        assert_eq!(snapshot["door"][0]["reason"], "browser");
        assert_eq!(snapshot["tab"], json!([event, offline]));
    }
}
