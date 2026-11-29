//! Held room and conversation summaries, with conversation drafts read and written on the lane.
//! The board keeps only what it paints; the admitted checklist service stays the one owner of the items.
use crate::checklist::{Applied, Code, Error, Preview, model::Id};
use std::{
    collections::{BTreeMap, BTreeSet},
    time::{Duration, Instant},
};

pub(in crate::board) mod activity;
mod draft;
mod summary;
pub(in crate::board) use summary::{Counts, Summary, open_item};
#[cfg(test)]
use summary::Total;
pub(in crate::board) mod overlay;
mod page;
mod rows;
mod surface;
mod work;

pub(in crate::board) use draft::{Draft, NoteKind, Seed};
pub(in crate::board) use work::{Write, complete};

/// How long a read stays current while its conversation is on screen: an agent can edit the
/// same list through the CLI, so the summary follows without a per-frame read.
const FRESH: Duration = Duration::from_secs(5);
/// A failed read is asked again later, not on every turn of the loop.
const RETRY: Duration = Duration::from_secs(30);
const BACKGROUND: Duration = Duration::from_secs(60);

/// Which list in a room the board reads. Conversation drafts never become room writes.
#[derive(Debug, Clone, PartialEq, Eq, PartialOrd, Ord)]
pub(in crate::board) enum Subject {
    Room,
    Conversation(String),
}

/// A room or conversation list, keyed only by canonical UUIDs.
#[derive(Debug, Clone, PartialEq, Eq, PartialOrd, Ord)]
pub(in crate::board) struct Key {
    pub room: String,
    pub subject: Subject,
}

impl Key {
    fn parts(target: &super::workspace::OpsTarget) -> Option<(&str, Option<&str>)> {
        match target {
            super::workspace::OpsTarget::Squad(room) => Some((room, None)),
            super::workspace::OpsTarget::Member {
                room_id: Some(room),
                identity_id,
            } => Some((room, Some(identity_id))),
            _ => None,
        }
    }

    /// A member of a squad has a list in its room; a member of the Common pool has no room.
    pub fn of(target: &super::workspace::OpsTarget) -> Option<Self> {
        let (room, member) = Self::parts(target)?;
        Some(Self {
            room: room.into(),
            subject: Subject::Conversation(member?.into()),
        })
    }

    pub fn room(room: impl Into<String>) -> Self {
        Self {
            room: room.into(),
            subject: Subject::Room,
        }
    }

    pub fn list(target: &super::workspace::OpsTarget) -> Option<Self> {
        let (room, member) = Self::parts(target)?;
        Some(Self {
            room: room.into(),
            subject: member.map_or(Subject::Room, |member| Subject::Conversation(member.into())),
        })
    }

    pub fn member(&self) -> Option<&str> {
        match &self.subject {
            Subject::Room => None,
            Subject::Conversation(member) => Some(member),
        }
    }
}

/// A list read or a conversation write; the room modal retains its own write owner.
#[derive(Debug, Clone, PartialEq, Eq)]
enum Work {
    Read { after: u64 },
    Counts,
    Write(Write),
}

/// One job for the lane.
#[derive(Debug, Clone, PartialEq, Eq)]
pub(in crate::board) struct Task {
    key: Key,
    work: Work,
    /// The list generation a read began at; a write in between makes its answer stale.
    epoch: u64,
}

impl Task {
    pub(super) fn read_only(&self) -> bool {
        matches!(self.work, Work::Read { .. } | Work::Counts)
    }
}

#[derive(Debug)]
enum Outcome {
    Read {
        preview: Result<Preview, String>,
        activity: activity::Read,
    },
    Counts(Result<Counts, String>),
    Write(Result<Applied, Error>),
}

#[derive(Debug)]
pub(in crate::board) struct Completed {
    key: Key,
    epoch: u64,
    outcome: Outcome,
}

/// How a write ended, for the overlay that asked for it.
#[derive(Debug)]
pub(in crate::board) struct Written {
    pub key: Key,
    /// The item the write added or changed.
    pub item: Option<Id>,
    pub result: Result<(), Error>,
}

struct Entry {
    summary: Summary,
    activity: activity::Held,
    /// The last admitted list, for the overlay; the summary derives from it.
    preview: Option<Preview>,
    /// When the read in flight began, or the last one ended.
    at: Instant,
    preview_at: Option<Instant>,
    /// Bumped by every write, so that a read begun before it cannot overwrite what it changed.
    epoch: u64,
    /// A write is on the lane; the next one waits for its answer.
    writing: bool,
}

pub(in crate::board) const ASK_TEXT: &str = "Please review and update your checklist. You may complete any item, including those added by others, and add new items. In your reply, list what you changed.";

#[derive(Debug, Clone)]
pub(super) enum AskState {
    Sending { sender: String },
    Waiting { sender: String, request: String },
    Updated { at_ms: u64 },
}

/// A board built without a lane (a test, a preview) reads nothing; the running board is
/// started with [`State::enable`].
#[derive(Default)]
pub(in crate::board) struct State {
    reading: bool,
    lists: BTreeMap<Key, Entry>,
    /// One quiet read owns the lane admission, including when selection changes.
    read: Option<Key>,
    /// The earliest background retry, so idle loop turns do not rescan the roster.
    background_at: Option<Instant>,
    /// Global admitted lists, independent of search and the viewport.
    scope: Option<BTreeSet<Key>>,
    #[cfg(test)]
    total: Option<Total>,
    /// An unsent form outlives the overlay that showed it.
    drafts: BTreeMap<Key, Draft>,
    asks: BTreeMap<String, AskState>,
}

impl State {
    pub(in crate::board) fn ask_finished(
        &mut self,
        recipient: &str,
        outcome: &Result<crate::send::Accepted, crate::core::SquadError>,
    ) {
        let Some(AskState::Sending { sender }) = self.asks.remove(recipient) else {
            return;
        };
        if let Ok(accepted) = outcome
            && accepted.disposition != crate::send::Disposition::Uncertain
        {
            self.asks.insert(
                recipient.into(),
                AskState::Waiting {
                    sender,
                    request: accepted.request.clone(),
                },
            );
        }
    }

    pub(in crate::board) fn awaiting_ask(&self, sender: &str, recipient: &str) -> bool {
        matches!(self.asks.get(recipient), Some(AskState::Waiting { sender: expected, .. }) if expected == sender)
    }

    pub(in crate::board) fn observe_ask_finals(
        &mut self,
        sender: &str,
        recipient: &str,
        replies: &[serde_json::Value],
    ) {
        let Some(AskState::Waiting {
            sender: expected,
            request,
        }) = self.asks.get(recipient)
        else {
            return;
        };
        if expected != sender {
            return;
        }
        let Some(at_ms) = replies
            .iter()
            .find(|reply| {
                reply["recipientId"].as_str() == Some(recipient)
                    && reply["requestId"].as_str() == Some(request.as_str())
                    && reply["response"].as_str().is_some()
            })
            .and_then(|reply| reply["submittedAtMs"].as_u64())
        else {
            return;
        };
        self.asks
            .insert(recipient.into(), AskState::Updated { at_ms });
    }

    pub(super) fn ask_caption(&self, recipient: &str, name: &str, now_ms: u64) -> String {
        match self.asks.get(recipient) {
            None => format!("U  Ask {name} to update"),
            Some(AskState::Sending { .. }) => "Sending…".into(),
            Some(AskState::Waiting { .. }) => "◆ asked · waiting".into(),
            Some(AskState::Updated { at_ms }) => {
                format!("✓ updated {} ago", crate::requests::age(now_ms, *at_ms))
            }
        }
    }

    /// Unchanged rosters compare borrowed UUIDs without rebuilding the admission inventory.
    pub fn observe_roster<'a>(
        &mut self,
        targets: impl Iterator<Item = &'a super::workspace::OpsTarget> + Clone,
    ) {
        let admitted: BTreeSet<_> = targets.clone().filter_map(Key::parts).collect();
        if self.scope.as_ref().is_some_and(|scope| {
            scope.len() == admitted.len()
                && scope
                    .iter()
                    .zip(&admitted)
                    .all(|(key, (room, member))| key.room == *room && key.member() == *member)
        }) {
            return;
        }
        self.reconcile(targets.filter_map(Key::list));
    }

    pub fn enable(&mut self) {
        self.reading = true;
    }

    pub fn reconcile(&mut self, keys: impl Iterator<Item = Key>) {
        let scope: BTreeSet<_> = keys.collect();
        if self.scope.as_ref() == Some(&scope) {
            return;
        }
        self.lists.retain(|key, entry| {
            scope.contains(key)
                || entry.writing
                || self.read.as_ref() == Some(key)
                || self.drafts.contains_key(key)
        });
        self.scope = Some(scope);
        self.background_at = None;
        #[cfg(test)]
        self.recount();
    }

    #[cfg(test)]
    fn recount(&mut self) {
        let mut total = Total::default();
        let keys: Box<dyn Iterator<Item = &Key> + '_> = match &self.scope {
            Some(keys) => Box::new(keys.iter()),
            None if self.lists.is_empty() => {
                self.total = None;
                return;
            }
            None => Box::new(self.lists.keys()),
        };
        for key in keys {
            total.observe(self.summary(key));
        }
        self.total = Some(total);
    }

    #[cfg(test)]
    pub fn total_label(&self) -> String {
        self.total.map_or_else(|| "… todo".into(), Total::label)
    }

    pub fn row_label(&self, target: &super::workspace::OpsTarget) -> Option<String> {
        let key = Key::list(target)?;
        match self.summary(&key) {
            Some(Summary::Counts(counts)) => (counts.todo > 0).then(|| {
                format!(
                    "{}{} todo",
                    if key.member().is_none() { "○ " } else { "" },
                    counts.todo
                )
            }),
            None | Some(Summary::Pending | Summary::Unavailable(_)) => None,
        }
    }

    pub fn room_label(&self, room: &str) -> String {
        match self.summary(&Key::room(room)) {
            Some(Summary::Counts(counts)) => format!("Checklist · {} todo", counts.todo),
            _ => "Checklist".into(),
        }
    }

    #[cfg(test)]
    pub fn reading() -> Self {
        Self {
            reading: true,
            ..Self::default()
        }
    }

    /// The read the conversation on screen needs now, if any: the first one, then one per
    /// [`FRESH`] while it stays on screen (a failure waits [`RETRY`]).
    pub fn offer(&mut self, shown: Option<&Key>, now: Instant) -> Option<Task> {
        let key = shown.filter(|_| self.reading)?;
        if self.read.is_some() {
            return None;
        }
        let epoch = match self.lists.get_mut(key) {
            Some(entry) if entry.writing => return None,
            Some(entry) => {
                let wait = if matches!(entry.summary, Summary::Unavailable(_)) {
                    RETRY
                } else {
                    FRESH
                };
                let current = key.member().is_none() || entry.preview_at.is_some();
                let at = if key.member().is_none() {
                    entry.at
                } else {
                    entry.preview_at.unwrap_or(entry.at)
                };
                if (current || matches!(entry.summary, Summary::Unavailable(_)))
                    && now.duration_since(at) < wait
                {
                    return None;
                }
                entry.at = now;
                entry.epoch
            }
            None => {
                self.lists.insert(
                    key.clone(),
                    Entry {
                        summary: Summary::Pending,
                        activity: activity::Held::default(),
                        preview: None,
                        at: now,
                        preview_at: None,
                        epoch: 0,
                        writing: false,
                    },
                );
                0
            }
        };
        self.read = Some(key.clone());
        #[cfg(test)]
        self.recount();
        Some(Task {
            key: key.clone(),
            work: if key.member().is_some() {
                Work::Read {
                    after: self.lists[key].activity.cursor(),
                }
            } else {
                Work::Counts
            },
            epoch,
        })
    }

    /// Selected reads are offered first; a background turn admits just one due list.
    pub fn offer_background(&mut self, shown: Option<&Key>, now: Instant) -> Option<Task> {
        if !self.reading || self.read.is_some() || self.background_at.is_some_and(|at| now < at) {
            return None;
        }
        let candidate = self
            .scope
            .as_ref()?
            .iter()
            .filter(|key| {
                Some(*key) != shown && self.lists.get(*key).is_none_or(|entry| !entry.writing)
            })
            .map(|key| (self.lists.get(key).map(|entry| entry.at), key))
            .min_by_key(|(at, _)| *at);
        let Some((at, key)) = candidate else {
            self.background_at = Some(now + BACKGROUND);
            return None;
        };
        if let Some(at) = at.filter(|at| now.duration_since(*at) < BACKGROUND) {
            self.background_at = Some(at + BACKGROUND);
            return None;
        }
        let key = key.clone();
        let entry = self.lists.entry(key.clone()).or_insert_with(|| Entry {
            summary: Summary::Pending,
            activity: activity::Held::default(),
            preview: None,
            at: now,
            preview_at: None,
            epoch: 0,
            writing: false,
        });
        entry.at = now;
        let epoch = entry.epoch;
        self.read = Some(key.clone());
        Some(Task {
            key,
            work: Work::Counts,
            epoch,
        })
    }

    /// The write for the lane, or None while the list is unread or another write is on it.
    pub fn write(&mut self, key: &Key, write: Write) -> Option<Task> {
        key.member()?;
        let entry = self.lists.get_mut(key).filter(|entry| !entry.writing)?;
        entry.writing = true;
        Some(Task {
            key: key.clone(),
            work: Work::Write(write),
            epoch: entry.epoch,
        })
    }

    pub fn finished(&mut self, completed: Completed, now: Instant) -> Option<Written> {
        self.background_at = None;
        let written = self.adopt(completed, now);
        if let Some(scope) = &self.scope {
            self.lists.retain(|key, entry| {
                scope.contains(key)
                    || entry.writing
                    || self.read.as_ref() == Some(key)
                    || self.drafts.contains_key(key)
            });
        }
        #[cfg(test)]
        self.recount();
        written
    }

    /// An admitted room-modal observation supersedes any earlier quiet count read.
    pub fn observe_room(&mut self, current: &crate::checklist::Current, now: Instant) {
        if current.member.is_some() {
            return;
        }
        let key = Key::room(current.room.id.as_str());
        let entry = self.lists.entry(key).or_insert_with(|| Entry {
            summary: Summary::Pending,
            activity: activity::Held::default(),
            preview: None,
            at: now,
            preview_at: None,
            epoch: 0,
            writing: false,
        });
        entry.epoch += 1;
        entry.at = now;
        entry.summary = Summary::Counts(Counts::of(&current.items));
        self.background_at = None;
        #[cfg(test)]
        self.recount();
    }

    fn adopt(&mut self, completed: Completed, now: Instant) -> Option<Written> {
        if matches!(completed.outcome, Outcome::Read { .. } | Outcome::Counts(_))
            && self.read.as_ref() == Some(&completed.key)
        {
            self.read = None;
        }
        let entry = self.lists.get_mut(&completed.key)?;
        match completed.outcome {
            Outcome::Read {
                preview: result,
                activity,
            } => {
                entry.at = now;
                entry.preview_at = Some(now);
                if completed.epoch != entry.epoch {
                    return None;
                }
                entry.activity.adopt(activity);
                match result {
                    Ok(preview) => {
                        entry.summary = Summary::Counts(Counts::of(&preview.current.items));
                        entry.preview = Some(preview);
                        entry.preview_at = Some(now);
                    }
                    // A list already shown stays on a failed refresh; only a first read reports it.
                    Err(error) if matches!(entry.summary, Summary::Pending) => {
                        entry.summary = Summary::Unavailable(error)
                    }
                    Err(_) => {}
                }
                entry.activity.present(entry.preview.as_ref());
                None
            }
            Outcome::Counts(result) => {
                entry.at = now;
                if completed.epoch != entry.epoch {
                    return None;
                }
                match result {
                    Ok(counts) => entry.summary = Summary::Counts(counts),
                    Err(error) if matches!(entry.summary, Summary::Pending) => {
                        entry.summary = Summary::Unavailable(error);
                    }
                    Err(_) => {}
                }
                None
            }
            Outcome::Write(result) => {
                entry.writing = false;
                entry.epoch += 1;
                let draft = self.drafts.get_mut(&completed.key);
                match result {
                    Ok(applied) => {
                        entry.adopt(applied.current);
                        entry.at = now;
                        entry.preview_at = Some(now);
                        // A draft the write carried is sent.
                        if draft.is_some_and(|draft| draft.sent()) {
                            self.drafts.remove(&completed.key);
                        }
                        Some(Written {
                            key: completed.key,
                            item: applied.item_id,
                            result: Ok(()),
                        })
                    }
                    Err(error) => {
                        if let Some(current) = &error.current {
                            entry.adopt((**current).clone());
                        }
                        // The draft stays, aimed at the item as it is now.
                        if let Some(draft) = draft.filter(|draft| draft.sent()) {
                            draft.rejected(entry.preview.as_ref());
                        }
                        // After a conflict or an unknown outcome the list is read again now.
                        if matches!(error.code, Code::OutcomeUnknown | Code::Conflict) {
                            entry.at = now.checked_sub(FRESH).unwrap_or(now);
                        }
                        Some(Written {
                            key: completed.key,
                            item: None,
                            result: Err(error),
                        })
                    }
                }
            }
        }
    }

    pub fn summary(&self, key: &Key) -> Option<&Summary> {
        self.lists.get(key).map(|entry| &entry.summary)
    }

    /// The last admitted list for this conversation.
    pub fn preview(&self, key: &Key) -> Option<&Preview> {
        self.lists.get(key)?.preview.as_ref()
    }

    pub fn activity(&self, key: &Key) -> Option<&std::sync::Arc<activity::Snapshot>> {
        self.lists.get(key)?.activity.snapshot.as_ref()
    }

    pub fn writing(&self, key: &Key) -> bool {
        self.lists.get(key).is_some_and(|entry| entry.writing)
    }

    /// How many unsent or unacknowledged drafts are kept.
    #[cfg(test)]
    pub fn draft_count(&self) -> usize {
        self.drafts.len()
    }
    pub fn draft(&self, key: &Key) -> Option<&Draft> {
        self.drafts.get(key)
    }

    pub fn draft_mut(&mut self, key: &Key) -> Option<&mut Draft> {
        self.drafts.get_mut(key)
    }

    pub fn keep(&mut self, key: &Key, draft: Draft) {
        self.drafts.insert(key.clone(), draft);
    }

    pub fn drop_draft(&mut self, key: &Key) {
        self.drafts.remove(key);
    }
}

impl Entry {
    /// Takes the list a write answered with, and counts it.
    fn adopt(&mut self, current: crate::checklist::Current) {
        self.summary = Summary::Counts(Counts::of(&current.items));
        if let Some(preview) = &mut self.preview {
            preview.current = current;
        }
        self.activity.present(self.preview.as_ref());
    }
}

/// The Talk/Measure row's chip (#5992): the open todo count, or the read state; the effective
/// key is drawn as a keycap before it.
pub(in crate::board) fn chip(summary: Option<&Summary>) -> String {
    match summary {
        // Short enough for the tab row; the list itself says why.
        Some(Summary::Unavailable(_)) => "✗ Checklist".into(),
        Some(Summary::Counts(counts)) if counts.todo > 0 => format!("Checklist {}", counts.todo),
        _ => "Checklist".into(),
    }
}

#[cfg(test)]
pub(in crate::board) mod tests;

/// The reference sent in chat and quoted from the Checklist page.
pub(super) fn reference_text(
    current: &crate::checklist::Current,
    item: &crate::checklist::ItemView,
) -> String {
    let id = short_reference_id(current, item);
    format!(
        "#{} ({id})",
        super::notes::single_line(&item.item.content.title)
    )
}

pub(super) fn short_reference_id<'a>(
    current: &crate::checklist::Current,
    item: &'a crate::checklist::ItemView,
) -> &'a str {
    item.item
        .id
        .short_in(current.items.iter().map(|view| &view.item.id))
}

impl super::app::App {
    pub(super) fn checklist_item_reference(
        &self,
        prefix: &str,
    ) -> Option<(Key, &crate::checklist::ItemView)> {
        let key = self.conversation_checklist_key()?;
        let mut matches = self
            .notes
            .preview(&key)?
            .current
            .items
            .iter()
            .filter(|view| view.item.id.as_str().starts_with(prefix));
        let item = matches.next()?;
        (!item.item.archived && matches.next().is_none()).then_some((key, item))
    }

    /// A retained editor can outlive the selected row. Never borrow another member's list.
    pub(super) fn checklist_reference_key(&self) -> Option<Key> {
        let input = self.input.as_ref()?;
        if !matches!(input.compose, super::app::Compose::Talk { .. })
            || input.target() != self.conversation_target().as_ref()
        {
            return None;
        }
        self.conversation_checklist_key()
    }
}
