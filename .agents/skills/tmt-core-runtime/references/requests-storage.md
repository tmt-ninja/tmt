# Storage, requests and configuration

Per-module rules for `go/internal/adapters/storage`, `go/internal/core`, the delivery notices and
configuration. The owner map is in
[ARCHITECTURE.md](../../../../ARCHITECTURE.md#domain-and-state-ownership); public shapes are in
[request-response-v1](../../../../contracts/request-response-v1.md).

## Ownership overview

`go/internal/adapters/storage` owns one private SQLite connection per invocation, the
schema migrations, WAL/foreign-key/FTS5 setup, busy and transaction boundaries and
cleanup, and exposes narrow ports to core services. Migrations keep recorded names
and retention, refuse customized table definitions instead of rebuilding them, and
board-relevant core tables advance the durable change cursor through triggers that a
test requires new tables and columns to extend. A brand-new store is created in one
transaction from `baseline/core.sql`, the full chain's schema and seed rows, with the
ledger recorded; any store with objects or history migrates version by version. A new
migration regenerates the baseline (`go test ./internal/adapters/storage -run
TestStoreBaselineMatchesMigrations -update-baseline`); that test refuses a stale baseline
and compares a baseline-created store with a migrated one. Typed not-writable storage failures
are classified once and projected through the shared CLI storage failure mapping.

The request service owns preparation, delivery-state transitions,
exact final submission, waiter release, attention revisions and retention
housekeeping. [Delivery/history](../../../../contracts/extension-api.md#digest-policy-and-checklist),
[message state](../../../../contracts/request-response-v1.md#message-state) and
[content-free aggregates](../../../../contracts/request-response-v1.md#content-free-exchange-flow)
have one Core owner each; the sections below
map their modules and Stop queue; ordinary writers only notify its finite worker after commit. A [passthrough](../../../../contracts/request-response-v1.md#passthrough) is
a person's typed text, not a request; it settles that agent's oldest open request
and earns its turn's final. CLI and API share admission. Capture admits the full runtime registry before Digest;
[batches](../../../../contracts/extension-api.md#ordered-captured-conversation) order inputs and finals. Distinct finals survive missed prompts; verified capture failures are event-fenced and grant no runtime or input-correlation authority.
Adapters admit idle handoff; extensions schedule. Clocks sample at transaction entry;
no transaction spans transport, and uncertainty never authorizes replay. Finals are
immutable and terminal text never proves completion. Reads never acknowledge; originator and recipient
acknowledgment are independent. `RequestRoute` separates unbound pane delivery from
the durable identity inbox, which settles `queued`. Unbound identity delivery uses
the foreground observer and recipient pull. The [request contract](../../../../contracts/request-response-v1.md)
owns behavior and limits.

Digest owns [history, pricing and valuation](../../../../extensions/tmt-digest/contracts/digest-v1.md) and one [price file](../../../../extensions/tmt-digest/contracts/digest-v1.md#pricing-file); tick collects; status reads.
A `user`-marked identity is never held, nor anyone while the [global switch](../../../../extensions/tmt-digest/contracts/digest-v1.md#global-switch) is off; an `auto` member is held like an interval one until [auto delivery](../../../../extensions/tmt-digest/contracts/digest-tick-v1.md#auto-delivery).
The [usage report](../../../../extensions/tmt-digest/contracts/usage-v1.md) joins Core's rollup, limits and `x flow --bucket` per run; it stores nothing.

## SQLite adapter

`storage::orchestration` pins one read snapshot for plans, current identities and
personal focus and typed configured Digest receiving. Core orchestration
owns policy; its calendar port receives adapter calendar conversions. Calendar data
loads before request transactions and its zone selection is rechecked inside them.
Real hold, checklist admission and settlement journal appends share their request
transaction; checklist settlement uses frozen claim evidence. Reads, preview and
configuration publication append nothing. Actual restricted Incoming holds create class markers; the shared clock keeps
only admission spacing/pass progress. Claims freeze eligible membership and counts
in the existing summary-tagged checklist; settlement is terminal without captured
input, prompt confirmation or reoffer. No range history or member copy exists. [Orchestration v1](../../../../contracts/orchestration-v1.md)
owns shapes, recurrence rules, state defaults and slice boundaries. Stateless job calendars live in
`go/internal/jobcalendar`, shared only by adapters and Ops; the Core domain does not import it.
The leaf owns no store, identity, policy, dispatch or clock lifecycle.

Core alone decides [who may change or send a job](../../../../contracts/orchestration-v1.md#who-may-change-a-job),
inside the write or run transaction. `go/internal/squadrole` is the one definition
of a squad lead, shared with Ops.

- Raw connections stay private; core sees narrow ports. Frozen fixtures keep their provenance in
  `typescript/test/fixtures/storage-history`.
- Storage unit fixtures that do not test opening start from `storage::template_fixture`: an
  admitted copy of a migrated, closed main file, then the real open. A failed admission panics; it
  never falls back to the chain. Cases about migration, cold open or WAL setup, missing storage,
  and seeded or older databases keep their original direct setup and real opens. Templates are
  scoped to one test run under the private temporary directory (`NEXTEST_RUN_ID`, else a process
  scope that its last lease removes). A nextest run leaves its `run-<id>/` directory (about 1 MB).
  Collection is opportunistic: every lease holds a shared lock on the scope's `live.lock`, and a
  later run collects this user's `run-*` directories older than `STALE_RUN_SCOPE_AGE` (6 h) only
  while it holds the exclusive lock. It first renames the scope to a `retired-*` path in the same
  root, then removes it, so a new user always creates a new scope and lock. Old `retired-*`
  leftovers are collected too, with or without a lock file. Only a `run-*` scope without a lock file
  (from before the lock, or a crash before its lock was created) is never collected; remove it by
  hand outside active runs.
- WAL setup retries only classified Busy inside one five-second budget, verifies the returned
  journal mode is `wal` before migrating and preserves the original Busy error on exhaustion.
- OS-denied writes and SQLite read-only/WAL failures classify as a typed not-writable error (a
  bare CANTOPEN needs independent permission evidence). An existing data directory without owner
  write permission is reported, not repaired. Only the typed cause changes a core command's code to
  `STORAGE_NOT_WRITABLE` through the shared CLI storage failure mapping; hooks, context
  snapshots and internal workers keep their own absence policies.
- A rebuild migration copies the stored definition with only the intended change, replays stored
  indexes and triggers, refuses a table that differs from what earlier migrations make in a fresh
  database, runs with foreign keys off inside one immediate transaction that rolls back whole, and
  restores foreign keys on every exit. Migrations keep recorded names and historical retention.
- **Change cursor:** board-relevant core-owned tables have three AFTER triggers
  `<table>_advances_change_cursor_on_{insert,update,delete}` that advance `change_cursor` inside
  the writing transaction. An update counts only when a compared column differs
  (`bindings.last_verified_at` is not compared). A migration that adds a table or column, or
  rebuilds a table, must recreate its triggers: `change_cursor_tests` fails until every table is
  covered or deliberately excluded and every column compared. The append-only
  `orchestration_decisions` journal is excluded: reads page by event ID on demand,
  so appends and retention pruning do not wake boards. Orchestration configuration
  tables remain covered.
- Host columns on `bindings`, `request_attempts`, `request_responses` and `host_servers` accept any
  host name (1 to 32 of `[a-z0-9-]`, starting with a letter); NULL is tmux; inbox and remote routes
  carry no host. `host_servers` holds TMT's UUIDv4 per server incarnation of a host without its own
  server-level store.
- `request_attempts.route_kind` is `pane`, `inbox` or `remote`, and CHECKs tie each kind to its own
  columns. A remote route stores the Remote reference, an optional target UUID, the target name and
  the sender name; it has no local recipient or pane, so recipient-keyed readers never list it and
  `find_active_request` never matches it. `request_responses` has no remote route.
- Metadata is one value per key per identity UUID, at most 64 entries, revalidated against the
  active UUID inside the write transaction; retirement hides it and a same-name successor inherits
  nothing. Status is one atomic record per active UUID.
- Hook subscriptions queue retirement notifications in the retiring transaction; a delivered
  subscription cannot be resurrected; no transaction spans remote work.

## Canonical jobs and explicit clock

`storage::orchestration::jobs` owns job definitions, stable legacy selectors and
run receipts. Its writer revalidates current configuration, ownership, revision
and proposed squad-ID allocation before canonical dispatch acceptance. Hook
registration uses the proposed selector before apply; a stale preview allocates
nothing. Request acceptance, held-slot settlement and wake spacing share the
existing request transaction; no transaction spans an external wake. Scheduled
runs validate the stored calendar and five-minute observation bound, except for the
exact held slot. The clock records a failed start apart from the runs, because a run
row would claim the slot; only an accepted run ends it.

A check job runs a script, asks an evaluator or both. Adapter `check` runs it and knows
nothing about jobs. Storage claims a slot, reserves the daily limits, and settles the
result and its message in one transaction; no transaction spans the run. The CLI joins the
two for the clock and for a manual run. The claim decides in its own transaction whether a
definition may run: with an approval that matches it, or while the user has approval off. [Check jobs](../../../../contracts/orchestration-v1.md#check-jobs)
owns the rules.

Adapter `tick` owns the finite, foreground and background clock lifetimes and their one
kernel lease. All component children are joined before release, and one increasing
minute gate covers jobs, checks, Digest and capture. `tick.MayStart` is the cheap test
that every automatic start passes first; the CLI's `ensureClock` is the only automatic
starter, and `service.go` owns the record beside the lock. A new kind of scheduled work
belongs in `ReadServiceNeed`, or the clock never starts for it. `timer.go` only finds and
removes the unit of earlier releases. Ops keeps idle alerts in its independent worker
until it sets the `idle-scan` duty. The
[orchestration contract](../../../../contracts/orchestration-v1.md#unified-clock)
owns commands, limits, status and recovery behavior.

## Request service

`storage::requests` owns SQL and cleanup; `request::attention` owns attention.
`request::delivery` derives message state and decides send-now. Talk and Digest
use `output.RequestFrame` for each item; the Digest adapter renders the
sealed checklist, each request with `request_with_reply` and one
`SHARED_CLOSING_GUIDANCE` after the last item. Claims seal whole-item prefixes
within 32 KiB, counting that line; live paste may carry one oversized first item,
while provider hooks leave it held. A queued dispatch wake inlines a replyable
request of at most `INLINE_REQUEST_BYTES` (2 KiB) through `digest::short_request_text`
and keeps the `x show` pointer otherwise.

- Preparation, delivery transitions, exact final submission, waiter release, attention revisions
  and retention housekeeping belong to `RequestService`. Prompt/final content, attempt metadata,
  retention and acknowledgment have independent lifecycles.
- Cadence is reserved with a durable attempt before sending and refunded only after definite
  failure. Final bodies are immutable: identical retries are idempotent, conflicting finals fail.
  Retention is frozen per attempt; lazy housekeeping respects active waiters, keeps the acceptance
  deadline and never resurrects an expired submission.
- `ackall` acknowledges one snapshot, so a later final is unread again; acknowledgment means
  handled, not successful.
- `first_final_refusal` is the one rule for whether a request still accepts a first final;
  `open_requests` applies it, so "waiting on you" is an open-request question, not an attention
  one. `answer_target` selects one open request by recipient and originator, never guessing, and
  derives the route proof in process.
- The passthrough preparation path owns the sender rule, the recipient check (`can`, from
  `Storage::passthrough_facts`; only a bound, not-ended agent that is not waiting on approval)
  and the refusal codes and texts that `talk --passthrough` and `dispatch.create` share;
  `delivery::deliver_request` types the text and settles it as a request delivery.
- A request's delivery mode (`request` or `passthrough`, in `request_delivery_policies`) decides
  what the recipient is handed. A passthrough is a person's typed text: Core refuses it unless the
  originator carries the `user` mark, queues it without publishing recipient attention, keeps it
  out of `open_requests` and `answer_refusal`, and reports its final as `not_required`. The
  mode joins the row's change-cursor comparison. `settle_request_delivery(Sent)` of a passthrough
  runs `answer_oldest_open` in the same transaction: the retained original text becomes the first
  final (`store_final`, shared with `submit_response`, no originator hint) of the oldest open
  request from that agent to the sender; any other settlement stores nothing. The claim
  (`claim_wake_until`), before anything is typed, creates the `request_passthrough` row (one per
  passthrough, cascading with the request) as `pending`, its `delivered_at_ms` the claim time, so a
  prompt hook that commits before the delivery settles still binds it (#6921). Settling
  `Unavailable` withdraws a row still `pending`; `Uncertain` keeps it, so an uncertain paste, which had
  no capture before #6921, binds only a turn whose prompt is exactly its text inside `BIND_WINDOW_MS`.
  A claim whose process dies before any settlement ages out the same way. `Sent` leaves a
  prompt-bound row as it is and binds one still `pending` at
  once with `folded = 1` (schema 69) when `RequestRecords::running_turn` shows a verified `Working` turn
  of a driver whose descriptor declares `folds_queued_text` (Claude only, until another is measured)
  whose `since_ms` is not after the send's start (`RunningTurn::holds_text_typed_at`), since no prompt will
  announce text a running turn takes in. The hook's
  runtime-observation transaction binds a pending row at an admitted turn start (`TurnBoundary::Started`: the
  prompt matches the typed text, first in first out; when none does, once more without the marks that
  Claude Code puts around pasted text in the prompt that it reports, `withoutPasteMarks`; and at last,
  on a driver with `JoinsTypedTexts`, as a row of texts that TMT typed, `readTypedPrompt`, where every part
  must be proven by stored evidence of this recipient and never by its look) and settles it at the admitted turn end
  (`Ended`: the captured final, else `no_answer`; an answer raises the sender's attention revision through
  `request::raise_attention`, the helper `store_final` shares, #4915). The final is appended to `recent_responses`
  first in that transaction and the capture records that row's key (`answer_response`, schema 72), so one final
  has one id (`responseId` = `rsp_<key>`, opaque) in both reads: `responses.recent` derives `requestId` by a join
  on the column, the oldest capture when a turn settled several, and the key is never reused (#4993);
  `PassthroughCapture::state_at` reads a row past its
  bind window (unbound) or `BOUND_WINDOW_MS` (bound) as `no_answer`, so no sweeper exists. The same
  transaction writes what a read would show: `release_unseen_ends` settles a bound row whose session was
  replaced, whose window passed, or that a later `Started` of its session overtook (before binding, so a
  start never overtakes the capture it binds).
- Incoming request Digest admission excludes a person on either side using the reserved active `user=true`
  mark, not pane absence. A request visible in a person's inbox reads `delivered` /
  `waiting_for_person` until a final makes it `answered`; stale holds and activity grant
  nothing. Legacy person references remain in history but checklist reads, claims and
  reoffers expose no items for delivery.
- `core.ProjectDelivery` in `go/internal/core/delivery.go` derives message state from
  `DeliveryFacts` at read time. Within each history, exchange, incoming or inbox
  snapshot, `go/internal/adapters/storage/request_delivery.go` reads the attempt's
  route and status, the wake state (an identified recipient's request stays `queued`; its paste is the
  wake), the `focus_items`/`focus_checklists` hold, `focus_policies.max_hold_ms` plus the oldest held
  arrival (the latest send time; read only for a message still held, by two index lookups that never
  scan the delivered backlog), the driver activity of the exact bound session and process (a
  stored event, no host call), and what came back (a submitted final or the
  passthrough capture evaluated at read time, so a capture past its window already reads
  `no_answer`). A returned answer outranks every other fact: `answered` is terminal, and an ended capture
  without an answer is `unconfirmed`, never `working` (#4910). `working` of an inbox request ends with
  the turn that began after its hand-over: `request_turns` (schema 70, `requests::turns`) records that turn's
  start when the hook transaction admits a main-session `Started` (for each handed-over request with no
  final, passthrough or row yet, prepared within `BOUND_WINDOW_MS`) and its end at `Ended`;
  a closed or idle-without-end turn reads `unconfirmed`/`turn_ended_without_reply`, and a request with no
  row keeps the activity-only reading bounded to six hours (#4911). The Digest tick writes `maxHoldMs` with every `digest.policy.set` and
  rewrites a policy whose recorded value differs; older policies read null until then.
  The recipient's facts (binding, refusal, Digest limit, activity, oldest held arrival) are read once
  per recipient per transaction (`delivery::Recipients`) and reread whenever `change_cursor` advances,
  so a page of rows to one recipient costs one recipient read.
- The two-party conversation read (`history::conversation_sql`) is two seeks on the partial index
  `request_history_pair` (schema 88), one per direction, merged in order without a sort.
- A delivered checklist keeps `confirmed_at_ms` null until later evidence arrives (pre-068 rows are
  confirmed by the migration). One typed at an idle opportunity is confirmed by the hook's
  runtime-observation transaction when an admitted turn start's prompt names one of its request
  ids or binds a capture of one (`confirmDigestPromptInputs`). One woken by a line is confirmed only by
  `ConfirmDigestPromptHandoff`, which also binds a managed Codex reply capture in that write.
  `DigestHandoffMissed` derives a missed hand-over from the latest idle checklist (unconfirmed, or
  emptied by a later offer), so no column records it. `ReleaseMissedDigest` serves a Codex turn end and
  never releases a request whose typed text already has a capture. One handed to a Stop hook marks a continuation open
  (`digest_continuation_open`), cleared by the continuation's own Stop, any later prompt or the end of its provider run
  (`end_digest_continuation`, called from `bindings::session::set_state` and binding removal); `digest::idle_entry` refuses an idle opportunity meanwhile. `DigestFirstTurnBinding` is start evidence for a resumed Codex, never idle evidence: only flush uses it, together with the member's screen. `digest_claimable_items` and
  `claim_digest_checklist` add the unconfirmed items only at a turn-boundary opportunity, skipping
  an incoming request that no longer admits a first final (`worth_offering`), and the claim returns
  them to the held pool before sealing, so an idle claim never types them twice; it also confirms
  (`retire_unconfirmed_digest`) the checklists left with nothing to offer. A turn-boundary claim still
  `claimed` after `STALE_HOOK_CLAIM_MS` is a Stop hook the provider stopped: the next claim settles it
  `uncertain` and confirmed (`reap_digest_claim`) and releases its worth-offering items (#4871);
  `digest_claimable_items` counts them so the hook's fit sees them. The
  [stalled idle rule](../../../../extensions/tmt-digest/contracts/digest-tick-v1.md#stalled-idle-claims)
  supersedes #4871 for full idle claims only. Flush can settle uncertainty
  without releasing sealed items. Stop recovery stays separate.
- Originator withdrawal and final submission share the IMMEDIATE transaction. Withdrawal
  metadata stays on the attempt, separate from delivery and the final-submission marker;
  same-reason retries retain the first timestamp. It releases waiters without a recipient
  notification, attention revision, acknowledgment or retention renewal. The open SQL query
  excludes withdrawn rows before its limit, and the shared first-final rule rejects replies.
  Results and history project this terminal state without inventing a final or approval.
- A UUID-prefix result lookup (at least eight hex characters, optional `req_`) resolves and reads
  under one transaction; `retained_request_ids` returns at most five ordered ambiguity candidates.
- `enqueue` prepares the attempt, stores the prompt and publishes recipient attention in one
  transaction; the recipient revision is allocated atomically with `queued`, so a merely prepared
  attempt cannot wake a listener. An inactive recipient commits a failed, non-waiting attempt with no
  attention. Full delivery settles recipient attention, not the originator's response attention.
  A preamble reservation refunds only for proven non-delivery.
- Listeners use an indexed watermark and one bounded snapshot; `exchange_command` owns the
  monotonic deadline and trailing debounce; polls do no tmux inventory, cleanup or held
  transaction, and there is no daemon or event bus.
- Delivery availability distinguishes an active unbound identity from an offline recorded
  endpoint. `talk_command::preparation` captures one waiter decision; unbound destinations
  use the existing foreground observer by default, without a host wake. Notification/waiter
  ownership precedes pull-visible queue publication, so an immediate recipient final cannot
  race notification registration. A timeout releases that waiter and leaves the queue intact;
  recorded offline endpoints retain their separate bounded background-observer policy.
- `reply_receipt` is the one receipt codec: bounded and validated before storage effects, with
  malformed receipt, stale revision, unknown identity and uncertain transport as distinct failures.
  Talk renders `<tmt-reply from="…">` with the resolved originator's display name or `unknown`:
  XML-escaped presentation, not authentication.

## Exchange flow

`request::flow` defines content-free UTC bucket values and bounds; `RequestService`
records accepted preparation/final, explicit successful retrieval and effective
acknowledgment events in their existing transactions. `storage::requests::flow`
owns aggregate SQL and bounded pruning inside request housekeeping. Observers and
notices use ordinary response reads, never the explicit retrieval operation.
`tmt x flow` reads all local pairs in an observation transaction, without caller
selection, body loading or housekeeping. The [request contract](../../../../contracts/request-response-v1.md#content-free-exchange-flow)
owns event cardinality, direction, window rounding, `--bucket` summing
(`flow::rebucket`, applied after the read) and independent 30-day retention.

## Room and dispatch composition

- The room repository port is the shared CLI/HTTP roster boundary.
  `ActiveRoomReader` supports active selection, including inside a caller-owned
  storage read transaction. Canonical UUIDs are authoritative; exact labels must
  resolve uniquely. Historical UUID lookup retains retired rooms but never
  authorizes new work. Membership mutations and revision-checked retirement use
  the same `storage::room` IMMEDIATE writer, never unlocked read-modify-write.
  The room API adapter owns the CLI/HTTP wire projection; `ls --room` filters
  existing presence rather than acquiring another presence owner.
- `RequestRecords` rechecks effective recipient membership inside request
  preparation, for pane and inbox routes, before cadence or attention writes.
  CLI preflight alone is no atomic fence. Direct `talk --room` names one recipient,
  not a fan-out. Presence, self-reported status and roster membership remain
  distinct; room commands require no extension installation or tmux probe when an
  identity is explicitly selected.
- Core `dispatch` composes values and normalized audience; its adapter owns strict
  JSON and intent digests. `storage::dispatch` borrows `TransactionRequests` so
  `RequestService::enqueue` retains all request SQL/state and one transaction
  commits the operation with every accepted/failed recipient attempt. There is
  no nested transaction or second request store. Full-roster dispatch checks
  revision and exact effective UUID audience after immutable replay lookup;
  direct mode checks only the targeted member. The tagged mode and room UUID are
  immutable intent, never permission to expand a retry's audience.
- Known CLI sender provenance uses the existing identity resolver and participates
  in intent hashing and request attention; HTTP refuses caller-selected senders.
  Unknown-sender digests and historical ledger names stay unchanged. `RequestKind`
  and the request service own announcements' no-response and settlement policy.
  Core `operation` supplies operation UUIDs for dispatch retries and board mutations.
- Each canonical attempt retains its original optional room UUID through details,
  incoming results and attention. Room-scoped listeners filter the watermark and
  both incoming queries using participant/room indexes before pagination. Later
  roster changes cannot hide delivered work; room retirement never cascades into
  request retention, receipts or spatial/resource content. Transports do not infer
  historical membership. Public composition shapes belong to the
  [extension API](../../../../contracts/extension-api.md#dispatch-readiness-and-input-safety).

## Request history

- `request::history` owns owner-visible keyset history over canonical attempts,
  not chat storage; its service composes existing retention and attention final
  states. Storage reuses attempt/response decoders. Lists acquire bounded UTF-8
  preview bytes, preserving embedded NUL without loading complete message bodies.
  HTTP inspection retains the bearer/Origin admission of its existing transport;
  operation lookup and dispatch replay share one immutable ledger decoder, and a
  lookup cannot resubmit. Browser transports own scope checks, not request caches
  or another completion policy.
- `RequestAttempt.origin` (person, automation, or unknown for a row from before schema 57)
  is set once by the producer: CLI talk/send, `room send` and MCP record a person, only
  `dispatch.create` carries an extension's declared automation. It joins the dispatch intent
  digest only when automation, no operation updates it afterwards, and the history projection
  never derives it from names or text.
- Schema 47 indexes the originator results view by submission-time keyset. Results use an
  observation snapshot without housekeeping; storage reuses the canonical attempt/response
  row decoders rather than introducing another request store. An optional recipient narrows
  the same index walk with a per-entry test (no recipient column in the index), so a page
  may visit every retained final of the originator; add a recipient-leading index before
  that cost matters.
- Schema 64 indexes answered passthrough turns by settle time. The originator answers view cuts
  finals (schema-47 index) and turns (that index, with a per-entry originator test) to the page
  and merges the two short lists under one `(answeredAtMs, requestId)` keyset; a request is a
  final or a turn, never both, so the keyset names one entry.
- The request text policy owns display-control classification shared by label validation
  and preview/notice normalization. Stored request and response bodies remain exact.
- The request history adapter admits and encodes the local-owner API without reply proofs
  or pane paths. The [extension API contract](../../../../contracts/extension-api.md) owns
  fields and caps; transport admission remains with the existing HTTP or process owner.

## Reply notices

- A request opts in only through its notification policy; historical, anonymous and API-dispatched
  requests have none. First-final acceptance reserves a callback only without a live blocking
  waiter, with process evidence observed outside the transaction and matched against stored waiter
  ownership inside it.
- `storage::requests::reply_batch` persists fixed windows and members independent of final bodies
  and X attention. Queued members store no body: only immediate and send-time rendering read it
  through `notice_context`, which never acknowledges or changes retention. `delivery::notices`
  sanitizes display fields, quotes the body as data under the channel and paste limits and
  re-derives queued legacy members from request keys.
- A quiet final (`tmt reply --quiet`, `quiet_responses`, migration 101) is marked in the
  accepting transaction. `request::digest::hold_originator_notice` always holds its notice, with
  or without a Digest. It opens no delivery by itself (`digestOpens` in
  `storage/digest_eligibility.go`) unless it answers a low message whose wait has passed. The
  originator's next checklist or prompt hook (`digest.QuietContext`) hands it over (#6985, #8720).
  `digestStillWaiting` ends that at read time after `core.QuietReplyWaitMs`; the row stays for
  `tmt result` and the inbox.
- `digestWaits` in the same file is the one rule for what a member still waits for. Held counts,
  ages, pacing, message state and the unclaimed list derive from it at read time; do not store it.
- `request::notification::batch` owns the quiet/deadline policy; `reply_notice` composes
  enrollment evidence, enqueue, binding-fenced delivery and one-shot settlement;
  `reply_notice_command` schedules finite detached workers that claim by process-incarnation CAS
  before waiting, seal batch membership and record per-frame attempt evidence before transport.
- `storage/direct_notice.go` owns the alternative to typing: for a seat whose hooks reported
  activity in this run it turns a claimed hint, a sealed batch or a `--no-reply` message into a
  `focus_items` row that is due now, and spends the claim in the same transaction. Callers flush
  the idle wake line after the commit and never type a held notice.
- A unique SQLite sending claim serializes worker transport per binding. Only exact process-death
  evidence releases a stranded claim: attempted frames retire uncertain, untouched members stay
  queued. Workers hold no transaction while sleeping or probing; a failed send never replays.
  Clean workers remove their own logs; failed ones keep them.
- The competing-waiter grace derives from the registry maximum of `Driver::maximum_send_duration`,
  is an observer allowance only (expiry keeps notices queued) and uses a typed duration as pure
  data; clock reads stay forbidden in core by the architecture guard.
- An approval-blocked registered frame settles definitely unsent without stopping later frames;
  joined host notices keep the host's single approval result with no input fallback.
  `HostDriver::input_activity` reports elapsed real key evidence or Unknown; no screen or prompt
  buffer is read as typing.
- `startNoticeWorker` starts either worker in its own session and waits 3 s for its acknowledgment.
  A late worker is left running, because the batch and timeout claims admit one sender; it goes on
  after the readiness pipe closes and ends itself at `noticeWorkerStartLimit` if its start hangs.
  A worker that exits or answers wrongly is killed and reaped. `notice_process.go` also owns the
  worker's removal of its own stderr log (only while the path still names the same device and
  inode); there is no sweeper.
  The request observer composes durable reads, the timeout claim and delivery outside locks and
  never re-sends.

## Configuration and theme

`go/internal/home` is the sole path owner and managed-release-only default cutover owner, refusing a new database beside a former store;
`config::document` preserves unknown JSON fields and validates known settings
through Core settings validation; `init` creates the local file exclusively and never
opens SQLite or tmux. Only `go/internal/clistyle` names colors and interprets the presentation-only `theme`.

Test builds activate adapters' default-off `test-isolation` feature through
consumer dev-dependencies. Ambient discovery requires `TMT_TEST_ROOT` and private
HOME/XDG/provider/temp paths plus cwd beneath that admitted directory, including
existing symlink targets; local configuration discovery stops at its boundary.
Missing admission fails plainly, and an indirect unadmitted discovery panics in
adapter unit tests rather than becoming a swallowed error. Use injected paths in
unit fixtures. A plain package-scoped release build leaves the feature off.
`ConfigPaths::resolve` with explicit inputs is not an isolation guard for arbitrary
paths; callers own those inputs. Other ambient filesystem APIs remain outside
this first discovery slice. CLI fixtures suppress automatic browser opens.

- `ConfigPaths::discover` owns `TMT_HOME` (an exact explicit directory), the default
  `$XDG_CONFIG_HOME/tmt` or `~/.config/tmt`, and local `tmt.json`. The one-release
  default-directory cutover checks the new directory and, when present, its database.
  An absent database permits one no-follow check of the former sibling database; an
  existing former entry refuses with both paths: move the current directory aside
  first, then move the former directory as a whole.
  An existing current database never probes the former store; explicit homes bypass
  these checks. Only the active managed
  release, verified by the existing native-install receipt owner, may exclusively
  rename the former default into it; other executables refuse with both paths
  and `TMT_HOME` before creating anything. An exclusive rename finding an occupied destination and a remaining
  former store refuses rather than silently splitting state. A completed concurrent
  move succeeds only with the source absent and the current directory present.
  An owned successful move normally reports both paths once on stderr; the managed
  skill-refresh protocol supplies a silent report callback to preserve its frozen
  JSON/empty-stderr contract. Resolution, admission and cutover have one owner;
  ordinary discovery and concurrent completion stay quiet. The DB, WAL and SHM
  remain together, including open file descriptors. Explicit homes and former
  local files are never renamed or read as aliases.
- **Database basename (#2292).** `ConfigPaths::database` is the one owner of the name: `tmt.db`
  when it exists, else `tmux-team.db` when only that exists, else `tmt.db` for a new store, so
  no reader creates an empty database beside an existing one. It is resolved after the directory
  move, and the #2757 guard counts either name. `storage::rename_database` renames only inside
  `tmt upgrade` (hidden `__native-rename-database`, run by the activated executable on every
  completed unpinned upgrade). SQLite proves nothing holds the database: an exclusive lock, with
  no busy wait, fails while any other connection is open, idle WAL ones included. Under that lock
  the database is checkpointed and switched to one file (the stale `-wal` and `-shm` a finished
  process leaves behind are removed), gets the new name through a hard link, and the old name is replaced atomically by a relative link to
  `tmt.db`, so no name is ever missing and nothing is copied. A held database, a foreign
  `-journal`, a second database or a foreign link keeps the old name with one plain reason. An interruption
  leaves both names on one file; the next run finishes it only under the same proof. Released
  binaries and the rollback release open the old name through the link (default open flags, no
  `NOFOLLOW`) and SQLite places the journals under `tmt.db`. Removing the link belongs to the
  later alias decision.
- **A copy before a schema change (#9090).** `storage.Open` is the only way in that migrates. The first
  program that opens an older store takes the lock `tmt.db.migrate.lock` for the whole chain, so nobody
  copies a store between two versions; the others wait up to a minute and then find it busy. Inside the
  first step's transaction, before it changes anything, `schemacopy` (shared with Colab's `space.db`)
  writes `tmt.db.pre-v<N>.bak`, N being the version it holds: read through a second SQLite connection,
  so the log is in it, into a 0600 partial file that is synced and renamed. After the last step the new
  copy and the newest other one stay. Without the copy nothing migrates (`CopyError`): the disk must have
  room for the store, its log and 64 MB, and the message names the reason and the next step. 500 MB take
  1 to 3 seconds, and writers wait meanwhile. A hook never copies or migrates: its openers refuse an
  older store. `tmt upgrade` makes the step itself, in `__native-compact-database`, the child that also
  the upgrade of an older release starts with the new program. `tmt storage` lists the copies. They hold
  everything the store holds, so they never go into a report or an export.
- **Going back to the version before.** A store that a newer version updated is refused
  (`NewerStoreError`) with the store's version, `tmt upgrade`, and the name of the newest copy this version
  opens. Agents read that message, so it holds no steps: only the user decides to go back, and
  `tmt storage --help` has the steps. There is no command for it. By hand, in the data folder that
  `tmt storage` names:
  1. Stop every TMT program: end the agents, then `tmt service stop`, boards, `tmt remote` and Colab.
     A program of the newer version that opens the store updates it again.
  2. Move `tmt.db`, `tmt.db-wal` and `tmt.db-shm` away together; do not delete them. A `-wal` that stays
     would be applied to the older file and damage it.
  3. Copy `tmt.db.pre-v<N>.bak` to `tmt.db`, with mode 0600.
  4. Run only the older program, by its path. Nothing installs an older version over a newer one
     (`errNativeDowngrade`); the release before the current one stays in `<prefix>/lib/tmt/releases`.
     Everything written since the copy is lost: messages, members, sessions and settings kept in the store.
- **Free pages and compaction (#5036).** A store created with `auto_vacuum=NONE` keeps every page
  it ever used; deletes only grow the free list. `storage::compaction` owns the fix. The one-time
  switch to `INCREMENTAL` needs a full `VACUUM`, so it runs only in `tmt upgrade`, after the rename
  (hidden `__native-compact-database`, report key `databaseCompaction`, a 60 s child like the
  rename). It never waits for a writer: busy timeout 0, a `BEGIN IMMEDIATE` probe, then `VACUUM`
  with the same zero wait, so a concurrent writer refuses it (`in-use`, nothing changed) rather
  than queueing. It also refuses unless the filesystem has twice the database's bytes (file plus
  log) free, and reports `absent`, `current`, `compacted` (with bytes before and after) or
  `refused` with a reason. A refusal never fails the upgrade. `Storage::open` does not compact or
  change the mode. After the switch, request retention (`delete_retained`, the last step of
  `RequestService` cleanup inside its immediate request transaction, which runs on every request
  read and prepare) also runs `PRAGMA incremental_vacuum(64)` when the free list is not empty, so
  freed pages return to the filesystem while agents run, at most 256 KiB per transaction.
  `tmt storage` reports each local store read-only: `stat` sizes, the Core database's page
  counts through a read-only connection (read as immutable when no `-wal` exists, so no sidecar
  is created) and copies, notes under `<data root>/notes` (bounded walk) and Colab `colab/space.db` with its
  `space.db.pre-v<N>.bak` copies; a missing store is `present: false`, and a pending compaction
  names `tmt upgrade`.

- `config::document` uses shared `Document` for set, theme-base and clear: current-byte
  read, known-setting validation through Core settings validation and mutation share one
  directory lock. `ConfigPaths.global_dir` owns lock state, never a project sibling
  lock. `json_document` preserves unknown fields, number compatibility and raw object
  order; publication preserves permissions. Shared failures keep their consequence
  and retry instruction in the existing envelope. `init` creates the local file as
  `{}\n` exclusively and refuses existing paths. The three `defaults.*` settings are
  global-file-only.
- `config set --global theme.base` uses the CLI style's base registry (excluding board-only
  `auto`); the config adapter changes only `theme.base`, preserving opaque keys and token overrides.
  A malformed theme container refuses the write. Token writes remain file-only. `config rm`
  clears local overrides only; with `--global` it removes one global key and validates nothing else,
  so that an invalid file can be repaired key by key.
- `go/internal/cli/config_catalog.go` owns the words, groups and offered values of every setting
  beside `settingFields`, which owns paths, defaults and limits. The board and the browser read them
  from the [settings catalog](../../../../contracts/extension-api.md#settings-catalog).
- `go/internal/cli/config.go` validates the global `theme` object as presentation.
  `config show` reports `themeError` and still succeeds so Ops can read the
  remaining settings. Global configuration rejects the board-only `auto` base.
  `go/internal/clistyle` owns color names, theme parsing and resolution. The
  caller supplies the detected background and owns terminal I/O.

## Digest checklist delivery

`request::digest` is the UUID delivery policy and ordered reference/claim contract;
`RequestService` serializes policy CAS, held publication, notice admission and
checklist membership. Schema 49 adds policy, delivery metadata, held-reference and
sealed-checklist tables, each with complete change-cursor coverage. Prompt/final
owners and retention stay unchanged. Persisted `focus_*` table/index names remain
internal storage spellings. `storage::requests::digest` owns bounded SQL,
including empty settled-checklist pruning in existing request housekeeping.
Schema 51 adds idle due-now watermarks, immutable arrival usage observations and
successful-delivery counters that survive checklist cleanup. The adapter snapshots
stored usage through its remembered driver's reader; no provider refresh or external
I/O occurs in the holding transaction. `api::digest` and the Digest adapter project
the trusted local consumer seam; the owning local API contract defines stats,
legacy-counter provenance and the difference between idle and turn-boundary eligibility.
Schema 107 extends the same seat counter with [discipline messages](../../../../extensions/tmt-digest/contracts/digest-v1.md#discipline-reminders).
The winning terminal transition updates the counter through the common settlement
writer, including the separate stale Stop path. Fitting precedes selection.
Schema 94 adds `focus_items.phase_at_arrival`: the recipient's verified driver
activity phase (`requests::delivery::activity`) read in the holding transaction,
null when unknown. It also adds `wake_turns` (`consumption_history::wake_turns`,
#6453): one row per main-session turn that opened a `request_turns` row, keyed by
identity and start. The runtime-observation transaction keeps the start read's
bucket as `baseline` and, at `Ended`, the identity's fine-bucket sum over the turn
less that baseline, with the per-model split; `measured` needs both reads and full
coverage between them. A turn without an end closes unmeasured at the next start.
Rows are pruned 30 days after they end (`WAKE_TURN_RETENTION_MS`, Digest's decision
history) by the closing transaction, advance no cursor and are read only through
`digest.wakeTurns`. Prices stay in the Digest extension.
`digest.wakeTurns` and `digest.rhythm` find each turn's requests through
`request_turns_by_start` (schema 110), so naming them never reads the recipient's request
history. The index holds `request_id` to be covering: with `started_ms` alone SQLite still
starts the rhythm read from the recipient.

`storage::hook_queue` owns the independently versioned, private WAL `hook-writes.db`.
Core initialization provisions it under the existing main initialization writer,
before publishing the receipt migration; ordinary opens repair a missing queue,
leaving incompatible existing queues untouched. Hooks only open/check the queue;
they never create it or run `PRAGMA journal_mode`. Main schema admission remains
fail-closed. With an otherwise compatible main store, a missing/incompatible queue
keeps the previous bounded direct capture path. With a compatible queue, Stop
verifies caller/binding/session/process authority in a read-only snapshot and queues
its final, captured input batch and minimal metadata without taking the main writer. The final remains bounded to 16 KiB; the encoded event is limited to
128 KiB. Supplied text is queued before optional telemetry; missing text may use the
existing consented reader.

The CLI's finite `__flush` worker uses the detached process owner and a stable nonblocking
flock. SQLite `busy_timeout` is its only writer wait: no polling, timer or resident daemon.
It never holds the queue writer while waiting for Core. Its empty handoff releases the
flock inside the queue writer transaction, before producers can append, preventing a
lost wakeup. The common Core writer boundary only notifies that finite worker after
its transaction, including recovery after a crash or failed spawn. It never ingests
captures between an observer's snapshot and its compare-and-set; recovery errors
cannot veto an explicit mutation. Non-Stop hooks explicitly drain before taking
their observer snapshot, within the hook budget; a drain failure leaves work queued
and the event proceeds. Read-only observations and timeline calls do not ingest.
Digest strictly ingests the verified identity's pending captures before claiming;
unrelated backlog cannot block its continuation. Invalid queue rows are atomically removed with a content-free durable
queue failure receipt, so they cannot poison the flusher or another identity.

A main transaction commits capture plus its UUID receipt; queue acknowledgment follows.
Queue ingestion validates the event and returns an existing exact-event receipt without
acquiring the main writer; a receipt miss is checked again inside the capture transaction.
Direct capture checks its hook deadline before work; once admitted under the writer,
it finishes the final and receipt rather than rolling them back on budget expiry.
Receipts are content-free bookkeeping excluded from board change-cursor triggers and
retained for 30 days and while their event remains queued. Request housekeeping holds the
queue writer without waiting while it commits the bounded receipt cleanup, and skips that
cleanup when the queue is busy. Old invalid receipts and closed or expired, unqueued provisional
reservations are pruned in the same bounded housekeeping. The recorded batch owns final placement:
a newer prompt or rebind cannot lose the final or have its activity/turn state changed.
Replaying the same event id remains a no-op even after its body expires. A different
event's ordinary Stop dedupes only exact text in that recorded batch when neither
final was truncated and the candidate body is still readable at the capture
transaction's clock. An expired-but-unpruned body cannot suppress a different event. If either was truncated, equality is unprovable and the final is
kept; a different event id may therefore retain an identical long retry. The queued payload
shape stays unchanged so an already-running old flusher can still decode new rows.
A distinct final survives a missing prompt boundary without changing newer turn state.
Separate continuations retain separate ids. A pre-upgrade turn without a batch gets a provisional id; queue serialization
shares it across Stops even after acknowledgment, and ingestion creates it without
displacing a newer turn. Retirement or a missing previously recorded batch leaves a
durable failure receipt. `storage::responses::capture` owns the shared terminal disposition
for queued and bounded direct capture. A verified text-bearing `NoAdmittedStart` or
`NotApplicable` with a still-owned recorded batch appends a `worker_error` failure there,
unless exact retained-text replay is proven. The same transaction writes the existing
event receipt: an event replay adds nothing, while distinct misses in one batch remain
separate entries. Historical failure placement changes no newer activity, batch or
passthrough. A changed binding cannot attribute a failure to another identity.
Without a recorded batch, the same disposition appends an unbatched `worker_error`
entry only while the identity remains active and its exact running binding,
provider/session and process incarnation still match under the capture writer.
It creates no batch and claims no input or request association: clients must not
attach this failure to a nearby prompt. Only event-ID replay deduplicates these
entries; text from another batch proves nothing. A newer prompt can coexist but
its activity, batch, requests and passthrough remain unchanged. A missing recorded
batch never selects this path, nor does a replaced binding/session/process or a
retired identity authorize it. Direct capture compares the complete optional batch
coordinate before committing: an originally absent batch cannot adopt a newer prompt.
Publication keeps three distinct outcomes. Confirmed unpublished text uses the
corresponding recorded-batch or unbatched authority and event fence with
`storage_error` or `budget_timeout`, within the original hook allowance. An
unpublished provisional locator never creates a batch just for a diagnostic. An append error is reconciled by exact event ID: the queue is read first,
then the main receipt because ingestion may already have acknowledged the row. Unavailable
readback remains unknown and never authorizes another append, direct recapture or a terminal
failure receipt. Missing/incompatible queues alone retain the bounded direct fallback.
The publishing hook waits for the flusher's readiness only within its own budget. A
flusher that is merely late is left running: it starts in its own session, so ending the
hook's process group does not reach it, survives the closed readiness pipe and drains the
queue. An invalid readiness answer kills that child. Accepted work stays queued when no
flusher starts (spawn failure, a flusher that exits, or no budget left to start one, which
writes no log): only the next provider or digest hook on this data root drains it or
starts another flusher; no other command does. The worker log keeps bounded content-free
startup diagnostics. Startup failure never becomes a false capture failure. No
pending-chat projection is introduced; missing previously recorded batches keep their refusal.
Total-store or exhausted-budget unavailability may prevent even a diagnostic. Interrupted
events retain no final.

Refused verified ends may carry text in the existing optional response slot; no queue
field or version changes. A running old flusher still returns before consuming a refused
admission's response, so it cannot store that text as an answer. It does not implement
the new visible-failure disposition; the guarantee requires the updated consumer.

After capture commits, the flusher owns only the existing Stop consented usage sampling
and `commit_observation`, preserving consent and transcript-source fences. Failures remain
silent optional telemetry. Stop skips transient launch-learning progress writes and carries
its terminal diagnostic in the same capture event; the flusher retains the existing launch
and owner checks. Its batch fence is checked inside the diagnostic transaction, so a
new prompt cannot have an old warning restored. Optional usage reads the original
binding fence and fresh preferences in one snapshot before its existing CAS; optional
metadata cannot crowd the supplied final out of the bounded event. Other hooks,
activity/usage and session-learning producers keep their existing policies.

`storage::capture_batches` stores correlation and committed ordering over existing request and
response bodies. Each admitted turn start creates the input batch, even when the
provider supplies no prompt text; verified folded deliveries and Digest continuation
inputs join it. Shared checklist and transport claims reserve invisible
input positions before publication; explicit prompt confirmation joins idle inputs to their new batch. Every final has its own response id; a passthrough keeps its
first answer's id. Later finals share the batch without replacing that answer. Session/binding
changes never transfer batch authority. `api::timeline` reads the ordered storage projection;
Ops owns rendering, with no inferred time/text grouping. The
[local API contract](../../../../contracts/extension-api.md#ordered-captured-conversation)
owns paging, retention, explicit unavailable states and wire shapes. Retirement removes captured
history independently of exchange retention. Captured output never submits a request reply.

Schema 54 adds `consumption_tier5m`, the five-minute consumption rollup (kept 32 days since #4283)
(see [identity bindings](identity-bindings.md)), with the usual change-cursor triggers.
Schema 56 adds its nullable `credits` and `service_tier` columns (the newest credits
observed in the bucket and the tier of its newest token-moving read); no row is rewritten.

Schema 53 records claim opportunity/sealed count and first settlement time/order in
the existing checklist owner. Settlement order uses the durable change cursor in
the same transaction, never timestamps. The content-free history read shares one
observation snapshot, bounds inline inputs and preserves canonical expiry/pruning;
legacy facts remain unknown. The local API contract owns pagination and coverage.

The ordinary request wake and existing reply-frame/joined-fallback writer claims
admit Digest before granting new external input. Owner UUID and urgent bypass only
this gate. A request already stored as queue-only remains pull-only. A provider owns
turn/launch admission; talk/check and the UUID-pinned `digest.checklist.flush` API
use fresh matching live idle evidence and the ordinary channel-first delivery owner.
Digest has no independent Core cadence or detached worker. The explicit unified
clock offers opportunities through the existing Digest component; it does not
replace checklist admission or settlement. Definite unsent settlement releases only the sealed members;
claimed/uncertain effects never become replay leases. Canonical contracts:
[Digest delivery](../../../../contracts/request-response-v1.md#digest-delivery-windows),
[local API](../../../../contracts/extension-api.md#digest-policy-and-checklist).
