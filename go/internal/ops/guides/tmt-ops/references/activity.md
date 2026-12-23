# Home, Activity and token usage

Read when you use the Home dashboard, the Activity tab, Digest time or its owner, observed token usage or observed age.

## Live board

Unicode terminals offer Flow by default. At 88 columns and 26 rows or more,
Agents, Activity’s Usage view and Flow share a usage panel. Click **Range** in Usage or Activity, or the arrow
by TOK or BURN. The same range applies across all tabs and named views.
Choose 60s, 5m, 10m, 30m, 1h (default), 3h, 6h, 1d, 7d or 30d. Unbound
`W` cycles the five short ranges through 1h. The board saves the choice
in `board.live_window`. Older activity fades as it approaches the cutoff.
Click **Providers** or **Agents** to switch the panel. Provider quota
and exhaustion estimates depend on available readings. A missing reading
does not mean zero.

A fresh token gain sends `━━▸` across the divider. Its right side shows
message history even when no new messages have arrived. `MSG` counts talks and replies, oldest first.
Through 1h the cutoff is exact. Longer ranges include the whole first
UTC half-hour bucket and show `~` and a rounding note. `OBS` shows
increases observed over the selected window while the panel or Flow is
visible. At 120 columns or more both fit. On smaller panels OBS takes
the place of history when there are new messages. Their counts overlap.

The large digits count toward each new reading. On Agents and Activity,
a highlight sweeps across the small bars when the board observes work,
recent session activity, incoming or outgoing messages, or new token use.
It brightens the existing bars without changing their height or background.
The sweep stops six seconds after the last observation. On truecolor terminals
the newest bars glow gently until 30 seconds have passed. At rest, older
bars stay dimmer than newer ones.

Press `3` to open Flow when the key is unbound. The figures,
routes and graph share the selected range. Live sorts routes by recent
activity, while History sorts by volume. A moving dot
marks a fresh increase. Brighter, thicker segments follow the chevrons.
Busy routes have more frequent chevrons. Hover over a path to trace its
sender, receiver and count. Click to pin it, then click again to unpin.
Press `H` to switch between Live and History, use ←/→ to page and press Esc to return.
Use [Settings](keys.md) for the classic layout or to turn off motion.

Select **Lines** or **3D Globe** at the top right. Space, `[` and `]` switch
views directly when available. Unbound `v` opens the view menu. Both use the same observations. The choice lasts for this
board session. Small terminals fall back to the line chart or route list.

- **Lines** shows senders on the left and receivers on the right.
  On graphs with room for two rows per route and at least 72 columns,
  a branch above each receiver shows messages waiting in Digest. Each
  diamond is one message. An ellipsis means the queue continues beyond
  the visible diamonds. The count covers the entire queue. Click a branch
  to inspect it. Unbound `h` includes receivers outside the current graph.
  With motion on, waiting diamonds pulse in place while deliveries travel.
- **3D Globe** projects agents onto a transparent sphere. Match the
  letters to the names at the sides. Comets follow directed routes. A
  solid dot marks a fresh delivery. Hollow diamonds and fainter trails
  show the far side. Click the rotation arrows or press ↑/↓ to turn the
  globe in 15° steps. Each page fits up to 64 distinct agents, fewer on
  shorter screens. Both ends of each route stay together. Positions follow
  identity order, so distance on the globe does not measure message volume.

Hover highlights a route without pausing motion. Click a member name to open
Talk. On the globe, moving points reveal short conversation excerpts. The
pointer lights up nearby phrases. These come from listing previews matched
to a visible sender, recipient, direction and time bucket. No message body
is fetched. Before sharing your screen, press `c` in Globe to hide excerpts
and clear the preview cache. Press it again to show them.

## Home dashboard

The Agents Usage band and Measure view are the shell's dashboard. The flat agent rows and Digest counts follow
saved hiding and launch scope; shell attention remains global. The shell keeps online/blocked observations and the global checklist todo total
visible across tabs. The todo total includes each squad room list and deduplicates
exact room/member conversation lists, independent of search or viewport; a Common-pool member has no room list.
Complete totals read `○ N todo`, including `○ 0 todo`; a partially observed total
reads `○ N todo · partial`. No answer yet reads `○ … todo`, and unavailable
observations read `○ — todo`, rather than a false zero. Search, sorting, expansion,
refresh and reload retain exact room/identity selection. A hidden or removed
selected target cannot redirect an operation to an adjacent row.

The longest-window usage line uses the configured global token window. Identities
in several sampling squads count once with the better-covered observation.
Missing differs from measured zero; incomplete totals/shares carry partial
coverage, and a zero total has no share. Sampling off supplies no token values.
Model attribution is best effort. Provider limits and sampled history reuse the
existing bounded observations; reading sends and acknowledges nothing.
Public `tmt ops sq ls --tab all --json` retains its aggregate document.

Select a squad to inspect its lead-first MEMBER / STATE / TASK / NEXT ACTION roster,
supplied usage facts and timers. Agents uses a 47% list in Side layout; Auto stacks
below 120 columns and uses a single focused pane when the usable budgets do not fit.
The table reserves one range/total/more row. Use named controls or Manage to add members,
set or clear the lead, rename, pin or open Timers. Add member and Set lead list the agents to
choose from; typing filters. `N` creates a squad from a name, optional lead and explicit members.
`m` arranges an agent in the tree; Actions → Move to squad changes its squad or, with Also join, adds a second one.

Membership reviews show what changes. Rename uses the UUID and expected-name
check; `c` copies the reviewed command.
Management reviews show names and timer impact, and act on exactly the agents and squads
they were opened for. Non-destructive reviews open on the apply button, so Enter applies what was
reviewed; Leave squad and Close and delete open on Cancel, except the choice `x` opens
for a squad member, which starts on Leave squad. ←→ move between Cancel and
Apply, ↑↓ and the page keys read, and Tab does nothing. Clipped or stale Apply controls
cannot submit. Pending prevents repeated applies.
Esc, Cancel or a click outside hides a management form and keeps what you typed or
reviewed; the same key reopens it, titled with its target, with Discard beside Cancel to
drop it. ↓ past a field's last line reaches those buttons, ←→ move between them and ↑
goes back. Member actions reopen only from the Agents list. One draft is kept at a time:
starting a different management form drops it, and the status line says
`Dropped the kept <form> draft.` New member and Edit drafts are the exception: each is
kept on its own. `n` always opens New member, and Edit on the same row reopens that
row's draft. Typing on a button of a management form continues in its field.
Edit keeps its own frozen target and uses the shared
form keys: ↑↓ fields/footer, ←→ choices/buttons or the text caret, Enter opens a
choice list or activates the selected button, and Tab does nothing. Esc closes a
choice list first; Esc/Cancel on the form keeps it. Reopening offers Discard. A
changed original target never retargets the kept draft: it opens with Cancel and
Discard and no Save. A target that no longer exists drops its draft, and the status
line says so. Saving a changed AI tool,
model, effort or context restarts the member in its own place and closes the form: its
row shows the progress, on every board. A working member waits for its turn to end;
Actions then offers Restart now and Cancel restart. A failed row says why when it is
selected; Edit or Retry restart tries again. Restart agents… on a squad's Actions does
this for several members, one after another.
A member that still runs in a pane which lost its mark shows `◆ needs you`, the pane and
the command to run there, and counts as Waiting; Actions copies the command. Until that is settled the board neither
resumes, moves nor restarts the member.
Results retain per-item success/failure and explicit repair guidance, with no
automatic retry; Enter or Esc closes a result. Leave squad removes membership, not an identity, process, draft or history.
Source timers pause before leave; re-add/reassign never resumes them. Explicit
Resume is separate.

Squad rename keeps its room UUID, moves Ops metadata/config and leaves cron jobs
and counters keyed to that UUID, preserving c-ids and pause. A second-step failure
leaves the confirmed room name intact and reports a repair command. Use that
exact command to repair; do not roll the room name back or blindly retry.

## Digest time

`tmt ops sq digest <member> [duration|off] [--squad <name>] [--json]` shows, sets or clears
one active member or lead policy. The member itself, a lead of its squad, every
agent with a lead's rights (`tmt orch leads`) and the user may show, set and clear it, the same rule as for `tmt digest <member>` and
`tmt orch focus`; the owner is the user (Core's `user.name`, set
with `tmt ops sq me <name>`). Human output names the member. JSON includes `member` (the
resolved name) and `identityId` (the UUID), alongside the policy fields.
Use whole `s`/`m`/`h` segments from **1s through 24h**, such as `30m` or `1h30m`.
Zero, negative and larger windows are refused. Omit duration to inspect; `off` clears.
Running it again replaces the window against the observed revision. A revision
conflict says to reload and retry; there is no automatic retry or recurring cadence.
Core owns digest and held items; Squad stores no policy. The command passes through
Core errors, including when an older Core has no digest operation. Digest delays
ordinary deliveries; owner and urgent messages can still interrupt.

## Provider and agent usage

The Agents page shows a Providers and Agents panel when there is room. Click
**Providers** or **Agents** to switch it and `‹ ›` to turn its pages. `~` marks a
lower bound. Press `W` or click the window to change it. The command below prints
the full list.

`tmt ops squad rankings [--json]` lists every provider and every agent with usage
in the saved board window. Coverage counts reporting agents across the board.
Partial totals are lower bounds. A dash means no reading.

JSON includes `window`, `coverage` (`reporting`, `expected`, `partial`) and
`providers` and `agents` in descending token order. Each row has `id`, `name`
and `tokens`. Providers with unknown usage have `tokens: null`. The agent list
includes only agents with observed consumption.

## Reminders

Open **Activity** and click **Reminders**, press `5` or use **Go to**.
`✓ On` and `○ Off` show each rule’s state. Boards at least 110 columns wide
show the selected rule beside the list. The board is read-only. Manage rules with
`tmt digest rules list|show|set|delete --team <team>`. See each command’s
`--help` for its arguments.

Use `[` and `]` to switch teams and `r` to refresh. Press `/` or click
**Find** to search by name, recipient, rule ID, trigger, `is:on` or `is:off`.
Click a rule or use ↑↓, `j` or `k` to inspect it. Numbers distinguish clipped
or duplicate names. Use the rule ID for commands. Scroll details with the
wheel or Page Up and Page Down. Press `?` for help or Esc to return to Activity.

When the team has timers, press `o` or click **Other rules**
to inspect them. This view is read-only. Use the arrows to select, Page Up
and Page Down to read details, and `r` to refresh. Esc returns to your
reminders. Manage these rules and other advanced definitions in the CLI.

Counts cover the last 24 hours. Timers show
runs, queued requests and skips. Queuing does not prove a wake. Last run
shows the latest recorded timer evaluation by scheduled UTC minute.
A dash means no measurement is available.

## Activity tab

Press `2` for **Activity**. Use `[` and `]` or Shift+Tab and Tab to cycle
through visible pages in either direction. The shortcuts stay the same
when you hide a panel. Click a page name to go there directly.

- `P` **People** shows recipients and their effective delivery settings.
- `M` **Routes** shows who can reach whom. Use `v` to switch between the
  matrix and busy pairs. Select a pair to compare both directions.
- `R` **Rules**, `J` **Jobs** and `O` **Owner** open the corresponding
  schedule, job list and Digest owner controls.
- `S` **Savings** compares deliveries, estimated avoided input and waiting
  time over 1d, 7d or 30d. Use **Usage** to inspect the token chart for
  the shared live range. Space switches between Savings and Usage.

Activity compares interruptions with and without Digest for the labeled
report period. The list-price estimate uses only priced members. A partial
amount excludes unpriced tokens. If those members account for all the
estimated savings, the amount reads **Unavailable** and the summary shows
the unpriced token count. A decrease in wakes alone gives no dollar amount.

On a supported route or in Savings, `t` compares batching intervals. The
estimate covers the recipient's incoming traffic across all senders. Trying
a different interval does not change delivery. Review the draft and confirm
the Core preview to apply a rule.

In **People**, a leading `≥` marks a lower bound when some usage or
savings data is missing. The `all` row shows a positive HELD total only when
every agent has a current count. A blank HELD cell can mean zero or unknown.

The context panel is never focused. For the selected agent it says why the agent
behaves as it does: only settings a rule or person changed, each with the rule that
set it, then "Everything else is the default." and how the agent affects others.
For a matrix cell it says whether sending is allowed, this hour's count and limit,
and the receiver's batch. For a rule it says whom the rule applies to, when, and
what it sets; the agents it applies to are marked ▌ in the list and the matrix.

In People, `h` opens HELD for the selected agent, `w` opens **Why**, `/` filters
and `i` shows the estimate basis. `f` focuses the selected member for an hour and
`F` ends focus.

The matrix shows the selected agent's squad; `s` switches squad or Leads. Column
heads name the agents. A cell reads `✓ N` (can send, N messages this hour),
`◷ N` (waits for a batch or a person) or `✕` (blocked). Arrows select a cell, Esc
returns the context panel to the selected agent, and `x` expands or closes the
matrix. Limits count both directions together from Core's window start. `a`
previews a temporary allowance for a blocked direction and `r` previews releasing
a held pair. When routes are unavailable, `r` retries the read.

**Rules** shows
one line per rule: its mark, name, who, when and what it sets. Ended one-off rules
fold into an "N ended ▸" row. `n` creates a rule, Enter edits it and Space toggles
it. Press Ctrl+P for recipients or Ctrl+T for hours. In the hours menu, press
`e` to set custom days and times. **Use hours** updates the draft.

Use Tab, the arrows or the wheel to reach fields on a short board. Home and
End move across the whole value. Ctrl+U clears back to its start. Each text
field accepts up to 1024 bytes. Preview returns to a field that needs fixing.
The board applies only the exact Core preview you confirm. A conflict keeps
the draft so you can reload and preview again.

Jobs uses the existing cron actions. Enter shows the selected job's message,
`p` pauses or resumes it, `x` runs it once and `e` edits an Ops job. A job managed
by `tmt orch job` stays read-only on the board.

Recent attempts lists the runs Core recorded, and the latest scheduled start of each
job that failed before Core accepted its message: `✕` with the error code. Until the
job runs again, its state is `✕ failed` and the detail pane shows the failed time, the
code and the cause. **Next** is when the clock tries the job again. It does not retry
the failed time, except a time that a hold kept back: that one it tries every minute.
A clock that stopped or lost its lease records nothing.

A [check job](cron.md#check-jobs) also shows what it found last: `✓ ok`, `! alert` or
`✕` with the error. The list has a **LAST CHECK** column when a check job is listed. In a
narrow list, the state column shows this result for a job that is ready. `needs approval`
means that the user must run `tmt orch job approve`, and `late` that a passed time has not
run yet. While the user has approval off for all check jobs, the heading starts with
`approval off`, and `✓ unapproved` marks a check that is ready and runs without an approval.
The detail pane shows the evaluator, the last finding and what it used; Enter adds the full
result under the instruction.

### Digest owner

`c` opens the deck's **Owner** page. With none chosen, `o` (or
Choose agent…) lists agents; choosing one prefills a Talk with the owner's rules, which you
send or discard. The view shows your last exchanges with the owner; Enter opens the Talk
composer to it. The owner reads `tmt digest usage`, `decisions` and `status` and proposes
changes with `tmt ops squad digest suggest --plan <plan> --set FIELD=VALUE [--note TEXT]`
(fields: `state`, `receiving` as `auto|direct|batch:<minutes>|urgent|hold`, `sending`,
`routine`, `talkLimit`; `inherit` removes one). Only the current owner may suggest, Core
previews each suggestion to check it, and nothing changes until you act. Each one becomes
a card saying which plan, what changes and whom it affects. `a` or Apply runs the usual
preview and confirm; after Apply the card records that the owner suggested it. Delete or
Dismiss drops it. A plan changed since the suggestion is refused by Core and the card stays.
`tmt ops squad digest suggestions --json` lists the owner and its open and settled cards.
The owner may review on a schedule with an ordinary Ops timer; it never applies changes.

## Observed token usage

The selected squad's usage disclosure shows completed-request tokens from public
Core history and acquired observations in its configured windows (default
**1m / 5m / 1h**). The workspace uses those observations independently of the CLI
row grid. CLI presets and custom columns can name `usage.w1`, `usage.w2` and
`usage.w3`; one-shot `sq ls` has no window history, so JSON keeps those column
descriptors without usage values and text omits the board-only sources. Changing
the active window affects the acquired summary, not a second member grid.

Input and output count once; cached input is already included in input, and
normalized reasoning in output. Mixed providers sum reported token units, not
cost or interchangeable text volume. Model attribution is best effort: a
mid-session model change attributes retained observations to the current model.
Counters update at request completion and are observed every 5–10 seconds,
not while a model writes. On entry, the board reads closed core history for up to
one hour and continues from its included counter watermark. It stores no separate
usage history and computes no money estimate.

Team enables observation; crew, pr-queue and minimal keep it off by default.
Common pool omits this named-squad meter. Choose **Range** in Settings or use
the bindable `token-window` action (no default key) to open the global live
range picker. It writes `board.live_window`. The named-squad summary uses
`board.token_rate.window` separately. A squad override wins over the shared value.
The live label names the configured window and the live number is a token total. Configure exactly three distinct ascending whole `m`/`h`
durations, from 1m through 24h:

```toml
[board]
tok = "1m/5m/60m" # for example, "5m/60m/24h"

[board.token_rate]
enabled = false
every = "5s" # 5s through 10s; independent of board.refresh
window = "1m" # persisted summary window; falls back to the first configured window
reduced_motion = true

[squad.checkout.board]
tok = "5m/60m/24h" # overrides the global windows

[squad.checkout.board.token_rate]
enabled = true # individual keys override global policy and layout preset

[bind]
u = "token-window"
```

`–` means no usable observed interval for that member; a baseline alone is not
measured zero. Covered readings, including measured zero, are numeric. Known nonzero history
deltas also show as partial lower bounds even without continuous coverage;
zero without coverage stays unavailable. `~` marks
a window longer than available coverage or with missing evidence. Windows beyond
one hour include retained board observations when available; partial history
shows the covered total. Core rollups crossing a shorter window boundary are
excluded whole rather than prorated. Unreported members are excluded from
totals and make the total approximate; `?` lists never-reporting members.
Resets, new sessions, invalid counters, gaps and failed reads rebaseline without
inventing tokens. Refreshing the retained usage source keeps older board observations without
bridging uncovered intervals.
Changing the observation policy starts fresh observations; core history seeds again
on the next admitted source entry.

While the usage meter is on, Agents shows the selected provider quota on each
Usage row. Click 7d/5h in its heading, or use the usage controls (the Usage chart entry of the actions menu, a click on the usage strip, or a key you bind to `usage-controls`; ↑↓ change the
control and stop at the first and last, ←→ choose a value or bar, Enter opens or applies); changing quota never changes the token chart or rereads
Core. Bars and percentages are neutral. The rate uses the last 2h of observed
quota changes, divided by actual source elapsed time; its arrow compares with
the preceding 2h. Chart Time per bar/Range controls do not affect either horizon. A reset
or percentage drop starts a new suffix. Fewer than two observations or less than
30 minutes of spacing means `—`; an unknown prior rate shows no arrow.
Only a positive known rate projects depletion. ◆ marks a projected runout before
reset; otherwise a known projection says `on pace`. Only ◆ is colored. Missing,
stale or reset windows remain unknown, and small widths omit whole fields rather
than clipping numbers. Quota Details retain full source, reset and projection
values. A footer-only balance does not claim an API-backed two-hour rate.
A driver with two or more provider accounts gets one Usage row per account, such as `Claude · work`,
with that account's tokens and quota; seats that report no account read `Claude · unknown account`,
a row that exists only while such a session is live. A Digest allowance row of an account projects without its spend.
One account, or none, reads as the plain driver, exactly as before. The label is display text and the
account key is never shown.

Digest keeps its existing account meters: fill follows remaining percent and
warnings remain independent of fill. Its held weekly pace compares recent use
with the six-hour baseline; a short window never borrows weekly pace. Numbers use
provider session reports or captured statusline footers through Core
`check --capture-only`; reads send nothing. A sample older than 2h is unavailable,
never an old percentage. The board samples only while open.

Digits count with cubic ease-out for at most 600 ms; reduced motion and summary
window switches show the exact value immediately. Eight bucket-aligned bars show
observed totals by slice: blank is no evidence, ▁ is measured zero and ▂–█ scale
nonzero values. Narrow boards drop the trend, then shorten the unit. The active
window label stays next to the meter values; lead/attention text clips if needed.
Only a terminal too narrow for the compact meter hides it. Without a
covered reading it shows `–` and a dim `no usage reported yet` line. Cycling the window still
saves the shared choice, updates the effective label and posts the window in the board notice. `?`
explains the totals, best-effort coverage, switch order and `tok` configuration.
Whole-hour labels use `h`, so 60m displays as `1h`.
Hover highlights the whole meter group. Hovering one bar temporarily replaces the
number and label with that slice's token total and age, e.g. `18k tok · 3m ago`;
observed zero reads `0 tok`, and no evidence reads `–`. Ages measure from the
slice's end: `now` below one minute, minutes below one hour, then hours. The readout keeps
its fixed width and the hovered bar uses text colour. Leaving restores live text;
there is no popup. Keyboard operation remains available without mouse motion.

## Optional observed age

The user can configure observation per squad; the threshold defaults to 30
minutes. Team enables it by default; the other layouts disable it:

```toml
[squad.product.reminders]
enabled = true
stale_after = "30m"
```

The threshold accepts whole `s`/`m`/`h` durations from 1 minute to 24 hours.
The first observation starts a grace period; existing work is never backdated.
Missing or unreadable notes, unavailable cache and rollback clocks are unknown.
Cache loss/corruption starts a new period; config edits do not reset age.
Disabling stops observation; after re-enabling, surviving fingerprint matches
keep their first-observed time. Disabled observation does no cache work and
never creates a notebook. Observation belongs to the unchanged task/state fingerprint, not an authoritative
blocked-start time. Disabled or unavailable evidence supplies no age. Request
ages use the real inbox timestamp; pending-only rows have no request age. The
workspace retains these data distinctions without the former Notes-pane or
lead/HOME-tab placement.

The row's age changes only when its raw task/state changes; links, notes and
provider refreshes do not renew it. `activityAfterUpdate` records relevant
observed PR link changes, successful current `github-pr` state transitions to
open/merged, a submitted member final, or an authoritative idle transition in
public `session.activity` after the task/state update. Ordinary `ls` and board
reads retain that idle evidence; the reminder never probes live presence or
uses self-reported activity. Cold provider data and bounded room history can
miss transitions. Idle is never guessed from silence or offline presence.

With Ops extension hooks enabled (`tmt extension hooks enable ops`) and
the provider hook installed through consented `tmt setup`, Squad may add one
informational line to the lead's next turn, including SessionStart context.
It never emits at Stop. Enabling reminder settings installs no hook. Start
observations with `tmt ops sq ls` or the board: a cold cache stays silent. Disabled,
fresh, already-claimed and non-lead cache checks call no core and take no room
lock; warm candidates revalidate the current config, room and sole lead. The
best-effort preflight examines at most 128 cache-directory entries per call.

A reminder names stale notes or counts/names stale rows with relevant activity.
The line is sanitized and at most 240 characters; one invocation has an aggregate
300 ms budget including child cleanup, capped by the host's earlier deadline.
No provider or network runs in the hook. The host isolates the hook's process
group, and nested public reads remain in it so timeout cleanup reaches them.
Context calls require an isolated process group owned by the extension.

One claim bit per content generation is atomically published before handoff,
after the hook's Core session has stopped and its line is written, and only once
its own budget can no longer cut that line; until then the room lock holds the
claim and an unpublished claim is dropped. Concurrent calls share the nonblocking
room lock. A lost handoff, crash or host cutoff after publication can lose a
reminder; it is never blindly retried.
At-most-once applies while the cache survives: loss/corruption restarts grace,
and changed content starts a new generation. This is best-effort context, not a
notification queue. Board reminder-setting controls are a separate slice.
