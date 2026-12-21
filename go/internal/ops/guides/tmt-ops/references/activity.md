# Home, Activity and token usage

Read when you use the Home dashboard, the Activity tab, Digest time or its owner, observed token usage or observed age.

## Live board

Unicode terminals offer Flow by default. At 88 columns and 26 rows or more,
Agents, Activity’s Usage view and Flow share a usage panel. Click **Range** in Usage or Activity, or the arrow
by TOK or BURN. The same range applies across all tabs and named views.
Choose 60s, 5m, 10m, 30m, 1h (default), 3h, 6h, 1d, 7d or 30d. Unbound
`W` cycles the five short ranges through 1h. The board saves the choice
in `board.live_window`. Older activity fades as it approaches the cutoff.
Click **Rankings**, Providers or Agents or press `4` to switch rankings.
Rankings is dimmed while the panel is hidden. Provider quota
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
set or clear the lead, rename, pin or open Timers. `N` creates from a name, optional lead and explicit members.
`m` arranges an agent in the tree; Actions → Move to squad changes its squad, and `tmt ops squad add` joins a second squad.

Membership reviews show what changes. Rename uses the UUID and expected-name
check; `c` copies the reviewed command.
Management reviews freeze exact room/identity UUIDs and revisions and show timer
impact. Non-destructive reviews open on the apply button, so Enter applies what was
reviewed; Leave squad and Close and delete open on Cancel, except the choice `x` opens
for a squad member, which starts on Leave squad. ←→ move between Cancel and
Apply, ↑↓ and the page keys read, and Tab does nothing. Clipped or stale Apply controls
cannot submit. Pending prevents repeated applies.
Esc, Cancel or a click outside hides a management form and keeps what you typed or
reviewed; the same key reopens it, titled with its target, with Discard beside Cancel to
drop it. ↓ past a field's last line reaches those buttons, ←→ move between them and ↑
goes back. Member actions reopen only from the Agents list. One draft is kept at a time:
starting a different management form drops it, and the status line says
`Dropped the kept <form> draft.` Edit keeps its own frozen target and uses the shared
form keys: ↑↓ fields/footer, ←→ choices/buttons or the text caret, Enter opens a
choice list or activates the selected button, and Tab does nothing. Esc closes a
choice list first; Esc/Cancel on the form keeps it. Reopening offers Discard. A
changed or missing original target never retargets the kept draft: it remains
accessible through Cancel and Discard, with no Save offered. Closing a running Save only hides it;
reopening shows that same operation/result, never another launch. Explicit
authored switch-tool bindings retain their review.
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
one active member or lead policy. Showing, setting and clearing all require the
user or the current squad lead; the owner is the user (Core's `user.name`, set
with `tmt ops sq me <name>`). Human output names the member. JSON includes `member` (the
resolved name) and `identityId` (the UUID), alongside the policy fields.
Use whole `s`/`m`/`h` segments from **1s through 24h**, such as `30m` or `1h30m`.
Zero, negative and larger windows are refused. Omit duration to inspect; `off` clears.
Running it again replaces the window against the observed revision. A revision
conflict says to reload and retry; there is no automatic retry or recurring cadence.
Core owns digest and held items; Squad stores no policy. The command passes through
Core errors, including when an older Core has no digest operation. Digest delays
ordinary deliveries; owner and urgent messages can still interrupt.

## Reminders

Open **Reminders** with `5` on the live board or choose it in **Go to**.
Use `[` and `]` to switch between available teams and `r` to refresh.
Press `?` or choose **Help** in **Go to** for this tab’s shortcuts.
Press `n` to name a rule for the whole
team or one agent. Use Tab to move and arrows to change choices.

In **Send to**, press `/` or click the name between the arrows to search
by agent name or identity ID. Press Enter or click a result to choose it.
Esc returns to the form without changing the recipient. The arrows cycle
through agents and **Whole team**. If a saved draft shows **Unavailable**,
either arrow opens the picker and leaves the old recipient selected until
you choose a replacement. Check the agent ID in the review before saving.

- **Timer** accepts `Daily 09:00`, `Weekdays 09:00` or a five-field cron
  expression. Choose a time zone and review the next scheduled time.
- **After compaction** adds the message after notes in verified Claude and
  Codex compact starts when space permits. It does not wake the agent.

Press `/` or click **Find** to search this team by name, recipient, rule ID
or trigger. Type `is:on` or `is:off` to show only enabled or disabled rules.
Use the arrows or wheel to choose a result, then press Enter or click it
to jump to the rule. Esc cancels. A parked draft stays with its original
rule.

Click a rule or select it with the arrows, `j` or `k`. Home and End jump to
the first and last rules. When the list scrolls, the **Name** heading
shows the selected rule’s position and the total number of rules.
A number beside a clipped or duplicate name
shows its position in the current list. Use the rule ID in the details
and review to identify the rule across edits. The wheel changes selection
over the list and scrolls the message over the details. Page Up and
Page Down also scroll details and long errors.

Enter or `e` edits, Space toggles and `x` starts permanent deletion. Each asks
for a reason before review. After deletion, the board selects a nearby
rule for the same recipient when possible.

The message preview starts at the beginning. Click a visible line to edit
there. Returning to **Message** with Tab or Shift+Tab restores the caret.
Ctrl+Home and Ctrl+End jump to the start and end. Ctrl+N inserts a line.

On short screens, Tab and Shift+Tab keep the active field visible.
The wheel scrolls through fields. Arrows beside a label show more text
above or below. In single-line fields, Home and End move across the full
value. If an edit exceeds the byte limit, the field keeps its text and
selection.

Give a reason and choose **Review**. The form returns to a missing
field, invalid schedule or unknown time zone so you can correct it.
Scroll a long review with the wheel, ↑ and ↓, `j` and `k`, or Page Up
and Page Down. Home and End jump to the start and end. Back is selected
by default. Press → to select the action, then Enter to confirm.

Esc keeps the draft during this board session. If the rule changed elsewhere,
press Esc, `r` to refresh, then `d` to resume. Review compares the latest
rule with the proposed result. **Apply draft** keeps the latest values for
fields you left alone and uses your edits where both versions changed.
A missing rule cannot be saved. If a draft’s squad becomes unavailable,
refresh when it returns or discard the draft to switch teams.
Use a personal terminal as the recorded user or a verified member pane with
orchestration lead authority to edit.

When the team has polling hooks or timers, press `o` or click **Other rules**
to inspect them. This view is read-only. Use the arrows to select, Page Up
and Page Down to read details, and `r` to refresh. Esc returns to your
reminders. Manage these rules and other advanced definitions in the CLI.

Counts cover the last 24 hours. Polling shows observed matches and the
number of matching seats only when at least two seats matched. Timers show
runs, queued requests and skips. Queuing does not prove a wake. Last run
shows the latest recorded timer evaluation by scheduled UTC minute.
A dash means no measurement is available or the count is private.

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
