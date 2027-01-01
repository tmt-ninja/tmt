# Identity, bindings and provider hooks

Per-module rules for identity, binding, session, hook and setup code. The state-ownership
principles are in [ARCHITECTURE.md](../../../../ARCHITECTURE.md#domain-and-state-ownership);
public shapes are in `contracts/`.

## Ownership overview

- `go/internal/core/names.go` owns canonical names; hosts own pane-target syntax.
  `identity` owns canonical UUID spelling and lifetime/create/promote; `identity_metadata`/`identity_status`
  own untrusted descriptions, never authority ([atomic metadata](../../../../contracts/extension-api.md#conditional-identity-metadata)).
  `binding` owns [identity and pane coordination](#binding-evidence).
  [Discovery](../../../../contracts/discovery-v1.md) owns candidate bounds and native/UUID fences for tmux and admitted host drivers; guarded `add` uses `binding`, and `tmt ls --detected` embeds the same observation.
- Unknown or conflicting endpoint evidence is never proof of death. Saved
  identities detach and stay offline; temporary identities retire only on
  conclusive evidence or explicit unbind, and exchanges are kept. Presence is
  observation, not routing permission: a marker or socket cannot authorize a
  different identity, and the pane marker proves ownership by IDs, never by name.
- `binding::session` separates per-driver identity resume records from the one binding/runtime,
  with transactional CAS. [Switching](../../../../contracts/driver-protocol-v1.md#built-in-driver-switch)
  hands off once and uses the existing stop/move and caller-owned launch paths.
  [Restart](../../../../contracts/driver-protocol-v1.md#restart-in-place) (`internal/cli/restart.go`, `member_operation.go`)
  carries it out from anywhere; `core.MemberOperation` is the one record for every such operation, whatever starts it.
  Drivers verify processes, map events and own state; core never parses it. CLI learns direct sessions after output via this admission/CAS,
  with bounded silent refusal, storage-only prechecks and private TTL hints.
  Only proven process loss ends an incarnation, including behind a launcher.
- Presence reads acquire host evidence outside the writer lock; changed records
  never authorize retirement or detachment.
- Lifecycle hooks complete existing bindings, never create or move identities. The one binding a
  hook makes is SessionStart in an unbound pane for the one saved identity that remembers that
  exact session ([rule](#binding-evidence)).
  Binding-owned starts and launch learning are diagnostic; [projections](../../../../contracts/identity-status-v1.md#session-binding-observation) read stored facts.
  Bounded hooks exit zero; launch hooks keep externalized-name compatibility. Only consented
  setup publication (including interactively approved upgrade scopes) and recorded refresh change provider settings.
- Core's `ProcessIncarnation` (PID plus core's own start token) is the
  one value for comparing local processes.
- Concrete caller/target, row and clear, presence, readiness and storage rules:
  [identity and bindings](#binding-evidence)
  and [workspace recovery](workspace.md).

## Saved identity notes

`NotesIdentityId` (saved identity's canonical UUIDv4) bounds notebook storage;
display names never become paths. `go/internal/home` owns layout. The notes command alone creates `<global_dir>/notes/<identity-uuid>/notes.md`,
owner-only and no-follow. Bodies, concurrency and retention are user-filesystem
concerns: no SQLite copy, lock, size policy or secure deletion. Retirement
preserves notebooks.
[Compaction reminders](#hooks-setup-and-uninstall) follow the provider-hook owner.

## Names and identities

Concrete owners are `storage::{identities,identity_metadata,identity_status,bindings}`
and `tmux::{metadata,evidence,binding,caller,transport}`; `binding_command` checks
caller/target and CLI `target` selects recorded servers.

- `go/internal/core/names.go` canonicalizes with an ECMAScript whitespace trim, NFKC and root-locale
  lowercase from pinned ICU data, never case folding or compiler-dependent casing. A
  dependency upgrade must not renormalize stored keys. Names are global in the database.
  A new name (create, add, `name`/`this`, rename) is at most 64 Unicode scalar values after
  that trim and NFKC, else `INVALID_NAME` naming the limit; an identity that already holds a
  longer name keeps it and stays listable and addressable (`validate_existing_name`).
- `core.IsCanonicalIdentityID` owns the lowercase RFC 4122 UUIDv4
  predicate shared by UUID target admission and identity-owned note paths.
- Metadata and self-reported status are descriptive, untrusted data with no permission,
  availability or prompt authority. Expired status stays inspectable but is not current.
- `identity_metadata` owns validation and conditional expectation evaluation; storage
  rechecks the exact active UUID and checks/applies all keys in one IMMEDIATE
  transaction. CLI and API share adapter admission/projection, with no schema,
  notification or host effects. The public shapes and failure contract belong to
  [conditional metadata](../../../../contracts/extension-api.md#conditional-identity-metadata).
- `identities.auto_named` is set only by an unnamed registered-runtime launch; `name`/`this`
  renames the same UUID while it is set and consumes it, as does an ordinary `mv`.
- An ordinary unguarded bind commits identity creation before its binding transaction. If the second step is
  refused deterministically (`PaneAlreadyBound`, `NameAlreadyActive`, `PaneNotFound`,
  `TargetChanged`), core retires the temporary identity this invocation created in one
  transaction that re-checks it is still temporary, unretired and unbound. Existing and saved
  identities are never touched and uncertain outcomes keep the row. A failed retirement is
  `BindingError::CleanupFailed`, reported beside the bind error, never instead of it.
- Neither conclusive death nor unbind kills a pane; saved removal needs force.
- Notebooks live at `<global_dir>/notes/<identity-uuid>/notes.md`, created one component at a
  time with owner-only modes and no-follow exclusive creation. A same-name successor has a new
  UUID and path.

## Candidate discovery

The [discovery v1 contract](../../../../contracts/discovery-v1.md) owns the public
shape and bounds. `go/internal/core` owns native/UUID expectation values and
the observation shape; the fence starts with the pane's host, so one host's
expectation never admits another host's pane, and guarded add and discovery
storage look up bindings by that host. `tmux::discovery` reads escaped topology
without initializing a server marker, and `host::external::discovery` reads a
driver's `server` and `snapshot`; each makes one batched native-start
observation. `registry::admitted_read_only` reads the approvals once per
discovery or guarded add, never adopting, probing or locking: an approval it
cannot use is a gap, whose driver never runs: its caller variables alone make
implicit selection refuse, and with tmux variables the gap is reported beside
the tmux scan. `storage::discovery` reads only the existing schema/rows, without
reconciliation, creation or migration, and an external host's server ID comes
from the recorded `host_servers` row. Unknown markers and conflicting rows
supply no adoption authority.

`binding::bind_guarded` reobserves the frozen target outside the writer before
creation or promotion; the short reservation transaction compares the captured
records. It shares the reservation and publication path with ordinary binding;
the guard adds native-start and ownership checks, not a second publication path.
Name mode is insert-only; existing linking takes an exact UUID. Refused admissions
have no identity or host effects. On an external host, `Host::resolve_fenced_server`
records the server UUID between the first admission and the transaction, and only
for the incarnation the fence names, re-verified first. Failures after admission are partial host attempts;
a reservation refusal rolls back its SQL, while a failure after commit compensates
only the exact pending binding and retains the identity. They never claim host
rollback or automatic replay. After the commit, guarded add
names the host agent through the same `name_bound_agent` as ordinary add, with the
host handle built from the drivers it read once. Guarded
add and discovery bypass optional caller learning, workspace capture and hook
delivery. They install and launch nothing.

`tmt ls --detected` runs the same non-printing scan (`discovery_command::observe`,
which `tmt discover` prints) after the member listing has closed storage, with
its own read-only approval read; the rest of `ls` is unchanged. Only with the
flag, the listing reads `binding_entries()` once after reconciliation and before
its filters, and the scan hides each candidate whose exact (host, socket, pane
ID) a stored binding holds. The key is never a name, target or title, so a
detected row never links to an identity and an Unknown member still hides its
pane ([list detected panes](../../../../contracts/identity-status-v1.md#list-detected-panes)).

## Binding evidence

- Binding publication reserves one identity and target pane with a publisher
  PID/start token and a 10-second lease. The future binding has no active row
  until activation; a move keeps its old binding active until then. A live or
  unverified reservation refuses a competing bind; dead or expired reservations
  are reclaimable. Host compare-and-swap accepts only the captured empty marker,
  exact stale binding ID, or this binding's own ID. An orphan marker is reclaimable
  only when no active binding or live or unverified reservation owns its ID, whichever
  process wrote it: a pane respawned in place keeps its marker but not its process.
  The mark of a member this store does not know is no orphan while the process it names runs
  in the pane; only `name` run in that pane, or a member recorded there, may replace it.
  A missing or foreign marker on the recorded, still running pane keeps the binding: the member
  is listed `unknown` with `conflict`, and is not bound in another pane until it is settled.
  Publication and verification run without a SQLite writer; conditional activation or
  compensation never retires a committed identity or replays an uncertain effect.
  A detached publisher conditionally clears only its own marker. External drivers
  and older built-in supervisors without compare-and-swap capability have the
  weaker verification guarantee described in the [driver contract](../../../../contracts/driver-protocol-v1.md#publish-and-clear).
  An explicit `add` or `this` may replace a pre-UUID tmux identity marker only
  by comparing its exact observed bytes; launch, hook and other automatic paths
  refuse it as unverified.

- Presence reads (`whoami`, named/current-name presence and ordinary listing) capture
  identity/binding records, perform host observations outside SQLite's immediate
  writer transaction, then compare the full records again before reconciliation.
  Changed records are Unknown unless ownership evidence still agrees with the
  current binding; they cannot authorize detachment or retirement.
  Caller-pane reads capture candidates for the caller host and pane, then select
  the observed server before reconciliation; matching unchanged stale records
  still reconcile. Mutating marker operations retain their own coordination
  transactions. Unbind, removal and failed-auto cleanup recheck the captured
  row and conflicting reservations. Removal also accepts the exact exit transition
  of the same launch after proving the child gone. Atomic exact-ID clears follow
  detach or retirement;
  hosts without conditional clear hold a pane reservation during their best-effort
  clear, then detach or retire. Failed clears leave reclaimable markers; the driver
  contract describes the weaker lease-expiry guarantee. Auto-name
  observes its host outside the writer and rechecks the row and provenance before
  rename or promotion.
- The pane marker (`@tmt.agent`) proves ownership by identity, binding, server and
  pane-process IDs alone; its name may lag the stored name and readers resolve by ID.
  `binding` owns name-based rename and UUID/exact-name CAS in one immediate transaction; the post-commit
  refresh rewrites the marker only while it is still this binding's. Read paths (`ls`, `talk`)
  never write it.
- `bindings.pane_incarnation` holds the `ProcessIncarnation` start token core observed for the
  pane shell at creation, never text from a host. A known recorded value that differs from a
  known observed one is `EndpointLost`; NULL or a failed observation is unknown. Read paths do
  not observe (one macOS `ps` costs about 110 ms).
- `ProcessIncarnation` (PID plus core's start token, `ps-v1` UTC seconds; on Linux boot seconds
  plus clock ticks) compares runtimes, launch owners, notification waiters and external host
  servers. Native reads (macOS `sys.ReadProcessStarts`, the `sysctl KERN_PROC_PID` record ps
  reads, which also covers root's processes and PID 1 (#7372); Linux `/proc/<pid>/stat`) fall back
  to bounded `ps` for the whole batch when any one fails. Vanished, zombie, exiting (`ps` flag
  `E`), reaped (`X`) or changed start is ended; stopped, traced or inconclusive is unknown and
  never permits legacy unobserved delivery. For a wrapper-launched runtime a surviving child also
  needs a live matching launch owner, else the runtime is unknown (child death is still ended).
  Owner fields take part in the same full-observation compare-and-set.
- Two native Linux reads compare by the kernel's start ticks (`sys.ProcessStart.SameStart` and
  `StartedAfter`, `runtime.Incarnation.Same`), so a wall-clock step between them neither ends a
  live process nor hides a reused PID or a parent younger than its child. `Incarnation` has no
  `==` for that reason. Ticks never leave the process. A stored, sent or `ps`-read token is still
  derived from the wall clock: after a step that moves its second, a live process no longer matches
  a token recorded before the step and reads as replaced, and a reused PID can match one if the step
  equals the difference of the two starts. A check that repeats against a stored token keeps the
  live read after its first match. macOS stores the start once and has no such limit.
- `go/internal/sys` owns the process system calls. `go/internal/archtest` checks
  its import boundary and limits unsafe code to `sys` and `sqliteopen`.
- `whoami --context` reads SQLite read-only in one transaction and still needs fresh driver
  evidence. It never creates, migrates, refreshes timestamps, acknowledges or cleans up, bounds
  output to 4 KiB (keeping counts and inspect commands), and carries no request IDs, bodies,
  receipts or notebook text. Ambiguous or failed evidence renders nothing; only a verified empty
  pane gets the unbound hint.
- Caller identification asks the runtime driver's `identify_caller` first. A shared Codex
  app-server's inherited pane is not evidence of the invoking conversation: a positively observed
  app-server rejects implicit attribution before any effect, including an optional sender,
  with the driver's reason and restart fix. Other ambiguous runtimes keep the generic optional
  anonymous-sender notice. An unavailable probe fails closed only with a thread
  marker present. A thread ID is a hint, never an identity source.
- Ordinary CLI commands may remember a direct provider conversation after flushing
  their own output. Matching remembered coordinates skip host/provider work only when a
  Running binding already observes that session. Changed coordinates use a supervised 500 ms observation: verified native
  pane/binding, provider ancestry and incarnation, then the existing starting-hook
  proposal and full binding/preferences fence. Failure never changes the command
  result; no timer, daemon, setup hook or provider settings write is needed.
  `TMT_CALLER_SESSION_DEBUG=1` opts into one stderr diagnostic naming the refusing
  layer, without paths, IDs, provider output or content. A provider hook that ran
  out of its own fixed 2 s budget prints the same fallback line as a refusal; with
  `TMT_HOOK_DEBUG=1` it first prints `tmt: hook budget spent.`, which test fixtures
  use to rerun such a run (at most three in all) instead of reading a slow host as
  a result. Running out of the 500 ms is
  the `budget` layer wherever it is noticed, including a hook-storage writer wait that
  ran out (refused at open, or SQLite's plain BUSY once the whole allowance has passed);
  lock contention, LOCKED and any other storage failure stay `storage`. The stored
  session is the outcome of an attempt: a worker that recorded it is admitted however
  it ends (a fault closing the database, or the 500 ms passing before its exit is
  reaped), so it leaves no refusal hint behind.
- `TMT_NPM_LAUNCH_DEBUG=1` reports a Codex npm foreground-proof refusal on
  stderr with the refusing step, classified process name, executable and argv
  evidence, and remaining time. It does not print raw argv, paths or provider
  content. The default and successful foreground proof emit no such line.
  Use `TMT_HOOK_DEBUG=1` separately to distinguish hook budget exhaustion from
  other lifecycle context failures.
- A storage-only pane-locator precheck suppresses discovery without an active
  binding. For an external caller without a pane-ID locator (Herdr's variables
  hold a target): when its variables name exactly one approved external host and
  no tmux, the precheck only checks that the host has a stored binding of a
  non-retired identity, and the worker resolves the pane through the driver. So
  a caller in an unbound pane on that host can start one refused attempt. tmux
  variables beside exactly one approved external host's (nested) run the worker
  when the tmux pane (read through the tmux locator alone) or that host has such a
  binding: either pane can own the caller, and only the worker's nested proof tells
  which. So a nested caller that neither binding is for can also start a refused
  attempt. The approvals are read once, after the remembered-session shortcut,
  through the normal approval owner, which may resolve or adopt a first-party
  companion; the precheck itself runs no host driver operation.
  Private `caller-session-refusals.json` keeps at most 32 refusal hints
  for 10 minutes, never one for `budget`: the next command tries again. Hits do
  no optional host/provider work and never extend expiry.
  Keys include harness/session, binding, pane PID/incarnation and server locator;
  Claude adds `CLAUDE_PID`. Missing Codex PID uses the stored pane partition. An
  external caller's key has the host and a SHA-256 digest of the host's declared
  caller variables (raw bytes, set or not) and its binding IDs, with no raw value.
  A bind, unbind or rebind on that host changes it; a rename does not. A nested
  caller's key holds both sides: the tmux pane's binding fields when it is bound,
  and a digest with its own tag over the external host's coordinates and the raw
  `TMUX` and `TMUX_PANE` (set or not). It is never the tmux binding alone.
  Changed coordinates or expiry re-run native admission. Hints are best effort:
  eviction, a lost concurrent write or an unwritable file runs admission again.
  Neither env locators nor cache contents grant authority; corrupt/missing cache
  is a miss.
- Claude's documented `CLAUDE_CODE_SESSION_ID` and `CLAUDE_PID` locate the main
  resumable session (including same-process subagents). The PID must equal the
  natively verified provider incarnation; nested providers are refused, as in an
  independent provider hook (below). No Claude
  transcript or session file is read. Codex's `CODEX_THREAD_ID`, `state_5.sqlite`
  index and rollout metadata are implementation evidence, not a documented
  compatibility interface. The driver reads the exact thread with a read-only,
  no-wait parameterized query after checking the shape of the columns it reads
  (other, additive columns are ignored), then only the bounded first
  `session_meta` header under `CODEX_HOME/sessions`; root ID, CLI/exec source and
  absence of a parent (the header's `parent_thread_id`, and Codex 0.165's
  `attached_thread_parent_id` when the column exists) must agree. Missing/held storage, absent
  WAL shared memory, changed env/index/header shapes or subagent metadata leave
  the session unrecorded, without repair or scanning. Verified direct Codex
  discovery uses the admitted resume transition when its main thread changes
  inside the same live process; hooks retain their reported transition. Fixtures and recorded
  provider versions live in `go/internal/cli/testdata/runtime/README.md`.
  `sqlite_home` in `CODEX_HOME/config.toml` precedes `CODEX_SQLITE_HOME` and the
  default `CODEX_HOME`. Unsupported relative config paths, profile configuration
  and CLI config/profile overrides refuse rather than guess across homes.
- `focus` needs present evidence but no running agent and switches only the invoker's own
  client (never a bare "current client"); it sends no input. Its target may be a name,
  pane or canonical lowercase UUIDv4. Focus and capture-only check treat a UUID as an
  identity before name/pane parsing: a missing, retired or inactive UUID refuses without
  falling back to a UUID-shaped name. UUID and name lookup select the recorded recipient
  host/server and reuse strict binding/incarnation verification. Tmux focus still
  requires the invoker's client on that server; external drivers own their views.
- `identity_context` owns the shared expected-name/retirement guard for identity show
  and capture-only check. Check's optional `--expect-name` requires a canonical UUIDv4
  and `--capture-only`; it rechecks the pin after presence reconciliation and refuses
  before host capture. Ordinary check keeps name/pane routing; capture-only never flushes
  Digest. Capture limits, result shape and host wire operations stay unchanged.
- Named delivery and diagnostics select the stored UUID and recorded server before
  the existing current-presence reconciliation. Preparation refreshes that same
  endpoint again; no ambient-host fallback, new approval or listing authority is added.
- Presence reads acquire host evidence outside the database writer lock and recheck their captured records before reconciliation. Changed records never authorize retirement or detachment; unchanged records retain conclusive stale binding cleanup.

## Sessions and driver state

- Session preferences (harness, session ID, resume mode, channel choice) belong to the identity;
  runtime observations belong to the binding row, which resets to unknown when replaced and
  survives an idempotent bind. Retiring an identity clears its remembered session and driver
  state in the same transaction. No session ID or running observation grants ownership.
- Resume coordinates pair session ID, harness and driver-owned mode (Claude `default`, Codex
  `shared`/`embedded`, Antigravity `default`); provider hooks must record the same tokens.
- A resume, `--move` and `--driver` resolve their operand once through `Storage::resolve_identity`
  (an active UUID wins over a UUID-shaped name; an unknown or retired UUID is `NAME_NOT_FOUND`
  before any stop, handoff or launch), then work on that identity by id: the launch binds with
  `bind_existing_identity`, which never looks the name up again, so a rename cannot retarget it.
- Driver state is an opaque versioned document of at most 1 KiB that core stores and never
  parses. `RuntimeLifecycle::reads_state` names readable versions and
  `RuntimeRegistry::reconcile` drops what no registered driver can read. It holds resume
  essentials only (model, opt-in usage, activity, consumption, last observed model), never
  transcript content, arguments or secrets. Bounded launch settings use separate metadata.
  Claude and Codex share `runtime::driver_state` (v1 model, v2 usage, v3 activity, v4
  consumption, v5 last observed model; a document without a newer field stays byte for
  byte). Under the 1 KiB bound the newest optional evidence goes first: the observed model,
  then the consumption extras. After that eviction the document takes its legacy version.
- **Downgrade.** Each reader is strict: an unknown key, version or value makes the whole
  document unreadable. An older binary's hook then writes a fresh document over it, and the
  model, usage, consumption and observed model are silently lost. Only a `tmt run` resume
  reconciles an unreadable version and prints the discard. So a v5 document is a
  compatibility risk for older binaries while an observed model is stored.
- The resume model comes only from a starting hook's `model` field; resume replays it only
  when readable and a safe single argv value. Turn events never change it.
- The last observed model (`resume.observedModel`) is the model that an admitted event
  reported:
  - Codex `UserPromptSubmit`, `Stop` and main-agent `Interrupt` carry it. The decoder returns
    it with the event as one `hook_protocol::ActivityObservation`, and `after_activity` stores
    it only when `Activity::observe` admits the transition, inside the same commit CAS. A
    rejected event keeps it. An admitted event without a valid model keeps it, with its time.
    Usage-only observations neither set nor clear it.
  - A subagent-marked payload (`agent_id` or `agent_type`, an explicit `null` included) never
    supplies it, and its activity decoding is unchanged. A malformed model is no model, never
    a rejected event. Claude turn events carry none.
  - SessionStart is the explicit exception to the admitted-activity rule. A start of either
    provider sets it from its own valid reported model, and clears it otherwise. The kept
    resume model is not evidence, and caller discovery clears it. A compaction start also keeps
    the stored activity (a provider compacts inside a running turn, and the turn's end must
    still find its start, #5268). Verified managed starts preserve later activity in their
    incarnation. Initial Claude/Pi readiness and the Codex/agy Unknown boundary belong to
    [initial activity](../../../../contracts/identity-status-v1.md#initial-activity-of-managed-launches).
- One identity has one current binding/runtime and one exact resume record per driver.
  `SessionPreferences::retained` holds inactive records and their own channel choice;
  selecting a driver does not assert liveness. Storage schema 62 keeps inactive records in
  `identity_resume_records`, in the same transaction/fence as current preferences.
  Retirement clears both. A switch archives only an exactly associated launch preset
  under `resume.driver.<harness>`; another driver's settings never apply.
  [Driver switching](../../../../contracts/driver-protocol-v1.md#built-in-driver-switch)
  owns handoff, stop and caller-pane launch behavior, and the fresh start (`resume --new`):
  its handoff, replayed launch preset, and why a failed start keeps the remembered record.
- An independent provider hook, attributed by pane ancestry, records only the pane's main
  provider: the nearest provider process above the hook with no built-in provider above it up
  to the verified pane. The pane process itself may be that provider after a shell exec.
  - A nested provider's hook is refused before any context publication or session write, and
    a row that already holds its key does not change. Examples are a daemon-hosted Claude
    worker, and a provider started from another provider's tool shell, Claude and Codex in any
    order.
  - The walk reads one `ps` snapshot: only the chain's PIDs (`ps -p`) when native parent reads
    find them, else the whole table; names and links come from `ps` either way. Each row it visits (the hook, its ancestors, the
    provider and the pane) must be present, well formed and the only row for its PID, or the
    hook is refused. A bad or repeated row of a process off the walk does not refuse; a line
    that does not start with a PID does. Replacement discovery keeps the strict rule: it
    proves that one runtime is the only one, so any bad or repeated row refuses it.
  - When Claude sets `CLAUDE_PID`, it must equal the main provider's PID. A present value that
    is not a nonzero `u32`, or is not UTF-8, refuses. Without it (an older Claude), the main
    provider is admitted as before.
  - A verified main start may replace a distinct, still-live recorded runtime only when one
    process snapshot proves both the incoming main provider and the recorded incarnation's
    non-main placement. The old launch owner must be absent or conclusively gone; shared
    hosts and uncertain evidence refuse. The existing full binding/preferences CAS commits
    the replacement, without declaring the old process dead or changing the pane identity.
  - A provider started by hand in the pane a finished `tmt run` left is a start on that
    binding: once the launch's process is gone, or alive after its recorded end, the new
    process is admitted with its own transition and the same CAS drops the launch owner.
  - If caller-pane proof fails and `CLAUDE_JOB_DIR` is present, Claude supplies an explanatory
    stderr hint to stop the background agent and resume its session in the pane. The variable
    selects a hint only: it grants no caller, binding, or delivery authority.
  - A hook on a shared runtime host keeps its own rule: the exact stored provider session or
    verified binding, and the host's runtime PID, attribute it, not pane ancestry.
  - Known limit: a continuation that a Claude daemon hosts is not recorded for the pane. To
    record that work, run it as a managed foreground `tmt run`.
- A resume launch marks the exact session pending before the child starts. Exit settlement
  requires the original binding ID, launch owner, child incarnation and provider session;
  a superseded wrapper cannot clear or stale a newer launch. Within that fence the session
  goes stale only if still pending, the exit was non-zero and not 128+n, and the TMT
  SessionStart hook was installed at launch; otherwise only the mark clears. `resume` never
  falls back to a fresh start. Ordinary resume checks the original recorded agent before
  binding reconciliation: live or stopped evidence names the old pane and the command that goes to it
  from the caller; unknown evidence refuses with a look-at-the-pane next step.
  Only conclusive exit or a different native process incarnation permits continuing.
  Every resume of a remembered session, `--driver` and `--move` too, also checks the processes that
  no binding names: the one of the session's last hook, and the one that a removed binding recorded
  (metadata `resume.detached`, for each session that the member can still resume).
  Fresh launches keep their existing degraded-evidence policy.
- Before an exact resume without `--retry` or `--move`, the session's first-party driver probes
  for its transcript by exact UUID only (`runtime::session_presence`): Claude
  `projects/*/<uuid>.jsonl`, Codex `sessions/YYYY/MM/DD/rollout-*-<uuid>.jsonl`. It lists
  directories without following symlinks, admits a file only through the `runtime::transcript`
  boundary, and reads no content; 16,384 entries, and 500 ms checked between entries. `Missing`
  (the whole tree was read, no file names the session) refuses with `RESUME_UNAVAILABLE` and
  `error.reason: session_missing`; a named file whose open is denied, a symlink or not regular
  is `session_unreadable`. Any doubt is `Unknown` and resumes as before: no tree, a linked or
  unlistable directory, the deadline, the bound, another open error, a file that opens but
  fails the transcript boundary, a non-UUID ID, a community driver, or a Codex match in its flat
  `archived_sessions` (Codex can unarchive a thread). A move is not probed: its agent runs, and
  its transcript may not be written yet. A resume that replays a launch preset is probed only
  when the preset's executable is one of the driver's registered executables, matched by file
  name; a wrapper may set its own `CLAUDE_CONFIG_DIR` or `CODEX_HOME`, so its session is
  `Unknown`. A wrapper installed under the driver's own name (for example `~/bin/claude`) is
  still probed, so set the same variable for the resume when its sessions live elsewhere. The preset's
  environment keys cannot change the config root; its isolated profile name does, and the probe
  then reads that profile. The probe marks, forgets and launches nothing; `--retry`
  skips it. Only the missing refusal names `tmt resume --new -- <name>`, which skips the probe.
  A stale mark, left by a start that failed, refuses nothing: resume tries the session again.
  Messages never name `--retry`, `--move` or `--forget`. Read `error.reason` with
  `error.code`: a runtime refusal keeps its own reason vocabulary.
- Explicit `tmt stop` and `identity.stop` share binding and private-main proof with
  move. With tmux or the built-in host and a provider quit command, recheck the
  exact foreground process before each quit key (on the built-in host the
  supervisor's `StopKey` control makes the foreground check and types the key).
  Hosts without verified quit input start at TERM.
  Wait for exit outside the writer. After a 10-second quit or TERM allowance,
  recheck the binding and process before the next action. Send TERM and KILL at
  most once each to the recorded incarnation. Only conclusive exit succeeds.
  `proveAgent` is the one recheck: the binding, terminal, process with its start and
  launcher have to be the same, never the activity or conversation that the agent's
  hooks write meanwhile. A program without a conversation is proven by its live
  launcher; a suspended agent gets TERM, a continue, and TERM once more after 1 s. Do not add another comparison.
  On the built-in host, stop answers only after the supervisor reports the program ended
  (bounded at 3 s), so a remove right after it reads a settled terminal.
  See the [stop contract](../../../../contracts/extension-api.md#verified-stop-and-identity-remove).
- Explicit `resume <name> --move` preflights the exact session and caller destination before
  stopping anything. The lifecycle driver proves the captured process is its private main
  agent under the old pane; a pane process, nested agent or shared Codex server refuses.
  The process adapter rechecks PID/start immediately before one TERM, with three seconds
  for exit confirmation and no force or signal retry. The binding writer holds only
  the bounded pre-signal probes and TERM fence, preventing a concurrent resume or
  rebind between proof and signal. It is never held across the 30-second handoff,
  exit wait or new launch. Stop failure leaves binding/preferences unchanged.
  After exit, re-read final hook state and fence binding, owner, session and launch choices.
  Pure `binding::move_identity` admits a concurrent Ended settlement only for that same
  attachment, process/session key and launch owner; all other captured fields and preferences
  remain fenced. It shares `bind_selected`, preserving identity lifetime and preferences;
  host publication failures remain partial. The source is probed through its own host, so any
  pair of hosts works. After activation the source host's marker is cleared, best effort, and a
  built-in terminal ends unless a person's shell runs in it. A plain `resume` of a member whose
  recorded agent is alive refuses with `ALREADY_RUNNING`; suspended or unconfirmed evidence
  stays `RUNTIME_CONFLICT`. A post-stop refusal states that the old agent
  stopped and offers ordinary resume in the caller pane. Existing foreground resume owns
  the new child. It does not roll back a delivered signal or silently start fresh.
- Observation writes compare the complete expected observation inside the binding transaction,
  so a late update for a superseded conversation cannot win. Admission needs fresh live
  evidence; inconclusive admission keeps the previous observation, known-ended included. Clear
  and in-process resume are nonterminal; end/compact must match the exact current key. One
  exception: `tmt run` admits its process before the provider names the conversation, so in that
  same Running process with its launch owner the first resumed or compacted start (Claude; embedded
  Codex: compacted) names the unnamed key. An ownerless unnamed key, such as a replacement
  process, waits for its own startup start.
  Provider end retains that key and launch owner in Unknown until a fresh start;
  delayed launch admission may attach its verified owner without reviving that exact key;
  the same live incarnation can then turn over its session through a fresh provider start. Only conclusive
  process loss/owned-child exit yields runtime Ended. Delivery probes can report
  Running after provider end (including legacy Ended) only for an exact live process
  under the verified pane and an exact live launch owner when recorded, without
  rewriting storage; shared servers outside that ancestry remain unverified.
- <a id="codex-session-start-sources"></a>Codex SessionStart sources (as of Codex 0.165):
  `startup`, `resume`, `clear`, `compact` and `fork` decode to started, resumed, cleared,
  compacted and forked. Any other source decodes to nothing and records
  `refused:lifecycle:SessionStart`. A fork is a new thread, never a resume. It is admitted like
  a fresh start, so it names an unnamed `tmt run` launch and keeps the launch owner: a plain
  `codex resume P` records no expected thread, and choosing Fork before P starts binds the fork.
  Once the process holds a named thread, a fork is refused with `admission_refused`; the
  remembered thread stays, and the binding reads `unbound`. A resume would instead replace that
  thread in place. Shared mode keeps its exact stored-thread rule.
- Adopting a new provider session through SessionStart completes only the existing binding, using host-neutral
  pane/process evidence, the recorded driver (or none), and a conclusively ended old
  session or process. Nested, shared, pane-process and unknown evidence refuse.
  Existing exact-session shared-host hooks keep their attribution rule above.
- A SessionStart in a verified, unmarked pane with no binding first binds the one saved,
  unretired identity whose remembered session for that harness is the hook's session
  (`Storage::context_by_remembered_session`; none, several, a temporary or retired identity or
  another harness select nobody). It binds through `bind_existing_identity`, so an identity
  active anywhere else is never taken over, then continues as any bound start: the adoption
  above decides the session key, and a refusal is the stored `start_refusal` on a pane that
  stays bound with no key, as after `tmt this`. Nested and shared providers are refused before
  the lookup. Every other outcome is the unbound hint.
  A bounded `BindingSessionState::start_refusal` records that refusal without changing
  admission or preferences; the binding/session/preferences CAS fences it. An admitted
  start clears it atomically; a replacement binding or retirement removes it. The
  nullable `session.unbound`, `session.startRefusal` reason and message-state reason are
  stored projections, never read-time process probes; missing activity alone is not a
  refusal. Named and full listings share the session projection. A verified private
  provider’s first prompt or non-interrupted Stop can admit the first session on an
  already-bound pane only if its binding session is entirely unobserved and preferences
  contain no remembered or retained session. The full binding/preferences CAS preserves incumbents
  and never revives ended sessions; shared and unverified callers remain excluded.
- Explicit `this`/`name`/`add` attempts exact caller-session completion after its bind
  commits, using the synchronous hook admission allowance; optional post-output
  discovery keeps its separate 500 ms allowance. Its target binding is fenced before discovery can write, so a command
  issued elsewhere cannot lend the target its invoker's session. Without verifiable
  target coordinates the binding remains committed and a warning supplies the next
  step. It never guesses a session from cwd, titles, recency or a transcript scan.
- The channel choice (nullable) is recorded after an admitted fresh launch or explicit resume
  flag; null keeps the driver default; flagless resume does not rewrite it.
- Codex's lifecycle recognizes the selected `@openai/codex` npm entry point and
  proves its unique immediate native child, including exact native, Node launcher and
  original launch-owner incarnations and parent edges. It shares the foreground's
  existing three-second observation deadline. An `env` or exact selected shim process
  name can be pending within that deadline when the launcher incarnation, interpreter
  argv and interpreter executable agree. A transition observed across separate reads
  requires a fresh Node process name and the original native-child proof before admission.
  The native incarnation owns session/channel evidence,
  while the original child handle owns signals, terminal control, wait and exit status.
  Launcher exit alone never ends a separately selected native foreground: exit/resume
  settlement first observes that exact native incarnation outside the writer, then
  retains the existing binding/key/launch-owner fences. Live or uncertain native
  evidence preserves its state and channel enrollment.
- `session_learning` coordinates the managed launch's single early SessionStart with
  `run_command::admission`; `launch_observations` holds the intent and pending event
  in one binding-owned row. A provider launch without a confirmed native owner
  refuses before spawn or resume-pending (`RUNTIME_CONFLICT`); non-provider
  commands keep their existing behavior. The session and pending consumption commit together,
  before optional context work. Its preference fingerprint fences concurrent edits;
  it grants no authority. End cannot resurrect the pending key. Retention, fixed
  diagnostics and stored-only recovery projections have one owner in the
  [session binding contract](../../../../contracts/identity-status-v1.md#managed-launch-session-learning).
  An exact bound Stop without an admitted activity start records
  `stopped:turn:Stop:no_admitted_start` on that row, without retaining its final or
  settling inputs. It stays visible through hook success with no unbound-session
  claim; later hook stages follow the existing clearing rules and preserve Digest's diagnostic priority.
- Activity comes from TMT's own UserPromptSubmit/Stop hooks (Claude runs them synchronously;
  ordering relies on that provider contract) and, for Codex, its first-party turn ID.
  A Codex `Interrupt` with its turn ID also ends that turn as idle, through the same turn-end
  fences; it is activity only (no usage, consumption source or response is read), and one
  without a valid turn ID or with `agent_id`/`agent_type` is not decoded as activity (its
  turn-end routing stays silent and writes no activity). Claude has no interrupt
  hook, so an interrupted Claude turn keeps its last activity until its next event.
  Claude's exact Notification(permission_prompt) records waiting; PostToolUse and
  PostToolUseFailure clear it only within an admitted active main turn. Manual denial
  has no installed clear event, so it stays waiting until the next admitted event,
  never a timer. Codex waiting is not reported. The public
  [activity contract](../../../../contracts/extension-api.md) owns these support limits.
  `binding::session::activity` owns the transitions; SessionStart resets activity (a compaction keeps it), duplicates
  never renew timestamps. A verified uncorrelated prompt starts a new turn even if the previous
  activity is still Working; it is not a replay of a correlated turn ID. A Stop with
  `stop_hook_active` is `ContinuationEnded`, admitted after idle once per later instant.
  Timestamps are accepted observation times, and `ended` needs a
  conclusive process observation.
- Competing executable claims resolve by descending priority, then harness ID. Explicit launches
  select supplied argv verbatim; driver-owned session settings and final foreground policy compose afterward. Bare
  relaunch resolves the registered executable with no arguments. Exact resume instead uses
  the associated `resume.launch` metadata preset: exact executable, driver-extracted model
  and effort, the isolated profile name, and only `CLAUDE_AUTOCOMPACT_PCT_OVERRIDE`/`CLAUDE_MINI_PCT`. It never stores
  full argv. A starting admitted hook associates the preset with its exact launch owner and
  provider session; unassociated presets cannot replace a driver executable. The resume
  model that a starting hook reported (`resume.model`, not `resume.observedModel`) wins over
  launch settings; explicit resume model/effort and present env
  values (including empty env) win. Conditional metadata updates fence replacement and clear.
  `resume --show` inspects the record; `--forget-launch` clears it without forgetting the
  session. Unnamed resume uses the shared verified caller selector, never a sole-name fallback.
- Provider end leaves readiness Unknown until fresh start; only proven process loss ends the incarnation. Claude approval notifications set waiting; only admitted events clear it, never a timer.

## Consumption and context usage

- Usage, consumption and [recent final responses](../../../../contracts/extension-api.md#recent-agent-responses) share the consented `tmt setup` plan; the TMT `Stop` entry is installed
  by every setup and carries the agent's answers, while usage and consumption need the setup record not to say
  `usage: false` (`setup::usage_consented`; `--no-usage` records that choice and keeps the entry; an unreadable
  record counts as an opt-out). Legacy records keep the installed state, new installs default on.
- Drivers read only their own provider's transcript (`runtime::transcript`): a regular `.jsonl`
  under the driver's tree, opened without following a final symlink and without blocking, with
  tail reads bounded to one MiB. Unusable usage writes nothing for that value.
- Consumption counts accepted completed-request provider token units (cached input is a subset
  of input), not cost or throughput. A baseline starts at EOF with zero counters, including a bounded initial source containing only valid foreign records (Agy index-0 user input); invalid or clipped unprovable evidence is not a complete zero. Cursor loss,
  shrink, replacement, limit exhaustion or invalid records start a new epoch at EOF with
  `gap=true, complete=false`; history is never recounted and a partial last line waits for its
  newline. A compaction keeps the counter; any other start begins a new baseline. After a gap, a
  caught-up read (Claude, agy or Codex: the source unchanged and its last line complete) is a
  complete zero observation, so an idle agent is observed; an unchanged complete read writes
  nothing. Claude counts each contiguous `message.id` group once keeping only hashed IDs,
  device, inode and offset; Codex baselines at cumulative totals and an invalid newest
  `token_count` is unavailable. Optional `cacheWriteTokens` stays a subset of unchanged input
  totals; missing fields are unknown. `modelId`/`deltaByModel` read completed-request/turn model
  evidence (Claude `message.model`, Codex `turn_context.model`), separately from the
  starting-hook resume model. Agy uses an explicit completed-response model, or, only when omitted, the model actually reported by an admitted hook in the current state. A start without a model clears that observation even if its resume setting survives; a later idle phase does not erase it. The fallback never attributes absorbed initial history. Deltas group at most four models per sequence, compacted
  only inside the existing opaque cursor; size/evidence loss omits attribution before
  evicting legacy counters. A Codex `token_count` line also supplies optional `rateLimits`
  ([contract](../../../../contracts/extension-api.md#consumption-history)) from that same
  line, with its own timestamp; an invalid object is dropped whole without affecting
  the counters, and it is omitted before attribution when the opaque bound is exceeded.
  Claude's driver separately reads selected fields from its own config root's usage
  cache, with same-file account equality and the original fetch time. It never
  refreshes the cache, reads credentials or changes provider configuration. The
  [allowance contract](../../../../contracts/extension-api.md#consumption-history)
  owns age, reset expiry and unavailable-window semantics, and the `account {key,label}`
  that names the root's account (#5274). `RateAccount::derive` hashes the provider and the
  account id and labels it with the root's name. The remembered state is capped at 1024 bytes
  (real Claude seats use 955-1006), so it never holds the account and the pushed store stays
  keyed by the raw id (each pushed entry also records the account `{key,label}` for the account
  view of `consumption.limits`, #5418, and `allowance::read` strips it): `RuntimeLifecycle::sampled_consumption` (Claude: `allowance::rate_account`)
  attaches it to the readings the hook and the sampler record into history, and
  `Storage::sampled_rate_account` lets `ls`/`identity show` overlay the newest sample's account
  on `resume.consumption.rateLimits` for the same driver, session and provider. History
  continuity ignores the account: gaining or losing it is not a new reading.
  The same line's `credits` (balance text, never arithmetic) and the newest
  `thread_settings_applied` `service_tier` in the attribution tail are read the same way:
  each is dropped whole when invalid, absent tier means unknown (never `default`), and
  both go before `rateLimits` under the opaque bound.
  An identity that reports nothing carries a `cause` in `consumption.history`, from its binding
  row alone: `no_binding` (offline), `no_agent` (a shell, plain tmux or Herdr pane, or an agent
  session never admitted), `no_sampler` (admitted but launched outside `tmt run`/`resume`, so only
  Stop collects) or `not_sampled` (admitted and owned, but the usage hook is missing or unconsented,
  the wrapper predates sampling, or the seat is new). Relaunching through `tmt run`/`resume`
  fixes the last two; a shell has no agent to fix.
  History stores additive cache-write and `byModel` evidence
  in the existing buckets, coalesces every model change, and leaves unknown mixed portions
  unattributed: rows sum to at most the bucket, and a fifth model drops the split
  built so far. It also stores `byDriver`: every counted delta is between two reads
  of one driver, so `record_sample` writes that driver's share. Neither is backfilled.
  `after_observation`, which all drivers use, keeps the `observedAtMs` of a context reading
  whose tokens and window did not change (#5019), so an idle agent's stored state repeats
  between sampler ticks and moves no cursor.
  A Codex seat also counts the sessions its session started (#3828,
  Core's consumption rollup): the sampler is a fresh process each tick and the driver
  state is 1 KiB, so the per-rollout cursors live in `consumption_family` and
  `consumption_family_files` (schema 58) and commit in the same transaction as the sample.
  Placement reads each new rollout's first line (the session header, up to 64 KiB, which also
  carries its working directory) for `id` and `parent_thread_id` only and keeps nothing else;
  token counters are read only for rollouts whose chain ends at the bound session. It scans the
  day directories from the scan position with a bounded number of headers and reads per tick, and baselines
  what existed at the first scan; the state carries only the summed contribution, which a
  hook-driven read keeps unchanged. `Stored::after` is the test stand-in for the commit.
  The Claude scan gets half the hook's remaining deadline and keeps validated counts
  with `complete=false` on expiry; the hook supervisor stays the hard time authority.
- The Go run command ticks the foreground wait every five seconds into
  `consumption_sample_command`, one supervised two-second worker that revalidates the full
  binding, session, process incarnations, pane evidence and owned Stop hook, closes SQLite before
  reading and commits against the captured snapshot. It never infers activity. It reads the pane
  on the binding's recorded server, through the approved driver on an external host. An
  unapproved driver, or a recorded server incarnation that is missing or replaced, gives no
  consumption observation. The worker leads its own process group, so its failure abort ends
  only the worker and its supervised probes, never the foreground.
  The foreground E2E fixture opts into `TMT_SAMPLE_DEBUG=1` and captures the pane on failure.
  The trace reports wait admission and the first four ticks with fixed outcomes. The read-only
  source row confirms which counter advanced. No transcript or provider data enters the trace.
- `storage::consumption_history` keeps five-second buckets for two hours (at most 1,440 closed
  plus one open per identity), stores no transcript content or absolute path, and commits cursor,
  counter and history in one transaction. The same transaction folds every accepted read into
  `consumption_tier5m`, a 32-day rollup of five-minute buckets that serves windows above an
  hour. One `Bucket::absorb` rule feeds both tiers, so a rollup bucket is the sum of its fine
  buckets; it keeps no per-read observation and only the rate limits and credits observed inside
  the bucket plus the service tier of its newest token-moving read.
  Writes prune the identity's expired rollup rows and a few of anyone's, so a retired identity
  ages out too; there is no row cap, and no backfill before the migration. A history read keeps one snapshot and reads each
  identity's entire retained range, even for a shorter display window: older rows still determine
  availability, the latest watermark and corruption refusal. Ordered rows are shared by all
  requested windows; disjoint output buckets consume them once per window. Public bounds:
  [extension API](../../../../contracts/extension-api.md#consumption-history).

## Hooks, setup and uninstall

- The observation hook entrypoint (`__hook`) always exits zero with no permission output and supervises one
  worker under the two-second budget (provider settings allow three; Codex channel hooks use
  `RuntimeLifecycle::hook_work_duration`). The remaining budget reaches the worker as a typed
  hidden argument and reaches `turn_state`. A failed worker kills its own group; the supervisor
  owns deadline termination. Hooks open only existing compatible Core storage with a short lock wait,
  never migrate, and on failure emit no context and a fixed stderr notice (plus a
  fixed diagnostic-save failure notice if applicable). Managed-launch diagnostics
  reserve 200 ms within that same budget, never beyond it. A hook
  supplies observation only: the binding must match fresh server/pane/marker evidence and
  payload session IDs never create bindings or move identities. `verified_caller` gets the
  caller's host from `Host::for_verified_caller` (the one host its locators name, or a nested
  tmux and external caller's owner on one pinned ancestry, with approved drivers and recorded
  server IDs; two external hosts refuse; [rule](hosts-drivers.md)), so an external
  caller it cannot verify is that failure line, not a silent success; a turn end stays
  silent. External caller discovery and server-incarnation verification use the earlier of
  the hook's absolute deadline and each operation's existing cap.
  Hook storage opens wait at most 500 ms. Each open checks the migration history, so
  learning, staging and admitting an Agy event share one open store. Verified managed Claude SessionStart,
  Pi start and embedded Codex lifecycle writes, before or after launch admission, and every
  write of a prompt, which no later event repeats, can use the
  remaining worker budget less 100 ms for commit and context completion. A start that waited
  through its own launch admission is learned on that admitted binding, and an admission takes
  its time only once it holds the writer, so a start staged before it is never later. Budget exhaustion
  keeps the unavailable-context behavior.
- With its provisioned queue, Stop durably enqueues capture without taking the Core writer;
  an otherwise current main store with an unavailable queue keeps bounded direct capture. Its finite flusher owns
  capture ingestion, the existing consented Stop usage follow-up and terminal launch diagnostic;
  Stop progress stages are skipped. Queue, replay and delayed-final rules live in the
  [storage reference](requests-storage.md#digest-checklist-delivery).
- Compaction reminders use the admitted callback's normalized `LifecycleObservation::transition`,
  never a retained `last_transition` (a Codex channel startup can preserve it). Saved identities
  only receive the default-on global boolean `notes.compactionReminder` context line; invalid
  config suppresses the advisory without vetoing the hook. Existing notes paths are quoted;
  missing/unsafe/long paths fall back to the explicit notes-path command. Hooks never initialize
  or read/write notebook content. Metadata supplies the byte count: above the 8,000-byte soft
  target, the reminder asks the agent to archive and condense first; all reminders ask for
  current-state maintenance. The core line survives optional context trimming within 4 KiB.
  Digest reminders are recorded only once the callback's result is settled, and nothing after
  that record may discard the context ([contract](../../../../extensions/tmt-digest/contracts/digest-v1.md#after-compaction)).
- An unknown Claude `SessionEnd` reason is rejected without mutation; its known
  logout/prompt-input-exit/other reasons end the session, not the process. Codex
  maps SessionEnd regardless of reason to the same provider-session boundary.
  Shared Codex app-server hooks need one exact provider-session mapping and then revalidate the
  binding's endpoint and session compare-and-set; a shared client exit is unknown.
- `go/internal/adapters/install` replaces or removes only exact owned hook entries, keeps user values as
  raw JSON, compares the plan again under the setup lock and keeps a byte-exact owner-only
  backup in `.tmt-setup-backups` (more than 32 warns, none is deleted automatically). A final
  settings symlink is refused, never resolved, except for a driver whose file another tool
  shares (`HookFormat::NamedHooksJson`, agy's `~/.gemini/config/hooks.json`, #4976): its link
  must resolve to a regular file the user owns, the approval shows `path -> target`, the
  backup is the target's bytes beside the link, the new file is staged in the target's
  directory (probed first) and renamed over the target so the link stays, and a link that
  points elsewhere by the time of publication is refused. Removal rewrites such a file rather
  than deleting it. A present provider whose file cannot be read or planned is listed under
  `kept` with its reason by guided setup and `--status` while the others proceed (exit 0);
  a targeted setup of that provider still fails. `<global>/setup-record.json` records driver,
  settings file and launcher; hooks found without a record are adopted only on an exact match; an
  invalid record stops setup before any provider file changes. Codex setup owns only `hooks.json`
  under `CODEX_HOME`.
- Upgrade refresh enumerates the setup record, never detected providers. The activated CLI
  reuses setup's exact shipped-hook ownership, planning, byte recheck and backup publisher
  within each recorded settings path, stable launcher and usage scope. Same-scope lifecycle
  and answer events need no new approval. Missing, edited, duplicated, unknown or unsafe
  settings are preserved with a setup next step. A legacy lifecycle-only record gains an
  explicit usage opt-out before adding its answer hook. The setup-record lock fences consent
  through publication; refresh failures are advisory and never undo binary activation.
- Upgrade's interactive whole-plan consent can add detected provider scopes through guided
  setup's planner/publisher. Recorded hook paths and managed skill targets define existing scopes;
  shared skill roots are planned once. ConfigOnly providers get skills only. `--yes` never selects
  these new scopes. Their public outcomes are separate `providerSetup` rows, not recorded-refresh
  authority. Skill publication admits only still-absent planned targets under the installer lock;
  provider input bytes, collection choices and scope are rechecked before publication. Unrelated
  settings, unsafe files and user-owned targets are preserved with an exact supported setup command.
- A driver's managed mod (`setup::provider_mod`, from `RuntimeLifecycle::provider_mod`; Claude's
  allowance mod, #5187) follows consented usage. Setup and guided setup preview it and keep a
  copy beside the settings file (`skills/tmt-allowance`), published through a staging directory
  with a `.tmt-managed.json` marker holding the shipped digest, so it is locked to the installed
  TMT. `--no-usage`, `--remove` and uninstall remove it. Upgrade refresh updates an installed
  copy or removes one left behind a recorded opt-out. Neither it nor upgrade's offer of new
  provider scopes creates one; only an explicit setup does. A directory without
  TMT's marker, or behind a link, is left alone and reported. A provider loads its mods when a
  session starts, so an install or refresh says in one line when the mod starts to work
  (`ProviderMod::activation`; the JSON `mod.note` and guided `plan[].note` carry the same
  sentence), and `setup [provider] --status` reports `mod.state` and, for an installed mod with
  consented usage that has pushed nothing for the account yet, `mod.waitingForFirstSession`
  (`RuntimeLifecycle::allowance_waiting`), read-only like the rest of `--status`.
- Guided `tmt setup` plans agents from filesystem-only detection and offers ops, digest,
  remote and colab selected by default, with visible Colab→Remote dependency toggles.
  Selection is read-only; one approval covers the complete plan (`SETUP_CONSENT_REQUIRED`
  without a terminal or `--yes`). Agent skills precede hooks; `publish_core` re-classifies
  each target under the installer lock. The [extension owner](install-architecture.md#extensions-through-tmt-extension)
  verifies healthy binaries without upgrading and retries missing bundled skills. Each
  extension outcome is additive JSON; partial failure keeps completed work and exits nonzero.
  An interrupted installer stops later items, retains completed outcomes and exits 130.
- `tmt uninstall` plans read-only, asks once (`--yes` never implies `--purge`) and then removes
  hooks and a marked mod (the exact inverse of setup), owners' skills and bundled links, extensions before the
  CLI, the setup record and, with `--purge`, the data directory. An unreadable record stops it
  first; anything differing from what TMT wrote is kept and reported; a failed step stops and a
  rerun resumes. Product removal order derives from `Product::ALL`.

## Provider launch Digest hooks

Launch-baked hook names remain callable while their sessions can still run after
an upgrade. Hidden `__focus-hook` aliases `__digest-hook` with identical arguments
and exit behavior for pre-rename Claude and Codex launches.
A Digest Stop never vetoes a stop. When a check refuses, it still prints no
continuation and names that check as a `digest_stop:` detail on its admitted launch's
[session-learning row](../../../../contracts/identity-status-v1.md); its worker reports
its own refusal to the supervisor by name on stderr. Worker command outcomes and
storage operations, initial caller observation and awaiting-session continuation
retain distinct bounded details; backend messages never enter the row. A boundary that
hands off nothing while references are due is reported by the worker on its private stdout,
never as a refusal, and stored as `digest_empty:` evidence that status does not show. The linked
contract owns their vocabulary; diagnostic classification changes no admission,
publication, cleanup or deadline decision.

`RuntimeLifecycle::prepare_launch_hooks` is an optional driver-owned launch boundary.
Claude composes one inline `--settings` object before channel enrollment for fresh
and resumed launches. Explicit inline or regular-file settings retain unrelated
raw JSON and user hooks. Unsafe settings, duplicated or edited owned hooks, and
explicit hook-disable policies refuse composition; no provider settings are written.
Composition failures leave the user's original command unchanged and emit one
diagnostic line; they never refuse the launch or retire its temporary identity.
Held items remain available to the verified-idle checklist path without Stop hooks.
Setup's exact ownership rule skips per-launch observation entries already installed
in user or explicit launch settings. A `--setting-sources` selection that omits user
settings also omits their hooks from this deduplication. `--bare` and `--safe-mode`
refuse hook composition while the original launch proceeds. Without a consented usage
hook, the per-launch Stop observer updates activity only; it does not enable
transcript collection.

Codex composes invocation-only `-c hooks=<TOML>` for fresh and exact resume launches,
including the owned channel app-server. Definitions use a stable absolute TMT command
and `--discover-launch`, with no identity, process or session coordinates; launch
lookup occurs inside the supervised worker using the existing verified caller binding.
Codex trusts exact hook definition hashes: approval remains user-owned through `/hooks`.
TMT never approves or bypasses trust, enables disabled hooks or writes Codex settings.
The driver's activity-only events (`RuntimeLifecycle::activity_events`: Codex `Interrupt`;
Claude `Notification`, `PostToolUse`, `PostToolUseFailure`) are observed with the
lifecycle hooks, in setup and in launch composition, independent of Stop usage consent. Whether a definition runs follows Codex's hook trust policy: an
ordinary unmanaged definition runs only after the user trusts it in `/hooks`. TMT never
grants or bypasses that trust; while Codex skips the definition, the last admitted
activity stays unchanged. Exact setup
observers in eligible user/system `hooks.json` or explicit invocation sources remain
the only recorder; missing Stop observation is activity-only. Non-empty inline hooks
in user/system `config.toml` or `requirements.toml` use the original command fallback
because the invocation layer can shadow their event arrays. Codex's `hooks.state`
trust records are not definitions: records holding only `trusted_hash` are admitted and
never copied or written; any other `hooks.state` shape, or a launch argument that sets
it, uses the fallback. Unsupported profiles/plugins,
managed hook directories, project hook sources with uncertain eligibility, unreadable
or edited/duplicated sources, and disabled/managed-only policy use the same original
command fallback. Other invocation config remains intact; explicit invocation hook
entries are retained in the composed session table.

### Claude prompt picker

The picker is a standalone Claude Code plugin the user installs once through
Claude's own plugin system; tmt never writes Claude settings or plugin state and a
`tmt run … claude` launch injects no `--plugin-dir` (only the session-only hook
settings, preserving user plugin arguments and settings files). Its source is
`drivers/claude/plugins/tmt-picker/`, published by the marketplace `tmt` at the
repository root (`.claude-plugin/marketplace.json`); install with
`claude plugin marketplace add tmt-ninja/tmt && claude plugin install tmt-picker@tmt`.
Bump the plugin's `version` when the picker changes: Claude caches by version.
A completed unpinned `tmt upgrade` and a `tmt install` that published into
Claude's skills root print one hint with that command, and add it to the
JSON as `pickerHint`, when `claude` resolves on PATH and its read-only
`claude plugin list --json` (5 s deadline) lists no `tmt-picker@…`. Absent Claude,
a failing or unparseable listing is silent and the exit code never changes.

Claude Code's own function-hook interpreter runs `hooks/register.mjs`; there is
no Node interpreter or MCP server. The plugin primes `tmt ls --json` in the
background at session start, serves in-memory fuzzy suggestions for `tmt/` and
`tmt:`, and starts at most one background refresh per 15 seconds. Rows retain
host-qualified names, show `runningDriver` and activity, rank active identities
first, and offer at most eight matches. Listing failure silently retains the cache
and backoff; a missing `tmt` executable therefore produces no startup error.
No tmt-managed configuration enables the plugin.

Names and argv written into provider launches, host options or installed shell
scripts remain accepted through at least the next stable release after a rename;
Core reviews renames and removal of the corresponding pinned legacy argv entries.
The hidden `__focus-hook` alias forwards to the same typed `__digest-hook` handler.
A verified legacy main-session Stop may show one best-effort user-visible restart
advisory through the provider's `systemMessage`, alone or merged into its existing
JSON decision. Unsupported output, current names, recursive/auxiliary and unverified
callbacks stay quiet. `ConfigPaths::hook_notice_directory()` owns private 0700
`<global_dir>/hook-notices`; one empty 0600 `<provider>-<sha256(session)[:32]>` marker
is created exclusively before output to elect its writer. Publication failure may
lose the notice for that session; markers grant no authority or delivery evidence.
A successful creation best-effort removes owned empty markers older than 30 days.
No provider settings, SQL, exit status or stderr changes accompany the advisory.

The separate `__digest-hook` accepts only an unrecursive main-agent Stop and emits
both providers' documented `decision: "block"` plus `reason` continuation. It does not use
`additionalContext` alone. Unsupported events, including StopFailure and SubagentStop,
and `stop_hook_active: true` never claim. Exact identity/binding, fresh host marker,
native provider incarnation, live foreground launcher owner, and remembered/current
provider session admit the boundary. Codex additionally requires `turn_id`; an owned
channel caller must prove its exact private generation, Ready thread, live server,
foreground and launcher owner. Arbitrary shared servers remain inadmissible.
The claim transaction fences that binding and
remembered pair; simultaneous telemetry updates do not grant or remove authority.

A bounded worker seals the canonical checklist and builds its digest. Its private
result is not delivered evidence: the supervisor revalidates admission and the active
attempt, then publishes one bounded JSON handoff under the same two-second budget.
Complete raw stdout publication has no userspace buffer left to flush and settles
`delivered`; zero bytes settles `definitely_unsent`, partial publication `uncertain`.
A lost worker response, supervisor crash or failed settlement leaves a discoverable
claim and never grants automatic replay. This is hook handoff, not model consumption
or X acknowledgment. There is no Digest timer, polling worker or settings installation.

## Foreground launch

- `go/internal/adapters/profile` owns the isolated provider roots of `run --isolated` and
  `--profile`. It needs no terminal, binding or store: `Prepare` and `Inspect` take a data
  root, name and provider and return the root, child environment, argument additions and
  sign-in state. `Inspect` creates nothing. The CLI applies the result last in
  `prepareAgentRun`, so launch, resume and driver switch share one path. Codex's skill
  exclusions are computed at each launch, and a launch without a profile drops inherited
  profile roots. The contract is in
  [Isolated provider profiles](../../../../contracts/extension-api.md#isolated-provider-profiles).
- The Go run command owns the bound launch and completion, the resume command owns command
  selection and resume marks, and the move path owns explicit stop/move coordination. A first operand that is a registered bare runtime executable
  selects an auto-named launch only if no active identity holds that token; a collision refuses
  with explicit alternatives. A failed spawn retires only its exact new temporary automatic
  binding.
- A verified live or stopped previous runtime blocks a second launch; an inconclusive probe
  allows a degraded launch only after fencing that attachment's Running state to Unknown.
  A directly owned child stopped before admission retains its exact attachment in Unknown
  for duplicate refusal; only fresh live evidence can admit it for automatic delivery.
- SQLite is closed before the interactive wait; completion ends only the matching binding, child
  incarnation and launch owner. Storage diagnostics never replace the child's exit code, and
  admission failure never kills a launched child. `HookObserver` runs only for committed
  observations, outside transactions.
- A Ctrl-Z never stops `tmt` while it holds the store lock. The process catches SIGTSTP from
  its start (`process.SuspendBetweenWrites`), and stops with the default action once no store
  step holds it (`sys.HoldSuspend`: a write, opening, closing and compaction). Opening
  counts for a reader too: the first one writes the WAL index under the write lock.
  A step that locks a store without `transactOn` needs its own hold. Never catch SIGTSTP
  for one step only: Go drops the signal after `signal.Stop`. SIGSTOP and other signals stay
  unchanged, and a spawned provider has normal signal state.
- On macOS, SIGCONT also continues the direct children that have left the process group
  (`process.ContinueSuspendedChildren`): a Ctrl-Z that meets their start holds them before
  their program runs, and fg does not reach them. On Linux a child held there would freeze
  `tmt` for good, so `sys` has its own SIGTSTP handler, which keeps the child from stopping
  before its program runs. Never use `signal.Notify` for SIGTSTP in `tmt`: it replaces it.
- Ordinary suspension scenarios wait for descriptor closure before Ctrl-Z: committed Running
  can precede SQLite's exclusive WAL-close lock release. All suspension scenarios require shell
  continuation before submitting the conflict command.
- `Storage::identity_candidates` (completion, pickers) opens read-only without migration or
  reconciliation; failure is not evidence an identity is absent. Only hidden
  `__completion-script` emits scripts; no completion command writes startup files.
