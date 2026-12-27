# Hosts, process effects, agent drivers and channels

Per-module rules for the host port, tmux and process adapters, agent drivers, provider
channels and the driver protocol. The owner map is in
[ARCHITECTURE.md](../../../../ARCHITECTURE.md#domain-and-state-ownership); wire formats are in
[driver-protocol-v1](../../../../contracts/driver-protocol-v1.md),
[claude-channel-v1](../../../../contracts/claude-channel-v1.md) and
[codex-channel-v1](../../../../contracts/codex-channel-v1.md).

## Ownership overview

### Process, tmux and host effects

`go/internal/adapters/process` owns bounded child execution and byte observations (stream caps,
monotonic deadlines, group cleanup, reaping and invocation-owned SIGINT forwarding) and
native-first process-incarnation acquisition. The process adapter owns direct terminal children. `tmux` pins caller or recorded
sockets, with bounded budgets and no ambient fallback; a failed paste
or Enter is uncertain and never retried as unsent; [pane cosmetics](#host-port) own only pane-local badge overrides.

Driver-owned consumption attribution uses completed-record evidence ([consumption rules](identity-bindings.md)).

The CLI acquires caller-host evidence only for caller-scoped operations; explicit senders
and stored bindings retain their own authority. Caller-process observation failures retain typed adapter causes through the driver registry to bounded CLI context.
The CLI composes terminal operations through the host, tmux and PTY adapters;
delivery owns the input policy. Extensions use public Core commands such as
`tmt ls --json` and `tmt whoami`; whoami's `callerKind` tells them whether the
caller may act as the recorded user ([caller kind](../../../../contracts/identity-status-v1.md#caller-kind)). Herdr's display name can follow an identity
without becoming identity evidence. Host-neutral code uses typed endpoint
evidence and treats evidence from another host as unknown. Core's delivery policy rewrites ASCII `!` to
fullwidth `！` in typed text and the ESC of a bracketed-paste marker to `␛`. The built-in host uses this seam in process.
`go/internal/adapters/pty` owns per-member supervisors, crash residue cleanup under nonblocking
flocks, current screens, job-control pause and resume, terminals kept for relaunch until closed, bounded startup output and live attach with a streamed initial screen; CLI restores terminal modes and attaches interactive new built-in launches after confirmation.
[Terminal stream v1](../../../../contracts/terminal-stream-v1.md) and the
[host reference](#built-in-host) own snapshots and lifecycle.

### Agent driver registry

`drivers::Registry` uses `DriverDescriptor` and adapters for detection, setup, launch,
caller recognition, foreground argv/process selection, allowance reads and typed refusals.
Descriptors expose `driverSupport` as `full` (hooks/runtime) or `basic` (detection/skills).
Detection never starts agents; launches add no plugin arguments or persistent provider settings.
Rules: [agent drivers](#agent-drivers). Each driver also states whether it has an evaluator
([contract](../../../../contracts/evaluators-v1.md#built-in-evaluators)).

### Capture-only replies

A driver descriptor that sets `captures_replies` (today `agy`, #7126) receives requests
without a reply command. Core records the final of the turn the exact typed text started
as the request's reply ([contract](../../../../contracts/request-response-v1.md#capture-only-replies)).
Its Digest types one replyable request per idle paste and never continues a Stop.
Delivery refuses with `REPLY_CAPTURE_UNAVAILABLE` until the person runs `tmt setup <driver>`.

### Provider channel port

`go/internal/adapters/channel` is the provider-neutral port; drivers own exact-launch
enrollment, transport and recovery. Delivery prefers the channel and forbids paste
on enrolled or uncertain evidence; no receipt means no replay. Module gates:
[provider channels](#provider-channels).
The [Claude](../../../../contracts/claude-channel-v1.md) and [Codex](../../../../contracts/codex-channel-v1.md)
contracts own behavior and limits.

### Driver protocol seam

`go/internal/driverprotocol` owns host/runtime wire types and `go/internal/hostgrammar` owns host
syntax; [driver-protocol-v1](../../../../contracts/driver-protocol-v1.md) owns the wire contract.
`go/internal/adapters/host` owns explicit approval, automatic approval of the
shipped driver (`driver_approval.go`) and bounded calls to approved external
drivers (`external_driver.go`). Core decides evidence. Unavailable drivers
never prove loss. External runtime launch/setup/hooks remain unwired. Details:
[driver protocol packages](#driver-protocol-packages).

## Process and tmux effects

- `resolveCallerClaim` retains the captured tmux
  locator: a valid socket is explicit, missing/empty keeps ordinary default
  selection, and malformed evidence refuses before a server call. Explicit
  recipient/workspace sockets take precedence. Caller snapshots retain metadata
  adoption. `Client.ProbeBindings` selects the recorded host and socket; its snapshots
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
- `runtime.Observer` uses the runner's native process evidence before bounded `ps` fallback.
  Native Unknown or late evidence grants nothing and never triggers a second acquisition;
  only unavailable native acquisition falls back. Owned unreaped children retain zombie
  identity, also while exiting (BSD `ps` flag `E`, shown as `?E` on Darwin); ordinary runtime
  observations treat zombies, an exiting process and a process being reaped (`X`) as gone. An
  exiting process may still hold its descriptors.
- The process adapter runs direct-terminal children: terminal interrupts reach the child,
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
  The adapter preserves every child locale variable. The single `tmux.Client` owner adds
  one global `-u` client flag, including bootstrap, evidence, transport and option
  migration calls, so a C-locale client preserves literal UTF-8 output. This changes
  neither server options nor shell selection; command-local option unsets remain
  separate from the client flag.
- `delivery.PaneInputText` turns ASCII `!` into fullwidth `！` for all text typed
  into a pane on every host, and the ESC of a bracketed-paste marker (`ESC [ 200 ~`,
  `ESC [ 201 ~`) into the visible `␛`, so no message can close a paste early; hosts and
  drivers add nothing. `check` is bounded diagnostics,
  never a response channel. `process.ReadInputStdin` polls against the deadline before each read and
  never mutates stdin flags.
- A leaf probe such as `ps` never forks and stays in its caller's process group, so a supervisor's group kill also ends it; the process adapter owns direct terminal children without taking the shared process group.

## Host port

- Extensions never reach a host: the guard rejects extension code, tests included, that names
  the host port, the tmux module or core's `binding`, `endpoint` or `host` model.
- `host::driver::{status, send, focus, swap_into}` hold the one binding policy over each `HostDriver`. A
  host without input is `Unsupported` before evidence is read. A send first offers the message
  to the agent the host recognizes in the pane (`prompt`); only `Unsupported` falls back to raw
  `input`, any other answer is final. tmux recognizes no agents. `DeliveryError` is the
  host-neutral failure: stage, whether text may have reached the pane, and the host's cause.
- `tmux.SwapDirection` is pure command data. Directional focus reuses
  focus target/binding admission; every host but tmux
  is unsupported with no new external-driver wire operation. The tmux
  adapter owns one caller-window geometry read and the detached swap. It never
  changes caller selection, wraps neighbours or kills panes; zoom refuses.
  Public JSON and selection rules belong to the [host contract](../../../../contracts/driver-protocol-v1.md#capture-input-and-focus).
- A handle has a primary host; a session probes, marks and clears each stored binding on that
  binding's own host. A `Host` states why it was chosen (`for_caller`, `for_server`,
  `for_target`, `for_verified_caller`) and takes endpoints, never loose socket or pane strings.
  The `_with` constructors take an injected runner and approve no driver (tmux only).
- `HostGrammar` is pure data (`Name`, `IsPaneID`, `IsTarget`). Evidence from another host is
  `Unknown`; presence groups by host and socket. A stored host is `tmux` or
  an external host's name, readable whether or not its driver is installed; a NULL fence host is
  tmux. External syntax comes from approved drivers registered once at start
  (`core.RegisterExternalHosts`) in core's write-once registry. Names an approved
  driver reads as targets (Herdr's `wN:pM`) are refused only as new names.
- Target syntax is case-sensitive; the
  [contract](../../../../contracts/driver-protocol-v1.md#capabilities) owns its alphabet.
  Explicit target classification (`core.IsPaneTarget`, `ExternalApprovals.TargetHost`) reads
  `core.TargetText`: trimmed and composed, case kept. A new name is refused when its text or
  its lowercased key reads as a target (`HostTargets.ValidateName`), since an identity is found
  by its key; existing-name validation still reads the key.
- Herdr's stored token, pane IDs, markers and `host_servers` rows predate its move to a driver
  (#1082): they parse as the external host `herdr`, so earlier bindings read as unknown, never lost,
  until the driver is approved. Without an approved driver (a build that ships none, or one
  removed with `tmt driver rm herdr`), a Herdr pane command keeps its result and prints
  `tmt driver install herdr` on stderr once a day per pane (`runtime.HintDueToday`). An approval covers
  the operations the driver declared then: a shipped driver that declares a new one, such as
  `name-agent`, reads as changed, and the next command that works with hosts approves it again
  itself (below) unless the user removed it.
- Agent names flow one way, from the identity's name to the host's agent name (Herdr's, never
  its pane label), through `ExternalAdoption.NameAgent` or `NameExternalAgent` and the optional
  `name-agent` operation; a driver that does not declare it is `not_linked`. Callers: post-commit in
  `binding_command` after an explicit bind or a changed `tmt mv` (JSON `agentName` member,
  one human warning on stderr), and `name: null` with the identity's name as `expected`
  inside the external `clear` (`BindingEndpoint::clear(binding, identity)`, reached only through
  core's `clear_observed`), before the marker, with half the budget left. `agentNameRefusal`
  separates a definite `agentNameRefused` (JSON status `refused`) and no agent yet (`agentNameNoAgent`,
  `agentNameNotReady`) from `agentNameUncertain`, where the host may have set it; the last three are JSON
  `warnings` entries, never a status. After `launchForeground` admits the child of `tmt run` or
  `tmt resume`, `nameLaunchedAgent` names it on one goroutine outside the wait tick: at most
  five tries, no stored state, a stop when the exact launch no longer holds the binding, and
  `process.Runner` calls (never `process.SupervisedProbes`, whose abort would kill the group
  that holds the agent); `tmt run` waits at most 3 s for it after the child ends. Read commands
  and provider hooks never set a name; `tmt ls` shows the snapshot's `agentName` and its
  advice. The
  [contract](../../../../contracts/driver-protocol-v1.md#name-agent) owns the driver's guards.
- Cosmetics: tmux badge and marker refresh (names sanitized before markup); `updatePaneBadge` is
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
- One exception is the first-party driver the running release ships, which carries no
  trust beyond the `tmt` already running. `RefreshShippedDrivers` writes the record
  `tmt driver install herdr --yes` writes, once, in `execute` before `core.RegisterExternalHosts`, for
  commands that work with hosts (`shippedHostApprovalEligible`: not machine channels,
  workers, driver management or installation plumbing). It acts when there is no approval and
  the environment shows a Herdr or Rex pane (`shippedDrivers` in the host adapter's
  `driver_approval.go`, the one place core names those variables), or when the release replaced an approved driver with one that
  declares more than was approved. Both checks repeat under `drivers.lock`, so concurrent
  processes approve once. One stderr line says so and names `tmt driver rm <name>`, in human
  and `--json` mode alike; `--json` stdout stays the command's own document. Removing a
  first-party driver adds its name to `declined` in `drivers.json` (written only when not
  empty), which blocks both cases until an explicit `tmt driver install` clears it. A path
  approval, a third-party driver, a release without a verified driver and any failure approve
  nothing and leave the install hint.
- The other exception is a `tmt` run from its build folder: `RefreshBuiltDrivers` renews the record
  of an already recorded Herdr or Rex driver that lies beside it, because who can replace that
  driver can replace `tmt` too.
- `DriverProcess` runs one operation through the bounded owner under its deadline and output
  bound with `TMT_DRIVER_CALL=1`; `executable_trust` (shared with extension hooks) checks
  ownership and fingerprint before every call and the digest once per process; a `tmt`
  started with `TMT_DRIVER_CALL` refuses everything but help and `--version`.
- Evidence is core-led: server identity is core's own `ps` start token for the pid the
  driver's `server` names (the driver's `startTime` is advisory), gone or replaced is Dead,
  same process plus the driver's snapshot is Live, else Unknown. The optional `probe` is not
  called. A removed or changed driver answers `Unavailable`, never proof of loss.
- A driver's `caller` pane counts only when that pane's shell is an ancestor of the caller
  (`Observer.CallerAncestry`); for an ordinary command the nearest verified pane wins, otherwise
  the host is tmux. With tmux variables too (nested), an ordinary command orders both panes
  on one pinned ancestry, as hooks do below (`ExternalApprovals.SelectFocus`), and re-checks
  the entries up to an external pane before it wins. Unlike a hook it keeps its fallback:
  driver doubt, an ancestry that can't be pinned (a reused pid), both hosts naming one pane
  process, a changed entry, or the shared 1 s budget running out keep tmux, and tmux doubt
  (a stale or partial tmux environment) counts as no tmux pane. The one exception is a
  selection read that fails to clean up: a process it started may still be running, so tmux
  would be a guess. `SelectFocus` returns that error; caller-scoped operations select
  through `selectExternalCaller` and report `CLEANUP_ERROR` (nothing ran; running again is
  safe). Selection is lazy: explicit senders and stored identity/binding operations do not
  discover the caller's host; explicit panes use `ExternalApprovals.TargetHost`, and binding sessions
  observe each stored binding on its own host. Focus and `focus --client` remain caller-scoped.
  On an external host the focused view is the caller's server (Herdr moves every attached
  client): `client` is `<host>:<pid>:<start>@<socket>` from core's own observation, and an
  explicit or unbound pane, including an external pane ID such as a focus's `from`, is
  focused only on the caller's verified server (#6117).
  Only the best-effort workspace refresh and `context` observation ignore selection failure.
  The tmux pane check waits 1 s (`operationTimeout`); `name`, `whoami`, `unbind` and
  `ls --here` (`callerClaim` through `Client.DiscoverRequiredCaller`)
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
  and its 1 s. The architecture suite pins both call-site lists (the caller admission code).
  Hooks and the caller-session worker use `observeVerifiedHookCaller` instead, which uses a
  host only when the caller's locators name exactly that host or prove a nested caller's
  owner. No locator keeps tmux (outside any host), and tmux variables alone keep the tmux
  caller check. One named external host must answer conclusively with the caller's pane
  (`ReadHookCaller`: a driver error, a changed or unopenable approved executable or a
  non-text variable is not); anything less refuses and never tries another host. tmux
  variables beside exactly one external host's (nested, in either order) admit only the
  owner that one pinned ancestry proves (the host adapter). `Observer.PinnedCallerAncestry`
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
  pid it reads to be the pinned owner's (`observeExternalHookCaller`). Before any of this,
  hooks (`hookHostName`), focus and `context` ask no driver when the tmux pane owns the
  caller by its terminal (`runtime.CallerOnPaneTerminal`): the pane is on the pinned
  ancestry and no process below it has another controlling terminal (a detached hook has
  none). The rule and its limit are in the
  [driver contract](../../../../contracts/driver-protocol-v1.md#caller). When two external
  hosts' variables are set (Herdr in a Rex pane), `ExternalApprovals.HookCallerName` elects
  the host whose pane is nearest on the caller's pinned ancestry before that proof; a failing
  driver or one shared process refuses. Limits: a pid reused with the same start within the start
  resolution is not caught (microseconds on macOS, one kernel clock tick on Linux, whole
  seconds from `ps`); a clock step matters only for a link that `ps` read or a pane start
  that is already a token ([comparison rule](identity-bindings.md#binding-evidence)). Herdr started
  in a tmux that has since closed keeps a stale `TMUX`: an ordinary command gets Herdr, but
  a hook refuses, so clear `TMUX` and `TMUX_PANE` before you start the agent.
  Caller-session discovery after an ordinary command runs its worker for a nested caller
  when its tmux pane or that external host has a binding; the worker's nested proof alone
  chooses the owner ([identity bindings](identity-bindings.md)). An external caller's server
  must already have a `host_servers` row (`storage.ReadExternalDiscovery` reads it and never records
  one).
  `ExternalApprovals.TargetHost` picks the host whose grammar reads the text. Only a definite answer is
  "not found"; a failing or late driver is `RECONCILIATION_FAILED`.
- Prompt-first `send` maps `no_agent`/`unsupported` to raw input, `blocked` to
  `ErrExternalAwaitingApproval`, `not_ready`/`not_found`/`bad_request` to not sent and anything else to
  uncertain. Raw input is paste with `enter: false`, core's paste-to-Enter delay, then Enter,
  each call with its own deadline. Without `input`, a send is `Unsupported` and the request
  stays queued.
- `go/cmd/tmt-driver-herdr` serves the external host protocol through
  `go/internal/adapters/herdr`. Only the driver command imports that adapter in production.
  The CLI companion and standalone alpha archive use the same driver source.
  Its marker tokens preserve the former built-in host format (`marker.go`). Its input
  refuses CR/LF because a line break would submit before core's Enter. Its `focus` is the
  one call outside Herdr's CLI: one `pane list` (target and the focused pane, `previous`), then
  `pane.focus` on Herdr's socket API at the socket core named, under one deadline
  (`focus.go`); a server whose API lacks it is `unsupported`.

- `go/internal/adapters/rex` is the Rex driver. The `tmt` binary serves it: `runMain`
  answers the exact `__tmt-driver` invocation before anything else, only under
  `TMT_DRIVER_CALL`, and archtest keeps the package away from TMT's store, configuration
  and notes. Its approval path is the release's own `tmt`
  (`ReadActiveNativeCompanion(…, "tmt-driver-rex")`). Reads go through one bounded Lua
  script (`script.lua`), input through `rex send`. Rex has no pane marker, so `marks.go` keeps
  them in `markers.json` in the driver's state directory. A damaged or unreadable file is an
  error, never "no marker", which Core would read as an unbound pane. Core admits that
  directory in `driver_state.go`. The live tests start private servers:
  `go test -tags rexlive ./internal/adapters/rex`.

## Driver protocol packages

- `go/internal/hostgrammar` defines host names, pane-ID prefixes and launch templates
  using only the standard library. `go/internal/driverprotocol` depends only on that
  grammar and the standard library. It owns wire types, operation limits, strict
  decoding, host and runtime serving (`Serve`, `ServeRuntime`) and conformance
  (`Check`, `CheckRuntime`). Both kinds share one `Op` set and answer `unsupported`
  for the other kind's operations.
- [Host listing](../../../../contracts/driver-protocol-v1.md#host-list) reads
  the registry before automatic approval or worker activation. The CLI runs
  independent probes. Keep unsupported and late answers unknown.
- `go/internal/cli/host_list.go` publishes launch templates as data for Ops to
  expand and run. Core never executes them. `tmt host templates` includes tmux
  and pty plus validated templates from `ok` drivers with the optional `launch`
  capability. The pty template starts a background member without opening a pane.
  Advisory `callerHost` is a name, `null` without a locator or absent when ambiguous.
- `tmt stop --close` in `go/internal/cli/stop.go` verifies the stop first and
  rechecks the binding before closing a terminal. The tmux adapter checks the
  launch mark and pane identity again in `CloseOwnedPane`. It must never close
  the session's only pane. The pty adapter uses `CloseVerifiedMember` with the
  authenticated supervisor. An external host uses the driver's `close` through
  `host.CloseExternalPane`, only for a pane its snapshot reports as opened by tmt; a
  driver without `close` leaves the pane open. `closingPanePrograms` first reads what
  else would end with that pane, through the shared `ProgramTree`; what cannot be read
  keeps the pane open. Never close an unmarked
  or unverified pane. Report a proven absent pane as gone. Never retry a close.
- A runtime driver's hook path is declarative (`RuntimeDeclaration.DecodeHook`, no
  process); only `locations`, `resume` and `usage` run the driver. The client validates the
  `locations` answer and calls `Within(home)` before admitting write targets. Approval alone
  writes no provider files. The external runtime protocol is defined, but core
  launch, provider hooks and setup do not consume it.

## Built-in host

The built-in host (#4605, design on #1339/#1340) gives a member a terminal when no
tmux, Herdr or Rex hosts it. `run`/`resume` default to this host outside a verified host;
`--host tmux|herdr|rex|pty` selects explicitly and never silently falls back. `HostTargets`
keeps the reserved `pty` grammar. Core
reaches its in-process `go/internal/adapters/pty` driver; no executable approval is involved.
`tmt attach` and plain `focus` reach a built-in member, and from outside tmux a tmux one; terminal views discover its
stream through the public `terminal.stream` API rather than deriving socket paths.
An implicit caller with a built-in locator and no tmux locator is that member for every
caller-scoped command (talk, x, inbox as well as name, whoami and unbind), never an
anonymous sender. Digest's idle flush, idle claim and wake step prove and send through
a non-tmux member's own host, as named `check` does. Reply notices (immediate and
batched, using the supervisor's real-key idle time for typing-quiet checks) deliver to a
built-in member through `pty` and `sendNowChannel` without requiring tmux.

A tmux member outside tmux opens in a view: a session of its own beside the member's, in the same session group.
Pane and binding scans prefer any other session of the pane. `view_sessions.go` owns the rule for the session scans
(workspace save, restore and names): a view counts only when no other session holds its windows, then exactly one
does, under the name of the closed session, and a restore knows it by its windows. The end
of a view never ends a member; the last session of the windows stays and becomes that session again.

- **One process per member, no daemon.** `tmt __pty-serve DIRECTORY ID COLS ROWS PROGRAM...`
  (hidden; `go/internal/adapters/pty`) leaves its session, takes the member's lock,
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
  (`ended`, or a shell) `snapshotFromState` reports the pane with an unknown incarnation, without
  the supervisor/pane pair check, and the binding stays Active. After an end, `caller` finds
  no member process there. For a shell, `caller` asks `ShellProcess` (`0x35`, `Features` bit 1)
  which process it is, before and after it reads the start times, and proves that the caller
  is below it and it is the supervisor's child. That says who sits in the member's terminal,
  not that its agent runs: hooks and approvals refuse it, and an older supervisor that cannot
  name its shell is `ErrShellUnreported`. `Relaunch { kind, program }` (`0x2c`) reopens the slave by its device path
  (a kept descriptor would hide the end of output, and macOS revokes a controlling
  terminal's descriptors when its session leader exits), restores the starting termios and
  starts `program` with `sys.StartOnPTY` and the original child environment; it is
  refused while a program runs. A `resume`/`new` child becomes the member process and its
  marker is dropped for the launcher to publish again; a `shell` changes neither.
  One publication makes that shell the member's program, so that `tmt resume`, `run` and
  `this` work in it: a `PublishIf` that names the child this supervisor started as a shell
  and has not reaped, with no relaunch pending, whose expected key is the current binding
  key and whose marker is for the same identity and server. The service loop decides it at
  the write. Any other one changes nothing, and older supervisors refuse them all.
  `Close` (`0x2d`) ends the supervisor: SIGHUP then SIGCONT to a running program's groups,
  SIGKILL after 2 s, `Exited`, then socket and lock removal. `Capabilities` bits 1 and 2
  grant relaunch and close; Core sends neither without its bit, and a supervisor without
  them still ends with its program. Core's `terminal.relaunch` builds the program: the
  re-entry argv of `tmt resume --host <pty|headless> [--new] -- <id>` (`pty.RelaunchArguments`, pinned
  by a test), awaited on the Relaunch connection like `StartMember`, or
  `invoke.LoginShell` with `-l`, the one choice for every built-in shell. The relaunched launcher's own `tmt resume` preflight passes because it
  checks the recorded agent process, which is gone; the old binding then reads
  `BindingEndpointLost` (a new pane PID in the same pane) and is replaced as for a resume in a new
  pane. Until the launcher publishes, `State` says `relaunching`, and every reader except the
  launcher itself (the pane process) gets no snapshot (`snapshotFromState`), so its
  probe is `Unknown` and no reconcile drops the binding the launcher would restore. `relaunching`
  always ends: the launcher's exit restores the member, and a launcher that has not published
  within 90 s (past Core's 60 s admission wait) is hung up, then killed after 2 s. Delivery
  to a kept terminal with no agent (`ended`, or a shell) is refused with `MEMBER_ENDED`, and
  restore skips such a member as `ended`. A relaunched launcher that ends before publishing its marker (a refused resume)
  restores the previous member PID and marker, so the binding is unchanged. `tmt run`/`tmt
resume` of an identity whose kept terminal runs no agent relaunch there with their own
  re-entry argv (`startKeptPTYLaunch`) instead of starting a second
  supervisor, which the kept binding would refuse. When probe evidence shows the supervisor
  gone (`ErrTerminalEndpointLost`, as after a reboot), `terminal.relaunch` instead calls `StartMember`
  with the folder that `workspace.BuiltinMemberFolder` reads from the built-in capture.
  With no folder recorded it refuses and starts nothing. A member whose program ends during
  startup is closed by `StartMember`. `CloseVerifiedMember` (`stop --close`) and
  `tmt rm`/`identity.remove` send `Close` before the existing wait for the supervisor's
  end, which an exited, not yet reaped supervisor satisfies. `stop --close` first lets the
  host's report settle (`pty.SettleEndedProgram`, within 3 s): the
  stop proves the agent gone, but the supervisor reaps its program once per loop and a
  launcher above the agent is still exiting, and evidence read during that exit is
  inconclusive. The close waits for the supervisor to report the program ended; a program
  still running at the deadline goes to the close's own checks. Restore
  captures only members whose agent runs; a built-in `workspace show` reads its members
  within the driver's own 3 s `terminalBudget`, not the hook capture's.
- **Ownership.** `go/internal/ptyprotocol` is a dependency-free leaf for the frames
  (`kind: u8`, `length: u32`, payload of at most 64 KiB; strict decode; the version is in
  `Hello`/`Welcome`). `go/internal/adapters/pty` owns the effects (`memberProcess`, `TerminalConnection`);
  `go/internal/sys` owns terminal system calls, peer credentials and process directory reads. Core-internal controls use kinds `0x20–0x35` and `0xa0–0xad` on the same socket at version 1; these are separate from the attach stream.
- **Current directory.** A snapshot reports the member process's live directory as the pane
  `cwd` (`sys.ProcessCwd`, read by the observer; no frame or supervisor change). It is
  read before the snapshot's one start observation, so a member that observation finds was
  alive and owned the pid at the read; a pid reused in between shows as another incarnation
  and fails the binding fence every trusting reader checks. No extra process observation is
  made, and it is absent on any doubt or for a path that is not UTF-8. Like tmux's `pane_current_path`, it is for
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
  (`memberService.snapshot`, in the same single loop that orders output) answers with
  `SnapshotStart`, chunked `SnapshotData` (`vt100` `StateFormatted` plus `ESC[?1049h` on the
  alternate screen) and `SnapshotEnd(size)`, queued behind the client's other frames. A client
  that asks with 256 KiB unread is evicted `TooSlow`. `tmt attach` requests one after its initial resize.
  `StateFormatted` writes no scroll margins (DECSTBM), origin mode (DECOM) or saved
  cursor (DECSC), so a snapshot cannot carry them; the contract states this limit.
- **Interactive attach.** `tmt attach <name-or-UUID> [-d]` resolves the existing
  binding and admits one connection through `pty.OpenTerminalState`, checking the supervisor/pane
  incarnations and marker before terminal input. SQLite closes before the relay.
  The CLI owns raw mode and the outer screen's preparation and restoration;
  `AttachWithResizeNotice` polls that input, the admitted socket and invocation-owned signal
  notifications without a surviving input thread. Live program output passes
  unchanged except for what would erase the outer terminal's history (`CSI 3 J`, `ESC c`),
  which `screenSwitches` in `adapters/pty` keeps out across reads. The member shows on the
  outer normal screen, so its output scrolls there, and its alternate-screen switches pass
  through; the relay repaints from a new snapshot only when the member leaves an alternate
  screen whose normal screen was not painted at this size. Ctrl-\ detaches in its plain, CSI u
  and modifyOtherKeys forms. A snapshot taken at another client's size is asked for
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
- **Managed startup.** `pty.StartMember` uses `startAcknowledgedMember`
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
- **Extra terminals** (#5991, `adapters/pty/auxiliary*.go`, API `ops_terminal_auxiliary.go`) are supervisors started
  with `__pty-serve --terminal-owner <uuid>` plus the owner process's PID and start (the member
  supervisor on pty; the bound pane's process, read fresh at open, on tmux or Herdr, #6301), at
  `term_<32 hex>` in the pty directory, for a member on any host. The supervisor is the only record of its owner:
  `ControlTerminal` (`0x2e`, capability bit 3) answers owner, created time and `busy`
  (`tcgetpgrp` of the master is not the shell). `ControlTerminalDetail` (`0x2f`, bit 4,
  #6112) adds the shell's file name and, while busy, the foreground group leader's
  `sys.ProcessName`, both through `ptyprotocol.DisplayName`; the released `Terminal` reply keeps
  its bytes because a released decoder refuses trailing ones. `TerminalRun` (`0x30`, bit 5)
  compares the terminal's recorded identity and owner PID/start with Core's fresh binding,
  confirms the kernel executable path still matches the selected shell binary (never a
  display name), refuses unknown/busy/replaced images or pending input, and queues one
  bounded command
  plus Enter on the same loop. No older-supervisor raw-input fallback or uncertain replay
  exists; the public [terminal operation](../../../../contracts/extension-api.md#terminals-under-a-member)
  owns its bounds and refusals. `describeAuxiliary` asks
  `Capabilities` first and falls back to it. In terminal mode it refuses Publish,
  PublishIf and Relaunch, ends when its shell ends, and closes itself when its member
  supervisor's PID and start no longer match. The loop only signals the PID each second
  (`kill(pid, 0)`); the start identity, which needs `ps`, is compared on a helper goroutine at
  the first check and every 30 s, and a failed observation keeps the terminal. Only
  `scanAuxiliaries` scans the directory, and only for `term_` sockets, asking all of them in
  parallel within one 500 ms bound; the member host never scans, so a terminal is never a
  pane, binding or Talk target. Opening counts and starts under a per-identity flock. Its
  environment strips `ptyServeEnvironment` names and every driver's
  session variables. Core closes a member's terminals with `CloseOwnedAuxiliaries`
  (parallel, one 5 s bound) before its kept terminal on `stop --close`, `identity.remove`
  and `tmt rm`, and reports leftovers as `terminalsLeft`.
- **Tests** use the PTY adapter and Go CLI fixtures under `go/internal/adapters/pty`
  and `go/internal/cli`. Verify supervisor ownership, restart, refused starts,
  kept terminals and relaunch, explicit close, remove and owner loss with private
  sockets. The two-member scenario uses Talk, attach and detach, then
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
under the data root, and the Claude allowance reader returns the newer of that entry and the
`cachedUsageUtilization` cache ([extension API](../../../../contracts/extension-api.md)).
`claude.ReadAccountLimits` lists every account of that store and of the ambient root for the
storage-free `consumption.limits` (#5418).
Consented setup installs it (see [setup and uninstall](identity-bindings.md#hooks-setup-and-uninstall));
its own test runs under `claude plugin test`.
`inventoryRoots` names the directories a harness reads invokable skills from
and its composer sigil; the skills adapter walks them for the read-only
`skills.list` (#5531). The [agent skills](../../../../contracts/extension-api.md#agent-skills)
contract owns the directories, bounds and stamp.
`respondOpsDriverModels` gives each driver's best-effort model and effort list for
the storage-free `drivers.models` (#5539). Codex reads its own `models_cache.json`, else a
maintained fallback, as Claude always does; the [launch choices](../../../../contracts/extension-api.md#launch-choices)
contract owns the shape and sources.

- One `DriverDescriptor` (name, executables, hook format and display hue) plus one
  adapter module per driver; `drivers::Registry` joins them in descriptor order for
  setup, detection, skill targets, launch, runtime registration and caller recognition.
  The optional `callerIdentifier.identify` callback is independent of the
  launch/lifecycle code; `callerIdentifiers` remains its only dispatch owner.
  Caller observers share one ancestry snapshot and deadline. Its names and argv are read
  natively (#7366); another user's process is verified but named by nothing, so a provider
  running as another uid above the hook (for example via `sudo`) is not recognized.
  Exactly one recognized driver can supply evidence for host verification. Multiple
  claimants, including a dedicated caller alongside a shared one, fence implicit identity
  in either registration order. All-unsupported leaves generic host verification available.
  Session discovery and explicit binding accept one valid driver marker only when
  every other driver reports absence. A malformed marker names the refusing driver
  even alongside valid coordinates; multiple valid sessions also refuse admission.
  Failed caller process observations retain `ErrCallerAncestryUnavailable`/`errCallerAncestryTimeout` through
  the registry and CLI. Their public context names only the failed observation;
  argv, process output, environment and private paths stay out of the message.
  The caller remains unverified, with no inherited-pane fallback. These failures
  do not establish a shared server or a storage sandbox refusal.
  A test requires one adapter module per descriptor. `locate`
  resolves everything against one captured `ProviderEnvironment`; Claude resolves a nonempty
  `CLAUDE_CONFIG_DIR` against the captured working directory, otherwise `~/.claude`, and
  empty counts as unset.
- Detection (`present`, `config-only`, `absent`, `broken`) reads only the filesystem.
  `Registry::probe_versions` runs one bounded `--version` for diagnostics only; no setup,
  install or status command calls it, because running an agent can write under `HOME`.
- Muse uses executable `muse`, configuration root `~/.config/muse` and the shared
  `~/.agents/skills` root. Its `nativeDrivers` and `providerGuidanceTargets` entries enable detection, consented setup of
  skills and explicit `tmt install muse`; they declare neither lifecycle hooks nor a runtime.
  Managed skill ownership and replacement remain with the
  [installer owner](install-architecture.md#managed-skills).
- **Support level.** `nativeDriverSupport` is the single
  owner of tier classification; the matrices below are the only per-driver capability index.
  `drivers::tests` pins `Full` to hooks plus a runtime, so
  the level cannot drift from the declarations. `tmt ls` publishes it as
  [`driverSupport`](../../../../contracts/identity-status-v1.md#list-driver-support).

  | Level   | Drivers                                | Provides                                                                                                                                                     |
  | ------- | -------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------ |
  | `full`  | Claude, Codex, Antigravity (`agy`), Pi | detection, launch, skills, lifecycle hooks (activity, model, consumption), resume, optional message channel (Pi: opt-in channel on 1.6.1, no question forms) |
  | `basic` | Gemini, OpenCode, Muse, Cursor Agent   | detection, skills and `tmt install`; optional caller evidence; no driver launch, activity, model, usage or resume, so those stay blank, never idle           |

  | Driver                                                      | Min version assumed                                                                                      | `callerIdentifiers` (`Independent` / `Ambiguous`)                                                                     | Startup readiness (`startup_ready`)                              | Finals & prompt capture                                     | Usage                                                                                             | Forms                                              | `resume --model`                                          | Shared-host behaviour                                                                                            |
  | ----------------------------------------------------------- | -------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------- | ----------------------------------------------------------- | ------------------------------------------------------------------------------------------------- | -------------------------------------------------- | --------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------- |
  | [`claude`](../../../../go/internal/adapters/drivers/claude) | Channel >=2.1.285 (2.x); forms 2.1.325                                                                   | None; uses `caller_session` + pane check                                                                              | Yes on startup/resume `SessionStart` + `startup_input`           | `UserPromptSubmit` (folds queued); `Stop`/transcript        | JSONL tokens + allowance mod                                                                      | `PreToolUse`/`PermissionRequest`; keys on 2.1.325  | `--resume <id> --model` (+ `--effort`)                    | `CLAUDE_JOB_DIR` hint; MCP channel gates paste ([claude-channel-v1](../../../../contracts/claude-channel-v1.md)) |
  | [`codex`](../../../../go/internal/adapters/channel)         | Channel 0.159.2, 0.159.3, 0.160.0 ([codex-channel-v1](../../../../contracts/codex-channel-v1.md))        | `Independent` vs `Ambiguous` on `app-server`                                                                          | Unknown; no startup input                                        | `UserPromptSubmit`; `Stop`/rollout; `Interrupt` clears      | Rollout `token_count` + family rollup                                                             | None                                               | `resume -m <model>` before id                             | `Ambiguous` mode; requires channel record ([codex-channel-v1](../../../../contracts/codex-channel-v1.md))        |
  | [`agy`](../../../../go/internal/adapters/drivers/agy)       | None enforced; CLI flags baseline 1.5.9                                                                  | None; uses `caller_session` + pane check                                                                              | Unknown; `SessionStart` fires pre-turn, not boot                 | `PreInvocation(0)` input; `Stop`/transcript; skips canceled | `PLANNER_RESPONSE` `MODEL` input+cache tokens                                                     | `PreToolUse` `ask_question`; terminal-only answers | `--conversation <id> --model` before `--`; rejects effort | None; excludes subagents and battle mode                                                                         |
  | [`pi`](../../../../go/internal/adapters/drivers/pi)         | `>=1.3.0` launch; `>=1.5.2` readiness                                                                    | `Independent` vs `Ambiguous` on `pi-rpc`/`--mode rpc`                                                                 | Yes on `>=1.5.2` `tui && isIdle` + `startup_input`; else Unknown | `before_agent_start`; `agent_settled`/JSONL; aborted clears | Session JSONL under `perLaunch` consent ([setup](identity-bindings.md#hooks-setup-and-uninstall)) | None                                               | `--session <id> --model` (+ `--thinking`)                 | `Ambiguous` refuses (`pi-shared-rpc`); [interactive Pi channel](../../../../contracts/pi-channel-v1.md)          |
  | [`cursor-agent`](../../../../go/internal/adapters/drivers)  | Versions tested: none (synthetic only); [documented alias](https://cursor.com/changelog/cli-jan-08-2026) | Dedicated interactive `cursor-agent` ancestry: `Independent`, no session; ACP/worker/unknown/conflicting: `Ambiguous` | Unknown; no runtime or hooks                                     | None; candidate hook events remain unwired                  | None                                                                                              | None                                               | Unsupported                                               | No shared-server correlation; ambiguous evidence refuses inherited panes                                         |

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
  consent for `PerLaunchHooks` drivers is persisted under `perLaunch` in `setup-record.json`
  via `tmt setup` / `tmt setup pi` (failing closed when absent or invalid), while Chat prompt and
  reply capture remain active regardless of usage consent.

  Herdr is not an agent driver: it is an external **host** driver (pane discovery and
  delivery, [driver protocol](../../../../contracts/driver-protocol-v1.md)) with no level,
  and no agent-session support beyond that is shipped.

- Unsupported is distinct from accepted, queued, failed, denied, approval-blocked and
  uncertain; only unsupported falls through automatically. The `session` interface kind is
  reserved, not shipped.

- Core owns provider declarations in `go/internal/core`; implementations live
  under `go/internal/adapters/drivers`. Reuse the descriptor when selecting or
  displaying a driver.

- Working state (`working.read`, [extension API](../../../../contracts/extension-api.md#working-state)):
  the Claude, Codex and Antigravity drivers each own `WorkingSource` (the usage sampler's
  transcript, locator and consent) and `ParseWorking` (one transcript line to events) in
  `working.go`, next to `CollectUsage`. `go/internal/adapters/runtime/working` owns the bounded
  tail reader, the in-memory state and every tool label and its redaction. A driver never builds
  a label itself. Only the `tmt api --session` process holds the state; nothing is stored.

## Agent launch environment

User-edited launch defaults and the read-only inspection surface are owned by
[Provider launch configuration](../../../../contracts/extension-api.md#provider-launch-configuration).

The runtime lifecycle owns final foreground argv policy, after optional hooks and
channel composition, so plain fallbacks retain it. Managed Codex interactive launches
use `--no-daemon`. TMT never adds `--add-dir` or reads sandbox policy from
profiles to decide permissions. The verified Stop hook records the final
message for the request bound to the matching prompt. Queued text waits for
its own turn. See [runtime operations](../../../../contracts/driver-protocol-v1.md#runtime-operations).
User-supplied roots and options remain unchanged. Explicit remote connections and provider
utility commands retain their mode; an enrolled channel retains its private attributed
endpoint. No launch edits provider configuration. Drivers also own typed refusal
explanations (reason, why, consequence and fix); shared command output renders them
without provider-name branches. Codex diagnoses confirmed storage write denial only
when `CODEX_SANDBOX` is set. Only the reply capture fix needs a verified managed caller.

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
- `tmt run --channel` (the Go run command) is the only entry that enrolls.
  An unsupported channel becomes `CHANNEL_UNSUPPORTED`. A default-mode failure before
  foreground startup may fall back to the original command with one reason line, only when
  binding authority and pane enrollment evidence allow; the launcher never recovers
  unconfirmed failed-start evidence to obtain the fallback.
- The port (`tmt_adapters::runtime::channel`) stays free of provider and transport
  dependencies; CLI channel policy has no provider-name branch. The driver persists pane attribution before the child starts and owns
  everything proving a cleanup is for exactly that launch; the CLI neither parses provider
  arguments nor inspects the lease. The launcher calls `ForegroundStarted` once with the exact
  child incarnation, before admission, and retires the lease only when no child was spawned or
  its wait returned. Endpoint records live under `channel.ClaudeDirectory`.
- With no enrollment, or one a different proven-current launch has outlived, a send is
  `SendUnsupported`; an opted-in session never gets `NotSent` and an unverifiable launch is
  `SendDenied`. `SendUnacknowledged` settles as an uncertain wake and `talk` keeps waiting;
  a `SendFault` stops with `CHANNEL_NOT_READY`, `CHANNEL_UNREACHABLE`,
  `CHANNEL_ENROLLMENT_ENDED` or `DELIVERY_PREPARATION_FAILED`, showing the recovery text.
- `enrolled_in_pane` asks each driver by the pane address its enrollments persisted, never a
  stored binding (observation deletes the binding of a pane that lost its marker).
  `EnrolledDriver` picks the carrying driver before any preference exists.
- Claude: every mutation of a record or socket runs under one lock file via
  `channelDir.lock` and only while the record carries the caller's generation and launch
  owner. The server enables admission under that lock before the ready record is visible, and
  a publication error ends the conversation without writing queued frames. `EnrollClaude` takes over
  a same-binding record only when it is positively over, or only its owner was recorded and
  the launch is in the pane it names. A record whose processes are gone has ended; one with no
  recorded foreground is unknown (terminal for its pane, naming `tmt channel recover`); one
  with no pane is skipped and reported. Without discovered configuration the outcome is
  `SendDenied`, never `NotSent`.
- Codex: `codex_transport.go` sets one absolute deadline per stage (three-second preparation, then one
  fresh three-second deadline for the consuming attempt on the same connection; fragments never
  renew it). `codex_record.go` persists provider-private readiness under the existing file lock with no
  capability material. Exact resume uses `thread/resume` and validates the returned UUID;
  arbitrary argv never selects a session. The supervisor owns the endpoint process; launcher
  EOF cleans the endpoint but keeps the enrollment; withdrawal is only for no-child or
  confirmed reap; `ForegroundAdmitted` runs only after committed Running admission. Pruning
  probes outside locks and revalidates the exact snapshot before removal. `github.com/coder/websocket` is
  adapter-local. Codex owns folder-trust onboarding. Only
  `provider_hook_command::verified_caller` uses `Storage::context_by_binding`, after
  `ChannelObservation::verified_binding`.

Each provider keeps record layout, locking and launch comparisons private; record
and socket mutations prove generation and launch ownership before replacing enrollment.
`tmt channel inspect|recover` publishes driver reports without owning record logic.
`delivery::guarded_paste` and `delivery::pane_channel_evidence` are the only paste
gates; absence of a record under a stored binding alone never permits paste.
Every path that types into a terminal calls `runtime.RefuseShell` last before the text and
before its Enter, with the terminal's first process ([rule](../../../../contracts/request-response-v1.md)).
A new path or host does the same. Only text for a terminal that a person named skips it
(`DeliveryInput.AsWritten`).
