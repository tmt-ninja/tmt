# Workspace recovery v1

Workspace documents are private recovery input. They never prove presence,
identity ownership, delivery readiness or permission to launch. Every restore
rechecks current native host and identity evidence before its own effects.

## Documents and publication

`ConfigPaths` owns `<global_dir>/workspace/<sha256(socket-bytes)>/`. Each socket
has one stable, nonblocking `publication.lock`. Capture never waits for a busy lock.
An event that finds it held leaves the private mark `capture-missed` and tries once
more; the holder answers the mark with another capture after it lets go, at most five
in one process. An event's failed capture leaves the mark too. A mark makes the next
capture due at once, one time: a hook or clock that answers it and fails does not put it
back, so the ordinary period applies again. The 200 ms capture budget bounds observing the host, not reading
the settings, the lock or the previous snapshot. The directory and documents must be owned by the user and
private. A reader refuses an index that is a symlink or not private; the next save replaces it. A file with damaged content is not used, and
[stops nothing else](#damaged-files).

The existing snapshot codec remains version 1, bounded to 1 MiB and the existing
pane limit. It records capture time, the exact socket and native server
incarnation, session/window links, names, layouts, dimensions, selection, pane
geometry and cwd. Optional identity annotations contain UUID and remembered
session coordinates; external-command annotations contain verified literal TMT
argv. Neither transcript, provider environment nor credentials are recorded.

Automatic generations have immutable `auto-<sha256(bytes)>.json` names. Their
public selector is `g:<sha256(bytes)>`. A separate version 1 `generations.json`
index records publication order, capture time, pane and unique identity counts,
shrink classification and the protected generation. These counts describe
recovery content, never live agents. A valid legacy `latest.json` is adopted
before its first replacement. Snapshot codec v1 stays readable.

A generation's exclusive private stage is written and file-synced before it is
published without replacement; the directory is then synced. Only complete
immutable bytes may enter the index. The index is staged, file-synced, renamed
and directory-synced before the complete legacy `latest.json` projection is
updated and pruning begins. A crash may leave an unreferenced generation or an
old legacy projection, but the committed index names complete documents.
Foreign files, symlinks and unverified fragments are preserved.

Canonical recovery content excludes capture time when checking for change. An
unchanged capture does not replace a generation, index, legacy projection or
recovery staging file, and preserves their bytes, inodes and timestamps.

## Damaged files

One damaged file stops neither a later save nor a restore, and no readable file is deleted for it.

- A save goes on from the newest generation that can be read. It also saves when nothing changed, if `latest.json`, the index or the
  newest generation is damaged.
- A damaged or missing generation keeps its place in the index for a week, at most ten of them, so a repaired file counts again. It takes no
  place from a readable one in the retention, and the protection moves to a readable one.
- A damaged `latest.json` or `generations.json` is renamed to `<name>.damaged-<digest>` before the save writes a new one, or to a free
  name `<name>.damaged-unread-<number>` when it may not be read. None of them is ever deleted or replaced by another file.
- A damaged index is made again from the generations whose bytes match their name, in the order of their time. The list of
  owed members decides which one is protected; on the built-in host a save then uses no baseline. Without that list it is the one with the most agents. Without any readable
  generation the index stays an error for readers, and a save starts a new one.
- An index or `latest.json` with another version number is not damaged. Saves and restores refuse it, and nothing is changed.
- `ls` lists the usable files and names the others in `damaged` (`file`, `problem` as `unreadable`, `missing` or `otherVersion`, and
  `capturedAtMs` and `agents` when the index knows them). A plain restore says when it had to do without the index (`damagedIndexes`). A
  server of which nothing can be read is a part that failed, never "nothing was saved".

## Capture triggers and public backstop

Capture rides admitted binding, unbinding, launch and lifecycle transitions and
provider hook invocations. No global tmux settings, server hooks, scheduled tmux
job, Core timer, daemon or detached worker is installed. Provider context is
written and flushed before optional capture, with existing cleanup/output
headroom. Unadmitted callbacks and the storage-only ToolFinished no-op shortcut
do not request probes. Capture errors never change the admitted hook's result.

Provider hooks coalesce to one attempt per 30 seconds per socket and native
PID/start incarnation, through the publication try-lock. `capture-attempt.json`
is a private, ephemeral version 1 coordination record containing `pid`, `start`
and `attemptedAtMs`. It alone is excluded from the no-write claim for unchanged
recovery content. It is replaced at most once per due interval, including failed
attempts; concurrent or not-yet-due calls do not rewrite it. A new incarnation or
backwards wall clock admits one fresh attempt and then coalesces again. Invalid
or symlinked coordination is refused unchanged. No generation is published unless
canonical topology or annotations changed; a layout-only change need not advance
the Core SQL cursor, so a due attempt reads topology once to learn its fingerprint.

Public API `workspace.capture` accepts only an empty `input` object, with no
identity, originator, socket, host selector or timeout override. It returns
`{attempted,published,skipped}` and, when any examined record did not publish,
`reasons`. It examines at most 64 entries under the private
workspace root and considers only recognized, owned socket records. Counts refer
to those examined records: `attempted` counts admitted capture callbacks (including
failed/unchanged attempts), `published` counts changed generations, and `skipped`
counts recognized records refused before their callback. `reasons` is an object of
counts per closed token, omitted when empty, naming how each unpublished record
ended, so `published` plus the sum of `reasons` is the number of examined records.
Before the callback: `deadline` (the shared budget was spent), `busy` (another
process holds the publication lock), `not_due` (the same server incarnation was
attempted less than 30 seconds ago) and `refused` (coordination or the recorded
record is malformed, symlinked or unreadable); these are the `skipped` records.
After it: `unchanged` (topology read, nothing changed: the healthy outcome),
`server_not_current` (the native incarnation pre-check found the recorded server gone
or replaced), `server_changed` (server, socket or incarnation differs after the read),
`deadline` (the budget ran out inside the attempt, or ran out while the pre-check was
running) and `failed` (the host read, parse or write failed). Tokens never carry host
text, paths or error strings, and clients tolerate tokens added later. It is advisory,
not an exhaustive host inventory or confirmation that a snapshot is current.

All candidates share one 200 ms acquisition deadline and the same 30-second
coordination as hooks. Before querying a recorded socket, verify its saved native
PID/start; after acquisition, require the same server identity/socket/incarnation.
An absent root returns zero counts without initialization. Unknown, stopped,
replaced, malformed or busy candidates never enroll a server, start one or adopt
its current metadata. The API opens no Core write store and creates no timer.

The lease-owning Ops minute worker consumes this optional API after feature
discovery, with cancellation, no overlapping capture and no paint/input work or
visible output. Discovery and capture share a five-second budget. Successful
discovery is cached for the worker session, including an answer without the
operation. Discovery errors and timeouts stay silent and retry at the next
admitted minute, never within the same minute. The existing command refresh
setting and binding/launch event triggers retain their own policy.

A pane belongs to a member by the IDs of its marker, never by the name in it: a rename loses no member. When the
pane cannot prove the member that TMT recorded in it (no readable marker, no process start), the member is saved
from the record and its identity carries `unverified`: `pane_marker` or `pane_start`. That needs the same server,
pane ID and pane process, and a marker that no other member of this store owns. The field is optional in version 1:
a release that does not know it ignores it. A restore offers such a member like any other, and `resume` still
refuses one that runs.

An older release could save the pane of a running member without a name. When a snapshot is read, such a pane, unless it
holds a recorded command, gets the one member whose binding names the same server ID, server process and pane ID, with
`unverified` as `pane_unnamed`, and the restore screen names these members before the question. The file, its digest and the consent for a
smaller snapshot do not change. `unbind` deletes the binding, so a member that a person took out of its pane is not brought
back this way.

`ls`, and a command that names one member, such as `check`, `focus`, `channel` or `talk`, detach the binding of a lost pane. Before that they write the
names that only bindings still give into one new generation, directly behind the generation that a plain restore opens, and
that one passes its protection on. The older generation stays. When the names cannot be written, the command answers the
same and the binding stays for that time. Starting or binding a member again replaces its lost binding without this step.

## Retention and shrink protection

Retain the union of the last 5 distinct publications, the fullest generation of each
of the 12 latest hours and 7 latest days that have any, and one protected baseline:
at most 25 unique automatic generations. Fullest means most agents, then most panes,
then latest. A burst of captures therefore never pushes out the workspace before it.
Publication order remains authoritative if the
wall clock moves backwards. Pruning happens only after the new index commits,
and removes only owned, unreferenced, valid documents whose exact content digest
matches their automatic filename. A later update can remove complete crash
orphans under the same lock. Manual saves are independent of this bound.

V1 read admission accepts existing catalogues of up to 35 entries. Reads and
unchanged captures do not rewrite them. The next changed publication commits the
current retention selection before pruning, leaving at most 25 verified generations.

A capture is a shrink when it lacks a member that the store [owes](#owed-members). Counts of panes and
agents do not decide. The smaller capture is retained,
while the baseline remains pinned across server restarts, repeated small
captures and recent-generation pruning. The protected baseline is the latest generation that
is not a shrink; closed plain panes and members taken out on purpose advance it. A completed explicit generation
restore may accept a smaller baseline, only if
the baseline has not changed since acquisition; it never overwrites a newer
concurrent recovery choice.

## Owed members

Each store has a private file `owed-members` beside `generations.json`. It lists every member that a restore of this store must
bring back: everybody it saved who was not taken out on purpose. An entry holds the member's saved window itself, with
its session, folder and layout, so pruning a generation loses nobody. The file is limited to 1 MiB; a larger list is not written, and the last one stays. Each member is
listed once, from the newest capture that has it.

- A member leaves the list only through `tmt unbind`, `tmt stop` or `tmt rm`, or once the list of the host or server it moved to
  has it. A server, an agent or a pane that ends removes nobody: `/exit` cannot be told from a crash.
- `unbind`, `stop` and `rm` take the member off every store under the same lock as a capture, so a capture that began before
  cannot put it back. They wait up to 5 seconds for it. When a list could not be written, they say so and name it (`stillListed` in JSON). A
  capture keeps a member whose agent has ended on the list and does not put it there. `restart` takes nobody out.
- After a restore, a pane that was opened for an owed member still stands for it while the pane is an idle shell. A capture
  saves the member there with `ended: true`. When another member or program uses the pane, it belongs to that one, and the owed member
  keeps its older window.
- A move is finished in the order bind, first capture at the new place, removal from the old list. After a crash in between
  the member is on both lists, and a restore starts it once, where it was saved last. A list that saw the member after the
  move keeps it: the member has moved back.
- The generation is written first, the list after it. The list never stops a capture or a restore: when it is missing, damaged or
  behind, it is made again from the retained generations, and a restore names the damaged file (`damagedLists`). The list names the
  last generation it has taken in and its time (`capturedAtMs`). When that generation is gone, only later ones are taken in, so nobody
  who was taken out comes back from an older one.

A generation of a release with this list has `listed: true`, which older releases ignore. When an older release wrote the
latest generations, its `unbind` did not know the list: a listed member that is in none of them is named with reason
`maybe_taken_out` and not started, until it runs again. The first list of a store starts from the protected generation and those
after it in the same way; members that only older ones hold are named.

## Selection and consent

`tmt workspace ls [--socket PATH] [--json]` lists retained automatic generations
in reverse publication order, then manual names. Legacy stores without an
index list latest first. Each JSON entry includes `name`, `generation`, `digest`,
`capturedAtMs`, `panes`, `agents`, `protected` and `shrink`; manual entries have no
generation selector. `ls` and `save` also compare the members of all hosts that TMT records in a pane, and not as ended, with the
snapshot a plain restore opens on their host. `unsaved` names each one it does not hold: `name`, `host`, `resumable`
and `reason` (`not_in_snapshot`, `no_snapshot`, `snapshot_unreadable`, `host_not_saved`). It is absent when nobody is
missing; `unsavedUnknown` says why the comparison failed. No list or preview captures, initializes or repairs storage; like every
command that opens the TMT store, they first bring an older store to
the running version, so a restore may be the first command after an upgrade. If the
store cannot be opened, nothing is restored and the answer says why.

The last step of an upgrade runs in the new release. It brings the store to that release and then saves each host that has a
saved workspace once, also when the older release saved a moment before. The whole step takes at most 10 seconds and never
fails the upgrade. When a running host could not be saved, the upgrade report has a `workspace snapshot` row that says so.
Retention and the protected snapshot work as for any other capture.

A saved member is found by its identity ID. After a rename it is shown and started
under its current name.

`show [<name-or-generation>]` and `restore [<name-or-generation>]` acquire one
bounded document and its digest once. An explicit generation must exist in the
committed index; it never falls back to another generation. Without a selector,
choose the newest agent-bearing generation, preferring the protected baseline
when the newer choice is a shrink and its tmux server is not the same run as the baseline's. Members that were
taken out since are left out. A restore without a selector then opens the windows of every owed member that this generation
lacks, newest first, each in the live session of its saved name. Members whose agent had ended before the last save are
started too; the result names them (`endedBefore`) with the command that takes them out for good.

So the newest generation opens first, with one exception. When it lacks an owed member and comes from another run of the
tmux server than the protected one, as after a crash, the protected one opens first: it holds the plain windows and the
board of the whole team, and from any other generation only the windows with owed members open. A member that both hold
opens in its place of the protected one. Windows without a member that only the newest generation holds open last, in the live session of their name. The restore reads
them before it opens anything, because the captures that follow it can prune that generation at once. One that is open already, or
that an earlier restore opened, does not open again; in another host than tmux none opens. When a restore ends before they are open, its last line is
the command that opens that whole generation by its ID, as a later plain restore may not know them any more. A window with a plain pane beside a
member who opens elsewhere stays closed, and the end of the restore says how many, and of which generation (`windowsNotOpened`:
`host`, `socket`, `generation`, `capturedAtMs`, `windows`). To know that a window was already brought back, a capture records the saved pane that a
restore opened a pane for (`standsFor`), which older releases ignore. From a generation of such a release no such window opens.

When the file of that choice cannot be read, the
next readable generation with agents stands in for it and a restore without options says so. If no generation has agent annotations,
full automatic restore refuses with `WORKSPACE_NO_AGENT_GENERATION`; a user may
choose layout-only recovery explicitly. Legacy and manually named snapshots
retain their existing decoding and name semantics.

An explicit choice smaller than the protected baseline requires interactive confirmation
before any identity or host effect. JSON and noninteractive calls return
`WORKSPACE_SMALLER_CONSENT_REQUIRED` with the exact explicit selection and
`--expect <digest>` retry. An explicit selector with its matching digest supplies
consent; a mismatched digest returns `WORKSPACE_SNAPSHOT_CHANGED` before effects.
A declined choice restores nothing. No broad consent flag is added.

Version 1 list JSON is `{version,socket,snapshots}`. Save adds its entry fields
to `{version,socket}`; remove returns `{version,socket,name,removed:true}`. Missing
explicit selections use `WORKSPACE_SNAPSHOT_NOT_FOUND` (exit 3). Save and
remove wait up to five seconds for a capture that is being published; a store
that stays busy is `WORKSPACE_BUSY` (exit 5), duplicate names are
`WORKSPACE_SNAPSHOT_EXISTS` (exit 5), and the manual cap is
`WORKSPACE_SNAPSHOT_LIMIT` (exit 1). Digest mismatch is exit 5. Invalid selector
or digest syntax remains a parser `USAGE_ERROR`.

The digest is lowercase SHA-256 of the exact acquired bytes, including
whitespace, not a re-encoding. There is no lock held through launch or new token
store. An explicit socket selects the saved server with that socket, of any host, outside its original pane.

Manual names contain 1–64 lowercase ASCII letters, digits, underscores or
hyphens, starting with a letter or digit; `latest` is reserved. Manual
`save <name>` still copies the published legacy projection byte-for-byte,
without refreshing it. Its 16-name cap, no-replacement publication, explicit
removal and names disjoint from `g:` are unchanged. Manual saves cannot be
removed by automatic retention.

## Hosts with a driver

A host whose driver answers [`layout`](driver-protocol-v1.md#layout) and gives a `serverId`, as Rex does, is saved like tmux: same
document, generations, protection, owed members and names. Another host has nothing saved, and its members are `host_not_saved`.

- **Store.** `<global_dir>/workspace/<host>-<sha256(socket)>/`. Older releases pass over the name.
- **Document.** `server.host` names the host and `server.id` is the `serverId`. Each pane has the host's own ID in `native`
  and a tmux ID made from it in `id`. Layouts are drawn on a grid of 1000 × 1000 cells, as a driver gives shares and no
  sizes. A floating pane and a `detached` one, which no window shows, are saved as windows of their own.
- **Capture.** After a binding change, a member's launch, a provider hook and an upgrade. Observing takes at most 1 second.
  An answer that is not whole saves nothing.
- **An empty answer.** A server without panes, as right after its start, is never saved. Members that a new run lacks
  stay [owed](#owed-members), so a save made while they are still closed loses nobody.
- **Another `serverId`** on the same socket is another server. Its panes are not those of the snapshot; the members stay owed.

### Panes that outlive a restart

Rex gives a pane the same ID after a restart, with a new shell in it. A restore types no text and sends no key into a pane that was
there before: a person may have typed in it, and neither Rex nor the system can prove that nobody did. So every member starts in a new
tab, and the old pane stays as it is; the list before the question and the result say so. Plain panes that are there already are not opened a second time.

A binding of an earlier server run does not hold its pane once the recorded server, shell, agent and launcher have provably ended,
each by process number and start time. One that cannot be read counts as running, and the start is refused with `NAME_ALREADY_ACTIVE`.

A restart of the server in the same release is covered by a test. An upgrade of Rex itself between save and restore is not tried.

## Built-in host snapshots

The built-in (`pty`) host keeps one store, `<global_dir>/workspace/pty/`; its fixed name
never collides with a 64-hex socket directory. A restart ends every member supervisor but
loses no durable state, so a built-in document records only what a restart loses: which
members were running and where. Version 1 is `{version:1, host:"pty", capturedAtMs, members}`;
each member is `{cwd, identity}`, with `cwd` the program's live directory (`null` when it could
not be read) and `identity` the same annotation as a tmux pane's. The `host` key keeps the two
codecs disjoint. A [headless member](headless-agents-v1.md) has `headless: true` on its saved
identity. Absence means a terminal. Its folder is saved here. As with other members, the current
resume record and launch preferences own the conversation, model and effort.
Without a destination, even with a snapshot name or generation, restore keeps the saved mode.
Choosing a destination in the list or with `--host pty|tmux|rex|herdr` starts each eligible member
with a terminal there. The list names headless members and explains the change before asking.
Members already running stay where they are.

A member is recorded only when its binding, supervisor and program incarnation
agree; capture never starts, stops or repairs a supervisor. Publication, the index, the legacy
`latest.json` projection, retention, named saves and digest selection are the tmux store's.

Capture uses the same event and hook owners. A built-in launch publishes once its committed
marker is ready, which creates the store; binding changes and admitted provider hooks follow,
hooks coalescing to one attempt per 30 seconds for the whole store. `workspace.capture` examines
the built-in store only when it already exists and reports it in the same counts and `reasons`.

Members end one by one at logout or reboot, so a built-in capture that only lost members is a
shrink and the baseline keeps the last full set. A capture that lost members but started others
publishes the baseline plus the new members instead. A member switching between a terminal and
headless also updates its saved place and folder in that baseline, even while a peer is missing.
This way a member started after an unexplained end
(an exit or a crash) is protected at once. Only a member taken out on purpose (`tmt unbind`, `tmt stop`, `tmt rm`) or one that
[moved](#owed-members) leaves the baseline: a derived document without it becomes the protected generation,
so the default restore never brings it back.

`tmt workspace ls|show|save|rm --host pty` select this store, exclusive with `--socket`; `restore --host pty`
opens [everybody](#opening-a-snapshot-in-another-host) in this host.
`--host rex` selects the saved server of a [host with a driver](#hosts-with-a-driver) in the same way.
Without either, a caller in a pane of a host with a saved server selects that server, and a caller inside tmux its server's
socket; any other caller selects this store. In a pane of a host that has saved nothing, `save` and `rm` are refused. A relative `--socket` is resolved.
When that implicit selection finds no built-in snapshot while tmux stores exist (for example a tmux
user in a plain terminal after their server ended), the selected store does not change: `ls`
reports its empty list, and the other commands fail with `WORKSPACE_SNAPSHOT_NOT_FOUND` (exit 3).
Both add `socketStores`, the sockets that have a store, those of tmux first (read from each store's newest
document), and a hint naming the `--socket` form. List and save add `host` (`"tmux"`, `"pty"` or the name of a driver's host) to their documents; a built-in
document has no `socket`. `show --host pty` reports each member with its current `action`
(`resumable`, `no_remembered_session`, `stale_requires_retry`, `identity_missing`, `live`,
`ended` or `folder_missing`) from current durable state, never the annotation. Its optional
`headless: true` describes the saved mode. In built-in restore rows that field describes the
requested start mode, including for retry commands. A skipped live member keeps its actual mode.

`tmt workspace restore --host pty [SNAPSHOT] [--expect DIGEST] [--fresh]` selects as the tmux
restore does, including smaller-than-protected consent, and then handles members one at a time
in recorded order. At each member's turn it rereads only that member: its identity by UUID,
whether it runs now on whatever host it is bound to (a member resumed elsewhere counts as
running), its folder and its remembered session, within ten seconds; a read that meets another
member's write is taken again.
The preview grants nothing. A member already
running is `skipped` (`live`) and never stopped, signalled or rebound. A member whose agent
ended on a terminal the built-in host kept is `skipped` (`ended`, "ended, not restored") with the
`retry` command that relaunches it there; restore relaunches it itself only after a [start that failed](#a-start-that-failed). A resumable member starts
through ordinary `tmt resume --host pty -- <name>` as a child process in its recorded folder (the
caller's folder when none was recorded), so binding, preset and channel admission keep their one
owner; `--fresh` passes `--new` instead and also starts members with a stale or no remembered
conversation. Before anybody starts, `--fresh` says how many members begin a new conversation. TMT
remembers only a member's newest conversation, so it also gives each member's exact command for the one before,
with its folder and start options: up to eight members on the screen, and always in the private
`<global_dir>/restore-earlier-conversations.json` (the newest 500, newest first), which `--json` names as
`earlierConversations`. A member without a known earlier conversation is named without a command.
Each start has 20 seconds; all of them together have [no limit](#time-and-interruption). Members not
reached because a person stopped the restore are reported, so a rerun finishes the rest and skips what is now live.

Each member reports `status` and `reason`: `started` (`resume_requested`, `fresh`), `skipped`
(`live`, `ended`), `needs_you` (`stopped`, `identity_missing`, `folder_missing`, `no_remembered_session`,
`stale`, `unchecked`) or `failed` (`start_failed` with the start's output `tail`, `ended` when its agent did not stay
running, or `unconfirmed`
when the start did not answer in time and may still be starting). Every `needs_you` with a
manual fix and every `start_failed` and `ended` carries the exact `retry` command; an `unconfirmed` member
has none, so a duplicate start is never invited. Human output prints one progress line per
member as it goes; `--json` prints one document at the end. The document is also written to the
private `<global_dir>/restore-last-pty.json`, replaced each run. The exit status is 1 when a
saved member does not run at the end, whatever the reason. A member that was removed from TMT (`identity_missing`) does not count, here and in every other restore. An explicitly selected snapshot becomes the recovery choice only when no start
failed and every member was reached. `--layout-only` does not apply to the built-in host:
a snapshot of it is refused with the command that starts its members.

## Combined restore preview

`tmt workspace restore --plan --json [--host HOST]` reads the noninteractive
[restore without options](#a-restore-without-options) before opening anything.
It observes hosts and current members without upgrading the store, recording a
choice, starting a session or asking for consent. No selector, `--socket`,
`--fresh`, `--layout-only` or `--expect` accompanies this read.

- `digest` is an opaque `plan:` token for this selection, destination, member
  decisions, conversations and saved start options.
- `hosts[]` lists `host`, `title`, `available` and, when unavailable, `reason`.
- `members[]` lists each `identityId` once with `name`, `from`, `to` and
  `outcome`. Both places contain `host` and `session`. An empty string means
  there is no known host or session. A built-in member without a terminal uses
  `headless`. Choosing `pty` explicitly gives it a terminal.
- `starts` means eligible to start, `stays` keeps a running member where it is,
  and `missing` gives the `reason` and `nextStep` for a member left out.
- `plainWindows` counts planned windows without a member. With `--host` it leaves out another
  host's shells and commands that this restore would not open. `total` counts all
  listed members and `truncated` is false.

Confirm with `tmt workspace restore --expect DIGEST --json [--host HOST]`
using the same destination. Under the restore lock TMT computes the plan again.
A mismatch returns `WORKSPACE_PLAN_CHANGED` before any start. Preview again.
A matching plan runs the normal launch checks and returns the same fields with
`started`, `stayed` or `failed` per member. A failure includes the reason and
a next step when known. The token never grants permission to omit start options.
A bare 64-digit digest from `workspace show` continues to select one snapshot.

## A restore without options

`tmt workspace restore` brings back everybody, each on the host and in the place where they were.

- **What it opens:** for the built-in host and for each tmux server the snapshot that this host's own restore would
  choose. A member that several of them hold starts once, from the newest one, and never when it already runs on any host;
  a window of an older tmux snapshot that held only such members stays closed, and beside other panes the member's pane stays a plain shell. One host that is refused does not stop the others.
- **At a terminal** the screen first lists, for each host, how many members will start, already run or cannot start and why,
  the age of the snapshot, members whose agent had ended before it, and known members that no listed snapshot holds. Then it asks one question.
  Enter, the first answer, is everybody where they were. The other answers are everybody in one usable host, and another saved
  workspace; a known host that cannot open members now is named below them with the reason. In one host for everybody
  [no pane is opened empty or twice](#members-who-moved), and a host that opens a tab for each pane says how many split windows
  become tabs. The list of saved workspaces shows the nine most useful ones with the most complete one of the store saved last
  marked, and asks the same question for it. Seeing the counts is the consent for a smaller snapshot. `q` or the end of input opens nothing and returns
  `WORKSPACE_RESTORE_DECLINED`. Tmux servers saved more than seven days ago are only named with their command.
- **With `--json` or without a terminal** nothing is asked. Each host opens one server: the one saved last, in tmux the
  caller's own if it saved one. Every other server is named with its command, because nobody saw the list. A snapshot that needs consent is refused
  for its host alone. With a selector the snapshot opens on the host that saved it.
- **At the end** the members are observed as `tmt ls` does. Each member of an opened snapshot that does not run is named with the
  reason and the command that brings it back, then each other known member that runs nowhere: those recorded in a pane, and
  those that are in no pane. Those in no pane are named and not started,
  because a person may have taken them out of it. A member whose pane is open runs only when its agent, its launch or its
  plain program does; a pane that went on as a shell is named (`pane_without_agent`), also when its agent was stopped.

The JSON document is that of the caller's tmux server, else of the built-in host, else of the newest snapshot, unchanged, with
two more fields, and `endedBefore`, `damagedLists` and `windowsNotOpened` when there is something to say. `others` holds the document of each other host, or `{host, socket?, status, ...}` with `status`
`failed` and `error`, or `not_opened` and `nextStep`. `missing` holds `{identityId, name, host, reason, message, nextStep}`
for each member that does not run; `host` is null for a member in no pane, and `nextStep` is null only when nothing can bring the
member back. `reason` is the status of its restore row, `not_running`, `not_opened`, `unconfirmed`, `conflict`,
`identity_missing`, `not_in_snapshot`, `server_not_opened`, `host_not_saved`, `pane_without_agent`, `no_pane` or `no_session`. `missingUnknown` says why nobody could be
observed. The exit status is 1 when any host was refused or restored in part or a member in `missing` does not run, whatever the
reason, also one that no opened snapshot names. Members that a person may have ended or taken out are only named: `no_pane`, `no_session`, `pane_without_agent`, and `maybe_taken_out`, which an older snapshot alone holds. It is 130 when a person stopped it.

## Opening a snapshot in another host

`tmt workspace restore --host tmux|rex|herdr|pty [SNAPSHOT] [--socket PATH] [--expect DIGEST]` says
**where** to open, never whose members. Without a snapshot it opens the members of every host in the named one: the same
set, the same one start for each member, the same document, list of who is missing and exit status as a
[restore without options](#a-restore-without-options). A snapshot that the named host saved itself does not
take the place of the others. At a terminal the same list is shown first, and one question asks whether to open these members in the
named host: Enter opens them, `q` or the end of input opens nothing and returns `WORKSPACE_RESTORE_DECLINED`. `--socket` narrows the set to the members of one saved server. A member that ran in a
host whose members TMT does not save is in no snapshot, so it is named with its command and not started.

A named snapshot, or `--expect`, opens that snapshot only, whichever host saved it. The documents do not change and nothing is
converted or stored for it. Where the named host saved the snapshot itself, this is the ordinary restore
above or below.
Without `--socket` a selector is looked up in every store. Of several that fit, a store of the named host wins, then the caller's
tmux server. Any other choice is refused with
`WORKSPACE_SELECTION_REQUIRED` and the exact command for each. A host that is not running, has no
approved driver or publishes no [launch template](driver-protocol-v1.md#launch-templates) is refused with
`WORKSPACE_HOST_UNSUPPORTED`, which names the cause and the exact command for each host that can open one. Nothing is opened then.

- **One tab for each pane.** The caller's side of the launch template opens every saved pane in a session
  of the saved name, in the saved order and folder. Splits, sizes and window names are not
  recreated; saved rectangles and layouts are never read, so bad ones cannot fail the open. Nothing is typed
  into [a pane that is there already](#panes-that-outlive-a-restart).
- **No shell opens twice in two hosts.** Without a named snapshot, `--host` brings another host's plain shells and TMT
  commands along only where a restore without options would open them now. Those that are still open in their own host,
  that a person closed there while its server ran on, or whose host does not run, stay closed. The list before the
  question and `notOpened` in the document count them.
- **Members** start through ordinary `tmt resume` in their new pane, and TMT commands with their
  recorded arguments. The folder, name and conversation rules are those of a full restore. Every
  restore starts only extensions again this way, as TMT records nothing else. A pane with another TMT
  command opens as a shell and is `needs_you`; the plan shows it as `shell`.
- **A member that runs anywhere stays there** and is `skipped`. The open never stops or moves one.
- **Opening again adds what is missing.** `restore-opened-<host>.json` in the data directory (private, version 1)
  records which saved pane became which pane on one host server incarnation. A plain pane or
  command whose pane still exists is `skipped`; a member whose pane exists but that does not run is
  `needs_you` with the exact command. The record is no authority over a pane and a new server
  incarnation starts it afresh, as does a record that cannot be read: a plain pane may then open twice.
- <a id="members-who-moved"></a>**No pane is opened empty or twice.** The saved pane of a member who opens elsewhere, or was taken out, gets no tab. When
  everybody opens in tmux, a member of another host goes back to the pane that the snapshot of that tmux server still has for them,
  in its split, with the conversation and folder saved last. This needs a server that is not the saved one and on which nothing
  was restored yet; otherwise the member gets a tab. A plain pane that several snapshots hold opens once: a capture records the
  saved pane that a tab was opened for (`standsFor`), from the record of the opened panes above.
- **On the built-in host** only members start, one at a time, as in its own restore; `notOpened`
  counts the plain shells and commands left out.

The document is `{version, host, from: {host, socket?}, name, generation, digest, status, panes, failures,
notOpened?, report}`. Each pane has `recorded`, `native`, `name`, `session`, `status` and `message`. `status` is
`started` ([seen running](#restore-authority) in its new pane), `unconfirmed` (not seen [in time](#time-and-interruption)),
`relaunched`, `opened`, `skipped`, `needs_you` or `failed`. A `failed` member's `message` holds the reason that its start gave, on tmux too: while a restore runs,
a `tmt resume` that ends without a running agent leaves its refusal in the private folder `restore-starting` of the data
directory, which the restore reads and removes. Without a reason the message points to the pane. A pane whose command is not started, because it is not
an extension's or its folder is missing, opens as a plain shell and is `needs_you` with the reason. A failed or unconfirmed pane, one that needs the person, or one not attempted because the host
stopped answering or a person stopped the restore, makes the result `partial` with exit 1. The same document replaces
`restore-last-<host>.json`. An open never changes which generation is protected.

## Restore authority

Saved layouts admit legacy checksum syntax and tmux JSON version 2 tiled trees
through one bounded geometry model. JSON has exactly `V:2` and `L`; cells have
`t` (`h`, `v`, `p`), positive u16 `w`/`h` and u16 `x`/`y`. Splits have `c` with
at least two cells; panes have canonical historical `%<u32>` `I` and nonnegative
`i` (at most i32::MAX), with optional boolean `a` or nonnegative `l` (mutually
exclusive). Keys are unique and type-specific, indexes and pane IDs are unique,
and at most one pane is active. Unknown keys, `z` outside the floating cells below,
malformed numbers, unsupported versions, trailing input and trees beyond 8196 bytes,
64 cell levels or the pane bound are refused. JSON whitespace and member order carry
no authority. Both encodings require the same contiguous tiled geometry and snapshot
correspondence.

A saved layout may also carry tmux 3.8 floating panes: a pane cell directly under the
root cell with a `z` (the stacking order, a unique u16; 0 is frontmost). Restore sets
them aside before any other check, so the strict tiled admission above sees only the
tiled tree. A root left with one cell becomes that cell, which must fill the root's
rectangle exactly; a root left with none is refused. A `z` on a split, below a nested
split or on the root is refused, and a layout read back from a live window never
admits one. Each floating pane needs its saved pane in the window, and every saved pane
of the window needs a cell. A zoomed window's visible layout is set aside the same way
and may name only floats its layout names. Restore creates and targets no floating pane
and applies the tiled tree, never the saved bytes. Each is reported in the restore
result as `skipped (floating pane)`; one that held an agent identity or a recorded
command is `needs_you` instead, like any pane restore cannot resume, and its member then counts as one that does not
run. The preview's plan action for it is `floating`.

Restore reads the layout of an invocation-created window behind the live server
incarnation fence to select its encoding; the client version is not evidence.
Matching encodings pass the original saved layout bytes only when v2 pane-index
order also agrees with native creation order. Otherwise, restore serializes the
validated model with creation-order indexes (including for v2 to v2), or a legacy
checksum. This changes only application bytes, never the saved document. Native targets
still come only from this invocation. Existing documents are not migrated.

Preview and restoration keep the existing native incarnation, socket, layout,
UUID and current-session fences. Restore never overwrites a live session and never
opens a second copy of one that is open. It marks each session and pane in the call that creates it: the session as
`unfinished` with the saved session it stands for, the pane with its saved pane. The session keeps that mark until
everything in it is open. A later restore of the same saved session **completes** a session with that mark, whatever its
name is now: it keeps every marked pane, opens only the windows and panes that are missing, at their saved index or after
the last window where that is taken, lays out only a window that then holds exactly its saved panes, and changes the mark. It never opens
that session a second time beside it. A saved session is already open when the live
server is the one it was saved on and still has that session, when a live session
carries its restore marker (the saved server and session, the same in every snapshot of
that server), or when a session some restore finished has its name. It is reported as
`skip_existing` and its windows are left as they are. The server's fresh default session (one window, one pane, no
agent or command bound, no marker) takes the saved windows after its own window, which is
never moved, renumbered, killed or deselected. Any other session in use leaves the saved
one to be created as `<name>-restored` (then `-restored-2`, …). The report names each
case; a session's `action` is `created`, `merged`, `completed`, `skip_existing`, `partial` or `not_attempted`. A recorded directory that no longer exists opens a plain pane in its nearest
existing parent and is reported; a pane that would start an agent there waits as
`needs_you` with the exact retry, and the rest of the workspace restores. Every run
replaces `restore-last.json` in the TMT data directory (mode 0600), and every failure
message names its path. A restore report of any host over 1 MiB is written with `truncated: true` and without the
`windows` and `panes` that are only numbers. Each saved pane or member in it keeps its recorded pane or `identityId`, `name`,
`status`, reason and retry, so nobody goes unnamed; its new pane, start times and output `tail` are left out. `--json` of a
tmux or built-in restore prints the same document. Ordinary
panes preserve the user's shell; full restore uses ordinary resume or generic
external dispatch only in invocation-created panes. Missing, renamed, stale or
sessionless identities need the user. Snapshot names never resurrect another
UUID or complete an exchange. Partial effects are retained and reported. A
restore in which a start failed, something did not open or a person stopped it cannot accept a smaller protected baseline;
one that is partial only because a saved member needs the person can, because the snapshot still names that member. A window, pane or session that fails is
named and left out, and the restore goes on with the next one: only a lost server or a person who stops it leaves the rest
`not_attempted`. Every member whose own pane opened is started, also in a session that is `partial`.

A member whose recorded binding holds a live agent, on any host, is `skipped` and gets no
new agent pane. In a session that is already open, a member that does not run is started
in the pane an earlier restore started it in, only while that pane's shell waits at its
prompt with no child process; otherwise it is `needs_you` with the exact command. An open pane with its mark is not enough to run: `tmt ls` must see an agent, a launch or a program there. After
the starts, restore reads each member's own binding until every start is settled or [nothing changes any more](#time-and-interruption), on every
host: `started` means that the binding is for the new pane on the running server and that the
recorded agent process lived there for 3 seconds, `failed` that its command or agent ended, and
`unconfirmed` that neither was seen in time, for example because an older agent of the member has
not ended yet, or because its launch lives and has not recorded its agent, which may run already; the message says which
and never advises another start. The command alone never counts as a start. Each started member has `steps` in
the JSON result: `paneOpenedAtMs`, `commandSentAtMs`, `launchBegunAtMs` (TMT began its launch in the pane) and `agentRecordedAtMs`
(the restore first saw the agent recorded and alive). A step that was not seen is absent. A saved member that does not run at the end makes the
restore partial, with exit 1, whatever the reason. [The next restore starts](#a-start-that-failed) a member whose start failed. Restore starts a
server in `tmux-<uid>` only when it made that directory or finds a real one that belongs to this
user and is closed to other users; otherwise it opens nothing there and says why. When none of the
saved members exist in this data directory, a full restore opens nothing and returns
`WORKSPACE_MEMBERS_UNKNOWN`; `--layout-only` still opens the windows. A member whose pane did
not open is `needs_you` with the reason and the exact command. A placeholder
shell tmt cannot prove its own is kept with `retainedBootstrap` and `retainedReason` in
a session that is otherwise whole, which is not a partial restore.

### A start that failed

The same restore command starts a member again whose last start failed, so that after a repair one command brings back the rest.
This needs proof that the first start is over: TMT saw its program end with an error (the remembered conversation is marked
stale), no other start is under way, and the recorded agent is gone. A start that is slow, or of which that is not known, is
never repeated; the member is `needs_you` with its command. The record is read again right before the start, and `tmt resume`
itself refuses a member that runs, so nobody is started twice. A member whose agent a person ended did not fail and is only named.

In the host where it opened, the member starts in the pane that the failed start left. In tmux TMT proves that only a waiting
shell is there. A host with a driver cannot prove that of a shell in which a command ran, so there the member is named with its
command. For a pane opened in another host, `failed` in `restore-opened-<host>.json` holds the panes in which a restore saw a start end.

### Time and interruption

A computer that has just started and opens everything at once answers slowly, so a restore as a whole has no time limit, on
no host. Each call has one: ten seconds for a tmux command, 20 seconds for a built-in start, and the driver's own limit
for a call to another host. A call without an answer in time counts as failed, but what it asked for may have happened, so it is
never repeated in the same restore; the next one finds it by its mark. The wait for started members ends when for 30 seconds
none of them was newly seen, settled or changed what it waits for.

Only one restore opens something at a time in a data directory, from its first host to its last; another one opens nothing and returns
`WORKSPACE_RESTORE_RUNNING` (exit 1). The first Ctrl-C or SIGTERM finishes the call under way and begins nothing new. The
report then says what is open and names each member that was not started with its command, the document has `stopped: true`, and the exit
status is 130. A second one ends the program at once. After either, and after a restore that was killed, a later restore completes the same sessions.

The implementation and verification owners are described in the
[workspace runtime reference](../.agents/skills/tmt-core-runtime/references/workspace.md).
