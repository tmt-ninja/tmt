# Driver protocol v1

A driver is an executable that tells TMT about something TMT does not build
in. A host driver (`kind: "host"`) knows a terminal host, for example Herdr.
A runtime driver (`kind: "runtime"`) knows a coding agent: how to recognize
its command, read its hooks, resume its sessions and find its files. This
document owns the wire format. The `go/internal/driverprotocol` package encodes it,
and guides link here instead of repeating it.

**Status:**

- **Host drivers:** the format, the package, the approval registry and the
  client that runs one driver call exist. Core uses an approved driver for its
  host: it finds the caller's pane through `caller` and explicit targets
  through `resolve-target`, lists bindings through `snapshot`, discovers
  candidate panes through `server` and `snapshot`, keeps markers
  with `publish` and `clear`, records the server through `server`, and
  delivers, reads and focuses through `prompt`, `input`, `capture` and
  `focus`, and closes a pane it opened through `close`. Users approve, list and remove drivers with
  `tmt driver install|ls|rm`. Herdr is served only by its first-party driver,
  `tmt-driver-herdr`, which ships in the CLI release (#1082). Rex is served by the
  installed `tmt` itself ([Rex](#rex), #8730). TMT approves a shipped driver itself on
  first use in a pane of its host, unless the user removed it. The Herdr driver implements `name-agent` and a pane's
  `agentName`. Core calls `name-agent` after an explicit bind or rename and
  before it clears a marker; it shows `agentName` in `tmt ls` (#2892).
- **Runtime drivers:** the format, its encoding and the conformance
  harness, approval registry and bounded client exist. `tmt driver install|ls|rm`
  accepts either kind. Runtime approval calls `locations`, validates its write
  targets and discloses them before consent. Runtime recognition, launch,
  hooks and setup/detection integration are not wired yet (#1266).

## Invocation

```sh
tmt-driver-<name> __tmt-driver <protocol> <op>
```

- **Request:** core writes one JSON request on stdin and closes it.
- **Answer:** the driver prints one JSON answer on stdout and exits 0.
- **Malformed invocation:** a wrong subcommand, protocol or arity still gets an
  error answer, with exit status 2.
- **Served by tmt:** a driver may be the `tmt` executable itself, as for Rex. Core
  runs it as a separate process with the same request, answers and bounds. `tmt`
  answers this exact invocation only while `TMT_DRIVER_CALL` is set, and that process
  opens no TMT store, configuration or notes.
- **stderr** is discarded.
- **Arguments and environment:** core passes no other arguments. The driver
  runs with core's environment, plus `TMT_DRIVER_CALL=1`. A `tmt` that sees
  `TMT_DRIVER_CALL` runs no command except help, `--version` and the exact
  `__tmt-driver` invocation of a driver it serves; anything else fails with
  `DRIVER_CALL_REFUSED` before any effect. A driver that runs `tmt` can therefore
  neither recurse into itself nor change TMT's state.
  Core runs the driver in its own working directory, so relative environment
  paths resolve against the invoking TMT process's cwd.
  `TMT_DRIVER_CALL` belongs to the call only: a driver must not pass it to a
  process that outlives the call, such as a host server it starts.

## Answers

A driver prints exactly one of these:

```json
{"ok": { … }}
{"error": {"code": "not_found", "message": "The pane closed."}}
```

Error codes:

| Code | Meaning |
|---|---|
| `unsupported` | The driver does not implement the operation. Core falls back as for a host without it: a message that cannot be pasted goes to the inbox. |
| `bad_request` | The request did not parse or broke this contract. |
| `unavailable` | The host server cannot be reached. |
| `not_found` | The pane or server is gone, or is no longer the one asked about. |
| `failed` | Anything else. |
| `no_agent` | `prompt` and `name-agent` only: the host recognizes no agent in the pane. No text was written and no agent name was set. |
| `blocked` | `prompt` only: the agent waits on its user, for an approval or an answer. Nothing was written. |
| `not_ready` | `prompt` and `name-agent` only: the agent can't take a prompt or a name now, for example because it isn't in the foreground or is still starting. No text was written and no agent name was set. |
| `refused` | `name-agent` refused the name, or conditional `publish` found a different marker. Nothing was changed. |

`no_agent` and `not_ready` are answers of `prompt` and `name-agent` alone,
`blocked` of `prompt` alone, and `refused` of `name-agent` or conditional
`publish` alone. From any other operation they are a failure.

- `message` is at most 512 bytes and contains no control characters. Core shows
  it as untrusted text.
- Anything else is a failure: an answer that is not exactly one such object, is
  over its bound, or is late. Core never uses part of an answer.

Every request carries `deadlineMs`, the time the driver has left. Core kills a
driver that runs past its operation's deadline.

| Operation | Deadline | Answer bound |
|---|---|---|
| `capabilities` | 1 s | 4 KiB |
| `caller`, `server`, `resolve-target`, `publish`, `clear`, `focus` | 1 s | 4 KiB |
| `host-status` | 1 s | 64 KiB |
| `snapshot`, `probe`, `capture`, `layout` | 2 s | 1 MiB |
| `input`, `prompt`, `name-agent` | 2 s | 4 KiB |

Requests are at most 1 MiB.

**Asked again for a start:** `tmt run` and `tmt resume` cannot do without the
caller's pane. To find it, they ask any driver's `caller`, `server` and
`snapshot` again when it was late or answered `failed`, for at most 5 seconds in
all. Each call keeps its own deadline. Every other answer stands, also
`{"pane": null}`. These three operations only read, so a driver must allow them to
be repeated. After 5 seconds nothing is launched: the refusal is `PANE_NOT_FOUND`
and gives the command to run again.

**Member names:** members are camelCase. Both sides ignore members they don't
know. A protocol-1 addition is therefore optional by construction; a new
required member needs protocol 2.

## Versions and the compatibility window

`capabilities` lists every protocol the driver speaks. Core uses the highest
protocol that both sides speak. Each `tmt` release speaks the current protocol
and the previous one. When protocol 2 ships, protocol 1 stays supported for at
least six months and at least one more minor `tmt` release, whichever is
later. Host and runtime drivers share the protocol number.

## Operations

These are a host driver's operations. A runtime driver has its own, under
[Runtime drivers](#runtime-drivers).

### `capabilities`

The request is `{}`. The answer:

```json
{"protocols": [1], "kind": "host", "name": "herdr", "version": "0.1.0",
 "ops": ["caller", "server", "resolve-target", "snapshot", "probe", "publish", "clear"],
 "paneId": {"prefix": "term_"}, "target": "w{n}:p{n}",
 "callerEnv": ["HERDR_PANE_ID", "HERDR_SOCKET_PATH"]}
```

- **`kind`:** `host`.
- **`name`:** `[a-z][a-z0-9-]{0,31}`. It is also the host token stored with a
  binding.
- **`version`:** 1–64 bytes of text.
- **`ops`:** the operations the driver implements besides `capabilities`. Any
  other operation answers `unsupported`.
- **`paneId.prefix`:** 2–16 characters of `[a-z0-9_-]`. It starts with a letter
  and ends in `_` or `-`. A pane ID is the prefix followed by 1–64 characters of
  `[0-9a-z]`. The suffix has no `_` or `-`, so every pane ID has exactly one
  prefix.
- **`target`:** how a user names a pane, or `null` when panes have no public
  name. It is a template of up to 32 characters: literal `[a-z:]` and `{n}`,
  where `{n}` stands for 1–9 characters of `[0-9A-Z]`. It starts with a letter,
  holds at least one `{n}`, and never has two `{n}` in a row. A target is
  case-sensitive: text with a lowercase letter where a `{n}` stands does not
  match this declared syntax.
- **`title`:** optional display name, 1–32 bytes of text without control characters.
  Core still identifies the driver by `name`.
- **`callerEnv`:** at most 4 environment variables that `caller` reads, each
  `[A-Z][A-Z0-9_]*` and never `TMT_*`.
- **`launch`:** optional. The host's default launch template, the command line
  that opens a new pane in a session and runs one command there
  (`["herdr-open", "{session}", "--", "{command}"]`). It has 2–16 words, each
  1–1024 bytes and 4096 in all, without control characters. The first word is a
  literal program. `{session}` is a whole word, at least once; `{command}` is a
  whole word, exactly once. A word that only contains one of them, or is any other
  `{name}`, is refused; other braces are text, such as a tmux format
  `#{pane_id}`. A caller fills each placeholder as exactly one argument and runs
  the argv directly: `{session}` is a session name, `{command}` one command line
  for the new pane's shell. A driver without the field publishes no template, and
  [`tmt host templates`](#launch-templates) reports `null` for it. The caller
  that expands a template runs it; in Core only
  [opening a snapshot in another host](workspace-v1.md#opening-a-snapshot-in-another-host) does.
- **`stateDir`:** optional boolean. `true` asks core for a private
  [state directory](#state-directory). A driver whose host can store a marker on the
  pane leaves it out.

Installation refuses a driver when any of these hold:

- its declaration is invalid, a `launch` template included;
- it uses a built-in's name;
- its name or prefix is already used by another installed driver;
- its sample target (every `{n}` as `1`) is a target of tmux or of another
  driver, or the reverse.

### State directory

A host without a place for a marker on its panes, such as Rex, needs one file of its
own. A driver that declares `stateDir: true` gets one directory for it:

- **Request member:** `"stateDir": "/absolute/path"`, beside `deadlineMs`, in
  `snapshot`, `probe`, `publish`, `clear` and `close`. Core never sends it in
  another operation, or to a driver that did not declare it.
- **The directory:** `<global>/driver-state/<name>`, one per driver name. Core creates
  it (mode 0700) before the first `publish` and puts nothing in it. Before each call
  core checks that it is a real directory, not a link, owned by the user and closed to
  everyone else. If that check fails, core does not run the driver and the call is a
  failure, so a binding reads as unknown, never as lost.
- **Absent member:** before the first `publish` there is no directory, and core leaves
  the member out. An older core never sends it. The driver then answers `snapshot`
  with `marker: null`, `clear` with `{"cleared": false}`, and refuses `publish` and
  `close` with `failed` and a message that names the reason. It never picks another
  place.
- **What the driver may do:** create, replace, lock and delete files inside this
  directory, mode 0600, and nothing outside it. It stores markers and what it needs to
  match them to a pane, never message text, screen text or environment values.
- **Matching:** the driver returns a stored marker only for the exact pane process it
  was published on: same host server incarnation, pane ID, pid and process start, each
  read by the driver itself. Anything else is no marker. A host restart that brings
  back pane IDs with new processes therefore brings back no marker.
- **Missing, damaged or unreadable:** only a missing directory or file holds no
  markers. Invalid content, content over its bound, and a file or lock that could not
  be read or taken in time are `unavailable`, never "no marker": core would read a
  missing marker as a pane that is no longer bound. `publish` never replaces a damaged
  file. It refuses with `failed` and names the file and the way out: delete it, exit
  the agents, then resume them.
- **Compare and set:** with `conditionalPublish`, the driver compares and replaces
  under one lock, and replaces the file atomically.
- **Weaker evidence:** the marker is not on the pane, so another `TMT_HOME` does not
  see it. It proves nothing alone; core's own process checks still decide.
- **Consent:** the approval view says that the driver keeps its own state and where.
  A shipped driver's upgrade that starts to ask for it needs approval again.
  `tmt driver rm` leaves the directory, as it leaves the bindings.

### `caller`

- **Request:** `{"env": {"HERDR_PANE_ID": "w1:p2", …}}`. It holds only the
  declared variables that are set.
- **Answer:** `{"pane": {"id", "socket", "shellPid"}}`, or `{"pane": null}` when
  the environment names no pane of this host.

Core counts the pane only when `shellPid` is an ancestor of the caller, which it
checks itself.

Core does not ask when the caller's tmux pane already decides. The pane that `TMUX`
and `TMUX_PANE` name must be on the caller's ancestry, and no process between them may
have another controlling terminal. A host that runs inside that pane gives its own
panes a terminal of their own, so nothing nearer can own the caller. This keeps a tmux
server that was started in a host's pane, and hands that host's variables to every
pane, independent of the host: a slow, failing or missing driver changes nothing there.

When that proof is missing, only the driver can decide. This is so for a host that runs
inside a tmux pane, whose panes inherit `TMUX`. A hook then refuses while the driver
fails, and does not take the tmux pane.

### `server`

- **Request:** `{"socket": "/path" | null}`. `null` asks for the driver's
  default server.
- **Answer:** `{"server": {"socket", "pid", "startTime"}}`, or `{"server": null}`
  when no server runs there.

Core gives each incarnation its own server UUID. The incarnation is the
socket plus core's own observation of `pid`: the process's start, as core
reads it. `startTime` is advisory; core never stores it or sends it back. A
server whose process core cannot observe stays unresolved, and a restarted
server is a new incarnation.

### `resolve-target`

- **Request:** `{"socket", "target"}`.
- **Answer:** `{"paneId": "…" | null}`.

### `snapshot`

- **Request:** `{"socket", "panes": ["…"] | null}`. `null` asks for every pane.
- **Answer:** `{"panes": [Pane]}`, listing only panes that were asked about.
  There are at most 4096 panes, and each ID appears once.

A `Pane`:

```json
{"id": "term_7", "target": "w1:p2", "cwd": "/src", "command": "claude",
 "panePid": 4242, "suggestedName": null, "agentName": "reviewer",
 "marker": Marker | null, "openedByTmt": true}
```

- **`id` and `target`:** follow the declared syntax.
- **`cwd`:** an absolute path, or `null`.
- **`command`:** the foreground command's name, at most 256 bytes.
- **`panePid`:** the pane's shell. Like every pid, it is in 1 through 2^53 − 1.
- **`agentName`:** optional. The name the host gives the agent it recognizes
  in the pane, 1–256 bytes. It is absent when the host has no agent names
  (tmux), recognizes no agent in the pane, the agent has no name, or the
  driver could not read it. A driver that cannot read agent names still
  answers the snapshot. It is the name of the agent, never a label of the
  pane, and it is not evidence: it proves no binding and names no identity.
  Core only shows it; it never copies a host's name into an identity.
- **`openedByTmt`:** optional boolean, `true` only when the pane carries the mark
  that a [launch template](#launch-templates) sets as it opens the pane. It is
  absent, which reads `false`, for every other pane and for a host whose template
  sets no mark. The mark is a property the host keeps with the pane itself (tmux:
  the pane option `@tmt.opened`, which stays through a respawn of the pane's
  process). A driver with a [state directory](#state-directory) may instead record it
  at `publish`, when the pane's first process is still the template's own wrapper; it
  then belongs to that pane process and outlives a `clear`. It is evidence of
  intent, never authority: reading it allows nothing. `tmt stop --close` reads it,
  after the whole verified stop, to decide whether to ask for [`close`](#close); a
  template a user edited so that it leaves no mark gives a pane `--close` leaves
  open, with a next step.
- **Text:** all text is free of control characters.

### `host-status`

An optional local read. A driver that lists `host-status` accepts
`{"socket":null}` for the caller's local server or an absolute local socket
path in place of `null`. It must never start a server, attach or switch sessions.

```json
{"installed":true,"running":true,"version":"1.0.1",
 "sessions":[{"id":"s1","name":"work"}],"truncated":false,"keys":null}
```

All fields are required. A missing program answers `installed:false` and
`running:false`. Only an installed program can be running. Only a running
server can report sessions. A timeout or inconclusive probe is an error.
`version` is 1–64 bytes of plain text or `null` when unavailable.
`keys` is reserved and must be `null`.

List sessions in display order. IDs are unique and match `[a-z0-9_-]{1,64}`.
Names are display text of at most 256 bytes without controls. Return the
first 256 sessions or as many as fit in the reply budget, whichever is
smaller. Set `truncated` only when returning a nonempty prefix with more
sessions omitted. An empty list is `[]`.

### `layout`

Optional. Reads how the panes of one server are arranged, and changes nothing.

- **Request:** `{"socket"}`.
- **Answer:** `{"serverId": "…" | null, "sessions": [Session]}`, in the order a person sees.

A `Session`:

```json
{"id": "s1", "name": "work", "detached": ["rex_04"], "windows": [
  {"id": "w1", "name": "team", "active": true, "focused": "rex_01", "zoomed": false,
   "root": {"split": "columns", "ratio": 0.37, "first": {"pane": "rex_01"}, "second": {"pane": "rex_02"}},
   "floating": ["rex_03"]}]}
```

- **`root`:** a tree. A cell is one pane, or a split of exactly two cells. `columns` puts `first`
  left, `rows` puts it on top. `ratio` is the share of `first`, more than 0 and less than 1. A
  tree is at most 64 splits deep. `root` is `null` for a window with only floating panes.
- **`floating`:** panes that lie over the tree, frontmost first.
- **`focused`:** a pane of this window, or `null`. `zoomed` says that it fills the window. At
  most one window of a session is `active`.
- **`detached`:** optional. Panes that run in this session and in no window.
- **Whole or an error.** A driver that cannot read a part, or whose answer would pass the bound,
  answers with an error and never with less than there is: a save made from a short answer
  would lose members. A pane that is no terminal is left out, and its split with it; a window
  without a terminal is left out too. Neither makes the answer a short one.
- **One place.** Core refuses an answer in which a session, window or pane ID appears twice, in
  a tree, among the floating panes or among the detached ones. There are at most 4096 of each.
- **IDs and names.** Pane IDs follow the declared syntax. Other IDs are 1–64 of `0-9`, `a-z`,
  `_` and `-`. Names are display text of at most 256 bytes without control characters; they
  may be empty and need not differ.
- **`serverId`:** a driver gives it only when its host promises both: the ID is the same after a
  restart of the server, and a pane then has the same ID as before, which no other pane ever
  gets. Core may then use a saved pane ID after a restart. Without it, a pane ID from before a
  restart means nothing. Another `serverId` on the same socket is another server: saved
  pane IDs mean nothing there, and the saved members stay owed.

### `probe`

- **Request:** `{"server": {"socket", "pid", "startTime"}, "panes": ["…"]}`.
- **Answer:** one of:
  - `{"state": "live", "panes": [Pane]}`, where the panes are among those asked
    about;
  - `{"state": "dead"}`;
  - `{"state": "unknown"}`.

`dead` means the incarnation is gone. Core believes it only when its own check
of the recorded server process agrees, and treats it as `unknown` otherwise.

`probe` is optional. Core leads every probe itself and doesn't call this
operation: it checks the recorded server process. If that process is gone, or
another process now has its pid, the server is dead. If it is the same
process, the driver's `snapshot` of the scoped panes on that socket decides
which panes are live. If core can't tell, the probe is `unknown`. Unknown
never proves loss.

### `publish` and `clear`

A marker lets any process see that a pane is bound:

```json
{"name", "canonicalName", "identityId", "bindingId", "serverId", "panePid"}
```

The IDs are UUIDs. The driver stores the marker on the pane and returns it
unchanged in `snapshot` and `probe`. It never interprets the marker.

- **`publish`:**
  - request: `{"socket", "paneId", "panePid", "marker", "expectedBindingId"?}`;
  - answer: `{}`;
  - the driver refuses with `not_found` unless the pane still exists and runs
    `panePid`. A driver that advertises `conditionalPublish: true` in
    `capabilities` atomically compares the marker with `expectedBindingId`:
    the empty string means absent; a nonempty string names the exact stale
    binding. The new binding's own marker also permits an idempotent retry.
    Any other marker returns `refused` without change. Core supplies the field
    only to such drivers.
    Older drivers retain unconditional publication: Core verifies afterwards
    and compensates on mismatch, but this cannot prevent a stale publisher
    from temporarily overwriting another marker.
    On tmux only, an explicit `add` or `this` may also replace a pre-UUID
    identity marker by comparing its exact observed bytes. Automatic binding
    and revival refuse that marker as unverified.
- **`clear`:**
  - request: `{"socket", "paneId", "bindingId"}`;
  - answer: `{"cleared": bool}`;
  - the driver removes a marker only when it carries that `bindingId`; a missing
    pane is `{"cleared": false}`. On hosts without atomic conditional clear, Core
    holds a pane reservation through the clear and does not start it without the
    command budget and lease margin. A process paused past its lease can still
    erase a successor marker: the successor observes a mismatch, detaches and can
    rebind. A concurrent save or rename during failed-auto cleanup may also
    leave a saved binding without its marker. This weaker guarantee also applies
    to older built-in supervisors.

### Built-in local host

Core implements the reserved `pty` host in process behind the same binding-policy
seam, with pane IDs `pty_<lowercase letters and digits>`. It requires no driver
approval and is not an executable speaking this JSON protocol. Server evidence is
one member supervisor's native PID/start, with its pane process verified as that
supervisor's direct child. Unknown evidence never proves loss. Supervisors with
conditional publication atomically compare the expected marker binding ID (or an
empty marker) and pane PID; conditional clear removes only its own binding ID.

`run` and `resume` accept `--host tmux|herdr|rex|pty`. Without it they use the verified
caller host, or create a built-in-host member outside tmux, Herdr and Rex. An explicit
unavailable host refuses without a fallback. A built-in launch returns once the
ordinary managed launcher inside its PTY confirms admission; it reports the host
and actual bound name. Closing the launching terminal leaves that member running.
Unconfirmed startup reports possible effects and a pane to inspect, never a resend.
From an interactive terminal the launch then attaches.

A built-in member's supervisor alone says whether its program runs, is suspended or has
ended, or a person's shell runs in its terminal. `attach`, `resume`, the
[kept terminal](identity-status-v1.md#kept-terminal) fields and the board read that answer:

- **Ended:** `attach` says how it ended and offers to resume, start a new conversation
  or leave. A view that is open when the program ends does the same, and follows when
  the member is started from another view. Plain `resume` from any host starts it again
  in the terminal it kept, not in the caller's pane.
- **Suspended:** `attach` continues it.
- **Shell:** `attach` shows it. `resume` starts nothing until that shell ends.
- **Waits:** the supervisor has 3 seconds to answer and a start has 1 minute. A refusal
  names what did not answer, and says that no launch was sent when none was.
The existing provider and exchange admission contracts apply unchanged.

`check` reads the supervisor's current screen, with zero scrollback, bounded
by the supervisor control-frame limit (64 KiB); a larger screen read fails whole.
No redraw or historical output capture is implied. Focus remains unsupported.
The Core-internal control frames share the member socket at protocol version 1;
they are separate from the attach stream. Conditional publication uses a new
control kind, preserving the original publish frame for older clients. A running
older supervisor that does not advertise conditional publication uses legacy
unconditional publication, protected by the reservation lease and verification
with compensation. This has the same weaker guarantee as a legacy external driver;
a restarted supervisor supports atomic comparison. Their implementation and resource
rules belong to the [host reference](../.agents/skills/tmt-core-runtime/references/hosts-drivers.md#built-in-host).

### `capture`, `input` and `focus`

| Operation | Request | Answer |
|---|---|---|
| `capture` | `{"socket", "paneId", "lines"}` | `{"text"}` |
| `input` | `{"socket", "paneId", "text", "enter"}` | `{}` |
| `focus` | `{"socket", "paneId"}` | `{}` or `{"previous"}` |

- **`input`:** the driver pastes `text` literally, then presses Enter when
  `enter` is true. With `enter: false` it must not submit anything: core
  stages a message as `input(text, enter: false)`, its delay, then
  `input("", enter: true)`, and a driver that submitted on the first call
  would deliver before core's delay. Core has already applied its delivery
  policy (`!` protection, staging, size), so the driver adds and interprets
  nothing. That policy also keeps a bracketed-paste marker out of the text: the ESC
  of an `ESC [ 200 ~` or `ESC [ 201 ~` in a message becomes the visible `␛` before any
  host pastes, so a message cannot end the host's paste early.
- **`capture`:** `lines: 0` asks for the visible screen, as tmux reads it.
  `lines` of 1 or more asks for the tail of the pane's text, with at least the
  last `lines` lines. A driver must not refuse `lines: 0` as `bad_request`.
- **`focus`:** `previous` is optional and additive: the pane ID the host showed
  before this focus, read by the driver in the same call. An absent `previous` (any
  driver predating it, or one that could not read it) is unknown, and core never
  guesses one; a value outside the declared pane-ID syntax fails the answer. Which
  views move is the host's: Herdr moves every client attached to the server.
- **Missing pane:** each of these answers `not_found`.

**Core capture selection.** `tmt check <target> --capture-only` (alias `read`)
accepts a name, pane or canonical lowercase UUIDv4. A UUID selects its recorded
binding without falling back to a UUID-shaped name. Optional `--expect-name <name>`
requires a UUID and `--capture-only`; a retired or renamed identity refuses with
`IDENTITY_CHANGED` (exit 5) before capture, and an unknown UUID with `NAME_NOT_FOUND`
(exit 3). Expected names use Core's canonical name comparison. Capture-only never
delivers a Digest checklist. Ordinary check retains name/pane routing; capture line
counts, output and this driver's wire requests are unchanged.

**Core directional focus.** `tmt focus <target> --into <left|right|up|down>` is a
Core host action, not an external-driver wire operation. External drivers,
including Herdr, default to `HOST_UNSUPPORTED`. On tmux, Core verifies the caller
pane and target on the same server, reads the caller window layout once, and
swaps the target with its visible directional neighbour using `swap-pane -d`.
The caller keeps focus and no pane is killed; the target may be in another window.
Touching edges cross one border cell and perpendicular spans must overlap. Core
prefers the neighbour containing the caller midpoint, then largest overlap, then
smallest left/top. It never wraps and refuses a zoomed window as no neighbour.
Success is `{"swapped":{"pane":"<target>"},"with":{"pane":"<neighbour>"}}`;
already beside is `{"swapped":null,"with":{"pane":"<neighbour>"},"already":true}`.
Refusals use the ordinary focus error envelope: `HOST_UNSUPPORTED` for an
unsupported host, no caller pane or the caller as target; `PANE_NOT_FOUND` for a
missing target or visible neighbour. Binding and evidence errors retain focus's
existing codes. A name or UUID on another server remains inactive.

**Delivery outcome.** An `input` answer tells core whether text reached the
pane:

- **Not sent:** the answer is `unsupported`, `not_found`, or `bad_request`. A
  driver checks the request completely before any effect, so `bad_request`
  always means nothing was pasted.
- **Sent:** the answer is `{}`.
- **Uncertain:** anything else. That covers `failed`, `unavailable`, a timeout,
  a killed driver, and an answer that doesn't decode. Core reports
  `DELIVERY_UNCERTAIN` and never retries.

A driver never retries an `input` itself: a second paste could duplicate the
message. A driver that also lists `prompt` gets an `input` only after a
`prompt` answered `no_agent` or `unsupported`.

**Paste, then Enter.** Core may paste and press Enter in one call
(`enter: true`). Core may also stage them: `input(text, enter: false)`, then
after its paste-to-Enter delay `input("", enter: true)`. The delay stays core
policy, and a driver adds no delay of its own.

### `close`

- **Request:** `{"socket", "paneId", "panePid"}`. **Answer:** `{}`.
- **Optional.** A driver lists `close` only when it can close exactly one pane. A
  driver that does not, such as Herdr today, is never asked: `tmt stop --close`
  leaves its panes open and says so.
- **When core asks:** only for `tmt stop --close` and the same `close` of
  [`identity.stop`](extension-api.md#verified-stop-and-identity-remove), which a delete on
  the board uses, after the member's agent was
  stopped (or had already ended), and only for the binding's own pane. Core
  first reads that one pane with `snapshot` and asks only while it is still the
  verified shell and carries `openedByTmt: true`. A pane without the mark or an
  unknown answer is never closed. A pane the snapshot proves absent needs no close:
  `--close` reports it already gone. Core sends at most one `close` per command
  and never retries it, whatever the answer.
- **Programs in the pane:** no driver tells what runs there: `command` is one name for
  display. Core reads the processes below `panePid` itself. When another program than
  the member's agent runs there, or the first process is no shell any more, a person is
  asked once, and the yes is only for what was named. When core cannot read them, or one
  began while the agent stopped, the pane stays open and the answer says so. What a
  program there runs elsewhere, such as over `ssh` or in a nested tmux, core does not
  see: it names the program in the pane.
- **What the driver closes:** exactly that pane, and only while it still runs the
  shell `panePid`; otherwise it answers `not_found`. It closes no neighbouring
  pane. A window or tab that holds only that pane goes with it, but a session,
  workspace or the host server never ends: a driver that cannot close the pane
  without ending one of them (the session's only pane) refuses with `failed`.
- **Missing pane:** `not_found`.

### `prompt`

| Operation | Request | Answer |
|---|---|---|
| `prompt` | `{"socket", "paneId", "text"}` | `{}` |

`prompt` is optional. Core calls it only when `capabilities.ops` lists it.

- **What it does:** the driver hands `text` to the agent the host recognizes in
  the pane, and the host submits it, pasting and pressing Enter in one step.
  Core has already applied its delivery policy (`!` protection, size), so the
  driver adds and interprets nothing, as for `input`. There is no `enter`
  member and no staging.
- **Size:** `text` is bound by the same limits as `input`'s `text`: core's
  message size policy and the 1 MiB request bound.
- **Order:** core sends a `prompt` only after the evidence and runtime checks it
  makes before an `input`. It falls back to `input` only when the answer is
  `no_agent` or `unsupported`.

**Delivery outcome.** A `prompt` answer tells core whether the agent got the
text:

- **Sent:** the answer is `{}`.
- **Not sent, core falls back to `input`:** the answer is `no_agent` or
  `unsupported`.
- **Not sent, final:** the answer is `blocked` (core reports the agent as
  awaiting approval), `not_ready`, `not_found` or `bad_request`. Core never
  types around an agent that refused.
- **Uncertain:** anything else. That covers `failed`, `unavailable`, a timeout,
  a killed driver, and an answer that doesn't decode. Core reports
  `DELIVERY_UNCERTAIN` and never retries.

A driver never retries a `prompt` itself and never falls back to raw input on
its own. Falling back is core's decision, because only core holds the runtime
evidence. Each request makes one attempt; a `blocked` agent is not prompted
again until a new request.

### `name-agent`

| Operation | Request | Answer |
|---|---|---|
| `name-agent` | `{"socket", "paneId", "panePid", "bindingId", "name", "expected"?}` | `{}` |

`name-agent` is optional. Core calls it only when `capabilities.ops` lists it.
A host without agent names does not list it.

- **What it does:** with a `name`, the driver gives that agent name to the
  agent the host recognizes in the pane, over any agent name it has. With
  `name: null`, it takes the agent name away only when it equals `expected`;
  a different name, or none, stays and the answer is `{}`. `expected` is
  required with `name: null` and absent with a `name`; any other request is
  `bad_request`, never a clear. It changes the host's agent name only, never
  a label of the pane.
- **Fence:** the driver refuses with `not_found` unless the pane still exists,
  runs `panePid` and carries a marker with `bindingId`. It compares names
  from a fresh read of the host, not from an earlier snapshot. A list that
  does not say exactly what the pane hosts answers `failed`, and nothing is
  changed.
- **When core calls it:** with the identity's name after a committed explicit
  bind (`tmt name`, `this`, `add`, `marked`) and after a changed `tmt mv`;
  with `null` and the identity's name as `expected` just before `clear`;
  and with the identity's name after `tmt run` or `tmt resume` started an
  agent (automatic naming, below). Read commands and provider hooks never
  set a name. A binding cleanup (unbind, `tmt rm`, or a failed `tmt run` launch)
  may take away an agent name equal to the identity's name. Cleanup uses an
  atomic conditional clear after detach or retirement when supported; otherwise
  it reserves the pane, clears, then commits the change and releases the reservation.
  Neither clear holds the SQLite writer. A failed clear leaves a stale marker
  that a later bind may reclaim. Before `clear` the
  call gets at most half of the time left in the command's budget, and core
  goes on with the clear whatever the answer, except when the driver process
  could not be cleaned up.
- **Limits (best effort):** the guards use what the driver observes. Equality
  is not provenance: a clear also takes away an equal name that someone else
  gave. After a `tmt mv` the host refused, the agent keeps the earlier name,
  and a later clear with the new name leaves it. A host without
  compare-and-set does not show the driver a rename, rebind or new agent
  between its reads and its rename. `tmt this <name>` repairs a name.
- **Automatic naming (best effort):** after `tmt run` or `tmt resume`
  admitted the agent it started, core tries at most five times, 1 to 31 s
  after the start, and again only after `no_agent` or `not_ready`. Each try
  reads the pane's `agentName` first; an agent that already has a name keeps
  it. Before that read and again right before the set, core checks that the
  same launch still holds the binding: the same binding, and `tmt run` and
  its child both alive. It prints nothing, except one warning after the agent
  exits when a driver process it started could not be cleaned up. It does
  not check that the command is a known agent, so a command the host never
  recognizes costs up to five `no_agent` calls. An explicit bind or `tmt mv`
  sets the name over any name. Accepted limits: a rename (`tmt mv`, `tmt this` or in the host)
  between that read and the set, or while the set runs, can be overwritten
  with the older name, and an unbind while it runs can leave the name;
  `tmt ls` shows the difference. When the agent exits, `tmt run` waits at
  most 3 s for a running try, then leaves it to end on its own and drops its
  result. The driver honors `deadlineMs` itself: after `tmt run` is killed
  with SIGKILL, nothing in core ends a call that ignores it, as for any
  driver call.

| Answer | Meaning |
|---|---|
| `{}` | The agent has the name, or the clear was done or had nothing to do. |
| `refused` | The host refused the name. The agent keeps its earlier name. |
| `no_agent` / `not_ready` | The host recognizes no agent in the pane, or it is still starting. |
| `not_found` | The fence failed. |
| `failed` | The driver could not read exact evidence, or the call failed; the name may or may not have changed. |

The Herdr driver runs `herdr agent rename <target> <name>` or `--clear`, and
reads names with `herdr agent list` before its fence (`pane list`,
`pane process-info`). A Herdr agent name matches `[a-z][a-z0-9_-]{0,31}`; the
driver answers `refused` to another name before any call, and to Herdr's
`invalid_agent_name` and `agent_name_taken`. Herdr removes an agent name
itself when the agent exits or is replaced. Herdr 0.9.3 has no
compare-and-set for agent names.

## Runtime drivers

A runtime driver tells TMT about one coding agent. Most of what core needs
happens on an agent's hook, where every call to a new process would cost 25
to 300 ms of a 2 s budget. So the driver declares that part once, in
`capabilities`, and core applies the declaration itself without starting the
driver: recognizing the agent's command, naming the caller's session and
decoding hooks. Core runs the driver only for the work a declaration can't
describe: finding the agent's files, building a resume command and reading
usage from a transcript.

A runtime driver delivers nothing. Core delivers to an agent through its
host, with its own delivery policy. Channels such as Claude's MCP channel and
Codex's app-server stay built in.

### Runtime `capabilities`

```json
{"protocols": [1], "kind": "runtime", "name": "kimi", "version": "0.1.0",
 "ops": ["locations", "resume", "usage"],
 "executables": ["kimi"],
 "env": ["KIMI_HOME"],
 "sessionEnv": "KIMI_SESSION_ID",
 "hooks": Hooks | null}
```

- **`kind`:** `runtime`.
- **`name`, `version` and `protocols`:** as for a host driver. The name is
  also the harness ID stored with a session.
- **`ops`:** `locations` is required; `resume` and `usage` are optional.
  `usage` needs `hooks` with an `idle` event and a `transcript` field.
- **`executables`:** 1 to 4 distinct bare command names, each 1–64 of
  `[a-z0-9._-]` and starting with a letter or digit. A pane command whose last
  path component equals one of them is this agent. `tmt run` with no command
  starts the first.
- **`claims`:** optional boolean, default `true`. `false` disables command
  recognition without changing the declared operations; skills-only drivers
  use it to avoid claiming a runtime.
- **`env`:** at most 4 environment variables that `locations` reads, each
  `[A-Z][A-Z0-9_]*` and never `TMT_*`.
- **`sessionEnv`:** the variable that holds the caller's provider session ID
  in the agent's environment, or `null`. It follows the `env` rules. Core
  reads it itself. A session ID is 1–256 bytes, not blank, with no control
  characters.

A `Hooks` declaration:

```json
{"format": "sessionHooksJson",
 "fields": {"event": "/hook_event_name", "session": "/session_id",
            "model": "/model", "transcript": "/transcript_path",
            "turn": "/turn_id"},
 "events": [
   {"name": "SessionStart", "effect": "start", "by": "/source",
    "values": {"startup": "started", "resume": "resumed", "clear": "cleared",
               "compact": "compacted", "fork": "forked"}},
   {"name": "SessionEnd", "effect": "end", "by": "/reason",
    "values": {"clear": "cleared", "resume": "resumed", "logout": "ended"}},
   {"name": "UserPromptSubmit", "effect": "working"},
   {"name": "Stop", "effect": "idle"}]}
```

- **`format`:** `sessionHooksJson` only. `tmt setup` writes one command entry
  per declared event into the settings file that `locations` names, in the
  layout the built-in Claude and Codex hooks use. It asks before it writes,
  as it does for those.
- **`fields`:** where each value is in a hook's JSON payload, as JSON Pointers
  ([RFC 6901](https://www.rfc-editor.org/rfc/rfc6901)) of at most 128 bytes.
  `event` and `session` are required; `model`, `transcript` and `turn` are
  optional.
- **`events`:** 1 to 8, with distinct names of 1–64 characters of
  `[A-Za-z0-9_]`. Each has an `effect`:

| Effect | Meaning | `by` and `values` |
|---|---|---|
| `start` | A session began or changed. | Required. Each value is `started`, `resumed`, `cleared`, `compacted` or `forked`. |
| `end` | A provider session ended or changed; the runtime process may remain alive. | Required. Each value is `cleared`, `resumed` or `ended`. |
| `working` | A turn began. | Not allowed. |
| `idle` | A turn ended. | Not allowed. |

`by` is a JSON Pointer like the fields, and `values` holds 1 to 16 entries
whose keys are 1–64 bytes of text.

A verified provider end retains the exact process/session key and launch owner,
records its session transition, and leaves stored runtime readiness Unknown until a
fresh SessionStart admits the same live incarnation's next session. Such a
binding is awaiting its next session. When it is launch-owned, the next verified
turn end or prompt from that same incarnation, with that launch owner still live
and verified as a launch's hooks verify it, also continues it with the session
that event names, so a lost start cannot strand the member. A clear or resume start for
another session that arrives while the binding still runs is held: the binding
waits as above with its key unchanged. A running binding, another process or a
binding without a launch owner never changes the session this way. Only
conclusive process loss or owned-child exit makes the runtime Ended; provider
end never proves it. Stale session keys and unverified replacement processes
cannot change that observation.
Delivery probes can report Running after provider end (including legacy Ended)
only for an exact live process under the verified pane and an exact live launch
owner when recorded, without rewriting storage; shared servers outside that
ancestry remain unverified.

**Decoding a hook.** Core reads the payload: at most 64 KiB and one JSON
object. It finds the event whose `name` equals the string at `fields.event`,
and reads the session ID at `fields.session`. For `start` and `end` it maps
the string at `by` through `values`. Core ignores the payload, changing
nothing, when:

- no event matches;
- a required value is missing or isn't a valid string;
- a `by` value isn't in `values`.

An optional field that is missing or invalid reads as absent: `model` is 1–256
bytes of text, `transcript` an absolute path, and `turn` follows the session
ID rule. What a decoded event does to a binding is core's policy, the same as
for the built-in drivers' hooks.

### Runtime operations

Built-in runtime drivers own interactive launch policy and refusal explanations;
this adds no external driver wire operation. TMT-managed Codex run/resume (including
Ops launches) uses embedded `--no-daemon`. TMT never adds `--add-dir` or reads
sandbox settings from profiles to decide launch permissions. User roots and
options stay intact. Remote connections, utilities and enrolled channels keep
their connection modes. TMT does not edit provider configuration.

Antigravity numbers model calls from zero. PreInvocation with
`invocationNum: 0` starts the turn. With `initialNumSteps`, call 1 is the
first follow-up after a tool. Without that field Core also accepts the
legacy one-based form, where call 1 starts the turn. An ordinary Stop can
supply a delayed first final after activity went idle. Once the batch has
a final, a different ordinary final requires a new admitted start. Explicit
continuations retain their own handling.

Antigravity does not fold queued text into the running turn. A queued request
waits for its own matching PreInvocation. After Stop, an idle session can
start that turn even with a later invocation number if the complete normalized
input matches a pending delivery. Antigravity may join several queued Chat
requests in one new input. In that case the [request matching rules](request-response-v1.md)
bind the complete group to the same turn. Repeated tool input during the previous turn
cannot bind it. The previous Stop cannot answer it. With no matching start the
delivery expires only after the 600-second binding window.

BeforeDigest cannot settle an empty Antigravity turn before Stop. If Stop
has no final, the consented transcript fallback reads one bounded tail.
An admitted batch still missing its final at an indexed USER_INPUT records
a pending Stop. The flusher, snapshot drain or direct fallback makes one
follow-up read scoped to that input and batch. A later input fences off its
own answer. Only a completed read at the matching input can settle empty.
An exhausted drain leaves the event pending. The two-second hook budget
reserves 200 ms for the parent and 100 ms for commit. The last 100 ms of
the remaining time is for the read. A detached worker resuming an overdue
event reads immediately with that same 100 ms bound.

The queue JSON stays unchanged. Ordinary event IDs remain UUIDv4. A pending
Antigravity final uses UUIDv8, in hexadecimal `a67901ss-sssr-8ddd-vrrr-rrrrrrrrrrrr`.
The tag `a67901` identifies layout 1. The five `s` digits hold USER_INPUT
step 0–999999. The three `d` digits hold 101–1800 ms of remaining work from
the event timestamp, including commit. The high two bits of `v` are binary
10 (RFC variant). Its low two bits and the sixteen `r` digits retain 66 random
bits. Invalid or unrecognized IDs supply no anchor. The ID grants no capture
authority. Frozen native readers handle this as an ordinary empty Stop.

Codex binds a delivered request to its matching UserPromptSubmit. A Stop for
that session and turn can store the final message as the reply. A queued
request waits for its own turn. An empty Stop supplies no answer. A managed Codex
batch ID commits to the prompt selection as a UUIDv5 over a versioned JSON
tuple of domain, selection fingerprint, binding, session, runtime PID and start,
provider turn and creation time. A mismatch indicates changed selection or
unverified older evidence. TMT refuses capture and keeps the receipt prompt.
Usage updates alone do not change selection. A valid explicit reply and a captured reply compete for one durable result. The first
wins even if the second body differs. Receipt validation still applies.

A shared Codex caller keeps `CALLER_IDENTITY_AMBIGUOUS` and reason
`codex-shared-server` with the restart command `tmt run <name> codex`.
A confirmed storage write denial with `CODEX_SANDBOX` set keeps
`STORAGE_NOT_WRITABLE` and reason `codex-sandbox`. The human and JSON fixes
for `reply` and `x ack` explain final-message capture only when read-only
discovery verifies the managed launch for the current thread and the caller
matches its live process ancestry or verified shared server lease. Environment
markers alone never prove capture. Missing, stale or unreadable evidence directs
the user to restart with `tmt run <name> codex`. For other writes TMT
names the data directory and directs the user to Codex approval if policy
allows it. Never retry anonymously or change provider configuration.

Failed caller-process observation keeps `CALLER_IDENTITY_AMBIGUOUS` (exit 1),
with bounded plain-English context in the human and JSON message. The context names
only the failed observation and its safe failure category, without argv,
environment, process output or additional paths. The caller stays unverified;
no inherited pane or stored session key substitutes for the missing proof.
Observation failure does not add either refusal reason or a new recovery command.
Other runtimes and storage failures retain their own existing errors.

| Operation | Deadline | Answer bound |
|---|---|---|
| `locations` | 1 s | 4 KiB |
| `resume` | 1 s | 4 KiB |
| `usage` | the hook's remaining time, at most 1 s | 4 KiB |

A driver answers `unsupported` to any operation it doesn't list, including
every host operation. The agent and name codes (`no_agent`, `blocked`,
`not_ready` and `refused`) are a failure from these operations.

#### `locations`

- **Request:** `{"home": "/Users/ann", "env": {"KIMI_HOME": "~/kimi"}}`. `env`
  holds only the declared variables that are set.
- **Answer:**

```json
{"configDirs": ["/Users/ann/.kimi"], "skills": "/Users/ann/.kimi/skills",
 "hookSettings": "/Users/ann/.kimi/settings.json",
 "transcriptRoot": "/Users/ann/.kimi/sessions"}
```

Every path is absolute, at most 1024 bytes of text, with no `.` or `..`
component. `configDirs` holds 1 to 4 paths.

- **`hookSettings`:** required when `hooks` is declared, otherwise `null`. It
  lies inside one of `configDirs`.
- **`skills`:** lies inside one of `configDirs`, or is the skills root that
  agents share, `<home>/.agents/skills` (Codex, Gemini CLI and OpenCode read
  that one).
- **`transcriptRoot`:** required when `usage` is declared, otherwise `null`.

`tmt setup` writes to `skills` and `hookSettings`, so a driver can point it
only at the agent's own directories or the shared skills root.

Core uses each one:

- **`configDirs`:** the agent counts as installed when one exists.
- **`skills`:** where `tmt setup` installs TMT's skill.
- **`hookSettings`:** where `tmt setup` writes hooks.
- **`transcriptRoot`:** the only directory whose files core passes to `usage`.

#### `resume`

- **Request:** `{"session": "…", "model": "…" | null}`. `model` is only a
  model a hook reported for that session; otherwise it is `null`.
- **Answer:** `{"argv": ["kimi", "--resume", "…"]}`.

`argv` holds 1 to 64 strings without NUL. Its first is one of the declared
`executables`, as written there. Core starts it directly and never through a
shell. Any error answer, a timeout or an invalid `argv` means the resume
failed: core reports it and starts nothing. A failed resume never starts a
fresh session.

#### One member in another host

`tmt resume <identity> --move` continues a member in the caller's pane, whichever
hosts the two panes belong to. `resume` and `resume --move` are the only owners of
a start; a workspace restore runs `resume` and holds no launch code.

- **Restart record:** the identity's remembered session and launch preset, read
  live from Core's storage at the start. No host, snapshot or driver holds a copy.
- **Source:** each host answers for its own pane. An answer that is missing or
  uncertain refuses the move, and the member stays where it is.
- **Order:** the old agent is confirmed ended before the binding moves, and the
  new agent starts after that. A refusal before the stop changes nothing. A
  failure after it keeps the identity and its session, so `resume` can try again.
- **What the stop would lose is asked first.** When the agent is in a turn or an approval, or the input line of a
  Claude or Codex holds text that was not sent, a person at a terminal reads what would be lost, with the text quoted,
  and answers `[y/N]`. Without one, and with `--json`, the move is refused with `MOVE_LOSES_WORK` (exit 5), which names
  `--now`: that option says yes. A screen that cannot be read counts as one with text. An ended agent, or an idle one with an
  empty input line, moves without a question. `--driver` asks the agent for a handoff instead, and a
  [restart](#restart-in-place) does not ask.
- **The pane left behind:** its host clears the member's marker, best effort. The
  pane stays open, except that a built-in terminal ends with the agent it ran. One
  that stays, because a person's shell runs in it or it did not close, is named on
  standard error, with the command that ends it only when its supervisor is proven.
  One that has another binding by then is left alone. A window attached to the old terminal
  says where the member is and returns; it does not offer to resume it.
- **Plain `resume` moves a member whose agent has ended** and whose old pane is
  still open, as `--move` does, except a built-in terminal, where it starts again.
  `--move` in the member's own pane is a plain `resume`.
- **A member without a recorded agent** in an open pane, as after a start that failed on a
  busy store, moves the same way, with `--move` or without, when the terminal of that pane
  holds shells and nothing else. Any other process there, also a background one, refuses the
  move, because it may be the member's agent. The refusal names it and the steps by hand.
- **Plain `resume` never moves a running member.** It answers `ALREADY_RUNNING`
  (exit 5) with the host and pane, here or in another host. An agent that is
  suspended or cannot be confirmed is `RUNTIME_CONFLICT` (exit 5). An agent whose
  pane is proven gone is ending, not running: `resume` waits up to 10 s for that
  exact process and its launcher to end, then starts. If they do not end, it
  refuses with `RUNTIME_CONFLICT` and names the process.
- **After a failed start** the session is marked stale and kept. The next `resume`
  tries it again without an option. A new conversation is offered only when the
  provider's transcript of the session is gone.
- **"Started" on the built-in host** is said once the agent reported its session, or
  still runs 5 s after its launch. An agent that ended by then is `COMMAND_EXITED`
  with its last output and a status that is not 0.
- **A start on a busy machine:** each tmux command of `run` and `resume` has 5 s
  to answer. The refusal names the one that did not; it is never sent again. When
  only the member's record changed, because another command cleared its lost pane,
  `resume` looks again, at most twice, and starts it. When another command starts
  the member, the refusal says where.
- **One process per session.** A member can lose its binding while its agent still
  runs: its host lost the marker, or another command cleared the lost pane while
  the agent was ending. `resume` then waits up to 10 s for the process that the
  session's last hook reported; `resume --move` does not wait. If it still runs,
  both refuse with `RUNTIME_CONFLICT` and name it. A shared Codex server proves
  nothing here.

#### Built-in driver switch

`tmt resume <identity> --driver <driver> [--model <model>]` is an explicit
same-machine switch, not an ordinary exact resume. It implies `--move`: launch
in the verified caller pane, never take over another terminal or type a shell
command into it. `--move --driver` is equivalent. The current binding and runtime
remain singular; identity-owned storage retains one exact session per driver,
including its opaque state, stale/pending marks and associated launch choices.
Switching back resumes that driver's record; first use starts a new session.
No model, effort or channel choice is borrowed from another driver. No provider
settings are edited. Retirement clears current and inactive resume records.

Preflight selects the target command/settings and verifies the caller destination
and old attachment before any handoff or signal. Only a verified private main
foreground may be stopped; shared/channel servers, nested providers, an agent
that is itself the pane process, and unknown or suspended evidence refuse.
An already-exited old agent needs no handoff or signal. A caller already in the
identity's pane may launch only when that old agent has conclusively ended.

A live old agent receives one ordinary receipt-bound request to write its handoff
into identity notes, with a 30-second answer deadline. Uncertain delivery or timeout
never authorizes a resend. The fallback is a no-follow notebook prefix of at most
16 KiB, explicitly marked when truncated, plus at most 20 open-request metadata
items (ID, sender ID and age, with an overflow marker). No request body or receipt
is copied. The new driver's first input labels all of this as untrusted context
and points to `tmt x show <request-id> --incoming --identity <name>` for request
details. Literal closing notebook delimiters are escaped within the notes; text
is never completion evidence.

After handoff, re-read and revalidate the old attachment, caller destination and
session preferences. Reuse the move path's immediate native PID/start recheck,
one TERM and three-second exit allowance, with no force or signal retry and no
writer transaction across the wait. The target record is rechecked before
activation. Partial failures say whether the old agent ended, the binding moved
and a new agent launched, and retain the explicit driver/settings in the retry.
A failed spawn never erases another driver's retained record or silently falls
back to a different provider.

Built-in drivers own initial-message argv composition; this adds no external
agent-driver wire operation. Drivers without that capability refuse before
stopping anything. A message-channel launch that cannot accept initial handoff
input refuses before handoff or stop and offers `--no-channel`; existing channel
admission and initial-prompt refusals remain unchanged.

`tmt resume <identity> --new` starts the same identity's driver with a fresh
session: the remembered session's driver, else the preferred one. It stops
nothing and asks nothing of an old agent; a live one refuses as for an ordinary
resume. The fallback handoff above is its first input, under the same
initial-message and channel rules. It replays the launch preset associated with
the old session (executable, isolated provider profile, settings, environment keys), keeps that preset under
`resume.driver.<harness>`, and clears no record before launch: the new session's
start hook replaces the remembered session, so a failed or unconfirmed start keeps
it for `--retry`. `--new` conflicts with `--retry`, `--move`, `--show`, `--forget` and
`--forget-launch`. With `--driver` it is a switch that starts that driver's new session.

#### Restart in place

`tmt restart <identity>` runs these same paths for a member anywhere, with the same
checks, one handoff request and one TERM. A detached worker records the
[member operation](identity-status-v1.md#member-operation), takes the machine's one
operation turn, asks for the handoff when the conversation will change, and stops the old
agent. The launcher that ran that agent sees it end, claims the operation and runs the
ordinary `tmt resume` in its place, so the pane, folder and environment stay. The worker
never types into a pane. A launcher runs for as
long as its agent, so an update can leave it with a store that it cannot read: it then asks the
installed `tmt` to claim the operation (`__member-take-over <identity-id> <pid> <start>`, which
answers the words of the resume as one JSON array) and runs that. For a tmux launcher that ended
without a claim, the worker starts the agent in the place of the pane's shell, only when that same
shell is at its prompt with nothing below it; a new shell follows the agent. When no launcher is left, the built-in host relaunches the
member's own terminal, a host with a launch template opens a pane, and any other host
fails with the command to run. An agent that the TERM did not end within the stop's 10 seconds
has 20 more: when it ends in them the restart goes on, else it fails and names the command
that brings the member back later. An agent that its shell holds suspended, as after Ctrl-Z in
a tmux pane, refuses with `RUNTIME_CONFLICT` before anything is recorded or stopped: the shell
reads the keys there, so only `fg` typed in the pane lets a restart keep that place. One that a
signal from outside suspended still has its terminal and is restarted. Model or effort given to a restart is kept in the
session's launch preset; `tmt resume --model` stays one-off. A restart that
continues a conversation makes the transcript check before it is recorded and again before
the stop, so a conversation that cannot be continued refuses while the old agent still
runs; the start itself then skips the check. The check uses the provider folder of the place
where the next agent starts: the running agent's own environment, or that of the built-in
terminal when the agent has ended. An ended member that gets a new pane is checked by the
resume in that pane. When TMT cannot read the environment, a missing file proves nothing and
the restart goes on.

A running agent that has told of no conversation, as at a sign-in, is replaced by a new
conversation and not asked for a handoff. So is a Claude agent whose conversation has no file because
it surely had no turn: its record is still the one of its start, and no turn end was
captured since. Either one that begins a turn before the stop is kept, and the restart fails. With
`--when-idle` the restart goes back to `waiting` and continues that conversation when the
turn has ended, unless `--new` was asked for.
The new agent still gets the fallback handoff text when the member has notes, open requests
or a conversation of another tool. A member with none of these starts without a message.

#### `usage`

- **Request:** `{"session": "…", "transcript": "/Users/ann/.kimi/sessions/x.jsonl"}`.
  `transcript` is the path an `idle` hook reported. Core has resolved it and
  checked that it lies inside `transcriptRoot`.
- **Answer:** `{"contextTokens": n | null}`, where n is 0 through 2^53 − 1.
  `null` means the transcript shows no usage.

An error answer or a timeout leaves the remembered usage unchanged.

### States and retries

A runtime driver keeps no state between calls. Core stores everything, so a
driver or `tmt` that is killed and started again loses nothing. A failed or
late operation is not a cancel: it changes no session state, and core never
repeats it on its own. Late output from a killed driver is discarded.

### Runtime trust boundary

Everything in the host [trust boundary](#trust-boundary) applies, and:

- core checks an `argv` against the declared `executables` before it starts
  anything, and checks every path against the rules above before using it;
- a driver receives only what each request lists: never message text,
  tokens, receipts or other identities' data;
- core alone decides what a decoded hook does to a binding, and keeps
  binding checks, storage, `!` protection, delivery and retry policy.

**Installation refuses a runtime driver when any of these hold:**

- its declaration is invalid;
- it uses a built-in driver's name, or another installed driver's;
- one of its executables is claimed by a built-in driver or by another
  installed runtime driver, when `claims` is true. In this protocol a runtime driver cannot take
  over a command that a built-in driver handles.

Approval also calls `locations` for the current home and declared environment,
and accepts the skills target only inside one of its `configDirs` or as the shared
skills root of that home, `~/.agents/skills`.
The shared locations client is the same admission boundary setup must use before
writing. The consent view lists executables, claims, the direct argv rule, operations,
hook events, `configDirs`, skills, hook settings, transcript root, declared `env`
names and `sessionEnv`. It never prints environment values. Approval writes no
provider files; setup retains its separate consent.

An upgrade that declares more (an executable, an environment variable, a hook
event, or an operation) reads as `changed` and isn't run
until it is approved again. For the first-party driver that release ships,
TMT approves it again itself when a command that works with hosts next runs,
and prints one line saying so; a first-party driver the user removed with
`tmt driver rm` is approved again only by `tmt driver install`.

## Host list

`tmt host ls --json` reads local hosts without starting a host or approving
or renewing any driver. It is unavailable over Remote. The version 1 document
has `version:1` and a `hosts` array. Each row has this shape:

```json
{"host":"rex","title":"Rex","state":"ok","status":null,
 "error":"driver does not support host-status"}
```

Rows list tmux and the built-in terminal (`pty`), registered host drivers
in registry order and any remaining shipped drivers. The title falls back
to the shipped name or driver identifier. `state` describes approval as
`builtin`, `ok`, `unapproved`, `changed` or `missing`. Only `ok` drivers
that declare [host-status](#host-status) are called. Each probe runs
independently with a one-second budget. Exactly one of `status` (the
host-status answer) and `error` (text) is non-null. On errors the state
of the host program is unknown. Other rows still arrive and the command
succeeds. An unreadable registry fails the command.

tmux uses the caller's socket or the local default. Its session name is
both identifier and display name, with tmux's own naming rules. The built-in
terminal is part of the running TMT program, has no sessions and reports
TMT's version. Its availability says nothing about individual members.

## Launch templates

`tmt run --host HOST --session NAME MEMBER PROVIDER [ARGS...]` uses the host
template from any terminal or script. It checks the original caller's launch
options before opening one pane in the current directory without taking focus.
The host must already be running. The template creates a missing session.
tmux uses the caller's server or its default and names the window after the
member. Rex keeps its own window name. Herdr has no launch template and the
built-in host has no sessions. Options after the provider belong to it.

With `--json` before the member, the result has `member`, `host`, `session`,
`pane`, `status` and `message`. A member confirmed running in the opened pane
returns `started` and exit 0. Otherwise a known pane stays open, with
`unconfirmed`, exit 1 and a `tmt check` suggestion. TMT never retries the open.
For tmux, the opener records the launch origin only after matching the new
pane, server, process and member binding. The normal `stop --close` checks
still apply, including keeping the last window of a tmux session open.

`tmt host templates [--json]` reads, per host, the template its `launch`
capability describes. It is read-only: it needs no caller pane and creates no
pane or session. It lists tmux first, then the built-in `pty` host, then each
approved host driver in the registry's order:

```json
{"version": 1, "callerHost": "tmux", "hosts": [
 {"host": "tmux", "state": "builtin",
  "launch": {"argv": ["sh", "-c", "…", "tmt-launch", "{session}", "{command}"],
             "placeholders": ["session", "command"]}},
 {"host": "herdr", "state": "ok", "launch": null}]}
```

- **`state`:** `builtin` for tmux and the `pty` host; for a driver, its approval state (`ok`,
  `changed`, `missing`). Only an `ok` driver offers its `launch`: a changed or
  missing executable's command line is not the one the user saw, so it reads
  `null`.
- **`launch`:** `null` when the host publishes none. Core validates a stored
  template again on every read.
- A user's own template for a host is the caller's setting. Core keeps none.
- **`callerHost`:** an advisory default read from the caller's environment
  locators: `pty` inside a built-in host member, `tmux` inside tmux (also when
  tmux runs inside another host), an approved driver's name when only that
  driver's declared variables are set, and `null` only when no locator names a
  host (a plain terminal). It is absent when the locators name more than one
  external host; a client then keeps its own default, as with an older Core.
  It is not evidence: no driver or tmux is
  run for it, and it never selects, binds or launches anything by itself. A
  client uses it only to preselect a choice the user can change. Implicit
  selection keeps its own rules. A client that does not know the field ignores
  it.

The tmux template is built into the CLI: `sh -c` with the session and the command
as positional arguments, so nothing is interpolated into the script. It opens a
detached window in the session, or creates a missing session detached with the
command as its first window. The pane runs the command in a child shell while
catching `INT` and `TERM` in the outer wrapper (never ignoring them, so the
launched agent keeps default signal disposition), and once the command ends it
replaces the outer wrapper in place (`exec`) with the user's login shell
(`$SHELL -l`, falling back to `/bin/sh -l`). That leaves a usable shell in the
pane at the same `pane_pid` when the agent exits, fails, or is stopped by
`SIGINT`/`SIGTERM`. It then sets the pane option `@tmt.opened` on the pane it
opened, and prints that pane's ID. An empty session or command is refused before
tmux is reached (exit 2), because tmux reads an empty session target as any
session. A session name holds no `.` or `:`, which tmux rewrites. Because the
pane stays alive at the fallback shell after the command ends, a command that
exits quickly still leaves the pane open and marked `@tmt.opened`.

The `pty` template opens no pane, and the built-in host has no sessions. `{command}` must
itself be one built-in-host launch, `tmt run --host pty NAME TOOL …`, and the template runs
it whole with `sh -c`, so exactly that member starts (#5536). `{session}` is filled only
because the grammar requires it; the built-in host ignores it, and it is never run.
`tmt run` starts the member's supervisor in the background and returns once the managed
launcher is admitted, printing the host and the bound name. A provider that ends during
startup instead returns its own status and output, and a temporary identity it was bound
as does not remain. Closing the terminal that ran the template leaves the member running.
The template writes no mark, because the host itself answers whether tmt opened a
built-in pane. An empty command is refused (exit 2) before anything runs, and the `tmt`
it names is the one found on `PATH`.

The Rex template needs a running Rex server and never starts one. It opens a pane in
the session with that label, or creates the session, without taking the focus, and
prints the pane ID. The command runs in the user's login shell under a wrapper named
`tmt-pane` that becomes a login shell when the command ends.

## Rex

`tmt driver install rex` approves the driver that the installed release serves. The
approval records the path and digest of that release's `tmt`, read from the active
install receipt and never from another file. An upgrade renews it unless the driver
declares more than was approved. A build that is not an installed release offers no
Rex driver by name; approve its `tmt` by path.

- **Pane IDs:** `rex_` and the 32 hex digits of the Rex block ID.
- **Markers:** Rex keeps none, so the driver uses its [state directory](#state-directory).
  Rex brings block IDs back after a restart with new processes, so no binding survives
  one: resume the agents.
- **`close`:** only a pane whose process is the template's `tmt-pane` wrapper, checked
  when the marker is published and kept beside it. Core refuses any other pane before
  the call, from `openedByTmt`; the driver itself checks the shell pid.
- **Limits:** the caller's server is `REX_SERVER`, or the user's default server when a
  pane has only `REX_BLOCK`; a server at another socket that does not set `REX_SERVER`
  is not found. Remote Rex hosts are not used. Tested with Rex 1.0.1.

## Trust boundary

Everything a driver prints is untrusted input. Core bounds it, parses it
strictly, and checks every ID, pid and string against the declared grammar
before use. Core also decides from its own evidence:

- a pane is bound only when core's check of the process identity matches;
- the server's and each pane shell's incarnation are core-observed: core takes
  its own start token for the pid a driver names and never stores or compares
  a driver's `startTime`;
- runtime and liveness come from core's own process inspection of the pane's
  shell (status is not a driver operation);
- a server's loss is proved only by core's own process check. A pane is lost
  only when a snapshot of that same, core-verified server omits it or shows
  another shell. A driver that is missing, changed, failing or out of time
  leaves a binding Unknown, never retired;
- deliveries are accepted only through core's receipt logic.

**What a driver receives:** it never receives tokens, receipts, requests or
other identities' data. `caller` receives only the variables the driver
declared.

**What a driver must not do:**

- open or write TMT's database or files. The one exception is the driver's own
  [state directory](#state-directory), which holds nothing of core's;
- change consent;
- run as another user.

This is a contract that core's checks enforce at the boundary above. It is not
an operating-system sandbox: the driver runs as the user.

**Consent:** an installed driver is consented and fingerprinted like an
extension hook, in `<global>/drivers.json` (mode 0600, replaced atomically).
The consent view shows a `launch` template as "opens panes with", and a shipped
driver's upgrade that adds or changes one needs approval again.
Approval requires a regular executable owned by the user, with neither it nor
its directory writable by anyone else. It records the path, the SHA-256
digest, the metadata fingerprint and the capabilities. Checks at use:

- **Every call:** ownership and the fingerprint (a stat).
- **Once per process:** the digest, on the driver's first use. Hashing a large
  driver on every call would cost more than the calls themselves.

A changed executable is not run until it is approved again. There is no PATH
discovery, and at most 16 drivers can be approved.

**Who approved it.** `drivers.json` and `extension-hooks.json` say what is
installed; they grant nothing. TMT starts a driver or an extension's hooks only
if `programs.json` in the user's
[private state folder](orchestration-v1.md#background-clock) for this data
folder holds the digest of exactly this entry: its name, path, file digest,
fingerprint and capabilities, and for a runtime driver its locations.

- `tmt driver install` and `tmt extension hooks enable` write that record first.
  When it cannot be written, nothing changes and the message says why.
  `tmt driver rm` and `tmt extension hooks disable` withdraw it, so an entry
  that appears again needs a new approval.
- **Programs that come with TMT need no question.** These are the Herdr and Rex
  drivers and the hooks of an official extension, when the receipt of the
  installation holds this file. When no installation manages the running TMT, such a program
  counts if it lies in the same folder as TMT, outside the data folder; this
  also covers a new build of a driver. TMT asks a shipped driver for its
  capabilities again rather than believe the entry. The next command that works
  with hosts writes the record.
- **Everything else waits for `tmt approve`.** It lists the waiting drivers and
  hooks and the [checks](orchestration-v1.md#check-jobs) without an approval, and
  takes one answer for all of them. It uses the test of `tmt orch job approve`
  for who counts as the user, and starts none of the listed programs. An entry
  whose file has changed is named with the command that installs it again.
- Until then the entry reads as `changed`, `tmt host templates` gives no launch
  template for it, and the command goes on without the program. A person sees a
  line that names `tmt approve`, at most once a day.

## Conformance

`Check` in the [driverprotocol package](../go/internal/driverprotocol) runs a driver
through any invoker, a spawned executable or `Serve` in process. It checks:

- the capabilities and the envelope;
- `unsupported` for undeclared operations;
- `bad_request` for malformed requests;
- deadlines and bounds;
- every declared operation, against a pane and a target that don't exist, so
  running it against a live server changes nothing there.

Checks that need a bound pane belong to the host's own fixture. A host
driver conforms when `Check` reports no findings.

`CheckRuntime` does the same for a runtime driver. It runs every
operation, declared or not, and checks:

- the declaration, including its hooks;
- `locations` for a fixture home and an empty environment: every path must
  meet the rules, and the paths a declaration requires must be there;
- `resume` for a fixture session: either an `argv` that starts with a declared
  executable, or an error answer;
- `usage` for a transcript inside `transcriptRoot` that doesn't exist: either
  `null` or an error answer.

Nothing it asks changes the agent's files. A runtime driver conforms when
`CheckRuntime` reports no findings.
