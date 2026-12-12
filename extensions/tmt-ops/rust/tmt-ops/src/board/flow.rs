//! Directed message volume from public exchange aggregates. A flight means
//! net growth between consecutive reads, never a replay of the first sample.
use super::{app::App, notes::single_line, usage_report::model::Traffic, view::fit};
use ratatui::{Frame, layout::Rect, style::Modifier};
use std::{cell::RefCell, collections::BTreeMap, time::Instant};
use tmt_cli_style::Role;
mod usage;

#[derive(Default)]
pub(super) struct State {
    usage: RefCell<usage::Usage>,
    pub open: bool,
    traffic: Option<Traffic>,
    failed: bool,
    increases: BTreeMap<usize, u64>,
    recent: BTreeMap<(std::sync::Arc<str>, std::sync::Arc<str>), Instant>,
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
pub(super) fn power(app: &App) -> u128 {
    app.flow.usage.borrow().total
}

#[derive(Clone)]
pub(super) struct Flight {
    pub at: Instant,
    pub path: Vec<(u16, u16)>,
    pub count: u64,
}

impl State {
    pub fn apply(&mut self, result: Result<Traffic, String>, now: Instant) {
        self.increases.clear();
        self.flights.borrow_mut().clear();
        self.currents.borrow_mut().clear();
        let Ok(next) = result else {
            self.failed = true;
            self.recent.clear();
            return;
        };
        self.recent
            .retain(|_, at| now.duration_since(*at).as_secs() < 8);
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
                        self.recent.insert((a.clone(), b.clone()), now);
                    }
                }
            }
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
    let mut flights = state.flights.borrow_mut();
    flights.clear();
    let mut currents = state.currents.borrow_mut();
    currents.clear();
    let look = app.look();
    let buf = frame.buffer_mut();
    let ink = |r| look.role(r);
    let strong = |r| ink(r).add_modifier(Modifier::BOLD);
    if footer.height > 0 {
        buf.set_stringn(footer.x,footer.y," 1 Agents   2 Activity   Esc Back   q Quit    › Volume / 1h    ● New traffic    ▰ TOK / 60s    ━ Messages / 1h    ~ Partial    · Unknown",footer.width as usize,ink(Role::Muted));
    }
    if area.height < 1 || area.width == 0 {
        return;
    }
    let x = area.x;
    let y = area.y;
    let w = area.width;
    let mut usage = state.usage.borrow_mut();
    usage.refresh(app, Instant::now());
    let messages = state
        .traffic
        .as_ref()
        .filter(|_| !state.failed)
        .map(|t| t.flows().iter().map(|f| u128::from(f.count)).sum::<u128>());
    let top = usage.paint(buf, app, area, messages);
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
        "1h · talk + reply"
    };
    let stamp = data.observed_at_ms / 1000;
    let extra = if unknown > 0 {
        format!(" ({unknown} unnamed)")
    } else {
        String::new()
    };
    let header = format!(
        " {status}   ╱   {total} messages{extra}   ╱   {} routes   ╱   {} senders → {} receivers   ╱   {:02}:{:02}:{:02} UTC",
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
    if area.height < 3 {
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
            .copied()
    };
    edges.sort_by_cached_key(|&(i, _, _, count)| {
        std::cmp::Reverse((
            recent(i),
            state.increases.get(&i).copied().unwrap_or_default(),
            count,
        ))
    });
    let wide = w >= 108;
    let side = if wide {
        (w / 4).min(38)
    } else {
        (w / 4).min(23)
    };
    let bottom = if area.height >= 16 && w >= 56 {
        (area.height / 5).clamp(3, 7)
    } else {
        area.height - 2
    };
    let table = area.bottom() - bottom;
    if table > y + 3 {
        let rows = table - y - 3;
        let cap = usize::from((rows / 2).clamp(2, 14));
        let mut left = Vec::new();
        let mut right = Vec::new();
        let mut shown = Vec::new();
        for &(i, a, b, n) in &edges {
            if (left.len() >= cap && !left.contains(&a))
                || (right.len() >= cap && !right.contains(&b))
            {
                continue;
            }
            if !left.contains(&a) {
                left.push(a);
            }
            if !right.contains(&b) {
                right.push(b);
            }
            shown.push((i, a, b, n));
            if shown.len() >= cap * 2 {
                break;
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
            " {}/{} routes   › volume / 1h   ● new ",
            shown.len(),
            edges.len()
        );
        let label_width = usize::from(end - start);
        let mid = start + ((label_width.saturating_sub(axis.chars().count())) / 2) as u16;
        buf.set_stringn(mid, y + 2, axis, usize::from(end - mid), ink(Role::Muted));
        for (out, nodes) in [(true, &left), (false, &right)] {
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
                if out { "   SENT" } else { "     IN" },
                strong(Role::Text),
            );
            for (j, &id) in nodes.iter().enumerate() {
                let count = if out { sent[id] } else { received[id] };
                let role = if out { Role::Link } else { Role::Working };
                let label = fit(&name(id), width);
                let ty = pos(j, nodes.len());
                buf.set_stringn(col + offset, ty, label, width, strong(Role::Text));
                let mut at = col + offset + width as u16;
                if wide {
                    let tok = usage.label(id);
                    buf.set_stringn(
                        at,
                        ty,
                        format!("{tok:>8}"),
                        8,
                        if usage.meter(id, 1) == Some(1) {
                            strong(Role::Working)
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
                            buf.set_string(left, ty + 1, "▰".repeat(n), ink(Role::Working));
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
                    buf.set_string(right, ty + 1, "━".repeat(len), ink(Role::Link));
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
        let peak = shown.iter().map(|e| e.3).max().unwrap_or(1);
        for &(i, a, b, n) in shown.iter().rev() {
            let from = pos(left.iter().position(|v| *v == a).unwrap(), left.len());
            let to = pos(right.iter().position(|v| *v == b).unwrap(), right.len());
            let gain = state.increases.get(&i).copied().unwrap_or_default();
            let role = if gain > 0 {
                Role::Accent
            } else if let Some(at) = recent(i) {
                if at.elapsed().as_secs() < 3 {
                    Role::Working
                } else {
                    Role::Link
                }
            } else if n == peak {
                Role::Working
            } else if n > peak / 4 {
                Role::Link
            } else {
                Role::Dim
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
    edges.sort_by_key(|e| std::cmp::Reverse(e.3));
    buf.set_stringn(
        x,
        table,
        " HOT ROUTES   /   messages in the last hour",
        usize::from(w),
        strong(Role::Accent),
    );
    let bar = usize::from(w / 3);
    for (j, &(i, a, b, n)) in edges.iter().take((bottom - 1) as usize).enumerate() {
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
        let len = (u128::from(n) * bar as u128).div_ceil(u128::from(edges[0].3)) as usize;
        buf.set_string(
            x,
            ty,
            "▰".repeat(len),
            ink(if j == 0 { Role::Working } else { Role::Link }),
        );
        buf.set_string(x + len as u16, ty, "╌".repeat(bar - len), ink(Role::Dim));
        buf.set_stringn(x + bar as u16, ty, route, w as usize - bar, ink(Role::Text));
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::board::usage_report::model::{Pair, Who};
    use ratatui::{Terminal, backend::TestBackend};
    fn traffic(t: u64, count: u64) -> Traffic {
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
    fn keyboard_and_frame_replay_on_the_opt_in_board() {
        use ratatui::crossterm::event::{KeyCode, KeyEvent, KeyModifiers};
        let mut app = crate::board::app::workspace::tests::board();
        app.glyphs = tmt_cli_style::Glyphs::Unicode;
        let key = |c| KeyEvent::new(KeyCode::Char(c), KeyModifiers::NONE);
        app.key(key('3'));
        assert_eq!(app.flow.open, crate::board::pulse::dashboard(&app));
        if !app.flow.open {
            return;
        }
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
