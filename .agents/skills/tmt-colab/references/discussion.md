# Discussion modules

The [colab-v1 contract](../../../../extensions/tmt-colab/contracts/colab-v1.md#own-stream-discussion-records-1427)
owns record fields, limits, revision semantics and trust boundaries.

- `thread-records.ts` admits strict inert thread/comment JSON and projects
  consecutive writer-owned revisions with verified page/epoch scope. It uses
  historical envelope keys for display, never current publication authority.
- `thread-store.ts` owns current connection admission and serialized parent
  actions, setting a display-only publisher timestamp at each publication. Thread
  creation batches the opening comment with its thread through
  `Writer.submitOwnRecords`; foreign replies remain in the replying stream.
  `createChat` reserves the writer device UUID for one null-anchor page/epoch thread,
  refusing duplicate creation under the same writer lock. `commentForAsk` rechecks origin IDs/revisions before freezing an Ask.
  `captureConversation` captures prior comment/reply references on explicit Send;
  `conversationForAsk` revalidates that frozen set against admitted records, excluding
  later arrivals and refusing edited/deleted context.
- `fold.worker.ts` prepares immutable bounded own batches without committing;
  `writer.ts` keeps the existing lifetime lock, shared sequence and durable exact
  ciphertext retry. `Live` publishes discussion from its committed own view.
- `thread-status.ts` folds immutable status actions by causal depth and writer/action-ID
  ties after record scope and historical writer-key checks. Legacy `resolved` supplies the
  initial state; missing/cross-thread parents and cycles remain inert. The contract
  linked above owns the grammar and ordering rule. Status actions do not transfer
  creation, anchor, deletion or comment-edit ownership. `ThreadBinding.setStatus` uses a
  captured previous-action reference; publication failures preserve the effective state.
- `thread-status-coordinator.ts` freezes unique mentions and prior signed recipient UUIDs,
  overlaps recipient discovery with writer admission, then confirms the durable status before
  detached sequential notification attempts. The per-thread fence remains held until those
  attempts settle, coalescing repeated same-state clicks. An opposite action proceeds
  immediately and supersedes the older task, which skips remaining recipients. The same directory
  snapshot supplies every attempt; `LiveAsk.notifyStatus` retains FrozenAsk, AskController and the own
  ledger's current admission/grant checks. Loading and result re-checking never notify.
  `Live` supplies `ThreadStore` its verified thread projection only for the exact current
  own snapshot, connection and admission; otherwise the store re-reads admitted records.
  Resolve/Reopen controls show their pending action with a busy/disabled fence; publication
  failure clears it and shows the existing error.
  `thread-status-notification.ts` re-admits the committed action/recipient and captured
  discussion before Ask freezing, then projects held/refused/failure/uncertain outcomes
  without granting dispatch. `thread-status-view.ts` owns the shared status metadata,
  non-Chat open count and browser-local attention cleared only by an explicit parent open.
- The [Go record schema](../../../../go/internal/colabschema/own.go) validates typed records.
  After the [page fold](../../../../go/internal/adapters/colab/page/fold.go) verifies the streams,
  [`View.Conversations`](../../../../go/internal/adapters/colab/page/export.go) derives owner-device
  authority from certificate issuers separately from signing keys. The
  [discussion projection](../../../../go/internal/adapters/colab/page/discussion.go) folds only
  owner-device status actions in causal order. An owner action admitted at the revocation
  cut remains effective, but the revoked device cannot publish again. The browser uses
  `Admission.readAuthor` for admission and `Objects.statusWriter` for status authority.
  [CLI thread reads](../../../../go/internal/colabcmd/local.go) use the same projection as export.
  [Resolve and reopen](../../../../go/internal/colabcmd/threads.go) prepare agent status actions
  without recipients or dispatch. [`PrepareOwn`](../../../../go/internal/adapters/colab/page/publication.go)
  uses the isolated decoder for that writer's own stream. [`serve.Publish`](../../../../go/internal/adapters/colab/serve/local.go)
  commits under the offline lock or through the root-local `page-publish` route.
  `inline-slots.ts` measures the question, reading and review overlays; `renderer.ts`
  admits their cosmetic spacers on the existing channel. The iframe holds no record
  authority. A thread reference activates only a thread in the parent's admitted projection;
  the [contract](../../../../extensions/tmt-colab/contracts/colab-v1.md) owns its markup.
- Answer blocks: `questions.ts` validates inert authored structure and fixed plain-text
  answers; `question-layer.tsx` associates verified ordinary annotations by the
  renderer's existing normal quote resolver. `components/question-group-card.tsx`
  owns drafts and visible recipient chips, delegates explicit Send to `sendAnswers`,
  and supplies controlled `QuestionCard` panels. For both HTML and structured questions,
  `components/question-discussion.tsx` keeps a separate annotation draft mounted while
  the question is folded. Discuss sends an ordinary anchored comment without a
  `questionId`. A choice label is plain text in that comment. Use in draft updates the
  local answer selection and leaves submission to the reader. Each current answer is presented once
  with its existing comment actions and Ask status; the underlying record stays unchanged. Shared replies/retries resolve from
  verified comments and Ask records, with the canonical thread rendering the reply.
  Send includes the immutable registered `questionId` on each ordinary answer comment before
  its independent Ask. `questionStates` consumes verified own comments for Open/Answered/Handled;
  source-removed registrations remain visible in Questions and pending counts stay per registration.
  Dismiss removes the source through the page edit path, then handles an open question;
  Undo restores the source and reopens a question that was open before dismissal. Success notices
  expire after six seconds; failed metadata writes keep Retry available without reversing the edit.
  Handle/Reopen use the owner-only conditional metadata port; no commenter writes an
  answered content value. Latest device provenance is projected by `readThreads`, never stored in a record;
  edits read admitted records rather than copying projection metadata. Agent replies
  cannot supply Answered. The canonical thread prefers a verified device answer,
  with writer/thread identity order breaking ties or choosing an unanswered thread;
  its latest verified answer matching the current form wins ([question metadata](../../../../extensions/tmt-colab/contracts/colab-v1.md#question-metadata-5052)), and later answers append there. `comment-send.ts` and
  `comment-send-failures.tsx` share annotation/answer preparation and explicit retry
  behavior. Grammar and bounds live in [Answer blocks](../../../../extensions/tmt-colab/contracts/colab-v1.md#answer-blocks).
- Review sections: `questions.ts` and the [Go review check](../../../../go/internal/adapters/colab/pagecheck/review.go)
  admit inert `tmt-review` sections in the same ID namespace as questions.
  `reviews.ts` is pure: the fixed section comments,
  the canonical thread, the person-only closed rule and the derived pending state. `review-layer.tsx`
  associates each section's heading-anchored threads from the renderer's quote answer and owns the
  parent bands; `components/review-card.tsx` presents them. Review cards and the question cards'
  state line share one "needs you" band, `components/needs-you-bar.tsx`. `review-actions.ts` is the only writer:
  explicit Confirm (comment, then the person Resolve through `ThreadStatusCoordinator`), Needs
  change (comment, then the existing Ask), Reopen, and closing a section whose questions a trusted
  Send just answered. `AdmittedView` waits for the admitted fold before the next step. The frame
  only fades a closed section and reports heading quotes on the questions handshake. Grammar,
  state rules and limits live in [Review sections](../../../../extensions/tmt-colab/contracts/colab-v1.md#review-sections).
- Recipient Ask again: `CommentExchange` supplies the original own comment and
  preceding conversation to the shared `ask-again.tsx` action; `AnnotationInput`
  retains only authoritative pre-adoption failures for its current send capture.
  `AskPanel` groups own signed outcomes by recipient without hiding older records.
  Eligibility, reload and pair-lock rules live in the [discussion contract](../../../../extensions/tmt-colab/contracts/colab-v1.md#inline-annotation-conversations-1587).
- Attachments (#1854): `attachment-file.ts` owns bounds, filename shortening and the
  header-only PNG/JPEG/WebP parse; `attachment-service.ts` (`AttachmentService`, held by
  `ThreadStore.attachments`) owns seal, begin/part/commit, status resume, discard, the
  publication records and the admitted read; `attachment-draft.ts` is one composer's chip
  state machine (no remote effect before Send, no automatic retry), including
  cached local raster previews and a message-lifetime fence for late file reads.
  `attachment-drop.tsx` owns one panel-scoped registration and inert file-drop
  routing; `attachment-tray.tsx` and
  `message-attachments.tsx` own composer controls and visible message tiles respectively.
  Sent-image grids in threads, Chat and answers share `attachment-tray.css`: top-aligned
  equal thumbnails, single-line ellipsized name/size labels, and the full filename in its title.
  A single image reserves a 320px 16:10 frame before decoding and shows the whole image
  (`contain`); two or more share a two-column 4:3 grid. A failed read is said once, inside its
  tile, with Retry; an automatic thumbnail read the page changed under is read once more before
  the failure shows, and a click is never replayed (#5955).
  `attachment-raster.ts` rechecks bounded raster bytes before data-URL conversion;
  `attachment-preview.tsx` owns the modal viewer and return focus. Message thumbnails
  retain display URLs only for their live binding/scope/reference; hidden overflow images
  are read only when selected. Chat history stays mounted while page drafts load; only its
  composer remounts to take the kept draft, so a visible image costs one read (#8450).
  `ThreadStore.create/createChat/reply` take the preallocated message ID and committed
  originals and write the proofs with the message in one batch; edit refuses a message that
  has references. A message attachment is fenced by `messageFence` (page head, epoch,
  author; `attachments.ts` `currentBase`), mirrored by native `MessageAttachmentFence`, so a foreign
  write mid-upload never stales it. Checks: `test/attachment-{file,service,draft}.test.ts`,
  `colab-client/test/attachment-fence.test.ts`, the
  attachment cases in `test/thread-records.test.ts`, `e2e/attachments.spec.ts` and the
  real-binary `acceptance/attachments.spec.ts`.
- Page files (#1855): `document-files.ts` (`LiveDocumentFiles`, `PageBinding.files`) proves
  with `AttachmentService.publication(stored, source)` then saves the typed change through
  `Live.edit`; `files-panel.tsx` holds the writer panel and the shared `FilesSurface` (also
  the read-only reader list via `ReaderSession.attachments`); `attachment-opener.ts` is the
  shared scoped serial read owner; Files enter only on a trusted click. Checks: `test/document-files.test.ts`,
  `e2e/files-panel.spec.ts` and the Files case of `acceptance/attachments.spec.ts`.
- `annotation-number.css` owns the shared circle metrics; the renderer-style generator
  projects that checked CSS alongside its paint roles into the opaque frame.
  `AnnotationInput` and its composer stylesheet present both Chat and annotations;
  editor, recipient and Send ownership stays unchanged. Its notices (a refusal, a recipient
  not reached, a recorded message's next step) share one slot, `RichInput`'s `header`, that
  takes no room: empty, it is not drawn; filled, it floats as one line just above the field,
  over the history's end, so neither the history nor the field moves (#5911, #5953).
  The [GUI rule](../../../../design/gui-style.md#conversation-turn)
  owns their appearance.
- `message-echo.ts` is the sent-message echo seam. Thread windows (including a parent's
  composer slot, as in the anchored dialog) and Chat provide `MessageEchoContext`; inside it,
  for replies and Chat, `AnnotationInput` shows an echo and clears its composer in the same
  frame. The echo captures attachment labels and bounded local preview promises before upload;
  `message-attachments.tsx` shares the final tile layout with preview/download disabled.
  These copies live only with the echo; the replacement record still reads through the admitted
  attachment opener and never receives read authority from the echo. Only its drawn `<img>`
  element passes to the record's tile (`TileImage`, keyed by the echo's `local` through
  `rememberEchoMessage`), so the row neither blanks nor reloads (#5911); the record's own read then
  replaces its source, and a failed read drops it. A new read lifetime never takes the old one's
  image.
  A send that fails before it is recorded turns its echo into the failed row, which
  holds the full draft (text, recipient chips, attachments) and is the one place the failure is
  reported (`✗ Not sent.` with its reference). Retry re-sends that exact draft once; Edit moves
  it back into the composer. While a failed row exists the composer is empty, inert (not grey)
  and its hint says to retry or edit first; its kept draft is the row's, so closing keeps it.
  Thread windows and Chat render echoes as `MessageEchoTurn` where the verified record will
  appear, reserving the captured recipients' final status footprint. The echo remains through
  the original send and until its admitted outcomes are in view; an intent without its first state
  never replaces this active pending turn with recovery uncertainty. Once its mark has shown,
  the echo and its hidden record also wait out the mark's hold. The echo is display only:
  it is never counted, exported or treated as verified; send, ledger and verification are
  unchanged. Its wordless pending mark uses the browser-ui `useBusyMark` timing and follows the
  [GUI style](../../../../design/gui-style.md) transient rules.
  Checks: `e2e/message-echo.spec.ts`.
- `components/conversation-window.tsx` owns one header, full-width history and bottom
  composer placement for Chat, anchored threads and new annotations. Window geometry
  remains caller-owned; this component owns scrolling for both surfaces.
  Its shared composer does not shrink; history takes the remaining height, down to
  zero, so the field, status and Send stay inside the window with a long history.
  It opens at the history bottom and follows new record identities while the reader
  is within 24px of the bottom. Above that threshold, arrivals preserve the reading
  position and show a politely announced "New messages" text action at the history's
  bottom edge. Activating it or manually returning to the bottom clears it. An arrival above
  the visible part shows it to a reader at the bottom too, leads there from the top edge
  with an up arrow, and clears once seen; one below shows after it.
  New comments from this device's writer always follow latest, before Remote delivery;
  agent replies have separate identities and do not count as an own Send.
  Cloned publications, edits and size changes are not arrivals. Size changes and
  their queued scroll clamps retain following; a reader scrolling away ends it.
  Reaching the bottom after resizing also clears pending state, including
  when every message fits. The shared owner disconnects size observation on
  unmount and retains composer focus, draft and caret. Hiding a focused jump action
  returns focus to the named history region. In the Comments panel the history has no
  height bound, so its drawer body is the one scroller: the history and composer are
  not scroll containers, the composer is pinned at the bottom of that body, opening a thread reveals
  its end, and arrivals neither scroll nor show the jump action.
  `components/conversation-turn.tsx` owns their
  shared message markup: the avatar, the author and muted time byline, and the text (a bubble in
  Chat, directly on the surface in a thread). Delivery status follows the message body, left-aligned; the byline
  does not contain delivery state. Check again reuses the shared refresh icon action,
  with its accessible name, hover/focus tooltip and 44px mobile touch target;
  Ask again uses a distinct paper-plane Send icon through the same shared action,
  retaining its tooltip and 44px mobile target. Long labels wrap without hiding the actions.
  `components/message-text.tsx` and Lexical
  mention nodes share a cosmetic grey token style. Sent text keeps a name the caller
  supplies (the comment's Ask records) or the observed agent directory lists, including a
  name with a space, as one chip; other `@text` follows the plain token rule. Display
  labels grant no routing authority. `conversationAsks` owns admitted comment/Ask association, reply defaults
  and captured context; `CommentExchange` presents it on both surfaces. A reply,
  including an empty one, removes pending status and delivery actions.
- `thread-panel.tsx` exports `ThreadWindow`/`ThreadWindowProps` for the shared
  conversation body, including the initial selection before a thread exists. The
  anchored layout fits its content and grows away from its selection edge up to
  the available viewport height before its messages scroll;
  its header and parent composer stay stationary during message scrolling.
  It supplies comment and admitted reply identities to the shared scroll owner;
  a delayed reply is an arrival, while editing an existing reply is not.
  A parent composer slot preserves the same input instance through first commit;
  existing writer-owned controls await the discussion binding with busy/error
  display and no notification or storage capability.
  It owns muted author/time labels with device-ID tooltips and the parent
  Resolve/Reopen/Close actions. Their icons, hover/focus tooltips and disabled/busy
  presentation use `BrowserIconAction`; remaining thread/edit submits use `BrowserAction`,
  with primary reserved for the form's default submit and other actions text. The
  host header gives its status title flexible space before fixed right-aligned
  actions, including the muted attachment label on the same row. It retains plain-text
  parent controls, a filtered single-thread Discussion, expanded conversation and explicit
  reattach confirmation. Row action menus choose below/above placement when it
  fits, otherwise clamp inside their scroll container so the stationary window
  header cannot cover Edit/Delete. `annotation-input.tsx` owns parent draft/mention/send
  policy around the shared Lexical plaintext message composer: Enter submits the
  single Send, Shift+Enter adds a line, Escape closes candidates before cancellation. It
  opens at the selection in a cosmetic parent window and continues there after
  Enter; no drawer opens automatically. Known numbered markers reopen that exact
  thread using the current renderer's admitted cosmetic position. The page owner
  keeps drafts and bound mention UUIDs by thread across collapse and explicit Comments
  access. Archived paired pages retain local text as Unsent draft with Copy, removing
  compose, Ask, status, edit and upload actions; their verified content remains readable.
  `draft-store.ts` persists them per device behind that map (encrypted record per
  space/device/page, `DraftSession` coalescing, page restore on mount); `saved-drafts.tsx`
  lists selection drafts and replies to vanished threads under Comments. Restore only fills
  composers; the Ask ledger is untouched. Failed storage shows `Drafts are not saved on this
device.` once per failure and keeps the in-tab draft. For paired-owner Chat and comments,
  the composer starts a best-effort encrypted unconfirmed-send write without delaying publication
  and removes it after a confirmed record. Storage failure or a reload before that write settles
  can still lose the recovery entry. A reload presents any remaining text as possibly sent; it does not
  create a second send. The page notice opens the relevant panel, where the person can return Chat
  text to the composer or copy comment text, and can dismiss the entry. Unconfirmed entries are
  not evicted to make room for ordinary drafts. Link-reader
  writers remain memory-only and do not use this recovery store. Resolve/Reopen is the parent's `onStatusChange` seam over
  `ThreadStatusCoordinator`, not a thread edit: the window receives the thread's
  `ThreadPresentation.status` and awaits one status change (shown only when
  the local device has owner-member provenance, `Admission.ownerDevice`, the
  browser form of native `PageSnapshot.OwnerDevice`; the fold already counts only writers
  admitted that way), collapses the anchored layout only after a resolve that left
  nothing to tell, and lists mentions that could not become recipients as
  `Not notified`. Only the parent's trusted open paths call
  `markThreadStatusSeen`; passive rendering, close and route restoration never do.
  Opening the dock explicitly selects a discussion and acknowledges its winning
  agent status. A resolved thread leaves the renderer's anchor set, hiding its
  marker until Reopen. Comments retains the expanded selected discussion and its
  Not-notified warning even in Open; only explicit navigation changes selection.
  The dock retains the canonical pending count as plain text; its accessible name carries
  unseen New. Resolve all snapshots the current filter, confirms once and hands every thread to
  one `ThreadBinding.setStatuses`: one lock and admission, records chunked by `OWN_RECORDS` and
  an estimated byte budget below `UPDATE_BYTES` (the worker's oversize refusal is not a split
  signal). The store gives each recipient to its first committed status, so a refused update
  returns its recipients to later threads; the existing Discussion state line reports partial
  failures. Marker-opener focus is restored
  through the current renderer request; marker redraw retains focus without taking it from
  another surface.
  It extends the same `components/listbox.tsx` used by Manage and the agent list;
  input options portal into its dialog ancestor (otherwise the body) and use the
  browser popover layer with viewport bounds, so mobile modal sheets retain visible,
  clickable autocomplete across close/reopen. Plain replies and edits reuse the field
  with explicit buttons/newline policy. Recipient identity stays independent of text;
  a plain comment does not require working agent discovery.
  UI capture/default labels grant no routing authority. `ask-panel.tsx` shares the
  accepted-turn observation deadline and Clock + `No reply yet from <agent>` copy between annotation
  threads and Chat; it retains read-only recheck without changing ledger state.
- `chat-panel.tsx` memoizes history by admitted threads, asks, echo state, attachment disclosure scope, local calendar day and presentation inputs,
  so dock placement renders do not rebuild unchanged turns; composer state remains independent.
  It reads designated device threads from the same admitted projection,
  shows their page-visible history as one list by time (`chatRows`) and inline outcomes, and continues only its device's thread with the shared input. Chat threads are excluded from Comments. No new store
  or record fields are introduced; two-hour reply timeout is display-only.
- `public/renderer.html` installs bounded selection capture and cosmetic quote
  resolution, highlights and creation-order numbered markers before author HTML; `renderer.ts` binds narrow requests/results to
  the current render and request. CSS Highlights and pointer-inert overlays grant
  no source truth or application capability. Known-thread marker messages open
  only parent views. Highlight messages contain only IDs, quote selectors, paint-only ordinals and
  unsent paint states, never
  comment bodies or display labels; marker tooltips use quoted text and comment
  first-line labels stay in parent chrome. Selection rectangles, final-text anchor rectangles and navigation offsets are bounded cosmetic
  claims; normal anchor navigation scrolls the window. Highlight hover geometry uses the latest
  trusted pointer position once per animation frame; gesture movement stays synchronous.
  Clearing a target cancels pending hover work. Ports/observers clear on teardown.

  The annotation owner retains a pre-record failure for replies as well as first comments: its
  failed row, draft and files remain in the same composer, and the page alert's Open restores it.
  Editing that failed row, deliberately clearing its text and closing releases it; the automatic
  empty field after Send does not discard a failure. This recovery never puts a threaded reply
  into the first-comment paint projection.

  Annotation numbers are derived from each admitted revision-1 author clock, with
  writer/thread UUID ties, over all non-deleted threads before presentation filters.
  Deletion renumbers; resolved threads retain list numbers without page markers.
  The list, header and hover hint share that map. The renderer accepts only exact
  anchor keys (`id`, `selector`, `ordinal`), unique IDs/ordinals and positive safe
  ordinals bounded by the parent's admitted thread count; the unsaved quote is
  separate. A bounded `unsent` selector/state projection paints first comments that have no record
  with a waiting or danger underline. It never contributes ordinals, marker targets, selected
  passages or frame feedback. The parent chooses at most 64, failed first then oldest creation
  order, while every failed send remains in its page notice. Recording, Retry, discard and page
  reset follow the retained annotation owner. These values paint only and grant no routing or
  trust authority.

Verification: `test/reviews.test.ts` checks the section comments, the person-only closed rule and
the derived states; `e2e/reviews.spec.ts` checks the bands, forged page claims and the answer-closes-section flow;
`test/questions.test.ts` checks answer bounds and verified Lamport selection;
`e2e/questions.spec.ts` checks kinds, normal anchors, changes, recipient isolation,
concurrent readers, retained delivery failures and shared slot/theme captures.
`test/thread-records.test.ts` and the [Go schema tests](../../../../go/internal/colabschema/own_vectors_test.go)
consume `contracts/vectors/discussion-v1.json`. `test/thread-status.test.ts` and the
[Go discussion tests](../../../../go/internal/adapters/colab/page/discussion_test.go) check causal
status resolution. The [page tests](../../../../go/internal/adapters/colab/page/page_test.go)
cover publication replay and stale-base refusal. The [CLI tests](../../../../go/internal/colabcmd/threads_test.go)
check that resolve and reopen each publish once. `test/own-fold.test.ts` checks
atomic preparation and immutable rejection; `test/live-ask.test.ts` checks real
comment IDs in signed Ask framing. `e2e/renderer.spec.ts` tests bounded DOM quote
capture/resolution and containment. `acceptance/discussion.spec.ts` uses two real
paired browsers, foreign-stream replies, reload/restart, exact explicit Ask effect
counts and desktop/mobile theme screenshots. Use the existing acceptance harness
and [commands](development.md); no separate server or state store is introduced.

## Advisory agent edit locks

The [Go record schema](../../../../go/internal/colabschema/own.go) and `edit-locks.ts`
share the [`edit-lock-v1.json` vectors](../../../../extensions/tmt-colab/contracts/vectors/edit-lock-v1.json).
Owner-member own streams hold one versioned `messages["<identity>:edit-lock"]` cell per
identity. Only a strictly higher revision in the same scope/writer/holder can replace
a cell; other typed discussion records remain immutable. Effective state chooses
`(revision, writer)` across writers. Normal own compaction collects replaced values.
The [page lock projection](../../../../go/internal/adapters/colab/page/locks.go) selects
the current locks and prepares replacements. The [CLI](../../../../go/internal/colabcmd/locks.go)
checks revisions, reads [Core presence](../../../../go/internal/adapters/colab/serve/agents.go)
and releases locks after a patch. A failed release leaves the source edit committed.
The [CLI lock tests](../../../../go/internal/colabcmd/locks_test.go) cover agent patches.
The wire and lifecycle rules are owned by the contract's
[edit-lock section](../../../../extensions/tmt-colab/contracts/colab-v1.md#agent-edit-locks-5293).

On a page of blocks a lock names block IDs. [`block_locks.go`](../../../../go/internal/colabcmd/block_locks.go)
takes the lock and refuses an agent's change without one. `block-lock-visits.ts` turns the locks into visits (what
an agent's mark says and when it ends), `block-lock-frames.ts` joins block IDs into regions, and
`block-lock-layer.tsx` draws them. `e2e/block-lock-region.spec.ts` checks one region with one name frame by
frame, `e2e/block-locks.spec.ts` layout shift, contrast and the order of states; see the contract's
[frames section](../../../../extensions/tmt-colab/contracts/colab-v1.md#frames-on-a-page-of-blocks-8722).

`edit-lock-layer.tsx` owns read-only parent identity chips and public-presence
filtering. The renderer's closed lock port carries only IDs and source selectors;
its inert source mapping reuses canonical text and quote resolution, then CSS
Custom Highlights paints the range. Missing/ambiguous mapping falls back to the
page chip. Reader projections derive the same owner-member-filtered set;
`ReaderApp` reuses the parent layer and its stylesheet. No lock node enters authored DOM. `e2e/edit-locks.spec.ts` measures all
authored blocks, document sizes, chrome and scroll before/after acquisition/release,
and covers internal scrolling, entity/markup mapping, attribute impostors, presence
and mobile dark presentation. Its explicit fixture-frame selector and authored
block count prevent hidden-bootstrap frame false positives.

The CLI patch adapter enforces foreign agent overlap before publication and carries
that checked own revision into the existing content preparation fence. Its bounded
stale-base retry rereads locks and source together; explicit expected revisions
still disable retries. The shared overlap helper and presence projection serve
both refusal and own-lock cleanup. No browser or server-wide write guard is added.
Native CLI cases cover people, unrelated/no-op patches, holder release, lifecycle
observations and a real lock acquired between snapshot and preparation.

Chat and Discussion use the same non-modal floating window above the dock. Chat retains its existing message, composer, mode and draft owners; page-level comments are sent from Chat.
