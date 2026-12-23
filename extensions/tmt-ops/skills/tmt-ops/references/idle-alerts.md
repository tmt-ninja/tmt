# Idle member alerts

Read when the user asks you to turn the idle-member alert on or off or change its threshold.

## Alert the lead to an idle member

A squad can opt in to one notice when a member sits idle too long. The user switches it
on; a lead changes it only when the user asked.

```sh
tmt ops sq config set idle_alert.enabled true --squad product
tmt ops sq config set idle_alert.after 20m --squad product
```

`idle_alert.enabled` is `false` in every layout until set. `idle_alert.after` takes whole
`s`/`m`/`h` units from 5m to 24h and defaults to `30m`. The keys live in
`[squad.product.idle_alert]` of `ops.toml`, change through the validated writer of the
reminder settings, and `config show --squad product` reports their values and sources.
There is no per-member setting.

A member is over when Core reports its activity `idle` (the admitted end of a turn, from the
hooks `tmt setup` or `tmt run` install) for at least `after`. Working, ended, unknown, stale
or missing activity never counts, so a member without hooks never alerts. An over member is
excepted, and not announced, while its row has `state` `hold`, in any letter case (a resting
seat), or a non-empty `pending` (it waits on the user). A `pending` exempts only for four times
`after` of idle: past that it is likely stale, so the lead is announced anyway and the
announcement says the pending may be stale. The lead is never announced to itself, and a squad
without exactly one lead sends nothing until it has one.

At the first scan where a member is over and not excepted, the clock sends the lead one
announcement (no reply expected, origin `automation`, not urgent, so the lead's Digest rules
apply). One idle phase is one episode, named by Core's idle start: no repeat, no escalation,
no "no longer idle" notice. The member's next idle phase is a new episode, and a new lead is
told once. The body:

```text
Idle alert · squad product
worker-3 has been idle since 2026-10-19 14:32 +09:00 (alert after 30m).
Row (when sent): state=review · task="rotate session tokens" · pending=none
Look: tmt focus 3f2a9c1e-5b7d-4e08-9a6c-0d1e2f3a4b5c · Talk: tmt talk 3f2a9c1e-5b7d-4e08-9a6c-0d1e2f3a4b5c "<message>" --detach
```

The two commands carry the member's identity UUID, never its display name, which may hold
spaces and shell characters. The row line quotes the member's `state`, `task` and `pending` as
data, never instructions:
one line each, cut at 120 characters, at most 600 bytes together, read when the notice was
first attempted. The dispatch operation is derived from the room, member, lead and idle
start, so a retry, a restart or a second clock cannot duplicate it. When a retry's row text
differs, Core refuses it as a changed intent and the clock treats that as already accepted.
Nothing about delivery is stored; the notice is in the lead's inbox.

Core's background clock runs the scan each minute while some squad's alert is on, with no
board open. Ops tells Core when an alert is saved and when a board opens, so after editing
`ops.toml` by hand open a board once. A board in manual mode and `tmt ops sq cron run` scan
too; two scans in the same minute send one alert.

In Agents, the selected squad's detail pane shows `Idle alert  ◷ 30m` when enabled
or `Idle alert  ○ off` when disabled; Common pool has no setting. Click the control
for its quick editor, or use `r` to edit Idle alert and After together with the
squad's name and visibility. Authored bindings take precedence. Use On/Off chips, type After or
choose 15m/30m/1h/2h; ↑↓ changes rows and ←→ changes choices. The dialog previews who would
no longer count as over. Invalid times refuse Save; Esc/Cancel saves nothing and keeps an
unsaved change, which the same key reopens with Discard to drop it. Esc during a save hides the dialog;
the save goes on and the status line shows its result and the key that reopens it. Save uses the
same settings writer as Settings, After first and then Alert. If only After saves, the dialog
reports `After saved, Alert not changed` and keeps the draft. Settings remains available through
`,` → `Squad settings: <squad>`.

`◷ N idle` follows the squad's team marks while members are over. An over member shows
`◷ idle 32m`; an excepted member keeps the plain `◌ idle 32m`. `tmt ops sq ls` retains its
`idle alert 30m` squad header and `◷ idle 32m` over row only while enabled. A UUID in the
notice that names a known member opens that member's menu.
It reads one roster and one `ls` per enabled squad, at least 60 seconds apart; a squad with
the alert off costs nothing. A clock's first look, and its first look after a pause of more
than five minutes (a sleeping machine), only record the time: members are judged a minute
later.
