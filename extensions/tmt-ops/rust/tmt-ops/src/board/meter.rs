//! Presentation state, with injected monotonic time and no terminal I/O.
use super::rate::{Input, Rate, Reading};
use crate::config::{TokenRate, TokenWindow};
use std::sync::atomic::{AtomicU64, Ordering};
use std::time::{Duration, Instant};

// A replacement meter must not reuse its predecessor's evidence key.
static EVIDENCE_GENERATION: AtomicU64 = AtomicU64::new(1);

const FRAME: Duration = Duration::from_millis(250);
const DURATION: Duration = Duration::from_millis(600);
pub const NUMBER_WIDTH: usize = 7;
const READOUT_WIDTH: usize = 24;

#[derive(Debug)]
struct Animation {
    from: f64,
    to: f64,
    start: Instant,
    next: Instant,
    duration: Duration,
}

impl Animation {
    fn value(&self, now: Instant) -> f64 {
        let t =
            now.saturating_duration_since(self.start).as_secs_f64() / self.duration.as_secs_f64();
        self.from + (self.to - self.from) * (1.0 - (1.0 - t.min(1.0)).powi(3))
    }
}

/// Disposable digits shared by the named meter and HOME presentation. Targets
/// never replace raw Rate readings; initial HOME evidence settles rather than
/// inventing a count from zero.
#[derive(Debug, Default)]
pub(super) struct Counter {
    target: Option<u128>,
    displayed: f64,
    animation: Option<Animation>,
}

impl Counter {
    pub(super) fn retarget(
        &mut self,
        target: Option<u128>,
        immediate: bool,
        animate_initial: bool,
        now: Instant,
        duration: Duration,
    ) {
        let Some(tokens) = target else {
            self.target = None;
            self.animation = None;
            if !animate_initial {
                self.displayed = 0.0;
            }
            return;
        };
        if immediate || (!animate_initial && self.target.is_none()) {
            self.settle(Some(tokens));
        } else if self.target != Some(tokens) {
            let to = tokens as f64;
            self.animation = (self.displayed != to).then_some(Animation {
                from: self.displayed,
                to,
                start: now,
                next: now + FRAME,
                duration,
            });
        }
        self.target = Some(tokens);
    }

    pub(super) fn settle(&mut self, target: Option<u128>) {
        self.target = target;
        self.displayed = target.unwrap_or(0) as f64;
        self.animation = None;
    }

    pub(super) fn stop(&mut self) {
        self.settle(self.target);
    }

    pub(super) fn tick(&mut self, now: Instant) {
        if let Some(animation) = &mut self.animation
            && now >= animation.next
        {
            self.displayed = animation.value(now);
            let end = animation.start + animation.duration;
            if now >= end {
                self.displayed = animation.to;
                self.animation = None;
            } else {
                animation.next = (now + FRAME).min(end);
            }
        }
    }

    pub(super) fn wait(&self, now: Instant) -> Option<Duration> {
        self.animation
            .as_ref()
            .map(|animation| animation.next.saturating_duration_since(now))
    }

    pub(super) fn displayed(&self) -> Option<u128> {
        self.target.map(|_| self.displayed.round() as u128)
    }

    pub(super) fn digits(&self, partial: bool) -> String {
        self.target.map_or_else(
            || "–".into(),
            |_| {
                format!(
                    "{}{}",
                    if partial { "~" } else { "" },
                    crate::source::tokens(self.displayed.round() as u128)
                )
            },
        )
    }
}

#[derive(Debug)]
pub struct Meter {
    pub settings: TokenRate,
    pub room: String,
    origin: Instant,
    origin_ms: u64,
    sampled: Instant,
    rate: Rate,
    reading: Option<Reading>,
    counter: Counter,
    window: TokenWindow,
    trend: [Option<f64>; 8],
    trend_ms: u64,
    evidence_generation: u64,
}

impl Meter {
    pub fn new(settings: TokenRate, input: &Input, now: Instant) -> Self {
        let mut meter = Self {
            settings,
            room: input.room.clone(),
            origin: now,
            origin_ms: crate::status::now_ms(),
            sampled: now,
            rate: Rate::new(if settings.windows[2].milliseconds() < 3_600_000 {
                TokenWindow::HOUR
            } else {
                settings.windows[2]
            }),
            reading: None,
            counter: Counter::default(),
            window: settings.window,
            trend: [None; 8],
            trend_ms: 0,
            evidence_generation: 0,
        };
        meter.sample(Ok(input), now);
        meter
    }

    /// Leaving a tab closes continuity; retained buckets remain evidence.
    pub fn suspend(&mut self, now: Instant) {
        self.evidence_changed();
        self.rate.failed(
            self.milliseconds(now),
            self.settings.every.as_millis() as u64,
        );
        self.counter.animation = None;
    }

    /// Re-entering a cached tab refreshes time/coverage without a fake receipt.
    pub fn resume(&mut self, window: TokenWindow, now: Instant) {
        self.evidence_changed();
        let ms = self.milliseconds(now);
        self.rate.failed(ms, self.settings.every.as_millis() as u64);
        self.window = window.available(self.settings.windows);
        self.reading = self.rate.reading(ms, self.window);
        self.counter.displayed = self
            .reading
            .map(|reading| reading.tokens as f64)
            .unwrap_or(0.0);
        self.counter.target = self.reading.map(|reading| reading.tokens);
        self.counter.animation = None;
        self.trend = self.rate.trend(ms, self.window);
        self.trend_ms = ms;
    }

    pub fn same_policy(&self, settings: TokenRate) -> bool {
        let mut policy = self.settings;
        policy.window = settings.window;
        policy == settings
    }

    pub fn due(&self, now: Instant) -> bool {
        now.saturating_duration_since(self.sampled) >= self.settings.every
    }

    pub(in crate::board) fn milliseconds(&self, now: Instant) -> u64 {
        self.origin_ms.saturating_add(
            now.saturating_duration_since(self.origin)
                .as_millis()
                .try_into()
                .unwrap_or(u64::MAX),
        )
    }

    fn evidence_changed(&mut self) {
        self.evidence_generation = EVIDENCE_GENERATION.fetch_add(1, Ordering::Relaxed);
    }

    /// Changes whenever evidence changes or its five-second time bucket advances.
    pub(in crate::board) fn evidence_key(&self, now: Instant) -> (u64, u64) {
        (
            self.evidence_generation,
            self.milliseconds(now) / super::rate::SLOT_MS,
        )
    }

    /// The transient API payload is consumed into Rate; cached views retain no copy.
    pub fn seed(
        &mut self,
        input: &Input,
        seeds: &super::rate::history::Seeds,
        now: Instant,
        observe: bool,
    ) {
        self.evidence_changed();
        let ms = self.milliseconds(now);
        self.rate.seed(input, seeds, ms);
        if observe {
            self.rate.sample(input, ms);
        }
        self.settle(now);
    }

    pub fn seed_retained(
        &mut self,
        input: &Input,
        seeds: &super::rate::history::rollup::Seeds,
        now: Instant,
    ) {
        self.evidence_changed();
        let ms = self.milliseconds(now);
        self.rate.seed_retained(input, seeds, ms);
    }

    pub fn seed_quota(
        &mut self,
        input: &Input,
        seeds: Option<&super::rate::history::rollup::Seeds>,
        now: Instant,
    ) {
        self.evidence_changed();
        let ms = self.milliseconds(now);
        self.rate.seed_quota(input, seeds, ms);
    }

    pub fn sample(&mut self, input: Result<&Input, ()>, now: Instant) {
        self.sample_with_burn(input, now, |_, _| {});
    }

    pub fn sample_with_burn(
        &mut self,
        input: Result<&Input, ()>,
        now: Instant,
        burn: impl FnMut(&str, Option<bool>),
    ) {
        self.evidence_changed();
        let ms = self.milliseconds(now);
        match input {
            Ok(input) => self.rate.sample_with_burn(input, ms, burn),
            Err(()) => self.rate.failed(ms, self.settings.every.as_millis() as u64),
        }
        self.sampled = now;
        let reading = self.rate.reading(ms, self.window);
        self.counter.retarget(
            reading.map(|reading| reading.tokens),
            self.settings.reduced_motion,
            true,
            now,
            DURATION,
        );
        self.reading = reading;
        self.trend = self.rate.trend(ms, self.window);
        self.trend_ms = ms;
    }

    /// Only changed visible digits wake the normal renderer. No idle motion.
    pub fn tick(&mut self, now: Instant) -> bool {
        let before = self.digits();
        self.counter.tick(now);
        before != self.digits()
    }

    pub fn wait(&self, now: Instant) -> Option<Duration> {
        self.counter.wait(now)
    }

    pub fn digits(&self) -> Option<String> {
        let reading = self.reading?;
        let number = crate::source::render_value(
            &serde_json::json!(self.counter.displayed),
            crate::source::Format::Tokens,
            0,
        )?;
        Some(format!(
            "{}{number}",
            if reading.partial { "~" } else { "" }
        ))
    }

    /// Window selection belongs to App; this cache settles immediately on switches.
    pub fn select(&mut self, window: TokenWindow, now: Instant) {
        let window = window.available(self.settings.windows);
        if self.window == window {
            return;
        }
        self.evidence_changed();
        self.window = window;
        self.settle(now);
    }

    fn settle(&mut self, now: Instant) {
        let ms = self.milliseconds(now);
        self.reading = self.rate.reading(ms, self.window);
        self.counter.displayed = self
            .reading
            .map(|reading| reading.tokens as f64)
            .unwrap_or(0.0);
        self.counter.target = self.reading.map(|reading| reading.tokens);
        self.counter.animation = None;
        self.trend = self.rate.trend(ms, self.window);
        self.trend_ms = ms;
    }

    pub fn label(&self) -> Option<String> {
        Some(self.window.label())
    }

    /// Board-only display fields; callers preserve the public status document.
    pub fn member(&self, id: &str, index: usize, now: Instant) -> Option<Reading> {
        self.rate
            .member(id, self.milliseconds(now), self.settings.windows[index])
    }

    /// HOME queries actual global durations, retaining partial shorter rings.
    pub fn observation(
        &self,
        id: &str,
        window: TokenWindow,
        now: Instant,
    ) -> Option<(Reading, u64)> {
        self.rate.observation(id, self.milliseconds(now), window)
    }

    pub(in crate::board) fn member_trend<const N: usize>(
        &self,
        id: &str,
        now: Instant,
    ) -> [Option<f64>; N] {
        self.rate
            .member_trend(id, self.milliseconds(now), TokenWindow::HOUR)
    }

    pub(in crate::board) fn member_trend_window<const N: usize>(
        &self,
        id: &str,
        now: Instant,
        window: TokenWindow,
    ) -> [Option<f64>; N] {
        // Keep the cells aligned to their interval boundaries while including
        // observed activity in the open rightmost cell. At the next boundary,
        // that cell moves left and a new, initially unknown cell enters.
        let cell_ms = window.milliseconds() / N as u64;
        let at = self.milliseconds(now);
        let open_start = at / cell_ms * cell_ms;
        let open_end = open_start
            .saturating_add(cell_ms)
            .saturating_sub(super::rate::SLOT_MS);
        let mut cells = self.rate.member_activity(id, open_end, window);
        if cells[N - 1].is_none() && self.rate.member_open_known(id, open_start, at) {
            cells[N - 1] = Some(0.0);
        }
        cells
    }

    pub(in crate::board) fn history(&self) -> &Rate {
        &self.rate
    }

    pub fn retain(&mut self, input: &Input) {
        self.evidence_changed();
        self.rate.retain(input);
    }

    /// Raw squad totals reuse the member histories, independent of the selected summary.
    pub fn total(&self, index: usize, now: Instant) -> Option<Reading> {
        self.rate
            .reading(self.milliseconds(now), self.settings.windows[index])
    }

    pub fn model(&self, id: &str) -> Option<&str> {
        self.rate.model(id).map(crate::source::model_name)
    }

    pub fn excluded<'a>(&self, input: &'a Input) -> Vec<&'a str> {
        input
            .resumes
            .iter()
            .filter(|(id, _)| !self.rate.reporter(id))
            .map(|(id, _)| id.as_str())
            .collect()
    }

    pub fn bar_readout(&self, index: usize, now: Instant) -> Option<String> {
        let value = self.trend.get(index)?;
        let end = Rate::bar_end(self.trend_ms, self.window, index);
        let minutes = self.milliseconds(now).saturating_sub(end) / 60_000;
        let age = if minutes == 0 {
            "now".into()
        } else if minutes < 60 {
            format!("{minutes}m ago")
        } else {
            format!("{}h ago", minutes / 60)
        };
        let value = value.and_then(|tokens| {
            crate::source::render_value(
                &serde_json::json!(tokens),
                crate::source::Format::Tokens,
                0,
            )
        });
        Some(match value {
            Some(value) => format!("{value} tok · {age}"),
            None => format!("– · {age}"),
        })
    }

    pub fn sparkline(&self) -> String {
        const MARKS: [char; 7] = ['▂', '▃', '▄', '▅', '▆', '▇', '█'];
        let high = self.trend.iter().flatten().copied().fold(0.0_f64, f64::max);
        self.trend
            .iter()
            .map(|value| match value {
                None => ' ',
                Some(value) if *value == 0.0 => '▁',
                Some(value) => MARKS[((value / high * 6.0).round() as usize).min(6)],
            })
            .collect()
    }

    /// Step aside without dropping the window label.
    pub fn layout(&self, available: usize) -> Option<Layout> {
        if !self.settings.enabled
            || self
                .digits()
                .is_some_and(|digits| digits.chars().count() > NUMBER_WIDTH)
        {
            return None;
        }
        let label = self.label()?;
        let covered = self.reading.is_some();
        let number_width = if covered { NUMBER_WIDTH } else { 1 };
        let make = |spark: bool, short: bool| Layout {
            label: Some(label.clone()),
            spark,
            unit: if short { "" } else { " tok" },
            width: if spark {
                READOUT_WIDTH + 9
            } else {
                number_width + label.len() + 1 + if short { 0 } else { 4 }
            },
        };
        [make(true, false), make(false, false), make(false, true)]
            .into_iter()
            .find(|layout| layout.width <= available)
    }
}

#[derive(Debug)]
pub struct Layout {
    pub label: Option<String>,
    pub spark: bool,
    pub unit: &'static str,
    pub width: usize,
}

#[cfg(test)]
mod tests;
