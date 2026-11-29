//! Counts and their known/unknown presentation, shared by the checklist and rows.

pub(in crate::board) use crate::checklist::Counts;

/// Display admission only: retain the full source for references and revision-checked writes.
/// The rule itself is [`crate::checklist::open`].
pub(in crate::board) fn open_item(view: &crate::checklist::ItemView) -> bool {
    crate::checklist::open(&view.item)
}

/// What the board knows of one room or conversation list.
#[derive(Debug, Clone, PartialEq, Eq)]
pub(in crate::board) enum Summary {
    /// Asked, nothing back yet.
    Pending,
    Counts(Counts),
    /// The admitted read's words for why the list could not be read.
    Unavailable(String),
}
