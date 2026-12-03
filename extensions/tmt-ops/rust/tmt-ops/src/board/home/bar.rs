//! Overview summary and usage strips over held data. Named width steps and
//! content budgets are projected here before shared scene painting. Footer
//! actions are generated separately from Config's effective scoped key table.
use super::{
    Home,
    scene::{self, Kept, Key, Painted, Part},
};
use crate::{
    board::{
        app::{HomeHeaderUsage, UsageShare},
        view::fit,
    },
    look::Look,
};
use ratatui::{style::Style, text::Line};
use serde_json::{Value, json};
use std::{collections::BTreeMap, sync::OnceLock};
use tmt_cli_style::{Glyphs, Role, grid::Align, mark::Mark, table::escape};
use tmt_tui::binding::{Schema, Template};
use unicode_width::UnicodeWidthStr;

pub(super) type Piece = (String, Option<Role>);

/// One branch of a strip: a single row of role-tagged pieces. A piece without a
/// role is plain text with no style of its own.
pub(super) fn row(branch: &str) -> String {
    format!(
        r#"<tmt-row id="line" class="w-full h-1"><tmt-repeat each="$.{branch}" as="piece"><tmt-text id-bind="piece.id" bind="piece.text" token-bind="piece.role" class="shrink-0"/></tmt-repeat></tmt-row>"#
    )
}

pub(super) fn schema(branches: &[&str]) -> Schema {
    let piece = Schema::Object(BTreeMap::from([
        ("id".to_owned(), Schema::StableId),
        ("text".to_owned(), Schema::Scalar),
        ("role".to_owned(), Schema::Scalar),
    ]));
    Schema::Object(
        branches
            .iter()
            .map(|branch| {
                (
                    (*branch).to_owned(),
                    Schema::Collection(Box::new(piece.clone())),
                )
            })
            .collect(),
    )
}

pub(super) fn data(branches: &[(&str, Vec<Piece>)]) -> Value {
    Value::Object(
        branches
            .iter()
            .map(|(branch, pieces)| {
                (
                    (*branch).to_owned(),
                    Value::Array(
                        pieces
                            .iter()
                            .enumerate()
                            .map(|(at, (text, role))| {
                                json!({
                                    "id": format!("{}{at}", if role.is_some() { "p" } else { "raw" }),
                                    "text": text,
                                    "role": role.map(Role::name),
                                })
                            })
                            .collect(),
                    ),
                )
            })
            .collect(),
    )
}

/// A plain piece (`raw…`) takes no style; a tagged one (`p…`) takes its role's.
pub(super) fn paint(key: &Key, file: &str, template: &Template<()>) -> Painted {
    let look = key.look;
    scene::paint(
        file,
        template,
        &key.data,
        key.width,
        &mut |Part { id, role, .. }| {
            let style = match id.and_then(<[String]>::last) {
                Some(piece) if piece.starts_with('p') => look.role(role),
                _ => Style::new(),
            };
            (style, Align::Left)
        },
    )
}

fn summary_pieces(home: &Home, width: u16, stale: bool, glyphs: Glyphs) -> Vec<Piece> {
    let summary = if home.failures.is_empty() && !home.incomplete {
        "Agents"
    } else {
        "Agents: partial reading"
    };
    // A stale core read counts nobody as working or idle.
    let agents = home.workspace.roster.members.len();
    let working = home.summary.working;
    let idle = home.summary.idle;
    let blocked = home.summary.blocked;
    let running_mark = Mark::Running.glyph(glyphs);
    let idle_mark = Mark::Idle.glyph(glyphs);
    let failed_mark = Mark::Failed.glyph(glyphs);
    let totals = if stale && width >= super::MD.cells {
        vec![
            ("?", format!(" {agents} stale"), Role::Blocked),
            (failed_mark, format!(" {blocked} blocked"), Role::Blocked),
        ]
    } else if stale && width >= super::SM.cells {
        vec![("?", format!(" {agents} stale"), Role::Blocked)]
    } else if width >= super::MD.cells {
        vec![
            (running_mark, format!(" {working} working"), Role::Working),
            (idle_mark, format!(" {idle} idle"), Role::Muted),
            (failed_mark, format!(" {blocked} blocked"), Role::Blocked),
        ]
    } else if width >= super::SM.cells {
        vec![
            (running_mark, format!(" {working}"), Role::Working),
            (idle_mark, format!(" {idle}"), Role::Muted),
        ]
    } else {
        Vec::new()
    };
    let totals_width = totals
        .iter()
        .map(|(mark, words, _)| mark.width() + words.width())
        .sum::<usize>()
        + totals.len().saturating_sub(1) * 2;
    let available =
        usize::from(width).saturating_sub(totals_width + usize::from(!totals.is_empty()) * 2);
    let summary = fit(summary, available).trim_end().to_owned();
    let gap = if totals.is_empty() {
        String::new()
    } else {
        " ".repeat(usize::from(width).saturating_sub(summary.width() + totals_width))
    };
    let mut pieces = vec![(summary, Some(Role::Text)), (gap, None)];
    for (index, (mark, words, role)) in totals.into_iter().enumerate() {
        if index > 0 {
            pieces.push(("  ".into(), None));
        }
        pieces.push((mark.into(), Some(role)));
        pieces.push((words, Some(Role::Text)));
    }
    pieces
}

/// The strip's line: its content, without the unpainted tail of the row.
pub(super) fn lines(painted: Painted) -> Option<Line<'static>> {
    let mut line = painted.lines.into_iter().next()?;
    let blank = ratatui::buffer::Cell::default().style();
    while let Some(last) = line.spans.last_mut() {
        if last.style != blank {
            break;
        }
        let kept = last.content.trim_end().len();
        if kept == 0 {
            line.spans.pop();
        } else {
            last.content.to_mut().truncate(kept);
            break;
        }
    }
    Some(line)
}

/// Neutral roster summary; state totals use the remaining space.
#[cfg(test)]
pub(crate) fn summary(home: &Home, width: u16, look: Look, glyphs: Glyphs) -> Line<'static> {
    summary_in(&mut Kept::default(), home, width, look, false, glyphs)
}

/// The summary, painted again only when its key changed.
pub(super) fn summary_in(
    slot: &mut Kept<Line<'static>>,
    home: &Home,
    width: u16,
    look: Look,
    stale: bool,
    glyphs: Glyphs,
) -> Line<'static> {
    static TEMPLATE: OnceLock<Template<()>> = OnceLock::new();
    const FILE: &str = "squad.home.summary.xml";
    let template = TEMPLATE.get_or_init(|| {
        let markup = format!(r#"<tmt-view version="1">{}</tmt-view>"#, row("summary"));
        scene::compile(FILE, &markup, &schema(&["summary"]))
    });
    let pieces = summary_pieces(home, width, stale, glyphs);
    let key = Key {
        width,
        look,
        selected: None,
        data: data(&[("summary", pieces)]),
    };
    slot.get(key, |key| {
        lines(paint(key, FILE, template)).unwrap_or_default()
    })
    .clone()
}

fn percent(share: &UsageShare) -> String {
    format!(
        "{}{:.0}%",
        if share.partial { "~" } else { "" },
        share.fraction * 100.0
    )
}

/// Accepted evidence owns the numeric budget, independently of animation.
fn usage_number(usage: &HomeHeaderUsage<'_>, index: usize) -> String {
    usage.totals[index].map_or_else(
        || "–".into(),
        |reading| {
            let number = crate::source::tokens(reading.tokens);
            format!("{}{number}", if reading.partial { "~" } else { "" })
        },
    )
}

/// The longest configured window stays visible. The top member drops below
/// 80 cells; short windows and model shares belong in the shared detail.
fn usage_pieces(
    usage: &HomeHeaderUsage<'_>,
    width: u16,
    digits: Option<&[String; 3]>,
) -> Vec<Piece> {
    let available = width.saturating_sub(2);
    let accepted = if usage.totals[2].is_some() {
        usage_number(usage, 2)
    } else {
        "no reading".into()
    };
    let number = digits
        .filter(|digits| usage.totals[2].is_some() && digits[2].width() <= accepted.width())
        .map_or_else(
            || accepted.clone(),
            |digits| format!("{:>budget$}", digits[2], budget = accepted.width()),
        );
    let mut text = format!(
        "{}{} {number}{}",
        if width >= super::MD.cells {
            "Usage "
        } else {
            ""
        },
        usage.windows[2].label(),
        if usage.totals[2].is_some() {
            " tok"
        } else {
            ""
        }
    );
    if width >= super::SM.cells
        && let Some(top) = &usage.top
    {
        let suffix = format!(" {}", percent(&top.share));
        let room = usize::from(available)
            .saturating_sub(text.width() + " · top ".width() + suffix.width());
        text.push_str(&format!(
            " · top {}{suffix}",
            fit(&escape(top.member), room).trim_end()
        ));
    }
    vec![("  ".into(), Some(Role::Muted)), (text, Some(Role::Muted))]
}

/// The longest-window usage line, including explicit missing-data wording.
#[cfg(test)]
pub(crate) fn usage(usage: &HomeHeaderUsage<'_>, width: u16, look: Look) -> Option<Line<'static>> {
    usage_in(&mut Kept::default(), usage, width, look, None)
}

/// The usage line, painted again only when its key changed.
pub(super) fn usage_in(
    slot: &mut Kept<Option<Line<'static>>>,
    usage: &HomeHeaderUsage<'_>,
    width: u16,
    look: Look,
    digits: Option<&[String; 3]>,
) -> Option<Line<'static>> {
    static TEMPLATE: OnceLock<Template<()>> = OnceLock::new();
    const FILE: &str = "squad.home.usage.xml";
    let template = TEMPLATE.get_or_init(|| {
        let markup = format!(r#"<tmt-view version="1">{}</tmt-view>"#, row("usage"));
        scene::compile(FILE, &markup, &schema(&["usage"]))
    });
    let key = Key {
        width,
        look,
        selected: None,
        data: data(&[("usage", usage_pieces(usage, width, digits))]),
    };
    slot.get(key, |key| lines(paint(key, FILE, template)))
        .clone()
}

/// Numeric cells of the admitted header branch, before viewport placement.
pub(super) fn usage_slots(usage: &HomeHeaderUsage<'_>, width: u16) -> Vec<(usize, u16, u16)> {
    let prefix = format!(
        "{}{} ",
        if width >= super::MD.cells {
            "Usage "
        } else {
            ""
        },
        usage.windows[2].label()
    );
    let x = 2 + prefix.width() as u16;
    vec![(
        2,
        x,
        (usage_number(usage, 2).width() as u16).min(width.saturating_sub(x)),
    )]
}
