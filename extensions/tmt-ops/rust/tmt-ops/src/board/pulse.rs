//! Opt-in motion for the workspace. Only the chrome animates continuously.
//! Highlights are driven by differences between two admitted board frames.
use super::{app::App, shell::OpsTab};
use crate::look::Look;
use ratatui::{buffer::Buffer, style::Modifier};
use std::{
    sync::OnceLock,
    time::{Duration, Instant},
};
use tmt_cli_style::{Glyphs, Role};

pub(super) const FRAME: Duration = Duration::from_millis(66);

fn enabled() -> bool {
    static ON: OnceLock<bool> = OnceLock::new();
    *ON.get_or_init(|| std::env::var_os("TMT_OPS_PULSE").is_some_and(|v| v == "1"))
}

pub(super) fn check_every(normal: Duration) -> Duration {
    if enabled() {
        Duration::from_millis(250)
    } else {
        normal
    }
}

pub(super) fn active(app: &App) -> bool {
    enabled()
        && !app.motion_off()
        && !app.framed()
        && (app.shell.tab == OpsTab::Activity || !app.screen_mode())
        && !app.modal_open()
        && !app.help
        && !app.searching
        && app.input.is_none()
        && app.glyphs == Glyphs::Unicode
        && app.workspace_snapshot().is_some()
}

#[derive(Default)]
pub(super) struct Animator {
    base: Option<Buffer>,
    tab: OpsTab,
    look: Look,
    start: Option<Instant>,
    flashes: Vec<(usize, Instant)>,
    burst: Option<Instant>,
}

impl Animator {
    pub(super) fn capture(&mut self, buf: &mut Buffer, app: &App) {
        if !active(app) {
            self.base = None;
            self.flashes.clear();
            return;
        }
        self.record(
            buf,
            app.shell.tab,
            app.look(),
            app.pulse_data,
            Instant::now(),
        );
    }

    fn record(&mut self, buf: &mut Buffer, tab: OpsTab, look: Look, data: bool, now: Instant) {
        self.look = look;
        if let Some(old) = &self.base
            && old.area == buf.area
            && self.tab == tab
        {
            // Navigation and edits must never carry a flash into a different value.
            self.flashes
                .retain(|(i, _)| old.content[*i].symbol() == buf.content[*i].symbol());
            if data {
                let width = usize::from(buf.area.width);
                let mut changes = old
                    .content
                    .iter()
                    .zip(&buf.content)
                    .enumerate()
                    .skip(width * 3)
                    .filter(|(_, (a, b))| {
                        a.symbol() != b.symbol()
                            && b.symbol().chars().any(|c| {
                                c.is_ascii_digit()
                                    || matches!(c, '●' | '◆' | '✓' | '✕' | '◷' | '▲' | '▁'..='█')
                            })
                    })
                    .map(|(i, _)| (i, now))
                    .take(97)
                    .collect::<Vec<_>>();
                if !changes.is_empty() {
                    self.burst = Some(now);
                    // On a full reflow just send a wave along the rail.
                    if changes.len() <= 96 {
                        self.flashes.append(&mut changes);
                    }
                }
            }
        } else {
            self.tab = tab;
            self.flashes.clear();
            self.burst = Some(now);
        }
        self.base = Some(buf.clone());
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
        let tick = now
            .duration_since(*self.start.get_or_insert(now))
            .as_millis() as usize
            / FRAME.as_millis() as usize;
        let area = buf.area;
        let width = usize::from(area.width);
        if width == 0 || area.height < 4 {
            return;
        }
        let accent = self.look.role(Role::Accent);
        let bright = self.look.role(Role::Text);
        let burst = self
            .burst
            .map(|t| now.duration_since(t).as_millis() as usize);
        let activity = self.tab == OpsTab::Activity;
        let trail = [
            bright,
            self.look.role(Role::Working),
            accent,
            self.look.role(Role::Link),
            self.look.role(Role::Review),
            self.look.role(Role::Muted),
        ];
        let wave = if activity { 3 } else { 2 };
        for (i, cell) in buf.content.iter_mut().enumerate() {
            let (x, y) = (i % width, i / width);
            let phase = (tick * wave + width - x) % width;
            if y == 0 && cell.symbol() == "▚" && x < 4 {
                cell.set_char(['▚', '▞', '▘', '▝', '▗', '▖'][(tick / 2) % 6])
                    .set_style(trail[(tick / 2) % 6]);
                continue;
            }
            match cell.symbol() {
                "─" | "━" | "┬" if y >= 2 => {
                    let crest =
                        burst.is_some_and(|ms| ms < 820 && (ms * width / 700).abs_diff(x) < 4);
                    if crest || phase < 2 {
                        cell.set_style(bright.add_modifier(Modifier::BOLD));
                    } else if phase < 10 {
                        cell.set_style(trail[phase / 2]);
                    }
                }
                "│" | "┼" | "├" | "┤" if (tick + 48 - y % 48) % 48 < 4 => {
                    cell.set_style(accent);
                }
                "●" if (tick + y * 3) % 18 < 7 => {
                    cell.modifier.insert(Modifier::BOLD);
                }
                _ if activity
                    && phase < 5
                    && matches!(
                        cell.symbol().chars().next(),
                        Some('▁'..='█' | '◷' | '▲' | '░' | '▒' | '▓')
                    ) =>
                {
                    cell.modifier.insert(Modifier::BOLD | Modifier::UNDERLINED);
                }
                _ => {}
            }
        }
        // A decorative waveform, never plotted on a data axis. Use only the
        // existing gap, leaving scope chips, controls and divider joins intact.
        if area.height >= 24 && width >= 40 {
            let rail = &mut buf.content[2 * width..3 * width];
            // Two moving packets on the track. Never occupy a junction,
            // even with a user-resized column.
            for (x, c) in rail.iter_mut().enumerate() {
                if !matches!(c.symbol(), "─" | " ") {
                    continue;
                }
                let offset = (tick * wave + width - x) % (width / 2);
                let surge = burst.is_some_and(|ms| ms < 780 && (ms * width / 710).abs_diff(x) < 3);
                let (glyph, ink) = if surge {
                    ('━', bright)
                } else if offset < 12 {
                    (
                        ['▰', '━', '━', '─', '╌', '·'][offset / 2],
                        trail[offset / 2],
                    )
                } else {
                    ('─', self.look.role(Role::Dim))
                };
                c.set_char(glyph).set_style(ink);
            }
            let span = 24;
            if let Some(start) = rail
                .windows(span)
                .rposition(|cells| cells.iter().all(|c| c.symbol() != "┬"))
            {
                let cells = &mut rail[start..start + span];
                let label = if activity { " SPECTRUM " } else { " PULSE " };
                for (cell, ch) in cells.iter_mut().zip(label.chars()) {
                    cell.set_char(ch)
                        .set_style(accent.add_modifier(Modifier::BOLD));
                }
                let steps = ['▁', '▂', '▃', '▄', '▅', '▆', '▇', '█'];
                for (j, cell) in cells[label.len()..span - 1].iter_mut().enumerate() {
                    let p = (j as f32 * 0.76) - (tick as f32 * 0.39);
                    let h =
                        (3.5 + 2.2 * p.sin() + 1.3 * (p * 1.8 + tick as f32 * 0.26).cos()) as usize;
                    let hot = burst.is_some_and(|ms| ms < 640 && (ms / 40).abs_diff(j) < 2);
                    cell.set_char(steps[if hot { 7 } else { h.min(7) }])
                        .set_style(if hot {
                            bright
                        } else {
                            trail[(7 - h.min(7)) * 5 / 7]
                        });
                }
                cells[span - 1].set_char(' ');
            }
        }
        self.flashes.retain(|(i, at)| {
            let age = now.duration_since(*at).as_millis();
            if age < 210 {
                buf.content[*i]
                    .modifier
                    .insert(Modifier::REVERSED | Modifier::BOLD);
            } else if age < 780 {
                buf.content[*i]
                    .modifier
                    .insert(Modifier::BOLD | Modifier::UNDERLINED);
            }
            age < 780
        });
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use ratatui::{Terminal, backend::TestBackend, layout::Rect};

    #[test]
    fn pulse_replays_both_tabs_without_moving_content() {
        let mut fx = Animator::default();
        let now = Instant::now();
        for tab in [OpsTab::Agents, OpsTab::Activity] {
            let mut app = if tab == OpsTab::Activity {
                crate::board::orchestration::tests::captures::case(
                    "orchestration-roster",
                    Look::default(),
                )
            } else {
                crate::board::app::workspace::tests::board()
            };
            app.shell.tab = tab;
            for (w, h) in [(40, 15), (80, 24), (120, 36), (182, 36)] {
                let mut terminal = Terminal::new(TestBackend::new(w, h)).unwrap();
                terminal
                    .draw(|frame| {
                        crate::board::view::prepare(&mut app, frame.area());
                        crate::board::view::render(frame, &app)
                    })
                    .unwrap();
                let mut frame = terminal.backend().buffer().clone();
                let original = frame.clone();
                fx.record(&mut frame, tab, app.look(), false, now);
                let mut next = original.clone();
                fx.paint(&mut next, now + Duration::from_millis(330));
                if w == 120 {
                    for row in frame.content.chunks(w as usize).take(14) {
                        println!("{}", row.iter().map(|c| c.symbol()).collect::<String>());
                    }
                }
                if h >= 24 {
                    assert_ne!(frame, next);
                    let rail = frame
                        .content
                        .chunks(w as usize)
                        .nth(2)
                        .unwrap()
                        .iter()
                        .map(|c| c.symbol())
                        .collect::<String>();
                    assert!(
                        rail.contains(if tab == OpsTab::Activity {
                            "SPECTRUM"
                        } else {
                            "PULSE"
                        }),
                        "{rail}"
                    );
                }
                for (i, (a, b)) in original.content.iter().zip(&next.content).enumerate() {
                    if (i / w as usize != 2 || h < 24) && !(i < 4 && a.symbol() == "▚") {
                        assert_eq!(a.symbol(), b.symbol());
                    }
                }
            }
        }
    }

    #[test]
    fn pulse_flashes_only_new_values_and_expires_without_staining_the_base() {
        let mut fx = Animator::default();
        let t = Instant::now();
        let mut buf = Buffer::empty(Rect::new(0, 0, 70, 30));
        fx.record(&mut buf, OpsTab::Activity, Look::default(), false, t);
        let mut changed = fx.base.clone().unwrap();
        changed[(4, 9)].set_char('8');
        fx.record(&mut changed, OpsTab::Activity, Look::default(), true, t);
        assert!(changed[(4, 9)].modifier.contains(Modifier::REVERSED));
        let mut later = fx.base.clone().unwrap();
        fx.paint(&mut later, t + Duration::from_secs(1));
        assert_eq!(later[(4, 9)], fx.base.as_ref().unwrap()[(4, 9)]);
        assert!(!fx.replay(&mut Buffer::empty(Rect::new(0, 0, 69, 30))));
    }
}
