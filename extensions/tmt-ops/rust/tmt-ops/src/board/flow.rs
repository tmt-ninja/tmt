//! Directed message volume from public exchange aggregates. A flight means
//! net growth between consecutive reads, never a replay of the first sample.
use super::{app::App, notes::single_line, usage_report::model::Traffic, view::fit};
use ratatui::{Frame, layout::Rect, style::Modifier};
use std::{
    cell::{Cell, RefCell},
    collections::{BTreeMap, VecDeque},
    time::{Duration, Instant},
};
use tmt_cli_style::Role;
mod burn;
pub(super) mod counter;
mod heat;
mod usage;
use burn::Burn;

const LIVE: Duration = Duration::from_secs(120);
const INTRO: Duration = Duration::from_secs(30);

// Sparse one-second samples. Store only positive net changes, never one
// record per message. Instant bounds retention even if the host clock jumps.
#[derive(Default)]
struct Window {
    bins: VecDeque<(Instant, u64)>,
    total: u128,
}
impl Window {
    fn add(&mut self, now: Instant, n: u64) {
        self.total += u128::from(n);
        if let Some((at, value)) = self.bins.back_mut()
            && now.duration_since(*at) < Duration::from_secs(1)
        {
            *value = value.saturating_add(n);
        } else {
            self.bins.push_back((now, n));
        }
    }
    fn spark(&self, now: Instant) -> String {
        let mut bins = [None; 24];
        for &(t, n) in &self.bins {
            let i = (now.duration_since(t).as_secs() / 5) as usize;
            if i < bins.len() {
                let slot = &mut bins[23 - i];
                *slot = Some(slot.unwrap_or(0u64).saturating_add(n));
            }
        }
        let scale = super::spark_row::scale(bins.into_iter()).unwrap_or(1);
        bins.into_iter()
            .map(|n| {
                if n == Some(0) {
                    "╌"
                } else {
                    super::spark_row::glyph(n, scale)
                }
            })
            .collect()
    }

    fn trim(&mut self, now: Instant) -> bool {
        while self
            .bins
            .front()
            .is_some_and(|(t, _)| now.duration_since(*t) >= LIVE)
        {
            self.total -= u128::from(self.bins.pop_front().unwrap().1);
        }
        !self.bins.is_empty()
    }
}

#[derive(Default)]
pub(super) struct State {
    pub burn: Burn,
    pub palette: RefCell<super::pulse::Palette>,
    pub heat: heat::Heat,
    pub chart: RefCell<Vec<super::pulse::ChartBar>>,
    pub counters: RefCell<Vec<counter::Number>>,
    usage: RefCell<usage::Usage>,
    pub open: bool,
    traffic: Option<Traffic>,
    failed: bool,
    increases: BTreeMap<usize, u64>,
    recent: BTreeMap<(std::sync::Arc<str>, std::sync::Arc<str>), Window>,
    first: Option<Instant>,
    observed: Window,
    pub history: bool,
    pub page: Cell<usize>,
    pages: Cell<usize>,
    pub meters: RefCell<Vec<(Rect, Instant)>>,
    sampled: Option<Instant>,
    pub flights: RefCell<Vec<Flight>>,
    pub currents: RefCell<Vec<Current>>,
}

#[derive(Clone)]
pub(super) struct Current {
    pub path: std::rc::Rc<[(u16, u16)]>,
    pub volume: u64,
    pub offset: u64,
    pub at: Instant,
}

pub(super) fn instruments(frame: &mut Frame, app: &App, area: Rect) {
    let mut usage = app.flow.usage.borrow_mut();
    usage.refresh(app, Instant::now());
    usage.paint(frame.buffer_mut(), app, area, None);
}

#[derive(Clone)]
pub(super) struct Flight {
    pub at: Instant,
    pub path: Vec<(u16, u16)>,
    pub count: u64,
}

impl State {
    pub fn turn(&self, next: bool) {
        let page = self.page.get();
        self.page.set(if next {
            (page + 1).min(self.pages.get().saturating_sub(1))
        } else {
            page.saturating_sub(1)
        });
    }

    fn range(&self, len: usize, cap: usize) -> std::ops::Range<usize> {
        let pages = len.div_ceil(cap).max(1);
        self.pages.set(pages);
        let page = self.page.get().min(pages - 1);
        self.page.set(page);
        page * cap..((page + 1) * cap).min(len)
    }

    pub fn apply(&mut self, result: Result<Traffic, String>, now: Instant) {
        self.increases.clear();
        self.flights.borrow_mut().clear();
        self.currents.borrow_mut().clear();
        self.observed.trim(now);
        self.recent.retain(|_, w| w.trim(now));
        let Ok(next) = result else {
            self.failed = true;
            return;
        };
        self.first.get_or_insert(now);
        if !self.failed
            && let Some(old) = &self.traffic
            && next.observed_at_ms > old.observed_at_ms
            && next.observed_at_ms - old.observed_at_ms < 10_000
            && next.since_ms >= old.since_ms
        {
            for (i, f) in next.flows().iter().enumerate() {
                if let (Some(a), Some(b)) = (&f.sender, &f.recipient) {
                    let gain = f.count.saturating_sub(old.count(a, b).unwrap_or_default());
                    if gain > 0 {
                        self.increases.insert(i, gain);
                        self.recent
                            .entry((a.clone(), b.clone()))
                            .or_default()
                            .add(now, gain);
                    }
                }
            }
            self.observed.add(
                now,
                self.increases
                    .values()
                    .copied()
                    .fold(0u64, u64::saturating_add),
            );
        }
        self.failed = false;
        self.traffic = Some(next);
        self.sampled = Some(now);
    }
}

fn compact(v: u128) -> String {
    for (d, suffix) in [(1_000_000_000, "G"), (1_000_000, "M"), (1000, "k")] {
        if v >= d {
            return format!("{}.{:01}{suffix}", v / d, v % d * 10 / d);
        }
    }
    v.to_string()
}

pub(super) fn paint(frame: &mut Frame, app: &App, area: Rect, footer: Rect) {
    let state = &app.flow;
    state.heat.invalidate();
    let mut flights = state.flights.borrow_mut();
    flights.clear();
    let mut currents = state.currents.borrow_mut();
    currents.clear();
    let look = app.look();
    let buf = frame.buffer_mut();
    let ink = |r| look.role(r);
    let strong = |r| ink(r).add_modifier(Modifier::BOLD);
    if footer.height > 0 {
        buf.set_stringn(footer.x,footer.y," H Live / History   ← → Page   1 Agents   2 Activity   Esc Back   q Quit    ● New   › Volume   ▰ TOK / 60s   ━ Messages / 1h   ~ Partial",footer.width as usize,ink(Role::Muted));
    }
    if area.height < 1 || area.width == 0 {
        return;
    }
    let x = area.x;
    let y = area.y;
    let w = area.width;
    let mut usage = state.usage.borrow_mut();
    let now = Instant::now();
    usage.refresh(app, now);
    let preview = state
        .first
        .map(|t| INTRO.saturating_sub(now.duration_since(t)))
        .unwrap_or_default();
    let intro = !state.history && !preview.is_zero();
    let live = !state.history && !intro;
    let mode = if state.history {
        "HISTORY 1h".to_owned()
    } else if intro {
        format!("1h → LIVE in {}s", preview.as_millis().div_ceil(1000))
    } else {
        "LIVE 2m".to_owned()
    };
    let messages = state
        .traffic
        .as_ref()
        .filter(|_| !state.failed)
        .map(|t| t.flows().iter().map(|f| u128::from(f.count)).sum::<u128>());
    let top = usage.paint(buf, app, area, messages);
    if top == 5 && w >= 106 {
        let at = area.right() - 48;
        let label = if state.observed.bins.is_empty() {
            "OBS  ·  24 × 5s".to_string()
        } else {
            format!("OBS +{}  /  24 × 5s", compact(state.observed.total))
        };
        buf.set_stringn(at, y + top + 1, label, 23, ink(Role::Muted));
        buf.set_string(
            at + 24,
            y + top + 1,
            state.observed.spark(now),
            ink(Role::Link),
        );
    }
    let y = y + top;
    let area = Rect::new(x, y, w, area.height - top);
    let Some(data) = &state.traffic else {
        buf.set_stringn(
            x,
            y,
            if state.failed {
                " Flow unavailable · retrying"
            } else {
                " Reading exchange traffic…"
            },
            w as usize,
            ink(Role::Waiting),
        );
        return;
    };
    let Some(snapshot) = app.workspace_snapshot() else {
        return;
    };
    let name = |id: &str| {
        snapshot
            .roster
            .members
            .get(id)
            .map(|m| single_line(&m.name))
            .unwrap_or_else(|| format!("#{}", single_line(id).chars().take(8).collect::<String>()))
    };
    let mut sent = BTreeMap::<&str, u128>::new();
    let mut received = sent.clone();
    let mut total = 0u128;
    let mut unknown = 0u128;
    let mut edges = Vec::new();
    for (i, f) in data.flows().iter().enumerate() {
        if f.count == 0 {
            continue;
        }
        total += u128::from(f.count);
        if let (Some(a), Some(b)) = (f.sender.as_deref(), f.recipient.as_deref()) {
            *sent.entry(a).or_default() += u128::from(f.count);
            *received.entry(b).or_default() += u128::from(f.count);
            edges.push((i, a, b, f.count));
        } else {
            unknown += u128::from(f.count);
        }
    }
    let status = if state.failed {
        "STALE · retrying"
    } else {
        "1h"
    };
    let stamp = data.observed_at_ms / 1000;
    let extra = if unknown > 0 {
        format!(" ({unknown} unnamed)")
    } else {
        String::new()
    };
    let header = format!(
        " {mode}   ╱   {status} · {total} messages{extra} · {} routes   ╱   {} senders → {} receivers   ╱   {:02}:{:02}:{:02} UTC",
        edges.len(),
        sent.len(),
        received.len(),
        stamp / 3600 % 24,
        stamp / 60 % 60,
        stamp % 60
    );
    buf.set_stringn(
        x,
        y,
        header,
        w as usize,
        strong(if state.failed {
            Role::Waiting
        } else {
            Role::Accent
        }),
    );
    if area.height < 4 {
        return;
    }
    if edges.is_empty() {
        buf.set_stringn(
            x,
            y + 2,
            " No identified routes in this window.",
            w as usize,
            ink(Role::Muted),
        );
        if area.height >= 7 {
            usage.ranking(buf, app, Rect::new(x, y + 4, w, area.height - 4));
        }
        return;
    }
    let recent = |i: usize| {
        let edge = &data.flows()[i];
        state
            .recent
            .get(&(edge.sender.clone()?, edge.recipient.clone()?))
    };
    if live {
        sent.clear();
        received.clear();
        for &(i, a, b, _) in &edges {
            if let Some(active) = recent(i) {
                *sent.entry(a).or_default() += active.total;
                *received.entry(b).or_default() += active.total;
            }
        }
    }
    // Rank the small live set independently. Long-term volume remains
    // available in the table even after the last route has faded.
    edges.sort_by_key(|e| std::cmp::Reverse(e.3));
    let mut eligible = Vec::new();
    for &(i, a, b, n) in &edges {
        let window = if state.history { None } else { recent(i) };
        if live && window.is_none() {
            continue;
        }
        let count = if live {
            window.map_or(0, |w| w.total.min(u128::from(u64::MAX)) as u64)
        } else {
            n
        };
        eligible.push((i, a, b, count));
    }
    if !state.history {
        eligible.sort_by_cached_key(|&(i, _, _, _)| {
            std::cmp::Reverse(recent(i).map(|w| (w.bins.back().map(|b| b.0), w.total)))
        });
    }
    let wide = w >= 108;
    let side = if wide {
        (w / 4).min(38)
    } else {
        (w / 4).min(23)
    };
    let bottom = if area.height >= 16 && w >= 56 {
        (area.height / 5).clamp(if w >= 88 { 5 } else { 3 }, 7)
    } else {
        area.height - 2
    };
    let table = area.bottom() - bottom;
    if table > y + 3 {
        let rows = table - y - 3;
        let cap = usize::from((rows / 2).clamp(2, 14));
        let mut left = Vec::new();
        let mut right = Vec::new();
        let shown = &eligible[state.range(eligible.len(), cap)];
        if shown.is_empty() {
            buf.set_stringn(
                x,
                y + 2,
                " No new traffic observed  ·  H for history",
                usize::from(w),
                ink(Role::Muted),
            );
            usage.ranking(buf, app, Rect::new(x, y + 4, w, rows - 1));
        }
        for &(_, a, b, _) in shown {
            if !left.contains(&a) {
                left.push(a);
            }
            if !right.contains(&b) {
                right.push(b);
            }
        }
        left.sort_by_key(|id| std::cmp::Reverse(sent[id]));
        right.sort_by_key(|id| std::cmp::Reverse(received[id]));
        let pos = |idx: usize, len: usize| {
            y + 3 + (((2 * idx + 1) * usize::from(rows)) / (2 * len)) as u16
        };
        let start = x + side;
        let end = area.right() - side - 1;
        let axis = format!(
            " {}/{} routes  ‹ {}/{} › ",
            shown.len(),
            eligible.len(),
            state.page.get() + 1,
            state.pages.get()
        );
        let label_width = usize::from(end - start);
        let mid = start + ((label_width.saturating_sub(axis.chars().count())) / 2) as u16;
        if !shown.is_empty() {
            buf.set_stringn(mid, y + 2, axis, usize::from(end - mid), ink(Role::Muted));
        }
        for (out, nodes) in [(true, &left), (false, &right)] {
            if nodes.is_empty() {
                continue;
            }
            let col = if out { x } else { end + 1 };
            let label = if out { "SENDER" } else { "RECEIVER" };
            let offset = if out { 0 } else { 2 };
            let width = usize::from(side) - 9 - if wide { 8 } else { 0 };
            buf.set_stringn(col + offset, y + 2, label, width, strong(Role::Text));
            if wide {
                buf.set_stringn(
                    col + offset + width as u16,
                    y + 2,
                    " TOK 60s",
                    8,
                    ink(Role::Muted),
                );
            }
            buf.set_string(
                col + offset + side - 9,
                y + 2,
                match (live, out) {
                    (true, true) => " OUT 2m",
                    (true, false) => "  IN 2m",
                    (false, true) => " OUT 1h",
                    (false, false) => "  IN 1h",
                },
                strong(Role::Text),
            );
            for (j, &id) in nodes.iter().enumerate() {
                let count = if out { sent[id] } else { received[id] };
                let role = super::pulse::harness(app, id);
                let label = fit(&name(id), width);
                let ty = pos(j, nodes.len());
                buf.set_stringn(col + offset, ty, label, width, strong(role));
                let mut at = col + offset + width as u16;
                if wide {
                    let tok = usage.label(id);
                    buf.set_stringn(
                        at,
                        ty,
                        format!("{tok:>8}"),
                        8,
                        if usage.meter(id, 1) == Some(1) {
                            strong(role)
                        } else {
                            ink(Role::Muted)
                        },
                    );
                    at += 8;
                }
                buf.set_stringn(at, ty, format!("{:>7}", compact(count)), 7, strong(role));
                buf.set_string(
                    if out { start - 1 } else { col },
                    ty,
                    if out { "◆" } else { "▶" },
                    strong(role),
                );
                if rows as usize >= nodes.len() * 2 && ty + 1 < table {
                    let max = if out {
                        sent[nodes[0]]
                    } else {
                        received[nodes[0]]
                    };
                    let length = if wide {
                        usize::from(side - 4) / 2
                    } else {
                        usize::from(side - 3)
                    };
                    let len = (count * length as u128).div_ceil(max) as usize;
                    let left = col + offset;
                    if wide {
                        if let Some(n) = usage.meter(id, length) {
                            buf.set_string(left, ty + 1, "▰".repeat(n), ink(role));
                            super::pulse::member_bar(
                                app,
                                buf,
                                Rect::new(left, ty + 1, n as u16, 1),
                                id,
                                false,
                            );
                            buf.set_string(
                                left + n as u16,
                                ty + 1,
                                "╌".repeat(length - n),
                                ink(Role::Dim),
                            );
                        } else {
                            buf.set_string(left, ty + 1, "·".repeat(length), ink(Role::Dim));
                        }
                    }
                    let right = if wide { left + length as u16 + 1 } else { left };
                    buf.set_string(right, ty + 1, "━".repeat(len), ink(role));
                    buf.set_string(
                        right + len as u16,
                        ty + 1,
                        "─".repeat(length - len),
                        ink(Role::Dim),
                    );
                }
            }
        }
        // Two by four dots per terminal cell. Intersecting paths share dots.
        let span = usize::from(end - start);
        for &(i, a, b, n) in shown.iter().rev() {
            let from = pos(left.iter().position(|v| *v == a).unwrap(), left.len());
            let to = pos(right.iter().position(|v| *v == b).unwrap(), right.len());
            let gain = state.increases.get(&i).copied().unwrap_or_default();
            let active = recent(i);
            let age = active
                .and_then(|w| w.bins.back())
                .map(|(t, _)| now.duration_since(*t).as_secs());
            let fading = live && age.is_some_and(|s| s >= 90);
            let role = if fading {
                Role::Dim
            } else {
                super::pulse::harness(app, a)
            };
            let mut path = Vec::new();
            let steps = (span * 2).max(usize::from(from.abs_diff(to)) * 6);
            for s in 0..=steps {
                let t = s as f64 / steps as f64;
                let bend = t * t * (3. - 2. * t);
                let arch = if from == to && from > y + 4 {
                    1.4 * 4. * t * (1. - t)
                } else {
                    0.
                };
                let py = ((f64::from(from) + (f64::from(to) - f64::from(from)) * bend - arch) * 4.
                    + 1.5)
                    .round() as u32;
                let px = s * (2 * span + 1) / steps;
                let xy = (start + (px / 2) as u16, (py / 4) as u16);
                let cell = &mut buf[xy];
                let prev = cell.symbol().chars().next().unwrap_or(' ') as u32;
                let bit = [1, 2, 4, 64, 8, 16, 32, 128][(px % 2) * 4 + (py % 4) as usize];
                let mask = if (0x2800..0x2900).contains(&prev) {
                    prev
                } else {
                    0x2800
                };
                cell.set_char(char::from_u32(mask | bit).unwrap())
                    .set_style(ink(role));
                if !state.failed && path.last() != Some(&xy) {
                    path.push(xy);
                }
            }
            if gain > 0
                && let Some(at) = state.sampled
            {
                flights.push(Flight {
                    at,
                    path: path.clone(),
                    count: gain,
                });
            }
            if !path.is_empty()
                && !fading
                && let Some(at) = state.sampled
            {
                currents.push(Current {
                    path: path.into(),
                    volume: n,
                    offset: i as u64 * 421,
                    at,
                });
            }
        }
    }
    let compact_layout = table <= y + 3;
    if !compact_layout && w >= 88 && bottom >= 5 && !edges.is_empty() {
        state.heat.paint(
            buf,
            app,
            Rect::new(x, table, w, bottom),
            data,
            &edges,
            &name,
        );
        return;
    }
    if compact_layout {
        edges = eligible;
    }
    let limit = usize::from(bottom.saturating_sub(1)).max(1);
    let range = if compact_layout {
        state.range(edges.len(), limit)
    } else {
        0..limit.min(edges.len())
    };
    let peak = edges.iter().map(|e| e.3).max().unwrap_or(1);
    buf.set_stringn(
        x,
        table,
        if compact_layout {
            format!(
                " {} · {}/{} · {} routes",
                mode,
                state.page.get() + 1,
                state.pages.get(),
                edges.len()
            )
        } else {
            " HOT ROUTES   /   messages in the last hour".to_owned()
        },
        usize::from(w),
        strong(Role::Accent),
    );
    let bar = usize::from(w / 3);
    for (j, &(i, a, b, n)) in edges[range].iter().enumerate() {
        let ty = table + 1 + j as u16;
        let gain = state
            .increases
            .get(&i)
            .map_or(String::new(), |d| format!("  +{d}"));
        let route = format!(" {} → {}  {n}{gain}", name(a), name(b));
        if w < 56 {
            buf.set_stringn(x, ty, route, w as usize, ink(Role::Text));
            continue;
        }
        let len = (u128::from(n) * bar as u128).div_ceil(u128::from(peak)) as usize;
        buf.set_string(x, ty, "▰".repeat(len), ink(super::pulse::harness(app, a)));
        buf.set_string(x + len as u16, ty, "╌".repeat(bar - len), ink(Role::Dim));
        buf.set_stringn(x + bar as u16, ty, route, w as usize - bar, ink(Role::Text));
    }
}

#[cfg(test)]
pub(in crate::board) mod tests {
    use super::*;
    use crate::board::usage_report::model::{Pair, Who};
    use ratatui::{Terminal, backend::TestBackend};
    pub(in crate::board) fn traffic(t: u64, count: u64) -> Traffic {
        let who = |s: &str| Who {
            id: Some(s.into()),
            name: None,
            retired: false,
        };
        Traffic::from_pairs(
            0,
            t,
            [
                ("core", "infra", count),
                ("gui", "core", 22),
                ("core", "gui", 12),
                ("infra", "gui", 7),
                ("ops", "infra", 17),
                ("gui", "ops", 11),
            ]
            .into_iter()
            .map(|(a, b, count)| Pair {
                sender: who(a),
                recipient: who(b),
                kind: "talk".into(),
                count,
            }),
        )
        .unwrap()
    }
    #[test]
    fn dense_samples_bound_storage_and_idle_routes_expire() {
        let now = Instant::now();
        let mut w = Window::default();
        for ms in 0..240_000 {
            let t = now + Duration::from_millis(ms);
            w.trim(t);
            w.add(t, 1);
            assert!(w.bins.len() <= 120);
        }
        assert_eq!(w.total, 120_000);
        assert_eq!(
            w.spark(now + Duration::from_millis(239_999)),
            "█".repeat(24)
        );
        assert!(!w.trim(now + Duration::from_secs(360)));
        assert_eq!(w.total, 0);
        assert_eq!(w.spark(now + Duration::from_secs(360)), "·".repeat(24));
        let mut state = State::default();
        state.apply(Ok(traffic(1, 4)), now);
        assert!(state.observed.bins.is_empty());
        state.apply(Ok(traffic(2, 9)), now);
        assert_eq!(state.observed.total, 5);
        state.apply(Ok(traffic(3, 9)), now + LIVE);
        assert!(state.recent.is_empty());
        assert_eq!(state.observed.total, 0);
        assert!(state.observed.spark(now + LIVE).ends_with("╌"));
    }

    #[test]
    fn all_routes_are_reachable_and_pages_clamp_after_expiry() {
        let state = State::default();
        let mut rows = Vec::new();
        for _ in 0..10 {
            rows.extend(state.range(97, 10));
            state.turn(true);
        }
        assert_eq!(rows, (0..97).collect::<Vec<_>>());
        assert_eq!(state.range(2, 10), 0..2);
        assert_eq!(state.range(0, 10), 0..0);
        assert_eq!(state.page.get(), 0);
    }

    #[test]
    fn net_growth_only_and_reset_after_failure() {
        let mut state = State::default();
        let now = Instant::now();
        for (t, n, delta) in [(1, 30, 0), (2, 30, 0), (3, 27, 0), (4, 34, 7)] {
            state.apply(Ok(traffic(t, n)), now);
            assert_eq!(state.increases.values().sum::<u64>(), delta);
        }
        state.apply(Err("offline".into()), now);
        state.apply(Ok(traffic(6, 70)), now);
        assert!(state.increases.is_empty());
    }
    #[test]
    fn live_graph_fades_then_retires_routes_but_history_keeps_them() {
        let mut app = crate::board::app::workspace::tests::board();
        app.flow.open = true;
        let now = Instant::now();
        let draw = |app: &mut App| {
            let mut term = Terminal::new(TestBackend::new(120, 35)).unwrap();
            term.draw(|f| {
                crate::board::view::prepare(app, f.area());
                crate::board::view::render(f, app);
            })
            .unwrap();
            term.backend()
                .buffer()
                .content
                .iter()
                .map(|c| c.symbol())
                .collect::<String>()
        };
        app.flow.apply(Ok(traffic(1, 30)), now - LIVE);
        app.flow
            .apply(Ok(traffic(2, 37)), now - Duration::from_secs(91));
        let screen = draw(&mut app);
        assert!(screen.contains("LIVE 2m") && screen.contains("1/1 routes"));
        assert!(app.flow.currents.borrow().is_empty());
        app.flow.apply(Ok(traffic(3, 38)), now);
        draw(&mut app);
        assert_eq!(app.flow.currents.borrow()[0].volume, 8);
        app.flow.apply(Ok(traffic(4, 38)), now + LIVE);
        let screen = draw(&mut app);
        assert!(screen.contains("No new traffic observed") && screen.contains("HOT ROUTES"));
        assert!(app.flow.currents.borrow().is_empty());
        use ratatui::crossterm::event::{KeyCode, KeyEvent, KeyModifiers};
        app.key(KeyEvent::new(KeyCode::Char('H'), KeyModifiers::NONE));
        assert!(draw(&mut app).contains("HISTORY 1h"));
        assert_eq!(app.flow.currents.borrow().len(), 6);
    }
    #[test]
    fn keyboard_and_frame_replay_on_the_live_board() {
        use ratatui::crossterm::event::{KeyCode, KeyEvent, KeyModifiers};
        let mut app = crate::board::app::workspace::tests::board();
        app.glyphs = tmt_cli_style::Glyphs::Unicode;
        let key = |c| KeyEvent::new(KeyCode::Char(c), KeyModifiers::NONE);
        app.key(key('3'));
        assert!(!app.flow.open);
        crate::board::pulse::tests::live(&mut app);
        app.key(key('3'));
        assert!(app.flow.open);
        let mut terminal = Terminal::new(TestBackend::new(210, 53)).unwrap();
        let mut fx = crate::board::pulse::Animator::default();
        for (t, n) in [(100, 32), (200, 33)] {
            app.flow.apply(Ok(traffic(t, n)), Instant::now());
            terminal
                .draw(|frame| {
                    crate::board::view::prepare(&mut app, frame.area());
                    crate::board::view::render(frame, &app);
                    fx.capture(frame.buffer_mut(), &app);
                })
                .unwrap();
            assert!(fx.running());
            assert_eq!(!app.flow.flights.borrow().is_empty(), t == 200);
            assert!(!app.flow.currents.borrow().is_empty());
            // Check the actual paths. The footer and heading contain a legend.
            let buf = terminal.backend().buffer();
            let cells = app
                .flow
                .currents
                .borrow()
                .iter()
                .flat_map(|c| c.path.iter().map(|&p| &buf[p]))
                .collect::<Vec<_>>();
            assert!(cells.iter().any(|c| c.symbol() == "›"));
            assert_eq!(cells.iter().any(|c| c.symbol() == "●"), t == 200);
        }
        let mut buf = terminal.backend().buffer().clone();
        let started = Instant::now();
        for _ in 0..100 {
            assert!(fx.replay(&mut buf));
            std::hint::black_box(&buf);
        }
        println!(
            "210x53 cached replay: {:?} per frame",
            started.elapsed() / 100
        );
        app.key(key('2'));
        assert!(!app.flow.open);
        assert_eq!(app.shell.tab, crate::board::shell::OpsTab::Activity);
    }
    #[test]
    fn heat_map_pins_the_route_by_identity_and_pages_without_moving_the_graph() {
        use ratatui::crossterm::event::{MouseButton, MouseEvent, MouseEventKind};
        let mut app = crate::board::app::workspace::tests::board();
        app.flow.open = true;
        app.flow.apply(Ok(traffic(100, 31)), Instant::now());
        let draw = |app: &App| {
            let mut t = Terminal::new(TestBackend::new(88, 30)).unwrap();
            t.draw(|f| paint(f, app, f.area(), Rect::default()))
                .unwrap();
            t.backend()
                .buffer()
                .content
                .iter()
                .map(|c| c.symbol())
                .collect::<String>()
        };
        let event = |column, row, kind| MouseEvent {
            column,
            row,
            kind,
            modifiers: ratatui::crossterm::event::KeyModifiers::NONE,
        };
        assert!(draw(&app).contains("#core → #infra"));
        assert!(app.move_pointer(event(30, 27, MouseEventKind::Moved)));
        assert!(draw(&app).contains("#gui → #core"));
        app.mouse(
            event(30, 27, MouseEventKind::Down(MouseButton::Left)),
            Instant::now(),
        );
        assert!(!app.move_pointer(event(17, 26, MouseEventKind::Moved)));
        assert!(draw(&app).contains("◆ #gui → #core"));
        app.mouse(event(30, 27, MouseEventKind::ScrollDown), Instant::now());
        let next = draw(&app);
        assert!(next.contains("2/2") && next.contains("◆ #gui → #core"));
        assert_eq!(app.flow.page.get(), 0);
        app.mouse(
            event(30, 27, MouseEventKind::Down(MouseButton::Right)),
            Instant::now(),
        );
        assert!(draw(&app).contains("#gui → #ops"));
    }

    #[test]
    fn full_width_routes_and_clipped_terminals() {
        let mut app = crate::board::app::workspace::tests::board();
        app.flow.open = true;
        assert!(app.usage_report_want().unwrap().flow_only);
        app.flow.apply(Ok(traffic(100, 31)), Instant::now());
        app.flow.apply(Ok(traffic(200, 35)), Instant::now());
        for (w, h) in [(32, 10), (56, 21), (80, 24), (120, 30), (210, 53)] {
            let mut terminal = Terminal::new(TestBackend::new(w, h)).unwrap();
            terminal
                .draw(|frame| {
                    crate::board::view::prepare(&mut app, frame.area());
                    crate::board::view::render(frame, &app);
                })
                .unwrap();
            if w >= 80 {
                let flights = app.flow.flights.borrow();
                assert_eq!(flights.len(), 1);
                assert_eq!(flights[0].count, 4);
                assert!(flights[0].path.len() >= w as usize / 2);
            }
            if w == 120 {
                for row in terminal.backend().buffer().content.chunks(w as usize) {
                    println!(
                        "{}",
                        row.iter()
                            .map(|c| c.symbol())
                            .collect::<String>()
                            .trim_end()
                    );
                }
            }
        }
    }
}
