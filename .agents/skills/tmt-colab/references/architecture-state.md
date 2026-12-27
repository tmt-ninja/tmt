# Layout, state, transitions and admission

The Go packages and the browser app implement [colab-v1](../../../../extensions/tmt-colab/contracts/colab-v1.md),
which owns the DTOs, codes and limits.

## App and integration ownership

`ARCHITECTURE.md` owns the Core/Remote trust seams. The executable embeds its app
and skill; `tmt colab skill` reads embedded bytes without Core or storage. App
selection uses `serve --app-dir`, then embedded `TMT_COLAB_APP_DIR` bytes, then the
checkout's Vite output. `Product::Colab` registers the installer product.

The serve's owner-only socket is `<dataRoot>/colab/door.sock`, mounted by Remote
at `/r/<prefix>/x/colab/`. The mount carries verified `tmt-device-context` and
device-event callbacks; Remote never forwards the reserved `/.tmt/` subtree from
a browser. Public short entries bootstrap through validated `tmt-mount`, page
prefixes resolve from the verified catalog, and reader seeds remain in fragments.
[Restart recovery](#restart-recovery) owns the one tab-scoped reopen; other assets
remain owner-gated. The serve attaches to a running door or supervises one it
alone stops, using Remote's public CLI and verified current releases.

The [Ask agent reference](ask-agent.md) owns SDK operations and the read-only
Agents observation boundary; the [message editing boundary](#message-editing-boundary)
owns composer dispatch. [Discussion](discussion.md) and [page chrome](page-chrome.md)
own parent-admitted thread activation, inline question space, slots and themes.
[Stream sync and publication](architecture-sync-decoder.md) owns log-anchor and checkpoint
admission and per-action routing.

[Attachment grammar](../../../../extensions/tmt-colab/contracts/attachment-v1.md)
and colab-v1 own authenticated staging and removal. The mount's object adapter
joins generation-scoped callbacks, original uploads, committed reads and detached
history; root-local reads need an established channel. Remote owns backend, quota
and origin; Colab owns crypto and admission. Snapshot and retained-reference
persistence remain proposals in the [storage design](../../../../extensions/tmt-colab/contracts/storage-v1-proposal.md).

## Layout

| Path                                                                              | Owns                                                                          |
| --------------------------------------------------------------------------------- | ----------------------------------------------------------------------------- |
| `go/internal/colabmodel` and `go/internal/colabschema`                            | Pure codecs, crypto, schema and shared vector checks.                         |
| `go/internal/colabcmd` and `go/internal/adapters/colab/serve`                     | CLI, app assets, owner-only socket, sync and owner transitions.               |
| `go/internal/adapters/storage/colabstore` and `go/internal/adapters/colabdecoder` | SQLite store and isolated Yjs operations.                                     |
| `go/internal/adapters/colab/pageops`                                              | The operations on blocks that every way in uses. Stores nothing.              |
| `go/internal/adapters/colab/pagemcp`                                              | The MCP tools of a shared page over `pageops.Visit`. Stores nothing.          |
| `go/internal/adapters/colab/shares`                                               | What this Colab shares, with keys and addresses; client of the service.       |
| `go/internal/adapters/colab/sharepage`                                            | What a share service does with its pages, wherever it runs. Knows no store.   |
| `go/internal/adapters/colab/sharehost`                                            | Uploads a hosted share service to its Worker with Wrangler and shuts it down. |
| `go/internal/adapters/colab/pagefile`                                             | Seals and measures the files of a page.                                       |
| [Hosted trial](../../../../extensions/tmt-colab/worker/README.md)                 | `go/cmd/tmt-colab/worker` serves pages over `colabstore/objectstore`.         |
| `go/internal/adapters/colab/pageowner` and `colabstore/pagestore`                 | The owner of each page and its local sealed store.                            |
| `extensions/tmt-colab/typescript/colab-client`                                    | WebCrypto primitives tested against the shared vectors.                       |
| `extensions/tmt-colab/typescript/app`                                             | Trusted parent chrome, renderer, fold Worker, writer, Ask and browser tests.  |

## Native opening and admission

Creation opening ignores TTY/JSON. The browser plaintext exception is owner-only local titles in
`/api/pages`. Native bootstrap installs a verified checkpoint pair; other verified originals use
serve append.

## Gotchas

Page links stay with trusted chrome: `page-link-request.ts` admits the current renderer's closed
request and classifies URLs against the trusted app base and space. `page-link-bar.tsx` owns the
frozen pending confirmation and the one in-place navigation per render. `renderer.ts` checks
frame/lifetime and reads the parent's browser activation at receipt; the bootstrap only intercepts
links and reports intent. Neither its render ID nor its messages authenticate a user gesture.
This is a bounded parent-owned exception: same-space navigation requires recent browser user
activation or trusted confirmation, and outside URLs always require confirmation with the full
frozen URL. No frame privilege or network policy is widened.
The [renderer contract](../../../../extensions/tmt-colab/contracts/colab-v1.md#renderer-and-live-anchors)
owns direct internal activation versus confirmed external/fallback behavior. ReaderApp reuses the
confirmation owner without receiving same-space app-navigation authority.

Attachment descriptor/selector/publication syntax and asset verification
live in the native model and client `attachment.ts`, reusing existing crypto.
[attachment-v1](../../../../extensions/tmt-colab/contracts/attachment-v1.md) owns the bytes.
The app's `FilesSurface` (`files-panel.tsx`) owns the Files drawer and its sibling
preview/removal dialogs. `FilesUpload` retains the picked-byte draft while the
one-overlay view switches; `DocumentFiles` remains the typed add/remove owner.
`useAttachmentOpener` owns admitted read lifetimes. A preview captures its current
lifetime at trusted activation and drops its display after a disclosure change,
without replaying the read. Owner and reader hosts share that surface.

The native object channel in `go/internal/adapters/colab/objectchannel` uses
`extobjects/carrier` for the mounted socket generation and Remote calls. Serve
supplies trusted peer authorization, verified page cuts and writes. Colab never
opens Remote storage directly. Read-only links take precedence over paired
cookies and never upload. The browser `Connection` runs object reads outside its
fold Worker and uses a detached Worker for history.
Every check of a browser's read reopens the device's admission and the page's current revision, and
needs the page's fold again only when that revision changed. A page socket runs object requests
beside its document frames (`serve/lanes.go`), so an answer's receipt does not wait behind images.

Decoding depends only on its input bytes, so `colabdecoder.Owner` remembers its last projections by
the digest of their exact input (`memo.go`, at most 64 inputs and 32 MiB of input, in memory only). Every read still loads,
verifies and decrypts the page's current snapshot; a remembered input saves only the child. A content
edit was already replayed on the page, so the read after its commit starts no child, and an
appended answer decodes only its own stream. A page's edit lock and its open documents
([Isolated decoder](architecture-sync-decoder.md#isolated-decoder)) are together the page's one owner:
its edits are made in order, on the page as it is. Each caller gets its own projection. The owner runs at
most two children at a time (`Children`), and an attachment read does not take the serve's writer.

The serve has three locks, taken only in this order (`serve/locks.go`): a page's edit lock, the write
lock, the broadcast lock. An edit that concerns one page (`concernsOnePage` in `save.go`) is read, decoded
and signed under its page's lock alone, so a large page does not delay another one. It then takes the
write and broadcast locks, compares the page's current revision with the one it was prepared on, and
commits. If that moved, it is prepared once more under the write lock and commits or is refused.
Everything that looks at several pages (sub-pages, creation, sharing, epoch changes, purge, compaction)
holds the write lock throughout and takes no page lock. The package's tests fail on any lock taken out
of order.

The decoder writes an edit or a record as one update that holds only what that change added and deleted
(`changeUpdate`, `colabdecoder/canonical.go`). The library's own difference repeats the deletions of the
whole document, which made every small edit grow with the page's past.

After a start the first read of a page uses its stored copy (`page_views`, `colabstore/page_view.go`):
the same projections, each under the digest of its input, sealed with the page's epoch secret under the
name of its exact content input and the hash of the decoder program. The copy is derived and never grants access.
`page.Owner.Read` consults it only after it has loaded, verified and decrypted the current snapshot. A
missing, damaged or out-of-date one does not open; the page is decoded and the copy replaced. Another
page's change does not waste it, and after an answer only that writer's stream is decoded. There is one
row per page, and ordinary writes do not touch it. Triggers delete it in the transaction that drops an
update or checkpoint, changes the epoch or deletes the page, so it never outlives text its page
dropped. A fold inside a store transaction (`foldSnapshot`) uses no copy, because the store has one connection.

Every update a page ever had keeps its row, so an exact retry, a conflicting one and an old position are
still recognized. Everyday work passes the covered ones by (`colabstore/page_usage.go`): a load starts at
the row before the last cut that has a checkpoint in both namespaces, a prune visits only rows that still
have their bytes, and the page's limits read one counter row (`page_usage`). SQL triggers keep the
counters, so a build that does not know them keeps them right. A process counts a page's rows itself at its
first write, and the idle cleanup does so again. That count decides, corrects the counters and logs a
difference; wrong counters never refuse or admit a write.

Neither table is a schema step (`colabstore/page_view.sql`, `page_usage.sql`). A serve or a stopped write
adds each with its triggers and indexes, all or nothing, when it opens the space; a space without them is
decoded and counted. Other builds ignore the tables, and the triggers work in them too. Derived data
belongs there. Raise `SchemaVersion` only for data that every build must understand: stopped commands
refuse an older space until a serve has migrated it, and the previous release refuses a newer one, so the
Colab upgrade proof (read, write, roll back) cannot pass across a step.

The local CLI reads attachments through the serve's owner-only attachment route
in `go/internal/adapters/colab/serve`. Reads require an established object channel.
They recheck current authority and exact authenticated references, and verify
range order and raw digests before Colab asset crypto. Native attach, rekey,
deletion and retention use the same object channel. The attachment contract owns
fences, read refusal codes and maintenance ordering. Historical author keys
remain display-only and do not acquire current read or write authority.

## Page markup check

`go/internal/adapters/colab/pagecheck` owns the native parser and rules. The CLI
adapts it in `go/internal/colabcmd/page_check.go`. The browser `questions.ts` owns
the matching question, group, review-section and reading-anchor projection.
Both run `contracts/vectors/page-markup-v1.json`: the Go `TestPageMarkupVectors`
and the app's `e2e/question-vectors.spec.ts`. Update rules, vectors and contract
codes together.

`go/internal/adapters/colab/page/questions.go` owns native question and answer
projection. The Go schema owns template mark validation and the serve resolves
templates. `metadata-dialogs.tsx` owns the selection and refusal lifetime, and
`question-registry-view.tsx` shares read-only rows with Reader Info. Verified
registry and answer projections supply current values. See [page chrome](page-chrome.md)
and the [question metadata contract](../../../../extensions/tmt-colab/contracts/colab-v1.md#question-metadata-5052).

## App build entries

The app build emits its main entry plus two public standalone entries (`vp build`, then
`vp build --mode recovery` and `vp build --mode reader`; the `build` script runs all three):

- `assets/recovery.js` uses the tab's bounded SDK recovery for private guidance.
- The read-only reader (`public/reader.html` served at `/read`, `src/reader-main.tsx`) builds as fixed-name
  `assets/reader.js`, `reader.css` and `reader-fold.js` (the decoder worker), so the native allowlist
  `publicAsset` in `go/internal/adapters/colab/serve/assets.go` is exact. Add a file to the reader entry only together with that list,
  the contract's anonymous-asset sentence and `served.spec.ts`.

The native `/assets/chrome.css` token/header stylesheet also remains available without
an app build. Only these files and `renderer.html` are public; the rest of the app stays owner-gated. Verify the
guidance CSP and pairing failure/reload guard alongside the app lifecycle tests (`served.spec.ts`,
`session-recovery.test.ts`).

First paint (`index.html` and what it names) has a byte budget in `scripts/verify-runtime.mjs`, which prints the
bytes left. Dialogs a person opens with a click, and Settings, are one late chunk: `dialogs.ts` lists them and
`late-dialogs.tsx` draws them. It also holds `shareClient`, the requests of sharing by address, for `mounted.ts`. Import such a dialog from `late-dialogs.js`; a direct value import puts it back in
first paint. An owner's app loads the chunk when idle, anyone else's on the first click. A chunk that cannot load
says to reload and keeps drafts. Only the code is late: a dialog's stylesheet stays in first paint, imported where
the dialog's module would be, so the order of the styles does not change. What the chunk imports must not reach
`app-build.ts`: the module's build stamp stays in `colab-module.js`. The same script checks the number of files,
which `ReadApp` in `serve/assets.go` limits.

## Message editing boundary

The answer-block path uses parent `questions.ts` admission, `question-layer.tsx`
group selection and verified-thread projection. `components/question-group-card.tsx`
owns drafts and publication outcomes once per logical group, with recipients and
failures scoped to each physical Send block. `question-card.tsx` presents the controlled answer/conversation; `question-line.tsx`
presents waiting questions and answered strips.
A structural wrapper sends its eligible answers together; standalone questions
sharing `data-group` keep separate placements and Sends. `inline-slots.ts` owns
one measurement batch for inline page blocks, and their newest places: a move draws only
`inline-slot-box.tsx` again, not the page. Each compact block uses
the existing inline placeholder for its placement anchor and the bounded after
spacer for its complete trusted height. Authored nodes stay in the canonical
quote text map. `open(id)` selects and opens a question without publishing.
The render-bound shapes and publication rules live in
[Answer blocks](../../../../extensions/tmt-colab/contracts/colab-v1.md#answer-blocks).

Review sections ride the same renderer handshake and slot batch: `review-layer.tsx` draws the
parent bands and `review-actions.ts` publishes the explicit actions through the existing thread,
Ask and status owners; see [Review sections](../../../../extensions/tmt-colab/contracts/colab-v1.md#review-sections).
Recommended-reading metadata uses the same inert parser and shared check vectors. `reading.ts`
projects person read state from ordinary verified thread records (the frame and the native page checker locate a reading's heading thread by its quote alone once nearby edits drift its stored context, #5841); `reading-layer.tsx` reuses the shared NeedsYouBar and exposes its ordered read projection and
cosmetic navigation; `reading-actions.ts` records
and resolves through the existing binding/coordinator, and answers `ready` for the same condition
the click needs, so the layer disables `Mark read` until it can act and a click never does nothing. Its named-agent restriction excludes
other prose mentions. `reading-link.ts` owns cosmetic owner/paired navigation hints (`read` and
`anchor`, at most one, each with its own shape; `hintSearch`/`hintFragment` are the one spelling of a
hint in a router search or a fragment); Ask capture accepts only that exact hint and removes it from the
canonical admitted URL. The task-era `task` hint is gone (#5825): an old link opens at the top. Reader
capabilities are unchanged.

`needs-you.ts` combines the admitted layers' pending navigation without a stored count.
Only current attached targets enter the header, including registered questions; an unanchored
item keeps its records. `needs-you-header.tsx` owns the menu and one confirmed Clear all.
Readings use `ReadingActions.mark` without advancing navigation. Questions and reviews use `needs-you-acknowledgement.ts`: exact item/version acknowledgements published
by `ThreadStore` in the admitted viewer's own messages. The native decoder protects these
acknowledgements from later own-record replacement or removal. They never answer, decide or close
a domain item. `use-needs-you-versions.ts` binds each version to the inert authored target HTML
and admitted owner state with SHA-256, excluding neighboring anchor context; changed items return.
The captured Clear all confirmation outlives projection refresh. Layer-owned jumps only scroll/focus existing targets
and open question disclosures.

The main app uses one Colab-local `components/rich-input.tsx` editor lifetime and
editable surface. `components/message-composer.tsx` configures its mention nodes,
completion and message submission for Chat, annotations, agent follow-ups, plain
replies and comment edits. The shared input accepts a caller-owned document adapter
and keyboard policy; its optional `accessory` slot is presentation inside the input
below text, aligned to its left edge; adding or removing it retains the editor root,
focus, caret and selection. A caller without mentions uses
`plainRichInputDocument`; it receives no recipient, transport or send capability.
`rich-input-document.ts` also owns the token, caret and range helpers both callers use
(`$richInputTokens`, `$richInputCaret`, `$selectRichInputRange`, `$replaceRichInput` with
caller tokens), so the composer's mentions and the page list's `project:`/`by:` tokens share one
document model and no second editor exists. Exact 0.52.0
`lexical`, `@lexical/react`, `@lexical/plain-text` and `@lexical/history` are app-only
runtime dependencies; only plaintext/history extensions are imported. The source
editor is a separate editing mode. Reader and recovery entries have no composer.

`ComposerEdit` emits one atomic snapshot of exact plaintext and mention references
with UTF16 ranges. The page Owner's reference has an agent UUID and no
machine UUID until a unique current-directory match supplies the pair; directory
arrival normalizes the node in place without changing its original token or
selecting the editor; background normalization cannot reclaim focus.
Paragraphs serialize with one LF, retaining blank and trailing lines. Parent echoes preserve history/selection;
explicit reset keys end a draft's editing lifetime. The shared input synchronizes
the supplied document and decorator snapshot before paint, retaining the existing
root, selection and history guards so the initial Owner chip is visible immediately. Mention-node identity follows edits and undo; removing/replacing an atomic decorator chip invalidates its binding.
`message-mention-chip.tsx` renders presence/removal from the composer's directory context;
only the node's original token contributes to plaintext and UTF16 offsets. `mentionQuery`
opens completion at `@` or full-width `＠` after non-address-like text, including CJK;
`email@host` never routes. No Lexical document is persisted or sent as authority.

`AnnotationInput` owns the draft, trusted action, current content/Ask admission and
immutable one-comment send capture. Echo turns reserve their recipients' status footprint and
remain until the original send settles and its admitted outcomes replace them, so an intent
awaiting its first state cannot flash recovery uncertainty. `use-annotations` owns the open annotation
windows: each is a keyed composer, only one is visible, and a closed one stays mounted while its
send runs. It is dropped once that send settles with a record. A comment that failed before recording, including a reply, stays hidden
with its failed row, files and draft, and `unsentAnnotations` lists it for the page's alert row.
Open restores that window; a failed first comment also opens on its same quote.
Discarding a kept first-comment draft (`discardDraft`)
releases its window. For any retained failure, Edit followed by deliberately clearing its text
and Close releases that window and alert; Send's automatically cleared field does not. The same owner
projects unrecorded first-comment selectors and sending/failed paint state to the renderer;
send and record transitions trigger a render, and unchanged projections retain their identity.
Chat follows the same model with its one composer: the panel stays mounted while closed, so Chat
closes during a send (×, Escape or another panel) and the send keeps running. The composer
reports whether it holds a failed row (`onUnsent`), and the page lists a closed Chat's failed
send in the same alert row, whose Open reopens Chat on that row.
Chat's history mounts its newest `CHAT_TURN_BATCH` (50) turns; `ConversationWindow`'s `earlier`
mounts the next batch as the reader nears the top (or a notification names an unmounted reply) and
keeps the distance to the end across that commit. Mounted turns stay; every turn's ID still counts,
so a batch is never taken for new messages. A batch draws only its own turns: a turn's element is
made once per thread and comment and kept across batches, and the context every turn reads (reply
slots) keeps its identity while unchanged. A turn draws no Asks region and no empty delivery row. Turns are fully laid out: `content-visibility: auto`
changed their heights as they neared the view, which moved Chat off its end on open and the reader
off their turn when a batch mounted.
The 64-entry paint cap prioritizes failed then oldest windows without dropping any composer or
notice. Recording removes temporary paint before delivery settles. No comment text, send handle
or annotation key crosses the frame port. Only a status change fences opening,
closing and Resolve all. `message-send-refusal.ts` shares its button and
explicit-submit presentation gates and classifies closed failure references. The
composer keeps a visible, announced refusal below the field until a deliberate
text edit, retry or successful Send; saved S2/S13 states stay neutral, without an
error mark or a resend action.
Connection guidance and editor normalization do not clear it. This state is local
to the draft, never stored or sent. The discussion contract below owns the reference
codes. The page-owned `creator-default.tsx` preference
shares metadata-first defaults across composers independently of directory loading
or presence; existing and deliberately edited drafts take precedence. `pageOwner`
(`question-registry.ts`) and `PageOwner` (`colabschema/owner.go`) are the one rule for who that is.
Mention-node
provenance is editing-only. The encrypted v1 draft format accepts pending agent-only
references and existing paired records, and restores mentions as manual.
`message-recipient.ts` resolves exact typed names
and distinct UUID pairs for presentation only; LiveAsk re-admits each frozen Ask.
The [browser discussion contract](../../../../extensions/tmt-colab/contracts/colab-v1.md#inline-annotation-conversations-1587)
owns the default recipient, typed/picked binding, eight-recipient fan-out, offline
handling and recipient failure rules. `conversationAsks` owns comment/Ask association
and captured conversation (a batch Ask is associated with every question thread it covers,
its reply with the canonical one); neither prior replies nor display names select recipients.
`answer-batch.ts` owns an answered group's delivery: the origin validator, the Ask text and
`sendAnswers`, which publishes the comments and asks each recipient once. A card calls it and
never publishes comments, composes Ask text or keys retries itself.
The composer consumes an explicit draft-local mention request through its existing
editor, retaining the last selection across action focus and prepending a manual
chip as one undoable edit. The editor has no storage, ledger, notification or Remote capability. `LiveAsk` reports
whether Send adopted an operation. Only an authoritative failure before adoption
starts can be shown locally without inventing a signed Ask row; missing read views
after publication failure remain uncertain. Adopted outcomes come from the admitted stream.
`ask-again.tsx` owns the shared trusted recipient action and in-tab activation fence;
`AskRecordStore` owns the pair-locked durable UUID marker, block-check and adoption. Original
comment association and fresh capture stay with `CommentExchange`/`LiveAsk`, not
with the editor. The discussion contract owns exact eligibility and reload rules.

`agent-directory.ts` (`useAgentDirectory`) gives each Ask binding one explicit
`loading`, `failed` or `ready` state (empty `ready` is a real answer). Replacement
and explicit retry read again, show loading in the same render, and ignore obsolete
results. Mention Sends stay fenced before preparation until ready; plain comments,
draft, caret and token UUIDs remain. Failed discovery shows Try again in place,
kept mounted/busy during retry with focus restored. The page owner projects connection
copy once for every composer: ended uses the same
`EndedBody` sentence/action as the page (in Comments, only its panel notice does); reconnecting says "Reconnecting…" and holds Send
while retaining the draft. Both outrank recipient/discovery and pre-record failure copy.
Recorded or uncertain turns keep their own status; connected copy keeps genuine
recipient/policy and record failures. There is no per-keystroke/recipient read or retry timer.
A `failed` read that Remote refused or ended carries Remote's code as a muted `Code: …` reference
under the same generic line. `REMOTE_STATE_UNAVAILABLE` is any Remote storage fault, so it gets no
sentence of its own; one cause is a full per-device request journal (1000 owned entries per 24 h,
which reads such as `agents.list` also consume, #2170), cleared as entries expire and prevented
by the sync keepalive that stops idle tabs from reconnecting.

Candidate geometry is input-only in the shared Listbox: it uses viewport bounds and
the native popover layer, remaining inside the current modal dialog's ownership.
Management pickers retain their button policy. No native asset allowlist, embedding
mechanism or CSP changes are required; no inline-style/eval relaxation is permitted.

## Read-only reader

`src/reader-link.ts` parses the fragment (strict grammar in the contract), `src/reader.ts`
(`ReaderSession`) derives the link keys and the link's `door` device from the seed
(`link.deriveLink`, `link.deriveDevice(…, 'door')`, `link.certifyDevice`; byte-identical chain on every open), runs challenge, session and sync, and reconnects until access ends.
It reuses `Admission` through its `ReaderSeat` option (link-addressed wraps, owner-log
verification, nothing persisted) and `Connection` with the ticket subprotocol. `src/reader-main.tsx`
removes the fragment first; `src/reader-app.tsx` renders read-only with the sandboxed renderer, and for a link
whose `role` is `editor` also offers the shared Source drawer (`src/reader-source.tsx`, `source-editor.css`), which
sends an edit request through `ReaderSession.edit`: `link-edit.ts` builds the `edit-request` record and its size
refusals (`EditTooLarge`, the one-document bound), `PageAnswer` reads the outcome from the page itself (applied,
changed, or still waiting), and the session's `Writer` seals the record into the link device's own stream with
`Admission.linkAuthor` (via `ownAuthor`, never the member `author`), keeping its pending state in memory only. Every
holder of a link writes that one stream, so a lost race for the next sequence comes back as `OwnAppendRefused`
(serve `CONFLICT`, link sessions only): the `Writer` drops the never-stored entry and the next write seals at the
new head. The shared-link append path refuses it without freezing. The ordinary append path still freezes. The
owner router and the owner's Ask and export modules are not part of this bundle.

## Restart recovery

The owner-socket module description separates static navigation from the registration's
catalog projection. A busy registration mutex still describes Colab's rail, Pages link and
script entry, without Pages count, `needsYou` or Home cards. The shell treats these omitted
fields as unknown and draws no count. Missing or poisoned registration and actual catalog
read/integrity or capacity failures still refuse. This keeps reconnect contention from
advertising a running Colab as absent, without changing owner-session or page admission.

Remote keeps sessions and door cookies in memory, so after a restart a paired browser's
reload receives Colab's private guidance page. That page loads the public `assets/recovery.js`
(`src/guidance.ts`), which lets Remote's SDK check its paired key and call
`reopenSession()` for that tab, then reloads. Inside the one TMT web app (`/page/…`) the host
route does the same before it loads the module: when the composed shell is missing it reopens the
session from the pairing and reads the shell again (`shell-app.ts`). The public reader entry loads
the app in place after `reopenSession()`, and a refusal that is the verified
session limit (`sessionLimit()`, `session-limit-error.ts`) still loads the app, whose own open
shows the limit card, never the unpaired guidance. A session-storage marker
(`colab-recovery:<mount path>`, `src/session-recovery.ts`) spans that reload so a second
guidance response cannot loop; authenticated boot (`mounted.ts`) clears it. A failed or
refused reopen, or unavailable session storage, leaves neutral reopen guidance and never
retries an Ask. Native HTML cannot infer pairing loss from absent owner context. The recovery
script requests one typed SDK attempt with a timeout signal (no bounded retry); only its
`unpaired`, `revoked` or `expired` result reveals the pairing command. Mismatch, capacity and
transport/storage uncertainty preserve pairing and show their approved recovery copy. On an open page's socket close, `Live` makes one read-only probe of the exact old
Connection/Registration/Remote owner. A current pending same-session attempt keeps
that owner while diagnosis settles, even if readiness has already rejected.
Verified session end starts one existing mounted-owner replacement; verified eviction
blocks. A pending failed attempt also blocks on a successful read without session end
or an unverified read failure. An opaque socket disconnect, or a native fetch
`TypeError` during mounted-owner Session replacement, stops the binding with
`RecoveryRequiredError` (original cause retained). A fresh open that Remote refuses with a typed
`ReopenSessionError` reason (`registration.ts` turns it into `ReopenFailedError`; a session is
re-admitted with `reopenSession(previous, {retry:'bounded', signal})`) waits when the reason
may pass (`unreachable`, `unconfirmed`, `transient`) and ends the page otherwise.
An admitted update reaches the page as a fresh detached copy of the whole projection (`Live` clones
it for each listener). The page route passes it through
`shareView` (`share-view.ts`) against the view it holds, so every part equal by value keeps its object and a reply to one thread changes
only that thread's path. Sections keyed on a part, such as the document highlights and the question
layers, do not run again for a change elsewhere, and the document frame is sent nothing for an
update that does not touch it (`e2e/large-page-update.spec.ts` counts what the frame receives).
The view itself is still a new object for every publication: the binding (its Ask facade, its
files) can change without the data changing, and the page must render to read it.
The owner's Source draft is not route state: the route holds a `SourceDraft` store
(`use-page-editor.ts`) and feeds it each replaced snapshot and live update, and only the Source
drawer (`page-source.tsx`) subscribes to it and owns its Save, so a keystroke renders that drawer
and not the route, its thread panel or its other drawers (`e2e/source-typing-renders.spec.ts`).

A page the window leaves while it is live keeps its state in `KeptPages` (`kept-pages.ts`): its fold
Worker, admitted objects and place in the page store. The next `Live` for that page takes it and
resumes as after a lost connection, so it reads only what changed. Kept state grants nothing: the
connection proves owner, epoch and stream positions first, and `ResumeRejected` reads the page once from the
start. Its measured memory is the only limit, and a page that left the verified list, changed its
epoch or outlived the session is released. The main side checks once whatever it draws or stores; it
skips only what it found unchanged itself, never on the Worker's word. `KeptPage.shown` keeps the
discussion, status and to-do numbers that were verified when the page was left, so its first frame is
the page as it was; the new connection's own answers replace them, and a refused resume drops them.
`KeptPage.last` holds what a part of the page found out itself: the last read of the owner's agent
state, which the pill's mark starts from (`owner-activity.ts`).

The page on screen stays until the next one takes its place whole; only the tab says that it loads.
The opening frame (`PageFrame` in `router.tsx`) is for a page whose content is slow, and for a kept
page only when its connection does not come (`KEPT_OPEN_MS`). It shows the page's head only where the list says it is a page of blocks.

What the reader left on a page is separate from that state and has one owner, `leftPages`
(`left-pages.ts`): the scroll place and where its blocks stood, an HTML frame's height, the open discussion, and the selected
blocks or the caret, as ids and places only. It holds the pages that have a tab, in memory. Only a
press on that tab gives a part back, once; a link, a first opening, Back and Forward do not. A person
who puts the focus elsewhere before the page comes keeps it: selection and caret stay behind. Each
part is noted and taken by the code that owns it, block editing through `left-blocks.ts`.

A page of blocks draws the blocks near the window first and the others right after, in pieces of 24
(`later-blocks.ts`, arithmetic in `block-places.ts`). `PageBlock` draws a block in either phase; until
its turn a run of blocks is an empty room (`.tmt-block-later`) with the height that the last visit
measured, or an estimate scaled by the blocks already drawn. So the DOM is not the whole page for a
moment (the caret's block and the one on each side of it always are), and code that needs a block asks for it: `blockNode` draws the blocks around a jump's target
first, `laterTop` tells where a waiting block will stand, `completePage` draws everything at once. The
last runs by itself for keys that search, select, travel or open the menu, when the mouse or the focus leaves the
page (the browser's own Find menu), and for print. `ReadingPosition` keeps the first visible block in
its place for each piece, and a return goes back to the block that was in the window, not to a depth.
A test that measures the page waits until no `.tmt-block-later` is left.

One owner per open page decides what happens next: `useConnection` (`use-connection.ts`) wraps
`ConnectionController` (`connection-controller.ts`), whose state (`connection-model.ts`) is
`connected | reconnecting | ended{reason, action}`. The page reports every failure its binding
publishes (`controller.report`); `settle` maps it. `reconnecting` is silent: the header chip reads
`Private · Reconnecting…`, no card or button shows, the page, drafts and open thread stay, and
writes are held. A lost transport or session retries `binding.reconnect()` after 1, 2, 4 and 8 s,
then every 15 s with 20% jitter, paused while the tab is hidden (`ConnectionOwner`), until it
connects or the failure is no longer recoverable. A series that gives up, or a binding with no
`reconnect`, ends the connection with the failure it stopped on: nothing else drives
`reconnecting`. An epoch advance stops that loop and reopens the page (`PageReopener`, at most
three reopens a minute), then hands the new binding over. The
binding that takes over goes on with the page channel and the view order of the one before, so typing in
an open editor stays in place. HTTP admission refusals retain their
bounded body and code (`AdmissionRefusedError`): named endings stay terminal; a bare 404,
502, 503 or 504 is the door's mount answering for an extension that is restarting or upgrading
(#2929), which says nothing about the device, so it is `retry` and `Live` waits in the silent
transport loop above, as it does for a network failure; other stale or unclassified refusals
use the finite reopen path (five attempts at 0/1/3/8/15 s), with the existing reconnect-failure
sentence if it is exhausted. A revoked or unpaired device still ends there, because every retry
opens a fresh Remote Session first and Remote refuses it. A recoverable 403 or 503 during
page opening refreshes the same-device Session once through the mounted owner before
rediscovery; its abort signal fences registration, and concurrent Live reconnects share that
owner's pending replacement. PageReopener still owns the finite attempts and timing. Other
admission refusals never extend the transport loop. The page route keeps no loader match after the
reader leaves (`gcTime: 0`): the binding it loaded closes with the page, so entering the page again
loads a fresh binding instead of showing the closed one as Live while it reloads. While the reader
stays, the match never goes stale (`staleTime: Infinity`): a thread selection rewrites only the
address fragment, and a reload for it would replace the binding and close its writer under a send
in flight. `ended` replaces
the page with one card: the failure sentence and the one action that fits (`Pair again` with the
command only for verified revoked, expired or missing pairing; a way back to the space for a
page that is gone; `Reload` for ended sessions, access refusals, identity mismatches and a device
at its Remote session limit, and generic reconnect failures; none for an oversized change). A live
Chat composer owns its ended sentence/action once; archived Chat uses the non-modal BrowserPanel
`panel-notice`, and other drawers keep the same sentence/action in the `notice` row under the header.
Comments keeps its `panel-notice` between the caption and its scroller, so the reason and action stay
in sight and cover nothing; no Comments composer repeats them. `Live` stays
the transport owner: it keeps its bounded resync
and publishes failures, and no longer decides terminal or recoverable for the page.
One table, `connection-state.ts`, classifies every token the live path can fail with (sync frame
codes, Remote refusal codes, HTTP admission refusals, a few short messages, each `ReopenFailedError` reason): what recovers
it (`resync` on the same session, replace the `session`, `reopen` the page for a new epoch,
`retry` a fresh open, or `none`) and which sentence it ends with. Verified pairing loss is a
separate cause from page access ending; a saved identity mismatch never proves pairing loss.
Generic reconnect failures offer Reload and Return to space, never a pairing command.
Only access-ending refusals (denied access, identity mismatch or verified missing/revoked/expired
pairing) use the red failed mark. Other stopped connections use the neutral circle and
`not connected` state, with the `Preview stopped` title. A failure before the page opens
keeps the separate open-failure presentation below. `live.ts`, `readmit.ts`,
`connection-model.ts` and `terminal-failure.ts` read it; none matches raw strings. A signed
`REMOTE_CLOSED`, `REMOTE_GRANT_CHANGED` or `REMOTE_SERVE_STOPPED` replaces the session once,
silently; the access card shows only when that fresh open is refused (#2619).
A terminal failure card uses a `strings.ts` sentence and readable code label
(`terminal-failure.ts`); revoked and expired pairing have distinct sentences. An unknown
non-admission token is not automatically recovered and gets the generic sentence. The raw
diagnostic remains bounded to 120 characters in the reference title rather than its visible label. A test requires a decision for every `SYNC_ERROR_CODES` and
`REMOTE_REFUSAL_CODES` entry, so a new code cannot ship as a raw headline or an accidental retry.
A page that cannot open (the root error on `/pages/…`) is decided once by `openFailure()` (`open-failure.ts`)
from the same classification, because the open has no deadline (#3975) and ends only by a closed connection,
a protocol violation or a refusal. A failure that reopening may cure (any recovery but `none`, and the
`session` and `generic` causes) is plain copy ("This page could not open."), a Retry that runs the page
loader again (`router.invalidate()`; the router then shows the same opening frame as a first open),
Return to space and the raw token as the muted `Code: …` reference, with no red state. A page over the
read limits (`large`) is the same card without Retry, with the way out (`tmt colab export`) and a
readable label in place of the token.
Only a refusal (access ended, not paired, page gone, session limit, or no verified page key)
keeps the red card, now with its sentence instead of the raw message. The recognized generic
reconnect sentence is retryable and uses that same plain open-failure card. A test decides every
`CONNECTION_CODES` entry. Other routes keep the plain root error.
Eviction and management-changed keep their own cards. A device at its Remote session limit
(`REMOTE_SESSION_LIMIT`: Remote never evicts an attached session, #2585) is refused with the
verified `limit` and `settingsUrl`; `sessionLimit()` (`session-limit-error.ts`) turns the boot open's raw
`RefusalError` and a bounded re-admission's `capacity` cause into one `SessionLimitError`, which ends
the page or the mounted tab (`MountedNotice`) with `SessionLimitBody` (`session-limit.tsx`, shared with the
eviction card): close another page, the limit, the one `tmt remote settings sessions-per-device <limit+1>`
command, the settings link and `Reload`, which opens the page once a session frees. A capacity reason
without its verified refusal stays a generic ended page.
Remote refuses a device whose clock is over a minute off without a reason. After a boot open refused so,
`clock-difference.ts` compares this device's clock with the `Date` that Colab's server puts on every answer (its
entry file needs no session; Remote's own answers carry none). Over the limit, `MountedNotice` tells the difference
and which way it goes, and the runtime opens again by itself once the clock is set. Within it, or when no time could
be read, the refusal keeps its own words and its one retry after a minute.
Ready-page transport failures retain bounded same-session catchup. Superseded callbacks,
readiness, publications and diagnosis cannot alter the current attempt. Recovery
never re-sends an Ask or generates a new mutation. Pending own-stream envelopes
may be re-delivered through the Writer's existing staging path; exact accepted
envelopes deduplicate as `Replay`. The Writer's leader tab also owns the immutability of the
stream's keys: before sealing, the fold's read-only `own-conflict` command answers whether a
write sets a key the stream holds with a different value, and the leader refuses it with
`OwnRecordConflict` (a hint to the submitting tab, like the append refusal) without closing
anything; `AskController.recover` then records nothing and the next observation reads again. The
check is complete because the leader serializes writes and an append resolves only after the
connection has admitted its receipt, in the queue that runs the next write's check. If automatic recovery fails, the page's own bounded
reconnect loop and then explicit Reconnect first reuse the admitted mounted-owner replacement on the same Live binding. The
stopped write fence remains until the fresh Connection and projection are verified;
then a new Writer uses the identical stream key and the new Ask facade resumes
read-only observation. Recovery keeps the admitted Ask view and mounted composer
drafts; all sends and publications stay blocked until verification. An open annotation
stays mounted while its retired Ask facade is absent and rebinds after replacement.

A failure that passes by itself (`passes` in `connection-state.ts`: no answer, or a refusal that says so)
is waited out by the page view and by the app that did not start: they ask the mount and open again once
it answers. A fault of our own code is a `TypeError` too. `AnsweredFailures` (`readmit.ts`) tells them
apart: five equal ones while the mount answers each time end the wait, and the card offers Reload. One
unanswered probe is a stop and begins the count again (#9434).

A tab that outlives an app upgrade says so (`app-build.ts`). The build is the hashed entry
module the page references (`assets/index-<hash>.js`; every response is `no-store`, so a
reload always fetches the served build). On a failure path (mounted registration, a live
page ending) and on route resolution, at most once a minute, the tab reads its own root page
uncached and shows the non-blocking `Colab has been updated.` row with a Reload action only when
the same bundle name has a different hash. The row sits directly under the fixed header and
`--colab-update-height` (set by `data-colab-update` on the root) extends the header metric, so
the page moves down instead of being covered. Inside the TMT web app the document is the shell's:
the running build is the one the Colab module was made with: `vp build --mode module` (always after
`vp build`, in the same `dist`) writes that app build's hashed entry into `assets/colab-module.js`
as `__COLAB_MODULE_BUILD__`, so nothing read after the module loaded (an upgrade can land between
the import and `mount()`) can rename it, and the checks read the paired mount against it. The build
fails without that entry, and `scripts/verify-module-build.mjs` (in `build` and `build:bundles`)
fails when the shipped module carries anything but the entry `dist/index.html` loads; `build-stamp.ts`
holds the one rule that names a build, shared with `vite.config.ts`. The row joins the shell's sticky
bar under the header. The local preview, being unpaired, has no running build and shows no row, and
the dev server, which defines no stamp, shows none either. An offline read, an unreadable page, or a page of
another kind (pairing guidance, the reader) never counts. There is no polling and no
automatic reload: Reload is the reader's action, and unsent in-tab drafts follow the existing
rules (device-stored per page, so a reload restores them when storage works; see
`draft-store.ts`).
The same check reads `GET api/serve-release` (the serve release handler and contract). An installed serve
follows verified `current` selections without an installer hook: receipt-bound executable,
read-only app/store preflight, idle drain up to 60 seconds, then ordinary store startup.
New writes stop during the drain; admitted saves and attachment maintenance finish first.
Pre-cutoff failure keeps the old serve, names manual recovery (`restartFailed:true` in
its release status, and stderr of the next commands) and is retried with a growing pause. Post-cutoff failure names the release and manual recovery, exits
unsuccessfully and never claims rollback. The native release handoff uses
normal stop: an owned Remote is reaped, an attached Remote stays up. The selected release
execs through ordinary startup, so Remote ownership/stop reporting stay truthful without a
guardian or handoff. An owned door briefly restarts on its saved port. Browser
reload stays explicit; old serves still show the named manual restart row.
A recovery press does not dismiss it or take focus from an active composer. Mobile
Chat closes its modal drawer to reach Reconnect; its DOM selection is retained only
for that recovery and restored when the same connected composer regains focus.
Concurrent clicks share one in-flight attempt. Network failure returns to the waiting
notice and editable draft without another automatic reopen. Eviction, authority,
admission and page faults remain terminal. Only a typed fresh `SessionEndedError`
permits the existing guarded `recoverSession`/reload fallback, whose successful
reload restores device-stored drafts only when storage worked. The card makes no
draft-persistence promise for that fallback. The guarded fallback marker still spans its reload: only its
explicitly started network failure clears the failed marker. Automatic guidance
keeps its marker until authenticated boot clears it.
The Remote restart and retained-draft cases in `acceptance/ask.spec.ts` verify
original-ID observation, no resend and fresh explicit Send after recovery.

The Go serve door adapter supervises only the Remote process group it started.
It leaves an attached Remote running. A stop failure or unconfirmed cleanup
remains visible in the result. The acceptance harness checks the owned process
group and socket after stop.

## Persistence layout

- The data root comes from one fixed `storage.root` API call through the absolute
  `$TMT_EXECUTABLE` (the public Core API). A missing or invalid root fails
  before any state is created; `spaces` creates nothing.
- State is `<dataRoot>/colab/` (owned 0700, no symlink) holding `owner.key`, `serve.lock`,
  `keyring.lock`, `space.db`, `settings.json`, `work-index.json` and `template-index.json`
  (rebuildable per-page caches) and the
  socket `door.sock` (0600 files). The layout is the
  Go `extstate` package; Colab adds only its file names and
  error codes. A settings change is one `extstate` document update (the shared lock
  in `<dataRoot>/document-locks/`, an atomic rename, a five-second wait whose refusal names the
  file and the exact `tmt colab settings` retry), so a reader takes no lock and a crash leaves the
  old file; a file past its 4,096-byte bound is refused, never replaced. `space.db` waits five
  seconds (`store::BUSY`) for another connection. `Keyring` publishes the owner seed create-only; an existing wrong-length key
  fails closed (`COLAB_KEY_INVALID`) and is never replaced. The seed never leaves
  `Keyring`; callers ask it to sign or seal.
- Storage and ownership each have one place, so either can be replaced later: only `colabstore` and its
  `pagestore` use SQL, and only `openOwner` and `openPages` (`serve/server.go`) open them, after
  `AcquireServeLock`. `serve/page_switch.go` has the owner's switch and the stop rule, `serve/backup.go` the copy of a
  space, and `sqliteopen.Hold` keeps a database at one moment while it is written. `go/internal/archtest` guards both, and the [contract](../../../../extensions/tmt-colab/contracts/colab-v1.md#one-owner-and-stored-changes-8101)
  states what a replacement must keep. The owner takes a `pageowner.Store`. The owner and store exchange `colabpage` records.
  Each load hands the owner a handle valid only for that store and page until the next load.
  The local `page.Pages` keeps the SQLite store for backup, guests and addresses. With no `Space` the owner
  has no write-back. Each store runs `go/test/colabpages/storetest.Run` with its own fixture. A server
  database would take `colabstore`'s place and file storage the place of Remote's attachment files. Several
  serves on one database would need a lease with a number that grows with each owner, checked by the store
  inside every write transaction, so that a serve that lost the lease cannot write (#8232).
- A share service has a page store and no `space.db`, Remote, devices or agents. `sharepage` has its rules and compiles for WebAssembly; its store
  also runs `storetest.RunBeside`, for addresses and comments. `serve/share_service.go`
  opens and runs it, `share_door.go` and `share_owner.go` are all it answers, `share_store.go` has its folder and files, and
  `pagestore/addresses.go` its addresses. Its browsers use the connection of Remote's guests (`serve/guest.go`). The command
  exists only in a build with the tag `colabshare`. The [contract](../../../../extensions/tmt-colab/contracts/share-service-v1.md) has the behavior.
- **The page store is off until the owner moves all block pages.** Under the serve lock, `serve/page_move.go` backs up the space and publishes one settings marker after verification in either direction. Its rules are in `colabschema` (`delta.go`, `page_change.go`,
  `page_trash.go`), its owner in `pageowner`, its tables and key in `pagestore`; the
  [contract](../../../../extensions/tmt-colab/contracts/colab-v1.md#the-page-store-8101) has the behavior.
  `page.Owner.Read` lets `pageowner.Set` follow `space.db` and compare. `page/write_back.go` takes typed text
  back to `space.db`, `colabstore/unwritten.go` keeps the mark, and `serve/page_store.go` decides when:
  anything that reads or writes `space.db` content past `page.Owner` calls `pause` or `settleLocal` first.
  Tabs come in through `serve/page_sync.go`. In the browser `page-change.ts` has the rules,
  `page-channel.ts` the page across connections, and `block-text-sync.ts` the text being typed.
  `pageowner.ForTests` has every
  page come in, and `archtest` refuses a program that sets it. `go/test/colabpages` runs the `page`, `serve` and
  `colabcmd` tests twice, off and on: a test there must hold for both, and a child process it starts gets
  `colabpages.Env()`.
- `space.db` schemas are append-only (the store schema): 1 ciphertext (pages, streams,
  receipts, checkpoints), 2 owner authority (membership log, recipients, devices, epoch
  secrets, wraps, `owner_operations`), 3 `device_registrations`, 4 `baselines`,
  5 nullable checked server-observed content time on `pages`, 6 nullable original content
  publication scope on `owner_operations`, 7 page labels (replaced in 13), 8 bounded confirmed-publication metadata, 9 `link_admissions` (a live
  link's cloud admission token, dropped with the link), and 10 `link_publications` (links whose cloud
  row may exist, until their removal completes). 11 and 12 cache cloud rows and edit decisions; 13 `projects` and `page_projects`, which replace `page_labels`. Migration leaves legacy times null and legacy
  outcomes unscoped without backfill. Epoch
  secrets are local key material, not an encrypted-at-rest guarantee.
- `Store::open` creates and migrates, first copying an existing store (`schema::backup`:
  `space.db.pre-v<N>.bak`, 0600, partial file synced and renamed; once the migration commits, the copy just
  taken and the newest other stay and the rest go, and a failed migration prunes nothing; a failed copy
  refuses to migrate with `COLAB_STORE_BACKUP_FAILED`; SQLite's backup API reads through a separate
  read-only connection while migration retains its writer reservation, with no raw source-file opens;
  the snapshot retains schema and row data while SQLite owns its header cache/change counters;
  the store has a rollback journal, and a serve turns the write-ahead log on (`UseLog`) until `Close`:
  [what is on the disk](../../../../extensions/tmt-colab/contracts/colab-v1.md#what-is-on-the-disk)) and, for a newer store, naming the newest copy this
  build can open in the `COLAB_STORE_NEWER` message (`schema::copies`; contract: Copy before a migration).
  `Store::read` and `Store::write_existing` open only
  existing 0600 state owned by the user, create nothing and never migrate;
  `write_existing` requires the serve lifecycle lock and exactly the current schema.
  Database admission checks path metadata without opening a separate file descriptor, so it cannot
  release another connection's POSIX locks; SQLite opens retain `SQLITE_OPEN_NOFOLLOW`.
  Both existing-state paths check the version derived from `MIGRATIONS`; a future
  schema fails closed with `COLAB_STORE_NEWER` and the `tmt upgrade` instruction.
  Current-schema CLI inspection rejects an older migratable schema with
  `COLAB_STORE_OUTDATED` and "Run tmt colab stop, then tmt colab serve --background."
  Refusal never migrates; serve applies the existing migration history. Human
  errors omit schema numbers; JSON preserves both versions and a runnable `next`
  command array (`tmt colab stop`, then `tmt colab serve --background`, or `tmt upgrade`), including through
  operation-correlated errors. Human hint sentences stay separate.
- Receipts are create-only: an exact retry returns the stored receipt, a conflicting
  envelope freezes its stream. Checkpoint publication prunes a shared prefix only when
  every namespace with updates there has a checkpoint at the same sequence/hash; pinned
  checkpoints and receipt identities survive. The publication store bounds local pruning at
  the verified paired checkpoint and preserves owner-fold anchors. A retained legacy stream
  publication cursor does not affect local pruning or recovery eligibility. The retirement keeps
  stored rows intact. Capacity returns `Fault::Capacity`; it does not evict data.
- The shared create-only append samples the injected server clock only for new
  content, in the same transaction as its receipt. Page time is nondecreasing; exact
  replay, own/discussion/Ask updates, checkpoints and policy/epoch changes do not
  refresh it. A failed later operation receipt rolls back content and time together.
  The verified bootstrap checks the owner log and supplies the retention policy and
  last edit to inspection and mounted discovery. Neither reads historical cloud
  confirmations. The existing tables and rows stay intact.
- The store never decides authority. Callers verify signatures, roles, sessions and epochs
  before an append (`Admission`, below).

## Owner-local transitions

- The native page fold verifies the retained owner hash chain and derives page and issuer policy from
  signed statements. A SQLite read snapshot supplies epoch keys, cuts, certificates,
  checkpoints and tails; objects are verified before they are decrypted, and content
  merges go through the isolated decoder. A baseline must match its signed descriptor.
- `transitions::Engine` owns one decoder per page and is the only signer of statements.
  The owner transition code dispatches admitted requests for membership, links,
  page policy and epochs.
- Preparation (decoder work, baselines) happens outside the writer reservation; the commit
  rechecks head, page epoch, namespace cuts and device projections. A moving snapshot is
  retried three times, then returns `STALE_HEAD`.
- Signed statement, secrets, baseline, wraps, page epoch and the operation receipt commit in
  one transaction or not at all; `owner_operations` makes an exact retry return the saved
  outcome with its original head. Callers propagate mutation errors so everything rolls back.
- `page::commit_publication` reuses the immediate device transaction and a
  content savepoint for a verified sealed batch plus one scoped terminal outcome. Expected
  admitted rejection rolls back content/stream/receipt/device/time changes before retaining the rejection;
  unexpected failure rolls back the enclosing transaction. Original-key replay returns exact
  bytes after current writer admission, without effect fences, quota charge or time refresh.
  `publication_status` is a read-only original-key lookup with caller-supplied current authority;
  it never issues a chain or persists UNKNOWN. Shared capacity includes scoped outcomes in
  existing page budgets across epochs, without eviction. The contract owns wire details;
  CLI `page patch`, its serving route and browser Save call it; Save reaches it through
  `Admission::commit_save`, not `LocalWrite` IPC (see
  [Page source and export](architecture-sync-decoder.md#page-source-and-export)).
- Link seeds are borrowed for key derivation and never persisted or returned
  by the owner transition code. While the seed is borrowed, the same transaction derives the link's
  devices, one per `link::Transport` (`door`, `hosted`: `link::device_chain`, byte-equal to the
  `authority-v1.json` `linkDevice` and `linkHostedDevice` oracles; `device_signer` and `device_id`
  are the same derivation), and keeps their chains as device rows naming the `link.add` statement
  in the membership store; they are never registrations, so `local_streams` does not
  treat them as streams this machine writes. A reset or removal revokes the rows with the link;
  the cloud snapshot publishes every live one. Each transport has its own stream, so a door/hosted
  race cannot fork one stream (#3174).

## Admission and lock order

- The serve router treats registration, session, pages, management, the reserved page-publish, page-edit, page-lock,
  page-compact and device-events routes and the reader challenge/session routes specially. The root-local
  management, page-publish, page-edit, page-lock and page-compact routes deny any request carrying a forwarded
  `tmt-device-context` or device-event header (`local_denied`), and Remote refuses to
  forward the reserved `/.tmt/` subtree from browsers.
- **Lock order: the sync lock before the `Registration` mutex**.
  Management serializes with sync first, so an owner change and the shutdown of matching
  live handles are one step.
- `registration::Registration` owns the store/keyring pair. It verifies both
  remote-owned extension-key certificates against the full forwarded owner context before
  signing. Remote owns pairing, cookies and grants.
- Pins (`page_pins` in schema 17, #4356) are display-only owner-store state beside projects: `page.pin`
  (`{pageId, pinned}`, empty `expectedRevision`) goes through `Engine::set_pinned` ->
  `Store::project_transaction`, no head change and no receipt. The list builder puts pinned, non-archived
  pages first in pin order with `pinned:true`; `drop_page_pin` runs in the archive transaction and
  `delete_page_data` removes the row, so unarchive restores nothing. `SPACE_PINS` (20) bounds them.
  The app keeps the owner's order for pinned pages (`pinnedFirst` in `projects.ts`, the quick switcher's
  `pin` rank when nothing is typed), `ManagementPort.setPinned` signs the request, and Home's
  `PagePinAction` and the page header's pin control (hidden on a phone, where the title needs the room) call it. The Go CLI exposes `pin` and `unpin`.
  Browser discovery preserves this display order and validates visible page IDs for uniqueness. The list names no deleted page:
  `livePages` reads every ID once, takes deletions from the signed log and gives each live row its
  `shortLength`; `NamedPages` answers a short selector with the deleted pages included, for the CLI
  and for `GET /api/pages/named/`.

- Projects (`projects` and `page_projects` in the store) are display-only owner-store
  state; a project exists on its own, so one may hold no page. Schema 13 turned every earlier page
  label into a project of the same name. The two writes, `page.projects` (whole-set replacements for
  up to 64 pages) and `project.manage` (create, rename, delete, and `pins`, the whole ordered sidebar list; the signed frame names the space scope
  page `SPACE_SCOPE_PAGE`), are management requests that bypass the engine's statement path
  (`Engine::set_projects` / `manage_project` -> `Store::project_transaction`, no head change, no
  receipt, last writer wins, all-or-none per request), and `page_list()` serves them as `projects`
  per entry and at the top level of `/api/pages` and the CLI catalog. They are never a log
  statement, so a project change never contends with sharing changes. `delete_page_data`
  removes a page's assignments (the project stays); an open page is one that still has its epoch
  secrets.
- Page summaries (comment count, pending-item count, who made the page, the page's own
  work) are display-only values for the owner list that only the owner fold can read, so the serve keeps
  them in an in-memory `SummaryCache` keyed by each page's fingerprint (epoch, membership head,
  receipt and checkpoint counts, read in the same store transaction as `page_list()`). A list
  read replies at once with the fresh entries, omits `summary` elsewhere and schedules one
  single-flight background worker (`summary::drain`) over every stale page, most recently updated
  first (`recent_first`), reading that order again every `REFRESH_PAGES` pages; the worker folds
  through a second read-only `page::save::Source` (its own opener, `with_summary_source`), never
  the request path's store, keyring or decoder. A drain folds each page at most once (its `tried`
  set is keyed by page ID, so a page an agent keeps writing cannot hold it): a failed or timed-out
  page keeps no summary and waits behind pages not yet tried at its fingerprint. The cached `work` is the page's own
  (`work_index::page_work`, the same derivation the CLI index uses); the list read resolves each
  fresh page's row and parent across the fresh entries with `work_links::Graph`, so a followed
  page's stage is never cached. The same projection caches complete reading
  descriptors and the named pending passages with the latest comment
  excerpt (`needs` ranked review, question, reading and capped at
  20, text made inert), never a second state owner. The cache retains at most
  `PAGES` entries, including failures; catalog reads prune deleted pages. The owner-only chapter-details
  route reads one current fingerprint without decoding on the request path; complete results are
  bounded by `SUMMARY_DETAILS_BYTES`, pending/failed entries remain unknown. The summary values are
  not persisted; the title is, by the next entry.
- Page titles (`page_titles` in the store) are the owner's local plaintext title
  projection of an active page. The two summary workers write it as a by-product of their fold
  (`summary::summarize_current`); CLI `inspection::ListTitles` reads current rows once and folds only
  missing/stale titles, also filling them through `TitleWriter`'s lazily opened `Store::write_existing`
  handle, which never creates or migrates state:
  the page's full fingerprint is captured before the fold and compared again inside the immediate
  `project_transaction`, so a concurrent edit, membership change, archive or delete installs
  nothing. A row keeps the head-less `page_progress` key, and `page_titles()` serves only a row whose key is current.
  A write error is ignored by design (the row is rebuildable); `page.archive` drops the row in its
  own transaction and `delete_page_data` drops it with the page. The serve calls
  `Registration::start_summaries` once at start (the same single-flight `summary::drain` a list read
  schedules), so a store upgraded to schema 16 fills without the list being opened; no backfill state.
  `Registration::close` first runs `SummaryCache::close`, which stops the worker before its next page
  and joins it: a serve that exits inside the worker's commit leaves a hot journal that read-only
  `Store::read` cannot roll back (`SQLITE_READONLY_ROLLBACK`, #6235).
  `Registration::pages` reads the current rows in the catalog's own transaction (`CatalogRead`) and
  `attach_to_catalog` adds them as `title` newest page first while the reply stays within
  `DISCOVERY_BYTES`; mounted `spaceHome` shows that title instead of the browser's hint.
- Revocation arrives as a revision-ordered device event and commits one short transaction
  (`colabstore/ended.go`); the statement and the pages' new keys follow as the contract's
  "Ending access" says. Every writer calls `Owner.FreshKey` or `ReadToWrite` before it reads the
  page it writes, and the store refuses one that did not (`ErrKeyDue`). Equal or older events and already-revoked
  devices write nothing and close no tunnel.
- The native source reader defines the interpretation of a page's numbered lines (LF records that keep their
  LF, a CR is content, an empty page is one empty line) and of a range's hash; the anchored patch
  and the ranged read both use it.
- The native CLI captures one existing `page::read` snapshot for whole source, exact line
  ranges and bounded literal grep/context blocks; revision and range hashes refer to that
  same snapshot. `--out` uses `export::publish_source` to publish exact bytes through the
  existing owned staging/exclusive-file owner, without overwriting a destination or
  changing full-fidelity export. Read projection carries no write or transport authority.
- `page patch` evaluates an anchored change (exact find,
  hash-fenced line range or unified diff) as a pure function of the source `page::read` folds
  to, then goes through `commit_source`, the shared source-publication path,
  so limits, the markup check, the no-op and lost-reply replay retain one owner.
  Repeated find/replace pairs match the original source and commit together; overlapping
  ranges refuse. Existing-page `page write` refuses before reading source input. The
  evaluated base is fenced by `PublishOptions::base_source_sha256`; a stale base or commit
  re-evaluates on the page as it is, at most 3 more times, unless `--expected-revision` fences.
  The browser Save's merge uses the same evaluator (`apply_hunks`, `conflicting_hunks`), so a
  hunk places by the same rules in both front doors.
- The edit analysis owns the regions a source edit replaces: `content_hunks` (a bounded Myers line
  diff, each region trimmed to the characters that differ; an edit past 400 changed lines or the
  step budget is one region over the differing span). The isolated decoder child emits one delta
  per region, last to first, so text between far-apart edits is not rewritten and the source is
  byte-identical after apply. `EditScale::of` and `is_large_rewrite` (more than half of the source,
  with no minimum page size) measure the same regions. `Decoder::prepare_mutation` sets the scale on
  `PreparedContent`, and the publication carries it to the receipt.
  The CLI turns a warning, a non-minimal update or a large rewrite into the one `read`
  command a patch receipt names; a normal edit names nothing. `print_receipt` uses the same
  scale to add a `large-patch` warning in JSON and human output after a large patch applies;
  this advice never refuses publication under `--strict`.
- `PageUsage` is the page's usage: the tail count and bytes the write path refuses
  at, the checkpoints, and the whole state with its gzipped size from 256 KiB. The fold counts
  them once (`UsageCounts::add`, `MaterializationInput::usage`) for the refusal and for the
  report, so the two cannot disagree; `page read` returns it as `usage`.
- `page compact` asks the serve (route
  `page-compact`, `Server::compact_page` under the sync mutex) or, when stopped, runs
  `page::compact::request` under the lifecycle lock. `request` is the automatic combine with a
  trigger of one change plus the report, then `page::owner_fold::fold_others` (the owner fold,
  #3983): it combines other owner-member devices' streams as folds signed by the local writer and
  reports `folded` / `left` / `unfolded`; a stream a fold cannot cover stays and is named.
- History rebuild stays in the existing compaction owners: `compact::checkpoint_updates`
  selects the current-history/non-public content policy for both self checkpoints and owner
  folds; `Decoder::rebuild_content` GC-encodes only a complete original writer document in the
  isolated child, replaying it to verify projection and client clocks. Pending foreign structs
  or delete sets retain merge-only bytes; own records keep their existing merge path. The whole
  page's source/metadata/own equality guard still precedes publication. `rekeyer::history_pass`
  reuses `Server::compact_page` and its lock/notifications, visiting one eligible page per minute
  at existing content-tail thresholds even without an object channel. Existing paired heads
  without a tail are not rewritten; histories shrink only at their next checkpoint after a new
  edit. Signed old-epoch cuts, their pinned originals and committed tails remain retained, as do
  latest paired checkpoints and ordinary own history. The Store's existing paired-prefix and
  confirmed-publication pruning stays the only payload-pruning owner; no broad old-epoch delete
  or epoch reset is added.
- The storage report distinguishes additive retained payload bytes separately from SQLite file/free-page bytes;
  The publication store shares the exact prune predicates with its read-only estimate; an optional
  bounded object-channel namespace usage reports charged attachment allocation without blocking reclaim.
  The owner-only storage routes use current device admission and the existing sync compaction path;
  the local automatic-clean timestamp is written best-effort only after a successful real pass.
  Unknown attachment inventory remains null, not a fabricated zero; object removal stays in #5284.
- The serve management handler holds strict DTOs and device-signature admission and adapts to the
  engine; it never writes authority tables or chooses baselines, cuts, wraps or epoch
  keys. The Go CLI is root-local:
  `ls`, `show`, `open`, `share mode/link/history`, `retention`, `archive`, `delete` and
  `project`; `ls --project` filters the owner catalog.

## The page list (space home)

The home route `/` is the page list (`home.tsx`); there is no Today view. `/all`, the list's former
route, redirects to `/` with its search (`beforeLoad`), so an old link or history entry still lands
on it. The list reads the loader's `spaceHome()` pages through `useHomeSpace` (`home-space.ts`),
which fills a missing title by the bounded hint read; the ⌘K search is the header's control.
The native summary derives pending target IDs from the admitted owner fold and
`page_check::summary`'s static-source quote associations (200 ms projection bound), without
executing authored code or trusting device labels. Native questions count each registered open
entry from the verified answer projection, including one whose markup was removed;
readings and reviews retain their existing deduplication. Shared vectors pin these states and
other pending kinds. Browser question-count adoption follows #5146. A missing summary is unknown,
never a false zero. Returning through the existing Home loader or reloading reads again; while a non-archived
page lacks a summary the visible list also reads every 2 s, at most 15 times (`home-fill.ts`;
`rereadInPlace` puts the window back, since the router scrolls to the top when a load renders).

`page-layers.ts` composes the existing question/review/reading owners for the page; the action
owners report lifetime separately from stale-outcome presentation fences.

Manual `state` is independent of the sub-page-derived `stage`; selected states are a union and missing
state does not match. A legacy single-state saved filter is read as one selection. Include
archived is a union, while the Archived tab remains archived-only. `shortcuts.ts` validates saved
filters and names; `shortcut-store.ts` persists one versioned browser-local record per space,
rereading before each synchronous mutation. `use-shortcuts.ts` observes same-page events and
browser storage events without polling. No store, record access or event subscription exists until
its space is defined. Home calls `ShortcutStore.migrate` once for explicit project pins;
automatic suggestions are excluded, records and marker persist together, and owner pins are
unchanged. Corrupt/newer data and failed writes are reported and retained.
`shortcut-dialogs.tsx` owns Save and the Edit/Manage filter editor, matching previews and
ordering. Its fields use `BrowserField`; project, multi-select state and additional-condition toggles
use `BrowserCountChip`. Home shows applied conditions as removable search chips and adds conditions
through its Filter menu. The end of the stage tabs row offers Save/Edit; the sidebar Shortcuts group opens Manage.
Manage opens the shared ordered list, then an editor with a back action; Save as shortcut opens the
editor directly. The opener regains focus on return. These preferences are not synced or shared.

`home.tsx` renders the list from the same pages;
`manage-page.tsx` holds the shared management dialog host. The React-free filter owner is
`page-list-filter.ts`; Home, shortcut matching and dialog previews reuse its conditions and
`projects.ts` matching. The filter lives in the route search
(`validateHomeSearch`: `q`, `project[]`, `by[]`, `sort`, `stage`, `archived`, `needs`,
`state`, `includeArchived`, `shortcut`; an older link's `scope` joins `project[]`; the router merges its result
over the raw query, so it names every key and sets an unreadable one to `undefined`), never in
component state, so a reload, Back and the quick switcher share it; the editor (`page-list-search.tsx`, the shared
rich input; every condition is one of its tokens, in the fixed order `project:`, `by:`, `state:`, Needs me,
Include archived; Needs me is also the Needs you tab, and the other tabs are not tokens) holds only a
draft until Enter applies it. Filter choices, tabs,
a row's project button and a token removal apply at once and change the same token set, so a
condition looks and sits the same however it was added; typed text stays a draft. `stage:` is a third suggestion kind that
is never a token (below). A row's `summary` (the contract's
Page summary section; `bootstrap.ts` validates it, including the work row and parent, and holds
`AUTHOR_BYTES` and the 2 MiB `DISCOVERY_BYTES`) feeds the separate author, updated and comment-count metadata and the
`◆ Needs you` mark, and the `by:` filter and free text read the author; a page without a
summary shows only what the list already knows, with no placeholder. The Needs you tab (a chip
in a list without tabs) sets `needs=true` in that search and keeps the
active pages whose summary is `waiting` (`needsYou > 0`; an unknown summary is never counted); it
combines with the project, author and text filters, and another tab leaves it. `projects.ts` is pure: project grammar (the owner
store's), counts (`projectCounts` also lists the space's projects that no page is in), filtering and
sorting, and the whole-set `withProject` change. `applyProjectChanges` sends `PROJECT_REQUEST_PAGES`
(64) pages per request in ascending order, sequentially: each request is atomic on the owner,
the batch is not, and a failed batch reports "Updated N of M" so a retry converges. Creating,
renaming, deleting and pinning projects are one `project.manage` request each, whatever the number of
pages: the dialogs call `ManagementPort.manageProject`, so there is no batch to resume. `ManagementClient`
signs `page.projects` and `project.manage` requests with an empty `expectedRevision` (no view, head or
verification: projects are display-only and the reply is only checked for shape); a `project.manage`
frame names `SPACE_SCOPE_PAGE`. The space's project names reach the list as `SpaceHome.projects`
(the discovery reply's top-level `projects`), so an empty project shows in the page menu and the manager. Management controls (the Archived tab,
row actions, project dialogs) render only when the transport has `management`; a reader
keeps search, sort and filters because `projects` arrive in `/api/pages`. The projects in the search are the list's base: tab counts, Needs you and the
suggestions see only pages in all of them, and nothing about them is remembered on the device. Search
suggestions count the pages the tab shows, while the manage dialog counts every page in the project
and says how many of them are archived.

`project-dialogs.tsx` presents the manager as separate project cards with active and archived
counts. Its New project action uses the same Home-owned creation state as the module menu.
The creation form names the project and optionally selects its initial pages, with archived
pages explicitly labeled. Rename and delete replace the manager with one centered shared dialog;
cancel returns to the named card action, and a successful write returns to the refreshed manager.
Only one native modal is active. Busy requests retain their existing dismissal fence, and merge,
archived impact and partial-write/refusal outcomes keep the same project contract and writer.

The list follows the concept website’s `/#/colab/pages` composition: a hero with New page, the owner's actual pinned pages in pin order,
then view tabs, project-scope pills, search and Sort, then the list. `page-list-items.tsx`
owns display-only pinned cards and rows; Home retains filtering, selection and all write lifetimes.
Pins wrap after three on a wide screen and stack on compact screens; no pins means no card block.
Project membership remains plural; `projectTone` maps exact names deterministically to existing role tints for header, pin and row tags; missing summaries never become a fabricated stage.
Wide rows have Title, Project, Stage, Updated, Author and Access columns, with compact sub-page-count words under the title; compact rows stack metadata without sideways overflow. Unknown authors stay absent; a long author is one ellipsized line with the full label as its tooltip, and a project name used as the heading wraps in at most two lines with the full name as its tooltip, so neither moves `New page` or the row height. The shared
flat tabs show separate numeric counts and wrap on compact screens, without a horizontal scroller. The `New page` action (`new-page-dialog.tsx`) still gives the
`tmt colab page create` command with `CopyCommand`; the browser creates no page.
The list fills the shell content pane using the shared `tmt-ui-page` insets. Home is its one vertical viewport: hero, pins, controls, rows and footer scroll together; `.page-list-scroll` adds no nested scroller. Successful action feedback stays in a visually hidden live region; refusals remain visible.
Home passes every matching page to a `windowed` DataTable, which draws only the rows near Home's
viewport (`@tmt/browser-ui/windowed-list`): spacers keep the undrawn rows' height, the focused row
stays drawn, and the keyboard reaches undrawn rows. `useListTop` (`page-list-rows.ts`) returns Home
to the top when the filter, view or sort changes. Selection and its header checkbox operate on the
current matching pages, including rows not drawn.

`NewPageDialog` adds Close through the shared dialog footer; it offers the literal machine command,
not a browser-side create operation. `CopyCommand` owns the native copy button and its decorative
mark, trusted activation, disabled admission and clipboard feedback; denial keeps the command
selectable. The connection guide uses the same helper. `PageOperationDialog` likewise supplies
Cancel and its lifecycle action through the shared footer. It only confirms the operation and
names the first five titles for bulk actions; Home retains statement submission, busy dismissal
and verified, awaiting or refused outcomes. The shared dialog owns the divider and action layout.

The list controls retain one flexible search with its chips, Filter and Sort in normal and sticky
states, separated from tabs and table by `space-l`. All controls use `control-size-l`; the sticky
bar adds New page, `space-s` vertical padding, paper surface and bottom rule. Phone actions
are square icon controls. Only the background/rule fade; the editor and commands stay mounted.

The views are the tabs All, Needs you, Discussion, In progress, Done and Archived, in that order
(`BrowserTabs variant="flat"` with wrapping); `list-stage.ts` owns the stage vocabulary (`HOME_STAGES`,
`DEFAULT_VIEW`, `HomeView`, `pageStage`, `stageCounts`, `takeStage`). `stage` in the route search selects a stage or `all`, `archived`
selects Archived and wins over `needs`, which selects Needs you, and the absent key is `DEFAULT_VIEW`, All (a list without the
management port has no tabs and is every active page). A mounted address names the list as `/page/?work=list` and carries none of this search, so `keepListSearch` (`list-history.ts`) stores it in the history entry's state and `parseLocation` reads it back: a reload, Back and Forward return to the list as it was left, and a fresh visit opens `DEFAULT_VIEW`. Each label counts what the scope holds: an archived page
counts only under Archived, and a page whose summary has not arrived (`pageStage` is `undefined`; a
fresh summary without `work` is in discussion) under no stage, so it is in All only. A stage is one
state with the search: a typed `stage:<name>` (`takeStage`, applied with Enter) or a suggestion pick
selects the tab and leaves the search text, and a tab click removes one still typed. A row shows its
sub-page progress (`page-work.tsx`: the count from `summary.work` as `done of total sub-pages
done`); an empty stage tab names its stage, an empty
In progress offers Discussion and All and never opens another tab by itself, and a stage tab says
`Reading page details…` while `useSummaryFill` is still reading (at most 15 re-reads) and a page in
the scope has not reported, so a cold start never claims a tab is empty. A page waiting on the viewer
shows a waiting-colour dot with `Needs you · N`: the badge retains its readable word/count, so
the state remains explicit without colour. The row's actions (open in a new tab, projects, archive, the ⋯
menu with `Manage page`, `Archive…` (or `Restore…` when archived) and `Delete…`) show on hover or focus where there is a pointer
and stay on touch; under 480px the new-tab and archive icons give way to the ⋯ menu. `Home` owns the open `ManagePage` dialog and its captured page ID/title above the rows: a list refresh that removes a row, including the last page after deletion, does not discard its pending request. Explicit Close or leaving the list ends that dialog. Archive and
delete confirm in `PageOperationDialog` and run `runPageOperation` (`page-operations.ts`): the four
steps `ShareDialog` runs (`read`, `prepare`, `send`, `verify`) for one `page.archive`, `page.unarchive` or
`page.delete` statement, ending `verified`, `awaiting` (acknowledged but its log not read back, said
so and never called done) or `failed` with the management error code. An archived row offers `Restore…` and `Delete…`. Restore requires an archived, non-deleted
page in the verified owner log. Its owner transaction preserves content, keys, epochs and access
policy while committing the statement, projection, monotonic `pages.last_activity_at_ms` reset and receipt together.
`pages.last_update_at_ms` remains the last content edit and is unchanged by restore.
Exact receipt replay does not refresh activity. Archive and restore end existing page sessions
with `RESYNC_REQUIRED`; replacement verifies current policy before writing and never submits
retained drafts automatically.

Each row has a leading checkbox (`BrowserListRow`'s `leading` slot) when the transport has
`management`. The selection is a set of page IDs in `Home`; what counts is the selected pages the
list shows now, so a tab, scope or filter that hides one drops it. While one exists `BulkBar`
(`bulk-bar.tsx`) appears below the search/scope controls (the draft survives in `Home`): add to or remove from
a project (`withProject` per page and `applyProjectChanges` batches of `PROJECT_REQUEST_PAGES`; a
page already in eight projects is skipped and said so), `Archive…` (not in the Archived tab) and
`Delete…`. Under 480px (`useMedia`) the bar is one row: the count, an `Actions` menu with the same
four commands and `Clear`; the project choice then opens in `ProjectChoiceDialog`. A bulk archive or delete confirms with the count and the first titles, then
`runPageOperations` sends one signed statement per page in order, each through its own read, prepare,
send and verify; the first refusal stops the batch, `operationStatus` names the page and reports
`Updated N of M pages`, and the pages not reached stay selected. `usePageListKeys`
(`page-list-keys.ts`) maps `/` (search), `j`/`k` (move between rows; Enter and Ctrl/Cmd+Enter act on
the focused link as before), `x` (select), `e` (archive the selection, or the focused row) and `l`
(that row's projects menu, through `BrowserMenu`'s `openRequest`); Escape clears the selection, and
on an empty search it leaves the search. The keys fire only for a trusted unmodified press whose
target is the page or the list's own section: never in a text field, never above a menu or dialog,
never in a hidden list.

The TMT web shell's module menu (`colab-shell.tsx`, rendered by the leaf's `BrowserShell`)
shows All pages, device-local Shortcuts, Dashboards and Colab settings. Shortcuts open their
saved list filters; the rail uses already remembered page rows and `shortcutCounts` for known
matching totals and attention counts, omitting values whose required data is unavailable.
All pages has a list icon; shortcuts have bookmarks, a muted plain total and an attention dot
whose count remains in the tooltip and accessible name. The sentence-case Shortcuts heading
has the text Manage command; saving starts from the list bookmark, without a rail add row.
Shortcut rows are navigation only. The shared Manage list owns edit, delete, move controls, drag
and Alt+Arrow requests; `ShortcutStore` persists their order. Read failures appear below the
Shortcuts heading with Retry. Manage is disabled with an explanation without management or a store;
failed writes remain in the dialog.
The list's `scope` route field remains a base filter: `inScope` (`project-scope.ts`) determines
the pages feeding rows, tabs and search suggestions, and a `project:` token narrows inside it.
The default scope is device-local: `readScope`/`writeScope` keep it per space in
`localStorage` (a refused access means All pages), the home loader redirects an unscoped `/` to it
with `replace`, and choosing All pages removes it. A scope the space no longer has (a stale link or
a remembered project that was deleted) shows All pages and is neither redirected to nor rewritten.
The list's `AppHeader` names the current scope (All pages without one) in the bar's title slot as
`Colab / <scope>`; its hero keeps only the one-line description and the scope's actions. Other routes
name their section the same way. A page's bar names no project and the brand links nowhere
(#7148): inside the shell the bar draws no brand, and a standalone header's brand is a named group.
On a phone (≤900px) the bar keeps only the title; the rail's All pages still returns to the
remembered scope.
`cli_management::selection` adapts public CLI inputs to strict existing DTOs;
its shared page resolver reuses the short-link helpers to admit unique UUID prefixes
from the verified complete catalog, including retained deleted IDs, before
read/write/export/management effects. Domain requests, JSON and confirmations keep
full IDs. Ambiguity lists authenticated titles and shortest candidate IDs;
missing/deleted prefixes refuse without changing state. Other ID operands stay strict.
`ls` keeps verified catalog metadata and membership-head consistency, but full content checks run
only for title misses. It omits layout fields; `show` retains full title/content/layout inspection.
Its work/parent display uses only current `work_index::cached` entries, without a second fold or
index write; work admission and explicit work reads retain their existing scan path.
Link removal and Reset capture complete verified assignments. Deletion requires `--yes`.
Explicit frozen delete retries bypass only the missing catalog view so the engine
can replay the retained receipt. Retention reads use verified policy without a decoder.
It uses the private socket IPC when `serve`
holds the lifecycle lock and the offline path otherwise; an uncertain IPC reply never
falls back to a second writer. Management errors
are exact plain codes/statuses; malformed or mismatched replies remain uncertain.
A non-frozen CLI management intent may rebuild once after a verified pre-effect stale
head, revalidating the same target and confirmation scope; explicit IDs/revisions,
changed scope, a second stale head and unknown outcomes never rebuild (colab-v1 Local management CLI).

- `readers::Sessions` keeps at most 64 ephemeral challenges, tickets and active readers
  (`CAP`), with a one-minute challenge and ten-minute session. Readers are page- and
  epoch-scoped and never owner devices. A link session writes only through `sync::Access::Write` and
  `Append`: `Sessions::writer` reads the live link, so its role admits `content` and `own` (editor),
  `own` (commenter) or nothing (viewer), signed by the link device (`Admission::device`); the fold
  stays the authority on what a stored original means. No link has `Access::Save` or `Publish`: an
  editor link asks for a text change with an `edit-request` record (`Writer::edits` gates the
  serve applying it, below). Every other frame stays denied.
- The serve settles a link device's `edit-request` records under the native own schema: `Server::apply_edit_requests` reads the page's `own` projections from a fresh
  read-only view outside every lock, authorizes the writer through
  `Admission::authorize_link_save` (a live editor link, from the owner log; only `Denied` or
  `Expired` is the link's answer and refuses, any other error leaves the request undecided) and runs
  the request as a `SaveJob` with `for_request` through the same `run_save_job` and `finish_save` as
  a browser Save, answering no peer. Decisions live in the Store's `edit_decisions` (schema 12), at
  most `EDIT_DECISIONS` per epoch, checked before a request is saved. A link session schedules
  settlement after storing its own original; the next connection poll settles the pages in
  `State::requests_due`.
- Version-2 `edit-request` records carry only a question's handled/reopen state and agent; an old tab's `creator.set` is answered with what to do. The native schema and serve own grammar, target comparison and the bounded Core identity read. The serve
  automatically publishes through the existing metadata `SaveJob`, without an approval queue.
  The relevant content before-image is checked before a fresh conditional revision, so the request's
  own append does not invalidate its base. Schema 19 retains the first terminal save result with
  the decision; owner-authenticated `edit-result` own records transport it to the local share-link
  reader. Recovery uses the same operation journal before reevaluating a target and republishes
  only a lost receipt. Source-request behavior is unchanged. The [contract](../../../../extensions/tmt-colab/contracts/colab-v1.md#editor-metadata-requests-5195-a-5256)
  owns fields, identity refusals, provenance and replay rules. `link-metadata.ts` builds requests
  and retains their receipt observations and UI status across dialog closure, UI recovery and
  same-epoch reconnects;
  `Objects.statusWriter` and the client codec bind results to verified owner membership and the
  exact request. `reader-metadata.tsx` owns direct editor controls and the frozen before-image
  of a question, independently of Source drafts. The local entry supplies its existing own sender; page/epoch replacement ends observations and the door writer/tab channel.
  Viewers, commenters, archived pages and absent legacy registries gain no actions.

`quick-switcher-dialog.tsx` composes the website Search presentation over the existing
source and ranking owners. Its project menu edits the same `SearchEdit` as query chips;
there is no separate filter state. The result list keeps native links, plural memberships
and real author/waiting metadata, with a shared-dialog footer for keyboard hints.

The same host is the global search (#4841) when it is given a `SwitcherSearch`: a
`@tmt/browser-ui/search` registry whose groups list beside Colab's, and the host's own `go(href)`
for everything that is not a Colab page. `quick-switcher-groups.ts` composes the list: the
`navigation` group first, then Colab's (the pages as ranked, with the project and author filter
already applied, and the projects the text names, when `projectHref` is given), then each other
provider in registration order, matched on the text alone and capped. Colab's `Listbox` takes an
optional `group` per option and draws consecutive options of one group under a quiet heading in a
`role="group"`; the list stays one combobox with one active descendant, and a list where no option
has a group keeps its flat markup. A provider item is chosen as `registry.find` has it at that
moment, so a withdrawn or replaced item cannot open. `search-entry.tsx` mounts the host off the
Colab route as `mount(container, { transport, registry, navigate, pageHref, go, projectHref })`
returning `open(opener)` and `dispose()`, with the bar's one Command/Ctrl+K listener left to the
shell; the module exports it as `mountSearch`, which links the module's stylesheet for as long as
it lives. A host with no transport of its own mounts it as `mountSearchSession(container, options)`
(#5267): `search-session.ts` (`createSearchSession`, no runtime imports) owns `mountedTransport` and
its close behind one stable `PageTransport` whose reads wait for the bootstrap, so the dialog opens at
once and shows the loading and failed states it already has. The document is not Colab's, so the
session names the mount from the module's own URL (`mountOfModule(import.meta.url)`, the confined
import) and `mountedTransport(signal, { mount })` runs `discover(..., { locate: false })` through the
`ManagementClient` too: no location read, no `history.replaceState`, no `hostInShell`. The transport
starts when mounted, a
failed or `pagehide`-closed one is tried again by the next `open`, and `dispose` aborts a running
bootstrap and closes it once. `options.placeholder` replaces the field's text (`search.placeholder`
in the host). Without a `search` the host is the page switcher it always was.

In Colab's own shell the router's host is opened by the shared top bar (#5237): `OwnShell` in
`colab-shell.tsx` installs the common controls (`openSearch` takes the opener into the host's
`control` and calls `activate`; `remote` is `useShellRemoteStatus`, the presence this page already
reads), the host takes `shortcut={false}` so the bar's one listener is the only one, and it is
`allowed` on every route of that shell. That dialog is still the page switcher (no registry yet).
`SharedTopBar` (`shared-top-bar.ts`) tells `ColabHeader`, `AppHeader` and the page More menu that
Search, Theme and Remote are the bar's; the hosted mount leaves it false until `useTopBarReady` (#5239).
`page-header-actions.tsx` groups admitted page actions under Share, Organize, Content and Page in
its shared-bar More menu, with icons, access detail and trailing file metadata. Its standalone
fallback retains Theme and Remote; the compact project-pin fallback remains in Organize. The reader
menu groups only its admitted actions. `BrowserMenu` owns the shared presentation and keyboard behavior.

The quick switcher's data (#2599) is React-free except one hook. `quick-switcher.ts` ranks the
list's own `PageSummary` rows for the list's own `PageFilter` (no second index or parser): match
strength of the free text, then a page waiting for you, then `max(opened, updated)`, ties by title
and ID, archived pages and an `exclude` page left out before the result `limit`. `recently-opened.ts`
is the device-local record behind "opened": one IndexedDB key per space (`recent-pages:<space>`),
the newest 100 page IDs with their open times, closed-shape validated, written by the page route
once per load under a Web Lock, never synced, exported or signed, and empty when storage is
unavailable. `quick-switcher-source.ts` reads `spaceHome()` and that record each time a switcher
opens, shows the last list of the same transport and space at once (the one a switcher read, or
the one the space home loader remembered with `rememberPages`) and refreshes it, and drops a
result that arrives after a close, a reopen or a change of transport or space.

## The dashboard

Code identifiers, files and stored values keep the older name `shell` (`ShellPage`, `shell-page.tsx`,
`meta.shell`); the UI, the CLI and the contract say dashboard.

A dashboard opens in the owner app as `ShellPage` (`shell-page.tsx`), mounted by the page route in place
of the HTML frame; the app owns every pixel and the document supplies only data. The look follows the
concept website's Team dashboard (#4784): the page's own head (its title as the h1, the greeting as
the subtitle), then one card ("Your pages, at a glance.") holding the maintainer agent's lines, three
count tiles and, below them, the Pages list beside the selected page. `shell-grid.ts` is the plain
per-item view: `shellCells` matches each item, in `order`, to its
source page in the space list (title, archived, last edit, Needs you count, author, first project); a
page the list does not show is `unavailable`, never linked, and a reference grants no access.
`shellByline` names the summary writer only by the Core-resolved display agent, never by identity,
and `pagesChangedSince` counts the distinct source pages edited after the summary.

`shell-model.ts` is the pure computation, given the cells, the owner chapter details and a clock:
the referenced pages are the distinct available, non-archived pages (a page named by several items
is one chapter); `waiting` is the sum of their `needsYou` (the number the page header shows); a page
not waiting and edited within seven days is in progress (`inProgress()`, the one place a page's work
stage can replace that rule); waiting chapters come first, then in progress, each by update time with
the dashboard's `order` as the tie-break; older pages fold into `earlier`. A chapter's passage is the
pending item an item names (a reading ID or an anchor equal to a pending ID), else the first pending
item by rank (review, question, reading), else the latest comment, else the item note;
`pending` only while a waiting page's details are unanswered. `shell-sections.tsx` draws the parts
(`ShellHead`, `ShellSummary`, `ShellCounts`, `ShellPages`, `ShellAside`). The Pages list numbers the
chapters, then the older pages under their own heading; each row is a button that selects its page
(`aria-current`; Enter or Space selects, the arrows only move focus), and the selected page beside the
list (the first one until a row is chosen, or the one a return from its page names) shows who and when,
its passage and the ways to open it: deciding first when something waits, else the page. The counts
select and focus the first row they count; where the two columns stack, choosing a row brings the
selected page into view.

A chapter's panel (`shell-panel.tsx`, `ChapterPanel` in the app's `BrowserDrawer`) opens from the
selected page's "Open to decide" button when the window is at least 900 px wide (`useWide` in
`shell-page.tsx`); narrower, that action is the same link to the page as before. It is the page
route's `open` search parameter (`openSearch` in `reading-link.ts`, a page ID, dropped otherwise), and
only a chapter of the dashboard opens one. Opening pushes a history entry; closing from a panel this
window opened steps back, and one that arrived by link only drops the parameter. The drawer returns
focus to the trigger (or the chapter's row after a reload). `withViewTransition` wraps open and close
in the browser's view transition when it exists and motion is not reduced. The panel shows the chapter
details' `needs` and `latest` as text and links to the page, the passage and the anchor, and holds no
page session of its own. Its first action, "Decide here", swaps that body for the page itself
(`EmbeddedPage` in `router.tsx` renders `OpenPage` with `embedded`, the same component the page route
renders): the compact bar of the page's header actions and status, the work band and the document. It
is panel state, not the address, so Back still closes the panel; "← Summary" goes back. The page
opens through the same transport call as the route and the panel owns that one live binding, closing it
when it leaves the page (summary, full page, Esc), so a page never holds two on the same own stream
and a second app instance is never needed. The embedded page's drawers and menus stay the app's
modal, viewport-level dialogs (top layer; Esc closes the topmost only); its `PageEnvironment` writes
no tab title or thread fragment and its `PageRouting` has no home link or crumb.

The page reads the space list once (`spaceHome()` through `useHomeSpace`, so a missing title is
filled by the same bounded hint read as the list); a failed read keeps every page as a row in the
older list with a notice. The selected page's actions are real `Link`s (`pageLinkKey` keeps the modified-open behaviour); a
passage that names a reading adds the page route's `read` hint, and an anchor item's element adds the
`anchor` search parameter (`pageSearch` in `reading-link.ts`). The page route then asks the renderer
to `reveal` it: the frame counts the elements with that exact id and, only when exactly one exists,
reports its top so the host scrolls there, finishing the scroll if the frame grows within two
seconds and the reader has not moved; anything else leaves the page open at the top with a short
notice. Before it leaves for a chapter the page records the page in its own history entry
(`shellFocus`), and the dashboard selects that page and restores focus to its row when the browser
comes back. The layout holds no per-user state; a dashboard whose value
was not admitted shows one state line instead of an empty page.

Passages come from the owner chapter details (`reading-details.ts`, the optional owner-only
transport port `readingDetails`) of the first `READING_DETAILS_PAGES` chapters, through
`ReadingDetailsQueue`: one read in flight, aborted when the page is left; a failed read is published
as `unavailable`, so a chapter never loads forever. The dashboard stores and writes none: opening a
chapter never marks a reading read (only the page's own `Mark read` does), and returning to the
dashboard reads again. Editing stays with the seven validated actions; the browser has no edit
controls, and the shared readers keep `ShellNotice`.

## Trusted browser management

- `management.ts` owns frozen device-signed selections, transient link seeds and
  projections from `Admission.statements()`. Its metadata reader reuses `Frames`
  for current baseline/statement chunk transport without opening content or a Worker.
  POST acknowledgments never change policy: verification requires the exact signed
  revision/hash and matching change, even when later owner commits exist.
- `mounted.ts` supplies one management facade through the mounted tab lifetime and
  current registration. Views and prepared requests retain their originating client;
  session replacement refuses old mutations, while acknowledgment verification is
  read-only under the new registration. It never opens another Remote session.
- `share-dialog.tsx` supplies the trusted modal for share/link/history and
  retention/archive/delete controls. Private access is “Only me”. The owner pairs
  devices through Remote and shares with others by link. Keep signed member statements
  readable for owner bootstrap and historical grants, roles and revocations.
  Unexpected failures retain a bounded, redacted
  name/message cause and report it once without changing the displayed error code.
  `router.tsx` supplies active/archived home
  filtering and refresh after changes. Archive commits end only that page's sync peers
  with RESYNC_REQUIRED; paired tabs reopen with read catch-up, retaining drafts for Copy
  and removing publication controls. Other acknowledged or uncertain policy changes close
  the old Live binding, including its writer and Ask observer. Local samples have no management capability.
- Archive verification uses its same readable page. Delete uses another readable
  page's owner log plus discovery absence and the frozen initiating context.
  Without that evidence, last-page deletion remains acknowledged/awaiting
  verification. A dropped/DENIED target socket never erases the acknowledgment.
- `expiry.ts` formats the retention setting and local last-edit date.
  `retention-hint.tsx` shows the setting in the list menu and About.
  The CLI retention read reports the policy, last edit, last activity and
  auto-archive deadline. Its seven-day mark applies to auto-archive.
  The contract defines the JSON fields and the archived title warning.
  The link artifact is a transient ID/seed, not a new reader URL/import grammar.

## Sub-page relationship admission

`work_links::Graph` owns cross-page relationship checks and diagnostics; the stored work value
keeps accepting old links. Admission permits one parent at any depth, with no cycles.
`work_admission` maps refusals to `COLAB_LINK_REFUSED` and a stable reason shared by native JSON
and browser `workresult`; it runs for list actions only, since the summary is the value's own rule.
First, though, it refuses every action but `work.migrate` on a page still at version 1
(`COLAB_WORK_NOT_MIGRATED`), and its creation preflight does the same from the work index;
`work::apply` refuses the same, so a racing write cannot rewrite the value either.
CLI `subpage create` and `page/subpage_create` run its creation preflight before a page is made,
then the ordinary attach admission and publication fences. Detach and move are always admitted so
stored conflicts remain repairable; value and authority/revision checks still apply.

Explicit `tmt colab show PAGE --json` diagnostics share admission's `work_index::scan` graph,
refreshing only changed page fingerprints in the rebuildable cache, and report connected-component
conflicts through `page.warnings`. They neither rewrite links nor
change deterministic parent selection or bounded legacy resolution. An invalid component refuses
new links; unrelated components remain usable. `page/save::SaveResult` and the strict app
`save.ts` parser preserve the optional refusal reason through `SaveRefused`; older owners may omit it.

## The work band

Every ordinary page draws `WorkBand` (`work-band.tsx`) between the link bar and canvas, pinned
under the nav on the signed-in and reader routes; dashboards do not draw it. It lists sub-pages
only (#5820). `subpageTree` (`work-tree.ts`) derives the rows: direct sub-pages from the page's own
`work.order`, deeper levels and titles/states from owner-list parent links, counts from direct
sub-page manual states, and Add refusals (self, ancestor, already attached). Archived pages leave
every level and count but keep their links; the serve's list `work` and the CLI's progress use the
same rule (`Graph::progress` takes the archived set), while `subpage ls` still lists them marked
`archived`. The owner list comes
from `useLinkedPages` (`work-stages.ts`), without wider rows or child subscriptions; share readers
make no owner reads and get no counts. The list is one CSS grid whose rows are subgrids, so the
right-hand columns align at every depth. Its measured height participates in renderer viewport
room; expanding/collapsing resizes the existing frame without remounting or another scroll region.
`Live` still retains optional owner progress details through `ProgressReads` in
`reading-details.ts` (one active and one trailing read per burst, no polling).

`PageWorkBand` (`work-band-live.tsx`) adds the owner controls: the manual state menu through
`PageBinding.metadata('page.state', ...)` with an explicit page-state revision scope; a row's state
chip and Detach (`subpage.detach` on the page whose list holds the row) on another page through that
page's binding, opened for the one write and closed; the row menu's Open, which navigates in the app
through `PageRouting.open`; and `AddSubpageDialog` (`work-add-dialog.tsx`), which sends one
`subpage.attach` or one `subpage.create`, so a refusal leaves nothing to clean up.

## Short owner-page links

- The native catalog and browser `short-links.ts` derive UUID prefixes from the existing
  complete verified catalog, including retained deleted IDs (ID/deleted flag only). Archive
  filtering and deletion never rebind a prefix; no alias state is stored.
- The serve router admits the mounted alias and emits a same-mount relative redirect. Registration
  supplies metadata through the existing owner snapshot, without decoding titles. Anonymous
  requests retain only their requested prefix through root pairing/recovery guidance.
- `router.tsx` resolves the `/short/$prefix` chooser from its existing admitted transport;
  one live match canonicalizes to the full page route, deleted matches show disabled untitled
  rows or the deleted-page view, multiple matches show plain links and none
  use the unavailable-page view. The chooser and deleted view reuse `ColabHeader` through
  `AppHeader` and the shared `NoticeCard`; only their list rows own additional styling.
  `bootstrap.ts` preserves only the strict alias target on pinning.
- `Reach`/`Status` keep full JSON links and add `shortLink`; human output and auto-open use the
  Remote root alias. Human `ls` puts the page title first, with the same shortest unique catalog prefix as its link;
  JSON and `show` retain full IDs. Ask composition captures the catalog prefix in `Live`, preserving full
  signed scope, legacy source-link admission and unchanged reader links. See the contract for
  Remote's root-redirect dependency and exact URL/JSON shapes.
- Explicit `open [PAGE]` reuses this catalog/link boundary and the shared opener without
  starting services. JSON/no-open never launches; stopped Colab
  reports the serving next step. This does not replace browser admission.

## Browser title hints

- `title-cache.ts` owns optional encrypted title records scoped to space/device/page.
  `keyring.ts::titleKey` owns their local non-extractable AES-GCM key, without changing
  Remote-certified device keys. The existing IndexedDB record helper owns durable writes.
- `Live#publishViews` passes accepted folded titles and their exact admission
  registration to `mounted.ts`. Mounted tab ownership/current registration fences
  the best-effort cache write. Rejected folds and replaced sessions cannot supply hints.
  `TitleCache.remember` reads the stored hint first and seals and writes only a changed title
  (or a record that no longer opens), so a reconnect or another tab folding an unchanged page
  writes nothing.
- `mounted.ts` runs one Home read at a time per transport (`spaceHome`): readers that arrive
  while it runs share its result, each keeps its own signal, and the load is cancelled only when
  the last reader leaves before it finishes. A finished load is never reused. The load folds the
  owner chain once for every listed page (`projectPolicies`, which `project` agrees with page by
  page); `admission.ts::applyLifecycle` is the one archive/restore/delete transition.
- `mounted.ts` also owns one `PageListFeed` (`page-list-feed.ts`) per transport, behind
  `watchPages`: one held `api/pages/after/<token>` read per browser (the Web Lock holder; other tabs
  hear its BroadcastChannel hints), re-armed on each answer; a visible tab steals the lock, and a
  refused or failed read waits `PAGE_LIST_BACKOFF_MS`, reads the list once and holds again (colab-v1
  Live page list). `design-system-pages.ts` follows a draft with the root's
  subscription plus that feed's component revisions, never a connection per component (#6162).
- `Live#publishViews` reuses an Ask intent's verification (`VerifiedAsks`) only while its
  signed record and the writer's signing key are byte-identical; any change verifies again.
- Home reads hints only after verified discovery/policy. `home-titles.tsx` admits visible
  uncached rows through a one-page queue (24 attempts and 16 MiB of incoming sync frames
  per Home generation). `mounted.ts::readTitle` uses the existing Admission/Connection/Fold
  path without Live, Ask, an editor or Subscribe. It serializes canceled generations until
  their read work joins; `TitleCache.fillMissing` cannot replace a foreground/cached hint.
- Paired Live and the shared reader explicitly Subscribe after catch-up. A valid
  Subscribe selects the foreground stream; existing early
  write wakes are unchanged. A Home Hello/ACK does not select it.
- `router.tsx` and `share-dialog.tsx` use them as display labels, with UUIDs under Details and the
  explicit unopened fallback; the parent tab title follows the live page. A later
  foreground fold replaces stale hints; cached titles changed elsewhere remain stale until
  opened. Missing/corrupt cache data never authorizes or denies access.
- The cache adds no plaintext server field, native schema or Worker/renderer capability.
  Crypto/scope tests live in `test/title-cache.test.ts`; real IndexedDB reload and
  safe rendering are covered in `e2e/live.spec.ts`, and native page-create title
  propagation/profile isolation in `acceptance/titles.spec.ts`.

## Manual page state and progress (#5504)

Ordinary-page `meta.pageState` is a closed value in the encrypted content document; the native decoder, browser fold and structured metadata action share the validation and admission boundaries. The work index keeps only a fingerprinted derived copy for fresh owner projections, while direct-page progress is computed from the direct sub-pages' own manual states, one level and never recursively. Shell pages have no manual state. The contract owns state values, progress buckets, unknown data and CLI shapes.
