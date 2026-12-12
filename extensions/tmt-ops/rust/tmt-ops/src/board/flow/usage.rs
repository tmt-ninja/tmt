//! One reading per roster identity, including agents with no exchange edges.
use super::compact;
use crate::board::{app::App, notes::single_line, rate::Reading, view::fit};
use ratatui::{buffer::Buffer, layout::Rect, style::Modifier};
use std::{
    collections::BTreeMap,
    time::{Duration, Instant},
};
use tmt_cli_style::Role;

const DOUBLE: usize = 144;

fn instrument_width(width: usize) -> usize {
    (width / 6).clamp(17, 30)
}

// The rightmost sample is still being collected. Compare only two
// equally long, fully observed intervals behind it.
#[derive(Default)]
struct Trend([Option<u64>; 12]);

impl Trend {
    fn closed(&self) -> (Option<u128>, Option<i128>) {
        let sum = |cells: &[Option<u64>]| {
            cells
                .iter()
                .map(|v| v.map(u128::from))
                .sum::<Option<u128>>()
        };
        let last = sum(&self.0[8..11]);
        let previous = sum(&self.0[5..8]);
        (last, last.zip(previous).map(|(a, b)| a as i128 - b as i128))
    }

    fn spark(&self, width: usize) -> String {
        let cells = &self.0[12 - width..];
        let max = cells
            .iter()
            .flatten()
            .copied()
            .max()
            .unwrap_or_default()
            .max(1);
        // Leave the upper quarter empty so consecutive rows never fuse.
        cells
            .iter()
            .map(|v| match v {
                None => '·',
                Some(0) => '╌',
                Some(n) => [' ', '▁', '▂', '▃', '▄', '▅', '▆']
                    [(u128::from(*n) * 6).div_ceil(u128::from(max)) as usize],
            })
            .collect()
    }
}

// Reserve whole labelled columns from the right. Leave enough room for
// an identity and a readable relative bar at every breakpoint.
struct Columns {
    name: usize,
    driver: usize,
    bar: usize,
    share: usize,
    trend: usize,
    last: usize,
    delta: usize,
}
impl Columns {
    fn new(width: usize, with_trend: bool) -> Self {
        let trend = if !with_trend {
            0
        } else if width >= 46 {
            12
        } else if width >= 36 {
            6
        } else {
            0
        };
        let share = usize::from(width >= 56) * 8;
        let delta = usize::from(with_trend && width >= 67) * 10;
        let last = usize::from(with_trend && width >= 78) * 10;
        let driver = usize::from(width >= 92) * 9;
        let room =
            width - 10 - share - delta - last - driver - if trend > 0 { trend + 2 } else { 0 };
        let name = (room / 2 + 3).clamp(15, 19).min(room - 4);
        Self {
            name,
            driver,
            bar: room - name,
            share,
            trend,
            last,
            delta,
        }
    }
}

#[derive(Default)]
struct ProviderBurn {
    label: Option<String>,
    short: Option<f64>,
    left: Option<f64>,
    forecast: String,
    outlook: Option<Role>,
    reset: String,
    id: String,
    tokens: u128,
    members: usize,
    last_member: usize,
    trend: Trend,
    changed: Option<Instant>,
}

#[derive(Default)]
pub(super) struct Usage {
    sampled: Option<Instant>,
    rows: BTreeMap<String, Reading>,
    peak: u128,
    pub(super) total: u128,
    partial: bool,
    leaders: Vec<String>,
    trends: BTreeMap<String, Trend>,
    groups: Vec<ProviderBurn>,
}

impl Usage {
    pub fn refresh(&mut self, app: &App, now: Instant) {
        if !app.pulse_sample
            && self
                .sampled
                .is_some_and(|at| now.duration_since(at) < Duration::from_secs(5))
        {
            return;
        }
        let Some(snapshot) = app.workspace_snapshot() else {
            return;
        };
        let roster = &snapshot.roster;
        let mut grouped = BTreeMap::<String, ProviderBurn>::new();
        let mut coverage = [false; 12];
        let several = app
            .limits
            .iter()
            .flatten()
            .filter(|s| s.provider.names_account())
            .map(|s| s.provider.id().to_owned())
            .collect();
        self.trends.clear();
        let mut rows = BTreeMap::new();
        for (index, id) in roster.members.keys().enumerate() {
            let Some((meter, reading)) =
                app.member_usage_observation(id, crate::config::TokenWindow::MINUTE, now)
            else {
                continue;
            };
            let mut trend = Trend::default();
            let known = meter.history().minute_parts(
                id,
                meter.milliseconds(now),
                &several,
                |driver, slot, n| {
                    let g = grouped.entry(driver.to_owned()).or_default();
                    if g.last_member != index + 1 {
                        g.last_member = index + 1;
                        g.members += 1;
                    }
                    g.tokens += n;
                    if let Some(i) = slot {
                        for series in [&mut trend, &mut g.trend] {
                            let v = series.0[i].get_or_insert(0);
                            *v = v.saturating_add(n.try_into().unwrap_or(u64::MAX));
                        }
                    }
                },
            );
            for (i, covered) in known.into_iter().enumerate() {
                coverage[i] |= covered;
                if covered {
                    trend.0[i].get_or_insert(0);
                }
            }
            self.trends.insert(id.clone(), trend);
            rows.insert(id.clone(), reading);
        }
        // Quota is a provider account reading, never extrapolated from a
        // token count. Do not add percentages from different accounts.
        use crate::board::{
            digest_dashboard::{provider_clock, provider_rows},
            limits::Outcome,
        };
        let zone = app.local_zone.clone().unwrap_or(jiff::tz::TimeZone::UTC);
        let ms = crate::status::now_ms();
        for entry in app.limits.iter().flatten() {
            use crate::board::limits::QuotaWindow;
            let g = grouped.entry(entry.provider.board_name()).or_default();
            g.label = Some(entry.provider.label());
            g.short = entry.window(QuotaWindow::Short, ms).map(|v| v.left);
            g.left = entry.window(QuotaWindow::Weekly, ms).map(|v| v.left);
        }
        for row in provider_rows(app, ms) {
            let g = grouped.entry(row.provider.board_name()).or_default();
            let Some(weekly) = row.weekly else { continue };
            if g.left.is_none() {
                continue;
            }
            g.reset = provider_clock(weekly.resets_at_ms, &zone);
            let (label, role) = match weekly.worst() {
                Outcome::RunsOut(at) => {
                    (format!("Out {}", provider_clock(at, &zone)), Role::Blocked)
                }
                Outcome::Lasts(_) => ("Past reset".into(), Role::Working),
                Outcome::Unknown => ("—".into(), Role::Muted),
            };
            g.forecast = label;
            g.outlook = Some(role);
        }
        crate::board::pulse::update_palette(
            app,
            grouped
                .keys()
                .map(|key| key.split('.').next().unwrap_or_default()),
        );
        let previous = std::mem::take(&mut self.groups);
        self.groups = grouped
            .into_iter()
            .map(|(id, mut g)| {
                for (i, covered) in coverage.into_iter().enumerate() {
                    if covered {
                        g.trend.0[i].get_or_insert(0);
                    }
                }
                let old = previous.iter().find(|v| v.id == id);
                g.changed = if self.sampled.is_some() && g.tokens > old.map_or(0, |v| v.tokens) {
                    Some(now)
                } else {
                    old.and_then(|v| v.changed)
                };
                g.id = id;
                g
            })
            .collect();
        self.groups.sort_by_key(|g| std::cmp::Reverse(g.tokens));
        self.update(rows, roster.members.len(), now);
    }

    fn update(&mut self, rows: BTreeMap<String, Reading>, expected: usize, now: Instant) {
        self.sampled = Some(now);
        self.rows = rows;
        self.partial = self.rows.len() < expected || self.rows.values().any(|r| r.partial);
        self.total = self.rows.values().map(|r| r.tokens).sum();
        self.leaders = self
            .rows
            .iter()
            .filter(|(_, r)| r.tokens > 0)
            .map(|(id, _)| id.clone())
            .collect();
        self.leaders
            .sort_by_key(|id| std::cmp::Reverse(self.rows[id].tokens));
        self.peak = self.leaders.first().map_or(0, |id| self.rows[id].tokens);
    }

    pub fn label(&self, id: &str) -> String {
        self.rows.get(id).map_or_else(
            || "·".into(),
            |r| format!("{}{}", if r.partial { "~" } else { "" }, compact(r.tokens)),
        )
    }

    pub fn meter(&self, id: &str, width: usize) -> Option<usize> {
        let n = self.rows.get(id)?.tokens;
        Some((n.saturating_mul(width as u128)).div_ceil(self.peak.max(1)) as usize)
    }

    pub fn paint(&self, buf: &mut Buffer, app: &App, area: Rect, messages: Option<u128>) -> u16 {
        let w = usize::from(area.width);
        let look = app.look();
        let ink = |r| look.role(r);
        let x = area.x;
        let y = area.y;
        let total = if self.rows.is_empty() {
            "-".into()
        } else {
            compact(self.total)
        };
        let active = if self.rows.is_empty() {
            "-".into()
        } else {
            self.leaders.len().to_string()
        };
        let mark = if self.partial { "~" } else { "" };
        if w < 88 || area.height < 5 || (app.flow.open && area.height < 22) {
            if area.height < 6 {
                return 0;
            }
            buf.set_stringn(
                x,
                y,
                format!(" {mark}{total} TOK / 60s   {active} consuming"),
                w,
                ink(Role::Working),
            );
            return 1;
        }
        let (third, metric) = if app.flow.open {
            ("MESSAGES  /  1h", messages)
        } else if app.shell.tab == crate::board::shell::OpsTab::Activity {
            (
                "PEAK TOK  /  60s",
                (!self.rows.is_empty()).then_some(self.peak),
            )
        } else {
            (
                "ONLINE",
                app.workspace_snapshot()
                    .filter(|s| {
                        s.shell_counts.complete && s.roster.complete() && app.error.is_none()
                    })
                    .map(|s| s.shell_counts.online as u128),
            )
        };
        let column = instrument_width(w);
        // Reclaim spare space in the agent counter for a five-glyph total.
        let total_width = (2 * column - 15).min(20).max(column);
        for (i, (title, value, role)) in [
            (
                format!("{mark}TOK  /  60s"),
                (!self.rows.is_empty()).then_some(self.total),
                Role::Link,
            ),
            (
                "AGENTS  /  60s".into(),
                (!self.rows.is_empty()).then_some(self.leaders.len() as u128),
                Role::Text,
            ),
            (third.into(), metric, Role::Review),
        ]
        .into_iter()
        .enumerate()
        {
            let at = x + [0, total_width, 2 * column][i] as u16;
            let column = [total_width, 2 * column - total_width, column][i];
            buf.set_stringn(at, y, title, column, ink(Role::Muted));
            let number = super::counter::Number {
                area: Rect::new(at, y + 1, column as u16, 3),
                value,
                style: ink(role).add_modifier(Modifier::BOLD),
                compact: i == 0
                    || (i == 2
                        && (app.flow.open
                            || app.shell.tab == crate::board::shell::OpsTab::Activity)),
            };
            number.draw(buf, value);
            app.flow.counters.borrow_mut().push(number);
        }
        crate::board::pulse::legend(app, buf, x, y + 4);
        let at = x + (3 * column) as u16;
        let width = w - 3 * column;
        self.table(buf, app, Rect::new(at, y, width as u16, 4), true);
        5
    }

    pub fn ranking(&self, buf: &mut Buffer, app: &App, area: Rect) {
        self.table(buf, app, area, false);
    }
    fn table(&self, buf: &mut Buffer, app: &App, area: Rect, dashboard: bool) {
        if area.width < 24 || area.height < 3 {
            return;
        }
        let grouped = dashboard && !app.flow.burn.agents;
        let len = if grouped {
            self.groups.len()
        } else {
            self.leaders.len()
        };
        let double = area.height == 4 && usize::from(area.width) >= DOUBLE && len > 3;
        let controls = Rect { height: 5, ..area };
        let first = if dashboard {
            app.flow
                .burn
                .start(controls, len, if double { 6 } else { 3 })
        } else {
            0
        };
        if double {
            let width = (area.width - 3) / 2;
            self.panel(buf, app, Rect { width, ..area }, first, grouped, dashboard);
            for y in area.y..area.bottom() {
                buf.set_string(area.x + width + 1, y, "│", app.look().role(Role::Dim));
            }
            self.panel(
                buf,
                app,
                Rect::new(area.x + width + 3, area.y, area.width - width - 3, 4),
                first + 3,
                grouped,
                false,
            );
        } else {
            self.panel(buf, app, area, first, grouped, dashboard);
        }
        if dashboard {
            app.flow.burn.paint(
                buf,
                app,
                controls,
                &format!(
                    "{}/{}",
                    self.rows.len(),
                    app.workspace_snapshot()
                        .map_or(0, |s| s.roster.members.len())
                ),
            );
        }
    }

    fn providers(&self, buf: &mut Buffer, app: &App, area: Rect, first: usize, tabs: bool) {
        use crate::board::pulse;
        let ink = |role| app.look().role(role);
        let dim = ink(Role::Muted);
        let w = area.width;
        let x = area.x;
        let y = area.y;
        // Even the narrow view gives priority to the estimate and balance.
        let reset = if w >= 105 { 11 } else { 0 };
        let trend = if w >= 74 { 14 } else { 0 };
        let share = if w >= 87 { 9 } else { 0 };
        let short = if w >= 48 { 6 } else { 0 };
        let forecast = area.right() - 13 - reset;
        let balance = forecast - 7;
        let gauge = if w >= 60 { (w / 8).min(16) } else { 0 };
        let quota = balance - gauge;
        let spark = quota - short - trend;
        let tok = spark - share - 9;
        let name_width = if w >= 48 { 13 } else { 8 };
        let bar = tok - x - name_width;
        if !tabs {
            buf.set_string(x, y, "NEXT / 60s", dim);
        }
        if tok + 9 >= x + 23 {
            buf.set_string(tok + 6, y, "TOK", dim);
        }
        if share > 0 {
            buf.set_string(tok + 9, y, "   TEAM %", dim);
        }
        if trend > 0 {
            buf.set_string(spark, y, "  12×5s", dim);
        }
        if short > 0 {
            buf.set_string(quota - short, y, "  5h", dim);
        }
        if gauge >= 7 {
            buf.set_string(quota + 1, y, "LEFT", dim);
        }
        buf.set_string(balance + 2, y, "7d", dim);
        buf.set_string(forecast, y, "FORECAST", dim);
        if reset > 0 {
            buf.set_string(forecast + 13, y, "  RESET", dim);
        }
        for (i, g) in self.groups.iter().skip(first).take(3).enumerate() {
            let row = y + 1 + i as u16;
            let driver = g.id.split('.').next().unwrap_or_default();
            let hue = ink(app.flow.palette.borrow().color(driver));
            let name = g
                .label
                .clone()
                .unwrap_or_else(|| pulse::provider_label(driver));
            let title = if name_width >= 13 && g.members > 0 {
                format!("{} ×{}", name, g.members)
            } else {
                name.into()
            };
            buf.set_string(x, row, fit(&title, name_width as usize - 1), hue);
            let ratio = |n: u128| {
                n.saturating_mul(bar as u128)
                    .div_ceil(self.groups[0].tokens.max(1)) as u16
            };
            let n = ratio(g.tokens);
            let start = x + name_width;
            buf.set_string(start, row, "▰".repeat(n as usize), hue);
            buf.set_string(
                start + n,
                row,
                "╌".repeat((bar - n) as usize),
                ink(Role::Dim),
            );
            if n > 0
                && let Some(t) = g.changed
                && t.elapsed() < Duration::from_secs(6)
            {
                app.flow
                    .meters
                    .borrow_mut()
                    .push((Rect::new(start, row, n, 1), t));
            }
            let amount = if self.rows.is_empty() || g.tokens == 0 && self.partial {
                "—".to_owned()
            } else {
                format!(
                    "{}{}",
                    if self.partial { "~" } else { "" },
                    compact(g.tokens)
                )
            };
            buf.set_stringn(tok, row, format!("{amount:>9}"), 9, hue);
            if share > 0 && self.total > 0 {
                buf.set_string(
                    tok + 9,
                    row,
                    format!("{:>8.1}%", 100. * g.tokens as f64 / self.total as f64),
                    hue,
                );
            }
            if trend > 0 {
                buf.set_string(spark + 1, row, g.trend.spark(12), hue);
            }
            let role = ink(g.outlook.unwrap_or(Role::Muted));
            if short > 0 {
                let label = g
                    .short
                    .map_or_else(|| "   —".into(), |v| format!("{v:>4.0}%"));
                buf.set_string(quota - short, row, label, ink(Role::Text));
            }
            if let Some(left) = g.left {
                let used = (left.clamp(0., 100.) * f64::from(gauge) / 100.).round() as u16;
                buf.set_string(quota, row, "▰".repeat(used as usize), role);
                buf.set_string(
                    quota + used,
                    row,
                    "▱".repeat((gauge - used) as usize),
                    ink(Role::Dim),
                );
                buf.set_string(balance, row, format!("{left:>4.0}%"), role);
            } else {
                buf.set_string(balance, row, "   —", dim);
            }
            buf.set_stringn(
                forecast,
                row,
                if g.forecast.is_empty() {
                    "—"
                } else {
                    &g.forecast
                },
                12,
                role,
            );
            if reset > 0 {
                buf.set_stringn(forecast + 15, row, &g.reset, 9, dim);
            }
        }
    }

    fn panel(
        &self,
        buf: &mut Buffer,
        app: &App,
        area: Rect,
        first: usize,
        grouped: bool,
        tabs: bool,
    ) {
        let Some(snapshot) = app.workspace_snapshot() else {
            return;
        };
        if grouped && !self.groups.is_empty() {
            self.providers(buf, app, area, first, tabs);
            return;
        }
        let (at, y, width) = (area.x, area.y, usize::from(area.width));
        let look = app.look();
        let ink = |r| look.role(r);
        let dim = ink(Role::Muted);
        let cols = Columns::new(width, area.height <= 4);
        let driver = at + cols.name as u16;
        let left = driver + cols.driver as u16;
        let tokens = left + cols.bar as u16;
        let share = tokens + 10;
        let trend = share + cols.share as u16;
        let last = trend
            + if cols.trend > 0 {
                cols.trend as u16 + 2
            } else {
                0
            };
        let delta = last + cols.last as u16;
        if tabs {
            if cols.driver > 0 {
                buf.set_string(at + 20, y, "APP", dim);
            }
            if tokens - at >= 30 {
                buf.set_string(left.max(at + 24), y, "vs #1", dim);
            }
        } else {
            let reporting = format!("{}/{}", self.rows.len(), snapshot.roster.members.len());
            let bar_label = if first > 0 {
                "vs #1".into()
            } else if reporting.len() + 18 <= cols.bar {
                format!("vs #1   {reporting} reporting")
            } else if reporting.len() + 7 <= cols.bar {
                format!("vs #1  {reporting}")
            } else {
                reporting
            };
            buf.set_stringn(
                at,
                y,
                if first == 0 {
                    "BURN / 60s"
                } else {
                    "NEXT / 60s"
                },
                cols.name,
                dim,
            );
            if cols.driver > 0 {
                buf.set_string(driver, y, "HARNESS", dim);
            }
            buf.set_stringn(left, y, bar_label, cols.bar, dim);
        }
        buf.set_string(tokens, y, "       TOK", dim);
        if cols.share > 0 {
            buf.set_string(share, y, "  TEAM %", dim);
        }
        if cols.trend > 0 {
            buf.set_string(trend + 2, y, format!("{}×5s", cols.trend), dim);
        }
        if cols.last > 0 {
            buf.set_string(last, y, "  LAST 15s", dim);
        }
        if cols.delta > 0 {
            buf.set_string(delta, y, "      Δ15s", dim);
        }
        if self.leaders.is_empty() {
            buf.set_stringn(
                at,
                y + 2,
                if self.rows.is_empty() {
                    "Waiting for token data"
                } else {
                    "No observed consumption"
                },
                width,
                dim,
            );
        }
        for (i, id) in self
            .leaders
            .iter()
            .skip(first)
            .take(usize::from(area.height - 1))
            .enumerate()
        {
            let Some(m) = snapshot.roster.members.get(id) else {
                continue;
            };
            let row = y + 1 + i as u16;
            let name = single_line(&m.name);
            let hue = crate::board::pulse::harness(app, id);
            let tok = self.rows[id].tokens;
            let n = self.meter(id, cols.bar).unwrap_or_default();
            let label = self.label(id);
            let driver_label = crate::board::pulse::harness_label(app, id);
            let series = self.trends.get(id);
            let rank = format!("{} ", first + i + 1);
            buf.set_string(at, row, &rank, dim);
            buf.set_string(
                at + rank.len() as u16,
                row,
                fit(&name, cols.name.saturating_sub(rank.len() + 1)),
                ink(hue),
            );
            if cols.driver > 0 {
                buf.set_string(driver, row, fit(&driver_label, cols.driver - 1), ink(hue));
            }
            buf.set_string(left, row, "▰".repeat(n), ink(hue));
            let rect = Rect::new(left, row, n as u16, 1);
            crate::board::pulse::member_bar(app, buf, rect, id, false);
            buf.set_string(
                left + n as u16,
                row,
                "╌".repeat(cols.bar - n),
                ink(Role::Dim),
            );
            let right = |buf: &mut Buffer, x: u16, width: usize, value: String, role: Role| {
                let label = if value.chars().count() >= width {
                    "—".into()
                } else {
                    value
                };
                buf.set_string(x, row, format!("{label:>width$}"), ink(role));
            };
            right(buf, tokens, 10, label, hue);
            if cols.share > 0 {
                let fraction = tok as f64 / self.total as f64;
                let prefix = if self.partial { "~" } else { "" };
                let share_label = if fraction < 0.001 {
                    format!("{prefix}<0.1%")
                } else {
                    format!("{prefix}{:.1}%", 100.0 * fraction)
                };
                right(buf, share, cols.share, share_label, Role::Text);
            }
            if cols.trend == 0 {
                continue;
            }
            let unknown = Trend::default();
            let series = series.unwrap_or(&unknown);
            buf.set_string(trend + 2, row, series.spark(cols.trend), ink(hue));
            let (recent, change) = series.closed();
            if cols.last > 0 {
                right(
                    buf,
                    last,
                    cols.last,
                    recent.map_or_else(|| "·".into(), compact),
                    Role::Text,
                );
            }
            if cols.delta > 0 {
                let (text, role) = match change {
                    None => ("·".into(), Role::Dim),
                    Some(0) => ("0".into(), Role::Muted),
                    Some(n) if n > 0 => (format!("+{}", compact(n as u128)), hue),
                    Some(n) => (format!("−{}", compact(n.unsigned_abs())), Role::Muted),
                };
                right(buf, delta, cols.delta, text, role);
            }
        }
    }
}

// Three columns by five dots, packed into three terminal lines with half blocks.
pub(super) fn glyph(c: char) -> [u8; 6] {
    match c {
        '0' => [7, 5, 5, 5, 7, 0],
        '1' => [2, 6, 2, 2, 7, 0],
        '2' => [7, 1, 7, 4, 7, 0],
        '3' => [7, 1, 7, 1, 7, 0],
        '4' => [5, 5, 7, 1, 1, 0],
        '5' => [7, 4, 7, 1, 7, 0],
        '6' => [7, 4, 7, 5, 7, 0],
        '7' => [7, 1, 2, 2, 2, 0],
        '8' => [7, 5, 7, 5, 7, 0],
        '9' => [7, 5, 7, 1, 7, 0],
        '.' => [0, 0, 0, 0, 2, 0],
        'k' => [4, 5, 6, 5, 5, 0],
        'M' => [5, 7, 7, 5, 5, 0],
        'G' => [7, 4, 5, 5, 7, 0],
        _ => [0, 0, 7, 0, 0, 0],
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn changes_ignore_the_open_cell_and_do_not_count_gaps_as_zero() {
        let mut trend = Trend([Some(1); 12]);
        trend.0[11] = Some(9999);
        trend.0[10] = Some(6);
        assert_eq!(trend.closed(), (Some(8), Some(5)));
        trend.0[5] = None;
        assert_eq!(trend.closed(), (Some(8), None));
        trend.0[9] = None;
        trend.0[8] = Some(0);
        assert_eq!(trend.closed(), (None, None));
        assert!(trend.spark(6).ends_with("╌·▁▆"));
    }

    #[test]
    fn burn_table_resizes_without_crossing_its_bounds() {
        let app = crate::board::orchestration::tests::captures::case(
            "orchestration-roster",
            crate::look::Look::default(),
        );
        let ids = app
            .workspace_snapshot()
            .unwrap()
            .roster
            .members
            .keys()
            .cloned()
            .collect::<Vec<_>>();
        assert!(ids.len() >= 6);
        let mut usage = Usage::default();
        let rows = ids
            .iter()
            .take(6)
            .enumerate()
            .map(|(i, id)| {
                (
                    id.clone(),
                    Reading {
                        tokens: [2_100_000, 952900, 452200, 120000, 23000, 1000][i],
                        span: 60000,
                        partial: false,
                    },
                )
            })
            .collect();
        usage.update(rows, 6, Instant::now());
        for (i, id) in ids.iter().take(6).enumerate() {
            let mut values = [1, 4, 7, 2, 1, 1, 3, 5, 11, 9, 8, 2];
            values.rotate_left(i);
            usage
                .trends
                .insert(id.clone(), Trend(values.map(|v| Some(v * 1000))));
        }
        for width in 24..=240 {
            let mut buf = Buffer::empty(Rect::new(0, 0, width + 2, 4));
            usage.ranking(&mut buf, &app, Rect::new(1, 0, width, 4));
            for y in 0..4 {
                assert_eq!(buf[(0, y)].symbol(), " ");
                assert_eq!(buf[(width + 1, y)].symbol(), " ");
            }
            let screen = buf
                .content
                .chunks(usize::from(width + 2))
                .map(|line| line.iter().map(|c| c.symbol()).collect::<String>())
                .collect::<Vec<_>>()
                .join("\n");
            assert!(
                screen.contains("2.1M") && screen.contains("952.9k") && screen.contains("452.2k"),
                "{screen}"
            );
            assert!(screen.contains("BURN / 60s"));
            assert_eq!(screen.contains("NEXT / 60s"), width >= 144);
            assert_eq!(screen.contains("TEAM %"), width >= 56);
            assert_eq!(screen.contains("Δ15s"), width >= 67);
            if width >= 144 {
                assert!(
                    screen.contains("1.0k") && screen.contains("23.0k") && screen.contains("<0.1%")
                );
            }
            if matches!(width, 37 | 49 | 60 | 72 | 102 | 120 | 150) {
                println!("\n{width} cols\n{screen}");
            }
        }
    }

    #[test]
    fn providers_preserve_limits_and_projections_with_or_without_minute_traffic() {
        use crate::board::limits::{self, Provider, Rates, Standing, Window};
        use ratatui::crossterm::event::{MouseButton, MouseEvent, MouseEventKind};
        let mut app = crate::board::app::workspace::tests::board();
        let now = crate::status::now_ms();
        app.limits = Some(
            ["claude", "codex", "gemini", "pi"]
                .into_iter()
                .map(|id| Standing {
                    provider: Provider::named(id),
                    current: None,
                    latest: Some(limits::Reading {
                        observed_at_ms: now,
                        weekly: Window {
                            left: 54.,
                            resets_at_ms: now + 6 * 86_400_000,
                        },
                        short: Some(Window {
                            left: 73.,
                            resets_at_ms: now + 3_600_000,
                        }),
                    }),
                    burn: None,
                    trend: None,
                    rates: Rates::measured(
                        Some(if id == "claude" { 3. } else { 0.1 }),
                        None,
                        None,
                        None,
                    ),
                })
                .collect(),
        );
        let mut usage = Usage::default();
        usage.refresh(&app, Instant::now());
        for width in 88..=245 {
            let mut buf = Buffer::empty(Rect::new(0, 0, width + 2, 5));
            usage.paint(&mut buf, &app, Rect::new(1, 0, width, 5), None);
            for y in 0..5 {
                assert_eq!(buf[(width + 1, y)].symbol(), " ");
            }
            let frame = buf
                .content
                .chunks(width as usize + 2)
                .map(|row| row.iter().map(|c| c.symbol()).collect::<String>())
                .collect::<Vec<_>>()
                .join("\n");
            assert!(
                frame.contains("54%")
                    && frame.contains("Out ")
                    && frame.contains("Past reset")
                    && frame.contains("Claude"),
                "{frame}"
            );
            if width >= 110 {
                assert!(frame.contains("73%"), "{frame}");
            }
            if [88, 120, 160, 245].contains(&width) {
                println!("\nProvider width {width}\n{frame}");
            }
        }
        let area = Rect::new(56, 1, 60, 4);
        let draw = |app: &App| {
            let mut buf = Buffer::empty(Rect::new(0, 0, 116, 6));
            usage.table(&mut buf, app, area, true);
            buf.content.iter().map(|c| c.symbol()).collect::<String>()
        };
        let mouse = |column, kind| MouseEvent {
            column,
            row: 1,
            kind,
            modifiers: ratatui::crossterm::event::KeyModifiers::NONE,
        };
        let first = draw(&app);
        assert!(first.contains("Claude") && first.contains("Codex") && !first.contains("Pi "));
        assert!(app.flow.burn.mouse(mouse(58, MouseEventKind::ScrollDown)));
        assert!(draw(&app).contains("Pi") && !draw(&app).contains("Claude"));
        assert!(
            app.flow
                .burn
                .mouse(mouse(69, MouseEventKind::Down(MouseButton::Left)))
        );
        assert!(app.flow.burn.agents);
        assert!(!draw(&app).contains("FORECAST"));
    }

    #[test]
    fn solo_usage_stays_visible_when_exchange_is_quiet() {
        let mut app = crate::board::app::workspace::tests::board();
        app.flow.burn.agents = true;
        let id = app
            .workspace_snapshot()
            .unwrap()
            .roster
            .members
            .keys()
            .next()
            .unwrap()
            .clone();
        let mut usage = Usage::default();
        usage.update(
            [(
                id,
                Reading {
                    tokens: 24850,
                    partial: false,
                    span: 60000,
                },
            )]
            .into(),
            1,
            Instant::now(),
        );
        for w in [88, 120, 210] {
            let area = Rect::new(0, 0, w, 26);
            let mut buf = Buffer::empty(area);
            assert_eq!(usage.paint(&mut buf, &app, area, Some(0)), 5);
            let rows = buf
                .content
                .chunks(w as usize)
                .take(4)
                .map(|r| r.iter().map(|c| c.symbol()).collect::<String>())
                .collect::<Vec<_>>()
                .join("\n");
            assert!(rows.contains("worker") && rows.contains("24.8k") && rows.contains("█"));
            if w == 120 {
                println!("{rows}");
            }
        }
    }
    #[test]
    fn work_without_messages_is_counted_and_missing_is_not_zero() {
        let mut usage = Usage::default();
        let reading = |tokens| Reading {
            tokens,
            partial: false,
            span: 60_000,
        };
        usage.update(
            [
                ("solo".into(), reading(300)),
                ("pair".into(), reading(100)),
                ("idle".into(), reading(0)),
            ]
            .into(),
            4,
            Instant::now(),
        );
        assert_eq!(usage.leaders, ["solo", "pair"]);
        assert_eq!(usage.total, 400);
        assert!(usage.partial);
        assert_eq!(usage.meter("pair", 12), Some(4));
        assert_eq!(usage.meter("idle", 12), Some(0));
        assert_eq!(usage.meter("absent", 12), None);
    }
}
