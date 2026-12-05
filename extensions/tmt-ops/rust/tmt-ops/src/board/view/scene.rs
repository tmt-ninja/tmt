//! Board scenes as admitted markup. A section is a literal template bound to
//! display-ready data, solved by `tmt-tui` geometry at the body width and painted
//! into a scratch buffer whose rows join the caller's line stream. The stream, the
//! shared cursor, hits, reveal and input reservations stay with the active surface
//! owner; strips return only styled lines.
use crate::{board::picker_surface::Data, look::Look};
use ratatui::{
    buffer::Buffer,
    layout::Rect,
    style::Style,
    text::{Line, Span},
};
use serde_json::Value;
use tmt_cli_style::{Role, grid::Align};
use tmt_tui::{
    binding::{Schema, Template},
    geometry, paint, text,
};
use unicode_width::UnicodeWidthStr;

/// A compiled section template. Markup and schema are literals of the section,
/// so a failure is a programming error, never a data error.
pub(in crate::board) fn compile(file: &str, markup: &str, schema: &Schema) -> Template<()> {
    let parsed = tmt_tui::parse(file, markup).expect("embedded HOME markup");
    tmt_tui::binding::compile(file, &parsed, schema, &Data).expect("embedded HOME schema")
}

/// Everything a section's painted output is a function of: the bound data (every
/// clock-derived label, composer reservation and feedback line enters through
/// it), the width, the look and the selected block. A section's template is fixed
/// per slot, so equal keys paint equal lines.
#[derive(PartialEq)]
pub(in crate::board) struct Key {
    pub width: u16,
    pub look: Look,
    pub selected: Option<String>,
    pub data: Value,
}

/// A section's last painted output with the key it was painted for. It lives in
/// the immutable view's derivations, so a new snapshot starts empty.
pub(in crate::board) struct Kept<T> {
    held: Option<(Key, T)>,
    #[cfg(test)]
    pub builds: usize,
}

impl<T> Default for Kept<T> {
    fn default() -> Self {
        Self {
            held: None,
            #[cfg(test)]
            builds: 0,
        }
    }
}

impl<T> Kept<T> {
    /// The output for `key`: the held one when the key is unchanged, otherwise
    /// `build`'s, which replaces it.
    pub fn get(&mut self, key: Key, build: impl FnOnce(&Key) -> T) -> &T {
        if self.held.as_ref().is_none_or(|(held, _)| *held != key) {
            let value = build(&key);
            self.held = Some((key, value));
            #[cfg(test)]
            {
                self.builds += 1;
            }
        }
        &self.held.as_ref().expect("a held scene").1
    }
}

/// Painted strip lines; the workspace owns its target geometry separately.
pub(in crate::board) struct Painted {
    pub lines: Vec<Line<'static>>,
}

/// The strip node being decorated: its own identity and inherited role.
pub(in crate::board) struct Part<'a> {
    pub id: Option<&'a [String]>,
    pub role: Role,
}

/// The complete style of a node and its alignment inside the recorded width.
pub(in crate::board) type Decorate<'a> = dyn FnMut(Part<'_>) -> (Style, Align) + 'a;

/// Solve and paint `template` bound to `data` at `width` cells.
pub(in crate::board) fn paint(
    file: &str,
    template: &Template<()>,
    data: &Value,
    width: u16,
    decorate: &mut Decorate<'_>,
) -> Painted {
    let root = template
        .materialize(file, data, &Data)
        .unwrap_or_else(|error| panic!("HOME projection: {error}"));
    let cells = geometry::layout(&root, [width, u16::MAX], text::measure)
        .unwrap_or_else(|error| panic!("HOME geometry: {error}"));
    // The root is as tall as the probe viewport; the content is what its children cover.
    let height = cells
        .iter()
        .skip(1)
        .map(|cell| cell.rect.y.max(0) as u32 + cell.rect.height)
        .max()
        .unwrap_or(0)
        .min(u32::from(u16::MAX)) as u16;
    // A root without content has no rows and no cells to lift.
    let mut buffer = Buffer::empty(Rect::new(0, 0, width, height));
    paint::paint_with(&cells, &mut buffer, |index, role, _| {
        decorate(Part {
            id: cells[index].node.id.as_deref(),
            role,
        })
    });
    Painted {
        lines: lift(&buffer),
    }
}

/// A buffer row as a line of spans: neighbouring cells of one style join, and the
/// continuation cell of a wide grapheme is the grapheme's, not a space of its own.
pub(in crate::board) fn lift(buffer: &Buffer) -> Vec<Line<'static>> {
    let width = usize::from(buffer.area.width);
    if width == 0 {
        return vec![Line::default(); usize::from(buffer.area.height)];
    }
    buffer
        .content
        .chunks(width)
        .map(|cells| {
            let mut spans: Vec<Span<'static>> = Vec::new();
            let mut skip = 0;
            let mut last: Option<Style> = None;
            for cell in cells {
                if skip > 0 {
                    skip -= 1;
                    continue;
                }
                skip = cell.symbol().width().saturating_sub(1);
                let style = cell.style();
                match (spans.last_mut(), last) {
                    (Some(span), Some(previous)) if previous == style => {
                        span.content.to_mut().push_str(cell.symbol());
                    }
                    _ => spans.push(Span::styled(cell.symbol().to_owned(), style)),
                }
                last = Some(style);
            }
            Line::from(spans)
        })
        .collect()
}

/// Every section, including quiet and empty ones, reaches the same body edge.
pub(in crate::board) fn rule(title: &str, width: usize) -> String {
    crate::board::section_rule::plain(title, width)
}
