//! Cached motion encodes measured volume. Only new observations launch packets.
use super::{app::App, shell::OpsTab};
use crate::look::Look;
use ratatui::{buffer::Buffer, layout::Rect, style::Modifier};
use std::time::{Duration, Instant};
use tmt_cli_style::{Glyphs, Role};

const FLIGHT: Duration = Duration::from_millis(600);

pub(super) fn frame(app: &App) -> Duration {
    Duration::from_millis(if app.flow.open && !app.flow.flights.borrow().is_empty() {
        33
    } else {
        60
    })
}

pub(super) fn active(app: &App) -> bool {
    dashboard(app)
        && !app.motion_off()
        && !app.framed()
        && (app.flow.open || app.shell.tab == OpsTab::Activity || !app.screen_mode())
        && !app.modal_open()
        && !app.help
        && !app.searching
        && app.input.is_none()
}

pub(super) fn dashboard(app: &App) -> bool {
    app.glyphs == Glyphs::Unicode
        && app
            .workspace_snapshot()
            .is_some_and(|s| !s.preferences.live_board_off)
}

const AFTERGLOW: Duration = Duration::from_secs(6);
/// The most providers the legend names.
const LEGEND: usize = 5;

// Keep the legend order of visible providers stable as the roster changes. Ops
// consumes the workspace's inventory and never needs a compiled driver list;
// each provider's color is [`super::inventory::provider_role`].
#[derive(Default)]
pub(super) struct Palette([Option<String>; LEGEND]);
impl Palette {
    fn update(&mut self, mut names: std::collections::BTreeSet<&str>) {
        for slot in &mut self.0 {
            if let Some(id) = slot
                && !names.remove(id.as_str())
            {
                *slot = None;
            }
        }
        for (slot, id) in self.0.iter_mut().filter(|v| v.is_none()).zip(names) {
            *slot = Some(id.to_owned());
        }
    }
}

/// A provider's chart color; the default foreground where the map gives none.
pub(super) fn provider_color(app: &App, driver: &str) -> Role {
    app.references.driver_role(driver).unwrap_or(Role::Text)
}

pub(super) fn update_palette<'a>(app: &'a App, observed: impl Iterator<Item = &'a str>) {
    let roster = app.references.agents.keys().map(|id| driver(app, id));
    app.flow.palette.borrow_mut().update(
        observed
            .chain(roster)
            .filter(|id| super::limits::Provider::from_driver(id).is_some())
            .collect(),
    );
}

pub(super) fn harness(app: &App, id: &str) -> Role {
    if !dashboard(app) {
        return Role::Text;
    }
    provider_color(app, driver(app, id))
}

pub(super) fn harness_label(app: &App, id: &str) -> String {
    let id = driver(app, id);
    if id.is_empty() {
        "—".into()
    } else {
        provider_label(id)
    }
}

pub(super) fn provider_label(id: &str) -> String {
    super::limits::Provider::from_driver(id).map_or_else(|| "Unknown".into(), |p| p.label())
}

fn driver<'a>(app: &'a App, id: &str) -> &'a str {
    let Some(agent) = app.references.agents.get(id) else {
        return "";
    };
    agent
        .runtime
        .as_deref()
        .filter(|s| !s.is_empty())
        .or_else(|| agent.parameters["resume"]["driver"].as_str())
        .unwrap_or_default()
}

pub(super) fn legend(app: &App, buf: &mut Buffer, x: u16, y: u16) {
    let mut col = x;
    let palette = app.flow.palette.borrow();
    for id in palette.0.iter().flatten() {
        let role = provider_color(app, id);
        let label = provider_label(id);
        buf.set_stringn(col, y, format!("◆ {label}"), 9, app.look().role(role));
        col += label.len().min(7) as u16 + 4;
    }
}

// Only register cells belonging to the named agent, on a content frame.
// A positive consumption delta starts a pulse. A historical bar alone cannot.
pub(super) fn member_bar(app: &App, buf: &mut Buffer, rect: Rect, id: &str, selected: bool) {
    if !dashboard(app) || selected || rect.is_empty() {
        return;
    }
    let color = app.look().role(harness(app, id)).fg;
    if let Some(fg) = color {
        for x in rect.x..rect.right() {
            let cell = &mut buf[(x, rect.y)];
            if filled(cell.symbol()) {
                cell.fg = fg;
            }
        }
    }
    if let Some(t) = app
        .agents_live
        .last_burn(id)
        .filter(|t| t.elapsed() < AFTERGLOW)
    {
        app.flow.meters.borrow_mut().push((rect, t));
    }
}
fn filled(s: &str) -> bool {
    matches!(
        s,
        "░" | "▒" | "▓" | "▰" | "▁" | "▂" | "▃" | "▄" | "▅" | "▆" | "▇" | "█" | "▀"
    )
}

#[derive(Clone, Copy)]
pub(super) struct ChartBar {
    pub area: Rect,
    pub saved: bool,
    pub from: u64,
    pub to: u64,
    pub value: u64,
    pub selected: bool,
}

#[derive(Default)]
pub(super) struct Animator {
    counters: Vec<super::flow::counter::Counter>,
    bars: Vec<(ChartBar, Instant)>,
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
    meters: Vec<(Rect, Instant)>,
    rail_y: usize,
    matrix: Vec<(usize, usize, u64, Instant)>,
}

impl Animator {
    pub(super) fn running(&self) -> bool {
        self.counters.iter().any(|c| c.running())
            || self.burst.is_some()
            || !self.flashes.is_empty()
            || !self.flights.is_empty()
            || !self.currents.is_empty()
            || !self.meters.is_empty()
            || !self.matrix.is_empty()
    }

    pub(super) fn capture(&mut self, buf: &mut Buffer, app: &App) {
        if !dashboard(app) {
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
        self.rail_y = if super::view::instruments(app, buf.area) {
            7
        } else {
            2
        };
        self.rail(buf);
        self.currents.clear();
        self.meters.clear();
        self.matrix.clear();
        if !live {
            self.counters.clear();
            self.bars.clear();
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
        self.meters.clone_from(&app.flow.meters.borrow());
        let same_view =
            self.base.as_ref().is_some_and(|b| b.area == buf.area) && self.tab == app.shell.tab;
        let old = std::mem::take(&mut self.counters);
        for (i, &n) in app.flow.counters.borrow().iter().enumerate() {
            self.counters.push(super::flow::counter::Counter::sample(
                if same_view { old.get(i) } else { None },
                n,
                now,
            ));
        }
        let previous = std::mem::take(&mut self.bars);
        for (i, &bar) in app.flow.chart.borrow().iter().enumerate() {
            // A rolling window can move both endpoints every tick. Only
            // re-light real changes, a new selection, or a change of range.
            let start = previous
                .get(i)
                .filter(|(old, _)| {
                    same_view
                        && old.saved == bar.saved
                        && old.value == bar.value
                        && (!bar.selected || old.selected)
                        && old.from < bar.to
                        && bar.from < old.to
                })
                .map_or(now, |(_, at)| *at);
            self.bars.push((bar, start));
            if bar.value > 0 && now.duration_since(start) < AFTERGLOW {
                self.meters.push((bar.area, start));
            }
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
        let epoch_ms = crate::status::now_ms();
        let now = Instant::now();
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
            let Some(age) = pair
                .last_at_ms
                .and_then(|time| epoch_ms.checked_sub(time))
                .map(Duration::from_millis)
                .filter(|age| *age < AFTERGLOW)
            else {
                continue;
            };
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
                    now + (AFTERGLOW - age),
                ));
            }
        }
    }

    fn rail(&self, buf: &mut Buffer) {
        let w = usize::from(buf.area.width);
        if w < 40 || buf.area.height < 24 {
            return;
        }
        let row = &mut buf.content[self.rail_y.max(2) * w..(self.rail_y.max(2) + 1) * w];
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
                            && a.symbol() != b.symbol()
                            && !self.counters.iter().any(|c| {
                                c.number
                                    .area
                                    .contains(((i % w) as u16, (i / w) as u16).into())
                            })
                            && (!self.flow || (3..7).contains(&(i / w)))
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
        for c in &mut self.counters {
            c.paint(buf, now);
        }
        let elapsed = now
            .duration_since(*self.epoch.get_or_insert(now))
            .as_millis() as u64;
        let accent = self.look.role(Role::Accent).add_modifier(Modifier::BOLD);

        // A moving highlight on the filled portion only. The numerical value
        // and the end of the bar remain stable between samples.
        self.meters.retain(|&(rect, at)| {
            let age = now.duration_since(at);
            if age >= AFTERGLOW {
                return false;
            }
            // Three sweeps decelerate as the last measured activity ages.
            let t = age.as_secs_f64() / AFTERGLOW.as_secs_f64();
            let phase = (3.0 * t * (2.0 - t)).fract();
            let head = (phase * f64::from(rect.width + 3)) as u16;
            for y in rect.y..rect.bottom() {
                for j in head.saturating_sub(2)..(head + 1).min(rect.width) {
                    let cell = &mut buf[(rect.x + j, y)];
                    if filled(cell.symbol()) {
                        if j == head && t < 0.7 {
                            cell.set_style(bright);
                        } else {
                            cell.modifier.insert(Modifier::BOLD);
                        }
                    }
                }
            }
            true
        });
        self.matrix.retain(|entry| entry.3 > now);
        for &(start, len, period, _) in &self.matrix {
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
        // Chevrons show the selected window's volume, not deliveries. Their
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
                    buf[c.path[j]].modifier.insert(Modifier::BOLD);
                }
                buf[c.path[head]].set_char('›').set_style(bright);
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
                for (i, c) in buf.content[self.rail_y.max(2) * w..(self.rail_y.max(2) + 1) * w]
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
pub(in crate::board) mod tests {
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
    /// The hues Core publishes for the fixtures' drivers, from identities outside the
    /// roster: Claude amber and Codex green, as the built-in descriptors declare them.
    pub(in crate::board) fn published_hues(app: &mut App) {
        for (driver, hue) in [("claude", "amber"), ("codex", "green")] {
            app.references.agents.insert(
                format!("hue-{driver}"),
                crate::board::inventory::Agent {
                    runtime: Some(driver.into()),
                    hue: Some(hue.into()),
                    ..Default::default()
                },
            );
        }
    }

    pub(in crate::board) fn live(app: &mut App) {
        app.view
            .as_mut()
            .unwrap()
            .home
            .as_mut()
            .unwrap()
            .workspace
            .preferences
            .live_board_off = false;
    }
    #[test]
    fn palettes_and_pulses_are_per_member() {
        let mut palette = Palette::default();
        let ids = ["a", "b", "c", "d", "e", "f"];
        palette.update(ids.into_iter().collect());
        assert_eq!(palette.0.iter().flatten().count(), LEGEND);
        palette.update(ids[1..].iter().copied().collect());
        assert_eq!(palette.0[0].as_deref(), Some("f"));
        assert_eq!(palette.0[1].as_deref(), Some("b"));
        let mut app = crate::board::app::workspace::tests::board();
        live(&mut app);
        app.glyphs = Glyphs::Unicode;
        let at = Instant::now();
        app.agents_live.observe_burn(
            [("busy".into(), Some(true)), ("idle".into(), Some(false))].into(),
            at,
        );
        let mut buf = Buffer::empty(Rect::new(0, 0, 12, 2));
        for (y, id) in ["busy", "idle"].into_iter().enumerate() {
            buf.set_string(0, y as u16, "▰".repeat(12), app.look().role(Role::Text));
            member_bar(&app, &mut buf, Rect::new(0, y as u16, 12, 1), id, false);
        }
        let mut fx = Animator::default();
        fx.meters.clone_from(&app.flow.meters.borrow());
        assert_eq!(fx.meters.len(), 1);
        let old = buf.clone();
        fx.paint(&mut buf, at + Duration::from_millis(200));
        assert_eq!(old.content[12..], buf.content[12..]);
        assert_ne!(old, buf);
        fx.paint(&mut buf, at + AFTERGLOW);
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
            live(&mut app);
            app.glyphs = Glyphs::Unicode;
            for (w, h) in [
                (82, 24),
                (88, 35),
                (104, 40),
                (120, 35),
                (210, 52),
                (240, 48),
            ] {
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
                    .nth(2)
                    .unwrap()
                    .iter()
                    .map(|c| c.symbol())
                    .collect::<String>();
                assert_eq!(headline.contains("AGENTS  /  60s"), w >= 88);
                if w >= 88 {
                    assert!(headline.contains("Providers") && headline.contains("Agents"));
                    let rail = buf
                        .content
                        .chunks(w as usize)
                        .nth(7)
                        .unwrap()
                        .iter()
                        .map(|c| c.symbol())
                        .collect::<String>();
                    assert!(rail.contains("TOK / 5m"));
                }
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
