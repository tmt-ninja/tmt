//! TopBar: fitted caption and globally observed attention; no acquisition.
use crate::look::Look;
use ratatui::{
    buffer::Buffer,
    layout::Rect,
    text::{Line, Span},
};
use tmt_cli_style::Role;
use tmt_tui::components::strip;
use unicode_width::UnicodeWidthStr;

#[cfg(test)]
mod capture;
#[cfg(test)]
mod host_tests;
mod observations;
pub(in crate::board) use observations::Observations;

pub(in crate::board) struct Attention {
    pub online: String,
    pub ascii: bool,
}
impl Attention {
    fn line(&self, look: Look, words: bool) -> Line<'static> {
        Line::styled(
            format!(
                "{} {}{}",
                // ● is for working only (#7256); online reads as on.
                if self.ascii { "+" } else { "✓" },
                self.online,
                if words { " online" } else { "" },
            ),
            look.role(Role::Muted),
        )
    }
}

/// How much of the running version a caption stage names.
#[derive(Clone, Copy, PartialEq, Eq)]
enum Named {
    WithOps,
    Full,
    Compact,
    None,
}

#[cfg(test)]
fn paint(
    buffer: &mut Buffer,
    area: Rect,
    layer: Option<&str>,
    attention: Option<&Attention>,
    observations: Option<&Observations<'_>>,
    look: Look,
) {
    let caption = Caption {
        layer,
        ..Caption::default()
    };
    paint_with_control(buffer, area, caption, attention, observations, look, 0);
}

/// What the caption names after the mark: the named view layer and the running version,
/// with the Ops build's own when it differs from the CLI's, and the compact form the
/// version shrinks to when the full one does not fit.
#[derive(Clone, Copy, Default)]
pub(in crate::board) struct Caption<'a> {
    pub layer: Option<&'a str>,
    pub version: Option<&'a str>,
    pub ops: Option<&'a str>,
    pub compact: Option<&'a str>,
    pub driver: Option<DriverChip<'a>>,
}

#[derive(Clone, Copy)]
pub(in crate::board) struct DriverChip<'a> {
    pub full: &'a str,
    pub compact: &'a str,
    pub setup: bool,
}

/// What a painted caption and attention strip leaves for the caller.
pub(in crate::board) struct Painted {
    /// The rectangle of the controls that fit, for the caller to paint.
    pub control: Option<Rect>,
    /// How many of the leading controls fit in `control`; the last ones yield first.
    pub controls: usize,
    pub driver: Option<Rect>,
}

/// Paints the caption and attention strip. A control of `control_width` columns takes the right
/// end of the caption side when the stage keeps the whole caption beside it; its rectangle is
/// returned for the caller to paint.
#[cfg(test)]
fn paint_with_control(
    buffer: &mut Buffer,
    area: Rect,
    caption: Caption<'_>,
    attention: Option<&Attention>,
    observations: Option<&Observations<'_>>,
    look: Look,
    control_width: u16,
) -> Option<Rect> {
    let controls = [control_width];
    paint_attention(
        buffer,
        area,
        caption,
        attention,
        observations,
        look,
        if control_width > 0 { &controls } else { &[] },
    )
    .control
}

/// `paint_with_control` for a row of controls, each `controls` columns wide and one column
/// apart. Where a stage cannot keep them all, the last ones
/// yield first, so the leading ones fit exactly where they would alone.
pub(in crate::board) fn paint_attention(
    buffer: &mut Buffer,
    area: Rect,
    Caption {
        layer,
        version,
        ops,
        compact,
        driver,
    }: Caption<'_>,
    attention: Option<&Attention>,
    observations: Option<&Observations<'_>>,
    look: Look,
    controls: &[u16],
) -> Painted {
    // Whole semantic segments yield in the approved order. Never fit a partial
    // percentage or token count into the space between the two owners. The version
    // yields first, in this order: the Ops build's, the control, the full CLI version
    // (to its compact form), the compact form; counts outrank it, and the mark never yields.
    let stages = [
        (Named::WithOps, true, true, true, true, true),
        (Named::Full, true, true, true, true, true),
        (Named::Full, false, true, true, true, true),
        (Named::Compact, false, true, true, true, true),
        (Named::None, true, true, true, true, true),
        (Named::None, true, false, true, true, true),
        (Named::None, true, false, false, true, true),
        (Named::None, true, false, false, false, true),
        (Named::None, true, false, false, false, false),
    ];
    for (index, (named, with_control, weekly, words, window, brand)) in
        stages.into_iter().enumerate()
    {
        // A stage that names what the caption has none of is the stage below it.
        let text = match (named, version, ops, compact) {
            (Named::None, ..) => None,
            (Named::WithOps, Some(version), Some(ops), _) => {
                Some(format!(" {version} · ops {ops}"))
            }
            (Named::Full, Some(version), ..) => Some(format!(" {version}")),
            (Named::Compact, Some(version), _, Some(compact)) if compact != version => {
                Some(format!(" {compact}"))
            }
            _ => continue,
        };
        // The row's width with its first `count` controls, most first; none is the last try.
        let counts: Vec<usize> = if with_control && !controls.is_empty() {
            (1..=controls.len()).rev().collect()
        } else {
            vec![0]
        };
        for (attempt, &count) in counts.iter().enumerate() {
            let fallback = attempt + 1 == counts.len();
            let control_width = controls[..count]
                .iter()
                .fold(0u16, |sum, width| sum.saturating_add(*width))
                .saturating_add(count.saturating_sub(1) as u16);
            let right = attention.map(|value| value.line(look, words));
            let mut left_width = right.as_ref().map_or(area.width, |line| {
                area.width
                    .saturating_sub((line.width() as u16).saturating_add(2))
            });
            let mut caption = Line::from(vec![Span::styled(" ▚ TMT", look.role(Role::Text))]);
            if let Some(text) = &text {
                caption
                    .spans
                    .push(Span::styled(text.clone(), look.role(Role::Muted)));
            }
            caption.spans.extend([
                Span::styled(if brand { "   " } else { "" }, look.role(Role::Text)),
                Span::styled(if brand { "OPS / UI" } else { "" }, look.role(Role::Muted)),
            ]);
            let driver = driver.and_then(|chip| {
                let room = usize::from(left_width)
                    .saturating_sub(caption.width() + usize::from(control_width) + 2);
                [chip.full, chip.compact]
                    .into_iter()
                    .find(|text| text.width() <= room)
                    .map(|text| (chip, text))
            });
            let driver_width = driver.map_or(0, |(_, text)| text.width() as u16);
            let chip_right = left_width;
            if driver.is_some() {
                left_width = left_width.saturating_sub(driver_width + 1);
            }
            let control = (control_width > 0
                && control_width.saturating_add(caption.width() as u16 + 1) <= left_width
                && area.height > 0)
                .then(|| {
                    Rect::new(
                        area.x + left_width - control_width,
                        area.y,
                        control_width,
                        1,
                    )
                });
            if (text.is_some() || !fallback) && control_width > 0 && control.is_none() {
                continue;
            }
            if control.is_some() {
                left_width = left_width.saturating_sub(control_width + 1);
            }
            let extra = observations.map(|value| {
                let width = (index + 1 == stages.len())
                    .then(|| usize::from(left_width).saturating_sub(caption.width()));
                value.line(weekly, window, width, look)
            });
            if text.is_some()
                && caption.width() + extra.as_ref().map_or(0, Line::width) > usize::from(left_width)
            {
                continue;
            }
            if let Some(extra) = extra.filter(|line| !line.spans.is_empty()) {
                if caption.width() + extra.width() > usize::from(left_width) {
                    if index + 1 < stages.len() || !fallback {
                        continue;
                    }
                    // At extremely small sizes preserve attention evidence rather
                    // than clipping an observation into an apparent smaller value.
                } else {
                    caption.spans.extend(extra.spans);
                }
            }
            let name_width = left_width.saturating_sub(caption.width() as u16 + 3);
            if let Some(name) = layer.filter(|_| name_width > 0) {
                let name = super::notes::single_line(name);
                let fitted = super::view::fit(&name, usize::from(name_width).min(name.width()));
                caption
                    .spans
                    .push(Span::styled(format!(" · {fitted}"), look.role(Role::Muted)));
            }
            if caption.width() > usize::from(left_width) {
                caption = Line::styled(
                    super::view::fit(&caption.to_string(), usize::from(left_width)),
                    look.role(Role::Muted),
                );
            }
            strip::paint_left(
                buffer,
                Rect {
                    width: left_width,
                    ..area
                },
                caption,
            );
            if let Some(right) = right.filter(|line| line.width() <= usize::from(area.width)) {
                strip::paint_right(buffer, area, right);
            }
            let driver = driver.map(|(chip, text)| {
                let rect = Rect::new(area.x + chip_right - driver_width, area.y, driver_width, 1);
                let role = if chip.setup {
                    Role::Waiting
                } else {
                    Role::Muted
                };
                strip::paint_left(buffer, rect, Line::styled(text, look.role(role)));
                rect
            });
            return Painted {
                controls: if control.is_some() { count } else { 0 },
                control,
                driver,
            };
        }
    }
    Painted {
        control: None,
        controls: 0,
        driver: None,
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn optional_control_never_clips_the_shell_caption_or_attention() {
        let attention = Attention {
            online: "28".into(),
            ascii: false,
        };
        for width in [60, 100] {
            let area = Rect::new(0, 0, width, 1);
            let mut buffer = Buffer::empty(area);
            let control = paint_with_control(
                &mut buffer,
                area,
                Caption::default(),
                Some(&attention),
                None,
                Look::default(),
                15,
            );
            let text: String = buffer.content.iter().map(|cell| cell.symbol()).collect();
            assert!(text.contains("OPS / UI"), "{text}");
            assert!(
                text.contains("✓ 28 online") && !text.contains("todo") && !text.contains("blocked"),
                "{text}"
            );
            assert!(control.is_some(), "{text}");
            if let Some(control) = control {
                assert_eq!(control.width, 15);
                assert!(control.right() <= area.right());
                assert!(
                    buffer.content[usize::from(control.x)..usize::from(control.right())]
                        .iter()
                        .all(|cell| cell.symbol() == " ")
                );
            }
        }
    }
    fn attention() -> Attention {
        Attention {
            online: "28".into(),
            ascii: false,
        }
    }
    fn top(
        width: u16,
        version: Option<(&str, Option<&str>)>,
        control: u16,
    ) -> (String, Option<Rect>) {
        let area = Rect::new(0, 0, width, 1);
        let mut buffer = Buffer::empty(area);
        let control = paint_with_control(
            &mut buffer,
            area,
            Caption {
                layer: None,
                version: version.map(|(version, _)| version),
                ops: version.and_then(|(_, ops)| ops),
                compact: version
                    .and_then(|(version, _)| version.split_once('-').map(|(_, tail)| tail)),
                driver: None,
            },
            Some(&attention()),
            None,
            Look::default(),
            control,
        );
        let text = buffer.content.iter().map(|cell| cell.symbol()).collect();
        (text, control)
    }
    const VERSION: (&str, Option<&str>) = ("5.0.0-alpha.378", Some("0.1.0-alpha.4"));
    #[test]
    fn a_second_control_yields_before_the_first_ever_does() {
        let (first, second) = (13, 7);
        let mut both = 0;
        for width in 20..=200 {
            let (alone, alone_control) = top(width, Some(VERSION), first);
            let area = Rect::new(0, 0, width, 1);
            let mut buffer = Buffer::empty(area);
            let painted = paint_attention(
                &mut buffer,
                area,
                Caption {
                    layer: None,
                    version: Some(VERSION.0),
                    ops: VERSION.1,
                    compact: VERSION.0.split_once('-').map(|(_, tail)| tail),
                    driver: None,
                },
                Some(&attention()),
                None,
                Look::default(),
                &[first, second],
            );
            let text: String = buffer.content.iter().map(|cell| cell.symbol()).collect();
            match painted.controls {
                0 | 1 => assert_eq!((text, painted.control), (alone, alone_control), "{width}"),
                _ => {
                    both += 1;
                    assert!(alone_control.is_some(), "{width}");
                    assert_eq!(painted.control.unwrap().width, first + 1 + second);
                }
            }
        }
        assert!(both > 0);
    }
    #[test]
    fn the_version_follows_the_mark_and_a_missing_one_leaves_the_mark_alone() {
        let (text, _) = top(150, Some(VERSION), 0);
        assert!(
            text.starts_with(" ▚ TMT 5.0.0-alpha.378 · ops 0.1.0-alpha.4   OPS / UI"),
            "{text:?}"
        );
        let (loading, _) = top(150, None, 0);
        assert!(loading.starts_with(" ▚ TMT   OPS / UI"), "{loading:?}");
        let muted = Look::default().role(Role::Muted);
        let area = Rect::new(0, 0, 150, 1);
        let mut buffer = Buffer::empty(area);
        paint_with_control(
            &mut buffer,
            area,
            Caption {
                layer: None,
                version: Some("5.0.0"),
                ..Caption::default()
            },
            None,
            None,
            Look::default(),
            0,
        );
        assert_eq!(buffer[(7, 0)].symbol(), "5");
        assert_eq!(Some(buffer[(7, 0)].fg), muted.fg, "the version is muted");
        assert_eq!(
            Some(buffer[(2, 0)].fg),
            Look::default().role(Role::Text).fg,
            "the mark keeps its role"
        );
    }
    /// 0 Ops build and control, 1 version and control, 2 version alone, 3 compact, 4 none.
    fn rank(text: &str, control: Option<Rect>) -> usize {
        match (
            text.contains("ops 0.1.0"),
            text.contains("5.0.0-alpha.378"),
            text.contains("alpha.378"),
            control.is_some(),
        ) {
            (true, true, _, true) => 0,
            (false, true, _, true) => 1,
            (false, true, _, false) => 2,
            (false, false, true, false) => 3,
            (false, false, false, _) => 4,
            other => panic!("not a stage: {other:?} {text:?}"),
        }
    }
    #[test]
    fn the_version_yields_in_order_before_the_counts_and_the_mark_stays() {
        let mut stages = [0usize; 5];
        let mut last = 0;
        for width in (14..=150).rev() {
            let (with, with_control) = top(width, Some(VERSION), 15);
            let (without, _) = top(width, None, 15);
            let rank = rank(&with, with_control);
            assert!(
                rank >= last,
                "{width}: the stages only advance as the bar narrows"
            );
            (stages[rank], last) = (stages[rank] + 1, rank);
            if rank < 4 {
                // Counts, the caption and the mark keep their room while any version shows.
                for word in ["online", "OPS / UI"] {
                    assert_eq!(
                        with.contains(word),
                        without.contains(word),
                        "{width} {word}"
                    );
                }
                assert!(with.starts_with(" ▚ TMT"), "{width}: {with:?}");
            } else {
                assert_eq!(
                    with.split_whitespace().collect::<Vec<_>>(),
                    without.split_whitespace().collect::<Vec<_>>(),
                    "{width}: a dropped version leaves no trace"
                );
            }
        }
        assert!(
            stages.iter().all(|count| *count > 0),
            "every stage is reached: {stages:?}"
        );
    }
    #[test]
    fn partial_online_count_keeps_its_lower_bound() {
        let mut buffer = Buffer::empty(Rect::new(0, 0, 40, 1));
        let area = buffer.area;
        let attention = Attention {
            online: "≥28".into(),
            ascii: false,
        };
        paint(
            &mut buffer,
            area,
            Some("a layer name that yields"),
            Some(&attention),
            None,
            Look::default(),
        );
        let text: String = buffer.content.iter().map(|cell| cell.symbol()).collect();
        assert!(text.ends_with("✓ ≥28 online"), "{text}");
    }
}
