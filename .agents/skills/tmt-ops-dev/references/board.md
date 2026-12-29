# Board frame, rows and interaction

The [developer SKILL](../SKILL.md#board-surface-ownership) owns the surface map and
extension invariants. [Full-screen interaction](../../../../design/cli-style.md#full-screen-interaction)
owns interaction and appearance rules; the [TUI reference](../../tmt-tui/references/pipeline-and-components.md)
owns admission, geometry, painting and shared components. The shipped Squad skill owns
[board controls](../../../../go/internal/ops/guides/tmt-ops/references/appearance.md#board-appearance)
and [row configuration](../../../../go/internal/ops/guides/tmt-ops/references/layout.md#columns-and-row-lines).

Surface references: [HOME](board-home.md), [notebooks/detail/replies](board-notebooks.md)
and [cron](board-cron.md). Acquisition belongs to [refresh-and-meter.md](refresh-and-meter.md);
configuration and effects belong to [config-and-effects.md](config-and-effects.md).

## Frame and terminal

`board_session.go` admits the launch scope before terminal entry. A valid
reload handoff carries its scope across exec without resolving the original
names again. `run/session.go` owns raw mode, the alternate screen, mouse and
focus reporting, bracketed paste and deferred terminal restoration. It paints
the placeholder before checking `RequireBoardAPI` and configuring the board.
Outside tmux it queries keyboard support on entry. `run/keyboard.go` handles
the negotiated mode. Suspension restores the terminal and re-enters with the
same keyboard mode without querying the active input reader.

`run/loop.go` renews mouse reporting on resize, resume, focus gain, overlay
close and periodic refresh. A custom tmux root `WheelUpPane` binding can still
send wheel-up to copy mode. `probeWheel` in `board_workspace_actions.go` reads
the binding on the invoker socket and can suggest the shipped skill's “tmux
wheel” fix when neither `alternate_on` nor `mouse_any_flag` guards copy mode.
`run/board_output.go` writes changed cells and places or hides the caret.
The admitted board shows its notices in the App footer rather than writing untracked
stderr cells. CLI invocations retain their once-per-invocation warning stream.

`renderFrame` in `board_view.go` resets frame-local hits, input placement
and clock observations before dispatching painters. `board_body.go` computes
Agents geometry and `board_tree_paint.go` renders the workspace.
`board_clock.go` tracks when the displayed time-dependent content needs
another paint.

`run/loop.go` selects between input batches, worker events, signals and
clock wakes. It preserves input order while grouping plain text and paste
in a focused editor or search field (up to 1,024 events per batch). A wheel
burst can include pointer moves, up to 64 events total. The next incompatible
input stays pending so the current frame can publish its hit areas.

Workspace tree/detail and conversation chrome use shared Strip/Scrolls.
`pane_chrome` projects App focus into a frame on all four sides: the focused pane has heavy lines
(`┏━┓ ┃ ┗━┛`; ASCII `+=+ # +=+`) in the bright `text` role and a bold `▸ ` title (`> ` with the
board's ASCII glyph switch); other panes have light dim lines (`┌─┐ │ └─┘`) and a `muted` title.
Content keeps full contrast. Panes under six rows keep only the top rule, and the Activity tab
leaves the divider column between two framed panes blank (the drag handle stays). The Agents tab
has no boxes: `pane_chrome::mark_focused_rule` makes the focused column's control rule heavy and
bright with a leading bold `▸`, and its `▸` counts as part of the rule for the resize hit.
The Agents list is a squad tree without filter chips or pins. `T`, `M` and `C`
open Talk, Measure and the selected member's Checklist. In a chat editor with a
Checklist target, Ctrl+L opens Checklist without losing the draft or caret; Esc
returns to the editor. The strip and input hint name Ctrl+L only for that target.
On a member, `l` opens the label studio (`board_label_studio.go`), the one dialog for
assigning, adding, changing, ordering, deleting and resetting labels. Clicking a
painted label opens it too. No label action applies to squad, pool or terminal rows.
A retained list selection keeps its cursor but loses the active highlight
and dims while content has focus. App's effective table owns Tab/backtab pane
switching; text and modal owners handle their raw events first. The same
workspace Placement feeds paint and frame-title pointer focus; invalidation
revokes its authority until a new paint. A plain left click focuses the pane under the pointer, including its title
rule: history gives the reader focus, the input places the caret, and the Talk/Measure chips (the
conversation's title rule) keep the focus in the conversation, while a click on the list or its
strips focuses the list. A drag still selects, and no click sends or changes the recipient. Conversation reserves its WP1 composer
band before insetting the response; the shared title replaces its former header
row and is the single stacked separator. Header actions retain complete-visibility
and UUID/scope guards over painted coordinates. Conversation and inline input
retain their WP1 owner and opaque covered-hit mask. Review/Result uses a
square shared modal. Incidental frame cells remain Dim; receiving focus and
selection stay distinct. Frozen row/HOME provenance and decoded fixture approval
are owned by the verification reference.

`board_new_member.go` and `board_member_edit.go` handle New member and Edit.
`board_host_launch.go` loads public templates and Config, prepares host argv
and reads `drivers.models` for suggestions. `launch.go` validates and fills
templates. `board_hosts.go` shares the bounded `tmt host ls --json` read
between Settings → Hosts and New member. A missing status leaves the host
unknown. The form opens on the template read. An independent job fills in
titles and sessions without changing the draft. A session placeholder offers
a picker except on Herdr and the built-in host. Create rechecks external
hosts and refuses a known stopped server. In Rex, `z` sends ordinary
`tmt focus` for a Rex member. Other hosts use the standalone board's
terminal view when available and the conversation otherwise. Core owns
caller verification and refuses a target in another session.
`board_new_member_jobs.go` reloads
the inputs and rechecks the executable and frozen argv before launch.
Host selection starts on `templates`'
`callerHost` when eligible (only `null` means the built-in host), else the first eligible host;
without the key (an older Core, or ambiguous locators) it keeps the first eligible host. Input/paint never reads
Core or locks Config. New member observes a new bound UUID before joining the frozen
room; a failed join reports/selects that Pool member with a repair command.

In Agents, the `rename` action opens Edit for a member. The squad's `manage`
menu offers Rename squad. Edit in `board_member_edit.go` shares the controller
generation and ordered lane with New member. Shared `DialogState`
and current `DialogHits` own field/button navigation and admission; the parent
choice-list owner serves agent fields and After presets. Host and Session are
fixed. A plan over held observations supplies both the changed-only Runs text
and Save. No-op plans dispatch nothing. Viewer/selection drift offers only Cancel and Discard; no Save remains. A kept
draft stays with its original target, accessible for Discard even when that row
disappeared. Long review and notice lines wrap within the Dialog; overflow shows
the shared scroll position. A surface too short to edit shows Enlarge to edit
and admits no Save. Pending work can hide, never cancel or replay.

Save preflights the held Config bytes, exact identity and room revisions,
public runtime/session/container observation, recorded launch settings and host
argv before effects. Each existing writer keeps its own final CAS. Confirmed
steps advance only their own expected name/revision; failure or uncertainty
stops later steps with separate Applied, Not applied, Unknown and Not run
results. Member rename precedes the selected membership move, then one
restart; squad rename precedes the existing idle-alert writer, with visibility
last through the existing preference publisher. Other memberships remain;
Common pool is a leave choice only for one membership. Source timers retain
the membership service's pause/recovery rules.

A changed AI tool, model, effort or context is one public `tmt restart` for the member,
after the name and squad steps; Save closes the form on admission. `board_member_operation.go`
owns the row text, detail line and next key of a [member operation](../../../../contracts/identity-status-v1.md#member-operation),
drawn from the inventory alone, so every board shows the same. A restart that Core refuses at
once records no operation: `board_restart_refused.go` shows its message and `error.suggestion`
in Edit's result dialog, one for all refused members. Where that would take keys from something
else, a notice names the member and its row keeps the refusal until Edit's key reads it. Edit reads the recorded
settings and remembered drivers through the public `resume --show`; the last observed model
is separate. Same-tool unchanged values are not sent, and a tool change starts from that
tool's own defaults. `board_restart_batch.go` restarts several members of a squad in the
Resume offline dialog's layout, and closes on confirm. A working member waits for its turn
to end; Actions offers Restart now and Cancel restart. A member's Actions also has Restart…,
which opens Edit, or Resume and New conversation for an agent that ended (`startChoices`). The `switch-tool` action (`S` on a
member) opens the same form on AI tool; squad `S` remains Show squad.

Measure's Observed values control and named action reuse the existing full
monitor projection and scroll reader; they add no metric acquisition. The `rename` action opens the Edit form with Name focused and its caret at the end. Enter on Name submits through the same writer only for a name-only plan; with other kept changes it focuses Save for explicit review. The hint says Enter rename or Enter next, and Esc keeps the draft. Member session has no default key; it remains in Actions and Help, with authored bindings supported.

`board/member_session` owns the selected member's public host/session projection and
Session dialog. It reuses the global identity inventory and typed activity. The target
and resume-relevant observations fence a held confirmation; activity is read live
from the current snapshot and does not invalidate it. Its bounded
`resume --show -- UUID` read runs on the ordered action lane (that command already
emits JSON and rejects `--json`). A remembered full-driver session is described as
checked on launch, never promised resumable. Missing, stale, basic or failed evidence
stays unavailable. Core's nullable `session.unbound` is part of the frozen evidence:
only explicit true paints `! unbound` and the explanation; missing activity, missing
fields and null do not infer it. Flat/tree rows share that projection. The unbound
dialog previews the exact UUID command and offers only **Copy command**, with the muted hint
**Run it in the agent's pane**; no foreground handoff is available for that observation.
Only the unbound dialog uses intrinsic height; the surface retains its position count.
Existing memory/read guards still apply. Host / Session drops whole before other Agents tracks.
Resume/Move review freezes the UUID and observed session. A changed selection or
observation invalidates it; confirmation requires fully painted review text and choices.
`ShellLine` in `launch.go` joins words using `ShellWord` for POSIX quoting.
`board_member_session.go` uses it for the displayed command and copy.
`DisplayExecutable` shortens the selected path to `tmt` only when the first
executable `tmt` on PATH matches it. A confirmed
handoff refuses named drafts or pending effects; the board restores its terminal and
stops workers before execing the public CLI with inherited stdio in this pane. Core
alone revalidates and owns launch/move/refusal; no detached Run or new pane is used.

`board/recovery` owns the saved-snapshot modal's selection, private public-JSON
projections, read coalescing, exact digest/mode confirmation and retained reports.
Automatic rows use the published generation selector as their stable identity and
pin preview/restore to that selector; only the first automatic entry is Latest.
Older automatic entries show local capture time and age. Save latest retains
Core's newest published capture, independently of the selected preview.
Core's public workspace commands own capture, storage, live checks and effects.
Restore team reads the combined plan even with an empty local inventory.
Host choices come from that plan. Herdr is in-place only pending move tests.
Confirmation sends the same host and opaque plan digest. A changed plan requires
another review. Plan reads and restores run beside the action lane.
Esc drops a pending plan read. A read uses the normal Core timeout.
Core bounds individual starts, with no team deadline. Restore keeps completed
nonzero JSON for partial reports.
The App's effective table admits snapshot actions only in Agents list focus,
after Config binding precedence. Its modal router consumes close, and frame
invalidation revokes pointer/confirmation geometry. Reload waits for an open view,
pending work or retained Unknown report.

## Reload in place

`reloadWatch` in `board_reload.go` checks at most once a second for a replaced
launcher or a `ui --reload-all` request newer than board startup. A missing
or non-runnable launcher cannot trigger a restart. `BoardSession.ReloadDue`
in `board_session.go` waits for a second of idle time and checks `reloadBlocked`
before capturing session state.

`ReloadDue` then stops the input reader (`run/input.go`): what is typed from now on
stays in the terminal for the next process. Input that was read but not handled ends
that attempt. It saves a private `reload/resume-<pid>.json` under the Ops cache; Talk
drafts that cannot be saved hold the reload. After worker shutdown
`BoardSession.Restart` execs the launcher, or a member's command after a jump. Nothing that
fails while the board ends may stop it: `UI` reports a lost read mark or an unconfirmed
worker end only when `Restart` returns. The terminal stays in raw mode over the
exec, and the snapshot carries its modes from before the board, which the last board
restores. The exec is tried again for ten seconds, because a second upgrade can be
under way. After that the modes are restored, unread input is dropped, and
`SQUAD_RELOAD_FAILED` names the snapshot when it has drafts; else the snapshot is removed.
`reloadWatch.judge` finds an older program by the missing name of the newest snapshot
field. Drafts and an open terminal then hold the reload, and the terminal gets its first
modes back before the exec. Update `carriedField` with each new field.
`board_resume.go` checks the snapshot's size, version, pid and freshness
on one-time admission. `restorePending` restores controls, shell tab, tree
expansion, focus, follow mode and scroll offsets once the view is loaded.
It restores the selected target only if the roster still contains it.
`typingCarried` in `board_carry_typing.go` names the terminal with the keys, or says
that it has something only this process knows. `restoreTyping` opens it again and
gives it what was typed meanwhile, or says that it did not come back.
The snapshot carries session state, never durable preferences.

## Source rows and workspace identity

- `Rows.CoveredTracks` in `rows.go` accounts for authored positions, including
  empty cells and spans. Uncovered columns remain value sources. For text
  `ls`, `status.go` sizes tracks with `clistyle.SolveGrid` in
  `go/internal/clistyle/grid.go`. Keep list sizing separate from workspace geometry.
- Offline layout admission uses the registered source grammar. Its binding tests
  verify acquired source values, stable identity admission and refusal of missing
  members without retaining the retired row painter, Grid or projected scene
  adapter. The workspace paints admitted row text from its acquired snapshot.
- `display_rows::project` supplies the independent document order to text `ls`:
  lead first, then authored sections, preserving repeats. `each_row` includes the
  lead in source waiting, staleness, usage and color projections. `RowOrigin::Lead`
  carries no section binding, and public JSON keeps it outside `sections`.
  The retired UI-only member rule/count is absent; workspace tree rows and counts
  derive from the acquired UUID roster instead of this document projection.
- `workspace::render::tree` projects viewport UUID targets through `tree_row`.
  `workspace::columns` owns fixed tracks and whole optional-column removal;
  The saved TOK range is visible with STATE, the HELD count and a local lead marker when
  they fit; `Marks::tokens` paints the TOK heading as three controls with their own strip hits in
  the tree and flat headers: the window word (`Choice::TokRange`), the unit word
  (`Choice::TokUnit`, the same switch as the row figures' `Choice::TokMoney`) and, in the flat
  header only, the sort mark cell before the unit word. `header_sort` owns the header controls:
  `Header` maps a sortable word to the saved `Order` a click asks for, `Control` names a
  clickable part, `Marks` draws the order/hover marks, and `Row` paints the flat header cell by
  cell; the hits join `workspace_strip_hits` through `App::control_choice`, and
  `App::header_hover` follows the pointer over any of them. Connectors follow filtered siblings. Selection fills the whole row
  at normal weight, including when the conversation has focus; attention belongs
  to state glyphs. `agents_focus` owns selected member/squad projection through
  shared identity/stat/usage/timer/exchange/input components. HELD uses the same Digest
  status observation as Activity. The selected recipient's unclaimed checklist and live
  receiving provenance are read on the action lane. Single send reuses Core's send-now
  path. Send all marks the batch due and offers one ordinary Digest flush. Digest choices,
  HELD cells and Talk timer counts publish only complete clipped current-frame hits. Unknown readings,
  membership and timer totals remain distinct from observed zero. The
  [workspace surface](board-home.md#shell-geometry-and-input) owns its layout.

- `digest_dashboard::allowance` paints the summary's allowance tile from `limits::allowance`
  (pure: rates per span from the sampled weekly history and the outcome of each rate at the
  reset; a row shows the worst); `Standing::rates` is computed when sampled, projections at
  paint from the clock, so no timer or read runs. The TOKENS line sums the Digest usage
  report's hourly seat cells per provider (`Rate::current_driver_of` names a seat's driver;
  incomplete or stale series leave the provider out) and calibrates on `Rates` hours24, so it
  adds no read or demand. `allowance::Scroll` records the painted area and hidden rows; the
  wheel over the tile moves its offset, clamped at paint.
- `digest_dashboard` owns a fixed range summary, TOK-ranked UUID table with a
  read-only `DigestAll` aggregate, and selection details. The same row projection
  owns paint and input order. Its session cache retains canonical admitted/ranked
  facts across cursor, focus and viewport changes. Workspace snapshot/preferences
  reconciliation clears it; query/scope/range changes and immutable usage receipts
  replace it. Explicit alternate memberships retain their scoped projection;
  supplier text, freshness and current-frame hits remain live. Whole optional tracks yield before numeric values
  truncate. Activity retains 24 one-hour cells; narrow details show that strip
  when it cannot fit in the table. The unit-aware savings caption and its
  number/money formatters live in `board::savings`, shared by Agents, Conversation,
  Overview and this tab; `digest_dashboard` keeps only its own details, and
  `overview` imports it only in tests. `exchange_matrix` is a reusable content-free
  painter: top five ranked identities with the selection retained, sender rows,
  recipient columns, talk/reply counts only, self/known-none/unknown distinct.
  `Options` sets the limit (Digest five, Measure six) and an optional `sum` column;
  `by_traffic` ranks by sent plus received, then name, then id. Measure's `exchanges`
  section registers `Choice::ExchangeCell` strip hits and `usage_report_want` asks for
  the report while Measure shows, so the matrix has traffic at the default range.
  Hosts keep navigation and effects. Ops quantizes six levels; shared
  `screen::neutral_ramp` supplies neutral endpoint interpolation, contrasting ink,
  ANSI greys and no-fill NO_COLOR. No new role or theme setting is introduced.

- `Look.selectedWords` in `board_tree_row.go` adjusts selection ink when
  a selection background exists. `renderFrame` passes the protected ink
  rectangles unless a modal covers the board. Muted and dim words become
  text-coloured, as do accent, link, unread and state colours except on
  single glyphs in `selectionMarks`. Reversed cells keep their own styling.

- `board::row_detail` owns the typed entity fields/reply projection and shared
  renderer used by Timers detail and the response reader. Labels/gutter, bounded
  fields and Markdown previews share wrapping and roles; current workspace
  response placement belongs to `conversation`, not inline member expansions.
  The retired inline row overflow click targets and their frame cache are removed.
  Full bodies arrive through the cancellable worker/request cache, fenced by exact
  sender/recipient/request. A compatible `view-reply` action opens the shared
  read-only modal/ScrollState reader. Exact note attachments revalidate
  the request and raw body before producing an effect; literal rendered-text
  selection and chat quote chips have no source authority; reading alone sends
  and acknowledges nothing.
- Row composer and footer: member messages have one recipient and no Tab mode
  cycle. `send::chat` consumes Core's `canPassthrough` on the ordered worker;
  a person's eligible chat uses `dispatch.create` passthrough without a room or
  Ops preamble. Missing/unavailable capability or a non-person sender uses a
  request with the existing framing and a composer explanation. Capture is not
  eligibility. The same dispatch intent owns frozen mode, UUIDs and recovery;
  a send-time refusal retains the draft, and uncertainty never starts a second
  send. Core alone settles the oldest open question after direct delivery.
  Notes and Status are explicit independent actions; `update-status` in Actions
  opens the existing form through `start_status`, with no new default key.
  `attach_row` retains the
  UUID draft owner; refresh does not bind the editor to a draft-start request.
  Workspace dispatch, help and footer resolve the same Config key table. Active
  text, search and completion keep their input; non-typing panes and overlays
  accept effective destination actions after the overlay's own back path closes it.
  Esc closes one level and stays at the base list; it is not bindable. Default `q`
  quits the board body, backs out of an overlay and types in an active editor.
  Right-click on a fresh visible Agents row selects that typed row and opens the
  existing Actions menu; loading, overlays and invalidated frame hits cannot use it.
  In list focus, the keyboard path remains Settings (default comma), then Actions; no direct default
  menu key is added. Member `m` lifts its roster appearance for display-only ordering
  and nesting. Actions → Move to squad keeps the guarded membership operation.
  ↑↓ step through the groups in list order (`movingTargets`) and stop at both ends.
  Ops stores placement by squad UUID (or Common pool) and member UUID in its
  versioned `member-placement.json` under the Ops state root. The base roster
  supplies authority. No read deletes a saved place: a member whose parent is not
  shown appears under its nearest visible ancestor until the parent is back, and only
  an explicit leave or move removes that member's place. The action lane writes the
  document and the tree paints the saved order or the lift's draft.
  Footer fitting follows `view::footer::hints` below.
  Opaque modals hide the base hints;
  notices/error precedence remains with the existing frame owner. Theme and Range
  reuse their existing Config writers, while Auto/Side/Stack writes
  only workspace preferences. Reading, preview or cancelling sends nothing.

## Composition, folds and scrolling

`workspace::render` places the tree and conversation/detail from Auto/Side/Stack
preferences and actual minimum usable sizes. Squad expansion is keyed by room
UUID, not a per-tab pane fold. Retired factory/pane/tab settings remain authored
configuration with located migration notices; they do not create a legacy UI.
Config bindings and direct source/menu actions share that retirement admission,
so an action cannot reopen the old surface or implicitly redirect to a lead.
The independent split/markup readers remain separately tested for CLI projection
and offline authoring contracts. The old grid/boxed-list painters, width/model
carry cache and duplicated renderer timing harness are removed; workspace
performance measurements use the actual App/render/buffer-diff path.
The former factory-pane composition/cache is removed with its frame route;
CLI factory-value tests do not invoke interactive geometry.
The factory-view picker, worker opening/save effects and overlay state are also
removed. Workspace Settings offers Layout, Theme and Range.
Closing its menu restores the same selected target and Reader focus. Independent
Config setting admission/save/reset does not expose a factory-view picker.
Pane title-fold hit maps and per-tab fold overrides are removed; current clipped
workspace controls and response viewport owners alone publish pointer authority.

`board::scroll::Scrolls` owns pane offsets, clamping, viewport reservation and
pointer areas. Tree starts, reveal and clipped hits share that viewport. Following
reveals the selected visual range or its first line when taller than the viewport;
paging uses visual lines. Review/Result's shared ScrollState owns its read region.
Resize/model replacement invalidates controls before another action can use them.

`board::discovery` owns explicit
Intro/Scan/candidate/detail/form/confirmation/result presentation. Config
supplies the Agents-list-only `discover-agents` default `s`; dispatch,
footer/help/menu and the empty-pool action use the effective table. Only public
`discover` precedes confirmation; known UUID examples reuse acquired/verified
evidence, with explicit UUID input for other identities. The scan leaves host
selection to Core, except for the exact inherited tmux socket in a no-pane
popup. Host agent names and Herdr approval hints are inert display. The
existing ordered lane owns finite Scan/guarded-add tasks and typed completions. One active scan
plus one coalesced latest scan owns its generation; submitted writes and
partial/Unknown results survive close and defer reload. Shared modal/list/scroll
geometry and Editor own current hit/caret authority. Full visible confirmation
freezes the original target/socket/digest/selector/lifetime once; Core alone
validates and binds. The accepted public roster projection reveals the returned
UUID without a local roster mutation or readiness claim.

## Pane resizing

`pane_resize` owns domain-named ratios and disposable painted boundaries; existing
placement owners apply ratios before both paint and pointer focus consume their
rectangles. Only admitted visible pairs publish clipped divider/rule targets.
App routes a drag ahead of row activation, keeps its starting geometry until
release and blocks exec reload while held. Refresh and loading paints invalidate
hits and hover without ending an admitted drag; the completed frame cancels it
if its boundary disappears. Drag ratios remain live previews until mouse-up;
Esc discards the preview. Hover changes separator
strokes only. Double-click identity belongs to a boundary, independently of row
clicks. Hidden panels and space below usable minimums publish no drag target.
`view_state::Controls` carries ratios through the existing named-layer writer and
exec snapshot. Defaults keep exact original geometry; temporary resize clamps do
not replace retained ratios. Effective bindings supply optional resize actions;
no raw key interception or default binding is added.

## Workspace and retained identity

`board::shell` selects Agents/Activity without loading a second roster.
`board::keycap` projects effective configured keys through the shared style
keycap painter; tab, filter, search and Snapshots hosts retain their activation
and geometry owners. Snapshots uses the existing recovery controller on every tab,
after editor and modal key ownership. The top bar paints Snapshots and `Web` (Web yields first); `board::web` runs
`tmt remote open --open` on the action lane through `Core::text` and shows Remote's own
result line, or its error line with the install or serve command. `--json` would skip
opening until Remote #5713 lets `--open` win.
`workspace::observe` projects the same acquired room/document/identity snapshots;
`workspace::OpsWorkspace` owns UUID selection, expansion and filter/sort ordering.
The [workspace reference](board-home.md) owns geometry, count truth and modal
operation review. Public Config and `ls --tab` projections remain independent of
interactive navigation; tab/pick/reorder and factory-view bindings report
migration notices instead of providing a legacy UI.

`board::work_references` owns one bounded `tmt page ls --work` read for Talk
numbered references and the Agents ticket chips. The read retains the existing
worker, deduplication and cancellation. The shared opener validates the chosen
page or block on the action lane. Retired Work settings remain in user TOML,
uninterpreted, with one notice.

Cold startup keeps the delayed spinner (`SPINNER_DELAY`, 100 ms) and existing
worker cancellation fences. Failed refresh retains stale evidence; it cannot
turn unknown membership into an empty pool. Historical usage loads after roster
without moving recipient authority. Effective refresh preserves search/drafts.
Ordinary restart reads the selected disposable view layer under the existing
per-user Ops cache after the opening frame. The default keeps `board/view.json`;
`ui --view <name>` selects `board/views/<name>.json` (1–32 lowercase ASCII letters,
digits or hyphens). Each bounded 64 KiB file retains destination, expanded squad
UUIDs, pool expansion, exact UUID selection, committed search, Agents
filters and sort, Usage time per bar, the shared quota-window choice, and pane scroll offsets clamped
by the next draw. Missing or unknown quota choices restore the default 7d without
discarding other valid controls. Old v1 hints
without the additive controls/scroll fields still restore without a migration.
Reads create nothing; first publication creates the layer. Same-name boards use
last-writer-wins publication; different layer files never affect one another.
Interactive `--reset-view` removes only the selected hint and opens cold; it is
refused without a terminal and with `--reload-all`. Exec carry wins and does not
repeat a reset from original argv. Nondefault layers appear in the shell header. Global attention wins over the
optional layer caption, which ellipsizes first and disappears only when no name
cell fits.
For destination/selection, exec Resume wins. On cold start, `ui --tab` wins over
global `board.startup_tab` (default `last`), then an explicit startup squad, then
the retained hint. Fixed choices are `agents` and `activity`; the flag
also accepts `1` and `2`, and the retired `overview` opens Agents. An explicit destination keeps compatible expansion
hints without restoring a selection from another destination. Invalid authored
startup preferences are ignored with a notice; the original bytes are retained.
The global Ops Config editor exposes this preference as `startup tab`.
The first fresh Complete roster applies a pending hint; partial/failed views neither apply
nor overwrite it. Before that restore, an admitted selection move, tab change, squad or
Common pool expansion change, search text change or search commit retires the pending
hint through `view_state::Session`; the person's
navigation wins. Keyboard, paste and pointer input share that decision; worker snapshots,
paint and hover never retire a hint. No input preserves the ordinary delayed restore.
Complete-proven removal uses the ordinary cold default; an existing hidden target
remains hidden and refuses actions. Changed projections
coalesce on the existing worker at two-second intervals, with one exit flush
after terminal restoration; pane-kill keeps the last published hint. Active
search drafts do not publish; only committed search is retained. Composer drafts,
launch scope and hidden-room reveal stay session-only. In-place reload carries
Talk drafts, the layer and controls through the same App seam, preserving scope and explicit
hidden/missing action refusal. Hidden squads, panels, keys, theme and the
startup-tab default remain shared Config preferences. Authored Config sort is a
cold default; interactive sort changes only the current layer.

`member_links` owns the current-frame resolved-reference rectangles and conversation
read-focus cursor. It reuses the existing action menu surface within an adjacent
clipped rectangle; no separate popup/widget family or source authority is added.
Command mentions use the same targets and source-byte occurrence map. The native test for
`member_links::commands` verifies exact UTF-8 source and command byte ranges against
`command-fixtures.json`.
`command_popover` uses the link menu's 40-cell full-text
chunks and 48-wide placement. Run choices exist only when the entire single-line command fits
at once; resizing requires reopening. Display normalization cannot silently rewrite runnable
command bytes. Confirmation queues the existing `member_terminals` lane, which calls Core's
[terminal.run](../../../../contracts/extension-api.md#terminals-under-a-member) once, optionally
after one confirmed open, and retains an opened terminal on refusal or uncertainty.
The selected row's effective jump key uses `keycap::control_span`, yields to its name and
shares strip admission, so loading, editors, search and overlays hide it;
Agents footer legends omit redundant Talk/Measure/Checklist keys without unbinding them.
See [member references and source](board-notebooks.md#inert-text-and-independent-notebooksource-utilities).

## Decisions and composers

- `attention::waits_on_you` owns the acquired pending/request predicate. The
  workspace tree does not disclose private waiting previews. Reply/annotation
  actions use the selected target's acquired row and exact source request; reading
  or annotating never clears pending data. Visible-clock admission belongs to the
  frame registry above, not unpainted request ages or retired continuation rows.
- `view::footer::hints` uses the effective scoped Config table and typed action
  ranks, independently of menu ordering. The catalog excludes AgentsFilter and
  TalkMeasure from all whole-footer paths: their strips own the configured labels.
  The keycap owner retains a list-scope label while Reader focus makes that shortcut
  unavailable, without fabricating explicitly unbound keys. Shared button disabled
  styling and hit admission apply behind overlays/loading/search/editors, as for
  Snapshots; pointer tab choices can transfer pane focus independently of the key.
  `row_allows` rejects unavailable member
  actions; `hint_word` names compatible custom actions. Core hints drop from the
  end, then the Help/quit tail; `Esc`, the way back, is the last hint any footer
  gives up. Authored one-line footers follow the same rule through `tui.FitFooter`.
  The optional note hint stays beside Chat only when it fits without evicting a
  core hint; Help always lists the action.
  Active input and modals use their own legend; an idle persistent composer keeps
  the effective list/reader hints.
  `board::glyph_guard` checks authored HOME/cron typography.
- `App::input` means active typing in the shared Talk/Reply/Annotate/Status
  composer. `composer` projects the idle boxed editor at the conversation bottom
  without claiming input focus. Default Enter focuses a selected agent's editor;
  active Enter submits, and Esc returns to the list with the draft kept. Group
  Enter still inspects, and explicit compatible bindings retain their meaning.
  `RowSend` freezes the occurrence and opening sender. `composer` retains
  session-only drafts, folded paste and response quotes by saved sender/actual
  recipient UUID across view and membership changes. Acceptance of a request
  clears only the submitted revision, including an uncertain delivery or an
  error carrying a retained request ID; neither permits automatic resend. A
  refusal without a request restores that draft without replacing newer edits.
  The composer stays after Send; a blocking owner masks its passive band without
  losing the draft. Restart persistence is not promised. Submission
  revalidates sender, occurrence, actual lead or chosen open request before
  invoking existing public send effects. Several open requests use an explicit
  picker; empty submission and cancellation send nothing. `conversation` holds
  bounded session-only outgoing turns, truthful typed delivery labels and replies
  correlated by exact sender/recipient/request identity. While a local send awaits
  its receipt ID, only that pending send's new own sent-history/timeline input admission waits;
  painted inputs, other senders and replies stay visible. Every outcome or the
  existing worker timeout releases this bounded deferral. A local send or
  outcome rebuilds the held session once, even during its first source read;
  unchanged retained paints reuse that render. Deferred sent history does not
  gate acquired replies. Closing the composer leaves the existing send’s delivery
  feedback intact. Every send outcome releases the deferral through the existing
  snapshot refresh. No body text is used to merge requests. Acquired agent state
  and freshness remain independent of delivery; delivered means written to the pane.
- Editable fields, search and picker queries use `tmt_tui::components::Editor`.
  Home/End, Ctrl-A/E and reported Cmd-Left/Right move within the visual line;
  Alt/Ctrl-Left/Right and Alt-B/F move by Unicode word (CJK characters individually).
  Shift extends selection. Alt-Backspace/Ctrl-W and Alt-D/Delete remove words;
  Ctrl-U/Cmd-Backspace and Ctrl-K delete to the visual line edge. Any deletion
  removes an active selection first. Ctrl-Home/End reach the text edges.
  `tui.EditChord` is the one owner of C, X, V with Ctrl or Cmd and of Cmd-A: the
  board routes it like any key, the `Editor` with the keys answers, and the board
  does the clipboard work. Do not handle these chords in a surface. `editChord`
  runs before Ctrl-C quits. Read-only response selection retains Ctrl-A select-all. Authored Alt bindings
  match their modifier exactly; unbound Alt letters reach the editor.
- The selected member's header is one row, also the stacked separator: focus mark or
  refresh spinner, name, scope, label, provider and model, then the controls of
  `board_only_us.go` and Checklist. It drops the driver and scope, shortens the controls,
  then drops the model and label as space narrows. State and unread stay on the list.
  The provider chip and model share the jump action. The member composer owns context
  usage, with percentage only for an observed window.
- `board_glance.go` owns what the member's screen shows now: a lane job reads
  `pane.glance`, and the form card, compaction and quiet time derive from that reading.
  A form that this board answered, or that left the screen, is a new question when it shows
  again: the choice, the half-typed answer and the 500 ms guard start again (`follow`). A mark
  leaves the form open and the choice where it is. A form closed and opened again elsewhere
  between two readings looks like one that stayed open. When a form closes with a typed answer
  in it, `glanceClosed` adds the text to the message to that agent, after a draft that is there.
  A key or click answers only what the last frame drew: `shown` holds the form whose request and
  choice had room. Without room, the card shows the request alone, page by page, before the choices
  (`unread`, `read`), and the guard counts from the frame that first draws a card. A request with
  `cut` offers no choice, except a question that takes text or marks. An open form shows in the row
  before a restart that waits for the turn.
- A member without a terminal ("chat only" on the screen, never "headless") uses the same card.
  `board_ask.go` makes its menu from `forms.list`: nothing is chosen at first, letters and digits
  choose nothing, and choices come only with the last page of a long text. `board_ask_state.go` paints
  Core's `wait.line` as it is: a card when the member cannot go on by itself, else the row above the
  message field. Every state, also of an unknown kind, keeps "go on in a terminal". `heldUp` is the one
  answer to "does it need the person": the squad's marks, Blocked and Waiting above, also for a folded
  squad, and the attention list use it.
  `board_member_place.go` owns the move in Edit, the stop and the way out. A letter key (`s`, `t`)
  only opens a question that any further letter closes, since it may start a message. QA-421 plays them.
  `sendRestart` asks Core for the restart before it interrupts, so a refusal has stopped nothing; missing
  start options are named and need the person's own yes.
- What a chat only member says comes from its `member.stream` when Core's record lacks it
  (`board_said.go`), for a provider may run no hooks there. `convSession.timeline` joins the two and
  shows each answer once; read that, not the page of Core, for what the chat shows. The runner keeps
  the stream in memory only: after a restart the chat has what Core recorded.
- Message fields use the same editor for grapheme-safe multiline
  editing, source-preserving bracketed paste and cached cell geometry. Enter
  submits; distinct Shift+Enter, Alt+Enter, Ctrl+J or retained Ctrl+N inserts a newline, and Escape
  retains the draft. The input box is 1 to `MAX_TEXT_ROWS` (6) text rows plus one padding row above and
  below (`input_field::padding`; `input_field::padded` drops them under 28 frame rows) and grows upward
  with its wrapped content while the info line and footer rows stay fixed. Inside tmux,
  Ops reads `extended-keys` and `extended-keys-format` once at start and requests
  `CSI > 4;1 m` only when extended-keys is on/always and the format is csi-u (popped with
  `CSI > 4;0 m` on every exit path); Shift+Tab then arrives as Tab with SHIFT and still
  names `backtab`. `App::newline_key` is the one source of the new-line key: the footer
  caption and the info line under the input say `Shift+Enter`/`Shift+⏎` only with confirmed
  keyboard enhancement or that request, otherwise `Alt+Enter`/`Alt+⏎`. Terminals own IME preedit; committed Unicode enters the same
  editor. In Talk, a ready run of unbracketed text keys with an interior newline or
  enough content to fold goes through the paste handler with its trailing newlines.
  Enter alone or after a short typed line still submits. `composer::paste` owns the
  shared message-field classification and label
  body: a paste folds when it exceeds 500 Unicode characters or 10 content lines.
  CRLF is one break; one terminal LF, CRLF or CR does not add a content line,
  while further blank lines count. Counting never normalizes source bytes.
  Direct-message drafts project Editor folds as atomic chips. Draftless message
  forms and cron message prefill use the same policy, with Ctrl-P expanding folds
  inline and keyboard deletion removing them atomically; they show no × or preview
  control. Cron retains its form-owned payload; status reasons stay plain text.
  The Editor remains the only owner of send bytes and retained folds.
  Chip body clicks and Ctrl-P open a read-only, scrollable preview anchored above
  the chip, or below when necessary, within half the conversation pane. A final
  line break does not add a blank preview row; additional empty lines remain visible.
  Escape and outside presses dismiss the preview without changing the draft;
  an outside press on the composer continues to it, and one anywhere else is taken. The chip's × removes its source range.
  Pasting while previewing closes the preview and admits that paste once at the
  kept editor caret/selection. A size refusal keeps the exact draft and displays
  the existing notice; paste never submits.
  Quote insertion uses the same fold painter, preview and × removal path. It puts
  the normalized selected text after the caret's logical line, on its own line, with
  an empty answer line following. Editor retains bytes; `composer::chat_quotes`
  keeps typed provenance by fold ID and formats quote ranges in place on send.
  The [source guide](board-notebooks.md#inert-text-and-independent-notebooksource-utilities)
  owns literal versus exact-response admission and send formats.
  Published chip hits are bounded to their draft UUIDs, fold ID and current range.
  Ctrl-P selects the Editor's current fold even between paints; the next paint
  publishes its anchor or closes the preview request when it cannot fit.
  Painting does not mutate the Editor or the pending-send revision fence.
  `composer::files` turns a paste of only existing regular files (shell-unquoted paths
  or `file://` URIs, at most 16, 16 KiB) into one such fold per file over the absolute
  path; `App::paste` tries it before the long-paste rule. `stat` supplies the size on the
  paste path; image dimensions (PNG, GIF, JPEG, WebP headers) and the popup's text head
  come from `files::Probe`, a worker that reads at most 64 KiB and answers with
  `BoardEvent::FileInfo`, which relabels the fold through `Editor::relabel_fold`. The
  table of file facts is session-only and bounded. Tests use synthetic paths in the
  oracle scenes so captures never depend on the machine.
  A combining mark joining a neighboring grapheme falls back to ordinary text,
  preserving every byte rather than splitting the grapheme at a chip edge.
  `mentions` supplies the shared completion component with acquired agent UUIDs
  and squad IDs. Inserting a reference never changes recipients or broadcasts;
  cron stores literal text. Name, configuration and search fields do not complete.
- `board/status_update` owns the status form in that composer, measured wrapped
  lines and focus/scroll. Each wrapped field line reserves two columns for the `›`
  focus cue, independent of color and checked mutation choices. `SelectedRead::Status` acquires raw roster metadata through
  the existing cancellable worker, fenced by generation, read revision and exact
  target/actor. No display/provider value becomes an expectation. `membership/status_update`
  freezes UUID, room, namespace and full keys, validates the actor and occurrence,
  then calls unattributed public `identity.meta.apply` once for selected fields,
  including locally unchanged selections as expectation guards. A wholly unchanged
  submission refuses before applying; the announcement lists only changed fields.
  Exact old values and absence stay distinct; unsupported legacy values refuse.
  Conflict refresh retains context, clears field choices and needs a fresh submit; ambiguous output locks
  out mutation replay and sends no announcement. Typed `ActionOutcome::Status`
  keeps Refused/Conflict/Unknown/Applied state rather than flattening it to a notice.
  Applied retains only a frozen announcement for explicit notification-only retry;
  focus returns to the first field so queued submit keys cannot retry a notification.
  Unanswered requests remain separate and use the existing one-request composer.
- A visible conversation reserves its composer inside that pane, anchored to
  the exact selected membership. A note can be delivered to the squad lead;
  Status has no message draft key. Neither changes the conversation owning its
  input band. A compact Agents tab moves an explicit message to the conversation pane.
  `view::waiting` removes only hits covered by the opaque band, preserving
  independent pointer scrolling in other panes. Headers derive from actual
  Compose recipients/subjects; sender, recipient and source fences run at submit.
  Read-only detail belongs to `row_detail`, outside the composer.
- Completion uses the observed Core outcome as one notice. It does not retain a
  second row-mark cache or invent delivery from dispatch intent. Refresh retains
  the workspace UUID anchor; a removed target stays missing without adjacent
  recipient authority. Worker in-flight state blocks reload until effects finish.
  An active status form retains its typed applied/unknown outcome and frozen
  notification retry without claiming delivery; acquired request data is unchanged.

The Agents tree displays an activity strip over the [global range](refresh-and-meter.md#global-chart-range) and a one-minute token
rate alongside the selected TOK range. Its rate stays in tokens when the range is
shown as cost. The selected squad's detail owns the Idle alert control; narrow
list layouts drop HOST, activity and rate columns in that order.

### Text typed on the agent list

`typedKey` in `board_typed_run.go` sees the person's keys before `key` does. Keys on the agent list
with less than `typingGap` (700 ms) between them are one run of typing. Only its first letter is a
shortcut. The same key again repeats it (`??` opens and closes Help), and a key that only moves or
changes the view, `j` and `k` included, starts no run; nor does a key that answers a text selection
in the chat. Enter that applied the search ends the run. Every other letter, and Enter, runs
nothing, and the footer says `Press Enter to write to <name>`. What the run opened follows one rule.
An empty text field (the search, a new agent's or squad's name, a command to run) keeps the letters,
because people type into it at once. Enter waits for the pause only where it creates or runs
something, which is the command; in the others it applies the search or goes to the next field. A
field that already holds a value, as in Edit agent, and every question take neither letters, Enter
nor a paste. An Enter that waits says so in the footer. A terminal that takes the person's typing is
not affected, so text right after `t` goes to its shell.

A form that closes under a person's typing starts the same kind of run (`keepTypedAnswer`): the rest
of the sentence and its Enter run nothing, and the footer goes on to say where the text is.

## Overlays and offline validation

`App::overlay_event` synchronizes help/settings/theme/cron/checklist/discovery
controllers and workspace forms with one caller-owned `FocusStack` before base dispatch. Controllers own saves,
rollback and worker effects; `picker_surface::State` owns component cursor/query,
admitted scenes and clipped frame maps. Refresh follows stable selected identity;
resize/model replacement invalidates hits. Query edits select the first match;
query/list and selection-only scope fields remain controller-specific.

Choice cursors are caller-projected `›` cells from the reconciled selected row ID.
Theme uses zero-gap
`[10,1,1fr]` tracks; menus keep the exact key width followed by one cursor cell.
Cron uses a six-cell state/cursor/ID prefix with zero inner and original outer
gaps. Content starts and semantic marks stay fixed. The cron list supplies its
cursor. These cues appear on the first
admitted row line; Config retains its existing selected continuation marks.

A controller returns `None` only for an unconsumed event: routing may offer it again
to the overlay. Consumed moves and boundary presses return `Some`, including
`PickerInput::Captured`. Settings group headings are disabled rows, read-only entries
remain selectable, and cancel restores list selection/scroll. Help refresh replaces
projected data and clamps its shared viewport. Component routing/chrome rules are
owned by the TUI reference; preview/write contracts by the configuration reference.

`layout` checks a bounded authoring file before core/config/storage discovery, using
TUI admission and eager `squad-projected-v1` binding. Field/source validity reuses
`rows::field_name`, `OWN_FIELDS`, `ColumnSource` and `Format`; provider names are
checked syntactically, without configuration/data. It materializes nothing and the
board never loads the file. The shipped skill owns the
[schema and examples](../../../../go/internal/ops/guides/tmt-ops/references/markup.md#offline-markup-authoring).

## Verification

[development.md](development.md#checks) owns commands and capture requirements;
[TUI development](../../tmt-tui/references/development.md#board-parity-baseline) owns
the frozen parity approval/regeneration gate. Relevant tests live in `view/tests`
(cells, styles, hits, footer, menu and parity), `workspace`, `scroll`, `app`,
`markup` and `layout`. Text-list projection is corroborated by the native Squad test.

## Terminal stream client

`board/terminal_tab/` is the member frame's model for a built-in-host member; the wire is
[terminal-stream-v1](../../../../contracts/terminal-stream-v1.md). `discovery` asks Core
(`terminal.stream`, `{identityId}`) where the stream is and checks the answer, including whether
the member is paused, whether its agent ended (`exit N`/`signal N`) and whether a shell runs in
its place; a `TERMINAL_STREAM_UNAVAILABLE` refusal means no frame, any other failure is retried.
`discovery::act` runs the frame's Core actions: `terminal.resume`, `terminal.relaunch` (`resume`,
`new` or `shell`) and the Pages link. `stream` runs one thread per open frame that owns the Unix
socket: `Hello`, `Welcome`, one `Snapshot`, then live output applied on top of the snapshot
(frames before `SnapshotStart` are superseded, a second `SnapshotStart` discards an unfinished
one). The board queues commands and signals the worker through a nonblocking local wake socket.
The worker waits for that signal, supervisor output or the next deadline. Its first live output
publishes immediately, and later live output is combined until 33 ms after the last live
publication. When no output is waiting, a live input batch can bring forward one publication
for the next output within that interval. Further output resumes the ordinary pace. Snapshots
and resizes publish immediately. The board receives these updates and
connection notices as `StreamEvent`s. A late event for an old frame is dropped by its epoch. `Exited` does
not end the stream: a supervisor that keeps its terminal stays connected and the relaunched
program's output follows; an older supervisor's close ends it. A lost connection or a `TooSlow`
eviction reconnects with a fresh `Hello` and `Snapshot` after a bounded backoff; `TakenOver` and a
refusal do not. A viewer never sends `TakeSole`, sends `Resize` only for the window the frame asks
for (again after a reconnect), and never sends or reads Core's control frames. Member keys and
paste require the first screen of the current connection attempt. The board shows a refusal
while waiting, and the worker refuses input stamped for a different attempt. A failed write
reports unconfirmed delivery. Input is never replayed. `run/terminal.go` uses
`internal/ptyprotocol` for stream messages and `tui.TerminalScreen` for the
screen model. `board_keys.go` encodes member keys with `tui.TerminalKeyBytes`.

### Member frame

`z` on a built-in-host member (`App::jump_to_terminal`), a
clean built-in New member create, and Enter on a plain program open the frame
(`App::open_member_frame`): the member's terminal fills the board under one TMT header row
(`paint::frame`). `tab::Tab` (on `App`) holds the answer of `terminal.stream` per member
(`SelectedRead::TerminalStream`, asked only for the framed member, again every second while it is
framed; a member with no stream is asked again after 60 s, a failed answer after 10 s), the framed
member, the one open `Stream` with the view it last drew, the dismissed dialog, the open header
menu and the hit areas of the last draw. `Tab::sync`, called once per board-loop pass, opens,
replaces or drops the stream so it matches the frame; every open takes a new epoch and
`BoardEvent::Terminal` carries it. Core finding no stream for the framed member closes the frame
and says so, unless its supervisor ended with the program, as an older tmt's does: the frame then
stays on the last screen, and a restart opens a new terminal. An answer to a pending open always
paints a frame, also when it equals the last one, because the stream opens with the frame. Keys
and pastes typed before the first screen are held (`board_terminal_held.go`, up to one largest
paste), encoded with the program's modes and sent once, in order; over the limit, on leaving, or
when no program takes them, the board says so.

`board_terminal_ended.go` owns what runs in the frame. `framedState` reads Core's answer, the
stream's `Exited` and the member's operation once, and the header, the lines over the screen,
the Session menu, the pointer and every way to type follow it. An answer that Core was asked for
before an end is dropped.

The header shows the member's name and state (`◌ connecting…` before the first screen,
`◌ reconnecting…` while a lost stream retries, `● connected`, `■ paused` with Resume,
`○ ended` with Resume/New after the program ended, `◌ starting…`, `○ shell`, or the member's
waiting operation), its Digest backlog, the
`▾ Members`, `▾ Session` and `▾ Checklist N` menus, Pages, and the back key on the right. The
header and its menus answer the mouse; an open menu also takes ↑↓, ⏎, Esc and its rows' letters.
Members lists the other roster members with the Agents tree's STATE dot (`state_cell::glyph`
with `columns::activity_style`, ✕ in the Blocked role), then Back to board and `n` Next member
needing you (the first waiting or blocked member after the framed one); a member on another host
closes the frame and selects its row. Checklist reads the framed member's list from the checklist
service (the board reads that list while framed): open items with `☐`, a collapsed `Done N`, and
`+ Add item`, which opens the checklist straight into a new item. Rows are `board::MenuRow`. The
program gets the area below the header: the frame asks for that window (`Stream::resize`) when
it opens and whenever the board's size changes.

Every key, a paste and the wheel go to the program through `tmt-tui`'s encoders (Esc, PageUp,
Ctrl-C and board letters included), except the `member-back` action (default `ctrl-g` in every
scope), which closes the frame and is never sent; `workspace_keys` warns when that key is bare.
A paused member shows a dialog over the dimmed screen (Resume, back) that takes the keys until
Esc closes it; the next typed key brings it back. Text typed there is answered `Not sent`, and `⏎`
and Esc act only after the pause described below. While no program runs, two lines above the
dimmed screen say that it ended and how, with the keys: `⏎` resumes the conversation, `n` starts
a new one, `s` opens a shell and Esc returns to the board. Any other typing changes the line to
`Not sent`. One of these keys acts only after 700 ms without a key, counted from when the end was
drawn, so text that the end interrupts starts nothing and none of it reaches the board. The two
lines cover the first two rows; scrolling up moves them to the end, so every row can be read. Resume
and New are `tmt restart`, the same request as Edit and Actions; Core is asked just before it
whether the program still is ended, so an agent that another viewer started is never replaced, and
without an answer nothing starts and the reason shows. The Session menu's Restart sends it
`--when-idle` for a running agent. A refusal shows in these lines. Over a shell the header has Resume and New too. When Core
answers `TERMINAL_BUSY` or `TERMINAL_SILENT`, one question (`frameAsk`) names what runs. A yes
sends `terminal.reset`, which Core takes only from a person, and then the same restart.
Reset terminal…, in the Session menu and in Actions, asks Core's `terminal.reset` what it would
end, names it in the same question, and then ends it. A terminal that does not answer says so
in the header, with the same Reset. A shell is `terminal.relaunch`,
and Continue
`terminal.resume`. `frameAct` has an action for every `frameHitKind`; a test asks it for each. The
stream stays open after `Exited`, and Core's answer that a program runs again makes the same view
live, or opens a new stream when the supervisor closed the old one. An extra terminal that ended keeps its last screen, in the panel and in the
frame, and offers only the way back. A stream that ended (`Evicted`, `Refused`, `Lost`) keeps its
last screen, dimmed, under a line that says why; `⏎` asks Core again and reconnects.

`paint` lays the cells with the program's own colours (`foreign::style`): a bigger screen is cut
at the edge (a wide character that would straddle it is left out), a smaller one leaves the rest
blank. The terminal's real cursor stands at the program's cursor cell after every paint, shown or
hidden as the program has it (`BoardSession.Cursor`, `boardOutput.finish`), so an input method
draws uncommitted text at the program's input. A board field, dialog or menu that takes the keys
has it instead. A left drag over
the screen selects its text and copies it with the chat's Copy, unless the program asked for the
mouse.

### Member terminals

`board/member_terminals/` shows the extra terminals of a member on any host (#5991, #6301; Core's
`terminal.open`, `terminal.list`, `terminal.rename`, `terminal.close`). `Terminals` (on `App`)
holds, per member, the rows Core last listed, numbered "Terminal N" in the order the board first
saw them. A live terminal's Core name replaces that label. A row Core no longer lists stays ended
(`○ ended`) for this board session using its default label. A member Core reports unavailable
(closed or removed) loses its rows. A member started there joins its owner's squad
(`board_started_beside.go`): the board that removes Core's `startedBeside` mark decides, once.
Every Core call is a `lane::Job::Terminals` task: `Terminals::offer` gives, one at a time, an
open, rename or close the person asked for, then one list of every built-in member after start, then
the selected member's list when it is 2 s old (a member with no terminals is asked again after
60 s). `with_terminal_rows` puts the rows under their member in `workspace_rows` at depth + 1
as `OpsTarget::Terminal`, which is never a recipient, room or Talk target; the member gets
`▾`/`▸`, and ←/→ fold them. A terminal row has its own key scope (`OpsKeyScope::Terminal`):
`t` `terminal-new` (also on member rows), `⏎` `terminal-type`, `z` `terminal-full-screen`,
`e` `terminal-rename`, and `x` `terminal-close`. Rename uses the same form on the row and in
the full-screen extra terminal. Saving a blank field clears the name. The full-screen header
owns `e` only while its rename hint is drawn, and the PTY keeps its viewport size. `x` closes an idle terminal at once, asks first for a busy one (the
board's confirm, Cancel first), and removes an ended row without asking Core. The right panel
(`panel`) is the selected live terminal through `terminal_tab`'s one stream (keyed by the
terminal id, with the address from the list; `terminal.stream` is never asked for it), under
the rule `member · terminal name · directory`, a status line and a footer line. A click or `⏎`
focuses the panel for typing until `member-back`; its focused pane rule carries `typing` and
the footer names the back key and drag-to-copy. The shared rendered-cell selection handles
drag and copy on release, plus word and line selection on double and triple click; program
mouse input is not forwarded from the panel, and Ctrl+C stays program input. `z` puts the
terminal in the member frame, whose mouse rules remain separate. The status and close confirm
use the shell or foreground program names only when Core supplies them.

A new terminal has the keys from `t` on: `board_terminal_held.go` keeps what is typed until its
first screen, as in the member frame. `typingInto` names the one terminal with the keys, and
`settleTyping` checks it before a key or paste acts. A click on another row takes them back. When
the terminal goes away by itself, `loseTyping` keeps the letters that follow from acting as board
shortcuts until `member-back` or Esc. A board refresh goes through `keepSelection`: `present` knows
every row kind (the roster knows only squads and members), a moved member keeps the selection,
and a partial read never moves it.

`pastedLine` prepares a paste for every one-line field: it drops trailing breaks and turns inner
breaks and tabs into spaces. The Run form refuses several lines, because joined commands mean
something else.

### Members in tmux

`z` on a tmux member fills the same frame, unless the board itself runs in tmux, where `z`
focuses the pane. Core has no stream for it: `ops/run/terminal_client.go` runs `tmt attach` on a
private PTY without `TMUX`. That opens a tmux session of its own over the same windows
(`adapters/tmux/attach.go`, `View`): it changes no window, pane or size that another client sees,
tmux ends it with its client, also after a crash, and Core's scans leave it out. Closing the frame hangs up only
that client. A client that the person detaches closes the frame; Core's refusal stays in it, with
the command that works. In a split window where another pane is active, `tmt attach` asks and waits; the
frame shows that question with its own keys (`framedAsks`) and sends the yes. Nothing that Core writes before
tmux draws reaches the member's screen, and typing kept while connecting never answers the question. The member's state comes from its row: while it is paused, the header
says to type `fg` and keys still reach the pane.

A row says `ended` for a member with a resumable conversation and no terminal; `z` opens its ended
frame. It says `sign-in` or `trust` while `pane.glance` reports that in `asks`.

## Checklist controller

`App::context_menu` owns the context action menu for configured Menu bindings and
`,` → Workspace settings → Actions. It adds Checklist before
member-row admission; no selected member exposes only context actions. Closing the action menu returns to its caller, either Settings or the board.

`checklist::{controller,forms,surface,load}` owns one centered square modal and its
room chooser, independent filters, item selection, authored fields and exact
confirmation. A visible selected squad or its member in Agents/Activity freezes
the acquired room UUID; Common pool and hidden/missing targets require an explicit
room choice. Closing retains workspace UUID selection and focus without legacy
row-index restoration. Lists and their assignment-filtered choices contain only open,
nonarchived items, with no completion or archived-inclusion toggle. Item Enter opens
details; explicit named controls perform edits, assignment, completion, archive and
delete. Completing removes the row and shows `✓ Completed <title>`; reopening remains
available through the CLI. Reorder presents only open items but swaps their positions
inside the full frozen inventory, preserving hidden UUIDs and revision checks.
Delete uses Review delete / Confirm delete, with its title in text colour and
muted UUID/revision context outside the selectable choices. Details keeps IDs
muted; single-line Body previews show only the first line, followed by an ellipsis
when more follows. Delete starts on Cancel and requires all exact identities/revisions and both
controls to fit in current shared geometry. Clipped/stale hits cannot submit.

The existing refresh worker queues checklist jobs without collapsing writes. Its
lane retains Service actor/context for a controller and exact room, with a separate
shutdown cancellation token so board-read preemption cannot erase a started write.
Controller/serial/room keys fence every result. UUID allocation reuses the same
`id::new_v4` helper as explicit sends; each caller retains its own error mapping. Conflict/refusal retains intent and
fields; Refresh observes and Review explicitly adopts current expectations before
fresh Confirm. Original Unknown targets remain unknown after reads and subsequent
acknowledgements. Closing retains drafts and stable base return context; explicit
Cancel discards intent. This flow never contributes attention or changes Core
requests, member state, metadata or configuration. Storage/service invariants live
in [data-and-state.md](data-and-state.md#checklist-storage-and-service).

The scoped Timers modal never expands merely on selection or focus. Its ListState
owns navigation, scrolling and hit geometry; `row_detail` paints into its reserved
inline detail lines. Scoped `e` toggles, `E` edits, and the single cron `KEYS` table
owns footer words. `E edit` appears only when a job is selected.
