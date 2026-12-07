# Refresh worker and token meter

## Refresh worker

- One refresh thread loads snapshots off the input loop, collapsing queued requests, so keys act
  on painted data. Results carry their generation and cannot replace a newer view. The worker
  owns one never-reset stop flag per generation; preemption and shutdown set it while the
  generation counter still fences events.
- One UI shares two lazy `tmt api --session` children through `core::api_session`: one
  serializes background reads and the other interactions, so an interaction never waits on
  a background exchange. No transport I/O or waiting occurs on paint/input. Each lane
  negotiates capabilities once; older Core keeps one-shot API calls. Ordinary API errors retain the channel. Cancelled queued
  calls are discarded; an admitted exchange drains until its response or deadline, even if its
  caller stops waiting. Stale schema, malformed responses, deadlines, shutdown and transport
  failures close it; only later work reopens, never the submitted request. `tmt-invoke::LineChannel` owns bounded byte frames, stderr,
  deadlines and child-group cleanup. Other public commands retain their existing runner.
  Shutdown restores the terminal, drains admitted actions, cancels and joins readers, then
  the last Core handle closes stdin and reaps both session children. Foreground and
  reload handoffs release that handle before exec; a new board opens lazily.
- Timer: the input loop requests a reload at the shown squad's `refresh` interval, which each
  snapshot carries, so a squad that failed to load retries at the default. The timer always runs.
- Change detection: between requests the worker checks `board::changes` every `CHECK_EVERY` (1 s)
  using core's `changes.cursor` (public extension API method) and the invocation-selected config file's modification time (`ops.toml` after cutover)
  and length. When either moved since the stamp taken just before the last load, it reloads that
  squad early unless its `refresh` is off. The same request returns `usage`, the sampler's own
  cursor (schema 74): it never wakes the board, and the history seed cache is keyed on
  `cursor + usage` so new usage rows still invalidate it. A failed read is never a change, and
  `API_INPUT_INVALID` (a core without the method) stops cursor reads for the session, leaving the
  file check and the interval. A field-provider save moves the cache directory's stamp, which
  `board::changes` also watches. Poll and pre-load checks share one cursor observation per
  second; explicit generation changes force a fresh observation. Successful unchanged
  cursors and config/provider stamps admit bounded `core::retained_reads` projections:
  reference lookups, rosters without time-derived status, and empty request pages.
  Selection and explicit refresh bypass reuse; failed reads and moved/unsupported cursors invalidate it.
  Nonempty history, status expiry, digest countdowns, configuration, notebooks, Ops stores,
  live presence and usage keep their independent reads. The action lane, selected reads
  and cron clock have no retained-read handle; effect admission always runs fresh.
- Provider forms: the workspace load asks Core `forms.list` once and retains its bounded
  read-only projection with the view. A `changes.cursor` advance reloads it; failed,
  unsupported or malformed reads retain the last observation as unavailable rather than
  closing forms. A successful empty list closes them. Paint performs no form reads or answers.
- Providers: the board hands each load's members to one fetcher thread that runs due provider
  work off the paint path and again at the shortest `every`.
- Startup: `board::run` consumes an ephemeral reload handoff and resolves cold launch
  active scope names through `rooms.roster` before terminal admission
  (`startup.launch_scope`); a valid handoff
  skips the original argv lookup. It then enters the terminal and paints a
  placeholder (`startup.placeholder`) before configuration and workspace acquisition.
  It spawns the worker, so its setup reads
  (`worker.caller`, `worker.Config::locate`) overlap the config read and the
  background-colour query. The first tab is requested only after
  `look::configure_background`, because loads build looks from that process-wide signal.
  The query is bounded terminal I/O; the config read is one Core call. A startup error
  drops the terminal guard, which restores the screen before the error is reported.
- Input and render thread: `board::session` holds `runner::forbid_commands()`, so a
  command started on it panics in debug builds and tests. Keys, clicks and frames never
  wait on a command or a lock. A user action (send, jump, open, copy, tab order, cron
  control) and the config read behind a picker go to the single `board::lane` thread as
  a `Job`; the board shows `Sending…`-style progress at once and applies the returned
  `Acted`, `Opened` or `TokenWindowSaved` event. Jobs run in order, and a composer
  refuses a new send while one is in flight so no text is lost. Picker and overlay
  saves are bounded local file writes through the compare-and-set config writer and stay
  on the session thread; they start no command.
- Unread acknowledgments use the same ordered action lane, never the refresh or
  paint thread. It publishes one result for each bounded batch/page step and admits
  no second batch before the UI adopts it. Counts remain the held Core answers page;
  [the reply owner](board-notebooks.md#replies-and-verification) owns viewport admission,
  explicit Mark read and conflict/failure behavior.
- Extension labels: a dedicated `labels::Reader` thread, started by the
  board next to the refresh worker (never inside it, so a slow extension cannot hold up a
  reload), asks each `[labels] sources` entry `tmt <name> status --json` through `Core` with
  a 5 s limit, one read in flight, every 5 s. A document that is not version 1, has no
  member list or has a malformed row leaves that source or row unavailable; unknown additive
  fields are ignored; a label's `choose` action is checked by `labels/action.rs` and carried with the label. A failing source backs off to 60 s; its
  last good rows stand in for 30 s, then drop. The same acquired snapshot carries
  `labels::digest::Status`, the typed projection of published Digest status fields;
  it never performs a second acquisition or reads Digest files. Its optional savings
  projection validates the supplier's method/window and JS-safe evidence; missing,
  malformed or stale estimates stay unavailable. `labels::digest::summarize_savings`
  deduplicates the requested roster UUIDs and sums compatible supplied token estimates,
  retaining their independent collection starts and an explicit included/total count.
  Cost and percent are separate optional valuations of that figure: each failing
  validation drops only itself. Costs sum only within one `pricingVersion`; percents
  combine summed numerators over one exact interval and are recomputed once, never added or
  averaged; each unit keeps its own coverage and a `conflict` flag. The root `pricing`
  table (with its `origin`: fetched, cached or built-in) is read-only metadata for the
  Digest Estimate basis; the board never opens its sources and never fetches prices itself.
  The selected Digest panel's Saved line uses the [decisions report](../../../../extensions/tmt-digest/contracts/digest-v1.md#delivery-report).
  On the same bounded labels reader, the configured Digest source is asked for
  settled counts only while the tab is visible. The reader keeps a separate
  result and retry deadline per window (60 s after success, 120 s after failure).
  Member selection projects held counts by UUID and starts no read. Missing
  evidence is unavailable, partial coverage is marked, and a failed refresh
  marks the last good counts stale.
  Details observation times use the shared relative-age wording plus local `HH:MM`;
  absent, zero, future or invalid instants show `unknown`, never a fabricated age.
  The Measure Digest table (`overview/summary.rs`) calls it over the visible roster, so
  its `(N of M)` agrees with the line's agent counts; the held scene is keyed by
  the Digest window and appends the shared `savings_caption` only when it fits whole.
  The Digest window (`App::digest_window`) changes only that supplier's argv (`--window 7d`);
  other sources keep their argv. Startup takes a pending view hint's window before the
  reader spawns, so the first read already uses it; the session loop publishes a later
  change once, coalesces wakes and discards an old-window result completed after it.
  Paint never computes savings from provider state or reconstructs a source window. Unsupported or
  malformed typed fields leave that projection unavailable without discarding valid
  generic labels. Null counts/timestamps remain null, and source observations are
  never replaced by retry time. A retained snapshot marks itself stale after a failed
  read and clears that mark on recovery. The reader sends `BoardEvent::Labels` only
  when the combined result changed, `App` replaces `labels` wholesale, and painters read
  it through `board/row_chips.rs`. Supplied text never depends on the clock;
  visible digest-policy countdowns use the frame clock registry owned by
  [board.md](board.md#frame-and-terminal). A `Refresh` handle (`Reader::refresher`) makes the thread read at once and restart its wait;
  the lane uses it after a successful digest change. Dropping the reader cancels the read in
  flight and joins the thread.
- TOK observations: `usage_report::Reader` is a separate cancellable thread beside
  labels. `App::usage_report_want` supplies the saved TOK range and the acquired
  roster's immutable UUID inventory while Digest is selected or Agents uses a
  non-hour range. One public `x flow --since W --bucket W` read aggregates traffic;
  batches of at most 32 identities read `consumption.history` for one exact
  selected-range aggregate and 24 hourly activity buckets. Digest additionally requests
  the selected 7d/30d daily series (1d reuses the hourly series); range, inventory and
  selected-series demand share the existing cancellation owner. Model shares use the
  aggregate's input plus output with an explicit unattributed remainder. The first
  successful history response supplies `throughMs`; every later aggregate and
  activity request of that refresh pins the same echoed cut, while `asOfMs`
  remains the actual admission time. Core's echoed window bounds own closed-window
  placement; Ops validates intervals and coverage without re-deriving Core's bucket
  resolution. The retained report is immutable and shared with display projections
  rather than copied. All calls share one 45 s deadline (within
  Core's 60 s pin age limit). A changed range or inventory cancels the in-flight
  process and starts the latest coalesced demand; identical demand leaves it
  running. Late changed-demand results are dropped. Reads repeat every 60 s,
  backing off to 5 min on failure.
  `BoardEvent::UsageReport` publishes held evidence and reconciles UUID sorting
  before input. `State` retains the latest good observation and exposes refresh
  failure separately; another range stays loading rather than reusing its totals.
  Missing hourly data keeps valid totals, with unknown activity and a warning.
  Paint/input start no commands. Drop cancels the in-flight process and joins.
- Squad enrichment: a squad tab publishes without its digest-policy read and reply-body
  reads. It applies the digest rows and bodies this worker already read (`Known`), so a
  reload never blinks them off. The first deferred job (`EnrichJob`) then makes one
  `digest.policy.show` read and the missing `requests.show` reads, and sends `Enriched`.
  `App::apply_enriched` sets digest exactly as read (a failed read removes it, as before)
  and fills only replies still without a body. It acts only on the shown, settled squad.
  A fully enriched view equals the former synchronous load; a body-read failure no
  longer fails the view.
- Tab attention: the refresh computes attention for the shown squad from its document and
  publishes that view first. The same worker then computes every other squad's attention from a
  roster-only document (one `rooms.roster` read each plus one `inbox` read shared by all, no `ls`).
  Previous tab attention stays visible until that generation's update arrives, and a newer switch
  preempts this lower-priority work. The cross-squad leads/all views read the rosters needed for
  their own rows before publication.
- HOME exchanges: after publishing HOME, `board::home_leads` reads one bounded
  `requests.list` originator results page and one bounded recipient-history page per
  distinct current lead UUID (50 items each). Shell tabs share the acquired
  workspace; changing the shell tab starts no second exchange scan.
  Inbox questions reuse the acquired `waitingOnYou` projection; acknowledged finals
  remain results. Ordering uses submission time for replies and preparation time for
  asks. The source projection orders questions first, oldest first; other exchanges
  follow, newest first. This is not a retained HOME audience cursor or mark source.
  Undated exchanges
  follow dated ones within each group; both use stable lead UUID/squad ties.
  Leads without any exchange follow both groups
  in name/squad/UUID order. Read, reconcile and replacement share this ordering.
  Truncated pages and read failures remain
  explicit evidence; no room scan or unbounded pagination fills gaps. Observations
  belong to the user's UUID and current lead occurrence, and share the refresh
  generation's cancellation. Preview text is sanitized separately from retained bodies.
  The same results page supplies workspace member reply metadata. Conversations
  and the full-reply reader schedule `requests.show` on the selected-read lane, a second
  worker thread with its own queue and cancellation generation. The shared API worker
  serves them after the current exchange, ahead of a refresh's queued background reads.
  Selection replacement cancels that lane between reads without cancelling or restarting
  base acquisition; explicit base preemption and shutdown cancel both lanes. `board::selected_conversation` gathers the selected
  conversation on this lane and publishes one projection. It acquires the public
  committed timeline first. Timeline inputs and replies own their inline bodies,
  including explicit unavailable observations; only independent incoming questions
  need `requests.show`. One bounded finals list supplies reply times and request source
  keys, joined to timeline replies by request ID; reply bodies remain the inline
  timeline bodies, never list previews. A reply absent from that list retains its
  inline body with an unknown age and no inferred source key. One bounded own-send metadata list retains held/queued sends,
  their Core delivery state and preview before a committed input exists; it does not
  hydrate prompt bodies or treat a preview as full text. A held timeline shares the existing page by `Arc` and compares
  by pointer, so a failed refresh or a new question does not hydrate covered bodies again.
  Older Core keeps bounded finals/sends lists and per-refresh request-document reuse,
  so its prompt and reply for one request never cause two shows. There is no per-body publication
  or growing-transcript render between reads; the existing Session keeps retained content
  while the refresh runs. The live selected-lane demand belongs to App so painters can
  show the shell spinner glyph on the conversation rule, only after `SPINNER_DELAY` and
  only while a source read holds retained content (it turns on the shared tick when
  `motion_allowed`, else holds `⠹`), without starting work or inventing a
  second in-flight flag. A snapshot re-reads the conversation's requests only when Core's
  change cursor moved or could not be read, or while a shown send is `batched` (its
  countdown is time-derived); the per-refresh pane-output read never shows the spinner.
  Older-answer demand shares this selected lane and its full-plan/cancellation fence;
  paging and latest-anchor reconciliation belong to
  [the conversation source owner](board-notebooks.md#replies-and-verification). With no prepared Session, one centred `Loading conversation…` mark
  registers the viewport for acquisition; no body preview or per-item placeholder is
  painted before the complete projection arrives. Retained source/render mappings stay
  together during the read, and publication uses the existing scroll/selection owner.
  Automatic snapshots retain the pending request until the next paint restores viewport
  admission and the existing full-plan comparison runs: an unchanged plan continues,
  while changed source, selection or sender starts a new revision. Explicit refresh clears
  the pending demand before its snapshot, so even an unchanged plan restarts.
  Compact details and frozen readers retain their individual
  source reads. The user/recipient/request/kind key and selection
  revision fence delivery; detail verifies both participants before displaying
  the retained body. `board::row_detail` rejects late bodies whose exact request
  or target is no longer active. A pending reader closes when its reply or
  membership disappears; an acquired frozen source can remain readable while
  annotation revalidates current authority. Shared Cron expansions and cached
  bodies are pruned against their current targets and keys.
- Priorities: full loads outrank deferred base and usage-only work; the selected
  response/status lane remains independent.

## Workspace startup

The board waits for the worker-acquired workspace snapshot. It never reads or
writes the retired version-1 `<dataRoot>/ops/cache/board` display format;
existing files are left untouched. In-memory acquired values and provider,
usage-history and back caches retain their independent owners. Paint/input
perform no I/O and loading data never grants recipient or action authority.

## Provider activity freshness

Core's public `session.activity` reaches the board only through the worker's
global `ls` read; room, usage and history reads never feed it. The workspace
snapshot keeps `read_at`, the instant that read returned, beside the activity
it carried. Two clocks stay separate: core's `sinceMs`/`lastActivityMs` say when
core admitted a transition (not a heartbeat), and `read_at` says how old the
board's copy is. A member's activity is stale when the roster observation is not
complete (a failed reload marks it stale at once) or when the read is older than
`activity::stale_after`, `max(refresh interval, 5 s) + 10 s`: 15 s by default and
with refresh off, 70 s for a 60 s interval. `OpsWorkspaceSnapshot::activity_stale`
is the one decision for STATE cells, counters and TEAM glyphs; the held scene
cache keys on it. Only a successful global read renews `read_at`; the change
cursor, labels and other reads never do, and refresh off is never turned on to
stay fresh. Stale never becomes idle. Painting a label or TEAM glyph records
`ClockSurface::ActivityStale` (the deadline) and `ActivityAge` (each shown age's
core time), so ages and the stale switch repaint from held values with no row
rescan, timer, subprocess or reader.

## E2E key trace

`TMT_OPS_TEST_KEY_TRACE` is test diagnostics, set only by the claude-channel
scenario to a fixture-owned file. The board reads it once at startup; unset,
empty or `0` stays off. It reuses the timing trace's private append-only sink
and failure handling. Records contain keys, input owner, action verb and selected
UUID before/after input, plus selection changes observed once around each board
event with its variant as the cause, and `Paint` or `ViewState` for frame or saved-view
reconciliation; no message-body, draft,
action-argument or query fields. The case includes the trace beside its captured
screen on failure, preserving its assertions and deadlines. This is not a user
feature or a selection policy.

Manual unread cache work shares the quiet action lane with saved views; its owner,
publication, capacity and effective-state rules are in
[Unread evidence](board-notebooks.md). It adds no worker, Core read or paint I/O.

## Load timing trace

`TMT_OPS_TIMING_TRACE` enables board-only diagnostic JSON Lines. Unset, empty or
`0` disables it. `1` appends to `tmt-ops/board/timing.jsonl` under the Ops cache
root (`$XDG_CACHE_HOME`, otherwise `~/.cache`). The default admits one writer at a
time and stops before exceeding 8 MiB. Move or remove the file with its writer
closed to start a new log. Any other value names an append-only regular file
without the default size cap. Trace files are created with mode 0600 and symlinks
are refused. A sink failure disables that trace without failing the board. One
failure line is reported on stderr after the board restores the terminal.
Disabled tracing performs no timing clock reads, record formatting, sink operations
or extra Core reads; the runtime opt-in requires one startup env check and branches.

Names below are stable for baseline comparisons, including #2125. Version 1 fields
are `version`, `pid`, `load_id`, `generation`, `tab`, `event`, `stage`, `duration_us`,
`elapsed_us`, `status` and `deferred_pending`. Times are monotonic microseconds;
`elapsed_us` starts at board entry before initial config/selection/terminal setup.
`status` is `ok`, `error` or `partial`; no error bodies, requests, receipts, notes or
row contents are recorded. `load_id` is process-local, increasing from 1;
startup uses 0 and null generation. Generation is the existing refresh fence.
A default-tab acquisition can have null `tab` on early stages; its total/milestone
records identify the resolved tab. `deferred_pending` on the total/milestone records
means existing enrichment, attention, history, cron or HOME exchanges remain scheduled.

| Event         | Stage names / boundary                                                                                             |
| ------------- | ------------------------------------------------------------------------------------------------------------------ |
| `stage`       | `startup.launch_scope`: cold launch name resolution before terminal admission; a reload skips argv resolution      |
| `stage`       | `startup.placeholder`: the placeholder frame, before configuration and workspace acquisition                       |
| `stage`       | `startup.Config::load`: initial config in `board::run`                                                             |
| `stage`       | `worker.caller`, `worker.Config::locate`: refresh-worker setup, overlapping terminal entry                         |
| `stage`       | `Squad::list`, `Config::load`, `load`: `board::refresh::load` acquisition and total                                |
| `stage`       | `observe::observe`, `observation.document`, `squad_view`: named squad acquisition (digest and bodies are deferred) |
| `stage`       | `snapshot_publish`: fresh event send                                                                               |
| `stage`       | `all_view`: complete HOME base acquisition/projection                                                              |
| `stage`       | `exit.<step>`: one board-exit step after the terminal is restored, listed below                                    |
| `first_frame` | `draw`: first successful terminal draw, including a loading screen                                                 |
| `fresh_board` | `draw`: first successful draw after an accepted current-tab snapshot                                               |

The exit steps run in this order: `exit.lane`, `exit.acknowledgments`, `exit.view_state`,
`exit.labels`, `exit.usage_reader`, `exit.clock`, `exit.worker` and `exit.core`. The last
one recorded before a slow exit names the step still running.

Stage durations include their called work and stop before trace serialization;
outer stages include enabled inner trace emission overhead. Failed Result stages
emit `error` before returning the original error. Digest enrichment remains best
effort, so its successful timing does not attest available digest evidence.
HOME uses its own roster projection; named-squad stage records are not synthesized
for it. Both milestones are emitted once per UI process, after the normal draw
returns successfully. Failed, cancelled, wrong-tab and retained/cache-only views
cannot produce `fresh_board`. A partial snapshot is explicitly labelled.
Freshness describes the base board; existing deferred reads are excluded, and
`deferred_pending` distinguishes it from a fully enriched view. These are UI-entry
measurements, excluding the shell/core extension dispatch before board entry.

Use one binary/profile, terminal size and starting data/cache per comparison, with
three fresh UI processes on HOME and a representative squad. Record rows, all runs
and ranges alongside stage durations; do not use timings as CI thresholds. The UI
starts an automatic cron clock. A safe copied-data measurement holds the copy's
`ops/cron/clock.lock` exclusive flock until UI exit, uses private roots and a private
tmux server, and disables executable providers/hooks in the copy. It must verify
no lease publication, sends or owned process leaks. Label copied-data measurements
and their presence/host-probe limitations. Compare with three live non-UI
`tmt ops sq ls --squad <name> --json` and `tmt ops sq ls --json` invocations, which
start no clock or sends; Core list reads retain their ordinary presence reconciliation.
Do not subtract unlike UI/list totals as an exact host-probe cost.

## Token window meter

The meter shows completed-request token totals for the visited squad. Input plus
output counts cached input once. Mixed providers sum reported token units, not
cost or text volume. `board::rate` owns evidence, `board::meter` presentation and
`App` the effective configured window.

- Acquisition: `board::rate::Input` captures roster UUIDs and public `resume`
  values before section shaping. On named/HOME entry, the existing cancellable
  worker publishes the usable roster before acquiring history. It batches
  `consumption.history` for at most 32 UUIDs per call, requesting a longest
  window capped at 1 h. The aggregate workspace requests that whole hour even
  when summary windows are shorter, for its independent chart controls; board
  meters retain at least one hour in their existing rings. An hour seed also
  requests one pinned ten-minute (120 buckets) slice on load, reconnect and
  activity-window changes; it replaces overlapping whole coarse slices at the same cut.
  The worker may reuse validated seeds
  only with the same successful core change cursor, closed five-second range
  and requested window; missing UUIDs are fetched, failures are not cached, and
  any unknown/changed cursor or time range discards reuse. This bounded worker
  cache does not replace interval freshness for panes or notebooks.
  Long chart ranges use the same reader and worker, requesting one retained
  window with exactly Range/Each buckets (at most 720 per UUID). That window
  closes on Core's five-minute boundary and validates its own resolution, retained
  start and availability; fine reporting does not suppress older evidence. Its
  pair cache is bounded to the current five-second source-refresh tick, successful
  cursor and identical UUID set; each entry additionally validates the closed
  retained boundary and interval/range. There is no historical paging contract
  or session-long page cache. Range
  changes and each new closed boundary submit a coalesced `HistoryJob` using the
  published workspace's inputs on the existing base worker. This demand does not
  reload roster/config, wait for a new snapshot, or cancel the selected lane.
  An already queued full reload takes priority and applies the newest demand to
  freshly acquired inputs. Jobs carry the base generation; admission also checks the displayed owner,
  current window and target observations. Leaving the Usage surface releases the
  demand through the same history owner. The Agents tab's visible quota requests a separate fixed four-hour window
  at five-minute resolution (48 buckets), independent of chart Each/Range. The
  quota cache remains independent of token interval/range pairs;
  inactive demand releases its corresponding cache. If a workspace is loading, the session
  retries a declined demand on the first loop after publication; non-loading views without
  eligible history sources are recorded as observed. Quota choice changes require no source
  read. No additional reader thread or persistent history store is created.
  A new generation reacquires history even when queued tab switches coalesce
  back to the previous name; ordinary same-generation reloads do not acquire it.
- Publication: the same worker serializes roster, history and a fresh public
  usage observation. History never replays the opening snapshot's older counters.
  One global `ls` supplies the post-history observation. Delivery checks
  cancellation, displayed owner, room UUID, settings and exact member UUIDs.
  Recent history survives a change to chart or quota demand. Each optional tier
  requires its own current demand. A failed
  observation preserves historical evidence with a gap; it cannot imply zero or
  continuous coverage. The usable roster remains interactive while usage updates.
- Seeding: closed deltas replace the authoritative recent region on re-entry,
  preserving older board observations in the same owner. The included `latest`
  driver/session/epoch/sequence and cumulative counters, rather than `throughMs`,
  anchor live subtraction. Shorter windows overlap and are never added again.
  Whole rollups crossing a shorter window boundary are excluded rather than
  prorated. Missing or failed acquisition means unavailable evidence, not zero,
  and cannot bridge current cumulative counters.
- Chart intervals: `rate::series` projects whole source records into the
  independent Range/Each choices documented in [board-home.md](board-home.md). Default
  is Each Auto / Range 1h; Auto resolves against the current plot width. The recent ring and a bounded retained tier (at most
  720 intervals per UUID) share one Rate owner; a chart selects one resolution and
  never adds overlapping fine/coarse totals. Long seeding does not resize the
  recent ring, alter configured meter windows or change the live counter baseline.
  A slice with Core's `byDriver` is attributed by it, so older history keeps its
  driver across restarts and gaps; one driver covering the slice is that driver, any
  other split keeps only its proven portions (retained views hold their own). Only a
  slice with no split (an older Core, or rows stored before the field) follows the
  newest counter's driver: that needs a matching fine watermark and a complete fine
  bridge from the closed retained boundary, then only the connected complete
  non-discontinuous suffix; unproven portions remain unknown. UUIDs contribute once,
  including when several squads hold the same identity. Input plus output counts
  cached input only once. Boundary-crossing source records are excluded and marked
  partial, never prorated. Only reported `coveredMs` contributes duration; live
  evidence counts cannot manufacture milliseconds. Unreported identities remain
  unknown; complete aggregate coverage requires every canonical identity and a
  complete roster. Count overflow retains exact detail where representable but
  never wraps or truncates a plot. Sampling/history updates invalidate the bounded
  semantic projection, including replacements in the same clock slot. The visible
  chart or open dropdown registers its five-second or five-minute range clock only when its
  admitted data or inspection changes with time; an unavailable idle summary
  does not wake, and a covered chart adds no clock. The single admitted scene
  paints background-space fills in color and full/half block glyphs in NO_COLOR,
  visible-window time ticks and a neutral selected-column marker. Paint and input perform no acquisition.
- Live sampling: a named-squad load carries public counters; idle reads use only
  `ls --room --json` for those UUIDs on separate 5–10 second deadlines, without
  providers, notes or staleness publication. Full loads take priority, but
  sampling keeps its own due time (`serve`): a reload of the same meter and
  interval leaves it unchanged, and an idle check runs a due sample before it
  decides to reload, so a team whose Core changes every second still samples;
  usage shares generation cancellation and shutdown ownership. `App` accepts counter
  receipts at the configured cadence and never treats cached tabs as fresh
  evidence. It retains meters for visited squads, pruned against visible/hidden
  tabs; leaving a tab closes continuity. Meter state is separate from folds/panes.
- Evidence: each reporting UUID owns a bounded ring of 5 s buckets sized by the
  longest configured window, up to 24 h. Receipt time advances monotonically from
  a UTC anchor. `Rate` validates cumulative input/output/cache-subset,
  driver/session/epoch and sequence/time order. A valid positive increment in a
  gap-free pair remains a lower bound even when either receipt is incomplete.
  Only a complete pair proves interval coverage and measured zero. Missing,
  invalid, explicit-gap, decrease, new-session or recovery evidence establishes a
  baseline without invented tokens. A fresh positive delta can set the existing
  Agents burn cue. Historical replay never sets it. Removing a roster UUID drops
  its history. Failed reads close continuity
  and mark gaps after two sampling periods. Provider `observedAtMs` is order
  evidence, not a heartbeat. Retained model attribution uses the current observed
  session model and is best effort.
- Configuration: team preset, global `[board.token_rate]` and per-squad keys layer
  through `config::TokenRate`; Team alone defaults on. `[board] tok` and per-squad
  `board.tok` select three distinct ascending whole m/h durations from 1m through
  24h, default 1m/5m/60m. Both layers validate even when masked. The config reader
  reports the winning setting path and preserves explicit column titles.
- HOME projection: global `board.tok` windows and the selected display window
  are acquired into HOME. Refresh restores that global choice independently of
  squad sampling overrides. Settings and compatible explicit `token-window`
  bindings cycle it even without a single-squad meter; `w` has no such default.
  `App::home_header_usage` joins only
  shown sampling squads from existing roster names and meter UUIDs, with no reads.
  It queries actual durations, so a shorter retained ring remains partial in a
  longer global window. Duplicate UUIDs count once per window: prefer more verified
  bucket evidence, then complete readings and longer spans; equal evidence keeps
  displayed squad order. The global longest-window total is the shared denominator
  for the top member and current-model shares. Missing readings contribute no
  tokens, increment unreported once, and make totals/shares partial; a measured
  zero stays numeric but has no share denominator. Current model attribution is
  best effort. The header painter consumes this typed projection only.
  `home::paint::usage` formats the global windows and shares, using shared model
  family names and grapheme-safe fitting. `view::render_frame` reserves one row
  below counts at the shared MD breakpoint (100) only when observations admit it,
  painted through Strip. The MD row keeps w2/w3 and the top member's share,
  labeled `share <window>:`. LG (140) adds w1, a comma-separated `models` group
  and `N member(s) without data`. The share window is stated once and the top
  member's model is not repeated. No readings means no usage row, including
  warmup; measured zero admits it without a share denominator. Narrow widths,
  disabled sampling and search with no shown sampling squads keep their height.
- Provider limits: `board::limits` owns typed account evidence and sampled history;
  `home::limits` and the shared quota projections paint held data. The existing
  HOME usage receipt reads `consumption.limits` on its background API lane alongside
  `ls`; account entries take precedence by driver and account key, including
  short-only reports. Session-only accounts remain available through `ls`.
  Only `API_INPUT_INVALID` latches the operation unsupported for this board lifetime
  and selects the legacy session/footer path. Other errors or malformed replies
  leave the prior held snapshot to age; the next receipt retries. Null accounts stay
  visible: `none_observed` is Waiting for the first session since setup, `expired`
  is Stale with no current window. Neither supplies a balance, rate or fabricated
  observation age, and retained history cannot override it.
  For drivers with no reported windows or account entry, the existing footer reader
  tries at most three active panes once a minute after new session usage, using
  `tmt check <name> --capture-only --lines 12 --json`; it never sends input.
  A reading is dated by its source timestamp, never the read time. Paint/input
  perform no acquisition and `ops limits --json` keeps its existing shape.
  Samples persist in `$XDG_CACHE_HOME/tmt-ops/limits/samples.json` (10-minute buckets, 8
  days, saved at most every 5 minutes), a disposable cache; `tmt ops limits --json` reads it
  without writing (the Remote owner browser read serves that document). The burn is the
  weekly percent left lost per hour over the 6 h before the newest sample inside
  the current cycle (a rise in percent left, or a reset time later by more than
  30 minutes, starts a new cycle) and needs 1 h of samples. A reading older than 2
  h, or whose week has already reset, is shown only as `no reading for <age>`.
  Only windows of about 7 days and 5 hours are shown, so the labels are exact.
  A provider is the driver ID, or the driver and `rateLimits.account.key` when Core names an
  account (#5274): `samples.json` keys it `driver.key` and keeps the newest label beside the history
  under `accounts`, a section written only once an account exists. Per driver the store keeps at most 8
  entries (the plain driver counts as one) and at most 8 drivers. A driver shows its accounts only when
  the standings (live listing plus kept history) hold two or more (`Claude · work`); the plain driver
  beside them is `Claude · unknown account` only while a live session names no account, and readings
  kept before accounts were named are never a row of their own (`tmt ops limits` omits them too). One
  account folds the plain history into itself and reads as the driver. A label change keeps the key and
  the history, and two keys never merge. `limits::several_accounts(snapshot)` is the one owner of
  "several": tokens go to the seat's latest account only for those drivers, so a driver's tokens and
  quota share rows. Digest spend stays per driver, so an account row shows none.
  `tmt ops limits --json` adds `account: {key, label}` to an entry only for a named account.
  These held estimates continue to serve Digest. Agents uses one selected
  window and the fixed two-hour API-backed projection described in
  [board-home.md](board-home.md#usage-and-verification); its four-hour quota tier
  shares Rate's verified suffix/bridge admission without replacing token history.
  Retained buckets carry optional limits; fine buckets never do. The shared typed
  parser rejects an invalid optional limit object without discarding token deltas.
  All admitted quota observations remain available for reset/drop guards, and
  repeated account evidence is deduplicated, never summed. Digest shows each
  reported weekly/short window with remaining-share fill, percent and reset;
  weekly held pace never supplies short-window pace. Positive
  balances below one percent retain one filled cell; known zero has none.
  `Updating limits…` precedes the first sample; no reported providers gives the
  rows back. Unknown/stale readings remain explicit rather than becoming zero.
  Quota row clicks and the Actions menu disclose source timestamps, reset and
  pace through the existing modal/scroll components, without a second source
  read or calculation. Only admitted quota rows and modal text contribute
  clock invalidation; reset and data replacement revoke old pointer geometry.
- Coverage: covered readings stay numeric, including measured zero. Known nonzero
  history deltas also remain numeric lower bounds without continuous coverage;
  zero without coverage stays unavailable. Partial coverage, windows longer than available evidence and unreported members prefix
  the known total with `~`. Unreported identities contribute no tokens. A baseline
  alone is not measured zero. Without usable interval evidence, the meter retains its active
  window label and `–`, plus one dim `no usage reported yet` line; member cells
  also show `–`. Built-in all/leads tabs omit the named-squad summary meter.
- Window selection: comma settings > Token window cycles configured windows;
  `token-window` remains bindable with no default key. Both paths post the label in
  the existing board notice, including without data or when the summary cannot fit. Whole hours use
  `h`, so 60m displays as 1h. These paths and clicks on the painted meter group
  persist the shared `board.token_rate.window` through the existing Config writer.
  Explicit squad overrides still win; failed writes leave the displayed window
  unchanged. Reload/reopen resolves config rather than a session precedence flag.
- Pointer presentation: the existing frame hit collection includes the meter group
  and individual bars. Moved events repaint only on target changes; leaving,
  keyboard operation, resize and modal input clear hover. The whole group uses
  selection background. A hovered bar uses text colour and replaces the fixed
  number/label slot with its total and bucket-end age (`now` below 1m, minutes below 1h, then hours).
  Readouts reuse the token formatter and already retained Rate evidence, with no
  acquisition in paint/input; absent evidence stays distinct from measured zero.
- Row projection: `App::project_usage` derives a board-only document from immutable
  public status using the accepted meters for model and three totals. Repeated
  section rows share one UUID history; changed values invalidate only existing
  grid/cell derivations. Retained views keep their owning values while another
  squad loads. TEAM and crew preset TOML own column placement/priorities;
  `ColumnSource` resolves `usage.w1`–`usage.w3` by window index. One-shot
  `ls` has no history: JSON keeps descriptors without usage values and text skips
  board-only columns. Policy changes start fresh observations. The default grid
  reserves a 20-cell TASK minimum. Sampling off hides usage tracks through
  `Rows.hidden_columns` while retaining MODEL. With sampling on, authored
  window-column priority ranks keep the active window longest: inactive windows
  step aside before PR, then model, then the active window. `Rows.select_window`
  reorders those ranks; App applies it and invalidates the grid immediately on
  selection, even when usage values are unchanged. Model width follows content
  up to 8 cells; paint has no meter-specific fitting branch.
- HOME: separate typed `View.home_rate` templates supply each squad roster. While
  HOME is open and any squad enables observation, one global public `ls --json`
  per sampling cycle is indexed once and joined into the same retained meters.
  Other tabs never schedule that read. Switching cancels the existing generation
  and closes continuity. `App::home_usage` exposes the current lead model,
  configured windows, raw lead/squad readings and the lead's share of the longest
  window (normally 1h). Missing stays absent; zero stays zero; partial flags
  propagate to share; a zero denominator has no share. Consumers format this
  projection without sampling or recomputing totals.
- HOME presentation: `home::counters` retains disposable digits keyed to the
  user, exact squad room/lead UUID or header roster, policy and window.
  It reuses `meter::Counter` easing; `App::home_usage` and `home_header_usage`
  remain raw evidence for aggregation, shares, top/model attribution and coverage.
  First usable evidence, unavailable transitions and reduced motion settle;
  owner/window changes get fresh digits. Tab handoff and failed HOME reads discard
  presentation. HOME painters supply admitted token cells after their existing
  column budget and scroll clipping. The header budgets each numeric cell from
  the accepted reading, right-aligning animated digits without moving later
  labels, shares, models or unreported text. A displayed value that cannot fit
  that admitted budget settles immediately; settled formatting stays unchanged.
  Covered composer cells and hidden body
  overlays stop their motion. The existing session tick/wait wakes only for
  changed fitted visible digits, with no public read, independent timer or
  renderer. Missing `–`, measured zero and `~` labels keep their meaning; hidden
  counters settle and re-enter without counting from stale digits.
- Presentation: cubic digits count for at most 600 ms at 250 ms frame spacing;
  retargeting starts from displayed digits, and window switches/reduced motion
  settle immediately. Eight bucket-aligned bars derive from the same rings: blank
  means no evidence, ▁ measured zero, and ▂–█ nonzero. A right-aligned
  number/unit/window/trend group reserves a fixed 24-cell readout slot when bars
  fit, accommodating both live totals and slice total/age without shifting. It
  drops the trend, then shortens the unit. It preserves the selected label by
  clipping lead/attention text when necessary; it hides only when the terminal
  cannot fit the compact meter itself. Its status row stays reserved while enabled
  so coverage transitions do not move member rows. The new unavailable-state
  text uses the admitted `tmt-tui` strip painter. Help explains completed-request
  window totals, best-effort/excluded/partial semantics, effective switch keys and
  cycle order, and the global/per-squad `tok` setting. The normal cached renderer and ratatui
  diff own output; meter-only ticks stay in the meter band. No parallel paint,
  worker, core dependency, provider-file read or Squad persistence is introduced.
