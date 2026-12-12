//! One reading per roster identity, including agents with no exchange edges.
use super::compact;
use crate::board::{app::App, notes::single_line, rate::Reading, view::fit};
use ratatui::{buffer::Buffer, layout::Rect, style::Modifier};
use std::{
    collections::BTreeMap,
    time::{Duration, Instant},
};
use tmt_cli_style::Role;

#[derive(Default)]
pub(super) struct Usage {
    sampled: Option<Instant>,
    rows: BTreeMap<String, Reading>,
    peak: u128,
    pub(super) total: u128,
    partial: bool,
    leaders: Vec<String>,
    trends: BTreeMap<String, String>,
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
        let rows = roster
            .members
            .keys()
            .filter_map(|id| {
                let (_, reading) =
                    app.member_usage_observation(id, crate::config::TokenWindow::MINUTE, now)?;
                Some((id.clone(), reading))
            })
            .collect();
        self.update(rows, roster.members.len(), now);
        self.trends.clear();
        let window = crate::config::TokenWindow::MINUTE;
        for id in self.leaders.iter().take(3) {
            if let Some((meter, _)) = app.member_usage_observation(id, window, now) {
                let values = meter
                    .member_trend_window::<12>(id, now, window)
                    .map(|v| v.map(|n| n as u64));
                let peak = crate::board::spark_row::scale(values.into_iter()).unwrap_or(1);
                self.trends.insert(
                    id.clone(),
                    values
                        .into_iter()
                        .map(|v| crate::board::spark_row::glyph(v, peak))
                        .collect(),
                );
            }
        }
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
            (
                "MESSAGES  /  1h",
                messages.map_or_else(|| "-".into(), compact),
            )
        } else if app.shell.tab == crate::board::shell::OpsTab::Activity {
            (
                "PEAK TOK  /  60s",
                if self.rows.is_empty() {
                    "-".into()
                } else {
                    compact(self.peak)
                },
            )
        } else {
            (
                "ONLINE",
                app.workspace_snapshot()
                    .filter(|s| {
                        s.shell_counts.complete && s.roster.complete() && app.error.is_none()
                    })
                    .map_or_else(|| "-".into(), |s| s.shell_counts.online.to_string()),
            )
        };
        let column = (w / 5).min(36);
        for (i, (title, value, role)) in [
            (format!("{mark}TOK  /  60s"), total, Role::Link),
            ("AGENTS  /  60s".into(), active, Role::Text),
            (third.into(), metric, Role::Review),
        ]
        .into_iter()
        .enumerate()
        {
            let at = x + (i * column) as u16;
            buf.set_stringn(at, y, title, column - 1, ink(Role::Muted));
            let style = ink(role).add_modifier(Modifier::BOLD);
            if value.len() * 4 > column {
                buf.set_stringn(at, y + 2, value, column - 1, style);
            } else {
                let scale = if column >= 30 && value.len() * 7 <= column {
                    2
                } else {
                    1
                };
                for (j, c) in value.chars().enumerate() {
                    let bits = glyph(c);
                    for row in 0..3 {
                        for col in 0..3 {
                            let pixel = |k: usize| bits[k] >> (2 - col) & 1;
                            let ch = [' ', '▀', '▄', '█']
                                [(pixel(row * 2) + 2 * pixel(row * 2 + 1)) as usize];
                            if ch != ' ' {
                                for dx in 0..scale {
                                    buf[(
                                        at + (j * (3 * scale + 1) + col * scale + dx) as u16,
                                        y + 1 + row as u16,
                                    )]
                                        .set_char(ch)
                                        .set_style(style);
                                }
                            }
                        }
                    }
                }
            }
        }
        crate::board::pulse::legend(app, buf, x, y + 4);
        if let Some(t) = self
            .leaders
            .iter()
            .filter_map(|id| app.agents_live.last_burn(id))
            .max()
            && t.elapsed() < Duration::from_secs(6)
        {
            app.flow
                .meters
                .borrow_mut()
                .push((Rect::new(x, y + 1, column as u16, 3), t));
        }
        let at = x + (3 * column) as u16;
        let width = w - 3 * column;
        self.ranking(buf, app, Rect::new(at, y, width as u16, 4));
        5
    }

    pub fn ranking(&self, buf: &mut Buffer, app: &App, area: Rect) {
        let Some(snapshot) = app.workspace_snapshot() else {
            return;
        };
        if area.width < 24 || area.height < 3 {
            return;
        }
        let (at, y, width) = (area.x, area.y, usize::from(area.width));
        let look = app.look();
        let ink = |r| look.role(r);
        let name_width = (width / 3).min(24);
        let trend = if width >= 60 && area.height <= 4 {
            14
        } else {
            0
        };
        let bar = width - name_width - 10 - trend;
        buf.set_stringn(
            at,
            y,
            format!(
                "TOP TOK  /  60s    {}/{} reporting",
                self.rows.len(),
                snapshot.roster.members.len()
            ),
            width,
            ink(Role::Muted),
        );
        if trend > 0 {
            buf.set_string(at + (width - 22) as u16, y, "12 × 5s", ink(Role::Link));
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
                ink(Role::Muted),
            );
        }
        for (i, id) in self
            .leaders
            .iter()
            .take(usize::from(area.height - 1))
            .enumerate()
        {
            let Some(m) = snapshot.roster.members.get(id) else {
                continue;
            };
            let row = y + 1 + i as u16;
            let n = self.meter(id, bar).unwrap_or_default();
            let hue = crate::board::pulse::harness(app, id);
            buf.set_stringn(
                at,
                row,
                fit(&single_line(&m.name), name_width),
                name_width,
                ink(hue),
            );
            let left = at + name_width as u16 + 1;
            buf.set_string(left, row, "▰".repeat(n), ink(hue));
            crate::board::pulse::member_bar(app, buf, Rect::new(left, row, n as u16, 1), id, false);
            buf.set_string(left + n as u16, row, "╌".repeat(bar - n), ink(Role::Dim));
            if trend > 0
                && let Some(spark) = self.trends.get(id)
            {
                buf.set_string(left + bar as u16 + 1, row, spark, ink(hue));
            }
            buf.set_stringn(
                left + (bar + trend) as u16,
                row,
                format!("{:>9}", self.label(id)),
                9,
                ink(hue),
            );
        }
    }
}

// Three columns by five dots, packed into three terminal lines with half blocks.
fn glyph(c: char) -> [u8; 6] {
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
    fn solo_usage_stays_visible_when_exchange_is_quiet() {
        let app = crate::board::app::workspace::tests::board();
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
