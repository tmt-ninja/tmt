//! One caller-owned decoder per page. This parent never parses Yjs bytes.
//! Admission and atomic application remain with the caller; no server integration.
mod child;
use base64::{Engine, engine::general_purpose::URL_SAFE_NO_PAD};
use serde::{Deserialize, Serialize};
use serde_json::Value;
use sha2::{Digest, Sha256};
use std::{
    path::PathBuf,
    sync::atomic::AtomicBool,
    time::{Duration, Instant},
};
use tmt_invoke::{Cleanup, EnvironmentPolicy, LaunchOptions, Request};

pub const DEADLINE: Duration = Duration::from_secs(2);
/// One update the write path may prepare or submit.
pub const UPDATE_BYTES: usize = 256 * 1024;
/// A page's tail since its last baseline that a write accepts. Browser reads have
/// wider limits; browser writes retain this bound (`fold.worker.ts`).
pub const WRITE_TAIL_UPDATES: usize = 200;
/// Bytes of updates since the last baseline that a write leaves behind: a 2 MiB source plus
/// as much again in edits. At 200 updates a 4 MiB block decodes in well under the 2 s deadline
/// (cost is about 0.6 ms per MiB of block per update), so the bound never rests on the deadline.
pub const WRITE_TAIL_BYTES: usize = 4 * 1024 * 1024;
/// A new page's source is published as updates of at most this many bytes of text each, which
/// every reader admits as ordinary updates.
pub const CREATE_CHUNK_BYTES: usize = 192 * 1024;
/// A new page's or baseline's source (write path).
pub const BASELINE_BYTES: usize = 2 * 1024 * 1024;
/// Owner decision (#1627): a page's whole state as the browser loads it, gzipped, is at most
/// this many bytes. Size errors name it; the raw caps below are the containment it implies.
pub const PAGE_BUDGET_GZIP_BYTES: usize = 5_000_000;
/// Raw bytes a read may decode for one page: its baseline plus every update since. Measured
/// (#1627): decoding peaks near 9 B of child resident memory per state byte, so 24 MiB stays
/// inside the 512 MiB limit while leaving room for a page near the gzipped budget.
pub const STATE_BYTES: usize = 24 * 1024 * 1024;
/// Updates since the last baseline that one read may fold.
pub const UPDATES: usize = 5_000;
/// One JSON frame to or from the isolated decoder: the worst case is a state of control
/// characters, which JSON escapes to six bytes each, plus base64 of the input and output.
pub const STREAM_BYTES: usize = STATE_BYTES * 6 + STATE_BYTES.div_ceil(3) * 4 * 2 + 1024;
pub const MEMORY_BYTES: u64 = 512 * 1024 * 1024;
pub use crate::store::Namespace;
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Role {
    Viewer,
    Commenter,
    Editor,
    Bridge,
}
pub struct UpdateBatch<'a> {
    pub namespace: Namespace,
    pub baseline: &'a [u8],
    pub updates: &'a [&'a [u8]],
}
/// Creation-time routing preference; current Remote admission remains authoritative.
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
pub struct CreationRecipient {
    pub machine_id: String,
    pub agent_id: String,
}
impl CreationRecipient {
    pub fn valid(&self) -> bool {
        tmt_colab_model::values::generated_id(&self.machine_id).is_ok()
            && tmt_colab_model::values::core_id(&self.agent_id).is_ok()
    }
}
/// How Colab frames a page (#3926), stored as `meta.layout` and, for `canvas` only,
/// `meta.layoutReason`. A page without the key is `freeform`: that is an absence, never a stored
/// value, so a new page cannot choose it and an old page needs no migration.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum LayoutKind {
    Column,
    Full,
    Canvas,
}
impl LayoutKind {
    pub fn as_str(self) -> &'static str {
        match self {
            Self::Column => "column",
            Self::Full => "full",
            Self::Canvas => "canvas",
        }
    }
    pub fn parse(value: &str) -> Option<Self> {
        match value {
            "column" => Some(Self::Column),
            "full" => Some(Self::Full),
            "canvas" => Some(Self::Canvas),
            _ => None,
        }
    }
}
/// A page's chosen layout. A `canvas` carries its reason; the other kinds carry none.
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct PageLayout {
    pub kind: LayoutKind,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub reason: Option<String>,
}
impl PageLayout {
    pub fn valid(&self) -> bool {
        match (self.kind, self.reason.as_deref()) {
            (LayoutKind::Canvas, Some(reason)) => valid_layout_reason(reason),
            (LayoutKind::Canvas, None) | (_, Some(_)) => false,
            (_, None) => true,
        }
    }
}
/// A canvas reason is one trimmed line of text, so `ls` and `show` can print it as it is.
pub fn valid_layout_reason(value: &str) -> bool {
    !value.is_empty()
        && value.trim() == value
        && value.len() <= crate::limits::LAYOUT_REASON_BYTES
        && !value.chars().any(char::is_control)
}
/// Layout retained only while a converted page holds its frozen HTML.
fn valid_legacy_layout(value: &Value) -> bool {
    let Some(map) = value.as_object() else {
        return false;
    };
    if map
        .keys()
        .any(|key| key != "layout" && key != "layoutReason")
    {
        return false;
    }
    let Some(kind) = map
        .get("layout")
        .and_then(Value::as_str)
        .and_then(LayoutKind::parse)
    else {
        return false;
    };
    let reason = match map.get("layoutReason") {
        Some(Value::String(reason)) => Some(reason.clone()),
        Some(_) => return false,
        None => None,
    };
    PageLayout { kind, reason }.valid()
}
/// The layout a validated content projection's metadata records; none is a `freeform` page.
pub fn layout_of_meta(meta: &Value) -> Option<PageLayout> {
    Some(PageLayout {
        kind: LayoutKind::parse(meta.get("layout")?.as_str()?)?,
        reason: meta
            .get("layoutReason")
            .and_then(Value::as_str)
            .map(str::to_owned),
    })
}
/// One CLI source replacement, including its optional display-only caller label.
#[derive(Clone, Copy)]
pub struct ContentEdit<'a> {
    pub source: &'a str,
    pub publisher_agent: Option<&'a str>,
    /// A new layout for the page; `None` keeps the one it has.
    pub layout: Option<&'a PageLayout>,
    /// A typed change to `meta.attachments`, bound to `source`; `None` keeps the list as it is.
    pub attachments: Option<&'a tmt_colab_model::attachment::DocumentChange>,
}
/// The closed manual state stored in an ordinary page's encrypted metadata.
pub fn valid_page_state(value: &Value) -> bool {
    matches!(value.as_str(), Some("todo" | "in-progress" | "done"))
}

/// A closed editor-owned value beside page HTML, or the structured dashboard value.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum StructuredKind {
    Shell,
    Work,
    Questions,
    Creator,
    Template,
    PageState,
    WorkFields,
    /// The page's `blocks` root (a structured page), edited by one validated batch of ops.
    Blocks,
    /// One revision-fenced conversion from HTML to an empty blocks page.
    Conversion,
    /// The page's title (#6709): an owner rename of `meta.title`, which every reader already folds.
    Title,
    /// The page's icon (#6997): one emoji in `meta.icon`, set or removed by its owner.
    Icon,
    /// The current owner overrides for resources derived from admitted conversations.
    Resources,
}
impl StructuredKind {
    /// The `meta` key that holds the value.
    pub fn key(self) -> &'static str {
        match self {
            Self::Shell => "shell",
            Self::Work => "work",
            Self::Questions => "questions",
            Self::Creator => "creator",
            Self::Template => "template",
            Self::PageState => "pageState",
            Self::WorkFields => "owner",
            Self::Blocks => "blocks",
            Self::Conversion => "convertedAt",
            Self::Title => "title",
            Self::Icon => "icon",
            Self::Resources => "resources",
        }
    }
}
/// Closed structured action data. Attribution is supplied by the admitted write owner.
#[derive(Clone, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct StructuredEdit {
    pub kind: StructuredKind,
    pub action: String,
    pub body: Value,
    pub attribution: Value,
}
/// A bounded plain-data batch for one authenticated writer's own document.
/// The caller establishes writer/page/epoch scope; only the child touches Yjs.
#[derive(Clone, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct OwnRecord {
    pub root: String,
    pub key: String,
    pub value: Value,
}
fn validate_own_records(records: &[OwnRecord]) -> Result<(), DecodeFault> {
    let mut keys = std::collections::BTreeSet::new();
    if records.is_empty() || records.len() > crate::limits::OWN_RECORDS {
        return Err(DecodeFault::InvalidInput);
    }
    for record in records {
        if !matches!(
            record.root.as_str(),
            "threads" | "messages" | "intents" | "replies"
        ) || !keys.insert((&record.root, &record.key))
            || crate::threads::validate_record(&record.root, &record.key, &record.value).is_err()
            || crate::ask::validate_record(&record.root, &record.key, &record.value).is_err()
            || crate::attachments::validate_attachment_record(
                &record.root,
                &record.key,
                &record.value,
            )
            .is_err()
            || crate::edit_request::validate_record(&record.root, &record.key, &record.value)
                .is_err()
            || crate::edit_lock::validate_record(&record.root, &record.key, &record.value).is_err()
        {
            return Err(DecodeFault::InvalidInput);
        }
    }
    Ok(())
}
/// A publisher-asserted display label, never an identity or authorization claim.
pub fn valid_publisher_agent(value: &str) -> bool {
    !value.is_empty()
        && value.len() <= crate::limits::PUBLISHER_AGENT_BYTES
        && !value.chars().any(char::is_control)
}
/// Exact current view supplied by the owner's authenticated fold. This seam
/// does not establish log, page or epoch authority.
pub struct BaselineInput<'a> {
    pub creator: Option<&'a Value>,
    pub questions: Option<&'a Value>,
    /// `meta.template`, the mark that makes the page a template; a new epoch keeps it.
    pub template: Option<&'a Value>,
    /// `meta.fromTemplate`, what the page was created from; a new epoch keeps it.
    pub from_template: Option<&'a Value>,
    pub original_author: Option<&'a str>,
    pub layout: Option<&'a PageLayout>,
    pub attachments: Option<&'a tmt_colab_model::attachment::DocumentAttachments>,
    pub source: &'a [u8],
    pub title: &'a str,
    pub publisher_agent: Option<&'a str>,
    pub source_digest: [u8; 32],
    pub creation_recipient: Option<&'a CreationRecipient>,
    /// The work a page carries beside its HTML or blocks (never a dashboard); a new epoch keeps it.
    pub work: Option<&'a Value>,
    /// Manual page state; an absent value reads as todo.
    pub page_state: Option<&'a Value>,
    /// The page's icon (#6997), one emoji; a new epoch keeps it.
    pub icon: Option<&'a Value>,
    /// Owner resource overrides and tombstones retained in a new epoch.
    pub resources: Option<&'a Value>,
    /// Existing work fields, retained when producing the next epoch baseline.
    pub work_fields: Option<&'a Value>,
    /// `meta.convertedAt`, the time (ms) a page was converted in place to blocks; only a page of
    /// blocks has it, and a new epoch keeps it.
    pub converted_at: Option<&'a Value>,
    pub legacy_layout: Option<&'a Value>,
}
/// One fresh struct identity to persist and distribute unchanged to every client.
/// The caller owns descriptor signing, encryption and atomic epoch admission.
pub struct Baseline {
    pub update: Vec<u8>,
    /// The same state as ordered updates of at most `chunk_bytes` of text each; empty unless
    /// asked for.
    pub chunks: Vec<Vec<u8>>,
    pub source_digest: [u8; 32],
    pub commitment: [u8; 32],
    pub memory_limit: MemoryLimit,
    pub child_pid: u32,
}
#[derive(Debug)]
pub enum DecodeFault {
    InvalidInput,
    Capacity,
    Denied,
    Rejected,
    InvalidOutput,
    CleanupBlocked,
    Invoke(tmt_invoke::InvokeError),
}
impl std::fmt::Display for DecodeFault {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(f, "Decoder failed: {self:?}")
    }
}
impl std::error::Error for DecodeFault {}
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub enum MemoryLimit {
    #[serde(rename = "512 MiB address-space limit")]
    Enforced,
    #[serde(rename = "memory limit unavailable")]
    Unavailable,
}
pub fn memory_limit() -> MemoryLimit {
    if cfg!(target_os = "linux") {
        MemoryLimit::Enforced
    } else {
        MemoryLimit::Unavailable
    }
}
/// Untrusted decoded state: the caller must apply its typed operation/authority
/// policy before any transaction. `merged` contains ONLY the supplied updates,
/// preserving writer attribution and dependencies; the baseline is not folded in.
pub struct Decoded {
    pub merged: Vec<u8>,
    pub projection: Value,
    pub memory_limit: MemoryLimit,
    pub child_pid: u32,
}
/// Plaintext causal preparation only; publication remains the caller's responsibility.
#[derive(Debug, PartialEq, Eq)]
pub enum ContentBatch {
    Noop,
    Updates(Vec<Vec<u8>>),
}
pub struct PreparedContent {
    pub batch: ContentBatch,
    pub projection: Value,
    pub memory_limit: MemoryLimit,
    pub child_pid: u32,
    /// How much of the existing source the edit replaces; empty for a structured action.
    pub scale: crate::edit_scale::EditScale,
    /// A block batch's receipt (`ops`, `droppedHunks`), set by the parent from the same validator
    /// the child ran; `None` for every other edit.
    pub receipt: Option<Value>,
}
#[derive(Clone, Copy)]
enum DecodeMode {
    Project,
    Merge,
    RebuildContent,
}
#[derive(Clone, Copy)]
enum ChildCommand {
    ContentDecode,
    OwnDecode,
    ContentMerge,
    ContentRebuild,
    OwnMerge,
    OwnEdit,
    BaselineProduce,
    BaselinePage,
    BaselineVerify,
    PrepareContent,
}
impl ChildCommand {
    fn decode(namespace: Namespace, edit: bool, merge_only: bool) -> Self {
        match (namespace, edit, merge_only) {
            (Namespace::Own, true, _) => Self::OwnEdit,
            (Namespace::Content, _, true) => Self::ContentMerge,
            (Namespace::Own, false, true) => Self::OwnMerge,
            (Namespace::Content, _, false) => Self::ContentDecode,
            (Namespace::Own, false, false) => Self::OwnDecode,
        }
    }
    fn phase(&self) -> &'static str {
        match self {
            Self::ContentDecode => "content.decode",
            Self::OwnDecode => "own.decode",
            Self::ContentMerge => "content.merge",
            Self::ContentRebuild => "content.rebuild",
            Self::OwnMerge => "own.merge",
            Self::OwnEdit => "own.edit",
            Self::BaselineProduce => "baseline.produce",
            Self::BaselinePage => "baseline.page",
            Self::BaselineVerify => "baseline.verify",
            Self::PrepareContent => "content.prepare-content",
        }
    }
}
/// Caller-owned invocation configuration. Production composition uses `new`;
/// tests can inject a larger deadline without changing caps or cleanup ownership.
#[derive(Clone, Debug)]
pub struct Config {
    pub program: PathBuf,
    pub deadline: Duration,
}
impl Config {
    pub fn new(program: PathBuf) -> Self {
        Self {
            program,
            deadline: DEADLINE,
        }
    }
    fn validate(&self) -> Result<(), DecodeFault> {
        if !self.program.is_absolute() {
            return Err(DecodeFault::InvalidInput);
        }
        validate_deadline(self.deadline)
    }
}
fn validate_deadline(deadline: Duration) -> Result<(), DecodeFault> {
    if deadline.is_zero() || Instant::now().checked_add(deadline).is_none() {
        return Err(DecodeFault::InvalidInput);
    }
    Ok(())
}
pub struct Decoder {
    config: Config,
    blocked: bool,
}
impl Decoder {
    pub fn new(program: PathBuf) -> Result<Self, DecodeFault> {
        Self::with_config(Config::new(program))
    }
    pub fn with_config(config: Config) -> Result<Self, DecodeFault> {
        config.validate()?;
        Ok(Self {
            config,
            blocked: false,
        })
    }
    /// Change the next invocation's budget without clearing the cleanup fence.
    /// Tests use this to retain tight timeout checks and generous reuse controls.
    pub fn set_deadline(&mut self, deadline: Duration) -> Result<(), DecodeFault> {
        validate_deadline(deadline)?;
        self.config.deadline = deadline;
        Ok(())
    }
    /// Exclusive mutable ownership prevents concurrent children through this page owner.
    /// Reuse requires no started child or confirmed cleanup; possible survivors block it.
    pub fn decode(
        &mut self,
        batch: UpdateBatch<'_>,
        role: Role,
        stop: Option<&AtomicBool>,
    ) -> Result<Decoded, DecodeFault> {
        self.decode_until(batch, role, stop, Instant::now() + self.config.deadline)
    }
    pub(crate) fn decode_until(
        &mut self,
        batch: UpdateBatch<'_>,
        role: Role,
        stop: Option<&AtomicBool>,
        deadline: Instant,
    ) -> Result<Decoded, DecodeFault> {
        self.decode_request(
            batch,
            role,
            None,
            DecodeMode::Project,
            stop,
            deadline.min(Instant::now() + self.config.deadline),
        )
    }
    /// Merge one device's own updates into a single update-v1 with `merge_updates_v1`, without
    /// building or checking the page: the compaction a device publishes as its checkpoint. Every
    /// update must still decode and apply.
    pub fn merge(
        &mut self,
        namespace: Namespace,
        updates: &[&[u8]],
        stop: Option<&AtomicBool>,
    ) -> Result<Vec<u8>, DecodeFault> {
        let role = match namespace {
            Namespace::Content => Role::Editor,
            Namespace::Own => Role::Commenter,
        };
        let deadline = Instant::now() + self.config.deadline;
        let batch = UpdateBatch {
            namespace,
            baseline: &[],
            updates,
        };
        Ok(self
            .decode_request(batch, role, None, DecodeMode::Merge, stop, deadline)?
            .merged)
    }
    /// GC-encode one original writer's complete content document, preserving its client clocks.
    /// Incomplete foreign dependencies keep their ordinary merged bytes rather than losing structs.
    pub fn rebuild_content(
        &mut self,
        updates: &[&[u8]],
        stop: Option<&AtomicBool>,
    ) -> Result<Vec<u8>, DecodeFault> {
        Ok(self.rebuild_for_preview(updates, stop)?.merged)
    }
    pub(crate) fn rebuild_for_preview(
        &mut self,
        updates: &[&[u8]],
        stop: Option<&AtomicBool>,
    ) -> Result<Decoded, DecodeFault> {
        let batch = UpdateBatch {
            namespace: Namespace::Content,
            baseline: &[],
            updates,
        };
        self.decode_request(
            batch,
            Role::Editor,
            None,
            DecodeMode::RebuildContent,
            stop,
            Instant::now() + self.config.deadline,
        )
    }
    fn decode_request(
        &mut self,
        batch: UpdateBatch<'_>,
        role: Role,
        records: Option<&[OwnRecord]>,
        mode: DecodeMode,
        stop: Option<&AtomicBool>,
        deadline: Instant,
    ) -> Result<Decoded, DecodeFault> {
        if self.blocked {
            return Err(DecodeFault::CleanupBlocked);
        }
        if role == Role::Viewer || (batch.namespace == Namespace::Content && role != Role::Editor) {
            return Err(DecodeFault::Denied);
        }
        if batch.baseline.len() > STATE_BYTES
            || batch.updates.len() > UPDATES
            || batch
                .updates
                .iter()
                .map(|v| v.len())
                .try_fold(batch.baseline.len(), usize::checked_add)
                .is_none_or(|n| n > STATE_BYTES)
        {
            return Err(DecodeFault::InvalidInput);
        }
        let merge_only = !matches!(mode, DecodeMode::Project);
        let rebuild = matches!(mode, DecodeMode::RebuildContent);
        let before_wire = Instant::now();
        let wire = WireBatch {
            version: 1,
            namespace: batch.namespace,
            records: records.map(<[OwnRecord]>::to_vec),
            baseline: EncodedBytes(batch.baseline),
            updates: batch.updates.iter().map(|v| EncodedBytes(v)).collect(),
            merge_only,
            rebuild,
        };
        let after_wire = Instant::now();
        let input = SerializedInput::serialize(&wire)?;
        let after_json = Instant::now();
        if input.bytes.len() > STREAM_BYTES {
            return Err(DecodeFault::InvalidInput);
        }
        let (input, hash) = input.finish();
        let after_hash = Instant::now();
        let output = self.invoke(
            &input,
            if rebuild {
                ChildCommand::ContentRebuild
            } else {
                ChildCommand::decode(batch.namespace, records.is_some(), merge_only)
            },
            stop,
            deadline,
            Some(ParentTiming::from_samples([
                before_wire,
                after_wire,
                after_json,
                after_hash,
            ])),
        )?;
        if !output.status.success() {
            return Err(DecodeFault::Rejected);
        }
        let reply: WireResult =
            serde_json::from_slice(&output.stdout).map_err(|_| DecodeFault::InvalidOutput)?;
        if reply.version != 1
            || reply.namespace != batch.namespace
            || reply.input_hash != hash
            || reply.pid == 0
            || reply.memory_limit != memory_limit()
        {
            return Err(DecodeFault::InvalidOutput);
        }
        if merge_only {
            if !(reply.projection.is_null()
                || rebuild && reply.projection == "pending-dependencies")
            {
                return Err(DecodeFault::InvalidOutput);
            }
        } else {
            validate_projection(batch.namespace, &reply.projection)?;
        }
        let wrong_edit = records.is_some_and(|records| {
            records.iter().any(|record| {
                reply
                    .projection
                    .get(&record.root)
                    .and_then(|root| root.get(&record.key))
                    != Some(&record.value)
            })
        });
        if wrong_edit {
            return Err(DecodeFault::InvalidOutput);
        }
        // A prepared edit returns one update; a read returns the merged tail.
        let merged_limit = if records.is_some() {
            UPDATE_BYTES
        } else {
            STATE_BYTES
        };
        let merged = binary(&reply.merged, merged_limit).map_err(|_| DecodeFault::InvalidOutput)?;
        Ok(Decoded {
            merged,
            projection: reply.projection,
            memory_limit: reply.memory_limit,
            child_pid: reply.pid,
        })
    }
    /// Prepares one immutable own update without committing it to any stream.
    pub fn prepare_own(
        &mut self,
        batch: UpdateBatch<'_>,
        records: &[OwnRecord],
        stop: Option<&AtomicBool>,
    ) -> Result<Decoded, DecodeFault> {
        if batch.namespace != Namespace::Own {
            return Err(DecodeFault::InvalidInput);
        }
        validate_own_records(records)?;
        self.decode_request(
            batch,
            Role::Commenter,
            Some(records),
            DecodeMode::Project,
            stop,
            Instant::now() + self.config.deadline,
        )
    }
    /// Prepare bounded deltas against the exact admitted content projection. The
    /// parent checks correlation and projection; only the child parses Yjs.
    pub fn prepare_content_batch(
        &mut self,
        batch: UpdateBatch<'_>,
        expected_base: &Value,
        edit: ContentEdit<'_>,
        stop: Option<&AtomicBool>,
    ) -> Result<PreparedContent, DecodeFault> {
        self.prepare_mutation(batch, expected_base, edit, None, None, stop)
    }
    /// [`Self::prepare_content_batch`] with the parent's own check of `edit.source`, so the
    /// edit's admission does not parse the same source again.
    pub(crate) fn prepare_checked_content_batch(
        &mut self,
        batch: UpdateBatch<'_>,
        expected_base: &Value,
        edit: ContentEdit<'_>,
        checked: &crate::page_check::Report,
        stop: Option<&AtomicBool>,
    ) -> Result<PreparedContent, DecodeFault> {
        self.prepare_mutation(batch, expected_base, edit, Some(checked), None, stop)
    }
    /// One structured action (a shell's or a page's work) against the exact admitted projection;
    /// the HTML source, layout and attachments stay as they are.
    pub fn prepare_structured_batch(
        &mut self,
        batch: UpdateBatch<'_>,
        expected_base: &Value,
        edit: &StructuredEdit,
        stop: Option<&AtomicBool>,
    ) -> Result<PreparedContent, DecodeFault> {
        self.prepare_mutation(
            batch,
            expected_base,
            ContentEdit {
                source: "",
                publisher_agent: None,
                layout: None,
                attachments: None,
            },
            None,
            Some(edit),
            stop,
        )
    }
    fn prepare_mutation(
        &mut self,
        batch: UpdateBatch<'_>,
        expected_base: &Value,
        edit: ContentEdit<'_>,
        checked: Option<&crate::page_check::Report>,
        structured: Option<&StructuredEdit>,
        stop: Option<&AtomicBool>,
    ) -> Result<PreparedContent, DecodeFault> {
        if self.blocked {
            return Err(DecodeFault::CleanupBlocked);
        }
        let deadline = Instant::now() + self.config.deadline;
        if batch.namespace != Namespace::Content
            || edit.source.len() > BASELINE_BYTES
            || edit
                .publisher_agent
                .is_some_and(|v| !valid_publisher_agent(v))
            || edit.layout.is_some_and(|v| !v.valid())
            || batch.updates.len() > UPDATES
            || batch
                .updates
                .iter()
                .map(|v| v.len())
                .try_fold(batch.baseline.len(), usize::checked_add)
                .is_none_or(|n| n > STATE_BYTES)
        {
            return Err(DecodeFault::InvalidInput);
        }
        validate_projection(Namespace::Content, expected_base)
            .map_err(|_| DecodeFault::InvalidInput)?;
        if let Some(change) = edit.attachments {
            change
                .validate(&tmt_colab_model::crypto::digest(edit.source.as_bytes()))
                .map_err(|_| DecodeFault::InvalidInput)?;
        }
        let expected = match structured {
            Some(structured) => edited_structured_projection(expected_base, structured)?.projection,
            None => edited_projection_checked(expected_base, edit, checked)?,
        };
        let wire = WireContentPreparation {
            version: 1,
            baseline: EncodedBytes(batch.baseline),
            updates: batch.updates.iter().map(|v| EncodedBytes(v)).collect(),
            expected_base,
            source: edit.source,
            publisher_agent: edit.publisher_agent,
            layout: edit.layout.cloned(),
            attachments: edit.attachments,
            structured: structured.cloned(),
        };
        let (input, hash) = SerializedInput::serialize(&wire)?.finish();
        let output = self.invoke(&input, ChildCommand::PrepareContent, stop, deadline, None)?;
        if !output.status.success() {
            return Err(DecodeFault::Rejected);
        }
        let reply: WirePreparedContent =
            serde_json::from_slice(&output.stdout).map_err(|_| DecodeFault::InvalidOutput)?;
        let mut prepared =
            admit_prepared_content(reply, &hash, &expected, expected == *expected_base)?;
        if structured.is_none() {
            prepared.scale = crate::edit_scale::EditScale::of(
                expected_base["html"].as_str().unwrap_or_default(),
                edit.source,
            );
        }
        Ok(prepared)
    }
    /// Produces once from a fresh document and checks materialization in the child.
    pub fn produce_baseline(
        &mut self,
        view: BaselineInput<'_>,
        stop: Option<&AtomicBool>,
    ) -> Result<Baseline, DecodeFault> {
        self.baseline(
            view,
            BaselineAction::Produce {
                chunk_bytes: None,
                shell: None,
                blocks: None,
            },
            stop,
        )
    }
    /// Like `produce_baseline`, plus the state as ordered updates of at most `CREATE_CHUNK_BYTES`
    /// of text each, for a new page whose source is larger than one update.
    pub fn produce_page(
        &mut self,
        view: BaselineInput<'_>,
        stop: Option<&AtomicBool>,
    ) -> Result<Baseline, DecodeFault> {
        self.baseline(
            view,
            BaselineAction::Produce {
                chunk_bytes: Some(CREATE_CHUNK_BYTES),
                shell: None,
                blocks: None,
            },
            stop,
        )
    }
    /// A shell uses the same baseline/commitment protocol, with structured metadata and an
    /// empty text container. Its bounded value fits one ordinary update for initial creation.
    pub fn produce_shell(
        &mut self,
        view: BaselineInput<'_>,
        shell: &Value,
        page: bool,
        stop: Option<&AtomicBool>,
    ) -> Result<Baseline, DecodeFault> {
        crate::shell::validate(shell).map_err(|_| DecodeFault::InvalidInput)?;
        if !view.source.is_empty()
            || view.attachments.is_some()
            || view.work.is_some()
            || view.page_state.is_some()
        {
            return Err(DecodeFault::InvalidInput);
        }
        self.baseline(
            view,
            BaselineAction::Produce {
                chunk_bytes: page.then_some(CREATE_CHUNK_BYTES),
                shell: Some(shell.clone()),
                blocks: None,
            },
            stop,
        )
    }
    /// A structured page: `meta.pageType = "blocks"` and the given blocks (`{}` for a new page).
    /// A new page has no text; a converted page keeps its old source as the frozen legacy `html`,
    /// which a new epoch carries over with the blocks, after compaction dropped the tombstones it
    /// no longer keeps.
    pub fn produce_blocks(
        &mut self,
        view: BaselineInput<'_>,
        blocks: &Value,
        page: bool,
        stop: Option<&AtomicBool>,
    ) -> Result<Baseline, DecodeFault> {
        crate::blocks::schema::validate(blocks).map_err(|_| DecodeFault::InvalidInput)?;
        // A page of blocks has no layout and is never a template; it keeps work, attachments, what
        // it was made from, a state, what it was converted from and, as a frozen legacy source, the
        // HTML it was converted from.
        if view.layout.is_some() || view.template.is_some() {
            return Err(DecodeFault::InvalidInput);
        }
        self.baseline(
            view,
            BaselineAction::Produce {
                chunk_bytes: page.then_some(CREATE_CHUNK_BYTES),
                shell: None,
                blocks: Some(blocks.clone()),
            },
            stop,
        )
    }
    /// Checks a received baseline against the authenticated source/title and hashes.
    /// The child reconstructs source from the update and checks its digest,
    /// avoiding two source copies in the bounded request.
    pub fn verify_baseline(
        &mut self,
        view: BaselineInput<'_>,
        update: &[u8],
        commitment: [u8; 32],
        stop: Option<&AtomicBool>,
    ) -> Result<Baseline, DecodeFault> {
        if update.len() > BASELINE_UPDATE_BYTES {
            return Err(DecodeFault::InvalidInput);
        }
        self.baseline(
            view,
            BaselineAction::Verify {
                update: URL_SAFE_NO_PAD.encode(update),
                commitment: URL_SAFE_NO_PAD.encode(commitment),
            },
            stop,
        )
    }
    pub(crate) fn verify_baseline_until(
        &mut self,
        view: BaselineInput<'_>,
        update: &[u8],
        commitment: [u8; 32],
        deadline: Instant,
    ) -> Result<Baseline, DecodeFault> {
        if update.len() > BASELINE_UPDATE_BYTES {
            return Err(DecodeFault::InvalidInput);
        }
        self.baseline_until(
            view,
            BaselineAction::Verify {
                update: URL_SAFE_NO_PAD.encode(update),
                commitment: URL_SAFE_NO_PAD.encode(commitment),
            },
            None,
            deadline,
        )
    }
    fn baseline(
        &mut self,
        view: BaselineInput<'_>,
        action: BaselineAction,
        stop: Option<&AtomicBool>,
    ) -> Result<Baseline, DecodeFault> {
        self.baseline_until(view, action, stop, Instant::now() + self.config.deadline)
    }
    fn baseline_until(
        &mut self,
        view: BaselineInput<'_>,
        action: BaselineAction,
        stop: Option<&AtomicBool>,
        deadline: Instant,
    ) -> Result<Baseline, DecodeFault> {
        let deadline = deadline.min(Instant::now() + self.config.deadline);
        if self.blocked {
            return Err(DecodeFault::CleanupBlocked);
        }
        validate_view(view.source, view.title, &view.source_digest)?;
        if let Some(list) = view.attachments {
            tmt_colab_model::attachment::validate_attachment_list(
                list.as_slice(),
                tmt_colab_model::attachment::DOCUMENT_ATTACHMENTS,
                None,
            )
            .map_err(|_| DecodeFault::InvalidInput)?;
        }
        if view.creation_recipient.is_some_and(|v| !v.valid()) {
            return Err(DecodeFault::InvalidInput);
        }
        if view.page_state.is_some_and(|v| !valid_page_state(v)) {
            return Err(DecodeFault::InvalidInput);
        }
        if view.icon.is_some_and(|v| !crate::page_state::valid_icon(v)) {
            return Err(DecodeFault::InvalidInput);
        }
        if view.work.is_some_and(|v| crate::work::validate(v).is_err()) {
            return Err(DecodeFault::InvalidInput);
        }
        if view
            .creator
            .is_some_and(|v| crate::question_registry::validate_creator(v).is_err())
            || view
                .questions
                .is_some_and(|v| crate::question_registry::validate(v).is_err())
            || view
                .template
                .is_some_and(|v| crate::template_marks::validate_template(v).is_err())
            || view
                .from_template
                .is_some_and(|v| crate::template_marks::validate_from(v).is_err())
        {
            return Err(DecodeFault::InvalidInput);
        }
        if view.layout.is_some_and(|v| !v.valid()) {
            return Err(DecodeFault::InvalidInput);
        }
        if view.converted_at.is_some_and(|v| !valid_time_ms(v))
            || view.legacy_layout.is_some_and(|v| !valid_legacy_layout(v))
            || (view.legacy_layout.is_some() && view.converted_at.is_none())
            || (view.converted_at.is_some()
                && matches!(&action, BaselineAction::Produce { blocks: None, .. }))
        {
            return Err(DecodeFault::InvalidInput);
        }
        if view
            .original_author
            .is_some_and(|v| !valid_publisher_agent(v))
        {
            return Err(DecodeFault::InvalidInput);
        }
        if view
            .publisher_agent
            .is_some_and(|v| !valid_publisher_agent(v))
        {
            return Err(DecodeFault::InvalidInput);
        }
        let expected = match &action {
            BaselineAction::Produce { .. } => None,
            BaselineAction::Verify { update, commitment } => {
                Some((update.clone(), commitment.clone()))
            }
        };
        let command = match &action {
            BaselineAction::Produce {
                chunk_bytes: None, ..
            } => ChildCommand::BaselineProduce,
            BaselineAction::Produce {
                chunk_bytes: Some(_),
                ..
            } => ChildCommand::BaselinePage,
            BaselineAction::Verify { .. } => ChildCommand::BaselineVerify,
        };
        let input = serde_json::to_vec(&WireBaseline {
            creator: view.creator.cloned(),
            questions: view.questions.cloned(),
            template: view.template.cloned(),
            from_template: view.from_template.cloned(),
            attachments: view.attachments.cloned(),
            version: 1,
            source: if matches!(action, BaselineAction::Produce { .. }) {
                URL_SAFE_NO_PAD.encode(view.source)
            } else {
                String::new()
            },
            title: view.title.into(),
            publisher_agent: view.publisher_agent.map(str::to_owned),
            original_author: view.original_author.map(str::to_owned),
            creation_recipient: view.creation_recipient.cloned(),
            layout: view.layout.cloned(),
            work: view.work.cloned(),
            page_state: view.page_state.cloned(),
            icon: view.icon.cloned(),
            resources: view.resources.cloned(),
            work_fields: view
                .work_fields
                .map(|meta| {
                    Value::Object(
                        crate::page_state::WORK_FIELDS
                            .into_iter()
                            .filter_map(|key| {
                                meta.get(key).map(|value| (key.to_owned(), value.clone()))
                            })
                            .collect(),
                    )
                })
                .filter(|value| value.as_object().is_some_and(|fields| !fields.is_empty())),
            converted_at: view.converted_at.cloned(),
            legacy_layout: view.legacy_layout.cloned(),
            source_digest: URL_SAFE_NO_PAD.encode(view.source_digest),
            action,
        })
        .map_err(|_| DecodeFault::InvalidInput)?;
        let output = self.invoke(&input, command, stop, deadline, None)?;
        if !output.status.success() {
            return Err(DecodeFault::Rejected);
        }
        let reply: WireBaselineResult =
            serde_json::from_slice(&output.stdout).map_err(|_| DecodeFault::InvalidOutput)?;
        if reply.version != 1
            || reply.input_hash != URL_SAFE_NO_PAD.encode(Sha256::digest(&input))
            || reply.pid == 0
            || reply.memory_limit != memory_limit()
            || reply.source_digest != URL_SAFE_NO_PAD.encode(view.source_digest)
        {
            return Err(DecodeFault::InvalidOutput);
        }
        if expected.is_some_and(|(update, commitment)| {
            reply.update != update || reply.commitment != commitment
        }) {
            return Err(DecodeFault::InvalidOutput);
        }
        let update =
            binary(&reply.update, BASELINE_UPDATE_BYTES).map_err(|_| DecodeFault::InvalidOutput)?;
        let commitment = baseline_commitment(view.source, &update)?;
        if reply.commitment != URL_SAFE_NO_PAD.encode(commitment) {
            return Err(DecodeFault::InvalidOutput);
        }
        let chunks = reply
            .chunks
            .iter()
            .map(|chunk| binary(chunk, UPDATE_BYTES).map_err(|_| DecodeFault::InvalidOutput))
            .collect::<Result<Vec<_>, _>>()?;
        if chunks.len() > WRITE_TAIL_UPDATES {
            return Err(DecodeFault::InvalidOutput);
        }
        Ok(Baseline {
            update,
            chunks,
            source_digest: view.source_digest,
            commitment,
            memory_limit: reply.memory_limit,
            child_pid: reply.pid,
        })
    }
    fn invoke(
        &mut self,
        input: &[u8],
        command: ChildCommand,
        stop: Option<&AtomicBool>,
        deadline: Instant,
        parent_timing: Option<ParentTiming>,
    ) -> Result<tmt_invoke::Output, DecodeFault> {
        if input.len() > STREAM_BYTES {
            return Err(DecodeFault::InvalidInput);
        }
        let mut args = vec!["__decoder".into()];
        match command {
            ChildCommand::ContentDecode
            | ChildCommand::OwnDecode
            | ChildCommand::ContentMerge
            | ChildCommand::ContentRebuild
            | ChildCommand::OwnMerge
            | ChildCommand::OwnEdit => {}
            ChildCommand::BaselineProduce
            | ChildCommand::BaselinePage
            | ChildCommand::BaselineVerify => args.push("baseline".into()),
            ChildCommand::PrepareContent => args.push("prepare-content".into()),
        }
        let started = Instant::now();
        let remaining = deadline.saturating_duration_since(started);
        tmt_invoke::invoke(
            Request {
                program: &self.config.program,
                args: &args,
                input,
                deadline,
                max_stream_bytes: STREAM_BYTES,
                launch: LaunchOptions {
                    environment: EnvironmentPolicy::ClearAllowlist(&[]),
                    ..Default::default()
                },
            },
            stop,
        )
        .map_err(|e| {
            invocation_failure(
                &mut self.blocked,
                e,
                InvocationObservation {
                    command,
                    input_bytes: input.len(),
                    remaining,
                    elapsed: started.elapsed(),
                    parent_timing,
                },
                tmt_cli_style::stream::stderr,
            )
        })
    }
}
#[derive(Clone, Copy)]
struct ParentTiming {
    wire: Duration,
    json: Duration,
    hash: Duration,
}
impl ParentTiming {
    fn from_samples([before_wire, after_wire, after_json, after_hash]: [Instant; 4]) -> Self {
        Self {
            wire: after_wire.duration_since(before_wire),
            json: after_json.duration_since(after_wire),
            hash: after_hash.duration_since(after_json),
        }
    }
}
struct InvocationObservation {
    command: ChildCommand,
    input_bytes: usize,
    remaining: Duration,
    elapsed: Duration,
    parent_timing: Option<ParentTiming>,
}
fn invocation_failure<W: std::io::Write>(
    blocked: &mut bool,
    error: tmt_invoke::InvokeError,
    observation: InvocationObservation,
    writer: impl FnOnce() -> W,
) -> DecodeFault {
    *blocked = cleanup_blocks(&error.cleanup);
    write_invocation_failure(&mut writer(), &error, observation);
    DecodeFault::Invoke(error)
}
fn write_invocation_failure(
    writer: &mut impl std::io::Write,
    error: &tmt_invoke::InvokeError,
    observation: InvocationObservation,
) {
    use std::io::{Cursor, Write};
    use tmt_invoke::{FailureKind, Phase, Stream};
    let kind = match error.kind {
        FailureKind::Spawn => "spawn",
        FailureKind::Deadline => "deadline",
        FailureKind::Interrupted => "interrupted",
        FailureKind::OutputLimit(Stream::Stdout) => "stdout-limit",
        FailureKind::OutputLimit(Stream::Stderr) => "stderr-limit",
        FailureKind::Io(Phase::OpenPipes) => "io-open-pipes",
        FailureKind::Io(Phase::Communicate) => "io-communicate",
        FailureKind::Io(Phase::Wait) => "io-wait",
    };
    let cleanup = match &error.cleanup {
        Cleanup::NotStarted => "not-started",
        Cleanup::Confirmed => "confirmed",
        Cleanup::CallerOwned => "caller-owned",
        Cleanup::Unconfirmed(_) => "unconfirmed",
    };
    let mut bytes = [0; 512];
    let mut record = Cursor::new(bytes.as_mut_slice());
    // Static labels and numbers only. A record/stream write failure is supplementary.
    if (|| -> std::io::Result<()> {
        write!(
            record,
            "colab decoder failure phase={} input_bytes={} remaining_ns={} invocation_ns={} kind={} cleanup={}",
            observation.command.phase(),
            observation.input_bytes,
            observation.remaining.as_nanos(),
            observation.elapsed.as_nanos(),
            kind,
            cleanup
        )?;
        if let Some(parent) = observation.parent_timing {
            write!(
                record,
                " wire_ns={} json_ns={} hash_ns={}",
                parent.wire.as_nanos(),
                parent.json.as_nanos(),
                parent.hash.as_nanos()
            )?;
        }
        writeln!(record)
    })()
    .is_ok()
    {
        let length = record.position() as usize;
        if let Some(record) = bytes.get(..length) {
            let _ = writer.write_all(record);
        }
    }
}
fn cleanup_blocks(cleanup: &Cleanup) -> bool {
    !matches!(cleanup, Cleanup::NotStarted | Cleanup::Confirmed)
}
struct SerializedInput {
    bytes: Vec<u8>,
    hash: Sha256,
}
impl SerializedInput {
    fn serialize(value: &(impl Serialize + ?Sized)) -> Result<Self, DecodeFault> {
        let mut input = Self {
            bytes: Vec::with_capacity(128),
            hash: Sha256::new(),
        };
        serde_json::to_writer(&mut input, value).map_err(|_| DecodeFault::InvalidInput)?;
        Ok(input)
    }
    fn finish(self) -> (Vec<u8>, String) {
        (self.bytes, URL_SAFE_NO_PAD.encode(self.hash.finalize()))
    }
}
impl std::io::Write for SerializedInput {
    fn write(&mut self, bytes: &[u8]) -> std::io::Result<usize> {
        self.bytes.extend_from_slice(bytes);
        self.hash.update(bytes);
        Ok(bytes.len())
    }
    fn flush(&mut self) -> std::io::Result<()> {
        Ok(())
    }
}
struct EncodedBytes<'a>(&'a [u8]);
impl Serialize for EncodedBytes<'_> {
    fn serialize<S: serde::Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
        let length = base64::encoded_len(self.0.len(), false)
            .and_then(|length| length.checked_add(2))
            .ok_or_else(|| serde::ser::Error::custom("encoded decoder field length overflow"))?;
        let mut quoted = String::with_capacity(length);
        quoted.push('"');
        URL_SAFE_NO_PAD.encode_string(self.0, &mut quoted);
        quoted.push('"');
        quoted_base64_fragment(&quoted)
            .map_err(serde::ser::Error::custom)?
            .serialize(serializer)
    }
}

fn quoted_base64_fragment(quoted: &str) -> Result<&serde_json::value::RawValue, DecodeFault> {
    let encoded = quoted
        .strip_prefix('"')
        .and_then(|value| value.strip_suffix('"'))
        .ok_or(DecodeFault::InvalidInput)?;
    // Check the canonical alphabet, padding and trailing bits before raw serialization.
    // Each full chunk ends on a base64 quartet, so scratch space stays fixed.
    const ENCODED_CHUNK: usize = 4096;
    let mut scratch = [0; ENCODED_CHUNK / 4 * 3];
    for chunk in encoded.as_bytes().chunks(ENCODED_CHUNK) {
        URL_SAFE_NO_PAD
            .decode_slice(chunk, &mut scratch)
            .map_err(|_| DecodeFault::InvalidInput)?;
    }
    serde_json::from_str(quoted).map_err(|_| DecodeFault::InvalidInput)
}
#[derive(Serialize, Deserialize)]
#[serde(transparent)]
struct BorrowedWireText<'a>(#[serde(borrow)] std::borrow::Cow<'a, str>);
impl std::ops::Deref for BorrowedWireText<'_> {
    type Target = str;
    fn deref(&self) -> &str {
        &self.0
    }
}
#[derive(Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
struct WireBatch<B = String> {
    version: u8,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    records: Option<Vec<OwnRecord>>,
    namespace: Namespace,
    baseline: B,
    updates: Vec<B>,
    /// Merge the updates and return them, without projecting the document: a device's own
    /// stream may depend on structs another device wrote, so alone it is not a complete page.
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    merge_only: bool,
    /// Re-encode only a self-contained original writer content stream; never a shared document.
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    rebuild: bool,
}
#[derive(Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
struct WireResult<B = String> {
    version: u8,
    namespace: Namespace,
    input_hash: String,
    merged: B,
    projection: Value,
    memory_limit: MemoryLimit,
    pid: u32,
}
#[derive(Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
struct WireContentPreparation<
    S = String,
    V = Value,
    B = String,
    C = tmt_colab_model::attachment::DocumentChange,
> {
    #[serde(default, skip_serializing_if = "Option::is_none")]
    structured: Option<StructuredEdit>,
    version: u8,
    baseline: B,
    updates: Vec<B>,
    expected_base: V,
    source: S,
    publisher_agent: Option<S>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    layout: Option<PageLayout>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    attachments: Option<C>,
}
struct StructuredProjection {
    projection: Value,
    block_steps: Option<Vec<crate::blocks::ops::Step>>,
}

fn edited_structured_projection(
    base: &Value,
    edit: &StructuredEdit,
) -> Result<StructuredProjection, DecodeFault> {
    let shell = base["meta"]["pageType"].as_str() == Some("shell");
    // An ordinary page has no `pageType`; a page of blocks also carries questions, a creator, a
    // state and work (a sub-page list and a summary), but never a template.
    let ordinary = base["meta"].get("pageType").is_none();
    let mut expected = base.clone();
    let mut block_steps = None;
    match edit.kind {
        StructuredKind::Conversion if edit.action == "page.convert" => {
            expected = crate::conversion::project(base, &edit.body)?;
        }
        StructuredKind::Conversion if edit.action == "page.revert" => {
            expected = crate::conversion::revert(base, &edit.body)?;
        }
        StructuredKind::Blocks if base["meta"]["pageType"].as_str() == Some("blocks") => {
            let crate::blocks::ops::Applied { next, steps, .. } =
                crate::blocks::ops::apply(&base["blocks"], &edit.body, &edit.attribution)
                    .map_err(|_| DecodeFault::InvalidInput)?;
            block_steps = Some(steps);
            // An attach or detach rides in the same publication, bound to the page's html root
            // (empty, or the frozen legacy source); the references the batch adds must resolve.
            let change = crate::blocks::attachments::change(&edit.body)
                .map_err(|_| DecodeFault::InvalidInput)?;
            let current = attachment_descriptors(&base["meta"])?;
            let source = base["html"].as_str().ok_or(DecodeFault::InvalidInput)?;
            if let Some(list) = crate::blocks::attachments::admit(
                &base["blocks"],
                &next,
                &current,
                change.as_ref(),
                &tmt_colab_model::crypto::digest(source.as_bytes()),
            )
            .map_err(|_| DecodeFault::InvalidInput)?
            {
                write_attachment_list(
                    expected["meta"]
                        .as_object_mut()
                        .ok_or(DecodeFault::InvalidInput)?,
                    &list,
                )?;
            }
            // A question block registers in the same publication that adds it.
            if let Some(questions) = crate::blocks::questions::register(
                &base["meta"],
                &base["blocks"],
                &next,
                &edit.attribution,
            )
            .map_err(|_| DecodeFault::InvalidInput)?
            {
                expected["meta"]["questions"] = questions;
            }
            expected["blocks"] = next;
        }
        StructuredKind::Shell if shell => {
            expected["meta"]["shell"] = crate::shell::apply(
                &base["meta"]["shell"],
                &edit.action,
                &edit.body,
                &edit.attribution,
            )
            .map_err(|_| DecodeFault::InvalidInput)?;
        }
        StructuredKind::Work if !shell => {
            let stored = base["meta"].get("work");
            let next = crate::work::apply(
                stored.unwrap_or(&crate::work::empty()),
                &edit.action,
                &edit.body,
                &edit.attribution,
            )
            .map_err(|_| DecodeFault::InvalidInput)?;
            // A page with no work yet is not given an empty value by an action that adds none.
            if stored.is_some() || next != crate::work::empty() {
                expected["meta"]["work"] = next;
            }
        }
        StructuredKind::Questions if !shell => {
            expected["meta"]["questions"] = crate::question_registry::apply_to_page(
                &base["meta"],
                &edit.action,
                &edit.body,
                &edit.attribution,
            )
            .map_err(|_| DecodeFault::InvalidInput)?;
        }
        StructuredKind::Creator if !shell && edit.action == "creator.set" => {
            expected["meta"]["creator"] =
                crate::question_registry::set_creator(&edit.body, &edit.attribution)
                    .map_err(|_| DecodeFault::InvalidInput)?;
        }
        StructuredKind::Title if edit.action == "page.title" => {
            expected["meta"]["title"] = serde_json::json!(
                crate::page_state::validate_title(&edit.action, &edit.body)
                    .map_err(|_| DecodeFault::InvalidInput)?
            );
        }
        StructuredKind::Icon if edit.action == "page.icon" => {
            match crate::page_state::validate_icon(&edit.action, &edit.body)
                .map_err(|_| DecodeFault::InvalidInput)?
            {
                Some(icon) => expected["meta"]["icon"] = serde_json::json!(icon),
                None => {
                    if let Some(meta) = expected["meta"].as_object_mut() {
                        meta.remove("icon");
                    }
                }
            }
        }
        StructuredKind::Resources if !shell && edit.action == "page.resource" => {
            let next = crate::resources::apply(
                base["meta"].get("resources"),
                &edit.body,
                &edit.attribution,
            )
            .map_err(|fault| match fault {
                crate::resources::Fault::Invalid => DecodeFault::InvalidInput,
                crate::resources::Fault::Capacity => DecodeFault::Capacity,
            })?;
            let meta = expected["meta"]
                .as_object_mut()
                .ok_or(DecodeFault::InvalidInput)?;
            if let Some(resources) = next {
                meta.insert("resources".into(), resources);
            } else {
                meta.remove("resources");
            }
        }
        StructuredKind::PageState if !shell && edit.action == "page.state" => {
            crate::page_state::validate_action(&edit.action, &edit.body)
                .map_err(|_| DecodeFault::InvalidInput)?;
            let state = &edit.body["state"];
            if base["meta"].get("pageState").is_some() || state.as_str() != Some("todo") {
                expected["meta"]["pageState"] = state.clone();
            }
        }
        StructuredKind::WorkFields if !shell && edit.action == "page.set" => {
            crate::page_state::validate_work_edit(&edit.body)
                .map_err(|_| DecodeFault::InvalidInput)?;
            let meta = expected["meta"]
                .as_object_mut()
                .ok_or(DecodeFault::InvalidInput)?;
            for (key, value) in edit.body.as_object().ok_or(DecodeFault::InvalidInput)? {
                if value.is_null() {
                    meta.remove(key);
                } else {
                    meta.insert(key.clone(), value.clone());
                }
            }
        }
        StructuredKind::Template if ordinary => {
            match crate::template_marks::apply(&edit.action, &edit.body)
                .map_err(|_| DecodeFault::InvalidInput)?
            {
                Some(mark) => expected["meta"]["template"] = mark,
                None => {
                    expected["meta"]
                        .as_object_mut()
                        .ok_or(DecodeFault::InvalidInput)?
                        .remove("template");
                }
            }
        }
        _ => return Err(DecodeFault::InvalidInput),
    }
    Ok(StructuredProjection {
        projection: expected,
        block_steps,
    })
}
#[derive(Serialize, Deserialize)]
#[serde(tag = "kind", rename_all = "lowercase", deny_unknown_fields)]
enum WireContentBatch<B = String> {
    Noop,
    Updates { updates: Vec<B> },
}
#[derive(Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
struct WirePreparedContent<B = String> {
    version: u8,
    input_hash: String,
    batch: WireContentBatch<B>,
    projection: Value,
    memory_limit: MemoryLimit,
    pid: u32,
}
fn edited_projection(base: &Value, edit: ContentEdit<'_>) -> Result<Value, DecodeFault> {
    edited_projection_checked(base, edit, None)
}
/// [`edited_projection`], admitting the edit with the parent's check of its source when given.
fn edited_projection_checked(
    base: &Value,
    edit: ContentEdit<'_>,
    checked: Option<&crate::page_check::Report>,
) -> Result<Value, DecodeFault> {
    let base_source = base["html"].as_str().ok_or(DecodeFault::InvalidInput)?;
    match checked {
        Some(report) => crate::question_registry::admit_checked(report, base_source, &base["meta"]),
        None => crate::question_registry::admit_edit(edit.source, base_source, &base["meta"]),
    }
    .map_err(|_| DecodeFault::InvalidInput)?;
    // A source replacement never converts structured content into HTML.
    if base["meta"].get("pageType").is_some() {
        return Err(DecodeFault::InvalidInput);
    }
    let mut expected = serde_json::json!({
        "html": edit.source,
        "meta": base["meta"].clone(),
    });
    let meta = expected["meta"]
        .as_object_mut()
        .expect("validated content metadata");
    if let Some(agent) = edit.publisher_agent {
        meta.insert("publisherAgent".into(), Value::String(agent.into()));
    } else {
        meta.remove("publisherAgent");
    }
    if let Some(layout) = edit.layout {
        meta.insert("layout".into(), Value::String(layout.kind.as_str().into()));
        match &layout.reason {
            Some(reason) => meta.insert("layoutReason".into(), Value::String(reason.clone())),
            None => meta.remove("layoutReason"),
        };
    }
    if let Some(change) = edit.attachments.filter(|change| !change.is_empty()) {
        let current = attachment_descriptors(&Value::Object(meta.clone()))?;
        let next = change
            .apply(&current)
            .map_err(|_| DecodeFault::InvalidInput)?;
        // A set may not make a short reference of the source it saves ambiguous (#6201).
        let shared = crate::attachments::prefix::newly_shared(&current, &next);
        if !shared.is_empty() {
            let named = |token: &str| shared.contains(token);
            let ambiguous = match checked {
                Some(report) => report.references.iter().any(|r| named(&r.token)),
                None => crate::page_check::check(edit.source)
                    .map_err(|_| DecodeFault::InvalidInput)?
                    .references
                    .iter()
                    .any(|r| named(&r.token)),
            };
            if ambiguous {
                return Err(DecodeFault::InvalidInput);
            }
        }
        write_attachment_list(meta, &next)?;
    }
    Ok(expected)
}
/// The descriptors a page's `meta.attachments` holds (none when it has no list).
fn attachment_descriptors(
    meta: &Value,
) -> Result<Vec<tmt_colab_model::attachment::Descriptor>, DecodeFault> {
    match meta.get("attachments") {
        Some(list) => serde_json::from_value(list.clone()).map_err(|_| DecodeFault::InvalidInput),
        None => Ok(Vec::new()),
    }
}
/// Store the list a change produced: an empty list leaves the key absent (the no-attachment
/// grammar).
fn write_attachment_list(
    meta: &mut serde_json::Map<String, Value>,
    list: &[tmt_colab_model::attachment::Descriptor],
) -> Result<(), DecodeFault> {
    if list.is_empty() {
        meta.remove("attachments");
    } else {
        meta.insert(
            "attachments".into(),
            serde_json::to_value(list).map_err(|_| DecodeFault::InvalidInput)?,
        );
    }
    Ok(())
}
fn admit_prepared_content(
    reply: WirePreparedContent,
    input_hash: &str,
    expected: &Value,
    noop: bool,
) -> Result<PreparedContent, DecodeFault> {
    if reply.version != 1
        || reply.input_hash != input_hash
        || reply.pid == 0
        || reply.memory_limit != memory_limit()
        || reply.projection != *expected
        || serde_json::to_vec(&reply.projection)
            .map_err(|_| DecodeFault::InvalidOutput)?
            .len()
            > STATE_BYTES
    {
        return Err(DecodeFault::InvalidOutput);
    }
    validate_projection(Namespace::Content, &reply.projection)?;
    let batch = match reply.batch {
        WireContentBatch::Noop if noop => ContentBatch::Noop,
        WireContentBatch::Updates { updates } if !noop => {
            if updates.is_empty() || updates.len() > WRITE_TAIL_UPDATES {
                return Err(DecodeFault::InvalidOutput);
            }
            let updates = updates
                .iter()
                .map(|v| binary(v, UPDATE_BYTES).map_err(|_| DecodeFault::InvalidOutput))
                .collect::<Result<Vec<_>, _>>()?;
            if updates.iter().any(Vec::is_empty)
                || updates.iter().map(Vec::len).sum::<usize>() > WRITE_TAIL_BYTES
            {
                return Err(DecodeFault::InvalidOutput);
            }
            ContentBatch::Updates(updates)
        }
        _ => return Err(DecodeFault::InvalidOutput),
    };
    Ok(PreparedContent {
        batch,
        projection: reply.projection,
        memory_limit: reply.memory_limit,
        child_pid: reply.pid,
        scale: crate::edit_scale::EditScale::NONE,
        receipt: None,
    })
}
// A full baseline is not a 256 KiB stream update. Allow source, title and
// bounded update-v1 framing, within the decoder's stream cap.
pub const BASELINE_TITLE_BYTES: usize = 256 * 1024;
pub const BASELINE_UPDATE_BYTES: usize = STATE_BYTES + BASELINE_TITLE_BYTES + 1024;
#[derive(Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
struct WireBaseline {
    #[serde(default, skip_serializing_if = "Option::is_none")]
    creator: Option<Value>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    questions: Option<Value>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    template: Option<Value>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    from_template: Option<Value>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    original_author: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    attachments: Option<tmt_colab_model::attachment::DocumentAttachments>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    creation_recipient: Option<CreationRecipient>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    layout: Option<PageLayout>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    work: Option<Value>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    page_state: Option<Value>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    icon: Option<Value>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    resources: Option<Value>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    work_fields: Option<Value>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    converted_at: Option<Value>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    legacy_layout: Option<Value>,
    version: u8,
    source: String,
    title: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    publisher_agent: Option<String>,
    source_digest: String,
    action: BaselineAction,
}
#[derive(Serialize, Deserialize)]
#[serde(tag = "mode", rename_all = "lowercase", deny_unknown_fields)]
enum BaselineAction {
    Produce {
        #[serde(default, skip_serializing_if = "Option::is_none")]
        chunk_bytes: Option<usize>,
        #[serde(default, skip_serializing_if = "Option::is_none")]
        shell: Option<Value>,
        /// A structured page: `meta.pageType = "blocks"`, these blocks (`{}` for a new page; a
        /// compacted page's kept blocks) and its `html` (empty, or the frozen legacy source).
        #[serde(default, skip_serializing_if = "Option::is_none")]
        blocks: Option<Value>,
    },
    Verify {
        update: String,
        commitment: String,
    },
}
#[derive(Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
struct WireBaselineResult {
    version: u8,
    input_hash: String,
    update: String,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    chunks: Vec<String>,
    source_digest: String,
    commitment: String,
    memory_limit: MemoryLimit,
    pid: u32,
}
fn validate_view(source: &[u8], title: &str, digest: &[u8]) -> Result<(), DecodeFault> {
    if source.len() > BASELINE_BYTES
        || title.len() > BASELINE_TITLE_BYTES
        || std::str::from_utf8(source).is_err()
        || Sha256::digest(source).as_slice() != digest
    {
        return Err(DecodeFault::InvalidInput);
    }
    Ok(())
}
fn baseline_commitment(source: &[u8], update: &[u8]) -> Result<[u8; 32], DecodeFault> {
    let framed = tmt_colab_model::framing::frame(&[b"tmt-colab-baseline-v1", b"1", source, update])
        .map_err(|_| DecodeFault::InvalidInput)?;
    Ok(Sha256::digest(framed).into())
}
fn binary(value: &str, limit: usize) -> Result<Vec<u8>, DecodeFault> {
    if value.len() > limit.div_ceil(3) * 4 {
        return Err(DecodeFault::InvalidInput);
    }
    let bytes = URL_SAFE_NO_PAD
        .decode(value)
        .map_err(|_| DecodeFault::InvalidInput)?;
    // The pinned URL_SAFE_NO_PAD engine rejects padding and nonzero trailing bits.
    if bytes.len() > limit {
        return Err(DecodeFault::InvalidInput);
    }
    Ok(bytes)
}
fn validate_projection(namespace: Namespace, value: &Value) -> Result<(), DecodeFault> {
    let roots = value.as_object().ok_or(DecodeFault::InvalidOutput)?;
    match namespace {
        Namespace::Content => {
            let meta = roots
                .get("meta")
                .and_then(Value::as_object)
                .ok_or(DecodeFault::InvalidOutput)?;
            let page_type = meta.get("pageType").and_then(Value::as_str);
            let blocks = page_type == Some("blocks");
            // A page of blocks has the `blocks` root and no other page has it.
            if roots.len() != 2 + usize::from(blocks)
                || roots
                    .get("html")
                    .and_then(Value::as_str)
                    .is_none_or(|v| v.len() > STATE_BYTES)
                || (blocks
                    && roots
                        .get("blocks")
                        .is_none_or(|v| crate::blocks::schema::validate(v).is_err()))
            {
                return Err(DecodeFault::InvalidOutput);
            }
            if meta.iter().any(|(k, v)| match k.as_str() {
                "title" => !v.is_string(),
                "publisherAgent" | "originalAuthor" => {
                    v.as_str().is_none_or(|v| !valid_publisher_agent(v))
                }
                "creationRecipient" => {
                    !serde_json::from_value::<CreationRecipient>(v.clone()).is_ok_and(|v| v.valid())
                }
                "creator" => crate::question_registry::validate_creator(v).is_err(),
                "questions" => crate::question_registry::validate(v).is_err(),
                "template" => crate::template_marks::validate_template(v).is_err(),
                "fromTemplate" => crate::template_marks::validate_from(v).is_err(),
                "attachments" => !serde_json::from_value::<
                    tmt_colab_model::attachment::DocumentAttachments,
                >(v.clone())
                .is_ok_and(|list| {
                    tmt_colab_model::attachment::validate_attachment_list(
                        list.as_slice(),
                        tmt_colab_model::attachment::DOCUMENT_ATTACHMENTS,
                        None,
                    )
                    .is_ok()
                }),
                "layout" => v.as_str().and_then(LayoutKind::parse).is_none(),
                "layoutReason" => v.as_str().is_none_or(|v| !valid_layout_reason(v)),
                "pageType" => !matches!(v.as_str(), Some("shell" | "blocks")),
                "convertedAt" => !valid_time_ms(v),
                "legacyLayout" => !valid_legacy_layout(v),
                "shell" => crate::shell::validate(v).is_err(),
                "work" => crate::work::validate(v).is_err(),
                "pageState" => !valid_page_state(v),
                "icon" => !crate::page_state::valid_icon(v),
                "resources" => !crate::resources::valid(v),
                "owner" | "priority" | "next" | "blocked" | "team" | "agent" => {
                    !crate::page_state::valid_work_field(k, v)
                }
                _ => true,
            }) {
                return Err(DecodeFault::InvalidOutput);
            }
            // The reason belongs to a canvas and to nothing else; a dashboard has no layout.
            if meta.contains_key("layoutReason")
                != (meta.get("layout").and_then(Value::as_str) == Some("canvas"))
                || (meta.contains_key("shell") && meta.contains_key("layout"))
            {
                return Err(DecodeFault::InvalidOutput);
            }
            // Work belongs to a page that is not a dashboard; a shell keeps its own summary.
            let shell = page_type == Some("shell");
            if meta.contains_key("shell") != shell
                || (shell
                    && [
                        "work",
                        "creator",
                        "questions",
                        "template",
                        "fromTemplate",
                        "pageState",
                        "resources",
                        "owner",
                        "priority",
                        "next",
                        "blocked",
                        "team",
                        "agent",
                    ]
                    .iter()
                    .any(|key| meta.contains_key(*key)))
                // A page of blocks keeps no template and no layout; it may keep work, attachments
                // and what it was made from, as an ordinary page does, and the HTML it was
                // converted from as a frozen legacy source (never rendered or written); it alone
                // carries the conversion timestamp.
                || (blocks
                    && ["template", "layout", "layoutReason"]
                        .iter()
                        .any(|key| meta.contains_key(*key)))
                || (!blocks && meta.contains_key("convertedAt"))
                || (meta.contains_key("legacyLayout") && (!blocks || !meta.contains_key("convertedAt")))
                || (shell && roots["html"].as_str() != Some(""))
                || (shell && meta.contains_key("attachments"))
            {
                return Err(DecodeFault::InvalidOutput);
            }
        }
        Namespace::Own => {
            let Some(threads) = roots.get("threads").and_then(Value::as_object) else {
                return Err(DecodeFault::InvalidOutput);
            };
            let Some(messages) = roots.get("messages").and_then(Value::as_object) else {
                return Err(DecodeFault::InvalidOutput);
            };
            if roots.len() != 4
                || ["threads", "messages", "intents", "replies"]
                    .iter()
                    .any(|k| !roots.get(*k).is_some_and(Value::is_object))
                || threads.len() > 1000
            {
                return Err(DecodeFault::InvalidOutput);
            }
            for root in ["threads", "intents", "messages", "replies"] {
                for (key, value) in roots[root].as_object().ok_or(DecodeFault::InvalidOutput)? {
                    crate::threads::validate_record(root, key, value)
                        .map_err(|_| DecodeFault::InvalidOutput)?;
                    crate::ask::validate_record(root, key, value)
                        .map_err(|_| DecodeFault::InvalidOutput)?;
                    crate::attachments::validate_attachment_record(root, key, value)
                        .map_err(|_| DecodeFault::InvalidOutput)?;
                    crate::edit_request::validate_record(root, key, value)
                        .map_err(|_| DecodeFault::InvalidOutput)?;
                    crate::edit_lock::validate_record(root, key, value)
                        .map_err(|_| DecodeFault::InvalidOutput)?;
                }
            }
            crate::edit_lock::validate_limits(value).map_err(|_| DecodeFault::InvalidOutput)?;
            for message in messages.values() {
                if message
                    .get("body")
                    .is_some_and(|v| v.as_str().is_none_or(|v| v.len() > 16 * 1024))
                {
                    return Err(DecodeFault::InvalidOutput);
                }
            }
        }
    }
    Ok(())
}
/// Private stdin/stdout protocol, called before CLI routing or any data-root access.
pub fn child_main() -> std::process::ExitCode {
    if std::env::args().nth(1).as_deref() != Some("__decoder") {
        return std::process::ExitCode::FAILURE;
    }
    child::run()
}
#[cfg(test)]
mod tests;

/// A time in milliseconds: a non-negative integer a browser number holds exactly.
fn valid_time_ms(value: &Value) -> bool {
    value.is_u64() && crate::closed::integer(value).is_ok()
}
