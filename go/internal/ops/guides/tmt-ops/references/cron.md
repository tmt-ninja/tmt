# Recurring jobs

Read when you list, schedule, pause, run or edit a recurring job, on the board or with `tmt ops sq cron`.

Set routine checks to low so Digest can deliver them with other work. Jobs default
to normal. Reserve urgent for time-sensitive work. A low job can override the
recipient's Digest max wait (60 minutes by default). See `tmt ops sq cron add --help` and `edit --help`.

## Cron on the board

The Agents section's Timers control opens all observed rooms without retargeting
selection. `c` or the selected squad's Timers control opens the shared job list, scoped by
room UUID. Member counts show active/total jobs for the current room, and squad
counts include orphan jobs. Counts
remain unknown after a failed read. Clicking a complete count freezes its room
and owner UUIDs; the list filters to that exact scope. Its title names the scope
even when empty; a removed room is not treated as all rooms. A selected member
prefills its owner when creating a job. Common pool does not invent a room; choose a real squad for a new job. Read failures
retain prior jobs and their reason. `no clock` means due slots are not sent;
`clock: checking…` is the first read. A running clock shows its holder's
`session:window` when available, otherwise its pane ID.

The focused list owns Enter (open the job's squad), `n` new, `e` expand/collapse, `E` edit, `p`
pause/resume, `x` send now, `o` reassign and `d` delete after confirmation. The delete
confirmation opens over the list on Cancel; Esc or Cancel returns to the same row, and `y`
deletes only through the painted Delete. The
workspace entry follows explicit bindings; the modal owns its scoped keys.
Forms retain exact owner/message/schedule; Esc cancels. Before create, changed
schedule or reassignment applies, Review shows the frozen operation, up to three
next occurrences and scheduled invocations in the next 24h. It opens on Cancel; ←→
move between Cancel and Apply, ↑↓ and the page keys read, and Tab does nothing. A pending
or failed preview cannot apply. Dense schedules say
at least 4096 (preview capped). This is not tokens or dollars, and depends on the
owner and clock. Apply rechecks the original actor, room and revision. Multiline messages use the shared editor; oversized stored messages
remain intact when editing only owner or schedule.

Changes use the same permissions as the CLI. If a job changed after you opened it,
refresh before editing it again.
Failures remain visible with no automatic retry. `x` sends once through the same
manual service as `tmt ops sq cron send`. A missing owner is shown as
`paused · owner missing`. Re-add/reassign never resumes a paused job; only explicit
Resume clears pause.

## Manage recurring jobs

`tmt ops sq cron ls [--squad NAME]` lists jobs across all active squads, including
hidden boards. `show <squad> <id>` shows the exact message, pause attribution and
up to three future slots. All management commands take `--json`.

```sh
tmt ops sq cron add product worker --every 30m "Review the queue"
tmt ops sq cron add product worker --at 09:00 --on weekdays "Review the queue"
tmt ops sq cron add product worker --cron "0 */3 * * *" "Review the queue"
tmt ops sq cron edit product c1 --message "Review pending changes"
tmt ops sq cron pause product c1
tmt ops sq cron resume product c1
tmt ops sq cron reassign product c1 reviewer
tmt ops sq cron rm product c1
```

Members can add, edit, pause, resume and remove their own jobs in their own
squad. Other members’ jobs, reassignment, send now and other squads’ jobs stay
with the recorded user or that squad’s lead; a refusal names them. Ops
notifies the lead of member changes when possible. `--identity`
selects an explicit actor. Otherwise Ops uses the verified caller. Only an
unbound caller identified as human can use the recorded user by default.
Unbound agents and unknown callers must supply `--identity`.
Core enforces these rights; against a `tmt` too old to check them, a change is
refused until `tmt upgrade`.
Add accepts `--paused`; edit accepts the same schedule flags or
`--message`. Reassignment clears no owner but retains its pause; resume separately.

Messages must be nonempty and are retained exactly, without substitution. Jobs
live in Core's canonical job store, separate from `ops.toml`. IDs are never reused. Fixed local times skip daylight-saving gaps and use the first repeated
time; intervals keep elapsed duration. Schedule edits retain the stored zone.
Change notices are best-effort announcements to the owner and, for a member’s
change, the lead; reassignment notifies
old/new owners, and the actor's own notice is suppressed. A committed change can
report notification warnings. Owner retirement pauses the job as no owner and
notifies the lead; each management invocation handles at most 16 pending hooks.
An open board offers an owned foreground Core clock independently of refresh.
Outside a board, `tmt ops sq cron run` forwards to `tmt tick run` in the current pane;
`clock` reads the shared holder's pane, PID and start age. Core's kernel lock keeps one
owner until shutdown. Close the owning board or stop its `run` with Ctrl-C to release it.
A competing board keeps its idle-alert worker and reoffers clock ownership on the
next minute after a refusal or joined child exit. Repeated failures back off to at
most one attempt per five minutes; unconfirmed cleanup stops the worker.
Startup and restart begin at now; a running clock admits slots since its previous
observation, capped at five minutes. `tick` forwards to one finite `tmt tick` minute,
observing sub-minute slots until the minute ends, with a 60-second initial window.
Absent-clock history and clock rollback are never replayed. Scheduled messages are
anonymous Automation requests; the same room/job/slot operation is accepted once.
Core also composes Digest and workspace capture. Ops keeps the
[idle-alert scan](idle-alerts.md) in its independent worker.

`tmt ops sq cron send product c1` sends once now using the user or explicit
user/lead actor. It can send a paused job with a current owner and changes no
schedule. Each explicit send is a separate action. Output confirms acceptance,
not delivery or completion; Squad stores no run results. If acceptance is
uncertain, retain the reported operation ID and recover it with `dispatch.show`
through `tmt api` before deciding on another action. Board cron controls (above) are
separate from the clock lifecycle.
