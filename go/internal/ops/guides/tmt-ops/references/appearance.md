# Board appearance

Read when you need the board's shell, bands, panes, Usage and Exchanges views or their look and controls.

## Board appearance

The board opens one `OPS / UI` shell with `1 Agents` and `2 Activity`. Agents rows show the leading ticket bound to each
member when one is known. Talk's `#` picker finds page work and Checklist items.
Shortcut caps precede tab and filter labels and show effective configured keys;
unbound actions have no cap. Selected tabs use a brighter neutral cap.
Agents holds the whole workspace: a full-width Usage band (global usage and provider
limits) above two columns. The left column is the squad/member tree; the right
column shows the selected target as Talk or Measure. `T` opens Talk,
Actions → **Observed values (Measure)** opens Measure for an agent, and Ctrl-L opens
the selected member's Checklist; controls sit on the pane's top rule. The shell attention bar stays global.
Use Ctrl+P to find an agent or page. For an agent linked to several squads,
check the selected room before moving a link or removing the identity.
The squad pane shows the lead, crew activity, Checklist and Timers. Select a
Held count to inspect pending messages beside the roster.
On a member, `l` opens the label studio: `1`–`9` choose the first nine, `0` clears,
and arrows or the mouse reach the rest. `n` adds a label, `e` changes its name,
symbol or color with a preview, `J` and `K` change the order, `d` deletes and `r`
resets the labels after a question. Labels are private board preferences, not member
metadata or extension-supplied labels. Their chip appears beside the name in the
list and in the member's header.
Activity first opens on `all`. Switching destinations remembers each selection for
this board session; explicit named views and reload restores keep their selected UUID.
Existing Core-owned policy controls stay in place. A squad's theme applies to Agents and Activity.
Member conversation status, selected-squad usage and the Measure Digest table show `Est. ctx avoided`: Digest's estimate of context input tokens avoided by batching,
not billed tokens, cost or turns saved. Digest supplies savings for 1d, 7d and 30d.
Choose a [global range](activity.md#live-board) in Usage, Activity or settings.
Shorter live ranges still show observed tokens. The Activity summary labels
its separate Digest period. Other savings tied to an unsupported live range
are unavailable.
The old `workspace.digest_window` key is ignored. `—` means unavailable; known zero
is `0`. Partial sums show `(N of M)` included members.
The Measure Digest table sums the agents it counts and follows with the estimate only
when it fits whole (the short `Est. avoided` form first); it is absent while
Digest status is unavailable.
Click any estimate to cycle its unit on every view at once: tokens (default) and
cost (`≈ $12.40 at list price`). The saved preference is
`workspace.savings_unit` (`tokens`, `cost`); an older `percent` value reads as tokens.
Cost is an estimate at list price for uncached input, never money saved or a bill;
Activity's `Estimate basis…` window lists the price
table, where it came from (fetched, cached or built-in) and each member's quote basis.
A sum of costs needs one price table; otherwise it reads `— (prices differ)`. The `savings-unit`
action has no default key: bind one under `[bind]` and its hint appears beside a
painted estimate, or choose `Savings unit` from the Actions menu.
The Agents TOK figures follow the same unit. Click the `TOK` (or `≈$`) word of the column
heading, or any TOK figure, to switch every figure
between tokens and the list price of the input tokens behind them (`≈$0.42`, `≈$12.3`,
`≈$123`, `≈$1.2k`; the heading reads `≈$ 1d`). The click skips percent, a squad sums its
members. For 1d, an incomplete report can show `~$` for fully covered hours, with coverage
in `Estimate basis…`; a member with no covered hour or an unpriced model reads `—`.
An unpriced model also makes its squad total unavailable. For 1h, 7d and 30d,
partial usage still reads `—`: those windows use the full aggregate. It is an estimate at
list price, not a bill; the heading still sorts by tokens.
The effective destination keys work from any non-typing pane or overlay; an
overlay closes through its own back path before switching. Active text, search
and completion keep `1` and `2` as input.

The left list's rule carries the shared search field; totals sit at the bottom
right of the squad tree. A squad row shows its lead-first TEAM strip in STATE,
TOK 1h from existing HOUR readings, and its now text when admitted; pending
request previews are never disclosed in the tree. Blocked state alone does not imply waiting. A squad selection messages its
observed lead; an agent selection uses that exact member. Missing evidence refuses
rather than choosing another recipient. Search and refresh retain hidden UUID
anchors. `e` opens Edit for the selected agent with Name focused and the caret at the end, and the Manage menu for a squad. A name-only change shows Enter rename;
Enter saves through the same writer. Other kept edits show Enter next and Enter
moves to Save for explicit review. Esc keeps the draft. Full observed values are
under Measure. Actions → Member session opens Session for the selected agent;
there is no default R binding, and Help lists the action. Host / Session shows the observed host
and remembered/unavailable state and yields first at narrow widths. Core's explicit
`session.unbound: true` instead shows `! unbound`; a missing or null field does not imply it.
Session explains the unbound provider session, previews and offers **Copy command** for its exact
UUID recovery command, with **Run it in the agent's pane**. Copy keeps the board open
and never starts a foreground handoff for this observation. Session shows
full host coordinates, remembered driver/session and last activity when observed.
“Session remembered · checked on launch” is not a resumability promise; stale,
basic-driver or missing evidence stays unavailable, including scanned members whose
sessions Core has not remembered. Close leads the rows. For other session observations, Resume here and Move here require a separate
confirmation naming the UUID, exact command and this board pane; the board closes
before running Core in the foreground. Move may stop the verified old agent (one
TERM, up to three seconds, no force). Core revalidates and may refuse; nothing is
retried or freshly launched automatically. Drafts and pending actions block handoff
with an explanation. In confirmation, `c copy command` copies one shell-quoted
command line and keeps the board open; the confirmation starts on Cancel, and Esc or Cancel
closes just it without starting anything, back on Resume here or Move here. Authored sort changes the current
layer within unread/waiting/other groups. Unreported data stays unknown.
With the live dashboard visible, the Squads toolbar combines the Usage total,
Range, Time per bar and Search. Labels shorten as the list narrows. Without the
dashboard, the full provider chart below appears when space permits. Use Enter
to open either dropdown or pick a value, arrows to navigate and Esc to close.
The current choice is checked.
Range uses the [global choices](activity.md#live-board). Time per bar offers
Automatic and whole intervals that fit the selected range and 720-bar limit.
Short ranges below 1h use one-minute bars. Automatic picks the finest interval fitting the plot width and 720;
fixed choices survive resize. Range changes keep a valid fixed interval or choose the closest
admitted one. Only Time per bar is saved per view layer, separately from
configured token-meter windows. Long ranges use retained Core observations;
history before collection is unknown, and gaps are never filled with zero.
Muted TOK and % of all headings label the numeric tracks; quota retains its
independent 7d/5h chips. The share track is eight cells wide.
Each acquired driver has a neutral-grey trend row, observed total and share;
unknown provenance has its own muted row. Shares include unknown tokens in the
denominator. Trends start immediately after the names; unused cells follow the
last exact bucket and time labels follow the drawn width. Fixed intervals that do
not fit use one-cell bars and horizontal scroll over the already-loaded series.
Arrows and wheel move the window; Home/End reach oldest/newest. Muted ◂/▸ marks
show off-screen history. Hover or keyboard selection replaces the title with the
bucket span/total and the numeric columns with its provider values, with ~ for
partial counts. A neutral column and axis ▲ mark the selection. Click or Enter
pins it; click again or Esc unpins. There is no Usage Details window. Provider quota occupies the same row; its header chips select
one remaining-balance window for all providers. That choice is saved per view layer. The Subscription quota toggle controls these inline cells;
there is no separate Subscriptions block. Usage has a fixed header position. With no observed token bucket, provider names and available quota remain beside one muted empty-state line and em-dash totals; no axis or invented unknown row appears. A measured zero stays zero.
The default `c` with no squad or agent selected uses `all-timers` and opens all-room Timers, matching the
Measure preview. An authored `timers` binding keeps the selected-scope behavior;
hidden or missing selected scopes still refuse to widen.

Workspace settings → Panels previews visibility on the current dashboard.
Agents has switches for Digest in Measure, quota in Usage, Usage, the agent
list and the conversation side pane. Activity has switches for subscription
quota, the chart, the member list and the details pane. Positions are fixed.
Use Enter, Space or a click to toggle a row. Keep at least one interactive
pane visible. Reset to default previews the defaults until you choose Save.
Cancel or Esc discards the preview and returns to Settings. A stale save keeps
the preview open with an error. Closing a pending save does not cancel the
admitted write. A configured-off Agents side column opens
on explicit message focus; Escape returns to rows and retains the draft.
Retired Digest status/usage/report switches and ordering are reported without
rewriting authored config.

Activity follows the global range. The top chart shows
observed TOK above estimated avoided input; missing buckets are gray dots, never measured
zero. Time per bar only combines whole source buckets (hourly for 1d, daily for 7d/30d).
`u` switches window totals between TOK and list-price equivalent; the chart stays TOK and
list columns do not change. The one-line Allowance shows each sampled provider's remaining
weekly allowance, worst exhaustion projection and reset; wheel over it reveals later
providers. Estimates and prices are not bills. Missing/stale observations remain unavailable.

The list has AGENT, STATE, ACTIVITY, TOK, SAVED, SAVED %, HELD and display-only MODE;
whole columns yield on narrow frames, with a hint naming them. ACTIVITY covers the selected
window, with gray `·` for no observation; an explicit missing source reads `no usage source`.
Saved tokens and percent come from Digest for that same window. Partial sums carry `≥`;
a partial percent names its included agents instead. A null percent, including 30d before
full gap-free coverage, stays unavailable. `all` deduplicates the admitted roster and is
read-only. UUID selection survives sorting and filtering.

Exchanges sits above one selected-agent panel: Delivery, saved window totals, model usage
shares and owned Timers. There are no Impact/Delivery/Evidence tabs or agent mini chart.
Next eligible is an eligibility observation, never a send promise; last delivery appears
only when supplied. Models use input plus output over matching window totals, with explicit
unattributed usage and partial coverage. Timers use the held worker observation.
`Estimate basis…` opens provenance and full price sources; `y` copies their exact addresses,
Esc or an outside click closes it. Exchanges keeps sender rows and recipient columns,
with the selected UUID retained, blank self, `·` observed none and `—` unavailable.
Enter on a real member opens its Agents Talk pane; `all` has no chat target.

`o` opens in-panel member Digest settings after the existing authorization check. ↑↓ moves
fields, ←→ changes the value, Enter applies Auto/Off/Use default or opens an Interval/cap
chooser, and Esc discards an unsubmitted edit. Auto caps use public max-hold/max-messages
writes; Use default removes the override. A clipped focused field cannot submit. Settings
run on the existing action lane; errors stay visible and a requested setting is never
reported as observed. Press `,` for workspace settings. No TOML is edited directly.

The Measure view shows `Exchanges · <range>` under the tiles: the same matrix as Digest
over the shared range, for the selected squad (or every visible agent), the busiest
six first, with a `sum` column of what each row sent to others (`—` without traffic).
Enter or a click on a cell selects that row's agent and opens Talk; a pair between two
agents has no view of its own, so the status line says so. The section paints whole or
not at all, and Measure requests the same background usage report at every range.

The Measure view shows up to three soonest timers, with a more
control and the effective all-room shortcut, beside Digest key/value observations.
Paused timers are dim. Empty, stale and unavailable reads stay distinct; a missing
clock never becomes a promised countdown. Timers remain global and say so when
the roster is filtered or scoped. Digest counts and estimates use the visible
scoped roster, retain unknown values as `—`, and show list-price quotes separately
from avoided context tokens. These fixed token/cost rows do not change the saved
savings-unit preference. Small widths stack the lower modules. Wide screens put the selected waiting
agent's exchange and a filled three-row reply field above Timers and a Digest
table: a bold all row for scoped totals, then the agents with the highest observed
TOK 1h, one per row as height allows. Metric labels are muted and numbers align
right without truncation. Unreported cells stay `—`. The fixed 1d estimate columns require matching
supplier observations. The idle field shows its effective start key; factory Enter
replies to the selected incoming request, and authored bindings retain precedence.
The active field uses Enter to send and Escape to retain its draft. Its fill is
the boundary; there is no frame or heading rule. The Talk matrix is hidden until its data ships.

A submitted reply, or the captured turn of a message you typed straight to an agent, you have not seen shows `● N unread` in STATE and squad team
strips, before working/idle/waiting state. Only the unread glyph is blue; NO_COLOR
keeps the mark and words. `N+` is a lower bound from the 50-answer page, not an all-history
count; zero observed unread never invents an unread state. Only answer body rows
actually visible in the focused conversation are acknowledged in Core. Opening a
conversation or jumping with `z` does not mark offscreen answers read. Open Unread with `u` or click
`● N unread` in an Agents row's STATE.
Unread shows the agent, squad or pool (everyone with no selection). The list groups answers by agent, oldest first, with read and unread
counts. List and detail sit side by side. ↑↓ choose, → moves ↑↓ and
PgUp/PgDn into the detail and ← back to the list. Below 100
columns it opens with the list only; Enter opens detail and ← returns to the list. Esc
closes Unread on the screen it is on, and the same scope reopens there; Tab does nothing. Only the selected
detail's visible answer body or terminal unavailable caption is acknowledged after a
successful draw; list previews, hover, Loading and failures never mark read.
`r` toggles the selected answer between read and unread, or retries a failed read.
A manual unread mark stays until explicit `r`, `a` or member Mark read clears it;
viewing the detail does not clear it. These marks belong to your identity on this
machine, independent of named views, with at most 500 marks; a full set refuses a
new mark visibly. They do not reverse Core acknowledgment or affect other devices.
`a` asks once before marking all answers in the opening's scope read. Enter from detail (or the wide list)
opens the selected agent's chat. The member menu's
"Mark read" or the `mark-read` action (no default key; bind it in Help or Settings)
still explicitly acknowledges the conversation's unread answers without showing them.
Core keeps acknowledgment across restart, named views and reset-view. Manual unread
marks use the local Ops cache; clearing that cache removes only those local marks. A failure
keeps unread evidence and names the cause; reopen the conversation or use Mark read
to retry. A newer answer revision stays unread until that answer is seen. Existing
local read cutoffs migrate once; the cutoff compares answeredAtMs, conservatively
keeping a capture settled after the cutoff unread.

The Agents tree shows SQUAD / AGENT, STATE, HOST, ACTIVITY,
TOK for the selected range, and ◷ when space permits. A Muted `*` before a name
marks a lead. `b` or a click on the ACTIVITY header cycles 1m, 5m, 10m and 1h;
the header names the saved window and the twelve grey cells run oldest to newest.
The TOK column switches between tokens and cost. Its Range cycles through 5m,
10m, 1h, 3h, 6h, 1d and 7d. A recent increase in observed tokens bolds the figure
in every look. Workspace settings can turn motion off while keeping this cue.
When the terminal shows a recognized permission menu, select the member
and press Enter to focus it. Open the scope selector, choose the scope, then
review the separate Allow and Reject actions. Confirm **Always allow** or
**Allow** with `y` or the Confirm button. Esc backs out of confirmation.
If the controls or full request cannot be shown, use `t` to review the
terminal directly. A scope choice alone does not approve the request.

`◆ form` marks waiting forms. For complete, Core-answerable forms, press `f`
or click Answer form. Only users answer. Approve plan uses manual edits.
Truncated, stale or terminal-only forms are read-only. Jump for terminal-only.
Check unconfirmed sends in the terminal. Ops never resends.
If the form read fails, a retained form is marked unavailable until a fresh read succeeds.
Missing evidence is `—`, while an observed zero is `0`; partial totals are marked `~`.
Narrow tables drop HOST, then ACTIVITY. ◷ is the total **timers owned** by that member in the row's
room, paused included: known zero is `0`, unavailable is `—`. Digest/runtime
appear in selection-driven focus. Working has a green mark and bright text; idle
rows are dim. Unread, idle-alert and blocked marks retain their colours. Selected
rows keep the neutral selection background or NO_COLOR reverse cue. Search sits
on the `Squads` rule above the squad tree; Common pool comes first, then the selected sort order.
The optional HOST column shows the observed host and host session. The member
session dialog keeps remembered-session details. `v` opens the reply reader.
`/` edits the retained query and filters live; Up/Down move between matches.
Enter keeps the filter and returns keyboard control to the list. The committed
field shows the query, matching/total count and a clickable ×. Esc clears and
closes search in one press; × does the same. Both keep the current exact row
and squad occurrence, expanding its group and scrolling it into view when needed.
A second Esc uses the normal list behavior. Backspace in an empty field closes it.
During editing, match counts remain on the section rule; committing moves the
count into the field. Search reveals matching children of visible squads temporarily;
clearing expands only the selected occurrence's group when needed. Select a squad and use `H` Hide squad (or its Actions entry) to
hide it from Agents. Hidden squads move into the last row of the list,
`▸ Hidden · 1 squad · ✕ 1 blocked`, a group like Common pool: → or `h` unfolds it
for this session and lists the hidden squads one level in, ← or `h` folds it. While
folded it shows blocked counts from hidden squads in their state colour; search
finds their members under it. Select a hidden squad and
use `S` Show squad to remove its saved hide. Common pool cannot be hidden. Hidden squads still contribute to global shell
attention. Explicit Hide moves the selection only after the save succeeds;
search and missing targets retain their UUID anchors.
Expand a squad to see its members; the lead is marked and included once in
its count. A collapsed squad shows its admitted member state strip, lead first;
attention ordering uses its worst observed state. An identity
in several squads keeps each squad's state and one conversation/draft by UUID.
Common pool means no Ops squad membership, not no Core room membership. Partial
or failed reads never prove that an identity belongs in the pool.

With tree focus, ↑/↓ move, Right expands and Left collapses. From either pane,
factory Enter replies to an observed question or messages the selected member or
squad's observed current lead; `z` uses that recipient's guarded host action.
A missing lead or Common pool grants no substitute recipient. The focus shows
member identity/stat tiles or squad Board/Usage/Timers, then `Conversation`.
Captured inputs, finals and submitted replies follow Core's committed order;
linked finals render once by responseId and submitted replies once by requestId.
Entries without a link remain separate. A known entry time appears as an age at
the right edge; consecutive grouped inputs share their first known age. Frozen
acknowledgment keys apply only to answer body rows that were painted, never to
input or failure rows. On an older Core, the observed exchange remains available.
Its filled input follows the last
group with one blank row, and pins to the bottom only on overflow. Key hints stay
in the effective footer, and the link line shows only its resolved target.
These defaults are the same on every host (tmux, Herdr or unknown); a
`[bind.<host>]` table only overrides keys for rows on that host and never changes
the default of a host without one.
Tab moves between the tree and conversation. `1` and `2` switch
sections only when an editor, search, completion, overlay or conversation has not
claimed the key. Keyboard sort is opt-in: bind `sort` or
`reverse-sort` in the usual binding table. Column headers sort without a binding:
the pointer turns a header word accent with `↕` (`~` in ASCII), a click sorts by it
(TOK starts with the most tokens) and a second click reverses it. The squad tree
sorts by `SQUAD / AGENT` (name) and STATE (attention). The sorted word shows `↑` or `↓` (`^`, `v` in ASCII);
on TOK the mark takes the blank cell before the word. A click changes only the saved
order, never the selection or a message.
In Agents, `n` opens New member on any row. `N` creates a squad and `A` lists who needs attention, Ctrl-L opens the member's Checklist on a
member row, `e` manages a squad or the Common pool, `m` arranges an agent in the tree, and `x` removes the selected
agent: in a squad it offers Leave squad (focused; only this membership ends) or Close and delete, and
in Common pool it opens Close and delete. On a squad row, `x` (`delete-squad`) deletes the squad after a
confirmation: its agents move to Common pool and keep running, its lead setting is cleared and
any of their timers in it pause; only then does its room close, keeping history (`tmt room rm`).
If a move fails, the board stops, says who moved, and the squad stays. When the squad has a
lead, the question names whose rights end; only the user or a current lead may delete it. Common pool cannot be deleted.
The Agents footer shows keys for the selected row.
On a member row: `↑↓←→ move  ⏎ chat  n new  e edit  m move  x close  / search  ? help  q quit`.
The selected member's name row shows its effective jump key, for example `z open`, when
available and there is room after the name. Authored bindings win; unavailable hints are
hidden. Talk has a Checklist button. Member details remain available from row actions.
Squad, Common pool and Hidden group rows show their own keys. Narrow widths drop whole row
keys from the right and keep search, help and quit; every other key still works and is listed in `?`.
While the reply pane is focused, its selection guidance takes that line.
On an agent row, `m` lifts that appearance. ↑↓ reorder siblings, → nests under the preceding
member, ← places it after its former parent, Enter drops and Esc cancels. This saved grouping
only affects the board. Left/Right fold and unfold a member's children, including terminals.
A removed parent leaves its children one level higher. Use Actions → Move to squad to change
membership (Common pool, above the first squad, leaves the squad); `tmt ops squad add` keeps the old membership.
Right-click a visible Agents row to select it and open Actions, or open Settings
(default comma) and choose Actions. Leave squad and Close and delete are also named actions, each opening its own
review. The delete
confirmation starts on Cancel. Confirm closes the dialog: the row says `stopping…` while Core stops
the agent and closes only a pane TMT opened, and the member goes once Core proved the end. The rest
of the board stays usable; `x` on that row offers Stop it now and delete, which does not wait for the agent.
Conversation history and notes are kept.
If Core refuses, the row says `delete failed` and the dialog gives Core's reason and only what can
still work: Stop it now and delete, Delete and close the terminal (built-in host), or Delete anyway,
which stops nothing and names where the agent may still run. The focus starts on Cancel; the row keeps the
word until the member is used again. When a program runs in the member's shell, the dialog names it and asks once:
End it and delete. Closing the board does not stop a delete that began. Only a person can use these; for anyone else Core answers `HUMAN_REQUIRED`.
A changed identity requires a fresh review. `D` opens Digest and `c` opens
Timers outside a modal.

On Agents, `e` opens Edit for the selected agent with Name focused and the caret at the end. On a squad `e` opens its Manage menu; squad Edit is the `rename` action, which has no default key there. An agent form has Name,
AI tool, Model, Effort and Squad; Host and Session stay fixed. The model and effort
start from the recorded resume settings, with the last observed model shown
separately. A tool change clears incompatible choices. An empty same-tool choice
means keep current; a changed tool uses its remembered/default setting. Clearing
an individual recorded override is not offered. Runs shows only changed operations;
unchanged or invalid forms cannot Save. Save applies rename, the selected membership
change and one coalesced runtime resume in that order. A requested setting is not
an observed setting: unavailable model/effort evidence stays Unknown. A copy-only
host offers Copy command; copying runs nothing and leaves every other edit unsaved.

Squad Edit edits Name, Idle alert, After and Hidden. After accepts a typed duration
or the existing 15m/30m/1h/2h presets. Only the selected membership moves; other
memberships remain. Common pool is offered as a destination only for a single
membership, where it means leave. From Common pool, choosing a squad adds one.
Default member S and the separate i shortcut are folded into Edit; squad S still
shows a hidden squad. The read-only full monitor values remain under Measure's
Observed values control and named action, including UUID, memberships and long
values; `e` does not open that reader.

Click Checklist in the Talk heading or below the input, or press `Ctrl+L`.
The dialog keeps the draft and caret. Press Esc or `Ctrl+L` or click outside to close.
Open and completed items appear under Todo and Done with counts and separate link lines.
Click Ask for update or press `U` to ask the member to review the checklist via chat.
The button stays in place while scrolling. Waiting and updated states last for this board
session; updated means the matching request received a final reply. Authored bindings
keep precedence. `↑↓`/`jk` choose, Enter opens the selected item’s link when present,
`n` adds and `e` edits inline, `x` deletes after confirmation,
and `Shift+↑↓` moves an item. Esc keeps an unsent form. A retired member's list reads
but takes no writes.

Changes by someone other than the Core user appear in the conversation as muted Checklist
activity lines, naming the agent and the currently held item title. Missing titles say `an item`,
missing names `an agent`. Reordering says `reordered the checklist`. Older unknown or pruned
activity and failed reads are explicit; the board never infers a change from the current list.
These lines describe activity and grant no reply, request-source or unread authority.
Adding from a conversation selection or link opens a prefilled inline Checklist form;
`↑↓` changes fields and `←→` changes its Todo/Link kind.
Authored bindings use `member-checklist` (default `Ctrl+L` in member and Reader scopes).
This is a breaking rename before launch: replace the former `member-notes` action;
it has no alias and receives the ordinary unknown-action notice. The private identity
`tmt notes` command is separate.
The conversation Link popover and Selection menu also offer `n Add to checklist`.
A link starts as Link with its full address and an editable last-segment title;
a selection starts as Todo with its selected text. ↑↓ choose Kind, Title or Link;
Left/Right on Kind switches Todo/Link, Enter saves and Esc keeps the draft. A kept draft
with text comes back with a Discard line after its fields; ↓ reaches it and Enter drops the
draft. From
shows the held message's author, kind and time; the item's body keeps its Source
reference. Multiple or missing message sources say so. Existing unsent checklist drafts
are preserved, and these source descriptions grant no request or navigation authority.

Member STATE cells append `· N todo`; squad STATE cells append their room list's
`· ○ N todo`. Counts appear only when known and positive and the whole suffix fits
after the existing activity or unread words. Those words keep their width first.
Pending, unavailable and zero counts
add no row suffix; the global header carries the unknown or partial observation.
Every open, nonarchived item counts as a todo, including a linked item, regardless of
who added it or its assignee. Completed items count as done. The links count is an
overlapping attribute, not a separate completion kind. Click a squad's count to open
its room Checklist; its detail also has a visible Checklist button, with `· N todo`
when known, including zero. Actions → Checklist remains available.
The selected list refreshes every five seconds, other lists at
most once per minute, one background read at a time. Acknowledged list changes
update the chip, STATE and header together; held counts remain during refresh.
`r` reviews Rename for
the selected visible agent by UUID; compatible explicit bindings keep their meaning.
Outside an editor or modal, `w` opens saved workspace snapshots on every tab;
compatible explicit bindings retain their configured meaning. The top bar offers
the same Snapshots action, then `g  Web`: a click or `g` runs `tmt remote open --open`,
which opens the web UI of the running local Remote in your own browser and shows
Remote's result line. That browser gets
Remote's one-time read-only connection offer, which is Remote's behaviour of the
command, not a pairing Ops starts. When Remote is missing or stopped, the status line
shows `tmt extension install remote` or `tmt remote serve`. Ops never
installs, starts or pairs anything itself. `T` returns to Talk.
An authored `overview`, `overview-view` or `overview-filter` binding gets a
located retirement notice and is not applied.
In Rex, `z` focuses the selected member in the same Rex session. For a member
in another session, switch to that session in Rex. On a Rex board, `z` opens
a tmux or built-in member’s terminal full screen. Ctrl-g leads back.
For a Herdr member or another host without a terminal view, `z` opens the
conversation. Inside tmux, `z` uses the tmux binding even when tmux runs
inside Rex.
Herdr focus is unavailable. Standalone `z` opens the shared conversation
for members without a terminal view and Esc returns.
The header names the target and effective action; custom bindings retain their
actual argv. `z` is not tree navigation.
New member shows Name, AI tool, Model, Effort, Host, Session, Squad and Keep
(Saved/Temporary); Effort appears only when the tool's driver lists efforts, and
Session appears for hosts with a session placeholder, including tmux and
Rex, except Herdr and the built-in terminal. In **More**, choose **Host** and **Session**.
Rex defaults to the squad name or `common` outside a squad. Choose a session
reported by Core or type its name to use it or create it. If Rex is stopped,
open Rex before starting a new draft. Check **Settings → Hosts** for driver approval.
↑↓ move through the fields and the Cancel/Create buttons, ←→
change a listed (▾) field or move between buttons, and Tab does nothing. Enter opens a
listed field's list (Esc closes just the list): type to filter, and
the last row takes free text (a model id, a session, or a new squad created with the
kept member). Model and Effort lists come from Core's `drivers.models`, else from
observed models; "(provider default)" omits the option. Host labels and session suggestions arrive separately from Core
so you can fill in the form while the board checks hosts. Defaults use public observations in the selected squad, with the
model chosen only within the selected tool; changing tool clears model and effort.
Outside a squad, with no location/session, Host starts
at the first `builtin`/`ok` published host with a launch template, and Session at
`common`. The form previews the literal commands (`tmt run [--host pty] [--model M]
[--effort E] NAME TOOL`, then keep and squad commands); Create runs them with no
separate review. Display and Copy use `tmt` when PATH resolves to the board's Core executable,
otherwise its full path; execution keeps the exact executable. Temporary locks Squad to Common pool; returning to Saved restores the prior
squad. No existing identity is reused deliberately, and Core rechecks every launch.
The first AI tool choice, "None · plain shell (no AI)", starts a plain CLI: Model
and Effort hide, a Command row takes the program and its arguments (split like a
shell, never through `sh -c`; blank runs your `$SHELL`), and the preview shows
`tmt run [--host pty] NAME PROGRAM…`. Such a member reads `▪ shell` with `—` for TOK
and Digest and its program in Model; it has no chat (Enter and `z` open its terminal)
and receives no messages until an AI agent starts and binds in that terminal.
A clean start on the built-in host closes the form and opens the member full screen.
`z` on a built-in-host member does the same: its terminal fills the board under one
header row (state, Digest, members, sessions, Checklist, Pages) and every key goes to the
program except Ctrl-g (the `member-back` action), which returns to the board. A paused
member or an agent that ended shows a dialog to resume, start a new session or open a
shell there; Esc hides it. After a reboot, the board asks once per run to resume the
offline members the built-in capture names: `⏎` resumes the selected one, `n` starts a new
session, `a` resumes all that can be, and Esc is Not now. A member with no folder, or that Core
refuses, shows the reason on its row. `z` on a listed offline member that can still start
reopens the ask.
On a member on any host, `t` opens an extra terminal (a login
shell in its working directory, at most 8) listed under it as "Terminal N"; select one to see
it live on the right, click the panel or press `⏎` to type into it (Ctrl-g returns to the list), `z` for full screen and
`x` to close it, which asks first while a program runs there and names that program when Core
reports it. The panel's status line names the shell Core reports. An ended terminal stays greyed
until `x` removes it or the board restarts. An agent started there with
`tmt run` or `tmt resume` gets a row of its own and joins the member's squad, when it is in none
and the member is in exactly one; the last line says so. The focused panel has a `▸━` rule and a `typing` note;
an unfocused panel offers `click to type`. Drag there to select text and copy on release;
double-click selects a word and triple-click a line. The panel owns mouse selection even when a
program asks for mouse input; Ctrl+C still reaches the program. Every other member opens on its chat,
where Enter composes as for a tmux member. In the full-screen member frame, a left drag selects and
copies while program mouse mode is off. While a program asks for the mouse, Ops ignores a plain
drag (only the wheel reaches the program); use your terminal's selection bypass (often Shift,
Option in iTerm2) to select. A failed or uncertain launch keeps the draft; never retry before checking public
state. Esc, Cancel or a click outside hides the form or its template editor with what you
typed. Press `n` to reopen it and choose Discard to drop the draft. Back steps from
the template to the form. Esc during a launch or template save hides the form while
the operation continues. The status line reports progress and then the result.
Press `n` to reopen the form on that result. A created member whose squad add
fails remains visible in Common pool with its repair command.

`e` on Host or a button opens its launch template, also available from Comma Settings
→ **Launch templates**. Click a host or use ↑↓ to select it. Core default uses the
published command, Ops override uses your saved command and Copy only gives
you commands to run. Enter opens the JSON argument list. Tab moves to Save
template, while Enter from the text moves to Back. Esc keeps the draft.
`ctrl-r` immediately removes that host's override and restores its published behavior.
`{session}` and `{command}` occupy whole argv words. Other host-script braces stay
literal. The command slot is one shell-quoted command string consumed once by the
host. Overrides live in `[launch.<host>].argv` and save with Config's normal conflict
check. A host with no template stays copy-only: Create becomes Copy commands and gives the foreground launch
and, for Saved in a squad, a separately labelled add command to run after creation.
Temporary copies only the launch line. Copy never creates an identity or membership.

The **Bindings** row in Settings (`,`) lists every admitted key, including unassigned
keys, its effective command and winning global/host/section source. Press `/` and type
a key or preset name, then Enter to jump. Enter on a key edits the command.
←→ move the caret. ↓ reaches Scope, where ←→ choose the destination. ↑ returns to
the command. Tab switches between the two fields. A masked lower-scope edit names
the binding that still wins. Save publishes through Config. Esc keeps the file unchanged.
`r` removes only the selected authored override and reveals inheritance. The `z`
presets offer Focus agent, directional Swap beside board, or Custom command. A swap keeps the board focused and exchanges the
neighbour into the selected agent's old slot; select the displaced agent to
reverse it. An agent already beside the board stays put. Swap refuses unsupported
hosts and missing neighbours. Custom commands pass `{pane}` and the verified
`{board_pane}` as single argv values without a shell; `{{` and `}}` quote literal
braces. Explicit bindings retain their meaning in the list and conversation.

Run, Open and Copy templates accept public row scalar paths such as
`{row:/pane/id}` and `{row:/fields/pr_link}`. Paths use JSON Pointer escaping:
`~1` for `/`, `~0` for `~`; an explicit array index selects one scalar.
Strings stay strings; numbers and booleans become one literal value (`0` and
`false` are valid). Objects, arrays, null, missing and failed fields refuse with
the parameter name. Receipts, request bodies and replies are never parameters.
Existing shorthand and custom field names keep their meanings.

The editor and Help show the same held parameter inventory, including type,
source and availability. Page keys or the mouse wheel scroll the preview without
changing the command; opening another command starts at its preview. `{ops:/runningDriver}`, `{ops:/driverSupport}` and
`{ops:/resume/observedModel/model}` preserve the documented public Core
observations; they do not prove a live runtime or current model. Selected-occurrence
`{ops:/squad/name}`, `{ops:/squad/roomId}` and
`{ops:/timers/active}` / `{ops:/timers/total}` use held Ops projections; an
unread timer snapshot is unavailable, never zero. The preview is an opening
sample and executes nothing. A valid command may save with an unavailable-preview
warning; execution resolves the current admitted row and held observations and
refuses a missing value. The UUID remains the target; Core revalidates effects.
Every filled Run argument stays one argv element with no shell expansion, and
`{board_pane}` remains separate caller evidence, never an agent field.

`ctrl-r` refreshes without discarding entered text. `/` searches. `?` help and the
footer use the same effective binding table as dispatch: defaults, global `[bind]`,
host overrides, then section overrides. Compatible explicit bindings keep their
meaning, including an explicit `f5 = "refresh"` binding. `D = "unbound"` removes the default
binding of `D` (in `[bind]` it applies to every scope; in a host table, to that host); the footer,
help and keycaps then show nothing for it. A key no scope binds by default gets a notice instead.
The **Squad settings** sheet (`,`, then **Squad settings**) lists each action's key under
`keys` and changes it for you (Enter edits, `r` restores the default). In any Settings or
Bindings edit, Esc closes the prompt and keeps its changed text for that setting: Enter on the
same setting reopens the draft, and Ctrl-U clears it. Saving
drops the kept text. Saving a new key writes `[bind] NEW = "<action>"` and, when OLD was a default key, `OLD = "unbound"` (an authored OLD entry is removed); `tmt ops sq config set keys.<action> NEW` does the same.
Whole optional hints drop when space is short; help remains available.
Menus, completion and editors own their keys and consume close without replay.
Their Esc back action cannot be rebound. At the base list, Esc clears an active
launch scope through the effective `clear-scope` binding; otherwise it stays put.
Esc and Ctrl-C cannot be authored as bindings.
Default `q` quits the board body, closes or backs out of an overlay, and types in
an editor; Ctrl-C quits globally. Rename, remove, annotate and view-reply have no
default `r`, `d`, `a` or `v` binding; authored bindings can still use those actions.
The configurable Talk and Measure hints live on the pane strip rather than in the
footer. A shortcut unavailable in the current scope stays visible and disabled;
loading, overlays, active search and typing disable the strip controls as well.
Reader focus keeps mouse tab selection available. Explicitly unbound shortcuts
show no fabricated key. Pointer controls use only their current visible rectangles.

Press `F12` outside an editor, dialog or terminal to toggle frame statistics
for this session. A configured F12 binding takes precedence. The footer shows
paint time, frame bytes written over the past second and time from handling
the last input batch to having its frame ready, before terminal output.
On narrow boards P means paint and I means input. Notices take priority.
Statistics update with existing frames and never wake an idle board.

`DEGRADED` means three consecutive terminal writes each took at least 33 ms.
Only animation updates are spaced further apart, with a 100 ms minimum delay.
Three faster writes or two seconds without a write restore normal pacing.
This protection also works when statistics are hidden.

With Agents tree focus, `s` opens Add agent. Configured bindings take precedence.
You can also use Manage on a squad or the Common pool. Choose Scan to list
running agents on the caller's host (or its tmux socket in a popup). Use
`r` to rescan. Incomplete results cannot be bound. Select a pane, choose
a temporary or saved binding, then enter a new name or an exact existing
identity UUID. A name alone never selects an existing identity. Check the
pane, socket, identity and lifetime before choosing Bind. Core checks the
original observation again when binding.

Esc hides the candidate list, binding options or name field. Reopen with
`s`. Esc at confirmation returns to the name field with the draft intact.
Use Back to change the binding options or choose another candidate.

Discovery supports tmux and approved Herdr drivers. For a Herdr approval
gap, the scan suggests `tmt driver install herdr`. An observed host agent name
is display only. Binding reports the host’s naming outcome when available.
Runtime hints and recorded state do not prove readiness. Binding does not
install or start a runtime, extension or hook.

Resizing cancels an open binding review. Enlarge a clipped terminal before
confirming. Add agent lists the last 16 binding outcomes for this session.
Select an outcome to see it again. Nothing replays or rolls back automatically.
The board requests a fresh roster after binding. Check an uncertain result
before making a new attempt.

On a live terminal row, `e` renames the terminal until it closes. Clear
the field and press Enter to restore its default name.
