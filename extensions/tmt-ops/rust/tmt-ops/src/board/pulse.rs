//! Cached motion encodes measured volume. Only new observations launch packets.
use super::{app::App, shell::OpsTab};
use crate::look::Look;
use ratatui::{buffer::Buffer, style::Modifier};
use std::{
    sync::OnceLock,
    time::{Duration, Instant},
};
use tmt_cli_style::{Glyphs, Role};

const FLIGHT: Duration = Duration::from_millis(600);

pub(super) fn frame(app: &App) -> Duration {
    Duration::from_millis(if app.flow.open && !app.flow.flights.borrow().is_empty() {
        33
    } else {
        60
    })
}

fn enabled() -> bool {
    static ON: OnceLock<bool> = OnceLock::new();
    *ON.get_or_init(|| std::env::var_os("TMT_OPS_PULSE").is_some_and(|v| v == "1"))
}

pub(super) fn check_every(normal: Duration) -> Duration {
    if enabled() {
        Duration::from_millis(500)
    } else {
        normal
    }
}

pub(super) fn active(app: &App) -> bool {
    enabled()
        && !app.motion_off()
        && !app.framed()
        && (app.flow.open || app.shell.tab == OpsTab::Activity || !app.screen_mode())
        && !app.modal_open()
        && !app.help
        && !app.searching
        && app.input.is_none()
        && app.glyphs == Glyphs::Unicode
        && app.workspace_snapshot().is_some()
}

pub(super) fn dashboard(app: &App) -> bool {
    enabled() && app.glyphs == Glyphs::Unicode
}

#[derive(Default)]
pub(super) struct Animator {
    base: Option<Buffer>,
    tab: OpsTab,
    flow: bool,
    look: Look,
    tokens: Vec<(i64, Option<u64>, bool)>,
    flashes: Vec<(usize, Instant)>,
    burst: Option<(Instant, u128)>,
    flights: Vec<super::flow::Flight>,
    currents: Vec<super::flow::Current>,
    epoch: Option<Instant>,
    meters: Vec<(usize, usize)>,
    power: u128,
    matrix: Vec<(usize, usize, u64)>,
}

impl Animator {
    pub(super) fn running(&self) -> bool {
        self.burst.is_some()
            || !self.flashes.is_empty()
            || !self.flights.is_empty()
            || !self.currents.is_empty()
            || !self.meters.is_empty()
            || !self.matrix.is_empty()
    }

    pub(super) fn capture(&mut self, buf: &mut Buffer, app: &App) {
        if !dashboard(app) || app.workspace_snapshot().is_none() {
            if self.base.is_some() {
                *self = Self::default();
            }
            return;
        }
        let now = Instant::now();
        self.look = app.look();
        let live = active(app);
        if self.tokens.is_empty() || app.pulse_sample {
            let series = app.usage_series(Default::default(), crate::status::now_ms());
            let next = series
                .buckets
                .iter()
                .map(|bucket| {
                    let value: Option<u64> = bucket.tokens.and_then(|v| v.try_into().ok());
                    (bucket.from_ms, value, bucket.complete())
                })
                .collect::<Vec<_>>();
            // The five-minute intervals slide at each meter tick. Compare only
            // the newest window, never count older bars shifting left as growth.
            let gain = match (self.tokens.last(), next.last()) {
                (Some((a, Some(prev), _)), Some((b, Some(value), _)))
                    if b >= a && b - a < 300_000 =>
                {
                    value.saturating_sub(*prev)
                }
                _ => 0,
            };
            self.tokens = next;
            if gain > 0 && live && app.pulse_sample && buf.area.height >= 24 {
                self.burst = Some((now, 1200 - 70 * u128::from(gain.ilog2().min(12))));
            }
        }
        self.rail(buf);
        self.currents.clear();
        self.meters.clear();
        self.matrix.clear();
        if !live {
            self.base = None;
            self.flashes.clear();
            self.burst = None;
            self.flights.clear();
            return;
        }
        if self.flow != app.flow.open {
            self.base = None;
        }
        self.flow = app.flow.open;
        self.flights.clear();
        if self.flow {
            self.currents.clone_from(&app.flow.currents.borrow());
            self.flights.extend(
                app.flow
                    .flights
                    .borrow()
                    .iter()
                    .filter(|f| now.duration_since(f.at) < FLIGHT)
                    .cloned(),
            );
        }
        let area = super::view::workspace_body(app, buf.area);
        let right = if self.flow || app.shell.tab == OpsTab::Activity {
            area.right()
        } else {
            app.agents_body(area)
                .and_then(|b| b.placement.columns())
                .map_or(area.right(), |(list, _)| list.right())
        };
        self.power = if self.flow || area.y >= 8 {
            super::flow::power(app)
        } else {
            0
        };
        if self.power > 0 || !self.currents.is_empty() {
            self.collect_meters(buf, right);
        }
        if !self.flow && app.shell.tab == OpsTab::Activity {
            self.collect_matrix(app, buf);
        }
        self.record(
            buf,
            app.shell.tab,
            if self.flow {
                app.pulse_sample
            } else {
                app.pulse_data
            },
            right,
            now,
        );
    }

    fn collect_matrix(&mut self, app: &App, buf: &Buffer) {
        use super::orchestration::{Control, route_matrix};
        let state = &app.orchestration;
        if !state.follow_now || state.failure.is_some() || state.unavailable {
            return;
        }
        let Some(snapshot) = state.snapshot() else {
            return;
        };
        let members = route_matrix::members(app, snapshot);
        for (area, control) in state.hits.borrow().iter() {
            let Control::MatrixCell(i, j, None) = *control else {
                continue;
            };
            let (Some(a), Some(b)) = (members.get(i), members.get(j)) else {
                continue;
            };
            let Some(pair) = snapshot.sending.pair(&a.identity_id, &b.identity_id) else {
                continue;
            };
            if pair.count == 0 || area.is_empty() {
                continue;
            }
            let row = area.intersection(buf.area);
            if row.is_empty() {
                continue;
            }
            let start = buf.index_of(row.x, row.y);
            let cells = &buf.content[start..start + usize::from(row.width)];
            if let Some(at) = cells.iter().position(|c| matches!(c.symbol(), "✓" | "◷")) {
                self.matrix.push((
                    start + at,
                    cells.len() - at,
                    1200 - 100 * u64::from(pair.count.ilog2().min(8)),
                ));
            }
        }
    }

    // Only inspect the data columns on a content paint. Never scan conversation
    // text during replay, or animate the gaps of an empty meter.
    fn collect_meters(&mut self, buf: &Buffer, right: u16) {
        let w = usize::from(buf.area.width);
        if w == 0 {
            return;
        }
        for (y, row) in buf.content.chunks_exact(w).enumerate().skip(3) {
            let header = y < 7 && w >= 88 && buf.area.height >= 27;
            let end = if header { w } else { usize::from(right).min(w) };
            let mut i = 0;
            let meter = |x: usize| {
                matches!(
                    row[x].symbol(),
                    "▰" | "▁" | "▂" | "▃" | "▄" | "▅" | "▆" | "▇" | "█"
                ) || (header && row[x].symbol() == "▀")
            };
            while i < end {
                if !meter(i) {
                    i += 1;
                    continue;
                }
                let start = i;
                while i < end && meter(i) {
                    i += 1;
                }
                if i - start >= 2 || header {
                    self.meters.push((y * w + start, i - start));
                    if self.meters.len() >= 192 {
                        return;
                    }
                }
            }
        }
    }

    fn rail(&self, buf: &mut Buffer) {
        let w = usize::from(buf.area.width);
        if w < 40 || buf.area.height < 24 {
            return;
        }
        let row = &mut buf.content[2 * w..3 * w];
        let width = self.tokens.len() + 12;
        let Some(x) = row
            .windows(width)
            .rposition(|s| s.iter().all(|c| matches!(c.symbol(), " " | "─")))
        else {
            return;
        };
        let label = if self.tokens.iter().any(|v| v.1.is_some() && !v.2) {
            " ~TOK / 5m "
        } else {
            "  TOK / 5m "
        };
        for (c, ch) in row[x..].iter_mut().zip(label.chars()) {
            c.set_char(ch).set_style(self.look.role(Role::Accent));
        }
        let max = super::spark_row::scale(self.tokens.iter().map(|v| v.1)).unwrap_or(1);
        for (c, &(_, v, _)) in row[x + label.len()..].iter_mut().zip(&self.tokens) {
            let role = match v {
                None | Some(0) => Role::Dim,
                Some(n) if n > max / 2 => Role::Working,
                _ => Role::Link,
            };
            c.set_symbol(if v == Some(0) {
                "╌"
            } else {
                super::spark_row::glyph(v, max)
            })
            .set_style(self.look.role(role));
        }
    }

    fn record(&mut self, buf: &mut Buffer, tab: OpsTab, data: bool, right: u16, now: Instant) {
        if let Some(old) = &self.base
            && old.area == buf.area
            && self.tab == tab
        {
            self.flashes
                .retain(|(i, _)| old.content[*i].symbol() == buf.content[*i].symbol());
            if data && buf.area.width > 0 {
                let w = usize::from(buf.area.width);
                let changes = old
                    .content
                    .iter()
                    .zip(&buf.content)
                    .enumerate()
                    .skip(w * 3)
                    .filter(|(i, (a, b))| {
                        i % w < usize::from(right)
                            && (!self.flow || (3..7).contains(&(i / w)))
                            && a.symbol() != b.symbol()
                            && b.symbol().chars().any(|c| {
                                c.is_ascii_digit()
                                    || matches!(c, '▁'..='█' | '▀' | '▰' | '▱' | '▲' | '✓')
                            })
                    })
                    .map(|(i, _)| (i, now))
                    .take(97)
                    .collect::<Vec<_>>();
                if changes.len() <= 96 {
                    self.flashes.extend(changes);
                }
            }
        } else {
            self.flashes.clear();
        }
        self.tab = tab;
        if let Some(old) = &mut self.base {
            old.clone_from(buf);
        } else {
            self.base = Some(buf.clone());
        }
        self.paint(buf, now);
    }

    pub(super) fn replay(&mut self, buf: &mut Buffer) -> bool {
        let Some(base) = &self.base else { return false };
        if base.area != buf.area {
            return false;
        }
        buf.content.clone_from(&base.content);
        self.paint(buf, Instant::now());
        true
    }

    fn paint(&mut self, buf: &mut Buffer, now: Instant) {
        let bright = self.look.role(Role::Text).add_modifier(Modifier::BOLD);
        let elapsed = now
            .duration_since(*self.epoch.get_or_insert(now))
            .as_millis() as u64;
        let accent = self.look.role(Role::Accent).add_modifier(Modifier::BOLD);
        let working = self.look.role(Role::Working).add_modifier(Modifier::BOLD);
        // A moving highlight on the filled portion only. The numerical value
        // and the end of the bar remain stable between samples.
        let w = usize::from(buf.area.width).max(1);
        let tempo = 2200 - 70 * u64::from(self.power.max(1).ilog2().min(20));
        for &(start, len) in &self.meters {
            let y = start / w;
            if y < 7 && w >= 88 && buf.area.height >= 27 && start % w < 3 * (w / 5).min(36) {
                let x = start % w;
                let phase = ((elapsed % tempo) * ((w + 12) as u64) / tempo) as usize;
                for j in 0..len {
                    let dx = phase.abs_diff(x + j + y - 3);
                    if dx < 6 {
                        buf.content[start + j].set_style(if dx < 2 { bright } else { accent });
                    }
                }
                continue;
            }
            let period = tempo + 500 / (len as u64);
            let head = (((elapsed + 137 * y as u64) % period) * (len + 3) as u64 / period) as usize;
            for j in head.saturating_sub(2)..(head + 1).min(len) {
                buf.content[start + j].set_style(if j == head { bright } else { accent });
            }
        }
        for &(start, len, period) in &self.matrix {
            let phase =
                (((elapsed + start as u64 * 13) % period) * (len + 2) as u64 / period) as usize;
            for j in phase.saturating_sub(2)..(phase + 1).min(len) {
                let cell = &mut buf.content[start + j];
                if cell
                    .symbol()
                    .chars()
                    .any(|c| c.is_ascii_digit() || c == '▰')
                {
                    cell.set_style(if j == phase { bright } else { accent });
                }
            }
        }
        // Chevrons show the one-hour aggregate, not live deliveries. Their
        // spacing and velocity both encode traffic, independently of frame rate.
        self.currents.retain(|c| {
            if now.duration_since(c.at) >= Duration::from_secs(5) {
                return false;
            }
            let level = u64::from(c.volume.ilog2().min(8));
            let period = 5200 - 450 * level;
            let len = c.path.len();
            let n = (1 + level as usize / 2).min((len / 14).max(1));
            let phase = (((elapsed + c.offset) % period) * len as u64 / period) as usize;
            for k in 0..n {
                let head = (phase + len * k / n) % len;
                for j in head.saturating_sub(5 + level as usize)..head {
                    buf[c.path[j]].set_style(if j + 2 >= head {
                        working
                    } else {
                        self.look.role(Role::Link)
                    });
                }
                buf[c.path[head]]
                    .set_char('›')
                    .set_style(if level >= 3 { bright } else { accent });
            }
            true
        });
        if let Some((at, duration)) = self.burst {
            let elapsed = now.duration_since(at).as_millis();
            let w = usize::from(buf.area.width);
            if elapsed >= duration || buf.area.height < 24 {
                self.burst = None;
            } else {
                let x = (w as u128 * elapsed / duration) as usize;
                for (i, c) in buf.content[2 * w..3 * w]
                    .iter_mut()
                    .enumerate()
                    .take(x + 1)
                    .skip(x.saturating_sub(7))
                {
                    if matches!(c.symbol(), "─" | " ") {
                        c.set_char(if i == x { '▸' } else { '━' })
                            .set_style(if i == x {
                                bright
                            } else {
                                self.look.role(Role::Working)
                            });
                    }
                }
            }
        }
        self.flights.retain(|f| {
            let age = now.duration_since(f.at);
            if age >= FLIGHT {
                return false;
            }
            // Leave the packet at its destination for the last frame.
            let head = ((age.as_millis() * f.path.len() as u128 / (FLIGHT.as_millis() - 33))
                as usize)
                .min(f.path.len() - 1);
            let trail = 4 + f.count.ilog2().min(8) as usize;
            for (j, &p) in f
                .path
                .iter()
                .enumerate()
                .take(head + 1)
                .skip(head.saturating_sub(trail))
            {
                if j == head {
                    buf[p].set_char('●').set_style(bright);
                } else {
                    buf[p].set_style(self.look.role(Role::Accent).add_modifier(Modifier::BOLD));
                }
            }
            true
        });
        self.flashes.retain(|(i, at)| {
            let age = now.duration_since(*at).as_millis();
            if age < 210 {
                buf.content[*i]
                    .modifier
                    .insert(Modifier::REVERSED | Modifier::BOLD);
            } else if age < 780 {
                buf.content[*i]
                    .set_style(self.look.role(Role::Working).add_modifier(Modifier::BOLD));
            }
            age < 780
        });
    }
}
#[cfg(test)]
mod tests {
    use super::*;
    use ratatui::layout::Rect;
    #[test]
    fn flight_arrives_then_stops_without_another_read() {
        let mut fx = Animator::default();
        let start = Instant::now();
        fx.flights.push(crate::board::flow::Flight {
            at: start,
            path: (0..100).map(|x| (x, 0)).collect(),
            count: 1,
        });
        for (ms, position) in [(0, Some(0)), (285, Some(50)), (580, Some(99)), (600, None)] {
            let mut buf = Buffer::empty(Rect::new(0, 0, 100, 1));
            fx.paint(&mut buf, start + Duration::from_millis(ms));
            assert_eq!(buf.content.iter().position(|c| c.symbol() == "●"), position);
            assert_eq!(fx.running(), position.is_some());
        }
    }
    #[test]
    fn historical_streams_move_without_creating_messages_and_stop_on_stale_data() {
        let now = Instant::now();
        let mut fx = Animator::default();
        for (y, volume) in [(0, 1), (1, 64)] {
            fx.currents.push(crate::board::flow::Current {
                at: now,
                volume,
                offset: 0,
                path: (0..100).map(|x| (x, y)).collect::<Vec<_>>().into(),
            });
        }
        let mut a = Buffer::empty(Rect::new(0, 0, 100, 2));
        let mut b = a.clone();
        fx.paint(&mut a, now);
        fx.paint(&mut b, now + Duration::from_millis(500));
        assert_ne!(a, b);
        assert!(!b.content.iter().any(|c| c.symbol() == "●"));
        let counts = b
            .content
            .chunks(100)
            .map(|r| r.iter().filter(|c| c.symbol() == "›").count())
            .collect::<Vec<_>>();
        assert_eq!(counts, [1, 4]);
        fx.paint(&mut b, now + Duration::from_secs(5));
        assert!(!fx.running());
    }
    #[test]
    fn instruments_fit_both_workspaces() {
        use ratatui::{Terminal, backend::TestBackend};
        for tab in [OpsTab::Agents, OpsTab::Activity] {
            let mut app = crate::board::orchestration::tests::captures::case(
                "orchestration-roster",
                Look::default(),
            );
            app.shell.tab = tab;
            app.glyphs = Glyphs::Unicode;
            for (w, h) in [(82, 24), (120, 35), (210, 52)] {
                let mut term = Terminal::new(TestBackend::new(w, h)).unwrap();
                let mut fx = Animator::default();
                term.draw(|f| {
                    crate::board::view::prepare(&mut app, f.area());
                    crate::board::view::render(f, &app);
                    fx.capture(f.buffer_mut(), &app);
                })
                .unwrap();
                let buf = term.backend().buffer();
                let headline = buf
                    .content
                    .chunks(w as usize)
                    .nth(3)
                    .unwrap()
                    .iter()
                    .map(|c| c.symbol())
                    .collect::<String>();
                assert_eq!(headline.contains("AGENTS  /  60s"), enabled() && w >= 100);
                if w == 120 {
                    for row in buf.content.chunks(w as usize).take(15) {
                        println!("{}", row.iter().map(|c| c.symbol()).collect::<String>());
                    }
                }
            }
        }
    }
    #[test]
    fn quiet_samples_do_not_animate() {
        let mut fx = Animator::default();
        let mut buf = Buffer::empty(Rect::new(0, 0, 100, 30));
        fx.tokens = vec![
            (0, None, false),
            (1, Some(0), true),
            (2, Some(1), true),
            (3, Some(8), true),
        ];
        fx.rail(&mut buf);
        let row = buf.content[200..300]
            .iter()
            .map(|c| c.symbol())
            .collect::<String>();
        assert!(!row.contains("~TOK") && row.contains("·╌▁█"));
        assert!(!fx.running());
    }
    #[test]
    fn pulse_flashes_only_new_values_and_expires_without_staining_the_base() {
        let mut fx = Animator::default();
        let t = Instant::now();
        let mut buf = Buffer::empty(Rect::new(0, 0, 70, 30));
        fx.record(&mut buf, OpsTab::Activity, false, 70, t);
        let mut changed = fx.base.clone().unwrap();
        changed[(4, 9)].set_char('8');
        fx.record(&mut changed, OpsTab::Activity, true, 70, t);
        assert!(changed[(4, 9)].modifier.contains(Modifier::REVERSED));
        let mut later = fx.base.clone().unwrap();
        fx.paint(&mut later, t + Duration::from_secs(1));
        assert_eq!(later[(4, 9)], fx.base.as_ref().unwrap()[(4, 9)]);
        assert!(!fx.replay(&mut Buffer::empty(Rect::new(0, 0, 69, 30))));
    }
}
