# Refresh worker and token meter

## Refresh worker

- `run/session.go` starts separate lanes for actions, reads and runs after
  [terminal admission](board.md#frame-and-terminal). `board_api.go` checks
  the required board operations before configuration. A missing operation
  yields `SQUAD_CORE_TOO_OLD` with upgrade guidance.
- `run/lane.go` executes each lane's jobs in order. A newer job in the
  same named slot replaces queued work, supersedes the running job between
  Core calls and suppresses its result. `run/loop.go` applies events on the
  board loop. Keep command execution out of paint and input.
- `Core.BoardReader` in `core.go` gives the serial read lane a lazy
  `tmt api --session` channel. `core_run_session.go` opens it through
  `invoke.StartLineChannel`. `go/internal/invoke/line_channel.go` bounds
  frames, stderr and deadlines and owns child cleanup. An exchange failure
  closes the channel without replaying the request. An ordinary API error
  retains it. Unconfirmed cleanup blocks further reads. Other Core handles
  use one-shot API calls. Shutdown joins the lanes and closes the reader
  before a foreground or reload handoff.
- `run/loop.go` requests explicit reloads and honours the refresh interval
  when enabled. `BoardSession.Reload` in `board_session.go` admits only one
  workspace load at a time. `loadBoardView` samples `changes.cursor` before
  loading the workspace. One `board.members` read supplies the roster,
  member references, token rates and limits. The applied view supplies the
  next interval and the cursor for subsequent reads. A failed load reports
  its error.
- `board_provider_forms.go` reads the forms with the workspace.
  `applyProviderForms` in `board_provider_answer.go` retains the last
  observation as stale if a read fails. Successful reads reconcile the
  open form, including when the new list is empty.
- Unread acknowledgments use the same ordered action lane, never the refresh or
  paint thread. It publishes one result for each bounded batch/page step and admits
  no second batch before the UI adopts it. Counts remain the held Core answers page;
  [the reply owner](board-notebooks.md#replies-and-verification) owns viewport admission,
  explicit Mark read and conflict/failure behavior.
- `digestReadJobs` in `board_digest_read.go` reads configured `[labels] sources`
  on the read lane. The sources share a five-second deadline for
  `tmt <name> status --json`. The job checks the window, config path, sources
  and pending writes before applying results. `applyDigestLabels` may retain
  a missing source's last good rows for up to 30 seconds in the same window.
  Stale rows cannot authorize a member change.
  `board_labels.go` validates version 1 and the member list, skips malformed
  rows and checks choices in `parseLabelChoose`. The same document supplies
  typed Digest status and optional savings. Missing, malformed or stale
  estimates stay unavailable. `summarizeSavings`
  deduplicates the requested roster UUIDs and sums compatible supplied token estimates,
  retaining their independent collection starts and an explicit included/total count.
  Cost and percent are separate optional valuations of that figure: each failing
  validation drops only itself. Costs sum only within one `pricingVersion`; percents
  combine summed numerators over one exact interval and are recomputed once, never added or
  averaged; each unit keeps its own coverage and a `conflict` flag. The root `pricing`
  table (with its `origin`: fetched, cached or built-in) is read-only metadata for the
  Digest Estimate basis; the board never opens its sources and never fetches prices itself.
  The selected Digest panel's Saved line uses the [decisions report](../../../../extensions/tmt-digest/contracts/digest-v1.md#delivery-report).
  `BoardSession.ReadJobs` schedules `settlementJob` in `board_digest_read.go`
  on Activity with Flow closed, the Digest source configured and the Digest
  chart shown. It keeps separate reports by window and
  schedules the next ordinary report one minute after a result, including
  a failed read.
  Member selection projects held counts by UUID and starts no read. Missing
  evidence is unavailable, partial coverage is marked, and a failed refresh
  marks the last good counts stale.
  Details observation times use the shared relative-age wording plus local `HH:MM`;
  absent, zero, future or invalid instants show `unknown`, never a fabricated age.
  `overviewSummary` in `board_summary.go` passes visible roster identities
  to `digestSavings` in `board_savings.go`, keeping coverage aligned with
  the summary's member counts.
  The global chart range selects the matching Digest supplier window when supported.
  Other sources keep their argv. Results for a different window cannot supply savings.
  Paint never computes savings from provider state or reconstructs a source window. Unsupported or
  malformed typed fields leave that projection unavailable without discarding valid
  generic labels. Null counts/timestamps remain null, and source observations are
  never replaced by retry time. A retained snapshot marks itself stale after a failed
  read and clears that mark on recovery. `board_row_chips.go` projects
  the held labels. Supplied text never depends on the clock. Visible
  digest-policy countdowns use the [frame clock](board.md#frame-and-terminal).
  `writeDigest` in `board_digest_actions.go` marks another read due when
  the write returns.
- TOK observations follow the [global chart range](#global-chart-range).
- `board_home_leads.go` reads bounded `requests.list` results and answers
  for the current originator. It keeps recipient-specific history and
  exact message reads separate. A preview never substitutes for a full body.
- `selectedJob` in `board_selected_conversation.go` uses a named slot on
  the read lane. It checks both the selection revision and the current
  conversation plan before applying the projection. `snapshotApplied`
  keeps an outstanding request and marks pane output for refresh because
  it can grow without moving the request cursor. The committed timeline
  owns its input and reply bodies, including unavailable observations.
  `observeCursor` in `board_row_detail.go` marks sent history stale if the
  cursor moved, was unavailable or a displayed send is batched. See the
  [conversation source owner](board-notebooks.md#replies-and-verification)
  for viewport admission, paging and source identity.
  Compact details and frozen readers retain their individual
  source reads. The user/recipient/request/kind key and selection
  revision fence delivery; detail verifies both participants before displaying
  the retained body. `board_row_detail.go` rejects late bodies whose exact request
  or target is no longer active. A pending reader closes when its reply or
  membership disappears; an acquired frozen source can remain readable while
  annotation revalidates current authority. Shared Cron expansions and cached
  bodies are pruned against their current targets and keys.

## Workspace startup

The board waits for the worker-acquired workspace snapshot. It never reads or
writes the retired version-1 `<dataRoot>/ops/cache/board` display format;
existing files are left untouched. In-memory acquired values and provider,
usage-history and back caches retain their independent owners. Paint/input
perform no I/O and loading data never grants recipient or action authority.

## Provider activity freshness

The worker reads Core's public `session.activity` through `board.members`
on the board API session. Room, usage and history reads never supply it.
The workspace snapshot keeps `read_at`, the instant that read returned,
beside the activity it carried. Two clocks stay separate: core's `sinceMs`/`lastActivityMs` say when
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

`board_trace.go` records version 1 events with the pid and elapsed
microseconds since board entry. `run/session.go` records `startup.launch_scope`,
`startup.placeholder`, `startup.board_api` and `startup.Config::load`.
`BoardTrace.Reload` measures acquisition on the read lane and records `load`
when the result is applied. It reports an error if the view did not change.
For a nonzero load ID, `generation` equals that ID. `deferred_pending` is
always false and cannot establish that all follow-up reads completed.

`Drawn` records `first_frame` after the first draw and `fresh_board` once
the view exists and loading has ended. These measurements exclude extension
dispatch before board entry. The `loop` event separates full draws and pulses.
On normal exit the lane and clock stages precede terminal restoration,
then `exit.view_state` and `exit.acknowledgments` follow.

Use one binary/profile, terminal size and starting data/cache per comparison, with
three fresh UI processes on HOME and a representative squad. Record rows, all runs
and ranges alongside stage durations; do not use timings as CI thresholds. The UI
asks Core for its background clock: set `service.mode manual` in the copy and stop
the copy's clock first. A safe copied-data measurement holds the copy's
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
cost or text volume. `board_rate.go` owns counter evidence. `board_meter.go`
seeds and samples the meter and selects its window.

- Acquisition: `rateInput` in `board_rate.go` captures roster UUIDs and public `resume`
  values before section shaping. On named/HOME entry, the existing cancellable
  worker publishes the usable roster before acquiring history. It batches
  `consumption.history` for at most 16 UUIDs per call, requesting a longest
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
  Long chart ranges share the retained series described in
  [Global chart range](#global-chart-range). The Agents tab's visible quota requests a separate fixed four-hour window
  at five-minute resolution (48 buckets), independent of chart Each/Range. The
  quota cache remains independent of token interval/range pairs;
  inactive demand releases its corresponding cache. If a workspace is loading, the session
  retries a declined demand on the first loop after publication; non-loading views without
  eligible history sources are recorded as observed. Quota choice changes require no source
  read. No additional reader thread or persistent history store is created.
  A new generation reacquires history even when queued tab switches coalesce
  back to the previous name; ordinary same-generation reloads do not acquire it.
  One exception: a live counter accepted after the member's history cut that the
  meter cannot compare with an earlier one (an agent's first counter, a new session)
  has its tokens only in Core. The board then reads history once, after that
  five-second slot closes, so an open board agrees with a new one.
- Publication: the same worker serializes roster, history and a fresh public
  usage observation. History never replays the opening snapshot's older counters.
  The member listing comes from `board.members`. Delivery checks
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
- Chart intervals: `projectSeries` projects whole source records into the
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
  a UTC anchor. `boardRate` validates cumulative input/output/cache-subset,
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
  through `Config.TokenRate`; Team alone defaults on. `[board] tok` and per-squad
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
- Provider limits: `board_limits*.go` owns typed account evidence and sampled history;
  `board_quota.go` and the shared quota projections paint held data. The existing
  HOME usage receipt reads `consumption.limits` on its background API lane alongside
  `board.members`. Account entries take precedence by driver and account key,
  including short-only reports. Session-only accounts come from `board.members`.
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
- Settings → Range and the bindable `token-window` action (no default key) open
  the same global picker for `board.live_window`. The summary configuration
  `board.token_rate.window` is separate and preserves explicit squad overrides.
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
  `Rows.HiddenColumns` while retaining MODEL. With sampling on, authored
  window-column priority ranks keep the active window longest: inactive windows
  step aside before PR, then model, then the active window. `Rows.select_window`
  reorders those ranks; App applies it and invalidates the grid immediately on
  selection, even when usage values are unchanged. Model width follows content
  up to 8 cells; paint has no meter-specific fitting branch.
- `loadHome` in `board_home_load.go` indexes the `board.members` response
  by identity and builds a `rateView` for each squad. It counts a member
  of multiple squads once in the live view. Switching cancels the existing generation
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
  cycle order, and the global/per-squad `tok` setting. `run/board_output.go`
  skips equal rows and calls `tui.AppendDiff` in `go/internal/tui/frame_writer.go`
  for changed rows. Meter updates share the board's output path.

## Global chart range

The board projects one `chart.selection.rangeMinutes` across all tabs and
persists it through the Config writer as `board.live_window`. Named views
keep the Usage bar interval. Legacy range and Digest hints cannot override
the shared selection. Quota periods stay independent.

Through 1h, project token activity from the held five-second ring. For longer
ranges the read lane requests `consumption.history` in batches of at most 32
identities with one pinned cut, at most 720 buckets each and a shared four-second
deadline. Only matching roster and window answers apply. Group whole intervals
for Usage, member and squad trends, Measure and Activity. Digest savings require
the corresponding 1d, 7d or 30d answer.

Flow requests an explicit `board.flow` window on the read lane. Count only
talk and reply even when the coarse answer includes result and ack. Mark
ranges above 1h as rounded to UTC half-hours. Live and History reorder the same
routes. A new selection discards previous counts and flight baselines.
