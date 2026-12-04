//! Terminal-cell placement for the shared list and conversation. Preferences
//! choose a direction; minimum usable cell budgets always take precedence.
use ratatui::layout::Rect;

pub(in crate::board) const LIST_MIN_ROWS: u16 = 3;
pub(in crate::board) const CONVERSATION_MIN_ROWS: u16 = 8;
pub(in crate::board) const LIST_MIN_COLUMNS: u16 = 36;
pub(in crate::board) const CONVERSATION_MIN_COLUMNS: u16 = 36;

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub enum Preference {
    #[default]
    Auto,
    Side,
    Stack,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct Placement {
    pub list: Option<Rect>,
    pub conversation: Option<Rect>,
}

impl Placement {
    /// The list and the conversation when they are columns, the list on the left. Its top may sit
    /// below the conversation's: the Agents Usage band is the top of the list column.
    pub fn columns(&self) -> Option<(Rect, Rect)> {
        let (list, conversation) = (self.list?, self.conversation?);
        (list.x < conversation.x).then_some((list, conversation))
    }
}

/// Agents-only geometry; The list's controls sit on its own section rule.
pub fn agents_tree(area: Rect, preference: Preference, conversation_focused: bool) -> Placement {
    let body = area;
    let dual_fits = body.height >= LIST_MIN_ROWS + CONVERSATION_MIN_ROWS;
    let side_fits = area.width >= 100 && dual_fits;
    let stack_fits = area.width >= 80 && dual_fits;
    let wants_side =
        preference == Preference::Side || preference == Preference::Auto && area.width >= 120;
    if side_fits && (wants_side || !stack_fits) {
        let left = (((u32::from(area.width) * 47 + 50) / 100) as u16).max(LIST_MIN_COLUMNS);
        Placement {
            list: Some(Rect::new(body.x, body.y, left, body.height)),
            conversation: Some(Rect::new(
                body.x + left + 1,
                body.y,
                body.width - left - 1,
                body.height,
            )),
        }
    } else if stack_fits {
        // The mock's range is at min(16, floor(terminal_rows * .42)). Its
        // four shell rows and three footer rows precede/follow this area.
        let top = ((u32::from(area.height) + 7) * 42 / 100)
            .saturating_sub(6)
            .min(10) as u16;
        let top = top.clamp(LIST_MIN_ROWS, body.height - CONVERSATION_MIN_ROWS);
        Placement {
            list: Some(Rect::new(body.x, body.y, body.width, top)),
            conversation: Some(Rect::new(
                body.x,
                body.y + top,
                body.width,
                body.height - top,
            )),
        }
    } else {
        Placement {
            list: (!conversation_focused).then_some(body),
            conversation: conversation_focused.then_some(body),
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn agents_tree_keeps_the_conversation_minimum() {
        let wide = agents_tree(Rect::new(0, 4, 160, 37), Preference::Auto, false);
        assert_eq!(wide.list, Some(Rect::new(0, 4, 75, 37)));
        assert_eq!(wide.conversation, Some(Rect::new(76, 4, 84, 37)));
        let medium = agents_tree(Rect::new(0, 4, 100, 17), Preference::Auto, false);
        assert_eq!(medium.list, Some(Rect::new(0, 4, 100, 4)));
        assert_eq!(medium.conversation, Some(Rect::new(0, 8, 100, 13)));
        for width in 100..=200 {
            for height in [0, 1, 4, 8, 10, 13, 17, 29, 37] {
                let area = Rect::new(2, 3, width, height);
                for preference in [Preference::Auto, Preference::Side, Preference::Stack] {
                    for focused in [false, true] {
                        let placed = agents_tree(area, preference, focused);
                        for pane in [placed.list, placed.conversation].into_iter().flatten() {
                            assert_eq!(pane.intersection(area), pane);
                        }
                        if let (Some(list), Some(conversation)) = (placed.list, placed.conversation)
                        {
                            assert!(list.intersection(conversation).is_empty());
                            assert!(conversation.height >= 8);
                            assert!(list.height >= 3);
                        } else {
                            assert_eq!(placed.conversation.is_some(), focused);
                        }
                    }
                }
            }
        }
    }
}
