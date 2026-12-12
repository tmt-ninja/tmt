//! Interpolate values, never individual half-block pixels.
use super::{compact, usage::glyph};
use ratatui::{buffer::Buffer, layout::Rect, style::Style};
use std::time::{Duration, Instant};

#[derive(Clone, Copy)]
pub(in crate::board) struct Number {
    pub area: Rect,
    pub value: Option<u128>,
    pub style: Style,
    pub compact: bool,
}

impl Number {
    pub fn draw(self, buf: &mut Buffer, value: Option<u128>) {
        let area = self.area;
        for y in area.y..area.bottom() {
            for x in area.x..area.right() {
                buf[(x, y)].set_char(' ').set_style(self.style);
            }
        }
        let mut text = value.map_or_else(
            || "-".into(),
            |v| {
                if self.compact {
                    compact(v)
                } else {
                    v.to_string()
                }
            },
        );
        // Reserve a single dot column. Drop only the fractional part when narrow.
        let width = |text: &str, scale: usize| {
            text.chars()
                .map(|c| if c == '.' { 2 } else { 3 * scale + 1 })
                .sum::<usize>()
        };
        let room = usize::from(area.width);
        if width(&text, 1) > room
            && let Some(point) = text.find('.')
        {
            text.replace_range(point..point + 2, "");
        }
        if width(&text, 1) > room {
            buf.set_stringn(area.x, area.y + 1, text, room - 1, self.style);
            return;
        }
        let scale = if room >= 30 && width(&text, 2) <= room {
            2
        } else {
            1
        };
        let mut x = area.x;
        for c in text.chars() {
            if c == '.' {
                buf[(x, area.y + 2)].set_char('▀');
                x += 2;
                continue;
            }
            let bits = glyph(c);
            for row in 0..3 {
                for col in 0..3 {
                    let pixel = |k: usize| bits[k] >> (2 - col) & 1;
                    let ch =
                        [' ', '▀', '▄', '█'][(pixel(row * 2) + 2 * pixel(row * 2 + 1)) as usize];
                    for dx in 0..scale {
                        buf[(x + (col * scale + dx) as u16, area.y + row as u16)].set_char(ch);
                    }
                }
            }
            x += (3 * scale + 1) as u16;
        }
    }
}

pub(in crate::board) struct Counter {
    pub number: Number,
    from: Option<u128>,
    start: Instant,
    span: Duration,
}

impl Counter {
    pub fn sample(old: Option<&Self>, number: Number, now: Instant) -> Self {
        let old = old.filter(|o| o.number.area == number.area);
        if let Some(o) = old
            && o.number.value == number.value
        {
            return Self { number, ..*o };
        }
        let from = old.and_then(|o| o.value(now));
        let delta = from.zip(number.value).map_or(0, |(a, b)| a.abs_diff(b));
        // A bounded logarithmic duration keeps large token changes quick.
        // The cubic ease leaves more time to read the arriving value.
        let ms = if delta == 0 {
            0
        } else {
            180 + 18 * u64::from(delta.ilog2().min(20))
        };
        Self {
            number,
            from,
            start: now,
            span: Duration::from_millis(ms),
        }
    }
    fn value(&self, now: Instant) -> Option<u128> {
        let end = self.number.value?;
        let elapsed = now.duration_since(self.start);
        if elapsed >= self.span {
            return Some(end);
        }
        let start = self.from?;
        let t = 1. - elapsed.as_secs_f64() / self.span.as_secs_f64();
        let remaining =
            ((start.abs_diff(end) as f64 * t * t * t).round() as u128).min(start.abs_diff(end));
        Some(if end >= start {
            end - remaining
        } else {
            end + remaining
        })
    }
    pub fn paint(&mut self, buf: &mut Buffer, now: Instant) {
        if self.span.is_zero() {
            return;
        }
        if now.duration_since(self.start) >= self.span {
            self.span = Duration::ZERO;
            return;
        }
        self.number.draw(buf, self.value(now));
    }
    pub fn running(&self) -> bool {
        !self.span.is_zero()
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn whole_frames_reverse_from_the_displayed_value_and_settle_exactly() {
        let now = Instant::now();
        let number = |value| Number {
            area: Rect::new(1, 1, 20, 3),
            value,
            style: Style::default(),
            compact: true,
        };
        let a = Counter::sample(None, number(Some(999)), now);
        let mut b = Counter::sample(Some(&a), number(Some(1_234_000)), now);
        let at = now + Duration::from_millis(120);
        let mid = b.value(at).unwrap();
        assert!((1000..1_234_000).contains(&mid));
        let mut screen = Buffer::empty(Rect::new(0, 0, 22, 5));
        let mut expected = screen.clone();
        b.number.draw(&mut screen, b.number.value);
        b.paint(&mut screen, at);
        b.number.draw(&mut expected, Some(mid));
        assert_eq!(screen, expected);
        let c = Counter::sample(Some(&b), number(Some(2)), at);
        assert_eq!(c.value(at), Some(mid));
        assert!(c.value(at + Duration::from_millis(100)).unwrap() < mid);
        assert_eq!(c.value(at + Duration::from_secs(1)), Some(2));
        assert!(!Counter::sample(Some(&c), number(None), at).running());
    }
}
