# Sync, decoder, page source and export

Source: `extensions/tmt-colab/rust/tmt-colab/src` and `typescript/app/src`. Grammar, budgets
and failure codes are in [colab-v1](../../../../extensions/tmt-colab/contracts/colab-v1.md)
and `limits.rs`; do not restate them.

## Stream sync

- `sync::Server` is the opaque transport: append admission and bounded live subscriber
  queues behind an already-upgraded duplex stream. `Connection::poll` is driven externally
  over nonblocking `Read + Write`; the socket worker owns readiness, timers and shutdown,
  so the server creates no listener, runtime or thread.
- The caller implements `Admission` from its verified owner log and device chains (live
  page, role, namespace, revision, expiry, epoch). The server checks exact model
  envelope, header, hash and signature bindings, then calls the create-only `Store`. It
  never decrypts and never calls the decoder. Request admission remains fresh. Idle
  peers share a generation-fenced sweep for less than `limits::ADMISSION_RECHECK`;
  `update_admission`, management and a rekey pass invalidate it under the sync lock.
  Read transactions reuse a page's folded `PagePolicy` and the page catalog's verified log
  payloads (`store/owner/epoch.rs` `ReadCache`, #5882) while the membership head hash and
  SQLite's `data_version` stay the same, so a sweep or an `api/pages` poll no longer decodes or
  reverifies the whole log; a new head or another connection's commit refolds and reverifies,
  and write transactions never use the cache.
  The supplied monotonic poll clock bounds expiry/external-store detection; queued
  and buffered delivery stays under that lock. An exact retry returns the same
  receipt without a rebroadcast; awareness is ephemeral.
- Owner folds (#3983, colab-v1 "Owner fold"): the model decodes the `fold` object kind
  (`object::seal_fold`, `open_fold`, `check_anchor`; a fold header has one more field, so a reader
  of the thirteen-field header refuses it) and a `device.revoke` carries the fold hashes it accepts
  (`DeviceRevoke::folds`; the native revoke lists `committed_folds`, at most 512). The writer is
  `page/owner_fold.rs`, run by `compact::request` after the device's own combine: it merges another
  owner-member device's verified updates per namespace, using the same policy-gated content GC
  as self compaction, and publishes them with `Store::fold` (the
  signer is the local writer, kept in `checkpoints.signer`) only after one source/metadata/own
  equality guard; `prune` keeps the update at the fold's sequence as its anchor. Native
  admission reads folds through `fold.rs` (`open_fold_object`, anchors from `fold_anchors`); catch-up
  sends the anchor frame, then the fold; the browser admits both in `Objects` through
  `Admission.readFold`. A fold is not accepted as an `append` from another device yet. The cloud
  publisher sends its retained anchor in `log` before the fold pair in `checkpoints`; the hosted
  reader admits the anchor frame before either fold. Native cloud inbound installs a pair (and a
  fold's anchor) for a stream it holds nothing of with `Store::bootstrap`, one transaction; the
  stream position is `store::position`, the one definition `stream_head` and `append_in` share.
  `contracts/vectors/fold-v1.json` is replayed by `src/fold_vectors.rs`, `tests/fold_vectors.rs` and
  `test/fold-own.test.ts`.
- Overflow, an unknown or pruned cursor and any abnormal close end in `RESYNC_REQUIRED`:
  clients reconstruct from a fresh verified catchup. Bytes already written cannot be
  recalled, so a stalled write drops the stream instead of flushing ciphertext.
- An admission read that fails because the store stays busy or locked past its 5 s wait (`store::BUSY`) also
  ends in `RESYNC_REQUIRED` (`sync_fault` in `registration.rs`, `store::contended`), so the page
  resyncs instead of reading `DENIED` as a lost grant (#2956). Other refusals keep their code.
- ACK resolves exact scoped receipt/checkpoint identities even after compaction prunes their
  payloads, releasing only the existing frame credit. Catchup cursors still require payloads;
  a known identity alone cannot resume a pruned tail.
- Whatever stores a paired checkpoint (a browser's checkpoint `append`, `save`, `compact`, `page compact`,
  the combine after a native write) sends subscribed peers a `checkpoint` notice after the receipt or
  result, never on an exact retry: stream, namespace, sequence and hash, no envelope
  (`State::announce_checkpoint`; the sites that combine report a `Combined` through `Commit`). The
  browser records it as an unseen cut (`Objects.noteCut`) and nothing else. A read fenced by the page
  revision (a document file, the export) settles that first: `Live.#settled` reopens the connection
  once, so catch-up admits and verifies the checkpoint; a cut still unseen then fails the read as
  changed (`AttachmentService.#fenced`).
- Catchup pins the retained owner head (`Store::owner_head`), pages membership statements,
  then scoped baseline, wraps and the latest paired checkpoints before the merged
  namespace tails. The final page and the live subscription commit under the server lock
  so appends during paging are not missed. Large objects use the lazy chunk transfer
  (`sync/wire.rs`), one object per page; partial transfers publish nothing. The browser's
  `Frames` parses a joined object once and hands admission that envelope (`JoinedEnvelope`)
  under the same byte bound, never a re-encoded base64url copy (#5872).
- Browser side: `admission.ts` admits statements and envelopes, `fold.worker.ts` folds, and
  `writer.ts` persists exact ciphertext before sending and retries those stored bytes,
  never resealing. One lifetime Web Lock owns each device stream; other tabs relay updates.
  Own publication completes only after the submitting tab's connection has admitted and
  folded its records. A relay acknowledgement alone cannot authorize dependent discussion
  or Ask reads; a bounded catchup failure ends the connection without another send.

## Hosted reader

`hosted-main`/`hosted-entry` own origin routing, explicit sign-in and the selected parsed link;
`reader-keys` selects the reviewed door/hosted link-device derivation. `hosted-bootstrap` loads one exact release
declaration and Remote SDK, and keeps the reference the SDK verified for the page origin (the origin,
which may be a dedicated Hosting site, and the public config; Colab never derives a host from the
project) that `hosted-entry` requires every sealed port's config to equal; `hosted-admission` retains the single enrollment attempt and reads
page hints. `hosted-session` and `hosted-interests` fence, close and join one three-interest group
before switching or bounded recovery. `hosted-budget` owns the cross-tab origin ledger.
`hosted-discovery`/`hosted-query` bound finite reads; `hosted-documents` reconstructs the native
mapping's exact originals. `hosted-authority` feeds Admission; `hosted-reader` routes wake reads through the chain
inventory and admitted heads, verifies observed writers, then reuses Objects/Catchup/Fold before ReaderApp. For an
editor link, `hosted-entry` answers a confirmed edit request with the same `PageAnswer` and `EditTooLarge` as
the door, kept per selected page across hidden and recovered sessions and ended when the page is
left; only not sent and unconfirmed (`EditRequestOutcome`) are hosted-only; a race lost to another holder of the link reads as not sent.
The [hosted contract](../../../../extensions/tmt-colab/contracts/colab-v1.md#hosted-page-consumer-2452-b4-3122)
owns limits, refusals and the committed epoch-baseline carrier.
`hosted-documents` selects its unique complete original from existing checkpoints discovery;
`hosted-reader` reuses Catchup/Admission and the Worker before applying checkpoints or the tail. `link-edit.sendEditRequest` prepares the request;
`hosted-publish` sends frozen originals once. `own-seal` shares native Writer's `Admission.ownAuthor` path.
Hosted owns the serialized own-record sender, never Firebase or content writes.

## Isolated decoder

- `decoder::Decoder` is one caller-owned child runner per page and the only Yjs consumer.
  `decoder/child.rs` is the sole production `yrs` importer (pinned `=0.28.0` in the
  workspace; the architecture test enforces the import rule). The parent never parses Yjs
  bytes. The hidden `__decoder` entry runs before CLI and data-root routing, and the child
  is launched through `tmt-invoke` with an empty environment allowlist.
- The child checks namespace roots, materialized types and projection bounds, and merges
  only the supplied author updates. It also builds and verifies baselines from exact source
  and title. The parent checks input/output binding and hashes, then strict typed Ask,
  discussion and edit-request record grammar (`ask.rs`, `threads.rs`, `edit_request.rs`; the
  browser mirror is `colab-client/src/edit-request.ts`, both pinned by `edit-request-v1.json`).
  An edit request is immutable like the other typed records and fits one own update.
  Native own-fold validation also preserves published `needs-you-handled` viewer acknowledgements;
  later updates may append unrelated records but cannot replace or remove an acknowledgement.
- Limits are enforced before decoding and before returning output. Linux sets
  `RLIMIT_AS` in the child before reading input (a failed `setrlimit` rejects the job);
  other platforms, macOS included, report `memory limit unavailable`. This is crash and
  resource containment with the user's filesystem authority, not a sandbox.
- A runner is reusable only after `Cleanup::NotStarted` or `Cleanup::Confirmed`; any state
  where a child may survive blocks it. Invalid output, panic or timeout returns no
  application result. `decoder::Config` carries the program and deadline; only tests inject
  a larger deadline (`tests/support`), and no option tunes the production deadline.
  Invocation failures also emit a best-effort ASCII stderr record of at most 512 bytes,
  containing only the private call phase, input size, remaining runner-entry budget,
  invocation elapsed time, including cleanup, failure kind and cleanup category; original errors are unchanged.
  Decode-request failures also include parent wire-construction, JSON-serialization and input-hash
  wall intervals; JSON serialization includes incremental hashing, and the hash interval includes
  the existing stream guard plus digest finalization and encoding. Other commands omit these
  fields. The samples consume the original deadline.
  The record bounds bytes, not write latency, and does not measure CPU, scheduling or child phases.

- `Decoder::prepare_content_batch` uses the private `__decoder prepare-content` entry to return
  an explicit no-op or ordered causal update batch. The child replays the batch from the supplied
  admitted base and verifies the expected content projection; the parent checks input/output
  correlation, strict shape, bounds and expected metadata without parsing Yjs. The batch is
  preparation only; `tmt colab page patch` publishes it through `page::prepare_publication`.

## Page source and export

- `shell.rs` and browser `shell.ts` own closed structured dashboard values and detached trial
  actions; `cli_dashboard.rs` exposes conditional actions through the same page publication
  owner. The isolated decoder prepares and replays each action; no parent parses Yjs.
  Dashboard metadata survives fresh epoch baselines. Source operations refuse dashboards; export
  publishes their canonical value as `shell.json`. The owner app draws a dashboard as the
  [dashboard](architecture-state.md#the-dashboard); the shared and hosted readers show a
  neutral notice, never the empty wire text container.
  The [Dashboards contract](../../../../extensions/tmt-colab/contracts/colab-v1.md#dashboards-3648)
  owns roots, action grammar, attribution and shared validation vectors.

- `blocks.rs` (the `blocks/` modules) owns a page of blocks (#6004), whose content is the `blocks`
  root instead of HTML: `schema.rs` the closed value and every type's props, `text.rs` rich text
  and its marks (the colour and highlight marks carry palette names, never values; renderers draw them from
  `browser.color.mark-<name>` and `browser.surface.highlight-<name>`), `markdown.rs` the
  inline Markdown rule an op with `markdown` applies to the text it writes, Pandoc spans
  (`[t]{.underline}`, `{.color-<name>}`, `{.highlight-<name>}`) included (#7218; the browser's
  `block-markdown.ts` mirrors it and both run `blocks-v1.json` `markdown`), `pos.rs` the fractional sort keys, `ops.rs` the one batch validator (`apply`: the
  next value, the receipt and the normalized `Step`s), `merge.rs` the three-way text merge
  (`textMerge` in `@tmt/colab-client` is its one TypeScript copy) and `purge.rs` the tombstone rule
  that `transitions/epoch.rs` applies when it builds a baseline. `page/blocks.rs` is the one entry
  the CLI (`cli_block.rs`) and the browser's `blocks` sync frame both publish through, as
  `StructuredKind::Blocks`; the isolated decoder re-derives the projection with the same
  `apply`, replays the steps as granular Yjs edits (`decoder/blocks_doc.rs`) and refuses a
  mismatch. Browser `blocks.ts` and the fold Worker mirror the schema; both run the shared
  `blocks-v1.json` and the merge vectors. `page create --structured` makes a page of blocks, and
  `page write`/`page patch` refuse one. `questions.rs` registers a new question block in
  `meta.questions` and `mockups.rs` checks a mockup's markup under its pin, both in the same publication; `html.rs`
  renders the page for export (with `blocks.json`; the browser's `blocks-html.ts` matches it). All
  Yjs reading and replay of the `blocks` root sits in the child module `decoder/child.rs`. The
  [Structured pages contract](../../../../extensions/tmt-colab/contracts/colab-v1.md#structured-pages-6004)
  owns roots, types, limits, ops, receipt and the purge rule.

- `work.rs` and browser `work.ts` own the closed work value an ordinary page or a page of blocks carries in
  `meta.work` (its direct sub-pages in order and a two-line summary), its detached trial actions,
  and the read-only projection of the task-era version 1 value (#5825); `closed.rs`/`closed.ts` and
  `summary_lines.rs`/`summary-lines.ts` hold the checks the dashboard and work values share
  (`summary.rs` is the unrelated list summary). The decoder treats a dashboard edit and a work edit
  as one `StructuredEdit`, admits `meta.work` only on a page that is not a dashboard, and carries it
  through `BaselineInput`, so a fresh epoch baseline and an HTML source write keep it.
  `page::read_work` and `page::prepare_structured_publication` are the page owner's read and write.
  `work_index.rs` reads every page's manual state and direct sub-pages through one derived file
  keyed by the page's own progress (`work-index.json`, rebuildable, never signed or synced). The
  shared page index retains current live neighbors across scans, prunes stale or deleted entries
  only with a verified catalog, and evicts largest unrequested entries first to stay within 1 MiB;
  if the catalog is unavailable it returns the requested results without changing the file.
  `work_links.rs` is pure over that index: direct progress (`page_state::progress`), the list row's
  `work` and `parent {page,index}`, the hierarchy warnings and whether `subpage.attach` is admitted
  (one parent, no loop, an available page), since one page's value cannot see another's; the owner
  list resolves its rows and parents through the same `Graph` (`registration.rs`), and
  `work_admission.rs` is the one admission the CLI and the browser frame share. `cli_work.rs` runs
  the `subpage` and `summary` commands: it checks the link before it prepares a change, so the
  decoder and the browser never see the rules; `subpage create` makes the page through
  `cli_management::commit_creation` (`subpage_create.rs` owns the title, the heading source and the
  derived page ID) and then attaches it; `migrate_space` is the serve's one-shot `work.migrate` of
  version 1 values at open, under the serve's lock, after an owner-only copy of each value
  (`migrations/5825/`), reporting every failure; the work index marks a page not yet migrated
  (`PageWork.legacy`, the `work-not-migrated` warning); and `ls` adds each page's derived work and
  its parent. Export
  publishes `meta.work` as `work.json` beside the HTML. The browser fold validates the value and
  projects it through the Worker and the parent's prepared-content check. The
  [Work contract](../../../../extensions/tmt-colab/contracts/colab-v1.md#work-4050) owns the
  schema, limits, actions and link rules, and `work-v2.json` is shared by Rust and TypeScript.

- `page.rs` reads and writes admitted source locally: it prepares through the fold and
  decoder, and the opaque token binds the owner head, page epoch and every namespace
  position, because content appends do not advance the membership log.
- `page::prepare_publication` uses one admitted `fold::Snapshot` and its extracted
  materialization input owner for exact base/full metadata/own projections and causal decoder inputs.
  It returns Noop before ID/sequence/seal/certificate work, or a frozen signed content packet and
  chain through the existing local Keyring writer. Batch gzip admission includes
  all own bytes in the checked raw fastpath. `page patch` and the browser Save (`page/save.rs`) are its callers.
- `page/compact.rs` combines the local device's own stream after a write (best effort, repeatable):
  it opens only that stream's objects through `Snapshot::open_object`, merges them in the decoder
  child (content keeps its policy-gated rebuild and raw fallback; complete own documents encode validated current state to collect replaced lock values, while pending own structs/delete sets retain a raw merge),
  compares the full page's HTML, metadata and each own projection before and after substitution,
  then seals a checkpoint per namespace at the stream head and publishes through `Store::checkpoint`,
  which prunes the covered prefix once the namespaces are paired. Write limits count only the updates
  after checkpoints; the page budget (gzipped, `fold::gzip_over_budget`) applies to larger states.
  `compact::request` runs it on demand for `page compact` and reports the page's `PageUsage`
  before and after. Owner storage reclaim reuses this path and its notifications; its dry-run
  counts only the Store's already-proven prune candidates, excluding speculative GC savings.
  A browser device combines only its own stream (`writer.ts` `OwnCompaction`);
  its updates on other devices' streams stay in the tail (`otherDeviceUpdates`).
- CLI create/patch obtains an optional caller display label from the fixed public
  `identity show --json` command in `core.rs`; failures leave no label. The label reuses the
  caller this process already observed (#5882); edit-lock steps observe the caller themselves. The decoder's
  `ContentEdit` replaces/clears `meta.publisherAgent` atomically with source and may carry a typed
  `DocumentChange` (model `attachment.rs`; set/remove by attachment ID, bound to the written source),
  which the parent, the sync frame and the child each re-validate before one atomic update. Browser
  edits preserve it, and owner epoch baselines carry it in their committed update.
  Creation also initializes `meta.originalAuthor` from that same captured label. Source edits preserve the creation snapshot, and unknown creation is never backfilled. Both labels survive fresh epoch baselines and compacted content. The original label is asserted display, never identity proof or an Ask default; grammar and legacy absence are owned by colab-v1. No label selects an identity or grant.
  Page layout is `meta.layout` (plus `layoutReason` for a canvas), owned by `decoder::PageLayout` and
  the browser's `Projection` in `fold-protocol.ts`, which validate it the same way. `page create`
  (`cli_layout.rs` requires the choice before any state is touched) and `page layout` set it through
  the same owner transitions as source: `ContentEdit.layout`, `Selection.layout` for creation, and
  `BaselineInput.layout`, which epoch baselines fill from the folded view. `None` keeps the page's
  layout, so source writes, patches, browser Save, compaction and epochs preserve it; a page without
  the key is `freeform`, an absence. The browser binds the render frame from the live `PageView`, so a
  metadata-only change reframes an open page. Frozen export does not carry it.
  Template marks are `meta.template` (a page that is a template) and `meta.fromTemplate` (what a page
  was created from), two closed keys that `template_marks.rs` validates as pure values (shared vectors
  `template-marks-v1.json`; the browser's `template-marks.ts` mirrors them) in the decoder, the Yjs
  child and the fold, and that a source write, patch, compaction and epoch baseline carry through
  `BaselineInput`. `template save` and `template remove` set and clear `template` as a
  `StructuredKind::Template` edit (`template.set`, `template.clear`); only creation sets
  `fromTemplate`. A fold of one page cannot know the others, so a name's uniqueness and what is a
  template are the owner's reads: `template_index.rs` keeps each page's marks through `page_index.rs`
  (also behind `work_index.rs`), the one derived file per question keyed by the page's progress, and
  `template_catalog.rs` resolves a selector, the space default (`settings.rs`) and the refusals with
  their fixes. `cli_template.rs` runs the `template` commands and resolves `page create`'s start before
  any state is touched: a compiled template needs no state; a user template's page is read in the
  create transaction (`transitions/create.rs`), which admits only its source with the agents set to
  the creator and registers its registry entries for the creator, so the client claims nothing.
  Creation reuses that single bounded identity
  snapshot and one optional same-root public machine-status observation to freeze
  `decoder::CreationRecipient`; the browser projection uses the canonical
  `CreationRecipient` in `fold-protocol.ts`. Strict metadata admission, source-edit
  before/after checks, fresh/chunked baselines, epoch, checkpoint/history and frozen
  export preserve the pair. Source edits cannot set it, and absence never backfills.
  There is no second acquisition, descriptor cache, service startup, private Remote
  state, HTTP or Session lookup. The [Colab contract](../../../../extensions/tmt-colab/contracts/colab-v1.md)
  owns the complete-pair grammar and strict-reader compatibility rules; this native/non-UI
  boundary does not integrate the browser's creator-default toggle.
- Routing: anchored CLI page patches and shell actions, attributed creator/question metadata,
  thread status publish through the content-publication path (offline, or the local
  `page-publish` route when `serve` holds the lock); browser Save and closed creator/handled/reopen
  metadata commands use the owner sync socket, signed by the root-local writer.
- `page patch` freezes one batch (`prepare_publication`). Offline it holds the serve lifecycle
  lock from preparation through commit, using `Store::write_existing` and `commit_publication`.
  On a tail-capacity refusal, it makes one bounded combine attempt only if existing
  `owner_operations` and the matching content receipt prove an own-stream committed write
  after its last paired checkpoint (`compact::deferred_write`). Cold creation, general oversize,
  stale bases and no-ops retain their behavior. Only a committed checkpoint permits fresh
  preparation under the same lock, with the checkpoint-inclusive revision; a failed or
  insufficient combine returns the original refusal. Committed maintenance remains durable
  even when the new write is refused. When `serve` holds the lock,
  `page/ipc.rs` posts one `LocalWrite` v2 to `/.tmt/colab/local/page-publish` and never
  retries, re-signs or falls back. `ipc::send` and `ipc::receive` are split so a failure
  before the body is fully written is a plain refusal (an answer already waiting then is an
  `EarlyReply`), `page::ipc::refusal` reads an untyped 404/413 or a typed
  `COLAB_SERVER_MISMATCH` (`names_other_write_version`) as a serve of another build, and any
  other later doubt is resolved
  by one read-only `publication_status` in `main.rs::publish_write`, else
  `COLAB_OUTCOME_UNKNOWN` with the original operation ID. `Server::publish` prepares one
  broadcast per entry before the transaction and fans out one immutable, bounded batch only for a new committed
  outcome. Each peer lazily drains its batch in one queue slot through the existing frame credits and
  per-poll authority check, without eagerly materializing chunk frames. The server then combines the own tail (`Trigger::until` = request read time plus `PUBLISH_COMBINE`; a later combine publishes
  nothing, so the page does not move after the reply the client waits for, and the reply
  carries the revision read under the sync lock). The write signs with a purpose-separated local device certified by the
  management member; it is not a Remote registration.
- Browser Save is a sync-socket request (`save`/`savestatus`, colab-v1 Browser Save), owned by
  `sync.rs`: `process` assembles and authorizes the request under the sync lock and hands back a
  `SaveJob`; `page::save::prepare` then opens its own read-only store, keyring and decoder through the
  `SourceOpener` that `serve` supplies (`Registration::with_save_source`) and prepares with the sync
  lock released (`prepare_publication_with_clock`, shared with `page patch`, reads the clock once after
  its page snapshot is taken, so a certificate another writer issued before that snapshot is never in
  the preparation's future), so a large save never stalls other peers; `finish_save` re-takes the lock only for
  `commit_publication` (through `Admission::commit_save` and the same combine as a CLI write), the one
  `saveresult` and the shared fan-out. The browser's `Connection.save` paces the chunks and holds one
  request in flight; `Live.edit` settles a lost reply with one `savestatus` and never resends.
  A browser work action (`work`/`workresult`, colab-v1 Browser work actions) rides the same pipeline: its
  `SaveJob` carries a `SubpageEdit` instead of a source, `run_save_job` calls `page::subpage::prepare` (which
  reads the page's work, runs `work_admission::admit`, the one admission the `tmt colab subpage` write
  command also runs, and prepares `prepare_structured_publication` with the browser's operation ID) and
  `finish_save` commits it with `Access::Publish` and answers `workresult`; `savestatus` settles a lost
  reply. The connection sends at most eight frames before the browser acknowledges some, so a client acks
  each frame it reads. `subpage.create` is the one work action that makes a page, so it is the owner
  device's narrow authority over page creation: `page::subpage_create::prepare` runs the hierarchy
  preflight on a snapshot, makes the page named by `subpage_create::child_page_id` (space and operation)
  through `Server::create_child` (the one step under the sync lock: it re-checks `Access::Publish`, then
  `Admission::create_child` runs the root-local `page.create` with the title and `child_source`), and
  prepares `subpage.attach` of it.
  `finish_save` and `savestatus` attach `childPage` to every outcome, so nothing made is lost.
  A `save` may carry the editor's change as `hunks` (`save-hunks.ts` `hunksOf`, no evaluator in the
  browser): `page::save::prepare_merging` runs `prepare` first and, only when the page moved
  (`COLAB_STALE_BASE`), places the hunks with `page/patch.rs` on the page as it now is and prepares that
  source; `run_save` evaluates again, at most `limits::SAVE_EVALUATIONS` more times, when the commit
  finds the page moved after the evaluation. A conflict is `rejected` with `conflicts` (the hunk
  indices) and nothing written; a merge is `committed` with `merged` and the digest of the source it holds,
  which the browser waits to see admitted before it moves its base.
- `export.rs` snapshots exact source, title and optional creation/latest display labels through `fold::Snapshot` and the decoder and
  writes `page.html`, `conversations.json`, `conversations.md`, the attachments it could read
  and `manifest.json` (format and disclosure: colab-v1). `export/attachments.rs` lists the
  document and live message attachments and reads each through an `attachments::Source`: the CLI
  uses `Serve`, the owned-socket `attachment-read` client in `attachments/ipc.rs`, because only the
  serve holds the object channel (`Unserved` in tests); the file list publishes through one fixed
  `attachments/` subdirectory. The fold now keeps each writer's decoded `own` projection and
  historical signing key in `View`; `export/conversations.rs` projects threads, comments and
  verified Asks from them and renders both conversation files. `export/standalone.rs` derives
  `page.standalone.html` (#1693, #5057, #6077) for every ordinary page: the runtime's base, or all
  of it for a React page, and the design system when the page uses it. `main.rs` reads the runtime
  and design texts from the app inventory and passes them in as
  `standalone::Assets`, the runtime marker is read by `page_check::runtime_marker` on the same html5ever
  tree the checker uses, and the design test is a plain text one (`uses_design`). It adds no HTTP route, signing
  capability or core dependency. The browser equivalent is `export.ts`, `export-attachments.ts`,
  `standalone.ts` and `conversations.ts` plus the trusted-parent `export-panel.tsx` (`export-runtime.ts`
  loads the runtime, and the design files (`colab-page-ui.json`), for a page that needs them at
  export time from `entry.ts`'s `rendererBase()`, the same base the renderer frame reads, so a standalone
  copy made inside the TMT app finds them), built from a committed
  projection (`own` and `ownSigningKey`), verified head and attachments read through
  `AttachmentService.read`. All serializers are pinned by
  `contracts/vectors/export-v1.json`, generated by the independent
  `contracts/vectors/export-reference.py`.

- `publication.rs` owns the pure `Manifest`/`SignedJob` (`kind` `content` or `own`, one
  namespace per job), original-ID `Outcome` and `LocalWrite`/`LocalStatus` codecs, with exact
  packet/hash/signature vectors for both kinds in `publication-content-v1.json`. It accepts a
  caller-admitted public key, never authority state, and preserves original envelope bytes.
  See the content-publication section of colab-v1 for its callers: CLI `page patch` and
  `threads resolve|reopen`; Browser Save does not use it.

## Browser containment

- `document-images.ts` resolves only verified current document descriptors through the existing
  `AttachmentBinding.open` read owner; `renderer.ts` fences the bounded raster copies by render,
  image request and disclosure scope. The opaque port carries display copies/placeholders, never
  keys or object authority. ReaderApp uses the same read-only binding; Firebase has no blob path.
- `block-image-session.ts` owns a trusted block page's raster queue. The Live attachment gate
  starts it after the first verified view. It keeps bounded full-size blob copies by attachment ID
  and descriptor identity, and revokes them on descriptor replacement, scope loss or page teardown.
  A one-time parent policy probe selects validated data URL copies on older Remote shells.
  No object URL crosses the renderer port or enters page state.

- The fold runs in a dedicated Worker, with bounds on state and projection; the parent checks every projection and terminates the Worker on failure or
  deadline. No key or transport capability enters it. Treat it as resource containment.
- Parent chrome policy and renderer policy are two constants in `assets.rs` (`POLICY`,
  `RENDERER_POLICY`); change them only with the colab-v1 renderer section and the
  `renderer.spec.ts` browser checks.
- The browser Worker produces no content updates: Save is native (Page source and export). `Fold.prepareContent`
  (the private `prepare-content` Worker command, which also applies a typed attachment change like the
  child) remains for tests and shared-vector parity with no production caller. It returns an explicit
  no-op or bounded ordered content deltas with the expected projection. Preparation leaves
  committed Worker state unchanged, and the parent validates the typed result against its
  admitted base. This interface has no signing or transport capability.
