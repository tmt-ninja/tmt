# Hosts, process effects, agent drivers and channels

Per-module rules for the host port, tmux and process adapters, agent drivers, provider
channels and the driver protocol. The owner map is in
[ARCHITECTURE.md](../../../../ARCHITECTURE.md#domain-and-state-ownership); wire formats are in
[driver-protocol-v1](../../../../contracts/driver-protocol-v1.md),
[claude-channel-v1](../../../../contracts/claude-channel-v1.md) and
[codex-channel-v1](../../../../contracts/codex-channel-v1.md).

## Ownership overview

### Process, tmux and host effects

`tmt-adapters::process` owns bounded child execution and byte observations (stream caps,
monotonic deadlines, group cleanup, reaping and invocation-owned SIGINT forwarding) and
native-first process-incarnation acquisition. `process::interactive` owns direct terminal children. `tmux` pins caller or recorded
sockets, with bounded budgets and no ambient fallback; a failed paste
or Enter is uncertain and never retried as unsent; [pane cosmetics](#host-port) own only pane-local badge overrides.

Driver-owned consumption attribution uses completed-record evidence ([consumption rules](identity-bindings.md)).

The CLI acquires caller-host evidence only for caller-scoped operations; explicit senders
and stored bindings retain their own authority. Caller-process observation failures retain typed adapter causes through the driver registry to bounded CLI context.
The CLI and the `delivery` and `pane_badge` adapters reach a terminal only through
`tmt-adapters::host::Host`; extensions never do (they read `tmt ls --json` and
`tmt whoami`), and the architecture guard rejects extension code that names the host
port, the tmux module or core's `binding`, `endpoint` or `host` model. Each built-in or external host implements `host::driver::HostDriver`,
and one binding policy in `host::driver::{status, send, focus, swap_into}` decides which
evidence makes a binding present and when input is blocked. A host with agent
names (Herdr) shows the identity's name as the agent's; the host's name is never
evidence and never copied back. Endpoint identity is
opaque to everything but its host: `HostKind` is pure data, evidence from another
host is `Unknown`, and only `tmt-core/src/host.rs`, `tmt-adapters/src/host.rs` and
`tmux/` may spell a built-in host's name. Core's delivery policy rewrites ASCII `!` to
fullwidth `！` in typed text and the ESC of a bracketed-paste marker to `␛`. The built-in host uses this seam in process.
`tmt-adapters::pty` owns per-member supervisors, crash residue cleanup under nonblocking
flocks, current screens, job-control pause and resume, terminals kept for relaunch until closed, bounded startup output and live attach with a streamed initial screen; CLI restores terminal modes and attaches interactive new built-in launches after confirmation.
[Terminal stream v1](../../../../contracts/terminal-stream-v1.md) and the
[host reference](#built-in-host) own snapshots and lifecycle.

### Agent driver registry

`drivers::Registry` uses `DriverDescriptor` and adapters for detection, setup, launch,
caller recognition, foreground argv/process selection, allowance reads and typed refusals.
Descriptors expose `driverSupport` as `full` (hooks/runtime) or `basic` (detection/skills).
Detection never starts agents; launches add no plugin arguments or persistent provider settings.
Rules: [agent drivers](#agent-drivers).

### Capture-only replies

A driver descriptor that sets `captures_replies` (today `agy`, #7126) receives requests
without a reply command. Core records the final of the turn the exact typed text started
as the request's reply ([contract](../../../../contracts/request-response-v1.md#capture-only-replies)).
Its Digest types one replyable request per idle paste and never continues a Stop.
Delivery refuses with `REPLY_CAPTURE_UNAVAILABLE` until the person runs `tmt setup <driver>`.

### Provider channel port

`tmt-adapters::runtime::channel` is the provider-neutral port; drivers own exact-launch
enrollment, transport and recovery. Delivery prefers the channel and forbids paste
on enrolled or uncertain evidence; no receipt means no replay. Module gates:
[provider channels](#provider-channels).
The [Claude](../../../../contracts/claude-channel-v1.md) and [Codex](../../../../contracts/codex-channel-v1.md)
contracts own behavior and limits.

### Driver protocol seam

`tmt-driver-protocol` owns host/runtime wire types and `tmt-host-grammar` owns host
syntax; [driver-protocol-v1](../../../../contracts/driver-protocol-v1.md) owns the wire contract.
`tmt-adapters::driver_protocol` owns explicit approval, automatic approval of the
shipped driver (`registry::approve_shipped`) and bounded calls; `host::external`
composes approved hosts. Core decides evidence; unavailable drivers
never prove loss. External runtime launch/setup/hooks remain unwired. Details:
[hosts and drivers](#driver-protocol-crates).

## Process and tmux effects

- `Host::for_caller` and its injected-runner variants retain the captured tmux
  locator: a valid socket is explicit, missing/empty keeps ordinary default
  selection, and malformed evidence refuses before a server call. Explicit
  recipient/workspace sockets take precedence. Caller snapshots retain metadata
  adoption. `Host::for_server` selects the recorded host and socket; its snapshots
  are read-only, with no marker initialization or ambient fallback. An explicitly
  empty pane scope reads only server evidence.
  Discovery of an external host's panes uses only its driver's `server` and
  `snapshot` (all panes, or one).

- A running-command handle separates launch from wait but keeps the original deadline and
  cleanup; an abandoned handle stops and reaps its child. Cancellable waits forward one SIGINT
  to their private group while retaining the unreaped leader and bounded checkpoint report.
  A repeat expires the wait; timeout/forced cleanup never confirms partial bytes. The resumable
  communicator uses bounded blocking slices against the original absolute deadline, including
  after pipe EOF. There is no second runner or signal/reader thread.
- `process::runtime` uses the runner's native process evidence before bounded `ps` fallback.
  Native Unknown or late evidence grants nothing and never triggers a second acquisition;
  only unavailable native acquisition falls back. Owned unreaped children retain zombie
  identity, also while exiting (BSD `ps` flag `E`, shown as `?E` on Darwin); ordinary runtime
  observations treat zombies, an exiting process and a process being reaped (`X`) as gone. An
  exiting process may still hold its descriptors.
- `process::interactive` runs direct-terminal children: terminal interrupts reach the child,
  wrapper TERM/HUP are forwarded to the owned child only, and a notification failure degrades
  supervision instead of killing a live agent. Abandonment terminates, then kills and reaps
  that child, never the shared process group.
- `process::detached` validates startup before handing the same child to one blocking
  waiter thread. Returning or exiting never joins it; the worker may outlive its caller.
  Waiter-start failure retains the original bounded kill/reap ownership.
- tmux deadline, I/O, spawn, output-limit and signal failures during target resolution stay
  `RECONCILIATION_FAILED` (exit 1), not `PANE_NOT_FOUND`; a completed lookup with no valid
  pane ID is "no target". Socket denial is `TMUX_PERMISSION_DENIED`, confirmed from the
  socket path's metadata, effective-user write access or one nonblocking, zero-byte connect
  after a connect failure. Only kernel EACCES/EPERM proves denial, never localized stderr.
  The adapter preserves every child locale variable. The single `Tmux::run` owner adds
  one global `-u` client flag, including bootstrap, evidence, transport and option
  migration calls, so a C-locale client preserves literal UTF-8 output. This changes
  neither server options nor shell selection; command-local option unsets remain
  separate from the client flag.
- `tmt_core::driver::pane_input_text` turns ASCII `!` into fullwidth `！` for all text typed
  into a pane on every host, and the ESC of a bracketed-paste marker (`ESC [ 200 ~`,
  `ESC [ 201 ~`) into the visible `␛`, so no message can close a paste early; hosts and
  drivers add nothing. `check` is bounded diagnostics,
  never a response channel. `response_input` polls against the deadline before each read and
  never mutates stdin flags.
- A leaf probe such as `ps` never forks and stays in its caller's process group, so a supervisor's group kill also ends it; `process::interactive` owns direct terminal children without taking the shared process group.

## Host port

- Extensions never reach a host: the guard rejects extension code, tests included, that names
  the host port, the tmux module or core's `binding`, `endpoint` or `host` model.
- `host::driver::{status, send, focus, swap_into}` hold the one binding policy over each `HostDriver`. A
  host without input is `Unsupported` before evidence is read. A send first offers the message
  to the agent the host recognizes in the pane (`prompt`); only `Unsupported` falls back to raw
  `input`, any other answer is final. tmux recognizes no agents. `DeliveryError` is the
  host-neutral failure: stage, whether text may have reached the pane, and the host's cause.
- `tmt_core::host::SwapDirection` is pure command data. Directional focus reuses
  focus target/binding admission; `HostDriver::swap_into`
  defaults to Unsupported with no new external-driver wire operation. The tmux
  adapter owns one caller-window geometry read and the detached swap. It never
  changes caller selection, wraps neighbours or kills panes; zoom refuses.
  Public JSON and selection rules belong to the [host contract](../../../../contracts/driver-protocol-v1.md#capture-input-and-focus).
- A handle has a primary host; a session probes, marks and clears each stored binding on that
  binding's own host. A `Host` states why it was chosen (`for_caller`, `for_server`,
  `for_target`, `for_verified_caller`) and takes endpoints, never loose socket or pane strings.
  The `_with` constructors take an injected runner and approve no driver (tmux only).
- `HostKind` is pure data (token, `is_pane_id`, `is_target`). Evidence from another host is
  `Unknown`; presence groups by host and socket (`ServerSelector`). A stored host is `tmux` or
  `External(name)`, readable whether or not its driver is installed; a NULL fence host is
  tmux. External syntax comes from approved drivers registered once at start
  (`host::external::register_approved`) in core's write-once registry. Names an approved
  driver reads as targets (Herdr's `wN:pM`) are refused only as new names.
- Target syntax is case-sensitive; the
  [contract](../../../../contracts/driver-protocol-v1.md#capabilities) owns its alphabet.
  Explicit target classification (`names::is_pane_target`, `Host::for_target`) reads
  `names::target_text`: trimmed and composed, case kept. A new name is refused when its text or
  its lowercased key reads as a target (`names::names_pane_target`), since an identity is found
  by its key; existing-name validation still reads the key.
- Herdr's stored token, pane IDs, markers and `host_servers` rows predate its move to a driver
  (#1082): they parse as `External(herdr)`, so earlier bindings read as unknown, never lost,
  until the driver is approved. Without an approved driver (a build that ships none, or one
  removed with `tmt driver rm herdr`), a Herdr pane command keeps its result and prints
  `tmt driver install herdr` on stderr once a day per pane (`hint_cadence`). An approval covers
  the operations the driver declared then: a shipped driver that declares a new one, such as
  `name-agent`, reads as changed, and the next command that works with hosts approves it again
  itself (below) unless the user removed it.
- Agent names flow one way, from the identity's name to the host's agent name (Herdr's, never
  its pane label), through `Host::name_agent` and the optional `name-agent` operation; a driver
  that does not declare it is `AgentNaming::NotLinked`. Callers: post-commit in
  `binding_command` after an explicit bind or a changed `tmt mv` (JSON `agentName` member,
  one human warning on stderr), and `name: null` with the identity's name as `expected`
  inside the external `clear` (`BindingEndpoint::clear(binding, identity)`, reached only through
  core's `clear_observed`), before the marker, with half the budget left. `AgentNameRefusal`
  separates a definite `Refused` (JSON status `refused`) and no agent yet (`NoAgent`,
  `NotReady`) from `Uncertain`, where the host may have set it; the last three are JSON
  `warnings` entries, never a status. After `run_bound` admits the child of `tmt run` or
  `tmt resume`, `run_command::agent_name` names it on one thread outside the wait tick: at most
  five tries, no stored state, a stop when the exact launch no longer holds the binding, and
  `Host::for_server` calls (never `SupervisedProbeRunner`, whose abort would kill the group
  that holds the agent); `tmt run` waits at most 3 s for it after the child ends. Read commands
  and provider hooks never set a name; `tmt ls` shows the snapshot's `agentName` and its
  advice. The
  [contract](../../../../contracts/driver-protocol-v1.md#name-agent) owns the driver's guards.
- Cosmetics: tmux badge and marker refresh (names sanitized before markup); `pane_badge` is
  bounded post-commit presentation, never routing evidence. A badge refresh prefixes the
  inherited border format on that pane only, unless a user-local override or existing badge
  reference already supplies it. `@tmt.border` stores the exact installed format;
  cleanup compares it on the server before unsetting only that unchanged pane override.
  Creation uses set-only-if-unset, and publishes ownership after successful format writing;
  failed ownership publication conservatively leaves the format unowned. No shared option or
  configuration file is changed. Only explicit binding/launch callers request the off-border
  enable-command hint; delivery, hooks and automatic refreshes remain silent. The copied
  inherited format stays fixed until unbind and rebind. External hosts refresh only the marker's name:
  after a bind or rename, when `tmt run` binds, admits or ends its runtime, and when delivery admits a
  replacement runtime. Provider hooks skip it.

## External host drivers

- **Registry** (`<global>/drivers.json`): approval refuses a declaration a built-in host or
  another approved driver would read as its own. `inspect` checks ownership, digest, one
  `capabilities` probe and conflicts and writes nothing; `commit` re-checks conflicts and
  writes. `state` is `ok`, `changed` or `missing`. A first-party approval follows the shipped
  companion: an upgraded driver is adopted without asking only if it declares nothing beyond
  the approved protocol, syntax, operations and `callerEnv`; otherwise it is unavailable until
  approved again (explicitly, or automatically as below). Every read-modify-write holds
  `drivers.lock` and renames a staged file.
- A record is written only with explicit consent (`tmt driver install`), never by product
  install or upgrade; without a terminal or with `--json` it refuses with
  `DRIVER_CONSENT_REQUIRED`. Removing a driver leaves bindings stored and unavailable.
- The one exception is the first-party driver the running release ships, which carries no
  trust beyond the `tmt` already running. `registry::approve_shipped` writes the record
  `tmt driver install herdr --yes` writes, once, in `main` before `register_approved`, for
  commands that work with hosts (`skill_reminder::works_with_hosts`: not machine channels,
  workers, driver management or installation plumbing). It acts when there is no approval and
  the environment shows a Herdr pane (`skill_reminder::herdr_pane_environment`, the one place
  core names those variables), or when the release replaced an approved driver with one that
  declares more than was approved. Both checks repeat under `drivers.lock`, so concurrent
  processes approve once. One stderr line says so and names `tmt driver rm herdr`, in human
  and `--json` mode alike; `--json` stdout stays the command's own document. Removing a
  first-party driver adds its name to `declined` in `drivers.json` (written only when not
  empty), which blocks both cases until an explicit `tmt driver install` clears it. A path
  approval, a third-party driver, a release without a verified driver and any failure approve
  nothing and leave the install hint.
- `DriverProcess` runs one operation through the bounded owner under its deadline and output
  bound with `TMT_DRIVER_CALL=1`; `executable_trust` (shared with extension hooks) checks
  ownership and fingerprint before every call and the digest once per process; a `tmt`
  started with `TMT_DRIVER_CALL` refuses everything but help and `--version`.
- Evidence is core-led: server identity is core's own `ps` start token for the pid the
  driver's `server` names (the driver's `startTime` is advisory), gone or replaced is Dead,
  same process plus the driver's snapshot is Live, else Unknown. The optional `probe` is not
  called. A removed or changed driver answers `Unavailable`, never proof of loss.
- A driver's `caller` pane counts only when that pane's shell is an ancestor of the caller
  (`process::ancestry`); for an ordinary command the nearest verified pane wins, otherwise
  the host is tmux. With tmux variables too (nested), an ordinary command orders both panes
  on one pinned ancestry, as hooks do below (`Host::nearest_nested_external`), and re-checks
  the entries up to an external pane before it wins. Unlike a hook it keeps its fallback:
  driver doubt, an ancestry that can't be pinned (a reused pid), both hosts naming one pane
  process, a changed entry, or the shared 1 s budget running out keep tmux, and tmux doubt
  (a stale or partial tmux environment) counts as no tmux pane. The one exception is a
  selection read that fails to clean up: a process it started may still be running, so tmux
  would be a guess. `Host::for_caller*` return that error; caller-scoped operations select
  through `caller_context::host` and report `CLEANUP_ERROR` (nothing ran; running again is
  safe). Selection is lazy: explicit senders and stored identity/binding operations do not
  discover the caller's host; explicit panes use `Host::for_target`, and binding sessions
  observe each stored binding on its own host. Focus and `focus --client` remain caller-scoped.
  On an external host the focused view is the caller's server (Herdr moves every attached
  client): `client` is `<host>:<pid>:<start>@<socket>` from core's own observation, and an
  explicit or unbound pane, including an external pane ID such as a focus's `from`, is
  focused only on the caller's verified server (#6117).
  Only the best-effort workspace refresh and `context` observation ignore selection failure.
  The tmux pane check waits 1 s (`OPERATION_TIMEOUT`); `name`, `whoami`, `unbind` and
  `ls --here` (`binding_command::labeled_caller_pane` through `Host::caller_pane_required`)
  wait 5 s once, no retry, when `TMUX` and `TMUX_PANE` both name a pane. A late tmux there
  is `RECONCILIATION_FAILED` ("tmux did not answer within 5 s while checking the caller
  pane"), not "no pane"; other doubt still means no pane. The same four commands select their
  host through `Host::for_required_caller` (#6926): the external check gets the same 5 s, which
  bounds core's ancestry read of the caller, while the driver's `caller` call keeps the
  protocol's own 1 s. Either running out is `HostError::CallerBudget`, also
  `RECONCILIATION_FAILED` ("Host driver <name> did not answer within <bound> s while checking
  the caller pane", naming the bound that ran out), never a fallback to tmux's "no pane". A
  driver that answered no pane, or a pane outside the caller's ancestry, is still absence. Both
  messages come from `tmux::caller_budget_message`. Every other command keeps `Host::for_caller`
  and its 1 s. The architecture suite pins both call-site lists (`required_caller.rs`).
  Hooks and the caller-session worker use `Host::for_verified_caller` instead, which uses a
  host only when the caller's locators name exactly that host or prove a nested caller's
  owner. No locator keeps tmux (outside any host), and tmux variables alone keep the tmux
  caller check. One named external host must answer conclusively with the caller's pane
  (`Callers::conclusive`: a driver error, a changed or unopenable approved executable or a
  non-text variable is not); anything less refuses and never tries another host. tmux
  variables beside exactly one external host's (nested, in either order) admit only the
  owner that one pinned ancestry proves (`host/nested.rs`). `process::ancestry::pinned_chain`
  reads the caller's chain once, each entry's parent and start from one native read or one
  UTC `ps` row, and refuses a parent that started after its child (a reused pid). A link
  whose parent is PID 1 ends it unread: PID 1 is a fixed anchor, never an entry (#7368). The
  pane's main provider and a recorded runtime's placement are walked on the verified native
  named chain, never a `ps -A` table, where the runner reads links and names natively. The
  driver's `caller` pane and the tmux pane (one `display-message` on the `TMUX` socket, which
  must report that pane, socket and server pid and a live pane) are located on that chain.
  The nearer located pane owns the caller; a conclusive answer whose pane is off the chain
  is absent (the tmux server daemonizes, so the Herdr pane that runs tmux is never on a tmux
  caller's chain). Doubt on either side (a driver that is not conclusive, only one of
  `TMUX` and `TMUX_PANE`, a stale socket, another server or pane, both hosts naming one pane
  process), no located pane, or a change from the caller up to the owner pane before the
  answer refuses and never falls back to the other host. The hook then requires the pane
  pid it reads to be the pinned owner's (`Host::pinned_caller_pane`). Two external hosts'
  variables still refuse. Limits: a pid reused with the same start within the start
  resolution is not caught (microseconds natively, whole seconds from `ps`; on Linux a
  native start is boot time plus clock ticks, so a clock step between two reads can shift
  one entry by a second, which refuses or misses a reuse within that second). Herdr started
  in a tmux that has since closed keeps a stale `TMUX`: an ordinary command gets Herdr, but
  a hook refuses, so clear `TMUX` and `TMUX_PANE` before you start the agent.
  Caller-session discovery after an ordinary command runs its worker for a nested caller
  when its tmux pane or that external host has a binding; the worker's nested proof alone
  chooses the owner ([identity bindings](identity-bindings.md)). An external caller's server
  must already have a `host_servers` row (`RecordedHostServers` reads it and never records
  one).
  `Host::for_target` picks the host whose grammar reads the text. Only a definite answer is
  "not found"; a failing or late driver is `RECONCILIATION_FAILED`.
- Prompt-first `send` maps `no_agent`/`unsupported` to raw input, `blocked` to
  `AwaitingApproval`, `not_ready`/`not_found`/`bad_request` to not sent and anything else to
  uncertain. Raw input is paste with `enter: false`, core's paste-to-Enter delay, then Enter,
  each call with its own deadline. Without `input`, a send is `Unsupported` and the request
  stays queued.
- `drivers/herdr/rust/tmt-driver-herdr` depends only on the protocol crate, `tmt-invoke`, `serde_json`
  and `semver`, never on core or adapters, and has no `tmt-cli` edge. The CLI
  product still admits `tmt-driver-herdr` as an optional archive companion; Herdr
  also has independent alpha archives. Its marker tokens match
  the former built-in host byte for byte (`src/fixtures/builtin-marker.json`); its `input`
  refuses CR/LF because a line break would submit before core's Enter. Its `focus` is the
  one call outside Herdr's CLI: one `pane list` (target and the focused pane, `previous`), then
  `pane.focus` on Herdr's socket API at the socket core named, under one deadline
  (`src/socket.rs`); a server whose API lacks it is `unsupported`.

## Driver protocol crates

- `tmt-host-grammar` (leaf, no dependencies) defines host name, pane-ID prefix and target
  template once. `tmt-driver-protocol` adds wire types and limits in one `Op` set (a driver
  answers `unsupported` to the other kind's operations), strict `decode`,
  `serve`/`serve_runtime` and conformance checks, over `serde` and `serde_json` only.
- A host's launch template (`LaunchTemplate` in `tmt-host-grammar`, the optional `launch`
  capability) is data core publishes and never runs: Ops expands and runs it. The tmux
  template is the constant in `tmt-adapters::tmux::launch`; `host::launch::launch_templates`
  composes it with the built-in host's (`host::pty::launch_template`, which starts a background
  member through `tmt run --host pty` and opens no pane) and each approved driver's (an `ok`
  driver only) for `tmt host templates`. Its advisory `callerHost` is
  `CallerEnvironment::advisory_host` (`host::launch`), mapped from `named_host` into
  `AdvisoryHost` (a name, `null` for no locator, or no key when ambiguous).
  The mark a template leaves is `openedByTmt` evidence; `tmt stop --close` is its reader. It
  runs the verified stop first (`verified_stop`, shared with `resume --move`), then asks the
  host to close that one pane (`HostDriver::{close_preflight, opened_by_tmt, close_pane}`,
  policy in `host::driver::close_opened_pane`). The op is optional and capability-gated: tmux
  closes through `Tmux::close_opened_pane` (one `kill-pane`, never a session's only pane),
  an external driver through its `close` op, and the built-in pty host by sending `Close` to a
  supervisor that keeps its terminal (it hangs up whatever still runs there, as `kill-pane`
  does) and then waiting up to `CLOSE_WAIT` for that supervisor incarnation to end
  (`PtyDriver::close_pane`). An older supervisor is sent nothing: it ends with its program,
  and one whose program still runs is refused with the evidence. A host without any of these leaves the
  pane open. An unmarked or unknown pane is never closed, a pane the host proves gone is
  reported as already gone (`PaneClose::AlreadyGone`), and no close is retried.
- A runtime driver's hook path is declarative (`RuntimeDeclaration` plus `decode_hook`, no
  process); only `locations`, `resume` and `usage` run the driver. The client validates the
  `locations` answer and calls `within(home)` before admitting write targets; approval alone
  writes no provider files. The external runtime protocol is defined, but core
  launch, provider hooks and setup do not consume it.

## Built-in host

The built-in host (#4605, design on #1339/#1340) gives a member a terminal when no
tmux or Herdr hosts it. `run`/`resume` default to this host outside a verified host;
`--host tmux|herdr|pty` selects explicitly and never silently falls back. `HostKind`
keeps the existing `External` shape for the reserved `pty` grammar. `Host::for_server`
reaches its in-process `host::pty` driver; no executable approval is involved.
`tmt attach` and plain `focus` reach a built-in member; terminal views discover its
stream through the public `terminal.stream` API rather than deriving socket paths.

- **One process per member, no daemon.** `tmt __pty-serve DIRECTORY ID COLS ROWS PROGRAM...`
  (hidden; `tmt-adapters::pty::serve_process`) leaves its session, takes the member's lock,
  binds the socket, starts the program on a new pseudo-terminal (a new session whose
  controlling terminal it is), prints `ready <program pid>` and points its standard streams
  at `/dev/null`, so a launcher can read its pipes to the end. A supervisor
  that dies, even by SIGKILL, closes the terminal and the kernel hangs the program up. The
  next `Supervisor::start`, after taking its own lock, scans at most 64 directory entries and
  only tries another ID's lock when its socket exists, then reclaims the socket and lock while
  holding that ID's nonblocking exclusive flock. Lock-only starters, live or unknown locks and
  scan/removal errors are left alone without failing startup.
- **Kept terminal (#5988).** The terminal belongs to the member, not to one run of its
  program. When the program ends, the supervisor tells clients (`Exited`, connections
  stay), records the end and keeps its socket, lock, `vt100` screen and loop; keys typed
  while nothing runs are dropped. `Inspect`'s `State` adds a trailing seven-byte group after
  `paused`, `ended` (tag and `i32`), `shell` and `relaunching`, which older supervisors omit. `pane_pid`
  stays the process the binding's marker belongs to, so with no member program running
  (`ended`, or a shell) `host::pty` reports the pane with an unknown incarnation, without
  the supervisor/pane pair check, and the binding stays Active; `caller` finds no member
  process there. `Relaunch { kind, program }` (`0x2c`) reopens the slave by its device path
  (a kept descriptor would hide the end of output, and macOS revokes a controlling
  terminal's descriptors when its session leader exits), restores the starting termios and
  starts `program` with `spawn_on_terminal` and the original child environment; it is
  refused while a program runs. A `resume`/`new` child becomes the member process and its
  marker is dropped for the launcher to publish again; a `shell` changes neither.
  `Close` (`0x2d`) ends the supervisor: SIGHUP then SIGCONT to a running program's groups,
  SIGKILL after 2 s, `Exited`, then socket and lock removal. `Capabilities` bits 1 and 2
  grant relaunch and close; Core sends neither without its bit, and a supervisor without
  them still ends with its program. Core's `terminal.relaunch` builds the program: the
  re-entry argv of `tmt resume [--new] -- <id>` (`pty::relaunch_arguments`, kept equal to
  `run_command::pty` by a test), awaited on the Relaunch connection like `start_member`, or
  `$SHELL -l`. The relaunched launcher's own `tmt resume` preflight passes because it
  checks the recorded agent process, which is gone; the old binding then reads
  `EndpointLost` (a new pane PID in the same pane) and is replaced as for a resume in a new
  pane. Until the launcher publishes, `State` says `relaunching`, and every reader except the
  launcher itself (the pane process) gets no snapshot (`PtyDriver::snapshot_from`), so its
  probe is `Unknown` and no reconcile drops the binding the launcher would restore. `relaunching`
  always ends: the launcher's exit restores the member, and a launcher that has not published
  within 90 s (past Core's 60 s admission wait) is hung up, then killed after 2 s. Delivery
  to a kept terminal with no agent (`ended`, or a shell) is refused with `MEMBER_ENDED`, and
  restore skips such a member as `ended`. A relaunched launcher that ends before publishing its marker (a refused resume)
  restores the previous member PID and marker, so the binding is unchanged. `tmt run`/`tmt
resume` of an identity whose kept terminal runs no agent relaunch there with their own
  re-entry argv (`run_command::pty::relaunch_kept`) instead of starting a second
  supervisor, which the kept binding would refuse. When probe evidence shows the supervisor
  gone (`EndpointLost`, as after a reboot), `terminal.relaunch` instead calls `start_member`
  with the folder that `workspace::builtin_member_folder` reads from the built-in capture.
  With no folder recorded it refuses and starts nothing. A member whose program ends during
  startup is closed by `start_member`. `close_pane` (`stop --close`) and
  `tmt rm`/`identity.remove` send `Close` before the existing wait for the supervisor's
  end, which an exited, not yet reaped supervisor satisfies. `stop --close` first lets the
  host's report settle (`HostDriver::settle_after_stop`, within `STOP_ALLOWANCE`): the
  stop proves the agent gone, but the supervisor reaps its program once per loop and a
  launcher above the agent is still exiting, and evidence read during that exit is
  inconclusive. The close waits for the supervisor to report the program ended; a program
  still running at the deadline goes to the close's own checks. Restore
  captures only members whose agent runs; a built-in `workspace show` reads its members
  within the driver's own 3 s `BUDGET`, not the hook capture's.
- **Ownership.** `tmt-pty-protocol` is a dependency-free leaf for the frames
  (`kind: u8`, `length: u32`, payload of at most 64 KiB; strict decode; the version is in
  `Hello`/`Welcome`). `tmt-adapters::pty` owns the effects (`Supervisor`, `Connection`);
  `tmt-sys` owns only the system calls (`spawn_on_terminal`, `set_window_size`,
  `peer_uid`, `process_cwd`). Core-internal controls use kinds `0x20–0x2f` and `0xa0–0xaf` on the same socket at version 1; these are separate from the attach stream.
- **Current directory.** A snapshot reports the member process's live directory as the pane
  `cwd` (`tmt_sys::process_cwd`, read by the observer; no frame or supervisor change). It is
  read before the snapshot's one start observation, so a member that observation finds was
  alive and owned the pid at the read; a pid reused in between shows as another incarnation
  and fails the binding fence every trusting reader checks. No extra process observation is
  made, and it is `None` on any doubt or for a path that is not UTF-8. Like tmux's `pane_current_path`, it is for
  display and skill roots only, never authority or a binding fence.
- **Access.** The directory must be owner-only (`private_file::ensure_private_directory`,
  shared with the Claude channel), the socket is 0600, a peer whose user differs from the
  supervisor's is refused, at most 16 clients attach, and a client that does not say hello
  within 5 s is dropped. The socket path stays under 100 bytes.
- **Clients.** Several may attach. Output is read whether or not anyone is attached and is
  not retained as scrollback. The supervisor owns one `vt100` screen with scrollback 0, resized with the terminal; capture returns that screen without a redraw nudge. A client with 256 KiB queued pauses reading the program, so
  a slow terminal slows the program instead of losing output; one that reads nothing for 3 s
  while output waits is evicted (`TooSlow`). `TakeSole` evicts the others (`TakenOver`).
- **Window size.** Each axis is 1–1000 (at most one million screen cells). Larger launch sizes refuse with `PTY_SIZE_INVALID`; larger wire sizes are malformed. Clients clamp before sending a resize. Only a client that sent `Resize` has a size. The terminal takes the size
  of the client that last resized, typed after another did, or took sole use, so a delivery
  that never resizes cannot change it. `Resized` tells every client.
- **Input** from all clients is written to the terminal in arrival order; clients are not
  read while 64 KiB are waiting. Real `Input` alone updates the user-key timestamp.
  One bounded Core paste is queued as one frame, without keystroke-sized fragmentation.
  Core controls paste only within bracketed-paste markers when the program enabled that mode,
  then submit Enter separately; Core owns the `!` rewrite, delay and SQLite delivery stages.
  Control clients drain output and disconnect promptly, including between paste and Enter;
  they never resize. Failed post-paste transport is uncertain and never replayed.
- **Job control.** Ctrl-Z is never intercepted. On its existing tick (at most 200 ms) the
  loop drains the launcher's `waitpid(WNOHANG | WUNTRACED | WCONTINUED)` statuses: a stop
  sets launcher-stopped, a continue clears it, and an end is the exit as before. The
  launcher leads an orphaned process group (its parent is in another session), so the
  kernel discards SIGTSTP, Ctrl-Z included, for a provider that shares it; only SIGSTOP
  stops that group. A provider in its own process group that holds the terminal does stop
  on Ctrl-Z; while the launcher is not stopped, the loop reads the foreground group
  (`tcgetpgrp`) and, when it differs, its leader's native state (T is stopped; a failed read
  is not). `Inspect`'s `State` carries `paused` as one trailing byte that older supervisors
  omit (read as false). `Capabilities` answers `Capabilities { resume }` (kind `0xa5`, one
  flag byte, unknown bits ignored); older supervisors answer `Applied(true)`, which grants
  conditional publication only. `Resume` (`0x2b`) sends SIGCONT to the launcher's group and
  a different foreground group and is idempotent. Core sends it only after the resume flag
  (`terminal.resume`), and refuses delivery to a paused member with `MEMBER_PAUSED`.
- **Terminal stream.** [terminal-stream-v1](../../../../contracts/terminal-stream-v1.md) publishes
  these frames as the owner-only local stream a view such as the Ops member frame reads and types
  into. `Snapshot` is its one addition for a view that joins mid-session: the supervisor
  (`Supervisor::snapshot`, in the same single thread that orders output) answers with
  `SnapshotStart`, chunked `SnapshotData` (`vt100` `state_formatted` plus `ESC[?1049h` on the
  alternate screen) and `SnapshotEnd(size)`, queued behind the client's other frames. A client
  that asks with 256 KiB unread is evicted `TooSlow`. `tmt attach` requests one after its initial resize.
  The vt100 0.16.2 `Screen` exposes no scroll margins (DECSTBM), origin mode (DECOM) or saved
  cursor (DECSC), so a snapshot cannot carry them; the contract states this limit.
- **Interactive attach.** `tmt attach <name-or-UUID> [-d]` resolves the existing
  binding and admits one connection through `Host`, checking the supervisor/pane
  incarnations and marker before terminal input. SQLite closes before the relay.
  The CLI owns crossterm raw mode, alternate-screen entry and restoration;
  `pty::attach` polls that input, the admitted socket and invocation-owned signal
  notifications without a surviving input thread. Live program output passes
  unchanged except for the member's screen switches (DEC private modes 47, 1047 and 1049),
  which `pty::attach`'s `Switches` matcher keeps out of the outer terminal across reads; the
  relay then repaints from a new snapshot, so leaving the member's alternate screen shows its
  normal screen, never the user's shell. A snapshot taken at another client's size is asked for
  once more, and a repaint follows when the size in force returns to the attach's own; there is
  no timer and no further retry. Attach streams the initial snapshot in bounded chunks before following
  live output, superseding earlier queued bytes without scrollback or a redraw nudge.
  It keeps only a byte count; a snapshot over 1 MiB clears the partial paint, discards
  its remaining chunks and continues live without failing attachment. Ctrl-\ detaches without stopping the
  member; Ctrl-C goes to the program. EOF detaches; TERM/HUP/external INT restore
  the terminal without signalling the member. SIGKILL cannot restore a terminal.
  `-d` uses the existing `TakeSole` frame. Eviction, exit and transport failure
  restore before explaining the outcome; connection loss never proves agent exit.
  Local dimensions are clamped before entry/resize frames; `Resized` reports the
  shared size and never emits a physical-window resize escape. Plain `focus`
  delegates here only for a built-in target; JSON focus never acquires raw mode.
- **Managed startup.** `pty::start_member` uses the existing detached-process owner
  to await the supervisor readiness line, retaining kill/reap ownership until that line.
  Child-only locators replace inherited host variables. The ordinary managed launcher
  runs inside the PTY: it waits until the outer launcher is listening, then applies
  its existing bind/session/channel admission and reports the committed marker after a
  one-second owned-child initial-exit observation. An exit in that boundary is reaped
  once and returned with its status and an at-most-8-KiB original terminal output tail
  (including provider stderr), with diagnostic control bytes removed. Terminal streams
  stay attached to the PTY. This live receipt does not promise a later provider session
  or continued liveness; first-run sign-in need not emit hooks. Startup receipt controls
  are ephemeral and grant no session authority. An uncertain launch
  names the pane for inspection and never resends or stops a possibly running member.
  A confirmed new `run` enters the existing attach owner when stdin/stdout support
  an interactive view. The receipt pins its identity and binding before terminal
  input; name changes cannot redirect it. Pipes and dumb terminals return after
  confirmation; resume keeps its existing behavior. Attachment refusal or loss
  never relaunches or stops the member. Ctrl-\ leaves it running as with `attach`.
- **Evidence and markers.** Core observes the supervisor and pane process incarnations
  and verifies their direct parent/child relationship. Publication requires the matching
  pane PID; removal compares the binding key. Errors stay Unknown; only native process
  loss/replacement proves a supervisor dead. The public identity and durable exchange
  still belong to Core storage, not the supervisor.
- **Extra terminals** (#5991, `pty::terminal`, API `api::terminal`) are supervisors started
  with `__pty-serve --terminal-owner <uuid>` plus the owner process's PID and start (the member
  supervisor on pty; the bound pane's process, read fresh at open, on tmux or Herdr, #6301), at
  `term_<32 hex>` in the pty directory, for a member on any host. The supervisor is the only record of its owner:
  `Control::Terminal` (`0x2e`, capability bit 3) answers owner, created time and `busy`
  (`tcgetpgrp` of the master is not the shell). `Control::TerminalDetail` (`0x2f`, bit 4,
  #6112) adds the shell's file name and, while busy, the foreground group leader's
  `tmt_sys::process_name`, both through `display_name`; the released `Terminal` reply keeps
  its bytes because a released decoder refuses trailing ones. `TerminalRun` (`0x30`, bit 5)
  compares the terminal's recorded identity and owner PID/start with Core's fresh binding,
  confirms the kernel executable path still matches the selected shell binary (never a
  display name), refuses unknown/busy/replaced images or pending input, and queues one
  bounded command
  plus Enter on the same loop. No older-supervisor raw-input fallback or uncertain replay
  exists; the public [terminal operation](../../../../contracts/extension-api.md#terminals-under-a-member)
  owns its bounds and refusals. `pty::terminal` asks
  `Capabilities` first and falls back to it. In terminal mode it refuses Publish,
  PublishIf and Relaunch, ends when its shell ends, and closes itself when its member
  supervisor's PID and start no longer match. The loop only signals the PID each second
  (`kill(pid, 0)`); the start identity, which needs `ps`, is compared on a helper thread at
  the first check and every 30 s, and a failed observation keeps the terminal. Only
  `pty::terminal` scans the directory, and only for `term_` sockets, asking all of them in
  parallel within one 500 ms bound; the member host never scans, so a terminal is never a
  pane, binding or Talk target. Opening counts and starts under a per-identity flock. Its
  environment strips `Host::pty_environment` names and every driver's
  `Runtime.session_env`. `verified_stop` closes a member's terminals with `close_all`
  (parallel, one 5 s bound) before its kept terminal on `stop --close`, `identity.remove`
  and `tmt rm`, and reports leftovers as `terminalsLeft`.
- **Tests** run real pseudo-terminals with `sh` programs, in process
  (`tmt-adapters/src/pty/tests.rs`) and as a process (`tmt-cli/tests/pty_supervisor.rs`:
  terminal ownership, SIGKILL hang-up and restart, second supervisor, refused starts).
  `tmt-cli/tests/pty_host.rs` drives the public CLI with a `PATH` that has no tmux
  (`pty_host/relaunch.rs`: kept terminal, relaunch kinds, refusals, `tmt rm`;
  `pty_host/member_terminals.rs`: extra terminals, limit, busy close, stop --close, remove, owner loss); its
  `pty_host/e2e.rs` story runs two replying members through talk, attach and detach, then
  loses one supervisor and explicitly resumes its recorded session in a new pane: identity,
  retained exchanges and exactly-once processing survive; queued work is never silently
  replayed, the other member stays available, and old/new supervisor files are absent before
  fixture deletion. A shared fixture barrier waits for exact Running provider/owner evidence
  before releasing SessionStart, then reads its committed session. The separate quarantined
  resume control remains opt-in; a passing local story does not resolve hosted intermittency.

## Agent drivers

Claude owns `drivers/claude/plugins/` prompt-picker plugins (root `.claude-plugin`
marketplace; user-installed) and a read-only missing-plugin hint. Launch adds no
plugin arguments or persistent provider settings.

`drivers/claude/plugins/tmt-allowance` is the first-party mod that hands Claude's rate-limit
windows to `tmt __allowance claude` (#5187). The marketplace stays picker-only. Intake keeps
nothing without usage consent and never opens the SQL store: it writes one private JSON file
under the data root, and `claude/allowance.rs` returns the newer of that entry and the
`cachedUsageUtilization` cache ([extension API](../../../../contracts/extension-api.md)).
`allowance::accounts` lists every account of that store and of the ambient root for the
storage-free `consumption.limits`, through the lifecycle slot `account_limits` (#5418).
Consented setup installs it (see [setup and uninstall](identity-bindings.md#hooks-setup-and-uninstall));
its own test runs under `claude plugin test`.
The lifecycle slot `skill_roots` names the directories a harness reads invokable skills from
and its composer sigil; `runtime/skills.rs` walks them for the read-only
`skills.list` (#5531). The [agent skills](../../../../contracts/extension-api.md#agent-skills)
contract owns the directories, bounds and stamp.
The lifecycle slot `launch_choices` gives each driver's best-effort model and effort list for
the storage-free `drivers.models` (#5539). Codex reads its own `models_cache.json`, else a
maintained fallback, as Claude always does; the [launch choices](../../../../contracts/extension-api.md#launch-choices)
contract owns the shape and sources.

- One `DriverDescriptor` (name, executables, hook format and display hue) plus one
  adapter module per driver; `drivers::Registry` joins them in descriptor order for
  setup, detection, skill targets, launch, runtime registration and caller recognition.
  The optional `DriverDefinition.identify_caller` callback is independent of the
  launch/lifecycle `Runtime` bundle; the registry remains its only dispatch owner.
  Caller observers share one ancestry snapshot and deadline. Its names and argv are read
  natively (#7366); another user's process is verified but named by nothing, so a provider
  running as another uid above the hook (for example via `sudo`) is not recognized.
  Exactly one recognized driver can supply evidence for host verification. Multiple
  claimants, including a dedicated caller alongside a shared one, fence implicit identity
  in either registration order. All-unsupported leaves generic host verification available.
  Session discovery and explicit binding accept one valid driver marker only when
  every other driver reports absence. A malformed marker names the refusing driver
  even alongside valid coordinates; multiple valid sessions also refuse admission.
  Failed caller process observations retain `AncestryError`/`CommandError` through
  the registry and CLI. Their public context names only the failed observation;
  argv, process output, environment and private paths stay out of the message.
  The caller remains unverified, with no inherited-pane fallback. These failures
  do not establish a shared server or a storage sandbox refusal.
  A test requires one adapter module per descriptor. `locate`
  resolves everything against one captured `ProviderEnvironment`; Claude resolves a nonempty
  `CLAUDE_CONFIG_DIR` against the captured working directory, otherwise `~/.claude`, and
  empty counts as unset.
- Detection (`Present`, `ConfigOnly`, `Absent`, `Broken`) reads only the filesystem.
  `Registry::probe_versions` runs one bounded `--version` for diagnostics only; no setup,
  install or status command calls it, because running an agent can write under `HOME`.
- Muse uses executable `muse`, configuration root `~/.config/muse` and the shared
  `~/.agents/skills` root. Its descriptor and adapter enable detection, consented setup of
  skills and explicit `tmt install muse`; they declare neither lifecycle hooks nor a runtime.
  Managed skill ownership and replacement remain with the
  [installer owner](install-architecture.md#managed-skills).
- **Support level.** Each `DriverDescriptor` carries one `Support` constant, the single
  owner of tier classification; the matrices below are the only per-driver capability index.
  `drivers::tests` pins `Full` to hooks plus a runtime, so
  the level cannot drift from the declarations. `tmt ls` publishes it as
  [`driverSupport`](../../../../contracts/identity-status-v1.md#list-driver-support).

  | Level   | Drivers                                | Provides                                                                                                                                                     |
  | ------- | -------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------ |
  | `full`  | Claude, Codex, Antigravity (`agy`), Pi | detection, launch, skills, lifecycle hooks (activity, model, consumption), resume, optional message channel (Pi: opt-in channel on 1.6.1, no question forms) |
  | `basic` | Gemini, OpenCode, Muse, Cursor Agent   | detection, skills and `tmt install`; optional caller evidence; no driver launch, activity, model, usage or resume, so those stay blank, never idle           |

  | Driver                                                                       | Min version assumed                                                                                                                                                                                          | `identify_caller` (`Independent` / `Ambiguous`)                                                                                                                                                              | Startup readiness (`startup_ready`)                                                                                                                           | Finals & prompt capture                                                                                                                                                                                        | Usage                                                                                                                                                                                                | Forms                                                                                                                                        | `resume --model`                                                                                                                | Shared-host behaviour                                                                                                                                                                                                                                     |
  | ---------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
  | [`claude`](../../../../rust/crates/tmt-adapters/src/drivers/claude.rs)       | Channel >=2.1.285 (2.x) ([`channel.rs`](../../../../rust/crates/tmt-adapters/src/drivers/claude/channel.rs)); forms 2.1.325 ([`forms.rs`](../../../../rust/crates/tmt-adapters/src/drivers/claude/forms.rs)) | `None`; uses `caller_session` + pane check ([`claude.rs`](../../../../rust/crates/tmt-adapters/src/drivers/claude.rs))                                                                                       | Yes on startup/resume `SessionStart` + `startup_input` ([`claude.rs`](../../../../rust/crates/tmt-adapters/src/drivers/claude.rs))                            | `UserPromptSubmit` (folds queued); `Stop`/transcript ([`claude.rs`](../../../../rust/crates/tmt-adapters/src/drivers/claude.rs), [`descriptor.rs`](../../../../rust/crates/tmt-core/src/driver/descriptor.rs)) | JSONL tokens + allowance mod ([`claude.rs`](../../../../rust/crates/tmt-adapters/src/drivers/claude.rs), [`allowance.rs`](../../../../rust/crates/tmt-adapters/src/drivers/claude/allowance.rs))     | `PreToolUse`/`PermissionRequest`; keys on 2.1.325 ([`forms.rs`](../../../../rust/crates/tmt-adapters/src/drivers/claude/forms.rs))           | `--resume <id> --model` (+ `--effort`) ([`claude.rs`](../../../../rust/crates/tmt-adapters/src/drivers/claude.rs))              | `CLAUDE_JOB_DIR` hint; MCP channel gates paste ([claude-channel-v1](../../../../contracts/claude-channel-v1.md))                                                                                                                                          |
  | [`codex`](../../../../rust/crates/tmt-adapters/src/drivers/codex.rs)         | Channel 0.159.2, 0.159.3, 0.160.0 ([`channel.rs`](../../../../rust/crates/tmt-adapters/src/drivers/codex/channel.rs), [codex-channel-v1](../../../../contracts/codex-channel-v1.md))                         | `Independent` vs `Ambiguous` on `app-server` ([`caller.rs`](../../../../rust/crates/tmt-adapters/src/drivers/codex/caller.rs))                                                                               | Unknown; inherits `false`, no `startup_input` ([`lifecycle.rs`](../../../../rust/crates/tmt-adapters/src/runtime/lifecycle.rs))                               | `UserPromptSubmit`; `Stop`/rollout; `Interrupt` clears ([`codex.rs`](../../../../rust/crates/tmt-adapters/src/drivers/codex.rs))                                                                               | Rollout `token_count` + family rollup ([`codex.rs`](../../../../rust/crates/tmt-adapters/src/drivers/codex.rs), [`consumption.rs`](../../../../rust/crates/tmt-adapters/src/runtime/consumption.rs)) | None ([`codex.rs`](../../../../rust/crates/tmt-adapters/src/drivers/codex.rs))                                                               | `resume -m <model>` before id ([`codex.rs`](../../../../rust/crates/tmt-adapters/src/drivers/codex.rs))                         | `Ambiguous` mode; requires channel record ([codex-channel-v1](../../../../contracts/codex-channel-v1.md), [`channel_hooks.rs`](../../../../rust/crates/tmt-adapters/src/drivers/codex/channel_hooks.rs))                                                  |
  | [`agy`](../../../../rust/crates/tmt-adapters/src/drivers/agy.rs)             | None enforced; CLI flags baseline 1.5.9 ([`agy.rs`](../../../../rust/crates/tmt-adapters/src/drivers/agy.rs))                                                                                                | `None`; uses `caller_session` + pane check ([`agy.rs`](../../../../rust/crates/tmt-adapters/src/drivers/agy.rs))                                                                                             | Unknown; `SessionStart` fires pre-turn, not boot ([`agy.rs`](../../../../rust/crates/tmt-adapters/src/drivers/agy.rs))                                        | `PreInvocation(1)` input; `Stop`/transcript; skips canceled ([`agy.rs`](../../../../rust/crates/tmt-adapters/src/drivers/agy.rs))                                                                              | `PLANNER_RESPONSE` `MODEL` input+cache tokens ([`agy.rs`](../../../../rust/crates/tmt-adapters/src/drivers/agy.rs))                                                                                  | `PreToolUse` `ask_question`; terminal-only answers ([`provider_form.rs`](../../../../rust/crates/tmt-adapters/src/runtime/provider_form.rs)) | `--conversation <id> --model` before `--`; rejects effort ([`agy.rs`](../../../../rust/crates/tmt-adapters/src/drivers/agy.rs)) | None; excludes subagents and battle mode ([`agy.rs`](../../../../rust/crates/tmt-adapters/src/drivers/agy.rs))                                                                                                                                            |
  | [`pi`](../../../../rust/crates/tmt-adapters/src/drivers/pi.rs)               | `>=1.3.0` (`MIN_VERSION`) launch; `>=1.5.2` (`STARTUP_IDLE_VERSION`) readiness ([`pi.rs`](../../../../rust/crates/tmt-adapters/src/drivers/pi.rs))                                                           | `Independent` vs `Ambiguous` on `pi-rpc`/`--mode rpc` ([`caller.rs`](../../../../rust/crates/tmt-adapters/src/drivers/pi/caller.rs))                                                                         | Yes on `>=1.5.2` (`STARTUP_IDLE_VERSION`) `tui && isIdle` + `startup_input`; else Unknown ([`pi.rs`](../../../../rust/crates/tmt-adapters/src/drivers/pi.rs)) | `before_agent_start`; `agent_settled`/JSONL; aborted clears ([`pi.rs`](../../../../rust/crates/tmt-adapters/src/drivers/pi.rs))                                                                                | Session JSONL under `perLaunch` consent ([`pi.rs`](../../../../rust/crates/tmt-adapters/src/drivers/pi.rs), [setup](identity-bindings.md#hooks-setup-and-uninstall))                                 | None ([`pi.rs`](../../../../rust/crates/tmt-adapters/src/drivers/pi.rs))                                                                     | `--session <id> --model` (+ `--thinking`) ([`pi.rs`](../../../../rust/crates/tmt-adapters/src/drivers/pi.rs))                   | `Ambiguous` refuses (`pi-shared-rpc`); [interactive Pi channel](../../../../contracts/pi-channel-v1.md) ([`pi.rs`](../../../../rust/crates/tmt-adapters/src/drivers/pi.rs), [`caller.rs`](../../../../rust/crates/tmt-adapters/src/drivers/pi/caller.rs)) |
  | [`cursor-agent`](../../../../rust/crates/tmt-adapters/src/drivers/cursor.rs) | Versions tested: none (synthetic only); [documented alias](https://cursor.com/changelog/cli-jan-08-2026)                                                                                                     | Dedicated interactive `cursor-agent` ancestry: `Independent`, session `None`; ACP/worker/unknown/conflicting: `Ambiguous` ([`caller.rs`](../../../../rust/crates/tmt-adapters/src/drivers/cursor/caller.rs)) | Unknown; no runtime or hooks                                                                                                                                  | None; candidate hook events remain unwired                                                                                                                                                                     | None                                                                                                                                                                                                 | None                                                                                                                                         | Unsupported                                                                                                                     | No shared-server correlation; ambiguous evidence refuses inherited panes                                                                                                                                                                                  |

  Covers the four `full` drivers and Cursor's basic caller slice; other basic drivers
  have detection/skills only. Cursor detection checks only `cursor-agent` on PATH, without
  execution or a provider configuration probe. The generic `agent` executable is not
  accepted as Cursor provenance. Skills reuse the [documented universal root](https://cursor.com/docs/skills).
  Its [CLI parameters](https://cursor.com/docs/cli/reference/parameters) document default
  interactive operation, explicit `agent`/`resume`, and noninteractive print, ACP and worker
  modes. The observer accepts a conservative subset of interactive options: unrecognized
  options, unclear positional input, nested Cursor ancestors or conflicting argv stay
  ambiguous. Process argv loses quoting, so this may refuse an otherwise interactive launch;
  it never supplies a conversation ID or replaces the host's independent pane verification.

  Cursor's [published hook schema](https://cursor.com/docs/hooks#common-schema) exposes
  `conversation_id`, per-message `generation_id`, and candidate `sessionStart`,
  `beforeSubmitPrompt`, `stop` and `sessionEnd` observations. These are schema-derived
  shapes, not captured payloads. `sessionStart` is fire-and-forget and its returned
  environment is promised to subsequent hooks, not every tool shell. CLI parity, event
  ordering and input readiness are unverified: no lifecycle decoder is registered and
  startup/activity remain Unknown, never Idle. All Cursor process fixtures are
  documentation-derived synthetic evidence; no installed Cursor version has been tested.

  Pi requires no `tmt setup` hooks: `tmt run` checks `pi >= 1.3.0`, materializes its embedded
  extension into an owner-only (`0700`/`0600`) path under the state directory, and passes
  `--extension <path>` for that launch. TMT writes nothing under `~/.pi`; a hand-started `pi`
  in a bound tmux pane gets plain paste delivery only, and Digest never holds a pane or driver
  that cannot report `Idle` (such as a hookless pane or `pi` without `startup_ready`). Usage
  consent for `HookFormat::PerLaunch` drivers is persisted under `perLaunch` in `setup-record.json`
  via `tmt setup` / `tmt setup pi` (failing closed when absent or invalid), while Chat prompt and
  reply capture remain active regardless of usage consent.

  Herdr is not an agent driver: it is an external **host** driver (pane discovery and
  delivery, [driver protocol](../../../../contracts/driver-protocol-v1.md)) with no level,
  and no agent-session support beyond that is shipped.

- Unsupported is distinct from accepted, queued, failed, denied, approval-blocked and
  uncertain; only unsupported falls through automatically. The `session` interface kind is
  reserved, not shipped.

- Pure declarations live in `tmt-core/src/driver/descriptor.rs` and
  `tmt_core::driver::ALL`; adapter implementations live in `drivers/<name>.rs`.
  Only these owners spell a driver's name; the architecture guard rejects exact
  driver-name production literals elsewhere.

## Agent launch environment

User-edited launch defaults and the read-only inspection surface are owned by
[Provider launch configuration](../../../../contracts/extension-api.md#provider-launch-configuration).

The runtime lifecycle owns final foreground argv policy, after optional hooks and
channel composition, so plain fallbacks retain it. Managed Codex interactive launches
use `--no-daemon`. Their `--add-dir` grant names only `ConfigPaths.global_dir`, including
exact resume and Ops launches through Core. A narrow read-only sandbox-mode check omits
that synthetic grant only for explicit read-only or full-access policy. Inherited
workspace-write retains it. An unset mode is left to Codex, which ignores an unusable
root with a warning, so it, unknown policy, config-read failure and ambiguous overrides
retain the existing grant; no provider defaults are rewritten.
Selected profile reads follow the child's replayed provider home and are local evidence,
not a copy of the provider's config resolver.
User-supplied roots and options remain unchanged. Explicit remote connections and provider
utility commands retain their mode; an enrolled channel retains its private attributed
endpoint. No launch edits provider configuration. Drivers also own typed refusal
explanations (reason, why, consequence and fix); shared command output renders them
without provider-name branches. Codex diagnoses confirmed storage write denial only
when `CODEX_SANDBOX` is set, independently of caller attribution.

Shared run/resume launch sets `TMT_AGENT=1` in the child environment, inherited by
its tool shells. The shared browser opener treats a nonempty `TMT_AGENT` like CI:
print the link without automatic opening. Explicit `--open` still overrides that
check; `--no-open` and `--json` keep their precedence.

## Provider channels

- Global `experimental.channel` defaults false. Shared run/resume composition refuses
  explicit `--channel` before launch effects and selects paste for flagless resume
  without rewriting its remembered choice; enabled launches retain driver defaults
  and Required remembered-channel policy. Positively ended enrollments do not block
  paste into an admitted new launch; live or unverifiable pane evidence still does.
- `tmt run --channel` (`run_command/channel.rs`) is the only entry that enrolls.
  `ChannelError::Unsupported` becomes `CHANNEL_UNSUPPORTED`. A default-mode failure before
  foreground startup may fall back to the original command with one reason line, only when
  binding authority and pane enrollment evidence allow; the launcher never recovers
  unconfirmed failed-start evidence to obtain the fallback.
- The port (`tmt_adapters::runtime::channel`) stays free of provider and transport
  dependencies; CLI channel policy has no provider-name branch. The driver persists pane attribution before the child starts and owns
  everything proving a cleanup is for exactly that launch; the CLI neither parses provider
  arguments nor inspects the lease. The launcher calls `foreground_started` once with the exact
  child incarnation, before admission, and retires the lease only when no child was spawned or
  its wait returned. Endpoint records live under `ConfigPaths::channel_directory()`.
- With no enrollment, or one a different proven-current launch has outlived, `send` is
  `Unsupported`; an opted-in session never gets `NotSent` and an unverifiable launch is
  `Denied`. `Unacknowledged` settles as an uncertain wake and `talk` keeps waiting;
  `ChannelUnavailable` stops with `CHANNEL_NOT_READY`, `CHANNEL_UNREACHABLE`,
  `CHANNEL_ENROLLMENT_ENDED` or `DELIVERY_PREPARATION_FAILED`, showing the recovery text.
- `enrolled_in_pane` asks each driver by the pane address its enrollments persisted, never a
  stored binding (observation deletes the binding of a pane that lost its marker).
  `enrolled_harness` picks the carrying driver before any preference exists.
- Claude: every mutation of a record or socket runs under one lock file via
  `file_lock::exclusive` and only while the record carries the caller's generation and launch
  owner. The server enables admission under that lock before the ready record is visible, and
  a publication error ends the conversation without writing queued frames. `enroll` takes over
  a same-binding record only when it is positively over, or only its owner was recorded and
  the launch is in the pane it names. A record whose processes are gone has ended; one with no
  recorded foreground is unknown (terminal for its pane, naming `tmt channel recover`); one
  with no pane is skipped and reported. Without discovered configuration the outcome is
  `Denied`, never `NotSent`.
- Codex: `transport` sets one absolute deadline per stage (three-second preparation, then one
  fresh three-second deadline for the consuming attempt on the same connection; fragments never
  renew it). `record` persists provider-private readiness under the existing file lock with no
  capability material. Exact resume uses `thread/resume` and validates the returned UUID;
  arbitrary argv never selects a session. The supervisor owns the endpoint process; launcher
  EOF cleans the endpoint but keeps the enrollment; withdrawal is only for no-child or
  confirmed reap; `foreground_admitted` runs only after committed Running admission. Pruning
  probes outside locks and revalidates the exact snapshot before removal. `tungstenite` is
  adapter-local with default features off. Codex owns folder-trust onboarding. Only
  `provider_hook_command::verified_caller` uses `Storage::context_by_binding`, after
  `ChannelObservation::verified_binding`.

Each provider keeps record layout, locking and launch comparisons private; record
and socket mutations prove generation and launch ownership before replacing enrollment.
`tmt channel inspect|recover` publishes driver reports without owning record logic.
`delivery::guarded_paste` and `delivery::pane_channel_evidence` are the only paste
gates; absence of a record under a stored binding alone never permits paste.
