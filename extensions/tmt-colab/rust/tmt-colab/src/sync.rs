//! Externally driven WebSocket sync. The caller authenticates the principal and
//! upgrades the socket; this module never owns HTTP, cookies, keys or Yjs state.
mod edit_requests;
pub(crate) mod wire;
use crate::{
    cloud_sync::{ActivePage, PageRef},
    limits,
    store::{self, Accepted, Store, StreamScope},
};
use serde::Serialize;
use std::{
    collections::{HashMap, VecDeque},
    io::{Read, Write},
    sync::{Arc, Mutex},
    time::{Duration, Instant},
};
use tmt_colab_model::{crypto, object, payload, statement, values};
use tungstenite::{
    Message, WebSocket,
    protocol::{CloseFrame, Role, WebSocketConfig, frame::coding::CloseCode},
};
use wire::Frame;
pub use wire::SyncScope;

/// A combine of the root-local stream that ran with a commit: whose stream, and the sequence its
/// checkpoints now cover.
pub struct Combined {
    pub stream: String,
    pub through: u64,
}
/// What one commit under the writer produced: the publication, the page revision read while no
/// other writer could run, and the combine that followed it, if one ran.
/// The writer stream and final content sequence a committed block batch applied through: a tab's
/// objects hold it once they hold that stream at or past `seq`, whether from the update itself
/// or from an admitted checkpoint covering it.
#[derive(Clone, Debug, PartialEq, Eq, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct AppliedThrough {
    pub stream_id: String,
    pub seq: String,
}
pub struct Commit {
    pub committed: crate::page::PublicationCommitted,
    pub revision: Option<String>,
    pub combined: Option<Combined>,
}
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize)]
#[serde(rename_all = "SCREAMING_SNAKE_CASE")]
pub enum Code {
    Denied,
    Expired,
    StaleEpoch,
    Invalid,
    Gap,
    Capacity,
    Conflict,
    ResyncRequired,
}
impl std::fmt::Display for Code {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(f, "{self:?}")
    }
}
impl std::error::Error for Code {}
impl From<tmt_colab_model::Invalid> for Code {
    fn from(_: tmt_colab_model::Invalid) -> Self {
        Self::Invalid
    }
}
impl From<store::Fault> for Code {
    fn from(f: store::Fault) -> Self {
        match f {
            store::Fault::StaleEpoch => Self::StaleEpoch,
            store::Fault::Gap => Self::Gap,
            store::Fault::Conflict => Self::Conflict,
            store::Fault::Capacity => Self::Capacity,
            store::Fault::ResyncRequired => Self::ResyncRequired,
            _ => Self::Invalid,
        }
    }
}
/// One admitted object of [`Server::ingest_bootstrap`]: a checkpoint or fold, or the update a
/// fold binds.
pub struct Bootstrapped {
    pub namespace: store::Namespace,
    pub hash: [u8; 32],
    pub previous: [u8; 32],
    pub bytes: Vec<u8>,
    /// The device that signed a fold.
    pub signer: Option<String>,
}
/// The trusted caller resolves live device/page/epoch authority from its verified
/// owner log and certificate chain. It must reject expired/revoked principals,
/// stale epochs and unauthorized namespaces/revisions, including on Read.
/// Append receives the exact model-decoded header, never unsigned routing claims.
pub enum Access<'a> {
    Read,
    /// Everything a writer does besides storing its own originals and saving text: awareness,
    /// usage, compaction, object requests and a save that changes attachments. A link session
    /// never has it.
    Publish,
    /// Saving page text, which the serve prepares and seals with its own writer. A link session
    /// has it only while the link is an editor.
    Save,
    /// Storing the principal's own originals (an append and its upload chunks), before the exact
    /// header is known. A link session has it only while its role may write.
    Write,
    Append(&'a object::Context),
}
pub use crate::store::owner::WrapRecipients;
/// Caller-verified bootstrap metadata. The head comes from owner_head through
/// the admission implementation. None means this epoch has no reset baseline.
pub struct CatchupContext {
    pub membership_head: statement::Head,
    pub owner_key: [u8; 32],
    pub recipients: WrapRecipients,
    /// Exact model baseline descriptor JSON, not reconstructed signing bytes.
    pub baseline: Option<Vec<u8>>,
}
pub trait Admission: Send {
    fn alive(&self, _: &str) -> Result<(), Code> {
        Ok(())
    }
    /// The device that signs this principal's originals and owns its stream. A session whose
    /// principal is not itself a device (a link reader) names the device its chain certifies.
    fn device(&self, principal: &str) -> String {
        principal.to_owned()
    }
    fn catchup_context(
        &self,
        principal: &str,
        scope: &SyncScope,
        store: &Store,
    ) -> Result<CatchupContext, Code>;

    fn authorize(
        &self,
        principal: &str,
        scope: &SyncScope,
        access: Access<'_>,
    ) -> Result<[u8; 32], Code>;

    /// Whether the serve may save page text for the link device `device` now, for a request the
    /// device left in its stream rather than a session it holds. `Denied` or `Expired` is the
    /// link's own answer: it is gone, revoked, expired, not an editor or does not cover the page.
    /// Any other error means no answer could be had now, and decides nothing.
    fn authorize_link_save(&self, _device: &str, _scope: &SyncScope) -> Result<(), Code> {
        Err(Code::Denied)
    }
    /// Where a browser Save prepares from, outside every lock. `None`: this admission has no
    /// native writer, so a save is denied.
    fn save_source(&self) -> Option<crate::page::save::SourceOpener> {
        None
    }
    /// The public key that must have signed a root-local save; never request-selected.
    fn save_author(&self) -> crate::Result<[u8; 32]> {
        Err(crate::page::Fault::Denied.into())
    }
    /// Commit one frozen save publication under the writer, with the revision read while no
    /// other writer could run.
    fn commit_save(
        &mut self,
        _job: &crate::publication::SignedJob,
        _packet: &[u8],
        _chain: &[u8],
        _now: u64,
        _combine_until: Instant,
    ) -> crate::Result<Commit> {
        Err(crate::page::Fault::Denied.into())
    }
    /// What the root-local stream recorded for an operation a browser chose. Read-only.
    fn save_status(
        &self,
        _page: &str,
        _operation_id: &str,
    ) -> crate::Result<crate::page::save::SaveResult> {
        Err(crate::page::Fault::Denied.into())
    }
    /// Make the page a browser's convert operation names (see `Registration::create_child`).
    /// `Denied` for an admission that cannot create pages.
    fn create_child(
        &mut self,
        _page: &str,
        _operation_id: &str,
        _title: &str,
        _source: &str,
        _blocks: bool,
        _now: u64,
    ) -> crate::Result<()> {
        Err(crate::page::Fault::Denied.into())
    }
    /// How full the page is. `Denied` for an admission with no native reader.
    fn usage(&mut self, _page: &str) -> crate::Result<crate::page::PageUsage> {
        Err(crate::page::Fault::Denied.into())
    }
    /// Combine the root-local writer's own stream, giving up at `until`.
    fn compact(
        &mut self,
        _page: &str,
        _until: Instant,
    ) -> crate::Result<crate::page::compact::Report> {
        Err(crate::page::Fault::Denied.into())
    }
}
struct Peer {
    principal: String,
    closed: Arc<std::sync::atomic::AtomicBool>,
    scope: Option<SyncScope>,
    subscribed: bool,
    queue: VecDeque<Delivery>,
    hello: bool,
    catchup: Option<Catchup>,
    chains: std::collections::HashSet<String>,
    /// The streams and sequences whose owner-fold anchor catch-up already sent this peer.
    anchored: std::collections::HashSet<(String, u64)>,
    in_flight: usize,
    object_pending: usize,
    incoming: Option<Incoming>,
    buffered_slot: bool,
    terminal: Option<Code>,
    /// The peer offered `colab-commit-position-v1` at upgrade: a committed block batch's reply
    /// names the content it applied through (#6735). A tab without it gets the reply as before.
    commit_position: bool,
}
struct Catchup {
    recipients: WrapRecipients,
    positions: HashMap<(String, String), store::NamespaceCursor>,
    head: statement::Head,
    owner: [u8; 32],
    revision: u64,
    wrap_offset: usize,
    wraps_done: bool,
    wrap_epoch: u64,
    prior_cuts: Option<VecDeque<store::owner::PriorContentCut>>,
    prior_fold: Option<store::owner::PriorContentCut>,
}
fn bootstrap_error(error: Box<dyn std::error::Error + Send + Sync>) -> Code {
    if let Some(fault) = error.downcast_ref::<store::Fault>() {
        return match fault {
            store::Fault::ResyncRequired => Code::ResyncRequired,
            store::Fault::Capacity => Code::Capacity,
            _ => Code::Invalid,
        };
    }
    if error.downcast_ref::<store::owner::OwnerFault>() == Some(&store::owner::OwnerFault::Capacity)
    {
        Code::Capacity
    } else {
        Code::Invalid
    }
}
impl Peer {
    fn invalidate_observations(&mut self) {
        self.closed
            .store(true, std::sync::atomic::Ordering::Release);
        self.closed = Arc::new(std::sync::atomic::AtomicBool::new(false));
    }
    fn new(principal: String) -> Self {
        Self {
            principal,
            closed: Arc::new(std::sync::atomic::AtomicBool::new(false)),
            scope: None,
            subscribed: false,
            queue: VecDeque::new(),
            hello: false,
            catchup: None,
            chains: Default::default(),
            anchored: Default::default(),
            in_flight: 0,
            object_pending: 0,
            incoming: None,
            buffered_slot: false,
            terminal: None,
            commit_position: false,
        }
    }
    fn end(&mut self, code: Code) {
        self.closed
            .store(true, std::sync::atomic::Ordering::Release);
        self.queue.clear();
        self.catchup = None;
        self.incoming = None;
        self.terminal = Some(code);
    }
    fn push(&mut self, text: String) {
        self.enqueue(Delivery::Frame(text));
    }
    fn membership_transfer(&mut self, scope: &SyncScope, transfer: Option<([u8; 32], Vec<u8>)>) {
        if let Some((hash, bytes)) = transfer {
            self.enqueue(Delivery::Transfer {
                scope: scope.clone(),
                identity: ChunkIdentity::Statement {
                    statement_hash: values::encode_binary(&hash),
                },
                bytes: Arc::new(bytes),
                index: 0,
            });
        }
    }
    fn enqueue(&mut self, delivery: Delivery) {
        if self.terminal.is_some() {
            return;
        }
        if self.queue.len() + usize::from(self.buffered_slot) >= limits::SEND_QUEUE_FRAMES {
            self.end(Code::ResyncRequired);
        } else {
            self.queue.push_back(delivery);
        }
    }
}
impl Drop for Peer {
    fn drop(&mut self) {
        self.closed
            .store(true, std::sync::atomic::Ordering::Release);
    }
}
/// A transfer or committed batch reserves one queue slot and emits one bounded frame per
/// poll. Arc shares frozen bytes/deliveries; no eager list of chunk frames exists.
#[derive(Clone)]
enum Delivery {
    Frame(String),
    Object {
        text: String,
        refused: String,
        fence: Arc<crate::object_channel::admission::RequestCapture>,
    },
    Batch {
        deliveries: Arc<Vec<Delivery>>,
        index: usize,
        current: Option<Box<Delivery>>,
    },
    Transfer {
        scope: SyncScope,
        identity: ChunkIdentity,
        bytes: Arc<Vec<u8>>,
        index: usize,
    },
}
#[derive(Clone, Serialize)]
#[serde(untagged, rename_all_fields = "camelCase")]
enum ChunkIdentity {
    Object {
        object_id: String,
        envelope_hash: String,
    },
    Statement {
        statement_hash: String,
    },
}
/// One frame out: control frames are JSON text; a live connection carries chunk bytes as binary
/// messages (#5876), and the history channel, which wraps frames in JSON, keeps them as text.
pub(crate) enum Out {
    Text(String),
    Binary(Vec<u8>),
}
impl Out {
    pub(crate) fn text(self) -> Result<String, Code> {
        match self {
            Self::Text(text) => Ok(text),
            Self::Binary(_) => Err(Code::Invalid),
        }
    }
}
/// A binary chunk: kind (0 object, 2 statement), the 32-byte hash it belongs to, its index and
/// the count as big-endian u32, then the bytes.
fn binary_chunk(
    kind: u8,
    hash: &str,
    index: usize,
    count: usize,
    bytes: &[u8],
) -> Result<Vec<u8>, Code> {
    let hash: [u8; 32] = values::binary(hash, 32)
        .ok()
        .and_then(|hash| hash.try_into().ok())
        .ok_or(Code::Invalid)?;
    let mut out = Vec::with_capacity(41 + bytes.len());
    out.push(kind);
    out.extend_from_slice(&hash);
    out.extend_from_slice(
        &u32::try_from(index)
            .map_err(|_| Code::Invalid)?
            .to_be_bytes(),
    );
    out.extend_from_slice(
        &u32::try_from(count)
            .map_err(|_| Code::Invalid)?
            .to_be_bytes(),
    );
    out.extend_from_slice(bytes);
    Ok(out)
}
impl Delivery {
    fn next(&mut self, binary: bool) -> Result<(Out, bool), Code> {
        match self {
            Self::Frame(text) => Ok((Out::Text(text.clone()), true)),
            Self::Object {
                text,
                refused,
                fence,
            } => {
                // No backend or decoder work runs here. Recheck captured native
                // metadata under the same authority lock held through the write.
                Ok((
                    Out::Text(
                        if Instant::now() < fence.deadline
                            && fence.current().is_ok()
                            && Instant::now() < fence.deadline
                        {
                            text
                        } else {
                            refused
                        }
                        .clone(),
                    ),
                    true,
                ))
            }
            Self::Batch {
                deliveries,
                index,
                current,
            } => {
                let delivery = current.get_or_insert_with(|| Box::new(deliveries[*index].clone()));
                let (out, done) = delivery.next(binary)?;
                if done {
                    *current = None;
                    *index += 1;
                }
                Ok((out, *index == deliveries.len()))
            }
            Self::Transfer {
                scope,
                identity,
                bytes,
                index,
            } => {
                let count = bytes.len().div_ceil(limits::CHUNK_BYTES);
                let start = *index * limits::CHUNK_BYTES;
                let end = (start + limits::CHUNK_BYTES).min(bytes.len());
                if binary {
                    let (kind, hash) = match identity {
                        ChunkIdentity::Object { envelope_hash, .. } => (0, envelope_hash),
                        ChunkIdentity::Statement { statement_hash } => (2, statement_hash),
                    };
                    let frame = binary_chunk(kind, hash, *index, count, &bytes[start..end])?;
                    *index += 1;
                    return Ok((Out::Binary(frame), *index == count));
                }
                let mut fields = serde_json::to_value(identity).map_err(|_| Code::Invalid)?;
                fields["index"] = serde_json::json!(index);
                fields["count"] = serde_json::json!(count);
                fields["bytes"] = serde_json::json!(values::encode_binary(&bytes[start..end]));
                let text = wire::output(scope, "chunk", fields)?;
                *index += 1;
                Ok((Out::Text(text), *index == count))
            }
        }
    }
}
struct AppendRequest {
    stream: String,
    seq: String,
    hash: String,
    bytes: Vec<u8>,
    object_id: Option<String>,
}
/// An append whose frame is consistent with its scope and sender, before any admission.
struct Checked {
    stream: String,
    seq: String,
    envelope_hash: String,
    bytes: Vec<u8>,
    decoded: object::Envelope,
    header: object::Header,
    sequence: u64,
    hash: [u8; 32],
}
impl Checked {
    fn new(scope: &SyncScope, principal: &str, request: AppendRequest) -> Result<Self, Code> {
        let AppendRequest {
            stream,
            seq,
            hash: envelope_hash,
            bytes,
            object_id,
        } = request;
        let sequence = values::decimal(&seq, false)?;
        let hash = wire::hash(&envelope_hash)?;
        let decoded = object::Envelope::from_bytes(&bytes)?;
        let header = object::Header::decode(decoded.header())?;
        let c = &header.context;
        if c.space != scope.space
            || c.page != scope.page
            || c.epoch != scope.epoch
            || c.author_device != principal
            || stream != principal
            || c.stream_seq != seq
            // A device seals a checkpoint over its own stream's `own` namespace only (#2846):
            // its updates there are the ones only it may combine.
            || !(c.kind == "update" || (c.kind == "checkpoint" && c.namespace == "own"))
            || decoded.hash()? != hash
            || object_id.as_ref().is_some_and(|id| id != &header.object_id)
        {
            return Err(Code::Invalid);
        }
        Ok(Self {
            stream,
            seq,
            envelope_hash,
            bytes,
            decoded,
            header,
            sequence,
            hash,
        })
    }
}
/// One assembled save, handed out of the sync lock for its long native preparation.
pub(crate) struct SaveJob {
    open: crate::page::save::SourceOpener,
    scope: SyncScope,
    /// The session that asked, or for an edit request the link device that wrote it.
    principal: String,
    /// The save carries a link device's edit request, not a session's frame: it is authorized
    /// from the owner log and answers no peer.
    for_request: bool,
    save: crate::page::save::Save,
    /// The editor's change as anchored hunks, evaluated when the page moved since its base.
    hunks: Option<Vec<crate::page::patch::Hunk>>,
    /// A work action (a sub-page or summary action) instead of a source: `save` then names only
    /// the page and the operation, and the job prepares from the action.
    subpage: Option<crate::page::subpage::SubpageEdit>,
    metadata: Option<crate::page::metadata::MetadataEdit>,
    /// A block batch of a structured page: the same entry point as `tmt colab block`.
    blocks: Option<crate::page::blocks::BlockBatch>,
}
/// Whether a save's turn under the lock replied, or its hunks are to be evaluated once more on
/// a page that moved after they were.
/// What a sub-page action made besides its commit: the page a `subpage.create` made.
#[derive(Default)]
struct Made {
    child: Option<String>,
    receipt: Option<serde_json::Value>,
}
enum SaveFinish {
    Replied(Box<crate::page::save::SaveResult>),
    Retry,
}
/// Hunks as the editor sent them. The list type bounds their number and the frame limit bounds
/// their text; each must anchor on some old text, at a 1-based line.
fn save_hunks(
    hunks: Option<tmt_colab_model::bounded::List<wire::WireHunk, 64>>,
) -> Result<Option<Vec<crate::page::patch::Hunk>>, Code> {
    let Some(hunks) = hunks else {
        return Ok(None);
    };
    let hunks = hunks.as_slice();
    if hunks.is_empty()
        || hunks
            .iter()
            .any(|hunk| hunk.old.is_empty() || hunk.old_start == 0)
    {
        return Err(Code::Invalid);
    }
    Ok(Some(
        hunks
            .iter()
            .map(|hunk| crate::page::patch::Hunk {
                old_start: hunk.old_start as usize,
                old: hunk.old.clone(),
                new: hunk.new.clone(),
            })
            .collect(),
    ))
}
/// What an assembling upload becomes when its last chunk arrives.
enum Upload {
    Append { stream: String, seq: String },
    Save(SaveIntent),
}
/// What the client bound to a save before its source arrived.
struct SaveIntent {
    operation_id: String,
    base: [u8; 32],
    attachments: Option<tmt_colab_model::attachment::DocumentChange>,
    /// The editor's change as anchored hunks, used only when the page moved since its base.
    hunks: Option<Vec<crate::page::patch::Hunk>>,
}
impl Upload {
    /// Bytes the whole object may hold, the chunks it may take and how long it may take.
    fn bounds(&self) -> (usize, usize, Duration) {
        match self {
            Self::Append { .. } => (
                limits::UPDATE_BYTES,
                limits::UPDATE_BYTES.div_ceil(limits::CHUNK_BYTES),
                limits::ACQUISITION,
            ),
            Self::Save { .. } => (
                crate::decoder::BASELINE_BYTES,
                limits::SAVE_CHUNKS,
                limits::SAVE_UPLOAD,
            ),
        }
    }
}
struct Incoming {
    upload: Upload,
    hash: String,
    object_id: String,
    count: Option<usize>,
    next: usize,
    bytes: Vec<u8>,
    started: Instant,
}
fn namespace(name: &str) -> Result<store::Namespace, Code> {
    match name {
        "content" => Ok(store::Namespace::Content),
        "own" => Ok(store::Namespace::Own),
        _ => Err(Code::Invalid),
    }
}
/// Returns an inline payload or a reference plus a lazy transfer. Validate exact
/// stored bytes before disclosure; this does not replace client log verification.
fn delivery(
    scope: &SyncScope,
    hash: [u8; 32],
    bytes: Vec<u8>,
) -> Result<(serde_json::Value, Option<Delivery>), Code> {
    delivery_epoch(scope, &scope.epoch, hash, bytes)
}
fn delivery_epoch(
    scope: &SyncScope,
    object_epoch: &str,
    hash: [u8; 32],
    bytes: Vec<u8>,
) -> Result<(serde_json::Value, Option<Delivery>), Code> {
    if bytes.is_empty() || bytes.len() > limits::OBJECT_BYTES {
        return Err(Code::Capacity);
    }
    let decoded = object::Envelope::from_bytes(&bytes)?;
    let header = object::Header::decode(decoded.header())?;
    if decoded.hash()? != hash
        || header.context.space != scope.space
        || header.context.page != scope.page
        || header.context.epoch != object_epoch
    {
        return Err(Code::Invalid);
    }
    // Leave room for catchup metadata and routing fields, even in the first page.
    if bytes.len() <= limits::CHUNK_BYTES {
        Ok((serde_json::json!(values::encode_binary(&bytes)), None))
    } else {
        Ok((
            serde_json::json!({"objectId":header.object_id}),
            Some(Delivery::Transfer {
                scope: scope.clone(),
                identity: ChunkIdentity::Object {
                    object_id: header.object_id,
                    envelope_hash: values::encode_binary(&hash),
                },
                bytes: Arc::new(bytes),
                index: 0,
            }),
        ))
    }
}

fn prior_checkpoint(
    store: &Store,
    page: &str,
    cut: &store::owner::PriorContentCut,
) -> Option<store::ReadObject> {
    let scope = StreamScope {
        page,
        epoch: cut.epoch,
        stream: &cut.stream,
    };
    let object = store
        .retained_namespace_next(scope, store::Namespace::Content, Default::default())
        .ok()??;
    (object.checkpoint
        && object.cursor.seq == cut.checkpoint_seq
        && Some(object.cursor.hash) == cut.checkpoint_hash
        && object.bytes.len() <= limits::OBJECT_BYTES)
        .then_some(object)
}
#[derive(Clone, Default)]
struct Saving {
    count: usize,
    /// Ordered completed batch entries while the owner operation is in flight.
    batch: Option<Vec<serde_json::Value>>,
}

struct State<A> {
    store: Store,
    admission: A,
    admission_generation: u64,
    checked_admission: Option<(u64, Instant)>,
    peers: HashMap<u64, Peer>,
    next: u64,
    /// In-flight saves by (page, operation ID): a status request never reports `absent` while
    /// preparation runs, even after the connection that sent it is gone. A batch also holds its
    /// completed entries here until it finishes.
    saving: HashMap<(String, String), Saving>,
    /// A service replacement finishes admitted saves but admits no new peer mutations.
    draining: bool,
    /// Tells the cloud-sync worker which page was last opened or written. Nothing waits on it
    /// unless the serve runs the worker.
    activity: ActivePage,
    /// Pages where a link session stored its own original, which may carry an edit request: the
    /// connection that polls next settles them all once it is outside the lock.
    requests_due: edit_requests::Due,
}
/// Shared queue/admission/store owner. No worker threads; dropping a Connection
/// removes its subscriber. Mutate authority only through update_admission.
pub struct Server<A>(Arc<Mutex<State<A>>>);
impl<A> Clone for Server<A> {
    fn clone(&self) -> Self {
        Self(Arc::clone(&self.0))
    }
}
impl<A> Server<A> {
    /// Cancellation token for an admitted open page on this owner's device.
    pub(crate) fn owner_page_token(
        &self,
        principal: &str,
        page: &str,
    ) -> Option<Arc<std::sync::atomic::AtomicBool>> {
        let state = self.0.lock().ok()?;
        state
            .peers
            .values()
            .find(|peer| {
                peer.principal == principal
                    && peer.hello
                    && peer.subscribed
                    && peer.terminal.is_none()
                    && peer.scope.as_ref().is_some_and(|scope| scope.page == page)
            })
            .map(|peer| Arc::clone(&peer.closed))
    }
}
/// One transport broadcast per verified entry, in sequence order, prepared before the commit so
/// that the transaction never waits on transport. The opaque server never opens the source.
fn broadcasts(
    job: &crate::publication::SignedJob,
    packet: &[u8],
    chain: &str,
    author: &[u8; 32],
) -> crate::Result<(SyncScope, Delivery)> {
    let mut outputs = Vec::new();
    let scope = SyncScope {
        space: job.manifest.space_id.clone(),
        page: job.manifest.page_id.clone(),
        epoch: job.manifest.epoch.clone(),
    };
    for entry in job.verify_packet(packet, author)? {
        let c = &entry.header.context;
        let hash = entry.envelope.hash()?;
        let (envelope, transfer) = delivery(&scope, hash, entry.bytes.to_vec())?;
        let broadcast = wire::output(
            &scope,
            "broadcast",
            serde_json::json!({
                "streamId": c.author_device, "seq": c.stream_seq,
                "envelopeHash": values::encode_binary(&hash), "envelope": envelope,
                "chains": [{"deviceId": c.author_device, "chain": chain}]
            }),
        )?;
        outputs.push(Delivery::Frame(broadcast));
        outputs.extend(transfer);
    }
    // verify_packet binds every entry to this manifest scope and bounds the complete packet.
    Ok((
        scope,
        Delivery::Batch {
            deliveries: Arc::new(outputs),
            index: 0,
            current: None,
        },
    ))
}
impl Server<crate::registration::OwnerAdmission> {
    pub(crate) fn recover_edit(&self, body: &[u8], now: u64) -> crate::Result<Vec<u8>> {
        // Eligibility excludes any non-local page device; no old-base packet is replayed.
        let state = self.0.lock().map_err(|_| crate::page::Fault::Unavailable)?;
        let saved = state
            .admission
            .0
            .lock()
            .map_err(|_| crate::page::Fault::Unavailable)?
            .recover_edit(body, now)?;
        Ok(serde_json::to_vec(&saved)?)
    }
    /// Prepare transport before committing. The opaque server never opens source.
    pub(crate) fn publish(
        &self,
        body: &[u8],
        now: u64,
        received: std::time::Instant,
    ) -> crate::Result<crate::page::Published> {
        use crate::{page::Fault, publication};
        // The client stops waiting at PUBLISH_REPLY, counted from when it finished sending; a
        // combine must be done, or give up, a response interval before that.
        let combine_until = received + limits::PUBLISH_COMBINE;
        let author = self
            .0
            .lock()
            .map_err(|_| Fault::Unavailable)?
            .admission
            .0
            .lock()
            .map_err(|_| Fault::Unavailable)?
            .author_key()?;
        if publication::names_other_write_version(body) {
            return Err(Fault::ServerMismatch.into());
        }
        let write =
            publication::LocalWrite::from_json(body, &author).map_err(|_| Fault::Invalid)?;
        let job = &write.signed_job;
        let packet = values::binary(
            &write.packet,
            publication::packet_limit(job.manifest.entries.len())?,
        )?;
        let chain = values::binary(&write.chain, publication::CHAIN_BYTES)?;
        let outputs = broadcasts(job, &packet, &write.chain, &author)?;
        let mut state = self.0.lock().map_err(|_| Fault::Unavailable)?;
        let Commit {
            committed,
            revision,
            combined,
        } = state
            .admission
            .0
            .lock()
            .map_err(|_| Fault::Unavailable)?
            .publish(
                job,
                &packet,
                &chain,
                now,
                combine_until,
                write.diagram_writer.as_ref(),
            )?;
        if committed.accepted == Accepted::New
            && matches!(
                committed.record.outcome,
                publication::Outcome::Committed { .. }
            )
        {
            state.fanout_delivery(&outputs.0, outputs.1);
            if let Some(combined) = &combined {
                state.announce_combined(&outputs.0, combined);
            }
            if let Ok(epoch) = values::decimal(&job.manifest.epoch, false) {
                state.activity.touch(PageRef {
                    space: job.manifest.space_id.clone(),
                    page: job.manifest.page_id.clone(),
                    epoch,
                });
            }
        }
        Ok(crate::page::Published {
            record: committed.record,
            revision,
        })
    }
}
impl Server<crate::registration::OwnerAdmission> {
    /// Run `effect` under the sync mutex that excludes every write through this serve, so no
    /// Save or patch lands while it runs. The effect must not need this serve's own sync work.
    pub(crate) fn exclusive<R>(&self, effect: impl FnOnce() -> R) -> crate::Result<R> {
        let _state = self.0.lock().map_err(|_| crate::page::Fault::Unavailable)?;
        Ok(effect())
    }
    /// Combine this device's own stream for the root-local CLI, under the sync mutex that
    /// excludes every write. Other devices' streams are never touched.
    pub(crate) fn compact_page(
        &self,
        page: &str,
        received: std::time::Instant,
    ) -> crate::Result<crate::page::compact::Report> {
        use crate::page::Fault;
        values::generated_id(page).map_err(|_| Fault::Invalid)?;
        let mut state = self.0.lock().map_err(|_| Fault::Unavailable)?;
        let report = state
            .admission
            .0
            .lock()
            .map_err(|_| Fault::Unavailable)?
            .compact(page, received + limits::COMPACT_COMBINE)?;
        state.announce_page_compaction(page, &report);
        Ok(report)
    }

    /// Check owner admission and read the page under the sync lock.
    pub(crate) fn read_storage(
        &self,
        page: &str,
        context: Option<&str>,
        browser: bool,
    ) -> crate::Result<crate::storage::PageStorage> {
        use crate::page::Fault;
        values::generated_id(page).map_err(|_| Fault::Invalid)?;
        let state = self.0.lock().map_err(|_| Fault::Unavailable)?;
        state
            .admission
            .0
            .lock()
            .map_err(|_| Fault::Unavailable)?
            .read_storage(page, context, browser)
    }

    /// Check the browser device and page retention policy under the same lock as reclaim.
    pub(crate) fn reclaim_storage(
        &self,
        page: &str,
        context: Option<&str>,
        browser: bool,
        dry_run: bool,
        received: std::time::Instant,
    ) -> crate::Result<crate::storage::Reclaim> {
        use crate::page::Fault;
        values::generated_id(page).map_err(|_| Fault::Invalid)?;
        let mut state = self.0.lock().map_err(|_| Fault::Unavailable)?;
        let (report, combined) = state
            .admission
            .0
            .lock()
            .map_err(|_| Fault::Unavailable)?
            .reclaim_storage(
                page,
                context,
                browser,
                dry_run,
                received + limits::COMPACT_COMBINE,
            )?;
        if report.error.is_some() && !dry_run {
            // A stream may have committed before failure; reconnect readers to its new cut.
            state.activity.nudge();
            for peer in state.peers.values_mut() {
                if peer.scope.as_ref().is_some_and(|scope| scope.page == page) {
                    peer.end(Code::ResyncRequired);
                }
            }
        } else if let Some(combined) = combined.as_ref() {
            state.announce_page_compaction(page, combined);
        }
        Ok(report)
    }
}
impl<A: Admission> Server<A> {
    /// A save's native preparation can take seconds: it runs here, holding no lock, so other
    /// connections keep appending. The commit takes the lock again and every fence rechecks, so
    /// an edit that landed meanwhile turns this save into a stale-base reply. `reply_to` is the
    /// peer that asked, if any; the result is also returned, for a caller with no peer.
    pub(crate) fn run_save_job(
        &self,
        reply_to: Option<u64>,
        job: &SaveJob,
    ) -> Result<crate::page::save::SaveResult, Code> {
        let clock = || crate::registration::now_ms().map_err(|_| Code::Denied);
        // A browser Save as template holds the space's template-save lock from its name check
        // until it commits, as `template save` does, so two pages never both take one name.
        let _saves = match &job.metadata {
            Some(edit) if edit.action == "template.set" => {
                let layout = (job.open)().map_err(|_| Code::Denied)?.layout;
                Some(crate::template_catalog::save_lock(&layout).map_err(|_| Code::Denied)?)
            }
            _ => None,
        };
        let mut evaluations = 0;
        loop {
            let read_clock = || clock().map_err(|_| crate::page::Fault::Unavailable.into());
            let mut made = Made::default();
            let mut removes = None;
            let prepared = if let Some(edit) = &job.metadata {
                crate::page::metadata::prepare(&job.open, edit, &read_clock).map(|edit| {
                    removes = edit.removes;
                    (edit.prepared, None)
                })
            } else if let Some(batch) = &job.blocks {
                crate::page::blocks::prepare(&job.open, batch, &read_clock).map(
                    |(prepared, receipt)| {
                        made.receipt = Some(receipt);
                        (prepared, None)
                    },
                )
            } else {
                match (&job.subpage, &job.hunks) {
                    (Some(subpage), _) if crate::page::subpage::is_create(&subpage.action) => {
                        let mut create = |page: &str, title: &str, source: &str, blocks: bool| {
                            self.create_child(job, page, title, source, blocks)
                        };
                        let created = crate::page::subpage_create::prepare(
                            &job.open,
                            subpage,
                            &read_clock,
                            &mut create,
                        );
                        made.child = created.child;
                        created.prepared.map(|prepared| (prepared, None))
                    }
                    (Some(subpage), _) => {
                        crate::page::subpage::prepare(&job.open, subpage, &read_clock)
                            .map(|prepared| (prepared, None))
                    }
                    (None, Some(hunks)) => {
                        crate::page::save::prepare_merging(&job.open, &job.save, hunks, &read_clock)
                    }
                    (None, None) => crate::page::save::prepare(&job.open, &job.save, &read_clock)
                        .map(|prepared| (prepared, None)),
                }
            };
            let now = clock();
            let mut state = self.0.lock().map_err(|_| Code::Denied)?;
            match now {
                Ok(now) => {
                    let may_retry = job.hunks.is_some() && evaluations < limits::SAVE_EVALUATIONS;
                    match state.finish_save(reply_to, job, prepared, made, now, may_retry)? {
                        SaveFinish::Replied(result) => {
                            drop(state);
                            // A Remove template moves the default only once its clear committed.
                            // The clear stays committed if the settings write fails: the
                            // default then names a gone template, which the catalog answers as
                            // starter and Colab settings shows as a note.
                            if let Some(removal) = removes.filter(|_| result.state == "committed") {
                                let _ = removal.reset_default();
                            }
                            return Ok(*result);
                        }
                        SaveFinish::Retry => evaluations += 1,
                    }
                }
                Err(code) => {
                    state.unsave(job);
                    return Err(code);
                }
            }
        }
    }

    /// Run an ordered browser create batch through the same retained per-entry work path.
    fn run_create_batch(&self, peer: u64, job: &SaveJob) -> Result<(), Code> {
        use crate::page::save::SaveResult;
        let edit = job.subpage.as_ref().ok_or(Code::Invalid)?;
        let mut entries = Vec::new();
        let mut revision = None;
        let result = (|| -> Result<SaveResult, Code> {
            let (titles, html) = match crate::subpage_create::batch(&edit.body) {
                Ok(batch) => batch,
                Err(_) => {
                    return Ok(SaveResult::rejected(
                        &edit.operation_id,
                        &crate::page::Fault::Invalid,
                    ));
                }
            };
            for (index, title) in titles.iter().enumerate() {
                let operation = crate::subpage_create::batch_operation_id(
                    &job.scope.space,
                    &edit.operation_id,
                    index,
                );
                let (status, pending) = {
                    let state = self.0.lock().map_err(|_| Code::Denied)?;
                    state
                        .admission
                        .authorize(&job.principal, &job.scope, Access::Publish)?;
                    let pending = state
                        .saving
                        .contains_key(&(job.scope.page.clone(), operation.clone()));
                    let status = state
                        .admission
                        .save_status(&job.scope.page, &operation)
                        .map_err(|_| Code::Denied)?
                        .without_applied_through();
                    (status, pending)
                };
                if pending {
                    return Ok(SaveResult::pending(&edit.operation_id));
                }
                let mut outcome = if status.state == "absent" {
                    let mut entry = {
                        let mut state = self.0.lock().map_err(|_| Code::Denied)?;
                        state
                            .admission
                            .authorize(&job.principal, &job.scope, Access::Publish)?;
                        state.structured_job_base(
                            &job.scope,
                            job.principal.clone(),
                            operation.clone(),
                        )?
                    };
                    entry.subpage = Some(crate::page::subpage::SubpageEdit {
                        page: job.scope.page.clone(),
                        operation_id: operation.clone(),
                        action: crate::work::CREATE.into(),
                        body: if html {
                            serde_json::json!({"title":title,"format":"html"})
                        } else {
                            serde_json::json!({"title":title})
                        },
                    });
                    self.run_save_job(None, &entry)?
                } else {
                    status
                };
                if outcome.state != "committed" && outcome.state != "unchanged" {
                    outcome.operation_id = edit.operation_id.clone();
                    return Ok(outcome);
                }
                let child = outcome.child_page.ok_or(Code::Invalid)?;
                revision = outcome.revision;
                entries.push(serde_json::json!({
                    "operationId":operation, "state":outcome.state, "childPage":child,
                }));
                let mut state = self.0.lock().map_err(|_| Code::Denied)?;
                if let Some(saving) = state
                    .saving
                    .get_mut(&(job.scope.page.clone(), edit.operation_id.clone()))
                {
                    saving.batch = Some(entries.clone());
                }
            }
            Ok(SaveResult::committed(
                &edit.operation_id,
                revision.ok_or(Code::Invalid)?,
            ))
        })();
        let reply = match result {
            Ok(reply) => reply,
            Err(Code::Denied) => {
                SaveResult::rejected(&edit.operation_id, &crate::page::Fault::Denied)
            }
            Err(_) => SaveResult::rejected(&edit.operation_id, &crate::page::Fault::Unavailable),
        };
        let mut fields = serde_json::to_value(reply).map_err(|_| Code::Invalid)?;
        if fields["state"] == "pending" {
            fields["state"] = serde_json::json!("running");
        }
        fields["nextIndex"] = serde_json::json!(entries.len());
        fields["entries"] = serde_json::json!(entries);
        let mut state = self.0.lock().map_err(|_| Code::Denied)?;
        state.unsave(job);
        state.reply_page(peer, &job.scope, "workresult", Ok(fields))
    }
    /// Make the page a browser's convert operation names, for the owner device that asked. The
    /// device's authority is checked again here, under the lock, because the page is made out of
    /// the frame's turn; nothing but the task's own title and first text reaches it.
    fn create_child(
        &self,
        job: &SaveJob,
        page: &str,
        title: &str,
        source: &str,
        blocks: bool,
    ) -> crate::Result<()> {
        let now = crate::registration::now_ms()?;
        let mut state = self.0.lock().map_err(|_| crate::page::Fault::Unavailable)?;
        state
            .admission
            .authorize(&job.principal, &job.scope, Access::Publish)
            .map_err(|_| crate::page::Fault::Denied)?;
        state
            .admission
            .create_child(page, &job.save.operation_id, title, source, blocks, now)?;
        state.recheck();
        Ok(())
    }
    pub fn new(store: Store, admission: A) -> Self {
        Self(Arc::new(Mutex::new(State {
            store,
            admission,
            admission_generation: 0,
            checked_admission: None,
            peers: HashMap::new(),
            next: 0,
            saving: HashMap::new(),
            draining: false,
            activity: ActivePage::default(),
            requests_due: edit_requests::Due::default(),
        })))
    }
    /// Apply one original read from the cloud. The caller has already admitted its author and
    /// passes the key that author's chain proves; the original is then checked and stored by the
    /// same code as a browser append and announced to the peers that follow its page. Nothing is
    /// sent to an Ask or a reply, and nothing here queues the original for publication.
    pub fn ingest(
        &self,
        scope: &SyncScope,
        bytes: &[u8],
        author_key: &[u8; 32],
    ) -> Result<Accepted, Code> {
        if bytes.is_empty() || bytes.len() > limits::OBJECT_BYTES {
            return Err(Code::Invalid);
        }
        let decoded = object::Envelope::from_bytes(bytes)?;
        let header = object::Header::decode(decoded.header())?;
        let principal = header.context.author_device.clone();
        let checked = Checked::new(
            scope,
            &principal,
            AppendRequest {
                stream: principal.clone(),
                seq: header.context.stream_seq.clone(),
                hash: values::encode_binary(&decoded.hash()?),
                bytes: bytes.to_vec(),
                object_id: None,
            },
        )?;
        let mut state = self.0.lock().map_err(|_| Code::Denied)?;
        if state.draining {
            return Err(Code::ResyncRequired);
        }
        state.apply(None, scope, &principal, &checked, author_key, false)
    }
    /// Install the checkpoint pair (or owner fold pair) the cloud delivered for a stream this
    /// machine holds nothing of, in the Store's one bootstrap transaction, then announce each
    /// stored checkpoint as for a local compact. The caller has already admitted every object and
    /// the anchor a fold binds. Nothing is queued for publication.
    pub fn ingest_bootstrap(
        &self,
        scope: &SyncScope,
        stream: &str,
        seq: u64,
        anchor: Option<&Bootstrapped>,
        objects: &[Bootstrapped],
    ) -> Result<Accepted, Code> {
        let epoch = values::decimal(&scope.epoch, false)?;
        let at = StreamScope {
            page: &scope.page,
            epoch,
            stream,
        };
        fn envelope<'a>(
            scope: StreamScope<'a>,
            seq: u64,
            object: &'a Bootstrapped,
        ) -> store::Envelope<'a> {
            store::Envelope {
                scope,
                namespace: object.namespace,
                seq,
                hash: object.hash,
                previous: object.previous,
                bytes: &object.bytes,
            }
        }
        let anchor = anchor.map(|object| envelope(at, seq, object));
        let installed: Vec<store::Bootstrapped<'_>> = objects
            .iter()
            .map(|object| store::Bootstrapped {
                envelope: envelope(at, seq, object),
                signer: object.signer.as_deref(),
            })
            .collect();
        let mut state = self.0.lock().map_err(|_| Code::Denied)?;
        if state.draining {
            return Err(Code::ResyncRequired);
        }
        let accepted = state.store.bootstrap(anchor.as_ref(), &installed)?;
        if accepted == Accepted::New {
            for object in objects {
                state.announce_checkpoint(scope, stream, object.namespace, seq);
            }
        }
        Ok(accepted)
    }
    /// Share the activity the cloud-sync worker waits on.
    pub fn set_activity(&self, activity: ActivePage) -> Result<(), Code> {
        self.0.lock().map_err(|_| Code::Denied)?.activity = activity;
        Ok(())
    }
    /// A preparation outside the mutex remains a live operation until its saved outcome settles.
    pub fn is_idle(&self) -> bool {
        self.0.try_lock().is_ok_and(|state| {
            state.saving.is_empty() && state.peers.values().all(|peer| peer.object_pending == 0)
        })
    }
    /// Fence new peer writes; already admitted preparations still use `finish_save`.
    pub fn drain(&self) -> Result<(), Code> {
        self.0.lock().map_err(|_| Code::Denied)?.draining = true;
        Ok(())
    }
    /// Serializes live-authority changes with append and clears revoked peers'
    /// pending data before any subsequent poll. Persistent owner transitions
    /// remain the caller's responsibility; this is not a membership mutation API.
    pub fn update_admission(&self, change: impl FnOnce(&mut A)) -> Result<(), Code> {
        let mut state = self.0.lock().map_err(|_| Code::Denied)?;
        change(&mut state.admission);
        state.admission_changed();
        Ok(())
    }
    /// Commit management and invalidate only its newly archived/restored page under the same
    /// sync lock, before a fresh read peer can subscribe. Admission still owns all denials.
    pub fn manage(
        &self,
        change: impl FnOnce(
            &mut A,
        )
            -> std::result::Result<crate::management::Applied, crate::management::Code>,
    ) -> std::result::Result<crate::management::Applied, crate::management::Code> {
        let mut state = self
            .0
            .lock()
            .map_err(|_| crate::management::Code::Unavailable)?;
        let mut applied = change(&mut state.admission)?;
        state.admission_changed();
        if let Some(page) = applied.resync_page.take() {
            for peer in state.peers.values_mut() {
                if peer.scope.as_ref().is_some_and(|scope| scope.page == page) {
                    peer.end(Code::ResyncRequired);
                }
            }
        }
        Ok(applied)
    }
    /// stream must already be upgraded, nonblocking and exclusively owned.
    /// The caller preserves any bytes read past HTTP upgrade via a Read wrapper.
    /// No handshake or principal is accepted from untrusted WebSocket frames.
    pub fn connect<S: Read + Write>(
        &self,
        stream: S,
        principal: String,
    ) -> Result<Connection<S, A>, Code> {
        values::generated_id(&principal)?;
        let mut state = self.0.lock().map_err(|_| Code::Denied)?;
        if state.peers.len() >= limits::SOCKETS {
            return Err(Code::Capacity);
        }
        let id = state.next;
        state.next = id.checked_add(1).ok_or(Code::Capacity)?;
        state.peers.insert(id, Peer::new(principal));
        // This peer was not included in the retained sweep. Check it before its first flush.
        state.checked_admission = None;
        let config = WebSocketConfig::default()
            .read_buffer_size(4096)
            .write_buffer_size(0)
            .max_write_buffer_size(limits::WS_FRAME_BYTES + 256)
            .max_message_size(Some(limits::WS_FRAME_BYTES))
            .max_frame_size(Some(limits::WS_FRAME_BYTES));
        Ok(Connection {
            socket: Some(WebSocket::from_raw_socket(
                stream,
                Role::Server,
                Some(config),
            )),
            server: self.clone(),
            id,
            blocked_since: None,
            objects: Err(crate::object_channel::Missing::Unavailable),
            deferred_object_reply: None,
            ping_due: None,
        })
    }
}
/// The same bounded catchup codec without a transport or a second admission
/// identity. Its caller owns the actual outer peer, frozen deadline and fences.
pub(crate) struct DetachedCatchup<A: Admission> {
    state: State<A>,
}
impl<A: Admission> DetachedCatchup<A> {
    pub(crate) fn new(
        store: Store,
        admission: A,
        scope: SyncScope,
        principal: String,
        wrap_epoch: u64,
    ) -> Result<Self, Code> {
        let mut state = State {
            store,
            admission,
            admission_generation: 0,
            checked_admission: None,
            peers: HashMap::new(),
            next: 1,
            saving: HashMap::new(),
            draining: false,
            activity: ActivePage::default(),
            requests_due: edit_requests::Due::default(),
        };
        // The consumer already admitted current membership and eligible opaque
        // historical keys on its live connection. Name that exact head without
        // replaying statements or re-importing addressed wraps into live state.
        let revision = state
            .admission
            .catchup_context(&principal, &scope, &state.store)?
            .membership_head
            .revision;
        let mut peer = Peer::new(principal.clone());
        peer.scope = Some(scope.clone());
        peer.hello = true;
        state.peers.insert(0, peer);
        state.start_catchup(
            0,
            &scope,
            &principal,
            &serde_json::from_str("[]").map_err(|_| Code::Invalid)?,
            revision,
        )?;
        let catchup = state
            .peers
            .get_mut(&0)
            .ok_or(Code::Denied)?
            .catchup
            .as_mut()
            .ok_or(Code::Invalid)?;
        catchup.wrap_epoch = wrap_epoch;
        catchup.wraps_done = true;
        Ok(Self { state })
    }
    pub(crate) fn next(&mut self) -> Result<Option<(String, bool)>, Code> {
        // The history channel wraps each frame in JSON: its chunks stay text.
        self.state.recheck();
        if let Some(code) = self.state.peers[&0].terminal {
            return Err(code);
        }
        if self.state.peers[&0].queue.is_empty() {
            self.state.catchup_page(0)?;
        }
        let peer = self.state.peers.get_mut(&0).ok_or(Code::Denied)?;
        let Some(mut delivery) = peer.queue.pop_front() else {
            return Ok(None);
        };
        let (out, done) = delivery.next(false)?;
        if !done {
            peer.queue.push_front(delivery);
        }
        Ok(Some((
            out.text()?,
            peer.queue.is_empty() && peer.catchup.is_none(),
        )))
    }
}
impl<A: Admission> State<A> {
    /// Notify every subscribed scope after an existing compact path wrote a new cut.
    fn announce_page_compaction(&mut self, page: &str, report: &crate::page::compact::Report) {
        if !report.compacted {
            return;
        }
        self.activity.nudge();
        let mut scopes: Vec<SyncScope> = Vec::new();
        for scope in self
            .peers
            .values()
            .filter(|peer| peer.subscribed)
            .filter_map(|peer| peer.scope.as_ref())
            .filter(|scope| scope.page == page)
        {
            if !scopes.contains(scope) {
                scopes.push(scope.clone());
            }
        }
        let combined = Combined {
            stream: report.by.clone(),
            through: report.through,
        };
        for scope in scopes {
            self.announce_combined(&scope, &combined);
        }
    }
    fn admission_changed(&mut self) {
        self.admission_generation = self.admission_generation.wrapping_add(1);
        self.recheck();
    }
    fn recheck(&mut self) {
        self.recheck_at(Instant::now());
    }
    fn recheck_at(&mut self, now: Instant) {
        // Backend work can outlast a poll's supplied instant. Never let that turn
        // retain an expired sweep before flushing or disclosing queued bytes.
        let now = now.max(Instant::now());
        if self.checked_admission.is_some_and(|(generation, checked)| {
            generation == self.admission_generation
                && now.saturating_duration_since(checked) < limits::ADMISSION_RECHECK
        }) {
            return;
        }
        // Record the start, so a slow sweep cannot extend the admission window.
        self.checked_admission = Some((self.admission_generation, now));
        for peer in self.peers.values_mut() {
            let result = self
                .admission
                .alive(&peer.principal)
                .and_then(|()| match &peer.scope {
                    Some(scope) => self
                        .admission
                        .authorize(&peer.principal, scope, Access::Read)
                        .map(|_| ()),
                    None => Ok(()),
                });
            if let Err(code) = result {
                peer.end(code);
            }
        }
    }
    fn fanout(&mut self, scope: &SyncScope, text: String, transfer: Option<Delivery>) {
        self.fanout_delivery(scope, Delivery::Frame(text));
        if let Some(transfer) = transfer {
            self.fanout_delivery(scope, transfer);
        }
    }
    fn fanout_delivery(&mut self, scope: &SyncScope, delivery: Delivery) {
        self.recheck();
        for peer in self
            .peers
            .values_mut()
            .filter(|p| p.subscribed && p.terminal.is_none() && p.scope.as_ref() == Some(scope))
        {
            // A page event can remove a PR link. Stop any observation bound to the previous view;
            // the next owner event may take a fresh token after its new view is admitted.
            peer.invalidate_observations();
            peer.enqueue(delivery.clone());
        }
    }
    /// `Some` is a save whose long preparation the caller runs outside this lock, then hands back
    /// to `finish_save`.
    fn process(&mut self, id: u64, frame: Frame, now: Instant) -> Result<Option<SaveJob>, Code> {
        let scope = frame.scope()?;
        let peer = self.peers.get(&id).ok_or(Code::Denied)?;
        if peer.scope.as_ref().is_some_and(|old| old != &scope) {
            return Err(Code::Denied);
        }
        let principal = peer.principal.clone();
        self.admission.authorize(&principal, &scope, Access::Read)?;
        if matches!(&frame, Frame::Append { .. } | Frame::Chunk { .. }) {
            self.admission
                .authorize(&principal, &scope, Access::Write)?;
        }
        // A save that changes attachments needs the full writer: a link cannot upload any.
        match &frame {
            Frame::Save {
                attachments: None, ..
            }
            | Frame::SaveStatus { .. } => {
                self.admission.authorize(&principal, &scope, Access::Save)?;
            }
            Frame::Save { .. }
            | Frame::Awareness { .. }
            | Frame::Usage { .. }
            | Frame::Compact { .. }
            | Frame::Work { .. }
            | Frame::Metadata { .. }
            | Frame::Blocks { .. } => {
                self.admission
                    .authorize(&principal, &scope, Access::Publish)?;
            }
            _ => {}
        }
        if self.draining
            && matches!(
                &frame,
                Frame::Append { .. }
                    | Frame::Chunk { .. }
                    | Frame::Save { .. }
                    | Frame::Compact { .. }
                    | Frame::Work { .. }
                    | Frame::Metadata { .. }
                    | Frame::Blocks { .. }
            )
        {
            return Err(Code::ResyncRequired);
        }
        self.peers.get_mut(&id).ok_or(Code::Denied)?.scope = Some(scope.clone());
        let writes = matches!(
            &frame,
            Frame::Append { .. } | Frame::Chunk { .. } | Frame::Compact { .. }
        );
        let subscribing = matches!(&frame, Frame::Subscribe { .. });
        match frame {
            Frame::Object { .. } => return Err(Code::Invalid),
            Frame::Hello {
                device,
                membership_revision,
                cursors,
                ..
            } => {
                if device != principal {
                    return Err(Code::Denied);
                }
                wire::cursors(&cursors)?;
                if self.peers[&id].hello {
                    return Err(Code::Invalid);
                }
                self.start_catchup(
                    id,
                    &scope,
                    &principal,
                    &cursors,
                    values::decimal(&membership_revision, true)?,
                )?;
                self.peers.get_mut(&id).ok_or(Code::Denied)?.hello = true;
            }
            Frame::Subscribe { cursors, .. } | Frame::Ack { cursors, .. } => {
                wire::cursors(&cursors)?;
                if subscribing && !cursors.as_slice().is_empty() {
                    self.start_catchup(id, &scope, &principal, &cursors, 0)?;
                } else {
                    // Nonempty subscribe cursors resume through start_catchup above.
                    // ACK only releases frame credit: its exact identity survives compaction.
                    for c in cursors.as_slice() {
                        self.store.resolve_ack_cursor(
                            StreamScope {
                                page: &scope.page,
                                epoch: values::decimal(&scope.epoch, false)?,
                                stream: &c.stream_id,
                            },
                            namespace(&c.namespace)?,
                            store::NamespaceCursor {
                                seq: values::decimal(&c.seq, true)?,
                                hash: wire::hash(&c.envelope_hash)?,
                            },
                        )?;
                    }
                    if !subscribing {
                        let peer = self.peers.get_mut(&id).ok_or(Code::Denied)?;
                        peer.in_flight = peer.in_flight.checked_sub(1).ok_or(Code::Invalid)?;
                    }
                    if subscribing {
                        let peer = self.peers.get_mut(&id).ok_or(Code::Denied)?;
                        if peer.catchup.is_some() {
                            return Err(Code::Invalid);
                        }
                        peer.subscribed = true;
                    }
                }
            }
            Frame::Awareness { device, data, .. } => {
                if device != principal {
                    return Err(Code::Denied);
                }
                values::binary(&data, 4096)?;
                self.fanout(
                    &scope,
                    wire::output(
                        &scope,
                        "awareness",
                        serde_json::json!({"device":device,"data":data}),
                    )?,
                    None,
                );
            }
            Frame::Append {
                stream_id,
                seq,
                envelope_hash,
                envelope,
                ..
            } => {
                if self.peers[&id].incoming.is_some() {
                    return Err(Code::Invalid);
                }
                if stream_id != self.admission.device(&principal) {
                    return Err(Code::Denied);
                }
                values::decimal(&seq, false)?;
                wire::hash(&envelope_hash)?;
                match envelope {
                    wire::Payload::Inline(envelope) => {
                        let bytes = values::binary(&envelope, limits::UPDATE_BYTES)?;
                        self.append(
                            id,
                            &scope,
                            &principal,
                            AppendRequest {
                                stream: stream_id,
                                seq,
                                hash: envelope_hash,
                                bytes,
                                object_id: None,
                            },
                        )?;
                    }
                    wire::Payload::Reference(reference) => {
                        values::object_id(&reference.object_id)?;
                        self.peers.get_mut(&id).ok_or(Code::Denied)?.incoming = Some(Incoming {
                            upload: Upload::Append {
                                stream: stream_id,
                                seq,
                            },
                            hash: envelope_hash,
                            object_id: reference.object_id,
                            count: None,
                            next: 0,
                            bytes: Vec::new(),
                            started: now,
                        });
                    }
                }
            }
            Frame::Chunk {
                object_id,
                envelope_hash,
                index,
                count,
                bytes,
                ..
            } => {
                values::object_id(&object_id)?;
                wire::hash(&envelope_hash)?;
                let mut incoming = self
                    .peers
                    .get_mut(&id)
                    .ok_or(Code::Denied)?
                    .incoming
                    .take()
                    .ok_or(Code::Invalid)?;
                let (cap, chunks, window) = incoming.upload.bounds();
                if now.saturating_duration_since(incoming.started) >= window
                    || object_id != incoming.object_id
                    || envelope_hash != incoming.hash
                    || index != incoming.next
                    || count == 0
                    || count > chunks
                    || index >= count
                    || incoming.count.is_some_and(|old| old != count)
                {
                    return Err(Code::Invalid);
                }
                let chunk = values::binary(&bytes, limits::CHUNK_BYTES)?;
                if chunk.is_empty() || (index + 1 < count && chunk.len() != limits::CHUNK_BYTES) {
                    return Err(Code::Invalid);
                }
                if incoming.bytes.len() + chunk.len() > cap {
                    return Err(Code::Capacity);
                }
                incoming.count = Some(count);
                incoming.next += 1;
                incoming.bytes.extend_from_slice(&chunk);
                if incoming.next == count {
                    match incoming.upload {
                        Upload::Append { stream, seq } => self.append(
                            id,
                            &scope,
                            &principal,
                            AppendRequest {
                                stream,
                                seq,
                                hash: incoming.hash,
                                bytes: incoming.bytes,
                                object_id: Some(object_id),
                            },
                        )?,
                        Upload::Save(intent) => {
                            return self
                                .save_job(&scope, principal, intent, &incoming.hash, incoming.bytes)
                                .map(Some);
                        }
                    }
                } else {
                    self.peers.get_mut(&id).ok_or(Code::Denied)?.incoming = Some(incoming);
                }
            }
            Frame::Save {
                operation_id,
                base_sha256,
                source_sha256,
                source,
                attachments,
                hunks,
                ..
            } => {
                if self.peers[&id].incoming.is_some() {
                    return Err(Code::Invalid);
                }
                values::generated_id(&operation_id)?;
                let base = wire::hash(&base_sha256)?;
                wire::hash(&source_sha256)?;
                let hunks = save_hunks(hunks)?;
                match source {
                    wire::Payload::Inline(text) => {
                        let bytes = values::binary(&text, crate::decoder::BASELINE_BYTES)?;
                        return self
                            .save_job(
                                &scope,
                                principal,
                                SaveIntent {
                                    operation_id,
                                    base,
                                    attachments,
                                    hunks,
                                },
                                &source_sha256,
                                bytes,
                            )
                            .map(Some);
                    }
                    wire::Payload::Reference(reference) => {
                        values::object_id(&reference.object_id)?;
                        self.admission.save_source().ok_or(Code::Denied)?;
                        self.peers.get_mut(&id).ok_or(Code::Denied)?.incoming = Some(Incoming {
                            upload: Upload::Save(SaveIntent {
                                operation_id,
                                base,
                                attachments,
                                hunks,
                            }),
                            hash: source_sha256,
                            object_id: reference.object_id,
                            count: None,
                            next: 0,
                            bytes: Vec::new(),
                            started: now,
                        });
                    }
                }
            }
            Frame::Usage { .. } => {
                if self.peers[&id].incoming.is_some() {
                    return Err(Code::Invalid);
                }
                let result = self
                    .admission
                    .usage(&scope.page)
                    .map(|usage| serde_json::json!({ "usage": usage }));
                self.reply_page(id, &scope, "usageresult", result)?;
            }
            Frame::Compact { .. } => {
                if self.peers[&id].incoming.is_some() {
                    return Err(Code::Invalid);
                }
                let report = self
                    .admission
                    .compact(&scope.page, now + limits::COMPACT_COMBINE);
                // The checkpoints reach every subscriber, this one included, before the reply.
                if let Ok(report) = &report
                    && report.compacted
                {
                    self.announce_combined(
                        &scope,
                        &Combined {
                            stream: report.by.clone(),
                            through: report.through,
                        },
                    );
                    for folded in &report.folded {
                        self.announce_combined(
                            &scope,
                            &Combined {
                                stream: folded.stream.clone(),
                                through: folded.through,
                            },
                        );
                    }
                }
                let result = report.map(|report| serde_json::json!({ "report": report }));
                self.reply_page(id, &scope, "compactresult", result)?;
            }
            Frame::Metadata {
                operation_id,
                expected_revision,
                action,
                body,
                ..
            } => {
                if self.peers[&id].incoming.is_some() {
                    return Err(Code::Invalid);
                }
                values::generated_id(&operation_id)?;
                crate::page::metadata::validate(&action, &body).map_err(|_| Code::Invalid)?;
                if expected_revision.is_empty()
                    || expected_revision.len() > 128
                    || !expected_revision
                        .bytes()
                        .all(|byte| (0x21..=0x7e).contains(&byte))
                {
                    return Err(Code::Invalid);
                }
                let mut job = self.structured_job_base(&scope, principal, operation_id.clone())?;
                job.metadata = Some(crate::page::metadata::MetadataEdit {
                    page: scope.page.clone(),
                    operation_id,
                    expected_revision,
                    action,
                    body,
                });
                return Ok(Some(job));
            }
            Frame::Blocks {
                operation_id,
                ops,
                attachments,
                ..
            } => {
                if self.peers[&id].incoming.is_some() {
                    return Err(Code::Invalid);
                }
                values::generated_id(&operation_id)?;
                crate::page::blocks::validate(&ops, attachments.as_ref())
                    .map_err(|_| Code::Invalid)?;
                let mut job = self.structured_job_base(&scope, principal, operation_id.clone())?;
                job.blocks = Some(crate::page::blocks::BlockBatch {
                    page: scope.page.clone(),
                    operation_id,
                    ops,
                    attachments,
                });
                return Ok(Some(job));
            }
            Frame::Work {
                operation_id,
                action,
                body,
                ..
            } => {
                if self.peers[&id].incoming.is_some() {
                    return Err(Code::Invalid);
                }
                values::generated_id(&operation_id)?;
                if crate::page::subpage::is_create_batch(&action) {
                    let key = (scope.page.clone(), operation_id.clone());
                    if let Some(saving) = self.saving.get(&key) {
                        if let Some(entries) = saving.batch.clone() {
                            self.reply_page(
                                id,
                                &scope,
                                "workresult",
                                Ok(serde_json::json!({
                                    "operationId": operation_id,
                                    "state": "running",
                                    "nextIndex": entries.len(),
                                    "entries": entries,
                                })),
                            )?;
                            return Ok(None);
                        }
                        return Err(Code::Invalid);
                    }
                    let job = self.work_job(&scope, principal, operation_id, action, body)?;
                    if let Some(saving) = self.saving.get_mut(&key) {
                        saving.batch = Some(Vec::new());
                    }
                    return Ok(Some(job));
                }
                return self
                    .work_job(&scope, principal, operation_id, action, body)
                    .map(Some);
            }
            Frame::SaveStatus { operation_id, .. } => {
                if self.peers[&id].incoming.is_some() {
                    return Err(Code::Invalid);
                }
                values::generated_id(&operation_id)?;
                let active = self.saving.get(&(scope.page.clone(), operation_id.clone()));
                if let Some(entries) = active.and_then(|saving| saving.batch.clone()) {
                    self.admission
                        .authorize(&principal, &scope, Access::Publish)?;
                    self.reply_page(
                        id,
                        &scope,
                        "saveresult",
                        Ok(serde_json::json!({
                            "operationId": operation_id,
                            "state": "running",
                            "nextIndex": entries.len(),
                            "entries": entries,
                        })),
                    )?;
                    return Ok(None);
                }
                let reply = if active.is_some() {
                    crate::page::save::SaveResult::pending(&operation_id)
                } else {
                    self.admission
                        .save_status(&scope.page, &operation_id)
                        .unwrap_or_else(|error| {
                            crate::page::save::SaveResult::rejected(&operation_id, error.as_ref())
                        })
                };
                // A recovered block batch waits on its position as its own reply would (#6735).
                let reply = if self.peers[&id].commit_position {
                    reply
                } else {
                    reply.without_applied_through()
                };
                self.reply_save(id, &scope, "saveresult", &reply)?;
            }
        }
        // Foreground subscriptions select a page; Hello also serves bounded title reads.
        // Retain write wakes, including the wake after each successful store above.
        if writes || subscribing {
            self.touch(&scope);
        }
        Ok(None)
    }
    /// Ask the cloud-sync worker to look at this page.
    fn touch(&self, scope: &SyncScope) {
        if let Ok(epoch) = values::decimal(&scope.epoch, false) {
            self.activity.touch(PageRef {
                space: scope.space.clone(),
                page: scope.page.clone(),
                epoch,
            });
        }
    }
    /// An assembled source, once its bytes match the digest the client bound to it.
    fn save_job(
        &mut self,
        scope: &SyncScope,
        principal: String,
        intent: SaveIntent,
        source_sha256: &str,
        bytes: Vec<u8>,
    ) -> Result<SaveJob, Code> {
        let SaveIntent {
            operation_id,
            base,
            attachments,
            hunks,
        } = intent;
        if wire::hash(source_sha256)? != crypto::digest(&bytes) {
            return Err(Code::Invalid);
        }
        let source = String::from_utf8(bytes).map_err(|_| Code::Invalid)?;
        // Structure and source binding are decided here; page scope and proofs by the preparer.
        if let Some(change) = &attachments {
            change
                .validate(&crypto::digest(source.as_bytes()))
                .map_err(|_| Code::Invalid)?;
        }
        // An attachment change is bound to the editor's own source, which a merge replaces.
        if hunks.is_some() && attachments.is_some() {
            return Err(Code::Invalid);
        }
        let open = self.admission.save_source().ok_or(Code::Denied)?;
        self.saving
            .entry((scope.page.clone(), operation_id.clone()))
            .or_default()
            .count += 1;
        Ok(SaveJob {
            open,
            scope: scope.clone(),
            principal,
            for_request: false,
            save: crate::page::save::Save {
                page: scope.page.clone(),
                operation_id,
                base_sha256: base,
                source,
                attachments,
            },
            hunks,
            subpage: None,
            metadata: None,
            blocks: None,
        })
    }
    /// One work action of the owner device, handed out of the lock like a save.
    fn work_job(
        &mut self,
        scope: &SyncScope,
        principal: String,
        operation_id: String,
        action: String,
        body: serde_json::Value,
    ) -> Result<SaveJob, Code> {
        if !crate::page::subpage::known(&action)
            && !crate::page::subpage::is_create(&action)
            && !crate::page::subpage::is_create_batch(&action)
        {
            return Err(Code::Invalid);
        }
        let mut job = self.structured_job_base(scope, principal, operation_id.clone())?;
        job.subpage = Some(crate::page::subpage::SubpageEdit {
            page: scope.page.clone(),
            operation_id,
            action,
            body,
        });
        Ok(job)
    }
    /// Structured owner commands share admission and operation/status bookkeeping, never actions.
    fn structured_job_base(
        &mut self,
        scope: &SyncScope,
        principal: String,
        operation_id: String,
    ) -> Result<SaveJob, Code> {
        let open = self.admission.save_source().ok_or(Code::Denied)?;
        self.saving
            .entry((scope.page.clone(), operation_id.clone()))
            .or_default()
            .count += 1;
        Ok(SaveJob {
            open,
            scope: scope.clone(),
            principal,
            for_request: false,
            save: crate::page::save::Save {
                page: scope.page.clone(),
                operation_id,
                base_sha256: [0; 32],
                source: String::new(),
                attachments: None,
            },
            hunks: None,
            subpage: None,
            metadata: None,
            blocks: None,
        })
    }
    /// The save is no longer preparing; its outcome, if any, is in the store.
    fn unsave(&mut self, job: &SaveJob) {
        self.release_save(&(job.save.page.clone(), job.save.operation_id.clone()));
    }
    fn release_save(&mut self, key: &(String, String)) {
        if let Some(saving) = self.saving.get_mut(key) {
            saving.count -= 1;
            if saving.count == 0 {
                self.saving.remove(key);
            }
        }
    }
    /// The one reply to a usage or compact request: its payload, or the code and message of the
    /// refusal in the shape of a local write error. Only the asking peer receives it.
    fn reply_page(
        &mut self,
        id: u64,
        scope: &SyncScope,
        kind: &str,
        result: crate::Result<serde_json::Value>,
    ) -> Result<(), Code> {
        let fields = result.unwrap_or_else(|error| {
            serde_json::to_value(crate::page::ipc::WriteError::from_error(error.as_ref()))
                .unwrap_or_default()
        });
        let text = wire::output(scope, kind, fields)?;
        if let Some(peer) = self.peers.get_mut(&id) {
            peer.push(text);
        }
        Ok(())
    }
    fn reply_save(
        &mut self,
        id: u64,
        scope: &SyncScope,
        kind: &str,
        reply: &crate::page::save::SaveResult,
    ) -> Result<(), Code> {
        let text = wire::output(
            scope,
            kind,
            serde_json::to_value(reply).map_err(|_| Code::Invalid)?,
        )?;
        if let Some(peer) = self.peers.get_mut(&id) {
            peer.push(text);
        }
        Ok(())
    }
    /// Commit a prepared save: authority is rechecked, the fences of `commit_publication`
    /// turn a page that moved during preparation into a stale-base refusal, and the originator
    /// gets one reply while every subscriber gets the same broadcasts as for any write.
    fn finish_save(
        &mut self,
        id: Option<u64>,
        job: &SaveJob,
        prepared: crate::Result<(crate::page::save::Prepared, Option<[u8; 32]>)>,
        made: Made,
        now_ms: u64,
        may_retry: bool,
    ) -> Result<SaveFinish, Code> {
        use crate::page::save::{Prepared, SaveResult};
        let operation = job.save.operation_id.clone();
        let done = (|| -> crate::Result<(SaveResult, Option<_>, Option<AppliedThrough>)> {
            let (write, merged) = match prepared? {
                (Prepared::Unchanged(receipt), _) => {
                    return Ok((
                        SaveResult::unchanged(&operation, receipt.revision),
                        None,
                        None,
                    ));
                }
                (Prepared::Write(frozen), merged) => (frozen, merged),
            };
            let access = if job.save.attachments.is_some()
                || job.subpage.is_some()
                || job.metadata.is_some()
                || job.blocks.is_some()
            {
                Access::Publish
            } else {
                Access::Save
            };
            if job.for_request {
                self.admission
                    .authorize_link_save(&job.principal, &job.scope)
                    .map_err(|code| match code {
                        Code::Denied | Code::Expired => crate::page::Fault::Denied,
                        // No answer is not a refusal: the request stays undecided.
                        _ => crate::page::Fault::Unavailable,
                    })
            } else {
                self.admission
                    .authorize(&job.principal, &job.scope, access)
                    .map(|_| ())
                    .map_err(|_| crate::page::Fault::Denied)
            }?;
            let author = self.admission.save_author()?;
            let outputs = broadcasts(
                write.job(),
                write.packet(),
                &values::encode_binary(write.chain()),
                &author,
            )?;
            let Commit {
                committed,
                revision,
                combined,
            } = self.admission.commit_save(
                write.job(),
                write.packet(),
                write.chain(),
                now_ms,
                Instant::now() + limits::PUBLISH_COMBINE,
            )?;
            let receipt = crate::page::publication_receipt(write.job(), &committed.record)?;
            let fan_out = committed.accepted == Accepted::New
                && matches!(
                    committed.record.outcome,
                    crate::publication::Outcome::Committed { .. }
                );
            // The writer stream and final content sequence of this publication, also on a replay;
            // a combine keeps that position as covered history.
            let through = receipt.publication.as_ref().map(|p| AppliedThrough {
                stream_id: p.stream_id.clone(),
                seq: p.seq.clone(),
            });
            let revision = revision.unwrap_or(receipt.revision);
            Ok((
                match merged {
                    Some(digest) => {
                        SaveResult::merged(&operation, revision, values::encode_binary(&digest))
                    }
                    None => SaveResult::committed(&operation, revision),
                },
                fan_out.then_some((outputs, combined)),
                through,
            ))
        })();
        let (reply, outputs, through) = match done {
            Ok(done) => done,
            // A page that moved after the hunks were evaluated is evaluated against again.
            Err(error)
                if may_retry
                    && matches!(
                        error.downcast_ref::<crate::page::Fault>(),
                        Some(crate::page::Fault::StaleBase)
                    ) =>
            {
                return Ok(SaveFinish::Retry);
            }
            Err(error) => (SaveResult::rejected(&operation, error.as_ref()), None, None),
        };
        // A convert names the page it made in every outcome, so nothing made is lost.
        let reply = reply.with_child(made.child).with_receipt(made.receipt);
        // A committed block batch names what it applied through, to a peer that asked (#6735).
        let asked = id.is_some_and(|id| self.peers.get(&id).is_some_and(|p| p.commit_position));
        let reply = match through {
            Some(through) if asked && job.blocks.is_some() => reply.with_applied_through(through),
            _ => reply,
        };
        // Under this lock hold the commit and the removal are one step for a status request.
        self.unsave(job);
        if let Some(id) = id {
            self.reply_save(
                id,
                &job.scope,
                if job.metadata.is_some() {
                    "metadataresult"
                } else if job.blocks.is_some() {
                    "blocksresult"
                } else if job.subpage.is_some() {
                    "workresult"
                } else {
                    "saveresult"
                },
                &reply,
            )?;
        }
        if let Some(((scope, delivery), combined)) = outputs {
            self.fanout_delivery(&scope, delivery);
            if let Some(combined) = &combined {
                self.announce_combined(&scope, combined);
            }
            self.touch(&scope);
        }
        Ok(SaveFinish::Replied(Box::new(reply)))
    }
    /// Tell the page's subscribers that a stream holds a checkpoint for `namespace`, if it holds a
    /// stored and paired one covering `through`. The notice carries the checkpoint's identity and
    /// nothing else: it grants nothing and moves no browser's view. A browser that later needs the
    /// page revision, which counts every checkpoint the serve holds, learns the checkpoint
    /// through catch-up, which verifies it.
    fn announce_checkpoint(
        &mut self,
        scope: &SyncScope,
        stream: &str,
        namespace: store::Namespace,
        through: u64,
    ) {
        let Ok(epoch) = values::decimal(&scope.epoch, false) else {
            return;
        };
        let stream_scope = StreamScope {
            page: &scope.page,
            epoch,
            stream,
        };
        // The latest paired checkpoint is what the store hands a peer that starts from nothing.
        let Ok(Some(object)) =
            self.store
                .namespace_next(stream_scope, namespace, store::NamespaceCursor::default())
        else {
            return;
        };
        if !object.checkpoint || object.cursor.seq != through {
            return;
        }
        let Ok(notice) = wire::output(
            scope,
            "checkpoint",
            serde_json::json!({
                "streamId": stream, "namespace": namespace.name(),
                "seq": object.cursor.seq.to_string(),
                "envelopeHash": values::encode_binary(&object.cursor.hash),
            }),
        ) else {
            return;
        };
        self.fanout_delivery(scope, Delivery::Frame(notice));
    }
    /// The checkpoints a combine of the root-local stream stored, for every subscriber of `scope`.
    fn announce_combined(&mut self, scope: &SyncScope, combined: &Combined) {
        for namespace in [store::Namespace::Content, store::Namespace::Own] {
            self.announce_checkpoint(scope, &combined.stream, namespace, combined.through);
        }
    }
    fn resolve(&self, scope: &SyncScope, cursor: &wire::SyncCursor) -> Result<(), Code> {
        self.store.resolve_cursor(
            StreamScope {
                page: &scope.page,
                epoch: values::decimal(&scope.epoch, false)?,
                stream: &cursor.stream_id,
            },
            namespace(&cursor.namespace)?,
            store::NamespaceCursor {
                seq: values::decimal(&cursor.seq, true)?,
                hash: wire::hash(&cursor.envelope_hash)?,
            },
        )?;
        Ok(())
    }
    fn start_catchup(
        &mut self,
        id: u64,
        scope: &SyncScope,
        principal: &str,
        cursors: &tmt_colab_model::bounded::List<wire::SyncCursor, 256>,
        revision: u64,
    ) -> Result<(), Code> {
        if self.peers[&id].catchup.is_some() {
            return Err(Code::Invalid);
        }
        wire::cursors(cursors)?;
        let mut positions = HashMap::new();
        for c in cursors.as_slice() {
            self.resolve(scope, c)?;
            positions.insert(
                (c.stream_id.clone(), c.namespace.clone()),
                store::NamespaceCursor {
                    seq: values::decimal(&c.seq, true)?,
                    hash: wire::hash(&c.envelope_hash)?,
                },
            );
        }
        let context = self
            .admission
            .catchup_context(principal, scope, &self.store)?;
        if context.membership_head.revision == 0 {
            return Err(Code::Invalid);
        }
        let mut transfer = None;
        let mut fields = serde_json::json!({
            "membershipHead":{"revision":context.membership_head.revision.to_string(),"statementHash":values::encode_binary(&context.membership_head.hash),"ownerKey":values::encode_binary(&context.owner_key),"statements":[],"more":true},
            "baseline":null,"streams":[],"more":true
        });
        if let Some(bytes) = context.baseline {
            if bytes.len() > limits::SYNC_CONTEXT_BYTES {
                return Err(Code::Capacity);
            }
            let descriptor = payload::decode_baseline(&bytes)?;
            if descriptor.page_id != scope.page
                || descriptor.epoch != scope.epoch
                || values::decimal(&descriptor.membership_revision, false)?
                    > context.membership_head.revision
            {
                return Err(Code::Invalid);
            }
            let saved = self
                .store
                .baseline(&scope.page, values::decimal(&scope.epoch, false)?)
                .map_err(bootstrap_error)?
                .ok_or(Code::ResyncRequired)?;
            if saved.descriptor != bytes {
                return Err(Code::ResyncRequired);
            }
            let hash = wire::hash(&descriptor.object_envelope_hash)?;
            let decoded = object::Envelope::from_bytes(&saved.envelope)?;
            let header = object::Header::decode(decoded.header())?;
            if header.context.kind != "html"
                || header.context.membership_revision != descriptor.membership_revision
            {
                return Err(Code::Invalid);
            }
            let (envelope, chunks) = delivery(scope, hash, saved.envelope)?;
            fields["baseline"] = serde_json::json!(values::encode_binary(&bytes));
            fields["baselineObject"] = serde_json::json!({"envelopeHash":descriptor.object_envelope_hash,"envelope":envelope});
            transfer = chunks;
        }
        // The first page also carries the descriptor and possibly an inline
        // baseline. Budget statements against those exact bytes, without truncation.
        let overhead = wire::output(scope, "catchup", fields.clone())?.len();
        let membership = self
            .store
            .owner_read(&scope.space, &context.owner_key, |tx| {
                tx.membership_page(
                    revision,
                    &context.membership_head,
                    limits::WS_FRAME_BYTES
                        .saturating_sub(overhead + 64)
                        .min(60 * 1024),
                    fields.get("baselineObject").is_none(),
                )
            })
            .map_err(bootstrap_error)?;
        fields["membershipHead"]["statements"] = serde_json::json!(membership.statements);
        fields["membershipHead"]["more"] = serde_json::json!(membership.more);
        let text = wire::output(scope, "catchup", fields)?;
        let peer = self.peers.get_mut(&id).ok_or(Code::Denied)?;
        peer.invalidate_observations();
        peer.subscribed = false;
        peer.catchup = Some(Catchup {
            positions,
            recipients: context.recipients,
            head: context.membership_head,
            owner: context.owner_key,
            revision: membership.revision,
            wrap_offset: 0,
            wraps_done: false,
            wrap_epoch: values::decimal(&scope.epoch, false)?,
            prior_cuts: None,
            prior_fold: None,
        });
        peer.push(text);
        if let Some(transfer) = transfer {
            peer.enqueue(transfer);
        }
        peer.membership_transfer(scope, membership.transfer);
        Ok(())
    }
    /// Scan all namespaces anew each turn. An append to an already visited
    /// namespace is included before the empty final page; no snapshot/live gap.
    fn catchup_page(&mut self, id: u64) -> Result<(), Code> {
        let peer = self.peers.get(&id).ok_or(Code::Denied)?;
        let Some(catchup) = &peer.catchup else {
            return Ok(());
        };
        if !peer.queue.is_empty()
            || peer.buffered_slot
            || (peer.hello && peer.in_flight == limits::SEND_QUEUE_FRAMES)
        {
            return Ok(());
        }
        let scope = peer.scope.clone().ok_or(Code::Denied)?;
        let epoch = values::decimal(&scope.epoch, false)?;
        // Live catchup binds wraps and content to one epoch. The detached
        // history owner supplies current entitlement wraps for an older epoch.
        let namespaces = if catchup.wrap_epoch > epoch {
            self.store.retained_namespaces(&scope.page, epoch)?
        } else {
            self.store.namespaces(&scope.page, epoch)?
        };
        if catchup.revision < catchup.head.revision {
            let membership = self
                .store
                .owner_read(&scope.space, &catchup.owner, |tx| {
                    tx.membership_page(catchup.revision, &catchup.head, 60 * 1024, true)
                })
                .map_err(bootstrap_error)?;
            let text = wire::output(
                &scope,
                "catchup",
                serde_json::json!({"membership":{"statements":membership.statements,"more":membership.more},"streams":[],"more":true}),
            )?;
            let peer = self.peers.get_mut(&id).ok_or(Code::Denied)?;
            peer.catchup.as_mut().ok_or(Code::Invalid)?.revision = membership.revision;
            peer.push(text);
            peer.membership_transfer(&scope, membership.transfer);
            return Ok(());
        }
        if !catchup.wraps_done {
            let (wraps, more) = self
                .store
                .owner_read(&scope.space, &catchup.owner, |tx| {
                    tx.wrap_page(
                        &scope.page,
                        catchup.wrap_epoch,
                        &peer.principal,
                        &catchup.head,
                        catchup.wrap_offset,
                        &catchup.recipients,
                    )
                })
                .map_err(bootstrap_error)?;
            let count = wraps.len();
            // A rotated owner page gets one final opportunity to carry retained author chains.
            // Link/public and detached historical catchups retain their existing bytes.
            let prior_proof = matches!(&catchup.recipients, WrapRecipients::Owner)
                && catchup.wrap_epoch == epoch
                && epoch > 1;
            let complete = !more && namespaces.is_empty() && !prior_proof;
            let text = wire::output(
                &scope,
                "catchup",
                serde_json::json!({"wraps":wraps,"streams":[],"more":!complete}),
            )?;
            let peer = self.peers.get_mut(&id).ok_or(Code::Denied)?;
            let catchup = peer.catchup.as_mut().ok_or(Code::Invalid)?;
            catchup.wrap_offset += count;
            catchup.wraps_done = !more;
            if complete {
                peer.catchup = None;
                peer.subscribed = true;
            }
            peer.push(text);
            return Ok(());
        }
        let positions = &catchup.positions;
        let mut next = None;
        for (stream, ns) in namespaces {
            let name = if ns == store::Namespace::Content {
                "content"
            } else {
                "own"
            };
            let key = (stream.clone(), name.to_owned());
            let cursor = positions.get(&key).copied().unwrap_or_default();
            let stream_scope = StreamScope {
                page: &scope.page,
                epoch,
                stream: &stream,
            };
            let object = if catchup.wrap_epoch > epoch {
                self.store
                    .retained_namespace_next(stream_scope, ns, cursor)?
            } else {
                self.store.namespace_next(stream_scope, ns, cursor)?
            };
            if let Some(object) = object {
                // Every paired checkpoint precedes the shared tail. Namespace
                // tails interleave by stream sequence, preserving signed prevHash.
                let order = (!object.checkpoint, stream.as_str(), object.cursor.seq);
                if next.as_ref().is_none_or(
                    |(old_key, old): &((String, String), store::ReadObject)| {
                        order < (!old.checkpoint, old_key.0.as_str(), old.cursor.seq)
                    },
                ) {
                    next = Some((key, object));
                }
            }
        }
        if let Some(((stream, ns), object)) = next {
            let decoded = object::Envelope::from_bytes(&object.bytes)?;
            let header = object::Header::decode(decoded.header())?;
            // A fold is the checkpoint of the stream it covers (colab-v1, "Owner fold"): another
            // owner-member device signed it, and it names the stream as its covered device.
            let fold = header.covered_device.is_some();
            let author = if fold {
                header.covered_device.as_deref().unwrap_or_default()
            } else {
                header.context.author_device.as_str()
            };
            if author != stream
                || header.context.namespace != ns
                || values::decimal(&header.context.stream_seq, false)? != object.cursor.seq
                || header.context.kind
                    != match (object.checkpoint, fold) {
                        (true, true) => object::FOLD,
                        (true, false) => "checkpoint",
                        (false, false) => "update",
                        (false, true) => return Err(Code::Invalid),
                    }
            {
                return Err(Code::Invalid);
            }
            let seq = object.cursor.seq;
            // The covered device's chain, and the signer's when it is another device. They go
            // with the first object a peer needs them for: the anchor frame of a fold.
            let mut wanted = vec![stream.clone()];
            if fold {
                wanted.push(header.context.author_device.clone());
            }
            let mut chains = Vec::new();
            for device in wanted {
                if peer.chains.contains(&device)
                    || chains.iter().any(|c: &(String, Vec<u8>)| c.0 == device)
                {
                    continue;
                }
                let chain = self
                    .store
                    .owner_read(&scope.space, &catchup.owner, |tx| tx.author_chain(&device))
                    .map_err(bootstrap_error)?;
                chains.push((device, chain));
            }
            let chains_json = |chains: &[(String, Vec<u8>)]| -> Vec<serde_json::Value> {
                chains
                    .iter()
                    .map(|(device, chain)| serde_json::json!({"deviceId":device,"chain":values::encode_binary(chain)}))
                    .collect()
            };
            if fold && !peer.anchored.contains(&(stream.clone(), seq)) {
                // The anchor goes first, as its own frame: the update the fold binds, which the
                // peer checks the fold against and applies nothing from.
                let stream_scope = StreamScope {
                    page: &scope.page,
                    epoch,
                    stream: &stream,
                };
                let anchor = if catchup.wrap_epoch > epoch {
                    self.store.retained_anchor(stream_scope, seq)?
                } else {
                    self.store.anchor(stream_scope, seq)?
                }
                .ok_or(Code::ResyncRequired)?;
                let (envelope, transfer) = delivery(&scope, anchor.hash, anchor.bytes)?;
                let entry = serde_json::json!({"seq":seq.to_string(),"envelopeHash":values::encode_binary(&anchor.hash),"envelope":envelope});
                let text = wire::output(
                    &scope,
                    "catchup",
                    serde_json::json!({"chains":chains_json(&chains),"streams":[{
                    "streamId":stream,"namespace":anchor.namespace.name(),"checkpoint":serde_json::Value::Null,
                    "anchor":entry,"tail":Vec::<serde_json::Value>::new()
                }],"more":true}),
                )?;
                let peer = self.peers.get_mut(&id).ok_or(Code::Denied)?;
                peer.anchored.insert((stream, seq));
                for (device, _) in chains {
                    peer.chains.insert(device);
                }
                peer.push(text);
                if let Some(transfer) = transfer {
                    peer.enqueue(transfer);
                }
                return Ok(());
            }
            let (envelope, transfer) = delivery(&scope, object.cursor.hash, object.bytes)?;
            let entry = serde_json::json!({"seq":seq.to_string(),"envelopeHash":values::encode_binary(&object.cursor.hash),"envelope":envelope});
            let text = wire::output(
                &scope,
                "catchup",
                serde_json::json!({"chains":chains_json(&chains),"streams":[{
                "streamId":stream,"namespace":ns,"checkpoint":if object.checkpoint { entry.clone() } else { serde_json::Value::Null },
                "tail":if object.checkpoint { Vec::<serde_json::Value>::new() } else { vec![entry] }
            }],"more":true}),
            )?;
            let peer = self.peers.get_mut(&id).ok_or(Code::Denied)?;
            peer.catchup
                .as_mut()
                .ok_or(Code::Invalid)?
                .positions
                .insert((stream.clone(), ns), object.cursor);
            for (device, _) in chains {
                peer.chains.insert(device);
            }
            peer.push(text);
            if let Some(transfer) = transfer {
                peer.enqueue(transfer);
            }
        } else {
            let prior_mode = matches!(&catchup.recipients, WrapRecipients::Owner)
                && catchup.wrap_epoch == epoch
                && epoch > 1;
            if prior_mode && catchup.prior_cuts.is_none() {
                let mut extra = Vec::<(String, Vec<u8>)>::new();
                // The owner log determines candidates; the server's list is never proof.
                // If a retained chain or frame capacity is unavailable, omit it and let the
                // browser keep the work-bundle gate closed while ordinary viewing continues.
                let mut cuts = self
                    .store
                    .owner_read(&scope.space, &catchup.owner, |tx| {
                        tx.prior_content_cuts(&scope.page, epoch, &catchup.head)
                    })
                    .unwrap_or_default();
                if cuts.len() > limits::SYNC_NAMESPACES {
                    cuts.clear();
                }
                let mut writers = std::collections::BTreeSet::new();
                for cut in &cuts {
                    writers.insert(cut.stream.clone());
                    if cut.tail_hash == [0; 32]
                        && cut.tail_seq == cut.checkpoint_seq
                        && let Some(checkpoint) = prior_checkpoint(&self.store, &scope.page, cut)
                        && let Ok(envelope) = object::Envelope::from_bytes(&checkpoint.bytes)
                        && let Ok(header) = object::Header::decode(envelope.header())
                        && header.context.kind == object::FOLD
                    {
                        writers.insert(header.context.author_device);
                    }
                }
                for device in writers {
                    if peer.chains.contains(&device) {
                        continue;
                    }
                    if peer.chains.len() + extra.len() >= 64 {
                        break;
                    }
                    let Ok(chain) = self
                        .store
                        .owner_read(&scope.space, &catchup.owner, |tx| tx.author_chain(&device))
                    else {
                        continue;
                    };
                    extra.push((device, chain));
                    let chains: Vec<_> = extra
                        .iter()
                        .map(|(device, chain)| serde_json::json!({"deviceId":device,"chain":values::encode_binary(chain)}))
                        .collect();
                    if wire::output(
                        &scope,
                        "catchup",
                        serde_json::json!({"chains":chains,"streams":[],"more":true}),
                    )
                    .is_err()
                    {
                        extra.pop();
                        break;
                    }
                }
                let chains: Vec<_> = extra.iter().map(|(device, chain)|
                    serde_json::json!({"deviceId":device,"chain":values::encode_binary(chain)})).collect();
                let text = wire::output(
                    &scope,
                    "catchup",
                    serde_json::json!({"chains":chains,"streams":[],"more":true}),
                )?;
                let peer = self.peers.get_mut(&id).ok_or(Code::Denied)?;
                peer.catchup.as_mut().ok_or(Code::Invalid)?.prior_cuts = Some(cuts.into());
                for (device, _) in extra {
                    peer.chains.insert(device);
                }
                peer.push(text);
                return Ok(());
            }
            if prior_mode {
                loop {
                    let (cut, checkpoint_frame) = {
                        let peer = self.peers.get_mut(&id).ok_or(Code::Denied)?;
                        let catchup = peer.catchup.as_mut().ok_or(Code::Invalid)?;
                        match catchup.prior_fold.take() {
                            Some(cut) => (Some(cut), true),
                            None => (
                                catchup
                                    .prior_cuts
                                    .as_mut()
                                    .ok_or(Code::Invalid)?
                                    .pop_front(),
                                false,
                            ),
                        }
                    };
                    let Some(cut) = cut else { break };
                    let old_scope = StreamScope {
                        page: &scope.page,
                        epoch: cut.epoch,
                        stream: &cut.stream,
                    };
                    let zero_tail = cut.tail_hash == [0; 32] && cut.tail_seq == cut.checkpoint_seq;
                    let mut pending_fold = false;
                    let candidate = if checkpoint_frame {
                        prior_checkpoint(&self.store, &scope.page, &cut).map(|object| {
                            (
                                store::Namespace::Content,
                                object.cursor.hash,
                                object.bytes,
                                true,
                            )
                        })
                    } else if zero_tail {
                        prior_checkpoint(&self.store, &scope.page, &cut).and_then(|checkpoint| {
                            let envelope = object::Envelope::from_bytes(&checkpoint.bytes).ok()?;
                            let header = object::Header::decode(envelope.header()).ok()?;
                            if header.context.kind == object::FOLD {
                                let anchor =
                                    self.store.retained_anchor(old_scope, cut.tail_seq).ok()??;
                                if anchor.hash != header.context.prev_hash {
                                    return None;
                                }
                                pending_fold = true;
                                Some((anchor.namespace, anchor.hash, anchor.bytes, false))
                            } else {
                                Some((
                                    store::Namespace::Content,
                                    checkpoint.cursor.hash,
                                    checkpoint.bytes,
                                    true,
                                ))
                            }
                        })
                    } else {
                        self.store
                            .retained_anchor(old_scope, cut.tail_seq)
                            .ok()
                            .flatten()
                            .filter(|anchor| anchor.hash == cut.tail_hash)
                            .map(|anchor| (anchor.namespace, anchor.hash, anchor.bytes, false))
                    };
                    let Some((namespace, hash, bytes, fold)) = candidate else {
                        continue;
                    };
                    if bytes.len()
                        > if fold {
                            limits::OBJECT_BYTES
                        } else {
                            limits::CONTENT_UPDATE_BYTES + 2048
                        }
                    {
                        continue;
                    }
                    let Ok((envelope, transfer)) =
                        delivery_epoch(&scope, &cut.epoch.to_string(), hash, bytes)
                    else {
                        continue;
                    };
                    let entry = serde_json::json!({"seq":cut.tail_seq.to_string(),"envelopeHash":values::encode_binary(&hash),"envelope":envelope});
                    let stream = if fold {
                        serde_json::json!({"streamId":cut.stream,"namespace":namespace.name(),"checkpoint":entry,"tail":[]})
                    } else {
                        serde_json::json!({"streamId":cut.stream,"namespace":namespace.name(),"checkpoint":null,"anchor":entry,"tail":[]})
                    };
                    let text = wire::output(
                        &scope,
                        "catchup",
                        serde_json::json!({"streams":[stream],"more":true}),
                    )?;
                    let peer = self.peers.get_mut(&id).ok_or(Code::Denied)?;
                    if pending_fold {
                        peer.catchup.as_mut().ok_or(Code::Invalid)?.prior_fold = Some(cut);
                    }
                    peer.push(text);
                    if let Some(transfer) = transfer {
                        peer.enqueue(transfer);
                    }
                    return Ok(());
                }
            }
            let text = wire::output(
                &scope,
                "catchup",
                serde_json::json!({"streams":[],"more":false}),
            )?;
            let peer = self.peers.get_mut(&id).ok_or(Code::Denied)?;
            peer.push(text);
            peer.catchup = None;
            peer.subscribed = true;
        }
        Ok(())
    }
    fn append(
        &mut self,
        id: u64,
        scope: &SyncScope,
        principal: &str,
        request: AppendRequest,
    ) -> Result<(), Code> {
        let device = self.admission.device(principal);
        let checked = Checked::new(scope, &device, request)?;
        let key =
            self.admission
                .authorize(principal, scope, Access::Append(&checked.header.context))?;
        // Every holder of a link writes the link's one stream with the same key, so two of them
        // may both seal the next sequence: the second is a lost race, not a fork.
        let shared = device != principal;
        let accepted = self.apply(Some(id), scope, &device, &checked, &key, shared)?;
        // A link session's own original may be an edit request; one read from the cloud is
        // settled by the pass that read it.
        if accepted == Accepted::New && checked.header.context.namespace == "own" && shared {
            self.requests_due.mark(scope);
        }
        Ok(())
    }
    /// Verify the author's signature with a key the caller admitted, store the original and
    /// tell whoever follows the page. `peer` receives the receipt; an ingested original has none.
    fn apply(
        &mut self,
        peer: Option<u64>,
        scope: &SyncScope,
        principal: &str,
        checked: &Checked,
        key: &[u8; 32],
        shared: bool,
    ) -> Result<Accepted, Code> {
        let Checked {
            stream,
            seq,
            envelope_hash,
            bytes,
            decoded,
            header,
            sequence,
            hash,
        } = checked;
        let c = &header.context;
        crypto::verify_signature(key, &decoded.signature_input()?, decoded.signature())?;
        let ns = namespace(&c.namespace)?;
        let previous = c.prev_hash;
        let scope_of_stream = StreamScope {
            page: &scope.page,
            epoch: values::decimal(&scope.epoch, false)?,
            stream: principal,
        };
        let receipt = wire::output(
            scope,
            "receipt",
            serde_json::json!({"streamId":stream,"seq":seq,"envelopeHash":envelope_hash}),
        )?;
        let stored = store::Envelope {
            scope: scope_of_stream,
            namespace: ns,
            seq: *sequence,
            hash: *hash,
            previous,
            bytes,
        };
        if c.kind == "checkpoint" {
            // The store prunes the covered prefix once the checkpoint pairs. Peers already hold
            // every update it covers, so once stored it is announced only for their cut.
            let accepted = self.store.checkpoint(&stored)?;
            if let Some(peer) = peer {
                self.peers.get_mut(&peer).ok_or(Code::Denied)?.push(receipt);
            }
            if accepted == Accepted::New {
                self.announce_checkpoint(scope, principal, ns, *sequence);
            }
            return Ok(accepted);
        }
        let (envelope, transfer) = delivery(scope, *hash, bytes.clone())?;
        let broadcast = wire::output(
            scope,
            "broadcast",
            serde_json::json!({"streamId":stream,"seq":seq,"envelopeHash":envelope_hash,"envelope":envelope}),
        )?;
        let accepted = if shared {
            self.store.append_shared(&stored)?
        } else {
            self.store.append(&stored)?
        };
        if let Some(peer) = peer {
            self.peers.get_mut(&peer).ok_or(Code::Denied)?.push(receipt);
        }
        if accepted == Accepted::New {
            self.fanout(scope, broadcast, transfer);
        }
        Ok(accepted)
    }
}
#[derive(Debug, PartialEq, Eq)]
pub enum Progress {
    Pending,
    Advanced,
    Closed,
}
/// Call poll on readiness (and at least once per second for stalled writes),
/// then discard on Closed. Socket drop is immediate, including failed closes.
pub struct Connection<S: Read + Write, A> {
    socket: Option<WebSocket<S>>,
    server: Server<A>,
    id: u64,
    blocked_since: Option<Instant>,
    objects: Result<crate::object_channel::PeerObjects, crate::object_channel::Missing>,
    deferred_object_reply: Option<crate::object_channel::ObjectReply>,
    /// When the next keepalive Ping is due; armed by the first poll.
    ping_due: Option<Instant>,
}
impl<S: Read + Write, A: Admission> Connection<S, A> {
    /// This peer offered `colab-commit-position-v1`; see `Peer::commit_position`.
    pub(crate) fn report_commit_positions(&self) {
        if let Ok(mut state) = self.server.0.lock()
            && let Some(peer) = state.peers.get_mut(&self.id)
        {
            peer.commit_position = true;
        }
    }
    pub(crate) fn attach_objects(
        &mut self,
        objects: Result<crate::object_channel::PeerObjects, crate::object_channel::Missing>,
    ) {
        self.objects = objects;
    }
    fn object_request(
        &self,
        scope: &SyncScope,
        id: String,
        request: crate::object_channel::ObjectRequest,
        now: Instant,
    ) -> Result<(), Code> {
        {
            let mut state = self.server.0.lock().map_err(|_| Code::Denied)?;
            state.recheck_at(now);
            let peer = state.peers.get(&self.id).ok_or(Code::Denied)?;
            if !peer.hello || peer.scope.as_ref() != Some(scope) || peer.terminal.is_some() {
                return Err(Code::Denied);
            }
            state
                .admission
                .authorize(&peer.principal, scope, Access::Read)?;
            if state.draining {
                return Err(Code::ResyncRequired);
            }
            if let Ok(objects) = &self.objects {
                // Admission and bounded submission share the drain lock. The count remains
                // live through backend work and publication, until its correlated reply settles.
                match objects.submit(
                    scope.clone(),
                    id.clone(),
                    request,
                    now + limits::OBJECT_REPLY,
                ) {
                    Ok(()) => {
                        state
                            .peers
                            .get_mut(&self.id)
                            .ok_or(Code::Denied)?
                            .object_pending += 1;
                        return Ok(());
                    }
                    Err(Code::Capacity | Code::Denied) => {}
                    Err(code) => return Err(code),
                }
            }
        }
        values::generated_id(&id)?;
        // Only an upgrade without an origin (Remote's object setup missed its budget) names its
        // cause, so the app can reconnect once for it. A full queue, a denied submission and
        // every other missing handle stay the bare `unavailable`.
        let code = match self.objects {
            Err(crate::object_channel::Missing::WithoutOrigin) => "no-object-channel",
            _ => "unavailable",
        };
        let text = wire::output(
            scope,
            "object-result",
            serde_json::json!({"requestId":id,"result":{"error":{"code":code}}}),
        )?;
        let mut state = self.server.0.lock().map_err(|_| Code::Denied)?;
        state
            .peers
            .get_mut(&self.id)
            .ok_or(Code::Denied)?
            .push(text);
        Ok(())
    }
    fn run_save(&self, job: SaveJob) -> Result<(), Code> {
        if job
            .subpage
            .as_ref()
            .is_some_and(|edit| crate::page::subpage::is_create_batch(&edit.action))
        {
            self.server.run_create_batch(self.id, &job)
        } else {
            self.server.run_save_job(Some(self.id), &job).map(|_| ())
        }
    }
    fn close(&mut self, code: Code) -> Progress {
        self.objects = Err(crate::object_channel::Missing::Unavailable);
        if let Some(mut socket) = self.socket.take()
            && self.blocked_since.is_none()
        {
            let reason = serde_json::to_value(code)
                .ok()
                .and_then(|v| v.as_str().map(str::to_owned))
                .unwrap_or_else(|| "DENIED".into());
            let _ = socket.close(Some(CloseFrame {
                code: CloseCode::Policy,
                reason: reason.into(),
            }));
        }
        if let Ok(mut state) = self.server.0.lock() {
            state.peers.remove(&self.id);
        }
        Progress::Closed
    }
    /// One inbound application message and one outbound queued frame per call.
    /// A blocked write retains tungstenite's exact buffered bytes; never resend.
    pub fn poll(&mut self) -> Progress {
        self.poll_at(Instant::now())
    }
    pub(crate) fn object_reply_ready(&self) -> Option<&std::os::unix::net::UnixStream> {
        self.objects
            .as_ref()
            .ok()
            .map(|objects| objects.reply_ready())
    }

    /// A partially written frame needs writable readiness, as well as inbound readiness.
    pub(crate) fn pending_write(&self) -> bool {
        self.blocked_since.is_some()
    }
    /// The caller supplies a monotonic clock instant for deadlines and tests.
    pub fn poll_at(&mut self, now: Instant) -> Progress {
        if self.socket.is_none() {
            return Progress::Closed;
        }
        let terminal = match self.server.0.lock() {
            Ok(mut state) => {
                state.recheck_at(now);
                state.peers.get(&self.id).and_then(|p| {
                    p.terminal.or_else(|| {
                        p.incoming
                            .as_ref()
                            .filter(|i| {
                                now.saturating_duration_since(i.started) >= i.upload.bounds().2
                            })
                            .map(|_| Code::Invalid)
                    })
                })
            }
            Err(_) => Some(Code::Denied),
        };
        if let Some(code) = terminal {
            return self.close(code);
        }
        if self
            .blocked_since
            .is_some_and(|t| now.saturating_duration_since(t) >= limits::RESPONSE)
        {
            return self.close(Code::ResyncRequired);
        }
        let flushed = (|| -> Result<bool, Code> {
            let mut state = self.server.0.lock().map_err(|_| Code::Denied)?;
            state.recheck_at(now);
            let peer = state.peers.get_mut(&self.id).ok_or(Code::Denied)?;
            if let Some(code) = peer.terminal {
                return Err(code);
            }
            match self.socket.as_mut().expect("checked socket").flush() {
                Ok(()) => {
                    self.blocked_since = None;
                    peer.buffered_slot = false;
                    Ok(true)
                }
                Err(e) if would_block(&e) => {
                    self.blocked_since.get_or_insert(now);
                    Ok(false)
                }
                Err(_) => Err(Code::ResyncRequired),
            }
        })();
        match flushed {
            Ok(true) => {}
            Ok(false) => return Progress::Pending,
            Err(code) => return self.close(code),
        }
        let mut advanced = false;
        // An idle tunnel is torn down after limits::TUNNEL_IDLE by the remote door and by the
        // serve loop, and a browser cannot send WebSocket pings. A Ping every KEEPALIVE moves
        // bytes both ways (the browser answers with a Pong), so a quiet tab stays connected.
        if now >= *self.ping_due.get_or_insert(now + limits::KEEPALIVE) {
            self.ping_due = Some(now + limits::KEEPALIVE);
            match self
                .socket
                .as_mut()
                .expect("checked socket")
                .send(Message::Ping(Vec::new().into()))
            {
                Ok(()) => advanced = true,
                // tungstenite keeps the exact buffered frame; the next flush completes it.
                Err(e) if would_block(&e) => {
                    self.blocked_since.get_or_insert(now);
                }
                Err(_) => return self.close(Code::ResyncRequired),
            }
        }
        match self.socket.as_mut().expect("checked socket").read() {
            Ok(Message::Text(text)) => {
                advanced = true;
                let Ok(frame) = serde_json::from_str::<Frame>(&text) else {
                    return self.close(Code::Invalid);
                };
                let Ok(scope) = frame.scope() else {
                    return self.close(Code::Invalid);
                };
                let result = match frame {
                    Frame::Object {
                        request_id,
                        request,
                        ..
                    } => self
                        .object_request(&scope, request_id, *request, now)
                        .map(|()| None),
                    frame => self
                        .server
                        .0
                        .lock()
                        .map_err(|_| Code::Denied)
                        .and_then(|mut state| state.process(self.id, frame, now)),
                };
                let result = match result {
                    Ok(Some(job)) => self.run_save(job),
                    Ok(None) => Ok(()),
                    Err(code) => Err(code),
                };
                // The preparation that follows can take seconds and holds no lock.
                let due = self
                    .server
                    .0
                    .lock()
                    .map(|mut state| state.requests_due.take())
                    .unwrap_or_default();
                for due in due {
                    let _ = self.server.apply_edit_requests(&due);
                }
                if let Err(code) = result {
                    let message = wire::output(&scope, "error", serde_json::json!({"code":code}));
                    if let (Ok(text), Ok(mut state)) = (message, self.server.0.lock())
                        && let Some(peer) = state.peers.get_mut(&self.id)
                    {
                        peer.incoming = None;
                        peer.catchup = None;
                        peer.push(text);
                    }
                }
            }
            Ok(Message::Ping(_) | Message::Pong(_)) => advanced = true,
            Ok(Message::Close(_)) => return self.close(Code::Denied),
            Ok(_) => return self.close(Code::Invalid),
            Err(e) if would_block(&e) => {}
            Err(_) => return self.close(Code::Invalid),
        }
        if let Ok(objects) = &self.objects {
            while let Some(reply) = self
                .deferred_object_reply
                .take()
                .or_else(|| objects.take_reply())
            {
                let Ok(mut state) = self.server.0.lock() else {
                    break;
                };
                state.recheck_at(now);
                let Some(peer) = state.peers.get_mut(&self.id) else {
                    break;
                };
                // The ordinary send-window cap still applies to indexed replies.
                if peer.queue.len() + usize::from(peer.buffered_slot) >= limits::SEND_QUEUE_FRAMES {
                    self.deferred_object_reply = Some(reply);
                    break;
                }
                advanced = true;
                if reply.index.is_none() {
                    peer.object_pending = peer.object_pending.saturating_sub(1);
                }
                if peer.terminal.is_some() || peer.scope.as_ref() != Some(&reply.scope) {
                    continue;
                }
                let fields = |result| {
                    let mut fields = serde_json::json!({"requestId":reply.id,"result":result});
                    if let Some(index) = reply.index {
                        fields["index"] = serde_json::json!(index);
                    }
                    fields
                };
                let failed = fields(serde_json::json!({"error":{"code":
                    if reply.fence.as_ref().is_some_and(|fence| fence.mutation) {
                        "unknown"
                    } else {
                        "unavailable"
                    }
                }}));
                let refused = wire::output(&reply.scope, "object-result", failed);
                let text = wire::output(&reply.scope, "object-result", fields(reply.value));
                match (reply.fence, text, refused) {
                    (Some(fence), Ok(text), Ok(refused)) => {
                        peer.enqueue(Delivery::Object {
                            text,
                            refused,
                            fence,
                        });
                    }
                    (None, Ok(text), _) | (_, Err(_), Ok(text)) => peer.push(text),
                    _ => peer.end(Code::Capacity),
                }
            }
        }
        // Hold the authority lock through the nonblocking write: revocation
        // cannot interleave between dequeue and disclosure to the socket.
        let outgoing = (|| -> Result<bool, Code> {
            let mut state = self.server.0.lock().map_err(|_| Code::Denied)?;
            state.recheck_at(now);
            if let Err(code) = state.catchup_page(self.id) {
                let peer = state.peers.get_mut(&self.id).ok_or(Code::Denied)?;
                peer.catchup = None;
                peer.invalidate_observations();
                peer.subscribed = false;
                peer.push(wire::output(
                    peer.scope.as_ref().ok_or(Code::Denied)?,
                    "error",
                    serde_json::json!({"code":code}),
                )?);
            }
            let peer = state.peers.get_mut(&self.id).ok_or(Code::Denied)?;
            if let Some(code) = peer.terminal {
                return Err(code);
            }
            if peer.hello && peer.in_flight == limits::SEND_QUEUE_FRAMES {
                return Ok(false);
            }
            let Some(mut delivery) = peer.queue.pop_front() else {
                return Ok(false);
            };
            let (out, done) = delivery.next(true)?;
            if peer.hello {
                peer.in_flight += 1;
            }
            if !done {
                peer.queue.push_front(delivery);
            }
            // An unfinished transfer or batch reserves its buffered frame through
            // the continuation entry; only a completed delivery needs another slot.
            peer.buffered_slot = done;
            match self
                .socket
                .as_mut()
                .expect("checked socket")
                .send(match out {
                    Out::Text(text) => Message::Text(text.into()),
                    Out::Binary(bytes) => Message::Binary(bytes.into()),
                }) {
                Ok(()) => peer.buffered_slot = false,
                Err(e) if would_block(&e) => {
                    self.blocked_since.get_or_insert(now);
                }
                Err(_) => return Err(Code::ResyncRequired),
            }
            Ok(true)
        })();
        match outgoing {
            Ok(sent) => advanced |= sent,
            Err(code) => return self.close(code),
        }
        if advanced {
            Progress::Advanced
        } else {
            Progress::Pending
        }
    }
}
impl<S: Read + Write, A> Drop for Connection<S, A> {
    fn drop(&mut self) {
        self.objects = Err(crate::object_channel::Missing::Unavailable);
        if let Ok(mut state) = self.server.0.lock() {
            state.peers.remove(&self.id);
        }
    }
}
fn would_block(e: &tungstenite::Error) -> bool {
    matches!(e, tungstenite::Error::Io(io) if io.kind() == std::io::ErrorKind::WouldBlock)
}

#[cfg(test)]
mod work_facts_tests {
    use super::*;
    use std::sync::atomic::Ordering;

    #[test]
    fn observation_stops_when_page_admission_changes_or_connection_closes() {
        let mut peer = Peer::new("owner".to_owned());
        let before = Arc::clone(&peer.closed);
        peer.invalidate_observations();
        assert!(before.load(Ordering::Acquire));
        let after = Arc::clone(&peer.closed);
        assert!(!after.load(Ordering::Acquire));
        drop(peer);
        assert!(after.load(Ordering::Acquire));
    }
}
