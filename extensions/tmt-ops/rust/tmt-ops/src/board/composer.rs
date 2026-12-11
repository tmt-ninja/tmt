//! Session-only editor state keyed by sender and recipient identity. Routing and
//! send admission remain in App/RowSend; a retained draft grants no permission.
use ratatui::layout::Rect;
use std::cell::{Cell, RefCell};
use std::collections::BTreeMap;
use tmt_tui::components::Editor;

use super::app::{App, Compose, Input, RowTarget};

mod chat_quotes;
pub(super) mod files;
pub(super) mod paste;
pub(super) use chat_quotes::{QuoteSource, normalized_quote};

type DraftKey = (String, String);
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(super) enum RunVisibility {
    Public,
    Private,
}

#[derive(Debug, PartialEq, Eq)]
pub(super) struct ShellDraft<'a> {
    pub visibility: RunVisibility,
    pub command: &'a str,
}

/// Ignore blank lines and indentation before the marker. Keep the script after it intact.
pub(super) fn shell_prefix(text: &str) -> Option<ShellDraft<'_>> {
    let text = text.trim_start_matches([' ', '\t', '\n', '\r']);
    let (visibility, rest) = if let Some(rest) = text
        .strip_prefix("!!")
        .or_else(|| text.strip_prefix("！！"))
    {
        (RunVisibility::Private, rest)
    } else {
        (
            RunVisibility::Public,
            text.strip_prefix('!').or_else(|| text.strip_prefix('！'))?,
        )
    };
    Some(ShellDraft {
        visibility,
        command: rest.strip_prefix(' ').unwrap_or(rest),
    })
}

/// A Talk shell paste edits the script, without adding a message fold.
pub(super) fn paste_shell(editor: &mut Editor, pasted: &str) -> Option<Result<(), &'static str>> {
    let draft = editor.as_str();
    let was_shell = shell_prefix(draft).is_some();
    if !was_shell && !(draft.trim().is_empty() && shell_prefix(pasted).is_some()) {
        return None;
    }
    // A script's line break may come as CR from tmux or an xterm-style terminal (#7446).
    let text = pasted.replace("\r\n", "\n").replace('\r', "\n");
    let selection = editor.selection();
    let candidate = format!(
        "{}{text}{}",
        &draft[..selection.start],
        &draft[selection.end..]
    );
    let command = shell_prefix(&candidate)?.command;
    if command.len() > tmt_pty_protocol::COMMAND_LIMIT {
        return Some(Err(
            "Pasted command exceeds 4,096 bytes; the draft is unchanged.",
        ));
    }
    if tmt_pty_protocol::script(command).is_none() {
        return Some(Err(
            "Paste a script without hidden or control characters; the draft is unchanged.",
        ));
    }
    let inserted = editor.insert(&text, candidate.len());
    debug_assert!(inserted, "the validated candidate bounds the edit");
    Some(Ok(()))
}

static EMPTY_QUOTES: BTreeMap<u64, QuoteSource> = BTreeMap::new();
#[derive(Clone, PartialEq, Eq)]
pub(super) struct Draft {
    text: Editor,
    inline_quotes: BTreeMap<u64, QuoteSource>,
    keep_reply: bool,
}
pub(super) struct Projection<'a> {
    pub key: Option<DraftKey>,
    pub recipient: &'a str,
    pub text: Option<&'a Editor>,
    pub inline_quotes: &'a BTreeMap<u64, QuoteSource>,
    pub keep_reply: bool,
    pub focused: bool,
}
#[derive(Clone)]
pub(super) struct SendHit {
    pub area: Rect,
    pub key: DraftKey,
}
/// Bound untrusted text before sanitizing or painting, independently of the
/// full attachment retained for submission.
pub(super) fn quote_excerpt(quote: &super::response::Quote) -> String {
    let mut chars = quote.text.chars();
    let text: String = chars.by_ref().take(120).collect();
    let mut excerpt = super::notes::sanitize(&text)
        .split_whitespace()
        .collect::<Vec<_>>()
        .join(" ");
    if chars.next().is_some() {
        excerpt.push('…');
    }
    excerpt
}
impl Draft {
    fn from_input(input: &Input) -> Self {
        Self {
            text: input.text.clone(),
            inline_quotes: input.inline_quotes.clone(),
            keep_reply: input.keep_reply,
        }
    }
}
#[derive(Default)]
pub(super) struct State {
    drafts: BTreeMap<DraftKey, Draft>,
    pending: BTreeMap<u64, (DraftKey, Draft)>,
    pub send_hit: RefCell<Option<SendHit>>,
    /// The painted `● N unread` count and the recipient it counts; clicking marks that conversation read.
    pub unread_hit: RefCell<Option<SendHit>>,
    pub unread_hover: Cell<bool>,
    pub(super) paste_hits: RefCell<Vec<paste::Hit>>,
    pub(super) paste_preview: RefCell<Option<paste::Preview>>,
    /// What is known of the files dropped in this session, and the worker that learns more.
    pub(super) files: RefCell<files::Table>,
    pub(in crate::board) probe: Option<files::Probe>,
}

impl State {
    pub(super) fn invalidate(&self) {
        *self.send_hit.borrow_mut() = None;
        *self.unread_hit.borrow_mut() = None;
        self.paste_hits.borrow_mut().clear();
        if let Some(preview) = self.paste_preview.borrow().as_ref() {
            preview.invalidate();
        }
    }
    /// Relabels the file chips over `path` in every kept draft.
    pub(super) fn relabel_drafts(&mut self, path: &str, label: &str) -> bool {
        let mut changed = false;
        for draft in self
            .drafts
            .values_mut()
            .chain(self.pending.values_mut().map(|(_, draft)| draft))
        {
            changed |= paste::relabel(&mut draft.text, &draft.inline_quotes, path, label);
        }
        changed
    }
    pub(super) fn has_drafts(&self) -> bool {
        !self.drafts.is_empty()
    }
}
impl App {
    /// Rows the composer band needs at this band width: the content-sized box,
    /// and the info line.
    pub(in crate::board) fn composer_rows(&self, band_width: u16, padded: bool) -> u16 {
        self.composer_projection().map_or(0, |projection| {
            super::input_field::rows(projection.text, band_width, padded)
        })
    }
    pub(in crate::board) fn composer_info<'a>(
        &'a self,
        projection: &Projection<'a>,
    ) -> super::input_field::Info<'a> {
        let identity = projection.key.as_ref().map(|(_, id)| id.as_str());
        let target = self.conversation_target();
        let member_header = matches!(
            target,
            Some(RowTarget::Workspace(
                super::workspace::OpsTarget::Member { .. }
            ))
        );
        super::input_field::Info {
            glyphs: self.glyphs,
            name: projection.recipient,
            focused: projection.focused,
            cut: self
                .input
                .as_ref()
                .is_some_and(|input| matches!(input.compose, Compose::Talk { .. }))
                && projection.focused
                && projection
                    .text
                    .is_some_and(|text| !text.selection().is_empty()),
            shell: self
                .input
                .as_ref()
                .is_none_or(|input| matches!(input.compose, Compose::Talk { .. }))
                .then(|| shell_prefix(projection.text?.as_str()).map(|shell| shell.visibility))
                .flatten(),
            newline: self.newline_key(),
            checklist: !self.modal_open()
                && self.ctrl_l_is_checklist()
                && self.conversation_checklist_key().is_some(),
            keep_reply: projection.keep_reply,
            keep_reply_key: if self.keep_reply_capable()
                && self.input.as_ref().is_none_or(|input| {
                    matches!(input.compose, Compose::Talk { .. })
                        && shell_prefix(input.text.as_str()).is_none()
                }) {
                self.composer_keep_reply_key()
            } else {
                None
            },
            unread: (!member_header)
                .then(|| identity.map_or_else(Default::default, |id| self.unread_count(id))),
            context: identity
                .and_then(|id| self.references.agents.get(id))
                .and_then(|agent| agent.context),
        }
    }
    pub(in crate::board) fn quote_author(&self, identity: &str) -> Option<&str> {
        self.workspace_snapshot()?
            .roster
            .members
            .get(identity)
            .map(|member| member.name.as_str())
    }
    /// The final Overview field advertises an admitted message key, retaining
    /// authored Enter even when it chooses Talk instead of the factory Reply.
    pub(in crate::board) fn composer_start(&self) -> Option<(String, crate::action::Action)> {
        use crate::action::Verb;
        let bindings = self.bindings();
        bindings
            .get("enter")
            .filter(|action| {
                !self.member_link_owns_enter()
                    && matches!(action.verb, Verb::Reply | Verb::Talk)
                    && super::view::footer::row_allows(self, action)
            })
            .map(|action| ("enter".into(), action.clone()))
            .or_else(|| {
                bindings.into_iter().find(|(key, action)| {
                    !(key == "enter" && self.member_link_owns_enter())
                        && matches!(action.verb, Verb::Reply | Verb::Talk)
                        && super::view::footer::row_allows(self, action)
                })
            })
    }
    pub(in crate::board) fn focus_composer(&mut self) -> super::app::Effect {
        let action = if matches!(self.shell.tab, super::shell::OpsTab::Agents) {
            self.composer_start()
                .map(|(_, action)| action)
                .unwrap_or_else(|| crate::action::Action::parse("reply").expect("built-in Reply"))
        } else {
            crate::action::Action::parse("talk").expect("built-in Talk")
        };
        self.perform(&action)
    }
    pub(in crate::board) fn composer_focus_hint(&self) -> String {
        let bindings = self.bindings();
        let key = bindings
            .get("enter")
            .filter(|action| action.verb == crate::action::Verb::Talk)
            .map(|_| "⏎")
            .or_else(|| {
                bindings
                    .iter()
                    .find(|(_, action)| action.verb == crate::action::Verb::Talk)
                    .map(|(key, _)| key.as_str())
            });
        key.map_or_else(|| "click to write".into(), |key| format!("{key} write"))
    }

    /// Details consumes frozen display lines; composer owns UUID admission and
    /// the attachment bounds, with no name-based recipient lookup.
    pub(in crate::board) fn quote_provenance(&self, identity: &str) -> Vec<String> {
        let Some(projection) = self
            .composer_projection()
            .filter(|projection| projection.key.as_ref().is_some_and(|key| key.1 == identity))
        else {
            return Vec::new();
        };
        let matching: Vec<_> = projection
            .text
            .into_iter()
            .flat_map(|text| {
                text.folds().iter().filter_map(|fold| {
                    let QuoteSource::Exact { key, range } =
                        projection.inline_quotes.get(&fold.id)?
                    else {
                        return None;
                    };
                    (key.lead == identity).then(|| super::response::Quote {
                        key: key.clone(),
                        range: range.clone(),
                        text: text.as_str()[fold.source.clone()].to_owned(),
                    })
                })
            })
            .collect();
        let count = matching.len();
        let mut lines: Vec<_> = matching
            .iter()
            .take(8)
            .map(|quote| {
                format!(
                    "Quote · request {} · source {} · bytes {}..{} · {}",
                    quote.key.request,
                    quote.key.lead,
                    quote.range.start,
                    quote.range.end,
                    quote_excerpt(quote)
                )
            })
            .collect();
        if count > 8 {
            lines.push(format!("{} more attached quotes", count - 8));
        }
        lines
    }

    pub(super) fn draft_identity(&self, input: &Input) -> Option<DraftKey> {
        if let Compose::AskLead { sender, to } = &input.compose {
            let view = self.view.as_ref()?;
            let lead = &view.document["squad"]["lead"];
            return (view.me.as_ref() == Some(sender) && lead["name"].as_str() == Some(to))
                .then(|| Some((view.me_id.clone()?, lead["id"].as_str()?.to_owned())))?;
        }
        let send = input.row_send.as_ref()?;
        let recipient = match &input.compose {
            Compose::Talk { .. } => match &send.target {
                RowTarget::Workspace(super::workspace::OpsTarget::Member {
                    identity_id, ..
                }) => identity_id.clone(),
                RowTarget::Member { id, .. } | RowTarget::Lead { id, .. } => id.clone(),
                _ => return None,
            },
            Compose::Annotate { .. } => send.note_recipient.as_ref()?.id.clone()?,
            _ => return None,
        };
        Some((send.sender_id.clone()?, recipient))
    }
    pub(super) fn bind_draft(&mut self) {
        let key = self
            .input
            .as_ref()
            .and_then(|input| self.draft_identity(input));
        if let Some(input) = &mut self.input {
            input.draft_key = key;
        }
    }
    pub(super) fn composer_projection(&self) -> Option<Projection<'_>> {
        let target = self.conversation_target()?;
        let row = self.target_row(&target)?;
        if let Some(input) = self
            .input
            .as_ref()
            .filter(|input| input.target() == Some(&target))
        {
            let recipient = match &input.compose {
                Compose::Talk { to } | Compose::Annotate { to, .. } => to.as_str(),
                _ => return None,
            };
            return Some(Projection {
                key: input.draft_key.clone(),
                recipient,
                text: Some(&input.text),
                inline_quotes: &input.inline_quotes,
                keep_reply: input.keep_reply,
                focused: true,
            });
        }
        if self.input.is_some() {
            return None;
        }
        let key = (
            self.view.as_ref()?.me_id.clone().unwrap_or_default(),
            row["id"].as_str()?.to_owned(),
        );
        let draft = self.composer.drafts.get(&key);
        Some(Projection {
            key: self.view.as_ref()?.me_id.as_ref().map(|_| key.clone()),
            recipient: row["name"].as_str()?,
            text: draft.map(|draft| &draft.text),
            inline_quotes: draft.map_or(&EMPTY_QUOTES, |draft| &draft.inline_quotes),
            keep_reply: draft.is_some_and(|draft| draft.keep_reply),
            focused: false,
        })
    }
    pub(super) fn remember_draft(&mut self) {
        self.composer.paste_preview.get_mut().take();
        if let Some(input) = self.input.as_mut() {
            input.retain_quote_sources();
        }
        if let Some(input) = self.input.as_ref()
            && let Some(key) = input.draft_key.clone()
        {
            if input.text.is_empty() && !input.keep_reply {
                self.composer.drafts.remove(&key);
            } else {
                self.composer.drafts.insert(key, Draft::from_input(input));
            }
        }
    }
    pub(super) fn restore_draft(&mut self) {
        let key = self
            .input
            .as_ref()
            .and_then(|input| input.draft_key.clone());
        if let Some(text) = key.and_then(|key| self.composer.drafts.get(&key))
            && let Some(input) = self
                .input
                .as_mut()
                .filter(|input| input.text.is_empty() && !input.keep_reply)
        {
            input.text = text.text.clone();
            input.inline_quotes = text.inline_quotes.clone();
            input.keep_reply = text.keep_reply;
        }
    }
    pub(super) fn remove_run_draft(&mut self, input: &Input) {
        if let Some(key) = input.draft_key.as_ref()
            && self.composer.drafts.get(key) == Some(&Draft::from_input(input))
        {
            self.composer.drafts.remove(key);
        }
    }

    pub(super) fn restore_refused_run_draft(&mut self, input: &Input) {
        if let Some(key) = input.draft_key.clone() {
            self.composer
                .drafts
                .entry(key)
                .or_insert_with(|| Draft::from_input(input));
        }
    }

    pub(super) fn sending_draft_for(&mut self, sequence: u64, input: &Input) {
        if let Some(key) = input.draft_key.clone() {
            self.composer
                .pending
                .insert(sequence, (key, Draft::from_input(input)));
        }
    }

    #[cfg(test)]
    fn sending_draft(&mut self, input: &Input) {
        self.sending_draft_for(0, input);
    }

    #[cfg(test)]
    pub(super) fn finish_draft(&mut self, success: bool) {
        assert!(self.composer.pending.len() <= 1);
        if let Some(sequence) = self.composer.pending.keys().next().copied() {
            self.finish_draft_for(sequence, success);
        }
    }

    pub(super) fn finish_draft_for(&mut self, sequence: u64, success: bool) {
        if let Some((key, sent)) = self.composer.pending.remove(&sequence) {
            if success {
                if self.composer.drafts.get(&key) == Some(&sent) {
                    self.composer.drafts.remove(&key);
                }
            } else {
                if let Some(input) = self.input.as_mut().filter(|input| {
                    input.draft_key.as_ref() == Some(&key)
                        && input.text.is_empty()
                        && !input.keep_reply
                }) {
                    input.text = sent.text.clone();
                    input.inline_quotes = sent.inline_quotes.clone();
                    input.keep_reply = sent.keep_reply;
                }
                self.composer.drafts.entry(key).or_insert(sent);
            }
        }
    }
}

#[cfg(test)]
pub(in crate::board) mod tests;
