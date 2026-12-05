//! State marks. Each mark has exactly one meaning everywhere it appears.

use crate::{glyphs::Glyphs, palette::Token};

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Mark {
    /// `●` running or active.
    Running,
    /// `○` offline or ended.
    Offline,
    /// `◌` bound to a pane with no agent running.
    Idle,
    /// `↻` a remembered session can be resumed; it leads a row's trailing
    /// action (`↻ tmt resume <name>`), never the row itself.
    Resumable,
    /// `✓` done.
    Done,
    /// `✕` failed or blocked.
    Failed,
    /// `!` warning.
    Warning,
    /// `◆` waits on the reader's decision, such as a squad member that owes
    /// the reader an answer.
    Decision,
    /// `◐` in review, waiting on someone else.
    Review,
    /// `▪` a plain program in a pane, not an agent.
    Shell,
    /// `⚑` keep the reply to this message.
    KeepReply,
}

impl Mark {
    pub const ALL: [Self; 11] = [
        Self::Running,
        Self::Offline,
        Self::Idle,
        Self::Resumable,
        Self::Done,
        Self::Failed,
        Self::Warning,
        Self::Decision,
        Self::Review,
        Self::Shell,
        Self::KeepReply,
    ];

    pub fn symbol(self) -> &'static str {
        match self {
            Self::Running => "●",
            Self::Offline => "○",
            Self::Idle => "◌",
            Self::Resumable => "↻",
            Self::Done => "✓",
            Self::Failed => "✕",
            Self::Warning => "!",
            Self::Decision => "◆",
            Self::Review => "◐",
            Self::Shell => "▪",
            Self::KeepReply => "⚑",
        }
    }

    /// One printable ASCII character per mark, distinct from every other mark's
    /// form, for terminals whose locale is not UTF-8.
    pub fn ascii(self) -> &'static str {
        match self {
            Self::Running => "*",
            Self::Offline => "o",
            Self::Idle => ".",
            Self::Resumable => "@",
            Self::Done => "+",
            Self::Failed => "x",
            Self::Warning => "!",
            Self::Decision => "#",
            Self::Review => "%",
            Self::Shell => "$",
            Self::KeepReply => "&",
        }
    }

    /// The mark as `glyphs` draws it: [`Self::symbol`] or [`Self::ascii`].
    pub fn glyph(self, glyphs: Glyphs) -> &'static str {
        match glyphs {
            Glyphs::Unicode => self.symbol(),
            Glyphs::Ascii => self.ascii(),
        }
    }

    /// The canonical meaning registered in the design tokens.
    pub fn description(self) -> &'static str {
        match self {
            Self::Running => "running or active",
            Self::Offline => "offline or ended",
            Self::Idle => "bound to a pane, no agent running",
            Self::Resumable => "leads a resume action, never a row's state",
            Self::Done => "done",
            Self::Failed => "failed or blocked",
            Self::Warning => "warning",
            Self::Decision => "waits on your decision",
            Self::Review => "in review, waiting on someone else",
            Self::Shell => "a plain program, not an agent",
            Self::KeepReply => "keep the reply to this message",
        }
    }

    pub fn token(self) -> Token {
        match self {
            Self::Running | Self::Resumable | Self::Decision | Self::KeepReply => Token::Accent,
            Self::Done => Token::Ok,
            Self::Offline | Self::Idle | Self::Review | Self::Shell => Token::Dim,
            Self::Failed => Token::Error,
            Self::Warning => Token::Warn,
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::collections::BTreeSet;

    #[test]
    fn every_mark_has_its_own_symbol() {
        let symbols = Mark::ALL.map(Mark::symbol);
        assert_eq!(symbols.iter().collect::<BTreeSet<_>>().len(), symbols.len());
        assert_eq!(
            symbols,
            ["●", "○", "◌", "↻", "✓", "✕", "!", "◆", "◐", "▪", "⚑"]
        );
    }

    #[test]
    fn every_mark_has_its_own_single_ascii_character() {
        let ascii = Mark::ALL.map(Mark::ascii);
        assert_eq!(
            ascii,
            ["*", "o", ".", "@", "+", "x", "!", "#", "%", "$", "&"]
        );
        assert_eq!(ascii.iter().collect::<BTreeSet<_>>().len(), ascii.len());
        for mark in Mark::ALL {
            let form = mark.ascii();
            assert!(
                form.len() == 1 && form.bytes().all(|b| b.is_ascii_graphic()),
                "{mark:?}"
            );
            // Never another mark's Unicode form, so mixed output stays unambiguous.
            assert!(
                Mark::ALL
                    .iter()
                    .all(|other| other == &mark || other.symbol() != form),
                "{mark:?}"
            );
            assert_eq!(mark.glyph(Glyphs::Unicode), mark.symbol());
            assert_eq!(mark.glyph(Glyphs::Ascii), form);
        }
    }
}
