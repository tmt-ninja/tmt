//! The owner list's display-only page summary: how many comments a page holds, how many
//! items await the owner, and who created it. The values come from the owner fold, which is
//! too slow for a list read, so a serve-process cache holds them: a read replies with what is
//! fresh and schedules a background drain of every page that is not, newest first (contract:
//! Page summary).
//! Summaries are not signed or stored. The same background fold also fills owner-local work labels.
use crate::{
    Result, decoder, discussion, export::conversations::Conversations, page, page::save::Source,
};
use serde_json::{Value, json};
use std::{
    collections::{BTreeMap, HashMap, HashSet},
    sync::{
        Arc, Mutex,
        atomic::{AtomicBool, Ordering},
    },
};

/// Stale pages the drain takes before it reads the catalog again, so a page that changed meanwhile
/// is served next; the worker folds them one at a time.
pub const REFRESH_PAGES: usize = 8;
/// The browser's answer to a question is an ordinary comment that starts this way; it is not a
/// comment about the page, so the count leaves it out.
const ANSWER_PREFIX: &str = "Answer to \u{201c}";

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Summary {
    /// Non-deleted comments in the page's annotation threads, open and resolved, agent replies
    /// included; Chat messages, status actions and question answers excluded.
    pub comments: u32,
    /// At least one reading, answer block or review needs the reader.
    pub waiting: bool,
    /// Pending readings, answer groups and reviews, deduplicated by target ID.
    pub needs_you: u32,
    /// The creator label, or the original-author display label on a legacy page.
    pub author: Option<String>,
    /// The page's icon (#6997), one emoji, as `meta.icon` holds it.
    pub icon: Option<String>,
    /// Checked and all to-dos (#6997): a page of blocks' to-do blocks, an HTML page's saved task
    /// checkboxes. Counted from the page alone; nothing an agent writes is a count.
    pub todo_count: Option<(u32, u32)>,
    /// The page's own state and sub-pages; `None` for a shell. It stays out of `json()`: the list
    /// read resolves progress across pages (`work_links::Graph`).
    pub work: Option<Box<crate::work_index::PageWork>>,
}
impl Summary {
    pub fn json(&self) -> Value {
        let mut summary =
            json!({"comments": self.comments, "waiting": self.waiting, "needsYou": self.needs_you});
        if let Some(author) = &self.author {
            summary["author"] = json!(author);
        }
        if let Some(icon) = &self.icon {
            summary["icon"] = json!(icon);
        }
        if let Some((done, total)) = self.todo_count.filter(|(_, total)| *total > 0) {
            summary["todoCount"] = json!({"done": done, "total": total});
        }
        summary
    }
}

/// Comment counting, pure over projected conversations; pending state has one owner in
/// `summary_pending`. An annotation thread is
/// one that is not deleted and is anchored; the Chat thread has no anchor.
fn count(conversations: &Conversations, meta: &Value, needs_you: u32) -> Summary {
    let creator = crate::question_registry::creator_agent(meta);
    let author = creator
        .as_ref()
        .and_then(|creator| creator["name"].as_str())
        .or_else(|| meta["originalAuthor"].as_str());
    let mut comments = 0u32;
    for thread in conversations
        .threads
        .iter()
        .filter(|thread| !thread.deleted)
    {
        if thread.anchor.is_some() {
            let own = thread
                .comments
                .iter()
                .filter(|comment| !comment.deleted && !comment.body.starts_with(ANSWER_PREFIX))
                .count();
            comments = comments.saturating_add(u32::try_from(own).unwrap_or(u32::MAX));
        }
    }
    Summary {
        comments,
        needs_you,
        waiting: needs_you > 0,
        author: author
            .filter(|label| decoder::valid_publisher_agent(label))
            .map(str::to_owned),
        icon: None,
        todo_count: None,
        work: None,
    }
}

/// The count, reading descriptors and passages are one projection and share one cache fingerprint.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct SummaryProjection {
    pub summary: Summary,
    /// Verified answer references selected as current or historical, at most two per registration.
    pub answer_bindings: Vec<(String, String, Option<String>, Option<String>)>,
    pub readings: Vec<crate::summary_readings::ReadingDescriptor>,
    /// The pending items by rank, at most [`crate::limits::NEEDS_PASSAGES`].
    pub needs: Vec<crate::summary_passages::Need>,
    /// The owner Work catalog's question-only display data for this same fingerprint.
    pub waiting_question: Option<WaitingQuestion>,
    /// The page's newest comment, when it has one.
    pub latest: Option<crate::summary_passages::Latest>,
    /// Explicit PR links from admitted page content; absent if extraction could not complete.
    pub pr_links: Option<Vec<crate::work_facts::PullLink>>,
    /// Checked and total visible structured to-dos; absent for an HTML page.
    pub todo_counts: Option<(usize, usize)>,
    /// The page's visible to-dos in page order, at most [`crate::limits::WORK_TODOS`], each a work
    /// item for the Work home list (#6474). Empty for an HTML or read-only page.
    pub todo_items: Vec<TodoItem>,
    /// The page's sections (#6619), at most [`crate::sections::SECTIONS`], and whether more were
    /// left out. Empty for an HTML or read-only page.
    pub sections: Vec<crate::sections::Section>,
    pub sections_omitted: bool,
}

/// The oldest dated prompt, or the first prompt in projection order when dates are unknown.
#[derive(Clone, Debug, PartialEq, Eq, serde::Serialize)]
#[serde(rename_all = "camelCase")]
pub struct WaitingQuestion {
    pub count: usize,
    pub prompt: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub asker: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub asked_at_ms: Option<u64>,
}

fn waiting_question(
    ids: &[String],
    questions: &[Value],
    forms: &std::collections::BTreeMap<String, crate::question_registry::form::Form>,
    report: &crate::page_check::Report,
) -> Option<WaitingQuestion> {
    let (id, entry, asked_at_ms) = ids
        .iter()
        .map(|id| {
            let entry = questions
                .iter()
                .find(|question| question["id"] == id.as_str());
            let asked_at_ms = entry
                .and_then(|question| question.pointer("/attribution/timeMs"))
                .and_then(|value| crate::closed::integer(value).ok())
                .filter(|time| *time > 0);
            (id, entry, asked_at_ms)
        })
        .min_by_key(|(_, _, time)| time.unwrap_or(u64::MAX))?;
    let prompt = forms
        .get(id)
        .map(crate::question_registry::form::Form::prompt)
        .or_else(|| entry.and_then(|question| question["title"].as_str()))
        .or_else(|| {
            report
                .questions
                .iter()
                .find(|question| &question.id == id)
                .map(|question| question.title.as_str())
        })
        .unwrap_or(id);
    let prompt = crate::summary_passages::excerpt(prompt, crate::limits::QUESTION_TITLE_POINTS);
    let asker = entry
        .and_then(|question| question.pointer("/agent/name"))
        .and_then(Value::as_str)
        .map(|name| crate::summary_passages::excerpt(name, crate::limits::QUESTION_AGENT_POINTS))
        .filter(|name| !name.is_empty());
    Some(WaitingQuestion {
        count: ids.len(),
        asker,
        prompt: if prompt.is_empty() {
            id.clone()
        } else {
            prompt
        },
        asked_at_ms,
    })
}

/// One to-do as a work item: display text only, never authority.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct TodoItem {
    pub id: String,
    /// The to-do's text, cut at [`crate::limits::WORK_TODO_TEXT`] bytes on a character boundary.
    pub text: String,
    pub checked: bool,
    pub assignee: Option<String>,
    pub due: Option<String>,
    /// The state of the Ask this to-do came from, linked by the block's `thread` prop (#6594):
    /// `sent`, `needs-you` (answered, its thread still open) or `answered` (answered, its thread
    /// resolved). `None` for a to-do no Ask made. Display only, owner-local.
    pub ask: Option<&'static str>,
}

/// The Ask state of the thread a to-do names (see [`TodoItem::ask`]).
fn todo_ask(conversations: &Conversations, thread: &str) -> Option<&'static str> {
    let asks: Vec<_> = conversations
        .asks
        .iter()
        .filter(|ask| ask.thread == thread)
        .collect();
    if asks.is_empty() {
        return None;
    }
    if !asks.iter().any(|ask| ask.reply.is_some()) {
        return Some("sent");
    }
    let resolved = conversations
        .threads
        .iter()
        .any(|value| value.id == thread && !value.deleted && value.resolved);
    Some(if resolved { "answered" } else { "needs-you" })
}

#[cfg(test)]
impl From<Summary> for SummaryProjection {
    fn from(summary: Summary) -> Self {
        Self {
            summary,
            readings: Vec::new(),
            answer_bindings: Vec::new(),
            needs: Vec::new(),
            waiting_question: None,
            latest: None,
            pr_links: None,
            todo_counts: None,
            todo_items: Vec::new(),
            sections: Vec::new(),
            sections_omitted: false,
        }
    }
}

pub enum CachedDetails {
    Pending,
    Unavailable,
    Ready(Box<SummaryProjection>),
}

/// Numeric callers use the same complete fold; there is no second reading-state owner.
pub fn summarize(source: &mut Source, page: &str) -> Result<Summary> {
    summarize_details(source, page).map(|projection| projection.summary)
}

/// One page through the owner fold: the same snapshot and materialize path `threads` reads.
pub fn summarize_details(source: &mut Source, page: &str) -> Result<SummaryProjection> {
    fold_details(source, page).map(|(projection, _, _)| projection)
}

/// [`summarize_details`] and the page's verified title, which the same fold already holds: `Some`
/// only for an active page, since an archived or deleted one keeps no local title.
/// `text` cut to at most `max` bytes on a character boundary.
fn cut(text: &str, max: usize) -> String {
    let mut end = text.len().min(max);
    while !text.is_char_boundary(end) {
        end -= 1;
    }
    text[..end].to_owned()
}

fn fold_details(
    source: &mut Source,
    page: &str,
) -> Result<(SummaryProjection, Option<String>, Vec<String>)> {
    let owner = source.keyring.owner_public();
    let space = &source.keyring.space_id;
    let fingerprint = source
        .store
        .owner_read(space, &owner, |tx| tx.page_fingerprint(page))?;
    let snapshot = page::snapshot(&source.store, &source.keyring, page, false)?;
    let active = snapshot.authority.policy.writable();
    let folded = snapshot.materialize(&source.keyring, page, &mut source.decoder)?;
    let conversations = discussion::project(&source.keyring, page, &snapshot, &folded);
    let (report, anchors) = crate::page_check::summary(&folded.source, &conversations.threads)
        .map_err(std::io::Error::other)?;
    let forms = if folded.blocks.is_some() {
        crate::question_registry::form::Form::page_forms(&folded.source, folded.blocks.as_ref())
    } else {
        report
            .questions
            .iter()
            .map(|question| {
                (
                    question.id.clone(),
                    crate::question_registry::form::Form::from(question),
                )
            })
            .collect()
    };
    let mut bindings = source
        .store
        .owner_read(space, &owner, |tx| tx.answer_forms(page))?;
    let mut missing = crate::question_registry::form::AnswerForms::new();
    for comment in conversations
        .threads
        .iter()
        .filter(|thread| !thread.deleted)
        .flat_map(|thread| &thread.comments)
    {
        if let Some(id) = &comment.question_id
            && !comment.deleted
            && folded.status_writers.contains(&comment.writer)
        {
            let key = (comment.writer.clone(), comment.id.clone());
            if !bindings.contains_key(&key) {
                missing.insert(key, forms.get(id).cloned());
            }
        }
    }
    if !missing.is_empty() && source.layout.running()? {
        let mut writer = crate::store::Store::write_existing(&source.layout)?;
        bindings = writer.project_transaction(space, &owner, |tx| {
            tx.bind_answer_forms(
                page,
                fingerprint.as_deref().ok_or(page::Fault::Missing)?,
                &missing,
            )?;
            tx.answer_forms(page)
        })?;
    }
    let questions = crate::question_registry::answers::project(
        folded.meta.get("questions").unwrap_or(&json!([])),
        &conversations,
        &folded.status_writers,
        &forms,
        &bindings,
    )
    .map_err(|_| page::Fault::Invalid)?;
    let crate::summary_pending::Pending {
        items: pending,
        open_questions,
    } = crate::summary_pending::items(
        &report,
        &anchors,
        &conversations,
        &folded.status_writers,
        folded.meta.get("questions").map(|_| questions.as_slice()),
    );
    if pending.len() > crate::limits::NEEDS_YOU_ITEMS {
        return Err(std::io::Error::other("summary item budget").into());
    }
    let readings = crate::summary_readings::descriptors(&report, &anchors, &pending);
    if readings.len() > crate::limits::READING_PAGE {
        return Err(std::io::Error::other("summary reading budget").into());
    }
    let mut summary = count(&conversations, &folded.meta, u32::try_from(pending.len())?);
    summary.work = crate::work_index::page_work(&folded.meta).map(Box::new);
    summary.icon = folded
        .meta
        .get("icon")
        .filter(|icon| crate::page_state::valid_icon(icon))
        .and_then(Value::as_str)
        .map(str::to_owned);
    let title = active.then(|| folded.title.clone());
    let pr_links = if active {
        crate::work_facts::page_links(&folded.source, folded.blocks.as_ref())
    } else {
        None
    };
    let todo_counts = folded
        .blocks
        .as_ref()
        .and_then(Value::as_object)
        .map(|blocks| {
            let todos: Vec<_> = blocks
                .values()
                .filter(|block| block["type"] == "todo" && block.get("deleted").is_none())
                .collect();
            (
                todos
                    .iter()
                    .filter(|block| block["props"]["checked"] == true)
                    .count(),
                todos.len(),
            )
        })
        .or_else(|| folded.blocks.is_none().then_some((0, 0)));
    summary.todo_count = match (todo_counts, folded.blocks.is_none()) {
        (Some((done, total)), false) => Some((done, total)),
        (_, true) => crate::sections::html_todo_count(&folded.source),
        _ => None,
    }
    .map(|(done, total)| {
        (
            u32::try_from(done).unwrap_or(u32::MAX),
            u32::try_from(total).unwrap_or(u32::MAX),
        )
    });
    let todos = if active {
        crate::page::todo_ids(folded.blocks.as_ref())
    } else {
        Vec::new()
    };
    // The questions still waiting are the pending answers, on a page of blocks as on an HTML page.
    let open: std::collections::BTreeSet<&str> = pending
        .iter()
        .filter(|item| item.kind == "answer")
        .map(|item| item.id.as_str())
        .collect();
    let (sections, sections_omitted) = if !active {
        (Vec::new(), false)
    } else if folded.blocks.is_some() {
        crate::sections::sections(folded.blocks.as_ref(), &open)
    } else {
        crate::sections::html_sections(&folded.source, &open)
    };
    let todo_items = todos
        .iter()
        .filter_map(|id| {
            let block = folded.blocks.as_ref()?.get(id)?;
            if block.get("deleted").is_some() {
                return None;
            }
            let text = block
                .pointer("/text/s")
                .and_then(Value::as_str)
                .unwrap_or_default();
            Some(TodoItem {
                id: id.clone(),
                text: cut(text, crate::limits::WORK_TODO_TEXT),
                checked: block["props"]["checked"] == true,
                due: block["props"]["due"].as_str().map(str::to_owned),
                assignee: block["props"]["assignee"]
                    .as_str()
                    .filter(|name| !name.is_empty())
                    .map(str::to_owned),
                ask: block["props"]["thread"]
                    .as_str()
                    .filter(|thread| !thread.is_empty())
                    .and_then(|thread| todo_ask(&conversations, thread)),
            })
        })
        .take(crate::limits::WORK_TODOS)
        .collect();
    Ok((
        SummaryProjection {
            summary,
            answer_bindings: questions
                .iter()
                .flat_map(|question| {
                    [
                        &question["answerRef"],
                        &question["earlierAnswer"]["answerRef"],
                    ]
                })
                .filter_map(|reference| {
                    let key = (
                        reference["writer"].as_str()?.to_owned(),
                        reference["id"].as_str()?.to_owned(),
                    );
                    let form = bindings.get(&key)?;
                    Some((
                        key.0,
                        key.1,
                        form.as_ref()
                            .map(crate::question_registry::form::Form::digest),
                        form.as_ref().map(|f| f.prompt().to_owned()),
                    ))
                })
                .collect(),
            readings,
            needs: crate::summary_passages::needs(&report, &pending, &questions),
            waiting_question: waiting_question(&open_questions, &questions, &forms, &report),
            latest: crate::summary_passages::latest(&conversations),
            pr_links,
            todo_counts,
            todo_items,
            sections,
            sections_omitted,
        },
        title,
        todos,
    ))
}

/// One page at its fingerprint for a worker: the fold, checked against the page not having moved
/// before or after it, and the page's verified title recorded from the same fold (best effort).
pub(crate) fn summarize_current(
    source: &mut Source,
    titles: &mut crate::page_titles::TitleWriter,
    page: &str,
    fingerprint: &str,
) -> Result<SummaryProjection> {
    require_fingerprint(source, page, fingerprint)?;
    let (projection, title, todos) = fold_details(source, page)?;
    require_fingerprint(source, page, fingerprint)?;
    titles.record(&source.keyring, page, fingerprint, title.as_deref());
    let missing: Vec<_> = todos
        .into_iter()
        .filter(|id| matches!(source.store.work_number(&format!("{page}:{id}")), Ok(None)))
        .collect();
    if !missing.is_empty()
        && let Ok(mut writer) = crate::store::Store::write_existing(&source.layout)
    {
        // Numbers are display-only; the admitted content stays committed if this fails.
        let _ = writer.backfill_todo_numbers(&source.keyring, page, &missing);
    }
    Ok(projection)
}

#[derive(Default)]
struct CachedSummary {
    fingerprint: String,
    /// `None` records that the fold failed at this fingerprint: the page is retried on a later
    /// read, after every page that has not failed.
    projection: Option<SummaryProjection>,
}
/// Fresh summaries by page, each valid for the fingerprint it was computed at. The fingerprint is
/// the page's epoch, the membership head and its receipt and checkpoint counts, read in the same
/// store transaction as the list, so any accepted write or membership change makes it stale.
#[derive(Default)]
pub struct SummaryCache {
    entries: Mutex<HashMap<String, CachedSummary>>,
    /// The one background fold while it may still run. The serve joins it before it exits: a
    /// process that ends inside the worker's store commit leaves a hot journal that no read-only
    /// open can roll back (#6235).
    worker: Mutex<Option<std::thread::JoinHandle<()>>>,
    running: Mutex<Running>,
    /// Set by [`SummaryCache::close`]: no fold starts, and a running one stops before its next page.
    closing: AtomicBool,
}
#[derive(Default)]
struct Running {
    active: bool,
    after_write: Option<crate::page::save::SourceOpener>,
}
impl SummaryCache {
    fn lock(&self) -> std::sync::MutexGuard<'_, HashMap<String, CachedSummary>> {
        self.entries
            .lock()
            .unwrap_or_else(|error| error.into_inner())
    }
    pub fn get(&self, page: &str, fingerprint: &str) -> Option<Summary> {
        self.lock()
            .get(page)
            .filter(|entry| entry.fingerprint == fingerprint)
            .and_then(|entry| {
                entry
                    .projection
                    .as_ref()
                    .map(|projection| projection.summary.clone())
            })
    }
    /// Every owner id a cached fold names (`fields.owner.id`).
    pub fn owners(&self) -> std::collections::HashSet<String> {
        self.lock()
            .values()
            .filter_map(|entry| entry.projection.as_ref()?.summary.work.as_ref())
            .filter_map(|work| {
                work.fields
                    .pointer("/owner/id")?
                    .as_str()
                    .map(str::to_owned)
            })
            .collect()
    }
    /// The page's to-do work items at this fingerprint, or `None` without a fresh projection.
    pub fn todo_items(&self, page: &str, fingerprint: &str) -> Option<Vec<TodoItem>> {
        self.lock()
            .get(page)
            .filter(|entry| entry.fingerprint == fingerprint)
            .and_then(|entry| entry.projection.as_ref())
            .map(|projection| projection.todo_items.clone())
    }
    /// Question-only Work display data, available with the catalog's fresh summary.
    pub fn waiting_question(&self, page: &str, fingerprint: &str) -> Option<WaitingQuestion> {
        self.lock()
            .get(page)
            .filter(|entry| entry.fingerprint == fingerprint)
            .and_then(|entry| entry.projection.as_ref()?.waiting_question.clone())
    }

    /// The page's sections at this fingerprint and whether more were left out, or `None` without a
    /// fresh projection.
    pub fn sections(
        &self,
        page: &str,
        fingerprint: &str,
    ) -> Option<(Vec<crate::sections::Section>, bool)> {
        self.lock()
            .get(page)
            .filter(|entry| entry.fingerprint == fingerprint)
            .and_then(|entry| entry.projection.as_ref())
            .map(|projection| (projection.sections.clone(), projection.sections_omitted))
    }
    /// The page list's status from this fresh fold alone (`work_index::derived_state`), or `None`
    /// without a fresh projection. `activity` gives an owner's already observed activity, if any;
    /// nothing is read here.
    pub fn derived_state(
        &self,
        page: &str,
        fingerprint: &str,
        now_ms: u64,
        activity: &dyn Fn(&str) -> Option<crate::work_index::OwnerActivity>,
    ) -> Option<&'static str> {
        let entries = self.lock();
        let projection = entries
            .get(page)
            .filter(|entry| entry.fingerprint == fingerprint)?
            .projection
            .as_ref()?;
        let fields = projection.summary.work.as_ref().map(|work| &work.fields);
        let blocked = fields
            .and_then(|fields| fields.get("blocked"))
            .and_then(Value::as_str)
            .is_some_and(|reason| !reason.is_empty());
        let owner = fields
            .and_then(|fields| fields.pointer("/owner/id"))
            .and_then(Value::as_str)
            .map(activity);
        Some(crate::work_index::derived_state(
            projection.todo_counts,
            blocked,
            projection.summary.waiting,
            projection.pr_links.as_ref().map(Vec::len),
            owner,
            now_ms,
        ))
    }
    /// Fresh failure differs from a cache miss. Neither becomes an empty complete list.
    pub fn details(&self, page: &str, fingerprint: &str) -> CachedDetails {
        let entries = self.lock();
        match entries
            .get(page)
            .filter(|entry| entry.fingerprint == fingerprint)
        {
            None if !entries.contains_key(page) && entries.len() >= crate::limits::PAGES => {
                CachedDetails::Unavailable
            }
            None => CachedDetails::Pending,
            Some(entry) => match &entry.projection {
                None => CachedDetails::Unavailable,
                Some(projection) => CachedDetails::Ready(Box::new(projection.clone())),
            },
        }
    }
    pub fn put(&self, page: &str, fingerprint: &str, projection: Option<SummaryProjection>) {
        let mut entries = self.lock();
        // Direct details reads need not list the catalog, which normally prunes deleted pages.
        if !entries.contains_key(page) && entries.len() >= crate::limits::PAGES {
            return;
        }
        entries.insert(
            page.to_owned(),
            CachedSummary {
                fingerprint: fingerprint.to_owned(),
                projection,
            },
        );
    }
    /// At most `limit` of `pages` (page, fingerprint) without a fresh summary, in the order given:
    /// those that have not failed at their current fingerprint first, then the failed ones. Pages
    /// that are not in `pages` any more are dropped from the cache.
    pub fn stale(&self, pages: &[(String, String)], limit: usize) -> Vec<(String, String)> {
        let mut entries = self.lock();
        let known: HashSet<&str> = pages.iter().map(|(page, _)| page.as_str()).collect();
        entries.retain(|page, _| known.contains(page.as_str()));
        let mut fresh_failures = Vec::new();
        let mut stale = Vec::new();
        for (page, fingerprint) in pages {
            match entries
                .get(page)
                .filter(|entry| entry.fingerprint == *fingerprint)
            {
                Some(CachedSummary {
                    projection: Some(_),
                    ..
                }) => {}
                Some(_) => fresh_failures.push((page.clone(), fingerprint.clone())),
                None => stale.push((page.clone(), fingerprint.clone())),
            }
        }
        stale.extend(fresh_failures);
        stale.truncate(limit);
        stale
    }
    /// Starts `fold` on the single background worker, unless one is still running (reads never
    /// stack) or the cache is closing. Never blocks the caller; a thread that cannot start leaves
    /// no worker, so a later read tries again.
    fn spawn(self: &Arc<Self>, fold: impl FnOnce(&SummaryCache) + Send + 'static) {
        self.spawn_inner(fold, None);
    }
    /// A write arriving during a refresh requests one additional drain, rather than losing it.
    fn after_write(self: &Arc<Self>, open: crate::page::save::SourceOpener) {
        let next = Arc::clone(&open);
        self.spawn_inner(move |cache| drain_now(cache, &open), Some(next));
    }
    fn spawn_inner(
        self: &Arc<Self>,
        fold: impl FnOnce(&SummaryCache) + Send + 'static,
        after_write: Option<crate::page::save::SourceOpener>,
    ) {
        let mut worker = self
            .worker
            .lock()
            .unwrap_or_else(|error| error.into_inner());
        let mut running = self
            .running
            .lock()
            .unwrap_or_else(|error| error.into_inner());
        if self.closing() {
            return;
        }
        if running.active && worker.as_ref().is_some_and(|handle| handle.is_finished()) {
            running.active = false;
            running.after_write = None;
        }
        if running.active {
            if after_write.is_some() {
                running.after_write = after_write;
            }
            return;
        }
        running.active = true;
        let cache = Arc::clone(self);
        let started = std::thread::Builder::new()
            .name("colab-summary".into())
            .spawn(move || {
                fold(&cache);
                loop {
                    let mut running = cache
                        .running
                        .lock()
                        .unwrap_or_else(|error| error.into_inner());
                    let next = if cache.closing() {
                        None
                    } else {
                        running.after_write.take()
                    };
                    if let Some(open) = next {
                        drop(running);
                        drain_now(&cache, &open);
                    } else {
                        running.active = false;
                        break;
                    }
                }
            });
        match started {
            Ok(handle) => *worker = Some(handle),
            Err(_) => running.active = false,
        }
    }
    fn closing(&self) -> bool {
        self.closing.load(Ordering::Acquire)
    }
    /// Stops the background fold after the page it is on and waits for it, so its store writes
    /// are committed before the caller closes the store and exits. No fold starts afterwards.
    pub fn close(&self) {
        self.closing.store(true, Ordering::Release);
        let running = self
            .worker
            .lock()
            .unwrap_or_else(|error| error.into_inner())
            .take();
        if let Some(running) = running {
            // A worker that panicked has nothing left to write.
            let _ = running.join();
        }
    }
}

/// Recomputes `pages` one at a time with `summarize`, until the cache closes. A failure leaves the
/// page without a fresh entry (marked failed at that fingerprint); there is no retry inside the run.
pub fn run(
    cache: &SummaryCache,
    pages: &[(String, String)],
    mut summarize: impl FnMut(&str, &str) -> Result<SummaryProjection>,
) {
    for (page, fingerprint) in pages {
        if cache.closing() {
            return;
        }
        cache.put(page, fingerprint, summarize(page, fingerprint).ok());
    }
}

/// Counts and membership revisions are monotonic. Matching before and after the fold
/// proves it belongs to the scheduled fingerprint, even when the worker started late.
fn require_fingerprint(source: &Source, page: &str, expected: &str) -> Result<()> {
    let current = source.store.owner_read(
        &source.keyring.space_id,
        &source.keyring.owner_public(),
        |tx| tx.page_fingerprint(page),
    )?;
    if current.as_deref() != Some(expected) {
        return Err(std::io::Error::other("summary fingerprint changed").into());
    }
    Ok(())
}

/// Schedules `pages` for refresh on one background worker with its own read-only source, unless a
/// worker is already running. Never blocks the caller.
pub fn refresh(
    cache: &Arc<SummaryCache>,
    open: &page::save::SourceOpener,
    pages: Vec<(String, String)>,
) {
    if pages.is_empty() {
        return;
    }
    let open = Arc::clone(open);
    cache.spawn(move |cache| {
        let Ok(mut source) = open() else {
            // No source: mark every page failed at this fingerprint so the next read orders it last.
            for (page, fingerprint) in &pages {
                cache.put(page, fingerprint, None);
            }
            return;
        };
        let mut titles = crate::page_titles::TitleWriter::new(&source.layout);
        run(cache, &pages, |page, fingerprint| {
            summarize_current(&mut source, &mut titles, page, fingerprint)
        });
    });
}

/// The catalog's pages with their fingerprints, the most recently updated first (then by page ID),
/// so the pages a person is working on fill the list before old ones do. A page without a
/// fingerprint is left out.
pub fn recent_first(
    catalog: &Value,
    fingerprints: &BTreeMap<String, String>,
) -> Vec<(String, String)> {
    let mut rows: Vec<(u64, &str)> = catalog["pages"]
        .as_array()
        .into_iter()
        .flatten()
        .filter_map(|page| {
            Some((
                page["lastUpdateAtMs"].as_u64().unwrap_or(0),
                page["pageId"].as_str()?,
            ))
        })
        .collect();
    rows.sort_by(|a, b| b.0.cmp(&a.0).then(a.1.cmp(b.1)));
    rows.into_iter()
        .filter_map(|(_, id)| Some((id.to_owned(), fingerprints.get(id)?.clone())))
        .collect()
}

/// Folds every stale page, `REFRESH_PAGES` at a time, until none is left that this drain has not
/// tried. `order` reads the catalog again before each pass (newest first), so a page that changed
/// before its turn is served at its new fingerprint next. A page is tried once per drain, by ID: a
/// failure leaves it without a fresh entry, and one that changes after its fold (an agent keeps
/// writing) waits for the next list read instead of keeping this drain folding it, so the drain
/// ends after at most one fold per page.
fn drain_with(
    cache: &SummaryCache,
    mut order: impl FnMut() -> Result<Vec<(String, String)>>,
    mut summarize: impl FnMut(&str, &str) -> Result<SummaryProjection>,
) {
    let mut tried: HashSet<String> = HashSet::new();
    loop {
        let Ok(pages) = order() else { return };
        let batch: Vec<_> = cache
            .stale(&pages, usize::MAX)
            .into_iter()
            .filter(|(page, _)| !tried.contains(page))
            .take(REFRESH_PAGES)
            .collect();
        if batch.is_empty() || cache.closing() {
            return;
        }
        tried.extend(batch.iter().map(|(page, _)| page.clone()));
        run(cache, &batch, &mut summarize);
    }
}

/// Schedules a drain of every stale page on one background worker with its own read-only source,
/// unless a worker is already running. Never blocks the caller.
pub fn drain(cache: &Arc<SummaryCache>, open: &page::save::SourceOpener) {
    let open = Arc::clone(open);
    cache.spawn(move |cache| drain_now(cache, &open));
}

/// Refresh after a committed write, preserving one pending drain while another is running.
pub fn after_write(cache: &Arc<SummaryCache>, open: &page::save::SourceOpener) {
    cache.after_write(Arc::clone(open));
}

fn drain_now(cache: &SummaryCache, open: &page::save::SourceOpener) {
    let Ok(mut source) = open() else { return };
    let space = source.keyring.space_id.clone();
    let owner = source.keyring.owner_public();
    let order = |source: &Source| -> Result<Vec<(String, String)>> {
        let (catalog, fingerprints) = source.store.owner_read(&space, &owner, |tx| {
            Ok((tx.page_list()?, tx.page_fingerprints()?))
        })?;
        Ok(recent_first(&catalog, &fingerprints))
    };
    let mut titles = crate::page_titles::TitleWriter::new(&source.layout);
    // The fold needs the source mutably and the order reads it, so each pass takes turns.
    let source = std::cell::RefCell::new(&mut source);
    drain_with(
        cache,
        || order(&source.borrow()),
        |page, fingerprint| {
            summarize_current(&mut source.borrow_mut(), &mut titles, page, fingerprint)
        },
    );
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::export::conversations::{Anchor, Comment, Conversations, Head, Quote, Thread};

    #[test]
    fn waiting_question_summary_counts_only_open_and_uses_oldest_current_prompt() {
        let ids = ["undated", "edited", "oldest", "answered", "handled"];
        let registry = [
            json!({"id": ids[0], "state": "open", "title": "Undated question"}),
            json!({"id": ids[1], "state": "open", "title": "Recently edited", "attribution": {"timeMs": 300}}),
            json!({"id": ids[2], "state": "open", "title": "Oldest\n  open question", "agent": {"name":"gui-lead"}, "attribution": {"timeMs": 200}}),
            json!({"id": ids[3], "state": "answered", "title": "Already answered", "attribution": {"timeMs": 100}}),
            json!({"id": ids[4], "state": "handled", "title": "Already handled", "attribution": {"timeMs": 50}}),
        ];
        let view = conversations(Vec::new());
        let (report, anchors) = crate::page_check::summary("", &view.threads).unwrap();
        let pending = crate::summary_pending::items(
            &report,
            &anchors,
            &view,
            &Default::default(),
            Some(&registry),
        );
        assert_eq!(pending.items.len(), 3);
        assert_eq!(
            waiting_question(
                &pending.open_questions,
                &registry,
                &Default::default(),
                &report
            ),
            Some(WaitingQuestion {
                count: 3,
                prompt: "Oldest open question".into(),
                asker: Some("gui-lead".into()),
                asked_at_ms: Some(200),
            }),
        );
        assert_eq!(
            serde_json::to_value(waiting_question(
                &pending.open_questions[..1],
                &registry,
                &Default::default(),
                &report
            ))
            .unwrap(),
            json!({"count": 1, "prompt": "Undated question"}),
        );
    }

    fn count(view: &Conversations, author: Option<&str>) -> Summary {
        let (report, anchors) = crate::page_check::summary("", &view.threads).unwrap();
        let pending =
            crate::summary_pending::items(&report, &anchors, view, &Default::default(), None).items;
        super::count(
            view,
            &json!({"originalAuthor":author}),
            pending.len() as u32,
        )
    }

    #[test]
    fn review_legacy_author_is_displayed_without_becoming_a_creator() {
        let view = conversations(Vec::new());
        let mut meta = json!({"originalAuthor":"Legacy agent"});
        assert!(crate::question_registry::creator_agent(&meta).is_none());
        assert_eq!(
            super::count(&view, &meta, 0).author.as_deref(),
            Some("Legacy agent")
        );
        meta["creator"] = json!({"agent":{"id":"50000000-0000-1000-8000-000000000001","name":"Current creator"},"attribution":{"writerId":"10000000-0000-4000-8000-000000000001","timeMs":1}});
        assert_eq!(
            super::count(&view, &meta, 0).author.as_deref(),
            Some("Current creator")
        );
        assert_eq!(meta["originalAuthor"], "Legacy agent");
    }

    fn comment(id: &str, deleted: bool, body: &str) -> Comment {
        Comment {
            question_id: None,
            writer: "w".into(),
            id: id.into(),
            revision: "1".into(),
            sequence: "1".into(),
            deleted,
            body: body.into(),
            device_name: "d".into(),
            at: "1".into(),
            attachments: Vec::new(),
        }
    }
    fn thread(id: &str, anchored: bool, comments: Vec<Comment>) -> Thread {
        Thread {
            writer: "w".into(),
            id: id.into(),
            revision: "1".into(),
            anchor: anchored.then(|| {
                Anchor::Quote(Quote {
                    exact: "quote".into(),
                    prefix: String::new(),
                    suffix: String::new(),
                })
            }),
            resolved: false,
            deleted: false,
            device_name: "d".into(),
            at: "1".into(),
            comments,
            status: None,
            notifications: Vec::new(),
        }
    }
    fn conversations(threads: Vec<Thread>) -> Conversations {
        Conversations {
            format: "test",
            version: 1,
            space_id: "s".into(),
            page_id: "p".into(),
            title: "t".into(),
            epoch: "1".into(),
            membership_head: Head {
                revision: "1".into(),
                statement_hash: String::new(),
            },
            threads,
            asks: Vec::new(),
        }
    }

    #[test]
    fn an_ask_made_to_do_reads_its_ask_state_by_the_thread_it_names() {
        // #6594 stores the Ask's thread on the to-do; the list shows the Ask's state from it.
        let ask = |thread: &str, replied: bool| crate::export::conversations::Ask {
            writer: "w".into(),
            operation_id: format!("op-{thread}"),
            device_name: "d".into(),
            agent_name: "a".into(),
            agent: "agent".into(),
            machine: "m".into(),
            thread: thread.into(),
            message_ids: Vec::new(),
            issued_at: 1,
            expires_at: 2,
            message: "m".into(),
            state: if replied { "replied" } else { "accepted" }.into(),
            reason: None,
            request_id: None,
            intent_only: false,
            reply: replied.then(|| crate::export::conversations::Reply {
                request_id: "r".into(),
                agent_id: "agent".into(),
                body: "done".into(),
            }),
        };
        let mut handled = thread("handled", true, Vec::new());
        handled.resolved = true;
        let mut view = conversations(vec![
            thread("sent", true, Vec::new()),
            thread("open", true, Vec::new()),
            handled,
        ]);
        view.asks = vec![ask("sent", false), ask("open", true), ask("handled", true)];
        assert_eq!(todo_ask(&view, "sent"), Some("sent"));
        assert_eq!(todo_ask(&view, "open"), Some("needs-you"));
        assert_eq!(todo_ask(&view, "handled"), Some("answered"));
        assert_eq!(todo_ask(&view, "none"), None);
    }

    #[test]
    fn comments_count_live_annotation_threads_open_or_resolved_and_nothing_else() {
        let mut resolved = thread("resolved", true, vec![comment("c3", false, "closed")]);
        resolved.resolved = true;
        let mut deleted = thread("deleted", true, vec![comment("c4", false, "gone")]);
        deleted.deleted = true;
        let view = conversations(vec![
            // Two live comments, one deleted, one question answer.
            thread(
                "open",
                true,
                vec![
                    comment("c1", false, "a"),
                    comment("c2", false, "reply from an agent"),
                    comment("c9", true, "deleted"),
                    comment("c8", false, "Answer to \u{201c}Which?\u{201d}: this one"),
                ],
            ),
            resolved,
            deleted,
            // The Chat thread has no anchor.
            thread("chat", false, vec![comment("c6", false, "hello")]),
        ]);
        assert_eq!(count(&view, None).comments, 3);
    }

    #[test]
    fn the_author_is_the_creation_label_when_it_is_valid() {
        let view = conversations(Vec::new());
        assert_eq!(
            count(&view, Some("Studio agent")).author.as_deref(),
            Some("Studio agent")
        );
        assert_eq!(count(&view, None).author, None);
        assert_eq!(count(&view, Some("")).author, None);
        assert_eq!(count(&view, Some("bad\nlabel")).author, None);
        let json = count(&view, None).json();
        assert!(json.get("author").is_none());
        assert_eq!(json["comments"], 0);
        assert_eq!(json["waiting"], false);
        assert_eq!(json["needsYou"], 0);
    }

    fn fingerprints(pairs: &[(&str, &str)]) -> Vec<(String, String)> {
        pairs
            .iter()
            .map(|(page, fp)| ((*page).to_owned(), (*fp).to_owned()))
            .collect()
    }
    fn summary(comments: u32) -> Summary {
        Summary {
            comments,
            waiting: false,
            needs_you: 0,
            author: None,
            icon: None,
            todo_count: None,
            work: None,
        }
    }

    #[test]
    fn a_summary_is_fresh_only_at_the_fingerprint_it_was_computed_at() {
        let cache = SummaryCache::default();
        cache.put("a", "1:5", Some(summary(2).into()));
        assert_eq!(cache.get("a", "1:5"), Some(summary(2)));
        assert!(matches!(cache.details("a", "1:5"), CachedDetails::Ready(_)));
        // A new receipt changes the fingerprint: the old entry is stale, not served.
        assert_eq!(cache.get("a", "1:6"), None);
        assert!(matches!(cache.details("a", "1:6"), CachedDetails::Pending));
        assert_eq!(
            cache.stale(&fingerprints(&[("a", "1:6")]), 8),
            vec![("a".into(), "1:6".into())]
        );
        assert!(cache.stale(&fingerprints(&[("a", "1:5")]), 8).is_empty());
    }

    #[test]
    fn direct_details_reads_cannot_grow_the_cache_past_the_page_limit() {
        let cache = SummaryCache::default();
        for page in 0..crate::limits::PAGES {
            cache.put(&page.to_string(), "1", None);
        }
        cache.put("new", "1", Some(summary(7).into()));
        assert_eq!(cache.lock().len(), crate::limits::PAGES);
        assert_eq!(cache.get("new", "1"), None);
        assert!(matches!(
            cache.details("new", "1"),
            CachedDetails::Unavailable
        ));

        // Existing entries may be refreshed even while the cache is full.
        cache.put("0", "2", Some(summary(3).into()));
        assert_eq!(cache.get("0", "2"), Some(summary(3)));
        assert!(matches!(cache.details("0", "3"), CachedDetails::Pending));

        // A catalog refresh removes deleted pages and admits the new page again.
        assert_eq!(
            cache.stale(&fingerprints(&[("new", "1")]), 8),
            vec![("new".into(), "1".into())]
        );
        cache.put("new", "1", Some(summary(7).into()));
        assert_eq!(cache.lock().len(), 1);
        assert_eq!(cache.get("new", "1"), Some(summary(7)));
    }

    #[test]
    fn a_refresh_takes_at_most_the_limit_and_forgets_deleted_pages() {
        let cache = SummaryCache::default();
        cache.put("gone", "1", Some(summary(1).into()));
        let map: Vec<_> = (b'a'..=b'k')
            .map(|c| ((c as char).to_string(), "1".to_owned()))
            .collect();
        let stale = cache.stale(&map, REFRESH_PAGES);
        assert_eq!(stale.len(), REFRESH_PAGES);
        assert_eq!(stale.first().map(|(page, _)| page.as_str()), Some("a"));
        assert_eq!(stale.last().map(|(page, _)| page.as_str()), Some("h"));
        // A page that no longer exists leaves the cache.
        assert!(!cache.lock().contains_key("gone"));
    }

    #[test]
    fn a_page_that_failed_at_its_fingerprint_waits_behind_every_page_that_has_not() {
        let cache = SummaryCache::default();
        cache.put("a", "1", None);
        let map = fingerprints(&[("a", "1"), ("b", "1"), ("c", "1")]);
        let order: Vec<String> = cache
            .stale(&map, 8)
            .into_iter()
            .map(|(page, _)| page)
            .collect();
        assert_eq!(order, ["b", "c", "a"]);
        // A new fingerprint is a new attempt, so the page is no longer ordered as a failure.
        let moved = fingerprints(&[("a", "2"), ("b", "1"), ("c", "1")]);
        let order: Vec<String> = cache
            .stale(&moved, 8)
            .into_iter()
            .map(|(page, _)| page)
            .collect();
        assert_eq!(order, ["a", "b", "c"]);
    }

    #[test]
    fn a_failed_fold_leaves_the_page_absent_and_does_not_loop() {
        let cache = SummaryCache::default();
        let pages = vec![
            ("a".to_owned(), "1".to_owned()),
            ("b".to_owned(), "1".to_owned()),
        ];
        let mut calls = Vec::new();
        run(&cache, &pages, |page, _| {
            calls.push(page.to_owned());
            if page == "a" {
                Err(crate::page::Fault::Unavailable.into())
            } else {
                Ok(summary(4).into())
            }
        });
        // One attempt each, in order, and no retry within the run.
        assert_eq!(calls, ["a", "b"]);
        assert_eq!(cache.get("a", "1"), None);
        assert!(matches!(
            cache.details("a", "1"),
            CachedDetails::Unavailable
        ));
        assert_eq!(cache.get("b", "1"), Some(summary(4)));
        // The failed page is still stale (retried on a later read), and ordered last.
        assert_eq!(
            cache.stale(&fingerprints(&[("a", "1"), ("b", "1")]), 8),
            vec![("a".to_owned(), "1".to_owned())]
        );
    }

    fn fp(pages: &[&str]) -> Vec<(String, String)> {
        pages
            .iter()
            .map(|page| ((*page).to_owned(), "1".to_owned()))
            .collect()
    }

    #[test]
    fn the_catalog_is_served_newest_first_and_skips_a_page_without_a_fingerprint() {
        let catalog = json!({"pages":[
            {"pageId":"a","lastUpdateAtMs":10},
            {"pageId":"b","lastUpdateAtMs":30},
            {"pageId":"c","lastUpdateAtMs":30},
            {"pageId":"d"},
            {"pageId":"e","lastUpdateAtMs":50}
        ]});
        let fingerprints: BTreeMap<String, String> = ["a", "b", "c", "d"]
            .iter()
            .map(|page| ((*page).to_owned(), format!("fp-{page}")))
            .collect();
        let order: Vec<_> = recent_first(&catalog, &fingerprints)
            .into_iter()
            .map(|(page, fingerprint)| format!("{page}:{fingerprint}"))
            .collect();
        // Newest first, ties by page ID, a page with no update time last; `e` has no fingerprint.
        assert_eq!(order, ["b:fp-b", "c:fp-c", "a:fp-a", "d:fp-d"]);
        assert!(recent_first(&json!({}), &BTreeMap::new()).is_empty());
    }

    #[test]
    fn a_drain_folds_every_stale_page_newest_first_in_passes_of_the_refresh_size() {
        let cache = SummaryCache::default();
        let names: Vec<String> = (0..20).map(|n| format!("p{n:02}")).collect();
        let refs: Vec<&str> = names.iter().map(String::as_str).collect();
        let order = fp(&refs);
        let mut calls = Vec::new();
        let mut reads = 0;
        drain_with(
            &cache,
            || {
                reads += 1;
                Ok(order.clone())
            },
            |page, _| {
                calls.push(page.to_owned());
                Ok(summary(1).into())
            },
        );
        assert_eq!(calls, names, "in the order given, none twice");
        // 20 pages in passes of 8 are three folds' worth of reads, plus the one that finds none.
        assert_eq!(reads, 4);
        assert!(cache.stale(&order, usize::MAX).is_empty());
    }

    #[test]
    fn a_page_that_changes_during_a_drain_is_served_before_the_older_pages_left() {
        let cache = SummaryCache::default();
        let names: Vec<String> = (0..12).map(|n| format!("p{n:02}")).collect();
        let mut passes = 0;
        let mut calls = Vec::new();
        drain_with(
            &cache,
            || {
                passes += 1;
                let mut order: Vec<(String, String)> =
                    names.iter().map(|n| (n.clone(), "1".to_owned())).collect();
                // After the first pass the last (oldest) page is edited: a new fingerprint, and now
                // the newest, so the next pass starts with it.
                if passes > 1 {
                    order.retain(|(page, _)| page != "p11");
                    order.insert(0, ("p11".to_owned(), "2".to_owned()));
                }
                Ok(order)
            },
            |page, fingerprint| {
                calls.push(format!("{page}:{fingerprint}"));
                Ok(summary(1).into())
            },
        );
        // The oldest page changed after the first pass, so it is folded at its new fingerprint first
        // in the second, ahead of the pages left, and never at the old one.
        let mut expected: Vec<String> = (0..REFRESH_PAGES).map(|n| format!("p{n:02}:1")).collect();
        expected.extend(["p11:2", "p08:1", "p09:1", "p10:1"].map(str::to_owned));
        assert_eq!(calls, expected);
        assert!(cache.get("p11", "2").is_some());
    }

    #[test]
    fn a_page_that_changes_on_every_pass_is_folded_once_and_the_drain_ends() {
        let cache = SummaryCache::default();
        let mut passes = 0;
        let mut calls = Vec::new();
        drain_with(
            &cache,
            || {
                passes += 1;
                // A runaway drain ends here instead of hanging the test.
                if passes > 10 {
                    return Err(crate::page::Fault::Unavailable.into());
                }
                // `busy` is written again before every read of the catalog: a new fingerprint each pass.
                Ok(vec![
                    ("busy".to_owned(), passes.to_string()),
                    ("quiet".to_owned(), "1".to_owned()),
                ])
            },
            |page, fingerprint| {
                calls.push(format!("{page}:{fingerprint}"));
                Ok(summary(1).into())
            },
        );
        assert_eq!(calls, ["busy:1", "quiet:1"]);
        // The pass that folded them and the pass that found `busy` already tried.
        assert_eq!(passes, 2);
    }

    #[test]
    fn a_drain_tries_a_failing_page_once_and_ends() {
        let cache = SummaryCache::default();
        let order = fp(&["a", "b", "c"]);
        let mut calls = Vec::new();
        drain_with(
            &cache,
            || Ok(order.clone()),
            |page, _| {
                calls.push(page.to_owned());
                if page == "b" {
                    Err(crate::page::Fault::Unavailable.into())
                } else {
                    Ok(summary(1).into())
                }
            },
        );
        assert_eq!(calls, ["a", "b", "c"]);
        // The failed page is still stale, ordered last, for a later read to retry.
        assert_eq!(
            cache.stale(&order, 8),
            vec![("b".to_owned(), "1".to_owned())]
        );
    }

    #[test]
    fn a_drain_ends_when_the_cache_refuses_a_page_and_when_the_catalog_cannot_be_read() {
        let cache = SummaryCache::default();
        let existing: Vec<String> = (0..crate::limits::PAGES).map(|n| n.to_string()).collect();
        for page in &existing {
            cache.put(page, "1", Some(summary(1).into()));
        }
        let mut order: Vec<(String, String)> = existing
            .iter()
            .map(|page| (page.clone(), "1".to_owned()))
            .collect();
        order.push(("new".to_owned(), "1".to_owned()));
        let mut calls = 0;
        drain_with(
            &cache,
            || Ok(order.clone()),
            |_, _| {
                calls += 1;
                Ok(summary(1).into())
            },
        );
        // The full cache drops the page, so it stays stale; the drain still tried it only once.
        assert_eq!(calls, 1);
        assert_eq!(cache.get("new", "1"), None);

        let mut folded = 0;
        drain_with(
            &SummaryCache::default(),
            || Err(crate::page::Fault::Unavailable.into()),
            |_, _| {
                folded += 1;
                Ok(summary(1).into())
            },
        );
        assert_eq!(folded, 0);
    }

    #[test]
    fn one_worker_runs_at_a_time() {
        use std::sync::mpsc::channel;
        let cache = Arc::new(SummaryCache::default());
        let (started, first) = channel();
        let (release, held) = channel::<()>();
        cache.spawn(move |_| {
            started.send(()).unwrap();
            held.recv().unwrap();
        });
        first.recv().unwrap();
        let ran = Arc::new(AtomicBool::new(false));
        let second = Arc::clone(&ran);
        cache.spawn(move |_| second.store(true, Ordering::Release));
        release.send(()).unwrap();
        let running = cache.worker.lock().unwrap().take().unwrap();
        running.join().unwrap();
        assert!(
            !ran.load(Ordering::Acquire),
            "a second worker must not start"
        );
        // The worker is free again once it ends.
        let third = Arc::clone(&ran);
        cache.spawn(move |_| third.store(true, Ordering::Release));
        cache.close();
        assert!(
            ran.load(Ordering::Acquire),
            "a worker starts after the last one ended"
        );
    }

    #[test]
    fn a_write_during_a_refresh_schedules_a_followup_drain() {
        use std::sync::mpsc::channel;
        let cache = Arc::new(SummaryCache::default());
        let (started, first) = channel();
        let (release, held) = channel::<()>();
        cache.spawn(move |_| {
            started.send(()).unwrap();
            held.recv().unwrap();
        });
        first.recv().unwrap();
        let (called, followup) = channel();
        let open: crate::page::save::SourceOpener = Arc::new(move || {
            called.send(()).unwrap();
            Err(crate::page::Fault::Unavailable.into())
        });
        cache.after_write(open);
        release.send(()).unwrap();
        followup
            .recv_timeout(std::time::Duration::from_secs(5))
            .unwrap();
        cache.close();
    }

    /// The serve closes the cache before it closes the store and exits: close returns only after
    /// the page being folded has finished (its title write committed), the drain takes no further
    /// page, and no fold starts afterwards (#6235).
    #[test]
    fn close_waits_for_the_page_being_folded_and_starts_no_other() {
        use std::sync::mpsc::channel;
        let cache = Arc::new(SummaryCache::default());
        let (started, first) = channel();
        let (release, held) = channel::<()>();
        let folded = Arc::new(Mutex::new(Vec::new()));
        let log = Arc::clone(&folded);
        cache.spawn(move |cache| {
            let pages = [
                ("a".to_owned(), "1".to_owned()),
                ("b".to_owned(), "1".to_owned()),
            ];
            run(cache, &pages, |page, _| {
                started.send(()).unwrap();
                held.recv().unwrap();
                log.lock().unwrap().push(page.to_owned());
                Ok(summary(1).into())
            });
        });
        first.recv().unwrap();
        let closer = {
            let cache = Arc::clone(&cache);
            std::thread::spawn(move || cache.close())
        };
        let deadline = std::time::Instant::now() + std::time::Duration::from_secs(5);
        while !cache.closing() {
            assert!(std::time::Instant::now() < deadline, "close never started");
            std::thread::yield_now();
        }
        // While page a is held, close cannot return: it waits however long the fold takes.
        let held_for = std::time::Instant::now() + std::time::Duration::from_millis(100);
        while std::time::Instant::now() < held_for {
            assert!(
                !closer.is_finished(),
                "close returned while a page was being folded"
            );
            std::thread::yield_now();
        }
        release.send(()).unwrap();
        closer.join().unwrap();
        assert_eq!(*folded.lock().unwrap(), ["a"]);
        let late = Arc::new(AtomicBool::new(false));
        let ran = Arc::clone(&late);
        cache.spawn(move |_| ran.store(true, Ordering::Release));
        assert!(
            cache.worker.lock().unwrap().is_none(),
            "no fold starts after close"
        );
        assert!(!late.load(Ordering::Acquire));
    }
}
