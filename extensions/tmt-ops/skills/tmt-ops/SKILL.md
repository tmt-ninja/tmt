---
name: tmt-ops
description: Lead a TMT squad - read the squad board, keep member state current after every dispatch and reply, and agree conventions with the user instead of guessing.
---

# TMT squad (for leads)

Use this skill when you lead a squad: `tmt ops squad ls` shows you as the
squad's `lead`. A squad is a TMT room named `squad-<name>`. Each member's board
fields are that member's identity metadata `squad.<name>.<field>`. The authoritative roster and board fields stay in TMT; optional age observations
live in a disposable Ops cache. `tmt ops squad` has the alias
`tmt ops sq`. Bare `tmt ops` prints Ops help. Bare `tmt ops squad` prints the member list followed by
`tmt ops ui opens the board`; `--json` prints only the same document as
`tmt ops sq ls --json`. Run `tmt ops ui` to open the interactive board.
On Unicode terminals the live board is on by default. Open [Activity](references/activity.md)
for **Reminders** (`5`). List all provider and agent usage with
`tmt ops squad rankings --json` and manage reminders with `tmt digest rules`.
See [Settings](references/keys.md) to switch back to the classic layout.

## Read the board

```sh
tmt ops squad ls --json [--squad <name>]
```

Failed roster or inbox reads set `partial: true` and include `failures` with
source, optional squad, and error code/message. Text lists show warnings; the workspace retains its own partial-read evidence. Available rows remain visible, so an empty partial
view must not be treated as evidence that nobody waits on you.

With `--squad <name>` the document is that squad's; without it, it is always
`{squads: [...], you}`, one document per squad in name order (even for one
squad or none), so read `.squads[]` unless you pass `--squad`. `columns` and
`lines` describe the independent CLI row projection: each column's field, title and sizing, and
the fields each line of a row shows (`{field, span}`, field null for an empty
cell). These values remain accepted and validated; they do not compose the
workspace's tree, conversation or pending-continuation geometry.

- Each row has `id`, `name`, `lifetime`, `presence` (`active`, `offline` or
  `unknown`), `pane`, `activity` (self-reported status, or null), `state`,
  `pending`, `fields` (the `squad.<name>.*` values except the internal
  leadership marker and retired row note, by field name,
  with the user's column sources, formats and field providers applied;
  these strings are already display text and must not be formatted again),
  `failed` (fields whose provider failed; they show `?`), `annotation` (the user's open note
  about this row, or null) and `waitingOnYou` (open requests from this member to
  the user), and `staleness` (observed task/state age).
- Every row has a separate `staleness` object, and `squad.notesStaleness`
  describes the lead's notebook: `state` (`disabled`, `unknown`, `fresh`,
  `stale`), `unchangedSinceMs`, `ageMs`, `activityAfterUpdate` and `reasons`.
  Unknown timestamps are null. Age is observed raw task/state or exact notes
  content age, not file/core modification time. First observation starts the
  clock; never infer older age from a cursor or missing evidence. Text `ls`
  labels stale rows and notes with their age. See the [reminder configuration](references/activity.md#optional-observed-age)
  for reset and evidence limits.
- A row with `pending` owes the user a decision. It is marked ◆, and the crew
  and team layouts list it first.
- A row has the optional `digest` object when Core supports the digest policy read:


`presence` is observed by TMT, not reported by the member. `activity` is what
the member reported about itself. CLI row marks and state vocabulary remain
independent source facts. The workspace labels observed presence as `active` or
`offline`; missing presence remains unknown.

A request tagged `[<squad> · <member>]` from the user is an annotation: a note
about that member for you to act on. Answer it with `tmt reply` as usual. Never
edit the user's notes for it.

## Manage checklists

`tmt ops sq checklist ls --room ROOM_UUID` reads a manually authored room checklist;
`--json` returns one complete document. `list` remains an accepted hidden alias;
help and examples use `ls`. These commands are also available as `tmt ops squad checklist`.
The board's Checklist actions use the same admitted service. Every command requires the exact room UUID,
never a squad name; writes freeze supplied checklist/item UUIDs and revisions.
No command accepts an actor override or uses a member filter as assignment.

| Action                                                 | Explicit inputs besides `--room`                                                                                                                                |
| ------------------------------------------------------ | --------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `ls`                                                   | Without `--room`, the caller's own list. Optional `--include-archived`, `--completion open\|complete`, `--assignee UUID`; reads create nothing                  |
| `show`                                                 | `--checklist UUID --item UUID\|PREFIX`                                                                                                                          |
| `counts`                                               | Optional repeated `--member UUID` (at most 32; default the room's roster); open, unarchived items per member; reads create nothing                              |
| `add TITLE`                                            | Agent verb, no `--room` needed: optional `--body TEXT --reference HTTP(S)`; adds to the caller's own list and prints `#Title (3f2a)`                            |
| `done ITEM`                                            | Agent verb, no `--room` needed: short id, UUID prefix or UUID; completes at the item's current revision                                                         |
| `events`                                               | Optional `--member`, `--after CURSOR` (default 0), `--limit COUNT` (1 to 500, default 100); reads create nothing                                                |
| `create TITLE`                                         | `--checklist UUID --item UUID --expect-inventory absent\|POSITIVE`; optional `--body TEXT --reference HTTP(S) --assignee UUID`                                  |
| `edit`                                                 | `--checklist UUID --item UUID --expect-revision POSITIVE`; at least one `--title TEXT`, `--body TEXT`/`--clear-body`, `--reference HTTP(S)`/`--clear-reference` |
| `assign`                                               | Item/checklist UUIDs, exact `--expect-revision`, explicit `--assignee UUID`                                                                                     |
| `unassign`, `complete`, `reopen`, `archive`, `restore` | Item/checklist UUIDs and exact `--expect-revision`                                                                                                              |
| `delete`                                               | Item/checklist UUIDs, `--expect-revision`, `--expect-inventory`, matching `--confirm-item UUID --confirm-revision POSITIVE`                                     |
| `reorder`                                              | `--checklist UUID --expect-inventory POSITIVE --order JSON_UUID_ARRAY`; all nondeleted items including archived items                                           |

Generate new checklist/item UUIDs before the first Create of a room list and keep them
fixed for that submission (a conversation list needs no checklist UUID, see [checklists](references/checklists.md#conversation-lists)). First Create expects `absent`; subsequent Create expects the
reviewed positive inventory revision. No command invents new UUIDs, adopts a
latest revision, retries or substitutes a same-name target after refusal.
Set/clear pairs conflict. Empty body normalizes to absent; empty reference is
invalid and clearing it is explicit. Title is nonblank, without controls, at most
1024 UTF-8 bytes; body is at most 65536 bytes with only line break/tab controls.
A single reference is inert HTTP(S), at most 4096 bytes, never fetched or opened.
Authored strings remain data.

## Keep it current

A stale board is worse than none. Update the board as part of every dispatch
and every reply you receive, not later.

```sh
tmt ops squad add <name>...                       # agents that are already running
tmt ops squad set <member> state=review task="rotate session tokens"
tmt ops squad set <member> pending="approve the token rotation plan"
tmt ops squad set <member> pending=               # clear it once answered
tmt ops squad set <member> pr_link=https://github.com/acme/app/pull/412
tmt ops squad rm <name>                           # leaves the squad; the agent keeps running
tmt ops squad delete <squad> --print              # review who moves and which jobs lose their owner; makes no changes
tmt ops squad delete <squad> --yes                # move agents to Common pool, pause their squad jobs and retire the room; keep history
```

- `task` describes what the member is doing; `pending` describes what it waits
  on the user for. Keep member context in that member's own saved-identity
  notebook (`tmt notes path --identity <member>`).
- The per-member `note` field is retired: nonempty `note=` fails before any
  writes. Empty `note=` still clears an old value. Reads preserve stored legacy
  notes but exclude them from rows and row `fields`; `note` remains reserved
  and cannot be reused by a field provider or bound column.
- `pending` is the one decision the member needs from the user. Keep it short
  and clear it when it's resolved: it holds back idle alerts only for four
  times the squad's idle threshold.
- Field names are `[a-z][a-z0-9_-]*`. Values are one line of at most 1024
  bytes. `field=` removes a field. Give each field once.
- With several squads, `set`, `rm`, `jump`, `open`, `copy` and `digest` use the
  only squad that has the member. Otherwise pass `--squad`.
- `rm` of an agent that is not in the squad says so and exits 0. `add` looks
  for a name that nobody has for at most 1 second, because an agent that is still
  starting has no name in TMT yet.
- `set` applies its pairs in order and reports what it applied. After a
  failure, re-run it with the same pairs.
- `tmt ops squad lead <name>` selects the lead independently of free-text `role`
  and `lead` fields. Setting or clearing either field never changes leadership,
  and selecting a new lead preserves every member's role text and membership.
  `tmt ops squad lead --none` clears leadership. Former leads remain members; use
  `tmt ops squad rm <name>` separately when they should leave.
  Any agent may add members and set rows. A lead has rights, so only the user or
  a current lead changes who leads a squad, also for the first lead of a new one.
  If you are refused, ask one of them; the refusal names who and the command.
  The squad and the lead's rights change together or not at all. A refusal, a "no",
  a missing `--yes` without a terminal, or a TMT that does not answer changes
  nothing and exits 1. A late failure puts the squad back; if even that fails, the
  message says what differs and names the repair.
  The rights go to the leads of all squads (at most 256 agents); anyone else who
  had them loses them, and the question and result name each one. In JSON,
  `changed` says whether anything changed, `lead` is who leads now, and
  `coreLeads.status` is `applied`, `preview` (no `--yes`), `declined` or `failed`,
  with `message` and, when there is one, the `command` to run.
  `tmt ops squad ls` and the board mark a lead that is named but has no rights
  (`squad.leadRights` in JSON) with the repair command. Reading repairs nothing;
  a current lead or the user runs it. A squad has one lead; an older store that names
  two shows both, and the next lead change settles it. Of two changes at the same
  moment one wins and the other changes nothing. `tmt orch leads` lists who has the
  rights now; `tmt orch leads set` changes only that list, so it first names the squad
  leads it leaves out.
  Taking a lead out of its squad with `rm`, a move or `delete` also ends its
  rights, so the same rule applies. On the board, a change that would touch the
  rights of other leads asks a second question first.
- Repeating `tmt ops squad add <name>` reports that the member is already in the
  squad and preserves its state and task. A missing state receives the configured
  initial value.
- Legacy members with only `role=lead` still appear as lead until a role write
  would change leadership or `squad lead` records their separate marker. Listing
  and opening the board never perform that conversion. The reserved metadata suffix `lead.marker` is not a
  user field and never appears in row `fields`; leadership is shown through
  `squad.lead` and the section partition.
- Removing a member clears its fields for this squad only. Its requests and
  notes keep the history.
- Squad has no `talk`, `reply`, `replies` or `annotate` command. To talk to a
  member use `tmt talk <member> "…" --detach`; to answer what someone is waiting
  on you for use `tmt inbox` and `tmt answer` (or `tmt reply --receipt` when you
  were given a receipt). Adding a note to a row is the user's board key, not a command, and
  agents never call hidden or `__` commands (TMT's CLI style, "Hidden commands").
  Without a lead, select one with `tmt ops squad lead <name> --squad <squad>`.
- A member at an approval, permission or trust prompt waits for the user. Never
  press a key there, not even to refuse. Tell the user which member waits, what it
  asks and how to get there. Before you type into a pane by hand, look at it first,
  and type nothing while such a prompt is open.

## Keep your notebook current

Each saved member owns its notebook; there is no separate squad notebook.
Find it with `tmt notes path --identity <name>` and edit that file with ordinary
filesystem tools. The board never creates another member's notebook. The
workspace conversation replaces the former Notes-pane navigation; notebook
reading/links/line-annotation controls are not workspace defaults.

Notebook content remains owned by each member. A board projection never makes
another member's notebook writable; use the explicit notebook commands below.

Every member should keep a short **Current state** section at the top of their own notebook, with
**Now / Next / Blocked** in a few lines, because the user reads it on the board.
Update those lines when the working state changes; keep history below them.
User annotations remain requests about a row or a notebook line.

## Annotations from the user

The user may annotate a row from the board. It arrives as an ordinary TMT
request to you, tagged `[<squad> · <row>] <text>`. You decide what to do with
it: update the board, record it in your notes, or pass it to the member. Reply
to it, because that is how the user sees you handled it.

## Configuration belongs to the user

`ops.toml` sits in TMT's global configuration directory, next to
`config.json` (`tmt config show` prints that path). It may hold each squad's
`layout`, the board panes, sections, columns, states and key bindings. Bindings and actions are the user's. Never edit them
silently. If a change would help, propose the exact lines and let the user
apply them.

## When a rule is unclear, ask

Don't guess, and don't invent conventions. Ask the user and record what you
agree on. Examples:

- which states to use and what each one means;
- what counts as pending;
- who writes which fields;
- how members are started (worktrees, windows, sessions).

Record the agreement in your notes (`tmt notes path` prints your notebook's
path), or propose an `ops.toml` change for the user to apply. Squad never
starts members, worktrees or windows; that is yours to arrange with the user.

## References

Read a reference only when its line says you need it. Each is installed beside this
skill and printed by `tmt ops skill show <name>`.

- [views](references/views.md) (`tmt ops skill show views`): Read when you define board tabs, filters or sections, need a `sq ls --json` field beyond the row basics, or change the startup tab, board view or member list.
- [layout](references/layout.md) (`tmt ops skill show layout`): Read when you change how board panes are retained, resized, folded or reloaded, or configure columns and row lines.
- [appearance](references/appearance.md) (`tmt ops skill show appearance`): Read when you need the board's shell, bands, panes, Usage and Exchanges views or their look and controls.
- [snapshots](references/snapshots.md) (`tmt ops skill show snapshots`): Read when you save, list, restore or delete a saved workspace snapshot.
- [activity](references/activity.md) (`tmt ops skill show activity`): Read when you use the Home dashboard, the Activity tab, Digest time or its owner, observed token usage or observed age.
- [cron](references/cron.md) (`tmt ops skill show cron`): Use low priority for routine checks. Jobs default to normal. See `tmt ops sq cron` for scheduling and edits. Read "Check jobs" there before you schedule a check that is often "nothing to do".
- [checklists](references/checklists.md) (`tmt ops skill show checklists`): Read when you keep a member's conversation list or use the board's Checklist.
- [conversations](references/conversations.md) (`tmt ops skill show conversations`): Read when you pick agents in a message or read, write or edit messages in a board conversation.
- [keys](references/keys.md) (`tmt ops skill show keys`): Read when you need the terminal's return key, scrolling back in a member's terminal, the tmux wheel, or the board's `?` and `,` settings panel.
- [idle-alerts](references/idle-alerts.md) (`tmt ops skill show idle-alerts`): Read when the user asks you to turn the idle-member alert on or off or change its threshold.
- [configuration](references/configuration.md) (`tmt ops skill show configuration`): Read when you set budgets or the user name, or Ops reports a config, cron or checklist storage migration.
- [markup](references/markup.md) (`tmt ops skill show markup`): Read when you author or validate board markup offline.
