# Conversation lists and the board checklist

Read when you keep a member's conversation list or use the board's Checklist.

## Conversation lists

`--member NAME|UUID` on any action uses that member's conversation list in the room
instead of the room's own; without it nothing changes. It is how an agent keeps its own
todos and links. The name or UUID is resolved once and only the UUID is kept: a name
reaches the active identity, a UUID also a retired one (its list stays readable and takes
no writes), a rename keeps the list, and a same-name replacement is another UUID with a new,
empty list. An unknown member is refused with what you gave.

Omit `--checklist` with `--member`: the list has exactly one checklist UUID, derived from
the room and the member (a different one is refused), and the first Create (`--expect-inventory
absent`) makes the list. Item UUIDs are still yours to generate. Permissions, revisions, inventory
expectations and errors are those of a room list, and `current` adds
`member:{id,name,retired}` for a conversation list only.

An agent acting on its own list needs none of this: `add`, `ls` and `done` take a title or a
short id and derive the room, the list and the revisions. They are described in the shipped
`tmt-checklist` skill, which this section does not repeat.

`show` alone also takes a unique prefix of an item UUID, at least 4 hex characters, read from that
list (archived items included): Ops chat names an item as `#Title (3f2a)`, so resolve it with
`tmt ops sq checklist show --room ROOM_UUID --member MEMBER --item 3f2a`. An ambiguous prefix is
refused with up to five candidates and a missing one says so; every other command needs the exact UUID.

The verified invoking caller decides authority. Only when no caller is bound may
the active user be used; ambiguous or invalid callers refuse. Reads (`ls`, `show`,
`events` and the board's checklist preview) use the configured person only when it already
exists and never create or mark it. With no caller or configured person, checklist CLI reads
refuse. An older tmt without that read returns `CHECKLIST_CORE_UNSUPPORTED` (update tmt).
Writes resolve, and may create, the person as before. Active users and room leads are managers. Collaborators can create unassigned
items, edit content, complete and reopen unarchived items. Initial assignment
requires manager permission, including self-assignment; only managers assign,
unassign, archive, restore, delete or reorder. Assignment chooses an exact active
same-room member UUID. Departure retains its UUID/last label as unavailable;
Unassign needs no live former assignee. Completion changes no pending/state/request
or dispatch/notification data.

Each actual item change increments only its revision; Create/Delete/actual Reorder
also increment inventory once. A no-op changes neither revision but still admits
permission and exact expectations. Archive retains content, completion and order;
Restore changes only visibility. Archived items require explicit Restore before
editing, assigning or completion changes. Delete removes authored content and
retains a minimal tombstone; neither deleted nor live UUIDs may be reused.

Success exits 0, checklist operation errors 1 and grammar errors 2. JSON successes
have `action` and `current`; listing uses semantic action `list`, `totalCount` before
filtering and `matchedCount` after filtering. Mutations add `changed`, plus `itemId`
and `itemRevision` where applicable. `current` contains `room:{id,name,available,manager}`,
nullable `checklistId`/`inventoryRevision`, ordered `items` and nullable
`deletion:{itemId,deletionRevision}`. Items expose `{id,revision,title,body,reference,
assignee,completion,archived,addedBy,addedAtMs,lastChangedBy,lastChangedAtMs}`; absent
optionals are null and assignment is null or `{id,label,available}`. Completion is `open`
or `complete`. `addedBy`/`lastChangedBy` are identity UUIDs and the times Unix
milliseconds; the service fills them from the verified caller and its clock, so no flag
or request sets them. Add and edit, assign, unassign, complete, reopen, archive and
restore stamp the item; reorder and delete do not. An item stored before they were
recorded reads all four as null until its next change, which sets `lastChanged*` only.

`events` returns the list's mutation log, oldest first, as JSON action `events`:
`roomId`, `events:[{id,roomId,memberId,checklistId,itemId,actorId,atMs,action,revision}]`,
`nextCursor` (pass it as `--after`; `--after 0` reads from the beginning), `more` and `gap`.
`action` is add, edit, assign, unassign, complete, reopen, archive, restore, delete or
reorder, and `revision` is the item's revision after the change: a delete's tombstone
revision, and for a reorder (`itemId` null) the new inventory revision. A change that moves
nothing logs nothing, and no title or body is copied. `actorId` and `atMs` are the verified
caller and the service clock, committed with the change. `gap` is `legacy` when asked from 0
for a list changed before the log existed, `pruned` when retention removed events after the
cursor (it keeps the shorter of 30 days or the newest 1000 events per room), else null.

Errors retain `{error:{code,message,current?}}`. Only authorized typed conflict/
deletion data supplies `current`; denial exposes no current projection. Human
errors go to stderr and print no success line. Missing checklist, empty inventory,
filtered-empty inventory and storage/read failure are distinct; corrupt data is
never treated as empty or repaired. Exact UUID reads preserve a renamed room;
a same-name successor is distinct. Only the active user may inspect an
unavailable room's retained data read-only, and all orphan writes refuse.

After `CHECKLIST_CONFLICT`, review the supplied current revisions and make a new
explicit submission. `CHECKLIST_OUTCOME_UNKNOWN` never claims success or rollback
and never permits blind replay: later matching fields, revision or tombstone only
confirm observed current state. Current state refreshed; original update outcome
remains unknown. No operation ledger is introduced.

## Use the board checklist

Press `,`, choose the **Actions** settings row after the layout/Theme/Token window rows, then
**Checklist**. A configured
`menu` binding opens the same action menu. A visible selected squad or its member
in Agents or Activity uses its exact room; Common pool and hidden/missing targets
ask you to choose a room explicitly. Opening
Checklist does not select or assign a member. Esc from the action menu returns
directly to the board. Esc during an update hides Checklist; the update goes on and the
status line shows its result.

The checklist starts with Open items, Squad-wide assignment scope and archived
items excluded. ↓ past the last item (or on an empty list) reaches **Filter** and
**Actions** below it, ←→ move between them, ↑ returns; Enter opens their choices. Filters include Complete, All completion, Unassigned, an explicit member
and archived inclusion. Counts show visible items and all nondeleted items in the
same archive scope. Arrows/j/k, Home/End and PgUp/PgDn select or scroll items;
Enter opens details without completing an item. In details, arrows and paging keys
read the content; ↓ at the end reaches the named action choices, Back first, and ↑ on
the first one reads again. Tab does nothing in Checklist.

Actions offers Create and Refresh, and Reorder for a current manager. Create starts
unassigned. Details offers Edit, Complete/Reopen and an explicit Open reference;
current managers can Assign/Unassign, Archive/Restore and Delete. Archived items
expose Restore/Delete. Reorder includes the full inventory, including archived
items, and uses Move up/Move down followed by a separate preview and Confirm.
Forms accept typing or paste; ↑↓ move fields and Ctrl-U clears a field.

Every update previews exact actor, room, checklist, item and required revisions.
Delete starts on Cancel; enlarge the terminal when its exact target and controls
cannot fit readably. Conflicts and refusals retain the draft and target. Refresh
reads current state, then Review explicitly adopts its expectations before a fresh
Confirm. An original unknown outcome stays unknown after observation or later
updates. Esc hides Checklist on the screen it is on, keeping its intent, and the same
key reopens it there; Esc on a menu (Filter, Actions, a member choice, Move item) or on a
preview closes just that, back to the screen it came from. Back on a form returns to the
list and keeps the draft: resume it through Actions, where Discard after Back drops it. Checklist completion changes no member state, requests or
attention, and opens references only when you choose Open reference.
