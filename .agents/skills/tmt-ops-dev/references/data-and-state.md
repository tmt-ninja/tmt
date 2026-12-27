# Squad data and state

Maintained reference for the modules that read or write member data. The user-facing
row shape, state patterns and reminder keys are documented in the embedded lead
skill's references (`go/internal/ops/guides/tmt-ops/references`).

## Membership and leadership

- A squad is the core room `squad-<name>`. Member fields are identity metadata
  `squad.<name>.<field>`, so one identity can belong to several squads and removal
  clears exactly one namespace.
- The per-member `note` field is retired. `parseFieldChange` refuses a
  nonempty `note=` with `SQUAD_NOTE_RETIRED` and a notebook/task/pending hint during
  all-pairs validation, before core calls or writes; an empty `note=` still clears
  stored metadata. `Squad.decodeRoster` drops legacy note values from member fields
  without mutating storage, row JSON omits `note`, and `ownFields` keeps the
  name reserved so providers and bound columns cannot reuse it. Member context lives
  in each member's own saved-identity notebook (`tmt notes path --identity <member>`).
- Leadership is the reserved metadata key `squad.<name>.lead.marker` (`true` or
  `false`), outside the user field/column grammar. The roster parses it into
  `Member.LeadMarker` and omits it from public `fields`. `Member.IsLead` reads
  the marker and falls back to `role == "lead"` only for an unconverted member.
- Conversion is per member and happens on writes, never reads. Before applying `set`
  pairs, the membership owner records a marker only when the role write would change
  legacy-derived leadership. `add` writes `false` before joining only when existing
  metadata would otherwise make the new member lead.
- `squad lead` preflights the metadata capacity for every required marker before any
  write, records `true` before joining the new lead, then sets previous leads to
  `false`, keeping role text and membership. `lead --none` preflights and clears the
  markers without selecting or joining anyone; former leads stay members until
  `squad rm`. A marker that would exceed the identity metadata limit returns the
  existing core error before role pairs or the join.
- `lead_change.go` owns every change of a squad's lead: `squad lead`, `rm`, a move or
  `delete` of a lead, and board Create with a lead. It plans the markers, asks Core for
  the [preview](../../../../contracts/orchestration-v1.md#configuration-writes) of the
  lead union of all active squads (up to 256 UUIDs) with the real caller, and only then
  asks, writes the markers and applies. Core-only leads are removals, always shown.
  After a failed apply it reads Core's leads back (a lost answer may have been saved),
  otherwise restores each marker and membership and verifies the roster; the error says
  what is true. A changed revision alone is previewed again; changed leads are not.
  Caller attribution uses public `whoami`; only the recorded user's own identity counts
  as the user. An ambiguous caller or incomplete inventory fails before any write.
  `apply` holds `ops/leads.lock` and plans again under it, so two changes never mix.
- `leadRights` compares each listed squad's lead with Core's leads in one read for `ls`
  and Home, and adds `squad.leadRights` with the repair command. A second named lead stays
  in the list and in `squad.otherLeads`. It never writes, and
  stays silent when Core cannot answer.
- Membership commands are sequences of idempotent core commands, not a transaction:
  each reports what it applied and a re-run converges. A metadata write that lands
  after preflight can still split a sequence. `add` reports `added: false` for an
  existing member (including a repeated name in one call) and preserves its state and
  task; only a missing state gets the configured initial value. `lead --none` reports
  a null lead and the former leads in `replaced`.
- `add` looks for a name that nobody has for at most 1 second, for all names of the
  command together. Core records a name only when `tmt run` binds the agent, so nothing
  tells a launch in progress from a wrong name, and a wrong name must stay cheap.

## The user (`me`)

- Core owns the user: the global `user.name` setting (default: the OS login name) and
  the `user.identity` API operation, which resolves, creates and marks the identity
  (contracts/extension-api.md). Ops keeps no copy. `CurrentUser` asks Core; `nil` means
  Core could not resolve a name (`USER_NAME_*`), and callers say how to set one.
  `tmt ops squad me [<name>]` shows the user or runs `tmt config set user.name <name>
--global`; `init --me` sets it first, so a bad name changes nothing. Nothing else
  asks for the user.
- `ops.toml` once held `me` and `me_id`. `MigrateMe` runs after every config load
  (command entry and board start): while either key exists it marks the identity
  `me_id` names (else `me`) as a person and carries its name into `user.name`, unless
  Core already has a name, and drops the keys. A failed move keeps them for the next run. The readers
  `Config.Me`/`MeID` exist only for that migration.
- Core marks the user `user = true`. Ops writes that key only in `MigrateMe`, once,
  for the migrated identity when it has no `user` entry (a bound pane would otherwise
  make `user.identity` pass it over for `<name>-user`); an existing value is kept. Ops
  metadata is otherwise `squad.*` only.
- The board's sender is the user, else the saved identity bound to the calling pane
  (`tmt whoami`). A pane that is not bound is no sender; a `whoami` failure (a host
  that cannot name the pane) is kept as `App.caller_failure` and the sender prompt says
  `Could not identify this pane: <core's message>`, never the unbound-pane wording.
- With hooks enabled, `tmt-ops __tmt-hooks 1 observe` applies an `identity.renamed`
  observation at once (`followUserRename`): when the renamed identity carries `user = true`
  and the name in effect no longer resolves, `user.name` takes the new name. Without
  hooks `user.name` keeps the old name until the user sets the new one.
- Sender (`me::resolve_sender`): explicit `--identity`, else the identity core
  attributes the call to (`tmt whoami`), else the user; with none,
  `SQUAD_SENDER_UNKNOWN` names both ways to set one. `whoami`'s `PANE_NOT_FOUND` and an
  unbound pane mean "no caller"; any other core error, such as
  `CALLER_IDENTITY_AMBIGUOUS`, fails the command instead of falling back.
- "You" for `waitingOnYou`, `ls` and the board (`ResolveYou`) is the user, else
  the saved identity bound to the calling pane (the board reads it once per worker);
  with neither, `ls` and the board footer show one hint line. The board also sends as
  "you", because a popup's pane is not its operator.

## Reading a squad (`ls`)

- `ls` (alias `status`) joins one `rooms.roster` snapshot with `ls --room` presence.
  Presence is read first so core reconciliation retires dead temporary identities
  before the roster; a member joining between reads has unknown presence until the
  next load.
- `StatusDocument` writes each column's bound value into the row field of the
  column's name (with its number for sorting) before sections, filters and sorts run,
  so the board and `ls` show one value and a binding adds no core call. A column's
  `from`/`format` (`ColumnSource`) reads only the public projection: the
  `ls --room` row (`cwd`, `target`, normalized `resume`) and roster metadata, which
  `rooms.roster` returns unprefixed only when a column reads `meta.<key>`.
- Sections: `[[squad.<name>.section]]` (title, filter, sort) replaces the single list;
  rows matching none follow in one untitled section. `filter.go` owns a bounded boolean
  language over a row's text fields (1024 bytes, depth 32) and every section is
  validated before output. Without `--squad`, `ls` always returns
  `{squads: [...], you}` in name order so script shape never depends on squad count;
  state-changing commands still require `--squad` when several squads exist.
- Colors: `StatusDocument` resolves cell color from a column's numeric `color`
  thresholds (`Threshold`, strictly increasing, validated theme tokens) over the
  bound number or the field read as a number, else a field provider's token (kept by
  `ApplyProviders` only if it names a theme token). `States` resolves state
  color and rank: an exact entry (including layout presets) wins entirely, else the
  first ordered `state_patterns` glob, else no color and the default rank. Explicit
  sorts precede preset sorts at the same number; unspecified pattern sort ranks after
  ranked states. The pattern matcher is a bitset NFA over Unicode scalars with
  fixed-size transitions and no backtracking or dependency (`*`, `?`, literals; optional
  case-insensitive match by lowercase scalar); limits are 64 patterns and 256 bytes per
  match with indexed config errors. Only `StatusDocument` publishes the resolved
  state token as `colors.state`, ignoring thresholds and provider colors, and the board
  consumes tokens rather than keeping a second state-color map. `ls` text is uncolored
  and shares state sorting (including section sort keys) with the board.
- `Attention` is the one definition of a squad's tab state: members waiting
  on the user (`pending` or `waitingOnYou`) and members `blocked`, each counted once.
  `ls` publishes it as `squad.attention`.
- `requests.go` derives per-row `annotation` (the sender's newest open tagged request)
  from `requests.list` for the squad room (at most `requestPages` 4 of `requestPage` 50) and
  `waitingOnYou` from `board.inbox` (at most 200); either cut-off sets
  `olderRequestsNotShown`. The same room window yields the replies list (finals to the
  user's requests, newest first). `applyRequests` projects the user's open notes
  annotations to the current lead as optional `squad.noteAnnotations`.

## Aggregate tabs

- `tabs.go` owns squad keys, built-in keys (`@leads`, `@all`) and configured member-view
  keys (`@tab:<name>`), which cannot collide with squad names. `[tabs] order`, `pin`
  and `hide` name user views `tab:<name>`; unplaced views follow the defaults in
  definition order. Config reading validates every `tabs.<name>` filter, sort, section
  and binding, including hidden views; built-in names stay reserved.
- `tab_view.go` owns cross-squad acquisition and aggregate documents for both the board
  worker and `ls --tab <name>`. One roster read per squad feeds source documents and
  the public member projection, keeping numeric sort values and state ranks beside the
  JSON. Providers contribute their existing cache; aggregate reads never run them.
  User selection applies before the shared `shapeSections` pipeline, so section
  matches may repeat a row. User views use `leadsRows` with a MEMBER caption and no
  per-tab row overrides. Board and `ls --tab` receive identical projected rows,
  attention and grid metadata, and `StatusText` renders that document.
- Unreadable squads are omitted with located `failures`; a failed inbox read keeps
  available roster fields. Both set `partial` (board indicator, text warnings) until
  the next successful read. Member views join one global `ls` read for presence; rows
  carry their squad so talk goes to that room and a jump is the ordinary `tmt focus`.
  The public all document keeps one row per squad; its board-only home composition
  also includes attention members.

## Field providers

- `provider` (`[squad.<name>.fields.<field>]`) runs the user's own program per member
  through `runner` with the run-binding argument rule (`Template::fill_argument`: one
  argument per template, no shell, a value that would start an argument with `-`
  refused), `PARALLEL` 4 at a time, bounded in time and output (`OUTPUT_LIMIT` 4 KiB,
  `VALUE_LIMIT` 200, `MAX_PROVIDERS` 8).
- `ProviderCache` stores each value with the argv that produced it in
  `$XDG_CACHE_HOME/tmt-ops/fields/<squad>.json` (atomic replacement via `cache.go`: a
  0600 file in a 0700 directory), so a changed input never shows an old value.
  `preset = "github-pr"` is a fixed `gh pr view {pr_link}` argv whose JSON
  `githubPROutcome` renders as `#<n> <state>[ · <review>]`; anything else from `gh`
  is a failed run. `ApplyProviders` writes current values into member fields before
  the document is built, `?` plus the row's `failed` list after a failed run.
- Readers never run providers: `ls` reads the cache (`--refresh-fields` runs due work
  first), and the board hands each load's members to one fetcher thread (see
  [refresh-and-meter.md](refresh-and-meter.md)).

## Staleness and reminders

- `staleness.go` owns observed raw task/state age and exact lead-notebook content age,
  separate from providers and column bindings. `observe` is the one read sequence for
  a squad's status, shared by `ls` and the board's squad tabs: it takes the nonblocking
  cache lock before the roster read, reads the lead's notes through public `notes.read`
  only when the observation can publish (or the notes pane is shown, which reuses that
  read), records, and hands the bounded room history to the request overlay. Providers
  never run there.
- `StalenessSnapshot.Apply` adds the same `staleness` object to every occurrence of a member
  UUID and `squad.notesStaleness`; text labels derive from them. The board draws a
  stale row in the `dim` token with its label at the row's right edge (reserving the room
  only when no column would be hidden) and adds the notes label to the notes pane title
  in `waiting`; the label text carries the meaning without color. The leads tab reads
  rosters without an observer and shows no marks; the home model observes squads for
  blocked-member ages. Content age is unrelated to `App::loading`.
- The observation cache under `$XDG_CACHE_HOME/tmt-ops/staleness` is bounded to
  `stalenessFileLimit` 512 KiB and `stalenessMembers` 128 members per room, namespaced by the
  absolute config/data-root path and room UUID with member/lead UUID ownership.
  SHA-256 fingerprints (`sha256Hex`) keep no notebook body. A nonblocking Unix advisory lock
  (`sys.TryLockExclusive`) is held from before the read through atomic publication;
  competing readers report unknown and never regress the cache.
- Time rules: the first observation starts the clock and is never backdated;
  unreadable notes, an unavailable cache and clock rollback mean unknown.
  Fingerprint/ownership/evidence changes publish immediately; otherwise unchanged
  observations replace the cache only when its persisted `observedAtMs` rollback
  watermark is at least `watermarkIntervalMS` (60 s) old. Ages are computed on every
  observation without writing. A rollback crossing the watermark reports unknown and
  restarts grace; a reversal entirely inside an unwritten interval can shorten reported
  ages by at most 60 s. Cache loss or corruption restarts grace. Config edits do not
  reset content age; after disabling and re-enabling, surviving fingerprint matches keep
  their first-observed time. These are observed content times, not core modification
  times or a history feed.
- `activityAfterUpdate` records relevant observed PR link/state changes, member finals or
  authoritative idle transitions after a row update. Only successful unexpired
  `github-pr` cache values, the public room history and runtime-verified
  `session.activity` count as evidence; self-reported activity and offline presence never
  establish idle.
- `Config.Reminders` parses `[squad.<name>.reminders]`: enabled for the `team` layout,
  disabled for the others, 30 minutes default, whole `s`/`m`/`h` values from 1 minute
  through 24 hours.
- `reminder.go` consumes the generic consented `context_v1` callback at SessionStart and
  prompt submission, never Stop. A cache-only gate exits before core calls or room locks
  for cold/off/fresh/claimed/non-lead cases. Warm candidates share a single `tmt api --session` through
  shutdown. `board.config` validates the config path. Under the cache lock,
  `rooms.roster` resolves the exact squad name and the returned room UUID must
  match the cached room before reading notes and bounded room history. The roster
  must independently establish the callback identity as the sole lead. It runs no providers, presence probes or inbox
  overlays. `staleness` publishes per-generation claims under the same lock before
  returning a summary, and `reminder` states all claims as names/counts in one sanitized
  line.
- Context calls share one monotonic deadline (300 ms). Core's hook runner
  isolates the extension's process group and context-only nested calls inherit it; an
  invocation-scoped timer bounds input, files, publication and output, signals only its
  live process-owned group, and is canceled and joined on completion. The path requires
  the extension to own its process group. A host timeout can cut it off earlier and owns
  reaping. Ordinary core calls keep their independent groups and allowances; no resident
  worker or core Squad concept exists. The lead skill owns the user-visible observed-age,
  claim-loss and cache-loss limits.

## Ops state database

`state.go` owns `<dataRoot>/ops/ops.db`, a private SQLite file
(directory 0700, file 0600) with the table `documents(kind, key, body)`: one `digest-owner` document (key empty; owned by `digest_owner.go`: the person's
chosen owner and at most 10 open and 50 settled suggestion cards, replaced under a revision
check) and one `checklist` document per canonical room UUID, plus the checklist mutation
log (`checklist_events`, `checklist_event_floor`, below). Admission, the five-second
write queue, crash-atomic commits and the refusal of a database written by a newer Ops belong
to `Store` in [`go/internal/extstate`](../../../../go/internal/extstate/store.go).
`state.go` adds the slots and hands callers a
`Refusal` (`StateBusy`, `StateNewer`, `StateFailed`) to present under their own codes
(`CHECKLIST_STORAGE_ERROR`). Callers keep their codecs; the database stores bytes.
Constructing or reading an absent store creates nothing. Rows an earlier alpha left (the
`cron` redirect and `cron-cutover-source`) stay untouched; nothing reads them.

- **Newer database.** `Store` refuses history this binary does not know; Ops names it with an
  upgrade hint (`tmt extension upgrade ops` or `tmt upgrade`) and changes nothing.
- **Other owners.** `ops.toml` edits go through the leaf's `Document` (one lock around the
  compare-and-replace; the same `SQUAD_CONFIG_CHANGED` refusal when the file moved on). The
  shared Core clock is observed through its public API; the leaf has no lease primitive.

## Checklist storage and service

The native binary's `checklist_service.go` provides typed list/show/create/edit/assign/
unassign/complete/reopen/archive/restore/delete/reorder operations. `checklist_command.go`
exposes them through `tmt ops squad checklist` (`tmt ops sq` dispatch alias); primary `ls` has
hidden accepted alias `list`, both returning semantic JSON action `list`. The adapter
parses only explicit UUIDs and revisions, invokes the unchanged service once and
projects its typed results/errors. The board consumes the same typed service directly; `ChecklistService.Preview` reuses read admission to expose its captured actor, current inventory and eligible roster. Board filters and authored drafts remain presentation state.

Read admission (`ReadingChecklistService`: `ls`, `show`, `events`, the board's checklist load and
the conversation preview) takes the admitted caller, else Core's non-creating `user.person`.
An older Core that rejects this read returns `CHECKLIST_CORE_UNSUPPORTED`. A reading service
refuses writes. Write admission keeps `user.identity`, which creates and marks the person.
The board uses `openItem` for the open-todo rule.

- `checklist_model.go` owns the frozen item lifecycle: positive item revisions, a separate inventory
  revision, full authored order including archived items, exact expectations and no-op
  validation. Create and Delete change inventory; other item writes do not. Delete drops
  content and retains only room/checklist/item UUIDs and deletion revision, without purge
  or UUID reuse. Completion and archive are independent.
- `checklist_store.go` keeps each room's version 2 JSON document as the `checklist` document keyed by the
  canonical room UUID in the [Ops state database](#ops-state-database). The document has
  `version`, `roomId`, `checklistId`, `inventoryRevision`, ordered live `items` and minimal
  `deleted` tombstones. Each item also stores `addedBy`/`addedAtMs` and
  `lastChangedBy`/`lastChangedAtMs` (an identity UUID and Unix ms; each pair is both null or
  both set). `ChecklistService.Apply` builds the stamp from the admitted actor and `nowMS`
  and hands it to `applyChecklist`; a request has no such field. Create sets both pairs; a
  change that moves the item's revision sets `lastChanged*`; reorder and delete stamp no
  item, and a no-op stamps nothing. Version 1 (before provenance) still decodes, with every
  stamp null (unknown, never guessed). Reads create and rewrite nothing, so the first
  successful write stores version 2. An Ops binary that only knows version 1 refuses a
  version 2 document (unsupported, no repair). It persists no copied membership, actor authority or operation ledger.
  Read/list/show create nothing and distinguish absent, empty and filtered-empty results
  from errors. Unsupported/corrupt data and unsafe files fail closed without repair. The
  service preflights admission outside the writer, then authorizes once under the writer
  after it prepares the candidate against the expected revisions. That decision supplies the
  final assignment label and response projection. A refusal rolls back the transaction.
- `checklist_store.go` owns the mutation log. `applyChecklist` returns an `AppliedChange` (action, item,
  resulting revision, and the stamp's actor and time) exactly when the change moved something;
  `checklistStore.update` appends it inside the same transaction that replaces the document
  (`StateDatabase.Update`'s `beforeCommit` receives the transaction), after the admission recheck, so
  a refused or discarded change leaves neither. `checklist_events.id` is AUTOINCREMENT: a cursor
  never repeats, even after pruning. The same writer prunes the room to the shorter of 30 days or
  the newest 1000 events and records the newest id lost in `checklist_event_floor.pruned_through`;
  the floor's `legacy` flag marks a list that already had a document when the log began (the
  migration inserts it for every existing document, and the first append inserts it for a
  document that arrived later, such as a legacy-file import). `ChecklistService.Events` reads under the
  list's read admission, creates nothing, and reports `gap` as `pruned` when `pruned_through`
  is past the cursor, else `legacy` when asked from 0. Titles and bodies are never copied. An
  Ops that does not know the migration refuses the database (`StateNewer`), like any appended one.
- A conversation list (`--member`) is a second key of the same `checklist` kind,
  `<room-uuid>/<member-uuid>` (both canonical UUIDs, so it cannot equal a room key), with an
  optional `memberId` in its document that must equal the key's second half like `roomId` does.
  Room documents carry no `memberId`. Its
  one checklist UUID is derived from the pair (`ConversationChecklistID`), so a caller never
  supplies it. `ResolveChecklistMember` runs once in the adapter (UUID through `references.resolve`,
  which also finds a retired identity; a name through `identity show`, active only); the service
  and store see only the UUID. Every admission re-resolves the member: unknown is
  `CHECKLIST_MEMBER_UNAVAILABLE`, retired is readable and refuses writes. Admission to the
  room and the actor's authority are those of the room list. No Core schema or contract changes.
- `board_checklist.go` keys the conversation Checklist by room and member.
  A lane job calls `ChecklistService.Preview` for the selected member,
  with a five-second freshness interval and a thirty-second wait after
  failure. Background jobs read counts for other lists. A `reference` marks a link
  independently of completion: open items also count as todo and completed items as done;
  archived items are neither counted nor listed. A Common-pool member has no room and no
  list. `notesState.offer` requires reading to be enabled and no outstanding
  read. The overlay (`N` or a chip click) lists links, then todos. A row
  shows `who · age` from the item's `added` stamp (`you`, the room roster's name, or the
  start of an identity the roster no longer lists; no stamp, no author and no age) and a done
  todo `done <age>` from `last_changed`. Every write (`Add`, `Edit`, `Toggle`, `Delete`,
  `Reorder`) is one lane job through `ChecklistService.Apply` carrying the item and inventory
  revisions the row was read at; one write is in flight per list, and a read begun before a
  write never replaces what the write answered. A refusal shows Core's words in one line
  (`CHECKLIST_MEMBER_UNAVAILABLE` for a retired member); a conflict also re-reads the list. An
  unsent form belongs to the conversation, not the overlay: Esc closes the overlay and keeps
  a changed form, a sent one is dropped on success and re-aimed at the item's new revision
  on a conflict.
- `board_checklist_activity.go` calls `ChecklistService.Events` after the
  selected list's held cursor (at most two 500-event pages per turn). It
  retains at most 1000 ID-ordered facts per room/member and copies only labels referenced by
  those events. Failed reads and stale write epochs never advance the cursor or erase held
  events. Preview and event failures are independent.
  Core's user UUID, acquired separately from the caller, suppresses the user's events;
  an unresolved user suppresses attribution. The transcript's `notesPresentationOf` projects
  current sanitized item titles (even after a later revision), with `an item` for missing content
  and roster/global names or `an agent` for actors. A deletion event suppresses a stale
  preview title. Legacy/pruned gaps, further pages and
  failed reads stay explicit. Literal event times merge stream heads while event IDs preserve
  order through clock rollback. Room/member/event anchors and acquired-fact/label generations
  invalidate the existing transcript cache. These muted, inert rows grant no request, source,
  annotation, delivery or acknowledgment authority and persist no transcript.
- A write queues behind another writer for at most five seconds; a spent budget is
  `CHECKLIST_STORAGE_ERROR` saying nothing was saved with the one retry, and a commit that
  timed out is `CHECKLIST_OUTCOME_UNKNOWN`. The implementation limits are 64 MiB per document
  and 100000 retained item identities; every individual admitted title/body/reference bound
  fits within these limits.
- The service captures the public caller through `CallerIdentity`, using the Core user
  (`CurrentUser`) only when no caller is bound. Ambiguous callers refuse. A user Core
  cannot resolve is no actor. The user and current room leads
  are managers; other current members are collaborators. Non-null Create assignment also
  requires manager permission. Assignment admits an exact active same-room UUID; departure
  preserves its last admitted label and projects it as unavailable. Unassign needs no live
  former assignee. Exact room UUIDs survive rename; successor rooms never inherit data.
  Only the active user can explicitly inspect unavailable-room data read-only.
- Locked writes reload and validate storage, check exact expectations, and recheck current
  actor/room/operation/assignment admission immediately before rename. These public Core
  reads and file replacement are not a cross-database transaction. Temp write/file sync/
  rename failures preserve committed bytes; after rename, failed directory sync or
  acknowledgement returns `CHECKLIST_OUTCOME_UNKNOWN`. Readback never proves which earlier
  uncertain operation committed; a new operation needs a freshly reviewed revision.
  Checklist errors and authorized conflict/deletion projections are typed locally;
  `checklist_command.go` emits one JSON stdout document with success exit 0 and every error,
  grammar errors included, exit 1. Only typed `ChecklistError.Current` becomes optional
  `error.current`; refusal never invents a projection. Human failures use main's
  existing stderr error/hint path and emit no success text. After `parse.go`
  checks syntax, `checklist_command.go` validates IDs, revisions, order and
  confirmation values and calls the action validator.
  Unrelated Squad error JSON is unchanged. No dispatch, hooks, attention, request,
  metadata or configuration mutation, reference fetching or implicit opening occurs.

## Cron

The shipped lead skill owns commands. Core's [jobs contract](../../../../contracts/orchestration-v1.md#jobs-read-projection)
owns current definitions, admission, run evidence and the shared clock; Ops is a public-port adapter.

- **Calendar.** `cron_job.go` delegates schedule parsing to `go/internal/jobcalendar`.
  That package owns time zones, interval anchors and cron semantics.
  Board schedule reviews remain local previews. A job row's first next slot comes from the
  Core read, including an explicit absence; additional dates are schedule previews.
- **Service.** CLI, clock and board share `cron_service.go`. Existing `JobKey` selectors keep
  the room UUID and non-reused c-ID; public paged metadata plus full selected definitions
  supply the legacy projection. A message preview is never used as the editable message.
  The user/current-lead actor rule, exact viewed revision and current room/owner checks
  remain. Core preview/apply owns the configuration/row CAS and consent fence. All Core I/O
  occurs outside an Ops SQLite writer; no second live job document or run ledger exists.
- **Ownership.** Retirement hooks (`squad-cron`) register before job publication. The
  `job.addSquad` preview proposes a c-ID without reserving it; its writer fence rejects a
  concurrent counter change. A failed registration publishes no job. An unused reference
  after a refused apply is harmless because retirement matches room, c-ID and current owner.
  Reads/actions drain at most 16 retirement hooks, updating the still-matching job before
  acknowledgment. Removed/reassigned jobs are untouched by obsolete hooks. Positive roster
  loss pauses durably; unavailable evidence stays unknown. Reassignment preserves a pause.
  Membership pauses before leave/move and scans again afterward without holding a store
  lock across the effect; the second scan is best effort after a confirmed departure.
- **Effects.** Manual send uses `orchestration.job.run`, the viewed revision, one action ID
  and the explicit actor. Core records Automation origin and current-policy admission in the
  same request/run transaction as scheduled work. Paused manual sends keep the pause.
  Acceptance and actual outcome stay distinct; uncertain effects are never automatically
  resubmitted. Change/retirement announcements retain their existing targets, deterministic
  IDs and post-commit warning behavior; a notice failure cannot undo a job mutation.
- **Clock.** `run/feed.go` starts `tmt tick --json` or `tmt tick run --json`
  through `invoke.StartLineChannel`. `go/internal/invoke/line_channel.go`
  owns the bounded transport. The feed allows 90 seconds per receive and
  15 seconds for cleanup. It closes and reaps a normally stopped supervisor
  without signalling it. Cancellation or a failed read calls `Terminate`.
  Unconfirmed cleanup returns `SQUAD_CRON_CLOCK_CLEANUP_UNCONFIRMED`. Core
  owns the stable kernel lock, advisory holder, sub-minute slots, one-minute Digest/capture
  composition and rollback gate. Ops neither renews that lock nor preempts another owner.
  Continuous UIs reoffer ownership on the next minute after a refusal or joined end,
  backing off consecutive failures to at most one attempt per five minutes. A clock that ends
  with `TICK_SCHEMA_CHANGED` is replaced at once, one time until a clock reports, so an upgrade holds no messages. Slot receipts
  fence repeated work; unconfirmed cleanup ends only a foreground clock. A board runs this feed only in
  manual mode or with an older Core; see [Clock lease](board-cron.md#clock-lease).
- **Idle alerts.** Core's clock runs the one-shot scan while the `idle-scan` duty is active.
  The cancellable Ops worker runs `IdleWatch` beside its own feed, without
  lease-renew callbacks. Both use the same config, readiness rule and episode IDs.
  Board refresh, painting, tab selection and usage generations own no process lifetime or I/O.
