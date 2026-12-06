//! Divider: one neutral vertical separator and the rules that meet it.
use crate::look::Look;
use ratatui::{buffer::Buffer, layout::Rect, text::Line};
use tmt_cli_style::Role;

pub(in crate::board) fn paint(buffer: &mut Buffer, area: Rect, look: Look) {
    if area.width == 0 {
        return;
    }
    for y in area.y..area.bottom() {
        tmt_tui::components::strip::paint_left(
            buffer,
            Rect::new(area.x, y, 1, 1),
            Line::styled("│", look.role(Role::Dim)),
        );
    }
}

/// Joins the divider cell at `(x, y)` to the rules beside it: `┤` from the left, `├` from the
/// right, `┼` from both. A row without a rule beside it keeps `│`.
pub(in crate::board) fn join(buffer: &mut Buffer, x: u16, y: u16, look: Look) {
    let area = buffer.area;
    let rule = |buffer: &Buffer, x: u16| matches!(buffer[(x, y)].symbol(), "─" | "━");
    if !area.contains((x, y).into()) {
        return;
    }
    let left = x > area.x && rule(buffer, x - 1);
    let right = x + 1 < area.right() && rule(buffer, x + 1);
    let glyph = match (left, right) {
        (true, true) => "┼",
        (true, false) => "┤",
        (false, true) => "├",
        (false, false) => return,
    };
    tmt_tui::components::strip::paint_left(
        buffer,
        Rect::new(x, y, 1, 1),
        Line::styled(glyph, look.role(Role::Dim)),
    );
}

/// The rule under the workspace tab strip, `area` one row: dim, full width, with `┬` where the
/// column divider at `divider` starts under it.
pub(in crate::board) fn top_rule(buffer: &mut Buffer, area: Rect, divider: u16, look: Look) {
    let mut rule = "─".repeat(usize::from(area.width));
    if (area.x..area.right()).contains(&divider) {
        let at = usize::from(divider - area.x);
        rule.replace_range(at * 3..at * 3 + 3, "┬");
    }
    tmt_tui::components::strip::paint_left(buffer, area, Line::styled(rule, look.role(Role::Dim)));
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn separator_is_one_cell_and_clips_to_the_buffer() {
        let mut buffer = Buffer::empty(Rect::new(0, 0, 4, 3));
        paint(&mut buffer, Rect::new(2, 1, 7, 7), Look::default());
        assert_eq!(buffer[(2, 1)].symbol(), "│");
        assert_eq!(buffer[(2, 2)].symbol(), "│");
        assert_eq!(buffer[(1, 1)].symbol(), " ");
        assert_eq!(buffer[(3, 1)].symbol(), " ");
    }

    #[test]
    fn rules_join_the_divider_from_either_side() {
        let mut buffer = Buffer::empty(Rect::new(0, 0, 6, 5));
        top_rule(&mut buffer, Rect::new(1, 0, 4, 1), 3, Look::default());
        paint(&mut buffer, Rect::new(3, 1, 1, 4), Look::default());
        for (y, left, right) in [(1, "─", "─"), (2, "━", " "), (3, " ", "─"), (4, " ", " ")]
        {
            buffer[(2, y)].set_symbol(left);
            buffer[(4, y)].set_symbol(right);
            join(&mut buffer, 3, y, Look::default());
        }
        let column = (0..5).map(|y| buffer[(3, y)].symbol()).collect::<String>();
        assert_eq!(column, "┬┼┤├│");
        let row = (0..6).map(|x| buffer[(x, 0)].symbol()).collect::<String>();
        assert_eq!(row, " ──┬─ ");
    }
}
